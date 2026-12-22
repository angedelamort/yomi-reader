// Package update installs reMarkable binaries from Yomi's GitHub releases.
package update

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	repoURL       = "https://github.com/angedelamort/yomi-reader"
	latestURL     = "https://api.github.com/repos/angedelamort/yomi-reader/releases/latest"
	assetName     = "yomi-rm-linux-armv7"
	maxBinarySize = 64 << 20
)

// Version is set to the release tag by the release workflow.
var Version = "dev"

var githubClient = &http.Client{
	Timeout: 2 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("invalid download redirect")
		}
		return nil
	},
}

type Release struct {
	Tag    string
	URL    string
	Size   int64
	digest []byte
}

// Check returns the latest stable release if it is newer than the running
// release. An unversioned local build can explicitly install a tagged release.
func Check(ctx context.Context) (*Release, error) {
	return check(ctx, githubClient, latestURL, Version)
}

func check(ctx context.Context, client *http.Client, endpoint, current string) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("check GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub release check returned HTTP %d", resp.StatusCode)
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return nil, fmt.Errorf("read GitHub release: %w", err)
	}
	latest := parseVersion(release.Tag)
	if latest == nil || release.Draft || release.Prerelease {
		return nil, fmt.Errorf("GitHub returned an unsupported release tag %q", release.Tag)
	}
	// Local builds can record the last release they were built from with a
	// -dev suffix, so an unpublished build won't downgrade to that release.
	if installed := parseVersion(strings.TrimSuffix(current, "-dev")); installed != nil && slices.Compare(latest, installed) <= 0 {
		return nil, nil
	}
	for _, asset := range release.Assets {
		if asset.Name != assetName {
			continue
		}
		if asset.Size <= 0 || asset.Size > maxBinarySize {
			return nil, errors.New("invalid reMarkable release asset")
		}
		digest, err := hex.DecodeString(strings.TrimPrefix(asset.Digest, "sha256:"))
		if err != nil || !strings.HasPrefix(asset.Digest, "sha256:") || len(digest) != sha256.Size {
			return nil, errors.New("GitHub release has no valid SHA-256 digest")
		}
		// Construct the trusted asset URL from the tag and filename so a GitHub
		// repository rename can redirect both the API and the asset download.
		url := repoURL + "/releases/download/" + release.Tag + "/" + assetName
		return &Release{Tag: release.Tag, URL: url, Size: asset.Size, digest: digest}, nil
	}
	return nil, errors.New("latest release has no reMarkable binary")
}

func parseVersion(tag string) []uint64 {
	if !strings.HasPrefix(tag, "v") {
		return nil
	}
	parts := strings.Split(tag[1:], ".")
	if len(parts) != 3 {
		return nil
	}
	version := make([]uint64, len(parts))
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return nil
		}
		version[i] = n
	}
	return version
}

// Supported restricts executable replacement to the tablet build.
func Supported() bool {
	return runtime.GOOS == "linux" && runtime.GOARCH == "arm"
}

// Install downloads, verifies and atomically replaces the running executable.
// The previous executable remains available alongside it as .previous.
func Install(ctx context.Context, release *Release) (string, error) {
	if !Supported() {
		return "", errors.New("installation is available on the reMarkable tablet")
	}
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	running, err := os.Stat("/proc/self/exe")
	if err != nil {
		return "", err
	}
	if err := install(ctx, githubClient, path, running, release); err != nil {
		return "", err
	}
	return path, nil
}

func install(ctx context.Context, client *http.Client, path string, running os.FileInfo, release *Release) error {
	if release == nil || release.Size <= 0 || release.Size > maxBinarySize || len(release.digest) != sha256.Size {
		return errors.New("invalid update metadata")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, release.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".yomi-rm-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(resp.Body, release.Size+1))
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	if size != release.Size || !slices.Equal(hash.Sum(nil), release.digest) {
		return errors.New("download size or SHA-256 digest did not match")
	}
	binary, err := elf.NewFile(file)
	if err != nil {
		return fmt.Errorf("invalid reMarkable executable: %w", err)
	}
	if binary.Machine != elf.EM_ARM || binary.Class != elf.ELFCLASS32 || binary.Data != elf.ELFDATA2LSB || binary.Type != elf.ET_EXEC {
		return errors.New("download is not a 32-bit ARM executable")
	}
	if err := file.Chmod(0o755); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(current, running) {
		return errors.New("executable changed; reopen Yomi and check again")
	}
	backup := path + ".previous"
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Link(path, backup); err != nil {
		return fmt.Errorf("back up current executable: %w", err)
	}
	return os.Rename(file.Name(), path)
}

// RestartRequired tells the entrypoint to release input and framebuffer
// resources before replacing the running process.
type RestartRequired struct {
	Path string
}

func (r *RestartRequired) Error() string { return "restart requested after update" }
