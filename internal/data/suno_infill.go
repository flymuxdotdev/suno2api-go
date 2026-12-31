package data

import (
	"fmt"
	"math"
	"strings"
)

const (
	// infillMinDurationS is Suno's minimum replaceable infill section length.
	infillMinDurationS = 3.0

	// infillMaxAutoExtendDurS caps automatic end_s extension (into trailing
	// inter-line gaps / interludes) so an extremely long interlude does not
	// stretch a short edit indefinitely.
	infillMaxAutoExtendDurS = 30.0

	// infillClipEndMarginS keeps automatic end_s extension slightly inside
	// metadata.duration so codec frame rounding cannot push infill_end_s past
	// the decoded audio stream length.
	infillClipEndMarginS = 0.1
)

type studioAlignedWord struct {
	Word    string  `json:"word"`
	StartS  float64 `json:"start_s"`
	EndS    float64 `json:"end_s"`
	Success *bool   `json:"success,omitempty"`
	PAlign  float64 `json:"p_align,omitempty"`
}

// infillPromptResult holds the window-sliced prompt, full-song aligned prompt,
// and original lyrics of the requested infill section.
type infillPromptResult struct {
	ContextPrompt string
	FullPrompt    string
	OrigSection   string
}

// infillWordSpan holds the contiguous word slice [secLo, secHi) partitioned
// from aligned words for the caller's requested [startS, endS] range.
type infillWordSpan struct {
	isAnchor []bool
	anyTimed bool
	secLo    int
	secHi    int
}

func roundSunoSeconds(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// validateInfillBounds validates basic ordering of [reqStartS, reqEndS] and
// rounds both boundaries without enforcing the minimum duration yet.
func validateInfillBounds(reqStartS, reqEndS float64) (startS, endS float64, err error) {
	if reqStartS < 0 || reqEndS <= reqStartS {
		return 0, 0, fmt.Errorf("end_s must be greater than start_s")
	}
	return roundSunoSeconds(reqStartS), roundSunoSeconds(reqEndS), nil
}

// validateInfillMinDuration verifies that the final [startS, endS] span meets
// Suno's minimum replaceable infill duration.
func validateInfillMinDuration(startS, endS float64) error {
	if roundSunoSeconds(endS-startS) < infillMinDurationS {
		return fmt.Errorf(
			"infill region [%.2f, %.2f] is %.2fs, which is shorter than the %.0fs minimum",
			startS, endS, endS-startS, infillMinDurationS,
		)
	}
	return nil
}

// validateInfillRange validates and rounds [reqStartS, reqEndS] without
// altering the caller's requested boundaries.
func validateInfillRange(reqStartS, reqEndS float64) (startS, endS float64, err error) {
	startS, endS, err = validateInfillBounds(reqStartS, reqEndS)
	if err != nil {
		return 0, 0, err
	}
	if err := validateInfillMinDuration(startS, endS); err != nil {
		return 0, 0, err
	}
	return startS, endS, nil
}

// isSectionTagLine reports whether a trimmed line is empty or consists solely
// of bracketed structural tags such as "[Intro]", "[Verse 1]", "[Chorus]".
func isSectionTagLine(trimmed string) bool {
	if trimmed == "" {
		return true
	}
	s := trimmed
	for s != "" {
		if !strings.HasPrefix(s, "[") {
			return false
		}
		end := strings.IndexByte(s, ']')
		if end <= 1 {
			return false
		}
		s = strings.TrimSpace(s[end+1:])
	}
	return true
}

func isSectionTagToken(word string) bool {
	trimmed := strings.TrimSpace(word)
	return trimmed != "" && isSectionTagLine(trimmed)
}

func startsWithSectionTagLine(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	firstLine := trimmed
	if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
		firstLine = firstLine[:nl]
	}
	firstLine = strings.TrimSpace(firstLine)
	return firstLine != "" && isSectionTagLine(firstLine)
}

func hasValidWordTiming(w studioAlignedWord) bool {
	return w.Word != "" && w.EndS > w.StartS && w.StartS >= 0
}

// selectTimingAnchors marks words whose timestamps should guide partitioning.
// It prefers words with Success != false so low-confidence alignments do not
// distort boundaries, falling back to all timed words only when none succeeded.
func selectTimingAnchors(words []studioAlignedWord) ([]bool, bool) {
	anchors := make([]bool, len(words))
	anySuccess := false
	for i, w := range words {
		if hasValidWordTiming(w) && (w.Success == nil || *w.Success) {
			anchors[i] = true
			anySuccess = true
		}
	}
	if anySuccess {
		return anchors, true
	}
	anyTimed := false
	for i, w := range words {
		if hasValidWordTiming(w) {
			anchors[i] = true
			anyTimed = true
		}
	}
	return anchors, anyTimed
}

// findOptimalSplit finds a contiguous split index k in [0..len(words)] that
// minimizes misclassified anchor words relative to isLeft(mid). Using a
// contiguous index guarantees word order is never scrambled even when an
// individual word carries an anomalous out-of-order timestamp.
func findOptimalSplit(words []studioAlignedWord, isAnchor []bool, isLeft func(mid float64) bool, preferRightmost bool) int {
	cost := 0
	for i, w := range words {
		if isAnchor[i] && isLeft((w.StartS+w.EndS)/2) {
			cost++
		}
	}
	bestK := 0
	bestCost := cost
	for i, w := range words {
		if isAnchor[i] {
			if isLeft((w.StartS + w.EndS) / 2) {
				cost--
			} else {
				cost++
			}
		}
		k := i + 1
		if cost < bestCost || (preferRightmost && cost == bestCost) {
			bestCost = cost
			bestK = k
		}
	}
	return bestK
}

type alignedWordLine struct {
	wordStart    int
	wordEnd      int
	isSectionTag bool
	timed        bool
	startS       float64
	endS         float64
}

// groupWordsIntoLines partitions words into contiguous line ranges [wordStart, wordEnd)
// using newline terminators so outer context edges can align to whole lines.
func groupWordsIntoLines(words []studioAlignedWord, isAnchor []bool) []alignedWordLine {
	var lines []alignedWordLine
	curStart := 0
	var lineText strings.Builder
	timed := false
	minStart, maxEnd := 0.0, 0.0

	flush := func(end int) {
		if end <= curStart {
			return
		}
		trimmed := strings.TrimSpace(lineText.String())
		lines = append(lines, alignedWordLine{
			wordStart:    curStart,
			wordEnd:      end,
			isSectionTag: isSectionTagLine(trimmed),
			timed:        timed,
			startS:       minStart,
			endS:         maxEnd,
		})
		curStart = end
		lineText.Reset()
		timed = false
		minStart, maxEnd = 0, 0
	}

	for i, w := range words {
		lineText.WriteString(w.Word)
		if isAnchor[i] {
			if !timed {
				timed = true
				minStart = w.StartS
				maxEnd = w.EndS
			} else {
				if w.StartS < minStart {
					minStart = w.StartS
				}
				if w.EndS > maxEnd {
					maxEnd = w.EndS
				}
			}
		}
		if strings.HasSuffix(strings.TrimRight(w.Word, "\r"), "\n") {
			flush(i + 1)
		}
	}
	flush(len(words))
	return lines
}

func joinWordRange(words []studioAlignedWord, lo, hi int) string {
	var b strings.Builder
	for i := lo; i < hi; i++ {
		b.WriteString(words[i].Word)
	}
	return b.String()
}

// locateInfillWordSpan partitions aligned words into the contiguous slice
// [secLo, secHi) covered by the caller's requested [startS, endS] range.
func locateInfillWordSpan(words []studioAlignedWord, startS, endS float64, replacement string) infillWordSpan {
	if len(words) == 0 {
		return infillWordSpan{}
	}
	isAnchor, anyTimed := selectTimingAnchors(words)
	if !anyTimed {
		return infillWordSpan{isAnchor: isAnchor, anyTimed: false}
	}

	// Partition [secLo, secHi) as a contiguous slice of words so original word
	// order is always preserved, even if individual timestamps are noisy.
	secLo := findOptimalSplit(words, isAnchor, func(mid float64) bool { return mid < startS }, true)
	secHi := findOptimalSplit(words, isAnchor, func(mid float64) bool { return mid <= endS }, false)
	if secLo > secHi {
		secLo = secHi
	}

	rep := strings.TrimSpace(replacement)

	// Preserve structural section tags (e.g. "[Chorus]\n", "[副歌]\n") sitting at
	// the section boundary so replacing lyrics does not drop the tag unless the
	// replacement itself supplies a leading section tag.
	if rep == "" || !startsWithSectionTagLine(rep) {
		for secLo < secHi && (strings.TrimSpace(words[secLo].Word) == "" || isSectionTagToken(words[secLo].Word)) {
			secLo++
		}
	}
	for secHi > secLo && (strings.TrimSpace(words[secHi-1].Word) == "" || isSectionTagToken(words[secHi-1].Word)) {
		secHi--
	}

	return infillWordSpan{
		isAnchor: isAnchor,
		anyTimed: true,
		secLo:    secLo,
		secHi:    secHi,
	}
}

// extendInfillEndToNextWord extends endS rightward to the start_s of the next
// timed lyric word after the replaced span. Forced-alignment end_s timestamps
// routinely stop before sustained vocal tails finish, which otherwise leaks
// trailing original syllables right after infill_end_s.
//
// Invariants:
//   - Never shrinks endS.
//   - Leaves pure instrumental/gap selections (secLo >= secHi) untouched.
//   - Leaves the final lyric line (no following timed lyric word) untouched.
//   - Skips structural section tags (e.g. "[Chorus]") and anomalous timestamps.
//   - Caps automatic extension to clipDurationS - infillClipEndMarginS (when
//     duration is known) and startS + infillMaxAutoExtendDurS.
func extendInfillEndToNextWord(words []studioAlignedWord, span infillWordSpan, startS, endS, clipDurationS float64) float64 {
	if !span.anyTimed || span.secLo >= span.secHi {
		return endS
	}

	foundNext := false
	minNextStart := 0.0
	for i := span.secHi; i < len(words); i++ {
		if !span.isAnchor[i] {
			continue
		}
		if strings.TrimSpace(words[i].Word) == "" || isSectionTagToken(words[i].Word) {
			continue
		}
		// Ignore anomalous out-of-order words that ended at or before endS.
		if words[i].EndS <= endS {
			continue
		}
		if !foundNext || words[i].StartS < minNextStart {
			foundNext = true
			minNextStart = words[i].StartS
		}
	}

	if !foundNext {
		return endS
	}
	targetEnd := minNextStart

	if clipDurationS > 0 {
		safeClipEnd := clipDurationS - infillClipEndMarginS
		if safeClipEnd < 0 {
			safeClipEnd = 0
		}
		if targetEnd > safeClipEnd {
			targetEnd = safeClipEnd
		}
	}
	if maxEnd := startS + infillMaxAutoExtendDurS; targetEnd > maxEnd {
		targetEnd = maxEnd
	}
	targetEnd = roundSunoSeconds(targetEnd)
	if targetEnd <= endS {
		return endS
	}
	return targetEnd
}

// buildInfillPromptsFromWords slices aligned words into the [ctxStart, ctxEnd]
// context prompt and full song prompt. The replaced section [startS, endS] is
// partitioned at contiguous word boundaries (allowing mid-line infill ranges
// without reordering out-of-order timestamps), while outer context window edges
// [ctxStart, ctxEnd] align to whole lyric lines.
func buildInfillPromptsFromWords(words []studioAlignedWord, ctxStart, ctxEnd, startS, endS float64, replacement string) infillPromptResult {
	span := locateInfillWordSpan(words, startS, endS, replacement)
	return buildInfillPromptsForSpan(words, span, ctxStart, ctxEnd, replacement, "")
}

func buildInfillPromptsForSpan(words []studioAlignedWord, span infillWordSpan, ctxStart, ctxEnd float64, replacement, callerFullLyrics string) infillPromptResult {
	if len(words) == 0 || !span.anyTimed {
		r := strings.TrimSpace(replacement)
		return infillPromptResult{ContextPrompt: r, FullPrompt: r}
	}

	isAnchor := span.isAnchor
	secLo, secHi := span.secLo, span.secHi
	rep := strings.TrimSpace(replacement)

	// Align outer context window edges [ctxLo, ctxHi) to whole lyric lines while
	// guaranteeing [secLo, secHi) always stays inside [ctxLo, ctxHi).
	const eps = 1e-6
	lines := groupWordsIntoLines(words, isAnchor)
	ctxLo, ctxHi := secLo, secHi
	if len(lines) > 0 {
		leftScanStart := -1
		rightScanStart := len(lines)

		if secLo < secHi {
			firstLineIdx, lastLineIdx := -1, -1
			for li, line := range lines {
				if firstLineIdx < 0 && secLo < line.wordEnd {
					firstLineIdx = li
				}
				if secHi-1 < line.wordEnd {
					lastLineIdx = li
					break
				}
			}
			if firstLineIdx >= 0 {
				if !lines[firstLineIdx].timed || lines[firstLineIdx].startS >= ctxStart-eps {
					ctxLo = lines[firstLineIdx].wordStart
				}
				leftScanStart = firstLineIdx - 1
			}
			if lastLineIdx >= 0 {
				if !lines[lastLineIdx].timed || lines[lastLineIdx].endS <= ctxEnd+eps {
					ctxHi = lines[lastLineIdx].wordEnd
				}
				rightScanStart = lastLineIdx + 1
			}
		} else {
			for li, line := range lines {
				if line.wordEnd <= secLo {
					leftScanStart = li
				}
				if rightScanStart == len(lines) && line.wordStart >= secHi {
					rightScanStart = li
				}
			}
		}

		// Expand ctxLo backward over complete lines inside ctxStart, keeping
		// immediately preceding untimed section tag lines.
		for li := leftScanStart; li >= 0; li-- {
			line := lines[li]
			if !line.timed {
				if line.isSectionTag {
					ctxLo = line.wordStart
				}
				continue
			}
			if line.startS < ctxStart-eps {
				break
			}
			ctxLo = line.wordStart
		}

		// Expand ctxHi forward over complete lines inside ctxEnd without leaving
		// dangling untimed section tags at the end of the context window.
		for li := rightScanStart; li < len(lines); li++ {
			line := lines[li]
			if !line.timed {
				continue
			}
			if line.endS > ctxEnd+eps {
				break
			}
			ctxHi = line.wordEnd
		}
	}

	beforeCtx := joinWordRange(words, 0, ctxLo)
	ctxBefore := joinWordRange(words, ctxLo, secLo)
	rawInSection := joinWordRange(words, secLo, secHi)
	ctxAfter := joinWordRange(words, secHi, ctxHi)
	afterCtx := joinWordRange(words, ctxHi, len(words))

	origSection := strings.TrimSpace(rawInSection)
	var res infillPromptResult
	if origSection == "" {
		// Pure instrumental / gap section: insert replacement cleanly on its own line.
		if rep == "" {
			res = infillPromptResult{
				ContextPrompt: strings.TrimSpace(ctxBefore + rawInSection + ctxAfter),
				FullPrompt:    strings.TrimSpace(beforeCtx + ctxBefore + rawInSection + ctxAfter + afterCtx),
				OrigSection:   "",
			}
		} else {
			res = infillPromptResult{
				ContextPrompt: spliceInstrumentalGap(ctxBefore, rep, ctxAfter),
				FullPrompt:    spliceInstrumentalGap(beforeCtx+ctxBefore, rep, ctxAfter+afterCtx),
				OrigSection:   "",
			}
		}
	} else {
		midText := rawInSection
		if rep != "" {
			midText = preserveBoundaryWhitespace(rawInSection, rep)
		}
		res = infillPromptResult{
			ContextPrompt: strings.TrimSpace(ctxBefore + midText + ctxAfter),
			FullPrompt:    strings.TrimSpace(beforeCtx + ctxBefore + midText + ctxAfter + afterCtx),
			OrigSection:   origSection,
		}
	}

	// When the caller supplies an explicitly updated full_lyrics, slice the
	// ±30s context window directly out of it so ContextPrompt stays consistent
	// with ContinuedAlignedPrompt even if end_s slightly missed a word midpoint.
	if strings.TrimSpace(callerFullLyrics) != "" {
		origFull := beforeCtx + ctxBefore + rawInSection + ctxAfter + afterCtx
		ctxEndsAtLineBreak := ctxHi < len(words) && ctxHi > 0 && strings.HasSuffix(strings.TrimRight(words[ctxHi-1].Word, "\r"), "\n")
		if sliced, ok := sliceCallerFullLyricsToContext(callerFullLyrics, origFull, beforeCtx, afterCtx, ctxEndsAtLineBreak, rep); ok {
			res.ContextPrompt = sliced
		}
	}

	return res
}

func normalizeLineEndings(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func sliceCallerFullLyricsToContext(callerFullLyrics, origFull, beforeCtx, afterCtx string, ctxEndsAtLineBreak bool, rep string) (string, bool) {
	full := strings.TrimSpace(normalizeLineEndings(callerFullLyrics))
	if full == "" {
		return "", false
	}
	orig := strings.TrimSpace(normalizeLineEndings(origFull))
	if full == orig {
		return "", false
	}

	cur := full
	beforeNorm := normalizeLineEndings(beforeCtx)
	if before := strings.TrimSpace(beforeNorm); before != "" {
		if !strings.HasPrefix(cur, before) {
			return "", false
		}
		rem := cur[len(before):]
		if rem != "" {
			if strings.HasSuffix(strings.TrimRight(beforeNorm, " \t"), "\n") {
				if !strings.HasPrefix(rem, "\n") {
					return "", false
				}
			} else if strings.HasSuffix(beforeNorm, " ") || strings.HasSuffix(beforeNorm, "\t") {
				if !strings.HasPrefix(rem, " ") && !strings.HasPrefix(rem, "\t") && !strings.HasPrefix(rem, "\n") {
					return "", false
				}
			}
		}
		cur = strings.TrimLeft(rem, " \t\n")
	}

	afterNorm := normalizeLineEndings(afterCtx)
	if after := strings.TrimSpace(afterNorm); after != "" {
		if !strings.HasSuffix(cur, after) {
			return "", false
		}
		rem := cur[:len(cur)-len(after)]
		if rem != "" && ctxEndsAtLineBreak {
			if !strings.HasSuffix(rem, "\n") {
				return "", false
			}
		}
		cur = strings.TrimRight(rem, " \t\n")
	}

	cur = strings.TrimSpace(cur)
	if cur == "" {
		return "", false
	}
	if repNorm := strings.TrimSpace(normalizeLineEndings(rep)); repNorm != "" && !strings.Contains(cur, repNorm) {
		return "", false
	}
	return cur, true
}

func preserveBoundaryWhitespace(rawInSection, rep string) string {
	trimmed := strings.TrimSpace(rawInSection)
	if trimmed == "" {
		return rep
	}
	leadEnd := strings.Index(rawInSection, trimmed)
	leadWS := rawInSection[:leadEnd]
	trailWS := rawInSection[leadEnd+len(trimmed):]
	return leadWS + rep + trailWS
}

func spliceInstrumentalGap(before, mid, after string) string {
	if mid == "" {
		return strings.TrimSpace(before + after)
	}
	var b strings.Builder
	beforeTrim := strings.TrimRight(before, "\r\n")
	afterTrim := strings.TrimLeft(after, "\r\n")
	if beforeTrim != "" {
		b.WriteString(beforeTrim)
		b.WriteByte('\n')
	}
	b.WriteString(mid)
	if afterTrim != "" {
		b.WriteByte('\n')
		b.WriteString(afterTrim)
	}
	return strings.TrimSpace(b.String())
}
