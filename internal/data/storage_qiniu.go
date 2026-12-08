package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
	"github.com/qiniu/go-sdk/v7/auth"
	qiniuclient "github.com/qiniu/go-sdk/v7/client"
	"github.com/qiniu/go-sdk/v7/storage"
	"github.com/qiniu/go-sdk/v7/storagev2/credentials"
	"github.com/qiniu/go-sdk/v7/storagev2/downloader"
	httpclient "github.com/qiniu/go-sdk/v7/storagev2/http_client"
	"github.com/qiniu/go-sdk/v7/storagev2/objects"
	"github.com/qiniu/go-sdk/v7/storagev2/region"
	"github.com/qiniu/go-sdk/v7/storagev2/uploader"
	"github.com/qiniu/go-sdk/v7/storagev2/uptoken"
)

const (
	// Uploads up to 4 MiB use Qiniu form upload; larger or streaming uploads
	// automatically use Qiniu Resumable Upload v2 with 4 MiB parts.
	qiniuDefaultPartSize        = 4 << 20
	qiniuDefaultMultiPartThresh = 4 << 20

	qiniuStatusNoSuchFile   = 612
	qiniuStatusNoSuchBucket = 631
)

type qiniuBackendOptions struct {
	httpClient          *http.Client
	ucHosts             region.Endpoints
	useInsecureProtocol bool
	regionCachePath     string
	partSize            uint64
	multiPartsThreshold uint64
	now                 func() time.Time
}

// qiniuKodoBackend implements storageBackend using Qiniu's official Go SDK v7
// (storagev2):
//   - Put: UploadManager (form upload + resumable upload v2 against up hosts)
//   - Open: signed origin/IO download (region.IoSrc from UC /v4/query, falling
//     back to publicEndpoint only when UC reports no origin download hosts)
//   - Stat / Delete / Test: ObjectsManager (rs / rsf hosts from UC /v4/query)
//   - PresignGet: official MakePrivateURLv2 / auth.Credentials signing on the
//     bound CDN/download domain (publicEndpoint)
type qiniuKodoBackend struct {
	httpClient          *http.Client
	mac                 *auth.Credentials
	creds               credentials.CredentialsProvider
	bucketQuery         region.BucketRegionsQuery
	objectsMgr          *objects.ObjectsManager
	bucketObj           *objects.Bucket
	uploadMgr           *uploader.UploadManager
	uploadRegion        region.RegionsProvider // non-nil when user configures an explicit upload endpoint
	publicURL           *url.URL               // required bound CDN / download domain
	useInsecureProtocol bool
	bucket              string
	prefix              string
	accessKey           string
	now                 func() time.Time
}

func buildQiniuKodoBackend(cfg biz.ObjectStorageConfig) (*qiniuKodoBackend, error) {
	return newQiniuKodoBackend(cfg, qiniuBackendOptions{})
}

func newQiniuKodoBackend(cfg biz.ObjectStorageConfig, opt qiniuBackendOptions) (*qiniuKodoBackend, error) {
	pub, err := parseStorageEndpointURL(cfg.PublicEndpoint)
	if err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo public_endpoint: %w", err)
	}
	var uploadRegion region.RegionsProvider
	if rawEp := strings.TrimSpace(cfg.Endpoint); rawEp != "" {
		up, err := parseStorageEndpointURL(rawEp)
		if err != nil {
			return nil, fmt.Errorf("data: qiniu_kodo endpoint: %w", err)
		}
		uploadRegion = &region.Region{
			Up: region.Endpoints{
				Preferred: []string{up.String()},
			},
		}
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("data: qiniu_kodo bucket is required")
	}

	httpClt := opt.httpClient
	if httpClt == nil {
		httpClt = &http.Client{}
	}
	nowFn := opt.now
	if nowFn == nil {
		nowFn = time.Now
	}

	ucHosts := opt.ucHosts
	if ucHosts.IsEmpty() {
		ucHosts = httpclient.DefaultBucketHosts()
	}
	queryOpts := &region.BucketRegionsQueryOptions{
		UseInsecureProtocol: opt.useInsecureProtocol,
		Client:              httpClt,
	}
	if opt.regionCachePath != "" {
		queryOpts.PersistentFilePath = opt.regionCachePath
	}
	bucketQuery, err := region.NewBucketRegionsQuery(ucHosts, queryOpts)
	if err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo region query: %w", err)
	}

	mac := auth.New(cfg.AccessKey, cfg.SecretKey)
	creds := credentials.NewCredentials(cfg.AccessKey, cfg.SecretKey)

	clientOpts := httpclient.Options{
		BasicHTTPClient:     httpClt,
		BucketQuery:         bucketQuery,
		Credentials:         creds,
		UseInsecureProtocol: opt.useInsecureProtocol,
	}

	partSize := opt.partSize
	if partSize == 0 {
		partSize = qiniuDefaultPartSize
	}
	multiPartsThreshold := opt.multiPartsThreshold
	if multiPartsThreshold == 0 {
		multiPartsThreshold = qiniuDefaultMultiPartThresh
	}

	objectsMgr := objects.NewObjectsManager(&objects.ObjectsManagerOptions{
		Options: clientOpts,
	})
	uploadMgr := uploader.NewUploadManager(&uploader.UploadManagerOptions{
		Options:                   clientOpts,
		PartSize:                  partSize,
		MultiPartsThreshold:       multiPartsThreshold,
		Concurrency:               1,
		MultiPartsUploaderVersion: uploader.MultiPartsUploaderVersionV2,
	})

	return &qiniuKodoBackend{
		httpClient:          httpClt,
		mac:                 mac,
		creds:               creds,
		bucketQuery:         bucketQuery,
		objectsMgr:          objectsMgr,
		bucketObj:           objectsMgr.Bucket(bucket),
		uploadMgr:           uploadMgr,
		uploadRegion:        uploadRegion,
		publicURL:           pub,
		useInsecureProtocol: opt.useInsecureProtocol,
		bucket:              bucket,
		prefix:              cfg.KeyPrefix,
		accessKey:           cfg.AccessKey,
		now:                 nowFn,
	}, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

type qiniuPutResp struct {
	Hash string `json:"hash"`
	Key  string `json:"key"`
}

func (b *qiniuKodoBackend) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	// Scope "bucket:key" with insertOnly=0 allows overwriting an existing key
	// cleanly, matching S3 and US3 Put semantics.
	policy, err := uptoken.NewPutPolicyWithKey(b.bucket, fullKey, b.now().Add(time.Hour))
	if err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo put policy: %w", err)
	}
	policy.SetInsertOnly(0)
	upToken := uptoken.NewSigner(policy, b.creds)

	src := r
	if size >= 0 {
		src = io.LimitReader(r, size)
	}
	counter := &countingReader{r: src}

	var putRet qiniuPutResp
	err = b.uploadMgr.UploadReader(ctx, counter, &uploader.ObjectOptions{
		RegionsProvider: b.uploadRegion,
		UpToken:         upToken,
		BucketName:      b.bucket,
		ObjectName:      &fullKey,
		FileName:        path.Base(fullKey),
		ContentType:     contentType,
	}, &putRet)
	if err != nil {
		return nil, wrapQiniuSDKError(err)
	}

	written := counter.n
	if size >= 0 {
		written = size
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         written,
		ContentType:  contentType,
		ETag:         strings.Trim(putRet.Hash, `"`),
		LastModified: b.now().UTC(),
	}, nil
}

// originDownloadDomains queries Qiniu UC (cached by BucketRegionsQuery) for the
// bucket's official origin download (io_src) hosts so server-side Open reads
// directly from Kodo origin instead of depending on an external CDN domain.
func (b *qiniuKodoBackend) originDownloadDomains(ctx context.Context) ([]string, error) {
	regions, err := b.bucketQuery.Query(b.accessKey, b.bucket).GetRegions(ctx)
	if err != nil {
		return nil, err
	}
	var domains []string
	for _, r := range regions {
		if r == nil {
			continue
		}
		domains = append(domains, r.IoSrc.Preferred...)
		domains = append(domains, r.IoSrc.Alternative...)
	}
	return domains, nil
}

func (b *qiniuKodoBackend) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}

	originDomains, originErr := b.originDownloadDomains(ctx)
	if originErr == nil && len(originDomains) > 0 {
		urlsProvider := downloader.SignURLsProvider(
			downloader.NewStaticDomainBasedURLsProvider(originDomains),
			downloader.NewCredentialsSigner(b.creds),
			&downloader.SignOptions{TTL: 15 * time.Minute},
		)
		urlsIter, iterErr := urlsProvider.GetURLsIter(ctx, fullKey, &downloader.GenerateOptions{
			BucketName:          b.bucket,
			UseInsecureProtocol: b.useInsecureProtocol,
		})
		if iterErr != nil {
			return nil, sanitizeQiniuURLErr(iterErr)
		}
		return b.openFromURLsIter(ctx, urlsIter, true)
	}

	// Fallback to the configured download domain only when UC reports no io_src
	// origin domains (or fails to resolve regions for a private setup).
	signedURL, err := b.PresignGet(ctx, key, 15*time.Minute, "")
	if err != nil {
		return nil, err
	}
	return b.openSignedURL(ctx, signedURL, false)
}

func (b *qiniuKodoBackend) openFromURLsIter(ctx context.Context, urlsIter downloader.URLsIter, fromOrigin bool) (io.ReadCloser, error) {
	var lastErr error
	for {
		var u url.URL
		ok, err := urlsIter.Peek(&u)
		if err != nil {
			return nil, sanitizeQiniuURLErr(err)
		}
		if !ok {
			break
		}
		urlsIter.Next()

		rc, err := b.openSignedURL(ctx, u.String(), fromOrigin)
		if err == nil {
			return rc, nil
		}
		if errors.Is(err, biz.ErrObjectNotFound) {
			return nil, err
		}
		var httpErr *qiniuHTTPError
		if errors.As(err, &httpErr) && httpErr.status >= 400 && httpErr.status < 500 {
			return nil, err
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("data: qiniu_kodo no origin download host available")
}

func (b *qiniuKodoBackend) openSignedURL(ctx context.Context, signedURL string, fromOrigin bool) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		return nil, sanitizeQiniuURLErr(err)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, sanitizeQiniuURLErr(err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.Body, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if isQiniuObjectNotFoundHTTP(resp.StatusCode, body, fromOrigin) {
		return nil, biz.ErrObjectNotFound
	}
	return nil, formatQiniuHTTPError(resp.StatusCode, body)
}

// isQiniuObjectNotFoundHTTP distinguishes genuine missing objects from domain
// or routing 404s (such as mistakenly sending GET to a Qiniu upload host or an
// unbound domain, which returns "no such domain" / "no such bucket" / HTML 404).
func isQiniuObjectNotFoundHTTP(status int, body []byte, fromOrigin bool) bool {
	if status == qiniuStatusNoSuchFile {
		return true
	}
	if status != http.StatusNotFound {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(string(body)))
	if strings.Contains(lower, "no such domain") ||
		strings.Contains(lower, "no such bucket") ||
		strings.Contains(lower, "unsupported") ||
		strings.Contains(lower, "method not allowed") {
		return false
	}
	if fromOrigin {
		return true
	}
	if lower == "" {
		return true
	}
	return strings.Contains(lower, "no such file") ||
		strings.Contains(lower, "document not found") ||
		strings.Contains(lower, "file not found") ||
		strings.Contains(lower, "612")
}

func (b *qiniuKodoBackend) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	details, err := b.bucketObj.Object(fullKey).Stat().Call(ctx)
	if err != nil {
		if isQiniuSDKNotFound(err) {
			return nil, biz.ErrObjectNotFound
		}
		return nil, wrapQiniuSDKError(err)
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         details.Size,
		ContentType:  details.MimeType,
		ETag:         strings.Trim(details.ETag, `"`),
		LastModified: details.UploadedAt.UTC(),
	}, nil
}

func (b *qiniuKodoBackend) Delete(ctx context.Context, key string) error {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return err
	}
	if err := b.bucketObj.Object(fullKey).Delete().Call(ctx); err != nil {
		if isQiniuSDKNotFound(err) {
			return nil
		}
		return wrapQiniuSDKError(err)
	}
	return nil
}

func (b *qiniuKodoBackend) PresignGet(_ context.Context, key string, ttl time.Duration, filename string) (string, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return "", err
	}
	deadline := b.now().Add(ttl).Unix()
	domain := b.publicURL.String()
	fn := strings.TrimSpace(filename)
	if fn == "" {
		return storage.MakePrivateURLv2(b.mac, domain, fullKey, deadline), nil
	}
	// Per Qiniu private download URL spec, attname must precede e and token,
	// with spaces encoded as %20 rather than form-encoded '+'.
	publicURL := storage.MakePublicURLv2(domain, fullKey)
	encodedAttname := strings.ReplaceAll(url.QueryEscape(fn), "+", "%20")
	urlToSign := fmt.Sprintf("%s?attname=%s&e=%d", publicURL, encodedAttname, deadline)
	token := b.mac.Sign([]byte(urlToSign))
	return fmt.Sprintf("%s&token=%s", urlToSign, token), nil
}

func (b *qiniuKodoBackend) Test(ctx context.Context) (bool, error) {
	limit := uint64(1)
	lister := b.bucketObj.List(ctx, &objects.ListObjectsOptions{Limit: &limit})
	var item objects.ObjectDetails
	_ = lister.Next(&item)
	err := lister.Error()
	_ = lister.Close()

	if err != nil {
		if code, msg, ok := qiniuSDKStatus(err); ok {
			switch code {
			case qiniuStatusNoSuchBucket, http.StatusNotFound:
				return false, nil
			case http.StatusUnauthorized:
				return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAuthFailed, msg)
			case http.StatusForbidden:
				return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAccessDenied, msg)
			default:
				return false, formatQiniuHTTPError(code, []byte(msg))
			}
		}
		return false, mapQiniuTestNetErr(err)
	}

	if err := b.probeRoundTrip(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// probeRoundTrip verifies the full upload -> origin read -> bound CDN signed
// download -> delete path using a unique probe object so misconfigured upload
// endpoints or unbound download domains fail fast during Test.
func (b *qiniuKodoBackend) probeRoundTrip(ctx context.Context) error {
	probeID := uuid.NewString()
	probeKey := ".suno2api-probe-" + probeID
	payload := []byte("suno2api-qiniu-probe-" + probeID)

	if _, err := b.Put(ctx, probeKey, bytes.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
		return classifyQiniuProbeErr("upload", err)
	}
	deleted := false
	defer func() {
		if deleted {
			return
		}
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = b.Delete(cleanCtx, probeKey)
	}()

	// 1. Verify server-side read (official origin/IO download).
	if err := b.verifyProbeDownload(ctx, "origin read", func() (io.ReadCloser, error) {
		return b.Open(ctx, probeKey)
	}, payload); err != nil {
		return err
	}

	// 2. Verify client-facing download domain (bound CDN domain).
	signedURL, err := b.PresignGet(ctx, probeKey, 5*time.Minute, "")
	if err != nil {
		return classifyQiniuProbeErr("download", err)
	}
	if err := b.verifyProbeDownload(ctx, "download", func() (io.ReadCloser, error) {
		return b.openSignedURL(ctx, signedURL, false)
	}, payload); err != nil {
		return err
	}

	if err := b.Delete(ctx, probeKey); err != nil {
		return classifyQiniuProbeErr("delete", err)
	}
	deleted = true
	return nil
}

func (b *qiniuKodoBackend) verifyProbeDownload(ctx context.Context, stage string, openFn func() (io.ReadCloser, error), want []byte) error {
	rc, err := openFn()
	if err != nil {
		return classifyQiniuProbeErr(stage, err)
	}
	got, rerr := io.ReadAll(io.LimitReader(rc, int64(len(want))+1))
	_ = rc.Close()
	if rerr != nil {
		return mapQiniuTestNetErr(rerr)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%w: %s domain returned unexpected probe payload", biz.ErrObjectStorageInvalidConfig, stage)
	}
	return nil
}

func isQiniuSDKNotFound(err error) bool {
	code, _, ok := qiniuSDKStatus(err)
	return ok && (code == qiniuStatusNoSuchFile || code == http.StatusNotFound)
}

func qiniuSDKStatus(err error) (int, string, bool) {
	var errInfo *qiniuclient.ErrorInfo
	if errors.As(err, &errInfo) && errInfo != nil && errInfo.Code != 0 {
		msg := strings.TrimSpace(errInfo.Err)
		if msg == "" {
			msg = strings.TrimSpace(errInfo.Error())
		}
		return errInfo.Code, msg, true
	}
	var httpErr *qiniuHTTPError
	if errors.As(err, &httpErr) && httpErr != nil {
		return httpErr.status, httpErr.msg, true
	}
	return 0, "", false
}

func wrapQiniuSDKError(err error) error {
	if err == nil {
		return nil
	}
	if code, msg, ok := qiniuSDKStatus(err); ok {
		return &qiniuHTTPError{status: code, msg: msg}
	}
	return sanitizeQiniuURLErr(err)
}

func classifyQiniuProbeErr(stage string, err error) error {
	if errors.Is(err, biz.ErrObjectNotFound) {
		return fmt.Errorf("%w: %s probe returned not found; verify download domain is bound to this bucket", biz.ErrObjectStorageInvalidConfig, stage)
	}
	if code, msg, ok := qiniuSDKStatus(err); ok {
		httpErr := &qiniuHTTPError{status: code, msg: msg}
		switch code {
		case http.StatusUnauthorized:
			return fmt.Errorf("%w: %s probe: %v", biz.ErrObjectStorageAuthFailed, stage, httpErr)
		case http.StatusForbidden:
			return fmt.Errorf("%w: %s probe: %v", biz.ErrObjectStorageAccessDenied, stage, httpErr)
		case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
			return fmt.Errorf("%w: %s probe: %v", biz.ErrObjectStorageInvalidConfig, stage, httpErr)
		default:
			return fmt.Errorf("data: qiniu_kodo %s probe: %w", stage, httpErr)
		}
	}
	return mapQiniuTestNetErr(err)
}

func sanitizeQiniuURLErr(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	cleaned := *urlErr
	if u, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		cleaned.URL = u.String()
	}
	return &cleaned
}

func mapQiniuTestNetErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageTimeout, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return fmt.Errorf("%w: %v", biz.ErrObjectStorageTimeout, err)
		}
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageUnreachable, err)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%w: %v", biz.ErrObjectStorageUnreachable, err)
	}
	return err
}

type qiniuHTTPError struct {
	status int
	msg    string
}

func (e *qiniuHTTPError) Error() string {
	if e.msg == "" {
		return fmt.Errorf("data: qiniu_kodo HTTP %d (%s)", e.status, http.StatusText(e.status)).Error()
	}
	return fmt.Sprintf("data: qiniu_kodo HTTP %d: %s", e.status, e.msg)
}

func formatQiniuHTTPError(status int, body []byte) error {
	return &qiniuHTTPError{
		status: status,
		msg:    strings.TrimSpace(string(body)),
	}
}
