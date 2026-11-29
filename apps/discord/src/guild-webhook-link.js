// Per-guild qurl-service webhook linking. Default-owner guilds reuse the
// Lambda-managed subscription; different owners get a BYOK subscription.
// Setup waits for primary confirmation; accepted propagation drains on shutdown.
// The backfill script can await the full task.
// Never re-throws to the caller: the OAuth callback / /qurl-admin setup
// should succeed for key linking even when view-counter wiring fails
// (the polling fallback covers it until the link is retried or remediated).

const config = require('./config');
const db = require('./store');
const logger = require('./logger');
const { AUDIT_EVENTS, SETUP_VIA, normalizeSetupVia, describeSetupVia } = require('./constants');
const {
  ensureWebhookSubscription,
  deleteSubscription,
  WEBHOOK_ACTIONS,
  DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX,
  isTruthyEnvFlag,
} = require('./qurl-webhook-registrar');
const subs = require('./webhook-subscriptions');

// Frozen discriminator for the `reason` field on link results.
// Audit-log parsers / dashboards key on this; keeping it as an enum
// catches typos that would silently break a metric filter.
const LINK_RESULTS = Object.freeze({
  MISSING_ARGS: 'missing-args',
  CONFIG_MISSING: 'config-missing',
  SHUTTING_DOWN: 'shutting-down',
  REGISTER_FAILED: 'register-failed',
  OWNER_MISSING: 'owner-missing',
  PERSIST_FAILED: 'persist-failed',
});

function bridgeUrl() {
  // BASE_URL is validated upstream; multi-slash strip is defense
  // against future config-drift.
  return `${config.BASE_URL.replace(/\/+$/, '')}/webhooks/qurl`;
}

// Rollback is part of the accepted link task, so shutdown also drains its DELETE.
// Failures are audited and never replace the original linking result.
//
// Audit-noise discrimination: 404 is swallowed inside the registrar
// (concurrent-delete race; the goal state is already met). 401 is
// the routine re-key signal — the admin revoked the key on
// layerv.ai before our DELETE landed — so we log but DON'T audit
// (would flood the alarm channel on every key rotation). 5xx and
// network errors DO audit so an orphan-subscription leak is visible.
function bestEffortDeleteSubscription({ apiKey, webhookId, guildId }) {
  return deleteSubscription({ apiEndpoint: config.QURL_ENDPOINT, apiKey, webhookId })
    .catch((dErr) => {
      const status = dErr?.status;
      logger.warn('Best-effort orphan-subscription delete threw', {
        error: dErr?.message, status, webhookId, guildId,
      });
      if (status === 401) {
        // Routine re-key — admin revoked the key on layerv.ai before
        // our DELETE landed. Not alarm-worthy, but an orphan webhook
        // is now stranded on qurl-service's account. Distinct audit
        // event (NOT QURL_WEBHOOK_SUBSCRIPTION_DELETE_FAILED) so a
        // future orphan-subscription sweeper has a clean metric-
        // filter grep target without needing a qurl-service-side
        // list-and-diff. CloudWatch alarms should EXCLUDE this event.
        logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_ORPHAN_LEFT_AFTER_401, {
          guild_id: guildId, webhook_id: webhookId,
        });
        return;
      }
      // Audit any non-401 failure path INCLUDING network errors that
      // surface as `status === undefined` (DNS, TLS, AbortError on
      // timeout). Those previously fell through without an audit,
      // hiding stranded orphans behind a single warn log.
      logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_DELETE_FAILED, {
        guild_id: guildId,
        status: status || null,
        error_type: dErr?.name || 'unknown',
        path: 'rollback',
      });
    });
}

// Audit-emit helper for linkGuildWebhookSubscription's failure
// branches. The MISSING_ARGS branch passes guild_id='<missing>' as a
// sentinel; metric-filter dashboards that group by guild_id will
// surface this as a synthetic group — acceptable since it should
// only fire on caller-bug paths.
function auditLinkFailure(guildId, reason, extra) {
  logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED, {
    guild_id: guildId, reason, ...(extra || {}),
  });
}

// Link a guild to a webhook owner. The default owner gets an owner-only
// mapping; a different owner gets an idempotently provisioned subscription.
// `action` mirrors ensureWebhookSubscription: 'created' | 'rotated' | 'reused'.
//
// `descriptionContext` is interpolated into a qurl-service UI string
// ("Discord bot view counter (guild=<id>, <descriptionContext>)") and
// MUST stay internally-controlled. Today's callers pass
// 'via=oauth, configuredBy=<discord_user_id>',
// 'via=paste, configuredBy=<discord_user_id>',
// 'via=backfill-script' — all from internal flow tags. A future
// caller that ever wants to put user-controlled text here should
// instead sanitize to `[A-Za-z0-9=,_-]` (Discord user IDs are
// decimal snowflakes; flow-tag literals are author-controlled).
async function linkGuildWebhookSubscription({ guildId, apiKey, descriptionContext, onLinked }) {
  if (!guildId || !apiKey) {
    auditLinkFailure(guildId || '<missing>', LINK_RESULTS.MISSING_ARGS);
    return { ok: false, reason: LINK_RESULTS.MISSING_ARGS };
  }
  if (!config.BASE_URL || !config.QURL_ENDPOINT) {
    logger.warn('Per-guild webhook link skipped: BASE_URL or QURL_ENDPOINT unset', { guildId });
    auditLinkFailure(guildId, LINK_RESULTS.CONFIG_MISSING);
    return { ok: false, reason: LINK_RESULTS.CONFIG_MISSING };
  }

  // The default-key subscription belongs to the Lambda lifecycle: its secret
  // is QURL_WEBHOOK_SECRET, not guild-owned state. Resolve the candidate key's
  // owner before invoking the per-guild registrar so an alias key for that
  // same owner cannot rotate the shared default secret. Resolution is lazy so
  // this also works on gateway-only processes and in the backfill script,
  // neither of which starts the HTTP registry scan.
  let matchedDefaultOwnerId;
  let connectorBinding;
  try {
    connectorBinding = await subs.resolveConnectorOwnerForApiKey(guildId, apiKey, bridgeUrl());
    if (!connectorBinding) {
      matchedDefaultOwnerId = await subs.resolveDefaultOwnerForApiKey(apiKey, { bridgeUrl: bridgeUrl() });
    }
  } catch (err) {
    logger.warn('Per-guild webhook owner resolution failed', {
      error: err?.message, guildId,
    });
    auditLinkFailure(guildId, LINK_RESULTS.REGISTER_FAILED, {
      stage: 'owner-resolution',
      error_code: err?.code || err?.name || 'unknown',
    });
    return { ok: false, reason: LINK_RESULTS.REGISTER_FAILED };
  }

  if (connectorBinding) {
    try {
      await db.setGuildDefaultWebhookOwner(guildId, {
        webhookOwnerId: connectorBinding.ownerId,
        expectedDefaultWebhookSecret: connectorBinding.webhookSecret,
        expectedApiKey: apiKey,
      });
      subs.upsertGuild({ guildId, ...connectorBinding });
    } catch (err) {
      auditLinkFailure(guildId, LINK_RESULTS.PERSIST_FAILED, {
        stage: 'connector-owner-persist', error_code: err?.code || err?.name || 'unknown',
      });
      return { ok: false, reason: LINK_RESULTS.PERSIST_FAILED };
    }
    logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED, {
      guild_id: guildId, action: WEBHOOK_ACTIONS.REUSED, connector_owner: true,
    });
    return { ok: true, action: WEBHOOK_ACTIONS.REUSED };
  }

  if (matchedDefaultOwnerId) {
    // Check the local cache BEFORE the destructive owner-only conversion: a
    // secret conflict (a legacy row holds the post-rotation secret) is the
    // documented DEFAULT_WEBHOOK_SECRET_CONFLICT recovery state, so fail
    // without mutating the row. Seeding the entry ahead of a persist that then
    // fails is harmless: the scan synthesizes the same env-secret entry.
    // The CAS does not return a prior owner, so this replica may retain a stale
    // old-owner guildIds membership until the next scan; guildIds is not used
    // for authorization or routing.
    try {
      subs.ensureDefaultOwnerCacheEntry(matchedDefaultOwnerId);
    } catch (err) {
      logger.error('subs.ensureDefaultOwnerCacheEntry rejected (existing cache retained; registry scan remains authoritative)', {
        error: err?.message, guildId,
      });
      auditLinkFailure(guildId, LINK_RESULTS.REGISTER_FAILED, {
        stage: 'default-owner-cache',
        error_code: err?.code || err?.name || 'unknown',
      });
      return { ok: false, reason: LINK_RESULTS.REGISTER_FAILED };
    }

    try {
      // Store the ownership relationship only. Copying the environment
      // secret into this row would make the DDB-backed cache entry shadow
      // QURL_WEBHOOK_SECRET on the next registry scan.
      await db.setGuildDefaultWebhookOwner(guildId, {
        webhookOwnerId: matchedDefaultOwnerId,
        expectedDefaultWebhookSecret: config.QURL_WEBHOOK_SECRET,
        expectedApiKey: apiKey,
      });
    } catch (err) {
      logger.warn('Default webhook owner mapping persist failed', {
        error: err?.message, guildId,
      });
      auditLinkFailure(guildId, LINK_RESULTS.PERSIST_FAILED, {
        stage: 'default-owner-persist',
        error_code: err?.code || err?.name || 'unknown',
      });
      return { ok: false, reason: LINK_RESULTS.PERSIST_FAILED };
    }

    logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED, {
      guild_id: guildId, action: WEBHOOK_ACTIONS.REUSED, default_owner: true,
    });
    const result = { ok: true, action: WEBHOOK_ACTIONS.REUSED };
    onLinked?.(result);
    return result;
  }

  let registered = null;
  try {
    registered = await ensureWebhookSubscription({
      apiEndpoint: config.QURL_ENDPOINT,
      apiKey,
      bridgeUrl: bridgeUrl(),
      // Stable prefix is the shared DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX
      // constant — same string the central registrar's terraform-set
      // description must start with — so the orphan-sweep matcher in
      // qurl-webhook-registrar.js classifies both this caller's subs
      // and the central registrar's coherently. Don't inline the
      // literal here; the constant is the single source of truth.
      description: `${DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX} (guild=${guildId}${descriptionContext ? `, ${descriptionContext}` : ''})`,
      // Honor the same env-var kill-switch as the Lambda wrapper so
      // a multi-region rollout (#827) can disable the sweep on every
      // call path (Lambda + bot replicas) with a single config flip.
      // The bot HTTP fleet is exactly the active-active topology
      // that would cannibalize healthy peers, so this path must
      // respect the override too — Lambda-only coverage would be
      // false safety.
      urlMigrationSweepEnabled: !isTruthyEnvFlag(process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP),
    });
  } catch (err) {
    logger.warn('Per-guild webhook subscription registration failed', {
      error: err?.message, guildId,
    });
    auditLinkFailure(guildId, LINK_RESULTS.REGISTER_FAILED);
    return { ok: false, reason: LINK_RESULTS.REGISTER_FAILED };
  }

  const { webhookId, secret, action, ownerId: webhookOwnerId } = registered;
  if (typeof webhookOwnerId !== 'string' || !webhookOwnerId) {
    const rollback = bestEffortDeleteSubscription({ apiKey, webhookId, guildId });
    logger.warn('Per-guild webhook ownerId missing from registrar response; rollback requested', {
      guildId, webhookId, action,
    });
    auditLinkFailure(guildId, LINK_RESULTS.OWNER_MISSING);
    await rollback;
    return { ok: false, reason: LINK_RESULTS.OWNER_MISSING };
  }

  try {
    await db.setGuildWebhookSubscription(guildId, {
      webhookId,
      webhookSecret: secret,
      webhookOwnerId,
    });
  } catch (err) {
    const rollback = bestEffortDeleteSubscription({ apiKey, webhookId, guildId });
    // ConditionalCheckFailedException from
    // setGuildWebhookSubscription's attribute_exists(qurl_api_key)
    // guard means setGuildApiKey wasn't called first (or its row
    // was wiped between the two writes). Treat as hard caller-bug:
    // bail out without touching the cache. The wider rollback (orphan
    // DELETE above) still runs.
    const isOrphanGuard = err?.name === 'ConditionalCheckFailedException';
    logger.warn('Per-guild webhook subscription persisted-create rollback', {
      error: err?.message, guildId, webhookId,
      orphan_guard_tripped: isOrphanGuard,
    });
    auditLinkFailure(guildId, LINK_RESULTS.PERSIST_FAILED);
    await rollback;
    return { ok: false, reason: LINK_RESULTS.PERSIST_FAILED };
  }

  // Seed the in-memory cache BEFORE propagation. Propagation runs a
  // full table scan + N parallel sibling updates; a webhook that lands
  // on this replica during that window would otherwise 503/401 until
  // the next 30s tick. Propagation is best-effort by design — the
  // registering replica's correctness shouldn't be gated on it.
  // upsertGuild validates input types; if a future caller-bug feeds
  // in an unexpected shape that the upstream guards missed, we still
  // want the success audit to fire — DDB is authoritative, so a
  // failed in-memory upsert is correctable on the next 30s tick.
  try {
    subs.upsertGuild({ guildId, ownerId: webhookOwnerId, webhookId, webhookSecret: secret });
  } catch (err) {
    logger.warn('subs.upsertGuild rejected (cache will reconcile on next scan)', {
      error: err?.message, guildId,
    });
  }

  const result = { ok: true, action };
  logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED, {
    guild_id: guildId, action,
  });
  // The primary is usable now; propagation remains part of the tracked task.
  onLinked?.(result);

  // Sibling rows under the same owner may hold a pre-rotate secret.
  // Best-effort propagation; scanOnce's updatedAt tiebreaker still
  // picks the freshly-written primary if this fails. Pass
  // excludeGuildId so the primary row (just written above) isn't
  // updated a second time.
  try {
    const propagateResult = await db.propagateGuildWebhookSubscription(webhookOwnerId, {
      webhookId, webhookSecret: secret, excludeGuildId: guildId,
    });
    if (propagateResult.skipped > 0) {
      logger.info('Per-guild webhook secret propagation skipped concurrently changed siblings', {
        guildId, webhookOwnerId, webhookId, ...propagateResult,
      });
    }
    if (propagateResult.failed > 0) {
      // Partial success: some sibling rows were updated, others
      // threw. Their cache entries will pick up the stale secret on
      // the next 30s tick and 401 every inbound webhook until
      // another propagate run converges them. Audit so the
      // CloudWatch alarm fires; the registration itself is still OK.
      logger.warn('Per-guild webhook secret propagation partially failed', {
        guildId, webhookOwnerId, webhookId, ...propagateResult,
      });
      // Distinct event (not REGISTER_FAILED) — the link itself
      // SUCCEEDED for the user; only sibling-row convergence is
      // partial. CloudWatch dashboards on REGISTER_FAILED should
      // stay unambiguous as "link failed for the user."
      logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_PROPAGATE_PARTIAL, {
        guild_id: guildId,
        webhook_owner_id: webhookOwnerId,
        updated: propagateResult.updated,
        failed: propagateResult.failed,
        skipped: propagateResult.skipped,
      });
    }
  } catch (err) {
    logger.warn('Per-guild webhook secret propagation to siblings failed (non-blocking)', {
      error: err?.message, guildId, webhookOwnerId, webhookId,
    });
  }

  return result;
}

// Track accepted work through propagation and rollback. Setup callers can wait
// only for primary confirmation; description tags stay normalized in one place.
const inFlightGuildLinks = new Set();
let guildLinksDraining = false;

function fireAndForgetLinkGuildWebhookSubscription({ guildId, apiKey, via, configuredBy, onLinked }) {
  if (guildLinksDraining) {
    logger.warn('Guild webhook link skipped during shutdown', { guildId });
    auditLinkFailure(guildId || '<missing>', LINK_RESULTS.SHUTTING_DOWN);
    return Promise.resolve({ ok: false, reason: LINK_RESULTS.SHUTTING_DOWN });
  }
  const door = normalizeSetupVia(via);
  if (door === SETUP_VIA.UNKNOWN) {
    try {
      logger.warn('Unrecognized setup door in subscription description; recording via=unknown', { ...describeSetupVia(via), guildId });
    } catch { /* runs after the key write; logging must not fail setup */ }
    // Setup callers also get the store's door warning; this one covers any
    // future caller that links a subscription without writing the key.
  }
  const task = linkGuildWebhookSubscription({
    guildId,
    apiKey,
    onLinked,
    // Same normalization as the setup audit, so both record the same door.
    descriptionContext: `via=${door}, configuredBy=${configuredBy}`,
  }).catch((err) => logger.warn('linkGuildWebhookSubscription contract drift — threw unexpectedly', {
    error: err?.message, guildId,
  }));
  inFlightGuildLinks.add(task);
  task.then(() => inFlightGuildLinks.delete(task), () => inFlightGuildLinks.delete(task));
  return task;
}

async function waitForGuildLinkWork(task, timeoutMs) {
  let timer;
  try {
    return await Promise.race([
      task,
      new Promise(resolve => { timer = setTimeout(() => resolve(undefined), timeoutMs); }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

async function linkGuildWebhookSubscriptionForSetup(args) {
  let confirmLinked;
  const primary = new Promise(resolve => { confirmLinked = resolve; });
  const task = fireAndForgetLinkGuildWebhookSubscription({ ...args, onLinked: confirmLinked });
  // Primary confirmation ends the response wait; the full task keeps draining.
  const result = await waitForGuildLinkWork(Promise.race([primary, task]), config.QURL_WEBHOOK_SETUP_WAIT_MS).catch(() => undefined);
  return result?.ok === true;
}

function stopAcceptingGuildWebhookSubscriptions() {
  guildLinksDraining = true;
}

async function drainGuildWebhookSubscriptions() {
  stopAcceptingGuildWebhookSubscriptions();
  if (inFlightGuildLinks.size === 0) return true;
  const result = await waitForGuildLinkWork(Promise.allSettled([...inFlightGuildLinks]), 10_000);
  if (result === undefined) {
    logger.warn('Guild webhook link shutdown drain timed out', { in_flight: inFlightGuildLinks.size });
    return false;
  }
  return true;
}

module.exports = {
  linkGuildWebhookSubscription,
  fireAndForgetLinkGuildWebhookSubscription,
  linkGuildWebhookSubscriptionForSetup,
  drainGuildWebhookSubscriptions,
  stopAcceptingGuildWebhookSubscriptions,
  LINK_RESULTS,
};
