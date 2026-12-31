package biz

import (
	"context"
	"slices"
	"strings"
	"time"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"

	"github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

// Permission codes are declared here and nowhere else. A new code: add it
// below with a description, guard the usecase with Require, and give it a
// label in webui/src/features/roles/permission-labels.ts. Unrecognized codes
// stored on existing roles are preserved on startup to stay rolling-upgrade safe.
const (
	PermUserRead      = "user:read"
	PermUserCreate    = "user:create"
	PermUserUpdate    = "user:update"
	PermRoleRead      = "role:read"
	PermRoleCreate    = "role:create"
	PermRoleUpdate    = "role:update"
	PermRoleDelete    = "role:delete"
	PermSettingRead   = "setting:read"
	PermSettingUpdate = "setting:update"
	PermSystemUpdate  = "system:update"
	PermAccountRead   = "account:read"
	PermAccountCreate = "account:create"
	PermAccountUpdate = "account:update"
	PermAccountDelete = "account:delete"
	PermAPIKeyRead    = "api_key:read"
	PermAPIKeyCreate  = "api_key:create"
	PermAPIKeyUpdate  = "api_key:update"
	PermAPIKeyDelete  = "api_key:delete"
	PermGroupRead     = "group:read"
	PermGroupCreate   = "group:create"
	PermGroupUpdate   = "group:update"
	PermGroupDelete   = "group:delete"
	PermProxyRead     = "proxy:read"
	PermProxyCreate   = "proxy:create"
	PermProxyUpdate   = "proxy:update"
	PermProxyDelete   = "proxy:delete"
	PermUsageRead     = "usage:read"
)

// PermissionInfo describes one permission code.
type PermissionInfo struct {
	Code        string
	Group       string
	Description string
}

// Permissions lists every permission code in display order.
var Permissions = []PermissionInfo{
	{PermUserRead, "user", "View users"},
	{PermUserCreate, "user", "Create users"},
	{PermUserUpdate, "user", "Edit users, assign roles and disable accounts"},
	{PermRoleRead, "role", "View roles and permissions"},
	{PermRoleCreate, "role", "Create roles"},
	{PermRoleUpdate, "role", "Edit roles and their permissions"},
	{PermRoleDelete, "role", "Delete roles"},
	{PermSettingRead, "setting", "View system settings"},
	{PermSettingUpdate, "setting", "Change system settings"},
	{PermSystemUpdate, "setting", "Apply binary updates and restart the server"},
	{PermAccountRead, "account", "View upstream Suno accounts"},
	{PermAccountCreate, "account", "Import and add upstream Suno accounts"},
	{PermAccountUpdate, "account", "Edit and manage upstream Suno accounts"},
	{PermAccountDelete, "account", "Delete upstream Suno accounts"},
	{PermAPIKeyRead, "api_key", "View client API keys"},
	{PermAPIKeyCreate, "api_key", "Create client API keys"},
	{PermAPIKeyUpdate, "api_key", "Edit and rotate client API keys"},
	{PermAPIKeyDelete, "api_key", "Delete client API keys"},
	{PermGroupRead, "group", "View groups"},
	{PermGroupCreate, "group", "Create groups"},
	{PermGroupUpdate, "group", "Edit groups"},
	{PermGroupDelete, "group", "Delete groups"},
	{PermProxyRead, "proxy", "View outbound proxies"},
	{PermProxyCreate, "proxy", "Add outbound proxies"},
	{PermProxyUpdate, "proxy", "Edit and test outbound proxies"},
	{PermProxyDelete, "proxy", "Delete outbound proxies"},
	{PermUsageRead, "usage", "View usage logs"},
}

// AllPermissionCodes returns every code, sorted.
func AllPermissionCodes() []string {
	codes := make([]string, len(Permissions))
	for i, p := range Permissions {
		codes[i] = p.Code
	}
	slices.Sort(codes)
	return codes
}

// IsPermissionCode reports whether code is declared above.
func IsPermissionCode(code string) bool {
	return slices.ContainsFunc(Permissions, func(p PermissionInfo) bool { return p.Code == code })
}

// Built-in roles, created on startup.
const (
	RoleSuperadmin = "superadmin"
	// RoleUser is the role self-registered accounts get. It has no
	// permissions by default.
	RoleUser = "user"
)

// User statuses.
const (
	UserActive   = "active"
	UserDisabled = "disabled"
)

var (
	ErrUnauthorized        = errors.Unauthorized(v1.ErrorReason_UNAUTHORIZED.String(), "Not signed in")
	ErrForbidden           = errors.Forbidden(v1.ErrorReason_FORBIDDEN.String(), "Missing permission")
	ErrRateLimited         = errors.New(429, v1.ErrorReason_RATE_LIMITED.String(), "Too many attempts, try again later")
	ErrInvalidCredentials  = errors.Unauthorized(v1.ErrorReason_INVALID_CREDENTIALS.String(), "Incorrect email or password")
	ErrAccountDisabled     = errors.Forbidden(v1.ErrorReason_ACCOUNT_DISABLED.String(), "This account is disabled")
	ErrEmailNotVerified    = errors.Forbidden(v1.ErrorReason_EMAIL_NOT_VERIFIED.String(), "Verify your email before signing in")
	ErrInvalidToken        = errors.BadRequest(v1.ErrorReason_INVALID_TOKEN.String(), "This link is invalid or has expired")
	ErrInvalidPassword     = errors.BadRequest(v1.ErrorReason_INVALID_PASSWORD.String(), "The password is incorrect")
	ErrRegistrationClosed  = errors.Forbidden(v1.ErrorReason_REGISTRATION_CLOSED.String(), "Registration is closed")
	ErrEmailTaken          = errors.Conflict(v1.ErrorReason_EMAIL_TAKEN.String(), "Email is already registered")
	ErrUserNotFound        = errors.NotFound(v1.ErrorReason_NOT_FOUND.String(), "User not found")
	ErrRoleNotFound        = errors.NotFound(v1.ErrorReason_NOT_FOUND.String(), "Role not found")
	ErrUnknownRole         = errors.BadRequest(v1.ErrorReason_UNKNOWN_ROLE.String(), "Unknown role")
	ErrUnknownPermission   = errors.BadRequest(v1.ErrorReason_UNKNOWN_PERMISSION.String(), "Unknown permission")
	ErrRoleCodeTaken       = errors.Conflict(v1.ErrorReason_ROLE_CODE_TAKEN.String(), "A role with this code already exists")
	ErrRoleImmutable       = errors.Forbidden(v1.ErrorReason_ROLE_IMMUTABLE.String(), "The super administrator role cannot be changed")
	ErrRoleBuiltin         = errors.Forbidden(v1.ErrorReason_ROLE_BUILTIN.String(), "Built-in roles cannot be deleted")
	ErrRoleInUse           = errors.Conflict(v1.ErrorReason_ROLE_IN_USE.String(), "Remove this role from its users first")
	ErrCannotDisableSelf   = errors.BadRequest(v1.ErrorReason_CANNOT_DISABLE_SELF.String(), "You cannot disable your own account")
	ErrLastSuperadmin      = errors.Conflict(v1.ErrorReason_LAST_SUPERADMIN.String(), "At least one active super administrator must remain")
	ErrInsufficientGrant   = errors.Forbidden(v1.ErrorReason_INSUFFICIENT_PRIVILEGE.String(), "You cannot grant permissions you do not have")
	ErrInsufficientManage  = errors.Forbidden(v1.ErrorReason_INSUFFICIENT_PRIVILEGE.String(), "That account has permissions you do not have")
	ErrSuperRoleNeedsSuper = errors.Forbidden(v1.ErrorReason_INSUFFICIENT_PRIVILEGE.String(), "Only a super administrator can grant this role")
)

// Invalid returns a validation error; message names the field.
func Invalid(message string) error {
	return errors.BadRequest(v1.ErrorReason_VALIDATION_ERROR.String(), message)
}

// User is an account.
type User struct {
	ID              uuid.UUID
	Email           string
	PasswordHash    string
	DisplayName     string
	Status          string
	EmailVerifiedAt *time.Time
	LastLoginAt     *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Loaded by the reads that say so.
	Roles []*Role
}

func (u *User) Active() bool        { return u.Status == UserActive }
func (u *User) EmailVerified() bool { return u.EmailVerifiedAt != nil }

// Role is a named set of permission codes.
type Role struct {
	ID          uuid.UUID
	Code        string
	Name        string
	Description string
	IsBuiltin   bool
	IsSuper     bool
	Permissions []string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// EffectivePermissions is every code for a super role.
func (r *Role) EffectivePermissions() []string {
	if r.IsSuper {
		return AllPermissionCodes()
	}
	return r.Permissions
}

// Access is what a user may do, computed from their roles.
type Access struct {
	IsSuper     bool
	Permissions []string // sorted, unique
}

// Has reports whether the access includes code.
func (a *Access) Has(code string) bool {
	return a.IsSuper || slices.Contains(a.Permissions, code)
}

// Effective is every code for a super user.
func (a *Access) Effective() []string {
	if a.IsSuper {
		return AllPermissionCodes()
	}
	return a.Permissions
}

// EnsureCanGrant: nobody hands out a permission they do not hold.
func (a *Access) EnsureCanGrant(codes []string) error {
	if a.IsSuper {
		return nil
	}
	var missing []string
	for _, c := range codes {
		if !slices.Contains(a.Permissions, c) {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return ErrInsufficientGrant.WithMetadata(map[string]string{"missing": strings.Join(missing, ",")})
	}
	return nil
}

// EnsureCovers: nobody manages an account more privileged than their own.
func (a *Access) EnsureCovers(other *Access) error {
	if a.IsSuper {
		return nil
	}
	if other.IsSuper {
		return ErrInsufficientManage
	}
	for _, c := range other.Permissions {
		if !slices.Contains(a.Permissions, c) {
			return ErrInsufficientManage
		}
	}
	return nil
}

func accessOf(roles []*Role) *Access {
	a := &Access{}
	for _, r := range roles {
		a.IsSuper = a.IsSuper || r.IsSuper
		a.Permissions = append(a.Permissions, r.Permissions...)
	}
	slices.Sort(a.Permissions)
	a.Permissions = slices.Compact(a.Permissions)
	if a.Permissions == nil {
		a.Permissions = []string{}
	}
	return a
}

// Session is a signed-in browser.
type Session struct {
	TokenHash string
	UserID    uuid.UUID
	// Renewed is true when this lookup extended the session, so the cookie
	// should be sent again with a fresh expiry.
	Renewed bool
}

// Principal is the signed-in caller of a request.
type Principal struct {
	User    *User
	Session *Session
	Access  *Access
}

type principalKey struct{}

// WithPrincipal stores the caller in ctx (done by the auth middleware).
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the caller, or ErrUnauthorized.
func PrincipalFrom(ctx context.Context) (*Principal, error) {
	if p, ok := ctx.Value(principalKey{}).(*Principal); ok && p != nil {
		return p, nil
	}
	return nil, ErrUnauthorized
}

// Require returns the caller when they hold every listed permission.
func Require(ctx context.Context, perms ...string) (*Principal, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, perm := range perms {
		if !p.Access.Has(perm) {
			missing = append(missing, perm)
		}
	}
	if len(missing) > 0 {
		return nil, ErrForbidden.WithMetadata(map[string]string{"missing": strings.Join(missing, ",")})
	}
	return p, nil
}

// UserFilter narrows ListUsers.
type UserFilter struct {
	Query  string
	Status string
	RoleID uuid.UUID
	Offset int
	Limit  int
}

// UserChanges are the fields UpdateUser sets; nil leaves a field alone.
type UserChanges struct {
	DisplayName  *string
	Status       *string
	RoleIDs      *[]uuid.UUID
	PasswordHash *string
}

// UserRepo stores accounts.
type UserRepo interface {
	// Get and GetByEmail load Roles too. Missing → ErrUserNotFound.
	Get(ctx context.Context, id uuid.UUID) (*User, error)
	GetByEmail(ctx context.Context, email string) (*User, error)
	List(ctx context.Context, f UserFilter) ([]*User, int, error)
	// Create fails with ErrEmailTaken for a used address.
	Create(ctx context.Context, u *User, roleIDs []uuid.UUID) (*User, error)
	// Update applies changes and, in the same transaction, fails with
	// ErrLastSuperadmin when no active super user would remain.
	Update(ctx context.Context, id uuid.UUID, c UserChanges) (*User, error)
	SetPasswordHash(ctx context.Context, id uuid.UUID, hash string) error
	SetDisplayName(ctx context.Context, id uuid.UUID, name string) (*User, error)
	MarkEmailVerified(ctx context.Context, id uuid.UUID) error
	TouchLastLogin(ctx context.Context, id uuid.UUID) error
	// Roles returns the user's roles (for access computation).
	Roles(ctx context.Context, id uuid.UUID) ([]*Role, error)

	// GetByIdentity finds the account linked to a provider subject.
	// Missing → ErrUserNotFound.
	GetByIdentity(ctx context.Context, issuer, subject string) (*User, error)
	// AddIdentity links a provider subject to an account.
	AddIdentity(ctx context.Context, userID uuid.UUID, id UserIdentity) error
	// CreateWithIdentity creates a linked account in one transaction;
	// ErrEmailTaken (or a taken identity) when another request won.
	CreateWithIdentity(ctx context.Context, u *User, roleIDs []uuid.UUID, id UserIdentity) (*User, error)
}

// RoleChanges are the fields UpdateRole sets; nil leaves a field alone.
type RoleChanges struct {
	Name        *string
	Description *string
	Permissions *[]string
}

// RoleRepo stores roles.
type RoleRepo interface {
	List(ctx context.Context) ([]*Role, error)
	Get(ctx context.Context, id uuid.UUID) (*Role, error)
	GetByCode(ctx context.Context, code string) (*Role, error)
	// GetMany fails with ErrUnknownRole when an id does not exist.
	GetMany(ctx context.Context, ids []uuid.UUID) ([]*Role, error)
	// Create fails with ErrRoleCodeTaken for a used code.
	Create(ctx context.Context, r *Role) (*Role, error)
	Update(ctx context.Context, id uuid.UUID, c RoleChanges) (*Role, error)
	Delete(ctx context.Context, id uuid.UUID) error
	// UserCounts maps role id to how many users hold it.
	UserCounts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]int, error)
}

const (
	DefaultPublicBaseURL           = "http://localhost:5173"
	DefaultSessionTTLSeconds       = 7 * 24 * 3600
	DefaultEmailVerifyTTLSeconds   = 24 * 3600
	DefaultPasswordResetTTLSeconds = 3600

	minSessionTTLSeconds       = 5 * 60
	maxSessionTTLSeconds       = 30 * 24 * 3600
	minEmailVerifyTTLSeconds   = 5 * 60
	maxEmailVerifyTTLSeconds   = 7 * 24 * 3600
	minPasswordResetTTLSeconds = 5 * 60
	maxPasswordResetTTLSeconds = 24 * 3600
)

// AuthSettings are the runtime-editable sign-in and site settings.
type AuthSettings struct {
	RegistrationEnabled       bool   `json:"registration_enabled"`
	EmailVerificationRequired bool   `json:"email_verification_required"`
	PublicBaseURL             string `json:"public_base_url,omitempty"`
	SessionTTLSeconds         int32  `json:"session_ttl_seconds,omitempty"`
	EmailVerifyTTLSeconds     int32  `json:"email_verify_ttl_seconds,omitempty"`
	PasswordResetTTLSeconds   int32  `json:"password_reset_ttl_seconds,omitempty"`
	EnableDocs                bool   `json:"enable_docs,omitempty"`
}

func (s AuthSettings) SessionTTL() time.Duration {
	if s.SessionTTLSeconds <= 0 {
		return time.Duration(DefaultSessionTTLSeconds) * time.Second
	}
	return time.Duration(s.SessionTTLSeconds) * time.Second
}

func (s AuthSettings) EmailVerifyTTL() time.Duration {
	if s.EmailVerifyTTLSeconds <= 0 {
		return time.Duration(DefaultEmailVerifyTTLSeconds) * time.Second
	}
	return time.Duration(s.EmailVerifyTTLSeconds) * time.Second
}

func (s AuthSettings) PasswordResetTTL() time.Duration {
	if s.PasswordResetTTLSeconds <= 0 {
		return time.Duration(DefaultPasswordResetTTLSeconds) * time.Second
	}
	return time.Duration(s.PasswordResetTTLSeconds) * time.Second
}

// DefaultAuthSettings apply until the section is saved.
var DefaultAuthSettings = AuthSettings{
	RegistrationEnabled:       true,
	EmailVerificationRequired: true,
	PublicBaseURL:             DefaultPublicBaseURL,
	SessionTTLSeconds:         DefaultSessionTTLSeconds,
	EmailVerifyTTLSeconds:     DefaultEmailVerifyTTLSeconds,
	PasswordResetTTLSeconds:   DefaultPasswordResetTTLSeconds,
	EnableDocs:                false,
}

// SettingRepo stores settings sections as JSON documents.
type SettingRepo interface {
	// Load decodes the section into v; false when it was never saved.
	Load(ctx context.Context, key string, v any) (bool, error)
	Save(ctx context.Context, key string, v any) error
}

// EmailTokenKind tells email link tokens apart.
type EmailTokenKind string

const (
	EmailVerifyToken   EmailTokenKind = "email_verify"
	PasswordResetToken EmailTokenKind = "password_reset"
)

// AuthStateRepo holds short-lived sign-in state (Redis). Tokens arrive in
// clear; implementations store only hashes.
type AuthStateRepo interface {
	CreateSession(ctx context.Context, userID uuid.UUID, ip, userAgent string, ttl time.Duration) (token string, err error)
	// GetSession returns nil for an unknown or expired token, and slides
	// the expiry in the second half of ttl.
	GetSession(ctx context.Context, token string, ttl time.Duration) (*Session, error)
	RevokeSession(ctx context.Context, s *Session) error
	// RevokeSessions ends every session of the user but keepTokenHash.
	RevokeSessions(ctx context.Context, userID uuid.UUID, keepTokenHash string) error

	// Started single sign-ons, by state; Take deletes as it reads and
	// returns nil for an unknown or expired state.
	SaveOIDCLogin(ctx context.Context, state string, l *OIDCLogin, ttl time.Duration) error
	TakeOIDCLogin(ctx context.Context, state string) (*OIDCLogin, error)

	// Single-use email tokens; Consume deletes as it reads.
	IssueEmailToken(ctx context.Context, kind EmailTokenKind, userID uuid.UUID, ttl time.Duration) (token string, err error)
	ConsumeEmailToken(ctx context.Context, kind EmailTokenKind, token string) (uuid.UUID, error)
	// RevokeEmailTokens ends every token of the kind issued to the user
	// so far: a password set by any means leaves no older reset link alive.
	RevokeEmailTokens(ctx context.Context, kind EmailTokenKind, userID uuid.UUID, ttl time.Duration) error
	// Hit counts one attempt in a fixed window; false once over limit.
	Hit(ctx context.Context, scope, ident string, limit int, window time.Duration) (bool, error)
	ResetHits(ctx context.Context, scope, ident string) error

	// Access cache. CachedAccess returns the version observed before lookup;
	// callers pass it back to CacheAccess so stale DB reads never poison a
	// bumped version. InvalidateAllAccess is for role definition changes.
	CachedAccess(ctx context.Context, userID uuid.UUID) (*Access, string, error)
	CacheAccess(ctx context.Context, userID uuid.UUID, version string, a *Access) error
	InvalidateAccess(ctx context.Context, userID uuid.UUID) error
	InvalidateAllAccess(ctx context.Context) error

	// PruneSessionIndexes drops expired sessions from every user's session
	// index and returns how many entries it removed. Session keys expire on
	// their own; an index only shrinks on logout or revoke-all, so an
	// active user's index would otherwise collect dead entries.
	PruneSessionIndexes(ctx context.Context) (int, error)
}

// MaintenanceUsecase holds the periodic housekeeping jobs.
type MaintenanceUsecase struct {
	state AuthStateRepo
}

func NewMaintenanceUsecase(state AuthStateRepo) *MaintenanceUsecase {
	return &MaintenanceUsecase{state: state}
}

func (uc *MaintenanceUsecase) PruneSessionIndexes(ctx context.Context) (int, error) {
	return uc.state.PruneSessionIndexes(ctx)
}
