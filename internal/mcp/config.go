package mcpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Profile controls which Suno /v0/ toolset the MCP server exposes.
type Profile string

const (
	// ProfileGateway exposes the 18 tools supported identically by both
	// Flymux (plugins/new-api/plugin.js) and direct suno2api-go.
	ProfileGateway Profile = "gateway"
	// ProfileDirect adds the 12 direct-only suno2api-go tools (live clip/voice
	// reads, analysis, alignment, waveform, files, uploads and voice creation).
	ProfileDirect Profile = "direct"
)

const (
	DefaultAddr           = ":8090"
	DefaultPath           = "/mcp"
	DefaultUpstreamURL    = "http://127.0.0.1:8000"
	DefaultRequestTimeout = 60 * time.Second
	DefaultWaitTimeout    = 50 * time.Second
	DefaultPollInterval   = 3 * time.Second

	healthPath = "/health"
)

// Config holds runtime settings for the stateless Streamable HTTP MCP server.
type Config struct {
	Addr                       string
	Path                       string
	UpstreamURL                string
	Profile                    Profile
	RequestTimeout             time.Duration
	WaitTimeout                time.Duration
	PollInterval               time.Duration
	CORSAllowedOrigins         string
	DisableLocalhostProtection bool
	RequireAuthHeader          bool
	Version                    string
	// HTTPClient optionally overrides the outbound client used to call upstream /v0/.
	HTTPClient *http.Client
}

// DefaultConfig returns production-safe defaults for the MCP HTTP server.
func DefaultConfig() Config {
	return Config{
		Addr:                       DefaultAddr,
		Path:                       DefaultPath,
		UpstreamURL:                DefaultUpstreamURL,
		Profile:                    ProfileGateway,
		RequestTimeout:             DefaultRequestTimeout,
		WaitTimeout:                DefaultWaitTimeout,
		PollInterval:               DefaultPollInterval,
		CORSAllowedOrigins:         "*",
		DisableLocalhostProtection: true,
		RequireAuthHeader:          false,
		Version:                    "dev",
	}
}

// Normalize fills empty fields with defaults and validates the configuration.
func (c Config) Normalize() (Config, error) {
	if strings.TrimSpace(c.Addr) == "" {
		c.Addr = DefaultAddr
	}
	c.Path = strings.TrimSpace(c.Path)
	if c.Path == "" {
		c.Path = DefaultPath
	}
	if !strings.HasPrefix(c.Path, "/") {
		return c, fmt.Errorf("mcp path must start with '/': %q", c.Path)
	}
	if len(c.Path) > 1 {
		c.Path = strings.TrimRight(c.Path, "/")
		if c.Path == "" {
			c.Path = "/"
		}
	}
	if c.Path == healthPath {
		return c, fmt.Errorf("mcp path %q is reserved for the health check", c.Path)
	}

	c.UpstreamURL = strings.TrimRight(strings.TrimSpace(c.UpstreamURL), "/")
	if c.UpstreamURL == "" {
		c.UpstreamURL = DefaultUpstreamURL
	}
	parsed, err := url.Parse(c.UpstreamURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return c, fmt.Errorf("upstream URL must be an absolute http(s) URL: %q", c.UpstreamURL)
	}
	// Request paths are appended to the base URL as text, so it may carry
	// neither a query nor a fragment.
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.ContainsAny(c.UpstreamURL, "?#") {
		return c, fmt.Errorf("upstream URL must not contain a query or fragment: %q", c.UpstreamURL)
	}

	if c.Profile == "" {
		c.Profile = ProfileGateway
	}
	switch c.Profile {
	case ProfileGateway, ProfileDirect:
	default:
		return c, fmt.Errorf("unsupported profile %q: must be %q or %q", c.Profile, ProfileGateway, ProfileDirect)
	}

	if c.RequestTimeout <= 0 {
		c.RequestTimeout = DefaultRequestTimeout
	}
	if c.WaitTimeout <= 0 {
		c.WaitTimeout = DefaultWaitTimeout
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if strings.TrimSpace(c.Version) == "" {
		c.Version = "dev"
	}
	return c, nil
}
