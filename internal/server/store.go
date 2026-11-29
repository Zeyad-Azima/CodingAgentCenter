package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Store is the server's SQLite index.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS devices (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, hostname TEXT, os TEXT, arch TEXT, home TEXT,
  token_hash TEXT NOT NULL UNIQUE, agent_version TEXT, tools TEXT NOT NULL DEFAULT '[]',
  last_seen INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS enroll_codes (
  code TEXT PRIMARY KEY, expires_at INTEGER NOT NULL, used_by TEXT
);
CREATE TABLE IF NOT EXISTS sessions (
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  tool TEXT NOT NULL, session_id TEXT NOT NULL, project_path TEXT NOT NULL, title TEXT,
  message_count INTEGER NOT NULL, first_at INTEGER, last_at INTEGER, size_bytes INTEGER,
  fingerprint TEXT, live INTEGER NOT NULL DEFAULT 0, present INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, tool, session_id)
);
CREATE TABLE IF NOT EXISTS snapshots (
  id TEXT PRIMARY KEY, device_id TEXT NOT NULL, device_name TEXT NOT NULL, tool TEXT NOT NULL,
  session_id TEXT NOT NULL, project_path TEXT NOT NULL, title TEXT, message_count INTEGER,
  size_bytes INTEGER NOT NULL, blob_sha TEXT NOT NULL, fingerprint TEXT, home TEXT,
  reason TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS snapshots_session ON snapshots(device_id, tool, session_id, created_at);
CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, status TEXT NOT NULL, title TEXT NOT NULL,
  params TEXT NOT NULL, result TEXT, error TEXT, progress INTEGER NOT NULL DEFAULT 0, total INTEGER NOT NULL DEFAULT 0,
  log TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS web_sessions (
  id TEXT PRIMARY KEY, token_hash TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL, expires_at INTEGER NOT NULL, ip TEXT, user_agent TEXT
);
`

// OpenStore opens (and migrates) the database.
func OpenStore(path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(8000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + searchSchema + alertsSchema + projectsSchema + envSchema + apiKeysSchema); err != nil {
		return nil, err
	}
	// Jobs interrupted by a restart can never finish.
	db.Exec(`UPDATE jobs SET status='failed', error='server restarted' WHERE status IN ('queued','running')`)
	return &Store{db: db}, nil
}

func now() int64 { return time.Now().UnixMilli() }

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// ---- settings ----

func (s *Store) Setting(key, def string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// ---- devices ----

// Device is the dashboard view of an agent.
type Device struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Hostname     string           `json:"hostname"`
	OS           string           `json:"os"`
	Arch         string           `json:"arch"`
	Home         string           `json:"home"`
	AgentVersion string           `json:"agentVersion"`
	Tools        []model.ToolInfo `json:"tools"`
	LastSeen     int64            `json:"lastSeen"`
	CreatedAt    int64            `json:"createdAt"`
	Online       bool             `json:"online"`
	SessionCount int              `json:"sessionCount"`
	LastBackup   int64            `json:"lastBackup"`
	BackedUp     int              `json:"backedUp"`
	Stale        int              `json:"stale"`
	AgentBuild   string           `json:"agentBuild,omitempty"` // first 12 hex of the running binary's SHA-256
	Update       string           `json:"update,omitempty"`     // current | available | blocked | manual | none
	UpdateNote   string           `json:"updateNote,omitempty"`
}

func (s *Store) CreateEnrollCode(code string, ttl time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO enroll_codes(code, expires_at) VALUES(?,?)`, code, time.Now().Add(ttl).UnixMilli())
	return err
}

// Enroll consumes a code and creates a device, returning its token.
func (s *Store) Enroll(code, id, token, name, hostname, osName, arch, home string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exp int64
	var used sql.NullString
	if err := tx.QueryRow(`SELECT expires_at, used_by FROM enroll_codes WHERE code=?`, code).Scan(&exp, &used); err != nil {
		return errors.New("unknown enrollment code")
	}
	if used.Valid || exp < now() {
		return errors.New("enrollment code expired or already used")
	}
	if _, err := tx.Exec(`UPDATE enroll_codes SET used_by=? WHERE code=?`, id, code); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO devices(id,name,hostname,os,arch,home,token_hash,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		id, name, hostname, osName, arch, home, hashToken(token), now()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeviceByToken(token string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM devices WHERE token_hash=?`, hashToken(token)).Scan(&id)
	return id, err
}

func (s *Store) UpdateHello(h model.Hello) error {
	tools, _ := json.Marshal(h.Tools)
	_, err := s.db.Exec(`UPDATE devices SET hostname=?, os=?, arch=?, home=?, agent_version=?, tools=?, last_seen=? WHERE id=?`,
		h.Hostname, h.OS, h.Arch, h.Home, h.AgentVersion, string(tools), now(), h.DeviceID)
	return err
}

func (s *Store) Touch(deviceID string) {
	s.db.Exec(`UPDATE devices SET last_seen=? WHERE id=?`, now(), deviceID)
}

func (s *Store) RenameDevice(id, name string) error {
	_, err := s.db.Exec(`UPDATE devices SET name=? WHERE id=?`, name, id)
	return err
}

func (s *Store) DeleteDevice(id string) error {
	_, err := s.db.Exec(`DELETE FROM devices WHERE id=?`, id)
	return err
}

func (s *Store) Devices() ([]Device, error) {
	rows, err := s.db.Query(`
	  SELECT d.id, d.name, COALESCE(d.hostname,''), COALESCE(d.os,''), COALESCE(d.arch,''), COALESCE(d.home,''),
	         COALESCE(d.agent_version,''), d.tools, d.last_seen, d.created_at,
	         (SELECT COUNT(*) FROM sessions x WHERE x.device_id=d.id AND x.present=1),
	         COALESCE((SELECT MAX(created_at) FROM snapshots n WHERE n.device_id=d.id),0)
	  FROM devices d ORDER BY d.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var tools string
		if err := rows.Scan(&d.ID, &d.Name, &d.Hostname, &d.OS, &d.Arch, &d.Home, &d.AgentVersion, &tools, &d.LastSeen, &d.CreatedAt, &d.SessionCount, &d.LastBackup); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(tools), &d.Tools)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) Device(id string) (Device, error) {
	all, err := s.Devices()
	if err != nil {
		return Device{}, err
	}
	for _, d := range all {
		if d.ID == id {
			return d, nil
		}
	}
	return Device{}, sql.ErrNoRows
}

// ---- sessions ----

// ReplaceInventory upserts the device's sessions and marks missing ones.
func (s *Store) ReplaceInventory(deviceID string, list []model.SessionMeta) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := now()
	if _, err := tx.Exec(`UPDATE sessions SET present=0 WHERE device_id=?`, deviceID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO sessions(device_id,tool,session_id,project_path,title,message_count,first_at,last_at,size_bytes,fingerprint,live,present,updated_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?)
	  ON CONFLICT(device_id,tool,session_id) DO UPDATE SET project_path=excluded.project_path, title=excluded.title,
	  message_count=excluded.message_count, first_at=excluded.first_at, last_at=excluded.last_at, size_bytes=excluded.size_bytes,
	  fingerprint=excluded.fingerprint, live=excluded.live, present=1, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, m := range list {
		if _, err := stmt.Exec(deviceID, m.Tool, m.SessionID, m.ProjectPath, m.Title, m.MessageCount, m.FirstAt, m.LastAt, m.SizeBytes, m.Fingerprint, m.Live, t); err != nil {
			return err
		}
	}
	// Sessions gone from the device and never backed up are just forgotten;
	// backed-up ones stay listed as "removed" so they can be restored.
	if _, err := tx.Exec(`DELETE FROM sessions WHERE device_id=? AND present=0 AND NOT EXISTS
	  (SELECT 1 FROM snapshots n WHERE n.device_id=sessions.device_id AND n.tool=sessions.tool AND n.session_id=sessions.session_id)`, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// Session is a dashboard row.
type Session struct {
	DeviceID       string `json:"deviceId"`
	DeviceName     string `json:"deviceName"`
	Tool           string `json:"tool"`
	SessionID      string `json:"sessionId"`
	ProjectPath    string `json:"projectPath"`
	Title          string `json:"title"`
	MessageCount   int    `json:"messageCount"`
	FirstAt        int64  `json:"firstAt"`
	LastAt         int64  `json:"lastAt"`
	SizeBytes      int64  `json:"sizeBytes"`
	Fingerprint    string `json:"fingerprint"`
	Live           bool   `json:"live"`
	Present        bool   `json:"present"`
	LastBackupAt   int64  `json:"lastBackupAt"`
	BackupCurrent  bool   `json:"backupCurrent"`
	SnapshotCount  int    `json:"snapshotCount"`
	LatestSnapshot string `json:"latestSnapshot,omitempty"`
}

// SessionFilter narrows Sessions.
type SessionFilter struct {
	DeviceID string
	Tool     string
	Query    string
}

func (s *Store) Sessions(f SessionFilter) ([]Session, error) {
	q := `
	  SELECT x.device_id, d.name, x.tool, x.session_id, x.project_path, COALESCE(x.title,''), x.message_count,
	         COALESCE(x.first_at,0), COALESCE(x.last_at,0), COALESCE(x.size_bytes,0), COALESCE(x.fingerprint,''), x.live, x.present,
	         COALESCE(n.created_at,0), COALESCE(n.fingerprint,''), COALESCE(n.id,''),
	         (SELECT COUNT(*) FROM snapshots c WHERE c.device_id=x.device_id AND c.tool=x.tool AND c.session_id=x.session_id)
	  FROM sessions x JOIN devices d ON d.id=x.device_id
	  LEFT JOIN snapshots n ON n.id = (SELECT id FROM snapshots m WHERE m.device_id=x.device_id AND m.tool=x.tool AND m.session_id=x.session_id ORDER BY created_at DESC LIMIT 1)
	  WHERE 1=1`
	var args []any
	if f.DeviceID != "" {
		q += ` AND x.device_id=?`
		args = append(args, f.DeviceID)
	}
	if f.Tool != "" {
		q += ` AND x.tool=?`
		args = append(args, f.Tool)
	}
	if f.Query != "" {
		q += ` AND (x.project_path LIKE ? OR x.title LIKE ? OR x.session_id LIKE ?)`
		like := "%" + strings.ReplaceAll(f.Query, "%", "") + "%"
		args = append(args, like, like, like)
	}
	q += ` ORDER BY x.last_at DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		var snapFP string
		if err := rows.Scan(&x.DeviceID, &x.DeviceName, &x.Tool, &x.SessionID, &x.ProjectPath, &x.Title, &x.MessageCount,
			&x.FirstAt, &x.LastAt, &x.SizeBytes, &x.Fingerprint, &x.Live, &x.Present, &x.LastBackupAt, &snapFP, &x.LatestSnapshot, &x.SnapshotCount); err != nil {
			return nil, err
		}
		x.BackupCurrent = x.LastBackupAt > 0 && (snapFP == x.Fingerprint || !x.Present)
		out = append(out, x)
	}
	return out, rows.Err()
}

// ---- snapshots ----

// Snapshot is one stored backup of one session.
type Snapshot struct {
	ID           string `json:"id"`
	DeviceID     string `json:"deviceId"`
	DeviceName   string `json:"deviceName"`
	Tool         string `json:"tool"`
	SessionID    string `json:"sessionId"`
	ProjectPath  string `json:"projectPath"`
	Title        string `json:"title"`
	MessageCount int    `json:"messageCount"`
	SizeBytes    int64  `json:"sizeBytes"`
	BlobSha      string `json:"blobSha"`
	Fingerprint  string `json:"fingerprint"`
	Home         string `json:"home"`
	Reason       string `json:"reason"`
	CreatedAt    int64  `json:"createdAt"`
}

func (s *Store) AddSnapshot(n Snapshot) error {
	_, err := s.db.Exec(`INSERT INTO snapshots(id,device_id,device_name,tool,session_id,project_path,title,message_count,size_bytes,blob_sha,fingerprint,home,reason,created_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, n.ID, n.DeviceID, n.DeviceName, n.Tool, n.SessionID, n.ProjectPath, n.Title, n.MessageCount, n.SizeBytes, n.BlobSha, n.Fingerprint, n.Home, n.Reason, n.CreatedAt)
	return err
}

// LatestSnapshot returns the newest snapshot of a session, if any.
// BlobReferenced reports whether any session, project or environment
// snapshot uses the blob.
func (s *Store) BlobReferenced(sha string) bool {
	var n int
	s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM snapshots WHERE blob_sha=?) + (SELECT COUNT(*) FROM project_snapshots WHERE blob_sha=?) + (SELECT COUNT(*) FROM env_snapshots WHERE blob_sha=?)`, sha, sha, sha).Scan(&n)
	return n > 0
}

// SetSnapshotFingerprint records the fingerprint a re-export saw for an
// unchanged snapshot.
func (s *Store) SetSnapshotFingerprint(id, fp string) {
	s.db.Exec(`UPDATE snapshots SET fingerprint=? WHERE id=?`, fp, id)
}

func (s *Store) LatestSnapshot(deviceID, tool, sessionID string) (Snapshot, bool) {
	list, _ := s.Snapshots(`WHERE device_id=? AND tool=? AND session_id=? ORDER BY created_at DESC LIMIT 1`, deviceID, tool, sessionID)
	if len(list) == 0 {
		return Snapshot{}, false
	}
	return list[0], true
}

func (s *Store) Snapshot(id string) (Snapshot, error) {
	list, err := s.Snapshots(`WHERE id=?`, id)
	if err != nil {
		return Snapshot{}, err
	}
	if len(list) == 0 {
		return Snapshot{}, sql.ErrNoRows
	}
	return list[0], nil
}

func (s *Store) Snapshots(where string, args ...any) ([]Snapshot, error) {
	rows, err := s.db.Query(`SELECT id,device_id,device_name,tool,session_id,project_path,COALESCE(title,''),COALESCE(message_count,0),size_bytes,blob_sha,COALESCE(fingerprint,''),COALESCE(home,''),reason,created_at FROM snapshots `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Snapshot
	for rows.Next() {
		var n Snapshot
		if err := rows.Scan(&n.ID, &n.DeviceID, &n.DeviceName, &n.Tool, &n.SessionID, &n.ProjectPath, &n.Title, &n.MessageCount, &n.SizeBytes, &n.BlobSha, &n.Fingerprint, &n.Home, &n.Reason, &n.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Stats summarises storage for the overview.
type Stats struct {
	Devices       int   `json:"devices"`
	Online        int   `json:"online"`
	Sessions      int   `json:"sessions"`
	Messages      int   `json:"messages"`
	Snapshots     int   `json:"snapshots"`
	StoredBytes   int64 `json:"storedBytes"`
	LogicalBytes  int64 `json:"logicalBytes"`
	LastBackupAt  int64 `json:"lastBackupAt"`
	Unprotected   int   `json:"unprotected"`
	OutOfDate     int   `json:"outOfDate"`
	LiveSessions  int   `json:"liveSessions"`
	ClaudeCount   int   `json:"claudeCount"`
	OpenCodeCount int   `json:"openCodeCount"`
}

func (s *Store) Stats() Stats {
	var st Stats
	s.db.QueryRow(`SELECT COUNT(*) FROM devices`).Scan(&st.Devices)
	s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(message_count),0), COALESCE(SUM(live),0),
	  COALESCE(SUM(tool='claude-code'),0), COALESCE(SUM(tool='opencode'),0) FROM sessions WHERE present=1`).Scan(&st.Sessions, &st.Messages, &st.LiveSessions, &st.ClaudeCount, &st.OpenCodeCount)
	s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes),0), COALESCE(MAX(created_at),0) FROM snapshots`).Scan(&st.Snapshots, &st.LogicalBytes, &st.LastBackupAt)
	s.db.QueryRow(`SELECT COALESCE(SUM(sz),0) FROM (SELECT MAX(size_bytes) sz FROM snapshots GROUP BY blob_sha)`).Scan(&st.StoredBytes)
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions x WHERE present=1 AND NOT EXISTS (SELECT 1 FROM snapshots n WHERE n.device_id=x.device_id AND n.tool=x.tool AND n.session_id=x.session_id)`).Scan(&st.Unprotected)
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions x WHERE present=1 AND EXISTS (SELECT 1 FROM snapshots n WHERE n.device_id=x.device_id AND n.tool=x.tool AND n.session_id=x.session_id)
	  AND x.fingerprint != (SELECT fingerprint FROM snapshots m WHERE m.device_id=x.device_id AND m.tool=x.tool AND m.session_id=x.session_id ORDER BY created_at DESC LIMIT 1)`).Scan(&st.OutOfDate)
	return st
}

// Activity returns backups per day for the last n days (oldest first).
func (s *Store) Activity(days int) []map[string]any {
	start := time.Now().AddDate(0, 0, -days+1).Truncate(24 * time.Hour)
	rows, err := s.db.Query(`SELECT created_at, size_bytes FROM snapshots WHERE created_at >= ?`, start.UnixMilli())
	counts := make([]int, days)
	bytes := make([]int64, days)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var at, sz int64
			rows.Scan(&at, &sz)
			i := int(time.UnixMilli(at).Sub(start).Hours() / 24)
			if i >= 0 && i < days {
				counts[i]++
				bytes[i] += sz
			}
		}
	}
	out := make([]map[string]any, days)
	for i := range out {
		out[i] = map[string]any{"day": start.AddDate(0, 0, i).Format("2006-01-02"), "snapshots": counts[i], "bytes": bytes[i]}
	}
	return out
}

// ---- jobs ----

// Job is a long-running operation shown in the dashboard.
type Job struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"` // queued | running | done | failed | partial
	Title     string          `json:"title"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	Progress  int             `json:"progress"`
	Total     int             `json:"total"`
	Log       []JobLog        `json:"log"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
}

// JobLog is one line of a job's log.
type JobLog struct {
	At    int64  `json:"at"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

func (s *Store) SaveJob(j *Job) error {
	j.UpdatedAt = now()
	logB, _ := json.Marshal(j.Log)
	res := sql.NullString{String: string(j.Result), Valid: len(j.Result) > 0}
	_, err := s.db.Exec(`INSERT INTO jobs(id,kind,status,title,params,result,error,progress,total,log,created_at,updated_at)
	  VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status, result=excluded.result,
	  error=excluded.error, progress=excluded.progress, total=excluded.total, log=excluded.log, updated_at=excluded.updated_at`,
		j.ID, j.Kind, j.Status, j.Title, string(j.Params), res, j.Error, j.Progress, j.Total, string(logB), j.CreatedAt, j.UpdatedAt)
	return err
}

const jobCols = `id,kind,status,title,params,COALESCE(result,''),COALESCE(error,''),progress,total,log,created_at,updated_at`

func scanJob(sc interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var params, result, logS string
	if err := sc.Scan(&j.ID, &j.Kind, &j.Status, &j.Title, &params, &result, &j.Error, &j.Progress, &j.Total, &logS, &j.CreatedAt, &j.UpdatedAt); err != nil {
		return j, err
	}
	j.Params = json.RawMessage(params)
	if result != "" {
		j.Result = json.RawMessage(result)
	}
	json.Unmarshal([]byte(logS), &j.Log)
	return j, nil
}

func (s *Store) Jobs(limit int) ([]Job, error) {
	rows, err := s.db.Query(`SELECT `+jobCols+` FROM jobs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) Job(id string) (Job, error) {
	return scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
}
