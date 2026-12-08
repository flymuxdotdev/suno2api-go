package biz

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// A voice is tied to the upstream account that created it. The gateway keeps
// three things apart so a voice outlives its account:
//
//   - the sample: the customer's recording, in object storage;
//   - the voice: the ID clients use, which never changes;
//   - the instances: the upstream personas that implement the voice, one
//     account at a time.
//
// The first instance comes from the customer's own enrolment, where they
// read Suno's verification phrase. Later ones are created unattended, with
// the phrase synthesized from the sample (VoiceCloner).

// Steps of the voice enrolment flow, as named by SunoGatewayRoute.VoiceStep.
const (
	VoiceStepPhrase    = "phrase"
	VoiceStepCreate    = "create"
	VoiceStepFromAudio = "from_audio"
	VoiceStepGetVoice  = "get_voice"
)

// Usage log / task operation names of the voice routes.
const (
	VoiceOperationEnroll    = "voice_enroll"
	VoiceOperationRebind    = "voice_rebind"
	VoiceOperationCreate    = "voice_create"
	VoiceOperationFromAudio = "voice_from_audio"
)

// Voice origins (suno_voices.source), matching the official /v0/ V0VoiceItem.source values.
const (
	VoiceSourceRecording     = "recording"
	VoiceSourceGeneratedClip = "generated_clip"
)

// Kinds of voice recording (suno_voice_recordings.kind).
const (
	VoiceRecordingSource       = "source"
	VoiceRecordingVerification = "verification"
)

// Voice states (suno_voices.state). A voice is ready once it has an
// instance; it is an error when rebuilding it failed for good.
const (
	VoiceStateReady = "ready"
	VoiceStateError = "error"
)

// Instance statuses (suno_voice_instances.status).
const (
	VoiceInstanceReady       = "ready"
	VoiceInstanceUnavailable = "unavailable"
)

// Why an instance is unavailable (suno_voice_instances.unavailable_reason).
// Nothing else takes an instance out of service: whether its account can be
// used is read from the account each time, so an instance comes back by
// itself once its account does.
const (
	// VoiceInstanceAccountDeleted: its account was deleted.
	VoiceInstanceAccountDeleted = "account_deleted"
	// VoiceInstancePersonaMissing: Suno no longer has its persona.
	VoiceInstancePersonaMissing = "persona_missing"
	// VoiceInstanceEvicting: the gateway is moving its persona to Suno's
	// trash and does not know yet whether Suno took it. Nothing restores it
	// until the eviction ends, or has been left for voiceEvictingStaleAfter.
	VoiceInstanceEvicting = "evicting"
	// VoiceInstanceEvicted: the gateway moved its persona to Suno's trash
	// to free a voice slot; undoing that restores it.
	VoiceInstanceEvicted = "evicted"
	// VoiceInstanceSuperseded: a newer persona of the voice took its place
	// on the same account.
	VoiceInstanceSuperseded = "superseded"
)

// Verification statuses (suno_voice_verifications.status).
const (
	VoiceVerificationPending  = "pending"
	VoiceVerificationApproved = "approved"
	VoiceVerificationRejected = "rejected"
	VoiceVerificationError    = "error"
)

// defaultVoiceLanguage is what a voice gets when the client names none.
const defaultVoiceLanguage = "zh"

// voiceItemSource is the /v0/ "source" of a voice made from a recording.
// Every voice of the gateway is one: Studio's own source field
// ("random_song") is not what the /v0/ contract means by it.
const voiceItemSource = "recording"

const (
	// Suno rejects a source recording shorter than this.
	VoiceSampleMinSeconds = 10.0
	// Suno uses only the first 30 seconds of a recording, and a WAV that
	// long also stays under the cloning provider's 10 MB.
	VoiceVocalMaxSeconds = 30.0
	VoiceMaxUploadBytes  = 10 << 20
	// A source recording or phrase that took no part in a voice by then
	// was abandoned, and is deleted.
	VoiceOrphanAge = 24 * time.Hour
)

var (
	ErrSunoVoiceNotFound         = errors.New("suno voice not found")
	ErrVoiceRecordingNotFound    = errors.New("voice recording not found")
	ErrVoicePhraseNotFound       = errors.New("voice phrase not found")
	ErrVoiceVerificationNotFound = errors.New("voice verification not found")
	ErrVoicePhraseExpired        = errors.New("the verification phrase expired; fetch a new phrase and try again")
	ErrVoiceSampleTooShort       = errors.New("the voice sample is shorter than 10 seconds")
	ErrVoiceSampleTooLarge       = errors.New("the voice sample exceeds 10 MB")
	ErrVoiceSampleUnreadable     = errors.New("the voice sample is not audio the gateway can decode")
	ErrVoiceInvalidLanguage      = errors.New("the voice language must be a short code such as \"zh\"")
	ErrVoiceRecordingNotReady    = errors.New("voice recording is still being processed")
	ErrVoiceRecordingFailed      = errors.New("Suno could not process the voice recording")
	ErrVoiceRecordingUnavailable = errors.New("voice recording is not available on this gateway")
	// ErrVoiceSampleMissing means nothing is kept to rebuild the voice from.
	ErrVoiceSampleMissing = errors.New("no sample is kept for the voice")
	// ErrVoiceUnavailable means no rebuild is possible on this gateway:
	// voice cloning is not configured.
	ErrVoiceUnavailable = errors.New("voice cloning is disabled")
	// ErrVoiceSlotsFull means the account cannot hold another voice persona.
	ErrVoiceSlotsFull = errors.New("the upstream account's voice slots are full")
	// ErrVoiceCopyEvicting means the account is moving the voice's persona
	// to Suno's trash just now: it cannot be restored or replaced there
	// until that ends.
	ErrVoiceCopyEvicting = errors.New("the voice's persona on the upstream account is being moved to the trash")
	// ErrVoiceAccountUnavailable means the upstream account that issued the
	// verification phrase can no longer enrol voices.
	ErrVoiceAccountUnavailable = errors.New("the upstream account that issued the verification phrase is unavailable")
	// ErrVoiceVerificationRejected means Suno did not accept the synthesized
	// phrase as the customer's voice.
	ErrVoiceVerificationRejected = errors.New("speaker verification was rejected")
	// ErrVoiceNoAccount means no upstream account can take the voice.
	ErrVoiceNoAccount = errors.New("no eligible upstream account for the voice")
	// ErrVoiceBinding means another replica is rebuilding the voice.
	ErrVoiceBinding = errors.New("the voice is being rebuilt")
	// ErrVoiceBindBackingOff wraps the error of a rebuild that failed for
	// the moment and holds the voice's lease on as a back-off: the task is
	// over, and must not be retried by the queue.
	ErrVoiceBindBackingOff = errors.New("the voice rebuild is backing off")
	// ErrVoiceDriverUnsupported means the account's driver cannot enrol voices.
	ErrVoiceDriverUnsupported = errors.New("the upstream driver does not support voices")
)

// VoiceFailedError reports a voice that cannot be used because rebuilding
// it failed for good.
type VoiceFailedError struct {
	Message string
}

func (e *VoiceFailedError) Error() string { return "the voice cannot be rebuilt: " + e.Message }

// voiceLanguage returns language as the /v0/ voices API names a language:
// a lowercase code of two or three letters. It is "" when language is not
// one. Which languages Suno has a verification phrase for is Suno's to say
// when the phrase is asked for.
func voiceLanguage(language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if len(language) < 2 || len(language) > 3 {
		return ""
	}
	for _, r := range language {
		if r < 'a' || r > 'z' {
			return ""
		}
	}
	return language
}

// SunoVoice is a customer's voice as clients see it. ID is the voice_id.
type SunoVoice struct {
	ID                uuid.UUID
	APIKeyID          uuid.UUID
	Source            string
	RootClipID        string
	SourceRecordingID string
	SampleObjectKey   string
	SampleDurationS   float64
	ImageURL          string
	Name              string
	Description       string
	Language          string
	State             string
	ErrorMessage      string
	BindLeaseUntil    *time.Time
	// BindFailureCount counts rebuilds in a row that failed for the moment;
	// it sets how long the next one waits.
	BindFailureCount int
	// LastUsedAt is when a generation last used the voice (written at most
	// hourly); nil until the first one.
	LastUsedAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// lastActivity is when the voice was last used, or created when it never was.
func (v *SunoVoice) lastActivity() time.Time {
	if v.LastUsedAt != nil && v.LastUsedAt.After(v.CreatedAt) {
		return *v.LastUsedAt
	}
	return v.CreatedAt
}

// SunoVoiceInstance is one upstream persona implementing a SunoVoice.
// NativePersonaID is an internal ID of that account and is never returned
// to clients.
type SunoVoiceInstance struct {
	ID                uuid.UUID
	VoiceID           uuid.UUID
	AccountID         uuid.UUID
	NativePersonaID   string
	SourceRecordingID string
	Status            string
	UnavailableReason string
	Generation        int
	LastCheckedAt     *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// SunoVoiceRecording is one recording Suno processed during an enrolment.
// ID is Suno's voice_recording_id, passed through to clients. Only a source
// recording keeps its sample.
type SunoVoiceRecording struct {
	ID              string
	AccountID       uuid.UUID
	APIKeyID        uuid.UUID
	Kind            string
	ProcessedClipID string
	SampleObjectKey string
	VocalStartS     float64
	VocalEndS       float64
	VoiceID         *uuid.UUID
	CreatedAt       time.Time
}

// SunoVoiceVerification is a speaker match Suno ran between a source
// recording and a recording of the verification phrase. ID is Suno's
// verification_id, passed through to clients.
type SunoVoiceVerification struct {
	ID                      string
	AccountID               uuid.UUID
	APIKeyID                uuid.UUID
	VoiceRecordingID        string
	VerificationRecordingID string
	PhraseID                string
	PhraseText              string
	Status                  string
	RejectionReason         string
	VoiceID                 *uuid.UUID
	CreatedAt               time.Time
}

// SunoVoiceRepo stores voices and their instances.
type SunoVoiceRepo interface {
	// EnrolVoice stores a voice together with its first ready instance, and
	// closes the enrolment it came from, all in one transaction: the voice's
	// source recording and the verification (verificationID, when there is
	// one) then belong to the voice, and the verification's phrase is
	// consumed.
	EnrolVoice(ctx context.Context, v *SunoVoice, inst *SunoVoiceInstance, verificationID string) error
	// EnrolClipVoice stores a voice created from a completed Suno clip together
	// with its first ready instance (inst may be nil when binding falls back to
	// a cross-account rebuild immediately after persisting the voice).
	EnrolClipVoice(ctx context.Context, v *SunoVoice, inst *SunoVoiceInstance) error
	GetVoice(ctx context.Context, id uuid.UUID) (*SunoVoice, error)
	// SetVoiceError marks a voice unusable until a rebuild succeeds.
	SetVoiceError(ctx context.Context, id uuid.UUID, message string) error
	// AcquireBindLease takes the voice's rebuild lease until, so that only
	// one replica rebuilds it. False when another replica holds the lease.
	AcquireBindLease(ctx context.Context, id uuid.UUID, now, until time.Time) (bool, error)
	// ReleaseBindLease drops a lease that runs out at until.
	ReleaseBindLease(ctx context.Context, id uuid.UUID, until time.Time) error
	// DeferBindLease keeps a lease that runs out at held until retryAt
	// instead of dropping it, and counts one more failed rebuild: no rebuild
	// of the voice starts before retryAt. False when the lease is no longer
	// held.
	DeferBindLease(ctx context.Context, id uuid.UUID, held, retryAt time.Time) (bool, error)
	// HoldBindLease keeps a lease that runs out at held until until without
	// counting a failed rebuild: for a rebuild that could not even start,
	// which says nothing about the voice. False when the lease is no longer
	// held.
	HoldBindLease(ctx context.Context, id uuid.UUID, held, until time.Time) (bool, error)
	// ResetBindFailures forgets the failed rebuilds once one succeeds.
	ResetBindFailures(ctx context.Context, id uuid.UUID) error
	// ReadyVoiceInstances returns the voice's ready instances, at most one
	// per account, oldest first.
	ReadyVoiceInstances(ctx context.Context, voiceID uuid.UUID) ([]*SunoVoiceInstance, error)
	// ReadyVoiceInstancesOnAccount returns every voice's ready instance on
	// the account.
	ReadyVoiceInstancesOnAccount(ctx context.Context, accountID uuid.UUID) ([]*SunoVoiceInstance, error)
	// VoiceInstanceOnAccount returns the voice's newest instance on the
	// account, whatever its status, or nil when there is none.
	VoiceInstanceOnAccount(ctx context.Context, voiceID, accountID uuid.UUID) (*SunoVoiceInstance, error)
	// MarkVoiceInstanceUnavailable takes a ready instance out of service
	// for reason. False when it was no longer ready.
	MarkVoiceInstanceUnavailable(ctx context.Context, instanceID uuid.UUID, reason string, at time.Time) (bool, error)
	// VoiceInstances returns all the voice's instances, whatever their
	// status, newest first.
	VoiceInstances(ctx context.Context, voiceID uuid.UUID) ([]*SunoVoiceInstance, error)
	// RestoreVoiceInstance puts an instance unavailable for reason from back
	// in service, when its account holds no other ready instance of the
	// voice. Nil when it is no longer unavailable for that reason or the
	// account has one.
	RestoreVoiceInstance(ctx context.Context, instanceID uuid.UUID, from string, at time.Time) (*SunoVoiceInstance, error)
	// RetagVoiceInstance changes why an instance is unavailable, from one
	// reason to another. False when it was not unavailable for from.
	RetagVoiceInstance(ctx context.Context, instanceID uuid.UUID, from, to string, at time.Time) (bool, error)
	// ClaimStaleEviction marks evicted an instance left evicting since
	// before before, whose eviction can no longer reach Suno. False when it
	// is not such an instance.
	ClaimStaleEviction(ctx context.Context, instanceID uuid.UUID, before, at time.Time) (bool, error)
	// PublishVoiceInstance makes the persona a ready instance of the voice
	// on the account: an instance of the voice that was ready on the same
	// account is superseded, those on other accounts are left alone, and
	// the voice becomes ready again.
	PublishVoiceInstance(ctx context.Context, voiceID, accountID uuid.UUID, nativePersonaID, sourceRecordingID string, at time.Time) (*SunoVoiceInstance, error)
	// TouchVoiceUsed records that a generation used the voice at at, unless
	// that was already recorded less than minInterval before.
	TouchVoiceUsed(ctx context.Context, voiceID uuid.UUID, at time.Time, minInterval time.Duration) error
	// EvictionCandidatesOnAccount returns ready instances on the account of
	// voices last active before idleBefore, least recently active first.
	EvictionCandidatesOnAccount(ctx context.Context, accountID uuid.UUID, idleBefore time.Time, limit int) ([]*SunoVoiceInstance, error)
	// DormantVoiceInstances returns ready instances of voices last active
	// before dormantBefore, least recently active first, counting only
	// instances on accounts that are active and not cooling down at now.
	DormantVoiceInstances(ctx context.Context, dormantBefore, now time.Time, limit int) ([]*SunoVoiceInstance, error)
}

// SunoVoiceEnrolmentRepo stores what the enrolment steps produce.
type SunoVoiceEnrolmentRepo interface {
	CreateVoiceRecording(ctx context.Context, r *SunoVoiceRecording) error
	GetVoiceRecording(ctx context.Context, id string) (*SunoVoiceRecording, error)
	// OrphanVoiceRecordings returns source recordings older than before
	// that never became a voice, oldest first.
	OrphanVoiceRecordings(ctx context.Context, before time.Time, limit int) ([]*SunoVoiceRecording, error)
	// DeleteVoiceRecording removes a recording only if it has not been
	// attached to a voice (voice_id IS NULL) and reports whether a row was
	// deleted.
	DeleteVoiceRecording(ctx context.Context, id string) (bool, error)

	CreateVoicePhrase(ctx context.Context, p *SunoVoicePhraseRecord) error
	GetVoicePhrase(ctx context.Context, id string) (*SunoVoicePhraseRecord, error)
	// ConsumeVoicePhrase forgets a phrase: the one a voice was created
	// with, or one issued by an account that can no longer take the voice.
	ConsumeVoicePhrase(ctx context.Context, id string) error
	// DeleteVoicePhrasesOlderThan forgets phrases issued before cutOff and
	// returns how many it dropped.
	DeleteVoicePhrasesOlderThan(ctx context.Context, cutOff time.Time, limit int) (int, error)

	CreateVoiceVerification(ctx context.Context, v *SunoVoiceVerification) error
	GetVoiceVerification(ctx context.Context, id string) (*SunoVoiceVerification, error)
	// RefreshVoiceVerification stores the status Suno reports now.
	RefreshVoiceVerification(ctx context.Context, id, status, rejectionReason string) error
}

// SunoVoicePhraseRecord is a verification phrase Suno issued to a client
// key, and the account it counts on.
type SunoVoicePhraseRecord struct {
	// ID is Suno's phrase_id.
	ID         string
	AccountID  uuid.UUID
	APIKeyID   uuid.UUID
	Language   string
	PhraseText string
	CreatedAt  time.Time
}

// SunoVoiceCreateParams are the options of POST /v0/voices.
type SunoVoiceCreateParams struct {
	FileID             string
	VerificationFileID string
	PhraseID           string
	Name               string
	Description        string
	VocalStartS        float64
	VocalEndS          float64
	UserInputStyles    string
	SingerSkillLevel   string
}

// SunoVoiceFromAudioParams are the options of POST /v0/voices/from-audio.
type SunoVoiceFromAudioParams struct {
	AudioID     string
	Name        string
	Description string
	Style       string
	Language    string
	VocalStartS float64
	VocalEndS   float64
}

// Background tasks.
const (
	// TaskSunoVoiceCreate uploads a customer's source sample and verification
	// recording in parallel, verifies the speaker match, archives the sample,
	// and creates a cross-account voice in one background task.
	TaskSunoVoiceCreate = "suno:voice_create"
	// TaskSunoVoiceFromAudio extracts vocals from a completed Suno clip, archives
	// the dry-vocal WAV sample in ObjectStore, and creates a cross-account voice.
	TaskSunoVoiceFromAudio = "suno:voice_from_audio"
	// TaskSunoVoiceBind rebuilds a voice on another upstream account.
	TaskSunoVoiceBind = "suno:voice_bind"
	// TaskSunoVoiceAccountCheck looks at the voices of an account that can
	// no longer be used, and tops their copies up elsewhere.
	TaskSunoVoiceAccountCheck = "suno:voice_account_check"
	// TaskSunoVoiceDormantSweep frees the voice slots of dormant voices.
	TaskSunoVoiceDormantSweep = "suno:voice_dormant_sweep"
	// TaskSunoPruneVoiceRecordings deletes the samples of recordings that
	// never became a voice.
	TaskSunoPruneVoiceRecordings = "suno:prune_voice_recordings"
)

// SunoVoiceFromAudioPayload is the Asynq payload for TaskSunoVoiceFromAudio.
type SunoVoiceFromAudioPayload struct {
	TaskID      uuid.UUID  `json:"task_id"`
	VoiceID     uuid.UUID  `json:"voice_id,omitempty"`
	RequestID   string     `json:"request_id"`
	APIKeyID    uuid.UUID  `json:"api_key_id"`
	APIKeyName  string     `json:"api_key_name"`
	GroupID     *uuid.UUID `json:"group_id,omitempty"`
	AccountID   uuid.UUID  `json:"account_id"`
	AudioID     string     `json:"audio_id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Style       string     `json:"style,omitempty"`
	Language    string     `json:"language"`
	VocalStartS float64    `json:"vocal_start_s"`
	VocalEndS   float64    `json:"vocal_end_s"`
	StartedAt   time.Time  `json:"started_at"`
	Attempt     int        `json:"attempt"`
	DeadlineAt  time.Time  `json:"deadline_at"`
}

// VoiceClipSampleKey returns a per-attempt ObjectStore key holding the
// archived 44.1 kHz PCM WAV dry-vocal sample of a generated_clip voice.
// Scoping the key by runID makes cleanup structurally race-free under
// concurrent task redelivery: a losing worker can only delete its own object
// and never the winning worker's committed sample.
func VoiceClipSampleKey(voiceID, runID uuid.UUID) string {
	return "voices/" + voiceID.String() + "/" + runID.String() + "/sample.wav"
}

// SunoVoiceCreatePayload is the Asynq payload for TaskSunoVoiceCreate.
// Audio bytes live in ObjectStore (never Redis) under the pending keys.
type SunoVoiceCreatePayload struct {
	TaskID                uuid.UUID  `json:"task_id"`
	RequestID             string     `json:"request_id"`
	APIKeyID              uuid.UUID  `json:"api_key_id"`
	APIKeyName            string     `json:"api_key_name"`
	GroupID               *uuid.UUID `json:"group_id,omitempty"`
	PhraseID              string     `json:"phrase_id"`
	Name                  string     `json:"name"`
	Description           string     `json:"description,omitempty"`
	UserInputStyles       string     `json:"user_input_styles,omitempty"`
	SingerSkillLevel      string     `json:"singer_skill_level,omitempty"`
	SourceUploadObjectKey string     `json:"source_upload_object_key"`
	SourceExtension       string     `json:"source_extension"`
	SampleObjectKey       string     `json:"sample_object_key"`
	VerificationObjectKey string     `json:"verification_object_key"`
	VocalStartS           float64    `json:"vocal_start_s"`
	VocalEndS             float64    `json:"vocal_end_s"`
	StartedAt             time.Time  `json:"started_at"`
	Attempt               int        `json:"attempt"`
	DeadlineAt            time.Time  `json:"deadline_at"`
}

// VoicePendingUploadKey returns the temporary ObjectStore key holding the
// source recording bytes waiting to be uploaded to Suno.
func VoicePendingUploadKey(taskID uuid.UUID, ext string) string {
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	if ext == "" {
		ext = "wav"
	}
	return "voices/pending/" + taskID.String() + "/upload." + ext
}

// VoicePendingSampleKey returns the temporary ObjectStore key holding the
// 44.1 kHz WAV sample slice of a source recording before Suno assigns its ID.
func VoicePendingSampleKey(taskID uuid.UUID) string {
	return "voices/pending/" + taskID.String() + "/sample.wav"
}

// VoicePendingVerificationKey returns the temporary ObjectStore key holding
// the 44.1 kHz WAV verification phrase recording waiting to be uploaded.
func VoicePendingVerificationKey(taskID uuid.UUID) string {
	return "voices/pending/" + taskID.String() + "/verification.wav"
}

// What a rebuild is for (SunoVoiceBindPayload.Kind).
const (
	// VoiceBindFill tops an active voice's copies in a group up to
	// SunoTuning.VoiceInstancesPerGroup, one copy a task.
	VoiceBindFill = "fill"
	// VoiceBindNeed gives a group the copy a waiting generation needs: one
	// on an account of the group serving the model asked for.
	VoiceBindNeed = "need"
	// VoiceBindExtra adds a copy while every copy in the group is cooling
	// down for longer than a submission can wait, up to twice the copies.
	VoiceBindExtra = "extra"
)

// SunoVoiceBindPayload asks for one rebuild of a voice. Accounts that hold a
// ready instance of the voice are never chosen.
type SunoVoiceBindPayload struct {
	VoiceID uuid.UUID `json:"voice_id"`
	// GroupID restricts the accounts to those of the client key's group.
	GroupID *uuid.UUID `json:"group_id,omitempty"`
	Kind    string     `json:"kind"`
	// Step tells apart the rebuilds a fill queues one after another.
	Step       int       `json:"step,omitempty"`
	DeadlineAt time.Time `json:"deadline_at"`
	// RequiredModel (Studio MV) and Model (the /v0/ alias asked for) limit
	// the rebuild to accounts that serve the model a generation needs.
	RequiredModel string `json:"required_model,omitempty"`
	Model         string `json:"model,omitempty"`
}

// What happened to an account that makes its voices looked at
// (SunoVoiceAccountCheckPayload.Kind).
const (
	// VoiceAccountDeleted: the account was deleted.
	VoiceAccountDeleted = "deleted"
	// VoiceAccountUnusable: the account went into error, was disabled, ran
	// out of credits or cools down for longer than a submission waits.
	VoiceAccountUnusable = "unusable"
	// VoiceAccountRegrouped: the account left a group.
	VoiceAccountRegrouped = "regrouped"
	// VoiceAccountReimported: the account's session was replaced, maybe by
	// another Suno user's: its personas are checked with Suno.
	VoiceAccountReimported = "reimported"
)

// SunoVoiceAccountCheckPayload asks to look at the voices on one account.
type SunoVoiceAccountCheckPayload struct {
	AccountID uuid.UUID `json:"account_id"`
	Kind      string    `json:"kind"`
	// Groups are the key groups whose copies may have dropped (nil names
	// keys without a group).
	Groups []*uuid.UUID `json:"groups"`
	// Bucket tells apart checks of one account in different periods.
	Bucket int64 `json:"bucket"`
}

// SunoVoiceQueue queues voice tasks.
type SunoVoiceQueue interface {
	// EnqueueVoiceCreate queues asynchronous two-recording upload, verification,
	// and voice persona creation.
	EnqueueVoiceCreate(ctx context.Context, p SunoVoiceCreatePayload, delay time.Duration) error
	// EnqueueVoiceFromAudio queues asynchronous vocal extraction & voice creation from a clip.
	EnqueueVoiceFromAudio(ctx context.Context, p SunoVoiceFromAudioPayload, delay time.Duration) error
	// EnqueueVoiceBind queues a rebuild; a queued or running rebuild of the
	// same voice, group, kind, model and cycle makes it a no-op.
	EnqueueVoiceBind(ctx context.Context, p SunoVoiceBindPayload, delay time.Duration) error
	// EnqueueVoiceAccountCheck queues a look at an account's voices; one
	// queued for the same account, kind and bucket makes it a no-op.
	EnqueueVoiceAccountCheck(ctx context.Context, p SunoVoiceAccountCheckPayload) error
}

// SunoClipVocalRequest extracts dry vocals from a completed Suno clip via
// POST /api/clip/{clip_id}/vox-stem and polls GET /api/processed_clip/{id}.
type SunoClipVocalRequest struct {
	ClipID            string
	VocalStartS       float64
	VocalEndS         float64
	WaitForProcessing time.Duration
	RefreshToken      func(ctx context.Context, force bool) (string, error)
}

// SunoCreateClipVoiceRequest creates a vox persona directly from a clip's
// extracted vocals (persona_type="vox", source="library_song", is_voice_recording=false).
type SunoCreateClipVoiceRequest struct {
	RootClipID      string
	VoxAudioID      string
	Name            string
	Description     string
	UserInputStyles string
	VocalStartS     float64
	VocalEndS       float64
}

// SunoVoiceClient is implemented by drivers that can enrol voice personas on
// one upstream account. It is reached by type assertion, as
// SunoClipMediaFetcher is.
type SunoVoiceClient interface {
	// ListVoicePersonas returns the account's personas and how many voice
	// personas it may hold.
	ListVoicePersonas(ctx context.Context, in SunoUpstreamRequest) (*SunoPersonaList, error)
	GetVoicePersona(ctx context.Context, in SunoUpstreamRequest, personaID string) (*SunoPersona, error)
	// TrashVoicePersona moves a persona to Suno's trash, which frees its
	// voice slot at once, or with undo brings it back (0 credits either way;
	// live-verified 2026-12-02). A trashed persona reads as 404. It returns
	// the persona as Suno now has it, or nil when Suno's answer was not one.
	TrashVoicePersona(ctx context.Context, in SunoUpstreamRequest, personaID string, undo bool) (*SunoPersona, error)
	// GetVoiceVerificationPhrase returns the short-lived phrase a customer
	// reads aloud to verify a recording.
	GetVoiceVerificationPhrase(ctx context.Context, in SunoUpstreamRequest, language string) (*SunoVoicePhrase, error)
	// UploadVoiceRecording uploads a PCM WAV as a voice recording and
	// waits up to req.WaitForProcessing for Suno to process it.
	UploadVoiceRecording(ctx context.Context, in SunoUpstreamRequest, req SunoVoiceRecordingUpload) (*SunoProcessedVoice, error)
	// ExtractClipVocal extracts dry vocals from a completed clip via
	// POST /api/clip/{id}/vox-stem and waits up to req.WaitForProcessing.
	ExtractClipVocal(ctx context.Context, in SunoUpstreamRequest, req SunoClipVocalRequest) (*SunoProcessedVoice, error)
	// SubmitVoiceVerification starts the speaker match and waits up to
	// req.WaitForResult for its answer.
	SubmitVoiceVerification(ctx context.Context, in SunoUpstreamRequest, req SunoVoiceVerificationRequest) (*SunoVoiceVerificationResult, error)
	GetVoiceVerification(ctx context.Context, in SunoUpstreamRequest, verificationID string) (*SunoVoiceVerificationResult, error)
	CreateVoicePersona(ctx context.Context, in SunoUpstreamRequest, req SunoCreatePersonaRequest) (*SunoPersona, error)
	// CreateClipVoicePersona creates a vox persona from an extracted clip vocal
	// without speaker verification (persona_type="vox", source="library_song").
	CreateClipVoicePersona(ctx context.Context, in SunoUpstreamRequest, req SunoCreateClipVoiceRequest) (*SunoPersona, error)
}

// SunoPersona is a voice persona on one upstream account.
type SunoPersona struct {
	ID          string
	Name        string
	Description string
	PersonaType string
	Source      string
	RootClipID  string
	VocalClipID string
	VocalStartS float64
	VocalEndS   float64
	ImageURL    string
	IsPublic    bool
	IsOwned     bool
	IsTrashed   bool
	IsHidden    bool
}

// SunoPersonaList is the account's personas.
type SunoPersonaList struct {
	Personas          []SunoPersona
	VoicePersonaCount int
	MaxVoicePersonas  int
}

// SlotsFull reports that the account cannot hold another voice persona.
func (p *SunoPersonaList) SlotsFull() bool {
	return p != nil && p.MaxVoicePersonas > 0 && p.VoicePersonaCount >= p.MaxVoicePersonas
}

// SunoVoicePhrase is the text a customer reads aloud.
type SunoVoicePhrase struct {
	PhraseID   string
	PhraseText string
}

// SunoVoiceRecordingUpload is one recording to process.
type SunoVoiceRecordingUpload struct {
	// Audio holds the recording bytes to upload. Verification recordings and
	// rebuild samples are 44.1 kHz mono 16-bit PCM WAV; client-uploaded source
	// recordings are forwarded verbatim without transcoding.
	Audio []byte
	// Extension is the audio file extension reported to Suno (e.g. "wav", "mp3").
	// Empty defaults to "wav".
	Extension string
	// Filename is reported to Suno, e.g. "verification-<ms>.wav".
	Filename string
	// VocalStartS and VocalEndS bound the part of a source recording to use.
	VocalStartS float64
	VocalEndS   float64
	// Verification marks a recording of the verification phrase, which is
	// processed differently from a source recording.
	Verification      bool
	WaitForProcessing time.Duration
	// RefreshToken, when set, supplies a fresh access token during long-running
	// upload/poll loops whose duration can exceed Clerk's ~60s JWT lifetime.
	RefreshToken func(ctx context.Context, force bool) (string, error)
}

// SunoProcessedVoice is Suno's processed recording.
type SunoProcessedVoice struct {
	ID               string
	Status           string
	VoiceRecordingID string
	SourceClipID     string
	VocalAudioURL    string
	VocalStartS      float64
	VocalEndS        float64
}

// Ready reports a processed recording.
func (c *SunoProcessedVoice) Ready() bool {
	return c != nil && (c.Status == "complete" || c.Status == "completed" || c.Status == "ready" || c.Status == "success")
}

// Failed reports a recording Suno could not process.
func (c *SunoProcessedVoice) Failed() bool {
	return c != nil && (c.Status == "error" || c.Status == "failed" || c.Status == "rejected")
}

// SunoVoiceVerificationRequest is a speaker match to run.
type SunoVoiceVerificationRequest struct {
	VoiceRecordingID        string
	VerificationRecordingID string
	PhraseID                string
	WaitForResult           time.Duration
	// RefreshToken, when set, supplies a fresh access token during verification
	// polling whose duration can exceed Clerk's ~60s JWT lifetime.
	RefreshToken func(ctx context.Context, force bool) (string, error)
}

// SunoVoiceVerificationResult is Suno's answer to a speaker match.
type SunoVoiceVerificationResult struct {
	ID                      string
	Status                  string
	RejectionReason         string
	VoiceRecordingID        string
	VerificationRecordingID string
	VerificationPromptText  string
}

// Approved and Rejected report a match Suno has decided.
func (v *SunoVoiceVerificationResult) Approved() bool {
	return v != nil && v.Status == "approved"
}

func (v *SunoVoiceVerificationResult) Rejected() bool {
	return v != nil && (v.Status == "rejected" || v.Status == "failed" || v.Status == "error")
}

// SunoUpstreamStatus, SunoUpstreamCode and SunoUpstreamMessage return the
// matching field of the SunoUpstreamError in err, or a zero value when err
// is something else.
func SunoUpstreamStatus(err error) int {
	var ue *SunoUpstreamError
	if errors.As(err, &ue) {
		return ue.StatusCode
	}
	return 0
}

func SunoUpstreamCode(err error) string {
	var ue *SunoUpstreamError
	if errors.As(err, &ue) {
		return ue.Code
	}
	return ""
}

func SunoUpstreamMessage(err error) string {
	var ue *SunoUpstreamError
	if errors.As(err, &ue) {
		return ue.Message
	}
	return ""
}

// SunoCreatePersonaRequest creates a persona from a verified recording. The
// field names are Suno's.
type SunoCreatePersonaRequest struct {
	Name             string
	Description      string
	ImageS3ID        string
	IsPublic         bool
	PersonaType      string
	VoxAudioID       string
	VocalStartS      float64
	VocalEndS        float64
	UserInputStyles  string
	Source           string
	SingerSkillLevel string
	IsVoiceRecording bool
	VoiceRecordingID string
	VerificationID   string
}
