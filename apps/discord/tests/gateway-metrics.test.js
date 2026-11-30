const logger = require('../src/logger');
const {
  startGatewayHeartbeat,
  startActiveGuildCount,
  readGatewayHealth,
  noteGatewayActivity,
  _test: gatewayMetricsTest,
} = require('../src/gateway-metrics');
const { AUDIT_EVENTS } = require('../src/constants');

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

function fakeClient({ isReady = true, ping = 42, ackedAgo = 5_000, guildCount = 3 } = {}) {
  const lastPingTimestamp = ackedAgo === null ? -1 : Date.now() - ackedAgo;
  const shards = new Map([[0, { lastPingTimestamp }]]);
  return {
    isReady: () => isReady,
    ws: { ping, shards },
    guilds: { cache: { size: guildCount } },
  };
}

beforeEach(() => {
  if (gatewayMetricsTest && typeof gatewayMetricsTest._resetGatewayActivity === 'function') {
    gatewayMetricsTest._resetGatewayActivity();
  }
  noteGatewayActivity();
});

describe('readGatewayHealth', () => {
  test('healthy when ready, ping > 0, ack age < 60s', () => {
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 5_000 }));
    expect(snap.healthy).toBe(true);
    expect(snap.ping_ms).toBe(42);
    expect(snap.ack_age_ms).toBeLessThan(60_000);
    expect(snap.is_ready).toBe(true);
  });

  test('reads the @discordjs/ws shim heartbeat snapshot without a discord.js client.ws', () => {
    const now = 1_700_000_010_000;
    const shim = {
      getGatewayHeartbeatState: () => ({
        isReady: true,
        pingMs: 37,
        lastHeartbeatAckAt: now - 5_000,
      }),
    };

    const snap = readGatewayHealth(shim, () => now);

    expect(snap).toMatchObject({
      healthy: true,
      is_ready: true,
      ping_ms: 37,
      ack_age_ms: 5_000,
    });
  });

  test('returns no opinion for a hot standby that has never connected', () => {
    const shim = { getGatewayHeartbeatState: () => null };

    expect(readGatewayHealth(shim)).toBe(null);
  });

  test('treats a connected ready shim with a stale ACK as unhealthy', () => {
    const now = 1_700_000_100_000;
    const shim = {
      getGatewayHeartbeatState: () => ({
        isReady: true, pingMs: 50, lastHeartbeatAckAt: now - 61_000,
      }),
    };
    expect(readGatewayHealth(shim, () => now).healthy).toBe(false);
  });

  test('treats a disconnected shim as unhealthy even when its last ACK is recent', () => {
    const now = 1_700_000_010_000;
    const shim = {
      getGatewayHeartbeatState: () => ({
        isReady: false,
        pingMs: 37,
        lastHeartbeatAckAt: now - 1_000,
      }),
    };

    expect(readGatewayHealth(shim, () => now).healthy).toBe(false);
  });

  test('unhealthy when not ready', () => {
    const snap = readGatewayHealth(fakeClient({ isReady: false }));
    expect(snap.healthy).toBe(false);
    expect(snap.is_ready).toBe(false);
  });

  test('unhealthy when ws.ping is -1 (no ack yet)', () => {
    const snap = readGatewayHealth(fakeClient({ ping: -1 }));
    expect(snap.healthy).toBe(false);
    expect(snap.ping_ms).toBe(-1);
  });

  test('accepts a fresh zero-millisecond heartbeat latency', () => {
    const snap = readGatewayHealth(fakeClient({ ping: 0, ackedAgo: 5_000 }));
    expect(snap.healthy).toBe(true);
  });

  test('unhealthy when last ack > 60s old (zombie)', () => {
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 90_000 }));
    expect(snap.healthy).toBe(false);
    expect(snap.ack_age_ms).toBeGreaterThanOrEqual(60_000);
  });

  test('unhealthy when no shards have completed a heartbeat round-trip yet (-1 sentinel)', () => {
    const client = {
      isReady: () => true,
      ws: { ping: 42, shards: new Map([[0, { lastPingTimestamp: -1 }]]) },
      guilds: { cache: { size: 1 } },
    };
    const snap = readGatewayHealth(client);
    expect(snap.healthy).toBe(false);
    expect(snap.ack_age_ms).toBe(null);
  });

  test('unhealthy when shard reports lastPingTimestamp = 0 (legacy/null shape)', () => {
    const client = {
      isReady: () => true,
      ws: { ping: 42, shards: new Map([[0, { lastPingTimestamp: 0 }]]) },
      guilds: { cache: { size: 1 } },
    };
    const snap = readGatewayHealth(client);
    expect(snap.healthy).toBe(false);
    expect(snap.ack_age_ms).toBe(null);
  });

  test('uses oldest ack across multiple shards (worst case)', () => {
    const now = Date.now();
    const shards = new Map([
      [0, { lastPingTimestamp: now - 5_000 }],
      [1, { lastPingTimestamp: now - 80_000 }], // stale shard wins
    ]);
    const client = {
      isReady: () => true,
      ws: { ping: 42, shards },
      guilds: { cache: { size: 1 } },
    };
    const snap = readGatewayHealth(client, () => now);
    expect(snap.healthy).toBe(false);
    expect(snap.ack_age_ms).toBeGreaterThanOrEqual(80_000);
  });

  test('safe when ws or shards are missing (early-boot client)', () => {
    const snap = readGatewayHealth({ isReady: () => false });
    expect(snap.healthy).toBe(false);
    expect(snap.ping_ms).toBe(-1);
    expect(snap.ack_age_ms).toBe(null);
  });

  test('activity_age_ms reports null before the first gateway frame', () => {
    gatewayMetricsTest._resetGatewayActivity();
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 5_000 }));
    expect(snap.activity_age_ms).toBe(null);
    expect(snap.healthy).toBe(true);
  });

  test('healthy regardless of activity_age_ms (idle bot is healthy)', () => {
    gatewayMetricsTest._resetGatewayActivity();
    noteGatewayActivity(() => Date.now() - 5 * 60_000); // 5 min idle
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 5_000 }));
    expect(snap.healthy).toBe(true);
    expect(snap.activity_age_ms).toBeGreaterThanOrEqual(5 * 60_000);
  });

  test('NTP step-backward clamps activity_age_ms to 0', () => {
    gatewayMetricsTest._resetGatewayActivity();
    noteGatewayActivity(() => Date.now() + 10_000);
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 5_000 }));
    expect(snap.activity_age_ms).toBe(0);
    expect(snap.healthy).toBe(true);
  });

  test('noteGatewayActivity treats non-function arg as Date.now (production caller shape)', () => {
    gatewayMetricsTest._resetGatewayActivity();
    const fakePacket = { op: 0, t: 'INTERACTION_CREATE', s: 1, d: {} };
    const before = Date.now();
    noteGatewayActivity(fakePacket);
    const snap = readGatewayHealth(fakeClient({ ackedAgo: 5_000 }));
    expect(snap.activity_age_ms).toBeGreaterThanOrEqual(0);
    expect(snap.activity_age_ms).toBeLessThan(Date.now() - before + 100);
  });
});

describe('startGatewayHeartbeat', () => {
  beforeEach(() => {
    jest.useFakeTimers();
    jest.clearAllMocks();
    if (gatewayMetricsTest && typeof gatewayMetricsTest._resetGatewayActivity === 'function') {
      gatewayMetricsTest._resetGatewayActivity();
    }
    noteGatewayActivity();
  });
  afterEach(() => jest.useRealTimers());

  test('emits gateway_heartbeat_healthy when healthy', () => {
    const client = fakeClient({ ackedAgo: 5_000 });
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT,
      expect.objectContaining({
        ping_ms: 42,
        ack_age_ms: expect.any(Number),
      }),
    );
  });

  test('does NOT emit gateway_heartbeat_healthy when unhealthy (silence is the existing alarm signal)', () => {
    const client = fakeClient({ isReady: false });
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).not.toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT,
      expect.any(Object),
    );
  });

  test('emits neither heartbeat event from a never-connected hot standby', () => {
    const shim = { getGatewayHeartbeatState: () => null };
    startGatewayHeartbeat(shim, { intervalMs: 1_000 });
    jest.advanceTimersByTime(3_500);

    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('emits gateway_heartbeat_unhealthy carrying activity_age_ms when unhealthy', () => {
    const client = fakeClient({ isReady: false });
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT_UNHEALTHY,
      expect.objectContaining({
        activity_age_ms: expect.any(Number),
        is_ready: false,
      }),
    );
  });

  test('emits on every interval tick when healthy', () => {
    const client = fakeClient({ ackedAgo: 5_000 });
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(3_500);
    expect(logger.audit).toHaveBeenCalledTimes(4);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT,
      expect.any(Object),
    );
  });

  test('swallows sampler errors so a future API change does not wedge the bot', () => {
    const client = {
      isReady: () => { throw new Error('boom'); },
      ws: { ping: 42, shards: new Map() },
    };
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).not.toHaveBeenCalled();
    expect(logger.warn).toHaveBeenCalledWith(
      'Gateway heartbeat sampler threw',
      expect.objectContaining({ error: 'boom' }),
    );
  });

  test('returns timer handle for shutdown cleanup', () => {
    const client = fakeClient();
    const timer = startGatewayHeartbeat(client, { intervalMs: 1_000 });
    expect(timer).toBeDefined();
    expect(typeof timer.unref).toBe('function');
    clearInterval(timer);
  });

  test('index starts both metric timers on the gateway shim boot path', () => {
    const fs = require('node:fs');
    const path = require('node:path');
    const source = fs.readFileSync(path.resolve(__dirname, '../src/index.js'), 'utf8');
    const startMarker = 'await gatewayShim.start({ connect: !config.ENABLE_GATEWAY_HOT_STANDBY });';
    const branchStart = source.indexOf(startMarker);
    expect(branchStart).toBeGreaterThanOrEqual(0);
    const branchEnd = source.indexOf('} else if (isGateway) {', branchStart);
    expect(branchEnd).toBeGreaterThan(branchStart);
    const shimBranch = source.slice(branchStart, branchEnd);

    expect(shimBranch).toMatch(/gatewayHeartbeatTimer\s*=\s*startGatewayHeartbeat\(\s*gatewayShim\s*\)/);
    expect(shimBranch).toMatch(/activeGuildCountTimer\s*=\s*startActiveGuildCount\(\s*gatewayShim\s*\)/);

    const shutdownStart = source.search(/async function gracefulShutdown(?:Teardown)?\(/);
    const shutdownEnd = source.indexOf('async function start() {', shutdownStart);
    expect(shutdownStart).toBeGreaterThanOrEqual(0);
    expect(shutdownEnd).toBeGreaterThan(shutdownStart);
    const shutdownBranch = source.slice(shutdownStart, shutdownEnd);
    expect(shutdownBranch).toContain('clearInterval(gatewayHeartbeatTimer);');
    expect(shutdownBranch).toContain('clearInterval(activeGuildCountTimer);');
  });

  test('logs healthy → unhealthy transition exactly once (edge-triggered, not per-tick)', () => {
    let isReady = true;
    const client = {
      isReady: () => isReady,
      ws: { ping: 42, shards: new Map([[0, { lastPingTimestamp: Date.now() - 5_000 }]]) },
      guilds: { cache: { size: 1 } },
    };
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.warn).not.toHaveBeenCalled();

    isReady = false;
    jest.advanceTimersByTime(1_000); // first unhealthy → warn
    jest.advanceTimersByTime(1_000); // still unhealthy, no second warn
    expect(logger.warn).toHaveBeenCalledTimes(1);
    expect(logger.warn).toHaveBeenCalledWith(
      'Gateway heartbeat: healthy → unhealthy',
      expect.objectContaining({ is_ready: false }),
    );

    isReady = true;
    logger.info.mockClear();
    jest.advanceTimersByTime(1_000); // recovery → info
    jest.advanceTimersByTime(1_000); // still healthy, no second info
    expect(logger.info).toHaveBeenCalledTimes(1);
    expect(logger.info).toHaveBeenCalledWith(
      'Gateway heartbeat: unhealthy → healthy',
      expect.any(Object),
    );
  });

  test('idle bot stays healthy when activity_age_ms exceeds the legacy 60s threshold (regression: pre-#210 false-positive)', () => {
    gatewayMetricsTest._resetGatewayActivity();
    noteGatewayActivity(() => Date.now() - 10 * 60_000); // 10 min idle
    const client = {
      isReady: () => true,
      ws: { ping: 42, shards: new Map([[0, { lastPingTimestamp: Date.now() - 5_000 }]]) },
      guilds: { cache: { size: 1 } },
    };
    startGatewayHeartbeat(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(5_000);
    expect(logger.warn).not.toHaveBeenCalled();
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT,
      expect.any(Object),
    );
  });

  test('runs once immediately so the first datapoint lands inside the boot alarm window', () => {
    const client = fakeClient({ ackedAgo: 5_000 });
    startGatewayHeartbeat(client, { intervalMs: 60_000 });
    expect(logger.audit).toHaveBeenCalledTimes(1);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.GATEWAY_HEARTBEAT,
      expect.any(Object),
    );
  });

  test('Math.max(0, …) guards against negative ack_age_ms from NTP step backward', () => {
    const future = Date.now() + 10_000;
    const shards = new Map([[0, { lastPingTimestamp: future }]]);
    const client = {
      isReady: () => true,
      ws: { ping: 42, shards },
      guilds: { cache: { size: 1 } },
    };
    const snap = readGatewayHealth(client);
    expect(snap.ack_age_ms).toBe(0);
    expect(snap.healthy).toBe(true);
  });
});

describe('startActiveGuildCount', () => {
  beforeEach(() => {
    jest.useFakeTimers();
    jest.clearAllMocks();
    if (gatewayMetricsTest && typeof gatewayMetricsTest._resetGatewayActivity === 'function') {
      gatewayMetricsTest._resetGatewayActivity();
    }
    noteGatewayActivity();
  });
  afterEach(() => jest.useRealTimers());

  test('emits active_guild_count carrying cache size', () => {
    const client = fakeClient({ guildCount: 7 });
    startActiveGuildCount(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.ACTIVE_GUILD_COUNT,
      { count: 7 },
    );
  });

  test('waits for a ready cache and skips reconnect gaps', () => {
    const client = fakeClient({ guildCount: 0 });
    let ready = false;
    client.isReady = () => ready;
    startActiveGuildCount(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(2_000);
    expect(logger.audit).not.toHaveBeenCalled();

    client.guilds.cache.size = 7;
    ready = true;
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenLastCalledWith(AUDIT_EVENTS.ACTIVE_GUILD_COUNT, { count: 7 });

    ready = false;
    client.guilds.cache.size = 0;
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenCalledTimes(1);

    ready = true;
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenLastCalledWith(AUDIT_EVENTS.ACTIVE_GUILD_COUNT, { count: 0 });
  });

  test('skips emission when guilds cache is missing', () => {
    const client = { isReady: () => true, ws: {} };
    startActiveGuildCount(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('runs once immediately so the first gauge sample lands without waiting for the interval', () => {
    const client = fakeClient({ guildCount: 5 });
    startActiveGuildCount(client, { intervalMs: 60_000 });
    expect(logger.audit).toHaveBeenCalledTimes(1);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.ACTIVE_GUILD_COUNT,
      { count: 5 },
    );
  });

  test('skips the unhydrated boot cache and emits only after READY', () => {
    const client = fakeClient({ guildCount: 0 });
    client.isReady = jest.fn(() => false);
    startActiveGuildCount(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(2_000);
    expect(logger.audit).not.toHaveBeenCalled();
    client.guilds.cache.size = 7;
    client.isReady.mockReturnValue(true);
    jest.advanceTimersByTime(1_000);
    expect(logger.audit.mock.calls).toEqual([[AUDIT_EVENTS.ACTIVE_GUILD_COUNT, { count: 7 }]]);
    client.isReady.mockReturnValue(false);
    client.guilds.cache.size = 0;
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenCalledTimes(1);
    client.isReady.mockReturnValue(true);
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).toHaveBeenLastCalledWith(AUDIT_EVENTS.ACTIVE_GUILD_COUNT, { count: 0 });
  });

  test('emits active_guild_count from an async gateway-shim sampler', async () => {
    const shim = {
      getActiveGuildCount: jest.fn().mockResolvedValue(9),
    };

    startActiveGuildCount(shim, { intervalMs: 60_000 });
    await jest.advanceTimersByTimeAsync(0);

    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.ACTIVE_GUILD_COUNT,
      { count: 9 },
    );
  });

  test('emits no gauge when an async gateway-shim sampler has no opinion', async () => {
    const shim = {
      getActiveGuildCount: jest.fn().mockResolvedValue(null),
    };

    startActiveGuildCount(shim, { intervalMs: 60_000 });
    await jest.advanceTimersByTimeAsync(0);

    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('does not emit a resolved count after the gateway disconnects', async () => {
    let resolveSample;
    let connected = true;
    const pending = new Promise(resolve => { resolveSample = resolve; });
    const shim = { getActiveGuildCount: jest.fn().mockReturnValue(pending), isConnected: () => connected };
    const timer = startActiveGuildCount(shim, { intervalMs: 60_000 });
    connected = false;
    resolveSample(7);
    await jest.advanceTimersByTimeAsync(0);
    expect(logger.audit).not.toHaveBeenCalled();
    clearInterval(timer);
  });

  test('does not overlap async gateway-shim samples when a REST seed is still pending', async () => {
    let resolveSample;
    const pendingSample = new Promise((resolve) => { resolveSample = resolve; });
    const shim = {
      getActiveGuildCount: jest.fn().mockReturnValue(pendingSample),
    };

    startActiveGuildCount(shim, { intervalMs: 1_000 });
    await jest.advanceTimersByTimeAsync(3_000);

    expect(shim.getActiveGuildCount).toHaveBeenCalledTimes(1);
    expect(logger.audit).not.toHaveBeenCalled();

    resolveSample(4);
    await jest.advanceTimersByTimeAsync(0);
    await jest.advanceTimersByTimeAsync(1_000);

    expect(shim.getActiveGuildCount).toHaveBeenCalledTimes(2);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.ACTIVE_GUILD_COUNT,
      { count: 4 },
    );
  });

  test('swallows async gateway-shim sampler failures and retries on the next tick', async () => {
    const shim = {
      getActiveGuildCount: jest.fn()
        .mockRejectedValueOnce(new Error('Discord unavailable'))
        .mockResolvedValueOnce(6),
    };

    startActiveGuildCount(shim, { intervalMs: 1_000 });
    await jest.advanceTimersByTimeAsync(0);

    expect(logger.warn).toHaveBeenCalledWith(
      'Active-guild-count sampler threw',
      { error: 'Discord unavailable' },
    );

    await jest.advanceTimersByTimeAsync(1_000);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.ACTIVE_GUILD_COUNT,
      { count: 6 },
    );
  });

  test('swallows errors and logs at warn level', () => {
    const client = {
      isReady: () => true,
      get guilds() { throw new Error('cache exploded'); },
    };
    startActiveGuildCount(client, { intervalMs: 1_000 });
    jest.advanceTimersByTime(1_000);
    expect(logger.audit).not.toHaveBeenCalled();
    expect(logger.warn).toHaveBeenCalled();
  });
});
