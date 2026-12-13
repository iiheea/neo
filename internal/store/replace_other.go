//go:build !windows

package store

import "os"

// ReplaceFile atomically installs a flushed temporary file at destination.
func ReplaceFile(source, destination string) error {
	return os.Rename(source, destination)
}
