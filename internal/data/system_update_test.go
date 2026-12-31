package data

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGitHubReleaseClientPrereleaseFallbackAndSecurity(t *testing.T) {
	var seenAuthOnDownload string
	downloadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuthOnDownload = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("asset-bytes"))
	}))
	defer downloadSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/flymuxdotdev/suno2api-go/releases/latest":
			w.WriteHeader(http.StatusNotFound)
		case "/repos/flymuxdotdev/suno2api-go/releases":
			if r.Header.Get("Authorization") != "Bearer gh-secret" {
				t.Errorf("missing token on api request: %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"tag_name":"v0.1.0-draft","draft":true,"prerelease":true},
				{"tag_name":"v0.1.0-rc.20","name":"v0.1.0-rc.20","draft":false,"prerelease":true,"html_url":"https://github.com/flymuxdotdev/suno2api-go/releases/tag/v0.1.0-rc.20","assets":[{"name":"SHA256SUMS.txt","browser_download_url":"` + downloadSrv.URL + `/sums"}]}
			]`))
		case "/redirect-to-download":
			http.Redirect(w, r, downloadSrv.URL+"/sums", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	client := NewGitHubReleaseClient(&conf.Update{GithubToken: "gh-secret"}).(*githubReleaseClient)
	client.apiBase = apiSrv.URL
	client.allowAnyHost = true

	rel, err := client.LatestRelease(context.Background(), "flymuxdotdev/suno2api-go")
	if err != nil {
		t.Fatalf("LatestRelease: %v", err)
	}
	if rel.TagName != "v0.1.0-rc.20" || !rel.Prerelease || len(rel.Assets) != 1 {
		t.Fatalf("release = %+v; want v0.1.0-rc.20 prerelease", rel)
	}

	// Redirect from API host to download host must strip Authorization header.
	got, err := client.DownloadAsset(context.Background(), apiSrv.URL+"/redirect-to-download", 1024)
	if err != nil || string(got) != "asset-bytes" {
		t.Fatalf("DownloadAsset = (%q, %v)", got, err)
	}
	if seenAuthOnDownload != "" {
		t.Fatalf("Authorization leaked on download redirect: %q", seenAuthOnDownload)
	}

	// Host allowlist rejects untrusted domains when allowAnyHost is false.
	strict := NewGitHubReleaseClient(nil)
	if _, err := strict.DownloadAsset(context.Background(), "https://evil.example.com/suno2api.tar.gz", 1024); err == nil {
		t.Fatal("expected disallowed host to be rejected")
	}
	if _, err := strict.DownloadAsset(context.Background(), "http://github.com/suno2api.tar.gz", 1024); err == nil {
		t.Fatal("expected non-https url to be rejected")
	}
}

func TestBinaryUpdaterTarGzZipAndZipSlip(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "suno2api")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	updater := &binaryUpdater{
		exePath: func() (string, error) { return exePath, nil },
		signal:  func() error { return nil },
	}

	// 1. Valid tar.gz replaces binary and creates .backup.
	tarArchive := buildTestTarGz(t, map[string][]byte{
		"./suno2api":     []byte("new-binary-v2"),
		"configs/a.yaml": []byte("ignored"),
	})
	sum := sha256.Sum256(tarArchive)
	if err := updater.ReplaceCurrentBinary(context.Background(), "suno2api_v0.2.0_linux_amd64.tar.gz", tarArchive, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("ReplaceCurrentBinary(tar.gz): %v", err)
	}
	got, _ := os.ReadFile(exePath)
	bak, _ := os.ReadFile(exePath + ".backup")
	if string(got) != "new-binary-v2" || string(bak) != "old-binary" {
		t.Fatalf("exe=%q backup=%q; want new-binary-v2 / old-binary", got, bak)
	}

	// 2. Zip-Slip path traversal entry must be rejected.
	evilTar := buildTestTarGz(t, map[string][]byte{
		"../suno2api": []byte("evil"),
	})
	evilSum := sha256.Sum256(evilTar)
	if err := updater.ReplaceCurrentBinary(context.Background(), "suno2api_v0.2.0_linux_amd64.tar.gz", evilTar, hex.EncodeToString(evilSum[:])); err == nil {
		t.Fatal("expected Zip-Slip tar entry to be rejected")
	}

	// 3. Valid zip extraction works too.
	zipArchive := buildTestZip(t, map[string][]byte{
		"suno2api.exe": []byte("new-win-binary"),
	})
	winBin, err := extractBinaryFromZip(zipArchive, "suno2api.exe")
	if err != nil || string(winBin) != "new-win-binary" {
		t.Fatalf("extractBinaryFromZip = (%q, %v)", winBin, err)
	}
}
