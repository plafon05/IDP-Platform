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
		if len(id) != 32 || id == first {
			t.Fatal("invalid request identifier")
		}
		first = id
	}
}
