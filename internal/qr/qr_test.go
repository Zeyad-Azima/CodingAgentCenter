package qr

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestVersionSelection(t *testing.T) {
	for _, tc := range []struct{ n, ver int }{{14, 1}, {15, 2}, {152, 8}, {153, 9}, {213, 10}} {
		c, err := Encode(strings.Repeat("a", tc.n))
		if err != nil || c.Version != tc.ver {
			t.Fatalf("len %d: version %v err %v, want %d", tc.n, c.Version, err, tc.ver)
		}
	}
	if _, err := Encode(strings.Repeat("a", 2400)); err != ErrTooLong {
		t.Fatal("expected ErrTooLong")
	}
}

// TestDump writes matrices for external cross-checking (QR_DUMP=file).
func TestDump(t *testing.T) {
	out := os.Getenv("QR_DUMP")
	if out == "" {
		t.Skip("set QR_DUMP")
	}
	inputs := []string{
		"hello",
		"otpauth://totp/CodingAgentCenter:admin?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=CodingAgentCenter&algorithm=SHA1&digits=6&period=30",
		strings.Repeat("The quick brown fox jumps over the lazy dog. ", 9),
		strings.Repeat("x", 600),
	}
	type rec struct {
		Text    string
		Version int
		Mask    int
		Rows    []string
	}
	var recs []rec
	for _, s := range inputs {
		c, err := Encode(s)
		if err != nil {
			t.Fatal(err)
		}
		r := rec{Text: s, Version: c.Version, Mask: c.Mask}
		for y := range c.Size {
			var b strings.Builder
			for x := range c.Size {
				if c.Dark(x, y) {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
			r.Rows = append(r.Rows, b.String())
		}
		recs = append(recs, r)
	}
	b, _ := json.Marshal(recs)
	os.WriteFile(out, b, 0o644)
}
