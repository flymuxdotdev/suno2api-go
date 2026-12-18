package service

import (
	"errors"
	"mime"
	stdhttp "net/http"
	"net/url"
	"path"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
)

const mediaCSP = "default-src 'none'; frame-ancestors 'none'; sandbox"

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
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("Content-Security-Policy", mediaCSP)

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

	req, emptyKey := parseMediaHTTPRequest(r)
	if emptyKey {
		hdr.Set("Cache-Control", "no-store")
		stdhttp.Error(w, "Not found", stdhttp.StatusNotFound)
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

	ct, forceAttachment := resolveMediaContentType(file.Info.Key, file.Info.ContentType)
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

	hdr.Set("Cache-Control", "private, no-store")
	if etag := strings.Trim(file.Info.ETag, `"`); etag != "" {
		hdr.Set("ETag", `"`+etag+`"`)
	}

	stdhttp.ServeContent(&mediaNoStoreWriter{ResponseWriter: w}, r, "", file.Info.LastModified, file.Content)
}

// mediaNoStoreWriter preserves Cache-Control: private, no-store across
// net/http.ServeContent error paths (such as 416 Range Not Satisfiable, where
// http.Error strips Cache-Control).
type mediaNoStoreWriter struct {
	stdhttp.ResponseWriter
	wroteHeader bool
}

func (w *mediaNoStoreWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", "private, no-store")
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *mediaNoStoreWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(stdhttp.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *mediaNoStoreWriter) Unwrap() stdhttp.ResponseWriter {
	return w.ResponseWriter
}

func parseMediaHTTPRequest(r *stdhttp.Request) (req biz.LocalMediaRequest, emptyKey bool) {
	rawPath := rawRequestPath(r)
	if rawPath == "/media" || rawPath == "/media/" {
		return biz.LocalMediaRequest{}, true
	}
	key, ok := parseCanonicalMediaKey(rawPath, r.URL.Path)
	if !ok {
		return biz.LocalMediaRequest{Invalid: true}, false
	}
	req.Key = key
	if !parseStrictMediaQuery(r.URL.RawQuery, &req) {
		req.Invalid = true
	}
	return req, false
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
		upperSeg, ok := normalizePercentHexUpper(rawSeg)
		if !ok {
			return "", false
		}
		decoded, err := url.PathUnescape(rawSeg)
		if err != nil {
			return "", false
		}
		if url.PathEscape(decoded) != upperSeg {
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

func normalizePercentHexUpper(s string) (string, bool) {
	if !strings.ContainsRune(s, '%') {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		h1, ok1 := upperHexByte(s[i+1])
		h2, ok2 := upperHexByte(s[i+2])
		if !ok1 || !ok2 {
			return "", false
		}
		b.WriteByte('%')
		b.WriteByte(h1)
		b.WriteByte(h2)
		i += 2
	}
	return b.String(), true
}

func upperHexByte(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c, true
	case c >= 'A' && c <= 'F':
		return c, true
	case c >= 'a' && c <= 'f':
		return c - ('a' - 'A'), true
	default:
		return 0, false
	}
}

func parseStrictMediaQuery(rawQuery string, out *biz.LocalMediaRequest) bool {
	if rawQuery == "" {
		return true
	}
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" || strings.ContainsRune(pair, ';') {
			return false
		}
		rawK, rawV, hasEq := strings.Cut(pair, "=")
		if !hasEq {
			return false
		}
		k, err := url.QueryUnescape(rawK)
		if err != nil {
			return false
		}
		v, err := url.QueryUnescape(rawV)
		if err != nil {
			return false
		}
		switch k {
		case "exp":
			if out.HasExp {
				return false
			}
			out.HasExp = true
			out.Exp = v
		case "sig":
			if out.HasSig {
				return false
			}
			out.HasSig = true
			out.Sig = v
		case "filename":
			if out.HasName {
				return false
			}
			out.HasName = true
			out.Filename = v
		default:
			return false
		}
	}
	return true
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

var unsafeActiveExtensions = map[string]bool{
	".html":  true,
	".htm":   true,
	".xhtml": true,
	".svg":   true,
	".svgz":  true,
	".js":    true,
	".mjs":   true,
	".cjs":   true,
	".xml":   true,
	".xsl":   true,
	".xslt":  true,
	".swf":   true,
	".pdf":   true,
}

func resolveMediaContentType(key, detected string) (contentType string, forceAttachment bool) {
	ext := strings.ToLower(path.Ext(key))
	if unsafeActiveExtensions[ext] {
		return "application/octet-stream", true
	}
	mediaType, _, err := mime.ParseMediaType(detected)
	if err == nil {
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if safeInlineMediaTypes[mediaType] {
			return mediaType, false
		}
	}
	return "application/octet-stream", true
}
