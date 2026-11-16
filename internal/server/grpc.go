package server

import (
	iamv1 "github.com/aapeli/suno2api-go/api/iam/v1"
	v1 "github.com/aapeli/suno2api-go/api/todo/v1"
	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/go-kratos/kratos/v3/middleware/recovery"
	"github.com/go-kratos/kratos/v3/transport/grpc"
)

// NewGRPCServer new a gRPC server, or nil when the config has no
// server.grpc section: the API is served over HTTP only for now. Add the
// section back (with an addr) to turn gRPC on again; note that sessions are
// a browser cookie, so gRPC calls get 401 until the API has a token scheme.
func NewGRPCServer(c *conf.Server, svc *Services) *grpc.Server {
	if c.GetGrpc().GetAddr() == "" {
		return nil
	}
	var opts = []grpc.ServerOption{
		grpc.Middleware(
			recovery.Recovery(),
			svc.Authenticator.Middleware(),
		),
	}
	if c.Grpc.Network != "" {
		opts = append(opts, grpc.Network(c.Grpc.Network))
	}
	if c.Grpc.Addr != "" {
		opts = append(opts, grpc.Address(c.Grpc.Addr))
	}
	if c.Grpc.Timeout != nil {
		opts = append(opts, grpc.Timeout(c.Grpc.Timeout.AsDuration()))
	}
	srv := grpc.NewServer(opts...)
	v1.RegisterTodoServiceServer(srv, svc.Todo)
	iamv1.RegisterAuthServiceServer(srv, svc.Auth)
	iamv1.RegisterAccountServiceServer(srv, svc.Account)
	iamv1.RegisterUserServiceServer(srv, svc.User)
	iamv1.RegisterRoleServiceServer(srv, svc.Role)
	iamv1.RegisterSettingServiceServer(srv, svc.Setting)
	return srv
}
