package biz

import (
	"context"
	"strings"
	"time"

	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const (
	SunoKeyBillingCredits = "credits"
	SunoKeyBillingCalls   = "calls"

	sunoAPIKeyPrefix = "sk-suno-"
)

var (
	ErrSunoAPIKeyNotFound = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_API_KEY_NOT_FOUND.String(), "Client API key not found")
)

// SunoAPIKey is a client API key issued to call the /v0/ gateway.
type SunoAPIKey struct {
	ID              uuid.UUID
	Name            string
	Description     string
	MaskedKey       string
	Disabled        bool
	GroupID         *uuid.UUID
	GroupName       string
	BillingMode     string
	CreditLimit     *int64
	CallLimit       *int64
	TotalCalls      int64
	SuccessfulCalls int64
	Songs           int64
	Credits         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastUsedAt      *time.Time
}

// SunoAPIKeyInput is the editable payload for creating or updating a key.
type SunoAPIKeyInput struct {
	Name        string
	Description string
	GroupID     *uuid.UUID
	BillingMode string
	CreditLimit *int64
	CallLimit   *int64
}

// IssuedSunoAPIKey is returned once when a key is created or rotated.
type IssuedSunoAPIKey struct {
	ID   uuid.UUID
	Name string
	Key  string
}

// SunoAPIKeyRepo persists client API keys in Postgres.
type SunoAPIKeyRepo interface {
	List(ctx context.Context) ([]*SunoAPIKey, error)
	Get(ctx context.Context, id uuid.UUID) (*SunoAPIKey, error)
	GetByHash(ctx context.Context, keyHash string) (*SunoAPIKey, error)
	Create(ctx context.Context, in SunoAPIKeyInput, keyHash, maskedKey string) (*SunoAPIKey, error)
	Update(ctx context.Context, id uuid.UUID, in SunoAPIKeyInput) (*SunoAPIKey, error)
	Rotate(ctx context.Context, id uuid.UUID, keyHash, maskedKey string) (*SunoAPIKey, error)
	SetDisabled(ctx context.Context, ids []uuid.UUID, disabled bool) (int, error)
	ResetStats(ctx context.Context, ids []uuid.UUID) (int, error)
	RecordUsage(ctx context.Context, id uuid.UUID, success bool, songs, credits int64, at time.Time) error
	// ReserveQuota atomically reserves quota for a single request under a row
	// lock. Returns (false, nil) when the key is disabled or the reservation
	// would exceed its configured call/credit limit.
	ReserveQuota(ctx context.Context, id uuid.UUID, credits int64, at time.Time) (bool, error)
	// AdjustUsage atomically adjusts usage counters (for settling or refunding
	// a prior reservation or confirmed upstream failure). Counters clamp at 0.
	AdjustUsage(ctx context.Context, id uuid.UUID, deltaTotalCalls, deltaSuccessCalls, deltaSongs, deltaCredits int64, at time.Time) error
	Delete(ctx context.Context, ids []uuid.UUID) (int, error)
}

// SunoAPIKeyUsecase manages client API keys and authenticates /v0/ Bearer keys.
type SunoAPIKeyUsecase struct {
	repo SunoAPIKeyRepo
}

// NewSunoAPIKeyUsecase creates a SunoAPIKeyUsecase.
func NewSunoAPIKeyUsecase(repo SunoAPIKeyRepo) *SunoAPIKeyUsecase {
	return &SunoAPIKeyUsecase{repo: repo}
}

func (uc *SunoAPIKeyUsecase) List(ctx context.Context) ([]*SunoAPIKey, error) {
	if _, err := Require(ctx, PermAPIKeyRead); err != nil {
		return nil, err
	}
	return uc.repo.List(ctx)
}

func (uc *SunoAPIKeyUsecase) Create(ctx context.Context, in SunoAPIKeyInput) (*IssuedSunoAPIKey, error) {
	if _, err := Require(ctx, PermAPIKeyCreate); err != nil {
		return nil, err
	}
	clean, err := sanitizeSunoAPIKeyInput(in)
	if err != nil {
		return nil, err
	}
	raw, hash, masked := generateAPIKey()
	created, err := uc.repo.Create(ctx, clean, hash, masked)
	if err != nil {
		return nil, err
	}
	return &IssuedSunoAPIKey{
		ID:   created.ID,
		Name: created.Name,
		Key:  raw,
	}, nil
}

func (uc *SunoAPIKeyUsecase) Update(ctx context.Context, id uuid.UUID, in SunoAPIKeyInput) (*SunoAPIKey, error) {
	if _, err := Require(ctx, PermAPIKeyUpdate); err != nil {
		return nil, err
	}
	clean, err := sanitizeSunoAPIKeyInput(in)
	if err != nil {
		return nil, err
	}
	return uc.repo.Update(ctx, id, clean)
}

func (uc *SunoAPIKeyUsecase) Rotate(ctx context.Context, id uuid.UUID) (*IssuedSunoAPIKey, error) {
	if _, err := Require(ctx, PermAPIKeyUpdate); err != nil {
		return nil, err
	}
	raw, hash, masked := generateAPIKey()
	updated, err := uc.repo.Rotate(ctx, id, hash, masked)
	if err != nil {
		return nil, err
	}
	return &IssuedSunoAPIKey{
		ID:   updated.ID,
		Name: updated.Name,
		Key:  raw,
	}, nil
}

func (uc *SunoAPIKeyUsecase) RunAction(ctx context.Context, action string, ids []uuid.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, Invalid("ids must not be empty")
	}
	perm := PermAPIKeyUpdate
	if action == "delete" {
		perm = PermAPIKeyDelete
	}
	if _, err := Require(ctx, perm); err != nil {
		return 0, err
	}
	switch action {
	case "enable":
		return uc.repo.SetDisabled(ctx, ids, false)
	case "disable":
		return uc.repo.SetDisabled(ctx, ids, true)
	case "resetStats":
		return uc.repo.ResetStats(ctx, ids)
	case "delete":
		return uc.repo.Delete(ctx, ids)
	default:
		return 0, Invalid("unknown action")
	}
}

// AuthenticateKey resolves a plaintext Bearer API key for the /v0/ gateway.
// Returns nil, nil for unknown or disabled keys.
func (uc *SunoAPIKeyUsecase) AuthenticateKey(ctx context.Context, rawKey string) (*SunoAPIKey, error) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" {
		return nil, nil
	}
	k, err := uc.repo.GetByHash(ctx, secure.HashToken(rawKey))
	if err != nil {
		if err == ErrSunoAPIKeyNotFound {
			return nil, nil
		}
		return nil, err
	}
	if k.Disabled {
		return nil, nil
	}
	return k, nil
}

func sanitizeSunoAPIKeyInput(in SunoAPIKeyInput) (SunoAPIKeyInput, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return SunoAPIKeyInput{}, Invalid("name is required")
	}
	if len(name) > 100 {
		return SunoAPIKeyInput{}, Invalid("name is too long")
	}
	mode := strings.TrimSpace(in.BillingMode)
	if mode == "" {
		mode = SunoKeyBillingCredits
	}
	if mode != SunoKeyBillingCredits && mode != SunoKeyBillingCalls {
		return SunoAPIKeyInput{}, Invalid("billing_mode must be credits or calls")
	}
	var creditLimit, callLimit *int64
	if mode == SunoKeyBillingCredits {
		if in.CreditLimit != nil {
			if *in.CreditLimit < 0 {
				return SunoAPIKeyInput{}, Invalid("limit must be non-negative")
			}
			v := *in.CreditLimit
			creditLimit = &v
		}
	} else {
		if in.CallLimit != nil {
			if *in.CallLimit < 0 {
				return SunoAPIKeyInput{}, Invalid("limit must be non-negative")
			}
			v := *in.CallLimit
			callLimit = &v
		}
	}
	return SunoAPIKeyInput{
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		GroupID:     in.GroupID,
		BillingMode: mode,
		CreditLimit: creditLimit,
		CallLimit:   callLimit,
	}, nil
}

func generateAPIKey() (raw, hash, masked string) {
	raw = sunoAPIKeyPrefix + secure.NewToken()
	hash = secure.HashToken(raw)
	masked = sunoAPIKeyPrefix + "…" + raw[len(raw)-4:]
	return raw, hash, masked
}
