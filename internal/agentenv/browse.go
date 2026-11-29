package agentenv

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Browsing: list the files of a tool's environment and pick parts of it,
// live on a device or from a stored backup. The same profile limits apply:
// only files a backup would contain can be listed or fetched.

// MCPFile is the path under which Claude Code's MCP servers appear in
// listings and archives (they are cut out of ~/.claude.json).
const MCPFile = mcpEntry

// MaxListed caps a file listing.
const MaxListed = 20_000

// File is one entry of a tool's environment.
type File struct {
	Path    string `json:"path"` // relative to the tool's folder, slash separated
	Item    string `json:"item"` // the top-level item it belongs to
	Kind    string `json:"kind"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	Dir     bool   `json:"dir,omitempty"`
	Link    string `json:"link,omitempty"`
	ModTime int64  `json:"modTime,omitempty"` // Unix ms
}

// Listing is a tool's environment, file by file.
type Listing struct {
	Scan      Scan   `json:"scan"`
	Files     []File `json:"files"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ListFiles lists every file a backup of the tool would contain.
func ListFiles(home, tool string) (Listing, error) {
	p, err := Lookup(home, tool)
	if err != nil {
		return Listing{}, err
	}
	ents, sc, mcp, err := p.collect(home)
	if err != nil {
		return Listing{Scan: sc}, err
	}
	l := Listing{Scan: sc, Files: []File{}}
	if mcp != nil {
		l.Files = append(l.Files, File{Path: MCPFile, Item: mcpItem, Kind: KindMCP, Size: int64(len(mcp)), Mode: "-rw-------"})
	}
	for _, e := range ents {
		if len(l.Files) >= MaxListed {
			l.Truncated = true
			break
		}
		it := sc.Items[e.item]
		f := File{Path: e.rel, Item: it.Name, Kind: it.Kind, Mode: e.info.Mode().String(), ModTime: e.info.ModTime().UnixMilli(), Dir: e.info.IsDir()}
		if e.info.Mode().IsRegular() {
			f.Size = e.info.Size()
		}
		if e.info.Mode()&fs.ModeSymlink != 0 {
			f.Link = linkTarget(p.Root, e.rel)
		}
		l.Files = append(l.Files, f)
	}
	return l, nil
}

// CleanPaths checks the paths a caller picked: relative, inside the tool's
// folder. "." (or an empty list) means everything. Item names such as
// "MCP servers" are accepted as they are.
func CleanPaths(paths []string) ([]string, error) {
	var out []string
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == mcpItem {
			out = append(out, p)
			continue
		}
		if p == "" || strings.ContainsRune(p, 0) || strings.Contains(p, `\`) {
			return nil, fmt.Errorf("bad path %q", raw)
		}
		p = path.Clean(strings.TrimPrefix(p, "./"))
		if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
			return nil, fmt.Errorf("path %q must be relative to the tool's folder", raw)
		}
		if p == "." {
			return nil, nil
		}
		out = append(out, p)
	}
	return out, nil
}

// pathFilter reports whether an archive name is picked by paths (nil picks
// everything). A path picks itself and everything under it.
func pathFilter(paths []string) func(name string) bool {
	if len(paths) == 0 {
		return func(string) bool { return true }
	}
	return func(name string) bool {
		for _, p := range paths {
			if name == p || strings.HasPrefix(name, p+"/") || (p == mcpItem && name == mcpEntry) {
				return true
			}
		}
		return false
	}
}

// PackPaths packs only the picked files of a tool's environment. The nonce
// goes into the archive's manifest so a fetch never shares a stored file
// with a backup.
func PackPaths(home, tool string, paths []string, nonce string, w io.Writer) (Scan, error) {
	paths, err := CleanPaths(paths)
	if err != nil {
		return Scan{}, err
	}
	return packEnv(home, tool, paths, nonce, w)
}

// itemOf names the item an archive entry belongs to.
func itemOf(name string) string {
	if name == mcpEntry {
		return mcpItem
	}
	return strings.SplitN(name, "/", 2)[0]
}

// archiveEntries walks an environment archive, calling fn for each entry
// other than the manifest. The manifest comes first in archives we write.
func archiveEntries(r io.Reader, fn func(meta *Scan, hdr *tar.Header, name string, tr io.Reader) error) (Scan, error) {
	var meta Scan
	gz, err := gzip.NewReader(r)
	if err != nil {
		return meta, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return meta, nil
		}
		if err != nil {
			return meta, err
		}
		name := path.Clean(strings.TrimSuffix(hdr.Name, "/"))
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return meta, fmt.Errorf("unsafe entry %q", hdr.Name)
		}
		if name == metaEntry {
			b, err := io.ReadAll(io.LimitReader(tr, 4<<20))
			if err != nil {
				return meta, err
			}
			_ = json.Unmarshal(b, &meta)
			continue
		}
		if never[path.Base(name)] {
			continue
		}
		if err := fn(&meta, hdr, name, tr); err != nil {
			return meta, err
		}
	}
}

func kindOf(meta *Scan, item string) string {
	for _, it := range meta.Items {
		if it.Name == item {
			return it.Kind
		}
	}
	return ""
}

// ListArchive lists the files in an environment archive.
func ListArchive(r io.Reader) (Listing, error) {
	l := Listing{Files: []File{}}
	meta, err := archiveEntries(r, func(meta *Scan, hdr *tar.Header, name string, _ io.Reader) error {
		if len(l.Files) >= MaxListed {
			l.Truncated = true
			return nil
		}
		item := itemOf(name)
		f := File{Path: name, Item: item, Kind: kindOf(meta, item), Mode: hdr.FileInfo().Mode().String(), ModTime: hdr.ModTime.UnixMilli()}
		switch hdr.Typeflag {
		case tar.TypeDir:
			f.Dir = true
		case tar.TypeSymlink:
			f.Link = hdr.Linkname
		case tar.TypeReg:
			f.Size = hdr.Size
		default:
			return nil
		}
		if name == mcpEntry {
			f.ModTime = 0
		}
		l.Files = append(l.Files, f)
		return nil
	})
	l.Scan = meta
	sort.SliceStable(l.Files, func(a, b int) bool { return l.Files[a].Path < l.Files[b].Path })
	return l, err
}

// ErrNotFound means the path isn't in the environment.
var ErrNotFound = errors.New("no such file in this agent environment")

// ErrTooLarge means a file is bigger than the caller allowed.
var ErrTooLarge = errors.New("file too large")

// ArchiveFile returns one regular file from an archive, up to max bytes.
func ArchiveFile(r io.Reader, name string, max int64) (File, []byte, error) {
	clean, err := CleanPaths([]string{name})
	if err != nil {
		return File{}, nil, err
	}
	if len(clean) != 1 {
		return File{}, nil, errors.New("name one file")
	}
	want := clean[0]
	if want == mcpItem {
		want = mcpEntry
	}
	var out File
	var data []byte
	found := false
	_, err = archiveEntries(r, func(meta *Scan, hdr *tar.Header, n string, tr io.Reader) error {
		if found || n != want {
			return nil
		}
		found = true
		item := itemOf(n)
		out = File{Path: n, Item: item, Kind: kindOf(meta, item), Size: hdr.Size, Mode: hdr.FileInfo().Mode().String(), ModTime: hdr.ModTime.UnixMilli()}
		switch hdr.Typeflag {
		case tar.TypeReg:
		case tar.TypeDir:
			out.Dir, out.Size = true, 0
			return errors.New(n + " is a folder; list it, or download it as an archive")
		case tar.TypeSymlink:
			out.Link, out.Size = hdr.Linkname, 0
			return nil
		default:
			return ErrNotFound
		}
		if hdr.Size > max {
			return fmt.Errorf("%w: %s is %d bytes (the limit here is %d); download it as an archive", ErrTooLarge, n, hdr.Size, max)
		}
		b, err := io.ReadAll(io.LimitReader(tr, max+1))
		data = b
		return err
	})
	if err != nil {
		return out, nil, err
	}
	if !found {
		return out, nil, ErrNotFound
	}
	return out, data, nil
}

// FilterArchive copies the picked entries of an archive (and its manifest)
// into a new tar.gz, returning how many files it holds.
func FilterArchive(r io.Reader, paths []string, w io.Writer) (int, error) {
	paths, err := CleanPaths(paths)
	if err != nil {
		return 0, err
	}
	pick := pathFilter(paths)
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	wroteMeta := false
	n := 0
	_, err = archiveEntries(r, func(meta *Scan, hdr *tar.Header, name string, tr io.Reader) error {
		if !wroteMeta {
			wroteMeta = true
			b, _ := json.Marshal(meta)
			if err := writeFile(tw, metaEntry, b, 0o600, hdr.ModTime); err != nil {
				return err
			}
		}
		if !pick(name) {
			return nil
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			n++
			if _, err := io.Copy(tw, tr); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return n, err
	}
	if n == 0 {
		return 0, ErrNotFound
	}
	if err := tw.Close(); err != nil {
		return n, err
	}
	return n, gz.Close()
}

func linkTarget(root, rel string) string {
	t, _ := os.Readlink(filepath.Join(root, filepath.FromSlash(rel)))
	return t
}
