// Package buildinfo holds the single build version and VCS metadata for solly.
package buildinfo

import (
	_ "embed"
	"fmt"
	"runtime/debug"
	"strings"
)

//go:embed VERSION
var embeddedVersion string

// Version and Commit may be overridden at link time via -ldflags "-X ...".
var (
	Version  string
	Commit   string
	Snapshot string
)

// Info describes the compiled binary's version metadata.
type Info struct {
	Version    string
	Base       string
	Commit     string
	IsSnapshot bool
}

// Current returns the effective version string without a leading "v".
func Current() string {
	return Get().Version
}

// Get resolves the effective build version, commit, and snapshot status.
func Get() Info {
	ver := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if ver == "" {
		ver = strings.TrimPrefix(strings.TrimSpace(embeddedVersion), "v")
	}

	commit := strings.TrimSpace(Commit)
	dirty := false
	if commit == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			var rev string
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					rev = s.Value
				case "vcs.modified":
					dirty = s.Value == "true"
				}
			}
			if len(rev) > 7 {
				rev = rev[:7]
			}
			if rev != "" {
				if dirty {
					rev += "-dirty"
				}
				commit = rev
			}
		}
	}

	base := ver
	if i := strings.IndexByte(base, '+'); i >= 0 {
		base = base[:i]
	}

	snap := parseBool(Snapshot) || strings.Contains(ver, "+") || dirty

	return Info{
		Version:    ver,
		Base:       base,
		Commit:     commit,
		IsSnapshot: snap,
	}
}

// String formats a concise human-readable version summary.
func (i Info) String() string {
	if i.Commit != "" && !strings.Contains(i.Version, i.Commit) {
		return fmt.Sprintf("solly %s (%s)", i.Version, i.Commit)
	}
	return "solly " + i.Version
}

func parseBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
