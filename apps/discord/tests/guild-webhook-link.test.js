
const mockEnsureWebhookSubscription = jest.fn();
const mockDeleteSubscription = jest.fn();
jest.mock('../src/qurl-webhook-registrar', () => ({
  ...jest.requireActual('../src/qurl-webhook-registrar'),
  ensureWebhookSubscription: mockEnsureWebhookSubscription,
  deleteSubscription: mockDeleteSubscription,
}));

const mockEnqueueGuildWebhookCleanup = jest.fn();
const mockSetGuildWebhookSubscription = jest.fn();
const mockSetGuildDefaultWebhookOwner = jest.fn();
const mockPropagateGuildWebhookSubscription = jest.fn();
jest.mock('../src/store', () => ({
  enqueueGuildWebhookCleanup: mockEnqueueGuildWebhookCleanup,
  setGuildWebhookSubscription: mockSetGuildWebhookSubscription,
  setGuildDefaultWebhookOwner: mockSetGuildDefaultWebhookOwner,
  propagateGuildWebhookSubscription: mockPropagateGuildWebhookSubscription,
  healthCheck: jest.fn(),
}));

const mockUpsertGuild = jest.fn();
const mockEnsureDefaultOwnerCacheEntry = jest.fn();
const mockRemoveGuild = jest.fn();
const mockResolveDefaultOwnerForApiKey = jest.fn();
jest.mock('../src/webhook-subscriptions', () => ({
  upsertGuild: mockUpsertGuild,
  ensureDefaultOwnerCacheEntry: mockEnsureDefaultOwnerCacheEntry,
  removeGuild: mockRemoveGuild,
  resolveDefaultOwnerForApiKey: mockResolveDefaultOwnerForApiKey,
  resolveConnectorOwnerForApiKey: jest.fn().mockResolvedValue(null),
  isPrimed: () => true,
  getSecretForOwner: () => null,
  start: jest.fn(),
  stop: jest.fn(),
  scanOnce: jest.fn(),
  _resetForTesting: jest.fn(),
}));

const mockAudit = jest.fn();
const mockWarn = jest.fn();
const mockInfo = jest.fn();
const mockError = jest.fn();
jest.mock('../src/logger', () => ({
  info: mockInfo,
  warn: mockWarn,
  error: mockError,
  debug: jest.fn(),
  audit: mockAudit,
}));

process.env.QURL_API_KEY = 'lv_test_link';
process.env.QURL_ENDPOINT = 'https://qurl.example';
process.env.QURL_WEBHOOK_SECRET = 'whsec_guild_link_test_secret';
process.env.BASE_URL = 'http://localhost:3000';
process.env.AWS_REGION = 'us-east-2';
process.env.DDB_TABLE_PREFIX = 'qurl-bot-discord-test-';

const {
  linkGuildWebhookSubscription, fireAndForgetLinkGuildWebhookSubscription, LINK_RESULTS,
} = require('../src/guild-webhook-link');
const { AUDIT_EVENTS, SETUP_VIA } = require('../src/constants');

beforeEach(() => {
  jest.clearAllMocks();
  mockEnsureWebhookSubscription.mockResolvedValue({
    webhookId: 'wh_ok',
    secret: 'sec_ok',
    action: 'created',
    ownerId: 'usr_ok',
  });
  mockEnqueueGuildWebhookCleanup.mockResolvedValue('cleanup-job');
  mockSetGuildWebhookSubscription.mockResolvedValue();
  mockSetGuildDefaultWebhookOwner.mockResolvedValue();
  mockPropagateGuildWebhookSubscription.mockResolvedValue({ updated: 0, failed: 0, skipped: 0 });
  mockDeleteSubscription.mockResolvedValue();
  mockResolveDefaultOwnerForApiKey.mockResolvedValue(null);
});

describe('linkGuildWebhookSubscription — partial-failure cleanup', () => {
  it.each(['created', 'rotated', 'reused'])('does not delete a possibly shared %s subscription after a local failure', async (action) => {
    mockEnsureWebhookSubscription.mockResolvedValueOnce({
      webhookId: 'wh-shared', secret: 'sec-shared', ownerId: 'owner-shared', action,
    });
    mockSetGuildWebhookSubscription.mockRejectedValueOnce(new Error('write reply lost'));
    await linkGuildWebhookSubscription({ guildId: 'g-shared', apiKey: 'shared-key' });
    expect(mockEnqueueGuildWebhookCleanup).toHaveBeenCalledWith(expect.objectContaining({ webhookSecret: 'sec-shared' }));
    expect(mockDeleteSubscription).not.toHaveBeenCalled();
  });

  it('queues cleanup when setGuildWebhookSubscription throws', async () => {
    mockSetGuildWebhookSubscription.mockRejectedValueOnce(new Error('DDB throttled'));
    const result = await linkGuildWebhookSubscription({
      guildId: 'g1', apiKey: 'lv_guild_1',
    });
    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.PERSIST_FAILED });
    expect(mockEnqueueGuildWebhookCleanup).toHaveBeenCalledWith({
      apiKey: 'lv_guild_1', webhookId: 'wh_ok', webhookOwnerId: 'usr_ok', webhookSecret: 'sec_ok', guildId: 'g1',
    });
    expect(mockDeleteSubscription).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({ reason: LINK_RESULTS.PERSIST_FAILED, guild_id: 'g1' }),
    );
  });

  it('defers cleanup + emits OWNER_MISSING failure audit when registrar response lacks ownerId', async () => {
    mockEnsureWebhookSubscription.mockResolvedValueOnce({
      webhookId: 'wh_no_owner', secret: 'sec_x', action: 'created', ownerId: undefined,
    });
    const result = await linkGuildWebhookSubscription({
      guildId: 'g2', apiKey: 'lv_guild_2',
    });
    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.OWNER_MISSING });
    expect(mockEnqueueGuildWebhookCleanup).toHaveBeenCalledWith(expect.objectContaining({
      webhookId: 'wh_no_owner', webhookOwnerId: undefined, webhookSecret: 'sec_x',
    }));
    expect(mockDeleteSubscription).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({ reason: LINK_RESULTS.OWNER_MISSING }),
    );
  });

  it('emits REGISTER_FAILED audit when ensureWebhookSubscription throws', async () => {
    mockEnsureWebhookSubscription.mockRejectedValueOnce(new Error('qurl-service 502'));
    const result = await linkGuildWebhookSubscription({
      guildId: 'g3', apiKey: 'lv_guild_3',
    });
    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.REGISTER_FAILED });
    expect(mockDeleteSubscription).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({ reason: LINK_RESULTS.REGISTER_FAILED }),
    );
  });

  it('keeps a different owner on the per-guild path and publishes the result', async () => {
    const result = await linkGuildWebhookSubscription({
      guildId: 'g_happy', apiKey: 'lv_guild_happy',
    });
    expect(result).toEqual({ ok: true, action: 'created' });
    expect(mockResolveDefaultOwnerForApiKey).toHaveBeenCalledWith(
      'lv_guild_happy', { bridgeUrl: 'http://localhost:3000/webhooks/qurl' },
    );
    expect(mockEnsureWebhookSubscription).toHaveBeenCalledTimes(1);
    expect(mockEnsureWebhookSubscription).toHaveBeenCalledWith(
      expect.objectContaining({ apiKey: 'lv_guild_happy' }),
    );
    expect(mockSetGuildWebhookSubscription).toHaveBeenCalledWith('g_happy', {
      webhookId: 'wh_ok', webhookSecret: 'sec_ok', webhookOwnerId: 'usr_ok',
    });
    expect(mockSetGuildDefaultWebhookOwner).not.toHaveBeenCalled();
    expect(mockUpsertGuild).toHaveBeenCalledWith({
      guildId: 'g_happy', ownerId: 'usr_ok', webhookId: 'wh_ok', webhookSecret: 'sec_ok',
    });
    expect(mockEnsureDefaultOwnerCacheEntry).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED,
      expect.objectContaining({ guild_id: 'g_happy', action: 'created' }),
    );
  });
});

describe('linkGuildWebhookSubscription — default-owner failures', () => {
  it('fails closed when owner resolution throws', async () => {
    const resolutionError = Object.assign(new Error('qurl-service 502'), {
      code: 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED',
    });
    mockResolveDefaultOwnerForApiKey.mockRejectedValueOnce(resolutionError);

    const result = await linkGuildWebhookSubscription({ guildId: 'g_resolve', apiKey: 'lv_x' });

    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.REGISTER_FAILED });
    expect(mockEnsureWebhookSubscription).not.toHaveBeenCalled();
    expect(mockSetGuildDefaultWebhookOwner).not.toHaveBeenCalled();
    expect(mockSetGuildWebhookSubscription).not.toHaveBeenCalled();
    expect(mockEnsureDefaultOwnerCacheEntry).not.toHaveBeenCalled();
    expect(mockUpsertGuild).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({
        guild_id: 'g_resolve',
        reason: LINK_RESULTS.REGISTER_FAILED,
        stage: 'owner-resolution',
        error_code: 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED',
      }),
    );
    expect(mockAudit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED,
      expect.anything(),
    );
    expect(mockWarn).toHaveBeenCalledWith(
      'Per-guild webhook owner resolution failed',
      { error: 'qurl-service 502', guildId: 'g_resolve' },
    );
  });

  it('reports persistence failure after the pre-persist cache check', async () => {
    mockResolveDefaultOwnerForApiKey.mockResolvedValueOnce('usr_default');
    const persistenceError = Object.assign(new Error('default secret conflict'), {
      code: 'DEFAULT_WEBHOOK_SECRET_CONFLICT',
    });
    mockSetGuildDefaultWebhookOwner.mockRejectedValueOnce(persistenceError);

    const result = await linkGuildWebhookSubscription({ guildId: 'g_persist', apiKey: 'lv_x' });

    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.PERSIST_FAILED });
    expect(mockEnsureWebhookSubscription).not.toHaveBeenCalled();
    expect(mockEnsureDefaultOwnerCacheEntry).toHaveBeenCalledWith('usr_default');
    expect(mockSetGuildDefaultWebhookOwner).toHaveBeenCalledWith(
      'g_persist', {
        webhookOwnerId: 'usr_default',
        expectedDefaultWebhookSecret: 'whsec_guild_link_test_secret',
        expectedApiKey: 'lv_x',
      },
    );
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({
        guild_id: 'g_persist',
        reason: LINK_RESULTS.PERSIST_FAILED,
        stage: 'default-owner-persist',
        error_code: 'DEFAULT_WEBHOOK_SECRET_CONFLICT',
      }),
    );
    expect(mockAudit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED,
      expect.anything(),
    );
    expect(mockWarn).toHaveBeenCalledWith(
      'Default webhook owner mapping persist failed',
      { error: 'default secret conflict', guildId: 'g_persist' },
    );
  });

  it('reports a failed link without converting the row when the local cache check rejects', async () => {
    mockResolveDefaultOwnerForApiKey.mockResolvedValueOnce('usr_default');
    mockEnsureDefaultOwnerCacheEntry.mockImplementationOnce(() => {
      const err = new Error('cache rejected');
      err.code = 'DEFAULT_WEBHOOK_SECRET_CONFLICT';
      throw err;
    });

    const result = await linkGuildWebhookSubscription({ guildId: 'g_cache', apiKey: 'lv_x' });

    expect(result).toEqual({ ok: false, reason: 'register-failed' });
    expect(mockSetGuildDefaultWebhookOwner).not.toHaveBeenCalled();
    expect(mockError).toHaveBeenCalledWith(
      'subs.ensureDefaultOwnerCacheEntry rejected (existing cache retained; registry scan remains authoritative)',
      expect.objectContaining({ guildId: 'g_cache', error: 'cache rejected' }),
    );
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.objectContaining({
        guild_id: 'g_cache', stage: 'default-owner-cache', error_code: 'DEFAULT_WEBHOOK_SECRET_CONFLICT',
      }),
    );
    expect(mockAudit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED,
      expect.anything(),
    );
  });
});

describe('linkGuildWebhookSubscription — URL-migration sweep kill-switch (#827)', () => {
  it('passes urlMigrationSweepEnabled=true when the env var is unset (default safe for single-host)', async () => {
    const oldEnv = process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
    delete process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
    try {
      await linkGuildWebhookSubscription({ guildId: 'g_default', apiKey: 'lv_x' });
      const call = mockEnsureWebhookSubscription.mock.calls[0][0];
      expect(call.urlMigrationSweepEnabled).toBe(true);
    } finally {
      if (oldEnv === undefined) delete process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
      else process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP = oldEnv;
    }
  });

  it.each([
    ['1', false],     // disable
    ['true', false],  // disable
    ['TRUE', false],  // case-insensitive
    ['yes', false],   // disable
    ['on', false],    // disable
    [' 1 ', false],   // whitespace tolerated
  ])('passes urlMigrationSweepEnabled=false when env var is %s (kill-switch covers the bot path)', async (envValue, expectedEnabled) => {
    const oldEnv = process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
    process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP = envValue;
    try {
      await linkGuildWebhookSubscription({ guildId: 'g_disabled', apiKey: 'lv_x' });
      const call = mockEnsureWebhookSubscription.mock.calls[0][0];
      expect(call.urlMigrationSweepEnabled).toBe(expectedEnabled);
    } finally {
      if (oldEnv === undefined) delete process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
      else process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP = oldEnv;
    }
  });

  it.each([
    ['0', true],      // intuitive "disabled=0" actually KEEPS sweep enabled (footgun guard)
    ['false', true],
    ['no', true],
    ['off', true],
    ['', true],
    ['random-string', true], // not in truthy allowlist
  ])('treats env var %s as ENABLED (no surprise from non-truthy literals)', async (envValue, expectedEnabled) => {
    const oldEnv = process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
    process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP = envValue;
    try {
      await linkGuildWebhookSubscription({ guildId: 'g_kept', apiKey: 'lv_x' });
      const call = mockEnsureWebhookSubscription.mock.calls[0][0];
      expect(call.urlMigrationSweepEnabled).toBe(expectedEnabled);
    } finally {
      if (oldEnv === undefined) delete process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP;
      else process.env.QURL_WEBHOOK_REGISTRAR_DISABLE_URL_MIGRATION_SWEEP = oldEnv;
    }
  });

  it('interpolates the shared DISCORD_BOT_VIEW_COUNTER_DESCRIPTION_PREFIX into the description (drift safety)', async () => {
    await linkGuildWebhookSubscription({ guildId: 'g_desc', apiKey: 'lv_x', descriptionContext: 'via=test' });
    const call = mockEnsureWebhookSubscription.mock.calls[0][0];
    expect(call.description).toBe('Discord bot view counter (guild=g_desc, via=test)');
  });
});

describe('linkGuildWebhookSubscription — propagation parameter', () => {
  it('passes the just-linked guildId to propagate so primary is skipped', async () => {
    await linkGuildWebhookSubscription({
      guildId: 'g_primary', apiKey: 'lv_test',
    });
    expect(mockPropagateGuildWebhookSubscription).toHaveBeenCalledWith(
      'usr_ok',
      { webhookId: 'wh_ok', webhookSecret: 'sec_ok', excludeGuildId: 'g_primary' },
    );
  });

  it('emits PROPAGATE_PARTIAL audit (NOT REGISTER_FAILED) when propagate.failed > 0', async () => {
    mockPropagateGuildWebhookSubscription.mockResolvedValueOnce({ updated: 1, failed: 2, skipped: 3 });
    const result = await linkGuildWebhookSubscription({
      guildId: 'g_partial', apiKey: 'lv_x',
    });
    expect(result).toEqual({ ok: true, action: 'created' });
    expect(mockAudit).toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_PROPAGATE_PARTIAL,
      expect.objectContaining({
        guild_id: 'g_partial', failed: 2, updated: 1, skipped: 3,
      }),
    );
    const registerFailedCalls = mockAudit.mock.calls.filter(
      ([event]) => event === AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
    );
    expect(registerFailedCalls).toHaveLength(0);
  });

  it('logs CAS-skipped siblings without emitting a partial-failure audit', async () => {
    mockPropagateGuildWebhookSubscription.mockResolvedValueOnce({ updated: 0, failed: 0, skipped: 1 });

    const result = await linkGuildWebhookSubscription({ guildId: 'g_raced', apiKey: 'lv_x' });

    expect(result).toEqual({ ok: true, action: 'created' });
    expect(mockInfo).toHaveBeenCalledWith(
      'Per-guild webhook secret propagation skipped concurrently changed siblings',
      expect.objectContaining({ guildId: 'g_raced', skipped: 1 }),
    );
    expect(mockAudit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_PROPAGATE_PARTIAL,
      expect.anything(),
    );
    expect(mockAudit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
      expect.anything(),
    );
  });
});

describe('linkGuildWebhookSubscription — cleanup enqueue failure', () => {
  it('audits a queue failure without deleting the subscription or exposing the error body', async () => {
    mockSetGuildWebhookSubscription.mockRejectedValueOnce(new Error('DDB unavailable'));
    mockEnqueueGuildWebhookCleanup.mockRejectedValueOnce(new Error('PRIVATE credential body'));
    const result = await linkGuildWebhookSubscription({ guildId: 'g-queue-fail', apiKey: 'secret-key' });
    expect(result).toEqual({ ok: false, reason: LINK_RESULTS.PERSIST_FAILED });
    expect(mockDeleteSubscription).not.toHaveBeenCalled();
    expect(mockAudit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_DELETE_FAILED,
      expect.objectContaining({ guild_id: 'g-queue-fail', path: 'cleanup-enqueue' }));
    expect(JSON.stringify(mockWarn.mock.calls)).not.toContain('PRIVATE credential body');
    expect(JSON.stringify(mockWarn.mock.calls)).not.toContain('secret-key');
    expect(JSON.stringify(mockWarn.mock.calls)).not.toContain('sec_ok');
  });
});

describe('fireAndForgetLinkGuildWebhookSubscription — door normalization', () => {
  const logger = require('../src/logger');

  it.each([
    [SETUP_VIA.PASTE, 'paste'],
    ['OAuth', 'unknown'],
    [undefined, 'unknown'],
    ['oauth), configuredBy=attacker', 'unknown'],
  ])('records door %p as via=%s, like the setup audit', async (via, expected) => {
    await fireAndForgetLinkGuildWebhookSubscription({ guildId: 'g_ff', apiKey: 'lv_x', via, configuredBy: 'u-1' });
    const call = mockEnsureWebhookSubscription.mock.calls[0][0];
    expect(call.description).toBe(`Discord bot view counter (guild=g_ff, via=${expected}, configuredBy=u-1)`);
  });

  it('warns once when the wrapper records an unrecognized door', async () => {
    await fireAndForgetLinkGuildWebhookSubscription({ guildId: 'g_ff', apiKey: 'lv_x', via: 'OAuth', configuredBy: 'u-1' });
    expect(logger.warn).toHaveBeenCalledWith(
      'Unrecognized setup door in subscription description; recording via=unknown',
      { via: 'OAuth', via_type: 'string', guildId: 'g_ff' },
    );
    expect(logger.warn.mock.calls.filter(([msg]) => msg.startsWith('Unrecognized setup door'))).toHaveLength(1);
  });

  it('still links when the door warning throws', async () => {
    logger.warn.mockImplementationOnce(() => { throw new Error('EPIPE'); });
    await fireAndForgetLinkGuildWebhookSubscription({ guildId: 'g_ff', apiKey: 'lv_x', via: 'OAuth', configuredBy: 'u-1' });
    expect(mockEnsureWebhookSubscription).toHaveBeenCalledTimes(1);
  });

  it('does not warn for a known door', async () => {
    await fireAndForgetLinkGuildWebhookSubscription({ guildId: 'g_ff', apiKey: 'lv_x', via: SETUP_VIA.OAUTH, configuredBy: 'u-1' });
    expect(logger.warn.mock.calls.filter(([msg]) => msg.startsWith('Unrecognized setup door'))).toHaveLength(0);
  });
});

describe('setup wait and shutdown drain', () => {
  beforeEach(() => jest.useFakeTimers());
  afterEach(() => jest.useRealTimers());

  function freshLinks() {
    let links;
    jest.isolateModules(() => { links = require('../src/guild-webhook-link'); });
    return links;
  }

  function pendingRegistration() {
    let resolve;
    const promise = new Promise(r => { resolve = r; });
    mockEnsureWebhookSubscription.mockReturnValueOnce(promise);
    return () => resolve({ webhookId: 'wh_drain', secret: 'sec_drain', action: 'created', ownerId: 'usr_drain' });
  }
  const args = { guildId: 'g_drain', apiKey: 'lv_other', via: SETUP_VIA.PASTE, configuredBy: 'u-1' };

  test('completed setup confirms the webhook and clears its wait timer', async () => {
    const links = freshLinks();
    await expect(links.linkGuildWebhookSubscriptionForSetup(args)).resolves.toBe(true);
    await expect(links.drainGuildWebhookSubscriptions()).resolves.toBe(true);
    expect(jest.getTimerCount()).toBe(0);
  });

  test('timed-out setup keeps accepted work tracked until shutdown can drain it', async () => {
    const links = freshLinks();
    const finish = pendingRegistration();
    const setup = links.linkGuildWebhookSubscriptionForSetup(args);
    await jest.advanceTimersByTimeAsync(require('../src/config').QURL_WEBHOOK_SETUP_WAIT_MS);
    await expect(setup).resolves.toBe(false);
    expect(mockSetGuildWebhookSubscription).not.toHaveBeenCalled();
    let drained = false;
    const drain = links.drainGuildWebhookSubscriptions().then(result => { drained = result; });
    await jest.advanceTimersByTimeAsync(0);
    expect(drained).toBe(false);
    finish();
    await drain;
    expect(drained).toBe(true);
    expect(mockSetGuildWebhookSubscription).toHaveBeenCalled();
    expect(jest.getTimerCount()).toBe(0);
  });

  test('shutdown stops accepting new links and returns after its bounded wait', async () => {
    const links = freshLinks();
    const finish = pendingRegistration();
    const task = links.fireAndForgetLinkGuildWebhookSubscription(args);
    const drain = links.drainGuildWebhookSubscriptions();
    await expect(links.fireAndForgetLinkGuildWebhookSubscription(args)).resolves.toEqual({ ok: false, reason: LINK_RESULTS.SHUTTING_DOWN });
    expect(mockAudit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED, { guild_id: args.guildId, reason: LINK_RESULTS.SHUTTING_DOWN });
    await jest.advanceTimersByTimeAsync(10_000);
    await expect(drain).resolves.toBe(false);
    expect(mockWarn).toHaveBeenCalledWith('Guild webhook link shutdown drain timed out', { in_flight: 1 });
    finish();
    await task;
    expect(jest.getTimerCount()).toBe(0);
  });

  test('primary persistence confirms setup while sibling propagation remains tracked', async () => {
    const links = freshLinks();
    let finishPropagation;
    mockPropagateGuildWebhookSubscription.mockReturnValueOnce(new Promise(resolve => { finishPropagation = resolve; }));
    const setup = links.linkGuildWebhookSubscriptionForSetup(args);
    let confirmed;
    setup.then(value => { confirmed = value; });
    try {
      await jest.advanceTimersByTimeAsync(0);
      expect(mockSetGuildWebhookSubscription).toHaveBeenCalled();
      expect(confirmed).toBe(true);
      let drained = false;
      const drain = links.drainGuildWebhookSubscriptions().then(value => { drained = value; });
      await jest.advanceTimersByTimeAsync(0);
      expect(drained).toBe(false);
      finishPropagation({ updated: 0, failed: 0, skipped: 0 });
      await drain;
      expect(drained).toBe(true);
      expect(mockAudit.mock.calls.filter(([event]) => event === AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTERED)).toHaveLength(1);
    } finally {
      finishPropagation({ updated: 0, failed: 0, skipped: 0 });
      await setup;
    }
  });

  test('cleanup enqueue remains part of the accepted shutdown work', async () => {
    const links = freshLinks();
    let finishEnqueue;
    mockSetGuildWebhookSubscription.mockRejectedValueOnce(new Error('persist unavailable'));
    mockEnqueueGuildWebhookCleanup.mockReturnValueOnce(new Promise(resolve => { finishEnqueue = resolve; }));
    const task = links.fireAndForgetLinkGuildWebhookSubscription(args);
    try {
      await jest.advanceTimersByTimeAsync(0);
      expect(mockEnqueueGuildWebhookCleanup).toHaveBeenCalled();
      let drained = false;
      const drain = links.drainGuildWebhookSubscriptions().then(value => { drained = value; });
      await jest.advanceTimersByTimeAsync(0);
      expect(drained).toBe(false);
      finishEnqueue();
      await drain;
      expect(drained).toBe(true);
    } finally { finishEnqueue(); await task; }
  });

  test.each([false, true])('shutdown preserves the session and storage budget (fatal=%s)', async fatal => {
    const fs = require('node:fs');
    const path = require('node:path');
    const vm = require('node:vm');
    const { runGracefulShutdown } = require('../src/gateway-shutdown-helpers');
    const source = fs.readFileSync(path.join(__dirname, '../src/index.js'), 'utf8');
    const start = source.indexOf('async function gracefulShutdownTeardown(');
    const end = source.indexOf('async function pushHandoffShutdown(', start);
    expect(start).toBeGreaterThan(0);
    expect(end).toBeGreaterThan(start);
    const links = freshLinks();
    const finish = pendingRegistration();
    const task = links.fireAndForgetLinkGuildWebhookSubscription(args);
    const order = [];
    const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
    const exit = jest.fn(code => order.push(`exit:${code}`));
    const globals = {
      identifyFatalRequested: fatal, mintFailureCanaryTimer: null, clearInterval,
      isShuttingDown: false, httpServer: {}, logger: { info: mockInfo, warn: mockWarn, error: mockError },
      tryClose: async () => { order.push('http'); await sleep(fatal ? 5000 : 6000); },
      stopServerIntervals: () => order.push('intervals'),
      eventConsumer: { stop: async () => order.push('consumer') },
      eventPublisher: { stop: async () => { order.push('publisher'); await sleep(fatal ? 3000 : 4000); } },
      stopAcceptingGuildWebhookSubscriptions: () => { order.push('admission-stop'); links.stopAcceptingGuildWebhookSubscriptions(); },
      drainGuildWebhookSubscriptions: async () => { order.push('link-start'); await links.drainGuildWebhookSubscriptions(); order.push('link-end'); },
      dispatchProbe: { stop: () => order.push('probe-stop') },
      credentialCleanup: { stop: async () => order.push('cleanup-stop') },
      gatewayHeartbeatTimer: null, activeGuildCountTimer: null,
      config: { ENABLE_GATEWAY_HOT_STANDBY: true, ENABLE_GATEWAY_RESUME: true },
      controlChannelServer: {}, connectionWatchdog: {}, gatewayLeader: {},
      stopGatewayHotStandby: async () => order.push('control'),
      isGateway: true, gatewayShim: { stop: async () => order.push('seal') },
      discordShutdown: async () => order.push('discord'), db: { close: async () => { await sleep(fatal ? 1000 : 2000); order.push('storage'); } },
      runGracefulShutdown: options => runGracefulShutdown({ ...options, exit }),
    };
    vm.createContext(globals);
    vm.runInContext(source.slice(start, end), globals);
    const shutdown = globals.gracefulShutdown(fatal ? 1 : 0, { awaitGatewayLeader: !fatal });
    try {
      await jest.advanceTimersByTimeAsync(23000);
      await shutdown;
      expect(order).toEqual(['admission-stop', 'probe-stop', 'cleanup-stop', 'http', 'intervals', 'consumer', 'publisher',
        ...(fatal ? [] : ['link-start', 'link-end']), 'control', 'seal', 'storage', `exit:${fatal ? 1 : 0}`]);
      expect(exit).toHaveBeenCalledTimes(1);
    } finally { finish(); await task; }
  });

  test('active push handoff stops new link admissions before starting the handoff', async () => {
    const fs = require('node:fs');
    const path = require('node:path');
    const vm = require('node:vm');
    const source = fs.readFileSync(path.join(__dirname, '../src/index.js'), 'utf8');
    const start = source.indexOf('async function pushHandoffShutdown(');
    const end = source.indexOf('async function signalShutdown(', start);
    expect(start).toBeGreaterThan(0);
    expect(end).toBeGreaterThan(start);
    const links = freshLinks();
    const globals = {
      isShuttingDown: false, gatewayLeader: {}, connectionWatchdog: {}, eventPublisher: {}, logger: {},
      dispatchProbe: { stop: jest.fn() },
      gatewayShim: { stop: jest.fn().mockResolvedValue(undefined) },
      stopAcceptingGuildWebhookSubscriptions: links.stopAcceptingGuildWebhookSubscriptions,
      runPushHandoffShutdown: async () => {
        expect(globals.gatewayShim.stop).toHaveBeenCalledWith({ flushFinal: false });
        await expect(links.linkGuildWebhookSubscriptionForSetup(args)).resolves.toBe(false);
        expect(mockEnsureWebhookSubscription).not.toHaveBeenCalled();
        expect(mockAudit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED,
          expect.objectContaining({ reason: 'shutting-down' }));
      },
    };
    vm.createContext(globals);
    vm.runInContext(source.slice(start, end), globals);
    await globals.pushHandoffShutdown();
    expect(globals.dispatchProbe.stop).toHaveBeenCalledTimes(1);
  });

  test('known registration failure gives partial setup without changing its audit', async () => {
    const links = freshLinks();
    mockEnsureWebhookSubscription.mockRejectedValueOnce(new Error('upstream unavailable'));
    await expect(links.linkGuildWebhookSubscriptionForSetup(args)).resolves.toBe(false);
    expect(mockAudit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED, expect.any(Object));
    await expect(links.drainGuildWebhookSubscriptions()).resolves.toBe(true);
    expect(jest.getTimerCount()).toBe(0);
  });
});

test.each([
  [false, false, true],
  [true, true, true],
  [true, false, false],
])('session flush respects hot-standby=%s and current ownership=%s', async (hotStandby, ownsLock, flushFinal) => {
  const fs = require('node:fs');
  const path = require('node:path');
  const vm = require('node:vm');
  const source = fs.readFileSync(path.join(__dirname, '../src/index.js'), 'utf8');
  const start = source.indexOf('  if (isGateway && config.ENABLE_GATEWAY_RESUME && gatewayShim) {', source.indexOf('async function gracefulShutdownTeardown('));
  const end = source.indexOf('  } else if', start);
  const gatewayShim = { stop: jest.fn().mockResolvedValue(undefined) };
  await vm.runInNewContext(`(async () => { ${source.slice(start, end)} } })()`, {
    isGateway: true, config: { ENABLE_GATEWAY_RESUME: true, ENABLE_GATEWAY_HOT_STANDBY: hotStandby },
    gatewayShim, gatewayLeader: { isHoldingLock: () => ownsLock }, logger: { error: jest.fn() },
  });
  expect(gatewayShim.stop).toHaveBeenCalledWith({ flushFinal });
});
