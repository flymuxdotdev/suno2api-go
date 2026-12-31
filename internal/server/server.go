package server

import (
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"
	"github.com/flymuxdotdev/suno2api-go/internal/service"
)

// Services are the API implementations the HTTP server registers.
type Services struct {
	Auth          *service.AuthService
	Account       *service.AccountService
	User          *service.UserService
	Role          *service.RoleService
	Setting       *service.SettingService
	System        *service.SystemService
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
	Media         *service.MediaService

	Authenticator *service.Authenticator
	ClientIP      *clientip.Resolver
}
