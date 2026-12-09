package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
)

const (
	BuildChannelSource     = "source"
	BuildChannelContainer  = "container"
	BuildChannelKubernetes = "kubernetes"
	BuildChannelBinary     = "binary"

	DefaultUpdateGitHubRepo = "flymuxdotdev/suno2api-go"

	systemUpdateCacheTTL = 30 * time.Minute
	systemUpdateLockTTL  = 10 * time.Minute

	maxChecksumsFileBytes = 1 << 20   // 1 MiB
	maxReleaseArchiveSize = 256 << 20 // 256 MiB
)

var (
	ErrSelfUpdateDisabled = errors.Forbidden(v1.ErrorReason_SELF_UPDATE_DISABLED.String(), "In-place self-update is only available for standalone release binaries with SUNO2API_UPDATE_SELF_UPDATE_ENABLED=true")
	ErrUpdateInProgress   = errors.Conflict(v1.ErrorReason_UPDATE_IN_PROGRESS.String(), "An update is already in progress")
	ErrNoUpdateAvailable  = errors.BadRequest(v1.ErrorReason_NO_UPDATE_AVAILABLE.String(), "Already running the latest version")
	ErrUpdateFailed       = errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "System update failed")
)

// BuildInfo carries the compile-time version and distribution channel.
type BuildInfo struct {
	Version string
	Channel string
}

// ReleaseAsset describes one downloadable artifact attached to a GitHub Release.
type ReleaseAsset struct {
	Name        string
	DownloadURL string
	Size        int64
}

// ReleaseInfo describes a published GitHub Release.
type ReleaseInfo struct {
	TagName     string
	Name        string
	Body        string
	HTMLURL     string
	PublishedAt time.Time
	Prerelease  bool
	Assets      []ReleaseAsset
}

// SystemUpdateCacheEntry is stored in Redis across replicas.
type SystemUpdateCacheEntry struct {
	Release   ReleaseInfo
	CheckedAt time.Time
}

// SystemUpdateInfo is the domain view returned by CheckUpdate.
type SystemUpdateInfo struct {
	CurrentVersion  string
	LatestVersion   string
	HasUpdate       bool
	BuildChannel    string
	CanSelfUpdate   bool
	RestartRequired bool
	Cached          bool
	CheckedAt       time.Time
	Warning         string
	DockerImage     string
	MCPDockerImage  string
	Release         *ReleaseInfo
}

// SystemUpdateResult is returned after a bare-binary update succeeds on disk.
type SystemUpdateResult struct {
	PreviousVersion  string
	InstalledVersion string
	RestartRequired  bool
	Message          string
}

// SystemUpdateStore persists shared update-check cache and the single-flight
// update lock in Redis.
type SystemUpdateStore interface {
	GetCachedRelease(ctx context.Context) (*SystemUpdateCacheEntry, error)
	SetCachedRelease(ctx context.Context, entry *SystemUpdateCacheEntry, ttl time.Duration) error
	AcquireUpdateLock(ctx context.Context, ttl time.Duration) (token string, acquired bool, err error)
	ReleaseUpdateLock(ctx context.Context, token string) error
}

// ReleaseClient fetches release metadata and binary artifacts from GitHub.
type ReleaseClient interface {
	LatestRelease(ctx context.Context, repo string) (*ReleaseInfo, error)
	DownloadAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error)
}

// BinaryUpdater replaces the running standalone binary on disk and triggers a
// graceful restart via SIGTERM.
type BinaryUpdater interface {
	ReplaceCurrentBinary(ctx context.Context, archiveName string, archiveBytes []byte, expectedSHA256 string) error
	ScheduleGracefulRestart(delay time.Duration) error
}

// SystemUpdateUsecase checks GitHub releases for newer versions and, when
// explicitly enabled on standalone release binaries, performs verified in-place
// updates and graceful restarts.
type SystemUpdateUsecase struct {
	build         BuildInfo
	repo          string
	selfEnabled   bool
	store         SystemUpdateStore
	releases      ReleaseClient
	updater       BinaryUpdater
	detectRuntime func() string
	goos          string
	goarch        string
	now           func() time.Time

	mu               sync.Mutex
	installedVersion string
}

func NewSystemUpdateUsecase(
	build BuildInfo,
	cfg *conf.Update,
	store SystemUpdateStore,
	releases ReleaseClient,
	updater BinaryUpdater,
) *SystemUpdateUsecase {
	repo := DefaultUpdateGitHubRepo
	selfEnabled := false
	if cfg != nil {
		if r := strings.TrimSpace(cfg.GetGithubRepo()); r != "" {
			repo = r
		}
		selfEnabled = cfg.GetSelfUpdateEnabled()
	}
	return &SystemUpdateUsecase{
		build:         build,
		repo:          repo,
		selfEnabled:   selfEnabled,
		store:         store,
		releases:      releases,
		updater:       updater,
		detectRuntime: detectRuntimeChannel,
		goos:          runtime.GOOS,
		goarch:        runtime.GOARCH,
		now:           func() time.Time { return time.Now().UTC() },
	}
}

func (uc *SystemUpdateUsecase) effectiveChannel() string {
	if uc.detectRuntime != nil {
		if ch := uc.detectRuntime(); ch != "" {
			return ch
		}
	}
	switch strings.ToLower(strings.TrimSpace(uc.build.Channel)) {
	case BuildChannelKubernetes:
		return BuildChannelKubernetes
	case BuildChannelContainer:
		return BuildChannelContainer
	case BuildChannelBinary:
		return BuildChannelBinary
	default:
		return BuildChannelSource
	}
}

func (uc *SystemUpdateUsecase) canSelfUpdate() bool {
	return uc.effectiveChannel() == BuildChannelBinary && uc.selfEnabled && uc.updater != nil
}

func (uc *SystemUpdateUsecase) currentVersion() string {
	v := strings.TrimSpace(uc.build.Version)
	if v == "" {
		return "dev"
	}
	return v
}

func (uc *SystemUpdateUsecase) dockerImages() (string, string) {
	base := "ghcr.io/" + strings.ToLower(strings.Trim(uc.repo, "/"))
	return base, base + "-mcp"
}

func (uc *SystemUpdateUsecase) restartRequired() bool {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	return uc.installedVersion != "" && uc.installedVersion != uc.currentVersion()
}

// CheckUpdate returns current build metadata and the latest published release.
// Results are cached in Redis across replicas unless force is true.
func (uc *SystemUpdateUsecase) CheckUpdate(ctx context.Context, force bool) (*SystemUpdateInfo, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return nil, err
	}

	cur := uc.currentVersion()
	channel := uc.effectiveChannel()
	dockerImg, mcpImg := uc.dockerImages()
	info := &SystemUpdateInfo{
		CurrentVersion:  cur,
		BuildChannel:    channel,
		CanSelfUpdate:   uc.canSelfUpdate(),
		RestartRequired: uc.restartRequired(),
		DockerImage:     dockerImg,
		MCPDockerImage:  mcpImg,
	}

	var cached *SystemUpdateCacheEntry
	if uc.store != nil {
		if entry, err := uc.store.GetCachedRelease(ctx); err == nil && entry != nil && entry.Release.TagName != "" {
			cached = entry
			if !force {
				applyReleaseToInfo(info, &entry.Release, entry.CheckedAt, true)
				return info, nil
			}
		}
	}

	if uc.releases == nil {
		info.Warning = "Release check client is not configured."
		info.CheckedAt = uc.now()
		return info, nil
	}

	rel, err := uc.releases.LatestRelease(ctx, uc.repo)
	if err != nil {
		log.Warn("system update check failed", "repo", uc.repo, "err", err)
		if cached != nil {
			applyReleaseToInfo(info, &cached.Release, cached.CheckedAt, true)
			info.Warning = "Could not reach GitHub; showing cached release info."
			return info, nil
		}
		info.CheckedAt = uc.now()
		info.Warning = "Could not reach GitHub releases. Check network or proxy settings."
		return info, nil
	}

	checkedAt := uc.now()
	if uc.store != nil {
		_ = uc.store.SetCachedRelease(ctx, &SystemUpdateCacheEntry{
			Release:   *rel,
			CheckedAt: checkedAt,
		}, systemUpdateCacheTTL)
	}
	applyReleaseToInfo(info, rel, checkedAt, false)
	return info, nil
}

func applyReleaseToInfo(info *SystemUpdateInfo, rel *ReleaseInfo, checkedAt time.Time, cached bool) {
	if rel == nil {
		return
	}
	cp := *rel
	info.LatestVersion = cp.TagName
	info.HasUpdate = IsNewerRelease(cp.TagName, info.CurrentVersion)
	info.Cached = cached
	info.CheckedAt = checkedAt
	info.Release = &cp
}

// ApplyUpdate downloads the latest release archive for the running OS/arch,
// verifies its SHA256 against SHA256SUMS.txt, and atomically replaces the
// current binary. Strictly restricted to standalone release binaries with
// self_update_enabled=true.
func (uc *SystemUpdateUsecase) ApplyUpdate(ctx context.Context) (*SystemUpdateResult, error) {
	if _, err := Require(ctx, PermSystemUpdate); err != nil {
		return nil, err
	}
	if !uc.canSelfUpdate() {
		return nil, ErrSelfUpdateDisabled
	}
	if uc.releases == nil {
		return nil, ErrUpdateFailed
	}

	// Detach from the HTTP request deadline so a reverse proxy or client
	// timeout never interrupts an in-flight download/swap.
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), systemUpdateLockTTL)
	defer cancel()

	var lockToken string
	if uc.store != nil {
		token, acquired, err := uc.store.AcquireUpdateLock(uctx, systemUpdateLockTTL)
		if err != nil {
			log.Error("system update lock failed", "err", err)
			return nil, ErrUpdateFailed
		}
		if !acquired {
			return nil, ErrUpdateInProgress
		}
		lockToken = token
		defer func() {
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer rcancel()
			_ = uc.store.ReleaseUpdateLock(rctx, lockToken)
		}()
	}

	rel, err := uc.releases.LatestRelease(uctx, uc.repo)
	if err != nil {
		log.Error("system update fetch release failed", "repo", uc.repo, "err", err)
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "Failed to fetch latest release from GitHub")
	}
	cur := uc.currentVersion()
	if !IsNewerRelease(rel.TagName, cur) {
		return nil, ErrNoUpdateAvailable
	}

	archiveName := releaseArchiveName(rel.TagName, uc.goos, uc.goarch)
	archiveAsset, ok := findAsset(rel.Assets, archiveName)
	if !ok {
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), fmt.Sprintf("Release %s has no asset %s", rel.TagName, archiveName))
	}
	checksumAsset, ok := findAsset(rel.Assets, "SHA256SUMS.txt")
	if !ok {
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), fmt.Sprintf("Release %s is missing SHA256SUMS.txt", rel.TagName))
	}

	checksumBytes, err := uc.releases.DownloadAsset(uctx, checksumAsset.DownloadURL, maxChecksumsFileBytes)
	if err != nil {
		log.Error("system update download checksums failed", "err", err)
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "Failed to download SHA256SUMS.txt")
	}
	expectedSHA, ok := ParseSHA256Sums(string(checksumBytes), archiveName)
	if !ok {
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), fmt.Sprintf("SHA256SUMS.txt has no entry for %s", archiveName))
	}

	archiveBytes, err := uc.releases.DownloadAsset(uctx, archiveAsset.DownloadURL, maxReleaseArchiveSize)
	if err != nil {
		log.Error("system update download archive failed", "asset", archiveName, "err", err)
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "Failed to download release archive")
	}
	sum := sha256.Sum256(archiveBytes)
	actualSHA := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actualSHA, expectedSHA) {
		log.Error("system update checksum mismatch", "asset", archiveName, "expected", expectedSHA, "actual", actualSHA)
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "Downloaded archive failed SHA256 verification")
	}

	if err := uc.updater.ReplaceCurrentBinary(uctx, archiveName, archiveBytes, expectedSHA); err != nil {
		log.Error("system update replace binary failed", "asset", archiveName, "err", err)
		return nil, errors.New(502, v1.ErrorReason_UPDATE_FAILED.String(), "Failed to replace binary on disk")
	}

	uc.mu.Lock()
	uc.installedVersion = rel.TagName
	uc.mu.Unlock()

	if uc.store != nil {
		_ = uc.store.SetCachedRelease(uctx, &SystemUpdateCacheEntry{
			Release:   *rel,
			CheckedAt: uc.now(),
		}, systemUpdateCacheTTL)
	}

	log.Info("system binary updated on disk", "previous", cur, "installed", rel.TagName)
	return &SystemUpdateResult{
		PreviousVersion:  cur,
		InstalledVersion: rel.TagName,
		RestartRequired:  true,
		Message:          fmt.Sprintf("Updated binary to %s. Trigger a graceful restart to activate it.", rel.TagName),
	}, nil
}

// Restart schedules a graceful SIGTERM shutdown so systemd (or another process
// supervisor) starts the updated binary after Kratos drains in-flight HTTP
// requests and Asynq tasks.
func (uc *SystemUpdateUsecase) Restart(ctx context.Context) error {
	if _, err := Require(ctx, PermSystemUpdate); err != nil {
		return err
	}
	if !uc.canSelfUpdate() {
		return ErrSelfUpdateDisabled
	}
	log.Info("system graceful restart requested", "current_version", uc.currentVersion())
	if err := uc.updater.ScheduleGracefulRestart(250 * time.Millisecond); err != nil {
		log.Error("system restart signal failed", "err", err)
		return ErrUpdateFailed
	}
	return nil
}

func releaseArchiveName(tag, goos, goarch string) string {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("suno2api_%s_%s_%s.%s", tag, goos, goarch, ext)
}

func findAsset(assets []ReleaseAsset, name string) (ReleaseAsset, bool) {
	for _, a := range assets {
		if a.Name == name && strings.TrimSpace(a.DownloadURL) != "" {
			return a, true
		}
	}
	return ReleaseAsset{}, false
}

// ParseSHA256Sums extracts the 64-char hex SHA256 digest for filename from a
// GNU sha256sum output file (SHA256SUMS.txt).
func ParseSHA256Sums(content, filename string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		if name != filename {
			continue
		}
		if len(hash) != 64 {
			return "", false
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return "", false
		}
		return strings.ToLower(hash), true
	}
	return "", false
}

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   []string
}

func parseSemver(raw string) (parsedSemver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return parsedSemver{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre []string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		preStr := s[i+1:]
		s = s[:i]
		if preStr != "" {
			pre = strings.Split(preStr, ".")
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return parsedSemver{}, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return parsedSemver{}, false
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return parsedSemver{}, false
	}
	pat := 0
	if len(parts) == 3 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil || pat < 0 {
			return parsedSemver{}, false
		}
	}
	return parsedSemver{major: maj, minor: min, patch: pat, pre: pre}, true
}

// IsNewerRelease reports whether candidate is strictly newer than current
// according to SemVer 2.0 (including prerelease identifiers such as rc.19 vs
// rc.20 and final release > rc). Non-semver current builds (such as "dev" or a
// dirty commit hash) return false.
func IsNewerRelease(candidate, current string) bool {
	c, ok := parseSemver(candidate)
	if !ok {
		return false
	}
	cur, ok := parseSemver(current)
	if !ok {
		return false
	}
	return compareSemver(c, cur) > 0
}

func compareSemver(a, b parsedSemver) int {
	if a.major != b.major {
		return cmpInt(a.major, b.major)
	}
	if a.minor != b.minor {
		return cmpInt(a.minor, b.minor)
	}
	if a.patch != b.patch {
		return cmpInt(a.patch, b.patch)
	}
	// A version without prerelease has higher precedence than one with prerelease.
	if len(a.pre) == 0 && len(b.pre) == 0 {
		return 0
	}
	if len(a.pre) == 0 {
		return 1
	}
	if len(b.pre) == 0 {
		return -1
	}
	n := min(len(a.pre), len(b.pre))
	for i := 0; i < n; i++ {
		if a.pre[i] == b.pre[i] {
			continue
		}
		ai, aErr := strconv.Atoi(a.pre[i])
		bi, bErr := strconv.Atoi(b.pre[i])
		switch {
		case aErr == nil && bErr == nil:
			return cmpInt(ai, bi)
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			if a.pre[i] < b.pre[i] {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(a.pre), len(b.pre))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func detectRuntimeChannel() string {
	if strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST")) != "" {
		return BuildChannelKubernetes
	}
	if _, err := os.Stat("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil {
		return BuildChannelKubernetes
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return BuildChannelContainer
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return BuildChannelContainer
	}
	return ""
}
