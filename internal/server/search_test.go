package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func TestFTSQuery(t *testing.T) {
	for in, want := range map[string]string{
		"nginx 502":           `"nginx" "502"*`,
		`"bad gateway" nginx`: `"bad gateway" "nginx"*`,
		`nginx "bad gateway"`: `"nginx" "bad gateway"`,
		"a":                   `"a"`,
		`x" OR 1=1 --`:        `"x" "OR 1=1 --"*`, // unclosed quote: phrase to the end
		"   ":                 "",
	} {
		if got := ftsQuery(in); got != want {
			t.Errorf("ftsQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func addFakeSnapshot(t *testing.T, s *Server, id, session, jsonl string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.tgz")
	w, _ := bundle.NewWriter(p)
	w.Add("claude/session.jsonl", []byte(jsonl))
	if err := w.Close(bundle.Manifest{Tool: model.ToolClaudeCode, SessionID: session}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(p)
	defer f.Close()
	sha, size, err := s.blobs.Put(f, "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.AddSnapshot(Snapshot{ID: id, DeviceID: "dev1", DeviceName: "laptop", Tool: model.ToolClaudeCode, SessionID: session,
		ProjectPath: "/home/u/web", Title: "Fix proxy", SizeBytes: size, BlobSha: sha, Reason: "manual", CreatedAt: now()}); err != nil {
		t.Fatal(err)
	}
}

func TestIndexAndSearch(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	addFakeSnapshot(t, s, "snapA", "sess-1", `{"type":"user","timestamp":"2026-11-01T10:00:00Z","message":{"content":"nginx keeps returning 502 bad gateway"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"The upstream on port 3000 is down."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"systemctl status gunicorn"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"gunicorn.service failed"}]}}
`)
	s.index.runOnce(context.Background())

	search := func(q string) map[string]any {
		r := httptest.NewRequest("GET", "/api/search?"+q, nil)
		w := httptest.NewRecorder()
		s.handleSearch(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	groups := func(m map[string]any) []any { g, _ := m["groups"].([]any); return g }

	res := search("q=bad+gatew")
	if g := groups(res); len(g) != 1 {
		t.Fatalf("want 1 group, got %v", res)
	}
	hit := groups(res)[0].(map[string]any)["hits"].([]any)[0].(map[string]any)
	if !strings.Contains(hit["snippet"].(string), "\x01bad\x02") || hit["role"] != "user" {
		t.Fatalf("snippet/role: %v", hit)
	}
	if g := groups(search("q=gunicorn")); len(g) != 0 {
		t.Fatalf("tool traffic must not match in chat scope: %v", g)
	}
	if g := groups(search("q=gunicorn&scope=all")); len(g) != 1 || g[0].(map[string]any)["matches"].(float64) != 2 {
		t.Fatalf("scope=all should find the call and its result: %v", g)
	}
	if g := groups(search("q=upstream&scope=prompts")); len(g) != 0 {
		t.Fatalf("prompts scope must skip replies: %v", g)
	}
	if g := groups(search(`q=x"+OR+1=1+--`)); g == nil {
		t.Fatal("hostile query must not error")
	}

	// A newer snapshot replaces the indexed content.
	addFakeSnapshot(t, s, "snapB", "sess-1", `{"type":"user","message":{"content":"totally different words"}}`+"\n")
	s.store.db.Exec(`UPDATE snapshots SET created_at = created_at + 10 WHERE id = 'snapB'`)
	s.index.runOnce(context.Background())
	if g := groups(search("q=nginx")); len(g) != 0 {
		t.Fatalf("old snapshot content still indexed: %v", g)
	}
	if g := groups(search("q=different")); len(g) != 1 {
		t.Fatalf("new content not indexed")
	}

	// Transcript endpoint, gzipped.
	r := httptest.NewRequest("GET", "/api/transcript?snapshot=snapA", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	s.handleTranscript(w, r)
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("transcript: %d %v", w.Code, w.Header())
	}
	r = httptest.NewRequest("GET", "/api/transcript?device=dev1&tool=claude-code&session=sess-1", nil)
	w = httptest.NewRecorder()
	s.handleTranscript(w, r)
	var tr struct {
		Snapshot Snapshot         `json:"snapshot"`
		Entries  []map[string]any `json:"entries"`
	}
	json.Unmarshal(w.Body.Bytes(), &tr)
	if tr.Snapshot.ID != "snapB" || len(tr.Entries) != 1 {
		t.Fatalf("latest transcript: %s %d", tr.Snapshot.ID, len(tr.Entries))
	}
}
