package data

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	localMediaSigVersion = "v1"
	localMediaReadOp     = "READ"
	localMediaURLPrefix  = "/media/"
)

var errLocalNotRegularFile = errors.New("data: local storage target is not a regular file")

// LocalStorageOptions configures the local filesystem storage backend.
// LocalDir must come from conf.Data.Storage.LocalDir (never hardcoded).
type LocalStorageOptions struct {
	LocalDir      string
	SigningKey    []byte
	Settings      biz.SettingRepo
	publicBaseURL func(context.Context) (string, error)
}

type localBackend struct {
	rootDir        string
	publicEndpoint string
	publicRead     bool
	signingKey     []byte
	settings       biz.SettingRepo
	publicBaseURL  func(context.Context) (string, error)
	now            func() time.Time
}

func buildFilesystemBackend(cfg biz.ObjectStorageConfig, opts LocalStorageOptions) (*localBackend, error) {
	rawDir := strings.TrimSpace(opts.LocalDir)
	if rawDir == "" {
		return nil, fmt.Errorf("data: local filesystem storage requires data.storage.local_dir")
	}
	absDir, err := filepath.Abs(rawDir)
	if err != nil {
		return nil, fmt.Errorf("data: resolve local_dir %q: %w", rawDir, err)
	}
	if strings.TrimSpace(cfg.KeyPrefix) != "" {
		return nil, fmt.Errorf("data: local filesystem storage does not support key_prefix")
	}
	var pubEndpoint string
	if rawPub := strings.TrimSpace(cfg.PublicEndpoint); rawPub != "" {
		u, err := parseStorageEndpointURL(rawPub)
		if err != nil {
			return nil, err
		}
		pubEndpoint = strings.ToLower(u.Scheme) + "://" + u.Host
	}
	var keyCopy []byte
	if len(opts.SigningKey) > 0 {
		keyCopy = append([]byte(nil), opts.SigningKey...)
	}
	return &localBackend{
		rootDir:        absDir,
		publicEndpoint: pubEndpoint,
		publicRead:     cfg.PublicRead,
		signingKey:     keyCopy,
		settings:       opts.Settings,
		publicBaseURL:  opts.publicBaseURL,
		now:            time.Now,
	}, nil
}

func (b *localBackend) validateKey(key string) (string, []string, error) {
	segs, err := biz.ValidateLocalPathSegments(key, false)
	if err != nil {
		return "", nil, fmt.Errorf("data: invalid object key %q: %w", key, err)
	}
	return key, segs, nil
}

func (b *localBackend) isPublicReadKey(key string) bool {
	if !b.publicRead {
		return false
	}
	return biz.IsPublicClipObjectKey(key)
}

func (b *localBackend) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (*biz.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	logicalKey, segs, err := b.validateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.rootDir, 0o750); err != nil {
		return nil, fmt.Errorf("data: create local storage root: %w", err)
	}

	staged, err := openLocalStagedFile(b.rootDir, "put", os.O_WRONLY)
	if err != nil {
		return nil, fmt.Errorf("data: create local staging file: %w", err)
	}
	defer staged.Cleanup()

	var (
		buf     = make([]byte, 32*1024)
		written int64
		sniff   []byte
	)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if size >= 0 && written+int64(n) > size {
				return nil, fmt.Errorf("data: local put %q exceeded declared size %d", logicalKey, size)
			}
			if len(sniff) < 512 {
				need := 512 - len(sniff)
				if need > len(chunk) {
					need = len(chunk)
				}
				sniff = append(sniff, chunk[:need]...)
			}
			if _, werr := staged.File.Write(chunk); werr != nil {
				return nil, fmt.Errorf("data: write local staging file: %w", werr)
			}
			written += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, fmt.Errorf("data: read object body for %q: %w", logicalKey, rerr)
		}
	}
	if size >= 0 && written != size {
		return nil, fmt.Errorf("data: local put %q size mismatch: wrote %d bytes, declared %d", logicalKey, written, size)
	}
	if err := staged.File.Sync(); err != nil {
		return nil, fmt.Errorf("data: sync local staging file: %w", err)
	}
	fi, err := staged.Commit(segs)
	if err != nil {
		return nil, fmt.Errorf("data: commit local object %q: %w", logicalKey, err)
	}
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = detectLocalContentType(logicalKey, sniff)
	}
	return &biz.ObjectInfo{
		Key:          logicalKey,
		Size:         written,
		ContentType:  ct,
		ETag:         localFileETag(fi),
		LastModified: fi.ModTime().UTC(),
	}, nil
}

func (b *localBackend) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, segs, err := b.validateKey(key)
	if err != nil {
		return nil, err
	}
	f, _, err := openLocalRegularFile(b.rootDir, segs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, biz.ErrObjectNotFound
		}
		return nil, err
	}
	return f, nil
}

func (b *localBackend) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	logicalKey, segs, err := b.validateKey(key)
	if err != nil {
		return nil, err
	}
	f, fi, err := openLocalRegularFile(b.rootDir, segs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, biz.ErrObjectNotFound
		}
		return nil, err
	}
	defer f.Close()

	ct := detectLocalContentTypeFromFile(logicalKey, f)
	return &biz.ObjectInfo{
		Key:          logicalKey,
		Size:         fi.Size(),
		ContentType:  ct,
		ETag:         localFileETag(fi),
		LastModified: fi.ModTime().UTC(),
	}, nil
}

func (b *localBackend) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, segs, err := b.validateKey(key)
	if err != nil {
		return err
	}
	return deleteLocalRegularFile(b.rootDir, segs)
}

func (b *localBackend) Test(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := os.MkdirAll(b.rootDir, 0o750); err != nil {
		return false, fmt.Errorf("%w: create local storage dir: %v", biz.ErrObjectStorageAccessDenied, err)
	}

	staged, err := openLocalStagedFile(b.rootDir, "probe", os.O_RDWR)
	if err != nil {
		return false, fmt.Errorf("%w: create probe file: %v", biz.ErrObjectStorageAccessDenied, err)
	}
	defer staged.Cleanup()

	payload := make([]byte, 32)
	if _, err := rand.Read(payload); err != nil {
		return false, fmt.Errorf("data: generate local storage probe payload: %w", err)
	}
	if _, err := staged.File.Write(payload); err != nil {
		return false, fmt.Errorf("%w: write probe file: %v", biz.ErrObjectStorageAccessDenied, err)
	}
	if err := staged.File.Sync(); err != nil {
		return false, fmt.Errorf("data: sync local storage probe: %w", err)
	}
	if _, err := staged.File.Seek(0, io.SeekStart); err != nil {
		return false, fmt.Errorf("data: seek local storage probe: %w", err)
	}
	got, err := io.ReadAll(io.LimitReader(staged.File, int64(len(payload))+1))
	if err != nil {
		return false, fmt.Errorf("data: read local storage probe: %w", err)
	}
	if !bytes.Equal(got, payload) {
		return false, fmt.Errorf("data: local storage probe content mismatch")
	}
	return true, nil
}

func (b *localBackend) resolveBaseURL(ctx context.Context) string {
	// 1. Validated storage.PublicEndpoint.
	if b.publicEndpoint != "" {
		return b.publicEndpoint
	}
	// 2. Operator-explicit AuthSettings.PublicBaseURL (never built-in localhost:5173).
	if b.publicBaseURL != nil {
		if base, err := b.publicBaseURL(ctx); err == nil && base != "" {
			return base
		}
	} else if b.settings != nil {
		if base, err := biz.LoadExplicitPublicBaseURL(ctx, b.settings); err == nil && base != "" {
			return base
		}
	}
	// 3. Verified Origin from synchronous HTTP request context (set by requestOriginFilter).
	if origin := biz.RequestOrigin(ctx); origin != "" {
		return origin
	}
	// 4. Async / no request context fallback: same-origin relative path.
	return ""
}

func (b *localBackend) PresignGet(ctx context.Context, key string, ttl time.Duration, filename string) (string, error) {
	if ttl <= 0 || ttl > maxPresignTTL {
		return "", fmt.Errorf("presign ttl must be in (0, %s]", maxPresignTTL)
	}
	logicalKey, segs, err := b.validateKey(key)
	if err != nil {
		return "", err
	}
	escapedSegs := make([]string, len(segs))
	for i, seg := range segs {
		escapedSegs[i] = url.PathEscape(seg)
	}
	baseURL := b.resolveBaseURL(ctx)
	mediaPath := baseURL + localMediaURLPrefix + strings.Join(escapedSegs, "/")

	if b.publicRead && biz.IsPublicClipObjectKey(logicalKey) {
		return mediaPath, nil
	}

	if len(b.signingKey) == 0 {
		return "", fmt.Errorf("data: local media signing key is not configured")
	}
	cleanName := biz.SanitizeMediaFilename(filename)
	exp := b.now().UTC().Add(ttl).Unix()
	sig := signLocalMedia(b.signingKey, logicalKey, exp, cleanName)
	q := url.Values{}
	q.Set("exp", strconv.FormatInt(exp, 10))
	if cleanName != "" {
		q.Set("filename", cleanName)
	}
	q.Set("sig", sig)
	return mediaPath + "?" + q.Encode(), nil
}

func (b *localBackend) openMedia(ctx context.Context, req biz.LocalMediaRequest) (*biz.LocalMediaFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	logicalKey, segs, err := b.validateKey(req.Key)
	if err != nil {
		return nil, biz.ErrMediaForbidden
	}

	var (
		filename  string
		isPublic  bool
		expiresAt time.Time
	)
	if !req.HasExp && !req.HasSig {
		if !b.publicRead || !biz.IsPublicClipObjectKey(logicalKey) {
			return nil, biz.ErrMediaForbidden
		}
		isPublic = true
	} else {
		if !req.HasExp || !req.HasSig || req.Exp == "" || req.Sig == "" || len(b.signingKey) == 0 {
			return nil, biz.ErrMediaForbidden
		}
		expUnix, err := strconv.ParseInt(req.Exp, 10, 64)
		if err != nil || expUnix <= 0 || strconv.FormatInt(expUnix, 10) != req.Exp {
			return nil, biz.ErrMediaForbidden
		}
		if b.now().UTC().Unix() >= expUnix {
			return nil, biz.ErrMediaForbidden
		}
		if req.HasName {
			if req.Filename == "" || req.Filename != biz.SanitizeMediaFilename(req.Filename) {
				return nil, biz.ErrMediaForbidden
			}
			filename = req.Filename
		}
		expected := signLocalMedia(b.signingKey, logicalKey, expUnix, filename)
		if !hmac.Equal([]byte(req.Sig), []byte(expected)) {
			return nil, biz.ErrMediaForbidden
		}
		expiresAt = time.Unix(expUnix, 0).UTC()
	}

	f, fi, err := openLocalRegularFile(b.rootDir, segs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, biz.ErrObjectNotFound
		}
		if errors.Is(err, errLocalNotRegularFile) {
			return nil, biz.ErrMediaForbidden
		}
		return nil, err
	}

	ct := detectLocalContentTypeFromFile(logicalKey, f)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &biz.LocalMediaFile{
		Content: f,
		Info: &biz.ObjectInfo{
			Key:          logicalKey,
			Size:         fi.Size(),
			ContentType:  ct,
			ETag:         localFileETag(fi),
			LastModified: fi.ModTime().UTC(),
		},
		Filename:  filename,
		Public:    isPublic,
		ExpiresAt: expiresAt,
	}, nil
}

func signLocalMedia(secret []byte, logicalKey string, expUnix int64, cleanFilename string) string {
	mac := hmac.New(sha256.New, secret)
	writeLenPrefixed(mac, localMediaSigVersion)
	writeLenPrefixed(mac, localMediaReadOp)
	writeLenPrefixed(mac, logicalKey)
	writeLenPrefixed(mac, strconv.FormatInt(expUnix, 10))
	writeLenPrefixed(mac, cleanFilename)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func writeLenPrefixed(w io.Writer, s string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = w.Write(lenBuf[:])
	_, _ = io.WriteString(w, s)
}

func localFileETag(fi os.FileInfo) string {
	return fmt.Sprintf("%x-%x", fi.Size(), fi.ModTime().UTC().UnixNano())
}

var builtinMediaExtTypes = map[string]string{
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".ogg":  "audio/ogg",
	".flac": "audio/flac",
	".mid":  "audio/midi",
	".midi": "audio/midi",
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".avif": "image/avif",
	".json": "application/json",
	".txt":  "text/plain; charset=utf-8",
}

func detectLocalContentType(key string, header []byte) string {
	ext := strings.ToLower(path.Ext(key))
	if ct, ok := builtinMediaExtTypes[ext]; ok {
		return ct
	}
	if ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if len(header) > 0 {
		if ct := detectMagicMediaType(header); ct != "" {
			return ct
		}
		return http.DetectContentType(header)
	}
	return "application/octet-stream"
}

func detectLocalContentTypeFromFile(key string, f *os.File) string {
	ext := strings.ToLower(path.Ext(key))
	if ct, ok := builtinMediaExtTypes[ext]; ok {
		return ct
	}
	if ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	var buf [512]byte
	n, _ := f.Read(buf[:])
	return detectLocalContentType(key, buf[:n])
}

func detectMagicMediaType(header []byte) string {
	switch {
	case len(header) >= 3 && bytes.Equal(header[:3], []byte("ID3")):
		return "audio/mpeg"
	case len(header) >= 2 && header[0] == 0xff && (header[1]&0xe0) == 0xe0:
		return "audio/mpeg"
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WAVE")):
		return "audio/wav"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("fLaC")):
		return "audio/flac"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("OggS")):
		return "audio/ogg"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("MThd")):
		return "audio/midi"
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		brand := string(header[8:12])
		if brand == "M4A " || brand == "M4B " {
			return "audio/mp4"
		}
		return "video/mp4"
	}
	return ""
}
