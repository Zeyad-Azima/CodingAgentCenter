// Package procs answers "is this tool running, and in which directory?" on
// Linux and macOS without third-party dependencies.
package procs

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Proc is a running process.
type Proc struct {
	PID  int
	Comm string
	Cwd  string
}

// Alive reports whether pid exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// Find returns processes whose command name (basename) matches any of names.
// Cwd is filled when it can be read.
func Find(names ...string) []Proc {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	if runtime.GOOS == "linux" {
		return findLinux(want)
	}
	return findPS(want)
}

func findLinux(want map[string]bool) []Proc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []Proc
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		base := "/proc/" + e.Name()
		comm := ""
		if b, err := os.ReadFile(base + "/cmdline"); err == nil && len(b) > 0 {
			argv0 := string(bytes.SplitN(b, []byte{0}, 2)[0])
			comm = filepath.Base(argv0)
			// node-based CLIs: look at argv[1] too ("node /path/claude").
			if (comm == "node" || comm == "bun") && !want[comm] {
				parts := bytes.Split(b, []byte{0})
				if len(parts) > 1 {
					if c := filepath.Base(string(parts[1])); want[c] {
						comm = c
					}
				}
			}
		}
		if !want[comm] {
			continue
		}
		cwd, _ := os.Readlink(base + "/cwd")
		out = append(out, Proc{PID: pid, Comm: comm, Cwd: cwd})
	}
	return out
}

func findPS(want map[string]bool) []Proc {
	out, err := exec.Command("ps", "-axo", "pid=,comm=").Output()
	if err != nil {
		return nil
	}
	var procs []Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		comm := filepath.Base(strings.Join(f[1:], " "))
		if !want[comm] {
			continue
		}
		procs = append(procs, Proc{PID: pid, Comm: comm, Cwd: cwdDarwin(pid)})
	}
	return procs
}

func cwdDarwin(pid int) string {
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n") {
			return l[1:]
		}
	}
	return ""
}

// InDir reports whether any of procs has its cwd at or below dir.
func InDir(ps []Proc, dir string) bool {
	dir = strings.TrimRight(dir, "/")
	for _, p := range ps {
		if p.Cwd == dir || strings.HasPrefix(p.Cwd, dir+"/") {
			return true
		}
	}
	return false
}
