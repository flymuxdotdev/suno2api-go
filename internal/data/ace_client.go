package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	defaultAceBaseURL    = "https://acemusic.ai"
	defaultAceTimeout    = 45 * time.Second
	maxAceJSONBytes      = 4 << 20  // 4 MiB
	maxAceMediaBytes     = 80 << 20 // 80 MiB
	maxAceMediaRedirects = 5
	aceClientUserAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36"
)

type aceUpstreamClient struct {
	baseURL      string
	timeout      time.Duration
	allowAnyHost bool

	mu      sync.Mutex
	clients map[string]*http.Client
}

// NewAceUpstreamClient creates an HTTP client for https://acemusic.ai.
func NewAceUpstreamClient() biz.AceUpstreamClient {
	return newAceUpstreamClient(defaultAceBaseURL, false)
}

func newAceUpstreamClient(baseURL string, allowAnyHost bool) *aceUpstreamClient {
	return &aceUpstreamClient{
		baseURL:      strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		timeout:      defaultAceTimeout,
		allowAnyHost: allowAnyHost,
		clients:      make(map[string]*http.Client),
	}
}

func (c *aceUpstreamClient) clientFor(proxyChain biz.ProxyChain, followRedirects bool) *http.Client {
	var hops []*url.URL
	for _, h := range proxyChain {
		if h != nil {
			hops = append(hops, h)
		}
	}
	key := "direct"
	if len(hops) > 0 {
		parts := make([]string, len(hops))
		for i, h := range hops {
			parts[i] = h.String()
		}
		key = strings.Join(parts, "->")
	}
	if !followRedirects {
		key += "|noredir"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cli, ok := c.clients[key]; ok {
		return cli
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: c.timeout,
	}
	switch len(hops) {
	case 1:
		tr.Proxy = http.ProxyURL(hops[0])
	default:
		if len(hops) > 1 {
			dialer, err := newChainedProxyDialer(hops, 15*time.Second)
			if err != nil {
				tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
					return nil, err
				}
			} else {
				tr.DialContext = dialer.DialContext
			}
		}
	}
	cli := &http.Client{
		Transport: tr,
		Timeout:   c.timeout,
	}
	if !followRedirects {
		cli.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	c.clients[key] = cli
	return cli
}

func (c *aceUpstreamClient) newRequest(ctx context.Context, method, pathOrURL, cookie string, body any) (*http.Request, error) {
	target := pathOrURL
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = c.baseURL + "/" + strings.TrimLeft(target, "/")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", aceClientUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", c.baseURL+"/create/")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.baseURL)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return req, nil
}

type aceUserPayload struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	Plan          string `json:"plan"`
	PlanName      string `json:"plan_name"`
	Cycle         string `json:"cycle"`
	Credits       int32  `json:"credits"`
	RefillAt      int64  `json:"refill_at"`
	RefillCredits int32  `json:"refill_credits"`
}

type aceErrorEnvelope struct {
	Error struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseAceError(status int, raw []byte) *biz.AceUpstreamError {
	var env aceErrorEnvelope
	_ = json.Unmarshal(raw, &env)
	msg := strings.TrimSpace(env.Error.Message)
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
		if len(msg) > 240 {
			msg = msg[:240]
		}
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	code := strings.TrimSpace(env.Error.Code)
	return &biz.AceUpstreamError{
		StatusCode: status,
		Code:       code,
		Message:    msg,
		Revoked:    status == http.StatusUnauthorized || status == http.StatusForbidden,
	}
}

func (c *aceUpstreamClient) RefreshSession(ctx context.Context, proxyChain biz.ProxyChain, refreshToken string) (*biz.AceSessionResult, error) {
	rt := strings.TrimSpace(refreshToken)
	if rt == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 400, Code: "missing_refresh_token", Message: "ace_rt refresh token is required", Revoked: true}
	}
	req, err := c.newRequest(ctx, http.MethodGet, "/api/me", "ace_rt="+rt, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}

	var parsed struct {
		User *aceUserPayload `json:"user"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/me decode: %w", err)
	}
	if parsed.User == nil {
		return nil, &biz.AceUpstreamError{StatusCode: 401, Code: "no_user", Message: "acemusic.ai returned empty user", Revoked: true}
	}

	var newAT, newRT string
	for _, ck := range resp.Cookies() {
		switch ck.Name {
		case "ace_at":
			if v := strings.TrimSpace(ck.Value); v != "" {
				newAT = v
			}
		case "ace_rt":
			if v := strings.TrimSpace(ck.Value); v != "" {
				newRT = v
			}
		}
	}
	if newAT == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "missing_ace_at", Message: "acemusic.ai did not issue ace_at cookie"}
	}
	exp, err := parseJWTExpiry(newAT)
	if err != nil {
		// Fallback to the documented 2-hour Max-Age if JWT claim parsing ever fails.
		exp = time.Now().UTC().Add(2 * time.Hour)
	}
	return &biz.AceSessionResult{
		AccessToken:  newAT,
		RefreshToken: newRT,
		ExpiresAt:    exp.UTC(),
		UserID:       strings.TrimSpace(parsed.User.ID),
		Name:         strings.TrimSpace(parsed.User.Name),
		Email:        strings.TrimSpace(parsed.User.Email),
		Tier:         strings.TrimSpace(parsed.User.Plan),
		PlanID:       strings.TrimSpace(parsed.User.PlanName),
	}, nil
}

func (c *aceUpstreamClient) GetStatus(ctx context.Context, proxyChain biz.ProxyChain, accessToken string) (*biz.AceStatusResult, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/status", "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}

	var parsed struct {
		User  *aceUserPayload `json:"user"`
		Costs struct {
			Song int32 `json:"song"`
		} `json:"costs"`
		Models []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Free   bool   `json:"free"`
			Reads  bool   `json:"reads"`
			Lossy  bool   `json:"lossy"`
			Hidden bool   `json:"hidden"`
		} `json:"models"`
		Uploads struct {
			UsedSec  int32 `json:"used_sec"`
			LimitSec int32 `json:"limit_sec"`
		} `json:"uploads"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/status decode: %w", err)
	}

	res := &biz.AceStatusResult{
		Billing: biz.AceAccountBilling{
			SongCost:        parsed.Costs.Song,
			UploadsUsedSec:  parsed.Uploads.UsedSec,
			UploadsLimitSec: parsed.Uploads.LimitSec,
			FetchedAt:       time.Now().UTC(),
		},
	}
	if parsed.User != nil {
		res.UserID = strings.TrimSpace(parsed.User.ID)
		res.Name = strings.TrimSpace(parsed.User.Name)
		res.Email = strings.TrimSpace(parsed.User.Email)
		res.Tier = strings.TrimSpace(parsed.User.Plan)
		res.PlanID = strings.TrimSpace(parsed.User.PlanName)
		res.Billing.Credits = parsed.User.Credits
		res.Billing.RefillCredits = parsed.User.RefillCredits
		res.Billing.PlanName = strings.TrimSpace(parsed.User.PlanName)
		res.Billing.Cycle = strings.TrimSpace(parsed.User.Cycle)
		if parsed.User.RefillAt > 0 {
			t := time.UnixMilli(parsed.User.RefillAt).UTC()
			res.Billing.RefillAt = &t
		}
	}
	for _, m := range parsed.Models {
		if m.Hidden || strings.TrimSpace(m.ID) == "" {
			continue
		}
		res.Models = append(res.Models, biz.AceAccountModel{
			ID:        strings.TrimSpace(m.ID),
			Name:      strings.TrimSpace(m.Name),
			Free:      m.Free,
			Reads:     m.Reads,
			Lossy:     m.Lossy,
			IsDefault: strings.EqualFold(strings.TrimSpace(m.ID), biz.AceDefaultModel),
		})
	}
	return res, nil
}

type aceRawStemTrack struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	LocalAudio string   `json:"local_audio"`
	Duration   *float64 `json:"duration"`
	Empty      bool     `json:"empty"`
}

type aceRawStemGroup struct {
	Status string            `json:"status"`
	Error  json.RawMessage   `json:"error"`
	Tracks []aceRawStemTrack `json:"tracks"`
}

type aceRawSong struct {
	TaskID      string `json:"task_id"`
	Capability  string `json:"capability"`
	Status      string `json:"status"`
	CoverStatus string `json:"cover_status"`
	ScoreStatus string `json:"score_status"`
	Model       string `json:"model"`
	Slug        string `json:"slug"`
	CreatedAt   int64  `json:"created_at"`
	LocalAudio  string `json:"local_audio"`
	LocalCover  string `json:"local_cover"`
	Meta        struct {
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
	} `json:"meta"`
	Text struct {
		Style  string `json:"style"`
		Lyrics string `json:"lyrics"`
	} `json:"text"`
	Result struct {
		DurationSec *float64        `json:"duration_sec"`
		Duration    *float64        `json:"duration"`
		Score       json.RawMessage `json:"score"`
		ABC         string          `json:"abc"`
		ABCMelody   string          `json:"abc_melody"`
	} `json:"result"`
	Stems map[string]aceRawStemGroup `json:"stems"`
	Error json.RawMessage            `json:"error"`
}

func parseAceRawErrorField(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return strings.TrimSpace(str)
	}
	var obj struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if m := strings.TrimSpace(obj.Message); m != "" {
			return m
		}
		return strings.TrimSpace(obj.Code)
	}
	return ""
}

func aceRawStemsToBiz(raw map[string]aceRawStemGroup) map[string]biz.AceUpstreamStemGroup {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]biz.AceUpstreamStemGroup, len(raw))
	for mode, g := range raw {
		tracks := make([]biz.AceUpstreamStemTrack, 0, len(g.Tracks))
		for _, t := range g.Tracks {
			tracks = append(tracks, biz.AceUpstreamStemTrack{
				ID:         strings.TrimSpace(t.ID),
				Type:       strings.TrimSpace(t.Type),
				LocalAudio: strings.TrimSpace(t.LocalAudio),
				Duration:   t.Duration,
				Empty:      t.Empty,
			})
		}
		out[mode] = biz.AceUpstreamStemGroup{
			Status: strings.TrimSpace(g.Status),
			Error:  parseAceRawErrorField(g.Error),
			Tracks: tracks,
		}
	}
	return out
}

func (s aceRawSong) toBiz() biz.AceUpstreamSong {
	dur := s.Result.DurationSec
	if dur == nil {
		dur = s.Result.Duration
	}
	abc := strings.TrimSpace(s.Result.ABC)
	if abc == "" {
		abc = strings.TrimSpace(s.Result.ABCMelody)
	}
	hasScore := abc != ""
	if !hasScore && len(s.Result.Score) > 0 {
		trimmed := strings.TrimSpace(string(s.Result.Score))
		if trimmed != "" && trimmed != "null" && trimmed != "false" {
			hasScore = true
		}
	}
	return biz.AceUpstreamSong{
		TaskID:      strings.TrimSpace(s.TaskID),
		Capability:  strings.TrimSpace(s.Capability),
		Status:      strings.TrimSpace(s.Status),
		CoverStatus: strings.TrimSpace(s.CoverStatus),
		ScoreStatus: strings.TrimSpace(s.ScoreStatus),
		HasScore:    hasScore,
		ABC:         abc,
		Model:       strings.TrimSpace(s.Model),
		Title:       strings.TrimSpace(s.Meta.Title),
		Style:       strings.TrimSpace(s.Text.Style),
		Lyrics:      s.Text.Lyrics,
		Description: strings.TrimSpace(s.Meta.Prompt),
		Duration:    dur,
		LocalAudio:  strings.TrimSpace(s.LocalAudio),
		LocalCover:  strings.TrimSpace(s.LocalCover),
		Slug:        strings.TrimSpace(s.Slug),
		CreatedAt:   s.CreatedAt,
		Error:       parseAceRawErrorField(s.Error),
		Stems:       aceRawStemsToBiz(s.Stems),
	}
}

func aceRefsPayload(refs []biz.AceReferencePayload) []any {
	if len(refs) == 0 {
		return []any{}
	}
	out := make([]any, 0, len(refs))
	for _, r := range refs {
		item := map[string]any{}
		if r.Name != "" {
			item["name"] = r.Name
		}
		if r.Ref != "" {
			item["ref"] = r.Ref
		}
		if r.LibID != "" {
			item["libId"] = r.LibID
		}
		if r.StemID != "" {
			item["stemId"] = r.StemID
		}
		if r.StemOf != "" {
			item["stemOf"] = r.StemOf
		}
		if r.ContextID != "" {
			item["contextId"] = r.ContextID
		}
		if r.SongSlug != "" {
			item["songSlug"] = r.SongSlug
		}
		out = append(out, item)
	}
	return out
}

func aceMediaPayload(media []biz.AceMediaPayload) []any {
	if len(media) == 0 {
		return []any{}
	}
	out := make([]any, 0, len(media))
	for _, m := range media {
		if strings.EqualFold(m.Kind, "file") {
			out = append(out, map[string]any{
				"kind": "file",
				"id":   m.ID,
				"name": m.Name,
			})
		} else {
			out = append(out, map[string]any{
				"kind": "link",
				"url":  m.URL,
			})
		}
	}
	return out
}

func (c *aceUpstreamClient) CreateAudio(ctx context.Context, proxyChain biz.ProxyChain, accessToken string, in biz.AceCreateAudioInput) ([]biz.AceUpstreamSong, error) {
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = biz.AceDefaultModel
	}
	nowMs := time.Now().UnixMilli()

	var endpoint string
	var payload map[string]any
	isIdea := strings.TrimSpace(in.Description) != "" ||
		(len(in.Media) > 0 && strings.TrimSpace(in.Style) == "" && strings.TrimSpace(in.Lyrics) == "" && !in.Instrumental && strings.TrimSpace(in.Mode) == "")
	if isIdea {
		endpoint = "/api/idea"
		payload = map[string]any{
			"prompt":     strings.TrimSpace(in.Description),
			"created_at": nowMs,
			"references": aceRefsPayload(in.References),
			"model":      model,
			"media":      aceMediaPayload(in.Media),
		}
	} else {
		endpoint = "/api/custom"
		lyrics := in.Lyrics
		if in.Instrumental {
			lyrics = ""
		}
		mode := strings.TrimSpace(in.Mode)
		if mode == "" {
			switch len(in.References) {
			case 0:
				mode = "song"
			case 1:
				mode = "cover"
			default:
				mode = "mashup"
			}
		}
		lyricsMode := strings.TrimSpace(in.LyricsMode)
		if lyricsMode == "" {
			if mode == "mashup" && strings.TrimSpace(lyrics) == "" && !in.Instrumental {
				lyricsMode = "mashup"
			} else {
				lyricsMode = "own"
			}
		}
		payload = map[string]any{
			"mode":       mode,
			"references": aceRefsPayload(in.References),
			"style":      strings.TrimSpace(in.Style),
			"lyrics":     lyrics,
			"lyricsMode": lyricsMode,
			"title":      strings.TrimSpace(in.Title),
			"created_at": nowMs,
			"model":      model,
		}
		isStep := strings.HasPrefix(strings.ToLower(model), "ace-step")
		if isStep {
			step := map[string]any{}
			if mode == "cover" && (in.StepRefSong != "" || in.StepRefURL != "") {
				step["mode"] = "remix"
			}
			if in.StepRefURL != "" {
				step["ref_url"] = in.StepRefURL
			}
			if in.StepRefSong != "" {
				step["ref_song"] = in.StepRefSong
			}
			if in.StepRefSongOf != "" {
				step["ref_song_of"] = in.StepRefSongOf
			}
			if in.Duration != nil {
				step["duration_sec"] = *in.Duration
			}
			if in.BPM != nil {
				step["bpm"] = *in.BPM
			}
			if strings.TrimSpace(in.Key) != "" {
				step["key"] = strings.TrimSpace(in.Key)
			}
			if strings.TrimSpace(in.TimeSignature) != "" {
				step["time_signature"] = strings.TrimSpace(in.TimeSignature)
			}
			if strings.TrimSpace(in.NegativeStyle) != "" {
				step["negative"] = strings.TrimSpace(in.NegativeStyle)
			}
			if in.Think != nil {
				step["thinking"] = *in.Think
			}
			if len(step) > 0 {
				payload["step"] = step
			}
		} else {
			if in.StyleInfluence != nil {
				payload["style_influence"] = *in.StyleInfluence
			}
			if in.AudioInfluence != nil {
				payload["audio_influence"] = *in.AudioInfluence
			}
			if in.Duration != nil {
				payload["hd"] = map[string]any{"duration_sec": *in.Duration}
			}
		}
	}

	req, err := c.newRequest(ctx, http.MethodPost, endpoint, "ace_at="+strings.TrimSpace(accessToken), payload)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}

	var parsed struct {
		Song  *aceRawSong  `json:"song"`
		Songs []aceRawSong `json:"songs"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace %s decode: %w", endpoint, err)
	}
	var out []biz.AceUpstreamSong
	for _, s := range parsed.Songs {
		if strings.TrimSpace(s.TaskID) != "" {
			out = append(out, s.toBiz())
		}
	}
	if len(out) == 0 && parsed.Song != nil && strings.TrimSpace(parsed.Song.TaskID) != "" {
		out = append(out, parsed.Song.toBiz())
	}
	if len(out) == 0 {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_generation", Message: "acemusic.ai returned no task_id"}
	}
	return out, nil
}

func (c *aceUpstreamClient) GetSong(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID string) (*biz.AceUpstreamSong, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/songs/"+url.PathEscape(strings.TrimSpace(clipID)), "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var song aceRawSong
	if err := json.Unmarshal(raw, &song); err != nil {
		return nil, fmt.Errorf("ace /api/songs/%s decode: %w", clipID, err)
	}
	res := song.toBiz()
	if res.TaskID == "" {
		res.TaskID = strings.TrimSpace(clipID)
	}
	return &res, nil
}

func (c *aceUpstreamClient) GetFileParts(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID, kind string) (*biz.AceFileParts, error) {
	path := fmt.Sprintf("/api/songs/%s/file?kind=%s&as=parts", url.PathEscape(strings.TrimSpace(clipID)), url.QueryEscape(strings.TrimSpace(kind)))
	req, err := c.newRequest(ctx, http.MethodGet, path, "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		Audio string `json:"audio"`
		Cover string `json:"cover"`
		From  string `json:"from"`
		Kind  string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace file parts decode: %w", err)
	}
	return &biz.AceFileParts{
		AudioURL: strings.TrimSpace(parsed.Audio),
		CoverURL: strings.TrimSpace(parsed.Cover),
		From:     strings.TrimSpace(parsed.From),
		Kind:     strings.TrimSpace(parsed.Kind),
	}, nil
}

func (c *aceUpstreamClient) UpsampleStyle(ctx context.Context, proxyChain biz.ProxyChain, accessToken, style, model, lyrics string) (string, error) {
	body := map[string]any{
		"style": strings.TrimSpace(style),
	}
	if m := strings.TrimSpace(model); m != "" {
		body["model"] = m
	}
	if l := strings.TrimSpace(lyrics); l != "" {
		body["lyrics"] = l
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/api/style", "ace_at="+strings.TrimSpace(accessToken), body)
	if err != nil {
		return "", err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		Style string `json:"style"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("ace /api/style decode: %w", err)
	}
	return strings.TrimSpace(parsed.Style), nil
}

func (c *aceUpstreamClient) FetchMedia(ctx context.Context, proxyChain biz.ProxyChain, accessToken, rawURL string) ([]byte, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, "", fmt.Errorf("empty ace media url")
	}
	baseParsed, err := url.Parse(c.baseURL)
	if err != nil {
		return nil, "", err
	}
	cur, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	if !cur.IsAbs() {
		cur = baseParsed.ResolveReference(cur)
	}
	if err := c.validateMediaURL(cur, baseParsed.Hostname()); err != nil {
		return nil, "", err
	}

	cli := c.clientFor(proxyChain, false)
	var resp *http.Response
	for hop := 0; hop <= maxAceMediaRedirects; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur.String(), nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", aceClientUserAgent)
		// Only send session cookie to the exact origin host:port, never to external R2/CDN hosts.
		if strings.EqualFold(cur.Host, baseParsed.Host) && strings.TrimSpace(accessToken) != "" {
			req.Header.Set("Cookie", "ace_at="+strings.TrimSpace(accessToken))
		}
		resp, err = cli.Do(req)
		if err != nil {
			return nil, "", err
		}
		if isRedirectStatus(resp.StatusCode) {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			resp = nil
			if hop == maxAceMediaRedirects || loc == "" {
				return nil, "", fmt.Errorf("ace media download redirect failed")
			}
			next, lerr := url.Parse(loc)
			if lerr != nil {
				return nil, "", lerr
			}
			if !next.IsAbs() {
				next = cur.ResolveReference(next)
			}
			if err := c.validateMediaURL(next, baseParsed.Hostname()); err != nil {
				return nil, "", err
			}
			cur = next
			continue
		}
		break
	}
	if resp == nil {
		return nil, "", fmt.Errorf("ace media download returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAceMediaBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxAceMediaBytes {
		return nil, "", fmt.Errorf("ace media file exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &biz.AceUpstreamError{StatusCode: resp.StatusCode, Code: "media_download_failed", Message: fmt.Sprintf("media download status=%d", resp.StatusCode)}
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (c *aceUpstreamClient) validateMediaURL(u *url.URL, baseHost string) error {
	if c.allowAnyHost {
		return nil
	}
	if u.Scheme != "https" {
		return fmt.Errorf("unsupported ace media scheme %q", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return fmt.Errorf("missing ace media host")
	}
	if strings.EqualFold(host, baseHost) || strings.HasSuffix(host, ".acemusic.ai") || strings.HasSuffix(host, ".r2.cloudflarestorage.com") {
		return nil
	}
	return fmt.Errorf("rejected ace media host %q", host)
}

// uploadDirect implements acemusic.ai's two-stage R2 direct upload flow
// (public/upload.js):
// 1. POST /api/upload-url {endpoint, name, size}
// 2. If direct == true: PUT <presigned_url> (without Cookie) + POST <endpoint> with x-upload token
// 3. Otherwise fallback: POST <endpoint> with raw bytes
func (c *aceUpstreamClient) uploadDirect(
	ctx context.Context,
	proxyChain biz.ProxyChain,
	accessToken string,
	endpoint string,
	filename string,
	contentType string,
	extraHeaders map[string]string,
	data []byte,
) ([]byte, error) {
	cookie := "ace_at=" + strings.TrimSpace(accessToken)
	cli := c.clientFor(proxyChain, true)

	// Step 1: request presigned R2 upload URL.
	var uploadTicket struct {
		Direct  bool              `json:"direct"`
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Token   string            `json:"token"`
		Error   json.RawMessage   `json:"error"`
	}
	ticketReq, err := c.newRequest(ctx, http.MethodPost, "/api/upload-url", cookie, map[string]any{
		"endpoint": endpoint,
		"name":     filename,
		"size":     len(data),
	})
	if err != nil {
		return nil, err
	}
	ticketResp, err := cli.Do(ticketReq)
	if err == nil {
		raw, _ := io.ReadAll(io.LimitReader(ticketResp.Body, maxAceJSONBytes))
		_ = ticketResp.Body.Close()
		if ticketResp.StatusCode >= 200 && ticketResp.StatusCode < 300 {
			_ = json.Unmarshal(raw, &uploadTicket)
			if len(uploadTicket.Error) > 0 && string(uploadTicket.Error) != "null" {
				return nil, parseAceError(http.StatusBadRequest, raw)
			}
		} else if ticketResp.StatusCode == http.StatusUnauthorized || ticketResp.StatusCode == http.StatusForbidden {
			return nil, parseAceError(ticketResp.StatusCode, raw)
		}
	}

	encodedName := url.PathEscape(filename)

	if uploadTicket.Direct && strings.TrimSpace(uploadTicket.URL) != "" && strings.TrimSpace(uploadTicket.Token) != "" {
		// Validate target presigned URL host before uploading binary bytes.
		baseParsed, err := url.Parse(c.baseURL)
		if err != nil {
			return nil, err
		}
		putTarget, err := url.Parse(strings.TrimSpace(uploadTicket.URL))
		if err != nil {
			return nil, err
		}
		if err := c.validateMediaURL(putTarget, baseParsed.Hostname()); err != nil {
			return nil, err
		}
		method := strings.TrimSpace(uploadTicket.Method)
		if method == "" {
			method = http.MethodPut
		}
		putReq, err := http.NewRequestWithContext(ctx, method, putTarget.String(), bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		putReq.ContentLength = int64(len(data))
		putReq.Header.Set("User-Agent", aceClientUserAgent)
		for k, v := range uploadTicket.Headers {
			putReq.Header.Set(k, v)
		}
		putResp, err := cli.Do(putReq)
		if err != nil {
			return nil, err
		}
		putRaw, _ := io.ReadAll(io.LimitReader(putResp.Body, maxAceJSONBytes))
		_ = putResp.Body.Close()
		if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
			return nil, parseAceError(putResp.StatusCode, putRaw)
		}

		// Step 3: complete upload notification with x-upload token (no body, no Content-Type).
		doneReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, nil)
		if err != nil {
			return nil, err
		}
		doneReq.Header.Set("User-Agent", aceClientUserAgent)
		doneReq.Header.Set("Accept", "application/json")
		doneReq.Header.Set("Referer", c.baseURL+"/create/")
		doneReq.Header.Set("Origin", c.baseURL)
		doneReq.Header.Set("Cookie", cookie)
		doneReq.Header.Set("x-upload", strings.TrimSpace(uploadTicket.Token))
		doneReq.Header.Set("x-filename", encodedName)
		for k, v := range extraHeaders {
			if !strings.EqualFold(k, "Content-Type") {
				doneReq.Header.Set(k, v)
			}
		}
		doneResp, err := cli.Do(doneReq)
		if err != nil {
			return nil, err
		}
		defer func() { _ = doneResp.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(doneResp.Body, maxAceJSONBytes))
		if err != nil {
			return nil, err
		}
		if doneResp.StatusCode < 200 || doneResp.StatusCode >= 300 {
			return nil, parseAceError(doneResp.StatusCode, raw)
		}
		return raw, nil
	}

	// Fallback: direct POST of binary bytes to endpoint.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("User-Agent", aceClientUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", c.baseURL+"/create/")
	req.Header.Set("Origin", c.baseURL)
	req.Header.Set("Cookie", cookie)
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-filename", encodedName)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	return raw, nil
}

func (c *aceUpstreamClient) UploadCheck(ctx context.Context, proxyChain biz.ProxyChain, accessToken string, seconds, longest float64) error {
	req, err := c.newRequest(ctx, http.MethodPost, "/api/upload-check", "ace_at="+strings.TrimSpace(accessToken), map[string]any{
		"seconds": seconds,
		"longest": longest,
	})
	if err != nil {
		return err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseAceError(resp.StatusCode, raw)
	}
	return nil
}

func (c *aceUpstreamClient) UploadAudio(ctx context.Context, proxyChain biz.ProxyChain, accessToken, filename, contentType, title string, data []byte) (*biz.AceUploadResult, error) {
	raw, err := c.uploadDirect(ctx, proxyChain, accessToken, "/api/upload-raw", filename, contentType, nil, data)
	if err != nil {
		return nil, err
	}
	var up struct {
		ID  string `json:"id"`
		Ext string `json:"ext"`
	}
	if err := json.Unmarshal(raw, &up); err != nil {
		return nil, fmt.Errorf("ace /api/upload-raw decode: %w", err)
	}
	if strings.TrimSpace(up.ID) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_upload_id", Message: "acemusic.ai /api/upload-raw returned empty id"}
	}
	impTitle := strings.TrimSpace(title)
	if impTitle == "" {
		impTitle = strings.TrimSpace(filename)
	}
	impReq, err := c.newRequest(ctx, http.MethodPost, "/api/import-raw", "ace_at="+strings.TrimSpace(accessToken), map[string]any{
		"id":         strings.TrimSpace(up.ID),
		"ext":        strings.TrimSpace(up.Ext),
		"title":      impTitle,
		"created_at": time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	impResp, err := c.clientFor(proxyChain, true).Do(impReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = impResp.Body.Close() }()
	impRaw, err := io.ReadAll(io.LimitReader(impResp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if impResp.StatusCode < 200 || impResp.StatusCode >= 300 {
		return nil, parseAceError(impResp.StatusCode, impRaw)
	}
	var imp struct {
		TaskID     string `json:"task_id"`
		LocalAudio string `json:"local_audio"`
	}
	if err := json.Unmarshal(impRaw, &imp); err != nil {
		return nil, fmt.Errorf("ace /api/import-raw decode: %w", err)
	}
	if strings.TrimSpace(imp.TaskID) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_task_id", Message: "acemusic.ai /api/import-raw returned empty task_id"}
	}
	return &biz.AceUploadResult{
		ID:         strings.TrimSpace(up.ID),
		Ext:        strings.TrimSpace(up.Ext),
		TaskID:     strings.TrimSpace(imp.TaskID),
		LocalAudio: strings.TrimSpace(imp.LocalAudio),
	}, nil
}

func (c *aceUpstreamClient) UploadSheet(ctx context.Context, proxyChain biz.ProxyChain, accessToken, filename string, data []byte) (*biz.AceUploadResult, error) {
	raw, err := c.uploadDirect(ctx, proxyChain, accessToken, "/api/import-sheet", filename, "application/octet-stream", nil, data)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/import-sheet decode: %w", err)
	}
	if strings.TrimSpace(parsed.ID) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_context_id", Message: "acemusic.ai /api/import-sheet returned empty id"}
	}
	return &biz.AceUploadResult{
		ID: strings.TrimSpace(parsed.ID),
	}, nil
}

func (c *aceUpstreamClient) UploadMedia(ctx context.Context, proxyChain biz.ProxyChain, accessToken, filename, contentType string, data []byte) (*biz.AceUploadResult, error) {
	raw, err := c.uploadDirect(ctx, proxyChain, accessToken, "/api/upload-media", filename, contentType, nil, data)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		ID      string   `json:"id"`
		URL     string   `json:"url"`
		Seconds *float64 `json:"seconds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/upload-media decode: %w", err)
	}
	if strings.TrimSpace(parsed.ID) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_media_id", Message: "acemusic.ai /api/upload-media returned empty id"}
	}
	return &biz.AceUploadResult{
		ID:      strings.TrimSpace(parsed.ID),
		URL:     strings.TrimSpace(parsed.URL),
		Seconds: parsed.Seconds,
	}, nil
}

func (c *aceUpstreamClient) UploadStepRefAudio(ctx context.Context, proxyChain biz.ProxyChain, accessToken, filename, contentType string, data []byte) (*biz.AceUploadResult, error) {
	raw, err := c.uploadDirect(ctx, proxyChain, accessToken, "/api/step/ref-audio", filename, contentType, nil, data)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/step/ref-audio decode: %w", err)
	}
	if strings.TrimSpace(parsed.URL) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 502, Code: "empty_ref_url", Message: "acemusic.ai /api/step/ref-audio returned empty url"}
	}
	return &biz.AceUploadResult{
		URL: strings.TrimSpace(parsed.URL),
	}, nil
}

func (c *aceUpstreamClient) GetContext(ctx context.Context, proxyChain biz.ProxyChain, accessToken, contextID string) (*biz.AceContextResult, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/contexts?id="+url.QueryEscape(strings.TrimSpace(contextID)), "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Title  string `json:"title"`
		Lyrics string `json:"lyrics"`
		ABC    string `json:"abc"`
		Result struct {
			ABC string `json:"abc"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/contexts decode: %w", err)
	}
	abc := strings.TrimSpace(parsed.ABC)
	if abc == "" {
		abc = strings.TrimSpace(parsed.Result.ABC)
	}
	id := strings.TrimSpace(parsed.ID)
	if id == "" {
		id = strings.TrimSpace(contextID)
	}
	return &biz.AceContextResult{
		ID:     id,
		Status: strings.TrimSpace(parsed.Status),
		Title:  strings.TrimSpace(parsed.Title),
		Lyrics: parsed.Lyrics,
		ABC:    abc,
		Error:  parseAceRawErrorField(parsed.Error),
	}, nil
}

func (c *aceUpstreamClient) StartStems(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID, mode string) (map[string]biz.AceUpstreamStemGroup, error) {
	req, err := c.newRequest(ctx, http.MethodPost, "/api/songs/"+url.PathEscape(strings.TrimSpace(clipID))+"/stems", "ace_at="+strings.TrimSpace(accessToken), map[string]any{
		"mode": strings.TrimSpace(mode),
	})
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		Stems map[string]aceRawStemGroup `json:"stems"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/songs/%s/stems decode: %w", clipID, err)
	}
	return aceRawStemsToBiz(parsed.Stems), nil
}

func (c *aceUpstreamClient) StartTranscribe(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID string) (*biz.AceUpstreamSong, error) {
	req, err := c.newRequest(ctx, http.MethodPost, "/api/songs/"+url.PathEscape(strings.TrimSpace(clipID))+"/transcribe", "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", c.baseURL)
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var song aceRawSong
	if err := json.Unmarshal(raw, &song); err != nil {
		return &biz.AceUpstreamSong{TaskID: strings.TrimSpace(clipID), ScoreStatus: "pending"}, nil
	}
	res := song.toBiz()
	if res.TaskID == "" {
		res.TaskID = strings.TrimSpace(clipID)
	}
	return &res, nil
}

func (c *aceUpstreamClient) GetScore(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID string) (string, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/songs/"+url.PathEscape(strings.TrimSpace(clipID))+"/score", "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return "", err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		ABC string `json:"abc"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("ace /api/songs/%s/score decode: %w", clipID, err)
	}
	return parsed.ABC, nil
}

func (c *aceUpstreamClient) GetMelody(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID string) (*biz.AceMelodyResult, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/melody?id="+url.QueryEscape(strings.TrimSpace(clipID)), "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		Score   json.RawMessage `json:"score"`
		Offset  *float64        `json:"offset"`
		Seconds *float64        `json:"seconds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/melody decode: %w", err)
	}
	var scoreMeta struct {
		BPM *float64 `json:"bpm"`
	}
	if len(parsed.Score) > 0 {
		_ = json.Unmarshal(parsed.Score, &scoreMeta)
	}
	return &biz.AceMelodyResult{
		BPM:       scoreMeta.BPM,
		Seconds:   parsed.Seconds,
		Offset:    parsed.Offset,
		ScoreJSON: strings.TrimSpace(string(parsed.Score)),
	}, nil
}

func (c *aceUpstreamClient) GetMusicXML(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID string) ([]byte, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/score.musicxml?id="+url.QueryEscape(strings.TrimSpace(clipID)), "ace_at="+strings.TrimSpace(accessToken), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.recordare.musicxml+xml, application/xml, text/xml, */*")
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceMediaBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	return raw, nil
}

func (c *aceUpstreamClient) RequestSongDownload(ctx context.Context, proxyChain biz.ProxyChain, accessToken, clipID, kind string, poll bool) (*biz.AceDownloadFileResult, error) {
	k := strings.TrimSpace(kind)
	if k == "" {
		k = "full"
	}
	var (
		req *http.Request
		err error
	)
	if poll {
		req, err = c.newRequest(ctx, http.MethodGet, fmt.Sprintf("/api/songs/%s/download?kind=%s", url.PathEscape(strings.TrimSpace(clipID)), url.QueryEscape(k)), "ace_at="+strings.TrimSpace(accessToken), nil)
	} else {
		req, err = c.newRequest(ctx, http.MethodPost, fmt.Sprintf("/api/songs/%s/download", url.PathEscape(strings.TrimSpace(clipID))), "ace_at="+strings.TrimSpace(accessToken), map[string]any{
			"kind": k,
		})
	}
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusAccepted {
		return &biz.AceDownloadFileResult{Ready: false}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/songs/%s/download decode: %w", clipID, err)
	}
	if strings.TrimSpace(parsed.URL) == "" {
		return &biz.AceDownloadFileResult{Ready: false}, nil
	}
	return &biz.AceDownloadFileResult{
		Ready: true,
		URL:   strings.TrimSpace(parsed.URL),
	}, nil
}

func (c *aceUpstreamClient) GenerateLyrics(ctx context.Context, proxyChain biz.ProxyChain, accessToken string, in biz.AceLyricsInput) (*biz.AceLyricsResult, error) {
	body := map[string]any{
		"request": strings.TrimSpace(in.Request),
		"style":   strings.TrimSpace(in.Style),
		"lyrics":  in.Lyrics,
		"title":   strings.TrimSpace(in.Title),
	}
	if m := strings.TrimSpace(in.Model); m != "" {
		body["model"] = m
	}
	if len(in.History) > 0 {
		hist := in.History
		if len(hist) > 6 {
			hist = hist[len(hist)-6:]
		}
		body["history"] = hist
	}
	if in.Reference != nil {
		refs := aceRefsPayload([]biz.AceReferencePayload{*in.Reference})
		if len(refs) > 0 {
			body["reference"] = refs[0]
		}
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/api/lyrics", "ace_at="+strings.TrimSpace(accessToken), body)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
		return nil, parseAceError(resp.StatusCode, raw)
	}

	scanner := bufio.NewScanner(io.LimitReader(resp.Body, maxAceJSONBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	var (
		finalLyrics string
		finalTitle  string
		streamBuf   strings.Builder
		gotDone     bool
	)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Error  string `json:"error"`
			Code   string `json:"code"`
			T      string `json:"t"`
			Done   bool   `json:"done"`
			Wrote  bool   `json:"wrote"`
			Lyrics string `json:"lyrics"`
			Title  string `json:"title"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Error != "" {
			return nil, &biz.AceUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       strings.TrimSpace(ev.Code),
				Message:    strings.TrimSpace(ev.Error),
			}
		}
		if ev.T != "" {
			streamBuf.WriteString(ev.T)
		}
		if ev.Done {
			gotDone = true
			finalLyrics = ev.Lyrics
			finalTitle = strings.TrimSpace(ev.Title)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !gotDone {
		finalLyrics = strings.TrimSpace(streamBuf.String())
	}
	if strings.TrimSpace(finalLyrics) == "" {
		return nil, &biz.AceUpstreamError{
			StatusCode: http.StatusBadGateway,
			Code:       "empty_lyrics",
			Message:    "acemusic.ai returned empty lyrics",
		}
	}
	return &biz.AceLyricsResult{
		Lyrics: finalLyrics,
		Title:  finalTitle,
	}, nil
}

func (c *aceUpstreamClient) SuggestStyleTags(ctx context.Context, proxyChain biz.ProxyChain, accessToken, style string, row []string) (*biz.AceStyleTagsResult, error) {
	body := map[string]any{
		"style": strings.TrimSpace(style),
	}
	if len(row) > 0 {
		body["row"] = row
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/api/style-tags", "ace_at="+strings.TrimSpace(accessToken), body)
	if err != nil {
		return nil, err
	}
	resp, err := c.clientFor(proxyChain, true).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAceJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAceError(resp.StatusCode, raw)
	}
	var parsed struct {
		Tags    []string `json:"tags"`
		Starter int32    `json:"starter"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("ace /api/style-tags decode: %w", err)
	}
	return &biz.AceStyleTagsResult{
		Tags:    parsed.Tags,
		Starter: parsed.Starter,
	}, nil
}
