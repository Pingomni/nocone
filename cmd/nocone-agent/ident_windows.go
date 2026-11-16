//go:build windows

package main

import "os"

// fileID is empty on Windows: rotation is seen when the file gets smaller.
func fileID(os.FileInfo) string { return "" }

// safeToRun leaves the file's access to the folder it is in, which only administrators can change
// under ProgramData by default.
func safeToRun(os.FileInfo) error { return nil }
