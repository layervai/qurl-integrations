package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/layervai/qurl-go/qurl"

	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/consume"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

const forwardTestAddr = "127.0.0.1:4320"

func TestForwardListenAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"127.0.0.1:4320": "127.0.0.1:4320",
		"[::1]:4320":     "[::1]:4320",
		"0.0.0.0:4320":   "",
		"localhost:4320": "",
		"10.0.0.1:4320":  "",
		"127.0.0.2:4320": "",
		"127.0.0.1":      "",
		"127.0.0.1:0":    "",
		"127.0.0.1:x":    "",
		":4320":          "",
	} {
		got, err := forwardListenAddress(raw)
		if got != want || (want == "") != (err != nil) {
			t.Errorf("forwardListenAddress(%q) = %q, %v; want %q", raw, got, err, want)
		}
		if err != nil && exitcode.FromError(err) != exitcode.Usage {
			t.Errorf("forwardListenAddress(%q) exit code = %d, want usage", raw, exitcode.FromError(err))
		}
	}
}

func TestForwardCommandRefusals(t *testing.T) {
	res := runCLI(t, &runOpts{args: []string{"forward", exampleCRID}})
	if res.code != exitcode.Usage || !strings.Contains(res.stderr.String(), "--listen") {
		t.Errorf("no --listen: code %d, stderr %q", res.code, res.stderr.String())
	}
	res = runCLI(t, &runOpts{args: []string{"forward", exampleCRID, "--listen", "0.0.0.0:4320"}})
	if res.code != exitcode.Usage {
		t.Errorf("non-loopback --listen: code %d, stderr %q", res.code, res.stderr.String())
	}
	// No identity: refused before any link request (the harness fails the
	// test on a request it has no answer for) and nothing is enrolled.
	res = runCLI(t, &runOpts{
		args: []string{"forward", exampleCRID, "--listen", forwardTestAddr},
		readDeviceKey: func(context.Context) ([]byte, connectorstate.NoDeviceKey) {
			return nil, connectorstate.NoDeviceKeyNoState
		},
	})
	if res.code != exitcode.Auth || !strings.Contains(res.stderr.String(), "no registered identity") || res.stdout.Len() != 0 {
		t.Errorf("no identity: code %d, stdout %q, stderr %q", res.code, res.stdout.String(), res.stderr.String())
	}
}

// fakeSession records requests and answers them from respond.
type fakeSession struct {
	mu       sync.Mutex
	target   string
	ready    bool
	closed   bool
	err      error
	requests []*http.Request
	bodies   []string
}

func (s *fakeSession) Do(ctx context.Context, build qurl.PortalRequestBuilder, _ ...qurl.PortalRequestOption) (*http.Response, error) {
	return s.DoDescendant(ctx, nil, build)
}

func (s *fakeSession) DoDescendant(_ context.Context, segments []string, build qurl.PortalRequestBuilder, _ ...qurl.PortalRequestOption) (*http.Response, error) {
	if s.err != nil {
		return nil, s.err
	}
	target, _ := url.Parse(s.target)
	for _, segment := range segments {
		target = target.JoinPath(segment)
	}
	req, err := build(target)
	if err != nil {
		return nil, err
	}
	body, _ := io.ReadAll(req.Body)
	s.mu.Lock()
	s.requests, s.bodies = append(s.requests, req), append(s.bodies, string(body))
	s.mu.Unlock()
	header := http.Header{"Content-Type": {"application/x-protobuf"}, "Set-Cookie": {"qurl_vsession=secret"}}
	return &http.Response{StatusCode: http.StatusAccepted, Header: header, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}

func (s *fakeSession) Health() qurl.PortalOpenerHealth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return qurl.PortalOpenerHealth{Ready: s.ready}
}

func (s *fakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fakeSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func serveForward(f *forwarder, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, req)
	return rec
}

func TestForwardProxiesRequestAndResponse(t *testing.T) {
	session := &fakeSession{target: "https://granted.example/base", ready: true}
	f := &forwarder{addr: forwardTestAddr}
	f.install(session)

	req := httptest.NewRequest(http.MethodPost, "http://"+forwardTestAddr+"/v1/logs", strings.NewReader("payload"))
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Authorization", "Bearer local")
	rec := serveForward(f, req)

	if rec.Code != http.StatusAccepted || rec.Body.String() != "ok" {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/x-protobuf" || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("response headers = %v", rec.Header())
	}
	sent := session.requests[0]
	if sent.Method != http.MethodPost || sent.URL.String() != "https://granted.example/base/v1/logs" || session.bodies[0] != "payload" {
		t.Errorf("sent %s %s %q", sent.Method, sent.URL, session.bodies[0])
	}
	if sent.Header.Get("Content-Encoding") != "gzip" || sent.Header.Get("Content-Type") != "application/x-protobuf" || sent.Header.Get("Authorization") != "" {
		t.Errorf("sent headers = %v", sent.Header)
	}
}

func TestForwardRefusesWithoutSessionOrForeignRequests(t *testing.T) {
	f := &forwarder{addr: forwardTestAddr}
	post := func(target string, header http.Header) int {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader("x"))
		for k, v := range header {
			req.Header[k] = v
		}
		return serveForward(f, req).Code
	}
	if code := post("http://"+forwardTestAddr+"/v1/logs", nil); code != http.StatusServiceUnavailable {
		t.Errorf("no session: %d", code)
	}
	f.install(&fakeSession{err: qurl.ErrPortalOpenerNotReady})
	if code := post("http://"+forwardTestAddr+"/v1/logs", nil); code != http.StatusServiceUnavailable {
		t.Errorf("not ready: %d", code)
	}
	f.install(&fakeSession{target: "https://granted.example/", ready: true})
	for name, code := range map[string]int{
		"rebinding host": post("http://evil.example:4320/v1/logs", nil),
		"browser origin": post("http://"+forwardTestAddr+"/v1/logs", http.Header{"Origin": {"https://evil.example"}}),
		"query":          post("http://"+forwardTestAddr+"/v1/logs?a=b", nil),
	} {
		want := http.StatusForbidden
		if name == "query" {
			want = http.StatusBadRequest
		}
		if code != want {
			t.Errorf("%s: %d, want %d", name, code, want)
		}
	}
	if code := post("http://localhost:4320/v1/metrics", nil); code != http.StatusAccepted {
		t.Errorf("localhost host: %d", code)
	}
}

// forwardClock is a fake clock that the forwarder's waits advance.
type forwardClock struct {
	now   time.Time
	waits []time.Duration
	stop  func() bool
}

func (c *forwardClock) wait(ctx context.Context, d time.Duration) error {
	c.waits = append(c.waits, d)
	c.now = c.now.Add(d)
	if c.stop != nil && c.stop() {
		return context.Canceled
	}
	return ctx.Err()
}

func TestForwardRefreshesLinkBeforeExpiryAndClosesOld(t *testing.T) {
	clock := &forwardClock{now: time.Unix(1_000_000, 0)}
	var sessions []*fakeSession
	var notes []string
	f := &forwarder{
		addr: forwardTestAddr,
		connect: func(context.Context) (forwardSession, time.Time, error) {
			s := &fakeSession{ready: true}
			sessions = append(sessions, s)
			return s, clock.now.Add(10 * time.Minute), nil
		},
		wait:  clock.wait,
		now:   func() time.Time { return clock.now },
		notef: func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) },
		ready: func() {},
	}
	clock.stop = func() bool { return len(sessions) == 3 }
	if err := f.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !sessions[0].isClosed() || !sessions[1].isClosed() || sessions[2].isClosed() {
		t.Errorf("closed = %v %v %v; want only the replaced ones", sessions[0].closed, sessions[1].closed, sessions[2].closed)
	}
	// 10 min link: replaced 2 min (the lead cap) before expiry.
	var held time.Duration
	for _, w := range clock.waits[:len(clock.waits)/2] {
		held += w
	}
	if held < 7*time.Minute || held > 8*time.Minute+forwardHealthPoll {
		t.Errorf("first session held %s, want about 8m", held)
	}
	if len(notes) != 0 {
		t.Errorf("notes on a healthy refresh: %q", notes)
	}
}

func TestForwardReplacesDegradedSessionWithBackoff(t *testing.T) {
	clock := &forwardClock{now: time.Unix(1_000_000, 0)}
	connects := 0
	f := &forwarder{
		addr: forwardTestAddr,
		connect: func(context.Context) (forwardSession, time.Time, error) {
			connects++
			return &fakeSession{ready: false}, time.Time{}, nil
		},
		wait:  clock.wait,
		now:   func() time.Time { return clock.now },
		notef: func(string, ...any) {},
		ready: func() {},
	}
	clock.stop = func() bool { return connects == 4 }
	if err := f.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// Waits between connects grow: each is at least half its back-off.
	for i, want := range []time.Duration{forwardBackoffInitial, 2 * forwardBackoffInitial, 4 * forwardBackoffInitial} {
		if got := clock.waits[i]; got < want/2 || got >= want {
			t.Errorf("wait %d = %s, want in [%s, %s)", i, got, want/2, want)
		}
	}
}

func TestForwardExitsWhenGrantIsGoneAndNeverLogsSecrets(t *testing.T) {
	clock := &forwardClock{now: time.Unix(1_000_000, 0)}
	connects := 0
	var notes []string
	secret := "https://qurl.link/#secret-link-fragment"
	f := &forwarder{
		addr: forwardTestAddr,
		connect: func(context.Context) (forwardSession, time.Time, error) {
			connects++
			if connects == 1 {
				return nil, time.Time{}, fmt.Errorf("transport to %s: %w", secret, consume.ErrCRIDLinkRateLimited)
			}
			return nil, time.Time{}, fmt.Errorf("%s: %w", secret, consume.ErrCRIDNotFound)
		},
		wait:  clock.wait,
		now:   func() time.Time { return clock.now },
		notef: func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) },
		ready: func() {},
	}
	err := f.run(context.Background())
	if !errors.Is(err, consume.ErrCRIDNotFound) || exitcode.FromError(err) != exitcode.NotFound {
		t.Fatalf("run = %v, want not found", err)
	}
	if connects != 1+forwardNotFoundLimit {
		t.Errorf("connects = %d, want %d", connects, 1+forwardNotFoundLimit)
	}
	if clock.waits[0] < forwardBackoffRateLimit/2 {
		t.Errorf("rate-limited wait = %s, want at least %s", clock.waits[0], forwardBackoffRateLimit/2)
	}
	for _, note := range notes {
		if strings.Contains(note, "secret") || strings.Contains(note, "qurl.link") {
			t.Errorf("note leaks the link: %q", note)
		}
	}
}

func TestForwardStopsAtOnceOnClosedResource(t *testing.T) {
	f := &forwarder{
		connect: func(context.Context) (forwardSession, time.Time, error) {
			return nil, time.Time{}, consume.ErrCRIDResourceClosed
		},
		wait: func(context.Context, time.Duration) error { t.Fatal("waited on a final answer"); return nil },
	}
	if err := f.run(context.Background()); !errors.Is(err, consume.ErrCRIDResourceClosed) {
		t.Fatalf("run = %v", err)
	}
}

func TestForwardRefreshAt(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for lifetime, lead := range map[time.Duration]time.Duration{
		time.Hour:        forwardRefreshLeadMax,
		5 * time.Minute:  time.Minute,
		30 * time.Second: 6 * time.Second,
	} {
		if got := forwardRefreshAt(now, now.Add(lifetime)); !got.Equal(now.Add(lifetime - lead)) {
			t.Errorf("lifetime %s: refresh at %s, want %s before expiry", lifetime, now.Add(lifetime).Sub(got), lead)
		}
	}
	if !forwardRefreshAt(now, time.Time{}).IsZero() {
		t.Error("unknown expiry must not schedule a refresh")
	}
}

func TestForwardBacksOffWhenRefreshIsDueAtOnce(t *testing.T) {
	// A local clock ahead of the service's makes every link look expired.
	clock := &forwardClock{now: time.Unix(1_000_000, 0)}
	connects := 0
	f := &forwarder{
		addr: forwardTestAddr,
		connect: func(context.Context) (forwardSession, time.Time, error) {
			connects++
			return &fakeSession{ready: true}, clock.now.Add(-time.Hour), nil
		},
		wait:  clock.wait,
		now:   func() time.Time { return clock.now },
		notef: func(string, ...any) {},
		ready: func() {},
	}
	clock.stop = func() bool { return connects == 4 }
	if err := f.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(clock.waits) < 3 || clock.waits[2] < 2*forwardBackoffInitial {
		t.Errorf("waits = %v, want growing back-off between connects", clock.waits)
	}
}

func TestForwardResetsBackoffAfterALongHealthySession(t *testing.T) {
	clock := &forwardClock{now: time.Unix(1_000_000, 0)}
	connects := 0
	session := &fakeSession{ready: true}
	f := &forwarder{
		addr: forwardTestAddr,
		connect: func(context.Context) (forwardSession, time.Time, error) {
			connects++
			if connects <= 4 {
				return nil, time.Time{}, consume.ErrCRIDLinkUnavailable
			}
			return session, time.Time{}, nil
		},
		wait:  clock.wait,
		now:   func() time.Time { return clock.now },
		notef: func(string, ...any) {},
		ready: func() {},
	}
	polls := 0
	clock.stop = func() bool {
		if connects == 5 {
			polls++
			if polls == 100 { // healthy for 100 polls, then lost
				session.mu.Lock()
				session.ready = false
				session.mu.Unlock()
			}
		}
		return connects == 6
	}
	if err := f.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// The wait before the sixth connect; the last one follows it.
	if last := clock.waits[len(clock.waits)-2]; last >= forwardBackoffInitial {
		t.Errorf("wait after a long healthy session = %s, want the first back-off step", last)
	}
}

// blockingSession holds each request until release is closed.
type blockingSession struct {
	fakeSession
	started chan struct{}
	release chan struct{}
}

func (s *blockingSession) DoDescendant(ctx context.Context, segments []string, build qurl.PortalRequestBuilder, options ...qurl.PortalRequestOption) (*http.Response, error) {
	close(s.started)
	<-s.release
	if s.isClosed() {
		return nil, qurl.ErrPortalOpenerClosed
	}
	return s.fakeSession.DoDescendant(ctx, segments, build, options...)
}

func TestForwardSwapWaitsForInFlightRequests(t *testing.T) {
	old := &blockingSession{
		fakeSession: fakeSession{target: "https://granted.example/", ready: true},
		started:     make(chan struct{}), release: make(chan struct{}),
	}
	f := &forwarder{addr: forwardTestAddr}
	f.install(old)
	done := make(chan int)
	go func() {
		done <- serveForward(f, httptest.NewRequest(http.MethodPost, "http://"+forwardTestAddr+"/v1/logs", strings.NewReader("x"))).Code
	}()
	<-old.started
	swapped := make(chan struct{})
	go func() {
		f.install(&fakeSession{target: "https://granted.example/", ready: true})
		close(swapped)
	}()
	select {
	case <-swapped:
		t.Fatal("old session closed while a request was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(old.release)
	if code := <-done; code != http.StatusAccepted {
		t.Errorf("in-flight request = %d", code)
	}
	<-swapped
	if !old.isClosed() {
		t.Error("old session not closed after the swap")
	}
}
