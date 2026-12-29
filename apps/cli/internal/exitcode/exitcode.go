// Package exitcode is the CLI's single exit-code authority.
//
// The table below is the design doc's §16.5 contract plus the CRID
// verification code (12) and the conventional SIGINT code (130). Every error
// the CLI can surface maps to exactly one code, and it maps in exactly one
// place: FromError. Commands never call os.Exit and never pick numbers; they
// return errors, and main exits with FromError's answer.
//
// The mapping is guarded two ways in exitcode_test.go: a table-driven test
// pins every defined sentinel to its code, and a source scan fails the build
// when a new Err* sentinel appears anywhere under apps/cli without a row in
// that table.
package exitcode

import (
	"context"
	"errors"
	"net/url"
	"strings"

	connectoragentstate "github.com/layervai/qurl-connector/pkg/agentstate"
	"github.com/layervai/qurl-go/crid"
	"github.com/layervai/qurl-go/qurl"

	"github.com/layervai/qurl-integrations/apps/cli/internal/accessrules"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/auth"
	"github.com/layervai/qurl-integrations/apps/cli/internal/config"
	connectordaemon "github.com/layervai/qurl-integrations/apps/cli/internal/connector/daemon"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/hub"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/sessionconfig"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/consume"
	"github.com/layervai/qurl-integrations/apps/cli/internal/cridux"
)

// The exit-code table (§16.5 plus 12 and 130).
const (
	// Success: the command did what was asked.
	Success = 0
	// General: an unclassified failure, including features not yet available
	// in this build.
	General = 1
	// Usage: the command line itself was wrong (flags, arguments, missing
	// confirmation).
	Usage = 2
	// Config: configuration files or profiles are invalid.
	Config = 3
	// Auth: no credential, an implausible credential, or the service
	// rejected the credential (HTTP 401).
	Auth = 4
	// NotFound: the resource does not exist or is retired (HTTP 404/410).
	NotFound = 5
	// Forbidden: the credential lacks permission (HTTP 403).
	Forbidden = 6
	// Conflict: the request conflicts with current state (HTTP 409, and a
	// publish whose target is already published with other access settings).
	Conflict = 7
	// InvalidInput: an operand or request the service (or the local gate,
	// for inputs that can never be valid) rejected as invalid.
	InvalidInput = 8
	// RateLimited: still rate limited after the transport's bounded retries
	// (HTTP 429).
	RateLimited = 9
	// ServerError: the service failed (HTTP 5xx other than 503) or answered
	// outside its contract.
	ServerError = 10
	// Unavailable: the service cannot be reached or is not serving this
	// surface (HTTP 503, network failures, timeouts, a service that does not
	// offer access requests yet), or the local TPM that protects device state
	// is not responding.
	Unavailable = 11
	// VerificationFailed: the response failed CRID-anchored verification.
	// Nothing was emitted; treat as tampering, not transience.
	VerificationFailed = 12
	// Interrupted: the run was canceled (SIGINT convention 128+2).
	Interrupted = 130
)

// usageError marks a command-line usage failure (exit 2).
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

// UsageError wraps err as a usage failure. The message is surfaced verbatim.
func UsageError(err error) error {
	if err == nil {
		return nil
	}
	return &usageError{err: err}
}

// invalidInputError keeps a customer-specific message while retaining the
// underlying service problem for diagnostics and request-id rendering.
type invalidInputError struct {
	message string
	cause   error
}

func (e *invalidInputError) Error() string { return e.message }
func (e *invalidInputError) Unwrap() error { return e.cause }

// UserMessage returns the operation-specific text that must win over the
// wrapped generic service problem during terminal rendering.
func (e *invalidInputError) UserMessage() string { return e.message }

// InvalidInputError marks a valid command whose operand is not supported by
// that operation. It maps to the stable InvalidInput exit code.
func InvalidInputError(message string, cause error) error {
	if cause == nil {
		cause = errors.New(message)
	}
	return &invalidInputError{message: message, cause: cause}
}

// notImplementedError marks a feature absent from this build (exit 1, by the
// table's General row: the command is valid, the capability just is not
// shipped yet).
type notImplementedError struct{ msg string }

func (e *notImplementedError) Error() string { return e.msg }

// NotImplemented returns the typed error for a stubbed capability.
func NotImplemented(msg string) error {
	return &notImplementedError{msg: msg}
}

// verificationError marks a fail-closed verification outcome (exit 12). The
// cause chain stays reachable so tests can match the SDK sentinels.
type verificationError struct {
	msg string
	err error
}

func (e *verificationError) Error() string { return e.msg }
func (e *verificationError) Unwrap() error { return e.err }

// VerificationError wraps cause as a fail-closed verification failure with a
// customer-facing message.
func VerificationError(msg string, cause error) error {
	return &verificationError{msg: msg, err: cause}
}

// FromError maps any error the CLI can return onto exactly one exit code.
// nil maps to Success.
func FromError(err error) int {
	if err == nil {
		return Success
	}

	// CLI-typed wrappers first: they were chosen deliberately at the site
	// that best knows the failure, including verification wrappers whose
	// cause chain may contain sentinels that would otherwise map elsewhere.
	var usage *usageError
	if errors.As(err, &usage) {
		return Usage
	}
	var invalidInput *invalidInputError
	if errors.As(err, &invalidInput) {
		return InvalidInput
	}
	var notImpl *notImplementedError
	if errors.As(err, &notImpl) {
		return General
	}
	var verification *verificationError
	if errors.As(err, &verification) {
		return VerificationFailed
	}

	switch {
	case errors.Is(err, context.Canceled):
		return Interrupted
	case errors.Is(err, context.DeadlineExceeded):
		return Unavailable
	case errors.Is(err, qurl.ErrTemporaryAccessLinksDisabled),
		// The local TPM exists but did not answer (busy, starting, timed out).
		// Open wraps this in ErrAgentStateEnvelope, whose Config row would tell
		// a script its setup is wrong; retrying is the remedy. It is checked
		// ahead of the host and qurl-go rows on purpose: a chain that also
		// carries one of those still exits retryable, because no setup change
		// can help until the TPM answers. It stays behind context.Canceled: a
		// TPM call the user interrupted is an interrupt (130).
		errors.Is(err, connectoragentstate.ErrTPMNotResponding):
		return Unavailable
	case errors.Is(err, qurl.ErrNoCRID), errors.Is(err, qurl.ErrCRIDMismatch):
		return VerificationFailed
	}

	if code, ok := cliSentinelCode(err); ok {
		return code
	}

	if code, ok := connectorSentinelCode(err); ok {
		return code
	}

	if code, ok := apiErrorCode(err); ok {
		return code
	}

	switch {
	case errors.Is(err, qurl.ErrInvalidClientConfig):
		return Config
	case errors.Is(err, qurl.ErrCredentialStateNotFound),
		errors.Is(err, qurl.ErrInsecureCredentialStatePermissions):
		return Auth
	case errors.Is(err, qurl.ErrInvalidResourceRequest),
		errors.Is(err, qurl.ErrInvalidPortalRequest),
		// A publisher name the service refused, or one that can never be valid.
		errors.Is(err, qurl.ErrInvalidPublisherName):
		return InvalidInput
	case errors.Is(err, qurl.ErrInvalidAPIResponse):
		return ServerError
	case isLocalCRIDReject(err):
		return InvalidInput
	case isNetworkError(err):
		return Unavailable
	case errors.Is(err, state.ErrAgentStateEnvelope):
		// Deliberately the last row before the default, and outside
		// connectorSentinelCode: Open's sealed branch wraps this sentinel around
		// every failure, including ones qurl-go classifies itself - a loose
		// directory mode is Auth on the plaintext branch and must stay Auth on
		// the sealed one. Reaching here means nothing more specific matched, so
		// the cause is what the sentinel names: the envelope cannot be opened as
		// selected, whose remedy is LAYERV_KEY_PROVIDER / LAYERV_LOCAL_KEY_FD or
		// the state directory (including moving aside TPM-sealed state this TPM
		// can no longer open), never the command line.
		return Config
	default:
		return General
	}
}

// hostConditionCode maps local host conditions ahead of every sentinel
// family (below only the CLI-typed wrappers and the early transient rows in
// FromError), matching output.RenderError, which renders them ahead of the
// connector taxonomy: their chains still carry whatever the connector
// wrapped, and the exit code agrees with the message. The one deliberate
// exception is a chain that also carries ErrTPMNotResponding: it exits
// Unavailable even where the message names the host condition, because no
// host change helps until the TPM answers. qurl-go's own permission refusals
// never become ErrUnsafeDirectory (ExplainUnsafeDirectory leaves them as they
// are), so a loose credential state mode stays Auth.
func hostConditionCode(err error) (int, bool) {
	switch {
	case errors.Is(err, state.ErrUnsafeDirectory):
		// The remedy is a local directory mode or state location: the
		// configuration row.
		return Config, true
	case errors.Is(err, connectordaemon.ErrUserServiceManagerUnavailable):
		// Like ErrRuntimeSupervision, the remedy is the supervision mode
		// (--foreground or --supervision external), not the command's operands.
		return Config, true
	default:
		return 0, false
	}
}

// cliSentinelCode maps the CLI's own sentinel families — operand
// assessment, credentials, configuration, and the consume layer — onto
// their exit codes.
func cliSentinelCode(err error) (int, bool) { //nolint:gocyclo // Keep the closed CLI sentinel-to-exit-code mapping in one boundary.
	// Host conditions precede every sentinel family; see hostConditionCode.
	if code, ok := hostConditionCode(err); ok {
		return code, true
	}
	switch {
	case errors.Is(err, accessrules.ErrUnlinked):
		return Forbidden, true
	case errors.Is(err, accessrules.ErrConflict):
		return Conflict, true
	case errors.Is(err, accessrules.ErrAccountMismatch), errors.Is(err, state.ErrAccessRulesFile):
		// Not Conflict: no reload helps. The remedy is local, the profile for
		// that deployment or moving the named file aside.
		return Config, true
	case errors.Is(err, accessrules.ErrRuleNotFound):
		return NotFound, true
	case errors.Is(err, accessrules.ErrAmbiguousRule):
		return Usage, true
	case errors.Is(err, accessrules.ErrDuplicateName), errors.Is(err, accessrules.ErrLibraryLimit), errors.Is(err, accessrules.ErrNewerRule):
		return InvalidInput, true

	case errors.Is(err, qurlapi.ErrDomainUnmapped):
		return NotFound, true
	case errors.Is(err, qurlapi.ErrDomainUnavailable):
		return Unavailable, true
	case errors.Is(err, qurlapi.ErrDomainLimited):
		return RateLimited, true
	case errors.Is(err, qurlapi.ErrAccountPort), errors.Is(err, qurlapi.ErrAccountEndpoint):
		return Config, true
	case errors.Is(err, qurlapi.ErrAccountDenied):
		return Auth, true
	case errors.Is(err, cridux.ErrTestIDOnProduction):
		return Usage, true
	case errors.Is(err, cridux.ErrUnusableID):
		return InvalidInput, true
	case errors.Is(err, consume.ErrPipedNeedsFile):
		// The invocation is wrong for its context (piped stdout, no --file):
		// a usage failure, remedied on the command line.
		return Usage, true
	case errors.Is(err, consume.ErrFileExists):
		// Overwrite refusal is the Conflict row of the §16.5 table: the
		// command and operand are both valid — the request conflicts with
		// state that already exists at the destination, exactly the shape
		// the HTTP 409 row describes, and --force is the caller's explicit
		// resolution. (Not InvalidInput: the path is a perfectly good path.)
		return Conflict, true
	case errors.Is(err, qurlapi.ErrPublishAccessConflict):
		// The service answers this with HTTP 400, which the status table would
		// read as invalid input. Nothing in the request is invalid: the target
		// is already published with the other privacy, and privacy cannot
		// change after creation. A request that conflicts with state which
		// already exists is the Conflict row, as for ErrFileExists above.
		return Conflict, true
	case errors.Is(err, qurlapi.ErrSignedIdentityUnsupported):
		return ServerError, true
	case errors.Is(err, qurlapi.ErrOriginHeaderMismatch):
		// The same 400 shape: publishing again does not change the origin
		// header of a resource that exists.
		return Conflict, true
	case errors.Is(err, qurlapi.ErrApprovedPersonNotFound):
		// A removal named a device id that no approved person has. The read
		// of the list that showed it answered 200, so no status says it: the
		// thing the command named is not there, which is the NotFound row.
		return NotFound, true
	case errors.Is(err, qurlapi.ErrAccessRequestsUnsupported):
		// The service has no access requests: their routes are missing, or
		// its answer does not have the setting. Nothing about the command is
		// wrong and no retyping helps. A service that is not serving this
		// surface is the Unavailable row, as it is for a deployment that does
		// not serve temporary access links. The route that told the client
		// answers 404, so this is checked before the status table, which
		// would call it not found.
		return Unavailable, true
	case errors.Is(err, consume.ErrLinkExpired):
		// Expiry that survived the one automatic refresh joins the
		// platform's gone family: the link no longer leads to content.
		return NotFound, true
	case errors.Is(err, consume.ErrLinkUnavailable), errors.Is(err, qurlapi.ErrAccountLoad),
		errors.Is(err, qurlapi.ErrAccountUnavailable), errors.Is(err, qurlapi.ErrAccountExchange):
		// The URL-bearing request or transport cause is intentionally removed,
		// but this remains a retryable reachability failure.
		return Unavailable, true
	case errors.Is(err, consume.ErrLinkFetch):
		// A freshly minted, verified link that then refuses to serve is the
		// service answering outside its contract.
		return ServerError, true
	case errors.Is(err, consume.ErrUnopenableLink):
		// A verified answer whose link is not a web URL is likewise the
		// service outside its contract — never handed to a launcher.
		return ServerError, true
	case errors.Is(err, consume.ErrAccessNotConfigured),
		errors.Is(err, consume.ErrAccessSettingsMismatch),
		errors.Is(err, consume.ErrUnsupportedCRIDVersion):
		// Direct downloads need deployment settings (QURL_DEPLOYMENT or the
		// build's own); absent or mismatched settings are the same remedy
		// class as the Hub trust triple below — fix the configuration, not
		// the command line.
		return Config, true
	case errors.Is(err, consume.ErrLinkVerification):
		// A link discarded by its local check is the same fail-closed
		// posture as CRID verification: nothing was fetched, nothing was
		// emitted — treat as tampering, not transience.
		return VerificationFailed, true
	case errors.Is(err, consume.ErrAccessDenied):
		// An authenticated platform refusal is the Forbidden row: command,
		// operand, and settings are all valid — access itself was declined.
		return Forbidden, true
	case errors.Is(err, consume.ErrAccessBusy):
		// The platform asked the caller to come back later: not serving
		// this request now — the Unavailable row.
		return Unavailable, true
	case errors.Is(err, consume.ErrCRIDNotFound), errors.Is(err, consume.ErrCRIDResourceClosed):
		// A link asked for with only a CRID. The one not-found answer, with or
		// without a device identity (ErrCRIDNotFoundNoDevice matches
		// ErrCRIDNotFound), and a closed resource join the platform's gone
		// family: the CRID does not lead to content.
		return NotFound, true
	case errors.Is(err, consume.ErrCRIDLinkUnavailable),
		errors.Is(err, consume.ErrCRIDLinkNoAnswer),
		errors.Is(err, consume.ErrCRIDPublisherOffline):
		// Not serving this request now, or not reachable: waiting is the
		// remedy. ErrCRIDLinkUnavailable is also what a refusal code outside
		// the request's own set becomes (consume.ClassifyCRIDLinkError), so
		// that answer exits with this code too.
		return Unavailable, true
	case errors.Is(err, consume.ErrCRIDLinkRateLimited):
		return RateLimited, true
	case errors.Is(err, consume.ErrCRIDLinkRequestRejected):
		// The service rejected the request itself as invalid.
		return InvalidInput, true
	case errors.Is(err, consume.ErrCRIDLinkRefused):
		// An answer that failed its check is discarded like any link that
		// fails CRID verification: nothing was opened, nothing was emitted.
		return VerificationFailed, true
	case errors.Is(err, auth.ErrNoCredential), errors.Is(err, auth.ErrInvalidKey):
		return Auth, true
	case errors.Is(err, auth.ErrDeviceEnrollmentScope):
		// The device credential exists but is the wrong kind for its
		// namespace; the supervisor rotates the state directory and enrolls
		// again, the same remedy as a rejected credential.
		return Auth, true
	case errors.Is(err, auth.ErrEnrollmentTokenFile):
		// Correct the supervisor's token file; preserve the device namespace.
		return Auth, true
	case errors.Is(err, auth.ErrCredentialConflict), errors.Is(err, auth.ErrDeviceAccountConflict):
		return Conflict, true
	case errors.Is(err, config.ErrInvalidProfileName),
		errors.Is(err, config.ErrConfigFile),
		errors.Is(err, config.ErrSecretInConfig):
		return Config, true
	default:
		return 0, false
	}
}

// connectorSentinelCode maps the native local-share lifecycle sentinels.
func connectorSentinelCode(err error) (int, bool) { //nolint:gocyclo // Keep the closed connector sentinel-to-exit-code mapping in one boundary.
	if code, ok := connectorResourceSentinelCode(err); ok {
		return code, true
	}
	switch {
	case errors.Is(err, connectordaemon.ErrAlreadyRunning), errors.Is(err, connectordaemon.ErrStateNamespaceMismatch):
		return Conflict, true
	case errors.Is(err, connectordaemon.ErrDirectEgressRequired):
		return Config, true
	case errors.Is(err, connectordaemon.ErrResourceGone):
		return NotFound, true
	case errors.Is(err, connectordaemon.ErrJobRefused), errors.Is(err, connectordaemon.ErrExternalDaemonNotRunning), errors.Is(err, connectordaemon.ErrStateNamespaceUnverified), errors.Is(err, connectordaemon.ErrNativeDaemonUnreachable):
		// The local daemon is another supervisor's process and it is not
		// serving: the Unavailable row, and the caller's cue to start it.
		return Unavailable, true
	case errors.Is(err, state.ErrRuntimeSupervision):
		// The namespace is supervised the other way; the remedy is the
		// --supervision setting, the Hub triple's configuration row.
		return Config, true
	case errors.Is(err, state.ErrLocalShareOwnerConflict):
		return Conflict, true
	case errors.Is(err, state.ErrLocalShareVersionUnsupported):
		return Config, true
	case errors.Is(err, state.ErrNoDefaultStateDir):
		return Config, true
	case errors.Is(err, hub.ErrConfig):
		// The QURL_CONNECTOR_HUB_* trust triple (or a dark build missing its
		// production pin) is configuration in the §16.5 sense even though it
		// lives in the environment: the config files row is the closest
		// remedy class, and Usage would wrongly blame the command line.
		return Config, true
	case errors.Is(err, sessionconfig.ErrConfig):
		return Config, true
	case errors.Is(err, qurl.ErrCredentialRecoveredAssignmentRefreshRequired):
		// Recovery already committed a new device credential. A nested refresh
		// cause must not relabel that completed transition as an authentication
		// failure; the saved runtime needs a later assignment refresh.
		return Unavailable, true
	case errors.Is(err, qurl.ErrDeviceCredentialMissing),
		errors.Is(err, qurl.ErrCredentialRecoveryRequired):
		return Auth, true
	case errors.Is(err, qurl.ErrEndpointNoReply):
		return Unavailable, true
	case errors.Is(err, qurl.ErrInvalidRegisterConfig):
		return Config, true
	case errors.Is(err, qurl.ErrAgentBindingPersistence),
		errors.Is(err, qurl.ErrAgentCompletionCandidatePersistence),
		errors.Is(err, qurl.ErrAgentSetupLock):
		return General, true
	case errors.Is(err, qurl.ErrKeyRejected),
		errors.Is(err, qurl.ErrBootstrapSetupKeyConsumed),
		errors.Is(err, qurl.ErrCompletionIdentityRejected):
		return Auth, true
	case errors.Is(err, qurl.ErrAgentIdentityConflict),
		errors.Is(err, qurl.ErrCompletionCredentialConflict):
		return Conflict, true
	case errors.Is(err, qurl.ErrRegistrationDisabled),
		errors.Is(err, qurl.ErrDeviceKeyQuotaExceeded):
		return Forbidden, true
	case errors.Is(err, qurl.ErrRegistrationRateLimited):
		return RateLimited, true
	case errors.Is(err, qurl.ErrRegistrationRecoveryRequired),
		errors.Is(err, qurl.ErrAssignmentTicketExpired),
		errors.Is(err, qurl.ErrCompletionUnavailable),
		errors.Is(err, qurl.ErrCompletionRecoveryRequired):
		return Unavailable, true
	case errors.Is(err, qurl.ErrRegistrationInvalidInput),
		errors.Is(err, qurl.ErrCompletionRequestRejected):
		return InvalidInput, true
	case errors.Is(err, qurl.ErrAssignmentTicketInvalid),
		errors.Is(err, qurl.ErrRegisterReplyMalformed),
		errors.Is(err, qurl.ErrRegistrationKeyKindDisallowed):
		return ServerError, true
	// qurl-go's enrollment/assignment taxonomy.
	case errors.Is(err, qurl.ErrAssignmentKeyRejected),
		errors.Is(err, qurl.ErrAssignmentBootstrapConsumed),
		errors.Is(err, qurl.ErrAssignmentIdentityRejected),
		errors.Is(err, qurl.ErrRecoveryCredentialRejected),
		errors.Is(err, qurl.ErrCredentialRecoveryIdentityRejected),
		errors.Is(err, qurl.ErrCredentialRecoveryExpired):
		// The enrollment token is this surface's credential, and all three of
		// these are the platform refusing the credential or the identity it
		// vouches for — the Auth row's "the service rejected the credential",
		// a stable authentication posture for scripts.
		return Auth, true
	case errors.Is(err, qurl.ErrCredentialRecoveryRevokeRequired),
		errors.Is(err, qurl.ErrCredentialRecoveryCandidateConflict):
		return Conflict, true
	case errors.Is(err, qurl.ErrCredentialRecoveryRequestRejected):
		return InvalidInput, true
	case errors.Is(err, qurl.ErrCredentialRecoveryRateLimited):
		return RateLimited, true
	case errors.Is(err, qurl.ErrCredentialRecoveryUnavailable),
		errors.Is(err, qurl.ErrCredentialReplacementUnavailable),
		errors.Is(err, qurl.ErrCredentialRecoveryAssignmentRequired),
		errors.Is(err, qurl.ErrCredentialRecoveryGrantRejected),
		errors.Is(err, qurl.ErrCredentialRecoveryRetryRequired):
		return Unavailable, true
	case errors.Is(err, qurl.ErrCredentialRecoveryInvalidResponse):
		return ServerError, true
	case errors.Is(err, qurl.ErrAssignmentRequestRejected):
		// 52205/52109 reject the request itself rather than the credential:
		// "an operand or request the service rejected as invalid" is the
		// InvalidInput row verbatim. Not Auth — the token can be perfectly
		// valid and simply belong to another Connector.
		return InvalidInput, true
	case errors.Is(err, qurl.ErrAssignmentRegistrationDisabled),
		errors.Is(err, qurl.ErrAssignmentQuotaExceeded):
		// Both are standing entitlement refusals: the platform will not do
		// this for this account, and no amount of waiting or retyping changes
		// it. Forbidden is the honest row. Quota deliberately does NOT take
		// RateLimited — that code tells a script the work will succeed if it
		// waits, which for a plan limit is false.
		return Forbidden, true
	case errors.Is(err, qurl.ErrAssignmentRateLimited):
		// Checked before the Unavailable family below because a recovery
		// error wraps its final cause: an exhausted budget whose last answer
		// was 52204 is exactly the RateLimited row's "still rate limited
		// after the transport's bounded retries".
		return RateLimited, true
	case errors.Is(err, qurl.ErrAssignmentUnavailable),
		errors.Is(err, qurl.ErrAssignmentReassignmentRequired),
		errors.Is(err, qurl.ErrAssignmentRecoveryRequired),
		errors.Is(err, qurl.ErrAssignmentLeaseExpired):
		// The platform could not place this Connector, or its assignment
		// lapsed and could not be renewed: "cannot be reached or is not
		// serving this surface".
		// ErrAssignmentLeaseExpired is matched here, before the invalid
		// response below, because Validate wraps an expired lease with both.
		return Unavailable, true
	case errors.Is(err, qurl.ErrAssignmentInvalidResponse):
		// An authenticated producer-contract violation is the service
		// "answered outside its contract" — the ServerError row, and terminal
		// by the SDK's own design.
		return ServerError, true
	default:
		return 0, false
	}
}

func connectorResourceSentinelCode(err error) (int, bool) {
	switch {
	case errors.Is(err, state.ErrConnectorResourceVerification):
		// An authenticated response contradicted the exact durable request or
		// the same Connector's accepted identity. No replacement was accepted.
		return VerificationFailed, true
	case errors.Is(err, state.ErrConnectorResourceStateConflict):
		// The authenticated response aliases a different Connector already in
		// this owner's durable state: valid identities in conflicting state.
		return Conflict, true
	case errors.Is(err, state.ErrConnectorResourceRetired):
		// A deleted Connector ID needs an explicit publish to authorize reuse;
		// an implicit native resource request cannot reclaim it.
		return Conflict, true
	case errors.Is(err, qurl.ErrInvalidNativeConnectorResourceRequest),
		errors.Is(err, qurl.ErrConnectorResourceRequestRejected):
		return InvalidInput, true
	case errors.Is(err, qurl.ErrConnectorResourceIdentityRejected):
		return Auth, true
	case errors.Is(err, qurl.ErrConnectorResourceEntitlementDenied),
		errors.Is(err, qurl.ErrConnectorResourceQuotaExceeded):
		return Forbidden, true
	case errors.Is(err, qurl.ErrConnectorResourceIdentityConflict):
		return Conflict, true
	case errors.Is(err, qurl.ErrConnectorResourceRateLimited):
		return RateLimited, true
	case errors.Is(err, qurl.ErrConnectorResourceUnavailable):
		return Unavailable, true
	case errors.Is(err, qurl.ErrInvalidNativeConnectorResourceResponse):
		return ServerError, true
	case errors.Is(err, state.ErrConnectorResourceState):
		// The local journal is corrupt or violates its security contract. Every
		// specific joined resource outcome takes priority above this fallback.
		return General, true
	default:
		return 0, false
	}
}

// apiErrorCode maps a typed qURL API error by status class, with the pinned
// code-level exceptions: the platform's "gone" family — 404 (both code
// spellings), 400 `revoked`, and 410 `resource_tombstoned` — all mean the
// resource can no longer be shared and all map to the not-found exit code; only the
// stderr message distinguishes them.
func apiErrorCode(err error) (int, bool) {
	var apiErr *qurlapi.Error
	if !errors.As(err, &apiErr) {
		return 0, false
	}
	switch {
	case apiErr.StatusCode == 400 && strings.EqualFold(apiErr.Code, "revoked"):
		return NotFound, true
	case apiErr.StatusCode == 401:
		return Auth, true
	case apiErr.StatusCode == 403:
		return Forbidden, true
	case apiErr.StatusCode == 404 || apiErr.StatusCode == 410:
		return NotFound, true
	case apiErr.StatusCode == 409:
		return Conflict, true
	case apiErr.StatusCode == 429:
		return RateLimited, true
	case apiErr.StatusCode == 503:
		return Unavailable, true
	case apiErr.StatusCode >= 500:
		return ServerError, true
	default:
		return InvalidInput, true
	}
}

// isLocalCRIDReject matches the crid package's closed reject vocabulary.
// These reach FromError only outside a verification context (verification
// wrapping is matched earlier and wins).
func isLocalCRIDReject(err error) bool {
	return errors.Is(err, crid.ErrCharset) ||
		errors.Is(err, crid.ErrLength) ||
		errors.Is(err, crid.ErrChecksum) ||
		errors.Is(err, crid.ErrNonCanonical) ||
		errors.Is(err, crid.ErrForbiddenVersion)
}

// isNetworkError matches transport-level failures: DNS, refused connections,
// timeouts surfaced as *url.Error by net/http.
func isNetworkError(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}
