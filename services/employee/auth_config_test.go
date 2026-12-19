package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthConfigOrganizationTimeZone(t *testing.T) {
	for _, tc := range []struct {
		mode string
		zone string
		want string
	}{
		{mode: "LOCAL", want: "UTC"},
		{mode: "LOCAL", zone: "Europe/Moscow", want: "Europe/Moscow"},
		{mode: "OIDC", zone: "America/New_York", want: "America/New_York"},
	} {
		t.Run(tc.mode+"/"+tc.want, func(t *testing.T) {
			t.Setenv("AUTH_MODE", tc.mode)
			t.Setenv("ORGANIZATION_TIMEZONE", tc.zone)
			t.Setenv("OIDC_ISSUER", "https://iam.example.test")
			t.Setenv("OIDC_CLIENT_ID", "idp")
			t.Setenv("OIDC_SCOPE", "openid")

			mux := http.NewServeMux()
			(&app{}).register(mux)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/auth/config", nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}

			var config map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &config); err != nil {
				t.Fatal(err)
			}
			if config["mode"] != tc.mode || config["organization_time_zone"] != tc.want {
				t.Fatalf("unexpected mode or organization time zone: %q, %q", config["mode"], config["organization_time_zone"])
			}
			if tc.mode == "OIDC" && (config["authority"] != "https://iam.example.test" || config["client_id"] != "idp" || config["scope"] != "openid") {
				t.Fatal("OIDC configuration fields were not returned")
			}
		})
	}
}
