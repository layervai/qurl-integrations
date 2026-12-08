// Local-only retry/capacity proof. No Discord or qURL API request is made.
const assert = require('node:assert/strict');
const { DynamoDBClient, CreateTableCommand, DeleteTableCommand } = require('@aws-sdk/client-dynamodb');
const { DynamoDBDocumentClient, PutCommand, UpdateCommand, GetCommand } = require('@aws-sdk/lib-dynamodb');
process.env.DDB_TABLE_PREFIX = `retry-proof-${require('node:crypto').randomUUID()}-`;
const endpoint = new URL(process.env.DDB_TEST_ENDPOINT);
assert(endpoint.protocol === 'http:' && endpoint.hostname === '127.0.0.1' && endpoint.port
  && !endpoint.username && !endpoint.password && endpoint.pathname === '/' && !endpoint.search && !endpoint.hash, 'Local loopback endpoint required');
process.env.AWS_ACCESS_KEY_ID = 'localretry';
process.env.AWS_SECRET_ACCESS_KEY = 'localretry';
delete process.env.AWS_SESSION_TOKEN;
delete process.env.AWS_PROFILE;
delete process.env.AWS_DEFAULT_PROFILE;
process.env.AWS_REGION = 'us-east-2';
const store = require('../src/store/ddb-store');
const client = new DynamoDBClient({ endpoint: process.env.DDB_TEST_ENDPOINT, region: 'us-east-2' });
const ddb = DynamoDBDocumentClient.from(client);
const configs = `${process.env.DDB_TABLE_PREFIX}qurl-send-configs`;
const sends = `${process.env.DDB_TABLE_PREFIX}qurl-sends`;
const created = [];
(async () => {
 try {
  for (const [TableName, range] of [[configs, false], [sends, true]]) {
   await client.send(new CreateTableCommand({ TableName, BillingMode: 'PAY_PER_REQUEST',
    KeySchema: [{ AttributeName: 'send_id', KeyType: 'HASH' }, ...(range ? [{ AttributeName: 'recipient_discord_id', KeyType: 'RANGE' }] : [])],
    AttributeDefinitions: [{ AttributeName: 'send_id', AttributeType: 'S' }, ...(range ? [{ AttributeName: 'recipient_discord_id', AttributeType: 'S' }] : [])] }));
   created.push(TableName);
  }
  await ddb.send(new PutCommand({ TableName: configs, Item: { send_id: 'send', sender_discord_id: 'sender', recipient_count: 0 } }));
  const row = { sendId: 'send', senderDiscordId: 'sender', recipientDiscordId: 'recipient', resourceId: 'resource', resourceType: 'file', expiresIn: '24h', expiresAt: Math.floor(Date.now() / 1000) + 3600, qurlId: 'old-link', qurlLink: 'https://synthetic.invalid/old' };
  const options = { requireSendConfigUnrevoked: true, maxRecipients: 2 };
  await store.recordQURLSendBatch([row], options);
  await ddb.send(new UpdateCommand({ TableName: sends, Key: { send_id: 'send', recipient_discord_id: 'recipient' }, UpdateExpression: 'SET dm_status = :failed', ExpressionAttributeValues: { ':failed': 'failed' } }));
  await assert.rejects(store.recordQURLSendBatch([{ ...row, qurlId: 'retry-link' }], options), { code: 'SEND_RECIPIENT_EXISTS' });
  const config = (await ddb.send(new GetCommand({ TableName: configs, Key: { send_id: 'send' }, ConsistentRead: true }))).Item;
  const saved = (await ddb.send(new GetCommand({ TableName: sends, Key: { send_id: 'send', recipient_discord_id: 'recipient' }, ConsistentRead: true }))).Item;
  assert.equal(config.recipient_count, 1);
  assert.equal(saved.qurl_id, 'old-link');
  assert.equal(saved.dm_status, 'failed');
  const snapshot = await store.getSendRecipient('send', 'recipient', 'sender');
  const retry = { ...row, retryOf: snapshot, retryClaimId: 'retry-claim' };
  await store.recordQURLSendBatch([retry, { ...row, recipientDiscordId: 'new-person', qurlId: 'new-link' }], options);
  const countAfter = (await ddb.send(new GetCommand({ TableName: configs, Key: { send_id: 'send' }, ConsistentRead: true }))).Item.recipient_count;
  assert.equal(countAfter, 2, 'Only the new person consumes capacity');
  const retried = await store.getSendRecipient('send', 'recipient', 'sender');
  assert.equal(retried.dm_status, 'pending');
  assert.equal(retried.qurl_id, 'old-link');
  assert.equal(retried.created_at, snapshot.created_at);
  await store.updateSendDMStatus('send', 'recipient', 'failed');
  await store.markSendDMDelivered('send', 'recipient', 'old-channel', 'old-message', 'older-claim');
  assert.equal((await store.getSendRecipient('send', 'recipient', 'sender')).dm_status, 'pending', 'Late delivery writes must not replace the retry claim');
  await store.markSendDMDelivered('send', 'recipient', 'new-channel', 'new-message', 'retry-claim');
  assert.equal((await store.getSendRecipient('send', 'recipient', 'sender')).dm_status, 'sent');
  await assert.rejects(store.recordQURLSendBatch([retry], options), { code: 'SEND_RECIPIENT_EXISTS' });
  await ddb.send(new UpdateCommand({ TableName: sends, Key: { send_id: 'send', recipient_discord_id: 'recipient' },
    UpdateExpression: 'SET dm_status = :failed', ExpressionAttributeValues: { ':failed': 'failed' } }));
  const contenders = await Promise.allSettled([store.recordQURLSendBatch([{ ...retry, retryClaimId: 'contender-a' }], options), store.recordQURLSendBatch([{ ...retry, retryClaimId: 'contender-b' }], options)]);
  assert.equal(contenders.filter(result => result.status === 'fulfilled').length, 1, 'Only one retry claims the failed row');
  await ddb.send(new UpdateCommand({ TableName: sends, Key: { send_id: 'send', recipient_discord_id: 'recipient' },
    UpdateExpression: 'SET dm_status = :failed', ExpressionAttributeValues: { ':failed': 'failed' } }));
  await ddb.send(new UpdateCommand({ TableName: configs, Key: { send_id: 'send' },
    UpdateExpression: 'SET revoking_at = :now', ExpressionAttributeValues: { ':now': 'test-revoke' } }));
  await assert.rejects(store.recordQURLSendBatch([retry], options), { code: 'SEND_CONFIG_REVOKED' });
  assert.equal((await store.getSendRecipient('send', 'recipient', 'sender')).dm_status, 'failed');
  console.log('PASS: exact saved-link retry, mixed new/retry count, at-capacity retry, single concurrent winner, stale claim and revoke fence; local tables deleted.');
 } finally {
  for (const TableName of created.reverse()) await client.send(new DeleteTableCommand({ TableName }));
  client.destroy(); await store.close();
 }
})().catch(err => { console.error(err); process.exitCode = 1; });
