package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agent"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func tarNames(t *testing.T, b []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not a tar.gz: %v (%s)", err, b)
	}
	tr := tar.NewReader(gz)
	var out []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			out = append(out, h.Name)
		}
	}
	sort.Strings(out)
	return out
}

// Browse a device's agent setup live and in backups, over REST and MCP,
// with read and full keys.
func TestEnvBrowseAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CAC_AGENT_CONFIG", filepath.Join(t.TempDir(), "agent.json"))
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	c := filepath.Join(home, ".claude")
	write := func(rel, data string) {
		os.MkdirAll(filepath.Dir(filepath.Join(c, rel)), 0o755)
		os.WriteFile(filepath.Join(c, rel), []byte(data), 0o644)
	}
	write("skills/review/SKILL.md", "---\nname: review\n---\nReview carefully.\n")
	write("skills/review/scripts/check.sh", "#!/bin/sh\n")
	write("skills/deploy/SKILL.md", "deploy skill")
	write("settings.json", `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123"}}`)
	write(".credentials.json", `{"secret":1}`)
	write("projects/-x/s.jsonl", "{}\n")
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"userID":"x","mcpServers":{"docs":{"command":"docs-mcp"}}}`), 0o600)

	s := newOffsiteServer(t, t.TempDir())
	hs := httptest.NewServer(s.routes())
	defer hs.Close()
	s.store.CreateEnrollCode("CODE-1", time.Hour)
	s.store.Enroll("CODE-1", "dev1", "tok-1", "box", "box", "linux", "amd64", home)
	s.store.CreateEnrollCode("CODE-2", time.Hour)
	s.store.Enroll("CODE-2", "dev2", "tok-2", "away", "away", "linux", "amd64", "/home/away")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := agent.New(agent.Config{Server: hs.URL, DeviceID: "dev1", Token: "tok-1"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	go a.Run(ctx)
	for i := 0; i < 200 && !s.hub.Online("dev1"); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !s.hub.Online("dev1") {
		t.Fatal("agent didn't connect")
	}
	_, readKey, _ := s.store.CreateAPIKey("reader", ScopeRead, 0)
	_, fullKey, _ := s.store.CreateAPIKey("writer", ScopeFull, 0)

	// No token, no data.
	if code, _ := apiDo(t, hs, "", "GET", "/api/v1/environments/live", nil); code != 401 {
		t.Fatalf("no key: %d", code)
	}

	// Live, with nothing backed up yet; the device can be named.
	code, b := apiDo(t, hs, readKey, "GET", "/api/v1/environments/live", nil)
	var live struct{ Devices []LiveEnv }
	json.Unmarshal(b, &live)
	if code != 200 || len(live.Devices) != 2 {
		t.Fatalf("live: %d %s", code, b)
	}
	var box LiveEnv
	for _, d := range live.Devices {
		if d.DeviceID == "dev1" {
			box = d
		} else if d.Online || len(d.Tools) != 0 {
			t.Fatalf("offline device: %+v", d)
		}
	}
	if len(box.Tools) != 1 || box.Tools[0].Tool != model.ToolClaudeCode {
		t.Fatalf("box: %+v", box)
	}
	skills := ""
	for _, it := range box.Tools[0].Items {
		if it.Name == "skills" {
			skills = strings.Join(it.Children, ",")
		}
	}
	if skills != "deploy,review" {
		t.Fatalf("skills: %q", skills)
	}
	if code, _ := apiDo(t, hs, readKey, "GET", "/api/v1/devices/box/environments", nil); code != 200 {
		t.Fatalf("by name: %d", code)
	}
	if code, b := apiDo(t, hs, readKey, "GET", "/api/v1/devices/away/environments/claude-code/files", nil); code != 409 {
		t.Fatalf("offline files: %d %s", code, b)
	}

	// Files, live.
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/files", nil)
	var l agentenv.Listing
	json.Unmarshal(b, &l)
	paths := map[string]bool{}
	for _, f := range l.Files {
		paths[f.Path] = true
	}
	if code != 200 || !paths["skills/review/SKILL.md"] || !paths[agentenv.MCPFile] || paths[".credentials.json"] || paths["projects/-x/s.jsonl"] {
		t.Fatalf("files: %d %v", code, paths)
	}
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/files?under=skills/review", nil)
	json.Unmarshal(b, &l)
	for _, f := range l.Files {
		if !strings.HasPrefix(f.Path, "skills/review") {
			t.Fatalf("under ignored: %s", f.Path)
		}
	}

	// One file, live: JSON with a key warning, raw, and refusals.
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/file?path=skills/review/SKILL.md", nil)
	var fo envFileOut
	json.Unmarshal(b, &fo)
	if code != 200 || fo.Content != "---\nname: review\n---\nReview carefully.\n" || fo.Source != "live" || fo.Item != "skills" {
		t.Fatalf("file: %d %s", code, b)
	}
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/file?path=settings.json", nil)
	json.Unmarshal(b, &fo)
	if code != 200 || len(fo.Secrets) != 1 || strings.Contains(fo.Secrets[0], "sk-ant") {
		t.Fatalf("secret hint: %d %+v", code, fo.Secrets)
	}
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/file?path=MCP+servers&raw=1", nil)
	if code != 200 || !strings.Contains(string(b), `"docs-mcp"`) || strings.Contains(string(b), "userID") {
		t.Fatalf("mcp raw: %d %s", code, b)
	}
	for _, p := range []string{".credentials.json", "../.ssh/id_rsa", "/etc/passwd", "projects/-x/s.jsonl", "nope.md"} {
		if code, b := apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/file?path="+p, nil); code != 404 && code != 400 {
			t.Fatalf("%s: %d %s", p, code, b)
		}
	}
	if code, _ := apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/file?path=skills", nil); code != 400 {
		t.Fatalf("folder as file: %d", code)
	}

	// A whole skill as an archive, live; the temporary upload is cleaned up.
	before := countBlobs(t, s)
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/devices/dev1/environments/claude-code/archive?path=skills/review", nil)
	if code != 200 || strings.Join(tarNames(t, b), ",") != ".cac/manifest.json,skills/review/SKILL.md,skills/review/scripts/check.sh" {
		t.Fatalf("archive: %d %v", code, tarNames(t, b))
	}
	if after := countBlobs(t, s); after != before {
		t.Fatalf("fetch left %d stored file(s) behind", after-before)
	}

	// Back up (full key only), then browse the backup.
	if code, _ := apiDo(t, hs, readKey, "POST", "/api/v1/environments/backup", map[string]any{}); code != 403 {
		t.Fatalf("read key started a backup: %d", code)
	}
	code, b = apiDo(t, hs, fullKey, "POST", "/api/v1/environments/backup", map[string]any{"deviceId": "box"})
	var j Job
	json.Unmarshal(b, &j)
	if code != 202 {
		t.Fatalf("backup: %d %s", code, b)
	}
	waitJobID(t, s, j.ID)
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/environments?device=box", nil)
	var list struct{ Backups []EnvSnapshot }
	json.Unmarshal(b, &list)
	if code != 200 || len(list.Backups) != 1 {
		t.Fatalf("backups: %d %s", code, b)
	}
	id := list.Backups[0].ID
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/environments/"+id+"/file?path=skills/deploy/SKILL.md", nil)
	json.Unmarshal(b, &fo)
	if code != 200 || fo.Content != "deploy skill" || fo.Source != "backup" {
		t.Fatalf("backup file: %d %s", code, b)
	}
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/environments/"+id+"/archive?path=skills/deploy&path=MCP+servers", nil)
	if code != 200 || strings.Join(tarNames(t, b), ",") != ".cac/claude-mcp-servers.json,.cac/manifest.json,skills/deploy/SKILL.md" {
		t.Fatalf("backup archive: %d %v", code, tarNames(t, b))
	}
	code, b = apiDo(t, hs, readKey, "GET", "/api/v1/environments/"+id+"/files?under=skills", nil)
	json.Unmarshal(b, &l)
	if code != 200 || len(l.Files) < 3 {
		t.Fatalf("backup files: %d %s", code, b)
	}

	// Restore just one skill (a path inside an item), after deleting it.
	os.RemoveAll(filepath.Join(c, "skills", "review"))
	os.WriteFile(filepath.Join(c, "skills", "deploy", "SKILL.md"), []byte("changed"), 0o644)
	if code, _ := apiDo(t, hs, readKey, "POST", "/api/v1/environments/"+id+"/restore", map[string]any{"targetDeviceId": "dev1"}); code != 403 {
		t.Fatalf("read key restored: %d", code)
	}
	code, b = apiDo(t, hs, fullKey, "POST", "/api/v1/environments/"+id+"/restore", map[string]any{"targetDeviceId": "box", "items": []string{"skills/review"}, "mode": "replace"})
	json.Unmarshal(b, &j)
	if code != 202 {
		t.Fatalf("restore: %d %s", code, b)
	}
	waitJobID(t, s, j.ID)
	if got, _ := os.ReadFile(filepath.Join(c, "skills", "review", "scripts", "check.sh")); string(got) != "#!/bin/sh\n" {
		t.Fatalf("skill not restored: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(c, "skills", "deploy", "SKILL.md")); string(got) != "changed" {
		t.Fatalf("restore touched another skill: %q", got)
	}

	// MCP: read tools for a read key, restore only for a full key.
	rpc := func(key, name string, args map[string]any) (string, bool) {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		req, _ := http.NewRequest("POST", hs.URL+"/api/v1/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
			Error *rpcErr
		}
		json.NewDecoder(resp.Body).Decode(&out)
		if out.Error != nil {
			return out.Error.Message, true
		}
		if len(out.Result.Content) == 0 {
			return "", true
		}
		return out.Result.Content[0].Text, out.Result.IsError
	}
	if txt, bad := rpc(readKey, "list_agent_environments", nil); bad || !strings.Contains(txt, "skills [skills] 3 files: deploy, review") || !strings.Contains(txt, "backup_id="+id) || !strings.Contains(txt, "Offline") {
		t.Fatalf("list_agent_environments: %v\n%s", bad, txt)
	}
	if txt, bad := rpc(readKey, "list_environment_files", map[string]any{"device": "box", "tool": "claude-code", "under": "skills"}); bad || !strings.Contains(txt, "skills/deploy/SKILL.md") {
		t.Fatalf("list_environment_files: %s", txt)
	}
	if txt, bad := rpc(readKey, "read_environment_file", map[string]any{"device": "box", "tool": "claude-code", "path": "settings.json"}); bad || !strings.Contains(txt, "Warning:") {
		t.Fatalf("read_environment_file: %s", txt)
	}
	if txt, bad := rpc(readKey, "read_environment_file", map[string]any{"backup_id": id, "path": "skills/deploy/SKILL.md"}); bad || !strings.HasSuffix(txt, "deploy skill") {
		t.Fatalf("read from backup: %s", txt)
	}
	if txt, bad := rpc(readKey, "restore_agent_environment", map[string]any{"backup_id": id, "target_device": "box"}); !bad || !strings.Contains(txt, "unknown tool") {
		t.Fatalf("read key reached restore: %s", txt)
	}
	if txt, bad := rpc(fullKey, "restore_agent_environment", map[string]any{"backup_id": id, "target_device": "box", "items": []any{"skills/deploy"}, "dry_run": true}); bad || !strings.Contains(txt, "different") {
		t.Fatalf("dry run: %s", txt)
	}
}

func countBlobs(t *testing.T, s *Server) int {
	t.Helper()
	n := 0
	filepath.WalkDir(s.blobs.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}
