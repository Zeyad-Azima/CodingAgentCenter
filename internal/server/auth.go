package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/qr"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/totp"
)

// Dashboard authentication: username + password (from the environment), optional
// TOTP second factor with one-time recovery codes, and server-side sessions that
// survive restarts and can be revoked.

const (
	sessionCookie = "cac_session"
	sessionTTL    = 30 * 24 * time.Hour
	totpIssuer    = "CodingAgentCenter"

	keyTOTPSecret   = "totp.secret"
	keyTOTPLastStep = "totp.lastStep"
	keyTOTPRecovery = "totp.recovery"

	maxFailsBeforeLock = 5
)

type failRecord struct {
	count int
	until time.Time
}

type authState struct {
	mu      sync.Mutex
	fails   map[string]*failRecord
	pending struct {
		secret  string
		expires time.Time
	}
	totpMu sync.Mutex // serialises code checks (replay protection, recovery use)
}

// ---------- sessions (store) ----------

type WebSession struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
	ExpiresAt int64  `json:"expiresAt"`
	IP        string `json:"ip"`
	UserAgent string `json:"userAgent"`
	Current   bool   `json:"current"`
}

func (st *Store) CreateWebSession(token, ip, ua string) (string, error) {
	id := ids.Token(8)
	t := now()
	_, err := st.db.Exec(`INSERT INTO web_sessions(id,token_hash,created_at,last_seen,expires_at,ip,user_agent) VALUES(?,?,?,?,?,?,?)`,
		id, hashToken(token), t, t, t+sessionTTL.Milliseconds(), ip, truncate(ua, 300))
	return id, err
}

// WebSessionByToken returns the session id for a valid token and refreshes last_seen.
func (st *Store) WebSessionByToken(token string) (string, bool) {
	var id string
	var exp, seen int64
	if err := st.db.QueryRow(`SELECT id, expires_at, last_seen FROM web_sessions WHERE token_hash=?`, hashToken(token)).Scan(&id, &exp, &seen); err != nil {
		return "", false
	}
	t := now()
	if t > exp {
		st.db.Exec(`DELETE FROM web_sessions WHERE id=?`, id)
		return "", false
	}
	if t-seen > 60_000 {
		st.db.Exec(`UPDATE web_sessions SET last_seen=? WHERE id=?`, t, id)
	}
	return id, true
}

func (st *Store) WebSessions() ([]WebSession, error) {
	st.db.Exec(`DELETE FROM web_sessions WHERE expires_at < ?`, now())
	rows, err := st.db.Query(`SELECT id, created_at, last_seen, expires_at, COALESCE(ip,''), COALESCE(user_agent,'') FROM web_sessions ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebSession{}
	for rows.Next() {
		var w WebSession
		if err := rows.Scan(&w.ID, &w.CreatedAt, &w.LastSeen, &w.ExpiresAt, &w.IP, &w.UserAgent); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (st *Store) DeleteWebSession(id string) error {
	_, err := st.db.Exec(`DELETE FROM web_sessions WHERE id=?`, id)
	return err
}

func (st *Store) DeleteWebSessionsExcept(keep string) (int64, error) {
	res, err := st.db.Exec(`DELETE FROM web_sessions WHERE id<>?`, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ResetTOTP turns off two-factor sign-in and signs out every browser.
// Used by `cac-server reset-2fa` when the authenticator is lost.
func (st *Store) ResetTOTP() error {
	if _, err := st.db.Exec(`DELETE FROM settings WHERE key IN (?,?,?)`, keyTOTPSecret, keyTOTPLastStep, keyTOTPRecovery); err != nil {
		return err
	}
	_, err := st.db.Exec(`DELETE FROM web_sessions`)
	return err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ---------- request helpers ----------

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) authEnabled() bool { return s.cfg.Password != "" }

// currentSession returns the dashboard session id for the request ("" when auth is off).
func (s *Server) currentSession(r *http.Request) (string, bool) {
	if !s.authEnabled() {
		return "", true
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	return s.store.WebSessionByToken(c.Value)
}

func (s *Server) loggedIn(r *http.Request) bool {
	_, ok := s.currentSession(r)
	return ok
}

func (s *Server) checkCredentials(user, pass string) bool {
	// Hash first so the comparison time doesn't depend on input length.
	hu, wu := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(s.cfg.Username))
	hp, wp := sha256.Sum256([]byte(pass)), sha256.Sum256([]byte(s.cfg.Password))
	u := subtle.ConstantTimeCompare(hu[:], wu[:])
	p := subtle.ConstantTimeCompare(hp[:], wp[:])
	return u&p == 1
}

// ---------- brute-force protection ----------

func (s *Server) lockedFor(ip string) time.Duration {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	if f := s.auth.fails[ip]; f != nil && time.Now().Before(f.until) {
		return time.Until(f.until)
	}
	return 0
}

func (s *Server) recordFail(ip string) {
	s.auth.mu.Lock()
	defer s.auth.mu.Unlock()
	f := s.auth.fails[ip]
	if f == nil {
		f = &failRecord{}
		s.auth.fails[ip] = f
	}
	f.count++
	if f.count >= maxFailsBeforeLock {
		// 1, 2, 4, 8, 15 minutes…
		lock := time.Minute << min(f.count-maxFailsBeforeLock, 4)
		f.until = time.Now().Add(min(lock, 15*time.Minute))
	}
	s.log.Warn("failed dashboard login", "ip", ip, "attempts", f.count)
}

func (s *Server) clearFails(ip string) {
	s.auth.mu.Lock()
	delete(s.auth.fails, ip)
	s.auth.mu.Unlock()
}

// ---------- TOTP ----------

func (s *Server) totpSecret() string { return s.store.Setting(keyTOTPSecret, "") }

func hashRecovery(code string) string {
	c := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	h := sha256.Sum256([]byte("cac-recovery:" + c))
	return hex.EncodeToString(h[:])
}

func newRecoveryCodes() (plain []string, hashes []string) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	for range 10 {
		b := make([]byte, 10)
		rand.Read(b)
		for i := range b {
			b[i] = alphabet[int(b[i])%len(alphabet)]
		}
		code := string(b[:5]) + "-" + string(b[5:])
		plain = append(plain, code)
		hashes = append(hashes, hashRecovery(code))
	}
	return
}

func (s *Server) recoveryHashes() []string {
	var h []string
	json.Unmarshal([]byte(s.store.Setting(keyTOTPRecovery, "[]")), &h)
	return h
}

// verifySecondFactor accepts a current TOTP code (each step usable once) or an
// unused recovery code (consumed on use).
func (s *Server) verifySecondFactor(code string) (ok, usedRecovery bool) {
	secret := s.totpSecret()
	if secret == "" {
		return false, false
	}
	s.auth.totpMu.Lock()
	defer s.auth.totpMu.Unlock()
	digits := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(digits) == totp.Digits {
		var last int64
		fmt.Sscan(s.store.Setting(keyTOTPLastStep, "0"), &last)
		if step, ok := totp.Verify(secret, digits, time.Now(), last); ok {
			s.store.SetSetting(keyTOTPLastStep, fmt.Sprint(step))
			return true, false
		}
		return false, false
	}
	want := hashRecovery(code)
	hashes := s.recoveryHashes()
	for i, h := range hashes {
		if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			hashes = append(hashes[:i], hashes[i+1:]...)
			b, _ := json.Marshal(hashes)
			s.store.SetSetting(keyTOTPRecovery, string(b))
			return true, true
		}
	}
	return false, false
}

// ---------- handlers ----------

func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	in := s.loggedIn(r)
	out := map[string]any{"required": s.authEnabled(), "loggedIn": in}
	if in {
		out["username"] = s.cfg.Username
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password, Code string }
	if err := readJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.authEnabled() {
		writeErr(w, 400, errors.New("login is not enabled on this server"))
		return
	}
	ip := clientIP(r)
	if d := s.lockedFor(ip); d > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(d.Seconds())+1))
		mins := int(d.Minutes()) + 1
		writeErr(w, http.StatusTooManyRequests, fmt.Errorf("Too many failed attempts. Try again in %d min.", mins))
		return
	}
	if !s.checkCredentials(body.Username, body.Password) {
		s.recordFail(ip)
		time.Sleep(400 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, errors.New("Wrong username or password."))
		return
	}
	usedRecovery := false
	if s.totpSecret() != "" {
		if strings.TrimSpace(body.Code) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Enter the code from your authenticator app.", "totpRequired": true})
			return
		}
		var ok bool
		if ok, usedRecovery = s.verifySecondFactor(body.Code); !ok {
			s.recordFail(ip)
			time.Sleep(400 * time.Millisecond)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "That code didn't work. Codes change every 30 seconds; use the current one.", "totpRequired": true})
			return
		}
	}
	s.clearFails(ip)
	tok := ids.Token(32)
	if _, err := s.store.CreateWebSession(tok, ip, r.UserAgent()); err != nil {
		writeErr(w, 500, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: isHTTPS(r),
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	s.log.Info("dashboard login", "ip", ip, "recoveryCode", usedRecovery)
	writeJSON(w, 200, map[string]any{"ok": true, "usedRecoveryCode": usedRecovery, "recoveryRemaining": len(s.recoveryHashes())})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.currentSession(r); ok && id != "" {
		s.store.DeleteWebSession(id)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	cur, _ := s.currentSession(r)
	list := []WebSession{}
	if s.authEnabled() {
		var err error
		if list, err = s.store.WebSessions(); err != nil {
			writeErr(w, 500, err)
			return
		}
		for i := range list {
			list[i].Current = list[i].ID == cur
		}
	}
	writeJSON(w, 200, map[string]any{
		"authEnabled":       s.authEnabled(),
		"username":          s.cfg.Username,
		"totpEnabled":       s.totpSecret() != "",
		"recoveryRemaining": len(s.recoveryHashes()),
		"sessions":          list,
	})
}

func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled() {
		writeErr(w, 400, errors.New("Set a username and password first (CAC_USERNAME, CAC_PASSWORD)."))
		return
	}
	if s.totpSecret() != "" {
		writeErr(w, 409, errors.New("Two-factor sign-in is already on. Turn it off first to set up a new authenticator."))
		return
	}
	secret := totp.NewSecret()
	uri := totp.URI(secret, totpIssuer, s.cfg.Username)
	code, err := qr.Encode(uri)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.auth.mu.Lock()
	s.auth.pending.secret = secret
	s.auth.pending.expires = time.Now().Add(15 * time.Minute)
	s.auth.mu.Unlock()
	const border = 2
	writeJSON(w, 200, map[string]any{
		"secret": secret,
		"uri":    uri,
		"qr":     map[string]any{"size": code.Size + 2*border, "path": code.Path(border)},
	})
}

func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	var body struct{ Code string }
	if err := readJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.auth.mu.Lock()
	secret, exp := s.auth.pending.secret, s.auth.pending.expires
	s.auth.mu.Unlock()
	if secret == "" || time.Now().After(exp) {
		writeErr(w, 400, errors.New("Setup expired. Start again to get a new QR code."))
		return
	}
	step, ok := totp.Verify(secret, body.Code, time.Now(), 0)
	if !ok {
		writeErr(w, 400, errors.New("That code didn't match. Check that your phone's clock is set automatically, then enter the current code."))
		return
	}
	plain, hashes := newRecoveryCodes()
	hb, _ := json.Marshal(hashes)
	s.store.SetSetting(keyTOTPRecovery, string(hb))
	s.store.SetSetting(keyTOTPLastStep, fmt.Sprint(step))
	s.store.SetSetting(keyTOTPSecret, secret)
	s.auth.mu.Lock()
	s.auth.pending.secret = ""
	s.auth.mu.Unlock()
	// Anyone else signed in only proved the password; make them sign in again.
	cur, _ := s.currentSession(r)
	n, _ := s.store.DeleteWebSessionsExcept(cur)
	s.log.Info("two-factor sign-in enabled", "otherSessionsSignedOut", n)
	writeJSON(w, 200, map[string]any{"recoveryCodes": plain, "signedOut": n})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	var body struct{ Password, Code string }
	if err := readJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.checkCredentials(s.cfg.Username, body.Password) {
		time.Sleep(400 * time.Millisecond)
		writeErr(w, http.StatusForbidden, errors.New("Wrong password."))
		return
	}
	if ok, _ := s.verifySecondFactor(body.Code); !ok {
		writeErr(w, http.StatusForbidden, errors.New("That code didn't work."))
		return
	}
	for _, k := range []string{keyTOTPSecret, keyTOTPLastStep, keyTOTPRecovery} {
		s.store.SetSetting(k, "")
	}
	s.log.Info("two-factor sign-in disabled")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var body struct{ Code string }
	if err := readJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if ok, _ := s.verifySecondFactor(body.Code); !ok {
		writeErr(w, http.StatusForbidden, errors.New("That code didn't work."))
		return
	}
	plain, hashes := newRecoveryCodes()
	hb, _ := json.Marshal(hashes)
	s.store.SetSetting(keyTOTPRecovery, string(hb))
	writeJSON(w, 200, map[string]any{"recoveryCodes": plain})
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, _ := s.currentSession(r)
	if err := s.store.DeleteWebSession(id); err != nil {
		writeErr(w, 500, err)
		return
	}
	if id == cur {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	cur, _ := s.currentSession(r)
	n, err := s.store.DeleteWebSessionsExcept(cur)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"signedOut": n})
}
