package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/server"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/log"
)

// buildApp explicitly assembles all layers (data -> biz -> service -> server)
// and returns the Kratos application along with a LIFO cleanup function.
func buildApp(confServer *conf.Server, confData *conf.Data, auth *conf.Auth, upd *conf.Update, build biz.BuildInfo, logger *slog.Logger) (*kratos.App, func(), error) {
	d, cleanupData, err := data.NewData(confData)
	if err != nil {
		return nil, nil, err
	}

	settingRepo := data.NewSettingRepo(d)
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStartup()
	auth, secretSource, err := resolveAndVerifyAuthSecret(startupCtx, auth, settingRepo, d.HasEncryptedSecrets)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}

	// Shared crypto, cookies & client IP resolver.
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
	mediaSigningKey, err := biz.NewMediaSigningKey(auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	cookies := service.NewCookies(auth)
	ipResolver, err := service.NewClientIP(confServer)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}

	// Data repositories & external clients.
	userRepo := data.NewUserRepo(d)
	roleRepo := data.NewRoleRepo(d)
	authStateRepo := data.NewAuthStateRepo(d)
	adminAPIKeyRepo := data.NewAdminAPIKeyRepo(d)
	healthRepo := data.NewHealthRepo(d)
	mailQueue := data.NewMailQueue(d, mailBox)
	oidcProvider := data.NewOIDCProvider()
	captchaProvider := data.NewCaptchaProvider()
	localStorageDir := strings.TrimSpace(confData.GetStorage().GetLocalDir())
	localStorageOpts := data.LocalStorageOptions{
		LocalDir:   localStorageDir,
		SigningKey: mediaSigningKey,
		Settings:   settingRepo,
	}
	objectStorageTester := data.NewObjectStorageTester(localStorageOpts)
	mailTester := data.NewMailTester()
	voiceClonerFactory := data.NewVoiceClonerFactory()
	tuningStore := biz.NewSunoTuningStore(settingRepo)
	modelMappingStore := biz.NewSunoModelMappingStore(settingRepo)

	// Every change that takes an account out of service queues a look at
	// the voices on it, whoever writes the change.
	sunoVoiceQueue := data.NewSunoVoiceQueue(d, tuningStore)
	sunoAccountRepo := biz.ObserveSunoAccountRepo(data.NewSunoAccountRepo(d), sunoVoiceQueue, tuningStore)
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
	sunoClipQueue := data.NewSunoClipQueue(d, tuningStore)

	objectStore := data.NewObjectStore(settingRepo, box, localStorageOpts)

	// Business usecases.
	authUC := biz.NewAuthUsecase(userRepo, roleRepo, settingRepo, authStateRepo, adminAPIKeyRepo, mailQueue, box, oidcProvider)
	accountUC := biz.NewAccountUsecase(userRepo, authStateRepo, adminAPIKeyRepo, settingRepo)
	userUC := biz.NewUserUsecase(userRepo, roleRepo, authStateRepo, adminAPIKeyRepo, settingRepo)
	roleUC := biz.NewRoleUsecase(roleRepo, authStateRepo)
	settingUC := biz.NewSettingUsecase(settingRepo, roleRepo, box, oidcProvider, captchaProvider, objectStorageTester, mailTester, voiceClonerFactory, tuningStore)
	settingUC.SetLocalStorageDir(localStorageDir)
	settingUC.SetModelMappingStore(modelMappingStore)
	settingUC.SetOnAuthSettingsSaved(func() {
		authUC.InvalidateAuthSettingsCache()
		data.InvalidateObjectStoreCache(objectStore)
	})
	settingUC.SetOnObjectStorageSaved(func() {
		data.InvalidateObjectStoreCache(objectStore)
	})
	healthUC := biz.NewHealthUsecase(healthRepo)
	systemUpdateUC := biz.NewSystemUpdateUsecase(
		build,
		upd,
		data.NewSystemUpdateStore(d),
		data.NewGitHubReleaseClient(upd),
		data.NewBinaryUpdater(),
	)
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
	sunoAccountUC.UseTuningSource(tuningStore)
	sunoAccountUC.UseUsageLogs(sunoUsageLogRepo)
	sunoAccountUC.UseGroups(sunoGroupRepo)
	sunoGroupUC := biz.NewSunoGroupUsecase(sunoGroupRepo)
	sunoGroupUC.UseState(sunoAccountStateRepo)
	sunoAPIKeyUC := biz.NewSunoAPIKeyUsecase(sunoAPIKeyRepo)
	sunoUsageUC := biz.NewSunoUsageUsecase(sunoUsageLogRepo, sunoAccountRepo, sunoAccountStateRepo, sunoAPIKeyRepo, sunoClipRepo, objectStore)

	sunoDrivers := data.NewSunoDrivers(d, objectStore, captchaSolver)
	sunoClipPipelineUC := biz.NewSunoClipPipelineUsecase(sunoClipRepo, sunoTaskRepo, sunoClipQueue, objectStore, sunoAccountRepo, sunoAccountUC, sunoProxyUC, sunoDrivers)
	sunoClipPipelineUC.UseState(sunoAccountStateRepo)
	sunoClipPipelineUC.AddObserver(biz.NewUsageLogClipObserver(sunoUsageLogRepo))
	sunoClipPipelineUC.AddObserver(biz.NewAccountSlotReleaseObserver(sunoClipRepo, sunoTaskRepo, sunoAccountStateRepo))
	sunoClipPipelineUC.UseTuningSource(tuningStore)
	audioConverter := data.NewAudioConverter()
	sunoGatewayUC := biz.NewSunoGatewayUsecase(sunoAPIKeyUC, sunoAPIKeyRepo, sunoAccountRepo, sunoAccountStateRepo, sunoResourceRepo, sunoUsageLogRepo, sunoAccountUC, sunoProxyUC, sunoClipPipelineUC, sunoDrivers)
	sunoGatewayUC.UseTuningSource(tuningStore)
	sunoGatewayUC.UseModelMappingSource(modelMappingStore)
	sunoGatewayUC.UseGroups(sunoGroupRepo)
	sunoGatewayUC.UseAudioConverter(audioConverter)
	sunoFileUC := biz.NewSunoFileUsecase(data.NewSunoFileRepo(d), objectStore, data.NewSunoFileQueue(d), data.NewRemoteFetcher(), sunoAPIKeyUC, tuningStore)
	sunoGatewayUC.UseFiles(sunoFileUC)

	sunoVoiceUC := biz.NewSunoVoiceUsecase(
		data.NewSunoVoiceRepo(d),
		data.NewSunoVoiceEnrolmentRepo(d),
		sunoTaskRepo,
		sunoAPIKeyRepo,
		sunoAccountRepo,
		sunoAccountStateRepo,
		sunoAccountUC,
		sunoProxyUC,
		objectStore,
		sunoDrivers,
		biz.NewDynamicVoiceCloner(settingRepo, box, voiceClonerFactory),
		audioConverter,
		sunoVoiceQueue,
		sunoUsageLogRepo,
	)
	sunoVoiceUC.UseTuningSource(tuningStore)
	sunoVoiceUC.UseGroups(sunoGroupRepo)
	sunoVoiceUC.UseClipSources(sunoResourceRepo, sunoClipRepo)
	sunoVoiceUC.UseFiles(sunoFileUC)
	sunoGatewayUC.UseVoices(sunoVoiceUC)

	// Independent ACE Music module (reuses API keys, proxies, groups, object storage & audio converter).
	aceAccountRepo := data.NewAceAccountRepo(d)
	aceAccountStateRepo := data.NewAceAccountStateRepo(d)
	aceClient := data.NewAceUpstreamClient()
	aceTaskRepo := data.NewAceTaskRepo(d)
	aceClipRepo := data.NewAceClipRepo(d)
	aceUploadRepo := data.NewAceUploadRepo(d)
	aceClipQueue := data.NewAceClipQueue(d)
	aceAccountUC, err := biz.NewAceAccountUsecase(aceAccountRepo, aceAccountStateRepo, aceClient, sunoProxyUC, auth)
	if err != nil {
		cleanupData()
		return nil, nil, err
	}
	aceClipPipelineUC := biz.NewAceClipPipelineUsecase(aceClipRepo, aceTaskRepo, aceClipQueue, objectStore, aceAccountUC, sunoProxyUC, aceClient)
	aceClipPipelineUC.UseUploads(aceUploadRepo)
	aceGatewayUC := biz.NewAceGatewayUsecase(sunoAPIKeyUC, sunoAPIKeyRepo, aceAccountRepo, aceAccountUC, sunoProxyUC, aceTaskRepo, aceClipRepo, aceClipQueue, aceClipPipelineUC, aceClient, objectStore)
	aceGatewayUC.UseAudioConverter(audioConverter)
	aceGatewayUC.UseUploads(aceUploadRepo)
	aceGatewayUC.UseRemoteFetcher(data.NewRemoteFetcher())

	// HTTP services & server.
	sunoGatewaySvc := service.NewSunoGatewayService(sunoGatewayUC, sunoFileUC, ipResolver)
	services := &server.Services{
		Auth:          service.NewAuthService(authUC, cookies, ipResolver),
		Account:       service.NewAccountService(accountUC, cookies, ipResolver),
		User:          service.NewUserService(userUC),
		Role:          service.NewRoleService(roleUC),
		Setting:       service.NewSettingService(settingUC),
		System:        service.NewSystemService(systemUpdateUC),
		Health:        service.NewHealthService(healthUC),
		SunoAccount:   service.NewSunoAccountService(sunoAccountUC, sunoGatewayUC, ipResolver),
		SunoGroup:     service.NewSunoGroupService(sunoGroupUC),
		SunoProxy:     service.NewSunoProxyService(sunoProxyUC),
		SunoAPIKey:    service.NewSunoAPIKeyService(sunoAPIKeyUC),
		SunoUsage:     service.NewSunoUsageService(sunoUsageUC),
		SunoGateway:   sunoGatewaySvc,
		SunoAPICompat: service.NewSunoAPICompatService(sunoGatewaySvc, sunoGatewayUC, ipResolver),
		AceAccount:    service.NewAceAccountService(aceAccountUC, aceGatewayUC),
		AceGateway:    service.NewAceGatewayService(aceGatewayUC, aceClipPipelineUC),
		Docs:          service.NewDocsService(authUC, cookies),
		Media:         service.NewMediaService(biz.ResolveLocalMediaReader(objectStore)),
		Authenticator: service.NewAuthenticator(authUC, cookies).WithV0Keys(sunoAPIKeyUC),
		ClientIP:      ipResolver,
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
	taskSvc := service.NewTaskService(mailUC, maintenanceUC, sunoProxyUC, sunoClipPipelineUC, sunoGatewayUC, sunoVoiceUC, sunoFileUC).
		WithAce(aceAccountUC, aceClipPipelineUC, aceGatewayUC)
	worker, err := server.NewWorker(confServer, data.RedisClient(d), d.Jobs(), taskSvc, tuningStore)
	if err != nil {
		cleanupMetrics()
		cleanupData()
		return nil, nil, err
	}

	if localStorageDir != "" {
		if cleaned, cerr := data.CleanupStaleLocalTempFiles(localStorageDir, 2*time.Hour); cerr != nil {
			log.Warn("startup cleanup of stale local storage temp files failed", "local_storage_dir", localStorageDir, "err", cerr)
		} else if cleaned > 0 {
			log.Info("cleaned stale local storage temp files at startup", "local_storage_dir", localStorageDir, "count", cleaned)
		}
	}

	log.Info("suno2api runtime components initialized",
		"db_dialect", d.Dialect(),
		"redis_enabled", data.RedisClient(d) != nil,
		"local_storage_dir", localStorageDir,
		"secret_key_source", secretSource,
		"http_addr", confServer.GetHttp().GetAddr(),
	)
	if d.Dialect() == "postgres" && data.RedisClient(d) != nil {
		if provider, _, serr := biz.LoadLocalObjectStorageConfig(startupCtx, settingRepo, localStorageDir); serr == nil && provider == biz.ObjectStorageProviderFilesystem {
			log.Warn("PostgreSQL and Redis are both enabled while active object storage is local filesystem; multi-replica deployments should configure shared cloud object storage or mount a shared volume for data.storage.local_dir",
				"local_storage_dir", localStorageDir,
			)
		}
	}
	if _, totalUsers, uerr := userRepo.List(startupCtx, biz.UserFilter{Limit: 1}); uerr == nil && totalUsers == 0 {
		log.Info("no users exist yet; create the first super administrator before signing in",
			"console_url", localConsoleURL(confServer.GetHttp().GetAddr()),
			"command", fmt.Sprintf("%s create-superuser", os.Args[0]),
		)
	}

	app := newApp(logger, httpServer, metrics, worker)
	return app, func() {
		cleanupMetrics()
		cleanupData()
	}, nil
}

func localConsoleURL(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "http://localhost:8000"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// buildUsers assembles only the user usecase for the create-superuser CLI command.
func buildUsers(confData *conf.Data) (*biz.UserUsecase, func(), error) {
	d, cleanupData, err := data.NewData(confData)
	if err != nil {
		return nil, nil, err
	}
	userUC := biz.NewUserUsecase(
		data.NewUserRepo(d),
		data.NewRoleRepo(d),
		data.NewAuthStateRepo(d),
		data.NewAdminAPIKeyRepo(d),
		data.NewSettingRepo(d),
	)
	return userUC, cleanupData, nil
}
