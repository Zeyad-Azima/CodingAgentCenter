//go:build unix

package server

import "syscall"

// diskSpace returns the total and available bytes of the filesystem at p.
func diskSpace(p string) (total, free uint64, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(p, &st) != nil {
		return 0, 0, false
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), true
}

// sameDevice reports whether two paths live on the same filesystem.
func sameDevice(a, b string) bool {
	var x, y syscall.Stat_t
	if syscall.Stat(a, &x) != nil || syscall.Stat(b, &y) != nil {
		return false
	}
	return x.Dev == y.Dev
}
