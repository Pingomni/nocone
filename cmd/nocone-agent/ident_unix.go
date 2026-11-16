//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"
)

// fileID tells a log apart from the file that replaces it when it is rotated.
func fileID(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return ""
}

// safeToRun refuses a configuration that anyone but its owner can change, or that root doesn't own
// when the agent runs as root: its commands are run as the agent.
func safeToRun(info os.FileInfo) error {
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("others can change it (mode %o); make it writable only by its owner, as chmod 600 does", info.Mode().Perm())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 && st.Uid != 0 {
		return fmt.Errorf("the agent runs as root, so the file must belong to root")
	}
	return nil
}
