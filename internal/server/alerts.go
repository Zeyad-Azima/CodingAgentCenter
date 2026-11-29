package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
)

// Alerts tell the user when something needs attention: a job failed, a
// device went quiet, changes sit unbacked-up, or the backup disk fills up.
// Each problem has a stable key, so it is announced once when it starts and
// once when it is fixed, never every minute in between.

const alertsSchema = `
CREATE TABLE IF NOT EXISTS alerts (
  id TEXT PRIMARY KEY, key TEXT NOT NULL, kind TEXT NOT NULL, severity TEXT NOT NULL,
  title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', link TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, resolved_at INTEGER NOT NULL DEFAULT 0, resolved_by TEXT NOT NULL DEFAULT '',
  muted INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS alerts_key ON alerts(key, resolved_at);
`

// Alert is one problem, open or resolved.
type Alert struct {
	ID         string `json:"id"`
	Key        string `json:"key"`
	Kind       string `json:"kind"`     // job | device | backup | disk
	Severity   string `json:"severity"` // error | warning
	Title      string `json:"title"`
	Body       string `json:"body"`
	Link       string `json:"link"` // dashboard path, e.g. /jobs
	CreatedAt  int64  `json:"createdAt"`
	ResolvedAt int64  `json:"resolvedAt"`
	ResolvedBy string `json:"resolvedBy,omitempty"` // fixed | dismissed | rule off
}

// AlertRules choose what is worth a notification.
type AlertRules struct {
	JobFailed     bool `json:"jobFailed"`
	DeviceOffline bool `json:"deviceOffline"`
	OfflineHours  int  `json:"offlineHours"`
	BackupStale   bool `json:"backupStale"`
	StaleHours    int  `json:"staleHours"`
	DiskLow       bool `json:"diskLow"`
	DiskPercent   int  `json:"diskPercent"`
	Resolved      bool `json:"resolved"` // also say when a problem is fixed
}

// AlertChannel is one place notifications go. Fields marked secret are never
// sent back to the browser.
type AlertChannel struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // ntfy | discord | slack | telegram | webhook | email
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`

	URL    string `json:"url,omitempty"`   // secret: ntfy topic, Discord/Slack/webhook URL
	Token  string `json:"token,omitempty"` // secret: ntfy access token, Telegram bot token
	ChatID string `json:"chatId,omitempty"`

	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Security string `json:"security,omitempty"` // starttls | tls | none
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"` // secret
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
}

// AlertConfig is stored as one setting.
type AlertConfig struct {
	Channels []AlertChannel `json:"channels"`
	Rules    AlertRules     `json:"rules"`
}

type channelStatus struct {
	LastSentAt int64  `json:"lastSentAt,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	LastErrAt  int64  `json:"lastErrorAt,omitempty"`
}

func defaultRules() AlertRules {
	return AlertRules{JobFailed: true, DeviceOffline: true, OfflineHours: 24, BackupStale: true, StaleHours: 48, DiskLow: true, DiskPercent: 10, Resolved: true}
}

func (r *AlertRules) clamp() {
	clampInt := func(v *int, lo, hi, def int) {
		if *v == 0 {
			*v = def
		}
		*v = max(lo, min(hi, *v))
	}
	clampInt(&r.OfflineHours, 1, 24*30, 24)
	clampInt(&r.StaleHours, 1, 24*30, 48)
	clampInt(&r.DiskPercent, 1, 50, 10)
}

func (s *Server) alertConfig() AlertConfig {
	c := AlertConfig{Rules: defaultRules()}
	if v := s.store.Setting("alerts.config", ""); v != "" {
		json.Unmarshal([]byte(v), &c)
	}
	if c.Channels == nil {
		c.Channels = []AlertChannel{}
	}
	c.Rules.clamp()
	return c
}

// ---------- validation ----------

var (
	tgTokenRe  = regexp.MustCompile(`^[0-9]{3,15}:[A-Za-z0-9_-]{20,80}$`)
	tgChatRe   = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{4,64})$`)
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
)

var alertKinds = map[string]string{"ntfy": "ntfy", "discord": "Discord", "slack": "Slack", "telegram": "Telegram", "webhook": "Webhook", "email": "Email"}

func checkHTTPURL(raw, what string) error {
	if raw == "" {
		return fmt.Errorf("enter the %s", what)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("the %s must be an http:// or https:// address", what)
	}
	return nil
}

func (c *AlertChannel) validate() error {
	label, ok := alertKinds[c.Kind]
	if !ok {
		return fmt.Errorf("unknown channel kind %q", c.Kind)
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = label
	}
	if len(c.Name) > 60 {
		return errors.New("name is too long")
	}
	switch c.Kind {
	case "ntfy":
		if err := checkHTTPURL(c.URL, "topic URL"); err != nil {
			return err
		}
		if u, _ := url.Parse(c.URL); strings.Trim(u.Path, "/") == "" {
			return errors.New("the topic URL needs a topic, like https://ntfy.sh/my-topic")
		}
	case "discord", "slack", "webhook":
		if err := checkHTTPURL(c.URL, "webhook URL"); err != nil {
			return err
		}
	case "telegram":
		if !tgTokenRe.MatchString(c.Token) {
			return errors.New("the bot token looks like 123456789:ABC… (from @BotFather)")
		}
		if !tgChatRe.MatchString(c.ChatID) {
			return errors.New("the chat ID is a number (or @channelname)")
		}
	case "email":
		if !hostnameRe.MatchString(c.Host) {
			return errors.New("enter the SMTP server's host name")
		}
		switch c.Security {
		case "":
			c.Security = "starttls"
		case "starttls", "tls", "none":
		default:
			return errors.New("security must be starttls, tls or none")
		}
		if c.Port == 0 {
			c.Port = map[string]int{"starttls": 587, "tls": 465, "none": 25}[c.Security]
		}
		if c.Port < 1 || c.Port > 65535 {
			return errors.New("port must be between 1 and 65535")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return errors.New("the From address isn't a valid email address")
		}
		if _, err := mail.ParseAddressList(c.To); err != nil || strings.TrimSpace(c.To) == "" {
			return errors.New("the To address isn't a valid email address (separate several with commas)")
		}
		if strings.ContainsAny(c.Username+c.Password, "\r\n") {
			return errors.New("invalid username or password")
		}
	}
	return nil
}

// mergeSecrets fills secrets the browser left blank from the stored channel,
// but only where the destination they unlock is unchanged, so a stolen
// dashboard session can't redirect a saved password to another server.
func mergeSecrets(in AlertChannel, old []AlertChannel) AlertChannel {
	for _, o := range old {
		if o.ID != in.ID || o.Kind != in.Kind {
			continue
		}
		if in.URL == "" {
			in.URL = o.URL
		}
		if in.Token == "" && (in.Kind == "telegram" || in.URL == o.URL) {
			in.Token = o.Token
		}
		if in.Password == "" && in.Host == o.Host && in.Username == o.Username {
			in.Password = o.Password
		}
	}
	return in
}

// ---------- browser view ----------

type alertChannelView struct {
	AlertChannel
	URLHint     string `json:"urlHint,omitempty"`
	HasToken    bool   `json:"hasToken"`
	HasPassword bool   `json:"hasPassword"`
	channelStatus
}

func urlHint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host + "/…"
}

func (s *Server) alertsView() map[string]any {
	c := s.alertConfig()
	st := s.alerts.statuses()
	views := []alertChannelView{}
	for _, ch := range c.Channels {
		v := alertChannelView{AlertChannel: ch, URLHint: urlHint(ch.URL), HasToken: ch.Token != "", HasPassword: ch.Password != "", channelStatus: st[ch.ID]}
		v.URL, v.Token, v.Password = "", "", ""
		views = append(views, v)
	}
	active, _ := s.store.Alerts(true, 50)
	recent, _ := s.store.Alerts(false, 30)
	return map[string]any{"channels": views, "rules": c.Rules, "active": active, "recent": recent}
}

// ---------- store ----------

func scanAlerts(rows interface {
	Next() bool
	Scan(...any) error
}) []Alert {
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if rows.Scan(&a.ID, &a.Key, &a.Kind, &a.Severity, &a.Title, &a.Body, &a.Link, &a.CreatedAt, &a.ResolvedAt, &a.ResolvedBy) == nil {
			out = append(out, a)
		}
	}
	return out
}

const alertCols = `id, key, kind, severity, title, body, link, created_at, resolved_at, resolved_by`

// Alerts lists open alerts (open=true) or every alert, newest first.
func (s *Store) Alerts(open bool, limit int) ([]Alert, error) {
	q := `SELECT ` + alertCols + ` FROM alerts`
	if open {
		q += ` WHERE resolved_at=0`
	}
	rows, err := s.db.Query(q+` ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return []Alert{}, err
	}
	defer rows.Close()
	return scanAlerts(rows), nil
}

func (s *Store) openAlert(key string) (Alert, bool) {
	rows, err := s.db.Query(`SELECT `+alertCols+` FROM alerts WHERE key=? AND resolved_at=0 LIMIT 1`, key)
	if err != nil {
		return Alert{}, false
	}
	defer rows.Close()
	l := scanAlerts(rows)
	if len(l) == 0 {
		return Alert{}, false
	}
	return l[0], true
}

// ---------- engine ----------

type alertMsg struct {
	Alert
	Resolved bool
	Test     bool
}

type alerter struct {
	s      *Server
	mu     sync.Mutex // serialises raise and resolve
	client *http.Client
	delays []time.Duration // retry schedule for a failed delivery
	send   func(AlertChannel, alertMsg) error

	stMu   sync.Mutex
	status map[string]channelStatus
	seen   map[string]string // job id -> status already handled
}

func newAlerter(s *Server) *alerter {
	a := &alerter{s: s, client: &http.Client{Timeout: 20 * time.Second}, delays: []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}, seen: map[string]string{}}
	a.send = a.deliverTo
	a.status = map[string]channelStatus{}
	if v := s.store.Setting("alerts.status", ""); v != "" {
		json.Unmarshal([]byte(v), &a.status)
	}
	return a
}

func (a *alerter) statuses() map[string]channelStatus {
	a.stMu.Lock()
	defer a.stMu.Unlock()
	out := make(map[string]channelStatus, len(a.status))
	for k, v := range a.status {
		out[k] = v
	}
	return out
}

func (a *alerter) record(id string, err error) {
	a.stMu.Lock()
	st := a.status[id]
	if err == nil {
		st.LastSentAt, st.LastError, st.LastErrAt = now(), "", 0
	} else {
		st.LastError, st.LastErrAt = err.Error(), now()
	}
	a.status[id] = st
	b, _ := json.Marshal(a.status)
	a.stMu.Unlock()
	a.s.store.SetSetting("alerts.status", string(b))
	a.s.events.Publish(Event{Type: "alerts"})
}

// raise opens an alert for key unless one is already open.
func (a *alerter) raise(al Alert) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, open := a.s.store.openAlert(al.Key); open {
		return
	}
	var muted int
	a.s.store.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE key=? AND muted=1`, al.Key).Scan(&muted)
	if muted > 0 { // dismissed while the problem lasts
		return
	}
	al.ID, al.CreatedAt = ids.Token(8), now()
	if _, err := a.s.store.db.Exec(`INSERT INTO alerts(`+alertCols+`) VALUES(?,?,?,?,?,?,?,?,0,'')`,
		al.ID, al.Key, al.Kind, al.Severity, al.Title, al.Body, al.Link, al.CreatedAt); err != nil {
		a.s.log.Warn("alert", "err", err)
		return
	}
	a.s.log.Info("alert", "key", al.Key, "title", al.Title)
	a.s.events.Publish(Event{Type: "alerts"})
	a.broadcast(alertMsg{Alert: al})
}

// resolve closes the open alert for key. When fixed is set and the user asked
// for it, a "resolved" notification goes out with title and body.
func (a *alerter) resolve(key, by, title, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	al, open := a.s.store.openAlert(key)
	if !open {
		return
	}
	a.s.store.db.Exec(`UPDATE alerts SET resolved_at=?, resolved_by=? WHERE id=?`, now(), by, al.ID)
	a.s.events.Publish(Event{Type: "alerts"})
	if by == "fixed" && a.s.alertConfig().Rules.Resolved {
		al.Title, al.Body = title, body
		a.broadcast(alertMsg{Alert: al, Resolved: true})
	}
}

func (a *alerter) broadcast(m alertMsg) {
	for _, ch := range a.s.alertConfig().Channels {
		if ch.Enabled {
			go a.deliver(ch, m)
		}
	}
}

// deliver sends one message to one channel, retrying a few times.
func (a *alerter) deliver(ch AlertChannel, m alertMsg) {
	var err error
	for i := 0; ; i++ {
		if err = a.send(ch, m); err == nil || i >= len(a.delays) {
			break
		}
		time.Sleep(a.delays[i])
	}
	if err != nil {
		a.s.log.Warn("alert delivery failed", "channel", ch.Name, "err", err)
	}
	a.record(ch.ID, err)
}

var jobLabels = map[string]string{
	"backup": "Backup", "restore": "Restore", "copy": "Copy", "move": "Move", "prune": "Cleanup",
	"offsite": "Off-site copy", "offsite-restore": "Bringing back from off-site", "agent-update": "Agent update", "project-restore": "Folder restore",
	"env-backup": "Environment backup", "env-restore": "Environment restore",
}

// jobFinished is called whenever a job is saved; it acts once per outcome.
func (a *alerter) jobFinished(j *Job) {
	if j.Status != "done" && j.Status != "failed" && j.Status != "partial" {
		return
	}
	a.stMu.Lock()
	if a.seen[j.ID] == j.Status {
		a.stMu.Unlock()
		return
	}
	if len(a.seen) > 500 {
		a.seen = map[string]string{}
	}
	a.seen[j.ID] = j.Status
	a.stMu.Unlock()

	label := jobLabels[j.Kind]
	if label == "" {
		label = "Job"
	}
	failed := j.Status == "failed" || j.Status == "partial"
	if j.Kind == "backup" && j.Status == "partial" {
		// Sessions on offline devices are not a backup failure; the
		// device-offline alert covers them.
		var res struct{ Failed int }
		json.Unmarshal(j.Result, &res)
		failed = res.Failed > 0
	}
	key := "job:" + j.Kind
	if !failed {
		a.resolve(key, "fixed", label+" is working again", j.Title+" finished without errors.")
		return
	}
	if !a.s.alertConfig().Rules.JobFailed {
		return
	}
	sev, verb := "error", "failed"
	if j.Status == "partial" {
		sev, verb = "warning", "partly failed"
	}
	// The reason first: it is what a phone notification preview shows.
	body := jobError(j)
	if body == "" {
		body = j.Title
	} else if j.Title != label {
		body += "\n\n" + j.Title
	}
	a.raise(Alert{Key: key, Kind: "job", Severity: sev, Title: label + " " + verb, Body: body, Link: "/jobs"})
}

// jobError picks the most useful error text from a job.
func jobError(j *Job) string {
	if j.Error != "" {
		return j.Error
	}
	var errs []string
	for _, l := range j.Log {
		if l.Level == "error" || l.Level == "warn" {
			errs = append(errs, l.Msg)
		}
	}
	if len(errs) > 3 {
		errs = append(errs[:3], fmt.Sprintf("and %d more", len(errs)-3))
	}
	return strings.Join(errs, "\n")
}

// check re-evaluates the conditions that are states rather than events.
func (a *alerter) check() {
	rules := a.s.alertConfig().Rules
	t := time.Now()
	want := map[string]Alert{}

	devs := a.s.devicesWithState()
	names := map[string]string{}
	for _, d := range devs {
		names["device:"+d.ID] = d.Name
		if rules.DeviceOffline && !d.Online && d.LastSeen > 0 && t.Sub(time.UnixMilli(d.LastSeen)) > time.Duration(rules.OfflineHours)*time.Hour {
			want["device:"+d.ID] = Alert{Key: "device:" + d.ID, Kind: "device", Severity: "warning",
				Title: d.Name + " has been offline for " + hoursText(rules.OfflineHours),
				Body:  "Last seen " + t.Sub(time.UnixMilli(d.LastSeen)).Round(time.Hour).String() + " ago. Its sessions can't be backed up until the agent reconnects.",
				Link:  "/devices"}
		}
	}

	if rules.BackupStale {
		online := map[string]bool{}
		for _, d := range devs {
			online[d.ID] = d.Online
		}
		sessions, _ := a.s.store.Sessions(SessionFilter{})
		n := 0
		for _, x := range sessions {
			if x.Present && !x.BackupCurrent && online[x.DeviceID] && t.Sub(time.UnixMilli(x.LastAt)) > time.Duration(rules.StaleHours)*time.Hour {
				n++
			}
		}
		if n > 0 {
			want["backup"] = Alert{Key: "backup", Kind: "backup", Severity: "warning",
				Title: plural(n, "session has", "sessions have") + " gone unbacked-up for over " + hoursText(rules.StaleHours),
				Body:  "The devices are online, but these changes still aren't in a backup. Check that scheduled backups are on and the last backup jobs succeeded.",
				Link:  "/sessions"}
		}
	}

	if rules.DiskLow {
		if total, free, ok := diskSpace(a.s.cfg.DataDir); ok && total > 0 {
			pct := float64(free) * 100 / float64(total)
			if pct < float64(rules.DiskPercent) {
				sev := "warning"
				if pct < 2 {
					sev = "error"
				}
				want["disk"] = Alert{Key: "disk", Kind: "disk", Severity: sev, Title: "Backup disk is almost full",
					Body: fmt.Sprintf("%s free of %s (%.1f%%). New backups will fail when it runs out. Turn on cleanup on the Backups page or free some space.", human(int64(free)), human(int64(total)), pct),
					Link: "/backups"}
			}
		}
	}

	for _, al := range want {
		a.raise(al)
	}
	// A dismissed problem stays quiet until it clears; after that it may alert again.
	if rows, err := a.s.store.db.Query(`SELECT DISTINCT key FROM alerts WHERE muted=1`); err == nil {
		var clear []string
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				if _, still := want[k]; !still {
					clear = append(clear, k)
				}
			}
		}
		rows.Close()
		for _, k := range clear {
			a.s.store.db.Exec(`UPDATE alerts SET muted=0 WHERE key=?`, k)
		}
	}
	open, _ := a.s.store.Alerts(true, 200)
	for _, al := range open {
		if al.Kind == "job" {
			continue
		}
		if _, still := want[al.Key]; still {
			continue
		}
		switch {
		case al.Kind == "device" && names[al.Key] == "":
			a.resolve(al.Key, "device removed", "", "")
		case al.Kind == "device" && !rules.DeviceOffline, al.Kind == "backup" && !rules.BackupStale, al.Kind == "disk" && !rules.DiskLow:
			a.resolve(al.Key, "rule off", "", "")
		case al.Kind == "device":
			a.resolve(al.Key, "fixed", names[al.Key]+" is back online", "The agent reconnected and backups can resume.")
		case al.Kind == "backup":
			a.resolve(al.Key, "fixed", "Backups have caught up", "Every session on an online device is backed up again.")
		case al.Kind == "disk":
			a.resolve(al.Key, "fixed", "Backup disk has space again", "Free space is back above "+fmt.Sprint(rules.DiskPercent)+"%.")
		default:
			a.resolve(al.Key, "fixed", "Resolved: "+al.Title, "")
		}
	}

	// Keep the history short.
	a.s.store.db.Exec(`DELETE FROM alerts WHERE resolved_at>0 AND resolved_at<?`, t.AddDate(0, 0, -90).UnixMilli())
}

func hoursText(h int) string {
	if h%24 == 0 {
		return plural(h/24, "day", "days")
	}
	return plural(h, "hour", "hours")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ---------- handlers ----------

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.alertsView())
}

func (s *Server) handlePutAlerts(w http.ResponseWriter, r *http.Request) {
	var in AlertConfig
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(in.Channels) > 20 {
		writeErr(w, 400, errors.New("too many channels"))
		return
	}
	old := s.alertConfig()
	seen := map[string]bool{}
	for i, ch := range in.Channels {
		if ch.ID == "" || seen[ch.ID] {
			ch.ID = ids.Token(6)
		}
		seen[ch.ID] = true
		ch = mergeSecrets(ch, old.Channels)
		if err := ch.validate(); err != nil {
			writeErr(w, 400, fmt.Errorf("%s: %w", alertKinds[ch.Kind]+" "+ch.Name, err))
			return
		}
		in.Channels[i] = ch
	}
	in.Rules.clamp()
	if in.Channels == nil {
		in.Channels = []AlertChannel{}
	}
	b, _ := json.Marshal(in)
	if err := s.store.SetSetting("alerts.config", string(b)); err != nil {
		writeErr(w, 500, err)
		return
	}
	go s.alerts.check()
	writeJSON(w, 200, s.alertsView())
}

// handleTestAlert sends a test message through one channel, saved or not.
func (s *Server) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	var ch AlertChannel
	if err := readJSON(r, &ch); err != nil {
		writeErr(w, 400, err)
		return
	}
	ch = mergeSecrets(ch, s.alertConfig().Channels)
	if err := ch.validate(); err != nil {
		writeErr(w, 400, err)
		return
	}
	m := alertMsg{Test: true, Alert: Alert{Kind: "test", Severity: "warning", Title: "Test notification",
		Body: "Alerts from CodingAgentCenter will arrive here.", Link: "/settings", CreatedAt: now()}}
	if err := s.alerts.send(ch, m); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleDismissAlert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var key string
	if err := s.store.db.QueryRow(`SELECT key FROM alerts WHERE id=? AND resolved_at=0`, id).Scan(&key); err != nil {
		writeErr(w, 404, errors.New("no such open alert"))
		return
	}
	s.alerts.resolve(key, "dismissed", "", "")
	if !strings.HasPrefix(key, "job:") {
		s.store.db.Exec(`UPDATE alerts SET muted=1 WHERE id=?`, id)
	}
	writeJSON(w, 200, s.alertsView())
}
