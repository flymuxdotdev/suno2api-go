package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type probeClient struct {
	baseURL    string
	apiKey     string
	timeout    time.Duration
	httpClient *http.Client
}

func newProbeClient(baseURL, apiKey string, timeout time.Duration) *probeClient {
	return &probeClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     strings.TrimSpace(apiKey),
		timeout:    timeout,
		httpClient: &http.Client{},
	}
}

func (c *probeClient) requestContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = c.timeout
	}
	if timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

type rawResp struct {
	Status  int
	Header  http.Header
	Body    []byte
	Elapsed time.Duration
}

func (c *probeClient) do(ctx context.Context, method, path string, body any, authOverride *string) (*rawResp, error) {
	var bodyReader io.Reader
	contentType := ""
	if body != nil {
		switch v := body.(type) {
		case []byte:
			bodyReader = bytes.NewReader(v)
			contentType = "application/json"
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("marshal request: %w", err)
			}
			bodyReader = bytes.NewReader(raw)
			contentType = "application/json"
		}
	}
	reqCtx, cancel := c.requestContext(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	tok := c.apiKey
	if authOverride != nil {
		tok = *authOverride
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return &rawResp{
		Status:  resp.StatusCode,
		Header:  resp.Header.Clone(),
		Body:    raw,
		Elapsed: elapsed,
	}, nil
}

func (c *probeClient) doMultipart(ctx context.Context, path, fileField, filename string, fileBytes []byte, fields map[string]string) (*rawResp, error) {
	return c.doMultipartWithTimeout(ctx, c.timeout, path, fileField, filename, fileBytes, fields)
}

func (c *probeClient) doMultipartWithTimeout(ctx context.Context, timeout time.Duration, path, fileField, filename string, fileBytes []byte, fields map[string]string) (*rawResp, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	part, err := w.CreateFormFile(fileField, filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(fileBytes); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	reqCtx, cancel := c.requestContext(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return &rawResp{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: raw, Elapsed: elapsed}, nil
}

func (c *probeClient) fetchMedia(ctx context.Context, targetURL string, maxBytes int64) ([]byte, string, error) {
	reqCtx, cancel := c.requestContext(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, "", fmt.Errorf("media GET %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, "", err
	}
	return raw, resp.Header.Get("Content-Type"), nil
}

// fetchMediaPrefix fetches up to maxBytes of targetURL using an HTTP Range
// request when supported, returning the prefix bytes, Content-Type, and the
// full object size (or -1 if unknown). This avoids pulling multi-dozen-MiB
// lossless WAV files across slow links just to inspect their headers.
func (c *probeClient) fetchMediaPrefix(ctx context.Context, targetURL string, maxBytes int64) ([]byte, string, int64, error) {
	reqCtx, cancel := c.requestContext(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", -1, err
	}
	if maxBytes > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxBytes-1))
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", -1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, "", -1, fmt.Errorf("media GET %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, "", -1, err
	}
	totalBytes := resp.ContentLength
	if resp.StatusCode == http.StatusPartialContent {
		if total := parseContentRangeTotal(resp.Header.Get("Content-Range")); total > 0 {
			totalBytes = total
		}
	}
	return raw, resp.Header.Get("Content-Type"), totalBytes, nil
}

func parseContentRangeTotal(h string) int64 {
	// e.g. "bytes 0-65535/42106880"
	slash := strings.LastIndexByte(h, '/')
	if slash < 0 || slash+1 >= len(h) {
		return -1
	}
	total, err := strconv.ParseInt(strings.TrimSpace(h[slash+1:]), 10, 64)
	if err != nil || total <= 0 {
		return -1
	}
	return total
}

// --- Common /v0/ response types ---

type v0ErrorBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type v0SubmissionResp struct {
	TaskID    string `json:"task_id"`
	ID        string `json:"id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

func (s v0SubmissionResp) effectiveID() string {
	if s.TaskID != "" {
		return s.TaskID
	}
	return s.ID
}

type v0ClipResp struct {
	ID                 string         `json:"id"`
	Title              string         `json:"title"`
	Status             string         `json:"status"`
	AudioURL           *string        `json:"audio_url"`
	CoverImageURL      *string        `json:"cover_image_url"`
	CoverImageLargeURL *string        `json:"cover_image_large_url"`
	Error              *string        `json:"error"`
	Metadata           v0ClipMetadata `json:"metadata"`
}

type v0ClipMetadata struct {
	Description *string  `json:"description"`
	Duration    *float64 `json:"duration"`
	Lyrics      *string  `json:"lyrics"`
	Model       *string  `json:"model"`
	Style       *string  `json:"style"`
	Type        string   `json:"type"`
}

type v0StemGroupResp struct {
	ID            string `json:"id"`
	SourceAudioID string `json:"source_audio_id"`
	Mode          string `json:"mode"`
	Status        string `json:"status"`
	Stems         []struct {
		Name     string  `json:"name"`
		AudioID  string  `json:"audio_id"`
		Take     int     `json:"take"`
		Status   string  `json:"status"`
		Duration float64 `json:"duration"`
		AudioURL *string `json:"audio_url"`
	} `json:"stems"`
}

type v0MIDINote struct {
	Pitch    int     `json:"pitch"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Velocity float64 `json:"velocity"`
}

type v0MIDIResp struct {
	Status      string  `json:"status"`
	Message     *string `json:"message"`
	URL         *string `json:"url"`
	ExpiresAt   *string `json:"expires_at"`
	Instruments []struct {
		Name      string       `json:"name"`
		Program   int          `json:"program"`
		IsDrum    bool         `json:"is_drum"`
		NoteCount int          `json:"note_count"`
		Notes     []v0MIDINote `json:"notes"`
	} `json:"instruments"`
}

type v0VoiceResp struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Source     string  `json:"source"`
	RootClipID *string `json:"root_clip_id"`
	ImageURL   *string `json:"image_url"`
	Status     string  `json:"status"`
}

type v0TaskResp struct {
	ID         string            `json:"id"`
	Status     string            `json:"status"`
	Operation  string            `json:"operation"`
	Error      *string           `json:"error"`
	Clips      []v0ClipResp      `json:"clips"`
	Stems      *v0StemGroupResp  `json:"stems"`
	MIDI       *v0MIDIResp       `json:"midi"`
	Voice      *v0VoiceResp      `json:"voice"`
	MIDIUpload *v0MIDIUploadResp `json:"midi_upload"`
}

type v0DownloadResp struct {
	Status    string  `json:"status"`
	Format    string  `json:"format"`
	Message   *string `json:"message"`
	URL       *string `json:"url"`
	ExpiresAt *string `json:"expires_at"`
}

func (c *probeClient) pollTask(ctx context.Context, taskID string, timeout time.Duration) (*v0TaskResp, error) {
	deadline := time.Now().Add(timeout)
	interval := 2 * time.Second
	for {
		resp, err := c.do(ctx, http.MethodGet, "/v0/tasks/"+taskID, nil, nil)
		if err != nil {
			return nil, fmt.Errorf("poll task %s: %w", taskID, err)
		}
		if resp.Status != http.StatusOK {
			return nil, fmt.Errorf("poll task %s HTTP %d: %s", taskID, resp.Status, compactBody(resp.Body))
		}
		var task v0TaskResp
		if err := json.Unmarshal(resp.Body, &task); err != nil {
			return nil, fmt.Errorf("decode task %s: %w", taskID, err)
		}
		switch task.Status {
		case "complete":
			return &task, nil
		case "error", "failed", "unknown":
			errMsg := ""
			if task.Error != nil {
				errMsg = *task.Error
			}
			return &task, fmt.Errorf("task %s ended with status=%s error=%q", taskID, task.Status, errMsg)
		}
		if time.Now().After(deadline) {
			return &task, fmt.Errorf("task %s timed out after %v (last status=%s)", taskID, timeout, task.Status)
		}
		select {
		case <-ctx.Done():
			return &task, ctx.Err()
		case <-time.After(interval):
		}
		if interval < 4*time.Second {
			interval += 500 * time.Millisecond
		}
	}
}

func (c *probeClient) verifyAudioURL(ctx context.Context, audioURL string) (string, error) {
	return c.verifyAudioFormatURL(ctx, audioURL, "")
}

func (c *probeClient) verifyAudioFormatURL(ctx context.Context, audioURL, wantFmt string) (string, error) {
	if strings.TrimSpace(audioURL) == "" {
		return "", fmt.Errorf("empty audio_url")
	}
	raw, ct, err := c.fetchMedia(ctx, audioURL, 64<<10)
	if err != nil {
		return "", err
	}
	if len(raw) < 12 {
		return "", fmt.Errorf("audio payload too small (%d bytes)", len(raw))
	}
	kind := detectMediaMagic(raw)
	if kind == "unknown" {
		return "", fmt.Errorf("unrecognized audio header (ct=%q, first8=%x)", ct, raw[:8])
	}
	switch wantFmt {
	case "mp3":
		if kind != "mp3(id3)" && kind != "mp3" {
			return "", fmt.Errorf("expected MP3 payload, got %s (ct=%q, first8=%x)", kind, ct, raw[:8])
		}
	case "m4a":
		if kind != "m4a/mp4" {
			return "", fmt.Errorf("expected M4A/MP4 payload, got %s (ct=%q, first8=%x)", kind, ct, raw[:8])
		}
	case "wav":
		if kind != "wav" {
			return "", fmt.Errorf("expected WAV payload, got %s (ct=%q, first8=%x)", kind, ct, raw[:8])
		}
	}
	return fmt.Sprintf("%s (ct=%s)", kind, ct), nil
}

func (c *probeClient) verifyImageURL(ctx context.Context, imageURL string) (string, error) {
	if strings.TrimSpace(imageURL) == "" {
		return "", fmt.Errorf("empty image_url")
	}
	raw, ct, err := c.fetchMedia(ctx, imageURL, 64<<10)
	if err != nil {
		return "", err
	}
	if len(raw) < 12 {
		return "", fmt.Errorf("image payload too small (%d bytes)", len(raw))
	}
	kind := detectMediaMagic(raw)
	if kind != "jpeg" && kind != "png" && kind != "webp" {
		return "", fmt.Errorf("unrecognized image header (ct=%q, first8=%x)", ct, raw[:8])
	}
	return fmt.Sprintf("%s (ct=%s)", kind, ct), nil
}

func verifyWAVHeader(raw []byte, totalBytes int64) (string, error) {
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return "", fmt.Errorf("invalid RIFF/WAVE header (len=%d)", len(raw))
	}
	audioFmt := binary.LittleEndian.Uint16(raw[20:22])
	channels := binary.LittleEndian.Uint16(raw[22:24])
	sampleRate := binary.LittleEndian.Uint32(raw[24:28])
	byteRate := binary.LittleEndian.Uint32(raw[28:32])
	bps := binary.LittleEndian.Uint16(raw[34:36])
	if audioFmt != 1 || channels < 1 || sampleRate < 8000 || bps != 16 || byteRate == 0 {
		return "", fmt.Errorf("unexpected WAV params: fmt=%d ch=%d sr=%d bps=%d", audioFmt, channels, sampleRate, bps)
	}
	size := totalBytes
	if size <= 0 {
		if riffSize := binary.LittleEndian.Uint32(raw[4:8]); riffSize != 0xFFFFFFFF && riffSize > 36 {
			size = int64(riffSize) + 8
		} else {
			size = int64(len(raw))
		}
	}
	if size <= 44 {
		return "", fmt.Errorf("empty WAV audio payload (size=%d)", size)
	}
	dur := float64(size-44) / float64(byteRate)
	return fmt.Sprintf("%.2f MiB, %dHz %dch %dbit, %.1fs", float64(size)/(1024*1024), sampleRate, channels, bps, dur), nil
}

func detectMediaMagic(b []byte) string {
	switch {
	case len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "wav"
	case len(b) >= 8 && string(b[4:8]) == "ftyp":
		return "m4a/mp4"
	case len(b) >= 3 && string(b[0:3]) == "ID3":
		return "mp3(id3)"
	case len(b) >= 2 && b[0] == 0xFF && (b[1]&0xE0) == 0xE0:
		if (b[1]>>1)&3 == 0 {
			return "aac(adts)"
		}
		return "mp3"
	case len(b) >= 4 && string(b[0:4]) == "OggS":
		return "ogg"
	case len(b) >= 4 && string(b[0:4]) == "MThd":
		return "midi"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case len(b) >= 4 && string(b[0:4]) == "\x89PNG":
		return "png"
	case len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	default:
		return "unknown"
	}
}

func compactBody(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

func checkErrorShape(body []byte, wantCode string) error {
	var e v0ErrorBody
	if err := json.Unmarshal(body, &e); err != nil {
		return fmt.Errorf("error body is not JSON: %s", compactBody(body))
	}
	if strings.TrimSpace(e.Error) == "" || strings.TrimSpace(e.Code) == "" {
		return fmt.Errorf("error body missing error/code fields: %s", compactBody(body))
	}
	if wantCode != "" && e.Code != wantCode {
		return fmt.Errorf("error code = %q; want %q (body=%s)", e.Code, wantCode, compactBody(body))
	}
	return nil
}

type v0FileResp struct {
	ID       string  `json:"id"`
	Status   string  `json:"status"`
	Filename string  `json:"filename"`
	Size     int64   `json:"size"`
	Error    *string `json:"error"`
}

type v0MIDIUploadResp struct {
	MIDIUploadID string `json:"midi_upload_id"`
}

func decodeFileResp(resp *rawResp) (*v0FileResp, error) {
	if resp.Status != http.StatusOK && resp.Status != http.StatusCreated {
		return nil, fmt.Errorf("file HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	var f v0FileResp
	if err := json.Unmarshal(resp.Body, &f); err != nil {
		return nil, fmt.Errorf("decode file: %w (%s)", err, compactBody(resp.Body))
	}
	if f.ID == "" {
		return nil, fmt.Errorf("empty file id: %s", compactBody(resp.Body))
	}
	return &f, nil
}

// uploadFile stores data through POST /v0/files as multipart/form-data.
func (c *probeClient) uploadFile(ctx context.Context, filename string, data []byte) (*v0FileResp, error) {
	return c.uploadFileWithTimeout(ctx, c.timeout, filename, data)
}

// uploadFileWithTimeout stores data through POST /v0/files with an explicit
// per-request timeout (e.g. for large multi-dozen-MiB uploads over slow links).
func (c *probeClient) uploadFileWithTimeout(ctx context.Context, timeout time.Duration, filename string, data []byte) (*v0FileResp, error) {
	resp, err := c.doMultipartWithTimeout(ctx, timeout, "/v0/files", "file", filename, data, nil)
	if err != nil {
		return nil, err
	}
	return decodeFileResp(resp)
}

// waitFileReady polls GET /v0/files/{id} until the file is ready.
func (c *probeClient) waitFileReady(ctx context.Context, id string, timeout time.Duration) (*v0FileResp, error) {
	deadline := time.Now().Add(timeout)
	for {
		resp, err := c.do(ctx, http.MethodGet, "/v0/files/"+id, nil, nil)
		if err != nil {
			return nil, err
		}
		f, err := decodeFileResp(resp)
		if err != nil {
			return nil, err
		}
		switch f.Status {
		case "ready":
			return f, nil
		case "error":
			msg := ""
			if f.Error != nil {
				msg = *f.Error
			}
			return f, fmt.Errorf("file %s failed: %s", id, msg)
		}
		if time.Now().After(deadline) {
			return f, fmt.Errorf("file %s not ready after %v (status=%s)", id, timeout, f.Status)
		}
		select {
		case <-ctx.Done():
			return f, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// deleteFile deletes a file and checks it is gone: DELETE answers 200 and a
// GET after it answers 404 file_not_found.
func (c *probeClient) deleteFile(ctx context.Context, id string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/v0/files/"+id, nil, nil)
	if err != nil {
		return err
	}
	if resp.Status != http.StatusOK {
		return fmt.Errorf("DELETE file %s HTTP %d: %s", id, resp.Status, compactBody(resp.Body))
	}
	resp, err = c.do(ctx, http.MethodGet, "/v0/files/"+id, nil, nil)
	if err != nil {
		return err
	}
	if resp.Status != http.StatusNotFound {
		return fmt.Errorf("GET deleted file %s HTTP %d; want 404 (%s)", id, resp.Status, compactBody(resp.Body))
	}
	return checkErrorShape(resp.Body, "file_not_found")
}

// dropFile deletes a probe file on the way out of a case that failed
// before it could delete it, ignoring errors.
func (c *probeClient) dropFile(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = c.do(ctx, http.MethodDelete, "/v0/files/"+id, nil, nil)
}

// expectError checks a refusal's HTTP status and error code.
func expectError(resp *rawResp, status int, code string) error {
	if resp.Status != status {
		return fmt.Errorf("HTTP %d; want %d %s (%s)", resp.Status, status, code, compactBody(resp.Body))
	}
	return checkErrorShape(resp.Body, code)
}
