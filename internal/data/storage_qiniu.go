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
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
)

const (
	qiniuDefaultUCURL  = "https://uc.qiniuapi.com"
	qiniuDefaultRSFURL = "https://rsf.qiniuapi.com"

	// Known-size uploads at or below 32 MiB use Qiniu direct form upload
	// (single streaming POST with exact Content-Length); larger or streaming
	// (size < 0) uploads use Qiniu Resumable Upload v2 (1-based 4 MiB parts).
	qiniuSinglePutMaxBytes = 32 << 20
	qiniuDefaultPartSize   = 4 << 20

	qiniuMinHostCacheTTL     = time.Minute
	qiniuMaxHostCacheTTL     = 24 * time.Hour
	qiniuDefaultHostCacheTTL = time.Hour

	qiniuStatusNoSuchFile   = 612
	qiniuStatusNoSuchBucket = 631
)

type qiniuRegionHosts struct {
	up  *url.URL
	rs  *url.URL
	rsf *url.URL
}

// qiniuKodoBackend implements storageBackend directly against Qiniu Kodo's
// native upload (form upload + resumable upload v2), management (rs/rsf/uc),
// and native private download URL signing on bound CDN domains.
type qiniuKodoBackend struct {
	// unsizedSinglePutMax is how much of an upload of unknown length is read
	// ahead: one that ends within it goes up in a single form POST.
	unsizedSinglePutMax int64
	singlePutMaxBytes   int64
	partSize            int64
	httpClient          *http.Client
	ucURL               *url.URL
	uploadURL           *url.URL // optional user-configured override
	publicURL           *url.URL // required bound CDN / download domain
	rsURL               *url.URL // optional test override
	rsfURL              *url.URL // optional test override
	bucket              string
	prefix              string
	accessKey           string
	secretKey           string
	now                 func() time.Time

	hostsMu     sync.RWMutex
	cachedHosts qiniuRegionHosts
	hostsExp    time.Time
}

func buildQiniuKodoBackend(cfg biz.ObjectStorageConfig) (*qiniuKodoBackend, error) {
	pub, err := parseStorageEndpointURL(cfg.PublicEndpoint)
	if err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo public_endpoint: %w", err)
	}
	var up *url.URL
	if rawEp := strings.TrimSpace(cfg.Endpoint); rawEp != "" {
		if up, err = parseStorageEndpointURL(rawEp); err != nil {
			return nil, fmt.Errorf("data: qiniu_kodo endpoint: %w", err)
		}
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("data: qiniu_kodo bucket is required")
	}
	ucURL, err := url.Parse(qiniuDefaultUCURL)
	if err != nil {
		return nil, err
	}
	return &qiniuKodoBackend{
		unsizedSinglePutMax: qiniuDefaultPartSize,
		singlePutMaxBytes:   qiniuSinglePutMaxBytes,
		partSize:            qiniuDefaultPartSize,
		httpClient:          &http.Client{},
		ucURL:               ucURL,
		uploadURL:           up,
		publicURL:           pub,
		bucket:              bucket,
		prefix:              cfg.KeyPrefix,
		accessKey:           cfg.AccessKey,
		secretKey:           cfg.SecretKey,
		now:                 time.Now,
	}, nil
}

func qiniuBase64(b []byte) string {
	return base64.URLEncoding.EncodeToString(b)
}

func qiniuEntry(bucket, fullKey string) string {
	return qiniuBase64([]byte(bucket + ":" + fullKey))
}

func (b *qiniuKodoBackend) signHMACSHA1(data []byte) string {
	mac := hmac.New(sha1.New, []byte(b.secretKey))
	_, _ = mac.Write(data)
	return qiniuBase64(mac.Sum(nil))
}

type qiniuPutPolicy struct {
	Scope      string `json:"scope"`
	Deadline   int64  `json:"deadline"`
	InsertOnly int    `json:"insertOnly"`
}

func (b *qiniuKodoBackend) uploadToken(fullKey string) string {
	policy, _ := json.Marshal(qiniuPutPolicy{
		Scope:      b.bucket + ":" + fullKey,
		Deadline:   b.now().Add(time.Hour).Unix(),
		InsertOnly: 0,
	})
	encodedPolicy := qiniuBase64(policy)
	return b.accessKey + ":" + b.signHMACSHA1([]byte(encodedPolicy)) + ":" + encodedPolicy
}

// signRequestV2 implements Qiniu's v2 HTTP management signature ("Qiniu <AK>:<Sign>").
func (b *qiniuKodoBackend) signRequestV2(req *http.Request, body []byte) string {
	var buf bytes.Buffer
	buf.WriteString(strings.ToUpper(req.Method))
	buf.WriteByte(' ')
	reqPath := req.URL.EscapedPath()
	if reqPath == "" {
		reqPath = "/"
	}
	buf.WriteString(reqPath)
	if req.URL.RawQuery != "" {
		buf.WriteByte('?')
		buf.WriteString(req.URL.RawQuery)
	}

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	buf.WriteString("\nHost: ")
	buf.WriteString(host)

	ct := req.Header.Get("Content-Type")
	if ct != "" {
		buf.WriteString("\nContent-Type: ")
		buf.WriteString(ct)
	}

	type kv struct{ k, v string }
	var xHeaders []kv
	for k, vals := range req.Header {
		ck := textproto.CanonicalMIMEHeaderKey(k)
		if !strings.HasPrefix(ck, "X-Qiniu-") || len(ck) <= len("X-Qiniu-") {
			continue
		}
		for _, v := range vals {
			xHeaders = append(xHeaders, kv{k: ck, v: v})
		}
	}
	sort.Slice(xHeaders, func(i, j int) bool {
		if xHeaders[i].k != xHeaders[j].k {
			return xHeaders[i].k < xHeaders[j].k
		}
		return xHeaders[i].v < xHeaders[j].v
	})
	for _, h := range xHeaders {
		buf.WriteByte('\n')
		buf.WriteString(h.k)
		buf.WriteString(": ")
		buf.WriteString(h.v)
	}

	buf.WriteString("\n\n")
	if len(body) > 0 && ct != "" && ct != "application/octet-stream" {
		buf.Write(body)
	}
	return "Qiniu " + b.accessKey + ":" + b.signHMACSHA1(buf.Bytes())
}

func (b *qiniuKodoBackend) objectURL(base *url.URL, fullKey string) string {
	u := *base
	u.Path = "/" + fullKey
	return u.String()
}

type qiniuUCQueryResp struct {
	Hosts []struct {
		TTL int64 `json:"ttl"`
		Up  struct {
			Domains []string `json:"domains"`
		} `json:"up"`
		RS struct {
			Domains []string `json:"domains"`
		} `json:"rs"`
		RSF struct {
			Domains []string `json:"domains"`
		} `json:"rsf"`
	} `json:"hosts"`
}

func parseQiniuDomain(raw, defaultScheme string) *url.URL {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		if defaultScheme == "" {
			defaultScheme = "https"
		}
		s = defaultScheme + "://" + s
	}
	u, err := parseStorageEndpointURL(s)
	if err != nil {
		return nil
	}
	return u
}

func firstQiniuDomain(domains []string, defaultScheme string) *url.URL {
	for _, d := range domains {
		if u := parseQiniuDomain(d, defaultScheme); u != nil {
			return u
		}
	}
	return nil
}

func (b *qiniuKodoBackend) resolveHosts(ctx context.Context) (qiniuRegionHosts, error) {
	if b.uploadURL != nil && b.rsURL != nil && b.rsfURL != nil {
		return qiniuRegionHosts{up: b.uploadURL, rs: b.rsURL, rsf: b.rsfURL}, nil
	}

	now := b.now()
	b.hostsMu.RLock()
	stale := b.cachedHosts
	hasStale := stale.up != nil || stale.rs != nil || stale.rsf != nil
	if now.Before(b.hostsExp) && hasStale {
		b.hostsMu.RUnlock()
		return stale, nil
	}
	b.hostsMu.RUnlock()

	fallbackOrErr := func(err error) (qiniuRegionHosts, error) {
		if hasStale {
			return stale, nil
		}
		return qiniuRegionHosts{}, err
	}

	q := url.Values{}
	q.Set("ak", b.accessKey)
	q.Set("bucket", b.bucket)
	reqURL := strings.TrimRight(b.ucURL.String(), "/") + "/v4/query?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fallbackOrErr(err)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return fallbackOrErr(err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return fallbackOrErr(readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fallbackOrErr(formatQiniuHTTPError(resp.StatusCode, body))
	}

	var parsed qiniuUCQueryResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fallbackOrErr(fmt.Errorf("data: qiniu_kodo uc query decode: %w", err))
	}
	if len(parsed.Hosts) == 0 {
		return fallbackOrErr(errors.New("data: qiniu_kodo uc query returned no region hosts"))
	}

	scheme := b.ucURL.Scheme
	if scheme == "" {
		scheme = "https"
	}
	primary := parsed.Hosts[0]
	resolved := qiniuRegionHosts{
		up:  firstQiniuDomain(primary.Up.Domains, scheme),
		rs:  firstQiniuDomain(primary.RS.Domains, scheme),
		rsf: firstQiniuDomain(primary.RSF.Domains, scheme),
	}
	ttl := time.Duration(primary.TTL) * time.Second
	if ttl <= 0 {
		ttl = qiniuDefaultHostCacheTTL
	} else if ttl < qiniuMinHostCacheTTL {
		ttl = qiniuMinHostCacheTTL
	} else if ttl > qiniuMaxHostCacheTTL {
		ttl = qiniuMaxHostCacheTTL
	}

	b.hostsMu.Lock()
	b.cachedHosts = resolved
	b.hostsExp = b.now().Add(ttl)
	b.hostsMu.Unlock()
	return resolved, nil
}

func (b *qiniuKodoBackend) uploadHost(ctx context.Context) (*url.URL, error) {
	if b.uploadURL != nil {
		return b.uploadURL, nil
	}
	hosts, err := b.resolveHosts(ctx)
	if err != nil {
		return nil, err
	}
	if hosts.up == nil {
		return nil, errors.New("data: qiniu_kodo uc query returned no upload host")
	}
	return hosts.up, nil
}

func (b *qiniuKodoBackend) rsHost(ctx context.Context) (*url.URL, error) {
	if b.rsURL != nil {
		return b.rsURL, nil
	}
	hosts, err := b.resolveHosts(ctx)
	if err != nil {
		return nil, err
	}
	if hosts.rs == nil {
		return nil, errors.New("data: qiniu_kodo uc query returned no rs host")
	}
	return hosts.rs, nil
}

func (b *qiniuKodoBackend) rsfHost(ctx context.Context) (*url.URL, error) {
	if b.rsfURL != nil {
		return b.rsfURL, nil
	}
	hosts, err := b.resolveHosts(ctx)
	if err == nil && hosts.rsf != nil {
		return hosts.rsf, nil
	}
	u, _ := url.Parse(qiniuDefaultRSFURL)
	return u, err
}

func (b *qiniuKodoBackend) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	if size < 0 {
		// Most uploads of unknown length are small: one that ends within the
		// read-ahead goes up in one form POST rather than three multipart calls.
		var head bytes.Buffer
		n, err := io.CopyN(&head, r, b.unsizedSinglePutMax+1)
		switch {
		case errors.Is(err, io.EOF):
			return b.putForm(ctx, key, fullKey, &head, n, contentType)
		case err != nil:
			return nil, err
		}
		return b.putMultipart(ctx, key, fullKey, io.MultiReader(&head, r), contentType)
	}
	maxSingle := b.singlePutMaxBytes
	if maxSingle <= 0 {
		maxSingle = qiniuSinglePutMaxBytes
	}
	if size <= maxSingle {
		return b.putForm(ctx, key, fullKey, r, size, contentType)
	}
	return b.putMultipart(ctx, key, fullKey, r, contentType)
}

var qiniuQuoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

type qiniuPutResp struct {
	Hash string `json:"hash"`
	Key  string `json:"key"`
}

func (b *qiniuKodoBackend) putForm(ctx context.Context, key, fullKey string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	upHost, err := b.uploadHost(ctx)
	if err != nil {
		return nil, err
	}
	token := b.uploadToken(fullKey)

	// Build multipart prefix and closing boundary around r so we stream with
	// an exact Content-Length and zero full-body buffering.
	var prefix bytes.Buffer
	mw := multipart.NewWriter(&prefix)
	if err := mw.WriteField("token", token); err != nil {
		return nil, err
	}
	if err := mw.WriteField("key", fullKey); err != nil {
		return nil, err
	}
	hdr := make(textproto.MIMEHeader)
	fname := qiniuQuoteEscaper.Replace(path.Base(fullKey))
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, fname))
	hdr.Set("Content-Type", contentType)
	if _, err := mw.CreatePart(hdr); err != nil {
		return nil, err
	}
	suffix := "\r\n--" + mw.Boundary() + "--\r\n"

	body := io.MultiReader(&prefix, io.LimitReader(r, size), strings.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(upHost.String(), "/")+"/", body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(prefix.Len()) + size + int64(len(suffix))
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatQiniuHTTPError(resp.StatusCode, respBody)
	}
	var parsed qiniuPutResp
	_ = json.Unmarshal(respBody, &parsed)
	return &biz.ObjectInfo{
		Key:          key,
		Size:         size,
		ContentType:  contentType,
		ETag:         strings.Trim(parsed.Hash, `"`),
		LastModified: b.now().UTC(),
	}, nil
}

type qiniuInitMultipartResp struct {
	UploadID string `json:"uploadId"`
}

type qiniuUploadPartResp struct {
	ETag string `json:"etag"`
}

type qiniuCompletePart struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
}

type qiniuCompleteMultipartReq struct {
	Parts    []qiniuCompletePart `json:"parts"`
	FName    string              `json:"fname"`
	MimeType string              `json:"mimeType"`
}

func (b *qiniuKodoBackend) putMultipart(ctx context.Context, key, fullKey string, r io.Reader, contentType string) (*biz.ObjectInfo, error) {
	upHost, err := b.uploadHost(ctx)
	if err != nil {
		return nil, err
	}
	token := b.uploadToken(fullKey)
	authHeader := "UpToken " + token
	uploadsBase := strings.TrimRight(upHost.String(), "/") +
		"/buckets/" + url.PathEscape(b.bucket) +
		"/objects/" + qiniuBase64([]byte(fullKey)) +
		"/uploads"

	// 1. Initiate multipart upload v2.
	initReq, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadsBase, nil)
	if err != nil {
		return nil, err
	}
	initReq.Header.Set("Authorization", authHeader)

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
		return nil, formatQiniuHTTPError(initResp.StatusCode, initBody)
	}
	var state qiniuInitMultipartResp
	if err := json.Unmarshal(initBody, &state); err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo initiate multipart decode: %w", err)
	}
	if state.UploadID == "" {
		return nil, errors.New("data: qiniu_kodo initiate multipart returned empty uploadId")
	}

	uploadPath := uploadsBase + "/" + url.PathEscape(state.UploadID)
	abort := func() {
		abortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(abortCtx, http.MethodDelete, uploadPath, nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", authHeader)
		if resp, err := b.httpClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}

	// 2. Upload parts (1-based partNumber per Qiniu Resumable Upload v2 spec).
	partSize := b.partSize
	if partSize <= 0 {
		partSize = qiniuDefaultPartSize
	}
	buf := make([]byte, partSize)
	var parts []qiniuCompletePart
	var totalSize int64
	for partNum := 1; ; partNum++ {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			abort()
			return nil, rerr
		}
		if n == 0 && partNum > 1 {
			break
		}
		chunk := buf[:n]
		partURL := uploadPath + "/" + strconv.Itoa(partNum)
		partReq, err := http.NewRequestWithContext(ctx, http.MethodPut, partURL, bytes.NewReader(chunk))
		if err != nil {
			abort()
			return nil, err
		}
		partReq.ContentLength = int64(n)
		partReq.Header.Set("Content-Type", "application/octet-stream")
		partReq.Header.Set("Authorization", authHeader)

		partResp, err := b.httpClient.Do(partReq)
		if err != nil {
			abort()
			return nil, err
		}
		partBody, preadErr := io.ReadAll(io.LimitReader(partResp.Body, 1<<20))
		partResp.Body.Close()
		if preadErr != nil {
			abort()
			return nil, preadErr
		}
		if partResp.StatusCode < 200 || partResp.StatusCode >= 300 {
			abort()
			return nil, formatQiniuHTTPError(partResp.StatusCode, partBody)
		}
		var pr qiniuUploadPartResp
		if err := json.Unmarshal(partBody, &pr); err != nil {
			abort()
			return nil, fmt.Errorf("data: qiniu_kodo upload part %d decode: %w", partNum, err)
		}
		if pr.ETag == "" {
			abort()
			return nil, fmt.Errorf("data: qiniu_kodo upload part %d returned empty etag", partNum)
		}
		parts = append(parts, qiniuCompletePart{
			PartNumber: partNum,
			ETag:       pr.ETag,
		})
		totalSize += int64(n)
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
	}

	// 3. Complete multipart upload v2.
	completeBody, err := json.Marshal(qiniuCompleteMultipartReq{
		Parts:    parts,
		FName:    path.Base(fullKey),
		MimeType: contentType,
	})
	if err != nil {
		abort()
		return nil, err
	}
	finReq, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadPath, bytes.NewReader(completeBody))
	if err != nil {
		abort()
		return nil, err
	}
	finReq.ContentLength = int64(len(completeBody))
	finReq.Header.Set("Content-Type", "application/json")
	finReq.Header.Set("Authorization", authHeader)

	finResp, err := b.httpClient.Do(finReq)
	if err != nil {
		abort()
		return nil, err
	}
	defer finResp.Body.Close()
	finBody, freadErr := io.ReadAll(io.LimitReader(finResp.Body, 1<<20))
	if freadErr != nil {
		abort()
		return nil, freadErr
	}
	if finResp.StatusCode < 200 || finResp.StatusCode >= 300 {
		abort()
		return nil, formatQiniuHTTPError(finResp.StatusCode, finBody)
	}
	var parsed qiniuPutResp
	_ = json.Unmarshal(finBody, &parsed)
	return &biz.ObjectInfo{
		Key:          key,
		Size:         totalSize,
		ContentType:  contentType,
		ETag:         strings.Trim(parsed.Hash, `"`),
		LastModified: b.now().UTC(),
	}, nil
}

func (b *qiniuKodoBackend) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	signedURL, err := b.PresignGet(ctx, key, 15*time.Minute, "")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		return nil, sanitizeQiniuURLErr(err)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, sanitizeQiniuURLErr(err)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == qiniuStatusNoSuchFile {
		resp.Body.Close()
		return nil, biz.ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		qerr := readQiniuHTTPError(resp)
		resp.Body.Close()
		return nil, qerr
	}
	return resp.Body, nil
}

type qiniuStatResp struct {
	FSize    int64  `json:"fsize"`
	Hash     string `json:"hash"`
	MimeType string `json:"mimeType"`
	PutTime  int64  `json:"putTime"` // 100-nanosecond units since Unix epoch
}

func (b *qiniuKodoBackend) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return nil, err
	}
	rsHost, err := b.rsHost(ctx)
	if err != nil {
		return nil, err
	}
	reqURL := strings.TrimRight(rsHost.String(), "/") + "/stat/" + qiniuEntry(b.bucket, fullKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", b.signRequestV2(req, nil))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == qiniuStatusNoSuchFile {
		return nil, biz.ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatQiniuHTTPError(resp.StatusCode, body)
	}
	var st qiniuStatResp
	if err := json.Unmarshal(body, &st); err != nil {
		return nil, fmt.Errorf("data: qiniu_kodo stat decode: %w", err)
	}
	var lastMod time.Time
	if st.PutTime > 0 {
		lastMod = time.Unix(st.PutTime/1e7, (st.PutTime%1e7)*100).UTC()
	}
	return &biz.ObjectInfo{
		Key:          key,
		Size:         st.FSize,
		ContentType:  st.MimeType,
		ETag:         strings.Trim(st.Hash, `"`),
		LastModified: lastMod,
	}, nil
}

func (b *qiniuKodoBackend) Delete(ctx context.Context, key string) error {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return err
	}
	rsHost, err := b.rsHost(ctx)
	if err != nil {
		return err
	}
	reqURL := strings.TrimRight(rsHost.String(), "/") + "/delete/" + qiniuEntry(b.bucket, fullKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", b.signRequestV2(req, nil))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == qiniuStatusNoSuchFile {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return readQiniuHTTPError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (b *qiniuKodoBackend) PresignGet(_ context.Context, key string, ttl time.Duration, filename string) (string, error) {
	fullKey, err := joinObjectKey(b.prefix, key)
	if err != nil {
		return "", err
	}
	expires := strconv.FormatInt(b.now().Add(ttl).Unix(), 10)
	// Per Qiniu private download URL spec, attname must precede e and token
	// (anything after token is ignored), and token signs the entire URL up to e.
	var toSign strings.Builder
	toSign.WriteString(b.objectURL(b.publicURL, fullKey))
	toSign.WriteByte('?')
	if fn := strings.TrimSpace(filename); fn != "" {
		toSign.WriteString("attname=")
		// Qiniu expects %20 for spaces in attname rather than form-encoded '+'.
		toSign.WriteString(strings.ReplaceAll(url.QueryEscape(fn), "+", "%20"))
		toSign.WriteByte('&')
	}
	toSign.WriteString("e=")
	toSign.WriteString(expires)
	rawToSign := toSign.String()
	token := b.accessKey + ":" + b.signHMACSHA1([]byte(rawToSign))
	return rawToSign + "&token=" + token, nil
}

func (b *qiniuKodoBackend) Test(ctx context.Context) (bool, error) {
	rsfHost, resolveErr := b.rsfHost(ctx)
	q := url.Values{}
	q.Set("bucket", b.bucket)
	q.Set("limit", "1")
	reqURL := strings.TrimRight(rsfHost.String(), "/") + "/list?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return false, fmt.Errorf("%w: %v", biz.ErrObjectStorageInvalidConfig, err)
	}
	req.Header.Set("Authorization", b.signRequestV2(req, nil))

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false, mapQiniuTestNetErr(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if b.uploadURL == nil {
			if _, err := b.uploadHost(ctx); err != nil {
				if resolveErr != nil {
					return false, mapQiniuTestNetErr(resolveErr)
				}
				return false, mapQiniuTestNetErr(err)
			}
		}
		if err := b.probeRoundTrip(ctx); err != nil {
			return false, err
		}
		return true, nil
	case resp.StatusCode == qiniuStatusNoSuchBucket || resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAuthFailed, strings.TrimSpace(string(body)))
	case resp.StatusCode == http.StatusForbidden:
		return false, fmt.Errorf("%w: %s", biz.ErrObjectStorageAccessDenied, strings.TrimSpace(string(body)))
	default:
		return false, formatQiniuHTTPError(resp.StatusCode, body)
	}
}

// probeRoundTrip verifies the full upload -> bound CDN signed download -> delete
// path using a unique probe object so misconfigured upload endpoints or unbound
// download domains fail fast during Test instead of silently breaking runtime reads.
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

	rc, err := b.Open(ctx, probeKey)
	if err != nil {
		return classifyQiniuProbeErr("download", err)
	}
	got, rerr := io.ReadAll(io.LimitReader(rc, int64(len(payload))+1))
	_ = rc.Close()
	if rerr != nil {
		return mapQiniuTestNetErr(rerr)
	}
	if !bytes.Equal(got, payload) {
		return fmt.Errorf("%w: download domain returned unexpected probe payload", biz.ErrObjectStorageInvalidConfig)
	}

	if err := b.Delete(ctx, probeKey); err != nil {
		return classifyQiniuProbeErr("delete", err)
	}
	deleted = true
	return nil
}

func classifyQiniuProbeErr(stage string, err error) error {
	if errors.Is(err, biz.ErrObjectNotFound) {
		return fmt.Errorf("%w: %s probe returned not found; verify download domain is bound to this bucket", biz.ErrObjectStorageInvalidConfig, stage)
	}
	var httpErr *qiniuHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.status {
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

func readQiniuHTTPError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return formatQiniuHTTPError(resp.StatusCode, body)
}

func formatQiniuHTTPError(status int, body []byte) error {
	return &qiniuHTTPError{
		status: status,
		msg:    strings.TrimSpace(string(body)),
	}
}
