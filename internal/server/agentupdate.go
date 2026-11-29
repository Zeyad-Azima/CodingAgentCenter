package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Agent self-update. The server knows the hash of the agent builds it serves
// under /downloads; each agent reports the hash of the binary it runs. When
// they differ the dashboard offers an update (or the scheduler does it), and
// the agent swaps itself in place (see internal/agent/update.go).

type agentBuild struct {
	SHA  string
	Size int64
}

type agentState struct {
	SHA     string
	Blocked string
}

type buildCache struct {
	mu    sync.Mutex
	files map[string]cachedBuild
}

type cachedBuild struct {
	mod  time.Time
	size int64
	sha  string
}

// agentBuild returns the server's agent build for an os/arch.
func (s *Server) agentBuild(goos, arch string) (agentBuild, bool) {
	if s.cfg.DownloadsDir == "" || strings.ContainsAny(goos+arch, "/\\.") || goos == "" || arch == "" {
		return agentBuild{}, false
	}
	p := filepath.Join(s.cfg.DownloadsDir, "cac-agent-"+goos+"-"+arch)
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return agentBuild{}, false
	}
	c := &s.builds
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil {
		c.files = map[string]cachedBuild{}
	}
	if b, ok := c.files[p]; ok && b.mod.Equal(st.ModTime()) && b.size == st.Size() {
		return agentBuild{SHA: b.sha, Size: b.size}, true
	}
	f, err := os.Open(p)
	if err != nil {
		return agentBuild{}, false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return agentBuild{}, false
	}
	b := cachedBuild{mod: st.ModTime(), size: n, sha: hex.EncodeToString(h.Sum(nil))}
	c.files[p] = b
	return agentBuild{SHA: b.sha, Size: b.size}, true
}

func (s *Server) setAgentState(deviceID string, h model.Hello) {
	s.agentsMu.Lock()
	s.agentStates[deviceID] = agentState{SHA: h.AgentSHA, Blocked: h.UpdateBlocked}
	s.agentsMu.Unlock()
}

func (s *Server) agentStateOf(deviceID string) agentState {
	s.agentsMu.Lock()
	defer s.agentsMu.Unlock()
	return s.agentStates[deviceID]
}

// fillUpdateState sets Device.Update: "" (offline/unknown), current,
// available, blocked, manual (agent too old to update itself) or none (no
// build for that platform on the server).
func (s *Server) fillUpdateState(d *Device) {
	if !d.Online {
		return
	}
	st := s.agentStateOf(d.ID)
	if st.SHA != "" {
		d.AgentBuild = st.SHA[:12]
	}
	b, ok := s.agentBuild(d.OS, d.Arch)
	switch {
	case !ok:
		d.Update = "none"
	case st.SHA == "":
		d.Update = "manual"
	case st.SHA == b.SHA:
		d.Update = "current"
	case st.Blocked != "":
		d.Update, d.UpdateNote = "blocked", st.Blocked
	default:
		d.Update = "available"
	}
}

// StartAgentUpdate updates the given devices (all that need it when empty).
func (r *jobRunner) StartAgentUpdate(deviceIDs []string, reason string) (*Job, error) {
	if !r.updateMu.TryLock() {
		return nil, errors.New("an agent update is already running")
	}
	want := map[string]bool{}
	for _, id := range deviceIDs {
		want[id] = true
	}
	var targets []Device
	for _, d := range r.s.devicesWithState() {
		if (len(want) == 0 || want[d.ID]) && d.Update == "available" {
			targets = append(targets, d)
		}
	}
	if len(targets) == 0 {
		r.updateMu.Unlock()
		return nil, errors.New("no online agent needs an update")
	}
	title := "Update agents"
	if len(targets) == 1 {
		title = "Update agent on " + targets[0].Name
	}
	if reason == "scheduled" {
		title = "Automatic agent update"
	}
	ids := make([]string, len(targets))
	for i, d := range targets {
		ids[i] = d.ID
	}
	j := r.newJob("agent-update", title, map[string]any{"devices": ids, "reason": reason})
	j.Total = len(targets)
	reply := j.clone() // the goroutine below keeps changing j
	go func() {
		defer r.updateMu.Unlock()
		r.runAgentUpdate(j, targets)
	}()
	return reply, nil
}

func (r *jobRunner) runAgentUpdate(j *Job, targets []Device) {
	s := r.s
	j.Status = "running"
	r.save(j)
	updated, failed := 0, 0
	for _, d := range targets {
		if err := r.updateOne(d); err != nil {
			failed++
			r.logf(j, "error", "%s: %v", d.Name, err)
		} else {
			updated++
			r.logf(j, "info", "%s: updated and reconnected", d.Name)
		}
		j.Progress++
		r.save(j)
	}
	j.Result = mustJSON(map[string]int{"updated": updated, "failed": failed})
	switch {
	case failed == 0:
		j.Status = "done"
	case updated == 0:
		j.Status = "failed"
		j.Error = fmt.Sprintf("%d agent(s) could not be updated", failed)
	default:
		j.Status = "partial"
	}
	r.save(j)
	s.events.Publish(Event{Type: "devices"})
}

// updateOne asks one agent to update and waits until it reconnects running
// the new build.
func (r *jobRunner) updateOne(d Device) error {
	s := r.s
	b, ok := s.agentBuild(d.OS, d.Arch)
	if !ok {
		return fmt.Errorf("the server has no agent build for %s/%s", d.OS, d.Arch)
	}
	req := model.UpdateRequest{Path: "/downloads/cac-agent-" + d.OS + "-" + d.Arch, SHA256: b.SHA, Size: b.Size}
	var res model.UpdateResult
	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
	defer cancel()
	if err := s.hub.Call(ctx, d.ID, model.OpUpdate, req, &res, 11*time.Minute); err != nil {
		return err
	}
	if res.Current {
		return nil
	}
	// The agent re-executes itself; wait for it to say hello with the new build.
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if s.hub.Online(d.ID) && s.agentStateOf(d.ID).SHA == b.SHA {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("installed, but the agent didn't come back within 90 seconds; check its service on that machine")
}

// autoUpdateDue picks devices for a scheduled update: online, outdated, no
// job running anywhere, and not already tried for this build in 6 hours.
func (s *Server) autoUpdateDue() bool {
	if s.store.Setting("autoUpdateAgents", "1") != "1" {
		return false
	}
	need := false
	for _, d := range s.devicesWithState() {
		if d.Update != "available" {
			continue
		}
		b, _ := s.agentBuild(d.OS, d.Arch)
		key := d.ID + "|" + b.SHA
		s.agentsMu.Lock()
		last := s.updateTried[key]
		s.agentsMu.Unlock()
		if time.Since(last) > 6*time.Hour {
			need = true
		}
	}
	if !need {
		return false
	}
	jobs, _ := s.store.Jobs(20)
	for _, j := range jobs {
		if j.Status == "running" || j.Status == "queued" {
			return false
		}
	}
	return true
}

func (s *Server) markUpdateTried() {
	var keys []string
	for _, d := range s.devicesWithState() {
		if d.Update == "available" {
			b, _ := s.agentBuild(d.OS, d.Arch)
			keys = append(keys, d.ID+"|"+b.SHA)
		}
	}
	s.agentsMu.Lock()
	defer s.agentsMu.Unlock()
	for _, k := range keys {
		s.updateTried[k] = time.Now()
	}
}

func (s *Server) handleAgentUpdate(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Devices []string `json:"devices"`
	}
	if err := readJSON(r, &b); err != nil {
		writeErr(w, 400, err)
		return
	}
	j, err := s.jobs.StartAgentUpdate(b.Devices, "manual")
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, j)
}
