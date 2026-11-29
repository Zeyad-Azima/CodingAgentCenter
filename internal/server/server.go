// Package server is the CodingAgentCenter control plane: agent WebSocket hub,
// backup store, job runner and the dashboard's JSON API.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Config configures the server.
type Config struct {
	Addr         string
	DataDir      string
	Username     string   // dashboard login name (default "admin")
	Password     string   // empty = no login (trusted LAN)
	PublicURL    string   // how agents reach this server, for install commands
	PublicURLs   []string // other addresses it answers on (all interfaces)
	DownloadsDir string   // prebuilt agent binaries cac-agent-<os>-<arch>
	OffsiteRoot  string   // folder the "Folder" off-site destination writes under (a mounted NAS or USB drive)
	MaxUpload    int64
	Web          fs.FS // built dashboard
}

// Server is the running control plane.
type Server struct {
	cfg    Config
	store  *Store
	blobs  *Blobs
	hub    *Hub
	events *Broker
	jobs   *jobRunner
	alerts *alerter

	builds      buildCache
	agentsMu    sync.Mutex
	agentStates map[string]agentState // device id -> running build
	updateTried map[string]time.Time  // device|build -> last automatic attempt
	index       *Indexer
	log         *slog.Logger

	auth    authState
	apiFail apiFails
}

// New opens storage and wires everything up.
func New(cfg Config, log *slog.Logger) (*Server, error) {
	if cfg.MaxUpload == 0 {
		cfg.MaxUpload = 4 << 30
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "cac.db"))
	if err != nil {
		return nil, err
	}
	bl, err := NewBlobs(filepath.Join(cfg.DataDir, "blobs"))
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, store: st, blobs: bl, hub: NewHub(), events: NewBroker(), log: log}
	s.auth.fails = map[string]*failRecord{}
	if s.cfg.Password != "" && s.cfg.Username == "" {
		s.cfg.Username = "admin"
	}
	s.jobs = &jobRunner{s: s, transfers: map[string]string{}}
	s.index = newIndexer(s)
	s.alerts = newAlerter(s)
	s.agentStates = map[string]agentState{}
	s.updateTried = map[string]time.Time{}
	return s, nil
}

// Run serves HTTP until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	go s.jobs.scheduler(ctx)
	go s.index.loop(ctx)
	srv := &http.Server{Addr: s.cfg.Addr, Handler: s.routes(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	s.log.Info("listening", "addr", s.cfg.Addr, "data", s.cfg.DataDir, "auth", s.cfg.Password != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// Agent endpoints (device bearer token).
	mux.HandleFunc("POST /api/agent/enroll", s.handleEnroll)
	mux.HandleFunc("GET /api/agent/ws", s.handleAgentWS)
	mux.HandleFunc("PUT /api/agent/transfers/{id}", s.agentAuth(s.handleUpload))
	mux.HandleFunc("GET /api/agent/blobs/{sha}", s.agentAuth(s.handleBlob))
	mux.HandleFunc("GET /api/agent/check", s.agentAuth(s.handleAgentCheck))
	mux.HandleFunc("GET /install.sh", s.handleInstallScript)
	mux.HandleFunc("GET /downloads/{file}", s.handleDownload)

	// Dashboard auth.
	mux.HandleFunc("GET /api/auth", s.handleAuthState)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/security", s.userAuth(s.handleSecurity))
	mux.HandleFunc("POST /api/security/totp/setup", s.userAuth(s.handleTOTPSetup))
	mux.HandleFunc("POST /api/security/totp/enable", s.userAuth(s.handleTOTPEnable))
	mux.HandleFunc("POST /api/security/totp/disable", s.userAuth(s.handleTOTPDisable))
	mux.HandleFunc("POST /api/security/recovery-codes", s.userAuth(s.handleRecoveryCodes))
	mux.HandleFunc("DELETE /api/security/sessions/{id}", s.userAuth(s.handleRevokeSession))
	mux.HandleFunc("POST /api/security/sessions/revoke-others", s.userAuth(s.handleRevokeOthers))

	// Dashboard API.
	api := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, s.userAuth(h)) }
	api("GET /api/overview", s.handleOverview)
	api("GET /api/devices", s.handleDevices)
	api("PATCH /api/devices/{id}", s.handleRenameDevice)
	api("DELETE /api/devices/{id}", s.handleDeleteDevice)
	api("POST /api/enroll-codes", s.handleNewEnrollCode)
	api("GET /api/sessions", s.handleSessions)
	api("GET /api/snapshots", s.handleSnapshots)
	api("POST /api/backups", s.handleBackup)
	api("POST /api/restore/plan", s.handleRestorePlan)
	api("POST /api/restore", s.handleRestore)
	api("GET /api/project-backups", s.handleProjectBackups)
	api("POST /api/project-backups/{id}/plan", s.handleProjectRestorePlan)
	api("POST /api/project-backups/{id}/restore", s.handleProjectRestore)
	api("GET /api/environments", s.handleEnvBackups)
	api("GET /api/environments/live", s.v1EnvLive)
	api("GET /api/environments/{id}/files", s.v1EnvFiles)
	api("GET /api/environments/{id}/file", s.v1EnvFile)
	api("GET /api/environments/{id}/archive", s.v1EnvArchive)
	api("GET /api/devices/{device}/environments/{tool}/files", s.v1EnvFiles)
	api("GET /api/devices/{device}/environments/{tool}/file", s.v1EnvFile)
	api("GET /api/devices/{device}/environments/{tool}/archive", s.v1EnvArchive)
	api("POST /api/environments/backup", s.handleEnvBackupNow)
	api("POST /api/environments/{id}/plan", s.handleEnvRestorePlan)
	api("POST /api/environments/{id}/restore", s.handleEnvRestore)
	api("POST /api/transfer/prepare", s.handleTransferPrepare)
	api("POST /api/transfer", s.handleTransfer)
	api("POST /api/transfer/folder-plan", s.handleFolderPlan)
	api("GET /api/jobs", s.handleJobs)
	api("GET /api/search", s.handleSearch)
	api("GET /api/transcript", s.handleTranscript)
	api("GET /api/transcript/entry", s.handleTranscriptEntry)
	api("GET /api/storage", s.handleStorage)
	api("PUT /api/retention", s.handlePutRetention)
	api("POST /api/retention/preview", s.handleRetentionPreview)
	api("POST /api/retention/run", s.handleRetentionRun)
	api("GET /api/offsite", s.handleOffsite)
	api("POST /api/offsite/test", s.handleOffsiteTest)
	api("POST /api/offsite/connect", s.handleOffsiteConnect)
	api("PUT /api/offsite/settings", s.handleOffsiteSettings)
	api("POST /api/offsite/sync", s.handleOffsiteSync)
	api("POST /api/offsite/restore", s.handleOffsiteRestore)
	api("DELETE /api/offsite", s.handleOffsiteDisconnect)
	api("GET /api/alerts", s.handleAlerts)
	api("PUT /api/alerts", s.handlePutAlerts)
	api("POST /api/alerts/test", s.handleTestAlert)
	api("POST /api/alerts/{id}/dismiss", s.handleDismissAlert)
	api("POST /api/agents/update", s.handleAgentUpdate)
	api("GET /api/export", s.handleExport)
	api("POST /api/export/zip", s.handleExportZip)
	api("GET /api/settings", s.handleGetSettings)
	api("PUT /api/settings", s.handlePutSettings)
	api("GET /api/events", s.handleEvents)
	api("GET /api/api-keys", s.handleAPIKeys)
	api("POST /api/api-keys", s.handleNewAPIKey)
	api("DELETE /api/api-keys/{id}", s.handleDeleteAPIKey)

	// Public API for other apps (API key).
	s.v1Routes(mux)

	// Dashboard SPA.
	if s.cfg.Web != nil {
		mux.Handle("/", spa(s.cfg.Web))
	}
	return securityHeaders(mux)
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		}
		h.ServeHTTP(w, r)
	})
}

func spa(webFS fs.FS) http.Handler {
	files := http.FileServer(http.FS(webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if f, err := webFS.Open(p); err == nil {
				f.Close()
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		// Client-side route: serve index.html.
		b, err := fs.ReadFile(webFS, "index.html")
		if err != nil {
			http.Error(w, "dashboard not built", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
	})
}

// ---------- auth ----------

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

type ctxKey string

func (s *Server) agentAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := s.store.DeviceByToken(bearer(r))
		if err != nil || bearer(r) == "" {
			writeErr(w, http.StatusUnauthorized, errors.New("unknown device token"))
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey("device"), id)))
	}
}

func (s *Server) userAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.loggedIn(r) {
			writeErr(w, http.StatusUnauthorized, errors.New("login required"))
			return
		}
		// CSRF: state-changing requests must be same-origin JSON.
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "cac" {
			writeErr(w, http.StatusForbidden, errors.New("missing X-Requested-With header"))
			return
		}
		h(w, r)
	}
}

// ---------- agent endpoints ----------

func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var b struct{ Code, Hostname, Name, OS, Arch, Home string }
	if err := readJSON(r, &b); err != nil {
		writeErr(w, 400, err)
		return
	}
	if b.OS != "linux" && b.OS != "darwin" {
		writeErr(w, 400, fmt.Errorf("unsupported OS %q", b.OS))
		return
	}
	id, token := ids.Token(8), ids.Token(32)
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = b.Hostname
	}
	if err := s.store.Enroll(strings.ToUpper(strings.TrimSpace(b.Code)), id, token, name, b.Hostname, b.OS, b.Arch, b.Home); err != nil {
		time.Sleep(400 * time.Millisecond)
		writeErr(w, http.StatusForbidden, err)
		return
	}
	s.log.Info("device enrolled", "name", name, "os", b.OS)
	s.events.Publish(Event{Type: "devices"})
	writeJSON(w, 200, map[string]string{"deviceId": id, "token": token})
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	deviceID, err := s.store.DeviceByToken(bearer(r))
	if err != nil || bearer(r) == "" {
		writeErr(w, http.StatusUnauthorized, errors.New("unknown device token"))
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(64 << 20)
	a := &agentConn{deviceID: deviceID, conn: c, pending: map[string]chan model.Envelope{}}
	s.hub.add(a)
	s.store.Touch(deviceID)
	s.events.Publish(Event{Type: "devices"})
	s.log.Info("agent connected", "device", deviceID)
	defer func() {
		s.hub.remove(a)
		c.CloseNow()
		s.store.Touch(deviceID)
		s.events.Publish(Event{Type: "devices"})
		s.log.Info("agent disconnected", "device", deviceID)
	}()

	ctx := r.Context()
	go func() { // keepalive
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := c.Ping(pctx)
				cancel()
				if err != nil {
					c.CloseNow()
					return
				}
				s.store.Touch(deviceID)
			}
		}
	}()

	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var env model.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case "hello":
			var h model.Hello
			if json.Unmarshal(env.Payload, &h) == nil {
				h.DeviceID = deviceID
				s.store.UpdateHello(h)
				s.setAgentState(deviceID, h)
				s.events.Publish(Event{Type: "devices"})
				// Every address this server answers on, so the agent can
				// switch when one stops working (older agents ignore it).
				if urls := s.agentURLs(r); len(urls) > 0 {
					a.write(ctx, model.Envelope{Type: "servers", Payload: mustJSON(urls)})
				}
			}
		case "inventory":
			var inv model.Inventory
			if json.Unmarshal(env.Payload, &inv) == nil {
				if err := s.store.ReplaceInventory(deviceID, inv.Sessions); err != nil {
					s.log.Warn("inventory", "err", err)
				}
				s.store.db.Exec(`UPDATE devices SET tools=?, last_seen=? WHERE id=?`, string(mustJSON(inv.Tools)), now(), deviceID)
				s.events.Publish(Event{Type: "sessions"})
				s.events.Publish(Event{Type: "devices"})
			}
		case "response":
			a.deliver(env)
		}
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	deviceID := r.Context().Value(ctxKey("device")).(string)
	if !s.jobs.acceptTransfer(r.PathValue("id"), deviceID) {
		writeErr(w, http.StatusForbidden, errors.New("unknown transfer"))
		return
	}
	sum, n, err := s.blobs.Put(r.Body, r.Header.Get("X-Content-Sha256"), s.cfg.MaxUpload)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sha256": sum, "size": n})
}

func (s *Server) handleBlob(w http.ResponseWriter, r *http.Request) {
	p, err := s.blobs.Path(r.PathValue("sha"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeFile(w, r, p)
}

func (s *Server) publicURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if (!strings.HasPrefix(f, "cac-agent-") && f != "SHA256SUMS") || strings.ContainsAny(f, "/\\") || s.cfg.DownloadsDir == "" {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.cfg.DownloadsDir, f)
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, p)
}

const installScript = `#!/bin/sh
# CodingAgentCenter agent installer. Installs cac-agent, or updates the one
# already on this machine in place.
#   curl -fsSL <server>/install.sh | sh -s -- CODE   install (or update) and pair
#   curl -fsSL <server>/install.sh | sh              update an installed agent
set -eu
SERVER=%q
CODE="${1:-}"
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in x86_64|amd64) ARCH=amd64;; arm64|aarch64) ARCH=arm64;; *) echo "unsupported arch $ARCH"; exit 1;; esac
case "$OS" in linux|darwin) ;; *) echo "unsupported OS $OS"; exit 1;; esac
FILE="cac-agent-$OS-$ARCH"
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

# Find an installed agent: the one the service runs, then PATH, then ~/.local/bin.
UNIT="$HOME/.config/systemd/user/cac-agent.service"
PLIST="$HOME/Library/LaunchAgents/dev.codingagentcenter.agent.plist"
FOUND=""
[ -f "$UNIT" ] && FOUND=$(sed -n 's/^ExecStart=\(.*\) run$/\1/p' "$UNIT" | head -n 1)
[ -z "$FOUND" ] && [ -f "$PLIST" ] && FOUND=$(sed -n 's|.*<key>ProgramArguments</key><array><string>\([^<]*\)</string>.*|\1|p' "$PLIST" | head -n 1)
[ -n "$FOUND" ] && [ ! -x "$FOUND" ] && FOUND=""
[ -z "$FOUND" ] && FOUND=$(command -v cac-agent 2>/dev/null || true)
[ -z "$FOUND" ] && [ -x "$HOME/.local/bin/cac-agent" ] && FOUND="$HOME/.local/bin/cac-agent"

BIN="$HOME/.local/bin/cac-agent"
if [ -n "$FOUND" ]; then
  echo "Found cac-agent $("$FOUND" version 2>/dev/null || echo '(unknown version)') at $FOUND"
  if [ -w "$(dirname "$FOUND")" ]; then BIN="$FOUND"
  else echo "Can't write to $(dirname "$FOUND"); installing to $BIN instead"; fi
fi
mkdir -p "$(dirname "$BIN")"

WANT=$(curl -fsSL "$SERVER/downloads/SHA256SUMS" | awk -v f="$FILE" '$2==f {print $1}')
[ -n "$WANT" ] || { echo "The server at $SERVER has no agent build for $OS/$ARCH"; exit 1; }
if [ -x "$BIN" ] && [ "$(sha "$BIN")" = "$WANT" ]; then
  echo "Already the server's build ($(echo "$WANT" | cut -c1-12)); nothing to download"
  CHANGED=0
else
  echo "Downloading cac-agent ($OS/$ARCH) from $SERVER"
  TMP="$BIN.new.$$"
  trap 'rm -f "$TMP"' EXIT
  curl -fsSL "$SERVER/downloads/$FILE" -o "$TMP"
  if [ "$(sha "$TMP")" != "$WANT" ]; then echo "checksum mismatch; nothing was changed"; exit 1; fi
  chmod 0755 "$TMP"
  "$TMP" version >/dev/null 2>&1 || { echo "the downloaded agent doesn't run on this machine; nothing was changed"; exit 1; }
  [ -f "$BIN" ] && ln -f "$BIN" "$BIN.prev" 2>/dev/null || true
  mv -f "$TMP" "$BIN"
  trap - EXIT
  echo "Installed $("$BIN" version) at $BIN (checksum verified)"
  CHANGED=1
fi

# Pairing: keep a working one, otherwise pair with the code.
PAIRED=0
"$BIN" status 2>/dev/null | grep -q '^Server:' && PAIRED=1
if [ -n "$CODE" ]; then
  if [ "$PAIRED" = 1 ] && "$BIN" use-server "$SERVER"; then
    echo "This machine was already paired, so it keeps its device and history; the code wasn't used."
  else
    "$BIN" enroll --server "$SERVER" --code "$CODE"
  fi
elif ! "$BIN" check >/dev/null 2>&1; then
  if [ "$PAIRED" = 1 ]; then
    echo "Note: $("$BIN" check 2>&1 || true)"
    echo "To pair it again: Dashboard -> Devices -> Add device, then run the command it shows."
  else
    echo "Installed, but not paired yet: Dashboard -> Devices -> Add device, then run the command it shows."
    exit 0
  fi
fi

# Run at login and (re)start so the new binary is the one running.
"$BIN" install-service
[ "$CHANGED" = 1 ] && echo "The agent is now running the new version." || true
echo "Done. Agent at $BIN"
`

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	fmt.Fprintf(w, installScript, s.installURL(r))
}

// ---------- dashboard API ----------

func (s *Server) devicesWithState() []Device {
	devs, _ := s.store.Devices()
	if devs == nil {
		devs = []Device{}
	}
	sessions, _ := s.store.Sessions(SessionFilter{})
	for i := range devs {
		devs[i].Online = s.hub.Online(devs[i].ID)
		s.fillUpdateState(&devs[i])
		for _, x := range sessions {
			if x.DeviceID != devs[i].ID || !x.Present {
				continue
			}
			if x.BackupCurrent {
				devs[i].BackedUp++
			} else {
				devs[i].Stale++
			}
		}
	}
	return devs
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	st := s.store.Stats()
	devs := s.devicesWithState()
	for _, d := range devs {
		if d.Online {
			st.Online++
		}
	}
	jobs, _ := s.store.Jobs(6)
	if jobs == nil {
		jobs = []Job{}
	}
	alerts, _ := s.store.Alerts(true, 20)
	writeJSON(w, 200, map[string]any{"stats": st, "devices": devs, "activity": s.store.Activity(14), "jobs": jobs, "alerts": alerts})
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.devicesWithState())
}

func (s *Server) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	var b struct{ Name string }
	if err := readJSON(r, &b); err != nil || strings.TrimSpace(b.Name) == "" {
		writeErr(w, 400, errors.New("name required"))
		return
	}
	if err := s.store.RenameDevice(r.PathValue("id"), strings.TrimSpace(b.Name)); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.events.Publish(Event{Type: "devices"})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteDevice(r.PathValue("id")); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.events.Publish(Event{Type: "devices"})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleNewEnrollCode(w http.ResponseWriter, r *http.Request) {
	code := ids.EnrollCode()
	ttl := 15 * time.Minute
	if err := s.store.CreateEnrollCode(code, ttl); err != nil {
		writeErr(w, 500, err)
		return
	}
	base := s.publicURL(r)
	writeJSON(w, 200, map[string]any{
		"code":       code,
		"expiresAt":  time.Now().Add(ttl).UnixMilli(),
		"server":     base,
		"install":    fmt.Sprintf("curl -fsSL %s/install.sh | sh -s -- %s", base, code),
		"manual":     fmt.Sprintf("cac-agent enroll --server %s --code %s && cac-agent install-service", base, code),
		"urls":       s.serverURLs(r),
		"all":        s.agentURLs(r),
		"installAll": installAllCommand(s.agentURLs(r), code),
	})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := s.store.Sessions(SessionFilter{DeviceID: q.Get("device"), Tool: q.Get("tool"), Query: q.Get("q")})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []Session{}
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleSnapshots(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	where := "WHERE 1=1"
	var args []any
	if v := q.Get("device"); v != "" {
		where += " AND device_id=?"
		args = append(args, v)
	}
	if v := q.Get("session"); v != "" {
		where += " AND session_id=?"
		args = append(args, v)
	}
	if v := q.Get("tool"); v != "" {
		where += " AND tool=?"
		args = append(args, v)
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	where += " ORDER BY created_at DESC LIMIT " + strconv.Itoa(limit)
	list, err := s.store.Snapshots(where, args...)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []Snapshot{}
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	var p BackupParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 202, s.jobs.StartBackup(p))
}

func (s *Server) handleRestorePlan(w http.ResponseWriter, r *http.Request) {
	var p RestoreParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	out, err := s.jobs.Plan(r.Context(), p)
	if err != nil {
		status := 400
		if errors.Is(err, ErrOffline) {
			status = 409
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	var p RestoreParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.hub.Online(p.TargetDeviceID) {
		writeErr(w, 409, ErrOffline)
		return
	}
	j, err := s.jobs.StartRestore(p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 202, j)
}

func transferStatus(err error) int {
	if errors.Is(err, ErrOffline) {
		return 409
	}
	return 400
}

func (s *Server) handleTransferPrepare(w http.ResponseWriter, r *http.Request) {
	var p TransferParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	snap, err := s.jobs.Prepare(p)
	if err != nil {
		writeErr(w, transferStatus(err), err)
		return
	}
	writeJSON(w, 200, snap)
}

func (s *Server) handleFolderPlan(w http.ResponseWriter, r *http.Request) {
	var p TransferParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	out, err := s.jobs.FolderPlan(r.Context(), p)
	if err != nil {
		writeErr(w, transferStatus(err), err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleTransfer(w http.ResponseWriter, r *http.Request) {
	var p TransferParams
	if err := readJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	j, err := s.jobs.StartTransfer(p)
	if err != nil {
		writeErr(w, transferStatus(err), err)
		return
	}
	writeJSON(w, 202, j)
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Jobs(100)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []Job{}
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"autoBackupMinutes": s.store.Setting("autoBackupMinutes", "60"),
		"publicUrl":         s.publicURL(r),
		"publicUrls":        s.serverURLs(r),
		"updateCommand":     installAllCommand(s.agentURLs(r), ""),
		"authEnabled":       s.cfg.Password != "",
		"username":          s.cfg.Username,
		"totpEnabled":       s.totpSecret() != "",
		"dataDir":           s.cfg.DataDir,
		"autoUpdateAgents":  s.store.Setting("autoUpdateAgents", "1") == "1",
		"projects":          s.projectSettings(),
		"environments":      s.envSettings(),
	})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		AutoBackupMinutes *int            `json:"autoBackupMinutes"`
		AutoUpdateAgents  *bool           `json:"autoUpdateAgents"`
		Projects          json.RawMessage `json:"projects"`
		Environments      json.RawMessage `json:"environments"`
	}
	if err := readJSON(r, &b); err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(b.Projects) > 0 {
		if err := s.putProjectSettings(b.Projects); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	if len(b.Environments) > 0 {
		if err := s.putEnvSettings(b.Environments); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	if b.AutoBackupMinutes != nil {
		v := *b.AutoBackupMinutes
		if v < 0 || v > 7*24*60 {
			writeErr(w, 400, errors.New("autoBackupMinutes out of range"))
			return
		}
		s.store.SetSetting("autoBackupMinutes", strconv.Itoa(v))
	}
	if b.AutoUpdateAgents != nil {
		s.store.SetSetting("autoUpdateAgents", map[bool]string{true: "1", false: "0"}[*b.AutoUpdateAgents])
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := s.events.Subscribe()
	defer s.events.Unsubscribe(ch)
	fmt.Fprint(w, ": hello\n\n")
	fl.Flush()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			fl.Flush()
		case <-t.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}
