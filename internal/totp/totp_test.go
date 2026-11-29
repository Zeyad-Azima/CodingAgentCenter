package totp

import (
	"encoding/base32"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA1 vectors truncated to 6 digits.
func TestRFC6238(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	for _, tc := range []struct {
		unix int64
		want string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"}} {
		got, err := CodeAt(secret, tc.unix/Period)
		if err != nil || got != tc.want {
			t.Errorf("t=%d: got %s want %s (%v)", tc.unix, got, tc.want, err)
		}
	}
}

func TestVerifyReplayAndSkew(t *testing.T) {
	s := NewSecret()
	now := time.Unix(1_800_000_000, 0)
	prev, _ := CodeAt(s, Step(now)-1)
	step, ok := Verify(s, prev, now, 0)
	if !ok || step != Step(now)-1 {
		t.Fatal("previous step should be accepted")
	}
	if _, ok := Verify(s, prev, now, step); ok {
		t.Fatal("replayed code accepted")
	}
	far, _ := CodeAt(s, Step(now)-3)
	if _, ok := Verify(s, far, now, 0); ok {
		t.Fatal("code outside skew accepted")
	}
	if _, ok := Verify(s, "12345", now, 0); ok {
		t.Fatal("short code accepted")
	}
}
