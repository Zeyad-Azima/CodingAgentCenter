package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/claudecode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/opencode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func TestClaudeSynthetic(t *testing.T) {
	jsonl := `{"type":"user","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"fix the nginx 502"}}
{"type":"user","isMeta":true,"message":{"content":"meta noise"}}
{"type":"assistant","timestamp":"2026-11-01T10:00:01Z","message":{"content":[{"type":"thinking","thinking":"look at logs"},{"type":"text","text":"Checking logs."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"tail /var/log/nginx/error.log","description":"x"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"upstream timed out"}],"is_error":false}]}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}
{"type":"user","message":{"content":"<command-name>/model</command-name>\n<command-args>opus</command-args>"}}
{"type":"user","message":{"content":"<task-notification>\n<task-id>x</task-id>\n<summary>Background command \"build\" completed</summary>\n</task-notification>"}}
`
	es, err := parseClaude([]byte(jsonl))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user/text/fix the nginx 502", "assistant/thinking/look at logs", "assistant/text/Checking logs.", "assistant/tool_use/", "tool/tool_result/upstream timed out", "user/text//model opus", "system/notice/Background command \"build\" completed"}
	if len(es) != len(want) {
		t.Fatalf("got %d entries: %+v", len(es), es)
	}
	for i, e := range es {
		if got := e.Role + "/" + e.Kind + "/" + e.Text; got != want[i] {
			t.Errorf("%d: got %q want %q", i, got, want[i])
		}
	}
	if es[3].Input != "tail /var/log/nginx/error.log" || es[3].Summary != "x" || es[4].Tool != "Bash" || es[0].At == 0 {
		t.Errorf("tool fields: %+v %+v", es[3], es[4])
	}
}

func TestShorten(t *testing.T) {
	e := Shorten(Entry{Text: strings.Repeat("é", 10)}, 5)
	if e.FullText != 20 || len(e.Text) != 4 {
		t.Fatalf("%+v", e)
	}
}

// Parses real sessions on this machine (read-only).
func TestRealData(t *testing.T) {
	if os.Getenv("CAC_REAL_DATA") == "" {
		t.Skip("set CAC_REAL_DATA=1")
	}
	home, _ := os.UserHomeDir()
	type ad interface {
		List() ([]model.SessionMeta, error)
		Export(string, *bundle.Writer) (model.SessionMeta, map[string]string, error)
	}
	for _, c := range []struct {
		tool string
		a    ad
	}{{model.ToolClaudeCode, claudecode.New(home)}, {model.ToolOpenCode, opencode.New(home)}} {
		list, _ := c.a.List()
		n := 0
		for _, s := range list {
			if n >= 6 {
				break
			}
			n++
			p := filepath.Join(t.TempDir(), "b.tgz")
			w, _ := bundle.NewWriter(p)
			meta, extra, err := c.a.Export(s.SessionID, w)
			if err != nil {
				t.Fatal(err)
			}
			w.Close(bundle.Manifest{Tool: c.tool, SessionID: s.SessionID, Meta: meta, Extra: extra})
			b, _ := bundle.ReadFile(p)
			es, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[string]int{}
			users := 0
			for _, e := range es {
				kinds[e.Kind]++
				if e.Role == "user" && e.Kind == KindText {
					users++
				}
			}
			t.Logf("%s %s msgs=%d entries=%d users=%d kinds=%v", c.tool, s.SessionID[:12], s.MessageCount, len(es), users, kinds)
			if s.MessageCount > 0 && len(es) == 0 {
				t.Errorf("no entries for %s", s.SessionID)
			}
		}
	}
}
