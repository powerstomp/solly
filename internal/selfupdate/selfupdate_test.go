package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/powerstomp/solly/internal/buildinfo"
)

func TestSemverParseAndCompare(t *testing.T) {
	order := []string{
		"0.3.3",
		"0.4.0-alpha.1",
		"0.4.0-alpha.2",
		"0.4.0-beta.1",
		"0.4.0-rc.1",
		"0.4.0-rc.2",
		"0.4.0",
	}
	for i := range len(order) - 1 {
		a, err := ParseSemver(order[i])
		if err != nil {
			t.Fatalf("ParseSemver(%q): %v", order[i], err)
		}
		b, err := ParseSemver(order[i+1])
		if err != nil {
			t.Fatalf("ParseSemver(%q): %v", order[i+1], err)
		}
		if got := Compare(a, b); got >= 0 {
			t.Fatalf("Compare(%q, %q) = %d, want < 0", order[i], order[i+1], got)
		}
		if got := Compare(b, a); got <= 0 {
			t.Fatalf("Compare(%q, %q) = %d, want > 0", order[i+1], order[i], got)
		}
	}

	snapA, _ := ParseSemver("0.3.3+3.gabc1234")
	relA, _ := ParseSemver("v0.3.3")
	if got := Compare(snapA, relA); got != 0 {
		t.Fatalf("build metadata should be ignored in precedence, got %d", got)
	}

	v033, _ := ParseSemver("0.3.3")
	v034, _ := ParseSemver("0.3.4")
	v040, _ := ParseSemver("0.4.0-rc.1")
	if CrossesCompatBoundary(v033, v034) {
		t.Fatal("0.3.3 -> 0.3.4 must not cross compat boundary")
	}
	if !CrossesCompatBoundary(v033, v040) {
		t.Fatal("0.3.3 -> 0.4.0-rc.1 must cross compat boundary")
	}
}

func TestResolveChannelAndUpdateFlow(t *testing.T) {
	assetName := ExpectedAssetName(runtime.GOOS, runtime.GOARCH)
	newPayload := []byte("new-solly-binary-payload-0.3.4")
	h := sha256.Sum256(newPayload)
	newDigest := hex.EncodeToString(h[:])

	rcPayload := []byte("rc-solly-binary-payload-0.4.0-rc.1")
	rcSum := sha256.Sum256(rcPayload)
	rcDigest := hex.EncodeToString(rcSum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/powerstomp/solly/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.3.4",
				HTMLURL: srvURL + "/releases/v0.3.4",
				Assets: []Asset{
					{Name: assetName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + assetName},
					{Name: checksumManifestName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + checksumManifestName},
				},
			})
		case "/repos/powerstomp/solly/releases":
			_ = json.NewEncoder(w).Encode([]Release{
				{
					TagName:    "v0.4.0-draft.1",
					Draft:      true,
					Prerelease: true,
					Assets:     []Asset{{Name: assetName, BrowserDownloadURL: srvURL + "/bad"}},
				},
				{
					TagName:    "v0.4.0-rc.1",
					Prerelease: true,
					HTMLURL:    srvURL + "/releases/v0.4.0-rc.1",
					Assets: []Asset{
						{Name: assetName, BrowserDownloadURL: srvURL + "/dl/v0.4.0-rc.1/" + assetName},
						{Name: checksumManifestName, BrowserDownloadURL: srvURL + "/dl/v0.4.0-rc.1/" + checksumManifestName},
					},
				},
				{
					TagName: "v0.3.4",
					Assets: []Asset{
						{Name: assetName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + assetName},
						{Name: checksumManifestName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + checksumManifestName},
					},
				},
			})
		case "/repos/powerstomp/solly/releases/tags/v0.3.2":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.3.2",
				Assets: []Asset{
					{Name: assetName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + assetName},
					{Name: checksumManifestName, BrowserDownloadURL: srvURL + "/dl/v0.3.4/" + checksumManifestName},
				},
			})
		case "/dl/v0.3.4/" + checksumManifestName:
			_, _ = w.Write([]byte(newDigest + "  " + assetName + "\n"))
		case "/dl/v0.3.4/" + assetName:
			_, _ = w.Write(newPayload)
		case "/dl/v0.4.0-rc.1/" + checksumManifestName:
			_, _ = w.Write([]byte(rcDigest + "  " + assetName + "\n"))
		case "/dl/v0.4.0-rc.1/" + assetName:
			_, _ = w.Write(rcPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	client := &Client{BaseURL: srv.URL, HTTPClient: srv.Client()}

	t.Run("check only detects update without disk path", func(t *testing.T) {
		res, err := Run(t.Context(), Options{
			Channel:   ChannelStable,
			CheckOnly: true,
			Client:    client,
			Current:   &buildinfo.Info{Version: "0.3.3", Base: "0.3.3"},
		})
		if err != nil {
			t.Fatalf("Run check: %v", err)
		}
		if res.Status != StatusUpdateAvailable || res.TargetVersion != "0.3.4" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("unstable selects highest non-draft prerelease and checks compat guard", func(t *testing.T) {
		_, err := Run(t.Context(), Options{
			Channel: ChannelUnstable,
			Client:  client,
			Current: &buildinfo.Info{Version: "0.3.3", Base: "0.3.3"},
		})
		if err == nil || !strings.Contains(err.Error(), "compatibility boundary") {
			t.Fatalf("expected compat boundary refusal, got %v", err)
		}

		dir := t.TempDir()
		exe := filepath.Join(dir, assetName)
		if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Run(t.Context(), Options{
			Channel:        ChannelUnstable,
			Force:          true,
			Client:         client,
			Current:        &buildinfo.Info{Version: "0.3.3", Base: "0.3.3"},
			ExecutablePath: exe,
			SmokeTest:      func(_ context.Context, _ string) error { return nil },
		})
		if err != nil {
			t.Fatalf("Run unstable with force: %v", err)
		}
		if res.Status != StatusUpdated || res.TargetTag != "v0.4.0-rc.1" || !res.Prerelease {
			t.Fatalf("unexpected unstable result: %+v", res)
		}
		got, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(rcPayload) {
			t.Fatalf("binary content = %q, want %q", got, rcPayload)
		}
	})

	t.Run("snapshot refuses same-version overwrite without force", func(t *testing.T) {
		_, err := Run(t.Context(), Options{
			Channel: ChannelStable,
			Client:  client,
			Current: &buildinfo.Info{Version: "0.3.4+2.gabc1234", Base: "0.3.4", IsSnapshot: true},
		})
		if err == nil || !strings.Contains(err.Error(), "snapshot build") {
			t.Fatalf("expected snapshot guard error, got %v", err)
		}
	})

	t.Run("downgrade refused without force", func(t *testing.T) {
		_, err := Run(t.Context(), Options{
			TargetVersion: "v0.3.2",
			Client:        client,
			Current:       &buildinfo.Info{Version: "0.3.4", Base: "0.3.4"},
		})
		if err == nil || !strings.Contains(err.Error(), "older than current") {
			t.Fatalf("expected downgrade error, got %v", err)
		}
	})

	t.Run("stable update swaps binary atomically", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, assetName)
		if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Run(t.Context(), Options{
			Channel:        ChannelStable,
			Client:         client,
			Current:        &buildinfo.Info{Version: "0.3.3", Base: "0.3.3"},
			ExecutablePath: exe,
			SmokeTest:      func(_ context.Context, _ string) error { return nil },
		})
		if err != nil {
			t.Fatalf("Run stable update: %v", err)
		}
		if res.Status != StatusUpdated || res.TargetVersion != "0.3.4" {
			t.Fatalf("unexpected result: %+v", res)
		}
		got, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(newPayload) {
			t.Fatalf("updated binary = %q, want %q", got, newPayload)
		}
	})
}

func TestSHA256MismatchAbortsBeforeSwap(t *testing.T) {
	assetName := ExpectedAssetName(runtime.GOOS, runtime.GOARCH)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/powerstomp/solly/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.3.4",
				Assets: []Asset{
					{Name: assetName, BrowserDownloadURL: srvURL + "/bin"},
					{Name: checksumManifestName, BrowserDownloadURL: srvURL + "/sums"},
				},
			})
		case "/sums":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  " + assetName + "\n"))
		case "/bin":
			_, _ = w.Write([]byte("corrupted-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	dir := t.TempDir()
	exe := filepath.Join(dir, assetName)
	if err := os.WriteFile(exe, []byte("original-intact"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := Run(t.Context(), Options{
		Channel:        ChannelStable,
		Client:         &Client{BaseURL: srv.URL, HTTPClient: srv.Client()},
		Current:        &buildinfo.Info{Version: "0.3.3", Base: "0.3.3"},
		ExecutablePath: exe,
		SmokeTest:      func(_ context.Context, _ string) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original-intact" {
		t.Fatalf("original binary was modified on checksum failure: %q", got)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected staging file cleanup, found %d files in %s", len(entries), dir)
	}
}

func TestEnvDisableSelfUpdate(t *testing.T) {
	t.Setenv(EnvDisableSelfUpdate, "1")
	_, err := Run(t.Context(), Options{})
	if err == nil || !strings.Contains(err.Error(), EnvDisableSelfUpdate) {
		t.Fatalf("expected env disable error, got %v", err)
	}
}
