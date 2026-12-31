package server

import (
	"github.com/aapeli/suno2api-go/internal/service"
)

// Services are the API implementations the HTTP server registers.
type Services struct {
	Auth          *service.AuthService
	Account       *service.AccountService
	User          *service.UserService
	Role          *service.RoleService
	Setting       *service.SettingService
	Health        *service.HealthService
	SunoAccount   *service.SunoAccountService
	SunoGroup     *service.SunoGroupService
	SunoProxy     *service.SunoProxyService
	SunoAPIKey    *service.SunoAPIKeyService
	SunoUsage     *service.SunoUsageService
	SunoGateway   *service.SunoGatewayService
	SunoAPICompat *service.SunoAPICompatService
	AceAccount    *service.AceAccountService
	AceGateway    *service.AceGatewayService
	Docs          *service.DocsService

	Authenticator *service.Authenticator
}
