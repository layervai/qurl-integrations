package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	connectorconfig "github.com/layervai/qurl-connector/pkg/config"
	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	"github.com/layervai/qurl-go/crid"
)

const (
	// LocalSharesFile is the owner-only durable desired-state registry.
	LocalSharesFile = "local_shares.json"

	localSharesVersion = 2
	// LocalSharesMaxItems matches the connector session group's MaxGroupRoutes:
	// one daemon serves every desired-on share on one Connector session, so the
	// registry can hold as many rows as one admission carries proxies. It is
	// exported so the daemon package (which imports both this package and
	// connectorshare) can pin it to MaxGroupRoutes at compile time.
	// TODO(upstream-contract): keep LocalSharesMaxItems == connectorshare.MaxGroupRoutes.
	LocalSharesMaxItems = 2000
	localSharesMaxItems = LocalSharesMaxItems
	// localSharesMaxBytes bounds the whole registry file. A full 2000-row
	// registry of maximal rows (a ~124-char base64url resource identity and
	// CRID, a 64-char Connector ID, a 54-char routing ID, a 64-char knock
	// resource ID, and a verbose IPv6 loopback target per row) marshals to
	// ~1.66 MiB (measured by TestLocalSharesRegistryRoundTripsMaxRowsUnderByteCap);
	// the 4 MiB cap keeps ~2.5x headroom above that measured worst case.
	localSharesMaxBytes = 4 << 20
	desiredStateOn      = "on"
	desiredStateOff     = "off"
)

var (
	// ErrLocalShareOwnerConflict marks an attempt to retarget one durable
	// native identity namespace to a different account.
	ErrLocalShareOwnerConflict = errors.New("local share account owner conflicts with the native identity namespace")
	// ErrLocalShareVersionUnsupported marks a registry written with another
	// schema version. v2 deliberately does not migrate prerelease state.
	ErrLocalShareVersionUnsupported = errors.New("local share registry version is unsupported")
	errLocalShareUnchanged          = errors.New("local share registry is unchanged")
)

// LocalShare is the non-secret local half of one tunnel resource. The qURL
// service remains authoritative for desired state and serving epoch; this
// owner-only registry retains the loopback target needed to resume a desired-on
// share after login, sleep, network loss, or daemon restart.
type LocalShare struct {
	CRID               string    `json:"crid" yaml:"crid"`
	ResourceID         string    `json:"resource_id" yaml:"resource_id"`
	ConnectorID        string    `json:"connector_id" yaml:"connector_id"`
	ConnectorRoutingID string    `json:"connector_routing_id" yaml:"connector_routing_id"`
	KnockResourceID    string    `json:"knock_resource_id" yaml:"knock_resource_id"`
	TargetURL          string    `json:"target_url" yaml:"target_url"`
	LocalIP            string    `json:"local_ip" yaml:"local_ip"`
	LocalPort          int       `json:"local_port" yaml:"local_port"`
	OriginCAFile       string    `json:"origin_ca_file,omitempty" yaml:"origin_ca_file,omitempty"`
	OriginServerName   string    `json:"origin_server_name,omitempty" yaml:"origin_server_name,omitempty"`
	LocalSocketPath    string    `json:"local_socket_path,omitempty" yaml:"local_socket_path,omitempty"`
	LocalPipeName      string    `json:"local_pipe_name,omitempty" yaml:"local_pipe_name,omitempty"`
	DesiredState       string    `json:"desired_state" yaml:"desired_state"`
	ServingEpoch       uint64    `json:"serving_epoch" yaml:"serving_epoch"`
	UpdatedAt          time.Time `json:"updated_at" yaml:"-"`
}

type localSharesState struct {
	// PrivateOriginPrefix is set by external conversion even with no shares.
	// Old strict decoders then refuse writes; current writers keep this prefix private-only.
	PrivateOriginPrefix string                `json:"private_origin_prefix,omitempty"`
	Version             int                   `json:"version"`
	OwnerID             string                `json:"owner_id,omitempty"`
	Shares              map[string]LocalShare `json:"shares"`
}

// LocalShareRegistry is a crash-safe owner-only registry rooted beside the
// Connector's native state. Each operation takes the existing cross-process
// Connector-state lock, so foreground commands and the daemon cannot lose one
// another's updates.
type LocalShareRegistry struct{ dir string }

// BindOwner durably binds this native identity namespace to the account owner
// authenticated during initial publish. The owner is non-secret, but changing
// it would retarget every native operation, so an existing binding is
// immutable.
func (r *LocalShareRegistry) BindOwner(ctx context.Context, ownerID string) (retErr error) {
	ownerID = strings.TrimSpace(ownerID)
	if !validLocalOwnerID(ownerID) {
		return errors.New("local share account owner is invalid")
	}
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, unlock()) }()
	if state.OwnerID != "" && state.OwnerID != ownerID {
		return fmt.Errorf("%w: bound to %q, requested %q", ErrLocalShareOwnerConflict, state.OwnerID, ownerID)
	}
	if state.OwnerID == ownerID {
		return nil
	}
	state.OwnerID = ownerID
	return writeLocalShares(r.dir, state)
}

// OwnerID returns the durable account owner without reading an API key. A
// warm daemon uses this value with trusted build/deployment configuration, so
// steady-state native operations require only the device keypair.
func (r *LocalShareRegistry) OwnerID(ctx context.Context) (ownerID string, present bool, err error) {
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = unlock() }()
	return state.OwnerID, state.OwnerID != "", nil
}

// ReadLocalSharesIfPresent reads an existing registry without creating the
// state directory or registry. Resource reads use it only after registered
// authentication so a remote-only result never creates local share rows or a
// daemon control surface as a side effect.
func ReadLocalSharesIfPresent(ctx context.Context, dir string) ([]LocalShare, bool, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, false, errors.New("local share registry directory is empty")
	}
	if _, err := os.Lstat(filepath.Join(dir, LocalSharesFile)); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("inspect local share registry: %w", err)
	}
	registry := &LocalShareRegistry{dir: dir}
	shares, err := registry.List(ctx)
	return shares, err == nil, err
}

// OpenLocalShareRegistry validates or creates an owner-only registry directory.
func OpenLocalShareRegistry(dir string) (*LocalShareRegistry, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("local share registry directory is empty")
	}
	if err := EnsureDirMode(dir); err != nil {
		return nil, fmt.Errorf("prepare local share registry: %w", err)
	}
	return &LocalShareRegistry{dir: dir}, nil
}

// Put commits a validated row without permitting lifecycle or identity regression.
func (r *LocalShareRegistry) Put(ctx context.Context, candidate *LocalShare) error {
	if candidate == nil {
		return errors.New("local share is nil")
	}
	share := *candidate
	share.UpdatedAt = time.Now().UTC()
	if err := validateLocalShare(&share); err != nil {
		return err
	}
	return r.update(ctx, func(state *localSharesState) error {
		if state.OwnerID == "" {
			return errors.New("local share account owner must be bound before a share is stored")
		}
		if existing, ok := state.Shares[share.ResourceID]; ok {
			if existing.CRID != share.CRID || existing.ConnectorID != share.ConnectorID ||
				existing.ConnectorRoutingID != share.ConnectorRoutingID || existing.KnockResourceID != share.KnockResourceID {
				return errors.New("local share immutable resource identity changed")
			}
			if share.ServingEpoch < existing.ServingEpoch {
				return fmt.Errorf("refuse stale serving epoch %d below local epoch %d", share.ServingEpoch, existing.ServingEpoch)
			}
			if share.ServingEpoch == existing.ServingEpoch && share.DesiredState != existing.DesiredState {
				return fmt.Errorf("refuse contradictory desired state %q at serving epoch %d", share.DesiredState, share.ServingEpoch)
			}
			targetChanged := share.Target() != existing.Target()
			if targetChanged && share.ServingEpoch == existing.ServingEpoch {
				return fmt.Errorf("refuse local target change without a newer serving epoch than %d", existing.ServingEpoch)
			}
		}
		for resourceID := range state.Shares {
			existing := state.Shares[resourceID]
			if resourceID != share.ResourceID && (existing.CRID == share.CRID || existing.ConnectorID == share.ConnectorID) {
				return errors.New("local share identity aliases an existing resource")
			}
		}
		state.Shares[share.ResourceID] = share
		return nil
	})
}

// SetDesired advances the authoritative desired state and serving epoch.
func (r *LocalShareRegistry) SetDesired(ctx context.Context, id, desired string, epoch uint64) (*LocalShare, error) {
	var updated LocalShare
	err := r.update(ctx, func(state *localSharesState) error {
		key, share, ok := findLocalShare(state.Shares, id)
		if !ok {
			return os.ErrNotExist
		}
		if desired != desiredStateOn && desired != desiredStateOff {
			return fmt.Errorf("invalid local share desired state %q", desired)
		}
		if epoch < share.ServingEpoch {
			return fmt.Errorf("refuse stale serving epoch %d below local epoch %d", epoch, share.ServingEpoch)
		}
		if epoch == share.ServingEpoch && desired != share.DesiredState {
			return fmt.Errorf("refuse contradictory desired state %q at serving epoch %d", desired, epoch)
		}
		updated = share
		if epoch == share.ServingEpoch {
			return errLocalShareUnchanged
		}
		share.DesiredState = desired
		share.ServingEpoch = epoch
		share.UpdatedAt = time.Now().UTC()
		state.Shares[key] = share
		updated = share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// LocalTarget is one loopback destination, already classified by the caller.
// Retarget takes the transport fields rather than re-deriving the address from
// the URL: the caller holds them, and re-parsing would swallow the errors
// that say what is actually wrong. validateLocalShare still cross-checks them
// against the URL, so a caller outside this package cannot store a mismatch.
type LocalTarget struct {
	OriginCAFile, OriginServerName string
	URL                            string
	IP                             string
	Port                           int
	SocketPath                     string
	PipeName                       string
}

// HTTPS reports whether this validated target requires verified TLS.
func (t *LocalTarget) HTTPS() bool { return strings.HasPrefix(t.URL, "https://") }

// HTTPS identifies the transport of the persisted local origin.
func (s *LocalShare) HTTPS() bool { return strings.HasPrefix(s.TargetURL, "https://") }

// Target returns the complete local transport destination.
func (s *LocalShare) Target() LocalTarget {
	return LocalTarget{URL: s.TargetURL, OriginCAFile: s.OriginCAFile, OriginServerName: s.OriginServerName, IP: s.LocalIP, Port: s.LocalPort, SocketPath: s.LocalSocketPath, PipeName: s.LocalPipeName}
}

// ValidateTarget rejects a forbidden transport before callers change cloud
// sharing. Writes also enforce the policy under the registry lock.
func (r *LocalShareRegistry) ValidateTarget(ctx context.Context, connectorID string, target *LocalTarget) error {
	var share LocalShare
	share.setTarget(target)
	if err := validateLocalShareTarget(&share); err != nil {
		return err
	}
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	return validatePrivateOriginTarget(state.PrivateOriginPrefix, connectorID, target)
}

func validatePrivateOriginTarget(prefix, connectorID string, target *LocalTarget) error {
	if prefix != "" && strings.HasPrefix(connectorID, prefix) && target.SocketPath == "" && target.PipeName == "" {
		return errors.New("private origin shares require private transport")
	}
	return nil
}

// Retarget moves one row to a new local target under the newer serving
// epoch the platform returned when the share was restarted. The target and
// epoch land in one write, so no durable row ever pairs the old target with
// the new epoch or the new target with the old one. A restart is
// authoritative desired-on, so the row turns on. The same-epoch guard mirrors
// Put: a target change at the current epoch would let the session that
// admitted the old target keep serving under the new one. Note this is
// deliberately stricter than SetDesired, which treats the current epoch as a
// no-op: here an already-at-this-epoch row is a conflict, so the caller
// compensates the share off rather than shrugging.
//
// Put encodes the same "may this row move at this epoch?" rule for the
// publish path and deliberately differs in two places: it accepts an
// unchanged target at the current epoch, and it takes the desired state from
// its caller instead of forcing on. Change one rule and check the other.
func (r *LocalShareRegistry) Retarget(ctx context.Context, id string, target *LocalTarget, epoch uint64) (*LocalShare, error) {
	var updated LocalShare
	err := r.update(ctx, func(state *localSharesState) error {
		key, share, ok := findLocalShare(state.Shares, id)
		if !ok {
			return os.ErrNotExist
		}
		if epoch <= share.ServingEpoch {
			return fmt.Errorf("refuse local target change without a newer serving epoch than %d", share.ServingEpoch)
		}
		share.setTarget(target)
		share.DesiredState = desiredStateOn
		share.ServingEpoch = epoch
		share.UpdatedAt = time.Now().UTC()
		if err := validateLocalShare(&share); err != nil {
			return err
		}
		state.Shares[key] = share
		updated = share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// AcquireDaemonLease excludes another daemon or offline target conversion for
// this state namespace, even when its IPC socket has been removed or relocated.
func AcquireDaemonLease(ctx context.Context, dir string) (func() error, error) {
	return AcquireDaemonLeaseWithin(ctx, dir, 100*time.Millisecond)
}

// AcquireDaemonLeaseWithin is AcquireDaemonLease with a caller-chosen wait, so
// an externally supervised daemon can outlast an overlapping predecessor that
// is still draining during a rolling deploy.
func AcquireDaemonLeaseWithin(ctx context.Context, dir string, wait time.Duration) (func() error, error) {
	if err := EnsureDirMode(dir); err != nil {
		return nil, err
	}
	bounded, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	unlock, err := acquireNamedStateLock(bounded, dir, "daemon.lock")
	if err != nil {
		return nil, fmt.Errorf("cannot obtain exclusive daemon ownership: %w", err)
	}
	return unlock, nil
}

// ValidateLocalRetargetSelector rejects malformed caller selectors before I/O.
func ValidateLocalRetargetSelector(owner, prefix string) error {
	if owner == "" || prefix == "" || !strings.HasSuffix(prefix, "-") || validateConnectorID(prefix+"x") != nil {
		return errors.New("local target selector requires an owner and a valid connector ID prefix ending in a hyphen")
	}
	return nil
}

// RetargetStoppedToUnix keeps the Unix-only conversion contract.
func (r *LocalShareRegistry) RetargetStoppedToUnix(ctx context.Context, owner, prefix, origin string) (int, error) {
	if _, err := ParseUnixTarget(origin); err != nil {
		return 0, err
	}
	return r.RetargetStoppedToPrivate(ctx, owner, prefix, origin)
}

// RetargetStoppedToPrivate excludes lease-aware daemons while changing local targets.
// Callers must also reserve the configured IPC endpoint to exclude older daemons,
// as daemon retarget-local does. External supervisors preserve resource authority, desired
// state and serving epochs; ordinary live Retarget still requires a newer epoch.
// Only the target grammar is checked: a Unix origin directory may not exist yet,
// so its owner-only parent is enforced when publish or restart preflights it.
func (r *LocalShareRegistry) RetargetStoppedToPrivate(ctx context.Context, owner, prefix, origin string) (changed int, retErr error) {
	target, err := ParsePrivateTarget(origin)
	if err != nil {
		return 0, err
	}
	if err := ValidateLocalRetargetSelector(owner, prefix); err != nil {
		return 0, err
	}
	if err := RequireRuntimeSupervision(r.dir, RuntimeSupervisionExternal); err != nil {
		return 0, err
	}
	unlock, err := AcquireDaemonLease(ctx, r.dir)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, unlock()) }()
	err = r.update(ctx, func(state *localSharesState) error {
		if owner == "" || state.OwnerID != owner {
			return errors.New("local target conversion account owner does not match")
		}
		if state.PrivateOriginPrefix != "" && state.PrivateOriginPrefix != prefix {
			return errors.New("local target conversion prefix differs from the private origin namespace")
		}
		marked := state.PrivateOriginPrefix != ""
		state.PrivateOriginPrefix = prefix
		for key := range state.Shares {
			share := state.Shares[key]
			if !strings.HasPrefix(share.ConnectorID, prefix) || share.Target() == target {
				continue
			}
			share.setTarget(&target)
			share.UpdatedAt = time.Now().UTC()
			if err := validateLocalShare(&share); err != nil {
				return err
			}
			state.Shares[key] = share
			changed++
		}
		if changed == 0 && marked {
			return errLocalShareUnchanged
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// DisableAtCurrentEpoch records a fail-closed local stop without rotating the
// serving epoch. It is used after either a permanent terminal denial for the
// current session or an authoritative idempotent cloud-off response. It may
// only turn the exact stored epoch from on to off; it never advances an epoch,
// changes identity or target data, or turns sharing on.
func (r *LocalShareRegistry) DisableAtCurrentEpoch(ctx context.Context, id string, epoch uint64) (*LocalShare, error) {
	return r.setDesiredAtCurrentEpoch(ctx, id, epoch, desiredStateOff, "disable")
}

// EnableAtCurrentEpoch records recovery from a local fail-closed stop after
// the caller has reauthorized the exact resource and read authoritative
// desired-on state at the same serving epoch. It cannot advance an epoch,
// change identity or target data, or turn a cloud-stopped share on.
func (r *LocalShareRegistry) EnableAtCurrentEpoch(ctx context.Context, id string, epoch uint64) (*LocalShare, error) {
	return r.setDesiredAtCurrentEpoch(ctx, id, epoch, desiredStateOn, "enable")
}

func (r *LocalShareRegistry) setDesiredAtCurrentEpoch(ctx context.Context, id string, epoch uint64, desired, action string) (*LocalShare, error) {
	var updated LocalShare
	err := r.update(ctx, func(state *localSharesState) error {
		key, share, ok := findLocalShare(state.Shares, id)
		if !ok {
			return os.ErrNotExist
		}
		if epoch != share.ServingEpoch {
			return fmt.Errorf("refuse local %s for serving epoch %d while local epoch is %d", action, epoch, share.ServingEpoch)
		}
		if share.DesiredState != desiredStateOn && share.DesiredState != desiredStateOff {
			return fmt.Errorf("invalid local share desired state %q", share.DesiredState)
		}
		updated = share
		if share.DesiredState == desired {
			return errLocalShareUnchanged
		}
		share.DesiredState = desired
		share.UpdatedAt = time.Now().UTC()
		state.Shares[key] = share
		updated = share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// Get resolves one row by public resource ID, CRID, or internal Connector ID.
func (r *LocalShareRegistry) Get(ctx context.Context, id string) (*LocalShare, error) {
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlock() }()
	_, share, ok := findLocalShare(state.Shares, id)
	if !ok {
		return nil, os.ErrNotExist
	}
	return &share, nil
}

// List returns one locked point-in-time snapshot of every local share. The
// item order is unspecified because callers key rows by resource identity.
func (r *LocalShareRegistry) List(ctx context.Context) ([]LocalShare, error) {
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlock() }()
	items := make([]LocalShare, 0, len(state.Shares))
	for resourceID := range state.Shares {
		items = append(items, state.Shares[resourceID])
	}
	return items, nil
}

// Delete removes one row by public resource ID, CRID, or internal Connector ID.
func (r *LocalShareRegistry) Delete(ctx context.Context, id string) error {
	return r.update(ctx, func(state *localSharesState) error {
		key, _, ok := findLocalShare(state.Shares, id)
		if !ok {
			return errLocalShareUnchanged
		}
		delete(state.Shares, key)
		return nil
	})
}

func (r *LocalShareRegistry) update(ctx context.Context, mutate func(*localSharesState) error) (retErr error) {
	state, unlock, err := r.loadLocked(ctx)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, unlock()) }()
	if err := mutate(&state); err != nil {
		if errors.Is(err, errLocalShareUnchanged) {
			return nil
		}
		return err
	}
	return writeLocalShares(r.dir, state)
}

func (r *LocalShareRegistry) loadLocked(ctx context.Context) (localSharesState, func() error, error) {
	if r == nil || r.dir == "" {
		return localSharesState{}, nil, errors.New("local share registry is not open")
	}
	unlock, err := acquireConnectorResourcesLock(ctx, r.dir)
	if err != nil {
		return localSharesState{}, nil, err
	}
	state, err := loadLocalShares(r.dir)
	if err != nil {
		return localSharesState{}, nil, errors.Join(err, unlock())
	}
	return state, unlock, nil
}

func emptyLocalShares() localSharesState {
	return localSharesState{Version: localSharesVersion, Shares: map[string]LocalShare{}}
}

func findLocalShare(shares map[string]LocalShare, id string) (string, LocalShare, bool) {
	id = strings.TrimSpace(id)
	if share, ok := shares[id]; ok {
		return id, share, true
	}
	for key := range shares {
		share := shares[key]
		if share.CRID == id || share.ConnectorID == id {
			return key, share, true
		}
	}
	return "", LocalShare{}, false
}

func loadLocalShares(dir string) (localSharesState, error) {
	path := filepath.Join(dir, LocalSharesFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return emptyLocalShares(), nil
	}
	if err != nil {
		return localSharesState{}, fmt.Errorf("inspect local share registry: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return localSharesState{}, errors.New("local share registry must be a non-symlink regular file")
	}
	if err := validateConnectorResourceFile(path, info); err != nil {
		return localSharesState{}, fmt.Errorf("validate local share registry: %w", err)
	}
	if info.Size() > localSharesMaxBytes {
		return localSharesState{}, fmt.Errorf("local share registry exceeds %d bytes", localSharesMaxBytes)
	}
	file, err := openConnectorResourceState(path)
	if err != nil {
		return localSharesState{}, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return localSharesState{}, err
	}
	current, err := os.Lstat(path)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, opened) || !os.SameFile(opened, current) {
		return localSharesState{}, errors.New("local share registry changed while it was opened")
	}
	data, err := io.ReadAll(io.LimitReader(file, localSharesMaxBytes+1))
	if err != nil {
		return localSharesState{}, err
	}
	state, err := decodeLocalShares(data)
	if err != nil {
		if errors.Is(err, ErrLocalShareVersionUnsupported) {
			return localSharesState{}, fmt.Errorf("%w at %q; this CLI does not migrate old state: revoke any device key stored with it in the qURL dashboard, then move or remove the complete state directory and run `qurl login` again", err, path)
		}
		return localSharesState{}, fmt.Errorf("decode local share registry: %w", err)
	}
	return state, nil
}

func decodeLocalShares(data []byte) (localSharesState, error) {
	var state localSharesState
	if err := DecodeStrictJSON(data, &state); err != nil {
		return localSharesState{}, err
	}
	if err := validateLocalSharesState(state); err != nil {
		return localSharesState{}, err
	}
	return state, nil
}

func writeLocalShares(dir string, state localSharesState) error {
	if err := validateLocalSharesState(state); err != nil {
		return fmt.Errorf("refuse invalid local share registry: %w", err)
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > localSharesMaxBytes {
		return fmt.Errorf("local share registry exceeds %d bytes", localSharesMaxBytes)
	}
	path := filepath.Join(dir, LocalSharesFile)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("local share registry must remain a non-symlink regular file")
		}
		if err := validateConnectorResourceFile(path, info); err != nil {
			return fmt.Errorf("validate local share registry before write: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return replaceConnectorResources(dir, path, data)
}

func validateLocalSharesState(state localSharesState) error {
	if state.Version != localSharesVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrLocalShareVersionUnsupported, state.Version, localSharesVersion)
	}
	if state.Shares == nil {
		return errors.New("local share registry has an unsupported shape")
	}
	if len(state.Shares) > localSharesMaxItems {
		return fmt.Errorf("local share registry is limited to %d entries", localSharesMaxItems)
	}
	if state.OwnerID != "" && !validLocalOwnerID(state.OwnerID) {
		return errors.New("local share registry account owner is invalid")
	}
	if len(state.Shares) > 0 && state.OwnerID == "" {
		return errors.New("local share registry with shares has no account owner")
	}
	if state.PrivateOriginPrefix != "" {
		if err := ValidateLocalRetargetSelector(state.OwnerID, state.PrivateOriginPrefix); err != nil {
			return err
		}
	}
	crids := map[string]string{}
	connectorIDs := map[string]string{}
	for key := range state.Shares {
		share := state.Shares[key]
		if key != share.ResourceID {
			return fmt.Errorf("local share key %q does not match resource identity", key)
		}
		if err := validateLocalShare(&share); err != nil {
			return fmt.Errorf("local share %q: %w", key, err)
		}
		target := share.Target()
		if err := validatePrivateOriginTarget(state.PrivateOriginPrefix, share.ConnectorID, &target); err != nil {
			return err
		}
		if owner, ok := crids[share.CRID]; ok {
			return fmt.Errorf("local shares %q and %q have the same CRID", owner, key)
		}
		if owner, ok := connectorIDs[share.ConnectorID]; ok {
			return fmt.Errorf("local shares %q and %q have the same Connector ID", owner, key)
		}
		crids[share.CRID] = key
		connectorIDs[share.ConnectorID] = key
	}
	return nil
}

func validLocalOwnerID(ownerID string) bool {
	if ownerID == "" || len(ownerID) > 256 || strings.TrimSpace(ownerID) != ownerID || !utf8.ValidString(ownerID) {
		return false
	}
	for _, char := range ownerID {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	return true
}

func validateLocalShare(share *LocalShare) error {
	if share == nil {
		return errors.New("local share is nil")
	}
	if share.UpdatedAt.IsZero() {
		return errors.New("local share updated_at is required")
	}
	return ValidateLocalShareDefinition(share)
}

// ValidateLocalShareDefinition validates the non-secret, portable definition
// of one local share. Headless bootstrap validates every row with this method
// before it opens or mutates the durable registry; Put supplies UpdatedAt only
// when the complete input set is ready to commit.
func ValidateLocalShareDefinition(share *LocalShare) error {
	if share == nil {
		return errors.New("local share is nil")
	}
	if err := validateLocalShareIdentity(share); err != nil {
		return err
	}
	if share.DesiredState != desiredStateOn && share.DesiredState != desiredStateOff {
		return fmt.Errorf("local share desired state %q is invalid", share.DesiredState)
	}
	if share.DesiredState == desiredStateOn && share.ServingEpoch == 0 {
		return errors.New("local share serving epoch must be positive while desired state is on")
	}
	return validateLocalShareTarget(share)
}

func validateLocalShareIdentity(share *LocalShare) error {
	if err := validateConnectorID(share.ConnectorID); err != nil {
		return err
	}
	der, err := validateResourceID(share.ResourceID)
	if err != nil {
		return err
	}
	matched, err := crid.KeyMatches(share.CRID, der)
	if err != nil || !matched {
		return errors.New("local share CRID does not match its resource identity")
	}
	if !validRoutingID(share.ConnectorRoutingID) || !validKnockResourceID(share.KnockResourceID) {
		return errors.New("local share routing or knock identity is invalid")
	}
	return nil
}

// TODO(upstream-contract): keep this conservative sun_path cap aligned with
// Connector LocalHTTPRoute (macOS104 bytes including terminator, Linux108).
const maxPrivateSocketPathBytes = 100

const windowsOS = "windows"

// ParseUnixTarget validates the local-only Unix HTTP origin grammar. Paths are
// deliberately excluded from errors because callers may log validation failures.
func ParseUnixTarget(raw string) (LocalTarget, error) {
	parsed, err := url.Parse(raw)
	if err != nil || runtime.GOOS == windowsOS || parsed.Scheme != "http+unix" || parsed.Host != "" || parsed.User != nil || parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") {
		return LocalTarget{}, errors.New("local Unix target must be an absolute socket URL without authority, query or fragment on a supported platform")
	}
	socket := parsed.Path
	if !filepath.IsAbs(socket) || socket == "/" || filepath.Clean(socket) != socket || len(socket) > maxPrivateSocketPathBytes || strings.ContainsAny(socket, "\x00\r\n") {
		return LocalTarget{}, errors.New("local Unix socket path is invalid")
	}
	canonical := (&url.URL{Scheme: "http+unix", Path: socket}).String()
	if canonical != raw {
		return LocalTarget{}, errors.New("local Unix socket URL must use canonical path encoding")
	}
	return LocalTarget{URL: canonical, SocketPath: socket}, nil
}

// ParsePipeTarget accepts only the canonical local Windows pipe URL.
// TODO(upstream-contract): qurl-connector ValidateLocalPipeName owns the strict
// 64-hex profile hash / 32-hex launch nonce grammar for the local pipe namespace.
func ParsePipeTarget(raw string) (LocalTarget, error) {
	const prefix = "http+npipe:///"
	if runtime.GOOS != windowsOS || !strings.HasPrefix(raw, prefix) {
		return LocalTarget{}, errors.New("local pipe target requires a canonical Windows pipe URL")
	}
	name := `\\.\pipe\` + strings.TrimPrefix(raw, prefix)
	if err := connectorshare.ValidateLocalPipeName(name); err != nil {
		return LocalTarget{}, errors.New("local pipe target is invalid")
	}
	return LocalTarget{URL: raw, PipeName: name}, nil
}

// ParsePrivateTarget validates the platform-specific private origin transport.
func ParsePrivateTarget(raw string) (LocalTarget, error) {
	if strings.HasPrefix(raw, "http+npipe:") {
		return ParsePipeTarget(raw)
	}
	return ParseUnixTarget(raw)
}

func (s *LocalShare) setTarget(target *LocalTarget) {
	s.TargetURL, s.LocalIP, s.LocalPort = target.URL, target.IP, target.Port
	s.LocalSocketPath, s.LocalPipeName = target.SocketPath, target.PipeName
	s.OriginCAFile, s.OriginServerName = target.OriginCAFile, target.OriginServerName
}

func validateLocalShareTarget(share *LocalShare) error {
	if strings.HasPrefix(share.TargetURL, "http+unix:") || strings.HasPrefix(share.TargetURL, "http+npipe:") || share.LocalSocketPath != "" || share.LocalPipeName != "" {
		target, err := ParsePrivateTarget(share.TargetURL)
		if err != nil {
			return err
		}
		if share.Target() != target {
			return errors.New("local private target must match its recorded transport and exclude other transports")
		}
		return nil
	}
	return validateLoopback(share)
}

func validateLoopback(share *LocalShare) error {
	parsed, err := url.Parse(share.TargetURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || share.TargetURL != parsed.Scheme+"://"+parsed.Host || parsed.User != nil {
		return errors.New("local share target must be a loopback HTTP or HTTPS origin")
	}
	if share.HTTPS() {
		if err := connectorconfig.ValidateHTTPSOriginTrust(share.OriginCAFile, share.OriginServerName); err != nil {
			return err
		}
	} else if share.OriginCAFile != "" || share.OriginServerName != "" {
		return errors.New("origin trust requires HTTPS")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if host != share.LocalIP || ip == nil || !ip.IsLoopback() {
		return errors.New("local share target host must be the recorded literal loopback IP address")
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port != share.LocalPort || port < 1 || port > 65535 {
		return errors.New("local share target port is invalid")
	}
	return nil
}
