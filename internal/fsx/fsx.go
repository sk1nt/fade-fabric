// Package fsx holds the existence checks the collectors and verifiers repeat:
// a path is there, or a directory is there.
package fsx

import "os"

// Exists reports whether path can be stat'd.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// DirExists reports whether path can be stat'd and is a directory.
func DirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
