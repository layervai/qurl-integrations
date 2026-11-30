package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	connectorservice "github.com/layervai/qurl-connector/pkg/service"
	qurl "github.com/layervai/qurl-go/qurl"

	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
)

const testHubKey = "CQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func testHubResolver() (qurl.HubBootstrap, error) {
	return qurl.HubBootstrap{Host: "sandbox-hub.example.layerv.ai", Port: 443, ServerPublicKeyB64: testHubKey}, nil
}

type recordingJobManager struct {
	jobs        []connectorservice.UserJob
	replaced    []connectorservice.UserJob
	status      *connectorservice.ServiceStatus
	statusErr   error
	statusCalls int
}

func (m *recordingJobManager) Ensure(job connectorservice.UserJob) error { //nolint:gocritic // interface requires a value.
	m.jobs = append(m.jobs, job)
	return nil
}
func (m *recordingJobManager) Replace(job connectorservice.UserJob) error { //nolint:gocritic // interface requires a value.
	m.replaced = append(m.replaced, job)
	return nil
}
func (*recordingJobManager) Remove(string) error { return nil }
func (m *recordingJobManager) Status(string) (connectorservice.ServiceStatus, error) {
	m.statusCalls++
	if m.statusErr != nil {
		return connectorservice.ServiceStatus{}, m.statusErr
	}
	if m.status != nil {
		return *m.status, nil
	}
	return connectorservice.ServiceStatus{Installed: true, Running: true}, nil
}

func TestJobControllerAbsentOwnerPersistsStableInstalledCommandPath(t *testing.T) {
	dir := t.TempDir()
	binaryPath := filepath.Join(dir, "bin", "qurl")
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(name string) (string, error) {
		if name != "qurl" {
			return "", errors.New("unexpected lookup")
		}
		return binaryPath, nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{}, false, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 1 || len(manager.replaced) != 0 || manager.statusCalls != 1 || reloads != 0 {
		t.Fatalf("absent owner manager ensure/replace/status/reload = %d/%d/%d/%d, want 1/0/1/0", len(manager.jobs), len(manager.replaced), manager.statusCalls, reloads)
	}
	for _, job := range manager.jobs {
		if job.BinaryPath != binaryPath {
			t.Fatalf("binary path = %q, want stable installed command %q", job.BinaryPath, binaryPath)
		}
		wantArguments := make([]string, 0, 20)
		wantArguments = append(wantArguments,
			"--endpoint", "https://api.sandbox.example.layerv.xyz", "daemon", "run", "--state-dir", filepath.Join(dir, "state"),
			"--runtime-dir", filepath.Dir(controller.IPC.SocketPath), "--job-version", "6/2.4.0", "--share-group-mode", "single",
			"--hub-host", "sandbox-hub.example.layerv.ai", "--hub-port", "443",
			"--hub-server-public-key-b64", testHubKey,
			"--supervision", "native",
			"--client-product-b64=",
		)
		wantArguments = append(wantArguments, daemonJobLogArguments(
			filepath.Join(dir, "logs", "share-daemon.log"), filepath.Join(dir, "logs", "share-daemon.err.log"))...)
		if got := job.Arguments; !slices.Equal(got, wantArguments) {
			t.Fatalf("ProgramArguments = %#v", got)
		}
		if job.Umask != 0o077 {
			t.Fatalf("launchd Umask = %#o, want 0077", job.Umask)
		}
	}
}

func TestJobControllerPersistsCurrentArtifactInsteadOfOldQURLOnPath(t *testing.T) {
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	absoluteBinary := filepath.Join(dir, "candidate", "qurl")
	relativeInvocation := filepath.Join("test-artifacts", "candidate", "qurl")
	oldBinary := filepath.Join(dir, "old-on-path", "qurl")

	for _, test := range []struct {
		name       string
		invocation string
		want       string
	}{
		{name: "absolute artifact", invocation: absoluteBinary, want: absoluteBinary},
		{name: "relative artifact", invocation: relativeInvocation, want: filepath.Join(workingDir, relativeInvocation)},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
			controller := newTestJobController(t, filepath.Join(dir, "state", test.name), filepath.Join(dir, "logs", test.name),
				"2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
			controller.Manager = manager
			controller.InvocationPath = test.invocation
			controller.LookPath = func(name string) (string, error) {
				if name == "qurl" {
					return oldBinary, nil
				}
				t.Fatalf("path-bearing invocation unexpectedly searched PATH for %q", name)
				return "", nil
			}
			controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
				return IPCStatus{}, false, nil
			}
			controller.Reload = func(context.Context) (bool, error) {
				t.Fatal("reload ran without a live daemon")
				return false, nil
			}

			if err := controller.Ensure(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(manager.jobs) != 1 || manager.jobs[0].BinaryPath != test.want {
				t.Fatalf("installed binary = %#v, want current artifact %q", manager.jobs, test.want)
			}
			if manager.jobs[0].BinaryPath == oldBinary {
				t.Fatalf("installed old PATH binary %q", oldBinary)
			}
		})
	}
}

func TestJobControllerResolvesExactBareInvocationName(t *testing.T) {
	dir := t.TempDir()
	currentBinary := filepath.Join(dir, "candidate", "qurl-candidate")
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl-candidate"
	controller.LookPath = func(name string) (string, error) {
		if name != "qurl-candidate" {
			t.Fatalf("looked up %q instead of the current invocation name", name)
		}
		return currentBinary, nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { t.Fatal("unexpected reload"); return false, nil }

	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 1 || manager.jobs[0].BinaryPath != currentBinary {
		t.Fatalf("installed jobs = %#v, want exact invoked command %q", manager.jobs, currentBinary)
	}
}

func TestJobControllerRejectsNonCanonicalInvocationPath(t *testing.T) {
	dir := t.TempDir()
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = " qurl"
	controller.LookPath = func(string) (string, error) {
		t.Fatal("non-canonical invocation searched PATH")
		return "", nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { t.Fatal("unexpected reload"); return false, nil }

	err := controller.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invocation path is empty or non-canonical") {
		t.Fatalf("Ensure error = %v, want non-canonical invocation rejection", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 {
		t.Fatalf("invalid invocation installed jobs: ensure=%d replace=%d", len(manager.jobs), len(manager.replaced))
	}
}

func TestJobControllerCompatibleForegroundOwnerReloadsWithoutNativeManager(t *testing.T) {
	dir := t.TempDir()
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, func() (qurl.HubBootstrap, error) {
		t.Fatal("Hub resolution ran for a compatible live owner")
		return qurl.HubBootstrap{}, nil
	})
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) {
		t.Fatal("qurl path lookup ran for a compatible live owner")
		return "", nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) {
		reloads++
		return true, nil
	}
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 0 || reloads != 1 {
		t.Fatalf("compatible owner manager ensure/replace/status/reload = %d/%d/%d/%d, want 0/0/0/1", len(manager.jobs), len(manager.replaced), manager.statusCalls, reloads)
	}
}

func TestJobControllerInstallsWhenCompatibleOwnerExitsBeforeReload(t *testing.T) {
	dir := t.TempDir()
	binaryPath := filepath.Join(dir, "bin", "qurl")
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return binaryPath, nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) {
		reloads++
		return false, nil
	}
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 1 || len(manager.replaced) != 0 || manager.statusCalls != 1 || reloads != 1 {
		t.Fatalf("exited owner manager ensure/replace/status/reload = %d/%d/%d/%d, want 1/0/1/1", len(manager.jobs), len(manager.replaced), manager.statusCalls, reloads)
	}
}

func TestJobControllerVersionChangeReloadsDefinitionInsteadOfLiveIPC(t *testing.T) {
	dir := t.TempDir()
	binaryPath := filepath.Join(dir, "bin", "qurl")
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return binaryPath, nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 1 || reloads != 0 {
		t.Fatalf("definition loads/replacements/live reloads = %d/%d/%d, want forced versioned replacement", len(manager.jobs), len(manager.replaced), reloads)
	}
	if manager.statusCalls != 1 {
		t.Fatalf("native ownership status calls = %d, want 1", manager.statusCalls)
	}
	if got := manager.replaced[0].Arguments[9]; got != "6/2.5.0" {
		t.Fatalf("job version argument = %q, want 6/2.5.0", got)
	}
}

func TestJobControllerRejectsIncompatibleForegroundOwnerWithoutStartingSecondDaemon(t *testing.T) {
	dir := t.TempDir()
	foreground := connectorservice.ServiceStatus{Installed: false, Running: false}
	manager := &recordingJobManager{status: &foreground}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, func() (qurl.HubBootstrap, error) {
		t.Fatal("Hub resolution ran for an incompatible foreground owner")
		return qurl.HubBootstrap{}, nil
	})
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) {
		t.Fatal("qurl path lookup ran for an incompatible foreground owner")
		return "", nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	controller.Reload = func(context.Context) (bool, error) {
		t.Fatal("reload ran for an incompatible foreground owner")
		return false, nil
	}
	err := controller.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stop the foreground or externally managed daemon") {
		t.Fatalf("Ensure error = %v, want safe incompatible foreground-owner guidance", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 1 {
		t.Fatalf("incompatible foreground manager ensure/replace/status = %d/%d/%d, want 0/0/1", len(manager.jobs), len(manager.replaced), manager.statusCalls)
	}
}

func TestJobControllerDoesNotEvictLoadedJobBeforeIPCInitialization(t *testing.T) {
	dir := t.TempDir()
	binaryPath := filepath.Join(dir, "bin", "qurl")
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return binaryPath, nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { t.Fatal("reload called without IPC"); return false, nil }
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := controller.Ensure(ctx); err == nil || !strings.Contains(err.Error(), "not-yet-ready socket") {
		t.Fatalf("Ensure did not protect an unreachable native owner: %v", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 1 {
		t.Fatalf("native ensure/replace/status = %d/%d/%d, want 0/0/1", len(manager.jobs), len(manager.replaced), manager.statusCalls)
	}
}

func TestJobControllerRejectsSecretBearingOrMalformedDeploymentState(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		resolve  func() (qurl.HubBootstrap, error)
		want     string
	}{
		{name: "empty endpoint", endpoint: "", resolve: testHubResolver, want: "endpoint is empty or non-canonical"},
		{name: "endpoint userinfo", endpoint: "https://user:secret@api.sandbox.example.layerv.xyz", resolve: testHubResolver, want: "must not contain userinfo"},
		{name: "endpoint query", endpoint: "https://api.sandbox.example.layerv.xyz?token=secret", resolve: testHubResolver, want: "must not contain userinfo, query, or fragment"},
		{name: "resolver error", endpoint: "https://api.sandbox.example.layerv.xyz", resolve: func() (qurl.HubBootstrap, error) {
			return qurl.HubBootstrap{}, errors.New("Hub lookup failed")
		}, want: "Hub lookup failed"},
		{name: "untrusted Hub", endpoint: "https://api.sandbox.example.layerv.xyz", resolve: func() (qurl.HubBootstrap, error) {
			return qurl.HubBootstrap{Host: "127.0.0.1", Port: 443, ServerPublicKeyB64: testHubKey}, nil
		}, want: "canonical lowercase DNS name"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
			controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", test.endpoint, GroupModeSingle, test.resolve)
			controller.Manager = manager
			controller.LookPath = func(string) (string, error) {
				t.Fatal("qurl path lookup ran before deployment state validation")
				return "", nil
			}
			probes := 0
			controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
				probes++
				return IPCStatus{}, false, nil
			}
			err := controller.Ensure(context.Background())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Ensure error = %v, want substring %q", err, test.want)
			}
			if len(manager.jobs) != 0 || len(manager.replaced) != 0 {
				t.Fatalf("invalid deployment state installed jobs: ensure=%d replace=%d", len(manager.jobs), len(manager.replaced))
			}
			if probes != 1 {
				t.Fatalf("IPC probes = %d, want 1 before deployment validation", probes)
			}
		})
	}
}

func TestJobVersionFoldsOnlyANonDefaultModeIntoTheDefinition(t *testing.T) {
	// single is the pre-mode string byte for byte, so an unchanged single-mode
	// daemon is still compatible with its job across this change.
	if got, err := JobVersion("2.4.0", GroupModeSingle, ""); err != nil || got != "6/2.4.0" {
		t.Fatalf("single-mode job version = (%q, %v), want 6/2.4.0", got, err)
	}
	if got, err := JobVersion("2.4.0", GroupModePerShare, ""); err != nil || got != "6/2.4.0/per-share" {
		t.Fatalf("per-share job version = (%q, %v), want 6/2.4.0/per-share", got, err)
	}
	if _, err := JobVersion("2.4.0", GroupMode(""), ""); err == nil || !strings.Contains(err.Error(), "invalid share group mode") {
		t.Fatalf("empty mode error = %v, want an invalid-mode rejection", err)
	}
	if _, err := JobVersion("", GroupModeSingle, ""); err == nil {
		t.Fatal("empty binary version was accepted")
	}
}

// TestJobControllerModeChangeReplacesResidentDaemonLikeAVersionChange pins
// that switching the session group mode is a job-definition change: the live
// daemon is not reloaded over IPC, it is replaced with a job that carries the
// new mode explicitly and the mode-bearing job version.
func TestJobControllerModeChangeReplacesResidentDaemonLikeAVersionChange(t *testing.T) {
	dir := t.TempDir()
	binaryPath := filepath.Join(dir, "bin", "qurl")
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModePerShare, testHubResolver)
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return binaryPath, nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		// Same binary, resident in the default mode.
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 1 || reloads != 0 || manager.statusCalls != 1 {
		t.Fatalf("definition loads/replacements/live reloads/status = %d/%d/%d/%d, want a forced replacement", len(manager.jobs), len(manager.replaced), reloads, manager.statusCalls)
	}
	arguments := manager.replaced[0].Arguments
	if got := arguments[9]; got != "6/2.4.0/per-share" {
		t.Fatalf("job version argument = %q, want 6/2.4.0/per-share", got)
	}
	if arguments[10] != "--share-group-mode" || arguments[11] != "per-share" {
		t.Fatalf("job arguments = %#v, want an explicit --share-group-mode per-share", arguments)
	}

	// Switching back is the same definition change in the other direction.
	back := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	back.Manager = manager
	back.InvocationPath = "qurl"
	back.LookPath = func(string) (string, error) { return binaryPath, nil }
	back.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0/per-share"}, true, nil
	}
	back.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := back.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.replaced) != 2 || reloads != 0 {
		t.Fatalf("switching back replaced/reloaded = %d/%d, want 2/0", len(manager.replaced), reloads)
	}
	if got := manager.replaced[1].Arguments; got[9] != "6/2.4.0" || got[10] != "--share-group-mode" || got[11] != "single" {
		t.Fatalf("single-mode job arguments = %#v", got)
	}
}

func TestJobControllerSameModeResidentDaemonReloadsLive(t *testing.T) {
	dir := t.TempDir()
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModePerShare, func() (qurl.HubBootstrap, error) {
		t.Fatal("Hub resolution ran for a compatible live owner")
		return qurl.HubBootstrap{}, nil
	})
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) {
		t.Fatal("qurl path lookup ran for a compatible live owner")
		return "", nil
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0/per-share"}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || reloads != 1 {
		t.Fatalf("same-mode owner ensure/replace/reload = %d/%d/%d, want 0/0/1", len(manager.jobs), len(manager.replaced), reloads)
	}
}

func TestJobControllerRefusesToInstallAnUnknownMode(t *testing.T) {
	dir := t.TempDir()
	manager := &recordingJobManager{}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupMode("both"), testHubResolver)
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) { return filepath.Join(dir, "bin", "qurl"), nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { t.Fatal("unexpected reload"); return false, nil }
	err := controller.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid share group mode") {
		t.Fatalf("Ensure error = %v, want invalid-mode rejection", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 {
		t.Fatalf("unknown mode installed jobs: ensure=%d replace=%d", len(manager.jobs), len(manager.replaced))
	}
}

func newTestJobController(t *testing.T, stateDir, logDir, binaryVersion, endpoint string, mode GroupMode, resolveHub func() (qurl.HubBootstrap, error)) *JobController {
	t.Helper()
	controller, err := NewJobController(stateDir, logDir, binaryVersion, endpoint, mode, connectorstate.RuntimeSupervisionNative, resolveHub, nil)
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

func TestJobControllerCarriesTheResolvedRuntimeDir(t *testing.T) {
	base := shortTempRoot(t)
	stateDir, runtimeDir := filepath.Join(base, "state"), filepath.Join(base, "rt")
	controller, err := NewJobController(stateDir, filepath.Join(base, "logs"), "2.4.0", "https://api.example.test",
		GroupModeSingle, connectorstate.RuntimeSupervisionNative, testHubResolver, lookupEnvFrom(map[string]string{RuntimeDirEnv: runtimeDir}))
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeDir
	if runtime.GOOS == "windows" {
		// A named pipe has no path bound, so Windows ignores RuntimeDirEnv.
		want = stateDir
	}
	if controller.RuntimeDir != want || controller.IPC.SocketPath != filepath.Join(want, SocketFile) {
		t.Fatalf("runtime dir %q socket %q, want %q and %q", controller.RuntimeDir, controller.IPC.SocketPath, want, filepath.Join(want, SocketFile))
	}
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{}}
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return filepath.Join(base, "bin", "qurl"), nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 1 {
		t.Fatalf("installed jobs = %d, want 1", len(manager.jobs))
	}
	arguments := manager.jobs[0].Arguments
	index := slices.Index(arguments, "--runtime-dir")
	if index < 0 || index+1 >= len(arguments) || arguments[index+1] != want {
		t.Fatalf("job arguments = %#v, want an explicit --runtime-dir %q", arguments, want)
	}

	_, err = NewJobController(stateDir, filepath.Join(base, "logs"), "2.4.0", "https://api.example.test",
		GroupModeSingle, connectorstate.RuntimeSupervisionNative, testHubResolver, lookupEnvFrom(map[string]string{RuntimeDirEnv: "relative"}))
	if runtime.GOOS == "windows" {
		// The pipe address discards the runtime directory, so an unusable value
		// left in the environment has no effect there rather than failing every
		// command about a setting that does nothing.
		if err != nil {
			t.Fatalf("relative runtime dir = %v, want it ignored on Windows", err)
		}
	} else if err == nil {
		t.Fatal("relative runtime dir built a job controller")
	}
}

// externalTestController is a JobController in external supervision whose
// native job manager, Hub resolver, and PATH lookup all fail the test if they
// are touched: an external daemon is its supervisor's process, never the
// CLI's.
func externalTestController(t *testing.T, manager *recordingJobManager) *JobController {
	t.Helper()
	dir := t.TempDir()
	controller, err := NewJobController(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.example.com",
		GroupModeSingle, connectorstate.RuntimeSupervisionExternal, func() (qurl.HubBootstrap, error) {
			t.Fatal("Hub resolution ran under external supervision")
			return qurl.HubBootstrap{}, nil
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) {
		t.Fatal("qurl path lookup ran under external supervision")
		return "", nil
	}
	return controller
}

func TestEnsureExternalReloadsMatchedDaemon(t *testing.T) {
	manager := &recordingJobManager{statusErr: errors.New("native job manager consulted under external supervision")}
	controller := externalTestController(t, manager)
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.5.0", Pid: 4242}, true, nil
	}
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 0 || reloads != 1 {
		t.Fatalf("external matched daemon ensure/replace/status/reload = %d/%d/%d/%d, want 0/0/0/1", len(manager.jobs), len(manager.replaced), manager.statusCalls, reloads)
	}
}

func TestEnsureExternalNotRunningFailsWithoutInstall(t *testing.T) {
	manager := &recordingJobManager{statusErr: errors.New("native job manager consulted under external supervision")}
	controller := externalTestController(t, manager)
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) {
		t.Fatal("reload ran without a live daemon")
		return false, nil
	}
	err := controller.Ensure(context.Background())
	if !errors.Is(err, ErrExternalDaemonNotRunning) {
		t.Fatalf("Ensure error = %v, want ErrExternalDaemonNotRunning", err)
	}
	if !strings.Contains(err.Error(), "qurl daemon run --supervision external") {
		t.Fatalf("Ensure error = %v, want the supervisor's start command", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 0 {
		t.Fatalf("external absent daemon ensure/replace/status = %d/%d/%d, want 0/0/0", len(manager.jobs), len(manager.replaced), manager.statusCalls)
	}
}

// TestEnsureExternalCompatibleOwnerExitingBeforeReloadIsNotRunning pins the
// race the native path resolves by installing: under external supervision the
// same race is reported, never repaired.
func TestEnsureExternalCompatibleOwnerExitingBeforeReloadIsNotRunning(t *testing.T) {
	manager := &recordingJobManager{}
	controller := externalTestController(t, manager)
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.5.0"}, true, nil
	}
	controller.Reload = func(context.Context) (bool, error) { return false, nil }
	if err := controller.Ensure(context.Background()); !errors.Is(err, ErrExternalDaemonNotRunning) {
		t.Fatalf("Ensure error = %v, want ErrExternalDaemonNotRunning", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 0 {
		t.Fatalf("exited external owner ensure/replace/status = %d/%d/%d, want 0/0/0", len(manager.jobs), len(manager.replaced), manager.statusCalls)
	}
}

func TestEnsureExternalMismatchedDaemonIsReportedNotReplaced(t *testing.T) {
	manager := &recordingJobManager{statusErr: errors.New("native job manager consulted under external supervision")}
	controller := externalTestController(t, manager)
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
		return IPCStatus{JobVersion: "6/2.4.0"}, true, nil
	}
	controller.Reload = func(context.Context) (bool, error) {
		t.Fatal("reload ran for a daemon on another job definition")
		return false, nil
	}
	err := controller.Ensure(context.Background())
	if err == nil || errors.Is(err, ErrExternalDaemonNotRunning) || !strings.Contains(err.Error(), "restart the externally supervised daemon") {
		t.Fatalf("Ensure error = %v, want a definition mismatch that names the supervisor's restart", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 || manager.statusCalls != 0 {
		t.Fatalf("mismatched external daemon ensure/replace/status = %d/%d/%d, want 0/0/0", len(manager.jobs), len(manager.replaced), manager.statusCalls)
	}
}

func TestJobControllerRefusesAnUnknownSupervision(t *testing.T) {
	dir := t.TempDir()
	manager := &recordingJobManager{}
	controller, err := NewJobController(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.example.com", GroupModeSingle, connectorstate.RuntimeSupervision(""), testHubResolver, nil)
	if err != nil {
		t.Fatal(err)
	}
	controller.Manager = manager
	controller.LookPath = func(string) (string, error) { return filepath.Join(dir, "bin", "qurl"), nil }
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{}, false, nil }
	controller.Reload = func(context.Context) (bool, error) { t.Fatal("unexpected reload"); return false, nil }
	err = controller.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid daemon supervision") {
		t.Fatalf("Ensure error = %v, want invalid-supervision rejection", err)
	}
	if len(manager.jobs) != 0 || len(manager.replaced) != 0 {
		t.Fatalf("unknown supervision installed jobs: ensure=%d replace=%d", len(manager.jobs), len(manager.replaced))
	}
}

func TestJobControllerIncompatibleStatusRequiresNativeOwnership(t *testing.T) {
	for _, tc := range []struct {
		name        string
		supervision connectorstate.RuntimeSupervision
		managed     bool
	}{
		{"native owner", connectorstate.RuntimeSupervisionNative, true},
		{"foreground owner", connectorstate.RuntimeSupervisionNative, false},
		{"external owner", connectorstate.RuntimeSupervisionExternal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manager := &recordingJobManager{status: &connectorservice.ServiceStatus{Installed: tc.managed, Running: tc.managed}}
			controller, err := NewJobController(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.5.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, tc.supervision, testHubResolver, nil)
			if err != nil {
				t.Fatal(err)
			}
			controller.Manager = manager
			controller.InvocationPath = "qurl"
			controller.LookPath = func(string) (string, error) { return filepath.Join(dir, "qurl"), nil }
			controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) {
				return IPCStatus{}, true, errIPCStatusIncompatible
			}
			controller.Reload = func(context.Context) (bool, error) { t.Fatal("incompatible owner reloaded"); return false, nil }
			err = controller.Ensure(context.Background())
			wantReplace := tc.managed && tc.supervision == connectorstate.RuntimeSupervisionNative
			if (err == nil) != wantReplace || (len(manager.replaced) == 1) != wantReplace || len(manager.jobs) != 0 {
				t.Fatalf("Ensure error=%v replacements=%d installs=%d, want replace=%t", err, len(manager.replaced), len(manager.jobs), wantReplace)
			}
			if !wantReplace && !errors.Is(err, errIPCStatusIncompatible) {
				t.Fatalf("Ensure error = %v, want the incompatible status cause", err)
			}
			if tc.supervision == connectorstate.RuntimeSupervisionExternal && manager.statusCalls != 0 {
				t.Fatal("external supervision queried native ownership")
			}
		})
	}
}

func TestJobControllerRejectsPermissiveRuntimeDirWithoutChangingIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows named pipes have no socket directory")
	}
	base := shortTempRoot(t)
	stateDir, runtimeDir := filepath.Join(base, "state"), filepath.Join(base, "rt")
	if err := os.Mkdir(runtimeDir, 0o755); err != nil { // #nosec G301 -- the point of the test is a permissive pre-existing directory.
		t.Fatal(err)
	}
	if err := os.Chmod(runtimeDir, 0o755); err != nil { // #nosec G302 -- pin the mode despite umask.
		t.Fatal(err)
	}
	controller, err := NewJobController(stateDir, filepath.Join(base, "logs"), "2.4.0", "https://api.example.test",
		GroupModeSingle, connectorstate.RuntimeSupervisionNative, testHubResolver,
		lookupEnvFrom(map[string]string{RuntimeDirEnv: runtimeDir}))
	if err != nil {
		t.Fatal(err)
	}
	manager := &recordingJobManager{}
	controller.Manager = manager
	controller.InvocationPath = "qurl"
	controller.LookPath = func(string) (string, error) { return filepath.Join(base, "bin", "qurl"), nil }
	// The production probe, so the parent-directory check actually runs.
	controller.ProbeStatus = controller.IPC.Status
	controller.Reload = controller.IPC.ReloadIfRunning
	if err := controller.Ensure(context.Background()); err == nil {
		t.Fatal("Ensure accepted a shared 0755 runtime directory")
	}
	info, err := os.Lstat(runtimeDir)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("runtime dir mode = %v err=%v, want unchanged 0755", info.Mode().Perm(), err)
	}
	if len(manager.jobs) != 0 {
		t.Fatalf("installed jobs = %d, want none", len(manager.jobs))
	}
}

// TestSessionGroupsDocMatchesTheJobProtocolVersion ties the prose to the
// constant. docs/session-groups.md spells out the job-version string, and it
// has already drifted twice behind daemonJobProtocolVersion; a doc that
// states a wire format has to fail when that format moves.
func TestSessionGroupsDocMatchesTheJobProtocolVersion(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "..", "docs", "session-groups.md")
	doc, err := os.ReadFile(path) // #nosec G304 -- a fixed in-repo documentation path.
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/<version>", "/<version>/per-share"} {
		want := "`" + daemonJobProtocolVersion + suffix + "`"
		if !strings.Contains(string(doc), want) {
			t.Fatalf("%s does not state the current job version %s", path, want)
		}
	}
	for _, token := range strings.Split(string(doc), "`") {
		if strings.Contains(token, "/<version>") && token != daemonJobProtocolVersion+"/<version>" && token != daemonJobProtocolVersion+"/<version>/per-share" {
			t.Fatalf("%s states an unexpected job version %s", path, token)
		}
	}
}

// TestMatchJobVersionDecisionTable pins which started jobs a binary may run.
// Only a job that differs in the binary-version part runs under another
// release: a package upgrade replaces the binary and leaves the job behind.
// The protocol part and the mode part stay refusals, because those decide what
// the job's arguments mean.
func TestMatchJobVersionDecisionTable(t *testing.T) {
	proto := daemonJobProtocolVersion
	for _, tc := range []struct {
		name, job, binary string
		mode              GroupMode
		want              JobVersionMatch
	}{
		{"same job", proto + "/3.4.1", "3.4.1", GroupModeSingle, JobVersionCurrent},
		{"same job per-share", proto + "/3.4.1/per-share", "3.4.1", GroupModePerShare, JobVersionCurrent},
		{"older binary wrote the job", proto + "/3.2.0", "3.4.1", GroupModeSingle, JobVersionStaleBinary},
		{"newer binary wrote the job", proto + "/3.5.0", "3.4.1", GroupModeSingle, JobVersionStaleBinary},
		{"older binary wrote the per-share job", proto + "/3.2.0/per-share", "3.4.1", GroupModePerShare, JobVersionStaleBinary},
		{"previous readable protocol", "5/3.4.1", "3.4.1", GroupModeSingle, JobVersionStaleBinary},
		{"previous readable mode", "5/3.4.1/per-share", "3.4.1", GroupModePerShare, JobVersionStaleBinary},
		{"previous wrong mode", "5/3.4.1/per-share", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"previous unknown argument shape", "5/3.4.1/client/host/1", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"another protocol", "4/3.4.1", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"another protocol and binary", "4/3.2.0", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"protocol with the same prefix", proto + "0/3.4.1", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"per-share job, single daemon", proto + "/3.4.1/per-share", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"stale per-share job, single daemon", proto + "/3.2.0/per-share", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"single job, per-share daemon", proto + "/3.4.1", "3.4.1", GroupModePerShare, JobVersionIncompatible},
		{"stale single job, per-share daemon", proto + "/3.2.0", "3.4.1", GroupModePerShare, JobVersionIncompatible},
		{"unknown trailing part", proto + "/3.2.0/other/per-share", "3.4.1", GroupModePerShare, JobVersionIncompatible},
		{"no binary version", proto + "/", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"no binary version per-share", proto + "//per-share", "3.4.1", GroupModePerShare, JobVersionIncompatible},
		{"padded binary version", proto + "/ 3.2.0", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"no protocol", "3.2.0", "3.4.1", GroupModeSingle, JobVersionIncompatible},
		{"empty", "", "3.4.1", GroupModeSingle, JobVersionIncompatible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, expected, err := MatchJobVersion(tc.job, tc.binary, tc.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			want, err := JobVersion(tc.binary, tc.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want || expected != want {
				t.Fatalf("MatchJobVersion(%q) = %d, %q; want %d, %q", tc.job, got, expected, tc.want, want)
			}
		})
	}
	if _, _, err := MatchJobVersion(proto+"/3.4.1", "3.4.1", "", ""); err == nil {
		t.Fatal("an unresolved group mode matched a job")
	}
	if _, _, err := MatchJobVersion(proto+"/3.4.1", " ", GroupModeSingle, ""); err == nil {
		t.Fatal("an empty binary version matched a job")
	}
}

// TestJobArgumentsAreTiedToTheJobProtocolVersion pins the argument names the
// job passes for the current protocol version. A binary runs a job another
// release installed when the protocol matches, so a release that adds, removes
// or renames an argument without a new protocol version would hand its job to
// a binary that reads it differently, or that fails on an unknown flag before
// its job version is read. The order is pinned too: --job-version comes
// before anything a later protocol may add. Change this list only together
// with daemonJobProtocolVersion. The test sees names only; a changed meaning
// of an argument's value needs a new protocol version just the same.
func TestJobArgumentsAreTiedToTheJobProtocolVersion(t *testing.T) {
	const pinnedProtocol = "6"
	pinned := []string{
		"--endpoint", "daemon", "run", "--state-dir", "--runtime-dir", "--job-version", "--share-group-mode",
		"--hub-host", "--hub-port", "--hub-server-public-key-b64", "--supervision", "--client-product-b64",
	}
	dir := t.TempDir()
	if len(daemonJobLogArguments("out", "err")) != 0 {
		pinned = append(pinned, "--job-stdout-log", "--job-stderr-log")
	}
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "2.4.0", "https://api.sandbox.example.layerv.xyz", GroupModeSingle, testHubResolver)
	controller.InvocationPath = filepath.Join(dir, "bin", "qurl")
	hub, err := testHubResolver()
	if err != nil {
		t.Fatal(err)
	}
	job, err := controller.jobDefinition(hub, pinnedProtocol+"/2.4.0")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, argument := range job.Arguments {
		if strings.HasPrefix(argument, "--") || argument == "daemon" || argument == "run" {
			name, _, _ := strings.Cut(argument, "=")
			names = append(names, name)
		}
	}
	if daemonJobProtocolVersion != pinnedProtocol || !slices.Equal(names, pinned) {
		t.Fatalf("job protocol %q passes %q; protocol %q is pinned to %q: a changed argument list needs a new protocol version, then update this test",
			daemonJobProtocolVersion, names, pinnedProtocol, pinned)
	}
}

func TestJobVersionPinsClientProduct(t *testing.T) {
	for _, mode := range []GroupMode{GroupModeSingle, GroupModePerShare} {
		for _, product := range []string{"", "host-app/1.2.3", "host&app/1.2", "host%h$HOME/1"} {
			version, err := JobVersion("3.4.1", mode, product)
			if err != nil {
				t.Fatal(err)
			}
			match, _, err := MatchJobVersion(version, "3.4.2", mode, product)
			if err != nil || match != JobVersionStaleBinary {
				t.Fatalf("matching product across upgrade = %v, %v", match, err)
			}
			match, _, err = MatchJobVersion(version, "3.4.1", mode, "other/1")
			if err != nil || match != JobVersionIncompatible {
				t.Fatalf("changed product = %v, %v", match, err)
			}
		}
	}
	for _, product := range []string{"secret value", "qurl-cli/1", "host/1\nEnvironment=SECRET", strings.Repeat("a", 65) + "/1"} {
		if _, err := JobVersion("3.4.1", GroupModeSingle, product); err == nil {
			t.Fatal("invalid product admitted")
		}
	}
}

func TestManagedDaemonReplacedWhenClientProductChangesOrClears(t *testing.T) {
	for _, product := range []string{"host-app/2", ""} {
		t.Run(product, func(t *testing.T) {
			dir := t.TempDir()
			manager := &recordingJobManager{status: &connectorservice.ServiceStatus{Installed: true, Running: true}}
			controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "3.4.1", "https://api.example.test", GroupModeSingle, testHubResolver)
			controller.ClientProduct = product
			controller.ClientProductExplicit = true
			controller.Manager = manager
			controller.InvocationPath = filepath.Join(dir, "bin", "qurl")
			previous, err := JobVersion("3.4.1", GroupModeSingle, "host-app/1")
			if err != nil {
				t.Fatal(err)
			}
			controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{JobVersion: previous}, true, nil }
			controller.Reload = func(context.Context) (bool, error) {
				t.Fatal("changed attribution must replace, not reload")
				return false, nil
			}
			if err := controller.Ensure(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(manager.replaced) != 1 {
				t.Fatalf("replaced jobs = %d", len(manager.replaced))
			}
			job := manager.replaced[0]
			if !slices.Contains(job.Arguments, "--client-product-b64="+base64.RawURLEncoding.EncodeToString([]byte(product))) {
				t.Fatalf("job arguments = %q", job.Arguments)
			}
			rendered, err := connectorservice.RenderLaunchdUserJob(job)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(rendered, "<string>--client-product-b64="+base64.RawURLEncoding.EncodeToString([]byte(product))+"</string>") {
				t.Fatal("rendered job dropped product argument")
			}
		})
	}
}

func TestExternalDaemonAttributionBelongsToItsSupervisor(t *testing.T) {
	for _, tc := range []struct{ incoming, installed string }{{"", "host-app/1"}, {"terminal/2", "host-app/1"}, {"terminal/2", ""}} {
		product := tc.incoming
		dir := t.TempDir()
		controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "3.4.1", "https://api.example.test", GroupModeSingle, testHubResolver)
		manager := &recordingJobManager{}
		controller.Manager = manager
		controller.ClientProduct = product
		controller.ClientProductExplicit = true
		controller.Supervision = connectorstate.RuntimeSupervisionExternal
		installed, err := JobVersion("3.4.1", GroupModeSingle, tc.installed)
		if err != nil {
			t.Fatal(err)
		}
		controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{JobVersion: installed}, true, nil }
		reloads := 0
		controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
		if err := controller.Ensure(context.Background()); err != nil {
			t.Fatal(err)
		}
		if reloads != 1 || manager.statusCalls != 0 || len(manager.jobs) != 0 || len(manager.replaced) != 0 {
			t.Fatal("external attribution must only reload its supervisor's daemon")
		}
		controller.BinaryVersion = "3.4.2"
		if err := controller.Ensure(context.Background()); err == nil {
			t.Fatal("attribution exemption bypassed the binary contract")
		}
	}
}

func TestNativeDaemonPreservesUnspecifiedAttributionAcrossUpgrade(t *testing.T) {
	dir := t.TempDir()
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "3.4.1", "https://api.example.test", GroupModeSingle, testHubResolver)
	manager := &recordingJobManager{status: &connectorservice.ServiceStatus{Installed: true, Running: true}}
	controller.Manager = manager
	controller.InvocationPath = filepath.Join(dir, "bin", "qurl")
	installed, err := JobVersion("3.4.1", GroupModeSingle, "host-app/1")
	if err != nil {
		t.Fatal(err)
	}
	controller.ProbeStatus = func(context.Context) (IPCStatus, bool, error) { return IPCStatus{JobVersion: installed}, true, nil }
	reloads := 0
	controller.Reload = func(context.Context) (bool, error) { reloads++; return true, nil }
	for _, value := range []string{"", "invalid value"} {
		controller.ClientProduct = value
		if err := controller.Ensure(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if reloads != 2 || manager.statusCalls != 0 {
		t.Fatal("unset/ignored products must not replace the running native daemon")
	}
	controller.BinaryVersion = "3.4.2"
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.replaced) != 1 || !slices.Contains(manager.replaced[0].Arguments, "--client-product-b64=aG9zdC1hcHAvMQ") {
		t.Fatal("binary upgrade lost the installed host product")
	}
	installed = "5/3.4.2"
	controller.ClientProduct = ""
	if err := controller.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(manager.replaced) != 2 || !slices.Contains(manager.replaced[1].Arguments, "--client-product-b64=") {
		t.Fatal("previous protocol did not upgrade to an explicit empty product")
	}
}

func TestJobClientProductEncodingIsSchedulerSafe(t *testing.T) {
	dir := t.TempDir()
	controller := newTestJobController(t, filepath.Join(dir, "state"), filepath.Join(dir, "logs"), "3.4.1", "https://api.example.test", GroupModeSingle, testHubResolver)
	controller.InvocationPath = filepath.Join(dir, "bin", "qurl")
	hub, err := testHubResolver()
	if err != nil {
		t.Fatal(err)
	}
	for _, product := range []string{"", "host/1", "host%PATH%$HOME&^!|/1", strings.Repeat("a", 62) + "/1"} {
		encoded := base64.RawURLEncoding.EncodeToString([]byte(product))
		decoded, err := DecodeClientProduct(encoded)
		if err != nil || decoded != product {
			t.Fatalf("product round trip = %q, %v", decoded, err)
		}
		version, err := JobVersion("3.4.1", GroupModeSingle, product)
		if err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(version, "%$&^!|") {
			t.Fatal("scheduler expansion characters reached job identity")
		}
		job, err := controller.jobDefinition(hub, version)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(job.Arguments, "--client-product-b64="+encoded) {
			t.Fatal("job lost encoded product")
		}
	}
	for _, encoded := range []string{"!", "aG9zdC8x\n", "aG9zdC8x=", base64.RawURLEncoding.EncodeToString([]byte("invalid value")), strings.Repeat("a", 87)} {
		if _, err := DecodeClientProduct(encoded); err == nil {
			t.Fatal("invalid encoded product accepted")
		}
	}
}
