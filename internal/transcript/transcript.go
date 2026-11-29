// Package transcript turns a session bundle into a readable, tool-neutral
// list of entries for the conversation viewer and the search index.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/codex"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/gemini"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Entry kinds.
const (
	KindText       = "text"
	KindThinking   = "thinking"
	KindToolUse    = "tool_use"
	KindToolResult = "tool_result"
	KindNotice     = "notice"
)

// Entry is one block of a conversation.
type Entry struct {
	I      int    `json:"i"`
	Role   string `json:"role"` // user | assistant | tool | system
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Tool   string `json:"tool,omitempty"`
	ToolID string `json:"toolId,omitempty"`
	Input  string `json:"input,omitempty"` // tool_use: the call's arguments
	// Summary is a one-line label for a tool call: its description, the file
	// or pattern it works on, or the start of its command.
	Summary string `json:"summary,omitempty"`
	Error   bool   `json:"error,omitempty"`
	At      int64  `json:"at,omitempty"` // unix ms
	// Full sizes when Text/Input were shortened for transport.
	FullText  int `json:"fullText,omitempty"`
	FullInput int `json:"fullInput,omitempty"`
}

// Parse reads the conversation from a bundle.
func Parse(b *bundle.Bundle) ([]Entry, error) {
	var out []Entry
	var err error
	switch b.Manifest.Tool {
	case model.ToolClaudeCode:
		out, err = parseClaude(b.Files["claude/session.jsonl"])
	case model.ToolOpenCode:
		out, err = parseOpenCode(b.Files["opencode/tables.json"], b.Manifest.SessionID)
	case model.ToolCodex:
		out, err = parseCodex(b.Files[bundle.Conversations[model.ToolCodex]])
	case model.ToolGemini:
		out, err = parseGemini(b.Files[bundle.Conversations[model.ToolGemini]])
	case model.ToolPi:
		out, err = parsePi(b.Files[bundle.Conversations[model.ToolPi]])
	default:
		return nil, fmt.Errorf("unknown tool %q", b.Manifest.Tool)
	}
	for i := range out {
		out[i].I = i
	}
	return out, err
}

// EntryName is the bundle entry that holds a tool's conversation.
func EntryName(tool string) string { return bundle.Conversations[tool] }

// ParseEntry parses just the conversation entry of a bundle.
func ParseEntry(tool, sessionID string, data []byte) ([]Entry, error) {
	name := EntryName(tool)
	if name == "" {
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
	return Parse(&bundle.Bundle{Manifest: bundle.Manifest{Tool: tool, SessionID: sessionID}, Files: map[string][]byte{name: data}})
}

// Shorten caps Text and Input at n bytes (on a rune boundary), recording the
// full sizes so a client can ask for the rest.
func Shorten(e Entry, n int) Entry {
	if len(e.Text) > n {
		e.FullText = len(e.Text)
		e.Text = cut(e.Text, n)
	}
	if len(e.Input) > n {
		e.FullInput = len(e.Input)
		e.Input = cut(e.Input, n)
	}
	return e
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// ---------- Claude Code ----------

type claudeLine struct {
	Type      string          `json:"type"`
	IsMeta    bool            `json:"isMeta"`
	Sidechain bool            `json:"isSidechain"`
	Timestamp string          `json:"timestamp"`
	Subtype   string          `json:"subtype"`
	Content   string          `json:"content"`
	Message   json.RawMessage `json:"message"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func parseClaude(data []byte) ([]Entry, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle has no conversation")
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var l claudeLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Sidechain {
			continue
		}
		at := ms(l.Timestamp)
		if l.Type == "system" && l.Subtype == "compact_boundary" {
			out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Conversation compacted", At: at})
			continue
		}
		if (l.Type != "user" && l.Type != "assistant") || l.IsMeta || len(l.Message) == 0 {
			continue
		}
		var m struct {
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(l.Message, &m) != nil {
			continue
		}
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			if n, ok := notification(s); ok {
				out = append(out, Entry{Role: "system", Kind: KindNotice, Text: n, At: at})
			} else if t := cleanUserText(s); t != "" {
				out = append(out, Entry{Role: l.Type, Kind: KindText, Text: t, At: at})
			}
			continue
		}
		var blocks []claudeBlock
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				t := b.Text
				if l.Type == "user" {
					if n, ok := notification(t); ok {
						out = append(out, Entry{Role: "system", Kind: KindNotice, Text: n, At: at})
						continue
					}
					t = cleanUserText(t)
				}
				if strings.TrimSpace(t) != "" {
					out = append(out, Entry{Role: l.Type, Kind: KindText, Text: t, At: at})
				}
			case "thinking":
				if strings.TrimSpace(b.Thinking) != "" {
					out = append(out, Entry{Role: "assistant", Kind: KindThinking, Text: b.Thinking, At: at})
				}
			case "tool_use":
				out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: b.Name, ToolID: b.ID, Input: toolInput(b.Input), Summary: toolSummary(b.Input), At: at})
			case "tool_result":
				out = append(out, Entry{Role: "tool", Kind: KindToolResult, ToolID: b.ToolUseID, Text: resultText(b.Content), Error: b.IsError, At: at})
			case "image":
				out = append(out, Entry{Role: l.Type, Kind: KindNotice, Text: "[image]", At: at})
			}
		}
	}
	nameResults(out)
	return out, sc.Err()
}

// notification recognises messages Claude Code injects as "user" turns when
// a background task finishes, and turns them into one readable line.
func notification(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "<task-notification>") {
		return "", false
	}
	if sum := strings.TrimSpace(between(t, "<summary>", "</summary>")); sum != "" {
		return sum, true
	}
	return "Background task finished", true
}

// toolSummary picks the most readable one-line label for a tool call.
func toolSummary(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"description", "file_path", "filePath", "path", "pattern", "url", "query", "command", "prompt"} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(v), "\n", 2)[0])
			return truncRunes(line, 160)
		}
	}
	return ""
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// cleanUserText turns slash-command wrappers into readable text.
func cleanUserText(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<command-name>") {
		name := between(s, "<command-name>", "</command-name>")
		args := between(s, "<command-args>", "</command-args>")
		return strings.TrimSpace(name + " " + args)
	}
	if strings.HasPrefix(s, "<local-command-stdout>") {
		return strings.TrimSpace(between(s, "<local-command-stdout>", "</local-command-stdout>"))
	}
	return s
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	if j := strings.Index(s, b); j >= 0 {
		return s[:j]
	}
	return s
}

// toolInput renders tool arguments: the command for shell tools, else JSON.
func toolInput(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return string(raw)
	}
	if c, ok := m["command"].(string); ok {
		return c // shell tools: the command is what matters
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return string(b)
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return string(raw)
	}
	var sb strings.Builder
	for _, p := range parts {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		if p.Type == "text" {
			sb.WriteString(p.Text)
		} else {
			sb.WriteString("[" + p.Type + "]")
		}
	}
	return sb.String()
}

// nameResults copies the tool name onto each result from its call.
func nameResults(es []Entry) {
	names := map[string]string{}
	for _, e := range es {
		if e.Kind == KindToolUse && e.ToolID != "" {
			names[e.ToolID] = e.Tool
		}
	}
	for i := range es {
		if es[i].Kind == KindToolResult && es[i].Tool == "" {
			es[i].Tool = names[es[i].ToolID]
		}
	}
}

func ms(ts string) int64 {
	if ts == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// ---------- OpenCode ----------

type ocDump struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

type ocPart struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	State json.RawMessage `json:"state"`
}

func parseOpenCode(data []byte, root string) ([]Entry, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle has no conversation")
	}
	var dump map[string]*ocDump
	if err := json.Unmarshal(data, &dump); err != nil {
		return nil, err
	}
	d := dump["session_message"]
	if d == nil {
		return nil, nil
	}
	col := func(n string) int {
		for i, c := range d.Columns {
			if c == n {
				return i
			}
		}
		return -1
	}
	si, ti, qi, ci, di := col("session_id"), col("type"), col("seq"), col("time_created"), col("data")
	if si < 0 || ti < 0 || di < 0 {
		return nil, errors.New("unexpected OpenCode message table")
	}
	type row struct {
		seq  float64
		typ  string
		at   int64
		data string
	}
	var rows []row
	for _, r := range d.Rows {
		if s, _ := r[si].(string); s != root {
			continue // subagent sessions are separate conversations
		}
		x := row{}
		x.typ, _ = r[ti].(string)
		x.data, _ = r[di].(string)
		if qi >= 0 {
			x.seq, _ = r[qi].(float64)
		}
		if ci >= 0 {
			f, _ := r[ci].(float64)
			x.at = int64(f)
		}
		rows = append(rows, x)
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].seq < rows[b].seq })

	var out []Entry
	for _, r := range rows {
		var m struct {
			Text    string   `json:"text"`
			Content []ocPart `json:"content"`
			Files   []any    `json:"files"`
			Model   struct {
				ID string `json:"id"`
			} `json:"model"`
		}
		_ = json.Unmarshal([]byte(r.data), &m)
		switch r.typ {
		case "user":
			t := m.Text
			if n := len(m.Files); n > 0 {
				t += fmt.Sprintf("\n[%d attached file(s)]", n)
			}
			if strings.TrimSpace(t) != "" {
				out = append(out, Entry{Role: "user", Kind: KindText, Text: t, At: r.at})
			}
		case "assistant":
			for _, p := range m.Content {
				switch p.Type {
				case "text":
					if strings.TrimSpace(p.Text) != "" {
						out = append(out, Entry{Role: "assistant", Kind: KindText, Text: p.Text, At: r.at})
					}
				case "reasoning":
					if strings.TrimSpace(p.Text) != "" {
						out = append(out, Entry{Role: "assistant", Kind: KindThinking, Text: p.Text, At: r.at})
					}
				case "tool":
					in, sum, res, failed := ocToolState(p.State)
					out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: p.Name, ToolID: p.ID, Input: in, Summary: sum, At: r.at})
					out = append(out, Entry{Role: "tool", Kind: KindToolResult, Tool: p.Name, ToolID: p.ID, Text: res, Error: failed, At: r.at})
				}
			}
		case "synthetic":
			if strings.TrimSpace(m.Text) != "" {
				out = append(out, Entry{Role: "tool", Kind: KindNotice, Text: m.Text, At: r.at})
			}
		case "compaction":
			out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Conversation compacted", At: r.at})
		case "model-switched":
			if m.Model.ID != "" {
				out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Model switched to " + m.Model.ID, At: r.at})
			}
		}
	}
	return out, nil
}

// ocToolState reads a tool part's state, which OpenCode stores either as an
// object or as a JSON string holding one.
func ocToolState(raw json.RawMessage) (input, summary, result string, failed bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = json.RawMessage(s)
	}
	var st struct {
		Status  string          `json:"status"`
		Input   json.RawMessage `json:"input"`
		Content json.RawMessage `json:"content"`
		Output  string          `json:"output"`
		Error   string          `json:"error"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return "", "", "", false
	}
	input = toolInput(st.Input)
	summary = toolSummary(st.Input)
	switch {
	case len(st.Content) > 0:
		result = resultText(st.Content)
	case st.Output != "":
		result = st.Output
	}
	if st.Error != "" {
		result = strings.TrimSpace(result + "\n" + st.Error)
	}
	return input, summary, result, st.Status == "error"
}

// ---------- Pi ----------

type piEntry struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ParentID  string `json:"parentId"`
	Timestamp string `json:"timestamp"`
	ModelID   string `json:"modelId"`
	Summary   string `json:"summary"`
	Message   struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"toolCallId"`
		ToolName   string          `json:"toolName"`
		IsError    bool            `json:"isError"`
		Command    string          `json:"command"`
		Output     string          `json:"output"`
		ExitCode   *int            `json:"exitCode"`
		Display    *bool           `json:"display"`
		Summary    string          `json:"summary"`
	} `json:"message"`
}

type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// parsePi renders the active branch of a pi session: the path from the last
// entry in the file back to the root. Abandoned branches stay in the file
// but are not part of the conversation pi would resume.
func parsePi(data []byte) ([]Entry, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle has no conversation")
	}
	var all []piEntry
	byID := map[string]int{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var e piEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type == "session" {
			continue
		}
		if e.ID != "" {
			byID[e.ID] = len(all)
		}
		all = append(all, e)
	}
	// Walk back from the leaf; entries without ids (v1 files) are linear.
	var path []piEntry
	if len(all) > 0 && all[len(all)-1].ID != "" {
		seen := map[string]bool{}
		for i, ok := len(all)-1, true; ok && !seen[all[i].ID]; i, ok = byID[all[i].ParentID] {
			seen[all[i].ID] = true
			path = append(path, all[i])
			if all[i].ParentID == "" {
				break
			}
		}
		for l, r := 0, len(path)-1; l < r; l, r = l+1, r-1 {
			path[l], path[r] = path[r], path[l]
		}
	} else {
		path = all
	}

	var out []Entry
	for _, e := range path {
		at := ms(e.Timestamp)
		m := e.Message
		switch e.Type {
		case "compaction":
			out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Conversation compacted", At: at})
		case "branch_summary":
			if strings.TrimSpace(e.Summary) != "" {
				out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Branch summary: " + e.Summary, At: at})
			}
		case "model_change":
			if e.ModelID != "" {
				out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Model switched to " + e.ModelID, At: at})
			}
		case "message":
			switch m.Role {
			case "user", "assistant":
				var s string
				if json.Unmarshal(m.Content, &s) == nil {
					if strings.TrimSpace(s) != "" {
						out = append(out, Entry{Role: m.Role, Kind: KindText, Text: s, At: at})
					}
					continue
				}
				var blocks []piBlock
				_ = json.Unmarshal(m.Content, &blocks)
				for _, b := range blocks {
					switch b.Type {
					case "text":
						if strings.TrimSpace(b.Text) != "" {
							out = append(out, Entry{Role: m.Role, Kind: KindText, Text: b.Text, At: at})
						}
					case "thinking":
						if strings.TrimSpace(b.Thinking) != "" {
							out = append(out, Entry{Role: "assistant", Kind: KindThinking, Text: b.Thinking, At: at})
						}
					case "toolCall":
						out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: b.Name, ToolID: b.ID, Input: toolInput(b.Arguments), Summary: toolSummary(b.Arguments), At: at})
					case "image":
						out = append(out, Entry{Role: m.Role, Kind: KindNotice, Text: "[image]", At: at})
					}
				}
			case "toolResult":
				out = append(out, Entry{Role: "tool", Kind: KindToolResult, Tool: m.ToolName, ToolID: m.ToolCallID, Text: resultText(m.Content), Error: m.IsError, At: at})
			case "bashExecution":
				// A command the user ran with "!" in pi's prompt.
				id := "bash-" + e.ID
				in, _ := json.Marshal(map[string]string{"command": m.Command})
				out = append(out, Entry{Role: "user", Kind: KindToolUse, Tool: "bash", ToolID: id, Input: m.Command, Summary: toolSummary(in), At: at})
				out = append(out, Entry{Role: "tool", Kind: KindToolResult, Tool: "bash", ToolID: id, Text: m.Output, Error: m.ExitCode != nil && *m.ExitCode != 0, At: at})
			case "custom":
				if m.Display != nil && *m.Display {
					if t := resultText(m.Content); strings.TrimSpace(t) != "" {
						out = append(out, Entry{Role: "system", Kind: KindNotice, Text: t, At: at})
					}
				}
			case "branchSummary", "compactionSummary":
				if strings.TrimSpace(m.Summary) != "" {
					out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Summary: " + m.Summary, At: at})
				}
			}
		}
	}
	nameResults(out)
	return out, sc.Err()
}

// ---------- Gemini CLI ----------

func parseGemini(data []byte) ([]Entry, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle has no conversation")
	}
	r, err := gemini.Load(data)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, m := range r.Messages {
		at := ms(m.Timestamp)
		switch m.Type {
		case "user":
			c := m.Display
			if len(c) == 0 || string(c) == "null" {
				c = m.Content
			}
			if t := gemini.Text(c); strings.TrimSpace(t) != "" {
				out = append(out, Entry{Role: "user", Kind: KindText, Text: t, At: at})
			}
		case "gemini":
			for _, th := range m.Thoughts {
				t := strings.TrimSpace(strings.TrimSpace(th.Subject + "\n" + th.Description))
				if t != "" {
					out = append(out, Entry{Role: "assistant", Kind: KindThinking, Text: t, At: at})
				}
			}
			if t := gemini.Text(m.Content); strings.TrimSpace(t) != "" {
				out = append(out, Entry{Role: "assistant", Kind: KindText, Text: t, At: at})
			}
			for _, c := range m.ToolCalls {
				cat := ms(c.Timestamp)
				if cat == 0 {
					cat = at
				}
				out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: c.Name, ToolID: c.ID, Input: toolInput(c.Args), Summary: toolSummary(c.Args), At: cat})
				res := gemini.CallResult(c)
				st := strings.ToLower(c.Status)
				out = append(out, Entry{Role: "tool", Kind: KindToolResult, Tool: c.Name, ToolID: c.ID, Text: res, Error: st == "error" || st == "cancelled", At: cat})
			}
		case "info", "warning", "error":
			if t := gemini.Text(m.Content); strings.TrimSpace(t) != "" {
				out = append(out, Entry{Role: "system", Kind: KindNotice, Text: t, At: at})
			}
		}
	}
	return out, nil
}

// ---------- Codex CLI ----------

type codexItem struct {
	Type      string                  `json:"type"`
	Role      string                  `json:"role"`
	Content   json.RawMessage         `json:"content"`
	Summary   []struct{ Text string } `json:"summary"`
	Name      string                  `json:"name"`
	Arguments json.RawMessage         `json:"arguments"`
	Input     string                  `json:"input"`
	CallID    string                  `json:"call_id"`
	Output    json.RawMessage         `json:"output"`
	Action    struct {
		Type  string `json:"type"`
		Query string `json:"query"`
		Exec  struct {
			Command []string `json:"command"`
		} `json:"exec"`
		Command []string `json:"command"`
	} `json:"action"`
}

// parseCodex renders the response items of a rollout: the conversation as
// the model saw it. event_msg lines repeat the same content for the UI and
// are skipped.
func parseCodex(data []byte) ([]Entry, error) {
	if len(data) == 0 {
		return nil, errors.New("bundle has no conversation")
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var l struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		at := ms(l.Timestamp)
		if l.Type == "compacted" {
			out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Conversation compacted", At: at})
			continue
		}
		if l.Type == "turn_context" {
			var tc struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(l.Payload, &tc) == nil && tc.Model != "" {
				// Only note changes, not the same model every turn.
				last := ""
				for i := len(out) - 1; i >= 0; i-- {
					if strings.HasPrefix(out[i].Text, "Model: ") && out[i].Kind == KindNotice {
						last = out[i].Text
						break
					}
				}
				if last != "Model: "+tc.Model {
					out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Model: " + tc.Model, At: at})
				}
			}
			continue
		}
		if l.Type != "response_item" {
			continue
		}
		var it codexItem
		if json.Unmarshal(l.Payload, &it) != nil {
			continue
		}
		switch it.Type {
		case "message":
			switch it.Role {
			case "user":
				if t, ok := codex.UserText(it.Content); ok {
					out = append(out, Entry{Role: "user", Kind: KindText, Text: t, At: at})
				}
			case "assistant":
				var parts []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				_ = json.Unmarshal(it.Content, &parts)
				for _, p := range parts {
					if strings.TrimSpace(p.Text) != "" {
						out = append(out, Entry{Role: "assistant", Kind: KindText, Text: p.Text, At: at})
					}
				}
			}
		case "reasoning":
			var parts []string
			for _, s := range it.Summary {
				if strings.TrimSpace(s.Text) != "" {
					parts = append(parts, s.Text)
				}
			}
			if len(parts) > 0 {
				out = append(out, Entry{Role: "assistant", Kind: KindThinking, Text: strings.Join(parts, "\n\n"), At: at})
			}
		case "function_call":
			args := codexArgs(it.Arguments)
			out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: it.Name, ToolID: it.CallID, Input: codexInput(args), Summary: toolSummary(args), At: at})
		case "custom_tool_call":
			sum := strings.TrimSpace(strings.SplitN(it.Input, "\n", 2)[0])
			if strings.HasPrefix(it.Input, "*** Begin Patch") {
				sum = patchSummary(it.Input)
			}
			out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: it.Name, ToolID: it.CallID, Input: it.Input, Summary: truncRunes(sum, 160), At: at})
		case "local_shell_call":
			cmd := it.Action.Exec.Command
			if len(cmd) == 0 {
				cmd = it.Action.Command
			}
			c := shellJoin(cmd)
			out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: "shell", ToolID: it.CallID, Input: c, Summary: truncRunes(c, 160), At: at})
		case "web_search_call":
			if it.Action.Query != "" {
				out = append(out, Entry{Role: "assistant", Kind: KindToolUse, Tool: "web_search", Input: it.Action.Query, Summary: truncRunes(it.Action.Query, 160), At: at})
			}
		case "function_call_output", "custom_tool_call_output":
			text, failed := codexOutput(it.Output)
			out = append(out, Entry{Role: "tool", Kind: KindToolResult, ToolID: it.CallID, Text: text, Error: failed, At: at})
		case "compaction", "compaction_summary", "context_compaction":
			out = append(out, Entry{Role: "system", Kind: KindNotice, Text: "Conversation compacted", At: at})
		}
	}
	nameResults(out)
	return out, sc.Err()
}

// codexArgs decodes function-call arguments, which Codex stores as a JSON
// string holding the arguments object.
func codexArgs(raw json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return json.RawMessage(s)
	}
	return raw
}

// codexInput shows a shell call as its command line, else the arguments.
func codexInput(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) == nil {
		if c, ok := m["command"].([]any); ok {
			parts := make([]string, 0, len(c))
			for _, p := range c {
				if s, ok := p.(string); ok {
					parts = append(parts, s)
				}
			}
			return shellJoin(parts)
		}
	}
	return toolInput(args)
}

// shellJoin renders argv, unwrapping the usual ["bash", "-lc", "<script>"].
func shellJoin(argv []string) string {
	if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
		return argv[2]
	}
	q := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " '\"$`\\!&;|<>()*?[]{}~#") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		q[i] = a
	}
	return strings.Join(q, " ")
}

// codexOutput reads a tool output: a string (sometimes JSON holding
// {"output", "metadata": {"exit_code"}}) or a list of content items.
func codexOutput(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return resultText(raw), false
	}
	var wrapped struct {
		Output   *string `json:"output"`
		Metadata struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if strings.HasPrefix(strings.TrimSpace(s), "{") && json.Unmarshal([]byte(s), &wrapped) == nil && wrapped.Output != nil {
		return *wrapped.Output, wrapped.Metadata.ExitCode != nil && *wrapped.Metadata.ExitCode != 0
	}
	return s, false
}

// patchSummary names the files an apply_patch call touches.
func patchSummary(p string) string {
	var files []string
	for _, l := range strings.Split(p, "\n") {
		for _, pre := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: "} {
			if f, ok := strings.CutPrefix(l, pre); ok {
				files = append(files, strings.TrimSpace(f))
			}
		}
	}
	return strings.Join(files, ", ")
}
