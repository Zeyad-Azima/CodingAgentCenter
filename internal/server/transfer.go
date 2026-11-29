package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/folder"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Transfer modes.
const (
	ModeCopy = "copy" // source kept
	ModeMove = "move" // source deleted once the target verified the copy
)

// TransferParams are the inputs of a copy or move job.
type TransferParams struct {
	Mode           string           `json:"mode"`
	Source         SessionRef       `json:"source"`
	TargetDeviceID string           `json:"targetDeviceId"`
	TargetProject  string           `json:"targetProject,omitempty"`
	PathRules      []model.PathRule `json:"pathRules,omitempty"`
	IncludeMemory  bool             `json:"includeMemory"`
	Folder         *FolderOptions   `json:"folder,omitempty"` // also bring the project folder
}

// FolderOptions control a project-folder transfer.
type FolderOptions struct {
	Mode     string `json:"mode"`     // folder.ModeGit | folder.ModeAll
	IfExists string `json:"ifExists"` // folder.IfExistsSkip | folder.IfExistsAddMissing
}

// TransferResult is stored as the job result. The import fields are inlined so
// clients that understand restore results can read it unchanged.
type TransferResult struct {
	model.ImportResult
	Mode           string         `json:"mode"`
	SnapshotID     string         `json:"snapshotId"`
	SourceDeleted  bool           `json:"sourceDeleted"`
	SourceKept     string         `json:"sourceKept,omitempty"` // why a move kept the source
	Removed        []string       `json:"removed,omitempty"`
	Kept           []string       `json:"kept,omitempty"`
	TargetDeviceID string         `json:"targetDeviceId"`
	FolderScan     *folder.Scan   `json:"folderScan,omitempty"`
	Folder         *folder.Result `json:"folder,omitempty"`
}

// findSession looks up the current inventory record for a session.
func (r *jobRunner) findSession(ref SessionRef) (Session, error) {
	list, err := r.s.store.Sessions(SessionFilter{DeviceID: ref.DeviceID, Tool: ref.Tool})
	if err != nil {
		return Session{}, err
	}
	for _, s := range list {
		if s.SessionID == ref.SessionID {
			if !s.Present {
				return s, errors.New("this session is no longer on its device")
			}
			return s, nil
		}
	}
	return Session{}, errors.New("session not found")
}

// checkTransfer validates a copy or move before anything is exported.
func (r *jobRunner) checkTransfer(p TransferParams) (Session, Device, error) {
	if p.Mode != ModeCopy && p.Mode != ModeMove {
		return Session{}, Device{}, fmt.Errorf("mode must be %q or %q", ModeCopy, ModeMove)
	}
	if f := p.Folder; f != nil {
		if f.Mode != "" && f.Mode != folder.ModeGit && f.Mode != folder.ModeAll {
			return Session{}, Device{}, fmt.Errorf("unknown folder mode %q", f.Mode)
		}
		if f.IfExists != "" && f.IfExists != folder.IfExistsSkip && f.IfExists != folder.IfExistsAddMissing {
			return Session{}, Device{}, fmt.Errorf("unknown folder policy %q", f.IfExists)
		}
	}
	s, err := r.findSession(p.Source)
	if err != nil {
		return s, Device{}, err
	}
	dev, err := r.s.store.Device(p.TargetDeviceID)
	if err != nil {
		return s, dev, errors.New("target device not found")
	}
	if !r.s.hub.Online(s.DeviceID) {
		return s, dev, fmt.Errorf("%s is offline: %w", s.DeviceName, ErrOffline)
	}
	if !r.s.hub.Online(dev.ID) {
		return s, dev, fmt.Errorf("%s is offline: %w", dev.Name, ErrOffline)
	}
	if dev.ID == s.DeviceID {
		tp := strings.TrimRight(p.TargetProject, "/")
		if tp == "" || tp == strings.TrimRight(s.ProjectPath, "/") {
			return s, dev, errors.New("the session is already in that project on this device; pick another device or project path")
		}
	}
	if p.Mode == ModeMove && s.Live {
		return s, dev, fmt.Errorf("the session is open on %s right now; close it before moving", s.DeviceName)
	}
	return s, dev, nil
}

// targetPath is where the project lives on the target: the explicit path,
// else the source path with the source home swapped for the target's.
func (r *jobRunner) targetPath(s Session, dev Device, p TransferParams) string {
	if tp := strings.TrimRight(p.TargetProject, "/"); tp != "" {
		return tp
	}
	rules := p.PathRules
	if len(rules) == 0 {
		if src, err := r.s.store.Device(s.DeviceID); err == nil && src.Home != "" && dev.Home != "" && src.Home != dev.Home {
			rules = []model.PathRule{{From: src.Home, To: dev.Home}}
		}
	}
	return rewrite.MapPath(s.ProjectPath, rules)
}

// FolderPlan previews a project-folder transfer: what the source would send
// and what is at the target path now.
func (r *jobRunner) FolderPlan(ctx context.Context, p TransferParams) (map[string]any, error) {
	s, err := r.findSession(p.Source)
	if err != nil {
		return nil, err
	}
	dev, err := r.s.store.Device(p.TargetDeviceID)
	if err != nil {
		return nil, errors.New("target device not found")
	}
	mode := folder.ModeGit
	if p.Folder != nil && p.Folder.Mode != "" {
		mode = p.Folder.Mode
	}
	out := map[string]any{"sourcePath": s.ProjectPath, "targetPath": r.targetPath(s, dev, p)}
	var sc folder.Scan
	if err := r.s.hub.Call(ctx, s.DeviceID, model.OpFolderScan, model.FolderRequest{Path: s.ProjectPath, Mode: mode}, &sc, 2*time.Minute); err != nil {
		out["sourceError"] = err.Error()
	} else {
		out["source"] = sc
	}
	var c folder.Check
	if err := r.s.hub.Call(ctx, dev.ID, model.OpFolderCheck, model.FolderRequest{Path: out["targetPath"].(string)}, &c, time.Minute); err != nil {
		out["targetError"] = err.Error()
	} else {
		out["target"] = c
	}
	return out, nil
}

// Prepare backs up the source session so the dashboard can dry-run the
// transfer against a snapshot. Unchanged sessions reuse the latest snapshot.
func (r *jobRunner) Prepare(p TransferParams) (Snapshot, error) {
	if p.Mode != ModeCopy && p.Mode != ModeMove {
		return Snapshot{}, fmt.Errorf("mode must be %q or %q", ModeCopy, ModeMove)
	}
	s, err := r.findSession(p.Source)
	if err != nil {
		return Snapshot{}, err
	}
	if !r.s.hub.Online(s.DeviceID) {
		return Snapshot{}, fmt.Errorf("%s is offline: %w", s.DeviceName, ErrOffline)
	}
	snap, _, err := r.backupOne(s, "pre-"+p.Mode)
	if err == nil {
		r.s.events.Publish(Event{Type: "snapshots"})
		r.s.events.Publish(Event{Type: "sessions"})
	}
	return snap, err
}

// StartTransfer queues a copy or move job.
func (r *jobRunner) StartTransfer(p TransferParams) (*Job, error) {
	s, dev, err := r.checkTransfer(p)
	if err != nil {
		return nil, err
	}
	verb := "Copy"
	if p.Mode == ModeMove {
		verb = "Move"
	}
	j := r.newJob(p.Mode, fmt.Sprintf("%s %s · %s → %s", verb, short(s.ProjectPath), s.DeviceName, dev.Name), p)
	j.Total = 2
	if p.Folder != nil {
		j.Total += 2
	}
	if p.Mode == ModeMove {
		j.Total++
	}
	reply := j.clone() // the goroutine below keeps changing j
	go r.runTransfer(j, p, s, dev)
	return reply, nil
}

func (r *jobRunner) runTransfer(j *Job, p TransferParams, s Session, dev Device) {
	j.Status = "running"
	r.save(j)
	defer func() {
		r.s.events.Publish(Event{Type: "sessions"})
		r.s.events.Publish(Event{Type: "snapshots"})
	}()
	res := TransferResult{Mode: p.Mode, TargetDeviceID: dev.ID}
	finish := func() {
		b, _ := json.Marshal(res)
		j.Result = b
		r.save(j)
	}

	// 1. Fresh backup of the source. A move deletes from this exact state.
	r.logf(j, "info", "Backing up %s on %s", short(s.ProjectPath), s.DeviceName)
	snap, _, err := r.backupOne(s, "pre-"+p.Mode)
	j.Progress = 1
	if err != nil {
		r.fail(j, fmt.Errorf("backup of the source failed, nothing was changed: %w", err))
		return
	}
	res.SnapshotID = snap.ID
	r.logf(j, "info", "Snapshot %s · %s · %d messages", snap.ID, human(snap.SizeBytes), snap.MessageCount)
	target := r.targetPath(s, dev, p)

	// Optional: the project folder goes first, so the conversation lands in
	// a folder that exists. A failure here leaves both sides as they were.
	if p.Folder != nil {
		fres, scan, err := r.transferFolder(j, s, dev, target, *p.Folder)
		res.FolderScan, res.Folder = scan, fres
		if err != nil {
			finish()
			r.fail(j, fmt.Errorf("project folder: %w; the conversation was not copied and the source was not touched", err))
			return
		}
	}

	// 2. Write and verify on the target.
	req, _, _, err := r.importRequest(RestoreParams{
		SnapshotID: snap.ID, TargetDeviceID: dev.ID, TargetProject: target,
		PathRules: p.PathRules, IncludeMemory: p.IncludeMemory,
	}, false)
	if err != nil {
		r.fail(j, err)
		return
	}
	r.logf(j, "info", "Writing the conversation to %s", dev.Name)
	var imp model.ImportResult
	err = r.s.hub.Call(context.Background(), dev.ID, model.OpImport, req, &imp, 15*time.Minute)
	j.Progress++
	if err != nil {
		r.fail(j, fmt.Errorf("%s: %w; the source was not touched", dev.Name, err))
		return
	}
	res.ImportResult = imp
	for _, w := range imp.Warnings {
		r.logf(j, "warn", "%s", w)
	}
	switch {
	case imp.Skipped:
		r.logf(j, "info", "%s already has an identical copy; nothing written", dev.Name)
	case !imp.Verified:
		finish()
		r.fail(j, fmt.Errorf("the copy on %s could not be verified; the source was not touched", dev.Name))
		return
	case imp.NewID:
		r.logf(j, "info", "Session id collided on %s; the copy got id %s", dev.Name, imp.SessionID)
	}
	r.logf(j, "info", "Verified on %s. Resume with: %s", dev.Name, imp.ResumeCommand)

	if p.Mode == ModeCopy {
		j.Status = "done"
		finish()
		return
	}

	// Never delete the only copy: if the target reported the source session
	// itself (same device, same id, nothing written), the move stops here.
	if dev.ID == s.DeviceID && imp.SessionID == s.SessionID {
		res.SourceKept = "the target reported the original session itself as the copy"
		j.Status = "failed"
		j.Error = "Nothing was moved: " + res.SourceKept + ". The original was kept."
		r.logf(j, "error", "%s", j.Error)
		finish()
		return
	}

	// 3. Move: delete the source, but only if it is still exactly what was
	// copied. The agent re-checks the fingerprint and that it is not open.
	r.logf(j, "info", "Removing the original from %s", s.DeviceName)
	var del model.DeleteResult
	err = r.s.hub.Call(context.Background(), s.DeviceID, model.OpDelete, model.DeleteRequest{
		Tool: s.Tool, SessionID: s.SessionID, ExpectFingerprint: snap.Fingerprint,
	}, &del, 2*time.Minute)
	j.Progress++
	res.Removed, res.Kept = del.Removed, del.Kept
	if err != nil || !del.Verified {
		if err == nil {
			err = errors.New("the original is still present")
		}
		res.SourceKept = err.Error()
		j.Status = "partial"
		j.Error = "Copied, but the original was kept: " + err.Error()
		r.logf(j, "warn", "%s", j.Error)
		finish()
		return
	}
	res.SourceDeleted = true
	r.logf(j, "info", "Removed from %s (%d item(s)); backup %s keeps the original", s.DeviceName, len(del.Removed), snap.ID)
	if p.Folder != nil {
		r.logf(j, "info", "The project folder stays on %s; delete it there yourself once you no longer need it", s.DeviceName)
	}
	j.Status = "done"
	finish()
}

// transferFolder packs the project folder on the source, uploads it and
// unpacks it on the target. The packed copy is deleted from the server
// afterwards; it is a transfer, not a backup.
func (r *jobRunner) transferFolder(j *Job, s Session, dev Device, target string, o FolderOptions) (*folder.Result, *folder.Scan, error) {
	if o.Mode == "" {
		o.Mode = folder.ModeGit
	}
	if o.IfExists == "" {
		o.IfExists = folder.IfExistsSkip
	}
	if s.Live {
		r.logf(j, "warn", "The session is open on %s, so files may change while they are copied", s.DeviceName)
	}
	r.logf(j, "info", "Packing %s on %s", s.ProjectPath, s.DeviceName)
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
	err := r.s.hub.Call(context.Background(), s.DeviceID, model.OpFolderExport,
		model.FolderRequest{Path: s.ProjectPath, Mode: o.Mode, TransferID: tid}, &ex, 60*time.Minute)
	j.Progress++
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if !r.s.store.BlobReferenced(ex.Sha256) {
			r.s.blobs.Remove(ex.Sha256)
		}
	}()
	if !r.s.blobs.Has(ex.Sha256) {
		return nil, &ex.Scan, errors.New("the upload is missing on the server")
	}
	for _, w := range ex.Scan.Warnings {
		r.logf(j, "warn", "%s", w)
	}
	r.logf(j, "info", "Packed %d files (%s, %s compressed)", ex.Scan.Files, human(ex.Scan.Bytes), human(ex.Size))
	if len(ex.Scan.Skipped) > 0 {
		r.logf(j, "info", "Left out: %s", strings.Join(capList(ex.Scan.Skipped, 8), ", "))
	}

	r.logf(j, "info", "Unpacking into %s on %s", target, dev.Name)
	var fr folder.Result
	err = r.s.hub.Call(context.Background(), dev.ID, model.OpFolderImport,
		model.FolderRequest{Path: target, BlobSha256: ex.Sha256, IfExists: o.IfExists}, &fr, 60*time.Minute)
	j.Progress++
	if err != nil {
		return nil, &ex.Scan, err
	}
	for _, w := range fr.Warnings {
		r.logf(j, "warn", "%s", w)
	}
	switch {
	case fr.Skipped:
		r.logf(j, "info", "%s already has files in %s; left it as it is", dev.Name, target)
	case fr.Existing > 0:
		r.logf(j, "info", "Added %d files (%s); %d were already there and were not touched", fr.Written, human(fr.Bytes), fr.Existing)
	default:
		r.logf(j, "info", "Wrote %d files (%s)", fr.Written, human(fr.Bytes))
	}
	return &fr, &ex.Scan, nil
}

func capList(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	return append(append([]string{}, xs[:n]...), fmt.Sprintf("and %d more", len(xs)-n))
}
