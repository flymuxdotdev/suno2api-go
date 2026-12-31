package data

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// kv is a single JSON object member. orderedJSON emits pairs in declaration
// order (Go maps randomize key order) and skips entries with Omit==true or Value==nil.
type kv struct {
	Key   string
	Value any
	Omit  bool
}

// orderedJSON encodes pairs as a compact JSON object matching Kotlin's
// kotlinx.serialization (encodeDefaults=true, explicitNulls=false, no HTML escaping).
func orderedJSON(pairs []kv) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	for _, p := range pairs {
		if p.Omit || p.Value == nil {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(p.Key)
		b.Write(kb)
		b.WriteByte(':')
		var vb bytes.Buffer
		enc := json.NewEncoder(&vb)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(p.Value)
		b.Write(bytes.TrimRight(vb.Bytes(), "\n"))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// encodeJSONNoEscapeHTML encodes v as compact JSON without escaping <, >, &.
// Standard json.Marshal re-escapes HTML characters even on json.Marshaler
// outputs, so Studio JSON bodies use this helper instead.
func encodeJSONNoEscapeHTML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// kdouble formats float64 like Kotlin/JVM: integral values print with ".0"
// (e.g. 30.0 instead of 30).
type kdouble float64

func (d kdouble) MarshalJSON() ([]byte, error) {
	s := strconv.FormatFloat(float64(d), 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return []byte(s), nil
}

func optKDouble(v *float64) any {
	if v == nil {
		return nil
	}
	return kdouble(*v)
}

func optString(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

type androidControlSliders struct {
	Weirdness     *float64
	StyleWeight   *float64
	AudioWeight   *float64
	AugCreativity *int32
}

func (s *androidControlSliders) hasAny() bool {
	return s != nil && (s.Weirdness != nil || s.StyleWeight != nil || s.AudioWeight != nil || s.AugCreativity != nil)
}

func (s *androidControlSliders) marshalOrdered() json.RawMessage {
	if !s.hasAny() {
		return nil
	}
	return json.RawMessage(orderedJSON([]kv{
		{"weirdness_constraint", optKDouble(s.Weirdness), s.Weirdness == nil},
		{"style_weight", optKDouble(s.StyleWeight), s.StyleWeight == nil},
		{"audio_weight", optKDouble(s.AudioWeight), s.AudioWeight == nil},
		{"aug_creativity", s.AugCreativity, s.AugCreativity == nil},
	}))
}

type androidGenMetadata struct {
	UserTier       string
	ControlSliders *androidControlSliders
	VocalGender    string
	CreateMode     string
	IsMaxMode      *bool
	IsSpeech       bool
	BackingMusic   *bool
	InfillLyrics   *string
	LyricsUpdated  *bool
}

func (m androidGenMetadata) marshalOrdered() json.RawMessage {
	sliders := m.ControlSliders.marshalOrdered()
	return json.RawMessage(orderedJSON([]kv{
		{"user_tier", m.UserTier, m.UserTier == ""},
		{"control_sliders", sliders, sliders == nil},
		{"vocal_gender", m.VocalGender, m.VocalGender == ""},
		{"create_mode", m.CreateMode, false},
		{"is_max_mode", m.IsMaxMode, m.IsMaxMode == nil},
		{"is_speech", m.IsSpeech, false},
		{"backing_music", m.BackingMusic, m.BackingMusic == nil},
		{"infill_lyrics", optString(m.InfillLyrics), m.InfillLyrics == nil},
		{"lyrics_updated", m.LyricsUpdated, m.LyricsUpdated == nil},
	}))
}

// androidGenParams models Suno Android 1.98.0's GenParamsSpec for POST /api/generate/v2/.
//
// Duration and metadata's is_max_mode are not in the spec: Suno's web client
// sends them, and the gateway sends them only when a client asks.
type androidGenParams struct {
	Prompt                 string
	MV                     string
	Tags                   string
	NegativeTags           string
	Title                  string
	Task                   string
	GptDescriptionPrompt   string
	PersonaID              string
	ArtistClipID           string
	CoverClipID            string
	Metadata               androidGenMetadata
	MakeInstrumental       bool
	ContinueClipID         string
	ContinuedAlignedPrompt *string
	ContinueAt             *float64
	InfillStartS           *float64
	InfillEndS             *float64
	InfillDurS             *float64
	InfillContextStartS    *float64
	InfillContextEndS      *float64
	OverpaintingClipID     string
	OverpaintingStartS     *float64
	OverpaintingEndS       *float64
	UnderpaintingClipID    string
	UnderpaintingStartS    *float64
	UnderpaintingEndS      *float64
	MashupClipIDs          []string
	Duration               *int32
	GenerationType         string
	Token                  string
	IsRemix                bool
	HybridRewrite          bool
	OverrideFields         []any
	StemTypeID             *int
	StemTypeGroupName      string
	StemTask               string
	StemName               string
	UserUploadedMIDIID     string
}

func (p *androidGenParams) MarshalJSON() ([]byte, error) {
	genType := p.GenerationType
	if genType == "" {
		genType = "TEXT"
	}
	overrideFields := p.OverrideFields
	if overrideFields == nil {
		overrideFields = []any{}
	}
	return orderedJSON([]kv{
		{"prompt", p.Prompt, false},
		{"mv", p.MV, false},
		{"tags", p.Tags, false},
		{"negative_tags", p.NegativeTags, false},
		{"title", p.Title, false},
		{"task", p.Task, false},
		{"gpt_description_prompt", p.GptDescriptionPrompt, false},
		{"persona_id", p.PersonaID, p.PersonaID == ""},
		{"artist_clip_id", p.ArtistClipID, p.ArtistClipID == ""},
		{"cover_clip_id", p.CoverClipID, p.CoverClipID == ""},
		{"metadata", p.Metadata.marshalOrdered(), false},
		{"make_instrumental", p.MakeInstrumental, false},
		{"continue_clip_id", p.ContinueClipID, p.ContinueClipID == ""},
		{"continued_aligned_prompt", optString(p.ContinuedAlignedPrompt), p.ContinuedAlignedPrompt == nil},
		{"continue_at", optKDouble(p.ContinueAt), p.ContinueAt == nil},
		{"infill_start_s", optKDouble(p.InfillStartS), p.InfillStartS == nil},
		{"infill_end_s", optKDouble(p.InfillEndS), p.InfillEndS == nil},
		{"infill_dur_s", optKDouble(p.InfillDurS), p.InfillDurS == nil},
		{"infill_context_start_s", optKDouble(p.InfillContextStartS), p.InfillContextStartS == nil},
		{"infill_context_end_s", optKDouble(p.InfillContextEndS), p.InfillContextEndS == nil},
		{"overpainting_clip_id", p.OverpaintingClipID, p.OverpaintingClipID == ""},
		{"overpainting_start_s", optKDouble(p.OverpaintingStartS), p.OverpaintingStartS == nil},
		{"overpainting_end_s", optKDouble(p.OverpaintingEndS), p.OverpaintingEndS == nil},
		{"underpainting_clip_id", p.UnderpaintingClipID, p.UnderpaintingClipID == ""},
		{"underpainting_start_s", optKDouble(p.UnderpaintingStartS), p.UnderpaintingStartS == nil},
		{"underpainting_end_s", optKDouble(p.UnderpaintingEndS), p.UnderpaintingEndS == nil},
		{"mashup_clip_ids", p.MashupClipIDs, len(p.MashupClipIDs) == 0},
		{"duration", p.Duration, p.Duration == nil},
		{"generation_type", genType, false},
		{"token", p.Token, p.Token == ""},
		{"is_remix", p.IsRemix, !p.IsRemix},
		{"hybrid_rewrite", p.HybridRewrite, false},
		{"override_fields", overrideFields, false},
		{"stem_type_id", p.StemTypeID, p.StemTypeID == nil},
		{"stem_type_group_name", p.StemTypeGroupName, p.StemTypeGroupName == ""},
		{"stem_task", p.StemTask, p.StemTask == ""},
		{"stem_name", p.StemName, p.StemName == ""},
		{"user_uploaded_midi_id", p.UserUploadedMIDIID, p.UserUploadedMIDIID == ""},
	}), nil
}
