package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestOIDCAccessToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Service-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credentials sent to IAM")
		}
		encode := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "iam-key",
			"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	defer keys.Close()
	verifier := oidcVerifier{issuer: keys.URL, audience: "test-api", clientID: "test-spa", jwksURL: keys.URL, client: keys.Client()}
	for _, tt := range []struct {
		name, typ, kid string
		change         func(jwt.MapClaims)
		valid          bool
	}{
		{"access", "at+jwt", "iam-key", nil, true},
		{"id_token", "JWT", "iam-key", nil, false},
		{"unknown_key", "at+jwt", "other", nil, false},
		{"wrong_audience", "at+jwt", "iam-key", func(c jwt.MapClaims) { c["aud"] = "test-spa" }, false},
		{"wrong_issuer", "at+jwt", "iam-key", func(c jwt.MapClaims) { c["iss"] = "https://other.example" }, false},
		{"wrong_client", "at+jwt", "iam-key", func(c jwt.MapClaims) { c["client_id"] = "other" }, false},
		{"expired", "at+jwt", "iam-key", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }, false},
		{"future", "at+jwt", "iam-key", func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Minute).Unix() }, false},
		{"missing_subject", "at+jwt", "iam-key", func(c jwt.MapClaims) { delete(c, "sub") }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims := jwt.MapClaims{"iss": keys.URL, "aud": "test-api", "sub": "subject-1", "client_id": "test-spa",
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "jti": "fixture-token"}
			if tt.change != nil {
				tt.change(claims)
			}
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			token.Header["typ"], token.Header["kid"] = tt.typ, tt.kid
			raw, err := token.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := verifier.verify(t.Context(), raw)
			if tt.valid && (err != nil || subject != "subject-1") || !tt.valid && err == nil {
				t.Fatalf("subject %q, error %v", subject, err)
			}
		})
	}
}
