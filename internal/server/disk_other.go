//go:build !unix

package server

func diskSpace(string) (uint64, uint64, bool) { return 0, 0, false }

func sameDevice(a, b string) bool { return false }
