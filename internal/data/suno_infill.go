package data

import (
	"fmt"
	"math"
	"strings"
)

const (
	// infillMinDurationS is Suno's minimum replaceable infill section length.
	infillMinDurationS = 3.0

	// infillLineBoundaryTolS tolerates minor rounding / LRC cursor jitter at
	// whole-line edges without misclassifying an aligned selection as a
	// half-line split or pulling an adjacent line in on tiny boundary bleed.
	infillLineBoundaryTolS = 0.25

	// infillWordBoundaryEpsS is the strict epsilon used to detect whether a
	// boundary explicitly skips or excludes a full timed word inside a line.
	infillWordBoundaryEpsS = 0.05
)

type studioAlignedWord struct {
	Word    string  `json:"word"`
	StartS  float64 `json:"start_s"`
	EndS    float64 `json:"end_s"`
	Success *bool   `json:"success,omitempty"`
	PAlign  float64 `json:"p_align,omitempty"`
}

type alignedLyricLine struct {
	textStart      int // byte offset in fullText (inclusive)
	textEnd        int // byte offset in fullText (exclusive, excluding trailing \r/\n)
	text           string
	isSectionTag   bool
	timed          bool
	startS         float64
	endS           float64
	timedWordCount int
	firstWordEndS  float64
	lastWordStartS float64
}

type parsedAlignedLyrics struct {
	fullText string
	lines    []alignedLyricLine
}

// infillRegionSnap describes the result of snapping a requested [start_s, end_s]
// range to whole aligned lyric line boundaries.
type infillRegionSnap struct {
	StartS           float64
	EndS             float64
	HasLyrics        bool // true when one or more timed lyric lines were selected
	FirstLineIdx     int  // index into parsed.lines when HasLyrics is true
	LastLineIdx      int  // index into parsed.lines when HasLyrics is true
	ReplaceStartByte int
	ReplaceEndByte   int
	parsed           parsedAlignedLyrics
}

// infillPromptResult holds the window-sliced prompt, full-song aligned prompt,
// and original lyrics of the snapped section.
type infillPromptResult struct {
	ContextPrompt string
	FullPrompt    string
	OrigSection   string
}

func roundSunoSeconds(v float64) float64 {
	return math.Round(v*10000) / 10000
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

type wordTimingCandidate struct {
	startS  float64
	endS    float64
	success bool
}

func parseAlignedLyricLines(words []studioAlignedWord) parsedAlignedLyrics {
	var full strings.Builder
	var lines []alignedLyricLine

	type lineAcc struct {
		started   bool
		textStart int
		textEnd   int
		timings   []wordTimingCandidate
	}
	var cur lineAcc

	flushLine := func() {
		if !cur.started {
			return
		}
		raw := full.String()[cur.textStart:cur.textEnd]
		trimmed := strings.TrimSpace(raw)
		line := alignedLyricLine{
			textStart:    cur.textStart,
			textEnd:      cur.textEnd,
			text:         trimmed,
			isSectionTag: isSectionTagLine(trimmed),
		}
		// Prefer words with success != false; fall back to any word with
		// end_s > start_s so low-confidence lines are not lost.
		var chosen []wordTimingCandidate
		for _, tc := range cur.timings {
			if tc.success {
				chosen = append(chosen, tc)
			}
		}
		if len(chosen) == 0 {
			chosen = cur.timings
		}
		if len(chosen) > 0 {
			line.timed = true
			line.timedWordCount = len(chosen)
			line.startS = chosen[0].startS
			line.endS = chosen[0].endS
			line.firstWordEndS = chosen[0].endS
			line.lastWordStartS = chosen[0].startS
			for _, tc := range chosen[1:] {
				if tc.startS < line.startS {
					line.startS = tc.startS
					line.firstWordEndS = tc.endS
				}
				if tc.endS > line.endS {
					line.endS = tc.endS
					line.lastWordStartS = tc.startS
				}
			}
		}
		if trimmed != "" || line.timed {
			lines = append(lines, line)
		}
		cur = lineAcc{}
	}

	for _, w := range words {
		if w.Word == "" {
			continue
		}
		hasTiming := w.EndS > w.StartS && w.StartS >= 0
		success := w.Success == nil || *w.Success

		// Split on '\n' in case a single token carries multiple lines or a
		// trailing newline separator.
		rem := w.Word
		for len(rem) > 0 {
			nl := strings.IndexByte(rem, '\n')
			var seg string
			hasNL := nl >= 0
			if hasNL {
				seg = rem[:nl]
				rem = rem[nl+1:]
			} else {
				seg = rem
				rem = ""
			}
			// Write segment bytes into fullText.
			segClean := strings.TrimRight(seg, "\r")
			segStart := full.Len()
			full.WriteString(seg)
			segEndClean := segStart + len(segClean)

			if len(segClean) > 0 {
				if !cur.started {
					cur.started = true
					cur.textStart = segStart
				}
				cur.textEnd = segEndClean
				if hasTiming {
					cur.timings = append(cur.timings, wordTimingCandidate{
						startS:  w.StartS,
						endS:    w.EndS,
						success: success,
					})
				}
			}
			if hasNL {
				full.WriteByte('\n')
				flushLine()
			}
		}
	}
	flushLine()

	return parsedAlignedLyrics{
		fullText: full.String(),
		lines:    lines,
	}
}

// snapInfillRegionToAlignedLines snaps [reqStartS, reqEndS] to whole aligned
// lyric line boundaries. It rejects selections that split a timed lyric line
// across a half-line boundary or whose snapped span is shorter than 3 seconds.
func snapInfillRegionToAlignedLines(words []studioAlignedWord, reqStartS, reqEndS float64) (infillRegionSnap, error) {
	if reqStartS < 0 || reqEndS <= reqStartS {
		return infillRegionSnap{}, fmt.Errorf("end_s must be greater than start_s")
	}
	parsed := parseAlignedLyricLines(words)

	firstIdx, lastIdx := -1, -1
	for i, line := range parsed.lines {
		if line.isSectionTag || !line.timed {
			continue
		}
		// Completely before or tiny tail bleed from the preceding line.
		if line.endS <= reqStartS+infillWordBoundaryEpsS ||
			(line.endS <= reqStartS+infillLineBoundaryTolS && line.startS < reqStartS-infillLineBoundaryTolS) {
			continue
		}
		// Completely after or tiny head bleed into the following line.
		if line.startS >= reqEndS-infillWordBoundaryEpsS ||
			(line.startS >= reqEndS-infillLineBoundaryTolS && line.endS > reqEndS+infillLineBoundaryTolS) {
			continue
		}

		// The line genuinely overlaps [reqStartS, reqEndS]. Verify neither edge
		// cuts through the middle of this lyric line.
		leftCut := reqStartS > line.startS+infillLineBoundaryTolS ||
			(line.timedWordCount > 1 && reqStartS >= line.firstWordEndS+infillWordBoundaryEpsS)
		rightCut := reqEndS < line.endS-infillLineBoundaryTolS ||
			(line.timedWordCount > 1 && reqEndS <= line.lastWordStartS-infillWordBoundaryEpsS)
		if leftCut || rightCut {
			return infillRegionSnap{}, fmt.Errorf(
				"infill range [%.2f, %.2f] splits lyric line %q [%.2f, %.2f]; align start_s and end_s to whole lyric lines",
				reqStartS, reqEndS, line.text, line.startS, line.endS,
			)
		}

		if firstIdx < 0 {
			firstIdx = i
		}
		lastIdx = i
	}

	if firstIdx >= 0 {
		snappedStart := roundSunoSeconds(parsed.lines[firstIdx].startS)
		snappedEnd := roundSunoSeconds(parsed.lines[lastIdx].endS)
		if snappedEnd-snappedStart < infillMinDurationS {
			return infillRegionSnap{}, fmt.Errorf(
				"snapped infill region [%.2f, %.2f] is %.2fs, which is shorter than the %.0fs minimum",
				snappedStart, snappedEnd, snappedEnd-snappedStart, infillMinDurationS,
			)
		}
		return infillRegionSnap{
			StartS:           snappedStart,
			EndS:             snappedEnd,
			HasLyrics:        true,
			FirstLineIdx:     firstIdx,
			LastLineIdx:      lastIdx,
			ReplaceStartByte: parsed.lines[firstIdx].textStart,
			ReplaceEndByte:   parsed.lines[lastIdx].textEnd,
			parsed:           parsed,
		}, nil
	}

	// Pure instrumental / gap section (no timed lyric lines overlapped).
	if reqEndS-reqStartS < infillMinDurationS {
		return infillRegionSnap{}, fmt.Errorf(
			"infill region [%.2f, %.2f] is %.2fs, which is shorter than the %.0fs minimum",
			reqStartS, reqEndS, reqEndS-reqStartS, infillMinDurationS,
		)
	}
	insertAt := len(parsed.fullText)
	for _, line := range parsed.lines {
		if line.timed && line.startS >= reqEndS-infillWordBoundaryEpsS {
			insertAt = line.textStart
			break
		}
	}
	return infillRegionSnap{
		StartS:           roundSunoSeconds(reqStartS),
		EndS:             roundSunoSeconds(reqEndS),
		HasLyrics:        false,
		FirstLineIdx:     -1,
		LastLineIdx:      -1,
		ReplaceStartByte: insertAt,
		ReplaceEndByte:   insertAt,
		parsed:           parsed,
	}, nil
}

// buildInfillPromptsFromSnap slices aligned lyrics to lines whose words are
// completely contained inside [ctxStart, ctxEnd] (preventing half-line window
// edges) and splices replacement lyrics at exact line byte offsets.
func buildInfillPromptsFromSnap(snap infillRegionSnap, ctxStart, ctxEnd float64, replacement string) infillPromptResult {
	parsed := snap.parsed
	if len(parsed.lines) == 0 || parsed.fullText == "" {
		r := strings.TrimSpace(replacement)
		return infillPromptResult{ContextPrompt: r, FullPrompt: r}
	}

	const eps = 1e-6
	winFirst, winLast := -1, -1
	for i, line := range parsed.lines {
		if !line.timed {
			continue
		}
		if line.startS >= ctxStart-eps && line.endS <= ctxEnd+eps {
			if winFirst < 0 {
				winFirst = i
			}
			winLast = i
		}
	}
	if snap.HasLyrics {
		if winFirst < 0 || snap.FirstLineIdx < winFirst {
			winFirst = snap.FirstLineIdx
		}
		if winLast < 0 || snap.LastLineIdx > winLast {
			winLast = snap.LastLineIdx
		}
	}

	// Include immediately preceding section tag line(s) (e.g. "[Chorus]") if
	// they are untimed or lie inside the context window.
	for winFirst > 0 {
		prev := parsed.lines[winFirst-1]
		if !prev.isSectionTag {
			break
		}
		if prev.timed && prev.startS < ctxStart-eps {
			break
		}
		winFirst--
	}

	rep := strings.TrimSpace(replacement)
	if snap.HasLyrics {
		origSection := strings.TrimSpace(parsed.fullText[snap.ReplaceStartByte:snap.ReplaceEndByte])
		midText := origSection
		if rep != "" {
			midText = rep
		}
		winStartByte := parsed.lines[winFirst].textStart
		winEndByte := parsed.lines[winLast].textEnd
		if winStartByte > snap.ReplaceStartByte {
			winStartByte = snap.ReplaceStartByte
		}
		if winEndByte < snap.ReplaceEndByte {
			winEndByte = snap.ReplaceEndByte
		}
		contextPrompt := strings.TrimSpace(
			parsed.fullText[winStartByte:snap.ReplaceStartByte] + midText + parsed.fullText[snap.ReplaceEndByte:winEndByte],
		)
		fullPrompt := strings.TrimSpace(
			parsed.fullText[:snap.ReplaceStartByte] + midText + parsed.fullText[snap.ReplaceEndByte:],
		)
		return infillPromptResult{
			ContextPrompt: contextPrompt,
			FullPrompt:    fullPrompt,
			OrigSection:   origSection,
		}
	}

	// Instrumental / gap region: insert replacement (if any) cleanly on its own line.
	insertAt := snap.ReplaceStartByte
	winStartByte := insertAt
	winEndByte := insertAt
	if winFirst >= 0 {
		winStartByte = parsed.lines[winFirst].textStart
		winEndByte = parsed.lines[winLast].textEnd
		if insertAt < winStartByte {
			winStartByte = insertAt
		}
		if insertAt > winEndByte {
			winEndByte = insertAt
		}
	}
	splice := func(before, mid, after string) string {
		if mid == "" {
			return strings.TrimSpace(before + after)
		}
		var b strings.Builder
		beforeTrim := strings.TrimRight(before, "\n")
		afterTrim := strings.TrimLeft(after, "\n")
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
	return infillPromptResult{
		ContextPrompt: splice(parsed.fullText[winStartByte:insertAt], rep, parsed.fullText[insertAt:winEndByte]),
		FullPrompt:    splice(parsed.fullText[:insertAt], rep, parsed.fullText[insertAt:]),
		OrigSection:   "",
	}
}
