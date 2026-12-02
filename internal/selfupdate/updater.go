package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultRepo    = "gcxixi/skillctl"
	DefaultAPIBase = "https://api.github.com"
	maxBinaryBytes = 128 * 1024 * 1024 // 128 MiB safety ceiling
)

// ReleaseAsset represents a single downloadable asset in a GitHub Release response.
type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// ReleaseInfo represents minimal metadata returned by GitHub's Releases API.
type ReleaseInfo struct {
	TagName string         `json:"tag_name"`
	HTMLURL string         `json:"html_url"`
	Assets  []ReleaseAsset `json:"assets"`
}

// Options configures a self-upgrade check or execution.
type Options struct {
	CurrentVersion string
	TargetTag      string // Empty means "latest"
	Repo           string // Defaults to DefaultRepo ("gcxixi/skillctl")
	APIBaseURL     string // Defaults to DefaultAPIBase ("https://api.github.com")
	GOOS           string // Defaults to runtime.GOOS
	GOARCH         string // Defaults to runtime.GOARCH
	ExecutablePath string // Defaults to CurrentExecutablePath()
	Force          bool
	CheckOnly      bool
	HTTPClient     *http.Client
}

// Result reports the outcome of a self-upgrade operation.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	ExecutablePath string
	AssetName      string
	ReleaseURL     string
	UpToDate       bool
	Updated        bool
	CheckOnly      bool
}

// CurrentExecutablePath resolves the real filesystem path of the currently running `skillctl` binary.
func CurrentExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate current executable: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(exe)
	if err == nil && realPath != "" {
		return realPath, nil
	}
	return filepath.Abs(exe)
}

// Run checks GitHub Releases and atomically upgrades the binary at ExecutablePath in-place.
func Run(ctx context.Context, opts Options) (*Result, error) {
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBase
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	execPath := strings.TrimSpace(opts.ExecutablePath)
	if execPath == "" {
		var err error
		execPath, err = CurrentExecutablePath()
		if err != nil {
			return nil, err
		}
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}

	rel, err := fetchRelease(ctx, client, apiBase, repo, opts.TargetTag)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, errors.New("remote release response did not include tag_name")
	}

	res := &Result{
		CurrentVersion: opts.CurrentVersion,
		LatestVersion:  rel.TagName,
		ExecutablePath: execPath,
		ReleaseURL:     rel.HTMLURL,
		CheckOnly:      opts.CheckOnly,
	}

	if !opts.Force && isSameVersion(opts.CurrentVersion, rel.TagName) {
		res.UpToDate = true
		return res, nil
	}

	asset, isArchive, archiveFmt, err := selectPlatformAsset(rel, goos, goarch)
	if err != nil {
		return nil, err
	}
	res.AssetName = asset.Name

	if opts.CheckOnly {
		return res, nil
	}

	// Fetch optional checksums.txt for SHA-256 verification
	expectedSum, err := fetchExpectedChecksum(ctx, client, rel, asset.Name)
	if err != nil {
		return nil, err
	}

	rawAsset, err := downloadBytes(ctx, client, asset.BrowserDownloadURL, maxBinaryBytes)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}

	if expectedSum != "" {
		sum := sha256.Sum256(rawAsset)
		gotSum := hex.EncodeToString(sum[:])
		if !strings.EqualFold(gotSum, expectedSum) {
			return nil, fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset.Name, expectedSum, gotSum)
		}
	}

	var newBin []byte
	if isArchive {
		wantBinName := "skillctl"
		if goos == "windows" {
			wantBinName = "skillctl.exe"
		}
		newBin, err = extractBinaryFromArchive(rawAsset, archiveFmt, wantBinName)
		if err != nil {
			return nil, fmt.Errorf("extract binary from %s: %w", asset.Name, err)
		}
	} else {
		newBin = rawAsset
	}

	if len(newBin) == 0 {
		return nil, errors.New("downloaded binary payload is empty")
	}

	if err := replaceExecutableAtomic(execPath, newBin, goos); err != nil {
		return nil, err
	}

	res.Updated = true
	return res, nil
}

func fetchRelease(ctx context.Context, client *http.Client, apiBase, repo, targetTag string) (*ReleaseInfo, error) {
	var url string
	tag := strings.TrimSpace(targetTag)
	if tag == "" || strings.EqualFold(tag, "latest") {
		url = fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	} else {
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, tag)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "skillctl-selfupdate")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query GitHub release %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("no published GitHub release found at %s", url)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var info ReleaseInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode GitHub release JSON: %w", err)
	}
	return &info, nil
}

func selectPlatformAsset(rel *ReleaseInfo, goos, goarch string) (ReleaseAsset, bool, string, error) {
	tag := rel.TagName
	ext := ""
	archiveExt := ".tar.gz"
	archiveFmt := "tar.gz"
	if goos == "windows" {
		ext = ".exe"
		archiveExt = ".zip"
		archiveFmt = "zip"
	}

	wantArchive := fmt.Sprintf("skillctl_%s_%s_%s%s", tag, goos, goarch, archiveExt)
	wantRaw := fmt.Sprintf("skillctl-%s-%s-%s%s", tag, goos, goarch, ext)

	for _, a := range rel.Assets {
		if a.Name == wantArchive {
			return a, true, archiveFmt, nil
		}
	}
	for _, a := range rel.Assets {
		if a.Name == wantRaw {
			return a, false, "", nil
		}
	}

	return ReleaseAsset{}, false, "", fmt.Errorf("release %s does not provide an asset for %s/%s (expected %s or %s)",
		tag, goos, goarch, wantArchive, wantRaw)
}

func fetchExpectedChecksum(ctx context.Context, client *http.Client, rel *ReleaseInfo, assetName string) (string, error) {
	var checksumURL string
	for _, a := range rel.Assets {
		if a.Name == "checksums.txt" {
			checksumURL = a.BrowserDownloadURL
			break
		}
	}
	if checksumURL == "" {
		return "", nil
	}

	data, err := downloadBytes(ctx, client, checksumURL, 1024*1024)
	if err != nil {
		return "", fmt.Errorf("download checksums.txt: %w", err)
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			fname := strings.TrimPrefix(fields[1], "*")
			if fname == assetName {
				return fields[0], nil
			}
		}
	}
	return "", fmt.Errorf("asset %q not listed in checksums.txt", assetName)
}

func downloadBytes(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "skillctl-selfupdate")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response from %s exceeds size limit (%d bytes)", url, limit)
	}
	return data, nil
}

func extractBinaryFromArchive(raw []byte, format, wantBinName string) ([]byte, error) {
	switch format {
	case "tar.gz":
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA) && filepath.Base(hdr.Name) == wantBinName {
				return io.ReadAll(io.LimitReader(tr, maxBinaryBytes))
			}
		}
		return nil, fmt.Errorf("binary %q not found inside tar.gz archive", wantBinName)

	case "zip":
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == wantBinName {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				data, readErr := io.ReadAll(io.LimitReader(rc, maxBinaryBytes))
				_ = rc.Close()
				return data, readErr
			}
		}
		return nil, fmt.Errorf("binary %q not found inside zip archive", wantBinName)

	default:
		return nil, fmt.Errorf("unsupported archive format %q", format)
	}
}

// replaceExecutableAtomic writes the new binary to a fresh inode in the same directory and atomically renames it
// over targetPath (avoiding Apple Silicon macOS SIGKILL vnode code-signature cache corruption and busy-text issues).
func replaceExecutableAtomic(targetPath string, newBin []byte, goos string) error {
	dir := filepath.Dir(targetPath)
	mode := os.FileMode(0o755)
	if info, err := os.Stat(targetPath); err == nil {
		mode = info.Mode().Perm() | 0o111
	}

	tmpFile, err := os.CreateTemp(dir, ".skillctl-upgrade-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("permission denied writing to %q (try running `sudo skillctl upgrade` or move skillctl to a user-writable directory)", dir)
		}
		return fmt.Errorf("create temp binary in %q: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(newBin); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp binary: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return fmt.Errorf("chmod temp binary: %w", err)
	}

	if goos == "windows" {
		oldBackup := targetPath + ".old"
		_ = os.Remove(oldBackup)
		if _, statErr := os.Stat(targetPath); statErr == nil {
			if err := os.Rename(targetPath, oldBackup); err != nil {
				return fmt.Errorf("move running windows executable to backup: %w", err)
			}
		}
		if err := os.Rename(tmpPath, targetPath); err != nil {
			_ = os.Rename(oldBackup, targetPath)
			return fmt.Errorf("install upgraded executable: %w", err)
		}
		cleanupTmp = false
		_ = os.Remove(oldBackup)
		return nil
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("permission denied replacing %q (try running `sudo skillctl upgrade`)", targetPath)
		}
		return fmt.Errorf("replace executable %q: %w", targetPath, err)
	}
	cleanupTmp = false
	return nil
}

func isSameVersion(cur, remote string) bool {
	c := normalizeVer(cur)
	r := normalizeVer(remote)
	if c == "" || c == "dev" || strings.Contains(c, "-dirty") || strings.Contains(c, "-g") {
		return false
	}
	return c == r
}

func normalizeVer(v string) string {
	s := strings.TrimSpace(v)
	// Strip optional platform suffix like "v0.3.0 (darwin/arm64)" if passed
	if sp := strings.IndexByte(s, ' '); sp > 0 {
		s = s[:sp]
	}
	return strings.TrimPrefix(strings.ToLower(s), "v")
}
