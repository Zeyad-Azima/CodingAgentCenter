// Package agent is the per-device daemon. It keeps one outbound WebSocket to
// the server, reports the local session inventory and executes the fixed set
// of operations the server may request (export, import, delete of a moved
// session, self-update to the server's agent build). It never runs arbitrary
// commands.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/claudecode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/codex"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/gemini"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/opencode"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/adapters/pi"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agentenv"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/folder"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Version is set at build time.
var Version = "0.1.0-dev"

// Adapter is what every tool integration provides.
type Adapter interface {
	Name() string
	Detect() model.ToolInfo
	List() ([]model.SessionMeta, error)
	Export(id string, w *bundle.Writer) (model.SessionMeta, map[string]string, error)
	Import(b *bundle.Bundle, req model.ImportRequest) (model.ImportResult, error)
	Delete(req model.DeleteRequest) (model.DeleteResult, error)
}

// Config is persisted at ~/.config/cac-agent/config.json.
type Config struct {
	Server   string `json:"server"`
	DeviceID string `json:"deviceId"`
	Token    string `json:"token"`
	Name     string `json:"name,omitempty"`
	// NoUpdates refuses self-updates from the server (`cac-agent updates off`).
	NoUpdates bool `json:"noUpdates,omitempty"`
	// Servers are the other addresses of the same server (sent by it); the
	// agent tries them when Server stops answering.
	Servers []string `json:"servers,omitempty"`
}

// ConfigPath returns the config file location.
func ConfigPath() string {
	if d := os.Getenv("CAC_AGENT_CONFIG"); d != "" {
		return d
	}
	dir, err := os.UserConfigDir()
	if err != nil || runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "cac-agent", "config.json")
}

// LoadConfig reads the config.
func LoadConfig() (Config, error) {
	var c Config
	b, err := os.ReadFile(ConfigPath())
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// SaveConfig writes the config with 0600 permissions.
func SaveConfig(c Config) error {
	p := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

// Adapters returns the tool integrations for this machine.
func Adapters() []Adapter {
	home, _ := os.UserHomeDir()
	return []Adapter{claudecode.New(home), opencode.New(home), codex.New(home), gemini.New(home), pi.New(home)}
}

// Enroll exchanges a one-time code for a device token.
func Enroll(server, code, name string) (Config, error) {
	server = strings.TrimRight(server, "/")
	host, _ := os.Hostname()
	if name == "" {
		name = host
	}
	home, _ := os.UserHomeDir()
	body, _ := json.Marshal(map[string]string{
		"code": strings.ToUpper(strings.TrimSpace(code)), "hostname": host, "name": name,
		"os": runtime.GOOS, "arch": runtime.GOARCH, "home": home,
	})
	resp, err := http.Post(server+"/api/agent/enroll", "application/json", bytes.NewReader(body))
	if err != nil {
		return Config{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Config{}, fmt.Errorf("enroll failed: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var out struct {
		DeviceID string `json:"deviceId"`
		Token    string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Config{}, err
	}
	c := Config{Server: server, DeviceID: out.DeviceID, Token: out.Token, Name: name}
	return c, SaveConfig(c)
}

// Agent is the running daemon.
type Agent struct {
	cfg      Config
	adapters map[string]Adapter
	log      *slog.Logger
	http     *http.Client

	mu      sync.Mutex
	conn    *websocket.Conn
	lastInv string
	busy    sync.Mutex // serialises import/export on this machine
}

// New creates an agent.
func New(cfg Config, log *slog.Logger) *Agent {
	a := &Agent{cfg: cfg, adapters: map[string]Adapter{}, log: log, http: &http.Client{Timeout: 30 * time.Minute}}
	for _, ad := range Adapters() {
		a.adapters[ad.Name()] = ad
	}
	return a
}

// Run connects and reconnects until ctx is cancelled. When the current
// address can't be reached it tries the server's other addresses before
// backing off, and sticks with the first that works.
func (a *Agent) Run(ctx context.Context) error {
	backoff := time.Second
	for {
		connected, err := a.session(ctx, a.base())
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = time.Second
		} else {
			for _, alt := range a.alternatives() {
				a.log.Info("trying another server address", "server", alt)
				connected, err = a.session(ctx, alt)
				if ctx.Err() != nil {
					return nil
				}
				if connected {
					backoff = time.Second
					break
				}
			}
		}
		a.log.Warn("disconnected", "err", err, "retry", backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// base is the server address in use.
func (a *Agent) base() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Server
}

// alternatives are the server's other known addresses.
func (a *Agent) alternatives() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, u := range a.cfg.Servers {
		if u != a.cfg.Server {
			out = append(out, u)
		}
	}
	return out
}

// useServer makes base the address in use and remembers it for next start.
func (a *Agent) useServer(base string) {
	a.mu.Lock()
	changed := a.cfg.Server != base
	a.cfg.Server = base
	a.mu.Unlock()
	if changed {
		a.log.Info("now using server address", "server", base)
		a.saveConfig(func(c *Config) { c.Server = base })
	}
}

// setServers stores the address list the server sent.
func (a *Agent) setServers(list []string) {
	var clean []string
	for _, u := range list {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) && len(u) < 300 && len(clean) < 16 {
			clean = append(clean, u)
		}
	}
	a.mu.Lock()
	same := strings.Join(a.cfg.Servers, " ") == strings.Join(clean, " ")
	a.cfg.Servers = clean
	a.mu.Unlock()
	if !same {
		a.saveConfig(func(c *Config) { c.Servers = clean })
	}
}

// saveConfig re-reads the file so changes made by the CLI meanwhile (like
// `updates off`) aren't overwritten. Agents run without a config file in
// tests and `sessions`; then nothing is saved.
func (a *Agent) saveConfig(edit func(*Config)) {
	c, err := LoadConfig()
	if err != nil || c.Token != a.cfg.Token {
		return
	}
	edit(&c)
	if err := SaveConfig(c); err != nil {
		a.log.Warn("couldn't save config", "err", err)
	}
}

func wsURL(base string) string {
	u := strings.Replace(base, "https://", "wss://", 1)
	u = strings.Replace(u, "http://", "ws://", 1)
	return u + "/api/agent/ws"
}

// session runs one connection to base; connected reports whether it got as
// far as being accepted.
func (a *Agent) session(ctx context.Context, base string) (connected bool, err error) {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+a.cfg.Token)
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, resp, err := websocket.Dial(dctx, wsURL(base), &websocket.DialOptions{HTTPHeader: hdr})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return false, errors.New("server rejected this device token; re-enroll with `cac-agent enroll`")
		}
		return false, err
	}
	a.useServer(base)
	conn.SetReadLimit(32 << 20)
	defer conn.CloseNow()
	a.mu.Lock()
	a.conn = conn
	a.lastInv = ""
	a.mu.Unlock()
	a.log.Info("connected", "server", base)

	if err := a.send(ctx, model.Envelope{Type: "hello", Payload: mustJSON(a.hello())}); err != nil {
		return true, err
	}
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go a.inventoryLoop(sctx)

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return true, err
		}
		var env model.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case "servers":
			var list []string
			if json.Unmarshal(env.Payload, &list) == nil {
				a.setServers(list)
			}
		case "ping":
			_ = a.send(ctx, model.Envelope{Type: "pong", ID: env.ID})
		case "request":
			go a.handle(sctx, env)
		}
	}
}

func (a *Agent) hello() model.Hello {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	h := model.Hello{DeviceID: a.cfg.DeviceID, Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Home: home, AgentVersion: Version}
	h.AgentSHA, _ = SelfSHA()
	h.UpdateBlocked = a.updateBlocked()
	for _, ad := range a.adapters {
		h.Tools = append(h.Tools, ad.Detect())
	}
	return h
}

func (a *Agent) send(ctx context.Context, env model.Envelope) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn == nil {
		return errors.New("not connected")
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return a.conn.Write(wctx, websocket.MessageText, mustJSON(env))
}

// Inventory collects tools and sessions from every adapter.
func (a *Agent) Inventory() model.Inventory {
	var inv model.Inventory
	for _, ad := range a.adapters {
		info := ad.Detect()
		if info.Present {
			list, err := ad.List()
			if err != nil {
				info.LastError = err.Error()
			}
			inv.Sessions = append(inv.Sessions, list...)
		}
		inv.Tools = append(inv.Tools, info)
	}
	return inv
}

func (a *Agent) inventoryLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		inv := a.Inventory()
		b := mustJSON(inv)
		a.mu.Lock()
		changed := string(b) != a.lastInv
		a.mu.Unlock()
		if changed {
			if err := a.send(ctx, model.Envelope{Type: "inventory", Payload: b}); err == nil {
				a.mu.Lock()
				a.lastInv = string(b)
				a.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *Agent) handle(ctx context.Context, env model.Envelope) {
	reply := model.Envelope{Type: "response", ID: env.ID, Op: env.Op}
	var (
		out any
		err error
	)
	switch env.Op {
	case model.OpExport:
		var req model.ExportRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			out, err = a.export(ctx, req)
		}
	case model.OpImport:
		var req model.ImportRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			out, err = a.importBundle(ctx, req)
		}
	case model.OpDelete:
		var req model.DeleteRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			out, err = a.delete(req)
		}
	case model.OpFolderScan, model.OpFolderCheck, model.OpFolderExport, model.OpFolderImport:
		var req model.FolderRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			out, err = a.folderOp(ctx, env.Op, req)
		}
	case model.OpEnvScan, model.OpEnvExport, model.OpEnvImport, model.OpEnvFiles, model.OpEnvFetch:
		var req model.EnvRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			out, err = a.envOp(ctx, env.Op, req)
		}
	case model.OpInventory:
		out = a.Inventory()
	case model.OpUpdate:
		var req model.UpdateRequest
		if err = json.Unmarshal(env.Payload, &req); err == nil {
			var res model.UpdateResult
			res, err = a.selfUpdate(ctx, req)
			out = res
			if err == nil && res.Restarting {
				defer func() { go a.restart() }()
			}
		}
	default:
		err = fmt.Errorf("unsupported operation %q", env.Op)
	}
	if err != nil {
		reply.Error = err.Error()
		a.log.Warn("request failed", "op", env.Op, "err", err)
	} else {
		reply.Payload = mustJSON(out)
	}
	if err := a.send(ctx, reply); err != nil {
		a.log.Warn("reply failed", "err", err)
	}
	if (env.Op == model.OpImport || env.Op == model.OpDelete) && err == nil {
		// Push a fresh inventory so the dashboard sees the restored session.
		a.mu.Lock()
		a.lastInv = ""
		a.mu.Unlock()
		_ = a.send(ctx, model.Envelope{Type: "inventory", Payload: mustJSON(a.Inventory())})
	}
}

func (a *Agent) export(ctx context.Context, req model.ExportRequest) (model.ExportResult, error) {
	ad, ok := a.adapters[req.Tool]
	if !ok {
		return model.ExportResult{}, fmt.Errorf("unknown tool %q", req.Tool)
	}
	a.busy.Lock()
	defer a.busy.Unlock()
	tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
	w, err := bundle.NewWriter(tmp)
	if err != nil {
		return model.ExportResult{}, err
	}
	meta, extra, err := ad.Export(req.SessionID, w)
	if err != nil {
		w.Abort()
		return model.ExportResult{}, err
	}
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	info := ad.Detect()
	if err := w.Close(bundle.Manifest{
		Tool: req.Tool, ToolVersion: info.Version, SessionID: req.SessionID, ProjectPath: meta.ProjectPath,
		Home: home, SourceDevice: host, SourceOS: runtime.GOOS, Meta: meta, Extra: extra,
	}); err != nil {
		os.Remove(tmp)
		return model.ExportResult{}, err
	}
	defer os.Remove(tmp)
	sum, size, err := a.upload(ctx, tmp, req.TransferID)
	if err != nil {
		return model.ExportResult{}, err
	}
	return model.ExportResult{Sha256: sum, Size: size, Meta: meta}, nil
}

// upload sends a file to a server-issued transfer slot.
func (a *Agent) upload(ctx context.Context, file, transferID string) (string, int64, error) {
	sum, size, err := bundle.HashFile(file)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodPut, a.base()+"/api/agent/transfers/"+transferID, f)
	hreq.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	hreq.Header.Set("X-Content-Sha256", sum)
	hreq.ContentLength = size
	resp, err := a.http.Do(hreq)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", 0, fmt.Errorf("upload: %s %s", resp.Status, msg)
	}
	return sum, size, nil
}

// download fetches a blob into a temp file and checks its hash.
func (a *Agent) download(ctx context.Context, sha string) (string, error) {
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/api/agent/blobs/"+sha, nil)
	hreq.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	resp, err := a.http.Do(hreq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("download: %s", resp.Status)
	}
	tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, resp.Body)
	f.Close()
	if err == nil {
		var sum string
		if sum, _, err = bundle.HashFile(tmp); err == nil && sum != sha {
			err = errors.New("checksum mismatch; refusing to use the download")
		}
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// folderOp runs the project-folder operations. Paths are confined to this
// user's home by the folder package.
func (a *Agent) folderOp(ctx context.Context, op string, req model.FolderRequest) (any, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch op {
	case model.OpFolderScan:
		return folder.ScanFolder(req.Path, home, req.Mode, req.Exclude...)
	case model.OpFolderCheck:
		return folder.CheckFolder(req.Path, home)
	case model.OpFolderExport:
		a.busy.Lock()
		defer a.busy.Unlock()
		tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp)
		sc, err := folder.PackExcluding(req.Path, home, req.Mode, req.Exclude, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
		sum, size, err := a.upload(ctx, tmp, req.TransferID)
		if err != nil {
			return nil, err
		}
		return folder.Export{Sha256: sum, Size: size, Scan: sc}, nil
	case model.OpFolderImport:
		a.busy.Lock()
		defer a.busy.Unlock()
		tmp, err := a.download(ctx, req.BlobSha256)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp)
		f, err := os.Open(tmp)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return folder.Unpack(f, req.Path, home, req.IfExists)
	}
	return nil, fmt.Errorf("unsupported operation %q", op)
}

// envOp backs up and restores the tools' own setup (skills, plugins,
// settings...). Which files that covers is fixed by the agentenv package.
func (a *Agent) envOp(ctx context.Context, op string, req model.EnvRequest) (any, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch op {
	case model.OpEnvScan:
		if req.Tool != "" {
			sc, err := agentenv.ScanTool(home, req.Tool)
			return []agentenv.Scan{sc}, err
		}
		return agentenv.ScanAll(home), nil
	case model.OpEnvExport:
		a.busy.Lock()
		defer a.busy.Unlock()
		tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp)
		sc, err := agentenv.Pack(home, req.Tool, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
		sum, size, err := a.upload(ctx, tmp, req.TransferID)
		if err != nil {
			return nil, err
		}
		return agentenv.Export{Sha256: sum, Size: size, Scan: sc}, nil
	case model.OpEnvFiles:
		return agentenv.ListFiles(home, req.Tool)
	case model.OpEnvFetch:
		// Read only: no busy lock, so browsing never waits behind a restore.
		if req.TransferID == "" {
			return nil, errors.New("no transfer id")
		}
		tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp)
		sc, err := agentenv.PackPaths(home, req.Tool, req.Paths, req.TransferID, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
		sum, size, err := a.upload(ctx, tmp, req.TransferID)
		if err != nil {
			return nil, err
		}
		return agentenv.Export{Sha256: sum, Size: size, Scan: sc}, nil
	case model.OpEnvImport:
		if !req.DryRun {
			a.busy.Lock()
			defer a.busy.Unlock()
		}
		tmp, err := a.download(ctx, req.BlobSha256)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp)
		f, err := os.Open(tmp)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return agentenv.Import(f, home, agentenv.ImportRequest{Tool: req.Tool, Items: req.Items, Mode: req.Mode, DryRun: req.DryRun})
	}
	return nil, fmt.Errorf("unsupported operation %q", op)
}

func (a *Agent) importBundle(ctx context.Context, req model.ImportRequest) (model.ImportResult, error) {
	ad, ok := a.adapters[req.Tool]
	if !ok {
		return model.ImportResult{}, fmt.Errorf("unknown tool %q", req.Tool)
	}
	if !req.DryRun {
		a.busy.Lock()
		defer a.busy.Unlock()
	}
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/api/agent/blobs/"+req.BlobSha256, nil)
	hreq.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	resp, err := a.http.Do(hreq)
	if err != nil {
		return model.ImportResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return model.ImportResult{}, fmt.Errorf("download: %s", resp.Status)
	}
	tmp := filepath.Join(os.TempDir(), "cac-"+ids.Token(8)+".tgz")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return model.ImportResult{}, err
	}
	_, err = io.Copy(f, resp.Body)
	f.Close()
	defer os.Remove(tmp)
	if err != nil {
		return model.ImportResult{}, err
	}
	sum, _, err := bundle.HashFile(tmp)
	if err != nil {
		return model.ImportResult{}, err
	}
	if sum != req.BlobSha256 {
		return model.ImportResult{}, errors.New("bundle checksum mismatch; refusing to import")
	}
	b, err := bundle.ReadFile(tmp)
	if err != nil {
		return model.ImportResult{}, err
	}
	if b.Manifest.Tool != req.Tool {
		return model.ImportResult{}, fmt.Errorf("bundle is for %s, not %s", b.Manifest.Tool, req.Tool)
	}
	return ad.Import(b, req)
}

func (a *Agent) delete(req model.DeleteRequest) (model.DeleteResult, error) {
	ad, ok := a.adapters[req.Tool]
	if !ok {
		return model.DeleteResult{}, fmt.Errorf("unknown tool %q", req.Tool)
	}
	if req.ExpectFingerprint == "" {
		return model.DeleteResult{}, errors.New("refusing to delete without the fingerprint of the verified copy")
	}
	a.busy.Lock()
	defer a.busy.Unlock()
	return ad.Delete(req)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// ErrRejected means the server answered but doesn't know this device (it was
// removed from the dashboard, or this is a different server).
var ErrRejected = errors.New("the server doesn't know this device")

// Check asks the server at base (the enrolled one when empty) whether it
// still accepts this device, and returns the name it has for it.
func Check(cfg Config, base string) (string, error) {
	if base == "" {
		base = cfg.Server
	}
	base = strings.TrimRight(base, "/")
	req, err := http.NewRequest(http.MethodGet, base+"/api/agent/check", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401, 404:
		return "", ErrRejected
	default:
		return "", fmt.Errorf("%s answered %s", base, resp.Status)
	}
	var out struct {
		Name string `json:"name"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out)
	return out.Name, nil
}
