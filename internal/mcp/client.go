package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxUpstreamResponseBytes = 16 << 20 // 16 MiB

type upstreamClient struct {
	baseURL        string
	httpClient     *http.Client
	requestTimeout time.Duration
	waitTimeout    time.Duration
	pollInterval   time.Duration
}

func newUpstreamClient(cfg Config) *upstreamClient {
	hc := cfg.HTTPClient
	if hc == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 100
		transport.MaxIdleConnsPerHost = 32
		transport.IdleConnTimeout = 90 * time.Second
		hc = &http.Client{
			Transport: transport,
			// The caller's Bearer key goes with every request; a redirect is
			// handed back as it is rather than followed (and a POST is never
			// replayed as a GET).
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &upstreamClient{
		baseURL:        cfg.UpstreamURL,
		httpClient:     hc,
		requestTimeout: cfg.RequestTimeout,
		waitTimeout:    cfg.WaitTimeout,
		pollInterval:   cfg.PollInterval,
	}
}

func extractBearerAuth(req *mcp.CallToolRequest) (string, error) {
	if req == nil || req.Extra == nil || req.Extra.Header == nil {
		return "", errors.New("missing authentication: provide 'Authorization: Bearer <api_key>' header or '?token=<api_key>' query parameter")
	}
	return parseBearerHeader(req.Extra.Header.Get("Authorization"))
}

func parseBearerHeader(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("missing authentication: provide 'Authorization: Bearer <api_key>' header or '?token=<api_key>' query parameter")
	}
	scheme, token, ok := strings.Cut(raw, " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("invalid Authorization header: expected 'Bearer <api_key>'")
	}
	return "Bearer " + token, nil
}

func resolveIdempotencyKey(req *mcp.CallToolRequest, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if req != nil && req.Extra != nil && req.Extra.Header != nil {
		return strings.TrimSpace(req.Extra.Header.Get("Idempotency-Key"))
	}
	return ""
}

func (c *upstreamClient) doRaw(ctx context.Context, method, path, authHeader, idempotencyKey string, payload any) (int, []byte, error) {
	reqCtx := ctx
	var cancel context.CancelFunc
	if c.requestTimeout > 0 {
		if deadline, hasDeadline := ctx.Deadline(); !hasDeadline || time.Until(deadline) > c.requestTimeout {
			reqCtx, cancel = context.WithTimeout(ctx, c.requestTimeout)
			defer cancel()
		}
	}

	var bodyReader io.Reader
	sendJSON := method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
	if sendJSON {
		var raw []byte
		if payload == nil {
			// Flymux native routes require "{}" with Content-Type: application/json
			// even on endpoints whose body is empty on suno2api-go.
			raw = []byte("{}")
		} else {
			var err error
			raw, err = json.Marshal(payload)
			if err != nil {
				return 0, nil, fmt.Errorf("marshal request body: %w", err)
			}
			if string(raw) == "null" {
				raw = []byte("{}")
			}
		}
		bodyReader = bytes.NewReader(raw)
	}

	targetURL := c.baseURL + path
	httpReq, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Authorization", authHeader)
	httpReq.Header.Set("Accept", "application/json")
	if sendJSON {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", idempotencyKey)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxUpstreamResponseBytes+1)
	rawBody, err := io.ReadAll(limited)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(rawBody)) > maxUpstreamResponseBytes {
		return resp.StatusCode, nil, fmt.Errorf("response exceeded %d bytes", maxUpstreamResponseBytes)
	}
	return resp.StatusCode, rawBody, nil
}

func (c *upstreamClient) callTool(ctx context.Context, req *mcp.CallToolRequest, method, path, idempotencyKey string, payload any) (*mcp.CallToolResult, any, error) {
	authHeader, err := extractBearerAuth(req)
	if err != nil {
		return toolErrorResult(err.Error()), nil, nil
	}
	idemp := resolveIdempotencyKey(req, idempotencyKey)
	status, body, err := c.doRaw(ctx, method, path, authHeader, idemp, payload)
	if err != nil {
		return toolErrorResult(err.Error()), nil, nil
	}
	if status < 200 || status >= 300 {
		return toolErrorResult(formatUpstreamError(status, body)), nil, nil
	}
	return textResult(body), nil, nil
}

type v0ErrorBody struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func formatUpstreamError(status int, body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	var parsed v0ErrorBody
	if err := json.Unmarshal(body, &parsed); err == nil {
		msg := strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Message)
		}
		code := strings.TrimSpace(parsed.Code)
		if msg != "" && code != "" {
			return fmt.Sprintf("API error (%d %s): %s", status, code, msg)
		}
		if msg != "" {
			return fmt.Sprintf("API error (%d): %s", status, msg)
		}
		if code != "" {
			return fmt.Sprintf("API error (%d %s)", status, code)
		}
	}
	if trimmed == "" {
		return fmt.Sprintf("API error (%d %s)", status, http.StatusText(status))
	}
	if len(trimmed) > 1024 {
		trimmed = trimmed[:1024] + "..."
	}
	return fmt.Sprintf("API error (%d): %s", status, trimmed)
}

func textResult(body []byte) *mcp.CallToolResult {
	text := strings.TrimSpace(string(body))
	if text == "" {
		text = "{}"
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}
}

func jsonResult(v any) *mcp.CallToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("encode result: %v", err))
	}
	return textResult(raw)
}

func toolErrorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: msg},
		},
	}
}

func requirePathID(name, value string) (string, error) {
	v := strings.TrimSpace(value)
	if v == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	if strings.ContainsAny(v, "/?#\\") {
		return "", fmt.Errorf("%s contains invalid characters", name)
	}
	return url.PathEscape(v), nil
}

// transientUpstreamStatus reports whether an upstream HTTP status is worth
// polling through: a rate limit, a timeout or a server fault.
func transientUpstreamStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500
}
