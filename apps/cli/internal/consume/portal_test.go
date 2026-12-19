package consume

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/layervai/qurl-go/qurl"
)

// All tests here are offline on purpose: an AccessOpener refuses before any
// network I/O on every path this file exercises — configuration faults, and
// links that fail their local check under a configured deployment. The one
// networked path (a valid link under valid settings) is covered by the cmd
// harness seam hermetically and by the clisandbox journey live.

func TestNeedsAccessGrant(t *testing.T) {
	t.Parallel()
	// This matrix guards both the public qurl-go classifier contract and the
	// CLI-only retired-transport tombstone used for secure-opener routing.
	cases := map[string]struct {
		link string
		want bool
	}{
		"short credential":                     {"https://qurl.link/#s1." + strings.Repeat("A", 43), true},
		"malformed short credential":           {"https://qurl.link/#s1.bad", true},
		"fragment credential":                  {"https://qurl.link/#qv2t1.1.1.1.AQ.AQ.AQ", true},
		"fragment credential with path":        {"https://qurl.link/portal#qv2t1.1.1.1.AQ.AQ.AQ", true},
		"fragment credential on direct host":   {"https://downloads.example/file.bin#qv2t1.1.1.1.AQ.AQ.AQ", true},
		"non-web scheme declares credential":   {"file:///tmp/content#qv2t1.not-valid", true},
		"query before credential fragment":     {"https://qurl.link/?download=1#qv2t1.1.1.1.AQ.AQ.AQ", true},
		"malformed declared credential":        {"https://qurl.link/#qv2t1.not-valid", true},
		"credential before second hash":        {"https://qurl.link/#qv2t1.not-valid#section", true},
		"retired qv2 transport":                {"https://qurl.link/#qv2.claims.secret.sig", true},
		"retired qv2 on direct host":           {"https://downloads.example/file.bin#qv2.claims.secret.sig", true},
		"plain direct URL":                     {"https://example.com/file.bin", false},
		"page anchor":                          {"https://example.com/doc#section-2", false},
		"bare qv2t1 anchor without separator":  {"https://qurl.link/#qv2t1", false},
		"credential text in query":             {"https://qurl.link/?f=qv2t1.1.1.1.AQ.AQ.AQ", false},
		"credential text in path":              {"https://qurl.link/qv2t1.1.1.1.AQ.AQ.AQ", false},
		"retired credential text in query":     {"https://qurl.link/?f=qv2.claims.secret.sig", false},
		"retired credential text in path":      {"https://qurl.link/qv2.claims.secret.sig", false},
		"credential after other fragment text": {"https://qurl.link/#section#qv2t1.1.1.1.AQ.AQ.AQ", false},
		"retired after other fragment text":    {"https://qurl.link/#section#qv2.claims.secret.sig", false},
		"encoded separator":                    {"https://qurl.link/#qv2t1%2E1%2E1%2E1", false},
		"encoded retired separator":            {"https://qurl.link/#qv2%2Eclaims%2Esecret%2Esig", false},
		"unparseable":                          {"\x00https://qurl.link/#qv2t1.not-valid", false},
		"unparseable retired":                  {"\x00https://qurl.link/#qv2.claims.secret.sig", true},
		"empty":                                {"", false},
		"scheme-relative no fragment":          {"//qurl.link/x", false},
		"unknown transport version":            {"https://qurl.link/#qv2t2.1.1.1.AQ.AQ.AQ", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := NeedsAccessGrant(tc.link); got != tc.want {
				t.Errorf("NeedsAccessGrant(%q) = %v, want %v", tc.link, got, tc.want)
			}
		})
	}
}

// portalLink is a shape-valid fragment-credential link for offline tests;
// its parts are not real credentials, so a configured opener discards it at
// the local check — before any network I/O.
const portalLink = "https://qurl.link/#qv2t1.1.1.1.claims.secret.sig"

// testDeploymentJSON writes a syntactically valid deployment settings file
// carrying one freshly generated key under kid, returning its path.
func testDeploymentJSON(t *testing.T, kid string) string {
	t.Helper()
	signer, err := qurl.GenerateLocalSigner(kid)
	if err != nil {
		t.Fatalf("generate signer: %v", err)
	}
	der, err := signer.PublicKeyDER()
	if err != nil {
		t.Fatalf("public key DER: %v", err)
	}
	return writeDeployment(t, `{
  "issuers": [{"kid": "`+kid+`", "spki_der_b64": "`+base64.RawURLEncoding.EncodeToString(der)+`"}],
  "cells": [],
  "relay_allowlist": ["qurl.link"]
}`)
}

func writeDeployment(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deployment.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write deployment fixture: %v", err)
	}
	return path
}

// envMap builds a LookupEnv over a fixed map, so no test reads the process
// environment.
func envMap(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

// The shipped production configuration must reach link validation with no
// deployment override. The malformed fixture fails before any network operation.
func TestGrantWithoutSettingsUsesProductionTrust(t *testing.T) {
	t.Setenv(qurl.EnvDeploymentPath, "")
	opener := &AccessOpener{LookupEnv: envMap(nil)}
	_, err := opener.Grant(context.Background(), portalLink)
	if !errors.Is(err, ErrLinkVerification) {
		t.Fatalf("err = %v, want link validation after loading production trust", err)
	}
}

// TestGrantClassifiesSettingsFaults pins the configuration family: an
// unreadable, malformed, or incomplete settings file refuses with
// ErrAccessNotConfigured, never a raw SDK error.
func TestGrantClassifiesSettingsFaults(t *testing.T) {
	t.Parallel()
	signer, err := qurl.GenerateLocalSigner("kid-settings-faults")
	if err != nil {
		t.Fatalf("generate signer: %v", err)
	}
	der, err := signer.PublicKeyDER()
	if err != nil {
		t.Fatalf("public key DER: %v", err)
	}
	goodKey := base64.RawURLEncoding.EncodeToString(der)
	cases := map[string]string{
		"missing file": filepath.Join(t.TempDir(), "absent.json"),
		"not JSON":     writeDeployment(t, "not json"),
		"unknown field": writeDeployment(t,
			`{"issuers": [], "cells": [], "relay_allowlist": [], "surprise": true}`),
		"no issuers": writeDeployment(t,
			`{"issuers": [], "cells": [], "relay_allowlist": ["qurl.link"]}`),
		"bad key encoding": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "!!!"}], "cells": [], "relay_allowlist": ["qurl.link"]}`),
		"unusable key": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "aGk"}], "cells": [], "relay_allowlist": ["qurl.link"]}`),
		"no transport": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "`+goodKey+`"}], "cells": [], "relay_allowlist": []}`),
		"blank-only endpoints": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "`+goodKey+`"}], "cells": [], "relay_allowlist": ["", "  "]}`),
		"unusable direct endpoint": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "`+goodKey+`"}], "cells": [{"cell_id": "c1", "host": "a.qurl.link", "port": 443, "server_public_key_b64": "!!!"}], "relay_allowlist": []}`),
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opener := &AccessOpener{LookupEnv: envMap(map[string]string{qurl.EnvDeploymentPath: path})}
			_, err := opener.Grant(context.Background(), portalLink)
			if !errors.Is(err, ErrAccessNotConfigured) {
				t.Fatalf("%s: err = %v, want ErrAccessNotConfigured", name, err)
			}
		})
	}
}

// TestGrantDiscardsLinkFailingLocalCheck pins the verification family: under
// valid settings, a link whose credential parts don't decode is discarded
// with the fail-closed verification sentinel — offline, nothing fetched.
func TestGrantDiscardsLinkFailingLocalCheck(t *testing.T) {
	path := testDeploymentJSON(t, "kid-local-check")
	opener := &AccessOpener{LookupEnv: envMap(map[string]string{qurl.EnvDeploymentPath: path})}
	for name, link := range map[string]string{
		"undecodable parts": portalLink,
		"wrong part count":  "https://qurl.link/#qv2t1.1.1.1.onlyone",
	} {
		if _, err := opener.Grant(context.Background(), link); !errors.Is(err, ErrLinkVerification) {
			t.Errorf("%s: err = %v, want ErrLinkVerification", name, err)
		}
	}
}

// TestGrantAcceptsPartialSettingsShapes pins two conversion behaviors that
// must NOT refuse: an allowlist mixing blanks with a real host keeps the
// real host, and a deployment whose only transport is a direct endpoint
// catalog is a usable configuration. Both fixtures then reach the local
// link check and are discarded there — proving the settings conversion
// itself succeeded, still offline.
func TestGrantAcceptsPartialSettingsShapes(t *testing.T) {
	t.Parallel()
	signer, err := qurl.GenerateLocalSigner("kid-partial-shapes")
	if err != nil {
		t.Fatalf("generate signer: %v", err)
	}
	der, err := signer.PublicKeyDER()
	if err != nil {
		t.Fatalf("public key DER: %v", err)
	}
	goodKey := base64.RawURLEncoding.EncodeToString(der)
	// A canonical padded standard-base64 32-byte key, the direct-endpoint
	// key wire form.
	cellKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	cases := map[string]string{
		"blanks mixed with a real host": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "`+goodKey+`"}], "cells": [], "relay_allowlist": ["", "qurl.link", "  "]}`),
		"direct endpoints only": writeDeployment(t,
			`{"issuers": [{"kid": "k1", "spki_der_b64": "`+goodKey+`"}], "cells": [{"cell_id": "c1", "host": "a.qurl.link", "port": 443, "server_public_key_b64": "`+cellKey+`"}], "relay_allowlist": []}`),
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opener := &AccessOpener{LookupEnv: envMap(map[string]string{qurl.EnvDeploymentPath: path})}
			_, err := opener.Grant(context.Background(), portalLink)
			if !errors.Is(err, ErrLinkVerification) {
				t.Fatalf("%s: err = %v, want ErrLinkVerification (settings usable, link discarded locally)", name, err)
			}
		})
	}
}

// TestGrantedContentURL pins the granted-URL guard: only a web URL is ever
// handed to the downloader; anything else is the service outside its
// contract. This is the one Grant branch past a successful access grant, so
// it is tested directly — the grant itself needs a live platform.
func TestGrantedContentURL(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw string
		ok  bool
	}{
		"https":           {"https://origin.qurl.link/content", true},
		"uppercase https": {"HTTPS://origin.qurl.link/content", true},
		"http":            {"http://127.0.0.1:8080/content", false},
		"missing host":    {"https:///content", false},
		"user info":       {"https://user@origin.qurl.link/content", false},
		"bad port":        {"https://origin.qurl.link:bad/content", false},
		"file scheme":     {"file:///etc/passwd", false},
		"no scheme":       {"origin.qurl.link/content", false},
		"unparseable":     {"\x00https://origin/content", false},
		"empty string":    {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := grantedContentURL(tc.raw)
			if tc.ok {
				if err != nil || got != tc.raw {
					t.Fatalf("grantedContentURL(%q) = %q, %v; want the URL back", tc.raw, got, err)
				}
				return
			}
			if !errors.Is(err, ErrUnopenableLink) {
				t.Fatalf("grantedContentURL(%q) err = %v, want ErrUnopenableLink", tc.raw, err)
			}
		})
	}
}

func TestAccessGrantRetainsServerLifetime(t *testing.T) {
	t.Parallel()
	grant, err := accessGrantFromHandle(&qurl.ResourceHandle{
		ResourceURL: "https://origin.qurl.link/content",
		OpenSeconds: 300,
	})
	if err != nil || grant.ContentURL != "https://origin.qurl.link/content" || grant.OpenSeconds != 300 {
		t.Fatalf("access grant = URL %q, lifetime %d, error %v", grant.ContentURL, grant.OpenSeconds, err)
	}
	if grant.AuthorizeContentRequest == nil {
		t.Fatal("access grant dropped the SDK request authorizer")
	}
	if _, err := accessGrantFromHandle(nil); !errors.Is(err, ErrUnopenableLink) {
		t.Fatalf("nil access handle error = %v, want ErrUnopenableLink", err)
	}
}

// TestClassifyAccessError pins the full SDK-fault mapping, including the
// pass-through default for faults outside the access taxonomy.
func TestClassifyAccessError(t *testing.T) {
	t.Parallel()
	passthrough := errors.New("a transport fault")
	cases := map[string]struct {
		in   error
		want error
	}{
		"already classified":      {ErrAccessNotConfigured, ErrAccessNotConfigured},
		"sdk not configured":      {qurl.ErrNotConfigured, ErrAccessNotConfigured},
		"unknown kid":             {qurl.ErrUnknownKID, ErrAccessSettingsMismatch},
		"unsupported CRID":        {qurl.ErrUnsupportedCRIDVersion, ErrUnsupportedCRIDVersion},
		"CRID mismatch":           {qurl.ErrCRIDMismatch, ErrLinkVerification},
		"missing CRID":            {qurl.ErrNoCRID, ErrLinkVerification},
		"disallowed endpoint":     {qurl.ErrRelayURL, ErrAccessSettingsMismatch},
		"bad signature":           {qurl.ErrSignature, ErrLinkVerification},
		"short link verification": {qurl.ErrShortLink, ErrLinkVerification},
		"strict parse":            {qurl.ErrStrictParse, ErrLinkVerification},
		"bad shape":               {qurl.ErrFragment, ErrLinkVerification},
		"bad encoding":            {qurl.ErrEncoding, ErrLinkVerification},
		"bad key length":          {qurl.ErrKeyLength, ErrLinkVerification},
		"platform deny":           {&qurl.ServerDenyError{ErrCode: "7"}, ErrAccessDenied},
		"platform busy":           {qurl.ErrServerOverloaded, ErrAccessBusy},
		"temporary AC failure":    {&qurl.ServerDenyError{ErrCode: "52005"}, ErrAccessBusy},
		"AC authority not ready":  {&qurl.ServerDenyError{ErrCode: "52028"}, ErrAccessBusy},
		"expired access session":  {&qurl.ServerDenyError{ErrCode: "52024"}, ErrAccessDenied},
		"context canceled":        {context.Canceled, context.Canceled},
		"short link canceled":     {errors.Join(qurl.ErrShortLink, context.Canceled), context.Canceled},
		"short link deadline":     {errors.Join(qurl.ErrShortLink, context.DeadlineExceeded), context.DeadlineExceeded},
		"other":                   {passthrough, passthrough},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := classifyAccessError(tc.in)
			if errors.Is(got, qurl.ErrShortLink) {
				t.Fatal("SDK short link diagnostics escaped classification")
			}
			if !errors.Is(got, tc.want) {
				t.Errorf("classifyAccessError(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestVerifyPreservesDeploymentFileError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	opener := &AccessOpener{LookupEnv: func(name string) (string, bool) { return path, name == qurl.EnvDeploymentPath }}
	err := opener.Verify(t.Context(), portalLink, "unused")
	if !errors.Is(err, ErrAccessNotConfigured) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file error lost: %v", err)
	}
}

func TestEnterWhenReady(t *testing.T) {
	for _, tc := range []struct {
		name     string
		refusal  error
		attempts int
	}{
		{"temporary", &qurl.ServerDenyError{ErrCode: "52005"}, 4},
		{"authority", &qurl.ServerDenyError{ErrCode: "52028"}, 4},
		{"denied", &qurl.ServerDenyError{ErrCode: "53001"}, 1},
		{"verification", qurl.ErrSignature, 1},
		{"overloaded", qurl.ErrServerOverloaded, 1},
		{"ambiguous", errors.Join(context.DeadlineExceeded, &qurl.ServerDenyError{ErrCode: "52005"}), 1},
		{"canceled", context.Canceled, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				attempts := 0
				_, err := enterWhenReady(t.Context(), "original", func(_ context.Context, link string) (*qurl.ResourceHandle, error) {
					if link != "original" {
						t.Fatal("changed link")
					}
					attempts++
					return nil, tc.refusal
				})
				if attempts != tc.attempts || !errors.Is(err, tc.refusal) {
					t.Fatalf("attempts=%d err=%v", attempts, err)
				}
				if elapsed := time.Since(start); attempts > 1 && (elapsed < 3500*time.Millisecond || elapsed >= 7*time.Second) {
					t.Fatalf("wait=%s", elapsed)
				}
			})
		})
	}
}

func TestEnterWhenReadyRecoveryAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, stop := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			want := new(qurl.ResourceHandle)
			attempts := 0
			got, err := enterWhenReady(ctx, "original", func(context.Context, string) (*qurl.ResourceHandle, error) {
				attempts++
				if attempts == 1 {
					if stop {
						time.AfterFunc(time.Millisecond, cancel)
					}
					return nil, &qurl.ServerDenyError{ErrCode: "52005"}
				}
				return want, nil
			})
			cancel()
			if stop {
				if got != nil || !errors.Is(err, context.Canceled) || attempts != 1 {
					t.Fatalf("cancel attempts=%d err=%v", attempts, err)
				}
			} else if got != want || err != nil || attempts != 2 {
				t.Fatalf("recovery attempts=%d err=%v", attempts, err)
			}
		}
	})
}
