// Package client provides a Go client for the qURL API.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/layervai/qurl-go/crid"
	"github.com/layervai/qurl-go/hybridhttp"
	"github.com/layervai/qurl-go/qurl"
)

const (
	defaultTimeout    = 30 * time.Second
	defaultMaxRetries = 3
	defaultBaseDelay  = 500 * time.Millisecond
	defaultMaxDelay   = 30 * time.Second
	desiredStateOn    = "on"
	desiredStateOff   = "off"
)

// HeaderIdempotencyKey is the request header the qURL API reads to dedupe
// retried writes (the partition key on `qurl-service`'s
// idempotency-store table is `hash(owner_id:idempotency_key:method:path)`).
//
// Callers don't set this header directly — pass IdempotencyKey on the
// per-request input struct (CreateInput, CreateAPIKeyInput, UpdateResourceInput).
// The client wires the header. The constant is exported only so observability
// code can grep for it consistently across logs and request inspectors.
//
// Key construction guidance (apply to every caller — not just Slack):
//
//   - **Hash identifiers, never pass them raw.** The key transits as a
//     request header and lands in CloudWatch / ALB access logs / any
//     intermediary observer. For Slack the canonical idiom is
//     `sha256("slack:" + team_id + ":" + trigger_id)` hex-encoded — 64
//     ASCII bytes, well under the cap, reveals no PII.
//   - **Stay within the printable-ASCII byte range** (0x20-0x7E + tab) —
//     `Create` rejects anything else with `ErrIdempotencyKeyInvalid` to
//     dodge encoding ambiguity in the upstream key hash.
const HeaderIdempotencyKey = "Idempotency-Key"

// CreateForResourcePathLabel is the canonical redacted qURL-service path label
// for resource-scoped qURL creation. Keep audit/log code on this constant so it
// cannot drift from Client.Create's ResourceID route label.
const CreateForResourcePathLabel = "/v1/resources/:id/qurls"

// MaxIdempotencyKeyLength is the byte cap mirrored from qurl-service's
// idempotency-store schema (see `idempotency_dynamodb.go`). Since the
// validator rejects ≥0x80, accepted keys are pure ASCII — bytes equal
// runes by construction.
const MaxIdempotencyKeyLength = 256

// ErrIdempotencyKeyTooLong is returned when an idempotency key exceeds
// MaxIdempotencyKeyLength bytes.
var ErrIdempotencyKeyTooLong = errors.New("idempotency key exceeds 256 bytes")

// ErrIdempotencyKeyInvalid is returned by Create when CreateInput.IdempotencyKey
// contains bytes that aren't valid in an HTTP header value: CR/LF/NUL/control
// bytes, non-ASCII bytes, OR leading/trailing whitespace. The first three
// would otherwise cause Go's HTTP transport to reject with an opaque
// `net/http: invalid header field value`; the whitespace case is more
// subtle — RFC 7230's OWS rule trims leading/trailing space and tab on
// the wire, so the upstream dedup hash would silently see a key
// different from what the caller passed. Either way, fail-fast with a
// typed sentinel.
var ErrIdempotencyKeyInvalid = errors.New("idempotency key contains invalid bytes (CR/LF/NUL/control, non-ASCII, or leading/trailing whitespace)")

// --- Input-validation sentinels for Create / *Resource methods.
//
// These are exported so callers can branch with `errors.Is(err, ErrFoo)`
// rather than substring-matching the error text. Pattern matches the
// existing ErrIdempotencyKey* sentinels above.

// ErrCreateRequiresTarget is returned by Create when both TargetURL and
// ResourceID are empty — the qURL has no target to bind to.
var ErrCreateRequiresTarget = errors.New("create: target_url or resource_id required")

// ErrCreateTargetResourceExclusive is returned by Create when both TargetURL
// and ResourceID are populated. The server-side `mutually_exclusive_fields`
// rule rejects this combination; the client fails fast for a typed error.
var ErrCreateTargetResourceExclusive = errors.New("create: target_url and resource_id are mutually exclusive")

// ErrCreateResourceNilInput is returned by CreateResource when input is nil.
var ErrCreateResourceNilInput = errors.New("create resource: input is nil")

// ErrCreateResourceRequiresTargetURL is returned by CreateResource when
// CreateResourceInput.TargetURL is empty — without it the server can't
// compute the `(owner_id, target_url_hash)` idempotency key.
var ErrCreateResourceRequiresTargetURL = errors.New("create resource: target_url required")

// ErrCreateResourceTunnelRejectsTargetURL is returned by CreateResource
// when Type is "tunnel" but TargetURL is non-empty. The server ignores
// TargetURL on tunnel creates, but a non-empty value is almost always
// a stale field from copy-pasted CreateResourceInput literals — fail
// fast for a clearer error than a silent server discard.
var ErrCreateResourceTunnelRejectsTargetURL = errors.New("create resource: type=tunnel must not set target_url (server ignores it)")

// ErrCreateAPIKeyNilInput is returned by CreateAPIKey when input is nil.
var ErrCreateAPIKeyNilInput = errors.New("create api key: input is nil")

// ErrCreateAPIKeyMissingKind is returned by CreateAPIKey when Kind is empty.
// `kind` is required by the kind-first credential contract, so the server
// returns 400 either way — failing fast saves a round-trip and yields a typed
// Go error instead of an opaque wire rejection.
var ErrCreateAPIKeyMissingKind = errors.New("create api key: kind is required")

// ErrRevokeAPIKeyEmptyID is returned by RevokeAPIKey when keyID is empty.
var ErrRevokeAPIKeyEmptyID = errors.New("revoke api key: key_id is empty")

// ErrRevokeAPIKeyInvalidID reports a malformed v1 API-key identity.
var ErrRevokeAPIKeyInvalidID = errors.New("revoke api key: invalid key_id")

// TODO(upstream-contract): matches the v1 service key_id contract; suffixes
// are case-sensitive alphanumeric identities, not API-key secrets or hex IDs.
var apiKeyIDPattern = regexp.MustCompile(`^key_[A-Za-z0-9]{12}$`)

// ValidateAPIKeyID checks an already-trimmed v1 key_id before a revoke call.
func ValidateAPIKeyID(keyID string) error {
	if keyID == "" {
		return ErrRevokeAPIKeyEmptyID
	}
	if !apiKeyIDPattern.MatchString(keyID) {
		return ErrRevokeAPIKeyInvalidID
	}
	return nil
}

// ErrDeleteResourceEmptyID is returned by DeleteResource when resourceID
// is empty.
var ErrDeleteResourceEmptyID = errors.New("delete resource: resource_id is empty")

// ErrGetResourceEmptyID is returned when a resource lookup has no identity.
var ErrGetResourceEmptyID = errors.New("get resource: resource_id is empty")

// ErrSharingResourceEmptyID is returned when a sharing lifecycle call has no
// public resource identity.
var ErrSharingResourceEmptyID = errors.New("sharing: resource_id is empty")

// ErrUpdateResourceEmptyID is returned by UpdateResource when resourceID
// is the empty string.
var ErrUpdateResourceEmptyID = errors.New("update resource: resource_id is empty")

// ErrUpdateResourceNilInput is returned by UpdateResource when input is nil.
var ErrUpdateResourceNilInput = errors.New("update resource: input is nil")

// ErrUpdateResourceAliasEmpty is returned by UpdateResource when
// UpdateResourceInput.Alias is a pointer to the empty string. The empty
// string is reserved as a footgun guard — the server's
// `^[a-z][a-z0-9-]{1,62}[a-z0-9]$` regex rejects it; use ClearAlias=true.
var ErrUpdateResourceAliasEmpty = errors.New("update resource: alias must not be a pointer to empty string; use ClearAlias=true to clear")

// ErrUpdateResourceAliasClearExclusive is returned by UpdateResource when
// both Alias != nil and ClearAlias=true. Server-side returns 400; client
// fails fast for a typed error.
var ErrUpdateResourceAliasClearExclusive = errors.New("update resource: alias and clear_alias are mutually exclusive")

// ErrUpdateResourceNoFieldsSet is returned by UpdateResource when input
// is non-nil but has no fields populated — the request would PATCH `{}`
// and either no-op or 400 server-side. Symmetric with the no-target
// guard on Create.
var ErrUpdateResourceNoFieldsSet = errors.New("update resource: input has no fields set")

// StatusActive indicates the qURL is live and accepting access requests.
const StatusActive = "active"

// StatusRevoked indicates the qURL was manually revoked (deleted).
const StatusRevoked = "revoked"

// --- Resource type constants (mirrors qurl-service/api/openapi.yaml
// `ResourceType` enum).

// ResourceTypeURL is the target-URL proxy type (default).
const ResourceTypeURL = "url"

// ResourceTypeTunnel is the FRP-backed reverse-tunnel type.
const ResourceTypeTunnel = "tunnel"

// Credential kinds and targets for `POST /v1/api-keys`.
//
// TODO(upstream-contract): these mirror qurl-service's kind-first
// `CreateApiKeyRequest` enums; they must move in lockstep with that schema.
// The Slack workspace-key mint keeps its own copy of the `api_key` kind in
// apps/slack/internal/oauth (that package hand-rolls its HTTP client and does
// not import shared/client).
const (
	// CredentialKindEnrollmentToken is the one-shot credential kind used for
	// headless enrollment.
	CredentialKindEnrollmentToken = "enrollment_token"
	// CredentialKindAPIKey is the ordinary, long-lived credential kind. No
	// in-repo caller passes it today — the one CreateAPIKey call site mints
	// enrollment tokens — but it is kept so the `kind` enum this client now
	// requires is documented in one place, and so the Slack minter's unexported
	// copy has a named counterpart to stay in lockstep with.
	CredentialKindAPIKey = "api_key"
	// CredentialTargetConnector constrains an enrollment token to Connector
	// enrollment.
	CredentialTargetConnector = "connector"
	// CredentialTargetAgent constrains an enrollment token to registered-device
	// (agent) enrollment: the owner-scoped credential a headless Connector
	// daemon needs for native session control. Connector-target tokens are
	// connector-scoped and cannot open native sessions.
	CredentialTargetAgent = "agent"
	// CredentialClaimTypeConnector binds an enrollment token to one Connector
	// resource identifier. Sharing the literal "connector" with
	// CredentialTargetConnector is deliberate: `target` and `claims[].type`
	// are independent enums in the upstream schema that happen to agree here,
	// so they stay separate constants and may diverge without a coupled edit.
	CredentialClaimTypeConnector = "connector"
	// APIKeyTypeTunnelBootstrap is the retired `key_type` value. Response
	// decoding does not need it — APIKey.KeyType keys off the `key_type` JSON
	// tag — so it survives only for the tests that pin legacy-response decode
	// during the producer rollout. New requests must use
	// CredentialKindEnrollmentToken.
	APIKeyTypeTunnelBootstrap = "tunnel_bootstrap"
)

// Logger is an optional interface for debug logging.
type Logger interface {
	Printf(format string, args ...any)
}

// Client is a qURL API client.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	userAgent  string
	maxRetries int
	baseDelay  time.Duration
	maxDelay   time.Duration
	logger     Logger
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient sets a custom HTTP client.
func WithHTTPClient(c *http.Client) Option {
	return func(cl *Client) { cl.httpClient = c }
}

// WithUserAgent sets the User-Agent header.
func WithUserAgent(ua string) Option {
	return func(c *Client) { c.userAgent = ua }
}

// WithRetry sets the maximum number of retries for transient errors (429, 5xx).
// Set to 0 to disable retries.
func WithRetry(maxRetries int) Option {
	return func(c *Client) { c.maxRetries = maxRetries }
}

// WithLogger enables debug logging of HTTP requests and responses.
func WithLogger(l Logger) Option {
	return func(c *Client) { c.logger = l }
}

// New creates a qURL API client.
func New(baseURL, apiKey string, opts ...Option) *Client {
	c := &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		userAgent:  "qurl-go-client/dev",
		maxRetries: defaultMaxRetries,
		baseDelay:  defaultBaseDelay,
		maxDelay:   defaultMaxDelay,
		httpClient: &http.Client{
			Transport: hybridhttp.Transport{},
			Timeout:   defaultTimeout,
		},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Client) logf(format string, args ...any) {
	if c.logger != nil {
		c.logger.Printf(format, args...)
	}
}

// --- Response envelope ---

// apiResponse is the success response envelope from the qURL API.
type apiResponse struct {
	Data json.RawMessage `json:"data"`
	Meta *ResponseMeta   `json:"meta,omitempty"`
}

// ResponseMeta holds response metadata.
type ResponseMeta struct {
	RequestID  string `json:"request_id,omitempty"`
	PageSize   int    `json:"page_size,omitempty"`
	HasMore    bool   `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// --- qURL types (match API schema) ---

// AccessPolicy defines access restrictions for a qURL.
type AccessPolicy struct {
	IPAllowlist  []string `json:"ip_allowlist,omitempty"`
	IPDenylist   []string `json:"ip_denylist,omitempty"`
	GeoAllowlist []string `json:"geo_allowlist,omitempty"`
	GeoDenylist  []string `json:"geo_denylist,omitempty"`
}

// CreateInput is the input for creating a qURL.
//
// Either TargetURL or ResourceID must be supplied — never both. Server-side
// validation enforces a `mutually_exclusive_fields` rule (per Phase 3a.3:
// `resource_id` is mutually exclusive with `target_url` and explicit `type`).
// The `,omitempty` JSON tag on TargetURL is load-bearing: it lets the
// ResourceID-only flow ship a request body that omits `target_url` entirely
// rather than serializing the zero value `""`, which would otherwise trip the
// server's exclusivity check.
type CreateInput struct {
	// The json tags below document each field's wire NAME; CreateInput
	// itself is never marshaled. Both endpoints serialize a declared body
	// ([createQurlBody] / [createForResourceBody]) instead, because the
	// service rejects unknown fields (qurl-service#1402) — so a field added
	// here for client-side use cannot reach the wire just by existing.
	// Adding a wire field means adding it to the matching body struct and
	// to TestMintBodiesCarryOnlyDeclaredFields's allowed set.
	TargetURL string `json:"target_url,omitempty"`
	// ResourceID, when set, mints a qURL bound to an existing resource
	// (e.g. an existing tunnel resource). Mutually exclusive with
	// TargetURL on the wire.
	ResourceID string `json:"resource_id,omitempty"`
	// Label is the qURL's human-readable label. The create endpoints
	// (CreateQurlRequest / CreateQurlForResourceRequest) use `label`, NOT
	// `description` — the resource-level `description` lives on the Update /
	// Resource bodies and on the GET response (QurlData.description).
	// TODO(upstream-rebrand): keep aligned with qurl-service's openapi.
	Label     string `json:"label,omitempty"`
	ExpiresIn string `json:"expires_in,omitempty"`
	// OneTimeUse is always sent on a resource mint: leaving it false mints a
	// reusable link, not the service's one-time tunnel default.
	OneTimeUse  bool `json:"one_time_use,omitempty"`
	MaxSessions int  `json:"max_sessions,omitempty"`
	// SessionDuration is the per-qURL session lifetime (e.g. "1h"): how
	// long access lasts after a visitor reaches the content, distinct
	// from ExpiresIn (the link's own expiry). Server-side it maps to
	// CreateQurlRequest.session_duration. omitempty so the zero value
	// stays off the wire and inherits the server/plan default.
	SessionDuration string        `json:"session_duration,omitempty"`
	AccessPolicy    *AccessPolicy `json:"access_policy,omitempty"`

	// IdempotencyKey, when non-empty, is sent as the Idempotency-Key
	// request header so the API dedupes retried writes. See
	// [HeaderIdempotencyKey] for key-construction guidance.
	IdempotencyKey string `json:"-"`
}

// CreateOutput is the response from creating a qURL.
type CreateOutput struct {
	ResourceID string     `json:"resource_id"`
	QURLLink   string     `json:"qurl_link"`
	QURLSite   string     `json:"qurl_site"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

// isHeaderSafeASCIIByte reports whether b is safe to ship in a header
// value: tab (0x09) plus visible ASCII (0x20-0x7E). Rejects CR/LF/NUL,
// DEL (0x7F), other control bytes, and all non-ASCII (≥0x80) — the
// upstream qURL API hashes the raw bytes for its dedup partition key, so
// we constrain to the unambiguous-encoding subset.
func isHeaderSafeASCIIByte(b byte) bool {
	return b == '\t' || (b >= 0x20 && b <= 0x7E)
}

// validateIdempotencyKey enforces the constraints documented on
// HeaderIdempotencyKey: ≤MaxIdempotencyKeyLength bytes and header-safe
// ASCII only, with no leading/trailing whitespace (RFC 7230 OWS would
// trim those on the wire, silently changing the upstream dedup hash).
// Empty key is valid (means "no header sent"). Extracted as a helper
// so future write methods that need idempotency (#148) can reuse the
// same contract.
func validateIdempotencyKey(key string) error {
	if len(key) > MaxIdempotencyKeyLength {
		return ErrIdempotencyKeyTooLong
	}
	if key != "" {
		first, last := key[0], key[len(key)-1]
		if first == ' ' || first == '\t' || last == ' ' || last == '\t' {
			return ErrIdempotencyKeyInvalid
		}
	}
	for i := range len(key) {
		if !isHeaderSafeASCIIByte(key[i]) {
			return ErrIdempotencyKeyInvalid
		}
	}
	return nil
}

// Create creates a new qURL.
//
// Exactly one of input.TargetURL or input.ResourceID must be set. The
// client routes to a different qURL service endpoint per case:
//
//   - TargetURL → POST /v1/qurls (CreateQurl). The handler accepts
//     target_url in the request body and auto-creates the underlying
//     resource if one doesn't already exist for that URL.
//   - ResourceID → POST /v1/resources/{id}/qurls (CreateQurlForResource).
//     The resource id rides in the URL path; the body is the policy
//     subset (no target_url, no resource_id). The /v1/qurls handler
//     does NOT accept resource_id in its body — a body-keyed call
//     surfaces as 400 invalid_target_url because target_url is
//     required for that endpoint.
func (c *Client) Create(ctx context.Context, input *CreateInput) (*CreateOutput, error) {
	if input == nil || (input.TargetURL == "" && input.ResourceID == "") {
		return nil, ErrCreateRequiresTarget
	}
	if input.TargetURL != "" && input.ResourceID != "" {
		return nil, ErrCreateTargetResourceExclusive
	}
	if err := validateIdempotencyKey(input.IdempotencyKey); err != nil {
		return nil, err
	}

	// Custom API hosts do not have embedded issuer keys. Keep their wire format.
	verify := qurl.ManagedIssuerVerifier(c.baseURL)
	var (
		endpoint string
		logLabel string
		body     []byte
		err      error
	)
	if input.ResourceID != "" {
		// /v1/resources/{id}/qurls — id rides in the path; the body
		// drops target_url + resource_id and ships the policy subset.
		endpoint = c.baseURL + "/v1/resources/" + url.PathEscape(input.ResourceID) + "/qurls"
		logLabel = http.MethodPost + " " + CreateForResourcePathLabel
		body, err = json.Marshal(createForResourceBody{
			IncludeIssuerProof: verify != nil,
			Label:              input.Label,
			ExpiresIn:          input.ExpiresIn,
			OneTimeUse:         input.OneTimeUse,
			MaxSessions:        input.MaxSessions,
			SessionDuration:    input.SessionDuration,
			AccessPolicy:       input.AccessPolicy,
		})
	} else {
		endpoint = c.baseURL + "/v1/qurls"
		logLabel = "POST /v1/qurls"
		body, err = json.Marshal(createQurlBody{
			IncludeIssuerProof: verify != nil,
			TargetURL:          input.TargetURL,
			Label:              input.Label,
			ExpiresIn:          input.ExpiresIn,
			OneTimeUse:         input.OneTimeUse,
			MaxSessions:        input.MaxSessions,
			SessionDuration:    input.SessionDuration,
			AccessPolicy:       input.AccessPolicy,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("marshal create input: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	// Set Idempotency-Key here (not in do()) because it's request-specific,
	// not transport-wide — Content-Type/Authorization/User-Agent are
	// set in do() because they apply to every request. Either way the
	// header survives retries since do() reuses the same *http.Request.
	if input.IdempotencyKey != "" {
		req.Header.Set(HeaderIdempotencyKey, input.IdempotencyKey)
	}

	var out createResponse
	if _, err := c.do(req, &out, logLabel); err != nil {
		return nil, err
	}
	if verify != nil {
		if err := out.verifyIssuer(input.ResourceID, verify); err != nil {
			// The response is untrusted. Do not log its fields or revoke a link by a supplied ID.
			c.logf("issuer check failed for %s. Link issuance is unconfirmed", logLabel)
			return nil, err
		}
	}
	return &out.CreateOutput, nil
}

// TODO(upstream-contract): qurl-service #2312 defines issuer_proof_v1 as
// standard base64 bytes on both individual create responses.
type createResponse struct {
	CreateOutput
	CRID  string `json:"crid"`
	Proof []byte `json:"issuer_proof_v1"`
}

// For target URLs, check the signed resource identity for consistency.
// Only callers with a prior resource ID can independently pin the resource.
func (out *createResponse) verifyIssuer(requested string, verify qurl.IssuerVerifier) error {
	if requested != "" && requested != out.CRID && requested != out.ResourceID {
		return fmt.Errorf("create response differs from requested resource: %w", qurl.ErrCRIDMismatch)
	}
	der, ok := ResourceKeyDER(out.ResourceID)
	if !ok {
		return fmt.Errorf("invalid resource key: %w", qurl.ErrCRIDMismatch)
	}
	if match, err := crid.KeyMatches(out.CRID, der); err != nil || !match {
		return fmt.Errorf("resource key does not match CRID: %w", qurl.ErrCRIDMismatch)
	}
	return verify(out.QURLLink, out.CRID, out.Proof)
}

// createQurlBody is the wire shape for `POST /v1/qurls`. Mirrors the qURL
// service's `CreateQurlRequest` schema.
//
// This is a DECLARED body rather than a marshal of [CreateInput] itself:
// the service rejects unknown fields (qurl-service#1402 adds
// `additionalProperties: false` to both create schemas), so a field added
// to CreateInput for client-side use must not reach the wire just by
// existing. Anything sent here has to be a property of CreateQurlRequest —
// TestMintBodiesCarryOnlyDeclaredFields is the guard.
type createQurlBody struct {
	// TODO(upstream-contract): qurl-service #2312 accepts this opt-in on managed hosts.
	IncludeIssuerProof bool   `json:"include_issuer_proof,omitempty"`
	TargetURL          string `json:"target_url,omitempty"`
	// `label` per CreateQurlRequest (not `description`).
	Label           string        `json:"label,omitempty"`
	ExpiresIn       string        `json:"expires_in,omitempty"`
	OneTimeUse      bool          `json:"one_time_use,omitempty"`
	MaxSessions     int           `json:"max_sessions,omitempty"`
	SessionDuration string        `json:"session_duration,omitempty"`
	AccessPolicy    *AccessPolicy `json:"access_policy,omitempty"`
}

// createForResourceBody is the wire shape for `POST
// /v1/resources/{id}/qurls`. Mirrors the qURL service's
// `CreateQurlForResourceRequest` schema (resource id rides in the URL
// path, so it doesn't repeat in the body; target_url is absent for
// the same reason — the resource already owns it).
type createForResourceBody struct {
	// TODO(upstream-contract): qurl-service #2312 accepts this opt-in on managed hosts.
	IncludeIssuerProof bool `json:"include_issuer_proof,omitempty"`
	// `label` per CreateQurlForResourceRequest (not `description`).
	Label     string `json:"label,omitempty"`
	ExpiresIn string `json:"expires_in,omitempty"`
	// Always sent: the service defaults an omitted one_time_use to true on a
	// tunnel, so false must be explicit for a reusable link.
	// TODO(upstream-contract): qurl-service's tunnel one_time_use default.
	OneTimeUse      bool          `json:"one_time_use"`
	MaxSessions     int           `json:"max_sessions,omitempty"`
	SessionDuration string        `json:"session_duration,omitempty"`
	AccessPolicy    *AccessPolicy `json:"access_policy,omitempty"`
}

// --- Resources ---
//
// These methods target the resource surface in qurl-service: alias
// fields on `Resource`, the `GET /v1/resources/{id}` lookup, and
// nullable `alias` on `PATCH /v1/resources/{id}`. That schema has shipped;
// the Slack `setalias`/`get`/`aliases` flows call against it.

// Resource represents a qURL resource (the durable object behind a qURL link).
//
// Field shapes mirror the `ResourceData` schema in
// `qurl-service/api/openapi.yaml` post-PR-3a.2; consumers should treat
// unknown fields as best-effort. Fields not yet on the OpenAPI surface
// (Alias, UpdatedAt, AccessPolicy) are added in anticipation of the PR-3a.2
// schema landing — until then they will be the zero value on the wire.
// `owner_id` is intentionally omitted because the live ResourceData schema
// doesn't expose it (it's derived from auth); add it here only if/when the
// server starts returning it.
type Resource struct {
	ResourceID string `json:"resource_id"`
	TargetURL  string `json:"target_url,omitempty"`
	// Type is one of "url" (target-URL proxy, default) or "tunnel"
	// (FRP-backed reverse tunnel). Mirrors the qurl-service
	// `ResourceType` enum.
	Type string `json:"type,omitempty"`
	// Slug is the owner-scoped immutable tunnel sidecar slug. It is present
	// only for tunnel resources.
	Slug         string `json:"slug,omitempty"`
	Alias        string `json:"alias,omitempty"`
	CustomDomain string `json:"custom_domain,omitempty"`
	Description  string `json:"description,omitempty"`
	// Status is one of [StatusActive] or [StatusRevoked] per the
	// `ResourceData` schema in qurl-service/api/openapi.yaml. The
	// qURL-only wire statuses ("expired" / "consumed") don't apply at
	// the resource level — resource state is binary (live or revoked);
	// per-qURL TTL/one-time semantics live on the qURL objects, which
	// this client no longer models (the token-era CLI was their only
	// consumer).
	Status string `json:"status"`
	// CreatedAt uses `omitzero` (Go 1.24+) — it honors the time.Time
	// zero value, eliding "0001-01-01T00:00:00Z" from the wire when
	// the field is unset on a response.
	CreatedAt time.Time `json:"created_at,omitzero"`
	// UpdatedAt is also a time.Time + omitzero now that we're on
	// Go 1.24+. The pre-1.24 *time.Time idiom is no longer needed —
	// keeping it as a value avoids the nil-vs-zero ambiguity for a
	// field that's structurally just "missing on the wire".
	UpdatedAt    time.Time     `json:"updated_at,omitzero"`
	AccessPolicy *AccessPolicy `json:"access_policy,omitempty"`
	// KnockResourceID is the client-safe NHP resource_id the tunnel sidecar
	// knocks before dialing FRP. It is surfaced on tunnel resource creates.
	KnockResourceID string `json:"knock_resource_id,omitempty"`
	// ConnectorRoutingID is the opaque DNS-safe FRP routing label. It is
	// distinct from the public-key ResourceID and must be passed to connectors
	// verbatim rather than derived client-side.
	ConnectorRoutingID string `json:"connector_routing_id,omitempty"`
	// CRID is the resource's permanent public identifier.
	CRID string `json:"crid,omitempty"`
	// ConsumerAccessVersion is the revision of the resource's consumer access
	// policy; zero means it never had one. A resource that has or had one
	// issues no bearer links: recipients enter by its CRID and verify there.
	// TODO(upstream-contract): qurl-service `consumer_access_version`, and its
	// rule that a resource that has or had a policy never mints a bearer link.
	ConsumerAccessVersion int64 `json:"consumer_access_version,omitempty"`
}

// SharingState is the account-authorized lifecycle state for one tunnel.
// NHP admission remains resource/session bound; this HTTP surface controls
// customer intent and provides the serving observation used by guided setup.
type SharingState struct {
	ResourceID      string `json:"resource_id"`
	CRID            string `json:"crid"`
	DesiredState    string `json:"desired_state"`
	ServingEpoch    uint64 `json:"serving_epoch"`
	ConnectionState string `json:"connection_state"`
}

// UnmarshalJSON requires the lifecycle fence to be present even for an off
// resource. A missing or null epoch must not silently become zero because
// Slack uses the prior epoch to determine whether an ambiguous restart was
// accepted exactly once.
func (s *SharingState) UnmarshalJSON(data []byte) error {
	if s == nil {
		return errors.New("sharing state is nil")
	}
	seen, err := validateSharingStateFields(data)
	if err != nil {
		return err
	}
	type sharingStateWire struct {
		ResourceID      string          `json:"resource_id"`
		CRID            string          `json:"crid"`
		DesiredState    string          `json:"desired_state"`
		ServingEpoch    json.RawMessage `json:"serving_epoch"`
		ConnectionState string          `json:"connection_state"`
	}
	var wire sharingStateWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if !seen["serving_epoch"] {
		return errors.New("sharing response is missing serving_epoch")
	}
	encodedEpoch := strings.TrimSpace(string(wire.ServingEpoch))
	if encodedEpoch == "" || strings.IndexFunc(encodedEpoch, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return errors.New("sharing response serving_epoch must be an unsigned decimal integer")
	}
	servingEpoch, err := strconv.ParseUint(encodedEpoch, 10, 64)
	if err != nil {
		return fmt.Errorf("sharing response serving_epoch: %w", err)
	}
	*s = SharingState{
		ResourceID: wire.ResourceID, CRID: wire.CRID, DesiredState: wire.DesiredState,
		ServingEpoch: servingEpoch, ConnectionState: wire.ConnectionState,
	}
	return nil
}

func validateSharingStateFields(data []byte) (map[string]bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	first, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if delimiter, ok := first.(json.Delim); !ok || delimiter != '{' {
		return nil, errors.New("sharing response must be an object")
	}
	known := map[string]bool{
		"resource_id": true, "crid": true, "desired_state": true,
		"serving_epoch": true, "connection_state": true,
	}
	seen := make(map[string]bool, len(known))
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name, ok := field.(string)
		if !ok {
			return nil, errors.New("sharing response field name is invalid")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if !known[name] {
			continue
		}
		if seen[name] {
			return nil, fmt.Errorf("sharing response has duplicate %s", name)
		}
		seen[name] = true
	}
	last, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if delimiter, ok := last.(json.Delim); !ok || delimiter != '}' {
		return nil, errors.New("sharing response object is incomplete")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("sharing response has trailing JSON")
		}
		return nil, err
	}
	return seen, nil
}

type sharingUpdate struct {
	DesiredState string `json:"desired_state"`
}

// CreateResourceInput is the input for `POST /v1/resources`. Idempotent on
// `(owner_id, target_url_hash)` — repeat calls with the same target return
// the existing resource. Per the PR-3a.2 contract, supplying `Alias` here
// when a matching resource exists *without* an alias yields 409
// `alias_in_use`; callers must use UpdateResource to set alias on an
// already-existing resource.
type CreateResourceInput struct {
	// TargetURL is required when Type is empty or "url"; the client
	// fails fast with ErrCreateResourceRequiresTargetURL otherwise.
	// `omitempty` is load-bearing for the type=tunnel branch where
	// TargetURL is legitimately empty.
	TargetURL string `json:"target_url,omitempty"`
	// Type is one of "url" (default; required for target-URL proxies)
	// or "tunnel". When type=tunnel, TargetURL is ignored server-side.
	// Mirrors the qurl-service `ResourceType` enum.
	Type string `json:"type,omitempty"`
	// Slug is the per-owner stable tunnel handle for type=tunnel resources.
	// When paired with FindOrCreate it lets headless sidecars reserve or
	// recover a tunnel resource without the caller knowing the resource_id.
	Slug string `json:"slug,omitempty"`
	// FindOrCreate requests the server's idempotent resource lookup/create
	// path. For type=tunnel this keys on (owner, slug).
	FindOrCreate bool `json:"find_or_create,omitempty"`
	// Alias: empty string elides via `omitempty` and yields a resource
	// with no alias. Server validates non-empty values against
	// `^[a-z][a-z0-9-]{1,62}[a-z0-9]$`. If a caller passes an empty
	// string from upstream input intending an alias, they'll silently
	// get a no-alias create — pre-validate at the caller if that's a
	// concern. (Note the asymmetry with [UpdateResourceInput.Alias],
	// which is `*string` and rejects `&""` client-side: a `string`
	// can't distinguish "unset" from "empty" without an extra sentinel,
	// and the create surface accepts the silent-no-alias semantic so
	// callers can pass an optional alias literal.)
	Alias        string `json:"alias,omitempty"`
	CustomDomain string `json:"custom_domain,omitempty"`
	// Name is the public name recipients see (link page, previews, their
	// saved passkey). The service requires it to create a URL or tunnel
	// resource and ignores it when find-or-create reuses one. Never derive
	// it from TargetURL or Description: that would publish a hidden origin.
	// TODO(upstream-contract): qurl-service CreateResourceRequest.name.
	Name         string        `json:"name,omitempty"`
	Description  string        `json:"description,omitempty"`
	AccessPolicy *AccessPolicy `json:"access_policy,omitempty"`
}

// CredentialClaim narrows an enrollment token to one resource.
type CredentialClaim struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// CreateAPIKeyInput is the kind-first input for `POST /v1/api-keys`.
type CreateAPIKeyInput struct {
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	Target    string            `json:"target,omitempty"`
	Claims    []CredentialClaim `json:"claims,omitempty"`
	ExpiresIn string            `json:"expires_in,omitempty"`

	// IdempotencyKey, when non-empty, is sent as the Idempotency-Key
	// request header so retries replay the same plaintext key.
	IdempotencyKey string `json:"-"`
}

// APIKey represents an API key create response. APIKey is populated only on
// create; list/update responses never return plaintext keys.
type APIKey struct {
	KeyID     string            `json:"key_id,omitempty"`
	APIKey    string            `json:"api_key,omitempty"`
	KeyPrefix string            `json:"key_prefix,omitempty"`
	Name      string            `json:"name,omitempty"`
	Scopes    []string          `json:"scopes,omitempty"`
	Status    string            `json:"status,omitempty"`
	CreatedAt time.Time         `json:"created_at,omitzero"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	Target    string            `json:"target,omitempty"`
	Claims    []CredentialClaim `json:"claims,omitempty"`
	// Legacy response fields, decoded so a pre-cutover producer's response
	// still round-trips rather than erroring at the decode layer. Decoding is
	// not acceptance: callers that require a kind-first credential check Kind
	// and Target and fail closed (see the Slack Connector enrollment path). No
	// production code reads these, and they are absent from CreateAPIKeyInput,
	// so this client cannot send them. Drop both once every environment is on
	// the kind-first API.
	KeyType    string `json:"key_type,omitempty"`
	TunnelSlug string `json:"tunnel_slug,omitempty"`
}

// UpdateResourceInput is the input for `PATCH /v1/resources/{id}`.
//
// Pointer fields distinguish "field absent" (caller didn't provide it,
// server keeps existing value) from "field present with zero value"
// (server should accept the zero).
//
// Clear semantics are asymmetric across fields by design:
//   - Description, CustomDomain — pass `&""` to clear; the empty string
//     is a valid wire value the server accepts as a clear signal.
//   - Alias — has a sentinel `ClearAlias bool`. The server's regex
//     `^[a-z][a-z0-9-]{1,62}[a-z0-9]$` rejects `""`, so the empty-string
//     pointer is reserved as a footgun guard ([Client.UpdateResource]
//     fails fast with [ErrUpdateResourceAliasEmpty]).
//
// Setting Alias and ClearAlias together is invalid and rejected
// client-side ([ErrUpdateResourceAliasClearExclusive]). An entirely
// empty input (no fields populated) is also rejected
// ([ErrUpdateResourceNoFieldsSet]) — symmetric with Create's
// no-target guard.
//
// Retries without an IdempotencyKey require field-idempotent updates:
// an ambiguous 5xx can repeat counters, appends, or per-call audit entries.
type UpdateResourceInput struct {
	// TODO(upstream-contract): qURL must honor retry keys on resource PATCHes.
	// IdempotencyKey is an optional retry key sent only as a request header.
	// Use a new key per distinct update; reuse it only for retries of that update.
	// See [HeaderIdempotencyKey] for key construction.
	IdempotencyKey string `json:"-"`
	// Description: pass `&""` to clear the field server-side (no
	// `ClearDescription` sentinel — the empty string is the clear
	// semantic). Pass nil to leave unchanged. NOT trimmed by the
	// client — surrounding whitespace round-trips verbatim; callers
	// who care should pre-trim.
	Description *string `json:"description,omitempty"`
	// Alias sets the resource's alias when non-nil. Must NOT be a pointer
	// to the empty string — use ClearAlias=true to clear. The empty-string
	// pointer is reserved as a fail-fast footgun guard because the server
	// regex `^[a-z][a-z0-9-]{1,62}[a-z0-9]$` would 400 on `""` anyway —
	// the client raises a clearer error than the server's generic message.
	Alias *string `json:"alias,omitempty"`
	// ClearAlias=true sends `alias: null` to the server, removing
	// any existing alias. Mutually exclusive with a non-nil Alias.
	// Alias is the only field with a sentinel-clear; Description and
	// CustomDomain use the `&""` convention because their server-side
	// validators accept the empty string as a clear signal.
	ClearAlias bool `json:"-"`
	// CustomDomain: pass `&""` to clear the custom domain mapping (same
	// convention as Description). Pass nil to leave unchanged. NOT
	// trimmed by the client (consistent with Description).
	CustomDomain *string `json:"custom_domain,omitempty"`
}

// MarshalJSON translates the client clear flag to the API's nullable alias.
// TODO(upstream-contract): keep null/omission aligned with UpdateResourceRequest.
func (in UpdateResourceInput) MarshalJSON() ([]byte, error) {
	type wireInput UpdateResourceInput
	var alias any
	if in.Alias != nil || in.ClearAlias {
		alias = in.Alias // A typed nil pointer encodes explicit JSON null.
	}
	return json.Marshal(struct {
		wireInput
		Alias any `json:"alias,omitempty"`
	}{wireInput: wireInput(in), Alias: alias})
}

// hasAnyFieldSet reports whether the input has at least one mutable
// field populated. Used by UpdateResource to fail fast on the no-op
// PATCH `{}` case.
//
// Keep in sync with [UpdateResourceInput] fields — adding a new
// mutable field without updating this method silently allows a no-op
// PATCH that exercises only the new field. (No reflection: the
// 4-field surface doesn't justify it.)
func (in *UpdateResourceInput) hasAnyFieldSet() bool {
	return in.Description != nil ||
		in.Alias != nil ||
		in.ClearAlias ||
		in.CustomDomain != nil
}

// CreateResource creates a (or returns the existing) qURL resource.
//
// CreateResource is server-side idempotent on `(owner_id, target_url_hash)`:
// repeating the same body returns the existing resource. A caller-supplied
// Idempotency-Key would still be useful for layered retry semantics on top
// of side-effecting Slack/Discord triggers; that plumbing is tracked at
// #148 alongside the other write methods.
func (c *Client) CreateResource(ctx context.Context, input *CreateResourceInput) (*Resource, error) {
	if input == nil {
		return nil, ErrCreateResourceNilInput
	}
	// TargetURL handling by Type:
	//   - "" / [ResourceTypeURL] — TargetURL required (uniquely
	//     identifies the resource on `(owner_id, target_url_hash)`).
	//   - [ResourceTypeTunnel]   — TargetURL must be empty (server
	//     ignores it; a stale value usually indicates copy-pasted
	//     literals).
	//   - default                — unknown type; pass through and let
	//     the server be the authority. This keeps the client
	//     forward-compatible with future ResourceType values without
	//     a release dependency. The trade-off is that a typo (e.g.
	//     "urll") skips the TargetURL validator and the caller learns
	//     about it from a server 400 instead of a Go-typed error;
	//     forward-compat won out here because the server's enum
	//     enforcement is authoritative anyway.
	// For known types: server returns 400 either way; failing fast
	// saves a round-trip and yields a typed Go error.
	switch input.Type {
	case "", ResourceTypeURL:
		if input.TargetURL == "" {
			return nil, ErrCreateResourceRequiresTargetURL
		}
	case ResourceTypeTunnel:
		if input.TargetURL != "" {
			return nil, ErrCreateResourceTunnelRejectsTargetURL
		}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal create resource input: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/resources", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	var out Resource
	if _, err := c.do(req, &out, "POST /v1/resources"); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetResource retrieves one resource by its public resource identity.
// resourceID must be the resource_id (the public key); the service also accepts
// a CRID on this path, but the response identity check here rejects it.
func (c *Client) GetResource(ctx context.Context, resourceID string) (*Resource, error) {
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return nil, ErrGetResourceEmptyID
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/resources/"+url.PathEscape(resourceID), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	// TODO(upstream-contract): qurl-service ResourceDetailResponse nests the
	// resource under data.resource beside a qurls preview; mirrored by
	// (*client).Resource in apps/cli/internal/api/rest.go (which also accepts
	// CRIDs). The flat pre-#161 shape is rejected so contract drift fails loudly.
	var out struct {
		Resource *Resource `json:"resource"`
	}
	if _, err := c.do(req, &out, "GET /v1/resources/:id"); err != nil {
		return nil, err
	}
	if out.Resource == nil {
		return nil, errors.New("get resource response has no resource (data or data.resource absent)")
	}
	if out.Resource.ResourceID != resourceID {
		return nil, fmt.Errorf("get resource response identity does not match request (want %q, got %q)", resourceID, out.Resource.ResourceID)
	}
	if strings.TrimSpace(out.Resource.Type) == "" {
		return nil, errors.New("get resource response has no type")
	}
	return out.Resource, nil
}

// Identity is the account identity behind the client credential (GET /v1/me).
//
// TODO(upstream-contract): mirrors qurl-service `GET /v1/me` (`owner_id`,
// `api_key` present only for API-key principals).
type Identity struct {
	// OwnerID is the principal behind the credential: the account owner for
	// an API key, the calling user for a delegated credential. Callers that
	// need the account owner must check APIKey != nil.
	OwnerID string `json:"owner_id"`
	// APIKey is present only when the request was authenticated by an API key.
	APIKey *IdentityAPIKey `json:"api_key,omitempty"`
}

// IdentityAPIKey identifies the API key behind an Identity.
type IdentityAPIKey struct {
	KeyID string `json:"key_id,omitempty"`
}

// Me returns the account identity behind the client credential (GET /v1/me).
// OwnerID is the durable account owner the headless share config must name.
func (c *Client) Me(ctx context.Context) (*Identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/me", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	var out Identity
	if _, err := c.do(req, &out, "GET /v1/me"); err != nil {
		return nil, err
	}
	out.OwnerID = strings.TrimSpace(out.OwnerID)
	if out.OwnerID == "" {
		return nil, errors.New("identity response missing owner_id")
	}
	if out.APIKey != nil && strings.TrimSpace(out.APIKey.KeyID) == "" {
		// An api_key object without key_id is not proof of an API-key principal.
		out.APIKey = nil
	}
	return &out, nil
}

// GetSharing retrieves authoritative desired and observed sharing state.
func (c *Client) GetSharing(ctx context.Context, resourceID string) (*SharingState, error) {
	return c.doSharing(ctx, http.MethodGet, resourceID, nil, "GET /v1/resources/:id/sharing", true)
}

// SetSharing changes authoritative sharing intent to on or off.
func (c *Client) SetSharing(ctx context.Context, resourceID, desired string) (*SharingState, error) {
	if desired != desiredStateOn && desired != desiredStateOff {
		return nil, fmt.Errorf("sharing desired_state %q must be on or off", desired)
	}
	return c.doSharing(ctx, http.MethodPut, resourceID, &sharingUpdate{DesiredState: desired}, "PUT /v1/resources/:id/sharing", true)
}

// RestartSharing always turns sharing on and advances the serving epoch.
func (c *Client) RestartSharing(ctx context.Context, resourceID string) (*SharingState, error) {
	// Restart is deliberately not replayed: every accepted POST advances the
	// serving epoch, and the service does not yet expose an idempotency key for
	// this route. A lost response is reconciled by the guided-install caller
	// with an authoritative GET instead of silently sending a second POST.
	return c.doSharing(ctx, http.MethodPost, resourceID, nil, "POST /v1/resources/:id/sharing/restart", false)
}

func (c *Client) doSharing(ctx context.Context, method, resourceID string, input any, label string, allowRetry bool) (*SharingState, error) {
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return nil, ErrSharingResourceEmptyID
	}
	path := c.baseURL + "/v1/resources/" + url.PathEscape(resourceID) + "/sharing"
	if method == http.MethodPost {
		path += "/restart"
	}
	var body io.Reader = http.NoBody
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return nil, fmt.Errorf("marshal sharing input: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	var out SharingState
	request := c.do
	if !allowRetry {
		request = c.doOnce
	}
	if _, err := request(req, &out, label); err != nil {
		return nil, err
	}
	if err := validateSharingState(resourceID, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ResourceKeyDER decodes a resource_id to the DER public key that its CRID
// fingerprints, so a caller can check a CRID with crid.KeyMatches. ok is false
// when the value is not canonical unpadded base64url, such as a URL; other bytes
// that decode, such as some legacy ids, simply fail crid.KeyMatches.
//
// TODO(upstream-contract): qurl-service encodes resource_id as unpadded
// base64url.
func ResourceKeyDER(resourceID string) (der []byte, ok bool) {
	der, err := base64.RawURLEncoding.Strict().DecodeString(resourceID)
	if err != nil || len(der) == 0 || base64.RawURLEncoding.EncodeToString(der) != resourceID {
		return nil, false
	}
	return der, true
}

func validateSharingState(requestResourceID string, sharing *SharingState) error {
	if sharing == nil || sharing.ResourceID != requestResourceID {
		return errors.New("sharing response identity does not match request")
	}
	if sharing.CRID == "" {
		return errors.New("sharing response CRID is missing")
	}
	der, ok := ResourceKeyDER(sharing.ResourceID)
	if !ok {
		return errors.New("sharing response resource identity is invalid")
	}
	matched, err := crid.KeyMatches(sharing.CRID, der)
	if err != nil || !matched {
		return errors.New("sharing response CRID does not match resource identity")
	}
	switch sharing.DesiredState {
	case desiredStateOff:
		if sharing.ConnectionState != "stopped" {
			return errors.New("sharing response off state must be stopped")
		}
	case desiredStateOn:
		if sharing.ServingEpoch == 0 {
			return errors.New("sharing response on state requires a positive serving epoch")
		}
		if sharing.ConnectionState != "connecting" && sharing.ConnectionState != "serving" {
			return errors.New("sharing response on state must be connecting or serving")
		}
	default:
		return errors.New("sharing response desired state is invalid")
	}
	if sharing.ConnectionState == "stopped" && sharing.DesiredState != desiredStateOff {
		return errors.New("sharing response stopped state requires desired off")
	}
	return nil
}

// CreateAPIKey creates a qURL credential. Slack onboarding uses it to mint a
// short-lived, one-shot enrollment token bound to one Connector resource.
func (c *Client) CreateAPIKey(ctx context.Context, input *CreateAPIKeyInput) (*APIKey, error) {
	if input == nil {
		return nil, ErrCreateAPIKeyNilInput
	}
	// Kind presence is structural, so it is checked before the
	// idempotency-key bytes (a request-decoration error) — a caller missing
	// both should learn about the missing kind first.
	//
	// Checked trimmed but sent as given: unlike RevokeAPIKey/DeleteResource,
	// which normalize their own string parameters, input is a caller-owned
	// pointer and writing back would mutate the caller's struct. A padded kind
	// is a caller bug the server will reject on its own; the guard only has to
	// catch the empty case.
	if strings.TrimSpace(input.Kind) == "" {
		return nil, ErrCreateAPIKeyMissingKind
	}
	if err := validateIdempotencyKey(input.IdempotencyKey); err != nil {
		return nil, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal create api key input: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/api-keys", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if input.IdempotencyKey != "" {
		req.Header.Set(HeaderIdempotencyKey, input.IdempotencyKey)
	}

	var out APIKey
	if _, err := c.do(req, &out, "POST /v1/api-keys"); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeAPIKey revokes a qURL API key by key_id.
func (c *Client) RevokeAPIKey(ctx context.Context, keyID string) error {
	keyID = strings.TrimSpace(keyID)
	if err := ValidateAPIKeyID(keyID); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/v1/api-keys/"+url.PathEscape(keyID), http.NoBody)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	_, err = c.do(req, nil, "DELETE /v1/api-keys/:key_id")
	return err
}

// DeleteResource revokes a resource by its opaque REST ID. The server revokes the
// resource AND every qURL minted against it (DELETE /v1/resources/{id} —
// "Revoke resource and all its qURLs"); the action is not reversible.
// resourceID must be resolved — callers holding a slug/alias must
// resolve it first (see the Slack bot's resolveTokenForGet). A 200/204 maps to
// nil; 404/401/403/5xx surface as a *APIError for the caller to map.
func (c *Client) DeleteResource(ctx context.Context, resourceID string) error {
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return ErrDeleteResourceEmptyID
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/v1/resources/"+url.PathEscape(resourceID), http.NoBody)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	_, err = c.do(req, nil, "DELETE /v1/resources/:id")
	return err
}

// UpdateResource updates a resource's mutable properties (alias, description,
// access policy, etc.). resourceID is opaque; alias-keyed updates
// must first resolve the alias to its resource_id.
//
// Validation order (first match wins): trim resourceID → empty
// resourceID → nil input → no-fields-set → retry key → trim Alias → exclusivity
// → empty-Alias-pointer. The exclusivity-before-empty-pointer leg is
// pinned by TestUpdateResourceEmptyAliasPlusClearAliasReportsExclusivityFirst;
// the alias-trim leg is pinned by TestUpdateResourceTrimsAliasPointer
// and TestUpdateResourceWhitespaceOnlyAliasRejected.
//
// Retry semantics: do() preserves the buffered body and optional retry key.
// Without a key, callers must use field-idempotent updates.
func (c *Client) UpdateResource(ctx context.Context, resourceID string, input *UpdateResourceInput) (*Resource, error) {
	// Normalize then validate: surrounding whitespace is silently
	// stripped so " r_existing01 " hits the wire as
	// /v1/resources/r_existing01 (not /v1/resources/%20r_existing01%20),
	// and a whitespace-only input is rejected as empty.
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return nil, ErrUpdateResourceEmptyID
	}
	if input == nil {
		return nil, ErrUpdateResourceNilInput
	}
	if !input.hasAnyFieldSet() {
		return nil, ErrUpdateResourceNoFieldsSet
	}
	if err := validateIdempotencyKey(input.IdempotencyKey); err != nil {
		return nil, err
	}
	// Trim *input.Alias for symmetry with the resourceID trim contract.
	// Shallow-copy input so the trim doesn't mutate the caller's struct,
	// then re-point Alias at the trimmed value. The trimmed string is
	// what hits the wire and what the empty-pointer guard below sees.
	//
	// Note: this is a shallow copy — pointer fields like Description
	// still alias the caller's data. Today only Alias gets retargeted;
	// adding more normalization (e.g. trimming Description/CustomDomain)
	// would need either a deeper copy or per-field copy-on-mutate.
	if input.Alias != nil {
		trimmed := strings.TrimSpace(*input.Alias)
		copyInput := *input
		copyInput.Alias = &trimmed
		input = &copyInput
	}
	// Order: the exclusivity check runs before the empty-pointer
	// footgun guard. A caller passing both `Alias: &""` and
	// `ClearAlias: true` learns about the structural conflict first
	// (the actionable fix is "pick one"); the empty-pointer error
	// is the footgun guard for the single-field case.
	if input.Alias != nil && input.ClearAlias {
		return nil, ErrUpdateResourceAliasClearExclusive
	}
	if input.Alias != nil && *input.Alias == "" {
		return nil, ErrUpdateResourceAliasEmpty
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal update resource input: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.baseURL+"/v1/resources/"+url.PathEscape(resourceID), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	if input.IdempotencyKey != "" {
		req.Header.Set(HeaderIdempotencyKey, input.IdempotencyKey)
	}

	var out Resource
	if _, err := c.do(req, &out, "PATCH /v1/resources/:id"); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListResourcesInput is the paginated input shape for [Client.ListResources].
// Mirrors the qurl-service `GET /v1/resources` query parameters
// (`cursor`, `limit`, `slug`).
type ListResourcesInput struct {
	// Limit caps the number of items returned in one page. Server
	// accepts 1-100; zero falls back to the server default.
	Limit int
	// Cursor is the opaque next-page handle from a previous response.
	Cursor string
	// Slug filters to a single owner-scoped tunnel resource by immutable
	// sidecar slug. The server returns a 0- or 1-item list and ignores
	// cursor/limit when this is set.
	Slug string
}

// ListResourcesOutput is the response shape from [Client.ListResources].
type ListResourcesOutput struct {
	Resources  []Resource
	NextCursor string
	HasMore    bool
}

// listResourcesMaxLimit is the server-enforced upper bound on the
// `/v1/resources?limit=` query parameter (qurl-service rejects
// `limit > 100` with a 400). Lifted to a constant so the boundary
// clamp in [Client.ListResources] keeps a bad-math caller from ever
// reaching the server.
const listResourcesMaxLimit = 100

// ListResources retrieves a paginated list of resources for the
// authenticated workspace. Used by Slack's `/qurl list` to render
// copy-paste-ready `$<alias>` / `$<resource_id>` rows.
//
// `input.Limit` is clamped to [listResourcesMaxLimit] before the
// request fires — the server returns a 400 on overshoot, but the
// boundary check here means a handler with bad math gets a clean
// page instead of an upstream error.
func (c *Client) ListResources(ctx context.Context, input ListResourcesInput) (*ListResourcesOutput, error) {
	params := url.Values{}
	if input.Limit > listResourcesMaxLimit {
		input.Limit = listResourcesMaxLimit
	}
	if input.Limit > 0 {
		params.Set("limit", strconv.Itoa(input.Limit))
	}
	if input.Cursor != "" {
		params.Set("cursor", input.Cursor)
	}
	if input.Slug != "" {
		params.Set("slug", input.Slug)
	}
	path := c.baseURL + "/v1/resources"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	var resources []Resource
	meta, err := c.do(req, &resources, "GET /v1/resources")
	if err != nil {
		return nil, err
	}
	out := &ListResourcesOutput{Resources: resources}
	if out.Resources == nil {
		// Normalize nil → empty slice so callers can range over it
		// without a nil-guard.
		out.Resources = []Resource{}
	}
	if meta != nil {
		out.NextCursor = meta.NextCursor
		out.HasMore = meta.HasMore
	}
	return out, nil
}

// --- Quota ---

// QuotaOutput holds quota information.
type QuotaOutput struct {
	Plan        string      `json:"plan"`
	PeriodStart time.Time   `json:"period_start"`
	PeriodEnd   time.Time   `json:"period_end"`
	RateLimits  *RateLimits `json:"rate_limits,omitempty"`
	Usage       *UsageInfo  `json:"usage,omitempty"`
}

// RateLimits holds rate limit configuration.
type RateLimits struct {
	CreatePerMinute  int `json:"create_per_minute"`
	CreatePerHour    int `json:"create_per_hour"`
	ListPerMinute    int `json:"list_per_minute"`
	ResolvePerMinute int `json:"resolve_per_minute"`
	MaxActiveQURLs   int `json:"max_active_qurls"`
}

// UsageInfo holds usage statistics.
type UsageInfo struct {
	QURLsCreated       int     `json:"qurls_created"`
	ActiveQURLs        int     `json:"active_qurls"`
	ActiveQURLsPercent float64 `json:"active_qurls_percent"`
	TotalAccesses      int     `json:"total_accesses"`
}

// GetQuota retrieves quota information.
func (c *Client) GetQuota(ctx context.Context) (*QuotaOutput, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/quota", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	var out QuotaOutput
	if _, err := c.do(req, &out, "GET /v1/quota"); err != nil {
		return nil, err
	}
	return &out, nil
}

// ErrInvalidAccessRules is returned when GET /v1/me/access-rules answers
// without a rule list.
var ErrInvalidAccessRules = errors.New("access rules: response has no items")

// AccessRules returns the saved access rules of the qURL account that owns
// the API key (GET /v1/me/access-rules). Rules keep fields this client does
// not model, so HasUnknownFields reports a rule that is unsafe to apply.
func (c *Client) AccessRules(ctx context.Context) ([]qurl.AccessRule, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/me/access-rules", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	// TODO(upstream-contract): the service returns the whole library (at most
	// 100 rules) in one unpaginated response.
	var out struct {
		Items []qurl.AccessRule `json:"items"`
	}
	// One attempt: it sits on a slash command's deadline, and callers retry.
	if _, err := c.doOnce(req, &out, "GET /v1/me/access-rules"); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return nil, ErrInvalidAccessRules
	}
	return out.Items, nil
}

// --- Error types (RFC 7807) ---

// APIError represents an error response from the qURL API.
type APIError struct {
	StatusCode    int
	Code          string
	Title         string
	Detail        string
	InvalidFields map[string]string
	RequestID     string
	RetryAfter    int // seconds, from Retry-After header (429)
}

// Error returns a human-readable error message.
func (e *APIError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s (%d): %s", e.Title, e.StatusCode, e.Detail)
	}
	return fmt.Sprintf("%s (%d)", e.Title, e.StatusCode)
}

// apiErrorEnvelope is the wire format for API error responses.
type apiErrorEnvelope struct {
	Error *apiErrorDetail `json:"error"`
	Meta  *ResponseMeta   `json:"meta,omitempty"`
}

type apiErrorDetail struct {
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Status        int               `json:"status"`
	Detail        string            `json:"detail"`
	Code          string            `json:"code"`
	InvalidFields map[string]string `json:"invalid_fields,omitempty"`
}

// --- HTTP plumbing ---

func (c *Client) do(req *http.Request, out any, endpoint string) (*ResponseMeta, error) {
	return c.doWithRetryLimit(req, out, endpoint, c.maxRetries)
}

func (c *Client) doOnce(req *http.Request, out any, endpoint string) (*ResponseMeta, error) {
	return c.doWithRetryLimit(req, out, endpoint, 0)
}

func (c *Client) doWithRetryLimit(req *http.Request, out any, endpoint string, maxRetries int) (*ResponseMeta, error) {
	req.Header.Set("Content-Type", "application/json")
	// NOTE: If you add header logging, redact the Authorization value to avoid leaking API keys.
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	// Buffer body for potential retries. Always done even when maxRetries=0
	// because the cost is negligible for the small JSON payloads this client sends.
	var bodyBytes []byte
	if req.Body != nil && req.Body != http.NoBody {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("buffer request body: %w", err)
		}
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := c.waitForRetry(req.Context(), attempt, lastErr); err != nil {
				return nil, err
			}
			// Reset body for retry.
			if bodyBytes != nil {
				req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}
		}

		c.logf("--> %s %s", req.Method, endpoint)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("http request: %w", err)
			if attempt < maxRetries {
				continue
			}
			return nil, lastErr
		}

		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB max response
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read response: %w", err)
		}

		c.logf("<-- %d %s (%d bytes)", resp.StatusCode, http.StatusText(resp.StatusCode), len(respBody))

		if resp.StatusCode >= 400 {
			apiErr := c.parseError(resp, respBody)
			if isRetryable(resp.StatusCode) && attempt < maxRetries {
				lastErr = apiErr
				continue
			}
			return nil, apiErr
		}

		return c.parseSuccess(respBody, out)
	}

	return nil, lastErr
}

func (c *Client) parseSuccess(respBody []byte, out any) (*ResponseMeta, error) {
	// 204 No Content or empty body — nothing to parse.
	if len(respBody) == 0 {
		return &ResponseMeta{}, nil
	}

	// Unwrap response envelope.
	var envelope apiResponse
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		// Fallback: try direct unmarshal (non-envelope response).
		if out != nil {
			if err2 := json.Unmarshal(respBody, out); err2 != nil {
				return nil, fmt.Errorf("unmarshal response: %w", err2)
			}
		}
		return &ResponseMeta{}, nil
	}

	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return nil, fmt.Errorf("unmarshal response data: %w", err)
		}
	}

	return envelope.Meta, nil
}

// isRetryable returns true for status codes that warrant a retry.
func isRetryable(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests ||
		statusCode == http.StatusBadGateway ||
		statusCode == http.StatusServiceUnavailable ||
		statusCode == http.StatusGatewayTimeout
}

// waitForRetry sleeps for the computed backoff delay or returns early if the context is canceled.
func (c *Client) waitForRetry(ctx context.Context, attempt int, lastErr error) error {
	delay := c.retryDelay(attempt, lastErr)
	c.logf("retry %d/%d after %s", attempt, c.maxRetries, delay)
	select {
	case <-time.After(delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// retryDelay computes the backoff delay for a retry attempt.
func (c *Client) retryDelay(attempt int, lastErr error) time.Duration {
	// Use Retry-After header if the last error was a rate limit.
	var apiErr *APIError
	if errors.As(lastErr, &apiErr) && apiErr.RetryAfter > 0 {
		return time.Duration(apiErr.RetryAfter) * time.Second
	}

	// Exponential backoff with jitter.
	delay := c.baseDelay * (1 << uint(attempt-1))
	if delay > c.maxDelay {
		delay = c.maxDelay
	}
	// Jitter: 50-100% of computed delay.
	half := int64(delay / 2)
	if half > 0 {
		n, err := rand.Int(rand.Reader, big.NewInt(half))
		if err == nil {
			delay = time.Duration(half + n.Int64())
		}
	}
	return delay
}

func (c *Client) parseError(resp *http.Response, body []byte) error {
	apiErr := &APIError{StatusCode: resp.StatusCode}

	// Try RFC 7807 envelope
	var envelope apiErrorEnvelope
	if json.Unmarshal(body, &envelope) == nil && envelope.Error != nil {
		apiErr.Code = envelope.Error.Code
		apiErr.Title = envelope.Error.Title
		apiErr.Detail = envelope.Error.Detail
		apiErr.InvalidFields = envelope.Error.InvalidFields
		if envelope.Meta != nil {
			apiErr.RequestID = envelope.Meta.RequestID
		}
	} else {
		// Fallback for non-standard errors
		apiErr.Title = http.StatusText(resp.StatusCode)
		apiErr.Detail = string(body)
	}

	// Ensure title is set
	if apiErr.Title == "" {
		apiErr.Title = http.StatusText(resp.StatusCode)
	}

	// Parse Retry-After for rate limiting
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
	}

	return apiErr
}

// parseRetryAfter parses the Retry-After header value as seconds, returning 0 if absent or invalid.
func parseRetryAfter(header string) int {
	secs, err := strconv.Atoi(header)
	if err != nil {
		return 0
	}
	return secs
}
