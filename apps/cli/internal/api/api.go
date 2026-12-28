// Package qurlapi is the CLI's single seam to the qURL platform.
//
// Commands never construct HTTP requests, set headers, or interpret status
// codes: they call this package's Client interface and get repo-owned result
// structs and errors back. Everything transport-shaped lives here in one
// place — the User-Agent and X-Request-Id headers, bounded 429 retry that
// honors Retry-After, redaction of credentials from every diagnostic line,
// and the mapping of wire failures onto typed errors.
//
// Share delegates to qurl-go's CRID-based ShareResource. Publish, list, and
// delete use the resource REST surface through the same transport and errors.
// qurl-go v0.14.0 ProtectURL still omits the required type discriminator;
// the REST path also preserves the CLI pagination and single-attempt publish contract.
package qurlapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/layervai/qurl-go/qurl"

	"github.com/layervai/qurl-integrations/apps/cli/internal/accessrules"
)

const schemeHTTPS = "https"

// Client is what commands program against.
type Client interface {
	AccessRules() accessrules.Remote
	ConsumerManagement() ConsumerManagementClient
	// PublisherStripe is part of Client so the registered wrapper keeps it.
	PublisherStripe
	// MintLimitedLink mints a temporary link to an existing resource with an
	// access rule's link limits, so the permanent address is never shared.
	MintLimitedLink(ctx context.Context, crid string, limits accessrules.LinkLimits) (*ShareLink, error)
	Preview(ctx context.Context, id string) (*Preview, error)
	UpdatePreview(ctx context.Context, id string, patch PreviewPatch) (*Preview, error)
	UploadPreview(ctx context.Context, id, path, alt, replaceID string) (*Preview, error)
	// LinkAccount uses the device credential and a separate browser account token.
	LinkAccount(ctx context.Context, accountToken, ownerID string) (string, error)
	// MintConnectorEnrollmentToken creates a short-lived, one-shot credential
	// bound to exactly one Connector. The caller supplies the idempotency key
	// so a higher-level enrollment attempt can recover an ambiguous response
	// without minting a second credential.
	MintConnectorEnrollmentToken(ctx context.Context, opts MintConnectorEnrollmentTokenOptions) (*ConnectorEnrollmentToken, error)
	// Publish registers targetURL as a protected resource and returns its
	// identity, CRID included when the service mints one. The resource is
	// private unless opts.Public is set.
	Publish(ctx context.Context, targetURL string, opts PublishOptions) (*Published, error)
	// Share mints a short-lived share link for the resource identified by
	// id, which must be a CRID.
	// Not to be confused with Sharing below, which reads the connector's
	// local-app sharing state.
	Share(ctx context.Context, id string, opts ShareOptions) (*ShareLink, error)
	// List returns a page of the caller's resources.
	List(ctx context.Context, opts ListOptions) (*ResourcePage, error)
	// Resource returns one owner-visible resource by CRID or public resource ID.
	Resource(ctx context.Context, id string) (*ResourceSummary, error)
	SetCreditPrice(ctx context.Context, crid string, credits, version int64) (*ConsumerManagementResult, error)
	// SetDeviceGrants replaces the complete private-resource device grant
	// list. The CLI calls it only with an empty list, to clear the grants; a
	// single device is allowed or removed with EditDeviceGrants.
	SetDeviceGrants(ctx context.Context, id string, keys []string) (*ResourceSummary, error)
	// EditDeviceGrants adds and removes single device keys in one request,
	// which the service applies as one change, and returns the resource with
	// its complete resulting list. A key that is already on the list, or
	// already off it, is left as it is. What it guarantees about the other
	// grants is the shape of its request, which never carries the whole list
	// and so cannot replace it; what it checks in the answer is the keys it
	// named, not that the keys it did not name are still there.
	EditDeviceGrants(ctx context.Context, id string, add, remove []string) (*ResourceSummary, error)
	// SetAccessRequests turns access requests on or off for an existing
	// private resource and returns the resource as the service confirmed it.
	SetAccessRequests(ctx context.Context, id string, on bool) (*ResourceSummary, error)
	// AccessRequests lists the pending access requests of one resource, or of
	// all of the owner's resources when id is empty. A listing says who
	// asked and when, and never the code of a request.
	AccessRequests(ctx context.Context, id string) (*AccessRequestList, error)
	// ApproveAccessRequest approves the pending request that has this code
	// and returns the person who now has access. A request is approved by
	// its code and by nothing else.
	ApproveAccessRequest(ctx context.Context, id, code string) (*AllowedPasskey, error)
	// DenyAccessRequest removes one pending request, named by the device id
	// it came from, which a listing shows, or by its code. The person gets
	// no access.
	DenyAccessRequest(ctx context.Context, id, request string) error
	// RemoveAllowedPasskeys takes away the access of approved people, named
	// by device id, and returns the resource as it reads afterwards. Every
	// device id is checked against the list before any access is taken
	// away, so one that is not on it is an error and removes nothing. A
	// removal that stops part way is a PasskeyRemovalError, which says what
	// happened to each device id.
	RemoveAllowedPasskeys(ctx context.Context, id string, deviceIDs []string) (*ResourceSummary, error)
	// Sharing returns the durable desired state and current platform-observed
	// connection state of one tunnel resource. It is the connector sharing
	// state, not the Share operator above.
	Sharing(ctx context.Context, id string) (*Sharing, error)
	// SetSharing idempotently changes a tunnel resource's desired state.
	SetSharing(ctx context.Context, id string, desired DesiredState) (*Sharing, error)
	// RestartSharing rotates the serving epoch and leaves the resource desired
	// on, including when it was previously off.
	RestartSharing(ctx context.Context, id string) (*Sharing, error)
	// Delete revokes the resource identified by id. Deletion is idempotent:
	// a resource that is already gone is success, reported via AlreadyGone.
	Delete(ctx context.Context, id string) (*DeleteResult, error)
	// Me returns the identity behind the configured credential. Cheap by
	// platform contract (no repository reads server-side), so login can
	// validate keys with it and whoami can call it freely.
	Me(ctx context.Context) (*Identity, error)
	// Publisher returns the publisher profile of the owner behind the
	// configured credential.
	Publisher(ctx context.Context) (*Publisher, error)
	// SetPublisherName sets that owner's self-declared publisher name; an
	// empty name removes it.
	SetPublisherName(ctx context.Context, name string) (*Publisher, error)
	// SetOriginHeader sets or rotates the origin header of one URL resource,
	// or removes it when header is nil, and returns the resource as the
	// service confirmed it. The answer names the header, never its value.
	SetOriginHeader(ctx context.Context, id string, header *OriginHeader) (*ResourceSummary, error)
	// SetSignedIdentity changes the saved app identity requirement, without replay.
	SetSignedIdentity(ctx context.Context, id string, enabled bool) (*ResourceSummary, error)
}

// AccountClient adds the one account-authorized bootstrap operation. The CLI
// keeps this capability only while it consumes a user-supplied account key;
// steady-state commands use Client from NewRegistered.
type AccountClient interface {
	Client
	MintAgentEnrollmentToken(ctx context.Context, opts MintAgentEnrollmentTokenOptions) (*AgentEnrollmentToken, error)
}

// PublishOptions carries creation policy and optional metadata.
type PublishOptions struct {
	CreditPrice    int64
	ConsumerAccess *qurl.ConsumerAccessPolicy
	// Public asks for a resource that anyone who has its CRID can open. The
	// zero value asks for a private one, limited to its owner and the devices
	// in AllowedDeviceKeys. Publish states the choice in its create request
	// and requires the answer to confirm it, so no caller depends on what a
	// service does when the field is absent. KeepExistingPublic is the one
	// case with a second create that does not state it.
	Public bool
	// AllowedDeviceKeys is the first list of devices allowed on a private
	// resource. It has no meaning for a public one.
	AllowedDeviceKeys []string
	// AllowRequests lets people ask the publisher for access to the new
	// private resource. Publish requires the answer to confirm it. It has no
	// meaning for a public resource, which the service refuses to combine
	// with it.
	AllowRequests bool
	// KeepExistingPublic says that the publisher named no privacy at all, so
	// the request asks for a private resource only because that is the
	// default. If the target is then already published as public, Publish
	// keeps using that resource instead of failing, and marks the result
	// KeptPublic. A caller sets it only when nothing on its command line
	// said who may open the resource. It has no effect together with Public,
	// AllowedDeviceKeys or AllowRequests.
	KeepExistingPublic bool
	// NamedAccessFlags are the flags on the caller's command line that said
	// who may open the resource, as they were written. Publish sends nothing
	// of them. They are carried into a conflict, so that its next step can
	// name the flag to leave out instead of a command line that cannot work.
	NamedAccessFlags []string
	// Rule is the access rule the publisher chose, carried for the settings
	// applied once the resource exists. Publish sends nothing of it; its
	// policy reaches the request through Public and ConsumerAccess.
	Rule *accessrules.Definition
	// ConnectorID selects a tunnel resource instead of a URL.
	ConnectorID string
	// Name is the public name recipients see; the service requires it to
	// create a resource and ignores it when the target is already published.
	Name             string
	UseHomepageTitle bool
	Description      string
	Tags             []string
	Alias            string
	// OriginHeader is the header the gateway adds to every request it
	// forwards to the target URL, for a URL resource only. Publish requires
	// the answer to name it. A target that is already published with
	// another header, or with none, is refused, and nothing changes.
	OriginHeader *OriginHeader
}

// ShareOptions carries the optional share parameters.
type ShareOptions struct {
	// TTLSeconds asks for the minted link's lifetime; 0 leaves the server
	// default in effect. The server may clamp the value it grants.
	TTLSeconds int
	// SessionDurationSeconds bounds an admitted session independently of link TTL.
	SessionDurationSeconds int
}

// ListOptions carries the optional list parameters; zero values are omitted
// from the request so server defaults apply.
type ListOptions struct {
	Limit  int
	Cursor string
	Status string
	Type   string
}

// Published is the repo-owned result of Publish.
type Published struct {
	CreditPrice    int64
	ConsumerAccess *qurl.ConsumerAccessPolicy
	// Private is the privacy the service confirmed. Publish never returns a
	// result without it. Nil means privacy was not returned or queried, never
	// public confirmation, and occurs only in a value built elsewhere.
	Private    *bool
	CRID       string
	ResourceID string
	TargetURL  string
	Name       string
	Status     string
	CreatedAt  *time.Time
	ExpiresAt  *time.Time
	// FoundExisting reports whether the service returned an already-published
	// resource instead of minting a new one. Nil means provenance is unknown,
	// as can happen when local enrollment reconciles an uncertain create by
	// reading the resource back.
	FoundExisting *bool
	// Publisher is what recipients are shown as this resource's publisher.
	Publisher Publisher
	// AccessRequests is whether people can ask for access to the resource, as
	// the service's answer said; nil when it did not say.
	AccessRequests *bool
	// AccessRequestsTurnedOn reports that the target was already published
	// with access requests off, and that this publish turned them on.
	AccessRequestsTurnedOn bool
	// KeptPublic reports that the target was already published as public and
	// that this publish, which named no privacy, kept using that resource.
	// Private is then false, and the caller warns the publisher.
	KeptPublic bool
	// OriginHeaderName is the canonical name of the header the gateway adds
	// to requests to the target, as the service's answer said; empty for
	// none. The value is never returned.
	OriginHeaderName string
	// LinkSiteURL is the resource's address on the link site, where a person
	// with no CLI opens it. The service does not send it: the command sets it
	// when this install knows that site for its deployment.
	LinkSiteURL string
	// LimitedLink is the temporary link minted with a public access rule's
	// link limits; the permanent address is not shared with limits.
	LimitedLink *ShareLink
	// OtherSettings is set when the resource already existed and keeps
	// settings other than the chosen access rule's.
	OtherSettings bool
}

// AllowedPasskey is one person the publisher approved for a private resource.
// The person is known by the device they asked from.
type AllowedPasskey struct {
	// DeviceID names the person's device in the form xxxx-xxxx-xxxx-xxxx. It
	// is derived from the device's public key, and it is what a publisher
	// passes to take the access away.
	DeviceID string
	// Name is what the person typed when they asked. It proves nothing about
	// who they are.
	Name string
	// ApprovedAt is when the publisher approved the request; nil when the
	// service did not say.
	ApprovedAt *time.Time
}

// AccessRequest is one pending request for access to a private resource.
//
// It has no code, on purpose. The six-digit code of a request is shown on the
// screen that asked and nowhere else, and approving by that code is what ties
// an approval to that screen. Who is at the screen is for the publisher to
// know: they approve a code only when the person they mean to let in gave it
// to them. A listing that carried the codes would let a publisher, or an
// agent working for one, approve from the list: approval by name with one
// more step. So the type that every listing is made of cannot hold one, and
// nothing that renders a listing can print one.
type AccessRequest struct {
	// Name is what the requester typed. Anyone can type any name.
	Name string
	// DeviceID names the device the request came from.
	DeviceID string
	// RequestedAt and ExpiresAt are nil when the service did not say.
	RequestedAt *time.Time
	ExpiresAt   *time.Time
	// CRID and ResourceID name the resource the request is for.
	CRID       string
	ResourceID string
}

// AccessRequestList is one listing of pending requests.
type AccessRequestList struct {
	Requests []AccessRequest
	// HasMore reports that the service said the listing may be incomplete.
	// It bounds the listing of all of an owner's resources; the listing of
	// one resource is how to see everything that resource has.
	HasMore bool
}

// DeleteResult reports a completed (idempotent) delete.
type DeleteResult struct {
	// AlreadyGone reports that the resource was gone before the request.
	AlreadyGone bool
}

// ShareLink is the repo-owned result of Share: a short-lived access link
// for the resource a CRID names.
type ShareLink struct {
	QURL             string
	CRID             string
	Type             string
	ExpiresAt        time.Time
	ExpiresInSeconds int
	SingleUse        bool
	// ResourceCreatedAt is when the resource behind the CRID was created -
	// not when this link was minted; nil when the service did not say.
	ResourceCreatedAt *time.Time
	// Publisher is the service's description of who published the resource.
	// It is not covered by CRID or link verification.
	Publisher Publisher
}

// ResourcePage is one page of List results. HasMore — not NextCursor — is
// the continuation signal: the platform legitimately returns short or even
// empty pages with HasMore true after post-filtering.
type ResourcePage struct {
	Items      []ResourceSummary
	NextCursor string
	HasMore    bool
}

// ResourceSummary is one row of a List result. Description and Tags are the
// publish-time metadata (PublishOptions) read back, so a tool built on List
// can recognize a row by the label its publisher gave it.
//
// TODO(upstream-contract): the service redacts description and tags on
// connector-owned rows, so empty here means "not visible on this row", not
// necessarily "never set". Type is not redacted and is always populated —
// legacy rows with no stored type read back as "url".
type ResourceSummary struct {
	SignedIdentity        *bool
	CreditPrice           int64
	ConsumerAccess        *qurl.ConsumerAccessPolicy
	ConsumerAccessVersion int64

	AllowedDeviceKeys []string
	Private           *bool
	CRID              string
	ResourceID        string
	TargetURL         string
	Type              string
	Status            string
	DesiredState      DesiredState
	ServingEpoch      uint64
	Description       string
	Tags              []string
	CreatedAt         *time.Time
	ExpiresAt         *time.Time
	Publisher         Publisher
	// AccessRequests is whether people can ask for access to the resource;
	// nil when the service's row does not say, as a service from before
	// access requests never does.
	AccessRequests *bool
	// AllowedPasskeys are the people the publisher approved. An empty list
	// means the service said nobody is; nil means it did not say.
	AllowedPasskeys []AllowedPasskey
	// OriginHeaderName is the canonical name of the resource's origin
	// header; empty for none. The value is never returned.
	OriginHeaderName string
}

// DesiredState is the durable customer intent for a tunnel resource.
type DesiredState string

const (
	// DesiredStateOn requests that the platform admit the tunnel.
	DesiredStateOn DesiredState = "on"
	// DesiredStateOff requests that the platform reject the tunnel.
	DesiredStateOff DesiredState = "off"
)

// ConnectionState is the control plane's observation of the current serving
// epoch. It is never inferred from desired state.
type ConnectionState string

const (
	// ConnectionStopped means the desired state is off.
	ConnectionStopped ConnectionState = "stopped"
	// ConnectionConnecting means the current epoch has not reached serving.
	ConnectionConnecting ConnectionState = "connecting"
	// ConnectionServing means the current epoch is registered and routable.
	ConnectionServing ConnectionState = "serving"
)

// Sharing is the owner-facing lifecycle projection for one tunnel resource.
type Sharing struct {
	ResourceID      string
	CRID            string
	DesiredState    DesiredState
	ServingEpoch    uint64
	ConnectionState ConnectionState
	// CreatedAt is when the resource was created; nil when the service did
	// not say.
	CreatedAt *time.Time
	Publisher Publisher
}

// Config configures New. Zero hooks get production defaults.
type Config struct {
	// OwnerID selects a linked namespace for a signed-in account.
	OwnerID string
	// BaseURL is the qURL API origin (no trailing slash required).
	BaseURL string
	// APIKey is the bearer credential. Never logged; see Redact.
	APIKey string
	// Version is the CLI version, used in the User-Agent header.
	Version string
	// ClientProduct is an optional RFC 9110 name/version product. When
	// ValidClientProduct accepts it, it precedes the CLI product in the
	// User-Agent for host-app attribution; otherwise it is ignored. It is
	// self-reported: use only a product name and version, never an identifier.
	ClientProduct string
	// Verbose, when non-nil, receives one already-redacted diagnostic line
	// per transport event.
	Verbose func(format string, args ...any)
	// Sleep overrides the context-aware retry timer. Nil uses that timer; tests
	// inject a recorder when they do not need cancellation behavior.
	Sleep func(time.Duration)
	// NewRequestID mints the X-Request-Id value; nil means a random one.
	NewRequestID func() string
	// Now is the clock; nil means time.Now. Publish reads it to tell a
	// resource this command made from one that existed before it.
	Now func() time.Time
	// HTTPClient is the underlying HTTP client. Nil, or an injected client with
	// Timeout zero, gets a 30-second bound for each HTTP attempt. A nonzero
	// timeout is preserved. A retryable logical request can span multiple
	// attempts and bounded backoffs. Redirects are always refused because
	// credentials must not follow a Location header to another origin.
	HTTPClient *http.Client
}

// clientProductPattern is an RFC 9110 product with a required version; both
// parts use token characters.
var clientProductPattern = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+/[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// maxClientProductLen bounds Config.ClientProduct in bytes.
const maxClientProductLen = 64

// cliProduct is the CLI's own User-Agent product name.
const cliProduct = "qurl-cli"

// ClientProductRule describes what ValidClientProduct accepts, for diagnostics.
// TestClientProductRuleMatchesLimits keeps the byte limit in step with
// maxClientProductLen, which a const string cannot format.
const ClientProductRule = "name/version with token characters (e.g. myapp/1.2.3), at most 64 bytes, not named " + cliProduct

// ValidClientProduct reports whether product is one name/version product of
// at most maxClientProductLen bytes that Config.ClientProduct may put in the
// User-Agent.
func ValidClientProduct(product string) bool {
	// The CLI's own product name is reserved so a host cannot pose as the CLI;
	// the pattern allows one "/", so the prefix is exactly the name.
	return len(product) <= maxClientProductLen && clientProductPattern.MatchString(product) &&
		!strings.HasPrefix(strings.ToLower(product), cliProduct+"/")
}

type client struct {
	sdk            *qurl.Client
	transport      *transport
	registeredDoer qurl.HTTPDoer
	baseURL        string
	authorize      func(context.Context, *http.Request) error
	// now is Config.Now, or time.Now.
	now func() time.Time
}

// clock returns the configured clock, or the wall clock.
func clock(cfg *Config) func() time.Time {
	if cfg.Now != nil {
		return cfg.Now
	}
	return time.Now
}

// registeredClient exposes exactly Client. The concrete implementation also
// owns the account-only agent-enrollment method for New, but wrapping the
// narrow interface prevents a registered caller from recovering that method
// through a type assertion.
type registeredClient struct{ Client }

// New builds the one Client implementation. The same decorated transport
// serves both the SDK-backed calls and the direct REST calls, so headers,
// retry, and redaction cannot diverge between them.
func New(cfg *Config) (AccountClient, error) {
	c, err := newAccountClient(cfg)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func newAccountClient(cfg *Config) (*client, error) {
	if cfg == nil || cfg.BaseURL == "" {
		return nil, fmt.Errorf("%w: base URL must not be empty", qurl.ErrInvalidClientConfig)
	}
	tr := newTransport(cfg)
	provider := qurl.BearerToken(cfg.APIKey)
	// TODO(upstream-contract): the pinned qurl-go WithBaseURL contract rejects
	// cleartext non-loopback API origins before this bearer provider can send a
	// request. TestNewRejectsCleartextNonLoopbackBaseURL pins that boundary here.
	sdk, err := qurl.NewClient(provider,
		qurl.WithBaseURL(cfg.BaseURL),
		qurl.WithHTTPClient(tr),
	)
	if err != nil {
		return nil, err
	}
	return &client{
		sdk:       sdk,
		transport: tr,
		baseURL:   trimBaseURL(cfg.BaseURL),
		authorize: provider.Authorize,
		now:       clock(cfg),
	}, nil
}

// NewRegistered builds the steady-state CLI client from the sealed native
// agent state. The account API key is not accepted or retained on this path;
// qurl-go loads the narrow device credential and keeps its exact route and
// origin boundary around direct REST calls.
func NewRegistered(ctx context.Context, cfg *Config, store qurl.AgentStateStore) (Client, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", qurl.ErrInvalidClientConfig)
	}
	if cfg == nil || cfg.BaseURL == "" {
		return nil, fmt.Errorf("%w: base URL must not be empty", qurl.ErrInvalidClientConfig)
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		return nil, fmt.Errorf("%w: account API key is not valid for registered-client open", qurl.ErrInvalidClientConfig)
	}
	tr := newTransport(cfg)
	// TODO(upstream-contract): the pinned qurl-go WithAgentClientBaseURL contract
	// applies the same HTTPS-or-loopback gate to the device credential before it
	// loads state or sends a request. The local API contract test pins this too.
	sdk, err := qurl.OpenRegisteredAgent(ctx, store,
		qurl.WithAgentClientBaseURL(cfg.BaseURL),
		qurl.WithAgentClientHTTPClient(tr),
	)
	if err != nil {
		return nil, err
	}
	doer, err := sdk.RegisteredAgentResourceHTTPDoer()
	if err != nil {
		return nil, err
	}
	core := &client{
		sdk: sdk, transport: tr, registeredDoer: doer,
		baseURL: trimBaseURL(cfg.BaseURL), now: clock(cfg),
	}
	return &registeredClient{Client: core}, nil
}

// Share delegates to the SDK's CRID-based ShareResource.
func (c *client) Share(ctx context.Context, id string, opts ShareOptions) (*ShareLink, error) {
	var sdkOpts *qurl.ShareResourceOptions
	if opts.TTLSeconds != 0 || opts.SessionDurationSeconds != 0 {
		sdkOpts = &qurl.ShareResourceOptions{
			TTL:             time.Duration(opts.TTLSeconds) * time.Second,
			SessionDuration: time.Duration(opts.SessionDurationSeconds) * time.Second,
		}
	}
	access, err := c.sdk.ShareResource(ctx, id, sdkOpts)
	if err != nil {
		return nil, mapShareError(err)
	}
	link := &ShareLink{
		QURL:             access.Link,
		CRID:             access.CRID,
		Type:             access.Type,
		ExpiresAt:        access.ExpiresAt,
		ExpiresInSeconds: access.ExpiresInSeconds,
		SingleUse:        access.SingleUse,
		// Field by field, never a type conversion: an SDK field added later
		// must not reach the CLI's publisher rendering unreviewed. The
		// fail-closed decode for this path lives in qurl-go, which owns the
		// share answer; publisherWire covers the reads this repo decodes.
		Publisher: Publisher{Name: access.Publisher.Name, Verified: access.Publisher.Verified},
	}
	if access.ResourceCreatedAt != nil && !access.ResourceCreatedAt.IsZero() {
		createdAt := *access.ResourceCreatedAt
		link.ResourceCreatedAt = &createdAt
	}
	return link, nil
}

// MintLimitedLink uses POST /v1/resources/{id}/qurls: unlike share by CRID,
// it can set one_time_use. one_time_use and an unlimited max_sessions are
// always sent, because a Connector link is single-use when they are omitted.
func (c *client) MintLimitedLink(ctx context.Context, crid string, limits accessrules.LinkLimits) (*ShareLink, error) {
	var expiry qurl.PortalOption
	if limits.Window != nil {
		expiry = qurl.WithAccessWindow(limits.Window.Start, limits.Window.End)
	} else {
		expiresIn, ok := accessrules.LinkExpiry.Parse(limits.ExpiresIn)
		if !ok {
			return nil, errors.New("access rule link expiry is out of range")
		}
		// Saved rules can contain fractions. Round down so a link never lasts longer.
		expiry = qurl.ValidFor(expiresIn.Truncate(time.Second))
	}
	oneBrowser := limits.OneTimeUse != nil && *limits.OneTimeUse
	use := qurl.Reusable()
	if oneBrowser {
		use = qurl.OneTimeUse()
	}
	opts := []qurl.PortalOption{expiry, use, qurl.MaxSessions(0)}
	if limits.SessionDuration != nil {
		session, ok := accessrules.SessionLength.Parse(*limits.SessionDuration)
		if !ok {
			return nil, errors.New("access rule session length is out of range")
		}
		opts = append(opts, qurl.WithSessionDuration(session))
	}
	portal, err := c.sdk.CreatePortal(ctx, &qurl.Resource{CRID: crid}, opts...)
	if err != nil {
		return nil, mapShareError(err)
	}
	link := &ShareLink{QURL: portal.Link, CRID: portal.CRID, SingleUse: oneBrowser}
	if portal.ExpiresAt != nil {
		link.ExpiresAt = *portal.ExpiresAt
	}
	if portal.ExpiresInSeconds != nil {
		link.ExpiresInSeconds = *portal.ExpiresInSeconds
	}
	return link, nil
}

// mapShareError is mapError for the share operator. It marks a not-found
// answer as share's own, so the customer rendering can say what that answer
// may mean for a CRID instead of repeating the guidance other routes get.
func mapShareError(err error) error {
	mapped := mapError(err)
	var apiErr *Error
	if errors.As(mapped, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		apiErr.shareNotFound = true
	}
	return mapped
}

// mapError converts a wire failure into this package's typed *Error while
// keeping every sentinel in the original chain reachable through Unwrap —
// errors.Is against qurl.ErrTemporaryAccessLinksDisabled (and friends) keeps
// working on the mapped error.
//
// Upstream SDK asks (qurl-go's APIError carries only
// StatusCode/Code/Type/Title/Detail — qurl/client.go:1345): RequestID, so
// SDK-path failures can print a request id like direct-path ones do; and
// RetryAfter, so SDK-path 429s that outlive the transport's bounded retry can
// render the server's requested wait. Populate both here the release they
// appear.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *qurl.APIError
	if errors.As(err, &apiErr) {
		return &Error{
			StatusCode: apiErr.StatusCode,
			Code:       apiErr.Code,
			Title:      apiErr.Title,
			Detail:     apiErr.Detail,
			err:        err,
		}
	}
	return err
}
