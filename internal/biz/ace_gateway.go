package biz

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const (
	aceCooldownRateLimit = 2 * time.Minute
	aceCooldownCredits   = 30 * time.Minute
	aceCooldownUpstream  = 90 * time.Second
	aceMaxFailoverTries  = 3

	aceMaxAudioUploadBytes = 32 << 20 // 32 MiB (gateway HTTP upload cap)
	aceMaxSheetMIDIBytes   = 2 << 20  // 2 MiB (acemusic.ai MIDI limit)
	aceMaxSheetXMLBytes    = 10 << 20 // 10 MiB (acemusic.ai MusicXML limit)
	aceMaxImageMediaBytes  = 10 << 20 // 10 MiB (acemusic.ai image limit)
	aceMaxVideoMediaBytes  = 32 << 20 // 32 MiB (gateway HTTP upload cap)
)

// AceTestGenerateInput holds parameters for live admin console SSE generation test.
type AceTestGenerateInput struct {
	Model        string
	Description  string
	Title        string
	Style        string
	Lyrics       string
	Instrumental bool
	Duration     *int32
}

// AceTestClip is one clip reported during an admin test generation stream.
type AceTestClip struct {
	ID            string
	Status        string
	Title         string
	Model         string
	Style         string
	Lyrics        string
	SongURL       string
	AudioURL      string
	CoverImageURL string
	Duration      *float64
	Error         string
}

// AceTestEvent is one progress event in the admin test generation SSE stream.
type AceTestEvent struct {
	Stage     string
	Message   string
	ElapsedMs int64
	RequestID string
	Clips     []AceTestClip
	Error     string
}

// AceDownloadResult is returned by AceGatewayUsecase.DownloadAudio.
type AceDownloadResult struct {
	Status    string
	Format    string
	URL       string
	ExpiresAt string
	Message   string
}

// AceReferenceInput represents one caller-supplied reference in /ace/v0/audio or /ace/v0/lyrics.
type AceReferenceInput struct {
	UploadID string
	AudioID  string
	StemID   string
	StemOf   string
	Name     string
	Ref      string
}

// AceMediaInput represents one caller-supplied visual media item in /ace/v0/audio.
type AceMediaInput struct {
	Kind     string // "file" or "link"
	UploadID string
	URL      string
	Name     string
}

// AceCreateAudioRequestInput wraps caller parameters for POST /ace/v0/audio.
type AceCreateAudioRequestInput struct {
	Description     string
	Style           string
	Lyrics          string
	Title           string
	Model           string
	Instrumental    bool
	Duration        *int32
	StyleInfluence  *int32
	AudioInfluence  *int32
	BPM             *int32
	Key             string
	TimeSignature   string
	NegativeStyle   string
	Think           *bool
	Mode            string
	LyricsMode      string
	References      []AceReferenceInput
	Media           []AceMediaInput
	StepRefUploadID string
}

// AceCreateUploadInput holds caller inputs for POST /ace/v0/uploads.
type AceCreateUploadInput struct {
	Data        []byte
	FileURL     string
	Kind        string
	Filename    string
	ContentType string
	Title       string
}

// AceCreateCoverInput holds caller inputs for POST /ace/v0/audio/{id}/covers.
type AceCreateCoverInput struct {
	SourceID       string
	Style          string
	Lyrics         string
	Title          string
	Model          string
	Instrumental   bool
	Duration       *int32
	StyleInfluence *int32
	AudioInfluence *int32
	LyricsMode     string
	StemID         string
}

// AceCreateMashupInput holds caller inputs for POST /ace/v0/audio/{id}/mashups.
type AceCreateMashupInput struct {
	SourceID           string
	AdditionalAudioIDs []string
	Style              string
	Lyrics             string
	LyricsMode         string
	Title              string
	Model              string
	Instrumental       bool
	Duration           *int32
	StyleInfluence     *int32
	AudioInfluence     *int32
}

// AceScoreResult is returned by GET /ace/v0/audio/{id}/score.
type AceScoreResult struct {
	AudioID   string
	Status    string // "processing", "complete", "failed"
	ABC       string
	BPM       *float64
	Seconds   *float64
	Offset    *float64
	ScoreJSON string
	Error     string
}

// AceGenerateLyricsInput holds caller inputs for POST /ace/v0/lyrics.
type AceGenerateLyricsInput struct {
	Request   string
	Style     string
	Lyrics    string
	Title     string
	Model     string
	Reference *AceReferenceInput
	History   []string
}

// AceGatewayUsecase orchestrates the /ace/v0/ data plane and admin test generation.
type AceGatewayUsecase struct {
	apiKeys        *SunoAPIKeyUsecase
	apiKeyRepo     SunoAPIKeyRepo
	accountRepo    AceAccountRepo
	accounts       *AceAccountUsecase
	proxies        *SunoProxyUsecase
	tasks          AceTaskRepo
	clips          AceClipRepo
	uploads        AceUploadRepo
	queue          AceClipQueue
	pipeline       *AceClipPipelineUsecase
	client         AceUpstreamClient
	store          ObjectStore
	audioConverter AudioConverter
	remoteFetcher  SunoRemoteFetcher
}

func NewAceGatewayUsecase(
	apiKeys *SunoAPIKeyUsecase,
	apiKeyRepo SunoAPIKeyRepo,
	accountRepo AceAccountRepo,
	accounts *AceAccountUsecase,
	proxies *SunoProxyUsecase,
	tasks AceTaskRepo,
	clips AceClipRepo,
	queue AceClipQueue,
	pipeline *AceClipPipelineUsecase,
	client AceUpstreamClient,
	store ObjectStore,
) *AceGatewayUsecase {
	return &AceGatewayUsecase{
		apiKeys:     apiKeys,
		apiKeyRepo:  apiKeyRepo,
		accountRepo: accountRepo,
		accounts:    accounts,
		proxies:     proxies,
		tasks:       tasks,
		clips:       clips,
		queue:       queue,
		pipeline:    pipeline,
		client:      client,
		store:       store,
	}
}

func (uc *AceGatewayUsecase) UseAudioConverter(c AudioConverter) {
	uc.audioConverter = c
}

func (uc *AceGatewayUsecase) UseUploads(u AceUploadRepo) {
	uc.uploads = u
}

func (uc *AceGatewayUsecase) UseRemoteFetcher(f SunoRemoteFetcher) {
	uc.remoteFetcher = f
}

func (uc *AceGatewayUsecase) authenticateBearer(ctx context.Context, rawToken string) (*SunoAPIKey, error) {
	key, err := uc.apiKeys.AuthenticateKey(ctx, rawToken)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to authenticate api key")
	}
	if key == nil {
		return nil, kerrors.Unauthorized("UNAUTHORIZED", "Missing or invalid API key")
	}
	return key, nil
}

// CreateUpload ingests an audio file, sheet music (MIDI/MusicXML), visual media
// (image/video), or ACE-Step reference audio into ObjectStore and uploads it to
// an eligible ACE Music account via two-stage R2 direct upload, persisting its
// owning account for strict Owner Account Affinity.
func (uc *AceGatewayUsecase) CreateUpload(ctx context.Context, bearerToken string, in AceCreateUploadInput) (*AceUpload, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	if uc.uploads == nil {
		return nil, kerrors.ServiceUnavailable("STORAGE_UNAVAILABLE", "ACE upload repository is not configured")
	}

	data := in.Data
	filename := strings.TrimSpace(in.Filename)
	uploadID := uuid.New()
	objectKey := ""

	if len(data) == 0 && strings.TrimSpace(in.FileURL) != "" {
		if msg := ValidateSunoFileURL(in.FileURL); msg != "" {
			return nil, kerrors.BadRequest("INVALID_REQUEST", msg)
		}
		if uc.remoteFetcher == nil || uc.store == nil {
			return nil, kerrors.ServiceUnavailable("STORAGE_UNAVAILABLE", "Remote URL upload requires object storage")
		}
		objectKey = path.Join("ace/uploads", uploadID.String())
		rf, ferr := uc.remoteFetcher.FetchToStore(ctx, strings.TrimSpace(in.FileURL), aceMaxAudioUploadBytes, uc.store, objectKey)
		if ferr != nil {
			return nil, kerrors.BadRequest("INVALID_REQUEST", "failed to fetch file_url: "+ferr.Error())
		}
		if filename == "" {
			filename = strings.TrimSpace(rf.Filename)
		}
		if filename == "" {
			if parsed, perr := url.Parse(strings.TrimSpace(in.FileURL)); perr == nil {
				filename = path.Base(parsed.Path)
			}
		}
		rc, oerr := uc.store.Open(ctx, objectKey)
		if oerr != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to read downloaded upload")
		}
		var buf bytes.Buffer
		_, rerr := io.Copy(&buf, io.LimitReader(rc, aceMaxAudioUploadBytes+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to buffer downloaded upload")
		}
		data = buf.Bytes()
	}

	if len(data) == 0 {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "upload file or file_url is required")
	}

	kind, err := resolveAceUploadKind(in.Kind, filename, in.ContentType)
	if err != nil {
		return nil, err
	}
	if filename == "" {
		filename = defaultAceUploadFilename(kind)
	}
	if err := validateAceUploadPayload(kind, filename, int64(len(data))); err != nil {
		return nil, err
	}
	ct := strings.TrimSpace(in.ContentType)
	if ct == "" {
		ct = mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	}
	if ct == "" {
		ct = "application/octet-stream"
	}

	// Store raw upload in ObjectStore under a server-generated ID key (never client filename).
	if objectKey == "" && uc.store != nil {
		objectKey = path.Join("ace/uploads", uploadID.String())
		if _, perr := uc.store.Put(ctx, objectKey, bytes.NewReader(data), int64(len(data)), ct); perr != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to persist upload")
		}
	}

	// Prefer accounts supporting acemusic-v1.1 (reads: true) for audio/sheet uploads,
	// falling back to any active account in the API key's group.
	targetModel := AceReadsModel
	if kind == AceUploadKindStepRef {
		targetModel = "ace-step-1.5-xl"
	}
	candidates, err := uc.eligibleAccounts(ctx, key.GroupID, targetModel, kind == AceUploadKindAudio || kind == AceUploadKindSheet)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to schedule account")
	}
	if len(candidates) == 0 {
		candidates, err = uc.eligibleAccounts(ctx, key.GroupID, AceDefaultModel, false)
		if err != nil || len(candidates) == 0 {
			return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available for upload")
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		base := filepath.Base(filename)
		title = strings.TrimSuffix(base, filepath.Ext(base))
		if title == "" {
			title = "Upload"
		}
	}

	var lastErr error
	for i, cand := range candidates {
		if i >= aceMaxFailoverTries {
			break
		}
		tok, acc, terr := uc.accounts.AccessToken(ctx, cand.account.ID)
		if terr != nil {
			lastErr = terr
			continue
		}
		proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			lastErr = perr
			continue
		}

		doUpload := func(token string) (*AceUploadResult, error) {
			switch kind {
			case AceUploadKindAudio:
				return uc.client.UploadAudio(ctx, proxyURL, token, filename, ct, title, data)
			case AceUploadKindSheet:
				return uc.client.UploadSheet(ctx, proxyURL, token, filename, data)
			case AceUploadKindMedia:
				return uc.client.UploadMedia(ctx, proxyURL, token, filename, ct, data)
			case AceUploadKindStepRef:
				return uc.client.UploadStepRefAudio(ctx, proxyURL, token, filename, ct, data)
			default:
				return nil, kerrors.BadRequest("INVALID_REQUEST", "unsupported upload kind")
			}
		}

		res, uerr := doUpload(tok)
		if uerr != nil {
			var aceErr *AceUpstreamError
			if errors.As(uerr, &aceErr) && aceErr.StatusCode == 401 {
				if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil {
					res, uerr = doUpload(tok2)
				}
			}
		}
		if uerr != nil {
			lastErr = uerr
			if isAcePlanRequired(uerr) {
				// Never degrade account health on plan_required; try another account if available.
				continue
			}
			if shouldAceFailover(uerr) {
				uc.cooldownForError(ctx, acc.ID, uerr)
				continue
			}
			return nil, mapAceUpstreamToClientError(uerr)
		}

		up := &AceUpload{
			ID:          uploadID,
			APIKeyID:    key.ID,
			AccountID:   acc.ID,
			Kind:        kind,
			Filename:    filename,
			Title:       title,
			ContentType: ct,
			Size:        int64(len(data)),
			ObjectKey:   objectKey,
			Duration:    res.Seconds,
		}
		switch kind {
		case AceUploadKindAudio:
			up.UpstreamID = res.TaskID
			up.UpstreamURL = res.LocalAudio
			up.Status = AceUploadStatusProcessing
		case AceUploadKindSheet:
			up.UpstreamID = res.ID
			up.Status = AceUploadStatusProcessing
		case AceUploadKindMedia:
			up.UpstreamID = res.ID
			up.UpstreamURL = res.URL
			up.Status = AceUploadStatusReady
		case AceUploadKindStepRef:
			up.UpstreamID = uploadID.String()
			up.UpstreamURL = res.URL
			up.Status = AceUploadStatusReady
		}

		if err := uc.uploads.Create(ctx, up); err != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to save upload record")
		}
		if up.Status == AceUploadStatusProcessing && uc.queue != nil {
			_ = uc.queue.EnqueuePollUpload(ctx, AcePollUploadPayload{UploadID: up.ID, Attempt: 1}, 2*time.Second)
		}
		return up, nil
	}

	if lastErr != nil {
		if isAcePlanRequired(lastErr) {
			return nil, kerrors.New(http.StatusPaymentRequired, "PLAN_REQUIRED", lastErr.Error())
		}
		return nil, kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", lastErr.Error())
	}
	return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available")
}

// GetUpload retrieves an upload record owned by the caller's API key.
func (uc *AceGatewayUsecase) GetUpload(ctx context.Context, bearerToken string, uploadID uuid.UUID) (*AceUpload, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	if uc.uploads == nil {
		return nil, kerrors.NotFound("NOT_FOUND", "upload not found")
	}
	up, err := uc.uploads.Get(ctx, uploadID)
	if err != nil {
		if errors.Is(err, ErrAceUploadNotFound) {
			return nil, kerrors.NotFound("NOT_FOUND", "upload not found")
		}
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load upload")
	}
	if up.APIKeyID != key.ID {
		return nil, kerrors.NotFound("NOT_FOUND", "upload not found")
	}
	return up, nil
}

// CreateAudio validates a /ace/v0/audio submission (including optional
// references and media with strict Owner Account Affinity), creates an async
// AceTask, and enqueues it onto asynq.
func (uc *AceGatewayUsecase) CreateAudio(ctx context.Context, bearerToken string, in AceCreateAudioInput) (*AceTask, error) {
	return uc.CreateAudioWithRefs(ctx, bearerToken, AceCreateAudioRequestInput{
		Description:    in.Description,
		Style:          in.Style,
		Lyrics:         in.Lyrics,
		Title:          in.Title,
		Model:          in.Model,
		Instrumental:   in.Instrumental,
		Duration:       in.Duration,
		StyleInfluence: in.StyleInfluence,
		AudioInfluence: in.AudioInfluence,
		BPM:            in.BPM,
		Key:            in.Key,
		TimeSignature:  in.TimeSignature,
		NegativeStyle:  in.NegativeStyle,
		Think:          in.Think,
		Mode:           in.Mode,
		LyricsMode:     in.LyricsMode,
	})
}

// CreateAudioWithRefs handles POST /ace/v0/audio with references, media, and
// ACE-Step reference audio support.
func (uc *AceGatewayUsecase) CreateAudioWithRefs(ctx context.Context, bearerToken string, req AceCreateAudioRequestInput) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}

	resolvedRefs, resolvedMedia, stepRefURL, ownerAccountID, readsRequired, err := uc.resolveAffinityInputs(ctx, key.ID, req.References, req.Media, req.StepRefUploadID)
	if err != nil {
		return nil, err
	}

	in := AceCreateAudioInput{
		Description:    req.Description,
		Style:          req.Style,
		Lyrics:         req.Lyrics,
		Title:          req.Title,
		Model:          req.Model,
		Instrumental:   req.Instrumental,
		Duration:       req.Duration,
		StyleInfluence: req.StyleInfluence,
		AudioInfluence: req.AudioInfluence,
		BPM:            req.BPM,
		Key:            req.Key,
		TimeSignature:  req.TimeSignature,
		NegativeStyle:  req.NegativeStyle,
		Think:          req.Think,
		Mode:           strings.TrimSpace(req.Mode),
		LyricsMode:     strings.TrimSpace(req.LyricsMode),
		References:     resolvedRefs,
		Media:          resolvedMedia,
		StepRefURL:     stepRefURL,
	}
	if err := validateAceCreateAudioInput(in); err != nil {
		return nil, err
	}

	op := "generate"
	if strings.EqualFold(in.Mode, "cover") {
		op = "cover"
	} else if strings.EqualFold(in.Mode, "mashup") {
		op = "mashup"
	}
	return uc.submitAsyncGeneration(ctx, key, op, in, ownerAccountID, readsRequired)
}

// CreateCover handles POST /ace/v0/audio/{id}/covers with strict Owner Account Affinity.
func (uc *AceGatewayUsecase) CreateCover(ctx context.Context, bearerToken string, req AceCreateCoverInput) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	srcID := strings.TrimSpace(req.SourceID)
	if srcID == "" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "source audio id is required")
	}

	refIn := AceReferenceInput{
		AudioID: srcID,
		StemID:  strings.TrimSpace(req.StemID),
	}
	if refIn.StemID != "" {
		refIn.StemOf = srcID
	}
	resolvedRefs, _, _, ownerAccountID, _, err := uc.resolveAffinityInputs(ctx, key.ID, []AceReferenceInput{refIn}, nil, "")
	if err != nil {
		return nil, err
	}

	in := AceCreateAudioInput{
		Style:          req.Style,
		Lyrics:         req.Lyrics,
		Title:          req.Title,
		Model:          req.Model,
		Instrumental:   req.Instrumental,
		Duration:       req.Duration,
		StyleInfluence: req.StyleInfluence,
		AudioInfluence: req.AudioInfluence,
		Mode:           "cover",
		LyricsMode:     aceFirstNonEmpty(req.LyricsMode, "own"),
		References:     resolvedRefs,
	}
	// If user explicitly asked for ace-step cover, wire step ref_song as well.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Model)), "ace-step") && len(resolvedRefs) == 1 {
		if resolvedRefs[0].StemID != "" {
			in.StepRefSong = resolvedRefs[0].StemID
			in.StepRefSongOf = resolvedRefs[0].StemOf
		} else if resolvedRefs[0].LibID != "" {
			in.StepRefSong = resolvedRefs[0].LibID
		}
	}
	return uc.submitAsyncGeneration(ctx, key, "cover", in, ownerAccountID, true)
}

// CreateMashup handles POST /ace/v0/audio/{id}/mashups with strict single-account
// Owner Account Affinity across all referenced sources.
func (uc *AceGatewayUsecase) CreateMashup(ctx context.Context, bearerToken string, req AceCreateMashupInput) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	srcID := strings.TrimSpace(req.SourceID)
	if srcID == "" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "source audio id is required")
	}
	var refsIn []AceReferenceInput
	refsIn = append(refsIn, AceReferenceInput{AudioID: srcID})
	for _, addID := range req.AdditionalAudioIDs {
		if s := strings.TrimSpace(addID); s != "" {
			refsIn = append(refsIn, AceReferenceInput{AudioID: s})
		}
	}
	if len(refsIn) < 2 {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "mashup requires at least one additional_audio_ids entry")
	}
	if len(refsIn) > 3 {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "mashup supports at most 3 total audio sources")
	}

	resolvedRefs, _, _, ownerAccountID, _, err := uc.resolveAffinityInputs(ctx, key.ID, refsIn, nil, "")
	if err != nil {
		return nil, err
	}

	lyricsMode := strings.TrimSpace(req.LyricsMode)
	if lyricsMode == "" {
		if strings.TrimSpace(req.Lyrics) == "" && !req.Instrumental {
			lyricsMode = "mashup"
		} else {
			lyricsMode = "own"
		}
	}
	in := AceCreateAudioInput{
		Style:          req.Style,
		Lyrics:         req.Lyrics,
		Title:          req.Title,
		Model:          req.Model,
		Instrumental:   req.Instrumental,
		Duration:       req.Duration,
		StyleInfluence: req.StyleInfluence,
		AudioInfluence: req.AudioInfluence,
		Mode:           "mashup",
		LyricsMode:     lyricsMode,
		References:     resolvedRefs,
	}
	return uc.submitAsyncGeneration(ctx, key, "mashup", in, ownerAccountID, true)
}

func (uc *AceGatewayUsecase) submitAsyncGeneration(
	ctx context.Context,
	key *SunoAPIKey,
	operation string,
	in AceCreateAudioInput,
	ownerAccountID *uuid.UUID,
	readsRequired bool,
) (*AceTask, error) {
	model := strings.TrimSpace(in.Model)
	if model == "" || strings.EqualFold(model, "auto") {
		if readsRequired {
			model = AceReadsModel
		} else {
			model = AceDefaultModel
		}
	} else if readsRequired && strings.EqualFold(model, AceDefaultModel) {
		model = AceReadsModel
	}
	in.Model = model

	if ownerAccountID != nil {
		cand, err := uc.eligibleOwnedAccount(ctx, *ownerAccountID, key.GroupID, model, readsRequired)
		if err != nil {
			return nil, err
		}
		in.Model = cand.resolvedModel
		model = cand.resolvedModel
	} else {
		candidates, err := uc.eligibleAccounts(ctx, key.GroupID, model, readsRequired)
		if err != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to schedule account")
		}
		if len(candidates) == 0 {
			return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available for this request")
		}
	}

	deadline := time.Now().UTC().Add(aceSubmitTimeout)
	task := &AceTask{
		ID:               uuid.New(),
		RequestID:        uuid.NewString(),
		APIKeyID:         key.ID,
		Operation:        operation,
		Model:            model,
		Status:           ClipUpstreamSubmitted,
		SubmitDeadlineAt: &deadline,
	}
	if err := uc.tasks.Create(ctx, task); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to create task")
	}

	payload := AceSubmitClipPayload{
		TaskID:    task.ID,
		RequestID: task.RequestID,
		APIKeyID:  key.ID,
		GroupID:   key.GroupID,
		AccountID: ownerAccountID,
		Operation: operation,
		Input:     in,
	}
	if uc.queue != nil {
		if err := uc.queue.EnqueueSubmit(ctx, payload); err != nil {
			stage := ClipErrStageSubmitUnknown
			msg := "failed to enqueue submission"
			_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
				Status:       ClipUpstreamError,
				ErrorStage:   &stage,
				ErrorMessage: &msg,
			})
			return nil, kerrors.ServiceUnavailable("QUEUE_UNAVAILABLE", "failed to enqueue generation task")
		}
	} else {
		if err := uc.SubmitClip(ctx, payload); err != nil {
			return nil, err
		}
	}
	return task, nil
}

// SubmitClip runs in the asynq worker: picks an eligible ACE account (strictly
// honoring Owner Account Affinity when AccountID is set, otherwise failing over
// on upstream errors), submits /api/idea or /api/custom, records resulting
// AceClip rows, and enqueues TaskAcePollClip.
func (uc *AceGatewayUsecase) SubmitClip(ctx context.Context, p AceSubmitClipPayload) error {
	task, err := uc.tasks.Get(ctx, p.TaskID)
	if err != nil {
		if errors.Is(err, ErrAceTaskNotFound) {
			return nil
		}
		return err
	}
	if task.Status != ClipUpstreamSubmitted {
		return nil
	}

	readsRequired := len(p.Input.References) > 0 && !strings.HasPrefix(strings.ToLower(p.Input.Model), "ace-step")
	var candidates []aceAccountCandidate
	if p.AccountID != nil && *p.AccountID != uuid.Nil {
		cand, cerr := uc.eligibleOwnedAccount(ctx, *p.AccountID, p.GroupID, p.Input.Model, readsRequired)
		if cerr != nil {
			stage := ClipErrStageUpstream
			msg := cerr.Error()
			_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
				Status:       ClipUpstreamError,
				ErrorStage:   &stage,
				ErrorMessage: &msg,
			})
			return nil
		}
		candidates = []aceAccountCandidate{cand}
	} else {
		candidates, err = uc.eligibleAccounts(ctx, p.GroupID, p.Input.Model, readsRequired)
		if err != nil {
			return err
		}
	}
	if len(candidates) == 0 {
		stage := ClipErrStageUpstream
		msg := "no eligible ACE Music account available"
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}

	operation := aceFirstNonEmpty(p.Operation, task.Operation, "generate")
	tried := 0
	var lastErr error
	for _, cand := range candidates {
		if tried >= aceMaxFailoverTries {
			break
		}
		tried++

		tok, acc, terr := uc.accounts.AccessToken(ctx, cand.account.ID)
		if terr != nil {
			lastErr = terr
			continue
		}
		proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			lastErr = perr
			continue
		}

		// When covering/mashing generated Library clips with acemusic-v1.1,
		// ensure the source clip has been transcribed if upstream needs its score.
		if readsRequired && len(p.Input.References) > 0 {
			uc.ensureReferenceScoresReady(ctx, proxyURL, tok, p.Input.References)
		}

		reqInput := p.Input
		reqInput.Model = cand.resolvedModel
		songs, serr := uc.client.CreateAudio(ctx, proxyURL, tok, reqInput)
		if serr != nil {
			var uerr *AceUpstreamError
			if errors.As(serr, &uerr) && uerr.StatusCode == 401 {
				tok, acc, terr = uc.accounts.ForceRefreshAccessToken(ctx, acc.ID)
				if terr == nil {
					songs, serr = uc.client.CreateAudio(ctx, proxyURL, tok, reqInput)
				}
			}
		}
		if serr != nil {
			lastErr = serr
			if isAcePlanRequired(serr) {
				// Never degrade account health or set cooldown on plan_required.
				if p.AccountID != nil {
					stage := ClipErrStageUpstream
					msg := "This operation requires a paid ACE Music plan (plan_required)"
					_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
						Status:       ClipUpstreamError,
						ErrorStage:   &stage,
						ErrorMessage: &msg,
					})
					return nil
				}
				continue
			}
			_ = uc.accountRepo.RecordUsage(ctx, acc.ID, false, time.Now().UTC())
			if p.AccountID == nil && shouldAceFailover(serr) {
				uc.cooldownForError(ctx, acc.ID, serr)
				continue
			}
			if shouldAceFailover(serr) {
				uc.cooldownForError(ctx, acc.ID, serr)
			}
			// Client error (4xx validation) or owner-affinity failure: never move to another account.
			stage := ClipErrStageUpstream
			msg := serr.Error()
			_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
				Status:       ClipUpstreamError,
				ErrorStage:   &stage,
				ErrorMessage: &msg,
			})
			return nil
		}

		_ = uc.accountRepo.RecordUsage(ctx, acc.ID, true, time.Now().UTC())
		if uc.apiKeyRepo != nil && p.APIKeyID != uuid.Nil {
			_ = uc.apiKeyRepo.RecordUsage(ctx, p.APIKeyID, true, int64(len(songs)), time.Now().UTC())
		}

		credits := 4
		if strings.HasPrefix(strings.ToLower(cand.resolvedModel), "ace-step") {
			credits = 0
		}
		_, _, err = uc.tasks.MarkSubmitted(ctx, task.ID, acc.ID, credits)
		if err != nil {
			return err
		}

		for _, s := range songs {
			clip := &AceClip{
				ClipID:            s.TaskID,
				TaskID:            &task.ID,
				AccountID:         acc.ID,
				APIKeyID:          p.APIKeyID,
				RequestID:         p.RequestID,
				Operation:         operation,
				UpstreamStatus:    mapAceUpstreamStatus(s.Status),
				MediaStatus:       ClipMediaPending,
				Title:             s.Title,
				Model:             aceFirstNonEmpty(s.Model, cand.resolvedModel),
				Style:             aceFirstNonEmpty(s.Style, p.Input.Style),
				Lyrics:            aceFirstNonEmpty(s.Lyrics, p.Input.Lyrics),
				Description:       aceFirstNonEmpty(s.Description, p.Input.Description),
				Duration:          s.Duration,
				UpstreamAudioURL:  s.LocalAudio,
				UpstreamCoverURL:  s.LocalCover,
				UpstreamCreatedAt: formatMillisISO(s.CreatedAt),
				CreditsUsed:       credits,
			}
			if s.Slug != "" {
				clip.SongURL = "https://acemusic.ai/song/" + s.Slug
			}
			if err := uc.clips.UpsertSubmitted(ctx, clip); err != nil {
				return err
			}
			if uc.queue != nil {
				_ = uc.queue.EnqueuePoll(ctx, AcePollClipPayload{ClipID: s.TaskID, Attempt: 1}, acePollInitialDelay)
			}
		}
		return nil
	}

	stage := ClipErrStageUpstream
	msg := "all candidate ACE Music accounts failed"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &msg,
	})
	return nil
}

// ensureReferenceScoresReady triggers transcription on Library clips that have
// not been scored yet when submitting a Cover/Mashup on a reads:true model.
func (uc *AceGatewayUsecase) ensureReferenceScoresReady(ctx context.Context, proxyChain ProxyChain, tok string, refs []AceReferencePayload) {
	for _, r := range refs {
		if r.LibID == "" {
			continue
		}
		song, err := uc.client.GetSong(ctx, proxyChain, tok, r.LibID)
		if err != nil || song == nil || song.HasScore {
			continue
		}
		if !strings.EqualFold(song.ScoreStatus, "pending") {
			_, _ = uc.client.StartTranscribe(ctx, proxyChain, tok, r.LibID)
		}
		// Wait briefly (up to 15s) for fast transcriptions; /api/custom also handles pending scores.
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			cur, gerr := uc.client.GetSong(ctx, proxyChain, tok, r.LibID)
			if gerr != nil || cur == nil || cur.HasScore || strings.EqualFold(cur.ScoreStatus, "failed") {
				break
			}
		}
	}
}

func (uc *AceGatewayUsecase) GetTask(ctx context.Context, bearerToken string, taskID uuid.UUID) (*AceTask, []*AceClip, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, nil, err
	}
	task, clips, err := uc.pipeline.GetTaskWithClips(ctx, taskID)
	if err != nil {
		if errors.Is(err, ErrAceTaskNotFound) {
			return nil, nil, kerrors.NotFound("NOT_FOUND", "task not found")
		}
		return nil, nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load task")
	}
	if task.APIKeyID != key.ID {
		return nil, nil, kerrors.NotFound("NOT_FOUND", "task not found")
	}
	return task, clips, nil
}

func (uc *AceGatewayUsecase) GetAudio(ctx context.Context, bearerToken, clipID string) (*AceClip, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	clip, err := uc.clips.GetByClipID(ctx, strings.TrimSpace(clipID))
	if err != nil {
		if errors.Is(err, ErrAceClipNotFound) {
			return nil, kerrors.NotFound("NOT_FOUND", "clip not found")
		}
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load clip")
	}
	if clip.APIKeyID != key.ID {
		return nil, kerrors.NotFound("NOT_FOUND", "clip not found")
	}
	return clip, nil
}

func (uc *AceGatewayUsecase) DownloadAudio(ctx context.Context, bearerToken, clipID, format string) (*AceDownloadResult, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	clip, err := uc.clips.GetByClipID(ctx, strings.TrimSpace(clipID))
	if err != nil {
		if errors.Is(err, ErrAceClipNotFound) {
			return nil, kerrors.NotFound("NOT_FOUND", "clip not found")
		}
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load clip")
	}
	if clip.APIKeyID != key.ID {
		return nil, kerrors.NotFound("NOT_FOUND", "clip not found")
	}

	reqFmt := strings.ToLower(strings.TrimSpace(format))
	if reqFmt == "" {
		reqFmt = "mp3"
	}
	if reqFmt != "mp3" && reqFmt != "wav" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", `format must be "mp3" or "wav"`)
	}
	if clip.ClientVisibleStatus() != ClipUpstreamComplete {
		return &AceDownloadResult{
			Status:  "processing",
			Format:  reqFmt,
			Message: "Audio is still processing; retry shortly.",
		}, nil
	}
	if uc.store == nil {
		return nil, kerrors.ServiceUnavailable("STORAGE_UNAVAILABLE", "object storage is not configured")
	}

	if reqFmt == "mp3" {
		if clip.AudioObjectKey == "" {
			return &AceDownloadResult{Status: "processing", Format: "mp3", Message: "Audio is being ingested."}, nil
		}
		filename := aceDownloadFilename(clip.Title, clip.ClipID, ".mp3")
		u, err := uc.store.PresignGet(ctx, clip.AudioObjectKey, acePresignTTL, filename)
		if err != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to sign download URL")
		}
		return &AceDownloadResult{
			Status:    "ok",
			Format:    "mp3",
			URL:       u,
			ExpiresAt: time.Now().UTC().Add(acePresignTTL).Format(time.RFC3339),
		}, nil
	}

	// WAV: serve cached WAV from object storage if already built.
	if clip.WAVObjectKey != "" {
		filename := aceDownloadFilename(clip.Title, clip.ClipID, ".wav")
		u, err := uc.store.PresignGet(ctx, clip.WAVObjectKey, acePresignTTL, filename)
		if err == nil {
			return &AceDownloadResult{
				Status:    "ok",
				Format:    "wav",
				URL:       u,
				ExpiresAt: time.Now().UTC().Add(acePresignTTL).Format(time.RFC3339),
			}, nil
		}
	}

	if uc.audioConverter == nil {
		return nil, kerrors.ServiceUnavailable("WAV_UNAVAILABLE", "WAV conversion is not available")
	}

	var wavBytes []byte
	// Prefer lossless upstream FLAC via /api/songs/{id}/file?kind=wav&as=parts on paid accounts.
	if tok, acc, terr := uc.accounts.AccessToken(ctx, clip.AccountID); terr == nil {
		if proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID); perr == nil {
			if parts, ferr := uc.client.GetFileParts(ctx, proxyURL, tok, clip.ClipID, "wav"); ferr == nil && parts != nil && parts.AudioURL != "" {
				if raw, _, derr := uc.client.FetchMedia(ctx, proxyURL, tok, parts.AudioURL); derr == nil && len(raw) > 0 {
					ext := ".wav"
					if strings.EqualFold(parts.From, "flac") {
						ext = ".flac"
					} else if strings.EqualFold(parts.From, "mp3") {
						ext = ".mp3"
					}
					if ext == ".wav" {
						wavBytes = raw
					} else if converted, cerr := uc.audioConverter.ToStereoWAV(ctx, raw, ext); cerr == nil && len(converted) > 0 {
						wavBytes = converted
					}
				}
			}
		}
	}

	// Fallback: transcode locally stored MP3 to full-length stereo PCM WAV.
	if len(wavBytes) == 0 && clip.AudioObjectKey != "" {
		rc, err := uc.store.Open(ctx, clip.AudioObjectKey)
		if err == nil {
			defer func() { _ = rc.Close() }()
			var buf bytes.Buffer
			if _, cerr := buf.ReadFrom(rc); cerr == nil && buf.Len() > 0 {
				if converted, werr := uc.audioConverter.ToStereoWAV(ctx, buf.Bytes(), ".mp3"); werr == nil && len(converted) > 0 {
					wavBytes = converted
				}
			}
		}
	}
	if len(wavBytes) == 0 {
		return nil, kerrors.ServiceUnavailable("WAV_UNAVAILABLE", "Could not prepare WAV audio for this clip")
	}

	wavKey := path.Join("ace/clips", clip.ClipID+".wav")
	if _, err := uc.store.Put(ctx, wavKey, bytes.NewReader(wavBytes), int64(len(wavBytes)), "audio/wav"); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to store WAV audio")
	}
	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, AceClipMediaUpdate{
		MediaStatus:  ClipMediaReady,
		WAVObjectKey: &wavKey,
	})
	filename := aceDownloadFilename(clip.Title, clip.ClipID, ".wav")
	u, err := uc.store.PresignGet(ctx, wavKey, acePresignTTL, filename)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to sign WAV URL")
	}
	return &AceDownloadResult{
		Status:    "ok",
		Format:    "wav",
		URL:       u,
		ExpiresAt: time.Now().UTC().Add(acePresignTTL).Format(time.RFC3339),
	}, nil
}

func (uc *AceGatewayUsecase) UpsampleStyle(ctx context.Context, bearerToken, style, model, lyrics string) (string, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(style) == "" {
		return "", kerrors.BadRequest("INVALID_REQUEST", "style is required")
	}
	candidates, err := uc.eligibleAccounts(ctx, key.GroupID, aceFirstNonEmpty(model, AceDefaultModel), false)
	if err != nil || len(candidates) == 0 {
		return "", kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available")
	}
	for i, cand := range candidates {
		if i >= aceMaxFailoverTries {
			break
		}
		tok, acc, terr := uc.accounts.AccessToken(ctx, cand.account.ID)
		if terr != nil {
			continue
		}
		proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			continue
		}
		out, err := uc.client.UpsampleStyle(ctx, proxyURL, tok, style, cand.resolvedModel, lyrics)
		if err != nil {
			if isAcePlanRequired(err) {
				continue
			}
			if shouldAceFailover(err) {
				continue
			}
			return "", kerrors.BadRequest("INVALID_REQUEST", err.Error())
		}
		return out, nil
	}
	return "", kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", "Failed to upsample style")
}

// CreateStems triggers async stem separation on the clip's owning ACE account.
// Mode "0" = Vocal + Instrumental (5 credits), "2" = All Detected Stems (60 credits).
// On Free accounts (402 plan_required), returns HTTP 402 `plan_required` without
// marking the account in error or applying a cooldown.
func (uc *AceGatewayUsecase) CreateStems(ctx context.Context, bearerToken, clipID, rawMode string) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	mode, credits, err := normalizeAceStemsMode(rawMode)
	if err != nil {
		return nil, err
	}
	upstreamID, ownerAccountID, err := uc.resolveOwnedAudioID(ctx, key.ID, clipID)
	if err != nil {
		return nil, err
	}
	if _, err := uc.eligibleOwnedAccount(ctx, ownerAccountID, key.GroupID, AceDefaultModel, false); err != nil {
		return nil, err
	}
	tok, acc, err := uc.accounts.AccessToken(ctx, ownerAccountID)
	if err != nil {
		return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account authentication failed")
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to resolve proxy")
	}

	_, serr := uc.client.StartStems(ctx, proxyURL, tok, upstreamID, mode)
	if serr != nil {
		var uerr *AceUpstreamError
		if errors.As(serr, &uerr) && uerr.StatusCode == 401 {
			if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, ownerAccountID); rerr == nil {
				_, serr = uc.client.StartStems(ctx, proxyURL, tok2, upstreamID, mode)
			}
		}
	}
	if serr != nil {
		if isAcePlanRequired(serr) {
			return nil, kerrors.New(http.StatusPaymentRequired, "PLAN_REQUIRED", "Stems separation requires a paid ACE Music plan on the owning account")
		}
		if shouldAceFailover(serr) {
			uc.cooldownForError(ctx, ownerAccountID, serr)
		}
		return nil, mapAceUpstreamToClientError(serr)
	}

	task := &AceTask{
		ID:          uuid.New(),
		RequestID:   uuid.NewString(),
		APIKeyID:    key.ID,
		AccountID:   &ownerAccountID,
		Operation:   "stems",
		Model:       "stems-" + mode,
		Status:      ClipUpstreamQueued,
		CreditsUsed: credits,
	}
	if err := uc.tasks.Create(ctx, task); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to create stems task")
	}
	payload := AcePollStemsPayload{
		TaskID:    task.ID,
		ClipID:    upstreamID,
		AccountID: ownerAccountID,
		Mode:      mode,
		Attempt:   1,
	}
	if uc.queue != nil {
		if err := uc.queue.EnqueuePollStems(ctx, payload, acePollInitialDelay); err != nil {
			return nil, kerrors.ServiceUnavailable("QUEUE_UNAVAILABLE", "failed to enqueue stems polling task")
		}
	} else if uc.pipeline != nil {
		_ = uc.pipeline.PollStems(ctx, payload)
	}
	return task, nil
}

// TranscribeAudio starts asynchronous score transcription on the clip's owning account.
func (uc *AceGatewayUsecase) TranscribeAudio(ctx context.Context, bearerToken, clipID string) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	upstreamID, ownerAccountID, err := uc.resolveOwnedAudioID(ctx, key.ID, clipID)
	if err != nil {
		return nil, err
	}
	if _, err := uc.eligibleOwnedAccount(ctx, ownerAccountID, key.GroupID, AceDefaultModel, false); err != nil {
		return nil, err
	}
	tok, acc, err := uc.accounts.AccessToken(ctx, ownerAccountID)
	if err != nil {
		return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account authentication failed")
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to resolve proxy")
	}

	_, terr := uc.client.StartTranscribe(ctx, proxyURL, tok, upstreamID)
	if terr != nil {
		var uerr *AceUpstreamError
		if errors.As(terr, &uerr) && uerr.StatusCode == 401 {
			if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, ownerAccountID); rerr == nil {
				_, terr = uc.client.StartTranscribe(ctx, proxyURL, tok2, upstreamID)
			}
		}
	}
	if terr != nil {
		if isAcePlanRequired(terr) {
			return nil, kerrors.New(http.StatusPaymentRequired, "PLAN_REQUIRED", "Score transcription requires a paid ACE Music plan on the owning account")
		}
		if shouldAceFailover(terr) {
			uc.cooldownForError(ctx, ownerAccountID, terr)
		}
		return nil, mapAceUpstreamToClientError(terr)
	}

	task := &AceTask{
		ID:        uuid.New(),
		RequestID: uuid.NewString(),
		APIKeyID:  key.ID,
		AccountID: &ownerAccountID,
		Operation: "transcribe",
		Status:    ClipUpstreamQueued,
	}
	if err := uc.tasks.Create(ctx, task); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to create transcribe task")
	}
	payload := AcePollTranscribePayload{
		TaskID:    task.ID,
		ClipID:    upstreamID,
		AccountID: ownerAccountID,
		Attempt:   1,
	}
	if uc.queue != nil {
		if err := uc.queue.EnqueuePollTranscribe(ctx, payload, 2*time.Second); err != nil {
			return nil, kerrors.ServiceUnavailable("QUEUE_UNAVAILABLE", "failed to enqueue transcribe polling task")
		}
	} else if uc.pipeline != nil {
		_ = uc.pipeline.PollTranscribe(ctx, payload)
	}
	return task, nil
}

// GetAudioScore fetches the transcribed ABC notation and /api/melody metadata
// from the clip's owning ACE account.
func (uc *AceGatewayUsecase) GetAudioScore(ctx context.Context, bearerToken, clipID string) (*AceScoreResult, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	upstreamID, ownerAccountID, err := uc.resolveOwnedAudioID(ctx, key.ID, clipID)
	if err != nil {
		return nil, err
	}
	tok, acc, err := uc.accounts.AccessToken(ctx, ownerAccountID)
	if err != nil {
		return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account authentication failed")
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to resolve proxy")
	}

	abc, serr := uc.client.GetScore(ctx, proxyURL, tok, upstreamID)
	if serr != nil {
		var uerr *AceUpstreamError
		if errors.As(serr, &uerr) && uerr.StatusCode == 401 {
			if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, ownerAccountID); rerr == nil {
				tok = tok2
				abc, serr = uc.client.GetScore(ctx, proxyURL, tok, upstreamID)
			}
		}
	}
	mel, merr := uc.client.GetMelody(ctx, proxyURL, tok, upstreamID)
	if serr != nil && merr != nil {
		var uerr *AceUpstreamError
		if errors.As(merr, &uerr) && (uerr.Code == "melody_reading" || uerr.StatusCode == 202 || uerr.StatusCode == 404) {
			return &AceScoreResult{
				AudioID: upstreamID,
				Status:  "processing",
			}, nil
		}
		if errors.As(serr, &uerr) && uerr.StatusCode == 404 {
			return &AceScoreResult{
				AudioID: upstreamID,
				Status:  "processing",
			}, nil
		}
		return nil, mapAceUpstreamToClientError(serr)
	}
	if strings.TrimSpace(abc) == "" && (mel == nil || mel.ScoreJSON == "") {
		return &AceScoreResult{
			AudioID: upstreamID,
			Status:  "processing",
		}, nil
	}
	res := &AceScoreResult{
		AudioID: upstreamID,
		Status:  "complete",
		ABC:     abc,
	}
	if mel != nil {
		res.BPM = mel.BPM
		res.Seconds = mel.Seconds
		res.Offset = mel.Offset
		res.ScoreJSON = mel.ScoreJSON
	}
	return res, nil
}

// CreateMIDI starts an async full-arrangement MIDI ("midi") or MusicXML
// ("musicxml") export on the clip's owning ACE account, storing the resulting
// file in ObjectStore.
func (uc *AceGatewayUsecase) CreateMIDI(ctx context.Context, bearerToken, clipID, rawFormat string) (*AceTask, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	format := strings.ToLower(strings.TrimSpace(rawFormat))
	switch format {
	case "", "midi", "full":
		format = "midi"
	case "musicxml", "xml":
		format = "musicxml"
	default:
		return nil, kerrors.BadRequest("INVALID_REQUEST", `format must be "midi" or "musicxml"`)
	}

	upstreamID, ownerAccountID, err := uc.resolveOwnedAudioID(ctx, key.ID, clipID)
	if err != nil {
		return nil, err
	}
	if _, err := uc.eligibleOwnedAccount(ctx, ownerAccountID, key.GroupID, AceDefaultModel, false); err != nil {
		return nil, err
	}

	task := &AceTask{
		ID:        uuid.New(),
		RequestID: uuid.NewString(),
		APIKeyID:  key.ID,
		AccountID: &ownerAccountID,
		Operation: format,
		Status:    ClipUpstreamQueued,
	}
	if err := uc.tasks.Create(ctx, task); err != nil {
		return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to create midi export task")
	}
	payload := AceExportMIDIPayload{
		TaskID:    task.ID,
		ClipID:    upstreamID,
		AccountID: ownerAccountID,
		Format:    format,
		Attempt:   1,
	}
	if uc.queue != nil {
		if err := uc.queue.EnqueueExportMIDI(ctx, payload, 0); err != nil {
			return nil, kerrors.ServiceUnavailable("QUEUE_UNAVAILABLE", "failed to enqueue midi export task")
		}
	} else if uc.pipeline != nil {
		_ = uc.pipeline.ExportMIDI(ctx, payload)
	}
	return task, nil
}

// GenerateLyrics invokes POST /api/lyrics (consuming the NDJSON stream).
// If a reference clip/upload is provided, enforces Owner Account Affinity.
func (uc *AceGatewayUsecase) GenerateLyrics(ctx context.Context, bearerToken string, in AceGenerateLyricsInput) (*AceLyricsResult, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Request) == "" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", "request is required")
	}

	var (
		refPayload     *AceReferencePayload
		ownerAccountID *uuid.UUID
	)
	if in.Reference != nil {
		refs, _, _, ownerID, _, rerr := uc.resolveAffinityInputs(ctx, key.ID, []AceReferenceInput{*in.Reference}, nil, "")
		if rerr != nil {
			return nil, rerr
		}
		if len(refs) > 0 {
			refPayload = &refs[0]
		}
		ownerAccountID = ownerID
	}

	var candidates []aceAccountCandidate
	if ownerAccountID != nil {
		cand, cerr := uc.eligibleOwnedAccount(ctx, *ownerAccountID, key.GroupID, aceFirstNonEmpty(in.Model, AceDefaultModel), false)
		if cerr != nil {
			return nil, cerr
		}
		candidates = []aceAccountCandidate{cand}
	} else {
		cands, cerr := uc.eligibleAccounts(ctx, key.GroupID, aceFirstNonEmpty(in.Model, AceDefaultModel), false)
		if cerr != nil || len(cands) == 0 {
			return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available")
		}
		candidates = cands
	}

	var lastErr error
	for i, cand := range candidates {
		if i >= aceMaxFailoverTries {
			break
		}
		tok, acc, terr := uc.accounts.AccessToken(ctx, cand.account.ID)
		if terr != nil {
			lastErr = terr
			continue
		}
		proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			lastErr = perr
			continue
		}
		req := AceLyricsInput{
			Request:   strings.TrimSpace(in.Request),
			Style:     strings.TrimSpace(in.Style),
			Lyrics:    in.Lyrics,
			Title:     strings.TrimSpace(in.Title),
			Model:     strings.TrimSpace(in.Model),
			Reference: refPayload,
			History:   in.History,
		}
		out, gerr := uc.client.GenerateLyrics(ctx, proxyURL, tok, req)
		if gerr != nil {
			var uerr *AceUpstreamError
			if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
				if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil {
					out, gerr = uc.client.GenerateLyrics(ctx, proxyURL, tok2, req)
				}
			}
		}
		if gerr != nil {
			lastErr = gerr
			if isAcePlanRequired(gerr) {
				if ownerAccountID != nil {
					return nil, kerrors.New(http.StatusPaymentRequired, "PLAN_REQUIRED", gerr.Error())
				}
				continue
			}
			if ownerAccountID == nil && shouldAceFailover(gerr) {
				continue
			}
			return nil, mapAceUpstreamToClientError(gerr)
		}
		return out, nil
	}
	if lastErr != nil {
		return nil, kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", lastErr.Error())
	}
	return nil, kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", "Failed to generate lyrics")
}

// SuggestStyleTags invokes POST /api/style-tags.
func (uc *AceGatewayUsecase) SuggestStyleTags(ctx context.Context, bearerToken, style string, row []string) (*AceStyleTagsResult, error) {
	key, err := uc.authenticateBearer(ctx, bearerToken)
	if err != nil {
		return nil, err
	}
	candidates, err := uc.eligibleAccounts(ctx, key.GroupID, AceDefaultModel, false)
	if err != nil || len(candidates) == 0 {
		return nil, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "No eligible ACE Music account available")
	}
	for i, cand := range candidates {
		if i >= aceMaxFailoverTries {
			break
		}
		tok, acc, terr := uc.accounts.AccessToken(ctx, cand.account.ID)
		if terr != nil {
			continue
		}
		proxyURL, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			continue
		}
		out, gerr := uc.client.SuggestStyleTags(ctx, proxyURL, tok, style, row)
		if gerr != nil {
			var uerr *AceUpstreamError
			if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
				if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil {
					out, gerr = uc.client.SuggestStyleTags(ctx, proxyURL, tok2, style, row)
				}
			}
		}
		if gerr != nil {
			if shouldAceFailover(gerr) {
				continue
			}
			return nil, mapAceUpstreamToClientError(gerr)
		}
		return out, nil
	}
	return nil, kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", "Failed to suggest style tags")
}

// StreamAccountTestGenerate runs a live end-to-end test generation on one
// specific ACE Music account and emits progress events for the admin console SSE stream.
func (uc *AceGatewayUsecase) StreamAccountTestGenerate(
	ctx context.Context,
	accountID uuid.UUID,
	in AceTestGenerateInput,
	emit func(AceTestEvent) error,
) error {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return err
	}
	start := time.Now()
	reqID := uuid.NewString()
	send := func(stage, msg string, clips []AceTestClip, errMsg string) error {
		return emit(AceTestEvent{
			Stage:     stage,
			Message:   msg,
			ElapsedMs: time.Since(start).Milliseconds(),
			RequestID: reqID,
			Clips:     clips,
			Error:     errMsg,
		})
	}

	if err := send("auth", "Refreshing ACE Music session...", nil, ""); err != nil {
		return err
	}
	tok, acc, err := uc.accounts.AccessToken(ctx, accountID)
	if err != nil {
		_ = send("error", "Session authentication failed", nil, err.Error())
		return nil
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		_ = send("error", "Failed to resolve proxy", nil, err.Error())
		return nil
	}

	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = "ace-step-1.5-xl"
	}
	createIn := AceCreateAudioInput{
		Description:  strings.TrimSpace(in.Description),
		Style:        strings.TrimSpace(in.Style),
		Lyrics:       strings.TrimSpace(in.Lyrics),
		Title:        strings.TrimSpace(in.Title),
		Model:        model,
		Instrumental: in.Instrumental,
		Duration:     in.Duration,
	}
	if createIn.Description == "" && createIn.Style == "" && createIn.Lyrics == "" {
		createIn.Style = "upbeat indie pop, warm acoustic guitar, crisp drums"
		createIn.Instrumental = true
		createIn.Title = "ACE Test Track"
	}

	if err := send("submitting", fmt.Sprintf("Submitting to %s...", model), nil, ""); err != nil {
		return err
	}
	songs, err := uc.client.CreateAudio(ctx, proxyURL, tok, createIn)
	if err != nil {
		var uerr *AceUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, accountID)
			if err == nil {
				songs, err = uc.client.CreateAudio(ctx, proxyURL, tok, createIn)
			}
		}
	}
	if err != nil {
		_ = send("error", "Submission failed", nil, err.Error())
		return nil
	}
	if len(songs) == 0 {
		_ = send("error", "Upstream returned no songs", nil, "empty songs response")
		return nil
	}

	clipIDs := make([]string, len(songs))
	for i, s := range songs {
		clipIDs[i] = s.TaskID
	}
	if err := send("polling", fmt.Sprintf("Accepted (%s), polling upstream...", strings.Join(clipIDs, ", ")), songsToTestClips(songs, nil), ""); err != nil {
		return err
	}

	pollDeadline := time.Now().Add(4 * time.Minute)
	for {
		if time.Now().After(pollDeadline) {
			_ = send("error", "Test generation timed out", songsToTestClips(songs, nil), "timed out waiting for ACE Music")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(4 * time.Second):
		}

		latest := make([]AceUpstreamSong, 0, len(clipIDs))
		allDone := true
		anyOK := false
		for _, cid := range clipIDs {
			s, gerr := uc.client.GetSong(ctx, proxyURL, tok, cid)
			if gerr != nil {
				allDone = false
				continue
			}
			latest = append(latest, *s)
			st := mapAceUpstreamStatus(s.Status)
			if st == ClipUpstreamComplete {
				anyOK = true
			} else if st != ClipUpstreamError {
				allDone = false
			}
		}
		if len(latest) > 0 {
			songs = latest
		}
		if !allDone {
			if err := send("polling", fmt.Sprintf("Generating (%s)...", songs[0].Status), songsToTestClips(songs, nil), ""); err != nil {
				return err
			}
			continue
		}
		if !anyOK {
			errMsg := "upstream generation failed"
			if songs[0].Error != "" {
				errMsg = songs[0].Error
			}
			_ = send("error", "Generation failed", songsToTestClips(songs, nil), errMsg)
			return nil
		}

		// Store finished audio in ObjectStore for playback in the test dialog.
		signedAudio := make(map[string]string, len(songs))
		for _, s := range songs {
			if mapAceUpstreamStatus(s.Status) != ClipUpstreamComplete || uc.store == nil {
				continue
			}
			audioPath := aceFirstNonEmpty(s.LocalAudio, "/data/"+s.TaskID+".mp3")
			if data, ct, derr := uc.client.FetchMedia(ctx, proxyURL, tok, audioPath); derr == nil && len(data) > 0 {
				if ct == "" {
					ct = "audio/mpeg"
				}
				key := path.Join("ace/test", s.TaskID+".mp3")
				if _, perr := uc.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), ct); perr == nil {
					if u, uerr := uc.store.PresignGet(ctx, key, acePresignTTL, aceDownloadFilename(s.Title, s.TaskID, ".mp3")); uerr == nil {
						signedAudio[s.TaskID] = u
					}
				}
			}
		}
		return send("complete", "Test generation complete", songsToTestClips(songs, signedAudio), "")
	}
}

func songsToTestClips(songs []AceUpstreamSong, signedAudio map[string]string) []AceTestClip {
	out := make([]AceTestClip, 0, len(songs))
	for _, s := range songs {
		su := ""
		if s.Slug != "" {
			su = "https://acemusic.ai/song/" + s.Slug
		}
		out = append(out, AceTestClip{
			ID:       s.TaskID,
			Status:   mapAceUpstreamStatus(s.Status),
			Title:    s.Title,
			Model:    s.Model,
			Style:    s.Style,
			Lyrics:   s.Lyrics,
			SongURL:  su,
			AudioURL: signedAudio[s.TaskID],
			Duration: s.Duration,
			Error:    s.Error,
		})
	}
	return out
}

type aceAccountCandidate struct {
	account       *AceAccount
	resolvedModel string
}

func (uc *AceGatewayUsecase) resolveOwnedAudioID(ctx context.Context, apiKeyID uuid.UUID, rawID string) (upstreamID string, accountID uuid.UUID, err error) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return "", uuid.Nil, kerrors.BadRequest("INVALID_REQUEST", "audio id is required")
	}
	// First check AceClip by upstream clip_id.
	if uc.clips != nil {
		clip, cerr := uc.clips.GetByClipID(ctx, id)
		if cerr == nil {
			if clip.APIKeyID != apiKeyID {
				return "", uuid.Nil, kerrors.NotFound("NOT_FOUND", "audio clip not found")
			}
			return clip.ClipID, clip.AccountID, nil
		}
		if !errors.Is(cerr, ErrAceClipNotFound) {
			return "", uuid.Nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load audio clip")
		}
	}
	// Next check AceUpload by UUID or upstream_id.
	if uc.uploads != nil {
		var up *AceUpload
		var uerr error
		if uid, perr := uuid.Parse(id); perr == nil {
			up, uerr = uc.uploads.Get(ctx, uid)
		} else {
			up, uerr = uc.uploads.GetByUpstreamID(ctx, id)
		}
		if uerr == nil {
			if up.APIKeyID != apiKeyID {
				return "", uuid.Nil, kerrors.NotFound("NOT_FOUND", "audio upload not found")
			}
			if up.Kind != AceUploadKindAudio || up.UpstreamID == "" {
				return "", uuid.Nil, kerrors.BadRequest("INVALID_REQUEST", "upload is not an audio library item")
			}
			return up.UpstreamID, up.AccountID, nil
		}
		if !errors.Is(uerr, ErrAceUploadNotFound) {
			return "", uuid.Nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to load audio upload")
		}
	}
	return "", uuid.Nil, kerrors.NotFound("NOT_FOUND", "audio clip not found")
}

// resolveAffinityInputs resolves all references, media files, and ACE-Step ref
// uploads, enforcing strict single-account Owner Account Affinity.
func (uc *AceGatewayUsecase) resolveAffinityInputs(
	ctx context.Context,
	apiKeyID uuid.UUID,
	refs []AceReferenceInput,
	media []AceMediaInput,
	stepRefUploadID string,
) ([]AceReferencePayload, []AceMediaPayload, string, *uuid.UUID, bool, error) {
	var (
		ownerAccountID *uuid.UUID
		readsRequired  bool
	)
	bindOwner := func(accID uuid.UUID) error {
		if accID == uuid.Nil {
			return nil
		}
		if ownerAccountID == nil {
			id := accID
			ownerAccountID = &id
			return nil
		}
		if *ownerAccountID != accID {
			return kerrors.BadRequest("INVALID_REQUEST", "All referenced clips and uploads must belong to the same ACE Music account")
		}
		return nil
	}

	resolvedRefs := make([]AceReferencePayload, 0, len(refs))
	for _, r := range refs {
		readsRequired = true
		if upIDStr := strings.TrimSpace(r.UploadID); upIDStr != "" {
			if uc.uploads == nil {
				return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "upload not found")
			}
			uid, err := uuid.Parse(upIDStr)
			if err != nil {
				return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "invalid upload_id")
			}
			up, err := uc.uploads.Get(ctx, uid)
			if err != nil {
				if errors.Is(err, ErrAceUploadNotFound) {
					return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "upload not found")
				}
				return nil, nil, "", nil, false, kerrors.InternalServer("INTERNAL_ERROR", "failed to load upload")
			}
			if up.APIKeyID != apiKeyID {
				return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "upload not found")
			}
			if up.Status == AceUploadStatusError {
				return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "upload failed processing: "+up.ErrorMessage)
			}
			if up.Status != AceUploadStatusReady {
				return nil, nil, "", nil, false, kerrors.Conflict("UPLOAD_PROCESSING", "upload is still processing; wait until status is ready")
			}
			if err := bindOwner(up.AccountID); err != nil {
				return nil, nil, "", nil, false, err
			}
			name := aceFirstNonEmpty(r.Name, up.Title, up.Filename, "Reference")
			switch up.Kind {
			case AceUploadKindSheet:
				resolvedRefs = append(resolvedRefs, AceReferencePayload{
					Name:      name,
					Ref:       aceFirstNonEmpty(r.Ref, "sheet"),
					ContextID: up.UpstreamID,
				})
			case AceUploadKindAudio:
				resolvedRefs = append(resolvedRefs, AceReferencePayload{
					Name:  name,
					Ref:   aceFirstNonEmpty(r.Ref, "music"),
					LibID: up.UpstreamID,
				})
			default:
				return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "upload kind "+up.Kind+" cannot be used as an audio/sheet reference")
			}
			continue
		}

		// Reference by stem_id + stem_of or audio_id (clip or audio upload).
		targetID := aceFirstNonEmpty(r.StemOf, r.AudioID)
		if targetID == "" {
			return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "reference must provide upload_id or audio_id")
		}
		upstreamID, accID, err := uc.resolveOwnedAudioID(ctx, apiKeyID, targetID)
		if err != nil {
			return nil, nil, "", nil, false, err
		}
		if err := bindOwner(accID); err != nil {
			return nil, nil, "", nil, false, err
		}
		name := aceFirstNonEmpty(r.Name, "Reference")
		if clip, cerr := uc.clips.GetByClipID(ctx, upstreamID); cerr == nil && clip != nil {
			if clip.Title != "" && strings.TrimSpace(r.Name) == "" {
				name = clip.Title
			}
		}
		if stemID := strings.TrimSpace(r.StemID); stemID != "" {
			resolvedRefs = append(resolvedRefs, AceReferencePayload{
				Name:   name,
				Ref:    aceFirstNonEmpty(r.Ref, "music"),
				StemID: stemID,
				StemOf: upstreamID,
			})
		} else {
			resolvedRefs = append(resolvedRefs, AceReferencePayload{
				Name:  name,
				Ref:   aceFirstNonEmpty(r.Ref, "music"),
				LibID: upstreamID,
			})
		}
	}

	resolvedMedia := make([]AceMediaPayload, 0, len(media))
	for _, m := range media {
		kind := strings.ToLower(strings.TrimSpace(m.Kind))
		if kind == "" {
			if strings.TrimSpace(m.UploadID) != "" {
				kind = "file"
			} else {
				kind = "link"
			}
		}
		switch kind {
		case "file":
			if uc.uploads == nil {
				return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "media upload not found")
			}
			uid, err := uuid.Parse(strings.TrimSpace(m.UploadID))
			if err != nil {
				return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "invalid media upload_id")
			}
			up, err := uc.uploads.Get(ctx, uid)
			if err != nil {
				if errors.Is(err, ErrAceUploadNotFound) {
					return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "media upload not found")
				}
				return nil, nil, "", nil, false, kerrors.InternalServer("INTERNAL_ERROR", "failed to load media upload")
			}
			if up.APIKeyID != apiKeyID || up.Kind != AceUploadKindMedia {
				return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "media upload not found")
			}
			if err := bindOwner(up.AccountID); err != nil {
				return nil, nil, "", nil, false, err
			}
			resolvedMedia = append(resolvedMedia, AceMediaPayload{
				Kind: "file",
				ID:   up.UpstreamID,
				Name: aceFirstNonEmpty(m.Name, up.Filename, up.Title, "media"),
			})
		case "link":
			u := strings.TrimSpace(m.URL)
			if u == "" {
				return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "media link url is required")
			}
			resolvedMedia = append(resolvedMedia, AceMediaPayload{
				Kind: "link",
				URL:  u,
			})
		default:
			return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", `media kind must be "file" or "link"`)
		}
	}

	stepRefURL := ""
	if sID := strings.TrimSpace(stepRefUploadID); sID != "" {
		if uc.uploads == nil {
			return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "step_ref upload not found")
		}
		uid, err := uuid.Parse(sID)
		if err != nil {
			return nil, nil, "", nil, false, kerrors.BadRequest("INVALID_REQUEST", "invalid step_ref_upload_id")
		}
		up, err := uc.uploads.Get(ctx, uid)
		if err != nil {
			if errors.Is(err, ErrAceUploadNotFound) {
				return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "step_ref upload not found")
			}
			return nil, nil, "", nil, false, kerrors.InternalServer("INTERNAL_ERROR", "failed to load step_ref upload")
		}
		if up.APIKeyID != apiKeyID || up.Kind != AceUploadKindStepRef {
			return nil, nil, "", nil, false, kerrors.NotFound("NOT_FOUND", "step_ref upload not found")
		}
		if err := bindOwner(up.AccountID); err != nil {
			return nil, nil, "", nil, false, err
		}
		stepRefURL = up.UpstreamURL
	}

	return resolvedRefs, resolvedMedia, stepRefURL, ownerAccountID, readsRequired, nil
}

func (uc *AceGatewayUsecase) eligibleOwnedAccount(ctx context.Context, accountID uuid.UUID, groupID *uuid.UUID, requestedModel string, readsRequired bool) (aceAccountCandidate, error) {
	acc, err := uc.accountRepo.Get(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAceAccountNotFound) {
			return aceAccountCandidate{}, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account is no longer available")
		}
		return aceAccountCandidate{}, kerrors.InternalServer("INTERNAL_ERROR", "failed to load owning account")
	}
	if acc.Status != AceAccountStatusActive {
		return aceAccountCandidate{}, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account is not active")
	}
	now := time.Now().UTC()
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(now) {
		return aceAccountCandidate{}, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account is currently in cooldown")
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return aceAccountCandidate{}, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account is outside this API key's group")
	}
	resolved, ok := ResolveAceReadsModel(acc, requestedModel, readsRequired)
	if !ok {
		return aceAccountCandidate{}, kerrors.ServiceUnavailable("NO_ELIGIBLE_ACCOUNT", "Owning ACE Music account does not support the required model")
	}
	return aceAccountCandidate{account: acc, resolvedModel: resolved}, nil
}

func (uc *AceGatewayUsecase) eligibleAccounts(ctx context.Context, groupID *uuid.UUID, requestedModel string, readsRequired bool) ([]aceAccountCandidate, error) {
	all, err := uc.accountRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var cands []aceAccountCandidate
	for _, a := range all {
		if a.Status != AceAccountStatusActive {
			continue
		}
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			continue
		}
		if groupID != nil {
			if a.GroupID == nil || *a.GroupID != *groupID {
				continue
			}
		}
		resolved, ok := ResolveAceReadsModel(a, requestedModel, readsRequired)
		if !ok {
			continue
		}
		cands = append(cands, aceAccountCandidate{account: a, resolvedModel: resolved})
	}
	if len(cands) <= 1 {
		return cands, nil
	}
	// Sort by priority ASC, shuffle weighted within same priority band.
	sort.SliceStable(cands, func(i, j int) bool {
		return cands[i].account.Priority < cands[j].account.Priority
	})
	var ordered []aceAccountCandidate
	for i := 0; i < len(cands); {
		j := i + 1
		for j < len(cands) && cands[j].account.Priority == cands[i].account.Priority {
			j++
		}
		band := append([]aceAccountCandidate(nil), cands[i:j]...)
		for len(band) > 0 {
			totalW := 0
			for _, b := range band {
				w := b.account.Weight
				if w < 1 {
					w = 1
				}
				totalW += w
			}
			pick := rand.IntN(totalW)
			idx := 0
			for k, b := range band {
				w := b.account.Weight
				if w < 1 {
					w = 1
				}
				pick -= w
				if pick < 0 {
					idx = k
					break
				}
			}
			ordered = append(ordered, band[idx])
			band = append(band[:idx], band[idx+1:]...)
		}
		i = j
	}
	return ordered, nil
}

func validateAceCreateAudioInput(in AceCreateAudioInput) error {
	desc := strings.TrimSpace(in.Description)
	style := strings.TrimSpace(in.Style)
	lyrics := strings.TrimSpace(in.Lyrics)
	if desc != "" && (style != "" || lyrics != "") {
		return kerrors.BadRequest("INVALID_REQUEST", "cannot mix description (simple mode) with style or lyrics (custom mode)")
	}
	if desc == "" && style == "" && lyrics == "" && !in.Instrumental && len(in.References) == 0 && len(in.Media) == 0 {
		return kerrors.BadRequest("INVALID_REQUEST", "provide description, style/lyrics, references/media, or set instrumental: true")
	}
	if m := strings.TrimSpace(in.Mode); m != "" && m != "song" && m != "cover" && m != "mashup" {
		return kerrors.BadRequest("INVALID_REQUEST", `mode must be "song", "cover", or "mashup"`)
	}
	return nil
}

func isAcePlanRequired(err error) bool {
	var uerr *AceUpstreamError
	if !errors.As(err, &uerr) {
		return false
	}
	if uerr.StatusCode != http.StatusPaymentRequired {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(uerr.Code))
	return code == "plan_required" || strings.Contains(code, "plan") || strings.Contains(code, "upgrade") || strings.Contains(code, "feature")
}

func shouldAceFailover(err error) bool {
	if isAcePlanRequired(err) {
		return false
	}
	var uerr *AceUpstreamError
	if !errors.As(err, &uerr) {
		return true
	}
	if uerr.StatusCode == 400 || uerr.StatusCode == 413 || uerr.StatusCode == 415 || uerr.StatusCode == 422 {
		return false
	}
	return true
}

func mapAceUpstreamToClientError(err error) error {
	if isAcePlanRequired(err) {
		return kerrors.New(http.StatusPaymentRequired, "PLAN_REQUIRED", err.Error())
	}
	var uerr *AceUpstreamError
	if errors.As(err, &uerr) {
		switch uerr.StatusCode {
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return kerrors.BadRequest("INVALID_REQUEST", uerr.Message)
		case http.StatusPaymentRequired:
			return kerrors.New(http.StatusPaymentRequired, aceFirstNonEmpty(strings.ToUpper(uerr.Code), "PAYMENT_REQUIRED"), uerr.Message)
		case http.StatusNotFound:
			return kerrors.NotFound("NOT_FOUND", uerr.Message)
		case http.StatusRequestEntityTooLarge:
			return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", uerr.Message)
		case http.StatusUnsupportedMediaType:
			return kerrors.New(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", uerr.Message)
		case http.StatusTooManyRequests:
			return kerrors.New(http.StatusTooManyRequests, "RATE_LIMITED", uerr.Message)
		}
	}
	return kerrors.New(http.StatusBadGateway, "UPSTREAM_ERROR", err.Error())
}

func (uc *AceGatewayUsecase) cooldownForError(ctx context.Context, accountID uuid.UUID, err error) {
	// Never degrade account health or cool down an account for plan_required (402 feature gate).
	if isAcePlanRequired(err) {
		return
	}
	var uerr *AceUpstreamError
	dur := aceCooldownUpstream
	reason := "upstream_error"
	if errors.As(err, &uerr) {
		switch uerr.StatusCode {
		case 402:
			dur = aceCooldownCredits
			reason = "out_of_credits"
		case 429, 503:
			dur = aceCooldownRateLimit
			reason = "rate_limited"
		case 401:
			dur = aceCooldownUpstream
			reason = "auth_failed"
		}
	}
	until := time.Now().UTC().Add(dur)
	_ = uc.accountRepo.SetCooldown(ctx, accountID, &until, reason)
}

func normalizeAceStemsMode(raw string) (mode string, credits int, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "vocal", "two":
		return "0", 5, nil
	case "2", "all", "twelve":
		return "2", 60, nil
	default:
		return "", 0, kerrors.BadRequest("INVALID_REQUEST", `mode must be "0" (vocal+instrumental) or "2" (all stems)`)
	}
}

func resolveAceUploadKind(rawKind, filename, contentType string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(rawKind))
	if k != "" {
		switch k {
		case AceUploadKindAudio, AceUploadKindSheet, AceUploadKindMedia, AceUploadKindStepRef:
			return k, nil
		default:
			return "", kerrors.BadRequest("INVALID_REQUEST", `kind must be "audio", "sheet", "media", or "step_ref"`)
		}
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".mid", ".midi", ".musicxml", ".xml", ".mxl":
		return AceUploadKindSheet, nil
	case ".jpg", ".jpeg", ".png", ".webp", ".heic", ".heif", ".mp4", ".mov", ".webm", ".mpeg", ".mpg", ".avi", ".3gp":
		return AceUploadKindMedia, nil
	case ".mp3", ".wav", ".m4a", ".flac", ".ogg", ".aac":
		return AceUploadKindAudio, nil
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "video/") {
		return AceUploadKindMedia, nil
	}
	if strings.Contains(ct, "midi") || strings.Contains(ct, "musicxml") || strings.Contains(ct, "xml") {
		return AceUploadKindSheet, nil
	}
	return AceUploadKindAudio, nil
}

func defaultAceUploadFilename(kind string) string {
	switch kind {
	case AceUploadKindSheet:
		return "sheet.mid"
	case AceUploadKindMedia:
		return "media.jpg"
	default:
		return "audio.mp3"
	}
}

func validateAceUploadPayload(kind, filename string, size int64) error {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch kind {
	case AceUploadKindAudio, AceUploadKindStepRef:
		switch ext {
		case ".mp3", ".wav", ".m4a", ".flac", ".ogg", ".aac":
		default:
			return kerrors.BadRequest("INVALID_REQUEST", "audio upload must be mp3, wav, m4a, flac, ogg, or aac")
		}
		if size > aceMaxAudioUploadBytes {
			return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "audio upload exceeds 32 MiB limit")
		}
	case AceUploadKindSheet:
		switch ext {
		case ".mid", ".midi":
			if size > aceMaxSheetMIDIBytes {
				return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "MIDI sheet upload exceeds 2 MiB limit")
			}
		case ".musicxml", ".xml", ".mxl":
			if size > aceMaxSheetXMLBytes {
				return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "MusicXML sheet upload exceeds 10 MiB limit")
			}
		default:
			return kerrors.BadRequest("INVALID_REQUEST", "sheet upload must be .mid, .midi, .musicxml, .xml, or .mxl")
		}
	case AceUploadKindMedia:
		switch ext {
		case ".jpg", ".jpeg", ".png", ".webp", ".heic", ".heif":
			if size > aceMaxImageMediaBytes {
				return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "image upload exceeds 10 MiB limit")
			}
		case ".mp4", ".mov", ".webm", ".mpeg", ".mpg", ".avi", ".3gp":
			if size > aceMaxVideoMediaBytes {
				return kerrors.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "video upload exceeds 32 MiB limit")
			}
		default:
			return kerrors.BadRequest("INVALID_REQUEST", "media upload must be an image (jpg/png/webp/heic) or video (mp4/mov/webm)")
		}
	}
	return nil
}

func aceFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func formatMillisISO(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}
