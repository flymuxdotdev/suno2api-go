//go:build wireinject
// +build wireinject

// The build tag makes sure the stub is not built in the final build.

package main

import (
	"log/slog"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/data"
	"github.com/aapeli/suno2api-go/internal/server"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3"
	"github.com/google/wire"
)

// wireApp init kratos application.
func wireApp(*conf.Server, *conf.Data, *conf.Auth, *slog.Logger) (*kratos.App, func(), error) {
	panic(wire.Build(server.ProviderSet, data.ProviderSet, biz.ProviderSet, service.ProviderSet, newApp))
}

// wireUsers builds the user usecase alone, for the create-superuser command.
func wireUsers(*conf.Data, *conf.Auth) (*biz.UserUsecase, func(), error) {
	panic(wire.Build(data.ProviderSet, biz.ProviderSet))
}
