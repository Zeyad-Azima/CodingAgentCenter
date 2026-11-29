package codex_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	. "github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/codex"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

const sid = "5973b6c0-94b8-487b-a530-2aeb6098ae0e"
const rel = "2026/11/20/rollout-2026-11-20T10-00-00-" + sid + ".jsonl"

func sample(cwd string) string {
	return strings.Join([]string{
		`{"timestamp":"2026-11-20T10:00:00.000Z","type":"session_meta","payload":{"session_id":"` + sid + `","id":"` + sid + `","timestamp":"2026-11-20T10:00:00.000Z","cwd":"` + cwd + `","originator":"codex_cli_rs","cli_version":"0.98.0","source":"cli","git":{"branch":"main"}}}`,
		`{"timestamp":"2026-11-20T10:00:00.100Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n  <cwd>` + cwd + `</cwd>\n</environment_context>"}]}}`,
		`{"timestamp":"2026-11-20T10:00:00.200Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for ` + cwd + `\n\nbe nice"}]}}`,
		`{"timestamp":"2026-11-20T10:00:00.300Z","type":"turn_context","payload":{"cwd":"` + cwd + `","model":"gpt-5.5-codex","approval_policy":"on-request"}}`,
		`{"timestamp":"2026-11-20T10:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the failing test"}]}}`,
		`{"timestamp":"2026-11-20T10:00:01.100Z","type":"event_msg","payload":{"type":"user_message","message":"Fix the failing test"}}`,
		`{"timestamp":"2026-11-20T10:00:02.000Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Run the tests first"}],"encrypted_content":"xyz"}}`,
		`{"timestamp":"2026-11-20T10:00:03.000Z","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"go test ./...\"],\"workdir\":\"` + cwd + `\"}","call_id":"call_1"}}`,
		`{"timestamp":"2026-11-20T10:00:04.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"{\"output\":\"FAIL x_test.go\",\"metadata\":{\"exit_code\":1}}"}}`,
		`{"timestamp":"2026-11-20T10:00:05.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"call_2","input":"*** Begin Patch\n*** Update File: ` + cwd + `/x.go\n@@\n-a\n+b\n*** End Patch"}}`,
		`{"timestamp":"2026-11-20T10:00:06.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_2","output":"Success."}}`,
		`{"timestamp":"2026-11-20T10:00:07.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<user_instructions>x</user_instructions>\n## My request for Codex:\nAlso update the docs"}]}}`,
		`{"timestamp":"2026-11-20T10:00:08.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done: tests pass."}]}}`,
	}, "\n") + "\n"
}

func setup(t *testing.T, home, cwd string) *Adapter {
	t.Helper()
	t.Setenv("CODEX_HOME", "")
	a := New(home)
	p := filepath.Join(a.Root, "sessions", filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(sample(cwd)), 0o600)
	os.WriteFile(filepath.Join(a.Root, "session_index.jsonl"), []byte(`{"id":"`+sid+`","thread_name":"old name","updated_at":"2026-11-20T10:00:00Z"}`+"\n"+`{"id":"`+sid+`","thread_name":"Fix tests","updated_at":"2026-11-20T10:01:00Z"}`+"\n"), 0o600)
	return a
}

func export(t *testing.T, a *Adapter, id string) *bundle.Bundle {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.tgz")
	w, _ := bundle.NewWriter(p)
	meta, extra, err := a.Export(id, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Close(bundle.Manifest{Tool: model.ToolCodex, SessionID: id, ProjectPath: meta.ProjectPath, Meta: meta, Extra: extra})
	b, err := bundle.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCodexRoundTrip(t *testing.T) {
	root := t.TempDir()
	srcHome := filepath.Join(root, "home", "alex")
	cwd := filepath.Join(srcHome, "code", "app")
	src := setup(t, srcHome, cwd)

	list, err := src.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}
	if m := list[0]; m.SessionID != sid || m.ProjectPath != cwd || m.MessageCount != 3 || m.Title != "Fix tests" || m.Live {
		t.Fatalf("meta: %+v", m)
	}

	// A held writer lock means the session is open.
	lockDir := filepath.Join(src.Root, "thread-writer-locks")
	os.MkdirAll(lockDir, 0o700)
	lf, _ := os.Create(filepath.Join(lockDir, sid+".lock"))
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if l, _ := src.List(); !l[0].Live || !src.Detect().Running {
		t.Fatal("held lock not seen as live")
	}
	syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	lf.Close()
	if l, _ := src.List(); l[0].Live {
		t.Fatal("released lock still live")
	}

	b := export(t, src, sid)
	es, err := transcript.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range es {
		got = append(got, e.Kind+":"+e.Tool+":"+e.Text+e.Input)
		if strings.Contains(e.Text, "environment_context") || strings.Contains(e.Text, "AGENTS.md") || strings.Contains(e.Text, "user_instructions") {
			t.Fatalf("injected context shown: %q", e.Text)
		}
		if e.Kind == "tool_result" && e.Tool == "shell" && !e.Error {
			t.Fatal("exit code 1 not marked as error")
		}
	}
	joined := strings.Join(got, "|")
	for _, want := range []string{"notice::Model: gpt-5.5-codex", "text::Fix the failing test", "thinking::Run the tests first", "tool_use:shell:go test ./...", "tool_result:shell:FAIL x_test.go", "tool_use:apply_patch:*** Begin Patch", "text::Also update the docs", "text::Done: tests pass."} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	if strings.Count(joined, "Fix the failing test") != 1 {
		t.Fatal("event_msg duplicated the prompt")
	}

	dstHome := filepath.Join(root, "Users", "alex")
	dst := New(dstHome)
	rules := []model.PathRule{{From: srcHome, To: dstHome}}
	newCwd := filepath.Join(dstHome, "code", "app")
	res, err := dst.Import(b, model.ImportRequest{Tool: model.ToolCodex, PathRules: rules})
	if err != nil || !res.Verified || res.ProjectPath != newCwd {
		t.Fatalf("import: %v %+v", err, res)
	}
	data, err := os.ReadFile(filepath.Join(dst.Root, "sessions", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), srcHome) || !strings.Contains(string(data), `"cwd":"`+newCwd+`"`) {
		t.Fatalf("not rewritten:\n%s", data)
	}
	if l, _ := dst.List(); len(l) != 1 || l[0].Title != "Fix tests" {
		t.Fatalf("thread name not restored: %+v", l)
	}
	if res.ResumeCommand != "cd "+newCwd+" && codex resume "+sid {
		t.Fatal(res.ResumeCommand)
	}

	if r, _ := dst.Import(b, model.ImportRequest{Tool: model.ToolCodex, PathRules: rules}); r.Collision != "identical" || !r.Skipped {
		t.Fatalf("want identical: %+v", r)
	}
	r3, err := dst.Import(b, model.ImportRequest{Tool: model.ToolCodex, PathRules: rules, TargetProject: filepath.Join(dstHome, "other")})
	if err != nil || !r3.NewID || !r3.Verified {
		t.Fatalf("want new id: %v %+v", err, r3)
	}
	if _, err := os.Stat(filepath.Join(dst.Root, "sessions", filepath.FromSlash(strings.ReplaceAll(rel, sid, r3.SessionID)))); err != nil {
		t.Fatal("re-id'd rollout not named after its new id")
	}

	third := New(filepath.Join(root, "third"))
	mv := export(t, dst, sid)
	if r, err := third.Import(mv, model.ImportRequest{Tool: model.ToolCodex, PathRules: []model.PathRule{{From: dstHome, To: filepath.Join(root, "third")}}}); err != nil || !r.Verified {
		t.Fatalf("move import: %v %+v", err, r)
	}
	if _, err := dst.Delete(model.DeleteRequest{Tool: model.ToolCodex, SessionID: sid, ExpectFingerprint: "stale"}); err == nil {
		t.Fatal("stale fingerprint accepted")
	}
	del, err := dst.Delete(model.DeleteRequest{Tool: model.ToolCodex, SessionID: sid, ExpectFingerprint: mv.Manifest.Meta.Fingerprint})
	if err != nil || !del.Verified {
		t.Fatalf("delete: %v %+v", err, del)
	}
	if l, _ := dst.List(); len(l) != 1 || l[0].SessionID != r3.SessionID {
		t.Fatalf("after delete: %+v", l)
	}
}
