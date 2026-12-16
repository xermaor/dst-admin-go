//go:build !windows

package fileUtils

import "os"

// OpenSharedRead opens a file for reading. Unix platforms already allow
// concurrent rename/delete while a descriptor is open.
func OpenSharedRead(path string) (*os.File, error) {
	return os.Open(path)
}
