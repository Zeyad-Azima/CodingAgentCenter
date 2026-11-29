package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Self-update: the server sends the hash of its agent build over the
// authenticated WebSocket; the agent downloads that build, checks the hash,
// checks that it runs, swaps it in atomically next to the old binary (kept as
// cac-agent.prev) and re-executes itself. `cac-agent updates off` refuses
// updates on this device.

var (
	selfOnce sync.Once
	selfPath string
	selfHash string
	selfErr  error
)

// Executable returns the resolved path of the running binary.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// SelfSHA is the SHA-256 of the binary this process was started from.
func SelfSHA() (string, error) {
	selfOnce.Do(func() {
		selfPath, selfErr = Executable()
		if selfErr == nil {
			selfHash, selfErr = fileSHA(selfPath)
		}
	})
	return selfHash, selfErr
}

func fileSHA(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// updateBlocked says why this agent can't update itself, or "".
func (a *Agent) updateBlocked() string {
	if cfg, err := LoadConfig(); err == nil && cfg.NoUpdates {
		return "updates are turned off on this device (cac-agent updates on)"
	}
	if os.Getenv("CAC_AGENT_NO_UPDATES") != "" {
		return "updates are turned off by CAC_AGENT_NO_UPDATES"
	}
	if _, err := SelfSHA(); err != nil {
		return "can't read its own binary: " + err.Error()
	}
	dir := filepath.Dir(selfPath)
	f, err := os.CreateTemp(dir, ".cac-agent-check-*")
	if err != nil {
		return "can't write to " + dir + "; reinstall it in a folder you own, like ~/.local/bin"
	}
	f.Close()
	os.Remove(f.Name())
	return ""
}

func (a *Agent) selfUpdate(ctx context.Context, req model.UpdateRequest) (model.UpdateResult, error) {
	cur, err := SelfSHA()
	res := model.UpdateResult{From: cur}
	if err != nil {
		return res, err
	}
	if why := a.updateBlocked(); why != "" {
		return res, errors.New(why)
	}
	want := "/downloads/cac-agent-" + runtime.GOOS + "-" + runtime.GOARCH
	if req.Path != want {
		return res, fmt.Errorf("refusing %q: this device needs %s", req.Path, want)
	}
	if len(req.SHA256) != 64 || strings.Trim(strings.ToLower(req.SHA256), "0123456789abcdef") != "" {
		return res, errors.New("invalid hash")
	}
	if req.SHA256 == cur {
		res.Current = true
		return res, nil
	}
	if req.Size <= 0 || req.Size > 256<<20 {
		return res, errors.New("invalid size")
	}

	dctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	hreq, _ := http.NewRequestWithContext(dctx, http.MethodGet, a.base()+req.Path, nil)
	resp, err := a.http.Do(hreq)
	if err != nil {
		return res, fmt.Errorf("download: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return res, fmt.Errorf("download: %s", resp.Status)
	}
	dir := filepath.Dir(selfPath)
	tmp, err := os.CreateTemp(dir, ".cac-agent-new-*")
	if err != nil {
		return res, err
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, req.Size+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return res, fmt.Errorf("download: %v", err)
	}
	if n != req.Size || hex.EncodeToString(h.Sum(nil)) != req.SHA256 {
		return res, errors.New("the downloaded agent doesn't match the server's checksum; not installed")
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return res, err
	}
	// It must at least start on this machine.
	vctx, vcancel := context.WithTimeout(ctx, 20*time.Second)
	out, err := exec.CommandContext(vctx, tmp.Name(), "version").CombinedOutput()
	vcancel()
	if err != nil {
		return res, fmt.Errorf("the new agent doesn't run here (%v: %s); not installed", err, strings.TrimSpace(string(out)))
	}
	prev := selfPath + ".prev"
	os.Remove(prev)
	if err := os.Link(selfPath, prev); err != nil {
		a.log.Warn("couldn't keep the previous agent", "err", err)
	}
	if err := os.Rename(tmp.Name(), selfPath); err != nil {
		return res, err
	}
	keep = true
	res.Restarting = true
	a.log.Info("agent updated; restarting", "from", short(cur), "to", short(req.SHA256), "version", strings.TrimSpace(string(out)))
	return res, nil
}

// restart replaces this process with the new binary (same PID, so systemd
// and launchd see no exit).
func (a *Agent) restart() {
	time.Sleep(500 * time.Millisecond) // let the reply reach the server
	a.mu.Lock()
	if a.conn != nil {
		a.conn.CloseNow()
	}
	a.mu.Unlock()
	err := syscall.Exec(selfPath, os.Args, os.Environ())
	a.log.Error("restart after update failed; exiting so the service manager starts the new agent", "err", err)
	os.Exit(1)
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
