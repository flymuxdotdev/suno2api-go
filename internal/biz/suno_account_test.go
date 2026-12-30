package biz

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memSunoAccountRepo struct {
	mu                sync.Mutex
	accounts          map[uuid.UUID]*SunoAccount
	updateTokensCalls int
	listErr           error // makes List fail, as an unreachable database would
}

func newMemSunoAccountRepo() *memSunoAccountRepo {
	return &memSunoAccountRepo{accounts: map[uuid.UUID]*SunoAccount{}}
}

func cloneSunoAccount(a *SunoAccount) *SunoAccount {
	if a == nil {
		return nil
	}
	cp := *a
	if a.TokenExpiresAt != nil {
		t := *a.TokenExpiresAt
		cp.TokenExpiresAt = &t
	}
	if a.CooldownUntil != nil {
		t := *a.CooldownUntil
		cp.CooldownUntil = &t
	}
	if len(a.Models) > 0 {
		cp.Models = append([]SunoAccountModel(nil), a.Models...)
	}
	return &cp
}

func (r *memSunoAccountRepo) List(_ context.Context) ([]*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listErr != nil {
		return nil, r.listErr
	}
	out := make([]*SunoAccount, 0, len(r.accounts))
	for _, a := range r.accounts {
		out = append(out, cloneSunoAccount(a))
	}
	return out, nil
}

func (r *memSunoAccountRepo) Get(_ context.Context, id uuid.UUID) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) Create(_ context.Context, a *SunoAccount) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := cloneSunoAccount(a)
	if cp.ID == uuid.Nil {
		cp.ID = uuid.Must(uuid.NewV7())
	}
	cp.CreatedAt = time.Now()
	cp.UpdatedAt = cp.CreatedAt
	r.accounts[cp.ID] = cp
	return cloneSunoAccount(cp), nil
}

func (r *memSunoAccountRepo) Update(_ context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	if in.ExpectedBaseURL != nil && a.BaseURL != *in.ExpectedBaseURL {
		return nil, ErrSunoAccountConflict
	}
	a.Name = in.Name
	a.Note = in.Note
	a.Priority = in.Priority
	a.Weight = in.Weight
	if in.MaxConcurrency != nil {
		a.MaxConcurrency = *in.MaxConcurrency
	}
	if in.Tier != "" {
		a.Tier = in.Tier
	}
	if in.BaseURL != "" {
		a.BaseURL = in.BaseURL
	}
	if in.CredentialsEncrypted != nil {
		a.CredentialsEncrypted = *in.CredentialsEncrypted
	}
	a.GroupID = in.GroupID
	a.ProxyID = in.ProxyID
	a.Models = append([]SunoAccountModel(nil), in.Models...)
	if len(in.ModelMapping) > 0 {
		a.ModelMapping = make(map[string]string, len(in.ModelMapping))
		for k, v := range in.ModelMapping {
			a.ModelMapping[k] = v
		}
	} else {
		a.ModelMapping = nil
	}
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) UpdateTokens(_ context.Context, id uuid.UUID, upd SunoAccountTokenUpdate) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateTokensCalls++
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	if upd.ExpectedBaseURL != nil && a.BaseURL != *upd.ExpectedBaseURL {
		return nil, ErrSunoAccountConflict
	}
	a.UpdatedAt = time.Now()
	if upd.BaseURL != nil {
		a.BaseURL = *upd.BaseURL
	}
	r.applyTokenUpdate(a, upd)
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) applyTokenUpdate(a *SunoAccount, upd SunoAccountTokenUpdate) {
	a.CredentialsEncrypted = upd.CredentialsEncrypted
	if upd.TokenExpiresAt != nil {
		t := *upd.TokenExpiresAt
		a.TokenExpiresAt = &t
	}
	if upd.Tier != nil {
		a.Tier = *upd.Tier
	}
	if upd.PlanID != nil {
		a.PlanID = *upd.PlanID
	}
	if upd.Status != nil {
		a.Status = *upd.Status
	}
	if upd.StatusMessage != nil {
		a.StatusMessage = *upd.StatusMessage
	}
	if upd.RefreshFailureCount != nil {
		a.RefreshFailureCount = *upd.RefreshFailureCount
	}
}

func (r *memSunoAccountRepo) RecoverTokens(_ context.Context, id uuid.UUID, upd SunoAccountTokenUpdate, expectedSealed string) (bool, *SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return false, nil, ErrSunoAccountNotFound
	}
	if a.CredentialsEncrypted != expectedSealed || a.Status == SunoAccountStatusDisabled {
		return false, nil, nil
	}
	if a.Status == SunoAccountStatusError {
		a.Status = SunoAccountStatusActive
	}
	r.applyTokenUpdate(a, upd)
	a.UpdatedAt = time.Now()
	return true, cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) UpdateProfile(_ context.Context, id uuid.UUID, tier, planID string) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	a.Tier = tier
	a.PlanID = planID
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) UpdateModels(_ context.Context, id uuid.UUID, models []SunoAccountModel) (*SunoAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrSunoAccountNotFound
	}
	a.Models = append([]SunoAccountModel(nil), models...)
	return cloneSunoAccount(a), nil
}

func (r *memSunoAccountRepo) SetStatus(_ context.Context, id uuid.UUID, status, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.Status = status
	a.StatusMessage = message
	return nil
}

func (r *memSunoAccountRepo) MarkError(_ context.Context, id uuid.UUID, message string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return false, ErrSunoAccountNotFound
	}
	if a.Status != SunoAccountStatusActive {
		return false, nil
	}
	a.Status = SunoAccountStatusError
	a.StatusMessage = message
	a.UpdatedAt = time.Now()
	return true, nil
}

func (r *memSunoAccountRepo) SetCooldown(_ context.Context, id uuid.UUID, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	if a.CooldownUntil != nil && !a.CooldownUntil.Before(until) {
		return nil
	}
	u := until
	a.CooldownUntil = &u
	a.CooldownReason = reason
	return nil
}

func (r *memSunoAccountRepo) ClearCooldown(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.CooldownUntil = nil
	a.CooldownReason = ""
	return nil
}

func (r *memSunoAccountRepo) ClearCooldownIfReason(_ context.Context, id uuid.UUID, reasons ...string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return false, ErrSunoAccountNotFound
	}
	if a.CooldownUntil == nil {
		return false, nil
	}
	for _, reason := range reasons {
		if a.CooldownReason == reason {
			a.CooldownUntil = nil
			a.CooldownReason = ""
			return true, nil
		}
	}
	return false, nil
}

func (r *memSunoAccountRepo) RecordCallResult(_ context.Context, id uuid.UUID, success bool, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	t := at
	a.LastUsedAt = &t
	if success {
		a.SuccessCount++
	} else {
		a.FailureCount++
	}
	return nil
}

func (r *memSunoAccountRepo) ResetSuccess(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.SuccessCount = 0
	return nil
}

func (r *memSunoAccountRepo) ResetFailures(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	a.FailureCount = 0
	a.RefreshFailureCount = 0
	return nil
}

func (r *memSunoAccountRepo) RecordRefreshFailure(_ context.Context, id uuid.UUID, markError bool, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrSunoAccountNotFound
	}
	// Note: production data/suno_account.go guards the whole update with
	// StatusNEQ(disabled); this in-memory test double keeps incrementing
	// RefreshFailureCount for suno_gateway_failure_test.go while leaving
	// disabled status and existing error status_message untouched.
	a.RefreshFailureCount++
	if a.Status == SunoAccountStatusActive && message != "" {
		a.StatusMessage = message
	}
	if markError && a.Status == SunoAccountStatusActive {
		a.Status = SunoAccountStatusError
		a.StatusMessage = message
	}
	return nil
}

func (r *memSunoAccountRepo) Reorder(_ context.Context, ids []uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, id := range ids {
		if a, ok := r.accounts[id]; ok {
			a.Position = i
		}
	}
	return nil
}

func (r *memSunoAccountRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[id]; !ok {
		return ErrSunoAccountNotFound
	}
	delete(r.accounts, id)
	return nil
}

type memOAuthJWT struct {
	jwt string
	exp time.Time
}

type memSunoStateRepo struct {
	mu                sync.Mutex
	billing           map[uuid.UUID]*SunoAccountCachedBilling
	jwts              map[uuid.UUID]memOAuthJWT
	authFail          map[uuid.UUID]int
	unsupported       map[uuid.UUID]map[string]bool
	unsupportedModels map[uuid.UUID]map[string]bool
	billingHeal       map[uuid.UUID]time.Time
	migrateLocks      map[string]string
	refreshLock       map[uuid.UUID]string
	wavCooldown       map[uuid.UUID]string
	wavErr            map[string]*SunoWAVExportError
	mp3Err            map[string]*SunoWAVExportError
	wavLossless       map[string]bool
	// lockErr makes taking the refresh lock fail, as a cache that cannot
	// be reached would.
	lockErr error
	// slotErr makes AcquireAccountSlot fail, for testing fail-open behaviour.
	slotErr      error
	slots        map[uuid.UUID]map[string]time.Time
	accWaits     map[uuid.UUID]map[string]time.Time
	poolWaits    map[string]map[string]time.Time
	submitClaims map[uuid.UUID]memSubmitClaim
}

type memSubmitClaim struct {
	owner string
	exp   time.Time
}

func newMemSunoStateRepo() *memSunoStateRepo {
	return &memSunoStateRepo{
		billing:           map[uuid.UUID]*SunoAccountCachedBilling{},
		jwts:              map[uuid.UUID]memOAuthJWT{},
		authFail:          map[uuid.UUID]int{},
		unsupported:       map[uuid.UUID]map[string]bool{},
		unsupportedModels: map[uuid.UUID]map[string]bool{},
		refreshLock:       map[uuid.UUID]string{},
		wavCooldown:       map[uuid.UUID]string{},
		slots:             map[uuid.UUID]map[string]time.Time{},
		accWaits:          map[uuid.UUID]map[string]time.Time{},
		poolWaits:         map[string]map[string]time.Time{},
		submitClaims:      map[uuid.UUID]memSubmitClaim{},
	}
}

func (s *memSunoStateRepo) GetBillingCache(_ context.Context, id uuid.UUID) (*SunoAccountCachedBilling, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.billing[id], nil
}

func (s *memSunoStateRepo) GetBillingCaches(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]*SunoAccountCachedBilling, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[uuid.UUID]*SunoAccountCachedBilling{}
	for _, id := range ids {
		if b := s.billing[id]; b != nil {
			out[id] = b
		}
	}
	return out, nil
}

func (s *memSunoStateRepo) CountAuthFailure(_ context.Context, id uuid.UUID, _ time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authFail[id]++
	return s.authFail[id], nil
}

func (s *memSunoStateRepo) ClearAuthFailure(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.authFail, id)
	return nil
}

func (s *memSunoStateRepo) MarkOperationUnsupported(_ context.Context, id uuid.UUID, operation string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsupported[id] == nil {
		s.unsupported[id] = map[string]bool{}
	}
	s.unsupported[id][operation] = true
	return nil
}

func (s *memSunoStateRepo) UnsupportedOperations(_ context.Context, id uuid.UUID) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.unsupported[id]))
	for op := range s.unsupported[id] {
		out = append(out, op)
	}
	return out, nil
}

func (s *memSunoStateRepo) ClearUnsupportedOperations(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.unsupported, id)
	return nil
}

func (s *memSunoStateRepo) MarkModelUnsupported(_ context.Context, id uuid.UUID, studioModel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsupportedModels[id] == nil {
		s.unsupportedModels[id] = map[string]bool{}
	}
	s.unsupportedModels[id][studioModel] = true
	return nil
}

func (s *memSunoStateRepo) UnsupportedModels(_ context.Context, id uuid.UUID) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.unsupportedModels[id]))
	for m := range s.unsupportedModels[id] {
		out = append(out, m)
	}
	return out, nil
}

func (s *memSunoStateRepo) ClearUnsupportedModels(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.unsupportedModels, id)
	return nil
}

func (s *memSunoStateRepo) TryAcquireBillingHealThrottle(_ context.Context, id uuid.UUID, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.billingHeal == nil {
		s.billingHeal = map[uuid.UUID]time.Time{}
	}
	now := time.Now()
	if exp, ok := s.billingHeal[id]; ok && now.Before(exp) {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	s.billingHeal[id] = now.Add(ttl)
	return true, nil
}

func (s *memSunoStateRepo) AcquireClipMigrateLock(_ context.Context, sourceClipID string, _ time.Duration) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.migrateLocks == nil {
		s.migrateLocks = map[string]string{}
	}
	if _, held := s.migrateLocks[sourceClipID]; held {
		return "", nil
	}
	tok := uuid.NewString()
	s.migrateLocks[sourceClipID] = tok
	return tok, nil
}

func (s *memSunoStateRepo) ReleaseClipMigrateLock(_ context.Context, sourceClipID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.migrateLocks[sourceClipID] == token {
		delete(s.migrateLocks, sourceClipID)
	}
	return nil
}

func (s *memSunoStateRepo) SetBillingCache(_ context.Context, id uuid.UUID, b *SunoAccountCachedBilling, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.billing[id] = b
	return nil
}

func (s *memSunoStateRepo) DeleteBillingCache(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.billing, id)
	return nil
}

func (s *memSunoStateRepo) GetOAuthJWT(_ context.Context, id uuid.UUID) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.jwts[id]
	if !ok {
		return "", time.Time{}, nil
	}
	return v.jwt, v.exp, nil
}

func (s *memSunoStateRepo) SetOAuthJWT(_ context.Context, id uuid.UUID, jwt string, expiresAt time.Time, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jwts[id] = memOAuthJWT{jwt: jwt, exp: expiresAt}
	return nil
}

func (s *memSunoStateRepo) AcquireRefreshLock(_ context.Context, id uuid.UUID, _ time.Duration) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		return "", s.lockErr
	}
	if s.refreshLock[id] != "" {
		return "", nil
	}
	token := uuid.NewString()
	s.refreshLock[id] = token
	return token, nil
}

func (s *memSunoStateRepo) ReleaseRefreshLock(_ context.Context, id uuid.UUID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLock[id] == token {
		delete(s.refreshLock, id)
	}
	return nil
}

func (s *memSunoStateRepo) SetWAVDownloadCooldown(_ context.Context, id uuid.UUID, _ time.Duration, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wavCooldown == nil {
		s.wavCooldown = map[uuid.UUID]string{}
	}
	if reason == "" {
		reason = "wav_unavailable"
	}
	s.wavCooldown[id] = reason
	return nil
}

func (s *memSunoStateRepo) IsWAVDownloadCooledDown(_ context.Context, id uuid.UUID) (bool, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.wavCooldown[id]
	return ok, r, nil
}

func (s *memSunoStateRepo) MarkWAVLosslessUnavailable(_ context.Context, clipID string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wavLossless == nil {
		s.wavLossless = map[string]bool{}
	}
	s.wavLossless[clipID] = true
	return nil
}

func (s *memSunoStateRepo) IsWAVLosslessUnavailable(_ context.Context, clipID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wavLossless[clipID], nil
}

func (s *memSunoStateRepo) SetWAVExportError(_ context.Context, key string, state *SunoWAVExportError, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wavErr == nil {
		s.wavErr = map[string]*SunoWAVExportError{}
	}
	if state == nil {
		delete(s.wavErr, key)
		return nil
	}
	cp := *state
	s.wavErr[key] = &cp
	return nil
}

func (s *memSunoStateRepo) TakeWAVExportError(_ context.Context, key string) (*SunoWAVExportError, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.wavErr[key]
	if !ok {
		return nil, nil
	}
	delete(s.wavErr, key)
	cp := *st
	return &cp, nil
}

func (s *memSunoStateRepo) SetMP3ExportError(_ context.Context, key string, state *SunoWAVExportError, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mp3Err == nil {
		s.mp3Err = map[string]*SunoWAVExportError{}
	}
	if state == nil {
		delete(s.mp3Err, key)
		return nil
	}
	cp := *state
	s.mp3Err[key] = &cp
	return nil
}

func (s *memSunoStateRepo) TakeMP3ExportError(_ context.Context, key string) (*SunoWAVExportError, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.mp3Err[key]
	if !ok {
		return nil, nil
	}
	delete(s.mp3Err, key)
	cp := *st
	return &cp, nil
}

func (s *memSunoStateRepo) DeleteOAuthJWT(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jwts, id)
	return nil
}

func pruneExpiredEntries(entries map[string]time.Time, now time.Time) {
	for k, exp := range entries {
		if !exp.After(now) {
			delete(entries, k)
		}
	}
}

func (s *memSunoStateRepo) AcquireAccountSlot(_ context.Context, accountID uuid.UUID, maxSlots int, taskID string, ttl time.Duration) (bool, error) {
	return s.acquireSlot(accountID, maxSlots, taskID, ttl, false)
}

func (s *memSunoStateRepo) AcquireOrResumeAccountSlot(_ context.Context, accountID uuid.UUID, maxSlots int, taskID string, ttl time.Duration) (bool, error) {
	return s.acquireSlot(accountID, maxSlots, taskID, ttl, true)
}

func (s *memSunoStateRepo) acquireSlot(accountID uuid.UUID, maxSlots int, taskID string, ttl time.Duration, allowResume bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slotErr != nil {
		return false, s.slotErr
	}
	if s.slots == nil {
		s.slots = map[uuid.UUID]map[string]time.Time{}
	}
	now := time.Now()
	entries := s.slots[accountID]
	if entries == nil {
		entries = map[string]time.Time{}
		s.slots[accountID] = entries
	}
	pruneExpiredEntries(entries, now)
	if existing, exists := entries[taskID]; exists {
		if !allowResume {
			return false, nil
		}
		if next := now.Add(ttl); next.After(existing) {
			entries[taskID] = next
		}
		return true, nil
	}
	if maxSlots > 0 && len(entries) >= maxSlots {
		return false, nil
	}
	entries[taskID] = now.Add(ttl)
	return true, nil
}

func (s *memSunoStateRepo) ReleaseAccountSlot(_ context.Context, accountID uuid.UUID, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entries := s.slots[accountID]; entries != nil {
		delete(entries, taskID)
	}
	return nil
}

func (s *memSunoStateRepo) GetAccountSlotCounts(_ context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slotErr != nil {
		return nil, s.slotErr
	}
	now := time.Now()
	out := make(map[uuid.UUID]int, len(accountIDs))
	for _, id := range accountIDs {
		entries := s.slots[id]
		n := 0
		for _, exp := range entries {
			if exp.After(now) {
				n++
			}
		}
		out[id] = n
	}
	return out, nil
}

func (s *memSunoStateRepo) ListAccountSlotMembers(_ context.Context, accountIDs []uuid.UUID, limit int) (map[uuid.UUID][]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slotErr != nil {
		return nil, s.slotErr
	}
	now := time.Now()
	out := make(map[uuid.UUID][]string, len(accountIDs))
	for _, id := range accountIDs {
		var members []string
		for m, exp := range s.slots[id] {
			if exp.After(now) {
				members = append(members, m)
				if limit > 0 && len(members) >= limit {
					break
				}
			}
		}
		if len(members) > 0 {
			out[id] = members
		}
	}
	return out, nil
}

func (s *memSunoStateRepo) EnterAccountWait(_ context.Context, accountID uuid.UUID, taskID string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accWaits == nil {
		s.accWaits = map[uuid.UUID]map[string]time.Time{}
	}
	now := time.Now()
	entries := s.accWaits[accountID]
	if entries == nil {
		entries = map[string]time.Time{}
		s.accWaits[accountID] = entries
	}
	pruneExpiredEntries(entries, now)
	entries[taskID] = now.Add(ttl)
	return nil
}

func (s *memSunoStateRepo) LeaveAccountWait(_ context.Context, accountID uuid.UUID, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entries := s.accWaits[accountID]; entries != nil {
		delete(entries, taskID)
	}
	return nil
}

func (s *memSunoStateRepo) GetAccountWaitCounts(_ context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := make(map[uuid.UUID]int, len(accountIDs))
	for _, id := range accountIDs {
		entries := s.accWaits[id]
		pruneExpiredEntries(entries, now)
		out[id] = len(entries)
	}
	return out, nil
}

func (s *memSunoStateRepo) EnterPoolWait(_ context.Context, poolKey, taskID string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.poolWaits == nil {
		s.poolWaits = map[string]map[string]time.Time{}
	}
	now := time.Now()
	entries := s.poolWaits[poolKey]
	if entries == nil {
		entries = map[string]time.Time{}
		s.poolWaits[poolKey] = entries
	}
	pruneExpiredEntries(entries, now)
	entries[taskID] = now.Add(ttl)
	return nil
}

func (s *memSunoStateRepo) LeavePoolWait(_ context.Context, poolKey, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entries := s.poolWaits[poolKey]; entries != nil {
		delete(entries, taskID)
	}
	return nil
}

func (s *memSunoStateRepo) GetPoolWaitCounts(_ context.Context, poolKeys []string) (map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := make(map[string]int, len(poolKeys))
	for _, k := range poolKeys {
		n := 0
		for _, exp := range s.poolWaits[k] {
			if exp.After(now) {
				n++
			}
		}
		out[k] = n
	}
	return out, nil
}

func (s *memSunoStateRepo) AcquireTaskSubmitClaim(_ context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.submitClaims == nil {
		s.submitClaims = map[uuid.UUID]memSubmitClaim{}
	}
	now := time.Now()
	if cur, ok := s.submitClaims[taskID]; ok && cur.exp.After(now) {
		return false, nil
	}
	s.submitClaims[taskID] = memSubmitClaim{owner: ownerToken, exp: now.Add(ttl)}
	return true, nil
}

func (s *memSunoStateRepo) RefreshTaskSubmitClaim(_ context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.submitClaims[taskID]; ok && cur.owner == ownerToken && cur.exp.After(time.Now()) {
		cur.exp = time.Now().Add(ttl)
		s.submitClaims[taskID] = cur
		return true, nil
	}
	return false, nil
}

func (s *memSunoStateRepo) ReleaseTaskSubmitClaim(_ context.Context, taskID uuid.UUID, ownerToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.submitClaims[taskID]; ok && cur.owner == ownerToken {
		delete(s.submitClaims, taskID)
	}
	return nil
}

type fakeSunoOAuthClient struct {
	refreshFn func(ctx context.Context, proxyChain ProxyChain, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error)
	billingFn func(ctx context.Context, proxyChain ProxyChain, accessToken string, accountID uuid.UUID) (*SunoOAuthBilling, error)
}

func (f *fakeSunoOAuthClient) RefreshSession(ctx context.Context, proxyChain ProxyChain, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error) {
	if f.refreshFn != nil {
		return f.refreshFn(ctx, proxyChain, refreshToken, sessionID, clerkVersion)
	}
	if sessionID == "" {
		sessionID = "sess_discovered_1"
	}
	return &SunoOAuthTokenSet{
		AccessToken:  "clerk_jwt_1",
		SessionID:    sessionID,
		ExpiresAt:    time.Now().Add(5 * time.Minute).UTC(),
		Email:        "artist@example.com",
		ClerkVersion: "5.117.0",
	}, nil
}

func (f *fakeSunoOAuthClient) GetBilling(ctx context.Context, proxyChain ProxyChain, accessToken string, accountID uuid.UUID) (*SunoOAuthBilling, error) {
	if f.billingFn != nil {
		return f.billingFn(ctx, proxyChain, accessToken, accountID)
	}
	return &SunoOAuthBilling{
		Tier: "premier",
		Billing: SunoAccountBilling{
			Credits:      10000,
			MonthlyLimit: 10000,
			FetchedAt:    time.Now().UTC(),
		},
		Models: []SunoAccountModel{
			{Name: "v6", MV: "chirp-crow", Label: "v6", IsDefault: true},
		},
	}, nil
}

func superCtx() context.Context {
	return WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{IsSuper: true},
	})
}

func newTestSunoAccountUsecaseWithOAuth(t *testing.T, oauth *fakeSunoOAuthClient) (*SunoAccountUsecase, *memSunoAccountRepo, *memSunoStateRepo) {
	t.Helper()
	box, err := secure.NewBox(strings.Repeat("k", 32), sunoCredBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	return NewSunoAccountUsecaseWithBox(repo, state, oauth, nil, box), repo, state
}

func TestSunoAccountOAuthImportAndRejectUnsupportedAuthType(t *testing.T) {
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{})
	ctx := superCtx()

	// Non-oauth auth types are rejected.
	if _, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType: "mcp",
		},
	}); err == nil {
		t.Fatal("expected error for non-oauth import")
	}

	// OAuth import with only __client cookie (session_id auto-discovered) and explicit models.
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:          SunoAuthTypeOAuth,
			OAuthRefreshToken: "clerk_client_cookie_secret",
		},
		Weight: 2,
		Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
	})
	if err != nil {
		t.Fatalf("ImportAccount oauth: %v", err)
	}
	if acc.AuthType != SunoAuthTypeOAuth || acc.Name != "artist@example.com" || acc.Tier != SunoTierPremier || acc.Weight != 2 {
		t.Fatalf("unexpected oauth account: %+v", acc)
	}
	if acc.Billing == nil || acc.Billing.Credits != 10000 || len(acc.Models) != 1 || acc.Models[0].MV != StudioModelV6 {
		t.Fatalf("expected billing cached and user-managed models saved, got billing=%+v models=%+v", acc.Billing, acc.Models)
	}

	// Stored credentials must be sealed and must NOT contain the short-lived JWT.
	stored, _ := repo.Get(ctx, acc.ID)
	if strings.Contains(stored.CredentialsEncrypted, "clerk_client_cookie_secret") || strings.Contains(stored.CredentialsEncrypted, "clerk_jwt_1") {
		t.Fatalf("credentials stored in plaintext!")
	}
	unsealed, err := uc.unsealCredentials(stored.CredentialsEncrypted)
	if err != nil {
		t.Fatalf("unseal: %v", err)
	}
	if unsealed.RefreshToken != "clerk_client_cookie_secret" || unsealed.SessionID != "sess_discovered_1" {
		t.Fatalf("unexpected sealed oauth credentials: %+v", unsealed)
	}

	// Short-lived JWT must be cached in Redis.
	cachedJWT, _, _ := state.GetOAuthJWT(ctx, acc.ID)
	if cachedJWT != "clerk_jwt_1" {
		t.Fatalf("expected clerk_jwt_1 in Redis cache, got %q", cachedJWT)
	}
}

func TestSunoAccountOAuthRedisOnlyJWTRefresh(t *testing.T) {
	var refreshCalls atomic.Int32
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			n := refreshCalls.Add(1)
			time.Sleep(60 * time.Millisecond)
			return &SunoOAuthTokenSet{
				AccessToken:  "fresh_jwt_" + string(rune('0'+n)),
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: "clerk_secret",
		SessionID:    "sess_existing",
		ClerkVersion: "5.117.0",
	})
	acc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "oauth-redis-only",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierPro,
		CredentialsEncrypted: sealed,
		Weight:               1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Two concurrent callers coalesce via singleflight with ZERO Postgres writes.
	var wg sync.WaitGroup
	tokens := make(chan string, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := uc.AccessToken(ctx, acc.ID)
			errs <- err
			tokens <- tok
		}()
	}
	wg.Wait()
	close(errs)
	close(tokens)
	for err := range errs {
		if err != nil {
			t.Fatalf("AccessToken: %v", err)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Clerk refresh via singleflight, got %d", got)
	}
	if repo.updateTokensCalls != 0 {
		t.Fatalf("expected 0 Postgres UpdateTokens calls on routine OAuth JWT refresh, got %d", repo.updateTokensCalls)
	}

	// Reimport updates Postgres credentials and replaces Redis JWT.
	reimported, err := uc.ReimportToken(ctx, acc.ID, SunoCredentialsInput{
		AuthType:          SunoAuthTypeOAuth,
		OAuthRefreshToken: "clerk_secret_v2",
		OAuthSessionID:    "sess_v2",
	})
	if err != nil {
		t.Fatalf("ReimportToken: %v", err)
	}
	if reimported.Tier != SunoTierPremier || repo.updateTokensCalls != 1 {
		t.Fatalf("expected tier=premier and 1 DB write on reimport, got tier=%s writes=%d", reimported.Tier, repo.updateTokensCalls)
	}
}

func TestSunoAccountRevokedRefreshMarksError(t *testing.T) {
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, _, _ string) (*SunoOAuthTokenSet, error) {
			return nil, &SunoUpstreamError{StatusCode: 401, Code: "session_revoked", Message: "token revoked", Revoked: true}
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "ref_bad", SessionID: "sess_bad"})
	acc, _ := repo.Create(ctx, &SunoAccount{
		Name:                 "revoked-acc",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierFree,
		CredentialsEncrypted: sealed,
		Weight:               1,
	})

	// A revoked session is told apart from a refresh that merely failed,
	// and still counts as the refresh failure it is.
	_, err := uc.RefreshAccountToken(ctx, acc.ID, true)
	if !errors.Is(err, ErrSunoTokenRevoked) || !errors.Is(err, ErrSunoTokenRefreshFailed) {
		t.Fatalf("expected ErrSunoTokenRevoked (a refresh failure too), got %v", err)
	}
	after, _ := repo.Get(ctx, acc.ID)
	if after.Status != SunoAccountStatusError || after.RefreshFailureCount != 1 {
		t.Fatalf("expected error status and refresh_failure_count=1, got status=%s count=%d", after.Status, after.RefreshFailureCount)
	}
}

func TestSunoAccountPermissionsAndBulkAction(t *testing.T) {
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{})

	// Read-only caller cannot import or delete.
	roCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{Permissions: []string{PermAccountRead}},
	})
	if _, err := uc.ImportAccount(roCtx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "r"},
	}); err == nil {
		t.Fatal("expected ImportAccount to fail without account:create")
	}

	ctx := superCtx()
	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "r"})
	a1, _ := repo.Create(ctx, &SunoAccount{
		Name: "a1", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Tier: SunoTierFree, CredentialsEncrypted: sealed, Weight: 1,
	})
	missingID := uuid.Must(uuid.NewV7())

	res, err := uc.RunAction(ctx, "disable", []uuid.UUID{a1.ID, missingID})
	if err != nil {
		t.Fatalf("RunAction: %v", err)
	}
	if res.Succeeded != 1 || res.Failed != 1 {
		t.Fatalf("expected 1 succeeded and 1 failed, got %+v", res)
	}
	after, _ := repo.Get(ctx, a1.ID)
	if after.Status != SunoAccountStatusDisabled {
		t.Fatalf("expected disabled, got %s", after.Status)
	}
}

func TestSunoAccountRefreshBillingRetainsSnapshotOnError(t *testing.T) {
	failNext := false
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, refreshToken, sessionID, _ string) (*SunoOAuthTokenSet, error) {
			return &SunoOAuthTokenSet{
				AccessToken:  "jwt_" + refreshToken,
				SessionID:    sessionID,
				ExpiresAt:    time.Now().Add(2 * time.Minute).UTC(),
				ClerkVersion: "5.117.0",
			}, nil
		},
		billingFn: func(_ context.Context, _ ProxyChain, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			if failNext {
				return nil, &SunoUpstreamError{StatusCode: 503, Message: "upstream unavailable"}
			}
			return &SunoOAuthBilling{
				Tier:    SunoTierPro,
				Billing: SunoAccountBilling{Credits: 500},
				Models:  []SunoAccountModel{{Name: "v4.5", MV: "chirp-auk", Label: "v4.5"}},
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "ok_secret", SessionID: "sess_ok"})
	acc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "healthy",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierPro,
		Models:               []SunoAccountModel{{Name: "v6", MV: StudioModelV6, IsDefault: true}},
		CredentialsEncrypted: sealed,
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	got, err := uc.RefreshBilling(ctx, acc.ID)
	if err != nil {
		t.Fatalf("first RefreshBilling: %v", err)
	}
	if got.Billing == nil || got.Billing.Credits != 500 || len(got.Models) != 1 {
		t.Fatalf("unexpected first billing snapshot: %+v", got)
	}

	failNext = true
	if _, err := uc.RefreshBilling(ctx, acc.ID); err == nil {
		t.Fatal("expected error on second RefreshBilling")
	}

	listed, err := uc.ListAccounts(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListAccounts: %v (%d)", err, len(listed))
	}
	if listed[0].Billing == nil || listed[0].Billing.Credits != 500 || len(listed[0].Models) != 1 {
		t.Fatalf("expected prior billing/models snapshot to be retained on error, got %+v", listed[0])
	}
	if listed[0].BillingError == "" {
		t.Fatal("expected BillingError to be recorded on refresh failure")
	}
}

func TestSunoAccountUnsealKeyMismatchDistinctFromInvalidCredentials(t *testing.T) {
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{})
	ctx := superCtx()

	// Seal credentials with a DIFFERENT secret key (simulating another replica).
	otherBox, err := secure.NewBox(strings.Repeat("z", 32), sunoCredBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	foreignSealed := otherBox.Seal(`{"refresh_token":"tok_foreign","session_id":"sess_1"}`)
	accForeign, _ := repo.Create(ctx, &SunoAccount{
		Name: "foreign-key", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, CredentialsEncrypted: foreignSealed, Weight: 1,
	})

	_, _, err = uc.AccessToken(ctx, accForeign.ID)
	if !errors.Is(err, ErrSunoCredentialUnsealFailed) || errors.Is(err, ErrSunoInvalidCredentials) {
		t.Fatalf("AccessToken with wrong secret_key = %v; want ErrSunoCredentialUnsealFailed (not ErrSunoInvalidCredentials)", err)
	}
	after, _ := repo.Get(ctx, accForeign.ID)
	if after.Status != SunoAccountStatusActive {
		t.Fatalf("shared DB account status = %s; unseal mismatch must not mark it error", after.Status)
	}

	// Malformed JSON sealed with the SAME key still returns ErrSunoInvalidCredentials.
	badJSONSealed := uc.box.Seal("not-json")
	accBad, _ := repo.Create(ctx, &SunoAccount{
		Name: "bad-json", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, CredentialsEncrypted: badJSONSealed, Weight: 1,
	})
	_, _, err = uc.AccessToken(ctx, accBad.ID)
	if !errors.Is(err, ErrSunoInvalidCredentials) || errors.Is(err, ErrSunoCredentialUnsealFailed) {
		t.Fatalf("AccessToken with bad JSON = %v; want ErrSunoInvalidCredentials", err)
	}
}

func TestSunoAccountResolveProxyFailsClosedWhenResolverNil(t *testing.T) {
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{})
	ctx := superCtx()
	proxyID := uuid.New()
	sealed, _ := uc.sealCredentials(SunoAccountCredentials{RefreshToken: "tok_1", SessionID: "sess_1"})
	acc, _ := repo.Create(ctx, &SunoAccount{
		Name: "proxied-no-resolver", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		Tier: SunoTierPro, CredentialsEncrypted: sealed, Weight: 1, ProxyID: &proxyID,
	})

	_, _, err := uc.AccessToken(ctx, acc.ID)
	if !errors.Is(err, ErrSunoProxyInvalid) {
		t.Fatalf("AccessToken with proxyID!=nil and proxies==nil: got %v, want ErrSunoProxyInvalid", err)
	}
}

func TestSunoAccountRecoveryActionsClearStateAndTierChangeClearsUnsupportedOps(t *testing.T) {
	tier := SunoTierFree
	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ ProxyChain, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			return &SunoOAuthBilling{
				Tier:    tier,
				Billing: SunoAccountBilling{Credits: 500, FetchedAt: time.Now().UTC()},
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	ctx := superCtx()

	seedDirtyState := func(id uuid.UUID) {
		until := time.Now().UTC().Add(10 * time.Minute)
		_ = repo.SetCooldown(ctx, id, until, cooldownRateLimited)
		_, _ = state.CountAuthFailure(ctx, id, time.Hour)
		_ = state.MarkOperationUnsupported(ctx, id, "infill")
	}
	assertCleanState := func(t *testing.T, label string, id uuid.UUID) {
		t.Helper()
		a, _ := repo.Get(ctx, id)
		if a.CooldownUntil != nil {
			t.Fatalf("%s: expected cooldown cleared, got %v", label, a.CooldownUntil)
		}
		if n := state.authFail[id]; n != 0 {
			t.Fatalf("%s: expected auth_fail cleared, got %d", label, n)
		}
		ops, _ := state.UnsupportedOperations(ctx, id)
		if len(ops) != 0 {
			t.Fatalf("%s: expected unsupported_op cleared, got %v", label, ops)
		}
	}

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "tok_1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. RunAction("enable") clears cooldown, auth_fail, unsupported_op.
	seedDirtyState(acc.ID)
	if _, err := uc.RunAction(ctx, "enable", []uuid.UUID{acc.ID}); err != nil {
		t.Fatal(err)
	}
	assertCleanState(t, "enable", acc.ID)

	// 2. RunAction("resetFailures") clears cooldown, auth_fail, unsupported_op.
	seedDirtyState(acc.ID)
	if _, err := uc.RunAction(ctx, "resetFailures", []uuid.UUID{acc.ID}); err != nil {
		t.Fatal(err)
	}
	assertCleanState(t, "resetFailures", acc.ID)

	// 3. ReimportToken clears cooldown, auth_fail, unsupported_op.
	seedDirtyState(acc.ID)
	reimported, err := uc.ReimportToken(ctx, acc.ID, SunoCredentialsInput{
		AuthType:          SunoAuthTypeOAuth,
		OAuthRefreshToken: "tok_2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reimported.CooldownUntil != nil {
		t.Fatalf("ReimportToken returned stale CooldownUntil=%v", reimported.CooldownUntil)
	}
	assertCleanState(t, "reimport", acc.ID)

	// 4. refreshBilling clears unsupported_op when tier changes (free -> pro), keeps it when unchanged.
	_ = state.MarkOperationUnsupported(ctx, acc.ID, "stems")
	if _, err := uc.RefreshBilling(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	if ops, _ := state.UnsupportedOperations(ctx, acc.ID); len(ops) != 1 {
		t.Fatalf("unchanged tier should keep unsupported_op, got %v", ops)
	}
	tier = SunoTierPro
	if _, err := uc.RefreshBilling(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	if ops, _ := state.UnsupportedOperations(ctx, acc.ID); len(ops) != 0 {
		t.Fatalf("tier change free->pro should clear unsupported_op, got %v", ops)
	}
}

func TestRefreshBillingAndFetchModelsForceFreshJWT(t *testing.T) {
	ctx := superCtx()
	refreshCalls := 0
	oauth := &fakeSunoOAuthClient{
		refreshFn: func(_ context.Context, _ ProxyChain, _, _, _ string) (*SunoOAuthTokenSet, error) {
			refreshCalls++
			tok := "jwt-free"
			if refreshCalls >= 2 {
				tok = "jwt-pro"
			}
			return &SunoOAuthTokenSet{
				AccessToken: tok,
				ExpiresAt:   time.Now().Add(time.Hour).UTC(),
				SessionID:   "sess_1",
			}, nil
		},
		billingFn: func(_ context.Context, _ ProxyChain, accessToken string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			if accessToken == "jwt-free" {
				return &SunoOAuthBilling{
					Tier:    SunoTierFree,
					Billing: SunoAccountBilling{Credits: 50, PlanID: "plan-free"},
					Models:  []SunoAccountModel{{Name: "v6-mini", MV: "chirp-crow-mini"}},
				}, nil
			}
			return &SunoOAuthBilling{
				Tier:    SunoTierPro,
				Billing: SunoAccountBilling{Credits: 2500, PlanID: "plan-pro"},
				Models: []SunoAccountModel{
					{Name: "v6", MV: "chirp-crow", IsDefault: true},
					{Name: "v6-mini", MV: "chirp-crow-mini"},
				},
			}, nil
		},
	}
	uc, _, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{
			AuthType:          SunoAuthTypeOAuth,
			OAuthRefreshToken: "tok_1",
			OAuthSessionID:    "sess_1",
		},
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if acc.Tier != SunoTierFree {
		t.Fatalf("initial tier = %q, want free", acc.Tier)
	}
	if len(acc.Models) != 0 {
		t.Fatalf("ImportAccount must not auto-populate acc.Models from billing, got %+v", acc.Models)
	}

	// Simulate account upgraded on Suno while cached jwt-free is still unexpired.
	// RefreshBilling must force a fresh Clerk JWT so tier/credits update immediately,
	// and must NOT auto-populate acc.Models.
	refreshed, err := uc.RefreshBilling(ctx, acc.ID)
	if err != nil {
		t.Fatalf("RefreshBilling: %v", err)
	}
	if refreshed.Tier != SunoTierPro || refreshed.Billing == nil || refreshed.Billing.Credits != 2500 {
		t.Fatalf("RefreshBilling = tier:%q billing:%+v, want pro/2500", refreshed.Tier, refreshed.Billing)
	}
	if len(refreshed.Models) != 0 {
		t.Fatalf("RefreshBilling must not auto-populate acc.Models, got %+v", refreshed.Models)
	}
	if refreshedInternal, rerr := uc.RefreshAccountBilling(ctx, acc.ID); rerr != nil {
		t.Fatalf("RefreshAccountBilling: %v", rerr)
	} else if len(refreshedInternal.Models) != 0 {
		t.Fatalf("RefreshAccountBilling must not auto-populate acc.Models, got %+v", refreshedInternal.Models)
	}

	// FetchAccountModels must also force a fresh Clerk JWT so upgraded models (v6) appear immediately.
	callsBefore := refreshCalls
	probed, err := uc.FetchAccountModels(ctx, acc.ID)
	if err != nil {
		t.Fatalf("FetchAccountModels: %v", err)
	}
	if refreshCalls <= callsBefore {
		t.Fatalf("FetchAccountModels did not force fresh JWT (calls=%d -> %d)", callsBefore, refreshCalls)
	}
	if probed.Tier != SunoTierPro || len(probed.Models) != 2 || probed.Models[0].Name != "v6" {
		t.Fatalf("FetchAccountModels = %+v, want pro with [v6, v6-mini]", probed)
	}

	// Force RefreshAccountToken must clear cached billing so stale plan info is not retained.
	if _, err := uc.RefreshAccountToken(ctx, acc.ID, true); err != nil {
		t.Fatalf("RefreshAccountToken(force): %v", err)
	}
	if cached, _ := state.GetBillingCache(ctx, acc.ID); cached != nil {
		t.Fatalf("expected billing cache cleared after forced token refresh, got %+v", cached)
	}
}

func TestListAccountsPopulatesHealthTodayTasksAndRPM(t *testing.T) {
	ctx := superCtx()
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, &fakeSunoOAuthClient{})
	logs := newMemSunoUsageLogRepo()
	uc.UseUsageLogs(logs)

	now := time.Date(2026, 11, 30, 12, 35, 0, 0, time.UTC)
	uc.now = func() time.Time { return now }

	accA, err := repo.Create(ctx, &SunoAccount{
		Name: "acc-a", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Tier: SunoTierPro, Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	accB, err := repo.Create(ctx, &SunoAccount{
		Name: "acc-b", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Tier: SunoTierPro, Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Failover 30s ago: accA got 429 (fail), accB succeeded -> current bucket (index 19) + RPM.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-1",
		At:        now.Add(-30 * time.Second),
		KeyID:     uuid.New(),
		Operation: "generate",
		Status:    UsageStatusSuccess,
		AccountID: &accB.ID,
		Attempts: []SunoUsageAttempt{
			{N: 1, AccountID: accA.ID.String(), Outcome: UsageErrRateLimited},
			{N: 2, AccountID: accB.ID.String(), Outcome: UsageStatusSuccess},
		},
	})
	// 2. Success on accA 20s ago -> current bucket (index 19) now 1/2 = 0.5, RPM = 2.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-2",
		At:        now.Add(-20 * time.Second),
		KeyID:     uuid.New(),
		Operation: "generate",
		Status:    UsageStatusSuccess,
		AccountID: &accA.ID,
		Attempts: []SunoUsageAttempt{
			{N: 1, AccountID: accA.ID.String(), Outcome: UsageStatusSuccess},
		},
	})
	// 3. Client error (content_rejected) on accB 15m ago (bucket 17) must NOT degrade accB health.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-3",
		At:        now.Add(-15 * time.Minute),
		KeyID:     uuid.New(),
		Operation: "generate",
		Status:    UsageStatusFailed,
		ErrorType: UsageErrContentRejected,
		AccountID: &accB.ID,
		Attempts: []SunoUsageAttempt{
			{N: 1, AccountID: accB.ID.String(), Outcome: UsageErrContentRejected},
		},
	})
	// 4. Success on accA 5 hours ago (today UTC, outside 200m health window -> counts in TodayTasks only).
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-4",
		At:        now.Add(-5 * time.Hour),
		KeyID:     uuid.New(),
		Operation: "cover",
		Status:    UsageStatusSuccess,
		AccountID: &accA.ID,
		Attempts: []SunoUsageAttempt{
			{N: 1, AccountID: accA.ID.String(), Outcome: UsageStatusSuccess},
		},
	})
	// 5. Yesterday entry -> excluded from TodayTasks, RPM, and Health.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-5",
		At:        now.Add(-24 * time.Hour),
		KeyID:     uuid.New(),
		Operation: "generate",
		Status:    UsageStatusSuccess,
		AccountID: &accA.ID,
	})

	list, err := uc.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	byName := map[string]*SunoAccount{}
	for _, a := range list {
		byName[a.Name] = a
	}

	gotA := byName["acc-a"]
	if gotA.TodayTasks != 2 || gotA.RPM != 2 {
		t.Fatalf("acc-a TodayTasks=%d RPM=%d, want 2/2", gotA.TodayTasks, gotA.RPM)
	}
	if len(gotA.Health) != 20 || !gotA.Health[19].HasData || gotA.Health[19].Rate != 0.5 {
		t.Fatalf("acc-a Health[19]=%+v (len=%d), want HasData=true Rate=0.5", gotA.Health[19], len(gotA.Health))
	}

	gotB := byName["acc-b"]
	if gotB.TodayTasks != 2 || gotB.RPM != 1 {
		t.Fatalf("acc-b TodayTasks=%d RPM=%d, want 2/1", gotB.TodayTasks, gotB.RPM)
	}
	if len(gotB.Health) != 20 || !gotB.Health[19].HasData || gotB.Health[19].Rate != 1.0 {
		t.Fatalf("acc-b Health[19]=%+v, want HasData=true Rate=1.0", gotB.Health[19])
	}
	if gotB.Health[17].HasData {
		t.Fatalf("acc-b Health[17] should ignore client-only content_rejected error, got %+v", gotB.Health[17])
	}
}

// Plans as Suno's billing names them (GET /api/billing/usage-plans/,
// 2026-12-02): Platinum's key is "artist", and a plan not known by name is
// paid, never free.
func TestNormalizeTier(t *testing.T) {
	cases := map[string]string{
		"":              SunoTierFree,
		"free":          SunoTierFree,
		"Free Plan":     SunoTierFree,
		"pro":           SunoTierPro,
		"pro_monthly":   SunoTierPro,
		"Pro Plan":      SunoTierPro,
		"premier":       SunoTierPremier,
		"Premier Plan":  SunoTierPremier,
		"artist":        SunoTierPlatinum,
		"Platinum Plan": SunoTierPlatinum,
		"active":        SunoTierPaid,
		"studio_max":    SunoTierPaid,
	}
	for raw, want := range cases {
		if got := normalizeTier(raw); got != want {
			t.Errorf("normalizeTier(%q) = %q; want %q", raw, got, want)
		}
	}
}
