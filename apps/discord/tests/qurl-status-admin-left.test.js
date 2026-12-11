// Tests for /qurl-admin status service verification and the admin-offboarding nudge
// (#185).
//
// The status reply for a configured guild surfaces a passive notice
// when the admin who originally ran setup has left the server —
// remaining ManageGuild admins need to know that qURL usage is still
// billing to the absent admin's layerv.ai account, and that running
// /qurl-admin setup again will re-bind the key to themselves.
//
// Best-effort detection: a Discord API blip during the
// `members.fetch` call is treated as "skip the nudge", not "fail
// the status read." The notice only fires on the specific
// "Unknown Member" error code (10007) so transient errors don't
// mis-flag a present admin as gone.

process.env.KEY_ENCRYPTION_KEY = '1'.repeat(64);
process.env.GUILD_ID = '123456789012345678';

jest.mock('../src/discord', () => ({
  sendDM: jest.fn().mockResolvedValue(true),
  assignContributorRole: jest.fn(),
  notifyPRMerge: jest.fn(),
  notifyBadgeEarned: jest.fn(),
}));

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

jest.mock('../src/store', () => ({
  setGuildApiKey: jest.fn().mockResolvedValue(undefined),
  getGuildApiKey: jest.fn(),
  getGuildConfig: jest.fn(),
  getPendingLink: jest.fn(),
  consumePendingLink: jest.fn(),
}));

const mockGetIdentity = jest.fn();
jest.mock('../src/qurl', () => ({
  ...jest.requireActual('../src/qurl'),
  revokeResource: jest.fn(),
  getIdentity: mockGetIdentity,
  isPrivateHost: jest.fn(),
}));

const db = require('../src/store');
const logger = require('../src/logger');
const { handleCommand } = require('../src/commands');
const { PermissionFlagsBits } = require('discord.js');
const { AUDIT_EVENTS } = require('../src/constants');
const { qurlApiError } = require('../src/utils/qurl-errors');

const STORED_KEY = 'lv_live_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';

// Minimal interaction stub for the /qurl-admin status path. The real
// discord.js Interaction has dozens of fields we don't need; only
// the surface the status handler actually reads is mocked.
function makeStatusInteraction({ memberFetchBehavior, isAdmin = true }) {
  const reply = jest.fn();
  const editReply = jest.fn();
  const followUp = jest.fn();
  const interaction = {
    reply: reply.mockImplementation(() => Promise.resolve()),
    editReply: editReply.mockImplementation(() => Promise.resolve()),
    followUp: followUp.mockImplementation(() => Promise.resolve()),
    deferred: false,
    isAutocomplete: () => false,
    isChatInputCommand: () => true,
    commandName: 'qurl-admin',
    options: { getSubcommand: () => 'status' },
    guildId: 'guild-1',
    memberPermissions: { has: (p) => isAdmin && p === PermissionFlagsBits.ManageGuild },
    guild: {
      members: { fetch: jest.fn().mockImplementation(memberFetchBehavior) },
    },
    user: { id: 'admin-current' },
    _reply: reply,
    _editReply: editReply,
    _followUp: followUp,
  };
  interaction.deferReply = jest.fn().mockImplementation(async () => {
    interaction.deferred = true;
  });
  return interaction;
}

beforeEach(() => {
  jest.clearAllMocks();
  db.getGuildApiKey.mockResolvedValue(STORED_KEY);
  mockGetIdentity.mockResolvedValue({
    api_key: {
      key_id: 'key-123',
      key_prefix: 'lv_live_aaa',
      scopes: ['qurl:read', 'qurl:write'],
    },
  });
});

describe('/qurl-admin status — admin-offboarding nudge (#185)', () => {
  it('rejects non-admins before deferring or checking the stored key', async () => {
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
      isAdmin: false,
    });

    await handleCommand(interaction);

    expect(interaction._reply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/only server administrators/i),
      flags: 64,
    }));
    expect(interaction.deferReply).not.toHaveBeenCalled();
    expect(db.getGuildConfig).not.toHaveBeenCalled();
    expect(mockGetIdentity).not.toHaveBeenCalled();
  });

  it('resolves the deferred response when the configuration read fails', async () => {
    db.getGuildConfig.mockRejectedValueOnce(new Error('DDB unavailable'));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    expect(interaction.deferReply).toHaveBeenCalledWith({ flags: 64 });
    expect(interaction._reply).not.toHaveBeenCalled();
    expect(interaction._editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/status check could not be completed/i),
    }));
    expect(interaction._followUp).not.toHaveBeenCalled();
    expect(mockGetIdentity).not.toHaveBeenCalled();
  });

  it('does NOT show the nudge when the original admin is still in the guild', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }), // present
    });
    await handleCommand(interaction);
    expect(interaction.deferReply).toHaveBeenCalledWith({ flags: 64 });
    expect(interaction.deferred).toBe(true);
    expect(interaction._reply).not.toHaveBeenCalled();
    expect(interaction._editReply).toHaveBeenCalledTimes(1);
    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('qURL is configured');
    expect(replyContent).toContain('Key prefix: `lv_live_aaa`');
    expect(replyContent).toContain('Scopes: `qurl:read`, `qurl:write`');
    expect(replyContent).not.toContain(STORED_KEY);
    expect(mockGetIdentity).toHaveBeenCalledTimes(1);
    expect(mockGetIdentity).toHaveBeenCalledWith(STORED_KEY, 'guild-1');
    expect(interaction._editReply).toHaveBeenCalledWith(expect.objectContaining({
      allowedMentions: { parse: [] },
    }));
    expect(replyContent).not.toContain('has left this server');
  });

  it('uses the deferred error path when the status edit fails', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });
    interaction._editReply.mockRejectedValueOnce(new Error('Unknown Webhook'));

    await handleCommand(interaction);

    expect(interaction._followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: 'There was an error executing this command.',
      flags: 64,
    }));
  });

  it.each([401, 403])('reports a %i response as a revoked or invalid key', async (status) => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockRejectedValueOnce(Object.assign(new Error('redacted'), { status }));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/revoked or invalid/i);
    expect(replyContent).toContain('`/qurl-admin setup`');
    expect(replyContent).not.toContain(STORED_KEY);
    expect(replyContent).toContain('Configured by: <@admin-original>');
    expect(replyContent).toContain('Last updated: 2026-01-01T00:00:00Z');
  });

  it('keeps the admin-left notice when the stored key is revoked', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-departed',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockRejectedValueOnce(Object.assign(new Error('redacted'), { status: 401 }));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        throw Object.assign(new Error('Unknown Member'), { code: 10007 });
      },
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/revoked or invalid/i);
    expect(replyContent).toContain('has left this server');
    expect(replyContent).toContain('<@admin-departed>');
  });

  it.each([
    ['transport error', Object.assign(qurlApiError('GET', '/me', 'network_error'), { code: 'network_error' }), null, 'network_error', 'Error'],
    ['timeout', Object.assign(qurlApiError('GET', '/me', 'timeout'), { code: 'timeout' }), null, 'timeout', 'Error'],
    ['service error', qurlApiError('GET', '/me', 503), 503, '503', 'Error'],
    ['serialized service error', new Error('qURL API GET /me failed (502)'), 502, '502', 'Error'],
  ])('does not report a %s as revoked', async (_case, error, expectedStatus, expectedCode, expectedName) => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockRejectedValueOnce(error);
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/check could not be completed/i);
    expect(replyContent).toMatch(/stored qURL configuration found/i);
    expect(replyContent).not.toMatch(/revoked|invalid/i);
    expect(replyContent).not.toContain(STORED_KEY);
    expect(replyContent).toContain('again later.\n\nConfigured by:');
    expect(replyContent).toContain('Configured by: <@admin-original>');
    expect(replyContent).toContain('Last updated: 2026-01-01T00:00:00Z');
    expect(logger.warn).toHaveBeenCalledWith('qURL status identity check failed', {
      guild_id: 'guild-1',
      status: expectedStatus,
      code: expectedCode,
      error_name: expectedName,
      failure_stage: 'qurl_service',
    });
    expect(JSON.stringify(logger.warn.mock.calls)).not.toContain(STORED_KEY);
  });

  it('handles a falsy identity rejection as a failed check', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockRejectedValueOnce(null);
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/check could not be completed/i);
    expect(replyContent).not.toMatch(/revoked|invalid/i);
    expect(logger.warn).toHaveBeenCalledWith('qURL status identity check failed', {
      guild_id: 'guild-1',
      status: null,
      code: null,
      error_name: null,
      failure_stage: 'qurl_service',
    });
  });

  it('keeps the admin-left notice when the identity check cannot be completed', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-departed',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockRejectedValueOnce(new Error('network unavailable'));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        throw Object.assign(new Error('Unknown Member'), { code: 10007 });
      },
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/check could not be completed/i);
    expect(replyContent).toContain('has left this server');
    expect(replyContent).toContain('<@admin-departed>');
  });

  it('distinguishes a stored-key read failure without logging the error text', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    db.getGuildApiKey.mockRejectedValueOnce(Object.assign(
      new Error(`KMS failure for ${STORED_KEY}`),
      { status: 403 },
    ));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toMatch(/check could not be completed/i);
    expect(replyContent).not.toMatch(/revoked|invalid/i);
    expect(logger.warn).toHaveBeenCalledWith('qURL status identity check failed', {
      guild_id: 'guild-1',
      status: 403,
      code: null,
      error_name: 'Error',
      failure_stage: 'key_store',
    });
    expect(JSON.stringify(logger.warn.mock.calls)).not.toContain(STORED_KEY);
  });

  it('renders an empty service-reported scope list explicitly', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: { key_id: 'key-123', key_prefix: 'lv_live_aaa', scopes: [] },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    expect(interaction._editReply.mock.calls[0][0].content).toContain('Scopes: _none_');
  });

  it.each([null, '\u200b\u200e'])('renders normalized empty identity fields with explicit fallbacks', async (configuredBy) => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: configuredBy,
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: { key_id: 'key-123', key_prefix: '', scopes: [''] },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('Key prefix: `unknown`');
    expect(replyContent).toContain('Scopes: `unnamed`');
    expect(replyContent).toContain('Configured by: unknown');
    expect(replyContent).not.toContain('<@unknown>');
    expect(interaction.guild.members.fetch).not.toHaveBeenCalled();
  });

  it('keeps a missing api_key block inside the verdict path', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({});
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('Key prefix: `unknown`');
    expect(replyContent).toContain('Scopes: _none_');
    expect(interaction._followUp).not.toHaveBeenCalled();
  });

  it('summarizes service-reported scopes beyond the display limit', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: {
        key_id: 'key-123',
        key_prefix: 'lv_live_aaa',
        scopes: Array.from({ length: 12 }, (_, i) => `qurl:scope-${i}`),
      },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('_+2 more_');
    expect(replyContent).not.toContain('`qurl:scope-10`');
  });

  it('does not show an omitted-scope summary at the display limit', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: {
        key_id: 'key-123',
        key_prefix: 'lv_live_aaa',
        scopes: Array.from({ length: 10 }, (_, i) => `qurl:scope-${i}`),
      },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    expect(interaction._editReply.mock.calls[0][0].content).not.toContain('more_');
  });

  it('escapes markdown in stored status metadata', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin](https://evil.example)',
      updated_at: '[click here](https://evil.example)',
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).not.toContain('[click here](https://evil.example)');
    expect(replyContent).not.toContain('admin](https://evil.example)');
    expect(replyContent).toContain('\\[click here\\]\\(https://evil.example\\)');
    expect(interaction._editReply).toHaveBeenCalledWith(expect.objectContaining({
      allowedMentions: { parse: [] },
    }));
  });

  it('sanitizes service-reported prefix and scopes before rendering them', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: {
        key_id: 'key-123',
        key_prefix: 'lv_live_`prefix_do_not_display',
        scopes: ['qurl:read` @everyone'],
      },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('Key prefix: `lv_live_pref`');
    expect(replyContent).not.toContain('do_not_display');
    expect(replyContent).toContain('Scopes: `qurl:read @everyone`');
  });

  // TODO(upstream-contract): qurl-service issues exactly 12-byte prefixes; the
  // display cap must render one whole so it matches the setup DM's readout.
  it('renders a full-length service prefix without truncation', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: { key_id: 'key-123', key_prefix: 'lv_live_ab12', scopes: ['qurl:read'] },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    expect(interaction._editReply.mock.calls[0][0].content).toContain('Key prefix: `lv_live_ab12`');
  });

  // Worst case for the 2,000-char content limit: surrogate-pair scopes (two
  // UTF-16 units per codepoint, which is what discord.js length-checks), an
  // oversized updated_at, and the admin-left notice all in one reply.
  it('bounds service-reported identity fields to Discord reply limits', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: '🧪'.repeat(64),
      updated_at: '2026-01-01T00:00:00Z'.repeat(100),
    });
    mockGetIdentity.mockResolvedValueOnce({
      api_key: {
        key_id: 'key-123',
        key_prefix: '🧪'.repeat(3000),
        scopes: Array.from({ length: 100 }, (_, i) => `qurl:scope-${i}-${'🧪'.repeat(100)}`),
      },
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        throw Object.assign(new Error('Unknown Member'), { code: 10007 });
      },
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent.length).toBeLessThanOrEqual(2000);
    expect(replyContent).toContain('qURL is configured');
    expect(replyContent).toContain(`Configured by: <@${'🧪'.repeat(64)}>`);
    expect(replyContent).toContain('Last updated:');
    expect(replyContent).toContain('again to take over billing.');
    expect(replyContent).toMatch(/_(?:\+\d+ more|\d+ scopes omitted)_/);
    expect((replyContent.match(/`/g) || []).length % 2).toBe(0);
    expect(replyContent).not.toContain('\uFFFD');
  });

  // The failed-check verdicts have no trimming loop; pin that the field caps
  // alone keep them under the limit with the same worst-case row.
  it('bounds stored metadata to Discord reply limits on the revoked branch', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: '\uD83E\uDDEA'.repeat(64),
      updated_at: '2026-01-01T00:00:00Z'.repeat(100),
    });
    mockGetIdentity.mockRejectedValueOnce(Object.assign(new Error('redacted'), { status: 401 }));
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        throw Object.assign(new Error('Unknown Member'), { code: 10007 });
      },
    });

    await handleCommand(interaction);

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent.length).toBeLessThanOrEqual(2000);
    expect(replyContent).toMatch(/revoked or invalid/i);
    expect(replyContent).toContain('again to take over billing.');
  });

  it('replies to the deferred interaction when the guild is not configured', async () => {
    db.getGuildConfig.mockResolvedValueOnce(null);
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    await handleCommand(interaction);

    expect(interaction.deferReply).toHaveBeenCalledWith({ flags: 64 });
    expect(interaction._reply).not.toHaveBeenCalled();
    expect(interaction._editReply).toHaveBeenCalledTimes(1);
    expect(interaction._editReply.mock.calls[0][0].content).toContain('not configured for this server');
    expect(mockGetIdentity).not.toHaveBeenCalled();
  });

  it('starts identity verification while the admin-presence check is pending', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    let releaseKeyRead;
    let signalKeyReadStarted;
    const keyReadStarted = new Promise((resolve) => { signalKeyReadStarted = resolve; });
    const keyReadFinished = new Promise((resolve) => { releaseKeyRead = resolve; });
    db.getGuildApiKey.mockImplementationOnce(() => {
      signalKeyReadStarted();
      return keyReadFinished;
    });
    let releaseMemberFetch;
    let signalMemberFetchStarted;
    const memberFetchStarted = new Promise((resolve) => { signalMemberFetchStarted = resolve; });
    const memberFetchFinished = new Promise((resolve) => { releaseMemberFetch = resolve; });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: () => {
        signalMemberFetchStarted();
        return memberFetchFinished;
      },
    });

    const command = handleCommand(interaction);
    await Promise.all([keyReadStarted, memberFetchStarted]);
    releaseKeyRead(STORED_KEY);
    await Promise.resolve();
    const identityStartedBeforeMemberFinished = mockGetIdentity.mock.calls.length;
    releaseMemberFetch({ id: 'admin-original' });
    await command;

    expect(identityStartedBeforeMemberFinished).toBe(1);
  });

  it.each([null, ''])('asks the admin to rerun setup when the stored key is %p', async (storedKey) => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    db.getGuildApiKey.mockResolvedValueOnce(storedKey);
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => ({ id: 'admin-original' }),
    });

    const config = require('../src/config');
    const previousGlobalKey = config.QURL_API_KEY;
    config.QURL_API_KEY = 'synthetic-global-fallback';
    try {
      await handleCommand(interaction);
    } finally {
      config.QURL_API_KEY = previousGlobalKey;
    }

    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('`/qurl-admin setup`');
    expect(replyContent).not.toContain('try `/qurl-admin status` again later');
    expect(mockGetIdentity).not.toHaveBeenCalled();
    expect(logger.warn).toHaveBeenCalledWith('qURL status key unavailable', {
      guild_id: 'guild-1',
    });
  });

  it('shows the passive nudge when members.fetch throws DiscordAPIError 10007 (Unknown Member)', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-departed',
      updated_at: '2026-01-01T00:00:00Z',
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        const err = new Error('Unknown Member');
        err.code = 10007;
        throw err;
      },
    });
    await handleCommand(interaction);
    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('qURL is configured');
    expect(replyContent).toContain('has left this server');
    expect(replyContent).toContain('<@admin-departed>');
    expect(replyContent).toMatch(/run.*\/qurl-admin setup/i);
  });

  it('does NOT show the nudge on a transient Discord API error (avoids mis-flagging a present admin)', async () => {
    db.getGuildConfig.mockResolvedValueOnce({
      guild_id: 'guild-1',
      configured_by: 'admin-original',
      updated_at: '2026-01-01T00:00:00Z',
    });
    const interaction = makeStatusInteraction({
      memberFetchBehavior: async () => {
        const err = new Error('429 Too Many Requests');
        err.code = 429;
        throw err;
      },
    });
    await handleCommand(interaction);
    const replyContent = interaction._editReply.mock.calls[0][0].content;
    expect(replyContent).toContain('qURL is configured');
    expect(replyContent).not.toContain('has left this server');
  });
});

describe('/qurl status through the real identity transport', () => {
  const savedFetch = globalThis.fetch;
  afterEach(() => { globalThis.fetch = savedFetch; });

  it.each([
    ['network', () => Promise.reject(new TypeError(`network detail ${STORED_KEY}`)), 'network_error', null],
    ['timeout', () => Promise.reject(new DOMException(`timeout detail ${STORED_KEY}`, 'TimeoutError')), 'timeout', null],
    ['abort', () => Promise.reject(new DOMException(`abort detail ${STORED_KEY}`, 'AbortError')), 'timeout', null],
    ['invalid JSON', () => Promise.resolve({ ok: true, status: 200, json: async () => { throw new SyntaxError(STORED_KEY); } }), 'identity_invalid_json', null],
    ['body timeout', () => Promise.resolve({ ok: true, status: 200, json: async () => { throw new DOMException(STORED_KEY, 'TimeoutError'); } }), 'timeout', null],
    ['body abort', () => Promise.resolve({ ok: true, status: 200, json: async () => { throw new DOMException(STORED_KEY, 'AbortError'); } }), 'timeout', null],
    ['invalid shape', () => Promise.resolve({ ok: true, status: 200, json: async () => ({ data: {} }) }), 'identity_invalid_shape', null],
    ['HTTP failure', () => Promise.resolve({ ok: false, status: 503, body: { cancel: jest.fn() } }), '503', 503],
  ])('records a safe %s code after transport redaction', async (_name, fetchResult, code, status) => {
    db.getGuildConfig.mockResolvedValueOnce({ configured_by: 'admin-original', updated_at: '2026-01-01' });
    mockGetIdentity.mockImplementationOnce(jest.requireActual('../src/qurl').getIdentity);
    globalThis.fetch = jest.fn(fetchResult);
    const interaction = makeStatusInteraction({ memberFetchBehavior: async () => ({ id: 'admin-original' }) });
    await handleCommand(interaction);
    await expect(mockGetIdentity.mock.results[0].value).rejects.toThrow(`qURL API GET /me failed (${code})`);
    expect(globalThis.fetch).toHaveBeenCalledTimes(1);
    expect(logger.warn).toHaveBeenCalledWith('qURL status identity check failed', expect.objectContaining({
      guild_id: 'guild-1', failure_stage: 'qurl_service', status, code,
    }));
    expect(JSON.stringify(logger.warn.mock.calls)).not.toContain(STORED_KEY);
    expect(JSON.stringify(logger.debug.mock.calls)).not.toContain(STORED_KEY);
    expect(interaction._editReply.mock.calls[0][0].content).not.toContain(STORED_KEY);
    expect(logger.audit).not.toHaveBeenCalledWith(AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE, expect.anything());
  });

  it('keeps safe configuration-store diagnostics without error text', async () => {
    const error = Object.assign(new Error(`secret detail ${STORED_KEY}`), {
      name: 'AccessDeniedException', code: 'AccessDeniedException', $metadata: { httpStatusCode: 400 },
    });
    db.getGuildConfig.mockRejectedValueOnce(error);
    const interaction = makeStatusInteraction({ memberFetchBehavior: async () => ({ id: 'admin-original' }) });
    await handleCommand(interaction);
    expect(logger.warn).toHaveBeenCalledWith('qURL status configuration read failed', {
      guild_id: 'guild-1', status: 400, code: 'AccessDeniedException',
      error_name: 'AccessDeniedException', failure_stage: 'configuration_store',
    });
    expect(JSON.stringify(logger.warn.mock.calls)).not.toContain(STORED_KEY);
  });

  it('distinguishes keys that share the same display prefix', async () => {
    for (const keyId of ['key-first', 'key-second', 'a'.repeat(127) + '1', 'a'.repeat(127) + '2']) {
      db.getGuildConfig.mockResolvedValueOnce({ configured_by: 'admin-original', updated_at: '2026-01-01' });
      mockGetIdentity.mockResolvedValueOnce({ api_key: { key_id: keyId, key_prefix: 'same-prefix', scopes: [] } });
      const interaction = makeStatusInteraction({ memberFetchBehavior: async () => ({ id: 'admin-original' }) });
      // eslint-disable-next-line no-await-in-loop
      await handleCommand(interaction);
      expect(interaction._editReply.mock.calls[0][0].content).toContain('Key ID: `' + keyId + '`');
    }
  });
});

describe('/qurl status error metadata boundary', () => {
  it.each(['configuration_store', 'key_store'].flatMap(stage => [
    null, 42, { detail: STORED_KEY }, 'bad\nidentifier', 'x'.repeat(129),
  ].map(value => [stage, value])))(
    'omits malformed %s error metadata %p', async (stage, value) => {
      const error = Object.assign(new Error('private detail'), { code: value, name: value });
      if (stage === 'configuration_store') {
        db.getGuildConfig.mockRejectedValueOnce(error);
      } else {
        db.getGuildConfig.mockResolvedValueOnce({ configured_by: 'admin-original' });
        db.getGuildApiKey.mockRejectedValueOnce(error);
      }
      const interaction = makeStatusInteraction({ memberFetchBehavior: async () => ({ id: 'admin-original' }) });
      await handleCommand(interaction);
      expect(logger.warn).toHaveBeenCalledWith(
        stage === 'configuration_store' ? 'qURL status configuration read failed' : 'qURL status identity check failed',
        expect.objectContaining({ code: null, error_name: null, failure_stage: stage }),
      );
      expect(JSON.stringify(logger.warn.mock.calls)).not.toContain(STORED_KEY);
      expect(JSON.stringify(logger.warn.mock.calls)).not.toContain('private detail');
    },
  );
});

describe('/qurl status key-ID display boundary', () => {
  it.each(['`@everyone`', '@everyone', 'x'.repeat(129), 'key\nnew-line', undefined, null, 42, {}])('omits an unsafe or oversized key ID %s', async keyId => {
    db.getGuildConfig.mockResolvedValueOnce({ configured_by: 'admin-original', updated_at: '2026-01-01' });
    mockGetIdentity.mockResolvedValueOnce({ api_key: { key_id: keyId, key_prefix: 'same-prefix', scopes: [] } });
    const interaction = makeStatusInteraction({ memberFetchBehavior: async () => ({ id: 'admin-original' }) });
    await handleCommand(interaction);
    const content = interaction._editReply.mock.calls[0][0].content;
    expect(content).not.toContain('Key ID:');
    expect(content).not.toContain('@everyone');
    expect(content.length).toBeLessThanOrEqual(2000);
  });
});
