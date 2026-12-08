package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ExpectedAssetName returns the release binary asset filename for goos/goarch.
func ExpectedAssetName(goos, goarch string) string {
	name := "solly-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// ParseSHA256Sums parses a sha256sum manifest ("<hex>  <filename>" or "<hex> *<filename>").
func ParseSHA256Sums(data []byte) (map[string]string, error) {
	sums := make(map[string]string)
	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != 64 || !isHex(digest) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		sums[name] = digest
	}
	if len(sums) == 0 {
		return nil, errors.New("no valid SHA-256 entries found in checksums manifest")
	}
	return sums, nil
}

// CopyAndVerifySHA256 streams r into w while verifying its SHA-256 equals wantHex.
func CopyAndVerifySHA256(w io.Writer, r io.Reader, wantHex string, maxBytes int64) (int64, error) {
	want := strings.ToLower(strings.TrimSpace(wantHex))
	if len(want) != 64 || !isHex(want) {
		return 0, fmt.Errorf("invalid expected SHA-256 digest %q", wantHex)
	}

	h := sha256.New()
	limited := io.LimitReader(r, maxBytes+1)
	n, err := io.Copy(io.MultiWriter(w, h), limited)
	if err != nil {
		return n, fmt.Errorf("download binary: %w", err)
	}
	if n > maxBytes {
		return n, fmt.Errorf("binary exceeds maximum allowed size (%d bytes)", maxBytes)
	}

	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return n, fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, want)
	}
	return n, nil
}

func isHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'f'
		if !isDigit && !isLower {
			return false
		}
	}
	return true
}
