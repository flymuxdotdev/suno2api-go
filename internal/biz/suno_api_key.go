package biz

import (
	"context"
	"strings"
	"time"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const sunoAPIKeyPrefix = "sk-suno-"

var (
	ErrSunoAPIKeyNotFound = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_API_KEY_NOT_FOUND.String(), "Client API key not found")
)

// SunoAPIKey is a client API key issued to call the /v0/ gateway. The
// gateway charges nobody: its counters are statistics and limit nothing.
type SunoAPIKey struct {
	ID              uuid.UUID
	Name            string
	Description     string
	MaskedKey       string
	Disabled        bool
	GroupID         *uuid.UUID
	GroupName       string
	TotalCalls      int64
	SuccessfulCalls int64
	Songs           int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastUsedAt      *time.Time
}

// SunoAPIKeyInput is the editable payload for creating or updating a key.
type SunoAPIKeyInput struct {
	Name        string
	Description string
	GroupID     *uuid.UUID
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
	// RecordUsage counts one call, whether it succeeded and the songs it
	// made, and stamps the key's last use.
	RecordUsage(ctx context.Context, id uuid.UUID, success bool, songs int64, at time.Time) error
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
	return SunoAPIKeyInput{
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		GroupID:     in.GroupID,
	}, nil
}

func generateAPIKey() (raw, hash, masked string) {
	raw = sunoAPIKeyPrefix + secure.NewToken()
	hash = secure.HashToken(raw)
	masked = sunoAPIKeyPrefix + "…" + raw[len(raw)-4:]
	return raw, hash, masked
}
