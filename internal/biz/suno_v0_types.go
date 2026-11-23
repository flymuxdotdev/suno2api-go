package biz

// Minimal internal domain representations for Suno v0 clip/download/voice
// payloads built locally in biz (without importing api/suno/v0 DTOs).
// Request validation and response serialization at the HTTP boundary are
// owned by Kratos protobuf (api/suno/v0/gateway.proto) and internal/service.

// V0CreateAudioRequest is used internally by account live-test probes.
type V0AudioControls struct {
	Weirdness      *float64 `json:"weirdness,omitempty"`
	StyleInfluence *float64 `json:"style_influence,omitempty"`
}

type V0CreateAudioRequest struct {
	Description   *string          `json:"description,omitempty"`
	Style         *string          `json:"style,omitempty"`
	NegativeStyle *string          `json:"negative_style,omitempty"`
	Lyrics        *string          `json:"lyrics,omitempty"`
	Title         *string          `json:"title,omitempty"`
	Model         *string          `json:"model,omitempty"`
	Instrumental  *bool            `json:"instrumental,omitempty"`
	VocalGender   *string          `json:"vocal_gender,omitempty"`
	Duration      *int             `json:"duration,omitempty"`
	Controls      *V0AudioControls `json:"controls,omitempty"`
}

// V0DownloadAudioRequest is parsed locally by tryLocalClipRead.
type V0DownloadAudioRequest struct {
	Format  string `json:"format,omitempty"`
	Confirm *bool  `json:"confirm,omitempty"`
}

// V0SubmissionResponse is parsed internally by account live-test probes.
type V0SubmissionResponse struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"`
	CreatedAt string   `json:"created_at,omitempty"`
	ClipIDs   []string `json:"clip_ids,omitempty"`
}

// V0AudioMetadata is nested inside V0AudioClipResponse.
type V0AudioMetadata struct {
	Description *string  `json:"description"`
	Duration    *float64 `json:"duration"`
	Lyrics      *string  `json:"lyrics"`
	Model       *string  `json:"model"`
	Style       *string  `json:"style"`
	Type        *string  `json:"type"`
}

// V0AudioClipResponse is built locally by SunoClipPipelineUsecase.BuildClientClipResponse.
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

// V0AudioDownloadResponse is built locally by SunoClipPipelineUsecase.BuildLocalDownloadResponse.
type V0AudioDownloadResponse struct {
	Status           string  `json:"status"`
	Format           string  `json:"format,omitempty"`
	CreditsRemaining *int    `json:"credits_remaining,omitempty"`
	Message          *string `json:"message,omitempty"`
	URL              *string `json:"url,omitempty"`
	DownloadURL      *string `json:"download_url,omitempty"`
}

// V0VoiceStatusResponse is built locally by SunoGatewayUsecase.handleVoiceStatus.
type V0VoiceStatusResponse struct {
	VoiceID              string `json:"voice_id"`
	Valid                bool   `json:"valid"`
	Reason               string `json:"reason"`
	RequiresReEnrollment bool   `json:"requires_re_enrollment"`
}
