package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// SessionRef identifies a session on a device.
type SessionRef struct {
	DeviceID  string `json:"deviceId"`
	Tool      string `json:"tool"`
	SessionID string `json:"sessionId"`
}

// BackupParams are the inputs of a backup job.
type BackupParams struct {
	Sessions []SessionRef `json:"sessions,omitempty"` // empty = everything on Devices (or all devices)
	Devices  []string     `json:"devices,omitempty"`
	Force    bool         `json:"force,omitempty"` // back up even when unchanged
	Reason   string       `json:"reason,omitempty"`
}

// RestoreParams are the inputs of a restore job and of a restore plan.
type RestoreParams struct {
	SnapshotID     string           `json:"snapshotId"`
	TargetDeviceID string           `json:"targetDeviceId"`
	TargetProject  string           `json:"targetProject,omitempty"`
	PathRules      []model.PathRule `json:"pathRules,omitempty"`
	IncludeMemory  bool             `json:"includeMemory"`
}

type jobRunner struct {
	s *Server

	transfersMu sync.Mutex
	transfers   map[string]string // transferId -> deviceId
	backupMu    sync.Mutex        // one backup job at a time
	offsiteMu   sync.Mutex        // one off-site sync or restore at a time
	updateMu    sync.Mutex        // one agent update at a time
}

func (r *jobRunner) newJob(kind, title string, params any) *Job {
	p, _ := json.Marshal(params)
	j := &Job{ID: ids.Token(8), Kind: kind, Status: "queued", Title: title, Params: p, CreatedAt: now(), Log: []JobLog{}}
	r.save(j)
	return j
}

func (r *jobRunner) save(j *Job) {
	r.s.store.SaveJob(j)
	r.s.events.Publish(Event{Type: "job", Data: j})
	r.s.alerts.jobFinished(j)
}

func (r *jobRunner) logf(j *Job, level, format string, a ...any) {
	j.Log = append(j.Log, JobLog{At: now(), Level: level, Msg: fmt.Sprintf(format, a...)})
	if len(j.Log) > 500 {
		j.Log = j.Log[len(j.Log)-500:]
	}
	r.save(j)
}

// StartBackup queues and runs a backup job in the background.
func (r *jobRunner) StartBackup(p BackupParams) *Job {
	if p.Reason == "" {
		p.Reason = "manual"
	}
	title := "Back up all sessions"
	switch {
	case len(p.Sessions) == 1:
		title = "Back up 1 session"
	case len(p.Sessions) > 1:
		title = fmt.Sprintf("Back up %d sessions", len(p.Sessions))
	case len(p.Devices) == 1:
		if d, err := r.s.store.Device(p.Devices[0]); err == nil {
			title = "Back up " + d.Name
		}
	}
	if p.Reason == "scheduled" {
		title = "Scheduled backup"
	}
	j := r.newJob("backup", title, p)
	reply := j.clone() // the goroutine below keeps changing j
	go r.runBackup(j, p)
	return reply
}

func (r *jobRunner) runBackup(j *Job, p BackupParams) {
	r.backupMu.Lock()
	defer r.backupMu.Unlock()
	j.Status = "running"
	r.save(j)

	// Resolve targets.
	var targets []Session
	all, err := r.s.store.Sessions(SessionFilter{})
	if err != nil {
		r.fail(j, err)
		return
	}
	want := map[string]bool{}
	for _, s := range p.Sessions {
		want[s.DeviceID+"|"+s.Tool+"|"+s.SessionID] = true
	}
	devs := map[string]bool{}
	for _, d := range p.Devices {
		devs[d] = true
	}
	for _, s := range all {
		if !s.Present {
			continue
		}
		if len(want) > 0 && !want[s.DeviceID+"|"+s.Tool+"|"+s.SessionID] {
			continue
		}
		if len(want) == 0 && len(devs) > 0 && !devs[s.DeviceID] {
			continue
		}
		targets = append(targets, s)
	}
	j.Total = len(targets)
	r.save(j)

	var stored, unchanged, failed, offline int
	var storedBytes int64
	for _, s := range targets {
		j.Progress++
		if !r.s.hub.Online(s.DeviceID) {
			offline++
			r.logf(j, "warn", "%s · %s skipped: device offline", s.DeviceName, short(s.ProjectPath))
			continue
		}
		if !p.Force && s.BackupCurrent {
			unchanged++
			r.save(j)
			continue
		}
		snap, skipped, err := r.backupOne(s, p.Reason)
		switch {
		case err != nil:
			failed++
			r.logf(j, "error", "%s · %s: %v", s.DeviceName, short(s.ProjectPath), err)
		case skipped:
			unchanged++
			r.save(j)
		default:
			stored++
			storedBytes += snap.SizeBytes
			r.logf(j, "info", "%s · %s → %s (%d msgs)", s.DeviceName, short(s.ProjectPath), human(snap.SizeBytes), snap.MessageCount)
		}
	}
	out := map[string]any{"stored": stored, "unchanged": unchanged, "failed": failed, "offline": offline, "bytes": storedBytes}
	if r.s.projectSettings().Enabled {
		pt := r.backupProjects(j, targets, p.Reason, p.Force)
		out["projects"] = pt
		failed += pt.Failed
	}
	// Whole-device and full backups also take each tool's own setup.
	if len(p.Sessions) == 0 && r.s.envSettings().Enabled {
		et := r.backupEnvs(j, p.Devices, p.Reason, "", p.Force)
		out["environments"] = et
		failed += et.Failed
	}
	res, _ := json.Marshal(out)
	j.Result = res
	switch {
	case failed > 0 && stored == 0 && unchanged == 0:
		j.Status = "failed"
		j.Error = fmt.Sprintf("%d session(s) failed", failed)
	case failed > 0 || offline > 0:
		j.Status = "partial"
	default:
		j.Status = "done"
	}
	r.logf(j, "info", "%d stored, %d unchanged, %d failed, %d offline", stored, unchanged, failed, offline)
	r.s.events.Publish(Event{Type: "sessions"})
	r.s.events.Publish(Event{Type: "snapshots"})
}

// backupOne exports one session and records a snapshot. skipped is true
// when the bundle is byte-identical to the latest snapshot.
func (r *jobRunner) backupOne(s Session, reason string) (Snapshot, bool, error) {
	tid := ids.Token(12)
	r.transfersMu.Lock()
	r.transfers[tid] = s.DeviceID
	r.transfersMu.Unlock()
	defer func() {
		r.transfersMu.Lock()
		delete(r.transfers, tid)
		r.transfersMu.Unlock()
	}()
	var out model.ExportResult
	err := r.s.hub.Call(context.Background(), s.DeviceID, model.OpExport,
		model.ExportRequest{Tool: s.Tool, SessionID: s.SessionID, TransferID: tid}, &out, 10*time.Minute)
	if err != nil {
		return Snapshot{}, false, err
	}
	if !r.s.blobs.Has(out.Sha256) {
		return Snapshot{}, false, fmt.Errorf("agent reported %s but the upload is missing", out.Sha256[:12])
	}
	fp := s.Fingerprint
	if out.Meta.Fingerprint != "" {
		fp = out.Meta.Fingerprint // what the agent saw while exporting
	}
	if last, ok := r.s.store.LatestSnapshot(s.DeviceID, s.Tool, s.SessionID); ok && last.BlobSha == out.Sha256 {
		if last.Fingerprint != fp {
			// Same content, newer mtime: keep the session marked as backed up.
			r.s.store.SetSnapshotFingerprint(last.ID, fp)
			last.Fingerprint = fp
		}
		return last, true, nil
	}
	dev, _ := r.s.store.Device(s.DeviceID)
	snap := Snapshot{
		ID: ids.Token(10), DeviceID: s.DeviceID, DeviceName: dev.Name, Tool: s.Tool, SessionID: s.SessionID,
		ProjectPath: out.Meta.ProjectPath, Title: out.Meta.Title, MessageCount: out.Meta.MessageCount,
		SizeBytes: out.Size, BlobSha: out.Sha256, Fingerprint: fp, Home: dev.Home, Reason: reason, CreatedAt: now(),
	}
	if snap.ProjectPath == "" {
		snap.ProjectPath = s.ProjectPath
	}
	if err := r.s.store.AddSnapshot(snap); err != nil {
		return snap, false, err
	}
	r.s.index.Kick()
	return snap, false, nil
}

// acceptTransfer validates an upload slot for a device (single use).
func (r *jobRunner) acceptTransfer(tid, deviceID string) bool {
	r.transfersMu.Lock()
	defer r.transfersMu.Unlock()
	d, ok := r.transfers[tid]
	return ok && d == deviceID
}

// importRequest builds the agent request for a restore.
func (r *jobRunner) importRequest(p RestoreParams, dryRun bool) (model.ImportRequest, Snapshot, Device, error) {
	snap, err := r.s.store.Snapshot(p.SnapshotID)
	if err != nil {
		return model.ImportRequest{}, snap, Device{}, fmt.Errorf("snapshot not found")
	}
	dev, err := r.s.store.Device(p.TargetDeviceID)
	if err != nil {
		return model.ImportRequest{}, snap, dev, fmt.Errorf("target device not found")
	}
	rules := p.PathRules
	if len(rules) == 0 && snap.Home != "" && dev.Home != "" && snap.Home != dev.Home {
		rules = []model.PathRule{{From: snap.Home, To: dev.Home}}
	}
	return model.ImportRequest{
		Tool: snap.Tool, BlobSha256: snap.BlobSha, PathRules: rules,
		TargetProject: strings.TrimRight(p.TargetProject, "/"), IncludeMemory: p.IncludeMemory, DryRun: dryRun,
	}, snap, dev, nil
}

// Plan asks the target agent for a dry-run of the restore.
func (r *jobRunner) Plan(ctx context.Context, p RestoreParams) (map[string]any, error) {
	req, snap, dev, err := r.importRequest(p, true)
	if err != nil {
		return nil, err
	}
	var res model.ImportResult
	if err := r.s.hub.Call(ctx, dev.ID, model.OpImport, req, &res, 3*time.Minute); err != nil {
		return nil, err
	}
	return map[string]any{"plan": res, "pathRules": req.PathRules, "snapshot": snap, "target": dev}, nil
}

// StartRestore runs a restore job.
func (r *jobRunner) StartRestore(p RestoreParams) (*Job, error) {
	req, snap, dev, err := r.importRequest(p, false)
	if err != nil {
		return nil, err
	}
	j := r.newJob("restore", fmt.Sprintf("Restore %s → %s", short(snap.ProjectPath), dev.Name), p)
	j.Total = 1
	reply := j.clone() // the goroutine below keeps changing j
	go func() {
		j.Status = "running"
		r.logf(j, "info", "Sending snapshot %s (%s) to %s", snap.ID, human(snap.SizeBytes), dev.Name)
		var res model.ImportResult
		err := r.s.hub.Call(context.Background(), dev.ID, model.OpImport, req, &res, 15*time.Minute)
		j.Progress = 1
		if err != nil {
			r.fail(j, err)
			return
		}
		b, _ := json.Marshal(res)
		j.Result = b
		for _, w := range res.Warnings {
			r.logf(j, "warn", "%s", w)
		}
		switch {
		case res.Skipped:
			r.logf(j, "info", "Already present on %s; nothing written", dev.Name)
		case res.NewID:
			r.logf(j, "info", "Session id collided; restored as %s", res.SessionID)
		}
		if res.Verified || res.Skipped {
			j.Status = "done"
			r.logf(j, "info", "Verified on %s. Resume with: %s", dev.Name, res.ResumeCommand)
		} else {
			j.Status = "failed"
			j.Error = "restore could not be verified"
			r.save(j)
		}
		r.s.events.Publish(Event{Type: "sessions"})
	}()
	return reply, nil
}

func (r *jobRunner) fail(j *Job, err error) {
	j.Status = "failed"
	j.Error = err.Error()
	r.logf(j, "error", "%v", err)
}

// scheduler runs automatic backups.
func (r *jobRunner) scheduler(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r.s.alerts.check()
		if r.s.retentionDue() {
			r.StartPrune("scheduled")
		}
		if r.s.autoUpdateDue() {
			r.s.markUpdateTried()
			r.StartAgentUpdate(nil, "scheduled")
		}
		if r.s.offsiteDue() {
			r.StartOffsiteSync("scheduled")
		}
		mins, _ := strconv.Atoi(r.s.store.Setting("autoBackupMinutes", "60"))
		if mins <= 0 || time.Since(last) < time.Duration(mins)*time.Minute {
			continue
		}
		last = time.Now()
		st := r.s.store.Stats()
		if st.Unprotected+st.OutOfDate == 0 && !r.s.projectBackupDue() && !r.envChanged() {
			continue
		}
		r.StartBackup(BackupParams{Reason: "scheduled"})
	}
}

func short(p string) string {
	parts := strings.Split(strings.TrimRight(p, "/"), "/")
	if len(parts) <= 2 {
		return p
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// clone copies a job for an HTTP reply while its goroutine keeps updating
// the original.
func (j *Job) clone() *Job {
	c := *j
	c.Log = append([]JobLog(nil), j.Log...)
	return &c
}
