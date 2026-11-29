package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

type caseStatus string

const (
	statusPass caseStatus = "PASS"
	statusFail caseStatus = "FAIL"
	statusSkip caseStatus = "SKIP"
)

type caseResult struct {
	Suite      string     `json:"suite"`
	Name       string     `json:"name"`
	Endpoint   string     `json:"endpoint"`
	Status     caseStatus `json:"status"`
	DurationMs int64      `json:"duration_ms"`
	Detail     string     `json:"detail,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type probeReport struct {
	StartedAt  time.Time    `json:"started_at"`
	FinishedAt time.Time    `json:"finished_at"`
	BaseURL    string       `json:"base_url"`
	Suites     []string     `json:"suites"`
	Model      string       `json:"model,omitempty"`
	Passed     int          `json:"passed"`
	Failed     int          `json:"failed"`
	Skipped    int          `json:"skipped"`
	Results    []caseResult `json:"results"`
}

func (r *probeReport) add(res caseResult) {
	r.Results = append(r.Results, res)
	switch res.Status {
	case statusPass:
		r.Passed++
	case statusFail:
		r.Failed++
	case statusSkip:
		r.Skipped++
	}
}

func printLiveResult(res caseResult) {
	icon := "PASS"
	switch res.Status {
	case statusPass:
		icon = "\033[32mPASS\033[0m"
	case statusFail:
		icon = "\033[31mFAIL\033[0m"
	case statusSkip:
		icon = "\033[33mSKIP\033[0m"
	}
	note := res.Detail
	if res.Error != "" {
		note = res.Error
	}
	fmt.Printf("[%s] %-11s %-28s %-36s %6dms  %s\n",
		icon, res.Suite, res.Name, res.Endpoint, res.DurationMs, note)
}

func printSummary(rep *probeReport) {
	fmt.Println(strings.Repeat("-", 110))
	fmt.Printf("Total: %d  |  PASS: %d  |  FAIL: %d  |  SKIP: %d  |  Elapsed: %s\n",
		len(rep.Results), rep.Passed, rep.Failed, rep.Skipped, rep.FinishedAt.Sub(rep.StartedAt).Round(time.Millisecond))
}

func writeJSONReport(path string, rep *probeReport) error {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func writeMarkdownReport(path string, rep *probeReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Suno2API `/v0/` Probe Report\n\n")
	fmt.Fprintf(&b, "- **Base URL**: `%s`\n", rep.BaseURL)
	fmt.Fprintf(&b, "- **Suites**: `%s`\n", strings.Join(rep.Suites, ","))
	if rep.Model != "" {
		fmt.Fprintf(&b, "- **Model**: `%s`\n", rep.Model)
	}
	fmt.Fprintf(&b, "- **Started**: %s\n", rep.StartedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Duration**: %s\n", rep.FinishedAt.Sub(rep.StartedAt).Round(time.Millisecond))
	fmt.Fprintf(&b, "- **Summary**: **%d PASS** / **%d FAIL** / **%d SKIP**\n\n", rep.Passed, rep.Failed, rep.Skipped)
	b.WriteString("| Status | Suite | Case | Endpoint | Duration | Detail / Error |\n")
	b.WriteString("|---|---|---|---|---:|---|\n")
	for _, r := range rep.Results {
		note := r.Detail
		if r.Error != "" {
			note = "**ERROR**: " + r.Error
		}
		note = strings.ReplaceAll(note, "|", "\\|")
		note = strings.ReplaceAll(note, "\n", " ")
		fmt.Fprintf(&b, "| %s | `%s` | `%s` | `%s` | %dms | %s |\n",
			r.Status, r.Suite, r.Name, r.Endpoint, r.DurationMs, note)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
