
const realFetch = global.fetch;

const mockScan = jest.fn();
jest.mock('../src/store', () => ({
  scanGuildSubscriptions: mockScan,
  setDefaultGuildOwner: jest.fn().mockResolvedValue(undefined),
}));

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

process.env.QURL_API_KEY = 'lv_test_abc';
process.env.QURL_ENDPOINT = 'https://qurl.layerv.ai';
process.env.QURL_WEBHOOK_SECRET = 'whsec_default_key_secret_value';
process.env.BASE_URL = 'http://localhost:3000';
process.env.AWS_REGION = 'us-east-2';
process.env.DDB_TABLE_PREFIX = 'qurl-bot-discord-test-';

const subs = require('../src/webhook-subscriptions');

beforeEach(() => {
  subs._resetForTesting();
  mockScan.mockReset();
  global.fetch = jest.fn(async () => {
    const body = { data: [{ owner_id: 'usr_default', webhook_id: 'wh_default' }] };
    return { ok: true, status: 200, text: async () => JSON.stringify(body) };
  });
});

afterAll(() => {
  global.fetch = realFetch;
});

describe('webhook-subscriptions registry — priming + lookup', () => {
  it('keeps BYOK delivery primed when the default owner marker cannot be saved', async () => {
    const db = require('../src/store');
    db.setDefaultGuildOwner.mockRejectedValueOnce(Object.assign(new Error('conflict'), { name: 'ConditionalCheckFailedException' }));
    mockScan.mockResolvedValueOnce([{ guildId: 'g1', webhookId: 'wh_g1', webhookSecret: 'byok-secret', webhookOwnerId: 'owner-byok' }]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('owner-byok')).toBe('byok-secret');
    expect(subs.getSecretForOwner('usr_default')).toBeNull();
    expect(require('../src/logger').warn).toHaveBeenCalledWith(
      'default-key owner marker unavailable (BYOK path unaffected)',
      { error_code: 'DEFAULT_WEBHOOK_OWNER_MARKER_CONFLICT', consecutiveFailures: 1 },
    );
  });
  it('pages once for persistent marker failure and resets after empty discovery', async () => {
    const db = require('../src/store');
    const logger = require('../src/logger');
    logger.audit.mockClear();
    mockScan.mockResolvedValue([]);
    for (let i = 0; i < 4; i++) {
      db.setDefaultGuildOwner.mockRejectedValueOnce(Object.assign(new Error('conflict'), { name: 'ConditionalCheckFailedException' }));
      // eslint-disable-next-line no-await-in-loop
      await subs.scanOnce();
    }
    const pages = () => logger.audit.mock.calls.filter(([event]) => event === 'qurl_webhook_default_discovery_fail');
    expect(pages()).toHaveLength(1);
    expect(pages()[0][1].error_code).toBe('DEFAULT_WEBHOOK_OWNER_MARKER_CONFLICT');
    global.fetch.mockResolvedValueOnce({ ok: true, text: async () => JSON.stringify({ data: [] }) });
    await subs.scanOnce();
    for (let i = 0; i < 3; i++) {
      global.fetch = jest.fn(async () => ({ ok: false, status: 503, text: async () => '' }));
      // eslint-disable-next-line no-await-in-loop
      await subs.scanOnce();
    }
    expect(pages()).toHaveLength(2);
  });

  it('returns null + isPrimed()=false before any scan completes', () => {
    expect(subs.isPrimed()).toBe(false);
    expect(subs.getSecretForOwner('usr_test')).toBeNull();
  });

  it('populates the map + flips isPrimed after a successful scanOnce', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh_g1', webhookSecret: 'sec_g1', webhookOwnerId: 'usr_a' },
    ]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_a')).toBe('sec_g1');
    expect(subs.getSecretForOwner('usr_unknown')).toBeNull();
  });

  it('folds the default-key owner in via GET /v1/webhooks discovery', async () => {
    mockScan.mockResolvedValueOnce([]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    // discoverDefaultOwnerId returned usr_default + QURL_WEBHOOK_SECRET
    // env is wired as the default secret.
    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_default_key_secret_value');
  });

  it('rebuilds (not merges) on each scan — a removed row drops from the cache', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh_g1', webhookSecret: 'sec_a', webhookOwnerId: 'usr_a' },
      { guildId: 'g2', webhookId: 'wh_g2', webhookSecret: 'sec_b', webhookOwnerId: 'usr_b' },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_a')).toBe('sec_a');
    expect(subs.getSecretForOwner('usr_b')).toBe('sec_b');

    mockScan.mockResolvedValueOnce([
      { guildId: 'g2', webhookId: 'wh_g2', webhookSecret: 'sec_b', webhookOwnerId: 'usr_b' },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_a')).toBeNull();
    expect(subs.getSecretForOwner('usr_b')).toBe('sec_b');
  });
});

describe('webhook-subscriptions registry — multi-guild-shared-owner', () => {
  it('coalesces N rows sharing an owner_id into one cache entry', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh_shared', webhookSecret: 'sec_shared', webhookOwnerId: 'usr_admin' },
      { guildId: 'g2', webhookId: 'wh_shared', webhookSecret: 'sec_shared', webhookOwnerId: 'usr_admin' },
      { guildId: 'g3', webhookId: 'wh_shared', webhookSecret: 'sec_shared', webhookOwnerId: 'usr_admin' },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_admin')).toBe('sec_shared');
  });

  it('picks the secret from the most-recently-updated row on rotate-drift', async () => {
    mockScan.mockResolvedValueOnce([
      {
        guildId: 'g1', webhookId: 'wh_v1', webhookSecret: 'sec_stale', webhookOwnerId: 'usr_admin',
        updatedAt: '2026-05-01T00:00:00.000Z',
      },
      {
        guildId: 'g2', webhookId: 'wh_v2', webhookSecret: 'sec_fresh', webhookOwnerId: 'usr_admin',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_admin')).toBe('sec_fresh');
  });

  it('picks the most-recently-updated row regardless of scan order', async () => {
    mockScan.mockResolvedValueOnce([
      {
        guildId: 'g2', webhookId: 'wh_v2', webhookSecret: 'sec_fresh', webhookOwnerId: 'usr_admin',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
      {
        guildId: 'g1', webhookId: 'wh_v1', webhookSecret: 'sec_stale', webhookOwnerId: 'usr_admin',
        updatedAt: '2026-05-01T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_admin')).toBe('sec_fresh');
  });

  it('treats missing updatedAt as oldest (legacy row never beats a timestamped one)', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g_legacy', webhookId: 'wh_legacy', webhookSecret: 'sec_legacy', webhookOwnerId: 'usr_admin' },
      {
        guildId: 'g_new', webhookId: 'wh_new', webhookSecret: 'sec_new', webhookOwnerId: 'usr_admin',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_admin')).toBe('sec_new');
  });
});

describe('webhook-subscriptions registry — concurrent upsert during scan', () => {
  it('preserves an upsertGuild entry written while scanOnce is awaiting', async () => {
    let resolveScan;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveScan = resolve; }));
    const scanPromise = subs.scanOnce();
    subs.upsertGuild({
      guildId: 'g_race', ownerId: 'usr_race', webhookId: 'wh_race', webhookSecret: 'sec_race',
    });
    resolveScan([]);
    await scanPromise;
    expect(subs.getSecretForOwner('usr_race')).toBe('sec_race');
  });

  it('an in-flight scan cannot resurrect a removed owner', async () => {
    subs.upsertGuild({ guildId: 'gone', ownerId: 'usr_gone', webhookId: 'wh', webhookSecret: 'secret' });
    let resolveScan;
    mockScan.mockImplementationOnce(() => new Promise(resolve => { resolveScan = resolve; }));
    const scanPromise = subs.scanOnce();
    subs.removeGuild({ guildId: 'gone', ownerId: 'usr_gone' });
    resolveScan([{ guild_id: 'gone', webhook_owner_id: 'usr_gone', webhook_id: 'wh', webhook_secret: 'secret' }]);
    await scanPromise;
    expect(subs.getSecretForOwner('usr_gone')).toBeNull();
  });

  it('scan supersedes a pre-scan upsert when DDB row is also present', async () => {
    subs.upsertGuild({
      guildId: 'g_pre', ownerId: 'usr_pre', webhookId: 'wh_pre', webhookSecret: 'sec_pre',
    });
    mockScan.mockResolvedValueOnce([
      {
        guildId: 'g_pre', webhookId: 'wh_pre', webhookSecret: 'sec_pre_from_scan',
        webhookOwnerId: 'usr_pre',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_pre')).toBe('sec_pre_from_scan');
  });

  it('upsert mid-scan overrides scan result for the same owner (rotate-drift race)', async () => {
    let resolveScan;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveScan = resolve; }));
    const scanPromise = subs.scanOnce();
    subs.upsertGuild({
      guildId: 'g_primary', ownerId: 'usr_rot',
      webhookId: 'wh_rot', webhookSecret: 'sec_post_rotate',
    });
    resolveScan([
      {
        guildId: 'g_sibling', webhookId: 'wh_rot', webhookSecret: 'sec_pre_rotate',
        webhookOwnerId: 'usr_rot',
        updatedAt: '2026-05-01T00:00:00.000Z',
      },
    ]);
    await scanPromise;
    expect(subs.getSecretForOwner('usr_rot')).toBe('sec_post_rotate');
  });

  it('keeps a legacy default-owner secret authoritative during the initial scan', async () => {
    let resolveScan;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveScan = resolve; }));
    const scanPromise = subs.scanOnce();

    const ownerId = await subs.resolveDefaultOwnerForApiKey('lv_test_abc');
    subs.ensureDefaultOwnerCacheEntry(ownerId);
    expect(subs.getSecretForOwner('usr_default')).toBeNull();

    resolveScan([{
      guildId: 'g_legacy', webhookId: 'wh_default',
      webhookSecret: 'whsec_active_rotation', webhookOwnerId: 'usr_default',
    }]);
    await scanPromise;

    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_active_rotation');
  });

  it('keeps a complete legacy row authoritative during a later default-owner upsert', async () => {
    mockScan.mockResolvedValueOnce([]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_default_key_secret_value');

    let resolveScan;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveScan = resolve; }));
    const scanPromise = subs.scanOnce();
    subs.ensureDefaultOwnerCacheEntry('usr_default');
    resolveScan([{
      guildId: 'g_legacy', webhookId: 'wh_default',
      webhookSecret: 'whsec_active_rotation', webhookOwnerId: 'usr_default',
    }]);
    await scanPromise;

    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_active_rotation');
  });
});

describe('webhook-subscriptions registry — synchronous local update API', () => {
  it('upsertGuild makes the secret immediately resolvable', () => {
    subs.upsertGuild({
      guildId: 'g_new', ownerId: 'usr_new', webhookId: 'wh_new', webhookSecret: 'sec_new',
    });
    expect(subs.getSecretForOwner('usr_new')).toBe('sec_new');
  });

  it('upsertGuild on an existing owner updates the secret (last-write-wins)', () => {
    subs.upsertGuild({
      guildId: 'g1', ownerId: 'usr_a', webhookId: 'wh_a', webhookSecret: 'sec_v1',
    });
    subs.upsertGuild({
      guildId: 'g1', ownerId: 'usr_a', webhookId: 'wh_a', webhookSecret: 'sec_v2',
    });
    expect(subs.getSecretForOwner('usr_a')).toBe('sec_v2');
  });

  it('removeGuild drops the last guild + clears the cache entry', () => {
    subs.upsertGuild({
      guildId: 'g1', ownerId: 'usr_solo', webhookId: 'wh1', webhookSecret: 'sec1',
    });
    subs.removeGuild({ guildId: 'g1', ownerId: 'usr_solo' });
    expect(subs.getSecretForOwner('usr_solo')).toBeNull();
  });

  it('a cleanup snapshot cannot remove a newer setup from the cache', () => {
    subs.upsertGuild({ guildId: 'g1', ownerId: 'owner', webhookId: 'old', webhookSecret: 'old-secret' });
    const expectedRevision = subs.getMutationRevision();
    subs.upsertGuild({ guildId: 'g1', ownerId: 'owner', webhookId: 'new', webhookSecret: 'new-secret' });
    subs.removeGuild({ guildId: 'g1', ownerId: 'owner', expectedRevision });
    expect(subs.getSecretForOwner('owner')).toBe('new-secret');
  });

  it('removeGuild keeps the entry when sibling guilds remain', () => {
    subs.upsertGuild({
      guildId: 'g1', ownerId: 'usr_admin', webhookId: 'wh_shared', webhookSecret: 'sec_shared',
    });
    subs.upsertGuild({
      guildId: 'g2', ownerId: 'usr_admin', webhookId: 'wh_shared', webhookSecret: 'sec_shared',
    });
    subs.removeGuild({ guildId: 'g1', ownerId: 'usr_admin' });
    expect(subs.getSecretForOwner('usr_admin')).toBe('sec_shared');
  });

  it('removeGuild on a sole-guild owner drops the entry pre-discovery (next scan rediscovers)', async () => {
    subs.upsertGuild({
      guildId: 'g1', ownerId: 'usr_byok', webhookId: 'wh_byok', webhookSecret: 'sec_byok',
    });
    subs.removeGuild({ guildId: 'g1', ownerId: 'usr_byok' });
    expect(subs.getSecretForOwner('usr_byok')).toBeNull();
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh_byok', webhookSecret: 'sec_byok', webhookOwnerId: 'usr_byok' },
    ]);
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_byok')).toBe('sec_byok');
  });
});

describe('webhook-subscriptions registry — scanInFlight re-entrancy guard', () => {
  it('drops an overlapping scanOnce while another is in flight', async () => {
    let resolveFirst;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve; }));
    mockScan.mockResolvedValueOnce([
      { guildId: 'g_second', webhookId: 'wh_2', webhookSecret: 'sec_2', webhookOwnerId: 'usr_2' },
    ]);
    const first = subs.scanOnce();
    const second = subs.scanOnce();
    await second;
    expect(mockScan).toHaveBeenCalledTimes(1);
    resolveFirst([]);
    await first;
  });

  it('returns "skipped" sentinel when another scan is in flight, "completed" otherwise', async () => {
    let resolveFirst;
    mockScan.mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve; }));
    const first = subs.scanOnce();
    const second = await subs.scanOnce();
    expect(second).toBe('skipped');
    resolveFirst([]);
    const firstResult = await first;
    expect(firstResult).toBe('completed');
  });
});

describe('webhook-subscriptions registry — default-key + BYOK owner collision', () => {
  it('does NOT clobber a BYOK entry that shares the default-key owner_id', async () => {
    mockScan.mockResolvedValueOnce([
      {
        guildId: 'g_admin_byok', webhookId: 'wh_byok',
        webhookSecret: 'sec_shared', webhookOwnerId: 'usr_default',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_default')).toBe('sec_shared');
  });

  it('BYOK row wins over default-key when secrets DIFFER for the same owner (chosen behavior)', async () => {
    mockScan.mockResolvedValueOnce([
      {
        guildId: 'g_admin_byok', webhookId: 'wh_byok',
        webhookSecret: 'sec_byok_only',
        webhookOwnerId: 'usr_default',
        updatedAt: '2026-05-21T00:00:00.000Z',
      },
    ]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_default')).toBe('sec_byok_only');
  });

  it('refuses to replace a mismatched legacy cache secret during owner-only linking', async () => {
    mockScan.mockResolvedValueOnce([{
      guildId: 'g_legacy', webhookId: 'wh_legacy',
      webhookSecret: 'whsec_active_rotation', webhookOwnerId: 'usr_default',
    }]);
    await subs.scanOnce();

    expect(() => subs.ensureDefaultOwnerCacheEntry('usr_default'))
      .toThrow(/does not match QURL_WEBHOOK_SECRET/);
    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_active_rotation');
  });
});

describe('webhook-subscriptions registry — default-key discovery', () => {
  it('uses the discovered owner directly for the exact default API key', async () => {
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc'))
      .resolves.toBe('usr_default');
    expect(global.fetch).toHaveBeenCalledTimes(1);
    expect(global.fetch.mock.calls[0][1].headers.Authorization).toBe('Bearer lv_test_abc');
  });

  it('rejects cache updates for an owner other than the discovered default', async () => {
    await subs.resolveDefaultOwnerForApiKey('lv_test_abc');

    expect(() => subs.ensureDefaultOwnerCacheEntry('usr_other'))
      .toThrow(/discovered default owner is required/);
    expect(subs.getSecretForOwner('usr_other')).toBeNull();
  });

  it('reports a missing shared secret separately from an owner mismatch', async () => {
    await subs.resolveDefaultOwnerForApiKey('lv_test_abc');
    const config = require('../src/config');
    const original = config.QURL_WEBHOOK_SECRET;
    config.QURL_WEBHOOK_SECRET = undefined;
    try {
      expect(() => subs.ensureDefaultOwnerCacheEntry('usr_default'))
        .toThrow(/QURL_WEBHOOK_SECRET is required/);
    } finally {
      config.QURL_WEBHOOK_SECRET = original;
    }
  });

  it('does not seed a secret while resolving a different owner before the first scan', async () => {
    global.fetch = jest.fn(async (_url, opts) => {
      const ownerId = opts.headers.Authorization === 'Bearer lv_test_abc'
        ? 'usr_default'
        : 'usr_other';
      return {
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ data: [{ owner_id: ownerId }] }),
      };
    });

    await expect(subs.resolveDefaultOwnerForApiKey('lv_other')).resolves.toBeNull();
    expect(subs.getSecretForOwner('usr_default')).toBeNull();
  });

  it('returns null when the candidate key has no existing subscription', async () => {
    global.fetch = jest.fn(async (_url, opts) => {
      const data = opts.headers.Authorization === 'Bearer lv_test_abc'
        ? [{ owner_id: 'usr_default' }]
        : [];
      return { ok: true, status: 200, text: async () => JSON.stringify({ data }) };
    });

    await expect(subs.resolveDefaultOwnerForApiKey('lv_empty')).resolves.toBeNull();
    expect(global.fetch).toHaveBeenCalledTimes(2);
  });

  it('rejects when the default key has no discoverable subscription', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => JSON.stringify({ data: [] }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_candidate'))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED',
        message: expect.stringMatching(/default subscription owner could not be discovered/),
      });
    expect(global.fetch).toHaveBeenCalledTimes(1);
  });

  it('skips discovery when no shared default secret is configured', async () => {
    const config = require('../src/config');
    const originalSecret = config.QURL_WEBHOOK_SECRET;
    const originalPureByok = config.QURL_WEBHOOK_PURE_BYOK;
    config.QURL_WEBHOOK_SECRET = undefined;
    config.QURL_WEBHOOK_PURE_BYOK = true;
    try {
      await expect(subs.resolveDefaultOwnerForApiKey('lv_byok')).resolves.toBeNull();
      expect(global.fetch).not.toHaveBeenCalled();
    } finally {
      config.QURL_WEBHOOK_SECRET = originalSecret;
      config.QURL_WEBHOOK_PURE_BYOK = originalPureByok;
    }
  });

  it('fails closed when the shared secret is absent without an explicit opt-out', async () => {
    const config = require('../src/config');
    const originalSecret = config.QURL_WEBHOOK_SECRET;
    const originalPureByok = config.QURL_WEBHOOK_PURE_BYOK;
    config.QURL_WEBHOOK_SECRET = undefined;
    config.QURL_WEBHOOK_PURE_BYOK = false;
    try {
      await expect(subs.resolveDefaultOwnerForApiKey('lv_byok'))
        .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_CONFIG' });
      expect(global.fetch).not.toHaveBeenCalled();
    } finally {
      config.QURL_WEBHOOK_SECRET = originalSecret;
      config.QURL_WEBHOOK_PURE_BYOK = originalPureByok;
    }
  });

  test.each(['QURL_API_KEY', 'QURL_ENDPOINT'])(
    'fails closed when the shared secret is configured but %s is unset',
    async (configKey) => {
      const config = require('../src/config');
      const original = config[configKey];
      config[configKey] = undefined;
      try {
        await expect(subs.resolveDefaultOwnerForApiKey('lv_byok'))
          .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_CONFIG' });
        expect(global.fetch).not.toHaveBeenCalled();
      } finally {
        config[configKey] = original;
      }
    },
  );

  it('revalidates the default subscription while resolving an alias key', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }] }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc'))
      .resolves.toBe('usr_default');
    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .resolves.toBe('usr_default');
    expect(global.fetch).toHaveBeenCalledTimes(3);
    expect(global.fetch.mock.calls[1][1].headers.Authorization).toBe('Bearer lv_test_abc');
    expect(global.fetch.mock.calls[2][1].headers.Authorization).toBe('Bearer lv_alias');
  });

  it('refuses a persistent default binding from a malformed owner listing', async () => {
    mockScan.mockResolvedValueOnce([]);
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200,
      text: async () => JSON.stringify({ data: [{}, { owner_id: 'usr_default' }] }),
    }));
    await subs.scanOnce();
    expect(subs.getSecretForOwner('usr_default')).toBeNull();
    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_CONTRACT' });
  });

  it('fails closed when the cached default owner has no remaining subscriptions', async () => {
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc'))
      .resolves.toBe('usr_default');
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => JSON.stringify({ data: [] }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED' });
    expect(global.fetch).toHaveBeenCalledTimes(1);
  });

  test.each([
    [
      'a non-empty list omits owner_id',
      [{ webhook_id: 'wh_malformed' }],
      /non-empty qurl-service response omitted owner_id/,
    ],
    [
      'any webhook in a mixed list omits owner_id',
      [{ webhook_id: 'wh_malformed' }, { owner_id: 'usr_default' }],
      /non-empty qurl-service response omitted owner_id/,
    ],
    ['the response data is not an array', {}, /response data must be an array/],
  ])('codes an owner contract failure when %s', async (_case, data, message) => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ data }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_CONTRACT',
        message: expect.stringMatching(message),
      });
  });

  it('fails closed when a webhook list contains conflicting owner IDs', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({
        data: [{ owner_id: 'usr_default' }, { owner_id: 'usr_other' }],
      }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_CONFLICT',
        message: expect.stringMatching(/conflicting owner_id values/),
      });
  });

  test.each([
    ['omits owner_id', { webhook_id: 'wh_malformed' }, 'DEFAULT_WEBHOOK_OWNER_CONTRACT'],
    ['conflicts with page one', { owner_id: 'usr_other' }, 'DEFAULT_WEBHOOK_OWNER_CONFLICT'],
  ])('fails closed when a later webhook page %s', async (_case, secondPageRow, code) => {
    global.fetch = jest.fn(async (url) => {
      const cursor = new URL(url).searchParams.get('cursor');
      const body = cursor
        ? { data: [secondPageRow] }
        : { data: [{ owner_id: 'usr_default' }], meta: { next_cursor: 'page-2' } };
      return { ok: true, status: 200, text: async () => JSON.stringify(body) };
    });

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({ code });
    expect(global.fetch).toHaveBeenCalledTimes(2);
    expect(global.fetch.mock.calls[1][0]).toContain('cursor=page-2&limit=100');
  });

  it('attributes a malformed candidate listing to the candidate key', async () => {
    global.fetch = jest.fn()
      .mockResolvedValueOnce({ ok: true, status: 200, text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }] }) })
      .mockResolvedValueOnce({ ok: true, status: 200, text: async () => JSON.stringify({ data: [{}] }) });
    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({ code: 'CANDIDATE_WEBHOOK_OWNER_CONTRACT' });
  });

  it('treats a default-owner row without a url as a bridge URL mismatch', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }] }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias', { bridgeUrl: 'http://localhost:3000/webhooks/qurl' }))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_URL_MISMATCH' });
  });

  it('rejects a default owner whose subscriptions do not target the bridge URL', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({
        data: [{ owner_id: 'usr_default', url: 'https://other-env.example/webhooks/qurl' }],
      }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias', { bridgeUrl: 'http://localhost:3000/webhooks/qurl' }))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_URL_MISMATCH' });
    expect(global.fetch).toHaveBeenCalledTimes(1);
  });

  it('accepts a default subscription whose URL matches the bridge URL after canonicalization', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({
        data: [
          { owner_id: 'usr_default', url: 'https://other-env.example/webhooks/qurl' },
          { owner_id: 'usr_default', url: 'http://LOCALHOST:3000/webhooks/qurl/' },
        ],
      }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc', { bridgeUrl: 'http://localhost:3000/webhooks/qurl' }))
      .resolves.toBe('usr_default');
  });

  it('retries a transient owner-discovery page failure once, but not a 4xx', async () => {
    const page = { ok: true, status: 200, text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }] }) };
    const failure = (status) => ({ ok: false, status, text: async () => 'nope' });
    for (const status of [503, 429]) {
      global.fetch = jest.fn()
        .mockResolvedValueOnce(failure(status))
        .mockResolvedValueOnce(page);
      // eslint-disable-next-line no-await-in-loop
      await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).resolves.toBe('usr_default');
      expect(global.fetch).toHaveBeenCalledTimes(2);
    }

    global.fetch = jest.fn()
      .mockRejectedValueOnce(Object.assign(new Error('timed out'), { name: 'TimeoutError' }))
      .mockResolvedValueOnce(page);
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).resolves.toBe('usr_default');
    expect(global.fetch).toHaveBeenCalledTimes(2);

    global.fetch = jest.fn()
      .mockRejectedValueOnce(Object.assign(new Error('dns'), { code: 'ENOTFOUND' }))
      .mockResolvedValueOnce(page);
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).resolves.toBe('usr_default');
    expect(global.fetch).toHaveBeenCalledTimes(2);

    global.fetch = jest.fn().mockRejectedValue(Object.assign(new Error('bad payload'), { code: 'ERR_APP' }));
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).rejects.toBeTruthy();
    expect(global.fetch).toHaveBeenCalledTimes(1);

    global.fetch = jest.fn().mockResolvedValue(failure(401));
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).rejects.toMatchObject({ status: 401 });
    expect(global.fetch).toHaveBeenCalledTimes(1);
  });

  it('fails with *_BUDGET once a discovery walk exceeds its wall-clock budget', async () => {
    let clock = 1_000_000;
    const nowSpy = jest.spyOn(Date, 'now').mockImplementation(() => clock);
    try {
      global.fetch = jest.fn(async () => {
        clock += 61_000;
        return {
          ok: true,
          status: 200,
          text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }], meta: { next_cursor: 'more' } }),
        };
      });
      await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
        .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_BUDGET' });
      expect(global.fetch).toHaveBeenCalledTimes(1);
    } finally {
      nowSpy.mockRestore();
    }
  });

  it('fails closed at the webhook discovery pagination cap', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({
        data: [{ owner_id: 'usr_default' }],
        meta: { next_cursor: 'more' },
      }),
    }));

    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias'))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_PAGE_CAP',
        message: expect.stringMatching(/pagination cap hit/),
      });
    expect(global.fetch).toHaveBeenCalledTimes(50);
    // eslint-disable-next-line global-require
    expect(require('../src/logger').warn).toHaveBeenCalledWith(
      'qURL webhook owner discovery passed half its page budget',
      { event: 'qurl_webhook_owner_discovery_page_budget', subject: 'DEFAULT', pagesFetched: 25 },
    );
    // eslint-disable-next-line global-require
    const warnCalls = require('../src/logger').warn.mock.calls.length;
    await expect(subs.resolveDefaultOwnerForApiKey('lv_alias')).rejects.toBeTruthy();
    // eslint-disable-next-line global-require
    expect(require('../src/logger').warn.mock.calls.slice(warnCalls).map(([msg]) => msg))
      .not.toContain('qURL webhook owner discovery passed half its page budget');
  });

  // When GET /v1/webhooks returns an empty list (Lambda hasn't run
  // on a fresh deploy, or QURL_API_KEY/QURL_ENDPOINT are unset),
  // discoverDefaultOwnerId returns null. scanOnce must still flip
  // primed=true (so inbound webhooks for KNOWN owners aren't held in
  // 503), but the default-key entry must NOT be folded in (anything
  // signed by the Lambda's default sub will 401 until discovery
  // succeeds — which is the truthful response, since the bot can't
  // verify those signatures).
  it('still primes the cache when discoverDefaultOwnerId returns null', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh1', webhookSecret: 'sec1', webhookOwnerId: 'usr_byok' },
    ]);
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => JSON.stringify({ data: [] }),
    }));
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_byok')).toBe('sec1');
    expect(subs.getSecretForOwner('usr_default')).toBeNull();
  });

  it('still primes the cache when GET response data field is missing', async () => {
    mockScan.mockResolvedValueOnce([]);
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => JSON.stringify({}),
    }));
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
  });
});

describe('webhook-subscriptions registry — first-scan-failure semantics', () => {
  it('throws on scanOnce DDB failure (caller increments failure counter)', async () => {
    mockScan.mockRejectedValueOnce(new Error('DDB throttled'));
    await expect(subs.scanOnce()).rejects.toThrow(/DDB throttled/);
    expect(subs.isPrimed()).toBe(false);
  });

  it('does NOT throw on owner-discovery fetch failure (BYOK delivery survives a transient qurl-service blip)', async () => {
    mockScan.mockResolvedValueOnce([
      { guildId: 'g_byok', webhookId: 'wh_byok', webhookSecret: 'sec_byok', webhookOwnerId: 'usr_byok' },
    ]);
    global.fetch = jest.fn(async () => ({
      ok: false, status: 503, text: async () => '',
    }));
    await expect(subs.scanOnce()).resolves.toBe('completed');
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_byok')).toBe('sec_byok');
    expect(subs.getSecretForOwner('usr_default')).toBeNull();
  });

  it('seeds the environment secret after lazy discovery recovers on a primed registry', async () => {
    mockScan.mockResolvedValueOnce([]);
    global.fetch = jest.fn(async () => ({
      ok: false, status: 503, text: async () => '',
    }));
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_default')).toBeNull();

    global.fetch = jest.fn(async () => ({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ data: [{ owner_id: 'usr_default' }] }),
    }));
    const ownerId = await subs.resolveDefaultOwnerForApiKey('lv_test_abc');
    subs.ensureDefaultOwnerCacheEntry(ownerId);

    expect(subs.getSecretForOwner('usr_default')).toBe('whsec_default_key_secret_value');
  });

  it('consecutiveFailures survives a "skipped" scan (long-running outage must still escalate)', async () => {
    const mockLogger = require('../src/logger');
    mockLogger.audit.mockClear();
    for (let i = 0; i < 2; i++) {
      mockScan.mockRejectedValueOnce(new Error('fail'));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    let resolveLong;
    mockScan.mockReturnValueOnce(new Promise(r => { resolveLong = r; }));
    const inflight = subs._refreshTickForTesting();
    await subs._refreshTickForTesting(); // skipped — must NOT reset counter
    resolveLong([]); // complete the long scan so the next assertion is meaningful
    await inflight;
    mockLogger.audit.mockClear();
    for (let i = 0; i < 3; i++) {
      mockScan.mockRejectedValueOnce(new Error('fail'));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    const calls = mockLogger.audit.mock.calls.filter(
      ([event]) => event === 'qurl_webhook_cache_refresh_fail',
    );
    expect(calls).toHaveLength(1);
  });

  it('emits QURL_WEBHOOK_DEFAULT_DISCOVERY_FAIL audit exactly once at the escalation threshold', async () => {
    const mockLogger = require('../src/logger');
    mockLogger.audit.mockClear();
    for (let i = 0; i < 5; i++) {
      mockScan.mockResolvedValueOnce([]);
      global.fetch = jest.fn(async () => ({
        ok: false, status: 503, text: async () => '',
      }));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    const discoveryFailCalls = mockLogger.audit.mock.calls.filter(
      ([event]) => event === 'qurl_webhook_default_discovery_fail',
    );
    expect(discoveryFailCalls).toHaveLength(1);
    expect(discoveryFailCalls[0][1]).toEqual(
      expect.objectContaining({ consecutive_failures: 3 }),
    );
  });

  it('emits QURL_WEBHOOK_CACHE_REFRESH_FAIL audit exactly once across N consecutive failures', async () => {
    const mockLogger = require('../src/logger');
    mockLogger.audit.mockClear();
    for (let i = 0; i < 5; i++) {
      mockScan.mockRejectedValueOnce(new Error('DDB throttled'));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    const refreshFailCalls = mockLogger.audit.mock.calls.filter(
      ([event]) => event === 'qurl_webhook_cache_refresh_fail',
    );
    expect(refreshFailCalls).toHaveLength(1);
    expect(refreshFailCalls[0][1]).toEqual(
      expect.objectContaining({ consecutive_failures: 3 }),
    );
  });

  it('resets failure counter + lets the next outage alarm fresh', async () => {
    const mockLogger = require('../src/logger');
    mockLogger.audit.mockClear();
    for (let i = 0; i < 3; i++) {
      mockScan.mockRejectedValueOnce(new Error('fail'));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    mockScan.mockResolvedValueOnce([]);
    await subs._refreshTickForTesting();
    for (let i = 0; i < 3; i++) {
      mockScan.mockRejectedValueOnce(new Error('fail'));
      // eslint-disable-next-line no-await-in-loop
      await subs._refreshTickForTesting();
    }
    const refreshFailCalls = mockLogger.audit.mock.calls.filter(
      ([event]) => event === 'qurl_webhook_cache_refresh_fail',
    );
    expect(refreshFailCalls).toHaveLength(2);
  });

  it('after recovery, a successful scan flips primed back to true', async () => {
    mockScan.mockRejectedValueOnce(new Error('DDB throttled'));
    await expect(subs.scanOnce()).rejects.toThrow();
    expect(subs.isPrimed()).toBe(false);
    mockScan.mockResolvedValueOnce([
      { guildId: 'g1', webhookId: 'wh1', webhookSecret: 'sec1', webhookOwnerId: 'usr_x' },
    ]);
    await subs.scanOnce();
    expect(subs.isPrimed()).toBe(true);
    expect(subs.getSecretForOwner('usr_x')).toBe('sec1');
  });
});


describe('link default-owner single-flight', () => {
  const page = body => ({ ok: true, status: 200, text: async () => JSON.stringify(body) });

  it('shares the full paginated walk across concurrent links, then rechecks deletion', async () => {
    let release;
    global.fetch = jest.fn()
      .mockImplementationOnce(() => new Promise(resolve => { release = resolve; }))
      .mockResolvedValueOnce(page({ data: [{ owner_id: 'usr_default' }] }));
    const links = Promise.all(Array.from({ length: 20 }, () => subs.resolveDefaultOwnerForApiKey('lv_test_abc')));
    expect(global.fetch).toHaveBeenCalledTimes(1);
    release(page({ data: [{ owner_id: 'usr_default' }], meta: { next_cursor: 'page-2' } }));
    await expect(links).resolves.toEqual(Array(20).fill('usr_default'));
    expect(global.fetch).toHaveBeenCalledTimes(2);
    global.fetch.mockResolvedValueOnce(page({ data: [] }));
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc'))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_UNDISCOVERED' });
    expect(global.fetch).toHaveBeenCalledTimes(3);
  });

  it('starts a fresh walk once the pending walk is three seconds old', async () => {
    let now = 10_000;
    const clock = jest.spyOn(Date, 'now').mockImplementation(() => now);
    const releases = [];
    global.fetch = jest.fn(() => new Promise(resolve => { releases.push(resolve); }));
    try {
      const first = subs.resolveDefaultOwnerForApiKey('lv_test_abc');
      now += 2_999;
      const joined = subs.resolveDefaultOwnerForApiKey('lv_test_abc');
      expect(global.fetch).toHaveBeenCalledTimes(1);
      now++;
      const fresh = subs.resolveDefaultOwnerForApiKey('lv_test_abc');
      expect(global.fetch).toHaveBeenCalledTimes(2);
      releases[0](page({ data: [{ owner_id: 'usr_old' }] }));
      await expect(Promise.all([first, joined])).resolves.toEqual(['usr_old', 'usr_old']);
      releases[1](page({ data: [{ owner_id: 'usr_new' }] }));
      await expect(fresh).resolves.toBe('usr_new');
    } finally {
      clock.mockRestore();
    }
  });

  it('shares failures but does not cache them', async () => {
    let release;
    global.fetch = jest.fn().mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
    const links = Promise.allSettled(Array.from({ length: 20 }, () => subs.resolveDefaultOwnerForApiKey('lv_test_abc')));
    expect(global.fetch).toHaveBeenCalledTimes(1);
    release({ ok: false, status: 401, text: async () => 'unauthorized' });
    for (const result of await links) {
      expect(result).toMatchObject({ status: 'rejected', reason: { status: 401 } });
    }
    global.fetch.mockResolvedValueOnce(page({ data: [{ owner_id: 'usr_default' }] }));
    await expect(subs.resolveDefaultOwnerForApiKey('lv_test_abc')).resolves.toBe('usr_default');
    expect(global.fetch).toHaveBeenCalledTimes(2);
  });

  it('does not share discovery between receiver URLs', async () => {
    const releases = [];
    global.fetch = jest.fn(() => new Promise(resolve => { releases.push(resolve); }));
    const a = subs.resolveDefaultOwnerForApiKey('lv_test_abc', { bridgeUrl: 'https://a.example/webhook' });
    const b = subs.resolveDefaultOwnerForApiKey('lv_test_abc', { bridgeUrl: 'https://b.example/webhook' });
    expect(global.fetch).toHaveBeenCalledTimes(2);
    releases[0](page({ data: [{ owner_id: 'usr_default', url: 'https://a.example/webhook' }] }));
    releases[1](page({ data: [{ owner_id: 'usr_default', url: 'https://b.example/webhook' }] }));
    await expect(Promise.all([a, b])).resolves.toEqual(['usr_default', 'usr_default']);
  });

  it('still discovers each candidate key independently', async () => {
    let release;
    global.fetch = jest.fn((_url, options) => {
      const key = options.headers.Authorization;
      if (key === 'Bearer lv_test_abc') return new Promise(resolve => { release = resolve; });
      return Promise.resolve(page({ data: [{ owner_id: key === 'Bearer lv_alias' ? 'usr_default' : 'usr_other' }] }));
    });
    const alias = subs.resolveDefaultOwnerForApiKey('lv_alias');
    const other = subs.resolveDefaultOwnerForApiKey('lv_other');
    expect(global.fetch).toHaveBeenCalledTimes(1);
    release(page({ data: [{ owner_id: 'usr_default' }] }));
    await expect(Promise.all([alias, other])).resolves.toEqual(['usr_default', null]);
    expect(global.fetch).toHaveBeenCalledTimes(3);
    expect(global.fetch.mock.calls.slice(1).map(([, options]) => options.headers.Authorization).sort())
      .toEqual(['Bearer lv_alias', 'Bearer lv_other']);
  });

  it.each(['QURL_API_KEY', 'QURL_ENDPOINT'])('isolates changed %s and keeps a newer pending walk', async key => {
    const config = require('../src/config');
    const original = config[key];
    const releases = [];
    global.fetch = jest.fn(() => new Promise(resolve => { releases.push(resolve); }));
    try {
      const old = subs.resolveDefaultOwnerForApiKey(config.QURL_API_KEY);
      config[key] = key === 'QURL_API_KEY' ? 'lv_other_default' : 'https://other.example';
      const current = subs.resolveDefaultOwnerForApiKey(config.QURL_API_KEY);
      expect(global.fetch).toHaveBeenCalledTimes(2);
      releases[0](page({ data: [{ owner_id: 'usr_old' }] }));
      await expect(old).resolves.toBe('usr_old');
      const joined = subs.resolveDefaultOwnerForApiKey(config.QURL_API_KEY);
      expect(global.fetch).toHaveBeenCalledTimes(2);
      releases[1](page({ data: [{ owner_id: 'usr_new' }] }));
      await expect(Promise.all([current, joined])).resolves.toEqual(['usr_new', 'usr_new']);
    } finally {
      config[key] = original;
    }
  });
});
