package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxAudioWaitIDs = 12

type ClipIDInput struct {
	ID string `json:"id" jsonschema:"Audio clip ID."`
}

type AudioWaitInput struct {
	ID    string   `json:"id,omitempty" jsonschema:"Single audio clip ID to wait for."`
	IDs   []string `json:"ids,omitempty" jsonschema:"List of audio clip IDs to wait for together (at most 12)."`
	Until string   `json:"until,omitempty" jsonschema:"Stop condition: 'playable' (default, returns once streaming or complete) or 'complete' (waits for finished files)."`
}

type FileCreateInput struct {
	FileURL string `json:"file_url" jsonschema:"Public http(s) link to download the file from (at most 80 MiB)."`
}

type FileIDInput struct {
	ID string `json:"id" jsonschema:"File ID returned by file-create."`
}

type AudioUploadInput struct {
	FileID  string `json:"file_id,omitempty" jsonschema:"A ready file's ID, from file-create. Provide either file_id or file_url."`
	FileURL string `json:"file_url,omitempty" jsonschema:"Public http(s) link to download the audio file from (at most 80 MiB). Provide either file_id or file_url."`
	Title   string `json:"title,omitempty" jsonschema:"Title of the uploaded clip. Everything from the first dot on is dropped."`
}

type MIDIUploadInput struct {
	FileID  string `json:"file_id,omitempty" jsonschema:"A ready file's ID holding a MIDI score (at most 256 KiB), from file-create. Provide either file_id or file_url."`
	FileURL string `json:"file_url,omitempty" jsonschema:"Public http(s) link to download the MIDI score from (at most 256 KiB). Provide either file_id or file_url."`
}

type VoiceRetrieveInput struct {
	ID string `json:"id" jsonschema:"Voice ID."`
}

type VoicePhraseInput struct {
	Language string `json:"language,omitempty" jsonschema:"Short lowercase language code such as 'zh' or 'en' (defaults to 'zh')."`
}

type VoiceCreateInput struct {
	FileID              string   `json:"file_id,omitempty" jsonschema:"Ready file ID of the source vocal recording (at least 10 s), from file-create. Provide either file_id or file_url."`
	FileURL             string   `json:"file_url,omitempty" jsonschema:"Public http(s) link to the source vocal recording (10-30 s, at most 10 MB). Provide either file_id or file_url."`
	VerificationFileID  string   `json:"verification_file_id,omitempty" jsonschema:"Ready file ID of the spoken verification phrase recording, from file-create. Provide either verification_file_id or verification_file_url."`
	VerificationFileURL string   `json:"verification_file_url,omitempty" jsonschema:"Public http(s) link to the spoken verification phrase recording (at most 30 s, 10 MB). Provide either verification_file_id or verification_file_url."`
	PhraseID            string   `json:"phrase_id" jsonschema:"Short-lived phrase_id returned by voice-phrase."`
	Name                string   `json:"name" jsonschema:"Display name of the reusable voice."`
	Description         string   `json:"description,omitempty" jsonschema:"Optional description of the voice."`
	VocalStartS         *float64 `json:"vocal_start_s,omitempty" jsonschema:"Optional start offset in seconds within the source recording."`
	VocalEndS           *float64 `json:"vocal_end_s,omitempty" jsonschema:"Optional end offset in seconds within the source recording (at most 30 s span)."`
	UserInputStyles     string   `json:"user_input_styles,omitempty" jsonschema:"Optional style tags characterizing the voice."`
	SingerSkillLevel    string   `json:"singer_skill_level,omitempty" jsonschema:"Optional singer skill level label."`
}

func registerDirectTools(srv *mcp.Server, client *upstreamClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-retrieve",
		Title:       "Retrieve audio clip",
		Description: "Fetch a single audio clip and its metadata by clip ID.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in ClipIDInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/audio/"+id, "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-wait",
		Title:       "Wait for audio clip(s)",
		Description: "Wait for one clip (id) or up to 12 clips (ids) until playable ('streaming'/'complete') or 'complete'/'error', or until the ~50s wait window elapses. With ids, returns {status, clips}: status is the least advanced pending clip's status while any is pending, else 'complete', 'streaming', 'partial' (some clips failed) or 'error' (all failed).",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioWaitInput) (*mcp.CallToolResult, any, error) {
		return handleAudioWait(ctx, req, client, in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-analysis",
		Title:       "Analyze audio clip",
		Description: "Get musical analysis (BPM, key, beats, sections, labels, terms) for an audio clip.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in ClipIDInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/audio/"+id+"/analysis", "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-lyrics-alignment",
		Title:       "Get lyrics alignment",
		Description: "Get word-level lyrics timestamps for an audio clip.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in ClipIDInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/audio/"+id+"/lyrics-alignment", "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-waveform",
		Title:       "Get audio waveform",
		Description: "Get normalized waveform amplitude samples for an audio clip.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in ClipIDInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/audio/"+id+"/waveform", "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "file-create",
		Title:       "Store a file",
		Description: "Store a file for audio-upload and midi-upload, which take its id as file_id. The server downloads file_url at once: the file is processing until it is ready or error, so file-retrieve until status is ready. A local file is uploaded outside MCP, as multipart/form-data to POST /v0/files.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in FileCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/files", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "file-retrieve",
		Title:       "Retrieve file",
		Description: "Get a stored file's status: processing, ready (usable) or error.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in FileIDInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/files/"+id, "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-upload",
		Title:       "Upload audio to Suno",
		Description: "Upload an audio file (file_id from file-create, or direct public file_url) to Suno as a clip. Returns an async task_id; call task-wait to get the uploaded clip, whose id can be used to cover, extend or remix it.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioUploadInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/uploads", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "midi-upload",
		Title:       "Upload a MIDI score to Suno",
		Description: "Upload a MIDI score (file_id from file-create, or direct public file_url) to Suno. Returns an async task_id; call task-wait and pass its midi_upload.midi_upload_id to audio-create.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in MIDIUploadInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/midi/uploads", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "voice-retrieve",
		Title:       "Retrieve voice",
		Description: "Look up a voice by ID.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in VoiceRetrieveInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/voices/"+id, "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "voice-phrase",
		Title:       "Get voice verification phrase",
		Description: "Fetch a short-lived voice verification phrase to read aloud (Step 1 of voice creation). Pass the returned phrase_id to voice-create.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in VoicePhraseInput) (*mcp.CallToolResult, any, error) {
		path := "/v0/voices/phrase"
		if lang := strings.TrimSpace(in.Language); lang != "" {
			q := url.Values{}
			q.Set("language", lang)
			path += "?" + q.Encode()
		}
		return client.callTool(ctx, req, http.MethodGet, path, "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "voice-create",
		Title:       "Create voice from recordings",
		Description: "Enrol a reusable voice from a source vocal recording (file_id or file_url) and verification phrase recording (verification_file_id or verification_file_url) (Step 2 of voice creation). Returns an async task_id; poll with task-wait to obtain the created voice ID.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in VoiceCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/voices", "", in)
	})
}

func handleAudioWait(ctx context.Context, req *mcp.CallToolRequest, client *upstreamClient, in AudioWaitInput) (*mcp.CallToolResult, any, error) {
	authHeader, err := extractBearerAuth(req)
	if err != nil {
		return toolErrorResult(err.Error()), nil, nil
	}

	batchMode := len(in.IDs) > 0
	var rawIDs []string
	if batchMode {
		if strings.TrimSpace(in.ID) != "" {
			return toolErrorResult("provide either id or ids, not both"), nil, nil
		}
		if len(in.IDs) > maxAudioWaitIDs {
			return toolErrorResult(fmt.Sprintf("ids accepts at most %d clip IDs per call", maxAudioWaitIDs)), nil, nil
		}
		rawIDs = in.IDs
	} else {
		if strings.TrimSpace(in.ID) == "" {
			return toolErrorResult("either id or ids is required"), nil, nil
		}
		rawIDs = []string{in.ID}
	}

	escapedIDs := make([]string, len(rawIDs))
	for i, raw := range rawIDs {
		escaped, err := requirePathID("id", raw)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		escapedIDs[i] = escaped
	}

	until := strings.ToLower(strings.TrimSpace(in.Until))
	if until == "" {
		until = "playable"
	}
	if until != "playable" && until != "complete" {
		return toolErrorResult(fmt.Sprintf("invalid until %q: must be 'playable' or 'complete'", in.Until)), nil, nil
	}

	type clipWait struct {
		id       string
		snapshot map[string]any // last 2xx body, nil before the first
		failure  string         // a final refusal, or the last transient error
		settled  bool
	}
	waits := make([]*clipWait, len(rawIDs))
	for i, raw := range rawIDs {
		waits[i] = &clipWait{id: strings.TrimSpace(raw)}
	}

	deadline := time.Now().Add(client.waitTimeout)
	for {
		for i, w := range waits {
			if w.settled {
				continue
			}
			statusCode, body, err := client.pollOnce(ctx, deadline, "/v0/audio/"+escapedIDs[i], authHeader)
			if ctx.Err() != nil {
				return waitCancelled(ctx), nil, nil
			}
			switch {
			case err != nil:
				// Transient: keep the last snapshot and try again.
				w.failure = err.Error()
			case transientUpstreamStatus(statusCode):
				w.failure = formatUpstreamError(statusCode, body)
			case statusCode < 200 || statusCode >= 300:
				msg := formatUpstreamError(statusCode, body)
				if !batchMode {
					return toolErrorResult(msg), nil, nil
				}
				w.snapshot, w.failure, w.settled = nil, msg, true
			default:
				var obj map[string]any
				if err := json.Unmarshal(body, &obj); err != nil {
					if !batchMode {
						return textResult(body), nil, nil
					}
					w.snapshot, w.failure, w.settled = nil, "invalid JSON response", true
					continue
				}
				w.snapshot, w.failure = obj, ""
				w.settled = isTaskSettled(body, until)
			}
		}

		allSettled := true
		for _, w := range waits {
			allSettled = allSettled && w.settled
		}
		if allSettled || !waitNextPoll(ctx, deadline, client.pollInterval) {
			break
		}
	}
	if ctx.Err() != nil {
		return waitCancelled(ctx), nil, nil
	}

	if !batchMode {
		w := waits[0]
		if w.snapshot == nil {
			return toolErrorResult(w.failure), nil, nil
		}
		return jsonResult(w.snapshot), nil, nil
	}

	clips := make([]map[string]any, len(waits))
	settled := make([]bool, len(waits))
	for i, w := range waits {
		if w.snapshot != nil {
			clips[i] = w.snapshot
		} else {
			clips[i] = map[string]any{"id": w.id, "error": w.failure}
		}
		settled[i] = w.settled
	}
	return jsonResult(map[string]any{
		"status": audioWaitBatchStatus(clips, settled),
		"clips":  clips,
	}), nil, nil
}

// audioWaitBatchStatus sums up a batch so its top-level status never claims
// more than every clip reached. While a clip is still pending it is the
// least advanced pending status ("unknown" for a clip never read). Once all
// have settled it is "complete" (or "streaming" when some only became
// playable), "error" when every clip failed, and "partial" when some did.
func audioWaitBatchStatus(clips []map[string]any, settled []bool) string {
	clipStatus := func(c map[string]any) string {
		// A clip body always carries "error", null unless the clip failed.
		if e, ok := c["error"]; ok && e != nil {
			return "error"
		}
		if st, ok := c["status"].(string); ok && strings.TrimSpace(st) != "" {
			return strings.ToLower(strings.TrimSpace(st))
		}
		return "unknown"
	}

	// How far a pending clip has come; a status not listed counts as unknown.
	progress := map[string]int{"unknown": 0, "submitted": 1, "queued": 2, "streaming": 3}
	pending := ""
	for i, c := range clips {
		if settled[i] {
			continue
		}
		st := clipStatus(c)
		if st == "error" {
			st = "unknown" // a transient failure: still being waited for
		}
		if pending == "" || progress[st] < progress[pending] {
			pending = st
		}
	}
	if pending != "" {
		return pending
	}

	failed, streaming := 0, false
	for _, c := range clips {
		switch clipStatus(c) {
		case "error":
			failed++
		case "streaming":
			streaming = true
		}
	}
	switch {
	case failed == len(clips):
		return "error"
	case failed > 0:
		return "partial"
	case streaming:
		return "streaming"
	default:
		return "complete"
	}
}
