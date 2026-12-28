package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	qurl "github.com/layervai/qurl-go/qurl"
	"github.com/spf13/cobra"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	connectordaemon "github.com/layervai/qurl-integrations/apps/cli/internal/connector/daemon"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
	"github.com/layervai/qurl-integrations/apps/cli/internal/output"
)

type localShareRegistry interface {
	BindOwner(context.Context, string) error
	OwnerID(context.Context) (string, bool, error)
	Get(context.Context, string) (*connectorstate.LocalShare, error)
	ValidateTarget(context.Context, string, *connectorstate.LocalTarget) error
	Put(context.Context, *connectorstate.LocalShare) error
	SetDesired(context.Context, string, string, uint64) (*connectorstate.LocalShare, error)
	Retarget(context.Context, string, *connectorstate.LocalTarget, uint64) (*connectorstate.LocalShare, error)
	DisableAtCurrentEpoch(context.Context, string, uint64) (*connectorstate.LocalShare, error)
	Delete(context.Context, string) error
}

const connectorResourceType = "tunnel"

const (
	shareActionStart   = "start"
	shareActionRestart = "restart"

	sharingDiagnosticSettleLimit = 500 * time.Millisecond
	sharingDiagnosticSettlePoll  = 25 * time.Millisecond
	sharingPollRequestLimit      = 3 * time.Second
)

type shareDaemonController interface {
	Ensure(context.Context) error
	ReloadIfRunning(context.Context) (bool, error)
}

var errLocalSharingIdentityMismatch = errors.New("qURL sharing response identity does not match local share")

func shareStartCmd(opts *globalOpts) *cobra.Command {
	return &cobra.Command{
		Use: "start <CRID>", Short: "Start sharing a local app", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeShareState(cmd.Context(), opts, args[0], shareActionStart, nil)
		},
	}
}

func shareStopCmd(opts *globalOpts) *cobra.Command {
	return &cobra.Command{
		Use: "stop <CRID>", Short: "Stop sharing a local app", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeShareState(cmd.Context(), opts, args[0], "stop", nil)
		},
	}
}

func shareRestartCmd(opts *globalOpts) *cobra.Command {
	var trust originFlags
	var target string
	cmd := &cobra.Command{
		Use: "restart <CRID>", Short: "Restart sharing a local app", Args: exactArgs(1),
		Long: `Restart sharing a local app.

Rotates the share on a fresh serving epoch so no stale session keeps serving
it. With --target the share also moves to a different local origin on this
machine; the CRID and Connector identity stay the same, so every link already
handed out keeps working — and now resolves to whatever serves the new
origin.`,
		Example: "  qurl restart lv1_...\n  qurl restart lv1_... --target http://127.0.0.1:4000",
		RunE: func(cmd *cobra.Command, args []string) error {
			var destination *publishTarget
			if cmd.Flags().Changed("target") {
				var err error
				if destination, err = restartTarget(target); err != nil {
					return err
				}
			}
			if err := trust.apply(cmd, destination); err != nil {
				return err
			}
			return changeShareState(cmd.Context(), opts, args[0], shareActionRestart, destination)
		},
	}
	trust.bind(cmd)
	cmd.Flags().StringVar(&target, "target", "", "move the share to a loopback HTTP, HTTPS or platform-specific private origin")
	return cmd
}

// restartTarget validates a restart --target with the local publish rules
// before the command touches local state or the network. A share's target is
// what the daemon proxies to on this machine, so only a local origin can
// be a destination.
func restartTarget(raw string) (*publishTarget, error) {
	target, err := classifyPublishTarget(raw)
	if err != nil {
		return nil, err
	}
	if target.kind != publishTargetLocal {
		return nil, invalidPublishTarget(errors.New("a local share requires a loopback HTTP or platform-specific private origin"))
	}
	return target, nil
}

func shareStatusCmd(opts *globalOpts) *cobra.Command {
	return shareReadStateCmd(opts, "status <CRID>", "Show resource or local sharing state", false)
}

func shareInspectCmd(opts *globalOpts) *cobra.Command {
	return shareReadStateCmd(opts, "inspect <CRID>", "Inspect resource or local sharing state", true)
}

func shareReadStateCmd(opts *globalOpts, use, short string, inspect bool) *cobra.Command {
	long := `Show the current state of a published resource.

For a remote URL, this command reports the resource type, target, and active or
revoked state. For a local app, it reports durable desired state separately from
the platform's observed Connector state and serving epoch.

Both views show the publisher that people who request a link are shown, and
when the resource was created. A publisher name is self-declared; the status
is UNVERIFIED unless LayerV has verified the publisher. Change the name with
"qurl publisher set <name>".`
	if inspect {
		long += "\n\nInspect also reports redacted daemon, retry, transition, and local target health diagnostics."
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			localLookup := lookupLocalShare(cmd.Context(), opts, args[0])
			if err := rejectLocalConnectorIDFromShare(localLookup.share, args[0], cmd.Name()); err != nil {
				return err
			}
			client, err := opts.newClient(cmd.Context())
			if err != nil {
				return err
			}
			sharing, err := client.Sharing(cmd.Context(), args[0])
			if err != nil {
				if !isPotentialNonConnectorSharingError(err) {
					return err
				}
				resource, resourceErr := client.Resource(cmd.Context(), args[0])
				if resourceErr != nil {
					return resourceErr
				}
				if resource.Type == connectorResourceType {
					return fmt.Errorf("qURL Connector sharing state was unavailable: %w", err)
				}
				return opts.printer().ResourceStatus(resource)
			}
			// The service has now proved this is a valid Connector. An unreadable
			// registry supplies no trusted local row, so do not use it or let it
			// block a remote tunnel read. A matching row read successfully remains
			// a fail-closed identity boundary below.
			local, stateDir := localLookup.share, localLookup.stateDir
			if localLookup.err != nil {
				local = nil
			}
			target := ""
			if local != nil {
				if err := validateLocalSharing(local, sharing); err != nil {
					return err
				}
				target = local.TargetURL
			}
			if inspect {
				return inspectLocalSharing(cmd.Context(), opts, local, stateDir, localLookup.err, sharing)
			}
			return opts.printer().SharingStatus(target, sharing)
		},
	}
}

// isPotentialNonConnectorSharingError uses only the stable problem code. The
// generic resource read below is the authoritative discriminator: a tunnel
// preserves the original sharing error, while another resource type gets the
// generic status view.
func isPotentialNonConnectorSharingError(err error) bool {
	var apiErr *qurlapi.Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
		apiErr.Code == "invalid_input"
}

func (o *globalOpts) sharingWaitFor(action string) time.Duration {
	if o.sharingWaitLimit > 0 {
		return o.sharingWaitLimit
	}
	const readiness = 30 * time.Second
	if action == shareActionStart || action == shareActionRestart {
		// A start can race the preceding stop. The Connector must confirm exact
		// retirement before admitting a replacement. Allow its 5s stop, one 30s
		// recovery pass and 10s for retry and polling, then normal readiness.
		return 45*time.Second + readiness
	}
	return readiness
}

// changeShareState drives start, stop, and restart. A non-nil target is a restart
// that moves the share: the destination is preflighted instead of the stored
// origin, which may already be gone, and it is stored with the epoch the
// platform fenced the restart with.
func changeShareState(ctx context.Context, opts *globalOpts, id, action string, target *publishTarget) error {
	if action == "stop" {
		return stopShare(ctx, opts, id)
	}
	if err := requireBackgroundShareSupport(opts.backgroundShareGOOS); err != nil {
		return err
	}
	registry, daemon, stateDir, err := openShareControl(opts)
	if err != nil {
		return err
	}
	local, err := controllableLocalShare(ctx, registry, id, action)
	if err != nil {
		return err
	}
	if err := preflightShareChange(ctx, opts, registry, local, target); err != nil {
		return err
	}
	client, err := opts.newClient(ctx)
	if err != nil {
		return err
	}
	prior, err := client.Sharing(ctx, local.CRID)
	if err != nil {
		return err
	}
	if err := validateLocalSharing(local, prior); err != nil {
		return err
	}
	authorityAction := action
	if action == shareActionStart && local.DesiredState == string(qurlapi.DesiredStateOff) && prior.DesiredState == qurlapi.DesiredStateOn {
		// A resource-local terminal denial turns only the local row off. The
		// service can still be desired-on at the old epoch. A plain idempotent
		// PUT would return that same fenced epoch and the local registry must
		// reject an off-to-on contradiction at it, so start rotates the epoch.
		authorityAction = shareActionRestart
	}
	sharing, compensateOff, err := changeAuthoritativeSharing(ctx, client, local.CRID, prior, authorityAction)
	if err != nil {
		return compensateShareChange(err, compensateOff, client, registry, local, sharing)
	}
	if err := validateLocalSharing(local, sharing); err != nil {
		return compensateShareChange(err, compensateOff, client, registry, local, sharing)
	}
	var (
		updated   *connectorstate.LocalShare
		updateErr error
	)
	if target != nil {
		// Retarget writes the row desired-on. validateRestartAdvance above
		// refuses any restart result that is not authoritatively on, so this is
		// unreachable by construction today and no test can reach it. It stays
		// because the coupling lives in another function: a future restart
		// contract that can answer "off" would otherwise write "on" over it.
		if sharing.DesiredState != qurlapi.DesiredStateOn {
			return compensateShareChange(
				fmt.Errorf("restart answered desired state %q for a target move, want on", sharing.DesiredState),
				compensateOff, client, registry, local, sharing)
		}
		updated, updateErr = registry.Retarget(ctx, local.ResourceID,
			target.localTarget(), sharing.ServingEpoch)
	} else {
		updated, updateErr = registry.SetDesired(ctx, local.ResourceID, string(sharing.DesiredState), sharing.ServingEpoch)
	}
	if updateErr != nil {
		return compensateShareChange(updateErr, compensateOff, client, registry, local, sharing)
	}
	local = updated
	if err := daemon.Ensure(ctx); err != nil {
		return compensateShareChange(err, compensateOff, client, registry, local, sharing)
	}
	sharing, err = waitForSharingWithDiagnostics(ctx, opts, client, local, stateDir, sharing.ServingEpoch, opts.sharingWaitFor(action))
	if err != nil {
		return err
	}
	return opts.printer().Sharing(local.TargetURL, sharing)
}

func preflightShareChange(ctx context.Context, opts *globalOpts, registry localShareRegistry, local *connectorstate.LocalShare, target *publishTarget) error {
	destination := local.Target()
	if target != nil {
		destination = *target.localTarget()
	}
	if err := registry.ValidateTarget(ctx, local.ConnectorID, &destination); err != nil {
		return err
	}
	return preflightShareTarget(ctx, opts, &destination)
}

func controllableLocalShare(ctx context.Context, registry localShareRegistry, id, action string) (*connectorstate.LocalShare, error) {
	local, err := registry.Get(ctx, id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no local share is registered for %s", id)
	}
	if err != nil {
		return nil, err
	}
	trimmedID := strings.TrimSpace(id)
	if trimmedID == local.ConnectorID && trimmedID != local.CRID && trimmedID != local.ResourceID {
		return nil, exitcode.UsageError(fmt.Errorf("%s accepts a CRID or resource ID, not a Connector ID; use CRID %s", action, local.CRID))
	}
	return local, nil
}

func requireBackgroundShareSupport(goos string) error {
	return requireLocalShareSupport(goos)
}

func requireLocalShareSupport(goos string) error {
	if goos == "darwin" || goos == "linux" || goos == "windows" {
		return nil
	}
	return fmt.Errorf("local app sharing is supported on macOS, Linux, and Windows only; unsupported platform: %s", goos)
}

func changeAuthoritativeSharing(ctx context.Context, client qurlapi.Client, id string, prior *qurlapi.Sharing, action string) (*qurlapi.Sharing, bool, error) {
	switch action {
	case shareActionStart:
		sharing, err := client.SetSharing(ctx, id, qurlapi.DesiredStateOn)
		return sharing, prior.DesiredState == qurlapi.DesiredStateOff, err
	case shareActionRestart:
		sharing, err := restartSharingReconciled(ctx, client, id, prior)
		// Restart fences the prior serving epoch before the local daemon takes
		// ownership of the replacement. If that handoff fails, turn sharing off
		// instead of leaving desired-on state that no current epoch can serve.
		return sharing, true, err
	default:
		return nil, false, fmt.Errorf("unsupported share lifecycle action %q", action)
	}
}

func compensateShareChange(cause error, enabled bool, client qurlapi.Client, registry localShareRegistry, local *connectorstate.LocalShare, sharing *qurlapi.Sharing) error {
	if !enabled {
		return cause
	}
	if local == nil {
		return errors.Join(cause, errors.New("cannot compensate qURL sharing change without a trusted local share"))
	}
	compensationCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The rejected response is not an identity authority. Compensate only the
	// CRID from the owner-bound local registry, including when sharing is nil.
	off, offErr := client.SetSharing(compensationCtx, local.CRID, qurlapi.DesiredStateOff)
	var localErr error
	if offErr == nil {
		localErr = persistCompensatingOff(compensationCtx, registry, local.ResourceID, local.CRID, off, false)
	}
	return errors.Join(cause, offErr, localErr)
}

// persistCompensatingOff validates the response against the trusted resource
// identity before it changes local intent. A cloud stop may retain the serving
// epoch, so the exact current-epoch transition uses the narrow fail-closed
// registry operation instead of SetDesired. Publish can compensate before its
// first local row is stored; no other caller may ignore a missing row.
func persistCompensatingOff(ctx context.Context, registry localShareRegistry, resourceID, crid string,
	off *qurlapi.Sharing, allowMissing bool,
) error {
	trusted := &connectorstate.LocalShare{ResourceID: resourceID, CRID: crid}
	if validationErr := validateLocalSharing(trusted, off); validationErr != nil {
		return fmt.Errorf("compensating qURL sharing response was rejected: %w", validationErr)
	}
	if off.DesiredState != qurlapi.DesiredStateOff {
		return fmt.Errorf("compensating qURL sharing response was rejected: desired_state is %q, want %q", off.DesiredState, qurlapi.DesiredStateOff)
	}
	local, err := registry.Get(ctx, resourceID)
	if errors.Is(err, os.ErrNotExist) && allowMissing {
		return nil
	}
	if err != nil {
		return err
	}
	if err := validateLocalSharing(local, off); err != nil {
		return fmt.Errorf("compensating qURL sharing response was rejected: %w", err)
	}
	if off.ServingEpoch == local.ServingEpoch {
		_, err = registry.DisableAtCurrentEpoch(ctx, local.ResourceID, off.ServingEpoch)
		return err
	}
	_, err = registry.SetDesired(ctx, local.ResourceID, string(off.DesiredState), off.ServingEpoch)
	return err
}

func restartSharingReconciled(ctx context.Context, client qurlapi.Client, id string, prior *qurlapi.Sharing) (*qurlapi.Sharing, error) {
	restarted, err := client.RestartSharing(ctx, id)
	if err == nil {
		if validationErr := validateRestartAdvance(prior, restarted); validationErr != nil {
			return nil, fmt.Errorf("%w: qURL sharing restart response: %w", qurl.ErrInvalidAPIResponse, validationErr)
		}
		return restarted, nil
	}
	if ctx.Err() != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	var apiErr *qurlapi.Error
	if errors.As(err, &apiErr) && apiErr.StatusCode != http.StatusTooManyRequests && apiErr.StatusCode < http.StatusInternalServerError {
		return nil, err
	}
	// Restart has no service-backed idempotency key. A transport or transient
	// response failure may still mean the POST advanced the epoch, so reconcile
	// exactly once with the authoritative state and never replay the POST.
	current, reconcileErr := client.Sharing(ctx, id)
	if reconcileErr != nil {
		return nil, errors.Join(
			fmt.Errorf("qURL sharing restart result is ambiguous: %w", err),
			fmt.Errorf("read authoritative sharing state: %w", reconcileErr),
		)
	}
	validationErr := validateRestartAdvance(prior, current)
	if validationErr == nil {
		return current, nil
	}
	return nil, fmt.Errorf("qURL sharing restart result is ambiguous and authoritative state did not advance: %w", errors.Join(err, validationErr))
}

func validateRestartAdvance(prior, result *qurlapi.Sharing) error {
	if prior == nil {
		return errors.New("prior sharing state is empty")
	}
	if result == nil {
		return errors.New("resulting sharing state is empty")
	}
	if result.ResourceID != prior.ResourceID || result.CRID != prior.CRID {
		return errors.New("resulting resource identity does not match prior sharing state")
	}
	if result.DesiredState != qurlapi.DesiredStateOn {
		return fmt.Errorf("resulting desired_state is %q, want %q", result.DesiredState, qurlapi.DesiredStateOn)
	}
	if result.ServingEpoch <= prior.ServingEpoch {
		return fmt.Errorf("resulting serving epoch %d did not advance beyond %d", result.ServingEpoch, prior.ServingEpoch)
	}
	return nil
}

// stopShare commits the authoritative cloud-off transition before consulting
// optional local state. A machine that never published this CRID therefore
// needs no matching local share, log path, or daemon controller. Registered
// device state and its owner-bound registry are still required for authentication.
func stopShare(ctx context.Context, opts *globalOpts, id string) error {
	if err := opts.requireRuntimeSupervisionIfNamespace(); err != nil {
		return err
	}
	localLookup := lookupLocalShare(ctx, opts, id)
	if err := rejectLocalConnectorIDFromShare(localLookup.share, id, "stop"); err != nil {
		return err
	}
	client, err := opts.newClient(ctx)
	if err != nil {
		return err
	}
	sharing, err := client.SetSharing(ctx, id, qurlapi.DesiredStateOff)
	if err != nil {
		if isPotentialNonConnectorSharingError(err) {
			resource, resourceErr := client.Resource(ctx, id)
			if resourceErr == nil && resource.Type != connectorResourceType {
				return exitcode.InvalidInputError(
					fmt.Sprintf("stop applies only to a local qURL Connector; use `qurl delete %s --yes` to revoke this %s resource", id, resource.Type),
					err,
				)
			}
		}
		return err
	}
	target, cleanupErr := convergeStoppedLocalShare(ctx, opts, localLookup, sharing)
	if errors.Is(cleanupErr, errLocalSharingIdentityMismatch) {
		// A remote stop committed, but an identity disagreement is a trust
		// failure, not ordinary best-effort local cleanup. Report both facts and
		// return nonzero so automation cannot ignore the local authority drift.
		return fmt.Errorf("the resource is stopped remotely, but local state was not updated because its identity disagrees with the accepted stop response: %w", cleanupErr)
	}
	printer := opts.printer()
	if err := printer.Sharing(target, sharing); err != nil {
		return err
	}
	if cleanupErr != nil {
		printer.Warnf("The resource is stopped, but local sharing cleanup did not finish. A local session can remain until the daemon next reconciles: %v", cleanupErr)
	}
	return nil
}

func convergeStoppedLocalShare(ctx context.Context, opts *globalOpts, lookup localShareLookup, sharing *qurlapi.Sharing) (string, error) {
	if lookup.err != nil {
		if lookup.stateDir == "" {
			return "", lookup.err
		}
		logDir, logErr := connectordaemon.DefaultLogDir(lookup.stateDir)
		if logErr != nil {
			return "", errors.Join(lookup.err, logErr)
		}
		daemon, daemonErr := opts.newShareDaemon(lookup.stateDir, logDir)
		if daemonErr != nil {
			return "", errors.Join(lookup.err, daemonErr)
		}
		_, reloadErr := daemon.ReloadIfRunning(ctx)
		return "", errors.Join(lookup.err, reloadErr)
	}
	local, stateDir := lookup.share, lookup.stateDir
	if local == nil {
		return "", nil
	}
	if err := validateLocalSharing(local, sharing); err != nil {
		return "", err
	}
	target := local.TargetURL
	registry, err := opts.openShareRegistry(stateDir)
	if err != nil {
		return target, err
	}
	if sharing.ServingEpoch == local.ServingEpoch && sharing.DesiredState == qurlapi.DesiredStateOff {
		_, err = registry.DisableAtCurrentEpoch(ctx, local.ResourceID, sharing.ServingEpoch)
	} else {
		_, err = registry.SetDesired(ctx, local.ResourceID, string(sharing.DesiredState), sharing.ServingEpoch)
	}
	if err != nil {
		return target, err
	}
	logDir, err := connectordaemon.DefaultLogDir(stateDir)
	if err != nil {
		return target, err
	}
	daemon, err := opts.newShareDaemon(stateDir, logDir)
	if err != nil {
		return target, err
	}
	if _, err := daemon.ReloadIfRunning(ctx); err != nil {
		return target, err
	}
	return target, nil
}

type localShareLookup struct {
	share    *connectorstate.LocalShare
	stateDir string
	err      error
}

func lookupLocalShare(ctx context.Context, opts *globalOpts, id string) localShareLookup {
	id = strings.TrimSpace(id)
	stateDir, err := opts.resolveShareStateDir("")
	if err != nil {
		if errors.Is(err, connectorstate.ErrNoDefaultStateDir) {
			return localShareLookup{}
		}
		return localShareLookup{err: err}
	}
	shares, present, err := opts.readLocalShares(ctx, stateDir)
	if err != nil || !present {
		return localShareLookup{stateDir: stateDir, err: err}
	}
	for i := range shares {
		share := shares[i]
		if share.ResourceID == id || share.CRID == id || share.ConnectorID == id {
			return localShareLookup{share: &share, stateDir: stateDir}
		}
	}
	return localShareLookup{stateDir: stateDir}
}

func readLocalShareIfPresent(ctx context.Context, opts *globalOpts, id string) (*connectorstate.LocalShare, string, error) {
	lookup := lookupLocalShare(ctx, opts, id)
	return lookup.share, lookup.stateDir, lookup.err
}

// rejectLocalConnectorIDFromShare gives local users the canonical CRID before
// an internal Connector slug reaches an API route that does not accept it.
func rejectLocalConnectorIDFromShare(local *connectorstate.LocalShare, id, action string) error {
	if local == nil {
		return nil
	}
	trimmedID := strings.TrimSpace(id)
	if trimmedID != local.ConnectorID || trimmedID == local.CRID || trimmedID == local.ResourceID {
		return nil
	}
	return exitcode.UsageError(fmt.Errorf("%s accepts a CRID or resource ID, not a Connector ID; use CRID %s", action, local.CRID))
}

func openShareControl(opts *globalOpts) (localShareRegistry, shareDaemonController, string, error) {
	stateDir, err := opts.resolveShareStateDir("")
	if err != nil {
		return nil, nil, "", err
	}
	if err := opts.requireRuntimeSupervision(stateDir); err != nil {
		return nil, nil, "", err
	}
	registry, err := opts.openShareRegistry(stateDir)
	if err != nil {
		return nil, nil, "", err
	}
	logDir, err := connectordaemon.DefaultLogDir(stateDir)
	if err != nil {
		return nil, nil, "", err
	}
	daemon, err := opts.newShareDaemon(stateDir, logDir)
	if err != nil {
		return nil, nil, "", err
	}
	return registry, daemon, stateDir, nil
}

// daemonStateUnavailable is the inspection's "this machine's daemon could not
// answer" state; the failure category says which side could not.
const (
	daemonStateUnavailable  = "unavailable"
	failureCategoryDaemon   = "local_daemon"
	failureCategoryLocalRow = "local_state"
)

func inspectLocalSharing(ctx context.Context, opts *globalOpts, local *connectorstate.LocalShare, stateDir string,
	localStateErr error, sharing *qurlapi.Sharing,
) error {
	inspection := output.SharingInspection{
		State: sharing, DaemonState: "not_registered", TargetHealth: "not_available",
	}
	if localStateErr != nil {
		inspection.DaemonState = daemonStateUnavailable
		inspection.FailureCategory = failureCategoryLocalRow
		return opts.printer().InspectSharing(&inspection)
	}
	if local == nil {
		return opts.printer().InspectSharing(&inspection)
	}
	inspection.TargetURL = local.TargetURL
	lastTransition := local.UpdatedAt.UTC()
	inspection.LastTransition = &lastTransition
	healthCtx, cancelHealth := context.WithTimeout(ctx, 2*time.Second)
	current := local.Target()
	healthErr := preflightShareTarget(healthCtx, opts, &current)
	cancelHealth()
	if healthErr == nil {
		inspection.TargetHealth = "healthy"
	} else {
		inspection.TargetHealth = "unreachable"
	}
	if sharing.DesiredState == qurlapi.DesiredStateOff {
		inspection.DaemonState = "stopped"
	} else {
		inspection.DaemonState = "not_running"
	}
	// The cloud-off state is authoritative for this resource. A live daemon can
	// briefly retain the prior session's local diagnostic while reconciliation
	// stops it; that stale row must not relabel an already-fenced share.
	if sharing.DesiredState == qurlapi.DesiredStateOff {
		return opts.printer().InspectSharing(&inspection)
	}
	if stateDir == "" {
		return opts.printer().InspectSharing(&inspection)
	}
	socketPath, err := connectordaemon.SocketPathForStateDir(stateDir, opts.lookupEnv)
	if err != nil {
		// A runtime directory this command cannot resolve is exactly the
		// misconfiguration someone runs inspect to diagnose, so degrade the way
		// every other unreachable-daemon branch here does and still print the
		// resource and target facts.
		inspection.DaemonState = daemonStateUnavailable
		inspection.FailureCategory = failureCategoryDaemon
		return opts.printer().InspectSharing(&inspection)
	}
	statusCtx, cancelStatus := context.WithTimeout(ctx, time.Second)
	status, running, statusErr := (connectordaemon.IPCClient{SocketPath: socketPath, StateDir: stateDir}).Status(statusCtx)
	cancelStatus()
	if statusErr != nil {
		if running {
			inspection.DaemonState = daemonStateUnavailable
			inspection.FailureCategory = failureCategoryDaemon
		}
		return opts.printer().InspectSharing(&inspection)
	}
	if !running {
		return opts.printer().InspectSharing(&inspection)
	}
	diagnostic, present := status.Resources[local.ResourceID]
	if !present {
		if _, managed := status.Running[local.ResourceID]; managed {
			inspection.DaemonState = "starting"
		} else if sharing.DesiredState == qurlapi.DesiredStateOn {
			inspection.DaemonState = "idle"
		}
		return opts.printer().InspectSharing(&inspection)
	}
	inspection.DaemonState = diagnostic.State
	inspection.FailureCategory = diagnostic.FailureCategory
	inspection.FailureCode = diagnostic.FailureCode
	inspection.RetryAttempt = diagnostic.RetryAttempt
	inspection.NextRetryAt = diagnostic.NextRetryAt
	if diagnostic.LastTransition.After(lastTransition) {
		transition := diagnostic.LastTransition
		inspection.LastTransition = &transition
	}
	return opts.printer().InspectSharing(&inspection)
}

func waitForSharingWithDiagnostics(ctx context.Context, opts *globalOpts, client qurlapi.Client,
	local *connectorstate.LocalShare, stateDir string, epoch uint64, limit time.Duration,
) (*qurlapi.Sharing, error) {
	sharing, err := waitForSharing(ctx, client, local, epoch, limit)
	if err == nil || local == nil || stateDir == "" {
		return sharing, err
	}
	if ctx.Err() != nil {
		return nil, err
	}
	socketPath, socketErr := connectordaemon.SocketPathForStateDir(stateDir, opts.lookupEnv)
	if socketErr != nil {
		return nil, fmt.Errorf("qURL share did not become ready (daemon socket unresolved: %w): %w", socketErr, err)
	}
	status, running, statusErr := settledSharingDaemonStatus(ctx, stateDir, socketPath, local.ResourceID)
	if statusErr != nil {
		return nil, fmt.Errorf("qURL share did not become ready (daemon state unavailable): %w", err)
	}
	if !running {
		return nil, fmt.Errorf("qURL share did not become ready (daemon state not_running): %w", err)
	}
	diagnostic, present := status.Resources[local.ResourceID]
	if !present {
		if _, managed := status.Running[local.ResourceID]; managed {
			return nil, fmt.Errorf("qURL share did not become ready (daemon state starting): %w", err)
		}
		return nil, fmt.Errorf("qURL share did not become ready (daemon running, resource diagnostic absent): %w", err)
	}
	detail := "daemon state " + diagnostic.State
	if diagnostic.FailureCategory != "" {
		detail += ", failure category " + diagnostic.FailureCategory
	}
	if diagnostic.FailureCode != "" {
		detail += ", failure code " + diagnostic.FailureCode
	}
	if diagnostic.RetryAttempt > 0 {
		detail += ", retry attempt " + strconv.Itoa(diagnostic.RetryAttempt)
	}
	return nil, fmt.Errorf("qURL share did not become ready (%s): %w", detail, err)
}

// settledSharingDaemonStatus gives the daemon a small diagnostic handoff
// window after the cloud-readiness deadline. The connector can finish its
// bounded recovery and publish OnRetry at the same instant that the outer CLI
// deadline expires. A single IPC sample can therefore see only "starting".
// This poll never extends recovery, and a terminal or already-diagnostic state
// returns immediately.
func settledSharingDaemonStatus(ctx context.Context, stateDir, socketPath, resourceID string) (connectordaemon.IPCStatus, bool, error) {
	settleCtx, cancel := context.WithTimeout(ctx, sharingDiagnosticSettleLimit)
	defer cancel()
	client := connectordaemon.IPCClient{SocketPath: socketPath, StateDir: stateDir}
	var lastStatus connectordaemon.IPCStatus
	var lastRunning bool
	var lastErr error
	for {
		status, running, err := client.Status(settleCtx)
		if err == nil {
			lastStatus, lastRunning, lastErr = status, running, nil
			if !sharingDaemonDiagnosticPending(status, running, resourceID) {
				return status, running, nil
			}
		} else if settleCtx.Err() == nil || !lastRunning {
			return status, running, err
		}
		timer := time.NewTimer(sharingDiagnosticSettlePoll)
		select {
		case <-settleCtx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return lastStatus, lastRunning, lastErr
		case <-timer.C:
		}
	}
}

func sharingDaemonDiagnosticPending(status connectordaemon.IPCStatus, running bool, resourceID string) bool {
	if !running {
		return false
	}
	diagnostic, present := status.Resources[resourceID]
	if !present {
		_, managed := status.Running[resourceID]
		return managed
	}
	return diagnostic.State == "starting" && diagnostic.FailureCategory == "" &&
		diagnostic.FailureCode == "" && diagnostic.RetryAttempt == 0
}

func validateLocalSharing(local *connectorstate.LocalShare, sharing *qurlapi.Sharing) error {
	if local == nil || sharing == nil {
		return errors.New("qURL sharing response is incomplete")
	}
	if sharing.ResourceID != local.ResourceID || sharing.CRID != local.CRID {
		return fmt.Errorf("%w %s", errLocalSharingIdentityMismatch, local.CRID)
	}
	return nil
}

func waitForSharing(ctx context.Context, client qurlapi.Client, local *connectorstate.LocalShare, epoch uint64, limit time.Duration) (*qurlapi.Sharing, error) {
	return waitForSharingWithPollLimit(ctx, client, local, epoch, limit, sharingPollRequestLimit)
}

func waitForSharingWithPollLimit(ctx context.Context, client qurlapi.Client, local *connectorstate.LocalShare,
	epoch uint64, limit, pollLimit time.Duration,
) (*qurlapi.Sharing, error) {
	waitCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last *qurlapi.Sharing
	var lastPollErr error
	pollAttempt := 0
	for {
		pollCtx, cancelPoll := context.WithTimeout(waitCtx, pollLimit)
		sharing, err := client.Sharing(pollCtx, local.CRID)
		pollCtxErr := pollCtx.Err()
		cancelPoll()
		if err != nil {
			if waitCtx.Err() != nil {
				if ctx.Err() != nil {
					return nil, errors.Join(ctx.Err(), err)
				}
				return nil, errors.Join(sharingServingTimeout(local.CRID, limit, last), err)
			}
			// A single read timeout is a transport miss, not the end of the
			// readiness budget. Keep retrying while the parent budget is live.
			// Caller cancellation and the total deadline remain terminal above.
			if !errors.Is(pollCtxErr, context.DeadlineExceeded) && !retryableSharingPollError(err) {
				return nil, err
			}
			lastPollErr = err
		} else {
			lastPollErr = nil
			if err := validateLocalSharing(local, sharing); err != nil {
				return nil, err
			}
			if sharing.ServingEpoch < epoch {
				return nil, fmt.Errorf("qURL sharing state regressed to serving epoch %d below %d", sharing.ServingEpoch, epoch)
			}
			if sharing.ServingEpoch > epoch {
				return nil, fmt.Errorf("qURL sharing state advanced to serving epoch %d while waiting for %d", sharing.ServingEpoch, epoch)
			}
			if sharing.ServingEpoch == epoch && sharing.ConnectionState == qurlapi.ConnectionServing {
				return sharing, nil
			}
			last = sharing
		}
		timer := time.NewTimer(sharingPollDelay(local.CRID, pollAttempt))
		pollAttempt++
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.Join(sharingServingTimeout(local.CRID, limit, last), lastPollErr)
		case <-timer.C:
		}
	}
}

const (
	sharingPollInitialDelay = 200 * time.Millisecond
	sharingPollMaximumDelay = 2 * time.Second
)

// sharingPollDelay keeps the first readiness check fast, then reduces control-
// plane load by ramping toward two seconds. CRID-derived jitter spreads large
// publish waves without process-global random state or nondeterministic tests.
func sharingPollDelay(crid string, attempt int) time.Duration {
	if attempt <= 0 {
		return sharingPollInitialDelay
	}
	delay := sharingPollInitialDelay
	for range attempt {
		if delay >= sharingPollMaximumDelay/2 {
			delay = sharingPollMaximumDelay
			break
		}
		delay *= 2
	}
	digest := sha256.Sum256([]byte(crid + "#" + strconv.Itoa(attempt)))
	percent := 80 + int(digest[0])%21
	return delay * time.Duration(percent) / 100
}

func retryableSharingPollError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, qurl.ErrInvalidAPIResponse) {
		return false
	}
	var certificateErr *tls.CertificateVerificationError
	if errors.As(err, &certificateErr) {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return false
	}
	var apiErr *qurlapi.Error
	if !errors.As(err, &apiErr) {
		// Sharing returns typed errors for completed HTTP responses. An
		// untyped failure here is a transport failure during a bounded poll.
		return true
	}
	switch apiErr.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func sharingServingTimeout(crid string, limit time.Duration, last *qurlapi.Sharing) error {
	state := "no sharing-state response completed"
	if last != nil {
		state = fmt.Sprintf("last state: desired=%s, connection=%s, serving_epoch=%d",
			last.DesiredState, last.ConnectionState, last.ServingEpoch)
	}
	return fmt.Errorf("qURL share %s did not start serving within %s (%s): %w",
		crid, limit, state, context.DeadlineExceeded)
}

func preflightLocalTarget(ctx context.Context, ip string, port int) error {
	parsed := net.ParseIP(ip)
	if parsed == nil || !parsed.IsLoopback() || port < 1 || port > 65535 {
		return errors.New("local share target must be a loopback IP and valid port")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	address := net.JoinHostPort(ip, strconv.Itoa(port))
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", address)
	if err != nil {
		return fmt.Errorf("local app is not accepting TCP connections at %s: start it, then try again: %w", address, err)
	}
	return conn.Close()
}

func preflightShareTarget(ctx context.Context, opts *globalOpts, target *connectorstate.LocalTarget) error {
	if target.SocketPath == "" && target.PipeName == "" && !strings.HasPrefix(target.URL, "http+unix:") && !strings.HasPrefix(target.URL, "http+npipe:") {
		if target.HTTPS() {
			return preflightHTTPS(ctx, target)
		}
		return opts.preflightTarget(ctx, target.IP, target.Port)
	}
	checked, err := connectorstate.ParsePrivateTarget(target.URL)
	if err != nil || checked != *target {
		return errors.New("local private target is invalid")
	}
	// Enforce the documented owner-only (0700) parent instead of trusting the
	// supervisor alone. The fixed message keeps the private path out of output.
	if target.SocketPath != "" && connectordaemon.ValidateOwnerOnlyParent(target.SocketPath) != nil {
		return errors.New("local Unix origin must be inside a directory you own with mode 0700")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	var conn net.Conn
	if target.PipeName != "" {
		conn, err = connectorshare.DialLocalPipe(dialCtx, target.PipeName)
		if err != nil {
			return err // Connector errors preserve the failure class without naming the pipe.
		}
	} else {
		conn, err = (&net.Dialer{}).DialContext(dialCtx, "unix", target.SocketPath)
	}
	if err != nil {
		return errors.New("local private origin is not accepting connections; start it and retry")
	}
	if err := conn.Close(); err != nil {
		return errors.New("local private origin connection could not be closed")
	}
	return nil
}
