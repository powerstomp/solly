package transfers

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/powerstomp/solly/internal/dlpath"
)

// downloadStorage encapsulates all download and incomplete directory filesystem operations
// behind os.Root using relative paths only.
type downloadStorage struct {
	dlDir  string
	incDir string
}

func newDownloadStorage(dlDir, incDir string) downloadStorage {
	if dlDir == "" {
		dlDir = "./downloads"
	}
	dlDir = absClean(dlDir)
	if incDir == "" {
		incDir = filepath.Join(dlDir, "incomplete")
	}
	incDir = absClean(incDir)
	return downloadStorage{
		dlDir:  dlDir,
		incDir: incDir,
	}
}

func absClean(path string) string {
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		return abs
	}
	return clean
}

func (s downloadStorage) displayPath(destRel string) string {
	if destRel == "" {
		return ""
	}
	return filepath.Join(s.dlDir, destRel)
}

// relWithinDownloadDir extracts a local relative path from a persisted LocalPath during Restore.
func (s downloadStorage) relWithinDownloadDir(localPath string) (string, bool) {
	if s.dlDir == "" || localPath == "" {
		return "", false
	}
	absRoot, err := filepath.Abs(s.dlDir)
	if err != nil {
		return "", false
	}
	var candidate string
	if filepath.IsAbs(localPath) {
		candidate = filepath.Clean(localPath)
	} else {
		cleanTarget := filepath.Clean(localPath)
		if cleanTarget == s.dlDir || strings.HasPrefix(cleanTarget, s.dlDir+string(filepath.Separator)) {
			candidate, err = filepath.Abs(cleanTarget)
		} else {
			candidate, err = filepath.Abs(filepath.Join(absRoot, cleanTarget))
		}
		if err != nil {
			return "", false
		}
	}
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil || !filepath.IsLocal(rel) || rel == "." || rel == "" {
		return "", false
	}
	return rel, true
}

func (s downloadStorage) existsWithSize(destRel string, size uint64) (bool, error) {
	dlRoot, err := openOrCreateRoot(s.dlDir)
	if err != nil {
		return false, err
	}
	defer func() { _ = dlRoot.Close() }()
	return fileExistsWithSizeInRoot(dlRoot, destRel, size), nil
}

func (s downloadStorage) openIncomplete(incRel string) (*os.File, uint64, error) {
	if !isLocalNonDot(incRel) {
		return nil, 0, dlpath.ErrInvalidSubdir
	}
	incRoot, err := openOrCreateRoot(s.incDir)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = incRoot.Close() }()

	f, err := incRoot.OpenFile(incRel, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, 0, err
	}
	offsetInt, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, uint64(max(offsetInt, 0)), nil
}

func (s downloadStorage) removeIncomplete(incRel string) {
	if !isLocalNonDot(incRel) {
		return
	}
	incRoot, err := openOrCreateRoot(s.incDir)
	if err != nil {
		return
	}
	_ = incRoot.Remove(incRel)
	_ = incRoot.Close()
}

func (s downloadStorage) commit(incRel, destRel string, targetSize uint64) (string, error) {
	if !isLocalNonDot(incRel) || !isLocalNonDot(destRel) {
		return "", errors.New("transfer path escapes configured root")
	}

	incRoot, err := openOrCreateRoot(s.incDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = incRoot.Close() }()

	dlRoot, err := openOrCreateRoot(s.dlDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = dlRoot.Close() }()

	if parent := filepath.Dir(destRel); parent != "." && parent != "" {
		if err := dlRoot.MkdirAll(parent, 0o755); err != nil {
			return "", err
		}
	}

	finalRel := resolveConflictInRoot(dlRoot, destRel, targetSize)
	if !fileExistsWithSizeInRoot(dlRoot, finalRel, targetSize) || targetSize == 0 {
		if err := moveToRoot(incRoot, incRel, dlRoot, finalRel); err != nil {
			return "", err
		}
	} else {
		_ = incRoot.Remove(incRel)
	}
	return finalRel, nil
}

func openOrCreateRoot(dir string) (*os.Root, error) {
	clean := filepath.Clean(dir)
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return nil, err
	}
	return os.OpenRoot(clean)
}

func isLocalNonDot(rel string) bool {
	return rel != "" && rel != "." && filepath.IsLocal(rel)
}

func fileExistsWithSizeInRoot(root *os.Root, relPath string, size uint64) bool {
	if root == nil || !isLocalNonDot(relPath) {
		return false
	}
	info, err := root.Stat(relPath)
	if err != nil || info.IsDir() {
		return false
	}
	return uint64(info.Size()) == size
}

func resolveConflictInRoot(root *os.Root, relPath string, targetSize uint64) string {
	info, err := root.Stat(relPath)
	if err != nil {
		return relPath
	}
	if !info.IsDir() && targetSize > 0 && uint64(info.Size()) == targetSize {
		return relPath
	}

	dir := filepath.Dir(relPath)
	base := filepath.Base(relPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	for i := 1; i < 10000; i++ {
		name := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		candidate := name
		if dir != "." && dir != "" {
			candidate = filepath.Join(dir, name)
		}
		cInfo, cErr := root.Stat(candidate)
		if cErr != nil {
			return candidate
		}
		if !cInfo.IsDir() && targetSize > 0 && uint64(cInfo.Size()) == targetSize {
			return candidate
		}
	}
	return relPath
}

func moveToRoot(srcRoot *os.Root, srcRel string, dstRoot *os.Root, dstRel string) error {
	if srcRoot == nil || dstRoot == nil {
		return errors.New("transfers: nil root")
	}
	if !isLocalNonDot(srcRel) || !isLocalNonDot(dstRel) {
		return dlpath.ErrInvalidSubdir
	}
	if _, err := srcRoot.Stat(srcRel); err != nil {
		return err
	}

	parent := filepath.Dir(dstRel)
	if parent != "." && parent != "" {
		if err := dstRoot.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}

	if srcRoot.Name() == dstRoot.Name() {
		if err := dstRoot.Rename(srcRel, dstRel); err == nil {
			return nil
		}
	} else if srcInfo, err := srcRoot.Lstat(srcRel); err == nil && srcInfo.Mode().IsRegular() {
		// Resolve destination parent through dstRoot so os.Rename cannot traverse symlinks inside either root.
		if !strings.ContainsRune(srcRel, filepath.Separator) {
			dstParentRoot := dstRoot
			if parent != "." && parent != "" {
				sub, subErr := dstRoot.OpenRoot(parent)
				if subErr == nil {
					defer func() { _ = sub.Close() }()
					dstParentRoot = sub
				} else {
					dstParentRoot = nil
				}
			}
			if dstParentRoot != nil {
				srcAbs := filepath.Join(srcRoot.Name(), srcRel)
				dstAbs := filepath.Join(dstParentRoot.Name(), filepath.Base(dstRel))
				if err := os.Rename(srcAbs, dstAbs); err == nil {
					return nil
				}
			}
		}
	}

	return copyToRoot(srcRoot, srcRel, dstRoot, dstRel)
}

func copyToRoot(srcRoot *os.Root, srcRel string, dstRoot *os.Root, dstRel string) error {
	if parent := filepath.Dir(dstRel); parent != "." && parent != "" {
		if err := dstRoot.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}

	in, err := srcRoot.Open(srcRel)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	tmpRel := randomSiblingTemp(dstRel)
	out, err := dstRoot.OpenFile(tmpRel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = dstRoot.Remove(tmpRel)
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := dstRoot.Rename(tmpRel, dstRel); err != nil {
		return err
	}
	cleanupTmp = false
	_ = in.Close()
	return srcRoot.Remove(srcRel)
}

func randomSiblingTemp(relPath string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	tmpName := ".solly-tmp-" + hex.EncodeToString(b[:])
	dir := filepath.Dir(relPath)
	if dir == "." || dir == "" {
		return tmpName
	}
	return filepath.Join(dir, tmpName)
}
