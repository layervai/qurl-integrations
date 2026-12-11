const attemptHeaders = require('./helpers/qurl-webhook-attempt');

const crypto = require('crypto');
const express = require('express');
const { AUDIT_EVENTS } = require('../src/constants');

jest.mock('../src/discord', () => ({
  assignContributorRole: jest.fn(),
  notifyPRMerge: jest.fn(),
  notifyBadgeEarned: jest.fn(),
  postGoodFirstIssue: jest.fn(),
  postReleaseAnnouncement: jest.fn(),
  postStarMilestone: jest.fn(),
  postToGitHubFeed: jest.fn(),
  sendDM: jest.fn(),
}));

const mockRecordQurlView = jest.fn(async () => ({ result: 'recorded', firstView: true }));
const mockFindSendsByQurlId = jest.fn(async () => []);
jest.mock('../src/store', () => ({
  recordQurlView: mockRecordQurlView,
  findSendsByQurlId: (...args) => mockFindSendsByQurlId(...args),
  getSendRenderState: jest.fn(async () => null),
  getSendItems: jest.fn(async () => []),
  getQurlViews: jest.fn(async () => new Map()),
  tryAdvanceRenderedCount: jest.fn(),
  healthCheck: jest.fn(),
  getStats: jest.fn(() => ({})),
}));

const mockEditInteractionReply = jest.fn(async () => ({ ok: true }));
jest.mock('../src/discord-rest', () => ({
  editDM: jest.fn(async () => ({ ok: true })),
  editInteractionReply: (...args) => mockEditInteractionReply(...args),
  sendChannelMessage: jest.fn(),
}));

let mockPrimed = true;
let mockWithinLag = false;
const mockOwnerSecrets = new Map();
mockOwnerSecrets.set('usr_test', 'test-qurl-secret');
jest.mock('../src/webhook-subscriptions', () => ({
  isPrimed: () => mockPrimed,
  isWithinSiblingLagWindow: () => mockWithinLag,
  getSecretForOwner: (ownerId) => mockOwnerSecrets.get(ownerId) || null,
  start: jest.fn(),
  stop: jest.fn(),
  upsertGuild: jest.fn(),
  removeGuild: jest.fn(),
  scanOnce: jest.fn(),
  _resetForTesting: jest.fn(),
}));

const mockAudit = jest.fn();
const mockLoggerWarn = jest.fn();
jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: mockLoggerWarn,
  error: jest.fn(),
  debug: jest.fn(),
  audit: mockAudit,
}));

process.env.DDB_TABLE_PREFIX = 'qurl-bot-discord-test-';
process.env.AWS_REGION = 'us-east-2';
process.env.BASE_URL = 'http://localhost:3000';

const request = require('supertest');
const { app } = require('../src/server');
const qurlWebhookRouter = require('../src/routes/qurl-webhook');

function signBody(rawJson, secret = 'test-qurl-secret') {
  return crypto.createHmac('sha256', secret).update(rawJson).digest('hex');
}

function buildReqBodyClobberingApp() {
  const testApp = express();
  testApp.set('trust proxy', 1);
  testApp.use('/webhooks', express.json({
    limit: '1mb',
    verify: (req, _res, buf) => { req.rawBody = buf; },
  }));
  testApp.use('/webhooks', (req, _res, next) => {
    req.body = {};
    next();
  });
  testApp.use('/webhooks', qurlWebhookRouter);
  return testApp;
}

function buildRawOnlyApp() {
  const testApp = express();
  testApp.set('trust proxy', 1);
  testApp.use('/webhooks', express.raw({
    type: '*/*',
    limit: '1mb',
    verify: (req, _res, buf) => { req.rawBody = buf; },
  }));
  testApp.use('/webhooks', qurlWebhookRouter);
  return testApp;
}

const VALID_PAYLOAD = {
  id: 'evt-1',
  type: 'qurl.accessed',
  data: { qurl_id: 'q_aaaaaaaaaa1', resource_id: 'r_111', access_count: 1, consumed: false },
  owner_id: 'usr_test',
  timestamp: '2026-05-19T12:00:00Z',
  api_version: '2024-01-01',
};

beforeEach(() => {
  jest.clearAllMocks();
  mockRecordQurlView.mockImplementation(async () => ({ result: 'recorded', firstView: true }));
  mockFindSendsByQurlId.mockImplementation(async () => []);
  mockEditInteractionReply.mockImplementation(async () => ({ ok: true }));
  mockPrimed = true;
  mockWithinLag = false;
  mockOwnerSecrets.clear();
  mockOwnerSecrets.set('usr_test', 'test-qurl-secret');
});

describe('POST /webhooks/qurl — sender view-counter fast-path gate (feat #60, PR-B)', () => {
  const signedRequest = (payload) => {
    const raw = JSON.stringify(payload);
    return request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
  };

  const drain = async (n = 8) => {
    for (let i = 0; i < n; i += 1) {
      await new Promise((resolve) => setImmediate(resolve));
    }
  };

  it('enters the fast-path on result === "recorded"', async () => {
    mockRecordQurlView.mockImplementation(async () => ({ result: 'recorded', firstView: true }));
    const res = await signedRequest(VALID_PAYLOAD);
    expect(res.status).toBe(200);
    await drain();
    expect(mockFindSendsByQurlId).toHaveBeenCalledTimes(1);
    expect(mockFindSendsByQurlId).toHaveBeenCalledWith(VALID_PAYLOAD.data.qurl_id);
  });

  it('does NOT enter the fast-path on dedup result', async () => {
    mockRecordQurlView.mockImplementation(async () => ({ result: 'dedup', firstView: false }));
    const res = await signedRequest(VALID_PAYLOAD);
    expect(res.status).toBe(200);
    await drain();
    expect(mockFindSendsByQurlId).not.toHaveBeenCalled();
  });

  it('does NOT enter the fast-path on any non-"recorded" result', async () => {
    for (const result of ['updated', 'noop', 'replayed', '', null, undefined]) {
      jest.clearAllMocks();
      mockRecordQurlView.mockImplementation(async () => ({ result, firstView: false }));
      await signedRequest(VALID_PAYLOAD);
      await drain();
      expect(mockFindSendsByQurlId).not.toHaveBeenCalled();
    }
  });
});

describe('POST /webhooks/qurl — subscription-registry primed-vs-unprimed semantics', () => {
  it('returns 503 when registry is unprimed (cold start / DDB scan in-flight)', async () => {
    mockPrimed = false;
    mockOwnerSecrets.clear();
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(503);
  });

  it('returns 401 when registry is primed AND outside lag window AND owner_id is unknown', async () => {
    mockPrimed = true;
    mockWithinLag = false;
    mockOwnerSecrets.clear();
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(401);
  });

  it('returns 503 when registry is primed but owner_id is unknown AND within lag window', async () => {
    mockPrimed = true;
    mockWithinLag = true;
    mockOwnerSecrets.clear();
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(503);
  });
});

describe('POST /webhooks/qurl — signature verification', () => {
  it('accepts a request with a valid bare-hex HMAC over the raw body', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'recorded' });
    expect(mockRecordQurlView).toHaveBeenCalledWith(expect.objectContaining({
      qurlId: 'q_aaaaaaaaaa1',
      accessCount: 1,
      consumed: false,
      eventId: 'evt-1',
    }));
  });

  it('rejects a request with a wrong signature (401)', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw, 'wrong-secret'))
      .set(attemptHeaders(raw, 'wrong-secret'))
      .send(raw);
    expect(res.status).toBe(401);
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('rejects a request with a missing signature header (401)', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .send(raw);
    expect(res.status).toBe(401);
  });

  it('rejects a malformed signature (wrong length / non-hex)', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', 'not-a-hex-digest')
      .send(raw);
    expect(res.status).toBe(401);
  });

  it('rejects a sha256-prefixed signature (GitHub-style would be wrong wire shape)', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', 'sha256=' + signBody(raw))
      .send(raw);
    expect(res.status).toBe(401);
  });
});

describe('POST /webhooks/qurl — payload handling', () => {
  it('ignores non-qurl.accessed events with 200 (so qurl-service does not retry)', async () => {
    const payload = { ...VALID_PAYLOAD, type: 'qurl.created' };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual(expect.objectContaining({ status: 'ignored' }));
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('returns 200 invalid-payload when body.id missing (no replay-protection key)', async () => {
    const payload = { ...VALID_PAYLOAD };
    delete payload.id;
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it.each(['qurl.accessed', 'qurl.expired'])('%s with missing qurl_id logs only a resource reference and does not retry', async (type) => {
    const payload = { id: 'evt-1', type, owner_id: 'usr_test', data: { access_count: 1, resource_id: 'private-resource-fixture' } };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
    const logger = require('../src/logger');
    const warning = logger.warn.mock.calls.find(([message]) => message === `qURL webhook ${type} missing qurl_id`);
    expect(warning).toBeDefined();
    expect(warning[1].resource_ref).toBe(require('../src/utils/resource-id').resourceIdLogRef('private-resource-fixture'));
    expect(warning[1]).not.toHaveProperty('resource_id');
    expect(JSON.stringify(warning)).not.toContain('private-resource-fixture');
  });

  it('returns 200 invalid-payload when access_count is negative', async () => {
    const payload = {
      id: 'evt-1', type: 'qurl.accessed', owner_id: 'usr_test',
      data: { qurl_id: 'q_aaaaaaaaaa1', access_count: -3, consumed: false },
    };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
  });

  it('returns 200 invalid-payload when access_count is 0 (rejected at the wire boundary)', async () => {
    const payload = {
      id: 'evt-zero', type: 'qurl.accessed', owner_id: 'usr_test',
      data: { qurl_id: 'q_aaaaaaaaaa1', access_count: 0, consumed: false },
    };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
    expect(mockFindSendsByQurlId).not.toHaveBeenCalled();
  });

  it('surfaces store dedup result on replay', async () => {
    mockRecordQurlView.mockResolvedValueOnce({ result: 'dedup', firstView: false });
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'dedup' });
  });

  it('returns 500 (retriable) when the store throws — qurl-service redelivery is the recovery path', async () => {
    mockRecordQurlView.mockRejectedValueOnce(new Error('DDB throttled'));
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(500);
  });

  it('passes body.id through verbatim as the eventId replay key', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(mockRecordQurlView).toHaveBeenCalledWith(expect.objectContaining({
      eventId: 'evt-1',
    }));
  });

  it('rejects body.id that is not a string (e.g., an object slipped through)', async () => {
    const payload = { ...VALID_PAYLOAD, id: { weird: true } };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('rejects access_count=null (Number(null)===0 must not slip through)', async () => {
    const payload = { ...VALID_PAYLOAD, data: { ...VALID_PAYLOAD.data, access_count: null } };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('rejects fractional access_count (wire contract is Go int64; floats are a shape regression)', async () => {
    const payload = { ...VALID_PAYLOAD, data: { ...VALID_PAYLOAD.data, access_count: 1.5 } };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'invalid-payload' });
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('treats consumed as boolean-only — the string "false" does NOT coerce to true', async () => {
    const payload = { ...VALID_PAYLOAD, data: { ...VALID_PAYLOAD.data, consumed: 'false' } };
    const raw = JSON.stringify(payload);
    await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(mockRecordQurlView).toHaveBeenCalledWith(expect.objectContaining({ consumed: false }));
  });
});

describe('POST /webhooks/qurl — unknown-owner limiter (looser threshold)', () => {
  beforeEach(() => {
    jest.resetModules();
    mockPrimed = true;
    mockOwnerSecrets.clear();
    mockOwnerSecrets.set('usr_test', 'test-qurl-secret');
  });
  afterEach(() => require('../src/routes/qurl-webhook').stopIntervals());
  it('limits an unknown owner without blocking siblings behind the same IP', async () => {
    // eslint-disable-next-line global-require
    const isolatedSubs = require('../src/webhook-subscriptions');
    expect(jest.isMockFunction(isolatedSubs.start)).toBe(true);
    // eslint-disable-next-line global-require
    const isolatedApp = require('../src/server').app;
    mockPrimed = true;
    mockOwnerSecrets.clear();
    mockOwnerSecrets.set('usr_test', 'test-qurl-secret');
    const unknownPayload = { ...VALID_PAYLOAD, owner_id: 'usr_unregistered' };
    const unknownRaw = JSON.stringify(unknownPayload);
    for (let i = 0; i < 150; i++) {
      // eslint-disable-next-line no-await-in-loop
      await request(isolatedApp)
        .post('/webhooks/qurl')
        .set('Content-Type', 'application/json')
        .set('QURL-Signature', signBody(unknownRaw))
        .set(attemptHeaders(unknownRaw))
        .send(unknownRaw);
    }
    const limited = await request(isolatedApp)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(unknownRaw))
      .set(attemptHeaders(unknownRaw))
      .send(unknownRaw);
    expect(limited.status).toBe(429);
    const siblingRaw = JSON.stringify({ ...VALID_PAYLOAD, owner_id: 'usr_other_unknown' });
    const sibling = await request(isolatedApp)
      .post('/webhooks/qurl').set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(siblingRaw)).set(attemptHeaders(siblingRaw)).send(siblingRaw);
    expect(sibling.status).toBe(401);
    const validRaw = JSON.stringify(VALID_PAYLOAD);
    const valid = await request(isolatedApp)
      .post('/webhooks/qurl').set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(validRaw)).set(attemptHeaders(validRaw)).send(validRaw);
    expect(valid.status).toBe(200);
  });

  it('bounds missing-owner attempts without blocking a registered owner', async () => {
    // eslint-disable-next-line global-require
    const isolatedApp = require('../src/server').app;
    const missingRaw = JSON.stringify({ ...VALID_PAYLOAD, owner_id: undefined });
    for (let i = 0; i <= 150; i++) {
      // eslint-disable-next-line no-await-in-loop
      const attempt = await request(isolatedApp)
        .post('/webhooks/qurl').set('Content-Type', 'application/json')
        .set('QURL-Signature', signBody(missingRaw)).set(attemptHeaders(missingRaw)).send(missingRaw);
      expect(attempt.status).toBe(i < 150 ? 401 : 429);
    }
    const validRaw = JSON.stringify(VALID_PAYLOAD);
    const valid = await request(isolatedApp)
      .post('/webhooks/qurl').set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(validRaw)).set(attemptHeaders(validRaw)).send(validRaw);
    expect(valid.status).toBe(200);
  });

  it('caps rotating unknown owners without blocking a registered owner', async () => {
    const isolatedApp = require('../src/server').app;
    for (let i = 0; i <= 1500; i++) {
      const raw = JSON.stringify({ ...VALID_PAYLOAD, owner_id: `usr_rotating_${i}` });
      // eslint-disable-next-line no-await-in-loop
      const response = await request(isolatedApp).post('/webhooks/qurl')
        .set('Content-Type', 'application/json').set('QURL-Signature', signBody(raw)).set(attemptHeaders(raw)).send(raw);
      expect(response.status).toBe(i < 1500 ? 401 : 429);
    }
    const raw = JSON.stringify(VALID_PAYLOAD);
    const registered = await request(isolatedApp).post('/webhooks/qurl')
      .set('Content-Type', 'application/json').set('QURL-Signature', signBody(raw)).set(attemptHeaders(raw)).send(raw);
    expect(registered.status).toBe(200);
  }, 15000);

  it.each([123, {}, [], true])('rejects a non-string owner cleanly: %j', async owner_id => {
    const isolatedApp = require('../src/server').app;
    const raw = JSON.stringify({ ...VALID_PAYLOAD, owner_id });
    const response = await request(isolatedApp).post('/webhooks/qurl')
      .set('Content-Type', 'application/json').set('QURL-Signature', signBody(raw)).set(attemptHeaders(raw)).send(raw);
    expect(response.status).toBe(401);
  });

});

describe('POST /webhooks/qurl — unknown-owner capacity preservation', () => {
  beforeAll(() => {
    jest.resetModules();
  });

  afterAll(() => require('../src/routes/qurl-webhook').stopIntervals());

  it('keeps exhausted owner counters at capacity while admitting a valid known owner', async () => {
    const hardening = jest.requireActual('../src/utils/webhook-hardening');
    const createLimiter = hardening.createBadSigLimiter;
    const factory = jest.spyOn(hardening, 'createBadSigLimiter').mockImplementation((options = {}) =>
      createLimiter({ ...options, globalCap: options.preserveAtCapacity ? 2 : options.globalCap }));
    let isolatedApp;
    try {
      // eslint-disable-next-line global-require
      isolatedApp = require('../src/server').app;
    } finally {
      factory.mockRestore();
    }
    const send = (ownerId) => {
      const raw = JSON.stringify({ ...VALID_PAYLOAD, owner_id: ownerId });
      return request(isolatedApp).post('/webhooks/qurl')
        .set('Content-Type', 'application/json').set('QURL-Signature', signBody(raw)).set(attemptHeaders(raw)).send(raw);
    };
    for (let i = 0; i < 150; i++) {
      // eslint-disable-next-line no-await-in-loop
      expect((await send('usr_drifted')).status).toBe(401);
    }
    expect((await send('usr_second')).status).toBe(401);
    expect((await send('usr_rotated')).status).toBe(429);
    expect(jest.requireMock('../src/logger').audit)
      .toHaveBeenCalledWith(AUDIT_EVENTS.QURL_WEBHOOK_RATE_LIMITED, {});
    expect((await send('usr_drifted')).status).toBe(429);
    expect((await send('usr_test')).status).toBe(200);
  });
});

describe('POST /webhooks/qurl — bad-sig limiter scope (only HMAC failures count)', () => {
  beforeAll(() => {
    jest.resetModules();
  });
  it('does NOT increment bad-sig limiter on OWNER_UNKNOWN', async () => {
    // eslint-disable-next-line global-require
    const isolatedSubs = require('../src/webhook-subscriptions');
    expect(jest.isMockFunction(isolatedSubs.start)).toBe(true);
    // eslint-disable-next-line global-require
    const isolatedApp = require('../src/server').app;
    mockPrimed = true;
    mockOwnerSecrets.clear();
    mockOwnerSecrets.set('usr_test', 'test-qurl-secret');
    const unknownPayload = { ...VALID_PAYLOAD, owner_id: 'usr_unregistered' };
    const unknownRaw = JSON.stringify(unknownPayload);

    for (let i = 0; i < 30; i++) {
      // eslint-disable-next-line no-await-in-loop
      const r = await request(isolatedApp)
        .post('/webhooks/qurl')
        .set('Content-Type', 'application/json')
        .set('QURL-Signature', signBody(unknownRaw))
        .set(attemptHeaders(unknownRaw))
        .send(unknownRaw);
      expect(r.status).toBe(401);
    }

    const validRaw = JSON.stringify(VALID_PAYLOAD);
    const valid = await request(isolatedApp)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(validRaw))
      .set(attemptHeaders(validRaw))
      .send(validRaw);
    expect(valid.status).toBe(200);
  });
});

describe('POST /webhooks/qurl — multi-secret HMAC selection (BYOK view counter)', () => {
  it('picks the secret matching body.owner_id, not a sibling owner', async () => {
    mockOwnerSecrets.set('usr_test', 'secret-A');
    mockOwnerSecrets.set('usr_sibling', 'secret-B');
    const payload = { ...VALID_PAYLOAD, owner_id: 'usr_test' };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw, 'secret-B'))
      .set(attemptHeaders(raw, 'secret-B'))
      .send(raw);
    expect(res.status).toBe(401);
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('accepts a request signed with the owner_id-resolved secret', async () => {
    mockOwnerSecrets.set('usr_byok_guild', 'guild-specific-secret');
    const payload = { ...VALID_PAYLOAD, owner_id: 'usr_byok_guild' };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw, 'guild-specific-secret'))
      .set(attemptHeaders(raw, 'guild-specific-secret'))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'recorded' });
  });
});

describe('POST /webhooks/qurl — raw body owner_id parse failure modes', () => {
  it('extracts owner_id from req.rawBody even if req.body is clobbered before the router', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    const res = await request(buildReqBodyClobberingApp())
      .post('/webhooks/qurl')
      .set('X-Forwarded-For', '198.51.100.42')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ status: 'recorded' });
    expect(mockRecordQurlView).toHaveBeenCalledWith(expect.objectContaining({
      qurlId: VALID_PAYLOAD.data.qurl_id,
      eventId: VALID_PAYLOAD.id,
    }));
  });

  it('returns 401 when rawBody JSON parsing rejects a signed out-of-contract wire shape', async () => {
    const raw = Buffer.concat([
      Buffer.from([0xef, 0xbb, 0xbf]),
      Buffer.from(JSON.stringify(VALID_PAYLOAD)),
    ]);
    const res = await request(buildRawOnlyApp())
      .post('/webhooks/qurl')
      .set('X-Forwarded-For', '198.51.100.43')
      .set('Content-Type', 'application/octet-stream')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(401);
    expect(mockLoggerWarn).toHaveBeenCalledWith(
      'qURL webhook raw body JSON parse failed',
      expect.objectContaining({ error: expect.any(String) }),
    );
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('returns 401 when body.owner_id is missing entirely', async () => {
    const payload = { ...VALID_PAYLOAD };
    delete payload.owner_id;
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(401);
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('returns 401 when body.owner_id is non-string (e.g. object slipped through)', async () => {
    const payload = { ...VALID_PAYLOAD, owner_id: { weird: true } };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(401);
  });

  it('returns 401 when body.owner_id is empty string', async () => {
    const payload = { ...VALID_PAYLOAD, owner_id: '' };
    const raw = JSON.stringify(payload);
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect(res.status).toBe(401);
  });

  it('rejects malformed JSON on the real /webhooks parser before the route handler runs', async () => {
    const raw = '{"owner_id":';
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    expect([400, 500]).toContain(res.status);
    expect(mockLoggerWarn).not.toHaveBeenCalledWith(
      'qURL webhook raw body JSON parse failed',
      expect.any(Object),
    );
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('rejects >1mb /webhooks bodies before the route handler runs', async () => {
    const big = JSON.stringify({ x: 'a'.repeat(2 * 1024 * 1024) });
    const res = await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(big))
      .set(attemptHeaders(big))
      .send(big);
    expect([400, 413, 500]).toContain(res.status);
    expect(mockRecordQurlView).not.toHaveBeenCalled();
  });

  it('fires CACHE_MISS_UNKNOWN_OWNER audit on missing body.owner_id', async () => {
    const payload = { ...VALID_PAYLOAD };
    delete payload.owner_id;
    const raw = JSON.stringify(payload);
    await request(app)
      .post('/webhooks/qurl')
      .set('Content-Type', 'application/json')
      .set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw))
      .send(raw);
    const auditCalls = mockAudit.mock.calls;
    const ownerMissCall = auditCalls.find(([event]) => event === 'qurl_webhook_cache_miss_unknown_owner');
    expect(ownerMissCall).toBeDefined();
    expect(ownerMissCall[1]).toEqual(expect.objectContaining({ result: 'owner_id_missing' }));
  });
});

describe('POST /webhooks/qurl — bad-signature rate limit', () => {
  let isolatedApp;
  beforeAll(() => {
    jest.resetModules();
    // eslint-disable-next-line global-require
    isolatedApp = require('../src/server').app;
  });
  it('returns 429 once an IP crosses BAD_SIG_MAX failed-signature attempts', async () => {
    // HTTP scheduling under full-suite load must not age attempts out of the window.
    let now = Date.now();
    const clock = jest.spyOn(Date, 'now').mockImplementation(() => now);
    try {
      const raw = JSON.stringify(VALID_PAYLOAD);
      for (let i = 0; i < 30; i++) {
        // eslint-disable-next-line no-await-in-loop
        await request(isolatedApp)
          .post('/webhooks/qurl')
          .set('Content-Type', 'application/json')
          .set('QURL-Signature', signBody(raw, 'wrong-secret'))
          .send(raw)
          .expect(401);
      }
      const res = await request(isolatedApp)
        .post('/webhooks/qurl')
        .set('Content-Type', 'application/json')
        .set('QURL-Signature', signBody(raw))
        .send(raw);
      expect(res.status).toBe(429);
      expect(res.body.error).toBe('Too many invalid webhook attempts');
      now += 60_001;
      await request(isolatedApp)
        .post('/webhooks/qurl')
        .set('Content-Type', 'application/json')
        .set('QURL-Signature', signBody(raw))
        .set(attemptHeaders(raw))
        .send(raw)
        .expect(200);
    } finally {
      clock.mockRestore();
    }

  });
});

describe('signed delivery attempt freshness', () => {
  const now = 1_793_638_800_000;
  const cases = [
    ['current attempt with old event', 0, {}, 200],
    ['past edge', -300, {}, 200],
    ['future edge', 300, {}, 200],
    ['expired attempt', -301, {}, 401],
    ['future attempt', 301, {}, 401],
    ['missing timestamp', 0, { 'QURL-Timestamp': null }, 401],
    ['missing v2', 0, { 'QURL-Signature-V2': null }, 401],
    ['decimal timestamp', 0, { 'QURL-Timestamp': '1793638800.5' }, 401],
    ['unsafe timestamp', 0, { 'QURL-Timestamp': '9999999999999999' }, 401],
    ['duplicate timestamp', 0, { 'QURL-Timestamp': ['1793638800', '1793638800'] }, 401],
    ['duplicate signature', 0, { 'QURL-Signature-V2': ['a'.repeat(64), 'a'.repeat(64)] }, 401],
    ['bad signature', 0, { 'QURL-Signature-V2': 'a'.repeat(64) }, 401],
    ['changed signed timestamp', -301, { 'QURL-Timestamp': '1793638800' }, 401],
  ];
  it.each(cases)('%s', async (name, offset, overrides, status) => {
    const clock = jest.spyOn(Date, 'now').mockReturnValue(now);
    try {
      const raw = JSON.stringify(VALID_PAYLOAD);
      const headers = { ...attemptHeaders(raw, 'test-qurl-secret', String(now / 1000 + offset)), ...overrides };
      let req = request(app).post('/webhooks/qurl').set('Content-Type', 'application/json')
        .set('X-Forwarded-For', '192.0.2.49').set('QURL-Signature', signBody(raw));
      for (const [key, value] of Object.entries(headers)) if (value !== null) req = req.set(key, value);
      const res = await req.send(raw);
      expect(res.status).toBe(status);
      if (status === 200) expect(mockRecordQurlView).toHaveBeenCalledTimes(1);
      else expect(mockRecordQurlView).not.toHaveBeenCalled();
      if (['expired attempt', 'future attempt'].includes(name)) {
        expect(mockAudit).toHaveBeenCalledWith('qurl_webhook_replay_rejected', expect.objectContaining({ result: 'replay_rejected' }));
      } else if (status === 401) {
        expect(mockAudit).toHaveBeenCalledWith('qurl_webhook_signature_invalid', expect.objectContaining({
          result: ['bad signature', 'changed signed timestamp'].includes(name) ? 'sig_invalid' : 'attempt_headers_invalid',
        }));
        expect(mockAudit).not.toHaveBeenCalledWith('qurl_webhook_replay_rejected', expect.any(Object));
      }
    } finally { clock.mockRestore(); }
  });
});

describe('authenticated attempt failures do not throttle fresh senders', () => {
  const receiver = buildRawOnlyApp();
  it('calibrates the same burst against a real v2 HMAC failure', async () => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    let res;
    for (let i = 0; i < 31; i++) {
      res = await request(receiver).post('/webhooks/qurl').set('Content-Type', 'application/json')
        .set('X-Forwarded-For', '192.0.2.52').set('QURL-Signature', signBody(raw))
        .set(attemptHeaders(raw, 'wrong-v2-secret')).send(raw);
    }
    expect(res.status).toBe(429);
  });
  it.each(['stale', 'missing'])('%s attempts leave fresh delivery available', async (mode) => {
    const raw = JSON.stringify(VALID_PAYLOAD);
    for (let i = 0; i < 31; i++) {
      const headers = mode === 'stale'
        ? attemptHeaders(raw, 'test-qurl-secret', String(Math.floor(Date.now() / 1000) - 301)) : {};
      const res = await request(receiver).post('/webhooks/qurl').set('Content-Type', 'application/json')
        .set('X-Forwarded-For', '192.0.2.51').set('QURL-Signature', signBody(raw)).set(headers).send(raw);
      expect(res.status).toBe(401);
    }
    const res = await request(receiver).post('/webhooks/qurl').set('Content-Type', 'application/json')
      .set('X-Forwarded-For', '192.0.2.51').set('QURL-Signature', signBody(raw))
      .set(attemptHeaders(raw)).send(raw);
    expect(res.status).toBe(200);
  });
});

describe('Go HTTP delivery wire contract', () => {
  const captured = require('./fixtures/qurl-attempt-wire.json');
  it.each([
    ['current attempt for old event', 0, false, 200],
    ['captured request after window', 301_000, false, 401],
    ['captured request before window', -301_000, false, 401],
    ['legacy body signature cannot replace v2', 0, true, 401],
  ])('%s', async (_name, clockOffset, removeV2, status) => {
    const attemptTime = Number(captured.headers['QURL-Timestamp']) * 1000;
    const clock = jest.spyOn(Date, 'now').mockReturnValue(attemptTime + clockOffset);
    try {
      const headers = { ...captured.headers };
      if (removeV2) delete headers['QURL-Signature-V2'];
      const res = await request(app).post('/webhooks/qurl')
        .set('X-Forwarded-For', '192.0.2.50').set('Content-Type', 'application/json')
        .set(headers).send(captured.body);
      expect(res.status).toBe(status);
      if (status === 200) {
        expect(mockRecordQurlView).toHaveBeenCalledTimes(1);
        expect(Date.parse(JSON.parse(captured.body).timestamp)).toBeLessThan(attemptTime - 300_000);
      } else expect(mockRecordQurlView).not.toHaveBeenCalled();
    } finally { clock.mockRestore(); }
  });
});
