//go:build !windows

package selfupdate

import "os"

func swapExecutable(stagedPath, targetPath string) (needsRestartCleanup bool, err error) {
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		return false, err
	}
	return false, os.Rename(stagedPath, targetPath)
}

func cleanupStaleExecutable(string) {}
