package pi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

const sid = "019376a2-b4c1-7def-8abc-123456789012"

// A session in pi's v3 format with an abandoned branch (b1) and the active
// branch ending at the last line.
func sample(cwd string) string {
	return strings.Join([]string{
		`{"type":"session","version":3,"id":"` + sid + `","timestamp":"2026-11-20T10:00:00.000Z","cwd":"` + cwd + `"}`,
		`{"type":"model_change","id":"m0","parentId":null,"timestamp":"2026-11-20T10:00:00.100Z","provider":"anthropic","modelId":"claude-sonnet-5-5"}`,
		`{"type":"message","id":"u1","parentId":"m0","timestamp":"2026-11-20T10:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"Fix the build in ` + cwd + `/main.go"}],"timestamp":1}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-11-20T10:00:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"look at main.go"},{"type":"toolCall","id":"t1","name":"read","arguments":{"path":"` + cwd + `/main.go"}}],"timestamp":2}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-11-20T10:00:03.000Z","message":{"role":"toolResult","toolCallId":"t1","toolName":"read","content":[{"type":"text","text":"package main"}],"isError":false,"timestamp":3}}`,
		`{"type":"message","id":"b1","parentId":"r1","timestamp":"2026-11-20T10:00:04.000Z","message":{"role":"assistant","content":[{"type":"text","text":"ABANDONED"}],"timestamp":4}}`,
		`{"type":"message","id":"a2","parentId":"r1","timestamp":"2026-11-20T10:00:05.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Fixed."}],"timestamp":5}}`,
		`{"type":"message","id":"x1","parentId":"a2","timestamp":"2026-11-20T10:00:06.000Z","message":{"role":"bashExecution","command":"go build","output":"ok","exitCode":0,"cancelled":false,"truncated":false,"timestamp":6}}`,
		`{"type":"session_info","id":"s1","parentId":"x1","timestamp":"2026-11-20T10:00:07.000Z","name":"Build fix"}`,
	}, "\n") + "\n"
}

func setup(t *testing.T, home, cwd string) *Adapter {
	t.Helper()
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	a := New(home)
	dir := filepath.Join(a.Sessions, ProjectDir(cwd))
	os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "2026-11-20T10-00-00-000Z_"+sid+".jsonl"), []byte(sample(cwd)), 0o600); err != nil {
		t.Fatal(err)
	}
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
	w.Close(bundle.Manifest{Tool: model.ToolPi, SessionID: id, ProjectPath: meta.ProjectPath, Meta: meta, Extra: extra})
	b, err := bundle.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestProjectDir(t *testing.T) {
	if got := ProjectDir("/home/alex/my proj"); got != "--home-alex-my proj--" {
		t.Fatal(got)
	}
}

func TestPiRoundTrip(t *testing.T) {
	root := t.TempDir()
	srcHome := filepath.Join(root, "home", "alex")
	cwd := filepath.Join(srcHome, "code", "app")
	src := setup(t, srcHome, cwd)

	list, err := src.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %+v", err, list)
	}
	m := list[0]
	if m.SessionID != sid || m.ProjectPath != cwd || m.MessageCount != 4 || m.Title != "Build fix" {
		t.Fatalf("meta: %+v", m)
	}

	b := export(t, src, sid)
	es, err := transcript.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, e := range es {
		texts = append(texts, e.Kind+":"+e.Text+e.Tool)
		if strings.Contains(e.Text, "ABANDONED") {
			t.Fatal("abandoned branch rendered")
		}
	}
	joined := strings.Join(texts, "|")
	for _, want := range []string{"notice:Model switched to claude-sonnet-5-5", "thinking:look at main.go", "tool_use:read", "tool_result:package mainread", "text:Fixed.", "tool_use:bash", "tool_result:okbash"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("transcript missing %q: %s", want, joined)
		}
	}

	// Restore on a machine with another home.
	dstHome := filepath.Join(root, "Users", "alex")
	dst := New(dstHome)
	rules := []model.PathRule{{From: srcHome, To: dstHome}}
	plan, err := dst.Import(b, model.ImportRequest{Tool: model.ToolPi, PathRules: rules, DryRun: true})
	if err != nil || plan.FilesWritten != 1 {
		t.Fatalf("plan: %v %+v", err, plan)
	}
	res, err := dst.Import(b, model.ImportRequest{Tool: model.ToolPi, PathRules: rules})
	if err != nil || !res.Verified || res.SessionID != sid {
		t.Fatalf("import: %v %+v", err, res)
	}
	newCwd := filepath.Join(dstHome, "code", "app")
	written := filepath.Join(dst.Sessions, ProjectDir(newCwd), "2026-11-20T10-00-00-000Z_"+sid+".jsonl")
	data, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), srcHome) || !strings.Contains(string(data), `"cwd":"`+newCwd+`"`) {
		t.Fatalf("paths not rewritten:\n%s", data)
	}
	if res.ResumeCommand != "cd "+newCwd+" && pi --session "+sid {
		t.Fatal(res.ResumeCommand)
	}

	// Same again: identical. Changed content: new id.
	if r, _ := dst.Import(b, model.ImportRequest{Tool: model.ToolPi, PathRules: rules}); r.Collision != "identical" || !r.Skipped {
		t.Fatalf("want identical: %+v", r)
	}
	b.Files[Entry] = append(b.Files[Entry], []byte(`{"type":"label","id":"l1","parentId":"s1","timestamp":"2026-11-20T10:00:08.000Z","targetId":"a2","label":"x"}`+"\n")...)
	r3, err := dst.Import(b, model.ImportRequest{Tool: model.ToolPi, PathRules: rules})
	if err != nil || !r3.NewID || r3.SessionID == sid || !r3.Verified {
		t.Fatalf("want new id: %v %+v", err, r3)
	}

	// Move the first copy to a third machine and delete it here.
	thirdHome := filepath.Join(root, "third")
	third := New(thirdHome)
	mv := export(t, dst, sid)
	if r, err := third.Import(mv, model.ImportRequest{Tool: model.ToolPi, PathRules: []model.PathRule{{From: dstHome, To: thirdHome}}}); err != nil || !r.Verified {
		t.Fatalf("move import: %v %+v", err, r)
	}
	if _, err := dst.Delete(model.DeleteRequest{Tool: model.ToolPi, SessionID: sid, ExpectFingerprint: "stale"}); err == nil {
		t.Fatal("stale fingerprint accepted")
	}
	del, err := dst.Delete(model.DeleteRequest{Tool: model.ToolPi, SessionID: sid, ExpectFingerprint: mv.Manifest.Meta.Fingerprint})
	if err != nil || !del.Verified {
		t.Fatalf("delete: %v %+v", err, del)
	}
	if l, _ := dst.List(); len(l) != 1 || l[0].SessionID != r3.SessionID {
		t.Fatalf("after delete: %+v", l)
	}
	if _, err := dst.Delete(model.DeleteRequest{Tool: model.ToolPi, SessionID: "../x", ExpectFingerprint: "x"}); err == nil {
		t.Fatal("unsafe id accepted")
	}
}
