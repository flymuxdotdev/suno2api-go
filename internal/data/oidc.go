package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Discovery documents are cached per replica for a while: a stale copy is
// harmless (keys are refetched on an unknown kid anyway) and a changed
// issuer is a different cache entry.
const (
	oidcProviderTTL        = 10 * time.Minute
	maxCachedOIDCProviders = 16
)

type oidcProvider struct {
	client            *http.Client
	allowLoopbackHTTP bool

	mu     sync.Mutex
	cached map[string]cachedProvider
}

type cachedProvider struct {
	p       *oidc.Provider
	fetched time.Time
}

// OIDCProviderOption customizes NewOIDCProvider (for tests running a local IdP).
type OIDCProviderOption func(*oidcProvider)

// WithOIDCHTTPClient overrides the HTTP client used by the OIDC provider while
// still enforcing no-redirect behavior.
func WithOIDCHTTPClient(c *http.Client) OIDCProviderOption {
	return func(o *oidcProvider) {
		if c != nil {
			cp := *c
			cp.CheckRedirect = noRedirects
			o.client = &cp
		}
	}
}

// WithOIDCAllowLoopbackHTTP permits http:// endpoints on loopback hosts for
// local end-to-end tests. Non-HTTP(S) schemes remain forbidden.
func WithOIDCAllowLoopbackHTTP() OIDCProviderOption {
	return func(o *oidcProvider) {
		o.allowLoopbackHTTP = true
	}
}

func noRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func newHardenedOIDCHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		// Never a proxy: the dial check would then only see the proxy, so a
		// private one would break sign-in and a public one would skip it.
		Proxy:                 nil,
		DialContext:           safePublicDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     transport,
		CheckRedirect: noRedirects,
	}
}

// NewOIDCProvider creates a biz.OIDCProvider backed by go-oidc with SSRF
// protections, disabled redirects, endpoint scheme validation, and bounded
// provider caching.
func NewOIDCProvider(opts ...OIDCProviderOption) biz.OIDCProvider {
	o := &oidcProvider{
		client: newHardenedOIDCHTTPClient(),
		cached: map[string]cachedProvider{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	return o
}

// validateOIDCEndpoint checks that a discovered OIDC endpoint URL uses https
// (never javascript:/data:/file:). Loopback http:// is permitted only when
// allowLoopbackHTTP is enabled for tests.
func (o *oidcProvider) validateOIDCEndpoint(name, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("discovery document lacks %s", name)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("discovery %s is not a valid URL", name)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if o.allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("discovery %s has disallowed scheme %q", name, u.Scheme)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
		return true
	}
	return false
}

func (o *oidcProvider) validateProviderEndpoints(p *oidc.Provider) (*biz.OIDCDiscovery, error) {
	var doc struct {
		Issuer          string   `json:"issuer"`
		JWKSURI         string   `json:"jwks_uri"`
		ScopesSupported []string `json:"scopes_supported"`
	}
	if err := p.Claims(&doc); err != nil {
		return nil, err
	}
	ep := p.Endpoint()
	if err := o.validateOIDCEndpoint("authorization_endpoint", ep.AuthURL); err != nil {
		return nil, err
	}
	if err := o.validateOIDCEndpoint("token_endpoint", ep.TokenURL); err != nil {
		return nil, err
	}
	if err := o.validateOIDCEndpoint("jwks_uri", doc.JWKSURI); err != nil {
		return nil, err
	}
	return &biz.OIDCDiscovery{
		Issuer:                doc.Issuer,
		AuthorizationEndpoint: ep.AuthURL,
		TokenEndpoint:         ep.TokenURL,
		ScopesSupported:       doc.ScopesSupported,
	}, nil
}

// provider returns the cached provider for issuer, fetching discovery on miss
// or expiry and storing it in the bounded cache.
func (o *oidcProvider) provider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	now := time.Now()
	o.mu.Lock()
	c, ok := o.cached[issuer]
	o.mu.Unlock()
	if ok && now.Sub(c.fetched) < oidcProviderTTL {
		return c.p, nil
	}
	// The client travels in the context, also to later key fetches.
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.client), issuer)
	if err != nil {
		return nil, err
	}
	if _, err := o.validateProviderEndpoints(p); err != nil {
		return nil, err
	}
	o.storeCached(issuer, p, time.Now())
	return p, nil
}

func (o *oidcProvider) storeCached(issuer string, p *oidc.Provider, now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.cached[issuer]; !exists && len(o.cached) >= maxCachedOIDCProviders {
		// Evict expired entries first.
		for k, v := range o.cached {
			if now.Sub(v.fetched) >= oidcProviderTTL {
				delete(o.cached, k)
			}
		}
		// If still at capacity, evict the oldest entry.
		if len(o.cached) >= maxCachedOIDCProviders {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range o.cached {
				if oldestKey == "" || v.fetched.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.fetched
				}
			}
			if oldestKey != "" {
				delete(o.cached, oldestKey)
			}
		}
	}
	o.cached[issuer] = cachedProvider{p: p, fetched: now}
}

// Discover fetches and validates the discovery document without writing to the
// provider cache (so admin TestOIDC probes cannot pollute or evict cached entries).
func (o *oidcProvider) Discover(ctx context.Context, issuer string) (*biz.OIDCDiscovery, error) {
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.client), issuer)
	if err != nil {
		return nil, err
	}
	return o.validateProviderEndpoints(p)
}

func (o *oidcProvider) config(p *oidc.Provider, c biz.OIDCClient) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  c.RedirectURL,
		Scopes:       c.Scopes,
	}
}

func (o *oidcProvider) AuthCodeURL(ctx context.Context, c biz.OIDCClient, state, nonce, verifier string) (string, error) {
	p, err := o.provider(ctx, c.Issuer)
	if err != nil {
		return "", err
	}
	return o.config(p, c).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

func (o *oidcProvider) Exchange(ctx context.Context, c biz.OIDCClient, code, verifier string) (*biz.OIDCIdentity, error) {
	p, err := o.provider(ctx, c.Issuer)
	if err != nil {
		return nil, err
	}
	ctx = oidc.ClientContext(ctx, o.client)
	tok, err := o.config(p, c).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, errors.New("token response has no id_token")
	}
	// Checks signature (the provider's advertised asymmetric algorithms
	// only; never "none" or HMAC), issuer, audience and expiry.
	idt, err := p.Verifier(&oidc.Config{ClientID: c.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("id token: %w", err)
	}
	var claims struct {
		Email             string          `json:"email"`
		EmailVerified     json.RawMessage `json:"email_verified"`
		Name              string          `json:"name"`
		PreferredUsername string          `json:"preferred_username"`
	}
	if err := idt.Claims(&claims); err != nil {
		return nil, fmt.Errorf("id token claims: %w", err)
	}
	name := claims.Name
	if name == "" {
		name = claims.PreferredUsername
	}
	return &biz.OIDCIdentity{
		Subject:       idt.Subject,
		Nonce:         idt.Nonce,
		Email:         claims.Email,
		EmailVerified: truthy(claims.EmailVerified),
		Name:          name,
	}, nil
}

// truthy reads email_verified, which some providers send as a string.
func truthy(raw json.RawMessage) bool {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	return strings.EqualFold(s, "true")
}
