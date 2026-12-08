package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	defaultAPIBaseURL = "https://api.github.com"
	defaultRepoOwner  = "powerstomp"
	defaultRepoName   = "solly"
	maxManifestBytes  = 4 << 20
)

// Channel controls whether prereleases are eligible.
type Channel string

const (
	ChannelStable   Channel = "stable"
	ChannelUnstable Channel = "unstable"
)

// ParseChannel validates a release channel name.
func ParseChannel(raw string) (Channel, error) {
	switch Channel(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ChannelStable:
		return ChannelStable, nil
	case ChannelUnstable:
		return ChannelUnstable, nil
	default:
		return "", fmt.Errorf("unknown update channel %q (want \"stable\" or \"unstable\")", raw)
	}
}

// Asset represents a downloadable GitHub Release asset.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Release represents a GitHub Release entry.
type Release struct {
	TagName    string  `json:"tag_name"`
	Name       string  `json:"name"`
	HTMLURL    string  `json:"html_url"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []Asset `json:"assets"`
}

// FindAsset returns the named asset from a release if present.
func (r Release) FindAsset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

// Client fetches release metadata and assets from GitHub Releases.
type Client struct {
	BaseURL    string
	Owner      string
	Repo       string
	UserAgent  string
	HTTPClient *http.Client
}

func (c *Client) apiBase() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultAPIBaseURL
}

func (c *Client) owner() string {
	if c.Owner != "" {
		return c.Owner
	}
	return defaultRepoOwner
}

func (c *Client) repo() string {
	if c.Repo != "" {
		return c.Repo
	}
	return defaultRepoName
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

var errNotFound = errors.New("release not found")

// ResolveRelease picks the target release for the requested channel or explicit tag.
func (c *Client) ResolveRelease(ctx context.Context, channel Channel, targetTag string) (Release, Semver, error) {
	if tag := strings.TrimSpace(targetTag); tag != "" {
		return c.fetchExactTag(ctx, tag)
	}

	switch channel {
	case ChannelStable, "":
		url := fmt.Sprintf("%s/repos/%s/%s/releases/latest", c.apiBase(), c.owner(), c.repo())
		var rel Release
		if err := c.getJSON(ctx, url, &rel); err != nil {
			return Release{}, Semver{}, err
		}
		sv, err := ParseSemver(rel.TagName)
		if err != nil {
			return Release{}, Semver{}, fmt.Errorf("parse latest tag %q: %w", rel.TagName, err)
		}
		return rel, sv, nil

	case ChannelUnstable:
		url := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=30", c.apiBase(), c.owner(), c.repo())
		var rels []Release
		if err := c.getJSON(ctx, url, &rels); err != nil {
			return Release{}, Semver{}, err
		}
		var (
			best    Release
			bestVer Semver
			found   bool
		)
		for _, rel := range rels {
			if rel.Draft || len(rel.Assets) == 0 {
				continue
			}
			sv, err := ParseSemver(rel.TagName)
			if err != nil {
				continue
			}
			if !found || Compare(sv, bestVer) > 0 {
				best = rel
				bestVer = sv
				found = true
			}
		}
		if !found {
			return Release{}, Semver{}, errors.New("no published releases found")
		}
		return best, bestVer, nil

	default:
		return Release{}, Semver{}, fmt.Errorf("unsupported channel %q", channel)
	}
}

func (c *Client) fetchExactTag(ctx context.Context, rawTag string) (Release, Semver, error) {
	candidates := []string{rawTag}
	if !strings.HasPrefix(rawTag, "v") {
		candidates = []string{"v" + rawTag, rawTag}
	}

	var lastErr error
	for _, tag := range candidates {
		url := fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", c.apiBase(), c.owner(), c.repo(), tag)
		var rel Release
		err := c.getJSON(ctx, url, &rel)
		if err == nil {
			if rel.Draft {
				return Release{}, Semver{}, fmt.Errorf("release %q is a draft", rel.TagName)
			}
			sv, parseErr := ParseSemver(rel.TagName)
			if parseErr != nil {
				return Release{}, Semver{}, fmt.Errorf("parse tag %q: %w", rel.TagName, parseErr)
			}
			return rel, sv, nil
		}
		lastErr = err
		if !errors.Is(err, errNotFound) {
			return Release{}, Semver{}, err
		}
	}
	return Release{}, Semver{}, lastErr
}

func (c *Client) getJSON(ctx context.Context, url string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", errNotFound, url)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("github API %s returned %s: %s", url, resp.Status, strings.TrimSpace(string(body)))
	}

	dec := json.NewDecoder(io.LimitReader(resp.Body, maxManifestBytes))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode github response: %w", err)
	}
	return nil
}

// DownloadBytes fetches a URL into memory up to maxBytes.
func (c *Client) DownloadBytes(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download %s returned %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("asset %s exceeds %d bytes", url, maxBytes)
	}
	return data, nil
}

// OpenAsset opens an asset download stream; caller must close the returned ReadCloser.
func (c *Client) OpenAsset(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download %s returned %s", url, resp.Status)
	}
	return resp.Body, nil
}
