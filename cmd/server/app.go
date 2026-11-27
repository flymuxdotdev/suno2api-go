package main

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/data"
	"github.com/aapeli/suno2api-go/internal/server"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3"
)

// buildApp explicitly assembles all layers (data -> biz -> service -> server)
// and returns the Kratos application along with a LIFO cleanup function.
func buildApp(confServer *conf.Server, confData *conf.Data, auth *conf.Auth, voice *conf.Voice, suno *conf.Suno, logger *slog.Logger) (*kratos.App, func(), error) {
	// Read first, so that a setting that cannot be used stops the server
	// before it has connected anywhere.
	tuning, err := biz.SunoTuningFromConfig(suno)
	if err != nil {
		return nil, nil, err
	}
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
	mailBox, err := biz.NewMailBox(auth)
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
	userRepo := data.NewUserRepo(d)
	roleRepo := data.NewRoleRepo(d)
	settingRepo := data.NewSettingRepo(d)
	authStateRepo := data.NewAuthStateRepo(d, auth)
	adminAPIKeyRepo := data.NewAdminAPIKeyRepo(d)
	healthRepo := data.NewHealthRepo(d)
	mailQueue := data.NewMailQueue(d, mailBox)
	oidcProvider := data.NewOIDCProvider()
	captchaProvider := data.NewCaptchaProvider()
	objectStorageTester := data.NewObjectStorageTester()
	mailTester := data.NewMailTester()

	sunoAccountRepo := data.NewSunoAccountRepo(d)
	sunoAccountStateRepo := data.NewSunoAccountStateRepo(d)
	sunoOAuthClient := data.NewSunoOAuthClient()
	sunoGroupRepo := data.NewSunoGroupRepo(d)
	sunoProxyRepo := data.NewSunoProxyRepo(d)
	sunoProxyProber := data.NewSunoProxyProber()
	sunoAPIKeyRepo := data.NewSunoAPIKeyRepo(d)
	sunoResourceRepo := data.NewSunoResourceRepo(d)
	sunoUsageLogRepo := data.NewSunoUsageLogRepo(d)
	sunoClipRepo := data.NewSunoClipRepo(d)
	sunoTaskRepo := data.NewSunoTaskRepo(d)
	sunoClipQueue := data.NewSunoClipQueue(d, tuning)

	objectStore := data.NewObjectStore(settingRepo, box)

	// Business usecases.
	authUC := biz.NewAuthUsecase(userRepo, roleRepo, settingRepo, authStateRepo, adminAPIKeyRepo, mailQueue, box, oidcProvider, authOptions)
	accountUC := biz.NewAccountUsecase(userRepo, authStateRepo, adminAPIKeyRepo, authOptions)
	userUC := biz.NewUserUsecase(userRepo, roleRepo, authStateRepo, adminAPIKeyRepo, authOptions)
	roleUC := biz.NewRoleUsecase(roleRepo, authStateRepo)
	settingUC := biz.NewSettingUsecase(settingRepo, roleRepo, box, oidcProvider, captchaProvider, objectStorageTester, mailTester, authOptions)
	healthUC := biz.NewHealthUsecase(healthRepo)
	captchaSolver := biz.NewCaptchaSolver(settingRepo, box, captchaProvider)

	sunoProxyUC, err := biz.NewSunoProxyUsecase(sunoProxyRepo, sunoProxyProber, auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	sunoAccountUC, err := biz.NewSunoAccountUsecase(sunoAccountRepo, sunoAccountStateRepo, sunoOAuthClient, sunoProxyUC, auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	sunoAccountUC.UseTuning(tuning)
	sunoGroupUC := biz.NewSunoGroupUsecase(sunoGroupRepo)
	sunoAPIKeyUC := biz.NewSunoAPIKeyUsecase(sunoAPIKeyRepo)
	sunoUsageUC := biz.NewSunoUsageUsecase(sunoUsageLogRepo, sunoAccountRepo, sunoAccountStateRepo, sunoAPIKeyRepo, sunoClipRepo, objectStore)

	sunoDrivers := data.NewSunoDrivers(d, objectStore, captchaSolver)
	sunoClipPipelineUC := biz.NewSunoClipPipelineUsecase(sunoClipRepo, sunoTaskRepo, sunoClipQueue, objectStore, sunoAccountRepo, sunoAccountUC, sunoProxyUC, sunoDrivers)
	sunoClipPipelineUC.AddObserver(biz.NewUsageLogClipObserver(sunoUsageLogRepo))
	sunoClipPipelineUC.UseTuning(tuning)
	sunoGatewayUC := biz.NewSunoGatewayUsecase(sunoAPIKeyUC, sunoAPIKeyRepo, sunoAccountRepo, sunoAccountStateRepo, sunoResourceRepo, sunoUsageLogRepo, sunoAccountUC, sunoProxyUC, sunoClipPipelineUC, sunoDrivers)
	sunoGatewayUC.UseTuning(tuning)
	sunoGatewayUC.UseGroups(sunoGroupRepo)
	sunoVoiceUC, err := newSunoVoiceUsecase(voice, d, tuning, sunoAPIKeyRepo, sunoAccountRepo, sunoAccountStateRepo, sunoAccountUC, sunoProxyUC, objectStore, sunoDrivers, sunoUsageLogRepo, sunoTaskRepo)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	sunoVoiceUC.UseTuning(tuning)
	sunoGatewayUC.UseVoices(sunoVoiceUC)

	// HTTP services & server.
	services := &server.Services{
		Auth:          service.NewAuthService(authUC, cookies, ipResolver),
		Account:       service.NewAccountService(accountUC, cookies, ipResolver),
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
		Authenticator: service.NewAuthenticator(authUC, cookies).WithV0Keys(sunoAPIKeyUC),
	}

	metrics, cleanupMetrics, err := server.NewMetrics(confServer)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	httpServer := server.NewHTTPServer(confServer, services, metrics)

	// Background worker.
	mailer := data.NewMailer(settingRepo, box)
	mailUC := biz.NewMailUsecase(mailer, mailBox)
	maintenanceUC := biz.NewMaintenanceUsecase(authStateRepo)
	taskSvc := service.NewTaskService(mailUC, maintenanceUC, sunoProxyUC, sunoAccountUC, sunoClipPipelineUC, sunoGatewayUC, sunoVoiceUC)
	worker, err := server.NewWorker(confServer, data.RedisClient(d), taskSvc, tuning)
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

// voiceProviderVolcengine is the only cloning provider implemented.
const voiceProviderVolcengine = "volcengine"

// newSunoVoiceUsecase assembles the voice usecase. With voice cloning
// disabled it returns a usecase that refuses every voice route: the gateway
// then answers them with 503.
func newSunoVoiceUsecase(
	cfg *conf.Voice,
	d *data.Data,
	tuning biz.SunoTuning,
	keys biz.SunoAPIKeyRepo,
	accounts biz.SunoAccountRepo,
	state biz.SunoAccountStateRepo,
	tokens biz.SunoTokenProvider,
	proxies biz.SunoProxyResolver,
	store biz.ObjectStore,
	drivers []biz.SunoDriver,
	logs biz.SunoUsageLogRepo,
	tasks biz.SunoTaskRepo,
) (*biz.SunoVoiceUsecase, error) {
	voices := data.NewSunoVoiceRepo(d)
	enrolments := data.NewSunoVoiceEnrolmentRepo(d)
	queue := data.NewSunoVoiceQueue(d, tuning)
	if cfg == nil || !cfg.GetEnabled() {
		return biz.NewSunoVoiceUsecase(voices, enrolments, tasks, keys, accounts, state, tokens, proxies, store, drivers, nil, nil, queue, logs), nil
	}
	if provider := cfg.GetProvider(); provider != "" && provider != voiceProviderVolcengine {
		return nil, fmt.Errorf("voice.provider %q is not supported: only %q is", provider, voiceProviderVolcengine)
	}
	if cfg.GetApiKey() == "" {
		return nil, errors.New("voice.enabled needs voice.api_key")
	}
	// Nearly every phone records AAC. A build that cannot decode it would
	// turn those recordings away one by one; better not to start.
	if !data.AACDecodingEnabled() {
		return nil, errors.New("voice.enabled needs AAC decoding: build with -tags aacfdk")
	}
	timeout := time.Duration(cfg.GetTimeoutSeconds()) * time.Second
	cloner := data.NewVolcengineVoiceCloner(cfg.GetApiKey(), cfg.GetBaseUrl(), timeout)
	audio := data.NewAudioConverter()
	return biz.NewSunoVoiceUsecase(voices, enrolments, tasks, keys, accounts, state, tokens, proxies, store, drivers, cloner, audio, queue, logs), nil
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
		data.NewAdminAPIKeyRepo(d),
		biz.NewAuthOptions(auth),
	)
	return userUC, cleanupData, nil
}
