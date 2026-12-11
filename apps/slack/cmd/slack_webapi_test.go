package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/layervai/qurl-integrations/internal/ttlcache"

	"github.com/layervai/qurl-integrations/apps/slack/internal"
	"github.com/layervai/qurl-integrations/apps/slack/internal/slacklog"
	"github.com/layervai/qurl-integrations/shared/auth"
	"github.com/layervai/qurl-integrations/shared/observability"
)

const (
	testWorkspaceSlackBotToken        = "xoxb-123456789012345678901234567890"
	testRotatedWorkspaceSlackBotToken = "xoxb-223456789012345678901234567890"
	testEnterpriseSlackBotToken       = "xoxb-enterprise-token"
	testSlackWebAPIUserAgent          = "qurl-slack/test"
	testGridTeamID                    = "T_grid"
	testGridEnterpriseID              = "E_grid"
)

// Preserve the production views.open client policy while swapping in the
// server-owned transport. Server.Close closes idle connections on
// http.DefaultTransport, which can interrupt parallel tests.
func slackOpenViewTestClient(srv *httptest.Server) *http.Client {
	client := defaultSlackViewsOpenClient()
	client.Transport = srv.Client().Transport
	return client
}

// Preserve the shared Slack Web API client policy while swapping in the
// server-owned transport for test isolation.
func slackWebAPITestClient(srv *httptest.Server) *http.Client {
	client := defaultSlackWebAPIClient()
	client.Transport = srv.Client().Transport
	return client
}

type fakeSlackBotTokenProvider struct {
	token string
	err   error
	calls atomic.Int64
}

func (f *fakeSlackBotTokenProvider) SlackBotToken(context.Context, string) (string, error) {
	f.calls.Add(1)
	return f.token, f.err
}

type blockingSlackBotTokenProvider struct {
	token   string
	started chan struct{}
	unblock chan struct{}
	once    sync.Once
	calls   atomic.Int64
}

func (f *blockingSlackBotTokenProvider) SlackBotToken(context.Context, string) (string, error) {
	f.calls.Add(1)
	f.once.Do(func() { close(f.started) })
	<-f.unblock
	return f.token, nil
}

type capturingBlockingSlackBotTokenProvider struct {
	token   string
	started chan struct{}
	unblock chan struct{}
	once    sync.Once
	calls   atomic.Int64
}

func (f *capturingBlockingSlackBotTokenProvider) SlackBotToken(context.Context, string) (string, error) {
	f.calls.Add(1)
	token := f.token
	f.once.Do(func() { close(f.started) })
	<-f.unblock
	return token, nil
}

type panicOnceSlackBotTokenProvider struct {
	calls atomic.Int64
}

func (f *panicOnceSlackBotTokenProvider) SlackBotToken(context.Context, string) (string, error) {
	if f.calls.Add(1) == 1 {
		panic("simulated token lookup panic")
	}
	return testWorkspaceSlackBotToken, nil
}

func TestSlackOpenViewFuncPostsViewsOpenPayload(t *testing.T) {
	t.Parallel()
	var gotAuth string
	var gotUA string
	var gotContentType string
	var gotBody struct {
		TriggerID string          `json:"trigger_id"`
		View      json.RawMessage `json:"view"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", testSlackWebAPIUserAgent, srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err != nil {
		t.Fatalf("views.open: %v", err)
	}
	if gotAuth != testBearerXoxb {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
	if gotUA != testSlackWebAPIUserAgent {
		t.Fatalf("User-Agent = %q, want %s", gotUA, testSlackWebAPIUserAgent)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotBody.TriggerID != "trigger_test" {
		t.Fatalf("trigger_id = %q, want trigger_test", gotBody.TriggerID)
	}
	if string(gotBody.View) != `{"type":"modal"}` {
		t.Fatalf("view = %s, want raw modal JSON", string(gotBody.View))
	}
}

func TestSlackOpenViewFuncUsesWorkspaceTokenLookup(t *testing.T) {
	t.Parallel()
	var gotTeam string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	openView := newSlackOpenViewFuncWithTokenLookup(func(_ context.Context, teamID string) (string, error) {
		gotTeam = teamID
		return "xoxb-workspace-token", nil
	}, testSlackWebAPIUserAgent, srv.URL, slackOpenViewTestClient(srv), nil)
	if err := openView(context.Background(), "T_lookup", "trigger_test", []byte(`{"type":"modal"}`)); err != nil {
		t.Fatalf("views.open: %v", err)
	}
	if gotTeam != "T_lookup" {
		t.Fatalf("lookup teamID = %q, want T_lookup", gotTeam)
	}
	if gotAuth != "Bearer xoxb-workspace-token" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
}

func TestSlackUserLookupFuncWithTokenLookup(t *testing.T) {
	var gotAuth string
	var gotUA string
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		switch r.URL.Query().Get("user") {
		case "UFOUND001":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UFOUND001","team_id":"T_lookup","deleted":false}}`))
		case "UEXTERNAL":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UEXTERNAL","team_id":"T_OTHER"}}`))
		case "UNOSCOPE":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UNOSCOPE"}}`))
		case "UMISMAT1":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UOTHER001","deleted":false}}`))
		case "UDELETED1":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UDELETED1","deleted":true}}`))
		case "UBOTUSER1":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UBOTUSER1","deleted":false,"is_bot":true}}`))
		case "UMISSCOPE":
			_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
		case "UHTTP500":
			http.Error(w, "slack exploded", http.StatusInternalServerError)
		case "UHUGE":
			_, _ = w.Write([]byte(strings.Repeat("x", slackWebAPIResponseBodyLimit+1)))
		default:
			_, _ = w.Write([]byte(`{"ok":false,"error":"user_not_found"}`))
		}
	}))
	t.Cleanup(srv.Close)

	lookup := newSlackUserLookupFuncWithTokenLookup(staticTokenLookup("xoxb-test"), testSlackWebAPIUserAgent, srv.URL, slackWebAPITestClient(srv), nil)
	for _, tc := range []struct {
		name string
		user string
		want bool
	}{
		{name: "active", user: "UFOUND001", want: true},
		{name: "external Slack Connect user", user: "UEXTERNAL", want: false},
		{name: "membership missing", user: "UNOSCOPE", want: false},
		{name: "missing", user: "UMISSING1", want: false},
		{name: "mismatched id", user: "UMISMAT1", want: false},
		{name: "deleted", user: "UDELETED1", want: false},
		{name: "bot", user: "UBOTUSER1", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookup(context.Background(), "T_lookup", "", tc.user)
			if err != nil {
				t.Fatalf("SlackUserLookup error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("SlackUserLookup(%q) = %v, want %v", tc.user, got, tc.want)
			}
		})
	}
	logs := logBuf.String()
	for _, want := range []string{"reason=user_not_found", "reason=mismatched_id", "reason=deleted", "reason=bot", "returned_user_id=UOTHER001"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("SlackUserLookup rejection logs missing %q: %s", want, logs)
		}
	}
	if _, err := lookup(context.Background(), "T_lookup", "", "UMISSCOPE"); !errors.Is(err, internal.ErrSlackMissingScope) {
		t.Fatalf("SlackUserLookup missing_scope error = %v, want ErrSlackMissingScope", err)
	}
	if _, err := lookup(context.Background(), "T_lookup", "", "UHTTP500"); err == nil || !strings.Contains(err.Error(), "users.info returned HTTP 500") {
		t.Fatalf("SlackUserLookup HTTP error = %v, want users.info HTTP 500 error", err)
	}
	if _, err := lookup(context.Background(), "T_lookup", "", "UHUGE"); err == nil || !strings.Contains(err.Error(), "users.info response exceeded") {
		t.Fatalf("SlackUserLookup oversized response error = %v, want response limit error", err)
	}
	if gotAuth != testBearerXoxb {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
	if gotUA != testSlackWebAPIUserAgent {
		t.Fatalf("User-Agent = %q, want %s", gotUA, testSlackWebAPIUserAgent)
	}
}

// TestSlackUserLookupDrainsOversizedResponse guards the drain users.info gained when
// these reads moved onto httpbody. Alone among the six Slack reads in this file it
// previously returned the oversize refusal without draining, so the body below — sized
// past the ceiling but well inside the bounded drain's own limit+1 — reached EOF on
// every other path and not this one. Reverting to a bare refusal here leaves sawEOF
// false, which the assertion catches; the oversize error text alone would not.
func TestSlackUserLookupDrainsOversizedResponse(t *testing.T) {
	t.Parallel()
	body := &trackingReadCloser{reader: strings.NewReader(strings.Repeat("x", 65536+2))}
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
	})}

	lookup := newSlackUserLookupFuncWithTokenLookup(staticTokenLookup("xoxb-test"), testSlackWebAPIUserAgent, "https://slack.test/users.info", httpClient, nil)
	if _, err := lookup(context.Background(), "T_lookup", "", "UHUGE"); err == nil ||
		err.Error() != "users.info response exceeded 65536 bytes" {
		t.Fatalf("SlackUserLookup oversized response error = %v, want response limit error", err)
	}
	if !body.sawEOF.Load() {
		t.Fatal("oversized users.info body was not drained to EOF")
	}
	if !body.closed.Load() {
		t.Fatal("oversized users.info body was not closed")
	}
}

func TestSlackUserLookupFuncWithOrgTokenRequiresWorkspaceMembership(t *testing.T) {
	for _, tc := range []struct {
		name string
		user map[string]any
		want bool
	}{
		{name: "member", user: map[string]any{"id": "UGRIDUSER", "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}}, want: true},
		{name: "org visible only", user: map[string]any{"id": "UGRIDUSER"}},
		{name: "other workspace", user: map[string]any{"id": "UGRIDUSER", "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{"TOTHER"}}}},
		{name: "other enterprise", user: map[string]any{"id": "UGRIDUSER", "enterprise_user": map[string]any{"enterprise_id": "EOTHER", "teams": []string{testGridTeamID}}}},
		{name: "deleted", user: map[string]any{"id": "UGRIDUSER", "deleted": true, "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}}},
		{name: "bot", user: map[string]any{"id": "UGRIDUSER", "is_bot": true, "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}}},
		{name: "invited", user: map[string]any{"id": "UGRIDUSER", "is_invited_user": true, "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}}},
		{name: "wrong identity", user: map[string]any{"id": "UOTHER", "enterprise_user": map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var owners []string
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer xoxb-synthetic-org" || r.URL.Query().Get("user") != "UGRIDUSER" {
					t.Error("unexpected user lookup scope")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": tc.user})
			}))
			t.Cleanup(srv.Close)
			lookup := newSlackUserLookupFuncWithTokenLookup(func(_ context.Context, owner string) (string, error) {
				owners = append(owners, owner)
				if owner == testGridTeamID {
					return "", auth.ErrSlackBotTokenNotConfigured
				}
				if owner == testGridEnterpriseID {
					return "xoxb-synthetic-org", nil
				}
				return "", errors.New("unexpected token owner")
			}, testSlackWebAPIUserAgent, srv.URL, slackWebAPITestClient(srv), nil)
			got, err := lookup(context.Background(), testGridTeamID, testGridEnterpriseID, "UGRIDUSER")
			if err != nil || got != tc.want {
				t.Fatalf("lookup = %v, %v; want %v", got, err, tc.want)
			}
			if strings.Join(owners, ",") != testGridTeamID+","+testGridEnterpriseID || calls.Load() != 1 {
				t.Fatalf("unexpected lookup count: owners=%v requests=%d", owners, calls.Load())
			}
		})
	}
}

func TestSlackUserLookupFuncWithTokenLookupPropagatesWorkspaceTokenErrors(t *testing.T) {
	var httpCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true,"user":{"id":"UGRIDUSER","deleted":false}}`))
	}))
	t.Cleanup(srv.Close)

	var gotOwners []string
	lookup := newSlackUserLookupFuncWithTokenLookup(func(_ context.Context, ownerID string) (string, error) {
		gotOwners = append(gotOwners, ownerID)
		if ownerID == testGridTeamID {
			return "", errors.New("ddb unavailable")
		}
		if ownerID == testGridEnterpriseID {
			t.Fatalf("ownership transfer lookup must not fall back to the Enterprise Grid token")
		}
		return "", fmt.Errorf("unexpected token owner %q", ownerID)
	}, testSlackWebAPIUserAgent, srv.URL, slackWebAPITestClient(srv), nil)

	ok, err := lookup(context.Background(), testGridTeamID, testGridEnterpriseID, "UGRIDUSER")
	if err == nil {
		t.Fatal("SlackUserLookup error = nil, want team lookup error")
	}
	if ok {
		t.Fatal("SlackUserLookup returned true after team lookup error")
	}
	if strings.Join(gotOwners, ",") != testGridTeamID {
		t.Fatalf("token lookup owners = %v, want only team", gotOwners)
	}
	if calls := httpCalls.Load(); calls != 0 {
		t.Fatalf("users.info calls = %d, want 0", calls)
	}
}

func TestWorkspaceSlackTokenLookupCachesDDBToken(t *testing.T) {
	provider := &fakeSlackBotTokenProvider{token: testWorkspaceSlackBotToken}
	now := time.Unix(1800000000, 0)
	lookup, _ := newWorkspaceSlackTokenLookupWithInvalidation(provider, "", time.Minute, func() time.Time {
		return now
	})

	for i := 0; i < 2; i++ {
		token, err := lookup(context.Background(), "T_cache")
		if err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
		if token != testWorkspaceSlackBotToken {
			t.Fatalf("token = %q, want cached workspace token", token)
		}
	}
	if calls := provider.calls.Load(); calls != 1 {
		t.Fatalf("provider calls before TTL = %d, want 1", calls)
	}

	now = now.Add(time.Minute + time.Second)
	if _, err := lookup(context.Background(), "T_cache"); err != nil {
		t.Fatalf("lookup after TTL: %v", err)
	}
	if calls := provider.calls.Load(); calls != 2 {
		t.Fatalf("provider calls after TTL = %d, want 2", calls)
	}
}

func TestWorkspaceSlackTokenLookupFallsBackWhenUnset(t *testing.T) {
	provider := &fakeSlackBotTokenProvider{err: auth.ErrSlackBotTokenNotConfigured}
	now := time.Unix(1800000000, 0)
	lookup, _ := newWorkspaceSlackTokenLookupWithInvalidation(provider, "xoxb-fallback", time.Minute, func() time.Time {
		return now
	})

	for i := 0; i < 2; i++ {
		token, err := lookup(context.Background(), "T_legacy")
		if err != nil {
			t.Fatalf("lookup fallback %d: %v", i, err)
		}
		if token != "xoxb-fallback" {
			t.Fatalf("token = %q, want fallback", token)
		}
	}
	if calls := provider.calls.Load(); calls != 1 {
		t.Fatalf("provider calls before negative TTL = %d, want 1", calls)
	}

	now = now.Add(slackWorkspaceTokenNegativeCacheTTL + time.Second)
	if _, err := lookup(context.Background(), "T_legacy"); err != nil {
		t.Fatalf("lookup fallback after negative TTL: %v", err)
	}
	if calls := provider.calls.Load(); calls != 2 {
		t.Fatalf("provider calls after negative TTL = %d, want 2", calls)
	}
}

func TestWorkspaceSlackTokenLookupInvalidationPurgesCache(t *testing.T) {
	provider := &fakeSlackBotTokenProvider{token: testWorkspaceSlackBotToken}
	lookup, purge := newWorkspaceSlackTokenLookupWithInvalidation(provider, "", time.Minute, nil)

	token, err := lookup(context.Background(), "T_rotate")
	if err != nil {
		t.Fatalf("first lookup: %v", err)
	}
	if token != testWorkspaceSlackBotToken {
		t.Fatalf("token = %q, want initial token", token)
	}
	provider.token = testRotatedWorkspaceSlackBotToken
	token, err = lookup(context.Background(), "T_rotate")
	if err != nil {
		t.Fatalf("cached lookup: %v", err)
	}
	if token != testWorkspaceSlackBotToken {
		t.Fatalf("token = %q, want cached initial token", token)
	}

	purge("T_rotate")
	token, err = lookup(context.Background(), "T_rotate")
	if err != nil {
		t.Fatalf("lookup after purge: %v", err)
	}
	if token != testRotatedWorkspaceSlackBotToken {
		t.Fatalf("token = %q, want rotated token", token)
	}
	if calls := provider.calls.Load(); calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestWorkspaceSlackTokenLookupPurgeDetachesStaleInFlight(t *testing.T) {
	provider := &capturingBlockingSlackBotTokenProvider{
		token:   testWorkspaceSlackBotToken,
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	var unblockOnce sync.Once
	t.Cleanup(func() {
		unblockOnce.Do(func() { close(provider.unblock) })
	})
	lookup, purge := newWorkspaceSlackTokenLookupWithInvalidation(provider, "", time.Minute, nil)
	first := make(chan struct {
		token string
		err   error
	}, 1)

	go func() {
		token, err := lookup(context.Background(), "T_race")
		first <- struct {
			token string
			err   error
		}{token: token, err: err}
	}()

	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider lookup did not start")
	}
	provider.token = testRotatedWorkspaceSlackBotToken
	purge("T_race")
	unblockOnce.Do(func() { close(provider.unblock) })

	got := <-first
	if got.err != nil {
		t.Fatalf("first lookup: %v", got.err)
	}
	if got.token != testWorkspaceSlackBotToken {
		t.Fatalf("first token = %q, want stale in-flight token", got.token)
	}

	token, err := lookup(context.Background(), "T_race")
	if err != nil {
		t.Fatalf("lookup after stale in-flight finishes: %v", err)
	}
	if token != testRotatedWorkspaceSlackBotToken {
		t.Fatalf("token after purge = %q, want rotated token", token)
	}
	if calls := provider.calls.Load(); calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestWorkspaceSlackTokenLookupCollapsesConcurrentMisses(t *testing.T) {
	provider := &blockingSlackBotTokenProvider{
		token:   testWorkspaceSlackBotToken,
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	var unblockOnce sync.Once
	t.Cleanup(func() {
		unblockOnce.Do(func() { close(provider.unblock) })
	})
	lookup, _ := newWorkspaceSlackTokenLookupWithInvalidation(provider, "", time.Minute, nil)

	const callers = 8
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			token, err := lookup(context.Background(), "T_singleflight")
			if err != nil {
				errs <- err
				return
			}
			if token != testWorkspaceSlackBotToken {
				errs <- errors.New("unexpected token")
			}
		}()
	}

	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider lookup did not start")
	}
	unblockOnce.Do(func() { close(provider.unblock) })
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("lookup error: %v", err)
		}
	}
	if calls := provider.calls.Load(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
}

func TestWorkspaceSlackTokenLookupReleasesInFlightOnPanic(t *testing.T) {
	provider := &panicOnceSlackBotTokenProvider{}
	lookup, _ := newWorkspaceSlackTokenLookupWithInvalidation(provider, "", time.Minute, nil)

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("first lookup should panic")
			}
		}()
		_, _ = lookup(context.Background(), "T_panic")
	}()

	token, err := lookup(context.Background(), "T_panic")
	if err != nil {
		t.Fatalf("second lookup should start after panic cleanup: %v", err)
	}
	if token != testWorkspaceSlackBotToken {
		t.Fatalf("token = %q, want workspace token", token)
	}
	if calls := provider.calls.Load(); calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
}

func TestWorkspaceSlackTokenLookupCacheSweepsExpiredEntries(t *testing.T) {
	at := time.Unix(1800000000, 0)
	cache := newWorkspaceSlackTokenLookupCache()
	cache.tokens.Seed("T_expired", ttlcache.Result[workspaceSlackTokenCacheValue]{
		Value: workspaceSlackTokenCacheValue{token: testWorkspaceSlackBotToken},
	}, time.Minute, at.Add(-time.Minute-time.Second))
	cache.tokens.Seed("T_fresh", ttlcache.Result[workspaceSlackTokenCacheValue]{
		Value: workspaceSlackTokenCacheValue{token: testWorkspaceSlackBotToken},
	}, time.Minute, at)
	cache.tokens.Seed("T_negative_expired", ttlcache.Result[workspaceSlackTokenCacheValue]{
		Value: workspaceSlackTokenCacheValue{negative: true},
		Err:   auth.ErrSlackBotTokenNotConfigured,
	}, time.Minute, at.Add(-time.Minute-time.Second))
	cache.tokens.Seed("T_negative_fresh", ttlcache.Result[workspaceSlackTokenCacheValue]{
		Value: workspaceSlackTokenCacheValue{negative: true},
		Err:   auth.ErrSlackBotTokenNotConfigured,
	}, time.Minute, at)
	cache.tokens.WithLock(func() {
		cache.fallbackWarned = map[string]struct{}{
			"T_negative_expired": {},
			"T_negative_fresh":   {},
		}
	})

	start := cache.getOrStart("T_new", at)
	if !start.Owner {
		t.Fatal("new team should start a provider lookup")
	}

	start = cache.getOrStart("T_expired", at)
	if !start.Owner {
		t.Fatal("expired positive cache entry should start a provider lookup")
	}
	start = cache.getOrStart("T_fresh", at)
	if !start.Hit || start.Result.Value.token != testWorkspaceSlackBotToken {
		t.Fatalf("fresh positive start = %#v, want cached workspace token", start)
	}
	start = cache.getOrStart("T_negative_expired", at)
	if !start.Owner {
		t.Fatal("expired negative cache entry should start a provider lookup")
	}
	start = cache.getOrStart("T_negative_fresh", at)
	if !start.Hit || !start.Result.Value.negative || !errors.Is(start.Result.Err, auth.ErrSlackBotTokenNotConfigured) {
		t.Fatalf("fresh negative start = %#v, want cached reinstall-needed result", start)
	}

	if _, ok := cache.fallbackWarned["T_negative_fresh"]; !ok {
		t.Fatal("fresh negative cache entry should keep fallback warning state")
	}
	if _, ok := cache.fallbackWarned["T_negative_expired"]; ok {
		t.Fatal("expired negative cache entry should clear fallback warning state")
	}
}

func TestWorkspaceSlackTokenLookupStaleNegativeFillDoesNotMarkFallbackWarned(t *testing.T) {
	at := time.Unix(1800000000, 0)
	cache := newWorkspaceSlackTokenLookupCache()
	start := cache.getOrStart("T_legacy", at)
	if !start.Owner {
		t.Fatal("first lookup should own the fill")
	}

	cache.purge("T_legacy")
	result := ttlcache.Result[workspaceSlackTokenCacheValue]{
		Value: workspaceSlackTokenCacheValue{
			token:    "xoxb-fallback",
			negative: true,
		},
	}
	if cached := cache.tokens.Finish("T_legacy", start.Call, result, slackWorkspaceTokenNegativeCacheTTL, at, start.Generation); cached {
		t.Fatal("purged stale negative fill must not be cached")
	}

	if _, ok := cache.fallbackWarned["T_legacy"]; ok {
		t.Fatal("purged stale negative fill should not leave fallback warning state")
	}
	if !cache.markLegacySlackBotTokenFallbackWarned("T_legacy") {
		t.Fatal("missing warning state should allow the next fallback warning")
	}
}

func TestSlackOpenViewFuncLookupErrorSkipsRequest(t *testing.T) {
	t.Parallel()
	var called atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called.Store(true)
	}))
	t.Cleanup(srv.Close)

	openView := newSlackOpenViewFuncWithTokenLookup(func(context.Context, string) (string, error) {
		return "", errors.New("missing workspace token")
	}, testSlackWebAPIUserAgent, srv.URL, slackOpenViewTestClient(srv), nil)
	err := openView(context.Background(), "T_missing", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "token lookup") {
		t.Fatalf("error = %v, want token lookup error", err)
	}
	if called.Load() {
		t.Fatal("views.open request should not be sent when token lookup fails")
	}
}

func TestSlackOpenViewFuncDefaultsUserAgent(t *testing.T) {
	t.Parallel()
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err != nil {
		t.Fatalf("views.open: %v", err)
	}
	if gotUA != defaultSlackAPIUserAgent {
		t.Fatalf("User-Agent = %q, want %q", gotUA, defaultSlackAPIUserAgent)
	}
}

func TestSlackOpenViewFuncSurfacesSlackError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_trigger"}`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if !errors.Is(err, internal.ErrSlackTriggerExpired) || !strings.Contains(err.Error(), "invalid_trigger") {
		t.Fatalf("error = %v, want trigger-expired sentinel wrapping invalid_trigger", err)
	}
}

func TestSlackOpenViewFuncSurfacesRateLimit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		handler        http.HandlerFunc
		wantRetryAfter string
	}{
		{
			name:           "http 429",
			wantRetryAfter: "2",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			},
		},
		{
			name:           "json ratelimited",
			wantRetryAfter: "3",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "3")
				_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)

			err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
			if !errors.Is(err, internal.ErrSlackRateLimited) {
				t.Fatalf("error = %v, want rate-limited sentinel", err)
			}
			if got := internal.SlackRateLimitRetryAfter(err); got != tc.wantRetryAfter {
				t.Fatalf("Retry-After = %q, want %q", got, tc.wantRetryAfter)
			}
		})
	}
}

func TestSlackOpenViewFuncRejectsInvalidViewJSON(t *testing.T) {
	t.Parallel()

	for _, raw := range [][]byte{
		nil,
		[]byte(``),
		[]byte(`   `),
		[]byte(`not-json`),
	} {
		err := newSlackOpenViewFunc("xoxb-test", "", "https://slack.invalid/views.open")(context.Background(), "T_test", "trigger_test", raw)
		if err == nil || !strings.Contains(err.Error(), "invalid view JSON") {
			t.Fatalf("input %q error = %v, want invalid view JSON", raw, err)
		}
	}
}

func TestSlackOpenViewFuncRejectsNonObjectViewJSON(t *testing.T) {
	t.Parallel()

	for _, raw := range [][]byte{
		[]byte(`null`),
		[]byte(`[1,2]`),
		[]byte(`"str"`),
		[]byte(`42`),
	} {
		err := newSlackOpenViewFunc("xoxb-test", "", "https://slack.invalid/views.open")(context.Background(), "T_test", "trigger_test", raw)
		if err == nil || !strings.Contains(err.Error(), "invalid view JSON") {
			t.Fatalf("input %s error = %v, want invalid view JSON", raw, err)
		}
	}
}

func TestSlackOpenViewFuncSurfacesHTTPError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("error = %v, want HTTP 502", err)
	}
}

func TestSlackOpenViewFuncSurfacesRedirectAsHTTPError(t *testing.T) {
	t.Parallel()

	err := slackOpenViewResponseError(http.StatusFound, http.Header{}, []byte(`<a href="/elsewhere">Found</a>`))
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("error = %v, want HTTP 302 redirect error", err)
	}
	if strings.Contains(err.Error(), "response JSON") {
		t.Fatalf("error = %v, want redirect handled before JSON parse", err)
	}
}

func TestSlackOpenViewFuncSurfacesEmptyRedirectBody(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || err.Error() != "views.open returned HTTP 307" {
		t.Fatalf("error = %v, want bare HTTP 307", err)
	}
}

func TestSlackOpenViewFuncCapsHTTPErrorBodySnippet(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("<html>gateway</html>", 40)))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("error = %v, want HTTP 502", err)
	}
	maxErrLen := len("views.open returned HTTP 502: ") + slackAPIMaxErrorSnippetBytes + len("...")
	if len(err.Error()) > maxErrLen {
		t.Fatalf("error length = %d, want <= %d; error = %q", len(err.Error()), maxErrLen, err.Error())
	}
}

func TestSlackOpenViewFuncMakesHTTPErrorBodySnippetPrintable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<script>\x00alert(1)</script>"))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "<script>?alert(1)</script>") {
		t.Fatalf("error = %v, want printable body snippet", err)
	}
	if strings.Contains(err.Error(), "\x00") {
		t.Fatalf("error = %q, want control characters replaced", err.Error())
	}
}

func TestSlackOpenViewBodySnippetTruncatesOnUTF8Boundary(t *testing.T) {
	t.Parallel()

	got := slackAPIBodySnippet([]byte(strings.Repeat("\U0001F9EA", 100)))

	if !utf8.ValidString(got) {
		t.Fatalf("snippet is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("snippet = %q, want truncation suffix", got)
	}
	if len(got) > slackAPIMaxErrorSnippetBytes {
		t.Fatalf("snippet length = %d, want <= %d", len(got), slackAPIMaxErrorSnippetBytes)
	}
}

func TestSlackOpenViewBodySnippetRepairsMalformedUTF8(t *testing.T) {
	t.Parallel()

	raw := append(bytes.Repeat([]byte{0x80}, slackAPIMaxErrorSnippetBytes+10), []byte("tail")...)
	got := slackAPIBodySnippet(raw)

	if !utf8.ValidString(got) {
		t.Fatalf("snippet is not valid UTF-8: %q", got)
	}
	if got != "?tail" {
		t.Fatalf("snippet = %q, want repaired malformed bytes", got)
	}
}

func TestSlackOpenViewFuncSurfacesMalformedJSON(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "response JSON") {
		t.Fatalf("error = %v, want response JSON", err)
	}
	if !strings.Contains(err.Error(), "not json") {
		t.Fatalf("error = %v, want bounded body snippet", err)
	}
}

func TestSlackOpenViewFuncSurfacesHTMLSuccessAsMalformedJSON(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html>not slack json</html>`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "response JSON") {
		t.Fatalf("error = %v, want response JSON for HTTP 200 HTML body", err)
	}
	if !strings.Contains(err.Error(), "<html>not slack json</html>") {
		t.Fatalf("error = %v, want HTML body snippet", err)
	}
}

func TestSlackOpenViewFuncSurfacesEmptyResponseBody(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "empty response body") {
		t.Fatalf("error = %v, want empty response body", err)
	}
}

func TestSlackOpenViewFuncSurfacesNotOKFallback(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false}`))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "not_ok") {
		t.Fatalf("error = %v, want not_ok fallback", err)
	}
}

func TestSlackOpenViewFuncMakesSlackErrorCodePrintable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{\"ok\":false,\"error\":\"bad\\ncode\"}"))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "bad code") {
		t.Fatalf("error = %v, want printable Slack error code", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("error = %q, want newline normalized", err.Error())
	}
}

func TestSlackOpenViewFuncAcceptsLargeSuccessfulViewEcho(t *testing.T) {
	t.Parallel()
	successBody, err := json.Marshal(map[string]any{
		"ok": true,
		"view": map[string]any{
			"id":               "V_test",
			"team_id":          "T_test",
			"private_metadata": strings.Repeat("m", 1024),
			"state":            strings.Repeat("s", 8192),
		},
	})
	if err != nil {
		t.Fatalf("marshal success body: %v", err)
	}
	if len(successBody) <= 4096 {
		t.Fatalf("test body length = %d, want larger than old 4096-byte cap", len(successBody))
	}
	if len(successBody) > slackViewsOpenResponseBodyLimit {
		t.Fatalf("test body length = %d, want within views.open cap", len(successBody))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(successBody)
	}))
	t.Cleanup(srv.Close)

	err = newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err != nil {
		t.Fatalf("views.open: %v", err)
	}
}

func TestSlackOpenViewFuncAcceptsResponseAtBodyLimit(t *testing.T) {
	t.Parallel()
	paddingLen := slackViewsOpenResponseBodyLimit - len(`{"ok":true,"padding":""}`)
	if paddingLen <= 0 {
		t.Fatalf("invalid slackViewsOpenResponseBodyLimit: %d", slackViewsOpenResponseBodyLimit)
	}
	successBody := `{"ok":true,"padding":"` + strings.Repeat("x", paddingLen) + `"}`
	if len(successBody) != slackViewsOpenResponseBodyLimit {
		t.Fatalf("test body length = %d, want %d", len(successBody), slackViewsOpenResponseBodyLimit)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(successBody))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err != nil {
		t.Fatalf("views.open exactly at body limit: %v", err)
	}
}

func TestSlackOpenViewFuncSurfacesOversizedResponse(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", slackViewsOpenResponseBodyLimit+1)))
	}))
	t.Cleanup(srv.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", srv.URL, slackOpenViewTestClient(srv))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "exceeded 65536 bytes") {
		t.Fatalf("error = %v, want oversized response", err)
	}
}

func TestSlackOpenViewFuncRefusesRedirects(t *testing.T) {
	t.Parallel()
	var redirected atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Store(true)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(redirectTarget.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", redirector.URL, slackOpenViewTestClient(redirector))(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil {
		t.Fatal("views.open followed redirect and returned nil error")
	}
	if redirected.Load() {
		t.Fatal("views.open followed redirect target")
	}
}

func TestSlackOpenViewFuncDrainsAndClosesOversizedResponse(t *testing.T) {
	t.Parallel()
	body := &trackingReadCloser{reader: strings.NewReader(strings.Repeat("x", slackViewsOpenResponseBodyLimit+1024))}
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       body,
		}, nil
	})}

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", "https://slack.test/views.open", httpClient)(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err == nil || !strings.Contains(err.Error(), "exceeded 65536 bytes") {
		t.Fatalf("error = %v, want oversized response", err)
	}
	if !body.sawEOF.Load() {
		t.Fatal("oversized response body was not drained to EOF")
	}
	if !body.closed.Load() {
		t.Fatal("oversized response body was not closed")
	}
}

func TestSlackOpenViewFuncReadsAndClosesSuccessfulResponse(t *testing.T) {
	t.Parallel()
	body := &trackingReadCloser{reader: strings.NewReader(`{"ok":true}`)}
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       body,
		}, nil
	})}

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", "https://slack.test/views.open", httpClient)(context.Background(), "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if err != nil {
		t.Fatalf("views.open: %v", err)
	}
	if !body.sawEOF.Load() {
		t.Fatal("successful response body was not read to EOF")
	}
	if !body.closed.Load() {
		t.Fatal("successful response body was not closed")
	}
}

func TestSlackOpenViewFuncPropagatesContextCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}

	err := newSlackOpenViewFuncWithClient("xoxb-test", "", "https://slack.test/views.open", httpClient)(ctx, "T_test", "trigger_test", []byte(`{"type":"modal"}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestPrintableLogSnippetNormalizesUnicodeLineSeparators(t *testing.T) {
	t.Parallel()

	got := printableLogSnippet("alpha\u2028beta\u2029gamma")

	if got != "alpha beta gamma" {
		t.Fatalf("printableLogSnippet = %q, want Unicode separators normalized", got)
	}
}

func TestSlackWebAPIPosterGridFallbackWarningSanitizesOwnerIDs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	teamID := "T123\nINJECT"
	enterpriseID := "E123-ABC"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100"}`))
	}))
	t.Cleanup(srv.Close)

	poster := newSlackWebAPIPoster(func(_ context.Context, ownerID string) (string, error) {
		if ownerID == enterpriseID {
			return testSlackValidationToken, nil
		}
		return "", auth.ErrSlackBotTokenNotConfigured
	}, testSlackValidationUA, srv.URL, "chat.postMessage", slackChatPostMessageResponseError, slackWebAPITestClient(srv), nil)

	if _, err := poster.gridPost(context.Background(), teamID, enterpriseID, []byte(`{"channel":"C123","text":"hello"}`)); err != nil {
		t.Fatalf("gridPost: %v", err)
	}
	got := logs.String()
	if strings.Contains(got, "INJECT") || strings.Contains(got, enterpriseID) {
		t.Fatalf("fallback warning logged raw owner IDs: %s", got)
	}
	if !strings.Contains(got, slacklog.ID(teamID)) ||
		!strings.Contains(got, slacklog.ID(enterpriseID)) {
		t.Fatalf("fallback warning did not log sanitized owner markers: %s", got)
	}
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["slack_api"] != nil || record["team_id"] != slacklog.ID(teamID) || record["op"] != "chat.postMessage" {
		t.Fatalf("process log shape changed: %v", record)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type trackingReadCloser struct {
	reader *strings.Reader
	sawEOF atomic.Bool
	closed atomic.Bool
}

func (b *trackingReadCloser) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if errors.Is(err, io.EOF) {
		b.sawEOF.Store(true)
	}
	return n, err
}

func (b *trackingReadCloser) Close() error {
	b.closed.Store(true)
	return nil
}

// Literal limits catch a caller accidentally using another endpoint's budget.
func TestSlackReadResponseLimits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method string
		limit  int
		call   func(context.Context, *http.Client, string) error
	}{
		{"conversations.info", 65536, func(ctx context.Context, client *http.Client, endpoint string) error {
			_, err := newSlackResolveConversationInfoFuncWithTokenLookup(staticTokenLookup("xoxb-test"), testSlackWebAPIUserAgent, endpoint, client, nil)(ctx, "T_test", "", "C_test")
			return err
		}},
		{"conversations.replies", 524288, func(ctx context.Context, client *http.Client, endpoint string) error {
			_, err := fetchSlackAgentThreadHistoryPage(ctx, client, endpoint, testSlackWebAPIUserAgent, "xoxb-test", "C_test", "1.0", "", "")
			return err
		}},
		{"conversations.members", 65536, func(ctx context.Context, client *http.Client, endpoint string) error {
			_, _, err := fetchConversationsMembersPage(ctx, client, endpoint, testSlackWebAPIUserAgent, "xoxb-test", "C_test", "")
			return err
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			// Valid JSON at the ceiling must pass, and one extra byte must be refused.
			response := `{"ok":true,"padding":"` + strings.Repeat("x", tc.limit-len(`{"ok":true,"padding":""}`)) + `"}`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := response
				if r.URL.Path == "/oversize" {
					body += " "
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)
			if err := tc.call(context.Background(), srv.Client(), srv.URL); err != nil {
				t.Fatalf("response at limit: %v", err)
			}
			err := tc.call(context.Background(), srv.Client(), srv.URL+"/oversize")
			want := fmt.Sprintf("%s response exceeded %d bytes", tc.method, tc.limit)
			if err == nil || err.Error() != want {
				t.Fatalf("oversized response = %v, want %q", err, want)
			}
		})
	}
}

func TestSlackPostMessageGridFallbackKeepsRequestCorrelation(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(observability.NewRedactingJSONHandler(&logs, nil)).With("surface", "agent", "event_id", "event-test", "team_id", "T12345678", "enterprise_id", "E12345678")
	ctx := observability.WithLogger(context.Background(), logger)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100"}`))
	}))
	t.Cleanup(srv.Close)
	post := newSlackPostMessageFuncWithTokenLookup(func(_ context.Context, ownerID string) (string, error) {
		if ownerID == "E12345678" {
			return testSlackValidationToken, nil
		}
		return "", auth.ErrSlackBotTokenNotConfigured
	}, testSlackValidationUA, srv.URL, slackWebAPITestClient(srv), nil)
	if err := post(ctx, "T12345678", "E12345678", "C12345678", "100.1", "reply"); err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("one structured warning required: %v", err)
	}
	for key, want := range map[string]string{"surface": "agent", "event_id": "event-test", "team_id": "T12345678", "enterprise_id": "E12345678", "level": "WARN", "op": "chat.postMessage"} {
		if record[key] != want {
			t.Errorf("%s = %v, want %s", key, record[key], want)
		}
	}
	lookup, ok := record["slack_api"].(map[string]any)
	if !ok || lookup["team_id"] != "T12345678" || lookup["enterprise_id"] != "E12345678" {
		t.Fatalf("missing grouped lookup metadata: %v", record["slack_api"])
	}
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	if _, err := decoder.Token(); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		key, ok := token.(string)
		if !ok {
			t.Fatalf("object key has type %T", token)
		}
		if keys[key] {
			t.Fatalf("duplicate top-level log key %q", key)
		}
		keys[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(logs.String(), testSlackValidationToken) {
		t.Fatal("fallback log exposed a token")
	}
}

func TestSlackMarkdownFallbackKeepsDiagnosticFieldsAtRoot(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		t.Run(strconv.FormatBool(scoped), func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(observability.NewRedactingJSONHandler(&logs, nil))
			previous := slog.Default()
			slog.SetDefault(logger)
			t.Cleanup(func() { slog.SetDefault(previous) })
			ctx := context.Background()
			if scoped {
				ctx = observability.WithLogger(ctx, logger.With("event_id", "event-test", "team_id", "T12345678", "enterprise_id", "E12345678"))
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_blocks"}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(server.Close)
			post := newSlackPostMarkdownMessageFuncWithTokenLookup(func(context.Context, string) (string, error) {
				return testSlackValidationToken, nil
			}, testSlackValidationUA, server.URL, slackWebAPITestClient(server), nil)
			if err := post(ctx, "T12345678", "E12345678", "C12345678", "100.1", "reply"); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 2 {
				t.Fatalf("requests = %d", requests.Load())
			}
			var record map[string]any
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record["error_code"] != "invalid_blocks" || record["error"] == nil {
				t.Fatalf("diagnostics moved from root: %v", record)
			}
			_, grouped := record["slack_api"]
			if grouped != scoped {
				t.Fatalf("grouped IDs = %v, request logger = %v", grouped, scoped)
			}
			if record["team_id"] != "T12345678" {
				t.Fatal("root team identity was lost")
			}
			if scoped && record["event_id"] != "event-test" {
				t.Fatal("request event identity was lost")
			}
			if strings.Contains(logs.String(), testSlackValidationToken) {
				t.Fatal("token in fallback log")
			}
		})
	}
}

func TestSlackUserLookupWorkspaceTokenGridMetadata(t *testing.T) {
	for _, tc := range []struct {
		name       string
		home       string
		enterprise string
		metadata   map[string]any
		want       bool
	}{
		{name: "member in another home workspace", home: "T_OTHER", enterprise: testGridEnterpriseID, metadata: map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}, want: true},
		{name: "removed from home workspace", home: testGridTeamID, enterprise: testGridEnterpriseID, metadata: map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{"T_OTHER"}}},
		{name: "missing team list", home: testGridTeamID, enterprise: testGridEnterpriseID, metadata: map[string]any{"enterprise_id": testGridEnterpriseID}},
		{name: "Grid context without metadata", home: testGridTeamID, enterprise: testGridEnterpriseID},
		{name: "malformed Grid metadata", home: testGridTeamID, enterprise: testGridEnterpriseID, metadata: map[string]any{}},
		{name: "wrong enterprise", home: testGridTeamID, enterprise: testGridEnterpriseID, metadata: map[string]any{"enterprise_id": "E_OTHER", "teams": []string{testGridTeamID}}},
		{name: "workspace payload omits enterprise", home: "T_OTHER", metadata: map[string]any{"enterprise_id": testGridEnterpriseID, "teams": []string{testGridTeamID}}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"id": "UGRIDUSER", "team_id": tc.home, "enterprise_user": tc.metadata}})
			}))
			t.Cleanup(srv.Close)
			lookup := newSlackUserLookupFuncWithTokenLookup(func(_ context.Context, owner string) (string, error) {
				if owner != testGridTeamID {
					t.Fatalf("unexpected fallback to %s", owner)
				}
				return "xoxb-synthetic-workspace", nil
			}, testSlackWebAPIUserAgent, srv.URL, slackWebAPITestClient(srv), nil)
			got, err := lookup(context.Background(), testGridTeamID, tc.enterprise, "UGRIDUSER")
			if err != nil || got != tc.want {
				t.Fatalf("lookup = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestSlackUserLookupFallbackGuards(t *testing.T) {
	orgErr := errors.New("synthetic org lookup unavailable")
	for _, tc := range []struct {
		name       string
		team       string
		enterprise string
		orgErr     error
		wantOwners []string
		wantErr    error
	}{
		{name: "no enterprise", team: testGridTeamID, wantOwners: []string{testGridTeamID}, wantErr: auth.ErrSlackBotTokenNotConfigured},
		{name: "enterprise equals team", team: testGridTeamID, enterprise: testGridTeamID, wantOwners: []string{testGridTeamID}, wantErr: auth.ErrSlackBotTokenNotConfigured},
		{name: "empty workspace"},
		{name: "whitespace workspace", team: " \t "},
		{name: "org lookup failure", team: testGridTeamID, enterprise: testGridEnterpriseID, orgErr: orgErr, wantOwners: []string{testGridTeamID, testGridEnterpriseID}, wantErr: orgErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var owners []string
			lookup := newSlackUserLookupFuncWithTokenLookup(func(_ context.Context, owner string) (string, error) {
				owners = append(owners, owner)
				if owner == testGridEnterpriseID {
					return "", tc.orgErr
				}
				return "", auth.ErrSlackBotTokenNotConfigured
			}, testSlackWebAPIUserAgent, "https://slack.test/users.info", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("failed token lookup must not call Slack")
				return nil, errors.New("unexpected request")
			})}, nil)
			ok, err := lookup(context.Background(), tc.team, tc.enterprise, "UGRIDUSER")
			if ok || err == nil {
				t.Fatalf("lookup = %v, %v; want refusal", ok, err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error %v does not wrap %v", err, tc.wantErr)
			}
			if strings.Join(owners, ",") != strings.Join(tc.wantOwners, ",") {
				t.Fatalf("owners=%v; want %v", owners, tc.wantOwners)
			}
		})
	}
}

func TestSlackUserLookupInvalidatesRejectedOrgToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxb-synthetic-org" {
			t.Error("wrong token")
		}
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
	}))
	t.Cleanup(server.Close)
	var invalidated []string
	lookup := newSlackUserLookupFuncWithTokenLookup(func(_ context.Context, owner string) (string, error) {
		if owner == testGridTeamID {
			return "", auth.ErrSlackBotTokenNotConfigured
		}
		if owner != testGridEnterpriseID {
			t.Fatalf("unexpected token owner %q", owner)
		}
		return "xoxb-synthetic-org", nil
	}, testSlackWebAPIUserAgent, server.URL, slackWebAPITestClient(server), func(owner string) { invalidated = append(invalidated, owner) })
	ok, err := lookup(context.Background(), testGridTeamID, testGridEnterpriseID, "UGRIDUSER")
	if ok || err == nil || strings.Join(invalidated, ",") != testGridEnterpriseID {
		t.Fatalf("lookup=%v err=%v invalidated=%v", ok, err, invalidated)
	}
}
