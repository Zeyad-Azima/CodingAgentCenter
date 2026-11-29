package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func newAPIServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s := newOffsiteServer(t, t.TempDir())
	s.cfg.Password = "secret" // the dashboard is locked; keys must still work
	s.store.CreateEnrollCode("C1", time.Hour)
	s.store.Enroll("C1", "dev1", "tok", "laptop", "laptop", "linux", "amd64", "/home/u")
	s.store.ReplaceInventory("dev1", []model.SessionMeta{
		{Tool: model.ToolClaudeCode, SessionID: "sess-1", ProjectPath: "/home/u/web", Title: "Fix proxy", MessageCount: 3, LastAt: now()},
		{Tool: model.ToolClaudeCode, SessionID: "sess-2", ProjectPath: "/home/u/api", Title: "Other", MessageCount: 1, LastAt: now() - 1000},
	})
	addFakeSnapshot(t, s, "snapA", "sess-1", `{"type":"user","message":{"content":"nginx keeps returning 502 bad gateway"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"The upstream on port 3000 is down."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"systemctl status gunicorn"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"gunicorn.service failed"}]}}
`)
	s.index.runOnce(context.Background())
	hs := httptest.NewServer(s.routes())
	t.Cleanup(hs.Close)
	return s, hs
}

func apiDo(t *testing.T, hs *httptest.Server, key, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, hs.URL+path, rd)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestAPIKeysAndREST(t *testing.T) {
	s, hs := newAPIServer(t)
	_, readKey, _ := s.store.CreateAPIKey("reader", ScopeRead, 0)
	_, fullKey, _ := s.store.CreateAPIKey("writer", ScopeFull, 0)
	old, oldKey, _ := s.store.CreateAPIKey("old", ScopeFull, time.Hour)
	s.store.db.Exec(`UPDATE api_keys SET expires_at=? WHERE id=?`, now()-1, old.ID)

	if !strings.HasPrefix(readKey, "cac_") || len(readKey) != 44 {
		t.Fatalf("key shape %q", readKey)
	}
	var stored int
	s.store.db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE token_hash=?`, readKey).Scan(&stored)
	if stored != 0 {
		t.Fatal("key stored in plain text")
	}

	if c, _ := apiDo(t, hs, "", "GET", "/api/v1/sessions", nil); c != 401 {
		t.Fatalf("no key: %d", c)
	}
	if c, _ := apiDo(t, hs, oldKey, "GET", "/api/v1/sessions", nil); c != 401 {
		t.Fatalf("expired key: %d", c)
	}
	// Keys don't open the dashboard API, and the dashboard's cookie isn't a key.
	if c, _ := apiDo(t, hs, fullKey, "GET", "/api/settings", nil); c != 401 {
		t.Fatalf("key reached the dashboard API: %d", c)
	}

	c, b := apiDo(t, hs, readKey, "GET", "/api/v1", nil)
	if c != 200 || !strings.Contains(string(b), `"scope":"read"`) {
		t.Fatalf("info: %d %s", c, b)
	}
	var page struct {
		Sessions []Session `json:"sessions"`
		Total    int       `json:"total"`
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/sessions?limit=1", nil)
	json.Unmarshal(b, &page)
	if c != 200 || page.Total != 2 || len(page.Sessions) != 1 || page.Sessions[0].SessionID != "sess-1" {
		t.Fatalf("sessions: %d %s", c, b)
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/sessions?offset=1", nil)
	json.Unmarshal(b, &page)
	if len(page.Sessions) != 1 || page.Sessions[0].SessionID != "sess-2" {
		t.Fatalf("offset: %s", b)
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/sessions/dev1/claude-code/sess-1", nil)
	if c != 200 || !strings.Contains(string(b), `"snapA"`) {
		t.Fatalf("session: %d %s", c, b)
	}
	if c, _ := apiDo(t, hs, readKey, "GET", "/api/v1/sessions/dev1/claude-code/nope", nil); c != 404 {
		t.Fatalf("missing session: %d", c)
	}
	var tr struct {
		Total   int              `json:"total"`
		Entries []map[string]any `json:"entries"`
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/sessions/dev1/claude-code/sess-1/transcript", nil)
	json.Unmarshal(b, &tr)
	if c != 200 || tr.Total < 4 {
		t.Fatalf("transcript: %d %s", c, b)
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/snapshots/snapA/transcript?only=chat", nil)
	json.Unmarshal(b, &tr)
	if c != 200 || tr.Total != 2 {
		t.Fatalf("chat only: %d %s", c, b)
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/snapshots/snapA/transcript?format=md", nil)
	if c != 200 || !strings.Contains(string(b), "502 bad gateway") {
		t.Fatalf("markdown: %d %s", c, b)
	}
	// A snapshot id under the wrong session isn't served.
	if c, _ := apiDo(t, hs, readKey, "GET", "/api/v1/sessions/dev1/claude-code/sess-2/transcript?snapshot=snapA", nil); c != 404 {
		t.Fatalf("mismatched snapshot: %d", c)
	}
	c, b = apiDo(t, hs, readKey, "GET", "/api/v1/search?q=bad+gateway", nil)
	if c != 200 || !strings.Contains(string(b), `"sess-1"`) {
		t.Fatalf("search: %d %s", c, b)
	}
	if c, b := apiDo(t, hs, readKey, "GET", "/api/v1/devices", nil); c != 200 || !strings.Contains(string(b), `"laptop"`) {
		t.Fatalf("devices: %d %s", c, b)
	}

	// Read keys can't start jobs; full keys can.
	if c, _ := apiDo(t, hs, readKey, "POST", "/api/v1/backups", map[string]any{}); c != 403 {
		t.Fatalf("read key started a backup: %d", c)
	}
	c, b = apiDo(t, hs, fullKey, "POST", "/api/v1/backups", map[string]any{"devices": []string{"dev1"}})
	var j Job
	json.Unmarshal(b, &j)
	if c != 202 || j.ID == "" {
		t.Fatalf("backup: %d %s", c, b)
	}
	waitJobDone(t, s, j.ID)
	if c, b := apiDo(t, hs, readKey, "GET", "/api/v1/jobs/"+j.ID, nil); c != 200 || !strings.Contains(string(b), j.ID) {
		t.Fatalf("job: %d %s", c, b)
	}
	if c, _ := apiDo(t, hs, readKey, "GET", "/api/v1/nothing", nil); c != 404 {
		t.Fatalf("unknown route: %d", c)
	}

	// The spec is valid JSON and names this server.
	c, b = apiDo(t, hs, "", "GET", "/api/v1/openapi.json", nil)
	var spec map[string]any
	if c != 200 || json.Unmarshal(b, &spec) != nil || !strings.Contains(string(b), hs.URL+"/api/v1") {
		t.Fatalf("openapi: %d %v", c, json.Unmarshal(b, &spec))
	}

	// Revoked keys stop working.
	keys, _ := s.store.APIKeys()
	for _, k := range keys {
		if k.Name == "reader" {
			if k.LastUsed == 0 {
				t.Fatal("last use not recorded")
			}
			s.store.DeleteAPIKey(k.ID)
		}
	}
	if c, _ := apiDo(t, hs, readKey, "GET", "/api/v1", nil); c != 401 {
		t.Fatalf("revoked key: %d", c)
	}
}

func waitJobDone(t *testing.T, s *Server, id string) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if j, err := s.store.Job(id); err == nil && j.Status != "running" && j.Status != "queued" {
			s.jobs.backupMu.Lock() // the goroutine has let go
			s.jobs.backupMu.Unlock()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job didn't finish")
}

func TestAPIKeyLockout(t *testing.T) {
	_, hs := newAPIServer(t)
	for i := 0; i < 10; i++ {
		apiDo(t, hs, "cac_wrong", "GET", "/api/v1", nil)
	}
	if c, _ := apiDo(t, hs, "cac_wrong", "GET", "/api/v1", nil); c != 429 {
		t.Fatalf("no lockout: %d", c)
	}
}

func TestMCP(t *testing.T) {
	s, hs := newAPIServer(t)
	_, readKey, _ := s.store.CreateAPIKey("claude", ScopeRead, 0)
	_, fullKey, _ := s.store.CreateAPIKey("ops", ScopeFull, 0)
	rpc := func(key string, msg string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", hs.URL+"/api/v1/mcp", strings.NewReader(msg))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	text := func(out map[string]any) string {
		res, _ := out["result"].(map[string]any)
		content, _ := res["content"].([]any)
		if len(content) == 0 {
			return ""
		}
		return content[0].(map[string]any)["text"].(string)
	}

	c, out := rpc(readKey, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if c != 200 || out["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %d %v", c, out)
	}
	if c, _ := rpc(readKey, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); c != 202 {
		t.Fatalf("notification: %d", c)
	}
	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if n := len(out["result"].(map[string]any)["tools"].([]any)); n != 8 {
		t.Fatalf("read key sees %d tools", n)
	}
	_, out = rpc(fullKey, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if n := len(out["result"].(map[string]any)["tools"].([]any)); n != 11 {
		t.Fatalf("full key sees %d tools", n)
	}

	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_conversations","arguments":{"query":"bad gateway"}}}`)
	if s := text(out); !strings.Contains(s, "session_id=sess-1") || !strings.Contains(s, "**bad**") {
		t.Fatalf("search: %s", s)
	}
	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_transcript","arguments":{"session_id":"sess-1"}}}`)
	if s := text(out); !strings.Contains(s, "502 bad gateway") || !strings.Contains(s, "port 3000") {
		t.Fatalf("transcript: %s", s)
	}
	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_sessions","arguments":{"query":"api"}}}`)
	if s := text(out); !strings.Contains(s, "sess-2") || strings.Contains(s, "sess-1") {
		t.Fatalf("list: %s", s)
	}
	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_transcript","arguments":{"session_id":"sess-2"}}}`)
	if res := out["result"].(map[string]any); res["isError"] != true {
		t.Fatalf("no-backup session should be a tool error: %v", res)
	}
	// A read key can't call the backup tool even if it knows the name.
	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"start_backup","arguments":{}}}`)
	if out["error"] == nil {
		t.Fatalf("read key ran start_backup: %v", out)
	}
	_, out = rpc(fullKey, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"start_backup","arguments":{"device":"dev1"}}}`)
	if s := text(out); !strings.Contains(s, "job_id=") {
		t.Fatalf("backup: %v", out)
	}
	jobID := out["result"].(map[string]any)["structuredContent"].(map[string]any)["jobId"].(string)
	waitJobDone(t, s, jobID)

	_, out = rpc(readKey, `{"jsonrpc":"2.0","id":9,"method":"nope"}`)
	if out["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", out)
	}
	if c, _ := rpc(readKey, `not json`); c != 200 {
		t.Fatalf("parse error status %d", c)
	}
	if c, _ := rpc("cac_bad", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); c != 401 {
		t.Fatalf("bad key: %d", c)
	}
}
