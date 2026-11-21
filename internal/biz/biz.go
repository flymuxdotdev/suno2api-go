package biz

import "github.com/google/wire"

// ProviderSet is biz providers.
var ProviderSet = wire.NewSet(NewTodoUsecase,
	NewAuthOptions, NewSecretBox,
	NewAuthUsecase, NewAccountUsecase, NewUserUsecase, NewRoleUsecase, NewSettingUsecase,
	NewHealthUsecase, NewMailUsecase, NewMaintenanceUsecase, NewCaptchaSolver,
	NewSunoAccountUsecase, NewSunoGroupUsecase, NewSunoProxyUsecase, NewSunoAPIKeyUsecase,
	NewSunoUsageUsecase, NewSunoClipPipelineUsecase, NewSunoGatewayUsecase,
	wire.Bind(new(SunoProxyResolver), new(*SunoProxyUsecase)),
	wire.Bind(new(SunoTokenProvider), new(*SunoAccountUsecase)))
