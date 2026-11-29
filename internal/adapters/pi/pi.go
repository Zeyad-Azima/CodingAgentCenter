// Package pi reads and writes the pi coding agent's session storage:
//
//	~/.pi/agent/sessions/--<cwd with / replaced by ->--/<time>_<id>.jsonl
//
// Each session is one self-contained JSONL file: a header line
// {"type":"session","version":3,"id","timestamp","cwd"} followed by entries
// that form a tree through id/parentId. There is no index to update; pi finds
// sessions by scanning the folder for the current directory.
package pi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/common"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/procs"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Entry is the bundle entry holding the conversation.
var Entry = bundle.Conversations[model.ToolPi]

// Adapter implements the pi session format.
type Adapter struct {
	AgentDir string // ~/.pi/agent
	Sessions string // where session files live
	// Flat is true when the user pointed pi at a custom session folder; pi
	// then keeps every session directly in it instead of one folder per cwd.
	Flat  bool
	cache common.Cache
}

// New honours PI_CODING_AGENT_DIR, PI_CODING_AGENT_SESSION_DIR and the
// sessionDir setting, like pi itself.
func New(home string) *Adapter {
	a := &Adapter{AgentDir: filepath.Join(home, ".pi", "agent")}
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		a.AgentDir = d
	}
	a.Sessions = filepath.Join(a.AgentDir, "sessions")
	var s struct {
		SessionDir string `json:"sessionDir"`
	}
	if b, err := os.ReadFile(filepath.Join(a.AgentDir, "settings.json")); err == nil && json.Unmarshal(b, &s) == nil && s.SessionDir != "" {
		a.Sessions, a.Flat = expand(s.SessionDir, home), true
	}
	if d := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		a.Sessions, a.Flat = expand(d, home), true
	}
	return a
}

func expand(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[1:])
	}
	return p
}

func (a *Adapter) Name() string { return model.ToolPi }

// Detect reports whether pi is installed.
func (a *Adapter) Detect() model.ToolInfo {
	info := model.ToolInfo{Name: a.Name(), DataDir: a.AgentDir}
	if st, err := os.Stat(a.Sessions); err == nil && st.IsDir() {
		info.Present = true
		// "pi" is a short name other programs could use, so only ask it for
		// a version when pi's own data folder exists.
		if p, err := exec.LookPath("pi"); err == nil {
			if out, err := exec.Command(p, "--version").Output(); err == nil {
				info.Version = strings.TrimSpace(strings.Fields(string(out) + " ")[0])
			}
		}
	}
	info.Running = len(a.running()) > 0
	return info
}

func (a *Adapter) running() []procs.Proc { return procs.Find("pi") }

// ProjectDir is the folder name pi uses for a working directory.
func ProjectDir(cwd string) string {
	s := strings.TrimLeft(cwd, `/\`)
	s = strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(s)
	return "--" + s + "--"
}

// files returns every session file.
func (a *Adapter) files() []string {
	var out []string
	top, err := os.ReadDir(a.Sessions)
	if err != nil {
		return nil
	}
	for _, e := range top {
		p := filepath.Join(a.Sessions, e.Name())
		if e.IsDir() {
			sub, _ := os.ReadDir(p)
			for _, f := range sub {
				if !f.IsDir() && strings.HasSuffix(f.Name(), ".jsonl") {
					out = append(out, filepath.Join(p, f.Name()))
				}
			}
		} else if strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, p)
		}
	}
	return out
}

// List scans every session file.
func (a *Adapter) List() ([]model.SessionMeta, error) {
	if _, err := os.Stat(a.Sessions); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	running := a.running()
	now := time.Now().UnixMilli()
	var out []model.SessionMeta
	for _, p := range a.files() {
		m, err := a.cache.Scan(p, Scan)
		if err != nil || m.MessageCount == 0 {
			continue
		}
		m.Live = now-m.LastAt < 3*60*1000 && procs.InDir(running, m.ProjectPath)
		out = append(out, m)
	}
	return out, nil
}

// Scan summarises one session file.
func Scan(p string) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	m := model.SessionMeta{Tool: model.ToolPi, SizeBytes: st.Size(), Fingerprint: common.Fingerprint(st)}
	var firstPrompt, name string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var l struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Cwd       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
			Name      string `json:"name"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch l.Type {
		case "session":
			m.SessionID, m.ProjectPath = l.ID, l.Cwd
		case "session_info":
			if l.Name != "" {
				name = l.Name
			}
		case "message":
			if l.Message.Role == "user" || l.Message.Role == "assistant" {
				m.MessageCount++
			}
			if l.Message.Role == "user" && firstPrompt == "" {
				firstPrompt = Text(l.Message.Content)
			}
		}
		if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
			ms := t.UnixMilli()
			if m.FirstAt == 0 || ms < m.FirstAt {
				m.FirstAt = ms
			}
			if ms > m.LastAt {
				m.LastAt = ms
			}
		}
	}
	if m.SessionID == "" {
		return m, fmt.Errorf("pi: %s has no session header", p)
	}
	m.Title = common.Truncate(name, 90)
	if m.Title == "" {
		m.Title = common.Truncate(firstPrompt, 90)
	}
	if m.LastAt == 0 {
		m.LastAt = st.ModTime().UnixMilli()
	}
	return m, sc.Err()
}

// Text joins the text blocks of a message's content (a string or blocks).
func Text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// find returns the file of session id.
func (a *Adapter) find(id string) (string, error) {
	if common.SafeID(id) {
		for _, p := range a.files() {
			if strings.HasSuffix(filepath.Base(p), "_"+id+".jsonl") {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("pi: session %s not found", id)
}

// Export packages a session (one file; images are inline).
func (a *Adapter) Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error) {
	p, err := a.find(id)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	meta, err := Scan(p)
	if err != nil {
		return meta, nil, err
	}
	meta.Live = time.Now().UnixMilli()-meta.LastAt < 3*60*1000 && procs.InDir(a.running(), meta.ProjectPath)
	data, err := os.ReadFile(p)
	if err != nil {
		return meta, nil, err
	}
	if err := w.Add(Entry, data); err != nil {
		return meta, nil, err
	}
	return meta, map[string]string{"file": filepath.Base(p), "projectDir": filepath.Base(filepath.Dir(p))}, nil
}

var stampRe = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[\d-]+Z$`)

// Import installs a session, rewriting paths and resolving id collisions.
func (a *Adapter) Import(b *bundle.Bundle, req model.ImportRequest) (model.ImportResult, error) {
	m := b.Manifest
	res := model.ImportResult{DryRun: req.DryRun, OriginalID: m.SessionID, SessionID: m.SessionID, Collision: "none"}
	src := b.Files[Entry]
	if len(src) == 0 {
		return res, errors.New("bundle has no " + Entry)
	}
	if !common.SafeID(m.SessionID) {
		return res, fmt.Errorf("invalid session id %q", m.SessionID)
	}
	target := req.TargetProject
	if target == "" {
		target = rewrite.MapPath(m.ProjectPath, req.PathRules)
	}
	res.ProjectPath = target
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		res.ProjectExists = true
	} else {
		res.Warnings = append(res.Warnings, common.ProjectWarning(target, "pi --session"))
	}
	if procs.InDir(a.running(), target) {
		msg := "pi is running in " + target + " right now"
		if !req.DryRun {
			return res, errors.New(msg + "; close it and retry")
		}
		res.Warnings = append(res.Warnings, msg+"; the restore will be refused until it exits.")
	}

	rules := rewrite.RulesFor(m.ProjectPath, target, req.PathRules)
	rules = append(rules, rewrite.Rule{From: ProjectDir(m.ProjectPath), To: ProjectDir(target), Kind: "project-dir"})
	rw := rewrite.New(rules)
	out := rw.JSONL(src)

	newID := m.SessionID
	if existing, err := a.find(m.SessionID); err == nil {
		cur, _ := os.ReadFile(existing)
		if bytes.Equal(bytes.TrimSpace(cur), bytes.TrimSpace(out)) {
			res.Collision, res.Skipped = "identical", true
			res.Changes = rw.Changes()
			res.Warnings = append(res.Warnings, "An identical copy of this session already exists here; nothing to do.")
			res.ResumeCommand = resumeCmd(target, m.SessionID)
			return res, nil
		}
		res.Collision, res.NewID = "different", true
		newID = ids.UUID()
		rw = rewrite.New(append(rules, rewrite.Rule{From: m.SessionID, To: newID, Kind: "session-id"}))
		out = rw.JSONL(src)
	}
	res.SessionID = newID

	stamp := strings.SplitN(m.Extra["file"], "_", 2)[0]
	if !stampRe.MatchString(stamp) {
		t := time.UnixMilli(m.Meta.FirstAt).UTC()
		if m.Meta.FirstAt == 0 {
			t = time.Now().UTC()
		}
		stamp = strings.NewReplacer(":", "-", ".", "-").Replace(t.Format("2006-01-02T15:04:05.000Z"))
	}
	dir := a.Sessions
	if !a.Flat {
		dir = filepath.Join(a.Sessions, ProjectDir(target))
		if old := m.Extra["projectDir"]; old != "" && old != filepath.Base(dir) {
			rw.Note("project-dir", old, filepath.Base(dir), 1)
		}
	}
	dest := filepath.Join(dir, stamp+"_"+newID+".jsonl")

	res.Changes = rw.Changes()
	res.ResumeCommand = resumeCmd(target, newID)
	res.MessagesLoaded = m.Meta.MessageCount
	if req.DryRun {
		res.FilesWritten = 1
		return res, nil
	}
	n, err := common.WriteAll([]common.File{{Path: dest, Data: out}})
	if err != nil {
		return res, err
	}
	res.FilesWritten = n
	v, err := Scan(dest)
	if err != nil {
		return res, fmt.Errorf("verify: %w", err)
	}
	if v.SessionID != newID || v.MessageCount != m.Meta.MessageCount || v.ProjectPath != target {
		return res, fmt.Errorf("verify failed: id=%s messages=%d/%d cwd=%s", v.SessionID, v.MessageCount, m.Meta.MessageCount, v.ProjectPath)
	}
	res.Verified = true
	return res, nil
}

func resumeCmd(project, id string) string {
	return fmt.Sprintf("cd %s && pi --session %s", common.ShellQuote(project), id)
}

// Delete removes a session that was moved to another device, refusing when
// it changed since the verified export or pi is running in its folder.
func (a *Adapter) Delete(req model.DeleteRequest) (model.DeleteResult, error) {
	res := model.DeleteResult{DryRun: req.DryRun}
	if !common.SafeID(req.SessionID) {
		return res, fmt.Errorf("invalid session id %q", req.SessionID)
	}
	p, err := a.find(req.SessionID)
	if err != nil {
		return res, err
	}
	m, err := Scan(p)
	if err != nil {
		return res, err
	}
	if m.Fingerprint != req.ExpectFingerprint {
		return res, errors.New("the session changed after it was copied, so it was not deleted; copy it again to pick up the new messages")
	}
	if procs.InDir(a.running(), m.ProjectPath) && time.Now().UnixMilli()-m.LastAt < 3*60*1000 {
		return res, fmt.Errorf("pi has this session open in %s; close it and retry", m.ProjectPath)
	}
	res.Removed = []string{p}
	if req.DryRun {
		return res, nil
	}
	if err := os.Remove(p); err != nil {
		return res, err
	}
	if !a.Flat {
		os.Remove(filepath.Dir(p)) // only when now empty
	}
	if _, err := a.find(req.SessionID); err == nil {
		return res, errors.New("verify: the session file is still present")
	}
	res.Verified = true
	return res, nil
}
