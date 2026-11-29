// Package gemini reads and writes Gemini CLI's session storage:
//
//	~/.gemini/tmp/<project>/.project_root                the project's absolute path
//	~/.gemini/tmp/<project>/chats/session-<time>-<id8>.jsonl  conversation
//	~/.gemini/tmp/<project>/chats/<sessionId>/           subagent conversations
//	~/.gemini/tmp/<project>/logs/session-<sessionId>.jsonl
//	~/.gemini/tmp/<project>/tool-outputs/session-<sessionId>/
//	~/.gemini/tmp/<project>/<sessionId>/                 plans, tasks, tracker
//
// <project> is a slug of the folder name (newer releases, mapped through
// ~/.gemini/projects.json) or the SHA-256 of the path (older releases).
// `gemini --resume` only looks in the folder of the current directory, so a
// restore must land in the target folder's project directory.
package gemini

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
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
var Entry = bundle.Conversations[model.ToolGemini]

// Adapter implements the Gemini CLI session format.
type Adapter struct {
	Root  string // ~/.gemini
	cache common.Cache
}

// New honours GEMINI_CLI_HOME like Gemini CLI does.
func New(home string) *Adapter {
	if d := os.Getenv("GEMINI_CLI_HOME"); d != "" {
		home = d
	}
	return &Adapter{Root: filepath.Join(home, ".gemini")}
}

func (a *Adapter) Name() string { return model.ToolGemini }

func (a *Adapter) tmp() string { return filepath.Join(a.Root, "tmp") }

// Detect reports whether Gemini CLI is installed.
func (a *Adapter) Detect() model.ToolInfo {
	info := model.ToolInfo{Name: a.Name(), DataDir: a.Root}
	if st, err := os.Stat(a.tmp()); err == nil && st.IsDir() {
		info.Present = true
	}
	if p, err := exec.LookPath("gemini"); err == nil {
		info.Present = true
		if out, err := exec.Command(p, "--version").Output(); err == nil {
			info.Version = strings.TrimSpace(strings.Fields(string(out) + " ")[0])
		}
	}
	info.Running = len(a.running()) > 0
	return info
}

func (a *Adapter) running() []procs.Proc { return procs.Find("gemini") }

// project is one directory under tmp/ and the folder it belongs to.
type project struct {
	dir    string
	path   string // "" when unknown (old hash folders without a match)
	marked bool   // has .project_root
}

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Hash is the folder name older releases used for a project.
func Hash(path string) string {
	h := sha256.Sum256([]byte(path))
	return hex.EncodeToString(h[:])
}

func (a *Adapter) projects() []project {
	entries, err := os.ReadDir(a.tmp())
	if err != nil {
		return nil
	}
	reg := a.readRegistry()
	slugToPath := map[string]string{}
	for p, s := range reg {
		slugToPath[s] = p
	}
	var out []project
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(a.tmp(), e.Name())
		if st, err := os.Stat(filepath.Join(dir, "chats")); err != nil || !st.IsDir() {
			continue
		}
		pr := project{dir: dir}
		if b, err := os.ReadFile(filepath.Join(dir, ".project_root")); err == nil {
			pr.path, pr.marked = strings.TrimSpace(string(b)), true
		} else if p, ok := slugToPath[e.Name()]; ok {
			pr.path = p
		} else if hashRe.MatchString(e.Name()) {
			for p := range reg {
				if Hash(p) == e.Name() {
					pr.path = p
				}
			}
		}
		out = append(out, pr)
	}
	return out
}

// sessionFiles lists the top-level conversation files of a project.
func sessionFiles(dir string) []string {
	files, _ := os.ReadDir(filepath.Join(dir, "chats"))
	var out []string
	for _, f := range files {
		n := f.Name()
		if !f.IsDir() && strings.HasPrefix(n, "session-") && (strings.HasSuffix(n, ".jsonl") || strings.HasSuffix(n, ".json")) {
			out = append(out, filepath.Join(dir, "chats", n))
		}
	}
	return out
}

type found struct {
	file string
	pr   project
	meta model.SessionMeta
}

// all returns every session, one per id: Gemini copies old hash folders to
// slug folders when it migrates, so the same session can exist twice.
func (a *Adapter) all() map[string]found {
	out := map[string]found{}
	for _, pr := range a.projects() {
		for _, f := range sessionFiles(pr.dir) {
			m, err := a.cache.Scan(f, Scan)
			if err != nil || m.SessionID == "" {
				continue
			}
			m.ProjectPath = pr.path
			if m.ProjectPath == "" {
				continue // an old hash folder whose path nothing records
			}
			cur, ok := out[m.SessionID]
			better := !ok || (pr.marked && !cur.pr.marked) || (pr.marked == cur.pr.marked && m.LastAt > cur.meta.LastAt)
			if better {
				out[m.SessionID] = found{f, pr, m}
			}
		}
	}
	return out
}

// List returns every conversation with messages.
func (a *Adapter) List() ([]model.SessionMeta, error) {
	if _, err := os.Stat(a.tmp()); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	running := a.running()
	now := time.Now().UnixMilli()
	var out []model.SessionMeta
	for _, f := range a.all() {
		m := f.meta
		if m.MessageCount == 0 {
			continue
		}
		m.Live = now-m.LastAt < 3*60*1000 && procs.InDir(running, m.ProjectPath)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAt > out[j].LastAt })
	return out, nil
}

// Scan summarises one session file. ProjectPath is filled by the caller,
// since it comes from the folder, not the file. Subagent files return an
// empty SessionID.
func Scan(p string) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	r, err := Load(data)
	if err != nil {
		return model.SessionMeta{}, err
	}
	m := model.SessionMeta{Tool: model.ToolGemini, SessionID: r.SessionID, SizeBytes: st.Size(), Fingerprint: common.Fingerprint(st)}
	if r.Kind == "subagent" {
		m.SessionID = ""
		return m, nil
	}
	first := ""
	for _, msg := range r.Messages {
		if msg.Chat() {
			m.MessageCount++
		}
		if msg.Type == "user" && first == "" {
			first = Text(msg.Content)
		}
		if t := msTime(msg.Timestamp); t > 0 {
			if m.FirstAt == 0 || t < m.FirstAt {
				m.FirstAt = t
			}
			if t > m.LastAt {
				m.LastAt = t
			}
		}
	}
	if t := msTime(r.StartTime); t > 0 && (m.FirstAt == 0 || t < m.FirstAt) {
		m.FirstAt = t
	}
	if t := msTime(r.LastUpdated); t > m.LastAt {
		m.LastAt = t
	}
	if m.LastAt == 0 {
		m.LastAt = st.ModTime().UnixMilli()
	}
	m.Title = common.Truncate(r.Summary, 90)
	if m.Title == "" {
		m.Title = common.Truncate(first, 90)
	}
	return m, nil
}

func msTime(s string) int64 {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

func (a *Adapter) find(id string) (found, error) {
	if common.SafeID(id) {
		if f, ok := a.all()[id]; ok {
			return f, nil
		}
	}
	return found{}, fmt.Errorf("gemini: session %s not found", id)
}

// extras are the per-session files and folders kept next to the
// conversation, as (bundle prefix, path) pairs.
func extras(dir, id string) [][2]string {
	return [][2]string{
		{"gemini/logs.jsonl", filepath.Join(dir, "logs", "session-"+id+".jsonl")},
		{"gemini/tool-outputs", filepath.Join(dir, "tool-outputs", "session-"+id)},
		{"gemini/session-dir", filepath.Join(dir, id)},
		{"gemini/subagents", filepath.Join(dir, "chats", id)},
	}
}

// Export packages a session with its logs, tool output and subagents.
func (a *Adapter) Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error) {
	f, err := a.find(id)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	meta, err := Scan(f.file)
	if err != nil {
		return meta, nil, err
	}
	meta.ProjectPath = f.pr.path
	meta.Live = time.Now().UnixMilli()-meta.LastAt < 3*60*1000 && procs.InDir(a.running(), meta.ProjectPath)
	data, err := os.ReadFile(f.file)
	if err != nil {
		return meta, nil, err
	}
	if err := w.Add(Entry, data); err != nil {
		return meta, nil, err
	}
	for _, x := range extras(f.pr.dir, id) {
		st, err := os.Stat(x[1])
		if err != nil {
			continue // this session has none
		}
		switch {
		case st.IsDir():
			err = common.AddTree(w, x[1], x[0])
		default:
			var b []byte
			if b, err = os.ReadFile(x[1]); err == nil {
				err = w.Add(x[0], b)
			}
		}
		if err != nil {
			return meta, nil, err
		}
	}
	return meta, map[string]string{"file": filepath.Base(f.file), "projectDir": filepath.Base(f.pr.dir)}, nil
}

var stampRe = regexp.MustCompile(`^session-(\d{4}-\d\d-\d\dT\d\d-\d\d)-`)

// Import installs a session into the target folder's project directory.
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
	target = filepath.Clean(target)
	res.ProjectPath = target
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		res.ProjectExists = true
	} else {
		res.Warnings = append(res.Warnings, common.ProjectWarning(target, "gemini --resume"))
	}
	if procs.InDir(a.running(), target) {
		msg := "Gemini CLI is running in " + target + " right now"
		if !req.DryRun {
			return res, errors.New(msg + "; close it and retry")
		}
		res.Warnings = append(res.Warnings, msg+"; the restore will be refused until it exits.")
	}
	pr, slug, isNew := a.projectFor(target)
	legacy := strings.HasSuffix(m.Extra["file"], ".json")

	rules := rewrite.RulesFor(m.ProjectPath, target, req.PathRules)
	build := func(rules []rewrite.Rule) (*rewrite.Rewriter, []byte) {
		rw := rewrite.New(rules)
		var out []byte
		if legacy {
			out = rw.JSON(src)
		} else {
			out = rw.JSONL(src)
		}
		return rw, setProjectHash(out, slug, legacy)
	}
	rw, out := build(rules)

	newID := m.SessionID
	if cur, err := a.find(m.SessionID); err == nil {
		have, _ := os.ReadFile(cur.file)
		if cur.pr.path == target && bytes.Equal(bytes.TrimSpace(have), bytes.TrimSpace(out)) {
			res.Collision, res.Skipped = "identical", true
			res.Changes = rw.Changes()
			res.Warnings = append(res.Warnings, "An identical copy of this session already exists here; nothing to do.")
			res.ResumeCommand = resumeCmd(target, m.SessionID)
			return res, nil
		}
		res.Collision, res.NewID = "different", true
		newID = ids.UUID()
		rules = append(rules, rewrite.Rule{From: m.SessionID, To: newID, Kind: "session-id"})
		rw, out = build(rules)
	}
	res.SessionID = newID
	if old := m.Extra["projectDir"]; old != "" && old != slug {
		rw.Note("project-dir", old, slug, 1)
	}

	stamp := ""
	if s := stampRe.FindStringSubmatch(m.Extra["file"]); s != nil {
		stamp = s[1]
	} else {
		t := time.UnixMilli(m.Meta.FirstAt).UTC()
		if m.Meta.FirstAt == 0 {
			t = time.Now().UTC()
		}
		stamp = strings.ReplaceAll(t.Format("2006-01-02T15:04"), ":", "-")
	}
	ext := ".jsonl"
	if legacy {
		ext = ".json"
	}
	name := fmt.Sprintf("session-%s-%s%s", stamp, newID[:8], ext)
	for i := 1; ; i++ {
		if _, err := os.Stat(filepath.Join(pr, "chats", name)); errors.Is(err, fs.ErrNotExist) {
			break
		}
		name = fmt.Sprintf("session-%s-%d-%s%s", stamp, i, newID[:8], ext)
	}
	dest := filepath.Join(pr, "chats", name)
	files := []common.File{{Path: dest, Data: out}}
	for _, x := range extras(pr, newID) {
		for _, n := range b.Names(x[0]) {
			p := x[1]
			if n != x[0] {
				if !strings.HasPrefix(n, x[0]+"/") {
					continue
				}
				p = filepath.Join(x[1], filepath.FromSlash(strings.TrimPrefix(n, x[0]+"/")))
			}
			files = append(files, common.File{Path: p, Data: rw.Text(n, b.Files[n])})
		}
	}

	res.Changes = rw.Changes()
	res.ResumeCommand = resumeCmd(target, newID)
	res.MessagesLoaded = m.Meta.MessageCount
	if req.DryRun {
		res.FilesWritten = len(files)
		return res, nil
	}
	if isNew {
		if err := a.addProject(pr, slug, target); err != nil {
			return res, err
		}
	}
	n, err := common.WriteAll(files)
	if err != nil {
		return res, err
	}
	res.FilesWritten = n
	v, err := Scan(dest)
	if err != nil {
		return res, fmt.Errorf("verify: %w", err)
	}
	got, err := a.find(newID)
	if err != nil || v.SessionID != newID || v.MessageCount != m.Meta.MessageCount || got.pr.path != target {
		return res, fmt.Errorf("verify failed: id=%s messages=%d/%d project=%s", v.SessionID, v.MessageCount, m.Meta.MessageCount, got.pr.path)
	}
	res.Verified = true
	return res, nil
}

// setProjectHash points the session's metadata at its new project folder.
func setProjectHash(data []byte, slug string, legacy bool) []byte {
	edit := func(doc []byte) []byte {
		dec := json.NewDecoder(bytes.NewReader(doc))
		dec.UseNumber()
		var v map[string]any
		if dec.Decode(&v) != nil || v["sessionId"] == nil {
			return doc
		}
		if _, ok := v["projectHash"]; !ok {
			return doc
		}
		v["projectHash"] = slug
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if legacy {
			enc.SetIndent("", "  ")
		}
		if enc.Encode(v) != nil {
			return doc
		}
		return bytes.TrimRight(buf.Bytes(), "\n")
	}
	if legacy {
		return edit(data)
	}
	i := bytes.IndexByte(data, '\n')
	if i < 0 {
		return edit(data)
	}
	return append(edit(data[:i]), data[i:]...)
}

func resumeCmd(project, id string) string {
	return fmt.Sprintf("cd %s && gemini --resume %s", common.ShellQuote(project), id)
}

// Delete removes a session that was moved to another device.
func (a *Adapter) Delete(req model.DeleteRequest) (model.DeleteResult, error) {
	res := model.DeleteResult{DryRun: req.DryRun}
	if !common.SafeID(req.SessionID) {
		return res, fmt.Errorf("invalid session id %q", req.SessionID)
	}
	f, err := a.find(req.SessionID)
	if err != nil {
		return res, err
	}
	m, err := Scan(f.file)
	if err != nil {
		return res, err
	}
	if m.Fingerprint != req.ExpectFingerprint {
		return res, errors.New("the session changed after it was copied, so it was not deleted; copy it again to pick up the new messages")
	}
	if procs.InDir(a.running(), f.pr.path) && time.Now().UnixMilli()-m.LastAt < 3*60*1000 {
		return res, fmt.Errorf("Gemini CLI has this session open in %s; close it and retry", f.pr.path)
	}
	// Copies left in an old hash folder by Gemini's own migration go too, or
	// the session would reappear here.
	var files []string
	for _, pr := range a.projects() {
		for _, p := range sessionFiles(pr.dir) {
			if s, err := a.cache.Scan(p, Scan); err == nil && s.SessionID == req.SessionID {
				files = append(files, p)
				for _, x := range extras(pr.dir, req.SessionID) {
					if _, err := os.Lstat(x[1]); err == nil {
						files = append(files, x[1])
					}
				}
			}
		}
	}
	res.Removed = files
	res.Kept = []string{"shell history and project memory (shared by every session in " + f.pr.path + ")"}
	if req.DryRun {
		return res, nil
	}
	for _, p := range files {
		if err := os.RemoveAll(p); err != nil {
			return res, fmt.Errorf("remove %s: %w", p, err)
		}
	}
	if _, err := a.find(req.SessionID); err == nil {
		return res, errors.New("verify: the session file is still present")
	}
	res.Verified = true
	return res, nil
}

// readRegistry loads ~/.gemini/projects.json (path -> slug). It is only
// read: Gemini locks it while writing, and adopts a project folder with a
// matching .project_root on its own the next time it starts there.
func (a *Adapter) readRegistry() map[string]string {
	var reg struct {
		Projects map[string]string `json:"projects"`
	}
	if b, err := os.ReadFile(filepath.Join(a.Root, "projects.json")); err == nil {
		_ = json.Unmarshal(b, &reg)
	}
	return reg.Projects
}

var slugBad = regexp.MustCompile(`[^a-z0-9]`)
var dashes = regexp.MustCompile(`-+`)

// Slug is the folder name Gemini CLI picks for a project before collisions.
func Slug(path string) string {
	s := slugBad.ReplaceAllString(strings.ToLower(filepath.Base(path)), "-")
	s = strings.Trim(dashes.ReplaceAllString(s, "-"), "-")
	if s == "" {
		return "project"
	}
	return s
}

// projectFor returns the project directory for target: an existing one
// (by marker, registry or old hash), or a new free slug (isNew).
func (a *Adapter) projectFor(target string) (dir, slug string, isNew bool) {
	reg := a.readRegistry()
	for _, pr := range a.projects() {
		if pr.path == target && pr.marked {
			return pr.dir, filepath.Base(pr.dir), false
		}
	}
	if s, ok := reg[target]; ok && !slugBad.MatchString(strings.ReplaceAll(s, "-", "")) && s != "" {
		d := filepath.Join(a.tmp(), s)
		if b, err := os.ReadFile(filepath.Join(d, ".project_root")); err == nil && strings.TrimSpace(string(b)) == target {
			return d, s, false
		}
		if _, err := os.Stat(d); errors.Is(err, fs.ErrNotExist) {
			return d, s, true
		}
	}
	// An older Gemini CLI keeps projects under the SHA-256 of the path; a
	// newer one migrates that folder itself.
	if h := filepath.Join(a.tmp(), Hash(target)); dirExists(h) {
		return h, Hash(target), false
	}
	taken := map[string]bool{}
	for _, s := range reg {
		taken[s] = true
	}
	base := Slug(target)
	for i := 0; ; i++ {
		s := base
		if i > 0 {
			s = fmt.Sprintf("%s-%d", base, i)
		}
		if taken[s] || dirExists(filepath.Join(a.tmp(), s)) || dirExists(filepath.Join(a.Root, "history", s)) {
			continue
		}
		return filepath.Join(a.tmp(), s), s, true
	}
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// addProject creates a project folder with the marker Gemini CLI reads.
func (a *Adapter) addProject(dir, slug, target string) error {
	if err := os.MkdirAll(filepath.Join(dir, "chats"), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".project_root"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(target)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
