package service

import (
	"encoding/json"
	"net/http"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// HealthService answers GET /api/health for load balancers and container
// probes: 200 {"status":"ok"} when every dependency responds, 503
// {"status":"degraded"} otherwise. It needs no session and may be reachable
// from outside, so it says nothing about which dependency failed or why;
// that is logged.
type HealthService struct {
	uc *biz.HealthUsecase
}

func NewHealthService(uc *biz.HealthUsecase) *HealthService {
	return &HealthService{uc: uc}
}

func (s *HealthService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	h := s.uc.Check(r.Context())
	body := struct {
		Status string `json:"status"`
	}{Status: "ok"}
	status := http.StatusOK
	if !h.OK() {
		body.Status = "degraded"
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
