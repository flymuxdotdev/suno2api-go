package data

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// SiliconFlow voice cloning (IndexTTS-2).
//
// The speech request carries the sample itself as a reference: the model
// clones the voice from it on the spot, and nothing is kept on the
// provider's side, so there is no voice to delete and no slot billed.
// IndexTTS-2 takes the reference by its sound alone: no transcript is
// wanted, which is what the gateway has none of (a source recording is
// whatever the customer said, a clip's is sung).
//
// What the provider does, as measured on a live account (2026-12-04,
// api.siliconflow.com) rather than as its documents say:
//
//   - GET /user/info is gone on the international site (410, code 20092);
//     GET /v1/models answers for a good key on both sites.
//   - A bad key is HTTP 401, code 30014.
//   - IndexTTS-2 ignores response_format and sample_rate: the answer is
//     MP3 at 22.05 kHz whatever is asked, so it is read by its content.
//   - A reference of 0.3 s, of silence, or of 31 s is taken; garbage bytes
//     are HTTP 500 code 50507, the same code as any other failure.
//   - CosyVoice2-0.5B is also offered, and is not used: it needs the
//     reference's exact words (an empty text is a 500, a wrong one makes it
//     invent or drop words), and its output length for one input varies
//     fourfold between calls.
//
// https://docs.siliconflow.com/cn/api-reference/audio/create-speech

const (
	siliconflowSpeechPath     = "/audio/speech"
	siliconflowModelsPath     = "/models"
	siliconflowDefaultBaseURL = "https://api.siliconflow.com/v1"
	siliconflowDefaultModel   = "IndexTeam/IndexTTS-2"

	// siliconflowTextMaxBytes bounds the text of one synthesis, in UTF-8
	// bytes; a verification phrase is a few hundred at most.
	siliconflowTextMaxBytes = 4096
	// siliconflowModelDisabledCode is answered when the account cannot
	// call the model; siliconflowUnauthorizedCode for a bad key.
	siliconflowModelDisabledCode = 30003
	siliconflowUnauthorizedCode  = 30014
)

// siliconflowLanguages is the languages SiliconFlow is used to clone in:
// the two confirmed by ear on a live account. A voice recorded in another
// language is rebuilt with Suno's phrase asked in English (see
// biz.rebuildPhraseLanguage), so this table limits nothing a customer can
// enrol; it only says what this provider is trusted to speak.
var siliconflowLanguages = map[string]bool{
	"zh": true, "en": true,
}

// siliconflowLanguageCodes is the languages siliconflowLanguages clones in.
func siliconflowLanguageCodes() []string {
	out := make([]string, 0, len(siliconflowLanguages))
	for lang := range siliconflowLanguages {
		out = append(out, lang)
	}
	slices.Sort(out)
	return out
}

// siliconflowSampleRefused lists the codes that say the sample itself was
// refused: no clone of it will ever pass. None is known: the provider
// answers a bad reference with the same 50507 as any other failure, so
// until a code is told apart every failure may pass later, and a bad
// sample costs a retried rebuild rather than a voice put in error for good.
var siliconflowSampleRefused = map[int]bool{}

type siliconflowVoiceCloner struct {
	apiKey    string
	baseURL   string
	model     string
	configErr error
	timeout   time.Duration
	http      *http.Client
}

// NewSiliconFlowVoiceCloner returns a biz.VoiceCloner backed by SiliconFlow.
// model is the TTS model to clone with; empty is the provider's default.
func NewSiliconFlowVoiceCloner(apiKey, baseURL, model string, timeout time.Duration) biz.VoiceCloner {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = siliconflowDefaultBaseURL
	}
	if model = strings.TrimSpace(model); model == "" {
		model = siliconflowDefaultModel
	}
	if timeout <= 0 {
		timeout = time.Minute
	}
	_, dl, normBase, cfgErr := newVoiceProviderClients(baseURL, timeout, false)
	return &siliconflowVoiceCloner{
		apiKey:    strings.TrimSpace(apiKey),
		baseURL:   normBase,
		model:     model,
		configErr: cfgErr,
		timeout:   timeout,
		http:      dl,
	}
}

func (c *siliconflowVoiceCloner) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if c.apiKey == "" {
		return errors.New("siliconflow: no api key")
	}
	// GET /models is free and answers for a good key on either site; it is
	// also where the cloning model is listed, so the key is checked for
	// access to it at the same time.
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	err := c.call(ctx, http.MethodGet, siliconflowModelsPath, nil, &out)
	var se *siliconflowError
	if errors.As(err, &se) {
		return se.asProviderError()
	}
	if err != nil {
		return err
	}
	for _, m := range out.Data {
		if m.ID == c.model {
			return nil
		}
	}
	return fmt.Errorf("%w: %s is not available to this account", biz.ErrVoiceProviderResourceNotGranted, c.model)
}

// Speak returns text spoken in the sample's voice, as the PCM WAV Suno
// takes. One timeout bounds the whole call.
func (c *siliconflowVoiceCloner) Speak(ctx context.Context, in biz.VoiceSpeechInput) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if !siliconflowLanguages[strings.ToLower(strings.TrimSpace(in.Language))] {
		return nil, fmt.Errorf("%w: %s does not clone voices in language %q", biz.ErrVoiceClonerUnsupported, biz.VoiceProviderSiliconFlow, in.Language)
	}
	if text := strings.TrimSpace(in.Text); text == "" || len(text) > siliconflowTextMaxBytes {
		return nil, fmt.Errorf("siliconflow: a text of %d bytes is outside 1-%d", len(text), siliconflowTextMaxBytes)
	}
	if len(in.Sample) == 0 {
		return nil, errors.New("siliconflow: the voice sample is empty")
	}

	audio, err := c.speak(ctx, siliconflowSpeechRequest{
		Model: c.model,
		Input: strings.TrimSpace(in.Text),
		// Voice is always sent, empty: the provider takes it as "a
		// reference in this request", and voice and references are
		// mutually exclusive (400, code 20053).
		Voice: "",
		References: []siliconflowReference{{
			Audio: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(in.Sample),
		}},
	})
	if err != nil {
		return nil, err
	}
	// The answer's format is whatever the model serves (MP3 for
	// IndexTTS-2, whatever response_format says); the converter reads it
	// by content, makes it the 44.1 kHz mono WAV Suno takes, and caps it.
	wav, _, err := (audioConverter{}).ToWAV(ctx, audio, "", biz.VoiceVocalMaxSeconds)
	return wav, err
}

// speak posts one synthesis and returns the audio bytes.
func (c *siliconflowVoiceCloner) speak(ctx context.Context, req siliconflowSpeechRequest) ([]byte, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodPost, siliconflowSpeechPath, raw, "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	audio, err := readBody(resp, voiceProviderMaxAudioBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		// A failure, or an error the provider delivers with a success status.
		return nil, newSiliconflowError(resp.StatusCode, audio)
	}
	// A 200 with nothing in it is how the provider fails at times; it is
	// a failure here too, to be retried.
	if len(audio) < 1024 {
		return nil, fmt.Errorf("siliconflow: the synthesis returned %d bytes, not audio", len(audio))
	}
	return audio, nil
}

// call sends body to path and decodes the JSON answer into out.
func (c *siliconflowVoiceCloner) call(ctx context.Context, method, path string, body []byte, out any, header ...string) error {
	resp, err := c.do(ctx, method, path, body, "application/json", header...)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBody(resp, voiceProviderMaxJSONBytes)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return newSiliconflowError(resp.StatusCode, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode siliconflow %s: %w", path, err)
	}
	// SiliconFlow reports some failures in an HTTP 200 body.
	if e := newSiliconflowError(resp.StatusCode, data); e.code != 0 {
		return e
	}
	return nil
}

func (c *siliconflowVoiceCloner) do(ctx context.Context, method, path string, body []byte, contentType string, header ...string) (*http.Response, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	if c.apiKey == "" {
		return nil, errors.New("siliconflow: no api key")
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("siliconflow request: %w", err)
	}
	return resp, nil
}

// siliconflowSpeechRequest is the body of POST /audio/speech.
type siliconflowSpeechRequest struct {
	Model      string                 `json:"model"`
	Input      string                 `json:"input"`
	Voice      string                 `json:"voice"`
	References []siliconflowReference `json:"references"`
}

// siliconflowReference is the sample, as a WAV data URL. No text: the
// provider's documents ask for the reference's words, IndexTTS-2 does not
// read them, and the gateway has none.
type siliconflowReference struct {
	Audio string `json:"audio"`
}

// siliconflowError is a failed provider call. Nothing wraps
// biz.ErrVoiceClonerRejected until a code is known to say the sample
// itself was refused (siliconflowSampleRefused): every other answer may
// pass later, an unknown code included.
type siliconflowError struct {
	httpStatus int
	code       int
	message    string
}

func newSiliconflowError(httpStatus int, body []byte) *siliconflowError {
	e := &siliconflowError{httpStatus: httpStatus}
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &out) == nil && (out.Code != 0 || out.Message != "") {
		e.code, e.message = out.Code, out.Message
	} else {
		e.message = string(body)
	}
	e.message = truncateMessage(strings.TrimSpace(e.message), voiceProviderMaxErrorBytes)
	return e
}

func (e *siliconflowError) Error() string {
	if e.code != 0 {
		return fmt.Sprintf("siliconflow code %d: %s", e.code, e.message)
	}
	return fmt.Sprintf("siliconflow http %d: %s", e.httpStatus, e.message)
}

func (e *siliconflowError) unauthorized() bool {
	return e.httpStatus == http.StatusUnauthorized || e.code == siliconflowUnauthorizedCode
}

func (e *siliconflowError) Unwrap() error {
	if siliconflowSampleRefused[e.code] {
		return biz.ErrVoiceClonerRejected
	}
	return nil
}

// asProviderError names what a connectivity test should tell the
// operator: a bad key, an account the platform will not serve, or a model
// the account is not given.
func (e *siliconflowError) asProviderError() error {
	if e.unauthorized() {
		return fmt.Errorf("%w: %w", biz.ErrVoiceProviderUnauthorized, e)
	}
	if e.code == siliconflowModelDisabledCode {
		return fmt.Errorf("%w: %w", biz.ErrVoiceProviderResourceNotGranted, e)
	}
	if e.httpStatus == http.StatusForbidden {
		return fmt.Errorf("%w: %w", biz.ErrVoiceProviderAccountUnavailable, e)
	}
	return e
}
