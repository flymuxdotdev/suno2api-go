package data

import (
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestTaskResultLyricsRoundTrip(t *testing.T) {
	in := &biz.SunoTaskResult{
		Lyrics: &biz.SunoTaskLyricsResult{
			ID:     "lyr-123",
			Status: "complete",
			Title:  "Autumn Rain",
			Text:   "[Verse]\nRain falls softly on Kyoto streets",
		},
	}
	sc := toSchemaTaskResult(in)
	if sc == nil || sc.Lyrics == nil {
		t.Fatalf("toSchemaTaskResult dropped Lyrics: %+v", sc)
	}
	out := fromSchemaTaskResult(sc)
	if out == nil || out.Lyrics == nil {
		t.Fatalf("fromSchemaTaskResult dropped Lyrics: %+v", out)
	}
	if *out.Lyrics != *in.Lyrics {
		t.Fatalf("Lyrics round-trip = %+v; want %+v", *out.Lyrics, *in.Lyrics)
	}
}

func TestUsageLogMatchesQueryRequestedAndTargetModel(t *testing.T) {
	entry := &biz.SunoUsageLog{
		ID:             "req-1",
		Endpoint:       "POST /suno/submit/MUSIC",
		Model:          "v6-mini",
		RequestedModel: "chirp-v3-0",
	}
	if !usageLogMatchesQuery(entry, "chirp-v3-0") {
		t.Fatal("expected query to match requested_model")
	}
	if !usageLogMatchesQuery(entry, "v6-mini") {
		t.Fatal("expected query to match target model")
	}
	if !usageLogMatchesQuery(entry, "/suno/submit/music") {
		t.Fatal("expected query to match /suno/submit/MUSIC endpoint")
	}
}
