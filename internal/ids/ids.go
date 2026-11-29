// Package ids generates identifiers without third-party dependencies.
package ids

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// UUID returns a random RFC 4122 version 4 UUID.
func UUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Token returns n random bytes hex encoded.
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Base62 returns a random base62 string of length n.
func Base62(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	var sb strings.Builder
	for _, c := range b {
		sb.WriteByte(base62[int(c)%len(base62)])
	}
	return sb.String()
}

// EnrollCode returns a human friendly one-time code like "K7QD-93XM".
func EnrollCode() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, 0, 9)
	for i, c := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, alphabet[int(c)%len(alphabet)])
	}
	return string(out)
}

// Reroll keeps the prefix and time-ordered head of an OpenCode style id
// (e.g. "ses_eb3e1d261ffeBYqa16flAhINK2") and replaces the random tail, so the
// new id sorts next to the original but cannot collide with it.
func Reroll(id string) string {
	us := strings.IndexByte(id, '_')
	if us < 0 || len(id) < us+14 {
		return id + Base62(6)
	}
	headEnd := us + 1 + 12 // prefix_ + 12 hex chars of time/counter
	tail := len(id) - headEnd
	if tail < 6 {
		tail = 14
	}
	return id[:headEnd] + Base62(tail)
}
