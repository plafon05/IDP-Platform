package main

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestCatalogAssertionCannotBeReusedAcrossScopes(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	a := app{gatewayKey: &key.PublicKey}
	for _, tc := range []struct{ requiredScope, audience, scope string }{
		{"catalog:read", "talent", "catalog:read"},
		{"catalog:read", "development-plan", ""},
		{"", "development-plan", "catalog:read"},
	} {
		claims := jwt.MapClaims{
			"iss": "idp-gateway", "aud": tc.audience, "exp": time.Now().Add(time.Minute).Unix(),
			"request_id": "matched-request", "scope": tc.scope,
		}
		assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("TEST_SERVICE_CREDENTIAL", "service-token")
		r := httptest.NewRequest(http.MethodGet, "/internal/v1/program-catalog", nil)
		r.Header.Set("X-Service-Token", "service-token")
		r.Header.Set("X-Actor-Assertion", assertion)
		r.Header.Set("X-Request-ID", "matched-request")
		if _, err := a.scopeWithCredential(r, "TEST_SERVICE_CREDENTIAL", tc.requiredScope); !errors.Is(err, errAuth) {
			t.Fatalf("scope %q, audience %q, target %q: want authentication failure, got %v", tc.scope, tc.audience, tc.requiredScope, err)
		}
	}
}
