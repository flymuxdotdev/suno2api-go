package mcpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// NewServer creates an MCP server instance registered with the configured toolset
// and starter prompt.
func NewServer(cfg Config, logger *slog.Logger) (*mcp.Server, error) {
	normalized, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}

	client := newUpstreamClient(normalized)
	srv := mcp.NewServer(
		&mcp.Implementation{
			Name:    "suno",
			Title:   "Suno",
			Version: normalized.Version,
		},
		&mcp.ServerOptions{
			Logger: logger,
		},
	)

	registerGatewayTools(srv, client)
	if normalized.Profile == ProfileDirect {
		registerDirectTools(srv, client)
	}
	registerPrompts(srv, normalized.Profile)

	return srv, nil
}

// NewHTTPHandler builds the complete HTTP handler serving Streamable HTTP MCP
// at cfg.Path and a health probe at /health.
func NewHTTPHandler(cfg Config, logger *slog.Logger) (http.Handler, error) {
	normalized, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}

	srv, err := NewServer(normalized, logger)
	if err != nil {
		return nil, err
	}

	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			Stateless:                    true,
			DisableLocalhostProtection:   normalized.DisableLocalhostProtection,
			PropagateRequestCancellation: true,
			Logger:                       logger,
		},
	)

	var endpoint http.Handler = mcpHandler
	if normalized.RequireAuthHeader {
		endpoint = requireBearerMiddleware(endpoint)
	}
	endpoint = corsMiddleware(normalized.CORSAllowedOrigins, endpoint)

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"profile": string(normalized.Profile),
			"version": normalized.Version,
		})
	})
	mux.Handle(normalized.Path, endpoint)
	return mux, nil
}

func requireBearerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := parseBearerHeader(r.Header.Get("Authorization")); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": err.Error(),
				"code":  "unauthorized",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func corsMiddleware(allowedOrigins string, next http.Handler) http.Handler {
	allowedOrigins = strings.TrimSpace(allowedOrigins)
	if allowedOrigins == "" {
		return next
	}
	var allowedList []string
	if allowedOrigins != "*" {
		for _, item := range strings.Split(allowedOrigins, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				allowedList = append(allowedList, trimmed)
			}
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowedOrigins != "*" {
			// The answer depends on Origin whether or not it matched, so a
			// cache must never hand one origin's answer to another.
			w.Header().Add("Vary", "Origin")
		}
		origin := r.Header.Get("Origin")
		if origin != "" {
			if allowedOrigins == "*" {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				for _, allowed := range allowedList {
					if origin == allowed {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						break
					}
				}
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Idempotency-Key, Mcp-Session-Id, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
