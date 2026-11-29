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
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// A real agent, in process, backs up a tool's environment and restores it.
func TestEnvBackupAndRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CAC_AGENT_CONFIG", filepath.Join(t.TempDir(), "agent.json"))
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	c := filepath.Join(home, ".claude")
	os.MkdirAll(filepath.Join(c, "skills", "review"), 0o755)
	os.WriteFile(filepath.Join(c, "skills", "review", "SKILL.md"), []byte("review skill"), 0o644)
	os.WriteFile(filepath.Join(c, "settings.json"), []byte(`{"model":"opus"}`), 0o644)
	os.WriteFile(filepath.Join(c, ".credentials.json"), []byte(`{"secret":1}`), 0o600)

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

	if !s.envSettings().Enabled {
		t.Fatal("environment backups should be on by default")
	}
	j := s.jobs.newJob("env-backup", "test", nil)
	if et := s.jobs.backupEnvs(j, nil, "manual", "", false); et.Stored != 1 || et.Failed != 0 {
		t.Fatalf("first pass %+v %+v", et, j.Log)
	}
	first, ok := s.store.LatestEnvSnapshot("dev1", model.ToolClaudeCode)
	if !ok || first.Files != 2 || first.Root != c || !s.blobs.Has(first.BlobSha) || len(first.Items) != 2 {
		t.Fatalf("snapshot %+v", first)
	}
	if s.jobs.envChanged() {
		t.Fatal("unchanged environment reported as changed")
	}
	if et := s.jobs.backupEnvs(j, nil, "manual", "", false); et.Unchanged != 1 || et.Stored != 0 {
		t.Fatalf("second pass %+v", et)
	}
	time.Sleep(10 * time.Millisecond)
	os.MkdirAll(filepath.Join(c, "agents"), 0o755)
	os.WriteFile(filepath.Join(c, "agents", "helper.md"), []byte("helper agent"), 0o644)
	if !s.jobs.envChanged() {
		t.Fatal("a new agent file should count as a change")
	}
	if et := s.jobs.backupEnvs(j, []string{"dev1"}, "manual", "", false); et.Stored != 1 {
		t.Fatalf("third pass %+v", et)
	}
	second, _ := s.store.LatestEnvSnapshot("dev1", model.ToolClaudeCode)

	// Change the device, then plan and restore the backup over it.
	os.WriteFile(filepath.Join(c, "settings.json"), []byte(`{"model":"haiku"}`), 0o644)
	os.RemoveAll(filepath.Join(c, "skills"))
	out, err := s.jobs.EnvRestorePlan(ctx, second.ID, EnvRestoreParams{TargetDeviceID: "dev1", Items: []string{"settings.json", "skills"}})
	if err != nil {
		t.Fatal(err)
	}
	plan := out["plan"].(agentenv.Result)
	if !plan.DryRun || len(plan.Changes) != 2 {
		t.Fatalf("plan %+v", plan)
	}
	rj, err := s.jobs.StartEnvRestore(second.ID, EnvRestoreParams{TargetDeviceID: "dev1", Items: []string{"settings.json", "skills"}, Mode: agentenv.ModeReplace})
	if err != nil {
		t.Fatal(err)
	}
	waitJobID(t, s, rj.ID)
	if b, _ := os.ReadFile(filepath.Join(c, "settings.json")); string(b) != `{"model":"opus"}` {
		t.Fatalf("settings not restored: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(c, "skills", "review", "SKILL.md")); string(b) != "review skill" {
		t.Fatalf("skill not restored: %s", b)
	}
	if _, err := s.jobs.StartEnvRestore(second.ID, EnvRestoreParams{TargetDeviceID: "dev1", Mode: "overwrite"}); err == nil {
		t.Fatal("bad mode accepted")
	}

	// Turned off: full backups skip environments.
	s.putEnvSettings([]byte(`{"enabled":false}`))
	if s.envSettings().Enabled || s.jobs.envChanged() {
		t.Fatal("setting ignored")
	}
	s.putEnvSettings([]byte(`{"enabled":true}`))

	// Retention keeps the newest per device and tool; sweeps leave it alone.
	if n, _ := s.jobs.pruneEnvs(RetentionPolicy{KeepLast: 1}); n != 1 || s.blobs.Has(first.BlobSha) {
		t.Fatalf("pruned %d; old file still there: %v", n, s.blobs.Has(first.BlobSha))
	}
	if !s.store.BlobReferenced(second.BlobSha) {
		t.Fatal("kept backup not referenced")
	}
	snaps, _ := s.store.snapshotsLite()
	for _, o := range s.orphanBlobs(snaps) {
		if o.sha == second.BlobSha {
			t.Fatal("environment backup counted as orphan")
		}
	}
}

// Environment backups go off-site and come back on a fresh server.
func TestEnvBackupOffsite(t *testing.T) {
	root := t.TempDir()
	s1 := newOffsiteServer(t, root)
	addFakeSnapshot(t, s1, "a1", "sess-1", `{"type":"user","message":{"content":"hi"}}`+"\n")
	sha, size, err := s1.blobs.Put(strings.NewReader("pretend tar.gz of the environment"), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s1.store.AddEnvSnapshot(EnvSnapshot{ID: "e1", DeviceID: "dev1", DeviceName: "laptop", Tool: model.ToolCodex, Home: "/home/u", Root: "/home/u/.codex",
		Files: 2, Bytes: 100, SizeBytes: size, BlobSha: sha, Items: []agentenv.Item{{Name: "config.toml", Kind: "settings", Files: 1}}, Reason: "manual", CreatedAt: now()})
	cfg := map[string]any{"kind": "folder", "folder": "cac"}
	const pass = "purple elephant library 42"
	if code, out := call(t, s1.handleOffsiteConnect, "POST", map[string]any{"config": cfg, "passphrase": pass}); code != 200 {
		t.Fatalf("connect: %d %v", code, out)
	}
	if j := waitJob(t, s1, "offsite"); j.Status != "done" {
		t.Fatalf("sync %s %+v", j.Status, j.Log)
	}
	if st := s1.offsiteStatus(); st.Objects != 2 {
		t.Fatalf("environment file not uploaded: %+v", st)
	}
	clearJobs(s1)
	s1.jobs.StartOffsiteSync("manual")
	if j := waitJob(t, s1, "offsite"); j.Status != "done" || s1.offsiteStatus().Objects != 2 {
		t.Fatalf("second sync swept it: %s %+v", j.Status, s1.offsiteStatus())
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
	e, err := s2.store.EnvSnapshot("e1")
	if err != nil || !s2.blobs.Has(e.BlobSha) || e.Reason != "offsite" || len(e.Items) != 1 {
		t.Fatalf("environment backup not brought back: %+v %v", e, err)
	}
}
