//go:build !windows

package server

import (
	"os"
	"syscall"
)

// private reports whether dir belongs to this user and nobody else can write to
// it. The temp directory is shared, and remembered preferences name a
// kubeconfig that may run commands.
func private(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
