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

	// ObjectStorageProviderS3 is the default generic S3-compatible provider
	// (AWS S3, Cloudflare R2, MinIO, RustFS, Backblaze B2, etc.).
	ObjectStorageProviderS3 = "s3"
	// ObjectStorageProviderUCloudUS3 uses UCloud US3's native UFile REST
	// protocol and native private URL signing (supporting custom CDN domains).
	ObjectStorageProviderUCloudUS3 = "ucloud_us3"
	// ObjectStorageProviderQiniuKodo uses Qiniu Kodo's native upload/management
	// REST APIs and native private download URL signing (supporting bound CDN domains).
	ObjectStorageProviderQiniuKodo = "qiniu_kodo"
)

// ErrObjectNotFound is returned by ObjectStore when a key does not exist.
// It is internal: usecases map it to their own API error.
var ErrObjectNotFound = errors.New("object not found")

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
	Enabled        bool
	Provider       string
	Endpoint       string
	PublicEndpoint string
	Region         string
	Bucket         string
	AccessKey      string
	SecretKeySet   bool
	BucketLookup   string
	KeyPrefix      string
	CreateBucket   bool
	PublicRead     bool
}

// ObjectStorageSettingsInput is the operator update/test payload.
type ObjectStorageSettingsInput struct {
	Enabled        bool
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
	Enabled        bool   `json:"enabled"`
	Provider       string `json:"provider,omitempty"`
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
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return ObjectStorageProviderS3
	}
	return p
}

func loadStoredObjectStorage(ctx context.Context, repo SettingRepo) (storedObjectStorageSettings, error) {
	var s storedObjectStorageSettings
	ok, err := repo.Load(ctx, settingObjectStorage, &s)
	if err != nil {
		return storedObjectStorageSettings{}, err
	}
	if !ok {
		return storedObjectStorageSettings{
			Provider:     ObjectStorageProviderS3,
			Region:       "us-east-1",
			BucketLookup: "auto",
			CreateBucket: true,
		}, nil
	}
	s.Provider = normalizeObjectStorageProvider(s.Provider)
	if s.Provider == ObjectStorageProviderS3 {
		if s.Region == "" {
			s.Region = "us-east-1"
		}
		if s.BucketLookup == "" {
			s.BucketLookup = "auto"
		}
	}
	return s, nil
}

// LoadObjectStorageConfig returns the active admin-configured ObjectStorageConfig
// when enabled in SettingRepo, or (nil, nil) when callers should fall back to
// configs/config.yaml.
func LoadObjectStorageConfig(ctx context.Context, repo SettingRepo, box *secure.Box) (*ObjectStorageConfig, error) {
	if repo == nil || box == nil {
		return nil, nil
	}
	s, err := loadStoredObjectStorage(ctx, repo)
	if err != nil || !s.Enabled {
		return nil, err
	}
	var secret string
	if s.SecretKeyBox != "" {
		secret, err = box.Open(s.SecretKeyBox)
		if err != nil {
			return nil, err
		}
	}
	return &ObjectStorageConfig{
		Provider:       normalizeObjectStorageProvider(s.Provider),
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

func validateObjectStorageInput(in ObjectStorageSettingsInput, hasStoredSecret bool) (ObjectStorageSettingsInput, error) {
	out := ObjectStorageSettingsInput{
		Enabled:        in.Enabled,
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
		return ObjectStorageSettingsInput{}, Invalid("provider must be s3, ucloud_us3 or qiniu_kodo")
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
	if out.Provider == ObjectStorageProviderQiniuKodo && isQiniuUploadOnlyHost(out.PublicEndpoint) {
		return ObjectStorageSettingsInput{}, Invalid("publicEndpoint must be a bound download/CDN domain, not a Qiniu upload endpoint")
	}
	if out.Bucket != "" && !validS3BucketName(out.Bucket) {
		return ObjectStorageSettingsInput{}, Invalid("bucket must be a valid bucket name (3-63 lowercase letters, digits, dots or hyphens)")
	}
	if out.KeyPrefix != "" && (strings.ContainsAny(out.KeyPrefix, "\\\x00") || hasDotDotSegment(out.KeyPrefix)) {
		return ObjectStorageSettingsInput{}, Invalid("keyPrefix must not contain '..', backslashes or NUL bytes")
	}
	if out.Enabled {
		if out.Provider == ObjectStorageProviderQiniuKodo {
			if out.PublicEndpoint == "" {
				return ObjectStorageSettingsInput{}, Invalid("publicEndpoint is required for Qiniu Kodo when object storage is enabled")
			}
		} else if out.Endpoint == "" {
			return ObjectStorageSettingsInput{}, Invalid("endpoint is required when object storage is enabled")
		}
		if out.Bucket == "" {
			return ObjectStorageSettingsInput{}, Invalid("bucket is required when object storage is enabled")
		}
		if out.AccessKey == "" {
			return ObjectStorageSettingsInput{}, Invalid("accessKey is required when object storage is enabled")
		}
		if out.SecretKey == "" && !hasStoredSecret {
			return ObjectStorageSettingsInput{}, Invalid("secretKey is required when object storage is enabled")
		}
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

// ObjectStorage returns the non-secret object storage settings.
func (uc *SettingUsecase) ObjectStorage(ctx context.Context) (ObjectStorageSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return ObjectStorageSettings{}, err
	}
	s, err := loadStoredObjectStorage(ctx, uc.settings)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	return ObjectStorageSettings{
		Enabled:        s.Enabled,
		Provider:       normalizeObjectStorageProvider(s.Provider),
		Endpoint:       s.Endpoint,
		PublicEndpoint: s.PublicEndpoint,
		Region:         s.Region,
		Bucket:         s.Bucket,
		AccessKey:      s.AccessKey,
		SecretKeySet:   s.SecretKeyBox != "",
		BucketLookup:   s.BucketLookup,
		KeyPrefix:      s.KeyPrefix,
		CreateBucket:   s.CreateBucket,
		PublicRead:     s.PublicRead,
	}, nil
}

func objectStorageRouteChanged(cur storedObjectStorageSettings, next ObjectStorageSettingsInput) bool {
	return normalizeObjectStorageProvider(next.Provider) != normalizeObjectStorageProvider(cur.Provider) ||
		!sameHTTPURL(normalizeObjectStorageEndpoint(next.Endpoint), normalizeObjectStorageEndpoint(cur.Endpoint)) ||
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
	if nextProvider != normalizeObjectStorageProvider(cur.Provider) ||
		!strings.EqualFold(normalizeObjectStorageEndpoint(in.Endpoint), normalizeObjectStorageEndpoint(cur.Endpoint)) ||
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

// SaveObjectStorage validates and stores the object storage settings, keeping
// the stored encrypted secret key when SecretKey is empty.
func (uc *SettingUsecase) SaveObjectStorage(ctx context.Context, in ObjectStorageSettingsInput) (ObjectStorageSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	existing, err := loadStoredObjectStorage(ctx, uc.settings)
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
	secretBox := existing.SecretKeyBox
	if targetChanged {
		secretBox = ""
	}
	if clean.SecretKey != "" {
		secretBox = uc.box.Seal(clean.SecretKey)
	}
	next := storedObjectStorageSettings{
		Enabled:        clean.Enabled,
		Provider:       clean.Provider,
		Endpoint:       clean.Endpoint,
		PublicEndpoint: clean.PublicEndpoint,
		Region:         clean.Region,
		Bucket:         clean.Bucket,
		AccessKey:      clean.AccessKey,
		SecretKeyBox:   secretBox,
		BucketLookup:   clean.BucketLookup,
		KeyPrefix:      clean.KeyPrefix,
		CreateBucket:   clean.CreateBucket,
		PublicRead:     clean.PublicRead,
	}
	if err := uc.settings.Save(ctx, settingObjectStorage, next); err != nil {
		return ObjectStorageSettings{}, err
	}
	return ObjectStorageSettings{
		Enabled:        next.Enabled,
		Provider:       next.Provider,
		Endpoint:       next.Endpoint,
		PublicEndpoint: next.PublicEndpoint,
		Region:         next.Region,
		Bucket:         next.Bucket,
		AccessKey:      next.AccessKey,
		SecretKeySet:   next.SecretKeyBox != "",
		BucketLookup:   next.BucketLookup,
		KeyPrefix:      next.KeyPrefix,
		CreateBucket:   next.CreateBucket,
		PublicRead:     next.PublicRead,
	}, nil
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
	existing, err := loadStoredObjectStorage(ctx, uc.settings)
	if err != nil {
		return ObjectStorageTestResult{}, err
	}
	inForCheck := in
	inForCheck.Enabled = true
	targetChanged := objectStorageTargetChanged(existing, in)
	clean, err := validateObjectStorageInput(inForCheck, existing.SecretKeyBox != "" && !targetChanged)
	if err != nil {
		return ObjectStorageTestResult{}, err
	}
	secret := clean.SecretKey
	if secret == "" {
		if targetChanged {
			return ObjectStorageTestResult{}, Invalid("secretKey: must be re-entered when changing provider, endpoint, public endpoint or access key")
		}
		secret, err = uc.box.Open(existing.SecretKeyBox)
		if err != nil {
			return ObjectStorageTestResult{}, Invalid("stored secretKey could not be decrypted; please re-enter it")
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
