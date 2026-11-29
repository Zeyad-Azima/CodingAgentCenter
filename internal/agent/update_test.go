package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestSelfUpdate(t *testing.T) {
	dir := t.TempDir()
	old := []byte("#!/bin/sh\necho old\n")
	exe := filepath.Join(dir, "cac-agent")
	os.WriteFile(exe, old, 0o755)
	selfOnce.Do(func() {}) // pin the "running binary" to the temp copy
	selfPath, selfHash, selfErr = exe, sum(old), nil
	t.Setenv("CAC_AGENT_CONFIG", filepath.Join(dir, "config.json"))

	var serve []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(serve) }))
	defer srv.Close()
	a := New(Config{Server: srv.URL}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	path := "/downloads/cac-agent-" + runtime.GOOS + "-" + runtime.GOARCH
	ctx := context.Background()
	intact := func(why string) {
		t.Helper()
		if b, _ := os.ReadFile(exe); string(b) != string(old) {
			t.Fatalf("%s: the running binary was changed", why)
		}
		left, _ := filepath.Glob(filepath.Join(dir, ".cac-agent-*"))
		if len(left) > 0 {
			t.Fatalf("%s: temp files left: %v", why, left)
		}
	}

	good := []byte("#!/bin/sh\necho 9.9.9\n")
	serve = good
	if _, err := a.selfUpdate(ctx, model.UpdateRequest{Path: "/downloads/cac-agent-plan9-mips", SHA256: sum(good), Size: int64(len(good))}); err == nil {
		t.Fatal("other platform accepted")
	}
	if _, err := a.selfUpdate(ctx, model.UpdateRequest{Path: path, SHA256: sum([]byte("x")), Size: int64(len(good))}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("bad checksum: %v", err)
	}
	intact("bad checksum")
	broken := []byte("#!/bin/sh\nexit 3\n")
	serve = broken
	if _, err := a.selfUpdate(ctx, model.UpdateRequest{Path: path, SHA256: sum(broken), Size: int64(len(broken))}); err == nil || !strings.Contains(err.Error(), "doesn't run") {
		t.Fatalf("broken binary: %v", err)
	}
	intact("broken binary")
	if res, err := a.selfUpdate(ctx, model.UpdateRequest{Path: path, SHA256: sum(old), Size: int64(len(old))}); err != nil || !res.Current || res.Restarting {
		t.Fatalf("same build: %+v %v", res, err)
	}

	SaveConfig(Config{Server: srv.URL, NoUpdates: true})
	serve = good
	if _, err := a.selfUpdate(ctx, model.UpdateRequest{Path: path, SHA256: sum(good), Size: int64(len(good))}); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("updates off: %v", err)
	}
	intact("updates off")
	if h := a.hello(); h.UpdateBlocked == "" || h.AgentSHA != sum(old) {
		t.Fatalf("hello %+v", h)
	}
	SaveConfig(Config{Server: srv.URL})

	res, err := a.selfUpdate(ctx, model.UpdateRequest{Path: path, SHA256: sum(good), Size: int64(len(good))})
	if err != nil || !res.Restarting || res.From != sum(old) {
		t.Fatalf("update: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(good) {
		t.Fatal("not swapped in")
	}
	if b, _ := os.ReadFile(exe + ".prev"); string(b) != string(old) {
		t.Fatal("previous binary not kept")
	}
	if st, _ := os.Stat(exe); st.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", st.Mode())
	}
}
