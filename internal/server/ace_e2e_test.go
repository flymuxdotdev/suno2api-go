package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	stdhttp "net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"google.golang.org/protobuf/types/known/durationpb"
)

type e2eFakeAceUpstream struct {
	mu           sync.Mutex
	tier         string
	credits      int32
	songSeq      int
	songs        map[string]*biz.AceUpstreamSong
	audioBytes   []byte
	coverBytes   []byte
	midiBytes    []byte
	stemsPolled  int
	uploadSeq    int
	lastUploaded []byte
}

func newE2EFakeAceUpstream() *e2eFakeAceUpstream {
	return &e2eFakeAceUpstream{
		tier:       biz.AceTierCreator,
		credits:    500,
		songs:      make(map[string]*biz.AceUpstreamSong),
		audioBytes: []byte("ID3-ACE-E2E-MP3-AUDIO"),
		coverBytes: []byte("\x89PNG\r\n\x1a\nACE-COVER"),
		midiBytes:  []byte("MThd\x00\x00\x00\x06\x00\x01\x00\x01\x01\xe0"),
	}
}

func (f *e2eFakeAceUpstream) RefreshSession(_ context.Context, _ biz.ProxyChain, rt string) (*biz.AceSessionResult, error) {
	if strings.TrimSpace(rt) == "" {
		return nil, &biz.AceUpstreamError{StatusCode: 401, Code: "unauthorized", Message: "bad cookie", Revoked: true}
	}
	return &biz.AceSessionResult{
		AccessToken:  "ace-at-" + rt,
		RefreshToken: rt + "-rot",
		ExpiresAt:    time.Now().Add(2 * time.Hour),
		UserID:       "usr_e2e_1",
		Email:        "ace-e2e@example.com",
		Name:         "ACE E2E",
	}, nil
}

func (f *e2eFakeAceUpstream) GetStatus(_ context.Context, _ biz.ProxyChain, _ string) (*biz.AceStatusResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &biz.AceStatusResult{
		UserID: "usr_e2e_1",
		Name:   "ACE E2E",
		Email:  "ace-e2e@example.com",
		Tier:   f.tier,
		PlanID: f.tier,
		Billing: biz.AceAccountBilling{
			Credits:         f.credits,
			RefillCredits:   1000,
			PlanName:        strings.ToUpper(f.tier[:1]) + f.tier[1:],
			SongCost:        5,
			UploadsUsedSec:  12,
			UploadsLimitSec: 3600,
			FetchedAt:       time.Now().UTC(),
		},
		Models: []biz.AceAccountModel{
			{ID: "acemusic-v1", Name: "ACE v1", Free: true, IsDefault: true},
			{ID: "acemusic-v1.1", Name: "ACE v1.1", Free: true, Reads: true},
		},
	}, nil
}

func (f *e2eFakeAceUpstream) CreateAudio(_ context.Context, _ biz.ProxyChain, _ string, in biz.AceCreateAudioInput) ([]biz.AceUpstreamSong, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.songSeq++
	id := fmt.Sprintf("so_e2e_%d", f.songSeq)
	title := in.Title
	if title == "" {
		title = "E2E Generated Song"
	}
	dur := 95.0
	song := &biz.AceUpstreamSong{
		TaskID:      id,
		Capability:  "music_generate",
		Title:       title,
		Status:      "succeeded",
		CoverStatus: "done",
		Model:       in.Model,
		Style:       in.Style,
		Lyrics:      in.Lyrics,
		Description: in.Description,
		Duration:    &dur,
		LocalAudio:  "/data/" + id + ".mp3",
		LocalCover:  "/data/" + id + "-cover.png",
		CreatedAt:   time.Now().Unix(),
		HasScore:    false,
		ScoreStatus: "",
		Stems:       map[string]biz.AceUpstreamStemGroup{},
	}
	f.songs[id] = song
	return []biz.AceUpstreamSong{*song}, nil
}

func (f *e2eFakeAceUpstream) GetSong(_ context.Context, _ biz.ProxyChain, _, clipID string) (*biz.AceUpstreamSong, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.songs[clipID]
	if !ok {
		return nil, &biz.AceUpstreamError{StatusCode: 404, Code: "not_found", Message: "song not found"}
	}
	cp := *s
	return &cp, nil
}

func (f *e2eFakeAceUpstream) GetFileParts(_ context.Context, _ biz.ProxyChain, _, clipID, kind string) (*biz.AceFileParts, error) {
	return &biz.AceFileParts{
		AudioURL: fmt.Sprintf("https://r2.acemusic.test/audio/%s.%s", clipID, kind),
		CoverURL: fmt.Sprintf("https://r2.acemusic.test/cover/%s.png", clipID),
		Kind:     kind,
	}, nil
}

func (f *e2eFakeAceUpstream) FetchMedia(_ context.Context, _ biz.ProxyChain, _, rawURL string) ([]byte, string, error) {
	switch {
	case strings.Contains(rawURL, "cover"):
		return f.coverBytes, "image/png", nil
	case strings.Contains(rawURL, ".mid"):
		return f.midiBytes, "audio/midi", nil
	default:
		return f.audioBytes, "audio/mpeg", nil
	}
}

func (f *e2eFakeAceUpstream) UpsampleStyle(_ context.Context, _ biz.ProxyChain, _, style, _, _ string) (string, error) {
	return "expanded: " + style, nil
}

func (f *e2eFakeAceUpstream) UploadCheck(_ context.Context, _ biz.ProxyChain, _ string, _, _ float64) error {
	return nil
}

func (f *e2eFakeAceUpstream) UploadAudio(_ context.Context, _ biz.ProxyChain, _, _, _, title string, data []byte) (*biz.AceUploadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadSeq++
	f.lastUploaded = append([]byte(nil), data...)
	dur := 32.5
	id := fmt.Sprintf("so_up_%d", f.uploadSeq)
	if title == "" {
		title = "Imported Vocal"
	}
	f.songs[id] = &biz.AceUpstreamSong{
		TaskID:      id,
		Title:       title,
		Status:      "succeeded",
		ScoreStatus: "done",
		HasScore:    true,
		Duration:    &dur,
		Lyrics:      "la la la",
		LocalAudio:  "/data/" + id + ".mp3",
		CreatedAt:   time.Now().Unix(),
		Stems:       map[string]biz.AceUpstreamStemGroup{},
	}
	return &biz.AceUploadResult{
		ID:         id,
		TaskID:     id,
		LocalAudio: "/data/" + id + ".mp3",
		Seconds:    &dur,
	}, nil
}

func (f *e2eFakeAceUpstream) UploadSheet(_ context.Context, _ biz.ProxyChain, _, _ string, data []byte) (*biz.AceUploadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadSeq++
	f.lastUploaded = append([]byte(nil), data...)
	return &biz.AceUploadResult{
		ID: fmt.Sprintf("ctx_sheet_%d", f.uploadSeq),
	}, nil
}

func (f *e2eFakeAceUpstream) UploadMedia(_ context.Context, _ biz.ProxyChain, _, _, _ string, data []byte) (*biz.AceUploadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadSeq++
	f.lastUploaded = append([]byte(nil), data...)
	return &biz.AceUploadResult{
		ID:  fmt.Sprintf("media_%d", f.uploadSeq),
		URL: "https://r2.acemusic.test/media/img.png",
	}, nil
}

func (f *e2eFakeAceUpstream) UploadStepRefAudio(_ context.Context, _ biz.ProxyChain, _, _, _ string, data []byte) (*biz.AceUploadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadSeq++
	f.lastUploaded = append([]byte(nil), data...)
	return &biz.AceUploadResult{
		ID:  fmt.Sprintf("step_%d", f.uploadSeq),
		URL: "https://r2.acemusic.test/step/ref.mp3",
	}, nil
}

func (f *e2eFakeAceUpstream) GetContext(_ context.Context, _ biz.ProxyChain, _, contextID string) (*biz.AceContextResult, error) {
	return &biz.AceContextResult{
		ID:     contextID,
		Status: "succeeded",
		Title:  "Imported Vocal",
		Lyrics: "la la la",
	}, nil
}

func (f *e2eFakeAceUpstream) StartStems(_ context.Context, _ biz.ProxyChain, _, clipID, mode string) (map[string]biz.AceUpstreamStemGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dur := 95.0
	group := biz.AceUpstreamStemGroup{
		Status: "done",
		Tracks: []biz.AceUpstreamStemTrack{
			{ID: "st_vocals", Type: "vocals", LocalAudio: "/data/st_vocals.mp3", Duration: &dur},
			{ID: "st_inst", Type: "instrumental", LocalAudio: "/data/st_inst.mp3", Duration: &dur},
		},
	}
	if s, ok := f.songs[clipID]; ok {
		s.Stems[mode] = group
	}
	return map[string]biz.AceUpstreamStemGroup{mode: group}, nil
}

func (f *e2eFakeAceUpstream) StartTranscribe(_ context.Context, _ biz.ProxyChain, _, clipID string) (*biz.AceUpstreamSong, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.songs[clipID]; ok {
		s.HasScore = true
		s.ScoreStatus = "done"
		cp := *s
		return &cp, nil
	}
	return nil, &biz.AceUpstreamError{StatusCode: 404, Code: "not_found", Message: "song not found"}
}

func (f *e2eFakeAceUpstream) GetScore(_ context.Context, _ biz.ProxyChain, _, _ string) (string, error) {
	return "X:1\nT:E2E\nK:C\nCDEF|", nil
}

func (f *e2eFakeAceUpstream) GetMelody(_ context.Context, _ biz.ProxyChain, _, _ string) (*biz.AceMelodyResult, error) {
	bpm, sec, off := 120.0, 95.0, 0.25
	return &biz.AceMelodyResult{BPM: &bpm, Seconds: &sec, Offset: &off, ScoreJSON: `{"notes":[60,62,64]}`}, nil
}

func (f *e2eFakeAceUpstream) GetMusicXML(_ context.Context, _ biz.ProxyChain, _, _ string) ([]byte, error) {
	return []byte("<score-partwise/>"), nil
}

func (f *e2eFakeAceUpstream) RequestSongDownload(_ context.Context, _ biz.ProxyChain, _, clipID, _ string, _ bool) (*biz.AceDownloadFileResult, error) {
	return &biz.AceDownloadFileResult{
		Ready: true,
		URL:   fmt.Sprintf("https://r2.acemusic.test/midi/%s.mid", clipID),
	}, nil
}

func (f *e2eFakeAceUpstream) GenerateLyrics(_ context.Context, _ biz.ProxyChain, _ string, in biz.AceLyricsInput) (*biz.AceLyricsResult, error) {
	return &biz.AceLyricsResult{Title: "Echoes of " + in.Request, Lyrics: "[Verse]\n" + in.Request}, nil
}

func (f *e2eFakeAceUpstream) SuggestStyleTags(_ context.Context, _ biz.ProxyChain, _, style string, _ []string) (*biz.AceStyleTagsResult, error) {
	return &biz.AceStyleTagsResult{Tags: []string{"synthwave", style}}, nil
}

// TestAceFullChainSQLiteAndWorker exercises the complete ACE end-to-end flow
// over a real Kratos HTTP server, SQLite database, local filesystem ObjectStore,
// signed /media/* downloads, DB-backed worker queue, admin control plane
// (/api/admin/ace/accounts*), and data plane (/ace/v0/*).
func TestAceFullChainSQLiteAndWorker(t *testing.T) {
	ctx := t.Context()

	d, cleanupData, err := data.NewData(&conf.Data{
		Database: &conf.Data_Database{
			Driver:      "sqlite",
			Source:      ":memory:",
			AutoMigrate: true,
		},
	})
	if err != nil {
		t.Fatalf("NewData: %v", err)
	}
	t.Cleanup(cleanupData)

	authConf := &conf.Auth{
		SecretKey:         strings.Repeat("s", 32),
		SessionCookieName: "suno2api_session",
	}
	box, err := biz.NewSecretBox(authConf)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	mailBox, err := biz.NewMailBox(authConf)
	if err != nil {
		t.Fatalf("NewMailBox: %v", err)
	}
	mediaSigningKey, err := biz.NewMediaSigningKey(authConf)
	if err != nil {
		t.Fatalf("NewMediaSigningKey: %v", err)
	}

	settingRepo := data.NewSettingRepo(d)
	userRepo := data.NewUserRepo(d)
	roleRepo := data.NewRoleRepo(d)
	authStateRepo := data.NewAuthStateRepo(d)
	adminAPIKeyRepo := data.NewAdminAPIKeyRepo(d)
	mailQueue := data.NewMailQueue(d, mailBox)

	localStorageOpts := data.LocalStorageOptions{
		LocalDir:   t.TempDir(),
		SigningKey: mediaSigningKey,
		Settings:   settingRepo,
	}
	objectStore := data.NewObjectStore(settingRepo, box, localStorageOpts)

	authUC := biz.NewAuthUsecase(userRepo, roleRepo, settingRepo, authStateRepo, adminAPIKeyRepo, mailQueue, box, nil)
	userUC := biz.NewUserUsecase(userRepo, roleRepo, authStateRepo, adminAPIKeyRepo, settingRepo)
	sunoProxyUC, err := biz.NewSunoProxyUsecase(data.NewSunoProxyRepo(d), nil, authConf)
	if err != nil {
		t.Fatalf("NewSunoProxyUsecase: %v", err)
	}
	sunoAPIKeyRepo := data.NewSunoAPIKeyRepo(d)
	sunoAPIKeyUC := biz.NewSunoAPIKeyUsecase(sunoAPIKeyRepo)

	fakeUpstream := newE2EFakeAceUpstream()
	aceAccountRepo := data.NewAceAccountRepo(d)
	aceAccountStateRepo := data.NewAceAccountStateRepo(d)
	aceTaskRepo := data.NewAceTaskRepo(d)
	aceClipRepo := data.NewAceClipRepo(d)
	aceUploadRepo := data.NewAceUploadRepo(d)
	aceClipQueue := data.NewAceClipQueue(d)

	aceAccountUC, err := biz.NewAceAccountUsecase(aceAccountRepo, aceAccountStateRepo, fakeUpstream, sunoProxyUC, authConf)
	if err != nil {
		t.Fatalf("NewAceAccountUsecase: %v", err)
	}
	aceClipPipelineUC := biz.NewAceClipPipelineUsecase(aceClipRepo, aceTaskRepo, aceClipQueue, objectStore, aceAccountUC, sunoProxyUC, fakeUpstream)
	aceClipPipelineUC.UseUploads(aceUploadRepo)
	aceGatewayUC := biz.NewAceGatewayUsecase(sunoAPIKeyUC, sunoAPIKeyRepo, aceAccountRepo, aceAccountUC, sunoProxyUC, aceTaskRepo, aceClipRepo, aceClipQueue, aceClipPipelineUC, fakeUpstream, objectStore)
	aceGatewayUC.UseUploads(aceUploadRepo)

	// Bootstrap superadmin for control-plane requests.
	if _, err := userUC.CreateSuperuser(ctx, "admin@example.com", "AdminPass!234", "Super Admin"); err != nil {
		t.Fatalf("CreateSuperuser: %v", err)
	}

	// Build real Kratos HTTP server + DB-backed worker.
	confSrv := &conf.Server{
		Http: &conf.Server_HTTP{
			Timeout: durationpb.New(15 * time.Second),
		},
		Worker: &conf.Server_Worker{
			Enabled:     true,
			Concurrency: 4,
		},
	}
	ipResolver, err := service.NewClientIP(confSrv)
	if err != nil {
		t.Fatalf("NewClientIP: %v", err)
	}
	cookies := service.NewCookies(authConf)
	services := &Services{
		Auth:          service.NewAuthService(authUC, cookies, ipResolver),
		Account:       service.NewAccountService(biz.NewAccountUsecase(userRepo, authStateRepo, adminAPIKeyRepo, settingRepo), cookies, ipResolver),
		User:          service.NewUserService(userUC),
		Role:          service.NewRoleService(biz.NewRoleUsecase(roleRepo, authStateRepo)),
		Setting:       service.NewSettingService(biz.NewSettingUsecase(settingRepo, roleRepo, box, nil, nil, nil, nil, nil, nil)),
		Health:        service.NewHealthService(biz.NewHealthUsecase(data.NewHealthRepo(d))),
		SunoAccount:   &service.SunoAccountService{},
		SunoGroup:     service.NewSunoGroupService(biz.NewSunoGroupUsecase(data.NewSunoGroupRepo(d))),
		SunoProxy:     service.NewSunoProxyService(sunoProxyUC),
		SunoAPIKey:    service.NewSunoAPIKeyService(sunoAPIKeyUC),
		SunoUsage:     &service.SunoUsageService{},
		SunoGateway:   &service.SunoGatewayService{},
		AceAccount:    service.NewAceAccountService(aceAccountUC, aceGatewayUC),
		AceGateway:    service.NewAceGatewayService(aceGatewayUC, aceClipPipelineUC),
		Media:         service.NewMediaService(biz.ResolveLocalMediaReader(objectStore)),
		Authenticator: service.NewAuthenticator(authUC, cookies).WithV0Keys(sunoAPIKeyUC),
		ClientIP:      ipResolver,
	}

	metrics, cleanupMetrics, err := NewMetrics(confSrv)
	if err != nil {
		t.Fatalf("NewMetrics: %v", err)
	}
	t.Cleanup(cleanupMetrics)
	httpSrv := NewHTTPServer(confSrv, services, metrics)
	ts := httptest.NewServer(httpSrv)
	t.Cleanup(ts.Close)

	taskSvc := service.NewTaskService(
		biz.NewMailUsecase(nil, mailBox),
		biz.NewMaintenanceUsecase(authStateRepo),
		sunoProxyUC, nil, nil, nil, nil,
	).WithAce(aceAccountUC, aceClipPipelineUC, aceGatewayUC)
	worker, err := NewWorker(confSrv, nil, d.Jobs(), taskSvc, nil)
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatalf("worker.Start: %v", err)
	}
	t.Cleanup(func() { _ = worker.Stop(context.Background()) })

	jar, _ := cookiejar.New(nil)
	adminClient := &stdhttp.Client{Jar: jar, Timeout: 10 * time.Second}
	apiClient := &stdhttp.Client{Timeout: 10 * time.Second}

	doJSON := func(cli *stdhttp.Client, method, path string, headers map[string]string, body any) (*stdhttp.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(b)
		}
		req, err := stdhttp.NewRequestWithContext(ctx, method, ts.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}

	// 1. Unauthenticated data-plane call must return 401 in v0 error shape.
	resp, raw := doJSON(apiClient, "POST", "/ace/v0/audio", nil, map[string]any{"description": "test"})
	if resp.StatusCode != stdhttp.StatusUnauthorized {
		t.Fatalf("unauth /ace/v0/audio status=%d body=%s", resp.StatusCode, raw)
	}
	var v0Err struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(raw, &v0Err); err != nil || v0Err.Code != "unauthorized" {
		t.Fatalf("unexpected v0 unauth body: %s", raw)
	}

	// 2. Admin login + import ACE account + list + refresh billing.
	csrf := map[string]string{"X-Requested-With": "fetch"}
	resp, raw = doJSON(adminClient, "POST", "/api/auth/login", csrf, map[string]any{
		"email":    "admin@example.com",
		"password": "AdminPass!234",
	})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("admin login status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doJSON(adminClient, "POST", "/api/admin/ace/accounts/import", csrf, map[string]any{
		"credentials": map[string]any{"refreshToken": "rt-e2e-initial"},
		"weight":      2,
		"note":        "e2e account",
	})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("import ace account status=%d body=%s", resp.StatusCode, raw)
	}
	var imported struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Tier   string `json:"tier"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &imported); err != nil || imported.ID == "" || imported.Tier != "creator" {
		t.Fatalf("imported account unexpected: %s", raw)
	}

	resp, raw = doJSON(adminClient, "GET", "/api/admin/ace/accounts", nil, nil)
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), imported.ID) {
		t.Fatalf("list ace accounts status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doJSON(adminClient, "POST", "/api/admin/ace/accounts/"+imported.ID+"/refresh-billing", csrf, map[string]any{})
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), `"credits":500`) {
		t.Fatalf("refresh billing status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. Create client API key for /ace/v0/*.
	resp, raw = doJSON(adminClient, "POST", "/api/admin/suno/api-keys", csrf, map[string]any{
		"key": map[string]any{"name": "ace-e2e-key"},
	})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("create api key status=%d body=%s", resp.StatusCode, raw)
	}
	var createdKey struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &createdKey); err != nil || createdKey.Key == "" {
		t.Fatalf("created api key unexpected: %s", raw)
	}
	bearer := map[string]string{"Authorization": "Bearer " + createdKey.Key}

	// 4. Multipart upload to POST /ace/v0/uploads (with fields AFTER file too!) -> poll via DBWorker until ready.
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, err := mw.CreateFormFile("file", "vocal.mp3")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("ID3-VOCAL-SAMPLE"))
	_ = mw.WriteField("kind", "audio")
	_ = mw.WriteField("title", "My Vocal")
	_ = mw.Close()

	upReq, _ := stdhttp.NewRequestWithContext(ctx, "POST", ts.URL+"/ace/v0/uploads", &mbuf)
	upReq.Header.Set("Authorization", "Bearer "+createdKey.Key)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := apiClient.Do(upReq)
	if err != nil {
		t.Fatalf("POST /ace/v0/uploads: %v", err)
	}
	upRaw, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /ace/v0/uploads status=%d body=%s", upResp.StatusCode, upRaw)
	}
	var uploadResp struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(upRaw, &uploadResp); err != nil || uploadResp.ID == "" || uploadResp.Kind != "audio" {
		t.Fatalf("unexpected upload response: %s", upRaw)
	}
	waitUntil(t, 10*time.Second, func() bool {
		r, b := doJSON(apiClient, "GET", "/ace/v0/uploads/"+uploadResp.ID, bearer, nil)
		return r.StatusCode == stdhttp.StatusOK && strings.Contains(string(b), `"status":"ready"`)
	}, "upload did not become ready via DBWorker")

	// 5. Async generation: POST /ace/v0/audio -> DBWorker runs SubmitClip -> PollClip -> IngestMedia -> GET /ace/v0/tasks/{id} -> fetch /media/*.
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/audio", bearer, map[string]any{
		"description": "dreamy lo-fi synthwave night drive",
		"model":       "acemusic-v1.1",
	})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /ace/v0/audio status=%d body=%s", resp.StatusCode, raw)
	}
	var subResp struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &subResp); err != nil || subResp.TaskID == "" {
		t.Fatalf("unexpected submission response: %s", raw)
	}

	var taskBody struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Clips  []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			AudioURL string `json:"audio_url"`
			ImageURL string `json:"image_url"`
		} `json:"clips"`
	}
	waitUntil(t, 15*time.Second, func() bool {
		r, b := doJSON(apiClient, "GET", "/ace/v0/tasks/"+subResp.TaskID, bearer, nil)
		if r.StatusCode != stdhttp.StatusOK {
			return false
		}
		if json.Unmarshal(b, &taskBody) != nil {
			return false
		}
		return taskBody.Status == "complete" && len(taskBody.Clips) == 1 && taskBody.Clips[0].Status == "complete" && taskBody.Clips[0].AudioURL != ""
	}, "audio generation task did not reach complete with media ready")

	clipID := taskBody.Clips[0].ID
	audioURL := taskBody.Clips[0].AudioURL

	// Fetch the signed local /media/* URL and verify actual bytes!
	mediaResp, err := apiClient.Get(audioURL)
	if err != nil {
		t.Fatalf("GET signed audio_url %q: %v", audioURL, err)
	}
	mediaBytes, _ := io.ReadAll(mediaResp.Body)
	_ = mediaResp.Body.Close()
	if mediaResp.StatusCode != stdhttp.StatusOK || !bytes.Equal(mediaBytes, fakeUpstream.audioBytes) {
		t.Fatalf("signed audio_url status=%d bytes=%q want=%q", mediaResp.StatusCode, mediaBytes, fakeUpstream.audioBytes)
	}

	// 6. GET /ace/v0/audio/{id} & POST /ace/v0/audio/{id}/download.
	resp, raw = doJSON(apiClient, "GET", "/ace/v0/audio/"+clipID, bearer, nil)
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), clipID) {
		t.Fatalf("GET /ace/v0/audio/{id} status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/audio/"+clipID+"/download", bearer, map[string]any{"format": "mp3"})
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), "/media/") {
		t.Fatalf("POST /ace/v0/audio/{id}/download status=%d body=%s", resp.StatusCode, raw)
	}

	// 7. Utility endpoints: lyrics, style upsample, style tags.
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/lyrics", bearer, map[string]any{"request": "midnight rain"})
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), "Echoes of midnight rain") {
		t.Fatalf("POST /ace/v0/lyrics status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/styles/upsample", bearer, map[string]any{"style": "jazz"})
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), "expanded: jazz") {
		t.Fatalf("POST /ace/v0/styles/upsample status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/styles/tags", bearer, map[string]any{"style": "lofi"})
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), "synthwave") {
		t.Fatalf("POST /ace/v0/styles/tags status=%d body=%s", resp.StatusCode, raw)
	}

	// 8. Async derivative operations: stems, transcribe -> score, midi.
	resp, raw = doJSON(apiClient, "POST", "/ace/v0/audio/"+clipID+"/stems", bearer, map[string]any{"mode": "0"})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /ace/v0/audio/{id}/stems status=%d body=%s", resp.StatusCode, raw)
	}
	var stemsSub struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &stemsSub)
	waitUntil(t, 15*time.Second, func() bool {
		r, b := doJSON(apiClient, "GET", "/ace/v0/tasks/"+stemsSub.TaskID, bearer, nil)
		return r.StatusCode == stdhttp.StatusOK && strings.Contains(string(b), `"status":"complete"`) && strings.Contains(string(b), `"vocals"`)
	}, "stems task did not complete")

	resp, raw = doJSON(apiClient, "POST", "/ace/v0/audio/"+clipID+"/transcribe", bearer, nil)
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /ace/v0/audio/{id}/transcribe status=%d body=%s", resp.StatusCode, raw)
	}
	var trSub struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &trSub)
	waitUntil(t, 15*time.Second, func() bool {
		r, b := doJSON(apiClient, "GET", "/ace/v0/tasks/"+trSub.TaskID, bearer, nil)
		return r.StatusCode == stdhttp.StatusOK && strings.Contains(string(b), `"status":"complete"`) && strings.Contains(string(b), "CDEF|")
	}, "transcribe task did not complete")

	resp, raw = doJSON(apiClient, "GET", "/ace/v0/audio/"+clipID+"/score", bearer, nil)
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(raw), "CDEF|") {
		t.Fatalf("GET /ace/v0/audio/{id}/score status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doJSON(apiClient, "POST", "/ace/v0/audio/"+clipID+"/midi", bearer, map[string]any{"format": "midi"})
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /ace/v0/audio/{id}/midi status=%d body=%s", resp.StatusCode, raw)
	}
	var midiSub struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &midiSub)
	waitUntil(t, 15*time.Second, func() bool {
		r, b := doJSON(apiClient, "GET", "/ace/v0/tasks/"+midiSub.TaskID, bearer, nil)
		return r.StatusCode == stdhttp.StatusOK && strings.Contains(string(b), `"status":"complete"`) && strings.Contains(string(b), "/media/")
	}, "midi export task did not complete")
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal(msg)
}
