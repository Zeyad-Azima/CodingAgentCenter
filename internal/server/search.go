package server

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/transcript"
)

// The search index holds every entry of the latest snapshot of each session
// (including sessions since removed from their device). Tool output is
// indexed only in part, to keep the index small.
// searchVersion is bumped when what gets indexed changes; a mismatch makes
// the indexer rebuild everything once.
const searchVersion = "5"

const searchSchema = `
CREATE VIRTUAL TABLE IF NOT EXISTS msg_fts USING fts5(
  text, skey UNINDEXED, snap UNINDEXED, i UNINDEXED, role UNINDEXED, kind UNINDEXED, at UNINDEXED,
  tokenize = 'unicode61 remove_diacritics 2'
);
CREATE TABLE IF NOT EXISTS msg_index (
  skey TEXT PRIMARY KEY, snapshot_id TEXT NOT NULL, entries INTEGER NOT NULL,
  indexed_at INTEGER NOT NULL, error TEXT
);
`

const (
	indexToolResultBytes = 2000  // indexed part of each tool result
	indexToolInputBytes  = 4000  // indexed part of each tool call's arguments
	viewDefaultBytes     = 24000 // per-entry cap in transcript responses
	viewToolResultBytes  = 4000
)

// Indexer keeps msg_fts in step with the snapshots table.
type Indexer struct {
	s    *Server
	kick chan struct{}

	mu      sync.Mutex
	pending int
	running bool

	cacheMu sync.Mutex
	cache   []cachedTranscript // most recent first
}

type cachedTranscript struct {
	snap    string
	entries []transcript.Entry
}

func newIndexer(s *Server) *Indexer { return &Indexer{s: s, kick: make(chan struct{}, 1)} }

// Kick asks the indexer to look for new snapshots soon.
func (x *Indexer) Kick() {
	select {
	case x.kick <- struct{}{}:
	default:
	}
}

// Status reports how many sessions still wait to be indexed.
func (x *Indexer) Status() (pending int, running bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.pending, x.running
}

func (x *Indexer) loop(ctx context.Context) {
	if x.s.store.Setting("search.version", "") != searchVersion {
		_, _ = x.s.store.db.Exec(`DELETE FROM msg_index; DELETE FROM msg_fts;`)
		_ = x.s.store.SetSetting("search.version", searchVersion)
	}
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		x.runOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-x.kick:
		case <-t.C:
		}
	}
}

type indexWork struct{ skey, snap string }

func (x *Indexer) todo() ([]indexWork, error) {
	rows, err := x.s.store.db.Query(`
	  SELECT n.device_id||'|'||n.tool||'|'||n.session_id, n.id
	  FROM snapshots n
	  LEFT JOIN msg_index i ON i.skey = n.device_id||'|'||n.tool||'|'||n.session_id
	  WHERE n.id = (SELECT m.id FROM snapshots m WHERE m.device_id=n.device_id AND m.tool=n.tool AND m.session_id=n.session_id ORDER BY m.created_at DESC LIMIT 1)
	    AND (i.snapshot_id IS NULL OR i.snapshot_id != n.id)
	  ORDER BY n.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []indexWork
	for rows.Next() {
		var w indexWork
		if err := rows.Scan(&w.skey, &w.snap); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (x *Indexer) runOnce(ctx context.Context) {
	work, err := x.todo()
	if err != nil {
		x.s.log.Warn("index: list work", "err", err)
		return
	}
	x.mu.Lock()
	x.pending, x.running = len(work), len(work) > 0
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		x.pending, x.running = 0, false
		x.mu.Unlock()
		if len(work) > 0 {
			x.s.events.Publish(Event{Type: "index"})
		}
	}()
	for i, w := range work {
		if ctx.Err() != nil {
			return
		}
		if err := x.indexOne(w); err != nil {
			x.s.log.Warn("index: session", "session", w.skey, "err", err)
		}
		x.mu.Lock()
		x.pending = len(work) - i - 1
		x.mu.Unlock()
		if i%10 == 9 {
			x.s.events.Publish(Event{Type: "index"})
		}
	}
}

func (x *Indexer) indexOne(w indexWork) error {
	entries, err := x.Entries(w.snap)
	db := x.s.store.db
	if err != nil {
		// Record the failure so a broken bundle is not retried forever.
		_, _ = db.Exec(`INSERT INTO msg_index(skey,snapshot_id,entries,indexed_at,error) VALUES(?,?,0,?,?)
		  ON CONFLICT(skey) DO UPDATE SET snapshot_id=excluded.snapshot_id, entries=0, indexed_at=excluded.indexed_at, error=excluded.error`,
			w.skey, w.snap, now(), err.Error())
		_, _ = db.Exec(`DELETE FROM msg_fts WHERE skey=?`, w.skey)
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM msg_fts WHERE skey=?`, w.skey); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO msg_fts(text,skey,snap,i,role,kind,at) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	n := 0
	for _, e := range entries {
		text := e.Text
		switch e.Kind {
		case transcript.KindToolUse:
			// Calls that write whole files carry the file; keep the start.
			text = e.Tool + " " + cutUTF8(e.Input, indexToolInputBytes)
		case transcript.KindToolResult:
			text = cutUTF8(e.Text, indexToolResultBytes)
		case transcript.KindNotice:
			continue
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if _, err := stmt.Exec(text, w.skey, w.snap, e.I, e.Role, e.Kind, e.At); err != nil {
			return err
		}
		n++
	}
	if _, err := tx.Exec(`INSERT INTO msg_index(skey,snapshot_id,entries,indexed_at,error) VALUES(?,?,?,?,NULL)
	  ON CONFLICT(skey) DO UPDATE SET snapshot_id=excluded.snapshot_id, entries=excluded.entries, indexed_at=excluded.indexed_at, error=NULL`,
		w.skey, w.snap, n, now()); err != nil {
		return err
	}
	return tx.Commit()
}

// Entries parses a snapshot's conversation, with a small cache because the
// viewer asks for the same snapshot repeatedly.
func (x *Indexer) Entries(snapID string) ([]transcript.Entry, error) {
	x.cacheMu.Lock()
	for i, c := range x.cache {
		if c.snap == snapID {
			x.cache = append([]cachedTranscript{c}, append(x.cache[:i:i], x.cache[i+1:]...)...)
			x.cacheMu.Unlock()
			return c.entries, nil
		}
	}
	x.cacheMu.Unlock()

	snap, err := x.s.store.Snapshot(snapID)
	if err != nil {
		return nil, errors.New("snapshot not found")
	}
	p, err := x.s.blobs.Path(snap.BlobSha)
	if err != nil {
		return nil, err
	}
	entries, err := x.parsed(snap, p)
	if err != nil {
		return nil, err
	}
	x.cacheMu.Lock()
	x.cache = append([]cachedTranscript{{snapID, entries}}, x.cache...)
	if len(x.cache) > 4 {
		x.cache = x.cache[:4]
	}
	x.cacheMu.Unlock()
	return entries, nil
}

// parserVersion names the cache files; bump it when transcript parsing changes.
const parserVersion = "2"

// parsed returns a snapshot's entries. The first read streams the bundle
// (older bundles store the conversation after the file history, which can
// take seconds for big sessions) and keeps the parsed entries, gzipped, keyed
// by the blob hash. They hold only readable text, so the cache stays small.
func (x *Indexer) parsed(snap Snapshot, blobPath string) ([]transcript.Entry, error) {
	dir := filepath.Join(x.s.cfg.DataDir, "transcripts")
	cache := filepath.Join(dir, snap.BlobSha+".v"+parserVersion+".json.gz")
	if f, err := os.Open(cache); err == nil {
		defer f.Close()
		if gz, err := gzip.NewReader(f); err == nil {
			defer gz.Close()
			var es []transcript.Entry
			if json.NewDecoder(gz).Decode(&es) == nil {
				return es, nil
			}
		}
	}
	_, data, err := bundle.ReadEntry(blobPath, transcript.EntryName(snap.Tool))
	if err != nil {
		return nil, err
	}
	es, err := transcript.ParseEntry(snap.Tool, snap.SessionID, data)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err == nil {
		if tmp, err := os.CreateTemp(dir, "tmp-*"); err == nil {
			gz, _ := gzip.NewWriterLevel(tmp, gzip.DefaultCompression)
			werr := json.NewEncoder(gz).Encode(es)
			cerr := gz.Close()
			tmp.Close()
			if werr == nil && cerr == nil {
				os.Rename(tmp.Name(), cache)
			} else {
				os.Remove(tmp.Name())
			}
		}
	}
	return es, nil
}

func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// ftsQuery turns what the user typed into a safe FTS5 query: every word must
// match, "quoted phrases" stay together, and the last word matches as a
// prefix so results appear while typing.
func ftsQuery(q string) string {
	var terms []string
	var phrase bool
	for i, part := range strings.Split(q, `"`) {
		phrase = i%2 == 1
		if phrase {
			if p := strings.TrimSpace(part); p != "" {
				terms = append(terms, `"`+p+`"`)
			}
			continue
		}
		for _, w := range strings.Fields(part) {
			terms = append(terms, `"`+w+`"`)
		}
	}
	if len(terms) == 0 {
		return ""
	}
	last := terms[len(terms)-1]
	if !strings.HasSuffix(strings.TrimSpace(q), `"`) && len([]rune(last)) >= 4 { // "ab" plus quotes
		terms[len(terms)-1] = last + "*"
	}
	return strings.Join(terms, " ")
}

// SearchHit is one matching entry.
type SearchHit struct {
	I       int    `json:"i"`
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	At      int64  `json:"at"`
	Snippet string `json:"snippet"` // \x01 and \x02 mark the matches
}

// SearchGroup is one session with its best hits.
type SearchGroup struct {
	DeviceID    string      `json:"deviceId"`
	DeviceName  string      `json:"deviceName"`
	Tool        string      `json:"tool"`
	SessionID   string      `json:"sessionId"`
	ProjectPath string      `json:"projectPath"`
	Title       string      `json:"title"`
	SnapshotID  string      `json:"snapshotId"`
	SnapshotAt  int64       `json:"snapshotAt"`
	Present     bool        `json:"present"`
	Matches     int         `json:"matches"`
	Hits        []SearchHit `json:"hits"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	resp, err := s.search(r.URL.Query())
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, resp)
}

// search runs a full-text search over backed-up conversations. Parameters:
// q, device, tool, scope (chat|prompts|all), sort (relevance|newest),
// limit (sessions, 1-60).
func (s *Server) search(q url.Values) (map[string]any, error) {
	pending, _ := s.index.Status()
	var indexed, total int
	_ = s.store.db.QueryRow(`SELECT COUNT(*) FROM msg_index`).Scan(&indexed)
	_ = s.store.db.QueryRow(`SELECT COUNT(DISTINCT device_id||tool||session_id) FROM snapshots`).Scan(&total)
	resp := map[string]any{"groups": []SearchGroup{}, "pending": pending, "indexed": indexed, "total": total, "truncated": false}
	match := ftsQuery(q.Get("q"))
	if match == "" {
		return resp, nil
	}
	sqlq := `
	  SELECT f.i, f.role, f.kind, CAST(f.at AS INTEGER), snippet(msg_fts, 0, char(1), char(2), '…', 18),
	         n.id, n.device_id, COALESCE(d.name, n.device_name), n.tool, n.session_id, n.project_path, COALESCE(n.title,''), n.created_at,
	         COALESCE(x.present, 0)
	  FROM msg_fts f
	  JOIN snapshots n ON n.id = f.snap
	  LEFT JOIN devices d ON d.id = n.device_id
	  LEFT JOIN sessions x ON x.device_id = n.device_id AND x.tool = n.tool AND x.session_id = n.session_id
	  WHERE msg_fts MATCH ?`
	args := []any{match}
	if v := q.Get("device"); v != "" {
		sqlq += ` AND n.device_id = ?`
		args = append(args, v)
	}
	if v := q.Get("tool"); v != "" {
		sqlq += ` AND n.tool = ?`
		args = append(args, v)
	}
	switch q.Get("scope") {
	case "prompts":
		sqlq += ` AND f.kind = 'text' AND f.role = 'user'`
	case "all":
	default: // "chat": what was said, not tool traffic
		sqlq += ` AND f.kind IN ('text','thinking')`
	}
	const maxRows = 600
	if q.Get("sort") == "newest" {
		sqlq += ` ORDER BY CAST(f.at AS INTEGER) DESC`
	} else {
		sqlq += ` ORDER BY bm25(msg_fts)`
	}
	sqlq += ` LIMIT ` + strconv.Itoa(maxRows+1)
	rows, err := s.store.db.Query(sqlq, args...)
	if err != nil {
		return nil, errors.New("could not search for that; try simpler words")
	}
	defer rows.Close()
	groups := map[string]*SearchGroup{}
	var order []string
	n := 0
	for rows.Next() {
		n++
		if n > maxRows {
			resp["truncated"] = true
			break
		}
		var h SearchHit
		var g SearchGroup
		if err := rows.Scan(&h.I, &h.Role, &h.Kind, &h.At, &h.Snippet, &g.SnapshotID, &g.DeviceID, &g.DeviceName, &g.Tool, &g.SessionID,
			&g.ProjectPath, &g.Title, &g.SnapshotAt, &g.Present); err != nil {
			return nil, err
		}
		key := g.DeviceID + "|" + g.Tool + "|" + g.SessionID
		cur, ok := groups[key]
		if !ok {
			cp := g
			cur = &cp
			groups[key] = cur
			order = append(order, key)
		}
		cur.Matches++
		if len(cur.Hits) < 4 {
			cur.Hits = append(cur.Hits, h)
		}
	}
	out := make([]SearchGroup, 0, len(order))
	for _, k := range order {
		g := groups[k]
		sort.SliceStable(g.Hits, func(a, b int) bool { return g.Hits[a].I < g.Hits[b].I })
		out = append(out, *g)
	}
	limit := 60
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n < limit {
		limit = n
	}
	if len(out) > limit {
		out = out[:limit]
		resp["truncated"] = true
	}
	resp["groups"] = out
	return resp, nil
}

// handleTranscript returns a snapshot's conversation, gzipped when the
// browser accepts it. Long entries are shortened; ask /api/transcript/entry
// for the full text.
func (s *Server) handleTranscript(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	snapID := q.Get("snapshot")
	if snapID == "" {
		last, ok := s.store.LatestSnapshot(q.Get("device"), q.Get("tool"), q.Get("session"))
		if !ok {
			writeErr(w, 404, errors.New("this session has no backup yet; back it up to view it"))
			return
		}
		snapID = last.ID
	}
	snap, err := s.store.Snapshot(snapID)
	if err != nil {
		writeErr(w, 404, errors.New("snapshot not found"))
		return
	}
	entries, err := s.index.Entries(snapID)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	short := make([]transcript.Entry, len(entries))
	for i, e := range entries {
		n := viewDefaultBytes
		if e.Kind == transcript.KindToolResult || e.Kind == transcript.KindNotice {
			n = viewToolResultBytes
		}
		short[i] = transcript.Shorten(e, n)
	}
	latest, _ := s.store.LatestSnapshot(snap.DeviceID, snap.Tool, snap.SessionID)
	var present bool
	_ = s.store.db.QueryRow(`SELECT present FROM sessions WHERE device_id=? AND tool=? AND session_id=?`, snap.DeviceID, snap.Tool, snap.SessionID).Scan(&present)
	body := map[string]any{"snapshot": snap, "latestSnapshotId": latest.ID, "present": present, "entries": short}
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		writeJSON(w, 200, body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Vary", "Accept-Encoding")
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	defer gz.Close()
	_ = json.NewEncoder(gz).Encode(body)
}

func (s *Server) handleTranscriptEntry(w http.ResponseWriter, r *http.Request) {
	i, err := strconv.Atoi(r.URL.Query().Get("i"))
	if err != nil {
		writeErr(w, 400, errors.New("bad entry index"))
		return
	}
	entries, err := s.index.Entries(r.URL.Query().Get("snapshot"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	if i < 0 || i >= len(entries) {
		writeErr(w, 404, errors.New("no such entry"))
		return
	}
	writeJSON(w, 200, entries[i])
}
