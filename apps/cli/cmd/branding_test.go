package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublisherBranding(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		path, body string
	}{
		{[]string{"page-background", "#112233", "--theme", "forest"}, "page/background", `{"background":"#112233","page_theme":"forest"}`},
		{[]string{"page-background", "default"}, "page/background", `{"background":""}`},
		{[]string{"logo-background", "default"}, "logo/background", `{"background":""}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err != nil || r.Header.Get("Authorization") != "Bearer "+testAPIKey || r.Method != "PUT" || r.URL.Path != "/v1/me/publisher/"+tc.path || string(b) != tc.body {
					t.Errorf("unexpected branding request: %s %s", r.URL.Path, b)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			result := runCLI(t, &runOpts{args: append([]string{"--endpoint", srv.URL, "publisher"}, tc.args...)})
			if result.code != 0 || !strings.Contains(result.stdout.String(), "saved") {
				t.Errorf("branding failed: %v %s", result.code, result.stderr.String())
			}
		})
	}
}

func TestBrandingUsage(t *testing.T) {
	for _, args := range [][]string{{"logo-background", "red"}, {"page-background", "default", "--theme", "unknown"}} {
		result := runCLI(t, &runOpts{args: append([]string{"publisher"}, args...)})
		if result.code == 0 || !strings.Contains(result.stderr.String(), "choose") {
			t.Fatalf("invalid option accepted: %v %v", args, result.stderr.String())
		}
	}
}
