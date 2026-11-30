// QURL_DEPLOYMENT is consumed and strictly validated by @layervai/qurl/node.
const os = require('os');
const { isInfraSeedSentinel } = require('./utils/webhook-secret');

// Prod safety guard: refuse to boot with DDB_TEST_ENDPOINT set under
// NODE_ENV=production. `DDB_TEST_ENDPOINT` is a local-dev / mock-test
// hook honored by `ddb-store.js`, `flow-state.js`, and
// `gateway-session-store.js`; a stale value leaking into a production
// env (CI variable copied across envs, dev `.env` accidentally
// shipped, container template propagating the local-dev block) would
// silently redirect every DDB call to whatever the endpoint resolves
// to — the same kind of silent-redirect footgun the DDB_TABLE_PREFIX
// guard in `ddb-store.js` closes. Guarding here in `config.js` (the
// first module loaded) fires before any DDB client constructor in
// the require graph.
if (process.env.NODE_ENV === 'production' && process.env.DDB_TEST_ENDPOINT) {
  throw new Error(`DDB_TEST_ENDPOINT='${process.env.DDB_TEST_ENDPOINT}' is set under NODE_ENV=production. This env var is for local-dev / aws-sdk-client-mock only — unset it in the production deployment template before booting.`);
}

// Sync derivation for INSTANCE_ID / INSTANCE_IP (hot-standby identity).
// Each helper runs once at module-load and is cached into the exported
// config object — readers of `config.INSTANCE_ID` see a frozen value,
// not a re-evaluation on access.
//
// ECS Fargate awsvpc gives each task its own hostname and ENI, but it
// does NOT substitute `${ECS_TASK_ARN}` into task-def env-var values
// (only `command = []` and `entryPoint = []` see that interpolation).
// Rather than spin up an async ECS-metadata-endpoint fetch at boot —
// which would push the missing-env guard past module load and add an
// HTTP dependency to startup — derive both values from Node's `os`
// module, which is sync, network-free, and works identically in ECS,
// local docker, and unit tests. Per-field semantics are commented at
// the call sites below.
//
// LOAD-BEARING INVARIANT for the lock primitive: two replicas in the
// same ECS service MUST see different INSTANCE_ID values. Fargate
// assigns a unique short alphanumeric hostname per task, which
// satisfies this — but if a future runtime ever reused hostnames
// across replicas in the same service, the DDB lock would short-
// circuit and both replicas would believe they hold leadership.
// The peer-heartbeat row collision (two writers on the same composite
// key) would surface post-deploy as a telemetry signal.
// Env overrides are trimmed for parity with GUILD_ID / STORE_TYPE
// upstream — a trailing space on INSTANCE_ID
// would otherwise silently key into the DDB lock and a replica
// mismatch would be hard to spot.
//
// Shape validation for env overrides lives in `invalidHotStandbyValues`
// (boot-requirements.js): this helper trusts env values verbatim,
// the boot-time validator catches malformed IPv4 / template-literal
// pastes via a single source of truth.
//
// `addr.family === 'IPv4'` matches Node 22's `os.networkInterfaces()`
// string-form contract. Node 18.0.0 briefly returned numeric `4`/`6`
// before that was reverted; we accept both shapes so a future Node
// major regressing back to numeric doesn't return null on every
// Fargate boot (which would surface as a misleading "no IPv4 found"
// diagnostic at 3am).
function deriveInstanceId() {
  // `|| null` normalizes the rare empty-hostname case (chroot or
  // misconfigured init namespace) for symmetry with deriveInstanceIp.
  // missingHotStandbyKeys catches both null and '' via its falsy
  // check, so behavior is unchanged — the symmetry is for callers
  // reading config.INSTANCE_ID and reasoning about its possible shapes.
  return process.env.INSTANCE_ID?.trim() || os.hostname() || null;
}

function isIPv4(addr) {
  // `!addr.internal` rejects loopback (127.0.0.0/8) but NOT link-local
  // (169.254.0.0/16) — node's `internal` flag only flips for loopback
  // interfaces. Under Fargate platform 1.4+, eth0 has 169.254.172.2
  // (the task metadata endpoint) bound alongside the real ENI IP, and
  // a naive eth0-first walk picks the link-local entry. Writing that
  // to the peer-heartbeat row breaks push-handoff — the standby
  // POSTs to a link-local address that isn't routable peer-to-peer.
  // Filter explicitly so the real awsvpc-assigned private IP wins.
  return (addr.family === 'IPv4' || addr.family === 4)
    && !addr.internal
    && !addr.address.startsWith('169.254.');
}

function deriveInstanceIp() {
  const envOverride = process.env.INSTANCE_IP?.trim();
  if (envOverride) return envOverride;
  const ifaces = os.networkInterfaces();
  // First pass: eth0 (the awsvpc ENI's stable name) gets priority —
  // under Fargate this returns the real ENI private IP once isIPv4
  // has filtered out the link-local task-metadata address.
  for (const addr of ifaces.eth0 || []) {
    if (isIPv4(addr)) return addr.address;
  }
  // Fallback for local/dev (macOS `en0`, stripped containers without
  // `eth0`, etc.). Iteration order is whatever `os.networkInterfaces()`
  // returns — best-effort only. The eth0 entries get re-walked here
  // but yield nothing (the first pass already rejected every candidate),
  // so a separate skip isn't worth the noise.
  for (const addrs of Object.values(ifaces)) {
    for (const addr of addrs || []) {
      if (isIPv4(addr)) return addr.address;
    }
  }
  return null;
}

function normalizeBaseUrl(raw) {
  // Trim BEFORE applying the default: `(raw || default).trim()` turns a
  // whitespace-only env var into '', breaking the "BASE_URL is always
  // truthy" invariant that boot-requirements.js relies on for its
  // diagnostics.
  const value = (raw ?? '').trim() || 'http://localhost:3000';
  try {
    const url = new URL(value);
    if (!url.username && !url.password && url.pathname === '/' && !url.search && !url.hash) {
      return `${url.protocol}//${url.host}`;
    }
  } catch {
    // Leave malformed values untouched so boot diagnostics quote what was set.
  }
  return value;
}

// Safe int parser: handles NaN and falsy-zero correctly.
//
// Options:
//   minPositive: reject values <= 0 (common case for cooldowns + caps —
//     an env of "0" would otherwise silently disable a cooldown).
//   strictInteger: reject non-integer or trailing-garbage values like
//     "100abc". Use Number() + Number.isInteger() instead of parseInt's
//     lenient parse. Pair with minPositive for "must be a positive
//     integer" semantics. Required when the value's range is bounded
//     and a typo would silently truncate to a different valid value.
//   min, max: inclusive range. Out-of-range values warn + fall back
//     to the default (NOT clamp — clamping would silently mask a typo
//     past the boundary). When both are set, the warn quotes the
//     range so an operator can fix the env without diffing the source.
//
// Returns defaultVal on any rejection, with a console.warn for every
// rejected path (visible at boot regardless of LOG_LEVEL or logger
// transport state — config stays on console so boot warnings never depend on logger setup).
function intEnv(key, defaultVal, opts = {}) {
  const { minPositive = false, strictInteger = false, min, max } = opts;
  const raw = process.env[key];
  if (raw === undefined || raw === '') return defaultVal;
  let v;
  if (strictInteger) {
    v = Number(raw);
    if (!Number.isInteger(v)) {
      console.warn(`[config] ${key}=${JSON.stringify(raw)} rejected (must be an integer); using default ${defaultVal}`);
      return defaultVal;
    }
  } else {
    v = parseInt(raw, 10);
    if (isNaN(v)) return defaultVal;
  }
  if (minPositive && v <= 0) {
    console.warn(`[config] ${key}=${v} rejected (must be > 0); using default ${defaultVal}`);
    return defaultVal;
  }
  if ((min !== undefined && v < min) || (max !== undefined && v > max)) {
    const rangeLabel = min !== undefined && max !== undefined
      ? `[${min}, ${max}]`
      : min !== undefined ? `>= ${min}` : `<= ${max}`;
    console.warn(`[config] ${key}=${v} out of range ${rangeLabel}; using default ${defaultVal}`);
    return defaultVal;
  }
  return v;
}

const DISCORD_SNOWFLAKE_RE = /^\d{17,20}$/;

function isDiscordSnowflake(value) {
  return typeof value === 'string' && DISCORD_SNOWFLAKE_RE.test(value);
}

// Normalize GUILD_ID: accept only a valid Discord snowflake (17–20 digits).
// Any other value — including an unset env, the literal string "PLACEHOLDER"
// that SSM-seeded params carry, or a whitespace-only value — normalizes to
// null so every downstream truthy check (`if (config.GUILD_ID)`) correctly
// treats the bot as multi-tenant. Prevents a malformed SSM value from
// silently registering commands to a nonexistent guild.
// TODO(upstream-contract): infra qurl-bot-discord/terraform/variables.tf
// accepts "" for multi-tenant mode. Keep its silent unset path here (no
// warning) and coordinate policy changes. Runtime trims defensively;
// Terraform rejects whitespace-only input.
const rawGuildId = process.env.GUILD_ID;
let normalizedGuildId = null;
if (rawGuildId) {
  const trimmed = rawGuildId.trim();
  if (isDiscordSnowflake(trimmed)) {
    normalizedGuildId = trimmed;
  } else {
    // Use console directly so this boot warning never depends on logger setup.
    console.warn(`[config] GUILD_ID=${JSON.stringify(rawGuildId)} is not a valid Discord snowflake (17-20 digits); starting in multi-tenant mode. To run in single-guild mode, set GUILD_ID to a real guild ID.`);
  }
}

// TODO(upstream-contract): The infra runtime forwards the old guild during
// a scope change; track this bounded cleanup contract in public issues #84/#94.
const previousCommandScope = process.env.PREVIOUS_COMMAND_SCOPE?.trim() || null;
if (previousCommandScope && previousCommandScope !== 'global' && !isDiscordSnowflake(previousCommandScope)) {
  throw new Error('PREVIOUS_COMMAND_SCOPE must be global or a Discord snowflake when set');
}

// Multi-tenant mode: derived once here, consumed everywhere else. When
// true, the bot treats itself as a public multi-server app (commands
// register globally). When false, the bot runs in single-guild mode
// targeting normalizedGuildId, registering commands scoped to that guild
// so they propagate instantly instead of waiting out Discord's global
// command cache.
//
// Keeping this derived in config.js (single source of truth) means every
// downstream check is `if (config.isMultiTenant)` — semantic name at
// every callsite.
//
// Both modes run the same command surface (/qurl) and the same routes.
// Per-guild qURL configuration flows through /qurl-admin setup in either mode;
// the only behavioral difference is command registration scope.
const isMultiTenant = !normalizedGuildId;

// AUTH0_DOMAIN must be a bare hostname — the codebase composes it as
// `https://${AUTH0_DOMAIN}/...` for the JWKS endpoint, /authorize, and
// /oauth/token. Round-9 #2: typo'd values like 'https://layerv.auth0.com'
// or a placeholder string would silently flip isQurlOAuthConfigured on,
// then break under load with a confusing URL parse error. Reject at
// config-load time so the bot fails to enable OAuth (legacy fallback
// path activates) instead of crashing mid-flow.
function isValidAuth0DomainShape(d) {
  if (typeof d !== 'string' || !d) return false;
  // DNS-shape cap: RFC 1035 maxes at 253 chars total. Auth0 domains in
  // practice are short (e.g., layerv.us.auth0.com), but an explicit
  // cap is clearer than relying on a regex bound.
  if (d.length > 253) return false;
  // Reject any scheme prefix or path — domain only.
  if (/[:/?#]/.test(d)) return false;
  // Bare hostname, letters/digits/dots/dashes, must contain at least
  // one dot (rejects "placeholder" / "localhost" while permitting
  // custom Auth0 domains like auth.layerv.ai). Case-insensitive on
  // input — Auth0 domains are canonically lowercase but we don't
  // reject mixed case.
  return /^[a-z0-9][a-z0-9.-]+\.[a-z]{2,}$/i.test(d);
}

function parseAuth0EmailConnection(raw) {
  const value = (raw || '').trim();
  if (!value) return { value: '', state: 'unset' };
  if (isInfraSeedSentinel(value)) {
    // Infra seeds optional SSM values before their consumers are enabled.
    // Treat that rollout state exactly like unset so adding the task-env
    // plumbing cannot take customer install offline between deploys.
    console.warn('[config] AUTH0_EMAIL_CONNECTION matches the reserved SSM placeholder; treating the connection pin as unset.');
    return { value: '', state: 'unset' };
  }
  let rejectionReason = null;
  if (value.length > 128) {
    rejectionReason = `received ${value.length} trimmed characters, which exceeds the 128-character limit`;
  } else if (!/^[A-Za-z0-9]([A-Za-z0-9_-]*[A-Za-z0-9])?$/.test(value)) {
    rejectionReason = 'contains characters outside the required [A-Za-z0-9_-] shape or does not begin and end with a letter or digit';
  }
  if (rejectionReason) {
    // Keep the rest of the bot available while failing only OAuth setup
    // closed. A malformed optional setting must not weaken account selection,
    // but it also must not take down /qurl send, webhooks, or the gateway.
    console.warn(`[config] AUTH0_EMAIL_CONNECTION rejected (${rejectionReason}); blocking every /qurl-admin setup entry path (including legacy modal paste) while qURL OAuth is configured, until corrected; other bot operations remain available.`);
    return { value: '', state: 'rejected' };
  }
  return { value, state: 'pinned' };
}

const rawAuth0EmailConnection = process.env.AUTH0_EMAIL_CONNECTION;
const {
  value: auth0EmailConnection,
  state: auth0EmailConnectionState,
} = parseAuth0EmailConnection(rawAuth0EmailConnection);

// True when all four required Auth0 env vars are present and AUTH0_DOMAIN is
// a well-shaped hostname. Keep this independent from the optional connection
// pin: production boot checks still need to validate BASE_URL, encryption,
// and state signing when the pin itself is malformed.
const isQurlOAuthConfigured = Boolean(
  isValidAuth0DomainShape(process.env.AUTH0_DOMAIN)
  && process.env.AUTH0_CLIENT_ID
  && process.env.AUTH0_CLIENT_SECRET
  && process.env.AUTH0_AUDIENCE,
);
// Optional endpoint-owned contract, matching Slack's startup drift guard.
const expectedAuth0Audience = (process.env.AUTH0_EXPECTED_AUDIENCE || '').trim();
if (isQurlOAuthConfigured && expectedAuth0Audience && process.env.AUTH0_AUDIENCE !== expectedAuth0Audience) {
  throw new Error('AUTH0_AUDIENCE must exactly match AUTH0_EXPECTED_AUDIENCE for this qURL endpoint');
}
// A rejected pin blocks setup only while OAuth is configured, where it could
// otherwise send an unpinned authorize redirect. Without AUTH0_* no redirect
// is ever built, so the legacy paste path stays available.
const isAuth0EmailConnectionRejected = auth0EmailConnectionState === 'rejected'
  && isQurlOAuthConfigured;
// The user-facing setup routes require both the core Auth0 configuration and
// an accepted optional connection policy. A rejected policy blocks setup
// without suppressing independent boot diagnostics or normal bot operation.
const isQurlSetupAvailable = isQurlOAuthConfigured
  && !isAuth0EmailConnectionRejected;

const normalizedBaseUrl = normalizeBaseUrl(process.env.BASE_URL);

function canRetainSecureInstallCookie(baseUrl) {
  try {
    const parsed = new URL(baseUrl);
    if (parsed.protocol === 'https:') return true;
    // Browsers treat localhost and the canonical loopback literals (127.0.0.1,
    // [::1]; the rest of 127/8 stays rejected) as trustworthy development
    // origins even over
    // HTTP. Keep the documented local smoke-test path while rejecting staging
    // and preview HTTP origins that silently discard the __Host- cookie.
    // No trailing-dot normalization: browsers treat `localhost.` as an ordinary
    // domain and would drop the Secure cookie.
    const hostname = parsed.hostname.toLowerCase();
    return parsed.protocol === 'http:'
      && (hostname === 'localhost' || hostname.endsWith('.localhost')
        || hostname === '127.0.0.1' || hostname === '[::1]');
  } catch {
    return false;
  }
}

// True when the Stage-2 "Add to Discord, select server" install flow can
// run end-to-end: needs the bot's Discord OAuth2 client secret (separate
// from the bot token used for normal operations) on top of qURL OAuth.
// The /oauth/discord/install and /callback routes gate on this; both return
// a generic 503 page when false, so the first-party customer flow cannot
// begin until every required Auth0 and Discord credential is configured.
const discordClientId = process.env.DISCORD_CLIENT_ID;
const discordClientSecret = process.env.DISCORD_CLIENT_SECRET;
const normalizedDiscordClientId = discordClientId?.trim();
const normalizedDiscordClientSecret = discordClientSecret?.trim();
// shortcut: old callbacks cannot read hashes, remove after fleet-wide hashed minting for 30 minutes.
const installHashedState = (process.env.DISCORD_INSTALL_HASHED_STATE || 'false').trim();

let discordInstallNotConfiguredReason = null;
// Validate the rollout setting, then core config before optional pins.
if (!['true', 'false'].includes(installHashedState)) {
  console.warn('[config] DISCORD_INSTALL_HASHED_STATE must be true or false; customer install disabled, other bot operations remain available.');
  discordInstallNotConfiguredReason = 'DISCORD_INSTALL_HASHED_STATE must be true or false';
} else if (!isQurlOAuthConfigured) {
  discordInstallNotConfiguredReason = 'AUTH0_* unset';
} else if (isAuth0EmailConnectionRejected) {
  discordInstallNotConfiguredReason = 'AUTH0_EMAIL_CONNECTION rejected';
} else if (!normalizedDiscordClientId) {
  discordInstallNotConfiguredReason = 'DISCORD_CLIENT_ID unset';
} else if (isInfraSeedSentinel(normalizedDiscordClientId)) {
  discordInstallNotConfiguredReason = 'DISCORD_CLIENT_ID is the SSM placeholder';
} else if (!isDiscordSnowflake(normalizedDiscordClientId)) {
  discordInstallNotConfiguredReason = 'DISCORD_CLIENT_ID is not a valid Discord snowflake';
} else if (!normalizedDiscordClientSecret) {
  discordInstallNotConfiguredReason = 'DISCORD_CLIENT_SECRET unset';
} else if (isInfraSeedSentinel(normalizedDiscordClientSecret)) {
  discordInstallNotConfiguredReason = 'DISCORD_CLIENT_SECRET is the SSM placeholder';
} else if (!canRetainSecureInstallCookie(normalizedBaseUrl)) {
  discordInstallNotConfiguredReason = 'BASE_URL cannot retain the Secure install cookie';
}
const isDiscordInstallConfigured = discordInstallNotConfiguredReason === null;

// Shard identifier for the shard-aware composite flow_id
// (`<shard_id>#<guild_id>#<channel_id>#<user_id>`, see src/flow-id.js).
// Single-shard today, so the default is `'0:1'` (shard 0 of 1) per the
// zero-downtime design doc. When sharding lands, the runtime will set
// SHARD_ID per process to `'k:n'` (e.g. `'3:8'` for shard 3 of 8); the
// schema is already shard-aware so no migration is needed. Single
// export point so a future grep-and-replace doesn't miss a callsite.
const SHARD_ID = process.env.SHARD_ID || '0:1';

// One-shot getter for the GATEWAY_HANDOFF_HMAC secret. The raw value
// is captured into a module-private binding at require time, then
// surfaced exactly once via takeGatewayHandoffHmac() which nulls the
// binding before returning.
//
// Defense in depth against heap-dump key exposure: even if a future
// caller adds telemetry that captures the config object wholesale,
// or a debugger attaches mid-process, the secret string is no longer
// reachable through any module-level reference once startHotStandby
// has consumed it. The live HMAC instance created by createGatewayHmac
// still holds the parsed bytes (necessary for sign/verify) — that's
// the only retained reference.
//
// Why a private binding rather than a config-object property: the
// `config` object is exported and any module can capture it at
// require time. A `delete config.GATEWAY_HANDOFF_HMAC` after the
// secret is consumed does NOT remove already-captured references.
// A private binding inside this module is unreachable to anything
// except this getter.
let _gatewayHandoffHmacRaw = process.env.GATEWAY_HANDOFF_HMAC;
function takeGatewayHandoffHmac() {
  const value = _gatewayHandoffHmacRaw;
  _gatewayHandoffHmacRaw = undefined;
  return value;
}

// /qurl send + /qurl detect cooldowns. Resolved here (not inline in the
// export literal) so QURL_DETECT_COOLDOWN_MS can DEFAULT to the resolved
// send value — i.e. unset detect knob == current behavior (no decoupling
// surprise), but an operator can tune the deanonymization-oracle throttle
// independently of send cadence. See setDetectCooldown in commands.js.
const sendCooldownMs = intEnv('QURL_SEND_COOLDOWN_MS', 30000, { minPositive: true });
const detectCooldownMs = intEnv('QURL_DETECT_COOLDOWN_MS', sendCooldownMs, { minPositive: true });

// Deployment-owned non-production detect targets. The API-host and tunnel-suffix
// lists are independent: an unknown API origin never gains these suffixes.
// Defaults retain local API fixtures and the production tunnel suffix only.
// Split comma-separated values, trim, lowercase, and drop empty entries.
const detectExtraNonProdEndpointHosts = (process.env.DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS || '')
  .split(',').map(s => s.trim().toLowerCase()).filter(Boolean);
const detectExtraNonProdHostSuffixes = (process.env.DETECT_EXTRA_NON_PROD_HOST_SUFFIXES || '')
  .split(',').map(s => s.trim().toLowerCase()).filter(Boolean);
// Fail fast (same posture as the DDB_TEST_ENDPOINT guard above): because the
// detect host pin uses `host.endsWith(suffix)`, an entry missing the leading
// '.' could admit a look-alike such as `eviltunnel.example`. Reject at config
// load instead of widening the non-prod namespace on an operator typo.
for (const suffix of detectExtraNonProdHostSuffixes) {
  if (!suffix.startsWith('.')) {
    throw new Error(`DETECT_EXTRA_NON_PROD_HOST_SUFFIXES entry '${suffix}' must start with '.' (e.g. '.tunnel.example.internal') — fix the env var before booting.`);
  }
}

// Configuration from environment variables
module.exports = {
  // Discord
  DISCORD_TOKEN: process.env.DISCORD_TOKEN,
  // Invalid values normalize to null so the optional customer-install route
  // cannot build an OAuth URL for a placeholder/non-snowflake application ID.
  // Normal command registration gets its app ID from Discord's READY payload.
  DISCORD_CLIENT_ID: isDiscordSnowflake(normalizedDiscordClientId)
    ? normalizedDiscordClientId
    : null,
  // Required for the Stage-2 "Add to Discord, select server" install
  // callback (src/routes/discord-install.js). Not used by normal bot
  // operations — only by the OAuth2 token exchange when an admin
  // installs the bot via the install link. Omit it to disable the customer
  // install flow: both /oauth/discord/install and its callback return a
  // documented 503 until an operator sets the secret. The seed sentinel maps
  // to null so no caller can use it; unset/empty stay falsy as read.
  DISCORD_CLIENT_SECRET: isInfraSeedSentinel(normalizedDiscordClientSecret)
    ? null
    : normalizedDiscordClientSecret,
  DISCORD_INSTALL_HASHED_STATE: installHashedState === 'true',
  GUILD_ID: normalizedGuildId,
  PREVIOUS_COMMAND_SCOPE: previousCommandScope,
  isMultiTenant,
  isQurlOAuthConfigured,
  isQurlSetupAvailable,
  canRetainSecureOAuthCookies: canRetainSecureInstallCookie(normalizedBaseUrl),
  isDiscordInstallConfigured,
  discordInstallNotConfiguredReason,

  // Legacy shared HMAC secret for OAuth state tokens. Retained as the
  // fallback below QURL_OAUTH_STATE_SECRET so a deploy that predates
  // the flow-dedicated secret keeps minting valid state through the
  // rotation window. Resolution precedence + the 32-char minimum live
  // in src/utils/oauth-state.js (createStateSigner);
  // boot-requirements.js's invalidStateSecretValues enforces the floor
  // (when set) and presence (when qURL OAuth is configured) at
  // every non-test boot.
  OAUTH_STATE_SECRET: process.env.OAUTH_STATE_SECRET,

  // qURL webhook receiver HMAC. Written to SSM by the webhook-registrar
  // Lambda (apps/discord/lambda/webhook-registrar/) on each deploy
  // invocation, then injected into the bot's task env. The bot reads
  // it here without changing the signing key bytes — Lambda is the sole
  // writer. A whitespace-only value reads as unset.
  QURL_WEBHOOK_SECRET: process.env.QURL_WEBHOOK_SECRET?.trim() === ''
    ? '' : process.env.QURL_WEBHOOK_SECRET,
  // Explicit opt-out for deployments with no Lambda-managed default
  // subscription. Without this flag, a missing shared secret makes guild
  // webhook linking fail closed instead of silently taking the rotation path.
  QURL_WEBHOOK_PURE_BYOK: process.env.QURL_WEBHOOK_PURE_BYOK === 'true',
  // Bound setup response latency without canceling background subscription work.
  QURL_WEBHOOK_SETUP_WAIT_MS: intEnv('QURL_WEBHOOK_SETUP_WAIT_MS', 3000, { strictInteger: true, min: 1, max: 5000 }),

  // qURL OAuth (Auth0) — for /qurl-admin setup admin consent flow.
  // When unset, /qurl-admin setup falls back to the legacy modal-paste path so the
  // bot stays usable until Justin registers the Auth0 application + drops
  // these into prod SSM. See project_qurl_bot_onboarding_model.md memory for
  // the OAuth-app shape (Regular Web Application, callback URL = BASE_URL +
  // /oauth/qurl/callback, scopes qurl:write + qurl:read).
  AUTH0_DOMAIN: process.env.AUTH0_DOMAIN,
  AUTH0_CLIENT_ID: process.env.AUTH0_CLIENT_ID,
  AUTH0_CLIENT_SECRET: process.env.AUTH0_CLIENT_SECRET,
  AUTH0_AUDIENCE: process.env.AUTH0_AUDIENCE,
  // Optional Auth0 connection pinned on every Discord setup authorize
  // redirect. Validated at config load; unlike Slack, empty or unset means no
  // pin (#1365). The shared env-var name is an operator-facing cross-service
  // contract, not permission to share one task env bundle: Discord and Slack
  // deliberately read independently provisioned values during the staged
  // rollout because Discord cannot pin until its Auth0 app enables email.
  AUTH0_EMAIL_CONNECTION: auth0EmailConnection,
  // Parser-owned state keeps logs and route policy aligned without
  // reconstructing whether an empty normalized value was unset or rejected.
  auth0EmailConnectionState,
  // Preserve the difference between intentionally unset and rejected input so
  // structured boot telemetry cannot misreport a fail-open pin as "unset".
  isAuth0EmailConnectionRejected,

  // Flow-dedicated HMAC secret for the qURL OAuth state token
  // (utils/qurl-oauth-state.js) — the preferred key, so ops can rotate
  // the signer on its own schedule (#184). Falls back to
  // OAUTH_STATE_SECRET (legacy shared secret); precedence + the 32-char
  // minimum live in src/utils/oauth-state.js (createStateSigner).
  QURL_OAUTH_STATE_SECRET: process.env.QURL_OAUTH_STATE_SECRET,

  // Server
  PORT: intEnv('PORT', 3000),
  BASE_URL: normalizedBaseUrl,

  // Rate limiting
  // 0 or a negative window would silently disable every OAuth rate limit.
  RATE_LIMIT_WINDOW_MS: intEnv('RATE_LIMIT_WINDOW_MS', 60000, { // 1 minute
    minPositive: true, strictInteger: true,
  }),
  // 0 or a negative value would 429 every OAuth callback.
  // The max keeps worst-case limiter memory (20k IPs x both ceilings) bounded.
  RATE_LIMIT_MAX_REQUESTS: intEnv('RATE_LIMIT_MAX_REQUESTS', 30, {
    minPositive: true, strictInteger: true, max: 1000,
  }),
  // The public /oauth/discord/install page is a pure redirect that many
  // unrelated admins can reach from one NAT egress, so it gets its own ceiling.
  // Completion is still bounded by RATE_LIMIT_MAX_REQUESTS: each finished
  // install spends two callback-bucket slots (/oauth/discord/callback, then
  // /oauth/qurl/callback), so the default end-to-end ceiling is 15 installs
  // per IP per window. Raise RATE_LIMIT_MAX_REQUESTS if a shared egress needs more.
  // 0 or a negative value would 429 every /install request as "heavy load".
  RATE_LIMIT_INSTALL_MAX_REQUESTS: intEnv('RATE_LIMIT_INSTALL_MAX_REQUESTS', 120, {
    minPositive: true, strictInteger: true, max: 1000,
  }),

  MINT_FAILURE_CANARY_ENABLED: process.env.MINT_FAILURE_CANARY_ENABLED === 'true',

  // qURL. In production we fall back to the real endpoints; in dev we fall
  // back to localhost so a missing .env file doesn't silently hit prod APIs.
  //
  // QURL_ENDPOINT can't be missing — the
  // ternary below always yields a value. QURL_API_KEY supplies detect and the
  // global fallback for /qurl send + /qurl map; every deployment shape
  // configures a per-guild key through /qurl-admin setup, so it is
  // absent from prodRequired(). The separate production webhook gate requires
  // QURL_API_KEY when QURL_WEBHOOK_SECRET is set, for default-owner discovery.
  QURL_API_KEY: process.env.QURL_API_KEY,
  QURL_ENDPOINT: process.env.QURL_ENDPOINT
    || (process.env.NODE_ENV === 'production' ? 'https://api.layerv.ai' : 'http://localhost:8080'),

  // Slug of the qURL reverse-tunnel resource that fronts the watermark-detect
  // endpoint (#1101). connector.js's resolveDetectTarget() resolves this slug to
  // a resource_id (`GET /resources?slug=…`), then self-mints a FRESH ephemeral
  // qURL on it (`POST /resources/{id}/qurls`) and resolves that — the NHP knock
  // for the bot's current IP — immediately before each /api/detect POST. No
  // pre-seeded access token: the bot mints per call with its own QURL_API_KEY.
  // A plain NON-secret env (e.g. `detect-sandbox` / `detect-prod`), read
  // trimmed; no default. When unset, /qurl detect surfaces a clear
  // configured-error (resolveDetectTarget throws) rather than silently failing.
  // Set at detect activation, the same gated step that flips DETECT_COMMAND_ENABLED.
  DETECT_TUNNEL_SLUG: process.env.DETECT_TUNNEL_SLUG?.trim(),

  // Env-extendable additions to connector.js's non-prod detect-tunnel
  // allowlist — see the parsing + fail-fast validation above. Empty
  // arrays when unset (no behavior change from today).
  DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS: detectExtraNonProdEndpointHosts,
  DETECT_EXTRA_NON_PROD_HOST_SUFFIXES: detectExtraNonProdHostSuffixes,

  // qurl-s3-connector
  CONNECTOR_URL: process.env.CONNECTOR_URL
    || (process.env.NODE_ENV === 'production' ? 'https://get.qurl.link:9808' : 'http://localhost:9808'),

  // Google Maps (location autocomplete)
  GOOGLE_MAPS_API_KEY: process.env.GOOGLE_MAPS_API_KEY,

  // /qurl map feature toggle. Default OFF — the bot ships without
  // /qurl map registered as a slash subcommand. Operator opts in per
  // deploy by setting MAP_COMMAND_ENABLED=true on the task definition
  // (terraform var `map_command_enabled` plumbs this through). Must
  // be the literal string "true"; any other value (unset, empty,
  // "TRUE", "1", "yes") keeps the feature off, so an env-var typo
  // can't silently re-enable a command that requires a working
  // GOOGLE_MAPS_API_KEY in SSM. See the slash-command builder IIFE
  // in commands.js for the full set of MAP_COMMAND_ENABLED gates.
  //
  // Snapshot semantics: this value is read ONCE at module load and
  // baked into the slash registration (commands.js IIFE),
  // SETUP_SUCCESS_MSG, and the OAuth success/DM copy.
  // Flipping MAP_COMMAND_ENABLED at runtime is a no-op until the task
  // restarts; the deploy model handles this
  // (ECS rolls fresh tasks on every task-def revision).
  MAP_COMMAND_ENABLED: process.env.MAP_COMMAND_ENABLED === 'true',

  // DETECT_COMMAND_ENABLED gates /qurl detect (#1101) exactly as
  // MAP_COMMAND_ENABLED gates /qurl map: default OFF, same snapshot/restart
  // semantics. The connector /api/detect backend 503/404s until the watermark
  // stack is ACTIVATED (a separate gated step AFTER the connector deploys), so
  // detect stays DARK until an operator flips this at activation — no
  // visible-but-failing command in the interim.
  DETECT_COMMAND_ENABLED: process.env.DETECT_COMMAND_ENABLED === 'true',

  // qURL send limits (/qurl send + /qurl map) — both must be > 0. A
  // cooldown of 0 would silently disable the rate limit; a recipients
  // cap of 0 would reject every send.
  //
  // 20,000 default chosen to accommodate the voice-everyone path against
  // stage channels (Discord's largest gathering surface). Heads-up for
  // operators reading the release notes: the same cap bounds EVERY
  // recipient-resolution path — `<@user>` list expansion, `<@&role>`
  // expansion, `<#voice>` expansion, the UserSelectMenu picker, AND
  // `@everyone` (gated on MENTION_EVERYONE). The 50 → 20,000 jump
  // therefore re-shapes the `@everyone` blast radius by 400× for any
  // member granted MENTION_EVERYONE in a guild that takes the new
  // default. Guilds that intentionally constrained the prior 50-recipient
  // ceiling for non-voice surfaces should set `QURL_SEND_MAX_RECIPIENTS`
  // to the desired bound in their env; the voice-everyone path will then
  // partial-resolve up to that bound rather than refusing.
  // Operational implications a max-size send carries:
  //   - up to ceil(20000/MINT_BATCH_SIZE) = 2000 mint requests to
  //     qurl-service per send (`mintLinksInBatches`).
  //   - Large DM fan-outs can outlast the ephemeral status edit window.
  //     The sender's view monitor stays capped at 14 minutes (#465),
  //     independently of the recipient cap; stored view tracking continues.
  // Per-guild operators can dial this down via the env override if
  // their qurl-service plan or DM-throughput posture demands it.
  QURL_SEND_MAX_RECIPIENTS: intEnv('QURL_SEND_MAX_RECIPIENTS', 20000, { minPositive: true }),
  QURL_SEND_COOLDOWN_MS: sendCooldownMs,
  // Throttle for /qurl detect (the deanonymization oracle). Defaults to the
  // send cooldown so behavior is unchanged unless an operator sets
  // QURL_DETECT_COOLDOWN_MS explicitly — decoupled so a future send-cadence
  // change can't silently re-tune the oracle. See setDetectCooldown.
  QURL_DETECT_COOLDOWN_MS: detectCooldownMs,
  // Leading-edge debounce for the sub-second view-counter fast-path
  // (qurl-webhook.js editSenderCounterInBackground). On a high-fan-out
  // send (cap QURL_SEND_MAX_RECIPIENTS, default 20000) every recipient's
  // first view fires a qurl.accessed webhook; un-coalesced, each would
  // PATCH the sender confirmation, storming Discord's per-message edit
  // budget (429s). This bounds fast-path edits per send to ~1 per window
  // per replica; distinct first-view aggregate writes are sharded in
  // qurl_views so they do not funnel through one send row. Default to the
  // largest sub-second window (900ms); larger env overrides are rejected
  // back to that default rather than clamped.
  QURL_VIEW_COUNTER_COALESCE_MS: intEnv('QURL_VIEW_COUNTER_COALESCE_MS', 900, { minPositive: true, max: 900 }),

  SHARD_ID,

  // Event-shipper (zero-downtime design, Pillar 1). When true, the
  // gateway tier forwards every Discord dispatch to SQS instead of
  // running handlers in-process, and the worker tier (PROCESS_ROLE=http
  // or combined) polls SQS and routes events through the same
  // handleCommand / handleFlowInteraction path. When false, the bot
  // runs the legacy in-process shape — gateway role both receives WS
  // dispatches AND runs handlers; worker role is dormant on the queue.
  //
  // Must be the literal string "true", so an env-var typo (TRUE/1/yes/
  // etc.) can't silently flip a production deploy into the new dispatch
  // path.
  //
  // Rollback cliff: this flag is valid only through PR 10 (gateway
  // strip-down). The follow-up that removes the in-process fallback
  // also removes this flag; after that, rollback is a `git revert` +
  // emergency redeploy. See `apps/discord/docs/zero-downtime-design.md`
  // → "Rollback cliff: ENABLE_EVENT_SHIPPER".
  ENABLE_EVENT_SHIPPER: process.env.ENABLE_EVENT_SHIPPER === 'true',
  // Enable only with durable removal handling and the approved installation migration.
  ENABLE_CREDENTIAL_LIFECYCLE: process.env.ENABLE_CREDENTIAL_LIFECYCLE === 'true',
  ENABLE_CREDENTIAL_CLEANUP_WORKER: process.env.ENABLE_CREDENTIAL_CLEANUP_WORKER === 'true',
  CREDENTIAL_CLEANUP_SCOPE: (process.env.CREDENTIAL_CLEANUP_SCOPE ?? '').trim(),
  // Enable only after the short-lived probe table and alarm exist (#1383).
  ENABLE_DISPATCH_PROBE: process.env.ENABLE_DISPATCH_PROBE === 'true',

  // Gateway RESUME (zero-downtime design, Pillar 2). When true and
  // PROCESS_ROLE=gateway, the gateway tier replaces the discord.js
  // `Client` with `@discordjs/ws` `WebSocketManager` and persists
  // session state (session_id / resume_url / sequence) to the
  // `${DDB_TABLE_PREFIX}gateway-session` DDB table. On a process
  // restart the new gateway boots, reads the persisted session, and
  // Discord's `RESUME` (op 6) replays buffered events from the last
  // sequence — eliminating the ~10 s IDENTIFY cold-start that the
  // legacy single-process deploy carried on every restart.
  //
  // Requires `ENABLE_EVENT_SHIPPER=true` because the @discordjs/ws
  // shim doesn't run the in-process dispatcher; it forwards every
  // frame to SQS (same path Pillar 1 set up). `ENABLE_GATEWAY_RESUME=true`
  // with the shipper off is rejected at boot — the shim would have
  // nowhere to send dispatches. Combined mode is also rejected
  // because the legacy Client owns the WS in that shape.
  //
  // No-op when role is http/worker (those tiers don't open a WS).
  // Default off so a deploy without the flag set behaves identically
  // to the pre-Pillar-2 codebase — matches the ENABLE_EVENT_SHIPPER
  // rollout pattern.
  //
  // Literal-'true' string check (not truthy parsing) for the same
  // reason as ENABLE_EVENT_SHIPPER: a typo (TRUE/1/yes) must not
  // silently flip the gateway path.
  ENABLE_GATEWAY_RESUME: process.env.ENABLE_GATEWAY_RESUME === 'true',

  // Gateway hot-standby (zero-downtime design, Pillar 3). When true
  // and PROCESS_ROLE=gateway, the gateway tier runs two replicas
  // (active + standby) that elect a leader via the DDB lock table,
  // exchange heartbeats via the peer-heartbeat table, and push
  // ownership of the live WebSocket via an HMAC-authenticated control
  // channel on SIGTERM. Eliminates the IDENTIFY/RESUME gap on every
  // deploy — the incoming task `manager.connect()`s synchronously
  // inside the outgoing task's pushHandoff so the next dispatch
  // lands without a cold start. See `apps/discord/docs/zero-downtime-design.md`
  // → "Pillar 3: hot-standby + push handoff".
  //
  // Requires ENABLE_GATEWAY_RESUME=true AND PROCESS_ROLE=gateway —
  // the hot-standby control plane drives the gateway-ws-shim's
  // manager handle, so neither the legacy single-process shape nor
  // the http/worker tiers have a manager to hand off. Combined +
  // hot-standby is rejected for the same reason as combined + RESUME
  // (the legacy Client owns the WS). Boot-requirements rejects every
  // unsupported combo at startup.
  //
  // Default off so a deploy without the flag set behaves identically
  // to the pre-Pillar-3 codebase — single replica, single-process
  // gateway, no control channel listening. Literal-'true' check for
  // the same typo-rejection reason as ENABLE_EVENT_SHIPPER.
  ENABLE_GATEWAY_HOT_STANDBY: process.env.ENABLE_GATEWAY_HOT_STANDBY === 'true',

  // Per-replica identity. The leader coordinator writes this into the
  // DDB lock row as the holder; the control-channel server logs it on
  // every handoff; the peer-heartbeat row keys on it. Derived from
  // `os.hostname()` (Fargate sets this to a short alphanumeric per
  // task — distinct across replicas in the same service); env override
  // wins. Populated unconditionally at module-load (even when
  // hot-standby is off) — safe because every consumer in index.js
  // lives inside `startHotStandby()`, which only runs when the flag
  // is on. A non-null `config.INSTANCE_ID` is NOT a hot-standby
  // indicator on its own. LOAD-BEARING INVARIANT (full rationale
  // above `deriveInstanceId`): two replicas in the same ECS service
  // MUST see different values, or the DDB lock short-circuits.
  INSTANCE_ID: deriveInstanceId(),

  // The IPv4 address peers reach this replica on (`http://<ip>:<port>/control/yours`).
  // ECS awsvpc mode assigns a routable VPC IP per task on the task's
  // eth0 ENI; `os.networkInterfaces()` exposes it sync at boot. Used
  // by the peer-heartbeat row's `address_v4` field so the active
  // replica's pushHandoff client knows where to connect. Env override
  // wins; if no non-internal IPv4 exists, this is null and
  // invalidHotStandbyValues rejects boot.
  INSTANCE_IP: deriveInstanceIp(),

  // Bind/listen ports for the in-VPC control channel that receives
  // pushHandoff envelopes from the outgoing leader. The bind address
  // defaults to 0.0.0.0 (awsvpc-routable) rather than 127.0.0.1
  // because the peer reaches it via the task's VPC IP. The security
  // posture is HMAC-on-every-request (gateway-hmac) plus a security-
  // group rule that restricts the listening port to peer tasks in the
  // same service — see the infra repo's `qurl-bot-discord/terraform/control-channel.tf`.
  GATEWAY_CONTROL_PORT: intEnv('GATEWAY_CONTROL_PORT', 7800, {
    strictInteger: true,
    min: 1024,
    max: 65535,
  }),
  GATEWAY_CONTROL_BIND_ADDR: process.env.GATEWAY_CONTROL_BIND_ADDR || '0.0.0.0',

  // JSON-shaped HMAC secret for the control channel. NOT a direct
  // property — read once via the `takeGatewayHandoffHmac` helper
  // exported below. The boot-presence check
  // (`missingHotStandbyKeys`) reads from `_gatewayHandoffHmacRaw` via
  // a separate `hasGatewayHandoffHmac` flag exposed below so the
  // gate can fire before takeGatewayHandoffHmac is called.
  //
  // Surfaced this way (not as a property on the exported config
  // object) so a heap dump after secret consumption can't recover
  // the raw value through `config.GATEWAY_HANDOFF_HMAC`. See the
  // takeGatewayHandoffHmac definition near the top of this file
  // for the security rationale.
  //
  // Operator note: the boot-presence check below uses
  // `process.env.GATEWAY_HANDOFF_HMAC` directly (via the flag), so
  // an unset env var still surfaces the same "required key missing"
  // error message as before — no observable behavior change.
  hasGatewayHandoffHmac: Boolean(process.env.GATEWAY_HANDOFF_HMAC),

  // One normalized prefix feeds every DynamoDB table-name consumer.
  DDB_TABLE_PREFIX: (process.env.DDB_TABLE_PREFIX ?? '').trim(),

  // SQS Standard queue the gateway publishes to and the worker
  // consumes from (provisioned by infra repo PR B).
  // Required when ENABLE_EVENT_SHIPPER=true; validated at boot in
  // index.js so a misconfigured deploy fails closed instead of
  // silently no-op'ing the consumer or dropping every dispatch on
  // the producer side.
  QURL_BOT_EVENTS_QUEUE_URL: process.env.QURL_BOT_EVENTS_QUEUE_URL,

  // Backpressure cap for the event consumer's in-flight handler
  // tracker (see src/event-consumer.js module header). Read here
  // instead of in event-consumer.js so the value goes through the
  // single intEnv validation path — strictInteger rejects trailing
  // garbage like "100abc" the same way as the prior IIFE.
  QURL_BOT_MAX_INFLIGHT_HANDLERS: intEnv('QURL_BOT_MAX_INFLIGHT_HANDLERS', 100, {
    minPositive: true,
    strictInteger: true,
  }),

  // Graceful-shutdown drain deadline (ms). Consumed by both
  // event-consumer.js and event-publisher.js — see each module's
  // stop() comment for the contract. Range bound is the upper limit
  // of gracefulShutdown's 10s budget minus headroom for db.close()
  // + Discord teardown. Values outside [100, 8000] fall back to the
  // default with a warn — clamping would silently mask a typo past
  // the boundary.
  QURL_BOT_DRAIN_DEADLINE_MS: intEnv('QURL_BOT_DRAIN_DEADLINE_MS', 3000, {
    strictInteger: true,
    min: 100,
    max: 8000,
  }),

  // One-shot getter for the GATEWAY_HANDOFF_HMAC raw value (see the
  // takeGatewayHandoffHmac definition near the top of this file).
  // Exposed as a function, NOT a property — second call returns
  // undefined.
  takeGatewayHandoffHmac,
  isDiscordSnowflake,
};
