package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	yesCaptchaDefaultEndpoint       = "https://api.yescaptcha.com"
	yesCaptchaDefaultSolveTimeout   = 120 * time.Second
	yesCaptchaDefaultPollInterval   = 3 * time.Second
	yesCaptchaPerCallHTTPTimeout    = 30 * time.Second
	yesCaptchaMaxRespBytes          = 1 << 20 // 1 MiB
	yesCaptchaHCaptchaTask          = "HCaptchaTaskProxyless"
	yesCaptchaHCaptchaTaskWithProxy = "HCaptchaTask"
	yesCaptchaTurnstileTask         = "TurnstileTaskProxyless"
)

type yesCaptchaProvider struct {
	httpClient   *http.Client
	pollInterval time.Duration
}

// NewCaptchaProvider returns the data-layer CaptchaProvider implementation
// supporting YesCaptcha (Turnstile & hCaptcha).
func NewCaptchaProvider() biz.CaptchaProvider {
	return &yesCaptchaProvider{
		httpClient: &http.Client{
			Timeout: yesCaptchaPerCallHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		pollInterval: yesCaptchaDefaultPollInterval,
	}
}

type yesCaptchaEnvelope struct {
	ErrorID          json.RawMessage `json:"errorId"`
	ErrorCode        string          `json:"errorCode"`
	ErrorDescription string          `json:"errorDescription"`
}

type yesCaptchaBalanceResp struct {
	yesCaptchaEnvelope
	Balance float64 `json:"balance"`
}

type yesCaptchaCreateResp struct {
	yesCaptchaEnvelope
	TaskID json.RawMessage `json:"taskId"`
}

type yesCaptchaResultResp struct {
	yesCaptchaEnvelope
	Status   string          `json:"status"`
	Solution json.RawMessage `json:"solution"`
}

type yesCaptchaSolutionBody struct {
	GRecaptchaResponse string `json:"gRecaptchaResponse"`
	Token              string `json:"token"`
	Resp               string `json:"resp"`
	UserAgent          string `json:"userAgent"`
}

func (p *yesCaptchaProvider) endpoint(cfg biz.CaptchaConfig) string {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return yesCaptchaDefaultEndpoint
	}
	return base
}

func (p *yesCaptchaProvider) Balance(ctx context.Context, cfg biz.CaptchaConfig) (float64, error) {
	if strings.TrimSpace(cfg.ClientKey) == "" {
		return 0, fmt.Errorf("captcha: clientKey is required")
	}
	var resp yesCaptchaBalanceResp
	status, err := p.post(ctx, p.endpoint(cfg)+"/getBalance", map[string]any{
		"clientKey": cfg.ClientKey,
	}, &resp)
	if err != nil {
		return 0, err
	}
	if err := classifyYesCaptcha("getBalance", status, resp.yesCaptchaEnvelope); err != nil {
		return 0, err
	}
	return resp.Balance, nil
}

func (p *yesCaptchaProvider) Solve(ctx context.Context, cfg biz.CaptchaConfig, ch biz.CaptchaChallenge) (biz.CaptchaSolution, error) {
	if strings.TrimSpace(cfg.ClientKey) == "" {
		return biz.CaptchaSolution{}, fmt.Errorf("captcha: clientKey is required")
	}
	task, err := buildYesCaptchaTask(ch)
	if err != nil {
		return biz.CaptchaSolution{}, err
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = yesCaptchaDefaultSolveTimeout
	}
	poll := p.pollInterval
	if poll <= 0 {
		poll = yesCaptchaDefaultPollInterval
	}

	base := p.endpoint(cfg)
	start := time.Now()
	var created yesCaptchaCreateResp
	status, err := p.post(ctx, base+"/createTask", map[string]any{
		"clientKey": cfg.ClientKey,
		"task":      task,
	}, &created)
	if err != nil {
		return biz.CaptchaSolution{}, err
	}
	if err := classifyYesCaptcha("createTask", status, created.yesCaptchaEnvelope); err != nil {
		if ch.SendProxy && ch.ProxyURL != "" && isProxyTaskError(err) {
			retry := ch
			retry.SendProxy = false
			retry.ProxyURL = ""
			return p.Solve(ctx, cfg, retry)
		}
		return biz.CaptchaSolution{}, err
	}

	taskID := decodeLooseJSONString(created.TaskID)
	if taskID == "" {
		return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha createTask: missing taskId (http %d)", status)
	}

	deadline := start.Add(timeout)
	pollBody := map[string]any{
		"clientKey": cfg.ClientKey,
		"taskId":    created.TaskID,
	}
	var lastTransientErr error
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			if lastTransientErr != nil {
				return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve timed out after %s (taskId=%s; last err: %w)", time.Since(start).Round(time.Second), taskID, lastTransientErr)
			}
			return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve timed out after %s (taskId=%s)", time.Since(start).Round(time.Second), taskID)
		}
		wait := poll
		if rem < wait {
			wait = rem
		}
		select {
		case <-ctx.Done():
			return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve cancelled after %s (taskId=%s): %w", time.Since(start).Round(time.Second), taskID, ctx.Err())
		case <-time.After(wait):
		}
		if time.Now().After(deadline) {
			if lastTransientErr != nil {
				return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve timed out after %s (taskId=%s; last err: %w)", time.Since(start).Round(time.Second), taskID, lastTransientErr)
			}
			return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve timed out after %s (taskId=%s)", time.Since(start).Round(time.Second), taskID)
		}

		var res yesCaptchaResultResp
		st, err := p.post(ctx, base+"/getTaskResult", pollBody, &res)
		if err != nil {
			if ctx.Err() != nil {
				return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha solve cancelled after %s (taskId=%s): %w", time.Since(start).Round(time.Second), taskID, ctx.Err())
			}
			if isTransientYesCaptchaPollErr(st) && time.Now().Before(deadline) {
				lastTransientErr = err
				continue
			}
			return biz.CaptchaSolution{}, err
		}
		if err := classifyYesCaptcha("getTaskResult", st, res.yesCaptchaEnvelope); err != nil {
			if isTransientYesCaptchaPollErr(st) && time.Now().Before(deadline) {
				lastTransientErr = err
				continue
			}
			return biz.CaptchaSolution{}, err
		}
		lastTransientErr = nil
		switch strings.ToLower(strings.TrimSpace(res.Status)) {
		case "ready":
			var sol yesCaptchaSolutionBody
			if err := json.Unmarshal(res.Solution, &sol); err != nil {
				return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha decode solution (taskId=%s): %w", taskID, err)
			}
			token := firstNonEmpty(sol.GRecaptchaResponse, sol.Token, sol.Resp)
			if token == "" {
				return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha ready response contained empty token (taskId=%s)", taskID)
			}
			return biz.CaptchaSolution{
				Token:     token,
				UserAgent: strings.TrimSpace(sol.UserAgent),
				Elapsed:   time.Since(start),
			}, nil
		case "processing", "":
			continue
		default:
			return biz.CaptchaSolution{}, fmt.Errorf("yescaptcha unexpected status %q (taskId=%s)", res.Status, taskID)
		}
	}
}

func buildYesCaptchaTask(ch biz.CaptchaChallenge) (map[string]any, error) {
	if strings.TrimSpace(ch.WebsiteURL) == "" || strings.TrimSpace(ch.WebsiteKey) == "" {
		return nil, fmt.Errorf("captcha: websiteURL and websiteKey are required")
	}
	task := map[string]any{
		"websiteURL": ch.WebsiteURL,
		"websiteKey": ch.WebsiteKey,
	}
	switch ch.Kind {
	case biz.CaptchaKindTurnstile:
		task["type"] = yesCaptchaTurnstileTask
	case biz.CaptchaKindHCaptcha:
		if ch.SendProxy && ch.ProxyURL != "" {
			if err := applyProxyToTask(task, ch.ProxyURL); err == nil {
				task["type"] = yesCaptchaHCaptchaTaskWithProxy
			} else {
				task["type"] = yesCaptchaHCaptchaTask
			}
		} else {
			task["type"] = yesCaptchaHCaptchaTask
		}
		if ch.IsInvisible {
			task["isInvisible"] = true
		}
		if strings.TrimSpace(ch.Rqdata) != "" {
			task["rqdata"] = ch.Rqdata
		}
	default:
		return nil, fmt.Errorf("captcha: unsupported challenge kind %q", ch.Kind)
	}
	if strings.TrimSpace(ch.UserAgent) != "" {
		task["userAgent"] = ch.UserAgent
	}
	return task, nil
}

func applyProxyToTask(task map[string]any, rawProxy string) error {
	u, err := url.Parse(strings.TrimSpace(rawProxy))
	if err != nil || u.Hostname() == "" || u.Port() == "" {
		return fmt.Errorf("invalid proxy")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 {
		return fmt.Errorf("invalid proxy port")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http":
		task["proxyType"] = "http"
	case "socks5", "socks5h":
		task["proxyType"] = "socks5"
	default:
		// Never map https:// proxies to proxyType "http".
		return fmt.Errorf("unsupported proxy scheme")
	}
	task["proxyAddress"] = u.Hostname()
	task["proxyPort"] = port
	if u.User != nil {
		if user := u.User.Username(); user != "" {
			task["proxyLogin"] = user
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			task["proxyPassword"] = pass
		}
	}
	return nil
}

func (p *yesCaptchaProvider) post(ctx context.Context, rawURL string, payload any, out any) (int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, yesCaptchaMaxRespBytes))
	if err != nil {
		return resp.StatusCode, err
	}
	if len(bytes.TrimSpace(raw)) > 0 && out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return resp.StatusCode, fmt.Errorf("yescaptcha http %d", resp.StatusCode)
			}
			return resp.StatusCode, fmt.Errorf("yescaptcha decode response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

func classifyYesCaptcha(op string, httpStatus int, env yesCaptchaEnvelope) error {
	if errorIDIsZero(env.ErrorID) && httpStatus >= 200 && httpStatus < 300 {
		return nil
	}
	return &biz.CaptchaProviderError{
		Op:         op,
		HTTPStatus: httpStatus,
		Code:       strings.TrimSpace(env.ErrorCode),
		Message:    strings.TrimSpace(env.ErrorDescription),
	}
}

func isTransientYesCaptchaPollErr(httpStatus int) bool {
	return httpStatus == 0 || httpStatus == http.StatusTooManyRequests || httpStatus >= 500
}

func errorIDIsZero(raw json.RawMessage) bool {
	s := decodeLooseJSONString(raw)
	return s == "" || s == "0"
}

func decodeLooseJSONString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		return strings.TrimSpace(n.String())
	}
	return strings.TrimSpace(string(trimmed))
}

func isProxyTaskError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "proxy") || strings.Contains(lower, "error_task_not_supported")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
