package data

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	// Known-size uploads at or below 32 MiB use a single UFile PUT; larger or
	// streaming (size < 0) uploads use native UFile multipart (0-based parts).
	ucloudSinglePutMaxBytes = 32 << 20
	ucloudDefaultPartSize   = 4 << 20
)

// ucloudUS3Backend implements storageBackend directly against UCloud US3's
// native UFile REST API (fast internal/direct uploads, native 4 MiB multipart,
// and native private download URLs on US3 or bound CDN domains).
type ucloudUS3Backend struct {
	// unsizedSinglePutMax is how much of an upload of unknown length is
	// read ahead: one that ends within it goes up in a single PUT.
	unsizedSinglePutMax int64
	httpClient          *http.Client
	endpointURL         *url.URL
	publicURL           *url.URL
	publicRead          bool
	bucket              string
	prefix              string
	accessKey           string
	secretKey           string
	now                 func() time.Time
}

func buildUCloudUS3Backend(cfg biz.ObjectStorageConfig) (*ucloudUS3Backend, error) {
	ep, err := parseStorageEndpointURL(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	pub := ep
	if rawPub := strings.TrimSpace(cfg.PublicEndpoint); rawPub != "" {
		if pub, err = parseStorageEndpointURL(rawPub); err != nil {
			return nil, err
		}
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("data: ucloud_us3 bucket is required")
	}
	return &ucloudUS3Backend{
		unsizedSinglePutMax: ucloudDefaultPartSize,
		httpClient:          &http.Client{},
		endpointURL:         ep,
		publicURL:           pub,
		publicRead:          cfg.PublicRead,
		bucket:              bucket,
		prefix:              cfg.KeyPrefix,
		accessKey:           cfg.AccessKey,
		secretKey:           cfg.SecretKey,
		now:                 time.Now,
	}, nil
}

func (b *ucloudUS3Backend) signHMACSHA1(data string) string {
	mac := hmac.New(sha1.New, []byte(b.secretKey))
	_, _ = mac.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (b *ucloudUS3Backend) authHeader(method, fullKey string, hdr http.Header) string {
	method = strings.ToUpper(method)
	sigData := method + "\n" +
		hdr.Get("Content-MD5") + "\n" +
		hdr.Get("Content-Type") + "\n" +
		hdr.Get("Date") + "\n" +
		"/" + b.bucket + "/" + fullKey
	return "UCloud " + b.accessKey + ":" + b.signHMACSHA1(sigData)
}

func (b *ucloudUS3Backend) objectURL(base *url.URL, fullKey string) string {
	u := *base
	u.Path = "/" + fullKey
	return u.String()
}

func (b *ucloudUS3Backend) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	if size < 0 {
		// Most uploads of unknown length are small: one that ends within
		// the first part goes up in one PUT rather than three multipart
		// requests, and buffers no more than it holds.
		var head bytes.Buffer
		n, err := io.CopyN(&head, r, b.unsizedSinglePutMax+1)
		switch {
		case errors.Is(err, io.EOF):
			return b.putSingle(ctx, key, fullKey, &head, n, contentType)
		case err != nil:
			return nil, err
		}
		return b.putMultipart(ctx, key, fullKey, io.MultiReader(&head, r), contentType)
	}
	if size <= ucloudSinglePutMaxBytes {
		return b.putSingle(ctx, key, fullKey, r, size, contentType)
	}
	return b.putMultipart(ctx, key, fullKey, r, contentType)
}

func (b *ucloudUS3Backend) putSingle(ctx context.Context, key, fullKey string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, b.objectURL(b.endpointURL, fullKey), r)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", b.authHeader(http.MethodPut, fullKey, req.Header))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, readUCloudHTTPError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return &biz.ObjectInfo{
		Key:          key,
		Size:         size,
		ContentType:  contentType,
		ETag:         strings.Trim(resp.Header.Get("ETag"), `"`),
		LastModified: b.now().UTC(),
	}, nil
}

type ucloudInitMultipartResp struct {
	UploadID string `json:"UploadId"`
	BlkSize  int64  `json:"BlkSize"`
}

func (b *ucloudUS3Backend) putMultipart(ctx context.Context, key, fullKey string, r io.Reader, contentType string) (*biz.ObjectInfo, error) {
	// 1. InitiateMultipartUpload: POST /<fullKey>?uploads
	initReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.objectURL(b.endpointURL, fullKey)+"?uploads", nil)
	if err != nil {
		return nil, err
	}
	initReq.Header.Set("Content-Type", contentType)
	initReq.Header.Set("Authorization", b.authHeader(http.MethodPost, fullKey, initReq.Header))

	initResp, err := b.httpClient.Do(initReq)
	if err != nil {
		return nil, err
	}
	initBody, readErr := io.ReadAll(io.LimitReader(initResp.Body, 1<<20))
	initResp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if initResp.StatusCode < 200 || initResp.StatusCode >= 300 {
		return nil, formatUCloudHTTPError(initResp.StatusCode, initBody)
	}
	var state ucloudInitMultipartResp
	if err := json.Unmarshal(initBody, &state); err != nil {
		return nil, fmt.Errorf("data: ucloud_us3 initiate multipart decode: %w", err)
	}
	if state.UploadID == "" {
		return nil, errors.New("data: ucloud_us3 initiate multipart returned empty UploadId")
	}
	blkSize := state.BlkSize
	if blkSize <= 0 {
		blkSize = ucloudDefaultPartSize
	}

	abort := func() {
		abortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		q := url.Values{}
		q.Set("uploadId", state.UploadID)
		req, err := http.NewRequestWithContext(abortCtx, http.MethodDelete, b.objectURL(b.endpointURL, fullKey)+"?"+q.Encode(), nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", b.authHeader(http.MethodDelete, fullKey, req.Header))
		if resp, err := b.httpClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}

	// 2. UploadPart (0-based partNumber per UCloud UFile native spec).
	buf := make([]byte, blkSize)
	var etags []string
	var totalSize int64
	for partNum := 0; ; partNum++ {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			abort()
			return nil, rerr
		}
		if n == 0 && partNum > 0 {
			break
		}
		chunk := buf[:n]
		q := url.Values{}
		q.Set("uploadId", state.UploadID)
		q.Set("partNumber", strconv.Itoa(partNum))
		partReq, err := http.NewRequestWithContext(ctx, http.MethodPut, b.objectURL(b.endpointURL, fullKey)+"?"+q.Encode(), bytes.NewReader(chunk))
		if err != nil {
			abort()
			return nil, err
		}
		partReq.ContentLength = int64(n)
		partReq.Header.Set("Content-Type", contentType)
		partReq.Header.Set("Authorization", b.authHeader(http.MethodPut, fullKey, partReq.Header))

		partResp, err := b.httpClient.Do(partReq)
		if err != nil {
			abort()
			return nil, err
		}
		if partResp.StatusCode < 200 || partResp.StatusCode >= 300 {
			perr := readUCloudHTTPError(partResp)
			partResp.Body.Close()
			abort()
			return nil, perr
		}
		etag := strings.Trim(partResp.Header.Get("ETag"), `"`)
		_, _ = io.Copy(io.Discard, partResp.Body)
		partResp.Body.Close()

		etags = append(etags, etag)
		totalSize += int64(n)
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
	}

	// 3. FinishMultipartUpload: POST /<fullKey>?uploadId=<id> with comma-joined ETags.
	q := url.Values{}
	q.Set("uploadId", state.UploadID)
	etagsBody := strings.Join(etags, ",")
	finReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.objectURL(b.endpointURL, fullKey)+"?"+q.Encode(), strings.NewReader(etagsBody))
	if err != nil {
		abort()
		return nil, err
	}
	finReq.ContentLength = int64(len(etagsBody))
	finReq.Header.Set("Content-Type", contentType)
	finReq.Header.Set("Authorization", b.authHeader(http.MethodPost, fullKey, finReq.Header))

	finResp, err := b.httpClient.Do(finReq)
	if err != nil {
		abort()
		return nil, err
	}
	defer finResp.Body.Close()
	if finResp.StatusCode < 200 || finResp.StatusCode >= 300 {
		ferr := readUCloudHTTPError(finResp)
		abort()
		return nil, ferr
	}
	_, _ = io.Copy(io.Discard, finResp.Body)
	return &biz.ObjectInfo{
		Key:          key,
		Size:         totalSize,
		ContentType:  contentType,
		ETag:         strings.Trim(finResp.Header.Get("ETag"), `"`),
		LastModified: b.now().UTC(),
	}, nil
}

func (b *ucloudUS3Backend) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.objectURL(b.endpointURL, fullKey), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", b.authHeader(http.MethodGet, fullKey, req.Header))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, biz.ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		uerr := readUCloudHTTPError(resp)
		resp.Body.Close()
		return nil, uerr
	}
	return resp.Body, nil
}

func (b *ucloudUS3Backend) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, b.objectURL(b.endpointURL, fullKey), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", b.authHeader(http.MethodHead, fullKey, req.Header))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil, biz.ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatUCloudHTTPError(resp.StatusCode, nil)
	}
	var lastMod time.Time
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		lastMod, _ = http.ParseTime(lm)
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         resp.ContentLength,
		ContentType:  resp.Header.Get("Content-Type"),
		ETag:         strings.Trim(resp.Header.Get("ETag"), `"`),
		LastModified: lastMod,
	}, nil
}

func (b *ucloudUS3Backend) Delete(ctx context.Context, key string) error {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, b.objectURL(b.endpointURL, fullKey), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", b.authHeader(http.MethodDelete, fullKey, req.Header))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return readUCloudHTTPError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (b *ucloudUS3Backend) PresignGet(_ context.Context, key string, ttl time.Duration, filename string) (string, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return "", err
	}
	if b.publicRead {
		base := b.objectURL(b.publicURL, fullKey)
		if fn := strings.TrimSpace(filename); fn != "" {
			q := url.Values{}
			q.Set("ufileattname", fn)
			return base + "?" + q.Encode(), nil
		}
		return base, nil
	}
	expires := strconv.FormatInt(b.now().Add(ttl).Unix(), 10)
	// UCloud private URL StringToSign: "GET\n\n\n<Expires>\n/<Bucket>/<Key>".
	sigData := "GET\n\n\n" + expires + "\n/" + b.bucket + "/" + fullKey
	sig := b.signHMACSHA1(sigData)

	q := url.Values{}
	q.Set("UCloudPublicKey", b.accessKey)
	q.Set("Expires", expires)
	q.Set("Signature", sig)
	if strings.TrimSpace(filename) != "" {
		q.Set("ufileattname", filename)
	}
	return b.objectURL(b.publicURL, fullKey) + "?" + q.Encode(), nil
}

func (b *ucloudUS3Backend) isPublicReadKey(string) bool { return b.publicRead }

func (b *ucloudUS3Backend) Test(ctx context.Context) (bool, error) {
	// Native UFile PrefixFileList: GET /?list&limit=1 with CanonicalizedResource "/<bucket>/".
	reqURL := b.objectURL(b.endpointURL, "") + "?list&limit=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return false, fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	req.Header.Set("Authorization", b.authHeader(http.MethodGet, "", req.Header))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false, mapUCloudTestNetErr(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if b.publicRead {
			if perr := probePublicReadRoundTrip(ctx, b, b.httpClient); perr != nil {
				return false, perr
			}
		}
		return true, nil
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAuthFailed, strings.TrimSpace(string(body)))
	case resp.StatusCode == http.StatusForbidden:
		return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAccessDenied, strings.TrimSpace(string(body)))
	default:
		return false, formatUCloudHTTPError(resp.StatusCode, body)
	}
}

func mapUCloudTestNetErr(err error) error {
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

func readUCloudHTTPError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return formatUCloudHTTPError(resp.StatusCode, body)
}

func formatUCloudHTTPError(status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return fmt.Errorf("data: ucloud_us3 HTTP %d (%s)", status, http.StatusText(status))
	}
	return fmt.Errorf("data: ucloud_us3 HTTP %d: %s", status, msg)
}
