package data

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
)

func TestObjectStoreRoundTrip(t *testing.T) {
	requireIntegration(t)
	ctx := context.Background()
	fb, err := buildS3Backend(ctx, devObjectStorageConfig(), true)
	if err != nil {
		t.Fatal(err)
	}
	store := &objectStore{fallback: fb}
	key := "it/" + time.Now().Format("150405.000000000") + ".txt"
	t.Cleanup(func() { _ = store.Delete(ctx, key) })

	if _, err := store.Put(ctx, key, strings.NewReader("hello"), 5, "text/plain"); err != nil {
		t.Fatal(err)
	}
	info, err := store.Stat(ctx, key)
	if err != nil || info.Size != 5 || info.ContentType != "text/plain" {
		t.Fatalf("Stat = %+v, %v; want 5 bytes of text/plain", info, err)
	}

	r, err := store.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r)
	r.Close()
	if string(body) != "hello" {
		t.Fatalf("Open read %q, want hello", body)
	}

	// A presigned URL works without credentials and names the download.
	u, err := store.PresignGet(ctx, key, time.Minute, "报告.txt")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != "hello" {
		t.Fatalf("presigned GET = %d %q, want 200 hello", resp.StatusCode, got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "filename*=utf-8''") {
		t.Errorf("Content-Disposition = %q, want an RFC 2231 filename", cd)
	}

	// Browsers upload with a presigned PUT.
	putURL, err := store.PresignPut(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPut, putURL, strings.NewReader("replaced"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("presigned PUT = %d, want 200", resp.StatusCode)
	}
	if info, err := store.Stat(ctx, key); err != nil || info.Size != int64(len("replaced")) {
		t.Fatalf("after PUT Stat = %+v, %v", info, err)
	}

	if err := store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, key); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Stat after Delete = %v, want ErrObjectNotFound", err)
	}
	if _, err := store.Open(ctx, key); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Open after Delete = %v, want ErrObjectNotFound", err)
	}
}

func TestS3BackendKeyValidation(t *testing.T) {
	b := &s3Backend{prefix: "clips/media"}
	for _, valid := range []struct {
		in   string
		want string
	}{
		{"a/b.mp3", "clips/media/a/b.mp3"},
		{"voices/recordings/rec-1/sample.wav", "clips/media/voices/recordings/rec-1/sample.wav"},
	} {
		got, err := b.key(valid.in)
		if err != nil || got != valid.want {
			t.Errorf("b.key(%q) = (%q, %v), want (%q, nil)", valid.in, got, err, valid.want)
		}
	}
	for _, bad := range []string{
		"",
		"/",
		"/etc/passwd",
		"../secret.wav",
		"a/../../secret.wav",
		"a/../b",
		".",
		"a\\b.wav",
		"a\x00b.wav",
	} {
		if got, err := b.key(bad); err == nil {
			t.Errorf("b.key(%q) = %q, nil; want error", bad, got)
		}
	}

	// Empty prefix still rejects traversal and accepts normal relative keys.
	noPrefix := &s3Backend{}
	if got, err := noPrefix.key("a/b.wav"); err != nil || got != "a/b.wav" {
		t.Errorf("noPrefix.key = (%q, %v), want (a/b.wav, nil)", got, err)
	}
	if _, err := noPrefix.key("../escape"); err == nil {
		t.Error("noPrefix.key accepted traversal")
	}
}

func TestNewMinioFromConfigRejectsUnsafeEndpoint(t *testing.T) {
	baseCfg := biz.ObjectStorageConfig{
		Region:       "us-east-1",
		Bucket:       "suno-media",
		AccessKey:    "ak",
		SecretKey:    "sk",
		BucketLookup: "path",
	}
	for _, bad := range []string{
		"http://user:pass@127.0.0.1:9000",
		"https://s3.example.com/subpath",
		"https://s3.example.com?foo=bar",
		"https://s3.example.com#frag",
		"ftp://s3.example.com",
	} {
		if _, err := newMinioFromConfig(bad, baseCfg); err == nil {
			t.Errorf("newMinioFromConfig(%q) succeeded, want error", bad)
		}
	}
	for _, okURL := range []string{
		"https://s3.example.com",
		"https://s3.example.com/",
		"http://127.0.0.1:9000/",
	} {
		if _, err := newMinioFromConfig(okURL, baseCfg); err != nil {
			t.Errorf("newMinioFromConfig(%q) failed: %v", okURL, err)
		}
	}
}

// A prefix is read the way path.Join reads it: "./suno", "suno//media" and
// "." used to refuse every key as escaping the prefix.
func TestS3BackendKeyCleansThePrefix(t *testing.T) {
	for prefix, want := range map[string]string{
		"./suno":       "suno/clips/abc/audio.mp3",
		"suno//media":  "suno/media/clips/abc/audio.mp3",
		"a/./b":        "a/b/clips/abc/audio.mp3",
		".":            "clips/abc/audio.mp3",
		"/suno/":       "suno/clips/abc/audio.mp3",
		" suno/media ": "suno/media/clips/abc/audio.mp3",
	} {
		got, err := (&s3Backend{prefix: prefix}).key("clips/abc/audio.mp3")
		if err != nil || got != want {
			t.Errorf("prefix %q: key = %q, %v; want %q", prefix, got, err, want)
		}
	}
}
