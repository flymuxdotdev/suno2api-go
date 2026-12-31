package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/google/uuid"
)

type modelsTestKeyRepo struct {
	byHash map[string]*biz.SunoAPIKey
}

func (r *modelsTestKeyRepo) List(context.Context) ([]*biz.SunoAPIKey, error) { return nil, nil }
func (r *modelsTestKeyRepo) Get(context.Context, uuid.UUID) (*biz.SunoAPIKey, error) {
	return nil, biz.ErrSunoAPIKeyNotFound
}
func (r *modelsTestKeyRepo) GetByHash(_ context.Context, h string) (*biz.SunoAPIKey, error) {
	if k, ok := r.byHash[h]; ok {
		return k, nil
	}
	return nil, biz.ErrSunoAPIKeyNotFound
}
func (r *modelsTestKeyRepo) Create(context.Context, biz.SunoAPIKeyInput, string, string) (*biz.SunoAPIKey, error) {
	return nil, nil
}
func (r *modelsTestKeyRepo) Update(context.Context, uuid.UUID, biz.SunoAPIKeyInput) (*biz.SunoAPIKey, error) {
	return nil, nil
}
func (r *modelsTestKeyRepo) Rotate(context.Context, uuid.UUID, string, string) (*biz.SunoAPIKey, error) {
	return nil, nil
}
func (r *modelsTestKeyRepo) SetDisabled(context.Context, []uuid.UUID, bool) (int, error) {
	return 0, nil
}
func (r *modelsTestKeyRepo) ResetStats(context.Context, []uuid.UUID) (int, error) { return 0, nil }
func (r *modelsTestKeyRepo) RecordUsage(context.Context, uuid.UUID, bool, int64, time.Time) error {
	return nil
}
func (r *modelsTestKeyRepo) Delete(context.Context, []uuid.UUID) (int, error) { return 0, nil }

type modelsTestAccountRepo struct {
	accounts []*biz.SunoAccount
}

func (r *modelsTestAccountRepo) List(context.Context) ([]*biz.SunoAccount, error) {
	return r.accounts, nil
}
func (r *modelsTestAccountRepo) Get(context.Context, uuid.UUID) (*biz.SunoAccount, error) {
	return nil, biz.ErrSunoAccountNotFound
}
func (r *modelsTestAccountRepo) Create(context.Context, *biz.SunoAccount) (*biz.SunoAccount, error) {
	return nil, nil
}
func (r *modelsTestAccountRepo) Update(context.Context, uuid.UUID, biz.SunoAccountUpdateInput) (*biz.SunoAccount, error) {
	return nil, nil
}
func (r *modelsTestAccountRepo) UpdateTokens(context.Context, uuid.UUID, biz.SunoAccountTokenUpdate) (*biz.SunoAccount, error) {
	return nil, nil
}
func (r *modelsTestAccountRepo) UpdateProfile(context.Context, uuid.UUID, string, string) (*biz.SunoAccount, error) {
	return nil, nil
}
func (r *modelsTestAccountRepo) UpdateModels(context.Context, uuid.UUID, []biz.SunoAccountModel) (*biz.SunoAccount, error) {
	return nil, nil
}
func (r *modelsTestAccountRepo) SetStatus(context.Context, uuid.UUID, string, string) error {
	return nil
}
func (r *modelsTestAccountRepo) MarkError(context.Context, uuid.UUID, string) (bool, error) {
	return false, nil
}
func (r *modelsTestAccountRepo) SetCooldown(context.Context, uuid.UUID, time.Time, string) error {
	return nil
}
func (r *modelsTestAccountRepo) ClearCooldown(context.Context, uuid.UUID) error { return nil }
func (r *modelsTestAccountRepo) ClearCooldownIfReason(context.Context, uuid.UUID, ...string) (bool, error) {
	return false, nil
}
func (r *modelsTestAccountRepo) RecordCallResult(context.Context, uuid.UUID, bool, time.Time) error {
	return nil
}
func (r *modelsTestAccountRepo) ResetSuccess(context.Context, uuid.UUID) error  { return nil }
func (r *modelsTestAccountRepo) ResetFailures(context.Context, uuid.UUID) error { return nil }
func (r *modelsTestAccountRepo) RecordRefreshFailure(context.Context, uuid.UUID, bool, string) error {
	return nil
}
func (r *modelsTestAccountRepo) RecoverTokens(context.Context, uuid.UUID, biz.SunoAccountTokenUpdate, string) (bool, *biz.SunoAccount, error) {
	return false, nil, nil
}
func (r *modelsTestAccountRepo) Reorder(context.Context, []uuid.UUID) error { return nil }
func (r *modelsTestAccountRepo) Delete(context.Context, uuid.UUID) error    { return nil }

func TestV0AndV1ModelsRoutes(t *testing.T) {
	groupA := uuid.New()
	groupEmpty := uuid.New()

	const (
		keyFull     = "sk-suno-models-full"
		keyGroupA   = "sk-suno-models-group-a"
		keyEmpty    = "sk-suno-models-empty"
		keyDisabled = "sk-suno-models-disabled"
	)
	keyRepo := &modelsTestKeyRepo{
		byHash: map[string]*biz.SunoAPIKey{
			secure.HashToken(keyFull):     {ID: uuid.New(), Name: "full"},
			secure.HashToken(keyGroupA):   {ID: uuid.New(), Name: "groupA", GroupID: &groupA},
			secure.HashToken(keyEmpty):    {ID: uuid.New(), Name: "empty", GroupID: &groupEmpty},
			secure.HashToken(keyDisabled): {ID: uuid.New(), Name: "disabled", Disabled: true},
		},
	}
	accRepo := &modelsTestAccountRepo{
		accounts: []*biz.SunoAccount{
			{
				ID: uuid.New(), Name: "group-a-acc", AuthType: biz.SunoAuthTypeV0,
				BaseURL: "https://upstream.example.com", Status: biz.SunoAccountStatusActive, GroupID: &groupA,
				Models: []biz.SunoAccountModel{
					{Name: "v6", MV: biz.StudioModelV6, Label: "v6", IsDefault: true},
				},
				ModelMapping: map[string]string{
					"suno-fast": "v6-mini",
				},
			},
			{
				ID: uuid.New(), Name: "disabled-acc", AuthType: biz.SunoAuthTypeOAuth,
				Status: biz.SunoAccountStatusDisabled, GroupID: &groupA,
				Models: []biz.SunoAccountModel{{Name: "hidden-disabled", MV: "chirp-hidden"}},
			},
			{
				ID: uuid.New(), Name: "pool-default", AuthType: biz.SunoAuthTypeOAuth,
				Status: biz.SunoAccountStatusActive,
			},
		},
	}

	keyUC := biz.NewSunoAPIKeyUsecase(keyRepo)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, keyRepo, accRepo, nil, nil, nil, nil, nil, nil, nil)
	gwUC.UseModelMappingSource(biz.StaticSunoModelMapping{Mapping: map[string]string{
		"music-v6":      "v6",
		"music-missing": "v6-wild",
	}})

	metrics, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	srv := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, nil, nil),
		Authenticator: service.NewAuthenticator(nil, nil).WithV0Keys(keyUC),
	}, metrics)

	// 1. Both GET /v0/models and GET /v1/models require valid client Bearer API key.
	for _, path := range []string{"/v0/models", "/v1/models"} {
		for _, auth := range []string{"", "Bearer invalid", "Bearer " + keyDisabled} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s (auth=%q): status=%d body=%s, want 401", path, auth, rec.Code, rec.Body.String())
			}
			var v0Err v0ErrorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &v0Err); err != nil || v0Err.Code != "unauthorized" {
				t.Fatalf("%s (auth=%q): body=%s, want v0 unauthorized error shape", path, auth, rec.Body.String())
			}
		}
	}

	// 2. Both GET /v0/models and GET /v1/models return identical OpenAI-compatible snake_case JSON.
	for _, path := range []string{"/v0/models", "/v1/models"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+keyGroupA)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s groupA: status=%d body=%s, want 200", path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s Content-Type=%q, want application/json", path, ct)
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s invalid JSON %q: %v", path, rec.Body.String(), err)
		}
		if payload["object"] != "list" {
			t.Fatalf("%s object=%v, want list", path, payload["object"])
		}
		rawData, ok := payload["data"].([]any)
		if !ok || len(rawData) != 3 {
			t.Fatalf("%s data=%s, want 3 models [v6, music-v6, suno-fast]", path, rec.Body.String())
		}
		first, _ := rawData[0].(map[string]any)
		if first["id"] != "v6" ||
			first["object"] != "model" ||
			first["created"] != float64(1704067200) ||
			first["owned_by"] != "suno" ||
			first["mv"] != biz.StudioModelV6 ||
			first["display_name"] != "v6" ||
			first["is_default"] != true {
			t.Fatalf("%s first item mismatch: %+v (body=%s)", path, first, rec.Body.String())
		}
		// Ensure snake_case (no camelCase leakage on /v1/models either).
		for _, forbidden := range []string{"ownedBy", "displayName", "isDefault"} {
			if _, has := first[forbidden]; has {
				t.Fatalf("%s leaked camelCase field %q: %s", path, forbidden, rec.Body.String())
			}
		}
		// Verify music-missing (maps to v6-wild) was excluded for groupA while music-v6 and suno-fast were included.
		gotIDs := make([]string, len(rawData))
		for i, item := range rawData {
			gotIDs[i], _ = item.(map[string]any)["id"].(string)
		}
		if strings.Join(gotIDs, ",") != "v6,music-v6,suno-fast" {
			t.Fatalf("%s groupA ids=%v, want [v6 music-v6 suno-fast]", path, gotIDs)
		}
	}

	// 3. Empty group returns {"object":"list","data":[]} (array, never null) on both /v0/models and /v1/models.
	for _, path := range []string{"/v0/models", "/v1/models"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+keyEmpty)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s empty: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"data":null`) {
			t.Fatalf("%s empty returned data:null instead of []: %s", path, rec.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s empty JSON: %v", path, err)
		}
		arr, ok := payload["data"].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("%s empty data=%#v, want empty array []", path, payload["data"])
		}
	}

	// 4. Unbound key sees full pool including default presets + both global mappings.
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+keyFull)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/models full: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var fullPayload struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fullPayload); err != nil {
		t.Fatalf("decode full payload: %v", err)
	}
	fullIDs := make([]string, len(fullPayload.Data))
	for i, item := range fullPayload.Data {
		fullIDs[i] = item.ID
	}
	if strings.Join(fullIDs, ",") != "v6,v6.1,v6.1-wild,v6-mini,v6-wild,music-missing,music-v6,suno-fast" {
		t.Fatalf("/v1/models full ids=%v", fullIDs)
	}

	// 5. Wrong HTTP method on /v1/models returns /v0/ JSON 405, never SPA HTML.
	postReq := httptest.NewRequest(http.MethodPost, "/v1/models", nil)
	postRec := httptest.NewRecorder()
	srv.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed || !strings.Contains(postRec.Body.String(), `"code":"method_not_allowed"`) {
		t.Fatalf("POST /v1/models: status=%d body=%s, want 405 method_not_allowed", postRec.Code, postRec.Body.String())
	}
}

type stubServerV0Client struct {
	fetchFn func(ctx context.Context, proxyChain biz.ProxyChain, baseURL, apiKey string) ([]biz.SunoAccountModel, error)
}

func (c *stubServerV0Client) CheckConnectivity(context.Context, biz.ProxyChain, string, string) (*biz.SunoV0ConnectivityResult, error) {
	return &biz.SunoV0ConnectivityResult{OK: true}, nil
}

func (c *stubServerV0Client) FetchModels(ctx context.Context, proxyChain biz.ProxyChain, baseURL, apiKey string) ([]biz.SunoAccountModel, error) {
	return c.fetchFn(ctx, proxyChain, baseURL, apiKey)
}

// TestControlPlaneV0ModelsErrorsPassThrough verifies that actionable Option A
// errors from ProbeAccountModels / FetchAccountModels (401/403 auth rejection,
// dual 404/405 unsupported /models, and 200 with 0 models) are preserved by the
// control-plane error encoder rather than masked as 500 internal_error.
func TestControlPlaneV0ModelsErrorsPassThrough(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "suno-account-credentials")
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	v0Client := &stubServerV0Client{}
	accUC := biz.NewSunoAccountUsecaseWithBox(&modelsTestAccountRepo{}, nil, nil, nil, box)
	accUC.UseV0Client(v0Client)

	adminCtx := biz.WithPrincipal(context.Background(), &biz.Principal{
		User:    &biz.User{ID: uuid.New(), Email: "admin@example.com"},
		Session: &biz.Session{},
		Access:  &biz.Access{Permissions: []string{biz.PermAccountCreate, biz.PermAccountUpdate}},
	})

	cases := []struct {
		name        string
		fetchFn     func(context.Context, biz.ProxyChain, string, string) ([]biz.SunoAccountModel, error)
		wantCode    string
		wantContain string
	}{
		{
			name: "401 auth rejection passes through cleanly",
			fetchFn: func(context.Context, biz.ProxyChain, string, string) ([]biz.SunoAccountModel, error) {
				return nil, &biz.SunoUpstreamError{
					StatusCode: http.StatusUnauthorized,
					Code:       "unauthorized",
					Message:    "Upstream rejected the API key (401 Unauthorized)",
				}
			},
			wantCode:    "suno_invalid_credentials",
			wantContain: "401 Unauthorized",
		},
		{
			name: "dual 404/405 unsupported /models passes through guidance message",
			fetchFn: func(context.Context, biz.ProxyChain, string, string) ([]biz.SunoAccountModel, error) {
				return nil, &biz.SunoUpstreamError{
					StatusCode: http.StatusNotFound,
					Code:       "models_endpoint_unsupported",
					Message:    `upstream does not expose /v0/models or /v1/models; use "Fill preset models" or configure model mapping manually`,
				}
			},
			wantCode:    "suno_upstream_failed",
			wantContain: "/v0/models or /v1/models",
		},
		{
			name: "200 empty models list passes through clear message",
			fetchFn: func(context.Context, biz.ProxyChain, string, string) ([]biz.SunoAccountModel, error) {
				return nil, &biz.SunoUpstreamError{
					StatusCode: http.StatusBadGateway,
					Code:       "empty_models",
					Message:    "Upstream returned 0 models; configure models or model mapping manually",
				}
			},
			wantCode:    "suno_upstream_failed",
			wantContain: "0 models",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v0Client.fetchFn = tc.fetchFn
			_, err := accUC.ProbeAccountModels(adminCtx, biz.SunoCredentialsInput{
				AuthType:  biz.SunoAuthTypeV0,
				V0BaseURL: "https://upstream.example.com",
				V0APIKey:  "sk-secret-key",
			}, nil)
			if err == nil {
				t.Fatalf("expected error from ProbeAccountModels")
			}
			rec := httptest.NewRecorder()
			encodeError(rec, httptest.NewRequest(http.MethodPost, "/api/admin/suno/accounts/probe-models", nil), err)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400 (must not be masked as 500 internal_error)", rec.Code, rec.Body.String())
			}
			body := decodeErrorBody(t, rec)
			if body.Code != tc.wantCode || !strings.Contains(body.Message, tc.wantContain) {
				t.Fatalf("body=%+v, want code=%q message containing %q", body, tc.wantCode, tc.wantContain)
			}
			if strings.Contains(rec.Body.String(), "sk-secret-key") {
				t.Fatalf("error body leaked API key: %s", rec.Body.String())
			}
		})
	}
}
