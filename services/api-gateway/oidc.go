package main

import (
	"context"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type oidcVerifier struct {
	issuer, audience, jwksURL, clientID string
	client                              *http.Client
	mu                                  sync.Mutex
	keys                                map[string]*rsa.PublicKey
	fetched                             time.Time
}

func configuredOIDC(client *http.Client) (*oidcVerifier, error) {
	switch os.Getenv("AUTH_MODE") {
	case "", "LOCAL":
		return nil, nil
	case "OIDC":
	default:
		return nil, errors.New("invalid auth mode")
	}
	issuer, audience, jwks := os.Getenv("OIDC_ISSUER"), os.Getenv("OIDC_AUDIENCE"), os.Getenv("OIDC_JWKS_URL")
	for _, raw := range []string{issuer, jwks} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, errors.New("invalid OIDC URL")
		}
	}
	clientID := os.Getenv("OIDC_CLIENT_ID")
	if audience == "" || clientID == "" || audience == clientID || issuer == "idp-employee" {
		return nil, errors.New("invalid OIDC audience or client")
	}
	return &oidcVerifier{issuer: issuer, audience: audience, jwksURL: jwks, clientID: clientID, client: client}, nil
}

func (v *oidcVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, errors.New("missing kid")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	age := time.Since(v.fetched)
	if key := v.keys[kid]; key != nil && age < 5*time.Minute {
		return key, nil
	}
	if age >= 10*time.Second {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
		if err != nil {
			return nil, err
		}
		response, err := v.client.Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			return nil, errors.New("OIDC keys unavailable")
		}
		keys, err := decodeRSAKeys(response.Body, false)
		if err != nil {
			return nil, err
		}
		v.keys, v.fetched = keys, time.Now()
	}
	if key := v.keys[kid]; key != nil {
		return key, nil
	}
	return nil, errors.New("unknown OIDC key")
}

func (v *oidcVerifier) verify(ctx context.Context, raw string) (string, error) {
	t, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
		typ, _ := t.Header["typ"].(string)
		if typ != "at+jwt" && typ != "application/at+jwt" {
			return nil, errors.New("expected JWT access token")
		}
		kid, _ := t.Header["kid"].(string)
		return v.key(ctx, kid)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(v.issuer), jwt.WithAudience(v.audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil {
		return "", err
	}
	c := t.Claims.(jwt.MapClaims)
	subject, _ := c.GetSubject()
	issued, _ := c.GetIssuedAt()
	clientID, _ := c["client_id"].(string)
	jti, _ := c["jti"].(string)
	if subject == "" || len(subject) > 255 || issued == nil || clientID != v.clientID || jti == "" {
		return "", errors.New("missing access token claims")
	}
	return subject, nil
}
