package dlpath

import (
	"path/filepath"
	"testing"
)

func TestBuildVarsAndTemplates(t *testing.T) {
	tmpl, err := ParseTemplate(DefaultTemplate)
	if err != nil {
		t.Fatalf("ParseTemplate default: %v", err)
	}

	rel, err := ExpandRelPath(tmpl, "alice", `Music\Artist\Album\01 - Track.flac`, "")
	if err != nil {
		t.Fatalf("ExpandRelPath: %v", err)
	}
	want := filepath.Join("Album", "01 - Track.flac")
	if rel != want {
		t.Fatalf("got %q, want %q", rel, want)
	}

	// Root-level file without remote folder collapses cleanly.
	relRoot, err := ExpandRelPath(tmpl, "alice", "single.flac", "")
	if err != nil {
		t.Fatalf("ExpandRelPath root: %v", err)
	}
	if relRoot != "single.flac" {
		t.Fatalf("got %q, want single.flac", relRoot)
	}

	// Reject unknown fields or traversal attempts cleanly.
	if err := ValidateTemplate("{{.DoesNotExist}}/{{.File}}"); err == nil {
		t.Fatal("expected ValidateTemplate error for unknown field")
	}
	if err := ValidateTemplate(""); err == nil {
		t.Fatal("expected ValidateTemplate error for empty template")
	}
	if err := ValidateTemplate("../{{.File}}"); err == nil {
		t.Fatal("expected ValidateTemplate error for parent traversal")
	}

	// Hostile remote paths cannot traverse or use Windows reserved device names.
	hostile, err := ExpandRelPath(nil, `..\..\bad`, `..\..\CON\..\NUL.flac`, "")
	if err != nil {
		t.Fatalf("ExpandRelPath hostile: %v", err)
	}
	if !filepath.IsLocal(hostile) {
		t.Fatalf("expected confined local path, got %q", hostile)
	}
	if filepath.Base(hostile) != "_NUL.flac" {
		t.Fatalf("expected Windows reserved device name escaped, got %q", hostile)
	}
}

func TestSanitizeSubdir(t *testing.T) {
	if _, err := SanitizeSubdir("../outside"); err == nil {
		t.Fatal("expected traversal subdir error")
	}
	if _, err := SanitizeSubdir(`/abs/path`); err == nil {
		t.Fatal("expected absolute subdir error")
	}
	if _, err := SanitizeSubdir(`\abs\path`); err == nil {
		t.Fatal("expected leading backslash subdir error")
	}
	if sub, err := SanitizeSubdir("   "); err != nil || sub != "" {
		t.Fatalf("SanitizeSubdir blank = (%q, %v), want (\"\", nil)", sub, err)
	}

	sub, err := SanitizeSubdir(`Albums/Miles Davis/CON`)
	if err != nil {
		t.Fatalf("SanitizeSubdir valid: %v", err)
	}
	wantSub := filepath.Join("Albums", "Miles Davis", "_CON")
	if sub != wantSub {
		t.Fatalf("got %q, want %q", sub, wantSub)
	}
}
