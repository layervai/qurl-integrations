
const {
  CRID_RESOURCE_ID,
  PUBLIC_KEY_RESOURCE_ID,
} = require('./helpers/qurl-fixtures');

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

const originalFetch = globalThis.fetch;

function apiOk(status, data) {
  return {
    ok: true,
    status,
    headers: { get: () => null },
    json: async () => (data === undefined ? {} : { data }),
  };
}

function apiError(status, { code = 'error', detail } = {}) {
  return {
    ok: false,
    status,
    headers: { get: () => null },
    json: async () => ({
      error: { status, code, title: `HTTP ${status}`, detail: detail ?? `HTTP ${status}` },
    }),
  };
}

describe('qURL client — getIdentity', () => {
  let qurl;

  beforeEach(() => {
    jest.resetModules();
    // Distinct from the guild key below to pin that getIdentity never falls
    // back to the bot's own key.
    jest.mock('../src/config', () => ({
      QURL_API_KEY: 'fallback-api-key',
      QURL_ENDPOINT: 'https://api.test.local/',
    }));
    jest.mock('../src/logger', () => ({
      info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(), audit: jest.fn(),
    }));
    qurl = require('../src/qurl');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('gets the identity for the provided guild key', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(
      apiOk(200, {
        owner_id: 'owner-123',
        auth_type: 'api_key',
        api_key: {
          key_id: 'key-123',
          key_prefix: 'lv_live_abc',
          scopes: ['qurl:read', 'qurl:write'],
        },
      }),
    );

    const result = await qurl.getIdentity('stored-guild-key');

    const [url, opts] = globalThis.fetch.mock.calls[0];
    expect(url).toBe('https://api.test.local/v1/me');
    expect(opts.method).toBe('GET');
    expect(opts.redirect).toBe('error');
    expect(opts.signal).toBeInstanceOf(AbortSignal);
    expect(opts.headers.Authorization).toBe('Bearer stored-guild-key');
    expect(opts.headers['User-Agent']).toBe('qurl-discord-bot/1.0');
    expect(result.api_key).toEqual({
      key_id: 'key-123',
      key_prefix: 'lv_live_abc',
      scopes: ['qurl:read', 'qurl:write'],
    });
  });

  it.each([401, 403])('preserves a redacted %i status for callers', async (status) => {
    const logger = require('../src/logger');
    const secretBody = 'sensitive-body-marker-do-not-log';
    const response = apiError(status, { code: 'auth_error', detail: secretBody });
    response.body = { cancel: jest.fn().mockResolvedValue(undefined) };
    globalThis.fetch = jest.fn().mockResolvedValue(response);

    const error = await qurl.getIdentity('stored-guild-key', 'guild-1').then(
      () => { throw new Error('expected rejection'); },
      (err) => err,
    );

    expect(error.status).toBe(status);
    expect(error.message).not.toContain(secretBody);
    // The module-level debug line carries the guild and status, never the key.
    expect(logger.debug).toHaveBeenCalledWith('qURL API error', expect.objectContaining({
      method: 'GET', path: '/me', status, guild_id: 'guild-1',
    }));
    expect(JSON.stringify(logger.debug.mock.calls)).not.toContain('stored-guild-key');
    expect(JSON.stringify(logger.debug.mock.calls)).not.toContain(secretBody);
    // This is a user-initiated tenant-key result. The infra metric filter pages
    // on every dependency-auth audit event, so expected rejected keys must not
    // emit the service-credential outage signal.
    expect(logger.audit).not.toHaveBeenCalled();
    expect(response.body.cancel).toHaveBeenCalledTimes(1);
  });

  it('rejects a non-JSON identity response without exposing its body', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => { throw new SyntaxError('secret response fragment'); },
    });

    const error = await qurl.getIdentity('stored-guild-key').then(
      () => { throw new Error('expected rejection'); },
      err => err,
    );
    expect(error.message).toBe('qURL API GET /me failed (identity_invalid_json)');
    expect(error.message).not.toContain('secret response fragment');
  });

  it('redacts a fetch rejection without retrying', async () => {
    const networkError = new TypeError('fetch failed');
    globalThis.fetch = jest.fn().mockRejectedValue(networkError);

    await expect(qurl.getIdentity('stored-guild-key'))
      .rejects.toThrow('qURL API GET /me failed (network_error)');
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('normalizes missing or malformed identity display fields after a successful check', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiOk(200, {
      owner_id: 'owner-123',
      auth_type: 'api_key',
      api_key: { key_id: 'key-123', scopes: ['qurl:read', null] },
    }));

    await expect(qurl.getIdentity('stored-guild-key')).resolves.toMatchObject({
      api_key: { key_prefix: '', scopes: ['qurl:read'] },
    });
  });

  it.each([undefined, '', '   '])('rejects a missing or blank owner identity (%p)', async (ownerId) => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiOk(200, {
      owner_id: ownerId, api_key: {},
    }));
    await expect(qurl.getIdentity('stored-guild-key'))
      .rejects.toThrow('qURL API GET /me failed (identity_invalid_shape)');
  });

  it('rejects an identity response missing the API-key identity block', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiOk(200, {
      owner_id: 'owner-123',
      auth_type: 'api_key',
    }));

    await expect(qurl.getIdentity('stored-guild-key'))
      .rejects.toThrow('qURL API GET /me failed (identity_invalid_shape)');
  });

  it('rejects an array in place of the API-key identity block', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiOk(200, {
      owner_id: 'owner-123',
      auth_type: 'api_key',
      api_key: [],
    }));

    await expect(qurl.getIdentity('stored-guild-key'))
      .rejects.toThrow('qURL API GET /me failed (identity_invalid_shape)');
  });

  it.each([null, ''])('rejects a missing guild key before making a request', async (apiKey) => {
    globalThis.fetch = jest.fn();

    await expect(qurl.getIdentity(apiKey)).rejects.toThrow('Guild qURL API key is not configured');
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it.each([429, 503])('makes one attempt when qurl-service returns %i', async (status) => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(status));

    await expect(qurl.getIdentity('stored-guild-key')).rejects.toMatchObject({ status });
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });
});

describe('qURL client — getResourceStatus', () => {
  let qurl;

  beforeEach(() => {
    jest.resetModules();
    jest.mock('../src/config', () => ({
      QURL_API_KEY: 'test-api-key',
      QURL_ENDPOINT: 'https://api.test.local',
    }));
    jest.mock('../src/logger', () => ({
      info: jest.fn(),
      warn: jest.fn(),
      error: jest.fn(),
      debug: jest.fn(),
      audit: jest.fn(),
    }));
    qurl = require('../src/qurl');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('sends a real-shaped CRID to GET /v1/qurls/:resourceId', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(
      apiOk(200, {
        resource_id: PUBLIC_KEY_RESOURCE_ID,
        qurls: [{ qurl_id: 'q1', use_count: 0, status: 'active', created_at: '2026-01-01' }],
      }),
    );

    const result = await qurl.getResourceStatus(CRID_RESOURCE_ID);

    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
    const [url, opts] = globalThis.fetch.mock.calls[0];
    expect(url).toBe(`https://api.test.local/v1/qurls/${CRID_RESOURCE_ID}`);
    expect(opts.method).toBe('GET');
    expect(opts.headers.Authorization).toBe('Bearer test-api-key');
    expect(opts.headers['User-Agent']).toBe('qurl-discord-bot/1.0');
    expect(result.resource_id).toBe(PUBLIC_KEY_RESOURCE_ID);
    expect(result.access_tokens).toHaveLength(1);
  });

  it.each([
    ['path separators', '../resources/x'],
    ['an overlong value', 'a'.repeat(1025)],
  ])('rejects %s before status network work', async (_kind, resourceId) => {
    globalThis.fetch = jest.fn();

    await expect(qurl.getResourceStatus(resourceId)).rejects
      .toThrow(/Invalid resource ID format/);
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it('throws on 404 API error (status-only message, body redacted)', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(404, { code: 'not_found' }));

    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/qURL API GET.*failed.*404/);
  });

  it('re-wraps an unexpected 204 to a code-only error (status-0 redaction allowlist)', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiOk(204, undefined));

    const thrown = await qurl.getResourceStatus(CRID_RESOURCE_ID).then(
      () => { throw new Error('expected rejection'); },
      (e) => e,
    );
    expect(thrown.message).toMatch(/qURL API GET .*failed \(unexpected_response\)/);
    expect(thrown.message).not.toMatch(/Unexpected 204|No Content/);
  });

  it.each([
    ['GET status', resourceId => qurl.getResourceStatus(resourceId)],
    ['DELETE revoke', resourceId => qurl.revokeResource(resourceId)],
  ])('rejects an access token passed as a resource ID without logging or echoing it (%s)', async (_label, invoke) => {
    const logger = require('../src/logger');
    const accessToken = ['at', 'sensitive-access-marker'].join('_');
    globalThis.fetch = jest.fn();

    const thrown = await invoke(accessToken).then(
      () => { throw new Error('expected rejection'); },
      error => error,
    );

    expect(globalThis.fetch).not.toHaveBeenCalled();
    expect(thrown.message).toBe('Invalid resource ID format');
    expect(thrown.message).not.toContain(accessToken);
    const allLogs = JSON.stringify([
      logger.debug.mock.calls,
      logger.info.mock.calls,
      logger.warn.mock.calls,
      logger.error.mock.calls,
      logger.audit.mock.calls,
    ]);
    expect(allLogs).not.toContain(accessToken);
  });

  it.each([undefined, null, 123, {}, ['r_resource']])(
    'rejects a non-string resource ID without coercing it (%p)',
    (resourceId) => {
      expect(() => qurl.validateResourceId(resourceId)).toThrow('Invalid resource ID format');
    },
  );

  it('rejects a malformed resource ID with a generic, non-echoing error', async () => {
    const logger = require('../src/logger');
    const malformedId = 'bad/id#sensitive-marker';
    globalThis.fetch = jest.fn();

    const thrown = await qurl.getResourceStatus(malformedId).catch(error => error);

    expect(globalThis.fetch).not.toHaveBeenCalled();
    expect(thrown.message).toBe('Invalid resource ID format');
    expect(thrown.message).not.toContain(malformedId);
    expect(JSON.stringify([
      logger.debug.mock.calls,
      logger.info.mock.calls,
      logger.warn.mock.calls,
      logger.error.mock.calls,
      logger.audit.mock.calls,
    ])).not.toContain(malformedId);
  });

  it.each([
    ['GET status', resourceId => qurl.getResourceStatus(resourceId)],
    ['DELETE revoke', resourceId => qurl.revokeResource(resourceId)],
  ])('rejects a public-key resource ID before network work, as SDK 2.x requires a CRID (%s)', async (_label, invoke) => {
    globalThis.fetch = jest.fn();

    await expect(invoke(PUBLIC_KEY_RESOURCE_ID)).rejects.toThrow(/failed \(client_validation\)/);
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it('re-wraps SDK client-validation errors without echoing the rejected identifier', async () => {
    const logger = require('../src/logger');
    const { QURLClient, ERROR_CODE_CLIENT_VALIDATION } = require('@layervai/qurl');
    const unknownCredential = 'ak_sensitive-future-credential';
    const clientError = Object.assign(
      new Error(`delete rejected ${unknownCredential}`),
      { status: 0, code: ERROR_CODE_CLIENT_VALIDATION },
    );
    const deleteSpy = jest.spyOn(QURLClient.prototype, 'deleteResource').mockRejectedValueOnce(clientError);

    try {
      const thrown = await qurl.revokeResource(unknownCredential).catch(error => error);

      expect(thrown.message).toBe(
        'qURL API DELETE /resources/:resourceId failed (client_validation)',
      );
      expect(thrown.message).not.toContain(unknownCredential);
      expect(JSON.stringify(logger.debug.mock.calls)).not.toContain(unknownCredential);
    } finally {
      deleteSpy.mockRestore();
    }
  });

  it('re-wraps an uncoded SDK throw without echoing a resource credential', async () => {
    const logger = require('../src/logger');
    const { QURLClient } = require('@layervai/qurl');
    const unknownCredential = 'ak_sensitive-uncoded-credential';
    const deleteSpy = jest.spyOn(QURLClient.prototype, 'deleteResource')
      .mockRejectedValueOnce(new TypeError(`delete rejected ${unknownCredential}`));

    try {
      const thrown = await qurl.revokeResource(unknownCredential).catch(error => error);

      expect(thrown.message).toBe(
        'qURL API DELETE /resources/:resourceId failed (unknown_error)',
      );
      expect(JSON.stringify([
        thrown.message,
        logger.debug.mock.calls,
        logger.audit.mock.calls,
      ])).not.toContain(unknownCredential);
    } finally {
      deleteSpy.mockRestore();
    }
  });
});

describe('qURL client — revokeOrdinaryLinks', () => {
  let qurl;

  beforeEach(() => {
    jest.resetModules();
    jest.mock('../src/config', () => ({
      QURL_API_KEY: 'test-api-key',
      QURL_ENDPOINT: 'https://api.test.local',
    }));
    qurl = require('../src/qurl');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('refuses an empty batch instead of reporting a vacuous success', async () => {
    globalThis.fetch = jest.fn();
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, [], 'guild-key'))
      .rejects.toThrow('No qURL revoke token ids to revoke');
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });


  it.each([
    ['public key', PUBLIC_KEY_RESOURCE_ID],
    ['CRID', CRID_RESOURCE_ID],
  ])('revokes each child on the verified %s parent CRID without deleting the parent', async (_, recorded) => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiOk(200, {
        resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [],
      }))
      .mockResolvedValue(apiOk(204));

    await qurl.revokeOrdinaryLinks(recorded, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2'], 'guild-key');

    const calls = globalThis.fetch.mock.calls.map(([url, init]) => [init?.method || 'GET', String(url)]);
    expect(calls).toEqual([
      ['GET', 'https://api.test.local/v1/qurls/q_aaaaaaaaaa1'],
      ['DELETE', `https://api.test.local/v1/resources/${CRID_RESOURCE_ID}/qurls/q_aaaaaaaaaa1`],
      ['DELETE', `https://api.test.local/v1/resources/${CRID_RESOURCE_ID}/qurls/q_aaaaaaaaaa2`],
    ]);
  });

  it.each([
    ['resource id', 'at_bearer_like', ['q_aaaaaaaaaa1'], 'Invalid resource ID format'],
    ['token id', PUBLIC_KEY_RESOURCE_ID, ['at_bearer_like'], 'Invalid qURL revoke token identity'],
  ])('rejects an invalid %s before network work', async (_, resourceId, qurlIds, message) => {
    globalThis.fetch = jest.fn();
    await expect(qurl.revokeOrdinaryLinks(resourceId, qurlIds, 'guild-key')).rejects.toThrow(message);
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it('attempts every child after a mid-batch DELETE failure and converges when the retry repeats revoked children', async () => {
    const parent = apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] });
    const ids = ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2', 'q_aaaaaaaaaa3'];
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(parent)
      .mockResolvedValueOnce(apiOk(204))
      .mockResolvedValue(apiError(400, { code: 'bad_request' }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ids, 'guild-key'))
      .rejects.toThrow('failed (400)');
    expect(globalThis.fetch).toHaveBeenCalledTimes(4);

    // Retry: the retained index still resolves the revoked first child and
    // repeated child DELETEs return 204.
    globalThis.fetch = jest.fn().mockResolvedValueOnce(parent).mockResolvedValue(apiOk(204));
    await qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ids, 'guild-key');
    expect(globalThis.fetch).toHaveBeenCalledTimes(4);
  });

  it('resolves the parent from the next child when the first is no longer indexed', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiError(404, { code: 'not_found' }))
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] }))
      .mockResolvedValue(apiOk(204));

    await qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2'], 'guild-key');

    expect(globalThis.fetch.mock.calls.map(([url]) => String(url)).slice(0, 2)).toEqual([
      'https://api.test.local/v1/qurls/q_aaaaaaaaaa1',
      'https://api.test.local/v1/qurls/q_aaaaaaaaaa2',
    ]);
    expect(globalThis.fetch).toHaveBeenCalledTimes(4);
  });

  it('bounds the whole batch, retries included, by one size-scaled budget', async () => {
    const budget = new AbortController();
    const timeoutSpy = jest.spyOn(AbortSignal, 'timeout').mockImplementation(ms => (
      ms === 50_000 ? budget.signal : new AbortController().signal
    ));
    const signals = [];
    globalThis.fetch = jest.fn().mockImplementation(async (_url, init) => {
      signals.push(init.signal);
      return signals.length === 1
        ? apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] })
        : apiOk(204);
    });
    try {
      await qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1'], 'guild-key');
      expect(timeoutSpy).toHaveBeenCalledWith(50_000);
      expect(signals).toHaveLength(2);
      budget.abort();
      expect(signals.every(signal => signal.aborted)).toBe(true);
    } finally {
      timeoutSpy.mockRestore();
    }
  });

  it('returns a long parent-read Retry-After without an uncancellable SDK sleep', async () => {
    const response = apiError(429);
    response.headers.get = name => name.toLowerCase() === 'retry-after' ? '3600' : null;
    globalThis.fetch = jest.fn().mockResolvedValueOnce(response);
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1'], 'guild-key'))
      .rejects.toMatchObject({ status: 429, failedCount: 1 });
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('stops SDK deletes at the parent deadline and retains the first confirmation', async () => {
    const budget = new AbortController();
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID }))
      .mockImplementationOnce(async () => { budget.abort(); return apiOk(204); });
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID,
      ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2', 'q_aaaaaaaaaa3'], 'guild-key', { signal: budget.signal }))
      .rejects.toMatchObject({ failedCount: 2, confirmedQurlIds: ['q_aaaaaaaaaa1'] });
    expect(globalThis.fetch).toHaveBeenCalledTimes(2);
  });

  it('stops mid-batch once the budget expires', async () => {
    const budget = new AbortController();
    const timeoutSpy = jest.spyOn(AbortSignal, 'timeout').mockImplementation(ms => (
      ms === 75_000 ? budget.signal : new AbortController().signal
    ));
    globalThis.fetch = jest.fn().mockImplementation(async (_url, init) => {
      if (init.signal.aborted) throw init.signal.reason;
      if (globalThis.fetch.mock.calls.length === 1) {
        return apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] });
      }
      budget.abort(new DOMException('budget', 'TimeoutError'));
      return apiOk(204);
    });
    try {
      const err = await qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2'], 'guild-key').catch(e => e);
      // Budget exhaustion surfaces as a body-free SDK network/timeout error,
      // not the redacted unknown_error, so operators can tell it apart.
      const { ERROR_CODE_NETWORK, ERROR_CODE_TIMEOUT } = require('@layervai/qurl');
      expect([ERROR_CODE_NETWORK, ERROR_CODE_TIMEOUT]).toContain(err.code);
      expect(err.message).not.toContain('unknown_error');
      expect(globalThis.fetch).toHaveBeenCalledTimes(2);
    } finally {
      timeoutSpy.mockRestore();
    }
  });

  it('surfaces the service rejection when a batch child belongs to another parent', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] }))
      .mockResolvedValueOnce(apiOk(204))
      .mockResolvedValueOnce(apiError(404, { code: 'not_found' }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_bbbbbbbbbb1'], 'guild-key'))
      .rejects.toThrow('qURL API DELETE /resources/:resourceId/qurls/:qurlId failed (404)');
  });

  it('rejects a batch larger than ten children before network work', async () => {
    globalThis.fetch = jest.fn();
    const ids = Array.from({ length: 11 }, (_, i) => `q_${String(i).padStart(11, '0')}`);
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ids, 'guild-key'))
      .rejects.toThrow('Invalid qURL revoke token list');
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it('still revokes live siblings after one child DELETE fails, then fails closed', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiError(404, { code: 'not_found' }))
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] }))
      .mockResolvedValueOnce(apiError(404, { code: 'not_found' }))
      .mockResolvedValueOnce(apiOk(204));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2'], 'guild-key'))
      .rejects.toMatchObject({
        message: 'qURL API DELETE /resources/:resourceId/qurls/:qurlId failed (404)',
        failedCount: 1,
        confirmedQurlIds: ['q_aaaaaaaaaa2'],
      });
    expect(globalThis.fetch.mock.calls.map(([url, init]) => [init?.method || 'GET', String(url)]).slice(2)).toEqual([
      ['DELETE', `https://api.test.local/v1/resources/${CRID_RESOURCE_ID}/qurls/q_aaaaaaaaaa1`],
      ['DELETE', `https://api.test.local/v1/resources/${CRID_RESOURCE_ID}/qurls/q_aaaaaaaaaa2`],
    ]);
  });

  it('stops after an auth failure instead of paging once per child', async () => {
    const logger = require('../src/logger');
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] }))
      .mockResolvedValue(apiError(403, { code: 'forbidden' }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa2', 'q_aaaaaaaaaa3'], 'guild-key'))
      .rejects.toMatchObject({ status: 403, failedCount: 3 });
    expect(globalThis.fetch).toHaveBeenCalledTimes(2);
    expect(logger.audit).toHaveBeenCalledTimes(1);
  });

  it('dedupes ids so duplicates neither repeat DELETEs nor inflate failedCount', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiOk(200, { resource_id: PUBLIC_KEY_RESOURCE_ID, crid: CRID_RESOURCE_ID, qurls: [] }))
      .mockResolvedValueOnce(apiOk(204))
      .mockResolvedValue(apiError(403, { code: 'forbidden' }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1', 'q_aaaaaaaaaa1', 'q_aaaaaaaaaa2'], 'guild-key'))
      .rejects.toMatchObject({ status: 403, failedCount: 1 });
    expect(globalThis.fetch).toHaveBeenCalledTimes(3);
  });

  it('refuses to DELETE under a malformed parent crid', async () => {
    globalThis.fetch = jest.fn().mockResolvedValueOnce(apiOk(200, {
      resource_id: PUBLIC_KEY_RESOURCE_ID, crid: 'at_not_a_crid', qurls: [],
    }));
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1'], 'guild-key'))
      .rejects.toThrow('Invalid resource ID format');
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('rejects a non-array token list before network work', async () => {
    globalThis.fetch = jest.fn();
    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, 'q_aaaaaaaaaa1', 'guild-key'))
      .rejects.toThrow('Invalid qURL revoke token list');
    expect(globalThis.fetch).not.toHaveBeenCalled();
  });

  it('refuses to revoke children whose parent is not the recorded source', async () => {
    globalThis.fetch = jest.fn().mockResolvedValueOnce(apiOk(200, {
      resource_id: 'other-resource', crid: 'other-crid', qurls: [],
    }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1'], 'guild-key'))
      .rejects.toMatchObject({ message: 'qURL revoke parent does not match the recorded source', failedCount: 1 });
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('fails closed when the caller cannot see the child (a watermarked child)', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(404, { code: 'not_found' }));

    await expect(qurl.revokeOrdinaryLinks(PUBLIC_KEY_RESOURCE_ID, ['q_aaaaaaaaaa1'], 'guild-key'))
      .rejects.toMatchObject({ message: 'qURL API GET /qurls/:qurlId failed (404)', failedCount: 1 });
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });
});

describe('qURL client — retry + audit behavior', () => {
  let qurl;
  beforeEach(() => {
    jest.resetModules();
    jest.mock('../src/config', () => ({
      QURL_API_KEY: 'test-api-key',
      QURL_ENDPOINT: 'https://api.test.local',
    }));
    jest.mock('../src/logger', () => ({
      info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(), audit: jest.fn(),
    }));
    qurl = require('../src/qurl');
  });
  afterEach(() => { globalThis.fetch = originalFetch; });

  it('retries on 503 and succeeds on the next attempt', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiError(503))
      .mockResolvedValueOnce(apiOk(200, { ok: true }));
    const r = await qurl.getResourceStatus(CRID_RESOURCE_ID);
    expect(r.ok).toBe(true);
    expect(globalThis.fetch).toHaveBeenCalledTimes(2);
  });

  it('does NOT retry on 401', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(401));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/401/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('emits dependency_auth_failure audit event on 401 (Justin #193 §5)', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    logger.audit.mockClear();
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(401));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/401/);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
      expect.objectContaining({
        dependency: 'qurl_service',
        status: 401,
        method: 'GET',
        path: '/qurls/:resourceId',
      }),
    );
    expect(JSON.stringify(logger.debug.mock.calls)).not.toContain(CRID_RESOURCE_ID);
  });

  it('emits dependency_auth_failure audit event on 403 (Justin #193 §5)', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    logger.audit.mockClear();
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(403));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/403/);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
      expect.objectContaining({ dependency: 'qurl_service', status: 403 }),
    );
  });

  it('does NOT emit dependency_auth_failure on retryable 503', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    logger.audit.mockClear();
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(503));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/503/);
    const authCalls = logger.audit.mock.calls.filter(
      ([event]) => event === AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
    );
    expect(authCalls).toHaveLength(0);
  });

  it('does NOT emit dependency_auth_failure on non-auth 4xx (400, 404, 409)', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    for (const status of [400, 404, 409]) {
      logger.audit.mockClear();
      globalThis.fetch = jest.fn().mockResolvedValue(apiError(status));
      await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(new RegExp(String(status)));
      const authCalls = logger.audit.mock.calls.filter(
        ([event]) => event === AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
      );
      expect(authCalls).toHaveLength(0);
    }
  });

  it('emits dependency_auth_failure EXACTLY ONCE on 401 (emit-once invariant)', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    logger.audit.mockClear();
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(401));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/401/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(1); // no retry on auth-class
    const authCalls = logger.audit.mock.calls.filter(
      ([event]) => event === AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
    );
    expect(authCalls).toHaveLength(1);
  });

  it('redacts the error body end-to-end — neither the log nor the thrown error carries it', async () => {
    const logger = require('../src/logger');
    logger.debug.mockClear();
    const SECRET = 'sensitive-body-marker-do-not-log';
    globalThis.fetch = jest.fn().mockResolvedValue(
      apiError(500, { code: 'server_error', detail: `internal failure near ${SECRET}` }),
    );

    const thrown = await qurl.getResourceStatus(CRID_RESOURCE_ID).then(
      () => { throw new Error('expected rejection'); },
      (e) => e,
    );
    expect(thrown.message).toMatch(/500/);
    expect(thrown.message).not.toContain(SECRET);

    const leaked = logger.debug.mock.calls.some((args) => JSON.stringify(args).includes(SECRET));
    expect(leaked).toBe(false);
    const loggedStatus = logger.debug.mock.calls.some(
      ([msg, meta]) => msg === 'qURL API error' && meta && meta.status === 500,
    );
    expect(loggedStatus).toBe(true);
  });

  it('gives up after 3 attempts on persistent 503', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(503));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/503/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(3);
  });

  it('retries on network error then succeeds', async () => {
    globalThis.fetch = jest.fn()
      .mockRejectedValueOnce(new Error('ECONNRESET'))
      .mockResolvedValueOnce(apiOk(200, { ok: true }));
    const r = await qurl.getResourceStatus(CRID_RESOURCE_ID);
    expect(r.ok).toBe(true);
    expect(globalThis.fetch).toHaveBeenCalledTimes(2);
  });

  it('throws after persistent network errors', async () => {
    globalThis.fetch = jest.fn().mockRejectedValue(new Error('ECONNRESET'));
    await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(/ECONNRESET/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(3);
  });

  it('retries on 429', async () => {
    globalThis.fetch = jest.fn()
      .mockResolvedValueOnce(apiError(429))
      .mockResolvedValueOnce(apiOk(200, {}));
    await qurl.getResourceStatus(CRID_RESOURCE_ID);
    expect(globalThis.fetch).toHaveBeenCalledTimes(2);
  });

  it('does NOT retry GET on 500 or 408 (SDK narrows the retry set)', async () => {
    for (const status of [500, 408]) {
      globalThis.fetch = jest.fn().mockResolvedValue(apiError(status));
      await expect(qurl.getResourceStatus(CRID_RESOURCE_ID)).rejects.toThrow(new RegExp(String(status)));
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
    }
  });

  it('does not replay DELETE on 503 because the mutation outcome is unknown', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(503));
    await expect(qurl.revokeResource(CRID_RESOURCE_ID)).rejects.toThrow(/503/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('redacts the resource ID from DELETE error logs and auth audit metadata', async () => {
    const logger = require('../src/logger');
    const { AUDIT_EVENTS } = require('../src/constants');
    const { resourceIdLogRef } = require('../src/utils/resource-id');
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(401));

    const thrown = await qurl.revokeResource(CRID_RESOURCE_ID).then(
      () => { throw new Error('expected rejection'); },
      error => error,
    );

    expect(thrown.message).not.toContain(CRID_RESOURCE_ID);
    expect(JSON.stringify(logger.debug.mock.calls)).not.toContain(CRID_RESOURCE_ID);
    expect(logger.debug).toHaveBeenCalledWith(
      'qURL API error',
      expect.objectContaining({ resource_ref: resourceIdLogRef(CRID_RESOURCE_ID) }),
    );
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
      expect.objectContaining({ method: 'DELETE', path: '/resources/:resourceId' }),
    );
    expect(logger.audit.mock.calls[0][1]).not.toHaveProperty('resource_ref');
  });
});

describe('qURL client — createOneTimeLink happy path', () => {
  let qurl;
  beforeEach(() => {
    jest.resetModules();
    jest.doMock('../src/config', () => ({
      QURL_API_KEY: 'test-api-key',
      QURL_ENDPOINT: 'https://api.test.local',
    }));
    jest.doMock('../src/logger', () => ({
      info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(), audit: jest.fn(),
    }));
    jest.doMock('dns', () => ({
      promises: { lookup: jest.fn().mockResolvedValue([{ address: '93.184.216.34', family: 4 }]) },
    }));
    qurl = require('../src/qurl');
  });
  afterEach(() => { globalThis.fetch = originalFetch; });

  it('creates a link for a public URL that passes DNS resolution', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(
      apiOk(200, { resource_id: 'r1', crid: CRID_RESOURCE_ID, qurl_link: 'https://q.link/abc' }),
    );
    const result = await qurl.createOneTimeLink('https://example.com/file', '1h', 'label');
    // The load-test ledger records this CRID; the SDK must pass it through.
    expect(result).toMatchObject({ resource_id: 'r1', crid: CRID_RESOURCE_ID });
  });

  it('does NOT retry the create POST on a transient 503 (mutating-retry policy)', async () => {
    globalThis.fetch = jest.fn().mockResolvedValue(apiError(503));
    await expect(qurl.createOneTimeLink('https://example.com/file', '1h', 'label'))
      .rejects.toThrow(/qURL API POST.*failed.*503/);
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
  });

  it('redacts uncoded SDK validation text that could echo the target URL', async () => {
    const logger = require('../src/logger');
    const { QURLClient } = require('@layervai/qurl');
    const targetUrl = 'https://example.com/file?secret=sensitive-target-marker';
    const createSpy = jest.spyOn(QURLClient.prototype, 'create')
      .mockRejectedValueOnce(new Error(`invalid target_url: ${targetUrl}`));

    try {
      const thrown = await qurl.createOneTimeLink(targetUrl, '1h', 'label')
        .catch(error => error);

      expect(thrown.message).toBe('qURL API POST /qurls failed (unknown_error)');
      expect(JSON.stringify([
        thrown.message,
        logger.debug.mock.calls,
        logger.audit.mock.calls,
      ])).not.toContain(targetUrl);
    } finally {
      createSpy.mockRestore();
    }
  });

  it('rejects when DNS lookup fails', async () => {
    jest.resetModules();
    jest.doMock('../src/config', () => ({ QURL_API_KEY: 'k', QURL_ENDPOINT: 'https://api.test.local' }));
    jest.doMock('../src/logger', () => ({ info: jest.fn(), warn: jest.fn(), error: jest.fn(), debug: jest.fn(), audit: jest.fn() }));
    jest.doMock('dns', () => ({
      promises: { lookup: jest.fn().mockRejectedValue(Object.assign(new Error('not found'), { code: 'ENOTFOUND' })) },
    }));
    const q = require('../src/qurl');
    await expect(q.createOneTimeLink('https://nowhere.example/file', '1h', 'label'))
      .rejects.toThrow(/resolved/);
  });
});
