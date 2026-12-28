package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	qurl "github.com/layervai/qurl-go/qurl"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/apitest"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/agent"
	connectordaemon "github.com/layervai/qurl-integrations/apps/cli/internal/connector/daemon"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

type recordingShareDaemon struct {
	ensures   int
	reloads   int
	ensureErr error
	reloadErr error
}

type diagnosticDaemonRegistry struct{ share connectorstate.LocalShare }

func (r *diagnosticDaemonRegistry) List(context.Context) ([]connectorstate.LocalShare, error) {
	return []connectorstate.LocalShare{r.share}, nil
}

func (r *diagnosticDaemonRegistry) DisableAtCurrentEpoch(context.Context, string, uint64) (*connectorstate.LocalShare, error) {
	return &r.share, nil
}

// scriptedGroupRunner drives the manager's per-route diagnostics from a live
// session group: onStart fires the group's callbacks (serving, retry,
// resource-gone) so a test can materialize any diagnostic the IPC surface must
// report. Run blocks until its context ends, keeping the group running.
type scriptedGroupRunner struct {
	cfg     connectordaemon.GroupConfig
	onStart func(*connectordaemon.GroupConfig)
}

func (r *scriptedGroupRunner) Run(ctx context.Context) error {
	if r.onStart != nil {
		r.onStart(&r.cfg)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (*scriptedGroupRunner) SetRoutes(context.Context, []connectorshare.LocalHTTPRoute) error {
	return nil
}
func (*scriptedGroupRunner) RestartRoute(context.Context, string) error { return nil }
func (*scriptedGroupRunner) RouteStates() map[string]connectorshare.RouteState {
	return map[string]connectorshare.RouteState{}
}

type diagnosticDaemonFactory struct {
	onStart func(*connectordaemon.GroupConfig)
}

func (f diagnosticDaemonFactory) NewGroupRunner(_ context.Context, cfg *connectordaemon.GroupConfig) (connectordaemon.GroupRunner, error) {
	return &scriptedGroupRunner{cfg: *cfg, onStart: f.onStart}, nil
}

// failRouteTimes fires the group's per-route failure callback the given number
// of times so the manager records a retrying diagnostic at that attempt count.
func failRouteTimes(cfg *connectordaemon.GroupConfig, cause error, times int) {
	if cfg.Events.OnRouteFailed == nil || len(cfg.Routes) == 0 {
		return
	}
	for i := 0; i < times; i++ {
		cfg.Events.OnRouteFailed(cfg.Routes[0].RouteID, cause)
	}
}

func (d *recordingShareDaemon) Ensure(context.Context) error {
	d.ensures++
	return d.ensureErr
}

type failPutRegistry struct {
	localShareRegistry
	err error
}

func (r *failPutRegistry) Put(context.Context, *connectorstate.LocalShare) error { return r.err }

type failNextSetDesiredRegistry struct {
	localShareRegistry
	err   error
	calls int
}

func (r *failNextSetDesiredRegistry) SetDesired(ctx context.Context, id, desired string, epoch uint64) (*connectorstate.LocalShare, error) {
	r.calls++
	if r.calls == 1 {
		return nil, r.err
	}
	return r.localShareRegistry.SetDesired(ctx, id, desired, epoch)
}

type journeyAdmitter struct {
	host     string
	openTime time.Duration
	serving  chan struct{}
	once     sync.Once
	mu       sync.Mutex
	next     uint64
}

func (a *journeyAdmitter) Admit(_ context.Context, knockResourceID, resourceID string) (connectorshare.Admission, error) {
	runID, err := qurl.NewCycleRunID()
	if err != nil {
		return connectorshare.Admission{}, err
	}
	a.mu.Lock()
	a.next++
	sessionID := a.next
	a.mu.Unlock()
	openTime := a.openTime
	if openTime <= 0 {
		openTime = time.Hour
	}
	return connectorshare.Admission{
		KnockResourceID: knockResourceID, ResourcePublicKey: resourceID,
		RunID: runID, RunAttempt: 1, Token: "ac-hermetic", ResourceHost: a.host,
		SessionID: sessionID,
		SessionReceipt: qurl.NativeSessionReceipt{
			CellID: "cell0", SessionID: sessionID, SessionIssuedAtMillis: time.Now().UnixMilli(),
			RunID: runID, RunAttempt: 1,
		},
		OpenTime: openTime,
	}, nil
}

func (a *journeyAdmitter) admissions() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.next
}

func (*journeyAdmitter) Retire(context.Context, connectorshare.Admission) error { return nil }
func (a *journeyAdmitter) MarkServingHealthy() error {
	a.once.Do(func() { close(a.serving) })
	return nil
}
func (*journeyAdmitter) Close() error { return nil }

type journeyDaemon struct {
	registry *connectorstate.LocalShareRegistry
	admitter *journeyAdmitter
	version  string
	caFile   string

	mu      sync.Mutex
	manager *connectordaemon.Manager
	cancel  context.CancelFunc
	done    chan error
}

func (d *journeyDaemon) Ensure(ctx context.Context) error {
	d.mu.Lock()
	if d.manager == nil {
		common, err := connectordaemon.ConfiguredFRPCommon(2, 5, d.caFile, "example.com")
		if err != nil {
			d.mu.Unlock()
			return err
		}
		factory, err := connectordaemon.NewNativeGroupFactory(d.admitter, common, d.version)
		if err != nil {
			d.mu.Unlock()
			return err
		}
		manager, err := connectordaemon.NewManager(d.registry, factory)
		if err != nil {
			d.mu.Unlock()
			return err
		}
		runCtx, cancel := context.WithCancel(context.Background())
		d.manager, d.cancel, d.done = manager, cancel, make(chan error, 1)
		go func() { d.done <- manager.Run(runCtx) }()
	}
	d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// JobController.Ensure reloads an existing daemon after durable intent changes.
	d.manager.Trigger()
	return nil
}

func (d *journeyDaemon) ReloadIfRunning(context.Context) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.manager == nil {
		return false, nil
	}
	d.manager.Trigger()
	return true, nil
}

func (d *journeyDaemon) close() {
	d.mu.Lock()
	cancel, done := d.cancel, d.done
	d.cancel = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (d *recordingShareDaemon) ReloadIfRunning(context.Context) (bool, error) {
	d.reloads++
	return true, d.reloadErr
}

type sharingErrorClient struct {
	qurlapi.Client
	err error
}

func (c sharingErrorClient) Sharing(ctx context.Context, _ string) (*qurlapi.Sharing, error) {
	<-ctx.Done()
	return nil, c.err
}

type restartReconcileClient struct {
	qurlapi.Client
	restartErr error
	restarted  *qurlapi.Sharing
	current    *qurlapi.Sharing
	sharingErr error
}

func (c restartReconcileClient) RestartSharing(context.Context, string) (*qurlapi.Sharing, error) {
	return c.restarted, c.restartErr
}

func (c restartReconcileClient) Sharing(context.Context, string) (*qurlapi.Sharing, error) {
	return c.current, c.sharingErr
}

type setSharingClient struct {
	qurlapi.Client
	off         *qurlapi.Sharing
	requestedID string
}

func (c *setSharingClient) SetSharing(_ context.Context, id string, _ qurlapi.DesiredState) (*qurlapi.Sharing, error) {
	c.requestedID = id
	return c.off, nil
}

func TestCompensateShareChangeUsesOnlyTrustedLocalIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		sharing *qurlapi.Sharing
	}{
		{name: "nil rejected response"},
		{name: "mismatched rejected response", sharing: &qurlapi.Sharing{ResourceID: "wrong-resource", CRID: "wrong-crid"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			registry, err := openOwnedTestShareRegistry(connectorStateTestDir(t))
			if err != nil {
				t.Fatal(err)
			}
			local := localShareFixture(srv)
			local.DesiredState = "on"
			local.ServingEpoch = 4
			if err := registry.Put(context.Background(), &local); err != nil {
				t.Fatal(err)
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", 5, "stopped"))
			client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "compensation-test"})
			if err != nil {
				t.Fatal(err)
			}
			cause := errors.New("rejected lifecycle response")
			err = compensateShareChange(cause, true, client, registry, &local, test.sharing)
			if !errors.Is(err, cause) {
				t.Fatalf("compensation error = %v, want original cause", err)
			}
			requests := srv.Requests()
			if len(requests) != 1 || requests[0].Method != http.MethodPut || requests[0].Path != path {
				t.Fatalf("compensation requests = %#v, want trusted local path %s", requests, path)
			}
			stored, err := registry.Get(context.Background(), local.ResourceID)
			if err != nil || stored.DesiredState != "off" || stored.ServingEpoch != 5 {
				t.Fatalf("compensated local state = %+v, %v", stored, err)
			}
		})
	}
}

func TestCompensateShareChangeRejectsUntrustedOffEpoch(t *testing.T) {
	srv := apitest.NewServer(t)
	registry, err := openOwnedTestShareRegistry(connectorStateTestDir(t))
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	local.DesiredState = "on"
	local.ServingEpoch = 4
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	other := apitest.GenerateResourceKey(t)
	client := &setSharingClient{off: &qurlapi.Sharing{
		ResourceID: other.ResourceID, CRID: other.CRID, DesiredState: qurlapi.DesiredStateOff,
		ServingEpoch: 999, ConnectionState: qurlapi.ConnectionStopped,
	}}
	cause := errors.New("rejected lifecycle response")
	err = compensateShareChange(cause, true, client, registry, &local, nil)
	if client.requestedID != local.CRID {
		t.Fatalf("compensation requested %q, want trusted local CRID %q", client.requestedID, local.CRID)
	}
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "response identity does not match") {
		t.Fatalf("compensation error = %v, want cause plus identity rejection", err)
	}
	stored, err := registry.Get(context.Background(), local.ResourceID)
	if err != nil || stored.DesiredState != "on" || stored.ServingEpoch != 4 {
		t.Fatalf("untrusted compensation changed local state = %+v, %v", stored, err)
	}
}

func TestRestartReconciliationRejectsEmptyAuthoritativeState(t *testing.T) {
	restartErr := errors.New("restart response lost")
	_, err := restartSharingReconciled(context.Background(), restartReconcileClient{restartErr: restartErr}, "trusted-crid", &qurlapi.Sharing{
		ResourceID: "trusted-resource", CRID: "trusted-crid", DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 4,
	})
	if !errors.Is(err, restartErr) || !strings.Contains(err.Error(), "authoritative state did not advance") ||
		!strings.Contains(err.Error(), "resulting sharing state is empty") {
		t.Fatalf("restart reconciliation error = %v, want safe ambiguity error", err)
	}
}

func TestRestartSuccessfulResponseRequiresExactEpochAdvance(t *testing.T) {
	prior := &qurlapi.Sharing{
		ResourceID: "trusted-resource", CRID: "trusted-crid",
		DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 4,
	}
	tests := []struct {
		name    string
		result  *qurlapi.Sharing
		wantErr bool
	}{
		{name: "same epoch", result: &qurlapi.Sharing{
			ResourceID: prior.ResourceID, CRID: prior.CRID,
			DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 4,
		}, wantErr: true},
		{name: "lower epoch", result: &qurlapi.Sharing{
			ResourceID: prior.ResourceID, CRID: prior.CRID,
			DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 3,
		}, wantErr: true},
		{name: "identity mismatch", result: &qurlapi.Sharing{
			ResourceID: "other-resource", CRID: prior.CRID,
			DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 5,
		}, wantErr: true},
		{name: "CRID mismatch", result: &qurlapi.Sharing{
			ResourceID: prior.ResourceID, CRID: "other-crid",
			DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 5,
		}, wantErr: true},
		{name: "wrong desired state", result: &qurlapi.Sharing{
			ResourceID: prior.ResourceID, CRID: prior.CRID,
			DesiredState: qurlapi.DesiredStateOff, ServingEpoch: 5,
		}, wantErr: true},
		{name: "advanced", result: &qurlapi.Sharing{
			ResourceID: prior.ResourceID, CRID: prior.CRID,
			DesiredState: qurlapi.DesiredStateOn, ServingEpoch: 5,
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := restartSharingReconciled(context.Background(), restartReconcileClient{restarted: test.result}, prior.CRID, prior)
			if test.wantErr {
				if !errors.Is(err, qurl.ErrInvalidAPIResponse) || got != nil {
					t.Fatalf("restart result = %+v, %v; want nil and ErrInvalidAPIResponse", got, err)
				}
				return
			}
			if err != nil || got != test.result {
				t.Fatalf("restart result = %+v, %v; want accepted advance", got, err)
			}
		})
	}
}

func TestRestartInvalidSameEpochResponseCompensatesOffBeforeDaemonHandoff(t *testing.T) {
	for _, priorDesired := range []string{"off", "on"} {
		t.Run("prior "+priorDesired, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			local := localShareFixture(srv)
			local.DesiredState = priorDesired
			if err := registry.Put(context.Background(), &local); err != nil {
				t.Fatal(err)
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			srv.Script(http.MethodGet, path, sharingResponse(t, srv, priorDesired, local.ServingEpoch, map[string]string{
				"off": "stopped", "on": "serving",
			}[priorDesired]))
			srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", local.ServingEpoch, "connecting"))
			srv.Script(http.MethodPut, path, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					DesiredState string `json:"desired_state"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode compensation request: %v", err)
				}
				if body.DesiredState != "off" {
					t.Errorf("compensation desired_state = %q, want off", body.DesiredState)
				}
				sharingResponse(t, srv, "off", local.ServingEpoch, "stopped")(w, r)
			})
			daemon := &recordingShareDaemon{}
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID},
				env: map[string]string{
					"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
				},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), "serving epoch") {
				t.Fatalf("invalid restart result code=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
			}
			requests := srv.Requests()
			if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodPut {
				t.Fatalf("restart compensation requests = %#v, want GET, POST, PUT", requests)
			}
			stored, err := registry.Get(context.Background(), local.ResourceID)
			if err != nil || stored.DesiredState != "off" || stored.ServingEpoch != local.ServingEpoch {
				t.Fatalf("restart compensation local state = %+v, %v", stored, err)
			}
			if daemon.ensures != 0 || daemon.reloads != 0 {
				t.Fatalf("invalid restart reached daemon handoff: %+v", daemon)
			}
		})
	}
}

func TestWaitForSharingReportsLastObservedStateWhenRequestUsesDeadline(t *testing.T) {
	srv := apitest.NewServer(t)
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "desired_state": "on",
			"connection_state": "connecting", "serving_epoch": 7,
		}, nil)
	})
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "wait-timeout-test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = waitForSharing(context.Background(), client, &connectorstate.LocalShare{
		ResourceID: srv.Key.ResourceID, CRID: srv.Key.CRID,
	}, 7, 250*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait error = %v, want context deadline classification", err)
	}
	for _, want := range []string{"did not start serving within 250ms", "desired=on", "connection=connecting", "serving_epoch=7"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("wait error = %q, want %q", err, want)
		}
	}
}

func TestWaitForSharingRetriesBoundedHungPollThenServes(t *testing.T) {
	srv := apitest.NewServer(t)
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, func(_ http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	})
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 7, "serving"))
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "wait-bounded-poll-test"})
	if err != nil {
		t.Fatal(err)
	}

	sharing, err := waitForSharingWithPollLimit(context.Background(), client, &connectorstate.LocalShare{
		ResourceID: srv.Key.ResourceID, CRID: srv.Key.CRID,
	}, 7, time.Second, 25*time.Millisecond)
	if err != nil || sharing == nil || sharing.ConnectionState != qurlapi.ConnectionServing {
		t.Fatalf("wait result after one hung poll = %+v, %v", sharing, err)
	}
	if got := len(srv.Requests()); got != 2 {
		t.Fatalf("sharing requests = %d, want one bounded timeout and one successful retry", got)
	}
}

func TestWaitForSharingIncludesRedactedDaemonRootCause(t *testing.T) {
	stateDir := connectorStateTestDir(t)
	local := connectorstate.LocalShare{
		ResourceID: "resource-a", CRID: "crid-a", DesiredState: "on", ServingEpoch: 1,
	}
	manager, err := connectordaemon.NewManager(&diagnosticDaemonRegistry{share: local}, diagnosticDaemonFactory{
		onStart: func(cfg *connectordaemon.GroupConfig) {
			failRouteTimes(cfg, &qurl.ServerDenyError{ErrCode: "52005"}, 3)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := &connectordaemon.IPCServer{
		StateDir: stateDir, SocketPath: stateSocketPath(t, stateDir), Manager: manager, JobVersion: "1/test",
	}
	go func() { done <- server.Run(ctx) }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	if err := (connectordaemon.IPCClient{SocketPath: stateSocketPath(t, stateDir)}).WaitReady(readyCtx); err != nil {
		readyCancel()
		cancel()
		t.Fatal(err)
	}
	readyCancel()
	waitCmdCondition(t, func() bool {
		return manager.Diagnostics()["resource-a"].RetryAttempt == 3
	}, "route reaches retry attempt 3")
	_, err = waitForSharingWithDiagnostics(context.Background(), &globalOpts{},
		sharingErrorClient{err: errors.New("temporary poll failure")}, &local, stateDir, 1, 10*time.Millisecond)
	for _, want := range []string{"failure category platform_denied", "failure code 52005", "retry attempt 3"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			cancel()
			t.Fatalf("diagnosed wait error = %v, want %q", err, want)
		}
	}
	cancel()
	if serverErr := <-done; !errors.Is(serverErr, context.Canceled) {
		t.Fatalf("daemon shutdown = %v", serverErr)
	}
}

// waitCmdCondition polls until condition holds or a short deadline passes.
func waitCmdCondition(t *testing.T, condition func() bool, description string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWaitForSharingSettlesStartingDiagnosticIntoRetryCause(t *testing.T) {
	stateDir := connectorStateTestDir(t)
	local := connectorstate.LocalShare{
		ResourceID: "resource-a", CRID: "crid-a", DesiredState: "on", ServingEpoch: 1,
	}
	// The route holds at the manager's seeded "starting" state, then transitions
	// to a retrying cause after a short delay, so the CLI's bounded settle poll
	// observes the handoff instead of a bare "starting" sample.
	manager, err := connectordaemon.NewManager(&diagnosticDaemonRegistry{share: local}, diagnosticDaemonFactory{
		onStart: func(cfg *connectordaemon.GroupConfig) {
			time.Sleep(30 * time.Millisecond)
			failRouteTimes(cfg, &qurl.ServerDenyError{ErrCode: "52029"}, 1)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := &connectordaemon.IPCServer{
		StateDir: stateDir, SocketPath: stateSocketPath(t, stateDir), Manager: manager, JobVersion: "1/test",
	}
	go func() { done <- server.Run(ctx) }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	if err := (connectordaemon.IPCClient{SocketPath: stateSocketPath(t, stateDir)}).WaitReady(readyCtx); err != nil {
		readyCancel()
		cancel()
		t.Fatal(err)
	}
	readyCancel()
	_, err = waitForSharingWithDiagnostics(context.Background(), &globalOpts{},
		sharingErrorClient{err: errors.New("temporary poll failure")}, &local, stateDir, 1, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "failure category platform_denied") ||
		!strings.Contains(err.Error(), "failure code 52029") || !strings.Contains(err.Error(), "retry attempt 1") {
		cancel()
		t.Fatalf("settled diagnostic error = %v, want the retry cause", err)
	}
	cancel()
	if serverErr := <-done; !errors.Is(serverErr, context.Canceled) {
		t.Fatalf("daemon shutdown = %v", serverErr)
	}
}

func TestWaitForSharingReportsMissingDaemonResourceDiagnostic(t *testing.T) {
	stateDir := connectorStateTestDir(t)
	manager, err := connectordaemon.NewManager(emptyForegroundRegistry{}, emptyForegroundFactory{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := &connectordaemon.IPCServer{
		StateDir: stateDir, SocketPath: stateSocketPath(t, stateDir), Manager: manager, JobVersion: "1/test",
	}
	go func() { done <- server.Run(ctx) }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	if err := (connectordaemon.IPCClient{SocketPath: stateSocketPath(t, stateDir)}).WaitReady(readyCtx); err != nil {
		readyCancel()
		cancel()
		t.Fatal(err)
	}
	readyCancel()
	local := &connectorstate.LocalShare{ResourceID: "resource-a", CRID: "crid-a", ServingEpoch: 1}
	_, err = waitForSharingWithDiagnostics(context.Background(), &globalOpts{},
		sharingErrorClient{err: errors.New("temporary poll failure")}, local, stateDir, 1, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "daemon running, resource diagnostic absent") ||
		!strings.Contains(err.Error(), "temporary poll failure") {
		cancel()
		t.Fatalf("diagnosed wait error = %v, want redacted missing-resource root cause", err)
	}
	cancel()
	if serverErr := <-done; !errors.Is(serverErr, context.Canceled) {
		t.Fatalf("daemon shutdown = %v", serverErr)
	}
}

func TestWaitForSharingPreservesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: "https://cancel.invalid", APIKey: testAPIKey, Version: "wait-cancel-test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = waitForSharing(ctx, client, &connectorstate.LocalShare{ResourceID: "resource-a", CRID: "crid-a"}, 1, time.Minute)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "did not start serving") {
		t.Fatalf("canceled wait error = %v, want unmodified caller cancellation", err)
	}
}

func TestWaitForSharingWithDiagnosticsPreservesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pollErr := errors.New("poll interrupted")
	_, err := waitForSharingWithDiagnostics(ctx, &globalOpts{}, sharingErrorClient{err: pollErr},
		&connectorstate.LocalShare{ResourceID: "resource-a", CRID: "crid-a"}, connectorStateTestDir(t), 1, time.Minute)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, pollErr) || strings.Contains(err.Error(), "daemon state") {
		t.Fatalf("canceled diagnosed wait error = %v, want the unmodified caller cancellation", err)
	}
}

func TestWaitForSharingPreservesFinalPollErrorAtDeadline(t *testing.T) {
	pollErr := errors.New("final sharing poll failed")
	_, err := waitForSharing(
		context.Background(),
		sharingErrorClient{err: pollErr},
		&connectorstate.LocalShare{ResourceID: "resource-a", CRID: "crid-a"},
		1,
		10*time.Millisecond,
	)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, pollErr) {
		t.Fatalf("wait error = %v, want deadline and final poll causes", err)
	}
}

func TestWaitForSharingRetriesTransientReadButNotAuthenticationFailure(t *testing.T) {
	t.Run("service unavailable then serving", func(t *testing.T) {
		srv := apitest.NewServer(t)
		path := "/v1/resources/" + srv.Key.CRID + "/sharing"
		srv.Script(http.MethodGet, path,
			func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			},
			sharingResponse(t, srv, "on", 7, "serving"),
		)
		client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "wait-retry-test"})
		if err != nil {
			t.Fatal(err)
		}
		sharing, err := waitForSharing(context.Background(), client, &connectorstate.LocalShare{
			ResourceID: srv.Key.ResourceID, CRID: srv.Key.CRID,
		}, 7, time.Second)
		if err != nil || sharing == nil || sharing.ConnectionState != qurlapi.ConnectionServing {
			t.Fatalf("wait result = %+v, %v", sharing, err)
		}
		if got := len(srv.Requests()); got != 2 {
			t.Fatalf("sharing requests = %d, want 2", got)
		}
	})

	t.Run("unauthorized fails immediately", func(t *testing.T) {
		srv := apitest.NewServer(t)
		path := "/v1/resources/" + srv.Key.CRID + "/sharing"
		srv.Script(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		})
		client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "wait-auth-test"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = waitForSharing(context.Background(), client, &connectorstate.LocalShare{
			ResourceID: srv.Key.ResourceID, CRID: srv.Key.CRID,
		}, 7, time.Second)
		var apiErr *qurlapi.Error
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wait error = %v, want HTTP 401", err)
		}
		if got := len(srv.Requests()); got != 1 {
			t.Fatalf("sharing requests = %d, want 1", got)
		}
	})

	t.Run("invalid success response fails immediately", func(t *testing.T) {
		srv := apitest.NewServer(t)
		path := "/v1/resources/" + srv.Key.CRID + "/sharing"
		srv.Script(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":`))
		})
		client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "wait-invalid-test"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = waitForSharing(context.Background(), client, &connectorstate.LocalShare{
			ResourceID: srv.Key.ResourceID, CRID: srv.Key.CRID,
		}, 7, time.Second)
		if !errors.Is(err, qurl.ErrInvalidAPIResponse) {
			t.Fatalf("wait error = %v, want invalid API response", err)
		}
		if got := len(srv.Requests()); got != 1 {
			t.Fatalf("sharing requests = %d, want 1", got)
		}
	})
}

func TestSharingPollDoesNotRetryPermanentTransportFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
	}{
		{
			name: "DNS name not found",
			err:  &net.DNSError{Err: "no such host", Name: "missing.invalid", IsNotFound: true},
		},
		{
			name: "TLS certificate rejected",
			err:  &tls.CertificateVerificationError{Err: errors.New("unknown certificate authority")},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			wrapped := fmt.Errorf("sharing request failed: %w", test.err)
			if retryableSharingPollError(wrapped) {
				t.Fatalf("retryableSharingPollError(%v) = true, want false", wrapped)
			}
		})
	}
}

func TestSharingPollDelayRampsWithBoundedCRIDJitter(t *testing.T) {
	if got := sharingPollDelay("qexample", 0); got != sharingPollInitialDelay {
		t.Fatalf("initial poll delay = %v, want %v", got, sharingPollInitialDelay)
	}
	previousFloor := sharingPollInitialDelay
	for attempt := 1; attempt <= 12; attempt++ {
		base := sharingPollInitialDelay
		for range attempt {
			if base >= sharingPollMaximumDelay/2 {
				base = sharingPollMaximumDelay
				break
			}
			base *= 2
		}
		got := sharingPollDelay("qexample", attempt)
		if got < base*80/100 || got > base || got < previousFloor*80/100 || got > sharingPollMaximumDelay {
			t.Fatalf("poll delay attempt %d = %v, base %v previous floor %v", attempt, got, base, previousFloor)
		}
		previousFloor = base
	}
	if sharingPollDelay("qexample", 5) == sharingPollDelay("qanother", 5) {
		t.Fatal("poll jitter did not vary across CRIDs")
	}
}

func TestShareLifecycleCommandsConvergeCloudRegistryAndDaemon(t *testing.T) {
	tests := []struct {
		name            string
		command         string
		method          string
		desired         string
		epoch           uint64
		connection      string
		wantEnsures     int
		wantReloads     int
		followupServing bool
	}{
		{name: "start", command: "start", method: http.MethodPut, desired: "on", epoch: 5, connection: "serving", wantEnsures: 1, followupServing: true},
		{name: "stop", command: "stop", method: http.MethodPut, desired: "off", epoch: 5, connection: "stopped", wantReloads: 1},
		{name: "restart", command: "restart", method: http.MethodPost, desired: "on", epoch: 5, connection: "serving", wantEnsures: 1, followupServing: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			if err := registry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			sharingPath := "/v1/resources/" + srv.Key.CRID + "/sharing"
			path := sharingPath
			if test.command == "restart" {
				path += "/restart"
			}
			// The answers carry the publisher and creation date, as the
			// service sends them with every sharing state.
			reply := func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": test.desired, "serving_epoch": test.epoch,
					"connection_state": test.connection,
					"created_at":       "2026-03-01T00:00:00Z",
					"publisher":        map[string]any{"name": apitest.DefaultPublisherName, "verified": false},
				}, nil)
			}
			if test.command != "stop" {
				srv.Script(http.MethodGet, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
					apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
						"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
						"desired_state": "off", "serving_epoch": 4,
						"connection_state": "stopped",
					}, nil)
				})
			}
			srv.Script(test.method, path, reply)
			if test.followupServing {
				srv.Script(http.MethodGet, sharingPath, reply)
			}
			daemon := &recordingShareDaemon{}
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, test.command, srv.Key.CRID},
				env: map[string]string{
					"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
				},
				shareRegistry: registry, shareDaemon: daemon,
				shareStateDir:   stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code != 0 {
				t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
			}
			if daemon.ensures != test.wantEnsures || daemon.reloads != test.wantReloads {
				t.Fatalf("daemon ensures/reloads = %d/%d, want %d/%d", daemon.ensures, daemon.reloads, test.wantEnsures, test.wantReloads)
			}
			updated, err := registry.Get(context.Background(), srv.Key.CRID)
			if err != nil {
				t.Fatal(err)
			}
			if updated.DesiredState != test.desired || updated.ServingEpoch != test.epoch {
				t.Fatalf("local state = %+v", updated)
			}
			for _, want := range []string{srv.Key.CRID, seed.TargetURL, test.desired, test.connection} {
				if !strings.Contains(res.stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, res.stdout.String())
				}
			}
			// A lifecycle change reports the change. The publisher and creation
			// date belong to the read views (status, inspect), not here.
			shown := res.stdout.String() + res.stderr.String()
			for _, unwanted := range []string{"Publisher", "Created", "UNVERIFIED", apitest.DefaultPublisherName} {
				if strings.Contains(shown, unwanted) {
					t.Errorf("%s text shows %q:\n%s", test.command, unwanted, shown)
				}
			}
		})
	}
}

func TestStopConvergesAnAuthoritativeIdempotentOffResponseAtTheCurrentEpoch(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	local.DesiredState = "on"
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", local.ServingEpoch, "stopped"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	}
	if strings.Contains(res.stderr.String(), "local sharing cleanup did not finish") {
		t.Fatalf("idempotent stop reported incomplete local cleanup: %s", res.stderr.String())
	}
	updated, err := registry.Get(context.Background(), local.ResourceID)
	if err != nil || updated.DesiredState != "off" || updated.ServingEpoch != local.ServingEpoch {
		t.Fatalf("idempotent local stop = %+v, %v", updated, err)
	}
	if daemon.reloads != 1 || daemon.ensures != 0 {
		t.Fatalf("idempotent stop daemon reconciliation = %+v, want one reload and no install", daemon)
	}
}

func TestStopReportsCommittedSuccessWhenDaemonReloadFails(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", local.ServingEpoch+1, "stopped"))
	reloadErr := errors.New("daemon IPC unavailable")
	daemon := &recordingShareDaemon{reloadErr: reloadErr}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	for _, want := range []string{srv.Key.CRID, "Desired:", "off", "Observed:", "stopped"} {
		if !strings.Contains(res.stdout.String(), want) {
			t.Fatalf("stop stdout=%q, want %q", res.stdout.String(), want)
		}
	}
	for _, want := range []string{"resource is stopped", "local sharing cleanup did not finish", "local session can remain", reloadErr.Error()} {
		if !strings.Contains(res.stderr.String(), want) {
			t.Fatalf("stop stderr=%q, want %q", res.stderr.String(), want)
		}
	}
	updated, err := registry.Get(context.Background(), local.ResourceID)
	if err != nil || updated.DesiredState != "off" || updated.ServingEpoch != local.ServingEpoch+1 {
		t.Fatalf("committed local stop = %+v, %v", updated, err)
	}
	if daemon.reloads != 1 || daemon.ensures != 0 {
		t.Fatalf("stop daemon reconciliation = %+v, want one reload and no install", daemon)
	}
}

func TestStopReportsCommittedSuccessWhenLocalRegistryUpdateFails(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", local.ServingEpoch+1, "stopped"))
	updateErr := errors.New("local registry unavailable")
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: &failNextSetDesiredRegistry{localShareRegistry: registry, err: updateErr},
		shareDaemon:   &recordingShareDaemon{}, shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	for _, want := range []string{srv.Key.CRID, local.TargetURL, "Desired:", "off"} {
		if !strings.Contains(res.stdout.String(), want) {
			t.Fatalf("stop stdout=%q, want %q", res.stdout.String(), want)
		}
	}
	for _, want := range []string{"resource is stopped", "local session can remain", updateErr.Error()} {
		if !strings.Contains(res.stderr.String(), want) {
			t.Fatalf("stop stderr=%q, want %q", res.stderr.String(), want)
		}
	}
	unchanged, err := registry.Get(context.Background(), local.ResourceID)
	if err != nil || unchanged.DesiredState != local.DesiredState || unchanged.ServingEpoch != local.ServingEpoch {
		t.Fatalf("failed local convergence mutated registry = %+v, %v", unchanged, err)
	}
}

func TestStopRejectsSharingResponseThatMismatchesLocalIdentity(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	other := apitest.GenerateResourceKey(t)
	client := &setSharingClient{off: &qurlapi.Sharing{
		ResourceID: other.ResourceID, CRID: other.CRID, DesiredState: qurlapi.DesiredStateOff,
		ServingEpoch: local.ServingEpoch + 1, ConnectionState: qurlapi.ConnectionStopped,
	}}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		openAPIClient: func(context.Context) (qurlapi.Client, error) {
			return client, nil
		},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "resource is stopped remotely") ||
		!strings.Contains(res.stderr.String(), "response identity does not match local share") {
		t.Fatalf("identity mismatch exit=%d stdout=%q stderr=%q", res.code, res.stdout.String(), res.stderr.String())
	}
	if res.stdout.Len() != 0 {
		t.Fatalf("identity mismatch reported untrusted success: stdout=%q stderr=%q", res.stdout.String(), res.stderr.String())
	}
	unchanged, err := registry.Get(context.Background(), local.ResourceID)
	if err != nil || unchanged.DesiredState != local.DesiredState || unchanged.ServingEpoch != local.ServingEpoch {
		t.Fatalf("identity mismatch mutated local state = %+v, %v", unchanged, err)
	}
	if daemon.reloads != 0 || daemon.ensures != 0 {
		t.Fatalf("identity mismatch reached daemon: %+v", daemon)
	}
}

func TestLifecycleCommandsRejectInternalConnectorID(t *testing.T) {
	for _, command := range []string{"start", "restart", "status", "inspect", "stop"} {
		t.Run(command, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			local := localShareFixture(srv)
			if err := registry.Put(context.Background(), &local); err != nil {
				t.Fatal(err)
			}
			preflightCalls := 0
			localReads := 0
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, command, local.ConnectorID},
				env: map[string]string{
					"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
				},
				shareRegistry: registry, shareDaemon: &recordingShareDaemon{},
				shareStateDir: stateDir,
				readLocalShares: func(context.Context, string) ([]connectorstate.LocalShare, bool, error) {
					localReads++
					return []connectorstate.LocalShare{local}, true, nil
				},
				preflightTarget: func(context.Context, string, int) error {
					preflightCalls++
					return nil
				},
			})
			if res.code != exitcode.Usage {
				t.Fatalf("exit=%d stderr=%s, want usage error", res.code, res.stderr.String())
			}
			for _, want := range []string{"not a Connector ID", "use CRID " + local.CRID} {
				if !strings.Contains(res.stderr.String(), want) {
					t.Fatalf("stderr=%q, want %q", res.stderr.String(), want)
				}
			}
			wantLocalReads := 0
			if command == "status" || command == "inspect" || command == "stop" {
				wantLocalReads = 1
			}
			if localReads != wantLocalReads || preflightCalls != 0 || len(srv.Requests()) != 0 {
				t.Fatalf("rejected Connector ID reads/preflight/requests = %d/%d/%#v, want %d/0/none",
					localReads, preflightCalls, srv.Requests(), wantLocalReads)
			}
		})
	}
}

func TestLinuxStartRotatesEpochAfterLocalTerminalDisable(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "off"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:         []string{"--endpoint", srv.URL, "start", srv.Key.CRID},
		platformGOOS: "linux",
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	requests := srv.Requests()
	var posts, puts int
	for _, request := range requests {
		if request.Method == http.MethodPost {
			posts++
		}
		if request.Method == http.MethodPut {
			puts++
		}
	}
	if posts != 1 || puts != 0 || daemon.ensures != 1 {
		t.Fatalf("terminal recovery POST/PUT/ensure=%d/%d/%d, want 1/0/1", posts, puts, daemon.ensures)
	}
	got, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DesiredState != "on" || got.ServingEpoch != seed.ServingEpoch+1 {
		t.Fatalf("terminal recovery local state=%+v", got)
	}
}

func TestShareStatusDoesNotStartOrReloadDaemon(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	t.Setenv("QURL_CONNECTOR_STATE_DIR", stateDir)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": 4, "connection_state": "stopped",
		}, nil)
	})
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "status", srv.Key.CRID},
		env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry: registry, shareDaemon: daemon,
		shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	if daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("status touched daemon: %+v", daemon)
	}
}

func TestShareInspectAddsRedactedLocalDiagnostics(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "on", "serving_epoch": seed.ServingEpoch, "connection_state": "connecting",
		}, nil)
	})
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "--output", "json", "inspect", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	for _, want := range []string{
		`"daemon_state": "not_running"`, `"local_target_health": "healthy"`,
		`"last_transition":`, `"retry_attempt": 0`,
	} {
		if !strings.Contains(res.stdout.String(), want) {
			t.Fatalf("inspect output=%s, want %s", res.stdout.String(), want)
		}
	}
	for _, forbidden := range []string{"connector_routing_id", "knock_resource_id", "session_receipt", "server_public_key"} {
		if strings.Contains(res.stdout.String(), forbidden) {
			t.Fatalf("inspect output exposed %q: %s", forbidden, res.stdout.String())
		}
	}
}

func TestShareInspectKeepsAuthoritativeStoppedStateOverStaleDaemonDiagnostic(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = string(qurlapi.DesiredStateOff)
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": seed.ServingEpoch + 1, "connection_state": "stopped",
		}, nil)
	})
	stale := seed
	stale.DesiredState = string(qurlapi.DesiredStateOn)
	// The daemon still holds a live (starting) diagnostic for this share; inspect
	// must keep the authoritative cloud-off state anyway.
	manager, err := connectordaemon.NewManager(&diagnosticDaemonRegistry{share: stale}, diagnosticDaemonFactory{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := &connectordaemon.IPCServer{
		StateDir: stateDir, SocketPath: stateSocketPath(t, stateDir), Manager: manager, JobVersion: "1/test",
	}
	go func() { done <- server.Run(ctx) }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	if err := (connectordaemon.IPCClient{SocketPath: stateSocketPath(t, stateDir)}).WaitReady(readyCtx); err != nil {
		readyCancel()
		cancel()
		t.Fatal(err)
	}
	readyCancel()

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "--output", "json", "inspect", srv.Key.CRID},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 || !strings.Contains(res.stdout.String(), `"daemon_state": "stopped"`) ||
		strings.Contains(res.stdout.String(), `"daemon_state": "starting"`) {
		cancel()
		t.Fatalf("inspect exit=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	}
	cancel()
	if serverErr := <-done; !errors.Is(serverErr, context.Canceled) {
		t.Fatalf("daemon shutdown = %v", serverErr)
	}
}

func TestReadLocalShareNormalizesRequestedIdentifier(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	opts := &globalOpts{
		resolveShareStateDir: func(string) (string, error) { return stateDir, nil },
		readLocalShares:      connectorstate.ReadLocalSharesIfPresent,
	}

	local, gotDir, err := readLocalShareIfPresent(context.Background(), opts, " \t"+seed.CRID+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if local == nil || local.ResourceID != seed.ResourceID || gotDir != stateDir {
		t.Fatalf("local share = %+v, state dir = %q", local, gotDir)
	}
}

func TestShareStatusReportsRemoteURLResource(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			srv := apitest.NewServer(t)
			sharingPath := "/v1/resources/" + srv.Key.CRID + "/sharing"
			srv.Script(http.MethodGet, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
				// Detail is intentionally unrelated prose: status branches only on
				// the stable code, then uses the generic resource type to prove
				// whether this is a non-Connector resource.
				apitest.WriteProblem(t, w, http.StatusBadRequest, "invalid_input", "Invalid Input", "This wording may change")
			})
			srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource": map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"target_url": "https://aol.com", "type": "url", "status": "active",
				}}, nil)
			})
			registryOpens := 0
			daemonBuilds := 0
			args := []string{"--endpoint", srv.URL}
			if format == "json" {
				args = append(args, "--output", "json")
			}
			args = append(args, "status", srv.Key.CRID)
			res := runCLI(t, &runOpts{
				args: args,
				env:  map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistryFactory: func(string) (localShareRegistry, error) {
					registryOpens++
					return nil, errors.New("URL status constructed a local registry")
				},
				shareDaemonFactory: func(string, string) shareDaemonController {
					daemonBuilds++
					return &recordingShareDaemon{}
				},
				shareStateDirErr: connectorstate.ErrNoDefaultStateDir,
			})
			if res.code != 0 {
				t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
			}
			for _, want := range []string{srv.Key.CRID, "https://aol.com", "url", "active"} {
				if !strings.Contains(res.stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, res.stdout.String())
				}
			}
			if registryOpens != 0 || daemonBuilds != 0 {
				t.Fatalf("URL status constructed local controls: registry=%d daemon=%d", registryOpens, daemonBuilds)
			}
			requests := srv.Requests()
			if len(requests) != 2 || requests[0].Path != sharingPath || requests[1].Path != "/v1/resources/"+srv.Key.CRID {
				t.Fatalf("URL status requests = %#v", requests)
			}
		})
	}
}

func TestShareStatusPreservesInvalidInputForConnectorResource(t *testing.T) {
	srv := apitest.NewServer(t)
	detail := "the Connector request was invalid for another reason"
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteProblem(t, w, http.StatusBadRequest, "invalid_input", "Invalid Input", detail)
	})
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource": map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"type": "tunnel", "status": "active", "desired_state": "off", "serving_epoch": 0,
		}}, nil)
	})

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "status", srv.Key.CRID},
		env:  map[string]string{"QURL_API_KEY": testAPIKey},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), detail) {
		t.Fatalf("exit=%d stderr=%s, want original Connector invalid_input", res.code, res.stderr.String())
	}
}

func TestStopRemoteURLReportsTheSupportedLifecycleCommand(t *testing.T) {
	srv := apitest.NewServer(t)
	sharingPath := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodPut, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteProblem(t, w, http.StatusBadRequest, "invalid_input", "Invalid Input", "Resource is not a qURL Connector")
	})
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource": map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"target_url": "https://aol.com", "type": "url", "status": "active",
		}}, nil)
	})

	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env:  map[string]string{"QURL_API_KEY": testAPIKey},
	})
	if res.code != exitcode.InvalidInput {
		t.Fatalf("stop remote URL exit = %d, want %d", res.code, exitcode.InvalidInput)
	}
	for _, want := range []string{"stop applies only to a local qURL Connector", "qurl delete " + srv.Key.CRID + " --yes", "url resource"} {
		if !strings.Contains(res.stderr.String(), want) {
			t.Fatalf("stop remote URL stderr = %q, want %q", res.stderr.String(), want)
		}
	}
	requests := srv.Requests()
	if len(requests) != 2 || requests[0].Method != http.MethodPut || requests[0].Path != sharingPath ||
		requests[1].Method != http.MethodGet || requests[1].Path != "/v1/resources/"+srv.Key.CRID {
		t.Fatalf("stop remote URL requests = %#v", requests)
	}
}

func TestDeleteRemovesLocalShareWithoutStartingDaemon(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	t.Setenv("QURL_CONNECTOR_STATE_DIR", stateDir)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	seedLocalConnectorResourceBinding(t, stateDir, &local)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	wantLogDir, err := connectordaemon.DefaultLogDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	daemon := &recordingShareDaemon{}
	gotStateDir, gotLogDir := "", ""
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry: registry,
		shareDaemonFactory: func(stateDir, logDir string) shareDaemonController {
			gotStateDir, gotLogDir = stateDir, logDir
			return daemon
		},
		shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	if _, err := registry.Get(context.Background(), srv.Key.CRID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted local share still present: %v", err)
	}
	if daemon.ensures != 0 || daemon.reloads != 1 {
		t.Fatalf("delete daemon reconciliation = %+v, want one reload and no install", daemon)
	}
	if gotStateDir != stateDir || gotLogDir != wantLogDir || gotLogDir == "" {
		t.Fatalf("delete daemon paths = state %q log %q, want state %q log %q", gotStateDir, gotLogDir, stateDir, wantLogDir)
	}
	assertLocalConnectorResourceRetired(t, stateDir, local.ConnectorID)
}

func TestDeleteReportsCommittedSuccessWhenDaemonReloadFails(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	t.Setenv("QURL_CONNECTOR_STATE_DIR", stateDir)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	seedLocalConnectorResourceBinding(t, stateDir, &local)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	reloadErr := errors.New("daemon IPC unavailable")
	daemon := &recordingShareDaemon{reloadErr: reloadErr}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry: registry,
		shareDaemonFactory: func(string, string) shareDaemonController {
			return daemon
		},
		shareStateDir: stateDir,
	})
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	if _, err := registry.Get(context.Background(), srv.Key.CRID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted local share still present: %v", err)
	}
	for _, want := range []string{"Deleted " + srv.Key.CRID, "local sharing cleanup did not finish", reloadErr.Error()} {
		if !strings.Contains(res.stderr.String(), want) {
			t.Fatalf("delete stderr=%q, want %q", res.stderr.String(), want)
		}
	}
	if daemon.reloads != 1 || daemon.ensures != 0 {
		t.Fatalf("delete daemon reconciliation = %+v, want one reload and no install", daemon)
	}
	assertLocalConnectorResourceRetired(t, stateDir, local.ConnectorID)
}

func TestIdempotentDeleteRetiresBindingAfterLocalShareRowWasAlreadyRemoved(t *testing.T) {
	srv := apitest.NewServer(t)
	srv.Script(http.MethodDelete, "/v1/resources/"+srv.Key.CRID, apitest.HandlerNotFound404(t, "not_found"))
	stateDir := connectorStateTestDir(t)
	local := localShareFixture(srv)
	seedLocalConnectorResourceBinding(t, stateDir, &local)

	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareStateDir: stateDir,
	})
	if res.code != 0 || !strings.Contains(res.stderr.String(), "already deleted") {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	assertLocalConnectorResourceRetired(t, stateDir, local.ConnectorID)
}

// TestDeleteConvergesLocalShareWhoseRetirementWasForgotten covers a delete
// whose registry cleanup did not finish and whose retired binding the bounded
// retired memory has since forgotten: the retry finds a registry row with no
// durable binding for it and must still remove the row, because the service
// deletion is committed and a stranded desired-on row would keep being served.
func TestDeleteConvergesLocalShareWhoseRetirementWasForgotten(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	// Another share's binding gives the durable state file a reason to exist
	// without holding anything for the row being deleted.
	other := localShareFixture(apitest.NewServer(t))
	other.ConnectorID = "local-other"
	seedLocalConnectorResourceBinding(t, stateDir, &other)
	local := localShareFixture(srv)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:               []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
		env:                map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry:      registry,
		shareDaemonFactory: func(string, string) shareDaemonController { return daemon },
		shareStateDir:      stateDir,
	})
	if res.code != 0 || strings.Contains(res.stderr.String(), "did not finish") {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	if _, err := registry.Get(context.Background(), srv.Key.CRID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("forgotten-binding local share still present: %v", err)
	}
	if daemon.reloads != 1 {
		t.Fatalf("delete daemon reconciliation = %+v, want one reload", daemon)
	}
	store, err := connectorstate.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, retired, found, err := store.ConnectorResourceBinding(context.Background(), other.ConnectorID)
	if err != nil || !found || retired {
		t.Fatalf("unrelated binding found=%t retired=%t err=%v, want it left live", found, retired, err)
	}
}

// TestDeleteConvergesLocalShareWhoseConnectorIDWasRebound is the other shape
// of a registry row with nothing left to retire: the row's Connector ID is
// bound again, to a different resource, because the row's own retirement was
// forgotten and the ID republished. The stale row is the only inconsistency
// and would block every new row under that Connector ID, so cleanup removes
// it and leaves the other share's binding alone.
func TestDeleteConvergesLocalShareWhoseConnectorIDWasRebound(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	rebound := localShareFixture(apitest.NewServer(t))
	rebound.ConnectorID = local.ConnectorID
	seedLocalConnectorResourceBinding(t, stateDir, &rebound)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:               []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
		env:                map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry:      registry,
		shareDaemonFactory: func(string, string) shareDaemonController { return daemon },
		shareStateDir:      stateDir,
	})
	if res.code != 0 || strings.Contains(res.stderr.String(), "did not finish") {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
	}
	if _, err := registry.Get(context.Background(), srv.Key.CRID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale local share still present: %v", err)
	}
	if daemon.reloads != 1 {
		t.Fatalf("delete daemon reconciliation = %+v, want one reload", daemon)
	}
	store, err := connectorstate.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, retired, found, err := store.ConnectorResourceBinding(context.Background(), rebound.ConnectorID)
	if err != nil || !found || retired {
		t.Fatalf("rebound binding found=%t retired=%t err=%v, want it left live", found, retired, err)
	}
}

func TestRemoteLifecycleWorksWithoutLocalRegistryRow(t *testing.T) {
	for _, command := range []string{"stop", "status", "inspect"} {
		t.Run(command, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := filepath.Join(t.TempDir(), "absent-connector-state")
			method := http.MethodGet
			if command == "stop" {
				method = http.MethodPut
			}
			srv.Script(method, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "off", "serving_epoch": 9, "connection_state": "stopped",
				}, nil)
			})
			registryOpens := 0
			daemonBuilds := 0
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, command, srv.Key.CRID},
				env:  map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistryFactory: func(string) (localShareRegistry, error) {
					registryOpens++
					return nil, errors.New("remote command constructed a local registry")
				},
				shareDaemonFactory: func(string, string) shareDaemonController {
					daemonBuilds++
					return &recordingShareDaemon{}
				},
				shareStateDir: stateDir,
			})
			if res.code != 0 {
				t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
			}
			if registryOpens != 0 || daemonBuilds != 0 {
				t.Fatalf("remote %s constructed local controls: registry=%d daemon=%d", command, registryOpens, daemonBuilds)
			}
			if _, err := os.Lstat(stateDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("remote %s created local state path: %v", command, err)
			}
			if strings.Contains(res.stdout.String(), "Target:") {
				t.Fatalf("remote status fabricated local target:\n%s", res.stdout.String())
			}
		})
	}
}

func TestRemoteLifecycleWorksWithoutDefaultLocalNamespace(t *testing.T) {
	for _, command := range []string{"stop", "status", "inspect"} {
		t.Run(command, func(t *testing.T) {
			srv := apitest.NewServer(t)
			method := http.MethodGet
			if command == "stop" {
				method = http.MethodPut
			}
			srv.Script(method, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "off", "serving_epoch": 9, "connection_state": "stopped",
				}, nil)
			})
			registryOpens := 0
			daemonBuilds := 0
			res := runCLI(t, &runOpts{
				args:             []string{"--endpoint", srv.URL, command, srv.Key.CRID},
				env:              map[string]string{"QURL_API_KEY": testAPIKey},
				shareStateDirErr: connectorstate.ErrNoDefaultStateDir,
				shareRegistryFactory: func(string) (localShareRegistry, error) {
					registryOpens++
					return nil, errors.New("remote command constructed a local registry")
				},
				shareDaemonFactory: func(string, string) shareDaemonController {
					daemonBuilds++
					return &recordingShareDaemon{}
				},
			})
			if res.code != 0 {
				t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
			}
			if registryOpens != 0 || daemonBuilds != 0 {
				t.Fatalf("remote %s constructed local controls: registry=%d daemon=%d", command, registryOpens, daemonBuilds)
			}
			if strings.Contains(res.stdout.String(), "Target:") {
				t.Fatalf("remote %s fabricated local target:\n%s", command, res.stdout.String())
			}
		})
	}
}

func TestRemoteTunnelLifecycleReadsLocalRegistryOnce(t *testing.T) {
	for _, command := range []string{"stop", "status", "inspect"} {
		t.Run(command, func(t *testing.T) {
			srv := apitest.NewServer(t)
			method := http.MethodGet
			if command == "stop" {
				method = http.MethodPut
			}
			srv.Script(method, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "off", "serving_epoch": 9, "connection_state": "stopped",
				}, nil)
			})
			reads := 0
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, command, srv.Key.CRID},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareStateDir: connectorStateTestDir(t),
				readLocalShares: func(context.Context, string) ([]connectorstate.LocalShare, bool, error) {
					reads++
					return nil, false, nil
				},
			})
			if res.code != 0 {
				t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
			}
			if reads != 1 {
				t.Fatalf("%s local registry reads = %d, want 1", command, reads)
			}
		})
	}
}

func TestRemoteTunnelReadIgnoresUnavailableOrUnsupportedUnrelatedLocalState(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "unavailable", err: errors.New("local registry unavailable at private-cell.example:443 via QURL_CONNECTOR_HUB_HOST")},
		{name: "unsupported v1", err: connectorstate.ErrLocalShareVersionUnsupported},
	}
	for _, command := range []string{"status", "inspect"} {
		for _, test := range tests {
			t.Run(command+"/"+test.name, func(t *testing.T) {
				srv := apitest.NewServer(t)
				srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
					apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
						"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
						"desired_state": "off", "serving_epoch": 9, "connection_state": "stopped",
					}, nil)
				})
				reads := 0
				args := []string{"--endpoint", srv.URL, command, srv.Key.CRID}
				if command == "inspect" {
					args = []string{"--endpoint", srv.URL, "--output", "json", command, srv.Key.CRID}
				}
				res := runCLI(t, &runOpts{
					args:          args,
					env:           map[string]string{"QURL_API_KEY": testAPIKey},
					shareStateDir: connectorStateTestDir(t),
					readLocalShares: func(context.Context, string) ([]connectorstate.LocalShare, bool, error) {
						reads++
						return nil, true, test.err
					},
				})
				if res.code != 0 {
					t.Fatalf("exit=%d stderr=%s", res.code, res.stderr.String())
				}
				if reads != 1 {
					t.Fatalf("local registry reads = %d, want 1", reads)
				}
				if strings.Contains(res.stdout.String(), test.err.Error()) || strings.Contains(res.stderr.String(), test.err.Error()) {
					t.Fatalf("%s exposed raw local state error %q: stdout=%s stderr=%s", command, test.err, res.stdout.String(), res.stderr.String())
				}
				if command == "inspect" && (!strings.Contains(res.stdout.String(), `"daemon_state": "unavailable"`) ||
					!strings.Contains(res.stdout.String(), `"failure_category": "local_state"`)) {
					t.Fatalf("inspect did not report redacted local-state failure: %s", res.stdout.String())
				}
				if !strings.Contains(res.stdout.String(), srv.Key.CRID) || strings.Contains(res.stdout.String(), "Target:") {
					t.Fatalf("remote tunnel output = %q", res.stdout.String())
				}
			})
		}
	}
}

func TestRemoteLifecycleDoesNotBlockReadOnCorruptUnrelatedLocalRegistry(t *testing.T) {
	for _, command := range []string{"stop", "status", "inspect"} {
		t.Run(command, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			reloadErr := errors.New("daemon reload unavailable")
			daemon := &recordingShareDaemon{}
			if command == "stop" {
				daemon.reloadErr = reloadErr
			}
			if err := os.WriteFile(filepath.Join(stateDir, connectorstate.LocalSharesFile), []byte("{not-json"), 0o600); err != nil {
				t.Fatal(err)
			}
			method := http.MethodGet
			if command == "stop" {
				method = http.MethodPut
			}
			srv.Script(method, "/v1/resources/"+srv.Key.CRID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "off", "serving_epoch": 9, "connection_state": "stopped",
				}, nil)
			})
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, command, srv.Key.CRID},
				env:  map[string]string{"QURL_API_KEY": testAPIKey}, shareStateDir: stateDir, shareDaemon: daemon,
			})
			if command == "stop" {
				if res.code != 0 || !strings.Contains(res.stderr.String(), "local sharing cleanup did not finish") ||
					!strings.Contains(res.stderr.String(), "local share registry") || !strings.Contains(res.stderr.String(), reloadErr.Error()) {
					t.Fatalf("committed stop result code=%d stderr=%s", res.code, res.stderr.String())
				}
				if !strings.Contains(res.stdout.String(), srv.Key.CRID) || !strings.Contains(res.stdout.String(), "Desired:") ||
					!strings.Contains(res.stdout.String(), "off") {
					t.Fatalf("committed stop stdout=%s", res.stdout.String())
				}
			} else if res.code != 0 || !strings.Contains(res.stdout.String(), srv.Key.CRID) {
				t.Fatalf("remote read result code=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
			}
			if requests := srv.Requests(); len(requests) != 1 || requests[0].Method != method {
				t.Fatalf("management requests = %#v, want exactly the authoritative %s", requests, method)
			}
			wantReloads := 0
			if command == "stop" {
				wantReloads = 1
			}
			if daemon.reloads != wantReloads || daemon.ensures != 0 {
				t.Fatalf("%s daemon reloads/ensures = %d/%d, want %d/0", command, daemon.reloads, daemon.ensures, wantReloads)
			}
		})
	}
}

func TestStartFailsImmediatelyWhenServingEpochAdvances(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	local := localShareFixture(srv)
	if err := registry.Put(context.Background(), &local); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	write := func(epoch uint64, state string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
				"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
				"desired_state": "on", "serving_epoch": epoch, "connection_state": state,
			}, nil)
		}
	}
	srv.Script(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": 4, "connection_state": "stopped",
		}, nil)
	})
	srv.Script(http.MethodPut, path, write(5, "connecting"))
	srv.Script(http.MethodGet, path, write(6, "serving"))
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "start", srv.Key.CRID},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: &recordingShareDaemon{}, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "advanced to serving epoch 6") {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
}

func TestLocalPublishCompensatesSetupFailureBeforeDaemonOwnership(t *testing.T) {
	for _, stage := range []string{"registry", "daemon"} {
		t.Run(stage, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			baseRegistry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			var registry localShareRegistry = baseRegistry
			setupErr := fmt.Errorf("%s setup failed", stage)
			if stage == "registry" {
				registry = &failPutRegistry{localShareRegistry: baseRegistry, err: setupErr}
			}
			daemon := &recordingShareDaemon{}
			if stage == "daemon" {
				daemon.ensureErr = setupErr
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			reply := func(desired string, epoch uint64, connection string) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
						"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
						"desired_state": desired, "serving_epoch": epoch, "connection_state": connection,
					}, nil)
				}
			}
			srv.Script(http.MethodGet, path, reply("off", 4, "stopped"))
			// The authoritative stop can retain the on generation's epoch. The
			// local compensation must still persist off instead of rejecting a
			// same-epoch desired-state transition through SetDesired.
			srv.Script(http.MethodPut, path, reply("on", 5, "connecting"), reply("off", 5, "stopped"))
			resolver := func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
				id, err := resolveID("agent-one")
				if err != nil {
					return nil, err
				}
				found := false
				return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
					ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: id,
					ConnectorRoutingID: "c-" + strings.Repeat("a", 52), KnockResourceID: "q_catalog_key",
				}, FoundExisting: &found}, nil
			}
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000"},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				localResource:   resolver,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), setupErr.Error()) {
				t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
			}
			requests := sharingRequests(t, srv)
			if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut || requests[2].Method != http.MethodPut {
				t.Fatalf("lifecycle requests = %#v, want on then compensating off", requests)
			}
			local, getErr := baseRegistry.Get(context.Background(), srv.Key.CRID)
			if stage == "registry" {
				if !errors.Is(getErr, os.ErrNotExist) {
					t.Fatalf("failed registry write left row: %+v err=%v", local, getErr)
				}
			} else if getErr != nil || local.DesiredState != "off" || local.ServingEpoch != 5 {
				t.Fatalf("daemon failure compensation = %+v err=%v", local, getErr)
			}
		})
	}
}

func TestLocalPublishCompensatesAmbiguousEnableBeforeLocalHandoff(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "off"
	seed.ServingEpoch = 4
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "off", 4, "stopped"))
	srv.Script(http.MethodPut, path,
		func(w http.ResponseWriter, _ *http.Request) {
			apitest.WriteProblem(t, w, http.StatusServiceUnavailable, "unavailable", "Response uncertain", "enable result is ambiguous")
		},
		sharingResponse(t, srv, "off", 4, "stopped"),
	)
	found := true
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", seed.TargetURL},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource: func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
			if _, err := resolveID("agent-one"); err != nil {
				return nil, err
			}
			return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
				ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: seed.ConnectorID,
				ConnectorRoutingID: seed.ConnectorRoutingID, KnockResourceID: seed.KnockResourceID,
			}, FoundExisting: &found}, nil
		},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "ambiguous") {
		t.Fatalf("ambiguous enable result code=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	}
	requests := sharingRequests(t, srv)
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut || requests[2].Method != http.MethodPut {
		t.Fatalf("ambiguous enable requests = %#v, want GET, enable PUT, compensating off PUT", requests)
	}
	stored, err := registry.Get(context.Background(), seed.ResourceID)
	if err != nil || stored.DesiredState != "off" || stored.ServingEpoch != 4 {
		t.Fatalf("ambiguous enable compensation = %+v, %v", stored, err)
	}
	if daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("ambiguous enable reached daemon handoff: %+v", daemon)
	}
}

func TestLocalPublishCompensatesInvalidRestartBeforeLocalHandoff(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	seed.ServingEpoch = 4
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 4, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", 4, "connecting"))
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", 4, "stopped"))
	found := true
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:4000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource: func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
			if _, err := resolveID("agent-one"); err != nil {
				return nil, err
			}
			return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
				ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: seed.ConnectorID,
				ConnectorRoutingID: seed.ConnectorRoutingID, KnockResourceID: seed.KnockResourceID,
			}, FoundExisting: &found}, nil
		},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "serving epoch") {
		t.Fatalf("invalid restart result code=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	}
	requests := sharingRequests(t, srv)
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodPut {
		t.Fatalf("invalid restart requests = %#v, want GET, restart POST, compensating off PUT", requests)
	}
	stored, err := registry.Get(context.Background(), seed.ResourceID)
	if err != nil || stored.DesiredState != "off" || stored.ServingEpoch != 4 || stored.TargetURL != seed.TargetURL {
		t.Fatalf("invalid restart compensation = %+v, %v", stored, err)
	}
	if daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("invalid restart reached daemon handoff: %+v", daemon)
	}
}

func TestStartCompensatesCloudOnWhenLocalSetupDoesNotReachDaemonOwnership(t *testing.T) {
	for _, stage := range []string{"registry", "daemon"} {
		t.Run(stage, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			baseRegistry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "off"
			seed.ServingEpoch = 4
			if err := baseRegistry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			setupErr := fmt.Errorf("%s setup failed", stage)
			var registry localShareRegistry = baseRegistry
			if stage == "registry" {
				registry = &failNextSetDesiredRegistry{localShareRegistry: baseRegistry, err: setupErr}
			}
			daemon := &recordingShareDaemon{}
			if stage == "daemon" {
				daemon.ensureErr = setupErr
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			reply := func(desired string, epoch uint64, connection string) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
						"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
						"desired_state": desired, "serving_epoch": epoch, "connection_state": connection,
					}, nil)
				}
			}
			srv.Script(http.MethodGet, path, reply("off", 4, "stopped"))
			srv.Script(http.MethodPut, path, reply("on", 5, "connecting"), reply("off", 6, "stopped"))
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "start", srv.Key.CRID},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), setupErr.Error()) {
				t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
			}
			requests := srv.Requests()
			if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut || requests[2].Method != http.MethodPut {
				t.Fatalf("lifecycle requests = %#v, want on then compensating off", requests)
			}
			local, err := baseRegistry.Get(context.Background(), srv.Key.CRID)
			if err != nil || local.DesiredState != "off" || local.ServingEpoch != 6 {
				t.Fatalf("compensated local state = %+v err=%v", local, err)
			}
		})
	}
}

func TestStartPriorOnSetupFailureDoesNotDisableHealthyShare(t *testing.T) {
	for _, stage := range []string{"registry", "daemon"} {
		t.Run(stage, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			baseRegistry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "on"
			if err := baseRegistry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			setupErr := fmt.Errorf("%s setup failed", stage)
			var registry localShareRegistry = baseRegistry
			if stage == "registry" {
				registry = &failNextSetDesiredRegistry{localShareRegistry: baseRegistry, err: setupErr}
			}
			daemon := &recordingShareDaemon{}
			if stage == "daemon" {
				daemon.ensureErr = setupErr
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			reply := func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "on", "serving_epoch": 4, "connection_state": "serving",
				}, nil)
			}
			srv.Script(http.MethodGet, path, reply)
			srv.Script(http.MethodPut, path, reply)
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "start", srv.Key.CRID},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), setupErr.Error()) {
				t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
			}
			requests := srv.Requests()
			if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut {
				t.Fatalf("lifecycle requests = %#v, want GET then idempotent PUT with no compensating off", requests)
			}
			local, err := baseRegistry.Get(context.Background(), srv.Key.CRID)
			if err != nil || local.DesiredState != "on" || local.ServingEpoch != 4 {
				t.Fatalf("healthy prior-on local state changed: %+v err=%v", local, err)
			}
		})
	}
}

func TestRepublishPriorOnSetupFailureDoesNotDisableHealthyShare(t *testing.T) {
	for _, stage := range []string{"registry", "daemon"} {
		t.Run(stage, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			baseRegistry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "on"
			if err := baseRegistry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			setupErr := fmt.Errorf("%s setup failed", stage)
			var registry localShareRegistry = baseRegistry
			if stage == "registry" {
				registry = &failPutRegistry{localShareRegistry: baseRegistry, err: setupErr}
			}
			daemon := &recordingShareDaemon{}
			if stage == "daemon" {
				daemon.ensureErr = setupErr
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			reply := func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
					"desired_state": "on", "serving_epoch": 4, "connection_state": "serving",
				}, nil)
			}
			srv.Script(http.MethodGet, path, reply)
			srv.Script(http.MethodPut, path, reply)
			found := true
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "publish", seed.TargetURL},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
				localResource: func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
					if _, err := resolveID("agent-one"); err != nil {
						return nil, err
					}
					return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
						ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: seed.ConnectorID,
						ConnectorRoutingID: seed.ConnectorRoutingID, KnockResourceID: seed.KnockResourceID,
					}, FoundExisting: &found}, nil
				},
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), setupErr.Error()) {
				t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
			}
			requests := sharingRequests(t, srv)
			if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut {
				t.Fatalf("lifecycle requests = %#v, want GET then idempotent PUT with no compensating off", requests)
			}
			local, err := baseRegistry.Get(context.Background(), srv.Key.CRID)
			if err != nil || local.DesiredState != "on" || local.ServingEpoch != 4 {
				t.Fatalf("healthy prior-on local state changed: %+v err=%v", local, err)
			}
		})
	}
}

func TestRestartSetupFailureAlwaysCompensatesAdvancedEpoch(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 4, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", 5, "connecting"))
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", 6, "stopped"))
	want := errors.New("daemon setup failed")
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "restart", srv.Key.CRID},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: &recordingShareDaemon{ensureErr: want}, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), want.Error()) {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	requests := srv.Requests()
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodPut {
		t.Fatalf("lifecycle requests = %#v, want GET, one restart POST, compensating off PUT", requests)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != 6 {
		t.Fatalf("restart compensation = %+v err=%v", local, err)
	}
}

func TestRestartReconcilesAmbiguousAppliedPostWithoutReplay(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path,
		sharingResponse(t, srv, "on", 4, "serving"),
		sharingResponse(t, srv, "on", 5, "connecting"),
		sharingResponse(t, srv, "on", 5, "serving"),
	)
	srv.Script(http.MethodPost, path+"/restart", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteProblem(t, w, http.StatusServiceUnavailable, "unavailable", "Response uncertain", "restart result is ambiguous")
	})
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "restart", srv.Key.CRID},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	posts := 0
	gets := 0
	for _, request := range srv.Requests() {
		switch request.Method {
		case http.MethodPost:
			posts++
		case http.MethodGet:
			gets++
		}
	}
	if posts != 1 || gets != 3 || daemon.ensures != 1 {
		t.Fatalf("restart post/get/ensure=%d/%d/%d, want 1/3/1", posts, gets, daemon.ensures)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.ServingEpoch != 5 || local.DesiredState != "on" {
		t.Fatalf("reconciled local state = %+v err=%v", local, err)
	}
}

func TestRestartRejectsAmbiguousStateWithoutNewOnEpoch(t *testing.T) {
	for _, current := range []struct {
		name, desired, connection string
		epoch                     uint64
	}{
		{name: "unchanged", desired: "on", epoch: 4, connection: "serving"},
		{name: "stopped concurrently", desired: "off", epoch: 5, connection: "stopped"},
	} {
		t.Run(current.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "on"
			if err := registry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			srv.Script(http.MethodGet, path,
				sharingResponse(t, srv, "on", 4, "serving"),
				sharingResponse(t, srv, current.desired, current.epoch, current.connection),
			)
			srv.Script(http.MethodPost, path+"/restart", func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteProblem(t, w, http.StatusServiceUnavailable, "unavailable", "Response uncertain", "restart result is ambiguous")
			})
			srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", 5, "stopped"))
			daemon := &recordingShareDaemon{}
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "restart", srv.Key.CRID},
				env:           map[string]string{"QURL_API_KEY": testAPIKey},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code == 0 || !strings.Contains(res.stderr.String(), "ambiguous") {
				t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
			}
			if requests := srv.Requests(); len(requests) != 4 || requests[0].Method != http.MethodGet ||
				requests[1].Method != http.MethodPost || requests[2].Method != http.MethodGet || requests[3].Method != http.MethodPut {
				t.Fatalf("requests = %#v, want prior GET, one POST, reconcile GET, compensating PUT", requests)
			}
			stored, err := registry.Get(context.Background(), seed.ResourceID)
			if err != nil || stored.DesiredState != "off" || stored.ServingEpoch != 5 {
				t.Fatalf("ambiguous restart compensation = %+v, %v", stored, err)
			}
			if daemon.ensures != 0 || daemon.reloads != 0 {
				t.Fatalf("ambiguous state reached daemon handoff: %+v", daemon)
			}
		})
	}
}

func TestPublishNewMachineTakeoverRotatesEpochOnce(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 4, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", 5, "connecting"))
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 5, "serving"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource:   resolvedLocalResource(srv, true),
	})
	if res.code != 0 {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	posts, puts := 0, 0
	for _, request := range sharingRequests(t, srv) {
		if request.Method == http.MethodPost {
			posts++
		}
		if request.Method == http.MethodPut {
			puts++
		}
	}
	if posts != 1 || puts != 0 {
		t.Fatalf("takeover POST/PUT=%d/%d, want one epoch-fencing restart only", posts, puts)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.ServingEpoch != 5 || local.TargetURL != "http://127.0.0.1:3000" {
		t.Fatalf("takeover local state = %+v err=%v", local, err)
	}
}

func TestPublishRotatesEpochAfterLocalTerminalDisable(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "off"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource:   resolvedLocalResource(srv, true),
	})
	if res.code != 0 {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	posts, puts := 0, 0
	for _, request := range sharingRequests(t, srv) {
		if request.Method == http.MethodPost {
			posts++
		}
		if request.Method == http.MethodPut {
			puts++
		}
	}
	if posts != 1 || puts != 0 || daemon.ensures != 1 {
		t.Fatalf("terminal recovery POST/PUT/ensure=%d/%d/%d, want 1/0/1", posts, puts, daemon.ensures)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil {
		t.Fatal(err)
	}
	if local.DesiredState != "on" || local.ServingEpoch != seed.ServingEpoch+1 || local.TargetURL != seed.TargetURL {
		t.Fatalf("terminal recovery local state = %+v", local)
	}
}

func TestPublishTargetChangeReconcilesAmbiguousRestart(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path,
		sharingResponse(t, srv, "on", 4, "serving"),
		sharingResponse(t, srv, "on", 5, "connecting"),
		sharingResponse(t, srv, "on", 5, "serving"),
	)
	srv.Script(http.MethodPost, path+"/restart", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteProblem(t, w, http.StatusServiceUnavailable, "unavailable", "Response uncertain", "restart result is ambiguous")
	})
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:4000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: &recordingShareDaemon{}, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource:   resolvedLocalResource(srv, true),
	})
	if res.code != 0 {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	posts := 0
	for _, request := range sharingRequests(t, srv) {
		if request.Method == http.MethodPost {
			posts++
		}
	}
	if posts != 1 {
		t.Fatalf("target-change restart POSTs=%d, want one", posts)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.ServingEpoch != 5 || local.TargetURL != "http://127.0.0.1:4000" {
		t.Fatalf("target-change local state = %+v err=%v", local, err)
	}
}

// sharingRequests verifies the initial resource create and returns the
// subsequent requests, excluding the FRP close callback.
func sharingRequests(t *testing.T, srv *apitest.Server) []apitest.RecordedRequest {
	t.Helper()
	requests := srv.Requests()
	if len(requests) == 0 || requests[0].Method != http.MethodPost || requests[0].Path != "/v1/resources" {
		t.Fatalf("local publish did not begin with the create request that states privacy: %#v", requests)
	}
	return slices.DeleteFunc(requests[1:], func(request apitest.RecordedRequest) bool {
		// TODO(upstream-contract): FRP teardown sends this plugin callback to the shared mock.
		if request.Method != http.MethodPost || request.Path != "/" {
			return false
		}
		query, err := url.ParseQuery(request.Query)
		return err == nil && query.Get("op") == "CloseProxy"
	})
}

func sharingResponse(t *testing.T, srv *apitest.Server, desired string, epoch uint64, connection string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": desired, "serving_epoch": epoch, "connection_state": connection,
		}, nil)
	}
}

func TestLocalPublishPollingTimeoutLeavesDaemonOwnedRecoveryOn(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	connecting := func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "on", "serving_epoch": 5, "connection_state": "connecting",
		}, nil)
	}
	srv.Script(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": 4, "connection_state": "stopped",
		}, nil)
	})
	srv.Script(http.MethodPut, path, connecting)
	srv.ScriptRepeat(http.MethodGet, path, 4, connecting)
	resolver := func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
		id, err := resolveID("agent-one")
		if err != nil {
			return nil, err
		}
		found := false
		return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
			ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: id,
			ConnectorRoutingID: "c-" + strings.Repeat("a", 52), KnockResourceID: "q_catalog_key",
		}, FoundExisting: &found}, nil
	}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		localResource: resolver, sharingWaitLimit: 5 * time.Millisecond,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "deadline exceeded") {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	puts := 0
	for _, request := range srv.Requests() {
		if request.Method == http.MethodPut {
			puts++
		}
	}
	if puts != 1 {
		t.Fatalf("PUT requests = %d, want on only with no post-ownership compensation", puts)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "on" || daemon.ensures != 1 {
		t.Fatalf("daemon-owned recovery state = %+v err=%v ensures=%d", local, err, daemon.ensures)
	}
}

func TestLocalPublishWarmRuntimeFailureEmitsNoIdentityOrManagementMutation(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("assigned NHP cell unavailable")
	providerPresent := false
	res := runCLI(t, &runOpts{
		args:            []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000", "--id", "warm-local"},
		env:             map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry:   registry,
		shareStateDir:   stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource: func(_ context.Context, cfg *connectorshare.NativeRuntimeConfig, _ func(string) (string, error)) (*agent.ResolvedResource, error) {
			providerPresent = cfg.EnrollmentCredentialProvider != nil
			// A warm open deliberately does not invoke this provider.
			return nil, want
		},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), want.Error()) {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	if !providerPresent {
		t.Fatal("publish omitted the lazy first-enrollment provider")
	}
	if res.stdout.Len() != 0 {
		t.Fatalf("pre-admission failure emitted identity: %q", res.stdout.String())
	}
	if requests := srv.Requests(); len(requests) != 0 {
		t.Fatalf("warm runtime failure sent management requests: %#v", requests)
	}
}

func TestPublishDaemonLifecycleServesRealHTTPAndStopsCleanly(t *testing.T) {
	runPublishDaemonLifecycle(t, false)
}

func TestExternalPublishDaemonLifecycleServesRealHTTPAndStopsCleanly(t *testing.T) {
	runPublishDaemonLifecycle(t, true)
}

func runPublishDaemonLifecycle(t *testing.T, external bool) {
	t.Helper()
	if testing.Short() {
		t.Skip("real FRP daemon journey")
	}
	const echoBody = "daemon-lifecycle-roundtrip"
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	unblockSlow := sync.OnceFunc(func() { close(releaseSlow) })
	var slowOnce sync.Once
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			slowOnce.Do(func() { close(slowStarted) })
			<-releaseSlow
		}
		_, _ = io.WriteString(w, echoBody)
	}))
	t.Cleanup(echo.Close)
	// Release the handler before any test cleanup, including on Fatal paths.
	defer unblockSlow()

	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	env := map[string]string{"QURL_API_KEY": testAPIKey}
	if external {
		if err := connectorstate.EstablishExternalRuntimeMode(context.Background(), stateDir); err != nil {
			t.Fatal(err)
		}
		env[connectorstate.EnvRuntimeSupervision] = "external"
	}
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	routingID := "c-" + strings.Repeat("a", 52)
	resourceKey := srv.Key
	const connectorID = "lifecycle-reusable"
	var firstNonce string
	creates, continuations := 0, 0
	frpsPort := reserveCmdTCPPort(t)
	vhostPort := reserveCmdTCPPort(t)
	recorder := newCmdProxyRecorder(t)
	caFile := startCmdFRPS(t, frpsPort, vhostPort, "hermetic.test", recorder.server.URL)
	admitter := &journeyAdmitter{
		host: "localhost:" + strconv.Itoa(frpsPort), openTime: 2 * time.Second,
		serving: make(chan struct{}),
	}
	daemon := &journeyDaemon{caFile: caFile, registry: registry, admitter: admitter, version: "test"}
	t.Cleanup(daemon.close)
	var controller shareDaemonController = daemon
	if external {
		controller = startExternalJourneyDaemon(t, daemon, stateDir, srv.URL)
	}

	sharingPath := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": 0, "connection_state": "stopped",
		}, nil)
	})
	srv.Script(http.MethodPut, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "on", "serving_epoch": 1, "connection_state": "connecting",
		}, nil)
	})
	srv.Script(http.MethodGet, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-admitter.serving:
		case <-time.After(10 * time.Second):
			t.Error("real FRP proxy never reached running")
		}
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "on", "serving_epoch": 1, "connection_state": "serving",
		}, nil)
	})
	resolver := func(ctx context.Context, cfg *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
		id, err := resolveID("agent-journey")
		if err != nil {
			return nil, err
		}
		if id != connectorID {
			t.Fatalf("explicit Connector ID changed to %q, want %q", id, connectorID)
		}
		// Keep the real durable request/commit boundary while the assigned cell
		// is replaced by this fixture. A retired identity must never be sent as
		// the continuity assertion for the replacement resource.
		store, err := connectorstate.Open(cfg.StateDir)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}()
		tx, err := store.BeginConnectorResource(ctx, id)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err := tx.Close(); err != nil {
				t.Error(err)
			}
		}()
		request := tx.Request()
		found := request.ExpectedCRID != ""
		if found {
			continuations++
			if request.ExpectedCRID != resourceKey.CRID {
				t.Fatalf("publish continued the wrong resource: %q", request.ExpectedCRID)
			}
		} else {
			creates++
			if creates == 1 {
				firstNonce = request.RequestNonce
			} else if request.RequestNonce == firstNonce {
				t.Fatal("replacement reused the deleted resource request nonce")
			}
		}
		if err := tx.Commit(&connectorstate.ConnectorResourceBinding{
			ConnectorID: id, ResourceID: resourceKey.ResourceID, CRID: resourceKey.CRID,
			ConnectorRoutingID: routingID, KnockResourceID: "q_catalog_key",
		}); err != nil {
			return nil, err
		}
		return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
			ResourcePublicKey: resourceKey.ResourceID, CRID: resourceKey.CRID, Slug: id,
			ConnectorRoutingID: routingID, KnockResourceID: "q_catalog_key",
		}, FoundExisting: &found}, nil
	}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "--quiet", "publish", echo.URL, "--id", connectorID},
		env:           env,
		shareRegistry: registry, shareDaemon: controller, shareStateDir: stateDir,
		localResource: resolver, sharingWaitLimit: 10 * time.Second,
	})
	if res.code != 0 || res.stdout.String() != srv.Key.CRID+"\n" {
		t.Fatalf("publish result code=%d stdout=%q stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	}
	if len(recorder.snapshot()) == 0 {
		t.Fatal("real FRPS observed no NewProxy")
	}
	publicURL := "http://127.0.0.1:" + strconv.Itoa(vhostPort)
	requestPath := func(route, path string, timeout time.Duration) (string, error) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, publicURL+path, http.NoBody)
		if err != nil {
			return "", err
		}
		req.Host = route + ".hermetic.test"
		response, requestErr := (&http.Client{Timeout: timeout}).Do(req)
		if requestErr != nil {
			return "", requestErr
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		return string(body), readErr
	}
	requestRoute := func() bool {
		body, err := requestPath(routingID, "/", 300*time.Millisecond)
		return err == nil && body == echoBody
	}
	// Retry brief rotation failures within one TCP window. Each attempt also
	// has its own request timeout.
	requestAcrossRotation := func() bool {
		retryUntil := time.Now().Add(300 * time.Millisecond)
		for {
			if requestRoute() {
				return true
			}
			if time.Now().After(retryUntil) {
				return false
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for !requestRoute() {
		if time.Now().After(deadline) {
			t.Fatal("public qURL route did not deliver local HTTP bytes")
		}
		time.Sleep(20 * time.Millisecond)
	}
	observations := recorder.snapshot()
	if len(observations) != 1 || observations[0].op != "NewProxy" {
		t.Fatalf("expected one initial proxy before rotation, got %#v", observations)
	}
	oldProxyName := observations[0].proxyName
	type slowResult struct {
		body string
		err  error
	}
	slowDone := make(chan slowResult, 1)
	go func() {
		body, err := requestPath(routingID, "/slow", 8*time.Second)
		slowDone <- slowResult{body: body, err: err}
	}()
	select {
	case <-slowStarted:
	case <-time.After(time.Second):
		t.Fatal("in-flight request never reached the old proxy")
	}

	// NewProxy is observed before FRPS installs the route. Wait for the
	// replacement attempt, then check traffic within the same rotation budget.
	replacementDeadline := time.Now().Add(3 * time.Second)
	for {
		newProxies := 0
		for _, observation := range recorder.snapshot() {
			if observation.op == "NewProxy" {
				newProxies++
			}
		}
		if newProxies >= 2 {
			break
		}
		if time.Now().After(replacementDeadline) {
			t.Fatalf("replacement proxy was not admitted; observations=%#v", recorder.snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !requestAcrossRotation() {
		t.Fatal("new request did not route through the serving replacement")
	}
	unblockSlow()
	select {
	case result := <-slowDone:
		if result.err != nil || result.body != echoBody {
			t.Fatalf("in-flight old-session request was interrupted: body=%q err=%v", result.body, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight old-session request did not complete during drain")
	}

	rotationDeadline := time.Now().Add(6 * time.Second)
	for admitter.admissions() < 3 {
		if requestAcrossRotation() {
			if time.Now().After(rotationDeadline) {
				t.Fatalf("NHP sessions did not rotate twice; admissions=%d", admitter.admissions())
			}
			time.Sleep(40 * time.Millisecond)
			continue
		}
		t.Fatalf("public route dropped across make-before-break rotation; admissions=%d", admitter.admissions())
	}
	closedOld := false
	for _, observation := range recorder.snapshot() {
		if observation.op == "CloseProxy" && observation.proxyName == oldProxyName {
			closedOld = true
			break
		}
	}
	if !closedOld {
		t.Fatalf("old proxy %q was not unregistered after drain: %#v", oldProxyName, recorder.snapshot())
	}

	if external {
		// A supervisor restart keeps durable intent and resumes the same route
		// only after the replacement process receives its first reload.
		daemon.close()
		stored, err := registry.Get(context.Background(), srv.Key.CRID)
		if err != nil || stored.DesiredState != "on" || stored.ServingEpoch != 1 {
			t.Fatalf("supervisor stop changed durable sharing: %+v, %v", stored, err)
		}
		controller = startExternalJourneyDaemon(t, daemon, stateDir, srv.URL)
		if err := controller.Ensure(context.Background()); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(5 * time.Second)
		for !requestRoute() {
			if time.Now().After(deadline) {
				t.Fatal("external restart did not resume the stored route")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	srv.Script(http.MethodPut, sharingPath, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID,
			"desired_state": "off", "serving_epoch": 2, "connection_state": "stopped",
		}, nil)
	})
	stop := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "stop", srv.Key.CRID},
		env:           env,
		shareRegistry: registry, shareDaemon: controller, shareStateDir: stateDir,
	})
	if stop.code != 0 {
		t.Fatalf("stop result code=%d stderr=%s", stop.code, stop.stderr.String())
	}
	deadline = time.Now().Add(5 * time.Second)
	for len(daemon.manager.Running()) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if running := daemon.manager.Running(); len(running) != 0 {
		t.Fatalf("stop left daemon sessions running: %#v", running)
	}

	deleteResource := func(crid string) {
		t.Helper()
		deleted := runCLI(t, &runOpts{
			args:          []string{"--endpoint", srv.URL, "delete", crid, "--yes"},
			env:           env,
			shareRegistry: registry, shareDaemon: controller, shareStateDir: stateDir,
		})
		if deleted.code != 0 {
			t.Fatalf("delete result code=%d stderr=%s", deleted.code, deleted.stderr.String())
		}
	}
	deleteResource(srv.Key.CRID)
	assertLocalConnectorResourceRetired(t, stateDir, connectorID)

	oldRoutingID := routingID
	resourceKey = apitest.GenerateResourceKey(t)
	routingDigest := sha256.Sum256(resourceKey.DER)
	routingID = "c-" + base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding).EncodeToString(routingDigest[:])
	replacementPath := "/v1/resources/" + resourceKey.CRID + "/sharing"
	srv.Script(http.MethodGet, replacementPath, func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": resourceKey.ResourceID, "crid": resourceKey.CRID,
			"desired_state": "off", "serving_epoch": 0, "connection_state": "stopped",
		}, nil)
	})
	servingReplacement := func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{
			"resource_id": resourceKey.ResourceID, "crid": resourceKey.CRID,
			"desired_state": "on", "serving_epoch": 1, "connection_state": "serving",
		}, nil)
	}
	srv.ScriptRepeat(http.MethodPut, replacementPath, 2, servingReplacement)
	srv.ScriptRepeat(http.MethodGet, replacementPath, 3, servingReplacement)
	// Each publish first creates its resource over the API, with privacy
	// stated. After the delete the same name makes a new resource; the
	// repeated publish finds that one.
	createReplacement := func(found bool) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			apitest.WriteEnvelope(t, w, http.StatusCreated, map[string]any{
				"resource_id": resourceKey.ResourceID, "crid": resourceKey.CRID, "private": true,
			}, map[string]any{"found_existing": found})
		}
	}
	srv.Script(http.MethodPost, "/v1/resources", createReplacement(false), createReplacement(true))
	for range 2 {
		republished := runCLI(t, &runOpts{
			args:          []string{"--endpoint", srv.URL, "--quiet", "publish", echo.URL, "--id", connectorID},
			env:           env,
			shareRegistry: registry, shareDaemon: controller, shareStateDir: stateDir,
			localResource: resolver, sharingWaitLimit: 10 * time.Second,
		})
		if republished.code != 0 || republished.stdout.String() != resourceKey.CRID+"\n" {
			t.Fatalf("same-name publish result code=%d stdout=%q stderr=%s", republished.code, republished.stdout.String(), republished.stderr.String())
		}
	}
	if creates != 2 || continuations != 1 {
		t.Fatalf("native resource requests created=%d continued=%d, want 2/1", creates, continuations)
	}
	deadline = time.Now().Add(5 * time.Second)
	for !requestRoute() {
		if time.Now().After(deadline) {
			t.Fatal("same-name replacement did not serve local HTTP bytes")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if body, err := requestPath(oldRoutingID, "/", time.Second); err == nil && body == echoBody {
		t.Fatal("deleted resource route served the same-name replacement")
	}
	// An old-CRID delete retry must not retire or remove the replacement that
	// now owns the same name.
	deleteResource(srv.Key.CRID)
	if _, err := registry.Get(context.Background(), resourceKey.CRID); err != nil {
		t.Fatalf("old-CRID delete removed replacement registry row: %v", err)
	}
	if !requestRoute() {
		t.Fatal("old-CRID delete interrupted the replacement route")
	}
}

func TestDaemonServesTwoResourcesAndStopsOneIndependently(t *testing.T) {
	if testing.Short() {
		t.Skip("real FRP multi-resource journey")
	}
	newEcho := func(body string) (*httptest.Server, int) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(server.Close)
		parsed, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		port, err := strconv.Atoi(parsed.Port())
		if err != nil {
			t.Fatal(err)
		}
		return server, port
	}
	echoA, portA := newEcho("resource-a")
	echoB, portB := newEcho("resource-b")
	keyA := apitest.GenerateResourceKey(t)
	keyB := apitest.GenerateResourceKey(t)
	routingA := "c-" + strings.Repeat("a", 52)
	routingBDigest := sha256.Sum256([]byte("routing-b"))
	routingB := "c-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(routingBDigest[:]))
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, share := range []connectorstate.LocalShare{
		{CRID: keyA.CRID, ResourceID: keyA.ResourceID, ConnectorID: "local-a", ConnectorRoutingID: routingA, KnockResourceID: "q_connector_catalog", TargetURL: echoA.URL, LocalIP: "127.0.0.1", LocalPort: portA, DesiredState: "on", ServingEpoch: 1},
		{CRID: keyB.CRID, ResourceID: keyB.ResourceID, ConnectorID: "local-b", ConnectorRoutingID: routingB, KnockResourceID: "q_connector_catalog", TargetURL: echoB.URL, LocalIP: "127.0.0.1", LocalPort: portB, DesiredState: "on", ServingEpoch: 1},
	} {
		if err := registry.Put(context.Background(), &share); err != nil {
			t.Fatal(err)
		}
	}
	frpsPort := reserveCmdTCPPort(t)
	vhostPort := reserveCmdTCPPort(t)
	recorder := newCmdProxyRecorder(t)
	caFile := startCmdFRPS(t, frpsPort, vhostPort, "hermetic.test", recorder.server.URL)
	admitter := &journeyAdmitter{host: "localhost:" + strconv.Itoa(frpsPort), serving: make(chan struct{})}
	common, err := connectordaemon.ConfiguredFRPCommon(2, 5, caFile, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := connectordaemon.NewNativeGroupFactory(admitter, common, "test")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := connectordaemon.NewManager(registry, factory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	requestRoute := func(routing, body string) bool {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(vhostPort)+"/", http.NoBody)
		req.Host = routing + ".hermetic.test"
		response, err := (&http.Client{Timeout: 300 * time.Millisecond}).Do(req)
		if err != nil {
			return false
		}
		data, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		return err == nil && string(data) == body
	}
	waitRoute := func(routing, body string) {
		deadline := time.Now().Add(5 * time.Second)
		for !requestRoute(routing, body) {
			if time.Now().After(deadline) {
				t.Fatalf("route %s did not serve %q", routing, body)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitRoute(routingA, "resource-a")
	waitRoute(routingB, "resource-b")
	if len(recorder.snapshot()) < 2 {
		t.Fatalf("FRPS NewProxy observations = %#v, want two resources", recorder.snapshot())
	}
	if got := admitter.admissions(); got != 1 {
		t.Fatalf("admissions = %d, want one knock for the whole Connector session group", got)
	}
	if _, err := registry.SetDesired(context.Background(), keyA.ResourceID, "off", 2); err != nil {
		t.Fatal(err)
	}
	manager.Trigger()
	deadline := time.Now().Add(5 * time.Second)
	for {
		running := manager.Running()
		if len(running) == 1 && running[keyB.ResourceID] == keyB.CRID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stop-one running set = %#v", running)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitRoute(routingB, "resource-b")
}

func TestForegroundPublishStartupFailureStopsOwnedSharing(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "off", 0, "stopped"))
	srv.Script(http.MethodPut, path,
		sharingResponse(t, srv, "on", 1, "connecting"),
		sharingResponse(t, srv, "off", 2, "stopped"),
	)
	want := errors.New("foreground daemon startup failed")
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000", "--foreground"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource:   resolvedLocalResource(srv, false),
		foregroundDaemon: func(context.Context, *globalOpts, string, string) error {
			return want
		},
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), want.Error()) {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	requests := sharingRequests(t, srv)
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPut || requests[2].Method != http.MethodPut {
		t.Fatalf("lifecycle requests = %#v, want GET, on PUT, foreground-owned off PUT", requests)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != 2 {
		t.Fatalf("foreground startup cleanup = %+v err=%v", local, err)
	}
}

func TestForegroundPublishServingTimeoutIsNotMaskedByDaemonCancellation(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := foregroundLifecycleStateDir(t, "qurl-fg-timeout-")
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "off", 0, "stopped"))
	srv.Script(http.MethodPut, path,
		sharingResponse(t, srv, "on", 1, "connecting"),
		sharingResponse(t, srv, "off", 2, "stopped"),
	)
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 1, "connecting"))
	started := make(chan struct{})
	stopped := make(chan struct{})
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000", "--foreground"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey},
		shareRegistry: registry, shareStateDir: stateDir,
		preflightTarget:  func(context.Context, string, int) error { return nil },
		localResource:    resolvedLocalResource(srv, false),
		foregroundDaemon: foregroundIPCTestDaemon(started, stopped),
		sharingWaitLimit: 5 * time.Millisecond,
	})
	if res.code == 0 || res.code == 130 ||
		!strings.Contains(res.stderr.String(), "did not start serving") ||
		!strings.Contains(res.stderr.String(), "connection=connecting") ||
		!strings.Contains(res.stderr.String(), "deadline exceeded") {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	select {
	case <-stopped:
	default:
		t.Fatal("foreground daemon was not joined after serving timeout")
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != 2 {
		t.Fatalf("foreground timeout cleanup = %+v err=%v", local, err)
	}
}

func TestForegroundPublishCancellationDrainsAndStopsOwnedSharing(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) { runForegroundPublishCancellation(t, format) })
	}
}

func runForegroundPublishCancellation(t *testing.T, format string) {
	t.Helper()
	srv := apitest.NewServer(t)
	stateDir := foregroundLifecycleStateDir(t, "qurl-fg-")
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "off", 0, "stopped"))
	srv.Script(http.MethodPut, path,
		sharingResponse(t, srv, "on", 1, "connecting"),
		sharingResponse(t, srv, "off", 2, "stopped"),
	)
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", 1, "serving"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	done := make(chan *runResult, 1)
	go func() {
		done <- runCLI(t, &runOpts{
			ctx:              ctx,
			firstTermsNotice: true,
			args:             []string{"--endpoint", srv.URL, "-o", format, "publish", "http://127.0.0.1:3000", "--foreground"},
			env:              map[string]string{"QURL_API_KEY": testAPIKey},
			shareRegistry:    registry, shareStateDir: stateDir,
			preflightTarget:  func(context.Context, string, int) error { return nil },
			localResource:    resolvedLocalResource(srv, false),
			foregroundDaemon: foregroundIPCTestDaemon(started, stopped),
		})
	}()
	select {
	case <-started:
	case res := <-done:
		t.Fatalf("foreground publish exited before IPC bind: code=%d stdout=%s stderr=%s", res.code, res.stdout.String(), res.stderr.String())
	case <-time.After(2 * time.Second):
		t.Fatal("foreground daemon did not bind IPC")
	}
	// The create request that states privacy, then the three sharing requests
	// that reach serving.
	deadline := time.Now().Add(2 * time.Second)
	for len(srv.Requests()) < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("foreground publish did not reach serving; requests=%#v", srv.Requests())
		}
		time.Sleep(time.Millisecond)
	}
	// The foreground command is still running: JSON must already be delivered
	// and recorded, not delayed until this command exits on cancellation.
	deadline = time.Now().Add(2 * time.Second)
	for {
		shown, err := connectorstate.TermsNoticeShown(stateDir, termsVersion)
		if err != nil {
			t.Fatal(err)
		}
		if shown {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("foreground notice was not recorded while serving")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	var res *runResult
	select {
	case res = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("foreground publish did not return after cancellation")
	}
	if res.code == 0 {
		t.Fatalf("canceled foreground publish exit=0 stdout=%s stderr=%s", res.stdout.String(), res.stderr.String())
	}
	select {
	case <-stopped:
	default:
		t.Fatal("foreground daemon was not joined before command returned")
	}
	if format == "json" {
		var document map[string]any
		if err := json.Unmarshal(res.stdout.Bytes(), &document); err != nil {
			t.Fatal(err)
		}
		if document["terms_notice"] != termsNotice {
			t.Fatal("foreground JSON lost notice")
		}
	} else if !strings.Contains(res.stderr.String(), termsNotice) {
		t.Fatal("foreground text lost notice")
	}
	requests := sharingRequests(t, srv)
	if len(requests) != 4 || requests[3].Method != http.MethodPut {
		t.Fatalf("lifecycle requests = %#v, want final foreground-owned off PUT", requests)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != 2 {
		t.Fatalf("foreground cancellation cleanup = %+v err=%v", local, err)
	}
}

// resolvedLocalResource answers the Connector resource request with the
// mock's one resource. Like the production resolver it asks for the Connector
// ID first: that call is where publish creates the resource over the API with
// its privacy stated, and a resolver that skips it is refused. found is what
// that create answer reports, so the mock is told the same.
func resolvedLocalResource(srv *apitest.Server, found bool) localResourceResolver {
	srv.SetPublishFoundExisting(found)
	return func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
		if _, err := resolveID("agent-one"); err != nil {
			return nil, err
		}
		return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{
			ResourcePublicKey: srv.Key.ResourceID, CRID: srv.Key.CRID, Slug: "local-test",
			ConnectorRoutingID: "c-" + strings.Repeat("a", 52), KnockResourceID: "q_catalog_key",
		}, FoundExisting: &found}, nil
	}
}

func foregroundIPCTestDaemon(started, stopped chan struct{}) func(context.Context, *globalOpts, string, string) error {
	return func(ctx context.Context, opts *globalOpts, stateDir, jobVersion string) error {
		defer close(stopped)
		manager, err := connectordaemon.NewManager(emptyForegroundRegistry{}, emptyForegroundFactory{})
		if err != nil {
			return err
		}
		runCtx, cancelRun := context.WithCancel(ctx)
		defer cancelRun()
		path, err := connectordaemon.SocketPathForStateDir(stateDir, opts.lookupEnv)
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			done <- (&connectordaemon.IPCServer{
				StateDir: stateDir, SocketPath: path, Manager: manager, JobVersion: jobVersion,
			}).Run(runCtx)
		}()
		readyCtx, cancelReady := context.WithTimeout(ctx, 2*time.Second)
		err = (connectordaemon.IPCClient{SocketPath: path}).WaitReady(readyCtx)
		cancelReady()
		if err != nil {
			cancelRun()
			return errors.Join(err, <-done)
		}
		close(started)
		return <-done
	}
}

type emptyForegroundRegistry struct{}

func (emptyForegroundRegistry) List(context.Context) ([]connectorstate.LocalShare, error) {
	return nil, nil
}

func (emptyForegroundRegistry) DisableAtCurrentEpoch(context.Context, string, uint64) (*connectorstate.LocalShare, error) {
	return nil, errors.New("empty foreground registry has no resource")
}

type emptyForegroundFactory struct{}

func (emptyForegroundFactory) NewGroupRunner(context.Context, *connectordaemon.GroupConfig) (connectordaemon.GroupRunner, error) {
	return nil, errors.New("empty foreground factory has no resource")
}

func foregroundLifecycleStateDir(t *testing.T, pattern string) string {
	t.Helper()
	base := ""
	if os.PathSeparator != '\\' {
		base = "/tmp"
	}
	root, err := os.MkdirTemp(base, pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	dir := filepath.Join(root, "connector-state")
	if err := connectorstate.EnsureDirMode(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func localShareFixture(srv *apitest.Server) connectorstate.LocalShare {
	return connectorstate.LocalShare{
		CRID: srv.Key.CRID, ResourceID: srv.Key.ResourceID,
		ConnectorID: "local-test", ConnectorRoutingID: "c-" + strings.Repeat("a", 52),
		KnockResourceID: "q_catalog_key", TargetURL: "http://127.0.0.1:3000",
		LocalIP: "127.0.0.1", LocalPort: 3000, DesiredState: "off", ServingEpoch: 4,
	}
}

func seedLocalConnectorResourceBinding(t *testing.T, stateDir string, local *connectorstate.LocalShare) {
	t.Helper()
	store, err := connectorstate.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	tx, err := store.BeginConnectorResource(context.Background(), local.ConnectorID)
	if err != nil {
		t.Fatal(err)
	}
	binding := &connectorstate.ConnectorResourceBinding{
		ConnectorID: local.ConnectorID, ResourceID: local.ResourceID, CRID: local.CRID,
		ConnectorRoutingID: local.ConnectorRoutingID, KnockResourceID: local.KnockResourceID,
	}
	if err := tx.Commit(binding); err != nil {
		_ = tx.Close()
		t.Fatal(err)
	}
	if err := tx.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertLocalConnectorResourceRetired(t *testing.T, stateDir, connectorID string) {
	t.Helper()
	store, err := connectorstate.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, retired, found, err := store.ConnectorResourceBinding(context.Background(), connectorID)
	if err != nil || !found || !retired {
		t.Fatalf("deleted Connector binding found=%t retired=%t err=%v", found, retired, err)
	}
}

// startExternalJourneyDaemon uses the production controller and IPC with real
// Connector sessions. Only cloud admission is supplied by the local fixture.
func startExternalJourneyDaemon(t *testing.T, daemon *journeyDaemon, stateDir, endpoint string) shareDaemonController {
	t.Helper()
	common, err := connectordaemon.ConfiguredFRPCommon(2, 5, daemon.caFile, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := connectordaemon.NewNativeGroupFactory(daemon.admitter, common, daemon.version)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := connectordaemon.NewManager(daemon.registry, factory)
	if err != nil {
		t.Fatal(err)
	}
	manager.DeferFirstReconcile = true
	admissionsBefore := daemon.admitter.admissions()
	ctx, cancel := context.WithCancel(context.Background())
	daemon.manager, daemon.cancel, daemon.done = manager, cancel, make(chan error, 1)
	version, err := connectordaemon.JobVersion(daemon.version, connectordaemon.GroupModeSingle, "")
	if err != nil {
		t.Fatal(err)
	}
	server := &connectordaemon.IPCServer{StateDir: stateDir, SocketPath: stateSocketPath(t, stateDir), Manager: manager, JobVersion: version}
	go func() { daemon.done <- server.Run(ctx) }()
	controller, err := connectordaemon.NewJobController(stateDir, t.TempDir(), daemon.version, endpoint, connectordaemon.GroupModeSingle, connectorstate.RuntimeSupervisionExternal, func() (qurl.HubBootstrap, error) {
		t.Error("external lifecycle resolved native job deployment")
		return qurl.HubBootstrap{}, errors.New("unexpected native job deployment")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if err := controller.IPC.WaitReady(ready); err != nil {
		t.Fatal(err)
	}
	if daemon.admitter.admissions() != admissionsBefore {
		t.Fatal("external daemon admitted a session before reload")
	}
	return controller
}

// TestInspectDegradesWhenTheRuntimeDirCannotResolve pins that an unresolvable
// QURL_CONNECTOR_RUNTIME_DIR does not silence inspect. That misconfiguration
// is exactly what someone runs inspect to diagnose, so the resource and
// target facts must still print, with the daemon reported unavailable.
func TestInspectDegradesWhenTheRuntimeDirCannotResolve(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows named pipes discard the runtime directory, so there is no
		// unresolvable value to degrade over.
		t.Skip("QURL_CONNECTOR_RUNTIME_DIR does not reach the Windows pipe address")
	}
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID+"/sharing",
		sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"))
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "inspect", srv.Key.CRID, "-o", "json"},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
			connectordaemon.RuntimeDirEnv: "relative/runtime",
		},
		shareRegistry: registry, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 {
		t.Fatalf("inspect exit=%d stderr=%q, want the degraded document", res.code, res.stderr.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(res.stdout.Bytes(), &doc); err != nil {
		t.Fatalf("inspect stdout is not JSON: %v (%q)", err, res.stdout.String())
	}
	if doc["daemon_state"] != "unavailable" || doc["failure_category"] != "local_daemon" {
		t.Fatalf("degraded document = %v, want an unavailable local_daemon", doc)
	}
	if doc["target_url"] != seed.TargetURL {
		t.Fatalf("degraded document lost the target: %v", doc)
	}
}

// TestRestartWithoutTargetKeepsTodaysOutput pins the plain-restart documents
// byte for byte: a restart that does not move the share must print exactly
// what it printed before --target existed.
func TestRestartWithoutTargetKeepsTodaysOutput(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "on"
			if err := registry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			path := "/v1/resources/" + srv.Key.CRID + "/sharing"
			srv.Script(http.MethodGet, path,
				sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"),
				sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"),
			)
			srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
			args := []string{"--endpoint", srv.URL, "restart", srv.Key.CRID}
			want := "CRID:           " + srv.Key.CRID + "\n" +
				"Target:         http://127.0.0.1:3000\n" +
				"Desired:        on\n" +
				"Observed:       serving\n" +
				"Serving epoch:  5\n"
			if format == "json" {
				args = append(args, "-o", "json")
				want = "{\n" +
					"  \"crid\": \"" + srv.Key.CRID + "\",\n" +
					"  \"resource_id\": \"" + srv.Key.ResourceID + "\",\n" +
					"  \"target_url\": \"http://127.0.0.1:3000\",\n" +
					"  \"desired_state\": \"on\",\n" +
					"  \"connection_state\": \"serving\",\n" +
					"  \"serving_epoch\": 5,\n" +
					"  \"publisher\": {\n" +
					"    \"verified\": false\n" +
					"  }\n" +
					"}\n"
			}
			daemon := &recordingShareDaemon{}
			res := runCLI(t, &runOpts{
				args: args,
				env: map[string]string{
					"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
				},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error { return nil },
			})
			if res.code != 0 || res.stderr.Len() != 0 {
				t.Fatalf("exit=%d stderr=%q", res.code, res.stderr.String())
			}
			if got := res.stdout.String(); got != want {
				t.Fatalf("restart stdout changed:\n got: %q\nwant: %q", got, want)
			}
			if daemon.ensures != 1 || daemon.reloads != 0 {
				t.Fatalf("daemon ensures/reloads = %d/%d, want 1/0", daemon.ensures, daemon.reloads)
			}
		})
	}
}

func TestRestartWithTargetMovesShareAtTheReturnedEpoch(t *testing.T) {
	// The destination follows the local publish rules, so a name resolves to
	// its canonical loopback origin and an IPv6 loopback literal is kept as one.
	targets := []struct{ name, target, canonical, ip, preflight string }{
		{"localhost", "http://localhost:4000", "http://127.0.0.1:4000", "127.0.0.1", "127.0.0.1:4000"},
		{"ipv6 loopback", "http://[::1]:4000", "http://[::1]:4000", "::1", "[::1]:4000"},
	}
	for _, format := range []string{"text", "json"} {
		for _, target := range targets {
			t.Run(format+"/"+target.name, func(t *testing.T) {
				srv := apitest.NewServer(t)
				stateDir := connectorStateTestDir(t)
				registry, err := openOwnedTestShareRegistry(stateDir)
				if err != nil {
					t.Fatal(err)
				}
				seed := localShareFixture(srv)
				seed.DesiredState = "off" // A successful retarget also restores a locally disabled share.
				if err := registry.Put(context.Background(), &seed); err != nil {
					t.Fatal(err)
				}
				path := "/v1/resources/" + srv.Key.CRID + "/sharing"
				srv.Script(http.MethodGet, path,
					sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"),
					sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"),
				)
				srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
				args := []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", target.target}
				if format == "json" {
					args = append(args, "-o", "json")
				}
				var preflights []string
				daemon := &recordingShareDaemon{}
				res := runCLI(t, &runOpts{
					args: args,
					env: map[string]string{
						"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
					},
					shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
					preflightTarget: func(_ context.Context, ip string, port int) error {
						preflights = append(preflights, net.JoinHostPort(ip, strconv.Itoa(port)))
						return nil
					},
				})
				if res.code != 0 || res.stderr.Len() != 0 {
					t.Fatalf("exit=%d stderr=%q", res.code, res.stderr.String())
				}
				if len(preflights) != 1 || preflights[0] != target.preflight {
					t.Fatalf("preflighted %v, want only the destination %s", preflights, target.preflight)
				}
				requests := srv.Requests()
				if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodGet {
					t.Fatalf("requests = %#v, want GET, restart POST, readiness GET", requests)
				}
				if daemon.ensures != 1 || daemon.reloads != 0 {
					t.Fatalf("daemon ensures/reloads = %d/%d, want 1/0", daemon.ensures, daemon.reloads)
				}
				stored, err := registry.Get(context.Background(), srv.Key.CRID)
				if err != nil {
					t.Fatal(err)
				}
				if stored.TargetURL != target.canonical || stored.LocalIP != target.ip || stored.LocalPort != 4000 ||
					stored.DesiredState != "on" || stored.ServingEpoch != seed.ServingEpoch+1 {
					t.Fatalf("moved local state = %+v, want %s at epoch %d", stored, target.canonical, seed.ServingEpoch+1)
				}
				if format == "json" {
					var doc struct {
						TargetURL    string `json:"target_url"`
						ServingEpoch uint64 `json:"serving_epoch"`
					}
					if err := json.Unmarshal(res.stdout.Bytes(), &doc); err != nil {
						t.Fatalf("decode restart json: %v\n%s", err, res.stdout.String())
					}
					if doc.TargetURL != target.canonical || doc.ServingEpoch != seed.ServingEpoch+1 {
						t.Fatalf("restart json = %+v", doc)
					}
					return
				}
				if !strings.Contains(res.stdout.String(), "Target:         "+target.canonical+"\n") || strings.Contains(res.stdout.String(), seed.TargetURL) {
					t.Fatalf("stdout does not report the destination alone:\n%s", res.stdout.String())
				}
			})
		}
	}
}

func TestRestartRejectsNonLoopbackTargetBeforeAnyRequest(t *testing.T) {
	for name, target := range map[string]string{
		"remote host":            "http://192.0.2.1:4000",
		"remote query":           "https://example.test/?token=private-retarget-token",
		"malformed remote query": "https://example.test/?token=private-retarget-token\n",
		"https with path":        "https://127.0.0.1:4000/a",
		"path":                   "http://127.0.0.1:4000/app",
		"credentials":            "http://me:secret@127.0.0.1:4000",
		"empty":                  "",
	} {
		t.Run(name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			stateDir := connectorStateTestDir(t)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			seed := localShareFixture(srv)
			seed.DesiredState = "on"
			if err := registry.Put(context.Background(), &seed); err != nil {
				t.Fatal(err)
			}
			before, err := registry.Get(context.Background(), srv.Key.CRID)
			if err != nil {
				t.Fatal(err)
			}
			preflights := 0
			daemon := &recordingShareDaemon{}
			res := runCLI(t, &runOpts{
				args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", target},
				env: map[string]string{
					"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
				},
				shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
				preflightTarget: func(context.Context, string, int) error {
					preflights++
					return nil
				},
			})
			if res.code != exitcode.Usage || !strings.Contains(res.stderr.String(), "invalid target URL") {
				t.Fatalf("exit=%d stderr=%q, want usage error", res.code, res.stderr.String())
			}
			if strings.Contains(res.stderr.String(), "private-retarget-token") {
				t.Fatal("rejected target leaked its query")
			}
			if len(srv.Requests()) != 0 || preflights != 0 || daemon.ensures != 0 || daemon.reloads != 0 {
				t.Fatalf("rejected target reached requests/preflight/daemon = %#v/%d/%+v", srv.Requests(), preflights, daemon)
			}
			after, err := registry.Get(context.Background(), srv.Key.CRID)
			if err != nil || after.TargetURL != before.TargetURL || after.ServingEpoch != before.ServingEpoch || !after.UpdatedAt.Equal(before.UpdatedAt) {
				t.Fatalf("rejected target changed local state: %+v -> %+v, %v", before, after, err)
			}
		})
	}
}

type failRetargetRegistry struct {
	localShareRegistry
	err error
}

func (r *failRetargetRegistry) Retarget(context.Context, string, *connectorstate.LocalTarget, uint64) (*connectorstate.LocalShare, error) {
	return nil, r.err
}

func TestRestartWithTargetCompensatesWhenRegistryRefusesTheMove(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	baseRegistry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := baseRegistry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	moveErr := errors.New("registry refused the move")
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", seed.ServingEpoch+2, "stopped"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", "http://127.0.0.1:4000"},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: &failRetargetRegistry{localShareRegistry: baseRegistry, err: moveErr},
		shareDaemon:   daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), moveErr.Error()) {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	requests := srv.Requests()
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodPut {
		t.Fatalf("requests = %#v, want GET, restart POST, compensating off PUT", requests)
	}
	if daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("refused move reached daemon handoff: %+v", daemon)
	}
	local, err := baseRegistry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != seed.ServingEpoch+2 || local.TargetURL != seed.TargetURL {
		t.Fatalf("compensated local state = %+v err=%v", local, err)
	}
}

func TestRestartTargetPreflightFailureLeavesEpochUntouched(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	before, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil {
		t.Fatal(err)
	}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args:          []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", "http://127.0.0.1:4000"},
		env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return errors.New("destination unavailable") },
	})
	if res.code == 0 || len(srv.Requests()) != 0 || daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("preflight reached authority or daemon: exit=%d requests=%v daemon=%+v", res.code, srv.Requests(), daemon)
	}
	after, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || after.TargetURL != before.TargetURL || after.ServingEpoch != before.ServingEpoch || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("preflight changed registry: %+v -> %+v (%v)", before, after, err)
	}
}

// TestRestartWithTargetCompensatesAfterTheMoveIsWritten pins the one
// post-write compensation shape the refused-move test cannot reach: the
// registry already holds the new target at the new epoch when daemon.Ensure
// fails, so the compensation has to turn that row off in place rather than
// restore the old target.
func TestRestartWithTargetCompensatesAfterTheMoveIsWritten(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	setupErr := errors.New("daemon handoff failed after the move")
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	srv.Script(http.MethodPut, path, sharingResponse(t, srv, "off", seed.ServingEpoch+2, "stopped"))
	daemon := &recordingShareDaemon{ensureErr: setupErr}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", "http://127.0.0.1:4000"},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code == 0 || !strings.Contains(res.stderr.String(), setupErr.Error()) {
		t.Fatalf("result code=%d stderr=%s", res.code, res.stderr.String())
	}
	if daemon.ensures != 1 {
		t.Fatalf("daemon ensures = %d, want the one failing handoff", daemon.ensures)
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.DesiredState != "off" || local.ServingEpoch != seed.ServingEpoch+2 {
		t.Fatalf("compensated local state = %+v err=%v, want off at epoch %d", local, err, seed.ServingEpoch+2)
	}
	if local.TargetURL != "http://127.0.0.1:4000" || local.LocalPort != 4000 {
		t.Fatalf("compensated row = %+v, want the already-written new target turned off in place", local)
	}
}

// TestRestartWithTargetWithoutALocalRowNeverReachesTheNetwork pins the
// ordering: a CRID this machine does not share locally is refused by
// controllableLocalShare before the preflight dial and before any request.
func TestRestartWithTargetWithoutALocalRowNeverReachesTheNetwork(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", "http://127.0.0.1:4000"},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error {
			t.Fatal("preflight dialed a target for a CRID with no local row")
			return nil
		},
	})
	if res.code == 0 {
		t.Fatalf("restart --target without a local row succeeded: %s", res.stdout.String())
	}
	if requests := srv.Requests(); len(requests) != 0 {
		t.Fatalf("requests = %#v, want none before the local-row check", requests)
	}
	if daemon.ensures != 0 || daemon.reloads != 0 {
		t.Fatalf("missing local row reached daemon handoff: %+v", daemon)
	}
}

// TestRestartWithTargetEqualToTheStoredTargetStillMovesTheRow pins which
// branch a redundant --target takes: it is still a Retarget write (same
// origin, newer epoch), so the daemon sees an unchanged route definition and
// its ordinary restart path handles it.
func TestRestartWithTargetEqualToTheStoredTargetStillMovesTheRow(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path,
		sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"),
		sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"),
	)
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	daemon := &recordingShareDaemon{}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", seed.TargetURL},
		env: map[string]string{
			"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir,
		},
		shareRegistry: registry, shareDaemon: daemon, shareStateDir: stateDir,
		preflightTarget: func(context.Context, string, int) error { return nil },
	})
	if res.code != 0 || res.stderr.Len() != 0 {
		t.Fatalf("exit=%d stderr=%q", res.code, res.stderr.String())
	}
	local, err := registry.Get(context.Background(), srv.Key.CRID)
	if err != nil || local.TargetURL != seed.TargetURL || local.ServingEpoch != seed.ServingEpoch+1 || local.DesiredState != "on" {
		t.Fatalf("redundant move = %+v err=%v, want the same target on the advanced epoch", local, err)
	}
	if daemon.ensures != 1 || daemon.reloads != 0 {
		t.Fatalf("daemon ensures/reloads = %d/%d, want 1/0", daemon.ensures, daemon.reloads)
	}
}

func TestRestartRetargetServesNewOriginThroughRealConnector(t *testing.T) {
	if testing.Short() {
		t.Skip("real FRP daemon journey")
	}
	t.Run("HTTP", func(t *testing.T) { testRetargetThroughConnector(t, false) })
	t.Run("HTTPS", func(t *testing.T) { testRetargetThroughConnector(t, true) })
}
func testRetargetThroughConnector(t *testing.T, encrypted bool) {
	t.Helper()
	origin := func(body string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(server.Close)
		return server
	}
	oldOrigin := origin("old-origin")
	var newOrigin *httptest.Server
	var ca string
	if encrypted {
		newOrigin, ca = testHTTPSOrigin(t)
	} else {
		newOrigin = origin("new-origin")
	}
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	if err := connectorstate.EstablishExternalRuntimeMode(context.Background(), stateDir); err != nil {
		t.Fatal(err)
	}
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := localShareFixture(srv)
	target, err := restartTarget(oldOrigin.URL)
	if err != nil {
		t.Fatal(err)
	}
	seed.TargetURL, seed.LocalIP, seed.LocalPort = target.canonicalOrigin, target.localIP, target.localPort
	seed.DesiredState = "on"
	if err := registry.Put(context.Background(), &seed); err != nil {
		t.Fatal(err)
	}
	frpsPort, vhostPort := reserveCmdTCPPort(t), reserveCmdTCPPort(t)
	recorder := newCmdProxyRecorder(t)
	caFile := startCmdFRPS(t, frpsPort, vhostPort, "hermetic.test", recorder.server.URL)
	daemon := &journeyDaemon{caFile: caFile, registry: registry, admitter: &journeyAdmitter{host: "localhost:" + strconv.Itoa(frpsPort), serving: make(chan struct{})}, version: "test"}
	t.Cleanup(daemon.close)
	controller := startExternalJourneyDaemon(t, daemon, stateDir, srv.URL)
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	expectBody := func(want string) {
		t.Helper()
		client := &http.Client{Timeout: 300 * time.Millisecond}
		deadline := time.Now().Add(10 * time.Second)
		var got string
		for time.Now().Before(deadline) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(vhostPort)+"/", http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = seed.ConnectorRoutingID + ".hermetic.test"
			if response, err := client.Do(req); err == nil {
				body, readErr := io.ReadAll(response.Body)
				_ = response.Body.Close()
				got = string(body)
				if readErr == nil && response.StatusCode == http.StatusOK && got == want {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("Connector response = %q, want %q", got, want)
	}
	expectBody("old-origin")
	oldOrigin.Close()
	path := "/v1/resources/" + srv.Key.CRID + "/sharing"
	srv.Script(http.MethodGet, path, sharingResponse(t, srv, "on", seed.ServingEpoch, "serving"), sharingResponse(t, srv, "on", seed.ServingEpoch+1, "serving"))
	srv.Script(http.MethodPost, path+"/restart", sharingResponse(t, srv, "on", seed.ServingEpoch+1, "connecting"))
	args := []string{"--endpoint", srv.URL, "restart", srv.Key.CRID, "--target", newOrigin.URL}
	if encrypted {
		args = append(args, "--origin-ca", ca, "--origin-server-name", "example.com")
	}
	res := runCLI(t, &runOpts{
		args:          args,
		env:           map[string]string{"QURL_API_KEY": testAPIKey, connectorstate.EnvRuntimeSupervision: "external"},
		shareRegistry: registry, shareDaemon: controller, shareStateDir: stateDir, sharingWaitLimit: 10 * time.Second,
	})
	if res.code != 0 {
		t.Fatalf("restart exit=%d stderr=%s", res.code, res.stderr.String())
	}
	expectBody("new-origin")
	stored, err := registry.Get(context.Background(), seed.CRID)
	if err != nil {
		t.Fatal(err)
	}
	if encrypted && (stored.OriginCAFile != ca || stored.OriginServerName != "example.com") {
		t.Fatal("lost HTTPS trust on restart")
	}
	if stored.CRID != seed.CRID || stored.ResourceID != seed.ResourceID || stored.ConnectorID != seed.ConnectorID || stored.ConnectorRoutingID != seed.ConnectorRoutingID || stored.ServingEpoch != seed.ServingEpoch+1 || stored.TargetURL != newOrigin.URL {
		t.Fatalf("retarget changed identity or did not persist the new target: %+v", stored)
	}
	requests := srv.Requests()
	if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost || requests[2].Method != http.MethodGet {
		t.Fatalf("unexpected resource creation or API requests: %#v", requests)
	}
}

// TestPublishRejectsContradictoryAccessFlagsBeforeAnyRequest pins the usage
// errors for the flags that say who can open the resource. Each is refused on
// the command line, for a remote URL and for a local app, before a credential
// is read or a request is sent.
func TestPublishRejectsContradictoryAccessFlagsBeforeAnyRequest(t *testing.T) {
	key := "cHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHA="
	for _, test := range []struct {
		name  string
		flags []string
		want  string
	}{
		{name: "a device list on a public resource", flags: []string{"--public", "--allow-device-key", key}, want: msgAllowKeyWithPublic},
		{name: "private and public", flags: []string{"--private", "--public"}, want: msgPublicAndPrivate},
		{name: "private=true and public", flags: []string{"--private=true", "--public"}, want: msgPublicAndPrivate},
		{name: "private=false and public", flags: []string{"--private=false", "--public"}, want: msgPublicAndPrivate},
		{name: "private=false alone", flags: []string{"--private=false"}, want: msgPrivateFalse},
		{name: "a value that is not a public key", flags: []string{"--allow-device-key", "invalid"}, want: "--allow-device-key requires unique canonical"},
		{name: "the hidden flag with a bad list", flags: []string{"--private", "--allow-device-key", "invalid"}, want: "--allow-device-key requires unique canonical"},
		{name: "the same public key twice", flags: []string{"--allow-device-key", key, "--allow-device-key", key}, want: "--allow-device-key requires unique canonical"},
	} {
		for _, target := range []string{"https://example.com", "http://127.0.0.1:3000"} {
			t.Run(test.name+"/"+target, func(t *testing.T) {
				srv := apitest.NewServer(t)
				res := runCLI(t, &runOpts{
					args: append([]string{"--endpoint", srv.URL, "publish", target}, test.flags...),
					localResource: func(context.Context, *connectorshare.NativeRuntimeConfig, func(string) (string, error)) (*agent.ResolvedResource, error) {
						t.Error("a refused command line reached the Connector resource request")
						return nil, errors.New("unexpected Connector resource request")
					},
				})
				if res.code != exitcode.Usage || !strings.Contains(res.stderr.String(), test.want) {
					t.Fatalf("exit = %d, stderr = %q; want the usage error %q", res.code, res.stderr.String(), test.want)
				}
				mustEmptyStdout(t, res)
				if got := len(srv.Requests()); got != 0 {
					t.Fatalf("a refused command line sent %d requests", got)
				}
			})
		}
	}
}

func TestLocalPublishRejectsDivergentConnectorResource(t *testing.T) {
	srv := apitest.NewServer(t)
	stateDir := connectorStateTestDir(t)
	registry, err := openOwnedTestShareRegistry(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	res := runCLI(t, &runOpts{
		args: []string{"--endpoint", srv.URL, "publish", "http://127.0.0.1:3000"},
		env:  map[string]string{"QURL_API_KEY": testAPIKey}, shareStateDir: stateDir, shareRegistry: registry, shareDaemon: &recordingShareDaemon{},
		preflightTarget: func(context.Context, string, int) error { return nil },
		localResource: func(_ context.Context, _ *connectorshare.NativeRuntimeConfig, resolveID func(string) (string, error)) (*agent.ResolvedResource, error) {
			if _, err := resolveID("agent-one"); err != nil {
				return nil, err
			}
			return &agent.ResolvedResource{Resource: &qurl.ConnectorResource{CRID: "different", ResourcePublicKey: srv.Key.ResourceID}}, nil
		},
	})
	if res.code == 0 || res.stdout.Len() != 0 || !strings.Contains(res.stderr.String(), "does not match the Connector resource") {
		t.Fatalf("divergent Connector resource accepted: %s", res.stderr.String())
	}
}

// A committed revoke may fail its protection proof. Withdraw a confirmed
// revoked route without hiding the error that tells the caller to retry.
func TestDeleteFailureWithdrawsOnlyConfirmedRevokedShare(t *testing.T) {
	for _, test := range []struct {
		name           string
		deleteStatus   int
		resourceStatus string
		reloadErr      error
		wantExit       int
		wantWithdraw   bool
	}{
		{name: "revoked", deleteStatus: 503, resourceStatus: "revoked", wantExit: exitcode.Unavailable, wantWithdraw: true},
		{name: "cleanup failure preserves retry", deleteStatus: 503, resourceStatus: "revoked", reloadErr: connectordaemon.ErrAlreadyRunning, wantExit: exitcode.Unavailable, wantWithdraw: true},
		{name: "active", deleteStatus: 503, resourceStatus: "active", wantExit: exitcode.Unavailable},
		{name: "read unavailable", deleteStatus: 503, resourceStatus: "unavailable", wantExit: exitcode.Unavailable},
		{name: "server failure", deleteStatus: 500, resourceStatus: "revoked", wantExit: exitcode.ServerError, wantWithdraw: true},
		{name: "forbidden", deleteStatus: 403, resourceStatus: "revoked", wantExit: exitcode.Forbidden},
		{name: "rate limited", deleteStatus: 429, resourceStatus: "revoked", wantExit: exitcode.RateLimited},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			const deleteDetail = "Delete did not confirm protection; retry to confirm."
			srv.Script(http.MethodDelete, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, _ *http.Request) {
				apitest.WriteProblem(t, w, test.deleteStatus, "delete_failed", "Delete Failed", deleteDetail)
			})
			srv.Script(http.MethodGet, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, _ *http.Request) {
				if test.resourceStatus == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource": map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "type": "tunnel", "status": test.resourceStatus,
					"desired_state": "off", "serving_epoch": 1,
				}}, nil)
			})
			stateDir := connectorStateTestDir(t)
			t.Setenv("QURL_CONNECTOR_STATE_DIR", stateDir)
			registry, err := openOwnedTestShareRegistry(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			local := localShareFixture(srv)
			seedLocalConnectorResourceBinding(t, stateDir, &local)
			if err := registry.Put(context.Background(), &local); err != nil {
				t.Fatal(err)
			}
			daemon := &recordingShareDaemon{reloadErr: test.reloadErr}
			res := runCLI(t, &runOpts{
				args:          []string{"--endpoint", srv.URL, "delete", srv.Key.CRID, "--yes"},
				env:           map[string]string{"QURL_API_KEY": testAPIKey, "QURL_CONNECTOR_STATE_DIR": stateDir},
				shareRegistry: registry, shareStateDir: stateDir, shareDaemon: daemon,
			})
			if res.code != test.wantExit || !strings.Contains(res.stderr.String(), deleteDetail) {
				t.Fatalf("exit=%d stderr=%q; want exit %d and original delete error", res.code, res.stderr.String(), test.wantExit)
			}
			mustEmptyStdout(t, res)
			if test.reloadErr != nil && !strings.Contains(res.stderr.String(), "local sharing cleanup did not finish") {
				t.Fatalf("cleanup failure was hidden: %s", res.stderr.String())
			}
			_, err = registry.Get(context.Background(), srv.Key.CRID)
			if test.wantWithdraw {
				if !errors.Is(err, os.ErrNotExist) || daemon.reloads != 1 || daemon.ensures != 0 {
					t.Fatalf("revoked route not withdrawn: err=%v daemon=%+v", err, daemon)
				}
				assertLocalConnectorResourceRetired(t, stateDir, local.ConnectorID)
			} else {
				if err != nil || daemon.reloads != 0 || daemon.ensures != 0 {
					t.Fatalf("unconfirmed share changed: err=%v daemon=%+v", err, daemon)
				}
				store, err := connectorstate.Open(stateDir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = store.Close() }()
				_, retired, found, err := store.ConnectorResourceBinding(context.Background(), local.ConnectorID)
				if err != nil || !found || retired {
					t.Fatalf("unconfirmed binding changed: found=%t retired=%t err=%v", found, retired, err)
				}
			}
			if test.deleteStatus < 500 {
				for _, request := range srv.Requests() {
					if request.Method == http.MethodGet && request.Path == "/v1/resources/"+srv.Key.CRID {
						t.Fatal("unambiguous client failure triggered a resource readback")
					}
				}
			}
		})
	}
}

type delayedRetirementClient struct {
	qurlapi.Client
	readyAt time.Time
	epoch   uint64
}

func (c delayedRetirementClient) Sharing(_ context.Context, id string) (*qurlapi.Sharing, error) {
	state := qurlapi.ConnectionConnecting
	if !time.Now().Before(c.readyAt) {
		state = qurlapi.ConnectionServing
	}
	return &qurlapi.Sharing{CRID: id, ResourceID: "resource", ServingEpoch: c.epoch, DesiredState: qurlapi.DesiredStateOn, ConnectionState: state}, nil
}

func TestSharingWaitCoversPriorSessionRetirement(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		epoch                             uint64
		readyAfter, override, wantTimeout time.Duration
	}{
		{"initial publish", 1, 36 * time.Second, 0, 30 * time.Second},
		{"republish", 2, 36 * time.Second, 0, 0},
		{"start after stop", 3, 59 * time.Second, 0, 0},
		{"restart", 4, 62 * time.Second, 0, 0},
		{"stalled retirement", 4, 76 * time.Second, 0, 75 * time.Second},
		{"explicit limit", 4, 36 * time.Second, time.Second, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				client := delayedRetirementClient{epoch: tc.epoch, readyAt: start.Add(tc.readyAfter)}
				local := &connectorstate.LocalShare{ResourceID: "resource", CRID: "share"}
				result, err := waitForSharingWithDiagnostics(t.Context(), &globalOpts{}, client, local, "", tc.epoch, tc.override)
				if tc.wantTimeout != 0 {
					if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != tc.wantTimeout {
						t.Fatalf("after %v: %v, want deadline at %v", time.Since(start), err, tc.wantTimeout)
					}
					return
				}
				if err != nil || result == nil || result.ConnectionState != qurlapi.ConnectionServing || result.ServingEpoch != tc.epoch {
					t.Fatalf("after retirement: %+v, %v", result, err)
				}
			})
		})
	}
}
