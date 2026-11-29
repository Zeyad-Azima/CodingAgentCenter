// Package agentenv backs up and restores a coding agent's own setup: its
// settings, instruction files, skills, agents, commands, plugins, hooks,
// MCP servers and themes, but never its sessions or credentials.
//
// What is read is decided here, on the device, from a fixed list per tool:
// the server only names a tool, so it can never ask for an arbitrary path.
// Restores write only inside the tool's own folder (through os.Root), add
// missing files by default, and in "replace" mode keep every file they
// overwrite in a dated folder under the agent's config directory.
package agentenv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/procs"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Kinds group items for the dashboard.
const (
	KindSettings     = "settings"
	KindInstructions = "instructions"
	KindSkills       = "skills"
	KindAgents       = "agents"
	KindCommands     = "commands"
	KindPlugins      = "plugins"
	KindHooks        = "hooks"
	KindMCP          = "mcp"
	KindThemes       = "themes"
	KindPrompts      = "prompts"
	KindExtensions   = "extensions"
	KindRules        = "rules"
)

// Restore modes.
const (
	ModeAddMissing = "add-missing" // write files that aren't there; never touch existing ones
	ModeReplace    = "replace"     // also overwrite files that differ, keeping the old copies
)

// Limits per tool.
const (
	MaxFiles = 50_000
	MaxBytes = 1 << 30
)

// mcpEntry is the archive name of Claude Code's user-scoped MCP servers,
// which live in ~/.claude.json next to a lot of state that must not travel.
const (
	metaDir   = ".cac"
	metaEntry = ".cac/manifest.json"
	mcpEntry  = ".cac/claude-mcp-servers.json"
	mcpItem   = "MCP servers"
)

// spec is one entry of a tool's profile: a file or folder (Dir) directly
// inside the tool's root.
type spec struct {
	Name string
	Kind string
	Dir  bool
}

// Profile is what is backed up for one tool on this device.
type Profile struct {
	Tool  string
	Root  string
	specs []spec
	// mcpFile is Claude Code's global config, whose mcpServers key is
	// backed up on its own.
	mcpFile string
	process []string // process names that mean the tool is running
}

// never are credential and machine-identity files, left out wherever they
// appear inside a backed-up folder.
var never = map[string]bool{
	".credentials.json": true, "auth.json": true, "oauth_creds.json": true,
	"google_accounts.json": true, "installation_id": true, "mcp-oauth-tokens.json": true,
	".env": true,
}

// skipDirs are dependency and cache folders left out at any depth.
var skipDirs = map[string]bool{
	"node_modules": true, "__pycache__": true, ".venv": true, "venv": true,
	".cache": true, ".pytest_cache": true, ".mypy_cache": true,
}

func dirs(kind string, names ...string) []spec {
	out := make([]spec, len(names))
	for i, n := range names {
		out[i] = spec{Name: n, Kind: kind, Dir: true}
	}
	return out
}

func files(kind string, names ...string) []spec {
	out := make([]spec, len(names))
	for i, n := range names {
		out[i] = spec{Name: n, Kind: kind}
	}
	return out
}

func join(groups ...[]spec) []spec {
	var out []spec
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// Profiles returns the profile of every supported tool, honouring each
// tool's own location overrides like the session adapters do.
func Profiles(home string) []Profile {
	env := func(k string) string { return os.Getenv(k) }

	claude := filepath.Join(home, ".claude")
	claudeJSON := filepath.Join(home, ".claude.json")
	if d := env("CLAUDE_CONFIG_DIR"); d != "" {
		claude, claudeJSON = d, filepath.Join(d, ".claude.json")
	}
	codex := filepath.Join(home, ".codex")
	if d := env("CODEX_HOME"); d != "" {
		codex = d
	}
	geminiHome := home
	if d := env("GEMINI_CLI_HOME"); d != "" {
		geminiHome = d
	}
	xdg := env("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	pi := filepath.Join(home, ".pi", "agent")
	if d := env("PI_CODING_AGENT_DIR"); d != "" {
		pi = d
	}

	return []Profile{
		{Tool: model.ToolClaudeCode, Root: claude, mcpFile: claudeJSON, process: []string{"claude"}, specs: join(
			files(KindSettings, "settings.json", "keybindings.json"),
			files(KindInstructions, "CLAUDE.md"),
			dirs(KindRules, "rules"),
			dirs(KindSkills, "skills"),
			dirs(KindAgents, "agents"),
			dirs(KindCommands, "commands"),
			dirs(KindPlugins, "plugins"),
			dirs(KindHooks, "hooks"),
			dirs(KindThemes, "output-styles"),
		)},
		{Tool: model.ToolOpenCode, Root: filepath.Join(xdg, "opencode"), process: []string{"opencode"}, specs: join(
			files(KindSettings, "opencode.json", "opencode.jsonc", "config.json", "tui.json"),
			files(KindInstructions, "AGENTS.md"),
			dirs(KindAgents, "agent", "agents", "mode", "modes"),
			dirs(KindCommands, "command", "commands"),
			dirs(KindPlugins, "plugin", "plugins", "tool", "tools"),
			files(KindPlugins, "package.json"),
			dirs(KindSkills, "skill", "skills"),
			dirs(KindThemes, "themes"),
		)},
		{Tool: model.ToolCodex, Root: codex, process: []string{"codex"}, specs: join(
			files(KindSettings, "config.toml"),
			files(KindInstructions, "AGENTS.md", "AGENTS.override.md"),
			dirs(KindPrompts, "prompts"),
			dirs(KindSkills, "skills"),
			dirs(KindRules, "rules"),
		)},
		{Tool: model.ToolGemini, Root: filepath.Join(geminiHome, ".gemini"), process: []string{"gemini"}, specs: join(
			files(KindSettings, "settings.json"),
			files(KindInstructions, "GEMINI.md"),
			dirs(KindCommands, "commands"),
			dirs(KindExtensions, "extensions"),
			dirs(KindSkills, "skills"),
			dirs(KindAgents, "agents"),
			dirs(KindRules, "policies"),
		)},
		{Tool: model.ToolPi, Root: pi, process: []string{"pi"}, specs: join(
			files(KindSettings, "settings.json", "models.json", "keybindings.json"),
			files(KindInstructions, "AGENTS.md", "SYSTEM.md", "APPEND_SYSTEM.md"),
			dirs(KindPrompts, "prompts"),
			dirs(KindSkills, "skills"),
			dirs(KindExtensions, "extensions"),
			dirs(KindThemes, "themes"),
		)},
	}
}

// Lookup returns the profile for one tool.
func Lookup(home, tool string) (Profile, error) {
	for _, p := range Profiles(home) {
		if p.Tool == tool {
			return p, nil
		}
	}
	return Profile{}, fmt.Errorf("unknown tool %q", tool)
}

// Item summarises one backed-up entry.
type Item struct {
	Name  string `json:"name"` // "skills", "settings.json", or "MCP servers"
	Kind  string `json:"kind"`
	Dir   bool   `json:"dir,omitempty"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
	// Children lists the entries directly inside a folder (each skill,
	// agent or plugin), at most 200.
	Children []string `json:"children,omitempty"`
}

// Scan describes what a backup of one tool would contain.
type Scan struct {
	Tool        string   `json:"tool"`
	Root        string   `json:"root"`
	Home        string   `json:"home"`
	Items       []Item   `json:"items"`
	Files       int      `json:"files"`
	Bytes       int64    `json:"bytes"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	// Secrets are hints that a file looks like it holds a key or token
	// (file and line, never the value).
	Secrets []string `json:"secrets,omitempty"`
	// Paths and Fetch mark an archive that holds only some files, fetched
	// for a caller rather than kept as a backup.
	Paths []string `json:"paths,omitempty"`
	Fetch string   `json:"fetch,omitempty"`
}

// Export is the agent's answer to an environment export.
type Export struct {
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Scan   Scan   `json:"scan"`
}

type entry struct {
	rel  string // slash separated, relative to the root
	info fs.FileInfo
	item int // index into Scan.Items
}

// collect walks the profile and returns the files to pack.
func (p Profile) collect(home string) ([]entry, Scan, []byte, error) {
	sc := Scan{Tool: p.Tool, Root: p.Root, Home: home}
	var out []entry
	h := sha256.New()
	add := func(e entry) error {
		if len(out) >= MaxFiles {
			return fmt.Errorf("more than %d files in %s; that's not a normal agent setup", MaxFiles, p.Root)
		}
		out = append(out, e)
		if e.info.Mode().IsRegular() {
			sc.Files++
			sc.Bytes += e.info.Size()
			sc.Items[e.item].Files++
			sc.Items[e.item].Bytes += e.info.Size()
			if sc.Bytes > MaxBytes {
				return fmt.Errorf("%s is over %d MB; leave large files out of it", p.Root, MaxBytes>>20)
			}
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%o\n", e.rel, e.info.Size(), e.info.ModTime().UnixNano(), e.info.Mode())
		return nil
	}
	for _, s := range p.specs {
		full := filepath.Join(p.Root, s.Name)
		st, err := os.Lstat(full)
		if err != nil {
			continue
		}
		if s.Dir != st.IsDir() {
			continue
		}
		sc.Items = append(sc.Items, Item{Name: s.Name, Kind: s.Kind, Dir: s.Dir})
		idx := len(sc.Items) - 1
		if !s.Dir {
			if st.Mode().IsRegular() {
				if err := add(entry{rel: s.Name, info: st, item: idx}); err != nil {
					return nil, sc, nil, err
				}
			}
			continue
		}
		if names := installedPlugins(p.Tool, s.Name, full); names != nil {
			sc.Items[idx].Children = names
		} else if ents, err := os.ReadDir(full); err == nil {
			for _, e := range ents {
				if len(sc.Items[idx].Children) < 200 && !skipDirs[e.Name()] && !never[e.Name()] && e.Name() != ".DS_Store" {
					sc.Items[idx].Children = append(sc.Items[idx].Children, e.Name())
				}
			}
		}
		err = filepath.WalkDir(full, func(fp string, d fs.DirEntry, err error) error {
			if err != nil {
				sc.Warnings = append(sc.Warnings, fmt.Sprintf("couldn't read %s: %v", fp, err))
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if d.IsDir() && fp != full && skipDirs[name] {
				return filepath.SkipDir
			}
			if never[name] || name == ".DS_Store" {
				return nil
			}
			rel, _ := filepath.Rel(p.Root, fp)
			rel = filepath.ToSlash(rel)
			info, err := d.Info()
			if err != nil {
				return nil
			}
			switch {
			case info.Mode().IsRegular(), info.IsDir():
			case info.Mode()&fs.ModeSymlink != 0:
				target, err := os.Readlink(fp)
				if err != nil || !safeLink(rel, target) {
					sc.Warnings = append(sc.Warnings, "left out link "+rel+" (points outside "+filepath.Base(p.Root)+")")
					return nil
				}
			default:
				return nil // sockets, devices, pipes
			}
			return add(entry{rel: rel, info: info, item: idx})
		})
		if err != nil {
			return nil, sc, nil, err
		}
	}
	var mcp []byte
	if p.mcpFile != "" {
		if b, err := readMCP(p.mcpFile); err == nil && b != nil {
			mcp = b
			var servers map[string]json.RawMessage
			_ = json.Unmarshal(b, &servers)
			names := make([]string, 0, len(servers))
			for n := range servers {
				names = append(names, n)
			}
			sort.Strings(names)
			sc.Items = append(sc.Items, Item{Name: mcpItem, Kind: KindMCP, Files: len(servers), Bytes: int64(len(b)), Children: names})
			fmt.Fprintf(h, "mcp\x00%x\n", sha256.Sum256(b))
		}
	}
	if len(sc.Items) > 0 {
		sc.Fingerprint = hex.EncodeToString(h.Sum(nil))
	}
	return out, sc, mcp, nil
}

// installedPlugins lists Claude Code's installed plugins by name, so the
// dashboard shows plugins rather than the folders that hold them.
func installedPlugins(tool, item, dir string) []string {
	if tool != model.ToolClaudeCode || item != "plugins" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "installed_plugins.json"))
	if err != nil {
		return nil
	}
	var f struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(b, &f) != nil || len(f.Plugins) == 0 {
		return nil
	}
	names := make([]string, 0, len(f.Plugins))
	for n := range f.Plugins {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// readMCP returns the mcpServers object of Claude Code's global config, or
// nil when there is none.
func readMCP(file string) ([]byte, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, err
	}
	raw := top["mcpServers"]
	var servers map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &servers) != nil || len(servers) == 0 {
		return nil, nil
	}
	return json.MarshalIndent(servers, "", "  ")
}

// ScanTool describes the backup of one tool; a tool with nothing to back
// up has no items. It only lists files (cheap enough to run every hour);
// Pack adds the secret hints.
func ScanTool(home, tool string) (Scan, error) {
	p, err := Lookup(home, tool)
	if err != nil {
		return Scan{}, err
	}
	_, sc, _, err := p.collect(home)
	return sc, err
}

// ScanAll describes every tool that has something to back up.
func ScanAll(home string) []Scan {
	var out []Scan
	for _, p := range Profiles(home) {
		sc, err := ScanTool(home, p.Tool)
		if err != nil {
			sc.Warnings = append(sc.Warnings, err.Error())
		}
		if len(sc.Items) > 0 || err != nil {
			out = append(out, sc)
		}
	}
	return out
}

// Pack writes a tar.gz of one tool's environment to w.
func Pack(home, tool string, w io.Writer) (Scan, error) {
	return packEnv(home, tool, nil, "", w)
}

func packEnv(home, tool string, paths []string, nonce string, w io.Writer) (Scan, error) {
	p, err := Lookup(home, tool)
	if err != nil {
		return Scan{}, err
	}
	ents, sc, mcp, err := p.collect(home)
	if err != nil {
		return sc, err
	}
	if len(sc.Items) == 0 {
		return sc, fmt.Errorf("nothing to back up for %s in %s", tool, p.Root)
	}
	if paths != nil || nonce != "" {
		ents, mcp = sc.pick(ents, mcp, paths)
		if len(ents) == 0 && mcp == nil {
			return sc, ErrNotFound
		}
		sc.Paths, sc.Fetch = paths, nonce
	}
	sc.Secrets = secretHints(p.Root, ents, mcp)
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	meta, _ := json.Marshal(sc)
	if err := writeFile(tw, metaEntry, meta, 0o600, time.Unix(0, 0)); err != nil {
		return sc, err
	}
	if mcp != nil {
		if err := writeFile(tw, mcpEntry, mcp, 0o600, time.Unix(0, 0)); err != nil {
			return sc, err
		}
	}
	for _, e := range ents {
		fp := filepath.Join(p.Root, filepath.FromSlash(e.rel))
		hdr := &tar.Header{Name: e.rel, ModTime: e.info.ModTime(), Mode: int64(e.info.Mode().Perm())}
		switch {
		case e.info.IsDir():
			hdr.Typeflag, hdr.Name = tar.TypeDir, e.rel+"/"
			if err := tw.WriteHeader(hdr); err != nil {
				return sc, err
			}
		case e.info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(fp)
			if err != nil {
				continue
			}
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, target
			if err := tw.WriteHeader(hdr); err != nil {
				return sc, err
			}
		default:
			f, err := os.Open(fp)
			if err != nil {
				sc.Warnings = append(sc.Warnings, fmt.Sprintf("couldn't read %s: %v", e.rel, err))
				continue
			}
			hdr.Typeflag, hdr.Size = tar.TypeReg, e.info.Size()
			if err := tw.WriteHeader(hdr); err != nil {
				f.Close()
				return sc, err
			}
			n, err := io.Copy(tw, f)
			f.Close()
			if err != nil {
				return sc, err
			}
			if n != e.info.Size() {
				return sc, fmt.Errorf("%s changed while it was being read; try again", e.rel)
			}
		}
	}
	if err := tw.Close(); err != nil {
		return sc, err
	}
	return sc, gz.Close()
}

// pick keeps the entries under paths and recounts the scan for them.
func (sc *Scan) pick(ents []entry, mcp []byte, paths []string) ([]entry, []byte) {
	keep := pathFilter(paths)
	var out []entry
	for i := range sc.Items {
		if sc.Items[i].Kind != KindMCP {
			sc.Items[i].Files, sc.Items[i].Bytes = 0, 0
		}
	}
	sc.Files, sc.Bytes = 0, 0
	used := map[int]bool{}
	for _, e := range ents {
		if !keep(e.rel) {
			continue
		}
		out = append(out, e)
		used[e.item] = true
		if e.info.Mode().IsRegular() {
			sc.Files++
			sc.Bytes += e.info.Size()
			sc.Items[e.item].Files++
			sc.Items[e.item].Bytes += e.info.Size()
		}
	}
	if mcp != nil && !keep(mcpEntry) {
		mcp = nil
	}
	items := sc.Items[:0:0]
	for i, it := range sc.Items {
		if used[i] || (it.Kind == KindMCP && mcp != nil) {
			items = append(items, it)
		}
	}
	sc.Items = items
	return out, mcp
}

func writeFile(tw *tar.Writer, name string, data []byte, mode int64, t time.Time) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(data)), ModTime: t}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// safeLink allows relative links that stay inside the root.
func safeLink(rel, target string) bool {
	if target == "" || path.IsAbs(target) || filepath.IsAbs(target) {
		return false
	}
	j := path.Clean(path.Join(path.Dir(rel), filepath.ToSlash(target)))
	return j != ".." && !strings.HasPrefix(j, "../")
}

// ---------- secret hints ----------

var secretRes = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`), "an Anthropic API key"},
	{regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{32,}`), "an OpenAI-style API key"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}`), "a GitHub token"},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "an AWS access key"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), "a Google API key"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "a Slack token"},
	{regexp.MustCompile(`(?i)["']?[a-z0-9_-]*(?:api[_-]?key|token|secret|password|authorization)["']?\s*[:=]\s*["'](?:Bearer\s+)?[^"'\s$%{<]{16,}["']`), "a key or token"},
}

// secretHints reports files that look like they contain credentials, by
// file and line, without the value. They are still backed up: settings
// often carry an API key on purpose, and the dashboard says so.
func secretHints(root string, ents []entry, mcp []byte) []string {
	var out []string
	scan := func(name string, data []byte) { out = hintsIn(out, name, data) }
	if mcp != nil {
		scan("MCP servers", mcp)
	}
	for _, e := range ents {
		if len(out) >= 30 {
			break
		}
		if !e.info.Mode().IsRegular() || e.info.Size() > 1<<20 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(e.rel)))
		if err == nil {
			scan(e.rel, data)
		}
	}
	return out
}

// FileSecretHints reports lines of one file that look like a key or token.
func FileSecretHints(name string, data []byte) []string {
	return hintsIn(nil, name, data)
}

func hintsIn(out []string, name string, data []byte) []string {
	if bytes.IndexByte(data, 0) >= 0 {
		return out
	}
	for i, line := range bytes.Split(data, []byte("\n")) {
		if len(out) >= 30 {
			break
		}
		for _, s := range secretRes {
			if s.re.Match(line) {
				out = append(out, fmt.Sprintf("%s line %d looks like %s", name, i+1, s.what))
				break
			}
		}
	}
	return out
}

// ---------- restore ----------

// ImportRequest restores a packed environment on this device.
type ImportRequest struct {
	Tool string `json:"tool"`
	// Items limits the restore to these entries (Item.Name); empty means all.
	Items  []string `json:"items,omitempty"`
	Mode   string   `json:"mode"`
	DryRun bool     `json:"dryRun"`
}

// Change is one file the restore writes (or would write).
type Change struct {
	Path   string `json:"path"`   // relative to the tool's folder
	Item   string `json:"item"`   // the Item it belongs to
	Status string `json:"status"` // new | changed | same
}

// ItemResult tallies one item.
type ItemResult struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	New     int    `json:"new"`
	Changed int    `json:"changed"`
	Same    int    `json:"same"`
}

// Result describes what a restore did, or would do in a dry run.
type Result struct {
	Tool     string       `json:"tool"`
	Root     string       `json:"root"`
	Mode     string       `json:"mode"`
	DryRun   bool         `json:"dryRun"`
	Items    []ItemResult `json:"items"`
	Changes  []Change     `json:"changes,omitempty"` // new and changed files, at most 500
	Written  int          `json:"written"`
	Replaced int          `json:"replaced"`
	Kept     int          `json:"kept"` // existing files that differ and were left alone
	// ReplacedDir holds the previous version of every replaced file.
	ReplacedDir string   `json:"replacedDir,omitempty"`
	Running     bool     `json:"running"`
	Rewrites    []string `json:"rewrites,omitempty"` // "from → to" path rules applied to text files
	Warnings    []string `json:"warnings,omitempty"`
}

// isRunning reports whether the tool has a live process (replaced in tests).
var isRunning = func(names []string) bool { return len(procs.Find(names...)) > 0 }

type packed struct {
	hdr  *tar.Header
	data []byte
}

// Import restores the tar.gz in r. Source paths in text files are
// rewritten from the backup's home and tool folder to this device's.
func Import(r io.Reader, home string, req ImportRequest) (Result, error) {
	p, err := Lookup(home, req.Tool)
	if err != nil {
		return Result{}, err
	}
	if req.Mode == "" {
		req.Mode = ModeAddMissing
	}
	if req.Mode != ModeAddMissing && req.Mode != ModeReplace {
		return Result{}, fmt.Errorf("unknown restore mode %q", req.Mode)
	}
	res := Result{Tool: p.Tool, Root: p.Root, Mode: req.Mode, DryRun: req.DryRun, Running: isRunning(p.process)}

	// Read the archive into memory: environments are small (MaxBytes caps
	// the source) and this lets the plan and the write see the same data.
	gz, err := gzip.NewReader(r)
	if err != nil {
		return res, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var meta Scan
	var mcp []byte
	var entries []packed
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, err
		}
		name := path.Clean(strings.TrimSuffix(hdr.Name, "/"))
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return res, fmt.Errorf("unsafe entry %q", hdr.Name)
		}
		var data []byte
		if hdr.Typeflag == tar.TypeReg {
			total += hdr.Size
			if total > MaxBytes {
				return res, errors.New("the backup is larger than an agent environment can be")
			}
			if data, err = io.ReadAll(tr); err != nil {
				return res, err
			}
		}
		switch {
		case name == metaEntry:
			_ = json.Unmarshal(data, &meta)
			continue
		case name == mcpEntry:
			mcp = data
			continue
		case name == metaDir || strings.HasPrefix(name, metaDir+"/"):
			continue
		}
		if never[path.Base(name)] {
			continue
		}
		hdr.Name = name
		entries = append(entries, packed{hdr, data})
	}

	want := map[string]bool{}
	for _, n := range req.Items {
		want[n] = true
	}
	kinds := map[string]string{}
	for _, it := range meta.Items {
		kinds[it.Name] = it.Kind
	}
	// Only the profile's own entries may be written, whatever the archive says.
	allowed := map[string]spec{}
	for _, s := range p.specs {
		allowed[s.Name] = s
	}
	// Items may name a whole item ("skills") or something inside one
	// ("skills/review"); parent folders of a picked path come along.
	itemOf := func(name string) (string, bool) {
		top := strings.SplitN(name, "/", 2)[0]
		s, ok := allowed[top]
		if !ok || (!s.Dir && top != name) {
			return "", false
		}
		if len(want) == 0 || want[top] {
			return top, true
		}
		for w := range want {
			if name == w || strings.HasPrefix(name, w+"/") || strings.HasPrefix(w, name+"/") {
				return top, true
			}
		}
		return top, false
	}

	// Rewrite the backup's home and tool folder to this device's.
	var rules []rewrite.Rule
	var shown []string
	addRule := func(from, to string) {
		from, to = strings.TrimRight(from, "/"), strings.TrimRight(to, "/")
		if from == "" || to == "" || from == to {
			return
		}
		rules = append(rules, rewrite.Rule{From: from + "/", To: to + "/", Kind: "path"}, rewrite.Rule{From: from, To: to, Kind: "path", Bounded: true})
		shown = append(shown, from+" → "+to)
	}
	addRule(meta.Root, p.Root)
	addRule(meta.Home, home)
	rw := rewrite.New(rules)
	res.Rewrites = shown

	tally := map[string]*ItemResult{}
	itemRes := func(name string) *ItemResult {
		if t, ok := tally[name]; ok {
			return t
		}
		t := &ItemResult{Name: name, Kind: kinds[name]}
		if t.Kind == "" {
			t.Kind = allowed[name].Kind
		}
		tally[name] = t
		return t
	}

	var root *os.Root
	if !req.DryRun {
		if err := os.MkdirAll(p.Root, 0o700); err != nil {
			return res, err
		}
		if root, err = os.OpenRoot(p.Root); err != nil {
			return res, err
		}
		defer root.Close()
	}
	// Rollback on failure: remove what we created, put back what we replaced.
	var created []string
	var replaced []string // rel paths whose old copy is in ReplacedDir
	var replacedDir string
	fail := func(e error) (Result, error) {
		for i := len(created) - 1; i >= 0; i-- {
			root.Remove(created[i])
		}
		for _, rel := range replaced {
			if old, err := os.ReadFile(filepath.Join(replacedDir, rel)); err == nil {
				writeAtomic(root, rel, old, 0o600)
			}
		}
		return res, e
	}

	stamp := time.Now().Format("20060102-150405")
	for _, e := range entries {
		item, ok := itemOf(e.hdr.Name)
		if !ok {
			continue
		}
		local := filepath.FromSlash(e.hdr.Name)
		cur, err := os.Lstat(filepath.Join(p.Root, local))
		exists := err == nil
		switch e.hdr.Typeflag {
		case tar.TypeDir:
			if !req.DryRun {
				if err := root.MkdirAll(local, 0o755); err != nil {
					return fail(err)
				}
			}
			continue
		case tar.TypeSymlink:
			if !safeLink(e.hdr.Name, e.hdr.Linkname) {
				res.Warnings = append(res.Warnings, "skipped unsafe link "+e.hdr.Name)
				continue
			}
			t := itemRes(item)
			if exists {
				t.Same++ // links are never replaced
				continue
			}
			t.New++
			res.addChange(Change{e.hdr.Name, item, "new"})
			if !req.DryRun {
				if dir := filepath.Dir(local); dir != "." {
					if err := root.MkdirAll(dir, 0o755); err != nil {
						return fail(err)
					}
				}
				if err := root.Symlink(e.hdr.Linkname, local); err != nil {
					return fail(err)
				}
				created = append(created, local)
				res.Written++
			}
			continue
		case tar.TypeReg:
		default:
			continue
		}

		data := rw.Text(e.hdr.Name, e.data)
		t := itemRes(item)
		status := "new"
		if exists {
			if !cur.Mode().IsRegular() {
				res.Warnings = append(res.Warnings, e.hdr.Name+" exists here and is not a file; left alone")
				t.Same++
				continue
			}
			old, err := os.ReadFile(filepath.Join(p.Root, local))
			if err == nil && bytes.Equal(old, data) {
				t.Same++
				continue
			}
			status = "changed"
			t.Changed++
		} else {
			t.New++
		}
		res.addChange(Change{e.hdr.Name, item, status})
		if req.DryRun {
			continue
		}
		mode := fs.FileMode(e.hdr.Mode).Perm() | 0o600
		if dir := filepath.Dir(local); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return fail(err)
			}
		}
		if status == "new" {
			f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return fail(fmt.Errorf("write %s: %w", e.hdr.Name, err))
			}
			created = append(created, local)
			_, werr := f.Write(data)
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				return fail(fmt.Errorf("write %s: %w", e.hdr.Name, werr))
			}
			_ = root.Chtimes(local, e.hdr.ModTime, e.hdr.ModTime)
			res.Written++
			continue
		}
		if req.Mode != ModeReplace {
			res.Kept++
			continue
		}
		if replacedDir == "" {
			if replacedDir, err = keepDir(p.Tool, stamp); err != nil {
				return fail(err)
			}
			res.ReplacedDir = replacedDir
		}
		old, err := os.ReadFile(filepath.Join(p.Root, local))
		if err != nil {
			return fail(err)
		}
		keep := filepath.Join(replacedDir, local)
		if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
			return fail(err)
		}
		if err := os.WriteFile(keep, old, 0o600); err != nil {
			return fail(err)
		}
		if err := writeAtomic(root, local, data, mode); err != nil {
			return fail(fmt.Errorf("replace %s: %w", e.hdr.Name, err))
		}
		replaced = append(replaced, local)
		_ = root.Chtimes(local, e.hdr.ModTime, e.hdr.ModTime)
		res.Replaced++
	}

	if mcp != nil && p.mcpFile != "" && (len(want) == 0 || want[mcpItem]) {
		if err := res.mergeMCP(p.mcpFile, rw.JSON(mcp), req, &replacedDir, stamp); err != nil {
			return fail(err)
		}
	}

	for _, s := range append(p.specs, spec{Name: mcpItem}) {
		if t, ok := tally[s.Name]; ok {
			res.Items = append(res.Items, *t)
		}
	}
	return res, nil
}

func (r *Result) addChange(c Change) {
	if len(r.Changes) < 500 {
		r.Changes = append(r.Changes, c)
	}
}

// mergeMCP adds the backed-up MCP servers to Claude Code's global config.
// Servers already there are left alone, or replaced in replace mode. The
// file is rewritten atomically, and not at all while Claude Code runs,
// since it rewrites that file itself and would undo the change.
func (r *Result) mergeMCP(file string, data []byte, req ImportRequest, replacedDir *string, stamp string) error {
	var incoming map[string]json.RawMessage
	if json.Unmarshal(data, &incoming) != nil || len(incoming) == 0 {
		return nil
	}
	b, err := os.ReadFile(file)
	top := map[string]json.RawMessage{}
	if err == nil {
		if json.Unmarshal(b, &top) != nil {
			r.Warnings = append(r.Warnings, filepath.Base(file)+" isn't valid JSON; MCP servers were not restored")
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	servers := map[string]json.RawMessage{}
	_ = json.Unmarshal(top["mcpServers"], &servers)
	t := &ItemResult{Name: mcpItem, Kind: KindMCP}
	changed := false
	names := make([]string, 0, len(incoming))
	for n := range incoming {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v := incoming[n]
		old, ok := servers[n]
		switch {
		case ok && jsonEqual(old, v):
			t.Same++
		case ok:
			t.Changed++
			r.addChange(Change{"MCP server " + n, mcpItem, "changed"})
			if req.Mode == ModeReplace {
				servers[n], changed = v, true
			} else {
				r.Kept++
			}
		default:
			t.New++
			r.addChange(Change{"MCP server " + n, mcpItem, "new"})
			servers[n], changed = v, true
		}
	}
	defer func() { r.tallyMCP(t) }()
	if req.DryRun || !changed {
		return nil
	}
	if r.Running {
		r.Warnings = append(r.Warnings, "Claude Code is running, so its MCP servers were not changed (it rewrites "+filepath.Base(file)+" itself). Quit it and restore again to add them.")
		return nil
	}
	if b != nil {
		if *replacedDir == "" {
			d, err := keepDir(model.ToolClaudeCode, stamp)
			if err != nil {
				return err
			}
			*replacedDir, r.ReplacedDir = d, d
		}
		if err := os.WriteFile(filepath.Join(*replacedDir, filepath.Base(file)), b, 0o600); err != nil {
			return err
		}
	}
	sb, _ := json.Marshal(servers)
	top["mcpServers"] = sb
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := writeAtomic(dir, filepath.Base(file), out, 0o600); err != nil {
		return err
	}
	r.Written += t.New
	if req.Mode == ModeReplace {
		r.Replaced += t.Changed
	}
	return nil
}

func (r *Result) tallyMCP(t *ItemResult) {
	if t.New+t.Changed+t.Same > 0 {
		r.Items = append(r.Items, *t)
	}
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

// keepDir is where replaced files go: the agent's config folder, outside
// the tool's own folder so the tool never loads them.
func keepDir(tool, stamp string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "cac-agent", "replaced", stamp, tool)
	return d, os.MkdirAll(d, 0o700)
}

// writeAtomic replaces name inside root with data via a temporary file.
func writeAtomic(root *os.Root, name string, data []byte, mode fs.FileMode) error {
	tmp := name + ".cac-tmp"
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if serr := f.Sync(); werr == nil {
		werr = serr
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		root.Remove(tmp)
		return werr
	}
	if err := root.Rename(tmp, name); err != nil {
		root.Remove(tmp)
		return err
	}
	return nil
}
