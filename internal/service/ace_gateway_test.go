package service

import (
	"context"
	"strings"
	"testing"

	acev0 "github.com/flymuxdotdev/suno2api-go/api/ace/v0"
)

func TestReadAceUploadMultipart(t *testing.T) {
	t.Run("non-multipart returns inline=false", func(t *testing.T) {
		req := &acev0.AceV0CreateUploadRequest{FileUrl: "https://example.com/a.mp3"}
		data, filename, inline, err := readAceUploadMultipart(context.Background(), req)
		if err != nil || inline || len(data) != 0 || filename != "" {
			t.Fatalf("got data=%q filename=%q inline=%v err=%v", data, filename, inline, err)
		}
	})

	t.Run("fields before file", func(t *testing.T) {
		ctx := multipartCtx(t,
			formPart{name: "kind", content: " audio "},
			formPart{name: "title", content: " My Track "},
			formPart{name: "filename", content: " custom.mp3 "},
			formPart{name: "file", filename: "upload.mp3", content: "ID3-audio-bytes"},
		)
		req := &acev0.AceV0CreateUploadRequest{}
		data, filename, inline, err := readAceUploadMultipart(ctx, req)
		if err != nil || !inline {
			t.Fatalf("inline=%v err=%v", inline, err)
		}
		if string(data) != "ID3-audio-bytes" || filename != "upload.mp3" {
			t.Fatalf("got data=%q filename=%q", data, filename)
		}
		if req.Kind != "audio" || req.Title != "My Track" || req.Filename != "custom.mp3" {
			t.Fatalf("parsed form fields mismatch: %+v", req)
		}
	})

	t.Run("fields after file", func(t *testing.T) {
		ctx := multipartCtx(t,
			formPart{name: "file", filename: "score.mid", content: "MThd-midi"},
			formPart{name: "kind", content: "sheet"},
			formPart{name: "title", content: "Piano Sketch"},
		)
		req := &acev0.AceV0CreateUploadRequest{}
		data, filename, inline, err := readAceUploadMultipart(ctx, req)
		if err != nil || !inline {
			t.Fatalf("inline=%v err=%v", inline, err)
		}
		if string(data) != "MThd-midi" || filename != "score.mid" || req.Kind != "sheet" || req.Title != "Piano Sketch" {
			t.Fatalf("got data=%q filename=%q req=%+v", data, filename, req)
		}
	})

	t.Run("missing file part rejected", func(t *testing.T) {
		ctx := multipartCtx(t, formPart{name: "kind", content: "audio"})
		if _, _, _, err := readAceUploadMultipart(ctx, &acev0.AceV0CreateUploadRequest{}); err == nil {
			t.Fatalf("expected error when file part is missing")
		}
	})

	t.Run("duplicate file parts rejected", func(t *testing.T) {
		ctx := multipartCtx(t,
			formPart{name: "file", filename: "a.mp3", content: "1"},
			formPart{name: "file", filename: "b.mp3", content: "2"},
		)
		if _, _, _, err := readAceUploadMultipart(ctx, &acev0.AceV0CreateUploadRequest{}); err == nil {
			t.Fatalf("expected error on duplicate file parts")
		}
	})

	t.Run("oversized field rejected", func(t *testing.T) {
		ctx := multipartCtx(t,
			formPart{name: "title", content: strings.Repeat("x", uploadFieldMaxBytes+1)},
			formPart{name: "file", filename: "a.mp3", content: "1"},
		)
		if _, _, _, err := readAceUploadMultipart(ctx, &acev0.AceV0CreateUploadRequest{}); err == nil {
			t.Fatalf("expected error on oversized field part")
		}
	})

	t.Run("too many fields rejected", func(t *testing.T) {
		parts := make([]formPart, 0, uploadMaxFields+2)
		for range uploadMaxFields + 1 {
			parts = append(parts, formPart{name: "extra", content: "v"})
		}
		parts = append(parts, formPart{name: "file", filename: "a.mp3", content: "1"})
		ctx := multipartCtx(t, parts...)
		if _, _, _, err := readAceUploadMultipart(ctx, &acev0.AceV0CreateUploadRequest{}); err == nil {
			t.Fatalf("expected error on too many multipart fields")
		}
	})
}
