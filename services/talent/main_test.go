package main

import (
	"context"
	"errors"
	"github.com/segmentio/kafka-go"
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

// Historical bootstrap messages used a 32-character hex request ID. They must
// remain invalid under the UUID contract, even during local recovery.
func TestLegacyEnvelopeRejectedBeforeDatabase(t *testing.T) {
	body := []byte(`{"event_id":"11111111-1111-4111-8111-111111111111","event_type":"employee.hired.v1","aggregate_id":"22222222-2222-4222-8222-222222222222","aggregate_version":1,"schema_version":1,"occurred_at":"2026-12-11T11:09:07Z","correlation_id":"0123456789abcdef0123456789abcdef","causation_id":null,"payload":{}}`)
	if err := (&app{}).applyEvent(context.Background(), nil, kafka.Message{Key: []byte("22222222-2222-4222-8222-222222222222"), Value: body}); !errors.Is(err, errInput) {
		t.Fatalf("legacy correlation must be rejected: %v", err)
	}
}
