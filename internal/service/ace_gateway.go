package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	acev0 "github.com/flymuxdotdev/suno2api-go/api/ace/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// AceGatewayService implements acev0.AceV0GatewayServiceHTTPServer under /ace/v0/.
type AceGatewayService struct {
	acev0.UnimplementedAceV0GatewayServiceServer

	gw       *biz.AceGatewayUsecase
	pipeline *biz.AceClipPipelineUsecase
}

func NewAceGatewayService(gw *biz.AceGatewayUsecase, pipeline *biz.AceClipPipelineUsecase) *AceGatewayService {
	return &AceGatewayService{gw: gw, pipeline: pipeline}
}

func (s *AceGatewayService) AceV0CreateUpload(ctx context.Context, req *acev0.AceV0CreateUploadRequest) (*acev0.AceV0UploadResponse, error) {
	noStore(ctx)
	data, name, inline, err := readAceUploadMultipart(ctx, req)
	if err != nil {
		return nil, err
	}
	if inline {
		uctx, stop := uploadContext(ctx)
		defer stop()
		ctx = uctx
	}
	if inline && strings.TrimSpace(req.GetFileUrl()) != "" {
		return nil, v0InvalidRequest("send either multipart file or file_url, not both")
	}
	filename := strings.TrimSpace(req.GetFilename())
	if filename == "" {
		filename = name
	}
	up, err := s.gw.CreateUpload(ctx, bearerFromContext(ctx), biz.AceCreateUploadInput{
		Data:     data,
		FileURL:  req.GetFileUrl(),
		Kind:     req.GetKind(),
		Filename: filename,
		Title:    req.GetTitle(),
	})
	if err != nil {
		return nil, err
	}
	return aceUploadToProto(up), nil
}

// readAceUploadMultipart parses a multipart/form-data POST /ace/v0/uploads
// request via MultipartReader, extracting the "file" part (capped at
// biz.SunoFileMaxBytes) along with optional "kind", "title", and "filename"
// fields regardless of part order. Returns inline=false for JSON requests.
func readAceUploadMultipart(ctx context.Context, req *acev0.AceV0CreateUploadRequest) (data []byte, filename string, inline bool, err error) {
	r, ok := khttp.RequestFromServerContext(ctx)
	if !ok || r == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "multipart/") {
		return nil, "", false, nil
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", true, v0InvalidRequest("invalid multipart/form-data body")
	}
	var hasFile bool
	for fields := 0; ; {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", true, multipartReadError(err)
		}
		switch part.FormName() {
		case "file":
			if hasFile {
				_ = part.Close()
				return nil, "", true, v0InvalidRequest(`send only one multipart part "file"`)
			}
			b, rerr := io.ReadAll(io.LimitReader(part, biz.SunoFileMaxBytes+1))
			_ = part.Close()
			if rerr != nil {
				return nil, "", true, multipartReadError(rerr)
			}
			if int64(len(b)) > biz.SunoFileMaxBytes {
				return nil, "", true, biz.ErrSunoFileTooLarge
			}
			data = b
			filename = part.FileName()
			hasFile = true
		default:
			fields++
			if fields > uploadMaxFields {
				_ = part.Close()
				return nil, "", true, v0InvalidRequest("too many multipart form fields")
			}
			b, rerr := io.ReadAll(io.LimitReader(part, uploadFieldMaxBytes+1))
			_ = part.Close()
			if rerr != nil {
				return nil, "", true, multipartReadError(rerr)
			}
			if len(b) > uploadFieldMaxBytes {
				return nil, "", true, v0InvalidRequest(fmt.Sprintf("multipart part %q is too large", part.FormName()))
			}
			val := strings.TrimSpace(string(b))
			switch part.FormName() {
			case "kind":
				if req.Kind == "" {
					req.Kind = val
				}
			case "title":
				if req.Title == "" {
					req.Title = val
				}
			case "filename":
				if req.Filename == "" {
					req.Filename = val
				}
			}
		}
	}
	if !hasFile {
		return nil, "", true, v0InvalidRequest(`send the file as the multipart part "file"`)
	}
	return data, filename, true, nil
}

func (s *AceGatewayService) AceV0GetUpload(ctx context.Context, req *acev0.AceV0UploadIDRequest) (*acev0.AceV0UploadResponse, error) {
	noStore(ctx)
	uploadID, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, v0InvalidRequest("invalid upload id")
	}
	up, err := s.gw.GetUpload(ctx, bearerFromContext(ctx), uploadID)
	if err != nil {
		return nil, err
	}
	return aceUploadToProto(up), nil
}

func (s *AceGatewayService) AceV0CreateAudio(ctx context.Context, req *acev0.AceV0CreateAudioRequest) (*acev0.AceV0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	refs := make([]biz.AceReferenceInput, 0, len(req.GetReferences()))
	for _, r := range req.GetReferences() {
		if r == nil {
			continue
		}
		refs = append(refs, biz.AceReferenceInput{
			UploadID: r.GetUploadId(),
			AudioID:  r.GetAudioId(),
			StemID:   r.GetStemId(),
			StemOf:   r.GetStemOf(),
			Name:     r.GetName(),
			Ref:      r.GetRef(),
		})
	}
	media := make([]biz.AceMediaInput, 0, len(req.GetMedia()))
	for _, m := range req.GetMedia() {
		if m == nil {
			continue
		}
		media = append(media, biz.AceMediaInput{
			Kind:     m.GetKind(),
			UploadID: m.GetUploadId(),
			URL:      m.GetUrl(),
			Name:     m.GetName(),
		})
	}
	task, err := s.gw.CreateAudioWithRefs(ctx, bearerFromContext(ctx), biz.AceCreateAudioRequestInput{
		Description:     req.GetDescription(),
		Style:           req.GetStyle(),
		Lyrics:          req.GetLyrics(),
		Title:           req.GetTitle(),
		Model:           req.GetModel(),
		Instrumental:    req.GetInstrumental(),
		Duration:        req.Duration,
		StyleInfluence:  req.StyleInfluence,
		AudioInfluence:  req.AudioInfluence,
		BPM:             req.Bpm,
		Key:             req.GetKey(),
		TimeSignature:   req.GetTimeSignature(),
		NegativeStyle:   req.GetNegativeStyle(),
		Think:           req.Think,
		Mode:            req.GetMode(),
		LyricsMode:      req.GetLyricsMode(),
		References:      refs,
		Media:           media,
		StepRefUploadID: req.GetStepRefUploadId(),
	})
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0CreateCover(ctx context.Context, req *acev0.AceV0CreateCoverRequest) (*acev0.AceV0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	task, err := s.gw.CreateCover(ctx, bearerFromContext(ctx), biz.AceCreateCoverInput{
		SourceID:       req.GetId(),
		Style:          req.GetStyle(),
		Lyrics:         req.GetLyrics(),
		Title:          req.GetTitle(),
		Model:          req.GetModel(),
		Instrumental:   req.GetInstrumental(),
		Duration:       req.Duration,
		StyleInfluence: req.StyleInfluence,
		AudioInfluence: req.AudioInfluence,
		LyricsMode:     req.GetLyricsMode(),
		StemID:         req.GetStemId(),
	})
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0CreateMashup(ctx context.Context, req *acev0.AceV0CreateMashupRequest) (*acev0.AceV0SubmissionResponse, error) {
	if req.Duration != nil && req.GetDuration() <= 0 {
		return nil, v0InvalidRequest("duration must be positive")
	}
	task, err := s.gw.CreateMashup(ctx, bearerFromContext(ctx), biz.AceCreateMashupInput{
		SourceID:           req.GetId(),
		AdditionalAudioIDs: req.GetAdditionalAudioIds(),
		Style:              req.GetStyle(),
		Lyrics:             req.GetLyrics(),
		LyricsMode:         req.GetLyricsMode(),
		Title:              req.GetTitle(),
		Model:              req.GetModel(),
		Instrumental:       req.GetInstrumental(),
		Duration:           req.Duration,
		StyleInfluence:     req.StyleInfluence,
		AudioInfluence:     req.AudioInfluence,
	})
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0GetTask(ctx context.Context, req *acev0.AceV0TaskIDRequest) (*acev0.AceV0TaskResponse, error) {
	taskID, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, v0InvalidRequest("invalid task id")
	}
	task, clips, err := s.gw.GetTask(ctx, bearerFromContext(ctx), taskID)
	if err != nil {
		return nil, err
	}
	pbClips := make([]*acev0.AceV0AudioClipResponse, len(clips))
	for i, c := range clips {
		pbClips[i] = s.aceClipToProto(ctx, c)
	}
	out := &acev0.AceV0TaskResponse{
		Id:        task.ID.String(),
		RequestId: task.RequestID,
		Operation: task.Operation,
		Status:    task.Status,
		Model:     task.Model,
		Clips:     pbClips,
		CreatedAt: task.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: task.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if task.ErrorMessage != "" {
		out.Error = wrapperspb.String(task.ErrorMessage)
	}
	if task.Result != nil {
		if task.Result.Stems != nil {
			tracks := make([]*acev0.AceV0StemTrack, len(task.Result.Stems.Tracks))
			for i, t := range task.Result.Stems.Tracks {
				pbTrack := &acev0.AceV0StemTrack{
					Id:    t.ID,
					Type:  t.Type,
					Empty: t.Empty,
				}
				if t.Duration != nil {
					pbTrack.Duration = wrapperspb.Double(*t.Duration)
				}
				if !t.Empty && t.ObjectKey != "" && s.pipeline != nil {
					fn := task.Result.Stems.SourceAudioID + "-" + t.Type + ".mp3"
					if u, _ := s.pipeline.PresignObjectURL(ctx, t.ObjectKey, fn); u != "" {
						pbTrack.AudioUrl = wrapperspb.String(u)
					}
				}
				tracks[i] = pbTrack
			}
			out.Stems = &acev0.AceV0StemsResult{
				SourceAudioId: task.Result.Stems.SourceAudioID,
				Mode:          task.Result.Stems.Mode,
				Tracks:        tracks,
			}
		}
		if task.Result.Score != nil {
			pbScore := &acev0.AceV0ScoreResponse{
				AudioId:   task.Result.Score.SourceAudioID,
				Status:    "complete",
				Abc:       task.Result.Score.ABC,
				ScoreJson: task.Result.Score.ScoreJSON,
			}
			if task.Result.Score.BPM != nil {
				pbScore.Bpm = wrapperspb.Double(*task.Result.Score.BPM)
			}
			if task.Result.Score.Seconds != nil {
				pbScore.Seconds = wrapperspb.Double(*task.Result.Score.Seconds)
			}
			if task.Result.Score.Offset != nil {
				pbScore.Offset = wrapperspb.Double(*task.Result.Score.Offset)
			}
			out.Score = pbScore
		}
		if task.Result.MIDI != nil {
			pbMIDI := &acev0.AceV0MIDIResult{
				SourceAudioId: task.Result.MIDI.SourceAudioID,
				Format:        task.Result.MIDI.Format,
			}
			if task.Result.MIDI.ObjectKey != "" && s.pipeline != nil {
				u, exp := s.pipeline.PresignObjectURL(ctx, task.Result.MIDI.ObjectKey, task.Result.MIDI.Filename)
				pbMIDI.Url = u
				if exp != "" {
					pbMIDI.ExpiresAt = wrapperspb.String(exp)
				}
			}
			out.Midi = pbMIDI
		}
	}
	return out, nil
}

func (s *AceGatewayService) AceV0GetAudio(ctx context.Context, req *acev0.AceV0ClipIDRequest) (*acev0.AceV0AudioClipResponse, error) {
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	clip, err := s.gw.GetAudio(ctx, bearerFromContext(ctx), clipID)
	if err != nil {
		return nil, err
	}
	return s.aceClipToProto(ctx, clip), nil
}

func (s *AceGatewayService) AceV0DownloadAudio(ctx context.Context, req *acev0.AceV0DownloadAudioRequest) (*acev0.AceV0AudioDownloadResponse, error) {
	noStore(ctx)
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	res, err := s.gw.DownloadAudio(ctx, bearerFromContext(ctx), clipID, req.GetFormat())
	if err != nil {
		return nil, err
	}
	out := &acev0.AceV0AudioDownloadResponse{
		Status: res.Status,
		Format: res.Format,
		Url:    res.URL,
	}
	if res.ExpiresAt != "" {
		out.ExpiresAt = wrapperspb.String(res.ExpiresAt)
	}
	if res.Message != "" {
		out.Message = wrapperspb.String(res.Message)
	}
	return out, nil
}

func (s *AceGatewayService) AceV0CreateStems(ctx context.Context, req *acev0.AceV0CreateStemsRequest) (*acev0.AceV0SubmissionResponse, error) {
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	task, err := s.gw.CreateStems(ctx, bearerFromContext(ctx), clipID, req.GetMode())
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0TranscribeAudio(ctx context.Context, req *acev0.AceV0ClipIDRequest) (*acev0.AceV0SubmissionResponse, error) {
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	task, err := s.gw.TranscribeAudio(ctx, bearerFromContext(ctx), clipID)
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0GetAudioScore(ctx context.Context, req *acev0.AceV0ClipIDRequest) (*acev0.AceV0ScoreResponse, error) {
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	res, err := s.gw.GetAudioScore(ctx, bearerFromContext(ctx), clipID)
	if err != nil {
		return nil, err
	}
	out := &acev0.AceV0ScoreResponse{
		AudioId:   res.AudioID,
		Status:    res.Status,
		Abc:       res.ABC,
		ScoreJson: res.ScoreJSON,
	}
	if res.BPM != nil {
		out.Bpm = wrapperspb.Double(*res.BPM)
	}
	if res.Seconds != nil {
		out.Seconds = wrapperspb.Double(*res.Seconds)
	}
	if res.Offset != nil {
		out.Offset = wrapperspb.Double(*res.Offset)
	}
	if res.Error != "" {
		out.Error = wrapperspb.String(res.Error)
	}
	return out, nil
}

func (s *AceGatewayService) AceV0CreateMIDI(ctx context.Context, req *acev0.AceV0CreateMIDIRequest) (*acev0.AceV0SubmissionResponse, error) {
	clipID := strings.TrimSpace(req.GetId())
	if clipID == "" {
		return nil, v0InvalidRequest("clip id is required")
	}
	task, err := s.gw.CreateMIDI(ctx, bearerFromContext(ctx), clipID, req.GetFormat())
	if err != nil {
		return nil, err
	}
	return aceTaskSubmissionProto(task), nil
}

func (s *AceGatewayService) AceV0GenerateLyrics(ctx context.Context, req *acev0.AceV0GenerateLyricsRequest) (*acev0.AceV0GenerateLyricsResponse, error) {
	var ref *biz.AceReferenceInput
	if r := req.GetReference(); r != nil {
		ref = &biz.AceReferenceInput{
			UploadID: r.GetUploadId(),
			AudioID:  r.GetAudioId(),
			StemID:   r.GetStemId(),
			StemOf:   r.GetStemOf(),
			Name:     r.GetName(),
			Ref:      r.GetRef(),
		}
	}
	res, err := s.gw.GenerateLyrics(ctx, bearerFromContext(ctx), biz.AceGenerateLyricsInput{
		Request:   req.GetRequest(),
		Style:     req.GetStyle(),
		Lyrics:    req.GetLyrics(),
		Title:     req.GetTitle(),
		Model:     req.GetModel(),
		Reference: ref,
		History:   req.GetHistory(),
	})
	if err != nil {
		return nil, err
	}
	return &acev0.AceV0GenerateLyricsResponse{
		Lyrics: res.Lyrics,
		Title:  res.Title,
	}, nil
}

func (s *AceGatewayService) AceV0UpsampleStyle(ctx context.Context, req *acev0.AceV0UpsampleStyleRequest) (*acev0.AceV0UpsampleStyleResponse, error) {
	style, err := s.gw.UpsampleStyle(ctx, bearerFromContext(ctx), req.GetStyle(), req.GetModel(), req.GetLyrics())
	if err != nil {
		return nil, err
	}
	return &acev0.AceV0UpsampleStyleResponse{Style: style}, nil
}

func (s *AceGatewayService) AceV0SuggestStyleTags(ctx context.Context, req *acev0.AceV0SuggestStyleTagsRequest) (*acev0.AceV0SuggestStyleTagsResponse, error) {
	res, err := s.gw.SuggestStyleTags(ctx, bearerFromContext(ctx), req.GetStyle(), req.GetRow())
	if err != nil {
		return nil, err
	}
	return &acev0.AceV0SuggestStyleTagsResponse{
		Tags:    res.Tags,
		Starter: res.Starter,
	}, nil
}

func aceTaskSubmissionProto(task *biz.AceTask) *acev0.AceV0SubmissionResponse {
	return &acev0.AceV0SubmissionResponse{
		TaskId:    task.ID.String(),
		RequestId: task.RequestID,
		Status:    task.Status,
		Model:     task.Model,
	}
}

func aceUploadToProto(u *biz.AceUpload) *acev0.AceV0UploadResponse {
	out := &acev0.AceV0UploadResponse{
		Id:         u.ID.String(),
		Kind:       u.Kind,
		Status:     u.Status,
		Filename:   u.Filename,
		Title:      u.Title,
		Size:       u.Size,
		UpstreamId: u.UpstreamID,
		Lyrics:     u.Lyrics,
		Abc:        u.ABC,
		CreatedAt:  u.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:  u.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if u.Duration != nil {
		out.Duration = wrapperspb.Double(*u.Duration)
	}
	if u.ErrorMessage != "" {
		out.Error = wrapperspb.String(u.ErrorMessage)
	}
	return out
}

func (s *AceGatewayService) aceClipToProto(ctx context.Context, c *biz.AceClip) *acev0.AceV0AudioClipResponse {
	var audioURL, coverURL string
	if s.pipeline != nil && c.ClientVisibleStatus() == biz.ClipUpstreamComplete {
		audioURL, coverURL = s.pipeline.PresignClipURLs(ctx, c)
	}
	createdAt := c.UpstreamCreatedAt
	if createdAt == "" {
		createdAt = c.CreatedAt.UTC().Format(time.RFC3339)
	}
	out := &acev0.AceV0AudioClipResponse{
		Id:            c.ClipID,
		Status:        c.ClientVisibleStatus(),
		Title:         c.Title,
		Model:         c.Model,
		Style:         c.Style,
		Lyrics:        c.Lyrics,
		Description:   c.Description,
		SongUrl:       c.SongURL,
		AudioUrl:      audioURL,
		CoverImageUrl: coverURL,
		CreatedAt:     createdAt,
	}
	if c.Duration != nil {
		out.Duration = wrapperspb.Double(*c.Duration)
	}
	if c.ErrorMessage != "" {
		out.Error = wrapperspb.String(c.ErrorMessage)
	}
	return out
}
