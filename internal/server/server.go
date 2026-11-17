package server

import (
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/google/wire"
)

// ProviderSet is server providers.
var ProviderSet = wire.NewSet(wire.Struct(new(Services), "*"), NewGRPCServer, NewHTTPServer, NewMetrics)

// Services are the API implementations both servers register.
type Services struct {
	Todo    *service.TodoService
	Auth    *service.AuthService
	Account *service.AccountService
	User    *service.UserService
	Role    *service.RoleService
	Setting *service.SettingService

	Authenticator *service.Authenticator
}
