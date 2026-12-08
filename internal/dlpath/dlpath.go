// Package dlpath safely expands and sanitizes download path templates and relative subdirectories.
package dlpath

import (
	"errors"
	"fmt"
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
	if _, err := cleanRelPath(b.String(), "01.flac", false); err != nil {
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
	return cleanRelPath(subdir, "", true)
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
	rel, err := cleanRelPath(b.String(), vars.File, false)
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

func cleanRelPath(raw, fallbackFile string, strict bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if strict {
			return "", nil
		}
		if fallbackFile == "" {
			return "", errors.New("empty rendered path")
		}
		return fallbackFile, nil
	}
	if strict {
		if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" ||
			strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
			return "", fmt.Errorf("%w: must be relative", ErrInvalidSubdir)
		}
	}

	norm := strings.ReplaceAll(trimmed, `\`, "/")
	parts := strings.Split(norm, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if strict {
				return "", fmt.Errorf("%w: parent traversal not allowed", ErrInvalidSubdir)
			}
			return "", errors.New("parent traversal in rendered path")
		}
		seg := SanitizeSegment(part)
		if seg == "" {
			if strict {
				return "", fmt.Errorf("%w: invalid path segment %q", ErrInvalidSubdir, part)
			}
			continue
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		if strict {
			return "", nil
		}
		if fallbackFile == "" {
			return "", errors.New("empty rendered path")
		}
		return fallbackFile, nil
	}
	rel := filepath.Join(clean...)
	if !filepath.IsLocal(rel) {
		if strict {
			return "", ErrInvalidSubdir
		}
		return "", errors.New("rendered path is not local")
	}
	return rel, nil
}
