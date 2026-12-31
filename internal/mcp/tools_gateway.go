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

func boolPtr(v bool) *bool { return &v }

func readOnlyAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}
}

func createAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  false,
		OpenWorldHint:   boolPtr(false),
	}
}

// GenerationControls holds optional music generation slider controls.
type GenerationControls struct {
	AudioInfluence *float64 `json:"audio_influence,omitempty" jsonschema:"How strongly to follow the source audio (0 to 1)."`
	StyleInfluence *float64 `json:"style_influence,omitempty" jsonschema:"How strongly to adhere to the style tags (0 to 1)."`
	Variety        *int     `json:"variety,omitempty" jsonschema:"Variation across takes (whole number 0 to 4)."`
	Weirdness      *float64 `json:"weirdness,omitempty" jsonschema:"Experimental, creative deviation (0 to 1)."`
}

// --- Core tool input structs ---

type AudioCreateInput struct {
	Description    string              `json:"description,omitempty" jsonschema:"Natural language description for Simple mode (the model writes lyrics and style). Cannot be combined with style or negative_style."`
	Style          string              `json:"style,omitempty" jsonschema:"Genre and style tags for Custom mode (e.g. 'jazz melancholic'). Not valid with description."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from. Only valid alongside style."`
	Lyrics         string              `json:"lyrics,omitempty" jsonschema:"Custom lyrics for Custom mode. Not valid with description unless instrumental is true."`
	Title          string              `json:"title,omitempty" jsonschema:"Display title for the generated clip."`
	Model          string              `json:"model,omitempty" jsonschema:"Generation model label (e.g. 'v6', 'v6-mini', 'v6-wild'). Omit to use the default."`
	Instrumental   bool                `json:"instrumental,omitempty" jsonschema:"Generate an instrumental track with no vocals. Overridden if voice_id is set."`
	MaxMode        bool                `json:"max_mode,omitempty" jsonschema:"Enable Suno Max Mode for higher consistency (doubles credit cost)."`
	Duration       *int                `json:"duration,omitempty" jsonschema:"Target length in seconds (15 to 360). Passed as a target, not a hard cap."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'. Omit to let the model choose."`
	VoiceID        string              `json:"voice_id,omitempty" jsonschema:"Reusable voice ID to sing the lyrics. Always sings and overrides instrumental."`
	MIDIUploadID   string              `json:"midi_upload_id,omitempty" jsonschema:"Uploaded MIDI score ID (supported in both Simple and Custom modes with lyrics and style; requires model 'v6-wild', defaulted when model is omitted)."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioCoverInput struct {
	ID             string              `json:"id" jsonschema:"Audio clip ID of the song to cover."`
	Style          string              `json:"style,omitempty" jsonschema:"New style or genre tags to apply."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from."`
	Lyrics         string              `json:"lyrics,omitempty" jsonschema:"Lyrics to sing. Omitted, the cover is instrumental unless voice_id is set."`
	Title          string              `json:"title,omitempty" jsonschema:"Title of the cover. Defaults to the source clip title."`
	Model          string              `json:"model,omitempty" jsonschema:"Generation model label (e.g. 'v6', 'v6-mini', 'v6-wild')."`
	MaxMode        bool                `json:"max_mode,omitempty" jsonschema:"Enable Suno Max Mode (doubles credit cost)."`
	Duration       *int                `json:"duration,omitempty" jsonschema:"Target length in seconds (15 to 360)."`
	VoiceID        string              `json:"voice_id,omitempty" jsonschema:"Reusable voice ID to sing the cover."`
	Instrumental   *bool               `json:"instrumental,omitempty" jsonschema:"Force an instrumental cover or explicitly keep vocals."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioExtendInput struct {
	ID             string              `json:"id" jsonschema:"Audio clip ID of the clip to continue."`
	ContinueAt     float64             `json:"continue_at" jsonschema:"Timestamp in seconds into the source clip to continue from (>= 0)."`
	Style          string              `json:"style,omitempty" jsonschema:"Style or genre tags for the continuation."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from."`
	Lyrics         string              `json:"lyrics,omitempty" jsonschema:"Lyrics for the continuation. Omit to continue from the source lyrics."`
	Title          string              `json:"title,omitempty" jsonschema:"Title of the continuation."`
	Model          string              `json:"model,omitempty" jsonschema:"Generation model label (e.g. 'v6', 'v6-mini', 'v6-wild')."`
	Instrumental   bool                `json:"instrumental,omitempty" jsonschema:"Force a vocal-free continuation."`
	MaxMode        bool                `json:"max_mode,omitempty" jsonschema:"Enable Suno Max Mode (doubles credit cost)."`
	Duration       *int                `json:"duration,omitempty" jsonschema:"Target length in seconds (15 to 360)."`
	VoiceID        string              `json:"voice_id,omitempty" jsonschema:"Reusable voice ID to sing the continuation."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioFullSongInput struct {
	ID             string `json:"id" jsonschema:"Audio clip ID of the last extension or infill candidate in the chain."`
	IsInfill       *bool  `json:"is_infill,omitempty" jsonschema:"Set true when joining an infill candidate back into the song (auto-detected when omitted)."`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioInfillInput struct {
	ID             string              `json:"id" jsonschema:"Audio clip ID of the clip to edit."`
	StartS         float64             `json:"start_s" jsonschema:"Start of the section to replace, in seconds (>= 0)."`
	EndS           float64             `json:"end_s" jsonschema:"End of the section to replace, in seconds (> start_s)."`
	Lyrics         string              `json:"lyrics,omitempty" jsonschema:"Replacement lyrics for the section. Omit to keep the original lyrics and regenerate audio only."`
	FullLyrics     string              `json:"full_lyrics,omitempty" jsonschema:"Updated lyrics for the whole song."`
	Style          string              `json:"style,omitempty" jsonschema:"Style tags. Defaults to the source clip style."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from."`
	Title          string              `json:"title,omitempty" jsonschema:"Title of the candidates."`
	Model          string              `json:"model,omitempty" jsonschema:"Generation model label."`
	MaxMode        bool                `json:"max_mode,omitempty" jsonschema:"Enable Suno Max Mode (doubles credit cost)."`
	LyricsUpdated  *bool               `json:"lyrics_updated,omitempty" jsonschema:"Whether the lyrics changed (defaults to true when lyrics or full_lyrics is sent)."`
	ContextStartS  *float64            `json:"context_start_s,omitempty" jsonschema:"Start of the context window in seconds."`
	ContextEndS    *float64            `json:"context_end_s,omitempty" jsonschema:"End of the context window in seconds."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioMashupInput struct {
	ID                string              `json:"id" jsonschema:"Audio clip ID of the first clip to blend."`
	AdditionalAudioID string              `json:"additional_audio_id" jsonschema:"Audio clip ID of the second clip to blend with the first."`
	Style             string              `json:"style,omitempty" jsonschema:"Style or genre tags."`
	NegativeStyle     string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from."`
	Lyrics            string              `json:"lyrics,omitempty" jsonschema:"Lyrics for the mashup."`
	Title             string              `json:"title,omitempty" jsonschema:"Title of the mashup."`
	Model             string              `json:"model,omitempty" jsonschema:"Generation model label."`
	MaxMode           bool                `json:"max_mode,omitempty" jsonschema:"Enable Suno Max Mode (doubles credit cost)."`
	Duration          *int                `json:"duration,omitempty" jsonschema:"Target length in seconds (15 to 360)."`
	Instrumental      *bool               `json:"instrumental,omitempty" jsonschema:"Force an instrumental mashup."`
	VocalGender       string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	Controls          *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	IdempotencyKey    string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioPaintInput struct {
	ID             string              `json:"id" jsonschema:"Audio clip ID of the source track."`
	Lyrics         string              `json:"lyrics,omitempty" jsonschema:"Lyrics to sing (for vocals) or align against (for instrumental)."`
	Style          string              `json:"style,omitempty" jsonschema:"Genre, vocal, or instrumentation style tags."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from."`
	Title          string              `json:"title,omitempty" jsonschema:"Display title for the generated clips."`
	Model          string              `json:"model,omitempty" jsonschema:"Generation model label."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders."`
	StartS         *float64            `json:"start_s,omitempty" jsonschema:"Optional start of the source clip window in seconds (>= 0)."`
	EndS           *float64            `json:"end_s,omitempty" jsonschema:"Optional end of the source clip window in seconds (> start_s)."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioStemsInput struct {
	ID             string `json:"id" jsonschema:"Audio clip ID of the finished clip to split."`
	Mode           string `json:"mode" jsonschema:"Split mode: 'two' (vocals + instrumental), 'twelve' (12 core instrument groups), or 'extract' (single track named by stem_name)."`
	StemName       string `json:"stem_name,omitempty" jsonschema:"Exact instrument or stem name to extract when mode is 'extract' (e.g. 'Lead Vocal', 'Drum Kit', 'Electric Guitar')."`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type AudioMIDIInput struct {
	ID             string `json:"id" jsonschema:"Audio clip ID of the finished clip to transcribe to MIDI."`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type SoundsCreateInput struct {
	Description    string `json:"description" jsonschema:"What the sound effect or loop is (e.g. 'rain on a tin roof', 'boom bap drums')."`
	Title          string `json:"title,omitempty" jsonschema:"Title of the sound clips. Defaults to the description."`
	Key            string `json:"key,omitempty" jsonschema:"Musical key (major or minor). Omit to let the model choose."`
	Tempo          *int   `json:"tempo,omitempty" jsonschema:"Tempo in beats per minute (BPM)."`
	Loop           bool   `json:"loop,omitempty" jsonschema:"Generate a seamless loop rather than a one-shot."`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type SpeechCreateInput struct {
	Script         string              `json:"script,omitempty" jsonschema:"Exact words to speak verbatim. Exactly one of script or prompt is required."`
	Prompt         string              `json:"prompt,omitempty" jsonschema:"Topic or instruction for AI-written speech. Exactly one of script or prompt is required."`
	Style          string              `json:"style,omitempty" jsonschema:"Delivery tags (e.g. 'calm narrator, warm'). Only valid with script."`
	NegativeStyle  string              `json:"negative_style,omitempty" jsonschema:"Styles to steer away from. Only valid with script."`
	Title          string              `json:"title,omitempty" jsonschema:"Title of the speech clip."`
	BackingMusic   bool                `json:"backing_music,omitempty" jsonschema:"Add a music bed under the speech. Default is no music."`
	Duration       *int                `json:"duration,omitempty" jsonschema:"Target length in seconds (15 to 360)."`
	VocalGender    string              `json:"vocal_gender,omitempty" jsonschema:"Preferred vocal gender: 'male' or 'female'."`
	VoiceID        string              `json:"voice_id,omitempty" jsonschema:"Reusable voice ID to speak in."`
	Controls       *GenerationControls `json:"controls,omitempty" jsonschema:"Optional generation-control sliders (e.g. variety 0 to 4)."`
	IdempotencyKey string              `json:"idempotency_key,omitempty" jsonschema:"Optional. Sent as the Idempotency-Key header. Requests are not deduplicated yet: a retry submits the request again."`
}

type VoiceFromAudioInput struct {
	AudioID     string   `json:"audio_id" jsonschema:"Completed clip ID to extract the voice from."`
	Name        string   `json:"name" jsonschema:"Display name of the reusable voice."`
	Description string   `json:"description,omitempty" jsonschema:"Optional description of the voice."`
	Style       string   `json:"style,omitempty" jsonschema:"Optional style tags characterizing the voice."`
	Language    string   `json:"language,omitempty" jsonschema:"Language code (e.g. 'zh', 'en'). Defaults to 'zh'."`
	VocalStartS *float64 `json:"vocal_start_s,omitempty" jsonschema:"Start of vocal extraction window in seconds (default 0.0)."`
	VocalEndS   *float64 `json:"vocal_end_s,omitempty" jsonschema:"End of vocal extraction window in seconds (default 30.0, span 10 to 30s)."`
}

type TaskRetrieveInput struct {
	ID string `json:"id" jsonschema:"Async task ID returned by a creation or processing tool."`
}

type TaskWaitInput struct {
	ID    string `json:"id" jsonschema:"Async task ID returned by a creation or processing tool."`
	Until string `json:"until,omitempty" jsonschema:"Stop condition: 'complete' (default, waits for finished audio/stems/MIDI/voice) or 'playable' (returns as soon as status reaches 'streaming' or 'complete')."`
}

type AudioDownloadInput struct {
	ID      string `json:"id" jsonschema:"Audio clip ID to download."`
	Format  string `json:"format,omitempty" jsonschema:"File format: 'mp3' (default), 'm4a' (original compressed source without transcoding), or 'wav' (lossless)."`
	Confirm *bool  `json:"confirm,omitempty" jsonschema:"Set true to confirm download; omit or false to preview status first."`
}

type LyricsCreateInput struct {
	Prompt       string `json:"prompt,omitempty" jsonschema:"Theme, idea, or topic for the generated lyrics."`
	Style        string `json:"style,omitempty" jsonschema:"Optional musical style tags."`
	GenType      string `json:"gen_type,omitempty" jsonschema:"Optional generation type (defaults to 'full')."`
	Instrumental bool   `json:"instrumental,omitempty" jsonschema:"Whether the track is instrumental."`
}

type StylesUpsampleInput struct {
	Style        string `json:"style" jsonschema:"Original style tags or short musical description to refine."`
	Guidance     string `json:"guidance,omitempty" jsonschema:"Optional direction for how to refine the style."`
	Lyrics       string `json:"lyrics,omitempty" jsonschema:"Optional lyrics context so the style matches the mood."`
	Instrumental bool   `json:"instrumental,omitempty" jsonschema:"Whether the target track is instrumental."`
}

func registerGatewayTools(srv *mcp.Server, client *upstreamClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-create",
		Title:       "Create audio",
		Description: "Generate music in Simple mode (description only) or Custom mode (lyrics and/or style). Returns an async task_id; call task-wait to wait for the finished clips and audio URLs.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio", in.IdempotencyKey, in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-covers-create",
		Title:       "Cover audio",
		Description: "Cover or restyle an existing audio clip. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioCoverInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			Style          string              `json:"style,omitempty"`
			NegativeStyle  string              `json:"negative_style,omitempty"`
			Lyrics         string              `json:"lyrics,omitempty"`
			Title          string              `json:"title,omitempty"`
			Model          string              `json:"model,omitempty"`
			MaxMode        bool                `json:"max_mode,omitempty"`
			Duration       *int                `json:"duration,omitempty"`
			VoiceID        string              `json:"voice_id,omitempty"`
			Instrumental   *bool               `json:"instrumental,omitempty"`
			VocalGender    string              `json:"vocal_gender,omitempty"`
			Controls       *GenerationControls `json:"controls,omitempty"`
			IdempotencyKey string              `json:"idempotency_key,omitempty"`
		}{
			Style:          in.Style,
			NegativeStyle:  in.NegativeStyle,
			Lyrics:         in.Lyrics,
			Title:          in.Title,
			Model:          in.Model,
			MaxMode:        in.MaxMode,
			Duration:       in.Duration,
			VoiceID:        in.VoiceID,
			Instrumental:   in.Instrumental,
			VocalGender:    in.VocalGender,
			Controls:       in.Controls,
			IdempotencyKey: in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/covers", in.IdempotencyKey, payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-extensions-create",
		Title:       "Extend audio",
		Description: "Extend an existing audio clip from continue_at seconds. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioExtendInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			ContinueAt     float64             `json:"continue_at"`
			Style          string              `json:"style,omitempty"`
			NegativeStyle  string              `json:"negative_style,omitempty"`
			Lyrics         string              `json:"lyrics,omitempty"`
			Title          string              `json:"title,omitempty"`
			Model          string              `json:"model,omitempty"`
			Instrumental   bool                `json:"instrumental,omitempty"`
			MaxMode        bool                `json:"max_mode,omitempty"`
			Duration       *int                `json:"duration,omitempty"`
			VoiceID        string              `json:"voice_id,omitempty"`
			VocalGender    string              `json:"vocal_gender,omitempty"`
			Controls       *GenerationControls `json:"controls,omitempty"`
			IdempotencyKey string              `json:"idempotency_key,omitempty"`
		}{
			ContinueAt:     in.ContinueAt,
			Style:          in.Style,
			NegativeStyle:  in.NegativeStyle,
			Lyrics:         in.Lyrics,
			Title:          in.Title,
			Model:          in.Model,
			Instrumental:   in.Instrumental,
			MaxMode:        in.MaxMode,
			Duration:       in.Duration,
			VoiceID:        in.VoiceID,
			VocalGender:    in.VocalGender,
			Controls:       in.Controls,
			IdempotencyKey: in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/extensions", in.IdempotencyKey, payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-full-song",
		Title:       "Join full song",
		Description: "Join an extension or infill chain into a single complete song. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioFullSongInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			IsInfill       *bool  `json:"is_infill,omitempty"`
			IdempotencyKey string `json:"idempotency_key,omitempty"`
		}{
			IsInfill:       in.IsInfill,
			IdempotencyKey: in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/full-song", in.IdempotencyKey, payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-infill-create",
		Title:       "Replace song section (infill)",
		Description: "Regenerate a time range (start_s to end_s) inside an existing clip. Returns an async task_id; poll with task-wait, then optionally join with audio-full-song.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioInfillInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			StartS         float64             `json:"start_s"`
			EndS           float64             `json:"end_s"`
			Lyrics         string              `json:"lyrics,omitempty"`
			FullLyrics     string              `json:"full_lyrics,omitempty"`
			Style          string              `json:"style,omitempty"`
			NegativeStyle  string              `json:"negative_style,omitempty"`
			Title          string              `json:"title,omitempty"`
			Model          string              `json:"model,omitempty"`
			MaxMode        bool                `json:"max_mode,omitempty"`
			LyricsUpdated  *bool               `json:"lyrics_updated,omitempty"`
			ContextStartS  *float64            `json:"context_start_s,omitempty"`
			ContextEndS    *float64            `json:"context_end_s,omitempty"`
			VocalGender    string              `json:"vocal_gender,omitempty"`
			Controls       *GenerationControls `json:"controls,omitempty"`
			IdempotencyKey string              `json:"idempotency_key,omitempty"`
		}{
			StartS:         in.StartS,
			EndS:           in.EndS,
			Lyrics:         in.Lyrics,
			FullLyrics:     in.FullLyrics,
			Style:          in.Style,
			NegativeStyle:  in.NegativeStyle,
			Title:          in.Title,
			Model:          in.Model,
			MaxMode:        in.MaxMode,
			LyricsUpdated:  in.LyricsUpdated,
			ContextStartS:  in.ContextStartS,
			ContextEndS:    in.ContextEndS,
			VocalGender:    in.VocalGender,
			Controls:       in.Controls,
			IdempotencyKey: in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/infill", in.IdempotencyKey, payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-mashups-create",
		Title:       "Create audio mashup",
		Description: "Blend two audio clips together. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioMashupInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			AdditionalAudioID string              `json:"additional_audio_id"`
			Style             string              `json:"style,omitempty"`
			NegativeStyle     string              `json:"negative_style,omitempty"`
			Lyrics            string              `json:"lyrics,omitempty"`
			Title             string              `json:"title,omitempty"`
			Model             string              `json:"model,omitempty"`
			MaxMode           bool                `json:"max_mode,omitempty"`
			Duration          *int                `json:"duration,omitempty"`
			Instrumental      *bool               `json:"instrumental,omitempty"`
			VocalGender       string              `json:"vocal_gender,omitempty"`
			Controls          *GenerationControls `json:"controls,omitempty"`
			IdempotencyKey    string              `json:"idempotency_key,omitempty"`
		}{
			AdditionalAudioID: in.AdditionalAudioID,
			Style:             in.Style,
			NegativeStyle:     in.NegativeStyle,
			Lyrics:            in.Lyrics,
			Title:             in.Title,
			Model:             in.Model,
			MaxMode:           in.MaxMode,
			Duration:          in.Duration,
			Instrumental:      in.Instrumental,
			VocalGender:       in.VocalGender,
			Controls:          in.Controls,
			IdempotencyKey:    in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/mashups", in.IdempotencyKey, payload)
	})

	paintPayload := func(in AudioPaintInput) any {
		return struct {
			Lyrics         string              `json:"lyrics,omitempty"`
			Style          string              `json:"style,omitempty"`
			NegativeStyle  string              `json:"negative_style,omitempty"`
			Title          string              `json:"title,omitempty"`
			Model          string              `json:"model,omitempty"`
			VocalGender    string              `json:"vocal_gender,omitempty"`
			Controls       *GenerationControls `json:"controls,omitempty"`
			StartS         *float64            `json:"start_s,omitempty"`
			EndS           *float64            `json:"end_s,omitempty"`
			IdempotencyKey string              `json:"idempotency_key,omitempty"`
		}{
			Lyrics:         in.Lyrics,
			Style:          in.Style,
			NegativeStyle:  in.NegativeStyle,
			Title:          in.Title,
			Model:          in.Model,
			VocalGender:    in.VocalGender,
			Controls:       in.Controls,
			StartS:         in.StartS,
			EndS:           in.EndS,
			IdempotencyKey: in.IdempotencyKey,
		}
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-vocals-create",
		Title:       "Add vocals to instrumental",
		Description: "Generate sung vocals over an instrumental clip. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioPaintInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/vocals", in.IdempotencyKey, paintPayload(in))
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-instrumental-create",
		Title:       "Add instrumental backing",
		Description: "Generate an instrumental backing track underneath a vocal or melody clip. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioPaintInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/instrumental", in.IdempotencyKey, paintPayload(in))
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-stems-create",
		Title:       "Split audio into stems",
		Description: "Split a finished clip into stems ('two', 'twelve', or 'extract' with stem_name). Returns an async task_id; poll with task-wait until complete.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioStemsInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			Mode           string `json:"mode"`
			StemName       string `json:"stem_name,omitempty"`
			IdempotencyKey string `json:"idempotency_key,omitempty"`
		}{
			Mode:           in.Mode,
			StemName:       in.StemName,
			IdempotencyKey: in.IdempotencyKey,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/stems", in.IdempotencyKey, payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-midi",
		Title:       "Transcribe audio to MIDI",
		Description: "Transcribe a finished audio clip into a multi-track MIDI file. Returns an async task_id; poll with task-wait until complete.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioMIDIInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/midi", in.IdempotencyKey, nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sounds-create",
		Title:       "Create sound effects",
		Description: "Generate sound effects, one-shots, or seamless loops. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in SoundsCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/sounds", in.IdempotencyKey, in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "speech-create",
		Title:       "Create spoken-word audio",
		Description: "Generate spoken-word audio from an exact script or an AI prompt. Returns an async task_id; poll with task-wait.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in SpeechCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/speech", in.IdempotencyKey, in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "voice-from-audio",
		Title:       "Create voice from audio clip",
		Description: "Extract dry vocals from a completed clip and register a reusable voice. Returns an async task_id; poll with task-wait to obtain the voice ID.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in VoiceFromAudioInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/voices/from-audio", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "task-retrieve",
		Title:       "Retrieve async task",
		Description: "Get the current status and outputs (clips, stems, midi, voice) of an async task.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in TaskRetrieveInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		return client.callTool(ctx, req, http.MethodGet, "/v0/tasks/"+id, "", nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "task-wait",
		Title:       "Wait for async task",
		Description: "Poll an async task every few seconds until it settles (status 'complete' or 'error', or 'streaming' when until is 'playable') or the wait window (~50s) elapses. If still pending, call task-wait again with the same id.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in TaskWaitInput) (*mcp.CallToolResult, any, error) {
		return handleTaskWait(ctx, req, client, in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "audio-download",
		Title:       "Download audio clip",
		Description: "Request an MP3, original M4A, or lossless WAV download URL for a clip. Returns 'requires_credit' (when confirm is omitted/false), 'processing' (retry shortly while MP3/WAV conversion finishes), or 'ok' with url (and expires_at for signed URLs).",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in AudioDownloadInput) (*mcp.CallToolResult, any, error) {
		id, err := requirePathID("id", in.ID)
		if err != nil {
			return toolErrorResult(err.Error()), nil, nil
		}
		payload := struct {
			Format  string `json:"format,omitempty"`
			Confirm *bool  `json:"confirm,omitempty"`
		}{
			Format:  in.Format,
			Confirm: in.Confirm,
		}
		return client.callTool(ctx, req, http.MethodPost, "/v0/audio/"+id+"/download", "", payload)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "lyrics-create",
		Title:       "Generate lyrics",
		Description: "Generate a song title and lyrics synchronously.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in LyricsCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/lyrics", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "styles-upsample",
		Title:       "Upsample style tags",
		Description: "Expand and refine short style tags into richer Suno style descriptors synchronously.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in StylesUpsampleInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/styles/upsample", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "file-create",
		Title:       "Store a file",
		Description: "Store a file from a public http(s) file_url (at most 80 MiB) for reuse with audio-upload, midi-upload, or voice-create (pass the returned id as file_id, or pass file_url directly to those tools). While status is processing, poll file-retrieve (or task-wait) with task_id if returned, otherwise id, until status is ready or error. A local file is uploaded outside MCP as multipart/form-data to POST /v0/files.",
		Annotations: createAnnotations(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in FileCreateInput) (*mcp.CallToolResult, any, error) {
		return client.callTool(ctx, req, http.MethodPost, "/v0/files", "", in)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "file-retrieve",
		Title:       "Retrieve file",
		Description: "Get a stored file's status: processing, ready (usable), or error. Pass task_id if file-create returned one, otherwise id.",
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

type FileCreateInput struct {
	FileURL string `json:"file_url" jsonschema:"Public http(s) link to download the file from (at most 80 MiB)."`
}

type FileIDInput struct {
	ID string `json:"id" jsonschema:"Query ID returned by file-create (task_id if present, otherwise id)."`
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

func handleTaskWait(ctx context.Context, req *mcp.CallToolRequest, client *upstreamClient, in TaskWaitInput) (*mcp.CallToolResult, any, error) {
	authHeader, err := extractBearerAuth(req)
	if err != nil {
		return toolErrorResult(err.Error()), nil, nil
	}
	id, err := requirePathID("id", in.ID)
	if err != nil {
		return toolErrorResult(err.Error()), nil, nil
	}
	until := strings.ToLower(strings.TrimSpace(in.Until))
	if until == "" {
		until = "complete"
	}
	if until != "complete" && until != "playable" {
		return toolErrorResult(fmt.Sprintf("invalid until %q: must be 'complete' or 'playable'", in.Until)), nil, nil
	}

	deadline := time.Now().Add(client.waitTimeout)
	var (
		lastBody []byte
		haveBody bool
		lastErr  string
	)
	for {
		statusCode, body, err := client.pollOnce(ctx, deadline, "/v0/tasks/"+id, authHeader)
		if ctx.Err() != nil {
			return waitCancelled(ctx), nil, nil
		}
		switch {
		case err != nil:
			lastErr = err.Error()
		case transientUpstreamStatus(statusCode):
			lastErr = formatUpstreamError(statusCode, body)
		case statusCode < 200 || statusCode >= 300:
			return toolErrorResult(formatUpstreamError(statusCode, body)), nil, nil
		default:
			lastBody, haveBody, lastErr = body, true, ""
			if isTaskSettled(body, until) {
				return textResult(body), nil, nil
			}
		}
		if !waitNextPoll(ctx, deadline, client.pollInterval) {
			break
		}
	}
	if ctx.Err() != nil {
		return waitCancelled(ctx), nil, nil
	}
	if haveBody {
		return textResult(lastBody), nil, nil
	}
	return toolErrorResult(lastErr), nil, nil
}

// pollOnce reads path once, cut short at the wait's deadline.
func (c *upstreamClient) pollOnce(ctx context.Context, deadline time.Time, path, authHeader string) (int, []byte, error) {
	pollCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	return c.doRaw(pollCtx, http.MethodGet, path, authHeader, "", nil)
}

// waitNextPoll sleeps until the next poll is due and reports whether there
// is one: false once the deadline has passed or ctx is done.
func waitNextPoll(ctx context.Context, deadline time.Time, interval time.Duration) bool {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false
	}
	timer := time.NewTimer(min(interval, remaining))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return time.Until(deadline) > 0
	}
}

func waitCancelled(ctx context.Context) *mcp.CallToolResult {
	return toolErrorResult(fmt.Sprintf("wait cancelled: %v", ctx.Err()))
}

func isTaskSettled(body []byte, until string) bool {
	var envelope struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(envelope.Status)) {
	case "complete", "ready", "error":
		return true
	case "streaming":
		return until == "playable"
	default:
		return false
	}
}
