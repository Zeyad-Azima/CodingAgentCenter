package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Agent-environment backups: each tool's own setup on each device (settings,
// instruction files, skills, agents, commands, plugins, hooks, MCP servers).
// The agent decides which files that is (internal/agentenv); the server
// stores the packed copies like session snapshots, skips unchanged ones by
// fingerprint, and restores them onto any device.

const envSchema = `
CREATE TABLE IF NOT EXISTS env_snapshots (
  id TEXT PRIMARY KEY, device_id TEXT NOT NULL, device_name TEXT NOT NULL, tool TEXT NOT NULL,
  home TEXT, root TEXT, files INTEGER NOT NULL, bytes INTEGER NOT NULL, size_bytes INTEGER NOT NULL,
  blob_sha TEXT NOT NULL, fingerprint TEXT, items TEXT, secrets TEXT, reason TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS env_snapshots_tool ON env_snapshots(device_id, tool, created_at);
`

// EnvSnapshot is one stored copy of a tool's environment on a device.
type EnvSnapshot struct {
	ID          string          `json:"id"`
	DeviceID    string          `json:"deviceId"`
	DeviceName  string          `json:"deviceName"`
	Tool        string          `json:"tool"`
	Home        string          `json:"home"`
	Root        string          `json:"root"`
	Files       int             `json:"files"`
	Bytes       int64           `json:"bytes"`     // unpacked
	SizeBytes   int64           `json:"sizeBytes"` // stored (compressed)
	BlobSha     string          `json:"blobSha"`
	Fingerprint string          `json:"fingerprint"`
	Items       []agentenv.Item `json:"items"`
	Secrets     []string        `json:"secrets,omitempty"`
	Reason      string          `json:"reason"`
	CreatedAt   int64           `json:"createdAt"`
	// RemovedAt is set in the off-site manifest once cleanup removed the
	// backup here; it stays off-site for KeepDays after that.
	RemovedAt int64 `json:"removedAt,omitempty"`
}

// EnvSettings are the user's choices (Settings → Backups).
type EnvSettings struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) envSettings() EnvSettings {
	return EnvSettings{Enabled: s.store.Setting("backupEnv", "1") == "1"}
}

func (s *Server) putEnvSettings(b json.RawMessage) error {
	var p struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if p.Enabled != nil {
		v := "0"
		if *p.Enabled {
			v = "1"
		}
		s.store.SetSetting("backupEnv", v)
	}
	return nil
}

// ---------- store ----------

const envCols = `id,device_id,device_name,tool,COALESCE(home,''),COALESCE(root,''),files,bytes,size_bytes,blob_sha,COALESCE(fingerprint,''),COALESCE(items,'[]'),COALESCE(secrets,'[]'),reason,created_at`

func (s *Store) AddEnvSnapshot(e EnvSnapshot) error {
	items, _ := json.Marshal(e.Items)
	secrets, _ := json.Marshal(e.Secrets)
	_, err := s.db.Exec(`INSERT INTO env_snapshots(id,device_id,device_name,tool,home,root,files,bytes,size_bytes,blob_sha,fingerprint,items,secrets,reason,created_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.ID, e.DeviceID, e.DeviceName, e.Tool, e.Home, e.Root, e.Files, e.Bytes, e.SizeBytes, e.BlobSha, e.Fingerprint, string(items), string(secrets), e.Reason, e.CreatedAt)
	return err
}

func (s *Store) EnvSnapshots(where string, args ...any) ([]EnvSnapshot, error) {
	rows, err := s.db.Query(`SELECT `+envCols+` FROM env_snapshots `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EnvSnapshot{}
	for rows.Next() {
		var e EnvSnapshot
		var items, secrets string
		if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Tool, &e.Home, &e.Root, &e.Files, &e.Bytes, &e.SizeBytes, &e.BlobSha, &e.Fingerprint, &items, &secrets, &e.Reason, &e.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(items), &e.Items)
		_ = json.Unmarshal([]byte(secrets), &e.Secrets)
		if e.Items == nil {
			e.Items = []agentenv.Item{}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) LatestEnvSnapshot(deviceID, tool string) (EnvSnapshot, bool) {
	list, _ := s.EnvSnapshots(`WHERE device_id=? AND tool=? ORDER BY created_at DESC LIMIT 1`, deviceID, tool)
	if len(list) == 0 {
		return EnvSnapshot{}, false
	}
	return list[0], true
}

func (s *Store) EnvSnapshot(id string) (EnvSnapshot, error) {
	list, err := s.EnvSnapshots(`WHERE id=?`, id)
	if err != nil {
		return EnvSnapshot{}, err
	}
	if len(list) == 0 {
		return EnvSnapshot{}, errors.New("environment backup not found")
	}
	return list[0], nil
}

func (s *Store) setEnvFingerprint(id, fp string) {
	s.db.Exec(`UPDATE env_snapshots SET fingerprint=? WHERE id=?`, fp, id)
}

func (s *Store) DeleteEnvSnapshots(ids []string) error {
	for _, id := range ids {
		if _, err := s.db.Exec(`DELETE FROM env_snapshots WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) envSnapshotsLite() ([]snapLite, error) {
	rows, err := s.db.Query(`SELECT id, device_id||'|'||tool, blob_sha, created_at, size_bytes FROM env_snapshots`)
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

func (s *Store) envStoredBytes() (n int, bytes int64) {
	s.db.QueryRow(`SELECT COUNT(*) FROM env_snapshots`).Scan(&n)
	s.db.QueryRow(`SELECT COALESCE(SUM(sz),0) FROM (SELECT MAX(size_bytes) sz FROM env_snapshots GROUP BY blob_sha)`).Scan(&bytes)
	return
}

// ---------- backup ----------

type envTally struct {
	Stored    int   `json:"stored"`
	Unchanged int   `json:"unchanged"`
	Skipped   int   `json:"skipped"`
	Failed    int   `json:"failed"`
	Bytes     int64 `json:"bytes"`
}

// errOldAgent turns an older agent's refusal into advice.
func envAgentErr(dev Device, err error) error {
	if err != nil && strings.Contains(err.Error(), "unsupported operation") {
		return fmt.Errorf("the agent on %s is too old for environment backups; update it from Devices", dev.Name)
	}
	return err
}

// backupEnvs backs up the environment of every tool on the given devices
// (all devices when empty). Offline devices are left for the next run.
func (r *jobRunner) backupEnvs(j *Job, deviceIDs []string, reason, tool string, force bool) envTally {
	var t envTally
	devs, _ := r.s.store.Devices()
	want := map[string]bool{}
	for _, id := range deviceIDs {
		want[id] = true
	}
	var todo []Device
	for _, d := range devs {
		if (len(want) == 0 || want[d.ID]) && r.s.hub.Online(d.ID) {
			todo = append(todo, d)
		}
	}
	if len(todo) == 0 {
		return t
	}
	sort.Slice(todo, func(a, b int) bool { return todo[a].Name < todo[b].Name })
	r.logf(j, "info", "Agent environments: checking %d device(s)", len(todo))
	for _, d := range todo {
		var scans []agentenv.Scan
		err := r.s.hub.Call(context.Background(), d.ID, model.OpEnvScan, model.EnvRequest{Tool: tool}, &scans, 2*time.Minute)
		if err != nil {
			t.Skipped++
			r.logf(j, "warn", "%s: %v", d.Name, envAgentErr(d, err))
			continue
		}
		j.Total += len(scans)
		r.save(j)
		for _, sc := range scans {
			j.Progress++
			label := d.Name + " · " + toolName(sc.Tool)
			if len(sc.Items) == 0 {
				if len(sc.Warnings) > 0 {
					t.Failed++
					r.logf(j, "error", "%s environment: %s", label, strings.Join(sc.Warnings, "; "))
				}
				continue
			}
			e, unchanged, err := r.backupEnv(d, sc, reason, force)
			switch {
			case err != nil:
				t.Failed++
				r.logf(j, "error", "%s environment: %v", label, err)
			case unchanged:
				t.Unchanged++
				r.save(j)
			default:
				t.Stored++
				t.Bytes += e.SizeBytes
				r.logf(j, "info", "%s environment → %s (%d files, %s stored)", label, envSummary(e.Items), e.Files, human(e.SizeBytes))
			}
		}
	}
	r.logf(j, "info", "Agent environments: %d stored, %d unchanged, %d skipped, %d failed", t.Stored, t.Unchanged, t.Skipped, t.Failed)
	return t
}

func (r *jobRunner) backupEnv(d Device, sc agentenv.Scan, reason string, force bool) (EnvSnapshot, bool, error) {
	last, hasLast := r.s.store.LatestEnvSnapshot(d.ID, sc.Tool)
	if !force && hasLast && sc.Fingerprint != "" && sc.Fingerprint == last.Fingerprint {
		return last, true, nil
	}
	tid := ids.Token(12)
	r.transfersMu.Lock()
	r.transfers[tid] = d.ID
	r.transfersMu.Unlock()
	defer func() {
		r.transfersMu.Lock()
		delete(r.transfers, tid)
		r.transfersMu.Unlock()
	}()
	var ex agentenv.Export
	if err := r.s.hub.Call(context.Background(), d.ID, model.OpEnvExport, model.EnvRequest{Tool: sc.Tool, TransferID: tid}, &ex, 30*time.Minute); err != nil {
		return EnvSnapshot{}, false, envAgentErr(d, err)
	}
	if !r.s.blobs.Has(ex.Sha256) {
		return EnvSnapshot{}, false, errors.New("the upload is missing on the server")
	}
	fp := ex.Scan.Fingerprint
	if hasLast && last.BlobSha == ex.Sha256 {
		r.s.store.setEnvFingerprint(last.ID, fp)
		return last, true, nil
	}
	e := EnvSnapshot{
		ID: ids.Token(10), DeviceID: d.ID, DeviceName: d.Name, Tool: sc.Tool, Home: ex.Scan.Home, Root: ex.Scan.Root,
		Files: ex.Scan.Files, Bytes: ex.Scan.Bytes, SizeBytes: ex.Size, BlobSha: ex.Sha256, Fingerprint: fp,
		Items: ex.Scan.Items, Secrets: ex.Scan.Secrets, Reason: reason, CreatedAt: now(),
	}
	if err := r.s.store.AddEnvSnapshot(e); err != nil {
		if !r.s.store.BlobReferenced(ex.Sha256) {
			r.s.blobs.Remove(ex.Sha256)
		}
		return e, false, err
	}
	return e, false, nil
}

// envChanged asks each online device whether any tool's environment
// differs from its latest backup, so the scheduler only starts a backup
// when there is something to store.
func (r *jobRunner) envChanged() bool {
	if !r.s.envSettings().Enabled {
		return false
	}
	devs, _ := r.s.store.Devices()
	for _, d := range devs {
		if !r.s.hub.Online(d.ID) {
			continue
		}
		var scans []agentenv.Scan
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := r.s.hub.Call(ctx, d.ID, model.OpEnvScan, model.EnvRequest{}, &scans, 2*time.Minute)
		cancel()
		if err != nil {
			continue
		}
		for _, sc := range scans {
			if len(sc.Items) == 0 {
				continue
			}
			if last, ok := r.s.store.LatestEnvSnapshot(d.ID, sc.Tool); !ok || last.Fingerprint != sc.Fingerprint {
				return true
			}
		}
	}
	return false
}

// EnvBackupParams start a backup of agent environments only.
type EnvBackupParams struct {
	DeviceID string `json:"deviceId,omitempty"` // id or name; empty = every online device
	Tool     string `json:"tool,omitempty"`     // empty = every tool
	Force    bool   `json:"force,omitempty"`
}

func (r *jobRunner) StartEnvBackup(p EnvBackupParams) (*Job, error) {
	title := "Back up agent environments"
	var devs []string
	if p.DeviceID != "" {
		d, err := r.s.findDevice(p.DeviceID)
		if err != nil {
			return nil, err
		}
		if !r.s.hub.Online(d.ID) {
			return nil, fmt.Errorf("%s is offline: %w", d.Name, ErrOffline)
		}
		devs = []string{d.ID}
		title = "Back up " + d.Name + " environment"
		if p.Tool != "" {
			title = fmt.Sprintf("Back up %s environment on %s", toolName(p.Tool), d.Name)
		}
	}
	if p.Tool != "" && !model.KnownTool(p.Tool) {
		return nil, fmt.Errorf("unknown tool %q", p.Tool)
	}
	j := r.newJob("env-backup", title, p)
	reply := j.clone()
	go func() {
		r.backupMu.Lock()
		defer r.backupMu.Unlock()
		j.Status = "running"
		r.save(j)
		t := r.backupEnvs(j, devs, "manual", p.Tool, p.Force)
		j.Result = mustJSON(t)
		j.Progress = j.Total
		switch {
		case t.Failed > 0 && t.Stored == 0 && t.Unchanged == 0:
			j.Status, j.Error = "failed", fmt.Sprintf("%d environment backup(s) failed", t.Failed)
		case t.Failed > 0 || t.Skipped > 0:
			j.Status = "partial"
		case t.Stored+t.Unchanged == 0:
			j.Status = "done"
			r.logf(j, "info", "No online device has an agent environment to back up")
		default:
			j.Status = "done"
		}
		r.save(j)
		r.s.events.Publish(Event{Type: "snapshots"})
	}()
	return reply, nil
}

// pruneEnvs applies the retention policy per device and tool.
func (r *jobRunner) pruneEnvs(p RetentionPolicy) (int, int64) {
	snaps, err := r.s.store.envSnapshotsLite()
	if err != nil || len(snaps) == 0 {
		return 0, 0
	}
	del := prunePlan(p, snaps, time.Now())
	var list []string
	for id := range del {
		list = append(list, id)
	}
	if err := r.s.store.DeleteEnvSnapshots(list); err != nil {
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
	return len(list), freed
}

// ---------- restore ----------

// EnvRestoreParams restore an environment backup onto a device.
type EnvRestoreParams struct {
	TargetDeviceID string   `json:"targetDeviceId"`
	Items          []string `json:"items,omitempty"` // "skills", or "skills/review"; empty = all
	Mode           string   `json:"mode"`            // add-missing | replace
}

func (r *jobRunner) envRestoreCheck(id string, q *EnvRestoreParams) (EnvSnapshot, Device, error) {
	e, err := r.s.store.EnvSnapshot(id)
	if err != nil {
		return e, Device{}, err
	}
	dev, err := r.s.findDevice(q.TargetDeviceID)
	if err != nil {
		return e, dev, fmt.Errorf("target device: %w", err)
	}
	if q.Mode == "" {
		q.Mode = agentenv.ModeAddMissing
	}
	if q.Mode != agentenv.ModeAddMissing && q.Mode != agentenv.ModeReplace {
		return e, dev, fmt.Errorf("unknown restore mode %q", q.Mode)
	}
	if !r.s.hub.Online(dev.ID) {
		return e, dev, fmt.Errorf("%s is offline: %w", dev.Name, ErrOffline)
	}
	if !r.s.blobs.Has(e.BlobSha) {
		return e, dev, errors.New("the backup file is missing on the server")
	}
	return e, dev, nil
}

// EnvRestorePlan asks the target agent what a restore would write.
func (r *jobRunner) EnvRestorePlan(ctx context.Context, id string, q EnvRestoreParams) (map[string]any, error) {
	e, dev, err := r.envRestoreCheck(id, &q)
	if err != nil {
		return nil, err
	}
	var res agentenv.Result
	if err := r.s.hub.Call(ctx, dev.ID, model.OpEnvImport, model.EnvRequest{Tool: e.Tool, BlobSha256: e.BlobSha, Items: q.Items, Mode: q.Mode, DryRun: true}, &res, 5*time.Minute); err != nil {
		return nil, envAgentErr(dev, err)
	}
	return map[string]any{"backup": e, "plan": res}, nil
}

func (r *jobRunner) StartEnvRestore(id string, q EnvRestoreParams) (*Job, error) {
	e, dev, err := r.envRestoreCheck(id, &q)
	if err != nil {
		return nil, err
	}
	j := r.newJob("env-restore", fmt.Sprintf("Restore %s environment → %s", toolName(e.Tool), dev.Name), struct {
		ID string `json:"id"`
		EnvRestoreParams
	}{id, q})
	j.Total = 1
	reply := j.clone()
	go func() {
		j.Status = "running"
		what := "everything"
		if len(q.Items) > 0 {
			what = strings.Join(q.Items, ", ")
		}
		r.logf(j, "info", "Restoring %s from the %s backup of %s on %s into %s (%s)", what,
			time.UnixMilli(e.CreatedAt).Format("2006-01-02 15:04"), toolName(e.Tool), e.DeviceName, dev.Name, modeLabel(q.Mode))
		var res agentenv.Result
		err := r.s.hub.Call(context.Background(), dev.ID, model.OpEnvImport,
			model.EnvRequest{Tool: e.Tool, BlobSha256: e.BlobSha, Items: q.Items, Mode: q.Mode}, &res, 30*time.Minute)
		j.Progress = 1
		if err != nil {
			r.fail(j, envAgentErr(dev, err))
			return
		}
		j.Result = mustJSON(res)
		for _, rule := range res.Rewrites {
			r.logf(j, "info", "Paths rewritten: %s", rule)
		}
		for _, w := range res.Warnings {
			r.logf(j, "warn", "%s", w)
		}
		r.logf(j, "info", "Wrote %d new file(s) into %s", res.Written, res.Root)
		if res.Replaced > 0 {
			r.logf(j, "info", "Replaced %d file(s); the previous versions are in %s on %s", res.Replaced, res.ReplacedDir, dev.Name)
		}
		if res.Kept > 0 {
			r.logf(j, "info", "%d file(s) on %s differ from the backup and were left as they are. Choose \"Replace changed files\" to overwrite them.", res.Kept, dev.Name)
		}
		if res.Running {
			r.logf(j, "info", "%s is running on %s; restart it to load the restored setup.", toolName(e.Tool), dev.Name)
		}
		j.Status = "done"
		if len(res.Warnings) > 0 {
			j.Status = "partial"
		}
		r.save(j)
	}()
	return reply, nil
}

func modeLabel(m string) string {
	if m == agentenv.ModeReplace {
		return "replacing changed files"
	}
	return "adding missing files only"
}

func toolName(t string) string {
	switch t {
	case model.ToolClaudeCode:
		return "Claude Code"
	case model.ToolOpenCode:
		return "OpenCode"
	case model.ToolCodex:
		return "Codex CLI"
	case model.ToolGemini:
		return "Gemini CLI"
	case model.ToolPi:
		return "Pi"
	}
	return t
}

// envSummary is "3 skills, 2 plugins, settings" for logs.
func envSummary(items []agentenv.Item) string {
	var parts []string
	for _, it := range items {
		switch {
		case it.Dir && len(it.Children) > 0:
			parts = append(parts, fmt.Sprintf("%s (%d)", it.Name, len(it.Children)))
		case it.Kind == agentenv.KindMCP:
			parts = append(parts, fmt.Sprintf("%d MCP server(s)", it.Files))
		case !it.Dir:
			parts = append(parts, it.Name)
		}
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

// remoteOnlyEnvs lists, for each device and tool in the off-site manifest
// that has no environment backup here, its newest backup.
func (s *Server) remoteOnlyEnvs(m *manifest) []EnvSnapshot {
	if m == nil {
		return nil
	}
	best := map[string]EnvSnapshot{}
	for _, e := range m.Envs {
		k := e.DeviceID + "|" + e.Tool
		if _, ok := s.store.LatestEnvSnapshot(e.DeviceID, e.Tool); ok {
			continue
		}
		if b, ok := best[k]; !ok || e.CreatedAt > b.CreatedAt {
			best[k] = e
		}
	}
	out := make([]EnvSnapshot, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	return out
}

// nextManifestEnvs mirrors nextManifestProjects for environment backups.
func nextManifestEnvs(prev *manifest, current []EnvSnapshot, keepDays int, at time.Time) []EnvSnapshot {
	out := append([]EnvSnapshot(nil), current...)
	if prev == nil {
		return out
	}
	have := map[string]bool{}
	for _, e := range current {
		have[e.ID] = true
	}
	cutoff := at.AddDate(0, 0, -keepDays).UnixMilli()
	for _, e := range prev.Envs {
		if have[e.ID] {
			continue
		}
		have[e.ID] = true
		if e.RemovedAt == 0 {
			e.RemovedAt = at.UnixMilli()
		}
		if e.RemovedAt >= cutoff {
			out = append(out, e)
		}
	}
	return out
}

// ---------- API ----------

func (s *Server) handleEnvBackups(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.EnvSnapshots(`ORDER BY created_at DESC LIMIT 2000`)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	n, bytes := s.store.envStoredBytes()
	writeJSON(w, 200, map[string]any{"backups": list, "count": n, "storedBytes": bytes, "settings": s.envSettings()})
}

func (s *Server) handleEnvBackupNow(w http.ResponseWriter, r *http.Request) {
	var p EnvBackupParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	j, err := s.jobs.StartEnvBackup(p)
	if err != nil {
		writeJobErr(w, err)
		return
	}
	writeJSON(w, 202, j)
}

func (s *Server) handleEnvRestorePlan(w http.ResponseWriter, r *http.Request) {
	var q EnvRestoreParams
	if err := readJSON(r, &q); err != nil {
		writeErr(w, 400, err)
		return
	}
	out, err := s.jobs.EnvRestorePlan(r.Context(), r.PathValue("id"), q)
	if err != nil {
		writeJobErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleEnvRestore(w http.ResponseWriter, r *http.Request) {
	var q EnvRestoreParams
	if err := readJSON(r, &q); err != nil {
		writeErr(w, 400, err)
		return
	}
	j, err := s.jobs.StartEnvRestore(r.PathValue("id"), q)
	if err != nil {
		writeJobErr(w, err)
		return
	}
	writeJSON(w, 202, j)
}

func writeJobErr(w http.ResponseWriter, err error) {
	code := 400
	if errors.Is(err, ErrOffline) {
		code = 409
	}
	writeErr(w, code, err)
}
