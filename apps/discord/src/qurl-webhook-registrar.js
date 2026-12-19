// qURL webhook self-registration
//
// Pre-#469 the operator had to register the bot's webhook subscription
// with qurl-service via curl. That step gated the entire view-counter
// feature and silently failed-open: bot deploys with no subscription
// looked healthy but the counter never advanced. The sandbox rollout
// of #465 burned ~20 minutes on this exact gap.
//
// Multi-replica safety (steady-state): an HTTP fleet of N replicas
// all booting together used to race on POST /v1/webhooks/{id}/secret —
// server-side last-write-wins meant (N-1) replicas held a stale
// secret in their in-memory config.QURL_WEBHOOK_SECRET, and the
// ALB-routed traffic across all of them 401'd on ~(N-1)/N of
// inbound webhooks until eventual restart. Fix in this rev: rotate
// the secret ONLY if (a) no subscription exists yet, or (b) the
// existing one matches our URL but the caller can't supply a
// usable stored secret (initialSecret absent, blank, or the public seed).
// Unknown formats warn but reuse the persisted bytes.
// Steady-state restarts find (existing sub + real SSM secret) and
// skip the rotate — every replica reads the same secret from SSM/env
// and stays in lock-step.
//
// Cold-bootstrap race (open): on the very first deploy to a fresh
// environment, no subscription exists yet AND no SSM secret exists
// yet, so all N replicas independently call POST /v1/webhooks →
// create N duplicate subscriptions, each with a distinct server-
// generated secret. SSM's PutParameter is last-write-wins so SSM
// converges to one replica's secret; the other N-1 replicas hold
// dead-secret subscriptions that 401 inbound deliveries forever.
// `dedupeSubscriptions` below is RECOVERY (next boot cleans up the
// duplicates) — it does NOT prevent the create-race on the first
// boot. The durable fix is upstream: qurl-service making POST
// /v1/webhooks idempotent on (owner_id, url). Until then, runbook
// pins the first deploy of a fresh environment to a single-replica
// rollout — see docs/qurl-webhook-rollout.md.
//
// Boot ordering note: the HTTP listener opens BEFORE the registrar
// resolves, so a webhook that arrives in the brief startup window
// hits the receiver before config.QURL_WEBHOOK_SECRET is updated.
// Result: 503 (if env didn't have a secret) or 401 (if env held a
// stale value). qurl-service retries both. The fire-and-forget call
// pattern in index.js owns this window; we don't mask it here.
//
// Owner-scope: subscriptions are tied to the owner_id of the API
// key used to create them. The bot uses QURL_API_KEY (same key it
// uses to mint qURLs), so the subscription receives events for the
// qURLs the bot creates — matching what /qurl send users care about.

const logger = require('./logger');
const { QURL_WEBHOOK_EVENTS } = require('./constants');
const {
  SERVER_SECRET_MIN_LENGTH,
  isInfraSeedSentinel,
  isServerIssuedSecret,
  isUsableSecret,
  assertUsableResponseSecret,
} = require('./utils/webhook-secret');

// Normalize a string env-var to a boolean using a small allowlist of
// truthy literals. Used by both call paths (Lambda + bot) so the
// kill-switch env var has consistent, intuition-matching semantics:
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=1     → true
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=true  → true
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=yes   → true
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=on    → true
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=0     → false (NOT "any non-empty string is truthy")
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=false → false
//   QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP=      → false
//   (unset)                                                  → false
function isTruthyEnvFlag(value) {
  if (typeof value !== 'string' || value.length === 0) return false;
  const normalized = value.trim().toLowerCase();
  return normalized === '1' || normalized === 'true' || normalized === 'yes' || normalized === 'on';
}

// LOAD-BEARING shared constant — the orphan-sweep description-prefix
// matcher derives this from the caller's `description`, so every
// caller of ensureWebhookSubscription whose subs should be co-swept
// MUST emit a description that starts with this prefix followed by
// ` (`. Two callers today:
//   - apps/discord/src/guild-webhook-link.js (imports this directly)
//   - apps/discord/lambda/webhook-registrar/index.js (passes through
//     a `description` from terraform — terraform must set a string
//     that begins `<DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX> (...)`
//     See infra-side `webhook_registrar_lambda.tf:webhook_registrar_description`.)
// Don't edit this without coordinating both call sites + the infra
// terraform string. Any drift silently disables the sweep for the
// drifted source's orphans (deleteDescriptionPrefix mismatch).
const DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX = 'Discord bot view counter';

const QURL_ACCESSED = QURL_WEBHOOK_EVENTS.ACCESSED;
const QURL_EXPIRED = QURL_WEBHOOK_EVENTS.EXPIRED;

// Wire-protocol event set every subscription this bot owns MUST carry.
// Kept as the source of truth for create + reconcile so the two paths
// can never drift to different event lists. Order is irrelevant here;
// reconcile uses set comparison.
const TARGET_EVENTS = Object.freeze([QURL_ACCESSED, QURL_EXPIRED]);

// Upstream secrets are 49 chars (whsec_ + 43 base64url), so every real value
// lands in the middle bucket; the top bucket only ever flags format drift.
const SECRET_LENGTH_DRIFT_THRESHOLD = 64;

function secretLengthBucket(value) {
  if (value.length < SERVER_SECRET_MIN_LENGTH) return `<${SERVER_SECRET_MIN_LENGTH}`;
  if (value.length < SECRET_LENGTH_DRIFT_THRESHOLD) return `${SERVER_SECRET_MIN_LENGTH}-${SECRET_LENGTH_DRIFT_THRESHOLD - 1}`;
  return `>=${SECRET_LENGTH_DRIFT_THRESHOLD}`;
}

function validateResponseSecret(value, operation) {
  assertUsableResponseSecret(value, operation);
  if (!isServerIssuedSecret(value)) {
    logger.warn(`${operation} response secret has an unexpected server format; persisting the authenticated response to avoid discarding an already-committed secret`, {
      op: operation,
      valueLengthBucket: secretLengthBucket(value),
    });
  }
}

// Strip secret-shaped fields anywhere in a parsed body before
// stringifying. Error messages echo response bodies into CloudWatch;
// defense-in-depth scrubbing avoids the secret leaking via a logger
// error. Walks objects + arrays recursively because qurl-service's
// error envelope shape isn't pinned — `data.webhook.secret`,
// `data[0].secret`, or `error.detail.secret` would all bypass a
// top-level-only redactor.
//
// Match policy: any key containing "secret" (case-insensitive), so
// `webhook_secret`, `signing_secret`, `secret_key`, `client_secret`
// all redact too. Receiver wouldn't accept those field names anyway —
// this is purely a log-leak guard.
const REDACT_MAX_DEPTH = 8;
const SECRET_KEY_RE = /secret/i;
function redactSecret(body, depth = 0) {
  // Fail-closed at the depth cap: return a marker instead of the raw
  // subtree, so a deeply-wrapped secret can't survive the truncation.
  // 8 levels is comfortably past any qurl-service error envelope shape
  // observed; deeper than that is anomalous and warrants visibility.
  if (depth > REDACT_MAX_DEPTH) return '[TRUNCATED]';
  if (!body || typeof body !== 'object') return body;
  if (Array.isArray(body)) return body.map(v => redactSecret(v, depth + 1));
  const out = {};
  for (const [k, v] of Object.entries(body)) {
    out[k] = SECRET_KEY_RE.test(k) ? '[REDACTED]' : redactSecret(v, depth + 1);
  }
  return out;
}

class QurlServiceError extends Error {
  constructor(status, body, op) {
    const safe = redactSecret(body);
    super(`qurl-service ${op} returned ${status}: ${typeof safe === 'string' ? safe : JSON.stringify(safe).slice(0, 400)}`);
    this.status = status;
    this.body = safe;
    this.op = op;
  }
}

// The registration Lambda ships as a source-only archive. Its HTTPS
// client uses the Node runtime and never forwards credentials on redirects.
async function registrarFetch(url, opts) {
  if (!process.env.AWS_LAMBDA_FUNCTION_NAME) {
    return require('./managed-fetch').managedFetch(url, opts);
  }
  const { request } = require('node:https');
  return new Promise((resolve, reject) => {
    const req = request(url, {
      method: opts.method, headers: opts.headers, signal: opts.signal,
      agent: false, minVersion: 'TLSv1.3', ecdhCurve: 'X25519MLKEM768',
    }, (res) => {
      const parts = [];
      res.on('error', reject);
      let size = 0;
      res.on('data', chunk => {
        size += chunk.length;
        if (size > 4 * 1024 * 1024) {
          res.destroy(new Error('Registrar response exceeds 4 MiB'));
          return;
        }
        parts.push(chunk);
      });
      res.on('end', () => resolve({
        status: res.statusCode, ok: res.statusCode >= 200 && res.statusCode < 300,
        text: async () => Buffer.concat(parts).toString('utf8'),
      }));
    });
    req.on('error', reject);
    req.end(opts.body);
  });
}

async function callQurlService({ method, path, apiEndpoint, apiKey, body, timeoutMs = 10_000 }) {
  const op = `${method} ${path}`;
  const opts = {
    method,
    headers: { Authorization: `Bearer ${apiKey}` },
    signal: AbortSignal.timeout(timeoutMs),
  };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await registrarFetch(`${apiEndpoint}${path}`, opts);
  } catch (err) {
    // fetch can reject before we have a response (AbortError on
    // timeout, DNS failure, TLS handshake error). Re-throw with `op`
    // attached so oncall greps for `op=GET /v1/webhooks` catch
    // network errors too, not just HTTP-status errors.
    err.op = op;
    throw err;
  }
  const text = await resp.text();
  let parsed = text;
  try { parsed = text ? JSON.parse(text) : null; } catch { /* keep as text */ }
  if (!resp.ok) throw new QurlServiceError(resp.status, parsed, op);
  return parsed;
}

// Canonicalize URL for comparison — strict equality (`s.url === bridgeUrl`)
// misses trailing-slash / default-port / host-case drift. URL().href
// round-trip handles HOST case (lowercased) + default ports (:80/:443
// elided). PATHNAME case is intentionally NOT folded — Express and
// qurl-service both route case-sensitively, so `/Webhooks/qurl` and
// `/webhooks/qurl` are genuinely different routes. QUERY STRINGS are
// preserved as-is (not normalized) — a sub registered with `?ver=1`
// is a different route than the unparametrized one. We do strip a
// trailing slash from the pathname (URL().href preserves it), since
// `/webhooks/qurl` and `/webhooks/qurl/` hit the same Express handler.
// Fall back to the raw string on a parse error so a future malformed
// URL doesn't crash boot.
function canonicalUrl(u) {
  try {
    const url = new URL(u);
    if (url.pathname.length > 1 && url.pathname.endsWith('/')) {
      url.pathname = url.pathname.slice(0, -1);
    }
    return url.href;
  } catch { return u; }
}

// Tri-state classifier output for the orphan filter. Defined above its
// only consumer (findExistingSubscriptions) for reading order. Uniform
// string values across all three results so a future `if (verdict)`
// can't fall into a truthiness footgun — only strict `===` against
// MATCH / NEAR_MISS_LIVENESS / NO_MATCH is valid.
const ORPHAN_FILTER_RESULTS = Object.freeze({
  MATCH: 'match',
  NEAR_MISS_LIVENESS: 'near-miss-liveness',
  NEAR_MISS_RETIREMENT: 'near-miss-retirement', // Matching peer; not marked for deletion.
  NO_MATCH: 'no-match',
});

// Returns ALL subscriptions matching our URL (typically 0 or 1; >1
// only after a cold-bootstrap race created duplicates — see the
// dedupe path in ensureWebhookSubscription). Paginates so a caller
// with many subs doesn't lose the match on page 2. Page size 100
// requested explicitly; loop bounded at 50 iterations (5000 subs)
// so a misbehaving cursor can't spin forever.
//
// Always returns `{ matches, orphans, nearMissCount, unmarkedCount }`.
// `orphans` is the subset of the walk's rows that the `orphanFilter(s)` classifies
// as a full match (URL-migration leftovers, see
// buildUrlMigrationOrphanFilter). `nearMissCount` is the count of rows
// that matched host+path+description but failed the liveness gate —
// useful observability: if the sweep DELETEs nothing despite a known
// rename, an operator can grep CloudWatch for the near-miss log to
// distinguish "qurl-service schema drifted (field missing)" from
// "everything looks alive." Only marked rows reach the liveness diagnostics.
// `unmarkedCount` counts matching cross-host rows awaiting explicit retirement.
//
// Two terminal states to distinguish:
//   - natural exhaustion (cursor walk ends, no more pages) → returns
//     {matches, orphans, nearMissCount, unmarkedCount}, possibly empty. Caller takes
//     create-fresh on empty matches.
//   - 50-page cap hit (cursor never ends) → THROWS, refuses to fall
//     through to create-fresh which would silently compound
//     duplicates on every restart.
async function findExistingSubscriptions({ apiEndpoint, apiKey, bridgeUrl, orphanFilter }) {
  const target = canonicalUrl(bridgeUrl);
  const matches = [];
  const orphans = [];
  let nearMissCount = 0;
  let unmarkedCount = 0;
  let cursor = '';
  for (let i = 0; i < 50; i++) {
    // Explicit limit=100 (vs relying on a server default that could
    // silently change). Combined with the 50-page cap, bounds the
    // total walk at 5000 subs.
    const qs = cursor ? `?cursor=${encodeURIComponent(cursor)}&limit=100` : '?limit=100';
    const path = `/v1/webhooks${qs}`;
    const resp = await callQurlService({ method: 'GET', path, apiEndpoint, apiKey });
    // Array.isArray guard — a future contract drift returning
    // `data: {...}` would otherwise iterate object property values in
    // a confusing way and silently treat them as subscription objects.
    const subs = Array.isArray(resp?.data) ? resp.data : [];
    for (const s of subs) {
      if (canonicalUrl(s.url) === target) {
        matches.push(s);
      } else if (orphanFilter) {
        const verdict = orphanFilter(s);
        if (verdict === ORPHAN_FILTER_RESULTS.MATCH) orphans.push(s);
        else if (verdict === ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS) nearMissCount += 1;
        else if (verdict === ORPHAN_FILTER_RESULTS.NEAR_MISS_RETIREMENT) unmarkedCount += 1;
      }
    }
    const next = resp && resp.meta && resp.meta.next_cursor;
    if (!next) return { matches, orphans, nearMissCount, unmarkedCount };
    cursor = next;
  }
  throw new Error('findExistingSubscriptions: pagination cap hit (50 pages, ~5000 subs); possible stuck cursor — refusing to fall through to create-fresh which would compound duplicates');
}

// Returns the outcome shape so a logging caller can distinguish
// "we actually deleted this row" from "the row was already absent
// (404)" without re-throwing on 404. The dedupe path doesn't care
// about the distinction; the URL-migration orphan-sweep path does
// (the runbook-grep contract on `URL-migration orphan deleted`
// should be true to that, not silently covering already-absent rows).
const DELETE_OUTCOMES = Object.freeze({
  DELETED: 'deleted',
  ALREADY_ABSENT: 'already-absent',
});
async function deleteSubscription({ apiEndpoint, apiKey, webhookId }) {
  try {
    await callQurlService({
      method: 'DELETE',
      path: `/v1/webhooks/${webhookId}`,
      apiEndpoint,
      apiKey,
    });
    return DELETE_OUTCOMES.DELETED;
  } catch (err) {
    // 404 = another replica deleted it concurrently. Treat as
    // success — the goal state ("this duplicate is gone") is met —
    // and signal the distinction so an observability caller can
    // pick the right log message.
    if (err.status === 404) return DELETE_OUTCOMES.ALREADY_ABSENT;
    throw err;
  }
}

// Derive the stable description prefix from the bot's current description.
// `description` shape today: `Discord bot view counter (region=..., env=...)`
// (central registrar) or `Discord bot view counter (guild=..., ...)`
// (per-guild link). Everything in parens varies with env/region/guild;
// everything BEFORE the first ` (` is the stable identity of "subs this
// bot creates". Extract that prefix so the URL-migration orphan sweep
// only matches the bot's own historical subs, never a sibling service's.
//
// LOAD-BEARING CONSTRAINT (don't quietly break this):
// description is set at CREATE time and NEVER reconciled (see the comment
// above createSubscription). The orphan retains whatever description the
// OLD deploy gave it. The sweep can only catch an orphan whose pre-`(`
// portion is BYTE-IDENTICAL to the bot's current pre-`(` portion. The
// motivating incident's orphan had description
//   `Discord bot — view counter (sandbox, owner-scoped)`
// (em-dash + different wording) while the current bot emits
//   `Discord bot view counter (...)`
// — those prefixes don't match, so that historical orphan is NOT swept
// by this code. That's fine for the recurrence-prevention goal (any
// future rename leaves an orphan whose description was minted by the
// CURRENT shape), but it means: if you ever edit the pre-`(` portion
// of the bot's description, every pre-edit orphan becomes permanently
// uncatchable. Pair any such edit with a one-off cleanup pass.
//
// PARSING FRAGILITY: the prefix is derived by splitting on the FIRST
// ` (`. If the stable segment ever grows its own parenthetical
// (e.g. `Discord bot (beta) view counter (env=...)`), the derived
// prefix silently shrinks to `Discord bot` and widens the match set
// dramatically. Keep the stable segment paren-free; if you need to
// embed parens, sharpen this parser at the same time.
//
// Falls back to the whole string if no ` (` present, so a caller passing
// a description without parens still gets a sensible match (string-exact).
function deriveDescriptionPrefix(description) {
  if (typeof description !== 'string' || description.length === 0) return '';
  const idx = description.indexOf(' (');
  return idx === -1 ? description : description.slice(0, idx);
}

// Pull the HOSTNAME (NOT host — `hostname` excludes the port) from a URL
// string. Returns null on parse failure so the caller can skip the row
// defensively (same fallback shape as canonicalUrl). The WHATWG URL
// parser lowercases `hostname` already, so no explicit fold needed.
//
// Hostname over host (port-insensitive): the orphan sweep classifies
// "same host with different port" as same-host, NOT cross-host. A
// hypothetical rename that only flips :8080 → :8443 (or implicit-443
// vs explicit-:443) wouldn't sweep — which is correct, since a port
// change at the same hostname doesn't break delivery routing (the new
// port still resolves to the same ALB; no orphan accrues). The bot's
// bridge URL today is unparametrized + port-less, so this is purely
// defense-in-depth against a future port-bearing URL.
function urlHost(u) {
  try { return new URL(u).hostname; } catch { return null; }
}

// Pull the pathname from a URL string with trailing-slash normalization
// (mirrors canonicalUrl semantics so `/webhooks/qurl` and `/webhooks/qurl/`
// compare equal). Returns null on parse failure.
//
// Semantic divergence vs canonicalUrl: this drops the query string
// (URL.pathname excludes it), whereas canonicalUrl preserves the query
// as route-distinguishing. The orphan sweep deliberately ignores the
// query — a rename should be cross-host on the same route, not gated on
// query-string equality. The bot's bridge URL is unparametrized today
// so the divergence is moot in practice; if a query string ever enters
// the bridge URL, re-evaluate whether sweep needs to consider it.
//
// Same-host query-string variant: a sub at `<bridgeUrl>?x=1` is NEITHER
// matched by `canonicalUrl` (query preserved → strict-eq miss) NOR
// classified as orphan (same host → filter rejects). So it's neither
// reused nor swept — it just sits there. Intentional: today the bot
// only registers the unparametrized form, and a hypothetical `?x=1`
// variant would belong to a different consumer (or an obsolete
// experiment) we shouldn't touch. If the bridge URL ever gains a query
// param, revisit the canonicalization too.
function urlPathname(u) {
  try {
    const url = new URL(u);
    let p = url.pathname;
    if (p.length > 1 && p.endsWith('/')) p = p.slice(0, -1);
    return p;
  } catch { return null; }
}

// URL-migration orphan predicate.
//
// Symptom (sandbox, 2026-06): the bot's `base_url` was renamed from
// `discord.sandbox.example.com` → `discord.connector.example.com`. The registrar's
// canonical-URL matcher correctly found ZERO subs at the new URL, so it
// CREATED a fresh subscription. The OLD subscription stayed alive in
// qurl-service — its secret unchanged, qurl-service kept trying to
// deliver to the old host (which still resolved to the same ALB), every
// delivery failed sig-verification at the bot (the bot now reads the
// NEW sub's secret from SSM). Net: 1475 failed deliveries to a permanent
// orphan + cluttered subscription list.
//
// Cleanup criteria (conservative — false-positive deletion of someone
// else's sub is far worse than a missed orphan):
//   1. URL pathname matches the bot's bridge URL pathname (same route)
//   2. URL host DIFFERS from the bot's current bridge URL host
//      (cross-host = candidate for rename)
//   3. Description matches the bot's stable description prefix EXACTLY
//      or with ' (' as the next character — i.e. the prefix is the full
//      stable segment, not just an arbitrary character-prefix. Without
//      the boundary, `Discord bot view counter` would over-match a
//      hypothetical `Discord bot view counterX (...)` sibling.
//      This is the safety net that keeps sibling-service subs (e.g.
//      `qurl-s3-connector resource.closed subscription`) out of the
//      deletion set even though they share owner_id with the bot under
//      today's bot-API-key-shared model.
//      Per-guild interaction: guild-webhook-link.js's ensureWebhookSubscription
//      calls use the SAME `config.BASE_URL/webhooks/qurl` as the central
//      registrar — they all converge on one owner-scoped subscription
//      (qurl-service's owner-scoped semantics + this file's dedupe path
//      ensure single-sub-per-owner-per-URL). So "per-guild subs" aren't
//      a separate class of live row to protect; whatever description
//      landed first sticks. After a rename, that one old-host sub IS
//      the orphan this sweep targets — regardless of whether the first-
//      to-register was the central Lambda or a guild link.
//   4. Explicit retirement marker: description ends with ` [ORPHAN]`.
//   5. Liveness gate: BOTH `last_delivery_success === false` AND
//      `failure_count >= URL_MIGRATION_ORPHAN_MIN_FAILURES`. The
//      compound check tolerates not just transient delivery failures
//      but also short sustained outages (the floor is 30, not 3, so
//      a peer needs ~minutes of consecutive failures before becoming
//      sweep-eligible). Strictness on `=== false` (vs `!== true`): a
//      brand-new sub with no deliveries yet typically reports
//      null/undefined — treat that as "presumed alive, do not delete."
//
//      An operator must first append the exact ` [ORPHAN]` suffix to the
//      retired subscription's description. Never mark an active peer, even
//      during a long outage. Failure counts alone cannot identify retirement
//      (#827); unmarked historical rows require explicit operator cleanup.
//      Any registrar sharing the API owner can delete marked rows; see the runbook.
//      Marked rows whose last delivery succeeded still wait for failed deliveries.
//
//      TODO(upstream-contract): field names `last_delivery_success` and
//      `failure_count` are pinned against qurl-service's webhook list
//      response shape. If qurl-service drifts those names/types, the
//      strict-equality check fails closed (no wrong deletions) but the
//      feature silently becomes a no-op — surfaced via the near-miss
//      observability log.
//
// Returned as a closure so it composes into `findExistingSubscriptions`
// as the `orphanFilter` arg: one cursor walk produces both the matches
// AND the orphan candidates, avoiding a second full-scan on every
// create-fresh boot. Returns null when no safe prefix can be derived —
// callers treat that as "skip the sweep".
// MIN_FAILURES tunes the compound liveness gate's transient-blip
// tolerance — a candidate sub with last_delivery_success=false AND
// failure_count below this is treated as transient (NEAR_MISS), not
// orphan-confirmed (MATCH). Sized at 30 (not 3) because:
//   - The motivating orphan had 1475, comfortably above.
//   - The explicit retirement marker distinguishes a retired endpoint from
//     a peer outage. The failure floor remains an extra delay before deletion.
//   - Cost is asymmetric: a true URL-migration orphan's failure_count
//     climbs unbounded, so the higher floor just delays cleanup by a
//     bounded amount, not prevents it. A false-positive deletion of a
//     healthy peer is by contrast unrecoverable without re-creating.
//
// TODO(upstream-contract): the threshold value still assumes
// qurl-service increments `failure_count` ONCE PER FAILED DELIVERY
// (not per retry attempt within a delivery) and that delivery
// attempts continue for dead hosts. If the increment semantics ever
// change to count attempts, OR if qurl-service stops attempting
// deliveries to dead hosts (signal stalls), the threshold's safety
// margin changes. Pin against qurl-service's published counter
// semantics when they exist; absent that, the assumption is
// observational.
const URL_MIGRATION_ORPHAN_MIN_FAILURES = 30;
const URL_MIGRATION_RETIREMENT_MARKER = ' [ORPHAN]';
// ORPHAN_FILTER_RESULTS defined above findExistingSubscriptions (the
// only consumer) so the predicate composes cleanly. The
// observability rationale for the tri-state: "matched everything except
// the liveness gate" is the case we WANT to surface in CloudWatch so an
// operator can grep CloudWatch for "schema field is missing" (TODO
// upstream-contract above) vs "field is present but says alive" without
// staring at qurl-service directly.
function buildUrlMigrationOrphanFilter({ bridgeUrl, descriptionPrefix }) {
  if (!descriptionPrefix) return null;
  const targetHost = urlHost(bridgeUrl);
  const targetPath = urlPathname(bridgeUrl);
  if (!targetHost || !targetPath) return null;
  const prefixWithBoundary = `${descriptionPrefix} (`;
  return function classifyOrphanCandidate(s) {
    const subHost = urlHost(s.url);
    const subPath = urlPathname(s.url);
    if (subHost === null || subPath === null) return ORPHAN_FILTER_RESULTS.NO_MATCH;
    if (subPath !== targetPath) return ORPHAN_FILTER_RESULTS.NO_MATCH;
    if (subHost === targetHost) return ORPHAN_FILTER_RESULTS.NO_MATCH;
    // TODO(upstream-contract): webhook PATCH/list preserve description verbatim (500-character schema limit).
    if (typeof s.description !== 'string') return ORPHAN_FILTER_RESULTS.NO_MATCH;
    const isRetired = s.description.endsWith(URL_MIGRATION_RETIREMENT_MARKER);
    const subDesc = isRetired ? s.description.slice(0, -URL_MIGRATION_RETIREMENT_MARKER.length) : s.description;
    if (subDesc !== descriptionPrefix && !subDesc.startsWith(prefixWithBoundary)) {
      return ORPHAN_FILTER_RESULTS.NO_MATCH;
    }
    // Delivery failures never authorize retirement, even during a long peer outage.
    if (!isRetired) return ORPHAN_FILTER_RESULTS.NEAR_MISS_RETIREMENT;
    // From here on: host + path + description all match (a "candidate").
    // Liveness gate decides match vs near-miss. Both checks below
    // route an unparseable / missing field to NEAR_MISS_LIVENESS
    // (not MATCH) — the row is held back from deletion (fail-closed)
    // but is still counted toward `nearMissCount` so the schema-drift
    // case surfaces in the observability log, rather than silently
    // disappearing into NO_MATCH.
    if (s.last_delivery_success !== false) return ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS;
    // Number.isFinite (not typeof === 'number') because NaN is
    // typeof 'number' AND NaN < anything is false — a NaN failure_count
    // would slip through `typeof` check then fail the `<` comparison and
    // classify as MATCH (delete), contradicting the stated fail-closed
    // invariant. isFinite rejects NaN, +/-Infinity, and non-numbers
    // uniformly.
    if (!Number.isFinite(s.failure_count) || s.failure_count < URL_MIGRATION_ORPHAN_MIN_FAILURES) {
      return ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS;
    }
    return ORPHAN_FILTER_RESULTS.MATCH;
  };
}

// Best-effort DELETE for each URL-migration orphan. A failure on one
// orphan logs at error level and continues to the next + to the normal
// create path. Blocking the create on a stale-orphan delete failure
// would leave the bot UN-registered (no new sub) AND still-orphaned
// (old sub undeleted) — strictly worse than the orphan-only state we
// started in.
//
// Failure-class semantics:
//   - 5xx + network errors: log at ERROR, retry on next invocation
//     (transient; CloudWatch alarm pattern on the error line catches
//     a sustained problem).
//   - 4xx (other than 404): log at WARN once per (webhook_id, status)
//     pair per process lifetime, then suppress further attempts'
//     identical log lines. The bot path (`guild-webhook-link.js`)
//     runs many times per day across N replicas; without this dedupe
//     a permanently-undeletable orphan (e.g. 403 if the API key
//     loses delete scope on that resource) would emit an error line
//     every guild-link forever, drowning the signal. The DELETE
//     itself is still attempted on every invocation (idempotent;
//     the next boot's API key MAY have different scope, or the
//     resource state MAY change) — only the log is suppressed.
//   - 404: classified as `DELETE_OUTCOMES.ALREADY_ABSENT` upstream in
//     `deleteSubscription`, surfaced as the "already absent" log line.
//
// Sequential DELETEs because orphan counts are typically 0-1; parallel
// would buy nothing and hurt per-orphan log isolation.
const persistentClientErrorSuppressionCache = new Set();
// Same dedupe pattern for the near-miss observability log, keyed on
// (bridgeUrl, count) so an INCREASE in near-misses re-fires the log
// (something new became sweep-eligible) while a steady-state perpetual
// near-miss (e.g. multi-region healthy sibling) emits the line ONCE
// per process and stays quiet thereafter.
const nearMissLogSuppressionCache = new Set();
// 4xx other than 404 → "persistent client error" → suppress repeated
// logs. 404 is success (DELETE_OUTCOMES.ALREADY_ABSENT, handled upstream).
// 429 is rate-limiting — transient by nature, retrying with backoff is
// the right behavior — route to the 5xx/transient branch (log every
// time) so a sustained rate-limit doesn't silently mask itself after
// the first log.
function isPersistentClientError(status) {
  if (typeof status !== 'number') return false;
  if (status < 400 || status >= 500) return false;
  if (status === 404 || status === 429) return false;
  return true;
}
async function cleanupUrlMigrationOrphans({ apiEndpoint, apiKey, orphans }) {
  for (const orphan of orphans) {
    try {
      const outcome = await deleteSubscription({ apiEndpoint, apiKey, webhookId: orphan.webhook_id });
      // Distinguish "this code's DELETE landed" from "another invocation
      // beat us to it (404)" so the runbook-grep on
      // `URL-migration orphan deleted` stays accurate to who actually
      // removed the row. Both are success states for cleanup; only
      // the log line differs.
      const msg = outcome === DELETE_OUTCOMES.ALREADY_ABSENT
        ? 'URL-migration orphan already absent (concurrent cleanup)'
        : 'URL-migration orphan deleted';
      logger.info(msg, {
        old_url: orphan.url,
        webhook_id: orphan.webhook_id,
        description: orphan.description,
        failure_count: orphan.failure_count,
        last_delivery_success: orphan.last_delivery_success,
      });
    } catch (err) {
      // Persistent client error (4xx other than 404): log once per
      // (webhook_id, status) per process to avoid drowning the signal
      // on the bot path where the sweep runs many times/day. 5xx and
      // network errors log every time (transient → repeating is the
      // signal).
      if (isPersistentClientError(err.status)) {
        const cacheKey = `${orphan.webhook_id}:${err.status}`;
        if (!persistentClientErrorSuppressionCache.has(cacheKey)) {
          persistentClientErrorSuppressionCache.add(cacheKey);
          logger.warn('URL-migration orphan delete failed with persistent 4xx (subsequent identical attempts suppressed this process)', {
            old_url: orphan.url,
            webhook_id: orphan.webhook_id,
            error: err.message,
            status: err.status,
            op: err.op,
          });
        }
      } else {
        logger.error('URL-migration orphan delete failed (continuing — next invocation retries)', {
          old_url: orphan.url,
          webhook_id: orphan.webhook_id,
          error: err.message,
          status: err.status,
          op: err.op,
        });
      }
    }
  }
}

// Test seam — the suppression caches are process-scoped (module-level
// Sets), so unit tests that exercise the suppression across multiple
// invocations need a way to reset between cases.
function _resetUrlMigrationOrphanDeleteSuppressionCache() {
  persistentClientErrorSuppressionCache.clear();
  nearMissLogSuppressionCache.clear();
}

// Pick a deterministic survivor across replicas so two replicas racing
// on dedupe converge on the same one without coordination. Oldest-by-
// created_at is the natural choice (first-to-exist wins); fall back to
// lexicographic webhook_id when qurl-service omits the timestamp. Both
// keys are independent of replica identity, so both replicas pick the
// same survivor and both call DELETE on the same set of duplicates
// (404-on-second is handled in `deleteSubscription`).
function pickSurvivor(matches) {
  if (matches.length === 0) return null;
  if (matches.length === 1) return matches[0];
  const sorted = [...matches].sort((a, b) => {
    // Asymmetric timestamps: the row with a timestamp wins (it carries
    // more information than the row without). Only fall through to lex
    // when both lack or both share the same timestamp.
    if (a.created_at && !b.created_at) return -1;
    if (!a.created_at && b.created_at) return 1;
    if (a.created_at && b.created_at && a.created_at !== b.created_at) {
      return a.created_at < b.created_at ? -1 : 1;
    }
    return (a.webhook_id || '') < (b.webhook_id || '') ? -1 : 1;
  });
  return sorted[0];
}

// Max chars for the human-readable description in qurl-service. Sliced
// at the wire boundary (here) rather than at the caller so future
// callers don't have to remember the cap. The 200 is defense against
// a hypothetical future server-side cap that would otherwise 4xx the
// create into an infinite retry-create loop — qurl-service doesn't
// document one today.
const DESCRIPTION_MAX_LEN = 200;

// Note: `description` is set only at create time and is not reconciled
// on subsequent boots. Region / NODE_ENV captured in the description
// string can go stale after env rename / region migration; that's
// observability-only (qurl-service UI label) and not worth a PATCH
// on every boot.
async function createSubscription({ apiEndpoint, apiKey, bridgeUrl, description }) {
  const safeDescription = typeof description === 'string' ? description.slice(0, DESCRIPTION_MAX_LEN) : '';
  const resp = await callQurlService({
    method: 'POST',
    path: '/v1/webhooks',
    apiEndpoint,
    apiKey,
    body: {
      url: bridgeUrl,
      events: [...TARGET_EVENTS],
      description: safeDescription,
    },
  });
  // Defensive: if a future contract drift returns {data: null} or
  // omits the fields, accessing .webhook_id/.secret would throw a
  // raw TypeError with no context. Surface the contract violation
  // explicitly so the boot-log error is greppable.
  const data = resp?.data;
  if (!data
      || typeof data.webhook_id !== 'string' || data.webhook_id.length === 0) {
    throw new Error('createSubscription: contract drift (response missing or empty webhook_id)');
  }
  validateResponseSecret(data.secret, 'createSubscription');
  return data;
}

async function rotateSecret({ apiEndpoint, apiKey, webhookId }) {
  const resp = await callQurlService({
    method: 'POST',
    path: `/v1/webhooks/${webhookId}/secret`,
    apiEndpoint,
    apiKey,
  });
  const data = resp?.data;
  validateResponseSecret(data?.secret, 'rotateSecret');
  return data;
}

async function patchEvents({ apiEndpoint, apiKey, webhookId, events }) {
  await callQurlService({
    method: 'PATCH',
    path: `/v1/webhooks/${webhookId}`,
    apiEndpoint,
    apiKey,
    body: { events },
  });
}

// Best-effort: don't throw on failure. Secret persistence is
// observability, not load-bearing. The caller decides the
// persistence backend (SSM today, could be DDB / Secrets Manager
// later) via the persistSecret callback.
async function bestEffortPersist({ persistSecret, value }) {
  if (typeof persistSecret !== 'function') return;
  try {
    await persistSecret(value);
    logger.info('qURL webhook secret persisted');
  } catch (err) {
    const level = err.name === 'AccessDeniedException' ? 'warn' : 'error';
    // Cap err.message length — if a future SDK ever echoes the
    // attempted-write value into a validation error, an unbounded log
    // line would leak the secret to CloudWatch. 200 chars is enough
    // for typical SDK errors ("User is not authorized to perform: ...")
    // and short enough that a multi-KB leak would be visibly truncated.
    const safeMsg = typeof err.message === 'string' ? err.message.slice(0, 200) : '';
    logger[level]('qURL webhook secret persistence failed (auto-register continues with in-memory secret only)', {
      error: safeMsg,
      code: err.name,
    });
  }
}

// Reconcile the events list on an existing subscription so it exactly
// covers TARGET_EVENTS. PATCH is idempotent so two replicas racing here
// is harmless. Factored out because the reuse path and the rotate path
// both need it.
//
// Set-based comparison (not `.includes(ACCESSED)`): the pre-EXPIRED
// version of this function would short-circuit as soon as `accessed`
// was present, silently leaving an `accessed`-only subscription in
// place even when the target set had grown to include `expired`. Any
// subsequent additions to TARGET_EVENTS would suffer the same drift.
// Symmetric-difference logic ensures the subscription's event list
// matches TARGET_EVENTS exactly, so dropping the inclusion-check
// short-circuit is intentional.
async function reconcileEvents({ apiEndpoint, apiKey, existing }) {
  // Array.isArray guard — a future contract drift returning
  // `events: "qurl.accessed,qurl.expired"` (string) would otherwise
  // pass a `.includes(...)` style check via string-contains and skip
  // the PATCH despite drift. Treat any non-array as missing.
  const current = Array.isArray(existing?.events) ? existing.events : [];
  const currentSet = new Set(current);
  const targetSet = new Set(TARGET_EVENTS);
  const sameSize = currentSet.size === targetSet.size;
  const sameMembers = sameSize && [...targetSet].every(e => currentSet.has(e));
  if (sameMembers) return;
  logger.info('qURL webhook subscription events drift — PATCHing to TARGET_EVENTS', {
    webhookId: existing.webhook_id,
    current,
    target: [...TARGET_EVENTS],
  });
  await patchEvents({ apiEndpoint, apiKey, webhookId: existing.webhook_id, events: [...TARGET_EVENTS] });
}

/**
 * Ensure a qurl.accessed subscription exists for the bot's bridge URL.
 * Returns the secret to use for HMAC verification.
 *
 * @param {object} opts
 * @param {string} opts.apiEndpoint    - qurl-service base URL
 * @param {string} opts.apiKey         - bot's QURL_API_KEY
 * @param {string} opts.bridgeUrl      - bot's own /webhooks/qurl URL
 * @param {string} opts.description    - human-readable; surfaces in qurl-service UI
 * @param {string} [opts.initialSecret] - the secret the caller already has in-memory (e.g. from SSM/env). When it is nonblank and not the public seed AND an existing subscription is found, the registrar SKIPS rotation — every replica reuses the same secret instead of rotating each other into uselessness. Unknown formats warn without rotation. Unset, blank, or the infra-side SSM seed sentinel takes the bootstrap-rotate path.
 * @param {Function} [opts.persistSecret] - optional async(secret) → void callback for best-effort persistence
 * @param {boolean} [opts.urlMigrationSweepEnabled=true] - hard guard for the cross-host orphan sweep. Default ON for today's single-host deployment. Set to `false` BEFORE any active-active multi-region rollout under a shared `QURL_API_KEY` — see #827. A false value disables both the orphan classification (no near-miss logging, no DELETE attempts) and short-circuits the whole sweep path; matches + dedupe still run normally.
 * @returns {Promise<{secret: string, webhookId: string, action: 'created' | 'rotated' | 'reused', ownerId: string}>}
 *   `ownerId` is the qurl-service auth0 owner the API key resolves to. Required
 *   by per-guild callers for receiver routing.
 */
async function ensureWebhookSubscription(opts) {
  const {
    apiEndpoint, apiKey, bridgeUrl, description, initialSecret, persistSecret,
    urlMigrationSweepEnabled = true,
  } = opts;
  if (!apiEndpoint || !apiKey || !bridgeUrl) {
    throw new Error('ensureWebhookSubscription: apiEndpoint, apiKey, bridgeUrl all required');
  }

  // Find all subs matching our URL. Normally 0 or 1. >1 means a prior
  // cold-bootstrap created duplicates — RECOVER by keeping the
  // deterministic survivor + deleting the rest. Both replicas independently
  // pick the same survivor (oldest by created_at) so concurrent dedupe
  // converges without coordination.
  //
  // Co-collect URL-migration orphan candidates in the same cursor walk —
  // subs at the same `/webhooks/qurl` path but a DIFFERENT host whose
  // description starts with this bot's stable prefix. Picked up here so
  // the create-fresh branch below doesn't pay a second full scan. See
  // buildUrlMigrationOrphanFilter for the safety criteria.
  // Hard guard: `urlMigrationSweepEnabled=false` collapses the filter
  // to null so no row is classified as orphan or near-miss. The Lambda
  // wrapper reads `QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP`
  // to disable cleanup without code changes. Both call paths also require
  // the explicit retirement marker, so outage length cannot select a peer.
  const orphanFilter = urlMigrationSweepEnabled
    ? buildUrlMigrationOrphanFilter({
      bridgeUrl,
      descriptionPrefix: deriveDescriptionPrefix(description),
    })
    : null;
  const { matches, orphans, nearMissCount, unmarkedCount } = await findExistingSubscriptions({
    apiEndpoint, apiKey, bridgeUrl, orphanFilter,
  });

  // Best-effort orphan cleanup runs BEFORE the find-or-create branching,
  // not just before create. If the create-fresh branch ran on a previous
  // boot and the orphan DELETE 5xx'd, that boot would create the new sub
  // anyway — and on every subsequent boot the new sub is found at
  // `bridgeUrl`, the existing/reuse branches return early, and the
  // orphan-cleanup would never get another chance to retry. Hoisting
  // here makes the retry-on-next-boot claim actually true: every boot
  // collects orphans during the cursor walk and DELETEs whatever it
  // finds, regardless of whether it then takes existing/reuse/rotate/create.
  if (orphans.length > 0) {
    await cleanupUrlMigrationOrphans({ apiEndpoint, apiKey, orphans });
  }
  // Observability: surface "matched host+path+description but failed
  // the liveness gate" so an operator can distinguish qurl-service
  // schema drift from a still-alive sibling without inspecting subs
  // by hand. Deduped per-process by (bridgeUrl, nearMissCount) so a
  // perpetual near-miss (e.g. a healthy cross-host sibling under a
  // hypothetical shared-API-key multi-region rollout, #827) doesn't
  // emit a log line on every guild-link event. The count is part of
  // the dedupe key so an INCREASE in near-misses re-fires the log.
  if (nearMissCount > 0) {
    const nearMissCacheKey = `${bridgeUrl}:${nearMissCount}`;
    if (!nearMissLogSuppressionCache.has(nearMissCacheKey)) {
      nearMissLogSuppressionCache.add(nearMissCacheKey);
      // orphan_delete_attempts (not _deletes): a 5xx'd DELETE still
      // counts here, since the per-orphan INFO/ERROR lines are the
      // authoritative success/failure record. Naming it _deletes would
      // mislead an operator reading "orphan_delete_attempts: 2" when
      // only one corresponding "URL-migration orphan deleted" line
      // exists.
      logger.info('URL-migration orphan sweep — liveness-gated near-misses', {
        near_miss_count: nearMissCount,
        orphan_delete_attempts: orphans.length,
        url: bridgeUrl,
      });
    }
  }

  if (unmarkedCount > 0) {
    const cacheKey = `unmarked:${bridgeUrl}:${unmarkedCount}`;
    if (!nearMissLogSuppressionCache.has(cacheKey)) {
      nearMissLogSuppressionCache.add(cacheKey);
      logger.info('Cross-host webhook subscriptions retained without retirement markers; they may be live peers', {
        unmarked_count: unmarkedCount, url: bridgeUrl,
      });
    }
  }

  const existing = pickSurvivor(matches);
  if (typeof existing?.description === 'string' && existing.description.endsWith(URL_MIGRATION_RETIREMENT_MARKER)) {
    logger.warn('Active webhook subscription is marked retired; remove retirement markers before reusing its URL', {
      webhook_id: existing.webhook_id, url: bridgeUrl,
    });
  }
  const wasDedupe = matches.length > 1 && existing != null;
  if (wasDedupe) {
    const losers = matches.filter(s => s.webhook_id !== existing.webhook_id);
    logger.warn('qURL webhook subscription duplicates detected — deleting non-survivors', {
      total: matches.length,
      survivor: existing.webhook_id,
      losers: losers.map(s => s.webhook_id),
      url: bridgeUrl,
    });
    // Parallel — each DELETE is independent + the 404-on-concurrent-
    // delete path is already swallowed per-loser, so concurrency is
    // safe. N=2-5 in practice (replica count); sequential would add
    // ~100-200ms per loser on the recovery boot. allSettled (vs all)
    // so a non-404 rejection on one sibling doesn't leave siblings'
    // promises unhandled — we collect every rejection, then throw the
    // first one explicitly so the call site sees a single greppable
    // failure with clean stack trace.
    const results = await Promise.allSettled(losers.map(loser =>
      deleteSubscription({ apiEndpoint, apiKey, webhookId: loser.webhook_id }),
    ));
    const firstReject = results.find(r => r.status === 'rejected');
    if (firstReject) throw firstReject.reason;
  }

  let webhookId;
  let secret;
  let action;

  // Skip-rotation guard: an existing subscription PLUS a known-good
  // initial secret means we're in steady-state — any other replica
  // already created the sub and put the secret in SSM/env, and we
  // can trust both. Rotating here would split-brain the fleet.
  //
  // EXCEPT after dedupe: the SSM secret may belong to a replica's POST
  // that we just DELETEd (cold-bootstrap created N subs each with a
  // distinct server-generated secret; SSM is last-write-wins, so the
  // surviving sub's secret is almost certainly NOT the one in SSM).
  // Force a rotate so SSM gets a known-good value tied to the
  // survivor. One-time cost on dedupe; subsequent restarts reuse.
  // Reuse the stored response bytes even after upstream format drift. A
  // nonblank secret is not proof of agreement with upstream; SSM must hold the
  // registrar's persisted response. Never reuse Terraform's public seed.
  const initialIsRealSecret = isUsableSecret(initialSecret);
  if (existing
      && typeof initialSecret === 'string'
      && initialSecret.length > 0
      && !isServerIssuedSecret(initialSecret)) {
    // The sentinel is designed bootstrap state; reserve WARN for surprises.
    // Log the decision actually taken below (dedupe forces a rotate even
    // when the stored key is usable), not just the classification.
    const seedSentinel = isInfraSeedSentinel(initialSecret);
    const reusing = initialIsRealSecret && !wasDedupe;
    const meta = {
      webhookId: existing.webhook_id,
      seedSentinel,
      valueLengthBucket: secretLengthBucket(initialSecret),
      action: reusing ? WEBHOOK_ACTIONS.REUSED : WEBHOOK_ACTIONS.ROTATED,
    };
    if (seedSentinel) {
      logger.info('qURL webhook SSM secret is the infra seed sentinel — rotating as designed', meta);
    } else if (reusing) {
      logger.warn('qURL webhook initial secret has unrecognized format — reusing stored key', meta);
    } else {
      logger.warn(initialIsRealSecret
        ? 'qURL webhook initial secret has unrecognized format — rotating after dedupe'
        : 'qURL webhook initial secret is blank — rotating instead of reusing', meta);
    }
  }

  // Forwarded so per-guild callers can route inbound webhooks
  // without a second GET /v1/webhooks.
  let ownerId;

  if (existing && initialIsRealSecret && !wasDedupe) {
    // Trust assumption: the SSM-loaded `initialSecret` matches the
    // existing sub's server-side secret. No challenge/verify here.
    // If SSM ever desyncs from qurl-service (partial backup restore,
    // manual SSM edit, missed rotation step), the receiver 401s
    // every webhook. Operator recovery: clear SSM, re-invoke Lambda
    // → bootstrap-rotate path lands a known-good shared secret.
    webhookId = existing.webhook_id;
    secret = initialSecret;
    action = WEBHOOK_ACTIONS.REUSED;
    ownerId = existing.owner_id;
    // Wrap the PATCH in try/catch matching the rotate branch — a
    // transient 5xx here shouldn't flip the boot log to "self-
    // registration failed" when the in-memory secret is already
    // correct (initialSecret). Events drift is recoverable on the
    // next boot via the same code path.
    try {
      await reconcileEvents({ apiEndpoint, apiKey, existing });
    } catch (err) {
      logger.error('qURL webhook subscription events PATCH failed in reuse path (continuing — receiver still works with initialSecret)', {
        webhookId, op: 'reconcileEvents', error: err.message, status: err.status,
      });
    }
    logger.info('qURL webhook subscription reused (existing found, SSM secret trusted, no rotate)', { webhookId, url: bridgeUrl });
    return { secret, webhookId, action, ownerId };
  }

  if (existing) {
    // Bootstrap path: subscription exists but we don't have a usable
    // secret in-memory (initialSecret empty or unset). Rotate FIRST
    // so the boot can succeed even if the events PATCH fails — a
    // stuck PATCH shouldn't block secret recovery.
    webhookId = existing.webhook_id;
    ownerId = existing.owner_id;
    const rotated = await rotateSecret({ apiEndpoint, apiKey, webhookId });
    secret = rotated.secret;
    action = WEBHOOK_ACTIONS.ROTATED;
    try {
      await reconcileEvents({ apiEndpoint, apiKey, existing });
    } catch (err) {
      // Log + continue: rotation already landed, so the bot is
      // functionally healthy. Events drift can be reconciled on the
      // next boot or via a manual PATCH.
      logger.error('qURL webhook subscription events PATCH failed after rotate (continuing — rotation succeeded)', {
        webhookId, op: 'reconcileEvents', error: err.message, status: err.status,
      });
    }
    logger.info('qURL webhook subscription reconciled (existing found, bootstrap rotate)', { webhookId, url: bridgeUrl });
  } else {
    // URL-migration orphan cleanup already ran above (pre-branch), so
    // we can go straight to create here.
    if (isInfraSeedSentinel(initialSecret)) {
      logger.info('qURL webhook SSM secret is the infra seed sentinel and no subscription exists — creating as designed');
    }
    const created = await createSubscription({ apiEndpoint, apiKey, bridgeUrl, description });
    webhookId = created.webhook_id;
    secret = created.secret;
    action = WEBHOOK_ACTIONS.CREATED;
    ownerId = created.owner_id;
    logger.info('qURL webhook subscription created', { webhookId, url: bridgeUrl });
  }

  // Note: no second secret guard here — `createSubscription` and
  // `rotateSecret` both reject unusable/public-seed responses before
  // returning, while preserving authenticated format-drift responses.

  await bestEffortPersist({ persistSecret, value: secret });

  return { secret, webhookId, action, ownerId };
}

// Build a persistSecret callback that writes the rotated secret to an
// SSM SecureString parameter with a 5s timeout. Extracted from
// index.js so the timeout-placement (abortSignal on send's second arg,
// NOT on the Command constructor — the constructor silently drops
// extra args and defeats the timeout) is greppable and pinnable in
// tests. Callers inject the SDK module + client to keep this file
// SDK-import-free (so unit tests don't have to mock SSM SDK eagerly).
function buildSsmPersistSecret({ ssmClient, paramName, PutParameterCommand, timeoutMs = 5_000 }) {
  return async (secret) => {
    await ssmClient.send(
      new PutParameterCommand({
        Name: paramName,
        Type: 'SecureString',
        Value: secret,
        Overwrite: true,
      }),
      { abortSignal: AbortSignal.timeout(timeoutMs) },
    );
  };
}

// Frozen enum mirrors the LINK_RESULTS / VERIFY_RESULTS pattern in
// sibling modules — a typo in any assignment site fails as
// `WEBHOOK_ACTIONS.UNDEFINED_THING` at require time, not as a
// silent string-comparison miss in a future caller.
const WEBHOOK_ACTIONS = Object.freeze({
  CREATED: 'created',
  ROTATED: 'rotated',
  REUSED: 'reused',
});

module.exports = {
  ensureWebhookSubscription,
  deleteSubscription,
  buildSsmPersistSecret,
  WEBHOOK_ACTIONS,
  DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX,
  DELETE_OUTCOMES,
  isTruthyEnvFlag,
  // Exposed for webhook-subscriptions.js so owner discovery goes through the
  // same QurlServiceError / op-tagged transport as the registrar — kept off
  // _internals because it has a stable contract and an external caller.
  callQurlService,
  // Same reason: owner discovery compares subscription URLs against the
  // bridge URL with the registrar's own canonicalization.
  canonicalUrl,
  _internals: {
    pickSurvivor,
    redactSecret,
    QurlServiceError,
    deriveDescriptionPrefix,
    buildUrlMigrationOrphanFilter,
    cleanupUrlMigrationOrphans,
    ORPHAN_FILTER_RESULTS,
    URL_MIGRATION_ORPHAN_MIN_FAILURES,
    _resetUrlMigrationOrphanDeleteSuppressionCache,
  },
};
