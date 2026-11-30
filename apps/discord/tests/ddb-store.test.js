
const fs = require('fs');
const path = require('path');

jest.mock('../src/config', () => ({
}));

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

// Mock crypto wrapper: pass-through so tests can assert on plaintext
// that flows into the DDB Item. Real encryption + the encrypt
// fail-closed behavior are exercised by crypto.test.js. encrypt
// is a jest.fn so the no-KEK regression test below can override its
// implementation per-call without a shared mutable flag.
function mockCiphertext(value) {
  return `enc:v1:IV:TAG:${Buffer.from(value || '').toString('hex')}`;
}

const mockEncrypt = jest.fn(mockCiphertext);
jest.mock('../src/utils/crypto', () => ({
  encryptOrPlaintext: mockCiphertext,
  encrypt: mockEncrypt,
  decrypt: (v) => {
    if (!v || !v.startsWith('enc:v1:')) return v;
    const parts = v.split(':');
    return Buffer.from(parts[4], 'hex').toString();
  },
}));

const { mockClient } = require('aws-sdk-client-mock');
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

const ddbMock = mockClient(DynamoDBDocumentClient);

process.env.DDB_TABLE_PREFIX = 'test-prefix-';
process.env.AWS_REGION = 'us-east-2';

const store = require('../src/store/ddb-store');
const config = require('../src/config');
const logger = require('../src/logger');
const { AUDIT_EVENTS, SETUP_VIA } = require('../src/constants');

const DOOR_WARN = 'Unrecognized setup door; any admin-change audit for this write records via=unknown';

const DEFAULT_OWNER_EXPECTED_CONDITION = '#apiKey = :storedApiKey AND ' +
  '((:storedSecretPresent = :present AND #storedSecret = :storedSecret) OR ' +
  '(:storedSecretPresent = :absent AND attribute_not_exists(#storedSecret))) AND ' +
  '((:storedWebhookIdPresent = :present AND #storedWebhookId = :storedWebhookId) OR ' +
  '(:storedWebhookIdPresent = :absent AND attribute_not_exists(#storedWebhookId))) AND ' +
  '((:storedOwnerPresent = :present AND #storedOwner = :storedOwner) OR ' +
  '(:storedOwnerPresent = :absent AND attribute_not_exists(#storedOwner)))';

function defaultOwnerArgs(overrides = {}) {
  return {
    webhookOwnerId: 'usr_default',
    expectedDefaultWebhookSecret: 'whsec_default',
    expectedApiKey: 'lv_default_alias',
    ...overrides,
  };
}

beforeEach(() => {
  config.ENABLE_CREDENTIAL_LIFECYCLE = false;
  logger.audit.mockReset();
  logger.error.mockReset();
  logger.warn.mockReset();
  ddbMock.reset();
  mockEncrypt.mockReset();
  mockEncrypt.mockImplementation(mockCiphertext);
});

afterAll(async () => {
  await store.close();
});

describe('guild configs', () => {
  test('gateway installation observation cannot reactivate the same or older removed installation', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.noteGuildInstallation('g', '2026-10-01T00:00:00Z');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ConditionExpression).toContain('observed_installation_joined_at < :joined');
    expect(input.ConditionExpression).not.toContain('attribute_exists(qurl_api_key)');
    ddbMock.on(UpdateCommand).rejects({ name: 'ConditionalCheckFailedException' });
    await expect(store.noteGuildInstallation('g', '2026-10-01T00:00:00Z')).resolves.toBe(false);
  });

  test('a known removal blocks only its installation and creates a durable nonsecret job atomically', async () => {
    ddbMock.on(TransactWriteCommand).resolves({});
    const jobId = await store.enqueueGuildRemoval({ guildId: 'g', joinedAt: '2026-10-01T00:00:00Z', eventId: '0:123' });
    const input = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input;
    expect(input.TransactItems[0].Update.ConditionExpression).toContain('observed_installation_joined_at = :joined');
    expect(input.TransactItems[0].Update.ExpressionAttributeValues[':removed']).toBe(true);
    expect(input.TransactItems[1].Put.Item).toMatchObject({ job_id: jobId, reason: 'verify_removal',
      expected_installation_joined_at: '2026-10-01T00:00:00.000000000Z' });
    expect(input.TransactItems[1].Put.Item).not.toHaveProperty('qurl_api_key');
  });

  test('unknown or stale removal queues reconciliation without marking a fresh installation', async () => {
    ddbMock.on(TransactWriteCommand).rejects({ name: 'TransactionCanceledException',
      CancellationReasons: [{ Code: 'ConditionalCheckFailed' }, { Code: 'None' }] });
    ddbMock.on(PutCommand).resolves({});
    await store.enqueueGuildRemoval({ guildId: 'g', joinedAt: '2026-10-01T00:00:00Z' });
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);
    await store.enqueueGuildRemoval({ guildId: 'g' });
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(2);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('lost removal write reply requires a strong job readback before checkpointing', async () => {
    let job;
    ddbMock.on(TransactWriteCommand).callsFake(input => {
      job = input.TransactItems[1].Put.Item;
      throw new Error('reply lost');
    });
    ddbMock.on(GetCommand).callsFake(() => ({ Item: job }));
    await expect(store.enqueueGuildRemoval({ guildId: 'g', joinedAt: '2026-10-01T00:00:00Z' })).resolves.toBeDefined();
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });

  test.each(['owner', undefined])('unlinked webhook cleanup retains encrypted capability for owner %p without key revocation', async (webhookOwnerId) => {
    ddbMock.on(PutCommand).resolves({});
    const jobId = await store.enqueueGuildWebhookCleanup({
      guildId: 'g', apiKey: 'still-active-key', webhookId: 'wh', webhookOwnerId, webhookSecret: 'current-webhook-secret',
    });
    const input = ddbMock.commandCalls(PutCommand)[0].args[0].input;
    expect(input.TableName).toBe('test-prefix-credential-lifecycle');
    expect(input.Item).toMatchObject({ job_id: jobId, reason: 'unlinked_webhook',
      webhook_id: 'wh', webhook_owner_id: webhookOwnerId ?? null,
      qurl_key_kind: 'shared', revoke_key: false, cleanup_state: 'pending' });
    expect(input.Item.qurl_api_key).toBe(mockCiphertext('still-active-key'));
    expect(input.Item.webhook_secret).toBe(mockCiphertext('current-webhook-secret'));
    expect(input.Item).not.toHaveProperty('expires_at');
    expect(input.ConditionExpression).toBe('attribute_not_exists(pk)');
  });

  test('unlinked webhook jobs refuse a missing encryption key', async () => {
    mockEncrypt.mockImplementationOnce(() => { throw new Error('Encryption required'); });
    await expect(store.enqueueGuildWebhookCleanup({ guildId: 'g', apiKey: 'key', webhookId: 'wh' }))
      .rejects.toThrow('Encryption required');
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });

  test.each([
    { guildId: '', apiKey: 'key', webhookId: 'wh' },
    { guildId: 'g', apiKey: '', webhookId: 'wh' },
    { guildId: 'g', apiKey: 'key', webhookId: '' },
    { guildId: 'g', apiKey: 'key', webhookId: 'wh', webhookOwnerId: 123 },
    { guildId: 'g', apiKey: 'key', webhookId: 'wh', webhookSecret: 123 },
    { guildId: 'g', apiKey: 'key', webhookId: 'wh', webhookSecret: '' },
  ])('unlinked webhook jobs reject incomplete target %j', async (target) => {
    await expect(store.enqueueGuildWebhookCleanup(target)).rejects.toThrow();
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });

  test('setup history event names match the infra contract', () => {
    expect(AUDIT_EVENTS.QURL_SETUP_CONFIG_DELETED).toBe('qurl_setup_config_deleted');
    expect(AUDIT_EVENTS.QURL_SETUP_KEY_ROTATED).toBe('qurl_setup_key_rotated');
  });
  test.each(['admin', undefined])('raw deletion audits only the removed configuration metadata (%s)', async (configuredBy) => {
    ddbMock.on(DeleteCommand).resolves({ Attributes: {
      guild_id: 'g-1', configured_by: configuredBy, qurl_api_key: 'private-key-fixture',
      webhook_secret: 'private-webhook-fixture',
    } });
    await expect(store._removeGuildApiKeyRaw('g-1')).resolves.toBe(true);
    expect(ddbMock.commandCalls(DeleteCommand)[0].args[0].input.ReturnValues).toBe('ALL_OLD');
    expect(logger.audit).toHaveBeenCalledTimes(1);
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_CONFIG_DELETED, {
      guild_id: 'g-1', configured_by: configuredBy ?? null,
    });
    expect(JSON.stringify(logger.audit.mock.calls)).not.toContain('private-');
  });

  test('raw deletion of an absent row emits no audit', async () => {
    ddbMock.on(DeleteCommand).resolves({});
    await expect(store._removeGuildApiKeyRaw('g-1')).resolves.toBe(false);
    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('failed raw deletion emits no success audit', async () => {
    ddbMock.on(DeleteCommand).rejects(new Error('ddb down'));
    await expect(store._removeGuildApiKeyRaw('g-1')).rejects.toThrow('ddb down');
    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('audit failure does not turn a landed deletion into a failure', async () => {
    ddbMock.on(DeleteCommand).resolves({ Attributes: { configured_by: 'admin' } });
    logger.audit.mockImplementationOnce(() => { throw new Error('audit unavailable'); });
    await expect(store._removeGuildApiKeyRaw('g-1')).resolves.toBe(true);
  });

  test.each(['admin', 'new-admin'])('replacement records a non-paging history event for %s', async (configuredBy) => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: {
      configured_by: 'admin', qurl_api_key: 'private-old-key',
      configured_at: 'first-setup', updated_at: 'previous-write',
    } });
    await store.setGuildApiKey('g-1', 'private-new-key', configuredBy, SETUP_VIA.PASTE);
    expect(logger.audit).toHaveBeenCalledTimes(configuredBy === 'admin' ? 1 : 2);
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_KEY_ROTATED, {
      guild_id: 'g-1', configured_by: configuredBy, via: SETUP_VIA.PASTE,
      prior_configured_at: 'first-setup', prior_updated_at: 'previous-write',
    });
    expect(JSON.stringify(logger.audit.mock.calls)).not.toContain('private-');
  });

  test('first setup emits no key replacement history', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'new-key', 'admin', SETUP_VIA.PASTE);
    expect(logger.audit).not.toHaveBeenCalled();
  });

  test('a failed admin-change audit does not suppress replacement history', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'old-key' } });
    logger.audit.mockImplementationOnce(() => { throw new Error('audit unavailable'); });
    await expect(store.setGuildApiKey('g-1', 'new-key', 'new-admin', SETUP_VIA.PASTE)).resolves.toBeUndefined();
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_KEY_ROTATED, expect.objectContaining({ configured_by: 'new-admin' }));
  });

  test('setGuildApiKey: encrypts apiKey before write, preserves configured_at on re-key', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'plain-key', 'configurer');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ guild_id: 'g-1' });
    expect(input.ExpressionAttributeValues[':k']).toMatch(/^enc:v1:/);
    expect(input.ExpressionAttributeValues[':k']).not.toContain('plain-key');
    expect(input.ExpressionAttributeValues[':b']).toBe('configurer');
    expect(input.ExpressionAttributeValues[':u']).toBeDefined();
    expect(input.UpdateExpression).toMatch(/if_not_exists\(configured_at, :u\)/);
    expect(input.UpdateExpression).not.toMatch(/, configured_at = :u\b/);
    expect(input.UpdateExpression).not.toMatch(/^SET configured_at = :u\b/);
    expect(input.ReturnValues).toBe('UPDATED_OLD');
  });

  test('setGuildApiKey: audits when configured_by changes on an existing guild', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: {
      configured_by: 'old-admin',
      qurl_api_key: 'enc:v1:IV:TAG:deadbeef',
      updated_at: '2026-09-12T00:00:00Z',
      configured_at: '2026-09-10T00:00:00Z',
    } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', 'oauth', undefined, 'key-setup-123');
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED, {
      guild_id: 'g-1',
      old_admin_id: 'old-admin',
      new_admin_id: 'new-admin',
      prior_had_key: true,
      via: 'oauth',
      setup_session_id: 'key-setup-123',
      prior_configured_at: '2026-09-10T00:00:00Z',
      prior_updated_at: '2026-09-12T00:00:00Z',
    });
  });

  test.each([['paste', 'setup-modal-123'], ['oauth', 'key-setup-456'], ['paste', undefined], ['oauth', {}], ['paste', 123]])(
    'setGuildApiKey: carries only a string session ID for %s (%p)', async (via, sessionId) => {
      ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin' } });
      await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', via, undefined, sessionId);
      expect(logger.audit).toHaveBeenCalledTimes(1);
      const fields = logger.audit.mock.calls[0][1];
      expect(fields.setup_session_id).toBe(typeof sessionId === 'string' ? sessionId : null);
      expect(JSON.stringify(fields)).not.toContain('plain-key');
      const values = ddbMock.commandCalls(UpdateCommand)[0].args[0].input.ExpressionAttributeValues;
      expect(Object.keys(values).sort()).toEqual([':b', ':generation', ':k', ':keyId', ':keyKind', ':u']);
      if (typeof sessionId === 'string') expect(Object.values(values)).not.toContain(sessionId);
    },
  );

  test('setGuildApiKey: does not audit first setup or same-admin re-key', async () => {
    ddbMock.on(UpdateCommand)
      .resolvesOnce({})
      // UPDATED_OLD returns only the touched non-key attributes, never guild_id.
      .resolvesOnce({ Attributes: { configured_by: 'admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'admin', SETUP_VIA.OAUTH);
    await store.setGuildApiKey('g-1', 'plain-key-2', 'admin', SETUP_VIA.PASTE);
    expect(logger.audit.mock.calls.map(([event]) => event))
      .not.toContain(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED);
    expect(logger.warn).not.toHaveBeenCalledWith(DOOR_WARN, expect.anything());
  });

  test('setGuildApiKey: still writes when the unrecognized-door warning throws', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    logger.warn.mockImplementationOnce(() => { throw new TypeError('circular'); });
    await expect(store.setGuildApiKey('g-1', 'plain-key', 'admin', 'OAuth')).resolves.toBeUndefined();
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(1);
  });

  test('setGuildApiKey: marks an omitted setup door as unknown', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin');
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED,
      expect.objectContaining({ via: 'unknown' }));
    expect(logger.warn).toHaveBeenCalledWith(DOOR_WARN, { via: 'undefined', via_type: 'undefined', guildId: 'g-1' });
  });

  test('setGuildApiKey: collapses an unrecognized setup door to unknown', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', 'OAuth');
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED,
      expect.objectContaining({ via: SETUP_VIA.UNKNOWN }));
    expect(logger.warn).toHaveBeenCalledWith(DOOR_WARN, { via: 'OAuth', via_type: 'string', guildId: 'g-1' });
  });

  test('setGuildApiKey: never echoes a key-shaped misplaced door into the warning', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'plain-key', 'admin', 'lv_live_abcdefghijklmnopqrstuvwxyz0123456789');
    expect(logger.warn).toHaveBeenCalledWith(DOOR_WARN, { via: '[unrecognized]', via_type: 'string', guildId: 'g-1' });
    expect(JSON.stringify(logger.warn.mock.calls)).not.toContain('lv_live_');
  });

  test('setGuildApiKey: compares admin IDs as strings so numeric IDs do not page on re-key', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: '123', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 123, SETUP_VIA.PASTE);
    expect(logger.audit.mock.calls.map(([event]) => event))
      .not.toContain(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED);
  });

  test('setGuildApiKey: resolves when the audit observation itself throws', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await expect(store.setGuildApiKey('g-1', 'plain-key', Object.create(null), SETUP_VIA.OAUTH)).resolves.toBeUndefined();
    expect(logger.error).toHaveBeenCalledWith(
      'Failed to emit setup admin-change audit after a landed write',
      expect.objectContaining({ guildId: 'g-1' }),
    );
  });

  test('setGuildApiKey: reports an empty prior configured_by as null', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: '', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', SETUP_VIA.PASTE);
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED,
      expect.objectContaining({ old_admin_id: null, prior_had_key: true }));
  });

  test('setGuildApiKey: warns when a caller passes the UNKNOWN sentinel as a door', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'plain-key', 'admin', SETUP_VIA.UNKNOWN);
    expect(logger.warn).toHaveBeenCalledWith(DOOR_WARN, { via: 'unknown', via_type: 'string', guildId: 'g-1' });
  });

  test('setGuildApiKey: warns on an unrecognized door even without a rebind', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'plain-key', 'admin', 'OAuth');
    expect(logger.warn).toHaveBeenCalledWith(DOOR_WARN, { via: 'OAuth', via_type: 'string', guildId: 'g-1' });
    expect(logger.audit.mock.calls.map(([event]) => event))
      .not.toContain(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED);
  });

  test('setGuildApiKey: null-coalesces a missing new admin in the audit helper (unreachable against real DynamoDB)', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', undefined, SETUP_VIA.PASTE);
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED,
      expect.objectContaining({ old_admin_id: 'old-admin', new_admin_id: null }));
  });

  test('setGuildApiKey: does not audit a prior row with neither key nor admin', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { updated_at: '2026-09-10T00:00:00Z' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', SETUP_VIA.OAUTH);
    expect(logger.audit.mock.calls.map(([event]) => event))
      .not.toContain(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED);
  });

  test('setGuildApiKey: resolves even when the audit failure log also throws', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    logger.audit.mockImplementationOnce(() => { throw new Error('EPIPE'); });
    logger.error.mockImplementationOnce(() => { throw new Error('EPIPE'); });
    await expect(store.setGuildApiKey('g-1', 'plain-key', 'new-admin', SETUP_VIA.OAUTH)).resolves.toBeUndefined();
  });

  test('setGuildApiKey: audits a rebind of a configured row that lost configured_by', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', 'paste');
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED, {
      guild_id: 'g-1',
      old_admin_id: null,
      new_admin_id: 'new-admin',
      prior_had_key: true,
      via: 'paste',
      setup_session_id: null,
      prior_configured_at: null,
      prior_updated_at: null,
    });
  });

  test('setGuildApiKey: audits a keyless prior row that names a different admin', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin' } });
    await store.setGuildApiKey('g-1', 'plain-key', 'new-admin', SETUP_VIA.PASTE);
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED, {
      guild_id: 'g-1',
      old_admin_id: 'old-admin',
      new_admin_id: 'new-admin',
      prior_had_key: false,
      via: 'paste',
      setup_session_id: null,
      prior_configured_at: null,
      prior_updated_at: null,
    });
  });

  test('setGuildApiKey: resolves when the audit logger throws after the write lands', async () => {
    ddbMock.on(UpdateCommand).resolves({ Attributes: { configured_by: 'old-admin', qurl_api_key: 'enc:v1:IV:TAG:deadbeef' } });
    logger.audit.mockImplementationOnce(() => { throw new Error('EPIPE'); });
    await expect(store.setGuildApiKey('g-1', 'plain-key', 'new-admin', 'oauth')).resolves.toBeUndefined();
    expect(logger.error).toHaveBeenCalledWith(
      'Failed to emit setup admin-change audit after a landed write',
      { error: 'EPIPE', guildId: 'g-1' },
    );
  });

  test('setGuildApiKey: audit event string matches the infra CloudWatch filter', () => {
    expect(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED).toBe('qurl_setup_admin_changed');
  });

  test('setGuildApiKey: does not audit when the write rejects', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('ddb down'));
    await expect(store.setGuildApiKey('g-1', 'plain-key', 'new-admin')).rejects.toMatchObject({ code: 'GUILD_SETUP_UNCONFIRMED' });
    expect(logger.audit.mock.calls.map(([event]) => event))
      .not.toContain(AUDIT_EVENTS.QURL_SETUP_ADMIN_CHANGED);
  });

  test('getGuildApiKey: decrypts round-trip', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { guild_id: 'g-1', qurl_api_key: `enc:v1:IV:TAG:${Buffer.from('plain-key').toString('hex')}` },
    });
    const result = await store.getGuildApiKey('g-1');
    expect(result).toBe('plain-key');
  });

  test('getGuildConfig: strips qurl_api_key from returned object', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { guild_id: 'g-1', qurl_api_key: 'secret', configured_by: 'admin' },
    });
    const result = await store.getGuildConfig('g-1');
    expect(result).not.toHaveProperty('qurl_api_key');
    expect(result).toMatchObject({ guild_id: 'g-1', configured_by: 'admin' });
  });

  test('propagateGuildWebhookSubscription: counts an owner-only conversion race as skipped', async () => {
    // Scenario: between listCompleteGuildSubscriptionsByOwner returning the
    // sibling row and the UpdateCommand executing, another path converted the
    // sibling to an owner-only default mapping. DDB evaluates the full CAS
    // against that live state and rejects with CCFE, so the conversion survives.
    ddbMock.on(ScanCommand).resolves({ Items: [
      { guild_id: 'g_sibling', webhook_id: 'wh_x', webhook_owner_id: 'usr_o' },
    ] });
    const ccfe = new Error('ConditionalCheckFailedException');
    ccfe.name = 'ConditionalCheckFailedException';
    ddbMock.on(UpdateCommand).rejects(ccfe);
    const result = await store.propagateGuildWebhookSubscription('usr_o', {
      webhookId: 'wh_new', webhookSecret: 'sec_new',
    });
    expect(result).toEqual({ updated: 0, failed: 0, skipped: 1 });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ConditionExpression).toBe(
      'webhook_owner_id = :expectedOwner AND webhook_id = :expectedWebhookId',
    );
    expect(input.ExpressionAttributeValues).toMatchObject({
      ':expectedOwner': 'usr_o',
      ':expectedWebhookId': 'wh_x',
    });
  });

  test('propagateGuildWebhookSubscription: skips owner-only siblings before building the CAS', async () => {
    ddbMock.on(ScanCommand).resolves({ Items: [
      { guild_id: 'g_complete', webhook_id: 'wh_x', webhook_owner_id: 'usr_o' },
      { guild_id: 'g_owner_only', webhook_owner_id: 'usr_o' },
    ] });
    ddbMock.on(UpdateCommand).resolves({});
    const result = await store.propagateGuildWebhookSubscription('usr_o', {
      webhookId: 'wh_new', webhookSecret: 'sec_new',
    });
    expect(result).toEqual({ updated: 1, failed: 0, skipped: 0 });
    const inputs = ddbMock.commandCalls(UpdateCommand).map(call => call.args[0].input);
    expect(inputs).toHaveLength(1);
    expect(inputs[0].Key).toEqual({ guild_id: 'g_complete' });
    expect(inputs[0].ExpressionAttributeValues[':expectedWebhookId']).toBe('wh_x');
  });

  test('propagateGuildWebhookSubscription: non-CCFE errors are counted as failed', async () => {
    ddbMock.on(ScanCommand).resolves({ Items: [
      { guild_id: 'g_sibling', webhook_id: 'wh_x', webhook_owner_id: 'usr_o' },
    ] });
    ddbMock.on(UpdateCommand).rejects(new Error('ProvisionedThroughputExceededException'));
    const result = await store.propagateGuildWebhookSubscription('usr_o', {
      webhookId: 'wh_new', webhookSecret: 'sec_new',
    });
    expect(result).toEqual({ updated: 0, failed: 1, skipped: 0 });
  });

  test('setGuildWebhookSubscription: rejects with CCFE when qurl_api_key row does not exist (orphan guard)', async () => {
    const ccfe = new Error('ConditionalCheckFailedException');
    ccfe.name = 'ConditionalCheckFailedException';
    ddbMock.on(UpdateCommand).rejects(ccfe);
    await expect(store.setGuildWebhookSubscription('g_orphan', {
      webhookId: 'wh_x',
      webhookSecret: 'sec_x',
      webhookOwnerId: 'usr_y',
    })).rejects.toThrow(/ConditionalCheckFailedException/);
    const calls = ddbMock.commandCalls(UpdateCommand);
    expect(calls).toHaveLength(1);
    expect(calls[0].args[0].input.ConditionExpression)
      .toMatch(/attribute_exists\(qurl_api_key\)/);
  });

  test('setGuildDefaultWebhookOwner: records only the owner when a copied secret matches the default', async () => {
    const storedDefaultSecret = mockCiphertext('whsec_default');
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: mockCiphertext('lv_default_alias'),
        webhook_owner_id: 'usr_default',
        webhook_id: 'wh_default',
        webhook_secret: storedDefaultSecret,
      },
    });
    ddbMock.on(UpdateCommand).resolves({});

    await store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs());

    const getInput = ddbMock.commandCalls(GetCommand)[0].args[0].input;
    expect(getInput).toMatchObject({
      Key: { guild_id: 'g_default' },
      ConsistentRead: true,
    });
    const calls = ddbMock.commandCalls(UpdateCommand);
    expect(calls).toHaveLength(1);
    const input = calls[0].args[0].input;
    expect(input.Key).toEqual({ guild_id: 'g_default' });
    expect(input.ConditionExpression).toBe(
      DEFAULT_OWNER_EXPECTED_CONDITION,
    );
    expect(input.UpdateExpression).toBe(
      'REMOVE #storedWebhookId, #storedSecret SET #storedOwner = :woid, #updatedAt = :u',
    );
    expect(input.ExpressionAttributeValues).toMatchObject({
      ':woid': 'usr_default',
      ':u': expect.any(String),
      ':storedSecret': storedDefaultSecret,
      ':storedOwner': 'usr_default',
      ':storedApiKey': mockCiphertext('lv_default_alias'),
      ':storedWebhookId': 'wh_default',
    });
    expect(Object.values(input.ExpressionAttributeValues)).not.toContain('whsec_default');
  });

  test.each(Array.from({ length: 8 }, (_, mask) => [Boolean(mask & 1), Boolean(mask & 2), Boolean(mask & 4)]))(
    'default-owner CAS preserves snapshot presence: secret=%p id=%p owner=%p',
    async (secretPresent, idPresent, ownerPresent) => {
      const row = { guild_id: 'g_default', qurl_api_key: mockCiphertext('lv_default_alias') };
      if (secretPresent) row.webhook_secret = mockCiphertext('whsec_default');
      if (idPresent) row.webhook_id = 'wh_default';
      if (ownerPresent) row.webhook_owner_id = 'usr_default';
      ddbMock.on(GetCommand).resolves({ Item: row });
      ddbMock.on(UpdateCommand).resolves({});
      if (secretPresent && !ownerPresent) {
        await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
          .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_MISSING' });
        expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
        return;
      }
      await store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs());
      const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
      expect(input.ConditionExpression).toBe(DEFAULT_OWNER_EXPECTED_CONDITION);
      expect(input.ExpressionAttributeNames).toEqual({
        '#apiKey': 'qurl_api_key', '#updatedAt': 'updated_at',
        '#storedSecret': 'webhook_secret', '#storedWebhookId': 'webhook_id', '#storedOwner': 'webhook_owner_id',
      });
      expect(input.ExpressionAttributeValues).toMatchObject({
        ':present': true, ':absent': false,
        ':storedSecretPresent': secretPresent, ':storedWebhookIdPresent': idPresent, ':storedOwnerPresent': ownerPresent,
        ':storedSecret': secretPresent ? row.webhook_secret : null,
        ':storedWebhookId': idPresent ? row.webhook_id : null,
        ':storedOwner': ownerPresent ? row.webhook_owner_id : null,
      });
    },
  );

  test('setGuildDefaultWebhookOwner: leaves a mismatched legacy secret untouched', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: mockCiphertext('lv_default_alias'),
        webhook_owner_id: 'usr_default',
        webhook_id: 'wh_default',
        webhook_secret: mockCiphertext('whsec_active_rotation'),
      },
    });

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_SECRET_CONFLICT',
        message: expect.stringMatching(/does not match QURL_WEBHOOK_SECRET/),
      });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: records the owner on a first-link API-key row', async () => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand).resolves({
      Item: { guild_id: 'g_default', qurl_api_key: storedApiKey },
    });
    ddbMock.on(UpdateCommand).resolves({});

    await store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs());

    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ConditionExpression).toBe(
      DEFAULT_OWNER_EXPECTED_CONDITION,
    );
    expect(input.ExpressionAttributeValues).toMatchObject({
      ':storedApiKey': storedApiKey,
      ':woid': 'usr_default',
    });
  });

  test('setGuildDefaultWebhookOwner: rejects malformed ownerless secret state', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: mockCiphertext('lv_default_alias'),
        webhook_secret: mockCiphertext('whsec_default'),
      },
    });

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_MISSING',
        message: expect.stringMatching(/stored webhook secret has no owner/),
      });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: normalizes malformed same-owner secret errors', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: mockCiphertext('lv_default_alias'),
        webhook_owner_id: 'usr_default',
        webhook_secret: 'enc:v1:malformed',
      },
    });

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_SECRET_CONFLICT',
        message: expect.stringMatching(/could not be decrypted/),
      });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test.each([
    ['guildId', '', defaultOwnerArgs()],
    ['webhookOwnerId', 'g_default', defaultOwnerArgs({ webhookOwnerId: '' })],
    ['expectedDefaultWebhookSecret', 'g_default', defaultOwnerArgs({ expectedDefaultWebhookSecret: '' })],
    ['expectedApiKey', 'g_default', defaultOwnerArgs({ expectedApiKey: '' })],
  ])('setGuildDefaultWebhookOwner validates %s', async (_field, guildId, args) => {
    await expect(store.setGuildDefaultWebhookOwner(guildId, args))
      .rejects.toThrow(/required/);
    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: leaves a concurrently re-keyed guild untouched', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: mockCiphertext('lv_new_owner'),
      },
    });

    await expect(store.setGuildDefaultWebhookOwner(
      'g_default', defaultOwnerArgs({ expectedApiKey: 'lv_old_default_alias' }),
    )).rejects.toMatchObject({
      code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED',
      message: expect.stringMatching(/API key changed during owner resolution/),
    });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: codes a missing guild row as a key change', async () => {
    ddbMock.on(GetCommand).resolves({});

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: codes an undecryptable guild API key', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { guild_id: 'g_default', qurl_api_key: 'enc:v1:malformed' },
    });

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({
        code: 'DEFAULT_WEBHOOK_OWNER_KEY_INVALID',
        message: expect.stringMatching(/could not be decrypted/),
      });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: replaces superseded state from a different owner', async () => {
    const storedOtherSecret = 'enc:v1:malformed';
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand).resolves({
      Item: {
        guild_id: 'g_default',
        qurl_api_key: storedApiKey,
        webhook_owner_id: 'usr_other',
        webhook_id: 'wh_other',
        webhook_secret: storedOtherSecret,
      },
    });
    ddbMock.on(UpdateCommand).resolves({});

    await store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs());

    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ExpressionAttributeValues).toMatchObject({
      ':storedApiKey': storedApiKey,
      ':storedOwner': 'usr_other',
      ':storedSecret': storedOtherSecret,
      ':woid': 'usr_default',
    });
  });

  test('setGuildDefaultWebhookOwner: retries only the ciphertext after same-key re-encryption', async () => {
    const first = mockCiphertext('lv_default_alias');
    const latest = first.replace(':IV:', ':OTHER_IV:');
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: first } })
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: latest } });
    ddbMock.on(UpdateCommand)
      .rejectsOnce(Object.assign(new Error('raced'), { name: 'ConditionalCheckFailedException' }))
      .resolvesOnce({});
    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .resolves.toBeUndefined();
    const updates = ddbMock.commandCalls(UpdateCommand).map(call => call.args[0].input);
    expect(updates).toHaveLength(2);
    expect(updates[1]).toEqual({
      ...updates[0],
      ExpressionAttributeValues: { ...updates[0].ExpressionAttributeValues, ':storedApiKey': latest },
    });
  });

  test('setGuildDefaultWebhookOwner: maps a second concurrent mutation on retry to KEY_CHANGED', async () => {
    const first = mockCiphertext('lv_default_alias');
    const latest = first.replace(':IV:', ':OTHER_IV:');
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: first } })
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: latest } });
    const ccfe = Object.assign(new Error('raced'), { name: 'ConditionalCheckFailedException' });
    ddbMock.on(UpdateCommand).rejects(ccfe);
    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(2);
  });

  test('setGuildDefaultWebhookOwner: accepts a concurrent identical conversion', async () => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand)
      .resolvesOnce({
        Item: {
          guild_id: 'g_default',
          qurl_api_key: storedApiKey,
          webhook_owner_id: 'usr_default',
          webhook_id: 'wh_default',
          webhook_secret: mockCiphertext('whsec_default'),
        },
      })
      .resolvesOnce({
        Item: {
          guild_id: 'g_default',
          qurl_api_key: storedApiKey,
          webhook_owner_id: 'usr_default',
        },
      });
    const ccfe = Object.assign(new Error('raced'), { name: 'ConditionalCheckFailedException' });
    ddbMock.on(UpdateCommand).rejects(ccfe);

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .resolves.toBeUndefined();
    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(2);
  });

  test.each([
    ['owner changed', { webhook_owner_id: 'usr_new_owner' }],
    ['webhook ID remains', { webhook_owner_id: 'usr_default', webhook_id: 'wh_leftover' }],
    ['webhook secret remains', {
      webhook_owner_id: 'usr_default',
      webhook_secret: mockCiphertext('whsec_leftover'),
    }],
    ['an empty webhook attribute remains', { webhook_owner_id: 'usr_default', webhook_id: '' }],
  ])('setGuildDefaultWebhookOwner: rejects a CAS race when %s', async (_case, latestState) => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand)
      .resolvesOnce({
        Item: { guild_id: 'g_default', qurl_api_key: storedApiKey },
      })
      .resolvesOnce({
        Item: {
          guild_id: 'g_default',
          qurl_api_key: storedApiKey,
          ...latestState,
        },
      });
    const ccfe = Object.assign(new Error('raced'), { name: 'ConditionalCheckFailedException' });
    ddbMock.on(UpdateCommand).rejects(ccfe);

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED' });
    const secondGet = ddbMock.commandCalls(GetCommand)[1].args[0].input;
    expect(secondGet.ConsistentRead).toBe(true);
  });

  test('setGuildDefaultWebhookOwner: codes a missing row as KEY_CHANGED', async () => {
    ddbMock.on(GetCommand).resolves({});
    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('setGuildDefaultWebhookOwner: codes a concurrent re-key after the first read', async () => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: storedApiKey } })
      .resolvesOnce({
        Item: {
          guild_id: 'g_default',
          qurl_api_key: mockCiphertext('lv_new_owner'),
          webhook_owner_id: 'usr_default',
        },
      });
    ddbMock.on(UpdateCommand).rejects(Object.assign(new Error('raced'), {
      name: 'ConditionalCheckFailedException',
    }));

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_CHANGED' });
  });

  test('setGuildDefaultWebhookOwner: codes malformed key state from the CAS re-read', async () => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { guild_id: 'g_default', qurl_api_key: storedApiKey } })
      .resolvesOnce({
        Item: {
          guild_id: 'g_default',
          qurl_api_key: 'enc:v1:malformed',
          webhook_owner_id: 'usr_default',
        },
      });
    ddbMock.on(UpdateCommand).rejects(Object.assign(new Error('raced'), {
      name: 'ConditionalCheckFailedException',
    }));

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toMatchObject({ code: 'DEFAULT_WEBHOOK_OWNER_KEY_INVALID' });
  });

  test('setGuildDefaultWebhookOwner: passes through non-conditional update failures', async () => {
    const storedApiKey = mockCiphertext('lv_default_alias');
    ddbMock.on(GetCommand).resolves({
      Item: { guild_id: 'g_default', qurl_api_key: storedApiKey },
    });
    const throttled = new Error('DDB throttled');
    ddbMock.on(UpdateCommand).rejects(throttled);

    await expect(store.setGuildDefaultWebhookOwner('g_default', defaultOwnerArgs()))
      .rejects.toBe(throttled);
    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(1);
  });

  test('subscription readers exclude owner-only default mappings', async () => {
    const ownerOnly = {
      guild_id: 'g_default',
      qurl_api_key: mockCiphertext('lv_default_alias'),
      webhook_owner_id: 'usr_default',
    };
    const complete = {
      guild_id: 'g_complete',
      webhook_id: 'wh_complete',
      webhook_secret: mockCiphertext('whsec_complete'),
      webhook_owner_id: 'usr_default',
      updated_at: '2026-09-04T00:00:00.000Z',
    };
    ddbMock.on(ScanCommand).resolves({ Items: [ownerOnly, complete] });

    await expect(store.scanGuildSubscriptions()).resolves.toEqual([{
      guildId: 'g_complete',
      webhookId: 'wh_complete',
      webhookSecret: 'whsec_complete',
      webhookOwnerId: 'usr_default',
      updatedAt: '2026-09-04T00:00:00.000Z',
    }]);
    await expect(store.listCompleteGuildSubscriptionsByOwner('usr_default')).resolves.toEqual([{
      guildId: 'g_complete', webhookId: 'wh_complete',
    }]);
  });

  test('propagateGuildWebhookSubscription: excludes the just-written primary guild', async () => {
    ddbMock.on(ScanCommand).resolves({ Items: [
      { guild_id: 'g_primary', webhook_id: 'wh_p', webhook_owner_id: 'usr_admin' },
    ] });
    const result = await store.propagateGuildWebhookSubscription('usr_admin', {
      webhookId: 'wh_p', webhookSecret: 'sec_p', excludeGuildId: 'g_primary',
    });
    expect(result).toEqual({ updated: 0, failed: 0, skipped: 0 });
    // Short-circuit: no UpdateCommand fired for an "only excluded"
    // result set.
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

test('setGuildApiKey: refuses the write if encryption is unavailable', async () => {
    mockEncrypt.mockImplementationOnce(() => {
      throw new Error('KEY_ENCRYPTION_KEY is required');
    });
    await expect(store.setGuildApiKey('g-1', 'plain-key', 'admin', SETUP_VIA.PASTE))
      .rejects.toThrow('KEY_ENCRYPTION_KEY is required');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

test('setGuildApiKey: unbound first setup encrypts the key and preserves the timestamp expression', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g-1', 'plain-key', 'configurer');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ guild_id: 'g-1' });
    expect(input.ConditionExpression).toBe('attribute_not_exists(qurl_api_key) AND attribute_not_exists(qurl_owner_id)');
    expect(input.ExpressionAttributeValues[':k']).toMatch(/^enc:v1:/);
    expect(input.ExpressionAttributeValues[':k']).not.toContain('plain-key');
    expect(input.ExpressionAttributeValues[':b']).toBe('configurer');
    expect(input.ExpressionAttributeValues[':u']).toBeDefined();
    expect(input.UpdateExpression).toMatch(/if_not_exists\(configured_at, :u\)/);
    expect(input.UpdateExpression).not.toMatch(/, configured_at = :u\b/);
    expect(input.UpdateExpression).not.toMatch(/^SET configured_at = :u\b/);
    expect(input.ReturnValues).toBe('UPDATED_OLD');
  });

  test('a new installation can conditionally replace its former billing owner', async () => {
    const oldJoin = '2026-10-01T00:00:00.000000000Z';
    const newJoin = '2026-10-02T00:00:00.000000000Z';
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('old-key'),
      qurl_owner_id: 'old-owner', qurl_installation_joined_at: oldJoin } });
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.setGuildApiKey('g', 'new-key', 'new-admin', 'oauth', {
      ownerId: 'new-owner', expectedApiKey: 'old-key', keyId: 'new-id', keyKind: 'dedicated',
      installationJoinedAt: newJoin, previousInstallationJoinedAt: oldJoin,
    });
    const items = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input.TransactItems;
    expect(items[0].Update.ConditionExpression).toContain('qurl_installation_joined_at = :previousInstallation');
    expect(items[0].Update.ExpressionAttributeValues).toMatchObject({
      ':previousOwner': 'old-owner', ':owner': 'new-owner', ':installation': newJoin,
    });
    expect(items[1].Put.Item.qurl_owner_id).toBe('old-owner');
  });

  test('enabled lifecycle refuses setup without a verified installation', async () => {
    config.ENABLE_CREDENTIAL_LIFECYCLE = true;
    await expect(store.setGuildApiKey('g', 'key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: null,
    })).rejects.toThrow('Verified current installation');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test.each([
    undefined,
    { qurl_api_key: mockCiphertext('key') },
    { qurl_api_key: mockCiphertext('key'), qurl_installation_joined_at: 'A', observed_installation_joined_at: 'B' },
    { qurl_api_key: mockCiphertext('key'), qurl_installation_joined_at: 'A', observed_installation_joined_at: 'A', qurl_installation_removed: true },
  ])('inactive or unknown installation cannot return a key or allow global fallback %j', async (row) => {
    config.ENABLE_CREDENTIAL_LIFECYCLE = true;
    ddbMock.on(GetCommand).resolves({ Item: row });
    await expect(store.getGuildApiKey('g')).rejects.toMatchObject({ code: 'GUILD_SETUP_REQUIRED' });
  });

  test('the active current installation returns its key', async () => {
    config.ENABLE_CREDENTIAL_LIFECYCLE = true;
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('key'),
      qurl_installation_joined_at: '2026-10-01T00:00:00.000000000Z',
      observed_installation_joined_at: '2026-10-01T00:00:00.000000000Z' } });
    await expect(store.getGuildApiKey('g')).resolves.toBe('key');
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });

  test('transaction conflicts retry the exact same key replacement request', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('old-key') } });
    const requests = [];
    ddbMock.on(TransactWriteCommand).callsFake(input => {
      requests.push(JSON.stringify(input));
      if (requests.length === 1) throw Object.assign(new Error('conflict'), {
        name: 'TransactionCanceledException', CancellationReasons: [{ Code: 'TransactionConflict' }],
      });
      return {};
    });
    await store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', { ownerId: 'owner', expectedApiKey: 'old-key' });
    expect(requests).toHaveLength(2);
    expect(requests[0]).toBe(requests[1]);
    expect(JSON.parse(requests[0]).ClientRequestToken).toEqual(expect.any(String));
  });

test('a changed key snapshot fails before the update', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('changed-key') } });
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'auth0|owner', expectedApiKey: 'saved-key',
    })).rejects.toMatchObject({ code: 'GUILD_SETUP_CHANGED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('owner-bound key writes compare the exact saved ciphertext', async () => {
    const ciphertext = mockCiphertext('saved-key');
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: ciphertext } });
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'auth0|owner', expectedApiKey: 'saved-key',
    });
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
    const transaction = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input;
    const input = transaction.TransactItems[0].Update;
    const job = transaction.TransactItems[1].Put.Item;
    expect(job.qurl_api_key).toBe(ciphertext);
    expect(job.qurl_key_kind).toBe('unknown');
    expect(job.cleanup_state).toBe('pending');
    expect(job).not.toHaveProperty('expires_at');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(input.ConditionExpression).toContain('qurl_owner_id = :owner');
    expect(input.ConditionExpression).toContain('qurl_api_key = :prior');
    expect(input.ExpressionAttributeValues[':prior']).toBe(ciphertext);
    expect(input.ExpressionAttributeValues[':owner']).toBe('auth0|owner');
  });

  test('replacement preserves encrypted webhook facts and minted key provenance atomically', async () => {
    const prior = { qurl_api_key: mockCiphertext('old-key'), qurl_key_id: 'old-id',
      qurl_key_kind: 'dedicated', qurl_owner_id: 'owner', qurl_generation: 'prior-generation',
      webhook_id: 'wh-old', webhook_owner_id: 'owner', webhook_secret: mockCiphertext('old-secret') };
    ddbMock.on(GetCommand).resolves({ Item: prior });
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key', keyId: 'new-id', keyKind: 'dedicated',
    });
    const { TransactItems } = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input;
    expect(TransactItems[1].Put.Item).toMatchObject(prior);
    expect(TransactItems[1].Put.Item.qurl_api_key).not.toContain('old-key');
    expect(TransactItems[0].Update.ExpressionAttributeValues).toMatchObject({
      ':keyId': 'new-id', ':keyKind': 'dedicated', ':prior_webhook_secret': prior.webhook_secret,
    });
    expect(TransactItems[0].Update.ConditionExpression).toContain('webhook_secret = :prior_webhook_secret');
  });

  test('job-write failure cannot fall back to overwriting the saved key', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('old-key') } });
    ddbMock.on(TransactWriteCommand).rejects(new Error('storage unavailable'));
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key',
    })).rejects.toMatchObject({ code: 'GUILD_SETUP_UNCONFIRMED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('concurrent relink cancellation asks setup to start again', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('old-key') } });
    ddbMock.on(TransactWriteCommand).rejects({ name: 'TransactionCanceledException',
      CancellationReasons: [{ Code: 'ConditionalCheckFailed' }, { Code: 'None' }] });
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key',
    })).rejects.toMatchObject({ code: 'GUILD_SETUP_CHANGED' });
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test.each([
    { keyKind: 'dedicated' }, { keyKind: 'dedicated', keyId: 'bad id' },
    { keyKind: 'unexpected' },
  ])('rejects untrusted dedicated-key metadata %j', async (metadata) => {
    ddbMock.on(GetCommand).resolves({});
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: null, ...metadata,
    })).rejects.toThrow();
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('pasting the same dedicated key retains its mint provenance without a cleanup job', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('same-key'),
      qurl_key_id: 'minted-id', qurl_key_kind: 'dedicated', qurl_owner_id: 'owner' } });
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('g', 'same-key', 'admin', 'paste', {
      ownerId: 'owner', expectedApiKey: 'same-key',
    });
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)[0].args[0].input.ExpressionAttributeValues)
      .toMatchObject({ ':keyId': 'minted-id', ':keyKind': 'dedicated' });
  });

  test('a lost transaction reply is accepted only after reading back its exact generation', async () => {
    let written;
    ddbMock.on(GetCommand).callsFake(() => ({ Item: written
      ? { qurl_api_key: written[':k'], qurl_generation: written[':generation'] }
      : { qurl_api_key: mockCiphertext('old-key') } }));
    ddbMock.on(TransactWriteCommand).callsFake(input => {
      written = input.TransactItems[0].Update.ExpressionAttributeValues;
      throw new Error('reply lost after commit');
    });
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key',
    })).resolves.toBeUndefined();
    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(2);
    expect(ddbMock.commandCalls(GetCommand)[1].args[0].input.ConsistentRead).toBe(true);
  });

  test.each(['generation', 'ciphertext'])('a different saved %s cannot confirm a lost write reply', async (mismatch) => {
    let written;
    ddbMock.on(GetCommand).callsFake(() => ({ Item: written
      ? { qurl_api_key: mismatch === 'ciphertext' ? mockCiphertext('other-key') : written[':k'],
        qurl_generation: mismatch === 'generation' ? 'other-generation' : written[':generation'] }
      : { qurl_api_key: mockCiphertext('old-key') } }));
    ddbMock.on(TransactWriteCommand).callsFake(input => {
      written = input.TransactItems[0].Update.ExpressionAttributeValues;
      throw new Error('reply lost');
    });
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key',
    })).rejects.toMatchObject({ code: 'GUILD_SETUP_UNCONFIRMED' });
  });

  test('missing encryption cannot persist a new credential or cleanup job', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { qurl_api_key: mockCiphertext('old-key') } });
    mockEncrypt.mockImplementationOnce(() => { throw new Error('Encryption key is missing'); });
    await expect(store.setGuildApiKey('g', 'new-key', 'admin', 'oauth', {
      ownerId: 'owner', expectedApiKey: 'old-key',
    })).rejects.toThrow('Encryption key is missing');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

test('default owner cannot be changed by a stale replica', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setDefaultGuildOwner('owner-a');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ guild_id: '__default_owner__' });
    expect(input.ConditionExpression).toBe('attribute_not_exists(qurl_owner_id) OR qurl_owner_id = :owner');
    ddbMock.on(UpdateCommand).rejects(new Error('ConditionalCheckFailedException'));
    await expect(store.setDefaultGuildOwner('owner-b')).rejects.toThrow('ConditionalCheckFailedException');
  });

test('saves verified owner atomically and fences unbound writers', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.setGuildApiKey('guild-a', 'key-a', 'admin', SETUP_VIA.PASTE, { ownerId: 'owner-a', expectedApiKey: null });
    let input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toContain('qurl_owner_id = :owner');
    expect(input.ExpressionAttributeValues[':owner']).toBe('owner-a');
    await store.setGuildApiKey('guild-a', 'key-b', 'admin', SETUP_VIA.PASTE);
    input = ddbMock.commandCalls(UpdateCommand)[1].args[0].input;
    expect(input.ConditionExpression).toBe('attribute_not_exists(qurl_api_key) AND attribute_not_exists(qurl_owner_id)');
    expect(input.UpdateExpression).not.toContain('REMOVE qurl_owner_id');
  });

test('guild key setup cannot overwrite the default owner marker', async () => {
    await expect(store.setGuildApiKey('__default_owner__', 'key', 'admin', SETUP_VIA.PASTE, 'owner'))
      .rejects.toThrow('Reserved');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });
});

describe('qurl sends', () => {
  test('recordQURLSend: PutItem with all required fields + default dm_status=pending', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.recordQURLSend({
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'rcpt',
      resourceId: 'r1', resourceType: 'file', qurlLink: 'https://…',
      expiresIn: '24h', channelId: 'ch1', targetType: 'user',
    });
    const item = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
    expect(item.dm_status).toBe('pending');
    expect(item.send_id).toBe('s1');
    expect(item.recipient_discord_id).toBe('rcpt');
    expect(item.sender_discord_id).toBe('sender');
  });

  test('recordQURLSend: writes qurl_id when provided (GSI hash key for qurl.expired lookup)', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.recordQURLSend({
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'rcpt',
      resourceId: 'r1', resourceType: 'file', qurlLink: 'https://…',
      qurlId: 'q_aaaaaaaaaa1',
      expiresIn: '24h', channelId: 'ch1', targetType: 'user',
    });
    const item = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
    expect(item.qurl_id).toBe('q_aaaaaaaaaa1');
  });

  test('recordQURLSend: omits qurl_id when empty/missing (sparse GSI — keep row off the index)', async () => {
    ddbMock.on(PutCommand).resolves({});
    for (const bad of [undefined, '', null]) {
      ddbMock.reset();
      ddbMock.on(PutCommand).resolves({});
      await store.recordQURLSend({
        sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'rcpt',
        resourceId: 'r1', resourceType: 'file', qurlLink: 'https://…',
        qurlId: bad,
        expiresIn: '24h', channelId: 'ch1', targetType: 'user',
      });
      const item = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
      expect('qurl_id' in item).toBe(false);
    }
  });

  test('recordQURLSend: writes guild_id when provided, omits when empty/missing (#1101)', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.recordQURLSend({
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'rcpt',
      resourceId: 'r1', resourceType: 'file', qurlLink: 'https://…',
      guildId: 'guild-77',
      expiresIn: '24h', channelId: 'ch1', targetType: 'user',
    });
    expect(ddbMock.commandCalls(PutCommand)[0].args[0].input.Item.guild_id).toBe('guild-77');

    for (const bad of [undefined, '', null]) {
      ddbMock.reset();
      ddbMock.on(PutCommand).resolves({});
      // eslint-disable-next-line no-await-in-loop
      await store.recordQURLSend({
        sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'rcpt',
        resourceId: 'r1', resourceType: 'file', qurlLink: 'https://…',
        guildId: bad,
        expiresIn: '24h', channelId: 'ch1', targetType: 'user',
      });
      expect('guild_id' in ddbMock.commandCalls(PutCommand)[0].args[0].input.Item).toBe(false);
    }
  });

  test('recordQURLSendBatch: writes qurl_id per row when provided, sparsely', async () => {
    ddbMock.on(BatchWriteCommand).resolves({});
    await store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
        resourceId: 'res', resourceType: 'file', qurlLink: 'https://…',
        qurlId: 'q_aaaaaaaaaa1',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r2',
        resourceId: 'res', resourceType: 'file', qurlLink: 'https://…',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ]);
    const calls = ddbMock.commandCalls(BatchWriteCommand);
    expect(calls).toHaveLength(1);
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
    const writes = calls[0].args[0].input.RequestItems['test-prefix-qurl-sends']
      .map(item => item.PutRequest.Item);
    expect(writes[0].qurl_id).toBe('q_aaaaaaaaaa1');
    expect('qurl_id' in writes[1]).toBe(false);
  });

  test('recordQURLSendBatch: writes guild_id per row when provided, sparsely (#1101 attribution)', async () => {
    ddbMock.on(BatchWriteCommand).resolves({});
    await store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
        resourceId: 'res', resourceType: 'file', qurlLink: 'https://…',
        qurlId: 'q_aaaaaaaaaa1', guildId: 'guild-77',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r2',
        resourceId: 'res', resourceType: 'file', qurlLink: 'https://…',
        qurlId: 'q_aaaaaaaaaa2',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r3',
        resourceId: 'res', resourceType: 'file', qurlLink: 'https://…',
        qurlId: 'q_aaaaaaaaaa3', guildId: '',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ]);
    const calls = ddbMock.commandCalls(BatchWriteCommand);
    expect(calls).toHaveLength(1);
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
    const writes = calls[0].args[0].input.RequestItems['test-prefix-qurl-sends']
      .map(item => item.PutRequest.Item);
    expect(writes[0].guild_id).toBe('guild-77');
    expect('guild_id' in writes[1]).toBe(false);
    expect('guild_id' in writes[2]).toBe(false);
  });

  test('recordQURLSendBatch: reserves recipient capacity in the same transaction as new rows', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender', recipient_count: 48 } });
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r2', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 });
    const items = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input.TransactItems;
    expect(items).toHaveLength(3);
    expect(items.slice(1).map(item => item.Put.ConditionExpression)).toEqual([
      'attribute_not_exists(recipient_discord_id)', 'attribute_not_exists(recipient_discord_id)',
    ]);
    expect(items[0].Update).toEqual(expect.objectContaining({
      TableName: 'test-prefix-qurl-send-configs', Key: { send_id: 's1' },
      UpdateExpression: 'ADD recipient_count :adding',
      ConditionExpression: 'sender_discord_id = :sender AND attribute_not_exists(revoking_at) AND attribute_not_exists(revoked_at) AND recipient_count <= :remaining',
      ExpressionAttributeValues: { ':sender': 'sender', ':adding': 2, ':remaining': 48 },
    }));
  });

  test('recordQURLSendBatch: refuses an existing recipient without retrying the reservation', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender', recipient_count: 1 } });
    ddbMock.on(TransactWriteCommand).rejects(Object.assign(new Error('cancelled'), {
      name: 'TransactionCanceledException', CancellationReasons: [{ Code: 'None' }, { Code: 'ConditionalCheckFailed' }],
    }));
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 })).rejects.toMatchObject({ code: 'SEND_RECIPIENT_EXISTS' });
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(1);
  });

  test('recordQURLSendBatch: reports capacity instead of revocation when another collector fills the send', async () => {
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { sender_discord_id: 'sender', recipient_count: 49 } })
      .resolves({ Item: { sender_discord_id: 'sender', recipient_count: 50 } });
    ddbMock.on(TransactWriteCommand).rejects(Object.assign(new Error('cancelled'), {
      name: 'TransactionCanceledException', CancellationReasons: [{ Code: 'ConditionalCheckFailed' }, { Code: 'None' }],
    }));
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 })).rejects.toMatchObject({
      code: 'SEND_RECIPIENT_LIMIT', remaining: 0,
    });
  });

  test('recordQURLSendBatch: counts legacy rows strongly before initializing their capacity once', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender' } });
    ddbMock.on(QueryCommand)
      .resolvesOnce({ Count: 46, LastEvaluatedKey: { send_id: 's1', recipient_discord_id: 'page-2' } })
      .resolves({ Count: 2, LastEvaluatedKey: {} });
    ddbMock.on(UpdateCommand).resolves({});
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 });
    expect(ddbMock.commandCalls(QueryCommand)[0].args[0].input).toEqual(expect.objectContaining({
      TableName: 'test-prefix-qurl-sends', Select: 'COUNT', ConsistentRead: true,
      KeyConditionExpression: 'send_id = :sid', ExpressionAttributeValues: { ':sid': 's1' },
    }));
    expect(ddbMock.commandCalls(UpdateCommand)[0].args[0].input).toEqual(expect.objectContaining({
      ConditionExpression: expect.stringContaining('attribute_not_exists(recipient_count)'),
      ExpressionAttributeValues: expect.objectContaining({ ':count': 48 }),
    }));
    expect(ddbMock.commandCalls(QueryCommand)[1].args[0].input.ExclusiveStartKey).toEqual({ send_id: 's1', recipient_discord_id: 'page-2' });
  });

  test.each([-1, 1.5, '48', null])('recordQURLSendBatch: refuses malformed stored recipient capacity %s', async (count) => {
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender', recipient_count: count } });
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 })).rejects.toThrow('capacity is invalid');
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test.each([[0, true], ['50', true], [1.5, true], [50, false]])('recordQURLSendBatch: validates capacity %s and guarded mode %s before DDB', async (limit, guarded) => {
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: guarded, maxRecipients: limit })).rejects.toThrow('maxRecipients requires');
    expect(ddbMock.calls()).toHaveLength(0);
  });

  test('recordQURLSendBatch: a legacy initializer cannot overwrite another writer count', async () => {
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { sender_discord_id: 'sender' } })
      .resolves({ Item: { sender_discord_id: 'sender', recipient_count: 50 } });
    ddbMock.on(QueryCommand).resolves({ Count: 48 });
    ddbMock.on(UpdateCommand).rejects(Object.assign(new Error('race'), { name: 'ConditionalCheckFailedException' }));
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 })).rejects.toMatchObject({ code: 'SEND_RECIPIENT_LIMIT', remaining: 0 });
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('recordQURLSendBatch: stops a legacy count at its page budget without initializing from a partial count', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender' } });
    ddbMock.on(QueryCommand).resolves({ Count: 0, LastEvaluatedKey: { send_id: 's1', recipient_discord_id: 'next' } });
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1', resourceId: 'res', resourceType: 'file', expiresIn: '24h' },
    ], { requireSendConfigUnrevoked: true, maxRecipients: 50 })).rejects.toThrow('read budget');
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(100);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('recordQURLSendBatch: allows guarded writes at the 100-action limit', async () => {
    ddbMock.on(TransactWriteCommand).resolves({});
    const sends = Array.from({ length: 99 }, (_, i) => ({
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: `r${i}`,
      resourceId: 'r', resourceType: 'file', qurlLink: '…',
      expiresIn: '24h', channelId: 'ch', targetType: 'user',
    }));
    await store.recordQURLSendBatch(sends, { requireSendConfigUnrevoked: true });
    const calls = ddbMock.commandCalls(TransactWriteCommand);
    expect(calls).toHaveLength(1); // 99 puts + 1 guard
    expect(calls[0].args[0].input.TransactItems).toHaveLength(100);
  });

  test('recordQURLSendBatch: rejects guarded writes that would need multiple transactions', async () => {
    ddbMock.on(TransactWriteCommand).resolves({});
    const sends = Array.from({ length: 51 }, (_, i) => ({
      sendId: `s${i}`, senderDiscordId: 'sender', recipientDiscordId: `r${i}`,
      resourceId: 'r', resourceType: 'file', qurlLink: '...',
      expiresIn: '24h', channelId: 'ch', targetType: 'user',
    }));

    await expect(store.recordQURLSendBatch(sends, { requireSendConfigUnrevoked: true }))
      .rejects.toThrow('guarded batch exceeds TransactWriteItems action limit (102 > 100)');

    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('recordQURLSendBatch: gates recipient puts on an unrevoked send config', async () => {
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
        resourceId: 'r', resourceType: 'file', qurlLink: '…',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ], { requireSendConfigUnrevoked: true });
    const items = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input.TransactItems;
    expect(items[0].ConditionCheck).toEqual({
      TableName: 'test-prefix-qurl-send-configs',
      Key: { send_id: 's1' },
      ConditionExpression: 'sender_discord_id = :sender AND attribute_not_exists(revoking_at) AND attribute_not_exists(revoked_at)',
      ExpressionAttributeValues: { ':sender': 'sender' },
    });
    expect(items[1].Put.TableName).toBe('test-prefix-qurl-sends');
  });

  test('recordQURLSendBatch: rejects a batch that mixes senders for one send id', async () => {
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender-a', recipientDiscordId: 'r1',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-1',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's1', senderDiscordId: 'sender-b', recipientDiscordId: 'r2',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-2',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ], { requireSendConfigUnrevoked: true })).rejects.toThrow('conflicting sender_discord_id for send_id s1');

    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('recordQURLSendBatch: rejects sender conflicts across the whole guarded batch before DDB', async () => {
    await expect(store.recordQURLSendBatch([
      { sendId: 's0', senderDiscordId: 'sender-a', recipientDiscordId: 'r0',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's1', senderDiscordId: 'sender-a', recipientDiscordId: 'r1',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's0', senderDiscordId: 'sender-b', recipientDiscordId: 'r2',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ], { requireSendConfigUnrevoked: true })).rejects.toThrow('conflicting sender_discord_id for send_id s0');

    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(0);
  });

  test('recordQURLSendBatch: fails closed when the send config was revoked mid-flight', async () => {
    const cancelled = new Error('transaction cancelled');
    cancelled.name = 'TransactionCanceledException';
    cancelled.CancellationReasons = [{ Code: 'ConditionalCheckFailed' }, { Code: 'None' }];
    ddbMock.on(TransactWriteCommand).rejects(cancelled);
    const sends = [{
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
      resourceId: 'r', resourceType: 'file', qurlLink: '…',
      expiresIn: '24h', channelId: 'ch', targetType: 'user',
    }];
    await expect(store.recordQURLSendBatch(sends, { requireSendConfigUnrevoked: true })).rejects.toMatchObject({
      name: 'SendConfigRevokedError',
      code: 'SEND_CONFIG_REVOKED',
      sendId: 's1',
    });
  });

  test('recordQURLSendBatch: reports the failed send id when cancellation reasons identify it', async () => {
    const cancelled = new Error('transaction cancelled');
    cancelled.name = 'TransactionCanceledException';
    cancelled.CancellationReasons = [
      { Code: 'None' },
      { Code: 'ConditionalCheckFailed' },
      { Code: 'None' },
      { Code: 'None' },
    ];
    ddbMock.on(TransactWriteCommand).rejects(cancelled);
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-1',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's2', senderDiscordId: 'sender', recipientDiscordId: 'r2',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-2',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ], { requireSendConfigUnrevoked: true })).rejects.toMatchObject({
      name: 'SendConfigRevokedError',
      code: 'SEND_CONFIG_REVOKED',
      sendId: 's2',
      sendIds: ['s2'],
    });
  });

  test('recordQURLSendBatch: does not label non-guard condition failures as revoked', async () => {
    const cancelled = new Error('transaction cancelled');
    cancelled.name = 'TransactionCanceledException';
    cancelled.CancellationReasons = [
      { Code: 'None' },
      { Code: 'None' },
      { Code: 'ConditionalCheckFailed' },
      { Code: 'None' },
    ];
    ddbMock.on(TransactWriteCommand).rejects(cancelled);
    await expect(store.recordQURLSendBatch([
      { sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-1',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
      { sendId: 's2', senderDiscordId: 'sender', recipientDiscordId: 'r2',
        resourceId: 'r', resourceType: 'file', qurlLink: 'link-2',
        expiresIn: '24h', channelId: 'ch', targetType: 'user' },
    ], { requireSendConfigUnrevoked: true })).rejects.toBe(cancelled);
  });

  test('recordQURLSendBatch: retries retryable transaction cancellations', async () => {
    let attempts = 0;
    ddbMock.on(TransactWriteCommand).callsFake(() => {
      attempts++;
      if (attempts === 1) {
        const conflict = new Error('transaction conflict');
        conflict.name = 'TransactionCanceledException';
        conflict.CancellationReasons = [{ Code: 'TransactionConflict' }, { Code: 'None' }];
        return Promise.reject(conflict);
      }
      return Promise.resolve({});
    });
    const sends = [{
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
      resourceId: 'r', resourceType: 'file', qurlLink: '…',
      expiresIn: '24h', channelId: 'ch', targetType: 'user',
    }];
    await store.recordQURLSendBatch(sends, { requireSendConfigUnrevoked: true });
    expect(attempts).toBe(2);
  });

  test('recordQURLSendBatch: rethrows after retryable transaction cancellations are exhausted', async () => {
    const conflict = new Error('transaction conflict');
    conflict.name = 'TransactionCanceledException';
    conflict.CancellationReasons = [{ Code: 'TransactionConflict' }, { Code: 'None' }];
    let attempts = 0;
    ddbMock.on(TransactWriteCommand).callsFake(() => {
      attempts++;
      return Promise.reject(conflict);
    });
    const setTimeoutSpy = jest.spyOn(global, 'setTimeout').mockImplementation((resolve) => {
      resolve();
      return 0;
    });
    const sends = [{
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
      resourceId: 'r', resourceType: 'file', qurlLink: 'link',
      expiresIn: '24h', channelId: 'ch', targetType: 'user',
    }];

    try {
      await expect(store.recordQURLSendBatch(sends, { requireSendConfigUnrevoked: true })).rejects.toBe(conflict);
      expect(attempts).toBe(6);
      expect(setTimeoutSpy).toHaveBeenCalledTimes(5);
    } finally {
      setTimeoutSpy.mockRestore();
    }

    const tokens = ddbMock.commandCalls(TransactWriteCommand)
      .map(call => call.args[0].input.ClientRequestToken);
    expect(new Set(tokens).size).toBe(1);
    expect(tokens[0]).toEqual(expect.any(String));
  });

  test('updateSendDMStatus: composite-key UpdateItem sets dm_status', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.updateSendDMStatus('s1', 'rcpt', 'sent');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
    expect(input.ExpressionAttributeValues[':s']).toBe('sent');
  });

  describe.each([
    ['updateSendDMStatus', ['s1', 'rcpt', 'sent'], { ':s': 'sent' }],
    ['markSendDMDelivered', ['s1', 'rcpt', 'channel', 'message'], { ':s': 'sent', ':c': 'channel', ':m': 'message' }],
  ])('%s only updates an existing recipient', (method, args, expectedValues) => {
    test('preserves the composite key and all delivery fields in one conditional write', async () => {
      ddbMock.on(UpdateCommand).resolves({});
      await store[method](...args);
      expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(1);
      const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
      expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
      expect(input.ConditionExpression).toBe('attribute_exists(send_id)');
      expect(input.ExpressionAttributeValues).toEqual(expectedValues);
    });

    test('a missing recipient is a quiet no-op without a fallback upsert', async () => {
      ddbMock.on(UpdateCommand).rejects(Object.assign(new Error('missing row'), { name: 'ConditionalCheckFailedException' }));
      await expect(store[method](...args)).resolves.toBeUndefined();
      expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(1);
      expect(logger.debug).toHaveBeenCalledWith(`${method}: recipient row no longer exists`);
    });

    test('real storage failures still reach the dispatch persistence handler', async () => {
      const failure = Object.assign(new Error('throttled'), { name: 'ProvisionedThroughputExceededException' });
      ddbMock.on(UpdateCommand).rejects(failure);
      await expect(store[method](...args)).rejects.toBe(failure);
    });
  });

  test.each(['single', 'batch', 'guarded'])('%s send writes a collision-free guild/sender index key', async (mode) => {
    ddbMock.on(PutCommand).resolves({});
    ddbMock.on(BatchWriteCommand).resolves({});
    ddbMock.on(TransactWriteCommand).resolves({});
    const send = {
      sendId: 's1', senderDiscordId: 'sender', recipientDiscordId: 'r1',
      resourceId: 'resource', resourceType: 'file', qurlLink: 'link',
      expiresIn: '24h', channelId: 'channel', targetType: 'user', guildId: 'guild',
    };
    async function write(row) {
      if (mode === 'single') {
        await store.recordQURLSend(row);
        return ddbMock.commandCalls(PutCommand).at(-1).args[0].input.Item;
      }
      await store.recordQURLSendBatch([row], { requireSendConfigUnrevoked: mode === 'guarded' });
      if (mode === 'batch') {
        return ddbMock.commandCalls(BatchWriteCommand).at(-1).args[0].input
          .RequestItems['test-prefix-qurl-sends'][0].PutRequest.Item;
      }
      return ddbMock.commandCalls(TransactWriteCommand).at(-1).args[0].input
        .TransactItems.find(item => item.Put).Put.Item;
    }
    const first = await write(send);
    expect(first.guild_sender_id).toBe(JSON.stringify(['guild', 'sender']));
    expect(first.guild_id).toBe('guild');
    expect((await write({ ...send, guildId: 'other-guild' })).guild_sender_id)
      .not.toBe(first.guild_sender_id);
    expect((await write({ ...send, senderDiscordId: 'other-sender' })).guild_sender_id)
      .not.toBe(first.guild_sender_id);
    const left = await write({ ...send, guildId: 'a#b', senderDiscordId: 'c' });
    const right = await write({ ...send, guildId: 'a', senderDiscordId: 'b#c' });
    expect(left.guild_sender_id).not.toBe(right.guild_sender_id);
    for (const guildId of [undefined, null, '']) {
      const legacy = await write({ ...send, guildId });
      expect(legacy.guild_sender_id).toBe('[null,"sender"]');
      expect(legacy).not.toHaveProperty('guild_id');
    }
  });

  test('getRecentSends: uses base-table Query per send for accurate recipient_count', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      const cmd = input;
      if (cmd.IndexName === 'sender_discord_id-created_at-index') {
        return Promise.resolve({
          Items: [
            { send_id: 'sA', recipient_discord_id: 'r1', dm_status: 'sent', created_at: '2026-04-20T00:00:00Z', resource_type: 'file', target_type: 'user' },
            { send_id: 'sB', recipient_discord_id: 'r1', dm_status: 'pending', created_at: '2026-04-19T00:00:00Z', resource_type: 'file', target_type: 'user' },
          ],
        });
      }
      const sendId = cmd.ExpressionAttributeValues[':sid'];
      if (sendId === 'sA') {
        return Promise.resolve({ Items: Array.from({ length: 3 }, (_, i) => ({ send_id: 'sA', recipient_discord_id: `r${i}`, dm_status: i < 2 ? 'sent' : 'pending' })) });
      }
      return Promise.resolve({ Items: Array.from({ length: 5 }, (_, i) => ({ send_id: 'sB', recipient_discord_id: `r${i}`, dm_status: 'sent' })) });
    });
    ddbMock.on(GetCommand).resolves({});
    const result = await store.getRecentSends('sender', 10);
    expect(result).toHaveLength(2);
    const sA = result.find(r => r.send_id === 'sA');
    const sB = result.find(r => r.send_id === 'sB');
    expect(sA.recipient_count).toBe(3);
    expect(sA.delivered_count).toBe(2);
    expect(sB.recipient_count).toBe(5);
    expect(sB.delivered_count).toBe(5);
  });

  test.each([0, -1, 1.5, Number.NaN])(
    'getRecentSends: rejects an invalid limit (%p) without reading DDB',
    async (limit) => {
      await expect(store.getRecentSends('sender', limit))
        .rejects.toThrow('getRecentSends: limit must be a positive integer');
      expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
      expect(ddbMock.commandCalls(GetCommand)).toHaveLength(0);
    },
  );

  test('getRecentSends: per-send recipient Query paginates (LEK threading) so a >1MB fanout doesn\'t silently undercount', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName === 'sender_discord_id-created_at-index') {
        return Promise.resolve({
          Items: [{ send_id: 'big', recipient_discord_id: 'r0', dm_status: 'sent', created_at: 'now', resource_type: 'file', target_type: 'user' }],
        });
      }
      if (!input.ExclusiveStartKey) {
        return Promise.resolve({
          Items: Array.from({ length: 60 }, (_, i) => ({ send_id: 'big', recipient_discord_id: `r${i}`, dm_status: 'sent' })),
          LastEvaluatedKey: { send_id: 'big', recipient_discord_id: 'r59' },
        });
      }
      return Promise.resolve({
        Items: Array.from({ length: 40 }, (_, i) => ({ send_id: 'big', recipient_discord_id: `r${60 + i}`, dm_status: 'sent' })),
      });
    });
    ddbMock.on(GetCommand).resolves({}); // no revoke
    const result = await store.getRecentSends('sender', 10);
    expect(result).toHaveLength(1);
    expect(result[0].send_id).toBe('big');
    expect(result[0].recipient_count).toBe(100); // NOT 60 (single-page bug)
    expect(result[0].delivered_count).toBe(100);
  });

  test('getRecentSends: GSI Query carries Limit so a fat send doesn\'t blow up RCU', async () => {
    ddbMock.on(QueryCommand).resolves({ Items: [] });
    ddbMock.on(GetCommand).resolves({});
    await store.getRecentSends('sender', 10);
    const gsiCall = ddbMock.commandCalls(QueryCommand).find(c =>
      c.args[0].input.IndexName === 'sender_discord_id-created_at-index'
    );
    expect(gsiCall).toBeDefined();
    expect(gsiCall.args[0].input.Limit).toBe(100);
  });

  test('getRecentSends: filters out fully revoked sends but keeps failed revocations retryable', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName) {
        return Promise.resolve({
          Items: [
            { send_id: 'sA', recipient_discord_id: 'r1', dm_status: 'sent', created_at: 'now', resource_type: 'file', target_type: 'user' },
            { send_id: 'sB', recipient_discord_id: 'r1', dm_status: 'sent', created_at: 'now', resource_type: 'file', target_type: 'user' },
            { send_id: 'sC', recipient_discord_id: 'r1', dm_status: 'sent', created_at: 'now', resource_type: 'file', target_type: 'user' },
          ],
        });
      }
      return Promise.resolve({ Items: [{ send_id: input.ExpressionAttributeValues[':sid'], recipient_discord_id: 'r1', dm_status: 'sent' }] });
    });
    ddbMock.on(GetCommand).callsFake((input) => {
      if (input.Key.send_id === 'sA') {
        return Promise.resolve({ Item: { send_id: 'sA', revoked_at: 'now' } });
      }
      if (input.Key.send_id === 'sC') {
        return Promise.resolve({ Item: { send_id: 'sC', revoking_at: 'now' } });
      }
      return Promise.resolve({});
    });
    const result = await store.getRecentSends('sender', 10);
    expect(result.map(row => row.send_id).sort()).toEqual(['sB', 'sC']);
    expect(result.find(row => row.send_id === 'sB')).toMatchObject({
      revocation_pending: false,
    });
    expect(result.find(row => row.send_id === 'sC')).toMatchObject({
      revocation_pending: true,
    });
  });

  test('getRecentSends: keeps a pending retry visible in the production five-slot menu', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName) {
        return Promise.resolve({
          Items: [
            { send_id: 'live-1', sender_discord_id: 'sender', created_at: '2026-09-03T15:00:00Z' },
            { send_id: 'live-2', sender_discord_id: 'sender', created_at: '2026-09-03T14:00:00Z' },
            { send_id: 'live-3', sender_discord_id: 'sender', created_at: '2026-09-03T13:00:00Z' },
            { send_id: 'live-4', sender_discord_id: 'sender', created_at: '2026-09-03T12:00:00Z' },
            { send_id: 'live-5', sender_discord_id: 'sender', created_at: '2026-09-03T11:00:00Z' },
            { send_id: 'pending', sender_discord_id: 'sender', created_at: '2026-09-03T10:00:00Z' },
          ],
        });
      }
      return Promise.resolve({ Items: [{ recipient_discord_id: 'r1', dm_status: 'sent' }] });
    });
    ddbMock.on(GetCommand).callsFake((input) => Promise.resolve({
      Item: input.Key.send_id === 'pending' ? { revoking_at: 'now' } : {},
    }));

    const result = await store.getRecentSends('sender', 5);

    expect(result).toHaveLength(5);
    expect(result.map(row => row.send_id)).toEqual([
      'pending', 'live-1', 'live-2', 'live-3', 'live-4',
    ]);
  });

  test('getRecentSends: pending retries cannot occupy every slot when a live send is available', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName) {
        return Promise.resolve({
          Items: [
            ...Array.from({ length: 5 }, (_, i) => ({
              send_id: `pending-${i + 1}`,
              sender_discord_id: 'sender',
              created_at: `2026-09-03T1${5 - i}:00:00Z`,
            })),
            { send_id: 'live-1', sender_discord_id: 'sender', created_at: '2026-09-03T09:00:00Z' },
          ],
        });
      }
      return Promise.resolve({ Items: [{ recipient_discord_id: 'r1', dm_status: 'sent' }] });
    });
    ddbMock.on(GetCommand).callsFake((input) => Promise.resolve({
      Item: input.Key.send_id.startsWith('pending-') ? { revoking_at: 'now' } : {},
    }));

    const result = await store.getRecentSends('sender', 5);

    expect(result).toHaveLength(5);
    expect(result.filter(row => row.revocation_pending)).toHaveLength(4);
    expect(result.filter(row => !row.revocation_pending)).toHaveLength(1);
    expect(result.map(row => row.send_id)).toEqual([
      'pending-1', 'pending-2', 'live-1', 'pending-3', 'pending-4',
    ]);
  });

  test('getRecentSends: a one-slot menu keeps the retryable pending send visible', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName) {
        return Promise.resolve({ Items: [
          { send_id: 'pending', sender_discord_id: 'sender', created_at: '2026-09-03T15:00:00Z' },
          { send_id: 'live', sender_discord_id: 'sender', created_at: '2026-09-03T14:00:00Z' },
        ] });
      }
      return Promise.resolve({ Items: [{ recipient_discord_id: 'r1', dm_status: 'sent' }] });
    });
    ddbMock.on(GetCommand).callsFake((input) => Promise.resolve({
      Item: input.Key.send_id === 'pending' ? { revoking_at: 'now' } : {},
    }));

    const result = await store.getRecentSends('sender', 1);

    expect(result).toHaveLength(1);
    expect(result[0]).toMatchObject({ send_id: 'pending', revocation_pending: true });
  });

  test('markSendRevoking: records an idempotent owner-scoped intent without setting revoked_at', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' },
    });
    ddbMock.on(UpdateCommand).resolves({});

    await expect(store.markSendRevoking('s1', 'sender')).resolves.toBe(true);

    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toMatch(/revoking_at/);
    expect(input.UpdateExpression).toContain('if_not_exists(revoking_at, :t)');
    expect(input.UpdateExpression).not.toMatch(/revoked_at\s*=/);
    expect(input.ConditionExpression).toMatch(/sender_discord_id = :s/);
    expect(input.ConditionExpression).toMatch(/attribute_not_exists\(revoked_at\)/);
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });

  test.each([
    ['already revoking', { sender_discord_id: 'sender', revoking_at: 'already' }, 'sender'],
    ['already revoked', { sender_discord_id: 'sender', revoked_at: 'already' }, 'sender'],
    ['owned by another sender', { sender_discord_id: 'owner' }, 'attacker'],
  ])('markSendRevoking: reports whether retry is allowed when the row is %s', async (_case, state, caller) => {
    ddbMock.on(GetCommand).resolves({ Item: { send_id: 's1', ...state } });

    const allowed = await store.markSendRevoking('s1', caller);

    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(allowed).toBe(_case === 'already revoking');
  });

  test('markSendRevoking: logs a malformed config row with no sender identity', async () => {
    logger.warn.mockClear();
    ddbMock.on(GetCommand).resolves({ Item: { send_id: 's1', resource_type: 'file' } });

    await expect(store.markSendRevoking('s1', 'sender')).resolves.toBe(false);

    expect(logger.warn).toHaveBeenCalledWith(
      'markSendRevoking rejected config without sender identity',
      { sendId: 's1' },
    );
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoking: rejects a missing caller identity before reading or writing state', async () => {
    await expect(store.markSendRevoking('s1', undefined)).resolves.toBe(false);

    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoking: rejects an unknown or foreign legacy send without creating a barrier', async () => {
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(QueryCommand).resolves({ Items: [] });

    await expect(store.markSendRevoking('unknown', 'sender')).resolves.toBe(false);

    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoking: inserts a minimal retryable intent row for legacy sends', async () => {
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(QueryCommand).resolves({
      Items: [{
        send_id: 's1', sender_discord_id: 'sender', resource_type: 'file', expires_in: '30m',
        attachment_name: 'incident.txt', location_name: 'HQ', personal_message: 'review this',
        created_at: '2026-09-01T12:00:00Z',
      }],
    });
    ddbMock.on(PutCommand).resolves({});

    await expect(store.markSendRevoking('s1', 'sender')).resolves.toBe(true);

    const input = ddbMock.commandCalls(PutCommand)[0].args[0].input;
    expect(input.Item).toMatchObject({
      send_id: 's1', sender_discord_id: 'sender', resource_type: 'file', expires_in: '30m',
      attachment_name: 'incident.txt', location_name: 'HQ', personal_message: 'review this',
      created_at: '2026-09-01T12:00:00Z',
    });
    expect(input.Item.revoking_at).toBeDefined();
    expect(input.Item.revoked_at).toBeUndefined();
    expect(ddbMock.commandCalls(QueryCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });

  test('markSendRevoking: reads every legacy page before deciding no owned send exists', async () => {
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(QueryCommand)
      .resolvesOnce({ Items: [], LastEvaluatedKey: { send_id: 's1', recipient_discord_id: 'other' } })
      .resolvesOnce({
        Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' }],
      });
    ddbMock.on(PutCommand).resolves({});

    await store.markSendRevoking('s1', 'sender');

    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(2);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);
  });

  test('markSendRevoking: recovers a legacy insert race without overwriting a finalized revoke', async () => {
    const conflict = new Error('exists');
    conflict.name = 'ConditionalCheckFailedException';
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(QueryCommand).resolves({
      Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' }],
    });
    ddbMock.on(PutCommand).rejects(conflict);
    ddbMock.on(UpdateCommand).resolves({});

    await store.markSendRevoking('s1', 'sender');

    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toMatch(/revoking_at/);
    expect(input.ConditionExpression).toMatch(/attribute_not_exists\(revoked_at\)/);
  });

  test('markSendRevoking: verifies a raced conditional failure did not create a foreign barrier', async () => {
    const conflict = new Error('exists');
    conflict.name = 'ConditionalCheckFailedException';
    ddbMock.on(GetCommand)
      .resolvesOnce({})
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'other', revoking_at: 'now' } });
    ddbMock.on(QueryCommand).resolves({
      Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' }],
    });
    ddbMock.on(PutCommand).rejects(conflict);
    ddbMock.on(UpdateCommand).rejects(conflict);

    await expect(store.markSendRevoking('s1', 'sender')).resolves.toBe(false);

    expect(ddbMock.commandCalls(GetCommand)[1].args[0].input.ConsistentRead).toBe(true);
  });

  test('markSendRevoking: a CCFE re-read with no row does not assume the barrier exists', async () => {
    const conflict = new Error('exists');
    conflict.name = 'ConditionalCheckFailedException';
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'sender' } })
      .resolvesOnce({});
    ddbMock.on(UpdateCommand).rejects(conflict);

    await expect(store.markSendRevoking('s1', 'sender')).resolves.toBe(false);
    expect(ddbMock.commandCalls(GetCommand)[1].args[0].input.ConsistentRead).toBe(true);
  });

  test('markSendRevoked: primary path includes :s in ExpressionAttributeValues (regression guard)', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' },
    });
    ddbMock.on(UpdateCommand).resolves({});
    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(true);
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ExpressionAttributeValues[':t']).toBeDefined();
    expect(input.ExpressionAttributeValues[':s']).toBe('sender');
    expect(input.ConditionExpression).toMatch(/sender_discord_id = :s/);
    expect(input.UpdateExpression).toMatch(/REMOVE revoking_at/);
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });

  test('markSendRevoked: idempotent — no-op if already revoked', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', revoked_at: 'already' },
    });
    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(true);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoked: confirms an idempotent same-owner revoke after an update race', async () => {
    const conflict = new Error('already finalized');
    conflict.name = 'ConditionalCheckFailedException';
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'sender' } })
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'sender', revoked_at: 'now' } });
    ddbMock.on(UpdateCommand).rejects(conflict);

    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(true);
    expect(ddbMock.commandCalls(GetCommand)[1].args[0].input.ConsistentRead).toBe(true);
  });

  test('markSendRevoked: reports an update race that did not finalize the owned row', async () => {
    const conflict = new Error('condition rejected');
    conflict.name = 'ConditionalCheckFailedException';
    ddbMock.on(GetCommand)
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'sender' } })
      .resolvesOnce({ Item: { send_id: 's1', sender_discord_id: 'other', revoked_at: 'now' } });
    ddbMock.on(UpdateCommand).rejects(conflict);

    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(false);
  });

  test('markSendRevoked: ownership check — rejects different sender', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'owner', resource_type: 'file' },
    });
    await expect(store.markSendRevoked('s1', 'attacker')).resolves.toBe(false);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoked: rejects a missing caller identity before reading or writing state', async () => {
    await expect(store.markSendRevoked('s1', undefined)).resolves.toBe(false);

    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('markSendRevoked: rejects a config row without a stored sender identity', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { send_id: 's1', resource_type: 'file' } });

    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(false);

    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });

  test('markSendRevoked: legacy branch — inserts minimal config when no config row exists', async () => {
    ddbMock.on(GetCommand).resolves({}); // no config row
    ddbMock.on(QueryCommand).resolves({
      Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file', expires_in: '24h' }],
    });
    ddbMock.on(PutCommand).resolves({});
    await expect(store.markSendRevoked('s1', 'sender')).resolves.toBe(true);
    const putCall = ddbMock.commandCalls(PutCommand)[0].args[0].input;
    expect(putCall.Item.revoked_at).toBeDefined();
    expect(putCall.Item.resource_type).toBe('file');
    expect(putCall.ConditionExpression).toMatch(/attribute_not_exists/);
    const queryCall = ddbMock.commandCalls(QueryCommand)[0].args[0].input;
    expect(queryCall.Limit).toBeUndefined();
    expect(queryCall.ConsistentRead).toBe(true);
    expect(queryCall.FilterExpression).toMatch(/sender_discord_id = :s/);
  });

  test('markSendRevoked: reads every legacy page before deciding no owned send exists', async () => {
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(QueryCommand)
      .resolvesOnce({ Items: [], LastEvaluatedKey: { send_id: 's1', recipient_discord_id: 'other' } })
      .resolvesOnce({
        Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file' }],
      });
    ddbMock.on(PutCommand).resolves({});

    await store.markSendRevoked('s1', 'sender');

    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(2);
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(1);
  });

  test('markSendRevoked: legacy CCFE recovers via Update (race vs non-revoke writer no longer loses revoke intent)', async () => {
    const ccfe = new Error('exists');
    ccfe.name = 'ConditionalCheckFailedException';

    ddbMock.on(GetCommand).resolves({}); // T0: no config row
    ddbMock.on(QueryCommand).resolves({
      Items: [{ send_id: 's1', sender_discord_id: 'sender', resource_type: 'file', expires_in: '24h' }],
    });
    ddbMock.on(PutCommand).rejects(ccfe); // T2: T1 inserted a row, our Put CCFEs
    ddbMock.on(UpdateCommand).resolves({}); // recovery: Update revoked_at

    await store.markSendRevoked('s1', 'sender');

    const updateCalls = ddbMock.commandCalls(UpdateCommand);
    expect(updateCalls).toHaveLength(1);
    expect(updateCalls[0].args[0].input.UpdateExpression).toMatch(/SET revoked_at/);
    expect(updateCalls[0].args[0].input.ConditionExpression).toMatch(/sender_discord_id = :s/);
  });

  test('saveSendConfig: encrypts attachmentUrl, stores other fields as-is', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.saveSendConfig({
      sendId: 's1', senderDiscordId: 'sender', resourceType: 'file',
      connectorResourceId: 'conn', actualUrl: 'https://…',
      expiresIn: '24h', personalMessage: 'hi', locationName: null,
      attachmentName: 'doc.pdf', attachmentContentType: 'application/pdf',
      attachmentUrl: 'https://cdn.discord/attachment/xyz', recipientCount: 3,
    });
    const item = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
    expect(item.attachment_url).toMatch(/^enc:v1:/);
    expect(item.attachment_url).not.toContain('discord/attachment/xyz');
    expect(item.personal_message).toBe('hi'); // non-sensitive fields unchanged
    expect(item.attachment_name).toBe('doc.pdf');
    expect(item.recipient_count).toBe(3);
    expect(ddbMock.commandCalls(PutCommand)[0].args[0].input.ConditionExpression).toBe('attribute_not_exists(send_id)');
  });

  test.each([-1, 1.5, '3'])('saveSendConfig: rejects invalid initial capacity %s before writing', async (recipientCount) => {
    await expect(store.saveSendConfig({ sendId: 's1', senderDiscordId: 'sender', recipientCount }))
      .rejects.toThrow('recipientCount must be');
    expect(ddbMock.calls()).toHaveLength(0);
  });

  test('saveSendConfig: persists self_destruct_seconds across the preset range', async () => {
    ddbMock.on(PutCommand).resolves({});
    const base = {
      senderDiscordId: 'sender', resourceType: 'file',
      connectorResourceId: 'conn', actualUrl: null,
      expiresIn: '24h', personalMessage: null, locationName: null,
      attachmentName: null, attachmentContentType: null, attachmentUrl: null,
    };
    await store.saveSendConfig({ ...base, sendId: 'destruct-half', selfDestructSeconds: 0.5 });
    await store.saveSendConfig({ ...base, sendId: 'destruct-int', selfDestructSeconds: 30 });
    await store.saveSendConfig({ ...base, sendId: 'destruct-none' /* omitted */ });
    const items = ddbMock.commandCalls(PutCommand).map((c) => c.args[0].input.Item);
    expect(items[0].self_destruct_seconds).toBe(0.5);
    expect(items[1].self_destruct_seconds).toBe(30);
    expect(items[2].self_destruct_seconds).toBeNull();
  });

  test('getSendConfig: decrypts attachment_url + ownership check', async () => {
    const encryptedUrl = `enc:v1:IV:TAG:${Buffer.from('https://cdn.example/attachment').toString('hex')}`;
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', attachment_url: encryptedUrl, personal_message: 'hi' },
    });
    const controller = new AbortController();
    const result = await store.getSendConfig('s1', 'sender', { signal: controller.signal });
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
    expect(ddbMock.commandCalls(GetCommand)[0].args[1]).toEqual({ abortSignal: controller.signal });
    expect(result.attachment_url).toBe('https://cdn.example/attachment');
  });

  test('getSendConfig: SECURITY — strips the SENSITIVE interaction_token from the full-row return', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        send_id: 's1', sender_discord_id: 'sender',
        interaction_token: 'tok-LIVE-bearer-cred', interaction_app_id: 'app-1',
        expires_in: '24h', personal_message: 'hi',
      },
    });
    const result = await store.getSendConfig('s1', 'sender');
    expect(ddbMock.commandCalls(GetCommand)[0].args[1]).toBeUndefined();
    expect(result).not.toHaveProperty('interaction_token');
    expect(JSON.stringify(result)).not.toContain('tok-LIVE-bearer-cred');
    expect(result.expires_in).toBe('24h');
    expect(result.personal_message).toBe('hi');
  });

  test('getSendRenderState: SECURITY - decrypted token has one production caller', () => {
    const srcRoot = path.join(__dirname, '../src');
    const files = [];
    const walk = (dir) => {
      for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) {
          walk(full);
        } else if (entry.isFile() && entry.name.endsWith('.js')) {
          files.push(full);
        }
      }
    };
    walk(srcRoot);

    const callers = files
      .map(file => ({
        rel: path.relative(srcRoot, file).replace(/\\/g, '/'),
        text: fs.readFileSync(file, 'utf8'),
      }))
      .filter(({ rel }) => rel !== 'store/ddb-store.js')
      .filter(({ text }) => /\bgetSendRenderState\s*\(/.test(text))
      .map(({ rel }) => rel)
      .sort();

    expect(callers).toEqual(['routes/qurl-webhook.js']);
  });

  test('saveSendConfig: does NOT write view-counter render-state (that is saveSendConfirmState only)', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.saveSendConfig({
      sendId: 's1', senderDiscordId: 'sender', resourceType: 'file',
      connectorResourceId: 'conn', actualUrl: null, expiresIn: '24h',
      personalMessage: null, locationName: null, attachmentName: null,
      attachmentContentType: null, attachmentUrl: null,
    });
    const item = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
    expect(item).not.toHaveProperty('interaction_token');
    expect(item).not.toHaveProperty('interaction_app_id');
    expect(item).not.toHaveProperty('expected_count');
    expect(item).not.toHaveProperty('confirm_expires_at');
    expect(item).not.toHaveProperty('last_rendered_count');
  });

  test('getSendRenderState: maps row fields, derives terminal default, no ownership filter', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: {
        send_id: 's1', sender_discord_id: 'sender',
        interaction_token: `enc:v1:IV:TAG:${Buffer.from('tok-abc').toString('hex')}`,
        interaction_app_id: 'app-1',
        expected_count: 5, last_rendered_count: 2,
      },
    });
    const state = await store.getSendRenderState('s1');
    const input = ddbMock.commandCalls(GetCommand)[0].args[0].input;
    expect(input.ConsistentRead).toBe(true);
    expect(state).toEqual({
      interactionToken: 'tok-abc', interactionAppId: 'app-1',
      expectedCount: 5, lastRenderedCount: 2,
      viewedCount: null,
      lastRenderedAt: 0,
      baseMsg: undefined, qurlIds: [], fastPathOff: false,
    });
  });

  test('getSendRenderState: maps last_rendered_at (epoch MS) through for the coalesce gate', async () => {
    const at = 1_700_000_000_000;
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', last_rendered_count: 4, last_rendered_at: at, viewed_count: 4 },
    });
    const state = await store.getSendRenderState('s1');
    expect(state.lastRenderedAt).toBe(at);
    expect(state.viewedCount).toBe(4);
  });

  test.each([
    ['revoked_at', true, { revoked_at: 'when' }],
    ['revoking_at', false, { revoking_at: 'when' }],
  ])('getSendRenderState: %s yields fastPathOff=%s', async (_field, fastPathOff, revocationState) => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', ...revocationState, confirm_qurl_ids: ['q_a', 'q_b'] },
    });
    const viaRevoke = await store.getSendRenderState('s1');
    expect(viaRevoke.fastPathOff).toBe(fastPathOff);
    expect(viaRevoke.qurlIds).toEqual(['q_a', 'q_b']);
    expect(viaRevoke.expectedCount).toBe(0);
    expect(viaRevoke.lastRenderedCount).toBe(0);

    ddbMock.reset();
    ddbMock.on(GetCommand).resolves({ Item: { send_id: 's2', confirm_terminal: true } });
    const viaLegacyFlag = await store.getSendRenderState('s2');
    expect(viaLegacyFlag.fastPathOff).toBe(true);
    expect(viaLegacyFlag.qurlIds).toEqual([]); // absent → [] not undefined
  });

  test.each([
    [{ confirm_fast_path_off: true }, true],
    [{ confirm_terminal: true }, true],
    [{ confirm_fast_path_off: true, confirm_terminal: false }, true],
    [{ confirm_fast_path_off: false, confirm_terminal: true }, true],
    [{ confirm_fast_path_off: true, confirm_terminal: true }, true],
    [{ confirm_fast_path_off: false, confirm_terminal: false }, false],
    [{ confirm_fast_path_off: 'true', confirm_terminal: 'true' }, false],
    [{}, false],
  ])('getSendRenderState: new and legacy fast-path flags %j → %s', async (flags, expected) => {
    ddbMock.on(GetCommand).resolves({ Item: { send_id: 's1', ...flags } });
    expect((await store.getSendRenderState('s1')).fastPathOff).toBe(expected);
  });

  test('getSendRenderState: returns null on missing row / empty sendId', async () => {
    ddbMock.on(GetCommand).resolves({}); // no Item
    expect(await store.getSendRenderState('nope')).toBeNull();
    expect(await store.getSendRenderState('')).toBeNull();
    expect(await store.getSendRenderState(undefined)).toBeNull();
  });

  test('getSendRenderState: self-defends past confirm_expires_at — treats a dead token as absent', async () => {
    const pastSeconds = Math.floor(Date.now() / 1000) - 60;
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', interaction_token: 'tok-dead', interaction_app_id: 'app-1', confirm_expires_at: pastSeconds },
    });
    expect(await store.getSendRenderState('s1')).toBeNull();

    ddbMock.reset();
    const futureSeconds = Math.floor(Date.now() / 1000) + 600;
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', interaction_token: 'tok-live', interaction_app_id: 'app-1', confirm_expires_at: futureSeconds },
    });
    expect((await store.getSendRenderState('s1')).interactionToken).toBe('tok-live');
  });

  test('tryAdvanceRenderedCount: monotonic guard — advances up, rejects equal/lower', async () => {
    const ccfe = new Error('cond');
    ccfe.name = 'ConditionalCheckFailedException';

    ddbMock.on(UpdateCommand).resolves({});
    const before = Date.now();
    expect(await store.tryAdvanceRenderedCount('s1', 1)).toBe(true); // 0→1
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toMatch(/SET last_rendered_count = :n/);
    expect(input.UpdateExpression).toMatch(/last_rendered_at = :now/);
    expect(input.ConditionExpression).toBe(
      'attribute_not_exists(last_rendered_count) OR last_rendered_count < :n',
    );
    expect(input.ExpressionAttributeValues[':n']).toBe(1);
    const stamped = input.ExpressionAttributeValues[':now'];
    expect(stamped).toBeGreaterThanOrEqual(before);
    expect(stamped).toBeLessThanOrEqual(Date.now());

    ddbMock.reset();
    ddbMock.on(UpdateCommand).rejects(ccfe);
    expect(await store.tryAdvanceRenderedCount('s1', 1)).toBe(false); // re-advance to 1

    ddbMock.reset();
    ddbMock.on(UpdateCommand).resolves({});
    expect(await store.tryAdvanceRenderedCount('s1', 2)).toBe(true); // 1→2

    ddbMock.reset();
    ddbMock.on(UpdateCommand).rejects(ccfe);
    expect(await store.tryAdvanceRenderedCount('s1', 1)).toBe(false); // lower 2→1
  });

  test('tryAdvanceRenderedCount: non-CCFE errors propagate', async () => {
    const boom = new Error('throughput');
    boom.name = 'ProvisionedThroughputExceededException';
    ddbMock.on(UpdateCommand).rejects(boom);
    await expect(store.tryAdvanceRenderedCount('s1', 1)).rejects.toThrow('throughput');
  });

  test('incrementSendViewedCount: increments a sharded qurl_views counter row, not the send config hot row', async () => {
    const before = Math.floor(Date.now() / 1000);
    ddbMock.on(TransactWriteCommand).resolves({});
    await expect(store.incrementSendViewedCount('s1', 'q_a', 1)).resolves.toBeUndefined();
    const transaction = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input;
    expect(transaction.ClientRequestToken).toMatch(/^[0-9a-f-]{36}$/);
    expect(transaction.TransactItems).toHaveLength(1);
    const input = transaction.TransactItems[0].Update;
    expect(input.TableName).toBe('test-prefix-qurl-views');
    expect(input.Key.qurl_id).toBe('__send_view_count__s1#00');
    expect(input.UpdateExpression).toBe('SET send_id = :sid, counter_shard = :shard, expires_at = :exp ADD viewed_count :one');
    expect(input.ExpressionAttributeValues).toEqual(expect.objectContaining({
      ':sid': 's1',
      ':one': 1,
    }));
    expect(input.ExpressionAttributeValues[':shard']).toBe(0);
    expect(input.ExpressionAttributeValues[':exp']).toBeGreaterThanOrEqual(before + 30 * 24 * 60 * 60);
    expect(input.ReturnValues).toBeUndefined();
  });

  test('incrementSendViewedCount: conflict retries preserve the exact command and token', async () => {
    const conflict = Object.assign(new Error('conflict'), { name: 'TransactionCanceledException',
      CancellationReasons: [{ Code: 'TransactionConflict' }] });
    ddbMock.on(TransactWriteCommand).rejectsOnce(conflict).resolves({});
    await store.incrementSendViewedCount('s1', 'q_a', 1);
    const calls = ddbMock.commandCalls(TransactWriteCommand);
    expect(calls).toHaveLength(2);
    expect(calls[0].args[0]).toBe(calls[1].args[0]);
    expect(calls[0].args[1].abortSignal).toBe(calls[1].args[1].abortSignal);
    ddbMock.reset();
    ddbMock.on(TransactWriteCommand).rejects(conflict);
    await expect(store.incrementSendViewedCount('s1', 'q_a', 1)).rejects.toThrow('conflict');
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(7);
    ddbMock.reset();
    ddbMock.on(TransactWriteCommand).rejects(Object.assign(new Error('invalid'), { name: 'ValidationException' }));
    await expect(store.incrementSendViewedCount('s1', 'q_a', 1)).rejects.toThrow('invalid');
    expect(ddbMock.commandCalls(TransactWriteCommand)).toHaveLength(1);
  });

  test('getSendViewedCount: small sends read one strong shard key', async () => {
    ddbMock.on(BatchGetCommand).resolves({
      Responses: { 'test-prefix-qurl-views': [{ qurl_id: '__send_view_count__s1#00', viewed_count: 1 }] },
    });
    await expect(store.getSendViewedCount('s1', 1)).resolves.toBe(1);
    const request = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input
      .RequestItems['test-prefix-qurl-views'];
    expect(request.ConsistentRead).toBe(true);
    expect(request.Keys).toEqual([{ qurl_id: '__send_view_count__s1#00' }]);
  });

  test('getSendViewedCount: invalid expectedCount falls back to the one-shard floor', async () => {
    ddbMock.on(BatchGetCommand).resolves({
      Responses: { 'test-prefix-qurl-views': [{ qurl_id: '__send_view_count__s1#00', viewed_count: 2 }] },
    });
    await expect(store.getSendViewedCount('s1', 0)).resolves.toBe(2);
    const request = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input
      .RequestItems['test-prefix-qurl-views'];
    expect(request.Keys).toEqual([{ qurl_id: '__send_view_count__s1#00' }]);
  });

  test('getSendViewedCount: expanded expectedCount still reads earlier one-shard writes', async () => {
    ddbMock.on(TransactWriteCommand).resolves({});
    await store.incrementSendViewedCount('s1', 'q_a', 1);
    const writtenKey = ddbMock.commandCalls(TransactWriteCommand)[0].args[0].input.TransactItems[0].Update.Key;
    expect(writtenKey).toEqual({ qurl_id: '__send_view_count__s1#00' });

    ddbMock.reset();
    ddbMock.on(BatchGetCommand).resolves({
      Responses: { 'test-prefix-qurl-views': [{ ...writtenKey, viewed_count: 1 }] },
    });

    await expect(store.getSendViewedCount('s1', 20000)).resolves.toBe(1);
    const request = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input
      .RequestItems['test-prefix-qurl-views'];
    expect(request.ConsistentRead).toBe(true);
    expect(request.Keys).toHaveLength(64);
    expect(request.Keys).toContainEqual(writtenKey);
  });

  test('getSendViewedCount: max-fanout sends read 64 strong shard keys and retry unprocessed shards once', async () => {
    let attempt = 0;
    ddbMock.on(BatchGetCommand).callsFake((input) => {
      attempt += 1;
      if (attempt === 1) {
        return Promise.resolve({
          Responses: {
            'test-prefix-qurl-views': [
              { qurl_id: '__send_view_count__s1#00', viewed_count: 3 },
              { qurl_id: '__send_view_count__s1#01', viewed_count: 2 },
              { qurl_id: '__send_view_count__s1#02', viewed_count: 0 },
            ],
          },
          UnprocessedKeys: { 'test-prefix-qurl-views': { Keys: input.RequestItems['test-prefix-qurl-views'].Keys.slice(63) } },
        });
      }
      return Promise.resolve({
        Responses: { 'test-prefix-qurl-views': [{ qurl_id: '__send_view_count__s1#63', viewed_count: 4 }] },
      });
    });
    await expect(store.getSendViewedCount('s1', 20000)).resolves.toBe(9);
    const first = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input;
    const request = first.RequestItems['test-prefix-qurl-views'];
    const keys = request.Keys;
    expect(request.ConsistentRead).toBe(true);
    expect(keys).toHaveLength(64);
    expect(keys[0].qurl_id).toBe('__send_view_count__s1#00');
    expect(keys[63].qurl_id).toBe('__send_view_count__s1#63');
    expect(ddbMock.commandCalls(BatchGetCommand)).toHaveLength(2);
    const retry = ddbMock.commandCalls(BatchGetCommand)[1].args[0].input
      .RequestItems['test-prefix-qurl-views'];
    expect(retry.ConsistentRead).toBe(true);
    expect(retry.Keys).toEqual([{ qurl_id: '__send_view_count__s1#63' }]);
  });

  test('getSendRenderedCount: strongly reads only the displayed floor', async () => {
    ddbMock.on(GetCommand).resolves({ Item: { last_rendered_count: 7, interaction_token: 'tok' } });
    await expect(store.getSendRenderedCount('s1')).resolves.toBe(7);
    const input = ddbMock.commandCalls(GetCommand)[0].args[0].input;
    expect(input).toEqual({
      TableName: 'test-prefix-qurl-send-configs',
      Key: { send_id: 's1' },
      ProjectionExpression: 'last_rendered_count',
      ConsistentRead: true,
    });

    ddbMock.reset();
    ddbMock.on(GetCommand).resolves({});
    await expect(store.getSendRenderedCount('missing')).resolves.toBeNull();
    await expect(store.getSendRenderedCount('')).resolves.toBeNull();
  });

  test('touchRenderedAt: failure-path debounce stamp — SETs last_rendered_at ONLY, no count, no condition', async () => {
    const before = Date.now();
    ddbMock.on(UpdateCommand).resolves({});
    await store.touchRenderedAt('s1');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toBe('SET last_rendered_at = :now');
    expect(input.UpdateExpression).not.toMatch(/last_rendered_count/);
    expect(input.ConditionExpression).toBeUndefined();
    const stamped = input.ExpressionAttributeValues[':now'];
    expect(stamped).toBeGreaterThanOrEqual(before);
    expect(stamped).toBeLessThanOrEqual(Date.now());
  });

  test('tryClaimRenderAttempt: conditionally stamps only when the shared attempt clock is stale', async () => {
    const before = Date.now();
    ddbMock.on(UpdateCommand).resolves({});
    await expect(store.tryClaimRenderAttempt('s1', before - 900)).resolves.toBe(true);
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.TableName).toBe('test-prefix-qurl-send-configs');
    expect(input.Key).toEqual({ send_id: 's1' });
    expect(input.UpdateExpression).toBe('SET last_rendered_at = :now');
    expect(input.ConditionExpression).toBe(
      'attribute_not_exists(last_rendered_at) OR last_rendered_at <= :cutoff',
    );
    expect(input.ExpressionAttributeValues[':cutoff']).toBe(before - 900);
    const stamped = input.ExpressionAttributeValues[':now'];
    expect(stamped).toBeGreaterThanOrEqual(before);
    expect(stamped).toBeLessThanOrEqual(Date.now());

    const ccfe = new Error('cond');
    ccfe.name = 'ConditionalCheckFailedException';
    ddbMock.reset();
    ddbMock.on(UpdateCommand).rejects(ccfe);
    await expect(store.tryClaimRenderAttempt('s1', Date.now())).resolves.toBe(false);

    ddbMock.reset();
    const boom = new Error('throughput');
    boom.name = 'ProvisionedThroughputExceededException';
    ddbMock.on(UpdateCommand).rejects(boom);
    await expect(store.tryClaimRenderAttempt('s1', Date.now())).rejects.toThrow('throughput');
    await expect(store.tryClaimRenderAttempt('', Date.now())).resolves.toBe(false);
  });

  test('markConfirmFastPathOff: idempotent new flag plus legacy compatibility write, no condition', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.markConfirmFastPathOff('s1');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toBe('SET confirm_fast_path_off = :t, confirm_terminal = :t');
    expect(input.ExpressionAttributeValues[':t']).toBe(true);
    expect(input.ConditionExpression).toBeUndefined(); // sticky kill-switch, no guard
  });

  test('saveSendConfirmState: send-time write SETs all present render fields', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', {
      interactionToken: 'tok-live', interactionAppId: 'app-1',
      expectedCount: 3, confirmBaseMsg: 'Sent to 3 users', confirmExpiresAt: 1234567890,
      viewedCount: 0,
    });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1' });
    expect(input.UpdateExpression).toMatch(/^SET /);
    const vals = Object.values(input.ExpressionAttributeValues);
    expect(vals).toEqual(expect.arrayContaining([
      `enc:v1:IV:TAG:${Buffer.from('tok-live').toString('hex')}`,
      'app-1', 3, 'Sent to 3 users', 1234567890, 0,
    ]));
    expect(vals).not.toContain('tok-live');
    for (const attr of ['interaction_token', 'interaction_app_id', 'expected_count', 'confirm_base_msg', 'confirm_expires_at', 'viewed_count']) {
      expect(input.UpdateExpression).toContain(attr);
    }
    const expectedCountPlaceholder = Object.entries(input.ExpressionAttributeValues)
      .find(([, val]) => val === 3)?.[0];
    expect(input.ConditionExpression).toBe(`attribute_not_exists(expected_count) OR expected_count <= ${expectedCountPlaceholder}`);
  });

  test('saveSendConfirmState: confirmed zero initializes the floor and large-send shard without resetting either', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', { expectedCount: 20000, viewedCount: 0 });
    const [config, shard] = ddbMock.commandCalls(UpdateCommand).map(call => call.args[0].input);
    expect(config.UpdateExpression).toContain('last_rendered_count = if_not_exists(last_rendered_count, :initial_floor)');
    expect(config.ExpressionAttributeValues[':initial_floor']).toBe(0);
    expect(shard.Key).toEqual({ qurl_id: '__send_view_count__s1#00' });
    expect(shard.UpdateExpression).toContain('viewed_count = if_not_exists(viewed_count, :zero)');
    ddbMock.reset();
    ddbMock.on(UpdateCommand).resolvesOnce({}).rejectsOnce(new Error('throttled'));
    await expect(store.saveSendConfirmState('s1', { expectedCount: 20000, viewedCount: 0 })).resolves.toBe(true);
  });

  test('saveSendConfirmState: partial /qurl-add re-persist updates ONLY the passed keys — NEVER nulls the live token', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', {
      expectedCount: 5, confirmBaseMsg: 'Sent to 5 users',
    });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toContain('expected_count');
    expect(input.UpdateExpression).toContain('confirm_base_msg');
    expect(input.UpdateExpression).not.toContain('interaction_token');
    expect(input.UpdateExpression).not.toContain('interaction_app_id');
    expect(input.UpdateExpression).not.toContain('confirm_expires_at');
    expect(input.UpdateExpression).not.toContain('viewed_count');
    expect(Object.values(input.ExpressionAttributeValues)).not.toContain(null);
    const expectedCountPlaceholder = Object.entries(input.ExpressionAttributeValues)
      .find(([, val]) => val === 5)?.[0];
    expect(input.ConditionExpression).toBe(`attribute_not_exists(expected_count) OR expected_count <= ${expectedCountPlaceholder}`);
  });

  test('saveSendConfirmState: caps oversized inline qurl_id cache to avoid DDB item-size blowup', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', {
      confirmQurlIds: Array.from({ length: 1001 }, (_, i) => `q_${i}`),
    });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toContain('confirm_qurl_ids');
    expect(Object.values(input.ExpressionAttributeValues)).toContainEqual([]);
  });

  test('saveSendConfirmState: token-only partial update has no expected_count monotonic condition', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', { interactionToken: 'tok-refresh' });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.UpdateExpression).toContain('interaction_token');
    expect(input.UpdateExpression).not.toContain('expected_count');
    expect(input.ConditionExpression).toBeUndefined();
  });

  test('saveSendConfirmState: stale lower expected_count condition miss is a quiet no-op', async () => {
    ddbMock.on(UpdateCommand).rejects(Object.assign(new Error('stale fanout'), {
      name: 'ConditionalCheckFailedException',
    }));
    await expect(store.saveSendConfirmState('s1', {
      expectedCount: 2,
      confirmBaseMsg: 'Sent to 2 users',
    })).resolves.toBe(false);

    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ConditionExpression).toMatch(/expected_count <= :v/);
  });

  test('saveSendConfirmState: no recognized field → no write at all (not an empty SET)', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.saveSendConfirmState('s1', {});
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
    await store.saveSendConfirmState('s1'); // no fields arg
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });

  test('getSendConfig: ownership check — returns undefined for wrong sender', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'owner', personal_message: 'secret', revoked_at: '2026-10-31T00:00:00Z' },
    });
    const result = await store.getSendConfig('s1', 'attacker');
    expect(result).toBeUndefined();
  });

  test('findSendsByQurlId: Queries qurl_id-index GSI with the qurl_id hash key', async () => {
    ddbMock.on(QueryCommand).resolves({
      Items: [{ send_id: 's1', recipient_discord_id: 'r1', qurl_id: 'q_aaaaaaaaaa1' }],
    });
    const rows = await store.findSendsByQurlId('q_aaaaaaaaaa1');
    expect(rows).toEqual([{ send_id: 's1', recipient_discord_id: 'r1', qurl_id: 'q_aaaaaaaaaa1' }]);
    const input = ddbMock.commandCalls(QueryCommand)[0].args[0].input;
    expect(input.IndexName).toBe('qurl_id-index');
    expect(input.KeyConditionExpression).toBe('qurl_id = :q');
    expect(input.ExpressionAttributeValues[':q']).toBe('q_aaaaaaaaaa1');
    expect(input.Limit).toBe(2);
  });

  test('findSendsByQurlId: returns [] without querying when qurlId is empty/missing', async () => {
    for (const bad of [undefined, '', null, 0]) {
      const rows = await store.findSendsByQurlId(bad);
      expect(rows).toEqual([]);
    }
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
  });

  test('getSendItems: projects qurl_id (load-bearing for the view-counter fast-path N)', async () => {
    ddbMock.on(QueryCommand).resolves({
      Items: [{
        send_id: 's1', sender_discord_id: 'owner',
        resource_id: 'res-1', recipient_discord_id: 'r1', qurl_id: 'q_aaaaaaaaaa1',
        dm_channel_id: 'c1', dm_message_id: 'm1', dm_status: 'sent',
      }],
    });
    const items = await store.getSendItems('s1', 'owner', { consistentRead: true });
    const query = ddbMock.commandCalls(QueryCommand)[0].args[0].input;
    expect(query.ConsistentRead).toBe(true);
    expect(items).toEqual([expect.objectContaining({
      resource_id: 'res-1', recipient_discord_id: 'r1', qurl_id: 'q_aaaaaaaaaa1',
    })]);
  });

  test('getSendItems: defaults to eventual consistency outside the revoke barrier path', async () => {
    ddbMock.on(QueryCommand).resolves({ Items: [] });

    await store.getSendItems('s1', 'owner');

    expect(ddbMock.commandCalls(QueryCommand)[0].args[0].input.ConsistentRead).toBe(false);
  });

  test('findSendsByQurlId: tolerates DDB returning Count>1 (consumer handles defensively)', async () => {
    ddbMock.on(QueryCommand).resolves({
      Items: [
        { send_id: 's1', recipient_discord_id: 'r1', qurl_id: 'q_x' },
        { send_id: 's2', recipient_discord_id: 'r2', qurl_id: 'q_x' },
      ],
    });
    const rows = await store.findSendsByQurlId('q_x');
    expect(rows).toHaveLength(2);
  });

  test('markExpiredDMEdited: conditional UpdateItem with attribute_not_exists(expired_edited_at)', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    const result = await store.markExpiredDMEdited('s1', 'rcpt');
    expect(result).toBe(true);
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
    expect(input.ConditionExpression).toBe('attribute_not_exists(expired_edited_at)');
    expect(input.UpdateExpression).toBe('SET expired_edited_at = :t');
    expect(typeof input.ExpressionAttributeValues[':t']).toBe('string');
  });

  test('markExpiredDMEdited: returns false on ConditionalCheckFailedException (already edited)', async () => {
    const ccfe = new Error('conditional');
    ccfe.name = 'ConditionalCheckFailedException';
    ddbMock.on(UpdateCommand).rejects(ccfe);
    const result = await store.markExpiredDMEdited('s1', 'rcpt');
    expect(result).toBe(false);
  });

  test('markExpiredDMEdited: rethrows non-CCFE errors (caller maps to 503/mark-error)', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('ProvisionedThroughputExceededException'));
    await expect(store.markExpiredDMEdited('s1', 'rcpt')).rejects.toThrow();
  });

  test('clearExpiredDMEdited: REMOVE expression on the same composite key', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.clearExpiredDMEdited('s1', 'rcpt');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
    expect(input.UpdateExpression).toBe('REMOVE expired_edited_at');
    expect(input.ConditionExpression).toBeUndefined();
  });

  test('clearExpiredDMEdited: rethrows DDB errors so caller can log + downgrade to 200', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('throttle'));
    await expect(store.clearExpiredDMEdited('s1', 'rcpt')).rejects.toThrow();
  });

  test('markConsumedDMEdited: conditional UpdateItem with attribute_not_exists(consumed_edited_at)', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    const result = await store.markConsumedDMEdited('s1', 'rcpt');
    expect(result).toBe(true);
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
    expect(input.ConditionExpression).toBe('attribute_not_exists(consumed_edited_at)');
    expect(input.UpdateExpression).toBe('SET consumed_edited_at = :t');
    expect(typeof input.ExpressionAttributeValues[':t']).toBe('string');
  });

  test('markConsumedDMEdited: returns false on ConditionalCheckFailedException (already flipped)', async () => {
    const ccfe = new Error('conditional');
    ccfe.name = 'ConditionalCheckFailedException';
    ddbMock.on(UpdateCommand).rejects(ccfe);
    const result = await store.markConsumedDMEdited('s1', 'rcpt');
    expect(result).toBe(false);
  });

  test('markConsumedDMEdited: rethrows non-CCFE errors (caller maps to a pre-marker transient)', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('ProvisionedThroughputExceededException'));
    await expect(store.markConsumedDMEdited('s1', 'rcpt')).rejects.toThrow();
  });

  test('clearConsumedDMEdited: REMOVE expression on the same composite key', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.clearConsumedDMEdited('s1', 'rcpt');
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.Key).toEqual({ send_id: 's1', recipient_discord_id: 'rcpt' });
    expect(input.UpdateExpression).toBe('REMOVE consumed_edited_at');
    expect(input.ConditionExpression).toBeUndefined();
  });

  test('clearConsumedDMEdited: rethrows DDB errors so caller can log it', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('throttle'));
    await expect(store.clearConsumedDMEdited('s1', 'rcpt')).rejects.toThrow();
  });

  test('isSendRevoked: returns true only after revocation is finalized', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', revoked_at: '2026-05-19T12:00:00Z' },
    });
    expect(await store.isSendRevoked('s1')).toBe(true);
  });

  test('isSendRevoked: returns false while revocation is pending, when state is absent, or when the row is missing', async () => {
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender', revoking_at: '2026-05-19T12:00:00Z' },
    });
    expect(await store.isSendRevoked('s1')).toBe(false);

    ddbMock.reset();
    ddbMock.on(GetCommand).resolves({
      Item: { send_id: 's1', sender_discord_id: 'sender' },
    });
    expect(await store.isSendRevoked('s1')).toBe(false);

    ddbMock.reset();
    ddbMock.on(GetCommand).resolves({});
    expect(await store.isSendRevoked('s1')).toBe(false);
  });

  test('isSendRevoked: returns false without querying when sendId is empty/missing', async () => {
    for (const bad of [undefined, '', null]) {
      expect(await store.isSendRevoked(bad)).toBe(false);
    }
    expect(ddbMock.commandCalls(GetCommand)).toHaveLength(0);
  });

  test.each(['guild-a', 'guild-b'])('getRecentSends scopes the sender history to %s before fanout', async (guildId) => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (input.IndexName) return Promise.resolve({ Items: [
        { send_id: 'a', guild_id: 'guild-a', created_at: '2026-10-31T01:00:00Z' },
        { send_id: 'b', guild_id: 'guild-b', created_at: '2026-10-31T00:00:00Z' },
        { send_id: 'legacy', created_at: '2026-10-30T00:00:00Z' },
      ] });
      return Promise.resolve({ Items: [{ recipient_discord_id: 'r1', dm_status: 'sent' }] });
    });
    ddbMock.on(GetCommand).resolves({});
    const expectedId = guildId === 'guild-a' ? 'a' : 'b';
    const result = await store.getRecentSends('sender', 5, guildId);
    expect(result.map(row => row.send_id)).toEqual([expectedId]);
    expect(ddbMock.commandCalls(GetCommand).map(call => call.args[0].input.Key.send_id)).toEqual([expectedId]);
  });

  test('getRecentSends continues past a page with only other-guild sends', async () => {
    ddbMock.on(QueryCommand).callsFake((input) => {
      if (!input.IndexName) return Promise.resolve({ Items: [{ recipient_discord_id: 'r1', dm_status: 'sent' }] });
      if (!input.ExclusiveStartKey) return Promise.resolve({
        Items: [{ send_id: 'other', guild_id: 'guild-a' }],
        LastEvaluatedKey: { send_id: 'other', recipient_discord_id: 'r1' },
      });
      return Promise.resolve({ Items: [{ send_id: 'mine', guild_id: 'guild-b' }] });
    });
    ddbMock.on(GetCommand).resolves({});
    const result = await store.getRecentSends('sender', 1, 'guild-b');
    expect(result.map(row => row.send_id)).toEqual(['mine']);
    expect(ddbMock.commandCalls(QueryCommand).filter(call => call.args[0].input.IndexName)).toHaveLength(2);
  });

  test.each([null, '', 1])('getRecentSends rejects an invalid explicit guild scope: %s', async (guildId) => {
    await expect(store.getRecentSends('sender', 5, guildId)).rejects.toThrow('guildId must be a non-empty string');
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
  });


});

describe('qurl views', () => {
  test('recordQurlView: conditional UpdateItem with MAX-merge + replay-protection clause + TTL refresh', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    const before = Math.floor(Date.now() / 1000);
    const result = await store.recordQurlView({
      qurlId: 'q_aaaaaaaaaa1', accessCount: 3, consumed: false, eventId: 'evt-1',
    });
    expect(result).toEqual({ result: 'recorded', firstView: true });
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.TableName).toBe('test-prefix-qurl-views');
    expect(input.Key).toEqual({ qurl_id: 'q_aaaaaaaaaa1' });
    expect(input.ConditionExpression).toBe(
      'attribute_not_exists(last_event_id) OR ('
      + 'last_event_id <> :eid AND ('
      + 'access_count < :n OR (access_count = :n AND #consumed = :false AND :c = :true)'
      + '))',
    );
    expect(input.UpdateExpression).toBe(
      'SET access_count = :n, #consumed = :c, last_event_id = :eid, last_updated = :now, expires_at = :exp',
    );
    expect(input.ExpressionAttributeNames).toEqual({ '#consumed': 'consumed' });
    expect(input.ExpressionAttributeValues).toEqual(expect.objectContaining({
      ':n': 3, ':c': false, ':eid': 'evt-1', ':false': false, ':true': true,
    }));
    expect(input.UpdateExpression).toMatch(/expires_at = :exp/);
    const THIRTY_DAYS = 30 * 24 * 60 * 60;
    expect(input.ExpressionAttributeValues[':exp']).toBeGreaterThanOrEqual(before + THIRTY_DAYS);
    expect(input.ExpressionAttributeValues[':exp']).toBeLessThanOrEqual(before + THIRTY_DAYS + 5);
    expect(input.ReturnValues).toBe('ALL_OLD');
  });

  test('recordQurlView: reports firstView from ALL_OLD access_count', async () => {
    const cases = [
      { response: {}, qurlId: 'q_new', accessCount: 2, eventId: 'evt-new', firstView: true },
      { response: { Attributes: { access_count: 0 } }, qurlId: 'q_zero', accessCount: 1, eventId: 'evt-zero', firstView: true },
      { response: { Attributes: { access_count: 1 } }, qurlId: 'q_repeat', accessCount: 2, eventId: 'evt-repeat', firstView: false },
      { response: { Attributes: { qurl_id: 'q_legacy', last_updated: 'legacy' } }, qurlId: 'q_legacy', accessCount: 1, eventId: 'evt-legacy', firstView: false },
    ];
    for (const c of cases) {
      ddbMock.reset();
      ddbMock.on(UpdateCommand).resolves(c.response);
      await expect(store.recordQurlView({
        qurlId: c.qurlId, accessCount: c.accessCount, consumed: false, eventId: c.eventId,
      })).resolves.toEqual({ result: 'recorded', firstView: c.firstView });
    }
    const input = ddbMock.commandCalls(UpdateCommand)[0].args[0].input;
    expect(input.ReturnValues).toBe('ALL_OLD');
  });

  test('recordQurlView: ConditionalCheckFailedException → "dedup" (replay path, NOT a failure)', async () => {
    const err = new Error('cond fail');
    err.name = 'ConditionalCheckFailedException';
    ddbMock.on(UpdateCommand).rejects(err);
    const result = await store.recordQurlView({
      qurlId: 'q_x', accessCount: 1, consumed: false, eventId: 'evt-1',
    });
    expect(result).toEqual({ result: 'dedup', firstView: false });
  });

  test('recordQurlView: rejects qurlId="" so an empty-id collision attractor never lands in DDB', async () => {
    await expect(
      store.recordQurlView({ qurlId: '', accessCount: 1, consumed: false, eventId: 'e' }),
    ).rejects.toThrow(/qurlId is required/);
  });

  test('recordQurlView: rejects non-positive or non-numeric accessCount', async () => {
    await expect(
      store.recordQurlView({ qurlId: 'q_x', accessCount: -1, consumed: false, eventId: 'e' }),
    ).rejects.toThrow(/positive/);
    await expect(
      store.recordQurlView({ qurlId: 'q_x', accessCount: 0, consumed: false, eventId: 'e' }),
    ).rejects.toThrow(/positive/);
    await expect(
      store.recordQurlView({ qurlId: 'q_x', accessCount: 'two', consumed: false, eventId: 'e' }),
    ).rejects.toThrow(/positive/);
  });

  test('recordQurlView: rejects missing eventId (replay protection requires a key)', async () => {
    await expect(
      store.recordQurlView({ qurlId: 'q_x', accessCount: 1, consumed: false }),
    ).rejects.toThrow(/eventId is required/);
  });

  test('getQurlViews: BatchGet for tracked ids, returns Map keyed on qurl_id', async () => {
    ddbMock.on(BatchGetCommand).resolves({
      Responses: {
        'test-prefix-qurl-views': [
          { qurl_id: 'q_a', access_count: 2, consumed: false },
          { qurl_id: 'q_b', access_count: 1, consumed: true },
        ],
      },
    });
    const views = await store.getQurlViews(['q_a', 'q_b', 'q_c']);
    expect(views.size).toBe(2);
    expect(views.get('q_a')).toEqual({ accessCount: 2, consumed: false });
    expect(views.get('q_b')).toEqual({ accessCount: 1, consumed: true });
    expect(views.get('q_c')).toBeUndefined();
    const keys = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input
      .RequestItems['test-prefix-qurl-views'].Keys;
    expect(keys).toEqual(expect.arrayContaining([
      { qurl_id: 'q_a' }, { qurl_id: 'q_b' }, { qurl_id: 'q_c' },
    ]));
  });

  test('getQurlViews: short-circuits to empty Map when called with empty or all-empty input', async () => {
    expect((await store.getQurlViews([])).size).toBe(0);
    expect((await store.getQurlViews(['', null, undefined])).size).toBe(0);
    expect(ddbMock.commandCalls(BatchGetCommand)).toHaveLength(0);
  });

  test('getQurlViews: de-dupes input ids before BatchGet', async () => {
    ddbMock.on(BatchGetCommand).resolves({ Responses: {} });
    await store.getQurlViews(['q_a', 'q_a', 'q_b']);
    const keys = ddbMock.commandCalls(BatchGetCommand)[0].args[0].input
      .RequestItems['test-prefix-qurl-views'].Keys;
    expect(keys).toHaveLength(2);
  });

  test('getQurlViews: stops retrying when unfinished keys succeed', async () => {
    let attempt = 0;
    ddbMock.on(BatchGetCommand).callsFake(() => {
      attempt++;
      if (attempt === 1) {
        return Promise.resolve({
          Responses: { 'test-prefix-qurl-views': [{ qurl_id: 'q_a', access_count: 1, consumed: false }] },
          UnprocessedKeys: { 'test-prefix-qurl-views': { Keys: [{ qurl_id: 'q_b' }] } },
        });
      }
      return Promise.resolve({
        Responses: { 'test-prefix-qurl-views': [{ qurl_id: 'q_b', access_count: 2, consumed: false }] },
      });
    });
    const views = await store.getQurlViews(['q_a', 'q_b']);
    expect(attempt).toBe(2);
    expect(views.size).toBe(2);
  });

  test.each([false, true])('getQurlViews: bounded backoff rejects incomplete snapshots (exhausted=%s)', async (exhausted) => {
    jest.useFakeTimers();
    const timeout = jest.spyOn(global, 'setTimeout');
    try {
      let attempt = 0;
      const requested = [];
      ddbMock.on(BatchGetCommand).callsFake((input) => {
        requested.push(input.RequestItems['test-prefix-qurl-views'].Keys);
        attempt++;
        return {
          Responses: { 'test-prefix-qurl-views': attempt === 1
            ? [{ qurl_id: 'q_a', access_count: 1 }]
            : (!exhausted && attempt === 4 ? [{ qurl_id: 'q_b', access_count: 2, consumed: true }] : []) },
          ...((exhausted || attempt < 4) ? {
            UnprocessedKeys: { 'test-prefix-qurl-views': { Keys: [{ qurl_id: 'q_b' }], ConsistentRead: true } },
          } : {}),
        };
      });
      const pending = store.getQurlViews(['q_a', 'q_b'], { consistentRead: true }).catch(error => error);
      await jest.runAllTimersAsync();
      const views = await pending;
      expect(attempt).toBe(4);
      expect(timeout.mock.calls.map(([, ms]) => ms)).toEqual([50, 100, 200]);
      expect(requested).toEqual([
        [{ qurl_id: 'q_a' }, { qurl_id: 'q_b' }],
        [{ qurl_id: 'q_b' }], [{ qurl_id: 'q_b' }], [{ qurl_id: 'q_b' }],
      ]);
      expect(ddbMock.commandCalls(BatchGetCommand)[3].args[0].input.RequestItems['test-prefix-qurl-views'].ConsistentRead).toBe(true);
      if (!exhausted) expect(views.get('q_a')).toEqual({ accessCount: 1, consumed: false });
      expect(logger.warn.mock.calls).toEqual(exhausted
        ? [['qurl view read retries exhausted', { unprocessed_keys: 1 }]] : []);
      if (exhausted) expect(views).toEqual(new Error('qurl view read incomplete after retries'));
      else expect(views.get('q_b')).toEqual({ accessCount: 2, consumed: true });
    } finally {
      timeout.mockRestore();
      jest.useRealTimers();
    }
  });


test('getQurlViews: retries once on UnprocessedKeys', async () => {
    let attempt = 0;
    ddbMock.on(BatchGetCommand).callsFake(() => {
      attempt++;
      if (attempt === 1) {
        return Promise.resolve({
          Responses: { 'test-prefix-qurl-views': [{ qurl_id: 'q_a', access_count: 1, consumed: false }] },
          UnprocessedKeys: { 'test-prefix-qurl-views': { Keys: [{ qurl_id: 'q_b' }] } },
        });
      }
      return Promise.resolve({
        Responses: { 'test-prefix-qurl-views': [{ qurl_id: 'q_b', access_count: 2, consumed: false }] },
      });
    });
    const views = await store.getQurlViews(['q_a', 'q_b']);
    expect(attempt).toBe(2);
    expect(views.size).toBe(2);
  });
});

describe('stats', () => {
  test('getStats: counts guild_configs and qurl_sends, paginating Select=COUNT', async () => {
    const pages = { 'test-prefix-guild-configs': 0, 'test-prefix-qurl-sends': 0 };
    ddbMock.on(ScanCommand).callsFake((input) => {
      pages[input.TableName] += 1;
      if (input.TableName === 'test-prefix-guild-configs') {
        return pages[input.TableName] === 1
          ? Promise.resolve({ Count: 75, LastEvaluatedKey: { guild_id: 'p1' } })
          : Promise.resolve({ Count: 50 });
      }
      return Promise.resolve({ Count: 7 });
    });

    const stats = await store.getStats();

    expect(stats).toEqual({ configuredGuilds: 125, totalSends: 7 });
  });
});

describe('healthCheck', () => {
  test('issues a single GetItem against guild_configs sentinel key', async () => {
    ddbMock.on(GetCommand).resolves({}); // sentinel key never exists
    const result = await store.healthCheck();
    expect(result).toEqual({ ok: true });
    const calls = ddbMock.commandCalls(GetCommand);
    expect(calls).toHaveLength(1);
    expect(calls[0].args[0].input.TableName).toBe('test-prefix-guild-configs');
    expect(calls[0].args[0].input.Key).toEqual({ guild_id: '__healthcheck__' });
  });

  test('does NOT touch any user-data table (no Scan, no leaderboard read)', async () => {
    ddbMock.on(GetCommand).resolves({});
    await store.healthCheck();
    expect(ddbMock.commandCalls(ScanCommand)).toHaveLength(0);
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(0);
  });

  test('throws when DDB is unreachable (so /health returns 503)', async () => {
    const netErr = new Error('ENOTFOUND dynamodb.us-east-2.amazonaws.com');
    netErr.name = 'NetworkingError';
    ddbMock.on(GetCommand).rejects(netErr);
    await expect(store.healthCheck()).rejects.toThrow(/ENOTFOUND/);
  });
});

describe('ddb-store boot-time DDB_TABLE_PREFIX validation', () => {
  const { spawnSync } = require('child_process');
  const path = require('path');
  const requirePath = JSON.stringify(path.resolve(__dirname, '..', 'src/store/ddb-store'));

  function spawnDdbStoreBoot(prefixValue) {
    const env = { ...process.env, JEST_WORKER_ID: '' };
    if (prefixValue === undefined) {
      delete env.DDB_TABLE_PREFIX;
    } else {
      env.DDB_TABLE_PREFIX = prefixValue;
    }
    return spawnSync(process.execPath, ['-e', `require(${requirePath})`], { env, encoding: 'utf8' });
  }

  test('throws when DDB_TABLE_PREFIX is unset', () => {
    const result = spawnDdbStoreBoot(undefined);
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/DDB_TABLE_PREFIX is required/);
    expect(result.stderr).toMatch(/sandbox/);
    expect(result.stderr).toMatch(/prod/);
  });

  test('throws when DDB_TABLE_PREFIX is empty-string (container-templating bug)', () => {
    const result = spawnDdbStoreBoot('');
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/DDB_TABLE_PREFIX is required/);
  });

  test('throws when DDB_TABLE_PREFIX is whitespace-only (container-templating bug)', () => {
    const result = spawnDdbStoreBoot('   ');
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/DDB_TABLE_PREFIX is required/);
  });

  test('boots cleanly when DDB_TABLE_PREFIX is set to a real value', () => {
    const result = spawnDdbStoreBoot('qurl-bot-discord-sandbox-');
    expect(result.status).toBe(0);
    expect(result.stderr).not.toMatch(/DDB_TABLE_PREFIX/);
  });

  test('throws when DDB_TABLE_PREFIX is missing the trailing dash', () => {
    const result = spawnDdbStoreBoot('qurl-bot-discord-sandbox');
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/must end with '-'/);
    expect(result.stderr).toMatch(/qurl-bot-discord-sandbox/);
    expect(result.stderr).toMatch(/qurl-sends/);
  });
});

describe('ddb-store boot-time AWS_REGION validation', () => {
  const { spawnSync } = require('child_process');
  const path = require('path');
  const requirePath = JSON.stringify(path.resolve(__dirname, '..', 'src/store/ddb-store'));

  function spawnDdbStoreBootWithRegion(regionValue) {
    const env = {
      ...process.env,
      JEST_WORKER_ID: '',
      DDB_TABLE_PREFIX: 'qurl-bot-discord-sandbox-', // unrelated guard must pass
    };
    if (regionValue === undefined) {
      delete env.AWS_REGION;
    } else {
      env.AWS_REGION = regionValue;
    }
    return spawnSync(process.execPath, ['-e', `require(${requirePath})`], { env, encoding: 'utf8' });
  }

  test('throws when AWS_REGION is unset', () => {
    const result = spawnDdbStoreBootWithRegion(undefined);
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/AWS_REGION is required/);
    expect(result.stderr).toMatch(/us-east-2/);
  });

  test('throws when AWS_REGION is empty-string', () => {
    const result = spawnDdbStoreBootWithRegion('');
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/AWS_REGION is required/);
  });

  test('throws when AWS_REGION is whitespace-only', () => {
    const result = spawnDdbStoreBootWithRegion('   ');
    expect(result.status).not.toBe(0);
    expect(result.stderr).toMatch(/AWS_REGION is required/);
  });

  test('boots cleanly when AWS_REGION is set', () => {
    const result = spawnDdbStoreBootWithRegion('us-west-2');
    expect(result.status).toBe(0);
    expect(result.stderr).not.toMatch(/AWS_REGION/);
  });
});

describe('revoke work deadline', () => {
  it('passes the same deadline through intent reads and writes', async () => {
    const signal = new AbortController().signal;
    ddbMock.on(GetCommand).resolves({ Item: { sender_discord_id: 'sender-1' } });
    ddbMock.on(UpdateCommand).resolves({});
    expect(await store.markSendRevoking('send-1', 'sender-1', { signal })).toBe(true);
    for (const call of ddbMock.calls()) expect(call.args[1]).toEqual({ abortSignal: signal });
  });

  it('stops before the next send metadata page when the deadline expires', async () => {
    const budget = new AbortController();
    ddbMock.on(QueryCommand).callsFake(() => {
      budget.abort();
      return { Items: [], LastEvaluatedKey: { send_id: 'send-1', recipient_discord_id: 'next' } };
    });
    await expect(store.getSendItems('send-1', 'sender-1', { consistentRead: true, signal: budget.signal })).rejects.toThrow();
    expect(ddbMock.commandCalls(QueryCommand)).toHaveLength(1);
    expect(ddbMock.commandCalls(QueryCommand)[0].args[1]).toEqual({ abortSignal: budget.signal });
  });

  it('does not start finalization after the deadline', async () => {
    const budget = new AbortController();
    budget.abort();
    await expect(store.markSendRevoked('send-1', 'sender-1', { signal: budget.signal })).rejects.toThrow();
    expect(ddbMock.calls()).toHaveLength(0);
  });
});


describe('authoritative link expiry persistence', () => {
  beforeEach(() => {
    ddbMock.on(PutCommand).resolves({});
    ddbMock.on(BatchWriteCommand).resolves({});
  });
  test('single and batch writes retain epoch seconds without replacing requested duration', async () => {
    const row = { sendId: 'expiry-send', senderDiscordId: 'sender', recipientDiscordId: 'recipient', resourceId: 'resource', resourceType: 'file', qurlLink: 'https://q.test/1', expiresIn: '24h', expiresAt: 1800000900 };
    await store.recordQURLSend(row);
    expect(ddbMock.commandCalls(PutCommand).at(-1).args[0].input.Item).toEqual({
      send_id: row.sendId, sender_discord_id: row.senderDiscordId, recipient_discord_id: row.recipientDiscordId,
      resource_id: row.resourceId, resource_type: row.resourceType, qurl_link: row.qurlLink,
      expires_at: row.expiresAt, expires_in: row.expiresIn, dm_status: 'pending', created_at: expect.any(String),
      channel_id: undefined, target_type: undefined, guild_sender_id: '[null,"sender"]',
    });
    await store.recordQURLSendBatch([row]);
    const request = ddbMock.commandCalls(BatchWriteCommand).at(-1).args[0].input;
    const item = Object.values(request.RequestItems)[0][0].PutRequest.Item;
    expect(item).toMatchObject({ expires_at: 1800000900, expires_in: '24h' });
  });
  test.each([null, '1800000900', NaN, Infinity, 1.5, 0, -1])('invalid expiry %s in a later chunk fails before any write', async expiresAt => {
    const sends = Array.from({ length: 26 }, (_, i) => ({ sendId: 'expiry-send', senderDiscordId: 'sender', recipientDiscordId: `recipient${i}`, resourceId: 'resource', resourceType: 'file', qurlLink: 'https://q.test/1', expiresIn: '24h', expiresAt: i === 25 ? expiresAt : 1800000900 }));
    await expect(store.recordQURLSendBatch(sends)).rejects.toThrow(/expiry/i);
    expect(ddbMock.calls()).toHaveLength(0);
  });
});


test('single send expiry validation runs before its write', async () => {
  await expect(store.recordQURLSend({ expiresAt: null })).rejects.toThrow(/expiry/i);
  expect(ddbMock.calls()).toHaveLength(0);
});


describe('sender count availability', () => {
  test('a missing aggregate is unknown, while a present zero is valid', async () => {
    ddbMock.on(BatchGetCommand).resolves({ Responses: {} });
    await expect(store.getSendViewedCount('missing', 20000)).rejects.toThrow('unavailable');
    ddbMock.on(BatchGetCommand).resolves({ Responses: { 'test-prefix-qurl-views': [{ viewed_count: 0 }] } });
    await expect(store.getSendViewedCount('s1', 20000)).resolves.toBe(0);
  });

  test.each([-1, 0.5, '3'])('a malformed shard is unknown (%s)', async count => {
    ddbMock.on(BatchGetCommand).resolves({ Responses: { 'test-prefix-qurl-views': [{ viewed_count: count }] } });
    await expect(store.getSendViewedCount('s1', 20000)).rejects.toThrow('invalid');
  });

  test('persistent unprocessed shard keys cannot return a partial sum', async () => {
    ddbMock.on(BatchGetCommand).resolves({ Responses: { 'test-prefix-qurl-views': [{ viewed_count: 1 }] },
      UnprocessedKeys: { 'test-prefix-qurl-views': { Keys: [{ qurl_id: '__send_view_count__s1#63' }] } } });
    await expect(store.getSendViewedCount('s1', 20000)).rejects.toThrow('incomplete');
    expect(ddbMock.commandCalls(BatchGetCommand)).toHaveLength(2);
  });
});

describe('connector webhook metadata', () => {
  it('reads the protected secret consistently without an API key', async () => {
    ddbMock.on(GetCommand).resolves({ Item: {
      guild_id: '__connector_webhook__', webhook_owner_id: 'usr_connector',
      webhook_id: 'wh_connector', webhook_secret: mockCiphertext('secret'),
    } });
    expect(await store.getConnectorWebhookBinding()).toEqual({
      ownerId: 'usr_connector', webhookId: 'wh_connector', webhookSecret: 'secret',
    });
    expect(ddbMock.commandCalls(GetCommand)[0].args[0].input.ConsistentRead).toBe(true);
  });
  it('allows absent metadata before the owner cutover', async () => {
    ddbMock.on(GetCommand).resolves({});
    expect(await store.getConnectorWebhookBinding()).toBeNull();
  });
  it.each([{ qurl_api_key: 'key' }, { qurl_api_key: '' }, { qurl_owner_id: null }, { qurl_owner_id: 'usr' }, { webhook_secret: '' }, { webhook_secret: 'plaintext' }])(
    'rejects invalid protected metadata: %j', async (invalid) => {
      ddbMock.on(GetCommand).resolves({ Item: {
        webhook_owner_id: 'usr_connector', webhook_id: 'wh_connector', webhook_secret: mockCiphertext('secret'), ...invalid,
      } });
      await expect(store.getConnectorWebhookBinding()).rejects.toThrow();
    },
  );
  it('rejects setup at the reserved metadata key', async () => {
    await expect(store.setGuildApiKey('__connector_webhook__', 'key', 'admin', 'paste', 'usr'))
      .rejects.toThrow('Reserved');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });
});

describe('live credentials never use the plaintext fallback (#190)', () => {
  test.each([
    ['interaction token', () => store.saveSendConfirmState('s1', { interactionToken: 'synthetic-live-secret' })],
    ['webhook subscription', () => store.setGuildWebhookSubscription('g1', {
      webhookId: 'wh1', webhookOwnerId: 'usr_o', webhookSecret: 'synthetic-live-secret',
    })],
    ['sibling webhook rotation', () => store.propagateGuildWebhookSubscription('usr_o', {
      webhookId: 'wh1', webhookSecret: 'synthetic-live-secret',
    })],
  ])('%s cannot persist when strict encryption fails', async (_label, write) => {
    ddbMock.on(ScanCommand).resolves({ Items: [
      { guild_id: 'g_sibling', webhook_id: 'wh_old', webhook_owner_id: 'usr_o' },
    ] });
    mockEncrypt.mockImplementationOnce(() => { throw new Error('KEY_ENCRYPTION_KEY is required'); });
    await expect(write()).rejects.toThrow('KEY_ENCRYPTION_KEY is required');
    expect(mockEncrypt).toHaveBeenCalledWith('synthetic-live-secret');
    expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
  });
});


describe('credential reference migration authority', () => {
  test('a changed legacy row leaves the migration closed', async () => {
    const prior = { ...config };
    Object.assign(config, { ENABLE_CREDENTIAL_LIFECYCLE: true, CREDENTIAL_CLEANUP_SCOPE: 'scope',
      QURL_API_KEY: 'global', QURL_WEBHOOK_SECRET: 'global-secret', DISCORD_CLIENT_ID: 'bot' });
    ddbMock.on(PutCommand).resolves({});
    ddbMock.on(ScanCommand).resolves({ Items: [{ guild_id: 'guild', webhook_id: 'wh', webhook_owner_id: 'owner' }] });
    ddbMock.on(GetCommand).resolves({});
    ddbMock.on(TransactWriteCommand).rejects(new Error('row changed'));
    try {
      await expect(store.migrateGuildWebhookReferences('scope', { allWritersAdopted: true })).rejects.toThrow('row changed');
      expect(ddbMock.commandCalls(UpdateCommand)).toHaveLength(0);
      expect(ddbMock.commandCalls(PutCommand)[0].args[0].input.Item.cleanup_state).toBe('migrating');
    } finally {
      for (const key of Object.keys(config)) if (!(key in prior)) delete config[key];
      Object.assign(config, prior);
    }
  });
  test('migration cannot infer fleet adoption', async () => {
    await expect(store.migrateGuildWebhookReferences('scope')).rejects.toThrow('Full fleet');
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });
});

describe('unstored minted credential retention', () => {
  test('keeps only encrypted credential material and durable recovery identity', async () => {
    ddbMock.on(PutCommand).resolves({});
    await store.enqueueUnstoredGuildCredential({ guildId: 'g', apiKey: 'new-key', keyId: 'key-id', ownerId: 'owner', uncertain: true });
    const job = ddbMock.commandCalls(PutCommand)[0].args[0].input.Item;
    expect(job).toMatchObject({ reason: 'uncertain_setup', qurl_api_key: mockCiphertext('new-key'), qurl_key_id: 'key-id', qurl_key_kind: 'dedicated' });
    expect(job.expires_at).toBeUndefined();
  });
  test('refuses to persist plaintext if encryption is unavailable', async () => {
    mockEncrypt.mockImplementationOnce(() => { throw new Error('KEK unavailable'); });
    await expect(store.enqueueUnstoredGuildCredential({ guildId: 'g', apiKey: 'new-key', keyId: 'key-id', ownerId: 'owner' })).rejects.toThrow('KEK');
    expect(ddbMock.commandCalls(PutCommand)).toHaveLength(0);
  });
});

describe('cleanup completion audit', () => {
  const job = { pk: 'JOB#1', sk: 'META', job_id: '1', attempts: 1, lease_token: 'lease', qurl_api_key: 'private-key' };
  test('only a confirmed durable completion emits the receipt', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    await store.finishCredentialCleanup(job, 'complete', 'cleanup_confirmed');
    expect(logger.audit).toHaveBeenCalledWith(AUDIT_EVENTS.CREDENTIAL_CLEANUP_RESULT,
      { stage: 'job', job_id: '1', outcome: 'complete', reason: 'cleanup_confirmed' });
    expect(JSON.stringify(logger.audit.mock.calls)).not.toContain('private-key');
  });
  test('a failed completion has no successful audit receipt', async () => {
    ddbMock.on(UpdateCommand).rejects(new Error('write failed'));
    await expect(store.finishCredentialCleanup(job, 'complete', 'cleanup_confirmed')).rejects.toThrow('write failed');
    expect(logger.audit).not.toHaveBeenCalled();
  });
  test('logging cannot undo a completed cleanup', async () => {
    ddbMock.on(UpdateCommand).resolves({});
    logger.audit.mockImplementationOnce(() => { throw new Error('logger failed'); });
    await expect(store.finishCredentialCleanup(job, 'complete', 'cleanup_confirmed')).resolves.toBe('complete');
  });
});
