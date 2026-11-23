package main

import (
	"log/slog"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/data"
	"github.com/aapeli/suno2api-go/internal/server"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3"
)

// buildApp explicitly assembles all layers (data -> biz -> service -> server)
// and returns the Kratos application along with a LIFO cleanup function.
func buildApp(confServer *conf.Server, confData *conf.Data, auth *conf.Auth, logger *slog.Logger) (*kratos.App, func(), error) {
	d, cleanupData, err := data.NewData(confData)
	if err != nil {
		return nil, nil, err
	}

	// Shared crypto, options & transport helpers.
	box, err := biz.NewSecretBox(auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	authOptions := biz.NewAuthOptions(auth)
	cookies := service.NewCookies(auth, authOptions)
	ipResolver, err := service.NewClientIP(confServer)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}

	// Data repositories & external clients.
	todoRepo := data.NewTodoRepo(d)
	userRepo := data.NewUserRepo(d)
	roleRepo := data.NewRoleRepo(d)
	settingRepo := data.NewSettingRepo(d)
	authStateRepo := data.NewAuthStateRepo(d, auth)
	adminAPIKeyRepo := data.NewAdminAPIKeyRepo(d)
	healthRepo := data.NewHealthRepo(d)
	mailQueue := data.NewMailQueue(d)
	oidcProvider := data.NewOIDCProvider()
	captchaProvider := data.NewCaptchaProvider()
	objectStorageTester := data.NewObjectStorageTester()
	mailTester := data.NewMailTester()

	sunoAccountRepo := data.NewSunoAccountRepo(d)
	sunoAccountStateRepo := data.NewSunoAccountStateRepo(d)
	sunoOAuthClient := data.NewSunoOAuthClient()
	sunoMCPClient := data.NewSunoMCPClient()
	sunoGroupRepo := data.NewSunoGroupRepo(d)
	sunoProxyRepo := data.NewSunoProxyRepo(d)
	sunoProxyProber := data.NewSunoProxyProber()
	sunoAPIKeyRepo := data.NewSunoAPIKeyRepo(d)
	sunoResourceRepo := data.NewSunoResourceRepo(d)
	sunoUsageLogRepo := data.NewSunoUsageLogRepo(d)
	sunoClipRepo := data.NewSunoClipRepo(d)
	sunoClipQueue := data.NewSunoClipQueue(d)

	objectStore, err := data.NewObjectStore(confData, settingRepo, box)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}

	// Business usecases.
	todoUC := biz.NewTodoUsecase(todoRepo)
	authUC := biz.NewAuthUsecase(userRepo, roleRepo, settingRepo, authStateRepo, adminAPIKeyRepo, mailQueue, box, oidcProvider, authOptions)
	accountUC := biz.NewAccountUsecase(userRepo, authStateRepo, adminAPIKeyRepo, authOptions)
	userUC := biz.NewUserUsecase(userRepo, roleRepo, authStateRepo)
	roleUC := biz.NewRoleUsecase(roleRepo, authStateRepo)
	settingUC := biz.NewSettingUsecase(settingRepo, roleRepo, box, oidcProvider, captchaProvider, objectStorageTester, mailTester, authOptions)
	healthUC := biz.NewHealthUsecase(healthRepo)
	captchaSolver := biz.NewCaptchaSolver(settingRepo, box, captchaProvider)

	sunoProxyUC, err := biz.NewSunoProxyUsecase(sunoProxyRepo, sunoProxyProber, auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	sunoAccountUC, err := biz.NewSunoAccountUsecase(sunoAccountRepo, sunoAccountStateRepo, sunoOAuthClient, sunoMCPClient, sunoProxyUC, auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	sunoGroupUC := biz.NewSunoGroupUsecase(sunoGroupRepo)
	sunoAPIKeyUC := biz.NewSunoAPIKeyUsecase(sunoAPIKeyRepo)
	sunoUsageUC := biz.NewSunoUsageUsecase(sunoUsageLogRepo, sunoAccountRepo, sunoAccountStateRepo, sunoAPIKeyRepo)

	sunoDrivers := data.NewSunoDrivers(captchaSolver)
	sunoClipPipelineUC := biz.NewSunoClipPipelineUsecase(sunoClipRepo, sunoClipQueue, objectStore, sunoAccountRepo, sunoAccountUC, sunoProxyUC, sunoDrivers)
	sunoGatewayUC := biz.NewSunoGatewayUsecase(sunoAPIKeyUC, sunoAPIKeyRepo, sunoAccountRepo, sunoAccountStateRepo, sunoResourceRepo, sunoUsageLogRepo, sunoAccountUC, sunoProxyUC, sunoClipPipelineUC, sunoDrivers)

	// HTTP services & server.
	services := &server.Services{
		Todo:          service.NewTodoService(todoUC),
		Auth:          service.NewAuthService(authUC, cookies, ipResolver),
		Account:       service.NewAccountService(accountUC),
		User:          service.NewUserService(userUC),
		Role:          service.NewRoleService(roleUC),
		Setting:       service.NewSettingService(settingUC),
		Health:        service.NewHealthService(healthUC),
		SunoAccount:   service.NewSunoAccountService(sunoAccountUC, sunoGatewayUC, ipResolver),
		SunoGroup:     service.NewSunoGroupService(sunoGroupUC),
		SunoProxy:     service.NewSunoProxyService(sunoProxyUC),
		SunoAPIKey:    service.NewSunoAPIKeyService(sunoAPIKeyUC),
		SunoUsage:     service.NewSunoUsageService(sunoUsageUC),
		SunoGateway:   service.NewSunoGatewayService(sunoGatewayUC, ipResolver),
		Docs:          service.NewDocsService(authUC, cookies),
		Authenticator: service.NewAuthenticator(authUC, cookies),
	}

	metrics, cleanupMetrics, err := server.NewMetrics(confServer)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	httpServer := server.NewHTTPServer(confServer, services, metrics)

	// Background worker.
	mailer, err := data.NewMailer(confData, settingRepo, box)
	if err != nil {
		cleanupMetrics()
		cleanupData()
		return nil, nil, err
	}
	mailUC := biz.NewMailUsecase(mailer)
	maintenanceUC := biz.NewMaintenanceUsecase(authStateRepo)
	taskSvc := service.NewTaskService(mailUC, maintenanceUC, sunoProxyUC, sunoClipPipelineUC, sunoAccountUC, sunoGatewayUC)
	worker, err := server.NewWorker(confServer, data.RedisClient(d), taskSvc)
	if err != nil {
		cleanupMetrics()
		cleanupData()
		return nil, nil, err
	}

	app := newApp(logger, httpServer, metrics, worker)
	return app, func() {
		cleanupMetrics()
		cleanupData()
	}, nil
}

// buildUsers assembles only the user usecase for the create-superuser CLI command.
func buildUsers(confData *conf.Data, auth *conf.Auth) (*biz.UserUsecase, func(), error) {
	d, cleanupData, err := data.NewData(confData)
	if err != nil {
		return nil, nil, err
	}
	userUC := biz.NewUserUsecase(
		data.NewUserRepo(d),
		data.NewRoleRepo(d),
		data.NewAuthStateRepo(d, auth),
	)
	return userUC, cleanupData, nil
}
