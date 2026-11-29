package server

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/export"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

// The public API for other apps: /api/v1, authenticated with an API key.
// Its shapes are kept stable; the dashboard's own /api routes may change.

const apiVersion = "1"

func (s *Server) v1Routes(mux *http.ServeMux) {
	read := func(p string, h http.HandlerFunc) { mux.HandleFunc(p, s.keyAuth(ScopeRead, h)) }
	full := func(p string, h http.HandlerFunc) { mux.HandleFunc(p, s.keyAuth(ScopeFull, h)) }

	read("GET /api/v1", s.v1Info)
	read("GET /api/v1/{$}", s.v1Info)
	mux.HandleFunc("GET /api/v1/openapi.json", s.handleOpenAPI) // public: describes routes, holds no data
	read("GET /api/v1/overview", s.handleOverview)
	read("GET /api/v1/devices", s.handleDevices)
	read("GET /api/v1/sessions", s.v1Sessions)
	read("GET /api/v1/sessions/{device}/{tool}/{session}", s.v1Session)
	read("GET /api/v1/sessions/{device}/{tool}/{session}/transcript", s.v1Transcript)
	read("GET /api/v1/snapshots", s.handleSnapshots)
	read("GET /api/v1/snapshots/{id}/transcript", s.v1Transcript)
	read("GET /api/v1/search", s.handleSearch)
	read("GET /api/v1/jobs", s.v1Jobs)
	read("GET /api/v1/jobs/{id}", s.v1Job)
	read("GET /api/v1/project-backups", s.handleProjectBackups)
	full("POST /api/v1/backups", s.handleBackup)
	full("POST /api/v1/restore/plan", s.handleRestorePlan)
	full("POST /api/v1/restore", s.handleRestore)
	full("POST /api/v1/transfer/prepare", s.handleTransferPrepare)
	full("POST /api/v1/transfer/folder-plan", s.handleFolderPlan)
	full("POST /api/v1/transfer", s.handleTransfer)
	// Agent environments: skills, plugins, settings... live or from backups.
	read("GET /api/v1/environments", s.v1EnvBackups)
	read("GET /api/v1/environments/live", s.v1EnvLive)
	read("GET /api/v1/environments/{id}", s.v1EnvBackup)
	read("GET /api/v1/environments/{id}/files", s.v1EnvFiles)
	read("GET /api/v1/environments/{id}/file", s.v1EnvFile)
	read("GET /api/v1/environments/{id}/archive", s.v1EnvArchive)
	read("GET /api/v1/devices/{device}/environments", s.v1EnvLive)
	read("GET /api/v1/devices/{device}/environments/{tool}/files", s.v1EnvFiles)
	read("GET /api/v1/devices/{device}/environments/{tool}/file", s.v1EnvFile)
	read("GET /api/v1/devices/{device}/environments/{tool}/archive", s.v1EnvArchive)
	full("POST /api/v1/environments/backup", s.handleEnvBackupNow)
	full("POST /api/v1/environments/{id}/plan", s.handleEnvRestorePlan)
	full("POST /api/v1/environments/{id}/restore", s.handleEnvRestore)
	read("POST /api/v1/mcp", s.handleMCP)
	read("GET /api/v1/mcp", s.handleMCPGet)
	read("DELETE /api/v1/mcp", s.handleMCPGet)
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, fmt.Errorf("no API route %s %s; see /api/v1/openapi.json", r.Method, r.URL.Path))
	})
}

func (s *Server) v1Info(w http.ResponseWriter, r *http.Request) {
	k := keyFrom(r.Context())
	writeJSON(w, 200, map[string]any{
		"name":    "CodingAgentCenter",
		"api":     apiVersion,
		"key":     map[string]any{"name": k.Name, "scope": k.Scope, "expiresAt": k.ExpiresAt},
		"openapi": s.publicURL(r) + "/api/v1/openapi.json",
		"mcp":     s.publicURL(r) + "/api/v1/mcp",
	})
}

// pageArgs reads limit/offset with a default and a ceiling.
func pageArgs(r *http.Request, def, ceil int) (limit, offset int) {
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ = strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 {
		limit = def
	}
	return min(limit, ceil), max(offset, 0)
}

// v1Sessions lists sessions, newest activity first:
// ?device=&tool=&q=&present=true|false&limit=&offset=
func (s *Server) v1Sessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := s.store.Sessions(SessionFilter{DeviceID: q.Get("device"), Tool: q.Get("tool"), Query: q.Get("q")})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if p := q.Get("present"); p != "" {
		want := p == "true" || p == "1"
		kept := list[:0]
		for _, x := range list {
			if x.Present == want {
				kept = append(kept, x)
			}
		}
		list = kept
	}
	limit, offset := pageArgs(r, 100, 1000)
	total := len(list)
	page := list[min(offset, total):min(offset+limit, total)]
	writeJSON(w, 200, map[string]any{"sessions": append([]Session{}, page...), "total": total, "limit": limit, "offset": offset})
}

func (s *Server) findSession(r *http.Request) (Session, bool) {
	list, _ := s.store.Sessions(SessionFilter{DeviceID: r.PathValue("device"), Tool: r.PathValue("tool")})
	for _, x := range list {
		if x.SessionID == r.PathValue("session") {
			return x, true
		}
	}
	return Session{}, false
}

// v1Session is one session with its backups, newest first.
func (s *Server) v1Session(w http.ResponseWriter, r *http.Request) {
	x, ok := s.findSession(r)
	if !ok {
		writeErr(w, 404, errors.New("no such session"))
		return
	}
	snaps, err := s.store.Snapshots(`WHERE device_id=? AND tool=? AND session_id=? ORDER BY created_at DESC`, x.DeviceID, x.Tool, x.SessionID)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if snaps == nil {
		snaps = []Snapshot{}
	}
	writeJSON(w, 200, map[string]any{"session": x, "snapshots": snaps})
}

// v1Transcript returns a conversation from a backup: the latest one of a
// session, or a given snapshot (?snapshot= or /snapshots/{id}/transcript).
//
//	format=json (default) | md | html
//	thinking=1     include the model's thinking (md/html; json always has it)
//	tools=full|brief|none   tool calls (md/html: brief by default)
//	only=chat      json: just what was said (no tool calls or results)
//	from=&limit=   json: a window of entries
func (s *Server) v1Transcript(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := r.PathValue("id")
	if id == "" {
		id = q.Get("snapshot")
	}
	if id == "" {
		last, ok := s.store.LatestSnapshot(r.PathValue("device"), r.PathValue("tool"), r.PathValue("session"))
		if !ok {
			writeErr(w, 404, errors.New("this session has no backup yet; back it up first"))
			return
		}
		id = last.ID
	}
	x, err := s.store.Snapshot(id)
	if err != nil || (r.PathValue("session") != "" && (x.SessionID != r.PathValue("session") || x.DeviceID != r.PathValue("device"))) {
		writeErr(w, 404, errors.New("snapshot not found"))
		return
	}
	switch format := q.Get("format"); format {
	case "md", "markdown", "html":
		if format == "markdown" {
			format = "md"
		}
		f, o, err := exportOptions(format, q.Get("thinking"), q.Get("tools"))
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		var buf bytes.Buffer
		if err := s.writeExport(&buf, x, f, o); err != nil {
			writeErr(w, 500, err)
			return
		}
		if f == "html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
		} else {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		}
		w.Write(buf.Bytes())
		return
	case "", "json":
	default:
		writeErr(w, 400, errors.New("format must be json, md or html"))
		return
	}
	entries, err := s.index.Entries(x.ID)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if q.Get("only") == "chat" {
		kept := make([]transcript.Entry, 0, len(entries))
		for _, e := range entries {
			if e.Kind == transcript.KindText && (e.Role == "user" || e.Role == "assistant") {
				kept = append(kept, e)
			}
		}
		entries = kept
	}
	total := len(entries)
	from, _ := strconv.Atoi(q.Get("from"))
	from = min(max(from, 0), total)
	end := total
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		end = min(from+n, total)
	}
	writeJSON(w, 200, map[string]any{"snapshot": x, "total": total, "from": from, "entries": entries[from:end]})
}

func (s *Server) v1Jobs(w http.ResponseWriter, r *http.Request) {
	limit, _ := pageArgs(r, 50, 500)
	list, err := s.store.Jobs(limit)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if kind := r.URL.Query().Get("kind"); kind != "" {
		kept := list[:0]
		for _, j := range list {
			if j.Kind == kind {
				kept = append(kept, j)
			}
		}
		list = kept
	}
	if list == nil {
		list = []Job{}
	}
	writeJSON(w, 200, list)
}

func (s *Server) v1Job(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.Job(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, errors.New("no such job"))
		return
	}
	writeJSON(w, 200, j)
}

// mdTranscript renders a conversation as Markdown for MCP clients, cut at
// maxChars (0 = no limit).
func (s *Server) mdTranscript(x Snapshot, o export.Options, maxChars int) (string, error) {
	var buf bytes.Buffer
	if err := s.writeExport(&buf, x, "md", o); err != nil {
		return "", err
	}
	out := buf.String()
	if maxChars > 0 && len(out) > maxChars {
		out = cutUTF8(out, maxChars) + fmt.Sprintf("\n\n[… cut at %d of %d characters; ask again with a larger max_chars, or tools=\"none\"]", maxChars, len(buf.String()))
	}
	return strings.TrimSpace(out), nil
}
