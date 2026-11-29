package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// Blobs is a content-addressed file store: <root>/ab/cdef...
type Blobs struct{ root string }

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func NewBlobs(root string) (*Blobs, error) {
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o700); err != nil {
		return nil, err
	}
	return &Blobs{root: root}, nil
}

func (b *Blobs) Path(sha string) (string, error) {
	if !shaRe.MatchString(sha) {
		return "", errors.New("invalid blob id")
	}
	return filepath.Join(b.root, sha[:2], sha[2:]), nil
}

func (b *Blobs) Has(sha string) bool {
	p, err := b.Path(sha)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// Put stores r, verifying it hashes to wantSha when given. Returns sha, size.
func (b *Blobs) Put(r io.Reader, wantSha string, maxBytes int64) (string, int64, error) {
	tmp, err := os.CreateTemp(filepath.Join(b.root, "tmp"), "up-*")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, maxBytes+1))
	tmp.Close()
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, fmt.Errorf("upload exceeds %d bytes", maxBytes)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if wantSha != "" && wantSha != sum {
		return "", 0, errors.New("checksum mismatch")
	}
	dst, _ := b.Path(sum)
	if _, err := os.Stat(dst); err == nil {
		return sum, n, nil // dedup
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	return sum, n, os.Rename(tmp.Name(), dst)
}

// Remove deletes a blob.
func (b *Blobs) Remove(sha string) error {
	p, err := b.Path(sha)
	if err != nil {
		return err
	}
	return os.Remove(p)
}
