package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAPIRateLimitUsesPeerAcrossRequests(t *testing.T) {
	handler := (&apiRateLimit{requests: 1, maxPeers: 2}).wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(addr, forwarded, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = addr
		r.Header.Set("X-Forwarded-For", forwarded)
		r.Header.Set("X-Client-IP", forwarded)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if got := request("192.0.2.1:10000", "192.0.2.3", "/api/v1/auth/config"); got.Code != http.StatusNoContent {
		t.Fatalf("first request: %d", got.Code)
	}
	if got := request("192.0.2.1:10001", "192.0.2.4", "/api/v1/talent/people"); got.Code != http.StatusTooManyRequests || got.Header().Get("Retry-After") == "" {
		t.Fatalf("repeat request: %d, retry: %q", got.Code, got.Header().Get("Retry-After"))
	}
	if got := request("192.0.2.2:10000", "192.0.2.3", "/api/v1/auth/config"); got.Code != http.StatusNoContent {
		t.Fatalf("independent peer: %d", got.Code)
	}
}

func TestAPIRateLimitBoundsPeersAndResets(t *testing.T) {
	l := apiRateLimit{requests: 2, maxPeers: 1}
	now := time.Now()
	if delay := l.retryAfter(now, "first"); delay != 0 {
		t.Fatalf("first request: %s", delay)
	}
	if delay := l.retryAfter(now.Add(time.Second), "second"); delay != 59*time.Second {
		t.Fatalf("peer capacity: %s", delay)
	}
	if delay := l.retryAfter(now.Add(time.Minute), "second"); delay != 0 {
		t.Fatalf("window reset: %s", delay)
	}
}
