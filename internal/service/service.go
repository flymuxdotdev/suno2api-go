package service

import "github.com/google/wire"

// ProviderSet is service providers.
var ProviderSet = wire.NewSet(NewTodoService,
	NewCookies, NewAuthenticator, NewClientIP,
	NewAuthService, NewAccountService, NewUserService, NewRoleService, NewSettingService,
	NewHealthService, NewTaskService, NewSunoAccountService, NewSunoGroupService, NewSunoProxyService, NewSunoAPIKeyService,
	NewSunoUsageService, NewSunoGatewayService, NewDocsService)
