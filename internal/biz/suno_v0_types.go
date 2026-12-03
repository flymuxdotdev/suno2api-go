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
	AudioURL           *string          `json:"audio_url"`
	CoverImageURL      *string          `json:"cover_image_url"`
	CoverImageLargeURL *string          `json:"cover_image_large_url"`
	Error              *string          `json:"error"`
	Metadata           *V0AudioMetadata `json:"metadata,omitempty"`
}

// V0VoiceRecordingResponse is nested inside V0TaskResponse for voice_recording tasks.
type V0VoiceRecordingResponse struct {
	ID               string  `json:"id"`
	Status           string  `json:"status"`
	SourceClipID     string  `json:"source_clip_id,omitempty"`
	VoiceRecordingID string  `json:"voice_recording_id,omitempty"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
}

// V0Stem is one stem inside V0StemGroupResponse.
type V0Stem struct {
	Name     string   `json:"name"`
	AudioID  string   `json:"audio_id"`
	Take     int      `json:"take"`
	Status   string   `json:"status"`
	Duration *float64 `json:"duration,omitempty"`
	AudioURL *string  `json:"audio_url"`
}

// V0StemGroupResponse is nested inside V0TaskResponse for stems tasks.
type V0StemGroupResponse struct {
	ID            string   `json:"id"`
	SourceAudioID string   `json:"source_audio_id"`
	Mode          string   `json:"mode"`
	Status        string   `json:"status"`
	CreatedAt     string   `json:"created_at"`
	Stems         []V0Stem `json:"stems"`
}

// V0MIDINote is one note event inside a V0MIDIInstrument track.
type V0MIDINote struct {
	Pitch    int     `json:"pitch"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Velocity float64 `json:"velocity"`
}

// V0MIDIInstrument is one track inside V0MIDITranscriptionResponse.
type V0MIDIInstrument struct {
	Name      string       `json:"name"`
	Program   int          `json:"program"`
	IsDrum    bool         `json:"is_drum"`
	NoteCount int          `json:"note_count"`
	Notes     []V0MIDINote `json:"notes"`
}

// V0MIDITranscriptionResponse is nested inside V0TaskResponse for midi tasks.
type V0MIDITranscriptionResponse struct {
	Status      string             `json:"status"`
	Message     *string            `json:"message,omitempty"`
	URL         *string            `json:"url,omitempty"`
	ExpiresAt   *string            `json:"expires_at,omitempty"`
	Instruments []V0MIDIInstrument `json:"instruments,omitempty"`
}

// V0VoiceItem is nested inside V0TaskResponse for voice_from_audio tasks.
type V0VoiceItem struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Source      string  `json:"source"`
	ImageURL    string  `json:"image_url,omitempty"`
	RootClipID  string  `json:"root_clip_id,omitempty"`
	Status      string  `json:"status"`
	Language    string  `json:"language"`
	Error       *string `json:"error"`
}

// V0TaskResponse is built locally by SunoClipPipelineUsecase.BuildClientTaskResponse.
type V0TaskResponse struct {
	ID             string                       `json:"id"`
	Status         string                       `json:"status"`
	Operation      string                       `json:"operation"`
	CreatedAt      string                       `json:"created_at"`
	Error          *string                      `json:"error"`
	Clips          []*V0AudioClipResponse       `json:"clips"`
	VoiceRecording *V0VoiceRecordingResponse    `json:"voice_recording,omitempty"`
	Voice          *V0VoiceItem                 `json:"voice,omitempty"`
	Stems          *V0StemGroupResponse         `json:"stems,omitempty"`
	MIDI           *V0MIDITranscriptionResponse `json:"midi,omitempty"`
	MIDIUpload     *V0MIDIUploadResult          `json:"midi_upload,omitempty"`
}

// V0MIDIUploadResult is the outcome of a midi_upload task.
type V0MIDIUploadResult struct {
	MIDIUploadID string `json:"midi_upload_id"`
}

// V0AudioDownloadResponse is built locally by SunoClipPipelineUsecase.BuildLocalDownloadResponse.
type V0AudioDownloadResponse struct {
	Status    string  `json:"status"`
	Format    string  `json:"format,omitempty"`
	Message   *string `json:"message,omitempty"`
	URL       *string `json:"url,omitempty"`
	ExpiresAt *string `json:"expires_at,omitempty"`
}
