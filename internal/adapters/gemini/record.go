package gemini

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// Record is a session after replaying its file: Gemini CLI appends message
// lines and then edits them with {"$patch"}, {"$rewindTo"} and {"$set"}
// lines, so the conversation is only known once every line is applied.
type Record struct {
	SessionID   string
	ProjectHash string
	StartTime   string
	LastUpdated string
	Kind        string
	Summary     string
	Directories []string
	Messages    []Message
}

// Message is one MessageRecord.
type Message struct {
	ID        string          `json:"id"`
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"` // user | gemini | info | error | warning
	Content   json.RawMessage `json:"content"`
	Display   json.RawMessage `json:"displayContent,omitempty"`
	ToolCalls []ToolCall      `json:"toolCalls,omitempty"`
	Thoughts  []struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
	} `json:"thoughts,omitempty"`
	Model string `json:"model,omitempty"`
}

// ToolCall is one ToolCallRecord.
type ToolCall struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	DisplayName   string          `json:"displayName"`
	Args          json.RawMessage `json:"args"`
	Result        json.RawMessage `json:"result"`
	ResultDisplay json.RawMessage `json:"resultDisplay"`
	Status        string          `json:"status"`
	Timestamp     string          `json:"timestamp"`
}

type meta struct {
	SessionID   string   `json:"sessionId"`
	ProjectHash string   `json:"projectHash"`
	StartTime   string   `json:"startTime"`
	LastUpdated string   `json:"lastUpdated"`
	Kind        string   `json:"kind"`
	Summary     string   `json:"summary"`
	Directories []string `json:"directories"`
}

func (r *Record) setMeta(m meta) {
	if m.SessionID != "" {
		r.SessionID = m.SessionID
	}
	if m.ProjectHash != "" {
		r.ProjectHash = m.ProjectHash
	}
	if m.StartTime != "" {
		r.StartTime = m.StartTime
	}
	if m.LastUpdated != "" {
		r.LastUpdated = m.LastUpdated
	}
	if m.Kind != "" {
		r.Kind = m.Kind
	}
	if m.Summary != "" {
		r.Summary = m.Summary
	}
	if len(m.Directories) > 0 {
		r.Directories = m.Directories
	}
}

// Load parses a session file: JSONL (current) or one JSON document with a
// messages array (older releases).
func Load(data []byte) (*Record, error) {
	r := &Record{}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("gemini: empty session file")
	}
	var legacy struct {
		meta
		Messages []Message `json:"messages"`
	}
	if trimmed[0] == '{' && json.Valid(trimmed) && json.Unmarshal(trimmed, &legacy) == nil && legacy.Messages != nil {
		r.setMeta(legacy.meta)
		r.Messages = legacy.Messages
		return r, nil
	}
	index := map[string]int{}
	reindex := func() {
		index = map[string]int{}
		for i, m := range r.Messages {
			index[m.ID] = i
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var probe map[string]json.RawMessage
		if json.Unmarshal(line, &probe) != nil {
			continue
		}
		switch {
		case probe["$set"] != nil:
			var m meta
			_ = json.Unmarshal(probe["$set"], &m)
			r.setMeta(m)
		case probe["$rewindTo"] != nil:
			var id string
			_ = json.Unmarshal(probe["$rewindTo"], &id)
			// Drops that message and everything after it; an unknown id
			// clears the conversation, as Gemini CLI does.
			if i, ok := index[id]; ok {
				r.Messages = r.Messages[:i]
			} else {
				r.Messages = nil
			}
			reindex()
		case probe["$patch"] != nil:
			r.patch(probe["$patch"], index)
			reindex()
		case probe["type"] != nil && probe["id"] != nil:
			var m Message
			if json.Unmarshal(line, &m) != nil {
				continue
			}
			if i, ok := index[m.ID]; ok {
				r.Messages[i] = m
			} else {
				index[m.ID] = len(r.Messages)
				r.Messages = append(r.Messages, m)
			}
		default:
			var m meta
			if json.Unmarshal(line, &m) == nil {
				r.setMeta(m)
			}
		}
	}
	if r.SessionID == "" {
		return nil, errors.New("gemini: no sessionId in session file")
	}
	return r, sc.Err()
}

// patch applies one $patch: a single {id, ...fields} update or a batch of
// updates, removals and a new order.
func (r *Record) patch(raw json.RawMessage, index map[string]int) {
	var batch struct {
		Updates   []json.RawMessage `json:"updates"`
		RemoveIDs []string          `json:"removeIds"`
		OrderIDs  []string          `json:"orderIds"`
	}
	_ = json.Unmarshal(raw, &batch)
	if batch.Updates == nil && batch.RemoveIDs == nil && batch.OrderIDs == nil {
		batch.Updates = []json.RawMessage{raw}
	}
	for _, u := range batch.Updates {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(u, &head) != nil {
			continue
		}
		i, ok := index[head.ID]
		if !ok {
			continue
		}
		r.Messages[i] = merge(r.Messages[i], u)
	}
	if len(batch.RemoveIDs) > 0 {
		drop := map[string]bool{}
		for _, id := range batch.RemoveIDs {
			drop[id] = true
		}
		kept := r.Messages[:0]
		for _, m := range r.Messages {
			if !drop[m.ID] {
				kept = append(kept, m)
			}
		}
		r.Messages = kept
	}
	if len(batch.OrderIDs) > 0 {
		pos := map[string]int{}
		for i, id := range batch.OrderIDs {
			pos[id] = i
		}
		var ordered, rest []Message
		for _, m := range r.Messages {
			if _, ok := pos[m.ID]; ok {
				ordered = append(ordered, m)
			} else {
				rest = append(rest, m)
			}
		}
		for i := 1; i < len(ordered); i++ { // insertion sort keeps it simple and stable
			for j := i; j > 0 && pos[ordered[j].ID] < pos[ordered[j-1].ID]; j-- {
				ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
			}
		}
		r.Messages = append(ordered, rest...)
	}
}

// merge overlays the fields present in patch onto m; tool calls merge by id.
func merge(m Message, patch json.RawMessage) Message {
	var fields map[string]json.RawMessage
	if json.Unmarshal(patch, &fields) != nil {
		return m
	}
	calls := m.ToolCalls
	if tc, ok := fields["toolCalls"]; ok {
		var upd []json.RawMessage
		_ = json.Unmarshal(tc, &upd)
		for _, u := range upd {
			var head struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(u, &head)
			found := false
			for i := range calls {
				if calls[i].ID == head.ID {
					_ = json.Unmarshal(u, &calls[i]) // overlays only present fields
					found = true
				}
			}
			if !found {
				var c ToolCall
				if json.Unmarshal(u, &c) == nil {
					calls = append(calls, c)
				}
			}
		}
		delete(fields, "toolCalls")
	}
	rest, _ := json.Marshal(fields)
	_ = json.Unmarshal(rest, &m)
	m.ToolCalls = calls
	return m
}

// Chat reports whether a message is part of the conversation (not a notice).
func (m Message) Chat() bool { return m.Type == "user" || m.Type == "gemini" }

// Text returns the readable text of a PartListUnion: a string, one Part or
// a list of strings and Parts. Thought parts are left out.
func Text(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		list = []json.RawMessage{raw}
	}
	var parts []string
	for _, item := range list {
		if json.Unmarshal(item, &s) == nil {
			parts = append(parts, s)
			continue
		}
		var p struct {
			Text             string          `json:"text"`
			Thought          bool            `json:"thought"`
			InlineData       json.RawMessage `json:"inlineData"`
			FileData         json.RawMessage `json:"fileData"`
			FunctionResponse *struct {
				Response map[string]json.RawMessage `json:"response"`
			} `json:"functionResponse"`
		}
		if json.Unmarshal(item, &p) != nil || p.Thought {
			continue
		}
		switch {
		case p.Text != "":
			parts = append(parts, p.Text)
		case p.InlineData != nil || p.FileData != nil:
			parts = append(parts, "[attachment]")
		case p.FunctionResponse != nil:
			for _, k := range []string{"output", "error", "result", "content"} {
				if v, ok := p.FunctionResponse.Response[k]; ok {
					if json.Unmarshal(v, &s) == nil {
						parts = append(parts, s)
					} else {
						parts = append(parts, string(v))
					}
					break
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

// CallResult is the output of one tool call. Gemini stores every function
// response of a turn on each call of that turn, so pick the call's own.
func CallResult(c ToolCall) string {
	var parts []json.RawMessage
	if json.Unmarshal(c.Result, &parts) == nil && len(parts) > 1 {
		for _, p := range parts {
			var fr struct {
				FunctionResponse *struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"functionResponse"`
			}
			if json.Unmarshal(p, &fr) == nil && fr.FunctionResponse != nil && fr.FunctionResponse.ID == c.ID && c.ID != "" {
				return Text(p)
			}
		}
	}
	if t := Text(c.Result); strings.TrimSpace(t) != "" {
		return t
	}
	var s string
	if json.Unmarshal(c.ResultDisplay, &s) == nil {
		return s
	}
	return ""
}
