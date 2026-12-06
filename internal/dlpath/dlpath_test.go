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

func TestSanitizeSubdirAndRootOps(t *testing.T) {
	if _, err := SanitizeSubdir("../outside"); err == nil {
		t.Fatal("expected traversal subdir error")
	}
	if _, err := SanitizeSubdir(`/abs/path`); err == nil {
		t.Fatal("expected absolute subdir error")
	}
	sub, err := SanitizeSubdir(`Albums/Miles Davis/CON`)
	if err != nil {
		t.Fatalf("SanitizeSubdir valid: %v", err)
	}
	wantSub := filepath.Join("Albums", "Miles Davis", "_CON")
	if sub != wantSub {
		t.Fatalf("got %q, want %q", sub, wantSub)
	}

	tmp := t.TempDir()
	incRoot, _, err := OpenOrCreateRoot(filepath.Join(tmp, "inc"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = incRoot.Close() }()

	dlRoot, dlDir, err := OpenOrCreateRoot(filepath.Join(tmp, "dl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dlRoot.Close() }()

	if err := incRoot.WriteFile("part1.dat", []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstRel := filepath.Join("Album", "track.flac")
	if err := MoveToRoot(incRoot, "part1.dat", dlRoot, dstRel); err != nil {
		t.Fatalf("MoveToRoot: %v", err)
	}
	if !FileExistsWithSizeInRoot(dlRoot, dstRel, 5) {
		t.Fatal("expected moved file in dlRoot with exact size 5")
	}
	if confRel, ok := ConfineExistingPath(dlDir, filepath.Join(dlDir, dstRel)); !ok || confRel != dstRel {
		t.Fatalf("ConfineExistingPath = (%q, %v), want (%q, true)", confRel, ok, dstRel)
	}
	if _, ok := ConfineExistingPath(dlDir, filepath.Join(tmp, "outside.flac")); ok {
		t.Fatal("expected outside path to fail confinement")
	}
}
