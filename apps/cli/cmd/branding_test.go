package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestBrandingReadAndLogo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/me/publisher":
			_, _ = io.WriteString(w, `{"data":{"logo":{"state":"ready","url":"private-address"},"page_theme":"plum"}}`)
		case "/v1/me/publisher/logo/uploads":
			_, _ = io.WriteString(w, `{"data":{"upload_url":"http://example.invalid/invalid","headers":{}}}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	base := []string{"--endpoint", srv.URL, "publisher"}
	read := runCLI(t, &runOpts{args: append(base, "branding", "-o", "json")})
	if read.code != 0 || !strings.Contains(read.stdout.String(), "plum") || strings.Contains(read.stdout.String(), "private-address") {
		t.Fatal("unexpected branding output")
	}
	path := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	upload := runCLI(t, &runOpts{args: append(base, "logo", path)})
	if upload.code == 0 || !strings.Contains(upload.stderr.String(), "logo upload failed") {
		t.Fatal("expected refusal of insecure upload")
	}
}
