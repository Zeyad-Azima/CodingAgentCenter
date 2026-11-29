package agentenv

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func setup(t *testing.T) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "XDG_CONFIG_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "agentcfg")) // where replaced files go
	isRunning = func([]string) bool { return false }
	t.Cleanup(func() { isRunning = func([]string) bool { return false } })
	src, dst = filepath.Join(root, "home", "alex"), filepath.Join(root, "Users", "alex")
	c := filepath.Join(src, ".claude")
	write(t, filepath.Join(c, "settings.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"`+src+`/.claude/hooks/done.sh"}]}]},"model":"opus"}`)
	write(t, filepath.Join(c, "CLAUDE.md"), "Be brief.\n")
	write(t, filepath.Join(c, "skills", "review", "SKILL.md"), "---\nname: review\n---\nReview code in "+src+"/code\n")
	write(t, filepath.Join(c, "skills", "review", "auth.json"), `{"token":"x"}`)
	write(t, filepath.Join(c, "plugins", "cache", "p1", "plugin.json"), `{"name":"p1"}`)
	write(t, filepath.Join(c, "plugins", "cache", "p1", "node_modules", "dep", "index.js"), "x")
	write(t, filepath.Join(c, "hooks", "done.sh"), "#!/bin/sh\necho done\n")
	os.Chmod(filepath.Join(c, "hooks", "done.sh"), 0o755)
	write(t, filepath.Join(c, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-secret"}}`)
	write(t, filepath.Join(c, "projects", "-x", "s.jsonl"), "{}\n")
	write(t, filepath.Join(c, "agents", "api-key.md"), `apiKey: "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"`+"\n")
	os.Symlink("/etc/passwd", filepath.Join(c, "skills", "evil"))
	os.Symlink("review", filepath.Join(c, "skills", "alias"))
	write(t, filepath.Join(src, ".claude.json"), `{"oauthAccount":{"emailAddress":"a@b.c"},"numStartups":9,"mcpServers":{"docs":{"command":"`+src+`/bin/docs-mcp"},"git":{"command":"git-mcp"}}}`)
	write(t, filepath.Join(src, ".codex", "config.toml"), "model = \"gpt-5.5\"\n")
	write(t, filepath.Join(src, ".codex", "auth.json"), `{"OPENAI_API_KEY":"sk-x"}`)
	return src, dst
}

func pack(t *testing.T, home, tool string) ([]byte, Scan) {
	t.Helper()
	var buf bytes.Buffer
	sc, err := Pack(home, tool, &buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), sc
}

func TestScanAndPack(t *testing.T) {
	src, _ := setup(t)
	all := ScanAll(src)
	tools := map[string]Scan{}
	for _, s := range all {
		tools[s.Tool] = s
	}
	if len(tools) != 2 || tools[model.ToolClaudeCode].Fingerprint == "" || tools[model.ToolCodex].Files != 1 {
		t.Fatalf("scan: %+v", all)
	}
	sc := tools[model.ToolClaudeCode]
	names := map[string]Item{}
	for _, it := range sc.Items {
		names[it.Name] = it
	}
	for _, want := range []string{"settings.json", "CLAUDE.md", "skills", "plugins", "hooks", "agents", mcpItem} {
		if _, ok := names[want]; !ok {
			t.Errorf("item %s missing: %+v", want, sc.Items)
		}
	}
	if _, ok := names["projects"]; ok {
		t.Error("sessions folder backed up")
	}
	if m := names[mcpItem]; m.Files != 2 || strings.Join(m.Children, ",") != "docs,git" {
		t.Errorf("mcp item: %+v", m)
	}
	_, packed := pack(t, src, model.ToolClaudeCode)
	sc.Secrets = packed.Secrets
	if len(sc.Secrets) == 0 || !strings.Contains(strings.Join(sc.Secrets, "|"), "agents/api-key.md line 1") {
		t.Errorf("secret hint missing: %v", sc.Secrets)
	}
	for _, s := range sc.Secrets {
		if strings.Contains(s, "sk-ant") {
			t.Fatal("secret value leaked into a hint")
		}
	}

	data, _ := pack(t, src, model.ToolClaudeCode)
	dst := t.TempDir()
	res, err := Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, c := range res.Changes {
		paths = append(paths, c.Path)
	}
	joined := strings.Join(paths, "|")
	for _, bad := range []string{".credentials.json", "auth.json", "node_modules", "projects/", "evil", "oauthAccount"} {
		if strings.Contains(joined, bad) {
			t.Errorf("%s would be restored: %s", bad, joined)
		}
	}
	for _, good := range []string{"settings.json", "skills/review/SKILL.md", "skills/alias", "hooks/done.sh", "MCP server docs"} {
		if !strings.Contains(joined, good) {
			t.Errorf("%s missing from plan: %s", good, joined)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, ".claude")); err == nil {
		t.Fatal("dry run wrote files")
	}
}

func TestRestoreModes(t *testing.T) {
	src, dst := setup(t)
	data, _ := pack(t, src, model.ToolClaudeCode)
	// The target already has its own settings and an MCP server of its own.
	write(t, filepath.Join(dst, ".claude.json"), `{"numStartups":1,"userID":"keep-me","mcpServers":{"local":{"command":"x"}}}`)

	res, err := Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode})
	if err != nil {
		t.Fatal(err)
	}
	c := filepath.Join(dst, ".claude")
	if res.Written == 0 || res.Replaced != 0 {
		t.Fatalf("first restore: %+v", res)
	}
	if got := read(t, filepath.Join(c, "settings.json")); !strings.Contains(got, dst+"/.claude/hooks/done.sh") || strings.Contains(got, src) {
		t.Fatalf("settings not rewritten: %s", got)
	}
	if got := read(t, filepath.Join(c, "skills", "review", "SKILL.md")); !strings.Contains(got, dst+"/code") {
		t.Fatalf("skill not rewritten: %s", got)
	}
	if st, _ := os.Stat(filepath.Join(c, "hooks", "done.sh")); st.Mode().Perm()&0o100 == 0 {
		t.Fatal("hook lost its exec bit")
	}
	if l, _ := os.Readlink(filepath.Join(c, "skills", "alias")); l != "review" {
		t.Fatalf("link: %q", l)
	}
	var cfg map[string]json.RawMessage
	json.Unmarshal([]byte(read(t, filepath.Join(dst, ".claude.json"))), &cfg)
	var servers map[string]map[string]string
	json.Unmarshal(cfg["mcpServers"], &servers)
	if string(cfg["userID"]) != `"keep-me"` || servers["local"]["command"] != "x" || servers["docs"]["command"] != dst+"/bin/docs-mcp" || cfg["oauthAccount"] != nil {
		t.Fatalf("claude.json merge: %s", read(t, filepath.Join(dst, ".claude.json")))
	}

	// Again: everything is already there.
	again, err := Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode, DryRun: true})
	if err != nil || len(again.Changes) != 0 {
		t.Fatalf("second plan should be empty: %v %+v", err, again.Changes)
	}

	// Change a file on the target: add-missing keeps it, replace swaps it and keeps the old copy.
	write(t, filepath.Join(c, "CLAUDE.md"), "Mine.\n")
	res, err = Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode})
	if err != nil || res.Kept != 1 || read(t, filepath.Join(c, "CLAUDE.md")) != "Mine.\n" {
		t.Fatalf("add-missing overwrote: %v %+v", err, res)
	}
	res, err = Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode, Mode: ModeReplace, Items: []string{"CLAUDE.md"}})
	if err != nil || res.Replaced != 1 || read(t, filepath.Join(c, "CLAUDE.md")) != "Be brief.\n" {
		t.Fatalf("replace: %v %+v", err, res)
	}
	if res.ReplacedDir == "" || read(t, filepath.Join(res.ReplacedDir, "CLAUDE.md")) != "Mine.\n" {
		t.Fatalf("old copy not kept: %+v", res)
	}
	if len(res.Items) != 1 || res.Items[0].Name != "CLAUDE.md" {
		t.Fatalf("item filter ignored: %+v", res.Items)
	}

	// While Claude Code runs, its global config is not touched.
	isRunning = func([]string) bool { return true }
	write(t, filepath.Join(dst, ".claude.json"), `{"mcpServers":{}}`)
	res, err = Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode, Items: []string{mcpItem}})
	if err != nil || !res.Running || len(res.Warnings) == 0 || read(t, filepath.Join(dst, ".claude.json")) != `{"mcpServers":{}}` {
		t.Fatalf("running: %v %+v", err, res)
	}
}

func TestRejectsForeignEntries(t *testing.T) {
	src, dst := setup(t)
	data, _ := pack(t, src, model.ToolCodex)
	// A Codex backup restored as Claude Code writes nothing: none of its
	// entries are in Claude Code's profile.
	res, err := Import(bytes.NewReader(data), dst, ImportRequest{Tool: model.ToolClaudeCode})
	if err != nil || res.Written != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(dst, ".claude", "config.toml")); err == nil {
		t.Fatal("foreign file written")
	}
}
