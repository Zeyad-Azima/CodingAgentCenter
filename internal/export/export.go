// Package export writes a conversation as Markdown or as one self-contained
// HTML page. HTML output escapes every piece of conversation text, links only
// http(s) URLs, and carries a Content-Security-Policy that forbids scripts, so
// a hostile transcript can't run code in the reader's browser.
package export

import (
	"fmt"
	"html"
	"html/template"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

// Meta describes the exported session.
type Meta struct {
	Title      string
	Project    string
	Device     string
	Tool       string // claude-code | opencode
	SessionID  string
	SnapshotAt int64 // unix ms of the backup exported
	Messages   int
}

// Options choose what goes in.
type Options struct {
	Thinking bool   // include the model's thinking
	Tools    string // full | brief | none
}

// Normalize fills defaults.
func (o *Options) Normalize() {
	if o.Tools != "full" && o.Tools != "none" {
		o.Tools = "brief"
	}
}

const maxBlock = 64 << 10 // longest tool input or output kept in "full" mode

func toolName(t string) string {
	if n, ok := map[string]string{"claude-code": "Claude Code", "opencode": "OpenCode", "codex": "Codex CLI", "gemini": "Gemini CLI", "pi": "Pi"}[t]; ok {
		return n
	}
	return t
}

func assistantName(t string) string {
	if n, ok := map[string]string{"claude-code": "Claude", "codex": "Codex", "gemini": "Gemini", "pi": "Pi"}[t]; ok {
		return n
	}
	return "Assistant"
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n… (%d KB more not included)", (len(s)-cut)/1024+1)
}

// block is one rendered unit: a turn's text, thinking, a tool call (with its
// result), or a notice.
type block struct {
	Role    string // user | assistant | system
	Kind    string // text | thinking | tool | notice
	Text    string
	Tool    string
	Summary string
	Input   string
	Output  string
	Error   bool
	At      int64
}

// blocks pairs tool calls with their results and applies the options.
func blocks(es []transcript.Entry, o Options) []block {
	results := map[string]transcript.Entry{}
	for _, e := range es {
		if e.Kind == transcript.KindToolResult && e.ToolID != "" {
			results[e.ToolID] = e
		}
	}
	var out []block
	for _, e := range es {
		switch e.Kind {
		case transcript.KindText:
			if strings.TrimSpace(e.Text) == "" {
				continue
			}
			role := e.Role
			if role != "user" {
				role = "assistant"
			}
			out = append(out, block{Role: role, Kind: "text", Text: e.Text, At: e.At})
		case transcript.KindThinking:
			if o.Thinking && strings.TrimSpace(e.Text) != "" {
				out = append(out, block{Role: "assistant", Kind: "thinking", Text: e.Text, At: e.At})
			}
		case transcript.KindToolUse:
			if o.Tools == "none" {
				continue
			}
			b := block{Role: "assistant", Kind: "tool", Tool: e.Tool, Summary: e.Summary, At: e.At}
			r, ok := results[e.ToolID]
			b.Error = ok && r.Error
			if o.Tools == "full" {
				b.Input = clip(e.Input, maxBlock)
				if ok {
					b.Output = clip(r.Text, maxBlock)
				}
			}
			out = append(out, b)
		case transcript.KindToolResult:
			if e.ToolID == "" && o.Tools == "full" && strings.TrimSpace(e.Text) != "" { // an orphan result
				out = append(out, block{Role: "assistant", Kind: "tool", Tool: e.Tool, Output: clip(e.Text, maxBlock), Error: e.Error, At: e.At})
			}
		case transcript.KindNotice:
			if o.Tools == "full" && strings.TrimSpace(e.Text) != "" {
				out = append(out, block{Role: "system", Kind: "notice", Text: clip(e.Text, maxBlock), At: e.At})
			}
		}
	}
	return out
}

func when(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

// ---------- Markdown ----------

var backticks = regexp.MustCompile("`{3,}")

// fence returns a code fence longer than any run of backticks in s.
func fence(s string) string {
	n := 3
	for _, m := range backticks.FindAllString(s, -1) {
		if len(m) >= n {
			n = len(m) + 1
		}
	}
	return strings.Repeat("`", n)
}

func code(w io.Writer, lang, s string) {
	f := fence(s)
	fmt.Fprintf(w, "%s%s\n%s\n%s\n\n", f, lang, strings.TrimRight(s, "\n"), f)
}

func mdInline(s string) string { // for one-line labels
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.NewReplacer("`", "'", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Markdown writes the conversation as GitHub-flavoured Markdown.
func Markdown(w io.Writer, m Meta, es []transcript.Entry, o Options) error {
	o.Normalize()
	title := m.Title
	if title == "" {
		title = "Conversation " + m.SessionID
	}
	fmt.Fprintf(w, "# %s\n\n", mdInline(title))
	fmt.Fprintf(w, "- **Project:** `%s`\n- **Device:** %s\n- **Tool:** %s\n- **Session:** `%s`\n", strings.ReplaceAll(m.Project, "`", "'"), mdInline(m.Device), toolName(m.Tool), m.SessionID)
	if m.SnapshotAt > 0 {
		fmt.Fprintf(w, "- **Backup:** %s\n", when(m.SnapshotAt))
	}
	fmt.Fprintf(w, "\n*Exported from CodingAgentCenter.*\n\n---\n\n")

	last := ""
	for _, b := range blocks(es, o) {
		if b.Role != last && b.Role != "system" {
			who := "You"
			if b.Role == "assistant" {
				who = assistantName(m.Tool)
			}
			if t := when(b.At); t != "" {
				fmt.Fprintf(w, "## %s · %s\n\n", who, t)
			} else {
				fmt.Fprintf(w, "## %s\n\n", who)
			}
			last = b.Role
		}
		switch b.Kind {
		case "text":
			fmt.Fprintf(w, "%s\n\n", strings.TrimRight(b.Text, "\n"))
		case "thinking":
			fmt.Fprintf(w, "<details>\n<summary>Thinking</summary>\n\n")
			code(w, "text", b.Text)
			fmt.Fprintf(w, "</details>\n\n")
		case "tool":
			label := "**" + mdInline(b.Tool) + "**"
			if b.Summary != "" {
				label += " · `" + strings.ReplaceAll(mdInline(b.Summary), "`", "'") + "`"
			}
			if b.Error {
				label += " · *failed*"
			}
			fmt.Fprintf(w, "> Tool: %s\n\n", label)
			if b.Input != "" {
				code(w, "json", b.Input)
			}
			if b.Output != "" {
				fmt.Fprintf(w, "<details>\n<summary>Output</summary>\n\n")
				code(w, "text", b.Output)
				fmt.Fprintf(w, "</details>\n\n")
			}
		case "notice":
			fmt.Fprintf(w, "<details>\n<summary>Notice</summary>\n\n")
			code(w, "text", b.Text)
			fmt.Fprintf(w, "</details>\n\n")
		}
	}
	return nil
}

// ---------- HTML ----------

var (
	fenceRe   = regexp.MustCompile("^(`{3,}|~{3,})\\s*([A-Za-z0-9_+.-]*)\\s*$")
	headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	ulRe      = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
	olRe      = regexp.MustCompile(`^\s*\d{1,4}[.)]\s+(.*)$`)
	inlineRe  = regexp.MustCompile("`[^`\n]+`|\\*\\*[^*\n]+\\*\\*|\\[[^\\]\n]{1,200}\\]\\(https?://[^\\s)]+\\)")
)

// inline escapes s and renders `code`, **bold** and [links](https://…).
func inline(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range inlineRe.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:m[0]]))
		tok := s[m[0]:m[1]]
		switch {
		case strings.HasPrefix(tok, "`"):
			b.WriteString("<code>" + html.EscapeString(tok[1:len(tok)-1]) + "</code>")
		case strings.HasPrefix(tok, "**"):
			b.WriteString("<strong>" + html.EscapeString(tok[2:len(tok)-2]) + "</strong>")
		default:
			i := strings.Index(tok, "](")
			b.WriteString(`<a href="` + html.EscapeString(tok[i+2:len(tok)-1]) + `" rel="noopener noreferrer nofollow">` + html.EscapeString(tok[1:i]) + "</a>")
		}
		last = m[1]
	}
	b.WriteString(html.EscapeString(s[last:]))
	return b.String()
}

// Render turns light Markdown into safe HTML: fenced code, headings, lists,
// paragraphs and the inline forms above. Anything else stays literal text.
func Render(src string) template.HTML {
	var b strings.Builder
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var para []string
	list := ""
	flush := func() {
		if len(para) > 0 {
			parts := make([]string, len(para))
			for i, p := range para {
				parts[i] = inline(p)
			}
			b.WriteString("<p>" + strings.Join(parts, "<br>") + "</p>\n")
			para = nil
		}
	}
	closeList := func() {
		if list != "" {
			b.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		if m := fenceRe.FindStringSubmatch(strings.TrimSpace(ln)); m != nil {
			flush()
			closeList()
			var body []string
			for i++; i < len(lines); i++ {
				t := strings.TrimSpace(lines[i])
				if strings.HasPrefix(t, m[1][:3]) && strings.Trim(t, m[1][:1]) == "" && len(t) >= len(m[1]) {
					break
				}
				body = append(body, lines[i])
			}
			cls := ""
			if m[2] != "" {
				cls = ` class="lang-` + html.EscapeString(m[2]) + `"`
			}
			b.WriteString("<pre><code" + cls + ">" + html.EscapeString(strings.Join(body, "\n")) + "</code></pre>\n")
			continue
		}
		if strings.TrimSpace(ln) == "" {
			flush()
			closeList()
			continue
		}
		if m := headingRe.FindStringSubmatch(ln); m != nil {
			flush()
			closeList()
			lvl := min(len(m[1])+2, 6)
			fmt.Fprintf(&b, "<h%d>%s</h%d>\n", lvl, inline(m[2]), lvl)
			continue
		}
		if m := ulRe.FindStringSubmatch(ln); m != nil {
			flush()
			if list != "ul" {
				closeList()
				b.WriteString("<ul>\n")
				list = "ul"
			}
			b.WriteString("<li>" + inline(m[1]) + "</li>\n")
			continue
		}
		if m := olRe.FindStringSubmatch(ln); m != nil {
			flush()
			if list != "ol" {
				closeList()
				b.WriteString("<ol>\n")
				list = "ol"
			}
			b.WriteString("<li>" + inline(m[1]) + "</li>\n")
			continue
		}
		closeList()
		para = append(para, ln)
	}
	flush()
	closeList()
	return template.HTML(b.String())
}

type htmlTurn struct {
	Who    string
	Role   string
	At     string
	Blocks []htmlBlock
}

type htmlBlock struct {
	Kind    string
	Body    template.HTML
	Text    string
	Tool    string
	Summary string
	Input   string
	Output  string
	Error   bool
}

// HTML writes one self-contained page (no external files, no scripts).
func HTML(w io.Writer, m Meta, es []transcript.Entry, o Options) error {
	o.Normalize()
	var turns []htmlTurn
	for _, b := range blocks(es, o) {
		role := b.Role
		if role == "system" {
			role = "assistant"
		}
		if len(turns) == 0 || turns[len(turns)-1].Role != role {
			who := "You"
			if role == "assistant" {
				who = assistantName(m.Tool)
			}
			turns = append(turns, htmlTurn{Who: who, Role: role, At: when(b.At)})
		}
		hb := htmlBlock{Kind: b.Kind, Text: b.Text, Tool: b.Tool, Summary: b.Summary, Input: b.Input, Output: b.Output, Error: b.Error}
		if b.Kind == "text" {
			hb.Body = Render(b.Text)
		}
		t := &turns[len(turns)-1]
		t.Blocks = append(t.Blocks, hb)
	}
	title := m.Title
	if title == "" {
		title = "Conversation " + m.SessionID
	}
	return page.Execute(w, map[string]any{
		"Title": title, "M": m, "ToolName": toolName(m.Tool), "Backup": when(m.SnapshotAt), "Turns": turns,
		"Exported": time.Now().Format("2006-01-02 15:04"),
	})
}

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">
<meta name="referrer" content="no-referrer">
<meta name="generator" content="CodingAgentCenter">
<title>{{.Title}}</title>
<style>
:root { color-scheme: light dark; --bg: #fbfbfc; --fg: #1d1f24; --mut: #646a76; --line: #e3e5ea; --soft: #f1f2f5; --you: #eef0ff; --acc: #5b45c4; --err: #c62f35; }
@media (prefers-color-scheme: dark) { :root { --bg: #0c0d10; --fg: #e6e8eb; --mut: #8b919c; --line: #23262d; --soft: #14161a; --you: #191a2b; --acc: #a594f0; --err: #ff6369; } }
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--fg); font: 15px/1.6 -apple-system, BlinkMacSystemFont, "Segoe UI", Inter, Roboto, sans-serif; }
main { max-width: 860px; margin: 0 auto; padding: 40px 24px 80px; }
header { border-bottom: 1px solid var(--line); padding-bottom: 20px; margin-bottom: 28px; }
h1 { font-size: 24px; line-height: 1.3; margin: 0 0 12px; overflow-wrap: anywhere; }
dl { display: grid; grid-template-columns: max-content 1fr; gap: 4px 16px; margin: 0; font-size: 13px; }
dt { color: var(--mut); } dd { margin: 0; overflow-wrap: anywhere; }
code, pre, .mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12.5px; }
.turn { margin: 0 0 22px; }
.who { font-size: 12px; font-weight: 600; letter-spacing: .02em; color: var(--mut); margin-bottom: 6px; display: flex; gap: 8px; }
.who time { font-weight: 400; }
.turn.user .msg { background: var(--you); border-radius: 10px; padding: 10px 14px; }
.msg > :first-child { margin-top: 0; } .msg > :last-child { margin-bottom: 0; }
.msg p, .msg ul, .msg ol { margin: 0 0 10px; overflow-wrap: anywhere; }
.msg h3, .msg h4, .msg h5, .msg h6 { margin: 16px 0 6px; font-size: 15px; }
.msg :not(pre) > code { background: var(--soft); border: 1px solid var(--line); border-radius: 4px; padding: 0 4px; overflow-wrap: anywhere; }
pre { background: var(--soft); border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; overflow: auto; white-space: pre; line-height: 1.5; margin: 0 0 10px; max-height: 520px; }
a { color: var(--acc); }
details { margin: 0 0 8px; }
summary { cursor: pointer; color: var(--mut); font-size: 13px; }
summary:hover { color: var(--fg); }
details[open] > summary { margin-bottom: 6px; }
.tool > summary .name { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; color: var(--fg); }
.tool.err > summary .name { color: var(--err); }
.toolline { color: var(--mut); font-size: 13px; margin: 0 0 8px; }
.toolline .name { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; color: var(--fg); }
.toolline.err .name { color: var(--err); }
.label { font-size: 11px; color: var(--mut); margin: 4px 0 2px; text-transform: uppercase; letter-spacing: .04em; }
pre.err { border-color: color-mix(in srgb, var(--err) 45%, var(--line)); }
footer { color: var(--mut); font-size: 12px; border-top: 1px solid var(--line); margin-top: 36px; padding-top: 14px; }
@media print { pre { max-height: none; white-space: pre-wrap; } details { display: block; } .turn { break-inside: avoid-page; } }
</style>
</head>
<body><main>
<header>
<h1>{{.Title}}</h1>
<dl>
<dt>Project</dt><dd class="mono">{{.M.Project}}</dd>
<dt>Device</dt><dd>{{.M.Device}}</dd>
<dt>Tool</dt><dd>{{.ToolName}}</dd>
<dt>Session</dt><dd class="mono">{{.M.SessionID}}</dd>
{{if .Backup}}<dt>Backup</dt><dd>{{.Backup}}</dd>{{end}}
</dl>
</header>
{{range .Turns}}<section class="turn {{.Role}}">
<div class="who">{{.Who}}{{if .At}} <time>{{.At}}</time>{{end}}</div>
<div class="msg">
{{range .Blocks}}{{if eq .Kind "text"}}{{.Body}}
{{else if eq .Kind "thinking"}}<details><summary>Thinking</summary><pre>{{.Text}}</pre></details>
{{else if eq .Kind "notice"}}<details><summary>Notice</summary><pre>{{.Text}}</pre></details>
{{else if or .Input .Output}}<details class="tool{{if .Error}} err{{end}}"><summary><span class="name">{{.Tool}}</span>{{if .Summary}} · {{.Summary}}{{end}}{{if .Error}} · failed{{end}}</summary>
{{if .Input}}<div class="label">Input</div><pre>{{.Input}}</pre>{{end}}
{{if .Output}}<div class="label">Output</div><pre{{if .Error}} class="err"{{end}}>{{.Output}}</pre>{{end}}
</details>
{{else}}<p class="toolline{{if .Error}} err{{end}}">Tool: <span class="name">{{.Tool}}</span>{{if .Summary}} · {{.Summary}}{{end}}{{if .Error}} · failed{{end}}</p>
{{end}}{{end}}</div>
</section>
{{end}}<footer>Exported from CodingAgentCenter on {{.Exported}}.</footer>
</main></body>
</html>
`))
