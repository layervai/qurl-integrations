package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	v1 "github.com/fatedier/frp/pkg/config/v1"
	"github.com/spf13/cobra"

	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	"github.com/layervai/qurl-go/crid"
	qurl "github.com/layervai/qurl-go/qurl"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/agent"
	connectordaemon "github.com/layervai/qurl-integrations/apps/cli/internal/connector/daemon"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/hub"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

var openShareNativeRuntime = connectorshare.OpenNativeRuntime

type nativeRegisteredIdentityReader func(context.Context, *connectorshare.NativeRuntime, *qurlapi.Config) (*qurlapi.Identity, error)

const daemonCommandName = "daemon"

func readNativeRegisteredIdentity(ctx context.Context, runtime *connectorshare.NativeRuntime, config *qurlapi.Config) (*qurlapi.Identity, error) {
	store, err := runtime.Handoff()
	if err != nil {
		return nil, err
	}
	client, err := qurlapi.NewRegistered(ctx, config, store)
	if err != nil {
		return nil, err
	}
	return client.Me(ctx)
}

const connectorRefreshModeAuto = "auto"

var errNativeSessionOwnerVerification = errors.New("registered Connector owner verification failed")
var errHeadlessResourceAuthorization = errors.New("headless Connector resource authorization failed")

var resolveConfiguredHeadlessResource = agent.ResolveConfiguredResourceWithResult

var readHeadlessAuthoritativeSharing = func(ctx context.Context, runtime *connectorshare.NativeRuntime, config *qurlapi.Config, id string) (*qurlapi.Sharing, error) {
	store, err := runtime.Handoff()
	if err != nil {
		return nil, err
	}
	client, err := qurlapi.NewRegistered(ctx, config, store)
	if err != nil {
		return nil, err
	}
	return client.Sharing(ctx, id)
}

var buildNativeSessionFactory = func(ctx context.Context, cfg connectorshare.NativeRuntimeConfig, common *v1.ClientCommonConfig, apiConfig *qurlapi.Config, verifyOwner bool, configured *connectorstate.LocalShare) (connectordaemon.GroupFactory, error) {
	if apiConfig == nil {
		return nil, errors.New("qURL daemon registered-client configuration is missing")
	}
	// TODO(upstream-contract): OpenNativeRuntime must not execute session
	// operations. qurl-connector consumes that authority only when
	// NewNativeAdmitter takes the runtime, after this owner check.
	runtime, err := openShareNativeRuntime(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if verifyOwner {
		if err := verifyNativeSessionOwner(ctx, runtime, apiConfig, cfg.SessionOperations.OwnerID, readNativeRegisteredIdentity); err != nil {
			return nil, errors.Join(err, runtime.Close())
		}
	}
	if configured != nil {
		if err := reauthorizeHeadlessResource(ctx, runtime, apiConfig, cfg.StateDir, configured); err != nil {
			return nil, errors.Join(err, runtime.Close())
		}
	}
	admitter, err := connectorshare.NewNativeAdmitter(ctx, runtime)
	if err != nil {
		return nil, errors.Join(err, runtime.Close())
	}
	if common == nil {
		return nil, errors.Join(errors.New("qURL daemon FRP configuration is invalid"), admitter.Close())
	}
	return connectordaemon.NewNativeGroupFactory(admitter, common, apiConfig.Version)
}

func reauthorizeHeadlessResource(ctx context.Context, runtime *connectorshare.NativeRuntime, apiConfig *qurlapi.Config, stateDir string, configured *connectorstate.LocalShare) (retErr error) {
	if runtime == nil || runtime.Binding == nil || configured == nil {
		return fmt.Errorf("%w: runtime binding and configured resource are required", errHeadlessResourceAuthorization)
	}
	// TODO(upstream-contract): qurl-go must permit this second state store while
	// the runtime's independently opened store is live. The interactive publish
	// path in resolveLocalPublishResource relies on the same contract. Closing
	// this handle cannot release the runtime's handle.
	store, err := connectorstate.Open(stateDir)
	if err != nil {
		return fmt.Errorf("open headless Connector resource state: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, store.Close()) }()
	// Exact matching makes it safe to keep the immutable headless config as
	// the serving route after the assigned cell reauthorizes its binding.
	resolved, err := resolveConfiguredHeadlessResource(ctx, runtime.Binding, store, &connectorstate.ConnectorResourceBinding{
		ConnectorID: configured.ConnectorID, ResourceID: configured.ResourceID, CRID: configured.CRID,
		ConnectorRoutingID: configured.ConnectorRoutingID, KnockResourceID: configured.KnockResourceID,
	})
	if err != nil {
		return fmt.Errorf("reauthorize headless Connector resource: %w", err)
	}
	if err := reconcileReauthorizedHeadlessShare(ctx, runtime, apiConfig, stateDir, configured); err != nil {
		return fmt.Errorf("reconcile reauthorized headless share: %w", err)
	}
	foundExisting := false
	if resolved != nil && resolved.FoundExisting != nil {
		foundExisting = *resolved.FoundExisting
	}
	slog.InfoContext(ctx, "headless Connector resource reauthorized", "connector_id", configured.ConnectorID, "found_existing", foundExisting)
	return nil
}

func reconcileReauthorizedHeadlessShare(ctx context.Context, runtime *connectorshare.NativeRuntime, apiConfig *qurlapi.Config, stateDir string, configured *connectorstate.LocalShare) error {
	registry, err := connectorstate.OpenLocalShareRegistry(stateDir)
	if err != nil {
		return err
	}
	existing, err := registry.Get(ctx, configured.ResourceID)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	sameTarget := existing.Target() == configured.Target()
	if !sameTarget {
		return nil
	}
	if existing.ServingEpoch < configured.ServingEpoch {
		return nil
	}
	if existing.DesiredState == configured.DesiredState {
		*configured = *existing
		return nil
	}
	if existing.DesiredState != string(qurlapi.DesiredStateOff) || configured.DesiredState != string(qurlapi.DesiredStateOn) {
		return nil
	}
	sharing, err := readHeadlessAuthoritativeSharing(ctx, runtime, apiConfig, configured.CRID)
	if err != nil {
		return fmt.Errorf("read authoritative sharing state: %w", err)
	}
	if err := validateLocalSharing(existing, sharing); err != nil {
		return err
	}
	if sharing.ServingEpoch < existing.ServingEpoch {
		return fmt.Errorf("qURL sharing state regressed to serving epoch %d below %d", sharing.ServingEpoch, existing.ServingEpoch)
	}
	var updated *connectorstate.LocalShare
	switch {
	case sharing.ServingEpoch == existing.ServingEpoch && sharing.DesiredState == qurlapi.DesiredStateOn:
		updated, err = registry.EnableAtCurrentEpoch(ctx, existing.ResourceID, sharing.ServingEpoch)
	case sharing.ServingEpoch == existing.ServingEpoch:
		updated = existing
	default:
		updated, err = registry.SetDesired(ctx, existing.ResourceID, string(sharing.DesiredState), sharing.ServingEpoch)
	}
	if err != nil {
		return err
	}
	*configured = *updated
	return nil
}

func verifyNativeSessionOwner(ctx context.Context, runtime *connectorshare.NativeRuntime, apiConfig *qurlapi.Config, expectedOwner string, readIdentity nativeRegisteredIdentityReader) error {
	expectedOwner = strings.TrimSpace(expectedOwner)
	if expectedOwner == "" {
		return fmt.Errorf("%w: session-operation owner authority is empty", errNativeSessionOwnerVerification)
	}
	if readIdentity == nil {
		return fmt.Errorf("%w: identity reader is unavailable", errNativeSessionOwnerVerification)
	}
	identity, err := readIdentity(ctx, runtime, apiConfig)
	if err != nil {
		return fmt.Errorf("verify registered Connector owner: %w", err)
	}
	if identity == nil || strings.TrimSpace(identity.OwnerID) == "" {
		return fmt.Errorf("%w: qURL account identity response is empty", errNativeSessionOwnerVerification)
	}
	if identity.OwnerID != expectedOwner {
		return fmt.Errorf("%w: configured owner %q does not match authenticated owner %q", errNativeSessionOwnerVerification, expectedOwner, identity.OwnerID)
	}
	return nil
}

var waitHeadlessNativeRetry = func(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var headlessNativeRetryJitter = func(window time.Duration) time.Duration {
	if window <= 0 {
		return 0
	}
	offset, err := rand.Int(rand.Reader, big.NewInt(int64(window)+1))
	if err != nil {
		// Jitter is load distribution, not a startup requirement. Preserve the
		// full bounded backoff if the host cannot supply randomness.
		return window
	}
	return time.Duration(offset.Int64())
}

// daemonCmd exposes the long-running engine for headless deployments and
// foreground supervision. Ordinary Linux, macOS, and Windows users normally
// let publish/start manage the native per-user background job.
func daemonCmd(opts *globalOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:   daemonCommandName,
		Short: "Run the local sharing daemon",
		Long: `Run the local sharing daemon directly.

On Linux, macOS, and Windows, qurl publish and qurl start normally manage the
per-user daemon for you. Use daemon run for a headless deployment or when
another program owns the process. That program passes --supervision external
here and to every qurl command it runs against the same state directory; those
commands then reload this daemon and never install a background job.`,
		Args: noArgs,
	}
	var stateDir, runtimeDir, jobVersion, headlessConfig, enrollmentTokenFile string
	var hubHost, hubServerPublicKeyB64, clientProduct string
	var hubPort int
	run := &cobra.Command{
		Use:   "run",
		Short: "Run the daemon in the foreground",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireLocalShareSupport(opts.backgroundShareGOOS); err != nil {
				return err
			}

			if cmd.Flags().Changed("client-product-b64") {
				decoded, err := connectordaemon.DecodeClientProduct(clientProduct)
				if err != nil {
					holdDaemonJobFlagError(cmd, opts, err)
					return err
				}
				opts.resolvedClientProduct = decoded
				opts.resolvedClientProductExplicit = true
			}
			jobVersion, err := admitDaemonJobVersion(cmd.Context(), opts, jobVersion)
			if err != nil {
				return err
			}
			hubBootstrap, hasHubOverride, err := exactDaemonHubOverride(hubHost, hubPort, hubServerPublicKeyB64)
			if err != nil {
				return err
			}
			var hubOverride *qurl.HubBootstrap
			if hasHubOverride {
				hubOverride = &hubBootstrap
			}
			// An external supervisor reloads the daemon once it has pushed its
			// runtime-only state; a foreground publish owns its share and
			// reconciles at once.
			deferFirstReconcile := opts.resolvedSupervision == connectorstate.RuntimeSupervisionExternal
			return runShareDaemonWithDeployment(cmd.Context(), opts, stateDir, runtimeDir, jobVersion, headlessConfig, enrollmentTokenFile, hubOverride, deferFirstReconcile)
		},
	}
	run.Flags().StringVar(&opts.tunnelCAFile, "tunnel-ca-file", "", "absolute path to self-hosted tunnel CA certificates (PEM), defaults to system roots for self-hosted servers")
	run.Flags().StringVar(&opts.tunnelServerName, "tunnel-server-name", "", "expected tunnel certificate name (default: admitted host)")
	run.Flags().StringVar(&stateDir, "state-dir", "", "qURL share daemon state directory")
	run.Flags().StringVar(&runtimeDir, "runtime-dir", "", "dedicated per-namespace directory for the qURL share daemon control socket (enforced mode 0700)")
	run.Flags().StringVar(&clientProduct, "client-product-b64", "", "encoded installed job host product")
	run.Flags().StringVar(&jobVersion, "job-version", "", "qURL share daemon job definition version")
	run.Flags().StringVar(&headlessConfig, "headless-config", "", "read-only version 2 YAML for one headless share")
	run.Flags().StringVar(&enrollmentTokenFile, "enrollment-token-file", "", "one-time enrollment credential file for first headless bootstrap")
	// Bound on the shared options so root.go's settings resolution applies the
	// ordinary flag > env > profile > default precedence to it. The cobra default
	// must stay empty: a non-empty default would count as an explicit flag value
	// and win over the environment and profile for every daemon run.
	run.Flags().StringVar(&opts.shareGroupMode, "share-group-mode", "", "session group mode: single (one session for every share) or per-share (default single)")
	// root.go's persistent pre-run hook reads these before settings resolution,
	// so a first-start rejection reaches the native supervisor's durable log.
	run.Flags().String("job-stdout-log", "", "native background-job stdout log")
	run.Flags().String("job-stderr-log", "", "native background-job stderr log")
	run.Flags().StringVar(&hubHost, "hub-host", "", "pinned share-daemon Hub host")
	run.Flags().IntVar(&hubPort, "hub-port", 0, "pinned share-daemon Hub port")
	run.Flags().StringVar(&hubServerPublicKeyB64, "hub-server-public-key-b64", "", "pinned share-daemon Hub server public key")
	run.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		holdDaemonJobFlagError(cmd, opts, err)
		return exitcode.UsageError(err)
	})
	for _, name := range []string{"client-product-b64", "hub-host", "hub-port", "hub-server-public-key-b64", "job-version", "job-stdout-log", "job-stderr-log", "runtime-dir"} {
		_ = run.Flags().MarkHidden(name)
	}
	validateTestCRID := &cobra.Command{
		Use:    "validate-test-resource <crid> <resource-id>",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := requireTestResourceIdentity(args[0], args[1]); err != nil {
				return exitcode.UsageError(err)
			}
			return nil
		},
	}
	cmd.AddCommand(run, validateTestCRID, daemonRetargetLocalCmd(opts))
	return cmd
}

// daemonJobRefusalHold is how long a natively supervised daemon that refuses
// its job stays alive before it exits. Every native manager restarts a failed
// job about ten seconds later, so an immediate exit is a restart loop that
// only another qurl command ends; holding bounds it to one start, and one log
// line, per hold. The hold is finite so a later binary that accepts the job
// still gets its turn without a command.
const daemonJobRefusalHold = time.Hour

var waitDaemonJobRefusal = func(ctx context.Context, hold time.Duration) {
	timer := time.NewTimer(hold)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// daemonJobArguments returns the process arguments. Flag parsing stops at the
// first argument it cannot read, so the job's log paths, which the job passes
// last, are read from here when parsing fails.
var daemonJobArguments = func() []string { return os.Args[1:] }

// daemonJobLogPaths finds the job's log paths in unparsed arguments. It reads
// both spellings pflag accepts and stops at the argument terminator.
func daemonJobLogPaths(arguments []string) (stdoutPath, stderrPath string) {
	return daemonJobArgument(arguments, "--job-stdout-log"), daemonJobArgument(arguments, "--job-stderr-log")
}

func daemonJobArgument(arguments []string, name string) string {
	value := ""
	for index, argument := range arguments {
		if argument == "--" {
			break
		}
		if parsed, ok := strings.CutPrefix(argument, name+"="); ok {
			value = parsed
		} else if argument == name && index+1 < len(arguments) {
			value = arguments[index+1]
		}
	}
	return value
}

// A refused job still reports its namespace so the next command can safely
// replace it. The native hold never opens a session or reconciles resources.
func waitDaemonJobRefusalWithIPC(ctx context.Context, opts *globalOpts, hold time.Duration) {
	arguments := daemonJobArguments()
	// Native definitions always pass state-dir; do not infer a namespace for raw invalid input.
	stateDir := filepath.Clean(daemonJobArgument(arguments, "--state-dir"))
	if !filepath.IsAbs(stateDir) || stateDir == filepath.Dir(stateDir) {
		waitDaemonJobRefusal(ctx, hold)
		return
	}
	socket, err := connectordaemon.SocketPathForDaemon(stateDir, runtimeDirLookup(daemonJobArgument(arguments, "--runtime-dir"), opts.lookupEnv))
	mode, modeErr := connectorstate.ReadRuntimeSupervision(stateDir)
	if err != nil || modeErr != nil || mode != connectorstate.RuntimeSupervisionNative {
		waitDaemonJobRefusal(ctx, hold)
		return
	}
	holdCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		unlock, err := connectorstate.AcquireDaemonLeaseWithin(holdCtx, stateDir, hold)
		if err != nil {
			return
		}
		defer func() {
			if err := unlock(); err != nil {
				slog.WarnContext(ctx, "release refused daemon namespace", "error", err.Error())
			}
		}()
		mode, err := connectorstate.ReadRuntimeSupervision(stateDir)
		if err != nil || mode != connectorstate.RuntimeSupervisionNative {
			return
		}
		if err := connectordaemon.RunRefusedJob(holdCtx, stateDir, socket); err != nil && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "refused daemon ownership status could not be served", "error", err.Error())
		}
	}()
	defer func() { cancel(); <-done }()
	waitDaemonJobRefusal(ctx, hold)
}

// holdDaemonJobFlagError applies the refusal hold to a job whose arguments
// this binary cannot parse: a job from a release with a later argument
// contract, started after a downgrade. Flag parsing fails before the job
// version is compared, and without the hold the manager restarts that start
// every ten seconds too. Only a service-manager job passes --job-version, so a
// mistyped flag on a hand-run daemon still fails at once. Supervision is not
// resolved this early; the job always pins native.
//
// The failure also comes before root.go attaches the job's own log files,
// which is the only durable output a Windows job has. Attach them here first,
// or the refusal and the hour it holds would leave no trace there.
func holdDaemonJobFlagError(cmd *cobra.Command, opts *globalOpts, flagErr error) {
	if !cmd.Flags().Changed("job-version") && daemonJobArgument(daemonJobArguments(), "--job-version") == "" {
		return
	}
	ctx := cmd.Context()
	if stdoutPath, stderrPath := daemonJobLogPaths(daemonJobArguments()); stdoutPath != "" || stderrPath != "" {
		if err := redirectDaemonJobOutput(stdoutPath, stderrPath, opts.streams); err != nil {
			slog.WarnContext(ctx, "share daemon job log files could not be attached", "error", err.Error())
		}
	}
	slog.ErrorContext(ctx, "share daemon job passes arguments this qURL version cannot read; the next qurl start, restart or publish replaces it",
		"error", flagErr.Error(), "retry_in", daemonJobRefusalHold)
	waitDaemonJobRefusalWithIPC(ctx, opts, daemonJobRefusalHold)
}

// admitDaemonJobVersion decides whether this binary may run with the
// arguments of the job that started it, and returns the job version the daemon
// reports over IPC.
//
// A job from another release with the same argument contract and mode runs:
// a package upgrade replaces the binary but not the job, and refusing it would
// keep every desired-on share down until some later command rewrites the job.
// The daemon keeps reporting the job's own version, so that command's ensure
// step still sees a stale definition and replaces it.
//
// A job for another argument contract or mode is still refused, because its
// arguments would start the daemon wrongly. Under native supervision the
// refusal holds before it exits; see daemonJobRefusalHold. The hold ends when
// ctx does: root.go cancels the command context on an interrupt or SIGTERM,
// which is how a service manager stops the job it is replacing.
func admitDaemonJobVersion(ctx context.Context, opts *globalOpts, jobVersion string) (string, error) {
	match, expected, err := connectordaemon.MatchJobVersion(jobVersion, opts.version, opts.resolvedShareGroupMode, opts.resolvedClientProduct)
	if err != nil {
		return "", err
	}
	if jobVersion == "" {
		return expected, nil
	}
	switch match {
	case connectordaemon.JobVersionCurrent:
		return jobVersion, nil
	case connectordaemon.JobVersionStaleBinary:
		slog.WarnContext(ctx, "share daemon job was installed by another qURL version; running it until the next qurl command replaces it",
			"job_version", jobVersion, "binary_job_version", expected)
		return jobVersion, nil
	case connectordaemon.JobVersionIncompatible:
		// Refused below.
	}
	if opts.resolvedSupervision == connectorstate.RuntimeSupervisionNative {
		slog.ErrorContext(ctx, "share daemon job cannot run with this qURL version; the next qurl start, restart or publish replaces it",
			"job_version", jobVersion, "binary_job_version", expected, "retry_in", daemonJobRefusalHold)
		waitDaemonJobRefusalWithIPC(ctx, opts, daemonJobRefusalHold)
	}
	return "", fmt.Errorf("share daemon job version %q does not match binary %q", jobVersion, expected)
}

func requireTestResourceIdentity(cridValue, resourceID string) error {
	if err := requireTestEnvironmentCRID(cridValue); err != nil {
		return err
	}
	der, err := base64.RawURLEncoding.DecodeString(resourceID)
	if err != nil || len(der) == 0 || base64.RawURLEncoding.EncodeToString(der) != resourceID {
		return errors.New("resource identity is not canonical")
	}
	matches, err := crid.KeyMatches(cridValue, der)
	if err != nil || !matches {
		return errors.New("CRID does not commit to the resource identity")
	}
	return nil
}

func requireTestEnvironmentCRID(value string) error {
	parsed, err := crid.Parse(value)
	if err != nil {
		return errors.New("CRID is not canonical")
	}
	if !parsed.Known() || parsed.Environment() != crid.EnvironmentTest {
		return errors.New("CRID is not registered for the test environment")
	}
	return nil
}

func runShareDaemon(ctx context.Context, opts *globalOpts, stateDirOverride, jobVersion string) (retErr error) {
	return runShareDaemonWithBootstrap(ctx, opts, stateDirOverride, jobVersion, "", "")
}

func runShareDaemonWithBootstrap(ctx context.Context, opts *globalOpts, stateDirOverride, jobVersion, headlessConfigPath, enrollmentTokenPath string) (retErr error) {
	return runShareDaemonWithDeployment(ctx, opts, stateDirOverride, "", jobVersion, headlessConfigPath, enrollmentTokenPath, nil, false)
}

// runtimeDirLookup lets an explicit --runtime-dir stand in for
// QURL_CONNECTOR_RUNTIME_DIR. The native job passes the directory the
// installing CLI resolved, so a daemon under launchd or systemd, whose
// environment is not the user's shell, listens exactly where that CLI and
// every later CLI invocation look.
// Errors from the resolved directory name RuntimeDirEnv, which is the setting
// a supervisor configures; --runtime-dir is hidden and machine-supplied, and
// resolveDaemonPaths prefixes the flag for anyone who passed it by hand.
func runtimeDirLookup(runtimeDir string, lookupEnv func(string) (string, bool)) func(string) (string, bool) {
	if strings.TrimSpace(runtimeDir) == "" {
		return lookupEnv
	}
	return func(key string) (string, bool) {
		if key == connectordaemon.RuntimeDirEnv {
			return runtimeDir, true
		}
		if lookupEnv == nil {
			return "", false
		}
		return lookupEnv(key)
	}
}

// resolveDaemonPaths resolves the state directory and the control socket
// before any durable write, so a bad runtime directory fails a start without
// binding an owner or a share.
func resolveDaemonPaths(ctx context.Context, opts *globalOpts, stateDirOverride, runtimeDirOverride string) (stateDir, socketPath string, err error) {
	stateDir, err = opts.resolveShareStateDir(stateDirOverride)
	if err != nil {
		return "", "", err
	}
	// Resolve the socket before the supervision policy can write anything
	// durable: a runtime directory the daemon cannot use leaves a fresh
	// namespace untouched.
	socketPath, err = connectordaemon.SocketPathForDaemon(stateDir, runtimeDirLookup(runtimeDirOverride, opts.lookupEnv))
	if err != nil {
		// Only restate the flag for errors about the runtime directory: a state
		// directory rejection is about --state-dir and must not be relabelled.
		if strings.TrimSpace(runtimeDirOverride) != "" && strings.Contains(err.Error(), connectordaemon.RuntimeDirEnv) {
			return "", "", fmt.Errorf("--runtime-dir: %w", err)
		}
		return "", "", err
	}
	// A pinned runtime directory is user-supplied, so its semantic failures (a
	// symlink, another user's directory, a regular file, an unwritable parent)
	// must also be refused before the policy marker. Skip it when the socket
	// lives in the state directory: securing that is the supervision step's
	// job, and doing it here would create the namespace a refused start must
	// leave absent. A start the policy then refuses can leave an empty 0700
	// runtime directory behind; that is a control-socket location, not durable
	// state, and the next start reuses it.
	if dir := filepath.Dir(socketPath); dir != stateDir {
		if err := connectordaemon.EnsureIPCDir(dir); err != nil {
			return "", "", err
		}
	}
	if err := applyRuntimeSupervision(ctx, opts, stateDir); err != nil {
		return "", "", err
	}
	return stateDir, socketPath, nil
}

func runShareDaemonWithDeployment(ctx context.Context, opts *globalOpts, stateDirOverride, runtimeDirOverride, jobVersion, headlessConfigPath, enrollmentTokenPath string, hubOverride *qurl.HubBootstrap, deferFirstReconcile bool) (retErr error) {
	common, err := connectordaemon.ConfiguredFRPCommon(10, 60, opts.tunnelCAFile, opts.tunnelServerName)
	if err != nil {
		return err
	}
	stateDir, socketPath, unlock, err := lockDaemonPaths(ctx, opts, stateDirOverride, runtimeDirOverride)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, unlock()) }()
	headless, enrollmentCredential, err := loadHeadlessBootstrap(ctx, stateDir, headlessConfigPath, enrollmentTokenPath)
	if err != nil {
		return err
	}

	registry, err := connectorstate.OpenLocalShareRegistry(stateDir)
	if err != nil {
		return err
	}
	ownerID, ownerBound, err := daemonOwner(ctx, registry, headless)
	if err != nil {
		return err
	}
	// The headless YAML is declarative input, not an authority. Authenticate
	// its owner through the registered device before the first durable bind.
	// Once bound, daemonOwner enforces exact continuity without adding a REST
	// dependency to every warm daemon restart.
	verifyOwner := headless != nil && !ownerBound
	sessionOperations, err := opts.resolveSessionConfig(ownerID)
	if err != nil {
		return err
	}
	hubBootstrap, err := daemonHubBootstrap(opts, hubOverride)
	if err != nil {
		return err
	}
	origin, err := agent.ResourceSDKOrigin(opts.resolvedEndpoint)
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("read local hostname: %w", err)
	}
	configured := configuredHeadlessShare(headless)
	openFactory := func(initCtx context.Context) (connectordaemon.GroupFactory, error) {
		return buildNativeSessionFactory(initCtx, connectorshare.NativeRuntimeConfig{
			StateDir: stateDir, AgentID: connectorstate.ConfiguredAgentID(), Hub: hubBootstrap,
			Hostname: hostname, Version: agentRegistrationVersion(opts.version, opts.resolvedClientProduct), ClientBaseURL: origin,
			EnrollmentCredential: enrollmentCredential, RefreshMode: connectorRefreshModeAuto,
			SessionOperations: sessionOperations,
		}, common, opts.apiConfig(origin), verifyOwner, configured)
	}
	var factory connectordaemon.GroupFactory
	var closeFactory func() error
	if headless != nil {
		// Native bootstrap succeeds before the share becomes runnable. This avoids
		// persisting owner or desired-on state after a bad/missing one-time
		// credential.
		factory, err = openHeadlessSessionFactory(ctx, openFactory)
		enrollmentCredential = ""
		if err == nil && !ownerBound {
			err = registry.BindOwner(ctx, headless.OwnerID)
		}
		if err == nil {
			err = registry.Put(ctx, &headless.Shares[0])
		}
		if closer, ok := factory.(interface{ Close() error }); ok {
			closeFactory = closer.Close
		}
	} else {
		var deferred *connectordaemon.DeferredGroupFactory
		deferred, err = connectordaemon.NewDeferredGroupFactory(openFactory)
		factory = deferred
		closeFactory = deferred.Close
	}
	if err != nil {
		if closeFactory != nil {
			return errors.Join(err, closeFactory())
		}
		return err
	}
	defer func() {
		if closeFactory != nil {
			retErr = errors.Join(retErr, closeFactory())
		}
	}()
	manager, err := connectordaemon.NewShareManager(registry, factory, opts.resolvedShareGroupMode, deferFirstReconcile)
	if err != nil {
		return err
	}
	opts.redirectFRPLogs()
	server := &connectordaemon.IPCServer{
		SocketPath: socketPath, StateDir: stateDir,
		Manager: manager, JobVersion: jobVersion,
	}
	return server.Run(ctx)
}

// TODO(upstream-contract): externalDaemonLeaseWait covers ECS's default 30s
// stopTimeout plus drain; a raised stopTimeout (max 120s) needs stop-first deploys.
var externalDaemonLeaseWait = 60 * time.Second

// lockDaemonPaths excludes offline retargeting for the complete daemon lifetime,
// including startup before its IPC listener exists.
func lockDaemonPaths(ctx context.Context, opts *globalOpts, stateDirOverride, runtimeDirOverride string) (stateDir, socketPath string, unlock func() error, err error) {
	stateDir, socketPath, err = resolveDaemonPaths(ctx, opts, stateDirOverride, runtimeDirOverride)
	if err != nil {
		return "", "", nil, err
	}
	// ECS restart policies skip a sidecar that exits before its attempt period,
	// so an external daemon waits out an overlapping task's stop instead of
	// failing fast. The lease stays exclusive either way.
	wait := 100 * time.Millisecond
	if opts.resolvedSupervision == connectorstate.RuntimeSupervisionExternal {
		wait = externalDaemonLeaseWait
	}
	unlock, err = connectorstate.AcquireDaemonLeaseWithin(ctx, stateDir, wait)
	// Only the lease's internal wait means another daemon owns the namespace.
	// Preserve the caller's cancellation/deadline instead of relabelling it.
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		err = connectordaemon.ErrAlreadyRunning
	}
	return stateDir, socketPath, unlock, err
}

// applyRuntimeSupervision commits or verifies the resolved state directory's
// supervision policy: an external start marks the namespace (idempotently,
// refusing a natively managed one) and a native start requires an unmarked
// one, so no daemon serves a namespace under the wrong lifecycle contract.
func applyRuntimeSupervision(ctx context.Context, opts *globalOpts, stateDir string) error {
	if opts.resolvedSupervision == connectorstate.RuntimeSupervisionExternal {
		return connectorstate.EstablishExternalRuntimeMode(ctx, stateDir)
	}
	return connectorstate.RequireRuntimeSupervision(stateDir, opts.resolvedSupervision)
}

func configuredHeadlessShare(headless *connectorstate.HeadlessConfig) *connectorstate.LocalShare {
	if headless == nil {
		return nil
	}
	return &headless.Shares[0]
}

func daemonOwner(ctx context.Context, registry *connectorstate.LocalShareRegistry, headless *connectorstate.HeadlessConfig) (ownerID string, bound bool, err error) {
	if headless != nil {
		ownerID, present, err := registry.OwnerID(ctx)
		if err != nil {
			return "", false, err
		}
		if present && ownerID != headless.OwnerID {
			return "", false, errors.New("headless share config belongs to a different durable account owner; use a dedicated state volume")
		}
		if err := validateHeadlessRegistryOwnership(ctx, registry, &headless.Shares[0]); err != nil {
			return "", false, err
		}
		return headless.OwnerID, present, nil
	}
	ownerID, present, err := registry.OwnerID(ctx)
	if err != nil {
		return "", false, err
	}
	if !present {
		return "", false, errors.New("qURL share daemon has no durable account owner; run `qurl login` and publish a local app first, or use --headless-config with --enrollment-token-file")
	}
	return ownerID, true, nil
}

func daemonHubBootstrap(opts *globalOpts, override *qurl.HubBootstrap) (qurl.HubBootstrap, error) {
	if override != nil {
		return *override, nil
	}
	return opts.resolveHubBootstrap()
}

func exactDaemonHubOverride(host string, port int, serverPublicKeyB64 string) (qurl.HubBootstrap, bool, error) {
	present := 0
	if host != "" {
		present++
	}
	if port != 0 {
		present++
	}
	if serverPublicKeyB64 != "" {
		present++
	}
	if present == 0 {
		return qurl.HubBootstrap{}, false, nil
	}
	if present != 3 {
		return qurl.HubBootstrap{}, false, errors.New("share daemon Hub host, port, and server public key must be set together")
	}
	bootstrap := qurl.HubBootstrap{Host: host, Port: port, ServerPublicKeyB64: serverPublicKeyB64}
	if err := hub.ValidateBootstrap(bootstrap); err != nil {
		return qurl.HubBootstrap{}, false, err
	}
	return bootstrap, true, nil
}

func validateHeadlessRegistryOwnership(ctx context.Context, registry *connectorstate.LocalShareRegistry, configured *connectorstate.LocalShare) error {
	if registry == nil || configured == nil {
		return errors.New("headless share registry ownership is incomplete")
	}
	shares, err := registry.List(ctx)
	if err != nil {
		return fmt.Errorf("inspect existing headless share registry: %w", err)
	}
	if len(shares) == 0 {
		return nil
	}
	if len(shares) != 1 {
		return fmt.Errorf("headless share config owns exactly one resource but the state directory contains %d resources; use a dedicated state volume", len(shares))
	}
	existing := shares[0]
	if existing.ResourceID != configured.ResourceID || existing.CRID != configured.CRID ||
		existing.ConnectorID != configured.ConnectorID ||
		existing.ConnectorRoutingID != configured.ConnectorRoutingID ||
		existing.KnockResourceID != configured.KnockResourceID {
		return errors.New("headless share config does not own the resource already stored in this state directory; use a dedicated state volume")
	}
	return nil
}

func openHeadlessSessionFactory(ctx context.Context, open func(context.Context) (connectordaemon.GroupFactory, error)) (connectordaemon.GroupFactory, error) {
	if open == nil {
		return nil, errors.New("headless native session factory opener is nil")
	}
	for attempt := 1; ; attempt++ {
		factory, err := open(ctx)
		if err == nil {
			if factory == nil {
				return nil, errors.New("headless native session factory opener returned nil")
			}
			return factory, nil
		}
		if ctx.Err() != nil {
			return nil, errors.Join(err, ctx.Err())
		}
		if isPermanentHeadlessNativeOpenError(err) {
			return nil, err
		}
		delay := headlessNativeRetryDelay(attempt)
		slog.WarnContext(ctx, "headless share daemon bootstrap failed; retrying",
			"attempt", attempt, "retry_in", delay, "error", qurlapi.Redact(err.Error()))
		if err := waitHeadlessNativeRetry(ctx, delay); err != nil {
			return nil, err
		}
	}
}

func isPermanentHeadlessNativeOpenError(err error) bool {
	return errors.Is(err, errNativeSessionOwnerVerification) ||
		errors.Is(err, errHeadlessResourceAuthorization) ||
		agent.IsPermanentResourceResolveError(err) ||
		connectorshare.IsPermanentNativeOpenError(err)
}

func headlessNativeRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base := 250 * time.Millisecond
	for step := 1; step < attempt && base < 30*time.Second; step++ {
		base *= 2
	}
	if base > 30*time.Second {
		base = 30 * time.Second
	}
	// Equal jitter preserves half of the exponential backoff and randomizes the
	// other half. This prevents synchronized headless fleets from retrying the
	// assigned cell on the same fixed schedule.
	half := base / 2
	return half + headlessNativeRetryJitter(half)
}

func loadHeadlessBootstrap(ctx context.Context, stateDir, configPath, tokenPath string) (*connectorstate.HeadlessConfig, string, error) {
	if configPath == "" {
		if tokenPath != "" {
			return nil, "", errors.New("--enrollment-token-file requires --headless-config")
		}
		return nil, "", nil
	}
	config, err := connectorstate.LoadHeadlessConfig(configPath)
	if err != nil {
		return nil, "", err
	}
	stateStore, err := connectorstate.Open(stateDir)
	if err != nil {
		return nil, "", fmt.Errorf("inspect native agent state before headless bootstrap: %w", err)
	}
	defer func() { _ = stateStore.Close() }()
	sdkStore, err := stateStore.Handoff()
	if err != nil {
		return nil, "", fmt.Errorf("inspect native agent state before headless bootstrap: %w", err)
	}
	state, stateErr := sdkStore.LoadAgentState(ctx)
	switch {
	case stateErr == nil:
		if state != nil && state.RegisteredAt != nil && strings.TrimSpace(state.DeviceAPIKey) != "" {
			// A complete warm identity uses only its device keypair and device
			// credential. The one-time enrollment token is not reopened.
			return config, "", nil
		}
		if tokenPath == "" {
			return nil, "", errors.New("--enrollment-token-file is required to resume an incomplete headless bootstrap")
		}
		credential, err := connectorstate.ReadEnrollmentCredential(tokenPath)
		if err != nil {
			return nil, "", err
		}
		return config, credential, nil
	case errors.Is(stateErr, qurl.ErrAgentStateNotFound):
		if tokenPath == "" {
			return nil, "", errors.New("--enrollment-token-file is required for first headless bootstrap")
		}
		credential, err := connectorstate.ReadEnrollmentCredential(tokenPath)
		if err != nil {
			return nil, "", err
		}
		return config, credential, nil
	default:
		return nil, "", fmt.Errorf("inspect native agent state before headless bootstrap: %w", stateErr)
	}
}
