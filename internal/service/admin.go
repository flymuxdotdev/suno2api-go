package service

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// UserService is account administration.
type UserService struct {
	v1.UnimplementedUserServiceServer

	uc *biz.UserUsecase
}

func NewUserService(uc *biz.UserUsecase) *UserService {
	return &UserService{uc: uc}
}

func (s *UserService) ListUsers(ctx context.Context, req *v1.ListUsersRequest) (*v1.UserPage, error) {
	page, size := req.GetPage(), req.GetPageSize()
	if page == 0 {
		page = 1
	}
	if size == 0 {
		size = defaultPageSize
	}
	if page < 1 || size < 1 || size > maxPageSize {
		return nil, biz.Invalid("page must be ≥ 1 and pageSize 1 to 100")
	}
	f := biz.UserFilter{Query: strings.TrimSpace(req.GetQ()), Offset: int((page - 1) * size), Limit: int(size)}
	if req.GetStatus() != "" {
		if err := validStatus(req.GetStatus()); err != nil {
			return nil, err
		}
		f.Status = req.GetStatus()
	}
	if req.GetRoleId() != "" {
		id, err := parseID("roleId", req.GetRoleId())
		if err != nil {
			return nil, err
		}
		f.RoleID = id
	}
	users, total, err := s.uc.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := &v1.UserPage{Items: make([]*v1.AdminUser, len(users)), Total: int32(total), Page: page, PageSize: size}
	for i, u := range users {
		out.Items[i] = adminUserReply(u)
	}
	return out, nil
}

func (s *UserService) GetUser(ctx context.Context, req *v1.GetUserRequest) (*v1.AdminUser, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	u, err := s.uc.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return adminUserReply(u), nil
}

func (s *UserService) CreateUser(ctx context.Context, req *v1.CreateUserRequest) (*v1.AdminUser, error) {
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
	status := req.GetStatus()
	if status == "" {
		status = biz.UserActive
	}
	if err := validStatus(status); err != nil {
		return nil, err
	}
	roleIDs, err := parseIDs("roleIds", req.GetRoleIds())
	if err != nil {
		return nil, err
	}
	u, err := s.uc.Create(ctx, biz.NewUser{Email: email, Password: req.GetPassword(), DisplayName: name, Status: status, RoleIDs: roleIDs})
	if err != nil {
		return nil, err
	}
	return adminUserReply(u), nil
}

func (s *UserService) UpdateUser(ctx context.Context, req *v1.UpdateUserRequest) (*v1.AdminUser, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	var in biz.UserUpdate
	if req.DisplayName != nil {
		name, err := validDisplayName(req.GetDisplayName())
		if err != nil {
			return nil, err
		}
		in.DisplayName = &name
	}
	if req.Status != nil {
		if err := validStatus(req.GetStatus()); err != nil {
			return nil, err
		}
		in.Status = req.Status
	}
	if req.RoleIds != nil {
		raw, err := stringList("roleIds", req.GetRoleIds())
		if err != nil {
			return nil, err
		}
		ids, err := parseIDs("roleIds", raw)
		if err != nil {
			return nil, err
		}
		in.RoleIDs = &ids
	}
	if req.Password != nil {
		if err := validNewPassword("password", req.GetPassword()); err != nil {
			return nil, err
		}
		in.Password = req.Password
	}
	u, err := s.uc.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	return adminUserReply(u), nil
}

func adminUserReply(u *biz.User) *v1.AdminUser {
	return &v1.AdminUser{
		Id:            u.ID.String(),
		Email:         u.Email,
		DisplayName:   u.DisplayName,
		Status:        u.Status,
		EmailVerified: u.EmailVerified(),
		LastLoginAt:   timestampOrNil(u.LastLoginAt),
		CreatedAt:     timestamppb.New(u.CreatedAt),
		UpdatedAt:     timestamppb.New(u.UpdatedAt),
		Roles:         roleBriefs(u.Roles),
	}
}

// stringList reads a ListValue field that must hold only strings.
func stringList(field string, l *structpb.ListValue) ([]string, error) {
	out := make([]string, 0, len(l.GetValues()))
	for _, v := range l.GetValues() {
		sv, ok := v.GetKind().(*structpb.Value_StringValue)
		if !ok {
			return nil, biz.Invalid(field + ": must be an array of strings")
		}
		out = append(out, sv.StringValue)
	}
	return out, nil
}

// RoleService is role administration.
type RoleService struct {
	v1.UnimplementedRoleServiceServer

	uc *biz.RoleUsecase
}

func NewRoleService(uc *biz.RoleUsecase) *RoleService {
	return &RoleService{uc: uc}
}

func (s *RoleService) ListPermissions(ctx context.Context, _ *emptypb.Empty) (*v1.PermissionList, error) {
	perms, err := s.uc.Permissions(ctx)
	if err != nil {
		return nil, err
	}
	out := &v1.PermissionList{Permissions: make([]*v1.Permission, len(perms))}
	for i, p := range perms {
		out.Permissions[i] = &v1.Permission{Code: p.Code, Group: p.Group, Description: p.Description}
	}
	return out, nil
}

func (s *RoleService) ListRoles(ctx context.Context, _ *emptypb.Empty) (*v1.RoleList, error) {
	roles, err := s.uc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &v1.RoleList{Roles: make([]*v1.Role, len(roles))}
	for i := range roles {
		out.Roles[i] = roleReply(&roles[i])
	}
	return out, nil
}

func (s *RoleService) CreateRole(ctx context.Context, req *v1.CreateRoleRequest) (*v1.Role, error) {
	if !roleCodePattern.MatchString(req.GetCode()) {
		return nil, biz.Invalid("code: lowercase letters, digits and _, starting with a letter, 2 to 64 characters")
	}
	name, err := validRoleName(req.GetName())
	if err != nil {
		return nil, err
	}
	desc, err := validRoleDescription(req.GetDescription())
	if err != nil {
		return nil, err
	}
	r, err := s.uc.Create(ctx, biz.NewRole{Code: req.GetCode(), Name: name, Description: desc, Permissions: req.GetPermissions()})
	if err != nil {
		return nil, err
	}
	return roleReply(r), nil
}

func (s *RoleService) UpdateRole(ctx context.Context, req *v1.UpdateRoleRequest) (*v1.Role, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	var in biz.RoleUpdate
	if req.Name != nil {
		name, err := validRoleName(req.GetName())
		if err != nil {
			return nil, err
		}
		in.Name = &name
	}
	if req.Description != nil {
		desc, err := validRoleDescription(req.GetDescription())
		if err != nil {
			return nil, err
		}
		in.Description = &desc
	}
	if req.Permissions != nil {
		codes, err := stringList("permissions", req.GetPermissions())
		if err != nil {
			return nil, err
		}
		in.Permissions = &codes
	}
	r, err := s.uc.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	return roleReply(r), nil
}

func (s *RoleService) DeleteRole(ctx context.Context, req *v1.DeleteRoleRequest) (*emptypb.Empty, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.Delete(ctx, id)
}

func roleReply(r *biz.RoleWithCount) *v1.Role {
	return &v1.Role{
		Id:          r.ID.String(),
		Code:        r.Code,
		Name:        r.Name,
		Description: r.Description,
		IsBuiltin:   r.IsBuiltin,
		IsSuper:     r.IsSuper,
		Permissions: r.EffectivePermissions(),
		UserCount:   int32(r.UserCount),
		CreatedAt:   timestamppb.New(r.CreatedAt),
		UpdatedAt:   timestamppb.New(r.UpdatedAt),
	}
}

func validRoleName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxRoleName {
		return "", biz.Invalid("name: 1 to 64 characters")
	}
	return name, nil
}

func validRoleDescription(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) > maxRoleDesc {
		return "", biz.Invalid("description: at most 500 characters")
	}
	return desc, nil
}

// SettingService holds the runtime-editable settings.
type SettingService struct {
	v1.UnimplementedSettingServiceServer

	uc *biz.SettingUsecase
}

func NewSettingService(uc *biz.SettingUsecase) *SettingService {
	return &SettingService{uc: uc}
}

func (s *SettingService) GetSystemSettings(ctx context.Context, _ *emptypb.Empty) (*v1.SystemSettings, error) {
	a, err := s.uc.Auth(ctx)
	if err != nil {
		return nil, err
	}
	o, err := s.uc.OIDC(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.uc.Captcha(ctx)
	if err != nil {
		return nil, err
	}
	os, err := s.uc.ObjectStorage(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.uc.Mail(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.uc.Voice(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.uc.SunoTuning(ctx)
	if err != nil {
		return nil, err
	}
	smm, err := s.uc.SunoModelMapping(ctx)
	if err != nil {
		return nil, err
	}
	return &v1.SystemSettings{
		Auth:             authSettingsReply(a),
		Oidc:             s.oidcReply(ctx, o),
		Captcha:          captchaSettingsReply(c),
		ObjectStorage:    objectStorageSettingsReply(os),
		Mail:             mailSettingsReply(m),
		Voice:            voiceSettingsReply(v),
		SunoTuning:       sunoTuningSettingsReply(st),
		SunoModelMapping: sunoModelMappingSettingsReply(smm),
	}, nil
}

func (s *SettingService) UpdateOidcSettings(ctx context.Context, req *v1.OidcSettings) (*v1.OidcSettings, error) {
	in, err := convertOidcSettings(req)
	if err != nil {
		return nil, err
	}
	o, err := s.uc.SaveOIDC(ctx, in)
	if err != nil {
		return nil, err
	}
	return s.oidcReply(ctx, o), nil
}

func (s *SettingService) TestOidcSettings(ctx context.Context, req *v1.OidcSettings) (*v1.OidcTestResult, error) {
	d, err := s.uc.TestOIDC(ctx, req.GetIssuer())
	if err != nil {
		return nil, err
	}
	return &v1.OidcTestResult{
		Issuer:                d.Issuer,
		AuthorizationEndpoint: d.AuthorizationEndpoint,
		TokenEndpoint:         d.TokenEndpoint,
		ScopesSupported:       d.ScopesSupported,
	}, nil
}

func (s *SettingService) UpdateCaptchaSettings(ctx context.Context, req *v1.CaptchaSettings) (*v1.CaptchaSettings, error) {
	in, err := convertCaptchaSettings(req)
	if err != nil {
		return nil, err
	}
	c, err := s.uc.SaveCaptcha(ctx, in)
	if err != nil {
		return nil, err
	}
	return captchaSettingsReply(c), nil
}

func (s *SettingService) TestCaptchaSettings(ctx context.Context, req *v1.CaptchaSettings) (*v1.CaptchaTestResult, error) {
	in, err := convertCaptchaSettings(req)
	if err != nil {
		return nil, err
	}
	r, err := s.uc.TestCaptcha(ctx, in)
	if err != nil {
		return nil, err
	}
	return &v1.CaptchaTestResult{
		Ok:        r.OK,
		Provider:  r.Provider,
		Balance:   r.Balance,
		LatencyMs: r.LatencyMs,
		Error:     r.Error,
	}, nil
}

func (s *SettingService) UpdateObjectStorageSettings(ctx context.Context, req *v1.ObjectStorageSettings) (*v1.ObjectStorageSettings, error) {
	in, err := convertObjectStorageSettings(req)
	if err != nil {
		return nil, err
	}
	os, err := s.uc.SaveObjectStorage(ctx, in)
	if err != nil {
		return nil, err
	}
	return objectStorageSettingsReply(os), nil
}

func (s *SettingService) TestObjectStorageSettings(ctx context.Context, req *v1.ObjectStorageSettings) (*v1.ObjectStorageTestResult, error) {
	in, err := convertObjectStorageSettings(req)
	if err != nil {
		return nil, err
	}
	r, err := s.uc.TestObjectStorage(ctx, in)
	if err != nil {
		return nil, err
	}
	return &v1.ObjectStorageTestResult{
		Ok:           r.OK,
		BucketExists: r.BucketExists,
		LatencyMs:    r.LatencyMs,
		Error:        r.Error,
	}, nil
}

func (s *SettingService) UpdateMailSettings(ctx context.Context, req *v1.MailSettings) (*v1.MailSettings, error) {
	in, err := convertMailSettings(req)
	if err != nil {
		return nil, err
	}
	m, err := s.uc.SaveMail(ctx, in)
	if err != nil {
		return nil, err
	}
	return mailSettingsReply(m), nil
}

func (s *SettingService) TestMailSettings(ctx context.Context, req *v1.TestMailSettingsRequest) (*v1.MailTestResult, error) {
	in, err := convertMailSettings(req.GetMail())
	if err != nil {
		return nil, err
	}
	if len(req.GetTo()) > maxOIDCField {
		return nil, biz.Invalid("to: too long")
	}
	r, err := s.uc.TestMail(ctx, in, req.GetTo())
	if err != nil {
		return nil, err
	}
	return &v1.MailTestResult{
		Ok:        r.OK,
		To:        r.To,
		LatencyMs: r.LatencyMs,
		Error:     r.Error,
	}, nil
}

func (s *SettingService) UpdateVoiceSettings(ctx context.Context, req *v1.VoiceSettings) (*v1.VoiceSettings, error) {
	in, err := convertVoiceSettings(req)
	if err != nil {
		return nil, err
	}
	v, err := s.uc.SaveVoice(ctx, in)
	if err != nil {
		return nil, err
	}
	return voiceSettingsReply(v), nil
}

func (s *SettingService) TestVoiceSettings(ctx context.Context, req *v1.VoiceSettings) (*v1.VoiceTestResult, error) {
	in, err := convertVoiceSettings(req)
	if err != nil {
		return nil, err
	}
	r, err := s.uc.TestVoice(ctx, in)
	if err != nil {
		return nil, err
	}
	return &v1.VoiceTestResult{
		Ok:        r.OK,
		Provider:  r.Provider,
		LatencyMs: r.LatencyMs,
		Error:     r.Error,
	}, nil
}

func (s *SettingService) UpdateSunoTuningSettings(ctx context.Context, req *v1.SunoTuningSettings) (*v1.SunoTuningSettings, error) {
	t, err := s.uc.SaveSunoTuning(ctx, convertSunoTuningSettings(req))
	if err != nil {
		return nil, err
	}
	return sunoTuningSettingsReply(t), nil
}

func (s *SettingService) UpdateSunoModelMappingSettings(ctx context.Context, req *v1.SunoModelMappingSettings) (*v1.SunoModelMappingSettings, error) {
	m, err := s.uc.SaveSunoModelMapping(ctx, req.GetModelMapping())
	if err != nil {
		return nil, err
	}
	return sunoModelMappingSettingsReply(m), nil
}

func sunoModelMappingSettingsReply(m map[string]string) *v1.SunoModelMappingSettings {
	if m == nil {
		m = map[string]string{}
	}
	return &v1.SunoModelMappingSettings{ModelMapping: m}
}

func convertVoiceSettings(req *v1.VoiceSettings) (biz.VoiceSettingsInput, error) {
	for name, v := range map[string]string{
		"provider": req.GetProvider(),
		"baseUrl":  req.GetBaseUrl(),
		"apiKey":   req.GetApiKey(),
		"model":    req.GetModel(),
	} {
		if utf8.RuneCountInString(v) > maxOIDCField {
			return biz.VoiceSettingsInput{}, biz.Invalid(name + ": too long")
		}
	}
	return biz.VoiceSettingsInput{
		Enabled:        req.GetEnabled(),
		Provider:       req.GetProvider(),
		BaseURL:        req.GetBaseUrl(),
		APIKey:         req.GetApiKey(),
		Model:          req.GetModel(),
		TimeoutSeconds: req.GetTimeoutSeconds(),
	}, nil
}

func voiceSettingsReply(v biz.VoiceSettings) *v1.VoiceSettings {
	providers := make([]*v1.VoiceProvider, 0, len(v.Providers))
	for _, p := range v.Providers {
		providers = append(providers, &v1.VoiceProvider{
			Id:              p.ID,
			Models:          p.Models,
			Languages:       p.Languages,
			CustomModel:     p.CustomModel,
			OptionalApiKey:  p.OptionalAPIKey,
			RequiresBaseUrl: p.RequiresBaseURL,
		})
	}
	return &v1.VoiceSettings{
		Enabled:        v.Enabled,
		Provider:       v.Provider,
		BaseUrl:        v.BaseURL,
		ApiKeySet:      v.APIKeySet,
		Model:          v.Model,
		TimeoutSeconds: v.TimeoutSeconds,
		AacSupported:   v.AACSupported,
		Providers:      providers,
	}
}

func convertSunoTuningSettings(req *v1.SunoTuningSettings) biz.SunoTuning {
	dur := func(secs int32) time.Duration { return time.Duration(secs) * time.Second }
	return biz.SunoTuning{
		FailoverAttempts:      int(req.GetFailoverAttempts()),
		CooldownRateLimited:   dur(req.GetCooldownRateLimitedSeconds()),
		CooldownOutOfCredits:  dur(req.GetCooldownOutOfCreditsSeconds()),
		CooldownUpstream:      dur(req.GetCooldownUpstreamErrorSeconds()),
		CooldownTokenRefresh:  dur(req.GetCooldownTokenRefreshSeconds()),
		CooldownProxyInvalid:  dur(req.GetCooldownProxyInvalidSeconds()),
		TokenRefusalThreshold: int(req.GetTokenRefusalThreshold()),
		TokenRefusalWindow:    dur(req.GetTokenRefusalWindowSeconds()),
		RefreshLockTTL:        dur(req.GetRefreshLockTtlSeconds()),
		RefreshLockWait:       dur(req.GetRefreshLockWaitSeconds()),
		SubmitTimeout:         dur(req.GetClipSubmitTimeoutSeconds()),
		SubmitRetryInterval:   dur(req.GetClipSubmitRetryIntervalSeconds()),
		PollTimeout:           dur(req.GetClipPollTimeoutSeconds()),
		IngestTimeout:         dur(req.GetClipIngestTimeoutSeconds()),
		SubmitAttemptTimeout:  dur(req.GetClipSubmitAttemptTimeoutSeconds()),
		PollAttemptTimeout:    dur(req.GetClipPollAttemptTimeoutSeconds()),
		IngestAttemptTimeout:  dur(req.GetClipIngestAttemptTimeoutSeconds()),
		StaleAfter:            dur(req.GetClipStaleAfterSeconds()),
		ClipSweepInterval:     dur(req.GetMaintenanceClipSweepIntervalSeconds()),

		VoiceInstancesPerGroup:    int(req.GetVoiceInstancesPerGroup()),
		VoiceIdleAfter:            dur(req.GetVoiceIdleAfterSeconds()),
		VoiceDormantAfter:         dur(req.GetVoiceDormantAfterSeconds()),
		VoiceSlotReleaseThreshold: int(req.GetVoiceSlotReleaseThresholdPercent()),
		VoiceDormantSweepInterval: dur(req.GetVoiceDormantSweepIntervalSeconds()),
		VoiceWaitTimeout:          dur(req.GetVoiceWaitTimeoutSeconds()),

		FileIdleRetention: dur(req.GetFileIdleRetentionSeconds()),
	}
}

func sunoTuningSettingsReply(t biz.SunoTuning) *v1.SunoTuningSettings {
	sec := func(d time.Duration) int32 { return int32(d / time.Second) }
	return &v1.SunoTuningSettings{
		FailoverAttempts:                    int32(t.FailoverAttempts),
		CooldownRateLimitedSeconds:          sec(t.CooldownRateLimited),
		CooldownOutOfCreditsSeconds:         sec(t.CooldownOutOfCredits),
		CooldownUpstreamErrorSeconds:        sec(t.CooldownUpstream),
		CooldownTokenRefreshSeconds:         sec(t.CooldownTokenRefresh),
		CooldownProxyInvalidSeconds:         sec(t.CooldownProxyInvalid),
		TokenRefusalThreshold:               int32(t.TokenRefusalThreshold),
		TokenRefusalWindowSeconds:           sec(t.TokenRefusalWindow),
		RefreshLockTtlSeconds:               sec(t.RefreshLockTTL),
		RefreshLockWaitSeconds:              sec(t.RefreshLockWait),
		ClipSubmitTimeoutSeconds:            sec(t.SubmitTimeout),
		ClipSubmitRetryIntervalSeconds:      sec(t.SubmitRetryInterval),
		ClipPollTimeoutSeconds:              sec(t.PollTimeout),
		ClipIngestTimeoutSeconds:            sec(t.IngestTimeout),
		ClipSubmitAttemptTimeoutSeconds:     sec(t.SubmitAttemptTimeout),
		ClipPollAttemptTimeoutSeconds:       sec(t.PollAttemptTimeout),
		ClipIngestAttemptTimeoutSeconds:     sec(t.IngestAttemptTimeout),
		ClipStaleAfterSeconds:               sec(t.StaleAfter),
		MaintenanceClipSweepIntervalSeconds: sec(t.ClipSweepInterval),
		VoiceInstancesPerGroup:              int32(t.VoiceInstancesPerGroup),
		VoiceIdleAfterSeconds:               sec(t.VoiceIdleAfter),
		VoiceDormantAfterSeconds:            sec(t.VoiceDormantAfter),
		VoiceSlotReleaseThresholdPercent:    int32(t.VoiceSlotReleaseThreshold),
		VoiceDormantSweepIntervalSeconds:    sec(t.VoiceDormantSweepInterval),
		VoiceWaitTimeoutSeconds:             sec(t.VoiceWaitTimeout),
		FileIdleRetentionSeconds:            sec(t.FileIdleRetention),
	}
}

func convertCaptchaSettings(req *v1.CaptchaSettings) (biz.CaptchaSettingsInput, error) {
	for name, v := range map[string]string{
		"provider":  req.GetProvider(),
		"baseUrl":   req.GetBaseUrl(),
		"clientKey": req.GetClientKey(),
	} {
		if utf8.RuneCountInString(v) > maxOIDCField {
			return biz.CaptchaSettingsInput{}, biz.Invalid(name + ": too long")
		}
	}
	return biz.CaptchaSettingsInput{
		Enabled:        req.GetEnabled(),
		Provider:       req.GetProvider(),
		BaseURL:        req.GetBaseUrl(),
		ClientKey:      req.GetClientKey(),
		TimeoutSeconds: req.GetTimeoutSeconds(),
	}, nil
}

func captchaSettingsReply(c biz.CaptchaSettings) *v1.CaptchaSettings {
	return &v1.CaptchaSettings{
		Enabled:        c.Enabled,
		Provider:       c.Provider,
		BaseUrl:        c.BaseURL,
		ClientKeySet:   c.ClientKeySet,
		TimeoutSeconds: c.TimeoutSeconds,
	}
}

func convertObjectStorageSettings(req *v1.ObjectStorageSettings) (biz.ObjectStorageSettingsInput, error) {
	for name, v := range map[string]string{
		"provider":       req.GetProvider(),
		"endpoint":       req.GetEndpoint(),
		"publicEndpoint": req.GetPublicEndpoint(),
		"region":         req.GetRegion(),
		"bucket":         req.GetBucket(),
		"accessKey":      req.GetAccessKey(),
		"secretKey":      req.GetSecretKey(),
		"bucketLookup":   req.GetBucketLookup(),
		"keyPrefix":      req.GetKeyPrefix(),
	} {
		if utf8.RuneCountInString(v) > maxOIDCField {
			return biz.ObjectStorageSettingsInput{}, biz.Invalid(name + ": too long")
		}
	}
	return biz.ObjectStorageSettingsInput{
		Provider:       req.GetProvider(),
		Endpoint:       req.GetEndpoint(),
		PublicEndpoint: req.GetPublicEndpoint(),
		Region:         req.GetRegion(),
		Bucket:         req.GetBucket(),
		AccessKey:      req.GetAccessKey(),
		SecretKey:      req.GetSecretKey(),
		BucketLookup:   req.GetBucketLookup(),
		KeyPrefix:      req.GetKeyPrefix(),
		CreateBucket:   req.GetCreateBucket(),
		PublicRead:     req.GetPublicRead(),
	}, nil
}

func objectStorageSettingsReply(os biz.ObjectStorageSettings) *v1.ObjectStorageSettings {
	return &v1.ObjectStorageSettings{
		Provider:            os.Provider,
		CloudProvider:       os.CloudProvider,
		Endpoint:            os.Endpoint,
		PublicEndpoint:      os.PublicEndpoint,
		Region:              os.Region,
		Bucket:              os.Bucket,
		AccessKey:           os.AccessKey,
		SecretKeySet:        os.SecretKeySet,
		BucketLookup:        os.BucketLookup,
		KeyPrefix:           os.KeyPrefix,
		CreateBucket:        os.CreateBucket,
		PublicRead:          os.PublicRead,
		LocalDir:            os.LocalDir,
		LocalPublicEndpoint: os.LocalPublicEndpoint,
		LocalPublicRead:     os.LocalPublicRead,
		CloudPublicEndpoint: os.CloudPublicEndpoint,
		CloudPublicRead:     os.CloudPublicRead,
	}
}

func convertMailSettings(req *v1.MailSettings) (biz.MailSettingsInput, error) {
	for name, v := range map[string]string{
		"from":         req.GetFrom(),
		"smtpHost":     req.GetSmtpHost(),
		"smtpUsername": req.GetSmtpUsername(),
		"smtpPassword": req.GetSmtpPassword(),
		"smtpSecurity": req.GetSmtpSecurity(),
	} {
		if len(v) > maxOIDCField {
			return biz.MailSettingsInput{}, biz.Invalid(name + ": too long")
		}
	}
	return biz.MailSettingsInput{
		Enabled:                req.GetEnabled(),
		From:                   req.GetFrom(),
		SMTPHost:               req.GetSmtpHost(),
		SMTPPort:               req.GetSmtpPort(),
		SMTPUsername:           req.GetSmtpUsername(),
		SMTPPassword:           req.GetSmtpPassword(),
		SMTPSecurity:           req.GetSmtpSecurity(),
		SMTPInsecureSkipVerify: req.GetSmtpInsecureSkipVerify(),
		TimeoutSeconds:         req.GetTimeoutSeconds(),
	}, nil
}

func mailSettingsReply(m biz.MailSettings) *v1.MailSettings {
	return &v1.MailSettings{
		Enabled:                m.Enabled,
		From:                   m.From,
		SmtpHost:               m.SMTPHost,
		SmtpPort:               m.SMTPPort,
		SmtpUsername:           m.SMTPUsername,
		SmtpPasswordSet:        m.SMTPPasswordSet,
		SmtpSecurity:           m.SMTPSecurity,
		SmtpInsecureSkipVerify: m.SMTPInsecureSkipVerify,
		TimeoutSeconds:         m.TimeoutSeconds,
	}
}

const (
	maxOIDCField   = 512
	maxOIDCListLen = 50
)

func convertOidcSettings(req *v1.OidcSettings) (biz.OIDCSettingsInput, error) {
	for name, v := range map[string]string{
		"buttonLabel":  req.GetButtonLabel(),
		"issuer":       req.GetIssuer(),
		"clientId":     req.GetClientId(),
		"clientSecret": req.GetClientSecret(),
	} {
		if len(v) > maxOIDCField {
			return biz.OIDCSettingsInput{}, biz.Invalid(name + ": at most 512 characters")
		}
	}
	if utf8.RuneCountInString(req.GetButtonLabel()) > 32 {
		return biz.OIDCSettingsInput{}, biz.Invalid("buttonLabel: at most 32 characters")
	}
	if len(req.GetScopes()) > maxOIDCListLen || len(req.GetAllowedEmailDomains()) > maxOIDCListLen {
		return biz.OIDCSettingsInput{}, biz.Invalid("scopes, allowedEmailDomains: at most 50 entries")
	}
	in := biz.OIDCSettingsInput{
		OIDCSettings: biz.OIDCSettings{
			Enabled:               req.GetEnabled(),
			ButtonLabel:           req.GetButtonLabel(),
			Issuer:                req.GetIssuer(),
			ClientID:              req.GetClientId(),
			Scopes:                req.GetScopes(),
			AutoCreateUsers:       req.GetAutoCreateUsers(),
			AllowedEmailDomains:   req.GetAllowedEmailDomains(),
			PasswordLoginDisabled: req.GetPasswordLoginDisabled(),
			AllowUnverifiedEmail:  req.GetAllowUnverifiedEmail(),
		},
		ClientSecret: req.GetClientSecret(),
	}
	if req.GetDefaultRoleId() != "" {
		id, err := parseID("defaultRoleId", req.GetDefaultRoleId())
		if err != nil {
			return biz.OIDCSettingsInput{}, err
		}
		in.DefaultRoleID = &id
	}
	return in, nil
}

// oidcReply never carries the client secret, only whether one is stored.
func (s *SettingService) oidcReply(ctx context.Context, o biz.OIDCSettings) *v1.OidcSettings {
	r := &v1.OidcSettings{
		Enabled:               o.Enabled,
		ButtonLabel:           o.ButtonLabel,
		Issuer:                o.Issuer,
		ClientId:              o.ClientID,
		ClientSecretSet:       o.ClientSecretSealed != "",
		Scopes:                o.Scopes,
		AutoCreateUsers:       o.AutoCreateUsers,
		AllowedEmailDomains:   o.AllowedEmailDomains,
		PasswordLoginDisabled: o.PasswordLoginDisabled,
		RedirectUrl:           s.uc.OIDCRedirectURL(ctx),
		AllowUnverifiedEmail:  o.AllowUnverifiedEmail,
	}
	if r.Scopes == nil {
		r.Scopes = []string{}
	}
	if r.AllowedEmailDomains == nil {
		r.AllowedEmailDomains = []string{}
	}
	if o.DefaultRoleID != nil {
		r.DefaultRoleId = o.DefaultRoleID.String()
	}
	return r
}

func (s *SettingService) UpdateAuthSettings(ctx context.Context, req *v1.AuthSettings) (*v1.AuthSettings, error) {
	if utf8.RuneCountInString(req.GetPublicBaseUrl()) > maxOIDCField {
		return nil, biz.Invalid("publicBaseUrl: too long")
	}
	a, err := s.uc.SaveAuth(ctx, biz.AuthSettings{
		RegistrationEnabled:       req.GetRegistrationEnabled(),
		EmailVerificationRequired: req.GetEmailVerificationRequired(),
		PublicBaseURL:             req.GetPublicBaseUrl(),
		SessionTTLSeconds:         req.GetSessionTtlSeconds(),
		EmailVerifyTTLSeconds:     req.GetEmailVerifyTtlSeconds(),
		PasswordResetTTLSeconds:   req.GetPasswordResetTtlSeconds(),
		EnableDocs:                req.GetEnableDocs(),
	})
	if err != nil {
		return nil, err
	}
	return authSettingsReply(a), nil
}

func authSettingsReply(a biz.AuthSettings) *v1.AuthSettings {
	return &v1.AuthSettings{
		RegistrationEnabled:       a.RegistrationEnabled,
		EmailVerificationRequired: a.EmailVerificationRequired,
		PublicBaseUrl:             a.PublicBaseURL,
		SessionTtlSeconds:         a.SessionTTLSeconds,
		EmailVerifyTtlSeconds:     a.EmailVerifyTTLSeconds,
		PasswordResetTtlSeconds:   a.PasswordResetTTLSeconds,
		EnableDocs:                a.EnableDocs,
	}
}
