
const { mockClient } = require('aws-sdk-client-mock');
const {
  DynamoDBDocumentClient,
  PutCommand,
  GetCommand,
  DeleteCommand,
} = require('@aws-sdk/lib-dynamodb');
const { DynamoDBClient } = require('@aws-sdk/client-dynamodb');

const {
  createGatewaySessionStore,
  DEFAULT_WRITE_THROTTLE_MS,
} = require('../src/gateway-session-store');

// Helper to build the standard test store + mocks. Each test calls
// this fresh so state isolation is automatic (vs reusing a top-level
// store across tests, which would leak mirror state).
function makeStore({ clock, writeThrottleMs, shardId = '0:1' } = {}) {
  const rawClient = new DynamoDBClient({});
  const docClient = DynamoDBDocumentClient.from(rawClient);
  const ddbMock = mockClient(docClient);
  const logger = {
    info: jest.fn(),
    warn: jest.fn(),
    error: jest.fn(),
    debug: jest.fn(),
  };
  const store = createGatewaySessionStore({
    ddbClient: docClient,
    tableName: 'test-gateway-session',
    shardId,
    logger,
    clock,
    writeThrottleMs,
  });
  return { store, ddbMock, logger };
}

// Realistic SessionInfo shape that @discordjs/ws hands to
// updateSessionInfo. shardCount is part of its IDENTIFY-vs-RESUME
// decision, so it is as load-bearing as the session credentials.
function sessionInfo({
  sessionId = 'sess-abc',
  resumeURL = 'wss://r.discord/abc',
  sequence = 1,
  shardId = 0,
  shardCount = 1,
} = {}) {
  return {
    sessionId, resumeURL, sequence, shardId, shardCount,
  };
}

describe('createGatewaySessionStore — factory validation', () => {
  it('throws when required args are missing', () => {
    expect(() => createGatewaySessionStore()).toThrow(/ddbClient is required/);
    expect(() => createGatewaySessionStore({ ddbClient: {} })).toThrow(/tableName is required/);
    expect(() => createGatewaySessionStore({ ddbClient: {}, tableName: 't' }))
      .toThrow(/shardId is required/);
    expect(() => createGatewaySessionStore({ ddbClient: {}, tableName: 't', shardId: '0:1' }))
      .toThrow(/logger is required/);
  });

  it.each(['not-a-shard-key', '0:0', '1:1'])(
    'rejects invalid shard geometry %s',
    (shardId) => {
      expect(() => makeStore({ shardId })).toThrow(/valid k:n shard key/);
    },
  );

  it('rejects multi-shard geometry until the process-global budget is shard-aware', () => {
    expect(() => makeStore({ shardId: '0:2' })).toThrow(/only shard 0 of 1 is supported/);
  });
});

describe('hydrate', () => {
  it('returns null and logs cold-start when no row exists', async () => {
    const { store, ddbMock, logger } = makeStore();
    ddbMock.on(GetCommand).resolves({ Item: undefined });

    const result = await store.hydrate();

    expect(result).toBeNull();
    expect(store._getMirrorForTest()).toBeNull();
    expect(logger.info).toHaveBeenCalledWith(
      expect.stringMatching(/cold start/i),
    );
  });

  it('parses a well-formed row into mirror and returns it', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(GetCommand).resolves({
      Item: {
        shard_id: '0:1',
        session_id: 'sess-xyz',
        resume_url: 'wss://r.discord/xyz',
        sequence: 42,
        updated_at: 1700000000000,
      },
    });

    const result = await store.hydrate();

    // Legacy rows predate the explicit session shard columns. The DDB key
    // already encodes `index:count`, so hydration must reconstruct the full
    // @discordjs/ws SessionInfo without forcing a one-time IDENTIFY rollout.
    expect(result).toEqual({
      sessionId: 'sess-xyz',
      resumeURL: 'wss://r.discord/xyz',
      sequence: 42,
      shardId: 0,
      shardCount: 1,
    });
    expect(store._getMirrorForTest()).toEqual(result);
  });

  it('treats malformed rows as cold start (does not throw or leak session credentials)', async () => {
    const { store, ddbMock, logger } = makeStore();
    ddbMock.on(GetCommand).resolves({
      Item: {
        shard_id: '0:1',
        session_id: 'sess-leaky-secret',
        resume_url: 'wss://r.discord/leaky-resume-url',
        sequence: 'not-a-number',
      },
    });

    const result = await store.hydrate();

    expect(result).toBeNull();
    expect(store._getMirrorForTest()).toBeNull();
    const warnCall = logger.warn.mock.calls.find(
      (call) => /malformed/i.test(call[0]),
    );
    expect(warnCall).toBeDefined();
    const payload = warnCall[1];
    expect(payload).toEqual(expect.objectContaining({
      types: expect.objectContaining({
        session_id: 'string',
        resume_url: 'string',
        sequence: 'string',
      }),
    }));
    const serialized = JSON.stringify(payload);
    expect(serialized).not.toMatch(/sess-leaky-secret/);
    expect(serialized).not.toMatch(/leaky-resume-url/);
  });

  it.each([
    ['partial migration', { session_shard_id: 0 }],
    ['mismatched geometry', { session_shard_id: 0, session_shard_count: 2 }],
  ])('treats %s session shard columns as a cold start', async (_case, shardColumns) => {
    const { store, ddbMock, logger } = makeStore();
    ddbMock.on(GetCommand).resolves({
      Item: {
        shard_id: '0:1',
        session_id: 'sess-xyz',
        resume_url: 'wss://r.discord/xyz',
        sequence: 42,
        ...shardColumns,
      },
    });

    await expect(store.hydrate()).resolves.toBeNull();
    expect(store._getMirrorForTest()).toBeNull();
    expect(logger.warn).toHaveBeenCalledWith(
      expect.stringMatching(/malformed row/i),
      expect.objectContaining({ types: expect.any(Object) }),
    );
  });

  it('treats DDB read errors as cold start (does not throw)', async () => {
    const { store, ddbMock, logger } = makeStore();
    ddbMock.on(GetCommand).rejects(new Error('DDB unavailable'));

    const result = await store.hydrate();

    expect(result).toBeNull();
    expect(store._getMirrorForTest()).toBeNull();
    expect(logger.warn).toHaveBeenCalledWith(
      expect.stringMatching(/hydrate failed/i),
      expect.objectContaining({ error: 'DDB unavailable' }),
    );
  });
});

describe('retrieveSessionInfo — in-memory mirror contract', () => {
  it('returns null before hydrate runs', () => {
    const { store } = makeStore();
    expect(store.retrieveSessionInfo('0:1')).toBeNull();
  });

  it('returns hydrated mirror without a fresh DDB read', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(GetCommand).resolves({
      Item: {
        shard_id: '0:1',
        session_id: 'sess-1',
        resume_url: 'wss://r/1',
        sequence: 10,
      },
    });
    await store.hydrate();

    for (let i = 0; i < 100; i++) {
      store.retrieveSessionInfo('0:1');
    }

    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(1);
  });
});

describe('persisted session geometry', () => {
  it.each([
    { shardId: undefined, shardCount: 1 },
    { shardId: 0, shardCount: undefined },
    { shardId: 1, shardCount: 2 },
    { shardId: '0', shardCount: 1 },
  ])('does not write, mirror, or advance the cursor for unsupported geometry %p', async (geometry) => {
    const { store, ddbMock, logger } = makeStore();
    store.updateSessionInfo('0:1', { ...sessionInfo(), ...geometry });
    store.updateSessionInfo('0:1', { ...sessionInfo(), ...geometry });
    expect(logger.warn).toHaveBeenCalledTimes(1);
    await new Promise(resolve => setImmediate(resolve));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(logger.warn).toHaveBeenCalledWith(
      'gateway-session-store: ignoring session with mismatched shard geometry',
      { shardId: geometry.shardId, shardCount: geometry.shardCount },
    );
    // Rejected info must not be served back to @discordjs/ws, nor claim a
    // write so the next valid update takes the throttled path.
    expect(store.retrieveSessionInfo('0:1')).toBeNull();
    expect(store._getLastWriteAtForTest()).toBe(0);
    await store.flushFinal();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });
});

describe('updateSessionInfo — null-clear contract', () => {
  it('clears mirror, cancels pending flush, and issues DDB delete', async () => {
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand).resolves({});
    ddbMock.on(DeleteCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    await store._awaitInFlightForTest();
    expect(store._getMirrorForTest()).not.toBeNull();

    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 2 }));

    await store.updateSessionInfo('0:1', null);

    expect(store._getMirrorForTest()).toBeNull();
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(1);

    now += 2000;
    await new Promise((r) => setImmediate(r));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1); // only the initial prime
  });

  it('after null-clear, retrieveSessionInfo returns null (the contract)', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).resolves({});
    ddbMock.on(DeleteCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A' }));
    expect(store.retrieveSessionInfo('0:1')).not.toBeNull();

    await store.updateSessionInfo('0:1', null);
    expect(store.retrieveSessionInfo('0:1')).toBeNull();
  });

  it('logs but does not throw when DDB delete fails', async () => {
    const { store, ddbMock, logger } = makeStore();
    ddbMock.on(DeleteCommand).rejects(new Error('throughput exceeded'));

    store.updateSessionInfo('0:1', null);
    await store._awaitInFlightForTest();
    expect(logger.warn).toHaveBeenCalledWith(
      expect.stringMatching(/null-clear delete failed/i),
      expect.objectContaining({ error: 'throughput exceeded' }),
    );
  });
});

describe('updateSessionInfo — immediate-write path (sessionId change)', () => {
  it('writes immediately when sessionId changes (READY-fresh-session)', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 5 }));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-B', sequence: 6 }));
    await store._awaitInFlightForTest();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(2);
  });

  it('persists the @discordjs/ws shape as DDB snake_case columns', async () => {
    const { store, ddbMock } = makeStore({ clock: () => 1_700_000_000_000 });
    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({
      sessionId: 'sess-Z',
      resumeURL: 'wss://r.discord/z',
      sequence: 99,
    }));

    const calls = ddbMock.commandCalls(PutCommand);
    expect(calls[0].args[0].input).toEqual({
      TableName: 'test-gateway-session',
      Item: {
        shard_id: '0:1',
        session_id: 'sess-Z',
        resume_url: 'wss://r.discord/z',
        sequence: 99,
        session_shard_id: 0,
        session_shard_count: 1,
        updated_at: 1_700_000_000_000,
      },
    });
  });
});

describe('updateSessionInfo — throttle path', () => {
  it('defers writes within throttle window; one flush at boundary', async () => {
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);

    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 2 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 3 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 4 }));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);

    expect(store._getMirrorForTest()).toEqual(expect.objectContaining({ sequence: 4 }));
  });

  it('issues exactly one deferred write after rapid updates', async () => {
    jest.useFakeTimers();
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 2 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 3 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 4 }));

    now += 1000;
    await jest.advanceTimersByTimeAsync(1000);
    const puts = ddbMock.commandCalls(PutCommand);
    expect(puts).toHaveLength(2);
    expect(puts[1].args[0].input.Item.sequence).toBe(4);

    jest.useRealTimers();
  });

  it('logs but does not throw when a fire-and-forget write fails', async () => {
    jest.useFakeTimers();
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock, logger } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand)
      .resolvesOnce({})
      .rejects(new Error('throttling'));

    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    now += 100;
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 2 }));
    now += 1000;
    await jest.advanceTimersByTimeAsync(1000);
    await store._awaitInFlightForTest();

    expect(logger.warn).toHaveBeenCalledWith(
      expect.stringMatching(/write failed/i),
      expect.objectContaining({ error: 'throttling' }),
    );
    jest.useRealTimers();
  });
});

describe('flushFinal', () => {
  it('cancels pending flush and writes the mirror state', async () => {
    jest.useFakeTimers();
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 99 }));

    await store.flushFinal();
    const puts = ddbMock.commandCalls(PutCommand);
    expect(puts).toHaveLength(2);
    expect(puts[1].args[0].input.Item.sequence).toBe(99);

    now += 2000;
    await jest.advanceTimersByTimeAsync(2000);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(2);

    jest.useRealTimers();
  });

  it('does not write or delete when this instance has no mirrored session', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(GetCommand).resolves({});
    await store.hydrate();
    await store.flushFinal();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    // A cold standby cannot delete a shared row that an active peer may write.
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(0);
  });

  it('is idempotent — a second call does not re-write the mirror', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).resolves({});

    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    await store.flushFinal();
    const firstCount = ddbMock.commandCalls(PutCommand).length;

    await store.flushFinal();
    await store.flushFinal();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(firstCount);
  });

  it('awaits every in-flight fire-and-forget write before exit (not just the most recent)', async () => {
    let resolveFirstWrite;
    let secondWriteFired = false;

    const rawClient = new DynamoDBClient({});
    const docClient = DynamoDBDocumentClient.from(rawClient);
    const ddbMock = mockClient(docClient);
    ddbMock.on(PutCommand)
      .callsFakeOnce(() => new Promise((resolve) => { resolveFirstWrite = resolve; }))
      .callsFake(() => { secondWriteFired = true; return Promise.resolve({}); });

    const logger = {
      info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(),
    };
    const store = createGatewaySessionStore({
      ddbClient: docClient,
      tableName: 't',
      shardId: '0:1',
      logger,
    });

    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', resumeURL: 'wss://r/a', sequence: 1 }));
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-B', resumeURL: 'wss://r/b', sequence: 2 }));
    expect(secondWriteFired).toBe(false);

    const flushPromise = store.flushFinal();
    let flushSettled = false;
    flushPromise.then(() => { flushSettled = true; });

    await new Promise((r) => setImmediate(r));
    expect(flushSettled).toBe(false);

    resolveFirstWrite({});
    await flushPromise;
    expect(flushSettled).toBe(true);
  });

  it('awaits an in-flight null-clear delete chased by a fresh-session put', async () => {
    let resolveDelete;
    let putFired = false;

    const rawClient = new DynamoDBClient({});
    const docClient = DynamoDBDocumentClient.from(rawClient);
    const ddbMock = mockClient(docClient);
    ddbMock.on(DeleteCommand).callsFake(() => new Promise((resolve) => { resolveDelete = resolve; }));
    ddbMock.on(PutCommand).callsFake(() => { putFired = true; return Promise.resolve({}); });

    const logger = {
      info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(),
    };
    const store = createGatewaySessionStore({
      ddbClient: docClient, tableName: 't', shardId: '0:1', logger,
    });

    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    await store._awaitInFlightForTest();
    store.updateSessionInfo('0:1', null);
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(1);
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-B', sequence: 1 }));
    putFired = false;
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);

    const flushPromise = store.flushFinal();
    let flushSettled = false;
    flushPromise.then(() => { flushSettled = true; });
    await new Promise((r) => setImmediate(r));
    expect(flushSettled).toBe(false);

    resolveDelete({});
    await flushPromise;
    expect(flushSettled).toBe(true);
  });

  it('after flushFinal, subsequent updateSessionInfo calls are dropped', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    await store.flushFinal();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(2); // prime + flushFinal

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-B', sequence: 2 }));
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(2);
  });
});

describe('stop()', () => {
  it('cancels pending flush without writing', async () => {
    jest.useFakeTimers();
    let now = 1_000_000;
    const clock = () => now;
    const { store, ddbMock } = makeStore({ clock, writeThrottleMs: 1000 });

    ddbMock.on(PutCommand).resolves({});

    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 1 }));
    now += 100;
    await store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'sess-A', sequence: 99 }));

    store.stop();
    now += 2000;
    await jest.advanceTimersByTimeAsync(2000);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);

    jest.useRealTimers();
  });
});

describe('throttle default', () => {
  it('exposes DEFAULT_WRITE_THROTTLE_MS at 1000', () => {
    expect(DEFAULT_WRITE_THROTTLE_MS).toBe(1000);
  });
});

describe('ordered checkpoint writes', () => {
  test('a stalled old write cannot overwrite the latest checkpoint', async () => {
    let release;
    let now = 0;
    const { store, ddbMock } = makeStore({ clock: () => now });
    ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
    store.updateSessionInfo('0:1', sessionInfo({ sequence: 0 }));
    for (let sequence = 1; sequence <= 600; sequence++) {
      now += 1000;
      store.updateSessionInfo('0:1', sessionInfo({ sequence }));
    }
    expect(store._getInFlightCountForTest()).toBe(1);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);
    release({});
    await store._awaitInFlightForTest();
    expect(ddbMock.commandCalls(PutCommand).map(call => call.args[0].input.Item.sequence)).toEqual([0, 600]);
    store.stop();
  });

  test('queued snapshots do not retain a mutable caller object', async () => {
    let release;
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'old' }));
    const ready = sessionInfo({ sessionId: 'new', sequence: 2 });
    store.updateSessionInfo('0:1', ready);
    ready.sequence = 999;
    release({});
    await store._awaitInFlightForTest();
    expect(ddbMock.commandCalls(PutCommand).at(-1).args[0].input.Item.sequence).toBe(2);
    store.stop();
  });

  test('a queued null-clear cannot erase a newer READY', async () => {
    let release;
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
    ddbMock.on(DeleteCommand).resolves({});
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'old' }));
    store.updateSessionInfo('0:1', null);
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'new' }));
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(0);
    release({});
    await store.flushFinal();
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(PutCommand).at(-1).args[0].input.Item.session_id).toBe('new');
  });

  test('an explicit null-clear follows old writes at final flush', async () => {
    let release;
    const { store, ddbMock } = makeStore();
    ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
    ddbMock.on(DeleteCommand).resolves({});
    store.updateSessionInfo('0:1', sessionInfo());
    store.updateSessionInfo('0:1', null);
    expect(store.retrieveSessionInfo('0:1')).toBeNull();
    release({});
    await store.flushFinal();
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(1);
  });

  test('a hydrated standby that never updates cannot overwrite its active peer', async () => {
    const { store, ddbMock } = makeStore();
    ddbMock.on(GetCommand).resolves({ Item: { session_id: 'peer', resume_url: 'wss://gateway.test', sequence: 1 } });
    await store.hydrate();
    await store.flushFinal();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(DeleteCommand)).toHaveLength(0);
  });
});

test('stop drops queued checkpoint work after lease loss', async () => {
  let release;
  const { store, ddbMock } = makeStore();
  ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
  store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'old' }));
  store.updateSessionInfo('0:1', sessionInfo({ sessionId: 'queued' }));
  store.stop();
  release({});
  await store._awaitInFlightForTest();
  expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);
});

test('coalescing warnings reset counts, respect the minute budget and handle clock rollback', async () => {
  let release;
  let now = 100000;
  const { store, ddbMock, logger } = makeStore({ clock: () => now });
  ddbMock.on(PutCommand).callsFakeOnce(() => new Promise(resolve => { release = resolve; })).resolves({});
  store.updateSessionInfo('0:1', sessionInfo());
  for (const time of [101000, 160999, 161000, 1000]) {
    now = time;
    store.updateSessionInfo('0:1', sessionInfo({ sessionId: String(time) }));
  }
  expect(logger.warn.mock.calls.map(([, fields]) => fields)).toEqual([
    { in_flight_writes: 1, skipped_writes: 1 },
    { in_flight_writes: 1, skipped_writes: 2 },
    { in_flight_writes: 1, skipped_writes: 1 },
  ]);
  store.stop();
  release({});
  await store._awaitInFlightForTest();
});
