// Shared constants for the qURL Discord bot

// Embed colors (Discord uses hex integers)
const COLORS = {
  PRIMARY: 0x3498DB,      // Blue - general info
  SUCCESS: 0x2ECC71,      // Green - success states
  WARNING: 0xF39C12,      // Orange - warnings
  ERROR: 0xE74C3C,        // Red - errors
  PURPLE: 0x9B59B6,       // Purple - stats/contributions
  GOLD: 0xF1C40F,         // Gold - achievements/milestones
  GITHUB_GREEN: 0x238636, // GitHub green - issues/PRs
  GITHUB_PURPLE: 0x6e5494,// GitHub purple - commits
  QURL_BRAND: 0x00d4ff,   // Cyan - qURL delivery embeds
};

// qURL resource types
const RESOURCE_TYPES = {
  FILE: 'file',
  MAPS: 'maps',
};

// Trust signals surfaced on the per-recipient DM embed (sender provenance
// + "is this real?" verify path). DESTINATION_DOMAIN is the footer fallback
// for embeds without a minted link. Linked embeds
// derive their destination host from the link. The landing URL is the
// public brand page first-time recipients can hit to verify qURL is a
// real service before clicking Step Through.
//
// LANDING_URL is intentionally brand-canonical — it stays pinned to
// the layerv.ai/qurl page even when a tenant brands their minted-link
// host via `branded_domain`. The verify path is "is qURL itself
// real?", not "is this tenant real?"; routing through the canonical
// brand page is the correct trust signal regardless of which host
// served the link.
const TRUST = {
  LANDING_URL: 'https://layerv.ai/qurl/',
  DESTINATION_DOMAIN: 'qurl.link',
};

// DM delivery status values
const DM_STATUS = {
  SENT: 'sent',
  FAILED: 'failed',
  PENDING: 'pending',
};

// Role colors (for auto-creation)
const ROLE_COLORS = {
  CONTRIBUTOR: 0x3498DB,       // Blue
  ACTIVE_CONTRIBUTOR: 0x2ECC71, // Green
  CORE_CONTRIBUTOR: 0x9B59B6,   // Purple
  CHAMPION: 0xF1C40F,           // Gold
};

// Timeouts (in milliseconds)
const TIMEOUTS = {
  BUTTON_INTERACTION: 60000,  // 1 minute
  DEFER_REPLY: 3000,          // 3 seconds
  // TODO(upstream-contract): Discord tokens last 15m; collectors subtract age and close headroom.
  QURL_REVOKE_WINDOW: 900000, // /qurl revoke remains available after this token expires
};

// Limits
const LIMITS = {
  EMBED_DESCRIPTION: 4096,
  EMBED_FIELD_VALUE: 1024,
  RECENT_CONTRIBUTIONS: 3,
  LEADERBOARD_SIZE: 10,
  TOP_REPOS: 5,
  MAX_LABELS_DISPLAY: 5,
  RELEASE_NOTES_TRUNCATE: 500,
};

// DynamoDB TransactWriteItems hard action cap. Shared so the Add Recipients
// revoked-race cleanup and DDB guarded write use identical fit checks.
const DDB_TRANSACTION_MAX_ACTIONS = 100;

function ddbSendConfigGuardActionCount(sends = []) {
  return sends.length + new Set(sends.map(s => s.sendId)).size;
}

function ddbSendConfigGuardFitsTransaction(sends = []) {
  return ddbSendConfigGuardActionCount(sends) <= DDB_TRANSACTION_MAX_ACTIONS;
}

// Maximum attachment size the bot will accept. Shared between commands.js
// (user-facing validation) and connector.js (CDN download + streaming cap).
// Keep in sync with Discord's own 25MB attachment limit.
const MAX_FILE_SIZE = 25 * 1024 * 1024;

// Shared with the standalone load test, which cannot import commands.js without a store.
// Bound each connector mint request; this is not a per-resource quota.
const MINT_BATCH_SIZE = 10;
// TODO(upstream-contract): shared SDK/connector child-revoke request cap.
// Connector revoke chunks must never exceed this SDK cap.
const REVOKE_BATCH_MAX_IDS = 10;
// TODO(upstream-contract): Connector POST /api/revoke_links accepts 10 ids.
const REVOKE_CHILD_BATCH_SIZE = 10;
// Over-minted children beyond the requested count that mint-failure
// compensation still revokes (commands.js 2xx path and connector.js non-2xx
// partial path); further overflow ids are only logged for reconciliation.
const MAX_OVERFLOW_REVOKE_IDS = 20;

// Cap on concurrent link-status monitors. Each monitor fires setInterval
// up to 1 hour; a burst of sends could otherwise stack dozens of timers.
const MAX_CONCURRENT_MONITORS = 50;

// Discord's `GET /guilds/{id}/members` page cap (and the maximum value
// accepted by the `limit` query param).
const DISCORD_MEMBERS_PAGE_SIZE = 1000;
// Safety bound on the @everyone prewarm pagination loop. Exceeding
// Discord's per-guild ceiling (~1M) means an upstream bug is returning
// steady-state full pages without advancing the `after` cursor.
const PREWARM_MAX_PAGES = 1000;

// GitHub event actions we care about
const GITHUB_ACTIONS = {
  PR_MERGED: 'closed',  // with merged=true
  ISSUE_LABELED: 'labeled',
  ISSUE_OPENED: 'opened',
  RELEASE_PUBLISHED: 'published',
  STAR_CREATED: 'created',
};

// Good first issue label patterns
const GOOD_FIRST_ISSUE_PATTERNS = [
  'good first issue',
  'good-first-issue',
  'beginner',
  'help wanted',
];

// Stable structured-log event names that are queryable operational signals,
// but are not audit events or CloudWatch metrics. They ride on prefixed text
// log lines, so query them as substrings; JSON field filters do not apply.
const LOG_EVENTS = Object.freeze({
  QURL_OAUTH_AUTH0_CONNECTION_POLICY: 'qurl_oauth_auth0_connection_policy',
  QURL_WEBHOOK_OWNER_DISCOVERY_PAGE_BUDGET: 'qurl_webhook_owner_discovery_page_budget',
});

// Canonical event names emitted via logger.audit(). The CloudWatch metric
// filters at the infra repo's qurl-bot-discord/terraform/main.tf
// pattern-match these strings, so a typo at a call site silently disables
// the metric. Always import from here rather than passing literal strings.
// Adding a new metric event: add the constant here, the call site, AND the
// terraform filter (in the same merge train, since the filter is a no-op
// without the emission and vice versa). Query-only events live separately in
// QUERY_ONLY_AUDIT_EVENTS.
//
// Scope: this set covers events the qURL service cannot see — transport-
// layer (DM dispatch), bulk-revoke outcomes (per-link API calls happen
// at the service but the all-or-partial-success tally lives here), and
// upload-to-connector results. Mint counts (`mint_success` / `mint_failed`)
// are intentionally NOT here — they belong at the qURL service layer
// with an `agent` dimension fed by an X-QURL-Agent header so every
// integration (Discord, Slack, Teams, CLI, web/portal) gets them for
// free without each re-implementing emission. Tracked separately; see
// Justin's review comment on infra repo #309.
//
// SECRETS CONTRACT: callers SHOULD pass only non-sensitive meta values
// from a small, pre-vetted vocabulary: `send_id`, `kind`, `count`, `operation`,
// `expires_in`, `api_code`, `success`, `total`, `active_file_sends`,
// `max_concurrent`. logger.audit()
// defends in two layers if a caller still slips a secret-shaped key
// in (top-level OR nested):
//   1. The value is redacted to '[REDACTED]' in the emitted payload.
//   2. A CloudWatch-visible `console.error` line names the offending
//      keys without copying the caller event or values. Event metadata
//      remains in the structured audit record; cross-stream order is not guaranteed.
// Sibling keys are unaffected, so legitimate dimensions still flow.
// Detection uses an EXACT-MATCH set (AUDIT_SECRET_KEYS in logger.js),
// not the top-level logger's substring-based REDACT_SUBSTRINGS — that
// way `tokens_minted` / `token_count` / similar legitimate dimensions
// don't trigger false-positive redactions. The substring approach
// would have made the redaction unsafe; exact-match makes it safe.
// Event names must be primitive strings. The logger reserves invalid_audit_event
// and audit_serialization_failed for faults; query $.audit.event for these
// records. Neither fault record copies the original event or exception text.
const AUDIT_EVENTS = {
  // Query-only typed @everyone denials and actual cache expansions at parse time,
  // not dispatch receipts. Allowed empty/all-bot/cap-full attempts emit neither.
  // expanded_count is the capped total parsed candidate count, including mixed mentions.
  // Actor/guild/channel IDs are query context, never metric dimensions; no filter required.
  MASS_MENTION_ALLOWED: 'mass_mention_allowed',
  MASS_MENTION_DENIED: 'mass_mention_denied',
  // UPLOAD_SUCCESS fires after upload + mintLinksInBatches + sufficiency
  // check all succeed — i.e. when the send is fully prepared and ready
  // to dispatch. It's not just the connector POST. Name is kept literal
  // ("upload_success") for back-compat with the upload_count terraform
  // filter; semantically closer to "prepare_success" or "links_ready".
  //
  // Emitted EXACTLY ONCE per send, even when handleAddRecipients runs
  // both file and location prep paths. The meta `kind` field carries
  // the composition: 'file' | 'location' | 'mixed'. Collapsing to one
  // event prevents UploadCount from double-counting mixed sends if the
  // CloudWatch filter doesn't dimension on kind. /qurl send and
  // /qurl map are mutually exclusive so 'mixed' only ever shows up
  // from handleAddRecipients on a sendConfig that has both file +
  // location.
  UPLOAD_SUCCESS: 'upload_success',
  // Entry or atomic slot-claim rejection, once per attempt (including retries).
  // Payload counts are forensic only; the paired alarm counts both gates together.
  // TODO(upstream-contract): paired UploadRejectedCapacityCount filter in infra.
  UPLOAD_REJECTED_CAPACITY: 'upload_rejected_capacity',
  SEND_CONFIRM_OPENED: 'send_confirm_opened',
  SEND_CONFIRM_CANCELLED: 'send_confirm_cancelled',
  SEND_CONFIRM_PICKED: 'send_confirm_picked',
  // Failed pre-DM record writes; link_count counts attempts, not confirmed orphans.
  // TODO(upstream-contract): SendPersistFailed filters this exact event/agent pair.
  PERSIST_FAILED: 'persist_failed',
  // TODO(upstream-contract): ConnectorNoResourceId matches this event/agent after producer rollout.
  CONNECTOR_NO_RESOURCE_ID: 'connector_no_resource_id',
  DISPATCH_SENT: 'dispatch_sent',
  DISPATCH_FAILED: 'dispatch_failed',
  // One rejected batch before upload/DM work; multiple invalid fields count once.
  // TODO(upstream-contract): DispatchBlocked matches this exact event/agent pair.
  DISPATCH_BLOCKED: 'dispatch_blocked',
  // DISPATCH_SENT_NO_REFS fires when sendDM resolved ok:true but the
  // channelId / messageId came back missing — the audit-vs-DDB
  // divergence persistDispatchResult records as `failed`. Distinct
  // from DISPATCH_SENT so the dashboard can reconcile CloudWatch
  // `dispatch_sent` count with DDB `count(dm_status='sent')` without
  // a mystery gap. Should always read zero — if it lights up, the
  // discord.js user.send() response shape has changed.
  DISPATCH_SENT_NO_REFS: 'dispatch_sent_no_refs',
  // DISPATCH_PERSIST_FAILED fires when sendDM succeeded but the
  // bookkeeping write to qurl_sends threw (DDB outage, throttle,
  // ValidationException, etc.). The DM is real; the dispatch loop
  // continues to report the recipient as delivered. This event is
  // a canary for an oncall-relevant DDB issue separate from the
  // dispatch-success-rate signal — should always read zero.
  DISPATCH_PERSIST_FAILED: 'dispatch_persist_failed',
  // REVOKE_SUCCESS requires every recorded child to be confirmed revoked.
  // REVOKE_FAILED includes partial failures and unresolvable recipient rows.
  // Counts are per resource: a shared resource succeeds only if all its
  // bounded child groups succeed. Recipient outcomes remain separate.
  // An empty send emits neither event; partial revokes stay retryable.
  REVOKE_SUCCESS: 'revoke_success',
  REVOKE_FAILED: 'revoke_failed',
  // Explicit owner acknowledgement; this event never means deletion succeeded.
  REVOKE_ACKNOWLEDGED: 'revoke_acknowledged',


  // Emitted by gateway-health.js on every /health response that
  // returns 503. Carries `reason: 'not_ready' | 'sampler_threw'`
  // so the dashboard can split a clean WebSocket disconnect from a
  // readiness-closure bug under load. The wget probe runs every
  // 30 s, so a real wedge produces this event at probe cadence —
  // the paired CloudWatch metric filter at the infrastructure repository
  // qurl-bot-discord/terraform/monitoring.tf counts these so an
  // alarm can fire on >N unhealthy responses in a window.
  GATEWAY_HEALTH_UNHEALTHY: 'gateway_health_unhealthy',

  // Phase 1 monitoring events — emitted by the gateway role only.
  // Paired with terraform filters in the infrastructure repository
  // qurl-bot-discord/terraform/monitoring.tf.

  // Single emission per ChatInputCommand interaction. handleCommand
  // early-returns on autocomplete / non-chat-input (modal submits,
  // buttons) WITHOUT emitting — those flows have their own contracts.
  // If discord.js ever routes a new interaction type through the
  // same handler, the metric undercounts until either the early-
  // return or this comment is updated. `success: true|false`,
  // `handler_duration_ms` (handler entry → metric emit; not edge-to-ACK
  // — see commands.js comment), and `failure_type` ('ack_timeout' |
  // 'handler_error' | 'unknown_command' | 'reply_failed' |
  // 'unsupported_context' | null)
  // carry every dimension Phase 1 alarms need. Low-cardinality only —
  // command_name is bounded by registered slash commands.
  //
  // failure_type precedence: when execute() throws AND a follow-up
  // reply also throws, handler_error wins (the original execute
  // failure is the more meaningful signal); only ack_timeout is
  // allowed to override. Asymmetric vs. the stale-registration path
  // which DOES tag reply_failed because there's no prior execute.
  // See commands.js handleCommand for the precedence table.
  INTERACTION_HANDLED: 'interaction_handled',

  // TODO(upstream-contract): infra qurl-bot-discord/terraform/monitoring.tf filters
  // these literal counter names; only renewal CAS loss pages. Keep identity/result
  // in logs, not metric dimensions. Transfers count as releases, not fresh acquires:
  // acquire minus release is not a held-lock gauge. At 2 s cadence, two replicas
  // emit about 130k renewal/write audit lines per shard per day.
  GATEWAY_LOCK_ACQUIRED: 'gateway_lock_acquired_total',
  GATEWAY_LOCK_RENEWED: 'gateway_lock_renewed_total',
  GATEWAY_LOCK_LOST_CAS: 'gateway_lock_lost_cas_total',
  GATEWAY_LOCK_RELEASED: 'gateway_lock_released_total',
  GATEWAY_PEER_HEARTBEAT_WRITE: 'gateway_peer_heartbeat_writes_total',
  GATEWAY_PEER_HEARTBEAT_WRITE_ERROR: 'gateway_peer_heartbeat_write_errors_total',

  // Positive-signal heartbeat. Emitted every 30 s when the composite
  // readiness check passes (client.isReady() && ws.ping > 0 &&
  // ack_age_ms < 60000). Missing emissions = wedge.
  GATEWAY_HEARTBEAT: 'gateway_heartbeat_healthy',

  // Negative-signal heartbeat. Emitted every 30 s when the composite
  // readiness check FAILS (post-#210: !is_ready || ping_ms <= 0 ||
  // ack_age_ms >= 60_000). Pairs with the healthy event so a real WS
  // wedge surfaces as a metric. `activity_age_ms` rides along on both
  // emissions for dashboarding only — it is NOT part of the gating
  // predicate (#210 backed out the false-positive on idle bots). Don't
  // alarm on activity_age_ms; alarm on missing healthy emissions.
  GATEWAY_HEARTBEAT_UNHEALTHY: 'gateway_heartbeat_unhealthy',
  GATEWAY_DISPATCH_PROBE_OK: 'gateway_dispatch_probe_ok',
  GATEWAY_DISPATCH_PROBE_MISSED: 'gateway_dispatch_probe_missed',
  GATEWAY_DISPATCH_PROBE_UNAVAILABLE: 'gateway_dispatch_probe_unavailable',
  GATEWAY_DISPATCH_PROBE_ERROR: 'gateway_dispatch_probe_error',

  // No identity metadata: count fresh foreign-writer replacements after startup.
  // TODO(upstream-contract): paired GatewayInstanceIdCollision filter/alarm in infra.
  GATEWAY_INSTANCE_ID_COLLISION: 'gateway_instance_id_collision',

  // Bot added/removed from a guild. Single emission on the
  // guildCreate / guildDelete event. `guild_id` is in the payload
  // for log-grep / forensic queries; it MUST NOT be promoted to a
  // CloudWatch metric dimension at the terraform-filter layer —
  // per-guild dimensioning explodes metric cost ($0.30/metric/guild)
  // and is high-cardinality unbounded as installs grow. See the
  // monitoring.tf filter for guild_install — it counts events as a
  // flat metric.
  GUILD_INSTALL: 'guild_install',
  GUILD_UNINSTALL: 'guild_uninstall',

  // Periodic gauge of `client.guilds.cache.size`. Emitted every 60 s.
  ACTIVE_GUILD_COUNT: 'active_guild_count',

  // ── Event-shipper Pillar 1: flow_state observability ──
  //
  // Names reserved by the event-shipper observability Phase 1.0 PR;
  // emissions wired by the state-machine harness PR in
  // apps/discord/src/flow-state.js. The paired CloudWatch metric filters
  // land in the infrastructure repository (separate PR) once the harness is
  // producing events in sandbox. Three-stage rollout — names reserved →
  // emissions wired → metric filters lit — keeps each layer reviewable
  // in isolation.
  //
  // The "flow_state" table is created by infra repo #504; the
  // SLI these events feed is "Flow continuity" (design doc § SLI / SLO
  // definitions, target 99.99% over 1-day windows).
  //
  // SLI computation contract:
  //   total_flows           = count(FLOW_CREATED)
  //   completed_flows       = count(FLOW_DELETED)
  //   silently_dropped_flows = total_flows - completed_flows
  //                          = count(FLOW_CREATED) - count(FLOW_DELETED)
  // Every FLOW_CREATED MUST be followed by either an explicit FLOW_DELETED
  // (terminal stage, abort, etc.) OR a TTL reap. The reap path emits no
  // event by design (DDB TTL is asynchronous, so a "deleted by TTL"
  // signal would itself require a separate sweeper). Computing
  // silently_dropped via "created minus deleted" sidesteps the async-reap
  // problem AND captures all unclean drops (crashes, hangs, partial
  // process restart between transitions).

  // Single emission per createFlow() call. Marks the start of a flow's
  // lifecycle for the "Flow continuity" SLI's denominator.
  // Payload fields:
  //   - `stage`:    initial stage the flow enters at (e.g.
  //                 'awaiting_button'). LOW-cardinality — safe to
  //                 dimension on. Bounded by the state-machine's
  //                 stage enum.
  //   - `shard_id`: e.g. '0:1' (single-shard today); generalizes to
  //                 'k:n' post-sharding. LOW-cardinality — safe to
  //                 dimension on.
  //   - `flow_id`:  HIGH-cardinality (composite encoding of shard /
  //                 guild / channel / user). Forensic-query field
  //                 ONLY — same trap as `guild_id` / `path` above:
  //                 do NOT promote to a CloudWatch metric dimension
  //                 at the terraform-filter layer. Use Logs Insights
  //                 for per-flow drilldown during an incident.
  FLOW_CREATED: 'flow_created',

  // Emitted on every transitionFlow() call — the workhorse event for
  // the state machine's observability. The paired CloudWatch metric
  // filter materializes
  // `qurl_bot_flow_transition_total{stage_from,stage_to,result,terminal}`
  // (design doc § Pillar 1).
  // Payload fields:
  //   - `stage_from`: stage the flow was in before the transition.
  //                   LOW-cardinality — safe to dimension on.
  //   - `stage_to`:   stage the flow advances to. LOW-cardinality —
  //                   safe to dimension on.
  //   - `result`:     'success' | 'conflict' | 'not_found' | 'error'.
  //                   LOW-cardinality — safe to dimension on. The
  //                   conflict bucket counts OCC-loser races (DDB
  //                   ConditionalCheckFailedException) — the
  //                   correctness primitive that gates concurrent
  //                   worker advances. SUSTAINED conflict > 0 indicates
  //                   spurious dispatch; conflict at low rate is the
  //                   expected at-least-once-delivery behavior.
  //   - `terminal`:   bool. When true, this transition ends the flow
  //                   (the next call will be deleteFlow). Lets the
  //                   metric math identify clean completions vs.
  //                   mid-flow transitions without enumerating every
  //                   terminal stage in the filter (terminal set
  //                   varies per flow type — revoke is shorter than
  //                   send). LOW-cardinality (boolean) — safe to
  //                   dimension on AND included in the materialized
  //                   metric's dimension list above. FORCED TO false
  //                   on non-success results (not_found, conflict,
  //                   error) — the transition didn't advance, so
  //                   nothing terminal happened, so the audit is
  //                   honest by construction. Consumers can still
  //                   slice `count_by(terminal=true)` safely.
  //   - `extended`:   bool. True iff the transition GENUINELY
  //                   extended the row's expires_at (the new value
  //                   is strictly greater than the prior). A
  //                   set_expires_at that shortens, equals, or
  //                   leaves the value untouched emits false —
  //                   so `count_by(extended=true)` is a faithful
  //                   "this transition bumped the deadline forward"
  //                   count and not a "set_expires_at was passed"
  //                   count. Also false on non-success transitions
  //                   (nothing extended) and on rows whose prior
  //                   expires_at was missing/corrupted (no honest
  //                   baseline to extend FROM). LOW-cardinality
  //                   (boolean) — safe to dimension on. Forensic-
  //                   only today; not currently used as a metric
  //                   filter dimension.
  //   - `version`:    integer. On success: the row's NEW version
  //                   after the OCC bump. On non-success (conflict,
  //                   not_found, error): the version the caller
  //                   expected (i.e., `expectedVersion`). Lets a
  //                   forensic query correlate retries by attempt
  //                   identity ("which attempt won version 5?")
  //                   without needing the live row — important
  //                   because already-deleted flows can't be
  //                   JOINed against the live table. LOW-cardinality
  //                   per-flow (bounded by transitions-per-flow,
  //                   ~10 in practice); NOT a metric dimension —
  //                   forensic-only field.
  //   - `flow_id`:    HIGH-cardinality. Forensic-query ONLY — same
  //                   posture as FLOW_CREATED.
  FLOW_TRANSITION: 'flow_transition',

  // Emitted on ordinary explicit deleteFlow() calls — flow numerator for
  // the "Flow continuity" SLI (completed_flows). TTL-reaped flows do
  // NOT emit this event; the SLI math relies on that asymmetry to
  // identify silent drops (FLOW_CREATED count minus FLOW_DELETED
  // count). If a future change adds a "delete-on-TTL-reap" sweeper,
  // it MUST emit a distinct event (e.g. FLOW_REAPED) — not
  // FLOW_DELETED — to preserve the SLI math.
  // Payload fields:
  //   - `stage`:  stage the flow was in at deletion. LOW-cardinality
  //               — safe to dimension on. For terminal completions,
  //               equals the terminal stage; for aborts, equals
  //               whatever the flow was awaiting when aborted.
  //   - `reason`: 'terminal' | 'abort' | 'admin_cleanup'.
  //               LOW-cardinality — safe to dimension on. Splits
  //               clean completions ('terminal') from user/operator
  //               aborts ('abort') from operator-driven cleanup
  //               ('admin_cleanup'). 'terminal' should dominate; a
  //               sustained 'abort' rate indicates a UX problem.
  //   - `flow_id`: HIGH-cardinality. Forensic-query ONLY.
  FLOW_DELETED: 'flow_deleted',

  // Expired-only recovery removes a row without marking its abandoned flow complete.
  // Same payload as FLOW_DELETED; native DynamoDB TTL deletion emits no audit.
  FLOW_REAPED: 'flow_reaped',

  // Emitted when a request to a dependency returns 401 or 403 — catches
  // rotation drift (qurl-service API key, GitHub App token, etc.) that
  // client.isReady() can't see.
  // Payload fields:
  //   - `dependency`: 'qurl_service' (extensible to GitHub / Auth0
  //                   / etc. as future dependencies are instrumented).
  //                   LOW-cardinality — safe to dimension on.
  //   - `status`: numeric 401 | 403. LOW-cardinality — safe to
  //               dimension on.
  //   - `method`: HTTP verb (GET, POST, PUT, DELETE). LOW-cardinality
  //               — safe to dimension on.
  //   - `path`: HIGH-cardinality (carries resource IDs like
  //             `/qurls/abc123def`). Forensic-query field ONLY —
  //             do NOT promote to a CloudWatch metric dimension at
  //             the terraform-filter layer. Same trap as `guild_id`
  //             above: per-resource dimensioning would explode
  //             metric cost. Dimension on `dependency + method +
  //             status` instead; use Logs Insights to drill down
  //             to specific paths during an incident.
  //
  // The paired CloudWatch metric filter counts these so an alarm
  // can fire on >N auth failures in a window — catches token-
  // rotation drift before users see cascading errors. Reactive
  // design: only fires on actual dependency calls (no periodic
  // probing). For an idle bot with no real users, the metric
  // stays zero — but for an idle bot the rotation also doesn't
  // matter until someone tries to use it.
  DEPENDENCY_AUTH_FAILURE: 'dependency_auth_failure',

  // Emitted by setGuildApiKey when a successful guild setup (OAuth callback or
  // `/qurl-admin setup` paste) rebinds an existing guild to a different configured_by
  // admin. TODO(upstream-contract): keep the infra repo's
  // qurl_setup_admin_changed CloudWatch filter/alarm in sync with this string
  // (pinned literally in ddb-store.test.js). Scope: an administrator change
  // only; key replacements and whole-row deletions have separate events below.
  // Best-effort, with two known blind spots: (1) a retried or double-submitted
  // write that already landed reads the new admin back as the old one, and the
  // SDK's own retries on throttling or dropped connections make this
  // infrastructure-driven, not only user-driven; (2) a damaged row that lost
  // configured_by, rebound by a caller that also omits configuredBy, compares
  // null to null and stays silent. Guild/admin IDs are forensic fields, never
  // CloudWatch metric dimensions. Only human setup flows may call
  // setGuildApiKey: a backfill or admin tool writing a synthetic configured_by
  // would page on every already-configured guild. Extension point: such a
  // writer should get its own non-auditing SETUP_VIA door that
  // auditSetupAdminChange skips.
  QURL_SETUP_ADMIN_CHANGED: 'qurl_setup_admin_changed',

  // Successful deletion of an existing guild configuration. TODO(upstream-contract):
  // keep the infra qurl_setup_config_deleted filter/alarm in sync. All guild-config
  // deletion paths must emit this event; IDs remain log-only fields.
  QURL_SETUP_CONFIG_DELETED: 'qurl_setup_config_deleted',
  // Every successful replacement of an existing key, including same-admin
  // writes. Forensic log only: retries also replace the key, so do not page.
  // configured_by is the write's supplied actor, not a readback of stored state.
  // TODO(upstream-contract): keep the infra setup-deletion runbook's history
  // event name in sync; no metric filter is intended for this event.
  QURL_SETUP_KEY_ROTATED: 'qurl_setup_key_rotated',

  // qURL webhook receiver — feeds CloudWatch metric filters +
  // alarms managed in the deploying organization's infrastructure
  // (separate from this repo). Flat counters only: do NOT promote
  // qurl_id/resource_id to dimensions (unbounded).
  QURL_WEBHOOK_RECEIVED: 'qurl_webhook_received',
  // Sustained rate = SSM secret drift OR attacker probing.
  QURL_WEBHOOK_SIGNATURE_INVALID: 'qurl_webhook_signature_invalid',
  // Legit traffic NEVER triggers — sustained rate = sustained attacker.
  QURL_WEBHOOK_RATE_LIMITED: 'qurl_webhook_rate_limited',
  // Sustained rate = qurl_views table hot.
  QURL_WEBHOOK_STORE_ERROR: 'qurl_webhook_store_error',

  // Subscription registry (BYOK per-guild webhooks). The registry is a
  // process-local Map<owner_id, …> primed from guild_configs at boot and
  // refreshed every 30s. Sustained rate of UNPRIMED = boot stall OR DDB
  // throttling on the priming scan. Sustained rate of UNKNOWN_OWNER after
  // priming = a real auth0 owner is hitting the receiver without ever
  // having linked a key (attacker probing) OR an upstream contract drift
  // (qurl-service emitting events under a different owner_id than the one
  // that registered the subscription).
  QURL_WEBHOOK_CACHE_MISS_UNPRIMED: 'qurl_webhook_cache_miss_unprimed',
  QURL_WEBHOOK_CACHE_MISS_UNKNOWN_OWNER: 'qurl_webhook_cache_miss_unknown_owner',
  // Refresh failure. After N consecutive failures the registry stays
  // unprimed (or stale) — receiver responds 503; qurl-service retries.
  QURL_WEBHOOK_CACHE_REFRESH_FAIL: 'qurl_webhook_cache_refresh_fail',
  // Default-key discovery failed for N consecutive ticks. Fires once
  // at the escalation threshold. BYOK delivery is unaffected — the
  // bot's own default-key webhook deliveries 401 until discovery
  // recovers; ops should investigate qurl-service `GET /v1/webhooks`
  // availability for the bot's QURL_API_KEY identity.
  QURL_WEBHOOK_DEFAULT_DISCOVERY_FAIL: 'qurl_webhook_default_discovery_fail',
  // Lifecycle. SUBSCRIPTION_DELETE_FAILED fires when DELETE returns 401
  // (key revoked) or 404 (already gone) — both are swallowed so guild
  // unlink doesn't fail user-facing on stale qurl-service state.
  // REGISTER_FAILED fires on every linkGuildWebhookSubscription failure
  // branch so CloudWatch alarms can fire on the right side of the
  // binary (success has its own event below).
  QURL_WEBHOOK_SUBSCRIPTION_REGISTERED: 'qurl_webhook_subscription_registered',
  QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED: 'qurl_webhook_subscription_register_failed',
  // TODO(upstream-contract): capacity metadata only; keep this wire name aligned
  // with the infra repo's install_monitoring.tf alert filter.
  RATE_LIMIT_STORE_HARD_CAP: 'oauth_rate_limit_hard_cap',
  QURL_WEBHOOK_SUBSCRIPTION_DELETE_FAILED: 'qurl_webhook_subscription_delete_failed',
  // Per-row decrypt failure during scanGuildSubscriptions. Sustained
  // rate = KMS key rotation drift, partial migration, or manual DDB
  // tamper — a guild's secret is unrecoverable from the cache until
  // re-encrypted via backfill or /qurl-admin setup.
  QURL_WEBHOOK_CACHE_ROW_DECRYPT_FAIL: 'qurl_webhook_cache_row_decrypt_fail',
  // Mass-decrypt-fail escalation. Fires once per scan when >50% of
  // provisioned rows fail decrypt (min 3 rows). Distinguishes a KMS-
  // wide event from a single bad row — both emit the per-row event
  // above, so without this distinct signal an alarm can't tell them
  // apart by event-count alone.
  QURL_WEBHOOK_CACHE_MASS_DECRYPT_FAIL: 'qurl_webhook_cache_mass_decrypt_fail',
  // Orphan webhook left on qurl-service after a 401 rollback path —
  // the admin revoked the key on layerv.ai before our DELETE landed.
  // NOT alarmed by default (routine on every key rotation), but
  // metric-filter-greppable so a future orphan-subscription sweeper
  // can list-and-diff against qurl-service's own subscription state.
  QURL_WEBHOOK_ORPHAN_LEFT_AFTER_401: 'qurl_webhook_orphan_left_after_401',
  // Sibling-row propagate partially failed: link succeeded for the
  // user but some sibling guilds may hold a stale secret until the
  // next propagate run converges them. Distinct from
  // SUBSCRIPTION_REGISTER_FAILED so the REGISTER_FAILED metric
  // filter unambiguously means "the link failed for the user."
  QURL_WEBHOOK_PROPAGATE_PARTIAL: 'qurl_webhook_propagate_partial',

  // Emitted once per `/qurl send` (or Add Recipients) that fails at the
  // mint/upload step — the executeSendPipeline + handleAddRecipients
  // catch blocks in commands.js. Surfaces the user-visible "Failed to
  // create links" path as a metric so on-call sees a sustained spike
  // before users do.
  //
  // Carries `reason` (categorized failure class), `api_code` (the
  // upstream-error code if the connector/qurl-service surfaced
  // RFC 7807-style), `status_code` (the upstream HTTP status), and
  // `kind` ('file' | 'location' for normal traffic; `null` when an
  // unrecognized resourceType reaches the initial-send catch, OR when
  // a future refactor adds throwable work before addRecipients sets
  // activeKind — both are discoverable in CloudWatch, not silent).
  // Same low-cardinality value space as UPLOAD_SUCCESS — dashboard
  // splits stay symmetric.
  //
  // Cardinality discipline: `reason` and `kind` are LOW cardinality
  // (closed enums) — safe to dimension on for dashboard splits.
  // `status_code` is bounded (HTTP status integers) but NOT a closed
  // enum — fine as a forensic/dashboard field, but don't treat it as a
  // fixed-cardinality metric dimension. `api_code` is HIGH cardinality
  // (free-form upstream string) — log-side forensic field, NOT a
  // metric dimension. Mirrors DEPENDENCY_AUTH_FAILURE's `path` guidance.
  //
  // Reason classes used today:
  //   - upstream_4xx          — connector or qurl-service 4xx that
  //                              isn't quota_exceeded (already split
  //                              into its own user-message path)
  //   - upstream_5xx          — connector or qurl-service 5xx
  //   - upstream_create_failed — connector stored the upload (HTTP 200)
  //                              but its upstream qURL create failed, so
  //                              no resource_id came back
  //   - timeout               — request timed out before status
  //   - unknown               — fallback for unclassifiable errors
  //
  // CloudWatch metric filter + alarm live in the infrastructure repository
  // qurl-bot-discord/terraform/monitoring.tf (infra repo #928,
  // the #276 terraform half). The alarm counts EVERY emitted failure —
  // it does NOT split on `reason`, because a systemic outage can be a 4xx
  // (the 2026-05-13 incident was a sub-floor-session_duration 400) — and
  // pages on a sustained spike. `reason`/`kind` are forensic + dashboard
  // dimensions, not the alarm gate. User-resolvable `quota_exceeded` failures
  // are skipped at source so account limits cannot inflate the outage metric.
  //
  // Everything else emits, by design. Other "expected, user-recoverable"
  // conditions — an expired Discord CDN URL (Add Recipients on a >24h-old
  // send) or temporary throttling (429) — are RARE at the catch, so the alarm's
  // sustained threshold absorbs them; they are NOT skipped at source.
  // A source-side message/phase-based skip was tried for CDN-expiry and
  // removed: it kept mis-bucketing real connector 403/auth outages as
  // "expiry" and silently suppressing them. Skip only what is genuinely
  // high-volume (quota); let volume + threshold handle the rest.
  //
  // The sibling connector_no_resource_id alarm separately pages on the
  // connector's "200 + missing resource_id" shape. It is a log-TEXT filter
  // (not an audit-event filter) matching either of the two messages
  // connector.js assertUploadResult throws for it: "upstream qURL creation
  // failed" (the connector reported a failed upstream create) and "returned
  // no resource_id" (malformed / body-less response). The infra filter MUST
  // match both phrases before a bot build that emits "upstream qURL creation
  // failed" reaches prod: the companion infra change widens it, and its apply
  // is ordered ahead of any bot rollout carrying this message. An explicit
  // connector `success: false` matches neither phrase and is deliberately
  // outside this alarm (QURL_SEND_CREATE_LINK_FAILURE still counts it).
  // TODO(upstream-contract): those two phrases are mirrored by that infra
  // log filter; rewording either message here silently blinds the alarm in
  // prod. connector-coverage.test.js pins both phrases; change the filter in
  // the same merge train.
  QURL_SEND_CREATE_LINK_FAILURE: 'qurl_send_create_link_failure',

  // /qurl detect — watermark-attribution lookup (#1101). Audits the attribution
  // OUTCOMES and abuse signals — the security-relevant terminal paths — so the
  // trail records every resolved (or refused) deanonymization query plus the
  // abuse patterns the cooldown is paired to catch (a high detect rate, a
  // throttle). It does NOT fire on honest operational failures (CDN download,
  // connector 5xx/network) or pre-connector input rejects (cooldown, missing /
  // non-image / oversize attachment) — those log at warn/error and never reach
  // the connector or resolve a recipient. Outcomes:
  //   - `result: 'matched'`  — connector matched a same-guild row + the caller
  //                            had standing; carries `qurl_id` + `match_pct` +
  //                            `confidence` + `grant_basis` ('sender'|'staff').
  //   - `result: 'no_match'` — no mark, or a mark with no same-guild row
  //                            (on the latter, carries `qurl_id`).
  //   - `result: 'ambiguous'`— >1 same-guild row for one qurl_id (a
  //                            write-path duplicate violating the
  //                            one-qurl_id-per-recipient invariant); we
  //                            refuse to attribute. Carries `qurl_id` as
  //                            the operator investigation handle.
  //   - `result: 'rejected'` — the SSRF-probe gate fired (the strongest
  //                            abuse signal; the one rejection that keeps
  //                            the cooldown). No connector call.
  //   - `result: 'unconfigured'` — the guild has no qURL API key (no
  //                            /qurl-admin setup). No connector call.
  //   - `result: 'rate_limited'` — the connector 429'd this guild (an abuse
  //                            signal that KEEPS the cooldown, mirroring
  //                            'rejected'); the connector call was throttled.
  //   - `result: 'no_standing'` — a matched qURL, but the caller is neither its
  //                            original sender nor staff, so the ACCESS MODEL
  //                            denies the reveal. Carries `qurl_id`; KEEPS the
  //                            cooldown; the user-facing reply is byte-identical
  //                            to no_match (the caller can't tell it apart).
  // Always carries `guild_id` + `requester_id`, and NEVER the resolved
  // recipient id (audit logs are broader-access than the ephemeral reply;
  // logging the unmasked recipient would re-leak the very thing the
  // ephemeral protects — and a rejected/throttled outcome never resolves one).
  QURL_DETECT: 'qurl_detect',
};

// Forensic logger.audit events; payload fields must not become metric dimensions.
const QUERY_ONLY_AUDIT_EVENTS = Object.freeze({
  // Emitted after an OAuth-minted guild key is persisted. This is a forensic
  // Logs Insights trail while #1366 is outstanding, not a metric; no Terraform
  // filter is paired intentionally. The Auth0 subject is represented by a
  // keyed, pseudonymous fingerprint that changes when its HMAC key rotates.
  // The low-cardinality key-epoch tag makes that boundary observable; compare
  // fingerprints only within one epoch. #1366 owns durable identity and
  // rotation semantics. The other payload fields (guild_id, configured_by,
  // and the fingerprint) are high cardinality and MUST NOT be promoted to
  // CloudWatch metric dimensions.
  QURL_GUILD_KEY_CONFIGURED: 'qurl_guild_key_configured',
});

// Keep event names immutable so mutation cannot disconnect emits from filters or queries.
Object.freeze(AUDIT_EVENTS);

// Wire-protocol event-type strings for qURL webhook payloads.
// Pinned as constants so a typo in the receiver's type check (or in a
// test asserting against the wire shape) fails to import rather than
// silently matching nothing. Mirrors qurl-service WebhookEventType.
const QURL_WEBHOOK_EVENTS = Object.freeze({
  ACCESSED: 'qurl.accessed',
  EXPIRED: 'qurl.expired',
});

// Discord gateway dispatch event names (the `t` field on op=0 frames).
// Today only INTERACTION_CREATE is published to the worker tier;
// MESSAGE_CREATE etc. are reserved for future event-class expansion.
// Centralized here so the publisher (event-publisher.js, filters on
// publish) and the consumer (event-consumer.js, validates the
// envelope's eventType) can't drift — Discord's wire-protocol string
// is the only value either side ever uses, and a typo on one side
// would silently drop every dispatch.
//
// Frozen for the same reason AUDIT_EVENTS is: a runtime mutation
// would leave the literal string in transit unaffected but break
// the other tier's check.
const GATEWAY_DISPATCH_TYPES = Object.freeze({
  INTERACTION_CREATE: 'INTERACTION_CREATE',
});

// Setup door recorded on the qurl_setup_admin_changed audit (CloudWatch/Logs
// Insights) and, normalized the same way, in guild-webhook-link.js's persisted
// qurl-service subscription description (`via=<value>`; the backfill script
// writes its own `via=backfill-script`). Renaming a value forks both. An enum
// so a typo cannot silently split a grouping. OAUTH deliberately covers both
// /oauth/qurl/callback entries (`/qurl-admin setup` and the install link): the signed
// state carries no stage marker.
const SETUP_VIA = Object.freeze({
  OAUTH: 'oauth',
  PASTE: 'paste',
  UNKNOWN: 'unknown',
});
// UNKNOWN is an output sentinel, not a door a caller may pass.
const SETUP_VIA_DOORS = new Set(Object.values(SETUP_VIA).filter((v) => v !== SETUP_VIA.UNKNOWN));
// Omitted, unrecognized or sentinel doors collapse to UNKNOWN.
function normalizeSetupVia(via) {
  return SETUP_VIA_DOORS.has(via) ? via : SETUP_VIA.UNKNOWN;
}
// Log-safe description of an unrecognized door: echo only short, letter-led
// slugs (well below secret length, case kept so a case typo is visible), so a
// misplaced argument such as an API key or token never reaches the logs.
function describeSetupVia(via) {
  const text = String(via);
  return { via: /^[A-Za-z][A-Za-z0-9_-]{0,15}$/.test(text) ? text : '[unrecognized]', via_type: typeof via };
}

// Use one tag for gateway and worker rejection alerts.
const LOG_KINDS = Object.freeze({
  UNHANDLED_REJECTION: 'unhandledRejection',
});

const GUILD_WEBHOOK_PENDING_NOTICE = 'View counting is not fully set up yet. Views may update more slowly. Run /qurl-admin setup again if this continues.';

module.exports = {
  GUILD_WEBHOOK_PENDING_NOTICE,
  COLORS,
  RESOURCE_TYPES,
  DM_STATUS,
  ROLE_COLORS,
  TIMEOUTS,
  LIMITS,
  DDB_TRANSACTION_MAX_ACTIONS,
  ddbSendConfigGuardActionCount,
  ddbSendConfigGuardFitsTransaction,
  MAX_FILE_SIZE,
  MINT_BATCH_SIZE,
  REVOKE_BATCH_MAX_IDS,
  REVOKE_CHILD_BATCH_SIZE,
  MAX_OVERFLOW_REVOKE_IDS,
  MAX_CONCURRENT_MONITORS,
  DISCORD_MEMBERS_PAGE_SIZE,
  PREWARM_MAX_PAGES,
  GITHUB_ACTIONS,
  GOOD_FIRST_ISSUE_PATTERNS,
  LOG_EVENTS,
  AUDIT_EVENTS,
  QUERY_ONLY_AUDIT_EVENTS,
  SETUP_VIA,
  normalizeSetupVia,
  describeSetupVia,
  QURL_WEBHOOK_EVENTS,
  TRUST,
  GATEWAY_DISPATCH_TYPES,
  LOG_KINDS,
};
