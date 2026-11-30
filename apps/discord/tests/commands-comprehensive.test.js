

jest.mock('../src/config', () => ({
  QURL_API_KEY: 'test-api-key',
  QURL_ENDPOINT: 'https://api.test.local',
  CONNECTOR_URL: 'https://connector.test.local',
  GOOGLE_MAPS_API_KEY: 'test-google-key',
  MAP_COMMAND_ENABLED: false,
  DETECT_COMMAND_ENABLED: false,
  QURL_SEND_COOLDOWN_MS: 30000,
  QURL_DETECT_COOLDOWN_MS: 30000,
  QURL_SEND_MAX_RECIPIENTS: 50,
  BASE_URL: 'http://localhost:3000',
  GUILD_ID: 'guild-1',
  SHARD_ID: '0:1',
  isMultiTenant: false,
  isQurlSetupAvailable: false,
  isAuth0EmailConnectionRejected: false,
}));

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

const embedInstances = [];
jest.mock('discord.js', () => require('./helpers/discord-mock').buildDiscordMock(embedInstances));

const mockDb = {
  getLinkByDiscord: jest.fn(),
  getLinkedDiscordIds: jest.fn(() => new Set()),
  createPendingLink: jest.fn(),
  getLinkByGithub: jest.fn(),
  getContributions: jest.fn(() => []),
  getBadges: jest.fn(() => []),
  getStreak: jest.fn(() => null),
  getStats: jest.fn(() => ({
    linkedUsers: 5, totalContributions: 10, uniqueContributors: 3, byRepo: [],
  })),
  getTopContributors: jest.fn(() => []),
  recordQURLSend: jest.fn(),
  recordQURLSendBatch: jest.fn(),
  updateSendDMStatus: jest.fn(),
  getGuildApiKey: jest.fn().mockResolvedValue(null),
  setGuildApiKey: jest.fn().mockResolvedValue(undefined),
  getGuildConfigWithApiKey: jest.fn().mockResolvedValue(undefined),
  getRecentSends: jest.fn(() => []),
  getSendResourceIds: jest.fn(() => []),
  getSendItems: jest.fn(() => []),
  markSendRevoking: jest.fn().mockResolvedValue(true),
  markSendRevoked: jest.fn().mockResolvedValue(true),
  getSendConfig: jest.fn(),
  getSendRevocationState: jest.fn(),
  acknowledgeSendRevocation: jest.fn(),
  saveSendConfig: jest.fn(),
  forceLink: jest.fn(),
  hasMilestoneBeenAnnounced: jest.fn(() => false),
  recordMilestone: jest.fn(() => true),
  getContributionCount: jest.fn(() => 0),
  BADGE_INFO: {
    first_pr: { emoji: 'e', name: 'First PR', description: 'desc' },
  },
};
jest.mock('../src/store', () => mockDb);

const mockSendDM = jest.fn().mockResolvedValue(true);
jest.mock('../src/discord', () => ({
  assignContributorRole: jest.fn(),
  notifyPRMerge: jest.fn(),
  notifyBadgeEarned: jest.fn(),
  postGoodFirstIssue: jest.fn(),
  postReleaseAnnouncement: jest.fn(),
  postStarMilestone: jest.fn(),
  postToGitHubFeed: jest.fn(),
  sendDM: mockSendDM,
}));

const mockUploadToConnector = jest.fn();
const mockDownloadAndUpload = jest.fn();
const mockReUploadBuffer = jest.fn();
const mockMintLinks = jest.fn();
const mockUploadJsonToConnector = jest.fn();
const mockRevokeMintedLinks = jest.fn();
jest.mock('../src/connector', () => ({
  revokeMintedLinks: mockRevokeMintedLinks,
  uploadToConnector: mockUploadToConnector,
  downloadAndUpload: mockDownloadAndUpload,
  reUploadBuffer: mockReUploadBuffer,
  mintLinks: mockMintLinks,
  uploadJsonToConnector: mockUploadJsonToConnector,
}));

const mockCreateOneTimeLink = jest.fn();
const mockGetResourceStatus = jest.fn();
jest.mock('../src/qurl', () => ({
  getIdentity: jest.fn().mockResolvedValue({ owner_id: 'synthetic-owner', auth_type: 'api_key', api_key: { kind: 'api_key', scopes: ['qurl:read', 'qurl:write'] } }),
  createOneTimeLink: mockCreateOneTimeLink,
  getResourceStatus: mockGetResourceStatus,
}));

const { mockPlacesModule } = require('./helpers/places-mock');
jest.mock('../src/places', () => mockPlacesModule);

const mockCreateFlow = jest.fn().mockResolvedValue({ created: true, version: 1 });
const mockLoadFlow = jest.fn();
const mockDeleteFlow = jest.fn().mockResolvedValue({ deleted: true });
const mockTransitionFlow = jest.fn();
const mockSupersedeOrCreate = jest.fn().mockResolvedValue({ created: true, version: 1 });
jest.mock('../src/flow-state', () => ({
  createFlow: (...args) => mockCreateFlow(...args),
  loadFlow: (...args) => mockLoadFlow(...args),
  deleteFlow: (...args) => mockDeleteFlow(...args),
  transitionFlow: (...args) => mockTransitionFlow(...args),
  supersedeOrCreate: (...args) => mockSupersedeOrCreate(...args),
}));

jest.mock('../src/guild-webhook-link', () => ({
  linkGuildWebhookSubscription: jest.fn().mockResolvedValue({ ok: true, action: 'created' }),
  linkGuildWebhookSubscriptionForSetup: jest.fn().mockResolvedValue(true),
}));

const crypto = require('crypto');
const originalRandomBytes = crypto.randomBytes;
const MOCK_NONCE = 'deadbeef01234567';
crypto.randomBytes = jest.fn((size) => {
  if (size === 8) return Buffer.from(MOCK_NONCE, 'hex');
  return originalRandomBytes(size);
});
const originalRandomUUID = crypto.randomUUID;
crypto.randomUUID = jest.fn(() => 'mock-uuid-1234');

const { commands, handleCommand, registerCommands, _test } = require('../src/commands');
const {
  isGoogleMapsURL, sanitizeFilename, sanitizeMessage,
  isAllowedFileType, isOnCooldown, setCooldown, batchSettled, expiryToISO,
  sendCooldowns, handleAddRecipients,
} = _test;

const { makeInteraction: makeBaseInteraction } = require('./helpers/discord-mock');
function makeInteraction(overrides = {}) {
  return makeBaseInteraction({ guildId: 'guild-1', ...overrides });
}

afterAll(() => {
  crypto.randomBytes = originalRandomBytes;
  crypto.randomUUID = originalRandomUUID;
});

beforeEach(() => {
  jest.clearAllMocks();
  mockDb.markSendRevoked.mockReset();
  mockDb.markSendRevoked.mockResolvedValue(true);
  embedInstances.length = 0;
  sendCooldowns.clear();
});

const qurlCommand = commands.find(c => c.data.name === 'qurl');
const realQurlExecute = qurlCommand.execute;
function stubQurlExecute(impl) {
  qurlCommand.execute = jest.fn(impl);
  return qurlCommand.execute;
}
afterEach(() => {
  qurlCommand.execute = realQurlExecute;
});

describe('commands module exports', () => {
  it('exports commands array', () => {
    expect(Array.isArray(commands)).toBe(true);
    expect(commands.length).toBeGreaterThan(0);
  });

  it('exports handleCommand function', () => {
    expect(typeof handleCommand).toBe('function');
  });

  it('exports registerCommands function', () => {
    expect(typeof registerCommands).toBe('function');
  });
});

describe('registerCommands', () => {
  it('issues rest.put for the global commands endpoint when GUILD_ID is unset', async () => {
    const rest = {
      put: jest.fn().mockResolvedValue([]),
      get: jest.fn().mockResolvedValue([]),
    };
    await registerCommands({ rest, appId: 'app-123', guilds: new Map() });
    expect(rest.put).toHaveBeenCalled();
  });

  it('resolves the authenticated application when a resumed session has no READY metadata', async () => {
    const rest = { get: jest.fn().mockResolvedValue({ id: '1491271781716197426' }), put: jest.fn().mockResolvedValue([]) };
    expect(await registerCommands({ rest, appId: null })).toBe(true);
    expect(rest.get).toHaveBeenCalledWith('/oauth2/applications/@me', { signal: expect.any(AbortSignal) });
    expect(rest.put).toHaveBeenCalledWith(expect.stringContaining('/applications/1491271781716197426/'), expect.any(Object));
  });

  it.each([{}, { id: null }, { id: '../other-application' }])('does not register without a valid authenticated application: %j', async application => {
    const rest = { get: jest.fn().mockResolvedValue(application), put: jest.fn() };
    expect(await registerCommands({ rest, appId: null })).toBe(false);
    expect(require('../src/logger').error).toHaveBeenCalledWith('Failed to register commands', expect.objectContaining({ error: expect.any(String) }));
    expect(rest.put).not.toHaveBeenCalled();
  });

  it('does not register if authenticated application lookup fails', async () => {
    const rest = { get: jest.fn().mockRejectedValue(new Error('unavailable')), put: jest.fn() };
    expect(await registerCommands({ rest, appId: null })).toBe(false);
    expect(require('../src/logger').error).toHaveBeenCalledWith('Failed to register commands', expect.objectContaining({ error: expect.any(String) }));
    expect(rest.put).not.toHaveBeenCalled();
  });

  it('logs error when rest.put rejects', async () => {
    const logger = require('../src/logger');
    const rest = {
      put: jest.fn().mockRejectedValue(new Error('fail')),
      get: jest.fn().mockResolvedValue([]),
    };
    await registerCommands({ rest, appId: 'app-123', guilds: new Map() });
    expect(logger.error).toHaveBeenCalledWith(
      'Failed to register commands',
      expect.objectContaining({ error: 'fail' }),
    );
  });
});

describe('handleCommand', () => {
  it('ignores non-chat-input commands', async () => {
    const interaction = makeInteraction({
      isChatInputCommand: jest.fn(() => false),
      isAutocomplete: jest.fn(() => false),
    });
    await handleCommand(interaction);
    expect(interaction.reply).not.toHaveBeenCalled();
  });

  it('replies "no longer available" for unknown command names (stale-registration path)', async () => {
    const interaction = makeInteraction({
      commandName: 'nonexistent-cmd',
    });
    await handleCommand(interaction);
    expect(interaction.reply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringContaining('no longer available'),
      flags: 64,
    }));
  });

  it('handles errors gracefully when command throws and not deferred', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({ commandName: 'qurl' });

    await handleCommand(interaction);

    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining('error'), flags: 64 }),
    );
  });

  it('uses followUp when reply already sent', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({
      commandName: 'qurl',
      replied: true,
    });

    await handleCommand(interaction);

    expect(interaction.followUp).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining('error') }),
    );
  });

  it('uses followUp when deferred', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({
      commandName: 'qurl',
      deferred: true,
    });

    await handleCommand(interaction);

    expect(interaction.followUp).toHaveBeenCalled();
  });

  it('handles reply failure in error handler', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({
      commandName: 'qurl',
      reply: jest.fn().mockRejectedValue(new Error('cannot reply')),
    });

    await handleCommand(interaction);
    const logger = require('../src/logger');
    expect(logger.error).toHaveBeenCalled();
  });
});

describe('handleCommand — INTERACTION_HANDLED audit emission', () => {
  const { AUDIT_EVENTS } = require('../src/constants');
  let logger;

  beforeEach(() => {
    logger = require('../src/logger');
    logger.audit.mockClear();
  });

  it('emits success=true when command executes cleanly', async () => {
    stubQurlExecute(async () => {});
    const interaction = makeInteraction({ commandName: 'qurl' });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({
        command_name: 'qurl',
        success: true,
        failure_type: null,
        handler_duration_ms: expect.any(Number),
      }),
    );
  });

  it('emits failure_type=handler_error when execute() throws', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({ commandName: 'qurl' });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'qurl', success: false, failure_type: 'handler_error' }),
    );
  });

  it('emits failure_type=ack_timeout on Discord 10062 (Unknown interaction)', async () => {
    const ackErr = Object.assign(new Error('Unknown interaction'), { code: 10062 });
    stubQurlExecute(() => { throw ackErr; });
    const interaction = makeInteraction({ commandName: 'qurl' });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'qurl', success: false, failure_type: 'ack_timeout' }),
    );
  });

  it('emits failure_type=unknown_command for stale-registration path', async () => {
    const interaction = makeInteraction({ commandName: 'no-such-cmd' });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'no-such-cmd', success: false, failure_type: 'unknown_command' }),
    );
  });

  it('emits failure_type=unsupported_context when rejecting a DM invocation', async () => {
    const interaction = makeInteraction({ guildId: null });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'qurl', success: false, failure_type: 'unsupported_context' }),
    );
  });

  it('emits failure_type=reply_failed when stale-registration reply throws non-ack error', async () => {
    const interaction = makeInteraction({
      commandName: 'no-such-cmd',
      reply: jest.fn().mockRejectedValue(new Error('Missing Permissions')),
    });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'no-such-cmd', success: false, failure_type: 'reply_failed' }),
    );
  });

  it('emits failure_type=ack_timeout when stale-registration reply hits Discord 10062', async () => {
    const ackErr = Object.assign(new Error('Unknown interaction'), { code: 10062 });
    const interaction = makeInteraction({
      commandName: 'no-such-cmd',
      reply: jest.fn().mockRejectedValue(ackErr),
    });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'no-such-cmd', success: false, failure_type: 'ack_timeout' }),
    );
  });

  it.each([
    ['reply_failed', new Error('Missing Permissions')],
    ['ack_timeout', Object.assign(new Error('Unknown interaction'), { code: 10062 })],
  ])('emits failure_type=%s when the unsupported-context reply fails', async (failureType, error) => {
    const interaction = makeInteraction({
      guildId: null,
      reply: jest.fn().mockRejectedValue(error),
    });

    await handleCommand(interaction);

    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'qurl', success: false, failure_type: failureType }),
    );
  });

  it('preserves sub-millisecond handler_duration_ms (no BigInt-truncation regression)', async () => {
    const realHrtime = process.hrtime.bigint;
    let callCount = 0;
    process.hrtime.bigint = jest.fn(() => {
      callCount++;
      return callCount === 1 ? 0n : 500_000n;
    });
    try {
      const interaction = makeInteraction({ commandName: 'stats' });
      await handleCommand(interaction);
      const auditCalls = logger.audit.mock.calls.filter(
        c => c[0] === AUDIT_EVENTS.INTERACTION_HANDLED,
      );
      expect(auditCalls).toHaveLength(1);
      expect(auditCalls[0][1].handler_duration_ms).toBe(0.5);
    } finally {
      process.hrtime.bigint = realHrtime;
    }
  });

  it('emits INTERACTION_HANDLED EXACTLY ONCE across each failure scenario (cardinality lock)', async () => {
    logger = require('../src/logger');
    const scenarios = [
      ['success path', () => makeInteraction({ commandName: 'stats' })],
      ['handler_error', () => {
        const i = makeInteraction({ commandName: 'stats' });
        mockDb.getStats.mockImplementationOnce(() => { throw new Error('db crash'); });
        return i;
      }],
      ['unknown_command', () => makeInteraction({ commandName: 'no-such-cmd' })],
      ['reply_failed (stale-reg path)', () => makeInteraction({
        commandName: 'no-such-cmd',
        reply: jest.fn().mockRejectedValue(new Error('Missing Permissions')),
      })],
    ];
    for (const [name, mkInteraction] of scenarios) {
      logger.audit.mockClear();
      await handleCommand(mkInteraction());
      const interactionCalls = logger.audit.mock.calls.filter(
        c => c[0] === AUDIT_EVENTS.INTERACTION_HANDLED,
      );
      expect(interactionCalls).toHaveLength(1);
    }
  });

  it('preserves handler_error when execute throws AND followUp also throws non-ack', async () => {
    stubQurlExecute(() => { throw new Error('db crash'); });
    const interaction = makeInteraction({
      commandName: 'qurl',
      reply: jest.fn().mockRejectedValue(new Error('Missing Permissions')),
    });
    await handleCommand(interaction);
    expect(logger.audit).toHaveBeenCalledWith(
      AUDIT_EVENTS.INTERACTION_HANDLED,
      expect.objectContaining({ command_name: 'qurl', success: false, failure_type: 'handler_error' }),
    );
  });

  describe('isAckTimeoutError direct regex coverage', () => {
    const { isAckTimeoutError } = _test;
    test.each([
      ['discord.js DiscordAPIError code 10062', { code: 10062 }, true],
      ['exact bare message', new Error('Unknown interaction'), true],
      ['wrapped with RESTJSONError prefix', new Error('RESTJSONError: Unknown interaction'), true],
      ['discord.js DiscordAPIError[10062]: prefix shape (typical wrapped)', new Error('DiscordAPIError[10062]: Unknown interaction'), true],
      ['arbitrary class with numeric-bracket prefix', new Error('SomeApiError[42]: Unknown interaction'), true],
      ['wrapped with arbitrary class prefix', new Error('SomeWrapper: Unknown interaction'), true],
      ['rejected: trailing content (Discord type variant)', new Error('Unknown interaction type 5'), false],
      ['rejected: substring inside other message', new Error('Failed to handle Unknown interaction'), false],
      ['rejected: numeric .message', { message: 5 }, false],
      ['rejected: no message and no code', { foo: 'bar' }, false],
      ['rejected: null', null, false],
      ['rejected: undefined', undefined, false],
    ])('%s → %s', (_name, err, expected) => {
      expect(isAckTimeoutError(err)).toBe(expected);
    });
  });

  it('does not emit for autocomplete events (early-return path)', async () => {
    const interaction = makeInteraction({
      isChatInputCommand: jest.fn(() => false),
      isAutocomplete: jest.fn(() => true),
    });
    await handleCommand(interaction);
    const calls = logger.audit.mock.calls.filter(c => c[0] === AUDIT_EVENTS.INTERACTION_HANDLED);
    expect(calls).toHaveLength(0);
  });
});

describe('/qurl help subcommand', () => {
  async function renderHelp({ qurlOAuth, discordInstall, rejected = false }) {
    const config = require('../src/config');
    const originalQurlSetup = config.isQurlSetupAvailable;
    const originalDiscordInstall = config.isDiscordInstallConfigured;
    const originalRejected = config.isAuth0EmailConnectionRejected;
    config.isAuth0EmailConnectionRejected = rejected;
    config.isQurlSetupAvailable = qurlOAuth;
    config.isDiscordInstallConfigured = discordInstall;

    try {
      const cmd = commands.find(c => c.data.name === 'qurl');
      const interaction = makeInteraction({
        commandName: 'qurl',
        options: {
          ...makeInteraction().options,
          getSubcommand: jest.fn(() => 'help'),
        },
      });
      await cmd.execute(interaction);
      return interaction.reply.mock.calls[0][0].content;
    } finally {
      config.isQurlSetupAvailable = originalQurlSetup;
      config.isDiscordInstallConfigured = originalDiscordInstall;
      config.isAuth0EmailConnectionRejected = originalRejected;
    }
  }

  it.each([false, true])('describes verified status for OAuth=%s', async (qurlOAuth) => {
    const content = await renderHelp({ qurlOAuth, discordInstall: false });
    expect(content).toContain('`/qurl-admin status` — verify the saved key and show its prefix and scopes (admin only)');
    expect(content).not.toContain('check if qURL is configured');
  });

  it('replies with help text', async () => {
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'help'),
      },
    });

    await cmd.execute(interaction);

    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('qURL — Help'),
        flags: 64,
      }),
    );
  });

  it('includes the four help-text copy fixes', async () => {
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'help'),
      },
    });

    await cmd.execute(interaction);

    const { content } = interaction.reply.mock.calls[0][0];

    expect(content).toContain('https://layerv.ai');
    expect(content).toMatch(/self-destructs? on first access.*expiry elapses/);
    expect(content).toContain('protected resource');
    expect(content).toContain('access link');
    expect(content).not.toContain('GUILD_PRESENCES');
  });

  it('does not advertise Add to Discord when only qURL OAuth is configured', async () => {
    const content = await renderHelp({ qurlOAuth: true, discordInstall: false });

    expect(content).toContain('`/qurl-admin setup` — connect qURL via OAuth');
    expect(content).not.toContain('Adding the bot to a new server');
    expect(content).not.toContain('Add to Discord');
  });

  it('keeps legacy setup copy and no install CTA before qURL OAuth is configured', async () => {
    const content = await renderHelp({ qurlOAuth: false, discordInstall: false });

    expect(content).toContain('`/qurl-admin setup` — configure your API key');
    expect(content).not.toContain('connect qURL via OAuth');
    expect(content).not.toContain('Add to Discord');
  });

  it('does not advertise key paste when the configured authentication policy is rejected', async () => {
    const content = await renderHelp({ qurlOAuth: false, discordInstall: false, rejected: true });
    expect(content).toContain('setup is temporarily unavailable');
    expect(content).not.toContain('configure your API key');
  });

  it('advertises Add to Discord when the customer install flow is configured', async () => {
    const content = await renderHelp({ qurlOAuth: true, discordInstall: true });

    expect(content).toContain('Adding the bot to a new server');
    expect(content).toContain('Add to Discord');
  });
});

describe('/qurl revoke subcommand', () => {
  beforeEach(() => {
    mockSupersedeOrCreate.mockResolvedValue({ created: true, version: 1 });
  });

  it.each(['guild-a', 'guild-b'])('passes the current server to the multi-tenant revoke query: %s', async (guildId) => {
    const config = require('../src/config');
    config.isMultiTenant = true;
    mockDb.getRecentSends.mockReturnValue([]);
    try {
      const interaction = makeInteraction({
        guildId,
        options: { ...makeInteraction().options, getSubcommand: jest.fn(() => 'revoke') },
      });
      await commands.find(c => c.data.name === 'qurl').execute(interaction);
      expect(mockDb.getRecentSends).toHaveBeenCalledWith(interaction.user.id, 5, guildId);
    } finally {
      config.isMultiTenant = false;
    }
  });

  it('does not read an unscoped history for a multi-tenant direct message', async () => {
    const config = require('../src/config');
    config.isMultiTenant = true;
    try {
      const interaction = makeInteraction({
        guildId: null,
        options: { ...makeInteraction().options, getSubcommand: jest.fn(() => 'revoke') },
      });
      await commands.find(c => c.data.name === 'qurl').execute(interaction);
      expect(mockDb.getRecentSends).not.toHaveBeenCalled();
      expect(interaction.editReply).toHaveBeenCalledWith({ content: 'Use this command in a server.' });
    } finally {
      config.isMultiTenant = false;
    }
  });

  it('shows no recent sends message', async () => {
    mockDb.getRecentSends.mockReturnValue([]);
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining('No recent sends') }),
    );
    expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
  });

  it('opens a flow row and renders the select menu', async () => {
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).toHaveBeenCalledTimes(1);
    const args = mockSupersedeOrCreate.mock.calls[0][0];
    expect(args.stage).toBe('awaiting_revoke_select');
    expect(args.payload).toBeNull();
    expect(args.flow_id).toMatch(/^0:1#guild-1#ch-1#user-1$/);
    expect(args.ttl_seconds).toEqual(expect.any(Number));

    const menuCall = interaction.editReply.mock.calls.find(
      (c) => c[0]?.components?.length > 0,
    );
    expect(menuCall).toBeDefined();
    expect(menuCall[0].content).toMatch(/Select a send to revoke/);
  });

  it('labels an incomplete prior revoke as retryable in the menu', async () => {
    mockDb.getRecentSends.mockReturnValue([{
      send_id: 'send-pending',
      resource_type: 'file',
      target_type: 'user',
      recipient_count: 2,
      delivered_count: 2,
      expires_in: '24h',
      created_at: new Date().toISOString(),
      revocation_pending: true,
    }]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const menuCall = interaction.editReply.mock.calls.find(
      c => c[0]?.components?.length > 0,
    );
    const option = menuCall[0].components[0].components[0].addOptions.mock.calls[0][0][0];
    expect(option.description).toMatch(/^Retry ·/);
    expect(option.description.length).toBeLessThanOrEqual(100);
  });

  it('caps a retry description at Discord\'s 100-character option limit', async () => {
    mockDb.getRecentSends.mockReturnValue([{
      send_id: 'send-pending-long',
      resource_type: 'file',
      target_type: 'user',
      recipient_count: Number.MAX_SAFE_INTEGER,
      delivered_count: Number.MAX_SAFE_INTEGER,
      expires_in: 'x'.repeat(300),
      created_at: new Date().toISOString(),
      personal_message: 'y'.repeat(300),
      revocation_pending: true,
    }]);
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const menuCall = interaction.editReply.mock.calls.find(c => c[0]?.components?.length > 0);
    const option = menuCall[0].components[0].components[0].addOptions.mock.calls[0][0][0];
    expect(option.description).toHaveLength(100);
  });

  it('renders the menu when supersedeOrCreate claims the slot from a stale predecessor', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({ created: true, version: 1 });
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).toHaveBeenCalledTimes(1);
    const menuCall = interaction.editReply.mock.calls.find(
      (c) => c[0]?.components?.length > 0,
    );
    expect(menuCall).toBeDefined();
  });

  it('names a sibling setup-modal flow when revoke supersede cannot claim', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: { stage: 'awaiting_setup_modal', version: 1 },
    });
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const siblingCall = interaction.editReply.mock.calls.find(
      (c) => /qurl-admin setup/.test(c[0]?.content || ''),
    );
    expect(siblingCall).toBeDefined();
  });

  it('names a sibling setup-button flow when revoke supersede finds one in the channel', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: { stage: 'awaiting_setup_button', version: 1 },
    });
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const siblingCall = interaction.editReply.mock.calls.find(
      (c) => /qurl-admin setup.*button/.test(c[0]?.content || ''),
    );
    expect(siblingCall).toBeDefined();
  });

  it('falls through to generic error when the surviving row is at an unregistered stage', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: { stage: 'unknown_future_stage', version: 1 },
    });
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const errorCall = interaction.editReply.mock.calls.find(
      (c) => /Could not start a revoke session/.test(c[0]?.content || ''),
    );
    expect(errorCall).toBeDefined();
  });

  it('surfaces an error when supersedeOrCreate throws', async () => {
    mockSupersedeOrCreate.mockRejectedValueOnce(new Error('DDB throttle'));
    mockDb.getRecentSends.mockReturnValue([
      {
        send_id: 'send-1',
        resource_type: 'file',
        target_type: 'user',
        recipient_count: 1,
        delivered_count: 1,
        expires_in: '24h',
        created_at: new Date().toISOString(),
      },
    ]);

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeInteraction({
      commandName: 'qurl',
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'revoke'),
      },
    });

    await cmd.execute(interaction);

    const errorCall = interaction.editReply.mock.calls.find(
      (c) => /Could not start a revoke session/.test(c[0]?.content || ''),
    );
    expect(errorCall).toBeDefined();
  });
});

describe('handleRevokeSelect (dispatcher path)', () => {
  const { handleRevokeSelect } = require('../src/commands');

  function makeSelectInteraction(overrides = {}) {
    const interaction = {
      values: ['send-1'],
      user: { id: 'user-1' },
      guildId: 'guild-1',
      channelId: 'ch-1',
      // Real discord.js rejects a second acknowledgement; so does this double.
      update: jest.fn(async () => {
        if (interaction.update.mock.calls.length > 1) throw new Error('InteractionAlreadyReplied');
      }),
      editReply: jest.fn().mockResolvedValue(undefined),
      reply: jest.fn().mockResolvedValue(undefined),
      ...overrides,
    };
    return interaction;
  }

  beforeEach(() => {
    require('../src/commands')._test.revokingSendLocks.clear();
    mockDeleteFlow.mockResolvedValue({ deleted: true });
  });

  it('runs revoke when deleteFlow wins (deleted=true)', async () => {
    mockDb.getSendItems.mockReturnValue([
      { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
      { resource_id: 'res-2', recipient_discord_id: 'u-2', qurl_id: 'q_u_2' },
      { resource_id: 'res-3', recipient_discord_id: 'u-3', qurl_id: 'q_u_3' },
    ]);
    mockRevokeMintedLinks.mockResolvedValue(undefined);
    const interaction = makeSelectInteraction({ values: ['send-99'] });

    await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockDeleteFlow).toHaveBeenCalledWith(
      '0:1#guild-1#ch-1#user-1',
      { stage: 'awaiting_revoke_select', reason: 'terminal' },
    );
    expect(mockRevokeMintedLinks).toHaveBeenCalledTimes(3);
    expect(interaction.update).toHaveBeenCalledTimes(1);
    expect(interaction.update).toHaveBeenCalledWith({ content: "Revoking links... this can take a few minutes. If this message hasn't updated in 15 minutes, run `/qurl revoke` again.", components: [] });
    expect(interaction.update.mock.invocationCallOrder[0])
      .toBeLessThan(mockRevokeMintedLinks.mock.invocationCallOrder[0]);
    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining('3/3') }),
    );
  });

  it('replaces the progress message once when revoke fails before fan-out', async () => {
    const failure = new Error('DDB unavailable');
    mockDb.markSendRevoking.mockRejectedValueOnce(failure);
    const interaction = makeSelectInteraction();

    await expect(handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' })).resolves.toBeUndefined();
    expect(require('../src/logger').error).toHaveBeenCalledWith('Revoke select failed', {
      sendId: 'send-1', error: 'DDB unavailable',
    });

    expect(interaction.update).toHaveBeenCalledWith({ content: "Revoking links... this can take a few minutes. If this message hasn't updated in 15 minutes, run `/qurl revoke` again.", components: [] });
    expect(interaction.editReply).toHaveBeenCalledWith({
      content: 'Could not complete revocation. Run `/qurl revoke` to retry.',
      components: [],
    });
  });

  it('tells the user revocation is still running when it outlasts the result budget', async () => {
    jest.useFakeTimers();
    try {
      mockDb.getSendItems.mockReturnValue([
        { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
      ]);
      let finish;
      mockRevokeMintedLinks.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
      const interaction = makeSelectInteraction();

      const pending = handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
      await jest.advanceTimersByTimeAsync(13 * 60 * 1000);
      await expect(pending).resolves.toBeUndefined();

      expect(interaction.editReply).toHaveBeenCalledWith({
        content: 'Revocation is still running. Run `/qurl revoke` again in a few minutes to check the result.',
        components: [],
      });
      const duplicate = makeSelectInteraction();
      await handleRevokeSelect(duplicate, { flow_id: '0:2#guild-1#ch-1#user-1' });
      expect(duplicate.update).toHaveBeenCalledWith({
        content: 'Already revoking links for this send.', components: [],
      });
      expect(mockRevokeMintedLinks).toHaveBeenCalledTimes(1);
      finish();
      await jest.advanceTimersByTimeAsync(0);
      expect(require('../src/commands')._test.revokingSendLocks.has('user-1:send-1')).toBe(false);
    } finally {
      jest.useRealTimers();
    }
  });

  it('still revokes when the component acknowledgement fails', async () => {
    mockDb.getSendItems.mockReturnValue([
      { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
    ]);
    mockRevokeMintedLinks.mockResolvedValue(undefined);
    const interaction = makeSelectInteraction({
      update: jest.fn().mockRejectedValue(new Error('Unknown interaction')),
      editReply: jest.fn().mockRejectedValue(new Error('Unknown interaction')),
    });

    await expect(handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' })).resolves.toBeUndefined();

    expect(mockRevokeMintedLinks).toHaveBeenCalledWith('res-1', ['q_u_1'], expect.anything(), { signal: expect.any(AbortSignal) });
    expect(require('../src/logger').warn).toHaveBeenCalledWith(
      'Revoke select acknowledgement failed; revoking without a result message',
      { sendId: 'send-1', error: 'Unknown interaction' },
    );
  });

  it('skips revoke when deleteFlow loses the race (deleted=false)', async () => {
    mockDeleteFlow.mockResolvedValueOnce({ deleted: false });
    const interaction = makeSelectInteraction();

    await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
    expect(interaction.update).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('already processed'),
      }),
    );
  });

  it('updates with an error if apiKey resolution is no longer configured', async () => {
    mockDeleteFlow.mockResolvedValueOnce({ deleted: true });
    mockDb.getGuildApiKey = jest.fn().mockResolvedValue(null);
    const originalQurlApiKey = require('../src/config').QURL_API_KEY;
    require('../src/config').QURL_API_KEY = null;

    const interaction = makeSelectInteraction();
    try {
      await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

      expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
      expect(interaction.update).toHaveBeenCalledWith(
        expect.objectContaining({
          content: expect.stringContaining('no longer configured'),
        }),
      );
    } finally {
      require('../src/config').QURL_API_KEY = originalQurlApiKey;
    }
  });

  it('reports a partial revoke as an unconfirmed failure', async () => {
    mockDb.getSendItems.mockReturnValue([
      { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
      { resource_id: 'res-2', recipient_discord_id: 'u-2', qurl_id: 'q_u_2' },
    ]);
    mockRevokeMintedLinks
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('not found'));

    const interaction = makeSelectInteraction({ values: ['send-partial'] });
    await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining('1/2') }),
    );
  });

  it('reports successful DELETEs truthfully when the final revoked state write fails', async () => {
    mockDb.getSendItems.mockReturnValue([
      { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
    ]);
    mockRevokeMintedLinks.mockResolvedValue(undefined);
    mockDb.markSendRevoked.mockRejectedValueOnce(new Error('DDB finalize failed'));

    const interaction = makeSelectInteraction({ values: ['send-finalize-fail'] });
    await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(interaction.editReply).toHaveBeenCalledWith({
      content: expect.stringContaining('Revoked 1/1 user.'),
      components: [],
    });
    expect(interaction.editReply).toHaveBeenCalledWith({
      content: expect.stringContaining('could not save the final revocation state'),
      components: [],
    });
  });

  it('does not claim 0/0 success when the durable revoke barrier rejects the send', async () => {
    mockDb.markSendRevoking.mockResolvedValueOnce(false);
    const interaction = makeSelectInteraction({ values: ['foreign-or-finalized'] });

    await handleRevokeSelect(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({
      content: 'Could not verify this send for revocation. It may already be revoked or unavailable; run `/qurl revoke` to refresh.',
      components: [],
    });
  });

  it('retries a temporary DELETE failure and finalizes after the next selection', async () => {
    mockDb.getSendItems.mockReturnValue([
      { resource_id: 'res-1', recipient_discord_id: 'u-1', qurl_id: 'q_u_1' },
      { resource_id: 'res-2', recipient_discord_id: 'u-2', qurl_id: 'q_u_2' },
    ]);
    mockRevokeMintedLinks
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('temporary qURL 503'))
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined);

    const first = makeSelectInteraction({ values: ['send-retry'] });
    await handleRevokeSelect(first, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(first.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringContaining('Could not confirm revocation for 1 user'),
    }));
    expect(mockDb.markSendRevoked).not.toHaveBeenCalled();

    const second = makeSelectInteraction({ values: ['send-retry'] });
    await handleRevokeSelect(second, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(second.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringContaining('Revoked 2/2 users.'),
    }));
    expect(mockRevokeMintedLinks).toHaveBeenCalledTimes(4);
    expect(mockDb.markSendRevoked).toHaveBeenCalledWith('send-retry', 'user-1', { signal: expect.any(AbortSignal) });
  });
});

describe('/qurl-admin setup subcommand (legacy modal-paste path)', () => {
  const originalKEK = process.env.KEY_ENCRYPTION_KEY;
  const originalAuthDomain = process.env.AUTH0_DOMAIN;
  beforeAll(() => {
    process.env.KEY_ENCRYPTION_KEY = '0'.repeat(64);
    // Force the legacy path by clearing any Auth0 hints. The config
    // mock at the top of this file doesn't define AUTH0_* and we
    // rely on `config.isQurlSetupAvailable` being falsy.
    delete process.env.AUTH0_DOMAIN;
  });
  afterAll(() => {
    if (originalKEK === undefined) delete process.env.KEY_ENCRYPTION_KEY;
    else process.env.KEY_ENCRYPTION_KEY = originalKEK;
    if (originalAuthDomain === undefined) delete process.env.AUTH0_DOMAIN;
    else process.env.AUTH0_DOMAIN = originalAuthDomain;
  });
  beforeEach(() => {
    mockSupersedeOrCreate.mockResolvedValue({ created: true, version: 1 });
  });

  function makeSetupInteraction() {
    return makeInteraction({
      commandName: 'qurl',
      memberPermissions: { has: jest.fn().mockReturnValue(true) },
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'setup'),
      },
    });
  }

  it('opens a flow row + renders the configure button', async () => {
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();

    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).toHaveBeenCalledTimes(1);
    const args = mockSupersedeOrCreate.mock.calls[0][0];
    expect(args.stage).toBe('awaiting_setup_button');
    expect(args.payload).toBeNull();
    expect(args.flow_id).toBe('0:1#guild-1#ch-1#user-1');
    expect(args.ttl_seconds).toEqual(expect.any(Number));

    const buttonCall = interaction.editReply.mock.calls.find(
      (c) => c[0]?.components?.length > 0,
    );
    expect(buttonCall).toBeDefined();
    expect(buttonCall[0].content).toMatch(/Connect qURL to this server/);
  });

  it('refuses if KEK is not set', async () => {
    const savedKEK = process.env.KEY_ENCRYPTION_KEY;
    delete process.env.KEY_ENCRYPTION_KEY;
    try {
      const cmd = commands.find(c => c.data.name === 'qurl');
      const interaction = makeSetupInteraction();
      await cmd.execute(interaction);

      expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
      expect(interaction.reply).toHaveBeenCalledWith(
        expect.objectContaining({
          content: expect.stringContaining('KEY_ENCRYPTION_KEY'),
        }),
      );
    } finally {
      process.env.KEY_ENCRYPTION_KEY = savedKEK;
    }
  });

  it('blocks setup instead of falling back to API-key paste for a rejected connection', async () => {
    const config = require('../src/config');
    const originalRejected = config.isAuth0EmailConnectionRejected;
    config.isAuth0EmailConnectionRejected = true;
    try {
      const cmd = commands.find(c => c.data.name === 'qurl');
      const interaction = makeSetupInteraction();

      await cmd.execute(interaction);

      expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
      expect(interaction.reply).toHaveBeenCalledWith({
        content: expect.stringContaining('qURL setup is temporarily unavailable'),
        flags: 64,
      });
      expect(interaction.reply.mock.calls[0][0].content)
        .not.toContain('AUTH0_EMAIL_CONNECTION');
      const logger = require('../src/logger');
      expect(logger.warn).toHaveBeenCalledWith(
        'Refusing /qurl-admin setup: AUTH0_EMAIL_CONNECTION was rejected at boot',
      );
      expect(logger.error).not.toHaveBeenCalled();
    } finally {
      config.isAuth0EmailConnectionRejected = originalRejected;
    }
  });

  it('keeps /qurl send reachable while the connection policy is rejected', async () => {
    const config = require('../src/config');
    const originalRejected = config.isAuth0EmailConnectionRejected;
    config.isAuth0EmailConnectionRejected = true;
    try {
      const cmd = commands.find(c => c.data.name === 'qurl');
      const interaction = makeInteraction();

      await cmd.execute(interaction);

      // The send handler ran to its own input validation instead of the
      // setup-only policy block.
      expect(interaction.reply).toHaveBeenCalledWith({
        content: expect.stringContaining('Attachment is missing or malformed'),
        flags: 64,
      });
      expect(interaction.reply.mock.calls[0][0].content)
        .not.toContain('temporarily unavailable');
    } finally {
      config.isAuth0EmailConnectionRejected = originalRejected;
    }
  });

  it('refuses in DM context', async () => {
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    interaction.guildId = null;

    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('server, not in DMs'),
      }),
    );
  });

  it('refuses for non-admin users', async () => {
    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    interaction.memberPermissions = { has: jest.fn().mockReturnValue(false) };

    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('administrators'),
      }),
    );
  });

  it('renders the button when supersedeOrCreate claims the slot from a stale predecessor', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({ created: true, version: 1 });

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    await cmd.execute(interaction);

    expect(mockSupersedeOrCreate).toHaveBeenCalledTimes(1);
    const buttonCall = interaction.editReply.mock.calls.find(
      (c) => c[0]?.components?.length > 0,
    );
    expect(buttonCall).toBeDefined();
  });

  it('blocks with the modal-open message when a mid-modal flow is in progress', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: {
        flow_id: '0:1#guild-1#ch-1#user-1',
        stage: 'awaiting_setup_modal',
        version: 2,
      },
    });

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    await cmd.execute(interaction);

    const blockedCall = interaction.editReply.mock.calls.find(
      (c) => /already have a `\/qurl-admin setup` modal open/.test(c[0]?.content || ''),
    );
    expect(blockedCall).toBeDefined();
  });

  it('names the sibling revoke flow when supersede surfaces an in-flight revoke menu', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: {
        flow_id: '0:1#guild-1#ch-1#user-1',
        stage: 'awaiting_revoke_select',
        version: 1,
      },
    });

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    await cmd.execute(interaction);

    const revokeMentionCall = interaction.editReply.mock.calls.find(
      (c) => /\/qurl revoke.*menu open/.test(c[0]?.content || ''),
    );
    expect(revokeMentionCall).toBeDefined();
    const modalMsgCall = interaction.editReply.mock.calls.find(
      (c) => /modal open/.test(c[0]?.content || ''),
    );
    expect(modalMsgCall).toBeUndefined();
  });

  it('falls back to generic wording when surviving is null (vanished between collide and peek)', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: null,
    });

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    await cmd.execute(interaction);

    const genericCall = interaction.editReply.mock.calls.find(
      (c) => /Could not start a setup session/.test(c[0]?.content || ''),
    );
    expect(genericCall).toBeDefined();
  });

  it('falls back to generic wording when surviving stage has no registered siblingMessage', async () => {
    mockSupersedeOrCreate.mockResolvedValueOnce({
      created: false,
      surviving: {
        flow_id: '0:1#guild-1#ch-1#user-1',
        stage: 'awaiting_future_unregistered_stage',
        version: 1,
      },
    });

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();
    await cmd.execute(interaction);

    const genericCall = interaction.editReply.mock.calls.find(
      (c) => /Could not start a setup session/.test(c[0]?.content || ''),
    );
    expect(genericCall).toBeDefined();
  });

  it('surfaces a recoverable error when supersedeOrCreate throws', async () => {
    mockSupersedeOrCreate.mockRejectedValueOnce(new Error('DDB region timeout'));

    const cmd = commands.find(c => c.data.name === 'qurl');
    const interaction = makeSetupInteraction();

    await cmd.execute(interaction);

    const genericCall = interaction.editReply.mock.calls.find(
      (c) => /Could not start a setup session/.test(c[0]?.content || ''),
    );
    expect(genericCall).toBeDefined();
  });
});

describe('handleSetupButton (dispatcher path)', () => {
  const { handleSetupButton } = require('../src/commands');

  function makeButtonInteraction(overrides = {}) {
    return {
      user: { id: 'user-1' },
      guildId: 'guild-1',
      channelId: 'ch-1',
      showModal: jest.fn().mockResolvedValue(undefined),
      reply: jest.fn().mockResolvedValue(undefined),
      ...overrides,
    };
  }

  it('blocks a pre-restart setup button after the auth policy becomes rejected', async () => {
    const config = require('../src/config');
    const originalRejected = config.isAuth0EmailConnectionRejected;
    config.isAuth0EmailConnectionRejected = true;
    try {
      const interaction = makeButtonInteraction();

      await handleSetupButton(interaction, {
        flow_id: '0:1#guild-1#ch-1#user-1',
        row: { stage: 'awaiting_setup_button', version: 1 },
      });

      expect(mockTransitionFlow).not.toHaveBeenCalled();
      expect(interaction.showModal).not.toHaveBeenCalled();
      expect(interaction.reply).toHaveBeenCalledWith({
        content: expect.stringContaining('qURL setup is temporarily unavailable'),
        flags: 64,
      });
    } finally {
      config.isAuth0EmailConnectionRejected = originalRejected;
    }
  });

  it('transitions flow to awaiting_setup_modal + shows modal on success', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'success', version: 2 });
    const interaction = makeButtonInteraction();

    await handleSetupButton(interaction, {
      flow_id: '0:1#guild-1#ch-1#user-1',
      row: { stage: 'awaiting_setup_button', version: 1 },
    });

    const transitionArgs = mockTransitionFlow.mock.calls[0];
    expect(transitionArgs[0]).toBe('0:1#guild-1#ch-1#user-1');
    expect(transitionArgs[1]).toBe(1); // version
    expect(transitionArgs[2].stage_to).toBe('awaiting_setup_modal');
    expect(transitionArgs[2].terminal).toBe(false);
    const { SETUP_BUTTON_TTL_SECONDS, SETUP_MODAL_TTL_SECONDS } = _test;
    const nowSec = Math.floor(Date.now() / 1000);
    expect(transitionArgs[2].set_expires_at).toBeGreaterThan(nowSec + SETUP_MODAL_TTL_SECONDS - 50);
    expect(transitionArgs[2].set_expires_at).toBeLessThanOrEqual(nowSec + SETUP_MODAL_TTL_SECONDS);
    expect(transitionArgs[2].set_expires_at).toBeGreaterThan(nowSec + SETUP_BUTTON_TTL_SECONDS);
    expect(transitionArgs[2].payload).toBeUndefined();

    expect(interaction.showModal).toHaveBeenCalledTimes(1);
    expect(interaction.reply).not.toHaveBeenCalled();

    const { TextInputBuilder } = require('discord.js');
    const lastInputBuilder = TextInputBuilder.mock.results.at(-1).value;
    expect(lastInputBuilder.setMinLength).toHaveBeenCalledWith(28);
    expect(lastInputBuilder.setMaxLength).toHaveBeenCalledWith(64);
  });

  it('replies (no modal) on OCC conflict', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict', version: null });
    const interaction = makeButtonInteraction();

    await handleSetupButton(interaction, {
      flow_id: '0:1#guild-1#ch-1#user-1',
      row: { stage: 'awaiting_setup_button', version: 1 },
    });

    expect(interaction.showModal).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('Another setup attempt'),
      }),
    );
  });

  it('replies on not_found (TTL race)', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'not_found', version: null });
    const interaction = makeButtonInteraction();

    await handleSetupButton(interaction, {
      flow_id: '0:1#guild-1#ch-1#user-1',
      row: { stage: 'awaiting_setup_button', version: 1 },
    });

    expect(interaction.showModal).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('expired'),
      }),
    );
  });

  it('propagates throws from transitionFlow (caught by dispatcher safety net)', async () => {
    const ddbErr = new Error('DDB region timeout');
    mockTransitionFlow.mockRejectedValueOnce(ddbErr);
    const interaction = makeButtonInteraction();

    await expect(handleSetupButton(interaction, {
      flow_id: '0:1#guild-1#ch-1#user-1',
      row: { stage: 'awaiting_setup_button', version: 1 },
    })).rejects.toThrow('DDB region timeout');

    expect(interaction.showModal).not.toHaveBeenCalled();
    expect(interaction.reply).not.toHaveBeenCalled();
  });

  it('rolls back the flow row when showModal throws after transitionFlow committed', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'success', version: 2 });
    const showModalErr = new Error('Unknown interaction (token expired during ACK)');
    const interaction = makeButtonInteraction({
      showModal: jest.fn().mockRejectedValue(showModalErr),
    });

    await handleSetupButton(interaction, {
      flow_id: '0:1#guild-1#ch-1#user-1',
      row: { stage: 'awaiting_setup_button', version: 1 },
    });

    expect(interaction.showModal).toHaveBeenCalledTimes(1);
    expect(mockDeleteFlow).toHaveBeenCalledWith(
      '0:1#guild-1#ch-1#user-1',
      {
        stage: 'awaiting_setup_modal',
        reason: 'abort',
        expectedVersion: 2,
      },
    );
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('please run `/qurl-admin setup` again'),
      }),
    );
  });
});

describe('SETUP_API_KEY_REGEX shape', () => {
  const { SETUP_API_KEY_REGEX, SETUP_API_KEY_MIN_LENGTH, SETUP_API_KEY_MAX_LENGTH } = _test;

  test.each([
    'lv_live_abcdefghijklmnopqrstuvwxyz12',
    'lv_test_abcdefghijklmnopqrstuvwxyz12',
    'lv_live_aaaaaaaaaaaaaaaaaaaa',                          // exactly 20 chars in suffix
    'lv_test_AaBbCcDdEeFfGgHh-1234_5',                       // mixed-case + - + _
  ])('accepts %s', (key) => {
    expect(SETUP_API_KEY_REGEX.test(key)).toBe(true);
  });

  test.each([
    '',
    'live_abcdefghijklmnopqrstuvwxyz12',                     // missing lv_ prefix
    'lv_sandbox_abcdefghijklmnopqrstuvwxyz12',               // unknown family
    'lv_live_short',                                          // < 20-char suffix
    'lv_live_abcdefghijklmnopqrst!!!!!',                     // disallowed char
    'lv_live_abcdefghijklmnopqrstuvwxyz12 ',                 // trailing whitespace
    'LV_LIVE_abcdefghijklmnopqrstuvwxyz12',                  // wrong case on prefix
  ])('rejects %s', (key) => {
    expect(SETUP_API_KEY_REGEX.test(key)).toBe(false);
  });

  it('min/max length constants form a coherent lockstep with the regex', () => {
    expect(SETUP_API_KEY_MIN_LENGTH).toBe(28);
    expect(SETUP_API_KEY_MAX_LENGTH).toBeGreaterThan(SETUP_API_KEY_MIN_LENGTH);
    const atFloor = 'lv_live_' + 'a'.repeat(SETUP_API_KEY_MIN_LENGTH - 'lv_live_'.length);
    expect(atFloor.length).toBe(SETUP_API_KEY_MIN_LENGTH);
    expect(SETUP_API_KEY_REGEX.test(atFloor)).toBe(true);
  });
});

describe('handleSetupModal (dispatcher path)', () => {
  const { handleSetupModal } = require('../src/commands');
  const VALID_KEY = 'lv_live_abcdefghijklmnopqrstuvwxyz12';

  function makeModalInteraction(overrides = {}) {
    return {
      id: 'setup-modal-123',
      user: { id: 'user-1' },
      guildId: 'guild-1',
      channelId: 'ch-1',
      fields: {
        getTextInputValue: jest.fn(() => VALID_KEY),
      },
      deferReply: jest.fn().mockResolvedValue(undefined),
      editReply: jest.fn().mockResolvedValue(undefined),
      reply: jest.fn().mockResolvedValue(undefined),
      ...overrides,
    };
  }

  let originalFetch;
  beforeAll(() => {
    originalFetch = global.fetch;
  });
  beforeEach(() => {
    mockDeleteFlow.mockResolvedValue({ deleted: true });
    global.fetch = jest.fn().mockResolvedValue({ ok: true, status: 200,
      json: async () => ({ data: { owner_id: 'owner-verified', auth_type: 'api_key',
        api_key: { kind: 'api_key', scopes: ['qurl:read', 'qurl:write'] } } }),
    });
  });
  afterAll(() => {
    global.fetch = originalFetch;
  });

  it('blocks a pre-restart modal before validation or persistence when policy is rejected', async () => {
    const config = require('../src/config');
    const originalRejected = config.isAuth0EmailConnectionRejected;
    config.isAuth0EmailConnectionRejected = true;
    try {
      const interaction = makeModalInteraction();

      await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

      expect(mockDeleteFlow).not.toHaveBeenCalled();
      expect(global.fetch).not.toHaveBeenCalled();
      expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
      expect(interaction.reply).toHaveBeenCalledWith({
        content: expect.stringContaining('qURL setup is temporarily unavailable'),
        flags: 64,
      });
      expect(interaction.reply.mock.calls[0][0].content)
        .not.toContain('AUTH0_EMAIL_CONNECTION');
    } finally {
      config.isAuth0EmailConnectionRejected = originalRejected;
    }
  });

  it('refuses a pasted key from a different stored owner', async () => {
    mockDb.getGuildConfigWithApiKey.mockResolvedValueOnce({ qurl_owner_id: 'another-owner', qurl_api_key: 'saved' });
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('ownership could not be verified') });
  });

  it('reports a temporary identity outage without claiming an owner conflict', async () => {
    mockDb.getGuildConfigWithApiKey.mockResolvedValueOnce({ qurl_api_key: 'saved-key' });
    require('../src/qurl').getIdentity
      .mockResolvedValueOnce({ owner_id: 'synthetic-owner', auth_type: 'api_key', api_key: { kind: 'api_key', scopes: ['qurl:read', 'qurl:write'] } })
      .mockRejectedValueOnce(Object.assign(new Error('Unavailable'), { status: 503 }));
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('temporarily unavailable') });
  });

  it.each([
    { code: 'GUILD_SETUP_CHANGED' },
    { name: 'ConditionalCheckFailedException' },
  ])('asks for a retry after a concurrent setup change (%p)', async (failure) => {
    mockDb.setGuildApiKey.mockRejectedValueOnce(Object.assign(new Error('raced'), failure));
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    const content = interaction.editReply.mock.calls.at(-1)[0].content;
    expect(content).toContain('Server setup changed');
    expect(content).toContain('Run `/qurl setup` again');
    expect(content).not.toContain('contact the bot operator');
  });

  it.each([401, 403])('keeps a legacy saved-key rejection %s distinct from a bad submitted key', async (status) => {
    mockDb.getGuildConfigWithApiKey.mockResolvedValueOnce({ qurl_api_key: 'saved-key' });
    require('../src/qurl').getIdentity
      .mockResolvedValueOnce({ owner_id: 'synthetic-owner', auth_type: 'api_key', api_key: { kind: 'api_key', scopes: ['qurl:read', 'qurl:write'] } })
      .mockRejectedValueOnce(Object.assign(new Error('old key rejected'), { status }));
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.editReply.mock.calls.at(-1)[0].content).toContain('ownership could not be verified');
  });

  it('validates key + persists + replies success', async () => {
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockDeleteFlow).toHaveBeenCalledWith(
      '0:1#guild-1#ch-1#user-1',
      { stage: 'awaiting_setup_modal', reason: 'terminal' },
    );
    expect(global.fetch).not.toHaveBeenCalled();
    expect(require('../src/qurl').getIdentity).toHaveBeenCalledTimes(1);
    expect(require('../src/qurl').getIdentity).toHaveBeenCalledWith(VALID_KEY, 'guild-1');
    expect(mockDb.setGuildApiKey).toHaveBeenCalledWith(
      'guild-1', VALID_KEY, 'user-1', 'paste',
      { ownerId: 'synthetic-owner', expectedApiKey: null }, 'setup-modal-123'
    );
    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('qURL is now configured'),
      }),
    );
  });

  it('rejects a read-only key with an actionable setup message', async () => {
    require('../src/qurl').getIdentity.mockResolvedValueOnce({
      owner_id: 'owner-verified', auth_type: 'api_key',
      api_key: { kind: 'api_key', scopes: ['qurl:read'] },
    });
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({
      content: expect.stringContaining('read and write access'),
    });
  });

  it('distinguishes modal submissions that reuse a flow slot while preserving owner binding', async () => {
    const params = { flow_id: '0:1#guild-1#ch-1#user-1' };
    await handleSetupModal(makeModalInteraction({ id: 'setup-modal-first' }), params);
    await handleSetupModal(makeModalInteraction({ id: 'setup-modal-second' }), params);
    expect(mockDb.setGuildApiKey.mock.calls.map(call => call[5])).toEqual(['setup-modal-first', 'setup-modal-second']);
    expect(mockDb.setGuildApiKey.mock.calls.every(call => call[4]?.ownerId === 'synthetic-owner')).toBe(true);
    for (const id of ['setup-modal-first', 'setup-modal-second']) {
      expect(require('../src/logger').info).toHaveBeenCalledWith('Guild API key configured', expect.objectContaining({ setup_session_id: id }));
    }
  });

  it('skips work when deleteFlow loses dedup race', async () => {
    mockDeleteFlow.mockResolvedValueOnce({ deleted: false });
    const interaction = makeModalInteraction();

    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(global.fetch).not.toHaveBeenCalled();
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.reply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringMatching(/expired or was already processed/),
      }),
    );
  });

  it('rejects malformed API key with rerun hint', async () => {
    const interaction = makeModalInteraction({
      fields: { getTextInputValue: jest.fn(() => 'short-bad-key') },
    });

    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(global.fetch).not.toHaveBeenCalled();
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    const replyArg = interaction.reply.mock.calls.at(-1)[0];
    expect(replyArg.content).toContain('Invalid API key format');
    expect(replyArg.content).toContain('Run `/qurl-admin setup` again');
  });

  it.each([401, 403])('surfaces submitted-key rejection %s as invalid-key message', async (status) => {
    require('../src/qurl').getIdentity.mockRejectedValueOnce(Object.assign(new Error('rejected'), { status }));
    const interaction = makeModalInteraction();

    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    const replyArg = interaction.editReply.mock.calls.at(-1)[0];
    expect(replyArg.content).toContain('Double-check your key');
    expect(replyArg.content).not.toMatch(/format/);
    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('Invalid API key'),
      }),
    );
  });

  it('redacts network-error details from user-facing reply', async () => {
    require('../src/qurl').getIdentity.mockRejectedValueOnce(
      new Error('connect ECONNREFUSED 10.0.0.5:8080'),
    );
    const interaction = makeModalInteraction();

    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    const replyContent = interaction.editReply.mock.calls.at(-1)[0].content;
    expect(replyContent).not.toMatch(/10\.0\.0\.5/);
    expect(replyContent).not.toMatch(/ECONNREFUSED/);
    expect(replyContent).toContain('Could not validate key');
  });

  it('surfaces non-2xx non-401 as generic API error', async () => {
    require('../src/qurl').getIdentity.mockRejectedValueOnce(Object.assign(new Error('Unavailable'), { status: 503 }));
    const interaction = makeModalInteraction();

    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });

    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({
        content: expect.stringContaining('503'),
      }),
    );
  });

  it('keeps the saved key and shows partial success when view counting is not confirmed', async () => {
    const links = require('../src/guild-webhook-link');
    const { GUILD_WEBHOOK_PENDING_NOTICE } = require('../src/constants');
    links.linkGuildWebhookSubscriptionForSetup.mockResolvedValueOnce(false);
    const interaction = makeModalInteraction();
    await handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.setGuildApiKey).toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: `${_test.SETUP_SUCCESS_MSG}\n${GUILD_WEBHOOK_PENDING_NOTICE}`,
    }));
  });

  it('swallows Discord errors on the post-persist success reply', async () => {
    const interaction = makeModalInteraction();
    const { SETUP_SUCCESS_MSG } = _test;
    let successBranchInvoked = false;
    interaction.editReply = jest.fn().mockImplementation(async (arg) => {
      if (arg?.content === SETUP_SUCCESS_MSG) {
        successBranchInvoked = true;
        throw new Error('Unknown interaction (token expired)');
      }
      return undefined;
    });

    await expect(
      handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' })
    ).resolves.not.toThrow();

    expect(mockDb.setGuildApiKey).toHaveBeenCalled();
    expect(successBranchInvoked).toBe(true);
    expect(interaction.editReply).toHaveBeenCalledWith(
      expect.objectContaining({ content: SETUP_SUCCESS_MSG }),
    );
  });

  it('propagates deferReply throw after deleteFlow (flow row already gone, key never persisted)', async () => {
    const deferErr = new Error('Unknown interaction (token expired)');
    const interaction = makeModalInteraction({
      deferReply: jest.fn().mockRejectedValue(deferErr),
    });

    await expect(
      handleSetupModal(interaction, { flow_id: '0:1#guild-1#ch-1#user-1' })
    ).rejects.toThrow('Unknown interaction');

    expect(mockDeleteFlow).toHaveBeenCalledWith(
      '0:1#guild-1#ch-1#user-1',
      { stage: 'awaiting_setup_modal', reason: 'terminal' },
    );
    expect(global.fetch).not.toHaveBeenCalled();
    expect(mockDb.setGuildApiKey).not.toHaveBeenCalled();
  });
});

describe('MAP_COMMAND_ENABLED=false (flag-off behavior)', () => {
  const { mockSearchPlaces } = require('./helpers/places-mock');

  it('SETUP_SUCCESS_MSG omits /qurl map', () => {
    expect(_test.SETUP_SUCCESS_MSG).not.toContain('/qurl map');
    expect(_test.SETUP_SUCCESS_MSG).toContain('/qurl send');
  });

  it('/qurl help reply omits /qurl map references', async () => {
    const interaction = makeInteraction({
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'help'),
      },
    });
    await handleCommand(interaction);
    const replyArg = interaction.reply.mock.calls.find(([arg]) => typeof arg?.content === 'string')?.[0];
    expect(replyArg).toBeDefined();
    expect(replyArg.content).not.toContain('/qurl map');
    expect(replyArg.content).toContain('/qurl send');
    expect(replyArg.content).toContain('qURL — Help');
    expect(replyArg.content).toContain('Share files securely');
    expect(replyArg.content).not.toContain('Share resources securely');
  });

  it('dispatcher replies with QURL_MAP_DISABLED_REPLY for /qurl map (stale-client safety net)', async () => {
    const interaction = makeInteraction({
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'map'),
      },
    });
    await handleCommand(interaction);
    expect(interaction.reply).toHaveBeenCalledWith({
      content: _test.QURL_MAP_DISABLED_REPLY,
      flags: 64,
    });
    expect(interaction.deferReply).not.toHaveBeenCalled();
  });

  it('dispatcher replies with QURL_DETECT_DISABLED_REPLY for /qurl detect (stale-client safety net)', async () => {
    const interaction = makeInteraction({
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'detect'),
      },
    });
    await handleCommand(interaction);
    expect(interaction.reply).toHaveBeenCalledWith({
      content: _test.QURL_DETECT_DISABLED_REPLY,
      flags: 64,
    });
    expect(interaction.deferReply).not.toHaveBeenCalled();
  });

  it('autocomplete for /qurl map location does NOT call searchPlaces (Places quota safety)', async () => {
    mockSearchPlaces.mockClear();
    const interaction = makeInteraction({
      commandName: 'qurl',
      isAutocomplete: jest.fn(() => true),
      isChatInputCommand: jest.fn(() => false),
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'map'),
        getFocused: jest.fn(() => ({ name: 'location', value: 'Eiffel Tower' })),
      },
    });
    await handleCommand(interaction);
    expect(interaction.respond).toHaveBeenCalledWith([]);
    expect(mockSearchPlaces).not.toHaveBeenCalled();
  });

  it('dispatcher replies with rename hint for stale `/qurl file` submissions (post-rename to /qurl send)', async () => {
    const interaction = makeInteraction({
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'file'),
      },
    });
    await handleCommand(interaction);
    expect(interaction.reply).toHaveBeenCalledWith({
      content: expect.stringMatching(/`\/qurl file` has been renamed to `\/qurl send`/),
      flags: 64,
    });
    expect(interaction.deferReply).not.toHaveBeenCalled();
  });

  it('stale /qurl map in an unconfigured guild hits disabled reply BEFORE the API-key gate (routing order)', async () => {
    const configMock = require('../src/config');
    const origQurlApiKey = configMock.QURL_API_KEY;
    configMock.QURL_API_KEY = '';
    mockDb.getGuildApiKey.mockResolvedValueOnce(null);
    try {
      const interaction = makeInteraction({
        options: {
          ...makeInteraction().options,
          getSubcommand: jest.fn(() => 'map'),
        },
      });
      await handleCommand(interaction);
      const allReplies = interaction.reply.mock.calls.map(([arg]) => arg?.content || '');
      expect(allReplies).toEqual([_test.QURL_MAP_DISABLED_REPLY]);
    } finally {
      configMock.QURL_API_KEY = origQurlApiKey;
    }
  });
});

describe('autocomplete handling', () => {
  it('routes autocomplete to handleAutocomplete (responds with empty for non-/qurl/map/location focuses)', async () => {
    const interaction = makeInteraction({
      commandName: 'qurl',
      isAutocomplete: jest.fn(() => true),
      isChatInputCommand: jest.fn(() => false),
      options: {
        ...makeInteraction().options,
        getSubcommand: jest.fn(() => 'help'),
        getFocused: jest.fn(() => ({ name: 'location', value: 'test query' })),
      },
      user: { id: 'autocomplete-user', username: 'TestUser' },
    });
    await handleCommand(interaction);

    expect(interaction.respond).toHaveBeenCalledWith([]);
  });
});


describe('owner-only unconfirmed revoke recovery', () => {
  const sendId = '12345678-1234-1234-1234-123456789abc';
  function recovery(action = 'inspect', id = sendId) {
    const interaction = makeInteraction();
    interaction.options.getSubcommand.mockReturnValue('revoke');
    interaction.options.getString.mockImplementation(name => name === 'send-id' ? id : name === 'action' ? action : null);
    return interaction;
  }
  beforeEach(() => {
    jest.clearAllMocks();
    mockDb.getSendRevocationState.mockResolvedValue({ send_id: sendId, sender_discord_id: 'user-1', revoking_at: 'time' });
    mockDb.acknowledgeSendRevocation.mockResolvedValue(true);
    mockSupersedeOrCreate.mockResolvedValue({ created: true });
  });

  it('inspects without a working API key or any deletion', async () => {
    const config = require('../src/config');
    const prior = config.QURL_API_KEY;
    config.QURL_API_KEY = null;
    try {
      const interaction = recovery();
      await handleCommand(interaction);
      expect(mockDb.getGuildApiKey).not.toHaveBeenCalled();
      expect(mockDb.getSendRevocationState).toHaveBeenCalledWith(sendId, 'user-1');
      expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('Deletion is not confirmed.') });
      expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
    } finally { config.QURL_API_KEY = prior; }
  });

  it('acknowledges explicitly without claiming deletion or clearing the barrier', async () => {
    const interaction = recovery('acknowledge');
    await _test.handleRevoke(interaction, null);
    expect(mockDb.acknowledgeSendRevocation).toHaveBeenCalledWith(sendId, 'user-1');
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('Links may still allow access.') });
    expect(interaction.editReply.mock.calls[0][0].content).toContain('Add Recipients stays blocked.');
    expect(mockDb.markSendRevoked).not.toHaveBeenCalled();
    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
  });

  it('does not disclose or mutate an unavailable or foreign send', async () => {
    mockDb.getSendRevocationState.mockResolvedValueOnce(undefined);
    const interaction = recovery('acknowledge');
    await _test.handleRevoke(interaction, null);
    expect(mockDb.acknowledgeSendRevocation).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({ content: 'This send is unavailable to you.' });
  });

  it('reports an existing acknowledgement without another write or deletion claim', async () => {
    mockDb.getSendRevocationState.mockResolvedValueOnce({ revoke_acknowledged_at: 'time', revoking_at: 'time' });
    const interaction = recovery('acknowledge');
    await _test.handleRevoke(interaction, null);
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('already acknowledged. Deletion is not confirmed.') });
    expect(mockDb.acknowledgeSendRevocation).not.toHaveBeenCalled();
    expect(mockDb.markSendRevoked).not.toHaveBeenCalled();
  });

  it('finishes the deferred reply when direct inspection fails', async () => {
    mockDb.getSendRevocationState.mockRejectedValueOnce(new Error('storage unavailable'));
    const interaction = recovery('inspect');
    await _test.handleRevoke(interaction, null);
    expect(interaction.editReply).toHaveBeenCalledWith({ content: 'Could not read this send. Please try `/qurl revoke` again.' });
    expect(mockDb.acknowledgeSendRevocation).not.toHaveBeenCalled();
  });

  it('finishes the deferred reply without claiming success when acknowledgement storage fails', async () => {
    mockDb.acknowledgeSendRevocation.mockRejectedValueOnce(new Error('response lost'));
    const interaction = recovery('acknowledge');
    await _test.handleRevoke(interaction, null);
    expect(interaction.editReply).toHaveBeenCalledWith({ content: 'Could not confirm acknowledgement. Inspect this send or try `/qurl revoke` again.' });
    expect(mockDb.markSendRevoked).not.toHaveBeenCalled();
  });

  it('reports a lost acknowledgement condition without success', async () => {
    mockDb.acknowledgeSendRevocation.mockResolvedValueOnce(false);
    const interaction = recovery('acknowledge');
    await _test.handleRevoke(interaction, null);
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('No acknowledgement was recorded.') });
  });

  it('retries an acknowledged send through the normal deduplicated select flow', async () => {
    mockDb.getSendRevocationState.mockResolvedValueOnce({ revoke_acknowledged_at: 'time', revoking_at: 'time' });
    const interaction = recovery('retry');
    await _test.handleRevoke(interaction, 'test-key');
    expect(mockSupersedeOrCreate).toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith(expect.objectContaining({ components: expect.any(Array) }));
    expect(mockDb.getRecentSends).not.toHaveBeenCalled();
    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
    mockDeleteFlow.mockResolvedValueOnce({ deleted: true });
    mockDb.getGuildApiKey.mockResolvedValueOnce('current-guild-key');
    mockDb.getSendItems.mockResolvedValueOnce([
      { resource_id: 'retry-resource', recipient_discord_id: 'recipient', qurl_id: 'retry-qurl' },
    ]);
    mockRevokeMintedLinks.mockResolvedValueOnce(undefined);
    const selected = {
      values: [sendId], user: { id: 'user-1' }, guildId: 'guild-1', channelId: 'ch-1',
      update: jest.fn().mockResolvedValue(undefined), editReply: jest.fn().mockResolvedValue(undefined),
      reply: jest.fn().mockResolvedValue(undefined),
    };
    await require('../src/commands').handleRevokeSelect(selected, { flow_id: '0:1#guild-1#ch-1#user-1' });
    expect(mockDb.markSendRevoking).toHaveBeenCalledWith(sendId, 'user-1', expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(mockRevokeMintedLinks).toHaveBeenCalledTimes(1);
    expect(mockDb.markSendRevoked).toHaveBeenCalledWith(sendId, 'user-1', expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(selected.editReply).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('1/1') }));
  });

  it.each([['inspect', null], [null, null]])('finishes the deferred reply when recent state reads fail (%s)', async (action, id) => {
    mockDb.getRecentSends.mockRejectedValueOnce(new Error('config reads remain incomplete'));
    const interaction = recovery(action, id);
    await _test.handleRevoke(interaction, 'test-key');
    expect(interaction.deferReply).toHaveBeenCalledWith({ flags: 64 });
    expect(interaction.editReply).toHaveBeenCalledWith({ content: 'Could not load recent sends. Please try `/qurl revoke` again.' });
    expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
  });

  it('retry still requires a key', async () => {
    const interaction = recovery('retry');
    await _test.handleRevoke(interaction, null);
    expect(interaction.reply).toHaveBeenCalledWith({ content: 'qURL API key is not configured.', flags: 64 });
    expect(mockDb.getSendRevocationState).not.toHaveBeenCalled();
  });

  it.each([['acknowledge', 'bad-id'], ['bad-action', sendId], ['acknowledge', null]])('rejects invalid recovery %s/%s before a read', async (action, id) => {
    const interaction = recovery(action, id);
    await _test.handleRevoke(interaction, null);
    expect(interaction.reply).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('valid send ID') }));
    expect(mockDb.getSendRevocationState).not.toHaveBeenCalled();
  });

  it('acknowledgement alone blocks Add Recipients even if the pending marker is absent', async () => {
    mockDb.getSendConfig.mockResolvedValueOnce({ revoke_acknowledged_at: 'time' });
    const result = await handleAddRecipients(sendId, new Map(), makeInteraction(), 'test-key');
    expect(result.msg).toContain('deletion was acknowledged');
    expect(result.msg).toContain(`send-id:${sendId} action:retry`);
    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
  });

  it('normalizes pasted uppercase IDs before owner lookup', async () => {
    await _test.handleRevoke(recovery('inspect', sendId.toUpperCase()), null);
    expect(mockDb.getSendRevocationState).toHaveBeenCalledWith(sendId, 'user-1');
  });

  it.each([
    [{ revoked_at: 'time' }, 'Deletion confirmed.'],
    [{ revoke_acknowledged_at: 'time' }, 'Acknowledged and hidden'],
    [{}, 'No revocation has been requested.'],
    [{ initial_persistence_pending: true }, 'Initial recipient preparation is incomplete.'],
    [{ initial_persistence_pending: false }, 'Initial recipient preparation is incomplete.'],
  ])('inspects stored state %p without mutations', async (state, expected) => {
    mockDb.getSendRevocationState.mockResolvedValueOnce(state);
    const interaction = recovery();
    await _test.handleRevoke(interaction, null);
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining(expected) });
    expect(mockDb.acknowledgeSendRevocation).not.toHaveBeenCalled();
    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
  });

  it.each([{ revoked_at: 'time' }, {}])('does not retry a send without unconfirmed state %p', async state => {
    mockDb.getSendRevocationState.mockResolvedValueOnce(state);
    const interaction = recovery('retry');
    await _test.handleRevoke(interaction, 'test-key');
    expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('no unconfirmed revocation') });
  });

  it('routes retry through current guild-key resolution', async () => {
    mockDb.getGuildApiKey.mockResolvedValueOnce('guild-key');
    await handleCommand(recovery('retry'));
    expect(mockDb.getGuildApiKey).toHaveBeenCalledWith('guild-1');
    expect(mockSupersedeOrCreate).toHaveBeenCalled();
  });

  it('recovers recent acknowledged IDs without a key or a deletion', async () => {
    mockDb.getRecentSends.mockResolvedValueOnce([{ send_id: sendId, revocation_confirmed: false }]);
    const interaction = recovery('inspect', null);
    await handleCommand(interaction);
    expect(mockDb.getRecentSends).toHaveBeenCalledWith('user-1', 5, undefined, { acknowledgedOnly: true });
    expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining(sendId) });
    expect(mockDb.getGuildApiKey).not.toHaveBeenCalled();
    expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
  });

  it('passes the recovery ID through both inline and slash result renderers', () => {
    expect(_test.safeRevokeHeader(sendId, 0, 1)).toContain(sendId);
    expect(_test.renderRevokeMsg(sendId, [], 1, false, 0).content).toContain(sendId);
  });

  it.each([
    ['original server', [{ guild_id: 'guild-1' }], true],
    ['different server', [{ guild_id: 'guild-other' }], false],
    ['mixed servers', [{ guild_id: 'guild-1' }, { guild_id: 'guild-other' }], false],
    ['malformed server', [{ guild_id: 123 }], false],
    ['no records', [], false],
    ['legacy record', [{}], true],
  ])('checks the original guild before a direct retry: %s', async (name, items, allowed) => {
    const config = require('../src/config');
    const previous = config.isMultiTenant;
    config.isMultiTenant = true;
    mockDb.getSendRevocationState.mockResolvedValueOnce({ revoking_at: 'pending' });
    mockDb.getSendItems.mockResolvedValueOnce(items);
    const interaction = recovery('retry');
    try {
      await _test.handleRevoke(interaction, 'test-key');
      expect(mockDb.getSendItems).toHaveBeenCalledWith(sendId);
      if (allowed) {
        expect(mockSupersedeOrCreate).toHaveBeenCalled();
        if (name === 'legacy record') expect(interaction.editReply).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('original qURL key') }));
      } else {
        expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
        expect(interaction.editReply).toHaveBeenCalled();
      }
      expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
      expect(mockDb.markSendRevoking).not.toHaveBeenCalled();
    } finally { config.isMultiTenant = previous; }
  });

  it('keeps a direct retry closed if its guild lookup fails', async () => {
    const config = require('../src/config');
    const previous = config.isMultiTenant;
    config.isMultiTenant = true;
    mockDb.getSendRevocationState.mockResolvedValueOnce({ revoking_at: 'pending' });
    mockDb.getSendItems.mockRejectedValueOnce(new Error('read unavailable'));
    const interaction = recovery('retry');
    try {
      await _test.handleRevoke(interaction, 'test-key');
      expect(interaction.editReply).toHaveBeenCalledWith({ content: expect.stringContaining('Could not verify') });
      expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
      expect(mockRevokeMintedLinks).not.toHaveBeenCalled();
    } finally { config.isMultiTenant = previous; }
  });

});
