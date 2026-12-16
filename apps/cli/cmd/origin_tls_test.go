package main

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testHTTPSOrigin(t *testing.T) (server *httptest.Server, caFile string) {
	t.Helper()
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.CurveID != tls.X25519MLKEM768 || r.TLS.ServerName != "example.com" || !strings.HasPrefix(r.Host, "example.com:") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, "new-origin")
	}))
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519, tls.X25519MLKEM768}}
	s.StartTLS()
	t.Cleanup(s.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "origin.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func TestLocalHTTPSPreflight(t *testing.T) {
	server, ca := testHTTPSOrigin(t)
	target, err := restartTarget(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	local := target.localTarget()
	if err := preflightHTTPS(context.Background(), local); err == nil {
		t.Fatal("trusted unexpected CA")
	}
	local.OriginCAFile = ca
	if err := preflightHTTPS(context.Background(), local); err != nil {
		t.Fatalf("IP certificate: %v", err)
	}
	local.OriginServerName = "wrong.invalid"
	if err := preflightHTTPS(context.Background(), local); err == nil {
		t.Fatal("accepted wrong hostname")
	}
	local.OriginServerName = "example.com"
	if err := preflightHTTPS(context.Background(), local); err != nil {
		t.Fatal(err)
	}
	host, err := restartTarget("https://LOCALHOST")
	if err != nil || host.localIP != "127.0.0.1" || host.localPort != 443 || host.originName != "localhost" {
		t.Fatalf("localhost identity: %+v %v", host, err)
	}
}

func TestOriginTrustFlagsRequireHTTPS(t *testing.T) {
	for _, args := range [][]string{
		{"restart", "abc", "--origin-ca", "roots.pem"},
		{"restart", "abc", "--target", "http://localhost", "--origin-server-name", "example.com"},
		{"publish", "https://example.com", "--origin-ca", "roots.pem"},
		{"publish", "https://localhost", "--origin-server-name", "bad:443"},
		{"publish", "https://localhost", "--origin-ca="},
	} {
		if res := runCLI(t, &runOpts{args: args}); res.code != 2 {
			t.Fatalf("%v exit=%d stderr=%s", args, res.code, res.stderr.String())
		}
	}
}

func TestOriginCAFileRejected(t *testing.T) {
	server, ca := testHTTPSOrigin(t)
	target, err := restartTarget(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	local := target.localTarget()
	local.OriginServerName = "example.com"
	if runtime.GOOS != "windows" {
		local.OriginCAFile = ca + ".link"
		if err := os.Symlink(ca, local.OriginCAFile); err != nil {
			t.Fatal(err)
		}
		if err := preflightHTTPS(context.Background(), local); err == nil {
			t.Fatal("trusted a symlink")
		}
	}
	local.OriginCAFile = ca
	if err := os.WriteFile(ca, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := preflightHTTPS(context.Background(), local); err == nil {
		t.Fatal("trusted an invalid PEM")
	}
}
