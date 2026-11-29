package server

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type hookRec struct {
	Path, Title, Prio, Auth string
	Body                    string
}

type hookServer struct {
	*httptest.Server
	mu   sync.Mutex
	got  []hookRec
	fail int // answer 500 this many times first
}

func newHookServer(t *testing.T) *hookServer {
	h := &hookServer{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.fail > 0 {
			h.fail--
			w.WriteHeader(500)
			return
		}
		h.got = append(h.got, hookRec{Path: r.URL.Path, Title: r.Header.Get("Title"), Prio: r.Header.Get("Priority"), Auth: r.Header.Get("Authorization"), Body: string(b)})
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hookServer) wait(t *testing.T, n int) []hookRec {
	t.Helper()
	for i := 0; i < 200; i++ {
		h.mu.Lock()
		if len(h.got) >= n {
			out := append([]hookRec(nil), h.got...)
			h.mu.Unlock()
			return out
		}
		h.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d deliveries, got %d", n, len(h.got))
	return nil
}

func (h *hookServer) count() int {
	time.Sleep(80 * time.Millisecond) // let stray goroutines land
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.got)
}

func putAlerts(t *testing.T, s *Server, cfg map[string]any) map[string]any {
	t.Helper()
	code, out := call(t, s.handlePutAlerts, "PUT", cfg)
	if code != 200 {
		t.Fatalf("put alerts: %d %v", code, out)
	}
	return out
}

func TestAlertJobLifecycle(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	s.cfg.PublicURL = "https://cac.example"
	s.alerts.delays = []time.Duration{time.Millisecond}
	h := newHookServer(t)
	h.fail = 1 // the first attempt fails and is retried
	putAlerts(t, s, map[string]any{"channels": []map[string]any{
		{"kind": "ntfy", "enabled": true, "url": h.URL + "/cac-topic", "token": "tk_secret"},
	}, "rules": map[string]any{"jobFailed": true, "resolved": true}})

	j := &Job{ID: "j1", Kind: "offsite", Title: "Off-site copy", Status: "failed", Error: "bucket not found"}
	s.jobs.save(j)
	s.jobs.save(j) // saved again: still one alert
	got := h.wait(t, 1)
	if got[0].Title != "Off-site copy failed" || got[0].Prio != "high" || got[0].Auth != "Bearer tk_secret" ||
		!strings.Contains(got[0].Body, "bucket not found") || !strings.Contains(got[0].Body, "https://cac.example/jobs") {
		t.Fatalf("delivery %+v", got[0])
	}
	if open, _ := s.store.Alerts(true, 10); len(open) != 1 {
		t.Fatalf("open alerts %+v", open)
	}
	// Failing again while open: no second notification.
	s.jobs.save(&Job{ID: "j2", Kind: "offsite", Title: "Off-site copy", Status: "failed", Error: "again"})
	if n := h.count(); n != 1 {
		t.Fatalf("repeat failure notified again: %d", n)
	}
	// A backup that only skipped offline devices is not a failure.
	s.jobs.save(&Job{ID: "j3", Kind: "backup", Title: "Backup", Status: "partial", Result: json.RawMessage(`{"failed":0,"offline":2}`)})
	if open, _ := s.store.Alerts(true, 10); len(open) != 1 {
		t.Fatalf("offline-only backup raised an alert: %+v", open)
	}
	// Success resolves it and says so.
	s.jobs.save(&Job{ID: "j4", Kind: "offsite", Title: "Off-site copy", Status: "done"})
	got = h.wait(t, 2)
	if !strings.HasPrefix(got[1].Title, "Resolved: Off-site copy is working again") || got[1].Prio != "low" {
		t.Fatalf("resolved %+v", got[1])
	}
	if open, _ := s.store.Alerts(true, 10); len(open) != 0 {
		t.Fatal("still open")
	}
	if st := s.alerts.statuses(); len(st) != 1 {
		t.Fatalf("status %+v", st)
	} else {
		for _, v := range st {
			if v.LastSentAt == 0 || v.LastError != "" {
				t.Fatalf("status %+v", v)
			}
		}
	}

	// Secrets never go back to the browser.
	b, _ := json.Marshal(s.alertsView())
	for _, leak := range []string{"tk_secret", "cac-topic"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("view leaks %q: %s", leak, b)
		}
	}
}

func TestAlertDeviceOfflineAndDismiss(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	h := newHookServer(t)
	putAlerts(t, s, map[string]any{"channels": []map[string]any{{"kind": "webhook", "enabled": true, "url": h.URL + "/hook"}},
		"rules": map[string]any{"deviceOffline": true, "offlineHours": 2, "resolved": true}})
	old := time.Now().Add(-3 * time.Hour).UnixMilli()
	s.store.db.Exec(`INSERT INTO devices(id,name,token_hash,last_seen,created_at) VALUES('d1','mac-mini','x',?,?)`, old, old)

	s.alerts.check()
	s.alerts.check()
	got := h.wait(t, 1)
	var p map[string]any
	json.Unmarshal([]byte(got[0].Body), &p)
	if p["state"] != "firing" || p["kind"] != "device" || !strings.Contains(p["title"].(string), "mac-mini has been offline for 2 hours") {
		t.Fatalf("webhook %v", p)
	}
	open, _ := s.store.Alerts(true, 10)
	if len(open) != 1 {
		t.Fatalf("open %+v", open)
	}

	// Dismissed: quiet while the device stays offline.
	if code, _ := call(t, func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", open[0].ID)
		s.handleDismissAlert(w, r)
	}, "POST", nil); code != 200 {
		t.Fatal("dismiss")
	}
	s.alerts.check()
	if n := h.count(); n != 1 {
		t.Fatalf("dismissed alert came back: %d deliveries", n)
	}
	if open, _ := s.store.Alerts(true, 10); len(open) != 0 {
		t.Fatalf("dismissed alert reopened: %+v", open)
	}
	// It comes back online, then goes quiet again: alerts again.
	s.store.db.Exec(`UPDATE devices SET last_seen=? WHERE id='d1'`, now())
	s.alerts.check()
	s.store.db.Exec(`UPDATE devices SET last_seen=? WHERE id='d1'`, old)
	s.alerts.check()
	got = h.wait(t, 2)
	json.Unmarshal([]byte(got[1].Body), &p)
	if p["state"] != "firing" {
		t.Fatalf("second outage %v", p)
	}
	// Back online: resolved notification.
	s.store.db.Exec(`UPDATE devices SET last_seen=? WHERE id='d1'`, now())
	s.alerts.check()
	got = h.wait(t, 3)
	json.Unmarshal([]byte(got[2].Body), &p)
	if p["state"] != "resolved" || p["title"] != "mac-mini is back online" {
		t.Fatalf("resolved %v", p)
	}
	// Turning the rule off closes open alerts silently.
	s.store.db.Exec(`UPDATE devices SET last_seen=? WHERE id='d1'`, old)
	s.alerts.check()
	h.wait(t, 4)
	putAlerts(t, s, map[string]any{"channels": []map[string]any{}, "rules": map[string]any{"deviceOffline": false}})
	s.alerts.check()
	if open, _ := s.store.Alerts(true, 10); len(open) != 0 {
		t.Fatalf("rule off left %+v", open)
	}
}

func TestAlertSecretsMerge(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	out := putAlerts(t, s, map[string]any{"channels": []map[string]any{
		{"kind": "email", "enabled": true, "host": "smtp.example.com", "username": "me", "password": "hunter2-pass", "from": "cac@example.com", "to": "me@example.com"},
		{"kind": "discord", "enabled": true, "url": "https://discord.com/api/webhooks/1/abcSECRET"},
	}})
	chs := out["channels"].([]any)
	mail := chs[0].(map[string]any)
	if mail["hasPassword"] != true || mail["password"] != nil || mail["port"] != float64(587) || chs[1].(map[string]any)["urlHint"] != "discord.com/…" {
		t.Fatalf("view %v", chs)
	}
	id := mail["id"].(string)
	// Saved again with blank secrets: kept.
	putAlerts(t, s, map[string]any{"channels": []map[string]any{
		{"id": id, "kind": "email", "enabled": true, "host": "smtp.example.com", "username": "me", "from": "cac@example.com", "to": "me@example.com"},
		{"id": chs[1].(map[string]any)["id"], "kind": "discord", "enabled": true},
	}})
	c := s.alertConfig()
	if c.Channels[0].Password != "hunter2-pass" || c.Channels[1].URL != "https://discord.com/api/webhooks/1/abcSECRET" {
		t.Fatalf("secrets lost: %+v", c.Channels)
	}
	// Pointed at another server: the saved password does not follow.
	putAlerts(t, s, map[string]any{"channels": []map[string]any{
		{"id": id, "kind": "email", "enabled": true, "host": "evil.example.net", "username": "me", "from": "cac@example.com", "to": "me@example.com"},
	}})
	if p := s.alertConfig().Channels[0].Password; p != "" {
		t.Fatal("password followed a changed host")
	}
	// Bad input is refused with a readable message.
	for _, bad := range []map[string]any{
		{"kind": "ntfy", "url": "https://ntfy.sh/"},
		{"kind": "webhook", "url": "file:///etc/passwd"},
		{"kind": "telegram", "token": "123:../../x", "chatId": "1"},
		{"kind": "email", "host": "smtp.x.com", "from": "nope", "to": "a@b.c"},
		{"kind": "pager"},
	} {
		if code, _ := call(t, s.handlePutAlerts, "PUT", map[string]any{"channels": []map[string]any{bad}}); code != 400 {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestAlertSendersDontLeakURLs(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	h := newHookServer(t)
	telegramAPI = h.URL
	defer func() { telegramAPI = "https://api.telegram.org" }()
	m := alertMsg{Alert: Alert{Title: "Backup failed\r\nBcc: x@evil", Body: "details", Severity: "error"}}
	for _, ch := range []AlertChannel{
		{Kind: "discord", URL: h.URL + "/api/webhooks/1/tok"},
		{Kind: "slack", URL: h.URL + "/services/T/B/x"},
		{Kind: "telegram", Token: "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ", ChatID: "42"},
	} {
		if err := s.alerts.deliverTo(ch, m); err != nil {
			t.Fatalf("%s: %v", ch.Kind, err)
		}
	}
	got := h.wait(t, 3)
	if got[2].Path != "/bot123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ/sendMessage" || !strings.Contains(got[2].Body, `"chat_id":"42"`) {
		t.Fatalf("telegram %+v", got[2])
	}
	if !strings.Contains(got[0].Body, `"parse":[]`) || strings.Contains(got[0].Body, `\r`) {
		t.Fatalf("discord %s", got[0].Body)
	}
	err := s.alerts.deliverTo(AlertChannel{Kind: "discord", URL: "http://127.0.0.1:1/api/webhooks/9/SECRETTOKEN"}, m)
	if err == nil || strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("error leaks the URL: %v", err)
	}
}

// A tiny SMTP server: enough of RFC 5321 to accept one message.
func fakeSMTP(t *testing.T) (addr string, msgs chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	msgs = make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				w := func(s string) { io.WriteString(c, s+"\r\n") }
				w("220 fake ESMTP")
				var data strings.Builder
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(cmd, "EHLO"):
						w("250-fake\r\n250 8BITMIME")
					case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
						data.WriteString(strings.TrimSpace(line) + "\n")
						w("250 ok")
					case cmd == "DATA":
						w("354 go")
						for {
							l, err := r.ReadString('\n')
							if err != nil {
								return
							}
							if l == ".\r\n" {
								break
							}
							data.WriteString(l)
						}
						msgs <- data.String()
						w("250 queued")
					case cmd == "QUIT":
						w("221 bye")
						return
					default:
						w("250 ok")
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String(), msgs
}

func TestAlertEmail(t *testing.T) {
	s := newOffsiteServer(t, t.TempDir())
	addr, msgs := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	var p int
	json.Unmarshal([]byte(port), &p)
	ch := AlertChannel{Kind: "email", Host: host, Port: p, Security: "none", From: "CAC <cac@example.com>", To: "me@example.com, you@example.com"}
	m := alertMsg{Alert: Alert{Title: "Backup failed\r\nBcc: spy@evil.example", Body: "Disk is full.\n.\nend", Severity: "error"}}
	if err := s.alerts.deliverTo(ch, m); err != nil {
		t.Fatal(err)
	}
	got := <-msgs
	for _, want := range []string{"RCPT TO:<me@example.com>", "RCPT TO:<you@example.com>", "Subject: [CodingAgentCenter] Backup failed  Bcc: spy@evil.example", "Disk is full."} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "\nBcc:") {
		t.Fatal("header injection")
	}
	// A password is never sent in the clear.
	ch.Username, ch.Password = "me", "pw"
	if err := s.alerts.deliverTo(ch, m); err == nil || !strings.Contains(err.Error(), "unencrypted") {
		t.Fatalf("plaintext auth: %v", err)
	}
	// STARTTLS required but not offered.
	ch.Security, ch.Username = "starttls", ""
	if err := s.alerts.deliverTo(ch, m); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("starttls: %v", err)
	}
}
