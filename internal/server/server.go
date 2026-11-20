package server

import (
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/google/wire"
)

// ProviderSet is server providers.
var ProviderSet = wire.NewSet(wire.Struct(new(Services), "*"), NewHTTPServer, NewMetrics, NewWorker)

// Services are the API implementations the HTTP server registers.
type Services struct {
	Todo        *service.TodoService
	Auth        *service.AuthService
	OIDC        *service.OIDCService
	Account     *service.AccountService
	User        *service.UserService
	Role        *service.RoleService
	Setting     *service.SettingService
	Health      *service.HealthService
	SunoAccount *service.SunoAccountService
	SunoGroup   *service.SunoGroupService
	SunoProxy   *service.SunoProxyService
	SunoAPIKey  *service.SunoAPIKeyService
	SunoUsage   *service.SunoUsageService
	SunoGateway *service.SunoGatewayService
	Docs        *service.DocsService

	Authenticator *service.Authenticator
}
