package export

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

var convo = []transcript.Entry{
	{Role: "user", Kind: transcript.KindText, Text: "Fix the <script>alert(1)</script> bug in `main.go` please", At: 1764000000000},
	{Role: "assistant", Kind: transcript.KindThinking, Text: "secret reasoning"},
	{Role: "assistant", Kind: transcript.KindText, Text: "## Plan\n\n- **read** the file\n- run [docs](https://go.dev/doc) and [bad](javascript:alert(1))\n\n```go\nfmt.Println(\"</code></pre><img src=x onerror=alert(1)>\")\n```\nDone."},
	{Role: "assistant", Kind: transcript.KindToolUse, Tool: "Bash", ToolID: "t1", Summary: "go test ./...", Input: `{"command":"go test ./..."}`},
	{Role: "tool", Kind: transcript.KindToolResult, ToolID: "t1", Text: "FAIL\n```\nnested fence\n```", Error: true},
}

var meta = Meta{Title: "Fix <b>proxy</b>", Project: "/home/u/web", Device: "laptop", Tool: "claude-code", SessionID: "abc-123"}

func TestHTMLIsSafe(t *testing.T) {
	var b bytes.Buffer
	if err := HTML(&b, meta, convo, Options{Tools: "full", Thinking: true}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, bad := range []string{"<script>", "<img", "<b>proxy", `href="javascript`} {
		if strings.Contains(out, bad) {
			t.Errorf("unescaped %q in HTML", bad)
		}
	}
	for _, want := range []string{"default-src 'none'", "&lt;script&gt;", "<code>main.go</code>", "<strong>read</strong>",
		`<a href="https://go.dev/doc" rel="noopener noreferrer nofollow">docs</a>`, `<pre><code class="lang-go">`, "<h4>Plan</h4>",
		"secret reasoning", "go test ./...", "nested fence", "failed", "Claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestMarkdownModes(t *testing.T) {
	var full, brief, none bytes.Buffer
	Markdown(&full, meta, convo, Options{Tools: "full", Thinking: true})
	Markdown(&brief, meta, convo, Options{})
	Markdown(&none, meta, convo, Options{Tools: "none"})
	f := full.String()
	// The output fence must be longer than the ``` inside the tool output.
	if !strings.Contains(f, "````text\nFAIL\n```\nnested fence\n```\n````") {
		t.Fatalf("fence not escalated:\n%s", f)
	}
	if !strings.Contains(f, "secret reasoning") || !strings.Contains(f, "## You · ") || !strings.Contains(f, "## Claude") {
		t.Fatalf("full:\n%s", f)
	}
	if strings.Contains(brief.String(), "secret reasoning") || strings.Contains(brief.String(), "nested fence") || !strings.Contains(brief.String(), "> Tool: **Bash** · `go test ./...` · *failed*") {
		t.Fatalf("brief:\n%s", brief.String())
	}
	if strings.Contains(none.String(), "Bash") || !strings.Contains(none.String(), "Done.") {
		t.Fatalf("none:\n%s", none.String())
	}
	if !strings.HasPrefix(f, "# Fix &lt;b&gt;proxy&lt;/b&gt;\n") {
		t.Fatalf("title: %q", f[:40])
	}
}

func TestRenderEdgeCases(t *testing.T) {
	cases := map[string]string{
		"```\ncode, never closed":  "<pre><code>code, never closed</code></pre>",
		"1. one\n2. two":           "<ol>\n<li>one</li>\n<li>two</li>\n</ol>",
		"a\nb":                     "<p>a<br>b</p>",
		"**not closed":             "<p>**not closed</p>",
		"[x](https://a.b/c?d=\"e)": `<a href="https://a.b/c?d=&#34;e"`, // the quote can't end the attribute
	}
	for in, want := range cases {
		if got := strings.TrimSpace(string(Render(in))); !strings.Contains(got, want) {
			t.Errorf("Render(%q) = %q, want %q", in, got, want)
		}
	}
}
