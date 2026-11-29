package server

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExportEndpoints(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	addFakeSnapshot(t, s, "s1", "sess-1", `{"type":"user","timestamp":"2026-11-01T10:00:00Z","message":{"content":"how do I fix the 502"}}`+"\n"+
		`{"type":"assistant","timestamp":"2026-11-01T10:00:05Z","message":{"content":[{"type":"text","text":"Check **nginx** upstream"}]}}`+"\n")
	addFakeSnapshot(t, s, "s2", "sess-2", `{"type":"user","message":{"content":"second"}}`+"\n")
	h := s.routes()
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/export?"+q, nil))
		return rec
	}
	rec := get("snapshot=s1&format=md")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "how do I fix the 502") || !strings.Contains(rec.Body.String(), "Check **nginx** upstream") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), `filename="web-fix-proxy-sess-1.md"`) {
		t.Fatalf("md: %d %s %s", rec.Code, rec.Header(), rec.Body)
	}
	rec = get("device=dev1&tool=claude-code&session=sess-1&format=html&tools=none")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<strong>nginx</strong>") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("html: %d %s", rec.Code, rec.Header())
	}
	if rec := get("snapshot=s1&format=pdf"); rec.Code != 400 {
		t.Fatal("bad format accepted")
	}
	if rec := get("device=dev1&tool=claude-code&session=nope&format=md"); rec.Code != 404 {
		t.Fatal("missing session")
	}

	rec = httptest.NewRecorder()
	zreq := httptest.NewRequest("POST", "/api/export/zip", strings.NewReader(`{"format":"md","sessions":[
		{"deviceId":"dev1","tool":"claude-code","sessionId":"sess-1"},{"deviceId":"dev1","tool":"claude-code","sessionId":"sess-2"},
		{"deviceId":"dev1","tool":"claude-code","sessionId":"gone"}]}`))
	zreq.Header.Set("X-Requested-With", "cac")
	h.ServeHTTP(rec, zreq)
	if rec.Code != 200 || rec.Header().Get("X-Export-Missing") != "1" {
		t.Fatalf("zip: %d %s", rec.Code, rec.Body)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range zr.File {
		names = append(names, f.Name)
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		if !strings.Contains(string(b), "# Fix proxy") {
			t.Fatalf("%s: %s", f.Name, b)
		}
	}
	if strings.Join(names, ",") != "laptop/web-fix-proxy-sess-1.md,laptop/web-fix-proxy-sess-2.md" {
		t.Fatalf("names %v", names)
	}
}
