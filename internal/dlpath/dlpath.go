// Package dlpath safely expands download path templates and confines filesystem access via os.Root.
package dlpath

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
)

// DefaultTemplate organizes downloads into per-folder subdirectories while placing root-level files directly in DownloadDir.
const DefaultTemplate = "{{if .Folder}}{{.Folder}}/{{end}}{{.File}}"

var (
	// ErrInvalidSubdir reports an unsafe or escaping relative download subdirectory.
	ErrInvalidSubdir = errors.New("dlpath: invalid relative subdirectory")
	// ErrInvalidTemplate reports an invalid or empty download_path_template.
	ErrInvalidTemplate = errors.New("dlpath: invalid download path template")

	defaultCompiledTmpl = template.Must(
		template.New("download").Option("missingkey=error").Parse(DefaultTemplate),
	)
)

// Vars defines the sanitized string variables exposed to download_path_template.
// It intentionally exposes no methods.
type Vars struct {
	User   string
	Folder string
	Parent string
	Tree   string
	File   string
	Ext    string
}

var windowsReservedNames = []string{
	"CON", "PRN", "AUX", "NUL",
	"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
}

// ParseTemplate parses, type-checks (via missingkey=error + dry-run), and validates raw.
func ParseTemplate(raw string) (*template.Template, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: must not be empty", ErrInvalidTemplate)
	}
	t, err := template.New("download").Option("missingkey=error").Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTemplate, err)
	}

	var b strings.Builder
	sample := Vars{
		User:   "alice",
		Folder: "Album",
		Parent: "Artist",
		Tree:   "Artist/Album",
		File:   "01.flac",
		Ext:    "flac",
	}
	if err := t.Execute(&b, sample); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTemplate, err)
	}
	if _, err := sanitizeTemplateOutput(b.String(), "01.flac"); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTemplate, err)
	}
	return t, nil
}

// ValidateTemplate returns an error if raw is not a valid, safe download_path_template.
func ValidateTemplate(raw string) error {
	_, err := ParseTemplate(raw)
	return err
}

// SanitizeSegment cleans one filename or directory segment, returning "" for empty/dot/traversal segments.
func SanitizeSegment(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteByte('_')
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	// Trim trailing dots/spaces (Windows silently strips them, creating device-name or collision hazards).
	out := strings.TrimSpace(strings.TrimRight(b.String(), ". "))
	if out == "" || out == "." || out == ".." {
		return ""
	}
	stem := out
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if slices.Contains(windowsReservedNames, strings.ToUpper(stem)) {
		out = "_" + out
	}
	return out
}

// SanitizeFilename returns a non-empty sanitized filename segment.
func SanitizeFilename(name string) string {
	if s := SanitizeSegment(name); s != "" {
		return s
	}
	return "file"
}

// BuildVars extracts and sanitizes template variables from a Soulseek username and virtual path.
func BuildVars(username, virtPath string) Vars {
	norm := strings.ReplaceAll(virtPath, `\`, "/")
	parts := strings.Split(norm, "/")
	nonEmpty := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}

	var fileSeg string
	var dirSegs []string
	if len(nonEmpty) > 0 {
		fileSeg = SanitizeFilename(nonEmpty[len(nonEmpty)-1])
		for _, rawDir := range nonEmpty[:len(nonEmpty)-1] {
			if seg := SanitizeSegment(rawDir); seg != "" {
				dirSegs = append(dirSegs, seg)
			}
		}
	} else {
		fileSeg = "file"
	}

	var folder, parent string
	if n := len(dirSegs); n >= 1 {
		folder = dirSegs[n-1]
		if n >= 2 {
			parent = dirSegs[n-2]
		}
	}

	ext := strings.TrimPrefix(filepath.Ext(fileSeg), ".")
	ext = SanitizeSegment(ext)

	user := SanitizeSegment(username)
	if user == "" {
		user = "peer"
	}

	return Vars{
		User:   user,
		Folder: folder,
		Parent: parent,
		Tree:   strings.Join(dirSegs, "/"),
		File:   fileSeg,
		Ext:    ext,
	}
}

// SanitizeSubdir validates and cleans an API-supplied relative subdirectory within DownloadDir.
func SanitizeSubdir(subdir string) (string, error) {
	trimmed := strings.TrimSpace(subdir)
	if trimmed == "" {
		return "", nil
	}
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" ||
		strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", fmt.Errorf("%w: must be relative", ErrInvalidSubdir)
	}
	norm := strings.ReplaceAll(trimmed, `\`, "/")
	rawParts := strings.Split(norm, "/")
	clean := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("%w: parent traversal not allowed", ErrInvalidSubdir)
		}
		seg := SanitizeSegment(part)
		if seg == "" {
			return "", fmt.Errorf("%w: invalid path segment %q", ErrInvalidSubdir, part)
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		return "", nil
	}
	rel := filepath.Join(clean...)
	if !filepath.IsLocal(rel) {
		return "", ErrInvalidSubdir
	}
	return rel, nil
}

// ExpandRelPath resolves a safe relative destination path inside DownloadDir.
func ExpandRelPath(tmpl *template.Template, username, virtPath, destSubdir string) (string, error) {
	vars := BuildVars(username, virtPath)
	if strings.TrimSpace(destSubdir) != "" {
		subRel, err := SanitizeSubdir(destSubdir)
		if err != nil {
			return "", err
		}
		if subRel == "" {
			return vars.File, nil
		}
		return filepath.Join(subRel, vars.File), nil
	}

	activeTmpl := tmpl
	if activeTmpl == nil {
		activeTmpl = defaultCompiledTmpl
	}
	var b strings.Builder
	if err := activeTmpl.Execute(&b, vars); err != nil {
		return filepath.Join(filterNonEmpty(vars.Folder, vars.File)...), nil
	}
	rel, err := sanitizeTemplateOutput(b.String(), vars.File)
	if err != nil {
		return vars.File, nil
	}
	return rel, nil
}

func filterNonEmpty(items ...string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func sanitizeTemplateOutput(rendered, fallbackFile string) (string, error) {
	norm := strings.ReplaceAll(rendered, `\`, "/")
	parts := strings.Split(norm, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", errors.New("parent traversal in rendered path")
		}
		seg := SanitizeSegment(part)
		if seg != "" {
			clean = append(clean, seg)
		}
	}
	if len(clean) == 0 {
		if fallbackFile == "" {
			return "", errors.New("empty rendered path")
		}
		return fallbackFile, nil
	}
	rel := filepath.Join(clean...)
	if !filepath.IsLocal(rel) {
		return "", errors.New("rendered path is not local")
	}
	return rel, nil
}

// OpenOrCreateRoot ensures dir exists and opens a confined os.Root handle for it.
func OpenOrCreateRoot(dir string) (*os.Root, string, error) {
	clean := filepath.Clean(dir)
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(clean)
	if err != nil {
		return nil, "", err
	}
	return root, clean, nil
}

// ConfineExistingPath converts a persisted full or relative target path under rootDir into a verified local relative path.
func ConfineExistingPath(rootDir, targetPath string) (string, bool) {
	if rootDir == "" || targetPath == "" {
		return "", false
	}
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return "", false
	}
	var candidate string
	if filepath.IsAbs(targetPath) {
		candidate = filepath.Clean(targetPath)
	} else {
		cleanTarget := filepath.Clean(targetPath)
		cleanRoot := filepath.Clean(rootDir)
		if cleanTarget == cleanRoot || strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator)) {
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

// FileExistsWithSizeInRoot checks via os.Root whether relPath exists as a regular file of exact byte size.
func FileExistsWithSizeInRoot(root *os.Root, relPath string, size uint64) bool {
	if root == nil || !filepath.IsLocal(relPath) {
		return false
	}
	info, err := root.Stat(relPath)
	if err != nil || info.IsDir() {
		return false
	}
	return uint64(info.Size()) == size
}

// ResolveConflictInRoot returns relPath (or "stem (N).ext") confined within root when another file exists with a different size.
func ResolveConflictInRoot(root *os.Root, relPath string, targetSize uint64) string {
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

// MoveToRoot safely moves srcRel inside srcRoot to dstRel inside dstRoot, handling cross-filesystem copies via a Root-confined temp file.
func MoveToRoot(srcRoot *os.Root, srcRel string, dstRoot *os.Root, dstRel string) error {
	if srcRoot == nil || dstRoot == nil {
		return errors.New("dlpath: nil root")
	}
	if !filepath.IsLocal(srcRel) || !filepath.IsLocal(dstRel) || srcRel == "." || dstRel == "." {
		return ErrInvalidSubdir
	}
	if _, err := srcRoot.Stat(srcRel); err != nil {
		return err
	}
	if parent := filepath.Dir(dstRel); parent != "." && parent != "" {
		if err := dstRoot.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}

	srcAbs := filepath.Join(srcRoot.Name(), srcRel)
	dstAbs := filepath.Join(dstRoot.Name(), dstRel)
	if err := os.Rename(srcAbs, dstAbs); err == nil {
		return nil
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
	tmpName := ".sovlseek-tmp-" + hex.EncodeToString(b[:])
	dir := filepath.Dir(relPath)
	if dir == "." || dir == "" {
		return tmpName
	}
	return filepath.Join(dir, tmpName)
}
