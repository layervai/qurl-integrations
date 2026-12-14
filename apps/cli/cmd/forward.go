package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/layervai/qurl-go/qurl"
	"github.com/spf13/cobra"

	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/consume"
	"github.com/layervai/qurl-integrations/apps/cli/internal/cridux"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

const (
	msgForwardListenRequired = "provide --listen with a local address, e.g. --listen 127.0.0.1:4320"
	msgForwardListenLoopback = "--listen must be 127.0.0.1:<port> or [::1]:<port>; forward never listens on another address"
	msgForwardNoIdentity     = "this device has no registered identity that forward can use (%s). Run qurl whoami on this machine with the same user and settings, then ask the publisher to allow its public key"
	msgForwardNotOffered     = "this install's deployment settings do not offer a link for a CRID"
	msgForwardReady          = "Forwarding http://%s to %s."
	msgForwardRetry          = "No access to the resource yet (%s). Trying again in %s; requests get 503 until then."
	msgForwardOpenFailed     = "the resource could not be opened"
	msgForwardLinkUnusable   = "the link could not be used"
	msgForwardRenew          = "Access to the resource ended. Asking for a new link."
)

// Forwarder timing. A link is asked for again well before it expires, so a
// collector never sees the gap; failures back off with jitter so many hosts
// behind one address stay inside the service's per-address link limit.
const (
	forwardHealthPoll       = 5 * time.Second
	forwardRefreshLeadMax   = 2 * time.Minute
	forwardBackoffInitial   = 2 * time.Second
	forwardBackoffMax       = 5 * time.Minute
	forwardBackoffRateLimit = time.Minute
	forwardNotFoundLimit    = 5
	forwardRequestTimeout   = time.Minute
	forwardShutdownTimeout  = 10 * time.Second
	// forwardMinHold is the least time a session serves before a planned
	// refresh; sooner (a clock ahead of the service's) backs off instead.
	forwardMinHold = 30 * time.Second
)

// forwardSession is the part of *qurl.PortalOpener the forwarder uses; tests
// replace it.
type forwardSession interface {
	Do(context.Context, qurl.PortalRequestBuilder, ...qurl.PortalRequestOption) (*http.Response, error)
	DoDescendant(context.Context, []string, qurl.PortalRequestBuilder, ...qurl.PortalRequestOption) (*http.Response, error)
	Health() qurl.PortalOpenerHealth
	Close() error
}

func forwardCmd(opts *globalOpts) *cobra.Command {
	var listen string
	cmd := &cobra.Command{
		Use:   "forward <CRID>",
		Short: "Serve a private resource on a local address for this device",
		Long: `Serve a resource you may open on a local address, so local programs can
send HTTP requests to it, for example an OpenTelemetry Collector.

forward uses this device's registered identity and never creates one. It
works on the resource owner's devices and on the devices the publisher
allowed. It keeps access to the resource on its own: it asks for a new link
before the current one expires.

Each request keeps its method, path, body, Content-Type and Content-Encoding,
and gets the resource's status and body back. While there is no access, it
gets 503, so a client with a retry queue keeps its data. A request with a
query string gets 400.

forward runs until it is stopped (Ctrl-C or SIGTERM, exit code 130). It exits
with code 5 when the service keeps answering "not found": the resource was
removed or this device is no longer allowed. It writes nothing on stdout.`,
		Example: "  qurl forward " + exampleCRID + " --listen 127.0.0.1:4320",
		Args:    exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if listen == "" {
				return exitcode.UsageError(errors.New(msgForwardListenRequired))
			}
			addr, err := forwardListenAddress(listen)
			if err != nil {
				return err
			}
			return runForward(cmd.Context(), opts, args[0], addr)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "local address to serve on: 127.0.0.1:<port> or [::1]:<port>")
	return cmd
}

// forwardListenAddress accepts only a literal loopback address and an
// explicit port: the forwarder acts with this device's access, so nothing
// off this machine may reach it.
func forwardListenAddress(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return "", exitcode.UsageError(errors.New(msgForwardListenLoopback))
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", exitcode.UsageError(errors.New(msgForwardListenLoopback))
	}
	return net.JoinHostPort(host, port), nil
}

// errForwardNoIdentity carries only the fixed reason word, never a path.
type errForwardNoIdentity struct{ why connectorstate.NoDeviceKey }

func (e errForwardNoIdentity) Error() string { return fmt.Sprintf(msgForwardNoIdentity, e.why) }
func (errForwardNoIdentity) Unwrap() error   { return qurl.ErrCredentialStateNotFound }

func runForward(ctx context.Context, opts *globalOpts, operand, addr string) error {
	assessment, err := cridux.Assess(operand)
	if err != nil {
		return err
	}
	if err := requireCRID(assessment); err != nil {
		return err
	}
	resourceCRID := assessment.Input
	// Read the key once only to refuse a machine without a usable identity
	// before anything is sent: forward never enrolls one.
	key, why := opts.readDeviceKey(ctx)
	clear(key)
	if why != "" {
		return errForwardNoIdentity{why: why}
	}
	offered, err := opts.cridLinkOffered()
	if err != nil {
		return err
	}
	if !offered {
		return fmt.Errorf("%w (%s)", consume.ErrAccessNotConfigured, msgForwardNotOffered)
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	printer := opts.printer()
	opener := &consume.AccessOpener{LookupEnv: opts.lookupEnv}
	f := &forwarder{
		addr: addr,
		connect: func(ctx context.Context) (forwardSession, time.Time, error) {
			return opts.connectForward(ctx, opener, resourceCRID)
		},
		wait:  waitHeadlessNativeRetry,
		now:   time.Now,
		notef: printer.Notef,
		ready: func() { printer.Notef(msgForwardReady, addr, resourceCRID) },
	}
	// WriteTimeout bounds a client that stops reading, so a session swap
	// and shutdown never wait on it for long.
	server := &http.Server{Handler: f, ReadHeaderTimeout: 10 * time.Second, WriteTimeout: forwardRequestTimeout + 10*time.Second}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			cancel(err)
		}
	}()

	runErr := f.run(runCtx)
	if errors.Is(runErr, context.Canceled) {
		// The signal, or the reason the server stopped.
		runErr = context.Cause(runCtx)
	}
	shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), forwardShutdownTimeout)
	defer stop()
	if server.Shutdown(shutdownCtx) != nil {
		_ = server.Close()
	}
	f.install(nil)
	return runErr
}

// connectForward asks for a link as this device, verifies it against the CRID
// and starts a self-renewing opener for it. It returns when the link expires,
// or the zero time when the service did not say.
func (opts *globalOpts) connectForward(ctx context.Context, opener *consume.AccessOpener, resourceCRID string) (forwardSession, time.Time, error) {
	link, err := opts.linkAsDevice(ctx, opts.deviceKeyOnDemand(ctx), resourceCRID)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := opts.verifyLink(ctx, link.QURL, resourceCRID); err != nil {
		return nil, time.Time{}, err
	}
	session, err := opener.PortalOpener(link.QURL, resourceCRID)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := session.Start(ctx); err != nil {
		_ = session.Close()
		// The SDK's text is not shown: only a fixed message is.
		return nil, time.Time{}, errForwardOpenFailed
	}
	return session, link.ExpiresAt, nil
}

var errForwardOpenFailed = errors.New(msgForwardOpenFailed)

// forwardReason is the fixed text logged for a failed connect. Other error
// text is never logged: it can quote addresses that carry access.
func forwardReason(err error) string {
	for _, known := range []error{
		consume.ErrCRIDNotFound, consume.ErrCRIDLinkRateLimited, consume.ErrCRIDLinkUnavailable,
		consume.ErrCRIDLinkNoAnswer, consume.ErrCRIDPublisherOffline, consume.ErrCRIDLinkRefused, errForwardOpenFailed,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return msgForwardLinkUnusable
}

// forwardConn is one installed session. inFlight lets a replaced session
// finish the requests it is serving before it is closed.
type forwardConn struct {
	session  forwardSession
	inFlight sync.RWMutex
}

type forwarder struct {
	addr    string
	connect func(context.Context) (forwardSession, time.Time, error)
	wait    func(context.Context, time.Duration) error
	now     func() time.Time
	notef   func(string, ...any)
	ready   func()
	current atomic.Pointer[forwardConn]
}

// run keeps one session installed until ctx ends (its error) or the grant is
// gone (that error). A new session is installed before the old one is closed.
func (f *forwarder) run(ctx context.Context) error {
	var delay time.Duration
	notFound := 0
	for {
		session, expiresAt, err := f.connect(ctx)
		if ctx.Err() != nil {
			if session != nil {
				_ = session.Close()
			}
			return ctx.Err()
		}
		if err != nil {
			if final := forwardFinal(err, &notFound); final != nil {
				return final
			}
			delay = forwardBackoff(delay, errors.Is(err, consume.ErrCRIDLinkRateLimited))
			wait := forwardJitter(delay)
			f.notef(msgForwardRetry, forwardReason(err), wait.Round(time.Second))
			if err := f.wait(ctx, wait); err != nil {
				return err
			}
			continue
		}
		notFound = 0
		f.install(session)
		f.ready()
		installedAt := f.now()
		degraded, err := f.hold(ctx, session, expiresAt)
		if err != nil {
			return err
		}
		lived := f.now().Sub(installedAt)
		if lived >= forwardBackoffMax {
			delay = 0
		}
		if !degraded && lived >= forwardMinHold {
			continue
		}
		// A session that lost access, or is due for refresh too soon, is
		// replaced with back-off too, so it never turns into a stream of
		// link requests. A healthy one keeps serving meanwhile.
		if degraded {
			f.notef(msgForwardRenew)
		}
		delay = forwardBackoff(delay, false)
		if err := f.wait(ctx, forwardJitter(delay)); err != nil {
			return err
		}
	}
}

// hold returns when the session should be replaced: degraded is true when
// it lost access, false when its link is close to expiry.
func (f *forwarder) hold(ctx context.Context, session forwardSession, expiresAt time.Time) (degraded bool, err error) {
	refreshAt := forwardRefreshAt(f.now(), expiresAt)
	for {
		if !session.Health().Ready {
			return true, nil
		}
		if !refreshAt.IsZero() && !f.now().Before(refreshAt) {
			return false, nil
		}
		if err := f.wait(ctx, forwardHealthPoll); err != nil {
			return false, err
		}
	}
}

// install makes session the one requests use and closes the previous one
// once its in-flight requests are done.
func (f *forwarder) install(session forwardSession) {
	var next *forwardConn
	if session != nil {
		next = &forwardConn{session: session}
	}
	if old := f.current.Swap(next); old != nil {
		old.inFlight.Lock()
		_ = old.session.Close()
		old.inFlight.Unlock()
	}
}

// forwardFinal returns err when forward must stop on it: an answer that
// will not change, or "not found" forwardNotFoundLimit times in a row.
func forwardFinal(err error, notFound *int) error {
	if forwardFatal(err) {
		return err
	}
	if !errors.Is(err, consume.ErrCRIDNotFound) {
		*notFound = 0
		return nil
	}
	*notFound++
	if *notFound >= forwardNotFoundLimit {
		return err
	}
	return nil
}

func forwardFatal(err error) bool {
	return errors.Is(err, consume.ErrCRIDResourceClosed) ||
		errors.Is(err, consume.ErrCRIDLinkRequestRejected) ||
		errors.Is(err, errCRIDNotRequestable) ||
		errors.Is(err, errDeviceKeyRefused) ||
		errors.Is(err, consume.ErrAccessNotConfigured)
}

// forwardRefreshAt is when a link that expires at expiresAt is replaced: a
// fifth of its remaining lifetime early, at most forwardRefreshLeadMax.
func forwardRefreshAt(now, expiresAt time.Time) time.Time {
	if expiresAt.IsZero() {
		return time.Time{}
	}
	return expiresAt.Add(-min(expiresAt.Sub(now)/5, forwardRefreshLeadMax))
}

func forwardBackoff(previous time.Duration, rateLimited bool) time.Duration {
	next := min(max(previous*2, forwardBackoffInitial), forwardBackoffMax)
	if rateLimited {
		next = max(next, forwardBackoffRateLimit)
	}
	return next
}

// forwardJitter spreads a wait over [d/2, d) so hosts that failed together
// do not ask again together.
func forwardJitter(d time.Duration) time.Duration {
	return d/2 + mathrand.N(d/2) //nolint:gosec // Jitter needs no secrecy.
}

func (f *forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Only a local client that addressed this listener: a web page cannot
	// reach the resource through it by DNS rebinding (Host) or a
	// cross-site form (Origin).
	_, port, _ := net.SplitHostPort(f.addr)
	if (r.Host != f.addr && r.Host != net.JoinHostPort("localhost", port)) || r.Header.Get("Origin") != "" {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" {
		// The SDK sends only to the granted address and its descendants.
		http.Error(w, "query strings are not forwarded", http.StatusBadRequest)
		return
	}
	segments, ok := forwardPathSegments(r.URL)
	if !ok {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	var conn *forwardConn
	for {
		if conn = f.current.Load(); conn == nil {
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		conn.inFlight.RLock()
		if f.current.Load() == conn {
			break
		}
		// Replaced while waiting for the lock: use the new session.
		conn.inFlight.RUnlock()
	}
	defer conn.inFlight.RUnlock()

	ctx, cancel := context.WithTimeout(r.Context(), forwardRequestTimeout)
	defer cancel()
	build := func(target *url.URL) (*http.Request, error) {
		var body io.Reader = http.NoBody
		if r.ContentLength != 0 {
			body = r.Body
		}
		req, err := http.NewRequestWithContext(ctx, r.Method, target.String(), body)
		if err != nil {
			return nil, err
		}
		req.ContentLength = r.ContentLength
		forwardHeaders(req.Header, r.Header, "Content-Type", "Content-Encoding")
		return req, nil
	}
	var resp *http.Response
	var err error
	if len(segments) == 0 {
		resp, err = conn.session.Do(ctx, build, qurl.RejectPortalRedirects())
	} else {
		resp, err = conn.session.DoDescendant(ctx, segments, build, qurl.RejectPortalRedirects())
	}
	if err != nil {
		// The error text can name the granted address, so it is not shown.
		http.Error(w, http.StatusText(forwardErrorStatus(err)), forwardErrorStatus(err))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	forwardHeaders(w.Header(), resp.Header, "Content-Type", "Content-Encoding", "Retry-After")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func forwardErrorStatus(err error) int {
	switch {
	case errors.Is(err, qurl.ErrPortalOpenerNotReady), errors.Is(err, qurl.ErrPortalOpenerNotStarted), errors.Is(err, qurl.ErrPortalOpenerClosed):
		return http.StatusServiceUnavailable
	case errors.Is(err, qurl.ErrInvalidContentRequest):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

// forwardPathSegments splits the escaped path into decoded segments; the SDK
// encodes them again and refuses any that could leave the granted address.
func forwardPathSegments(u *url.URL) ([]string, bool) {
	path := strings.TrimPrefix(u.EscapedPath(), "/")
	if path == "" {
		return nil, true
	}
	raw := strings.Split(path, "/")
	segments := make([]string, 0, len(raw))
	for _, s := range raw {
		decoded, err := url.PathUnescape(s)
		if err != nil {
			return nil, false
		}
		segments = append(segments, decoded)
	}
	return segments, true
}

func forwardHeaders(dst, src http.Header, names ...string) {
	for _, name := range names {
		if v := src.Values(name); len(v) > 0 {
			dst[name] = v
		}
	}
}

var _ forwardSession = (*qurl.PortalOpener)(nil)
