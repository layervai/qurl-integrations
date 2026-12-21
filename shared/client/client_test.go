package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/layervai/qurl-go/qurl"

	"github.com/layervai/qurl-integrations/shared/client/clienttest"
)

const (
	testDescription   = "updated"
	testAlias         = "dev-dashboard"
	testAliasAlt      = "prod-grafana"
	testResourceID    = "r_existing01"
	testResourceIDAlt = "r_dev_dash01"
	testTargetURL     = "https://internal.example.com"
	testTunnelSlug    = "prod-dashboard"
	testSharingID     = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE155W1ele0q0AK_YFZnQqzfhJLxqLgHaG3B5rXzPO87WZlnYa5TWlrbIO2C6ALvLxT7zaFWm9fc8PCklq1v4arg"
	testSharingCRID   = "qhtpthw4qt7wkw7khghr6x3z4hsfyn4zbuyhnee4i6bi67yu6yytgvwdbb4q"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// testClient creates a client with retries disabled for fast unit tests.
func testClient(url, key string) *Client {
	return New(url, key, WithRetry(0))
}

// withDelaysForTest collapses retry/backoff delays to 1ns. Reaches into
// unexported fields, which only works because tests are same-package —
// preferable to a public knob since the values aren't meaningful outside
// of test speed.
func withDelaysForTest() Option {
	return func(c *Client) {
		c.baseDelay = 1
		c.maxDelay = 1
	}
}

// apiEnvelope wraps data in the API response envelope.
func apiEnvelope(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"data": data,
		"meta": map[string]string{"request_id": "req_test"},
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		t.Fatalf("encode response: %v", err)
	}
}

func TestRestartSharingSendsBodylessSinglePost(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/resources/"+testSharingID+"/sharing/restart" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if len(body) != 0 || r.ContentLength != 0 || (r.Header.Get("Content-Length") != "" && r.Header.Get("Content-Length") != "0") {
			t.Errorf("restart body=%q contentLength=%d header=%q, want no body", body, r.ContentLength, r.Header.Get("Content-Length"))
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testSharingID, "crid": testSharingCRID,
			"desired_state": "on", "serving_epoch": 2, "connection_state": "connecting",
		})
	}))
	defer srv.Close()

	got, err := New(srv.URL, "key", WithRetry(3), withDelaysForTest()).RestartSharing(context.Background(), testSharingID)
	if err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 1 || got.ServingEpoch != 2 {
		t.Fatalf("attempts=%d response=%+v", attempts.Load(), got)
	}
}

func TestRestartSharingNeverReplaysAmbiguousFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		transport roundTripFunc
	}{
		{
			name: "transport error",
			transport: func(*http.Request) (*http.Response, error) {
				return nil, errors.New("response lost")
			},
		},
		{
			name: "retryable status",
			transport: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"title":"unavailable","status":503}}`)),
				}, nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return tc.transport(req)
			})
			c := New("https://api.invalid", "key",
				WithHTTPClient(&http.Client{Transport: transport}), WithRetry(3), withDelaysForTest())
			if _, err := c.RestartSharing(context.Background(), testSharingID); err == nil {
				t.Fatal("RestartSharing unexpectedly succeeded")
			}
			if attempts.Load() != 1 {
				t.Fatalf("restart attempts=%d, want exactly one", attempts.Load())
			}
		})
	}
}

func TestSharingStateRequiresCanonicalServingEpoch(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"missing":   `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","connection_state":"stopped"}`,
		"null":      `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":null,"connection_state":"stopped"}`,
		"string":    `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":"0","connection_state":"stopped"}`,
		"fraction":  `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":0.0,"connection_state":"stopped"}`,
		"exponent":  `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":0e0,"connection_state":"stopped"}`,
		"negative":  `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":-1,"connection_state":"stopped"}`,
		"overflow":  `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":18446744073709551616,"connection_state":"stopped"}`,
		"duplicate": `{"resource_id":"` + testSharingID + `","crid":"` + testSharingCRID + `","desired_state":"off","serving_epoch":0,"serving_epoch":0,"connection_state":"stopped"}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":`+body+`}`)
			}))
			defer srv.Close()
			if _, err := testClient(srv.URL, "key").GetSharing(context.Background(), testSharingID); err == nil {
				t.Fatalf("GetSharing accepted %s serving_epoch", name)
			}
		})
	}
}

func TestCreate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/v1/qurls" {
			t.Errorf("expected /v1/qurls, got %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("expected Bearer test-key, got %s", r.Header.Get("Authorization"))
		}

		var input CreateInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if input.TargetURL != "https://example.com" {
			t.Errorf("expected target_url https://example.com, got %s", input.TargetURL)
		}

		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_abc123test",
			"qurl_link":   "https://qurl.link/at_abc123",
			"qurl_site":   "https://r_abc123test.qurl.site",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if got.ResourceID != "r_abc123test" {
		t.Errorf("got ResourceID %q, want %q", got.ResourceID, "r_abc123test")
	}
	if got.QURLLink != "https://qurl.link/at_abc123" {
		t.Errorf("got QURLLink %q, want %q", got.QURLLink, "https://qurl.link/at_abc123")
	}
}

func TestUserAgent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua := r.Header.Get("User-Agent")
		if ua != "qurl-slack/1.0.0" {
			t.Errorf("expected User-Agent 'qurl-slack/1.0.0', got %q", ua)
		}
		apiEnvelope(t, w, map[string]any{
			"plan": "free",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key", WithRetry(0), WithUserAgent("qurl-slack/1.0.0"))
	_, err := c.GetQuota(context.Background())
	if err != nil {
		t.Fatalf("GetQuota: %v", err)
	}
}

func TestGetQuota(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		apiEnvelope(t, w, map[string]any{
			"plan":         "growth",
			"period_start": "2026-03-01T00:00:00Z",
			"period_end":   "2026-03-31T23:59:59Z",
			"usage": map[string]any{
				"active_qurls":  45,
				"qurls_created": 150,
			},
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.GetQuota(context.Background())
	if err != nil {
		t.Fatalf("GetQuota: %v", err)
	}
	if got.Plan != "growth" {
		t.Errorf("got Plan %q, want %q", got.Plan, "growth")
	}
	if got.Usage == nil || got.Usage.ActiveQURLs != 45 {
		t.Errorf("got Usage.ActiveQURLs %v", got.Usage)
	}
}

func TestAPIErrorRFC7807(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		resp := map[string]any{
			"error": map[string]any{
				"type":   "https://api.qurl.link/problems/invalid_request",
				"title":  "Bad Request",
				"status": 400,
				"detail": "The target_url field must be a valid HTTPS URL",
				"code":   "invalid_request",
				"invalid_fields": map[string]string{
					"target_url": "must be a valid HTTPS URL",
				},
			},
			"meta": map[string]string{"request_id": "req_abc"},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	_, err := c.GetQuota(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T: %v", err, err)
	}
	if apiErr.StatusCode != 400 {
		t.Errorf("got status %d, want 400", apiErr.StatusCode)
	}
	if apiErr.Code != "invalid_request" {
		t.Errorf("got code %q, want %q", apiErr.Code, "invalid_request")
	}
	if apiErr.Detail != "The target_url field must be a valid HTTPS URL" {
		t.Errorf("got detail %q", apiErr.Detail)
	}
	if apiErr.RequestID != "req_abc" {
		t.Errorf("got request_id %q, want %q", apiErr.RequestID, "req_abc")
	}
	if apiErr.InvalidFields["target_url"] != "must be a valid HTTPS URL" {
		t.Errorf("got invalid_fields %v", apiErr.InvalidFields)
	}
}

func TestAPIErrorRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		resp := map[string]any{
			"error": map[string]any{
				"title":  "Too Many Requests",
				"status": 429,
				"detail": "Rate limit exceeded",
				"code":   "rate_limited",
			},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	_, err := c.GetQuota(context.Background())

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.RetryAfter != 30 {
		t.Errorf("got RetryAfter %d, want 30", apiErr.RetryAfter)
	}
}

func TestRetryOn503(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := attempts.Add(1)
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		apiEnvelope(t, w, map[string]any{
			"plan": "growth",
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(3),
		// Use very short delays for test speed.
		withDelaysForTest(),
	)
	got, err := c.GetQuota(context.Background())
	if err != nil {
		t.Fatalf("GetQuota after retries: %v", err)
	}
	if got.Plan != "growth" {
		t.Errorf("got Plan %q, want %q", got.Plan, "growth")
	}
	if attempts.Load() != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts.Load())
	}
}

func TestRetryExhausted(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(2),
		withDelaysForTest(),
	)
	_, err := c.GetQuota(context.Background())
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.StatusCode != 502 {
		t.Errorf("got status %d, want 502", apiErr.StatusCode)
	}
	if attempts.Load() != 3 { // 1 initial + 2 retries
		t.Errorf("expected 3 attempts, got %d", attempts.Load())
	}
}

func TestNoRetryOn4xx(t *testing.T) {
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(3),
		withDelaysForTest(),
	)
	_, err := c.GetQuota(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if attempts.Load() != 1 {
		t.Errorf("expected 1 attempt (no retry on 404), got %d", attempts.Load())
	}
}

func TestCreateIdempotencyKeyHeaderSet(t *testing.T) {
	var gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get(HeaderIdempotencyKey)
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_idem_test",
			"qurl_link":   "https://qurl.link/idem",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	_, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		IdempotencyKey: "slack:T123:trig_456",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if gotHeader != "slack:T123:trig_456" {
		t.Errorf("Idempotency-Key header: got %q, want %q", gotHeader, "slack:T123:trig_456")
	}
}

func TestCreateIdempotencyKeyAbsentWhenEmpty(t *testing.T) {
	var headerSeen, headerValue string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Distinguish absent vs empty-string: net/http treats Get on a
		// missing header as "" — so we check the canonical header map
		// directly to know if it was sent at all.
		if vs, ok := r.Header[http.CanonicalHeaderKey(HeaderIdempotencyKey)]; ok {
			headerSeen = "present"
			if len(vs) > 0 {
				headerValue = vs[0]
			}
		}
		apiEnvelope(t, w, map[string]any{"resource_id": "r_no_idem"})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	_, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if headerSeen != "" {
		t.Errorf("Idempotency-Key header should be absent when IdempotencyKey is empty; got value %q", headerValue)
	}
}

func TestCreateBodyByteIdenticalWithAndWithoutIdempotencyKey(t *testing.T) {
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		bodies = append(bodies, b)
		apiEnvelope(t, w, map[string]any{"resource_id": "r_body_test"})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"}); err != nil {
		t.Fatalf("Create #1: %v", err)
	}
	if _, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		IdempotencyKey: "slack:T999:trig_xyz",
	}); err != nil {
		t.Fatalf("Create #2: %v", err)
	}

	if len(bodies) != 2 {
		t.Fatalf("expected 2 bodies, got %d", len(bodies))
	}
	if !bytes.Equal(bodies[0], bodies[1]) {
		t.Errorf("request bodies should be byte-identical regardless of IdempotencyKey (json:\"-\" tag).\n#1: %s\n#2: %s", bodies[0], bodies[1])
	}
}

func TestCreateIdempotencyKeyPreservedAcrossRetry(t *testing.T) {
	var attempts atomic.Int32
	// Synchronize the slice append explicitly even though the client
	// serializes attempts (next httpClient.Do happens-after the previous
	// response is fully read). The mutex preserves correctness if any
	// future refactor breaks that serialization invariant — and keeps
	// `go test -race` clean on platforms where the implicit
	// happens-before is harder for the race detector to see.
	var mu sync.Mutex
	var sawKeyOnAttempts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		mu.Lock()
		sawKeyOnAttempts = append(sawKeyOnAttempts, r.Header.Get(HeaderIdempotencyKey))
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		apiEnvelope(t, w, map[string]any{"resource_id": "r_retry_idem"})
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(3),
		withDelaysForTest(),
	)
	_, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		IdempotencyKey: "slack:T1:trig_retry",
	})
	if err != nil {
		t.Fatalf("Create after retries: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i, k := range sawKeyOnAttempts {
		if k != "slack:T1:trig_retry" {
			t.Errorf("attempt %d: Idempotency-Key got %q, want %q", i+1, k, "slack:T1:trig_retry")
		}
	}
}

func TestCreateIdempotencyKeyTooLong(t *testing.T) {
	// Server should never be hit — fail-fast is the contract.
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	tooLong := strings.Repeat("a", MaxIdempotencyKeyLength+1)
	_, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		IdempotencyKey: tooLong,
	})
	if !errors.Is(err, ErrIdempotencyKeyTooLong) {
		t.Fatalf("expected ErrIdempotencyKeyTooLong, got %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("server should not be hit on too-long key; got %d hits", hits.Load())
	}
}

func TestCreateIdempotencyKeyAtMaxBoundary(t *testing.T) {
	// Boundary case split out from the over-cap test so a future
	// regression on the boundary points at this test name directly.
	atMax := strings.Repeat("b", MaxIdempotencyKeyLength)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(HeaderIdempotencyKey); got != atMax {
			t.Errorf("header got len=%d, want %q (len=%d)", len(got), atMax, len(atMax))
		}
		apiEnvelope(t, w, map[string]any{"resource_id": "r_boundary"})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		IdempotencyKey: atMax,
	}); err != nil {
		t.Errorf("at-max boundary (%d bytes exactly): unexpected error %v", MaxIdempotencyKeyLength, err)
	}
}

func TestValidateIdempotencyKey(t *testing.T) {
	// Direct unit test on the validator — protects the contract from a
	// future refactor (e.g. someone adds a min-length check that breaks
	// the empty-key-is-valid path) without going through the full
	// httptest+Create round-trip every assertion.
	cases := []struct {
		name string
		key  string
		want error
	}{
		{"empty (no header)", "", nil},
		{"single ASCII char", "a", nil},
		{"sha256-hex (Slack canonical)", strings.Repeat("0123456789abcdef", 4), nil}, // 64 chars
		{"max-length boundary", strings.Repeat("x", MaxIdempotencyKeyLength), nil},
		{"internal space accepted", "key with spaces", nil},
		{"leading space rejected (would be trimmed by OWS)", " abc", ErrIdempotencyKeyInvalid},
		{"trailing space rejected (would be trimmed by OWS)", "abc ", ErrIdempotencyKeyInvalid},
		{"leading tab rejected (would be trimmed by OWS)", "\tabc", ErrIdempotencyKeyInvalid},
		{"trailing tab rejected (would be trimmed by OWS)", "abc\t", ErrIdempotencyKeyInvalid},
		{"one byte over cap", strings.Repeat("x", MaxIdempotencyKeyLength+1), ErrIdempotencyKeyTooLong},
		{"CR injection", "abc\rdef", ErrIdempotencyKeyInvalid},
		{"LF injection", "abc\ndef", ErrIdempotencyKeyInvalid},
		{"NUL byte", "abc\x00def", ErrIdempotencyKeyInvalid},
		{"non-ASCII", "abc\xc3\xa9def", ErrIdempotencyKeyInvalid}, // é
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateIdempotencyKey(tc.key)
			if !errors.Is(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCreateIdempotencyKeyRejectsInvalidBytes(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := testClient(srv.URL, "test-key")

	cases := []struct {
		name string
		key  string
	}{
		{"CR injection", "slack:T1:abc\rfoo"},
		{"LF injection", "slack:T1:abc\nfoo"},
		{"CRLF injection", "slack:T1:abc\r\nfoo"},
		{"NUL byte", "slack:T1:abc\x00foo"},
		{"DEL byte", "slack:T1:abc\x7ffoo"},
		{"low control", "slack:T1:abc\x01foo"},
		{"non-ASCII (emoji)", "slack:T1:abc\xf0\x9f\x9a\x80foo"}, // 🚀
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.Create(context.Background(), &CreateInput{
				TargetURL:      "https://example.com",
				IdempotencyKey: tc.key,
			})
			if !errors.Is(err, ErrIdempotencyKeyInvalid) {
				t.Errorf("got %v, want ErrIdempotencyKeyInvalid", err)
			}
		})
	}
	if hits.Load() != 0 {
		t.Errorf("server should not be hit on invalid-byte keys; got %d hits", hits.Load())
	}
}

func TestCreateIdempotencyKeyAcceptsValidBytes(t *testing.T) {
	// Inverse-contract tests: anything outside the reject set must
	// reach the wire unchanged. Split out from RejectsInvalidBytes so
	// "rejects" actually means rejects (no positive cases hidden in
	// the same parent test).
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get(HeaderIdempotencyKey)
		apiEnvelope(t, w, map[string]any{"resource_id": "r_valid"})
	}))
	defer srv.Close()
	c := testClient(srv.URL, "test-key")

	t.Run("all printable ASCII 0x21-0x7E (excluding boundary space)", func(t *testing.T) {
		// Skip 0x20 (space) here because it's only valid mid-key —
		// validator rejects it as the first or last byte (RFC 7230
		// OWS would trim it on the wire). Mid-key space is covered
		// by the "internal space" subtest below.
		var b strings.Builder
		for byteVal := byte(0x21); byteVal <= 0x7E; byteVal++ {
			b.WriteByte(byteVal)
		}
		want := b.String()
		if _, err := c.Create(context.Background(), &CreateInput{
			TargetURL:      "https://example.com",
			IdempotencyKey: want,
		}); err != nil {
			t.Errorf("unexpected error %v", err)
		}
		if gotKey != want {
			t.Errorf("header drift: got %q, want %q", gotKey, want)
		}
	})

	t.Run("internal space accepted and preserved", func(t *testing.T) {
		// Mid-key space is permitted; only boundary whitespace
		// triggers OWS-trim by the wire.
		want := "key with spaces"
		if _, err := c.Create(context.Background(), &CreateInput{
			TargetURL:      "https://example.com",
			IdempotencyKey: want,
		}); err != nil {
			t.Errorf("unexpected error %v", err)
		}
		if gotKey != want {
			t.Errorf("header drift: got %q, want %q", gotKey, want)
		}
	})

	t.Run("internal tab accepted and preserved", func(t *testing.T) {
		// Mid-key tab is permitted by the validator; pin it.
		want := "key\twith\ttabs"
		if _, err := c.Create(context.Background(), &CreateInput{
			TargetURL:      "https://example.com",
			IdempotencyKey: want,
		}); err != nil {
			t.Errorf("unexpected error %v", err)
		}
		if gotKey != want {
			t.Errorf("header drift: got %q, want %q", gotKey, want)
		}
	})
}

// TestListResourcesLimitClamp fences the defensive client-side clamp:
// a caller passing Limit > 100 (server max) gets the request fired at
// limit=100 rather than letting the server return a 400. The clamp
// is a boundary check, not a transform — Limit=0 still falls back to
// the server default by omitting the param.
func TestListResourcesLimitClamp(t *testing.T) {
	cases := []struct {
		name     string
		inLimit  int
		wantSent string // "" means the param must not be set
	}{
		{name: "below max passes through", inLimit: 50, wantSent: "50"},
		{name: "at max passes through", inLimit: 100, wantSent: "100"},
		{name: "above max clamps to 100", inLimit: 500, wantSent: "100"},
		{name: "zero omits param", inLimit: 0, wantSent: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := r.URL.Query().Get("limit")
				if got != tc.wantSent {
					t.Errorf("limit query param: got %q, want %q", got, tc.wantSent)
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{},
					"meta": map[string]string{"request_id": "req_test"},
				}); err != nil {
					t.Fatalf("encode: %v", err)
				}
			}))
			defer srv.Close()

			c := testClient(srv.URL, "test-key")
			if _, err := c.ListResources(context.Background(), ListResourcesInput{Limit: tc.inLimit}); err != nil {
				t.Fatalf("ListResources: %v", err)
			}
		})
	}
}

func TestListResourcesSlugFilter(t *testing.T) {
	const slug = "prod-dashboard"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("slug"); got != slug {
			t.Errorf("slug query param: got %q, want %q", got, slug)
		}
		if r.URL.Query().Get("limit") != "" || r.URL.Query().Get("cursor") != "" {
			t.Errorf("unexpected pagination params for slug lookup: %v", r.URL.Query())
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{
				"resource_id": "r_prod_dash01",
				"type":        ResourceTypeTunnel,
				"slug":        slug,
				"status":      StatusActive,
			}},
			"meta": map[string]string{"request_id": "req_test"},
		}); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	out, err := c.ListResources(context.Background(), ListResourcesInput{Slug: slug})
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	if len(out.Resources) != 1 || out.Resources[0].Slug != slug {
		t.Fatalf("resources = %+v, want one slug match", out.Resources)
	}
}

// TestCreatePathIsPlural pins the canonical /v1/qurls path as a named
// regression assertion. TestCreate already asserts the path generically
// at line 57; the value of this test is the explicit name — any future
// "let me just rename it back" change surfaces by the regression-pin
// test name, not by an unrelated TestCreate failure. PR #176 fixed the
// original singular `/v1/qurl` bug in production.
func TestCreatePathIsPlural(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_path_test",
			"qurl_link":   "https://qurl.link/path",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if gotPath != "/v1/qurls" {
		t.Errorf("expected /v1/qurls (plural), got %q", gotPath)
	}
}

func TestCreateResourceIDFlow(t *testing.T) {
	// When ResourceID is set, Create hits the resource-scoped mint
	// endpoint (POST /v1/resources/{id}/qurls). The id rides in the
	// URL path, so the request body MUST NOT carry resource_id or
	// target_url — qURL service's CreateQurlForResourceRequest schema
	// has neither (the path identifies the resource).
	var gotPath string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceID,
			"qurl_link":   "https://qurl.link/at_existing",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{ResourceID: testResourceID}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if got, want := gotPath, "/v1/resources/"+testResourceID+"/qurls"; got != want {
		t.Errorf("path: got %q, want %q", got, want)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v (body=%s)", err, gotBody)
	}
	if _, ok := raw["resource_id"]; ok {
		t.Errorf("resource_id must NOT appear in body (rides in URL path); body=%s", gotBody)
	}
	if _, ok := raw["target_url"]; ok {
		t.Errorf("target_url must NOT appear in body on resource-scoped mint; body=%s", gotBody)
	}
	// A tunnel defaults an omitted one_time_use to true, so false is sent.
	if got, ok := raw["one_time_use"]; !ok || got != false {
		t.Errorf("one_time_use = %v (present %v), want an explicit false; body=%s", got, ok, gotBody)
	}
}

func TestAccessRules(t *testing.T) {
	t.Parallel()
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		apiEnvelope(t, w, map[string]any{
			"account_id": "acct", "version": 3, "built_ins": []any{},
			"items": []any{
				map[string]any{"id": "r1", "name": "Team only", "mode": "public", "link_limits": map[string]any{"expires_in": "1h"}},
				map[string]any{"id": "r2", "name": "Newer", "mode": "public", "future": true},
			},
		})
	}))
	defer srv.Close()

	rules, err := testClient(srv.URL, "test-key").AccessRules(context.Background())
	if err != nil {
		t.Fatalf("AccessRules: %v", err)
	}
	if gotPath != "GET /v1/me/access-rules" {
		t.Errorf("request = %q", gotPath)
	}
	if len(rules) != 2 || rules[0].Name != "Team only" || rules[0].LinkLimits == nil || rules[0].LinkLimits.ExpiresIn != "1h" || rules[0].HasUnknownFields() || !rules[1].HasUnknownFields() {
		t.Errorf("rules = %+v", rules)
	}
}

func TestAccessRulesEmptyItems(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		apiEnvelope(t, w, map[string]any{"account_id": "acct", "version": 0, "items": []any{}})
	}))
	defer srv.Close()

	rules, err := testClient(srv.URL, "test-key").AccessRules(context.Background())
	if err != nil || rules == nil || len(rules) != 0 {
		t.Fatalf("AccessRules = %v, %v; want an empty list", rules, err)
	}
}

func TestAccessRulesMissingItems(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		apiEnvelope(t, w, map[string]any{"account_id": "acct", "version": 0})
	}))
	defer srv.Close()

	if _, err := testClient(srv.URL, "test-key").AccessRules(context.Background()); !errors.Is(err, ErrInvalidAccessRules) {
		t.Fatalf("err = %v, want ErrInvalidAccessRules", err)
	}
}

func TestCreateTargetURLOnlyOmitsResourceID(t *testing.T) {
	// Mirror of the ResourceID-only test: a TargetURL-only call must
	// not emit `resource_id` on the wire. Pin the omitempty contract
	// in both directions so a future `,omitempty` removal trips here.
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{"resource_id": "r_url_only"})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got, ok := raw["target_url"]; !ok || got != "https://example.com" {
		t.Errorf("target_url should be present and set; got %v", got)
	}
	if _, ok := raw["resource_id"]; ok {
		t.Errorf("resource_id must be omitted when empty; body=%s", gotBody)
	}
	// Only the resource mint always sends one_time_use.
	if _, ok := raw["one_time_use"]; ok {
		t.Errorf("one_time_use false must stay omitted on a target-URL mint; body=%s", gotBody)
	}
}

// TestCreateSessionDurationOnWire pins that CreateInput.SessionDuration
// serializes as `session_duration` on both create wire shapes — the direct
// `/v1/qurls` body (target_url form) and the resource-scoped
// `/v1/resources/{id}/qurls` body — and that it omits when empty.
func TestCreateSessionDurationOnWire(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input CreateInput
	}{
		{"target_url form", CreateInput{TargetURL: "https://example.com", SessionDuration: "1h"}},
		{"resource_id form", CreateInput{ResourceID: "r_tunnel", SessionDuration: "1h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBody, _ = io.ReadAll(r.Body)
				apiEnvelope(t, w, map[string]any{"resource_id": "r_x"})
			}))
			defer srv.Close()
			c := testClient(srv.URL, "test-key")
			if _, err := c.Create(context.Background(), &tc.input); err != nil {
				t.Fatalf("Create: %v", err)
			}
			var raw map[string]any
			if err := json.Unmarshal(gotBody, &raw); err != nil {
				t.Fatalf("unmarshal body: %v", err)
			}
			if got, _ := raw["session_duration"].(string); got != "1h" {
				t.Errorf("session_duration = %v, want \"1h\"; body=%s", raw["session_duration"], gotBody)
			}
		})
	}
}

func TestCreateForPublicResourceID(t *testing.T) {
	const publicResourceID = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEN4yvBX3yjAvYl9qagkStIWB1ie2gp_LF2Jy0w5AdxXefsTNLn9nrOlA4umKRiIQeGfvad9OFVoWa3PAIxcy4qg"
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		apiEnvelope(t, w, map[string]any{"resource_id": publicResourceID})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{ResourceID: publicResourceID}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	wantPath := "/v1/resources/" + publicResourceID + "/qurls"
	if gotPath != wantPath {
		t.Fatalf("request path = %q, want %q", gotPath, wantPath)
	}
}

// TestCreateSessionDurationOmittedWhenEmpty pins the omitempty contract so a
// zero SessionDuration inherits the server/plan default rather than forcing 0.
func TestCreateSessionDurationOmittedWhenEmpty(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		apiEnvelope(t, w, map[string]any{"resource_id": "r_x"})
	}))
	defer srv.Close()
	c := testClient(srv.URL, "test-key")
	if _, err := c.Create(context.Background(), &CreateInput{TargetURL: "https://example.com"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if _, ok := raw["session_duration"]; ok {
		t.Errorf("session_duration must be omitted when empty; body=%s", gotBody)
	}
}

// TestCreateLabelOnWire pins that CreateInput.Label serializes as `label`
// (not `description`) on both create wire shapes — a regression guard for
// sending the wrong create field. See CreateInput.Label for the wire-field
// rationale.
// TODO(upstream-rebrand): keep aligned with qurl-service's openapi.
func TestCreateLabelOnWire(t *testing.T) {
	const wantLabel = "Alice from Acme"
	for _, tc := range []struct {
		name  string
		input CreateInput
	}{
		{"target_url form", CreateInput{TargetURL: "https://example.com", Label: wantLabel}},
		{"resource_id form", CreateInput{ResourceID: "r_tunnel", Label: wantLabel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBody, _ = io.ReadAll(r.Body)
				apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
			}))
			defer srv.Close()
			c := testClient(srv.URL, "test-key")
			if _, err := c.Create(context.Background(), &tc.input); err != nil {
				t.Fatalf("Create: %v", err)
			}
			var raw map[string]any
			if err := json.Unmarshal(gotBody, &raw); err != nil {
				t.Fatalf("unmarshal body: %v", err)
			}
			if got, _ := raw["label"].(string); got != wantLabel {
				t.Errorf("label = %v, want %q; body=%s", raw["label"], wantLabel, gotBody)
			}
			if _, ok := raw["description"]; ok {
				t.Errorf("create body must not send `description` (use `label`); body=%s", gotBody)
			}
		})
	}
}

// TestCreateTargetURLAndResourceIDMutuallyExclusive pins the client-side
// fail-fast for the both-populated case. Mirror of the symmetric guard in
// UpdateResource for (Alias, ClearAlias). Closes the third leg of the
// omitempty + exclusivity contract — the two valid shapes are pinned by
// TestCreateResourceIDFlow / TestCreateTargetURLOnlyOmitsResourceID, and
// this test pins the invalid combination.
func TestCreateTargetURLAndResourceIDMutuallyExclusive(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.Create(context.Background(), &CreateInput{
		TargetURL:  "https://example.com",
		ResourceID: testResourceID,
	})
	if !errors.Is(err, ErrCreateTargetResourceExclusive) {
		t.Fatalf("expected ErrCreateTargetResourceExclusive, got %v", err)
	}
}

// TestCreateNeitherTargetURLNorResourceIDRejected pins the client-side
// fail-fast for the both-empty case (companion to the both-populated test).
// Without a target on either field the server can't bind the qURL to
// anything; failing fast saves a 400 round-trip.
func TestCreateNeitherTargetURLNorResourceIDRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.Create(context.Background(), &CreateInput{})
	if !errors.Is(err, ErrCreateRequiresTarget) {
		t.Fatalf("expected ErrCreateRequiresTarget, got %v", err)
	}
}

func TestCreateNilInputRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.Create(context.Background(), nil)
	if !errors.Is(err, ErrCreateRequiresTarget) {
		t.Fatalf("expected ErrCreateRequiresTarget, got %v", err)
	}
}

// TestCreateNoTargetBeatsInvalidIdempotencyKey pins the validation
// order in Create: target presence (a structural error) is checked
// before the idempotency-key bytes (a request-decoration error). A
// caller missing both should learn about the missing target first;
// the error is the more actionable of the two. Symmetric with
// TestUpdateResourceEmptyAliasPlusClearAliasReportsExclusivityFirst.
func TestCreateNoTargetBeatsInvalidIdempotencyKey(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.Create(context.Background(), &CreateInput{
		// No TargetURL, no ResourceID, AND a key with a control byte
		// (would also fail validateIdempotencyKey). Target check runs
		// first.
		IdempotencyKey: "bad\nkey",
	})
	if !errors.Is(err, ErrCreateRequiresTarget) {
		t.Fatalf("expected ErrCreateRequiresTarget (target-presence beats idempotency), got %v", err)
	}
}

// TestCreateBothPopulatedBeatsInvalidIdempotencyKey is the both-populated
// counterpart of the both-empty validation-order test. The exclusivity
// error (a structural error) should fire before the idempotency-key
// validation (a request-decoration error). Pinning both directions
// ensures a future reorder of guards trips a test.
func TestCreateBothPopulatedBeatsInvalidIdempotencyKey(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.Create(context.Background(), &CreateInput{
		TargetURL:      "https://example.com",
		ResourceID:     testResourceID,
		IdempotencyKey: "bad\nkey",
	})
	if !errors.Is(err, ErrCreateTargetResourceExclusive) {
		t.Fatalf("expected ErrCreateTargetResourceExclusive (exclusivity beats idempotency), got %v", err)
	}
}

// --- Resource methods ---

func TestCreateResource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/v1/resources" {
			t.Errorf("expected /v1/resources, got %s", r.URL.Path)
		}
		var input CreateResourceInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if input.TargetURL != testTargetURL {
			t.Errorf("got TargetURL %q", input.TargetURL)
		}
		if input.Alias != testAlias {
			t.Errorf("got Alias %q, want %q", input.Alias, testAlias)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceIDAlt,
			"target_url":  testTargetURL,
			"alias":       testAlias,
			"type":        ResourceTypeURL,
			"status":      StatusActive,
			"updated_at":  "2026-05-10T07:30:00Z",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateResource(context.Background(), &CreateResourceInput{
		TargetURL: testTargetURL,
		Alias:     testAlias,
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if got.ResourceID != testResourceIDAlt {
		t.Errorf("got ResourceID %q", got.ResourceID)
	}
	if got.Alias != testAlias {
		t.Errorf("got Alias %q, want %q", got.Alias, testAlias)
	}
	// Pin Status decoding — confirms the response shape from
	// qurl-service/api/openapi.yaml ResourceData.status round-trips.
	if got.Status != StatusActive {
		t.Errorf("got Status %q, want %q", got.Status, StatusActive)
	}
	// Pin UpdatedAt decoding — time.Time + omitzero round-trip. The
	// non-zero check confirms the field decoded; year/month assertion
	// catches a future timezone-parsing regression.
	if got.UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt should be populated when present on the wire")
	}
	if got.UpdatedAt.Year() != 2026 || got.UpdatedAt.Month() != 5 {
		t.Errorf("UpdatedAt: got %v, want 2026-05-...", got.UpdatedAt)
	}
}

// TestCreateResourceURLTypeExplicit pins the explicit Type=ResourceTypeURL
// branch of the validator switch. The empty-Type and Type=tunnel branches
// have dedicated tests; this fills the middle case.
func TestCreateResourceURLTypeExplicit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input CreateResourceInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if input.Type != ResourceTypeURL {
			t.Errorf("got Type %q, want %q", input.Type, ResourceTypeURL)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_url_explicit",
			"target_url":  testTargetURL,
			"type":        ResourceTypeURL,
			"status":      StatusActive,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Type:      ResourceTypeURL,
		TargetURL: testTargetURL,
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if got.Type != ResourceTypeURL {
		t.Errorf("got Type %q, want %q", got.Type, ResourceTypeURL)
	}
}

// TestCreateResourceUnknownTypePassesThrough pins the forward-compat
// default branch in the TargetURL validator: an unknown Type value
// should pass through to the server, which is the authority on type
// validation. Keeps the client release-independent of new ResourceType
// values added to the qurl-service OpenAPI surface.
func TestCreateResourceUnknownTypePassesThrough(t *testing.T) {
	const futureType = "webhook"
	var sawRequest bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawRequest = true
		var input CreateResourceInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if input.Type != futureType {
			t.Errorf("got Type %q, want %q", input.Type, futureType)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_future",
			"type":        futureType,
			"status":      StatusActive,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Type: futureType,
	}); err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if !sawRequest {
		t.Fatal("server should have seen the request (unknown type must pass through)")
	}
}

func TestCreateResourceNilInputRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.CreateResource(context.Background(), nil)
	if !errors.Is(err, ErrCreateResourceNilInput) {
		t.Fatalf("expected ErrCreateResourceNilInput, got %v", err)
	}
}

// TestCreateResourceEmptyTargetURLRejected pins the client-side fail-fast
// when TargetURL is missing — without it the server can't compute the
// `(owner_id, target_url_hash)` idempotency key. Companion to the nil-input
// test.
func TestCreateResourceEmptyTargetURLRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Alias: testAlias,
	})
	if !errors.Is(err, ErrCreateResourceRequiresTargetURL) {
		t.Fatalf("expected ErrCreateResourceRequiresTargetURL, got %v", err)
	}
}

// TestCreateResourceTunnelTypeAcceptsEmptyTargetURL pins the tunnel
// branch of the TargetURL validator. The doc on
// CreateResourceInput.Type says TargetURL is ignored when type=tunnel;
// this test ensures the client doesn't reject the request before it
// reaches the server.
func TestCreateResourceTunnelTypeAcceptsEmptyTargetURL(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_tunnel01",
			"type":        ResourceTypeTunnel,
			"status":      StatusActive,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Type: ResourceTypeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if got.Type != ResourceTypeTunnel {
		t.Errorf("got Type %q, want %q", got.Type, ResourceTypeTunnel)
	}
	// Pin wire elision — `target_url` must be absent from the JSON
	// payload entirely (not serialized as `""`). Mirrors the
	// TestCreateResourceIDFlow pattern so a future `,omitempty`
	// removal on TargetURL trips here.
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got := raw["type"]; got != ResourceTypeTunnel {
		t.Errorf("type: got %v, want %q", got, ResourceTypeTunnel)
	}
	if _, ok := raw["target_url"]; ok {
		t.Errorf("target_url must be omitted on tunnel creates; body=%s", gotBody)
	}
}

func TestCreateResourceTunnelFindOrCreateSlug(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id":          "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE2cTVv5_3eeYCcLLq5ROYCqcmY50HiKZ9ATglIkPnCji1E_S63UMtXba1moR8-Q6EV7oM6zwwh9_j2CDujzXvLA",
			"connector_routing_id": "c-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"type":                 ResourceTypeTunnel,
			"slug":                 testTunnelSlug,
			"status":               StatusActive,
			"knock_resource_id":    "qurl-tunnel-server",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Type:         ResourceTypeTunnel,
		Slug:         testTunnelSlug,
		FindOrCreate: true,
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if got.Slug != testTunnelSlug {
		t.Errorf("Slug = %q, want %s", got.Slug, testTunnelSlug)
	}
	if got.KnockResourceID != "qurl-tunnel-server" {
		t.Errorf("KnockResourceID = %q, want qurl-tunnel-server", got.KnockResourceID)
	}
	if got.ConnectorRoutingID != "c-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("ConnectorRoutingID = %q, want routing ID", got.ConnectorRoutingID)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if raw["slug"] != testTunnelSlug || raw["find_or_create"] != true {
		t.Errorf("body = %s, want slug + find_or_create", gotBody)
	}
}

// TestCreateResourceTunnelTypeRejectsTargetURL pins the inverse of
// TestCreateResourceTunnelTypeAcceptsEmptyTargetURL — a tunnel resource
// with a non-empty TargetURL is almost always a stale field from
// copy-pasted literals; failing fast yields a clearer error than a
// silent server-side discard.
func TestCreateResourceTunnelTypeRejectsTargetURL(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.CreateResource(context.Background(), &CreateResourceInput{
		Type:      ResourceTypeTunnel,
		TargetURL: testTargetURL,
	})
	if !errors.Is(err, ErrCreateResourceTunnelRejectsTargetURL) {
		t.Fatalf("expected ErrCreateResourceTunnelRejectsTargetURL, got %v", err)
	}
}

func TestCreateAPIKeyConnectorEnrollmentToken(t *testing.T) {
	var gotHeader string
	var gotWire map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/api-keys" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotHeader = r.Header.Get(HeaderIdempotencyKey)
		if err := json.NewDecoder(r.Body).Decode(&gotWire); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"key_id":     "key_abc123DEF456",
			"api_key":    "lv_live_secret",
			"name":       testTunnelSlug + " enrollment",
			"scopes":     []string{"qurl:agent", "qurl:write"},
			"status":     StatusActive,
			"kind":       CredentialKindEnrollmentToken,
			"target":     CredentialTargetConnector,
			"claims":     []map[string]string{{"type": CredentialClaimTypeConnector, "id": testTunnelSlug}},
			"expires_at": "2026-05-28T00:00:00Z",
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateAPIKey(context.Background(), &CreateAPIKeyInput{
		Name:           testTunnelSlug + " enrollment",
		Kind:           CredentialKindEnrollmentToken,
		Target:         CredentialTargetConnector,
		Claims:         []CredentialClaim{{Type: CredentialClaimTypeConnector, ID: testTunnelSlug}},
		ExpiresIn:      "24h",
		IdempotencyKey: "bootstrap-key-12345678901234567890",
	})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if gotHeader != "bootstrap-key-12345678901234567890" {
		t.Errorf("Idempotency-Key = %q", gotHeader)
	}
	if gotWire["kind"] != CredentialKindEnrollmentToken || gotWire["target"] != CredentialTargetConnector {
		t.Errorf("body = %+v, want connector enrollment fields", gotWire)
	}
	for _, legacy := range []string{"key_type", "tunnel_slug", "scopes", "purpose"} {
		if _, ok := gotWire[legacy]; ok {
			t.Errorf("body contained retired %s field: %+v", legacy, gotWire)
		}
	}
	// Type-check each step so a wrong-shaped body reports a readable failure
	// rather than panicking the test binary on the assertion itself.
	claims, ok := gotWire["claims"].([]any)
	if !ok || len(claims) != 1 {
		t.Fatalf("body claims = %v, want exactly one claim; body=%+v", gotWire["claims"], gotWire)
	}
	claim, ok := claims[0].(map[string]any)
	if !ok {
		t.Fatalf("body claims[0] = %v, want a JSON object; body=%+v", claims[0], gotWire)
	}
	if claim["type"] != CredentialClaimTypeConnector || claim["id"] != testTunnelSlug {
		t.Errorf("body claim = %+v, want {type:%q, id:%q}", claim, CredentialClaimTypeConnector, testTunnelSlug)
	}
	if got.APIKey != "lv_live_secret" || got.Kind != CredentialKindEnrollmentToken || got.Target != CredentialTargetConnector || len(got.Claims) != 1 || got.Claims[0].ID != testTunnelSlug {
		t.Errorf("decoded key = %+v", got)
	}
	if got.ExpiresAt == nil {
		t.Fatal("ExpiresAt should decode")
	}
}

// TestCreateAPIKeyMissingKindRejected pins the client-side fail-fast for the
// kind-first contract: `kind` is required server-side, so a caller that omits
// it would otherwise learn from an opaque 400. Asserts no HTTP request is
// issued — the guard must run before the round-trip, not after it.
func TestCreateAPIKeyMissingKindRejected(t *testing.T) {
	t.Parallel()

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits++
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	// Table without t.Run: the shared hits counter below is only meaningful if
	// every case has already run, and parallel subtests would race it.
	for _, tc := range []struct {
		name string
		kind string
	}{
		{"empty", ""},
		{"whitespace only", " \t "},
	} {
		_, err := c.CreateAPIKey(context.Background(), &CreateAPIKeyInput{
			Name: "connector enrollment",
			Kind: tc.kind,
		})
		if !errors.Is(err, ErrCreateAPIKeyMissingKind) {
			t.Errorf("%s kind: expected ErrCreateAPIKeyMissingKind, got %v", tc.name, err)
		}
	}
	if hits != 0 {
		t.Errorf("guard must fail before the round-trip; server saw %d requests", hits)
	}
}

// TestCreateAPIKeyMissingKindBeatsInvalidIdempotencyKey pins the validation
// order: kind presence (a structural error) is checked before the
// idempotency-key bytes (a request-decoration error). Mirrors
// TestCreateNoTargetBeatsInvalidIdempotencyKey on the qURL-create path.
func TestCreateAPIKeyMissingKindBeatsInvalidIdempotencyKey(t *testing.T) {
	t.Parallel()

	c := testClient("http://example.invalid", "test-key")
	_, err := c.CreateAPIKey(context.Background(), &CreateAPIKeyInput{
		Name: "connector enrollment",
		// No Kind AND a key with a control byte (would also fail
		// validateIdempotencyKey). The kind check runs first.
		IdempotencyKey: "bad\nkey",
	})
	if !errors.Is(err, ErrCreateAPIKeyMissingKind) {
		t.Fatalf("expected ErrCreateAPIKeyMissingKind (kind beats idempotency), got %v", err)
	}
}

// TestCreateAPIKeyNilInputBeatsMissingKind completes the guard-ordering set:
// a nil input is reported as nil, not as a missing kind.
func TestCreateAPIKeyNilInputBeatsMissingKind(t *testing.T) {
	t.Parallel()

	c := testClient("http://example.invalid", "test-key")
	if _, err := c.CreateAPIKey(context.Background(), nil); !errors.Is(err, ErrCreateAPIKeyNilInput) {
		t.Fatalf("expected ErrCreateAPIKeyNilInput, got %v", err)
	}
}

func TestRevokeAPIKey(t *testing.T) {
	var gotMethod string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if err := c.RevokeAPIKey(context.Background(), " \tkey_Aa0123456789\n"); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/v1/api-keys/key_Aa0123456789" {
		t.Fatalf("request = %s %s, want DELETE /v1/api-keys/key_Aa0123456789", gotMethod, gotPath)
	}
}

func TestRevokeAPIKeyReturnsAPIErrorOnFailure(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/api-keys/key_Zz9876543210" {
			t.Fatalf("request = %s %s, want DELETE /v1/api-keys/key_Zz9876543210", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"title":"not found","status":404,"detail":"key already gone"}}`))
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	err := c.RevokeAPIKey(context.Background(), "key_Zz9876543210")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("RevokeAPIKey error = %v, want APIError", err)
	}
	if apiErr.StatusCode != http.StatusNotFound || apiErr.Detail != "key already gone" {
		t.Fatalf("APIError = %+v, want 404 key already gone", apiErr)
	}
}

func TestRevokeAPIKeyRejectsMalformedIDsBeforeHTTP(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	c := testClient(srv.URL, "test-key")
	for _, id := range []string{"k_123456789012", "key_", "key_12345678901", "key_1234567890123", "KEY_Aa0123456789", "key_Aa012345678/", "key_Aa012345678?", "key_Aa012345678#", "key_Aa012345678%", "key_Aa012345678_", "key_Aa012345678-", "key_Aa012345678é", "key_Aa012345678\n9", "../key_Aa0123456789", "lv_live_synthetic"} {
		if err := c.RevokeAPIKey(context.Background(), id); !errors.Is(err, ErrRevokeAPIKeyInvalidID) {
			t.Errorf("invalid id unexpectedly accepted: %q, error %v", id, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("malformed IDs made %d HTTP requests", requests.Load())
	}
}

func TestRevokeAPIKeyRejectsEmptyID(t *testing.T) {
	c := testClient("https://qurl.invalid", "test-key")
	if err := c.RevokeAPIKey(context.Background(), " \t "); !errors.Is(err, ErrRevokeAPIKeyEmptyID) {
		t.Fatalf("RevokeAPIKey empty id error = %v, want ErrRevokeAPIKeyEmptyID", err)
	}
}

func TestDeleteResource(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if err := c.DeleteResource(context.Background(), "r_abc123test"); err != nil {
		t.Fatalf("DeleteResource: %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/v1/resources/r_abc123test" {
		t.Fatalf("request = %s %s, want DELETE /v1/resources/r_abc123test", gotMethod, gotPath)
	}
}

func TestGetResourceDecodesDetailEnvelope(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/resources/r_abc123test" {
			t.Errorf("request = %s %s, want GET /v1/resources/r_abc123test", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		apiEnvelope(t, w, clienttest.ResourceDetailData("r_abc123test", ResourceTypeTunnel, testTunnelSlug))
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.GetResource(context.Background(), "r_abc123test")
	if err != nil {
		t.Fatalf("GetResource: %v", err)
	}
	if got.ResourceID != "r_abc123test" || got.Type != ResourceTypeTunnel || got.Slug != testTunnelSlug {
		t.Fatalf("GetResource = %+v, want tunnel r_abc123test with slug %s", got, testTunnelSlug)
	}
}

func TestGetResourceRejectsMissingOrMismatchedResource(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body    string
		wantErr string
	}{
		"absent data": {`{"meta":{}}`, "has no resource"},
		"null data":   {`{"data":null}`, "has no resource"},
		"missing":     {`{"data":{"qurls":[]}}`, "has no resource"},
		// The pre-fix client decoded this flat shape; the service never sends it.
		"legacy flat": {`{"data":{"resource_id":"r_abc123test","type":"tunnel"}}`, "has no resource"},
		"blank type":  {`{"data":{"resource":{"resource_id":"r_abc123test","type":" "}}}`, "has no type"},
		"mismatch":    {`{"data":{"resource":{"resource_id":"r_other","type":"tunnel"}}}`, "identity does not match"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := testClient(srv.URL, "test-key").GetResource(context.Background(), "r_abc123test")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("GetResource err = %v, want %q", err, tc.wantErr)
			}
			// Callers route *APIError to status-specific replies; drift must not look like one.
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				t.Errorf("GetResource err = %v is an *APIError, want a plain contract error", err)
			}
		})
	}
}

func TestDeleteResourceReturnsAPIErrorOnFailure(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/resources/r_missing0001" {
			t.Fatalf("request = %s %s, want DELETE /v1/resources/r_missing0001", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"title":"not found","status":404,"detail":"resource already revoked"}}`))
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	err := c.DeleteResource(context.Background(), "r_missing0001")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("DeleteResource error = %v, want APIError", err)
	}
	if apiErr.StatusCode != http.StatusNotFound || apiErr.Detail != "resource already revoked" {
		t.Fatalf("APIError = %+v, want 404 resource already revoked", apiErr)
	}
}

func TestDeleteResourceRejectsEmptyID(t *testing.T) {
	c := testClient("https://qurl.invalid", "test-key")
	if err := c.DeleteResource(context.Background(), " \t "); !errors.Is(err, ErrDeleteResourceEmptyID) {
		t.Fatalf("DeleteResource empty id error = %v, want ErrDeleteResourceEmptyID", err)
	}
}

func TestDeleteResourceEscapesIDPathSegment(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	// Defend the opaque path segment the same way RevokeAPIKey/UpdateResource do:
	// a stray slash must not escape
	// the /v1/resources/ collection.
	if err := c.DeleteResource(context.Background(), "r_a/b"); err != nil {
		t.Fatalf("DeleteResource: %v", err)
	}
	if gotPath != "/v1/resources/r_a%2Fb" {
		t.Fatalf("escaped path = %q, want /v1/resources/r_a%%2Fb", gotPath)
	}
}

// TestCreateResourceAccessPolicyRoundTrip pins the AccessPolicy decoding
// path — if the server schema renames a subfield (ip_allowlist →
// ip_allow, etc.) the round-trip would silently drop it without this
// test.
func TestCreateResourceAccessPolicyRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input CreateResourceInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if input.AccessPolicy == nil {
			t.Fatal("AccessPolicy should not be nil on the wire")
		}
		if len(input.AccessPolicy.IPAllowlist) != 2 {
			t.Errorf("IPAllowlist: got %v", input.AccessPolicy.IPAllowlist)
		}
		if len(input.AccessPolicy.IPDenylist) != 1 {
			t.Errorf("IPDenylist: got %v", input.AccessPolicy.IPDenylist)
		}
		if len(input.AccessPolicy.GeoAllowlist) != 2 {
			t.Errorf("GeoAllowlist: got %v", input.AccessPolicy.GeoAllowlist)
		}
		if len(input.AccessPolicy.GeoDenylist) != 1 {
			t.Errorf("GeoDenylist: got %v", input.AccessPolicy.GeoDenylist)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": "r_policy01",
			"target_url":  testTargetURL,
			"status":      StatusActive,
			"access_policy": map[string]any{
				"ip_allowlist":  []string{"10.0.0.0/8", "192.168.0.0/16"},
				"ip_denylist":   []string{"203.0.113.0/24"},
				"geo_allowlist": []string{"US", "CA"},
				"geo_denylist":  []string{"CN"},
			},
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.CreateResource(context.Background(), &CreateResourceInput{
		TargetURL: testTargetURL,
		AccessPolicy: &AccessPolicy{
			IPAllowlist:  []string{"10.0.0.0/8", "192.168.0.0/16"},
			IPDenylist:   []string{"203.0.113.0/24"},
			GeoAllowlist: []string{"US", "CA"},
			GeoDenylist:  []string{"CN"},
		},
	})
	if err != nil {
		t.Fatalf("CreateResource: %v", err)
	}
	if got.AccessPolicy == nil {
		t.Fatal("response AccessPolicy should not be nil")
	}
	if len(got.AccessPolicy.IPAllowlist) != 2 {
		t.Errorf("response IPAllowlist: got %v", got.AccessPolicy.IPAllowlist)
	}
	if len(got.AccessPolicy.IPDenylist) != 1 {
		t.Errorf("response IPDenylist: got %v", got.AccessPolicy.IPDenylist)
	}
	if len(got.AccessPolicy.GeoAllowlist) != 2 {
		t.Errorf("response GeoAllowlist: got %v", got.AccessPolicy.GeoAllowlist)
	}
	if len(got.AccessPolicy.GeoDenylist) != 1 {
		t.Errorf("response GeoDenylist: got %v", got.AccessPolicy.GeoDenylist)
	}
}

// TestCreateResourceRetryPreservesBody pins the body-buffering invariant
// on the CreateResource retry path, mirroring
// TestUpdateResourceRetryPreservesBody. POST /v1/resources is server-side
// idempotent on (owner_id, target_url_hash), but client-side body bytes
// must stay byte-identical across attempts so the server's hash matches.
func TestCreateResourceRetryPreservesBody(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("attempt %d: read body: %v", n, err)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceIDAlt,
			"target_url":  testTargetURL,
			"status":      StatusActive,
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(3),
		withDelaysForTest(),
	)
	if _, err := c.CreateResource(context.Background(), &CreateResourceInput{
		TargetURL: testTargetURL,
		Alias:     testAlias,
	}); err != nil {
		t.Fatalf("CreateResource after retries: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(bodies); i++ {
		if !bytes.Equal(bodies[0], bodies[i]) {
			t.Errorf("attempt %d body diverged from attempt 1.\n#1: %s\n#%d: %s", i+1, bodies[0], i+1, bodies[i])
		}
	}
}

// TestUpdateResourceNoFieldsSetRejected pins the client-side fail-fast
// for the all-nil-pointers, ClearAlias=false case. Symmetric with
// Create's no-target guard — saves a round-trip on a no-op PATCH.
func TestUpdateResourceNoFieldsSetRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{})
	if !errors.Is(err, ErrUpdateResourceNoFieldsSet) {
		t.Fatalf("expected ErrUpdateResourceNoFieldsSet, got %v", err)
	}
}

func TestUpdateResourceInputMarshalAliasWire(t *testing.T) {
	alias, description := "newalias", "description"
	for _, tc := range []struct {
		input UpdateResourceInput
		want  string
	}{
		{UpdateResourceInput{Description: &description}, `{"description":"description"}`},
		{UpdateResourceInput{ClearAlias: true}, `{"alias":null}`},
		{UpdateResourceInput{Alias: &alias}, `{"alias":"newalias"}`},
	} {
		got, err := json.Marshal(tc.input)
		if err != nil || string(got) != tc.want {
			t.Fatalf("marshal = %s, %v; want %s", got, err, tc.want)
		}
	}
}

// All mutable fields count as updates; header-only metadata must not.
func TestHasAnyFieldSetCoversAllFields(t *testing.T) {
	emptyStr := ""
	cases := []struct {
		name  string
		input UpdateResourceInput
		want  bool
	}{
		{"Description", UpdateResourceInput{Description: &emptyStr}, true},
		{"Alias", UpdateResourceInput{Alias: &emptyStr}, true},
		{"ClearAlias", UpdateResourceInput{ClearAlias: true}, true},
		{"CustomDomain", UpdateResourceInput{CustomDomain: &emptyStr}, true},
		{"IdempotencyKey", UpdateResourceInput{IdempotencyKey: "header-only"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.input.hasAnyFieldSet(); got != tc.want {
				t.Errorf("hasAnyFieldSet with %s: got %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	// Sanity check: empty struct returns false.
	var empty UpdateResourceInput
	if empty.hasAnyFieldSet() {
		t.Error("hasAnyFieldSet on empty UpdateResourceInput should return false")
	}

	// Coverage tripwire: if a new mutable field is added to
	// UpdateResourceInput without updating both hasAnyFieldSet and
	// the cases above, the reflect-based set-equality check fires.
	// Set-equality (not just count) catches the duplicate-case copy-
	// paste mistake too — two cases named "Alias" and a missing case
	// for a new field would slip past a count-only check.
	// ClearAlias is an input field even though its wire key is alias.
	expected := make(map[string]bool)
	tt := reflect.TypeOf(UpdateResourceInput{})
	for i := range tt.NumField() {
		f := tt.Field(i)
		expected[f.Name] = true
	}
	got := make(map[string]bool)
	for _, tc := range cases {
		got[tc.name] = true
	}
	for name := range expected {
		if !got[name] {
			t.Errorf("UpdateResourceInput field %q has no test case in TestHasAnyFieldSetCoversAllFields — "+
				"add it to the cases slice (and ensure hasAnyFieldSet covers it)", name)
		}
	}
	for name := range got {
		if !expected[name] {
			t.Errorf("test case %q does not match any UpdateResourceInput field — "+
				"likely a typo or stale rename", name)
		}
	}
}

func TestUpdateResourceSetAlias(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("expected PATCH, got %s", r.Method)
		}
		wantPath := "/v1/resources/" + testResourceID
		if r.URL.Path != wantPath {
			t.Errorf("expected %s, got %s", wantPath, r.URL.Path)
		}
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceID,
			"alias":       testAliasAlt,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	alias := testAliasAlt
	got, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias: &alias,
	})
	if err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	if got.Alias != testAliasAlt {
		t.Errorf("got Alias %q, want %q", got.Alias, testAliasAlt)
	}

	// Pin the wire shape: alias serialized, clear_alias absent (false +
	// omitempty), description / custom_domain absent.
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got := raw["alias"]; got != testAliasAlt {
		t.Errorf("alias: got %v, want %q", got, testAliasAlt)
	}
	if _, ok := raw["clear_alias"]; ok {
		t.Errorf("clear_alias must elide when false; body=%s", gotBody)
	}
	if _, ok := raw["description"]; ok {
		t.Errorf("description must elide when nil pointer; body=%s", gotBody)
	}
}

func TestUpdateResourceClearAlias(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		// Server responds with the cleared resource — alias absent on
		// the wire, decoding to Resource.Alias == "".
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceID,
			"status":      StatusActive,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	got, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		ClearAlias: true,
	})
	if err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	// Confirm the cleared alias decodes correctly on the response side.
	if got.Alias != "" {
		t.Errorf("cleared alias should decode as empty string; got %q", got.Alias)
	}

	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got, ok := raw["alias"]; !ok || got != nil {
		t.Errorf("alias: want explicit null, got %v (ok=%v); body=%s", got, ok, gotBody)
	}
	if _, ok := raw["clear_alias"]; ok {
		t.Errorf("unsupported clear_alias must not be sent; body=%s", gotBody)
	}
}

// TestUpdateResourceRetryPreservesBody pins the retry-safety contract
// documented at [Client.UpdateResource]: do() retries 5xx with the
// buffered body, so a successfully-applied PATCH that returns 502
// will be re-applied with byte-identical request bytes. If a future
// refactor breaks the body-buffering invariant, the per-attempt
// payloads would diverge and this test catches it before any
// non-idempotent PATCH field starts shipping.
func TestUpdateResourceRetryPreservesBody(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("attempt %d: read body: %v", n, err)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key",
		WithRetry(3),
		withDelaysForTest(),
	)
	alias := testAliasAlt
	if _, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias: &alias,
	}); err != nil {
		t.Fatalf("UpdateResource after retries: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(bodies); i++ {
		if !bytes.Equal(bodies[0], bodies[i]) {
			t.Errorf("attempt %d body diverged from attempt 1.\n#1: %s\n#%d: %s", i+1, bodies[0], i+1, bodies[i])
		}
	}
}

// TestUpdateResourceClearDescriptionByEmptyString pins the documented
// `&""` clear convention on Description (no sentinel-clear sibling). The
// empty string must round-trip on the wire as `"description": ""` so the
// server treats it as a clear; if a future contributor adds `omitempty` to
// `Description` (echoing Alias), this test fails loudly.
func TestUpdateResourceClearDescriptionByEmptyString(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceID,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	empty := ""
	if _, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Description: &empty,
	}); err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	got, ok := raw["description"]
	if !ok {
		t.Fatalf("description must be present (the &\"\" clear semantic); body=%s", gotBody)
	}
	if got != "" {
		t.Errorf("description: got %v, want \"\"", got)
	}
}

// TestUpdateResourceClearCustomDomainByEmptyString pins the same `&""`
// clear convention on CustomDomain — symmetric with
// TestUpdateResourceClearDescriptionByEmptyString. Both fields share
// the convention but only one direction was pinned.
func TestUpdateResourceClearCustomDomainByEmptyString(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{
			"resource_id": testResourceID,
		})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	empty := ""
	if _, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		CustomDomain: &empty,
	}); err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	got, ok := raw["custom_domain"]
	if !ok {
		t.Fatalf("custom_domain must be present (the &\"\" clear semantic); body=%s", gotBody)
	}
	if got != "" {
		t.Errorf("custom_domain: got %v, want \"\"", got)
	}
}

func TestUpdateResourceEmptyIDRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.UpdateResource(context.Background(), "", &UpdateResourceInput{})
	if !errors.Is(err, ErrUpdateResourceEmptyID) {
		t.Fatalf("expected ErrUpdateResourceEmptyID, got %v", err)
	}
}

// TestUpdateResourceWhitespaceIDRejected pins the strings.TrimSpace
// guard — a whitespace-only resource ID would otherwise hit the wire
// as `/v1/resources/%20%20` and 400 server-side. The client error
// stays actionable.
func TestUpdateResourceWhitespaceIDRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.UpdateResource(context.Background(), "   ", &UpdateResourceInput{})
	if !errors.Is(err, ErrUpdateResourceEmptyID) {
		t.Fatalf("expected ErrUpdateResourceEmptyID on whitespace ID, got %v", err)
	}
}

// TestUpdateResourceTrimsSurroundingWhitespace pins the "trim then
// validate AND send" contract — `" r_existing01 "` must hit the wire
// as `/v1/resources/r_existing01`, NOT `/v1/resources/%20r_existing01%20`.
// Catches the bug where TrimSpace validated one value but the
// un-trimmed value went into the URL.
func TestUpdateResourceTrimsSurroundingWhitespace(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	desc := testDescription
	if _, err := c.UpdateResource(context.Background(), "  "+testResourceID+"  ", &UpdateResourceInput{
		Description: &desc,
	}); err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	wantPath := "/v1/resources/" + testResourceID
	if gotPath != wantPath {
		t.Errorf("trimmed value should hit the wire: got %q, want %q", gotPath, wantPath)
	}
}

// TestUpdateResourceTrimsAliasPointer pins symmetry with the path-segment
// trim contract — a caller passing `Alias: &" prod-grafana "` should
// see the trimmed value on the wire (the server regex would 400 on
// surrounding whitespace anyway). Also pins the defensive-copy posture:
// the caller's input struct must NOT be mutated.
func TestUpdateResourceTrimsAliasPointer(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	original := "  " + testAliasAlt + "  "
	in := &UpdateResourceInput{Alias: &original}
	if _, err := c.UpdateResource(context.Background(), testResourceID, in); err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}

	// Wire: alias is the trimmed value.
	var raw map[string]any
	if err := json.Unmarshal(gotBody, &raw); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got := raw["alias"]; got != testAliasAlt {
		t.Errorf("alias on wire: got %v, want %q", got, testAliasAlt)
	}

	// Caller's struct: untouched. The defensive copy must not
	// mutate the original *string.
	if *in.Alias != original {
		t.Errorf("caller's input.Alias was mutated; got %q, want %q", *in.Alias, original)
	}
}

// TestUpdateResourceWhitespaceOnlyAliasRejected pins what happens when
// an Alias-only payload trims to "": the empty-pointer footgun guard
// should fire (use ClearAlias=true). Symmetric with the explicit
// `Alias: &""` case but exercises the new trim path.
func TestUpdateResourceWhitespaceOnlyAliasRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	whitespace := "   "
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias: &whitespace,
	})
	if !errors.Is(err, ErrUpdateResourceAliasEmpty) {
		t.Fatalf("expected ErrUpdateResourceAliasEmpty on whitespace-only alias, got %v", err)
	}
}

func TestUpdateResourceNilInputRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	_, err := c.UpdateResource(context.Background(), testResourceID, nil)
	if !errors.Is(err, ErrUpdateResourceNilInput) {
		t.Fatalf("expected ErrUpdateResourceNilInput, got %v", err)
	}
}

// TestUpdateResourceEscapesIDPathSegment pins the path-escape contract
// for UpdateResource's resource-id path segment.
// Current server-generated IDs contain no reserved bytes; the test remains
// defensive for direct programmatic callers and keeps a future
// `url.PathEscape` removal from tripping silently.
func TestUpdateResourceEscapesIDPathSegment(t *testing.T) {
	var gotEscapedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEscapedPath = r.URL.EscapedPath()
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	desc := testDescription
	if _, err := c.UpdateResource(context.Background(), "weird/id", &UpdateResourceInput{
		Description: &desc,
	}); err != nil {
		t.Fatalf("UpdateResource: %v", err)
	}
	const want = "/v1/resources/weird%2Fid"
	if gotEscapedPath != want {
		t.Errorf("resourceID path-escape: got %q, want %q", gotEscapedPath, want)
	}
}

// TestCreateResourceAliasInUse pins the typed *APIError shape on the
// `alias_in_use` 409 path documented in CreateResourceInput's doc comment
// (alias attempted on an already-existing resource missing an alias).
func TestCreateResourceAliasInUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		resp := map[string]any{
			"error": map[string]any{
				"title":  "Conflict",
				"status": 409,
				"detail": "alias already in use",
				"code":   "alias_in_use",
			},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	_, err := c.CreateResource(context.Background(), &CreateResourceInput{
		TargetURL: testTargetURL,
		Alias:     testAlias,
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusConflict {
		t.Errorf("got status %d, want 409", apiErr.StatusCode)
	}
	if apiErr.Code != "alias_in_use" {
		t.Errorf("got code %q, want alias_in_use", apiErr.Code)
	}
}

// TestUpdateResourceInvalidAlias pins the typed *APIError shape on a 400
// `invalid_alias` path — symmetric coverage with the other two new methods.
// Also pins the InvalidFields decoding so a regression in either parseError
// or the test fixture would surface here.
func TestUpdateResourceInvalidAlias(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		resp := map[string]any{
			"error": map[string]any{
				"title":  "Bad Request",
				"status": 400,
				"detail": "alias must match ^[a-z][a-z0-9-]{1,62}[a-z0-9]$",
				"code":   "invalid_alias",
				"invalid_fields": map[string]string{
					"alias": "must match ^[a-z][a-z0-9-]{1,62}[a-z0-9]$",
				},
			},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	alias := "Bad-Alias!"
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias: &alias,
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("got status %d, want 400", apiErr.StatusCode)
	}
	if apiErr.Code != "invalid_alias" {
		t.Errorf("got code %q, want invalid_alias", apiErr.Code)
	}
	if got, ok := apiErr.InvalidFields["alias"]; !ok || got == "" {
		t.Errorf("InvalidFields[\"alias\"] should be populated; got %v (ok=%v)", got, ok)
	}
}

// TestUpdateResourceEmptyAliasPointerRejected pins the client-side
// fail-fast for the "pointer to empty string" footgun documented on
// UpdateResourceInput.Alias — the server's regex would 400 it anyway,
// but the client's error message tells the caller exactly what to do
// (use ClearAlias=true).
func TestUpdateResourceEmptyAliasPointerRejected(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	empty := ""
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias: &empty,
	})
	if !errors.Is(err, ErrUpdateResourceAliasEmpty) {
		t.Fatalf("expected ErrUpdateResourceAliasEmpty, got %v", err)
	}
}

// TestUpdateResourceAliasAndClearAliasMutuallyExclusive pins the
// client-side rejection of the (Alias != nil, ClearAlias=true) combo
// — the server returns 400 for this combination, and the client
// fails fast to save the round-trip.
func TestUpdateResourceAliasAndClearAliasMutuallyExclusive(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	alias := testAlias
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias:      &alias,
		ClearAlias: true,
	})
	if !errors.Is(err, ErrUpdateResourceAliasClearExclusive) {
		t.Fatalf("expected ErrUpdateResourceAliasClearExclusive, got %v", err)
	}
}

// TestUpdateResourceEmptyAliasPlusClearAliasReportsExclusivityFirst pins
// the validation-order contract: when a caller passes both `Alias: &""`
// AND `ClearAlias: true`, the structural conflict (mutual exclusion)
// is the more actionable error and fires first. The empty-pointer
// footgun guard fires only when Alias is the only field in conflict.
func TestUpdateResourceEmptyAliasPlusClearAliasReportsExclusivityFirst(t *testing.T) {
	c := testClient("http://example.invalid", "test-key")
	empty := ""
	_, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{
		Alias:      &empty,
		ClearAlias: true,
	})
	if !errors.Is(err, ErrUpdateResourceAliasClearExclusive) {
		t.Fatalf("expected ErrUpdateResourceAliasClearExclusive (exclusivity beats empty-pointer), got %v", err)
	}
}

// TestListResourcesCursorEscaping fences query-string escaping for opaque
// cursors: a cursor carrying URL metacharacters must arrive as one intact
// parameter value, not be split into extra params (regression cover moved
// here from the removed token-era List test).
func TestListResourcesCursorEscaping(t *testing.T) {
	const cursor = "a=b&c=d?e f+g"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("cursor"); got != cursor {
			t.Errorf("cursor query param: got %q, want %q", got, cursor)
		}
		if len(r.URL.Query()) != 1 {
			t.Errorf("cursor must arrive as one param, got %v", r.URL.Query())
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{},
			"meta": map[string]string{"request_id": "req_test"},
		}); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))
	defer srv.Close()

	c := testClient(srv.URL, "test-key")
	if _, err := c.ListResources(context.Background(), ListResourcesInput{Cursor: cursor}); err != nil {
		t.Fatalf("ListResources: %v", err)
	}
}

// mintAllowedKeys is the wire contract for the two mint endpoints, transcribed
// from qurl-service's api/openapi.yaml — deliberately NOT derived from the body
// structs in this package, so a field added there cannot also grant itself
// permission to ship. qurl-service#1402 sets `additionalProperties: false` on
// both schemas, so anything outside these sets is a 400, not the silent drop it
// used to be.
var mintAllowedKeys = map[string][]string{
	// CreateQurlRequest
	"POST /v1/qurls": {
		"type", "target_url", "expires_in", "one_time_use",
		"max_sessions", "session_duration", "access_policy", "label", "include_issuer_proof",
		"custom_domain",
	},
	// CreateQurlForResourceRequest — no target_url or resource_id (the id rides
	// in the path), and no target_path (that is MintLinkRequest's field).
	"POST /v1/resources/{id}/qurls": {
		"expires_in", "one_time_use", "max_sessions", "session_duration",
		"access_policy", "label", "include_issuer_proof",
	},
}

// fullyPopulatedCreateInput returns a CreateInput with every marshalable field
// set to a non-zero value. That is what gives
// TestMintBodiesCarryOnlyDeclaredFields its teeth: a field that is left at its
// zero value would be dropped by omitempty and sail past the key check, so the
// completeness assertion below refuses to let this fixture rot.
func fullyPopulatedCreateInput() CreateInput {
	return CreateInput{
		TargetURL:       testTargetURL,
		ResourceID:      testResourceID,
		Label:           "for Alice",
		ExpiresIn:       "7d",
		OneTimeUse:      true,
		MaxSessions:     3,
		SessionDuration: "1h",
		AccessPolicy:    &AccessPolicy{IPAllowlist: []string{"10.0.0.1"}},
		IdempotencyKey:  "idem-key-1",
	}
}

// TestCreateInputFixtureIsComplete fails when CreateInput grows a field that
// fullyPopulatedCreateInput doesn't set. Without this, adding a field and
// forgetting the fixture would silently weaken the key guard below to a
// no-op for that field rather than failing.
func TestCreateInputFixtureIsComplete(t *testing.T) {
	t.Parallel()
	v := reflect.ValueOf(fullyPopulatedCreateInput())
	typ := v.Type()
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		if v.Field(i).IsZero() {
			t.Errorf("CreateInput.%s is zero in fullyPopulatedCreateInput — set it, "+
				"or the mint-body key guard silently stops covering it", field.Name)
		}
	}
}

// TestMintBodiesCarryOnlyDeclaredFields is the regression gate for
// qurl-service#1402: every key a mint body carries must be a property of that
// endpoint's request schema. It drives the real Create path with a
// fully-populated input and reads the body off the wire, so it covers whatever
// Create actually serializes rather than whatever a body struct claims.
//
// This is the guard that `reason` (Slack) and `target_path` (Discord) needed
// and didn't have: both were declared client-side, marshaled, dropped
// server-side, and invisible until the schema tightened.
func TestMintBodiesCarryOnlyDeclaredFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		endpoint string
		// mutate adapts the shared fixture to the form under test.
		// TargetURL and ResourceID are mutually exclusive on the wire, and
		// which one is set is what routes Create to each endpoint.
		mutate func(*CreateInput)
	}{
		{
			name:     "target-URL form",
			endpoint: "POST /v1/qurls",
			mutate:   func(in *CreateInput) { in.ResourceID = "" },
		},
		{
			name:     "resource form",
			endpoint: "POST /v1/resources/{id}/qurls",
			mutate:   func(in *CreateInput) { in.TargetURL = "" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var captured []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":{"resource_id":"r_1","qurl_link":"https://qurl.link/#at_x"}}`))
			}))
			defer srv.Close()

			input := fullyPopulatedCreateInput()
			tc.mutate(&input)
			if _, err := testClient(srv.URL, "k").Create(context.Background(), &input); err != nil {
				t.Fatalf("Create: %v", err)
			}

			var body map[string]json.RawMessage
			if err := json.Unmarshal(captured, &body); err != nil {
				t.Fatalf("unmarshal captured body: %v body=%s", err, captured)
			}
			if _, ok := body["include_issuer_proof"]; ok {
				t.Fatal("custom endpoint received managed proof option")
			}
			allowed := make(map[string]bool, len(mintAllowedKeys[tc.endpoint]))
			for _, k := range mintAllowedKeys[tc.endpoint] {
				allowed[k] = true
			}
			for key := range body {
				if !allowed[key] {
					t.Errorf("%s body carries %q, which is not a property of its request schema "+
						"(qurl-service rejects unknown fields since #1402); allowed: %v",
						tc.endpoint, key, mintAllowedKeys[tc.endpoint])
				}
			}
			if len(body) == 0 {
				t.Errorf("%s body was empty — the fixture stopped reaching the wire, so this "+
					"guard would pass vacuously; body=%s", tc.endpoint, captured)
			}
		})
	}
}

func TestMe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		want       string
		wantErr    string
		wantNoKey  bool
		wantAnyErr bool
	}{
		{name: "owner resolved", status: http.StatusOK, body: `{"data":{"owner_id":"email|abc","api_key":{"key_id":"key_1"}}}`, want: "email|abc"},
		{name: "padded owner id trimmed", status: http.StatusOK, body: `{"data":{"owner_id":" email|abc ","api_key":{"key_id":"key_1"}}}`, want: "email|abc"},
		{name: "owner_id missing", status: http.StatusOK, body: `{"data":{"api_key":{"key_id":"key_1"}}}`, wantErr: "missing owner_id"},
		{name: "empty body", status: http.StatusOK, body: ``, wantAnyErr: true},
		{name: "empty api_key object is not a principal", status: http.StatusOK, body: `{"data":{"owner_id":"email|abc","api_key":{}}}`, want: "email|abc", wantNoKey: true},
		{name: "http error propagates", status: http.StatusInternalServerError, body: `{"error":{"code":"internal","message":"boom"}}`, wantErr: "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/me" {
					t.Errorf("request = %s %s, want GET /v1/me", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			got, err := New(srv.URL, "key").Me(context.Background())
			if tc.wantAnyErr {
				if err == nil {
					t.Fatal("malformed 200 body must not yield an identity")
				}
				return
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Me error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.OwnerID != tc.want {
				t.Fatalf("Me = %+v, %v; want owner %q", got, err, tc.want)
			}
			if tc.wantNoKey && got.APIKey != nil {
				t.Fatalf("Me = %+v; an empty api_key object must not count as a principal", got)
			}
		})
	}
}

func TestUpdateResourceIdempotencyHeaderAndBody(t *testing.T) {
	var mu sync.Mutex
	var headers []string
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		headers = append(headers, r.Header.Get(HeaderIdempotencyKey))
		bodies = append(bodies, string(body))
		mu.Unlock()
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()
	description := "same change"
	for _, key := range []string{"", strings.Repeat("a", 32)} {
		_, err := testClient(srv.URL, "test-key").UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{Description: &description, IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(headers) != 2 || headers[0] != "" || headers[1] != strings.Repeat("a", 32) {
		t.Fatalf("headers: %q", headers)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || strings.Contains(bodies[1], "Idempotency") {
		t.Fatalf("bodies differ or contain header key: %q", bodies)
	}
}

func TestUpdateResourceIdempotencyPreservedAcrossRetry(t *testing.T) {
	var attempts atomic.Int32
	key := strings.Repeat("b", 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(HeaderIdempotencyKey); got != key {
			t.Errorf("retry key: got %q, want %q", got, key)
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		apiEnvelope(t, w, map[string]any{"resource_id": testResourceID})
	}))
	defer srv.Close()
	description := "retry safely"
	c := New(srv.URL, "test-key", WithRetry(1), withDelaysForTest())
	if _, err := c.UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{Description: &description, IdempotencyKey: key}); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts: %d", attempts.Load())
	}
}

func TestUpdateResourceIdempotencyRejectsBadKeysBeforeTransport(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); apiEnvelope(t, w, map[string]any{}) }))
	defer srv.Close()
	for _, key := range []string{"bad\nkey", " leading", "trailing ", "nonascii-é", strings.Repeat("x", MaxIdempotencyKeyLength+1)} {
		t.Run(key, func(t *testing.T) {
			description := "change"
			_, err := testClient(srv.URL, "test-key").UpdateResource(context.Background(), testResourceID, &UpdateResourceInput{Description: &description, IdempotencyKey: key})
			want := ErrIdempotencyKeyInvalid
			if len(key) > MaxIdempotencyKeyLength {
				want = ErrIdempotencyKeyTooLong
			}
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid keys made %d requests", calls.Load())
	}
}

func TestUpdateResourceRetryMetadataValidationBoundary(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		apiEnvelope(t, w, map[string]any{})
	}))
	defer srv.Close()
	emptyAlias := ""
	for _, tc := range []struct {
		name  string
		input UpdateResourceInput
		want  error
	}{
		{"key-only-is-not-an-update", UpdateResourceInput{IdempotencyKey: strings.Repeat("k", 32)}, ErrUpdateResourceNoFieldsSet},
		{"bad-key-before-alias-conflict", UpdateResourceInput{IdempotencyKey: "bad\nkey", Alias: &emptyAlias, ClearAlias: true}, ErrIdempotencyKeyInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testClient(srv.URL, "test-key").UpdateResource(context.Background(), testResourceID, &tc.input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid metadata made %d requests", calls.Load())
	}
}

func TestResourceKeyDER(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		wantOK   bool
	}{
		{name: "public key", id: testSharingID, wantOK: true},
		{name: "empty", id: ""},
		{name: "padded", id: testSharingID + "=="},
		{name: "embedded newline", id: testSharingID[:20] + "\n" + testSharingID[20:]},
		{name: "standard alphabet", id: "+" + testSharingID[1:]},
		{name: "legacy id", id: "r_2"},
		{name: "URL", id: "https://example.com/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			der, ok := ResourceKeyDER(tc.id)
			if ok != tc.wantOK || ok != (der != nil) {
				t.Fatalf("ResourceKeyDER(%q) = %d bytes, %v; want ok=%v", tc.id, len(der), ok, tc.wantOK)
			}
		})
	}
}

func TestValidateSharingStateRejectsNonCanonicalID(t *testing.T) {
	id := testSharingID[:20] + "\n" + testSharingID[20:]
	sharing := &SharingState{ResourceID: id, CRID: testSharingCRID, DesiredState: desiredStateOff, ConnectionState: "stopped"}
	if err := validateSharingState(id, sharing); err == nil || !strings.Contains(err.Error(), "resource identity is invalid") {
		t.Fatalf("validateSharingState = %v, want the invalid-identity error", err)
	}
}

func TestManagedCreateRequiresIssuerProof(t *testing.T) {
	for _, input := range []CreateInput{{TargetURL: testTargetURL}, {ResourceID: testSharingID}, {ResourceID: testSharingCRID}, {ResourceID: "wrong-resource"}} {
		calls := 0
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			var body struct {
				Proof bool `json:"include_issuer_proof"`
			}
			if json.NewDecoder(req.Body).Decode(&body) != nil || !body.Proof {
				t.Fatal("proof not requested")
			}
			w := httptest.NewRecorder()
			apiEnvelope(t, w, map[string]any{"resource_id": testSharingID, "crid": testSharingCRID, "qurl_link": "secret-link"})
			return w.Result(), nil
		})
		c := New("https://api.layerv.ai", "test-key", WithHTTPClient(&http.Client{Transport: transport}))
		out, err := c.Create(t.Context(), &input)
		want := qurl.ErrSignature
		if input.ResourceID == "wrong-resource" {
			want = qurl.ErrCRIDMismatch
		}
		if out != nil || calls != 1 || !errors.Is(err, want) || strings.Contains(err.Error(), "secret-link") {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
}

func TestCreateResponseIssuerBinding(t *testing.T) {
	var out createResponse
	if err := json.Unmarshal([]byte(`{"resource_id":"`+testSharingID+`","crid":"`+testSharingCRID+`","qurl_link":"link","issuer_proof_v1":"+/8="}`), &out); err != nil {
		t.Fatal(err)
	}
	calls := 0
	verify := func(link, expected string, proof []byte) error {
		calls++
		if link != "link" || expected != testSharingCRID || !bytes.Equal(proof, []byte{251, 255}) {
			return qurl.ErrSignature
		}
		return nil
	}
	for _, requested := range []string{"", testSharingID, testSharingCRID} {
		if err := out.verifyIssuer(requested, verify); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "invalid!", "d3Jvbmc"} {
		out.ResourceID = bad
		if err := out.verifyIssuer("", verify); !errors.Is(err, qurl.ErrCRIDMismatch) {
			t.Fatalf("bad resource accepted: %v", err)
		}
	}
	if calls != 3 {
		t.Fatalf("verifier calls = %d, want 3", calls)
	}
}
