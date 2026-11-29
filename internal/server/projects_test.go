package server

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agent"
)

// A real agent, in process, backs up and restores a project folder.
func TestProjectBackupAndRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CAC_AGENT_CONFIG", filepath.Join(t.TempDir(), "agent.json"))
	proj := filepath.Join(home, "code", "app")
	os.MkdirAll(filepath.Join(proj, "src"), 0o755)
	os.WriteFile(filepath.Join(proj, "src", "main.go"), []byte("package main"), 0o644)
	os.WriteFile(filepath.Join(proj, "README.md"), []byte("hello"), 0o644)
	os.MkdirAll(filepath.Join(proj, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(proj, "node_modules", "x", "i.js"), []byte("dep"), 0o644)

	s := newOffsiteServer(t, t.TempDir())
	hs := httptest.NewServer(s.routes())
	defer hs.Close()
	s.store.CreateEnrollCode("CODE-1", time.Hour)
	s.store.Enroll("CODE-1", "dev1", "tok-1", "box", "box", "linux", "amd64", home)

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

	if err := s.putProjectSettings([]byte(`{"enabled":true,"mode":"all","maxMB":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.putProjectSettings([]byte(`{"mode":"zip"}`)); err == nil {
		t.Fatal("bad mode accepted")
	}
	sessions := []Session{
		{DeviceID: "dev1", DeviceName: "box", ProjectPath: proj},
		{DeviceID: "dev1", DeviceName: "box", ProjectPath: proj + "/"}, // same folder
		{DeviceID: "dev1", DeviceName: "box", ProjectPath: home},       // home itself: skipped
	}
	j := s.jobs.newJob("backup", "test", nil)
	pt := s.jobs.backupProjects(j, sessions, "manual", false)
	if pt.Stored != 1 || pt.Skipped != 1 || pt.Failed != 0 {
		t.Fatalf("first pass %+v %+v", pt, j.Log)
	}
	first, ok := s.store.LatestProjectSnapshot("dev1", proj)
	if !ok || first.Files != 2 || first.Mode != "all" || !s.blobs.Has(first.BlobSha) {
		t.Fatalf("snapshot %+v", first)
	}

	// Unchanged: nothing new. A skipped dependency folder doesn't count.
	os.WriteFile(filepath.Join(proj, "node_modules", "x", "j.js"), []byte("dep"), 0o644)
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Unchanged != 1 {
		t.Fatalf("second pass %+v", pt)
	}
	// A change: a new backup.
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(filepath.Join(proj, "src", "util.go"), []byte("package main // util"), 0o644)
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Stored != 1 {
		t.Fatalf("third pass %+v", pt)
	}
	second, _ := s.store.LatestProjectSnapshot("dev1", proj)
	if second.ID == first.ID || second.Files != 3 {
		t.Fatalf("second snapshot %+v", second)
	}
	// Too big for the limit: skipped, not failed.
	big := make([]byte, 2<<20)
	os.WriteFile(filepath.Join(proj, "big.bin"), big, 0o644)
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Skipped != 1 || pt.Failed != 0 {
		t.Fatalf("big pass %+v", pt)
	}
	os.Remove(filepath.Join(proj, "big.bin"))

	// Restore into a new folder.
	target := filepath.Join(home, "restored")
	plan, err := s.jobs.ProjectRestorePlan(ctx, ProjectRestoreParams{ID: second.ID, TargetDeviceID: "dev1", TargetPath: target})
	if err != nil || plan["targetPath"] != target {
		t.Fatalf("plan %v %v", plan, err)
	}
	rj, err := s.jobs.StartProjectRestore(ProjectRestoreParams{ID: second.ID, TargetDeviceID: "dev1", TargetPath: target})
	if err != nil {
		t.Fatal(err)
	}
	waitJobID(t, s, rj.ID)
	if b, err := os.ReadFile(filepath.Join(target, "src", "util.go")); err != nil || string(b) != "package main // util" {
		t.Fatalf("restored file: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(target, "node_modules")); err == nil {
		t.Fatal("dependencies were restored")
	}

	// Exclusions: a pattern and an absolute folder inside the project.
	os.MkdirAll(filepath.Join(proj, "logs"), 0o755)
	os.WriteFile(filepath.Join(proj, "logs", "a.txt"), []byte("log"), 0o644)
	os.WriteFile(filepath.Join(proj, "src", "x.tmp"), []byte("tmp"), 0o644)
	if err := s.putProjectSettings([]byte(`{"exclude":["*.tmp","~/code/app/logs"]}`)); err != nil {
		t.Fatal(err)
	}
	// Both new files are excluded, so the folder is unchanged.
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Unchanged != 1 {
		t.Fatalf("exclude pass %+v", pt)
	}
	// Without the list they count: a new copy with all 5 files.
	s.putProjectSettings([]byte(`{"exclude":[]}`))
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Stored != 1 {
		t.Fatalf("no-exclude pass %+v", pt)
	}
	third, _ := s.store.LatestProjectSnapshot("dev1", proj)
	if third.Files != 5 {
		t.Fatalf("expected 5 files, got %d", third.Files)
	}
	// The whole project excluded: skipped.
	if err := s.putProjectSettings([]byte(`{"exclude":["~/code"]}`)); err != nil {
		t.Fatal(err)
	}
	if pt := s.jobs.backupProjects(j, sessions[:1], "manual", false); pt.Skipped != 1 || pt.Stored != 0 {
		t.Fatalf("excluded project %+v", pt)
	}
	s.putProjectSettings([]byte(`{"exclude":[]}`))

	// Retention keeps the newest per folder and frees the older file.
	n, _ := s.jobs.pruneProjects(RetentionPolicy{KeepLast: 1})
	second = third
	if n != 2 || s.blobs.Has(first.BlobSha) && first.BlobSha != second.BlobSha {
		t.Fatalf("pruned %d, old blob still there: %v", n, s.blobs.Has(first.BlobSha))
	}
	if !s.store.BlobReferenced(second.BlobSha) {
		t.Fatal("kept backup not referenced")
	}
	// Orphan sweeps must not treat project files as strays.
	snaps, _ := s.store.snapshotsLite()
	for _, o := range s.orphanBlobs(snaps) {
		if o.sha == second.BlobSha {
			t.Fatal("project backup counted as orphan")
		}
	}
}

func waitJobID(t *testing.T, s *Server, id string) Job {
	t.Helper()
	for i := 0; i < 500; i++ {
		jobs, _ := s.store.Jobs(20)
		for _, j := range jobs {
			if j.ID == id && j.Status != "running" && j.Status != "queued" {
				if j.Status != "done" {
					t.Fatalf("job %s: %s %+v", j.Status, j.Error, j.Log)
				}
				return j
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job didn't finish")
	return Job{}
}

// Project-folder backups go off-site with the sessions and come back on a
// fresh server.
func TestProjectBackupOffsite(t *testing.T) {
	root := t.TempDir()
	s1 := newOffsiteServer(t, root)
	addFakeSnapshot(t, s1, "a1", "sess-1", `{"type":"user","message":{"content":"hi"}}`+"\n")
	sha, size, err := s1.blobs.Put(strings.NewReader("pretend tar.gz of the project"), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s1.store.AddProjectSnapshot(ProjectSnapshot{ID: "p1", DeviceID: "dev1", DeviceName: "laptop", ProjectPath: "/home/u/web", Home: "/home/u",
		Mode: "git", Files: 3, Bytes: 100, SizeBytes: size, BlobSha: sha, Reason: "manual", CreatedAt: now()})
	cfg := map[string]any{"kind": "folder", "folder": "cac"}
	const pass = "purple elephant library 42"
	if code, out := call(t, s1.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatalf("connect: %d %v", code, out)
	}
	if j := waitJob(t, s1, "offsite"); j.Status != "done" {
		t.Fatalf("sync %s %+v", j.Status, j.Log)
	}
	if st := s1.offsiteStatus(); st.Objects != 2 || st.Uploaded != 2 {
		t.Fatalf("project file not uploaded: %+v", st)
	}
	// A second sync must not sweep the project file away.
	clearJobs(s1)
	s1.jobs.StartOffsiteSync("manual")
	if j := waitJob(t, s1, "offsite"); j.Status != "done" || s1.offsiteStatus().Objects != 2 {
		t.Fatalf("second sync: %s %+v", j.Status, s1.offsiteStatus())
	}

	s2 := newOffsiteServer(t, root)
	if code, _ := call(t, s2.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatal("connect s2")
	}
	waitJob(t, s2, "offsite")
	clearJobs(s2)
	if _, err := s2.jobs.StartOffsiteRestore(); err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, s2, "offsite-restore"); j.Status != "done" {
		t.Fatalf("restore %s %+v", j.Status, j.Log)
	}
	p, err := s2.store.ProjectSnapshot("p1")
	if err != nil || !s2.blobs.Has(p.BlobSha) || p.Reason != "offsite" {
		t.Fatalf("project backup not brought back: %+v %v", p, err)
	}
}

func TestProjectExcludeRules(t *testing.T) {
	for _, bad := range [][]string{{"~"}, {"/"}, {"~/a/../b"}, {"~/src/*"}, {"../up"}, {"a/**/b"}, {"[x"}} {
		if _, err := validateExclude(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	list, err := validateExclude([]string{" dist ", "", "*.log", "~/scratch", "/srv/big", "data/raw"})
	if err != nil || len(list) != 5 {
		t.Fatalf("%v %v", list, err)
	}
	cases := []struct {
		project, skip string
		patterns      []string
	}{
		{"/home/u/scratch/x", "~/scratch", nil},
		{"/home/u/scratch", "~/scratch", nil},
		{"/home/u/scratchpad", "", []string{"dist", "*.log", "data/raw"}},
		{"/srv/big", "/srv/big", nil},
		{"/home/u", "", []string{"dist", "*.log", "data/raw", "/scratch/"}},
	}
	for _, c := range cases {
		skip, pats := projectExclude(list, c.project, "/home/u")
		if skip != c.skip || strings.Join(pats, ",") != strings.Join(c.patterns, ",") {
			t.Errorf("%s: skip %q patterns %v", c.project, skip, pats)
		}
	}
}
