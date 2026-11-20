package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
const oidcProviderTTL = 10 * time.Minute

type oidcProvider struct {
	client *http.Client

	mu     sync.Mutex
	cached map[string]cachedProvider
}

type cachedProvider struct {
	p       *oidc.Provider
	fetched time.Time
}

// NewOIDCProvider creates a biz.OIDCProvider backed by go-oidc.
func NewOIDCProvider() biz.OIDCProvider {
	return &oidcProvider{
		client: &http.Client{Timeout: 10 * time.Second},
		cached: map[string]cachedProvider{},
	}
}

// provider returns the provider for issuer, fetching discovery when the
// cache has none or an old one. go-oidc rejects a document whose issuer
// differs from the one asked for.
func (o *oidcProvider) provider(ctx context.Context, issuer string, fresh bool) (*oidc.Provider, error) {
	o.mu.Lock()
	c, ok := o.cached[issuer]
	o.mu.Unlock()
	if ok && !fresh && time.Since(c.fetched) < oidcProviderTTL {
		return c.p, nil
	}
	// The client travels in the context, also to later key fetches.
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.client), issuer)
	if err != nil {
		return nil, err
	}
	o.mu.Lock()
	o.cached[issuer] = cachedProvider{p: p, fetched: time.Now()}
	o.mu.Unlock()
	return p, nil
}

func (o *oidcProvider) Discover(ctx context.Context, issuer string) (*biz.OIDCDiscovery, error) {
	p, err := o.provider(ctx, issuer, true)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Issuer          string   `json:"issuer"`
		ScopesSupported []string `json:"scopes_supported"`
	}
	if err := p.Claims(&doc); err != nil {
		return nil, err
	}
	ep := p.Endpoint()
	if ep.AuthURL == "" || ep.TokenURL == "" {
		return nil, errors.New("discovery document lacks the authorization or token endpoint")
	}
	return &biz.OIDCDiscovery{
		Issuer:                doc.Issuer,
		AuthorizationEndpoint: ep.AuthURL,
		TokenEndpoint:         ep.TokenURL,
		ScopesSupported:       doc.ScopesSupported,
	}, nil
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
	p, err := o.provider(ctx, c.Issuer, false)
	if err != nil {
		return "", err
	}
	return o.config(p, c).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

func (o *oidcProvider) Exchange(ctx context.Context, c biz.OIDCClient, code, verifier string) (*biz.OIDCIdentity, error) {
	p, err := o.provider(ctx, c.Issuer, false)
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
