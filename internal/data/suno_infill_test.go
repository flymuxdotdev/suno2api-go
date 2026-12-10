package data

import (
	"strings"
	"testing"
)

func boolPtrTest(v bool) *bool { return &v }

func TestSnapInfillRegionToAlignedLines(t *testing.T) {
	words := []studioAlignedWord{
		{Word: "[Intro]\n", StartS: 0.5, EndS: 1.0, Success: boolPtrTest(true)},
		{Word: "风", StartS: 10.0, EndS: 10.6, Success: boolPtrTest(true)},
		{Word: "吹来\n", StartS: 10.6, EndS: 12.0, Success: boolPtrTest(true)},
		{Word: "[Chorus]\n", StartS: 20.5, EndS: 21.0, Success: boolPtrTest(true)},
		{Word: "大雨", StartS: 21.72, EndS: 24.76, Success: boolPtrTest(true)},
		{Word: "的夜晚\n", StartS: 25.0, EndS: 28.0, Success: boolPtrTest(true)},
		{Word: "月光", StartS: 28.5, EndS: 30.2, Success: boolPtrTest(true)},
		{Word: "落下来\n", StartS: 30.2, EndS: 33.0, Success: boolPtrTest(true)},
		{Word: "尾声", StartS: 55.0, EndS: 58.0, Success: boolPtrTest(true)},
	}

	t.Run("exact whole line", func(t *testing.T) {
		snap, err := snapInfillRegionToAlignedLines(words, 21.72, 28.0)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !snap.HasLyrics || snap.StartS != 21.72 || snap.EndS != 28.0 {
			t.Fatalf("unexpected snap: %+v", snap)
		}
	})

	t.Run("gap-padded range snaps to exact word boundaries", func(t *testing.T) {
		snap, err := snapInfillRegionToAlignedLines(words, 21.3, 28.2)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !snap.HasLyrics || snap.StartS != 21.72 || snap.EndS != 28.0 {
			t.Fatalf("expected [21.72, 28.0], got [%.2f, %.2f]", snap.StartS, snap.EndS)
		}
	})

	t.Run("minor jitter inside line edge snaps cleanly", func(t *testing.T) {
		snap, err := snapInfillRegionToAlignedLines(words, 21.85, 27.85)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !snap.HasLyrics || snap.StartS != 21.72 || snap.EndS != 28.0 {
			t.Fatalf("expected [21.72, 28.0], got [%.2f, %.2f]", snap.StartS, snap.EndS)
		}
	})

	t.Run("multi-line selection snaps across first to last line", func(t *testing.T) {
		snap, err := snapInfillRegionToAlignedLines(words, 21.5, 33.2)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !snap.HasLyrics || snap.StartS != 21.72 || snap.EndS != 33.0 {
			t.Fatalf("expected [21.72, 33.0], got [%.2f, %.2f]", snap.StartS, snap.EndS)
		}
	})

	t.Run("half-line end cut rejected", func(t *testing.T) {
		_, err := snapInfillRegionToAlignedLines(words, 21.72, 24.76)
		if err == nil || !strings.Contains(err.Error(), "splits lyric line") {
			t.Fatalf("expected half-line rejection, got err=%v", err)
		}
	})

	t.Run("half-line start and end cut rejected", func(t *testing.T) {
		_, err := snapInfillRegionToAlignedLines(words, 24.0, 31.0)
		if err == nil || !strings.Contains(err.Error(), "splits lyric line") {
			t.Fatalf("expected half-line rejection, got err=%v", err)
		}
	})

	t.Run("snapped region shorter than 3 seconds rejected", func(t *testing.T) {
		_, err := snapInfillRegionToAlignedLines(words, 9.5, 12.8)
		if err == nil || !strings.Contains(err.Error(), "3s minimum") {
			t.Fatalf("expected <3s rejection, got err=%v", err)
		}
	})

	t.Run("instrumental gap >= 3s accepted without lyrics", func(t *testing.T) {
		snap, err := snapInfillRegionToAlignedLines(words, 13.0, 19.5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if snap.HasLyrics || snap.StartS != 13.0 || snap.EndS != 19.5 {
			t.Fatalf("unexpected instrumental snap: %+v", snap)
		}
	})

	t.Run("tiny boundary bleed from adjacent lines does not reject", func(t *testing.T) {
		bleedWords := []studioAlignedWord{
			{Word: "前一句\n", StartS: 17.0, EndS: 21.80},
			{Word: "主句", StartS: 21.72, EndS: 24.50},
			{Word: "尾巴\n", StartS: 24.60, EndS: 28.00},
			{Word: "下一句\n", StartS: 27.95, EndS: 32.00},
		}
		snap, err := snapInfillRegionToAlignedLines(bleedWords, 21.70, 28.05)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !snap.HasLyrics || snap.StartS != 21.72 || snap.EndS != 28.00 {
			t.Fatalf("expected [21.72, 28.00], got [%.2f, %.2f]", snap.StartS, snap.EndS)
		}
	})
}

func TestBuildInfillPromptsFromSnap(t *testing.T) {
	words := []studioAlignedWord{
		{Word: "[Intro]\n", StartS: 0.5, EndS: 1.0},
		{Word: "风", StartS: 9.5, EndS: 10.5},
		{Word: "吹来\n", StartS: 10.5, EndS: 12.0},
		{Word: "[Chorus]\n", StartS: 20.5, EndS: 21.0},
		{Word: "大雨", StartS: 21.72, EndS: 24.76},
		{Word: "的夜晚\n", StartS: 25.0, EndS: 28.0},
		{Word: "月光", StartS: 48.5, EndS: 49.5},
		{Word: "落下来\n", StartS: 49.6, EndS: 51.0},
		{Word: "尾声", StartS: 55.0, EndS: 58.0},
	}

	snap, err := snapInfillRegionToAlignedLines(words, 21.5, 28.2)
	if err != nil {
		t.Fatalf("snap: %v", err)
	}

	// Context window [10.0, 50.0] cuts "风吹来" [9.5, 12.0] on the left and
	// "月光落下来" [48.5, 51.0] on the right — both partial edge lines must be
	// excluded cleanly instead of emitting broken "吹来" or "月光".
	res := buildInfillPromptsFromSnap(snap, 10.0, 50.0, "暴雨的夜晚")
	if res.OrigSection != "大雨的夜晚" {
		t.Fatalf("origSection = %q, want 大雨的夜晚", res.OrigSection)
	}
	if res.ContextPrompt != "[Chorus]\n暴雨的夜晚" {
		t.Fatalf("contextPrompt = %q, want %q", res.ContextPrompt, "[Chorus]\n暴雨的夜晚")
	}
	wantFull := "[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n月光落下来\n尾声"
	if res.FullPrompt != wantFull {
		t.Fatalf("fullPrompt = %q, want %q", res.FullPrompt, wantFull)
	}

	// Wider window [0, 52] includes complete "风吹来" and "月光落下来", excludes "尾声".
	wide := buildInfillPromptsFromSnap(snap, 0, 52.0, "暴雨的夜晚")
	wantWide := "[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n月光落下来"
	if wide.ContextPrompt != wantWide {
		t.Fatalf("wide contextPrompt = %q, want %q", wide.ContextPrompt, wantWide)
	}

	// Empty replacement preserves original section text.
	keep := buildInfillPromptsFromSnap(snap, 0, 52.0, "")
	wantKeep := "[Intro]\n风吹来\n[Chorus]\n大雨的夜晚\n月光落下来"
	if keep.ContextPrompt != wantKeep {
		t.Fatalf("keep contextPrompt = %q, want %q", keep.ContextPrompt, wantKeep)
	}
}

func TestBuildInfillPromptsInstrumentalGap(t *testing.T) {
	words := []studioAlignedWord{
		{Word: "第一句\n", StartS: 5.0, EndS: 8.0},
		{Word: "第二句\n", StartS: 20.0, EndS: 24.0},
	}
	snap, err := snapInfillRegionToAlignedLines(words, 10.0, 16.0)
	if err != nil {
		t.Fatalf("snap: %v", err)
	}
	res := buildInfillPromptsFromSnap(snap, 0, 30.0, "插入一句")
	if res.OrigSection != "" {
		t.Fatalf("expected empty origSection, got %q", res.OrigSection)
	}
	want := "第一句\n插入一句\n第二句"
	if res.ContextPrompt != want || res.FullPrompt != want {
		t.Fatalf("got ctx=%q full=%q, want %q", res.ContextPrompt, res.FullPrompt, want)
	}
}
