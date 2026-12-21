package service

import (
	"errors"
	"mime"
	stdhttp "net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	mediaPublicCacheMaxAge  = 86400
	mediaPrivateCacheMaxCap = 3600
)

// MediaService serves local filesystem media objects at /media/* after
// verifying HMAC signatures or the clips/ public-read whitelist.
type MediaService struct {
	reader biz.LocalMediaReader
}

// NewMediaService constructs the static /media/* HTTP handler.
func NewMediaService(reader biz.LocalMediaReader) *MediaService {
	return &MediaService{reader: reader}
}

func (s *MediaService) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	hdr := w.Header()

	if r.Method != stdhttp.MethodGet && r.Method != stdhttp.MethodHead {
		hdr.Set("Allow", "GET, HEAD")
		hdr.Set("Cache-Control", "no-store")
		stdhttp.Error(w, "Method not allowed", stdhttp.StatusMethodNotAllowed)
		return
	}
	if s == nil || s.reader == nil {
		hdr.Set("Cache-Control", "no-store")
		stdhttp.Error(w, "Not found", stdhttp.StatusNotFound)
		return
	}

	req, status := parseMediaHTTPRequest(r)
	if status != 0 {
		hdr.Set("Cache-Control", "no-store")
		stdhttp.Error(w, stdhttp.StatusText(status), status)
		return
	}

	file, err := s.reader.OpenLocalMedia(r.Context(), req)
	if err != nil {
		hdr.Set("Cache-Control", "no-store")
		switch {
		case errors.Is(err, biz.ErrMediaUnavailable), errors.Is(err, biz.ErrObjectNotFound):
			stdhttp.Error(w, "Not found", stdhttp.StatusNotFound)
		case errors.Is(err, biz.ErrMediaForbidden):
			stdhttp.Error(w, "Forbidden", stdhttp.StatusForbidden)
		default:
			// Never log query strings or signatures.
			log.Error("serve local media failed", "method", r.Method, "key", req.Key, "err", err)
			stdhttp.Error(w, "Internal server error", stdhttp.StatusInternalServerError)
		}
		return
	}
	defer file.Content.Close()

	ct, forceAttachment := resolveMediaContentType(file.Info.ContentType)
	hdr.Set("Content-Type", ct)
	cleanFilename := biz.SanitizeMediaFilename(file.Filename)
	if forceAttachment {
		if cleanFilename != "" {
			if disp := mime.FormatMediaType("attachment", map[string]string{"filename": cleanFilename}); disp != "" {
				hdr.Set("Content-Disposition", disp)
			} else {
				hdr.Set("Content-Disposition", "attachment")
			}
		} else {
			hdr.Set("Content-Disposition", "attachment")
		}
	} else if cleanFilename != "" {
		if disp := mime.FormatMediaType("attachment", map[string]string{"filename": cleanFilename}); disp != "" {
			hdr.Set("Content-Disposition", disp)
		}
	}

	if file.Public {
		hdr.Set("Cache-Control", "public, max-age="+strconv.Itoa(mediaPublicCacheMaxAge))
	} else {
		maxAge := 0
		if !file.ExpiresAt.IsZero() {
			if rem := int(time.Until(file.ExpiresAt).Seconds()); rem > 0 {
				maxAge = min(rem, mediaPrivateCacheMaxCap)
			}
		}
		hdr.Set("Cache-Control", "private, max-age="+strconv.Itoa(maxAge))
	}

	if etag := strings.Trim(file.Info.ETag, `"`); etag != "" {
		hdr.Set("ETag", `"`+etag+`"`)
	}

	stdhttp.ServeContent(w, r, "", file.Info.LastModified, file.Content)
}

func parseMediaHTTPRequest(r *stdhttp.Request) (req biz.LocalMediaRequest, status int) {
	rawPath := rawRequestPath(r)
	if rawPath == "/media" || rawPath == "/media/" {
		return biz.LocalMediaRequest{}, stdhttp.StatusNotFound
	}
	key, ok := parseCanonicalMediaKey(rawPath, r.URL.Path)
	if !ok {
		return biz.LocalMediaRequest{}, stdhttp.StatusBadRequest
	}
	req.Key = key
	if qStatus := parseMediaQuery(r.URL.RawQuery, &req); qStatus != 0 {
		return biz.LocalMediaRequest{}, qStatus
	}
	return req, 0
}

func rawRequestPath(r *stdhttp.Request) string {
	if r.RequestURI != "" && strings.HasPrefix(r.RequestURI, "/") {
		p := r.RequestURI
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		return p
	}
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}
	return r.URL.Path
}

func parseCanonicalMediaKey(rawPath, decodedPath string) (string, bool) {
	if !strings.HasPrefix(rawPath, "/media/") {
		return "", false
	}
	rawKey := rawPath[len("/media/"):]
	if rawKey == "" {
		return "", false
	}
	lowerRaw := strings.ToLower(rawKey)
	if strings.ContainsAny(rawKey, "\\\x00") ||
		strings.Contains(lowerRaw, "%2f") ||
		strings.Contains(lowerRaw, "%5c") ||
		strings.Contains(lowerRaw, "%00") {
		return "", false
	}
	rawSegs := strings.Split(rawKey, "/")
	decodedSegs := make([]string, len(rawSegs))
	for i, rawSeg := range rawSegs {
		if rawSeg == "" {
			return "", false
		}
		decoded, err := url.PathUnescape(rawSeg)
		if err != nil {
			return "", false
		}
		decodedSegs[i] = decoded
	}
	logicalKey := strings.Join(decodedSegs, "/")
	if _, err := biz.ValidateLocalPathSegments(logicalKey, false); err != nil {
		return "", false
	}
	if decodedPath != "/media/"+logicalKey {
		return "", false
	}
	return logicalKey, true
}

func parseMediaQuery(rawQuery string, out *biz.LocalMediaRequest) int {
	if rawQuery == "" {
		return 0
	}
	if strings.ContainsRune(rawQuery, ';') {
		return stdhttp.StatusBadRequest
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return stdhttp.StatusBadRequest
	}
	if len(vals["exp"]) > 1 || len(vals["sig"]) > 1 || len(vals["filename"]) > 1 {
		return stdhttp.StatusForbidden
	}
	if v, ok := vals["exp"]; ok {
		out.HasExp, out.Exp = true, v[0]
	}
	if v, ok := vals["sig"]; ok {
		out.HasSig, out.Sig = true, v[0]
	}
	if v, ok := vals["filename"]; ok {
		out.HasName, out.Filename = true, v[0]
	}
	// Signed/private requests strictly reject unknown or duplicate query
	// parameters. Unsigned requests (public-read candidates) ignore extraneous
	// cache-busting or tracking params such as ?_t=123 or ?v=1.
	if out.HasExp || out.HasSig {
		for k, v := range vals {
			if len(v) != 1 {
				return stdhttp.StatusForbidden
			}
			switch k {
			case "exp", "sig", "filename":
			default:
				return stdhttp.StatusForbidden
			}
		}
	}
	return 0
}

var safeInlineMediaTypes = map[string]bool{
	"audio/mpeg":   true,
	"audio/wav":    true,
	"audio/x-wav":  true,
	"audio/wave":   true,
	"audio/mp4":    true,
	"audio/x-m4a":  true,
	"audio/aac":    true,
	"audio/ogg":    true,
	"audio/flac":   true,
	"audio/webm":   true,
	"audio/midi":   true,
	"audio/x-midi": true,
	"video/mp4":    true,
	"video/webm":   true,
	"video/ogg":    true,
	"image/jpeg":   true,
	"image/png":    true,
	"image/webp":   true,
	"image/gif":    true,
	"image/avif":   true,
}

func resolveMediaContentType(detected string) (contentType string, forceAttachment bool) {
	mediaType, _, err := mime.ParseMediaType(detected)
	if err == nil {
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if safeInlineMediaTypes[mediaType] {
			return mediaType, false
		}
	}
	return "application/octet-stream", true
}
