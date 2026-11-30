package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	connectoragentstate "github.com/layervai/qurl-connector/pkg/agentstate"
	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	qurl "github.com/layervai/qurl-go/qurl"
	"github.com/spf13/cobra"

	"github.com/layervai/qurl-integrations/apps/cli/internal/agentskill"
	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/auth"
	"github.com/layervai/qurl-integrations/apps/cli/internal/config"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/agent"
	connectordaemon "github.com/layervai/qurl-integrations/apps/cli/internal/connector/daemon"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/hub"
	"github.com/layervai/qurl-integrations/apps/cli/internal/connector/sessionconfig"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/consume"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
	"github.com/layervai/qurl-integrations/apps/cli/internal/output"
)

const (
	listCommandName = "list"
	httpURLScheme   = "http"
	httpsURLScheme  = "https"
)

// globalOpts carries flag values, injected process context, and the settings
// resolved from the flag > env > profile > default precedence chain.
type globalOpts struct {
	// Flag-bound.
	endpoint  string
	format    string
	quiet     bool
	colorMode string
	verbose   bool
	profile   string
	// shareGroupMode is bound by `daemon run --share-group-mode`; every other
	// command resolves the mode from the environment, profile, or default.
	shareGroupMode string
	// Optional trust settings for an explicitly managed daemon process.
	tunnelCAFile     string
	tunnelServerName string
	// supervision is the persistent --supervision flag: who owns the sharing
	// daemon's process for the state namespace a command addresses.
	supervision string

	version string

	// Injected process context; tests override via root options.
	streams   *output.Streams
	lookupEnv func(string) (string, bool)
	// userHomeDir is the home directory where noteOutdatedSkill looks for a
	// saved copy of the qURL agent skill. Nil means the CLI does not look,
	// and newRoot leaves it nil: only Main sets it, so no test reads the
	// home directory of the person who runs the suite.
	userHomeDir  func() (string, error)
	configDir    string
	now          func() time.Time
	sleep        func(time.Duration)
	newRequestID func() string
	// openBrowser launches the user's browser at an already-verified link;
	// tests inject a recorder so no real browser ever starts under test.
	openBrowser func(ctx context.Context, link string) error
	// readHidden reads one line from the terminal without echo, for a
	// secret typed at a prompt; tests inject the typed text.
	readHidden func() ([]byte, error)
	// Browser authentication is injected separately from command wiring tests.
	signInAccount func(context.Context, *qurlapi.Config, func(context.Context, string) error) (string, error)
	signInAdmin   func(context.Context, *qurlapi.Config, func(context.Context, string) error, []string) (string, error)
	// httpClient is the HTTP client every qURL API client sends with. Nil is
	// the production default; the test harness injects one that refuses a
	// request to any host other than this machine.
	httpClient *http.Client
	// enterPortalGrant asks the qURL platform for direct access to an
	// already-verified link and retains both its application authorization and
	// acknowledged lifetime. Tests always inject (the harness refuses by
	// default), so no hermetic test sends a real access request.
	enterPortalGrant func(ctx context.Context, link string) (consume.AccessGrant, error)
	verifyLink       func(ctx context.Context, link, expectedCRID string) error
	// cridLinkOffered reports whether this machine can ask for a link with
	// only a CRID at all: offered, not offered (false and no error), or set
	// up wrongly (an error). It needs no CRID, sends nothing and creates
	// nothing. Only `qurl get` calls it, before requestCRIDLink and
	// requestCRIDLinkAsDevice. Tests always inject (the harness answers "not
	// offered", as the shipped deployment does).
	cridLinkOffered func() (bool, error)
	// requestCRIDLink asks the service for a link with only a CRID, through
	// the SDK, and returns the SDK's answer unchanged. It uses no device
	// identity and creates none. Only `qurl get` calls it, and only after
	// cridLinkOffered said the request is offered. Tests always inject (the
	// harness fails a test that reaches it without an answer), so no hermetic
	// test sends a real request.
	requestCRIDLink func(ctx context.Context, resourceCRID string) (*qurl.CRIDLink, error)
	// requestCRIDLinkAsDevice asks the service for a link as this registered
	// device, through the SDK, and returns the SDK's answer unchanged. The SDK
	// sends a first request under a random key. Only when that one is
	// answered "not found" does it call deviceKey, once, and send a second
	// request under the key deviceKey returned. That key is then the SDK's:
	// the SDK wipes it. Only `qurl get` calls this, after cridLinkOffered said
	// the request is offered. Tests always inject (the harness fails a test
	// that reaches it without an answer), so no hermetic test sends a real
	// request.
	requestCRIDLinkAsDevice func(ctx context.Context, deviceKey qurl.DeviceKeySource, resourceCRID string) (*qurl.CRIDLink, error)
	// readDeviceKey returns this device's static private key for
	// requestCRIDLinkAsDevice, or no key and one fixed word for the reason.
	// It only reads the device state: it creates nothing, changes nothing,
	// takes no lock and sends nothing. Only `qurl get` uses it, and only
	// where the request is offered. It is not called before the request: the
	// SDK calls it, through deviceKeyOnDemand, when it needs the key. Nil is
	// the production reader, which is safe in a hermetic test: it reads a
	// file in the test's own state directory.
	readDeviceKey func(ctx context.Context) ([]byte, connectorstate.NoDeviceKey)
	// linkTimeoutBeforeShare is the time limit of a link request that is
	// followed by a share request when it gives no link. Zero means
	// cridLinkTimeoutBeforeShare, and production leaves it zero. A test sets
	// a short limit, so it can let the limit run out without a wait of ten
	// seconds.
	linkTimeoutBeforeShare time.Duration
	// linkSite returns the origin of the site where a person opens a resource
	// in a browser with only its CRID, or the empty string when this install
	// does not know it for its deployment. It reads settings only: it sends
	// nothing and never fails a command. Publish and `qurl requests --on` use
	// it to print the address a publisher sends to people.
	linkSite func() string

	// redirectFRPLogs rebinds the FRP library's process-global logger to this
	// invocation's stderr (production default). The cmd test binary injects a
	// no-op and pins the global once in TestMain instead, because its
	// in-process tunnel server logs through the same global concurrently.
	redirectFRPLogs      func()
	loadLocalShares      func(context.Context) ([]connectorstate.LocalShare, error)
	readLocalShares      func(context.Context, string) ([]connectorstate.LocalShare, bool, error)
	openShareRegistry    func(string) (localShareRegistry, error)
	newShareDaemon       func(string, string) (shareDaemonController, error)
	preflightTarget      func(context.Context, string, int) error
	resolveShareStateDir func(string) (string, error)
	pendingTermsNotice   string
	termsNoticeHandled   bool
	saveTermsNotice      func()
	resolveLocalResource localResourceResolver
	resolveHubBootstrap  func() (qurl.HubBootstrap, error)
	resolveSessionConfig func(string) (connectorshare.NativeSessionOperationAuthority, error)
	runForegroundDaemon  func(context.Context, *globalOpts, string, string) error
	sharingWaitLimit     time.Duration
	// backgroundShareGOOS is the platform contract used by lifecycle commands.
	// Production pins it to runtime.GOOS; hermetic tests inject darwin so they
	// can exercise the daemon control plane on every CI runner without enabling
	// unsupported production paths.
	backgroundShareGOOS string
	// keyStorageNoticeGOOS selects the TPM sealing notice's wording.
	// Production pins it to runtime.GOOS; it is separate from
	// backgroundShareGOOS, which tests set to darwin for the daemon control
	// plane. Empty skips the notice.
	keyStorageNoticeGOOS string

	// openAPIClient is the hermetic command-test seam. Production leaves it
	// nil and opens the persisted registered-device client below.
	openAPIClient func(context.Context) (qurlapi.Client, error)
	// openRegisteredClient is the login/bootstrap seam. Production uses the
	// native NHP registration path; command tests inject a platform-only
	// client because their mock server does not implement NHP.
	openRegisteredClient func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error)
	openNativeRuntime    func(context.Context, connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error)
	registeredClient     qurlapi.Client
	registeredIdentity   *qurlapi.Identity
	nativeRuntime        registeredNativeRuntime
	// nativeStateStore is the store nativeRuntime handed off when the device
	// client was built. whoami reads the device public key from it.
	nativeStateStore qurl.AgentStateStore
	// nativeStateDir is the state directory nativeStateStore was opened in, so
	// whoami describes exactly that namespace.
	nativeStateDir      string
	warnedCleartextAuth bool
	accountAPIKeyAuth   bool

	// Resolved in PersistentPreRunE.
	resolved           bool
	resolvedEndpoint   string
	resolvedFormat     output.Format
	outColor           bool
	errColorOn         bool
	ascii              bool
	profileConnectorID string
	// resolvedShareGroupMode is the session group mode the daemon runs in and
	// the per-user job definition carries.
	resolvedShareGroupMode connectordaemon.GroupMode
	// resolvedSupervision is the lifecycle contract every mutating command
	// checks against the namespace's policy marker before it acts.
	resolvedSupervision connectorstate.RuntimeSupervision
	// resolvedClientProduct is the validated QURL_CLIENT_PRODUCT, or empty. It
	// is set by resolveSettings, so build API configs only after it has run.
	resolvedClientProduct         string
	resolvedClientProductExplicit bool
}

// rootOption is a test hook for injecting process context.
type rootOption func(*globalOpts)

type registeredNativeRuntime interface {
	Handoff() (qurl.AgentStateStore, error)
	RecoverCredentialAfterDeviceAuthorizationFailure(context.Context, int, string, func(context.Context) (string, error)) error
	Close() error
}

// Main wires the real process context and runs the CLI. It returns the exit
// code; main() is the only caller of os.Exit. SIGTERM joins the interrupt set
// for the foreground daemon and supervised invocations; on Windows the extra
// signal is simply never delivered.
func Main(version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root, opts := newRoot(version, output.Detect(), lookForSavedSkill)
	if command, _, err := root.Find(os.Args[1:]); err == nil {
		for current := command; current != nil; current = current.Parent() {
			if current.Name() == daemonCommandName {
				// Include daemon subcommands while keeping normal command diagnostics unchanged.
				slog.SetDefault(slog.New(slog.NewTextHandler(opts.streams.Err, nil)))
				break
			}
		}
	}
	return run(ctx, root, opts)
}

// run executes the tree, renders any error to stderr, and maps it to the one
// exit code. A cancellation the user caused (Ctrl-C / SIGTERM) keeps the
// Interrupted exit code but renders no error anatomy: the interrupt was the
// user's own act.
func run(ctx context.Context, root *cobra.Command, opts *globalOpts) int {
	// The connector reports a group- or other-writable directory only as
	// text; name the directory and its remedy once, for rendering and the exit
	// code alike. A qURL service response that itself carries the phrase is
	// left as it is; an unrelated API error joined onto a local refusal (for
	// example a failed compensation after the job install) is not a reason to
	// hide the local remedy.
	err := root.ExecuteContext(ctx)
	if err == nil && versionFlagGiven(root) {
		// cobra answers --version itself, before any command runs.
		opts.noteOutdatedSkill()
	}
	if apiErr := (*qurlapi.Error)(nil); !errors.As(err, &apiErr) || !connectorstate.MentionsUnsafeDirectory(apiErr.Error()) {
		err = connectorstate.ExplainUnsafeDirectory(err)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		output.RenderError(opts.streams.Err, err, opts.errColor())
	}
	if closeErr := opts.closeAPIClient(); closeErr != nil {
		// The command has already completed. Process exit releases remaining OS
		// handles, so native-runtime teardown cannot reverse a successful remote
		// or lifecycle operation. Keep the diagnostic without changing its exit.
		opts.printer().Warnf("local native-state cleanup reported a problem: %v", closeErr)
	}
	return exitcode.FromError(err)
}

// newRoot builds the v2 command tree.
func newRoot(version string, streams *output.Streams, options ...rootOption) (*cobra.Command, *globalOpts) {
	opts := &globalOpts{
		version:              version,
		streams:              streams,
		lookupEnv:            os.LookupEnv,
		now:                  time.Now,
		backgroundShareGOOS:  runtime.GOOS,
		keyStorageNoticeGOOS: runtime.GOOS,
		signInAccount:        qurlapi.SignInAccount,
		signInAdmin:          qurlapi.SignInAccountForManagement,
	}
	for _, opt := range options {
		opt(opts)
	}
	opts.applyDefaults()

	cmd := &cobra.Command{
		Use:   "qurl",
		Short: "Publish, share, and manage qURL resources by CRID",
		Long: `Publish a local app or remote URL as a protected qURL resource, then use
its CRID to open it when access is authorized.

A CRID is a permanent resource ID. "qurl share" and "qurl get" turn it into a
short-lived access link using this device's identity. They work on the
resource owner's devices and, for a private resource, on the devices the
publisher allowed; any other device gets "not found".

Publish without an account or API key. qurl creates and stores a device identity
automatically. Use "qurl account setup" to enable recovery and other devices.
Existing accounts can still use "qurl login" or QURL_API_KEY for enrollment.`,
		Example: "  qurl publish http://127.0.0.1:3000\n" +
			"  qurl get " + exampleCRID + "\n" +
			"  qurl publish https://api.example.com/reports --name \"Reports API\"",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			// A retired verb that a command declares in SuggestFor (or a close
			// misspelling) names its replacement instead of the generic hint.
			if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
				return exitcode.UsageError(fmt.Errorf("unknown command %q — did you mean `qurl %s`?", args[0], suggestions[0]))
			}
			return exitcode.UsageError(fmt.Errorf("unknown command %q — run `qurl --help` for the command list", args[0]))
		},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			// Task Scheduler starts `daemon run` directly. Redirect before
			// settings resolution so a malformed profile or environment value is
			// present in the durable log on the first background start.
			if cmd.Name() == "run" && cmd.Parent() != nil && cmd.Parent().Name() == daemonCommandName {
				stdoutPath, err := cmd.Flags().GetString("job-stdout-log")
				if err != nil {
					return err
				}
				stderrPath, err := cmd.Flags().GetString("job-stderr-log")
				if err != nil {
					return err
				}
				if err := redirectDaemonJobOutput(stdoutPath, stderrPath, opts.streams); err != nil {
					return err
				}
			}
			if skipsSettings(cmd) {
				return nil
			}
			return opts.resolveSettings()
		},
	}

	flags := cmd.PersistentFlags()
	flags.StringVar(&opts.endpoint, "endpoint", "", "qURL API endpoint (default "+config.DefaultEndpoint+")")
	flags.StringVarP(&opts.format, "output", "o", "", "output format: text or json (default text)")
	flags.BoolVarP(&opts.quiet, "quiet", "q", false, "print only the primary value, one per line")
	flags.StringVar(&opts.colorMode, "color", "", "colorize output: auto, always, or never (default auto)")
	flags.BoolVarP(&opts.verbose, "verbose", "v", false, "print request diagnostics on stderr")
	flags.StringVar(&opts.profile, "profile", "", "configuration profile name")
	flags.StringVar(&opts.supervision, "supervision", "", "who runs the sharing daemon: native (qURL manages a background job) or external (another program runs qurl daemon run) (default native)")

	cmd.SetOut(streams.Out)
	cmd.SetErr(streams.Err)
	cmd.SetIn(streams.In)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return exitcode.UsageError(err)
	})

	cmd.AddCommand(
		accountCmd(opts),
		apiKeysCmd(opts),
		webhooksCmd(opts),
		domainsCmd(opts),
		accessCodesCmd(opts),
		batchCmd(opts),
		rulesCmd(opts),
		publishCmd(opts),
		shareCmd(opts),
		grantsCmd(opts),
		consumerAccessCmd(opts),
		paymentsCmd(opts),
		requestsCmd(opts),
		approveCmd(opts),
		denyCmd(opts),
		getCmd(opts),
		listCmd(opts),
		shareStartCmd(opts),
		shareStopCmd(opts),
		shareRestartCmd(opts),
		shareStatusCmd(opts),
		shareInspectCmd(opts),
		deleteCmd(opts),
		daemonCmd(opts),
		loginCmd(opts),
		whoamiCmd(opts),
		publisherCmd(opts),
		previewCmd(opts),
		originHeaderCmd(opts),
		identityCmd(opts),
		requestCmd(opts),
		versionCmd(opts),
		completionCmd(),
		docsCmd(),
	)

	return cmd, opts
}

// nativeShareDaemon builds the production per-user background-job controller
// for one state directory.
func (o *globalOpts) nativeShareDaemon(stateDir, logDir string) (shareDaemonController, error) {
	controller, err := connectordaemon.NewJobController(
		stateDir, logDir, o.version, o.resolvedEndpoint, o.resolvedShareGroupMode, o.resolvedSupervision, o.resolveHubBootstrap, o.lookupEnv,
	)
	if err != nil {
		return nil, err
	}
	controller.ClientProduct = o.resolvedClientProduct
	controller.ClientProductExplicit = o.resolvedClientProductExplicit
	return controller, nil
}

// applyLinkDefaults wires the link operations the SDK performs to one opener
// over this invocation's environment: verifying a link, asking the platform
// for access to one, and asking for one with only a CRID or as this device,
// which has a check of its own for whether it can be asked here at all. It
// also wires the read of the device key that the request as this device
// takes.
func (o *globalOpts) applyLinkDefaults() {
	opener := &consume.AccessOpener{LookupEnv: o.lookupEnv}
	if o.verifyLink == nil {
		o.verifyLink = opener.Verify
	}
	if o.enterPortalGrant == nil {
		o.enterPortalGrant = opener.Grant
	}
	if o.cridLinkOffered == nil {
		o.cridLinkOffered = opener.CRIDLinkOffered
	}
	if o.requestCRIDLink == nil {
		o.requestCRIDLink = opener.RequestCRIDLink
	}
	if o.requestCRIDLinkAsDevice == nil {
		o.requestCRIDLinkAsDevice = opener.RequestCRIDLinkAsDevice
	}
	if o.readDeviceKey == nil {
		o.readDeviceKey = o.readDeviceStaticPrivateKey
	}
	if o.linkSite == nil {
		o.linkSite = func() string {
			if o.resolvedEndpoint != "" && !o.productionEndpoint() {
				lookup := o.lookupEnv
				if lookup == nil {
					lookup = os.LookupEnv
				}
				path, _ := lookup(qurl.EnvDeploymentPath)
				if strings.TrimSpace(path) == "" {
					return ""
				}
			}
			return opener.LinkSite()
		}
	}
}

func (o *globalOpts) applyDefaults() {
	if o.configDir == "" {
		o.configDir = config.DefaultDir()
	}
	if o.openBrowser == nil {
		launcher := &consume.Launcher{LookupEnv: o.lookupEnv, GOOS: runtime.GOOS}
		o.openBrowser = launcher.Open
	}
	if o.readHidden == nil {
		o.readHidden = readTerminalHidden
	}
	o.applyLinkDefaults()
	if o.redirectFRPLogs == nil {
		o.redirectFRPLogs = func() { redirectFRPLogsToStderr(o) }
	}
	if o.runForegroundDaemon == nil {
		o.runForegroundDaemon = runShareDaemon
	}
	if o.resolveShareStateDir == nil {
		o.resolveShareStateDir = connectorstate.ResolveDir
	}
	if o.loadLocalShares == nil {
		o.loadLocalShares = func(ctx context.Context) ([]connectorstate.LocalShare, error) {
			dir, err := o.resolveShareStateDir("")
			if err != nil {
				return nil, err
			}
			shares, _, err := connectorstate.ReadLocalSharesIfPresent(ctx, dir)
			return shares, err
		}
	}
	if o.readLocalShares == nil {
		o.readLocalShares = connectorstate.ReadLocalSharesIfPresent
	}
	if o.openShareRegistry == nil {
		o.openShareRegistry = func(dir string) (localShareRegistry, error) {
			return connectorstate.OpenLocalShareRegistry(dir)
		}
	}
	if o.newShareDaemon == nil {
		o.newShareDaemon = o.nativeShareDaemon
	}
	if o.preflightTarget == nil {
		o.preflightTarget = preflightLocalTarget
	}
	if o.resolveLocalResource == nil {
		o.resolveLocalResource = resolveLocalPublishResource
	}
	if o.resolveHubBootstrap == nil {
		o.resolveHubBootstrap = hub.Bootstrap
	}
	if o.resolveSessionConfig == nil {
		o.resolveSessionConfig = sessionconfig.Resolve
	}
	if o.sharingWaitLimit <= 0 {
		o.sharingWaitLimit = 30 * time.Second
	}
	if o.openRegisteredClient == nil {
		o.openRegisteredClient = o.openNativeRegisteredClient
	}
	if o.openNativeRuntime == nil {
		o.openNativeRuntime = func(ctx context.Context, cfg connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
			return connectorshare.OpenNativeRuntime(ctx, cfg)
		}
	}
}

// resolveSettings applies the precedence chain (flag > env > profile >
// default) once per invocation and validates enum-valued settings.
func (o *globalOpts) resolveSettings() error {
	profile := o.profile
	if profile == "" {
		if v, ok := o.lookupEnv("QURL_PROFILE"); ok {
			profile = v
		}
	}
	cfg, err := config.LoadProfile(o.configDir, profile)
	if err != nil {
		return err
	}

	o.resolvedEndpoint = config.Resolve(o.endpoint, "QURL_ENDPOINT", o.lookupEnv, cfg.Endpoint, config.DefaultEndpoint)

	format := config.Resolve(o.format, "QURL_OUTPUT", o.lookupEnv, cfg.Output, string(output.FormatText))
	o.resolvedFormat = output.Format(format)
	if !output.ValidFormat(o.resolvedFormat) {
		return exitcode.UsageError(fmt.Errorf("invalid output format %q: must be %q or %q", format, output.FormatText, output.FormatJSON))
	}

	colorMode := config.Resolve(o.colorMode, "QURL_COLOR", o.lookupEnv, cfg.Color, output.ColorAuto)
	if colorMode != output.ColorAuto && colorMode != output.ColorAlways && colorMode != output.ColorNever {
		return exitcode.UsageError(fmt.Errorf("invalid color mode %q: must be auto, always, or never", colorMode))
	}
	o.outColor = output.ResolveColor(colorMode, o.lookupEnv, o.streams.OutIsTTY)
	o.errColorOn = output.ResolveColor(colorMode, o.lookupEnv, o.streams.ErrIsTTY)
	o.ascii = output.ResolveASCII(o.lookupEnv)
	o.profileConnectorID = cfg.ConnectorID

	shareGroupMode := config.Resolve(o.shareGroupMode, connectordaemon.GroupModeEnv, o.lookupEnv, cfg.ShareGroupMode, string(connectordaemon.DefaultGroupMode))
	groupMode, err := connectordaemon.ParseGroupMode(shareGroupMode)
	if err != nil {
		return exitcode.UsageError(err)
	}
	o.resolvedShareGroupMode = groupMode

	supervision := config.Resolve(o.supervision, connectorstate.EnvRuntimeSupervision, o.lookupEnv, cfg.DaemonSupervision, string(connectorstate.DefaultRuntimeSupervision))
	mode, err := connectorstate.ParseRuntimeSupervision(supervision)
	if err != nil {
		return exitcode.UsageError(err)
	}
	o.resolvedSupervision = mode
	o.resolvedClientProduct = o.resolveClientProduct()
	o.resolved = true
	return nil
}

// requireRuntimeSupervision refuses to mutate a namespace whose supervision
// policy does not match this invocation's setting, so a native qurl never
// installs a job over an external supervisor's daemon and an external one
// never adopts a natively managed namespace.
func (o *globalOpts) requireRuntimeSupervision(stateDir string) error {
	return connectorstate.RequireRuntimeSupervision(stateDir, o.resolvedSupervision)
}

// requireRuntimeSupervisionIfNamespace applies requireRuntimeSupervision to
// the default namespace and tolerates a host without one: a command that
// only changes cloud state must still work there.
func (o *globalOpts) requireRuntimeSupervisionIfNamespace() error {
	stateDir, err := o.resolveShareStateDir("")
	if errors.Is(err, connectorstate.ErrNoDefaultStateDir) {
		return nil
	}
	if err != nil {
		return err
	}
	return o.requireRuntimeSupervision(stateDir)
}

// printer builds the per-invocation Printer from the resolved settings.
func (o *globalOpts) printer() *output.Printer {
	printer := output.New(o.streams, o.resolvedFormat, o.quiet, o.outColor, o.ascii, o.now)
	printer.TermsNotice = o.pendingTermsNotice
	return printer
}

// insecureEndpointWarning returns a warning when the endpoint would carry an
// authorization credential over cleartext http to a non-loopback host. Loopback
// is exempt: local mocks and harnesses are legitimately plain http. The
// transport already refuses redirects so the credential cannot follow a
// Location elsewhere; this closes the sibling misconfiguration.
func insecureEndpointWarning(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != httpURLScheme {
		return ""
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return ""
	}
	return fmt.Sprintf(msgInsecureEndpoint, endpoint)
}

// warnInsecureEndpoint emits at most one warning per CLI invocation. Both the
// one-time account bootstrap and the steady-state registered-device client
// call it, and recovery can use both paths during one invocation.
func (o *globalOpts) warnInsecureEndpoint() {
	if o.warnedCleartextAuth {
		return
	}
	warning := insecureEndpointWarning(o.resolvedEndpoint)
	if warning == "" {
		return
	}
	o.warnedCleartextAuth = true
	o.printer().Warnf("%s", warning)
}

// skipsSettings reports whether cmd (or an ancestor) must answer without
// touching configuration: version, completion (and cobra's hidden __complete
// machinery, which runs on every shell TAB), docs, and help. A malformed or
// secret-bearing legacy config file must never brick shell startup
// (`eval "$(qurl completion bash)"`) or `qurl version`; none of these
// commands read settings, credentials, or the network.
func skipsSettings(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "version", "completion", "docs", "help", "validate-test-resource":
			return true
		}
		if strings.HasPrefix(c.Name(), "__complete") {
			return true
		}
	}
	return false
}

// errColor answers whether stderr rendering gets color, falling back to a
// pre-resolution default when flag parsing itself failed.
func (o *globalOpts) errColor() bool {
	if o.resolved {
		return o.errColorOn
	}
	return output.ResolveColor(output.ColorAuto, o.lookupEnv, o.streams.ErrIsTTY)
}

// newClient opens the persisted registered-device identity. The account key
// is consulted only when the native state is missing or the Hub explicitly
// rejects the stored device credential. A warm command does not read it.
func (o *globalOpts) newClient(ctx context.Context) (qurlapi.Client, error) {
	o.warnInsecureEndpoint()
	if o.registeredClient != nil {
		return o.registeredClient, nil
	}
	if o.openAPIClient != nil {
		client, err := o.openAPIClient(ctx)
		if err != nil {
			return nil, err
		}
		o.registeredClient = client
		return client, nil
	}
	client, identity, err := o.openRegisteredClient(ctx, nil, "", nil)
	if err != nil {
		return nil, err
	}
	o.registeredClient = client
	o.registeredIdentity = identity
	return client, nil
}

// apiCredential resolves one account credential from the current process
// environment without retaining it. Native Connector recovery calls this
// lazily only after the pinned Hub has rejected a persisted device credential;
// ordinary warm starts do not read it or pass it into the background daemon.
// v2 has no stored-account-key compatibility path.
func (o *globalOpts) apiCredential() (string, error) {
	key, _, err := auth.Resolve(o.lookupEnv)
	if err != nil {
		return "", err
	}
	if err := auth.ValidateKeyShape(key); err != nil {
		return "", err
	}
	return key, nil
}

// apiClient builds the API client around one explicit key. login uses it
// directly (the key it validates is the one just typed, never a stored one);
// everything else goes through newClient.
func (o *globalOpts) apiClient(key string) (qurlapi.AccountClient, error) {
	o.warnInsecureEndpoint()
	return qurlapi.New(o.accountConfig(key, ""))
}

// clientProductEnv is the environment-only variable naming the host product.
const clientProductEnv = "QURL_CLIENT_PRODUCT"

// resolveClientProduct returns the environment-only QURL_CLIENT_PRODUCT, or
// empty. Explicit empty clears installed attribution; unset or invalid values
// preserve a running native daemon's product. Invalid values get a
// verbose-only note.
func (o *globalOpts) resolveClientProduct() string {
	value, present := o.lookupEnv(clientProductEnv)
	o.resolvedClientProductExplicit = present && (value == "" || qurlapi.ValidClientProduct(value))
	if value == "" || qurlapi.ValidClientProduct(value) {
		return value
	}
	if log := o.verboseLogger(); log != nil {
		log("ignoring invalid %s: expected %s", clientProductEnv, qurlapi.ClientProductRule)
	}
	return ""
}

// maxAgentRegistrationVersionRunes is the service's limit, in runes, on the
// agent registration version.
const maxAgentRegistrationVersionRunes = 64

// agentRegistrationVersion appends the host product to the CLI version as
// SemVer build metadata in the agent registration version: +cli without a
// host product, +desktop for qURL Desktop, +other for any other host. An
// overlong result keeps the bare version.
//
// TODO(upstream-contract): qurl-service caps this field at
// maxAgentRegistrationVersionRunes and recognizes the desktop, cli, and other
// identifiers.
func agentRegistrationVersion(version, clientProduct string) string {
	host := "other"
	switch name, _, _ := strings.Cut(clientProduct, "/"); name {
	case "":
		host = "cli"
	case "qurl-desktop":
		host = "desktop"
	}
	sep := "+"
	if strings.Contains(version, "+") {
		sep = "."
	}
	if tagged := version + sep + host; utf8.RuneCountInString(tagged) <= maxAgentRegistrationVersionRunes {
		return tagged
	}
	return version
}

// apiConfig is the transport configuration every API client shares. Build
// qurlapi.Config only here so each client carries the host product.
func (o *globalOpts) apiConfig(baseURL string) *qurlapi.Config {
	return &qurlapi.Config{
		BaseURL:       baseURL,
		Version:       o.version,
		ClientProduct: o.resolvedClientProduct,
		Verbose:       o.verboseLogger(),
		Sleep:         o.sleep,
		NewRequestID:  o.newRequestID,
		HTTPClient:    o.httpClient,
		Now:           o.now,
	}
}

func (o *globalOpts) accountConfig(key, owner string) *qurlapi.Config {
	cfg := o.apiConfig(o.resolvedEndpoint)
	cfg.APIKey, cfg.OwnerID = key, owner
	return cfg
}

// registeredAccountBootstrap owns the account-key capability only during one
// registration or recovery attempt. It loads the key lazily unless login
// supplies it explicitly.
type registeredAccountBootstrap struct {
	opts                              *globalOpts
	client                            qurlapi.AccountClient
	key                               string
	identity                          *qurlapi.Identity
	explicitValidatedAccountAuthority bool
	enrollmentIdempotencyKey          string
	warnedAnonymousDevice             bool
}

type deviceAccountConflictError struct {
	stateDir       string
	deviceKeyID    string
	currentOwner   string
	requestedOwner string
}

func (e *deviceAccountConflictError) Error() string {
	device := "the registered device"
	if e.deviceKeyID != "" {
		device = fmt.Sprintf("registered device key %q", e.deviceKeyID)
	}
	return fmt.Sprintf(
		"%s in %q belongs to account %q, not %q; to switch accounts, first revoke that device key in the qURL dashboard, then move or remove the complete state directory and run `qurl login` again; do not edit individual state files",
		device, e.stateDir, e.currentOwner, e.requestedOwner,
	)
}

func (*deviceAccountConflictError) Unwrap() error { return auth.ErrDeviceAccountConflict }

func bindRegisteredDeviceOwner(
	ctx context.Context,
	registry localShareRegistry,
	stateDir, deviceKeyID, deviceOwner string,
) error {
	boundOwner, bound, err := registry.OwnerID(ctx)
	if err != nil {
		return err
	}
	if bound && boundOwner != deviceOwner {
		return &deviceAccountConflictError{
			stateDir: stateDir, deviceKeyID: deviceKeyID,
			currentOwner: boundOwner, requestedOwner: deviceOwner,
		}
	}
	if bound {
		return nil
	}
	if err := registry.BindOwner(ctx, deviceOwner); err != nil {
		if !errors.Is(err, connectorstate.ErrLocalShareOwnerConflict) {
			return err
		}
		// Another process can bind the registry between OwnerID and
		// BindOwner. Re-read it so the recovery message identifies the
		// account that actually won the durable race.
		if latestOwner, present, readErr := registry.OwnerID(ctx); readErr == nil && present {
			boundOwner = latestOwner
		}
		return &deviceAccountConflictError{
			stateDir: stateDir, deviceKeyID: deviceKeyID,
			currentOwner: boundOwner, requestedOwner: deviceOwner,
		}
	}
	return nil
}

// lookForSavedSkill is the root option of the real process: it lets
// noteOutdatedSkill look under the user's home directory.
func lookForSavedSkill(o *globalOpts) { o.userHomeDir = os.UserHomeDir }

// versionFlagGiven reports whether the invocation was `qurl --version`. The
// value is compared too, so `--version=false` is not taken for it.
func versionFlagGiven(root *cobra.Command) bool {
	flag := root.Flags().Lookup("version")
	return flag != nil && flag.Changed && flag.Value.String() == "true"
}

// noteOutdatedSkill says, in one note on stderr, that a copy of the qURL
// agent skill saved on this machine is older than this release works with,
// and gives the command that replaces it. A coding agent reads its saved
// copy in every session and nothing else tells it the copy is old. The
// commands that say it are the ones the skill has an agent run: `qurl
// --version`, `qurl version` and `qurl publish`. It only reads files: it
// sends nothing, never fails a command, and says nothing when no copy is
// saved or under --quiet. Stdout is never written.
func (o *globalOpts) noteOutdatedSkill() {
	if o.quiet || o.userHomeDir == nil || o.streams == nil || o.streams.Err == nil {
		return
	}
	home, err := o.userHomeDir()
	if err != nil {
		return
	}
	if saved, found := agentskill.FindOutdated(home, runtime.GOOS); found {
		o.printer().Notef(msgSavedSkillOutdated, saved.Path, saved.ReplaceCommand)
	}
}

// noteTPMSealing tells the user, before any state is written, that a new
// device identity is about to be sealed to this machine's TPM: that choice is
// permanent for the directory, and this is the only moment it is cheap to
// change. On Linux it also names the tss requirement the background job has.
func (o *globalOpts) noteTPMSealing(stateDir string) {
	if o.quiet || o.streams == nil || o.streams.Err == nil || o.resolvedSupervision != connectorstate.RuntimeSupervisionNative {
		return
	}
	message, ok := tpmSealingNotice(o.keyStorageNoticeGOOS)
	if !ok || connectorstate.EnvelopePresent(stateDir) {
		return
	}
	// TODO(upstream-contract): with no envelope, qurl-connector's resolver
	// probes the TPM here and caches the result, so the runtime that opens
	// next reaches the same decision without probing again.
	if provider, err := connectorstate.ResolveKeyProvider(stateDir); err == nil && provider == connectoragentstate.KeyProviderTPM {
		o.printer().Notef("%s", message)
	}
}

// tpmSealingNotice returns the sealing notice for a platform. Only Linux names
// the tss group: a systemd user manager keeps the groups it started with, so
// the background job can lack TPM access a foreground command has.
func tpmSealingNotice(goos string) (string, bool) {
	switch goos {
	case "":
		return "", false
	case "linux":
		return msgTPMSealedLinuxDevice, true
	default:
		return msgTPMSealedDevice, true
	}
}

func newRegisteredAccountBootstrap(opts *globalOpts, client qurlapi.AccountClient, key string, identity *qurlapi.Identity) *registeredAccountBootstrap {
	return &registeredAccountBootstrap{
		opts: opts, client: client, key: key, identity: identity,
		explicitValidatedAccountAuthority: client != nil && identity != nil && strings.TrimSpace(key) != "",
	}
}

func (b *registeredAccountBootstrap) load(ctx context.Context) (qurlapi.AccountClient, string, *qurlapi.Identity, error) {
	if b.client == nil {
		key, err := b.opts.apiCredential()
		if err != nil {
			return nil, "", nil, err
		}
		client, err := b.opts.apiClient(key)
		if err != nil {
			return nil, "", nil, err
		}
		b.client, b.key = client, key
	}
	if b.identity == nil {
		identity, err := b.client.Me(ctx)
		if err != nil {
			return nil, "", nil, err
		}
		b.identity = identity
	}
	return b.client, b.key, b.identity, nil
}

func (b *registeredAccountBootstrap) enrollmentCredential(ctx context.Context, request qurl.AgentEnrollmentCredentialRequest) (string, error) {
	if strings.TrimSpace(request.AgentID) == "" {
		return "", errors.New("registered-device enrollment has no durable agent ID")
	}
	if b.client == nil && b.opts.resolvedSupervision == connectorstate.RuntimeSupervisionNative {
		if _, _, err := auth.Resolve(b.opts.lookupEnv); errors.Is(err, auth.ErrNoCredential) {
			if !b.warnedAnonymousDevice && !b.opts.quiet && b.opts.streams != nil && b.opts.streams.Err != nil {
				b.opts.printer().Notef("%s", msgAnonymousDevice)
				b.warnedAnonymousDevice = true
			}
			return qurl.AnonymousEnrollmentCredential(ctx, request)
		}
	}
	client, _, _, err := b.load(ctx)
	if err != nil {
		return "", err
	}
	if b.enrollmentIdempotencyKey == "" {
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", fmt.Errorf("create device enrollment request identity: %w", err)
		}
		// Scope the key to this enrollment attempt. Repeated provider calls and
		// HTTP retries reuse it, but a new process can never receive a cached,
		// expired one-shot token solely because an operator pinned the agent ID.
		b.enrollmentIdempotencyKey = hex.EncodeToString(nonce[:])
	}
	token, err := client.MintAgentEnrollmentToken(ctx, qurlapi.MintAgentEnrollmentTokenOptions{
		IdempotencyKey: b.enrollmentIdempotencyKey,
	})
	if err != nil {
		return "", err
	}
	if token == nil || strings.TrimSpace(token.Token) == "" {
		return "", errors.New("qURL service returned an empty device enrollment credential")
	}
	return token.Token, nil
}

func (b *registeredAccountBootstrap) recoveryCredential(ctx context.Context) (string, error) {
	_, key, _, err := b.load(ctx)
	if err == nil && key == "" {
		return "", auth.ErrAccountRecoveryState
	}
	if errors.Is(err, auth.ErrNoCredential) {
		return "", auth.ErrAnonymousRecovery
	}
	return key, err
}

// resolveNativeRuntimeInputs resolves the local runtime inputs that can fail
// before any state is written.
func (o *globalOpts) resolveNativeRuntimeInputs() (hubBootstrap qurl.HubBootstrap, origin, hostname string, err error) {
	if hubBootstrap, err = o.resolveHubBootstrap(); err != nil {
		return qurl.HubBootstrap{}, "", "", err
	}
	if origin, err = agent.ResourceSDKOrigin(o.resolvedEndpoint); err != nil {
		return qurl.HubBootstrap{}, "", "", err
	}
	if hostname, err = os.Hostname(); err != nil {
		return qurl.HubBootstrap{}, "", "", fmt.Errorf("read local hostname: %w", err)
	}
	return hubBootstrap, origin, hostname, nil
}

// openNativeRegisteredClient opens or creates the machine identity through
// NHP, then builds the narrow REST client from the durable device credential.
// account is non-nil only for an explicit login. Otherwise the enrollment and
// recovery callbacks resolve an account key lazily, after the Hub proves one
// is needed.
func (o *globalOpts) openNativeRegisteredClient(
	ctx context.Context,
	account qurlapi.AccountClient,
	accountKey string,
	accountIdentity *qurlapi.Identity,
) (_ qurlapi.Client, _ *qurlapi.Identity, retErr error) {
	if o.nativeRuntime != nil {
		return nil, nil, errors.New("registered-device runtime is already open")
	}
	stateDir, err := o.resolveShareStateDir("")
	if err != nil {
		return nil, nil, err
	}
	if err := o.requireRuntimeSupervision(stateDir); err != nil {
		return nil, nil, err
	}
	hubBootstrap, origin, hostname, err := o.resolveNativeRuntimeInputs()
	if err != nil {
		return nil, nil, err
	}

	bootstrap := newRegisteredAccountBootstrap(o, account, accountKey, accountIdentity)
	// Before the runtime opens: qurl-go persists the agent ID before it asks
	// for an enrollment credential, so this is the last point at which an
	// absent envelope still means a namespace about to be created.
	o.noteTPMSealing(stateDir)

	nativeRuntime, err := o.openNativeRuntime(ctx, connectorshare.NativeRuntimeConfig{
		StateDir:                     stateDir,
		AgentID:                      connectorstate.ConfiguredAgentID(),
		Hub:                          hubBootstrap,
		Hostname:                     hostname,
		Version:                      agentRegistrationVersion(o.version, o.resolvedClientProduct),
		ClientBaseURL:                origin,
		EnrollmentCredentialProvider: bootstrap.enrollmentCredential,
		RecoveryCredentialProvider:   bootstrap.recoveryCredential,
		RefreshMode:                  connectorRefreshModeAuto,
		// This runtime only establishes the device credential used by the
		// registered REST client. It never starts or changes a local share, so
		// the owner-bound SessionOperations authority is intentionally absent.
	})
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, nativeRuntime.Close())
		}
	}()
	var store qurl.AgentStateStore
	openDeviceClient := func() (qurlapi.Client, error) {
		handedOff, handoffErr := nativeRuntime.Handoff()
		if handoffErr != nil {
			return nil, handoffErr
		}
		store = handedOff
		return o.openRegisteredDeviceClient(ctx, origin, store)
	}
	client, err := openDeviceClient()
	if err != nil {
		return nil, nil, err
	}
	deviceIdentity, err := client.Me(ctx)
	client, deviceIdentity, err = repairExplicitLoginDeviceAuthorization(
		ctx, nativeRuntime, bootstrap, openDeviceClient, client, deviceIdentity, err,
	)
	if err != nil {
		return nil, nil, err
	}
	if deviceIdentity == nil {
		return nil, nil, errors.New("qURL account identity response is empty")
	}
	if bootstrap.identity != nil && bootstrap.identity.OwnerID != deviceIdentity.OwnerID {
		return nil, nil, &deviceAccountConflictError{
			stateDir: stateDir, deviceKeyID: identityKeyID(deviceIdentity),
			currentOwner: deviceIdentity.OwnerID, requestedOwner: bootstrap.identity.OwnerID,
		}
	}
	if err := o.bindDeviceOwner(ctx, stateDir, deviceIdentity); err != nil {
		return nil, nil, err
	}
	o.nativeRuntime, o.nativeStateStore, o.nativeStateDir = nativeRuntime, store, stateDir
	return client, deviceIdentity, nil
}

// openNativeExternalRegisteredClient enrolls this machine into an externally
// supervised namespace, or opens the identity already there. Establishing the
// external policy is part of the operation: a fresh directory is labeled only
// after local inputs resolve and before anything is written into it, and an
// already external namespace is accepted as is. The enrollment credential
// stays behind the runtime's lazy provider, so a warm namespace never
// consumes it. Neither a one-time token nor an anonymous enrollment can
// become recovery authority. Only explicit credential recovery supplies it.
func (o *globalOpts) openNativeExternalRegisteredClient(
	ctx context.Context,
	stateDir string,
	enroll qurl.AgentEnrollmentCredentialProvider,
	recovery func(context.Context) (string, error),
) (_ qurlapi.Client, _ *qurlapi.Identity, retErr error) {
	o.warnInsecureEndpoint()
	if o.nativeRuntime != nil {
		return nil, nil, errors.New("registered-device runtime is already open")
	}
	hubBootstrap, origin, hostname, err := o.resolveNativeRuntimeInputs()
	if err != nil {
		return nil, nil, err
	}
	if err := connectorstate.EstablishExternalRuntimeMode(ctx, stateDir); err != nil {
		return nil, nil, err
	}
	nativeRuntime, err := o.openNativeRuntime(ctx, connectorshare.NativeRuntimeConfig{
		StateDir:                     stateDir,
		AgentID:                      connectorstate.ConfiguredAgentID(),
		Hub:                          hubBootstrap,
		Hostname:                     hostname,
		Version:                      agentRegistrationVersion(o.version, o.resolvedClientProduct),
		ClientBaseURL:                origin,
		EnrollmentCredentialProvider: enroll,
		RecoveryCredentialProvider:   recovery,
		RefreshMode:                  connectorRefreshModeAuto,
	})
	if err != nil {
		// Connector provider/envelope failures have no typed sentinel. Keep the
		// Config fallback for unclassified errors, without relabeling known
		// credential, network, or cancellation failures as state problems.
		if exitcode.FromError(err) == exitcode.General {
			err = fmt.Errorf("%w: %w", connectorstate.ErrAgentStateEnvelope, err)
		}
		return nil, nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, nativeRuntime.Close())
		}
	}()
	store, err := nativeRuntime.Handoff()
	if err != nil {
		return nil, nil, err
	}
	if err := requireExternalOwnerScopedAgentState(ctx, store); err != nil {
		return nil, nil, err
	}
	client, err := o.openRegisteredDeviceClient(ctx, origin, store)
	if err != nil {
		return nil, nil, err
	}
	deviceIdentity, err := client.Me(ctx)
	// Only recovery omits enrollment authority; anonymous login keeps its refusal provider.
	if enroll == nil {
		client, deviceIdentity, err = repairExplicitDeviceAuthorization(ctx, nativeRuntime, recovery,
			func() (qurlapi.Client, error) {
				recovered, handoffErr := nativeRuntime.Handoff()
				if handoffErr != nil {
					return nil, handoffErr
				}
				return o.openRegisteredDeviceClient(ctx, origin, recovered)
			}, client, deviceIdentity, err)
	}

	if err != nil {
		return nil, nil, err
	}
	if deviceIdentity == nil {
		return nil, nil, errors.New("qURL account identity response is empty")
	}
	if err := o.bindDeviceOwner(ctx, stateDir, deviceIdentity); err != nil {
		return nil, nil, err
	}
	o.nativeRuntime, o.nativeStateStore, o.nativeStateDir = nativeRuntime, store, stateDir
	return client, deviceIdentity, nil
}

// requireExternalOwnerScopedAgentState refuses a device a supervisor cannot
// use: native session operations accept only the owner-scoped agent
// enrollment kind, and a token minted for target connector yields a
// credential qurl-go refuses for them forever. The namespace is left as it is
// for the supervisor to rotate.
func requireExternalOwnerScopedAgentState(ctx context.Context, store qurl.AgentStateStore) error {
	persisted, err := store.LoadAgentState(ctx)
	if err != nil {
		return err
	}
	if persisted == nil || persisted.RegisteredAt == nil || strings.TrimSpace(persisted.DeviceAPIKey) == "" {
		return fmt.Errorf("%w: device registration is incomplete", auth.ErrDeviceEnrollmentScope)
	}
	// Both account and bootstrap are owner-scoped; only the connector-scoped
	// kinds are refused by native session operations. This mirrors
	// validateSandboxDeviceIdentity rather than narrowing past it - rejecting
	// an account-enrolled device here would tell a supervisor to move aside a
	// state directory whose device is perfectly usable, and that is not
	// reversible by the operator.
	//
	// TODO(upstream-contract): a token minted for target=agent is recorded by
	// the platform as RegistrationKeyKindBootstrap, which is why the external
	// path expects bootstrap in practice. If that mapping changes, external
	// login starts refusing valid devices with exit 4 and nothing else fails
	// loudly.
	kind := qurl.RegistrationKeyKind(strings.TrimSpace(persisted.EnrollmentCredentialKind))
	switch kind {
	case qurl.RegistrationKeyKindAccount, qurl.RegistrationKeyKindBootstrap:
		return nil
	case qurl.RegistrationKeyKindConnectorBootstrap, qurl.RegistrationKeyKindAgent:
		// Connector-scoped: exactly what native session operations refuse.
	default:
		// Empty or unrecognized: fail closed rather than guess.
	}
	return fmt.Errorf("%w: enrolled with credential kind %q, want the owner-scoped %q or %q; move the state directory aside and enroll again with a token minted for target agent",
		auth.ErrDeviceEnrollmentScope, kind, qurl.RegistrationKeyKindAccount, qurl.RegistrationKeyKindBootstrap)
}

// openRegisteredDeviceClient builds the narrow REST client around the durable
// device credential held in store.
func (o *globalOpts) openRegisteredDeviceClient(ctx context.Context, origin string, store qurl.AgentStateStore) (qurlapi.Client, error) {
	return qurlapi.NewRegistered(ctx, o.apiConfig(origin), store)
}

// bindDeviceOwner records the authenticated owner in the namespace's registry,
// refusing a namespace that belongs to another account.
func (o *globalOpts) bindDeviceOwner(ctx context.Context, stateDir string, deviceIdentity *qurlapi.Identity) error {
	registry, err := o.openShareRegistry(stateDir)
	if err != nil {
		return err
	}
	return bindRegisteredDeviceOwner(ctx, registry, stateDir, identityKeyID(deviceIdentity), deviceIdentity.OwnerID)
}

// oneShotEnrollmentToken reads the supervisor's token file at most once per
// enrollment and replays that outcome for every later call. The file is
// one-shot and the supervisor deletes it on every exit path, so re-opening it
// on a retry would report a file-shape error about a path that is gone. The
// cache is what prevents that; a repeated call gets the same token and lets
// the platform be the one to reject a genuinely spent credential, the way the
// account-key provider's cached idempotency key does. The returned token stays
// in memory for this enrollment; clearing the reader's buffer does not erase it.
func oneShotEnrollmentToken(path string) func(context.Context, qurl.AgentEnrollmentCredentialRequest) (string, error) {
	var (
		once  sync.Once
		token string
		err   error
	)
	return func(context.Context, qurl.AgentEnrollmentCredentialRequest) (string, error) {
		once.Do(func() {
			token, err = auth.ReadExternalEnrollmentTokenFile(path)
			if err != nil {
				// Claim the failure before it reaches the caller's envelope wrap:
				// every file-shape check runs here, inside the runtime open, and
				// none of them is an agent-state-envelope problem.
				err = fmt.Errorf("%w: %w", auth.ErrEnrollmentTokenFile, err)
			}
		})
		return token, err
	}
}

// devicePublicKey reads the registered device's public key from store. Only
// whoami calls it, so other commands never pay for a state read whose result
// they would not print. The private half and the device API key stay in the
// store.
//
// The value comes from a local file and is shown on a terminal, so the stored
// string is never echoed. It is decoded (padded or unpadded standard base64),
// checked to be a 32-byte X25519 key, and re-encoded; only the base64 alphabet
// can reach output. Anything that does not decode to a key, including an empty
// value, is an *invalidDevicePublicKeyError, which never carries the bad bytes.
// A registered device should always have a valid key, so the warning is the
// only way that gap becomes visible.
//
// The nil-state branch is defensive: whoami only calls this once a device
// client has opened, so a real store has completed state. It covers a store
// implementation that reports (nil, nil).
//
// TODO(upstream-contract): qurl-go's AgentState is assumed to always carry a
// standard-base64 (padded or not) 32-byte X25519 PublicKeyB64 for a registered
// device. If an enrollment shape ever changes that, every whoami warns instead
// of failing anything loudly.
func devicePublicKey(ctx context.Context, store qurl.AgentStateStore) (string, error) {
	persisted, err := store.LoadAgentState(ctx)
	if err != nil {
		return "", err
	}
	if persisted == nil {
		return "", nil
	}
	key := persisted.PublicKeyB64
	if key == "" {
		return "", &invalidDevicePublicKeyError{reason: "the key is empty"}
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(key)
	}
	if err != nil {
		return "", &invalidDevicePublicKeyError{reason: "the stored value is not a valid key"}
	}
	if len(raw) != devicePublicKeySize {
		return "", &invalidDevicePublicKeyError{reason: "the stored key is the wrong size"}
	}
	// Construct, never echo: the output is built from the decoded bytes.
	return base64.StdEncoding.EncodeToString(raw), nil
}

// devicePublicKeySize is the length of an X25519 public key.
const devicePublicKeySize = 32

// invalidDevicePublicKeyError marks device state that loaded but holds no
// usable public key, as distinct from a state read that failed. Its text is
// only the reason, so the whoami warning reads once. Reasons reach customer
// stderr, so they are plain language and pass the jargon gate.
type invalidDevicePublicKeyError struct{ reason string }

func (e *invalidDevicePublicKeyError) Error() string { return e.reason }

// identityKeyID is the non-secret identifier of the credential behind id.
func identityKeyID(id *qurlapi.Identity) string {
	if id == nil || id.Key == nil {
		return ""
	}
	return id.Key.KeyID
}

func repairExplicitLoginDeviceAuthorization(
	ctx context.Context,
	nativeRuntime registeredNativeRuntime,
	bootstrap *registeredAccountBootstrap,
	openDeviceClient func() (qurlapi.Client, error),
	client qurlapi.Client,
	deviceIdentity *qurlapi.Identity,
	requestErr error,
) (qurlapi.Client, *qurlapi.Identity, error) {
	if !bootstrap.explicitValidatedAccountAuthority {
		return client, deviceIdentity, requestErr
	}
	return repairExplicitDeviceAuthorization(ctx, nativeRuntime, bootstrap.recoveryCredential, openDeviceClient, client, deviceIdentity, requestErr)
}

func repairExplicitDeviceAuthorization(
	ctx context.Context,
	nativeRuntime registeredNativeRuntime,
	provider func(context.Context) (string, error),
	openDeviceClient func() (qurlapi.Client, error),
	client qurlapi.Client,
	deviceIdentity *qurlapi.Identity,
	requestErr error,
) (qurlapi.Client, *qurlapi.Identity, error) {
	// Only explicit login or recovery supplies repair authority. Ordinary warm opens and
	// enrollment-token login cannot spend recovery authority on a REST failure.
	var apiErr *qurlapi.Error
	if requestErr != nil && provider != nil && errors.As(requestErr, &apiErr) &&
		apiErr.StatusCode == http.StatusUnauthorized && apiErr.Code == "api_key_invalid" {
		if repairErr := nativeRuntime.RecoverCredentialAfterDeviceAuthorizationFailure(
			ctx, apiErr.StatusCode, apiErr.Code, provider,
		); repairErr != nil {
			return nil, nil, repairErr
		}
		repairedClient, openErr := openDeviceClient()
		if openErr != nil {
			return nil, nil, openErr
		}
		repairedIdentity, retryErr := repairedClient.Me(ctx)
		return repairedClient, repairedIdentity, retryErr
	}
	return client, deviceIdentity, requestErr
}

func (o *globalOpts) closeAPIClient() error {
	if o.nativeRuntime == nil {
		return nil
	}
	err := o.nativeRuntime.Close()
	o.nativeRuntime = nil
	o.nativeStateStore = nil
	o.nativeStateDir = ""
	o.registeredClient = nil
	o.registeredIdentity = nil
	return err
}

func (o *globalOpts) verboseLogger() func(string, ...any) {
	if !o.verbose {
		return nil
	}
	return func(format string, args ...any) {
		// Diagnostics are best-effort; a broken stderr must not fail the run.
		_, _ = fmt.Fprintf(o.streams.Err, "[debug] "+format+"\n", args...)
	}
}

// productionEndpoint reports whether the resolved endpoint is production,
// for the CRID environment guard.
func (o *globalOpts) productionEndpoint() bool {
	return config.IsProductionEndpoint(o.resolvedEndpoint)
}

// exactArgs wraps cobra.ExactArgs so arity mistakes map to the usage exit
// code.
func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(n)(cmd, args); err != nil {
			return exitcode.UsageError(err)
		}
		return nil
	}
}

// usageErrorWithHint is a usage error with one more line: the next step for
// the mistake the command line most likely is.
func usageErrorWithHint(err error, hint string) error {
	return exitcode.UsageError(fmt.Errorf("%w\n\n  %s", err, hint))
}

// noArgs wraps cobra.NoArgs the same way.
func noArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return exitcode.UsageError(err)
	}
	return nil
}
