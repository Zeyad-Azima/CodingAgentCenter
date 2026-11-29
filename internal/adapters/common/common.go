// Package common holds the pieces shared by the adapters whose sessions are
// plain files (Codex CLI, Gemini CLI, Pi): safe multi-file writes with
// rollback, a scan cache keyed by size+mtime, and small string helpers.
package common

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/bundle"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Fingerprint is the cheap change detector stored in SessionMeta.
func Fingerprint(st fs.FileInfo) string {
	return fmt.Sprintf("%d-%d", st.Size(), st.ModTime().UnixNano())
}

// Cache remembers the scan of each session file until it changes.
type Cache struct {
	mu sync.Mutex
	m  map[string]model.SessionMeta
}

// Scan returns the cached meta for p, calling scan when p changed.
func (c *Cache) Scan(p string, scan func(string) (model.SessionMeta, error)) (model.SessionMeta, error) {
	st, err := os.Stat(p)
	if err != nil {
		return model.SessionMeta{}, err
	}
	fp := Fingerprint(st)
	c.mu.Lock()
	if m, ok := c.m[p]; ok && m.Fingerprint == fp {
		c.mu.Unlock()
		return m, nil
	}
	c.mu.Unlock()
	m, err := scan(p)
	if err != nil {
		return m, err
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]model.SessionMeta{}
	}
	c.m[p] = m
	c.mu.Unlock()
	return m, nil
}

// File is one file an import writes.
type File struct {
	Path string
	Data []byte
}

// WriteAll creates every file (never overwriting) and removes the ones it
// made if any write fails. It returns how many files were written.
func WriteAll(files []File) (int, error) {
	var done []string
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			os.Remove(done[i])
		}
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
			rollback()
			return 0, err
		}
		h, err := os.OpenFile(f.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			rollback()
			return 0, fmt.Errorf("write %s: %w", f.Path, err)
		}
		if _, err := h.Write(f.Data); err != nil {
			h.Close()
			rollback()
			return 0, err
		}
		if err := h.Close(); err != nil {
			rollback()
			return 0, err
		}
		done = append(done, f.Path)
	}
	return len(done), nil
}

// AddTree adds every regular file under dir to the bundle under prefix.
func AddTree(w *bundle.Writer, dir, prefix string) error {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return w.Add(prefix+"/"+filepath.ToSlash(rel), b)
	})
}

// SafeID rejects ids that could escape the storage folders.
func SafeID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// ShellQuote quotes s for a POSIX shell when it needs it.
func ShellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " '\"$`\\!&;|<>()*?[]{}~#") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Truncate collapses whitespace and shortens s to n runes.
func Truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// ProjectWarning is the standard warning when the target folder is missing.
func ProjectWarning(target, resume string) string {
	return fmt.Sprintf("Project folder %s does not exist on this device; the conversation will be restored but `%s` must be run from that path.", target, resume)
}
