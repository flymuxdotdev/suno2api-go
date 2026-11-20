package service

import (
	"encoding/json"
	"io"
	stdhttp "net/http"
	"strings"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"

	"github.com/google/uuid"
)

const maxGatewayRequestBodyBytes = 32 << 20 // 32 MiB for audio uploads

// SunoGatewayService serves the /v0/ Suno-compatible data-plane HTTP API.
// It implements http.Handler directly so it bypasses /api/'s protojson codec,
// session-cookie Authenticator, and CSRF guard.
type SunoGatewayService struct {
	uc  *biz.SunoGatewayUsecase
	ips *clientip.Resolver
}

// NewSunoGatewayService creates a SunoGatewayService.
func NewSunoGatewayService(uc *biz.SunoGatewayUsecase, ips *clientip.Resolver) *SunoGatewayService {
	return &SunoGatewayService{uc: uc, ips: ips}
}

func (s *SunoGatewayService) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" || len(reqID) > 64 {
		reqID = uuid.NewString()
	}

	var body []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, maxGatewayRequestBodyBytes+1)
		b, err := io.ReadAll(limited)
		if err != nil {
			writeV0Error(w, reqID, stdhttp.StatusBadRequest, "bad_request", "Failed to read request body")
			return
		}
		if len(b) > maxGatewayRequestBodyBytes {
			writeV0Error(w, reqID, stdhttp.StatusRequestEntityTooLarge, "payload_too_large", "Request body exceeds maximum allowed size")
			return
		}
		body = b
	}

	var clientIP string
	if s.ips != nil {
		clientIP = s.ips.IP(r)
	}

	resp := s.uc.Handle(r.Context(), biz.SunoGatewayRequest{
		RequestID:   reqID,
		Method:      r.Method,
		Path:        r.URL.Path,
		RawQuery:    r.URL.RawQuery,
		ContentType: r.Header.Get("Content-Type"),
		Body:        body,
		BearerToken: extractBearerToken(r.Header.Get("Authorization")),
		ClientIP:    clientIP,
		UserAgent:   r.UserAgent(),
	})

	if resp.RequestID != "" {
		w.Header().Set("X-Request-Id", resp.RequestID)
	}
	if resp.ContentType != "" {
		w.Header().Set("Content-Type", resp.ContentType)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(resp.Body)
}

func extractBearerToken(header string) string {
	header = strings.TrimSpace(header)
	if len(header) < 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

func writeV0Error(w stdhttp.ResponseWriter, reqID string, status int, code, msg string) {
	w.Header().Set("X-Request-Id", reqID)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}
