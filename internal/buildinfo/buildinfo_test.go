package buildinfo

import (
	"strings"
	"testing"
)

func TestGetDefaultsToEmbeddedVersion(t *testing.T) {
	origVer, origCommit, origSnap := Version, Commit, Snapshot
	t.Cleanup(func() {
		Version, Commit, Snapshot = origVer, origCommit, origSnap
	})

	Version, Commit, Snapshot = "", "", ""
	info := Get()
	if info.Version != strings.TrimSpace(embeddedVersion) {
		t.Fatalf("Version = %q, want %q", info.Version, strings.TrimSpace(embeddedVersion))
	}
	if info.Base != info.Version {
		t.Fatalf("Base = %q, want %q", info.Base, info.Version)
	}
	if Current() != info.Version {
		t.Fatalf("Current() = %q, want %q", Current(), info.Version)
	}
}

func TestGetRespectsLdflagsOverrides(t *testing.T) {
	origVer, origCommit, origSnap := Version, Commit, Snapshot
	t.Cleanup(func() {
		Version, Commit, Snapshot = origVer, origCommit, origSnap
	})

	Version = "v0.3.3+3.gabc1234"
	Commit = "abc1234"
	Snapshot = "true"

	info := Get()
	if info.Version != "0.3.3+3.gabc1234" {
		t.Fatalf("Version = %q, want 0.3.3+3.gabc1234", info.Version)
	}
	if info.Base != "0.3.3" {
		t.Fatalf("Base = %q, want 0.3.3", info.Base)
	}
	if !info.IsSnapshot {
		t.Fatal("expected IsSnapshot to be true")
	}
	if got := info.String(); got != "solly 0.3.3+3.gabc1234" {
		t.Fatalf("String() = %q", got)
	}

	Version = "0.3.3"
	Commit = "deadbee"
	Snapshot = ""
	if got := Get().String(); got != "solly 0.3.3 (deadbee)" {
		t.Fatalf("String() with separate commit = %q", got)
	}
}
