package gemini_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/gemini"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

const sid = "f47ac10b-58cc-4372-a567-0e02b2c3d479"

// A session in the current JSONL format, with a patch, a rewind and a $set.
func sample(cwd string) string {
	return strings.Join([]string{
		`{"sessionId":"` + sid + `","projectHash":"app","startTime":"2026-11-20T10:00:00.000Z","lastUpdated":"2026-11-20T10:05:00.000Z","kind":"main","directories":["` + cwd + `"]}`,
		`{"id":"m1","timestamp":"2026-11-20T10:00:01.000Z","type":"user","content":"Explain ` + cwd + `/auth.ts"}`,
		`{"id":"m2","timestamp":"2026-11-20T10:00:05.000Z","type":"gemini","content":[{"text":"draft"}],"thoughts":[{"subject":"Plan","description":"read the file","timestamp":"2026-11-20T10:00:03.000Z"}],"model":"gemini-3-pro"}`,
		`{"id":"m3","timestamp":"2026-11-20T10:01:00.000Z","type":"gemini","content":"","toolCalls":[` +
			`{"id":"tc1","name":"read_file","args":{"file_path":"` + cwd + `/auth.ts"},"result":[{"functionResponse":{"id":"tc1","name":"read_file","response":{"output":"export const auth"}}},{"functionResponse":{"id":"tc2","name":"ls","response":{"error":"denied"}}}],"status":"success","timestamp":"2026-11-20T10:01:02.000Z"},` +
			`{"id":"tc2","name":"ls","args":{"path":"."},"result":[{"functionResponse":{"id":"tc1","name":"read_file","response":{"output":"export const auth"}}},{"functionResponse":{"id":"tc2","name":"ls","response":{"error":"denied"}}}],"status":"error"}]}`,
		`{"id":"m4","timestamp":"2026-11-20T10:02:00.000Z","type":"user","content":"REWOUND"}`,
		`{"id":"m5","timestamp":"2026-11-20T10:02:01.000Z","type":"gemini","content":[{"text":"REWOUND answer"}]}`,
		`{"$rewindTo":"m4"}`,
		`{"$patch":{"id":"m2","content":[{"text":"The auth flow checks a token."}]}}`,
		`{"id":"m6","timestamp":"2026-11-20T10:03:00.000Z","type":"info","content":"Request cancelled."}`,
		`{"$set":{"summary":"Auth flow walkthrough"}}`,
	}, "\n") + "\n"
}

func setup(t *testing.T, home, cwd string) *Adapter {
	t.Helper()
	t.Setenv("GEMINI_CLI_HOME", "")
	a := New(home)
	dir := filepath.Join(filepath.Join(a.Root, "tmp"), "app")
	os.MkdirAll(filepath.Join(dir, "chats"), 0o700)
	os.WriteFile(filepath.Join(dir, ".project_root"), []byte(cwd), 0o600)
	os.WriteFile(filepath.Join(dir, "chats", "session-2026-11-20T10-00-f47ac10b.jsonl"), []byte(sample(cwd)), 0o600)
	os.MkdirAll(filepath.Join(dir, "logs"), 0o700)
	os.WriteFile(filepath.Join(dir, "logs", "session-"+sid+".jsonl"), []byte(`{"prompt":"x"}`+"\n"), 0o600)
	os.MkdirAll(filepath.Join(dir, "tool-outputs", "session-"+sid), 0o700)
	os.WriteFile(filepath.Join(dir, "tool-outputs", "session-"+sid, "out.txt"), []byte("big output in "+cwd), 0o600)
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
	w.Close(bundle.Manifest{Tool: model.ToolGemini, SessionID: id, ProjectPath: meta.ProjectPath, Meta: meta, Extra: extra})
	b, err := bundle.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"/home/a/My App!": "my-app", "/x/__": "project", "/x/--a--b": "a-b"} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLegacyJSON(t *testing.T) {
	r, err := Load([]byte(`{"sessionId":"s","projectHash":"h","startTime":"2026-01-01T00:00:00Z","messages":[{"id":"1","type":"user","content":"hi","timestamp":"2026-01-01T00:00:01Z"},{"id":"2","type":"gemini","content":"yo"}]}`))
	if err != nil || len(r.Messages) != 2 || r.SessionID != "s" {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestGeminiRoundTrip(t *testing.T) {
	root := t.TempDir()
	srcHome := filepath.Join(root, "home", "alex")
	cwd := filepath.Join(srcHome, "code", "app")
	src := setup(t, srcHome, cwd)

	list, err := src.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}
	if m := list[0]; m.SessionID != sid || m.ProjectPath != cwd || m.MessageCount != 3 || m.Title != "Auth flow walkthrough" {
		t.Fatalf("meta: %+v", m)
	}

	b := export(t, src, sid)
	if len(b.Names("gemini/")) != 3 {
		t.Fatalf("bundle files: %v", b.Names(""))
	}
	es, err := transcript.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range es {
		got = append(got, e.Kind+":"+e.Text)
		if strings.Contains(e.Text, "REWOUND") || e.Text == "draft" {
			t.Fatalf("stale message rendered: %q", e.Text)
		}
		if e.Kind == "tool_result" && e.Tool == "ls" && (!e.Error || e.Text != "denied") {
			t.Fatalf("ls result: %+v", e)
		}
		if e.Kind == "tool_result" && e.Tool == "read_file" && e.Text != "export const auth" {
			t.Fatalf("read_file result: %+v", e)
		}
	}
	joined := strings.Join(got, "|")
	for _, want := range []string{"thinking:Plan\nread the file", "text:The auth flow checks a token.", "notice:Request cancelled."} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}

	// Restore on another machine: a new project folder with its marker.
	dstHome := filepath.Join(root, "Users", "alex")
	dst := New(dstHome)
	rules := []model.PathRule{{From: srcHome, To: dstHome}}
	newCwd := filepath.Join(dstHome, "code", "app")
	os.MkdirAll(filepath.Join(filepath.Join(dst.Root, "tmp"), "app"), 0o700) // slug taken by something else
	res, err := dst.Import(b, model.ImportRequest{Tool: model.ToolGemini, PathRules: rules})
	if err != nil || !res.Verified || res.ProjectPath != newCwd {
		t.Fatalf("import: %v %+v", err, res)
	}
	marker, _ := os.ReadFile(filepath.Join(filepath.Join(dst.Root, "tmp"), "app-1", ".project_root"))
	if string(marker) != newCwd {
		t.Fatalf("marker = %q", marker)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Join(dst.Root, "tmp"), "app-1", "chats", "session-2026-11-20T10-00-f47ac10b.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), srcHome) || !strings.Contains(string(data), `"projectHash":"app-1"`) {
		t.Fatalf("not rewritten:\n%s", data)
	}
	if out, _ := os.ReadFile(filepath.Join(filepath.Join(dst.Root, "tmp"), "app-1", "tool-outputs", "session-"+sid, "out.txt")); string(out) != "big output in "+newCwd {
		t.Fatalf("tool output: %q", out)
	}
	if res.ResumeCommand != "cd "+newCwd+" && gemini --resume "+sid {
		t.Fatal(res.ResumeCommand)
	}

	if r, _ := dst.Import(b, model.ImportRequest{Tool: model.ToolGemini, PathRules: rules}); r.Collision != "identical" || !r.Skipped {
		t.Fatalf("want identical: %+v", r)
	}
	// Same session into another folder here: a separate copy with a new id.
	other := filepath.Join(dstHome, "elsewhere")
	r3, err := dst.Import(b, model.ImportRequest{Tool: model.ToolGemini, PathRules: rules, TargetProject: other})
	if err != nil || !r3.NewID || !r3.Verified || r3.ProjectPath != other {
		t.Fatalf("want new id: %v %+v", err, r3)
	}

	// Move the first copy on and delete it here.
	third := New(filepath.Join(root, "third"))
	mv := export(t, dst, sid)
	if r, err := third.Import(mv, model.ImportRequest{Tool: model.ToolGemini, PathRules: []model.PathRule{{From: dstHome, To: filepath.Join(root, "third")}}}); err != nil || !r.Verified {
		t.Fatalf("move import: %v %+v", err, r)
	}
	if _, err := dst.Delete(model.DeleteRequest{Tool: model.ToolGemini, SessionID: sid, ExpectFingerprint: "stale"}); err == nil {
		t.Fatal("stale fingerprint accepted")
	}
	del, err := dst.Delete(model.DeleteRequest{Tool: model.ToolGemini, SessionID: sid, ExpectFingerprint: mv.Manifest.Meta.Fingerprint})
	if err != nil || !del.Verified || len(del.Removed) != 3 {
		t.Fatalf("delete: %v %+v", err, del)
	}
	if l, _ := dst.List(); len(l) != 1 || l[0].SessionID != r3.SessionID {
		t.Fatalf("after delete: %+v", l)
	}
}
