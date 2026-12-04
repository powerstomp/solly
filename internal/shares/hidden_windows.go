//go:build windows

package shares

import (
	"io/fs"
	"syscall"
)

func isHiddenEntry(info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	if attrs, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return attrs.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
	}
	return false
}

func isHiddenDirEntry(de fs.DirEntry) bool {
	info, err := de.Info()
	if err != nil {
		return false
	}
	return isHiddenEntry(info)
}
