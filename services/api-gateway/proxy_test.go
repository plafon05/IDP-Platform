package main

import (
	"net/http"
	"testing"
)

func TestPreserveCorrelation(t *testing.T) {
	request, _ := http.NewRequest("GET", "http://employee:8080", nil)
	request.Header.Set("X-Request-ID", "expected")
	response := &http.Response{Request: request, Header: make(http.Header)}
	response.Header.Set("X-Request-ID", "expected")
	if err := preserveCorrelation(response); err != nil {
		t.Fatal(err)
	}
	if len(response.Header.Values("X-Request-ID")) != 0 {
		t.Fatal("duplicate upstream header retained")
	}
	response.Header.Set("X-Request-ID", "different")
	if err := preserveCorrelation(response); err == nil {
		t.Fatal("mismatched correlation accepted")
	}
}
