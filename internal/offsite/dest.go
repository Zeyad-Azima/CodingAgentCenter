package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Object is one stored object.
type Object struct {
	Name string
	Size int64
}

// Dest is where encrypted objects are kept.
type Dest interface {
	// Put stores size bytes from r under name. sha256 is the hex digest of
	// the bytes (some services check it).
	Put(ctx context.Context, name string, r io.ReadSeeker, size int64, sha256 string) error
	Get(ctx context.Context, name string) (io.ReadCloser, error)
	Delete(ctx context.Context, name string) error
	// List returns every object whose name starts with prefix.
	List(ctx context.Context, prefix string) ([]Object, error)
	// Describe is a short human label ("bucket my-backups on s3.example.com").
	Describe() string
}

// ErrNotFound is returned by Get for a missing object.
var ErrNotFound = errors.New("not found")

var nameRe = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9]+)?(/[a-z0-9-]+(\.[a-z0-9]+)?)*$`)

func checkName(name string) error {
	if !nameRe.MatchString(name) || len(name) > 300 {
		return fmt.Errorf("invalid object name %q", name)
	}
	return nil
}

// ---------- folder ----------

// Folder keeps objects in a directory, e.g. a mounted NAS share or USB drive.
type Folder struct{ Root string }

func (f Folder) Describe() string { return "folder " + f.Root }

func (f Folder) path(name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	return filepath.Join(f.Root, filepath.FromSlash(name)), nil
}

func (f Folder) Put(ctx context.Context, name string, r io.ReadSeeker, size int64, _ string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".up-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		return err
	}
	n, err := io.Copy(tmp, r)
	if err == nil && n != size {
		err = fmt.Errorf("wrote %d of %d bytes", n, size)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (f Folder) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	p, err := f.path(name)
	if err != nil {
		return nil, err
	}
	fh, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return fh, err
}

func (f Folder) Delete(ctx context.Context, name string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (f Folder) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	dir := path.Dir(prefix + "x")
	base := filepath.Join(f.Root, filepath.FromSlash(dir))
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(f.Root, p)
		name := filepath.ToSlash(rel)
		if !strings.HasPrefix(name, prefix) || strings.Contains(name, "/.up-") {
			return nil
		}
		if info, err := d.Info(); err == nil {
			out = append(out, Object{Name: name, Size: info.Size()})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}
