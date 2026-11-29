// Package bundle reads and writes the portable session archive: a gzip'd tar
// whose first entry is manifest.json.
package bundle

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// FormatVersion is bumped on incompatible bundle changes.
const FormatVersion = 1

// MaxEntry caps a single file inside a bundle (defence against zip bombs).
const MaxEntry = 2 << 30

// Manifest describes a bundle.
type Manifest struct {
	Format       int               `json:"format"`
	Tool         string            `json:"tool"`
	ToolVersion  string            `json:"toolVersion,omitempty"`
	SessionID    string            `json:"sessionId"`
	ProjectPath  string            `json:"projectPath"`
	Home         string            `json:"home"`
	SourceDevice string            `json:"sourceDevice"`
	SourceOS     string            `json:"sourceOs"`
	CreatedAt    int64             `json:"createdAt"`
	Meta         model.SessionMeta `json:"meta"`
	Extra        map[string]string `json:"extra,omitempty"`
}

// Conversations maps each tool to the bundle entry that holds its
// conversation. Writers put it first so readers can stop early.
var Conversations = map[string]string{
	model.ToolClaudeCode: "claude/session.jsonl",
	model.ToolOpenCode:   "opencode/tables.json",
	model.ToolCodex:      "codex/rollout.jsonl",
	model.ToolGemini:     "gemini/session.jsonl",
	model.ToolPi:         "pi/session.jsonl",
}

func isConversation(name string) bool {
	for _, n := range Conversations {
		if n == name {
			return true
		}
	}
	return false
}

// Writer builds a bundle on disk.
type Writer struct {
	f     *os.File
	gz    *gzip.Writer
	tw    *tar.Writer
	files map[string][]byte
}

// NewWriter creates a bundle file at p.
func NewWriter(p string) (*Writer, error) {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Writer{f: f, files: map[string][]byte{}}, nil
}

// Add stages a file. Names are slash separated and relative.
func (w *Writer) Add(name string, data []byte) error {
	clean := path.Clean(name)
	if clean == "." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || clean == "manifest.json" {
		return fmt.Errorf("bundle: bad entry name %q", name)
	}
	w.files[clean] = data
	return nil
}

// Close writes the manifest and all staged files, then closes the file.
func (w *Writer) Close(m Manifest) error {
	m.Format = FormatVersion
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	w.gz = gzip.NewWriter(w.f)
	w.tw = tar.NewWriter(w.gz)
	mb, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := w.put("manifest.json", mb); err != nil {
		return err
	}
	names := make([]string, 0, len(w.files))
	for n := range w.files {
		names = append(names, n)
	}
	// The conversation goes first so readers that only need it (the viewer,
	// the search index) can stop early; the rest stays in a stable order.
	first := isConversation
	sort.Slice(names, func(i, j int) bool {
		if first(names[i]) != first(names[j]) {
			return first(names[i])
		}
		return names[i] < names[j]
	})
	for _, n := range names {
		if err := w.put(n, w.files[n]); err != nil {
			return err
		}
	}
	if err := w.tw.Close(); err != nil {
		return err
	}
	if err := w.gz.Close(); err != nil {
		return err
	}
	return w.f.Close()
}

// Abort discards the bundle.
func (w *Writer) Abort() {
	name := w.f.Name()
	w.f.Close()
	os.Remove(name)
}

func (w *Writer) put(name string, data []byte) error {
	hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := w.tw.Write(data)
	return err
}

// Bundle is a fully loaded archive.
type Bundle struct {
	Manifest Manifest
	Files    map[string][]byte
}

// Names returns entries under prefix, sorted.
func (b *Bundle) Names(prefix string) []string {
	var out []string
	for n := range b.Files {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Read loads a bundle from r.
func Read(r io.Reader) (*Bundle, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	b := &Bundle{Files: map[string][]byte{}}
	gotManifest := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := path.Clean(hdr.Name)
		if strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("bundle: unsafe entry %q", hdr.Name)
		}
		if hdr.Size > MaxEntry {
			return nil, fmt.Errorf("bundle: entry %q too large", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, MaxEntry))
		if err != nil {
			return nil, err
		}
		if clean == "manifest.json" {
			if err := json.Unmarshal(data, &b.Manifest); err != nil {
				return nil, fmt.Errorf("bundle: manifest: %w", err)
			}
			gotManifest = true
			continue
		}
		b.Files[clean] = data
	}
	if !gotManifest {
		return nil, errors.New("bundle: missing manifest")
	}
	if b.Manifest.Format != FormatVersion {
		return nil, fmt.Errorf("bundle: unsupported format %d", b.Manifest.Format)
	}
	return b, nil
}

// ReadEntry streams a bundle from disk and returns the first of names that
// it contains, without loading the other entries. Writers add the
// conversation first, so this usually stops after a few kilobytes even for
// bundles with hundreds of megabytes of file history.
func ReadEntry(p string, names ...string) (string, []byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", nil, err
	}
	defer gz.Close()
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", nil, fmt.Errorf("bundle: none of %v found", names)
		}
		if err != nil {
			return "", nil, err
		}
		clean := path.Clean(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || !want[clean] {
			continue
		}
		if hdr.Size > MaxEntry {
			return "", nil, fmt.Errorf("bundle: entry %q too large", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, MaxEntry))
		return clean, data, err
	}
}

// ReadFile loads a bundle from disk.
func ReadFile(p string) (*Bundle, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// HashFile returns the hex sha256 and size of a file.
func HashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
