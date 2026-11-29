// Package offsite keeps an encrypted copy of the backup store somewhere else:
// an S3-compatible bucket or a mounted folder (NAS, USB drive).
//
// Everything that leaves the server is encrypted with a key derived from a
// passphrase only the user knows. The destination sees random-looking object
// names and sizes, nothing else: not session names, paths, devices or even the
// content hashes of the backups.
//
// Format of an encrypted object ("CACX" v1):
//
//	magic "CACX\x01" | 32-byte random salt | chunks
//
// The object key is HKDF-SHA256(encKey, salt, "cac object v1 "+name), so every
// object has its own key and is bound to its name (swapping two objects fails
// to decrypt). The plaintext is split into 64 KiB chunks, each sealed with
// AES-256-GCM; the nonce is an 11-byte chunk counter plus a final-chunk flag,
// so reordering, dropping or truncating chunks is detected.
package offsite

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	magic      = "CACX\x01"
	saltLen    = 32
	chunkSize  = 64 << 10
	tagSize    = 16
	Iterations = 600_000 // PBKDF2-SHA256, OWASP 2023+ guidance
	MinPass    = 12

	HeaderName = "cac-offsite.json"
)

// ErrWrongPassphrase means the passphrase does not open this destination.
var ErrWrongPassphrase = errors.New("that passphrase doesn't open this off-site copy")

// ErrCorrupt means an object failed authentication: it was changed, cut short
// or belongs to a different name.
var ErrCorrupt = errors.New("off-site object is damaged or was tampered with")

// Header is stored in the clear at the destination. It holds what is needed to
// turn the passphrase into the key again, and a check value to tell a wrong
// passphrase apart quickly. It contains no secret.
type Header struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Check      string `json:"check"`
	CreatedAt  int64  `json:"createdAt"`
}

// Keys are derived from the master key.
type Keys struct {
	Master []byte
	enc    []byte
	name   []byte
	check  []byte
}

func derive(master []byte) (*Keys, error) {
	if len(master) != 32 {
		return nil, errors.New("bad key length")
	}
	k := &Keys{Master: master}
	var err error
	for _, x := range []struct {
		dst  *[]byte
		info string
	}{{&k.enc, "cac enc v1"}, {&k.name, "cac name v1"}, {&k.check, "cac check v1"}} {
		if *x.dst, err = hkdf.Key(sha256.New, master, nil, x.info, 32); err != nil {
			return nil, err
		}
	}
	return k, nil
}

func (k *Keys) checkValue() string {
	m := hmac.New(sha256.New, k.check)
	m.Write([]byte("cac-offsite check"))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// NewHeader creates a destination header and its keys from a new passphrase.
func NewHeader(pass string) (Header, *Keys, error) {
	if len([]rune(pass)) < MinPass {
		return Header{}, nil, fmt.Errorf("use at least %d characters for the passphrase", MinPass)
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	h := Header{Format: "cac-offsite", Version: 1, KDF: "pbkdf2-sha256", Iterations: Iterations,
		Salt: base64.StdEncoding.EncodeToString(salt), CreatedAt: time.Now().UnixMilli()}
	k, err := h.open(pass)
	if err != nil {
		return Header{}, nil, err
	}
	h.Check = k.checkValue()
	return h, k, nil
}

func (h Header) open(pass string) (*Keys, error) {
	if h.Format != "cac-offsite" || h.Version != 1 || h.KDF != "pbkdf2-sha256" {
		return nil, errors.New("this destination holds a format this server doesn't understand")
	}
	if h.Iterations < 100_000 || h.Iterations > 50_000_000 {
		return nil, errors.New("off-site header has an unreasonable key-derivation cost")
	}
	salt, err := base64.StdEncoding.DecodeString(h.Salt)
	if err != nil || len(salt) < 16 {
		return nil, errors.New("off-site header is damaged")
	}
	master, err := pbkdf2.Key(sha256.New, pass, salt, h.Iterations, 32)
	if err != nil {
		return nil, err
	}
	return derive(master)
}

// Unlock turns the passphrase into keys, or returns ErrWrongPassphrase.
func (h Header) Unlock(pass string) (*Keys, error) {
	k, err := h.open(pass)
	if err != nil {
		return nil, err
	}
	if !hmac.Equal([]byte(k.checkValue()), []byte(h.Check)) {
		return nil, ErrWrongPassphrase
	}
	return k, nil
}

// Matches reports whether saved keys belong to this header.
func (h Header) Matches(k *Keys) bool {
	return hmac.Equal([]byte(k.checkValue()), []byte(h.Check))
}

// KeysFromMaster restores keys saved earlier (Keys.Master).
func KeysFromMaster(master []byte) (*Keys, error) { return derive(master) }

// ParseHeader decodes a header object.
func ParseHeader(b []byte) (Header, error) {
	var h Header
	if err := json.Unmarshal(b, &h); err != nil {
		return h, errors.New("the off-site header file is not readable")
	}
	return h, nil
}

// BlobName is the object name for a backup blob. It hides the content hash.
func (k *Keys) BlobName(sha string) string {
	m := hmac.New(sha256.New, k.name)
	m.Write([]byte(sha))
	return "blobs/" + hex.EncodeToString(m.Sum(nil))
}

// EncryptedSize is the size of the object for n bytes of plaintext.
func EncryptedSize(n int64) int64 {
	chunks := n / chunkSize
	if n%chunkSize != 0 || n == 0 {
		chunks++
	}
	return int64(len(magic)+saltLen) + n + chunks*tagSize
}

func (k *Keys) aead(salt []byte, name string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, k.enc, salt, "cac object v1 "+name, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func nonce(counter uint64, last bool) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[3:11], counter)
	if last {
		n[11] = 1
	}
	return n
}

// Encrypt writes the encrypted form of r to w, bound to name.
func (k *Keys) Encrypt(w io.Writer, r io.Reader, name string) error {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	a, err := k.aead(salt, name)
	if err != nil {
		return err
	}
	if _, err := w.Write(append([]byte(magic), salt...)); err != nil {
		return err
	}
	br := bufio.NewReaderSize(r, chunkSize+1)
	buf := make([]byte, chunkSize)
	out := make([]byte, 0, chunkSize+tagSize)
	for ctr := uint64(0); ; ctr++ {
		n, err := io.ReadFull(br, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		last := n < chunkSize
		if !last { // a full chunk: last only if nothing follows
			if _, perr := br.Peek(1); perr == io.EOF {
				last = true
			} else if perr != nil {
				return perr
			}
		}
		out = a.Seal(out[:0], nonce(ctr, last), buf[:n], nil)
		if _, err := w.Write(out); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}

// Decrypt writes the plaintext of an object made by Encrypt for name.
// Nothing unauthenticated is written: each chunk is checked before it is
// passed on, and a missing final chunk is an error.
func (k *Keys) Decrypt(w io.Writer, r io.Reader, name string) error {
	head := make([]byte, len(magic)+saltLen)
	if _, err := io.ReadFull(r, head); err != nil || string(head[:len(magic)]) != magic {
		return ErrCorrupt
	}
	a, err := k.aead(head[len(magic):], name)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(r, chunkSize+tagSize+1)
	buf := make([]byte, chunkSize+tagSize)
	out := make([]byte, 0, chunkSize)
	for ctr := uint64(0); ; ctr++ {
		n, err := io.ReadFull(br, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		if n < tagSize {
			return ErrCorrupt
		}
		last := n < len(buf)
		if !last {
			if _, perr := br.Peek(1); perr == io.EOF {
				last = true
			} else if perr != nil {
				return perr
			}
		}
		out, err = a.Open(out[:0], nonce(ctr, last), buf[:n], nil)
		if err != nil {
			return ErrCorrupt
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}
