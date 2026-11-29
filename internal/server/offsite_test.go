package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newOffsiteServer(t *testing.T, offsiteRoot string) *Server {
	t.Helper()
	s, err := New(Config{DataDir: t.TempDir(), OffsiteRoot: offsiteRoot}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func call(t *testing.T, h http.HandlerFunc, method string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(method, "/", bytes.NewReader(b)))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func waitJob(t *testing.T, s *Server, kind string) *Job {
	t.Helper()
	for i := 0; i < 500; i++ {
		jobs, _ := s.store.Jobs(20)
		for _, j := range jobs {
			if j.Kind == kind && j.Status != "queued" && j.Status != "running" {
				if s.jobs.offsiteMu.TryLock() { // the goroutine has let go
					s.jobs.offsiteMu.Unlock()
					return &j
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no finished %s job", kind)
	return nil
}

func clearJobs(s *Server) { s.store.db.Exec(`DELETE FROM jobs`) }

func TestOffsiteRoundTrip(t *testing.T) {
	root := t.TempDir()
	s1 := newOffsiteServer(t, root)
	line := `{"type":"user","message":{"content":"secret plan %d"}}` + "\n"
	addFakeSnapshot(t, s1, "a1", "sess-1", fmt.Sprintf(line, 1))
	addFakeSnapshot(t, s1, "a2", "sess-1", fmt.Sprintf(line, 2))
	addFakeSnapshot(t, s1, "b1", "sess-2", fmt.Sprintf(line, 2))
	cfg := map[string]any{"kind": "folder", "folder": "cac"}

	code, out := call(t, s1.handleOffsiteTest, "POST", cfg)
	if code != 200 || out["existing"] != false {
		t.Fatalf("test: %d %v", code, out)
	}
	if code, out := call(t, s1.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": "short"}); code != 400 {
		t.Fatalf("short passphrase accepted: %v", out)
	}
	const pass = "purple elephant library 42"
	if code, out := call(t, s1.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatalf("connect: %d %v", code, out)
	}
	j := waitJob(t, s1, "offsite")
	if j.Status != "done" {
		t.Fatalf("sync %s: %s %+v", j.Status, j.Error, j.Log)
	}
	st := s1.offsiteStatus()
	if !st.OK || st.Snapshots != 3 || st.Sessions != 2 || st.Objects != 3 || st.Uploaded != 3 || st.RemoteOnly != 0 {
		t.Fatalf("status %+v", st)
	}

	// Nothing readable leaves the server: no paths, titles or session ids.
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, leak := range []string{"/home/u/web", "Fix proxy", "sess-1", "laptop", "secret plan", s1.mustSnap(t, "a1").BlobSha} {
			if bytes.Contains(b, []byte(leak)) {
				t.Errorf("%s contains %q in the clear", p, leak)
			}
		}
		return nil
	})

	// A second sync uploads nothing new.
	clearJobs(s1)
	if _, err := s1.jobs.StartOffsiteSync("manual"); err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, s1, "offsite"); j.Status != "done" || s1.offsiteStatus().Uploaded != 0 || s1.offsiteStatus().Verified == 0 {
		t.Fatalf("second sync: %s %+v", j.Status, s1.offsiteStatus())
	}

	// A fresh server (the old one is gone) connects with the passphrase.
	s2 := newOffsiteServer(t, root)
	code, out = call(t, s2.handleOffsiteTest, "POST", cfg)
	if code != 200 || out["existing"] != true {
		t.Fatalf("fresh test: %v", out)
	}
	if code, out := call(t, s2.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": "purple elephant library 43"}); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "passphrase") {
		t.Fatalf("wrong passphrase: %d %v", code, out)
	}
	if code, _ := call(t, s2.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatal("connect with the right passphrase")
	}
	waitJob(t, s2, "offsite")
	if st := s2.offsiteStatus(); st.RemoteOnly != 2 || st.Removed != 0 || st.Retired != 3 || st.Objects != 3 {
		t.Fatalf("fresh server should see 2 sessions to bring back: %+v", st)
	}
	clearJobs(s2)
	if _, err := s2.jobs.StartOffsiteRestore(); err != nil {
		t.Fatal(err)
	}
	j = waitJob(t, s2, "offsite-restore")
	if j.Status != "done" {
		t.Fatalf("restore %s: %s %+v", j.Status, j.Error, j.Log)
	}
	for _, id := range []string{"a2", "b1"} { // the newest of each session
		x := s2.mustSnap(t, id)
		if !s2.blobs.Has(x.BlobSha) || x.ProjectPath != "/home/u/web" || x.Reason != "offsite" {
			t.Fatalf("restored %+v", x)
		}
	}
	if _, err := s2.store.Snapshot("a1"); err == nil {
		t.Fatal("only the newest backup of each session is brought back")
	}
	if s2.offsiteStatus().RemoteOnly != 0 {
		t.Fatal("nothing left to bring back")
	}
	if j := waitJob(t, s2, "offsite"); j.Status != "done" { // started automatically
		t.Fatal("sync after bringing back")
	}
	if st := s2.offsiteStatus(); st.Snapshots != 2 || st.Retired != 1 || st.Removed != 0 || st.Objects != 3 || st.Uploaded != 0 {
		t.Fatalf("after bringing back, the older backup stays off-site as removed: %+v", st)
	}

	// A damaged object is caught, never stored.
	s3 := newOffsiteServer(t, root)
	if code, _ := call(t, s3.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatal("connect s3")
	}
	waitJob(t, s3, "offsite")
	filepath.WalkDir(filepath.Join(root, "cac", "blobs"), func(p string, d fs.DirEntry, err error) error {
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			b[len(b)-20] ^= 0xff
			os.WriteFile(p, b, 0o600)
		}
		return nil
	})
	s3.jobs.StartOffsiteRestore()
	if j := waitJob(t, s3, "offsite-restore"); j.Status != "partial" {
		t.Fatalf("damaged restore: %s", j.Status)
	}
	snaps, _ := s3.store.Snapshots("")
	if len(snaps) != 0 {
		t.Fatal("a damaged backup must not be added")
	}
	entries, _ := os.ReadDir(s3.blobs.root)
	for _, e := range entries {
		if e.Name() != "tmp" {
			t.Fatalf("a damaged blob was stored: %s", e.Name())
		}
	}
}

func (s *Server) mustSnap(t *testing.T, id string) Snapshot {
	t.Helper()
	x, err := s.store.Snapshot(id)
	if err != nil {
		t.Fatalf("snapshot %s: %v", id, err)
	}
	return x
}

func TestNextManifest(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	snap := func(id, sess string) Snapshot {
		return Snapshot{ID: id, DeviceID: "d", Tool: "claude-code", SessionID: sess, CreatedAt: 1}
	}
	m1 := nextManifest(nil, []Snapshot{snap("a", "s1"), snap("b", "s2")}, 30, now)
	if len(m1.Snapshots) != 2 || len(m1.Removed) != 0 {
		t.Fatalf("first: %+v", m1)
	}
	// A new, empty server: everything is carried as removed, not forgotten.
	m2 := nextManifest(&m1, nil, 30, now.Add(time.Hour))
	if len(m2.Snapshots) != 0 || len(m2.Removed) != 2 {
		t.Fatalf("empty server: %+v", m2)
	}
	if ro := remoteOnly(nil, &m2); len(ro) != 2 {
		t.Fatalf("both sessions can be brought back: %+v", ro)
	}
	// Brought back: "a" is current again and no longer listed as removed.
	m3 := nextManifest(&m2, []Snapshot{snap("a", "s1")}, 30, now.Add(2*time.Hour))
	if len(m3.Snapshots) != 1 || len(m3.Removed) != 1 || m3.Removed[0].ID != "b" {
		t.Fatalf("after bringing back: %+v", m3)
	}
	if ro := remoteOnly([]Snapshot{snap("a", "s1")}, &m3); len(ro) != 1 || ro[0].ID != "b" {
		t.Fatalf("remote only: %+v", ro)
	}
	// Removed entries expire after keepDays, and never repeat.
	m4 := nextManifest(&m3, []Snapshot{snap("a", "s1")}, 30, now.AddDate(0, 0, 29))
	if len(m4.Removed) != 1 {
		t.Fatal("still within 30 days")
	}
	m5 := nextManifest(&m4, []Snapshot{snap("a", "s1")}, 30, now.AddDate(0, 0, 31))
	if len(m5.Removed) != 0 {
		t.Fatalf("expired: %+v", m5.Removed)
	}
}

func TestOffsiteFolderGuard(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	for _, bad := range []string{"../x", "a/../../b", "/abs/../.."} {
		if _, err := s.folderPath(bad); err == nil {
			t.Errorf("folder %q should be refused", bad)
		}
	}
	s2 := newOffsiteServer(t, filepath.Join(t.TempDir(), "missing"))
	if _, err := s2.folderPath("x"); err == nil || !strings.Contains(err.Error(), "mounted") {
		t.Fatalf("unmounted root: %v", err)
	}
}
