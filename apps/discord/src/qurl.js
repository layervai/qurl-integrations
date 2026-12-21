const { ml_dsa65 } = require('@noble/post-quantum/ml-dsa.js');
const { managedFetch } = require('./managed-fetch');
const {
  QURLClient,
  ERROR_CODE_NETWORK,
  ERROR_CODE_TIMEOUT,
} = require('@layervai/qurl');
const config = require('./config');
const logger = require('./logger');
const { AUDIT_EVENTS, REVOKE_BATCH_MAX_IDS } = require('./constants');
const {
  qurlPath,
  resourceIdLogRef,
  resourcePath,
  validateResourceId,
} = require('./utils/resource-id');
const { qurlApiError } = require('./utils/qurl-errors');
const { qurlIdForCleanup } = require('./utils/qurl-id');
const dns = require('dns').promises;

const { isPrivateHost } = require('./utils/private-host');

/**
 * qURL API client for the bot's link create / status / revoke calls, backed by
 * the @layervai/qurl SDK where it exposes the required route. This is the bot's
 * single command-side client (issue #830); the detect path in connector.js uses
 * the same SDK. Create and status use `/qurls`; ordinary-child revoke uses
 * `/resources/{crid}/qurls/{id}` (revokeOrdinaryLinks); whole-resource revoke
 * (`/resources`) remains only for the load-test sweep. The small GET /v1/me
 * shim below uses fetch because the SDK has no identity method — replace it
 * when the SDK exposes that route.
 *
 * This module adds only the concerns the SDK doesn't own:
 *   - the DEPENDENCY_AUTH_FAILURE audit emit on 401/403 (emit-once) and
 *     error-body redaction — in logs and in the errors it throws — see callQurl();
 *   - the SSRF guards for the user-supplied create target (isPrivateHost +
 *     assertNotPrivateAfterResolve), which are client-independent;
 *   - a non-echoing resource-ID guard and low-cardinality telemetry labels.
 */

// Request timeout + SDK retry budget. Pins the SDK's resilience to the budget
// the hand-rolled client documented before this consolidation: "3 attempts
// total (initial + 2 retries)". `maxRetries` counts RETRIES, so 2 ⇒ 3 total
// attempts; `timeout` is the per-attempt deadline (matching the old
// AbortSignal.timeout(30000)), and the whole-request deadline for the no-retry
// getIdentity shim below. We pin both rather than inherit SDK defaults so
// a future default drift can't silently change this path's behavior.
// (connector.js's resolve path pins maxRetries:3 — a separate call site we
// deliberately leave untouched here.)
const REQUEST_TIMEOUT_MS = 30000;
const MAX_RETRIES = 2;
// User-Agent the qURL service sees for the bot's calls. Preserved verbatim
// across the SDK migration (a literal wire identifier — see CLAUDE.md).
const USER_AGENT = 'qurl-discord-bot/1.0';
// Safe labels for status/revoke telemetry. The actual identifier is attacker-
// influenced; keeping the value out of route labels prevents an accidentally
// cross-wired credential from reaching logs or audit events.
const QURL_ID_LOG_PATH = '/qurls/:resourceId';
// Same wire route as QURL_ID_LOG_PATH, labelled separately so a child-to-parent
// lookup is distinguishable from a resource status read in logs.
const CHILD_QURL_LOG_PATH = '/qurls/:qurlId';
const RESOURCE_ID_LOG_PATH = '/resources/:resourceId';
const RESOURCE_QURL_LOG_PATH = '/resources/:resourceId/qurls/:qurlId';
// Ordinary-child revoke calls get one 10s attempt and share a batch deadline.
// TODO(upstream-contract): SDK GET retries can sleep for a long Retry-After
// without caller cancellation. Disable retries for this bounded user action;
// failed reads/deletes stay unconfirmed for the next explicit revoke attempt.
const ORDINARY_REVOKE_ATTEMPT_TIMEOUT_MS = 10_000;
const ORDINARY_REVOKE_MAX_RETRIES = 0;
// Each child can need a 10s lookup and a 10s delete, plus scheduling headroom.
const ORDINARY_REVOKE_BUDGET_PER_CALL_MS = 25_000;
const UNKNOWN_STATUS0_CODE = 'unknown_error';

// status-0 SDK error codes whose message the SDK synthesizes itself (no server
// body) — the only status-0 errors callQurl surfaces verbatim. See its
// REDACTION note: anything else at status 0 is re-wrapped, so the no-body-leak
// invariant holds structurally rather than by trusting SDK internals.
const SAFE_STATUS0_CODES = new Set([
  ERROR_CODE_NETWORK,
  ERROR_CODE_TIMEOUT,
]);

// Construct a per-call SDK client. Per-call (not cached) because each call
// carries its own apiKey (the bot is multi-tenant) and because these are rare
// control-plane calls, not a hot path; constructing here also means the client
// binds the live globalThis.fetch at call time. baseUrl is the bare API origin
// — the SDK prepends `/v1/...` itself.
// `signal` bounds every attempt and retry of every call made with this client;
// `timeout`/`maxRetries` override the per-attempt budget for that client only.
function makeClient(apiKey, { signal, timeout = REQUEST_TIMEOUT_MS, maxRetries = MAX_RETRIES } = {}) {
  const key = apiKey || config.QURL_API_KEY;
  if (!key) {
    throw new Error('QURL_API_KEY is not configured');
  }
  return new QURLClient({
    verifyMLDSA65: ml_dsa65.verify,
    apiKey: key,
    baseUrl: config.QURL_ENDPOINT,
    timeout,
    maxRetries,
    userAgent: USER_AGENT,
    ...(signal ? {
      fetch: async (url, init) => {
        signal.throwIfAborted();
        return managedFetch(url, {
          ...init,
          signal: init?.signal ? AbortSignal.any([signal, init.signal]) : signal,
        });
      },
    } : { fetch: managedFetch }),
  });
}

/**
 * Run a qURL call, layering on the bot-specific behaviors the SDK doesn't own.
 * `method`/`path` are low-cardinality labels for audit/log/error payloads; the
 * callee owns the actual wire path. Identifier-bearing routes use a static path
 * template so credentials accidentally passed as IDs cannot reach telemetry.
 * The raw-fetch identity call sets the same `.status` error field as the SDK so
 * it receives the same audit and redaction behavior.
 *
 *   - AUDIT: emit DEPENDENCY_AUTH_FAILURE on a 401/403 so the dependency-auth
 *     alarm fires independently of any caller's catch path. User-initiated
 *     credential checks can disable this because an expected rejected tenant
 *     key is not a service credential outage.
 *   - EMIT-ONCE INVARIANT: the SDK never retries 401/403 (its retryable set is
 *     {429, 502, 503, 504}), so this fires once per request, not once per
 *     attempt. If that ever changes, the audit count would multiply on a single
 *     auth failure. Pinned by tests/qurl-coverage.test.js.
 *   - REDACTION: never let a qURL error body escape this module. On an
 *     HTTP-status failure the SDK's `QURLError.message` is `Title (status):
 *     detail`, where `detail` is parsed from the server body (which can echo
 *     request headers or tokens). So for any positive status we log only status
 *     + code and re-throw a status-only Error (callers such as the revoke path
 *     log the thrown `.message`, so the body must not reach it). At status 0,
 *     a coded SDK error outside the body-free SAFE set (see SAFE_STATUS0_CODES)
 *     — e.g. an unexpected-response shape error that could embed a body snippet
 *     — is re-wrapped to a code-only message, so the invariant holds structurally
 *     rather than by trusting SDK internals. Body-free SDK errors (network /
 *     timeout) propagate verbatim. Every other status-0 throw, including an
 *     uncoded plain Error, is re-wrapped: item calls may carry a cross-wired
 *     credential, while create validation may echo a secret-bearing target
 *     URL. Pinned by tests/qurl-coverage.test.js.
 */
async function callQurl(method, path, fn, options = {}) {
  const {
    logContext = {},
    emitDependencyAuthAudit = true,
  } = options;
  try {
    return await fn();
  } catch (err) {
    // The SDK uses status 0 for its client-side validation / network / timeout
    // errors; a positive status is a real HTTP status from the API.
    const status = Number.isInteger(err?.status) ? err.status : 0;
    // Redaction: status + error code only — never err.message / err.detail.
    logger.debug('qURL API error', {
      method, path, status, code: err?.code, ...logContext,
    });
    if (emitDependencyAuthAudit && (status === 401 || status === 403)) {
      logger.audit(AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE, {
        dependency: 'qurl_service',
        status,
        method,
        path,
      });
    }
    // A real HTTP status means the SDK error wraps a server response body — throw
    // a status-only error so that body can't leak through a caller that logs
    // `err.message`.
    if (status > 0) {
      throw qurlApiError(method, path, status);
    }
    // status 0: only the SDK's known body-free network/timeout errors may keep
    // their message. Client validation, unexpected response shapes, and plain
    // uncoded throws are generic because any of them can echo request input.
    const code = typeof err?.code === 'string' ? err.code : UNKNOWN_STATUS0_CODE;
    if (!SAFE_STATUS0_CODES.has(code)) {
      throw qurlApiError(method, path, code);
    }
    throw err;
  }
}

async function getIdentity(apiKey, guildId) {
  if (!apiKey) {
    throw new Error('Guild qURL API key is not configured');
  }

  // One attempt only: an interactive check surfaces a transient failure to the
  // admin rather than spending the 3-attempt budget MAX_RETRIES pins for the
  // SDK paths.
  //
  // Unlike makeClient, there is deliberately NO `apiKey || config.QURL_API_KEY`
  // fallback: a guild status check must validate the guild's own stored key,
  // never the bot's, or a guild with no key would read as configured.
  // TODO(upstream-contract): the infra repo's Discord dependency-auth
  // metric filter pages on every event and does not filter by path. Do not emit
  // that service-outage signal for this user-initiated validation: a rejected
  // tenant key is an expected status result. The command handler records a
  // redacted warning with guild_id and status for operator diagnosis instead.
  return callQurl('GET', '/me', async () => {
    const endpoint = config.QURL_ENDPOINT.replace(/\/+$/, '');
    // TODO(upstream-contract): keep the explicit /v1 prefix aligned with
    // qurl-service until #1377 removes this SDK-gap shim.
    let response;
    try {
      response = await managedFetch(`${endpoint}/v1/me`, {
        method: 'GET',
        redirect: 'error',
        headers: {
          Authorization: `Bearer ${apiKey}`,
          Accept: 'application/json',
          'User-Agent': USER_AGENT,
        },
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
      });
    } catch (cause) {
      // Fetch rejects redirects and URL failures too; keep this category broad and body-free.
      const code = cause?.name === 'TimeoutError' || cause?.name === 'AbortError'
        ? ERROR_CODE_TIMEOUT : ERROR_CODE_NETWORK;
      const error = qurlApiError('GET', '/me', code);
      error.code = code;
      throw error;
    }
    if (!response.ok) {
      try {
        await response.body?.cancel();
      } catch {}
      const error = new Error('qURL identity request failed');
      error.status = response.status;
      throw error;
    }

    let body;
    try {
      body = await response.json();
    } catch (cause) {
      const code = cause?.name === 'TimeoutError' || cause?.name === 'AbortError'
        ? ERROR_CODE_TIMEOUT : 'identity_invalid_json';
      const error = qurlApiError('GET', '/me', code);
      error.code = code;
      throw error;
    }
    // TODO(upstream-contract): mirrors qurl-service's GET /v1/me envelope.
    const identity = body?.data;
    const key = identity?.api_key;
    if (typeof identity?.owner_id !== 'string' || !identity.owner_id.trim()
        || !key || typeof key !== 'object' || Array.isArray(key)) {
      const error = new Error('qURL identity response had an unexpected shape');
      error.code = 'identity_invalid_shape';
      throw error;
    }
    // A 200 already proves the service accepted the key. Display fields are
    // optional in the shared /v1/me consumer contract, so degrade them rather
    // than turning a valid key into an unavailable verdict.
    return {
      ...identity,
      api_key: {
        ...key,
        key_prefix: typeof key.key_prefix === 'string' ? key.key_prefix : '',
        scopes: Array.isArray(key.scopes)
          ? key.scopes.filter(scope => typeof scope === 'string')
          : [],
      },
    };
  }, {
    logContext: guildId ? { guild_id: guildId } : {},
    emitDependencyAuthAudit: false,
  });
}

// The syntactic private/loopback/link-local screen lives in utils/private-host.js
// so the boot path can consume the same range table without pulling in the
// @layervai/qurl SDK, constants.js and `dns` that this module requires. Re-exported
// here (see module.exports) because connector.js imports it from qurl.js.
//
// The classifier stays pure. Each rejection site below logs the host that
// triggered it before returning the deliberately shape-independent error to the
// caller; connector.js does the same for its detect guard. URL parsing strips
// CR/LF from hostname input, and logger.js JSON-encodes metadata, so those
// breadcrumbs cannot forge log lines.

// Resolve all A/AAAA records for a hostname and reject if ANY of them point
// to a private/internal range. Defense against DNS rebinding: a malicious
// domain could answer `isPrivateHost` (which is syntactic) with a public IP
// but then resolve to 169.254.169.254 or 127.0.0.1 at fetch time on the
// qURL backend. We resolve up-front and pass the result to the qURL API so
// the backend can pin to the same IPs we verified — the API has its own
// SSRF guard but we also block here.
//
// DEPENDENCY: This is defense-in-depth ONLY — there is an unavoidable
// TOCTOU window between our dns.lookup() here and the actual fetch on the
// qURL API backend (DNS can rebind in that gap). The qURL API MUST have
// its own DNS-level SSRF guard (resolve + check in the same syscall, or
// IP-pinned fetch). Do not remove this check assuming the API layer is
// enough, and do not remove the API-layer check assuming this is enough.
async function assertNotPrivateAfterResolve(hostname) {
  // Numeric hosts already covered by syntactic isPrivateHost; only resolve
  // actual names. IPv6-in-brackets is stripped in isPrivateHost already.
  if (/^\d+\.\d+\.\d+\.\d+$/.test(hostname) || hostname.startsWith('[')) return;
  let addrs;
  try {
    addrs = await dns.lookup(hostname, { all: true, verbatim: true });
  } catch (err) {
    // Resolution failure is NOT a pass — reject so a typo or non-existent
    // host fails here rather than leaking to the qURL API as an opaque error.
    throw new Error(`Target URL hostname could not be resolved: ${err.code || err.message}`);
  }
  for (const { address } of addrs) {
    if (isPrivateHost(address)) {
      // Name the resolved address as well as the host: on this leg the hostname
      // alone doesn't explain the rejection (it looked public syntactically), so
      // the address distinguishes a rebinding attempt from a name that
      // legitimately points inside. dns.lookup() returns an inet_ntop-rendered
      // IP string, so it is safe to include in structured log metadata.
      logger.warn('Target URL rejected by SSRF guard (DNS resolved to a private address)', {
        hostname,
        address,
      });
      throw new Error('Target URL points to a private/internal address');
    }
  }
}

async function createOneTimeLink(targetUrl, expiresIn, label, apiKey) {
  try {
    const parsed = new URL(targetUrl);
    if (!['http:', 'https:'].includes(parsed.protocol)) {
      throw new Error('Only http/https URLs are allowed');
    }
    if (isPrivateHost(parsed.hostname)) {
      // Keep this distinct from the DNS-leg message so operators can tell which
      // guard fired. Warn deliberately: a typo and an SSRF probe are
      // indistinguishable here, and Discord's command rate limits bound volume.
      logger.warn('Target URL rejected by SSRF guard (private host literal)', {
        hostname: parsed.hostname,
      });
      throw new Error('Target URL points to a private/internal address');
    }
    await assertNotPrivateAfterResolve(parsed.hostname);
  } catch (err) {
    if (/(http|private|resolved)/i.test(err.message)) throw err;
    throw new Error(`Invalid target URL: ${err.message}`);
  }

  const client = makeClient(apiKey);
  // The collection label has no resource ID, so unlike item routes it needs no
  // validated path builder; keep this literal deliberately aligned to SDK create().
  const result = await callQurl('POST', '/qurls', () =>
    client.create({
      target_url: targetUrl,
      // The load-test label is safe to show to recipients.
      name: label,
      one_time_use: true,
      expires_in: expiresIn,
      // The create endpoint uses `label`, not `description` (qurl-service
      // CreateQurlRequest); the SDK rejects a `description` here as an unknown
      // field, so don't send one.
      label,
    }),
  );

  logger.info('Created one-time qURL', {
    resource_ref: resourceIdLogRef(result.resource_id),
    crid_ref: result.crid ? resourceIdLogRef(result.crid) : undefined,
    expires_in: expiresIn,
  });
  return result;
}

// Whole-resource revoke. Retained for scripts/loadtest-standalone.js only: bot
// revoke and cleanup must revoke children (connector.revokeMintedLinks),
// because a shared parent delete never reaches watermarked children.
async function revokeResource(resourceId, apiKey) {
  resourcePath(resourceId);
  const client = makeClient(apiKey);
  // Revoke at the resource level: every link minted on the resource stops
  // resolving. Repeats against an existing revoked row are idempotent 204;
  // a never-existent CRID remains 404, so a corrupt send-row ID cannot report
  // false success. The SDK deleteResource() accepts only a CRID and rejects a
  // public-key resource_id before any request (surfaced as client_validation).
  await callQurl(
    'DELETE',
    RESOURCE_ID_LOG_PATH,
    () => client.deleteResource(resourceId),
    { logContext: { resource_ref: resourceIdLogRef(resourceId) } },
  );
  logger.info('Revoked qURL resource', { resource_ref: resourceIdLogRef(resourceId) });
}

// Revoke ordinary (non-connector-managed) children one by one, never their
// parent: connector upload deduplication can share one parent across sends.
// Old send rows record a public resource key, so resolve the parent CRID from
// an identified child and require it to match the recorded source first.
// TODO(upstream-contract): qurl-service checks that each child belongs to the
// CRID in the DELETE path (RevokeQurlToken looks the child up by owner and
// resource, so a child of another resource, including a connector-owned
// watermarked child, is a 404 rather than a 204), so callers MUST pass
// siblings of `resourceId`, at most ten per call. GET /v1/qurls/{id} documents
// that a qURL id returns its parent (and a revoked child stays in the retained
// index), and the child DELETE documents that repeated revocation succeeds, so
// a retry after a partial failure converges. An invisible child answers 404
// (qurl-service's QurlId contract returns 404 for unknown or foreign ids), so
// only 404 skips to the next parent candidate; 401/403 mean the key itself
// cannot read.
//
// Throws the first failure with `failedCount`: children not confirmed revoked,
// including any skipped after an auth failure or a budget abort, so it is an
// upper bound on still-live children rather than a measurement. confirmedQurlIds
// contains only successful child DELETEs under the verified parent.
async function revokeOrdinaryLinks(resourceId, rawQurlIds, apiKey, { signal } = {}) {
  signal?.throwIfAborted();
  validateResourceId(resourceId);
  if (!Array.isArray(rawQurlIds) || rawQurlIds.length > REVOKE_BATCH_MAX_IDS) {
    throw new Error('Invalid qURL revoke token list');
  }
  const normalizedIds = rawQurlIds.map(qurlIdForCleanup);
  if (normalizedIds.includes(null)) throw new Error('Invalid qURL revoke token identity');
  const qurlIds = [...new Set(normalizedIds)];
  // An empty list would "succeed" for every recipient a caller maps onto it.
  if (qurlIds.length === 0) throw new Error('No qURL revoke token ids to revoke');
  const client = makeClient(apiKey, {
    signal: AbortSignal.any([AbortSignal.timeout(ORDINARY_REVOKE_BUDGET_PER_CALL_MS * (qurlIds.length + 1)), ...(signal ? [signal] : [])]),
    timeout: ORDINARY_REVOKE_ATTEMPT_TIMEOUT_MS,
    maxRetries: ORDINARY_REVOKE_MAX_RETRIES,
  });
  // Resolve the parent from the first child the service still indexes, so one
  // unexpectedly unindexed child cannot block a retry of its siblings. That
  // parent must match the recorded source; qurl-service then enforces that
  // each DELETEd child belongs to it.
  let parent;
  for (const [i, candidate] of qurlIds.entries()) {
    try {
      parent = await callQurl('GET', CHILD_QURL_LOG_PATH, () => client.get(candidate));
      break;
    } catch (err) {
      if (err?.status !== 404 || i === qurlIds.length - 1) {
        // No child was attempted, so every child is still unconfirmed.
        err.failedCount = qurlIds.length;
        throw err;
      }
    }
  }
  if (!parent?.crid || (parent.resource_id !== resourceId && parent.crid !== resourceId)) {
    throw Object.assign(new Error('qURL revoke parent does not match the recorded source'), {
      failedCount: qurlIds.length,
    });
  }
  validateResourceId(parent.crid);
  // Sequential: callers already fan out across resources, so a parallel burst
  // here would amplify rate limiting. Attempt
  // every child before failing so one stale child cannot shield live siblings.
  let firstFailure;
  let failedCount = 0;
  const confirmedQurlIds = [];
  for (const [i, qurlId] of qurlIds.entries()) {
    try {
      await callQurl('DELETE', RESOURCE_QURL_LOG_PATH, () => client.revokeResourceQurl(parent.crid, qurlId));
      confirmedQurlIds.push(qurlId);
    } catch (err) {
      failedCount++;
      firstFailure ??= err;
      // Every sibling would fail the same auth check; stop so one bad key does
      // not page DEPENDENCY_AUTH_FAILURE once per child, and count the children
      // never attempted as failed (still live).
      if (signal?.aborted || err?.status === 401 || err?.status === 403) {
        failedCount += qurlIds.length - 1 - i;
        break;
      }
    }
  }
  if (firstFailure) {
    firstFailure.failedCount = failedCount;
    firstFailure.confirmedQurlIds = confirmedQurlIds;
    throw firstFailure;
  }
}

async function getResourceStatus(resourceId, apiKey) {
  qurlPath(resourceId);
  const client = makeClient(apiKey);
  // The SDK get() accepts a CRID or `q_` display ID and rejects a public-key
  // resource_id before making this request.
  // Returns the SDK's QURL shape — access tokens are under `access_tokens`
  // (the SDK renames the API's wire-format `qurls` field).
  return callQurl(
    'GET',
    QURL_ID_LOG_PATH,
    () => client.get(resourceId),
    { logContext: { resource_ref: resourceIdLogRef(resourceId) } },
  );
}

module.exports = {
  createOneTimeLink,
  revokeResource,
  revokeOrdinaryLinks,
  REVOKE_BATCH_MAX_IDS,
  getIdentity,
  getResourceStatus,
  isPrivateHost,
  validateResourceId,
};
