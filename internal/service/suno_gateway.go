package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	stdhttp "net/http"
	"strconv"
	"strings"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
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

// SunoGatewayService implements sunov0.SunoV0GatewayServiceHTTPServer on top
// of Kratos' protobuf HTTP transport.
type SunoGatewayService struct {
	sunov0.UnimplementedSunoV0GatewayServiceServer

	uc  *biz.SunoGatewayUsecase
	ips *clientip.Resolver
}

// NewSunoGatewayService creates a SunoGatewayService.
func NewSunoGatewayService(uc *biz.SunoGatewayUsecase, ips *clientip.Resolver) *SunoGatewayService {
	return &SunoGatewayService{uc: uc, ips: ips}
}

func (s *SunoGatewayService) V0CreateAudio(ctx context.Context, req *sunov0.V0CreateAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	route := &biz.SunoGatewayRoute{
		Operation:       "generate",
		Capability:      biz.SunoCapAudio,
		Model:           strings.TrimSpace(req.GetModel()),
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	if vid := strings.TrimSpace(req.GetVoiceId()); vid != "" {
		route.Capability = biz.SunoCapVoiceGenerate
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceVoice
		route.AffinityID = vid
	} else if mid := strings.TrimSpace(req.GetMidiUploadId()); mid != "" {
		route.AffinityMode = biz.AffinityRequired
		route.AffinityType = biz.SunoResourceMIDIUpload
		route.AffinityID = mid
	} else if len(req.GetReferenceAudioIds()) > 0 {
		if refID := strings.TrimSpace(req.GetReferenceAudioIds()[0]); refID != "" {
			route.AffinityMode = biz.AffinityPreferred
			route.AffinityType = biz.SunoResourceClip
			route.AffinityID = refID
		}
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio", req, out); err != nil {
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

func (s *SunoGatewayService) V0PatchAudio(ctx context.Context, req *sunov0.V0PatchAudioRequest) (*sunov0.V0AudioPatchResponse, error) {
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0PatchAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
	}
	out := &sunov0.V0AudioPatchResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPatch, "/v0/audio/"+id, bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0DownloadAudio(ctx context.Context, req *sunov0.V0DownloadAudioRequest) (*sunov0.V0AudioDownloadResponse, error) {
	format := strings.TrimSpace(req.GetFormat())
	if format != "" && format != "mp3" && format != "wav" {
		return nil, v0InvalidRequest(`format must be one of "mp3", "wav"`)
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
	}
	out := &sunov0.V0AudioDownloadResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/download", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateCover(ctx context.Context, req *sunov0.V0CoverAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0CoverAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "cover",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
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
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0ExtendAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "extend",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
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
		return nil, biz.Invalid("end_s must be greater than start_s (and start_s >= 0)")
	}
	bodyMsg := proto.Clone(req).(*sunov0.V0InfillAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "infill",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityRequired,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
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
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0MashupAudioRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:       "cover",
		Capability:      biz.SunoCapAudio,
		AffinityMode:    biz.AffinityPreferred,
		AffinityType:    biz.SunoResourceClip,
		AffinityID:      id,
		Model:           strings.TrimSpace(req.GetModel()),
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/mashups", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateStems(ctx context.Context, req *sunov0.V0CreateStemsRequest) (*sunov0.V0SubmissionResponse, error) {
	mode := strings.TrimSpace(req.GetMode())
	if mode != "two" && mode != "twelve" {
		return nil, v0InvalidRequest(`mode must be one of "two", "twelve"`)
	}
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0CreateStemsRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:    "stems",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
		EmitsType:    biz.SunoResourceStemGroup,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/"+id+"/stems", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetStems(ctx context.Context, req *sunov0.V0GetStemsRequest) (*structpb.Struct, error) {
	id := strings.TrimSpace(req.GetId())
	groupID := strings.TrimSpace(req.GetGroupId())
	route := &biz.SunoGatewayRoute{
		Operation:    "stems",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/audio/"+id+"/stems/"+groupID, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateMIDI(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:    "midi",
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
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
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityPreferred,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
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
		Capability:   biz.SunoCapAudio,
		AffinityMode: biz.AffinityPreferred,
		AffinityType: biz.SunoResourceClip,
		AffinityID:   id,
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

func (s *SunoGatewayService) V0UploadAudio(ctx context.Context, req *sunov0.V0UploadAudioRequest) (*sunov0.V0SubmissionResponse, error) {
	if len(req.GetFile()) == 0 {
		return nil, v0InvalidRequest(`multipart field "file" is required`)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	filename := strings.TrimSpace(req.GetFilename())
	if filename == "" {
		filename = "upload.mp3"
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to encode multipart upload")
	}
	if _, err := part.Write(req.GetFile()); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to encode multipart upload")
	}
	if title := strings.TrimSpace(req.GetTitle()); title != "" {
		if err := mw.WriteField("title", title); err != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to encode multipart upload")
		}
	}
	if err := mw.Close(); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to encode multipart upload")
	}

	route := &biz.SunoGatewayRoute{
		Operation:    "export",
		Capability:   biz.SunoCapUpload,
		AffinityMode: biz.AffinityNone,
		EmitsType:    biz.SunoResourceClip,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeRaw(ctx, route, stdhttp.MethodPost, "/v0/audio/uploads", mw.FormDataContentType(), buf.Bytes(), out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateUploadSession(ctx context.Context, req *sunov0.V0UploadSessionRequest) (*sunov0.V0UploadSessionResponse, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "export",
		Capability:   biz.SunoCapUpload,
		AffinityMode: biz.AffinityNone,
		EmitsType:    biz.SunoResourceUploadSession,
	}
	out := &sunov0.V0UploadSessionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/upload-sessions", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CompleteUploadSession(ctx context.Context, req *sunov0.V0UploadSessionCompleteRequest) (*sunov0.V0SubmissionResponse, error) {
	id := strings.TrimSpace(req.GetId())
	bodyMsg := proto.Clone(req).(*sunov0.V0UploadSessionCompleteRequest)
	bodyMsg.Id = ""
	route := &biz.SunoGatewayRoute{
		Operation:    "export",
		Capability:   biz.SunoCapUpload,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceUploadSession,
		AffinityID:   id,
		EmitsType:    biz.SunoResourceClip,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/audio/upload-sessions/"+id+"/complete", bodyMsg, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateMIDIUpload(ctx context.Context, req *sunov0.V0MIDIUploadRequest) (*sunov0.V0MIDIUploadResponse, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "export",
		Capability:   biz.SunoCapUpload,
		AffinityMode: biz.AffinityNone,
		EmitsType:    biz.SunoResourceMIDIUpload,
	}
	out := &sunov0.V0MIDIUploadResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/midi/uploads", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CompleteMIDIUpload(ctx context.Context, req *sunov0.V0ClipIDRequest) (*structpb.Struct, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:    "export",
		Capability:   biz.SunoCapUpload,
		AffinityMode: biz.AffinityRequired,
		AffinityType: biz.SunoResourceMIDIUpload,
		AffinityID:   id,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/midi/uploads/"+id+"/complete", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateSounds(ctx context.Context, req *sunov0.V0CreateSoundsRequest) (*sunov0.V0SoundsResponse, error) {
	if strings.TrimSpace(req.GetDescription()) == "" {
		return nil, v0InvalidRequest("description is required")
	}
	route := &biz.SunoGatewayRoute{
		Operation:       "sounds",
		Capability:      biz.SunoCapSounds,
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SoundsResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/sounds", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateSpeech(ctx context.Context, req *sunov0.V0CreateSpeechRequest) (*sunov0.V0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	route := &biz.SunoGatewayRoute{
		Operation:       "speech",
		Capability:      biz.SunoCapSpeech,
		AffinityMode:    biz.AffinityNone,
		EmitsType:       biz.SunoResourceClip,
		TracksAsyncClip: true,
	}
	out := &sunov0.V0SubmissionResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/speech", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0ListVoices(ctx context.Context, _ *sunov0.V0ListVoicesRequest) (*sunov0.V0VoicesListResponse, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceRead,
		AffinityMode: biz.AffinityNone,
	}
	out := &sunov0.V0VoicesListResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateVoice(ctx context.Context, req *structpb.Struct) (*structpb.Struct, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceEnroll,
		AffinityMode: biz.AffinityNone,
		EmitsType:    biz.SunoResourceVoice,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/voices", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0UploadVoiceRecording(ctx context.Context, req *structpb.Struct) (*structpb.Struct, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceEnroll,
		AffinityMode: biz.AffinityNone,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/voices/recordings", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetVoicePhrase(ctx context.Context, _ *emptypb.Empty) (*structpb.Struct, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceEnroll,
		AffinityMode: biz.AffinityNone,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices/phrase", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0ListVoiceVerifications(ctx context.Context, _ *emptypb.Empty) (*structpb.Struct, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceEnroll,
		AffinityMode: biz.AffinityNone,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices/verifications", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0CreateVoiceVerification(ctx context.Context, req *structpb.Struct) (*structpb.Struct, error) {
	route := &biz.SunoGatewayRoute{
		Operation:    "generate",
		Capability:   biz.SunoCapVoiceEnroll,
		AffinityMode: biz.AffinityNone,
	}
	out := &structpb.Struct{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodPost, "/v0/voices/verifications", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SunoGatewayService) V0GetVoiceStatus(ctx context.Context, req *sunov0.V0ClipIDRequest) (*sunov0.V0VoiceStatusResponse, error) {
	id := strings.TrimSpace(req.GetId())
	route := &biz.SunoGatewayRoute{
		Operation:     "generate",
		IsVoiceStatus: true,
		AffinityMode:  biz.AffinityRequired,
		AffinityType:  biz.SunoResourceVoice,
		AffinityID:    id,
	}
	out := &sunov0.V0VoiceStatusResponse{}
	if err := s.executeJSON(ctx, route, stdhttp.MethodGet, "/v0/voices/"+id+"/status", nil, out); err != nil {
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

func (s *SunoGatewayService) executeRaw(ctx context.Context, route *biz.SunoGatewayRoute, method, path, contentType string, body []byte, respMsg proto.Message) error {
	var (
		reqID       string
		rawQuery    string
		bearerToken string
		clientIP    string
		userAgent   string
	)
	if r, ok := khttp.RequestFromServerContext(ctx); ok && r != nil {
		reqID = strings.TrimSpace(r.Header.Get("X-Request-Id"))
		rawQuery = r.URL.RawQuery
		bearerToken = extractBearerToken(r.Header.Get("Authorization"))
		userAgent = r.UserAgent()
		if s.ips != nil {
			clientIP = s.ips.IP(r)
		}
	}
	if reqID == "" || len(reqID) > 64 {
		reqID = uuid.NewString()
	}

	resp := s.uc.Handle(ctx, biz.SunoGatewayRequest{
		RequestID:   reqID,
		Method:      method,
		Path:        path,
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
		hdr.Set("X-Suno-Credits-Used", strconv.Itoa(resp.CreditsUsed))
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
