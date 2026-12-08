package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/powerstomp/solly/internal/buildinfo"
)

const (
	// EnvDisableSelfUpdate disables `solly update` when set to a truthy value.
	EnvDisableSelfUpdate = "SOLLY_NO_SELF_UPDATE"

	checksumManifestName = "SHA256SUMS.txt"
	maxChecksumBytes     = 1 << 20
	maxBinaryBytes       = 256 << 20
)

// Status describes the outcome of Run.
type Status string

const (
	StatusUpToDate        Status = "up_to_date"
	StatusUpdateAvailable Status = "update_available"
	StatusUpdated         Status = "updated"
)

// Options configures a manual CLI update check or installation.
type Options struct {
	Channel        Channel
	TargetVersion  string
	CheckOnly      bool
	Force          bool
	Client         *Client
	Current        *buildinfo.Info
	ExecutablePath string
	GOOS           string
	GOARCH         string
	SmokeTest      func(ctx context.Context, path string) error
}

// Result reports what Run checked or changed.
type Result struct {
	Status              Status
	CurrentVersion      string
	TargetVersion       string
	TargetTag           string
	ReleaseURL          string
	AssetName           string
	Prerelease          bool
	CompatBoundaryCross bool
	NeedsRestartCleanup bool
}

// IsDisabledByEnv reports whether SOLLY_NO_SELF_UPDATE disables manual updates.
func IsDisabledByEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvDisableSelfUpdate))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// CleanupStaleExecutable removes leftover Windows ".old" executables on startup.
func CleanupStaleExecutable() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	cleanupStaleExecutable(exe)
}

// Run checks for or applies a manual binary update from GitHub Releases.
func Run(ctx context.Context, opts Options) (Result, error) {
	if IsDisabledByEnv() {
		return Result{}, fmt.Errorf("self-update is disabled via %s", EnvDisableSelfUpdate)
	}

	curInfo := buildinfo.Get()
	if opts.Current != nil {
		curInfo = *opts.Current
	}
	curVer, err := ParseSemver(curInfo.Version)
	if err != nil && !opts.Force {
		return Result{}, fmt.Errorf("cannot parse current version %q (pass --force to override): %w", curInfo.Version, err)
	}

	client := opts.Client
	if client == nil {
		client = &Client{
			UserAgent:  "solly/" + curInfo.Version,
			HTTPClient: &http.Client{Timeout: 60 * time.Second},
		}
	}

	channel := opts.Channel
	if channel == "" {
		channel = ChannelStable
	}

	rel, relVer, err := client.ResolveRelease(ctx, channel, opts.TargetVersion)
	if err != nil {
		return Result{}, err
	}

	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	assetName := ExpectedAssetName(goos, goarch)

	res := Result{
		CurrentVersion: curInfo.Version,
		TargetVersion:  relVer.String(),
		TargetTag:      rel.TagName,
		ReleaseURL:     rel.HTMLURL,
		AssetName:      assetName,
		Prerelease:     rel.Prerelease,
	}

	if err == nil {
		cmp := Compare(relVer, curVer)
		res.CompatBoundaryCross = CrossesCompatBoundary(curVer, relVer)

		switch {
		case cmp == 0 && !curInfo.IsSnapshot && !opts.Force:
			res.Status = StatusUpToDate
			return res, nil
		case curInfo.IsSnapshot && cmp <= 0 && !opts.Force:
			if opts.CheckOnly {
				res.Status = StatusUpToDate
				return res, nil
			}
			return res, fmt.Errorf(
				"running snapshot build %s; target %s is not newer (pass --force to replace)",
				curInfo.Version, rel.TagName,
			)
		case cmp < 0 && !opts.Force:
			if opts.CheckOnly {
				res.Status = StatusUpToDate
				return res, nil
			}
			return res, fmt.Errorf(
				"target %s is older than current %s (pass --force to downgrade)",
				rel.TagName, curInfo.Version,
			)
		case res.CompatBoundaryCross && !opts.Force && !opts.CheckOnly:
			return res, fmt.Errorf(
				"target %s crosses a compatibility boundary from %s (pass --force to upgrade)",
				rel.TagName, curInfo.Version,
			)
		}
	}

	if opts.CheckOnly {
		res.Status = StatusUpdateAvailable
		return res, nil
	}

	asset, ok := rel.FindAsset(assetName)
	if !ok {
		return res, fmt.Errorf("release %s does not include asset %q", rel.TagName, assetName)
	}
	checksumAsset, ok := rel.FindAsset(checksumManifestName)
	if !ok {
		return res, fmt.Errorf("release %s does not include %q", rel.TagName, checksumManifestName)
	}

	exePath, err := resolveTargetPath(opts.ExecutablePath)
	if err != nil {
		return res, err
	}
	targetDir := filepath.Dir(exePath)
	if err := checkDirWritable(targetDir); err != nil {
		return res, fmt.Errorf("no write permission in %s (re-run as administrator/sudo): %w", targetDir, err)
	}

	manifestBytes, err := client.DownloadBytes(ctx, checksumAsset.BrowserDownloadURL, maxChecksumBytes)
	if err != nil {
		return res, fmt.Errorf("fetch %s: %w", checksumManifestName, err)
	}
	sums, err := ParseSHA256Sums(manifestBytes)
	if err != nil {
		return res, err
	}
	wantDigest, ok := sums[assetName]
	if !ok {
		return res, fmt.Errorf("%s has no entry for %q", checksumManifestName, assetName)
	}

	stagedFile, err := os.CreateTemp(targetDir, ".solly-update-*")
	if err != nil {
		return res, fmt.Errorf("create staging file: %w", err)
	}
	stagedPath := stagedFile.Name()
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.Remove(stagedPath)
		}
	}()

	body, err := client.OpenAsset(ctx, asset.BrowserDownloadURL)
	if err != nil {
		_ = stagedFile.Close()
		return res, err
	}
	_, copyErr := CopyAndVerifySHA256(stagedFile, body, wantDigest, maxBinaryBytes)
	_ = body.Close()
	if copyErr != nil {
		_ = stagedFile.Close()
		return res, copyErr
	}
	if err := stagedFile.Sync(); err != nil {
		_ = stagedFile.Close()
		return res, fmt.Errorf("sync staging binary: %w", err)
	}
	if err := stagedFile.Close(); err != nil {
		return res, fmt.Errorf("close staging binary: %w", err)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return res, fmt.Errorf("chmod staging binary: %w", err)
		}
	}

	smokeFn := opts.SmokeTest
	if smokeFn == nil {
		smokeFn = defaultSmokeTest
	}
	if err := smokeFn(ctx, stagedPath); err != nil {
		return res, fmt.Errorf("smoke test failed for downloaded binary: %w", err)
	}

	needsCleanup, err := swapExecutable(stagedPath, exePath)
	if err != nil {
		return res, fmt.Errorf("replace executable %s: %w", exePath, err)
	}
	cleanupTemp = false

	res.Status = StatusUpdated
	res.NeedsRestartCleanup = needsCleanup
	return res, nil
}

func resolveTargetPath(override string) (string, error) {
	p := strings.TrimSpace(override)
	if p == "" {
		var err error
		p, err = os.Executable()
		if err != nil {
			return "", fmt.Errorf("locate current executable: %w", err)
		}
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
		return "", fmt.Errorf("resolve executable symlink %q: %w", p, err)
	}
	return resolved, nil
}

func checkDirWritable(dir string) error {
	probe, err := os.CreateTemp(dir, ".solly-perm-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	_ = probe.Close()
	return os.Remove(name)
}

func defaultSmokeTest(ctx context.Context, path string) error {
	smokeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(smokeCtx, path, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
