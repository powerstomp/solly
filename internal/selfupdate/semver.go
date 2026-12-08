// Package selfupdate implements explicit CLI binary updates from GitHub Releases.
package selfupdate

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Semver represents a parsed Semantic Version 2.0.0 string.
type Semver struct {
	Major int
	Minor int
	Patch int
	Pre   []preIdent
	Build string
	Raw   string
}

type preIdent struct {
	isNum bool
	num   int
	str   string
}

// ParseSemver parses versions such as "0.3.3", "v0.4.0-rc.1", or "0.3.3+3.gabc1234".
func ParseSemver(raw string) (Semver, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Semver{}, errors.New("empty version")
	}
	trimmed := strings.TrimPrefix(s, "v")

	var build string
	if core, meta, ok := strings.Cut(trimmed, "+"); ok {
		if meta == "" {
			return Semver{}, fmt.Errorf("invalid build metadata in %q", raw)
		}
		trimmed = core
		build = meta
	}

	var preStr string
	if core, pre, ok := strings.Cut(trimmed, "-"); ok {
		if pre == "" {
			return Semver{}, fmt.Errorf("empty prerelease in %q", raw)
		}
		trimmed = core
		preStr = pre
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return Semver{}, fmt.Errorf("invalid semver %q", raw)
	}
	maj, err := parseNonNegInt(parts[0])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid major version in %q: %w", raw, err)
	}
	minVer, err := parseNonNegInt(parts[1])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid minor version in %q: %w", raw, err)
	}
	pat, err := parseNonNegInt(parts[2])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid patch version in %q: %w", raw, err)
	}

	var pre []preIdent
	if preStr != "" {
		preParts := strings.Split(preStr, ".")
		pre = make([]preIdent, 0, len(preParts))
		for _, part := range preParts {
			if part == "" {
				return Semver{}, fmt.Errorf("empty prerelease identifier in %q", raw)
			}
			if n, err := parseNonNegInt(part); err == nil {
				pre = append(pre, preIdent{isNum: true, num: n, str: part})
			} else {
				pre = append(pre, preIdent{str: part})
			}
		}
	}

	return Semver{
		Major: maj,
		Minor: minVer,
		Patch: pat,
		Pre:   pre,
		Build: build,
		Raw:   s,
	}, nil
}

func parseNonNegInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, fmt.Errorf("leading zero in %q", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid integer %q", s)
	}
	return n, nil
}

// Compare compares two versions per SemVer 2.0.0 (-1, 0, +1), ignoring +build metadata.
func Compare(a, b Semver) int {
	if c := cmp.Compare(a.Major, b.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Minor, b.Minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Patch, b.Patch); c != 0 {
		return c
	}

	// Absence of prerelease ranks higher than any prerelease (0.4.0 > 0.4.0-rc.1).
	switch {
	case len(a.Pre) == 0 && len(b.Pre) == 0:
		return 0
	case len(a.Pre) == 0:
		return 1
	case len(b.Pre) == 0:
		return -1
	}

	n := min(len(a.Pre), len(b.Pre))
	for i := range n {
		pa, pb := a.Pre[i], b.Pre[i]
		switch {
		case pa.isNum && pb.isNum:
			if c := cmp.Compare(pa.num, pb.num); c != 0 {
				return c
			}
		case pa.isNum != pb.isNum:
			if pa.isNum {
				return -1
			}
			return 1
		default:
			if c := cmp.Compare(pa.str, pb.str); c != 0 {
				return c
			}
		}
	}
	return cmp.Compare(len(a.Pre), len(b.Pre))
}

// CrossesCompatBoundary reports whether updating from a to b crosses a breaking boundary
// under solly's 0.x.y (pre-1.0 minor compat) or 1.x.y (major compat) scheme.
func CrossesCompatBoundary(from, to Semver) bool {
	if from.Major == 0 && to.Major == 0 {
		return to.Minor != from.Minor
	}
	return to.Major != from.Major
}

// CoreString returns "Major.Minor.Patch" with any prerelease preserved but without +build metadata.
func (s Semver) String() string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(s.Major))
	b.WriteByte('.')
	b.WriteString(strconv.Itoa(s.Minor))
	b.WriteByte('.')
	b.WriteString(strconv.Itoa(s.Patch))
	if len(s.Pre) > 0 {
		b.WriteByte('-')
		for i, id := range s.Pre {
			if i > 0 {
				b.WriteByte('.')
			}
			b.WriteString(id.str)
		}
	}
	return b.String()
}
