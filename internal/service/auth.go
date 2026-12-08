package service

import (
	"context"
	"time"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A little longer than the server-side OIDC login state lives.
const oidcStateCookieTTL = 15 * time.Minute

// AuthService is sign-in, sessions, registration and email links.
type AuthService struct {
	v1.UnimplementedAuthServiceServer

	uc      *biz.AuthUsecase
	cookies *Cookies
	ips     *clientip.Resolver
}

func NewAuthService(uc *biz.AuthUsecase, cookies *Cookies, ips *clientip.Resolver) *AuthService {
	return &AuthService{uc: uc, cookies: cookies, ips: ips}
}

func (s *AuthService) GetAuthConfig(ctx context.Context, _ *emptypb.Empty) (*v1.AuthConfig, error) {
	settings, err := s.uc.AuthSettings(ctx)
	if err != nil {
		return nil, err
	}
	sso, err := s.uc.SignInOptions(ctx)
	if err != nil {
		return nil, err
	}
	return &v1.AuthConfig{
		// Single sign-on only means no self-registration either.
		RegistrationEnabled:       settings.RegistrationEnabled && sso.PasswordLoginEnabled,
		EmailVerificationRequired: settings.EmailVerificationRequired,
		SsoEnabled:                sso.SSOEnabled,
		SsoButtonLabel:            sso.SSOButtonLabel,
		PasswordLoginEnabled:      sso.PasswordLoginEnabled,
	}, nil
}

func (s *AuthService) Login(ctx context.Context, req *v1.LoginRequest) (*v1.LoginReply, error) {
	email, err := validEmail(req.GetEmail())
	if err != nil {
		// Malformed and unknown addresses fail the same way.
		return nil, biz.ErrInvalidCredentials
	}
	if err := validPasswordInput("password", req.GetPassword()); err != nil {
		return nil, err
	}
	res, err := s.uc.Login(ctx, email, req.GetPassword(), s.cookies.session(ctx), clientOf(ctx, s.ips))
	if err != nil {
		return nil, err
	}
	s.cookies.setSession(ctx, res.SessionToken, s.uc.SessionTTL(ctx))
	return &v1.LoginReply{Status: "ok"}, nil
}

func (s *AuthService) Logout(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	if err := s.uc.Logout(ctx); err != nil {
		return nil, err
	}
	s.cookies.clearSession(ctx)
	return &emptypb.Empty{}, nil
}

func (s *AuthService) GetMe(ctx context.Context, _ *emptypb.Empty) (*v1.Me, error) {
	p, err := s.uc.Me(ctx)
	if err != nil {
		return nil, err
	}
	return &v1.Me{
		User:        userReply(p.User),
		Roles:       roleBriefs(p.User.Roles),
		IsSuper:     p.Access.IsSuper,
		Permissions: p.Access.Effective(),
	}, nil
}

func (s *AuthService) Register(ctx context.Context, req *v1.RegisterRequest) (*v1.RegisterReply, error) {
	email, err := validEmail(req.GetEmail())
	if err != nil {
		return nil, err
	}
	if err := validNewPassword("password", req.GetPassword()); err != nil {
		return nil, err
	}
	name, err := validDisplayName(req.GetDisplayName())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.Register(ctx, email, req.GetPassword(), name, s.cookies.session(ctx), clientOf(ctx, s.ips))
	if err != nil {
		return nil, err
	}
	if res.SessionToken == "" {
		return &v1.RegisterReply{Status: "verification_sent"}, nil
	}
	s.cookies.setSession(ctx, res.SessionToken, s.uc.SessionTTL(ctx))
	return &v1.RegisterReply{Status: "ok"}, nil
}

func (s *AuthService) VerifyEmail(ctx context.Context, req *v1.TokenRequest) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, s.uc.VerifyEmail(ctx, req.GetToken())
}

func (s *AuthService) ResendVerification(ctx context.Context, req *v1.EmailRequest) (*emptypb.Empty, error) {
	email, err := validEmail(req.GetEmail())
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.ResendVerification(ctx, email, clientOf(ctx, s.ips))
}

func (s *AuthService) ForgotPassword(ctx context.Context, req *v1.EmailRequest) (*emptypb.Empty, error) {
	email, err := validEmail(req.GetEmail())
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.ForgotPassword(ctx, email, clientOf(ctx, s.ips))
}

func (s *AuthService) ResetPassword(ctx context.Context, req *v1.ResetPasswordRequest) (*emptypb.Empty, error) {
	if err := validNewPassword("password", req.GetPassword()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.ResetPassword(ctx, req.GetToken(), req.GetPassword())
}

func (s *AuthService) StartOidc(ctx context.Context, req *v1.StartOidcRequest) (*v1.StartOidcReply, error) {
	authURL, state, err := s.uc.StartOIDC(ctx, req.GetRedirect(), clientOf(ctx, s.ips))
	if err != nil {
		return nil, err
	}
	s.cookies.setOIDCState(ctx, state, oidcStateCookieTTL)
	return &v1.StartOidcReply{AuthorizationUrl: authURL}, nil
}

func (s *AuthService) FinishOidc(ctx context.Context, req *v1.FinishOidcRequest) (*v1.FinishOidcReply, error) {
	// The state cookie is spent whatever happens next.
	cookieState := s.cookies.oidcState(ctx)
	s.cookies.clearOIDCState(ctx)
	token, to, err := s.uc.FinishOIDC(ctx, biz.OIDCCallback{
		State:       req.GetState(),
		CookieState: cookieState,
		Code:        req.GetCode(),
		Error:       req.GetError(),
	}, s.cookies.session(ctx), clientOf(ctx, s.ips))
	if err != nil {
		return nil, err
	}
	s.cookies.setSession(ctx, token, s.uc.SessionTTL(ctx))
	return &v1.FinishOidcReply{Redirect: to}, nil
}

func userReply(u *biz.User) *v1.User {
	return &v1.User{
		Id:            u.ID.String(),
		Email:         u.Email,
		DisplayName:   u.DisplayName,
		Status:        u.Status,
		EmailVerified: u.EmailVerified(),
		LastLoginAt:   timestampOrNil(u.LastLoginAt),
		CreatedAt:     timestamppb.New(u.CreatedAt),
	}
}

func roleBriefs(roles []*biz.Role) []*v1.RoleBrief {
	out := make([]*v1.RoleBrief, len(roles))
	for i, r := range roles {
		out[i] = &v1.RoleBrief{Id: r.ID.String(), Code: r.Code, Name: r.Name, IsSuper: r.IsSuper}
	}
	return out
}
