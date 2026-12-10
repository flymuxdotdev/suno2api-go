package data

import (
	"strings"
	"testing"
)

func boolPtrTest(v bool) *bool { return &v }

func TestValidateInfillRange(t *testing.T) {
	t.Run("accepts valid range verbatim rounded to 4 decimals", func(t *testing.T) {
		start, end, err := validateInfillRange(44.98, 50.98)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if start != 44.98 || end != 50.98 {
			t.Fatalf("got [%.4f, %.4f], want [44.98, 50.98]", start, end)
		}
	})

	t.Run("accepts exact 3s minimum", func(t *testing.T) {
		start, end, err := validateInfillRange(10.0, 13.0)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if start != 10.0 || end != 13.0 {
			t.Fatalf("got [%.2f, %.2f], want [10.0, 13.0]", start, end)
		}
	})

	t.Run("rejects range shorter than 3 seconds", func(t *testing.T) {
		_, _, err := validateInfillRange(10.0, 12.5)
		if err == nil || !strings.Contains(err.Error(), "3s minimum") {
			t.Fatalf("expected <3s error, got %v", err)
		}
	})

	t.Run("rejects negative or inverted range", func(t *testing.T) {
		if _, _, err := validateInfillRange(-1, 5); err == nil {
			t.Fatal("expected error for negative start_s")
		}
		if _, _, err := validateInfillRange(10, 10); err == nil {
			t.Fatal("expected error for start_s == end_s")
		}
	})
}

func TestBuildInfillPromptsFromWords(t *testing.T) {
	words := []studioAlignedWord{
		{Word: "[Intro]\n", StartS: 0.5, EndS: 1.0, Success: boolPtrTest(true)},
		{Word: "风", StartS: 9.5, EndS: 10.5, Success: boolPtrTest(true)},
		{Word: "吹来\n", StartS: 10.5, EndS: 12.0, Success: boolPtrTest(true)},
		{Word: "[Chorus]\n", StartS: 20.5, EndS: 21.0, Success: boolPtrTest(true)},
		{Word: "大雨", StartS: 21.72, EndS: 24.76, Success: boolPtrTest(true)},
		{Word: "的夜晚\n", StartS: 25.0, EndS: 28.0, Success: boolPtrTest(true)},
		{Word: "月光", StartS: 48.5, EndS: 49.5, Success: boolPtrTest(true)},
		{Word: "落下来\n", StartS: 49.6, EndS: 51.0, Success: boolPtrTest(true)},
		{Word: "尾声", StartS: 55.0, EndS: 58.0, Success: boolPtrTest(true)},
	}

	t.Run("whole line replacement preserves newline before next line", func(t *testing.T) {
		res := buildInfillPromptsFromWords(words, 0, 52.0, 21.5, 28.2, "暴雨的夜晚")
		if res.OrigSection != "大雨的夜晚" {
			t.Fatalf("origSection = %q, want 大雨的夜晚", res.OrigSection)
		}
		wantCtx := "[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n月光落下来"
		if res.ContextPrompt != wantCtx {
			t.Fatalf("contextPrompt = %q, want %q", res.ContextPrompt, wantCtx)
		}
		wantFull := "[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n月光落下来\n尾声"
		if res.FullPrompt != wantFull {
			t.Fatalf("fullPrompt = %q, want %q", res.FullPrompt, wantFull)
		}
	})

	t.Run("mid-line replacement splices at word level without altering remaining words", func(t *testing.T) {
		res := buildInfillPromptsFromWords(words, 0, 52.0, 21.72, 24.76, "暴雨")
		if res.OrigSection != "大雨" {
			t.Fatalf("origSection = %q, want 大雨", res.OrigSection)
		}
		wantCtx := "[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n月光落下来"
		if res.ContextPrompt != wantCtx {
			t.Fatalf("contextPrompt = %q, want %q", res.ContextPrompt, wantCtx)
		}
	})

	t.Run("empty replacement preserves original section text", func(t *testing.T) {
		res := buildInfillPromptsFromWords(words, 0, 52.0, 21.5, 28.2, "")
		want := "[Intro]\n风吹来\n[Chorus]\n大雨的夜晚\n月光落下来"
		if res.ContextPrompt != want {
			t.Fatalf("contextPrompt = %q, want %q", res.ContextPrompt, want)
		}
		if res.OrigSection != "大雨的夜晚" {
			t.Fatalf("origSection = %q, want 大雨的夜晚", res.OrigSection)
		}
	})

	t.Run("mid-line arbitrary selection matches word-level boundaries", func(t *testing.T) {
		caseWords := []studioAlignedWord{
			{Word: "我还", StartS: 43.82, EndS: 44.09, Success: boolPtrTest(true)},
			{Word: "留在", StartS: 44.63, EndS: 44.79, Success: boolPtrTest(true)},
			{Word: "刚", StartS: 45.56, EndS: 45.86, Success: boolPtrTest(true)},
			{Word: "才那一拍\n", StartS: 46.00, EndS: 47.77, Success: boolPtrTest(true)},
			{Word: "[副歌]\n", StartS: 50.12, EndS: 50.43, Success: boolPtrTest(true)},
			{Word: "手", StartS: 50.12, EndS: 50.43, Success: boolPtrTest(true)},
			{Word: "还在", StartS: 50.63, EndS: 50.79, Success: boolPtrTest(true)},
			{Word: "抖，不是怕\n", StartS: 51.00, EndS: 53.93, Success: boolPtrTest(true)},
		}
		res := buildInfillPromptsFromWords(caseWords, 14.98, 80.98, 44.98, 50.98, "")
		wantOrig := "刚才那一拍\n[副歌]\n手还在"
		if res.OrigSection != wantOrig {
			t.Fatalf("origSection = %q, want %q", res.OrigSection, wantOrig)
		}
		wantFull := "我还留在刚才那一拍\n[副歌]\n手还在抖，不是怕"
		if res.FullPrompt != wantFull {
			t.Fatalf("fullPrompt = %q, want %q", res.FullPrompt, wantFull)
		}
	})

	t.Run("context window outer edges align to whole lines without half-line fragments", func(t *testing.T) {
		// Context window [10.5, 50.0] cuts "风吹来" [9.5, 12.0] on the left and
		// "月光落下来" [48.5, 51.0] on the right — both partial outer lines must
		// be excluded instead of emitting broken "吹来" or "月光".
		res := buildInfillPromptsFromWords(words, 10.5, 50.0, 21.5, 28.2, "暴雨的夜晚")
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
	})

	t.Run("out-of-order and low-confidence timestamps never reorder words", func(t *testing.T) {
		// Even with an anomalous 100s spike (both when Success is nil/true and
		// when Success is false), original word order must remain intact.
		noisyWords := []studioAlignedWord{
			{Word: "甲", StartS: 5.0, EndS: 6.0},
			{Word: "乙", StartS: 100.0, EndS: 101.0},
			{Word: "丙\n", StartS: 7.0, EndS: 8.0},
			{Word: "丁", StartS: 20.0, EndS: 24.0},
		}
		res := buildInfillPromptsFromWords(noisyWords, 0, 50.0, 20.0, 24.0, "新")
		if res.OrigSection != "丁" {
			t.Fatalf("origSection = %q, want 丁", res.OrigSection)
		}
		want := "甲乙丙\n新"
		if res.ContextPrompt != want || res.FullPrompt != want {
			t.Fatalf("got ctx=%q full=%q, want %q", res.ContextPrompt, res.FullPrompt, want)
		}

		// Low-confidence word (Success=false) carrying an anomalous timestamp
		// inside the replaced window must not pull earlier words into inSection.
		lowConfWords := []studioAlignedWord{
			{Word: "前句", StartS: 5.0, EndS: 6.0, Success: boolPtrTest(true)},
			{Word: "噪点\n", StartS: 21.0, EndS: 22.0, Success: boolPtrTest(false)},
			{Word: "目标句", StartS: 20.0, EndS: 24.0, Success: boolPtrTest(true)},
		}
		res2 := buildInfillPromptsFromWords(lowConfWords, 0, 50.0, 20.0, 24.0, "新句")
		if res2.OrigSection != "目标句" {
			t.Fatalf("lowConf origSection = %q, want 目标句", res2.OrigSection)
		}
		want2 := "前句噪点\n新句"
		if res2.ContextPrompt != want2 || res2.FullPrompt != want2 {
			t.Fatalf("lowConf got ctx=%q full=%q, want %q", res2.ContextPrompt, res2.FullPrompt, want2)
		}
	})

	t.Run("timed section tag at section boundary is preserved when replacing lyrics", func(t *testing.T) {
		taggedWords := []studioAlignedWord{
			{Word: "第一句\n", StartS: 5.0, EndS: 8.0, Success: boolPtrTest(true)},
			{Word: "[副歌]\n", StartS: 50.12, EndS: 50.43, Success: boolPtrTest(true)},
			{Word: "手还在抖\n", StartS: 50.12, EndS: 53.93, Success: boolPtrTest(true)},
		}
		// Replacement without a section tag keeps the original timed [副歌] tag.
		res := buildInfillPromptsFromWords(taggedWords, 0, 60.0, 50.0, 54.0, "新歌词")
		if res.OrigSection != "手还在抖" {
			t.Fatalf("origSection = %q, want 手还在抖", res.OrigSection)
		}
		want := "第一句\n[副歌]\n新歌词"
		if res.ContextPrompt != want || res.FullPrompt != want {
			t.Fatalf("got ctx=%q full=%q, want %q", res.ContextPrompt, res.FullPrompt, want)
		}

		// Replacement that already includes its own leading section tag avoids duplication.
		resWithTag := buildInfillPromptsFromWords(taggedWords, 0, 60.0, 50.0, 54.0, "[副歌]\n新歌词")
		if resWithTag.ContextPrompt != want || resWithTag.FullPrompt != want {
			t.Fatalf("with tag got ctx=%q full=%q, want %q", resWithTag.ContextPrompt, resWithTag.FullPrompt, want)
		}
	})

	t.Run("untimed leading section tag stays before replaced section", func(t *testing.T) {
		untimedWords := []studioAlignedWord{
			{Word: "第一句\n", StartS: 5.0, EndS: 8.0},
			{Word: "[Chorus]\n", StartS: 0, EndS: 0},
			{Word: "第二句\n", StartS: 10.0, EndS: 15.0},
			{Word: "第三句\n", StartS: 18.0, EndS: 22.0},
		}
		res := buildInfillPromptsFromWords(untimedWords, 0, 30.0, 10.0, 15.0, "新二句")
		if res.OrigSection != "第二句" {
			t.Fatalf("origSection = %q, want 第二句", res.OrigSection)
		}
		want := "第一句\n[Chorus]\n新二句\n第三句"
		if res.ContextPrompt != want || res.FullPrompt != want {
			t.Fatalf("got ctx=%q full=%q, want %q", res.ContextPrompt, res.FullPrompt, want)
		}
	})

	t.Run("english space-separated word preserves trailing space", func(t *testing.T) {
		enWords := []studioAlignedWord{
			{Word: "Hello ", StartS: 5.0, EndS: 6.0},
			{Word: "world ", StartS: 10.0, EndS: 14.0},
			{Word: "today\n", StartS: 16.0, EndS: 18.0},
		}
		res := buildInfillPromptsFromWords(enWords, 0, 30.0, 10.0, 14.0, "earth")
		if res.ContextPrompt != "Hello earth today" {
			t.Fatalf("contextPrompt = %q, want %q", res.ContextPrompt, "Hello earth today")
		}
	})
}

func TestBuildInfillPromptsInstrumentalGap(t *testing.T) {
	words := []studioAlignedWord{
		{Word: "第一句\n", StartS: 5.0, EndS: 8.0},
		{Word: "第二句\n", StartS: 20.0, EndS: 24.0},
	}
	res := buildInfillPromptsFromWords(words, 0, 30.0, 10.0, 16.0, "插入一句")
	if res.OrigSection != "" {
		t.Fatalf("expected empty origSection, got %q", res.OrigSection)
	}
	want := "第一句\n插入一句\n第二句"
	if res.ContextPrompt != want || res.FullPrompt != want {
		t.Fatalf("got ctx=%q full=%q, want %q", res.ContextPrompt, res.FullPrompt, want)
	}
}
