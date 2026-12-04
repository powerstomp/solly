//go:build !windows

package shares

import "io/fs"

func isHiddenEntry(_ fs.FileInfo) bool {
	return false
}

func isHiddenDirEntry(_ fs.DirEntry) bool {
	return false
}
