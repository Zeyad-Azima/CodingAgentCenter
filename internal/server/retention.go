package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RetentionPolicy decides which snapshots to keep. Whatever the rules, the
// newest snapshot of every session is always kept, including sessions that
// no longer exist on their device (the backup is then the only copy).
type RetentionPolicy struct {
	Enabled  bool `json:"enabled"`
	KeepLast int  `json:"keepLast"` // the newest N of each session
	Days     int  `json:"days"`     // plus the newest per day for N days
	Weeks    int  `json:"weeks"`    // plus the newest per week for N weeks
	Months   int  `json:"months"`   // plus the newest per month for N months
}

// DefaultRetention is offered when the user turns retention on.
var DefaultRetention = RetentionPolicy{KeepLast: 10, Days: 30, Weeks: 12, Months: 12}

func (p RetentionPolicy) validate() error {
	for _, v := range []int{p.KeepLast, p.Days, p.Weeks, p.Months} {
		if v < 0 || v > 10000 {
			return errors.New("retention values must be between 0 and 10000")
		}
	}
	return nil
}

func (s *Server) retention() RetentionPolicy {
	p := DefaultRetention
	if v := s.store.Setting("retention", ""); v != "" {
		_ = json.Unmarshal([]byte(v), &p)
	}
	return p
}

type snapLite struct {
	id, skey, blob string
	created, size  int64
}

func (s *Store) snapshotsLite() ([]snapLite, error) {
	rows, err := s.db.Query(`SELECT id, device_id||'|'||tool||'|'||session_id, blob_sha, created_at, size_bytes FROM snapshots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []snapLite
	for rows.Next() {
		var x snapLite
		if err := rows.Scan(&x.id, &x.skey, &x.blob, &x.created, &x.size); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// prunePlan returns the snapshots the policy would delete.
func prunePlan(p RetentionPolicy, snaps []snapLite, now time.Time) map[string]bool {
	bySession := map[string][]snapLite{}
	for _, x := range snaps {
		bySession[x.skey] = append(bySession[x.skey], x)
	}
	del := map[string]bool{}
	for _, list := range bySession {
		sort.Slice(list, func(i, j int) bool { return list[i].created > list[j].created })
		keep := map[string]bool{list[0].id: true} // always the newest
		for i := 0; i < p.KeepLast && i < len(list); i++ {
			keep[list[i].id] = true
		}
		bucket := func(n int, key func(time.Time) string, start time.Time) {
			if n <= 0 {
				return
			}
			seen := map[string]bool{}
			for _, x := range list { // newest first: the first per bucket is the newest
				t := time.UnixMilli(x.created).UTC()
				if t.Before(start) {
					break
				}
				k := key(t)
				if !seen[k] {
					seen[k] = true
					keep[x.id] = true
				}
			}
		}
		day := now.UTC().Truncate(24 * time.Hour)
		bucket(p.Days, func(t time.Time) string { return t.Format("2006-01-02") }, day.AddDate(0, 0, -(p.Days-1)))
		bucket(p.Weeks, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "-", w) }, day.AddDate(0, 0, -7*p.Weeks))
		bucket(p.Months, func(t time.Time) string { return t.Format("2006-01") }, time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -(p.Months-1), 0))
		for _, x := range list {
			if !keep[x.id] {
				del[x.id] = true
			}
		}
	}
	return del
}

// RetentionPreview says what a policy would remove.
type RetentionPreview struct {
	Delete     int   `json:"delete"`
	Keep       int   `json:"keep"`
	Sessions   int   `json:"sessions"`   // sessions losing at least one snapshot
	FreeBytes  int64 `json:"freeBytes"`  // blobs no longer used by any snapshot
	OrphanSize int64 `json:"orphanSize"` // stray files in the store, removed too
}

func (s *Server) previewRetention(p RetentionPolicy) (RetentionPreview, map[string]bool, []snapLite, error) {
	snaps, err := s.store.snapshotsLite()
	if err != nil {
		return RetentionPreview{}, nil, nil, err
	}
	del := prunePlan(p, snaps, time.Now())
	pv := RetentionPreview{Delete: len(del), Keep: len(snaps) - len(del)}
	users := map[string]int{}
	sizes := map[string]int64{}
	touched := map[string]bool{}
	for _, x := range snaps {
		if !del[x.id] {
			users[x.blob]++
		} else {
			touched[x.skey] = true
		}
		sizes[x.blob] = x.size
	}
	for blob, sz := range sizes {
		if users[blob] == 0 {
			pv.FreeBytes += sz
		}
	}
	pv.Sessions = len(touched)
	for _, o := range s.orphanBlobs(snaps) {
		pv.OrphanSize += o.size
	}
	return pv, del, snaps, nil
}

type orphan struct {
	sha  string
	size int64
}

// orphanBlobs lists stored files no snapshot uses, older than a day (a
// fresh one may belong to a backup or transfer still in progress).
func (s *Server) orphanBlobs(snaps []snapLite) []orphan {
	used := map[string]bool{}
	for _, x := range snaps {
		used[x.blob] = true
	}
	projects, _ := s.store.projectSnapshotsLite()
	for _, x := range projects {
		used[x.blob] = true
	}
	envs, _ := s.store.envSnapshotsLite()
	for _, x := range envs {
		used[x.blob] = true
	}
	var out []orphan
	cutoff := time.Now().Add(-24 * time.Hour)
	root := s.blobs.root
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && filepath.Base(p) == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		sha := strings.ReplaceAll(rel, string(filepath.Separator), "")
		if !shaRe.MatchString(sha) || used[sha] {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().Before(cutoff) {
			out = append(out, orphan{sha, info.Size()})
		}
		return nil
	})
	return out
}

// StartPrune runs a retention pass as a job.
func (r *jobRunner) StartPrune(reason string) (*Job, error) {
	p := r.s.retention()
	if err := p.validate(); err != nil {
		return nil, err
	}
	title := "Clean up old backups"
	if reason == "scheduled" {
		title = "Scheduled cleanup"
	}
	// Mark the run now so the scheduler does not queue another meanwhile.
	_ = r.s.store.SetSetting("retention.lastRun", fmt.Sprint(now()))
	j := r.newJob("prune", title, p)
	j.Total = 1
	reply := j.clone() // the goroutine below keeps changing j
	go r.runPrune(j, p)
	return reply, nil
}

func (r *jobRunner) runPrune(j *Job, p RetentionPolicy) {
	r.backupMu.Lock() // never race a backup that is adding snapshots
	defer r.backupMu.Unlock()
	j.Status = "running"
	r.save(j)
	s := r.s
	pv, del, snaps, err := s.previewRetention(p)
	if err != nil {
		r.fail(j, err)
		return
	}
	r.logf(j, "info", "Rules: newest %d per session, daily for %d days, weekly for %d weeks, monthly for %d months; the latest of every session is always kept",
		p.KeepLast, p.Days, p.Weeks, p.Months)
	ids := make([]string, 0, len(del))
	for id := range del {
		ids = append(ids, id)
	}
	if err := s.store.DeleteSnapshots(ids); err != nil {
		r.fail(j, err)
		return
	}
	// Remove blobs nothing uses any more, with their cached transcripts.
	var freed int64
	removed := 0
	stillUsed := map[string]bool{}
	sizes := map[string]int64{}
	for _, x := range snaps {
		sizes[x.blob] = x.size
		if !del[x.id] {
			stillUsed[x.blob] = true
		}
	}
	for blob, sz := range sizes {
		if stillUsed[blob] || s.store.BlobReferenced(blob) {
			continue
		}
		if err := s.blobs.Remove(blob); err == nil || errors.Is(err, fs.ErrNotExist) {
			freed += sz
			removed++
			s.removeTranscriptCache(blob)
		}
	}
	// Project-folder backups follow the same rules, per folder.
	pdeleted, pfreed := r.pruneProjects(p)
	freed += pfreed
	edeleted, efreed := r.pruneEnvs(p)
	freed += efreed
	orphans := s.orphanBlobs(snaps)
	for _, o := range orphans {
		if !s.store.BlobReferenced(o.sha) && s.blobs.Remove(o.sha) == nil {
			freed += o.size
			s.removeTranscriptCache(o.sha)
		}
	}
	res, _ := json.Marshal(map[string]any{"deleted": len(ids), "kept": pv.Keep, "freedBytes": freed, "blobs": removed, "orphans": len(orphans)})
	j.Result = res
	j.Progress = 1
	j.Status = "done"
	r.logf(j, "info", "Deleted %d snapshot(s) from %d session(s), kept %d; freed %s", len(ids), pv.Sessions, pv.Keep, human(freed))
	if pdeleted > 0 {
		r.logf(j, "info", "Deleted %d old project-folder backup(s)", pdeleted)
	}
	if edeleted > 0 {
		r.logf(j, "info", "Deleted %d old agent-environment backup(s)", edeleted)
	}
	if len(orphans) > 0 {
		r.logf(j, "info", "Also removed %d stray file(s) no backup used", len(orphans))
	}
	s.events.Publish(Event{Type: "snapshots"})
	s.events.Publish(Event{Type: "sessions"})
}

func (s *Server) removeTranscriptCache(blob string) {
	matches, _ := filepath.Glob(filepath.Join(s.cfg.DataDir, "transcripts", blob+".*"))
	for _, m := range matches {
		os.Remove(m)
	}
}

// DeleteSnapshots removes snapshot rows.
func (s *Store) DeleteSnapshots(ids []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`DELETE FROM snapshots WHERE id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.Exec(id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// retentionDue reports whether the daily cleanup should run.
func (s *Server) retentionDue() bool {
	if !s.retention().Enabled {
		return false
	}
	var last int64
	fmt.Sscan(s.store.Setting("retention.lastRun", "0"), &last)
	return time.Since(time.UnixMilli(last)) > 24*time.Hour
}
