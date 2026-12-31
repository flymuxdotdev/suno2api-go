package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	stdhttp "net/http"
	"strings"
	"time"

	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

var (
	v0UpstreamMarshalOpts = protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: false,
	}
	v0UpstreamUnmarshalOpts = protojson.UnmarshalOptions{
		DiscardUnknown: true,
	}
)

// sunoGateway is what the service hands /v0/ requests to: the gateway
// usecase, or a stand-in in tests.
type sunoGateway interface {
	Handle(ctx context.Context, req biz.SunoGatewayRequest) *biz.SunoGatewayResponse
}

// sunoModels is what GET /v0/models and GET /v1/models are handed to: the
// gateway usecase, or a stand-in in tests.
type sunoModels interface {
	ListModels(ctx context.Context, bearerToken string) ([]biz.V0Model, error)
}

// SunoGatewayService implements sunov0.SunoV0GatewayServiceHTTPServer on top
// of Kratos' protobuf HTTP transport.
type SunoGatewayService struct {
	sunov0.UnimplementedSunoV0GatewayServiceServer

	uc     sunoGateway
	models sunoModels
	files  sunoFiles
	ips    *clientip.Resolver
}

// sunoFiles is what POST/GET /v0/files are handed to: the file
// usecase, or a stand-in in tests.
type sunoFiles interface {
	Create(ctx context.Context, bearer string, in biz.SunoFileCreateInput) (*biz.SunoFile, error)
	Get(ctx context.Context, bearer, id string) (*biz.SunoFile, error)
}

// NewSunoGatewayService creates a SunoGatewayService.
func NewSunoGatewayService(uc *biz.SunoGatewayUsecase, files *biz.SunoFileUsecase, ips *clientip.Resolver) *SunoGatewayService {
	svc := &SunoGatewayService{uc: uc, ips: ips}
	if uc != nil {
		svc.models = uc
	}
	if files != nil {
		svc.files = files
	}
	return svc
}

// bearerFromContext returns the request's Bearer API key.
func bearerFromContext(ctx context.Context) string {
	if r, ok := khttp.RequestFromServerContext(ctx); ok && r != nil {
		return extractBearerToken(r.Header.Get("Authorization"))
	}
	return ""
}

// noStore keeps replies about files out of caches.
func noStore(ctx context.Context) {
	if tr, ok := transport.FromServerContext(ctx); ok {
		tr.ReplyHeader().Set("Cache-Control", "no-store")
	}
}

const v0ModelDefaultCreatedUnix int32 = 1704067200

func (s *SunoGatewayService) V0ListModels(ctx context.Context, _ *sunov0.V0ListModelsRequest) (*sunov0.V0ListModelsResponse, error) {
	noStore(ctx)
	if s.models == nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "Internal server error")
	}
	models, err := s.models.ListModels(ctx, bearerFromContext(ctx))
	if err != nil {
		return nil, err
	}
	data := make([]*sunov0.V0ModelItem, 0, len(models))
	for _, m := range models {
		displayName := strings.TrimSpace(m.DisplayName)
		if displayName == "" {
			displayName = m.ID
		}
		item := &sunov0.V0ModelItem{
			Id:          m.ID,
			Object:      "model",
			Created:     v0ModelDefaultCreatedUnix,
			OwnedBy:     "suno",
			DisplayName: displayName,
			IsDefault:   m.IsDefault,
		}
		if mv := strings.TrimSpace(m.MV); mv != "" {
			item.Mv = &mv
		}
		data = append(data, item)
	}
	return &sunov0.V0ListModelsResponse{
		Object: "list",
		Data:   data,
	}, nil
}

func (s *SunoGatewayService) V1ListModels(ctx context.Context, req *sunov0.V0ListModelsRequest) (*sunov0.V0ListModelsResponse, error) {
	return s.V0ListModels(ctx, req)
}

func (s *SunoGatewayService) V0CreateAudio(ctx context.Context, req *sunov0.V0CreateAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	if err := rejectDurationModifiers(req.DurationGuidance, req.DurationStrict); err != nil {
		return nil, err
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetDescription()) != "" &&
		(strings.TrimSpace(req.GetLyrics()) != "" ||
			strings.TrimSpace(req.GetStyle()) != "" ||
			strings.TrimSpace(req.GetNegativeStyle()) != "") {
		return nil, v0InvalidRequest("description cannot be combined with lyrics, style, or negative_style")
	}
	route := &biz.SunoGatewayRoute{
		Operation:        "generate",
		Capability:       biz.SunoCapAudio,
		Model:            strings.TrimSpace(req.GetModel()),
		RequiredModel:    biz.StudioModelFor(req.GetModel()),
		AffinityMode:     biz.AffinityNone,
		EmitsType:        biz.SunoResourceClip,
		TracksAsyncClip:  true,
		MaxMode:          req.GetMaxMode(),
		HasDuration:      req.Duration != nil && req.GetDuration() > 0,
		RequiresPaidPlan: req.GetMaxMode() || (req.Duration != nil && req.GetDuration() > 0) || strings.TrimSpace(req.GetVoiceId()) != "",
	}
	mid := strings.TrimSpace(req.GetMidiUploadId())
	if mid != "" && route.Model == "" {
		route.RequiredModel = biz.StudioModelV6Wild
	}
	if vid := strings.TrimSpace(req.GetVoiceId()); vid != "" {
		route.Capability = biz.SunoCapVoiceGenerate
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceVoice
		route.AffinityID = vid
		route.RequiresPaidPlan = true
	} else if mid != "" && biz.IsWildStudioModel(route.RequiredModel) {
		// Suno's native user_uploaded_midi_id only works on -wild models and
		// is bound to the uploading account. Non-wild models (v6, v6.1,
		// v6-mini) silently ignore user_uploaded_midi_id, so they are
		// flattened to MIDI -> WAV -> 0-credit audio upload -> Cover and
		// scheduled normally across accounts that serve the target model.
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceMIDIUpload
		route.AffinityID = mid
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetTask(ctx context.Context, req *sunov0.V0TaskIDRequest) (*sunov0.V0TaskResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:     "generate",
		Capability:    biz.SunoCapAudio,
		AffinityID:    id,
		LocalTaskRead: true,
	}
	out := &sunov0.V0TaskResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/tasks/"+id, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetAudio(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0AudioClipResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:     "generate",
		Capability:    biz.SunoCapAudio,
		AffinityMode:  biz.AffinityPreferred,
		AffinityType:  biz.SunoResourceClip,
		AffinityID:    id,
		LocalClipRead: true,
	}
	out := &sunov0.V0AudioClipResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/audio/"+id, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0DownloadAudio(ctx context.Context, req *sunov0.V0DownloadAudioRequest) (*sunov0.V0AudioDownloadResponse, error) {
	format := strings.ToLower(strings.TrimSpace(req.GetFormat()))
	if format != "" && format != "mp3" && format != "m4a" && format != "wav" {
		return nil, v0InvalidRequest(`format must be "mp3", "m4a", or "wav"`)
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0DownloadAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:     "export",
		Capability:    biz.SunoCapAudio,
		AffinityMode:  biz.AffinityPreferred,
		AffinityType:  biz.SunoResourceClip,
		AffinityID:    id,
		LocalClipRead: true,
		LocalDownload: true,
		FreeCredits:   true,
	}
	out := &sunov0.V0AudioDownloadResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/download", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateCover(ctx context.Context, req *sunov0.V0CoverAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.GetDuration() < 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0CoverAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:        "cover",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityPreferred,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		Model:            strings.TrimSpace(req.GetModel()),
		RequiredModel:    biz.StudioModelFor(req.GetModel()),
		EmitsType:        biz.SunoResourceClip,
		TracksAsyncClip:  true,
		MaxMode:          req.GetMaxMode(),
		HasDuration:      req.GetDuration() > 0,
		RequiresPaidPlan: req.GetMaxMode() || req.GetDuration() > 0 || strings.TrimSpace(req.GetVoiceId()) != "",
	}
	if vid := strings.TrimSpace(req.GetVoiceId()); vid != "" {
		route.Capability = biz.SunoCapVoiceGenerate
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceVoice
		route.AffinityID = vid
		route.RequiresPaidPlan = true
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/covers", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateExtension(ctx context.Context, req *sunov0.V0ExtendAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.ContinueAt == nil || req.GetContinueAt() < 0 {
		return nil, v0InvalidRequest("continue_at is required and must be >= 0")
	}
	if req.GetDuration() < 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0ExtendAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:        "extend",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityPreferred,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		Model:            strings.TrimSpace(req.GetModel()),
		RequiredModel:    biz.StudioModelFor(req.GetModel()),
		EmitsType:        biz.SunoResourceClip,
		TracksAsyncClip:  true,
		MaxMode:          req.GetMaxMode(),
		HasDuration:      req.GetDuration() > 0,
		RequiresPaidPlan: req.GetMaxMode() || req.GetDuration() > 0 || strings.TrimSpace(req.GetVoiceId()) != "",
	}
	if vid := strings.TrimSpace(req.GetVoiceId()); vid != "" {
		route.Capability = biz.SunoCapVoiceGenerate
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceVoice
		route.AffinityID = vid
		route.RequiresPaidPlan = true
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/extensions", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateFullSong(ctx context.Context, req *sunov0.V0FullSongRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0FullSongRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "full_song",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
		FreeCredits:     true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/full-song", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateInfill(ctx context.Context, req *sunov0.V0InfillAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	if req.GetStartS() < 0 || req.GetEndS() <= req.GetStartS() {
		return nil, v0InvalidRequest("end_s must be greater than start_s (and start_s >= 0)")
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	bodyMsg := proto.Clone(req).(*sunov0.V0InfillAudioRequest)
	bodyMsg.Id = ""
	// Suno reworks a part of any clip it is shown, not only its owner's, so
	// the owner is preferred and another account is tried when it cannot.
	route := &biz.SunoGatewayRoute{
		Operation:        "infill",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityPreferred,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		Model:            strings.TrimSpace(req.GetModel()),
		RequiredModel:    biz.StudioModelFor(req.GetModel()),
		EmitsType:        biz.SunoResourceClip,
		TracksAsyncClip:  true,
		MaxMode:          req.GetMaxMode(),
		RequiresPaidPlan: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/infill", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateMashup(ctx context.Context, req *sunov0.V0MashupAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if strings.TrimSpace(req.GetAdditionalAudioId()) == "" {
		return nil, v0InvalidRequest("additional_audio_id is required")
	}
	if req.GetDuration() < 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0MashupAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:        "cover",
		FeatureKey:       "mashup",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityPreferred,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		Model:            strings.TrimSpace(req.GetModel()),
		RequiredModel:    biz.StudioModelFor(req.GetModel()),
		EmitsType:        biz.SunoResourceClip,
		TracksAsyncClip:  true,
		MaxMode:          req.GetMaxMode(),
		HasDuration:      req.GetDuration() > 0,
		RequiresPaidPlan: req.GetMaxMode() || req.GetDuration() > 0,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/mashups", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0AddVocals(ctx context.Context, req *sunov0.V0AddVocalsRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, v0InvalidRequest("id is required")
	}
	if err := validateOptionalWindow(req.StartS, req.EndS); err != nil {
		return nil, err
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	bodyMsg := proto.Clone(req).(*sunov0.V0AddVocalsRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "add_vocals",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		RequiredModel:   biz.StudioModelFor(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/vocals", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0AddInstrumental(ctx context.Context, req *sunov0.V0AddInstrumentalRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, v0InvalidRequest("id is required")
	}
	if err := validateOptionalWindow(req.StartS, req.EndS); err != nil {
		return nil, err
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	bodyMsg := proto.Clone(req).(*sunov0.V0AddInstrumentalRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "add_instrumental",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		RequiredModel:   biz.StudioModelFor(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/instrumental", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateStems(ctx context.Context, req *sunov0.V0CreateStemsRequest) (*sunov0.V0SubmissionResponse, error) {
	mode := strings.ToLower(strings.TrimSpace(req.GetMode()))
	stemName := strings.TrimSpace(req.GetStemName())
	if mode == "" && stemName != "" {
		mode = "extract"
	}
	switch mode {
	case "two", "twelve":
	case "extract":
		if stemName == "" {
			return nil, v0InvalidRequest(`stem_name is required when mode is "extract"`)
		}
	default:
		return nil, v0InvalidRequest(`mode must be one of "two", "twelve", "extract"`)
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0CreateStemsRequest)
	bodyMsg.Id = ""
	bodyMsg.Mode = mode
	bodyMsg.StemName = stemName
	route := &biz.SunoGatewayRoute{
		Operation:        "stems",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityRequired,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		EmitsType:        biz.SunoResourceStemGroup,
		TracksAsyncClip:  true,
		StemMode:         mode,
		StemName:         stemName,
		RequiresPaidPlan: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/stems", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateMIDI(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:        "midi",
		Capability:       biz.SunoCapAudio,
		AffinityMode:     biz.AffinityRequired,
		AffinityType:     biz.SunoResourceClip,
		AffinityID:       id,
		TracksAsyncMIDI:  true,
		RequiresPaidPlan: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/midi", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetAudioAnalysis(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0AudioAnalysisResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:    "lyrics",
		FeatureKey:   "audio_analysis",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityPreferred,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
		FreeCredits:  true,
	}
	out := &sunov0.V0AudioAnalysisResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/audio/"+id+"/analysis", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetLyricsAlignment(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0LyricsAlignmentResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:    "lyrics",
		FeatureKey:   "lyrics_alignment",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityPreferred,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
		FreeCredits:  true,
	}
	out := &sunov0.V0LyricsAlignmentResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/audio/"+id+"/lyrics-alignment", nil, out); err != nil {
		return nil, err
	}
	if id != "" {
		out.AudioId = id
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetAudioWaveform(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0AudioWaveformResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:    "lyrics",
		FeatureKey:   "audio_waveform",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityPreferred,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
		FreeCredits:  true,
	}
	out := &sunov0.V0AudioWaveformResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/audio/"+id+"/waveform", nil, out); err != nil {
		return nil, err
	}
	if id != "" {
		out.AudioId = id
	}
	return out, nil
}

// V0CreateFile stores a file: uploaded (multipart, stored as it arrives) or
// downloaded from a link.
func (s *SunoGatewayService) V0CreateFile(ctx context.Context, req *sunov0.V0CreateFileRequest) (*sunov0.V0File, error) {
	body, name, upload, err := uploadedFile(ctx)
	if err != nil {
		return nil, err
	}
	var in biz.SunoFileCreateInput
	switch {
	case upload:
		in.Body, in.Filename = body, name
		uctx, stop := uploadContext(ctx)
		defer stop()
		ctx = uctx
	case strings.TrimSpace(req.GetFileUrl()) != "":
		if msg := biz.ValidateSunoFileURL(req.GetFileUrl()); msg != "" {
			return nil, v0InvalidRequest(msg)
		}
		in.URL = strings.TrimSpace(req.GetFileUrl())
	default:
		return nil, biz.ErrSunoFileSourceRequired
	}
	f, err := s.files.Create(ctx, bearerFromContext(ctx), in)
	if err != nil {
		return nil, err
	}
	noStore(ctx)
	return v0File(f), nil
}

// uploadContext is the context an upload is stored in. The server's
// handler timeout is sized for JSON calls: an upload is bounded by
// biz.SunoFileUploadTimeout instead, as long as its body may take to
// arrive. A client that goes away still ends it: while it is sending,
// reading the body fails; once it has sent everything, net/http cancels
// the request, which cancels the upload (not the handler timeout, which
// ends the request's context with DeadlineExceeded rather than Canceled).
// Once that timeout has passed the context no longer reports a client that
// leaves; only one gone between its last byte and the reply is missed then,
// and its file is left like any other unused one.
func uploadContext(ctx context.Context) (context.Context, func()) {
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), biz.SunoFileUploadTimeout)
	stopAfter := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			cancel()
		}
	})
	return uctx, func() {
		stopAfter()
		cancel()
	}
}

// Limits on the multipart parts that may come before "file".
const (
	uploadFieldMaxBytes = 64 << 10
	uploadMaxFields     = 16
)

// uploadedFile returns the part "file" of a multipart POST /v0/files, to be
// read as it arrives, and its file name. Parts before it are skipped (at
// most uploadMaxFields of them, each at most uploadFieldMaxBytes); parts
// after it are never read. upload is false for a JSON body. The request
// decoder checked the content type and capped the body's size.
func uploadedFile(ctx context.Context) (body io.Reader, name string, upload bool, err error) {
	r, ok := khttp.RequestFromServerContext(ctx)
	if !ok || r == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "multipart/") {
		return nil, "", false, nil
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", true, v0InvalidRequest("invalid multipart/form-data body")
	}
	for skipped := 0; ; skipped++ {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, "", true, v0InvalidRequest(`send the file as the multipart part "file"`)
		}
		if err != nil {
			return nil, "", true, multipartReadError(err)
		}
		if part.FormName() == "file" {
			return part, part.FileName(), true, nil
		}
		if skipped >= uploadMaxFields {
			return nil, "", true, v0InvalidRequest(`too many multipart parts before "file"`)
		}
		n, err := io.Copy(io.Discard, io.LimitReader(part, uploadFieldMaxBytes+1))
		if err != nil {
			return nil, "", true, multipartReadError(err)
		}
		if n > uploadFieldMaxBytes {
			return nil, "", true, v0InvalidRequest(fmt.Sprintf("multipart part %q is too large", part.FormName()))
		}
	}
}

func multipartReadError(err error) error {
	var maxErr *stdhttp.MaxBytesError
	if errors.As(err, &maxErr) {
		return biz.ErrSunoFileTooLarge
	}
	return v0InvalidRequest("invalid multipart/form-data body")
}

// V0GetFile returns a file's state.
func (s *SunoGatewayService) V0GetFile(ctx context.Context, req *sunov0.V0FileIDRequest) (*sunov0.V0File, error) {
	f, err := s.files.Get(ctx, bearerFromContext(ctx), req.GetId())
	if err != nil {
		return nil, err
	}
	noStore(ctx)
	return v0File(f), nil
}

func v0File(f *biz.SunoFile) *sunov0.V0File {
	out := &sunov0.V0File{
		Id:        f.ID.String(),
		Status:    f.Status,
		Filename:  f.Filename,
		Size:      int32(f.Size), // at most SunoFileMaxBytes (80 MiB)
		CreatedAt: f.CreatedAt.UTC().Format(time.RFC3339),
	}
	if f.LastUsedAt != nil {
		out.LastUsedAt = wrapperspb.String(f.LastUsedAt.UTC().Format(time.RFC3339))
	}
	if f.Status == biz.SunoFileError {
		msg := f.ErrorCode
		if f.ErrorMessage != "" {
			msg = f.ErrorCode + ": " + f.ErrorMessage
		}
		out.Error = wrapperspb.String(msg)
	}
	return out
}

// validateFileRef enforces that exactly one of idField or urlField is supplied
// and checks URL syntax when urlField is used.
func validateFileRef(idField, urlField, rawID, rawURL string) (string, string, error) {
	fileID, fileURL, msg := biz.ValidateSunoFileRef(idField, urlField, rawID, rawURL)
	if msg != "" {
		return "", "", v0InvalidRequest(msg)
	}
	return fileID, fileURL, nil
}

// V0UploadAudio uploads a ready file (file_id) or public URL (file_url) to
// Suno as a clip, in the background.
func (s *SunoGatewayService) V0UploadAudio(ctx context.Context, req *sunov0.V0UploadAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	fileID, fileURL, err := validateFileRef("file_id", "file_url", req.GetFileId(), req.GetFileUrl())
	if err != nil {
		return nil, err
	}
	route := &biz.SunoGatewayRoute{
		Operation:       biz.SunoOperationUpload,
		Capability:      biz.SunoCapUpload,
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		FreeCredits:     true,
		TracksAsyncClip: true,
	}
	body := &sunov0.V0UploadAudioRequest{
		FileId:  fileID,
		FileUrl: fileURL,
		Title:   strings.TrimSpace(req.GetTitle()),
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/uploads", body, out); err != nil {
		return nil, err
	}
	return out, nil
}

// V0CreateMIDIUpload uploads a ready file (file_id) or public URL (file_url)
// to Suno as a MIDI score, in the background.
func (s *SunoGatewayService) V0CreateMIDIUpload(ctx context.Context, req *sunov0.V0MIDIUploadRequest) (*sunov0.V0SubmissionResponse, error) {
	fileID, fileURL, err := validateFileRef("file_id", "file_url", req.GetFileId(), req.GetFileUrl())
	if err != nil {
		return nil, err
	}
	route := &biz.SunoGatewayRoute{
		Operation:     biz.SunoOperationMIDIUpload,
		Capability:    biz.SunoCapUpload,
		RequiredModel: biz.StudioModelV6Wild,
		FixedModel:    true,
		AffinityMode:  biz.AffinityNone,
		EmitsType:     biz.SunoResourceMIDIUpload,
		FreeCredits:   true,
	}
	body := &sunov0.V0MIDIUploadRequest{
		FileId:  fileID,
		FileUrl: fileURL,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/midi/uploads", body, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateSounds(ctx context.Context, req *sunov0.V0CreateSoundsRequest) (*sunov0.V0SubmissionResponse, error) {
	if strings.TrimSpace(req.GetDescription()) == "" {
		return nil, v0InvalidRequest("description is required")
	}
	// Sounds runs on Studio's dedicated chirp-sfx backend (task: "sound"),
	// which ignores mv — do not require v6 or apply account v6 mappings.
	route := &biz.SunoGatewayRoute{
		Operation:       "sounds",
		Capability:      biz.SunoCapSounds,
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/sounds", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateSpeech(ctx context.Context, req *sunov0.V0CreateSpeechRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	if err := rejectDurationModifiers(req.DurationGuidance, req.DurationStrict); err != nil {
		return nil, err
	}
	if err := validateVocalGender(req.GetVocalGender()); err != nil {
		return nil, err
	}
	if err := validateControls(req.GetControls()); err != nil {
		return nil, err
	}
	route := &biz.SunoGatewayRoute{
		Operation:       "speech",
		Capability:      biz.SunoCapSpeech,
		RequiredModel:   biz.StudioModelV6Mini,
		FixedModel:      true,
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	if vid := strings.TrimSpace(req.GetVoiceId()); vid != "" {
		route.Capability = biz.SunoCapVoiceGenerate
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceVoice
		route.AffinityID = vid
		route.RequiresPaidPlan = true
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/speech", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateLyrics(ctx context.Context, req *sunov0.V0CreateLyricsRequest) (*sunov0.V0LyricsResponse, error) {
	if strings.TrimSpace(req.GetPrompt()) == "" {
		return nil, v0InvalidRequest("prompt is required")
	}
	route := &biz.SunoGatewayRoute{
		Operation:    "lyrics",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityNone,
		FreeCredits:  true,
	}
	out := &sunov0.V0LyricsResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/lyrics", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0UpsampleStyle(ctx context.Context, req *sunov0.V0UpsampleStyleRequest) (*sunov0.V0UpsampleStyleResponse, error) {
	if strings.TrimSpace(req.GetStyle()) == "" {
		return nil, v0InvalidRequest("style is required")
	}
	route := &biz.SunoGatewayRoute{
		Operation:    "lyrics",
		FeatureKey:   "style_upsample",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityNone,
		FreeCredits:  true,
	}
	out := &sunov0.V0UpsampleStyleResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/styles/upsample", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

// The voice routes follow the enrolment flow, whose steps and their order
// POST /v0/voices documents. The service only names the step on the route
// and passes the request on: which upstream account takes it, and what is
// recorded afterwards, is the voice usecase's.
func (s *SunoGatewayService) V0GetVoice(ctx context.Context, req *sunov0.V0VoiceIDRequest) (*sunov0.V0VoiceItem, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:  biz.VoiceOperationEnroll,
		VoiceStep:  biz.VoiceStepGetVoice,
		Capability: biz.SunoCapVoiceRead,
		AffinityID: id,
	}
	out := &sunov0.V0VoiceItem{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices/"+id, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateVoice(ctx context.Context, req *sunov0.V0CreateVoiceRequest) (*sunov0.V0SubmissionResponse, error) {
	fileID, fileURL, err := validateFileRef("file_id", "file_url", req.GetFileId(), req.GetFileUrl())
	if err != nil {
		return nil, err
	}
	verFileID, verFileURL, err := validateFileRef("verification_file_id", "verification_file_url", req.GetVerificationFileId(), req.GetVerificationFileUrl())
	if err != nil {
		return nil, err
	}
	phraseID := strings.TrimSpace(req.GetPhraseId())
	if phraseID == "" {
		return nil, v0InvalidRequest("phrase_id is required")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		return nil, v0InvalidRequest("name is required")
	}
	for field, v := range map[string]*float64{"vocal_start_s": req.VocalStartS, "vocal_end_s": req.VocalEndS} {
		if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0) {
			return nil, v0InvalidRequest(field + " must be a number of seconds, at least 0")
		}
	}
	if req.VocalEndS != nil && req.GetVocalEndS() <= req.GetVocalStartS() {
		return nil, v0InvalidRequest("vocal_end_s must be greater than vocal_start_s")
	}
	route := &biz.SunoGatewayRoute{
		Operation:        biz.VoiceOperationEnroll,
		VoiceStep:        biz.VoiceStepCreate,
		Capability:       biz.SunoCapVoiceEnroll,
		AffinityMode:     biz.AffinityNone,
		RequiresPaidPlan: true,
		VoiceCreate: biz.SunoVoiceCreateParams{
			FileID:              fileID,
			FileURL:             fileURL,
			VerificationFileID:  verFileID,
			VerificationFileURL: verFileURL,
			PhraseID:            phraseID,
			Name:                name,
			Description:         strings.TrimSpace(req.GetDescription()),
			VocalStartS:         req.GetVocalStartS(),
			VocalEndS:           req.GetVocalEndS(),
			UserInputStyles:     strings.TrimSpace(req.GetUserInputStyles()),
			SingerSkillLevel:    strings.TrimSpace(req.GetSingerSkillLevel()),
		},
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeRaw(ctx, route, stdhttp.MethodPost, "/v0/voices", "", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetVoicePhrase(ctx context.Context, req *sunov0.V0VoicePhraseRequest) (*sunov0.V0VoicePhraseResponse, error) {
	route := &biz.SunoGatewayRoute{
		Operation:        biz.VoiceOperationEnroll,
		VoiceStep:        biz.VoiceStepPhrase,
		Capability:       biz.SunoCapVoiceEnroll,
		RequiresPaidPlan: true,
		VoiceLanguage:    strings.TrimSpace(req.GetLanguage()),
	}
	out := &sunov0.V0VoicePhraseResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices/phrase", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateVoiceFromAudio(ctx context.Context, req *sunov0.V0CreateVoiceFromAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	audioID := strings.TrimSpace(req.GetAudioId())
	if audioID == "" {
		return nil, v0InvalidRequest("audio_id is required")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		return nil, v0InvalidRequest("name is required")
	}
	start := 0.0
	end := biz.VoiceVocalMaxSeconds
	if req.VocalStartS != nil || req.VocalEndS != nil {
		if req.VocalStartS != nil {
			start = *req.VocalStartS
		}
		if req.VocalEndS != nil {
			end = *req.VocalEndS
		} else {
			end = start + biz.VoiceVocalMaxSeconds
		}
		if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) || start < 0 || end <= start {
			return nil, v0InvalidRequest("vocal_end_s must be greater than vocal_start_s (and vocal_start_s >= 0)")
		}
		span := end - start
		if span < biz.VoiceSampleMinSeconds || span > biz.VoiceVocalMaxSeconds {
			return nil, v0InvalidRequest("vocal span (vocal_end_s - vocal_start_s) must be between 10 and 30 seconds")
		}
	}
	route := &biz.SunoGatewayRoute{
		Operation:        biz.VoiceOperationEnroll,
		VoiceStep:        biz.VoiceStepFromAudio,
		Capability:       biz.SunoCapVoiceEnroll,
		RequiresPaidPlan: true,
		VoiceFromAudio: biz.SunoVoiceFromAudioParams{
			AudioID:     audioID,
			Name:        name,
			Description: strings.TrimSpace(req.GetDescription()),
			Style:       strings.TrimSpace(req.GetStyle()),
			Language:    strings.TrimSpace(req.GetLanguage()),
			VocalStartS: start,
			VocalEndS:   end,
		},
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/voices/from-audio", proto.Clone(req), out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) executeJSON(ctx context.Context, route *biz.SunoGatewayRoute, method, path string, reqMsg, respMsg proto.Message) error {
	var body []byte
	var ct string
	if reqMsg != nil {
		var err error
		body, err = v0UpstreamMarshalOpts.Marshal(reqMsg)
		if err != nil {
			return v0InvalidRequest(fmt.Sprintf("failed to encode request: %v", err))
		}
		ct = "application/json"
	}
	return s.executeRaw(ctx, route, method, path, ct, body, respMsg)
}

type gatewayClientPathKey struct{}

func withGatewayClientPath(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, gatewayClientPathKey{}, path)
}

func gatewayClientPathFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(gatewayClientPathKey{}).(string); ok {
		return v
	}
	return ""
}

func (s *SunoGatewayService) executeRaw(ctx context.Context, route *biz.SunoGatewayRoute, method, path, contentType string, body []byte, respMsg proto.Message) error {
	var (
		rawQuery    string
		bearerToken string
		clientIP    string
		userAgent   string
	)
	if r, ok := khttp.RequestFromServerContext(ctx); ok && r != nil {
		rawQuery = r.URL.RawQuery
		bearerToken = extractBearerToken(r.Header.Get("Authorization"))
		userAgent = r.UserAgent()
		if s.ips != nil {
			clientIP = s.ips.IP(r)
		}
	}
	// Always mint request IDs server-side so callers cannot collide asynq
	// TaskIDs or overwrite another key's usage log via X-Request-Id.
	reqID := uuid.NewString()

	resp := s.uc.Handle(ctx, biz.SunoGatewayRequest{
		RequestID:   reqID,
		Method:      method,
		Path:        path,
		ClientPath:  gatewayClientPathFromContext(ctx),
		RawQuery:    rawQuery,
		ContentType: contentType,
		Body:        body,
		BearerToken: bearerToken,
		ClientIP:    clientIP,
		UserAgent:   userAgent,
		Route:       route,
	})

	if tr, ok := transport.FromServerContext(ctx); ok {
		hdr := tr.ReplyHeader()
		if resp.RequestID != "" {
			hdr.Set("X-Request-Id", resp.RequestID)
		}
		hdr.Set("Cache-Control", "no-store")
	}

	if resp.StatusCode >= 400 {
		code, msg := parseV0ErrorBody(resp.StatusCode, resp.Body)
		return kerrors.New(resp.StatusCode, strings.ToUpper(code), msg)
	}

	if respMsg != nil && len(bytes.TrimSpace(resp.Body)) > 0 {
		if err := v0UpstreamUnmarshalOpts.Unmarshal(resp.Body, respMsg); err != nil {
			return kerrors.InternalServer("INTERNAL_ERROR", fmt.Sprintf("failed to decode upstream response: %v", err))
		}
	}
	return nil
}

func v0InvalidRequest(msg string) error {
	return kerrors.BadRequest("INVALID_REQUEST", msg)
}

func validateOptionalWindow(startS, endS *float64) error {
	if startS != nil {
		v := *startS
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return v0InvalidRequest("start_s must be >= 0")
		}
	}
	if endS != nil {
		v := *endS
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return v0InvalidRequest("end_s must be > 0")
		}
	}
	if startS != nil && endS != nil && *endS <= *startS {
		return v0InvalidRequest("end_s must be greater than start_s")
	}
	return nil
}

func validateVocalGender(raw string) error {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return nil
	}
	switch v {
	case "male", "female", "m", "f":
		return nil
	default:
		return v0InvalidRequest(`vocal_gender must be one of "male", "female", "m", "f"`)
	}
}

func validateControls(c *sunov0.V0GenerationControls) error {
	if c == nil {
		return nil
	}
	for _, f := range []struct {
		name string
		val  *float64
	}{
		{"controls.audio_influence", c.AudioInfluence},
		{"controls.style_influence", c.StyleInfluence},
		{"controls.weirdness", c.Weirdness},
	} {
		if f.val == nil {
			continue
		}
		v := *f.val
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return v0InvalidRequest(f.name + " must be between 0 and 1")
		}
	}
	if c.Variety != nil {
		if v := *c.Variety; v < 0 || v > 4 {
			return v0InvalidRequest("controls.variety must be between 0 and 4")
		}
	}
	return nil
}

// rejectDurationModifiers refuses the official API's lyric guidance and hard
// length cap. Studio has no counterpart for either, so a request that sends
// them, whichever value, is told so instead of being served without them.
func rejectDurationModifiers(guidance, strict *bool) error {
	for _, f := range []struct {
		name string
		set  *bool
	}{
		{"duration_guidance", guidance},
		{"duration_strict", strict},
	} {
		if f.set != nil {
			return v0InvalidRequest(f.name + " is not supported by this gateway: leave it out")
		}
	}
	return nil
}

func parseV0ErrorBody(status int, body []byte) (code, msg string) {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		code = strings.TrimSpace(parsed.Code)
		msg = strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Message)
		}
	}
	if code == "" {
		code = strings.ToLower(strings.ReplaceAll(stdhttp.StatusText(status), " ", "_"))
		if code == "" {
			code = "upstream_error"
		}
	}
	if msg == "" {
		msg = stdhttp.StatusText(status)
		if msg == "" {
			msg = "Request failed"
		}
	}
	return code, msg
}

func extractBearerToken(header string) string {
	header = strings.TrimSpace(header)
	if len(header) < 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}
