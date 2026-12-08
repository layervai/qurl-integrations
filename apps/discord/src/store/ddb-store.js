const { nowEpochSeconds } = require('../utils/time');
// store/ddb-store — DynamoDB data layer
//
// Table naming: tables carry the env in their name
// (`qurl-bot-discord-<env>-<kebab-name>`). The env prefix is
// supplied via `DDB_TABLE_PREFIX` and is REQUIRED — there is no
// default. A previous version defaulted to `qurl-bot-discord-prod-`,
// which meant a developer running the bot locally with `STORE_TYPE=
// ddb` and any AWS creds in their shell would silently hit prod
// tables. Failing fast on unset prefix is a one-time onboarding
// inconvenience (set the env in the deployment template) traded for
// eliminating that footgun. The bot task role's IAM policy must
// allow data-plane verbs on the specific table ARNs + GSI ARNs —
// scoping happens infra-side, not here.
//
// App-layer encryption: sensitive fields
// (`guild_configs.qurl_api_key`, `qurl_send_configs.attachment_url`,
// `qurl_send_configs.interaction_token`) are envelope-encrypted via
// `utils/crypto`. Ciphertext is stored as a regular `S` string.
// DDB server-side encryption (AWS-managed aws/dynamodb CMK,
// configured at the table level) is defense-in-
// depth — the primary encryption is the app-layer envelope.
//

const crypto = require('crypto');
const {
  DynamoDBClient,
} = require('@aws-sdk/client-dynamodb');
const {
  DynamoDBDocumentClient,
  GetCommand,
  PutCommand,
  DeleteCommand,
  UpdateCommand,
  QueryCommand,
  ScanCommand,
  BatchGetCommand,
  BatchWriteCommand,
  TransactWriteCommand,
} = require('@aws-sdk/lib-dynamodb');

const { encryptOrPlaintext, encrypt, decrypt } = require('../utils/crypto');
const logger = require('../logger');
const config = require('../config');
const { canonicalJoinedAt, isCurrentGuildInstallation, GUILD_SETUP_REQUIRED_REPLY } = require('../utils/guild-installation');
const { guildSenderKey } = require('../utils/guild-sender-key');
const {
  DM_STATUS,
  AUDIT_EVENTS,
  SETUP_VIA,
  normalizeSetupVia,
  describeSetupVia,
  DDB_TRANSACTION_MAX_ACTIONS,
  ddbSendConfigGuardActionCount,
  ddbSendConfigGuardFitsTransaction,
} = require('../constants');

class SendConfigRevokedError extends Error {
  constructor(sendIds) {
    const ids = Array.isArray(sendIds) ? sendIds : [sendIds].filter(Boolean);
    const label = ids.length === 1 ? `send ${ids[0]}` : 'one or more sends';
    super(`recordQURLSendBatch: ${label} was revoked or no longer matched the sender before recipient rows were saved`);
    this.name = 'SendConfigRevokedError';
    this.code = 'SEND_CONFIG_REVOKED';
    this.sendId = ids.length === 1 ? ids[0] : undefined;
    this.sendIds = ids;
  }
}

function transactionGuardConditionFailed(err, guardCount) {
  // CancellationReasons are positional. recordQURLSendBatch builds guarded
  // transactions with all config guard items first, so only the first
  // guardCount reasons may represent revoked/deleted/sender-mismatch state.
  return err?.name === 'TransactionCanceledException'
    && Array.isArray(err.CancellationReasons)
    && err.CancellationReasons
      .slice(0, guardCount)
      .some(r => r?.Code === 'ConditionalCheckFailed');
}

function transactionConditionFailedSendIds(err, sendIds) {
  const failed = err.CancellationReasons
    .slice(0, sendIds.length)
    .flatMap((reason, index) => (reason?.Code === 'ConditionalCheckFailed' ? [sendIds[index]] : []));
  return failed;
}

function transactionWriteRetryable(err) {
  if (!err || typeof err !== 'object') return false;
  // The SDK retries top-level throttling, but transaction cancellations can
  // surface per-item throughput/conflict reasons as CancellationReasons. Keep
  // this narrow outer loop so those transaction-specific shapes get backoff
  // too, with the same ClientRequestToken reused for idempotency.
  const retryableNames = new Set([
    'ProvisionedThroughputExceededException',
    'RequestLimitExceeded',
    'ThrottlingException',
  ]);
  if (retryableNames.has(err.name)) return true;
  if (err.name !== 'TransactionCanceledException' || !Array.isArray(err.CancellationReasons)) {
    return false;
  }
  const retryableReasonCodes = new Set([
    'ProvisionedThroughputExceeded',
    'ThrottlingError',
    'TransactionConflict',
  ]);
  return err.CancellationReasons.some(r => retryableReasonCodes.has(r?.Code));
}

// Keys match the infra module's table_names output. No default prefix is
// allowed because a local process with AWS credentials could otherwise use
// production tables.
const TABLE_PREFIX = (process.env.DDB_TABLE_PREFIX ?? '').trim();
if (!TABLE_PREFIX) {
  throw new Error('DDB_TABLE_PREFIX is required. Set it to the env-specific prefix (e.g. `qurl-bot-discord-sandbox-` for sandbox, `qurl-bot-discord-prod-` for prod) in the deployment template.');
}
// The prefix is concatenated directly with each table suffix.
if (!TABLE_PREFIX.endsWith('-')) {
  throw new Error(`DDB_TABLE_PREFIX must end with '-' (got '${TABLE_PREFIX}'). The prefix is concatenated with kebab-case table suffixes; a missing dash produces malformed names like '${TABLE_PREFIX}qurl-sends'. Add the trailing '-' in the deployment template.`);
}
const TABLES = Object.freeze({
  qurl_sends: `${TABLE_PREFIX}qurl-sends`,
  qurl_send_configs: `${TABLE_PREFIX}qurl-send-configs`,
  qurl_views: `${TABLE_PREFIX}qurl-views`,
  guild_configs: `${TABLE_PREFIX}guild-configs`,
  credential_lifecycle: `${TABLE_PREFIX}credential-lifecycle`,
});

// No region fallback: a local process must not silently select a production
// region from ambient AWS configuration.
const AWS_REGION = (process.env.AWS_REGION ?? '').trim();
if (!AWS_REGION) {
  throw new Error('AWS_REGION is required. Set it to the env-specific region (e.g. `us-east-2` for sandbox, the matching prod region for prod) in the deployment template.');
}

// Tests and local development can opt into DynamoDB Local. Production rejects
// DDB_TEST_ENDPOINT in config.js before this module loads.
const rawClient = new DynamoDBClient({
  region: AWS_REGION,
  ...(process.env.DDB_TEST_ENDPOINT ? { endpoint: process.env.DDB_TEST_ENDPOINT } : {}),
});
const ddb = DynamoDBDocumentClient.from(rawClient, {
  marshallOptions: {
    // Optional fields must remain absent instead of failing each write.
    removeUndefinedValues: true,
  },
});

// ── Helpers ──

const nowIso = () => new Date().toISOString();

// ── Pending OAuth state tokens ──

// Aggregate counters for the token-gated /metrics endpoint. Both are
// full-table Scans, which is why /health uses healthCheck() instead —
// see the note there. /metrics is rate-limited and bearer-gated, so the
// legacy totals are for deliberate operator scrapes. The consumer-only view
// skips these scans for routine worker-pressure collection.
async function getStats() {
  const [configuredGuilds, totalSends] = await Promise.all([
    countAll(TABLES.guild_configs),
    countAll(TABLES.qurl_sends),
  ]);
  return { configuredGuilds, totalSends };
}

// Paginated `Select: COUNT` scan. DDB Scan with Select=COUNT is
// STILL subject to the 1MB read cap — `res.Count` is the count for
// the current page only, with `LastEvaluatedKey` set when more
// pages exist. A naive single-call ScanCommand silently undercounts
// once the table size pushes past ~1MB worth of items, with no
// error signal. Accumulate Count across pages until LEK is empty.
async function countAll(TableName) {
  let total = 0;
  let ExclusiveStartKey;
  do {
    const res = await ddb.send(new ScanCommand({ TableName, Select: 'COUNT', ExclusiveStartKey,
      // Owner metadata and health sentinels are not configured Discord servers.
      ...(TableName === TABLES.guild_configs ? { FilterExpression: 'attribute_exists(qurl_api_key)' } : {}),
    }));
    total += res.Count || 0;
    ExclusiveStartKey = res.LastEvaluatedKey;
  } while (ExclusiveStartKey);
  return total;
}

// Paginated Query helper. Same shape rationale as scanAll/countAll
// — DDB Query response is capped at 1MB per page regardless of any
// requested Limit, with LastEvaluatedKey set when more pages exist.
// Callers iterating via `Items` directly silently truncate at the
// first page boundary. This helper accumulates all matching items
// across pages.
//
// Pass any QueryCommand input shape; ExclusiveStartKey is threaded
// for you. Don't hand it a Limit unless you also want the per-page
// cap (we use it on the GSI hot path in getRecentSends; the per-
// send recipient queries below intentionally don't set one).
async function queryAll(input, { signal } = {}) {
  const items = [];
  let ExclusiveStartKey;
  do {
    signal?.throwIfAborted();
    const res = await ddb.send(new QueryCommand({ ...input, ExclusiveStartKey }), ...(signal ? [{ abortSignal: signal }] : []));
    items.push(...(res.Items || []));
    ExclusiveStartKey = res.LastEvaluatedKey;
  } while (ExclusiveStartKey);
  return items;
}

async function scanAll(TableName, { consistentRead = false } = {}) {
  const items = [];
  let ExclusiveStartKey;
  do {
    const res = await ddb.send(new ScanCommand({
      TableName,
      ExclusiveStartKey,
      // ConsistentRead doubles RCU cost; the priming/refresh path for
      // the webhook subscription registry uses it because a recent
      // setGuildWebhookSubscription on a sibling replica MUST be
      // visible to this replica's next scan within the
      // SIBLING_LAG_GRACE_MS window. All other scanAll callers use
      // the default eventually-consistent path.
      ConsistentRead: consistentRead || undefined,
    }));
    items.push(...(res.Items || []));
    ExclusiveStartKey = res.LastEvaluatedKey;
  } while (ExclusiveStartKey);
  return items;
}

// ── Badges ──

function validateSendExpiry(expiry) {
  if (expiry !== undefined && (!Number.isSafeInteger(expiry) || expiry <= 0)) {
    throw new TypeError('Link expiry must be positive integer epoch seconds');
  }
}

async function recordQURLSend(send) {
  validateSendExpiry(send.expiresAt);
  await ddb.send(new PutCommand({
    TableName: TABLES.qurl_sends,
    Item: qurlSendBatchItem(send, nowIso()),
  }));
}

// Callers must validate guildSenderKey before minting links for these history rows.
function qurlSendBatchItem(s, createdAt) {
  // qurl_id is sparsely written so an empty/missing value (e.g.
  // a future emit path that doesn't surface it) doesn't pollute
  // the qurl_id-index GSI.
  const Item = {
    send_id: s.sendId,
    recipient_discord_id: s.recipientDiscordId,
    sender_discord_id: s.senderDiscordId,
    resource_id: s.resourceId,
    resource_type: s.resourceType,
    qurl_link: s.qurlLink,
    expires_in: s.expiresIn,
    channel_id: s.channelId,
    target_type: s.targetType,
    dm_status: 'pending',
    created_at: createdAt,
  };
  if (typeof s.qurlId === 'string' && s.qurlId.length > 0) {
    Item.qurl_id = s.qurlId;
  }
  // guild_id: non-key attribute scoping watermark attribution to
  // the minting guild (#1101). Sparse like qurl_id — a legacy /
  // non-guild send omits it. No Terraform change needed (schemaless
  // non-key attr); rides the qurl_id-index GSI for the /qurl detect
  // read (projection = ALL).
  if (typeof s.guildId === 'string' && s.guildId.length > 0) {
    Item.guild_id = s.guildId;
  }
  if (s.expiresAt !== undefined) {
    // TODO(upstream-contract): qurl_sends retains history; this field must not be a TTL.
    Item.expires_at = s.expiresAt;
  }
  Item.guild_sender_id = guildSenderKey(s.guildId === '' ? null : s.guildId ?? null, s.senderDiscordId);
  return Item;
}

class SendRecipientLimitError extends Error {
  constructor(sendId, limit, count) {
    super('This send has reached its recipient capacity');
    this.name = 'SendRecipientLimitError';
    this.code = 'SEND_RECIPIENT_LIMIT';
    this.sendId = sendId;
    this.remaining = Math.max(0, limit - count);
  }
}

async function readSendRecipientCount(sendId, sender, signal) {
  const { Item: row } = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs, Key: { send_id: sendId }, ConsistentRead: true,
    ProjectionExpression: 'sender_discord_id, recipient_count, revoking_at, revoked_at',
  }), { abortSignal: signal });
  if (!row || row.sender_discord_id !== sender || Object.hasOwn(row, 'revoking_at') || Object.hasOwn(row, 'revoked_at')) {
    throw new SendConfigRevokedError(sendId);
  }
  if (!Object.hasOwn(row, 'recipient_count')) return undefined;
  if (!Number.isSafeInteger(row.recipient_count) || row.recipient_count < 0) {
    throw new Error('Send recipient capacity is invalid');
  }
  return row.recipient_count;
}

async function ensureSendRecipientCount(sendId, sender, limit) {
  const signal = AbortSignal.timeout(10_000);
  const existing = await readSendRecipientCount(sendId, sender, signal);
  if (existing !== undefined) return existing;
  let count = 0;
  let key;
  // Legacy rows need one strong count, not a retained array of recipient data.
  // shortcut: stop after 100 pages; migrate larger legacy sends offline.
  for (let page = 0; page < 100; page++) {
    const result = await ddb.send(new QueryCommand({
      TableName: TABLES.qurl_sends, ConsistentRead: true, Select: 'COUNT',
      KeyConditionExpression: 'send_id = :sid', ExpressionAttributeValues: { ':sid': sendId },
      Limit: Math.min(1000, limit - count + 1), ...(key ? { ExclusiveStartKey: key } : {}),
    }), { abortSignal: signal });
    if (!Number.isSafeInteger(result.Count) || result.Count < 0) throw new Error('Send recipient count could not be confirmed');
    count += result.Count;
    key = result.LastEvaluatedKey && Object.keys(result.LastEvaluatedKey).length ? result.LastEvaluatedKey : undefined;
    if (!key || count > limit) break;
  }
  if (key && count <= limit) throw new Error('Legacy send recipient count exceeded its read budget');
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_send_configs, Key: { send_id: sendId },
      UpdateExpression: 'SET recipient_count = :count',
      ConditionExpression: 'sender_discord_id = :sender AND attribute_not_exists(revoking_at) AND attribute_not_exists(revoked_at) AND attribute_not_exists(recipient_count)',
      ExpressionAttributeValues: { ':sender': sender, ':count': count },
    }), { abortSignal: signal });
    return count;
  } catch (err) {
    if (err?.name !== 'ConditionalCheckFailedException') throw err;
    const current = await readSendRecipientCount(sendId, sender, signal);
    if (current === undefined) throw new Error('Send recipient capacity could not be initialized');
    return current;
  }
}

async function recordQURLSendBatch(sends, options = {}) {
  if (!sends || sends.length === 0) return;
  for (const send of sends) validateSendExpiry(send.expiresAt);
  const MAX_RETRIES = 5;
  // Single `now` shared across every batch chunk / guarded transaction of this
  // batch. INTENTIONAL parity with SQLite's transactional insert —
  // every recipient of one send shares one `created_at`, and
  // downstream queries (getRecentSends groups by send_id and uses
  // created_at as the GSI sort key) rely on that. Don't "fix" this
  // to nowIso()-per-chunk: a slow batch under throttle/retry would
  // produce a 100-recipient send with a 2s spread of created_at
  // values, fragmenting the GSI ordering and making a single send
  // look like several distinct events to consumers.
  const now = nowIso();
  const requireSendConfigUnrevoked = options.requireSendConfigUnrevoked === true;
  const maxRecipients = options.maxRecipients;
  if (maxRecipients !== undefined && (!requireSendConfigUnrevoked || !Number.isSafeInteger(maxRecipients) || maxRecipients < 1)) {
    throw new Error('maxRecipients requires a positive safe integer and a guarded send');
  }

  if (!requireSendConfigUnrevoked) {
    // Default path for initial sends: keep the cheaper BatchWriteItem flow.
    // Add Recipients is the only caller with a persisted config row that can
    // be revoked between read and write, so it opts into the guarded
    // transaction path below.
    const CHUNK = 25;
    for (let i = 0; i < sends.length; i += CHUNK) {
      const slice = sends.slice(i, i + CHUNK);
      let requestItems = {
        [TABLES.qurl_sends]: slice.map(s => ({ PutRequest: { Item: qurlSendBatchItem(s, now) } })),
      };
      for (let attempt = 0; attempt <= MAX_RETRIES; attempt++) {
        const res = await ddb.send(new BatchWriteCommand({ RequestItems: requestItems }));
        const unprocessed = res.UnprocessedItems || {};
        const remaining = unprocessed[TABLES.qurl_sends];
        if (!remaining || remaining.length === 0) break;
        if (attempt === MAX_RETRIES) {
          // All attempts exhausted — fail loud rather than silently
          // dropping recipients. Caller's retry policy (workflow-level)
          // decides whether to re-invoke the originating send command.
          throw new Error(`recordQURLSendBatch: ${remaining.length} unprocessed items after ${MAX_RETRIES + 1} attempts`);
        }
        // Exponential backoff: 50ms, 100ms, 200ms, 400ms, 800ms.
        // `.unref()`-equivalent for Promise sleep isn't needed; the
        // await keeps the event loop moving.
        await new Promise(resolve => setTimeout(resolve, 50 * Math.pow(2, attempt)));
        requestItems = unprocessed;
      }
    }
    return;
  }

  // Add Recipients uses one TransactWriteItems call so recipient-row Put(s)
  // are atomically guarded by the send config row's revoking/revoked state. This
  // keeps the extra transaction cost scoped to the path that has the post-read
  // revoke race: if a revoke wins and sets revoking_at before this transaction
  // commits, none of the newly minted recipient rows land. The Add Recipients
  // UI caps at Discord's 25-select limit today, so this should stay far below
  // the 100-action transaction cap. If a future caller exceeds the cap, fail
  // before any DDB write instead of partially committing earlier chunks.
  if (!ddbSendConfigGuardFitsTransaction(sends)) {
    throw new Error(`recordQURLSendBatch: guarded batch exceeds TransactWriteItems action limit (${ddbSendConfigGuardActionCount(sends)} > ${DDB_TRANSACTION_MAX_ACTIONS})`);
  }

  const senderMap = new Map();
  for (const send of sends) {
    const existingSender = senderMap.get(send.sendId);
    if (existingSender !== undefined && existingSender !== send.senderDiscordId) {
      throw new Error(`recordQURLSendBatch: conflicting sender_discord_id for send_id ${send.sendId}`);
    }
    senderMap.set(send.sendId, send.senderDiscordId);
  }

  const sendIds = [...senderMap.keys()];
  const recipientAdds = new Map(sendIds.map(id => [id, sends.filter(row => row.sendId === id).length]));
  if (maxRecipients !== undefined) {
    for (const sendId of sendIds) {
      const count = await ensureSendRecipientCount(sendId, senderMap.get(sendId), maxRecipients);
      if (count > maxRecipients - recipientAdds.get(sendId)) throw new SendRecipientLimitError(sendId, maxRecipients, count);
    }
  }
  // Keep config guards before Puts. The cancellation-reason parser above
  // relies on this guard-first order to map ConditionalCheckFailed reasons
  // back to the send ids that lost the revoke/delete/sender-mismatch race.
  const TransactItems = [
    ...sendIds.map(sendId => {
      const guard = {
        TableName: TABLES.qurl_send_configs, Key: { send_id: sendId },
        ConditionExpression: 'sender_discord_id = :sender AND attribute_not_exists(revoking_at) AND attribute_not_exists(revoked_at)',
        ExpressionAttributeValues: { ':sender': senderMap.get(sendId) },
      };
      if (maxRecipients === undefined) return { ConditionCheck: guard };
      return { Update: {
        ...guard, UpdateExpression: 'ADD recipient_count :adding',
        ConditionExpression: 'sender_discord_id = :sender AND attribute_not_exists(revoking_at) AND attribute_not_exists(revoked_at) AND recipient_count <= :remaining',
        ExpressionAttributeValues: { ...guard.ExpressionAttributeValues,
          ':adding': recipientAdds.get(sendId), ':remaining': maxRecipients - recipientAdds.get(sendId) },
      } };
    }),
    ...sends.map(s => ({
      Put: {
        TableName: TABLES.qurl_sends,
        Item: qurlSendBatchItem(s, now),
        ...(maxRecipients === undefined ? {} : { ConditionExpression: 'attribute_not_exists(recipient_discord_id)' }),
      },
    })),
  ];
  const ClientRequestToken = crypto.randomUUID();
  for (let attempt = 0; attempt <= MAX_RETRIES; attempt++) {
    try {
      await ddb.send(new TransactWriteCommand({ TransactItems, ClientRequestToken }));
      break;
    } catch (err) {
      // Fail closed before considering retries: a ConditionCheck failure on
      // the config guard means revoked/deleted/sender-mismatch state won the
      // race, even if other transaction items also report transient reasons.
      if (transactionGuardConditionFailed(err, sendIds.length)) {
        const failed = transactionConditionFailedSendIds(err, sendIds);
        if (maxRecipients !== undefined) {
          for (const sendId of failed) {
            const count = await readSendRecipientCount(sendId, senderMap.get(sendId), AbortSignal.timeout(3000));
            if (count === undefined) throw new Error('Send recipient capacity could not be confirmed');
            if (count > maxRecipients - recipientAdds.get(sendId)) throw new SendRecipientLimitError(sendId, maxRecipients, count);
          }
        }
        throw new SendConfigRevokedError(failed);
      }
      if (maxRecipients !== undefined && err?.name === 'TransactionCanceledException'
          && err.CancellationReasons?.slice(sendIds.length).some(reason => reason?.Code === 'ConditionalCheckFailed')) {
        throw Object.assign(new Error('A selected recipient already belongs to this send'), { code: 'SEND_RECIPIENT_EXISTS' });
      }
      if (attempt < MAX_RETRIES && transactionWriteRetryable(err)) {
        await new Promise(resolve => setTimeout(resolve, 50 * Math.pow(2, attempt)));
        continue;
      }
      throw err;
    }
  }
}

// ── qURL views (webhook-fed view counter for /qurl send + /qurl map) ──

// 30d TTL on `expires_at` (peer attribute name across every TTL table
// in qurl-bot-ddb), refreshed on every write. Safely past the longest
// monitor lifetime (1h cap) + longest link expiry (7d) + DDB's ~48h
// TTL precision — no monitor will ever read a row about to reap.
const QURL_VIEW_TTL_SECONDS = 30 * 24 * 60 * 60;

// `consumed` is persisted + returned by getQurlViews but not yet
// rendered by the monitor (runTick only checks accessCount > 0).
// Reserved for a future "🔥 N consumed" state on self-destruct sends —
// see commands.js buildStatusMsg for the render site.

// MAX-merge conditional update — first arrival ALWAYS wins; subsequent
// arrivals must be a distinct event AND either advance access_count OR
// flip consumed false → true at the same access_count. The trailing
// false→true consumed clause covers a qurl-service emission shape
// where a follow-on event records the burn without re-bumping the
// counter; without it we'd silently drop that signal.
//
// Asymmetry note: a consumed: true → false flip at the same
// access_count is silently dropped as "dedup" — intentional for
// self-destruct semantics ("once consumed, always consumed"). If
// qurl-service ever needs to un-consume a row, that's a separate
// API contract change.
//
// accessCount must be >=1. The webhook route rejects zero before calling
// this shared store method; keep the store gate too so a future direct
// caller cannot persist a row that the view counter would treat as unseen.
async function recordQurlView({
  qurlId, accessCount, consumed, eventId,
}) {
  if (!qurlId) throw new Error('recordQurlView: qurlId is required');
  if (typeof accessCount !== 'number' || accessCount <= 0) {
    throw new Error(`recordQurlView: accessCount must be a positive number (got ${accessCount})`);
  }
  if (!eventId) throw new Error('recordQurlView: eventId is required for replay protection');
  const nowMs = Date.now();
  const consumedBool = Boolean(consumed);
  try {
    const res = await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_views,
      Key: { qurl_id: qurlId },
      // `consumed` is a DDB reserved keyword — must be aliased via
      // ExpressionAttributeNames or DDB returns ValidationException.
      ConditionExpression:
        'attribute_not_exists(last_event_id) OR ('
        + 'last_event_id <> :eid AND ('
        + 'access_count < :n OR (access_count = :n AND #consumed = :false AND :c = :true)'
        + '))',
      UpdateExpression: 'SET access_count = :n, #consumed = :c, last_event_id = :eid, last_updated = :now, expires_at = :exp',
      ExpressionAttributeNames: { '#consumed': 'consumed' },
      ExpressionAttributeValues: {
        ':n': accessCount,
        ':c': consumedBool,
        ':eid': eventId,
        ':now': new Date(nowMs).toISOString(),
        // DDB silently refuses to expire rows whose TTL attribute isn't
        // a Number — keep this as epoch seconds (integer), not a string.
        ':exp': Math.floor(nowMs / 1000) + QURL_VIEW_TTL_SECONDS,
        ':false': false,
        ':true': true,
      },
      ReturnValues: 'ALL_OLD',
    }));
    const old = res?.Attributes;
    return {
      result: 'recorded',
      firstView: !old || old.access_count === 0,
    };
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException') {
      // Replay (same event_id) OR out-of-order (lower-or-equal count
      // with no consumed flip). Row already reflects a >= state.
      return { result: 'dedup', firstView: false };
    }
    throw err;
  }
}

// Returns a Map<qurl_id, {accessCount, consumed}>. BatchGet caps at 100
// keys per request, so this chunks at 100. That chunking is LOAD-BEARING,
// not defensive: max recipients is QURL_SEND_MAX_RECIPIENTS (default
// 20000), so a full send is up to ⌈N/100⌉ = 200 sequential BatchGets.
// The sender-counter fast-path now renders from fanout-scaled sharded
// counters in this same table, so this BatchGet-all path is not on the
// normal sub-second render path. Periodic monitor reconciliation and legacy
// or incomplete-aggregate fallbacks still read these source facts.
async function getQurlViews(qurlIds, { consistentRead = false } = {}) {
  if (!Array.isArray(qurlIds) || qurlIds.length === 0) return new Map();
  // Drop empties defensively — an empty qurl_id is a collision attractor.
  const keys = [...new Set(qurlIds.filter(Boolean))].map(id => ({ qurl_id: id }));
  if (keys.length === 0) return new Map();
  const CHUNK = 100;
  const MAX_RETRIES = 3;
  let unprocessedKeys = 0;
  const out = new Map();
  const collect = (res) => {
    for (const item of (res.Responses && res.Responses[TABLES.qurl_views]) || []) {
      out.set(item.qurl_id, {
        accessCount: item.access_count || 0,
        consumed: Boolean(item.consumed),
      });
    }
  };
  for (let i = 0; i < keys.length; i += CHUNK) {
    let request = { Keys: keys.slice(i, i + CHUNK), ConsistentRead: consistentRead };
    for (let attempt = 0; attempt <= MAX_RETRIES; attempt++) {
      const res = await ddb.send(new BatchGetCommand({
        RequestItems: { [TABLES.qurl_views]: request },
      }));
      collect(res);
      const unprocessed = res.UnprocessedKeys && res.UnprocessedKeys[TABLES.qurl_views];
      if (!unprocessed?.Keys?.length) break;
      if (attempt === MAX_RETRIES) {
        unprocessedKeys += unprocessed.Keys.length;
        break;
      }
      // Retry only unfinished keys; bounded 50/100/200ms waits per chunk.
      await new Promise(resolve => setTimeout(resolve, 50 * Math.pow(2, attempt)));
      request = { ...unprocessed, ConsistentRead: consistentRead };
    }
  }
  if (unprocessedKeys > 0) {
    logger.warn('qurl view read retries exhausted', { unprocessed_keys: unprocessedKeys });
    throw new Error('qurl view read incomplete after retries');
  }
  return out;
}

async function updateSendDMStatus(sendId, recipientDiscordId, status) {
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_sends,
      Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
      ConditionExpression: 'attribute_exists(send_id)',
      UpdateExpression: 'SET dm_status = :s',
      ExpressionAttributeValues: { ':s': status },
    }));
  } catch (err) {
    if (err?.name !== 'ConditionalCheckFailedException') throw err;
    logger.debug('updateSendDMStatus: recipient row no longer exists');
  }
}

// Coalesces dm_status + DM channel/message refs into one Update so the
// hot dispatch path stays at one DDB write per successful recipient.
async function markSendDMDelivered(sendId, recipientDiscordId, channelId, messageId) {
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_sends,
      Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
      ConditionExpression: 'attribute_exists(send_id)',
      UpdateExpression: 'SET dm_status = :s, dm_channel_id = :c, dm_message_id = :m',
      ExpressionAttributeValues: { ':s': DM_STATUS.SENT, ':c': channelId, ':m': messageId },
    }));
  } catch (err) {
    if (err?.name !== 'ConditionalCheckFailedException') throw err;
    logger.debug('markSendDMDelivered: recipient row no longer exists');
  }
}

// qurl_id-index GSI lookup for the qurl.expired webhook handler.
//
// Uniqueness caveat: DDB does NOT enforce hash-key uniqueness on a
// GSI, so this query returns an array. The write-path invariant is "one qurl_id per
// recipient row" (each /qurl send mint is unique per recipient at
// mintLinksInBatches time), so a healthy table should always return
// length 0 or 1. The handler MUST handle length > 1 defensively
// (log + skip) rather than blind-indexing [0].
//
// `Limit: 2` is a defense-in-depth cap: the handler only needs to
// distinguish 0 / 1 / >1, so bounding the read at 2 prevents a
// pathological duplicate-key explosion (write-path regression
// landing N>>1 rows under one qurl_id) from blowing up RCU on the
// hot path. The `> 1` ambiguous-recipient skip in the handler
// already catches the duplicate case at length=2.
//
// #1101 detect note: /qurl detect applies a same-guild filter to these
// rows, and Limit:2 is safe for it ONLY because a qurl_id belongs to a
// single guild (one mint → one recipient → one guild), so every row a
// qurl_id can return is same-guild and the cap can't truncate away the
// caller's row. If that invariant were ever relaxed (a qurl_id legitimately
// spanning guilds with >2 total rows), Limit:2 could drop the caller's
// same-guild row and yield a false "no match" — revisit the cap then.
//
// Returns the rows (full attributes — GSI projection is ALL so
// dm_channel_id / dm_message_id / expired_edited_at are present).
async function findSendsByQurlId(qurlId) {
  if (typeof qurlId !== 'string' || qurlId.length === 0) return [];
  const res = await ddb.send(new QueryCommand({
    TableName: TABLES.qurl_sends,
    IndexName: 'qurl_id-index',
    KeyConditionExpression: 'qurl_id = :q',
    ExpressionAttributeValues: { ':q': qurlId },
    Limit: 2,
  }));
  return res.Items || [];
}

// Idempotency marker for the qurl.expired DM-edit path. Separate from
// dm_status, which the revoke path uses as a read precondition for
// "is there a DM to edit." Sole idempotency layer for this path (the
// view-counter route's eventId dedup is view-specific and doesn't
// reach the expired handler).
//
// Conditional UpdateItem on attribute_not_exists: first call wins,
// repeats throw ConditionalCheckFailedException which the caller
// reads as "already edited, skip DM PATCH". Returns true on first-
// edit, false if already-edited.
async function markExpiredDMEdited(sendId, recipientDiscordId) {
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_sends,
      Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
      UpdateExpression: 'SET expired_edited_at = :t',
      ConditionExpression: 'attribute_not_exists(expired_edited_at)',
      ExpressionAttributeValues: { ':t': nowIso() },
    }));
    return true;
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException') return false;
    throw err;
  }
}

// Rollback the idempotency marker — only called by the qurl.expired
// handler when editDM reported a TRANSIENT failure (Discord 5xx or
// network throw). Rolling back lets qurl-service's webhook retry
// re-enter the handler and re-attempt the edit cleanly. On a PERMANENT
// failure (`ok:false && expected:true` — recipient blocked the bot /
// deleted the DM) the marker MUST stay so the retry short-circuits.
//
// Best-effort: a throw from this rollback isn't a separate failure
// mode the caller can do anything about — the marker stays, the next
// retry hits `already-edited`, and the missed edit falls back to the
// 8-day S3 lifecycle. We surface the throw so the caller can log it,
// not for control flow.
async function clearExpiredDMEdited(sendId, recipientDiscordId) {
  await ddb.send(new UpdateCommand({
    TableName: TABLES.qurl_sends,
    Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
    UpdateExpression: 'REMOVE expired_edited_at',
  }));
}

// Idempotency marker for the qurl.accessed consumed-flip DM-edit path.
// Separate attribute from expired_edited_at by design: the two flips can
// both legitimately reach the same row (a one-time qURL is consumed,
// THEN its 30m TTL elapses and qurl-service still emits qurl.expired —
// see the EventQurlExpired contract, "fires regardless of prior state").
// Distinct markers let each path short-circuit its own redelivery
// without one suppressing the other, and let the expired handler detect
// "consumed already flipped the DM" via a cheap read of this attribute
// off the row it already fetched (findSendsByQurlId projects ALL).
//
// Same conditional-UpdateItem-on-attribute_not_exists shape as
// markExpiredDMEdited: first call wins, repeats throw
// ConditionalCheckFailedException which the caller reads as
// "already flipped, skip the DM PATCH". Returns true on first-flip,
// false if already-flipped.
async function markConsumedDMEdited(sendId, recipientDiscordId) {
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_sends,
      Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
      UpdateExpression: 'SET consumed_edited_at = :t',
      ConditionExpression: 'attribute_not_exists(consumed_edited_at)',
      ExpressionAttributeValues: { ':t': nowIso() },
    }));
    return true;
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException') return false;
    throw err;
  }
}

// Rollback of the consumed-flip marker — counterpart to
// clearExpiredDMEdited. Only called when editDM reported a TRANSIENT
// failure on the consumed-flip path: rolling the marker back lets a
// REDELIVERED qurl.accessed (or, failing that, the eventual
// qurl.expired backstop — which skips when consumed_edited_at is set)
// re-attempt the flip. On a PERMANENT failure (recipient blocked the
// bot / deleted the DM) the marker MUST stay so a redelivery
// short-circuits.
//
// Best-effort, same contract as clearExpiredDMEdited: a throw here isn't
// a control-flow signal — it means the marker stays, the redelivery (or
// expired backstop) sees it and skips, and the missed flip falls back to
// the qurl.expired edit only if THAT path's marker is also clear. We
// surface the throw so the caller can log it.
async function clearConsumedDMEdited(sendId, recipientDiscordId) {
  await ddb.send(new UpdateCommand({
    TableName: TABLES.qurl_sends,
    Key: { send_id: sendId, recipient_discord_id: recipientDiscordId },
    UpdateExpression: 'REMOVE consumed_edited_at',
  }));
}

// Sender-revoke check for the qurl.expired handler. A send whose
// sender ran /qurl revoke has its DM already edited to "Alice closed
// the door" — re-editing to "Closed N ago" would overwrite that copy
// with a less-specific message and obscure the revoke signal.
//
// Reads qurl_send_configs (the table the revoke state machine writes to).
// Returns true only once revocation finishes. A revoking_at-only row means at
// least one DELETE may have failed and the recipient link may still be live;
// expiry/consumed events must therefore keep their normal DM-edit behavior.
// On a partial revoke this may replace the stronger revoke copy for recipients
// whose links did close. The state is send-level, so preserving truthful access
// status for the unconfirmed recipients takes priority over that cosmetic loss.
// Falsy / missing rows return false so config-less legacy sends still get the
// expiry-edit treatment.
async function isSendRevoked(sendId) {
  if (typeof sendId !== 'string' || sendId.length === 0) return false;
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
  }));
  return Boolean(res.Item?.revoked_at);
}

async function getRecentSends(senderDiscordId, limit = 10, guildId) {
  if (!Number.isInteger(limit) || limit <= 0) {
    throw new TypeError('getRecentSends: limit must be a positive integer');
  }
  if (guildId !== undefined && (typeof guildId !== 'string' || guildId.length === 0)) {
    throw new TypeError('getRecentSends: guildId must be a non-empty string');
  }
  // This is the revoke-menu query (handleRevoke is its only production
  // caller). Its result deliberately prioritizes retryable revocations over
  // global newest-first ordering, including when a one-slot caller is used.
  // SQL did a LEFT JOIN on qurl_send_configs + GROUP BY send_id to
  // produce one row per send with per-send metadata. DDB: query the
  // sender's recent send_ids via the GSI to build the UNIQUE set of
  // recent sends (limit*3 overfetch for revoked-filter headroom),
  // then do a per-send Query to compute the accurate
  // recipient_count / delivered_count (the GSI result may truncate
  // if one send has many recipients). Then Promise.all the config
  // fetches. Bounded fanout at ~10 queries + 10 gets.
  // Paginate the GSI until we've collected `limit * 2` unique
  // send_ids (2x for revoked-filter headroom) OR the GSI is
  // exhausted. Fixed-Limit overfetch would starve older sends if a
  // single recent send has many recipients — their rows fill the
  // window and push older distinct sends past the limit. Paginating
  // until `limit * 2` unique send_ids collected avoids that
  // starvation. Capped at 10 pagination rounds to bound worst-case
  // cost when a sender has hundreds of recent sends.
  // GSI projection requirement: this Query reads `resource_type`,
  // `target_type`, `channel_id`, `guild_id`, `expires_in`, `created_at` directly
  // off the returned rows (see metaBySendId usage below). That only
  // works because `sender_discord_id-created_at-index` is declared
  // with `projection_type = "ALL"` in the qurl-bot-ddb terraform
  // module (modules/qurl-bot-ddb/main.tf — search for the GSI block
  // on the `qurl_sends` table). If that ever narrows to KEYS_ONLY
  // or INCLUDE without these attrs, those fields silently become
  // `undefined` at runtime — unit tests won't catch it because the
  // mock returns full rows. Cross-repo invariant; flag both sides
  // if you change either.
  const metaBySendId = new Map();
  const sendIdOrder = [];
  let ExclusiveStartKey;
  const MAX_GSI_PAGES = 10;
  const TARGET_UNIQUE_SENDS = limit * 2;
  // Per-page GSI Limit: caps RCU on the hot path. Without it, a
  // sender whose latest send fanned out to 1000 recipients reads
  // ALL 1000 rows (1MB / 8KB-ish per row → up to ~125 RCU
  // amortized per page) every time the user runs /qurl history,
  // even though the function only needs `TARGET_UNIQUE_SENDS`
  // distinct send_ids. 100 is a comfortable upper bound on
  // recipients-per-typical-send while still letting up-to-100
  // distinct sends land in a single page on senders who use the
  // command for many small sends. Pagination already handles the
  // case where one page isn't enough.
  const GSI_PAGE_LIMIT = 100;
  for (let page = 0; page < MAX_GSI_PAGES && sendIdOrder.length < TARGET_UNIQUE_SENDS; page++) {
    const sendsRes = await ddb.send(new QueryCommand({
      TableName: TABLES.qurl_sends,
      IndexName: 'sender_discord_id-created_at-index',
      KeyConditionExpression: 'sender_discord_id = :s',
      ExpressionAttributeValues: { ':s': senderDiscordId },
      ScanIndexForward: false,
      Limit: GSI_PAGE_LIMIT,
      ExclusiveStartKey,
    }));
    // Why first-seen-wins (no overwrite branch): the GSI is queried
    // with ScanIndexForward: false, so DDB returns rows in
    // descending created_at order. The first row we see for a given
    // send_id IS the newest, and any later row in the same send is
    // strictly older. An overwrite-on-newer branch would be dead
    // code under that ordering. If a future change ever flips
    // ScanIndexForward to true, revisit this — first-seen would
    // become oldest-wins which isn't what we want.
    for (const row of sendsRes.Items || []) {
      // Missing guild scope also stays hidden; never infer ownership for legacy rows.
      // Filter before counting unique sends so other guilds cannot fill the menu.
      if (guildId !== undefined && row.guild_id !== guildId) continue;
      if (!metaBySendId.has(row.send_id)) {
        sendIdOrder.push(row.send_id);
        metaBySendId.set(row.send_id, row);
      }
    }
    ExclusiveStartKey = sendsRes.LastEvaluatedKey;
    if (!ExclusiveStartKey) break;
  }

  // Parallel fetch: per-send recipient query + per-send config
  // getItem. Query on the BASE table (pk=send_id) returns every
  // recipient for that send, so counts are exact.
  //
  // Pagination matters here: a single send fanning out to thousands
  // of recipients (or shorter rows but >1MB total) would silently
  // truncate at one DDB page if we used a bare QueryCommand, and
  // recipient_count / delivered_count would under-report. queryAll
  // threads LastEvaluatedKey across pages so the count is exact
  // regardless of fan-out size.
  const [allRecipients, allConfigs] = await Promise.all([
    Promise.all(sendIdOrder.map(id => queryAll({
      TableName: TABLES.qurl_sends,
      KeyConditionExpression: 'send_id = :sid',
      ExpressionAttributeValues: { ':sid': id },
    }))),
    Promise.all(sendIdOrder.map(id => ddb.send(new GetCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: id },
    })))),
  ]);

  const rows = [];
  for (let i = 0; i < sendIdOrder.length; i++) {
    const sendId = sendIdOrder[i];
    const meta = metaBySendId.get(sendId);
    const recipients = allRecipients[i] || [];
    const cfg = allConfigs[i].Item;
    // revoking_at intentionally remains selectable: it means at least one
    // prior DELETE failed and the operator must be able to retry. Only the
    // fully finalized revoked_at state removes the send from the menu.
    // TODO(#1376): add an audited operator-dismissed state for permanently
    // unrecoverable rows so they do not occupy the bounded menu forever.
    if (cfg && cfg.revoked_at) continue;
    const recipientCount = recipients.length;
    const deliveredCount = recipients.filter(r => r.dm_status === 'sent').length;
    rows.push({
      send_id: sendId,
      resource_type: meta.resource_type,
      target_type: meta.target_type,
      channel_id: meta.channel_id,
      expires_in: meta.expires_in,
      created_at: meta.created_at,
      recipient_count: recipientCount,
      delivered_count: deliveredCount,
      attachment_name: cfg?.attachment_name,
      location_name: cfg?.location_name,
      personal_message: cfg?.personal_message,
      revocation_pending: Boolean(cfg?.revoking_at),
    });
  }
  // Pending revocations are urgent, but permanently-unconfirmable rows must
  // not dominate the bounded Discord menu. When both kinds exist, reserve at
  // least half the slots for live sends. A one-slot caller keeps the pending
  // send because it is the only path to retry the in-progress destructive
  // operation. #1376 tracks an explicit audited dismissal path.
  const newestFirst = (a, b) => (b.created_at || '').localeCompare(a.created_at || '');
  const pending = rows.filter(row => row.revocation_pending).sort(newestFirst);
  const live = rows.filter(row => !row.revocation_pending).sort(newestFirst);
  if (pending.length === 0) return live.slice(0, limit);
  if (live.length === 0) return pending.slice(0, limit);
  if (limit === 1) return pending.slice(0, 1);
  const pendingLimit = Math.max(1, Math.floor(limit / 2));
  const selectedPending = pending.slice(0, pendingLimit);
  const selectedLive = live.slice(0, limit - selectedPending.length);
  const backfillCount = limit - selectedPending.length - selectedLive.length;
  return [
    ...selectedPending,
    ...selectedLive,
    ...pending.slice(selectedPending.length, selectedPending.length + backfillCount),
  ];
}

function hasSenderIdentity(value) {
  return typeof value === 'string' && value.trim().length > 0;
}

async function flipRevokedAt(sendId, senderDiscordId, { signal } = {}) {
  signal?.throwIfAborted();
  // Sets revoked_at on an existing config row, owner-scoped, with
  // idempotent CCFE swallow. Used by both the normal markSendRevoked
  // path AND the legacy-CCFE recovery path (when a non-revoke writer
  // raced us into inserting a config row mid-flight).
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      UpdateExpression: 'SET revoked_at = :t REMOVE revoking_at',
      ExpressionAttributeValues: {
        ':t': nowIso(),
        ':s': senderDiscordId,
      },
      ConditionExpression: 'sender_discord_id = :s AND attribute_not_exists(revoked_at)',
    }), ...(signal ? [{ abortSignal: signal }] : []));
    return true;
  } catch (err) {
    if (err.name !== 'ConditionalCheckFailedException') throw err;
    // Distinguish an idempotent same-owner revoke from a rejected/missing
    // row. Callers must never report finalization unless the durable state is
    // positively confirmed.
    const res = await ddb.send(new GetCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      ConsistentRead: true,
    }), ...(signal ? [{ abortSignal: signal }] : []));
    return res.Item?.sender_discord_id === senderDiscordId && Boolean(res.Item.revoked_at);
  }
}

async function flipRevokingAt(sendId, senderDiscordId, { signal } = {}) {
  signal?.throwIfAborted();
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      UpdateExpression: 'SET revoking_at = if_not_exists(revoking_at, :t)',
      ExpressionAttributeValues: {
        ':t': nowIso(),
        ':s': senderDiscordId,
      },
      ConditionExpression: 'sender_discord_id = :s AND attribute_not_exists(revoked_at)',
    }), ...(signal ? [{ abortSignal: signal }] : []));
    return true;
  } catch (err) {
    if (err.name !== 'ConditionalCheckFailedException') throw err;
    // A concurrent writer may have finalized the send or inserted a
    // different owner's config row. Verify the durable barrier instead of
    // assuming the failed conditional write established it.
    const res = await ddb.send(new GetCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      ConsistentRead: true,
    }), ...(signal ? [{ abortSignal: signal }] : []));
    if (!res.Item) return false;
    return res.Item.sender_discord_id === senderDiscordId
      && Boolean(res.Item.revoking_at)
      && !res.Item.revoked_at;
  }
}

async function markSendRevoking(sendId, senderDiscordId, { signal } = {}) {
  signal?.throwIfAborted();
  if (!hasSenderIdentity(senderDiscordId)) return false;
  const cfgRes = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    ConsistentRead: true,
  }), ...(signal ? [{ abortSignal: signal }] : []));
  if (cfgRes.Item) {
    if (!hasSenderIdentity(cfgRes.Item.sender_discord_id)) {
      logger.warn('markSendRevoking rejected config without sender identity', { sendId });
      return false;
    }
    if (cfgRes.Item.sender_discord_id !== senderDiscordId) return false;
    if (cfgRes.Item.revoked_at) return false;
    if (cfgRes.Item.revoking_at) return true;
    return flipRevokingAt(sendId, senderDiscordId, { signal });
  }

  const legacyItems = await queryAll({
    TableName: TABLES.qurl_sends,
    ConsistentRead: true,
    KeyConditionExpression: 'send_id = :sid',
    FilterExpression: 'sender_discord_id = :s',
    ExpressionAttributeValues: { ':sid': sendId, ':s': senderDiscordId },
  }, { signal });
  if (legacyItems.length === 0) return false;
  const legacy = legacyItems[0];
  try {
    await ddb.send(new PutCommand({
      TableName: TABLES.qurl_send_configs,
      Item: {
        send_id: sendId,
        sender_discord_id: senderDiscordId,
        resource_type: legacy.resource_type,
        expires_in: legacy.expires_in || '24h',
        attachment_name: legacy.attachment_name,
        location_name: legacy.location_name,
        personal_message: legacy.personal_message,
        revoking_at: nowIso(),
        created_at: legacy.created_at || nowIso(),
      },
      ConditionExpression: 'attribute_not_exists(send_id)',
    }), ...(signal ? [{ abortSignal: signal }] : []));
    return true;
  } catch (err) {
    if (err.name !== 'ConditionalCheckFailedException') throw err;
    return flipRevokingAt(sendId, senderDiscordId, { signal });
  }
}

async function markSendRevoked(sendId, senderDiscordId, { signal } = {}) {
  signal?.throwIfAborted();
  // Two-branch logic:
  // (a) Normal path: config row exists — flip revoked_at.
  // (b) Legacy path: config row doesn't exist — insert minimal row. Current
  // revokeAllLinks establishes markSendRevoking first, but keep this branch for
  // direct store callers during mixed-version rollout/backward compatibility.
  // Scoped to senderDiscordId for defense-in-depth.
  if (!hasSenderIdentity(senderDiscordId)) return false;
  const cfgRes = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    ConsistentRead: true,
  }), ...(signal ? [{ abortSignal: signal }] : []));
  if (cfgRes.Item) {
    if (!hasSenderIdentity(cfgRes.Item.sender_discord_id)) {
      logger.warn('markSendRevoked rejected config without sender identity', { sendId });
      return false;
    }
    if (cfgRes.Item.sender_discord_id !== senderDiscordId) return false; // ownership check
    if (cfgRes.Item.revoked_at) return true; // idempotent, durable state confirmed
    return flipRevokedAt(sendId, senderDiscordId, { signal });
  }

  // Legacy — look up qurl_sends row, insert minimal config with revoked_at.
  // No `Limit: 1`: DDB applies Limit BEFORE FilterExpression, so the
  // first server-side row gets read and the filter on
  // sender_discord_id is then applied to that single row. Today every
  // recipient row of a given send_id shares one sender_discord_id (per
  // recordQURLSend / recordQURLSendBatch invariants), so a Limit:1
  // would be safe — but a future migration / manual repair / partial
  // write that violated the invariant would silently miss the
  // matching row and the revoke would no-op. Dropping the Limit makes
  // the lookup robust regardless of the partition layout. The partition is
  // bounded by recipient count, and queryAll follows every filtered page.
  const legacyItems = await queryAll({
    TableName: TABLES.qurl_sends,
    ConsistentRead: true,
    KeyConditionExpression: 'send_id = :sid',
    FilterExpression: 'sender_discord_id = :s',
    ExpressionAttributeValues: { ':sid': sendId, ':s': senderDiscordId },
  }, { signal });
  if (legacyItems.length === 0) return false;
  const legacy = legacyItems[0];
  try {
    await ddb.send(new PutCommand({
      TableName: TABLES.qurl_send_configs,
      Item: {
        send_id: sendId,
        sender_discord_id: senderDiscordId,
        resource_type: legacy.resource_type,
        expires_in: legacy.expires_in || '24h',
        revoked_at: nowIso(),
        created_at: nowIso(),
      },
      ConditionExpression: 'attribute_not_exists(send_id)',
    }), ...(signal ? [{ abortSignal: signal }] : []));
    return true;
  } catch (err) {
    if (err.name !== 'ConditionalCheckFailedException') throw err;
    // Race: between the GetCommand at the top of this function
    // (which saw no config row) and this Put, SOMEONE inserted a
    // config row. Three possibilities:
    //   - Another markSendRevoked beat us — the row is revoked,
    //     no action needed.
    //   - saveSendConfig (or any non-revoke writer) inserted a
    //     config without revoked_at. The previous version
    //     swallowed the CCFE and returned, silently losing this
    //     revoke intent. Now we fall through to flipRevokedAt
    //     which Updates revoked_at on the existing row (with the
    //     same owner-scoped + attribute_not_exists guard the
    //     primary path uses).
    //   - A racing markSendRevoked AND a non-revoke writer
    //     interleave: flipRevokedAt's CCFE re-read confirms the
    //     "already revoked" case idempotently.
    return flipRevokedAt(sendId, senderDiscordId, { signal });
  }
}

async function saveSendConfig({
  sendId, senderDiscordId, resourceType, connectorResourceId, actualUrl,
  expiresIn, personalMessage, locationName, attachmentName,
  attachmentContentType, attachmentUrl, selfDestructSeconds, recipientCount,
}) {
  if (recipientCount !== undefined && (!Number.isSafeInteger(recipientCount) || recipientCount < 0)) {
    throw new Error('recipientCount must be a non-negative safe integer');
  }
  const encryptedUrl = attachmentUrl ? encryptOrPlaintext(attachmentUrl) : null;
  await ddb.send(new PutCommand({
    TableName: TABLES.qurl_send_configs,
    // A replay must not reset capacity or remove a revoke barrier.
    ConditionExpression: 'attribute_not_exists(send_id)',
    Item: {
      send_id: sendId,
      sender_discord_id: senderDiscordId,
      resource_type: resourceType,
      connector_resource_id: connectorResourceId,
      actual_url: actualUrl,
      expires_in: expiresIn,
      personal_message: personalMessage,
      location_name: locationName,
      attachment_name: attachmentName,
      attachment_content_type: attachmentContentType ?? null,
      attachment_url: encryptedUrl,
      self_destruct_seconds: selfDestructSeconds ?? null,
      ...(recipientCount === undefined ? {} : { recipient_count: recipientCount }),
      // The view-counter render state (interaction_token, expected_count,
      // confirm_base_msg, confirm_expires_at, confirm_qurl_ids) is written
      // SEPARATELY by saveSendConfirmState AFTER the initial editReply —
      // saveSendConfig runs earlier (before the token / confirmMsg /
      // delivered exist), so it deliberately carries none of those fields.
      created_at: nowIso(),
    },
  }));
}

async function getSendConfig(sendId, senderDiscordId, { signal } = {}) {
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    // Sender-control reads must observe the current revoke fence.
    ConsistentRead: true,
  }), ...(signal ? [{ abortSignal: signal }] : []));
  const row = res.Item;
  if (!row) return row;
  if (row.sender_discord_id !== senderDiscordId) return undefined; // ownership check
  // SECURITY: never hand the SENSITIVE interaction_token back in the
  // full-row return. PR-B persists that live ~15-min bearer cred onto
  // THIS row, but getSendConfig's callers (handleAddRecipients, the
  // status card) only read scalar config fields — they never need the
  // token, and returning it risks a caller logging/audit-shipping/error-
  // dumping the whole config object and leaking the cred. The fast-path
  // reads the token via getSendRenderState (which is the ONLY return
  // shape that intentionally carries it, and its sole caller logs only
  // scalars). Strip it here so the full-row getter is token-free.
  // Same destructure-and-omit idiom as getGuildConfig's qurl_api_key strip
  // (the `_drop` throwaway matches that precedent + the `_`-prefix
  // no-unused-vars convention).
  const { interaction_token: _drop, ...safe } = row;
  return safe.attachment_url
    ? { ...safe, attachment_url: decrypt(safe.attachment_url) }
    : safe;
}

// View-counter render state for the cross-replica fast-path (PR-B).
// Returns ONLY the fields the off-monitor renderer needs to rebuild +
// edit the sender's confirmation — NOT the full row — so the SENSITIVE
// interaction_token never leaks into a logged/returned shape by accident
// (the token is read directly by PR-B's editReply call, not surfaced
// here). Keyed by send_id alone: unlike getSendConfig there is NO
// sender_discord_id ownership filter, because PR-B's webhook path has no
// Discord sender context — the send_id (an unguessable UUID minted
// server-side) is the only key it carries. Returns null when no row
// exists (legacy send predating render-state persistence, or a
// saveSendConfig that failed — both leave the fast-path inert and the
// in-memory monitor as the sole renderer).
//
// `viewedCount` is the legacy single-row aggregate retained only as a
// rollout floor for rows created before the sharded counter path below.
// The new path seeds it at send time but never increments it. New
// fast-path renders sum qurl_views counter shards instead of BatchGetting
// every qurl_id or hot-writing qurl_send_configs. The `lastRenderedCount`
// field remains the commit-after-edit floor: the sharded total can run
// ahead when a view records but the Discord edit is coalesced or fails.
//
// `fastPathOff` disarms token edits after revoke, window close or add-degrade.
// It does not describe display liveness: polling may still own a bare display.
// shortcut: retain the legacy read until old rows migrate (#875); this table has no TTL.
// `qurlIds` is an optional inline cache
// of minted qurl_ids for small sends; large sends deliberately store []
// so the row stays well below DDB's item limit and the rare fallback reads
// recipient rows via getSendItems instead.
//
// EXPIRY SELF-DEFENSE: the qurl_send_configs table has no DDB TTL on
// confirm_expires_at yet (that needs a qurl-bot-ddb terraform change —
// see saveSendConfirmState). So the bot enforces the token's lifetime
// itself: once `now > confirm_expires_at` we treat the render state as
// absent (return null), so the fast-path stops trusting an
// interaction_token past its ~15-min Discord TTL regardless of whether
// the row has been physically reaped. This decouples the feature from
// the cross-repo TTL change — at worst a dead token lingers at rest, but
// the bot never reads it.
async function getSendRenderState(sendId) {
  if (typeof sendId !== 'string' || sendId.length === 0) return null;
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    ConsistentRead: true,
  }));
  const row = res.Item;
  if (!row) return null;
  // Past the confirm window the interaction token is dead (Discord
  // rejects it); treat the whole render state as absent so the fast-path
  // skips and the poll backstop is the sole renderer.
  if (typeof row.confirm_expires_at === 'number' && nowEpochSeconds() > row.confirm_expires_at) {
    return null;
  }
  return {
    // SENSITIVE: a live Discord bearer cred (~15 min). NEVER log this
    // value — callers use it only as the editReply credential.
    interactionToken: row.interaction_token ? decrypt(row.interaction_token) : null,
    interactionAppId: row.interaction_app_id ?? null,
    expectedCount: row.expected_count ?? 0,
    viewedCount: typeof row.viewed_count === 'number' ? row.viewed_count : null,
    lastRenderedCount: row.last_rendered_count ?? 0,
    // Epoch MS of the last confirmed fast-path edit (0 if never). The
    // webhook fast-path leading-edge-debounces on this: skip the edit
    // when Date.now() - lastRenderedAt < QURL_VIEW_COUNTER_COALESCE_MS.
    // MS (not the seconds confirm_expires_at uses) because the cooldown
    // is sub-second — seconds granularity would be too coarse to bound a
    // sub-second burst. Written alongside last_rendered_count in the
    // SAME conditional UpdateItem (commit-after-edit), so it only
    // advances when an edit actually landed.
    lastRenderedAt: row.last_rendered_at ?? 0,
    baseMsg: row.confirm_base_msg ?? undefined,
    qurlIds: Array.isArray(row.confirm_qurl_ids) ? row.confirm_qurl_ids : [],
    // revoking_at is intent, not completion: a failed DELETE may leave links
    // live, so view updates must continue until revoked_at is confirmed.
    fastPathOff: Boolean(row.revoked_at) || row.confirm_fast_path_off === true || row.confirm_terminal === true,
  };
}

const SEND_VIEW_COUNTER_MAX_SHARDS = 64;
// Keep the existing shard layout across rolling workers. Transactional
// increments use two write phases; this target is not a throughput guarantee.
const SEND_VIEW_COUNTER_TARGET_WRITES_PER_SHARD = 500;
const SEND_VIEW_COUNTER_PREFIX = '__send_view_count__';
// Keep the optional inline qurl_id cache comfortably below DynamoDB's
// 400KB item limit. Larger sends fall back to getSendItems when the
// sharded aggregate is unavailable; normal renders use the aggregate.
const SEND_CONFIRM_QURL_IDS_INLINE_LIMIT = 1000;

function normalizeConfirmQurlIdsForInlineCache(qurlIds) {
  if (qurlIds === undefined) return undefined;
  if (!Array.isArray(qurlIds)) return [];
  const ids = qurlIds.filter(id => typeof id === 'string' && id.length > 0);
  return ids.length <= SEND_CONFIRM_QURL_IDS_INLINE_LIMIT ? ids : [];
}

function sendViewedCountShardCount(expectedCount) {
  // Invalid/legacy expected_count falls back to the one-shard floor. The
  // persisted value should be positive and only grow; choosing the floor keeps
  // later repaired reads a superset of earlier writes.
  // A view racing a /qurl add re-persist can briefly read the old shard count;
  // that can undercount newer wider-shard writes until the next strong render
  // state read or poll backstop, but the monotonic floor prevents regression.
  const count = Number.isSafeInteger(expectedCount) && expectedCount > 0
    ? expectedCount
    : 1;
  const needed = Math.ceil(count / SEND_VIEW_COUNTER_TARGET_WRITES_PER_SHARD);
  let shards = 1;
  while (shards < needed && shards < SEND_VIEW_COUNTER_MAX_SHARDS) shards *= 2;
  return shards;
}

function sendViewedCountShard(qurlId, shardCount) {
  return crypto.createHash('sha256').update(String(qurlId)).digest()[0] % shardCount;
}

function sendViewedCountKey(sendId, shard) {
  return `${SEND_VIEW_COUNTER_PREFIX}${sendId}#${String(shard).padStart(2, '0')}`;
}

function sendViewedCountKeys(sendId, shardCount) {
  return Array.from({ length: shardCount }, (_, shard) => ({
    qurl_id: sendViewedCountKey(sendId, shard),
  }));
}

// First-view aggregate for the sender counter. This deliberately lives in
// qurl_views as synthetic counter rows per send, not on the single
// qurl_send_configs row. Small sends use one shard; high-fanout sends
// scale up to 64 shards so a 20k-recipient burst spreads writes instead
// of funnelling every first view through one hot item. /qurl add only
// grows expected_count, so later renders that read more shards still
// include earlier counts written to the lower shard range.
async function incrementSendViewedCount(sendId, qurlId, expectedCount) {
  if (!sendId) throw new Error('incrementSendViewedCount: sendId is required');
  if (!qurlId) throw new Error('incrementSendViewedCount: qurlId is required');
  const shardCount = sendViewedCountShardCount(expectedCount);
  const shard = sendViewedCountShard(qurlId, shardCount);
  const command = new TransactWriteCommand({
    // One token per logical increment makes SDK retries safe after a lost response.
    ClientRequestToken: crypto.randomUUID(),
    TransactItems: [{
      Update: {
        TableName: TABLES.qurl_views,
        Key: { qurl_id: sendViewedCountKey(sendId, shard) },
        UpdateExpression: 'SET send_id = :sid, counter_shard = :shard, expires_at = :exp ADD viewed_count :one',
        ExpressionAttributeValues: {
          ':sid': sendId,
          ':shard': shard,
          ':exp': nowEpochSeconds() + QURL_VIEW_TTL_SECONDS,
          ':one': 1,
        },
      },
    }],
  });
  const signal = AbortSignal.timeout(3000);
  for (let attempt = 0; ; attempt++) {
    signal.throwIfAborted();
    try {
      await ddb.send(command, { abortSignal: signal });
      return;
    } catch (err) {
      const conflict = err.name === 'TransactionConflictException'
        || (err.name === 'TransactionCanceledException'
          && err.CancellationReasons?.some(reason => reason.Code === 'TransactionConflict'));
      if (!conflict || signal.aborted || attempt >= 6) throw err;
      // Preserve the command/token through contention retries and ambiguous SDK responses.
      await new Promise(resolve => setTimeout(resolve, Math.min(250, 25 * 2 ** attempt) * (0.5 + Math.random())));
    }
  }
}

async function getSendViewedCount(sendId, expectedCount) {
  if (!sendId) throw new Error('getSendViewedCount: sendId is required');
  const keys = sendViewedCountKeys(sendId, sendViewedCountShardCount(expectedCount));
  const res = await ddb.send(new BatchGetCommand({
    RequestItems: { [TABLES.qurl_views]: { Keys: keys, ConsistentRead: true } },
  }));
  let total = 0;
  let found = false;
  const collect = (batch) => {
    for (const item of (batch.Responses && batch.Responses[TABLES.qurl_views]) || []) {
      if (!Number.isSafeInteger(item.viewed_count) || item.viewed_count < 0) {
        throw new Error('send viewed count shard is invalid');
      }
      found = true;
      total += item.viewed_count;
    }
  };
  collect(res);
  const unprocessed = res.UnprocessedKeys && res.UnprocessedKeys[TABLES.qurl_views];
  if (unprocessed && unprocessed.Keys && unprocessed.Keys.length > 0) {
    // A partial retry is unavailable, never a complete count. Callers fall
    // back to source facts when this bounded read fails.
    const retry = await ddb.send(new BatchGetCommand({
      RequestItems: { [TABLES.qurl_views]: { ...unprocessed, ConsistentRead: true } },
    }));
    collect(retry);
    if (retry.UnprocessedKeys?.[TABLES.qurl_views]?.Keys?.length > 0) {
      throw new Error('send viewed count read incomplete after retry');
    }
  }
  if (!found || !Number.isSafeInteger(total)) throw new Error('send viewed count aggregate unavailable');
  return total;
}

// Strong, token-free read of the displayed counter floor. The poll renderer
// uses this to avoid rendering below a fast-path edit that already advanced
// last_rendered_count on another replica.
async function getSendRenderedCount(sendId) {
  if (!sendId) return null;
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    ProjectionExpression: 'last_rendered_count',
    ConsistentRead: true,
  }));
  const n = res.Item?.last_rendered_count;
  return Number.isSafeInteger(n) && n >= 0 ? n : null;
}

// Monotonic AFTER-edit commit for the view counter (PR-B calls this
// ONLY after a Discord edit confirmed the new count is displayed).
// Conditional UpdateItem: SET last_rendered_count = :n guarded by
// "never set yet OR strictly less than :n", so two replicas racing to
// advance the same send can't move the displayed count backwards —
// whichever confirms the higher count wins, the loser CCFEs. Returns
// true when this call advanced the count, false on
// ConditionalCheckFailedException (a concurrent/stale advance — the
// caller treats it as "someone already showed an equal-or-higher count,
// nothing to do"). Same CCFE-as-control-flow shape as
// markExpiredDMEdited / flipRevokedAt.
//
// COALESCING: last_rendered_at (epoch MS) is stamped in the SAME
// successful conditional write as last_rendered_count. If another replica
// already committed an equal-or-higher count, the whole write CCFEs and
// that winning replica's timestamp is the debounce clock. The FAILURE path
// stamps the clock alone via touchRenderedAt (below), so retry storms still
// coalesce without claiming a count was displayed.
async function tryAdvanceRenderedCount(sendId, n) {
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      UpdateExpression: 'SET last_rendered_count = :n, last_rendered_at = :now',
      ConditionExpression: 'attribute_not_exists(last_rendered_count) OR last_rendered_count < :n',
      ExpressionAttributeValues: { ':n': n, ':now': Date.now() },
    }));
    return true;
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException') return false;
    throw err;
  }
}

// FAILURE-PATH debounce stamp: refresh the coalesce clock WITHOUT touching
// the count, called when an edit ATTEMPT completed but did NOT confirm
// (fast-path r.ok === false). Unconditional SET — no count guard, because
// the whole point is to arm the cooldown even though nothing was
// displayed. Keeps a high-fan-out burst from re-attempting one PATCH per
// view during a transient Discord edit outage; the count floor is left
// untouched so the poll backstop still self-heals the display. Best-
// effort: the fast-path swallows a throw (the poll covers the miss).
async function touchRenderedAt(sendId) {
  await ddb.send(new UpdateCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    UpdateExpression: 'SET last_rendered_at = :now',
    ExpressionAttributeValues: { ':now': Date.now() },
  }));
}

// Distributed leading-edge debounce claim. Unlike tryAdvanceRenderedCount,
// this does NOT claim the count moved; it only stamps the shared edit-attempt
// clock when the previous attempt is outside the coalesce window. That turns
// a cross-replica burst into one Discord PATCH per send/window instead of one
// per replica/window, while preserving the commit-after-edit count invariant.
async function tryClaimRenderAttempt(sendId, staleBeforeMs) {
  if (!sendId) return false;
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.qurl_send_configs,
      Key: { send_id: sendId },
      UpdateExpression: 'SET last_rendered_at = :now',
      ConditionExpression: 'attribute_not_exists(last_rendered_at) OR last_rendered_at <= :cutoff',
      ExpressionAttributeValues: { ':now': Date.now(), ':cutoff': staleBeforeMs },
    }));
    return true;
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException') return false;
    throw err;
  }
}

// Sticky fast-path kill-switch. Revoke/window-close use it for frozen
// displays; mid-life /qurl add degrade uses it for an alive-but-bare poll
// display. New code that needs display liveness must add its own signal,
// not infer it from confirm_fast_path_off.
// shortcut: dual-write the legacy flag until every deployed replica reads the new flag (#875).
async function markConfirmFastPathOff(sendId) {
  await ddb.send(new UpdateCommand({
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    UpdateExpression: 'SET confirm_fast_path_off = :t, confirm_terminal = :t',
    ExpressionAttributeValues: { ':t': true },
  }));
}

// Persists the cross-replica fast-path's render state onto the
// qurl_send_configs row AFTER the initial confirmation editReply has
// landed (the send-pipeline calls saveSendConfig EARLIER, before
// confirmMsg / delivered / the interaction token exist, so this is a
// SEPARATE write rather than more optional args on saveSendConfig).
//
// PARTIAL UPDATE BY DESIGN — the SET clause is built from ONLY the keys
// the caller actually passed (anything `=== undefined` is skipped). Two
// callers with different field sets share this fn safely:
//   - send-time wires the full set (interactionToken, interactionAppId,
//     expectedCount, confirmBaseMsg, confirmExpiresAt, confirmQurlIds) to
//     arm the fast-path; and
//   - /qurl add re-persists ONLY expectedCount + confirmBaseMsg +
//     confirmQurlIds to track the new totals + newly-minted links.
// A fixed five-attribute SET would let the add caller's omitted
// interactionToken land as null and PERMANENTLY disarm the fast-path
// (its absent-guard skips on a null token). Building the clause from the
// present keys is what keeps the add re-persist from clobbering the live
// token. No-op (no write) when no recognized field is present.
// confirmQurlIds is only an inline fallback cache; cap it before write so
// max-fanout sends cannot push qurl_send_configs near DDB's item limit.
//
// SECURITY: interactionToken is a live Discord interaction-webhook bearer
// cred (~15 min, TTL'd via confirm_expires_at). NEVER log it — this fn
// writes it but never logs, and the field name is the only thing that
// ever appears in a log.
async function saveSendConfirmState(sendId, {
  interactionToken, interactionAppId, expectedCount, confirmBaseMsg, confirmExpiresAt, confirmQurlIds, viewedCount,
} = {}) {
  // Map of attribute → provided value, keeping only the keys the caller
  // actually passed so an omitted field is left untouched (never nulled).
  const fields = {
    interaction_token: interactionToken === undefined ? undefined : encrypt(interactionToken),
    interaction_app_id: interactionAppId,
    expected_count: expectedCount,
    confirm_base_msg: confirmBaseMsg,
    confirm_expires_at: confirmExpiresAt,
    confirm_qurl_ids: normalizeConfirmQurlIdsForInlineCache(confirmQurlIds),
    viewed_count: viewedCount,
  };
  const sets = [];
  const values = {};
  let expectedCountPlaceholder = null;
  let i = 0;
  for (const [attr, val] of Object.entries(fields)) {
    if (val === undefined) continue;
    const placeholder = `:v${i++}`;
    sets.push(`${attr} = ${placeholder}`);
    values[placeholder] = val;
    if (attr === 'expected_count') expectedCountPlaceholder = placeholder;
  }
  // The caller has confirmed the initial zero-count Discord edit. Preserve any newer floor.
  if (viewedCount === 0) {
    sets.push('last_rendered_count = if_not_exists(last_rendered_count, :initial_floor)');
    values[':initial_floor'] = 0;
  }
  if (sets.length === 0) return;
  const update = {
    TableName: TABLES.qurl_send_configs,
    Key: { send_id: sendId },
    UpdateExpression: `SET ${sets.join(', ')}`,
    ExpressionAttributeValues: values,
  };
  if (expectedCountPlaceholder) {
    // Fail closed on stale lower totals. The only production add path
    // serializes growth; if a future/stale caller tries to lower the
    // fanout, keep the matching baseMsg/qurlIds from landing too so the
    // render state stays internally consistent.
    update.ConditionExpression = `attribute_not_exists(expected_count) OR expected_count <= ${expectedCountPlaceholder}`;
  }
  try {
    await ddb.send(new UpdateCommand(update));
    if (viewedCount === 0 && Number.isSafeInteger(expectedCount) && expectedCount > 100) {
      try {
        await ddb.send(new UpdateCommand({
          TableName: TABLES.qurl_views,
          Key: { qurl_id: sendViewedCountKey(sendId, 0) },
          UpdateExpression: 'SET viewed_count = if_not_exists(viewed_count, :zero), send_id = :sid, counter_shard = :zero, expires_at = :exp',
          ExpressionAttributeValues: { ':zero': 0, ':sid': sendId,
            ':exp': nowEpochSeconds() + QURL_VIEW_TTL_SECONDS },
        }));
      } catch (err) {
        logger.warn('Send aggregate initialization failed; poll uses source facts', { sendId, error: err.message });
      }
    }
    return true;
  } catch (err) {
    if (err.name === 'ConditionalCheckFailedException' && expectedCountPlaceholder) {
      return false;
    }
    throw err;
  }
}

// Deduped resource_id list. Currently only used by tests; src/ uses
// `getSendItems` for the per-recipient mapping. Delegates to
// `getSendItems` (single source of truth for pagination).
async function getSendResourceIds(sendId, senderDiscordId) {
  const items = await getSendItems(sendId, senderDiscordId);
  return [...new Set(items.map(i => i.resource_id))];
}

// Returns the full per-recipient items so the revoke path can map
// per-link success/failure back to a Discord user id for display.
// Pagination required: a single send fanning out to thousands of
// recipients can exceed the 1MB Query page cap. Without queryAll,
// resource_ids on later pages would silently drop and the revoke
// path would skip them.
//
// RETURN SHAPE: { resource_id, recipient_discord_id, dm_channel_id?,
// dm_message_id?, dm_status? }. The dm_* fields are written by
// markSendDMDelivered after a successful sendDM and consumed by the
// revoke loop's editTargets builder (commands.js) to PATCH the
// recipient's DM to "closed the door". Legacy rows predating the
// ref-capture wire-up have those fields unset — the revoke loop's
// missing-refs guard skips the edit naturally.
async function getSendItems(sendId, senderDiscordId, { consistentRead = false, signal } = {}) {
  const items = await queryAll({
    TableName: TABLES.qurl_sends,
    // Revoke opts into a strongly consistent base-table query after writing
    // revoking_at: every Add Recipients transaction committed before the
    // barrier is visible, while later transactions fail the state guard.
    // Webhook/render fallback callers do not require that ordering and retain
    // the cheaper eventual-consistency default.
    ConsistentRead: consistentRead,
    KeyConditionExpression: 'send_id = :sid',
    FilterExpression: 'sender_discord_id = :s',
    ExpressionAttributeValues: { ':sid': sendId, ':s': senderDiscordId },
  }, { signal });
  return items.map(item => ({
    resource_id: item.resource_id,
    recipient_discord_id: item.recipient_discord_id,
    // qurl_id is the sparse GSI hash key (recordQURLSendBatch writes it
    // only when the mint surfaced one). Projected here so the webhook
    // fast-path can map a send's recipient rows → its tracked qurl_ids
    // and count DISTINCT viewed links. Legacy / non-guild sends omit it
    // (undefined); the fast-path filters falsy before the views BatchGet.
    qurl_id: item.qurl_id,
    // dm_channel_id / dm_message_id are written by markSendDMDelivered
    // after a successful sendDM; legacy rows predating that wire-up
    // have them unset, in which case the revoke path skips the DM
    // edit. dm_status gates the same skip — failed deliveries have
    // nothing to edit.
    dm_channel_id: item.dm_channel_id,
    dm_message_id: item.dm_message_id,
    dm_status: item.dm_status,
  }));
}

// ── Guild (BYOK) API keys ──

async function getGuildApiKey(guildId) {
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ...(config.ENABLE_CREDENTIAL_LIFECYCLE ? { ConsistentRead: true } : {}),
  }));
  const row = res.Item;
  if (config.ENABLE_CREDENTIAL_LIFECYCLE && !isCurrentGuildInstallation(row)) {
    const error = new Error(GUILD_SETUP_REQUIRED_REPLY);
    error.code = 'GUILD_SETUP_REQUIRED';
    throw error;
  }
  return row ? decrypt(row.qurl_api_key) : null;
}

// Observability around a key write must never fail that write, before or
// after it lands.
function bestEffortLog(emit) {
  try { emit(); } catch { /* observability must never fail the key write */ }
}

// Emits qurl_setup_admin_changed when a landed setGuildApiKey write rebinds an
// already-configured guild. `prior` holds only non-secret fields derived from
// the write's UPDATED_OLD attributes. It never throws.
function auditSetupAdminChange(prior, { guildId, configuredBy, door, setupSessionId }) {
  // The write has landed: nothing here may surface as a write failure (or
  // qurl-oauth.js would revoke the key it just stored), and any failure,
  // including an ID coercion, leaves an error line instead of vanishing.
  try {
    // String() keeps a numeric or BigInt caller ID from paging on every re-key.
    // A falsy ID (missing or hand-edited to '') reports null, the documented damaged-row value.
    const oldAdminId = prior.configuredBy ? String(prior.configuredBy) : null;
    const newAdminId = configuredBy ? String(configuredBy) : null;
    const priorHadKey = prior.hadKey;
    // Either prior attribute means the guild was already configured, even when a
    // hand edit or partial rollback dropped the other. Unlike shouldPromptConsent
    // (guild-config-state.js), which treats a row without configured_by as a
    // first install, the alarm biases toward paging; a missing admin reports null.
    if (!(priorHadKey || oldAdminId !== null) || oldAdminId === newAdminId) return;
    logger.audit(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED, {
      guild_id: guildId,
      old_admin_id: oldAdminId,
      new_admin_id: newAdminId,
      // Separates a damaged configured row (key, no configured_by) from a
      // healthy rebind when old_admin_id or prior_configured_at is null.
      prior_had_key: priorHadKey,
      via: door,
      // Paste interaction ID or OAuth minted key_id; correlation only, never a metric dimension.
      setup_session_id: typeof setupSessionId === 'string' ? setupSessionId : null,
      // configured_at is the guild's stable first-setup time. updated_at is the
      // last write of any kind (webhook writes stamp it too), not the binding's
      // age; it is a control: always overwritten here, so non-null with a null
      // prior_configured_at shows UPDATED_OLD elided the if_not_exists no-op.
      prior_configured_at: prior.configuredAt ?? null,
      prior_updated_at: prior.updatedAt ?? null,
    });
  } catch (err) {
    bestEffortLog(() => logger.error('Failed to emit setup admin-change audit after a landed write', {
      error: err?.message, guildId,
    }));
  }
}

// `via` names the setup door. `binding` carries the verified ownerId and the
// prior plaintext expectedApiKey (or null), checked again before conditional write.
async function setGuildApiKey(guildId, apiKey, configuredBy, via, binding, setupSessionId) {
  if (['__default_owner__', '__connector_webhook__'].includes(guildId)) throw new Error('Reserved guild owner metadata key');
  const door = normalizeSetupVia(via);
  const installation = binding?.installationJoinedAt;
  const previousInstallation = binding?.previousInstallationJoinedAt;
  if ((config.ENABLE_CREDENTIAL_LIFECYCLE && !installation)
      || (installation !== undefined && canonicalJoinedAt(installation) !== installation)
      || (previousInstallation !== undefined && (!installation || previousInstallation >= installation
        || canonicalJoinedAt(previousInstallation) !== previousInstallation))) {
    throw new Error('Verified current installation is required for setup');
  }
  // Validate on every call so caller drift (including a forgotten argument)
  // shows up on first setups too; such doors audit as unknown.
  if (door === SETUP_VIA.UNKNOWN) {
    bestEffortLog(() => logger.warn('Unrecognized setup door; any admin-change audit for this write records via=unknown', { ...describeSetupVia(via), guildId }));
  }
  // Unbound writes can create a first setup only; rotations require a verified binding.
  let condition = 'attribute_not_exists(qurl_api_key) AND attribute_not_exists(qurl_owner_id)';
  const ownerValues = {};
  let priorRow;
  if (binding) {
    if (typeof binding.ownerId !== 'string' || !binding.ownerId.trim() || binding.ownerId.length > 512) {
      throw new Error('Guild owner identity is required');
    }
    const snapshot = await ddb.send(new GetCommand({
      TableName: TABLES.guild_configs, Key: { guild_id: guildId }, ConsistentRead: true,
    }));
    priorRow = snapshot?.Item;
    const storedKey = priorRow?.qurl_api_key;
    if ((storedKey ? decrypt(storedKey) : null) !== binding.expectedApiKey) {
      const error = new Error('Guild key changed during setup');
      error.code = 'GUILD_SETUP_CHANGED';
      throw error;
    }
    const reinstall = previousInstallation && installation !== previousInstallation;
    if (reinstall && priorRow?.qurl_installation_joined_at !== previousInstallation) {
      const error = new Error('Guild installation changed during setup');
      error.code = 'GUILD_SETUP_CHANGED';
      throw error;
    }
    condition = reinstall
      ? '(attribute_not_exists(qurl_owner_id) OR qurl_owner_id = :previousOwner) AND qurl_installation_joined_at = :previousInstallation AND '
      : '(attribute_not_exists(qurl_owner_id) OR qurl_owner_id = :owner) AND ';
    condition += storedKey ? 'qurl_api_key = :prior' : 'attribute_not_exists(qurl_api_key)';
    if (reinstall) {
      ownerValues[':previousOwner'] = priorRow.qurl_owner_id ?? null;
      ownerValues[':previousInstallation'] = previousInstallation;
    }
    ownerValues[':owner'] = binding.ownerId;
    if (storedKey) ownerValues[':prior'] = storedKey;
  }
  if (installation) {
    condition += ' AND (attribute_not_exists(observed_installation_joined_at) OR observed_installation_joined_at <= :installation)'
      + ' AND (attribute_not_exists(qurl_installation_removed) OR qurl_installation_removed = :notRemoved OR observed_installation_joined_at < :installation)';
    ownerValues[':installation'] = installation;
    ownerValues[':notRemoved'] = false;
  }
  const sameKey = !!priorRow?.qurl_api_key && binding.expectedApiKey === apiKey;
  const keyId = sameKey ? (priorRow.qurl_key_id ?? null) : (binding?.keyId ?? null);
  const keyKind = sameKey
    ? (priorRow.qurl_key_kind === 'dedicated' ? 'dedicated' : 'shared')
    : (binding?.keyKind ?? 'shared');
  if (keyId !== null && (typeof keyId !== 'string' || !/^[A-Za-z0-9_-]{1,256}$/.test(keyId))) {
    throw new Error('Guild key ID is invalid');
  }
  if (!['dedicated', 'shared'].includes(keyKind)
      || (keyKind === 'dedicated' && ((!sameKey && door !== SETUP_VIA.OAUTH) || !keyId))) {
    throw new Error('Dedicated guild keys require an OAuth mint ID');
  }
  const now = nowIso();
  // SQLite's `ON CONFLICT(guild_id) DO UPDATE SET qurl_api_key=…,
  // configured_by=…, updated_at=…` deliberately preserved
  // `configured_at` across re-keys — the field tracks "when was
  // this guild FIRST configured" and downstream cohort analytics
  // depend on that semantic. A naive PutItem rewrites the whole
  // row, including resetting configured_at. Mirror createLink's
  // shape: UpdateCommand with `if_not_exists(configured_at, :u)`
  // so first-write sets it and re-keys leave it alone.
  const detachOldWebhook = config.ENABLE_CREDENTIAL_LIFECYCLE && webhookReferencePair(priorRow)
    && priorRow.webhook_owner_id !== binding?.ownerId;
  const removeFields = installation ? ['qurl_removal_job_id', 'qurl_disconnected_at'] : [];
  if (detachOldWebhook) removeFields.push('webhook_id', 'webhook_secret', 'webhook_owner_id');
  const update = {
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    UpdateExpression: 'SET qurl_api_key = :k, configured_by = :b, updated_at = :u, configured_at = if_not_exists(configured_at, :u)'
      + ', qurl_key_id = :keyId, qurl_key_kind = :keyKind, qurl_generation = :generation'
      + (binding ? ', qurl_owner_id = :owner' : '')
      + (installation ? ', qurl_installation_joined_at = :installation, observed_installation_joined_at = :installation, qurl_installation_removed = :notRemoved' : '')
      + (removeFields.length ? ` REMOVE ${removeFields.join(', ')}` : ''),
    ConditionExpression: condition,
    ExpressionAttributeValues: {
      ...ownerValues,
      ':keyId': keyId,
      ':keyKind': keyKind,
      ':generation': crypto.randomUUID(),
      ':k': encrypt(apiKey),
      ':b': configuredBy,
      ':u': now,
    },
    // Return old values for touched attrs: keeps the old configured_by
    // read atomic with the re-key without returning the entire previous
    // guild_configs row. DynamoDB also returns the old encrypted
    // qurl_api_key because it is touched by this update; leave it
    // unread so the audit payload never carries key material. prior
    // configured_at relies on UPDATED_OLD also covering the if_not_exists
    // no-op on a re-key. scripts/smoke-setup-audit.js checks this with real
    // writes (DynamoDB Local in CI; --aws for a disposable sandbox table).
    ReturnValues: 'UPDATED_OLD',
  };
  const referenceActions = config.ENABLE_CREDENTIAL_LIFECYCLE && webhookReferencePair(priorRow)
    ? await prepareGuildWebhookReferences(guildId, priorRow, detachOldWebhook ? null : priorRow) : [];
  if (config.ENABLE_CREDENTIAL_LIFECYCLE) {
    referenceActions.push(...await prepareGuildKeyReferences(guildId, priorRow, { qurl_api_key: update.ExpressionAttributeValues[':k'] }));
  }
  const retireKey = priorRow?.qurl_api_key && binding.expectedApiKey !== apiKey;
  let prior;
  try {
    if (retireKey || referenceActions.length || detachOldWebhook) {
      // Retain the only old-owner capability before replacing it; no remote work
      // runs inside setup. Match webhook fields so a concurrent relink cannot vanish.
      for (const field of ['webhook_id', 'webhook_owner_id', 'webhook_secret']) {
        if (priorRow?.[field] === undefined) {
          update.ConditionExpression += ` AND attribute_not_exists(${field})`;
        } else {
          update.ConditionExpression += ` AND ${field} = :prior_${field}`;
          update.ExpressionAttributeValues[`:prior_${field}`] = priorRow[field];
        }
      }
      const actions = [...referenceActions];
      if (retireKey) {
        const jobId = crypto.randomUUID();
        const job = {
          pk: `JOB#${jobId}`, sk: 'META', job_id: jobId, guild_id: guildId,
          reason: 'rekey', cleanup_state: 'pending', attempts: 0,
          due_bucket: String(parseInt(jobId.slice(0, 2), 16) % 16), due_at: Date.now(),
          created_at: now, qurl_api_key: encrypt(decrypt(priorRow.qurl_api_key)),
          qurl_key_id: priorRow.qurl_key_id ?? null,
          qurl_key_kind: priorRow.qurl_key_kind ?? 'unknown',
          qurl_owner_id: priorRow.qurl_owner_id ?? (previousInstallation ? null : binding.ownerId),
          qurl_generation: priorRow.qurl_generation ?? null,
          webhook_id: priorRow.webhook_id ?? null,
          webhook_owner_id: priorRow.webhook_owner_id ?? null,
          webhook_secret: priorRow.webhook_secret ? encrypt(decrypt(priorRow.webhook_secret)) : null,
        };
        actions.push({ Put: { TableName: TABLES.credential_lifecycle, Item: job,
          ConditionExpression: 'attribute_not_exists(pk)' } });
      } else if (detachOldWebhook) actions.push(webhookRetirementPut(guildId, priorRow));
      const { ReturnValues: _dropReturnValues, ...transactionUpdate } = update;
      await sendLifecycleTransaction(new TransactWriteCommand({
        ClientRequestToken: crypto.randomUUID(),
        TransactItems: [{ Update: transactionUpdate }, ...actions],
      }));
      prior = priorRow ?? {};
    } else {
      const res = await ddb.send(new UpdateCommand(update));
      prior = res?.Attributes ?? {};
    }
  } catch (err) {
    if (err?.name === 'ConditionalCheckFailedException' || transactionGuardConditionFailed(err, DDB_TRANSACTION_MAX_ACTIONS)) {
      const changed = new Error('Guild setup changed during replacement');
      changed.code = 'GUILD_SETUP_CHANGED';
      throw changed;
    }
    // A lost write reply is not proof of failure. Never revoke a possibly saved
    // key: confirm this exact generation or leave the outcome for recovery.
    let saved;
    try {
      saved = (await ddb.send(new GetCommand({
        TableName: TABLES.guild_configs, Key: { guild_id: guildId }, ConsistentRead: true,
      })))?.Item;
    } catch {}
    if (saved?.qurl_generation !== update.ExpressionAttributeValues[':generation']
        || saved?.qurl_api_key !== update.ExpressionAttributeValues[':k']) {
      const uncertain = new Error('Guild key persistence could not be confirmed');
      uncertain.code = 'GUILD_SETUP_UNCONFIRMED';
      throw uncertain;
    }
    prior = priorRow ?? {};
  }
  auditSetupAdminChange({
    configuredBy: prior.configured_by,
    configuredAt: prior.configured_at,
    updatedAt: prior.updated_at,
    hadKey: 'qurl_api_key' in prior,
  }, { guildId, configuredBy, door, setupSessionId });
  if ('qurl_api_key' in prior) {
    bestEffortLog(() => logger.audit(AUDIT_EVENTS.QURL_SETUP_KEY_ROTATED, {
      guild_id: guildId,
      configured_by: configuredBy ? String(configuredBy) : null,
      via: door,
      prior_configured_at: prior.configured_at ?? null,
      prior_updated_at: prior.updated_at ?? null,
    }));
  }
}

async function setDefaultGuildOwner(verifiedOwnerId) {
  // Subscription scans require webhook fields; stats require qurl_api_key, so this row is excluded.
  if (typeof verifiedOwnerId !== 'string' || !verifiedOwnerId.length || verifiedOwnerId.length > 512) {
    throw new Error('Invalid verified default qURL owner');
  }
  // An owner change needs the explicit credential cutover; old replicas cannot undo it.
  await ddb.send(new UpdateCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: '__default_owner__' },
    UpdateExpression: 'SET qurl_owner_id = :owner',
    ConditionExpression: 'attribute_not_exists(qurl_owner_id) OR qurl_owner_id = :owner',
    ExpressionAttributeValues: { ':owner': verifiedOwnerId },
  }));
}

async function noteGuildInstallation(guildId, joinedAt) {
  const installation = canonicalJoinedAt(joinedAt);
  if (typeof guildId !== 'string' || !guildId || !installation) throw new Error('Guild installation is invalid');
  try {
    await ddb.send(new UpdateCommand({
      TableName: TABLES.guild_configs, Key: { guild_id: guildId },
      UpdateExpression: 'SET observed_installation_joined_at = :joined, qurl_installation_removed = :active',
      // Keep the latest observation even before setup, fencing an older in-flight callback.
      // An initial/replayed create never clears removal of the same installation.
      ConditionExpression: 'attribute_not_exists(observed_installation_joined_at) OR observed_installation_joined_at < :joined',
      ExpressionAttributeValues: { ':joined': installation, ':active': false },
    }));
    return true;
  } catch (err) {
    if (err?.name === 'ConditionalCheckFailedException') return false;
    throw err;
  }
}

async function enqueueGuildRemoval({ guildId, joinedAt, eventId }) {
  const installation = joinedAt == null ? null : canonicalJoinedAt(joinedAt);
  if (typeof guildId !== 'string' || !guildId || (joinedAt != null && !installation)) {
    throw new Error('Guild removal identity is invalid');
  }
  const jobId = crypto.randomUUID();
  const job = {
    pk: `JOB#${jobId}`, sk: 'META', job_id: jobId, guild_id: guildId,
    reason: 'verify_removal', cleanup_state: 'pending', attempts: 0,
    due_bucket: String(parseInt(jobId.slice(0, 2), 16) % 16), due_at: Date.now(),
    created_at: nowIso(), expected_installation_joined_at: installation,
    source_event_id: eventId,
  };
  const put = { TableName: TABLES.credential_lifecycle, Item: job,
    ConditionExpression: 'attribute_not_exists(pk)' };
  try {
    if (installation) {
      try {
        await ddb.send(new TransactWriteCommand({
          ClientRequestToken: jobId,
          TransactItems: [
            { Update: {
              TableName: TABLES.guild_configs, Key: { guild_id: guildId },
              UpdateExpression: 'SET qurl_installation_removed = :removed, qurl_removal_job_id = :job, qurl_disconnected_at = :now',
              ConditionExpression: 'observed_installation_joined_at = :joined',
              ExpressionAttributeValues: { ':joined': installation, ':removed': true, ':job': jobId, ':now': nowIso() },
            } },
            { Put: put },
          ],
        }));
        return jobId;
      } catch (err) {
        if (!transactionGuardConditionFailed(err, 1)) throw err;
        // A newer installation may be present while the old credential still
        // awaits retirement. Queue reconciliation without marking the new one.
      }
    }
    await ddb.send(new PutCommand(put));
    return jobId;
  } catch (err) {
    // A lost reply must not advance the Gateway checkpoint without a durable job.
    const saved = (await ddb.send(new GetCommand({
      TableName: TABLES.credential_lifecycle, Key: { pk: job.pk, sk: job.sk }, ConsistentRead: true,
    })))?.Item;
    if (saved?.guild_id === guildId && saved.reason === job.reason
        && saved.expected_installation_joined_at === installation) return jobId;
    throw err;
  }
}

// A subscription can be shared before its original caller saves the link.
// Retain the capability for reference-aware cleanup; never revoke this active key.
async function enqueueGuildWebhookCleanup({ guildId, apiKey, webhookId, webhookOwnerId, webhookSecret }) {
  if ([guildId, apiKey, webhookId].some(value => typeof value !== 'string' || !value.trim())) {
    throw new Error('Guild, credential and webhook ID are required for cleanup');
  }
  if (webhookOwnerId != null && (typeof webhookOwnerId !== 'string' || !webhookOwnerId.trim())) {
    throw new Error('Webhook owner is invalid');
  }
  if (webhookSecret != null && (typeof webhookSecret !== 'string' || !webhookSecret.trim())) {
    throw new Error('Webhook secret is invalid');
  }
  const jobId = crypto.randomUUID();
  await ddb.send(new PutCommand({
    TableName: TABLES.credential_lifecycle,
    Item: {
      pk: `JOB#${jobId}`, sk: 'META', job_id: jobId, guild_id: guildId,
      reason: 'unlinked_webhook', cleanup_state: 'pending', attempts: 0,
      due_bucket: String(parseInt(jobId.slice(0, 2), 16) % 16), due_at: Date.now(),
      created_at: nowIso(), qurl_api_key: encrypt(apiKey),
      qurl_key_kind: 'shared', revoke_key: false,
      webhook_id: webhookId, webhook_owner_id: webhookOwnerId ?? null,
      webhook_secret: webhookSecret == null ? null : encrypt(webhookSecret),
    },
    ConditionExpression: 'attribute_not_exists(pk)',
  }));
  return jobId;
}

async function enqueueUnstoredGuildCredential({ guildId, apiKey, keyId, ownerId, uncertain = false }) {
  if ([guildId, apiKey, ownerId].some(value => typeof value !== 'string' || !value.trim())
      || (keyId != null && (typeof keyId !== 'string' || !keyId.trim()))) {
    throw new Error('Unstored credential identity is required');
  }
  const jobId = crypto.randomUUID();
  await ddb.send(new PutCommand({ TableName: TABLES.credential_lifecycle,
    Item: { pk: `JOB#${jobId}`, sk: 'META', job_id: jobId, guild_id: guildId,
      reason: uncertain ? 'uncertain_setup' : 'failed_setup', cleanup_state: 'pending', attempts: 0,
      due_bucket: String(parseInt(jobId.slice(0, 2), 16) % 16), due_at: Date.now(), created_at: nowIso(),
      qurl_api_key: encrypt(apiKey), qurl_key_id: keyId ?? null, qurl_owner_id: ownerId, qurl_key_kind: 'dedicated' },
    ConditionExpression: 'attribute_not_exists(pk)' }));
  return jobId;
}

function credentialReferenceKey(row) {
  return row?.qurl_api_key
    ? `KEY#${crypto.createHash('sha256').update(decrypt(row.qurl_api_key)).digest('hex')}` : null;
}

async function prepareGuildKeyReferences(guildId, before, after) {
  const oldKey = credentialReferenceKey(before);
  const newKey = credentialReferenceKey(after);
  const memberKey = pk => ({ pk, sk: `GUILD#${guildId}` });
  const read = async pk => pk ? (await ddb.send(new GetCommand({
    TableName: TABLES.credential_lifecycle, Key: memberKey(pk), ConsistentRead: true,
  })))?.Item : null;
  const [oldMember, newMember] = await Promise.all([
    oldKey && oldKey !== newKey ? read(oldKey) : null, read(newKey),
  ]);
  const actions = [];
  if (oldMember) {
    actions.push({ Update: {
      TableName: TABLES.credential_lifecycle, Key: { pk: oldKey, sk: 'HEAD' },
      UpdateExpression: 'ADD reference_count :delta',
      ConditionExpression: 'cleanup_state = :active AND reference_count >= :one',
      ExpressionAttributeValues: { ':delta': -1, ':one': 1, ':active': 'active' },
    } }, { Delete: {
      TableName: TABLES.credential_lifecycle, Key: memberKey(oldKey), ConditionExpression: 'attribute_exists(pk)',
    } });
  }
  if (newKey) {
    if (newMember) {
      actions.push({ ConditionCheck: {
        TableName: TABLES.credential_lifecycle, Key: { pk: newKey, sk: 'HEAD' },
        ConditionExpression: 'cleanup_state = :active AND reference_count >= :one',
        ExpressionAttributeValues: { ':active': 'active', ':one': 1 },
      } });
    } else {
      actions.push({ Update: {
        TableName: TABLES.credential_lifecycle, Key: { pk: newKey, sk: 'HEAD' },
        UpdateExpression: 'SET cleanup_state = if_not_exists(cleanup_state, :active) ADD reference_count :one',
        ConditionExpression: 'attribute_not_exists(cleanup_state) OR cleanup_state = :active',
        ExpressionAttributeValues: { ':active': 'active', ':one': 1 },
      } }, { Put: {
        TableName: TABLES.credential_lifecycle, Item: { ...memberKey(newKey), guild_id: guildId },
        ConditionExpression: 'attribute_not_exists(pk)',
      } });
    }
  }
  return actions;
}

async function claimKeyCleanup(job, scope) {
  if (typeof scope !== 'string' || !scope) throw new Error('Cleanup authority scope is required');
  const pk = credentialReferenceKey(job);
  if (!pk) throw new Error('Cleanup key capability is required');
  try {
    await sendLifecycleTransaction(new TransactWriteCommand({ ClientRequestToken: crypto.randomUUID(), TransactItems: [
      { ConditionCheck: {
        TableName: TABLES.credential_lifecycle, Key: { pk: 'MIGRATION#WEBHOOK_REFERENCES', sk: scope },
        ConditionExpression: 'cleanup_state = :ready AND bot_application_id = :bot AND writer_region = :region AND table_prefix = :prefix AND all_writers_adopted = :yes AND key_references_version = :version',
        ExpressionAttributeValues: { ':ready': 'ready', ':bot': config.DISCORD_CLIENT_ID || '',
          ':region': process.env.AWS_REGION || '', ':prefix': TABLE_PREFIX, ':yes': true, ':version': 1 },
      } },
      { ConditionCheck: {
        TableName: TABLES.credential_lifecycle, Key: { pk: job.pk, sk: job.sk },
        ConditionExpression: 'lease_token = :token AND cleanup_state = :pending',
        ExpressionAttributeValues: { ':token': job.lease_token, ':pending': 'pending' },
      } },
      { Update: {
        TableName: TABLES.credential_lifecycle, Key: { pk, sk: 'HEAD' },
        UpdateExpression: 'SET cleanup_state = :deleting, cleanup_job_id = :job',
        ConditionExpression: '(attribute_not_exists(reference_count) OR reference_count = :zero) AND (attribute_not_exists(cleanup_state) OR cleanup_state = :active OR (cleanup_state = :deleting AND cleanup_job_id = :job))',
        ExpressionAttributeValues: { ':zero': 0, ':active': 'active', ':deleting': 'deleting', ':job': job.job_id },
      } },
    ] }));
    return true;
  } catch (err) {
    if (err?.name === 'TransactionCanceledException'
        && err.CancellationReasons?.some(reason => reason.Code === 'ConditionalCheckFailed')) {
      const head = (await ddb.send(new GetCommand({ TableName: TABLES.credential_lifecycle,
        Key: { pk, sk: 'HEAD' }, ConsistentRead: true })))?.Item;
      if (head?.cleanup_state === 'deleted') return 'deleted';
      if (head?.reference_count > 0) return 'referenced';
      return false;
    }
    throw err;
  }
}

async function completeKeyCleanup(job) {
  await ddb.send(new UpdateCommand({
    TableName: TABLES.credential_lifecycle, Key: { pk: credentialReferenceKey(job), sk: 'HEAD' },
    UpdateExpression: 'SET cleanup_state = :deleted',
    ConditionExpression: 'cleanup_state = :deleting AND cleanup_job_id = :job',
    ExpressionAttributeValues: { ':deleted': 'deleted', ':deleting': 'deleting', ':job': job.job_id },
  }));
}

// Claims are fenced by a random token. Failed and exhausted jobs retain their
// encrypted capability; only a confirmed completion can erase it.
async function claimCredentialCleanup(bucket, now = Date.now()) {
  const page = await ddb.send(new QueryCommand({
    TableName: TABLES.credential_lifecycle, IndexName: 'due-index',
    KeyConditionExpression: 'due_bucket = :bucket AND due_at <= :now',
    ExpressionAttributeValues: { ':bucket': String(bucket), ':now': now }, Limit: 8,
  }));
  for (const key of page.Items ?? []) {
    const token = crypto.randomUUID();
    try {
      const result = await ddb.send(new UpdateCommand({
        TableName: TABLES.credential_lifecycle, Key: { pk: key.pk, sk: key.sk },
        UpdateExpression: 'SET lease_token = :token, due_at = :lease ADD attempts :one',
        // Reclaim exhausted jobs after a crash so the worker can retain them for manual review.
        ConditionExpression: 'cleanup_state = :pending AND due_at <= :now',
        ExpressionAttributeValues: { ':token': token, ':lease': now + 300_000, ':one': 1,
          ':pending': 'pending', ':now': now }, ReturnValues: 'ALL_NEW',
      }));
      return result.Attributes;
    } catch (err) { if (err?.name !== 'ConditionalCheckFailedException') throw err; }
  }
  return null;
}

async function finishCredentialCleanup(job, outcome, reason) {
  const complete = outcome === 'complete';
  const manual = outcome === 'manual' || job.attempts >= 6;
  await ddb.send(new UpdateCommand({
    TableName: TABLES.credential_lifecycle, Key: { pk: job.pk, sk: job.sk },
    UpdateExpression: 'SET cleanup_state = :state, updated_at = :now, last_reason = :reason'
      + (complete || manual ? ' REMOVE due_bucket, due_at, lease_token' : ', due_at = :due REMOVE lease_token')
      + (complete ? ', qurl_api_key, webhook_secret' : ''),
    ConditionExpression: 'lease_token = :token AND cleanup_state = :pending',
    ExpressionAttributeValues: { ':state': complete ? 'complete' : manual ? 'manual' : 'pending',
      ':now': nowIso(), ':reason': reason, ':token': job.lease_token, ':pending': 'pending',
      ...(!complete && !manual ? { ':due': Date.now() + Math.min(3_600_000, 30_000 * (2 ** job.attempts)) } : {}) },
  }));
  if (complete) bestEffortLog(() => logger.audit(AUDIT_EVENTS.CREDENTIAL_CLEANUP_RESULT,
    { stage: 'job', job_id: job.job_id, outcome: 'complete', reason }));
  return complete ? 'complete' : manual ? 'manual' : 'pending';
}

async function getGuildCleanupSnapshot(guildId) {
  return (await ddb.send(new GetCommand({ TableName: TABLES.guild_configs,
    Key: { guild_id: guildId }, ConsistentRead: true })))?.Item;
}

async function restoreGuildInstallation(job, row) {
  if (!row.qurl_installation_removed || row.qurl_removal_job_id !== job.job_id) return false;
  try {
    await ddb.send(new UpdateCommand({ TableName: TABLES.guild_configs, Key: { guild_id: row.guild_id },
      UpdateExpression: 'SET qurl_installation_removed = :active REMOVE qurl_removal_job_id, qurl_disconnected_at',
      ConditionExpression: 'qurl_removal_job_id = :job AND qurl_api_key = :key AND qurl_installation_joined_at = :joined AND observed_installation_joined_at = :joined',
      ExpressionAttributeValues: { ':active': false, ':job': job.job_id, ':key': row.qurl_api_key, ':joined': row.qurl_installation_joined_at } }));
    return true;
  } catch (err) { if (err?.name === 'ConditionalCheckFailedException') return false; throw err; }
}

async function retireGuildCredential(job, row) {
  if (!row?.qurl_api_key) return null;
  const references = await prepareGuildWebhookReferences(row.guild_id, row, null);
  references.push(...await prepareGuildKeyReferences(row.guild_id, row, null));
  const generationCondition = row.qurl_generation === undefined
    ? 'attribute_not_exists(qurl_generation)' : 'qurl_generation = :generation';
  const installationCondition = row.qurl_installation_joined_at === undefined
    ? 'attribute_not_exists(qurl_installation_joined_at)' : 'qurl_installation_joined_at = :joined';
  const credential = {
    qurl_api_key: encrypt(decrypt(row.qurl_api_key)), qurl_key_id: row.qurl_key_id ?? null,
    qurl_key_kind: row.qurl_key_kind ?? 'unknown', qurl_owner_id: row.qurl_owner_id ?? null,
    qurl_generation: row.qurl_generation ?? null, webhook_id: row.webhook_id ?? null,
    webhook_owner_id: row.webhook_owner_id ?? null,
    webhook_secret: row.webhook_secret ? encrypt(decrypt(row.webhook_secret)) : null,
  };
  const values = Object.fromEntries(Object.entries(credential).map(([key, value]) => [`:${key}`, value]));
  await sendLifecycleTransaction(new TransactWriteCommand({ ClientRequestToken: crypto.randomUUID(), TransactItems: [
    { Update: {
      TableName: TABLES.guild_configs, Key: { guild_id: row.guild_id },
      // Keep observed_installation_joined_at: it fences delayed OAuth callbacks.
      UpdateExpression: 'SET updated_at = :now REMOVE qurl_api_key, qurl_key_id, qurl_key_kind, qurl_owner_id, qurl_generation, qurl_installation_joined_at, configured_by, configured_at, webhook_id, webhook_owner_id, webhook_secret',
      ConditionExpression: `qurl_api_key = :key AND ${generationCondition} AND ${installationCondition}`
        + ['webhook_id', 'webhook_owner_id', 'webhook_secret'].map(field => row[field] === undefined
          ? ` AND attribute_not_exists(${field})` : ` AND ${field} = :old_${field}`).join(''),
      ExpressionAttributeValues: { ':now': nowIso(), ':key': row.qurl_api_key,
        ...(row.qurl_generation === undefined ? {} : { ':generation': row.qurl_generation }),
        ...(row.qurl_installation_joined_at === undefined ? {} : { ':joined': row.qurl_installation_joined_at }),
        ...Object.fromEntries(['webhook_id', 'webhook_owner_id', 'webhook_secret'].filter(field => row[field] !== undefined)
          .map(field => [`:old_${field}`, row[field]])) },
    } },
    { Update: {
      TableName: TABLES.credential_lifecycle, Key: { pk: job.pk, sk: job.sk },
      UpdateExpression: 'SET reason = :reason, ' + Object.keys(credential).map(key => `${key} = :${key}`).join(', '),
      ConditionExpression: 'lease_token = :token AND cleanup_state = :pending',
      ExpressionAttributeValues: { ...values, ':reason': 'removed_credential', ':token': job.lease_token, ':pending': 'pending' },
    } }, ...references,
  ] }));
  return { ...job, ...credential, reason: 'removed_credential' };
}

// The caller must establish that all regions and all writers use this authority.
// A table scan is migration work, never proof that a subscription is unreferenced.
async function backfillGuildWebhookReferences(cursor) {
  const page = await ddb.send(new ScanCommand({ TableName: TABLES.guild_configs, ConsistentRead: true,
    Limit: 100, ...(cursor ? { ExclusiveStartKey: cursor } : {}) }));
  let registered = 0;
  for (const row of page.Items ?? []) {
    const pair = webhookReferencePair(row);
    if (!pair && !row.qurl_api_key) continue;
    if (pair && ((config.QURL_API_KEY && row.qurl_api_key && decrypt(row.qurl_api_key) === config.QURL_API_KEY)
        || (config.QURL_WEBHOOK_SECRET && row.webhook_secret && decrypt(row.webhook_secret) === config.QURL_WEBHOOK_SECRET))) {
      await ddb.send(new UpdateCommand({ TableName: TABLES.credential_lifecycle, Key: { pk: pair.pk, sk: 'HEAD' },
        UpdateExpression: 'SET system_reference = :yes', ExpressionAttributeValues: { ':yes': true } }));
    }
    const actions = await prepareGuildWebhookReferences(row.guild_id, null, row);
    actions.push(...await prepareGuildKeyReferences(row.guild_id, null, row));
    const fields = ['qurl_api_key', 'webhook_owner_id', 'webhook_id'];
    const conditions = fields.map(field => row[field] === undefined
      ? `attribute_not_exists(${field})` : `${field} = :${field}`);
    await sendLifecycleTransaction(new TransactWriteCommand({ ClientRequestToken: crypto.randomUUID(), TransactItems: [
      { ConditionCheck: { TableName: TABLES.guild_configs, Key: { guild_id: row.guild_id },
        ConditionExpression: conditions.join(' AND '),
        ExpressionAttributeValues: Object.fromEntries(fields.filter(field => row[field] !== undefined)
          .map(field => [`:${field}`, row[field]])) } }, ...actions,
    ] }));
    registered++;
  }
  return { cursor: page.LastEvaluatedKey, registered };
}

async function migrateGuildWebhookReferences(scope, { allWritersAdopted = false } = {}) {
  if (!allWritersAdopted || !scope || scope !== config.CREDENTIAL_CLEANUP_SCOPE
      || !config.ENABLE_CREDENTIAL_LIFECYCLE || !config.QURL_API_KEY || !config.QURL_WEBHOOK_SECRET
      || !config.DISCORD_CLIENT_ID || !process.env.AWS_REGION) {
    throw new Error('Full fleet writer adoption, default subscription protection and matching cleanup scope are required');
  }
  const Key = { pk: 'MIGRATION#WEBHOOK_REFERENCES', sk: scope };
  const generation = crypto.randomUUID();
  await ddb.send(new PutCommand({ TableName: TABLES.credential_lifecycle,
    Item: { ...Key, cleanup_state: 'migrating', generation, started_at: nowIso(), migration_lease_until: Date.now() + 3_600_000, bot_application_id: config.DISCORD_CLIENT_ID,
      writer_region: process.env.AWS_REGION, table_prefix: TABLE_PREFIX, all_writers_adopted: true },
    ConditionExpression: 'attribute_not_exists(pk) OR (cleanup_state = :migrating AND migration_lease_until < :now)',
    ExpressionAttributeValues: { ':migrating': 'migrating', ':now': Date.now() } }));
  let cursor;
  let registered = 0;
  for (let page = 0; page < 10000; page++) {
    const result = await backfillGuildWebhookReferences(cursor);
    registered += result.registered;
    cursor = result.cursor;
    if (!cursor) {
      await ddb.send(new UpdateCommand({ TableName: TABLES.credential_lifecycle, Key,
        UpdateExpression: 'SET cleanup_state = :ready, completed_at = :now, key_references_version = :version',
        ConditionExpression: '#generation = :generation AND cleanup_state = :migrating',
        ExpressionAttributeNames: { '#generation': 'generation' },
        ExpressionAttributeValues: { ':ready': 'ready', ':now': nowIso(), ':generation': generation, ':migrating': 'migrating', ':version': 1 } }));
      return { registered };
    }
  }
  throw new Error('Reference backfill page limit reached; authority remains closed');
}

async function claimWebhookCleanup(job, scope) {
  if (typeof scope !== 'string' || !scope) throw new Error('Cleanup authority scope is required');
  const pair = webhookReferencePair(job);
  if (!pair) throw new Error('Cleanup webhook identity is required');
  try {
    await sendLifecycleTransaction(new TransactWriteCommand({ ClientRequestToken: crypto.randomUUID(), TransactItems: [
      { ConditionCheck: { TableName: TABLES.credential_lifecycle, Key: { pk: 'MIGRATION#WEBHOOK_REFERENCES', sk: scope },
        ConditionExpression: 'cleanup_state = :ready AND bot_application_id = :bot AND writer_region = :region AND table_prefix = :prefix AND all_writers_adopted = :yes',
        ExpressionAttributeValues: { ':ready': 'ready', ':bot': config.DISCORD_CLIENT_ID || '',
          ':region': process.env.AWS_REGION || '', ':prefix': TABLE_PREFIX, ':yes': true } } },
      { ConditionCheck: { TableName: TABLES.credential_lifecycle, Key: { pk: job.pk, sk: job.sk },
        ConditionExpression: 'lease_token = :token AND cleanup_state = :pending',
        ExpressionAttributeValues: { ':token': job.lease_token, ':pending': 'pending' } } },
      { Update: { TableName: TABLES.credential_lifecycle, Key: { pk: pair.pk, sk: 'HEAD' },
        UpdateExpression: 'SET cleanup_state = :deleting, cleanup_job_id = :job, webhook_owner_id = :owner, webhook_id = :webhook',
        ConditionExpression: '(attribute_not_exists(reference_count) OR reference_count = :zero) AND (attribute_not_exists(system_reference) OR system_reference = :no) AND (attribute_not_exists(cleanup_state) OR cleanup_state = :active OR (cleanup_state = :deleting AND cleanup_job_id = :job))',
        ExpressionAttributeValues: { ':zero': 0, ':no': false, ':active': 'active', ':deleting': 'deleting',
          ':job': job.job_id, ':owner': pair.ownerId, ':webhook': pair.webhookId } } },
    ] }));
    return true;
  } catch (err) {
    if (err?.name === 'TransactionCanceledException'
        && err.CancellationReasons?.some(reason => reason.Code === 'ConditionalCheckFailed')) {
      const head = (await ddb.send(new GetCommand({ TableName: TABLES.credential_lifecycle,
        Key: { pk: pair.pk, sk: 'HEAD' }, ConsistentRead: true })))?.Item;
      if (head?.cleanup_state === 'deleted') return 'deleted';
      if (head?.system_reference || head?.reference_count > 0) return 'referenced';
      return false;
    }
    throw err;
  }
}

async function completeWebhookCleanup(job) {
  const pair = webhookReferencePair(job);
  await ddb.send(new UpdateCommand({ TableName: TABLES.credential_lifecycle, Key: { pk: pair.pk, sk: 'HEAD' },
    UpdateExpression: 'SET cleanup_state = :deleted',
    ConditionExpression: 'cleanup_state = :deleting AND cleanup_job_id = :job',
    ExpressionAttributeValues: { ':deleted': 'deleted', ':deleting': 'deleting', ':job': job.job_id } }));
}

// Raw delete. No qurl-service subscription teardown. Today there is no
// production caller; a future /qurl unlink orchestrator must perform
// reference-aware cleanup before calling this, or explicitly record the orphan
// for later reconciliation. Unconditional deletion can break sibling guilds
// that share the subscription; see #1380.
async function _removeGuildApiKeyRaw(guildId) {
  const res = await ddb.send(new DeleteCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ReturnValues: 'ALL_OLD',
  }));
  if (res.Attributes) {
    bestEffortLog(() => logger.audit(AUDIT_EVENTS.QURL_SETUP_CONFIG_DELETED, {
      guild_id: guildId,
      configured_by: res.Attributes.configured_by ? String(res.Attributes.configured_by) : null,
    }));
  }
  return !!res.Attributes;
}

async function getGuildConfig(guildId) {
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ...(config.ENABLE_CREDENTIAL_LIFECYCLE ? { ConsistentRead: true } : {}),
  }));
  const row = res.Item;
  if (!row || (config.ENABLE_CREDENTIAL_LIFECYCLE && !isCurrentGuildInstallation(row))) return undefined;
  // Strip the api key before returning — callers that need it use
  // getGuildConfigWithApiKey explicitly. Underscore-prefix on the
  // dropped field is the idiomatic "intentionally unused" marker
  // for eslint's no-unused-vars rule (configured to allow leading
  // `_`); avoids the `void` workaround.
  const { qurl_api_key: _drop, ...safe } = row;
  return safe;
}

async function getGuildConfigWithApiKey(guildId) {
  const res = await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ConsistentRead: true,
  }));
  const row = res.Item;
  if (!row) return row;
  return { ...row, qurl_api_key: row.qurl_api_key ? decrypt(row.qurl_api_key) : row.qurl_api_key };
}

// Preserve the connector-owned callback when the bot default moves to another owner.
async function getConnectorWebhookBinding() {
  const { Item: row } = await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: '__connector_webhook__' },
    ConsistentRead: true,
  }));
  if (!row) return null;
  if (Object.hasOwn(row, 'qurl_api_key') || Object.hasOwn(row, 'qurl_owner_id')
      || ![row.webhook_owner_id, row.webhook_id, row.webhook_secret]
        .every(value => typeof value === 'string' && value.length)) {
    throw new Error('Invalid connector webhook binding');
  }
  if (!row.webhook_secret.startsWith('enc:v1:')) throw new Error('Connector webhook secret must be encrypted');
  const webhookSecret = decrypt(row.webhook_secret);
  if (typeof webhookSecret !== 'string' || !webhookSecret.length) {
    throw new Error('Invalid connector webhook secret');
  }
  return { ownerId: row.webhook_owner_id, webhookId: row.webhook_id, webhookSecret };
}

// ── Guild webhook linkage (default-owner mapping + BYOK subscriptions) ──

// webhook_secret stored encrypted (same envelope as qurl_api_key).
// webhook_id + webhook_owner_id stored plain — neither is a credential
// (webhook_id is a public-ish opaque identifier returned to API callers;
// webhook_owner_id is an auth0 sub already echoed in inbound webhook
// payloads). Keeping them plain avoids a decrypt() on every cache prime
// and lets ad-hoc DDB queries by owner work without round-tripping
// through the crypto module.
async function sendLifecycleTransaction(command) {
  for (let attempt = 0; ; attempt += 1) {
    try { return await ddb.send(command); } catch (err) {
      if (!transactionWriteRetryable(err) || attempt >= 2) throw err;
      await new Promise(resolve => setTimeout(resolve, 10 * (attempt + 1)));
    }
  }
}

function webhookReferencePair(row) {
  const ownerId = row?.webhook_owner_id;
  const webhookId = row?.webhook_id;
  if (typeof ownerId !== 'string' || !ownerId || typeof webhookId !== 'string' || !webhookId) return null;
  return { ownerId, webhookId, pk: `WH#${crypto.createHash('sha256').update(JSON.stringify([ownerId, webhookId])).digest('hex')}` };
}

function webhookHeadUpdate(pair, delta, systemReference = false) {
  return { Update: {
    TableName: TABLES.credential_lifecycle, Key: { pk: pair.pk, sk: 'HEAD' },
    UpdateExpression: 'SET cleanup_state = if_not_exists(cleanup_state, :active), webhook_owner_id = if_not_exists(webhook_owner_id, :owner), webhook_id = if_not_exists(webhook_id, :webhook)'
      + (systemReference ? ', system_reference = :system' : '') + ' ADD reference_count :delta',
    ConditionExpression: delta < 0
      ? 'cleanup_state = :active AND reference_count >= :one AND webhook_owner_id = :owner AND webhook_id = :webhook'
      : '(attribute_not_exists(cleanup_state) OR cleanup_state = :active) AND (attribute_not_exists(webhook_owner_id) OR webhook_owner_id = :owner) AND (attribute_not_exists(webhook_id) OR webhook_id = :webhook)',
    ExpressionAttributeValues: { ':active': 'active', ':owner': pair.ownerId, ':webhook': pair.webhookId,
      ':delta': delta, ...(delta < 0 ? { ':one': 1 } : {}), ...(systemReference ? { ':system': true } : {}) },
  } };
}

async function prepareGuildWebhookReferences(guildId, before, after, systemReference = false) {
  const oldPair = webhookReferencePair(before);
  const newPair = webhookReferencePair(after);
  const memberKey = pair => ({ pk: pair.pk, sk: `GUILD#${guildId}` });
  const readMember = async pair => pair ? (await ddb.send(new GetCommand({
    TableName: TABLES.credential_lifecycle, Key: memberKey(pair), ConsistentRead: true,
  })))?.Item : null;
  const samePair = oldPair?.pk === newPair?.pk;
  const [oldMember, newMember] = await Promise.all([
    oldPair && !samePair ? readMember(oldPair) : null,
    newPair ? readMember(newPair) : null,
  ]);
  const actions = [];
  if (oldPair && !samePair) {
    if (oldMember) {
      actions.push(webhookHeadUpdate(oldPair, -1, systemReference), { Delete: {
        TableName: TABLES.credential_lifecycle, Key: memberKey(oldPair), ConditionExpression: 'attribute_exists(pk)',
      } });
    } else if (systemReference) actions.push(webhookHeadUpdate(oldPair, 0, true));
  }
  if (newPair) {
    if (newMember) {
      actions.push({ ConditionCheck: {
        TableName: TABLES.credential_lifecycle, Key: { pk: newPair.pk, sk: 'HEAD' },
        ConditionExpression: 'cleanup_state = :active AND reference_count >= :one AND webhook_owner_id = :owner AND webhook_id = :webhook',
        ExpressionAttributeValues: { ':active': 'active', ':one': 1, ':owner': newPair.ownerId, ':webhook': newPair.webhookId },
      } });
    } else {
      actions.push(webhookHeadUpdate(newPair, 1), { Put: {
        TableName: TABLES.credential_lifecycle,
        Item: { ...memberKey(newPair), guild_id: guildId, webhook_owner_id: newPair.ownerId, webhook_id: newPair.webhookId },
        ConditionExpression: 'attribute_not_exists(pk)',
      } });
    }
  }
  return actions;
}

function webhookRetirementPut(guildId, row) {
  const jobId = crypto.randomUUID();
  const authorized = row.qurl_owner_id === row.webhook_owner_id;
  return { Put: {
    TableName: TABLES.credential_lifecycle,
    Item: {
      pk: `JOB#${jobId}`, sk: 'META', job_id: jobId, guild_id: guildId,
      reason: 'webhook_relink', cleanup_state: 'pending', attempts: 0,
      due_bucket: String(parseInt(jobId.slice(0, 2), 16) % 16), due_at: Date.now(), created_at: nowIso(),
      qurl_api_key: authorized && row.qurl_api_key ? encrypt(decrypt(row.qurl_api_key)) : undefined,
      qurl_key_kind: 'shared', revoke_key: false,
      webhook_id: row.webhook_id, webhook_owner_id: row.webhook_owner_id,
      webhook_secret: row.webhook_secret ? encrypt(decrypt(row.webhook_secret)) : undefined,
    },
    ConditionExpression: 'attribute_not_exists(pk)',
  } };
}

function guildWebhookChanged() {
  const error = new Error('Guild webhook references changed during setup');
  error.name = 'ConditionalCheckFailedException';
  error.code = 'GUILD_SETUP_CHANGED';
  return error;
}

async function writeGuildWebhookWithReferences(guildId, row, after, update, systemReference = false) {
  if (!isCurrentGuildInstallation(row)) {
    const error = new Error(GUILD_SETUP_REQUIRED_REPLY);
    error.code = 'GUILD_SETUP_REQUIRED';
    throw error;
  }
  if (after?.webhook_owner_id && after.webhook_owner_id !== row.qurl_owner_id) {
    const error = new Error('Webhook owner does not match the saved credential owner');
    error.code = 'GUILD_WEBHOOK_OWNER_MISMATCH';
    throw error;
  }
  const conditions = [update.ConditionExpression || 'attribute_exists(qurl_api_key)',
    'qurl_api_key = :referenceKey',
    'qurl_installation_joined_at = :referenceJoin AND observed_installation_joined_at = :referenceJoin',
    '(attribute_not_exists(qurl_installation_removed) OR qurl_installation_removed = :referenceActive)'];
  const values = { ...update.ExpressionAttributeValues, ':referenceKey': row.qurl_api_key,
    ':referenceJoin': row.qurl_installation_joined_at, ':referenceActive': false };
  for (const [field] of DEFAULT_OWNER_CAS_FIELDS) {
    if (Object.hasOwn(row, field)) {
      conditions.push(`${field} = :reference_${field}`);
      values[`:reference_${field}`] = row[field];
    } else conditions.push(`attribute_not_exists(${field})`);
  }
  const actions = await prepareGuildWebhookReferences(guildId, row, after, systemReference);
  if (webhookReferencePair(row)?.pk !== webhookReferencePair(after)?.pk && webhookReferencePair(row)) {
    actions.push(webhookRetirementPut(guildId, row));
  }
  const command = new TransactWriteCommand({
    ClientRequestToken: crypto.randomUUID(),
    TransactItems: [{ Update: { ...update, ConditionExpression: conditions.join(' AND '), ExpressionAttributeValues: values } }, ...actions],
  });
  try { await sendLifecycleTransaction(command); } catch (err) {
    if (err?.name === 'TransactionCanceledException'
        && err.CancellationReasons?.some(reason => reason?.Code === 'ConditionalCheckFailed')) throw guildWebhookChanged();
    throw err;
  }
}

async function setGuildWebhookSubscription(guildId, { webhookId, webhookSecret, webhookOwnerId }) {
  if (!guildId || !webhookId || !webhookSecret || !webhookOwnerId) {
    throw new Error('setGuildWebhookSubscription: guildId, webhookId, webhookSecret, webhookOwnerId all required');
  }
  // ConditionExpression: only write webhook_* attributes onto a row
  // that ALREADY has a qurl_api_key. Without this guard, a future
  // caller-bug or race that ran setGuildWebhookSubscription before
  // setGuildApiKey would create an orphan guild_configs row with
  // webhook_* attrs but no api key — receiver would have a secret
  // but no link to the linking admin's identity. Mirrors the
  // attribute_exists pattern in propagateGuildWebhookSubscription.
  const update = {
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ConditionExpression: 'attribute_exists(qurl_api_key)',
    UpdateExpression: 'SET webhook_id = :wid, webhook_secret = :wsec, webhook_owner_id = :woid, updated_at = :u',
    ExpressionAttributeValues: {
      ':wid': webhookId,
      ':wsec': encrypt(webhookSecret),
      ':woid': webhookOwnerId,
      ':u': nowIso(),
    },
  };
  if (!config.ENABLE_CREDENTIAL_LIFECYCLE) {
    await ddb.send(new UpdateCommand(update));
    return;
  }
  const row = (await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs, Key: { guild_id: guildId }, ConsistentRead: true,
  })))?.Item;
  await writeGuildWebhookWithReferences(guildId, row, {
    webhook_id: webhookId, webhook_owner_id: webhookOwnerId,
  }, update);
}

function decryptDefaultOwnerGuildApiKey(ciphertext) {
  // A missing row / key also lands on DEFAULT_WEBHOOK_OWNER_KEY_CHANGED: the
  // caller's setGuildApiKey write must precede this, so the row was removed.
  if (!ciphertext) return null;
  try {
    return decrypt(ciphertext);
  } catch (cause) {
    const err = new Error('setGuildDefaultWebhookOwner: stored guild API key could not be decrypted', { cause });
    err.code = 'DEFAULT_WEBHOOK_OWNER_KEY_INVALID';
    throw err;
  }
}

// Webhook attributes the default-owner conversion must see unchanged.
const DEFAULT_OWNER_CAS_FIELDS = [
  ['webhook_secret', ':storedSecret', '#storedSecret'],
  ['webhook_id', ':storedWebhookId', '#storedWebhookId'],
  ['webhook_owner_id', ':storedOwner', '#storedOwner'],
];

function defaultOwnerKeyChangedError() {
  const err = new Error('setGuildDefaultWebhookOwner: guild API key changed during owner resolution');
  err.code = 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED';
  return err;
}

// Associate a guild with the bot's default-key owner without copying the
// default subscription's secret into the guild row. Removing any prior
// webhook_id / webhook_secret is load-bearing: scanGuildSubscriptions prefers
// complete DDB rows over the synthetic QURL_WEBHOOK_SECRET entry, so leaving a
// stale per-guild secret here would shadow the default secret after a re-link.
async function setGuildDefaultWebhookOwner(
  guildId, { webhookOwnerId, expectedDefaultWebhookSecret, expectedApiKey },
) {
  if (!guildId || !webhookOwnerId || !expectedDefaultWebhookSecret || !expectedApiKey) {
    throw new Error('setGuildDefaultWebhookOwner: guildId, webhookOwnerId, expectedDefaultWebhookSecret, and expectedApiKey required');
  }

  // A same-owner row produced by the old link path may hold the only secret
  // that still matches qurl-service after it rotated the default subscription.
  // Never delete that working recovery value unless it agrees with the
  // environment secret the owner-only registry entry will use. State from a
  // different owner is superseded by the already-persisted API-key re-link.
  const current = await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    ConsistentRead: true,
  }));
  const row = current.Item;
  if (!row || decryptDefaultOwnerGuildApiKey(row.qurl_api_key) !== expectedApiKey) {
    throw defaultOwnerKeyChangedError();
  }
  const hasStoredSecret = Object.hasOwn(row, 'webhook_secret');
  if (hasStoredSecret && !row.webhook_owner_id) {
    const err = new Error('setGuildDefaultWebhookOwner: stored webhook secret has no owner');
    err.code = 'DEFAULT_WEBHOOK_OWNER_MISSING';
    throw err;
  }
  if (hasStoredSecret && row.webhook_owner_id === webhookOwnerId) {
    let storedSecret;
    try {
      storedSecret = decrypt(row.webhook_secret);
    } catch (cause) {
      const err = new Error('setGuildDefaultWebhookOwner: stored webhook secret could not be decrypted', { cause });
      err.code = 'DEFAULT_WEBHOOK_SECRET_CONFLICT';
      throw err;
    }
    if (storedSecret !== expectedDefaultWebhookSecret) {
      const err = new Error('setGuildDefaultWebhookOwner: stored webhook secret does not match QURL_WEBHOOK_SECRET');
      err.code = 'DEFAULT_WEBHOOK_SECRET_CONFLICT';
      throw err;
    }
  }

  // A different-owner subscription is not deleted here: the new key cannot
  // authorize deletion for the prior owner, and sibling guilds may still share
  // it. A reference-aware reconciler is tracked in #1380.

  const names = { '#apiKey': 'qurl_api_key', '#updatedAt': 'updated_at' };
  const values = {
    ':woid': webhookOwnerId,
    ':u': nowIso(),
    ':storedApiKey': row.qurl_api_key,
    ':present': true,
    ':absent': false,
  };
  for (const [field, placeholder, name] of DEFAULT_OWNER_CAS_FIELDS) {
    const present = Object.hasOwn(row, field);
    names[name] = field;
    values[placeholder] = present ? row[field] : null;
    values[`${placeholder}Present`] = present;
  }

  const update = {
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    // Presence flags distinguish absence from stored null without interpolating attribute names.
    ConditionExpression: '#apiKey = :storedApiKey AND ' +
      '((:storedSecretPresent = :present AND #storedSecret = :storedSecret) OR ' +
      '(:storedSecretPresent = :absent AND attribute_not_exists(#storedSecret))) AND ' +
      '((:storedWebhookIdPresent = :present AND #storedWebhookId = :storedWebhookId) OR ' +
      '(:storedWebhookIdPresent = :absent AND attribute_not_exists(#storedWebhookId))) AND ' +
      '((:storedOwnerPresent = :present AND #storedOwner = :storedOwner) OR ' +
      '(:storedOwnerPresent = :absent AND attribute_not_exists(#storedOwner)))',
    UpdateExpression: 'REMOVE #storedWebhookId, #storedSecret SET #storedOwner = :woid, #updatedAt = :u',
    ExpressionAttributeNames: names,
    ExpressionAttributeValues: values,
  };
  try {
    if (config.ENABLE_CREDENTIAL_LIFECYCLE) {
      await writeGuildWebhookWithReferences(guildId, row, { webhook_owner_id: webhookOwnerId }, update,
        hasStoredSecret && row.webhook_owner_id === webhookOwnerId);
    } else await ddb.send(new UpdateCommand(update));
  } catch (err) {
    if (err?.name !== 'ConditionalCheckFailedException') throw err;

    // Two identical links can race after reading the same old row. Treat the
    // condition failure as success only when a strong re-read proves the
    // desired owner-only state already won; every other race still fails.
    const latest = await ddb.send(new GetCommand({
      TableName: TABLES.guild_configs,
      Key: { guild_id: guildId },
      ConsistentRead: true,
    }));
    const latestRow = latest.Item;
    const latestApiKey = decryptDefaultOwnerGuildApiKey(latestRow?.qurl_api_key);
    if (latestApiKey !== expectedApiKey) throw defaultOwnerKeyChangedError();
    const achieved = latestRow.webhook_owner_id === webhookOwnerId
      && !Object.hasOwn(latestRow, 'webhook_id')
      && !Object.hasOwn(latestRow, 'webhook_secret');
    if (achieved) return;
    const onlyKeyReencrypted = latestRow.qurl_api_key !== row.qurl_api_key
      && DEFAULT_OWNER_CAS_FIELDS.every(([field]) =>
        Object.hasOwn(latestRow, field) === Object.hasOwn(row, field)
        && latestRow[field] === row[field]);
    // Any other concurrent change maps to the documented KEY_CHANGED recovery.
    if (!onlyKeyReencrypted) throw defaultOwnerKeyChangedError();
    // Retry once for unchanged plaintext with new encryption randomness. Keep
    // every webhook CAS predicate; a second concurrent mutation still fails,
    // under the documented KEY_CHANGED code (recovery: re-run /qurl-admin setup).
    const retryUpdate = { ...update, ExpressionAttributeValues: { ...values, ':storedApiKey': latestRow.qurl_api_key } };
    const retry = config.ENABLE_CREDENTIAL_LIFECYCLE
      ? writeGuildWebhookWithReferences(guildId, latestRow, { webhook_owner_id: webhookOwnerId }, retryUpdate,
        hasStoredSecret && row.webhook_owner_id === webhookOwnerId)
      : ddb.send(new UpdateCommand(retryUpdate));
    await retry.catch((retryErr) => {
      throw retryErr?.name === 'ConditionalCheckFailedException' ? defaultOwnerKeyChangedError() : retryErr;
    });
  }
}

// REMOVE the three webhook_* attributes; leaves the API key row intact.
// A future caller must first prove no sibling references the old subscription
// before deleting it, or explicitly record/accept the orphan; see #1380.
async function clearGuildWebhookSubscription(guildId) {
  const update = {
    TableName: TABLES.guild_configs,
    Key: { guild_id: guildId },
    UpdateExpression: 'REMOVE webhook_id, webhook_secret, webhook_owner_id SET updated_at = :u',
    ExpressionAttributeValues: { ':u': nowIso() },
  };
  if (!config.ENABLE_CREDENTIAL_LIFECYCLE) {
    await ddb.send(new UpdateCommand(update));
    return;
  }
  const row = (await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs, Key: { guild_id: guildId }, ConsistentRead: true,
  })))?.Item;
  await writeGuildWebhookWithReferences(guildId, row, null, update);
}

// Returns complete DDB-backed subscription rows for one webhook owner.
// Owner-only default mappings are excluded because they have no subscription
// state to propagate; this is not a reference-counting API for unlink cleanup.
//
// ConsistentRead because the link-time caller (propagateGuildWebhookSubscription)
// runs IMMEDIATELY after a setGuildWebhookSubscription write — an
// eventually-consistent scan could miss the just-written primary row
// (or sibling rows from a concurrent link) and silently skip the
// propagation that fixes rotate-drift. RCU cost is acceptable on a
// low-cardinality table.
// TODO(#486): replace scanAll with a Query on the webhook_owner_id
// GSI when guild_configs > ~10k rows. Every `/qurl-admin setup` and OAuth
// callback hits this via propagateGuildWebhookSubscription, so the
// link-path cost is O(table_size) per call — same fix as the
// 30s priming scan, single migration covers both.
async function listCompleteGuildSubscriptionsByOwner(webhookOwnerId) {
  const rows = await scanAll(TABLES.guild_configs, { consistentRead: true });
  return rows
    .filter(r => r.webhook_owner_id === webhookOwnerId && r.webhook_id
      && (!config.ENABLE_CREDENTIAL_LIFECYCLE || isCurrentGuildInstallation(r)))
    .map(r => ({ guildId: r.guild_id, webhookId: r.webhook_id }));
}

// Propagate (webhookId, webhookSecret) to every sibling guild row
// owned by the same webhookOwnerId. Called after
// ensureWebhookSubscription rotates the shared secret so sibling
// rows don't keep stale ciphertext that the cache tick could
// deterministically pick on Scan-order tiebreak.
//
// `excludeGuildId` (optional): skip this guild — the caller has
// already persisted it. Returns counts of rows updated/failed/skipped (the
// excluded guild is not counted; CAS races are skipped).
async function propagateGuildWebhookSubscription(
  webhookOwnerId,
  { webhookId, webhookSecret, excludeGuildId },
) {
  if (!webhookOwnerId || !webhookId || !webhookSecret) {
    throw new Error('propagateGuildWebhookSubscription: webhookOwnerId, webhookId, webhookSecret all required');
  }
  const allMatches = await listCompleteGuildSubscriptionsByOwner(webhookOwnerId);
  // Common case for a first-time admin: only the just-written primary
  // row matches the owner. Short-circuit before the scan-filter pass.
  if (excludeGuildId && allMatches.length === 1 && allMatches[0].guildId === excludeGuildId) {
    return { updated: 0, failed: 0, skipped: 0 };
  }
  // webhookId feeds the CAS below; a row without one has nothing to propagate.
  const siblings = allMatches.filter(s => s.webhookId && s.guildId !== excludeGuildId);
  if (siblings.length === 0) return { updated: 0, failed: 0, skipped: 0 };

  const updatedAt = nowIso();
  const encryptedSecret = encrypt(webhookSecret);
  const results = await Promise.allSettled(siblings.map(async (s) => {
    const update = {
      TableName: TABLES.guild_configs,
      Key: { guild_id: s.guildId },
      UpdateExpression: 'SET webhook_id = :wid, webhook_secret = :wsec, updated_at = :u',
      // listCompleteGuildSubscriptionsByOwner drops rows without webhook_id (owner-only
      // mappings), so :expectedWebhookId is always defined here.
      // Defense against a race where the row was cleared between
      // listCompleteGuildSubscriptionsByOwner and this write — never mint
      // subscription state on a row that opted out.
      ConditionExpression: 'webhook_owner_id = :expectedOwner AND webhook_id = :expectedWebhookId',
      ExpressionAttributeValues: {
        ':wid': webhookId,
        ':wsec': encryptedSecret,
        ':u': updatedAt,
        ':expectedOwner': webhookOwnerId,
        ':expectedWebhookId': s.webhookId,
      },
    };
    if (!config.ENABLE_CREDENTIAL_LIFECYCLE) return ddb.send(new UpdateCommand(update));
    const row = (await ddb.send(new GetCommand({
      TableName: TABLES.guild_configs, Key: { guild_id: s.guildId }, ConsistentRead: true,
    })))?.Item;
    if (row?.webhook_owner_id !== webhookOwnerId || row?.webhook_id !== s.webhookId) throw guildWebhookChanged();
    return writeGuildWebhookWithReferences(s.guildId, row, {
      webhook_owner_id: webhookOwnerId, webhook_id: webhookId,
    }, update);
  }));

  let updated = 0;
  let failed = 0;
  let skipped = 0;
  for (const r of results) {
    if (r.status === 'fulfilled') { updated += 1; continue; }
    // ConditionalCheckFailedException = sibling cleared, converted to an
    // owner-only mapping, or re-linked between list and write. The winning
    // concurrent state is authoritative; count it separately from failures.
    if (r.reason?.name === 'ConditionalCheckFailedException' || r.reason?.code === 'GUILD_SETUP_REQUIRED') { skipped += 1; continue; }
    failed += 1;
  }
  return { updated, failed, skipped };
}

// Returns every guild_configs row with a provisioned webhook
// subscription, secret decrypted. Forwards `updatedAt` so the
// in-process cache can tiebreak sibling rows during rotation drift.
//
// Eventually-consistent on purpose: the receiver's
// `SIBLING_LAG_GRACE_MS` window upgrades any OWNER_UNKNOWN within
// REFRESH_INTERVAL_MS + grace to 503-retriable, so a sibling replica
// that hasn't seen DDB's replicated write yet does NOT 401 — the
// next 30s tick catches it. Strong consistency would double the
// per-tick RCU cost for a property the receiver already provides.
// `propagateGuildWebhookSubscription` is where strong consistency
// actually pays for itself (write-then-read same flow).
// Per-row decrypt-fail alarm-once tracker. A permanently-corrupt row
// would otherwise emit 2880 audits/day (30s tick × 2 replicas).
// Cleared per guildId on its next successful decrypt — so a row that
// recovers (operator re-encrypts via /qurl-admin setup or backfill) resets
// and re-alarms if it breaks again.
const _decryptAlarmedGuilds = new Set();

async function scanGuildSubscriptions() {
  const rows = await scanAll(TABLES.guild_configs);
  const out = [];
  let provisionedCount = 0;
  let decryptFailCount = 0;
  for (const r of rows) {
    if (config.ENABLE_CREDENTIAL_LIFECYCLE && !isCurrentGuildInstallation(r)) continue;
    // Owner-only default mappings are relationship records, not secret-bearing
    // cache entries. Omitting them lets scanOnce synthesize the default entry
    // from QURL_WEBHOOK_SECRET.
    if (!r.webhook_id || !r.webhook_secret || !r.webhook_owner_id) continue;
    provisionedCount += 1;
    let webhookSecret;
    try {
      webhookSecret = decrypt(r.webhook_secret);
      // Successful decrypt — if this row was alarmed, clear so a
      // future re-break re-fires (we want "the row went bad again"
      // to page, not just "the row was ever bad").
      if (_decryptAlarmedGuilds.has(r.guild_id)) _decryptAlarmedGuilds.delete(r.guild_id);
    } catch (err) {
      // One corrupt row (key rotation gap, manual DDB tamper, partial
      // migration) must NOT abort the entire scan — the cache would
      // stay unprimed and every inbound webhook would 401. Log + emit
      // an audit so a CloudWatch metric-filter alarm can fire on
      // sustained decrypt failures (KMS key drift); backfill or
      // /qurl-admin setup re-encrypts the row.
      //
      // Alarm-once per guild_id per "outage": the audit fires on the
      // FIRST decrypt failure for this row and stays silent until a
      // successful decrypt resets the tracker (see try-branch above).
      // The warn-log still fires every tick so per-row breakage stays
      // visible at log-stream granularity.
      logger.warn('scanGuildSubscriptions: decrypt failed for row, skipping', {
        guildId: r.guild_id, error: err.message,
      });
      if (!_decryptAlarmedGuilds.has(r.guild_id)) {
        logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_CACHE_ROW_DECRYPT_FAIL, {
          guild_id: r.guild_id, error_type: err.name || 'unknown',
        });
        _decryptAlarmedGuilds.add(r.guild_id);
      }
      decryptFailCount += 1;
      continue;
    }
    out.push({
      guildId: r.guild_id,
      webhookId: r.webhook_id,
      webhookSecret,
      webhookOwnerId: r.webhook_owner_id,
      // ISO-8601 string OR undefined for rows pre-dating the
      // updated_at write. The cache treats `undefined` as "older
      // than any timestamped row" so a stale legacy row never beats
      // a freshly-written one in the tiebreak.
      updatedAt: r.updated_at,
    });
  }
  // Escalate when more than half of provisioned rows failed decrypt AND
  // we saw at least 3 (avoids alarm spam on a 1-row sandbox table that
  // tripped a single transient decrypt error). The per-row audit fires
  // identically whether 1 row or all rows fail; this distinct event
  // gives ops a metric filter that means "KMS-wide outage" vs "one bad
  // row." Skip when 0 rows are provisioned — division-by-zero guard
  // and a no-op the alarm doesn't need to see.
  // TODO: re-tune the 3-row floor at ≥20 BYOK guilds — at higher cardinality,
  //   ">50% of ≥3" is too sensitive (it would fire on a 5-of-9 partial
  //   tenant-key tier outage that's a real-but-not-mass event); switch to a
  //   percentile band + absolute floor (e.g. >50% AND ≥5) or a separate
  //   "tier-scoped" decrypt audit.
  if (provisionedCount >= 3 && decryptFailCount * 2 > provisionedCount) {
    logger.audit(AUDIT_EVENTS.QURL_WEBHOOK_CACHE_MASS_DECRYPT_FAIL, {
      failed: decryptFailCount, provisioned: provisionedCount,
    });
  }
  return out;
}

// ── Orphaned OAuth tokens ──

// Cheap "is the data layer functional" probe for /health. Single
// GetItem against a sentinel key on a low-cardinality table verifies
// SDK init, network path, IAM, and that the table exists, in one
// ~1-RCU round-trip. Throws if any of those are broken so the
// orchestrator replaces the container.
//
// Why not Scan/getStats(): /health is hit at LB cadence (10–30s).
// `getStats()` against DDB is a paginated full-table Scan. Using
// it at health-check cadence would
// scale RCU cost with table size and amplify cost-per-instance in
// any fleet. Default /metrics keeps the full aggregation — that's the right
// home for it.
async function healthCheck() {
  // Probe `guild_configs` rather than a higher-traffic table. It has
  // the lowest write rate (configured per guild, not per send), the
  // simplest key schema (just `guild_id` HASH), and exists in every
  // environment. GetItem on a missing key returns an empty result
  // (no exception),
  // so a sentinel `__healthcheck__` guild_id is safe and never collides
  // with a real Discord guild snowflake (numeric only).
  await ddb.send(new GetCommand({
    TableName: TABLES.guild_configs,
    Key: { guild_id: '__healthcheck__' },
  }));
  return { ok: true };
}

async function close() {
  // DDB client has no persistent connection to close; AWS SDK v3
  // manages sockets internally via keep-alive.
  logger.info('DDB store closed (no-op)');
}

module.exports = {
  // Stats
  getStats,
  // qURL sends
  recordQURLSend, recordQURLSendBatch, updateSendDMStatus, markSendDMDelivered,
  getRecentSends, markSendRevoking, markSendRevoked, isSendRevoked,
  saveSendConfig, getSendConfig, getSendResourceIds, getSendItems,
  findSendsByQurlId, markExpiredDMEdited, clearExpiredDMEdited,
  markConsumedDMEdited, clearConsumedDMEdited,
  // View-counter render state (cross-replica fast-path, PR-B)
  saveSendConfirmState,
  getSendRenderState, incrementSendViewedCount, getSendViewedCount,
  getSendRenderedCount, tryAdvanceRenderedCount, touchRenderedAt, tryClaimRenderAttempt, markConfirmFastPathOff,
  // qURL views (webhook-fed)
  recordQurlView, getQurlViews,
  // Guild configs
  getGuildApiKey, setGuildApiKey, setDefaultGuildOwner, _removeGuildApiKeyRaw, getGuildConfig, getGuildConfigWithApiKey, getConnectorWebhookBinding,
  // Per-guild webhook subscriptions (BYOK view counter)
  setGuildWebhookSubscription, setGuildDefaultWebhookOwner, clearGuildWebhookSubscription,
  enqueueGuildWebhookCleanup, enqueueUnstoredGuildCredential, noteGuildInstallation, enqueueGuildRemoval,
  listCompleteGuildSubscriptionsByOwner, scanGuildSubscriptions, propagateGuildWebhookSubscription,
  claimCredentialCleanup, finishCredentialCleanup, getGuildCleanupSnapshot, restoreGuildInstallation, retireGuildCredential,
  backfillGuildWebhookReferences, migrateGuildWebhookReferences, claimWebhookCleanup, completeWebhookCleanup,
  claimKeyCleanup, completeKeyCleanup,
  // Lifecycle
  close, healthCheck,
  // Test-only: surface the prefixed table-name map so
  // `tests/provisioner-schema-parity.test.js` can pin parity with
  // `scripts/provision-ddb-local.js`. Production callers must NOT
  // reach into this; the leading
  // underscore signals intent. If you find yourself depending on
  // this outside tests, add a real public API instead.
  _TABLES_FOR_TESTING: TABLES,
  // Test-only: clear the per-row decrypt-alarm tracker so a suite
  // that asserts the alarm-fires-on-first-failure semantic starts
  // each test from a clean slate. Production callers MUST NOT use
  // this — production semantics depend on the tracker persisting
  // for the process lifetime.
  _resetDecryptAlarmedForTesting: () => _decryptAlarmedGuilds.clear(),
};
