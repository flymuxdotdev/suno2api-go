package biz

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

const settingAuth = "auth"

// UserUsecase is account administration.
type UserUsecase struct {
	users    UserRepo
	roles    RoleRepo
	state    AuthStateRepo
	keys     AdminAPIKeyRepo
	settings SettingRepo
}

func NewUserUsecase(users UserRepo, roles RoleRepo, state AuthStateRepo, keys AdminAPIKeyRepo, settings SettingRepo) *UserUsecase {
	return &UserUsecase{users: users, roles: roles, state: state, keys: keys, settings: settings}
}

func (uc *UserUsecase) List(ctx context.Context, f UserFilter) ([]*User, int, error) {
	if _, err := Require(ctx, PermUserRead); err != nil {
		return nil, 0, err
	}
	return uc.users.List(ctx, f)
}

func (uc *UserUsecase) Get(ctx context.Context, id uuid.UUID) (*User, error) {
	if _, err := Require(ctx, PermUserRead); err != nil {
		return nil, err
	}
	return uc.users.Get(ctx, id)
}

// NewUser is what CreateUser takes; the password is in clear.
type NewUser struct {
	Email       string
	Password    string
	DisplayName string
	Status      string
	RoleIDs     []uuid.UUID
}

// Create makes an account that counts as email-verified.
func (uc *UserUsecase) Create(ctx context.Context, in NewUser) (*User, error) {
	p, err := Require(ctx, PermUserCreate)
	if err != nil {
		return nil, err
	}
	roles, err := uc.roles.GetMany(ctx, in.RoleIDs)
	if err != nil {
		return nil, err
	}
	if err := ensureCanAssign(p.Access, roles); err != nil {
		return nil, err
	}
	return uc.create(ctx, in)
}

// CreateSuperuser is for the command line: an active, verified account
// with the superadmin role. No caller checks.
func (uc *UserUsecase) CreateSuperuser(ctx context.Context, email, password, displayName string) (*User, error) {
	role, err := uc.roles.GetByCode(ctx, RoleSuperadmin)
	if err != nil {
		return nil, err
	}
	return uc.create(ctx, NewUser{Email: email, Password: password, DisplayName: displayName, Status: UserActive, RoleIDs: []uuid.UUID{role.ID}})
}

// CreateSuperuserIfNoUsers creates the initial super administrator only when
// the users table is empty. It is safe to run on every container boot: if any
// user already exists (or a concurrent initializer won), it returns
// (nil, false, nil) without modifying existing accounts.
func (uc *UserUsecase) CreateSuperuserIfNoUsers(ctx context.Context, email, password, displayName string) (*User, bool, error) {
	_, total, err := uc.users.List(ctx, UserFilter{Limit: 1})
	if err != nil {
		return nil, false, err
	}
	if total > 0 {
		return nil, false, nil
	}
	u, err := uc.CreateSuperuser(ctx, email, password, displayName)
	if errors.Is(err, ErrEmailTaken) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return u, true, nil
}

func (uc *UserUsecase) create(ctx context.Context, in NewUser) (*User, error) {
	now := time.Now()
	status := in.Status
	if status == "" {
		status = UserActive
	}
	return uc.users.Create(ctx, &User{
		Email:           normalizeEmail(in.Email),
		PasswordHash:    secure.HashPassword(in.Password),
		DisplayName:     in.DisplayName,
		Status:          status,
		EmailVerifiedAt: &now,
	}, in.RoleIDs)
}

// UserUpdate is what UpdateUser takes; nil leaves a field alone.
type UserUpdate struct {
	DisplayName *string
	Status      *string
	RoleIDs     *[]uuid.UUID
	Password    *string
}

func (uc *UserUsecase) Update(ctx context.Context, id uuid.UUID, in UserUpdate) (*User, error) {
	p, err := Require(ctx, PermUserUpdate)
	if err != nil {
		return nil, err
	}
	user, err := uc.users.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	self := user.ID == p.User.ID
	if !self {
		if err := p.Access.EnsureCovers(accessOf(user.Roles)); err != nil {
			return nil, err
		}
	}

	changes := UserChanges{DisplayName: in.DisplayName}
	revoke := false
	if in.Status != nil && *in.Status != user.Status {
		if self && *in.Status == UserDisabled {
			return nil, ErrCannotDisableSelf
		}
		changes.Status = in.Status
		revoke = *in.Status == UserDisabled
	}
	rolesChanged := false
	if in.RoleIDs != nil {
		roles, err := uc.roles.GetMany(ctx, *in.RoleIDs)
		if err != nil {
			return nil, err
		}
		// Only roles being added need the actor to hold their permissions.
		var added []*Role
		for _, r := range roles {
			if !slices.ContainsFunc(user.Roles, func(c *Role) bool { return c.ID == r.ID }) {
				added = append(added, r)
			}
		}
		if err := ensureCanAssign(p.Access, added); err != nil {
			return nil, err
		}
		rolesChanged = len(added) > 0 || len(roles) != len(user.Roles)
		changes.RoleIDs = in.RoleIDs
	}
	if in.Password != nil {
		// One's own password is changed by ChangePassword, which asks for
		// the current one: a stolen session (or an admin API key) must not
		// be able to lock the user out of their own account.
		if self {
			return nil, ErrForbidden
		}
		hash := secure.HashPassword(*in.Password)
		changes.PasswordHash = &hash
		revoke = true
	}

	updated, err := uc.users.Update(ctx, user.ID, changes)
	if err != nil {
		return nil, err
	}
	if rolesChanged {
		if err := uc.state.InvalidateAccess(ctx, user.ID); err != nil {
			return nil, err
		}
	}
	if changes.PasswordHash != nil {
		if err := revokeResetLinks(ctx, uc.state, user.ID); err != nil {
			return nil, err
		}
	}
	if revoke {
		if err := uc.state.RevokeSessions(ctx, user.ID, ""); err != nil {
			return nil, err
		}
		if uc.keys != nil {
			if err := uc.keys.DeleteAllByUser(ctx, user.ID); err != nil {
				return nil, err
			}
		}
	}
	return updated, nil
}

func ensureCanAssign(actor *Access, roles []*Role) error {
	for _, r := range roles {
		if r.IsSuper && !actor.IsSuper {
			return ErrSuperRoleNeedsSuper
		}
		if err := actor.EnsureCanGrant(r.Permissions); err != nil {
			return err
		}
	}
	return nil
}

// RoleWithCount is a role and how many users hold it.
type RoleWithCount struct {
	*Role
	UserCount int
}

// RoleUsecase is role administration.
type RoleUsecase struct {
	roles RoleRepo
	state AuthStateRepo
}

func NewRoleUsecase(roles RoleRepo, state AuthStateRepo) *RoleUsecase {
	return &RoleUsecase{roles: roles, state: state}
}

func (uc *RoleUsecase) Permissions(ctx context.Context) ([]PermissionInfo, error) {
	if _, err := Require(ctx, PermRoleRead); err != nil {
		return nil, err
	}
	return Permissions, nil
}

func (uc *RoleUsecase) List(ctx context.Context) ([]RoleWithCount, error) {
	if _, err := Require(ctx, PermRoleRead); err != nil {
		return nil, err
	}
	roles, err := uc.roles.List(ctx)
	if err != nil {
		return nil, err
	}
	return uc.withCounts(ctx, roles...)
}

// NewRole is what CreateRole takes.
type NewRole struct {
	Code        string
	Name        string
	Description string
	Permissions []string
}

func (uc *RoleUsecase) Create(ctx context.Context, in NewRole) (*RoleWithCount, error) {
	p, err := Require(ctx, PermRoleCreate)
	if err != nil {
		return nil, err
	}
	codes, err := validCodes(in.Permissions)
	if err != nil {
		return nil, err
	}
	if err := p.Access.EnsureCanGrant(codes); err != nil {
		return nil, err
	}
	role, err := uc.roles.Create(ctx, &Role{Code: in.Code, Name: in.Name, Description: in.Description, Permissions: codes})
	if err != nil {
		return nil, err
	}
	return &RoleWithCount{Role: role}, nil
}

// RoleUpdate is what UpdateRole takes; nil leaves a field alone.
type RoleUpdate struct {
	Name        *string
	Description *string
	Permissions *[]string
}

func (uc *RoleUsecase) Update(ctx context.Context, id uuid.UUID, in RoleUpdate) (*RoleWithCount, error) {
	p, err := Require(ctx, PermRoleUpdate)
	if err != nil {
		return nil, err
	}
	role, err := uc.roles.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if role.IsSuper {
		return nil, ErrRoleImmutable
	}
	if err := p.Access.EnsureCanGrant(role.Permissions); err != nil {
		return nil, err
	}
	changes := RoleChanges{Name: in.Name, Description: in.Description}
	changed := false
	if in.Permissions != nil {
		codes, err := validCodes(*in.Permissions)
		if err != nil {
			return nil, err
		}
		if err := p.Access.EnsureCanGrant(codes); err != nil {
			return nil, err
		}
		changed = !slices.Equal(codes, role.Permissions)
		changes.Permissions = &codes
	}
	updated, err := uc.roles.Update(ctx, id, changes)
	if err != nil {
		return nil, err
	}
	if changed {
		if err := uc.state.InvalidateAllAccess(ctx); err != nil {
			return nil, err
		}
	}
	out, err := uc.withCounts(ctx, updated)
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

func (uc *RoleUsecase) Delete(ctx context.Context, id uuid.UUID) error {
	p, err := Require(ctx, PermRoleDelete)
	if err != nil {
		return err
	}
	role, err := uc.roles.Get(ctx, id)
	if err != nil {
		return err
	}
	if role.IsBuiltin {
		return ErrRoleBuiltin
	}
	if err := p.Access.EnsureCanGrant(role.Permissions); err != nil {
		return err
	}
	counts, err := uc.roles.UserCounts(ctx, []uuid.UUID{id})
	if err != nil {
		return err
	}
	if counts[id] > 0 {
		return ErrRoleInUse
	}
	if err := uc.roles.Delete(ctx, id); err != nil {
		return err
	}
	return uc.state.InvalidateAllAccess(ctx)
}

func (uc *RoleUsecase) withCounts(ctx context.Context, roles ...*Role) ([]RoleWithCount, error) {
	ids := make([]uuid.UUID, len(roles))
	for i, r := range roles {
		ids[i] = r.ID
	}
	counts, err := uc.roles.UserCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]RoleWithCount, len(roles))
	for i, r := range roles {
		out[i] = RoleWithCount{Role: r, UserCount: counts[r.ID]}
	}
	return out, nil
}

// validCodes rejects unknown codes and returns the rest sorted and unique.
func validCodes(codes []string) ([]string, error) {
	var unknown []string
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		if !IsPermissionCode(c) {
			unknown = append(unknown, c)
			continue
		}
		out = append(out, c)
	}
	if len(unknown) > 0 {
		return nil, ErrUnknownPermission.WithMetadata(map[string]string{"unknown": joinSorted(unknown)})
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func joinSorted(s []string) string {
	slices.Sort(s)
	return strings.Join(s, ",")
}

// SettingUsecase holds the runtime-editable settings.
type SettingUsecase struct {
	settings             SettingRepo
	roles                RoleRepo
	box                  *secure.Box
	oidc                 OIDCProvider
	captcha              CaptchaProvider
	storageTester        ObjectStorageTester
	mailTester           MailTester
	voiceFactory         VoiceClonerFactory
	tuningStore          *SunoTuningStore
	modelMappingStore    *SunoModelMappingStore
	localStorageDir      string
	onAuthSettingsSaved  func()
	onObjectStorageSaved func()
}

// SetLocalStorageDir records the server-configured data.storage.local_dir so
// the settings API can report the read-only root path and effective fallback.
func (uc *SettingUsecase) SetLocalStorageDir(dir string) {
	if uc != nil {
		uc.localStorageDir = strings.TrimSpace(dir)
	}
}

// SetModelMappingStore attaches a live SunoModelMappingStore so saves
// invalidate the local cache immediately.
func (uc *SettingUsecase) SetModelMappingStore(store *SunoModelMappingStore) {
	if uc != nil {
		uc.modelMappingStore = store
	}
}

// SetOnAuthSettingsSaved registers a hook called after SaveAuth persists new
// auth settings (e.g., to invalidate local caches immediately).
func (uc *SettingUsecase) SetOnAuthSettingsSaved(fn func()) {
	if uc != nil {
		uc.onAuthSettingsSaved = fn
	}
}

// SetOnObjectStorageSaved registers a hook called after SaveObjectStorage
// persists new storage settings (e.g., to invalidate ObjectStore's cache immediately).
func (uc *SettingUsecase) SetOnObjectStorageSaved(fn func()) {
	if uc != nil {
		uc.onObjectStorageSaved = fn
	}
}

func NewSettingUsecase(settings SettingRepo, roles RoleRepo, box *secure.Box, oidc OIDCProvider, captcha CaptchaProvider, storageTester ObjectStorageTester, mailTester MailTester, voiceFactory VoiceClonerFactory, tuningStore *SunoTuningStore) *SettingUsecase {
	return &SettingUsecase{
		settings:      settings,
		roles:         roles,
		box:           box,
		oidc:          oidc,
		captcha:       captcha,
		storageTester: storageTester,
		mailTester:    mailTester,
		voiceFactory:  voiceFactory,
		tuningStore:   tuningStore,
	}
}

func (uc *SettingUsecase) Auth(ctx context.Context) (AuthSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return AuthSettings{}, err
	}
	return loadAuthSettings(ctx, uc.settings)
}

// sameHTTPURL compares two URLs for target equality: scheme and host are
// compared case-insensitively per RFC 3986, while path and query are compared
// case-sensitively so a delegated admin cannot reroute requests to a different
// case-sensitive path on the same host.
func sameHTTPURL(a, b string) bool {
	na := strings.TrimRight(strings.TrimSpace(a), "/")
	nb := strings.TrimRight(strings.TrimSpace(b), "/")
	if na == nb {
		return true
	}
	if na == "" || nb == "" {
		return false
	}
	ua, ea := url.Parse(na)
	ub, eb := url.Parse(nb)
	if ea != nil || eb != nil || ua.Host == "" || ub.Host == "" {
		return na == nb
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Host, ub.Host) &&
		ua.Path == ub.Path &&
		ua.RawPath == ub.RawPath &&
		ua.RawQuery == ub.RawQuery &&
		ua.ForceQuery == ub.ForceQuery &&
		ua.Fragment == ub.Fragment &&
		ua.RawFragment == ub.RawFragment
}

func (uc *SettingUsecase) SaveAuth(ctx context.Context, s AuthSettings) (AuthSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return AuthSettings{}, err
	}
	existing, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return AuthSettings{}, err
	}
	if strings.TrimSpace(s.PublicBaseURL) == "" {
		s.PublicBaseURL = existing.PublicBaseURL
	}
	if s.SessionTTLSeconds == 0 {
		s.SessionTTLSeconds = existing.SessionTTLSeconds
	}
	if s.EmailVerifyTTLSeconds == 0 {
		s.EmailVerifyTTLSeconds = existing.EmailVerifyTTLSeconds
	}
	if s.PasswordResetTTLSeconds == 0 {
		s.PasswordResetTTLSeconds = existing.PasswordResetTTLSeconds
	}
	valid, err := ValidateAuthSettings(s)
	if err != nil {
		return AuthSettings{}, err
	}
	if !sameHTTPURL(valid.PublicBaseURL, existing.PublicBaseURL) && !p.Access.IsSuper {
		return AuthSettings{}, ErrForbidden
	}
	if err := uc.settings.Save(ctx, settingAuth, valid); err != nil {
		return AuthSettings{}, err
	}
	if uc.onAuthSettingsSaved != nil {
		uc.onAuthSettingsSaved()
	}
	return valid, nil
}
