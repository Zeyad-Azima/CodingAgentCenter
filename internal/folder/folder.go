// Package folder packs a project folder on one machine and unpacks it on
// another. It is deliberately conservative: only folders inside the user's
// home (and not the home itself) are read or written, existing files are
// never overwritten, and every write on the target goes through os.Root so
// nothing can land outside the target folder, not even through symlinks.
package folder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Modes choose which files travel.
const (
	ModeGit = "git" // what git would keep: tracked + untracked-not-ignored, plus .git
	ModeAll = "all" // everything except dependency and cache folders
)

// IfExists policies for a target folder that already has files.
const (
	IfExistsSkip       = "skip"        // leave it alone, write nothing
	IfExistsAddMissing = "add-missing" // add files that are not there yet; never overwrite
)

// Limits.
const (
	MaxFiles = 400_000
	MaxBytes = 16 << 30
)

// heavyDirs are skipped in ModeAll (and in ModeGit when git is unavailable).
var heavyDirs = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true, "__pycache__": true, ".pytest_cache": true,
	".mypy_cache": true, ".ruff_cache": true, ".tox": true, ".next": true, ".nuxt": true,
	".gradle": true, ".cache": true, ".terraform": true, ".parcel-cache": true, ".turbo": true,
}

// Scan describes what Pack would send.
type Scan struct {
	Path     string   `json:"path"`
	Mode     string   `json:"mode"` // the mode actually used
	Git      bool     `json:"git"`
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	Skipped  []string `json:"skipped,omitempty"` // paths left out, e.g. "web/node_modules/" (at most 200)
	Warnings []string `json:"warnings,omitempty"`
	// Fingerprint changes when any file that would be sent is added,
	// removed, resized, touched or has its mode changed. Backups use it to
	// skip unchanged folders without packing them.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Export is the agent's answer to a folder export: the uploaded blob and
// what it contains.
type Export struct {
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Scan   Scan   `json:"scan"`
}

// Check describes a target folder.
type Check struct {
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	IsDir   bool   `json:"isDir"`
	Entries int    `json:"entries"` // top-level entries; 0 means empty
}

// Result describes what Unpack did (or would do).
type Result struct {
	Path     string   `json:"path"`
	Created  bool     `json:"created"`  // the folder did not exist before
	Written  int      `json:"written"`  // files and links written
	Existing int      `json:"existing"` // left alone because they were already there
	Bytes    int64    `json:"bytes"`
	Skipped  bool     `json:"skipped"` // policy "skip" on a non-empty folder
	Warnings []string `json:"warnings,omitempty"`
}

// Guard checks that p is a plain absolute folder path inside home.
func Guard(p, home string) (string, error) {
	if p == "" || !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	p = filepath.Clean(p)
	home = filepath.Clean(home)
	if home == "" || home == "/" {
		return "", errors.New("this device has no usable home folder")
	}
	if p == home {
		return "", errors.New("the project is the home folder itself; folder transfer only works for project folders inside it")
	}
	if !strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the home folder %s; only folders inside it can be transferred", p, home)
	}
	// Resolve symlinks of the existing part of the path and check again.
	probe := p
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	if real, err := filepath.EvalSymlinks(probe); err == nil {
		rh, _ := filepath.EvalSymlinks(home)
		if rh == "" {
			rh = home
		}
		if real != rh && !strings.HasPrefix(real, rh+string(filepath.Separator)) {
			return "", fmt.Errorf("%s leads outside the home folder", p)
		}
	}
	return p, nil
}

type item struct {
	rel  string // slash separated
	info fs.FileInfo
}

// list returns the files to send, in a stable order.
func list(root, mode string, exclude []string) ([]item, Scan, error) {
	sc := Scan{Path: root, Mode: mode}
	ex, err := CompileExclude(exclude)
	if err != nil {
		return nil, sc, err
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, sc, err
	}
	if !st.IsDir() {
		return nil, sc, fmt.Errorf("%s is not a folder", root)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		sc.Git = true
	}
	if mode == ModeGit && !sc.Git {
		sc.Mode = ModeAll
		sc.Warnings = append(sc.Warnings, "Not a git repository, so dependency and cache folders are skipped instead of .gitignore rules.")
	}
	var gitBin string
	if sc.Mode == ModeGit {
		gitBin, _ = exec.LookPath("git")
		if gitBin == "" {
			sc.Mode = ModeAll
			sc.Warnings = append(sc.Warnings, "git is not installed here, so dependency and cache folders are skipped instead of .gitignore rules.")
		}
	}

	var out []item
	seen := map[string]bool{}
	skipped := map[string]bool{}
	add := func(rel string) {
		if seen[rel] {
			return
		}
		if hit := ex.Excluded(rel); hit != "" {
			skipped[hit] = true
			return
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return
		}
		m := info.Mode()
		if !m.IsRegular() && m&fs.ModeSymlink == 0 {
			return
		}
		seen[rel] = true
		out = append(out, item{rel, info})
	}
	walk := func(base string, skipHeavy bool, heavy map[string]bool) error {
		return filepath.WalkDir(filepath.Join(root, filepath.FromSlash(base)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entries are left out
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel != "." && ex.matchDir(rel) {
					skipped[rel+"/"] = true
					return filepath.SkipDir
				}
				if skipHeavy && heavyDirs[d.Name()] && rel != "." {
					if heavy != nil {
						heavy[rel+"/"] = true
					}
					return filepath.SkipDir
				}
				return nil
			}
			if len(out) > MaxFiles {
				return fmt.Errorf("more than %d files; pick a smaller folder", MaxFiles)
			}
			add(rel)
			return nil
		})
	}

	if sc.Mode == ModeGit {
		files, err := gitLines(gitBin, root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
		if err != nil {
			return nil, sc, fmt.Errorf("git ls-files: %w", err)
		}
		for _, f := range files {
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f)))
			if err != nil {
				continue // deleted in the working tree
			}
			if info.IsDir() { // a submodule
				if err := walk(f, true, nil); err != nil {
					return nil, sc, err
				}
				continue
			}
			add(f)
			if len(out) > MaxFiles {
				return nil, sc, fmt.Errorf("more than %d files; pick a smaller folder", MaxFiles)
			}
		}
		if err := walk(".git", false, nil); err != nil {
			return nil, sc, err
		}
		if ign, err := gitLines(gitBin, root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"); err == nil {
			for _, f := range ign {
				skipped[f] = true // git already collapses ignored folders to "dir/"
			}
		}
	} else {
		if err := walk(".", true, skipped); err != nil {
			return nil, sc, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", sc.Mode)
	for _, it := range out {
		sc.Files++
		if it.info.Mode().IsRegular() {
			sc.Bytes += it.info.Size()
		}
		if !volatileGit(it.rel) {
			fmt.Fprintf(h, "%s\x00%d\x00%d\x00%o\n", it.rel, it.info.Size(), it.info.ModTime().UnixNano(), it.info.Mode())
		}
	}
	sc.Fingerprint = hex.EncodeToString(h.Sum(nil))
	for n := range skipped {
		sc.Skipped = append(sc.Skipped, n)
	}
	// Shallow paths first: they explain the most.
	sort.Slice(sc.Skipped, func(i, j int) bool {
		a, b := strings.Count(strings.TrimSuffix(sc.Skipped[i], "/"), "/"), strings.Count(strings.TrimSuffix(sc.Skipped[j], "/"), "/")
		if a != b {
			return a < b
		}
		return sc.Skipped[i] < sc.Skipped[j]
	})
	if len(sc.Skipped) > 200 {
		sc.Skipped = sc.Skipped[:200]
	}
	if sc.Bytes > MaxBytes {
		return nil, sc, fmt.Errorf("the folder holds %d GiB; the limit is %d GiB", sc.Bytes>>30, MaxBytes>>30)
	}
	return out, sc, nil
}

// Exclude patterns, one per entry, like a simple .gitignore:
//
//	dist          any file or folder named dist, at any depth
//	*.log         any file or folder whose name matches the glob
//	build/        folders only
//	src/gen       with a slash: that path from the project root (globs per
//	              segment, e.g. data/*.csv)
//	/data         a leading slash anchors a single name to the root
//
// Patterns use path.Match syntax (*, ?, [..]); "**" is not supported.
type Exclude struct{ pats []excludePat }

type excludePat struct {
	glob     string
	anchored bool // contains a slash: matched against the path from the root
	dirOnly  bool
}

// CompileExclude checks and compiles exclude patterns.
func CompileExclude(list []string) (*Exclude, error) {
	e := &Exclude{}
	for _, raw := range list {
		p := strings.TrimSpace(raw)
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		x := excludePat{}
		if strings.HasSuffix(p, "/") {
			x.dirOnly = true
			p = strings.TrimRight(p, "/")
		}
		// A leading / (or ./) anchors the pattern to the project root.
		rooted := strings.HasPrefix(p, "/") || strings.HasPrefix(p, "./")
		p = strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
		if p == "" || p == "." {
			return nil, fmt.Errorf("exclude pattern %q matches the whole folder", raw)
		}
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." || seg == "" {
				return nil, fmt.Errorf("exclude pattern %q: use a path inside the project", raw)
			}
			if seg == "**" {
				return nil, fmt.Errorf("exclude pattern %q: ** isn't supported; a name without a slash already matches at any depth", raw)
			}
		}
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("exclude pattern %q: %v", raw, err)
		}
		x.glob, x.anchored = p, rooted || strings.Contains(p, "/")
		e.pats = append(e.pats, x)
	}
	return e, nil
}

func (e *Exclude) match(rel string, isDir bool) bool {
	if e == nil {
		return false
	}
	for _, p := range e.pats {
		if p.dirOnly && !isDir {
			continue
		}
		target := path.Base(rel)
		if p.anchored {
			target = rel
		}
		if ok, _ := path.Match(p.glob, target); ok {
			return true
		}
	}
	return false
}

// Inside .git only an explicit ".git" pattern applies: a name pattern like
// "objects" must not silently break the copied repository.
func (e *Exclude) matchDir(rel string) bool {
	if strings.HasPrefix(rel, ".git/") {
		return false
	}
	return e.match(rel, true)
}

// Excluded reports the excluded path that covers the file rel (the file
// itself or one of its folders, folders with a trailing slash), or "".
func (e *Exclude) Excluded(rel string) string {
	if e == nil || len(e.pats) == 0 {
		return ""
	}
	segs := strings.Split(rel, "/")
	if segs[0] == ".git" && len(segs) > 1 {
		if e.match(".git", true) {
			return ".git/"
		}
		return ""
	}
	for i := 1; i < len(segs); i++ {
		if d := strings.Join(segs[:i], "/"); e.match(d, true) {
			return d + "/"
		}
	}
	if e.match(rel, false) {
		return rel
	}
	return ""
}

// volatileGit are files git rewrites without any real change (git status
// refreshes the index; fetches touch FETCH_HEAD). They are still packed, but
// don't count as a change.
func volatileGit(rel string) bool {
	return rel == ".git/index" || rel == ".git/FETCH_HEAD" || (strings.HasPrefix(rel, ".git/") && strings.HasSuffix(rel, ".lock"))
}

func gitLines(bin, dir string, args ...string) ([]string, error) {
	cmd := exec.Command(bin, append([]string{"-C", dir, "-c", "core.quotepath=off"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var lines []string
	for _, l := range strings.Split(string(out), "\x00") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// ScanFolder reports what would be sent from p.
func ScanFolder(p, home, mode string, exclude ...string) (Scan, error) {
	p, err := Guard(p, home)
	if err != nil {
		return Scan{Path: p}, err
	}
	_, sc, err := list(p, mode, exclude)
	return sc, err
}

// safeLink reports whether a symlink target stays inside the folder.
func safeLink(rel, target string) bool {
	if target == "" || path.IsAbs(target) || filepath.IsAbs(target) {
		return false
	}
	joined := path.Clean(path.Join(path.Dir(rel), filepath.ToSlash(target)))
	return joined != ".." && !strings.HasPrefix(joined, "../")
}

// Pack writes the folder as tar.gz to w.
func Pack(p, home, mode string, w io.Writer) (Scan, error) {
	return PackExcluding(p, home, mode, nil, w)
}

// PackExcluding is Pack leaving out files matching the exclude patterns.
func PackExcluding(p, home, mode string, exclude []string, w io.Writer) (Scan, error) {
	p, err := Guard(p, home)
	if err != nil {
		return Scan{Path: p}, err
	}
	items, sc, err := list(p, mode, exclude)
	if err != nil {
		return sc, err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	links := 0
	for _, it := range items {
		full := filepath.Join(p, filepath.FromSlash(it.rel))
		m := it.info.Mode()
		hdr := &tar.Header{Name: it.rel, Mode: int64(m.Perm()), ModTime: it.info.ModTime(), Format: tar.FormatPAX}
		if m&fs.ModeSymlink != 0 {
			target, err := os.Readlink(full)
			if err != nil || !safeLink(it.rel, target) {
				links++
				continue
			}
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, target
			if err := tw.WriteHeader(hdr); err != nil {
				return sc, err
			}
			continue
		}
		f, err := os.Open(full)
		if err != nil {
			continue // vanished or unreadable since the listing
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			continue
		}
		hdr.Typeflag, hdr.Size = tar.TypeReg, st.Size()
		if err := tw.WriteHeader(hdr); err != nil {
			f.Close()
			return sc, err
		}
		_, err = io.CopyN(tw, f, st.Size())
		f.Close()
		if err != nil {
			return sc, fmt.Errorf("%s changed while it was being read: %w", it.rel, err)
		}
	}
	if links > 0 {
		sc.Warnings = append(sc.Warnings, fmt.Sprintf("%d symlink(s) pointing outside the folder were left out.", links))
	}
	if err := tw.Close(); err != nil {
		return sc, err
	}
	return sc, gz.Close()
}

// CheckFolder describes the target folder.
func CheckFolder(p, home string) (Check, error) {
	p, err := Guard(p, home)
	c := Check{Path: p}
	if err != nil {
		return c, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	c.Exists, c.IsDir = true, st.IsDir()
	if c.IsDir {
		ents, err := os.ReadDir(p)
		if err != nil {
			return c, err
		}
		c.Entries = len(ents)
	}
	return c, nil
}

// Unpack extracts a tar.gz from r into p. Existing files are never touched.
func Unpack(r io.Reader, p, home, ifExists string) (Result, error) {
	c, err := CheckFolder(p, home)
	res := Result{Path: c.Path}
	if err != nil {
		return res, err
	}
	if c.Exists && !c.IsDir {
		return res, fmt.Errorf("%s exists and is not a folder", p)
	}
	if c.Exists && c.Entries > 0 && ifExists != IfExistsAddMissing {
		res.Skipped = true
		return res, nil
	}
	if !c.Exists {
		if err := os.MkdirAll(c.Path, 0o755); err != nil {
			return res, err
		}
		res.Created = true
	}
	root, err := os.OpenRoot(c.Path)
	if err != nil {
		return res, err
	}
	defer root.Close()

	var created []string // for rollback when adding to an existing folder
	fail := func(e error) (Result, error) {
		if res.Created {
			os.RemoveAll(c.Path)
		} else {
			for i := len(created) - 1; i >= 0; i-- {
				root.Remove(created[i])
			}
		}
		return res, e
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fail(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var dirTimes []struct {
		name string
		t    time.Time
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(err)
		}
		name := path.Clean(hdr.Name)
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fail(fmt.Errorf("unsafe entry %q", hdr.Name))
		}
		local := filepath.FromSlash(name)
		if dir := filepath.Dir(local); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return fail(fmt.Errorf("create %s: %w", dir, err))
			}
		}
		if _, err := root.Lstat(local); err == nil {
			res.Existing++
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg:
			f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(hdr.Mode).Perm()|0o600)
			if err != nil {
				return fail(fmt.Errorf("write %s: %w", name, err))
			}
			created = append(created, local)
			n, err := io.Copy(f, tr)
			cerr := f.Close()
			if err != nil || cerr != nil {
				return fail(fmt.Errorf("write %s: %v %v", name, err, cerr))
			}
			_ = root.Chtimes(local, hdr.ModTime, hdr.ModTime)
			res.Bytes += n
			res.Written++
		case tar.TypeSymlink:
			if !safeLink(name, hdr.Linkname) {
				res.Warnings = append(res.Warnings, "skipped unsafe link "+name)
				continue
			}
			if err := root.Symlink(hdr.Linkname, local); err != nil {
				return fail(fmt.Errorf("link %s: %w", name, err))
			}
			created = append(created, local)
			res.Written++
		case tar.TypeDir:
			if err := root.MkdirAll(local, 0o755); err != nil {
				return fail(err)
			}
			dirTimes = append(dirTimes, struct {
				name string
				t    time.Time
			}{local, hdr.ModTime})
		}
	}
	for _, d := range dirTimes {
		_ = root.Chtimes(d.name, d.t, d.t)
	}
	return res, nil
}
