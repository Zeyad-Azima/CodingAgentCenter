// Package codex reads and writes OpenAI Codex CLI's session storage:
//
//	~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl   conversation
//	~/.codex/session_index.jsonl                             thread names
//	~/.codex/thread-writer-locks/<id>.lock                   held while open
//	~/.codex/state_5.sqlite                                  metadata index
//
// The rollout file is the source of truth. `codex resume <id>` falls back to
// finding the file by id when the SQLite index doesn't know it and repairs
// the index itself, so a restore only writes the rollout file and never
// touches the database.
package codex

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
	"syscall"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/common"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Entry is the bundle entry holding the conversation.
var Entry = bundle.Conversations[model.ToolCodex]

const indexEntry = "codex/session_index.jsonl"

// Adapter implements the Codex CLI rollout format.
type Adapter struct {
	Root  string // ~/.codex
	cache common.Cache
}

// New honours CODEX_HOME like Codex does.
func New(home string) *Adapter {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return &Adapter{Root: d}
	}
	return &Adapter{Root: filepath.Join(home, ".codex")}
}

func (a *Adapter) Name() string { return model.ToolCodex }

func (a *Adapter) sessions() string { return filepath.Join(a.Root, "sessions") }

// Detect reports whether Codex CLI is installed.
func (a *Adapter) Detect() model.ToolInfo {
	info := model.ToolInfo{Name: a.Name(), DataDir: a.Root}
	if st, err := os.Stat(a.sessions()); err == nil && st.IsDir() {
		info.Present = true
	}
	if p, err := exec.LookPath("codex"); err == nil {
		info.Present = true
		if out, err := exec.Command(p, "--version").Output(); err == nil {
			f := strings.Fields(string(out))
			if len(f) > 0 {
				info.Version = f[len(f)-1] // "codex-cli 0.98.0"
			}
		}
	}
	locks, _ := os.ReadDir(filepath.Join(a.Root, "thread-writer-locks"))
	for _, l := range locks {
		if id, ok := strings.CutSuffix(l.Name(), ".lock"); ok && !strings.HasPrefix(id, ".") && a.live(id) {
			info.Running = true
			break
		}
	}
	return info
}

// live reports whether a Codex process holds the session's writer lock.
// The lock is an advisory flock; probing it never creates the file.
func (a *Adapter) live(id string) bool {
	if !common.SafeID(id) {
		return false
	}
	f, err := os.Open(filepath.Join(a.Root, "thread-writer-locks", id+".lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// files returns every rollout under sessions/ (compressed .zst rollouts are
// skipped: reading them would need a third-party decoder).
func (a *Adapter) files() []string {
	var out []string
	filepath.WalkDir(a.sessions(), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// names reads session_index.jsonl: the latest name given to each thread.
func (a *Adapter) names() map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(a.Root, "session_index.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		var l struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.ID != "" && l.Name != "" {
			out[l.ID] = l.Name
		}
	}
	return out
}

// List returns every top-level conversation (subagent threads are kept in
// place but not listed on their own).
func (a *Adapter) List() ([]model.SessionMeta, error) {
	if _, err := os.Stat(a.sessions()); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	names := a.names()
	var out []model.SessionMeta
	for _, p := range a.files() {
		m, err := a.cache.Scan(p, Scan)
		if err != nil || m.MessageCount == 0 || m.SessionID == "" {
			continue
		}
		if n := names[m.SessionID]; n != "" {
			m.Title = common.Truncate(n, 90)
		}
		m.Live = a.live(m.SessionID)
		out = append(out, m)
	}
	return out, nil
}

type line struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMeta struct {
	ID     string          `json:"id"`
	Cwd    string          `json:"cwd"`
	Time   string          `json:"timestamp"`
	Source json.RawMessage `json:"source"`
}

// Scan summarises one rollout. Subagent threads return an empty SessionID.
func Scan(p string) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	m := model.SessionMeta{Tool: model.ToolCodex, SizeBytes: st.Size(), Fingerprint: common.Fingerprint(st)}
	var first string
	sub := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var l line
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch l.Type {
		case "session_meta":
			var sm sessionMeta
			if json.Unmarshal(l.Payload, &sm) == nil && m.SessionID == "" {
				m.SessionID, m.ProjectPath = sm.ID, sm.Cwd
				sub = bytes.Contains(sm.Source, []byte("sub_agent"))
			}
		case "response_item":
			var it item
			if json.Unmarshal(l.Payload, &it) != nil || it.Type != "message" {
				continue
			}
			switch it.Role {
			case "user":
				if t, ok := UserText(it.Content); ok {
					m.MessageCount++
					if first == "" {
						first = t
					}
				}
			case "assistant":
				m.MessageCount++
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
		return m, fmt.Errorf("codex: %s has no session_meta", p)
	}
	if sub {
		m.SessionID = ""
	}
	m.Title = common.Truncate(first, 90)
	if m.LastAt == 0 {
		m.LastAt = st.ModTime().UnixMilli()
	}
	return m, sc.Err()
}

type item struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// UserMarker separates context Codex injects from what the user typed.
const UserMarker = "## My request for Codex:"

var injected = regexp.MustCompile(`^\s*(<(user_instructions|environment_context|environments_instructions|apps_instructions|catalog_apps_instructions|skills_instructions|plugins_instructions|tools|collaboration_mode|multi_agent_mode|context_window|context_window_guidance|turn_aborted)>|# AGENTS\.md instructions)`)

// UserText returns what the user typed in a user message, and false when
// the message is only context Codex injected (instructions, environment).
func UserText(raw json.RawMessage) (string, bool) {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var texts []string
	images := 0
	for _, p := range parts {
		switch p.Type {
		case "input_text", "text":
			t := p.Text
			if i := strings.Index(t, UserMarker); i >= 0 {
				t = t[i+len(UserMarker):]
			} else if injected.MatchString(t) {
				continue
			}
			if t = strings.TrimSpace(t); t != "" {
				texts = append(texts, t)
			}
		case "input_image":
			images++
		}
	}
	if images > 0 {
		texts = append(texts, fmt.Sprintf("[%d image(s)]", images))
	}
	if len(texts) == 0 {
		return "", false
	}
	return strings.Join(texts, "\n"), true
}

// find returns the rollout of session id.
func (a *Adapter) find(id string) (string, error) {
	if common.SafeID(id) {
		for _, p := range a.files() {
			n := filepath.Base(p)
			if strings.HasSuffix(n, "-"+id+".jsonl") || strings.Contains(n, "-"+id+"_") {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("codex: session %s not found", id)
}

// Export packages a rollout and its thread name.
func (a *Adapter) Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error) {
	p, err := a.find(id)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	meta, err := Scan(p)
	if err != nil {
		return meta, nil, err
	}
	if meta.SessionID == "" {
		return meta, nil, fmt.Errorf("codex: %s is a subagent thread", id)
	}
	if n := a.names()[id]; n != "" {
		meta.Title = common.Truncate(n, 90)
		line, _ := json.Marshal(map[string]string{"id": id, "thread_name": n, "updated_at": time.Now().UTC().Format(time.RFC3339)})
		if err := w.Add(indexEntry, append(line, '\n')); err != nil {
			return meta, nil, err
		}
	}
	meta.Live = a.live(id)
	data, err := os.ReadFile(p)
	if err != nil {
		return meta, nil, err
	}
	if err := w.Add(Entry, data); err != nil {
		return meta, nil, err
	}
	rel, _ := filepath.Rel(a.sessions(), p)
	return meta, map[string]string{"file": filepath.ToSlash(rel)}, nil
}

var relRe = regexp.MustCompile(`^\d{4}/\d\d/\d\d/rollout-\d{4}-\d\d-\d\dT\d\d-\d\d-\d\d-`)

// Import installs a rollout, rewriting paths and resolving id collisions.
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
		res.Warnings = append(res.Warnings, common.ProjectWarning(target, "codex resume"))
	}
	if a.live(m.SessionID) {
		msg := "Codex has this session open right now"
		if !req.DryRun {
			return res, errors.New(msg + "; close it and retry")
		}
		res.Warnings = append(res.Warnings, msg+"; the restore will be refused until it exits.")
	}

	rules := rewrite.RulesFor(m.ProjectPath, target, req.PathRules)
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
		rules = append(rules, rewrite.Rule{From: m.SessionID, To: newID, Kind: "session-id"})
		rw = rewrite.New(rules)
		out = rw.JSONL(src)
	}
	res.SessionID = newID

	rel := m.Extra["file"]
	if !relRe.MatchString(rel) || strings.Contains(rel, "..") {
		t := time.UnixMilli(m.Meta.FirstAt)
		if m.Meta.FirstAt == 0 {
			t = time.Now()
		}
		rel = t.Format("2006/01/02/rollout-2006-01-02T15-04-05-") + m.SessionID + ".jsonl"
	}
	rel = strings.ReplaceAll(rel, m.SessionID, newID)
	dest := filepath.Join(a.sessions(), filepath.FromSlash(rel))

	idx := b.Files[indexEntry]
	if len(idx) > 0 {
		idx = rw.JSONL(idx)
		rw.Note("history", "thread name", "added to session_index.jsonl", 1)
	}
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
	if len(idx) > 0 {
		a.appendIndex(idx)
	}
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

// appendIndex adds thread-name lines under Codex's own lock for the file.
func (a *Adapter) appendIndex(lines []byte) {
	lock, err := os.OpenFile(filepath.Join(a.Root, "session_index.jsonl.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX) != nil {
		return
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	f, err := os.OpenFile(filepath.Join(a.Root, "session_index.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if !bytes.HasSuffix(lines, []byte("\n")) {
		lines = append(lines, '\n')
	}
	f.Write(lines)
}

func resumeCmd(project, id string) string {
	return fmt.Sprintf("cd %s && codex resume %s", common.ShellQuote(project), id)
}

// Delete removes a session that was moved to another device.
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
	if a.live(req.SessionID) {
		return res, errors.New("Codex has this session open; close it and retry")
	}
	res.Removed = []string{p}
	res.Kept = []string{"thread name in session_index.jsonl", "Codex's metadata index (state_5.sqlite), which still lists the thread until Codex notices the file is gone"}
	if req.DryRun {
		return res, nil
	}
	if err := os.Remove(p); err != nil {
		return res, err
	}
	if _, err := a.find(req.SessionID); err == nil {
		return res, errors.New("verify: the session file is still present")
	}
	res.Verified = true
	return res, nil
}
