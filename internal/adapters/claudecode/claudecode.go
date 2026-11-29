// Package claudecode reads and writes Claude Code's native session storage:
//
//	~/.claude/projects/<encoded cwd>/<sessionId>.jsonl   conversation
//	~/.claude/projects/<encoded cwd>/<sessionId>/        subagents, tool results
//	~/.claude/projects/<encoded cwd>/memory/             per-project memory
//	~/.claude/file-history/<sessionId>/                  edit snapshots (rewind)
//	~/.claude/history.jsonl                              prompt history
//	~/.claude/sessions/<pid>.json                        live process registry
package claudecode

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
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/procs"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Adapter implements the Claude Code storage format.
type Adapter struct {
	Root string // ~/.claude

	mu    sync.Mutex
	cache map[string]model.SessionMeta // path -> meta, keyed by fingerprint
}

// New returns an adapter rooted at $CLAUDE_CONFIG_DIR or ~/.claude.
func New(home string) *Adapter {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return &Adapter{Root: d}
	}
	return &Adapter{Root: filepath.Join(home, ".claude")}
}

func (a *Adapter) Name() string { return model.ToolClaudeCode }

func (a *Adapter) projects() string { return filepath.Join(a.Root, "projects") }

// Detect reports whether Claude Code is installed.
func (a *Adapter) Detect() model.ToolInfo {
	info := model.ToolInfo{Name: a.Name(), DataDir: a.Root}
	if st, err := os.Stat(a.projects()); err == nil && st.IsDir() {
		info.Present = true
	}
	if p, err := exec.LookPath("claude"); err == nil {
		info.Present = true
		if out, err := exec.Command(p, "--version").Output(); err == nil {
			info.Version = strings.TrimSpace(strings.SplitN(string(out), " ", 2)[0])
		}
	}
	info.Running = len(a.liveSessions()) > 0
	return info
}

// liveSessions maps sessionId -> cwd for Claude processes that are alive.
func (a *Adapter) liveSessions() map[string]string {
	out := map[string]string{}
	entries, _ := os.ReadDir(filepath.Join(a.Root, "sessions"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(a.Root, "sessions", e.Name()))
		if err != nil {
			continue
		}
		var s struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal(b, &s) != nil || s.SessionID == "" {
			continue
		}
		if procs.Alive(s.PID) {
			out[s.SessionID] = s.Cwd
		}
	}
	return out
}

// List scans every project folder for top-level session files.
func (a *Adapter) List() ([]model.SessionMeta, error) {
	live := a.liveSessions()
	dirs, err := os.ReadDir(a.projects())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []model.SessionMeta
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(a.projects(), d.Name()))
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			p := filepath.Join(a.projects(), d.Name(), f.Name())
			m, err := a.cachedScan(p)
			if err != nil || m.MessageCount == 0 {
				continue
			}
			if _, ok := live[m.SessionID]; ok {
				m.Live = true
			}
			out = append(out, m)
		}
	}
	return out, nil
}

// cachedScan avoids re-parsing unchanged session files on every inventory.
func (a *Adapter) cachedScan(p string) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	fp := fmt.Sprintf("%d-%d", st.Size(), st.ModTime().UnixNano())
	a.mu.Lock()
	if a.cache == nil {
		a.cache = map[string]model.SessionMeta{}
	}
	if m, ok := a.cache[p]; ok && m.Fingerprint == fp {
		a.mu.Unlock()
		return m, nil
	}
	a.mu.Unlock()
	m, err := scanSession(p)
	if err == nil {
		a.mu.Lock()
		a.cache[p] = m
		a.mu.Unlock()
	}
	return m, err
}

// scanSession reads one session file and summarises it.
func scanSession(p string) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	f, err := os.Open(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	defer f.Close()
	m := model.SessionMeta{
		Tool:        model.ToolClaudeCode,
		SessionID:   strings.TrimSuffix(filepath.Base(p), ".jsonl"),
		SizeBytes:   st.Size(),
		Fingerprint: fmt.Sprintf("%d-%d", st.Size(), st.ModTime().UnixNano()),
	}
	var lastPrompt string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var l struct {
			Type       string `json:"type"`
			Cwd        string `json:"cwd"`
			Timestamp  string `json:"timestamp"`
			AITitle    string `json:"aiTitle"`
			LastPrompt string `json:"lastPrompt"`
			IsMeta     bool   `json:"isMeta"`
			Sidechain  bool   `json:"isSidechain"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch l.Type {
		case "user", "assistant":
			if !l.IsMeta && !l.Sidechain {
				m.MessageCount++
			}
		case "ai-title", "summary":
			if l.AITitle != "" {
				m.Title = l.AITitle
			}
		case "last-prompt":
			lastPrompt = l.LastPrompt
		}
		if l.Cwd != "" && m.ProjectPath == "" {
			m.ProjectPath = l.Cwd
		}
		if l.Timestamp != "" {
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
	}
	if m.Title == "" && lastPrompt != "" {
		m.Title = truncate(lastPrompt, 90)
	}
	if m.LastAt == 0 {
		m.LastAt = st.ModTime().UnixMilli()
	}
	return m, nil
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// findSession returns the path of <id>.jsonl in any project folder.
func (a *Adapter) findSession(id string) (string, error) {
	matches, _ := filepath.Glob(filepath.Join(a.projects(), "*", id+".jsonl"))
	if len(matches) == 0 {
		return "", fmt.Errorf("claude-code: session %s not found", id)
	}
	return matches[0], nil
}

// Export packages a session and everything that belongs to it.
func (a *Adapter) Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error) {
	p, err := a.findSession(id)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	meta, err := scanSession(p)
	if err != nil {
		return meta, nil, err
	}
	meta.Live = a.liveSessions()[id] != ""
	data, err := os.ReadFile(p)
	if err != nil {
		return meta, nil, err
	}
	if err := w.Add("claude/session.jsonl", data); err != nil {
		return meta, nil, err
	}
	projDir := filepath.Dir(p)
	// Session subdirectory (subagents, tool-results).
	if err := addTree(w, filepath.Join(projDir, id), "claude/session-dir"); err != nil {
		return meta, nil, err
	}
	// Per-project memory travels with every backup; import decides.
	if err := addTree(w, filepath.Join(projDir, "memory"), "claude/memory"); err != nil {
		return meta, nil, err
	}
	// Rewind snapshots.
	if err := addTree(w, filepath.Join(a.Root, "file-history", id), "claude/file-history"); err != nil {
		return meta, nil, err
	}
	// Prompt history lines for this session.
	if hist := a.historyLines(id); len(hist) > 0 {
		if err := w.Add("claude/history.jsonl", hist); err != nil {
			return meta, nil, err
		}
	}
	// Project CLAUDE.md, if any, so it can optionally be restored.
	if meta.ProjectPath != "" {
		if b, err := os.ReadFile(filepath.Join(meta.ProjectPath, "CLAUDE.md")); err == nil {
			_ = w.Add("claude/project-CLAUDE.md", b)
		}
	}
	extra := map[string]string{"projectDir": filepath.Base(projDir)}
	return meta, extra, nil
}

func (a *Adapter) historyLines(id string) []byte {
	f, err := os.Open(filepath.Join(a.Root, "history.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var buf bytes.Buffer
	needle := []byte(`"` + id + `"`)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), needle) {
			buf.Write(sc.Bytes())
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes()
}

func addTree(w *bundle.Writer, dir, prefix string) error {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return w.Add(prefix+"/"+filepath.ToSlash(rel), b)
	})
}

// Import installs a bundle, rewriting paths and resolving id collisions.
func (a *Adapter) Import(b *bundle.Bundle, req model.ImportRequest) (model.ImportResult, error) {
	m := b.Manifest
	res := model.ImportResult{DryRun: req.DryRun, OriginalID: m.SessionID, SessionID: m.SessionID, Collision: "none"}
	src := b.Files["claude/session.jsonl"]
	if len(src) == 0 {
		return res, errors.New("bundle has no claude/session.jsonl")
	}
	target := req.TargetProject
	if target == "" {
		target = rewrite.MapPath(m.ProjectPath, req.PathRules)
	}
	res.ProjectPath = target
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		res.ProjectExists = true
	} else {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Project folder %s does not exist on this device; the conversation will be restored but `claude --resume` must be run from that path.", target))
	}

	// Refuse to write under a live session.
	for sid, cwd := range a.liveSessions() {
		if sid == m.SessionID || cwd == target {
			msg := fmt.Sprintf("Claude Code is running in %s right now", cwd)
			if !req.DryRun {
				return res, errors.New(msg + "; close it and retry")
			}
			res.Warnings = append(res.Warnings, msg+"; the restore will be refused until it exits.")
		}
	}

	rules := rewrite.RulesFor(m.ProjectPath, target, req.PathRules)
	rw := rewrite.New(rules)
	rewritten := rw.JSONL(src)

	// Collision check: same id anywhere on this machine?
	newID := m.SessionID
	if existing, err := a.findSession(m.SessionID); err == nil {
		cur, _ := os.ReadFile(existing)
		if bytes.Equal(bytes.TrimSpace(cur), bytes.TrimSpace(rewritten)) {
			res.Collision = "identical"
			res.Skipped = true
			res.Changes = rw.Changes()
			res.Warnings = append(res.Warnings, "An identical copy of this session already exists here; nothing to do.")
			res.ResumeCommand = resumeCmd(filepath.Dir(existing), target, m.SessionID)
			return res, nil
		}
		res.Collision = "different"
		newID = ids.UUID()
		res.NewID = true
	}
	if newID != m.SessionID {
		rules = append(rules, rewrite.Rule{From: m.SessionID, To: newID, Kind: "session-id"})
		rw = rewrite.New(rules)
		rewritten = rw.JSONL(src)
	}
	res.SessionID = newID

	destDir := filepath.Join(a.projects(), rewrite.ClaudeProjectDir(target))
	srcDir := m.Extra["projectDir"]
	if srcDir != "" && srcDir != filepath.Base(destDir) {
		rw.Note("project-dir", srcDir, filepath.Base(destDir), 1)
	}

	type out struct {
		path string
		data []byte
	}
	var writes []out
	writes = append(writes, out{filepath.Join(destDir, newID+".jsonl"), rewritten})
	for _, n := range b.Names("claude/session-dir/") {
		rel := strings.TrimPrefix(n, "claude/session-dir/")
		rel = strings.ReplaceAll(rel, m.SessionID, newID)
		writes = append(writes, out{filepath.Join(destDir, newID, filepath.FromSlash(rel)), rw.Text(n, b.Files[n])})
	}
	for _, n := range b.Names("claude/file-history/") {
		rel := strings.TrimPrefix(n, "claude/file-history/")
		// Snapshots are file contents at a point in time: copy verbatim.
		writes = append(writes, out{filepath.Join(a.Root, "file-history", newID, filepath.FromSlash(rel)), b.Files[n]})
	}
	memCount := 0
	if req.IncludeMemory {
		for _, n := range b.Names("claude/memory/") {
			rel := strings.TrimPrefix(n, "claude/memory/")
			dst := filepath.Join(destDir, "memory", filepath.FromSlash(rel))
			if _, err := os.Stat(dst); err == nil {
				continue // never overwrite memory that already exists here
			}
			writes = append(writes, out{dst, rw.Text(n, b.Files[n])})
			memCount++
		}
		if md, ok := b.Files["claude/project-CLAUDE.md"]; ok && res.ProjectExists {
			dst := filepath.Join(target, "CLAUDE.md")
			if _, err := os.Stat(dst); errors.Is(err, fs.ErrNotExist) {
				writes = append(writes, out{dst, rw.Text("CLAUDE.md", md)})
				memCount++
			}
		}
	}
	if memCount > 0 {
		rw.Note("memory", "project memory", fmt.Sprintf("%d file(s) added", memCount), memCount)
	}
	hist := b.Files["claude/history.jsonl"]
	if len(hist) > 0 {
		hist = rw.JSONL(hist)
		rw.Note("history", "prompt history", fmt.Sprintf("%d line(s) appended", bytes.Count(hist, []byte("\n"))), 1)
	}

	res.Changes = rw.Changes()
	res.ResumeCommand = resumeCmd(destDir, target, newID)
	res.MessagesLoaded = m.Meta.MessageCount
	if req.DryRun {
		res.FilesWritten = len(writes)
		return res, nil
	}

	// Write everything; on failure remove what was written.
	var done []string
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			os.Remove(done[i])
		}
	}
	for _, wr := range writes {
		if err := os.MkdirAll(filepath.Dir(wr.path), 0o700); err != nil {
			rollback()
			return res, err
		}
		f, err := os.OpenFile(wr.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			rollback()
			return res, fmt.Errorf("write %s: %w", wr.path, err)
		}
		if _, err := f.Write(wr.data); err != nil {
			f.Close()
			rollback()
			return res, err
		}
		f.Close()
		done = append(done, wr.path)
	}
	if len(hist) > 0 {
		hf, err := os.OpenFile(filepath.Join(a.Root, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			hf.Write(hist)
			if !bytes.HasSuffix(hist, []byte("\n")) {
				hf.Write([]byte("\n"))
			}
			hf.Close()
		}
	}
	res.FilesWritten = len(done)

	// Verify: the written session parses, has the right id and cwd.
	v, err := scanSession(filepath.Join(destDir, newID+".jsonl"))
	if err != nil {
		return res, fmt.Errorf("verify: %w", err)
	}
	if v.SessionID != newID || v.MessageCount != m.Meta.MessageCount || (v.ProjectPath != "" && v.ProjectPath != target) {
		return res, fmt.Errorf("verify failed: id=%s messages=%d/%d cwd=%s", v.SessionID, v.MessageCount, m.Meta.MessageCount, v.ProjectPath)
	}
	res.Verified = true
	return res, nil
}

func resumeCmd(_ string, project, id string) string {
	return fmt.Sprintf("cd %s && claude --resume %s", shellQuote(project), id)
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " '\"$`\\!&;|<>()*?[]{}~#") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// safeID rejects ids that could escape the storage folders.
func safeID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Delete removes a session that was moved to another device. It refuses when
// the session changed since the verified export or is open in Claude Code.
// Project memory, CLAUDE.md and prompt history are shared with other sessions
// and are left in place.
func (a *Adapter) Delete(req model.DeleteRequest) (model.DeleteResult, error) {
	res := model.DeleteResult{DryRun: req.DryRun}
	if !safeID(req.SessionID) {
		return res, fmt.Errorf("invalid session id %q", req.SessionID)
	}
	p, err := a.findSession(req.SessionID)
	if err != nil {
		return res, err
	}
	m, err := scanSession(p)
	if err != nil {
		return res, err
	}
	if m.Fingerprint != req.ExpectFingerprint {
		return res, errors.New("the session changed after it was copied, so it was not deleted; copy it again to pick up the new messages")
	}
	if cwd, ok := a.liveSessions()[req.SessionID]; ok {
		return res, fmt.Errorf("Claude Code has this session open in %s; close it and retry", cwd)
	}
	projDir := filepath.Dir(p)
	targets := []string{p, filepath.Join(projDir, req.SessionID), filepath.Join(a.Root, "file-history", req.SessionID)}
	for _, t := range targets {
		if _, err := os.Lstat(t); err == nil {
			res.Removed = append(res.Removed, t)
		}
	}
	if _, err := os.Stat(filepath.Join(projDir, "memory")); err == nil {
		res.Kept = append(res.Kept, "project memory (shared by every session in "+m.ProjectPath+")")
	}
	res.Kept = append(res.Kept, "prompt history lines")
	if req.DryRun {
		return res, nil
	}
	// The conversation file goes first: once it is gone the session no longer
	// exists for Claude Code, so a later failure leaves only orphaned extras.
	for _, t := range res.Removed {
		if err := os.RemoveAll(t); err != nil {
			return res, fmt.Errorf("remove %s: %w", t, err)
		}
	}
	os.Remove(projDir) // only succeeds when the folder is now empty
	if _, err := a.findSession(req.SessionID); err == nil {
		return res, errors.New("verify: the session file is still present")
	}
	res.Verified = true
	return res, nil
}
