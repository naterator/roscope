package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	semver "github.com/blang/semver/v4"
)

const (
	maxMetadata            = 8 << 20
	maxDownload            = 64 << 20
	defaultMetadataTimeout = 30 * time.Second
	defaultDownloadTimeout = 15 * time.Minute
)

var releaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

var supportedReleaseTargets = map[string]struct{}{
	"darwin/amd64": {}, "darwin/arm64": {},
	"dragonfly/amd64": {},
	"freebsd/amd64":   {}, "freebsd/arm64": {},
	"illumos/amd64": {},
	"linux/amd64":   {}, "linux/arm": {}, "linux/arm64": {},
	"netbsd/amd64": {}, "netbsd/arm64": {},
	"openbsd/amd64": {}, "openbsd/arm64": {},
	"plan9/amd64":   {},
	"solaris/amd64": {},
	"windows/amd64": {}, "windows/arm64": {},
}

// AssetVerifier authenticates the exact release tag and downloaded asset.
type AssetVerifier func(context.Context, Release, Asset, string) error

type Client struct {
	HTTP       *http.Client
	APIBase    string
	Executable string
	OS, Arch   string

	// VerifyAsset is called after download and checksum validation, before
	// decompression or replacement.
	VerifyAsset AssetVerifier
}

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}

type Release struct {
	Tag        string  `json:"tag_name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Immutable  *bool   `json:"immutable"`
	Assets     []Asset `json:"assets"`
	HTMLURL    string  `json:"html_url"`
}

type CheckResult struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	URL       string `json:"url"`
}

type httpStatusError struct {
	URL        string
	StatusCode int
	Status     string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("download %s: HTTP %s", e.URL, e.Status)
}

// ValidVersion reports whether version is a supported explicit release spelling (1.2.3 or v1.2.3).
func ValidVersion(version string) bool {
	if !releaseTag.MatchString(version) {
		return false
	}
	_, err := semver.Parse(strings.TrimPrefix(version, "v"))
	return err == nil
}

func (c Client) defaults() Client {
	if c.HTTP == nil {
		if transport, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = transport.Clone()
			transport.ResponseHeaderTimeout = defaultMetadataTimeout
			c.HTTP = &http.Client{Transport: transport, Timeout: defaultDownloadTimeout}
		} else {
			c.HTTP = http.DefaultClient
		}
	}
	if c.APIBase == "" {
		c.APIBase = "https://api.github.com"
	}
	if c.OS == "" {
		c.OS = runtime.GOOS
	}
	if c.Arch == "" {
		c.Arch = runtime.GOARCH
	}
	if c.VerifyAsset == nil {
		c.VerifyAsset = defaultAssetVerifier(c)
	}
	return c
}

func (c Client) request(ctx context.Context, endpoint string) (io.ReadCloser, error) {
	c = c.defaults()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "roscope-updater")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, &httpStatusError{URL: endpoint, StatusCode: res.StatusCode, Status: res.Status}
	}
	return res.Body, nil
}

func (c Client) get(ctx context.Context, endpoint string, limit int64) ([]byte, error) {
	metadataContext, cancel := context.WithTimeout(ctx, defaultMetadataTimeout)
	defer cancel()
	body, err := c.request(metadataContext, endpoint)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	value, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(value)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes", limit)
	}
	return value, nil
}

func (c Client) Release(ctx context.Context, version string) (Release, error) {
	c = c.defaults()
	endpoint := "latest"
	if version != "" {
		if !ValidVersion(version) {
			return Release{}, fmt.Errorf("release version must be MAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH")
		}
		endpoint = "tags/" + version
	}
	base := strings.TrimRight(c.APIBase, "/") + "/repos/" + githubReleaseRepository + "/releases/"
	body, err := c.get(ctx, base+endpoint, maxMetadata)
	if err != nil && version != "" {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
			alternate := strings.TrimPrefix(version, "v")
			if !strings.HasPrefix(version, "v") {
				alternate = "v" + version
			}
			body, err = c.get(ctx, base+"tags/"+alternate, maxMetadata)
		}
	}
	if err != nil {
		return Release{}, err
	}
	var release Release
	if err := json.Unmarshal(body, &release); err != nil {
		return release, err
	}
	if release.Draft || version == "" && release.Prerelease {
		return release, fmt.Errorf("release is draft or prerelease")
	}
	if !ValidVersion(release.Tag) {
		return release, fmt.Errorf("invalid release tag %q", release.Tag)
	}
	if version != "" {
		requested, _ := semver.Parse(strings.TrimPrefix(version, "v"))
		actual, _ := semver.Parse(strings.TrimPrefix(release.Tag, "v"))
		if !actual.EQ(requested) {
			return release, fmt.Errorf("release endpoint returned %s instead of requested %s", release.Tag, version)
		}
	}
	return release, nil
}

func (c Client) Check(ctx context.Context, current, version string) (CheckResult, Release, error) {
	release, err := c.Release(ctx, version)
	if err != nil {
		return CheckResult{}, release, err
	}
	result := CheckResult{Current: current, Latest: release.Tag, URL: release.HTMLURL}
	latest, _ := semver.Parse(strings.TrimPrefix(release.Tag, "v"))
	have, err := semver.Parse(strings.TrimPrefix(current, "v"))
	if err != nil {
		result.Available = true
	} else if version != "" {
		result.Available = !latest.EQ(have)
	} else {
		result.Available = latest.GT(have)
	}
	return result, release, nil
}

func digest(asset Asset) (string, error) {
	value, ok := strings.CutPrefix(strings.TrimSpace(asset.Digest), "sha256:")
	if !ok || len(value) != 64 {
		return "", fmt.Errorf("release asset %s lacks a valid SHA-256 digest", asset.Name)
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", fmt.Errorf("release asset %s has an invalid SHA-256 digest: %w", asset.Name, err)
	}
	return strings.ToLower(value), nil
}

func (c Client) checksum(ctx context.Context, binary Asset, sidecar Asset) (string, error) {
	if sidecar.URL != "" {
		body, err := c.get(ctx, sidecar.URL, 64<<10)
		if err != nil {
			return "", fmt.Errorf("download checksum asset %q: %w", sidecar.Name, err)
		}
		value, err := parseSHA256File(string(body), binary.Name)
		if err != nil {
			return "", fmt.Errorf("parse checksum asset %q: %w", sidecar.Name, err)
		}
		return value, nil
	}
	return digest(binary)
}

func (c Client) Install(ctx context.Context, release Release) error {
	if release.Immutable != nil && !*release.Immutable {
		return fmt.Errorf("release %q is mutable and cannot be verified for self-update; download it manually from https://github.com/%s/releases/tag/%s", release.Tag, githubReleaseRepository, release.Tag)
	}
	c = c.defaults()
	if _, ok := supportedReleaseTargets[c.OS+"/"+c.Arch]; !ok {
		return fmt.Errorf("unsupported platform %s/%s", c.OS, c.Arch)
	}
	binary, sidecar, err := downloadForRuntime(release, c.OS, c.Arch)
	if err != nil {
		return err
	}
	expected, err := c.checksum(ctx, binary, sidecar)
	if err != nil {
		return err
	}
	target := c.Executable
	if target == "" {
		target, err = os.Executable()
		if err != nil {
			return fmt.Errorf("locate current executable: %w", err)
		}
	}
	if resolved, resolveErr := filepath.EvalSymlinks(target); resolveErr == nil {
		target = resolved
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("stat current executable %q: %w", target, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("installed executable %q is not a regular file", target)
	}

	dir := filepath.Dir(target)
	tempDir, err := os.MkdirTemp(dir, ".roscope-update-*")
	if err != nil {
		return replacementError(err, target, release.HTMLURL)
	}
	defer os.RemoveAll(tempDir)
	tempAsset := filepath.Join(tempDir, binary.Name)
	actual, err := c.downloadAsset(ctx, binary.URL, tempAsset)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("download release asset %q: %w", binary.Name, ctxErr)
	}
	if err != nil {
		return fmt.Errorf("download release asset %q: %w", binary.Name, err)
	}
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", binary.Name, actual, expected)
	}
	if err := c.VerifyAsset(ctx, release, binary, actual); err != nil {
		return fmt.Errorf("verify release asset attestation: %w", err)
	}

	installPath, err := extractReleaseBinary(tempAsset, binary.Name, c.OS)
	if err != nil {
		return fmt.Errorf("extract release asset %q: %w", binary.Name, err)
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o755
	}
	if err := os.Chmod(installPath, mode); err != nil {
		return fmt.Errorf("mark downloaded binary executable: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.OS == "windows" {
		oldPath := target + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(target, oldPath); err != nil {
			return replacementError(err, target, release.HTMLURL)
		}
		if err := os.Rename(installPath, target); err != nil {
			if rollbackErr := os.Rename(oldPath, target); rollbackErr != nil {
				return fmt.Errorf("replace current executable %q: %w (rollback failed: %v)", target, err, rollbackErr)
			}
			return fmt.Errorf("replace current executable %q: %w (previous executable restored)", target, err)
		}
	} else if err := os.Rename(installPath, target); err != nil {
		return replacementError(err, target, release.HTMLURL)
	}
	return nil
}

func (c Client) downloadAsset(ctx context.Context, endpoint, path string) (string, error) {
	downloadContext, cancel := context.WithTimeout(ctx, defaultDownloadTimeout)
	defer cancel()
	body, err := c.request(downloadContext, endpoint)
	if err != nil {
		return "", err
	}
	defer body.Close()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, maxDownload+1))
	if ctxErr := downloadContext.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		return "", err
	}
	if written > maxDownload {
		return "", fmt.Errorf("release download too large")
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), downloadContext.Err()
}

func parseSHA256File(content, assetName string) (string, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	unnamed := make([]string, 0, 1)
	for scanner.Scan() {
		checksum, name, ok := parseSHA256Line(scanner.Text())
		if !ok {
			continue
		}
		if name == "" {
			unnamed = append(unnamed, checksum)
		} else if name == assetName {
			return checksum, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if len(unnamed) == 1 {
		return unnamed[0], nil
	}
	if len(unnamed) > 1 {
		return "", fmt.Errorf("checksum file contained multiple unnamed digests")
	}
	return "", fmt.Errorf("checksum for %s not found", assetName)
}

func parseSHA256Line(line string) (string, string, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) > 0 && isHexSHA256(fields[0]) {
		name := ""
		if len(fields) > 1 {
			name = strings.TrimPrefix(fields[len(fields)-1], "*")
		}
		return strings.ToLower(fields[0]), name, true
	}
	if idx := strings.LastIndex(line, "="); idx >= 0 {
		candidate := strings.TrimSpace(line[idx+1:])
		if isHexSHA256(candidate) {
			return strings.ToLower(candidate), "", true
		}
	}
	return "", "", false
}

func isHexSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func replacementError(err error, target, releaseURL string) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("cannot replace %s: %w; download %s and replace the binary manually", target, err, releaseURL)
	}
	return err
}
