package consume

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/layervai/qurl-go/qurl"
)

const (
	webSchemeHTTP  = "http"
	webSchemeHTTPS = "https"
)

// Direct access for downloads. A qURL credential share link carries its
// credential in the URL fragment, which HTTP clients never transmit — a plain
// GET of the link can only ever fetch the in-browser page that consumes the
// fragment, never the content itself. Downloads therefore go through the SDK's
// programmatic opener (qurl.EnterPortalWith): verify the link locally, ask the
// qURL platform for access, then fetch the granted content URL.
//
// The opener needs deployment trust configuration — issuer keys plus a relay
// allowlist or cell catalog. AccessOpener sources it from QURL_DEPLOYMENT
// (the SDK's own operator contract for self-hosted and sandbox deployments),
// read through the CLI's injected environment, falling back to the SDK's
// shipped deployment. A build with neither fails closed with
// ErrAccessNotConfigured rather than saving the wrong bytes.

// NeedsAccessGrant reports whether link carries an in-link credential and so
// must be opened through the platform access flow. A link without one (a
// direct or pre-signed URL) is not a credential link. The CLI rejects such
// share responses before this classifier; low-level downloader tests use them. Current-transport classification belongs
// to qurl-go so every consumer follows the same versions and fail-closed shape
// rule. The retired qv2 prefix is also routed here as a safety tombstone: the
// opener still rejects it, but the CLI must never plain-GET a fragment-bearing
// portal link and silently save verifier HTML.
func NeedsAccessGrant(link string) bool {
	if qurl.IsCredentialLink(link) {
		return true
	}
	_, fragment, ok := strings.Cut(link, "#")
	return ok && strings.HasPrefix(fragment, "qv2.")
}

// Fixed customer-facing messages for the access flow, registered with the
// jargon gate via CustomerMessages. They are self-contained on purpose: the
// SDK's own error text speaks protocol vocabulary, so classifyAccessError
// maps it to these sentinels instead of wrapping it verbatim.
const (
	// MsgAccessNotConfigured reports that no deployment trust settings are
	// available, so direct downloads cannot run at all on this machine.
	MsgAccessNotConfigured = "this machine is not set up to verify qURL links — set QURL_DEPLOYMENT to your deployment settings file"

	// MsgUnsupportedCRIDVersion asks for a verifier that understands the CRID.
	MsgUnsupportedCRIDVersion = "this CRID needs a newer version of the CLI — update qurl, then try again"

	// MsgAccessSettingsMismatch reports settings that don't cover the link.
	MsgAccessSettingsMismatch = "your deployment settings do not allow this link — confirm the deployment with its operator before trying again"

	// MsgLinkVerification is the fail-closed discard of a link that did not
	// pass its local check; same posture as the CRID verification messages.
	MsgLinkVerification = "the access link failed its safety check, so it was discarded and nothing was downloaded. Try again; if it keeps happening, stop and contact whoever shared the CRID with you"

	// MsgAccessDenied reports an authenticated refusal from the platform.
	MsgAccessDenied = "the service declined to grant access to this content — share the CRID again for a fresh link; if it keeps happening, contact whoever shared the CRID with you"

	// MsgAccessBusy reports the platform asking the caller to retry later.
	MsgAccessBusy = "the service is busy right now — try again in a moment"
)

// Access-flow sentinels, each mapped to exactly one exit code in
// internal/exitcode.
var (
	// ErrAccessNotConfigured refuses a direct download with no usable
	// deployment settings (configuration).
	ErrAccessNotConfigured = errors.New(MsgAccessNotConfigured)
	// ErrAccessSettingsMismatch refuses a link the configured settings
	// don't cover (configuration).
	ErrAccessSettingsMismatch = errors.New(MsgAccessSettingsMismatch)
	// ErrUnsupportedCRIDVersion requires a newer verifier, not new settings.
	ErrUnsupportedCRIDVersion = errors.New(MsgUnsupportedCRIDVersion)
	// ErrLinkVerification discards a link that failed its local check
	// (verification).
	ErrLinkVerification = errors.New(MsgLinkVerification)
	// ErrAccessDenied reports the platform refusing access (forbidden).
	ErrAccessDenied = errors.New(MsgAccessDenied)
	// ErrAccessBusy reports the platform deferring the request
	// (unavailable).
	ErrAccessBusy = errors.New(MsgAccessBusy)
)

// AccessOpener turns a verified link into a reachable, authorized content
// grant by asking the qURL platform for access. The zero value works;
// LookupEnv is the CLI's injected environment, so hermetic tests never read
// the process environment.
type AccessOpener struct {
	// LookupEnv resolves QURL_DEPLOYMENT; nil skips the override and uses
	// the SDK's shipped deployment resolution.
	LookupEnv func(string) (string, bool)

	// CRIDLinkHTTPClient replaces the HTTP client RequestCRIDLink sends with.
	// Tests set it so no request leaves the process; production leaves it
	// nil.
	//
	// It works only when QURL_DEPLOYMENT names the settings, because the
	// SDK's own resolution takes no client. When it is set and
	// QURL_DEPLOYMENT is not, RequestCRIDLink returns an error and sends
	// nothing. It never drops the client in silence.
	CRIDLinkHTTPClient qurl.HTTPDoer
}

// AccessGrant is a verified, reachable content URL and its server-reported
// access lifetime. ContentURL carries access authority and must never enter a
// diagnostic.
type AccessGrant struct {
	ContentURL  string
	OpenSeconds uint32
	// AuthorizeContentRequest applies the short-lived application-session
	// credential to the exact granted HTTPS origin. It never exposes the value.
	AuthorizeContentRequest func(*http.Request) error
}

// Grant verifies link, asks the platform for access, and returns the granted
// URL with its request authorizer and safe lifetime metadata. Every failure
// is mapped to a customer-language sentinel; a link the platform cannot serve
// headlessly fails loudly here and nothing is downloaded in its place.
func (o *AccessOpener) Grant(ctx context.Context, link string) (AccessGrant, error) {
	handle, err := enterWhenReady(ctx, link, o.enter)
	if err != nil {
		return AccessGrant{}, classifyAccessError(err)
	}
	return accessGrantFromHandle(handle)
}

// A controller drain can temporarily prevent session reservation. Retry only
// an explicit readiness refusal before a grant exists. Re-enter with the
// original signed link so every attempt checks validity and policy again.
func enterWhenReady(ctx context.Context, link string, enter func(context.Context, string) (*qurl.ResourceHandle, error)) (*qurl.ResourceHandle, error) {
	delays := [...]time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		handle, err := enter(ctx, link)
		// Require the SDK's direct negative acknowledgement (no session,
		// token or open time). A joined error is ambiguous.
		deny, refused := err.(*qurl.ServerDenyError) //nolint:errorlint // Only an unwrapped refusal permits a retry.
		if handle != nil || attempt == len(delays) || !refused || deny == nil || !controllerNotReady(deny) {
			return handle, err
		}
		base := delays[attempt]
		// Jitter keeps concurrent visitors from retrying in lockstep.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(base + rand.N(base)): //nolint:gosec // Non-secret retry jitter only.
		}
	}
}

func controllerNotReady(deny *qurl.ServerDenyError) bool {
	return deny.ErrCode == "52005" || deny.ErrCode == "52028"
}

// Verify checks the issuer and independently held CRID without requesting access.
func (o *AccessOpener) Verify(ctx context.Context, link, expectedCRID string) error {
	d, configured, err := o.loadDeployment()
	if err != nil {
		return err
	}
	if configured {
		trust, err := deploymentTrust(&d)
		if err != nil {
			return err
		}
		_, err = qurl.VerifyLinkForCRID(link, expectedCRID, trust)
		return classifyAccessError(err)
	}
	return classifyAccessError(qurl.VerifyPortalLink(ctx, link, expectedCRID))
}

// loadDeployment preserves file diagnostics for both verification and access.
// False means the caller must use the SDK's default deployment resolution.
func (o *AccessOpener) loadDeployment() (qurl.Deployment, bool, error) {
	if o.LookupEnv == nil {
		return qurl.Deployment{}, false, nil
	}
	path, ok := o.LookupEnv(qurl.EnvDeploymentPath)
	if !ok || strings.TrimSpace(path) == "" {
		return qurl.Deployment{}, false, nil
	}
	d, err := qurl.LoadDeployment(strings.TrimSpace(path))
	if err != nil {
		return qurl.Deployment{}, false, fmt.Errorf("%w (%w)", ErrAccessNotConfigured, err)
	}
	return *d, true, nil
}

func accessGrantFromHandle(handle *qurl.ResourceHandle) (AccessGrant, error) {
	if handle == nil {
		return AccessGrant{}, fmt.Errorf("%w — the access grant was empty", ErrUnopenableLink)
	}
	contentURL, err := grantedContentURL(handle.ResourceURL)
	if err != nil {
		return AccessGrant{}, err
	}
	// This is an SDK method value, not an optional function field. It is
	// non-nil for this non-nil handle; an empty or invalid handle fails closed
	// when the method validates the first request.
	return AccessGrant{
		ContentURL: contentURL, OpenSeconds: handle.OpenSeconds,
		AuthorizeContentRequest: handle.AuthorizeContentRequest,
	}, nil
}

// grantedContentURL admits only HTTPS URLs as download targets: the opaque
// application credential is about to be attached, and qurl-go binds it to an
// exact HTTPS origin. Anything else is the service answering outside its
// contract.
func grantedContentURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	scheme, _, _, validOrigin := normalizedHTTPOrigin(u)
	if err != nil || !validOrigin || scheme != webSchemeHTTPS {
		return "", fmt.Errorf("%w — it can't be downloaded", ErrUnopenableLink)
	}
	return raw, nil
}

// enter runs the SDK opener with the deployment settings precedence:
// QURL_DEPLOYMENT through the CLI's environment first, then the SDK's own
// resolution (default provider, process QURL_DEPLOYMENT, shipped
// deployment). In production the two views of the environment are the same
// os.LookupEnv; they differ only under test injection.
func (o *AccessOpener) enter(ctx context.Context, link string) (*qurl.ResourceHandle, error) {
	d, configured, err := o.loadDeployment()
	if err != nil {
		return nil, err
	}
	if configured {
		cfg, err := openerConfig(&d)
		if err != nil {
			return nil, err
		}
		return qurl.EnterPortalWith(ctx, link, cfg)
	}
	return qurl.EnterPortal(ctx, link)
}

// deploymentTrust builds the shared verification trust without transport settings.
func deploymentTrust(d *qurl.Deployment) (*qurl.TrustStore, error) {
	if d == nil || len(d.Issuers) == 0 {
		return nil, fmt.Errorf("%w (the deployment settings file is missing required entries)", ErrAccessNotConfigured)
	}
	derByKID := make(map[string][]byte, len(d.Issuers))
	for _, iss := range d.Issuers {
		der, err := base64.RawURLEncoding.DecodeString(iss.SPKIDERB64)
		if err != nil {
			return nil, fmt.Errorf("%w (deployment settings entry %q has an unusable key)", ErrAccessNotConfigured, iss.Kid)
		}
		derByKID[iss.Kid] = der
	}
	ts, err := qurl.NewTrustStoreFromDER(derByKID)
	if err != nil {
		return nil, fmt.Errorf("%w (deployment settings list an unusable key)", ErrAccessNotConfigured)
	}
	return ts, nil
}

// openerConfig additionally requires a transport for authenticated access.
func openerConfig(d *qurl.Deployment) (qurl.Config, error) {
	ts, err := deploymentTrust(d)
	if err != nil {
		return qurl.Config{}, err
	}
	cfg := qurl.Config{TrustStore: ts}
	// Blank entries are dropped rather than handed to the SDK: only real,
	// trimmed hosts belong in the allowlist, and a list that was ONLY
	// blanks must read as no transport at all (fail closed below), not as
	// an allowlist that rejects everything with a worse diagnostic.
	hosts := make([]string, 0, len(d.RelayAllowlist))
	for _, entry := range d.RelayAllowlist {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			hosts = append(hosts, trimmed)
		}
	}
	if len(hosts) > 0 {
		cfg.RelayAllowlist = qurl.NewRelayAllowlist(hosts)
	}
	if len(d.Cells) > 0 {
		entries := make([]qurl.CellEntry, 0, len(d.Cells))
		for _, cell := range d.Cells {
			entries = append(entries, qurl.CellEntry{
				ServerPublicKeyB64: cell.ServerPublicKeyB64,
				CellID:             cell.CellID,
				Host:               cell.Host,
				Port:               cell.Port,
			})
		}
		catalog, err := qurl.NewCellCatalog(entries)
		if err != nil {
			return qurl.Config{}, fmt.Errorf("%w (deployment settings list an unusable endpoint)", ErrAccessNotConfigured)
		}
		cfg.Cells = catalog
	}
	if cfg.RelayAllowlist == nil && cfg.Cells == nil {
		return qurl.Config{}, fmt.Errorf("%w (the deployment settings file is missing required entries)", ErrAccessNotConfigured)
	}
	return cfg, nil
}

// classifyAccessError maps an SDK opener failure onto the CLI's
// customer-language sentinels. Faults outside the access taxonomy —
// cancellation, network transport — pass through so the exit-code table's
// existing rows keep classifying them.
func classifyAccessError(err error) error {
	var deny *qurl.ServerDenyError
	switch {
	// Keep SDK diagnostics out of the CLI when resolution was interrupted.
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, ErrAccessNotConfigured):
		// Already classified by enter/openerConfig.
		return err
	case errors.Is(err, qurl.ErrNotConfigured):
		return ErrAccessNotConfigured
	case errors.Is(err, qurl.ErrUnknownKID), errors.Is(err, qurl.ErrRelayURL):
		return ErrAccessSettingsMismatch
	case errors.Is(err, qurl.ErrUnsupportedCRIDVersion):
		return ErrUnsupportedCRIDVersion
	case errors.Is(err, qurl.ErrCRIDMismatch), errors.Is(err, qurl.ErrNoCRID),
		errors.Is(err, qurl.ErrSignature),
		errors.Is(err, qurl.ErrStrictParse),
		errors.Is(err, qurl.ErrShortLink),
		errors.Is(err, qurl.ErrFragment),
		errors.Is(err, qurl.ErrEncoding),
		errors.Is(err, qurl.ErrKeyLength):
		return ErrLinkVerification
	case errors.As(err, &deny):
		// These authenticated server outcomes report temporary platform
		// readiness, not a bad or expired access grant. Keep the internal code
		// private while telling the customer that the same fresh link can be
		// retried.
		if controllerNotReady(deny) {
			return ErrAccessBusy
		}
		return ErrAccessDenied
	case errors.Is(err, qurl.ErrServerOverloaded):
		return ErrAccessBusy
	default:
		return err
	}
}
