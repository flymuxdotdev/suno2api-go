package data

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/redis/go-redis/v9"
)

const (
	githubAPIBaseURL = "https://api.github.com"
	maxExtractedBin  = 256 << 20 // 256 MiB
)

var allowedReleaseDownloadHosts = map[string]bool{
	"api.github.com":                        true,
	"github.com":                            true,
	"objects.githubusercontent.com":         true,
	"release-assets.githubusercontent.com":  true,
	"github-releases.githubusercontent.com": true,
}

var releaseUpdateLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type systemUpdateCachePO struct {
	Release   releaseInfoPO `json:"release"`
	CheckedAt time.Time     `json:"checked_at"`
}

type releaseInfoPO struct {
	TagName     string           `json:"tag_name"`
	Name        string           `json:"name"`
	Body        string           `json:"body"`
	HTMLURL     string           `json:"html_url"`
	PublishedAt time.Time        `json:"published_at"`
	Prerelease  bool             `json:"prerelease"`
	Assets      []releaseAssetPO `json:"assets,omitempty"`
}

type releaseAssetPO struct {
	Name        string `json:"name"`
	DownloadURL string `json:"download_url"`
	Size        int64  `json:"size"`
}

type systemUpdateStore struct {
	local *memoryState
	rdb   redis.UniversalClient
}

// NewSystemUpdateStore uses the selected state backend for update checks and locks.
func NewSystemUpdateStore(d *Data) biz.SystemUpdateStore {
	return &systemUpdateStore{rdb: d.rdb, local: d.local}
}

func systemUpdateCacheKey() string { return redisKey("system", "update_check") }
func systemUpdateLockKey() string  { return redisKey("system", "update_lock") }

func (s *systemUpdateStore) GetCachedRelease(ctx context.Context) (*biz.SystemUpdateCacheEntry, error) {
	if s.rdb == nil {
		v, ok := readState[biz.SystemUpdateCacheEntry](s.local, systemUpdateCacheKey(), false)
		if !ok {
			return nil, nil
		}
		v.Release.Assets = append([]biz.ReleaseAsset(nil), v.Release.Assets...)
		return &v, nil
	}
	raw, err := s.rdb.Get(ctx, systemUpdateCacheKey()).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var po systemUpdateCachePO
	if err := json.Unmarshal(raw, &po); err != nil {
		return nil, err
	}
	assets := make([]biz.ReleaseAsset, len(po.Release.Assets))
	for i, a := range po.Release.Assets {
		assets[i] = biz.ReleaseAsset{Name: a.Name, DownloadURL: a.DownloadURL, Size: a.Size}
	}
	return &biz.SystemUpdateCacheEntry{
		Release: biz.ReleaseInfo{
			TagName:     po.Release.TagName,
			Name:        po.Release.Name,
			Body:        po.Release.Body,
			HTMLURL:     po.Release.HTMLURL,
			PublishedAt: po.Release.PublishedAt,
			Prerelease:  po.Release.Prerelease,
			Assets:      assets,
		},
		CheckedAt: po.CheckedAt,
	}, nil
}

func (s *systemUpdateStore) SetCachedRelease(ctx context.Context, entry *biz.SystemUpdateCacheEntry, ttl time.Duration) error {
	if s.rdb == nil && entry != nil {
		v := *entry
		v.Release.Assets = append([]biz.ReleaseAsset(nil), v.Release.Assets...)
		return s.local.put(systemUpdateCacheKey(), v, ttl)
	}
	if entry == nil {
		return nil
	}
	assets := make([]releaseAssetPO, len(entry.Release.Assets))
	for i, a := range entry.Release.Assets {
		assets[i] = releaseAssetPO{Name: a.Name, DownloadURL: a.DownloadURL, Size: a.Size}
	}
	raw, err := json.Marshal(systemUpdateCachePO{
		Release: releaseInfoPO{
			TagName:     entry.Release.TagName,
			Name:        entry.Release.Name,
			Body:        entry.Release.Body,
			HTMLURL:     entry.Release.HTMLURL,
			PublishedAt: entry.Release.PublishedAt,
			Prerelease:  entry.Release.Prerelease,
			Assets:      assets,
		},
		CheckedAt: entry.CheckedAt,
	})
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, systemUpdateCacheKey(), raw, ttl).Err()
}

func (s *systemUpdateStore) AcquireUpdateLock(ctx context.Context, ttl time.Duration) (string, bool, error) {

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", false, err
	}
	token := hex.EncodeToString(b[:])
	if s.rdb == nil {
		return token, s.local.lock(systemUpdateLockKey(), token, ttl, false), nil
	}
	ok, err := s.rdb.SetNX(ctx, systemUpdateLockKey(), token, ttl).Result()
	if err != nil {
		return "", false, err
	}
	return token, ok, nil
}

func (s *systemUpdateStore) ReleaseUpdateLock(ctx context.Context, token string) error {
	if s.rdb == nil {
		return s.local.unlock(systemUpdateLockKey(), token)
	}
	if token == "" {
		return nil
	}
	return releaseUpdateLockScript.Run(ctx, s.rdb, []string{systemUpdateLockKey()}, token).Err()
}

type githubReleaseClient struct {
	apiBase        string
	token          string
	apiHTTP        *http.Client
	downloadHTTP   *http.Client
	allowAnyHost   bool // test-only override for httptest servers
	proxyConfigErr error
}

// NewGitHubReleaseClient queries GitHub Releases and downloads verified assets.
func NewGitHubReleaseClient(cfg *conf.Update) biz.ReleaseClient {
	var token, rawProxy string
	if cfg != nil {
		token = strings.TrimSpace(cfg.GetGithubToken())
		rawProxy = strings.TrimSpace(cfg.GetProxyUrl())
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	var proxyErr error
	if rawProxy != "" {
		u, err := url.Parse(rawProxy)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Host == "" {
			proxyErr = fmt.Errorf("invalid update.proxy_url")
		} else {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	c := &githubReleaseClient{
		apiBase:        githubAPIBaseURL,
		token:          token,
		proxyConfigErr: proxyErr,
	}
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if !c.allowAnyHost {
			if err := validateDownloadURL(req.URL); err != nil {
				return err
			}
		}
		// Never forward a GitHub API token to S3 / CDN / non-API redirect targets.
		if !strings.EqualFold(req.URL.Hostname(), "api.github.com") {
			req.Header.Del("Authorization")
		}
		return nil
	}
	c.apiHTTP = &http.Client{
		Transport:     transport,
		Timeout:       12 * time.Second,
		CheckRedirect: checkRedirect,
	}
	c.downloadHTTP = &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Minute,
		CheckRedirect: checkRedirect,
	}
	return c
}

type ghReleaseResponse struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

func (r ghReleaseResponse) toBiz() *biz.ReleaseInfo {
	assets := make([]biz.ReleaseAsset, len(r.Assets))
	for i, a := range r.Assets {
		assets[i] = biz.ReleaseAsset{
			Name:        a.Name,
			DownloadURL: a.BrowserDownloadURL,
			Size:        a.Size,
		}
	}
	return &biz.ReleaseInfo{
		TagName:     strings.TrimSpace(r.TagName),
		Name:        strings.TrimSpace(r.Name),
		Body:        r.Body,
		HTMLURL:     strings.TrimSpace(r.HTMLURL),
		PublishedAt: r.PublishedAt,
		Prerelease:  r.Prerelease,
		Assets:      assets,
	}
}

func (c *githubReleaseClient) LatestRelease(ctx context.Context, repo string) (*biz.ReleaseInfo, error) {
	if c.proxyConfigErr != nil {
		return nil, c.proxyConfigErr
	}
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if parts := strings.Split(repo, "/"); len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("invalid github repo %q", repo)
	}
	latestURL := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(c.apiBase, "/"), repo)
	rel, status, err := c.fetchSingleRelease(ctx, latestURL)
	if err == nil && rel != nil && rel.TagName != "" {
		return rel, nil
	}
	// Pre-launch repos with only prerelease tags return 404 on /releases/latest;
	// fall back to the newest non-draft release from /releases.
	if status == http.StatusNotFound {
		listURL := fmt.Sprintf("%s/repos/%s/releases?per_page=10", strings.TrimRight(c.apiBase, "/"), repo)
		return c.fetchNewestRelease(ctx, listURL)
	}
	return nil, err
}

func (c *githubReleaseClient) newAPIRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "suno2api-go")
	if c.token != "" && (c.allowAnyHost || strings.EqualFold(req.URL.Hostname(), "api.github.com")) {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return req, nil
}

func (c *githubReleaseClient) fetchSingleRelease(ctx context.Context, rawURL string) (*biz.ReleaseInfo, int, error) {
	req, err := c.newAPIRequest(ctx, rawURL)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.apiHTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("github api returned status %d", resp.StatusCode)
	}
	var out ghReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, resp.StatusCode, err
	}
	return out.toBiz(), resp.StatusCode, nil
}

func (c *githubReleaseClient) fetchNewestRelease(ctx context.Context, rawURL string) (*biz.ReleaseInfo, error) {
	req, err := c.newAPIRequest(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	resp, err := c.apiHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github api returned status %d", resp.StatusCode)
	}
	var list []ghReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return nil, err
	}
	for _, item := range list {
		if !item.Draft && strings.TrimSpace(item.TagName) != "" {
			return item.toBiz(), nil
		}
	}
	return nil, errors.New("no published releases found")
}

func (c *githubReleaseClient) DownloadAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if c.proxyConfigErr != nil {
		return nil, c.proxyConfigErr
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid asset url: %w", err)
	}
	if !c.allowAnyHost {
		if err := validateDownloadURL(parsed); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "suno2api-go")
	resp, err := c.downloadHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("asset download returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("asset exceeds maximum size of %d bytes", maxBytes)
	}
	return data, nil
}

func validateDownloadURL(u *url.URL) error {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return errors.New("release download url must use https")
	}
	host := strings.ToLower(u.Hostname())
	if !allowedReleaseDownloadHosts[host] {
		return fmt.Errorf("disallowed release download host %q", host)
	}
	return nil
}

type binaryUpdater struct {
	exePath func() (string, error)
	signal  func() error
}

// NewBinaryUpdater atomically replaces the current standalone binary on disk
// and triggers a graceful SIGTERM shutdown.
func NewBinaryUpdater() biz.BinaryUpdater {
	return &binaryUpdater{
		exePath: resolveCurrentExecutable,
		signal:  sendGracefulStopSignal,
	}
}

func resolveCurrentExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func sendGracefulStopSignal() error {
	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return proc.Signal(os.Interrupt)
	}
	return proc.Signal(syscall.SIGTERM)
}

func (u *binaryUpdater) ReplaceCurrentBinary(_ context.Context, archiveName string, archiveBytes []byte, expectedSHA256 string) error {
	sum := sha256.Sum256(archiveBytes)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), expectedSHA256) {
		return errors.New("archive sha256 mismatch")
	}

	targetBin := "suno2api"
	if runtime.GOOS == "windows" || strings.HasSuffix(strings.ToLower(archiveName), ".zip") {
		if strings.Contains(strings.ToLower(archiveName), "windows") || runtime.GOOS == "windows" {
			targetBin = "suno2api.exe"
		}
	}

	var binBytes []byte
	var err error
	lowerName := strings.ToLower(archiveName)
	switch {
	case strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz"):
		binBytes, err = extractBinaryFromTarGz(archiveBytes, targetBin)
	case strings.HasSuffix(lowerName, ".zip"):
		binBytes, err = extractBinaryFromZip(archiveBytes, targetBin)
	default:
		return fmt.Errorf("unsupported archive format %q", archiveName)
	}
	if err != nil {
		return err
	}

	exe, err := u.exePath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	tmpFile, err := os.CreateTemp(dir, ".suno2api-update-*")
	if err != nil {
		return fmt.Errorf("create temp binary in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(binBytes); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	backupPath := exe + ".backup"
	_ = os.Remove(backupPath)
	if err := os.Rename(exe, backupPath); err != nil {
		return fmt.Errorf("backup current binary: %w", err)
	}
	if err := os.Rename(tmpPath, exe); err != nil {
		// Best-effort rollback to keep the installation intact.
		_ = os.Rename(backupPath, exe)
		return fmt.Errorf("install updated binary: %w", err)
	}
	cleanupTmp = false
	return nil
}

func (u *binaryUpdater) ScheduleGracefulRestart(delay time.Duration) error {
	if delay < 0 {
		delay = 0
	}
	go func() {
		time.Sleep(delay)
		_ = u.signal()
	}()
	return nil
}

func safeArchiveBaseName(entryName string) (string, bool) {
	clean := filepath.ToSlash(strings.TrimSpace(entryName))
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" || strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
		return "", false
	}
	// Only accept top-level binary in the archive (no nested directory hijack).
	if strings.Contains(clean, "/") {
		return "", false
	}
	return clean, true
}

func extractBinaryFromTarGz(archive []byte, wantName string) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open gzip: %w", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name, ok := safeArchiveBaseName(hdr.Name)
		if !ok || name != wantName {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxExtractedBin+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxExtractedBin || len(data) == 0 {
			return nil, fmt.Errorf("extracted binary %s has invalid size %d", wantName, len(data))
		}
		return data, nil
	}
	return nil, fmt.Errorf("binary %s not found in tar.gz archive", wantName)
}

func extractBinaryFromZip(archive []byte, wantName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, ok := safeArchiveBaseName(f.Name)
		if !ok || name != wantName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, maxExtractedBin+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, rerr
		}
		if int64(len(data)) > maxExtractedBin || len(data) == 0 {
			return nil, fmt.Errorf("extracted binary %s has invalid size %d", wantName, len(data))
		}
		return data, nil
	}
	return nil, fmt.Errorf("binary %s not found in zip archive", wantName)
}
