package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestPrunePlan(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	var snaps []snapLite
	add := func(skey string, at time.Time) string {
		id := fmt.Sprintf("%s-%d", skey, len(snaps))
		snaps = append(snaps, snapLite{id: id, skey: skey, blob: id, created: at.UnixMilli(), size: 100})
		return id
	}
	// Session A: one backup an hour for 2 days, then one a day back 400 days.
	for h := 0; h < 48; h++ {
		add("A", now.Add(-time.Duration(h)*time.Hour))
	}
	for d := 2; d < 400; d++ {
		add("A", now.AddDate(0, 0, -d))
	}
	// Session B: a single ancient backup (e.g. a deleted session).
	onlyB := add("B", now.AddDate(-3, 0, 0))

	p := RetentionPolicy{KeepLast: 5, Days: 30, Weeks: 12, Months: 12}
	del := prunePlan(p, snaps, now)
	if del[onlyB] {
		t.Fatal("the only backup of a session must be kept")
	}
	if del[snaps[0].id] {
		t.Fatal("the newest backup must be kept")
	}
	kept := 0
	for _, x := range snaps {
		if x.skey == "A" && !del[x.id] {
			kept++
		}
	}
	// 5 newest (today) + ~29 more days + ~8 more weeks + ~9 more months: a few dozen, not hundreds.
	if kept < 40 || kept > 60 {
		t.Fatalf("kept %d of session A", kept)
	}
	// Nothing older than the monthly window survives, except the newest.
	for _, x := range snaps {
		if x.skey == "A" && !del[x.id] && time.UnixMilli(x.created).Before(now.AddDate(0, -13, 0)) {
			t.Fatalf("kept a snapshot from %v", time.UnixMilli(x.created))
		}
	}
	// All zeros: only the newest of each session stays.
	del = prunePlan(RetentionPolicy{}, snaps, now)
	if len(del) != len(snaps)-2 {
		t.Fatalf("zero policy: deleted %d of %d", len(del), len(snaps))
	}
}

func TestPruneJob(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","message":{"content":"hello %d"}}` + "\n"
	addFakeSnapshot(t, s, "old", "sess-1", fmt.Sprintf(line, 1))
	addFakeSnapshot(t, s, "new", "sess-1", fmt.Sprintf(line, 2))
	addFakeSnapshot(t, s, "dup", "sess-2", fmt.Sprintf(line, 2)) // same content as "new": shares its blob
	s.store.db.Exec(`UPDATE snapshots SET created_at = created_at - 86400000*400 WHERE id='old'`)
	oldSnap, _ := s.store.Snapshot("old")
	newSnap, _ := s.store.Snapshot("new")
	s.index.Entries("old") // creates a transcript cache file for the old blob

	_ = s.store.SetSetting("retention", `{"enabled":true,"keepLast":1,"days":0,"weeks":0,"months":0}`)
	pv, _, _, _ := s.previewRetention(s.retention())
	if pv.Delete != 1 || pv.FreeBytes != oldSnap.SizeBytes {
		t.Fatalf("preview %+v", pv)
	}
	if _, err := s.jobs.StartPrune("manual"); err != nil {
		t.Fatal(err)
	}
	j := waitPrune(t, s)
	if j.Status != "done" {
		t.Fatalf("job %s: %s", j.Status, j.Error)
	}
	if _, err := s.store.Snapshot("old"); err == nil {
		t.Fatal("old snapshot still there")
	}
	if s.blobs.Has(oldSnap.BlobSha) {
		t.Fatal("unused blob not removed")
	}
	if !s.blobs.Has(newSnap.BlobSha) {
		t.Fatal("a blob still in use was removed")
	}
	if n := len(s.orphanBlobs(nil)); n != 0 {
		// fresh files are never orphans (younger than a day)
		t.Fatalf("orphans: %d", n)
	}
	if s.retentionDue() {
		t.Fatal("cleanup should not be due right after a run")
	}
	_ = context.Background
}

// waitPrune reads the job from the store; the runner's copy is still being written.
func waitPrune(t *testing.T, s *Server) Job {
	t.Helper()
	for i := 0; i < 250; i++ {
		jobs, _ := s.store.Jobs(5)
		for _, j := range jobs {
			if j.Kind == "prune" && (j.Status == "done" || j.Status == "failed") {
				s.jobs.backupMu.Lock() // the goroutine has let go
				s.jobs.backupMu.Unlock()
				return j
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("prune job did not finish")
	return Job{}
}
