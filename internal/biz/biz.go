package biz

import "github.com/google/wire"

// ProviderSet is biz providers.
var ProviderSet = wire.NewSet(NewTodoUsecase,
	NewAuthOptions, NewSecretBox,
	NewAuthUsecase, NewAccountUsecase, NewUserUsecase, NewRoleUsecase, NewSettingUsecase,
	NewHealthUsecase, NewMailUsecase, NewMaintenanceUsecase, NewSunoAccountUsecase, NewSunoGroupUsecase, NewSunoProxyUsecase, NewSunoAPIKeyUsecase,
	wire.Bind(new(SunoProxyResolver), new(*SunoProxyUsecase)))
