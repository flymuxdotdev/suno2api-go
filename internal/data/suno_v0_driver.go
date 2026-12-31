package data

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	sunoV0DefaultTimeout    = 120 * time.Second
	sunoV0ConnectTimeout    = 15 * time.Second
	sunoV0ClientPoolCap     = 64
	sunoV0MaxResponseBytes  = 10 << 20  // 10 MiB for JSON responses
	sunoV0MaxMediaBytes     = 100 << 20 // 100 MiB for audio / WAV / cover assets
	sunoV0MediaMaxRedirects = 3
	sunoV0UploadPollEvery   = 2 * time.Second
	sunoV0UploadPollTimeout = 90 * time.Second
	// Nil UUID probed during connectivity check: authenticates the Bearer key
	// against GET /v0/tasks/{nil-uuid} with 0 credits and 0 upstream calls.
	sunoV0ProbeTaskID = "00000000-0000-0000-0000-000000000000"
)

var (
	errV0MediaRedirect = errors.New("v0 media redirect refused")
	bearerTokenPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
)

type sunoV0Driver struct {
	store              biz.ObjectStore
	timeout            time.Duration
	uploadPollEvery    time.Duration
	allowLoopbackMedia bool
	clients            *sunoV0HTTPClientPool
	mediaClients       *sunoV0HTTPClientPool
}

var (
	_ biz.SunoDriver           = (*sunoV0Driver)(nil)
	_ biz.SunoV0Client         = (*sunoV0Driver)(nil)
	_ biz.SunoClipMediaFetcher = (*sunoV0Driver)(nil)
	_ biz.SunoMIDIDriver       = (*sunoV0Driver)(nil)
	_ biz.SunoWAVDriver        = (*sunoV0Driver)(nil)
)

// NewSunoV0Client returns a biz.SunoV0Client for lightweight connectivity checks
// during account import, update, and verification.
func NewSunoV0Client() biz.SunoV0Client {
	return newSunoV0Driver(nil)
}

func newSunoV0Driver(store biz.ObjectStore) *sunoV0Driver {
	return &sunoV0Driver{
		store:           store,
		timeout:         sunoV0DefaultTimeout,
		uploadPollEvery: sunoV0UploadPollEvery,
		clients:         newSunoV0HTTPClientPool(sunoV0ClientPoolCap, false, false),
		mediaClients:    newSunoV0HTTPClientPool(sunoV0ClientPoolCap, true, false),
	}
}

func (d *sunoV0Driver) AuthType() string {
	return biz.SunoAuthTypeV0
}

func (d *sunoV0Driver) Supports(cap biz.SunoCapability) bool {
	switch cap {
	case biz.SunoCapAudio, biz.SunoCapUpload, biz.SunoCapSounds, biz.SunoCapSpeech:
		return true
	default:
		return false
	}
}

func (d *sunoV0Driver) mediaClientFor(chain biz.ProxyChain, timeout time.Duration, allowedOrigin string) (*http.Client, error) {
	if timeout <= 0 {
		timeout = d.timeout
	}
	if d.mediaClients == nil || d.mediaClients.allowLoopback != d.allowLoopbackMedia {
		d.mediaClients = newSunoV0HTTPClientPool(sunoV0ClientPoolCap, true, d.allowLoopbackMedia)
	}
	return d.mediaClients.get(chain, timeout, allowedOrigin)
}

func (d *sunoV0Driver) clientFor(chain biz.ProxyChain, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = d.timeout
	}
	return d.clients.get(chain, timeout, "")
}

// CheckConnectivity verifies reachability and Bearer API key validity against
// a /v0 upstream using GET {base_url}/v0/tasks/00000000-0000-0000-0000-000000000000
// (0 credits, never touches Clerk/OAuth or Studio billing).
func (d *sunoV0Driver) CheckConnectivity(ctx context.Context, proxyChain biz.ProxyChain, baseURL, apiKey string) (*biz.SunoV0ConnectivityResult, error) {
	normalized, err := biz.NormalizeV0BaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return &biz.SunoV0ConnectivityResult{
			OK:         false,
			StatusCode: http.StatusUnauthorized,
			Message:    "API key is required",
		}, nil
	}

	client, err := d.clientFor(proxyChain, sunoV0ConnectTimeout)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy client: %w", err)
	}

	targetURL := normalized + "/v0/tasks/" + sunoV0ProbeTaskID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	started := time.Now()
	resp, err := client.Do(req)
	latencyMs := time.Since(started).Milliseconds()
	if err != nil {
		return &biz.SunoV0ConnectivityResult{
			OK:        false,
			LatencyMs: latencyMs,
			Message:   redactV0Secret(fmt.Sprintf("Unable to reach upstream %s: %v", normalized, err), apiKey),
		}, nil
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	ct := resp.Header.Get("Content-Type")

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return &biz.SunoV0ConnectivityResult{
			OK:         false,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    "Upstream rejected the API key (401 Unauthorized)",
		}, nil
	case resp.StatusCode == http.StatusForbidden:
		return &biz.SunoV0ConnectivityResult{
			OK:         false,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    "API key does not have access (403 Forbidden)",
		}, nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		if (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusPermanentRedirect) &&
			isSameHostHTTPToHTTPSRedirect(targetURL, resp.Header.Get("Location")) {
			return &biz.SunoV0ConnectivityResult{
				OK:         false,
				StatusCode: resp.StatusCode,
				LatencyMs:  latencyMs,
				Message:    "Upstream redirects HTTP to HTTPS; please use https:// in Base URL",
			}, nil
		}
		return &biz.SunoV0ConnectivityResult{
			OK:         false,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    fmt.Sprintf("Upstream redirected (HTTP %d); verify the exact Base URL", resp.StatusCode),
		}, nil
	case resp.StatusCode == http.StatusNotFound:
		// Standard /v0 gateways authenticate Bearer first, then return JSON 404
		// {"code":"not_found","error":"..."} for the probe task UUID. Reject
		// HTML or unrelated JSON without not_found semantics.
		if !isV0JSONContentType(ct) || !isValidV0NotFoundJSON(body) {
			return &biz.SunoV0ConnectivityResult{
				OK:         false,
				StatusCode: resp.StatusCode,
				LatencyMs:  latencyMs,
				Message:    fmt.Sprintf("Endpoint %s/v0/tasks/… did not return a /v0 not_found JSON response (404); verify Base URL", normalized),
			}, nil
		}
		return &biz.SunoV0ConnectivityResult{
			OK:         true,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    fmt.Sprintf("Connected to %s (%dms)", normalized, latencyMs),
		}, nil
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if !isV0JSONContentType(ct) || !isValidV0TaskJSON(body) {
			return &biz.SunoV0ConnectivityResult{
				OK:         false,
				StatusCode: resp.StatusCode,
				LatencyMs:  latencyMs,
				Message:    fmt.Sprintf("Endpoint %s/v0/tasks/… returned unexpected non-/v0 HTTP %d response; verify Base URL", normalized, resp.StatusCode),
			}, nil
		}
		return &biz.SunoV0ConnectivityResult{
			OK:         true,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    fmt.Sprintf("Connected to %s (%dms)", normalized, latencyMs),
		}, nil
	default:
		return &biz.SunoV0ConnectivityResult{
			OK:         false,
			StatusCode: resp.StatusCode,
			LatencyMs:  latencyMs,
			Message:    extractV0ConnectivityError(resp.StatusCode, body, apiKey, fmt.Sprintf("Upstream returned HTTP %d", resp.StatusCode)),
		}, nil
	}
}

// FetchModels discovers live upstream models from a /v0/models or OpenAI-style
// /v1/models endpoint (suno2api-go, FlyMux, sub2api, etc.). It strictly returns
// real upstream models and surfaces explicit errors instead of fabricating
// preset lists when the upstream does not expose /models or returns 0 models.
func (d *sunoV0Driver) FetchModels(ctx context.Context, proxyChain biz.ProxyChain, baseURL, apiKey string) ([]biz.SunoAccountModel, error) {
	endpoints, err := resolveV0ModelEndpoints(baseURL)
	if err != nil {
		return nil, err
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusUnauthorized,
			Code:       "unauthorized",
			Message:    "API key is required",
		}
	}

	client, err := d.clientFor(proxyChain, sunoV0ConnectTimeout)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy client: %w", err)
	}

	lastUnsupportedStatus := http.StatusNotFound
	for _, targetURL := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    redactV0Secret(fmt.Sprintf("Unable to reach upstream %s: %v", targetURL, err), apiKey),
			}
		}
		body, rerr := readHTTPResponseBody(resp.Body, sunoV0MaxResponseBytes)
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    redactV0Secret(fmt.Sprintf("Failed to read upstream response from %s: %v", targetURL, rerr), apiKey),
			}
		}

		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			return nil, &biz.SunoUpstreamError{
				StatusCode: resp.StatusCode,
				Code:       "unauthorized",
				Message:    "Upstream rejected the API key (401 Unauthorized)",
			}
		case resp.StatusCode == http.StatusForbidden:
			return nil, &biz.SunoUpstreamError{
				StatusCode: resp.StatusCode,
				Code:       "forbidden",
				Message:    "API key does not have access (403 Forbidden)",
			}
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			if (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusPermanentRedirect) &&
				isSameHostHTTPToHTTPSRedirect(targetURL, resp.Header.Get("Location")) {
				return nil, &biz.SunoUpstreamError{
					StatusCode: resp.StatusCode,
					Code:       "upstream_error",
					Message:    "Upstream redirects HTTP to HTTPS; please use https:// in Base URL",
				}
			}
			return nil, &biz.SunoUpstreamError{
				StatusCode: resp.StatusCode,
				Code:       "upstream_error",
				Message:    fmt.Sprintf("Upstream redirected (HTTP %d); verify the exact Base URL", resp.StatusCode),
			}
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
			lastUnsupportedStatus = resp.StatusCode
			continue
		case resp.StatusCode < 200 || resp.StatusCode >= 300:
			return nil, &biz.SunoUpstreamError{
				StatusCode: resp.StatusCode,
				Code:       "upstream_error",
				Message:    extractV0ConnectivityError(resp.StatusCode, body, apiKey, fmt.Sprintf("Upstream returned HTTP %d", resp.StatusCode)),
			}
		}

		if isV0HTMLContentType(resp.Header.Get("Content-Type")) {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    "Upstream /models returned non-JSON HTML response",
			}
		}
		models, perr := parseV0ModelsResponse(body)
		if perr != nil {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    redactV0Secret(fmt.Sprintf("Upstream /models returned invalid JSON response: %v", perr), apiKey),
			}
		}
		if len(models) == 0 {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "empty_models",
				Message:    "Upstream returned 0 models; configure models or model mapping manually",
			}
		}
		return models, nil
	}

	return nil, &biz.SunoUpstreamError{
		StatusCode: lastUnsupportedStatus,
		Code:       "models_endpoint_unsupported",
		Message:    `upstream does not expose /v0/models or /v1/models; use "Fill preset models" or configure model mapping manually`,
	}
}

func resolveV0ModelEndpoints(rawBaseURL string) ([]string, error) {
	normalized, err := biz.NormalizeV0BaseURL(rawBaseURL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return nil, biz.Invalid("base_url must be a valid http or https URL")
	}

	lowerPath := strings.ToLower(u.Path)
	if strings.HasSuffix(lowerPath, "/models") {
		return []string{normalized}, nil
	}
	if idx := strings.LastIndex(lowerPath, "/"); idx >= 0 {
		if isNonV0VersionSegment(lowerPath[idx+1:]) {
			return []string{normalized + "/models"}, nil
		}
	}
	return []string{normalized + "/v0/models", normalized + "/v1/models"}, nil
}

// isNonV0VersionSegment matches API version path segments such as "v1",
// "v1beta", "v2", "v3" while excluding "v0".
func isNonV0VersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' || seg == "v0" {
		return false
	}
	if seg[1] < '0' || seg[1] > '9' {
		return false
	}
	for i := 2; i < len(seg); i++ {
		c := seg[i]
		isValid := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || c == '.' || c == '-' || c == '_'
		if !isValid {
			return false
		}
	}
	return true
}

func isV0HTMLContentType(ct string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(ct))
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

func parseV0ModelsResponse(body []byte) ([]biz.SunoAccountModel, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty response body")
	}

	var rawItems []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, err
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		var field json.RawMessage
		var ok bool
		if field, ok = obj["data"]; !ok {
			field, ok = obj["models"]
		}
		if !ok {
			return nil, errors.New(`missing "data" or "models" array`)
		}
		ft := bytes.TrimSpace(field)
		if len(ft) == 0 || bytes.Equal(ft, []byte("null")) {
			return nil, nil
		}
		if err := json.Unmarshal(ft, &rawItems); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("expected JSON object or array")
	}

	out := make([]biz.SunoAccountModel, 0, len(rawItems))
	indexByKey := make(map[string]int, len(rawItems))
	for _, raw := range rawItems {
		rt := bytes.TrimSpace(raw)
		if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
			continue
		}
		var (
			id          string
			mv          string
			label       string
			description string
			isDefault   bool
		)
		switch rt[0] {
		case '"':
			var s string
			if err := json.Unmarshal(rt, &s); err != nil {
				continue
			}
			id = stripV0ModelsPrefix(s)
		case '{':
			var item struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Slug        string `json:"slug"`
				MV          string `json:"mv"`
				DisplayName string `json:"display_name"`
				Label       string `json:"label"`
				Description string `json:"description"`
				IsDefault   bool   `json:"is_default"`
			}
			if err := json.Unmarshal(rt, &item); err != nil {
				continue
			}
			id = stripV0ModelsPrefix(firstNonEmpty(strings.TrimSpace(item.ID), strings.TrimSpace(item.Name), strings.TrimSpace(item.Slug)))
			mv = strings.TrimSpace(item.MV)
			label = firstNonEmpty(strings.TrimSpace(item.DisplayName), strings.TrimSpace(item.Label))
			description = strings.TrimSpace(item.Description)
			isDefault = item.IsDefault
		default:
			continue
		}
		if id == "" {
			continue
		}
		if mv == "" {
			mv = biz.KnownStudioMV(id)
		}
		if label == "" {
			label = id
		}
		key := strings.ToLower(id)
		if idx, exists := indexByKey[key]; exists {
			if out[idx].MV == "" && mv != "" {
				out[idx].MV = mv
			}
			if (out[idx].Label == "" || strings.EqualFold(out[idx].Label, out[idx].Name)) &&
				label != "" && !strings.EqualFold(label, id) {
				out[idx].Label = label
			}
			if out[idx].Description == "" && description != "" {
				out[idx].Description = description
			}
			if isDefault {
				out[idx].IsDefault = true
			}
			continue
		}
		indexByKey[key] = len(out)
		out = append(out, biz.SunoAccountModel{
			Name:        id,
			MV:          mv,
			Label:       label,
			Description: description,
			IsDefault:   isDefault,
		})
	}
	return out, nil
}

func stripV0ModelsPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	const prefix = "models/"
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		s = strings.TrimSpace(s[len(prefix):])
	}
	return s
}

func isV0JSONContentType(ct string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(ct))
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isSameHostHTTPToHTTPSRedirect(origURL, location string) bool {
	if strings.TrimSpace(location) == "" {
		return false
	}
	orig, err1 := url.Parse(origURL)
	loc, err2 := url.Parse(strings.TrimSpace(location))
	if err1 != nil || err2 != nil || orig == nil || loc == nil {
		return false
	}
	loc = orig.ResolveReference(loc)
	return strings.EqualFold(orig.Scheme, "http") &&
		strings.EqualFold(loc.Scheme, "https") &&
		strings.EqualFold(orig.Hostname(), loc.Hostname())
}

func isValidV0NotFoundJSON(body []byte) bool {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return false
	}
	if code, ok := obj["code"].(string); ok {
		lc := strings.ToLower(strings.TrimSpace(code))
		if lc == "not_found" || strings.Contains(lc, "not_found") || strings.Contains(lc, "task") {
			return true
		}
	}
	for _, field := range []string{"error", "message", "detail"} {
		if val, ok := obj[field].(string); ok {
			lv := strings.ToLower(strings.TrimSpace(val))
			if strings.Contains(lv, "not found") ||
				strings.Contains(lv, "not_found") ||
				strings.Contains(lv, "no such") ||
				strings.Contains(lv, "missing") ||
				strings.Contains(lv, "task") {
				return true
			}
		}
	}
	return false
}

func isValidV0TaskJSON(body []byte) bool {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return false
	}
	id, okID := obj["id"].(string)
	status, okStatus := obj["status"].(string)
	return okID && strings.TrimSpace(id) != "" && okStatus && strings.TrimSpace(status) != ""
}

func redactV0Secret(msg, secret string) string {
	if msg == "" {
		return ""
	}
	if secret = strings.TrimSpace(secret); secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return bearerTokenPattern.ReplaceAllString(msg, "Bearer [REDACTED]")
}

func extractV0ConnectivityError(status int, body []byte, apiKey, fallback string) string {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		for _, s := range []string{parsed.Message, parsed.Error, parsed.Detail} {
			if s = strings.TrimSpace(redactV0Secret(s, apiKey)); s != "" {
				return fmt.Sprintf("HTTP %d: %s", status, s)
			}
		}
	}
	return fallback
}

// Forward proxies a /v0/* request directly to the configured v0 upstream
// base_url with Authorization: Bearer <api_key> and the account's proxy chain.
func (d *sunoV0Driver) Forward(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	if in.Account == nil || strings.TrimSpace(in.Account.BaseURL) == "" {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "v0 account is missing base_url"), nil
	}
	baseURL := strings.TrimRight(strings.TrimSpace(in.Account.BaseURL), "/")
	reqPath := strings.TrimSpace(in.Path)
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}
	cleanPath := strings.TrimRight(reqPath, "/")

	if in.Method == http.MethodPost && in.UploadObjectKey != "" {
		switch cleanPath {
		case "/v0/audio/uploads":
			return d.handleUploadAudio(ctx, baseURL, in)
		case "/v0/midi/uploads":
			return d.handleUploadMIDI(ctx, baseURL, in)
		}
	}

	body := rewriteV0ForwardBody(in, cleanPath)
	idemKey := ""
	if in.Method == http.MethodPost {
		idemKey = strings.TrimSpace(in.IdempotencyKey)
	}
	return d.doJSONRequest(ctx, in.ProxyChain, in.Method, baseURL+reqPath, in.RawQuery, in.AccessToken, in.ContentType, idemKey, body)
}

func isV0ModelBearingPath(method, cleanPath string) bool {
	if method != http.MethodPost {
		return false
	}
	switch cleanPath {
	case "/v0/audio", "/v0/audio/mashups":
		return true
	}
	if !strings.HasPrefix(cleanPath, "/v0/audio/") {
		return false
	}
	for _, suffix := range []string{"/covers", "/extensions", "/infill", "/mashups", "/vocals", "/instrumental", "/full-song"} {
		if strings.HasSuffix(cleanPath, suffix) {
			return true
		}
	}
	return false
}

func rewriteV0ForwardBody(in biz.SunoUpstreamRequest, cleanPath string) []byte {
	if len(in.Body) == 0 {
		return in.Body
	}
	resolvedAlias := ""
	if strings.TrimSpace(in.ResolvedModel) != "" {
		resolvedAlias = biz.V0ModelAlias(in.ResolvedModel)
	}
	personaID := strings.TrimSpace(in.PersonaID)
	if resolvedAlias == "" && personaID == "" {
		return in.Body
	}

	var obj map[string]any
	if json.Unmarshal(in.Body, &obj) != nil || obj == nil {
		return in.Body
	}
	changed := false
	if resolvedAlias != "" {
		if _, hasModel := obj["model"]; hasModel || isV0ModelBearingPath(in.Method, cleanPath) || (in.Account != nil && len(in.Account.ModelMapping) > 0) {
			obj["model"] = resolvedAlias
			changed = true
		}
	}
	if personaID != "" {
		obj["voice_id"] = personaID
		changed = true
	}
	if !changed {
		return in.Body
	}
	rewritten, err := json.Marshal(obj)
	if err != nil {
		return in.Body
	}
	return rewritten
}

func (d *sunoV0Driver) doJSONRequest(
	ctx context.Context,
	proxyChain biz.ProxyChain,
	method, targetURL, rawQuery, bearer, contentType, idempotencyKey string,
	body []byte,
) (*biz.SunoUpstreamResponse, error) {
	client, err := d.clientFor(proxyChain, d.timeout)
	if err != nil {
		return nil, err
	}
	if rawQuery != "" {
		targetURL += "?" + rawQuery
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		ct := strings.TrimSpace(contentType)
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, wrapV0TransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, rerr := readHTTPResponseBody(resp.Body, sunoV0MaxResponseBytes)
	if rerr != nil {
		return nil, rerr
	}

	if resp.StatusCode == http.StatusUnauthorized {
		return v0DriverError(http.StatusUnauthorized, "unauthorized", "Upstream rejected the API key (401 Unauthorized)"), nil
	}
	if bearer != "" && (resp.StatusCode >= 400 || bytes.Contains(raw, []byte(bearer))) {
		raw = sanitizeV0ErrorBody(raw, bearer)
	}

	out := &biz.SunoUpstreamResponse{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        raw,
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		out.RetryAfter = parseStdRateLimitRetryAfter(resp.Header, time.Now())
	}
	return out, nil
}

func sanitizeV0ErrorBody(raw []byte, secret string) []byte {
	if len(raw) == 0 {
		return raw
	}
	redacted := redactV0Secret(string(raw), secret)
	return []byte(redacted)
}

// uploadFileToV0 streams a locally stored object from biz.ObjectStore to the
// upstream /v0/files multipart endpoint and returns the remote file_id.
func (d *sunoV0Driver) uploadFileToV0(
	ctx context.Context,
	baseURL string,
	in biz.SunoUpstreamRequest,
	filename string,
) (string, *biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return "", v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured"), nil
	}
	rc, err := d.store.Open(ctx, in.UploadObjectKey)
	if err != nil {
		if errors.Is(err, biz.ErrObjectNotFound) {
			return "", v0DriverError(http.StatusNotFound, "file_not_found", "Uploaded file is no longer available"), nil
		}
		return "", v0DriverError(http.StatusServiceUnavailable, "storage_error", "Failed to read local file for upstream upload"), nil
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer func() { _ = rc.Close() }()
		part, perr := mw.CreateFormFile("file", filename)
		if perr != nil {
			_ = pw.CloseWithError(perr)
			return
		}
		if _, cerr := io.Copy(part, rc); cerr != nil {
			_ = pw.CloseWithError(cerr)
			return
		}
		if cerr := mw.Close(); cerr != nil {
			_ = pw.CloseWithError(cerr)
			return
		}
		_ = pw.Close()
	}()

	client, err := d.clientFor(in.ProxyChain, d.timeout)
	if err != nil {
		_ = pr.Close()
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v0/files", pr)
	if err != nil {
		_ = pr.Close()
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+in.AccessToken)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", nil, wrapV0TransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, rerr := readHTTPResponseBody(resp.Body, sunoV0MaxResponseBytes)
	if rerr != nil {
		return "", nil, rerr
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return "", v0DriverError(http.StatusUnauthorized, "unauthorized", "Upstream rejected the API key (401 Unauthorized)"), nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		upResp := &biz.SunoUpstreamResponse{
			StatusCode:  resp.StatusCode,
			ContentType: resp.Header.Get("Content-Type"),
			Body:        sanitizeV0ErrorBody(raw, in.AccessToken),
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			upResp.RetryAfter = parseStdRateLimitRetryAfter(resp.Header, time.Now())
		}
		return "", upResp, nil
	}

	var parsed struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &parsed) != nil || strings.TrimSpace(parsed.ID) == "" {
		return "", v0DriverError(http.StatusBadGateway, "upstream_error", "Upstream /v0/files returned no file id"), nil
	}
	return strings.TrimSpace(parsed.ID), nil, nil
}

func (d *sunoV0Driver) handleUploadAudio(ctx context.Context, baseURL string, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	filename := strings.TrimSpace(in.UploadTitle)
	if filename == "" {
		filename = "audio.mp3"
	} else if !strings.Contains(filename, ".") {
		filename += ".mp3"
	}
	remoteFileID, errResp, err := d.uploadFileToV0(ctx, baseURL, in, filename)
	if err != nil || errResp != nil {
		return errResp, err
	}
	payload := map[string]any{"file_id": remoteFileID}
	if t := strings.TrimSpace(in.UploadTitle); t != "" {
		payload["title"] = t
	}
	raw, _ := json.Marshal(payload)
	return d.doJSONRequest(ctx, in.ProxyChain, http.MethodPost, baseURL+"/v0/audio/uploads", "", in.AccessToken, "application/json", strings.TrimSpace(in.IdempotencyKey), raw)
}

func (d *sunoV0Driver) handleUploadMIDI(ctx context.Context, baseURL string, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	remoteFileID, errResp, err := d.uploadFileToV0(ctx, baseURL, in, "score.mid")
	if err != nil || errResp != nil {
		return errResp, err
	}
	raw, _ := json.Marshal(map[string]any{"file_id": remoteFileID})
	resp, err := d.doJSONRequest(ctx, in.ProxyChain, http.MethodPost, baseURL+"/v0/midi/uploads", "", in.AccessToken, "application/json", strings.TrimSpace(in.IdempotencyKey), raw)
	if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, err
	}
	// If upstream already returned midi_upload_id synchronously, return as-is.
	var direct struct {
		MIDIUploadID string `json:"midi_upload_id"`
		TaskID       string `json:"task_id"`
	}
	if json.Unmarshal(resp.Body, &direct) == nil && strings.TrimSpace(direct.MIDIUploadID) != "" {
		return resp, nil
	}
	remoteTaskID := strings.TrimSpace(direct.TaskID)
	if remoteTaskID == "" {
		return resp, nil
	}
	// Poll remote /v0/tasks/{remoteTaskID} until midi_upload_id is ready.
	pollEvery := d.uploadPollEvery
	if pollEvery <= 0 {
		pollEvery = sunoV0UploadPollEvery
	}
	deadline := time.Now().Add(sunoV0UploadPollTimeout)
	for {
		taskResp, terr := d.doJSONRequest(ctx, in.ProxyChain, http.MethodGet, baseURL+"/v0/tasks/"+url.PathEscape(remoteTaskID), "", in.AccessToken, "", "", nil)
		if terr != nil {
			return nil, terr
		}
		if taskResp.StatusCode >= 200 && taskResp.StatusCode < 300 {
			var task biz.V0TaskResponse
			if json.Unmarshal(taskResp.Body, &task) == nil {
				if task.MIDIUpload != nil && strings.TrimSpace(task.MIDIUpload.MIDIUploadID) != "" {
					out, _ := json.Marshal(map[string]string{"midi_upload_id": strings.TrimSpace(task.MIDIUpload.MIDIUploadID)})
					return &biz.SunoUpstreamResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json",
						Body:        out,
					}, nil
				}
				st := strings.ToLower(strings.TrimSpace(task.Status))
				if st == "error" || st == "failed" {
					msg := "Upstream MIDI upload failed"
					if task.Error != nil && strings.TrimSpace(*task.Error) != "" {
						msg = redactV0Secret(strings.TrimSpace(*task.Error), in.AccessToken)
					}
					return v0DriverError(http.StatusBadGateway, "upstream_error", msg), nil
				}
			}
		} else if taskResp.StatusCode >= 400 && taskResp.StatusCode < 500 && taskResp.StatusCode != http.StatusTooManyRequests {
			return taskResp, nil
		}
		if time.Now().After(deadline) {
			return v0DriverError(http.StatusGatewayTimeout, "upstream_timeout", "Timed out waiting for upstream MIDI upload"), nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

// FetchClipAudio implements biz.SunoClipMediaFetcher for v0 upstreams,
// downloading plain audio from the upstream presigned URL with SSRF and audio
// MIME verification.
func (d *sunoV0Driver) FetchClipAudio(ctx context.Context, in biz.SunoUpstreamRequest, _ string, audioURL string) ([]byte, string, error) {
	raw, ct, err := d.FetchMedia(ctx, in, audioURL)
	if err != nil {
		return nil, "", err
	}
	if !strings.HasPrefix(strings.ToLower(ct), "audio/") {
		return nil, "", fmt.Errorf("%w: suno v0 fetch clip audio: unexpected content-type %q", biz.ErrSunoMediaInvalid, ct)
	}
	return raw, ct, nil
}

// FetchMedia implements biz.SunoClipMediaFetcher for v0 upstreams with SSRF
// defenses:
//   - Media URLs sharing the same origin as the admin-configured account
//     BaseURL are permitted (supporting self-hosted Docker/LAN chaining).
//   - Non-same-origin direct fetches dial strictly through safePublicDialContext
//     with per-redirect hop checks.
//   - When a proxy chain (e.g. socks5h) is configured, local DNS resolution is
//     skipped so remote proxy DNS works cleanly while literal private/metadata
//     IPs remain blocked.
func (d *sunoV0Driver) FetchMedia(ctx context.Context, in biz.SunoUpstreamRequest, mediaURL string) ([]byte, string, error) {
	mediaURL = strings.TrimSpace(mediaURL)
	if mediaURL == "" {
		return nil, "", fmt.Errorf("%w: suno v0 fetch media: empty url", biz.ErrSunoMediaInvalid)
	}
	u, err := url.Parse(mediaURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, "", fmt.Errorf("%w: suno v0 fetch media: invalid url", biz.ErrSunoMediaInvalid)
	}
	allowedOrigin := ""
	if in.Account != nil {
		allowedOrigin = normalizedOrigin(in.Account.BaseURL)
	}
	viaProxy := len(in.ProxyChain) > 0
	if err := validateV0MediaTarget(ctx, u, d.allowLoopbackMedia, allowedOrigin, viaProxy); err != nil {
		return nil, "", fmt.Errorf("%w: %w", biz.ErrSunoMediaInvalid, err)
	}
	client, err := d.mediaClientFor(in.ProxyChain, d.timeout, allowedOrigin)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errBlockedAddress) || errors.Is(err, errV0MediaRedirect) {
			return nil, "", fmt.Errorf("%w: %w", biz.ErrSunoMediaInvalid, err)
		}
		return nil, "", wrapV0TransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &biz.SunoUpstreamError{
			StatusCode: resp.StatusCode,
			Code:       biz.SunoCodeMediaDownloadFailed,
			Message:    fmt.Sprintf("upstream media download status %d", resp.StatusCode),
		}
	}
	raw, rerr := readHTTPResponseBody(resp.Body, sunoV0MaxMediaBytes)
	if rerr != nil {
		return nil, "", rerr
	}
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("%w: suno v0 fetch media: empty body", biz.ErrSunoMediaInvalid)
	}
	ct, ok := resolveAndValidateV0MediaMIME(resp.Header.Get("Content-Type"), raw)
	if !ok {
		return nil, "", fmt.Errorf("%w: suno v0 fetch media: disallowed content type %q", biz.ErrSunoMediaInvalid, resp.Header.Get("Content-Type"))
	}
	return raw, ct, nil
}

func normalizedOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

func isSameV0OriginURL(u *url.URL, allowedOrigin string) bool {
	if u == nil || allowedOrigin == "" {
		return false
	}
	return normalizedOrigin(u.String()) == allowedOrigin
}

func originHostPort(allowedOrigin string) string {
	if allowedOrigin == "" {
		return ""
	}
	u, err := url.Parse(allowedOrigin)
	if err != nil || u == nil || u.Hostname() == "" || u.Port() == "" {
		return ""
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), u.Port())
}

func validateV0MediaTarget(ctx context.Context, u *url.URL, allowLoopback bool, allowedOrigin string, viaProxy bool) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("%w: invalid media URL", errBlockedAddress)
	}
	if isSameV0OriginURL(u, allowedOrigin) {
		return nil
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if allowLoopback && ip.IsLoopback() {
			return nil
		}
		if isBlockedSSRFIP(ip) {
			return fmt.Errorf("%w: blocked target IP %s", errBlockedAddress, ip)
		}
		return nil
	}
	// When routing through a proxy chain (such as socks5h with remote DNS),
	// never force local DNS resolution on hostnames.
	if viaProxy {
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: host %q resolved to no addresses", errBlockedAddress, host)
	}
	for _, ipAddr := range ips {
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if allowLoopback && addr.IsLoopback() {
			continue
		}
		if isBlockedSSRFIP(addr) {
			return fmt.Errorf("%w: host %q resolved to blocked IP %s", errBlockedAddress, host, addr)
		}
	}
	return nil
}

func resolveAndValidateV0MediaMIME(headerCT string, raw []byte) (string, bool) {
	declared := ""
	if strings.TrimSpace(headerCT) != "" {
		if mt, _, err := mime.ParseMediaType(headerCT); err == nil {
			declared = strings.ToLower(strings.TrimSpace(mt))
		}
	}
	// Reject explicitly non-media text/markup/script/JSON responses immediately.
	if strings.HasPrefix(declared, "text/") ||
		declared == "application/json" ||
		declared == "application/xml" ||
		declared == "application/xhtml+xml" ||
		declared == "application/javascript" ||
		strings.HasSuffix(declared, "+json") ||
		strings.HasSuffix(declared, "+xml") {
		return "", false
	}
	if bytes.HasPrefix(raw, []byte("MThd")) {
		return "audio/midi", true
	}
	if detected, ok := detectAudioContentType(raw); ok {
		return detected, true
	}
	sniffed := strings.ToLower(strings.TrimSpace(http.DetectContentType(raw)))
	if mt, _, err := mime.ParseMediaType(sniffed); err == nil {
		sniffed = strings.ToLower(strings.TrimSpace(mt))
	}
	if strings.HasPrefix(sniffed, "text/html") || strings.HasPrefix(sniffed, "text/xml") {
		return "", false
	}
	if strings.HasPrefix(sniffed, "audio/") || strings.HasPrefix(sniffed, "image/") || strings.HasPrefix(sniffed, "video/") {
		return sniffed, true
	}
	if strings.HasPrefix(declared, "audio/") || strings.HasPrefix(declared, "image/") || strings.HasPrefix(declared, "video/") {
		return declared, true
	}
	return "", false
}

// TranscribeMIDI implements biz.SunoMIDIDriver against a /v0 upstream:
// starts POST /v0/audio/{clipID}/midi once to obtain an upstream task_id,
// then polls GET /v0/tasks/{upstream_task_id} on subsequent attempts and
// persists the resulting .mid and notes.json into local ObjectStore.
func (d *sunoV0Driver) TranscribeMIDI(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoMIDITranscriptionResult, error) {
	if in.Account == nil || strings.TrimSpace(in.Account.BaseURL) == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "v0 account is missing base_url"}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(in.Account.BaseURL), "/")
	remoteTaskID := strings.TrimSpace(in.UpstreamTaskID)

	if remoteTaskID == "" {
		resp, err := d.doJSONRequest(ctx, in.ProxyChain, http.MethodPost, baseURL+"/v0/audio/"+url.PathEscape(clipID)+"/midi", "", in.AccessToken, "application/json", strings.TrimSpace(in.IdempotencyKey), nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, v0ResponseToUpstreamError(resp, in.AccessToken)
		}
		var sub struct {
			TaskID string `json:"task_id"`
		}
		if json.Unmarshal(resp.Body, &sub) != nil || strings.TrimSpace(sub.TaskID) == "" {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: biz.SunoCodeSubmitUnknown, Message: "Upstream MIDI endpoint did not return task_id"}
		}
		return &biz.SunoMIDITranscriptionResult{
			Status:         "processing",
			Message:        "MIDI transcription queued upstream",
			UpstreamTaskID: strings.TrimSpace(sub.TaskID),
		}, nil
	}

	resp, err := d.doJSONRequest(ctx, in.ProxyChain, http.MethodGet, baseURL+"/v0/tasks/"+url.PathEscape(remoteTaskID), "", in.AccessToken, "", "", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, v0ResponseToUpstreamError(resp, in.AccessToken)
	}
	var task biz.V0TaskResponse
	if err := json.Unmarshal(resp.Body, &task); err != nil {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "Failed to decode upstream MIDI task"}
	}

	switch strings.ToLower(strings.TrimSpace(task.Status)) {
	case "complete", "completed":
		if task.MIDI == nil {
			return &biz.SunoMIDITranscriptionResult{Status: "failed", Message: "Upstream MIDI task completed without MIDI payload"}, nil
		}
		if d.store == nil {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusServiceUnavailable, Code: "storage_unavailable", Message: "Object storage is not configured for MIDI downloads"}
		}
		var midiBytes []byte
		if task.MIDI.URL != nil && strings.TrimSpace(*task.MIDI.URL) != "" {
			if raw, _, ferr := d.FetchMedia(ctx, in, *task.MIDI.URL); ferr == nil && len(raw) > 0 {
				midiBytes = raw
			}
		}
		instrumentsOut := make([]biz.SunoMIDIInstrument, 0, len(task.MIDI.Instruments))
		notesByTrack := make([][]biz.SunoMIDINote, 0, len(task.MIDI.Instruments))
		studioInsts := make([]studioMIDIInstrument, 0, len(task.MIDI.Instruments))
		for _, inst := range task.MIDI.Instruments {
			instrumentsOut = append(instrumentsOut, biz.SunoMIDIInstrument{
				Name:      inst.Name,
				Program:   inst.Program,
				IsDrum:    inst.IsDrum,
				NoteCount: inst.NoteCount,
			})
			trackNotes := make([]biz.SunoMIDINote, len(inst.Notes))
			sNotes := make([]studioMIDINote, len(inst.Notes))
			for j, n := range inst.Notes {
				trackNotes[j] = biz.SunoMIDINote{Pitch: n.Pitch, Start: n.Start, End: n.End, Velocity: n.Velocity}
				sNotes[j] = studioMIDINote{Pitch: n.Pitch, Start: n.Start, End: n.End, Velocity: n.Velocity}
			}
			notesByTrack = append(notesByTrack, trackNotes)
			studioInsts = append(studioInsts, studioMIDIInstrument{
				Name:    inst.Name,
				Program: inst.Program,
				IsDrum:  inst.IsDrum,
				Notes:   sNotes,
			})
		}
		if len(midiBytes) == 0 {
			midiBytes = encodeStandardMIDI(studioInsts)
		}
		objectKey := "clips/" + clipID + "/transcription.mid"
		if _, err := d.store.Put(ctx, objectKey, bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); err != nil {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusInternalServerError, Code: "storage_error", Message: "Failed to store MIDI transcription"}
		}
		notesBytes, err := json.Marshal(notesByTrack)
		if err != nil {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusInternalServerError, Code: "storage_error", Message: "Failed to encode MIDI notes"}
		}
		notesObjectKey := biz.ClipMIDINotesObjectKey(clipID)
		if _, err := d.store.Put(ctx, notesObjectKey, bytes.NewReader(notesBytes), int64(len(notesBytes)), "application/json"); err != nil {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusInternalServerError, Code: "storage_error", Message: "Failed to store MIDI notes"}
		}
		return &biz.SunoMIDITranscriptionResult{
			Status:         "ok",
			UpstreamTaskID: remoteTaskID,
			ObjectKey:      objectKey,
			NotesObjectKey: notesObjectKey,
			Instruments:    instrumentsOut,
		}, nil
	case "error", "failed":
		msg := "MIDI transcription failed"
		if task.Error != nil && strings.TrimSpace(*task.Error) != "" {
			msg = redactV0Secret(strings.TrimSpace(*task.Error), in.AccessToken)
		}
		return &biz.SunoMIDITranscriptionResult{Status: "failed", Message: msg, UpstreamTaskID: remoteTaskID}, nil
	default:
		return &biz.SunoMIDITranscriptionResult{
			Status:         "processing",
			Message:        "MIDI transcription is in progress",
			UpstreamTaskID: remoteTaskID,
		}, nil
	}
}

// ExportWAV implements biz.SunoWAVDriver against a /v0 upstream via
// POST /v0/audio/{clipID}/download {"format":"wav","confirm":true}.
func (d *sunoV0Driver) ExportWAV(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoWAVExportResult, error) {
	if in.Account == nil || strings.TrimSpace(in.Account.BaseURL) == "" {
		return &biz.SunoWAVExportResult{Status: "unavailable"}, nil
	}
	baseURL := strings.TrimRight(strings.TrimSpace(in.Account.BaseURL), "/")
	body, _ := json.Marshal(map[string]any{"format": "wav", "confirm": true})
	resp, err := d.doJSONRequest(ctx, in.ProxyChain, http.MethodPost, baseURL+"/v0/audio/"+url.PathEscape(clipID)+"/download", "", in.AccessToken, "application/json", strings.TrimSpace(in.IdempotencyKey), body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, v0ResponseToUpstreamError(resp, in.AccessToken)
	}
	var parsed biz.V0AudioDownloadResponse
	if err := json.Unmarshal(resp.Body, &parsed); err != nil {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "Failed to decode upstream WAV download response"}
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Status)) {
	case "ok":
		if parsed.URL == nil || strings.TrimSpace(*parsed.URL) == "" {
			return &biz.SunoWAVExportResult{Status: "clip_unavailable", Message: "Upstream download returned empty URL"}, nil
		}
		wavBytes, _, ferr := d.FetchClipAudio(ctx, in, clipID, *parsed.URL)
		if ferr != nil {
			return nil, ferr
		}
		return &biz.SunoWAVExportResult{Status: "ok", WAV: wavBytes}, nil
	case "processing":
		msg := "WAV conversion is in progress"
		if parsed.Message != nil && strings.TrimSpace(*parsed.Message) != "" {
			msg = strings.TrimSpace(*parsed.Message)
		}
		return &biz.SunoWAVExportResult{Status: "processing", Message: msg}, nil
	default:
		msg := "WAV export unavailable upstream"
		if parsed.Message != nil && strings.TrimSpace(*parsed.Message) != "" {
			msg = strings.TrimSpace(*parsed.Message)
		}
		return &biz.SunoWAVExportResult{Status: "clip_unavailable", Message: msg}, nil
	}
}

func v0ResponseToUpstreamError(resp *biz.SunoUpstreamResponse, apiKey string) *biz.SunoUpstreamError {
	if resp.StatusCode == http.StatusUnauthorized {
		return &biz.SunoUpstreamError{
			StatusCode: http.StatusUnauthorized,
			Code:       "unauthorized",
			Message:    "Upstream rejected the API key (401 Unauthorized)",
		}
	}
	if resp.StatusCode == http.StatusForbidden {
		var parsed struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(resp.Body, &parsed)
		msg := strings.TrimSpace(redactV0Secret(firstNonEmpty(parsed.Message, parsed.Error), apiKey))
		if msg == "" {
			msg = "Upstream denied access (403 Forbidden)"
		}
		return &biz.SunoUpstreamError{
			StatusCode: http.StatusForbidden,
			Code:       strings.TrimSpace(parsed.Code),
			Message:    msg,
		}
	}
	var parsed struct {
		Code    string `json:"code"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(resp.Body, &parsed)
	msg := strings.TrimSpace(redactV0Secret(parsed.Message, apiKey))
	if msg == "" {
		msg = strings.TrimSpace(redactV0Secret(parsed.Error, apiKey))
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &biz.SunoUpstreamError{
		StatusCode: resp.StatusCode,
		Code:       strings.TrimSpace(parsed.Code),
		Message:    msg,
		RetryAfter: resp.RetryAfter,
	}
}

func readHTTPResponseBody(r io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, wrapV0TransportError(err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w: response body exceeds %d bytes", biz.ErrSunoMediaInvalid, limit)
	}
	return raw, nil
}

func wrapV0TransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", biz.ErrSunoTransport, err)
}

func parseStdRateLimitRetryAfter(h http.Header, now time.Time) time.Duration {
	if len(h) == 0 {
		return 0
	}
	fh := make(fhttp.Header, len(h))
	for k, vals := range h {
		fh[k] = vals
	}
	return parseRateLimitRetryAfter(fh, now)
}

// --- Pooled standard net/http clients with per-account proxy chain support ---

type sunoV0ClientKey struct {
	proxyChainKey string
	timeoutSecs   int
	allowedOrigin string
}

type sunoV0ClientEntry struct {
	key    sunoV0ClientKey
	client *http.Client
}

type sunoV0HTTPClientPool struct {
	mu            sync.Mutex
	maxSize       int
	mediaMode     bool
	allowLoopback bool
	order         *list.List
	entries       map[sunoV0ClientKey]*list.Element
}

func newSunoV0HTTPClientPool(maxSize int, mediaMode, allowLoopback bool) *sunoV0HTTPClientPool {
	if maxSize <= 0 {
		maxSize = sunoV0ClientPoolCap
	}
	return &sunoV0HTTPClientPool{
		maxSize:       maxSize,
		mediaMode:     mediaMode,
		allowLoopback: allowLoopback,
		order:         list.New(),
		entries:       make(map[sunoV0ClientKey]*list.Element),
	}
}

func (p *sunoV0HTTPClientPool) get(chain biz.ProxyChain, timeout time.Duration, allowedOrigin string) (*http.Client, error) {
	hops, chainKey, err := normalizeSunoProxyChain(chain)
	if err != nil {
		return nil, err
	}
	secs := normalizeSunoTimeoutSecs(timeout)
	key := sunoV0ClientKey{proxyChainKey: chainKey, timeoutSecs: secs, allowedOrigin: allowedOrigin}

	p.mu.Lock()
	if elem, ok := p.entries[key]; ok {
		p.order.MoveToFront(elem)
		client := elem.Value.(*sunoV0ClientEntry).client
		p.mu.Unlock()
		return client, nil
	}
	p.mu.Unlock()

	created, err := buildSunoV0HTTPClient(hops, time.Duration(secs)*time.Second, p.mediaMode, p.allowLoopback, allowedOrigin)
	if err != nil {
		return nil, err
	}

	var toClose []*http.Client
	p.mu.Lock()
	if elem, ok := p.entries[key]; ok {
		p.order.MoveToFront(elem)
		existing := elem.Value.(*sunoV0ClientEntry).client
		p.mu.Unlock()
		created.CloseIdleConnections()
		return existing, nil
	}
	elem := p.order.PushFront(&sunoV0ClientEntry{key: key, client: created})
	p.entries[key] = elem
	for p.order.Len() > p.maxSize {
		oldest := p.order.Back()
		if oldest == nil {
			break
		}
		p.order.Remove(oldest)
		entry := oldest.Value.(*sunoV0ClientEntry)
		delete(p.entries, entry.key)
		toClose = append(toClose, entry.client)
	}
	p.mu.Unlock()

	for _, c := range toClose {
		c.CloseIdleConnections()
	}
	return created, nil
}

func buildSunoV0HTTPClient(hops []*url.URL, timeout time.Duration, mediaMode, allowLoopback bool, allowedOrigin string) (*http.Client, error) {
	baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	allowedHostPort := originHostPort(allowedOrigin)
	viaProxy := len(hops) > 0
	switch len(hops) {
	case 0:
		if mediaMode {
			safeDial := safePublicDialContext(baseDialer)
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if allowedHostPort != "" && strings.EqualFold(addr, allowedHostPort) {
					return baseDialer.DialContext(ctx, network, addr)
				}
				if allowLoopback {
					if host, _, err := net.SplitHostPort(addr); err == nil {
						if ip, perr := netip.ParseAddr(host); perr == nil && ip.Unmap().IsLoopback() {
							return baseDialer.DialContext(ctx, network, addr)
						}
					}
				}
				return safeDial(ctx, network, addr)
			}
		} else {
			tr.DialContext = baseDialer.DialContext
		}
	case 1:
		hop := hops[0]
		if hop.Scheme == "http" || hop.Scheme == "https" {
			tr.Proxy = http.ProxyURL(hop)
			tr.DialContext = baseDialer.DialContext
		} else {
			dialer, err := newChainedProxyDialer(hops, timeout)
			if err != nil {
				return nil, fmt.Errorf("build v0 proxy dialer: %w", err)
			}
			tr.DialContext = dialer.DialContext
		}
	default:
		dialer, err := newChainedProxyDialer(hops, timeout)
		if err != nil {
			return nil, fmt.Errorf("build v0 chained proxy dialer: %w", err)
		}
		tr.DialContext = dialer.DialContext
	}

	var checkRedirect func(req *http.Request, via []*http.Request) error
	if mediaMode {
		checkRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) > sunoV0MediaMaxRedirects {
				return fmt.Errorf("%w: more than %d redirects", errV0MediaRedirect, sunoV0MediaMaxRedirects)
			}
			req.Header.Del("Authorization")
			if err := validateV0MediaTarget(req.Context(), req.URL, allowLoopback, allowedOrigin, viaProxy); err != nil {
				return err
			}
			return nil
		}
	} else {
		// Never follow redirects on Bearer-authenticated /v0 API requests so
		// credentials cannot leak to arbitrary redirect targets.
		checkRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	return &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}, nil
}
