package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/folder"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Project-folder backups (off by default, Settings → Backups). After the
// sessions, a backup job packs the project folder of every session it
// covered, in the same way as Copy/Move's "Bring the project folder", and
// keeps it like a session snapshot. A cheap scan fingerprint skips folders
// that haven't changed.

const projectsSchema = `
CREATE TABLE IF NOT EXISTS project_snapshots (
  id TEXT PRIMARY KEY, device_id TEXT NOT NULL, device_name TEXT NOT NULL,
  project_path TEXT NOT NULL, home TEXT, mode TEXT NOT NULL,
  files INTEGER NOT NULL, bytes INTEGER NOT NULL, size_bytes INTEGER NOT NULL,
  blob_sha TEXT NOT NULL, fingerprint TEXT, reason TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS project_snapshots_path ON project_snapshots(device_id, project_path, created_at);
`

// ProjectSnapshot is one stored copy of a project folder.
type ProjectSnapshot struct {
	ID          string `json:"id"`
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	ProjectPath string `json:"projectPath"`
	Home        string `json:"home"`
	Mode        string `json:"mode"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`     // unpacked
	SizeBytes   int64  `json:"sizeBytes"` // stored (compressed)
	BlobSha     string `json:"blobSha"`
	Fingerprint string `json:"fingerprint"`
	Reason      string `json:"reason"`
	CreatedAt   int64  `json:"createdAt"`
	// RemovedAt is set only in off-site manifests, for a backup this server
	// no longer has; it stays off-site for the configured number of days.
	RemovedAt int64 `json:"removedAt,omitempty"`
}

// nextManifestProjects lists the project backups off-site now plus those the
// previous manifest held that are gone here, until they are keepDays old.
func nextManifestProjects(prev *manifest, current []ProjectSnapshot, keepDays int, at time.Time) []ProjectSnapshot {
	out := append([]ProjectSnapshot(nil), current...)
	if prev == nil {
		return out
	}
	have := map[string]bool{}
	for _, p := range current {
		have[p.ID] = true
	}
	cutoff := at.AddDate(0, 0, -keepDays).UnixMilli()
	for _, p := range prev.Projects {
		if have[p.ID] {
			continue
		}
		have[p.ID] = true
		if p.RemovedAt == 0 {
			p.RemovedAt = at.UnixMilli()
		}
		if p.RemovedAt >= cutoff {
			out = append(out, p)
		}
	}
	return out
}

// ProjectSettings are the user's choices.
type ProjectSettings struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`  // folder.ModeGit | folder.ModeAll
	MaxMB   int    `json:"maxMB"` // folders larger than this (unpacked) are skipped
	// Exclude: patterns inside every project ("dist", "*.log", "data/raw")
	// and whole folders on the devices ("~/scratch", "/srv/big").
	Exclude []string `json:"exclude"`
}

// splitExclude separates absolute folders from in-project patterns.
func splitExclude(list []string) (abs, rel []string) {
	for _, e := range list {
		e = strings.TrimSpace(e)
		switch {
		case e == "" || strings.HasPrefix(e, "#"):
		case e == "~" || strings.HasPrefix(e, "~/") || strings.HasPrefix(e, "/"):
			abs = append(abs, e)
		default:
			rel = append(rel, e)
		}
	}
	return
}

// validateExclude checks the list the user typed.
func validateExclude(list []string) ([]string, error) {
	if len(list) > 200 {
		return nil, errors.New("at most 200 exclude entries")
	}
	var clean []string
	for _, e := range list {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if len(e) > 300 {
			return nil, fmt.Errorf("exclude entry too long: %.40s…", e)
		}
		clean = append(clean, e)
	}
	abs, rel := splitExclude(clean)
	for _, a := range abs {
		p := strings.TrimPrefix(strings.TrimPrefix(a, "~"), "/")
		if a == "~" || a == "/" || p == "" {
			return nil, fmt.Errorf("%q would exclude every project; list the folders to leave out instead", a)
		}
		for _, seg := range strings.Split(strings.TrimRight(p, "/"), "/") {
			if seg == ".." || seg == "." {
				return nil, fmt.Errorf("%q: write the folder without . or ..", a)
			}
		}
		if strings.ContainsAny(a, "*?[") {
			return nil, fmt.Errorf("%q: folders starting with ~/ or / are exact paths, without wildcards", a)
		}
	}
	if _, err := folder.CompileExclude(rel); err != nil {
		return nil, err
	}
	return clean, nil
}

// projectExclude works out what to leave out of one project on one device:
// skip says the whole project is excluded (and by which entry); patterns go
// to the agent. An absolute folder inside the project becomes a pattern
// anchored at the project root.
func projectExclude(list []string, project, home string) (skip string, patterns []string) {
	abs, rel := splitExclude(list)
	patterns = append(patterns, rel...)
	project = filepath.Clean(project)
	for _, a := range abs {
		p := a
		if strings.HasPrefix(p, "~") {
			if home == "" {
				continue
			}
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
		p = filepath.Clean(p)
		switch {
		case p == project || strings.HasPrefix(project, p+"/"):
			return a, nil
		case strings.HasPrefix(p, project+"/"):
			patterns = append(patterns, "/"+strings.TrimPrefix(p, project+"/")+"/")
		}
	}
	return "", patterns
}

func (s *Server) projectSettings() ProjectSettings {
	p := ProjectSettings{Enabled: s.store.Setting("backupProjects", "0") == "1", Mode: s.store.Setting("projectMode", folder.ModeGit)}
	p.MaxMB, _ = strconv.Atoi(s.store.Setting("projectMaxMB", "1024"))
	if p.Mode != folder.ModeAll {
		p.Mode = folder.ModeGit
	}
	if p.MaxMB <= 0 {
		p.MaxMB = 1024
	}
	p.Exclude = []string{}
	_ = json.Unmarshal([]byte(s.store.Setting("projectExclude", "[]")), &p.Exclude)
	return p
}

// ---------- store ----------

const projectCols = `id,device_id,device_name,project_path,COALESCE(home,''),mode,files,bytes,size_bytes,blob_sha,COALESCE(fingerprint,''),reason,created_at`

func (s *Store) AddProjectSnapshot(p ProjectSnapshot) error {
	_, err := s.db.Exec(`INSERT INTO project_snapshots(id,device_id,device_name,project_path,home,mode,files,bytes,size_bytes,blob_sha,fingerprint,reason,created_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.DeviceID, p.DeviceName, p.ProjectPath, p.Home, p.Mode, p.Files, p.Bytes, p.SizeBytes, p.BlobSha, p.Fingerprint, p.Reason, p.CreatedAt)
	return err
}

func (s *Store) ProjectSnapshots(where string, args ...any) ([]ProjectSnapshot, error) {
	rows, err := s.db.Query(`SELECT `+projectCols+` FROM project_snapshots `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectSnapshot{}
	for rows.Next() {
		var p ProjectSnapshot
		if err := rows.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.ProjectPath, &p.Home, &p.Mode, &p.Files, &p.Bytes, &p.SizeBytes, &p.BlobSha, &p.Fingerprint, &p.Reason, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) LatestProjectSnapshot(deviceID, path string) (ProjectSnapshot, bool) {
	list, _ := s.ProjectSnapshots(`WHERE device_id=? AND project_path=? ORDER BY created_at DESC LIMIT 1`, deviceID, path)
	if len(list) == 0 {
		return ProjectSnapshot{}, false
	}
	return list[0], true
}

func (s *Store) ProjectSnapshot(id string) (ProjectSnapshot, error) {
	list, err := s.ProjectSnapshots(`WHERE id=?`, id)
	if err != nil {
		return ProjectSnapshot{}, err
	}
	if len(list) == 0 {
		return ProjectSnapshot{}, errors.New("project backup not found")
	}
	return list[0], nil
}

func (s *Store) setProjectFingerprint(id, fp string) {
	s.db.Exec(`UPDATE project_snapshots SET fingerprint=? WHERE id=?`, fp, id)
}

func (s *Store) DeleteProjectSnapshots(ids []string) error {
	for _, id := range ids {
		if _, err := s.db.Exec(`DELETE FROM project_snapshots WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) projectSnapshotsLite() ([]snapLite, error) {
	rows, err := s.db.Query(`SELECT id, device_id||'|'||project_path, blob_sha, created_at, size_bytes FROM project_snapshots`)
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

// projectStoredBytes is the disk the project backups use (each file once).
func (s *Store) projectStoredBytes() (n int, bytes int64) {
	s.db.QueryRow(`SELECT COUNT(*) FROM project_snapshots`).Scan(&n)
	s.db.QueryRow(`SELECT COALESCE(SUM(sz),0) FROM (SELECT MAX(size_bytes) sz FROM project_snapshots GROUP BY blob_sha)`).Scan(&bytes)
	return
}

// ---------- backup ----------

type projectTally struct {
	Stored    int   `json:"stored"`
	Unchanged int   `json:"unchanged"`
	Skipped   int   `json:"skipped"`
	Failed    int   `json:"failed"`
	Bytes     int64 `json:"bytes"`
}

// backupProjects backs up the project folders of the given sessions.
func (r *jobRunner) backupProjects(j *Job, sessions []Session, reason string, force bool) projectTally {
	var t projectTally
	ps := r.s.projectSettings()
	type key struct{ dev, path string }
	seen := map[key]bool{}
	var todo []Session
	for _, s := range sessions {
		k := key{s.DeviceID, strings.TrimRight(s.ProjectPath, "/")}
		if k.path == "" || seen[k] || !r.s.hub.Online(s.DeviceID) {
			continue
		}
		seen[k] = true
		todo = append(todo, s)
	}
	if len(todo) == 0 {
		return t
	}
	sort.Slice(todo, func(a, b int) bool {
		return todo[a].DeviceName+todo[a].ProjectPath < todo[b].DeviceName+todo[b].ProjectPath
	})
	r.logf(j, "info", "Project folders: checking %d", len(todo))
	j.Total += len(todo)
	r.save(j)
	for _, s := range todo {
		j.Progress++
		label := s.DeviceName + " · " + short(s.ProjectPath)
		p, skipped, err := r.backupProject(s, ps, reason, force)
		switch {
		case err != nil && skipped:
			t.Skipped++
			r.logf(j, "warn", "%s folder skipped: %v", label, err)
		case err != nil:
			t.Failed++
			r.logf(j, "error", "%s folder: %v", label, err)
		case skipped:
			t.Unchanged++
			r.save(j)
		default:
			t.Stored++
			t.Bytes += p.SizeBytes
			r.logf(j, "info", "%s folder → %d files, %s (%s stored)", label, p.Files, human(p.Bytes), human(p.SizeBytes))
		}
	}
	r.logf(j, "info", "Project folders: %d stored, %d unchanged, %d skipped, %d failed", t.Stored, t.Unchanged, t.Skipped, t.Failed)
	return t
}

// errSkip marks a folder that is deliberately not backed up (not an error
// worth a failed job): outside the home folder, missing, too big.
type errSkip struct{ msg string }

func (e errSkip) Error() string { return e.msg }

// backupProject backs up one folder. skipped with a nil error means
// unchanged; skipped with an error means deliberately left out.
func (r *jobRunner) backupProject(s Session, ps ProjectSettings, reason string, force bool) (ProjectSnapshot, bool, error) {
	path := strings.TrimRight(s.ProjectPath, "/")
	dev, _ := r.s.store.Device(s.DeviceID)
	skip, exclude := projectExclude(ps.Exclude, path, dev.Home)
	if skip != "" {
		return ProjectSnapshot{}, true, errSkip{fmt.Sprintf("excluded in Settings (%s)", skip)}
	}
	last, hasLast := r.s.store.LatestProjectSnapshot(s.DeviceID, path)
	ctx := context.Background()
	var sc folder.Scan
	if err := r.s.hub.Call(ctx, s.DeviceID, model.OpFolderScan, model.FolderRequest{Path: path, Mode: ps.Mode, Exclude: exclude}, &sc, 5*time.Minute); err != nil {
		// Guard and stat errors: home folder itself, outside home, deleted.
		return ProjectSnapshot{}, true, errSkip{err.Error()}
	}
	if sc.Bytes > int64(ps.MaxMB)<<20 {
		return ProjectSnapshot{}, true, errSkip{fmt.Sprintf("%s is over the %d MB limit in Settings", human(sc.Bytes), ps.MaxMB)}
	}
	if !force && hasLast && sc.Fingerprint != "" && sc.Fingerprint == last.Fingerprint && last.Mode == sc.Mode {
		return last, true, nil
	}

	tid := ids.Token(12)
	r.transfersMu.Lock()
	r.transfers[tid] = s.DeviceID
	r.transfersMu.Unlock()
	defer func() {
		r.transfersMu.Lock()
		delete(r.transfers, tid)
		r.transfersMu.Unlock()
	}()
	var ex folder.Export
	if err := r.s.hub.Call(ctx, s.DeviceID, model.OpFolderExport, model.FolderRequest{Path: path, Mode: ps.Mode, TransferID: tid, Exclude: exclude}, &ex, 60*time.Minute); err != nil {
		return ProjectSnapshot{}, false, err
	}
	if !r.s.blobs.Has(ex.Sha256) {
		return ProjectSnapshot{}, false, errors.New("the upload is missing on the server")
	}
	fp := ex.Scan.Fingerprint
	if fp == "" {
		fp = sc.Fingerprint
	}
	if hasLast && last.BlobSha == ex.Sha256 {
		r.s.store.setProjectFingerprint(last.ID, fp)
		return last, true, nil
	}
	p := ProjectSnapshot{
		ID: ids.Token(10), DeviceID: s.DeviceID, DeviceName: dev.Name, ProjectPath: path, Home: dev.Home,
		Mode: ex.Scan.Mode, Files: ex.Scan.Files, Bytes: ex.Scan.Bytes, SizeBytes: ex.Size, BlobSha: ex.Sha256,
		Fingerprint: fp, Reason: reason, CreatedAt: now(),
	}
	if err := r.s.store.AddProjectSnapshot(p); err != nil {
		if !r.s.store.BlobReferenced(ex.Sha256) {
			r.s.blobs.Remove(ex.Sha256)
		}
		return p, false, err
	}
	return p, false, nil
}

// projectBackupDue says whether the scheduler should run a backup for the
// project folders alone (sessions may be unchanged while files changed).
func (s *Server) projectBackupDue() bool {
	return s.projectSettings().Enabled
}

// pruneProjects applies the retention policy to project-folder backups.
func (r *jobRunner) pruneProjects(p RetentionPolicy) (int, int64) {
	snaps, err := r.s.store.projectSnapshotsLite()
	if err != nil || len(snaps) == 0 {
		return 0, 0
	}
	del := prunePlan(p, snaps, time.Now())
	var ids []string
	for id := range del {
		ids = append(ids, id)
	}
	if err := r.s.store.DeleteProjectSnapshots(ids); err != nil {
		return 0, 0
	}
	var freed int64
	done := map[string]bool{}
	for _, x := range snaps {
		if del[x.id] && !done[x.blob] && !r.s.store.BlobReferenced(x.blob) {
			done[x.blob] = true
			if r.s.blobs.Remove(x.blob) == nil {
				freed += x.size
			}
		}
	}
	return len(ids), freed
}

// ---------- restore ----------

// ProjectRestoreParams restore a project backup into a folder on a device.
type ProjectRestoreParams struct {
	ID             string `json:"id"`
	TargetDeviceID string `json:"targetDeviceId"`
	TargetPath     string `json:"targetPath,omitempty"` // default: the original path, home swapped
	IfExists       string `json:"ifExists"`             // skip | add-missing
}

func (r *jobRunner) projectTarget(p ProjectSnapshot, dev Device, want string) string {
	if t := strings.TrimRight(want, "/"); t != "" {
		return t
	}
	if p.Home != "" && dev.Home != "" && p.Home != dev.Home {
		return rewrite.MapPath(p.ProjectPath, []model.PathRule{{From: p.Home, To: dev.Home}})
	}
	return p.ProjectPath
}

// ProjectRestorePlan says where the folder would go and what is there now.
func (r *jobRunner) ProjectRestorePlan(ctx context.Context, q ProjectRestoreParams) (map[string]any, error) {
	p, err := r.s.store.ProjectSnapshot(q.ID)
	if err != nil {
		return nil, err
	}
	dev, err := r.s.store.Device(q.TargetDeviceID)
	if err != nil {
		return nil, errors.New("target device not found")
	}
	target := r.projectTarget(p, dev, q.TargetPath)
	out := map[string]any{"targetPath": target, "backup": p}
	var c folder.Check
	if err := r.s.hub.Call(ctx, dev.ID, model.OpFolderCheck, model.FolderRequest{Path: target}, &c, time.Minute); err != nil {
		out["targetError"] = err.Error()
	} else {
		out["target"] = c
	}
	return out, nil
}

func (r *jobRunner) StartProjectRestore(q ProjectRestoreParams) (*Job, error) {
	p, err := r.s.store.ProjectSnapshot(q.ID)
	if err != nil {
		return nil, err
	}
	dev, err := r.s.store.Device(q.TargetDeviceID)
	if err != nil {
		return nil, errors.New("target device not found")
	}
	if q.IfExists == "" {
		q.IfExists = folder.IfExistsSkip
	}
	if q.IfExists != folder.IfExistsSkip && q.IfExists != folder.IfExistsAddMissing {
		return nil, fmt.Errorf("unknown folder policy %q", q.IfExists)
	}
	if !r.s.hub.Online(dev.ID) {
		return nil, fmt.Errorf("%s is offline: %w", dev.Name, ErrOffline)
	}
	if !r.s.blobs.Has(p.BlobSha) {
		return nil, errors.New("the backup file is missing on the server")
	}
	target := r.projectTarget(p, dev, q.TargetPath)
	q.TargetPath = target
	j := r.newJob("project-restore", fmt.Sprintf("Restore folder %s → %s", short(target), dev.Name), q)
	j.Total = 1
	reply := j.clone() // the goroutine below keeps changing j
	go func() {
		j.Status = "running"
		r.logf(j, "info", "Unpacking the %s backup of %s (%d files, %s) into %s on %s",
			time.UnixMilli(p.CreatedAt).Format("2006-01-02 15:04"), p.ProjectPath, p.Files, human(p.Bytes), target, dev.Name)
		var fr folder.Result
		err := r.s.hub.Call(context.Background(), dev.ID, model.OpFolderImport,
			model.FolderRequest{Path: target, BlobSha256: p.BlobSha, IfExists: q.IfExists}, &fr, 60*time.Minute)
		j.Progress = 1
		if err != nil {
			r.fail(j, err)
			return
		}
		j.Result = mustJSON(fr)
		for _, w := range fr.Warnings {
			r.logf(j, "warn", "%s", w)
		}
		switch {
		case fr.Skipped:
			r.logf(j, "info", "%s already has files in %s; left it as it is. Choose \"Add missing files\" to fill in what's missing.", dev.Name, target)
		case fr.Existing > 0:
			r.logf(j, "info", "Added %d files (%s); %d were already there and were not touched", fr.Written, human(fr.Bytes), fr.Existing)
		default:
			r.logf(j, "info", "Wrote %d files (%s)", fr.Written, human(fr.Bytes))
		}
		j.Status = "done"
		r.save(j)
	}()
	return reply, nil
}

// ---------- API ----------

func (s *Server) handleProjectBackups(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ProjectSnapshots(`ORDER BY created_at DESC LIMIT 2000`)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	n, bytes := s.store.projectStoredBytes()
	writeJSON(w, 200, map[string]any{"backups": list, "count": n, "storedBytes": bytes, "settings": s.projectSettings()})
}

func (s *Server) handleProjectRestorePlan(w http.ResponseWriter, r *http.Request) {
	var q ProjectRestoreParams
	if err := readJSON(r, &q); err != nil {
		writeErr(w, 400, err)
		return
	}
	q.ID = r.PathValue("id")
	out, err := s.jobs.ProjectRestorePlan(r.Context(), q)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleProjectRestore(w http.ResponseWriter, r *http.Request) {
	var q ProjectRestoreParams
	if err := readJSON(r, &q); err != nil {
		writeErr(w, 400, err)
		return
	}
	q.ID = r.PathValue("id")
	j, err := s.jobs.StartProjectRestore(q)
	if err != nil {
		code := 400
		if errors.Is(err, ErrOffline) {
			code = 409
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, 202, j)
}

func (s *Server) putProjectSettings(b json.RawMessage) error {
	var p struct {
		Enabled *bool     `json:"enabled"`
		Mode    *string   `json:"mode"`
		MaxMB   *int      `json:"maxMB"`
		Exclude *[]string `json:"exclude"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if p.Mode != nil && *p.Mode != folder.ModeGit && *p.Mode != folder.ModeAll {
		return errors.New("mode must be git or all")
	}
	if p.MaxMB != nil && (*p.MaxMB < 1 || *p.MaxMB > 16384) {
		return errors.New("size limit must be between 1 MB and 16 GB")
	}
	var exclude []string
	if p.Exclude != nil {
		var err error
		if exclude, err = validateExclude(*p.Exclude); err != nil {
			return err
		}
	}
	if p.Exclude != nil {
		b, _ := json.Marshal(append([]string{}, exclude...))
		s.store.SetSetting("projectExclude", string(b))
	}
	if p.Enabled != nil {
		v := "0"
		if *p.Enabled {
			v = "1"
		}
		s.store.SetSetting("backupProjects", v)
	}
	if p.Mode != nil {
		s.store.SetSetting("projectMode", *p.Mode)
	}
	if p.MaxMB != nil {
		s.store.SetSetting("projectMaxMB", strconv.Itoa(*p.MaxMB))
	}
	return nil
}
