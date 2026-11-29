package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/totp"
)

type client struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = "192.0.2.7:5000"
	r.Header.Set("X-Requested-With", "cac")
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	for _, ck := range w.Result().Cookies() {
		if ck.Name == sessionCookie {
			if ck.MaxAge < 0 {
				c.cookie = nil
			} else {
				c.cookie = ck
			}
		}
	}
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func newTestServer(t *testing.T) (*Server, http.Handler) {
	s, err := New(Config{DataDir: t.TempDir(), Username: "alice", Password: "correct horse", Web: fstest.MapFS{"index.html": {Data: []byte("x")}}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, s.routes()
}

func TestLoginFlowWithTOTP(t *testing.T) {
	s, h := newTestServer(t)
	c := &client{t: t, h: h}

	if code, _ := c.do("GET", "/api/overview", nil); code != 401 {
		t.Fatalf("overview without login: %d", code)
	}
	if code, _ := c.do("POST", "/api/login", map[string]string{"username": "bob", "password": "correct horse"}); code != 401 {
		t.Fatalf("wrong username accepted: %d", code)
	}
	if code, _ := c.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse"}); code != 200 {
		t.Fatalf("login: %d", code)
	}
	if code, _ := c.do("GET", "/api/overview", nil); code != 200 {
		t.Fatalf("overview after login: %d", code)
	}

	// Enable TOTP.
	_, setup := c.do("POST", "/api/security/totp/setup", map[string]any{})
	secret, _ := setup["secret"].(string)
	if secret == "" || setup["qr"] == nil {
		t.Fatalf("setup: %v", setup)
	}
	if code, _ := c.do("POST", "/api/security/totp/enable", map[string]string{"code": "000000"}); code != 400 {
		t.Fatalf("bad enable code accepted: %d", code)
	}
	cur, _ := totp.CodeAt(secret, totp.Step(time.Now()))
	code, en := c.do("POST", "/api/security/totp/enable", map[string]string{"code": cur})
	recov, _ := en["recoveryCodes"].([]any)
	if code != 200 || len(recov) != 10 {
		t.Fatalf("enable: %d %v", code, en)
	}

	// New browser: password alone is not enough.
	b := &client{t: t, h: h}
	code, res := b.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse"})
	if code != 401 || res["totpRequired"] != true {
		t.Fatalf("expected totpRequired: %d %v", code, res)
	}
	// The step used to enable is spent; the next step's code must work, and only once.
	next, _ := totp.CodeAt(secret, totp.Step(time.Now())+1)
	if code, _ := b.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse", "code": next}); code != 200 {
		t.Fatalf("totp login: %d", code)
	}
	b2 := &client{t: t, h: h}
	if code, _ := b2.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse", "code": next}); code != 401 {
		t.Fatalf("replayed code accepted: %d", code)
	}
	// Recovery code works once.
	rc := recov[0].(string)
	if code, r := b2.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse", "code": rc}); code != 200 || r["usedRecoveryCode"] != true {
		t.Fatalf("recovery login: %d %v", code, r)
	}
	b3 := &client{t: t, h: h}
	if code, _ := b3.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse", "code": rc}); code != 401 {
		t.Fatalf("recovery code reused: %d", code)
	}

	// Sessions list and revoke others.
	_, sec := c.do("GET", "/api/security", nil)
	if n := len(sec["sessions"].([]any)); n != 3 {
		t.Fatalf("want 3 sessions, got %d", n)
	}
	c.do("POST", "/api/security/sessions/revoke-others", map[string]any{})
	if code, _ := b.do("GET", "/api/overview", nil); code != 401 {
		t.Fatalf("revoked session still works: %d", code)
	}

	// Disable needs password + code.
	if code, _ := c.do("POST", "/api/security/totp/disable", map[string]string{"password": "nope", "code": recov[1].(string)}); code != 403 {
		t.Fatalf("disable with wrong password: %d", code)
	}
	if code, _ := c.do("POST", "/api/security/totp/disable", map[string]string{"password": "correct horse", "code": recov[1].(string)}); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if s.totpSecret() != "" {
		t.Fatal("secret still set")
	}

	// reset-2fa path signs everyone out.
	if err := s.store.ResetTOTP(); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.do("GET", "/api/overview", nil); code != 401 {
		t.Fatalf("session survived reset: %d", code)
	}
}

func TestLoginLockout(t *testing.T) {
	_, h := newTestServer(t)
	c := &client{t: t, h: h}
	for i := 0; i < maxFailsBeforeLock; i++ {
		c.do("POST", "/api/login", map[string]string{"username": "alice", "password": "x"})
	}
	if code, _ := c.do("POST", "/api/login", map[string]string{"username": "alice", "password": "correct horse"}); code != 429 {
		t.Fatalf("expected lockout, got %d", code)
	}
}
