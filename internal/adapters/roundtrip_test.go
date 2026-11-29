package adapters_test

// Round-trip tests against the real data on this machine. Read-only on the
// source; all writes go to a temporary "other machine" home.
//
//	CAC_REAL_DATA=1 go test ./internal/adapters/ -v

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/claudecode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/opencode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

type adapter interface {
	List() ([]model.SessionMeta, error)
	Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error)
	Import(b *bundle.Bundle, req model.ImportRequest) (model.ImportResult, error)
	Delete(req model.DeleteRequest) (model.DeleteResult, error)
}

// moveAndDelete moves session id from a (a temp copy, never real data) to b,
// the way a move job does: export, import + verify, then delete with the
// fingerprint of the export.
func moveAndDelete(t *testing.T, a, b adapter, tool, id string, rules []model.PathRule) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "m.tgz")
	w, _ := bundle.NewWriter(p)
	meta, extra, err := a.Export(id, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Close(bundle.Manifest{Tool: tool, SessionID: id, ProjectPath: meta.ProjectPath, Meta: meta, Extra: extra})
	bb, _ := bundle.ReadFile(p)
	res, err := b.Import(bb, model.ImportRequest{Tool: tool, PathRules: rules})
	if err != nil || !res.Verified {
		t.Fatalf("move import: %v %+v", err, res)
	}
	if _, err := a.Delete(model.DeleteRequest{Tool: tool, SessionID: id, ExpectFingerprint: "stale"}); err == nil {
		t.Fatal("delete with a stale fingerprint must be refused")
	}
	plan, err := a.Delete(model.DeleteRequest{Tool: tool, SessionID: id, ExpectFingerprint: meta.Fingerprint, DryRun: true})
	if err != nil || len(plan.Removed) == 0 || plan.Verified {
		t.Fatalf("dry-run delete: %v %+v", err, plan)
	}
	if l, _ := a.List(); !hasSession(l, id) {
		t.Fatal("dry-run delete removed the session")
	}
	del, err := a.Delete(model.DeleteRequest{Tool: tool, SessionID: id, ExpectFingerprint: meta.Fingerprint})
	if err != nil || !del.Verified {
		t.Fatalf("delete: %v %+v", err, del)
	}
	if l, _ := a.List(); hasSession(l, id) {
		t.Fatal("session still listed after delete")
	}
	if l, _ := b.List(); !hasSession(l, res.SessionID) {
		t.Fatal("moved session missing on target")
	}
	t.Logf("moved %s: removed %v, kept %v", id, del.Removed, del.Kept)
}

func hasSession(l []model.SessionMeta, id string) bool {
	for _, m := range l {
		if m.SessionID == id {
			return true
		}
	}
	return false
}

func exportOne(t *testing.T, a adapter, tool string, pick func(model.SessionMeta) bool) *bundle.Bundle {
	t.Helper()
	list, err := a.List()
	if err != nil {
		t.Fatal(err)
	}
	var s *model.SessionMeta
	for i := range list {
		if !list[i].Live && pick(list[i]) {
			s = &list[i]
			break
		}
	}
	if s == nil {
		t.Skip("no suitable session")
	}
	p := filepath.Join(t.TempDir(), "b.tgz")
	w, err := bundle.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	meta, extra, err := a.Export(s.SessionID, w)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if err := w.Close(bundle.Manifest{Tool: tool, SessionID: s.SessionID, ProjectPath: meta.ProjectPath, Home: home, Meta: meta, Extra: extra}); err != nil {
		t.Fatal(err)
	}
	b, err := bundle.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("exported %s %s (%d msgs, %d files) from %s", tool, s.SessionID, meta.MessageCount, len(b.Files), meta.ProjectPath)
	return b
}

func TestClaudeRoundTrip(t *testing.T) {
	if os.Getenv("CAC_REAL_DATA") == "" {
		t.Skip("set CAC_REAL_DATA=1")
	}
	home, _ := os.UserHomeDir()
	src := claudecode.New(home)
	b := exportOne(t, src, model.ToolClaudeCode, func(m model.SessionMeta) bool {
		return m.MessageCount > 20 && m.MessageCount < 800 && m.ProjectPath != home
	})

	other := t.TempDir()
	dstHome := filepath.Join(other, "Users", "alex")
	os.MkdirAll(dstHome, 0o755)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dst := claudecode.New(dstHome)
	rules := []model.PathRule{{From: home, To: dstHome}}
	req := model.ImportRequest{Tool: model.ToolClaudeCode, PathRules: rules, IncludeMemory: true, DryRun: true}
	plan, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan: target=%s collision=%s changes=%+v", plan.ProjectPath, plan.Collision, plan.Changes)

	req.DryRun = false
	res, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Verified {
		t.Fatalf("not verified: %+v", res)
	}
	// No source home path may remain in the structured cwd fields.
	written, _ := filepath.Glob(filepath.Join(dstHome, ".claude", "projects", "*", res.SessionID+".jsonl"))
	if len(written) != 1 {
		t.Fatalf("written file not found")
	}
	data, _ := os.ReadFile(written[0])
	if strings.Contains(string(data), `"cwd":"`+home+`/`) || strings.Contains(string(data), `"cwd":"`+home+`"`) {
		t.Fatalf("source cwd still present")
	}
	t.Logf("restored to %s, resume: %s", written[0], res.ResumeCommand)

	// Second import: identical -> skipped.
	res2, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Collision != "identical" || !res2.Skipped {
		t.Fatalf("expected identical skip, got %+v", res2)
	}
	// Different content with the same id -> new id.
	b.Files["claude/session.jsonl"] = append(b.Files["claude/session.jsonl"], []byte("\n")...)
	b.Files["claude/session.jsonl"] = []byte(strings.Replace(string(b.Files["claude/session.jsonl"]), `"type":"user"`, `"type":"user","x":1`, 1))
	res3, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res3.NewID || res3.SessionID == res.SessionID || !res3.Verified {
		t.Fatalf("expected new id, got %+v", res3)
	}
	t.Logf("collision handled: %s -> %s", res3.OriginalID, res3.SessionID)

	// Move the restored copy on to a third "machine" and delete it here.
	thirdHome := filepath.Join(t.TempDir(), "home", "alex")
	os.MkdirAll(thirdHome, 0o755)
	moveAndDelete(t, dst, claudecode.New(thirdHome), model.ToolClaudeCode, res.SessionID, []model.PathRule{{From: dstHome, To: thirdHome}})
}

func TestOpenCodeRoundTrip(t *testing.T) {
	if os.Getenv("CAC_REAL_DATA") == "" {
		t.Skip("set CAC_REAL_DATA=1")
	}
	home, _ := os.UserHomeDir()
	src := opencode.New(home)
	b := exportOne(t, src, model.ToolOpenCode, func(m model.SessionMeta) bool { return m.MessageCount > 50 })

	// Build an empty target db with the same schema.
	other := t.TempDir()
	dstHome := filepath.Join(other, "Users", "alex")
	t.Setenv("XDG_DATA_HOME", filepath.Join(dstHome, ".local", "share"))
	dst := opencode.New(dstHome)
	os.MkdirAll(filepath.Dir(dst.DBPath), 0o755)
	schema, err := exec.Command("sqlite3", src.DBPath, ".schema").Output()
	if err != nil {
		t.Skip("sqlite3 CLI needed for schema copy")
	}
	db, _ := sql.Open("sqlite", dst.DBPath)
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	req := model.ImportRequest{Tool: model.ToolOpenCode, PathRules: []model.PathRule{{From: home, To: dstHome}}}
	res, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Verified {
		t.Fatalf("not verified: %+v", res)
	}
	t.Logf("restored %s msgs=%d changes=%+v", res.SessionID, res.MessagesLoaded, res.Changes)
	res2, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Collision != "identical" {
		t.Fatalf("expected identical, got %+v", res2)
	}
	// Same session into another folder on the same machine is a different
	// copy, never "identical" (a move would otherwise delete the only copy).
	other2 := filepath.Join(dstHome, "elsewhere")
	os.MkdirAll(other2, 0o755)
	resB, err := dst.Import(b, model.ImportRequest{Tool: model.ToolOpenCode, PathRules: req.PathRules, TargetProject: other2})
	if err != nil || resB.Skipped || !resB.NewID || !resB.Verified {
		t.Fatalf("same session, other folder: want a new id, got %v %+v", err, resB)
	}
	// Force a different collision: remove one message on target then import.
	db, _ = sql.Open("sqlite", dst.DBPath)
	db.Exec(`DELETE FROM session_message WHERE id = (SELECT id FROM session_message WHERE session_id = ? ORDER BY seq DESC LIMIT 1)`, res.SessionID)
	db.Close()
	res3, err := dst.Import(b, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res3.NewID || res3.SessionID == res.SessionID || !res3.Verified {
		t.Fatalf("expected re-id, got %+v", res3)
	}
	t.Logf("collision handled: %s -> %s, changes=%+v", res3.OriginalID, res3.SessionID, res3.Changes)

	// Move the re-id'd copy to a third "machine" and delete it here.
	thirdHome := filepath.Join(t.TempDir(), "home", "alex")
	t.Setenv("XDG_DATA_HOME", filepath.Join(thirdHome, ".local", "share"))
	third := opencode.New(thirdHome)
	os.MkdirAll(filepath.Dir(third.DBPath), 0o755)
	db, _ = sql.Open("sqlite", third.DBPath)
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	moveAndDelete(t, dst, third, model.ToolOpenCode, res3.SessionID, []model.PathRule{{From: dstHome, To: thirdHome}})
	db, _ = sql.Open("sqlite", dst.DBPath)
	defer db.Close()
	var orphans int
	db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ?`, res3.SessionID).Scan(&orphans)
	if orphans != 0 {
		t.Fatalf("%d message rows left behind", orphans)
	}
}
