package biz

import (
	"encoding/json"
	"fmt"
	"strings"
)

// --- Typed /v0/ Request DTOs (aligned with docs/suno-v0/mcp-v0-openapi.json) ---

// V0CreateAudioRequest is the request body for POST /v0/audio.
type V0CreateAudioRequest struct {
	Description       *string        `json:"description,omitempty"`
	Style             *string        `json:"style,omitempty"`
	NegativeStyle     *string        `json:"negative_style,omitempty"`
	Lyrics            *string        `json:"lyrics,omitempty"`
	Title             *string        `json:"title,omitempty"`
	Model             *string        `json:"model,omitempty"`
	Instrumental      *bool          `json:"instrumental,omitempty"`
	MaxMode           *bool          `json:"max_mode,omitempty"`
	Duration          *int           `json:"duration,omitempty"`
	DurationGuidance  *bool          `json:"duration_guidance,omitempty"`
	DurationStrict    *bool          `json:"duration_strict,omitempty"`
	VocalGender       *string        `json:"vocal_gender,omitempty"`
	VoiceID           *string        `json:"voice_id,omitempty"`
	MIDIUploadID      *string        `json:"midi_upload_id,omitempty"`
	ReferenceAudioIDs []string       `json:"reference_audio_ids,omitempty"`
	Controls          map[string]any `json:"controls,omitempty"`
	WorkspaceID       *string        `json:"workspace_id,omitempty"`
	IdempotencyKey    *string        `json:"idempotency_key,omitempty"`
}

// V0PatchAudioRequest is the request body for PATCH /v0/audio/{id}.
type V0PatchAudioRequest struct {
	Title   *string `json:"title,omitempty"`
	Caption *string `json:"caption,omitempty"`
	Lyrics  *string `json:"lyrics,omitempty"`
}

// V0DownloadAudioRequest is the request body for POST /v0/audio/{id}/download.
type V0DownloadAudioRequest struct {
	Format  string `json:"format,omitempty"`
	Confirm *bool  `json:"confirm,omitempty"`
}

// V0CoverAudioRequest is the request body for POST /v0/audio/{id}/covers.
type V0CoverAudioRequest struct {
	Style          *string        `json:"style,omitempty"`
	NegativeStyle  *string        `json:"negative_style,omitempty"`
	Lyrics         *string        `json:"lyrics,omitempty"`
	Title          *string        `json:"title,omitempty"`
	Model          *string        `json:"model,omitempty"`
	MaxMode        *bool          `json:"max_mode,omitempty"`
	Duration       *int           `json:"duration,omitempty"`
	VoiceID        *string        `json:"voice_id,omitempty"`
	Controls       map[string]any `json:"controls,omitempty"`
	WorkspaceID    *string        `json:"workspace_id,omitempty"`
	IdempotencyKey *string        `json:"idempotency_key,omitempty"`
}

// V0ExtendAudioRequest is the request body for POST /v0/audio/{id}/extensions.
type V0ExtendAudioRequest struct {
	ContinueAt     *float64       `json:"continue_at"`
	Style          *string        `json:"style,omitempty"`
	NegativeStyle  *string        `json:"negative_style,omitempty"`
	Lyrics         *string        `json:"lyrics,omitempty"`
	Title          *string        `json:"title,omitempty"`
	Model          *string        `json:"model,omitempty"`
	Instrumental   *bool          `json:"instrumental,omitempty"`
	MaxMode        *bool          `json:"max_mode,omitempty"`
	Duration       *int           `json:"duration,omitempty"`
	VoiceID        *string        `json:"voice_id,omitempty"`
	Controls       map[string]any `json:"controls,omitempty"`
	WorkspaceID    *string        `json:"workspace_id,omitempty"`
	IdempotencyKey *string        `json:"idempotency_key,omitempty"`
}

// V0FullSongRequest is the request body for POST /v0/audio/{id}/full-song.
type V0FullSongRequest struct {
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
}

// V0MashupAudioRequest is the request body for POST /v0/audio/{id}/mashups.
type V0MashupAudioRequest struct {
	AdditionalAudioID string         `json:"additional_audio_id"`
	Style             *string        `json:"style,omitempty"`
	NegativeStyle     *string        `json:"negative_style,omitempty"`
	Lyrics            *string        `json:"lyrics,omitempty"`
	Title             *string        `json:"title,omitempty"`
	Model             *string        `json:"model,omitempty"`
	MaxMode           *bool          `json:"max_mode,omitempty"`
	Duration          *int           `json:"duration,omitempty"`
	Controls          map[string]any `json:"controls,omitempty"`
	WorkspaceID       *string        `json:"workspace_id,omitempty"`
	IdempotencyKey    *string        `json:"idempotency_key,omitempty"`
}

// V0CreateStemsRequest is the request body for POST /v0/audio/{id}/stems.
type V0CreateStemsRequest struct {
	Mode           string  `json:"mode"`
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
}

// V0CreateSoundsRequest is the request body for POST /v0/sounds.
type V0CreateSoundsRequest struct {
	Description    string  `json:"description"`
	Title          *string `json:"title,omitempty"`
	Key            *string `json:"key,omitempty"`
	Tempo          *int    `json:"tempo,omitempty"`
	Loop           *bool   `json:"loop,omitempty"`
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
}

// V0CreateSpeechRequest is the request body for POST /v0/speech.
type V0CreateSpeechRequest struct {
	Script           *string `json:"script,omitempty"`
	Prompt           *string `json:"prompt,omitempty"`
	Style            *string `json:"style,omitempty"`
	NegativeStyle    *string `json:"negative_style,omitempty"`
	Title            *string `json:"title,omitempty"`
	BackingMusic     *bool   `json:"backing_music,omitempty"`
	Duration         *int    `json:"duration,omitempty"`
	DurationGuidance *bool   `json:"duration_guidance,omitempty"`
	DurationStrict   *bool   `json:"duration_strict,omitempty"`
	VocalGender      *string `json:"vocal_gender,omitempty"`
	VoiceID          *string `json:"voice_id,omitempty"`
	WorkspaceID      *string `json:"workspace_id,omitempty"`
	IdempotencyKey   *string `json:"idempotency_key,omitempty"`
}

// V0UploadSessionRequest is the request body for POST /v0/audio/upload-sessions.
type V0UploadSessionRequest struct {
	Title     *string        `json:"title,omitempty"`
	Extension *string        `json:"extension,omitempty"`
	File      map[string]any `json:"file,omitempty"`
}

// V0UploadSessionCompleteRequest is the request body for POST /v0/audio/upload-sessions/{id}/complete.
type V0UploadSessionCompleteRequest struct {
	Title *string `json:"title,omitempty"`
}

// V0MIDIUploadRequest is the request body for POST /v0/midi/uploads.
type V0MIDIUploadRequest struct {
	Filename *string        `json:"filename,omitempty"`
	File     map[string]any `json:"file,omitempty"`
}

// --- Typed /v0/ Response DTOs (live-verified against api.suno.com/v0) ---

// V0SubmissionResponse is returned by async creation endpoints (POST /v0/audio, /v0/speech, covers, etc.).
type V0SubmissionResponse struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at,omitempty"`
}

// V0SoundsResponse is returned by POST /v0/sounds.
type V0SoundsResponse struct {
	ID        string   `json:"id"`
	ClipIDs   []string `json:"clip_ids"`
	Status    string   `json:"status"`
	CreatedAt string   `json:"created_at,omitempty"`
}

// V0AudioMetadata is nested inside GET /v0/audio/{id}.
type V0AudioMetadata struct {
	Description *string  `json:"description"`
	Duration    *float64 `json:"duration"`
	Lyrics      *string  `json:"lyrics"`
	Model       *string  `json:"model"`
	Style       *string  `json:"style"`
	Type        *string  `json:"type"`
}

// V0AudioClipResponse is returned by GET /v0/audio/{id}.
type V0AudioClipResponse struct {
	ID                 string           `json:"id"`
	Title              string           `json:"title"`
	Status             string           `json:"status"`
	CreatedAt          string           `json:"created_at"`
	SongURL            *string          `json:"song_url"`
	CoverImageURL      *string          `json:"cover_image_url"`
	CoverImageLargeURL *string          `json:"cover_image_large_url"`
	Error              *string          `json:"error"`
	Metadata           *V0AudioMetadata `json:"metadata,omitempty"`
}

// V0AudioPatchResponse is returned by PATCH /v0/audio/{id}.
type V0AudioPatchResponse struct {
	ID      string  `json:"id"`
	Title   *string `json:"title,omitempty"`
	Caption *string `json:"caption,omitempty"`
	Lyrics  *string `json:"lyrics,omitempty"`
}

// V0AudioDownloadResponse is returned by POST /v0/audio/{id}/download.
type V0AudioDownloadResponse struct {
	Status           string  `json:"status"`
	Format           string  `json:"format,omitempty"`
	CreditsRemaining *int    `json:"credits_remaining,omitempty"`
	Message          *string `json:"message,omitempty"`
	URL              *string `json:"url,omitempty"`
	DownloadURL      *string `json:"download_url,omitempty"`
}

// V0AudioAnalysisResponse is returned by GET /v0/audio/{id}/analysis.
type V0AudioAnalysisResponse struct {
	AudioID       string   `json:"audio_id"`
	Status        string   `json:"status"`
	BPM           *float64 `json:"bpm"`
	DurationS     *float64 `json:"duration_s"`
	Key           *string  `json:"key"`
	TimeSignature *string  `json:"time_signature"`
	Beats         []any    `json:"beats"`
	Labels        []any    `json:"labels"`
	Sections      []any    `json:"sections"`
	Terms         []any    `json:"terms"`
}

// V0LyricsAlignmentResponse is returned by GET /v0/audio/{id}/lyrics-alignment.
type V0LyricsAlignmentResponse struct {
	AudioID string `json:"audio_id"`
	Status  string `json:"status"`
	Words   []any  `json:"words"`
}

// V0UploadSessionResponse is returned by POST /v0/audio/upload-sessions.
type V0UploadSessionResponse struct {
	ID            string `json:"id"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	UploadPageURL string `json:"upload_page_url,omitempty"`
}

// V0MIDIUploadResponse is returned by POST /v0/midi/uploads.
type V0MIDIUploadResponse struct {
	MIDIUploadID string            `json:"midi_upload_id"`
	MaxBytes     int64             `json:"max_bytes,omitempty"`
	UploadURL    string            `json:"upload_url,omitempty"`
	UploadFields map[string]string `json:"upload_fields,omitempty"`
}

// V0VoiceItem describes one voice in GET /v0/voices.
type V0VoiceItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source,omitempty"`
	IsPublic    bool   `json:"is_public"`
	IsOwned     bool   `json:"is_owned"`
}

// V0VoicesListResponse is returned by GET /v0/voices.
type V0VoicesListResponse struct {
	Voices []V0VoiceItem `json:"voices"`
}

// V0VoiceStatusResponse is returned by our gateway-specific GET /v0/voices/{id}/status.
type V0VoiceStatusResponse struct {
	VoiceID              string `json:"voice_id"`
	Valid                bool   `json:"valid"`
	Reason               string `json:"reason"`
	RequiresReEnrollment bool   `json:"requires_re_enrollment"`
}

// validateV0Request validates the incoming JSON body against the route's typed
// request schema so invalid requests fail fast with 400 invalid_request before
// touching any upstream account.
func validateV0Request(route v0Route, contentType string, body []byte) error {
	if route.reqSchema == "" {
		return nil
	}
	// Multipart uploads (e.g. POST /v0/audio/uploads) are not JSON.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/") {
		return nil
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		trimmed = "{}"
	}
	raw := []byte(trimmed)

	switch route.reqSchema {
	case "audio_create":
		var req V0CreateAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if req.Duration != nil && *req.Duration <= 0 {
			return fmt.Errorf("duration must be positive")
		}
		return nil

	case "audio_patch":
		var req V0PatchAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "audio_download":
		var req V0DownloadAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if req.Format != "" && req.Format != "mp3" && req.Format != "wav" {
			return fmt.Errorf("format must be one of \"mp3\", \"wav\"")
		}
		return nil

	case "audio_cover":
		var req V0CoverAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "audio_extend":
		var req V0ExtendAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if req.ContinueAt == nil || *req.ContinueAt < 0 {
			return fmt.Errorf("continue_at is required and must be >= 0")
		}
		return nil

	case "audio_full_song":
		var req V0FullSongRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "audio_mashup":
		var req V0MashupAudioRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if strings.TrimSpace(req.AdditionalAudioID) == "" {
			return fmt.Errorf("additional_audio_id is required")
		}
		return nil

	case "audio_stems":
		var req V0CreateStemsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if req.Mode != "two" && req.Mode != "twelve" {
			return fmt.Errorf("mode must be one of \"two\", \"twelve\"")
		}
		return nil

	case "sounds_create":
		var req V0CreateSoundsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		if strings.TrimSpace(req.Description) == "" {
			return fmt.Errorf("description is required")
		}
		return nil

	case "speech_create":
		var req V0CreateSpeechRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "upload_session_create":
		var req V0UploadSessionRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "upload_session_complete":
		var req V0UploadSessionCompleteRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil

	case "midi_upload_create":
		var req V0MIDIUploadRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return fmt.Errorf("invalid JSON body: %w", err)
		}
		return nil
	}
	return nil
}

// normalizeV0Response decodes a 2xx upstream response into the route's
// deterministic /v0/ response struct and re-marshals it so clients always see
// a stable contract regardless of whether mcp or oauth fulfilled the call.
func normalizeV0Response(route v0Route, body []byte) []byte {
	if route.respSchema == "" || len(body) == 0 {
		return body
	}
	switch route.respSchema {
	case "submission":
		var out V0SubmissionResponse
		if json.Unmarshal(body, &out) == nil && out.ID != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "sounds":
		var out V0SoundsResponse
		if json.Unmarshal(body, &out) == nil && (out.ID != "" || len(out.ClipIDs) > 0) {
			if out.ClipIDs == nil {
				out.ClipIDs = []string{}
			}
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "audio_clip":
		var out V0AudioClipResponse
		if json.Unmarshal(body, &out) == nil && out.ID != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "audio_patch":
		var out V0AudioPatchResponse
		if json.Unmarshal(body, &out) == nil && out.ID != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "audio_download":
		var out V0AudioDownloadResponse
		if json.Unmarshal(body, &out) == nil && out.Status != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "audio_analysis":
		var out V0AudioAnalysisResponse
		if json.Unmarshal(body, &out) == nil && out.AudioID != "" {
			if out.Beats == nil {
				out.Beats = []any{}
			}
			if out.Labels == nil {
				out.Labels = []any{}
			}
			if out.Sections == nil {
				out.Sections = []any{}
			}
			if out.Terms == nil {
				out.Terms = []any{}
			}
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "lyrics_alignment":
		var out V0LyricsAlignmentResponse
		if json.Unmarshal(body, &out) == nil && out.AudioID != "" {
			if out.Words == nil {
				out.Words = []any{}
			}
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "upload_session":
		var out V0UploadSessionResponse
		if json.Unmarshal(body, &out) == nil && out.ID != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "midi_upload":
		var out V0MIDIUploadResponse
		if json.Unmarshal(body, &out) == nil && out.MIDIUploadID != "" {
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	case "voices_list":
		var out V0VoicesListResponse
		if json.Unmarshal(body, &out) == nil {
			if out.Voices == nil {
				out.Voices = []V0VoiceItem{}
			}
			if b, err := json.Marshal(out); err == nil {
				return b
			}
		}
	}
	return body
}
