package rewrite

import (
	"strings"
	"testing"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

func TestBoundedProjectPath(t *testing.T) {
	rw := New(RulesFor("/home/alex/bAPI", "/Users/alex/dev/bAPI", []model.PathRule{{From: "/home/alex", To: "/Users/alex"}}))
	cases := map[string]string{
		"/home/alex/bAPI":                     "/Users/alex/dev/bAPI",
		"/home/alex/bAPI/server/main.go":      "/Users/alex/dev/bAPI/server/main.go",
		"/home/alex/bAPI-server/x":            "/Users/alex/bAPI-server/x",
		"cd /home/alex/bAPI && ls":            "cd /Users/alex/dev/bAPI && ls",
		"/home/alex":                          "/Users/alex",
		"/home/alexx/file":                    "/home/alexx/file",
		"~/.claude/projects/-home-alex-bAPI/": "~/.claude/projects/-Users-alex-dev-bAPI/",
		"-home-alex-bAPI-server":              "-Users-alex-bAPI-server",
	}
	for in, want := range cases {
		if got := rw.String(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestJSONPreservesNumbersAndHTML(t *testing.T) {
	rw := New([]Rule{{From: "/home/a/", To: "/Users/a/", Kind: "path"}})
	in := `{"cwd":"/home/a/p","n":12345678901234567890,"f":1.50,"html":"<b>&</b>"}`
	out := string(rw.JSON([]byte(in)))
	for _, want := range []string{`"/Users/a/p"`, `12345678901234567890`, `1.50`, `<b>&</b>`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}

func TestMapPath(t *testing.T) {
	rules := []model.PathRule{{From: "/home/alex", To: "/Users/alex"}, {From: "/home/alex/RT", To: "/Volumes/D/RT"}}
	if got := MapPath("/home/alex/RT/x", rules); got != "/Volumes/D/RT/x" {
		t.Error(got)
	}
	if got := MapPath("/home/alexx", rules); got != "/home/alexx" {
		t.Error(got)
	}
}
