package server

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseURLList(t *testing.T) {
	got := ParseURLList(" http://a:1/ ,https://b.ts.net, ftp://x, javascript:alert(1), http://u:p@h:1, http://a:1 http://c:3?q=1 http://d:4")
	want := []string{"http://a:1", "https://b.ts.net", "http://d:4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestURLLabel(t *testing.T) {
	for in, want := range map[string]string{
		"http://100.101.102.103:8420": "Tailscale",
		"http://192.168.1.5:8420":     "Local network",
		"http://127.0.0.1:8420":       "This machine only",
		"http://box.tail1.ts.net:1":   "Tailscale name",
		"http://box.local:1":          "Hostname on your network",
		"https://cac.example.com":     "Hostname",
		"http://8.8.8.8:1":            "Public address",
	} {
		if got := urlLabel(in); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestServerURLsAndInstallURL(t *testing.T) {
	s := &Server{cfg: Config{PublicURL: "https://cac.example.com", PublicURLs: []string{"http://192.168.1.5:8420", "http://100.64.1.2:8420"}}}

	r := httptest.NewRequest("GET", "http://192.168.1.5:8420/install.sh", nil)
	if got := s.installURL(r); got != "http://192.168.1.5:8420" {
		t.Fatalf("install via LAN: %s", got)
	}
	// Through the proxy the request itself is plain http, but the configured
	// https address must win.
	r = httptest.NewRequest("GET", "http://cac.example.com/install.sh", nil)
	if got := s.installURL(r); got != "https://cac.example.com" {
		t.Fatalf("install via proxy: %s", got)
	}
	// An address that isn't listed still reached the server.
	r = httptest.NewRequest("GET", "http://127.0.0.1:8420/install.sh", nil)
	if got := s.installURL(r); got != "http://127.0.0.1:8420" {
		t.Fatalf("install via unlisted: %s", got)
	}

	urls := s.serverURLs(r)
	if len(urls) != 4 || !urls[0].Primary || urls[3].URL != "http://127.0.0.1:8420" || !urls[3].Current {
		t.Fatalf("urls: %+v", urls)
	}
	r = httptest.NewRequest("GET", "http://100.64.1.2:8420/api/settings", nil)
	urls = s.serverURLs(r)
	if len(urls) != 3 || !urls[2].Current || urls[2].Label != "Tailscale" {
		t.Fatalf("urls: %+v", urls)
	}
}

func TestInstallScriptAndAgentCheck(t *testing.T) {
	s, h := newTestServer(t)
	s.cfg.PublicURLs = []string{"http://10.0.0.9:8420"}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://10.0.0.9:8420/install.sh", nil))
	if !strings.Contains(w.Body.String(), `SERVER="http://10.0.0.9:8420"`) || !strings.Contains(w.Body.String(), "use-server") {
		t.Fatalf("install.sh: %.300s", w.Body.String())
	}

	s.store.CreateEnrollCode("CODE-1", time.Hour)
	s.store.Enroll("CODE-1", "dev1", "tok-1", "box", "box", "linux", "amd64", "/home/u")
	req := httptest.NewRequest("GET", "/api/agent/check", nil)
	req.Header.Set("Authorization", "Bearer tok-1")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"box"`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	req = httptest.NewRequest("GET", "/api/agent/check", nil)
	req.Header.Set("Authorization", "Bearer nope")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("bad token: %d", w.Code)
	}
}

// The all-addresses command must skip addresses that fail or answer with
// something other than the installer, and run the first real one.
func TestInstallAllCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	fake := `#!/bin/sh
for a; do u=$a; done
case $u in
  http://dead*) exit 7 ;;
  http://other*) echo "<html>some other service</html>" ;;
  http://good*) printf '#!/bin/sh\n# CodingAgentCenter agent installer\necho "ran from good with $1"\n' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(cmd string) (string, error) {
		c := exec.Command("sh", "-c", cmd)
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	out, err := run(installAllCommand([]string{"http://dead:1", "http://other:1", "http://good:1"}, "AB12-CD34"))
	if err != nil || out != "ran from good with AB12-CD34" {
		t.Fatalf("got %q, %v", out, err)
	}
	out, err = run(installAllCommand([]string{"http://dead:1", "http://other:1"}, ""))
	if err == nil || !strings.Contains(out, "None of the server addresses answered") {
		t.Fatalf("got %q, %v", out, err)
	}
	if got := installAllCommand([]string{"http://a:1"}, "X"); got != "curl -fsSL http://a:1/install.sh | sh -s -- X" {
		t.Fatal(got)
	}
}
