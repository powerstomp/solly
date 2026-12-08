//go:build windows

package selfupdate

import (
	"errors"
	"os"
)

func swapExecutable(stagedPath, targetPath string) (needsRestartCleanup bool, err error) {
	backupPath := targetPath + ".old"
	_ = os.Remove(backupPath)

	if err := os.Rename(targetPath, backupPath); err != nil {
		return false, err
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		_ = os.Rename(backupPath, targetPath)
		return false, err
	}
	return true, nil
}

func cleanupStaleExecutable(exePath string) {
	if exePath == "" {
		return
	}
	err := os.Remove(exePath + ".old")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
}
