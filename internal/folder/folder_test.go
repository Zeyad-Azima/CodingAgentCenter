package folder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

// project builds ~/proj with source, deps, an exec script and links.
func project(t *testing.T) (home, proj string) {
	home = t.TempDir()
	proj = filepath.Join(home, "proj")
	write(t, filepath.Join(proj, "main.go"), "package main", 0o644)
	write(t, filepath.Join(proj, "run.sh"), "#!/bin/sh\necho hi", 0o755)
	write(t, filepath.Join(proj, "docs", "a.md"), "doc", 0o644)
	write(t, filepath.Join(proj, "node_modules", "x", "i.js"), "dep", 0o644)
	write(t, filepath.Join(proj, ".env"), "SECRET=1", 0o600)
	os.Symlink("docs/a.md", filepath.Join(proj, "readme-link"))
	os.Symlink("/etc/passwd", filepath.Join(proj, "outside-link"))
	return
}

func pack(t *testing.T, proj, home, mode string) ([]byte, Scan) {
	t.Helper()
	var buf bytes.Buffer
	sc, err := Pack(proj, home, mode, &buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), sc
}

func TestGuard(t *testing.T) {
	home := t.TempDir()
	for _, bad := range []string{"", "relative/p", home, "/etc", filepath.Dir(home)} {
		if _, err := Guard(bad, home); err == nil {
			t.Errorf("Guard(%q) should fail", bad)
		}
	}
	os.Symlink("/etc", filepath.Join(home, "sneaky"))
	if _, err := Guard(filepath.Join(home, "sneaky", "x"), home); err == nil {
		t.Error("a symlink out of home must be refused")
	}
	if _, err := Guard(filepath.Join(home, "new", "proj"), home); err != nil {
		t.Errorf("a new folder inside home is fine: %v", err)
	}
}

func TestPackUnpackAll(t *testing.T) {
	home, proj := project(t)
	data, sc := pack(t, proj, home, ModeAll)
	if sc.Mode != ModeAll || !slices.Contains(sc.Skipped, "node_modules/") {
		t.Fatalf("scan: %+v", sc)
	}
	dst := filepath.Join(home, "copy", "proj")
	res, err := Unpack(bytes.NewReader(data), dst, home, IfExistsSkip)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Written != sc.Files-1 { // outside-link is dropped
		t.Fatalf("result %+v, scan %+v", res, sc)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "docs", "a.md")); string(b) != "doc" {
		t.Fatal("content")
	}
	if st, _ := os.Stat(filepath.Join(dst, "run.sh")); st.Mode().Perm()&0o100 == 0 {
		t.Fatal("exec bit lost")
	}
	if l, _ := os.Readlink(filepath.Join(dst, "readme-link")); l != "docs/a.md" {
		t.Fatalf("link %q", l)
	}
	if _, err := os.Lstat(filepath.Join(dst, "outside-link")); err == nil {
		t.Fatal("link out of the folder must not travel")
	}
	if _, err := os.Stat(filepath.Join(dst, "node_modules")); err == nil {
		t.Fatal("node_modules must be skipped")
	}

	// Non-empty target: skip writes nothing; add-missing never overwrites.
	write(t, filepath.Join(dst, "main.go"), "MINE", 0o644)
	os.Remove(filepath.Join(dst, "docs", "a.md"))
	res, err = Unpack(bytes.NewReader(data), dst, home, IfExistsSkip)
	if err != nil || !res.Skipped || res.Written != 0 {
		t.Fatalf("skip: %v %+v", err, res)
	}
	res, err = Unpack(bytes.NewReader(data), dst, home, IfExistsAddMissing)
	if err != nil || res.Written != 1 || res.Existing == 0 {
		t.Fatalf("add-missing: %v %+v", err, res)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "main.go")); string(b) != "MINE" {
		t.Fatal("an existing file was overwritten")
	}
}

func TestPackGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home, proj := project(t)
	write(t, filepath.Join(proj, ".gitignore"), "node_modules/\n.env\ndist/\n", 0o644)
	write(t, filepath.Join(proj, "dist", "bundle.js"), "built", 0o644)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", proj, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("add", "main.go", "docs")
	run("commit", "-qm", "init")
	write(t, filepath.Join(proj, "new-uncommitted.txt"), "wip", 0o644)

	data, sc := pack(t, proj, home, ModeGit)
	if sc.Mode != ModeGit || !sc.Git {
		t.Fatalf("scan %+v", sc)
	}
	for _, want := range []string{"node_modules/", ".env", "dist/"} {
		if !slices.Contains(sc.Skipped, want) {
			t.Errorf("skipped list %v lacks %s", sc.Skipped, want)
		}
	}
	dst := filepath.Join(home, "elsewhere")
	if _, err := Unpack(bytes.NewReader(data), dst, home, IfExistsSkip); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"new-uncommitted.txt", "run.sh", ".git/HEAD", "main.go"} {
		if _, err := os.Stat(filepath.Join(dst, p)); err != nil {
			t.Errorf("%s missing: %v", p, err)
		}
	}
	for _, p := range []string{".env", "dist", "node_modules"} {
		if _, err := os.Stat(filepath.Join(dst, p)); err == nil {
			t.Errorf("%s should be left out", p)
		}
	}
	out, err := exec.Command("git", "-C", dst, "log", "--oneline").Output()
	if err != nil || !strings.Contains(string(out), "init") {
		t.Fatalf("copied repo is not usable: %v %s", err, out)
	}
}

func tarball(t *testing.T, entries ...tar.Header) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		body := []byte("x")
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		h.Mode = 0o644
		tw.WriteHeader(&h)
		if h.Typeflag == tar.TypeReg {
			tw.Write(body)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestUnpackHostile(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	cases := map[string][]tar.Header{
		"dotdot":   {{Name: "../evil", Typeflag: tar.TypeReg}},
		"absolute": {{Name: "/tmp/evil", Typeflag: tar.TypeReg}},
		"via link": {{Name: "l", Typeflag: tar.TypeSymlink, Linkname: outside}, {Name: "l/evil", Typeflag: tar.TypeReg}},
		"rel link": {{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../../" + filepath.Base(outside)}, {Name: "l/evil", Typeflag: tar.TypeReg}},
	}
	for name, hs := range cases {
		dst := filepath.Join(home, "t-"+strings.ReplaceAll(name, " ", "-"))
		Unpack(bytes.NewReader(tarball(t, hs...)), dst, home, IfExistsSkip)
		if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
			t.Fatalf("%s: wrote outside the target", name)
		}
		if _, err := os.Stat(filepath.Join(home, "evil")); err == nil {
			t.Fatalf("%s: wrote outside the target", name)
		}
	}

	// A symlink that already exists in the target and points outside must
	// not be followed when adding files.
	dst := filepath.Join(home, "existing")
	os.MkdirAll(dst, 0o755)
	os.Symlink(outside, filepath.Join(dst, "data"))
	_, err := Unpack(bytes.NewReader(tarball(t, tar.Header{Name: "data/evil", Typeflag: tar.TypeReg}, tar.Header{Name: "ok.txt", Typeflag: tar.TypeReg})), dst, home, IfExistsAddMissing)
	if err == nil {
		t.Fatal("writing through an outside symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
		t.Fatal("followed an existing symlink out of the target")
	}
}

func TestFingerprint(t *testing.T) {
	home, proj := project(t)
	a, err := ScanFolder(proj, home, ModeAll)
	if err != nil || a.Fingerprint == "" {
		t.Fatal(err, a.Fingerprint)
	}
	b, _ := ScanFolder(proj, home, ModeAll)
	if a.Fingerprint != b.Fingerprint {
		t.Fatal("unchanged folder, different fingerprint")
	}
	// A dependency folder that isn't sent doesn't count.
	write(t, filepath.Join(proj, "node_modules", "y.js"), "dep", 0o644)
	if c, _ := ScanFolder(proj, home, ModeAll); c.Fingerprint != a.Fingerprint {
		t.Fatal("skipped folder changed the fingerprint")
	}
	write(t, filepath.Join(proj, "docs", "b.md"), "new", 0o644)
	if c, _ := ScanFolder(proj, home, ModeAll); c.Fingerprint == a.Fingerprint {
		t.Fatal("new file, same fingerprint")
	}
}

func TestExclude(t *testing.T) {
	if _, err := CompileExclude([]string{"../x"}); err == nil {
		t.Fatal("parent path accepted")
	}
	if _, err := CompileExclude([]string{"a/**/b"}); err == nil {
		t.Fatal("** accepted")
	}
	if _, err := CompileExclude([]string{"[bad"}); err == nil {
		t.Fatal("bad glob accepted")
	}
	if _, err := CompileExclude([]string{"/"}); err == nil {
		t.Fatal("whole folder accepted")
	}

	for _, mode := range []string{ModeAll, ModeGit} {
		home, proj := project(t)
		write(t, filepath.Join(proj, "dist", "app.js"), "built", 0o644)
		write(t, filepath.Join(proj, "src", "gen", "x.go"), "gen", 0o644)
		write(t, filepath.Join(proj, "src", "keep.go"), "keep", 0o644)
		write(t, filepath.Join(proj, "logs", "a.log"), "log", 0o644)
		write(t, filepath.Join(proj, "debug.log"), "log", 0o644)
		write(t, filepath.Join(proj, "build"), "a file named build", 0o644)
		if mode == ModeGit {
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "x"}} {
				c := exec.Command("git", args...)
				c.Dir = proj
				if out, err := c.CombinedOutput(); err != nil {
					t.Skipf("git: %v %s", err, out)
				}
			}
		}
		ex := []string{"dist", "src/gen", "*.log", "build/", "objects", "# a comment"}
		_, sc, err := list(proj, mode, ex)
		if err != nil {
			t.Fatal(err)
		}
		_ = home
		items, _, _ := list(proj, mode, ex)
		var names []string
		for _, it := range items {
			names = append(names, it.rel)
		}
		for _, gone := range []string{"dist/app.js", "src/gen/x.go", "logs/a.log", "debug.log"} {
			if slices.Contains(names, gone) {
				t.Errorf("%s: %s should be excluded", mode, gone)
			}
		}
		for _, kept := range []string{"src/keep.go", "build", "main.go"} {
			if !slices.Contains(names, kept) {
				t.Errorf("%s: %s should be kept (build/ is folders only)", mode, kept)
			}
		}
		if mode == ModeGit {
			hasObjects := false
			for _, n := range names {
				if strings.HasPrefix(n, ".git/objects/") {
					hasObjects = true
				}
			}
			if !hasObjects {
				t.Errorf("a name pattern must not reach inside .git")
			}
		}
		if !slices.Contains(sc.Skipped, "dist/") {
			t.Errorf("%s: skipped list %v", mode, sc.Skipped)
		}
		// Changing the list changes the fingerprint.
		_, sc2, _ := list(proj, mode, nil)
		if sc2.Fingerprint == sc.Fingerprint {
			t.Errorf("%s: exclusions didn't change the fingerprint", mode)
		}
	}
}
