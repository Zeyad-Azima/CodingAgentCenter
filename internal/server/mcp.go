package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/export"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// A Model Context Protocol server over Streamable HTTP (stateless, JSON
// responses, no server-sent stream): AI apps can search and read the backed-up
// conversations and the agents' setups as tools. Same API key as the REST
// API; tools that start backups or restores are only offered to keys with
// full access.

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

func (s *Server) handleMCPGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", "POST")
	writeErr(w, http.StatusMethodNotAllowed, errors.New("this MCP server answers POST requests only (no event stream)"))
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	body = bytes.TrimSpace(body)
	full := keyFrom(r.Context()).Scope == ScopeFull
	if len(body) > 0 && body[0] == '[' { // batch (2025-03-26)
		var reqs []rpcReq
		if err := json.Unmarshal(body, &reqs); err != nil || len(reqs) == 0 || len(reqs) > 20 {
			writeJSON(w, 200, rpcResp{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcErr{-32700, "bad batch"}})
			return
		}
		var out []rpcResp
		for _, q := range reqs {
			if resp, ok := s.mcpCall(r, q, full); ok {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	var q rpcReq
	if err := json.Unmarshal(body, &q); err != nil {
		writeJSON(w, 200, rpcResp{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcErr{-32700, "parse error"}})
		return
	}
	resp, ok := s.mcpCall(r, q, full)
	if !ok {
		w.WriteHeader(http.StatusAccepted) // a notification or a response: nothing to say
		return
	}
	writeJSON(w, 200, resp)
}

// mcpCall answers one message; ok is false for notifications.
func (s *Server) mcpCall(r *http.Request, q rpcReq, full bool) (rpcResp, bool) {
	if len(q.ID) == 0 || string(q.ID) == "null" {
		return rpcResp{}, false
	}
	resp := rpcResp{JSONRPC: "2.0", ID: q.ID}
	fail := func(code int, msg string) (rpcResp, bool) {
		resp.Error = &rpcErr{code, msg}
		return resp, true
	}
	if q.JSONRPC != "2.0" || q.Method == "" {
		return fail(-32600, "invalid request")
	}
	switch q.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(q.Params, &p)
		ver := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		resp.Result = map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "codingagentcenter", "title": "CodingAgentCenter", "version": "api-" + apiVersion},
			"instructions": "Search and read past coding-agent conversations (Claude Code, OpenCode, Codex CLI, Gemini CLI and Pi) backed up from the user's devices. " +
				"Start with search_conversations (full text) or list_sessions, then read one with get_transcript using the ids they return. " +
				"The agents' own setup (skills, plugins, settings, MCP servers…) on each device: list_agent_environments, list_environment_files, read_environment_file.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": mcpTools(full)}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(q.Params, &p); err != nil {
			return fail(-32602, "bad params")
		}
		known := false
		for _, t := range mcpTools(full) {
			known = known || t["name"] == p.Name
		}
		if !known {
			return fail(-32602, "unknown tool "+p.Name)
		}
		text, data, err := s.mcpTool(r, p.Name, mcpArgs(p.Arguments))
		if err != nil {
			resp.Result = map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}
		} else {
			res := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
			if data != nil {
				res["structuredContent"] = data
			}
			resp.Result = res
		}
	default:
		return fail(-32601, "method not found: "+q.Method)
	}
	return resp, true
}

// ---------- tools ----------

func objSchema(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func str(desc string, enum ...string) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	if len(enum) > 0 {
		m["enum"] = enum
	}
	return m
}

func integer(desc string, lo, hi int) map[string]any {
	return map[string]any{"type": "integer", "description": desc, "minimum": lo, "maximum": hi}
}

var readOnly = map[string]any{"readOnlyHint": true, "openWorldHint": false}

func mcpTools(full bool) []map[string]any {
	tools := []map[string]any{
		{
			"name":        "search_conversations",
			"title":       "Search conversations",
			"description": "Full-text search across every backed-up coding-agent conversation. Returns matching sessions with snippets (matches in **bold**). Words are ANDed; use \"quotes\" for a phrase and a trailing * for a prefix.",
			"inputSchema": objSchema(map[string]any{
				"query":  str("What to look for."),
				"scope":  str("chat: what was said (default); prompts: only the user's messages; all: also tool calls and output.", "chat", "prompts", "all"),
				"sort":   str("relevance (default) or newest.", "relevance", "newest"),
				"device": str("Only this device id (from list_devices)."),
				"tool":   str("Only this agent.", model.Tools...),
				"limit":  integer("Sessions to return (default 10).", 1, 30),
			}, "query"),
			"annotations": readOnly,
		},
		{
			"name":        "list_sessions",
			"title":       "List sessions",
			"description": "List sessions, most recently active first, optionally filtered by text in the title, project path or session id.",
			"inputSchema": objSchema(map[string]any{
				"query":  str("Text to match in the title, project path or session id."),
				"device": str("Only this device id."),
				"tool":   str("Only this agent.", model.Tools...),
				"limit":  integer("Sessions to return (default 20).", 1, 100),
			}),
			"annotations": readOnly,
		},
		{
			"name":        "get_transcript",
			"title":       "Read a conversation",
			"description": "Read a conversation from its latest backup (or a given snapshot) as Markdown. Give session_id (device and tool help when the id is ambiguous) or snapshot_id.",
			"inputSchema": objSchema(map[string]any{
				"session_id":  str("The session id."),
				"device":      str("The device id the session is on."),
				"tool":        str("The agent.", model.Tools...),
				"snapshot_id": str("A specific backup, instead of the latest."),
				"tools":       str("Tool calls: brief (default, one line each), full (with output) or none.", "brief", "full", "none"),
				"thinking":    map[string]any{"type": "boolean", "description": "Include the model's thinking (default false)."},
				"max_chars":   integer("Cut the transcript at this many characters (default 60000).", 1000, 1000000),
			}),
			"annotations": readOnly,
		},
		{
			"name":        "list_devices",
			"title":       "List devices",
			"description": "The devices whose sessions are backed up: id, name, OS, whether the agent is online, and session counts.",
			"inputSchema": objSchema(map[string]any{}),
			"annotations": readOnly,
		},
		{
			"name":        "get_job",
			"title":       "Check a job",
			"description": "The status, progress and log of a backup, restore or copy job.",
			"inputSchema": objSchema(map[string]any{"job_id": str("The job id.")}, "job_id"),
			"annotations": readOnly,
		},
	}
	if full {
		tools = append(tools, map[string]any{
			"name":        "start_backup",
			"title":       "Back up now",
			"description": "Start a backup of every session, one device's sessions, or one session. Unchanged sessions are skipped unless force is true. Returns a job id for get_job.",
			"inputSchema": objSchema(map[string]any{
				"device":     str("Only this device id."),
				"session_id": str("Only this session (needs device and tool)."),
				"tool":       str("The session's agent.", model.Tools...),
				"force":      map[string]any{"type": "boolean", "description": "Back up even when unchanged."},
			}),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		})
	}
	return append(tools, mcpEnvTools(full)...)
}

type mcpArgs map[string]any

func (a mcpArgs) str(k string) string {
	if v, ok := a[k].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func (a mcpArgs) num(k string, def, lo, hi int) int {
	n := def
	switch v := a[k].(type) {
	case float64:
		n = int(v)
	case string:
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	return min(max(n, lo), hi)
}

func (a mcpArgs) flag(k string) bool {
	v, _ := a[k].(bool)
	return v
}

func when(ms int64) string {
	if ms <= 0 {
		return "never"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
}

func (s *Server) mcpTool(r *http.Request, name string, a mcpArgs) (string, any, error) {
	switch name {
	case "search_conversations":
		if a.str("query") == "" {
			return "", nil, errors.New("query is required")
		}
		v := url.Values{"q": {a.str("query")}, "scope": {a.str("scope")}, "sort": {a.str("sort")}, "device": {a.str("device")}, "tool": {a.str("tool")},
			"limit": {strconv.Itoa(a.num("limit", 10, 1, 30))}}
		res, err := s.search(v)
		if err != nil {
			return "", nil, err
		}
		groups, _ := res["groups"].([]SearchGroup)
		var b strings.Builder
		if len(groups) == 0 {
			b.WriteString("No matches.")
			if p, _ := res["pending"].(int); p > 0 {
				fmt.Fprintf(&b, " (%d backups are still being indexed; try again shortly.)", p)
			}
			return b.String(), res, nil
		}
		fmt.Fprintf(&b, "%d matching sessions:\n", len(groups))
		for i, g := range groups {
			title := g.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Fprintf(&b, "\n%d. %s\n   session_id=%s device=%s (%s) tool=%s snapshot_id=%s\n   project: %s · backed up %s · %d matches\n",
				i+1, title, g.SessionID, g.DeviceID, g.DeviceName, g.Tool, g.SnapshotID, g.ProjectPath, when(g.SnapshotAt), g.Matches)
			for _, h := range g.Hits {
				snip := strings.NewReplacer("\x01", "**", "\x02", "**", "\n", " ").Replace(h.Snippet)
				fmt.Fprintf(&b, "   - [%s] %s\n", h.Role, snip)
			}
		}
		if t, _ := res["truncated"].(bool); t {
			b.WriteString("\nMore sessions matched; narrow the query or raise limit.")
		}
		return b.String(), res, nil

	case "list_sessions":
		list, err := s.store.Sessions(SessionFilter{DeviceID: a.str("device"), Tool: a.str("tool"), Query: a.str("query")})
		if err != nil {
			return "", nil, err
		}
		total := len(list)
		list = list[:min(total, a.num("limit", 20, 1, 100))]
		var b strings.Builder
		fmt.Fprintf(&b, "%d of %d sessions:\n", len(list), total)
		for _, x := range list {
			title := x.Title
			if title == "" {
				title = "(untitled)"
			}
			state := "backed up " + when(x.LastBackupAt)
			if x.LastBackupAt == 0 {
				state = "not backed up yet"
			}
			if !x.Present {
				state += ", deleted from the device"
			}
			fmt.Fprintf(&b, "\n- %s\n  session_id=%s device=%s (%s) tool=%s\n  project: %s · %d messages · last active %s · %s\n",
				title, x.SessionID, x.DeviceID, x.DeviceName, x.Tool, x.ProjectPath, x.MessageCount, when(x.LastAt), state)
		}
		return b.String(), map[string]any{"sessions": list, "total": total}, nil

	case "get_transcript":
		x, err := s.mcpSnapshot(a)
		if err != nil {
			return "", nil, err
		}
		o := export.Options{Thinking: a.flag("thinking"), Tools: a.str("tools")}
		o.Normalize()
		md, err := s.mdTranscript(x, o, a.num("max_chars", 60000, 1000, 1000000))
		return md, nil, err

	case "list_devices":
		devs := s.devicesWithState()
		var b strings.Builder
		for _, d := range devs {
			state := "offline, last seen " + when(d.LastSeen)
			if d.Online {
				state = "online"
			}
			fmt.Fprintf(&b, "- %s (id=%s): %s/%s, %s, %d sessions, %d backed up\n", d.Name, d.ID, d.OS, d.Arch, state, d.SessionCount, d.BackedUp)
		}
		if len(devs) == 0 {
			b.WriteString("No devices yet.")
		}
		return b.String(), map[string]any{"devices": devs}, nil

	case "get_job":
		j, err := s.store.Job(a.str("job_id"))
		if err != nil {
			return "", nil, errors.New("no such job")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s (%d/%d)", j.Title, j.Status, j.Progress, j.Total)
		if j.Error != "" {
			b.WriteString("\nError: " + j.Error)
		}
		for _, l := range j.Log[max(0, len(j.Log)-30):] {
			fmt.Fprintf(&b, "\n%s %s", when(l.At), l.Msg)
		}
		return b.String(), j, nil

	case "start_backup":
		p := BackupParams{Force: a.flag("force"), Reason: "manual"}
		if id := a.str("session_id"); id != "" {
			if a.str("device") == "" || a.str("tool") == "" {
				return "", nil, errors.New("backing up one session needs its device and tool too")
			}
			p.Sessions = []SessionRef{{DeviceID: a.str("device"), Tool: a.str("tool"), SessionID: id}}
		} else if d := a.str("device"); d != "" {
			p.Devices = []string{d}
		}
		j := s.jobs.StartBackup(p)
		return fmt.Sprintf("Backup started: job_id=%s. Check it with get_job.", j.ID), map[string]any{"jobId": j.ID}, nil
	}
	return s.mcpEnvTool(r, name, a)
}

// mcpSnapshot finds the backup get_transcript should read.
func (s *Server) mcpSnapshot(a mcpArgs) (Snapshot, error) {
	if id := a.str("snapshot_id"); id != "" {
		x, err := s.store.Snapshot(id)
		if err != nil {
			return x, errors.New("no backup with that snapshot_id")
		}
		return x, nil
	}
	sid := a.str("session_id")
	if sid == "" {
		return Snapshot{}, errors.New("give session_id or snapshot_id")
	}
	where, args := `WHERE session_id=?`, []any{sid}
	if d := a.str("device"); d != "" {
		where, args = where+` AND device_id=?`, append(args, d)
	}
	if t := a.str("tool"); t != "" {
		where, args = where+` AND tool=?`, append(args, t)
	}
	list, err := s.store.Snapshots(where+` ORDER BY created_at DESC LIMIT 1`, args...)
	if err != nil {
		return Snapshot{}, err
	}
	if len(list) == 0 {
		return Snapshot{}, errors.New("that session has no backup yet (or the id is wrong); list_sessions shows what's backed up")
	}
	return list[0], nil
}
