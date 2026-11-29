package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	connectoragentstate "github.com/layervai/qurl-connector/pkg/agentstate"
	"github.com/layervai/qurl-go/qurl"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/layervai/qurl-integrations/apps/cli/internal/auth"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

// loginCmd validates a qURL account API key and consumes it to enroll this
// machine. The key is never accepted as a command-line argument or flag: argv
// leaks into shell history and process lists. It is read from a pipe or typed
// at a hidden prompt.
//
// Order matters and is pinned by tests: the key is validated first, then an
// X25519 device identity is registered through NHP, then the resulting device
// REST credential is checked against the same account.
//
// The --enrollment-token-file form is for a supervising app that mints the
// one-time enrollment token itself: no account key is read from anywhere, and
// the namespace is labeled externally supervised as part of the enrollment.
func loginCmd(opts *globalOpts) *cobra.Command {
	var enrollmentTokenFile, recoveryTokenFile string
	var anonymous bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Enroll this machine or repair its device credential",
		Long: `Enroll this machine for future qURL commands.

The key is read from standard input when piped, or typed at a hidden prompt
— never passed as an argument, so it stays out of shell history. Keys look
like lv_live_... (production) or lv_test_... (test).

The account API key is checked against the qURL service, then used once to
enroll a device identity. qurl stores the device identity and its restricted
credential in the owner-only native state directory. It does not store the
account API key.

In scripts and CI, set QURL_API_KEY for the same bootstrap. After enrollment,
ordinary commands use the stored device identity and do not read the account
key.

A supervising app that already holds a signed-in session can mint a one-time
enrollment token itself and pass it with --enrollment-token-file under
--supervision external. qurl then reads the token file once, only while
enrolling, and reads no account key from the environment or standard input.
The state directory must be sealed: LAYERV_KEY_PROVIDER=local-key with the
wrapping key on the inherited LAYERV_LOCAL_KEY_FD descriptor.

A supervising app without a signed-in account can instead pass --anonymous
under --supervision external with the same sealed key provider. qurl enrolls
an account-free device and refuses account key configuration. An existing
external identity is reopened, never replaced.

To repair a revoked credential in that same namespace, use --recovery-token-file
with a fresh same-owner sign-in capability. Recovery preserves the device identity
and requires an existing external namespace.`,
		Example: `  qurl login
  op read op://team/qurl/key | qurl login
  qurl login --enrollment-token-file /path/to/enrollment-token --supervision external
  qurl login --anonymous --supervision external -o json
  qurl login --recovery-token-file /path/to/capability --supervision external`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("recovery-token-file") {
				if anonymous || cmd.Flags().Changed("enrollment-token-file") {
					return exitcode.UsageError(errors.New("--recovery-token-file cannot be combined with --anonymous or --enrollment-token-file"))
				}
				return runExternalRecovery(cmd.Context(), opts, recoveryTokenFile)
			}
			if anonymous {
				if cmd.Flags().Changed("enrollment-token-file") {
					return exitcode.UsageError(errors.New("--anonymous cannot be combined with --enrollment-token-file"))
				}
				return runAnonymousExternalLogin(cmd.Context(), opts)
			}
			// An explicit token file, even an empty value, selects the
			// external form: it must never fall through to the key prompt.
			if cmd.Flags().Changed("enrollment-token-file") {
				return runExternalLogin(cmd.Context(), opts, enrollmentTokenFile)
			}
			// Enrollment writes the namespace's device identity: refuse the
			// wrong lifecycle contract before the key is even read.
			if err := opts.requireRuntimeSupervisionIfNamespace(); err != nil {
				return err
			}
			key, err := readSecret(opts, secretInput{prompt: "qURL API key (input hidden): ", missing: msgNoKeyProvided})
			if err != nil {
				return err
			}
			if err := auth.ValidateKeyShape(key); err != nil {
				return err
			}
			accountClient, err := opts.apiClient(key)
			if err != nil {
				return err
			}
			// Validate before native enrollment: a rejected key cannot create or
			// replace the machine identity.
			accountIdentity, err := accountClient.Me(cmd.Context())
			if err != nil {
				return err
			}
			client, deviceIdentity, err := opts.openRegisteredClient(cmd.Context(), accountClient, key, accountIdentity)
			if err != nil {
				return err
			}
			if client == nil || deviceIdentity == nil {
				return errors.New("registered-device enrollment returned no client identity")
			}
			opts.registeredClient = client
			opts.registeredIdentity = deviceIdentity
			opts.reconcileRulesAfterLink(cmd.Context())
			return opts.printer().Login(deviceIdentity)
		},
	}
	cmd.Flags().BoolVar(&anonymous, "anonymous", false, "enroll without an account in a sealed externally supervised namespace")
	cmd.Flags().StringVar(&enrollmentTokenFile, "enrollment-token-file", "", "enroll from a one-time enrollment token file written by a supervising app (requires --supervision external)")
	cmd.Flags().StringVar(&recoveryTokenFile, "recovery-token-file", "", "repair this device credential using a fresh sign-in recovery capability (requires --supervision external)")
	return cmd
}

// runExternalLogin enrolls this machine from a supervisor's one-time token
// file. Every precondition is checked on public metadata before the namespace
// is touched; the token itself is read only by the runtime's enrollment
// provider, so a warm namespace never opens the file.
func runExternalLogin(ctx context.Context, opts *globalOpts, tokenPath string) error {
	if opts.resolvedSupervision != connectorstate.RuntimeSupervisionExternal {
		return exitcode.UsageError(errors.New("--enrollment-token-file requires --supervision external (or " + connectorstate.EnvRuntimeSupervision + "=external)"))
	}
	if err := auth.ValidateExternalEnrollmentTokenPath(tokenPath); err != nil {
		return exitcode.UsageError(fmt.Errorf("--enrollment-token-file: %w", err))
	}
	if accountKeyConfigured(opts.lookupEnv) {
		return exitcode.UsageError(fmt.Errorf("--enrollment-token-file cannot be combined with %s or %s", auth.EnvAPIKey, auth.EnvAPIKeyFile))
	}
	if err := requireLocalKeyProvider(opts.lookupEnv, "--enrollment-token-file"); err != nil {
		return exitcode.UsageError(err)
	}
	stateDir, err := opts.resolveShareStateDir("")
	if err != nil {
		return err
	}
	client, deviceIdentity, err := opts.openNativeExternalRegisteredClient(ctx, stateDir, oneShotEnrollmentToken(tokenPath), nil)
	if err != nil {
		return err
	}
	opts.registeredClient = client
	opts.registeredIdentity = deviceIdentity
	opts.reconcileRulesAfterLink(ctx)
	return opts.printer().Login(deviceIdentity)
}

// accountKeyConfigured reports whether the environment carries account-key
// authority. External enrollment refuses it rather than ignoring it: a
// supervisor that sets both has crossed its own credential boundary.
func accountKeyConfigured(lookup func(string) (string, bool)) bool {
	for _, name := range []string{auth.EnvAPIKey, auth.EnvAPIKeyFile} {
		if value, present := lookup(name); present && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// requireLocalKeyProvider checks the sealed-state contract by public metadata
// only: the provider name and a plausible inherited descriptor number. The
// key bytes are read by the connector's provider, never here, and the
// descriptor value is never echoed.
func requireLocalKeyProvider(lookup func(string) (string, bool), subject string) error {
	provider, _ := lookup(connectoragentstate.EnvKeyProvider)
	if strings.ToLower(strings.TrimSpace(provider)) != connectoragentstate.KeyProviderLocalKey {
		return fmt.Errorf("%s requires %s=%s", subject, connectoragentstate.EnvKeyProvider, connectoragentstate.KeyProviderLocalKey)
	}
	if fd, _ := lookup(connectoragentstate.EnvLocalKeyFD); !validLocalKeyDescriptor(fd) {
		return fmt.Errorf("%s requires %s to name an inherited descriptor in bare decimal form (3 through %d, no leading zeros)", subject, connectoragentstate.EnvLocalKeyFD, maxLocalKeyDescriptor)
	}
	return nil
}

// validLocalKeyDescriptor accepts only a bare decimal descriptor number at or
// above 3: stdio can never carry the wrapping key.
func validLocalKeyDescriptor(raw string) bool {
	if raw == "" || strings.IndexFunc(raw, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return false
	}
	// The point of this gate is a crisp usage error before the namespace is
	// touched, so it rejects what cannot be an inherited descriptor: a padded
	// number ("0003") and one past any plausible rlimit. 0, 1 and 2 are the
	// standard streams, which a supervisor must not hand over as the key.
	if len(raw) > 1 && raw[0] == '0' {
		return false
	}
	fd, err := strconv.Atoi(raw)
	return err == nil && fd >= 3 && fd <= maxLocalKeyDescriptor
}

// maxLocalKeyDescriptor bounds the accepted LAYERV_LOCAL_KEY_FD. It is well
// above any per-process descriptor limit a supervisor runs under and well
// below the values a typo produces.
const maxLocalKeyDescriptor = 1 << 20

// secretInput says how readSecret asks for one secret.
type secretInput struct {
	// prompt is written to stderr before a hidden terminal read.
	prompt string
	// missing is the usage error for empty input.
	missing string
	// exact keeps the secret as it was given, less its line ending. Without
	// it, surrounding white space is trimmed. A secret that is compared
	// byte for byte elsewhere, such as an origin header value, must not be
	// changed silently: its own check refuses surrounding space instead.
	exact bool
}

// readSecret reads a secret from piped stdin (its first line) or an
// interactive hidden prompt. It never echoes and never hangs: piped-but-empty
// input is an error, not a wait. The secret never appears in an error.
func readSecret(opts *globalOpts, in secretInput) (string, error) {
	clean := strings.TrimSpace
	if in.exact {
		clean = func(s string) string { return strings.TrimSuffix(s, "\r") }
	}
	if !opts.streams.InIsTTY {
		scanner := bufio.NewScanner(opts.streams.In)
		if scanner.Scan() {
			if secret := clean(scanner.Text()); secret != "" {
				return secret, nil
			}
		}
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", exitcode.UsageError(errors.New(in.missing))
	}

	if _, err := fmt.Fprint(opts.streams.Err, in.prompt); err != nil {
		return "", err
	}
	readHidden := opts.readHidden
	if readHidden == nil {
		readHidden = readTerminalHidden
	}
	secretBytes, err := readHidden()
	if _, printErr := fmt.Fprintln(opts.streams.Err); printErr != nil {
		return "", printErr
	}
	if err != nil {
		return "", fmt.Errorf("read hidden input: %w", err)
	}
	secret := clean(string(secretBytes))
	if secret == "" {
		return "", exitcode.UsageError(errors.New(in.missing))
	}
	return secret, nil
}

// readTerminalHidden reads one line from the terminal without echo.
// term.ReadPassword needs a real terminal fd, so the hidden read bypasses the
// injected opts.streams.In that selected this branch (via InIsTTY); it is
// reachable only on a real TTY, where os.Stdin is the stream the injector
// wrapped anyway. It reads one byte at a time, so a line typed after it, such
// as a name prompted for next, is left for the next reader.
func readTerminalHidden() ([]byte, error) {
	return term.ReadPassword(int(os.Stdin.Fd()))
}

// runAnonymousExternalLogin enrolls an account-free device into an externally
// supervised namespace; an existing external identity is reopened, never
// replaced.
func runAnonymousExternalLogin(ctx context.Context, opts *globalOpts) error {
	if opts.resolvedSupervision != connectorstate.RuntimeSupervisionExternal {
		return exitcode.UsageError(errors.New("--anonymous requires --supervision external (or " + connectorstate.EnvRuntimeSupervision + "=external)"))
	}
	if accountKeyConfigured(opts.lookupEnv) {
		return exitcode.UsageError(errors.New("--anonymous cannot be combined with account API key configuration"))
	}
	if err := requireLocalKeyProvider(opts.lookupEnv, "--anonymous"); err != nil {
		return exitcode.UsageError(err)
	}
	stateDir, err := opts.resolveShareStateDir("")
	if err != nil {
		return err
	}
	var enrolled atomic.Bool
	enroll := func(ctx context.Context, request qurl.AgentEnrollmentCredentialRequest) (string, error) {
		enrolled.Store(true)
		return qurl.AnonymousEnrollmentCredential(ctx, request)
	}
	// The recovery provider stays wired but always fails: account keys were
	// rejected above, so an accountless device can never acquire recovery
	// authority.
	recovery := func(context.Context) (string, error) { return "", auth.ErrExternalAnonymousRecovery }
	client, identity, err := opts.openNativeExternalRegisteredClient(ctx, stateDir, enroll, recovery)
	if err != nil {
		return err
	}
	opts.registeredClient, opts.registeredIdentity = client, identity
	// The note follows a successful open in which the runtime requested an
	// enrollment credential. TODO(upstream-contract): the connector runtime
	// owns the promise that a warm namespace never requests one.
	printer := opts.printer()
	if enrolled.Load() && !opts.quiet {
		printer.Notef("%s", msgAnonymousSupervisedDevice)
	}
	return printer.Login(identity)
}

// runExternalRecovery is an intentional supervisor operation. It never grants
// enrollment authority or initializes a missing device namespace.
func runExternalRecovery(ctx context.Context, opts *globalOpts, tokenPath string) error {
	if opts.resolvedSupervision != connectorstate.RuntimeSupervisionExternal {
		return exitcode.UsageError(errors.New("--recovery-token-file requires --supervision external"))
	}
	// Windows enrollment supports token files; this recovery handoff is Unix-only.
	if runtime.GOOS == "windows" {
		return exitcode.UsageError(errors.New("--recovery-token-file is unsupported on this platform"))
	}
	if err := auth.ValidateExternalEnrollmentTokenPath(tokenPath); err != nil {
		return exitcode.UsageError(fmt.Errorf("--recovery-token-file: %w", err))
	}
	if accountKeyConfigured(opts.lookupEnv) {
		return exitcode.UsageError(errors.New("--recovery-token-file cannot be combined with an account API key"))
	}
	if err := requireLocalKeyProvider(opts.lookupEnv, "--recovery-token-file"); err != nil {
		return exitcode.UsageError(err)
	}
	dir, err := opts.resolveShareStateDir("")
	if err != nil {
		return err
	}
	if err := connectorstate.RequireRuntimeSupervision(dir, connectorstate.RuntimeSupervisionExternal); err != nil {
		return err
	}
	// TODO(upstream-contract): the connector caches the inherited wrapping key
	// after this completeness check consumes its descriptor; runtime open reuses it.
	if _, err := readLocalDeviceIdentity(ctx, dir); err != nil {
		return err
	}
	// TODO(upstream-contract): the connector resumes pending recovery during
	// runtime open, before the owner and credential guards read Handoff.
	provider := oneShotEnrollmentToken(tokenPath)
	recovery := func(ctx context.Context) (string, error) {
		return provider(ctx, qurl.AgentEnrollmentCredentialRequest{})
	}
	client, identity, err := opts.openNativeExternalRegisteredClient(ctx, dir, nil, recovery)
	if err != nil {
		return err
	}
	opts.registeredClient, opts.registeredIdentity = client, identity
	return opts.printer().Recovered(identity)
}
