// Package opencode reads and writes OpenCode's SQLite store
// (~/.local/share/opencode/opencode.db, schema v2: project, session_v2,
// session_message and other tables keyed by session_id).
//
// Export is schema-driven: every table with a session_id column contributes
// the rows of the exported session tree, so new OpenCode tables travel without
// code changes. Import inserts only the columns the target schema has.
package opencode

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/procs"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/rewrite"
)

// Adapter implements the OpenCode storage format.
type Adapter struct {
	DBPath string
}

// New locates opencode.db under $XDG_DATA_HOME or ~/.local/share.
func New(home string) *Adapter {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		base = filepath.Join(home, ".local", "share")
	}
	return &Adapter{DBPath: filepath.Join(base, "opencode", "opencode.db")}
}

func (a *Adapter) Name() string { return model.ToolOpenCode }

func (a *Adapter) open(readOnly bool) (*sql.DB, error) {
	if _, err := os.Stat(a.DBPath); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(8000)")
	q.Add("_pragma", "foreign_keys(1)")
	if readOnly {
		q.Add("mode", "ro")
	}
	db, err := sql.Open("sqlite", "file:"+a.DBPath+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func (a *Adapter) running() []procs.Proc { return procs.Find("opencode", ".opencode") }

// Detect reports whether OpenCode is installed.
func (a *Adapter) Detect() model.ToolInfo {
	info := model.ToolInfo{Name: a.Name(), DataDir: filepath.Dir(a.DBPath)}
	if _, err := os.Stat(a.DBPath); err == nil {
		info.Present = true
	}
	bin, err := exec.LookPath("opencode")
	if err != nil {
		home, _ := os.UserHomeDir()
		if p := filepath.Join(home, ".opencode", "bin", "opencode"); fileExists(p) {
			bin = p
		}
	}
	if bin != "" {
		info.Present = true
		if out, err := exec.Command(bin, "--version").Output(); err == nil {
			info.Version = strings.TrimPrefix(strings.TrimSpace(string(out)), "opencode ")
		}
	}
	info.Running = len(a.running()) > 0
	return info
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// List returns top-level sessions (subagent children are folded into their
// parent).
func (a *Adapter) List() ([]model.SessionMeta, error) {
	db, err := a.open(true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`
		SELECT s.id, s.directory, COALESCE(s.title,''), s.time_created, s.time_updated,
		       (SELECT COUNT(*) FROM session_message m WHERE m.session_id = s.id AND m.type IN ('user','assistant')),
		       (SELECT COALESCE(SUM(LENGTH(m.data)),0) FROM session_message m WHERE m.session_id = s.id)
		FROM session_v2 s
		WHERE s.parent_id IS NULL OR s.parent_id = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := a.running()
	now := time.Now().UnixMilli()
	var out []model.SessionMeta
	for rows.Next() {
		var m model.SessionMeta
		if err := rows.Scan(&m.SessionID, &m.ProjectPath, &m.Title, &m.FirstAt, &m.LastAt, &m.MessageCount, &m.SizeBytes); err != nil {
			return nil, err
		}
		m.Tool = model.ToolOpenCode
		m.Fingerprint = fmt.Sprintf("%d-%d", m.LastAt, m.MessageCount)
		m.Live = now-m.LastAt < 3*60*1000 && procs.InDir(running, m.ProjectPath)
		if m.MessageCount == 0 {
			continue
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// tableDump is the serialised form of rows from one table.
type tableDump struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// Export dumps the session, its subagent children and all linked rows.
func (a *Adapter) Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error) {
	db, err := a.open(true)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	defer db.Close()

	// Session tree.
	tree, err := sessionTree(db, id)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	if len(tree) == 0 {
		return model.SessionMeta{}, nil, fmt.Errorf("opencode: session %s not found", id)
	}
	dump := map[string]*tableDump{}
	ph, args := placeholders(tree)
	if dump["session_v2"], err = query(db, `SELECT * FROM session_v2 WHERE id IN (`+ph+`)`, args...); err != nil {
		return model.SessionMeta{}, nil, err
	}
	var projectID, directory string
	if err := db.QueryRow(`SELECT project_id, directory FROM session_v2 WHERE id = ?`, id).Scan(&projectID, &directory); err != nil {
		return model.SessionMeta{}, nil, err
	}
	if dump["project"], err = query(db, `SELECT * FROM project WHERE id = ?`, projectID); err != nil {
		return model.SessionMeta{}, nil, err
	}
	tables, err := tablesWithColumn(db, "session_id")
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	for _, t := range tables {
		d, err := query(db, `SELECT * FROM "`+t+`" WHERE session_id IN (`+ph+`)`, args...)
		if err != nil {
			return model.SessionMeta{}, nil, err
		}
		if len(d.Rows) > 0 {
			dump[t] = d
		}
	}
	b, err := json.Marshal(dump)
	if err != nil {
		return model.SessionMeta{}, nil, err
	}
	if err := w.Add("opencode/tables.json", b); err != nil {
		return model.SessionMeta{}, nil, err
	}

	all, _ := a.List()
	var meta model.SessionMeta
	for _, m := range all {
		if m.SessionID == id {
			meta = m
		}
	}
	if meta.SessionID == "" {
		meta = model.SessionMeta{Tool: model.ToolOpenCode, SessionID: id, ProjectPath: directory}
	}
	var worktree string
	_ = db.QueryRow(`SELECT worktree FROM project WHERE id = ?`, projectID).Scan(&worktree)
	return meta, map[string]string{"projectId": projectID, "worktree": worktree, "sessions": fmt.Sprint(len(tree))}, nil
}

func sessionTree(db *sql.DB, root string) ([]string, error) {
	rows, err := db.Query(`
		WITH RECURSIVE t(id) AS (
			SELECT id FROM session_v2 WHERE id = ?
			UNION SELECT s.id FROM session_v2 s JOIN t ON s.parent_id = t.id
		) SELECT id FROM t`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func placeholders(vals []string) (string, []any) {
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(vals)), ","), args
}

func tablesWithColumn(db *sql.DB, col string) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	var out []string
	for _, n := range names {
		cols, err := columns(db, n)
		if err != nil {
			return nil, err
		}
		if cols[col].name != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

type colInfo struct {
	name    string
	notNull bool
	hasDflt bool
	pk      bool
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func columns(db querier, table string) (map[string]colInfo, error) {
	rows, err := db.Query(`PRAGMA table_info("` + table + `")`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]colInfo{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		out[name] = colInfo{name: name, notNull: notnull == 1, hasDflt: dflt.Valid, pk: pk > 0}
	}
	return out, rows.Err()
}

// Values are stored as JSON scalars; BLOBs as {"$b64": "..."}.
func query(db *sql.DB, q string, args ...any) (*tableDump, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	d := &tableDump{Columns: cols}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = map[string]string{"$b64": base64.StdEncoding.EncodeToString(b)}
			}
		}
		d.Rows = append(d.Rows, vals)
	}
	return d, rows.Err()
}

func decodeVal(v any) any {
	switch t := v.(type) {
	case map[string]any:
		if s, ok := t["$b64"].(string); ok {
			b, _ := base64.StdEncoding.DecodeString(s)
			return b
		}
		return v
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	default:
		return v
	}
}

// Import installs a bundle into opencode.db in one transaction.
func (a *Adapter) Import(b *bundle.Bundle, req model.ImportRequest) (model.ImportResult, error) {
	m := b.Manifest
	res := model.ImportResult{DryRun: req.DryRun, OriginalID: m.SessionID, SessionID: m.SessionID, Collision: "none"}
	raw := b.Files["opencode/tables.json"]
	if len(raw) == 0 {
		return res, errors.New("bundle has no opencode/tables.json")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var dump map[string]*tableDump
	if err := dec.Decode(&dump); err != nil {
		return res, err
	}
	target := req.TargetProject
	if target == "" {
		target = rewrite.MapPath(m.ProjectPath, req.PathRules)
	}
	res.ProjectPath = target
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		res.ProjectExists = true
	} else {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Project folder %s does not exist on this device yet.", target))
	}
	if !fileExists(a.DBPath) {
		return res, errors.New("OpenCode has never run on this device (no opencode.db); start it once, then retry")
	}
	if running := a.running(); procs.InDir(running, target) {
		msg := "OpenCode is running in " + target
		if !req.DryRun {
			return res, errors.New(msg + "; close it and retry")
		}
		res.Warnings = append(res.Warnings, msg+"; the restore will be refused until it exits.")
	}

	db, err := a.open(false)
	if err != nil {
		return res, err
	}
	defer db.Close()

	// Collision: does the root session id exist here?
	var exists int
	_ = db.QueryRow(`SELECT COUNT(*) FROM session_v2 WHERE id = ?`, m.SessionID).Scan(&exists)
	rules := rewrite.RulesFor(m.ProjectPath, target, req.PathRules)
	idMap := map[string]string{}
	sessionIDs := map[string]bool{}
	if exists > 0 {
		var curCount int
		var curDir string
		_ = db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ?`, m.SessionID).Scan(&curCount)
		_ = db.QueryRow(`SELECT directory FROM session_v2 WHERE id = ?`, m.SessionID).Scan(&curDir)
		bundleCount := 0
		if d := dump["session_message"]; d != nil {
			idx := indexOf(d.Columns, "session_id")
			for _, r := range d.Rows {
				if idx >= 0 && r[idx] == m.SessionID {
					bundleCount++
				}
			}
		}
		// Identical only when it is the same conversation in the same project;
		// the same session under another folder is a different copy.
		if curCount == bundleCount && strings.TrimRight(curDir, "/") == strings.TrimRight(target, "/") {
			res.Collision = "identical"
			res.Skipped = true
			res.Warnings = append(res.Warnings, "This session already exists here with the same messages; nothing to do.")
			res.ResumeCommand = fmt.Sprintf("cd %s && opencode --session %s", target, m.SessionID)
			res.Changes = rewrite.New(rules).Changes()
			return res, nil
		}
		res.Collision = "different"
		res.NewID = true
		// Re-id every primary key that could collide: sessions, messages and
		// any other "id" column in session-linked tables.
		for t, d := range dump {
			if t == "project" {
				continue
			}
			idx := indexOf(d.Columns, "id")
			if idx < 0 {
				continue
			}
			for _, r := range d.Rows {
				if s, ok := r[idx].(string); ok && s != "" {
					idMap[s] = ids.Reroll(s)
					if t == "session_v2" {
						sessionIDs[s] = true
					}
				}
			}
		}
	}
	rw := rewrite.New(rules)
	rw.SetTokens(idToken, idMap, func(id string) string {
		if sessionIDs[id] {
			return "session-id"
		}
		return "db-row-id"
	})
	for _, d := range dump {
		for _, r := range d.Rows {
			for i := range r {
				r[i] = rw.Value(r[i])
			}
		}
	}
	if s := dump["session_v2"]; s != nil {
		idx := indexOf(s.Columns, "id")
		pidx := indexOf(s.Columns, "parent_id")
		for _, r := range s.Rows {
			if pidx >= 0 && (r[pidx] == nil || r[pidx] == "") {
				res.SessionID, _ = r[idx].(string)
			}
		}
	}

	// Project: reuse the target's row if this repo is already known.
	projectNote := ""
	if p := dump["project"]; p != nil && len(p.Rows) > 0 {
		pid, _ := p.Rows[0][indexOf(p.Columns, "id")].(string)
		var curWorktree string
		err := db.QueryRow(`SELECT worktree FROM project WHERE id = ?`, pid).Scan(&curWorktree)
		if err == nil {
			delete(dump, "project")
			projectNote = "existing project " + curWorktree
		} else {
			projectNote = "new project"
		}
	}
	res.Changes = rw.Changes()
	if projectNote != "" {
		res.Changes = append(res.Changes, model.Change{Kind: "db-row", Before: "project", After: projectNote, Count: 1})
	}
	if d := dump["session_message"]; d != nil {
		res.MessagesLoaded = len(d.Rows)
	}
	res.ResumeCommand = fmt.Sprintf("cd %s && opencode --session %s", target, res.SessionID)
	if req.DryRun {
		return res, nil
	}

	tx, err := db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	// Parents before children: project, sessions (roots first), then rest.
	order := []string{"project", "session_v2"}
	var restTables []string
	for t := range dump {
		if t != "project" && t != "session_v2" {
			restTables = append(restTables, t)
		}
	}
	sort.Strings(restTables)
	order = append(order, restTables...)
	if s := dump["session_v2"]; s != nil {
		pidx := indexOf(s.Columns, "parent_id")
		sort.SliceStable(s.Rows, func(i, j int) bool {
			return pidx >= 0 && (s.Rows[i][pidx] == nil || s.Rows[i][pidx] == "") && !(s.Rows[j][pidx] == nil || s.Rows[j][pidx] == "")
		})
	}
	inserted := 0
	for _, t := range order {
		d := dump[t]
		if d == nil {
			continue
		}
		cols, err := columns(tx, t)
		if err != nil {
			return res, err
		}
		if len(cols) == 0 {
			res.Warnings = append(res.Warnings, "table "+t+" does not exist in this OpenCode version; skipped")
			continue
		}
		var use []int
		var names []string
		for i, c := range d.Columns {
			if _, ok := cols[c]; ok {
				use = append(use, i)
				names = append(names, `"`+c+`"`)
			}
		}
		for name, ci := range cols {
			if ci.notNull && !ci.hasDflt && indexOf(d.Columns, name) < 0 {
				return res, fmt.Errorf("target OpenCode schema requires %s.%s which the bundle lacks (version mismatch)", t, name)
			}
		}
		stmt, err := tx.Prepare(`INSERT INTO "` + t + `" (` + strings.Join(names, ",") + `) VALUES (` + strings.TrimSuffix(strings.Repeat("?,", len(use)), ",") + `)`)
		if err != nil {
			return res, err
		}
		for _, r := range d.Rows {
			vals := make([]any, len(use))
			for k, i := range use {
				vals[k] = decodeVal(r[i])
			}
			if _, err := stmt.Exec(vals...); err != nil {
				stmt.Close()
				return res, fmt.Errorf("insert into %s: %w", t, err)
			}
			inserted++
		}
		stmt.Close()
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	res.FilesWritten = inserted

	// Verify.
	var gotDir string
	var gotMsgs int
	if err := db.QueryRow(`SELECT directory FROM session_v2 WHERE id = ?`, res.SessionID).Scan(&gotDir); err != nil {
		return res, fmt.Errorf("verify: %w", err)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ?`, res.SessionID).Scan(&gotMsgs)
	if gotDir != target {
		res.Warnings = append(res.Warnings, "session directory is "+gotDir)
	}
	res.Verified = gotMsgs > 0 || res.MessagesLoaded == 0
	return res, nil
}

// idToken matches OpenCode ids such as ses_eb3e1d261ffeBYqa16flAhINK2.
var idToken = regexp.MustCompile(`\b[a-z]{2,5}_[0-9a-f]{12}[0-9A-Za-z]{6,}\b`)

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}

// Delete removes a moved session tree (root and subagent children) and every
// row linked to it, in one transaction. It refuses when the session changed
// since the verified export or OpenCode is running in its folder. The project
// row is shared and kept.
func (a *Adapter) Delete(req model.DeleteRequest) (model.DeleteResult, error) {
	res := model.DeleteResult{DryRun: req.DryRun}
	db, err := a.open(false)
	if err != nil {
		return res, err
	}
	defer db.Close()
	var dir string
	var updated int64
	var parent sql.NullString
	if err := db.QueryRow(`SELECT directory, time_updated, parent_id FROM session_v2 WHERE id = ?`, req.SessionID).Scan(&dir, &updated, &parent); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return res, fmt.Errorf("opencode: session %s not found", req.SessionID)
		}
		return res, err
	}
	if parent.Valid && parent.String != "" {
		return res, errors.New("refusing to delete a subagent session on its own")
	}
	var msgs int
	_ = db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ? AND type IN ('user','assistant')`, req.SessionID).Scan(&msgs)
	if fmt.Sprintf("%d-%d", updated, msgs) != req.ExpectFingerprint {
		return res, errors.New("the session changed after it was copied, so it was not deleted; copy it again to pick up the new messages")
	}
	if procs.InDir(a.running(), dir) {
		return res, fmt.Errorf("OpenCode is running in %s; close it and retry", dir)
	}
	tree, err := sessionTree(db, req.SessionID)
	if err != nil {
		return res, err
	}
	tables, err := tablesWithColumn(db, "session_id")
	if err != nil {
		return res, err
	}
	ph, args := placeholders(tree)
	res.Kept = []string{"project row (shared by other sessions in " + dir + ")"}

	tx, err := db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	// Foreign keys are checked at commit, so table order does not matter.
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys = ON`); err != nil {
		return res, err
	}
	del := func(table, where string) error {
		r, err := tx.Exec(`DELETE FROM "`+table+`" WHERE `+where+` IN (`+ph+`)`, args...)
		if err != nil {
			return fmt.Errorf("delete from %s: %w", table, err)
		}
		if n, _ := r.RowsAffected(); n > 0 {
			res.Removed = append(res.Removed, fmt.Sprintf("%s: %d row(s)", table, n))
		}
		return nil
	}
	for _, t := range tables {
		if err := del(t, "session_id"); err != nil {
			return res, err
		}
	}
	if err := del("session_v2", "id"); err != nil {
		return res, err
	}
	if req.DryRun {
		return res, nil // deferred rollback
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	var left int
	_ = db.QueryRow(`SELECT COUNT(*) FROM session_v2 WHERE id IN (`+ph+`)`, args...).Scan(&left)
	if left > 0 {
		return res, errors.New("verify: the session is still present")
	}
	res.Verified = true
	return res, nil
}
