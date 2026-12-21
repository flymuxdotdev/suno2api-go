package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

type skipCaseErr string

func (e skipCaseErr) Error() string { return string(e) }
func errSkipCase(reason string) error {
	return skipCaseErr(reason)
}

type probeCase struct {
	Suite    string
	Name     string
	Endpoint string
	Run      func(ctx context.Context, c *probeClient) (detail string, err error)
}

type probeState struct {
	model                 string
	voiceModelName        string
	taskTimeout           time.Duration
	vocalClipID           string
	secondClipID          string
	instrumentalClipID    string
	uploadedClipID        string
	uploadedMIDIID        string
	extendedClipID        string
	externalClipID        string
	voiceClipID           string
	voiceID               string
	voiceEnroll           bool
	voiceSamplePath       string
	voiceVerificationPath string
	voicePhraseID         string
	voiceLang             string
	fileURL               string
	sunoAPIClipID         string
	sunoAPITaskID         string
	adminToken            string
	adminAccountID        string
	adminGroupID          string
}

func (s *probeState) primaryClipID() string {
	if s.vocalClipID != "" {
		return s.vocalClipID
	}
	if s.secondClipID != "" {
		return s.secondClipID
	}
	return s.instrumentalClipID
}

func (s *probeState) secondaryClipID() string {
	if s.secondClipID != "" && s.secondClipID != s.primaryClipID() {
		return s.secondClipID
	}
	if s.instrumentalClipID != "" && s.instrumentalClipID != s.primaryClipID() {
		return s.instrumentalClipID
	}
	return ""
}

func (s *probeState) voiceModel() string {
	if s.voiceModelName != "" {
		return s.voiceModelName
	}
	return s.model
}

func main() {
	var (
		baseURL           = flag.String("base-url", envOr("SUNO2API_BASE_URL", "http://127.0.0.1:8000"), "Gateway base URL")
		apiKey            = flag.String("api-key", os.Getenv("SUNO2API_API_KEY"), "Client Bearer API key (or SUNO2API_API_KEY)")
		suiteFlag         = flag.String("suite", "free", "Comma-separated suites: free, core, derivatives, voice, sunoapi, all (plus explicit opt-in: admin)")
		onlyFlag          = flag.String("only", "", "Comma-separated case names to run (overrides suite filtering)")
		skipFlag          = flag.String("skip", "", "Comma-separated case names to skip")
		modelFlag         = flag.String("model", "", "Optional model label for generation routes (e.g. v6, v6.1, v6.1-wild, v6-mini, v6-wild)")
		voiceModelFlag    = flag.String("voice-model", "", "Optional model label for voice routes (defaults to --model or server default)")
		clipID            = flag.String("clip-id", "", "Existing completed clip ID (reused by free read-only & derivatives)")
		clipID2           = flag.String("clip-id-2", "", "Optional second completed clip ID (for mashup)")
		externalClipID    = flag.String("external-clip-id", "", "Optional external/migrated clip ID not in local DB (enables external waveform/download/stems/midi/voice probes)")
		voiceID           = flag.String("voice-id", "", "Existing ready voice ID for voice suite")
		voiceEnroll       = flag.Bool("voice-enroll", false, "Enable 2-step voice enrolment probe (GET /v0/voices/phrase + optional POST /v0/voices)")
		voiceSample       = flag.String("voice-sample", "", "Path to source vocal audio (>= 10s) for POST /v0/voices when --voice-enroll is set")
		voiceVerification = flag.String("voice-verification", "", "Path to spoken phrase verification audio for POST /v0/voices when --voice-enroll is set")
		voicePhraseID     = flag.String("voice-phrase-id", "", "Optional pre-fetched phrase_id for POST /v0/voices (skips GET /v0/voices/phrase)")
		voiceLang         = flag.String("voice-lang", "en", "Language code for GET /v0/voices/phrase (e.g. en, zh)")
		fileURL           = flag.String("file-url", os.Getenv("SUNO2API_PROBE_FILE_URL"), "Public http(s) link for POST /v0/files file_url (or SUNO2API_PROBE_FILE_URL); the case is skipped without one")
		adminToken        = flag.String("admin-token", os.Getenv("SUNO2API_ADMIN_TOKEN"), "Personal admin Bearer key (sk-admin-...) for explicit --suite=admin probes (or SUNO2API_ADMIN_TOKEN)")
		adminAccountID    = flag.String("admin-account-id", "", "Optional Suno account UUID for safe write+restore tier probe in --suite=admin (read-only if omitted)")
		adminGroupID      = flag.String("admin-group-id", "", "Optional Suno group UUID for safe write+restore allowed_tiers probe in --suite=admin (read-only if omitted)")
		taskTimeout       = flag.Duration("timeout", 180*time.Second, "Per-task async polling timeout")
		httpTimeout       = flag.Duration("http-timeout", 60*time.Second, "Per-HTTP request timeout")
		reportJSON        = flag.String("report-json", "", "Optional path to write JSON probe report")
		reportMD          = flag.String("report-md", "", "Optional path to write Markdown probe report")
		listCases         = flag.Bool("list", false, "List all available probe cases and exit")
	)
	flag.Parse()

	st := &probeState{
		model:                 strings.TrimSpace(*modelFlag),
		voiceModelName:        strings.TrimSpace(*voiceModelFlag),
		taskTimeout:           *taskTimeout,
		vocalClipID:           strings.TrimSpace(*clipID),
		secondClipID:          strings.TrimSpace(*clipID2),
		externalClipID:        strings.TrimSpace(*externalClipID),
		voiceID:               strings.TrimSpace(*voiceID),
		voiceEnroll:           *voiceEnroll,
		voiceSamplePath:       strings.TrimSpace(*voiceSample),
		voiceVerificationPath: strings.TrimSpace(*voiceVerification),
		voicePhraseID:         strings.TrimSpace(*voicePhraseID),
		voiceLang:             strings.TrimSpace(*voiceLang),
		fileURL:               strings.TrimSpace(*fileURL),
		adminToken:            strings.TrimSpace(*adminToken),
		adminAccountID:        strings.TrimSpace(*adminAccountID),
		adminGroupID:          strings.TrimSpace(*adminGroupID),
	}

	// Build cases in DAG order so core's generated clips flow cleanly into
	// free read-only checks, derivatives, and voice suites.
	var allCases []probeCase
	allCases = append(allCases, buildFreeStaticCases(st)...)
	allCases = append(allCases, buildCoreCases(st)...)
	allCases = append(allCases, buildFreeReadOnlyCases(st)...)
	allCases = append(allCases, buildDerivativeCases(st)...)
	allCases = append(allCases, buildVoiceCases(st)...)
	allCases = append(allCases, buildSunoAPICases(st)...)
	allCases = append(allCases, buildAdminCases(st)...)

	if *listCases {
		for _, tc := range allCases {
			fmt.Printf("%-12s %-30s %s\n", tc.Suite, tc.Name, tc.Endpoint)
		}
		return
	}

	selectedSuites := parseCSVSet(*suiteFlag)
	if selectedSuites["all"] {
		selectedSuites["free"] = true
		selectedSuites["core"] = true
		selectedSuites["derivatives"] = true
		selectedSuites["voice"] = true
		selectedSuites["sunoapi"] = true
	}
	onlySet := parseCSVSet(*onlyFlag)
	skipSet := parseCSVSet(*skipFlag)

	var runList []probeCase
	needsV0Key := false
	for _, tc := range allCases {
		if skipSet[tc.Name] {
			continue
		}
		if len(onlySet) > 0 {
			if !onlySet[tc.Name] {
				continue
			}
		} else if !selectedSuites[tc.Suite] {
			continue
		}
		if tc.Suite != "admin" {
			needsV0Key = true
		}
		runList = append(runList, tc)
	}
	if len(runList) == 0 {
		fmt.Fprintln(os.Stderr, "error: no test cases selected")
		os.Exit(2)
	}
	if needsV0Key && strings.TrimSpace(*apiKey) == "" {
		fmt.Fprintln(os.Stderr, "error: --api-key or SUNO2API_API_KEY is required")
		os.Exit(2)
	}

	suitesList := make([]string, 0, len(selectedSuites))
	for k := range selectedSuites {
		if k != "all" {
			suitesList = append(suitesList, k)
		}
	}
	slices.Sort(suitesList)

	fmt.Printf("Suno2API /v0/ Probe -> %s | suites=%s | cases=%d | model=%q\n",
		*baseURL, strings.Join(suitesList, ","), len(runList), st.model)
	fmt.Println(strings.Repeat("-", 110))

	client := newProbeClient(*baseURL, *apiKey, *httpTimeout)
	rep := &probeReport{
		StartedAt: time.Now().UTC(),
		BaseURL:   *baseURL,
		Suites:    suitesList,
		Model:     st.model,
	}

	ctx := context.Background()
	for _, tc := range runList {
		start := time.Now()
		detail, err := tc.Run(ctx, client)
		dur := time.Since(start).Milliseconds()

		res := caseResult{
			Suite:      tc.Suite,
			Name:       tc.Name,
			Endpoint:   tc.Endpoint,
			DurationMs: dur,
			Detail:     detail,
		}
		var skipErr skipCaseErr
		switch {
		case err == nil:
			res.Status = statusPass
		case errors.As(err, &skipErr):
			res.Status = statusSkip
			res.Detail = skipErr.Error()
		default:
			res.Status = statusFail
			res.Error = err.Error()
		}
		rep.add(res)
		printLiveResult(res)
	}

	rep.FinishedAt = time.Now().UTC()
	printSummary(rep)

	if *reportJSON != "" {
		if err := writeJSONReport(*reportJSON, rep); err != nil {
			fmt.Fprintf(os.Stderr, "write json report: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("JSON report written to %s\n", *reportJSON)
	}
	if *reportMD != "" {
		if err := writeMarkdownReport(*reportMD, rep); err != nil {
			fmt.Fprintf(os.Stderr, "write markdown report: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Markdown report written to %s\n", *reportMD)
	}
	if rep.Failed > 0 {
		os.Exit(1)
	}
}

func parseCSVSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out[p] = true
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
