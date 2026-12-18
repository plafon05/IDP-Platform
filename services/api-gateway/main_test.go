package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCorrelationReplacesClientIdentity(t *testing.T) {
	handler := correlation(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Request-ID") == "client-controlled" {
			t.Fatal("client identifier trusted")
		}
		if r.Header.Get("X-Request-ID") != w.Header().Get("X-Request-ID") {
			t.Fatal("correlation mismatch")
		}
	}))
	first := ""
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Request-ID", "client-controlled")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		id := response.Header().Get("X-Request-ID")
		if len(id) != 36 || id == first {
			t.Fatal("invalid request identifier")
		}
		first = id
	}
}

func TestCatalogDelegationRoutes(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{"GET", "/api/v1/talent/program-catalog", true},
		{"GET", "/api/v1/talent/people/employee-id/recommendations", true},
		{"POST", "/api/v1/talent/program-catalog", false},
		{"GET", "/api/v1/talent/people/employee-id", false},
		{"GET", "/api/v1/talent/people/employee-id/recommendations/other", false},
		{"GET", "/internal/v1/program-catalog", false},
	} {
		if got := needsCatalogAssertion(httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
			t.Errorf("%s %s: catalog delegation = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
