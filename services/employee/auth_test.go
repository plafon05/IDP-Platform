package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRejectsTrailingAndUnknownData(t *testing.T) {
	for _, body := range []string{`{"name":"ok"} trailing`, `{"unexpected":"value"}`, `{"name":"ok"} {}`} {
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		response := httptest.NewRecorder()
		var value struct {
			Name string `json:"name"`
		}
		if decode(response, request, &value) {
			t.Fatal("invalid input accepted")
		}
		if response.Code != 400 {
			t.Fatal("invalid status")
		}
	}
}
func TestConfiguredLifetimes(t *testing.T) {
	t.Setenv("ACCESS_TTL", "5m")
	config, err := localLifetimes()
	if err != nil || config.access.Minutes() != 5 {
		t.Fatal("configuration ignored")
	}
	t.Setenv("ACCESS_TTL", "invalid")
	if _, err = localLifetimes(); err == nil {
		t.Fatal("invalid configuration accepted")
	}
}
func TestTrustedCorrelation(t *testing.T) {
	t.Setenv("INTERNAL_SERVICE_TOKEN", "test-service-credential")
	expected := "01234567-89ab-4cde-8123-456789abcdef"
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Service-Token", "test-service-credential")
	req.Header.Set("X-Request-ID", expected)
	response := httptest.NewRecorder()
	correlation(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(response, req)
	if response.Header().Get("X-Request-ID") != expected {
		t.Fatal("correlation lost")
	}
}
