package biz

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingObjectStorage = "object_storage"

	// ObjectStorageProviderFilesystem stores objects directly on the local
	// filesystem under data.storage.local_dir with 1:1 S3-compatible key layout.
	ObjectStorageProviderFilesystem = "filesystem"
	// ObjectStorageProviderS3 is the default generic S3-compatible provider
	// (AWS S3, MinIO, RustFS, Backblaze B2, etc.).
	ObjectStorageProviderS3 = "s3"
	// ObjectStorageProviderCloudflareR2 uses Cloudflare R2's S3-compatible API
	// (region=auto, path-style lookup, create_bucket=false) while keeping
	// private presigned URLs on the S3 API endpoint and public URLs on the
	// configured r2.dev or custom domain.
	ObjectStorageProviderCloudflareR2 = "cloudflare_r2"
	// ObjectStorageProviderUCloudUS3 uses UCloud US3's native UFile REST
	// protocol and native private URL signing (supporting custom CDN domains).
	ObjectStorageProviderUCloudUS3 = "ucloud_us3"
	// ObjectStorageProviderQiniuKodo uses Qiniu Kodo's native upload/management
	// REST APIs and native private download URL signing (supporting bound CDN domains).
	ObjectStorageProviderQiniuKodo = "qiniu_kodo"

	// LocalStorageTempDir is the transient staging directory inside local_dir
	// used for atomic writes and read/write probes; rejected as a key segment.
	LocalStorageTempDir = ".suno2api-tmp"
)

// ErrObjectNotFound is returned by ObjectStore when a key does not exist.
// It is internal: usecases map it to their own API error.
var ErrObjectNotFound = errors.New("object not found")

// Local media serving errors returned by LocalMediaReader.
var (
	ErrMediaForbidden   = errors.New("media access forbidden")
	ErrMediaUnavailable = errors.New("local media serving is not active")
)

// Categorized connectivity errors returned by ObjectStorageTester so the admin
// UI receives actionable categories without leaking raw storage driver details.
var (
	ErrObjectStorageInvalidConfig = errors.New("invalid object storage configuration")
	ErrObjectStorageAuthFailed    = errors.New("authentication failed; check access key and secret key")
	ErrObjectStorageAccessDenied  = errors.New("access denied; check bucket permissions")
	ErrObjectStorageUnreachable   = errors.New("could not connect to object storage endpoint")
	ErrObjectStorageTimeout       = errors.New("object storage request timed out")
)

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	LastModified time.Time
}

// ObjectStore is S3-compatible object storage. Keys are relative to the
// configured prefix; the implementation in data adds it.
type ObjectStore interface {
	// Put uploads r. Pass size -1 when unknown (the upload is then buffered
	// in parts).
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*ObjectInfo, error)
	// Open streams an object; the caller closes it.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Stat(ctx context.Context, key string) (*ObjectInfo, error)
	// Delete removes an object; a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// PresignGet returns a URL browsers can download from until ttl passes.
	// A non-empty filename makes the browser save it under that name.
	// Uploads never go straight to storage: they come through the gateway.
	PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error)
}

// ObjectDownloadURL holds a browser-downloadable URL and its expiration time.
// ExpiresAt is nil when the active bucket serves permanent public_read URLs.
type ObjectDownloadURL struct {
	URL       string
	ExpiresAt *time.Time
}

// DownloadURLSigner is implemented by ObjectStore implementations that report
// whether a generated download URL expires or is permanent (public_read).
type DownloadURLSigner interface {
	DownloadURL(ctx context.Context, key string, ttl time.Duration, filename string) (ObjectDownloadURL, error)
}

// ResolveDownloadURL returns the download URL and optional expiration time for
// key, omitting ExpiresAt when the store serves permanent public_read URLs.
func ResolveDownloadURL(ctx context.Context, store ObjectStore, now time.Time, key string, ttl time.Duration, filename string) (ObjectDownloadURL, error) {
	if signer, ok := store.(DownloadURLSigner); ok {
		return signer.DownloadURL(ctx, key, ttl, filename)
	}
	u, err := store.PresignGet(ctx, key, ttl, filename)
	if err != nil {
		return ObjectDownloadURL{}, err
	}
	exp := now.Add(ttl).UTC()
	return ObjectDownloadURL{URL: u, ExpiresAt: &exp}, nil
}

// LocalMediaRequest carries parsed parameters from a /media/* HTTP request to
// LocalMediaReader for signature verification and safe file opening.
type LocalMediaRequest struct {
	Key      string
	Exp      string
	Sig      string
	Filename string
	HasExp   bool
	HasSig   bool
	HasName  bool
}

// LocalMediaFile is an authorized, open local filesystem media object.
type LocalMediaFile struct {
	Content   io.ReadSeekCloser
	Info      *ObjectInfo
	Filename  string
	Public    bool
	ExpiresAt time.Time
}

// LocalMediaReader authorizes and opens files for the /media/* HTTP handler
// using the currently active storage backend snapshot.
type LocalMediaReader interface {
	OpenLocalMedia(ctx context.Context, req LocalMediaRequest) (*LocalMediaFile, error)
}

// ObjectStoreTempCleaner is optionally implemented by local ObjectStore
// implementations to remove orphaned staging files left behind by crashes.
type ObjectStoreTempCleaner interface {
	CleanupStaleTempFiles(ctx context.Context, maxAge time.Duration) (int, error)
}

// ResolveLocalMediaReader returns store as a LocalMediaReader when supported.
func ResolveLocalMediaReader(store ObjectStore) LocalMediaReader {
	r, _ := store.(LocalMediaReader)
	return r
}

type requestOriginKey struct{}

// WithRequestOrigin attaches a verified HTTP origin ("http(s)://host[:port]")
// to ctx for synchronous local media URL generation without mutating settings.
func WithRequestOrigin(ctx context.Context, origin string) context.Context {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" {
		return ctx
	}
	return context.WithValue(ctx, requestOriginKey{}, origin)
}

// RequestOrigin returns the verified HTTP origin attached to ctx, or "".
func RequestOrigin(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(requestOriginKey{}).(string)
	return v
}

// SanitizeMediaFilename strips CR/LF, NUL, ASCII control characters and path
// separators so download filenames are safe for HMAC signing and
// Content-Disposition headers.
func SanitizeMediaFilename(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	runes := 0
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			continue
		}
		if runes >= 200 {
			break
		}
		b.WriteRune(r)
		runes++
	}
	out := strings.TrimSpace(b.String())
	if out == "." || out == ".." {
		return ""
	}
	return out
}

// ObjectStorageConfig is the decrypted runtime object storage configuration.
type ObjectStorageConfig struct {
	Provider       string
	Endpoint       string
	PublicEndpoint string
	Region         string
	Bucket         string
	AccessKey      string
	SecretKey      string
	BucketLookup   string
	KeyPrefix      string
	CreateBucket   bool
	PublicRead     bool
}

// ObjectStorageSettings is the non-secret view returned to the admin console.
type ObjectStorageSettings struct {
	Provider            string
	CloudProvider       string
	Endpoint            string
	PublicEndpoint      string
	Region              string
	Bucket              string
	AccessKey           string
	SecretKeySet        bool
	BucketLookup        string
	KeyPrefix           string
	CreateBucket        bool
	PublicRead          bool
	LocalDir            string
	LocalPublicEndpoint string
	LocalPublicRead     bool
	CloudPublicEndpoint string
	CloudPublicRead     bool
}

// ObjectStorageSettingsInput is the operator update/test payload.
type ObjectStorageSettingsInput struct {
	Provider       string
	Endpoint       string
	PublicEndpoint string
	Region         string
	Bucket         string
	AccessKey      string
	SecretKey      string
	BucketLookup   string
	KeyPrefix      string
	CreateBucket   bool
	PublicRead     bool
}

// ObjectStorageTestResult reports the outcome of a storage connectivity check.
type ObjectStorageTestResult struct {
	OK           bool
	BucketExists bool
	LatencyMs    int64
	Error        string
}

// ObjectStorageTester tests an object storage configuration for reachability.
type ObjectStorageTester interface {
	Test(ctx context.Context, cfg ObjectStorageConfig) (bucketExists bool, err error)
}

type storedObjectStorageSettings struct {
	// LegacyEnabled is read only for pre-refactor DB records where enabled=false
	// represented implicit local filesystem fallback; new saves omit it.
	LegacyEnabled *bool `json:"enabled,omitempty"`

	Provider string `json:"provider,omitempty"`

	// Local filesystem settings (used when Provider == "filesystem").
	LocalPublicEndpoint string `json:"local_public_endpoint,omitempty"`
	LocalPublicRead     bool   `json:"local_public_read,omitempty"`

	// Cloud storage settings (preserved when switching to "filesystem").
	CloudProvider  string `json:"cloud_provider,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	PublicEndpoint string `json:"public_endpoint,omitempty"`
	Region         string `json:"region,omitempty"`
	Bucket         string `json:"bucket,omitempty"`
	AccessKey      string `json:"access_key,omitempty"`
	SecretKeyBox   string `json:"secret_key_box,omitempty"`
	BucketLookup   string `json:"bucket_lookup,omitempty"`
	KeyPrefix      string `json:"key_prefix,omitempty"`
	CreateBucket   bool   `json:"create_bucket,omitempty"`
	PublicRead     bool   `json:"public_read,omitempty"`
}

func normalizeObjectStorageProvider(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isCloudStorageProvider(p string) bool {
	switch p {
	case ObjectStorageProviderS3, ObjectStorageProviderCloudflareR2, ObjectStorageProviderUCloudUS3, ObjectStorageProviderQiniuKodo:
		return true
	default:
		return false
	}
}

func (s storedObjectStorageSettings) cloudProvider() string {
	if p := normalizeObjectStorageProvider(s.CloudProvider); isCloudStorageProvider(p) {
		return p
	}
	if p := normalizeObjectStorageProvider(s.Provider); isCloudStorageProvider(p) {
		return p
	}
	return ""
}

func loadStoredObjectStorage(ctx context.Context, repo SettingRepo, localDir string) (storedObjectStorageSettings, error) {
	hasLocal := strings.TrimSpace(localDir) != ""
	defaultCloud := storedObjectStorageSettings{
		Region:       "us-east-1",
		BucketLookup: "auto",
		CreateBucket: true,
	}
	if hasLocal {
		defaultCloud.Provider = ObjectStorageProviderFilesystem
	}
	if repo == nil {
		return defaultCloud, nil
	}
	var s storedObjectStorageSettings
	ok, err := repo.Load(ctx, settingObjectStorage, &s)
	if err != nil {
		return storedObjectStorageSettings{}, err
	}
	if !ok {
		return defaultCloud, nil
	}
	rawProvider := normalizeObjectStorageProvider(s.Provider)
	s.CloudProvider = normalizeObjectStorageProvider(s.CloudProvider)

	// Migrate pre-refactor records where enabled=false meant implicit local fallback.
	if s.LegacyEnabled != nil && !*s.LegacyEnabled {
		if s.CloudProvider == "" {
			if isCloudStorageProvider(rawProvider) {
				s.CloudProvider = rawProvider
			} else if rawProvider == "" && (s.Endpoint != "" || s.Bucket != "" || s.AccessKey != "" || s.SecretKeyBox != "") {
				s.CloudProvider = ObjectStorageProviderS3
			}
		}
		if hasLocal {
			s.Provider = ObjectStorageProviderFilesystem
		} else {
			s.Provider = ""
		}
		s.LegacyEnabled = nil
	} else {
		if rawProvider == "" {
			if s.LegacyEnabled != nil && *s.LegacyEnabled {
				rawProvider = ObjectStorageProviderS3
			} else if hasLocal {
				rawProvider = ObjectStorageProviderFilesystem
			}
		}
		s.Provider = rawProvider
		// Migrate pre-refactor or flat filesystem JSON where public_endpoint /
		// public_read were stored in top-level fields instead of local_*.
		if s.Provider == ObjectStorageProviderFilesystem && s.CloudProvider == "" && s.LocalPublicEndpoint == "" && !s.LocalPublicRead {
			if s.PublicEndpoint != "" {
				s.LocalPublicEndpoint = s.PublicEndpoint
				s.PublicEndpoint = ""
			}
			if s.PublicRead {
				s.LocalPublicRead = true
				s.PublicRead = false
			}
			if s.Endpoint == "" && s.Bucket == "" && s.AccessKey == "" && s.SecretKeyBox == "" {
				s.KeyPrefix = ""
			}
		}
		if isCloudStorageProvider(s.Provider) && s.CloudProvider == "" {
			s.CloudProvider = s.Provider
		}
		s.LegacyEnabled = nil
	}

	if s.CloudProvider == ObjectStorageProviderS3 || s.CloudProvider == "" {
		if s.Region == "" {
			s.Region = "us-east-1"
		}
		if s.BucketLookup == "" {
			s.BucketLookup = "auto"
		}
	}
	if s.CloudProvider == ObjectStorageProviderCloudflareR2 {
		s.Region = "auto"
		s.BucketLookup = "path"
		s.CreateBucket = false
	}
	return s, nil
}

// LoadObjectStorageConfig returns the effective ObjectStorageConfig for the
// active storage provider, or (nil, nil) when storage is unconfigured (no cloud
// provider saved and localDir is empty).
func LoadObjectStorageConfig(ctx context.Context, repo SettingRepo, box *secure.Box, localDir string) (*ObjectStorageConfig, error) {
	s, err := loadStoredObjectStorage(ctx, repo, localDir)
	if err != nil {
		return nil, err
	}
	if s.Provider == "" {
		return nil, nil
	}
	if s.Provider == ObjectStorageProviderFilesystem {
		return &ObjectStorageConfig{
			Provider:       ObjectStorageProviderFilesystem,
			PublicEndpoint: s.LocalPublicEndpoint,
			PublicRead:     s.LocalPublicRead,
		}, nil
	}
	if box == nil {
		return nil, ErrObjectStorageInvalidConfig
	}
	var secret string
	if s.SecretKeyBox != "" {
		secret, err = box.Open(s.SecretKeyBox)
		if err != nil {
			return nil, err
		}
	}
	return &ObjectStorageConfig{
		Provider:       s.Provider,
		Endpoint:       s.Endpoint,
		PublicEndpoint: s.PublicEndpoint,
		Region:         s.Region,
		Bucket:         s.Bucket,
		AccessKey:      s.AccessKey,
		SecretKey:      secret,
		BucketLookup:   s.BucketLookup,
		KeyPrefix:      s.KeyPrefix,
		CreateBucket:   s.CreateBucket,
		PublicRead:     s.PublicRead,
	}, nil
}

// LoadLocalObjectStorageConfig inspects the stored object storage settings
// without decrypting cloud secrets or building cloud SDK clients. It returns
// the active provider name and a non-nil config only when the active provider
// is "filesystem" with a non-empty localDir.
func LoadLocalObjectStorageConfig(ctx context.Context, repo SettingRepo, localDir string) (provider string, cfg *ObjectStorageConfig, err error) {
	s, err := loadStoredObjectStorage(ctx, repo, localDir)
	if err != nil {
		return "", nil, err
	}
	if s.Provider != ObjectStorageProviderFilesystem || strings.TrimSpace(localDir) == "" {
		return s.Provider, nil, nil
	}
	return ObjectStorageProviderFilesystem, &ObjectStorageConfig{
		Provider:       ObjectStorageProviderFilesystem,
		PublicEndpoint: s.LocalPublicEndpoint,
		PublicRead:     s.LocalPublicRead,
	}, nil
}

// ValidateLocalPathSegments validates a relative slash-separated path for the
// local filesystem backend, rejecting empty segments, ".", "..", backslashes,
// NUL/control bytes, ':', and the reserved transient directory (.suno2api-tmp).
func ValidateLocalPathSegments(raw string, allowTrailingSlash bool) ([]string, error) {
	if raw == "" {
		return nil, Invalid("path must not be empty")
	}
	if strings.HasPrefix(raw, "/") {
		return nil, Invalid("path must be relative and must not start with '/'")
	}
	if strings.ContainsAny(raw, "\\\x00") {
		return nil, Invalid("path must not contain backslashes or NUL bytes")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return nil, Invalid("path must not contain control characters")
		}
	}
	trimmed := raw
	if allowTrailingSlash && strings.HasSuffix(trimmed, "/") {
		trimmed = strings.TrimSuffix(trimmed, "/")
		if trimmed == "" {
			return nil, Invalid("path must not be empty")
		}
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return nil, Invalid("path must not contain empty, '.' or '..' segments")
		}
		if strings.EqualFold(seg, LocalStorageTempDir) {
			return nil, Invalid("path must not reference reserved directory " + LocalStorageTempDir)
		}
		if strings.ContainsRune(seg, ':') {
			return nil, Invalid("path must not contain ':' or Windows drive letters")
		}
	}
	return segs, nil
}

func validateObjectStorageInput(in ObjectStorageSettingsInput, hasStoredSecret bool) (ObjectStorageSettingsInput, error) {
	out := ObjectStorageSettingsInput{
		Provider:       normalizeObjectStorageProvider(in.Provider),
		Endpoint:       strings.TrimRight(strings.TrimSpace(in.Endpoint), "/"),
		PublicEndpoint: strings.TrimRight(strings.TrimSpace(in.PublicEndpoint), "/"),
		Region:         strings.TrimSpace(in.Region),
		Bucket:         strings.TrimSpace(in.Bucket),
		AccessKey:      strings.TrimSpace(in.AccessKey),
		SecretKey:      strings.TrimSpace(in.SecretKey),
		BucketLookup:   strings.ToLower(strings.TrimSpace(in.BucketLookup)),
		KeyPrefix:      strings.TrimSpace(in.KeyPrefix),
		CreateBucket:   in.CreateBucket,
		PublicRead:     in.PublicRead,
	}
	switch out.Provider {
	case ObjectStorageProviderFilesystem:
		if out.KeyPrefix != "" {
			return ObjectStorageSettingsInput{}, Invalid("keyPrefix is not supported for filesystem storage")
		}
		out.Endpoint = ""
		out.Region = ""
		out.Bucket = ""
		out.AccessKey = ""
		out.SecretKey = ""
		out.BucketLookup = ""
		out.CreateBucket = false
	case ObjectStorageProviderS3:
		if out.Region == "" {
			out.Region = "us-east-1"
		}
		if out.BucketLookup == "" {
			out.BucketLookup = "auto"
		}
		switch out.BucketLookup {
		case "auto", "path", "dns":
		default:
			return ObjectStorageSettingsInput{}, Invalid("bucketLookup must be auto, path or dns")
		}
	case ObjectStorageProviderCloudflareR2:
		ep, err := NormalizeCloudflareR2Endpoint(out.Endpoint)
		if err != nil {
			return ObjectStorageSettingsInput{}, err
		}
		out.Endpoint = ep
		out.Region = "auto"
		out.BucketLookup = "path"
		out.CreateBucket = false
	case ObjectStorageProviderUCloudUS3:
		// UCloud US3 uses native bucket/CDN origins; S3-only bucket lookup and
		// auto-creation options do not apply.
		out.BucketLookup = "dns"
		out.CreateBucket = false
	case ObjectStorageProviderQiniuKodo:
		// Qiniu Kodo uses native upload/management hosts and bound CDN domains;
		// S3-only bucket lookup and auto-creation options do not apply.
		out.BucketLookup = "dns"
		out.CreateBucket = false
	default:
		return ObjectStorageSettingsInput{}, Invalid("provider must be filesystem, s3, cloudflare_r2, ucloud_us3 or qiniu_kodo")
	}
	checkURL := func(field, raw string) error {
		if raw == "" {
			return nil
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return Invalid(field + " must be a valid http(s) URL")
		}
		if u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return Invalid(field + " must not contain path, credentials, query or fragment")
		}
		return nil
	}
	if err := checkURL("endpoint", out.Endpoint); err != nil {
		return ObjectStorageSettingsInput{}, err
	}
	if err := checkURL("publicEndpoint", out.PublicEndpoint); err != nil {
		return ObjectStorageSettingsInput{}, err
	}
	if out.Provider == ObjectStorageProviderFilesystem {
		return out, nil
	}
	if out.Provider == ObjectStorageProviderCloudflareR2 {
		if out.PublicRead {
			if out.PublicEndpoint == "" {
				return ObjectStorageSettingsInput{}, Invalid("publicEndpoint is required when publicRead is enabled for Cloudflare R2")
			}
			if pu, err := url.Parse(out.PublicEndpoint); err != nil || pu.Scheme != "https" {
				return ObjectStorageSettingsInput{}, Invalid("publicEndpoint must use https:// for Cloudflare R2")
			}
		}
		if out.PublicEndpoint != "" {
			if pu, err := url.Parse(out.PublicEndpoint); err == nil && isCloudflareR2EndpointHost(pu.Hostname()) {
				return ObjectStorageSettingsInput{}, Invalid("publicEndpoint must be a public r2.dev or custom domain, not an r2.cloudflarestorage.com S3 API endpoint")
			}
		}
	}
	if out.Provider == ObjectStorageProviderQiniuKodo && isQiniuUploadOnlyHost(out.PublicEndpoint) {
		return ObjectStorageSettingsInput{}, Invalid("publicEndpoint must be a bound download/CDN domain, not a Qiniu upload endpoint")
	}
	if out.Bucket != "" && !validS3BucketName(out.Bucket) {
		return ObjectStorageSettingsInput{}, Invalid("bucket must be a valid bucket name (3-63 lowercase letters, digits, dots or hyphens)")
	}
	if out.KeyPrefix != "" && (strings.ContainsAny(out.KeyPrefix, "\\\x00") || hasDotDotSegment(out.KeyPrefix)) {
		return ObjectStorageSettingsInput{}, Invalid("keyPrefix must not contain '..', backslashes or NUL bytes")
	}
	if out.Provider == ObjectStorageProviderQiniuKodo {
		if out.PublicEndpoint == "" {
			return ObjectStorageSettingsInput{}, Invalid("publicEndpoint is required for Qiniu Kodo")
		}
	} else if out.Endpoint == "" {
		return ObjectStorageSettingsInput{}, Invalid("endpoint is required for cloud object storage")
	}
	if out.Bucket == "" {
		return ObjectStorageSettingsInput{}, Invalid("bucket is required for cloud object storage")
	}
	if out.AccessKey == "" {
		return ObjectStorageSettingsInput{}, Invalid("accessKey is required for cloud object storage")
	}
	if out.SecretKey == "" && !hasStoredSecret {
		return ObjectStorageSettingsInput{}, Invalid("secretKey is required for cloud object storage")
	}
	return out, nil
}

// validS3BucketName validates standard S3 bucket naming rules: 3-63 chars of
// [a-z0-9.-], starting and ending with [a-z0-9], no adjacent dots, and not an
// IP address.
func validS3BucketName(name string) bool {
	if len(name) < 3 || len(name) > 63 {
		return false
	}
	if net.ParseIP(name) != nil {
		return false
	}
	isAlnum := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	if !isAlnum(name[0]) || !isAlnum(name[len(name)-1]) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !isAlnum(c) && c != '-' && c != '.' {
			return false
		}
		if c == '.' && i > 0 && name[i-1] == '.' {
			return false
		}
	}
	return true
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func normalizeObjectStorageEndpoint(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func isValidDNSLabel(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	isAlnum := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	if !isAlnum(s[0]) || !isAlnum(s[len(s)-1]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlnum(c) && c != '-' {
			return false
		}
	}
	return true
}

func isCloudflareR2EndpointHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if !strings.HasSuffix(host, ".r2.cloudflarestorage.com") {
		return false
	}
	prefix := strings.TrimSuffix(host, ".r2.cloudflarestorage.com")
	if prefix == "" {
		return false
	}
	labels := strings.Split(prefix, ".")
	if len(labels) < 1 || len(labels) > 2 {
		return false
	}
	for _, lbl := range labels {
		if !isValidDNSLabel(lbl) {
			return false
		}
	}
	return true
}

// NormalizeCloudflareR2Endpoint accepts either a bare Cloudflare Account ID
// (auto-expanded to https://<account_id>.r2.cloudflarestorage.com) or a direct
// Cloudflare R2 S3 API endpoint (including jurisdictional endpoints such as
// https://<account_id>.eu.r2.cloudflarestorage.com).
func NormalizeCloudflareR2Endpoint(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "://") {
		lower := strings.ToLower(trimmed)
		if isValidDNSLabel(lower) {
			return "https://" + lower + ".r2.cloudflarestorage.com", nil
		}
		if isCloudflareR2EndpointHost(lower) {
			return "https://" + lower, nil
		}
		return "", Invalid("endpoint must be a Cloudflare Account ID or https://<account_id>[.<jurisdiction>].r2.cloudflarestorage.com")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Scheme != "https" {
		return "", Invalid("endpoint must be a valid https:// Cloudflare R2 S3 API URL")
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", Invalid("endpoint must not contain path, credentials, query or fragment")
	}
	if u.Port() != "" || !isCloudflareR2EndpointHost(u.Hostname()) {
		return "", Invalid("endpoint must be a Cloudflare R2 S3 API endpoint (https://<account_id>[.<jurisdiction>].r2.cloudflarestorage.com)")
	}
	return "https://" + strings.ToLower(u.Hostname()), nil
}

func normalizeObjectStorageEndpointForProvider(provider, raw string) string {
	if normalizeObjectStorageProvider(provider) == ObjectStorageProviderCloudflareR2 {
		if norm, err := NormalizeCloudflareR2Endpoint(raw); err == nil {
			return norm
		}
	}
	return normalizeObjectStorageEndpoint(raw)
}

// isQiniuUploadOnlyHost reports whether raw points at a known Qiniu upload-only
// host (which rejects GET object downloads and must never be configured as
// publicEndpoint).
func isQiniuUploadOnlyHost(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if host == "qiniup.com" || strings.HasSuffix(host, ".qiniup.com") {
		return true
	}
	if strings.HasSuffix(host, ".qbox.me") {
		label := strings.TrimSuffix(host, ".qbox.me")
		if label == "up" || strings.HasPrefix(label, "up-") || label == "upload" || strings.HasPrefix(label, "upload-") {
			return true
		}
	}
	return false
}

func classifyObjectStorageTestError(err error) string {
	switch {
	case errors.Is(err, ErrObjectStorageInvalidConfig):
		return ErrObjectStorageInvalidConfig.Error()
	case errors.Is(err, ErrObjectStorageAuthFailed):
		return ErrObjectStorageAuthFailed.Error()
	case errors.Is(err, ErrObjectStorageAccessDenied):
		return ErrObjectStorageAccessDenied.Error()
	case errors.Is(err, ErrObjectStorageTimeout), errors.Is(err, context.DeadlineExceeded):
		return ErrObjectStorageTimeout.Error()
	case errors.Is(err, ErrObjectStorageUnreachable):
		return ErrObjectStorageUnreachable.Error()
	default:
		return "object storage connectivity check failed"
	}
}

func (uc *SettingUsecase) objectStorageView(s storedObjectStorageSettings) ObjectStorageSettings {
	pubEndpoint := s.PublicEndpoint
	pubRead := s.PublicRead
	if s.Provider == ObjectStorageProviderFilesystem {
		pubEndpoint = s.LocalPublicEndpoint
		pubRead = s.LocalPublicRead
	}
	return ObjectStorageSettings{
		Provider:            s.Provider,
		CloudProvider:       s.cloudProvider(),
		Endpoint:            s.Endpoint,
		PublicEndpoint:      pubEndpoint,
		Region:              s.Region,
		Bucket:              s.Bucket,
		AccessKey:           s.AccessKey,
		SecretKeySet:        s.SecretKeyBox != "",
		BucketLookup:        s.BucketLookup,
		KeyPrefix:           s.KeyPrefix,
		CreateBucket:        s.CreateBucket,
		PublicRead:          pubRead,
		LocalDir:            strings.TrimSpace(uc.localStorageDir),
		LocalPublicEndpoint: s.LocalPublicEndpoint,
		LocalPublicRead:     s.LocalPublicRead,
		CloudPublicEndpoint: s.PublicEndpoint,
		CloudPublicRead:     s.PublicRead,
	}
}

// ObjectStorage returns the non-secret object storage settings.
func (uc *SettingUsecase) ObjectStorage(ctx context.Context) (ObjectStorageSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return ObjectStorageSettings{}, err
	}
	s, err := loadStoredObjectStorage(ctx, uc.settings, uc.localStorageDir)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	return uc.objectStorageView(s), nil
}

func objectStorageRouteChanged(cur storedObjectStorageSettings, next ObjectStorageSettingsInput) bool {
	nextProvider := normalizeObjectStorageProvider(next.Provider)
	if nextProvider != normalizeObjectStorageProvider(cur.Provider) {
		return true
	}
	if nextProvider == ObjectStorageProviderFilesystem {
		return !sameHTTPURL(normalizeObjectStorageEndpoint(next.PublicEndpoint), normalizeObjectStorageEndpoint(cur.LocalPublicEndpoint)) ||
			next.PublicRead != cur.LocalPublicRead
	}
	return !sameHTTPURL(normalizeObjectStorageEndpoint(next.Endpoint), normalizeObjectStorageEndpoint(cur.Endpoint)) ||
		!sameHTTPURL(normalizeObjectStorageEndpoint(next.PublicEndpoint), normalizeObjectStorageEndpoint(cur.PublicEndpoint)) ||
		strings.TrimSpace(next.Bucket) != strings.TrimSpace(cur.Bucket) ||
		strings.Trim(strings.TrimSpace(next.KeyPrefix), "/") != strings.Trim(strings.TrimSpace(cur.KeyPrefix), "/") ||
		next.PublicRead != cur.PublicRead
}

func objectStorageTargetChanged(cur storedObjectStorageSettings, in ObjectStorageSettingsInput) bool {
	if cur.SecretKeyBox == "" {
		return false
	}
	nextProvider := normalizeObjectStorageProvider(in.Provider)
	if nextProvider == ObjectStorageProviderFilesystem {
		return false
	}
	if nextProvider != cur.cloudProvider() ||
		!strings.EqualFold(normalizeObjectStorageEndpointForProvider(nextProvider, in.Endpoint), normalizeObjectStorageEndpointForProvider(cur.cloudProvider(), cur.Endpoint)) ||
		strings.TrimSpace(in.AccessKey) != cur.AccessKey {
		return true
	}
	// Qiniu Kodo sends signed download requests to PublicEndpoint during Open(),
	// so changing PublicEndpoint must also require re-entering the secret key.
	if nextProvider == ObjectStorageProviderQiniuKodo &&
		!strings.EqualFold(normalizeObjectStorageEndpoint(in.PublicEndpoint), normalizeObjectStorageEndpoint(cur.PublicEndpoint)) {
		return true
	}
	return false
}

// SaveObjectStorage validates and stores the object storage settings. Switching
// to "filesystem" preserves previously saved cloud connection settings and
// encrypted credentials so operators can switch back without re-entering them
// (changing the cloud provider/endpoint/access key still requires re-entering
// secretKey).
func (uc *SettingUsecase) SaveObjectStorage(ctx context.Context, in ObjectStorageSettingsInput) (ObjectStorageSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	existing, err := loadStoredObjectStorage(ctx, uc.settings, uc.localStorageDir)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	targetChanged := objectStorageTargetChanged(existing, in)
	clean, err := validateObjectStorageInput(in, existing.SecretKeyBox != "" && !targetChanged)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	if objectStorageRouteChanged(existing, clean) && !p.Access.IsSuper {
		return ObjectStorageSettings{}, ErrForbidden
	}
	if clean.Provider == ObjectStorageProviderFilesystem && strings.TrimSpace(uc.localStorageDir) == "" {
		return ObjectStorageSettings{}, Invalid("local filesystem storage requires data.storage.local_dir to be configured on the server")
	}

	next := existing
	next.LegacyEnabled = nil
	next.Provider = clean.Provider
	if clean.Provider == ObjectStorageProviderFilesystem {
		next.LocalPublicEndpoint = clean.PublicEndpoint
		next.LocalPublicRead = clean.PublicRead
	} else {
		secretBox := existing.SecretKeyBox
		if targetChanged {
			secretBox = ""
		}
		if clean.SecretKey != "" {
			secretBox = uc.box.Seal(clean.SecretKey)
		}
		next.CloudProvider = clean.Provider
		next.Endpoint = clean.Endpoint
		next.PublicEndpoint = clean.PublicEndpoint
		next.Region = clean.Region
		next.Bucket = clean.Bucket
		next.AccessKey = clean.AccessKey
		next.SecretKeyBox = secretBox
		next.BucketLookup = clean.BucketLookup
		next.KeyPrefix = clean.KeyPrefix
		next.CreateBucket = clean.CreateBucket
		next.PublicRead = clean.PublicRead
	}
	if err := uc.settings.Save(ctx, settingObjectStorage, next); err != nil {
		return ObjectStorageSettings{}, err
	}
	if uc.onObjectStorageSaved != nil {
		uc.onObjectStorageSaved()
	}
	return uc.objectStorageView(next), nil
}

// TestObjectStorage verifies connectivity and bucket existence using the
// submitted configuration (or the stored secret key when SecretKey is empty).
func (uc *SettingUsecase) TestObjectStorage(ctx context.Context, in ObjectStorageSettingsInput) (ObjectStorageTestResult, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return ObjectStorageTestResult{}, err
	}
	if !p.Access.IsSuper {
		return ObjectStorageTestResult{}, ErrForbidden
	}
	existing, err := loadStoredObjectStorage(ctx, uc.settings, uc.localStorageDir)
	if err != nil {
		return ObjectStorageTestResult{}, err
	}
	targetChanged := objectStorageTargetChanged(existing, in)
	clean, err := validateObjectStorageInput(in, existing.SecretKeyBox != "" && !targetChanged)
	if err != nil {
		return ObjectStorageTestResult{}, err
	}
	var secret string
	if clean.Provider == ObjectStorageProviderFilesystem {
		if strings.TrimSpace(uc.localStorageDir) == "" {
			return ObjectStorageTestResult{}, Invalid("local filesystem storage requires data.storage.local_dir to be configured on the server")
		}
	} else {
		secret = clean.SecretKey
		if secret == "" {
			if targetChanged {
				return ObjectStorageTestResult{}, Invalid("secretKey: must be re-entered when changing provider, endpoint, public endpoint or access key")
			}
			secret, err = uc.box.Open(existing.SecretKeyBox)
			if err != nil {
				return ObjectStorageTestResult{}, Invalid("stored secretKey could not be decrypted; please re-enter it")
			}
		}
	}
	if uc.storageTester == nil {
		return ObjectStorageTestResult{OK: false, Error: "object storage tester not wired"}, nil
	}
	cfg := ObjectStorageConfig{
		Provider:       clean.Provider,
		Endpoint:       clean.Endpoint,
		PublicEndpoint: clean.PublicEndpoint,
		Region:         clean.Region,
		Bucket:         clean.Bucket,
		AccessKey:      clean.AccessKey,
		SecretKey:      secret,
		BucketLookup:   clean.BucketLookup,
		KeyPrefix:      clean.KeyPrefix,
		CreateBucket:   clean.CreateBucket,
		PublicRead:     clean.PublicRead,
	}
	start := time.Now()
	exists, terr := uc.storageTester.Test(ctx, cfg)
	latency := time.Since(start).Milliseconds()
	if terr != nil {
		log.Warn("object storage connectivity test failed", "provider", cfg.Provider, "endpoint", cfg.Endpoint, "bucket", cfg.Bucket, "err", terr)
		return ObjectStorageTestResult{
			OK:        false,
			LatencyMs: latency,
			Error:     classifyObjectStorageTestError(terr),
		}, nil
	}
	return ObjectStorageTestResult{
		OK:           true,
		BucketExists: exists,
		LatencyMs:    latency,
	}, nil
}
