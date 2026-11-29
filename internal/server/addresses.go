package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Server addresses. CAC_PUBLIC_URL is the main address agents use;
// CAC_PUBLIC_URLS lists the others the server answers on (setup.sh fills it
// with every interface when the server listens on all of them), so the
// dashboard can offer the right one for each machine.

type ServerURL struct {
	URL     string `json:"url"`
	Label   string `json:"label"`
	Primary bool   `json:"primary,omitempty"`
	Current bool   `json:"current,omitempty"` // the address this browser is using
}

// ParseURLList splits a comma- or space-separated list into clean http(s)
// base URLs, dropping anything else.
func ParseURLList(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		u := cleanBaseURL(f)
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func cleanBaseURL(s string) string {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(s), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.Path
}

var tailnet = mustCIDR("100.64.0.0/10")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// urlLabel says in plain words which network an address belongs to.
func urlLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := u.Hostname()
	if strings.HasSuffix(h, ".ts.net") {
		return "Tailscale name"
	}
	if h == "localhost" {
		return "This machine only"
	}
	ip := net.ParseIP(h)
	switch {
	case ip == nil:
		if strings.HasSuffix(h, ".local") || !strings.Contains(h, ".") {
			return "Hostname on your network"
		}
		return "Hostname"
	case ip.IsLoopback():
		return "This machine only"
	case tailnet.Contains(ip):
		return "Tailscale"
	case ip.IsPrivate():
		return "Local network"
	case ip.IsLinkLocalUnicast():
		return "Link-local"
	default:
		return "Public address"
	}
}

// requestURL is the base URL this request reached the server at.
func requestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// configuredURLs is CAC_PUBLIC_URL followed by CAC_PUBLIC_URLS.
func (s *Server) configuredURLs() []string {
	return ParseURLList(s.cfg.PublicURL + "," + strings.Join(s.cfg.PublicURLs, ","))
}

// serverURLs lists the addresses to offer in install commands: the
// configured ones, then the one this browser is using if it isn't listed.
func (s *Server) serverURLs(r *http.Request) []ServerURL {
	cur := cleanBaseURL(requestURL(r))
	var out []ServerURL
	found := false
	for i, u := range s.configuredURLs() {
		x := ServerURL{URL: u, Label: urlLabel(u), Primary: i == 0}
		if sameHost(u, cur) {
			x.Current, found = true, true
		}
		out = append(out, x)
	}
	if !found && cur != "" {
		out = append(out, ServerURL{URL: cur, Label: urlLabel(cur), Primary: len(out) == 0, Current: true})
	}
	return out
}

func sameHost(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && strings.EqualFold(ua.Host, ub.Host)
}

// installURL is the server address baked into install.sh: the configured
// address the script was fetched through (keeping its scheme, e.g. https
// behind a proxy), else the address of the request itself, which the machine
// running the script evidently can reach.
func (s *Server) installURL(r *http.Request) string {
	cur := requestURL(r)
	for _, u := range s.configuredURLs() {
		if sameHost(u, cur) {
			return u
		}
	}
	if c := cleanBaseURL(cur); c != "" {
		return c
	}
	return s.publicURL(r)
}

// handleAgentCheck lets an installed agent confirm the server still knows it.
func (s *Server) handleAgentCheck(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(ctxKey("device")).(string)
	d, err := s.store.Device(id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]string{"deviceId": d.ID, "name": d.Name})
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}

// agentURLs are the addresses a machine may try, best first. Loopback ones
// are left out (on another machine they reach that machine itself) unless
// nothing else is configured.
func (s *Server) agentURLs(r *http.Request) []string {
	var out, loop []string
	for _, u := range s.serverURLs(r) {
		if isLoopbackURL(u.URL) {
			loop = append(loop, u.URL)
		} else {
			out = append(out, u.URL)
		}
	}
	if len(out) == 0 {
		return loop
	}
	return out
}

// installAllCommand tries each address in turn and runs the installer from
// the first one that answers with it. Wrapped in sh -c so it works from any
// login shell (zsh, fish, ...). code may be empty (update only).
func installAllCommand(urls []string, code string) string {
	if len(urls) == 1 {
		if code == "" {
			return "curl -fsSL " + urls[0] + "/install.sh | sh"
		}
		return "curl -fsSL " + urls[0] + "/install.sh | sh -s -- " + code
	}
	args := ""
	if code != "" {
		args = " -- " + code
	}
	return `sh -c 'for u in ` + strings.Join(urls, " ") + `; do s=$(curl -fsSL -m 5 "$u/install.sh" 2>/dev/null) && case $s in *"CodingAgentCenter agent installer"*) printf "%s\n" "$s" | sh -s` + args + `; exit;; esac; done; echo "None of the server addresses answered from this machine" >&2; exit 1'`
}
