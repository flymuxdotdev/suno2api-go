package data

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func makeAceTestJWT(exp time.Time) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	pay := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":"123","exp":%d}`, exp.Unix())))
	return hdr + "." + pay + ".sig"
}

func TestAceClientRefreshSessionRotatesCookies(t *testing.T) {
	exp := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	issuedAT := makeAceTestJWT(exp)
	issuedRT := strings.Repeat("b", 64)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Cookie"); got != "ace_rt=old_rt_value" {
			t.Fatalf("Cookie = %q, want ace_rt=old_rt_value", got)
		}
		http.SetCookie(w, &http.Cookie{Name: "ace_at", Value: issuedAT, HttpOnly: true, MaxAge: 7200})
		http.SetCookie(w, &http.Cookie{Name: "ace_rt", Value: issuedRT, HttpOnly: true, MaxAge: 2592000})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"user":{"id":"u1","name":"Alice","email":"alice@example.com","plan":"creator","plan_name":"Creator"}}`))
	}))
	defer srv.Close()

	cli := newAceUpstreamClient(srv.URL, true)
	sess, err := cli.RefreshSession(context.Background(), nil, "old_rt_value")
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	if sess.AccessToken != issuedAT {
		t.Fatalf("AccessToken mismatch")
	}
	if sess.RefreshToken != issuedRT {
		t.Fatalf("RefreshToken = %q, want rotated token", sess.RefreshToken)
	}
	if !sess.ExpiresAt.Equal(exp) {
		t.Fatalf("ExpiresAt = %v, want %v", sess.ExpiresAt, exp)
	}
	if sess.Email != "alice@example.com" || sess.Tier != "creator" {
		t.Fatalf("unexpected user profile: %+v", sess)
	}
}

func TestAceClientRefreshSessionRevoked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"type":"auth","code":"login","message":"Please log in"}}`))
	}))
	defer srv.Close()

	cli := newAceUpstreamClient(srv.URL, true)
	_, err := cli.RefreshSession(context.Background(), nil, "bad_rt")
	var uerr *biz.AceUpstreamError
	if !errors.As(err, &uerr) || !uerr.Revoked || uerr.StatusCode != 401 {
		t.Fatalf("expected 401 revoked AceUpstreamError, got %v", err)
	}
}

func TestAceClientGetStatusFiltersHiddenModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"user":{"id":"u1","name":"Alice","email":"alice@example.com","plan":"free","plan_name":"Free","cycle":"monthly","credits":8,"refill_credits":8,"refill_at":1798704000000},
			"costs":{"song":4},
			"uploads":{"used_sec":12,"limit_sec":600},
			"models":[
				{"id":"acemusic-v1","name":"ACE Music v1"},
				{"id":"ace-step-1.5-xl","name":"ACE-Step v1.5 XL","free":true,"lossy":true},
				{"id":"ace-step-1.5-legacy","name":"Legacy","free":true,"hidden":true}
			]
		}`))
	}))
	defer srv.Close()

	cli := newAceUpstreamClient(srv.URL, true)
	res, err := cli.GetStatus(context.Background(), nil, "jwt-token")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if res.Billing.Credits != 8 || res.Billing.SongCost != 4 || res.Billing.UploadsLimitSec != 600 {
		t.Fatalf("unexpected billing: %+v", res.Billing)
	}
	if len(res.Models) != 2 {
		t.Fatalf("len(Models) = %d, want 2 (hidden model excluded)", len(res.Models))
	}
	if !res.Models[0].IsDefault || !res.Models[1].Free {
		t.Fatalf("unexpected models: %+v", res.Models)
	}
}

func TestAceClientCreateAudioIdeaAndCustom(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"song":{"task_id":"so_abc123","status":"planning","model":"ace-step-1.5-xl","meta":{"title":"Test"}}}`))
	}))
	defer srv.Close()

	cli := newAceUpstreamClient(srv.URL, true)
	songs, err := cli.CreateAudio(context.Background(), nil, "jwt", biz.AceCreateAudioInput{
		Description: "a calm jazz ballad",
		Model:       "acemusic-v1",
	})
	if err != nil || len(songs) != 1 || songs[0].TaskID != "so_abc123" {
		t.Fatalf("idea CreateAudio failed: songs=%+v err=%v", songs, err)
	}

	dur := int32(20)
	_, err = cli.CreateAudio(context.Background(), nil, "jwt", biz.AceCreateAudioInput{
		Style:        "ambient piano",
		Instrumental: true,
		Model:        "ace-step-1.5-xl",
		Duration:     &dur,
	})
	if err != nil {
		t.Fatalf("custom CreateAudio failed: %v", err)
	}
	if paths[0] != "/api/idea" || paths[1] != "/api/custom" {
		t.Fatalf("paths = %v, want [/api/idea /api/custom]", paths)
	}
	if bodies[0]["prompt"] != "a calm jazz ballad" {
		t.Fatalf("idea prompt missing: %+v", bodies[0])
	}
	if stepMap, ok := bodies[1]["step"].(map[string]any); !ok || stepMap["duration_sec"] != float64(20) {
		t.Fatalf("custom step options missing: %+v", bodies[1])
	}
}

func TestAceClientFetchMediaStripsCookieOnRedirect(t *testing.T) {
	var cdnCookie string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("MP3DATA"))
	}))
	defer cdn.Close()

	var originCookie string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCookie = r.Header.Get("Cookie")
		http.Redirect(w, r, cdn.URL+"/track.mp3", http.StatusFound)
	}))
	defer origin.Close()

	cli := newAceUpstreamClient(origin.URL, true)
	data, ct, err := cli.FetchMedia(context.Background(), nil, "secret_jwt", "/data/so_1.mp3")
	if err != nil {
		t.Fatalf("FetchMedia: %v", err)
	}
	if string(data) != "MP3DATA" || ct != "audio/mpeg" {
		t.Fatalf("unexpected media: %q %q", string(data), ct)
	}
	if originCookie != "ace_at=secret_jwt" {
		t.Fatalf("originCookie = %q, want ace_at=secret_jwt", originCookie)
	}
	if cdnCookie != "" {
		t.Fatalf("cdnCookie = %q, want empty (must not leak cookie to R2/CDN)", cdnCookie)
	}
}

func TestAceClientTwoStageUploadStripsCookieOnR2Put(t *testing.T) {
	var r2Cookie string
	var r2Bytes string
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Fatalf("expected PUT to R2, got %s", r.Method)
		}
		r2Cookie = r.Header.Get("Cookie")
		buf := make([]byte, 64)
		n, _ := r.Body.Read(buf)
		r2Bytes = string(buf[:n])
		w.WriteHeader(http.StatusOK)
	}))
	defer r2.Close()

	var uploadToken, uploadFilename string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/upload-url":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"direct":true,"method":"PUT","url":"%s/obj","headers":{"Content-Type":"audio/mpeg"},"token":"tok_abc"}`, r2.URL)))
		case "/api/upload-raw":
			uploadToken = r.Header.Get("x-upload")
			uploadFilename = r.Header.Get("x-filename")
			_, _ = w.Write([]byte(`{"id":"raw_99","ext":"mp3"}`))
		case "/api/import-raw":
			_, _ = w.Write([]byte(`{"task_id":"tr_99","local_audio":"/data/tr_99.mp3"}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer origin.Close()

	cli := newAceUpstreamClient(origin.URL, true)
	res, err := cli.UploadAudio(context.Background(), nil, "jwt-secret", "demo song.mp3", "audio/mpeg", "Demo", []byte("FAKE_MP3"))
	if err != nil {
		t.Fatalf("UploadAudio: %v", err)
	}
	if res.TaskID != "tr_99" || res.LocalAudio != "/data/tr_99.mp3" {
		t.Fatalf("unexpected upload result: %+v", res)
	}
	if r2Cookie != "" {
		t.Fatalf("r2Cookie = %q, must be empty", r2Cookie)
	}
	if r2Bytes != "FAKE_MP3" {
		t.Fatalf("r2Bytes = %q, want FAKE_MP3", r2Bytes)
	}
	if uploadToken != "tok_abc" || uploadFilename == "" {
		t.Fatalf("missing completion headers: token=%q filename=%q", uploadToken, uploadFilename)
	}
}

func TestAceClientGenerateLyricsNDJSONAndStyleTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/lyrics":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte("{\"sections\":[]}\n"))
			_, _ = w.Write([]byte("{\"op\":\"rewrite\"}\n"))
			_, _ = w.Write([]byte("{\"t\":\"[Verse]\\nStars\"}\n"))
			_, _ = w.Write([]byte("{\"done\":true,\"wrote\":true,\"lyrics\":\"[Verse]\\nStars above\",\"title\":\"Starlight\"}\n"))
		case "/api/style-tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tags":["dream pop","ethereal synth"],"starter":2}`))
		case "/api/songs/so_1/download":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"status":"pending"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"url":"/data/so_1.mid"}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	cli := newAceUpstreamClient(srv.URL, true)
	lyr, err := cli.GenerateLyrics(context.Background(), nil, "jwt", biz.AceLyricsInput{Request: "Write about stars"})
	if err != nil || lyr.Title != "Starlight" || !strings.Contains(lyr.Lyrics, "Stars above") {
		t.Fatalf("GenerateLyrics failed: lyr=%+v err=%v", lyr, err)
	}
	tags, err := cli.SuggestStyleTags(context.Background(), nil, "jwt", "dreamy", nil)
	if err != nil || len(tags.Tags) != 2 || tags.Starter != 2 {
		t.Fatalf("SuggestStyleTags failed: tags=%+v err=%v", tags, err)
	}
	dl1, err := cli.RequestSongDownload(context.Background(), nil, "jwt", "so_1", "full", false)
	if err != nil || dl1.Ready {
		t.Fatalf("expected 202 not-ready on initial POST, got %+v err=%v", dl1, err)
	}
	dl2, err := cli.RequestSongDownload(context.Background(), nil, "jwt", "so_1", "full", true)
	if err != nil || !dl2.Ready || dl2.URL != "/data/so_1.mid" {
		t.Fatalf("expected 200 ready on poll GET, got %+v err=%v", dl2, err)
	}
}
