// Per-guild qurl-service webhook subscription registry.
//
// Process-local Map<owner_id, { guildIds: Set<string>, webhookSecret, webhookId }>
// keyed by the qurl-service auth0 owner_id that authorizes the
// subscription. Populated from `guild_configs` at boot and refreshed
// every 30s; the registering replica updates its own map synchronously
// inside the link/unlink flow so the user who just ran /qurl-admin setup
// doesn't race their own first view.
//
// Sibling replicas catch up on the next tick. qurl-service's retry
// policy is 1+2+4+8+16=31s exponential backoff with a 30s worker tick
// (≈60s total retry window per `webhook_service.go::scheduleRetryIfNeeded`),
// so a 30s refresh stays inside it — a first-view event that lands on
// a stale replica is retried after this replica has refreshed.
//
// Receiver semantics (in routes/qurl-webhook.js):
//   - Before isPrimed(): unknown owner → 503 (retriable). Cold-start
//     and any-DDB-flake case.
//   - After isPrimed():  unknown owner → 401 (truthful).
// qurl-service does NOT retry 401, so getting this split right is
// load-bearing for don't-drop-views-during-deploy.

const db = require('./store');
const config = require('./config');
const crypto = require('crypto');
const scrypt = require('node:util').promisify(crypto.scrypt);
const { setTimeout: sleep } = require('node:timers/promises');
const logger = require('./logger');
const { AUDIT_EVENTS, LOG_EVENTS } = require('./constants');
const { callQurlService, canonicalUrl } = require('./qurl-webhook-registrar');

const PAGE_RETRY_DELAY_MS = 250;
const MAX_OWNER_DISCOVERY_PAGES = 50;
const OWNER_DISCOVERY_WARN_PAGE = Math.floor(MAX_OWNER_DISCOVERY_PAGES / 2);
// Wall-clock budget for one discovery walk, so a degraded qurl-service fails
// fast with its own code instead of parking work for tens of minutes.
const OWNER_DISCOVERY_BUDGET_MS = 60_000;
// Maximum age of a pending walk; completed results are never reused.
const LINK_OWNER_DISCOVERY_JOIN_MS = 3_000;
const QURL_PER_REQUEST_TIMEOUT_MS = 10_000;
// Node/undici network error codes that are transient despite carrying a code.
const TRANSIENT_NETWORK_CODE_RE = /^(E(CONNRESET|CONNREFUSED|TIMEDOUT|NOTFOUND|AI_AGAIN|PIPE)|UND_ERR_)/;
// A process-local salt keeps diagnostic key fingerprints unlinkable across restarts.
const pageBudgetFingerprintSalt = crypto.randomBytes(32);
const pageBudgetWarned = new Set();
// Every error_code produced by the discovery walk, enumerable for runbooks and
// alarms (resolution config codes and store codes are documented separately).
// Unknown subjects/kinds throw instead of minting an undocumented code.
const OWNER_ERROR_CODES = Object.freeze(Object.fromEntries(['DEFAULT', 'CANDIDATE'].map((subject) => [
  subject,
  Object.freeze(Object.fromEntries(['CONTRACT', 'CONFLICT', 'URL_MISMATCH', 'PAGE_CAP', 'BUDGET']
    .map((kind) => [kind, `${subject}_WEBHOOK_OWNER_${kind}`]))),
])));
function ownerErrorCode(subject, kind) {
  const code = OWNER_ERROR_CODES[subject]?.[kind];
  if (!code) throw new Error(`ownerErrorCode: unknown ${subject}/${kind}`);
  return code;
}

const REFRESH_INTERVAL_MS = 30_000;
// After this many consecutive refresh failures we escalate via audit
// so CloudWatch metric-filter alarms can page. We don't crash —
// receiver responds 503 until refresh succeeds, qurl-service retries.
const REFRESH_FAIL_ESCALATE_AT = 3;

// Single-process state. Module-level (not a class) for parity with
// orphan-token-sweeper.js's pattern and so tests can import a fresh
// copy via jest.isolateModules().
const subscriptions = new Map();
let mutationRevision = 0;
let consecutiveFailures = 0;
// Discovery-only failure counter. Tracked separately from
// consecutiveFailures so a transient qurl-service 5xx during
// discoverDefaultOwnerId doesn't take down BYOK delivery (the DDB
// rows are independent). Receiver still 401s any default-key
// webhooks until discovery succeeds, but BYOK guilds keep flowing.
let discoveryConsecutiveFailures = 0;
let timer = null;

// The default-key entry lives in the same map under whatever owner_id
// the bot's QURL_API_KEY resolves to. We don't know it at boot — we
// discover it by listing the bot's own webhooks (the Lambda registered
// at least one) on every refresh tick. Storing the discovered owner_id
// here keeps the discover/refresh fold idempotent.
let defaultOwnerId = null;
let linkOwnerDiscoveryInFlight = null;

// Owners whose entries must survive scanOnce's clear-and-repopulate
// swap. .clear()'d at the top of each scan; re-applied after the
// swap so a concurrent /qurl-admin setup whose DDB write landed AFTER the
// scan crossed its partition isn't silently dropped.
const upsertsDuringScan = new Set();

// Re-entrancy guard. setInterval doesn't await the previous tick, so
// if scanGuildSubscriptions takes longer than REFRESH_INTERVAL_MS,
// the next tick would fire while the current one is awaiting — both
// would .clear() upsertsDuringScan and the second would wipe the
// first's in-flight tracking, defeating the concurrent-upsert
// preservation. Skipping the overlapping tick is safe: the receiver's
// 503-unprimed path covers any extra delay.
let scanInFlight = false;

// Timestamp (ms) of the most recent successful scan. The receiver
// reads this to decide whether an OWNER_UNKNOWN looks like "sibling
// replica caught a fresh-link gap" (recent enough to be a still-
// converging eventual-consistency state — return 503 so qurl-service
// retries) or "owner is genuinely absent" (we've had time to refresh
// at least twice — return 401).
let lastScanCompletedAt = 0;
// Tolerance past one full refresh interval. Accounts for clock drift,
// DDB cross-AZ replication delay, and scan execution time. After
// REFRESH_INTERVAL_MS + grace, an OWNER_UNKNOWN is treated as a real
// 401 — we've had two scan chances to see the owner.
const SIBLING_LAG_GRACE_MS = 5_000;

// Sentinel for the default-key entry's webhookId and guildIds.
// Double-underscore-bracketed string can't collide with a real
// qurl-service webhook_id (those are `wh_...`-prefixed opaque base64-
// ish strings, never bracketed underscores) or a Discord guild_id
// (those are decimal-only snowflakes). JSON-serializable so a future
// debug-dump endpoint or telemetry that walks the cache won't surface
// `undefined` for the default entry — the choice cost ~zero vs Symbol
// here since the receiver never compares webhookId for equality.
const DEFAULT_KEY_SENTINEL = '__default-key__';

function defaultOwnerEntry() {
  return {
    guildIds: new Set([DEFAULT_KEY_SENTINEL]),
    webhookSecret: config.QURL_WEBHOOK_SECRET,
    webhookId: DEFAULT_KEY_SENTINEL,
  };
}

function getSecretForOwner(ownerId) {
  if (!ownerId) return null;
  const entry = subscriptions.get(ownerId);
  return entry ? entry.webhookSecret : null;
}

// Derived from lastScanCompletedAt — primed === "we've completed at
// least one scan." Two redundant flags would risk drift on a future
// refactor that touched one but not the other.
function isPrimed() {
  return lastScanCompletedAt > 0;
}

// Synchronous local-map mutation called by setGuildApiKey-adjacent
// flows AFTER they've successfully written to DDB. The registering
// replica gets immediate consistency; sibling replicas converge on
// next tick. Idempotent: same (guildId, ownerId) re-call just re-adds.
function upsertGuild({ guildId, ownerId, webhookId, webhookSecret }) {
  // Type-strict: a caller-bug passing `ownerId: 0` or `ownerId: {}`
  // would pass a truthy-only check for some shapes and then break
  // downstream Map.get(ownerId) lookups via strict equality.
  if (typeof guildId !== 'string' || !guildId.length
      || typeof ownerId !== 'string' || !ownerId.length
      || (typeof webhookId !== 'string' || !webhookId.length)
      || (typeof webhookSecret !== 'string' || !webhookSecret.length)) {
    throw new Error('upsertGuild: guildId, ownerId, webhookId, webhookSecret must all be non-empty strings');
  }
  let entry = subscriptions.get(ownerId);
  if (!entry) {
    entry = { guildIds: new Set(), webhookSecret, webhookId };
    subscriptions.set(ownerId, entry);
  } else {
    // Last-write-wins. A second guild's link triggers qurl-service to
    // rotate the shared secret; the newer value must replace the
    // older one for the receiver to match qurl-service's signatures.
    entry.webhookSecret = webhookSecret;
    entry.webhookId = webhookId;
  }
  entry.guildIds.add(guildId);
  mutationRevision++;
  upsertsDuringScan.add(ownerId);
}

// Ensure the already-discovered default owner has a safe cache entry. Before
// the first scan this intentionally leaves the cache untouched so DDB can
// establish legacy-secret precedence. Unlike upsertGuild, it never overrides
// an in-flight scan: no rotation occurred, so a complete DDB row may still
// contain the only secret that matches qurl-service.
function ensureDefaultOwnerCacheEntry(ownerId) {
  if (typeof ownerId !== 'string' || ownerId !== defaultOwnerId) {
    throw new Error('ensureDefaultOwnerCacheEntry: the discovered default owner is required');
  }
  if (typeof config.QURL_WEBHOOK_SECRET !== 'string' || !config.QURL_WEBHOOK_SECRET.length) {
    throw new Error('ensureDefaultOwnerCacheEntry: QURL_WEBHOOK_SECRET is required');
  }

  const entry = subscriptions.get(ownerId);
  if (!entry) {
    if (!isPrimed()) return;
    subscriptions.set(ownerId, defaultOwnerEntry());
    return;
  }

  // A legacy row may contain the active post-rotation secret while the
  // environment still has the pre-rotation value. The store performs the
  // same guard against persisted state; keep this local check so linking
  // another guild cannot switch the receiver to a stale environment secret.
  if (entry.webhookSecret !== config.QURL_WEBHOOK_SECRET) {
    const err = new Error('ensureDefaultOwnerCacheEntry: cached webhook secret does not match QURL_WEBHOOK_SECRET');
    err.code = 'DEFAULT_WEBHOOK_SECRET_CONFLICT';
    throw err;
  }
}

// Removes guildId from its owner's entry; if the entry is now empty
// (no sibling guilds + not the default-key owner), drops it. Default-
// key entry is never dropped from removeGuild — it's owned by the
// Lambda lifecycle and rediscovered by the tick.
//
// No production caller exists today; the future /qurl unlink admin
// command MUST call this synchronously after writing to DDB so the
// registering replica's cache is immediately correct (mirror of
// upsertGuild's sync-update pattern).
function removeGuild({ guildId, ownerId, expectedRevision }) {
  if (expectedRevision !== undefined && expectedRevision !== mutationRevision) return;
  if (!ownerId) return;
  // Reject the default-key sentinel as a guildId — a caller-bug that
  // passed it would .delete() the sentinel from the default entry's
  // guildIds Set, leaving the entry alive (the ownerId !== defaultOwnerId
  // guard below catches that) but with a confusing size-zero state.
  // Discord guildIds are decimal-only snowflakes; the bracketed-
  // underscore sentinel can never legitimately appear here.
  if (guildId === DEFAULT_KEY_SENTINEL) {
    logger.warn('removeGuild called with DEFAULT_KEY_SENTINEL as guildId — caller bug, ignoring', { ownerId });
    return;
  }
  const entry = subscriptions.get(ownerId);
  if (!entry) return;
  mutationRevision++;
  upsertsDuringScan.add(ownerId);
  entry.guildIds.delete(guildId);
  if (entry.guildIds.size === 0 && ownerId !== defaultOwnerId) {
    subscriptions.delete(ownerId);
  }
}

// Fetches an API key's owner_id by listing its own webhooks.
// Returns null if the list is empty. For default-key discovery (Lambda
// hasn't run yet on a fresh deploy), the tick retries next cycle and
// inbound events in the gap are 503'd via the unprimed-cache code path.
// For a guild key, null means no subscription exists yet and the caller
// proceeds through the registrar's create path. Network / HTTP errors are
// surfaced so each caller can apply its existing failure policy.
//
// TODO(upstream-contract): owner_id is identical across every webhook owned by a
// single API key in qurl-service. True today by qurl-service's auth0
// owner-binding contract. If qurl-service ever multi-tenants a key
// (rare but plausible for partner-shared identities), discovery fails
// closed rather than choosing an owner based on response order. The same
// assumption underlies BYOK row population via setGuildApiKey, so any change
// there needs a coordinated rework here.
//
// `requiredUrl`: when set, an owner is only returned if at least one of its
// subscriptions targets that URL (registrar canonicalization). The linker
// passes its bridge URL so "reuse the default subscription" is never claimed
// for a subscription that delivers somewhere else (a shared qURL account
// across environments).
async function discoverOwnerId(apiKey, { subject = 'DEFAULT', requiredUrl = null, requiredWebhookId = null } = {}) {
  if (!apiKey || !config.QURL_ENDPOINT) return null;
  // Walk the same bounded surface the registrar can select from. Validating
  // only page 1 would let it mutate a malformed default subscription on a
  // later page after discovery inferred the owner from a sibling.
  let ownerId = null;
  let cursor = '';
  const targetUrl = requiredUrl ? canonicalUrl(requiredUrl) : null;
  let targetFound = false;
  const deadline = Date.now() + OWNER_DISCOVERY_BUDGET_MS;
  // Each request gets the smaller of its normal timeout and the remaining
  // budget; an exhausted budget throws *_BUDGET instead of issuing another GET.
  const fetchPage = (request) => {
    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      const err = new Error(`discoverOwnerId: ${OWNER_DISCOVERY_BUDGET_MS}ms discovery budget exhausted`);
      err.code = ownerErrorCode(subject, 'BUDGET');
      return Promise.reject(err);
    }
    return callQurlService({ ...request, timeoutMs: Math.min(QURL_PER_REQUEST_TIMEOUT_MS, remaining) });
  };
  for (let page = 0; page < MAX_OWNER_DISCOVERY_PAGES; page++) {
    // Early warning while there is still headroom before the permanent
    // *_PAGE_CAP failure (orphaned subscriptions only accumulate; see #1380).
    // Once per subject+key per process: the refresh tick would otherwise
    // repeat it, while other guild keys keep their own early warning.
    // Keyed by a process-local key fingerprint (never the raw key) so empty early pages
    // (no owner yet) still warn once per distinct key.
    const budgetKey = page === OWNER_DISCOVERY_WARN_PAGE
      ? `${subject}:${(await scrypt(apiKey, pageBudgetFingerprintSalt, 8)).toString('hex')}`
      : null;
    if (budgetKey && !pageBudgetWarned.has(budgetKey)) {
      // Coarse bound: forgets all entries at 1000 distinct subject+key pairs.
      if (pageBudgetWarned.size >= 1000) pageBudgetWarned.clear();
      pageBudgetWarned.add(budgetKey);
      logger.warn('qURL webhook owner discovery passed half its page budget', {
        event: LOG_EVENTS.QURL_WEBHOOK_OWNER_DISCOVERY_PAGE_BUDGET, subject, pagesFetched: page,
      });
    }
    const qs = cursor ? `?cursor=${encodeURIComponent(cursor)}&limit=100` : '?limit=100';
    const request = {
      method: 'GET',
      path: `/v1/webhooks${qs}`,
      apiEndpoint: config.QURL_ENDPOINT,
      apiKey,
    };
    // A page GET is side-effect free: retry it once on a transient failure
    // (network, timeout, 429, 5xx) rather than failing the whole walk. Other 4xx
    // and string-coded application errors stay final.
    const body = await fetchPage(request).catch(async (err) => {
      const transient = typeof err?.status === 'number'
        ? err.status >= 500 || err.status === 429
        : typeof err?.code !== 'string' || TRANSIENT_NETWORK_CODE_RE.test(err.code);
      if (!transient) throw err;
      await sleep(PAGE_RETRY_DELAY_MS);
      return fetchPage(request);
    });
    if (!Array.isArray(body?.data)) {
      const err = new Error('discoverOwnerId: qurl-service response data must be an array');
      err.code = ownerErrorCode(subject, 'CONTRACT');
      throw err;
    }
    for (const webhook of body.data) {
      // Strict per row: skipping a malformed subscription could let the
      // registrar rotate that row using an owner inferred from a valid sibling.
      if (typeof webhook?.owner_id !== 'string' || !webhook.owner_id.length) {
        const err = new Error('discoverOwnerId: non-empty qurl-service response omitted owner_id');
        err.code = ownerErrorCode(subject, 'CONTRACT');
        throw err;
      }
      if (ownerId && webhook.owner_id !== ownerId) {
        const err = new Error('discoverOwnerId: qurl-service response contained conflicting owner_id values');
        err.code = ownerErrorCode(subject, 'CONFLICT');
        throw err;
      }
      ownerId = webhook.owner_id;
      if (targetUrl && canonicalUrl(webhook.url) === targetUrl
          && (!requiredWebhookId || webhook.webhook_id === requiredWebhookId)) targetFound = true;
    }
    // TODO(upstream-contract): qurl-service paginates GET /v1/webhooks via
    // `meta.next_cursor` (same shape findExistingSubscriptions walks).
    const next = body?.meta?.next_cursor;
    if (!next) {
      if (ownerId && targetUrl && !targetFound) {
        const err = new Error('discoverOwnerId: no subscription for this owner targets the bridge URL');
        err.code = ownerErrorCode(subject, 'URL_MISMATCH');
        throw err;
      }
      return ownerId;
    }
    cursor = next;
  }
  const err = new Error(`discoverOwnerId: pagination cap hit (${MAX_OWNER_DISCOVERY_PAGES} pages, ~${MAX_OWNER_DISCOVERY_PAGES * 100} subscriptions)`);
  // Distinct from *_CONTRACT: this one is permanent, so it needs its own alarm.
  err.code = ownerErrorCode(subject, 'PAGE_CAP');
  throw err;
}

async function discoverDefaultOwnerId(options) {
  return discoverOwnerId(config.QURL_API_KEY, options);
}

function discoverDefaultOwnerForLink(bridgeUrl) {
  const { QURL_API_KEY: apiKey, QURL_ENDPOINT: endpoint } = config;
  const pending = linkOwnerDiscoveryInFlight;
  const startedAt = Date.now();
  const age = pending ? startedAt - pending.startedAt : -1;
  if (pending && age >= 0 && age < LINK_OWNER_DISCOVERY_JOIN_MS
      && pending.apiKey === apiKey && pending.endpoint === endpoint && pending.bridgeUrl === bridgeUrl) {
    return pending.promise;
  }
  const discovery = { apiKey, endpoint, bridgeUrl, startedAt };
  discovery.promise = discoverDefaultOwnerId({ requiredUrl: bridgeUrl }).finally(() => {
    if (linkOwnerDiscoveryInFlight === discovery) linkOwnerDiscoveryInFlight = null;
  });
  linkOwnerDiscoveryInFlight = discovery;
  return discovery.promise;
}

async function persistDefaultGuildOwner(ownerId) {
  try {
    await db.setDefaultGuildOwner(ownerId);
  } catch (cause) {
    const err = new Error('Default qURL owner binding is unavailable', { cause });
    err.code = cause?.name === 'ConditionalCheckFailedException'
      ? 'DEFAULT_WEBHOOK_OWNER_MARKER_CONFLICT' : 'DEFAULT_WEBHOOK_OWNER_MARKER_UNAVAILABLE';
    throw err;
  }
}


function recordDefaultDiscoveryFailure(message, fields) {
  discoveryConsecutiveFailures += 1;
  const level = discoveryConsecutiveFailures >= REFRESH_FAIL_ESCALATE_AT ? 'error' : 'warn';
  logger[level](message, { ...fields, consecutiveFailures: discoveryConsecutiveFailures });
  if (discoveryConsecutiveFailures === REFRESH_FAIL_ESCALATE_AT) {
    logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_DEFAULT_DISCOVERY_FAIL, {
      consecutive_failures: discoveryConsecutiveFailures,
      ...(fields.error_code ? { error_code: fields.error_code } : {}),
    });
  }
}

// Resolve whether a guild API key belongs to the bot's default owner. This is
// lazy because gateway-only processes and the one-shot backfill never start
// the HTTP receiver's registry scan. When a default subscription is expected
// but cannot be discovered, throw rather than falling through to the
// per-guild registrar and risking a rotation of the shared default secret.
// This deliberately blocks every guild link during the fresh-deploy gap or a
// persistent registrar/configuration failure: without the default owner, an
// unrelated key cannot be distinguished safely from an alias of the default
// key. Owner identity is disclosed only by existing subscriptions, so an empty
// candidate list cannot prove whether it shares an owner whose default
// subscription disappeared. Creating in that state could move the
// environment-managed account onto a guild-secret path and break Lambda
// recovery.
//
// `bridgeUrl`: the linker's receiver URL. The default owner is rejected
// (`DEFAULT_WEBHOOK_OWNER_URL_MISMATCH`) when none of its subscriptions
// targets it — the BYOK path gets the same guarantee from the registrar's
// URL match, and skipping it here would report `reused` for a subscription
// that delivers to another deployment.

async function resolveDefaultOwnerForApiKey(apiKey, { bridgeUrl } = {}) {
  const defaultApiKey = config.QURL_API_KEY;
  if (!config.QURL_WEBHOOK_SECRET) {
    if (config.QURL_WEBHOOK_PURE_BYOK) return null;
    const err = new Error('resolveDefaultOwnerForApiKey: QURL_WEBHOOK_SECRET is required unless QURL_WEBHOOK_PURE_BYOK=true');
    err.code = 'DEFAULT_WEBHOOK_OWNER_CONFIG';
    throw err;
  }
  if (!defaultApiKey || !config.QURL_ENDPOINT) {
    const err = new Error('resolveDefaultOwnerForApiKey: default subscription discovery config is incomplete');
    err.code = 'DEFAULT_WEBHOOK_OWNER_CONFIG';
    throw err;
  }

  // Join only a walk started within 3s; pages may be that old. Errors are
  // shared and callers only read them. Completed results are never reused:
  // the last subscription may be deleted out of band. Background refresh uses
  // different malformed-row rules and must keep its own discovery walk.
  const ownerId = await discoverDefaultOwnerForLink(bridgeUrl);
  if (!ownerId) {
    const err = new Error('resolveDefaultOwnerForApiKey: default subscription owner could not be discovered');
    err.code = 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED';
    throw err;
  }
  // Cache the owner for the receiver, but leave the refresh tick's failure
  // counter to the tick so link traffic cannot defer its escalation. A scan
  // already in flight with failed discovery can overwrite the follow-up cache
  // entry; the next tick restores it (bounded, self-healing).
  await persistDefaultGuildOwner(ownerId);
  defaultOwnerId = ownerId;

  const candidateOwnerId = apiKey === defaultApiKey
    ? ownerId
    : await discoverOwnerId(apiKey, { subject: 'CANDIDATE' });
  return candidateOwnerId === ownerId ? ownerId : null;
}

// Only GET the protected subscription; alias keys must never rotate its secret.
async function resolveConnectorOwnerForApiKey(guildId, apiKey, bridgeUrl) {
  const binding = await db.getConnectorWebhookBinding();
  if (!binding) return null;
  const guild = await db.getGuildConfigWithApiKey(guildId);
  if (!guild || guild.qurl_api_key !== apiKey || !guild.qurl_owner_id) {
    throw new Error('Verified guild key binding is required');
  }
  if (guild.qurl_owner_id !== binding.ownerId) return null;
  const owner = await discoverOwnerId(apiKey, { subject: 'CONNECTOR', requiredUrl: bridgeUrl, requiredWebhookId: binding.webhookId });
  if (owner !== binding.ownerId) throw new Error('Connector webhook owner could not be verified');
  const cached = subscriptions.get(owner);
  if (cached && cached.webhookSecret !== binding.webhookSecret) {
    throw new Error('Connector webhook secret conflicts with receiver cache');
  }
  return binding;
}

// One refresh pass. Rebuilds the per-owner map from `guild_configs`
// and rediscovers the default-key owner_id. Throws on any sub-step
// failure; the caller (refreshTick) increments consecutiveFailures.
async function scanOnce() {
  if (scanInFlight) {
    // Drop the overlap rather than corrupt upsertsDuringScan tracking
    // (see comment on the guard above). Return a sentinel so the
    // caller can distinguish "completed a real refresh" from "no-op'd
    // because another was in flight" — refreshTick uses this to
    // avoid resetting consecutiveFailures during a long-running
    // outage (a slow scan that overlaps the next tick).
    return 'skipped';
  }
  scanInFlight = true;
  try {
    // INVARIANT: only upserts that land between this .clear() and the
    // snapshot read below count as "concurrent with this scan." The
    // clear MUST happen before any await — JS's run-to-completion
    // semantics mean every upsertGuild call up to here landed in this
    // synchronous block (and is now zeroed); calls after the next
    // await yield are what we need to track. A future async-ifying
    // refactor that introduced an await between .clear() and the
    // first network read would defeat this — the gap could swallow
    // an upsertGuild that ran during the await, leaving its row in
    // the cleared set but not re-applied via the liveSnapshot path.
    // Between scans the set accumulates harmless noise (all entries
    // are post-prior-scan synchronous upserts); the .clear is what
    // re-zeros the in-scan tracker.
    upsertsDuringScan.clear();

    // TODO(#486): GSI on webhook_owner_id when guild_configs row
    // count exceeds ~10k — scanAll is bounded by table size, not
    // result size. When the GSI lands, the priming path can also drop
    // to eventually-consistent reads (SIBLING_LAG_GRACE_MS already
    // absorbs replication lag); strong consistency pays for itself in
    // propagateGuildWebhookSubscription, not here.
    //
    // discoverDefaultOwnerId only fires while there's something to
    // discover: the bot's own owner_id never changes in-process (env
    // is read at boot), so once we have it AND a secret to pair with,
    // the GET is wasted load on qurl-service.
    //
    // Discovery is fired in parallel with the DDB scan for latency,
    // BUT its failure is caught locally instead of via Promise.all so
    // a transient qurl-service 5xx during boot doesn't 503 every BYOK
    // guild for 30s. The default-key entry stays absent (next tick
    // retries); BYOK guilds resolve from the DDB rows normally.
    const needsDefaultDiscovery = !!config.QURL_WEBHOOK_SECRET && !defaultOwnerId;
    const discoveryPromise = needsDefaultDiscovery
      ? discoverDefaultOwnerId().then(
        (owner) => ({ ok: true, owner, fired: true }),
        (err) => ({ ok: false, error: err, fired: true }),
      )
      : Promise.resolve({ ok: true, owner: defaultOwnerId, fired: false });
    const [rows, discoveryResult] = await Promise.all([
      db.scanGuildSubscriptions(),
      discoveryPromise,
    ]);
    let discoveredOwner;
    if (discoveryResult.ok) {
      discoveredOwner = discoveryResult.owner;
      // An empty successful discovery also ends the previous outage burst.
      if (discoveryResult.fired && !discoveredOwner) discoveryConsecutiveFailures = 0;
    } else {
      discoveredOwner = defaultOwnerId;
      recordDefaultDiscoveryFailure('default-key discovery failed (BYOK path unaffected)', {
        error: discoveryResult.error.message,
      });
    }

    // Tiebreaker: when sibling rows for one owner disagree on
    // (secret, webhookId) — the propagateGuildWebhookSubscription
    // window — the row with the newest updatedAt wins. winningUpdatedAt
    // is a scan-local Map so the visible cache entry shape stays
    // { guildIds, webhookSecret, webhookId }.
    const next = new Map();
    const winningUpdatedAt = new Map();
    for (const r of rows) {
      let entry = next.get(r.webhookOwnerId);
      if (!entry) {
        entry = { guildIds: new Set(), webhookSecret: r.webhookSecret, webhookId: r.webhookId };
        next.set(r.webhookOwnerId, entry);
        winningUpdatedAt.set(r.webhookOwnerId, r.updatedAt || '');
      } else if ((r.updatedAt || '') > winningUpdatedAt.get(r.webhookOwnerId)) {
        entry.webhookSecret = r.webhookSecret;
        entry.webhookId = r.webhookId;
        winningUpdatedAt.set(r.webhookOwnerId, r.updatedAt || '');
      }
      entry.guildIds.add(r.guildId);
    }

    if (discoveredOwner) {
      if (discoveryResult.ok && discoveryResult.fired) {
        try {
          await persistDefaultGuildOwner(discoveredOwner);
          discoveryConsecutiveFailures = 0;
        } catch (err) {
          recordDefaultDiscoveryFailure('default-key owner marker unavailable (BYOK path unaffected)', { error_code: err.code });
          discoveredOwner = defaultOwnerId;
        }
      }
      if (discoveredOwner) defaultOwnerId = discoveredOwner;
      // Collision case: a BYOK guild that linked using the bot's OWN
      // default API key has webhook_owner_id === discoveredOwner. The
      // BYOK row already populated `next`; don't clobber its guildIds
      // / webhookId with the synthetic default-key shape. A legacy row's
      // secret may be the only value matching qurl-service after the old
      // link path rotated it, so the complete DDB entry remains authoritative.
      if (discoveredOwner && config.QURL_WEBHOOK_SECRET && !next.has(discoveredOwner)) {
        // String sentinel — receiver only reads webhookSecret, never
        // compares webhookId. Bracketed underscores can't collide
        // with `wh_...` qurl-service IDs or decimal Discord
        // snowflakes (the only legal guildIds values).
        next.set(discoveredOwner, defaultOwnerEntry());
      }
    } else if (config.QURL_WEBHOOK_SECRET) {
      // Only warn when we WANTED a default entry (secret is set) but
      // discovery failed — that's the alarm-worthy case (fresh-deploy
      // gap that outlasts the Lambda, qurl-service drift, etc.). For
      // pure-BYOK setups (no default secret), discovery is
      // intentionally skipped earlier and a null result here would
      // just be the no-op path; warning every 30s in that
      // configuration would dilute the alarm signal-to-noise.
      logger.warn('webhook-subscriptions: default-key owner_id discovery returned null', {
        hasApiKey: Boolean(config.QURL_API_KEY),
        hasEndpoint: Boolean(config.QURL_ENDPOINT),
      });
    }

    // Snapshot ONLY the in-flight upsert owners — scales with the
    // few concurrent /qurl-admin setup calls during this scan, not the
    // whole tenant count. A future 10k-tenant cache would otherwise
    // pay an O(tenants) clone every scan tick.
    let liveSnapshot = null;
    if (upsertsDuringScan.size > 0) {
      liveSnapshot = new Map();
      for (const ownerId of upsertsDuringScan) {
        const entry = subscriptions.get(ownerId);
        liveSnapshot.set(ownerId, entry ?? null);
      }
    }
    subscriptions.clear();
    for (const [k, v] of next.entries()) subscriptions.set(k, v);

    if (liveSnapshot) {
      // For any owner touched by upsertGuild during the scan, the
      // in-memory write IS the truth — even when scan returned a row
      // for the same owner. The scan may have caught a pre-rotate
      // sibling row before propagateGuildWebhookSubscription
      // converged; preferring liveSnapshot closes the up-to-30s
      // window where the cache would otherwise hold a stale secret.
      for (const [ownerId, liveEntry] of liveSnapshot) {
        if (liveEntry) subscriptions.set(ownerId, liveEntry);
        else subscriptions.delete(ownerId);
      }
    }

    // INVARIANT: isPrimed() only ever transitions false → true within
    // a process (lastScanCompletedAt is monotonically set on success;
    // a transient scan failure leaves the prior timestamp in place).
    // This is load-bearing for the receiver's two-limiter threat
    // model: the post-primed unknown-owner path runs unbounded HMAC
    // work only when we're certain the cache reflects the world. If
    // you ever need to re-flag unprimed mid-flight (e.g. an explicit
    // cache-rebuild command), add a per-IP ceiling on the unprimed
    // path FIRST. _resetForTesting() is the only allowed back-transition.
    lastScanCompletedAt = Date.now();
    return 'completed';
  } finally {
    scanInFlight = false;
  }
}

// Receiver helper: tells the receiver whether an OWNER_UNKNOWN is
// likely a sibling-replica eventual-consistency lag (just-linked
// guild not yet visible to this replica's scan) vs. a genuinely
// absent owner. Used to upgrade 401 → 503 inside the lag window so
// qurl-service's 5x retry catches the next-tick refresh.
function isWithinSiblingLagWindow() {
  if (lastScanCompletedAt === 0) return true; // never completed
  const elapsed = Date.now() - lastScanCompletedAt;
  return elapsed < (REFRESH_INTERVAL_MS + SIBLING_LAG_GRACE_MS);
}

async function refreshTick() {
  try {
    const result = await scanOnce();
    // Only reset on a completed scan. If scanOnce was 'skipped' (the
    // previous tick is still in flight), leave the failure counter
    // alone — a slow scan during an outage could otherwise mask the
    // REFRESH_FAIL_ESCALATE_AT alarm.
    if (result === 'completed') consecutiveFailures = 0;
  } catch (err) {
    consecutiveFailures += 1;
    // Dynamic logger[level] dispatch — relies on the logger having
    // both `.warn` and `.error` methods. Production logger satisfies
    // this; any new test file that mocks the logger MUST stub both
    // OR the level-escalation path will throw on the unmocked call.
    const level = consecutiveFailures >= REFRESH_FAIL_ESCALATE_AT ? 'error' : 'warn';
    logger[level]('webhook subscription registry refresh failed', {
      error: err.message,
      consecutiveFailures,
    });
    if (consecutiveFailures === REFRESH_FAIL_ESCALATE_AT) {
      // Audit emitted exactly once at the escalation threshold so a
      // CloudWatch metric-filter alarm fires once per outage burst,
      // not on every subsequent failed tick. Reset on success above.
      logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_CACHE_REFRESH_FAIL, {
        consecutive_failures: consecutiveFailures,
      });
    }
  }
}

// Start the registry: an immediate scan plus a 30s ticker. Returns a
// Promise that resolves after the initial scan attempt — caller can
// `await start()` to block boot on cache-primed if it wants, or
// fire-and-forget for non-blocking startup. We do not throw on first-
// scan failure; the receiver's 503 path handles the unprimed gap and
// the ticker retries.
async function start() {
  if (timer) return; // idempotent
  await refreshTick();
  timer = setInterval(() => {
    refreshTick().catch(err => logger.error('webhook subscription registry refresh crash', { error: err.message }));
  }, REFRESH_INTERVAL_MS);
  timer.unref();
}

// Safe to call without having called start() — on the gateway tier
// where the registry is never started, this is a no-op. If you ever
// extend this beyond clearInterval, keep the unconditional-safe
// contract: server.js calls stop() unconditionally for the gateway
// tier (no start() match) and the HTTP tier alike.
function stop() {
  if (timer) {
    clearInterval(timer);
    timer = null;
  }
}

// Test-only: drive lastScanCompletedAt directly so the receiver's
// isWithinSiblingLagWindow check can be exercised at both ends of
// the window in unit tests without time-mocking Date.now globally.
function _setLastScanCompletedAtForTesting(ts) {
  lastScanCompletedAt = ts;
}

// Test-only: reset module-level state. Production code must never
// reach for this — the leading-underscore signals intent. Mirrors
// the ddb-store.js pattern for _TABLES_FOR_TESTING.
function _resetForTesting() {
  subscriptions.clear();
  pageBudgetWarned.clear();
  consecutiveFailures = 0;
  discoveryConsecutiveFailures = 0;
  defaultOwnerId = null;
  linkOwnerDiscoveryInFlight = null;
  upsertsDuringScan.clear();
  scanInFlight = false;
  lastScanCompletedAt = 0;
  if (timer) {
    clearInterval(timer);
    timer = null;
  }
}

module.exports = {
  start,
  stop,
  getSecretForOwner,
  resolveDefaultOwnerForApiKey,
  resolveConnectorOwnerForApiKey,
  isPrimed,
  isWithinSiblingLagWindow,
  upsertGuild,
  ensureDefaultOwnerCacheEntry,
  removeGuild,
  getMutationRevision: () => mutationRevision,
  // Test-only: production callers should let the 30s ticker drive
  // refresh. Exposed because the test suite needs to drive scans
  // deterministically without waiting on real intervals.
  scanOnce,
  // Test-only: drives the failure-counter + escalation-audit logic
  // synchronously. Production code uses the 30s setInterval inside
  // start() to call this.
  _refreshTickForTesting: refreshTick,
  _setLastScanCompletedAtForTesting,
  _resetForTesting,
};
