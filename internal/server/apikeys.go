package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
)

// API keys let other apps use /api/v1 (REST) and /api/v1/mcp (MCP) with a
// bearer token. Only a SHA-256 of each key is stored; the key itself is shown
// once, when it's made. A key never reaches the dashboard API, so it can't
// change settings, manage devices or make more keys.

const apiKeysSchema = `
CREATE TABLE IF NOT EXISTS api_keys (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, prefix TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
  scope TEXT NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL DEFAULT 0,
  last_used INTEGER NOT NULL DEFAULT 0, last_ip TEXT NOT NULL DEFAULT ''
);
`

const (
	ScopeRead = "read" // look and search
	ScopeFull = "full" // also start backups, restores and copies

	apiKeyPrefix = "cac_"
	maxAPIKeys   = 50
)

type APIKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"` // the first characters, to tell keys apart
	Scope     string `json:"scope"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"` // 0 = never
	LastUsed  int64  `json:"lastUsed"`
	LastIP    string `json:"lastIp"`
}

func (k APIKey) expired() bool { return k.ExpiresAt > 0 && now() >= k.ExpiresAt }

const apiKeyCols = `id,name,prefix,scope,created_at,expires_at,last_used,last_ip`

func scanAPIKey(sc interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	err := sc.Scan(&k.ID, &k.Name, &k.Prefix, &k.Scope, &k.CreatedAt, &k.ExpiresAt, &k.LastUsed, &k.LastIP)
	return k, err
}

// CreateAPIKey stores a new key and returns it with its secret.
func (st *Store) CreateAPIKey(name, scope string, ttl time.Duration) (APIKey, string, error) {
	secret := apiKeyPrefix + ids.Base62(40)
	k := APIKey{ID: ids.Token(8), Name: name, Prefix: secret[:len(apiKeyPrefix)+6], Scope: scope, CreatedAt: now()}
	if ttl > 0 {
		k.ExpiresAt = k.CreatedAt + ttl.Milliseconds()
	}
	_, err := st.db.Exec(`INSERT INTO api_keys(id,name,prefix,token_hash,scope,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`,
		k.ID, k.Name, k.Prefix, hashToken(secret), k.Scope, k.CreatedAt, k.ExpiresAt)
	return k, secret, err
}

func (st *Store) APIKeys() ([]APIKey, error) {
	rows, err := st.db.Query(`SELECT ` + apiKeyCols + ` FROM api_keys ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (st *Store) APIKeyBySecret(secret string) (APIKey, bool) {
	k, err := scanAPIKey(st.db.QueryRow(`SELECT `+apiKeyCols+` FROM api_keys WHERE token_hash=?`, hashToken(secret)))
	return k, err == nil
}

// TouchAPIKey records a use, at most once a minute per key.
func (st *Store) TouchAPIKey(id, ip string) {
	t := now()
	st.db.Exec(`UPDATE api_keys SET last_used=?, last_ip=? WHERE id=? AND (last_used < ? OR last_ip != ?)`, t, ip, id, t-60_000, ip)
}

func (st *Store) DeleteAPIKey(id string) (bool, error) {
	res, err := st.db.Exec(`DELETE FROM api_keys WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ---------- middleware ----------

type apiKeyCtx struct{}

func keyFrom(ctx context.Context) APIKey {
	k, _ := ctx.Value(apiKeyCtx{}).(APIKey)
	return k
}

// apiFails slows down guessing: bad keys from one address lock that address
// out of the API for a while. It's separate from dashboard logins, so a
// misconfigured app can't lock you out of the dashboard.
type apiFails struct {
	mu sync.Mutex
	m  map[string]*failRecord
}

var errBadKey = errors.New("invalid or expired API key")

func (s *Server) apiLocked(ip string) bool {
	s.apiFail.mu.Lock()
	defer s.apiFail.mu.Unlock()
	f := s.apiFail.m[ip]
	return f != nil && time.Now().Before(f.until)
}

func (s *Server) apiFailed(ip string) {
	s.apiFail.mu.Lock()
	defer s.apiFail.mu.Unlock()
	if s.apiFail.m == nil {
		s.apiFail.m = map[string]*failRecord{}
	}
	if len(s.apiFail.m) > 10_000 { // don't grow without bound
		for k, f := range s.apiFail.m {
			if time.Now().After(f.until) {
				delete(s.apiFail.m, k)
			}
		}
	}
	f := s.apiFail.m[ip]
	if f == nil {
		f = &failRecord{}
		s.apiFail.m[ip] = f
	}
	f.count++
	if f.count >= 10 {
		f.until = time.Now().Add(min(time.Minute<<min(f.count-10, 4), 15*time.Minute))
	}
	s.log.Warn("rejected API key", "ip", ip, "attempts", f.count)
}

// apiBearer reads "Authorization: Bearer cac_…" (scheme case-insensitive).
func apiBearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// keyAuth guards /api/v1. Keys travel in a header (never a cookie), so
// cross-site requests can't use them and no CSRF check is needed.
func (s *Server) keyAuth(scope string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ip := clientIP(r)
		if s.apiLocked(ip) {
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, errors.New("too many bad API keys from this address; try again later"))
			return
		}
		secret := apiBearer(r)
		if secret == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="CodingAgentCenter"`)
			writeErr(w, http.StatusUnauthorized, errors.New("send an API key as: Authorization: Bearer cac_…  (make one in Settings → API access)"))
			return
		}
		k, ok := s.store.APIKeyBySecret(secret)
		if !ok || k.expired() {
			s.apiFailed(ip)
			time.Sleep(300 * time.Millisecond)
			w.Header().Set("WWW-Authenticate", `Bearer realm="CodingAgentCenter", error="invalid_token"`)
			writeErr(w, http.StatusUnauthorized, errBadKey)
			return
		}
		if scope == ScopeFull && k.Scope != ScopeFull {
			writeErr(w, http.StatusForbidden, errors.New("this API key is read-only; this needs a key with full access"))
			return
		}
		s.store.TouchAPIKey(k.ID, ip)
		h(w, r.WithContext(context.WithValue(r.Context(), apiKeyCtx{}, k)))
	}
}

// ---------- dashboard handlers ----------

func (s *Server) handleAPIKeys(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.APIKeys()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"keys": list, "baseUrl": s.publicURL(r) + "/api/v1"})
}

func (s *Server) handleNewAPIKey(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name    string `json:"name"`
		Scope   string `json:"scope"`
		Expires int    `json:"expiresDays"` // 0 = never
	}
	if err := readJSON(r, &b); err != nil {
		writeErr(w, 400, err)
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	switch {
	case b.Name == "":
		writeErr(w, 400, errors.New("give the key a name, like the app that will use it"))
		return
	case len([]rune(b.Name)) > 60:
		writeErr(w, 400, errors.New("keep the name under 60 characters"))
		return
	case b.Scope != ScopeRead && b.Scope != ScopeFull:
		writeErr(w, 400, errors.New(`access must be "read" or "full"`))
		return
	case b.Expires < 0 || b.Expires > 3650:
		writeErr(w, 400, errors.New("expiry must be between 0 (never) and 3650 days"))
		return
	}
	if list, _ := s.store.APIKeys(); len(list) >= maxAPIKeys {
		writeErr(w, 400, errors.New("you have 50 keys already; revoke some first"))
		return
	}
	k, secret, err := s.store.CreateAPIKey(b.Name, b.Scope, time.Duration(b.Expires)*24*time.Hour)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.log.Info("API key created", "name", k.Name, "scope", k.Scope)
	writeJSON(w, 200, map[string]any{"key": k, "secret": secret})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	ok, err := s.store.DeleteAPIKey(r.PathValue("id"))
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if !ok {
		writeErr(w, 404, errors.New("no such key"))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
