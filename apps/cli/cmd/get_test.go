package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/layervai/qurl-integrations/apps/cli/internal/apitest"
	"github.com/layervai/qurl-integrations/apps/cli/internal/consume"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

// T3/T4 tests for `qurl get`: the real command tree against the mock qURL
// API and its link-host route, plus the harness contracts (no hangs, no
// browser off a terminal, binary-clean stdout).

// shareRoute is the mock's share path for the fixture CRID.
func shareRoute(srv *apitest.Server) string {
	return "/v1/resources/" + srv.Key.CRID + "/share"
}

// downloadServer returns a mock whose share answers point at its own
// link-host route, so downloads stay in-process.
func downloadServer(t *testing.T) *apitest.Server {
	t.Helper()
	srv := apitest.NewServer(t)
	srv.SetShareQURL(srv.URL + apitest.DownloadPath)
	return srv
}

func handlerGone(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) }

func TestGetSessionDurationOnInitialAndRenewedLink(t *testing.T) {
	for _, duration := range []string{"", "5m"} {
		t.Run("duration="+duration, func(t *testing.T) {
			srv := downloadServer(t)
			var mints atomic.Int32
			mint := func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode share request: %v", err)
				}
				got, present := body["session_duration"]
				if (duration == "" && present) || (duration != "" && (!present || got != "5m")) {
					t.Errorf("share body = %v for --session-duration %q", body, duration)
				}
				mints.Add(1)
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"qurl": srv.URL + apitest.DownloadPath, "crid": srv.Key.CRID,
					"type": "qv2", "expires_in_seconds": 300,
				}, nil)
			}
			srv.Script(http.MethodPost, shareRoute(srv), mint, func(w http.ResponseWriter, r *http.Request) { mint(w, r) })
			srv.Script(http.MethodGet, apitest.DownloadPath, handlerGone)
			args := []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", "-"}
			if duration != "" {
				args = append(args, "--session-duration", duration)
			}
			res := runCLI(t, &runOpts{args: args})
			if res.code != 0 || mints.Load() != 2 || res.stdout.String() != apitest.DefaultDownloadPayload {
				t.Fatalf("get exit=%d mints=%d payload=%q stderr=%s", res.code, mints.Load(), res.stdout.String(), res.stderr.String())
			}
		})
	}
}

func TestInvalidSessionDurationDoesNotContactAPI(t *testing.T) {
	for _, command := range []string{"get", "share"} {
		for _, duration := range []string{"-1s", "500ms", "1500ms"} {
			t.Run(command+"/"+duration, func(t *testing.T) {
				srv := downloadServer(t)
				res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, command, srv.Key.CRID, "--session-duration", duration}})
				if res.code != exitcode.Usage || len(srv.Requests()) != 0 {
					t.Fatalf("invalid session duration exit=%d requests=%d stderr=%s", res.code, len(srv.Requests()), res.stderr.String())
				}
			})
		}
	}
}

func TestShareSessionDurationIndependentOfTTL(t *testing.T) {
	srv := downloadServer(t)
	srv.Script(http.MethodPost, shareRoute(srv), func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode share request: %v", err)
		}
		if body["session_duration"] != "5m" || body["ttl_seconds"] != float64(3600) {
			t.Errorf("share request = %v", body)
		}
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"qurl": srv.URL + apitest.DownloadPath, "crid": srv.Key.CRID,
			"type": "qv2", "expires_in_seconds": 3600,
		}, nil)
	})
	res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "share", srv.Key.CRID, "--ttl", "1h", "--session-duration", "5m"}})
	if res.code != 0 {
		t.Fatalf("share exit=%d stderr=%s", res.code, res.stderr.String())
	}
}

func TestGetDownloadEndToEnd(t *testing.T) {
	srv := downloadServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		browser: browser,
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the mock payload", got)
	}
	mustNotExistCmd(t, dest+".part")
	mustEmptyStdout(t, res)
	if !strings.Contains(res.stderr.String(), "Saved to "+dest) {
		t.Errorf("expected the saved-to confirmation, got %q", res.stderr.String())
	}
	if len(browser.opened) != 0 {
		t.Errorf("download mode launched a browser: %q", browser.opened)
	}

	requests := srv.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want share then download", len(requests))
	}
	if requests[0].Method != http.MethodPost || requests[0].Path != shareRoute(srv) {
		t.Errorf("first request = %s %s, want the share", requests[0].Method, requests[0].Path)
	}
	if requests[1].Method != http.MethodGet || requests[1].Path != apitest.DownloadPath {
		t.Errorf("second request = %s %s, want the download GET", requests[1].Method, requests[1].Path)
	}
	// The credential authenticates the share and must never follow the
	// minted link to the download host.
	if auth := requests[0].Header.Get("Authorization"); auth != "Bearer "+testAPIKey {
		t.Errorf("share request Authorization is not the configured credential (%d bytes)", len(auth))
	}
	if auth := requests[1].Header.Get("Authorization"); auth != "" {
		t.Errorf("download request carried Authorization (%d bytes); the key must never reach the link host", len(auth))
	}
}

// TestGetExpiryRetrySequence pins the T3 retry contract end to end: first
// GET 410 → fresh share → second GET succeeds.
func TestGetExpiryRetrySequence(t *testing.T) {
	srv := downloadServer(t)
	srv.Script(http.MethodGet, apitest.DownloadPath, handlerGone)
	dest := filepath.Join(t.TempDir(), "out.bin")
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		browser: browser,
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the mock payload", got)
	}

	requests := srv.Requests()
	sequence := make([]string, 0, len(requests))
	for _, req := range requests {
		sequence = append(sequence, req.Method+" "+req.Path)
	}
	want := []string{
		http.MethodPost + " " + shareRoute(srv),
		http.MethodGet + " " + apitest.DownloadPath,
		http.MethodPost + " " + shareRoute(srv),
		http.MethodGet + " " + apitest.DownloadPath,
	}
	if strings.Join(sequence, "\n") != strings.Join(want, "\n") {
		t.Errorf("request sequence:\n%s\nwant:\n%s", strings.Join(sequence, "\n"), strings.Join(want, "\n"))
	}
	if len(browser.opened) != 0 {
		t.Errorf("expiry retry launched a browser: %q", browser.opened)
	}
}

// TestGetRetryReverifiesFreshAnswer pins that the mid-download fresh share
// goes through the same fail-closed verification: a substituted answer on
// the retry aborts with exit 12 and no file.
func TestGetRetryReverifiesFreshAnswer(t *testing.T) {
	srv := downloadServer(t)
	otherCRID := apitest.DeriveCRID(t, []byte("a-different-resource-key"), apitest.VersionTest)
	mintAnswer := func(crid string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
				"qurl":               srv.URL + apitest.DownloadPath,
				"crid":               crid,
				"type":               "qv2",
				"expires_at":         "2026-03-01T00:05:00Z",
				"expires_in_seconds": 300,
				"single_use":         true,
			}, nil)
		}
	}
	srv.Script(http.MethodPost, shareRoute(srv), mintAnswer(srv.Key.CRID), mintAnswer(otherCRID))
	srv.Script(http.MethodGet, apitest.DownloadPath, handlerGone)
	dest := filepath.Join(t.TempDir(), "out.bin")

	res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest}})
	if res.code != 12 {
		t.Fatalf("exit = %d, want 12; stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	mustNotExistCmd(t, dest)
	mustNotExistCmd(t, dest+".part")

	// The tainted answer must not be fetched: one download GET only.
	downloads := 0
	for _, req := range srv.Requests() {
		if req.Path == apitest.DownloadPath {
			downloads++
		}
	}
	if downloads != 1 {
		t.Errorf("download GETs = %d, want 1 (nothing fetched after failed verification)", downloads)
	}
}

func TestGetBrowserOpensVerifiedLinkOnTTY(t *testing.T) {
	srv := apitest.NewServer(t)
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	wantLink := "https://qurl.link/#qv2t1.1.1.1.AQ.AQ.AQ"
	if len(browser.opened) != 1 || browser.opened[0] != wantLink {
		t.Fatalf("browser opened %q, want exactly [%s]", browser.opened, wantLink)
	}
	if !strings.Contains(res.stdout.String(), wantLink) {
		t.Errorf("stdout %q should carry the link", res.stdout.String())
	}
	if !strings.Contains(res.stderr.String(), "Opening it in your browser") {
		t.Errorf("expected the launch note on stderr, got %q", res.stderr.String())
	}
}

func TestGetBrowserFailureStillLeavesTheLink(t *testing.T) {
	srv := apitest.NewServer(t)
	browser := &fakeBrowser{err: errors.New("no display")}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
	})
	if res.code != 1 {
		t.Fatalf("exit = %d, want 1; stderr: %s", res.code, res.stderr.String())
	}
	if !strings.Contains(res.stdout.String(), "https://qurl.link/") {
		t.Errorf("the link must be printed before the launch attempt; stdout = %q", res.stdout.String())
	}
	if !strings.Contains(res.stderr.String(), "couldn't open your browser") {
		t.Errorf("expected the launcher failure message, got %q", res.stderr.String())
	}
}

// TestGetVerifyMismatchNeverActs pins fail-closed ordering: a mismatched
// share answer means no browser, no bytes, exit 12.
func TestGetVerifyMismatchNeverActs(t *testing.T) {
	srv := apitest.NewServer(t)
	other := apitest.GenerateResourceKey(t)
	srv.SetShareCRID(other.CRID)
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
	})
	if res.code != 12 {
		t.Fatalf("exit = %d, want 12; stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	if len(browser.opened) != 0 {
		t.Errorf("verification failure still launched a browser: %q", browser.opened)
	}
}

// TestGetPipedWithoutFileRefusedBeforeNetwork pins §16.2: the refusal is
// local — no request, no browser, exit 2, remedy on stderr.
func TestGetPipedWithoutFileRefusedBeforeNetwork(t *testing.T) {
	srv := apitest.NewServer(t)
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID},
		browser: browser,
	})
	if res.code != 2 {
		t.Fatalf("exit = %d, want 2; stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	for _, remedy := range []string{"--file", "qurl share"} {
		if !strings.Contains(res.stderr.String(), remedy) {
			t.Errorf("refusal must point at %s, got %q", remedy, res.stderr.String())
		}
	}
	if len(srv.Requests()) != 0 {
		t.Errorf("refusal must precede any request, saw %d", len(srv.Requests()))
	}
	if len(browser.opened) != 0 {
		t.Errorf("piped get launched a browser: %q", browser.opened)
	}
}

// TestGetExistingFileRefusedBeforeNetwork pins the overwrite refusal to
// exit 7 (Conflict) and to firing before any credential or network use.
func TestGetExistingFileRefusedBeforeNetwork(t *testing.T) {
	srv := apitest.NewServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")
	if err := os.WriteFile(dest, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest}})
	if res.code != 7 {
		t.Fatalf("exit = %d, want 7; stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	if !strings.Contains(res.stderr.String(), "--force") {
		t.Errorf("expected the --force remedy, got %q", res.stderr.String())
	}
	if len(srv.Requests()) != 0 {
		t.Errorf("overwrite refusal must precede any request, saw %d", len(srv.Requests()))
	}
	if got := readTestFile(t, dest); string(got) != "precious" {
		t.Errorf("existing file was touched: %q", got)
	}
}

func TestGetForceReplacesExistingFile(t *testing.T) {
	srv := downloadServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")
	if err := os.WriteFile(dest, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest, "--force"}})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("destination = %q, want the fresh payload", got)
	}
}

func TestGetQuietPrintsDestinationPath(t *testing.T) {
	srv := downloadServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")

	res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "-q", "get", srv.Key.CRID, "--file", dest}})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if got, want := res.stdout.String(), dest+"\n"; got != want {
		t.Errorf("quiet stdout = %q, want %q", got, want)
	}
}

// TestGetUsageRefusals pins the flag-level guards: an explicitly empty
// --file and the raw-bytes/JSON combination are usage errors before any
// network traffic.
func TestGetUsageRefusals(t *testing.T) {
	cases := map[string][]string{
		"empty file value": {"get", "%CRID%", "--file", ""},
		"dash with json":   {"-o", "json", "get", "%CRID%", "--file", "-"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			resolved := make([]string, len(args))
			for i, a := range args {
				resolved[i] = strings.ReplaceAll(a, "%CRID%", srv.Key.CRID)
			}
			res := runCLI(t, &runOpts{args: append([]string{"--endpoint", srv.URL}, resolved...)})
			if res.code != 2 {
				t.Fatalf("exit = %d, want 2; stderr: %s", res.code, res.stderr.String())
			}
			mustEmptyStdout(t, res)
			if len(srv.Requests()) != 0 {
				t.Errorf("usage refusal must precede any request, saw %d", len(srv.Requests()))
			}
		})
	}
}

// TestGetTestCRIDOnProductionRefusedWithoutYes pins the same environment
// guard share and delete carry, on the same exit code, before any
// request — and that no browser starts either.
func TestGetTestCRIDOnProductionRefusedWithoutYes(t *testing.T) {
	srv := apitest.NewServer(t) // never contacted
	browser := &fakeBrowser{}
	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", "https://api.layerv.ai", "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
	})
	if res.code != 2 {
		t.Fatalf("exit = %d, want 2; stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	if !strings.Contains(res.stderr.String(), "--yes") {
		t.Errorf("expected the --yes remedy, got %q", res.stderr.String())
	}
	if len(srv.Requests()) != 0 {
		t.Error("the guard must fire before any request")
	}
	if len(browser.opened) != 0 {
		t.Errorf("the guard must fire before any browser launch: %q", browser.opened)
	}
}

// TestGetFileDashBinaryCleanStdout is the T4 harness contract: with a
// closed (empty) stdin and piped stdout, `get --file -` terminates, writes
// the payload bytes verbatim — NULs, CRs, escapes and all — and decorates
// nothing.
func TestGetFileDashBinaryCleanStdout(t *testing.T) {
	payload := []byte("bin\x00ary\r\n\x1b[31mpay\xff\xfeload")
	srv := downloadServer(t)
	srv.SetDownloadPayload(payload)
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", "-"},
		browser: browser,
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if !bytes.Equal(res.stdout.Bytes(), payload) {
		t.Errorf("stdout = %q, want the exact payload bytes", res.stdout.Bytes())
	}
	// stdout is the payload and nothing else. The publisher of the content is
	// the one thing stderr carries, as a single line.
	const wantNotice = "Warning: UNVERIFIED publisher \"Acme Docs\" (self-declared name, not confirmed by LayerV). Created 2026-03-01.\n"
	if got := res.stderr.String(); got != wantNotice {
		t.Errorf("--file - stderr = %q, want only the publisher notice %q", got, wantNotice)
	}
	if len(browser.opened) != 0 {
		t.Errorf("--file - launched a browser: %q", browser.opened)
	}

	// --quiet means the primary value only: the bytes, and a silent stderr.
	quiet := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "--quiet", "get", srv.Key.CRID, "--file", "-"},
	})
	if quiet.code != 0 || !bytes.Equal(quiet.stdout.Bytes(), payload) || quiet.stderr.Len() != 0 {
		t.Errorf("--quiet --file -: exit=%d stdout=%q stderr=%q; want the payload and nothing else",
			quiet.code, quiet.stdout.Bytes(), quiet.stderr.String())
	}
}

// TestGetFileDashOnTerminalIsAllowed pins that an explicit --file - wins
// even on a TTY: the user asked for bytes, not a browser.
func TestGetFileDashOnTerminalIsAllowed(t *testing.T) {
	srv := downloadServer(t)
	browser := &fakeBrowser{}

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", "-"},
		tty:     true,
		browser: browser,
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if got := res.stdout.String(); got != apitest.DefaultDownloadPayload {
		t.Errorf("stdout = %q, want the payload", got)
	}
	if len(browser.opened) != 0 {
		t.Errorf("--file - on a TTY launched a browser: %q", browser.opened)
	}
}

// readTestFile reads a file this test created under t.TempDir.
func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	// #nosec G304 -- path is a t.TempDir destination the test itself chose.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func mustNotExistCmd(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists (stat err %v), want absent", path, err)
	}
}

// portalServer returns a mock whose share answers mint a
// fragment-credential link at the mock's own in-browser page route, plus
// that link. A plain GET of it can only ever fetch the page (the fragment
// never leaves the client), which is exactly what the tests below must
// prove the CLI never does.
func portalServer(t *testing.T) (srv *apitest.Server, link string) {
	t.Helper()
	srv = apitest.NewServer(t)
	link = srv.URL + apitest.PortalPath + "#qv2t1.1.1.1.claims.secret.sig"
	srv.SetShareQURL(link)
	return srv, link
}

// mustNeverFetchPortalPage asserts no request ever reached the mock's
// in-browser page route: downloading that page in place of content is the
// defect this suite regression-tests.
func mustNeverFetchPortalPage(t *testing.T, srv *apitest.Server) {
	t.Helper()
	for _, req := range srv.Requests() {
		if req.Path == apitest.PortalPath {
			t.Errorf("the CLI fetched the in-browser page (%s %s); downloads must fetch granted content only",
				req.Method, req.Path)
		}
	}
}

// TestGetDownloadFetchesGrantedContentNotPortalPage is the regression test for
// the fragment-credential defect: `get --file` on a qURL credential link must
// ask the platform for access and download the granted content URL — never the
// link itself, whose plain GET serves the in-browser verification page.
func TestGetDownloadFetchesGrantedContentNotPortalPage(t *testing.T) {
	srv, link := portalServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")
	var granted []string

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(_ context.Context, got string) (consume.AccessGrant, error) {
			granted = append(granted, got)
			return consume.AccessGrant{
				ContentURL:              srv.URL + apitest.DownloadPath,
				OpenSeconds:             300,
				AuthorizeContentRequest: func(*http.Request) error { return nil },
			}, nil
		},
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if len(granted) != 1 || granted[0] != link {
		t.Fatalf("access opener saw %q, want exactly the minted link once", granted)
	}
	got := readTestFile(t, dest)
	if string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the granted content payload", got)
	}
	if bytes.Contains(got, []byte(apitest.InterstitialTitle)) {
		t.Errorf("downloaded file carries the in-browser page marker; the defect is back")
	}
	mustNeverFetchPortalPage(t, srv)
	mustEmptyStdout(t, res)
}

// TestGetPortalLinkNotConfiguredFailsLoudly pins requirement three of the
// defect report: when direct access cannot be granted, get fails loudly
// with the configuration exit code and the QURL_DEPLOYMENT remedy — it
// never saves the wrong bytes with a success message.
func TestGetPortalLinkNotConfiguredFailsLoudly(t *testing.T) {
	srv, _ := portalServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(context.Context, string) (consume.AccessGrant, error) {
			return consume.AccessGrant{}, consume.ErrAccessNotConfigured
		},
	})
	if res.code != 3 {
		t.Fatalf("exit = %d, want 3 (configuration); stderr: %s", res.code, res.stderr.String())
	}
	mustEmptyStdout(t, res)
	mustNotExistCmd(t, dest)
	mustNotExistCmd(t, dest+".part")
	if !strings.Contains(res.stderr.String(), "QURL_DEPLOYMENT") {
		t.Errorf("stderr = %q, want the QURL_DEPLOYMENT remedy", res.stderr.String())
	}
	mustNeverFetchPortalPage(t, srv)
}

// TestGetRetiredQv2LinkFailsThroughAccessFlow pins the retired transport as a
// fail-closed tombstone. It is not accepted for compatibility, but it must
// still reach the opener and be discarded instead of plain-GETting the portal
// page and saving verifier HTML as if it were content.
func TestGetRetiredQv2LinkFailsThroughAccessFlow(t *testing.T) {
	srv := apitest.NewServer(t)
	link := srv.URL + apitest.PortalPath + "#qv2.claims.secret.sig"
	srv.SetShareQURL(link)
	dest := filepath.Join(t.TempDir(), "out.bin")
	var opened []string

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(_ context.Context, got string) (consume.AccessGrant, error) {
			opened = append(opened, got)
			return consume.AccessGrant{}, consume.ErrLinkVerification
		},
	})
	if res.code != 12 {
		t.Fatalf("exit = %d, want 12 (verification failed); stderr: %s", res.code, res.stderr.String())
	}
	if len(opened) != 1 || opened[0] != link {
		t.Fatalf("access opener saw %q, want exactly the retired link once", opened)
	}
	mustEmptyStdout(t, res)
	mustNotExistCmd(t, dest)
	mustNotExistCmd(t, dest+".part")
	mustNeverFetchPortalPage(t, srv)
}

// TestGetDirectLinkDownloadsWithoutAccessRequest pins the split: a resolved
// link with no in-link credential serves its bytes to a plain GET, so the
// access opener is never consulted.
func TestGetDirectLinkDownloadsWithoutAccessRequest(t *testing.T) {
	srv := downloadServer(t)
	dest := filepath.Join(t.TempDir(), "out.bin")
	calls := 0

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(context.Context, string) (consume.AccessGrant, error) {
			calls++
			return consume.AccessGrant{}, errors.New("the direct path must not request access")
		},
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if calls != 0 {
		t.Errorf("access opener called %d times for a direct link, want 0", calls)
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the mock payload", got)
	}
}

func TestGetLiveGrantRetriesWithoutSecondAccessRequest(t *testing.T) {
	srv, link := portalServer(t)
	srv.Script(http.MethodGet, apitest.DownloadPath, handlerGone)
	dest := filepath.Join(t.TempDir(), "out.bin")
	var granted []string
	var authorized atomic.Int32

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(_ context.Context, got string) (consume.AccessGrant, error) {
			granted = append(granted, got)
			return consume.AccessGrant{
				ContentURL: srv.URL + apitest.DownloadPath, OpenSeconds: 300,
				AuthorizeContentRequest: func(*http.Request) error {
					authorized.Add(1)
					return nil
				},
			}, nil
		},
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if len(granted) != 1 || granted[0] != link {
		t.Fatalf("access requests = %q, want the minted link exactly once", granted)
	}
	if authorized.Load() != 2 {
		t.Fatalf("grant authorizer calls = %d, want 2 (initial request and same-grant retry)", authorized.Load())
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the granted content payload", got)
	}
	mustNeverFetchPortalPage(t, srv)
}

// A grant with no retained lifetime is expired for retry purposes. A 410 then
// gets exactly one fresh verified share and access request.
func TestGetExpiredGrantRepeatsAccessRequest(t *testing.T) {
	srv, link := portalServer(t)
	srv.Script(http.MethodGet, apitest.DownloadPath, handlerGone)
	dest := filepath.Join(t.TempDir(), "out.bin")
	var granted []string

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", dest},
		enterPortalGrant: func(_ context.Context, got string) (consume.AccessGrant, error) {
			granted = append(granted, got)
			return consume.AccessGrant{ContentURL: srv.URL + apitest.DownloadPath}, nil
		},
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if len(granted) != 2 || granted[0] != link || granted[1] != link {
		t.Fatalf("access requests = %q, want the minted link exactly twice (initial + retry)", granted)
	}
	if got := readTestFile(t, dest); string(got) != apitest.DefaultDownloadPayload {
		t.Errorf("downloaded file = %q, want the granted content payload", got)
	}
	mustNeverFetchPortalPage(t, srv)
}

func TestGetDownloadErrorDoesNotExposeGrantedURL(t *testing.T) {
	srv, _ := portalServer(t)
	const capability = "capability-secret"
	secretURL := srv.URL + "/" + capability + "\n"

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", filepath.Join(t.TempDir(), "out.bin")},
		enterPortalGrant: func(context.Context, string) (consume.AccessGrant, error) {
			return consume.AccessGrant{ContentURL: secretURL, OpenSeconds: 300}, nil
		},
	})
	if res.code != exitcode.ServerError {
		t.Fatalf("exit = %d, want %d; stderr: %s", res.code, exitcode.ServerError, res.stderr.String())
	}
	if strings.Contains(res.stderr.String(), secretURL) || strings.Contains(res.stderr.String(), capability) {
		t.Fatalf("rendered error exposed granted authority: %q", res.stderr.String())
	}
}

func TestGetDownloadTransportErrorIsRedactedAndUnavailable(t *testing.T) {
	srv, _ := portalServer(t)
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	secretURL := closed.URL + "/capability-secret"
	closed.Close()

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "get", srv.Key.CRID, "--file", filepath.Join(t.TempDir(), "out.bin")},
		enterPortalGrant: func(context.Context, string) (consume.AccessGrant, error) {
			return consume.AccessGrant{ContentURL: secretURL, OpenSeconds: 300}, nil
		},
	})
	if res.code != exitcode.Unavailable {
		t.Fatalf("exit = %d, want %d; stderr: %s", res.code, exitcode.Unavailable, res.stderr.String())
	}
	if strings.Contains(res.stderr.String(), secretURL) || strings.Contains(res.stderr.String(), "capability-secret") {
		t.Fatalf("rendered transport error exposed granted authority: %q", res.stderr.String())
	}
}

// TestGetBrowserPathNeverRequestsAccess pins that browser mode carries the
// full link to the browser and never consults the access opener: the
// in-browser page is exactly what a browser needs, and browser mode must
// keep working with no deployment settings at all.
func TestGetBrowserPathNeverRequestsAccess(t *testing.T) {
	srv, link := portalServer(t)
	browser := &fakeBrowser{}
	calls := 0

	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
		enterPortalGrant: func(context.Context, string) (consume.AccessGrant, error) {
			calls++
			return consume.AccessGrant{}, errors.New("browser mode must not request access")
		},
	})
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", res.code, res.stderr.String())
	}
	if calls != 0 {
		t.Errorf("access opener called %d times in browser mode, want 0", calls)
	}
	if len(browser.opened) != 1 || browser.opened[0] != link {
		t.Fatalf("browser opened %q, want exactly the full minted link", browser.opened)
	}
}

// TestGetJSONModeRefusesBrowser pins the refuse-loudly symmetry: JSON mode
// is a machine asking for data, and a spawned browser is not data — same
// principle as the --file - refusal, applied before any network call.
func TestGetJSONModeRefusesBrowser(t *testing.T) {
	srv := apitest.NewServer(t) // never contacted
	browser := &fakeBrowser{}
	res := runCLI(t, &runOpts{
		args:    []string{"--endpoint", srv.URL, "-o", "json", "get", srv.Key.CRID},
		tty:     true,
		browser: browser,
	})
	if res.code != 2 {
		t.Fatalf("exit = %d, want 2; stderr: %s", res.code, res.stderr.String())
	}
	if len(browser.opened) != 0 {
		t.Error("JSON mode must never launch a browser")
	}
	if len(srv.Requests()) != 0 {
		t.Error("the refusal must fire before any request")
	}
}

func TestGetMappedDomain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"mapped", 200, "", true}, {"unknown", 404, "", false}, {"limited", 429, "", false}, {"unavailable", 503, "", false}, {"redirect", 302, "", false}, {"malformed", 200, `{"crid":"invalid"}`, false}, {"oversize", 200, strings.Repeat(" ", 1025), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			srv.ScriptRepeat("GET", "/v1/access-entrances/admin.example.com", 5, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("credential in public lookup")
				}
				if tc.status == 302 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
				if tc.ok {
					_ = json.NewEncoder(w).Encode(map[string]string{"crid": srv.Key.CRID})
				} else {
					_, _ = w.Write([]byte(tc.body))
				}
			})
			browser := &fakeBrowser{}
			res := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "get", "Admin.Example.COM"}, tty: true, browser: browser})
			if tc.ok {
				if res.code != 0 || len(browser.opened) != 1 {
					t.Fatalf("exit %d: %s", res.code, res.stderr.String())
				}
				return
			}
			want := map[int]int{404: exitcode.NotFound, 429: exitcode.RateLimited, 503: exitcode.Unavailable}
			if code, ok := want[tc.status]; ok && (res.code != code || !strings.Contains(res.stderr.String(), "domain")) {
				t.Fatalf("exit %d: %s", res.code, res.stderr.String())
			}
			if res.code == 0 || len(browser.opened) != 0 || (tc.status != 429 && tc.status != 503 && len(srv.Requests()) != 1) {
				t.Fatalf("exit %d requests %d: %s", res.code, len(srv.Requests()), res.stderr.String())
			}
		})
	}
}
