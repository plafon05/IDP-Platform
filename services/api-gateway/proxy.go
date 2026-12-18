package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func registerProxy(mux *http.ServeMux) error {
	data, err := os.ReadFile("/keys/gateway.pem")
	if err != nil {
		return err
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM(data)
	if err != nil {
		return err
	}
	proxy, err := employeeProxy(key)
	if err != nil {
		return err
	}
	mux.Handle("/api/", (&apiRateLimit{requests: 600, maxPeers: 16384}).wrap(proxy))
	mux.Handle("GET /.well-known/jwks.json", proxy)
	target, _ := url.Parse("http://web:80")
	web := httputil.NewSingleHostReverseProxy(target)
	mux.Handle("/", web)
	return nil
}
func employeeProxy(key *rsa.PrivateKey) (http.Handler, error) {
	target, err := url.Parse("http://employee:8080")
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	talentTarget, err := url.Parse("http://talent:8080")
	if err != nil {
		return nil, err
	}
	talentProxy := httputil.NewSingleHostReverseProxy(talentTarget)
	talentProxy.ModifyResponse = preserveCorrelation
	talentProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) { gatewayError(w, r, 503, "UNAVAILABLE") }
	developmentTarget, _ := url.Parse("http://development-plan:8080")
	developmentProxy := httputil.NewSingleHostReverseProxy(developmentTarget)
	developmentProxy.ModifyResponse = preserveCorrelation
	developmentProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) { gatewayError(w, r, 503, "UNAVAILABLE") }
	notificationTarget, _ := url.Parse("http://notification:8080")
	notificationProxy := httputil.NewSingleHostReverseProxy(notificationTarget)
	notificationProxy.ModifyResponse = preserveCorrelation
	notificationProxy.FlushInterval = -1
	notificationProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) { gatewayError(w, r, 503, "UNAVAILABLE") }
	analyticsTarget, _ := url.Parse("http://analytics:8080")
	analyticsProxy := httputil.NewSingleHostReverseProxy(analyticsTarget)
	analyticsProxy.ModifyResponse = preserveCorrelation
	analyticsProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, _ error) { gatewayError(w, r, 503, "UNAVAILABLE") }
	proxy.ModifyResponse = preserveCorrelation
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) { gatewayError(w, r, 503, "UNAVAILABLE") }
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	oidc, err := configuredOIDC(client)
	if err != nil {
		return nil, err
	}
	origin := os.Getenv("PUBLIC_ORIGIN")
	secret := os.Getenv("INTERNAL_SERVICE_TOKEN")
	public := map[string]bool{"/.well-known/jwks.json": true, "/api/v1/auth/config": true}
	for _, path := range []string{"login", "refresh", "logout", "activate", "reset", "forgot-password", "confirm-email"} {
		public["/api/v1/auth/"+path] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != "GET" && r.Method != "HEAD" {
			if r.Header.Get("Origin") != origin {
				gatewayError(w, r, 403, "ORIGIN_DENIED")
				return
			}
		}
		r.Header.Del("X-Actor-Assertion")
		r.Header.Del("X-Catalog-Assertion")
		r.Header.Del("X-Service-Token")
		r.Header.Del("X-Client-IP")
		r.Header.Set("X-Service-Token", secret)
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		r.Header.Set("X-Client-IP", ip)
		if !public[r.URL.Path] {
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			var contextBody []byte
			var externalSubject string
			if oidc != nil {
				var err error
				externalSubject, err = oidc.verify(r.Context(), token)
				if err != nil {
					gatewayError(w, r, 401, "UNAUTHORIZED")
					return
				}
				contextBody, err = json.Marshal(map[string]string{"issuer": oidc.issuer, "subject": externalSubject})
				if err != nil {
					gatewayError(w, r, 503, "UNAVAILABLE")
					return
				}
			} else {
				keyUnavailable := false
				_, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
					kid, _ := t.Header["kid"].(string)
					keys, err := fetchEmployeeKeys(r.Context(), client, secret, r.Header.Get("X-Request-ID"))
					if err != nil {
						keyUnavailable = true
						return nil, err
					}
					key, ok := keys[kid]
					if !ok {
						return nil, errors.New("unknown signing key")
					}
					return key, nil
				}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-employee"), jwt.WithAudience("idp-api"), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
				if err != nil {
					if keyUnavailable {
						gatewayError(w, r, 503, "UNAVAILABLE")
						return
					}
					gatewayError(w, r, 401, "UNAUTHORIZED")
					return
				}
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "POST", "http://employee:8080/internal/v1/auth/context", bytes.NewReader(contextBody))
			if err != nil {
				gatewayError(w, r, 503, "UNAVAILABLE")
				return
			}
			if oidc == nil {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			r.Header.Del("Authorization")
			req.Header.Set("X-Service-Token", secret)
			req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
			resp, err := client.Do(req)
			if err != nil {
				gatewayError(w, r, 503, "UNAVAILABLE")
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				if resp.StatusCode == 401 {
					gatewayError(w, r, 401, "UNAUTHORIZED")
				} else {
					gatewayError(w, r, 503, "UNAVAILABLE")
				}
				return
			}
			var actor map[string]any
			if err = json.NewDecoder(resp.Body).Decode(&actor); err != nil {
				gatewayError(w, r, 503, "UNAVAILABLE")
				return
			}
			audience := "employee"
			if strings.HasPrefix(r.URL.Path, "/api/v1/talent/") {
				audience = "talent"
			}
			if strings.HasPrefix(r.URL.Path, "/api/v1/development/") {
				audience = "development-plan"
			}
			if r.URL.Path == "/api/v1/notifications" || strings.HasPrefix(r.URL.Path, "/api/v1/notifications/") {
				audience = "notification"
			}
			if strings.HasPrefix(r.URL.Path, "/api/v1/analytics/") {
				audience = "analytics"
			}
			claims := jwt.MapClaims{"iss": "idp-gateway", "aud": audience, "sub": actor["account_id"], "sid": actor["session_id"], "employee_id": actor["employee_id"], "auth_revision": actor["auth_revision"], "roles": actor["roles"], "hr_department_id": actor["hr_department_id"], "request_id": r.Header.Get("X-Request-ID"), "iat": time.Now().Unix(), "exp": time.Now().Add(30 * time.Second).Unix()}
			if oidc != nil {
				claims["external_issuer"] = oidc.issuer
				claims["external_subject"] = externalSubject
			}
			assertion := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			signed, err := assertion.SignedString(key)
			if err != nil {
				gatewayError(w, r, 503, "UNAVAILABLE")
				return
			}
			r.Header.Set("X-Actor-Assertion", signed)
			if needsCatalogAssertion(r) {
				claims["aud"] = "development-plan"
				claims["scope"] = "catalog:read"
				catalog, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
				if err != nil {
					gatewayError(w, r, 503, "UNAVAILABLE")
					return
				}
				r.Header.Set("X-Catalog-Assertion", catalog)
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/development/") {
			r.Header.Set("X-Service-Token", os.Getenv("DEVELOPMENT_GATEWAY_TOKEN"))
			developmentProxy.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/talent/") {
			r.Header.Set("X-Service-Token", os.Getenv("TALENT_GATEWAY_TOKEN"))
			talentProxy.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/v1/notifications" || strings.HasPrefix(r.URL.Path, "/api/v1/notifications/") {
			notificationProxy.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/analytics/") {
			analyticsProxy.ServeHTTP(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	}), nil
}

func needsCatalogAssertion(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	path := r.URL.Path
	if path == "/api/v1/talent/program-catalog" {
		return true
	}
	personPath, ok := strings.CutPrefix(path, "/api/v1/talent/people/")
	if !ok {
		return false
	}
	person, action, _ := strings.Cut(personPath, "/")
	return person != "" && action == "recommendations"
}

func gatewayError(w http.ResponseWriter, r *http.Request, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": fmt.Sprintf("Request failed (%d)", status), "correlation_id": r.Header.Get("X-Request-ID")})
}

func preserveCorrelation(response *http.Response) error {
	expected := response.Request.Header.Get("X-Request-ID")
	if expected == "" || response.Header.Get("X-Request-ID") != expected {
		return errors.New("upstream correlation mismatch")
	}
	// The outer gateway middleware already owns the response header.
	response.Header.Del("X-Request-ID")
	return nil
}

func fetchEmployeeKeys(ctx context.Context, client *http.Client, secret, cid string) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://employee:8080/.well-known/jwks.json", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", secret)
	req.Header.Set("X-Request-ID", cid)
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("key source unavailable")
	}
	return decodeRSAKeys(response.Body, true)
}

func decodeRSAKeys(body io.Reader, strict bool) (map[string]*rsa.PublicKey, error) {
	var document struct {
		Keys []struct {
			Kty string
			Alg string
			Use string
			Kid string
			N   string
			E   string
		}
	}
	if err := json.NewDecoder(io.LimitReader(body, 65536)).Decode(&document); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, key := range document.Keys {
		if key.Kty != "RSA" || key.Alg != "RS256" && (strict || key.Alg != "") || key.Use != "sig" && (strict || key.Use != "") || key.Kid == "" {
			if !strict {
				continue
			}
			return nil, errors.New("invalid key set")
		}
		modulus, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			return nil, err
		}
		exponent, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil || len(exponent) > 4 {
			return nil, errors.New("invalid exponent")
		}
		e := new(big.Int).SetBytes(exponent).Int64()
		n := new(big.Int).SetBytes(modulus)
		if n.BitLen() < 2048 || n.BitLen() > 8192 || e < 3 || e > 2147483647 {
			return nil, errors.New("invalid RSA key")
		}
		if keys[key.Kid] != nil {
			return nil, errors.New("duplicate kid")
		}
		keys[key.Kid] = &rsa.PublicKey{N: n, E: int(e)}
	}
	if len(keys) == 0 {
		return nil, errors.New("empty key set")
	}
	return keys, nil
}
