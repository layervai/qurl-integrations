const { resourceIdLogRef } = require('../src/utils/resource-id');


jest.mock('../src/config', () => ({
  QURL_API_KEY: 'test-api-key',
  QURL_ENDPOINT: 'https://api.test.local',
  CONNECTOR_URL: 'https://connector.test.local',
  GOOGLE_MAPS_API_KEY: 'test-google-key',
  QURL_SEND_COOLDOWN_MS: 30000,
  QURL_DETECT_COOLDOWN_MS: 30000,
  QURL_SEND_MAX_RECIPIENTS: 50,
}));

jest.mock('../src/logger', () => ({
  info: jest.fn(),
  warn: jest.fn(),
  error: jest.fn(),
  debug: jest.fn(),
  audit: jest.fn(),
}));

jest.mock('dns', () => ({
  promises: {
    lookup: jest.fn().mockResolvedValue([{ address: '93.184.216.34', family: 4 }]),
  },
}));

jest.mock('discord.js', () => ({
  SlashCommandBuilder: jest.fn().mockImplementation(() => {
    const builder = {
      setName: jest.fn().mockReturnThis(),
      setDescription: jest.fn().mockReturnThis(),
      addSubcommand: jest.fn().mockReturnThis(),
      addStringOption: jest.fn().mockReturnThis(),
      addUserOption: jest.fn().mockReturnThis(),
      addAttachmentOption: jest.fn().mockReturnThis(),
      addIntegerOption: jest.fn().mockReturnThis(),
      setDefaultMemberPermissions: jest.fn().mockReturnThis(),
      toJSON: jest.fn().mockReturnValue({}),
    };
    return builder;
  }),
  EmbedBuilder: jest.fn().mockImplementation(() => ({
    setColor: jest.fn().mockReturnThis(),
    setTitle: jest.fn().mockReturnThis(),
    setDescription: jest.fn().mockReturnThis(),
    addFields: jest.fn().mockReturnThis(),
    setFooter: jest.fn().mockReturnThis(),
    setTimestamp: jest.fn().mockReturnThis(),
    setThumbnail: jest.fn().mockReturnThis(),
  })),
  MessageFlags: jest.requireActual('discord.js').MessageFlags,
  PermissionFlagsBits: { ManageRoles: 1n },
  ActionRowBuilder: jest.fn().mockImplementation(() => {
    const row = { components: [], addComponents: jest.fn(function (...args) {
      row.components.push(...args.flat());
      return row;
    }) };
    return row;
  }),
  ButtonBuilder: jest.fn().mockImplementation(() => ({
    setCustomId: jest.fn().mockReturnThis(),
    setLabel: jest.fn().mockReturnThis(),
    setEmoji: jest.fn().mockReturnThis(),
    setStyle: jest.fn().mockReturnThis(),
    setURL: jest.fn().mockReturnThis(),
  })),
  ButtonStyle: { Primary: 1, Secondary: 2, Success: 3, Danger: 4, Link: 5 },
  ComponentType: { Button: 2, StringSelect: 3 },
  StringSelectMenuBuilder: jest.fn().mockImplementation(() => ({
    setCustomId: jest.fn().mockReturnThis(),
    setPlaceholder: jest.fn().mockReturnThis(),
    addOptions: jest.fn().mockReturnThis(),
  })),
  UserSelectMenuBuilder: jest.fn().mockImplementation(() => ({
    setCustomId: jest.fn().mockReturnThis(),
    setPlaceholder: jest.fn().mockReturnThis(),
    setMinValues: jest.fn().mockReturnThis(),
    setMaxValues: jest.fn().mockReturnThis(),
    setDefaultValues: jest.fn().mockReturnThis(),
    addDefaultUsers: jest.fn().mockReturnThis(),
  })),
  MentionableSelectMenuBuilder: jest.fn().mockImplementation(() => ({
    setCustomId: jest.fn().mockReturnThis(),
    setPlaceholder: jest.fn().mockReturnThis(),
    setMinValues: jest.fn().mockReturnThis(),
    setMaxValues: jest.fn().mockReturnThis(),
  })),
}));

jest.mock('../src/store', () => {
  return {
    recordQURLSend: jest.fn(),
    recordQURLSendBatch: jest.fn(),
    getSendRecipient: jest.fn().mockResolvedValue(undefined),
    updateSendDMStatus: jest.fn(),
    markSendDMDelivered: jest.fn(),
    getRecentSends: jest.fn(() => []),
    getSendResourceIds: jest.fn(() => []),
    saveSendConfig: jest.fn(),
    getSendConfig: jest.fn(),
  };
});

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

jest.mock('form-data', () => {
  return jest.fn().mockImplementation(() => ({
    append: jest.fn(),
    getHeaders: jest.fn(() => ({ 'content-type': 'multipart/form-data; boundary=---' })),
  }));
});

const { Readable } = require('stream');
const originalFromWeb = Readable.fromWeb;
Readable.fromWeb = jest.fn(() => new Readable({ read() { this.push(null); } }));

const originalFetch = globalThis.fetch;
const { CRID_RESOURCE_ID } = require('./helpers/qurl-fixtures');

const { _test } = require('../src/commands');
const {
  isGoogleMapsURL,
  sanitizeFilename,
  sanitizeMessage,
  isAllowedFileType,
  isOnCooldown,
  setCooldown,
  batchSettled,
  expiryToISO,
  sendCooldowns,
} = _test;

describe('Helper functions', () => {
  describe('isGoogleMapsURL', () => {
    it('matches google.com/maps paths', () => {
      expect(isGoogleMapsURL('https://www.google.com/maps/place/Eiffel+Tower')).toBe(true);
      expect(isGoogleMapsURL('http://google.com/maps?q=paris')).toBe(true);
      expect(isGoogleMapsURL('https://google.co.uk/maps/')).toBe(true);
    });

    it('matches maps.google.* domains', () => {
      expect(isGoogleMapsURL('https://maps.google.com/')).toBe(true);
      expect(isGoogleMapsURL('https://maps.google.co.uk/')).toBe(true);
      expect(isGoogleMapsURL('http://maps.google.de/?q=berlin')).toBe(true);
    });

    it('matches goo.gl/maps short links', () => {
      expect(isGoogleMapsURL('https://goo.gl/maps/abc123')).toBe(true);
      expect(isGoogleMapsURL('http://goo.gl/maps/xyz')).toBe(true);
    });

    it('matches maps.app.goo.gl short links', () => {
      expect(isGoogleMapsURL('https://maps.app.goo.gl/abc123')).toBe(true);
    });

    it('rejects non-maps URLs', () => {
      expect(isGoogleMapsURL('https://www.google.com/search?q=test')).toBe(false);
      expect(isGoogleMapsURL('https://example.com/maps')).toBe(false);
      expect(isGoogleMapsURL('https://github.com')).toBe(false);
    });

    it('rejects spoofed domains', () => {
      expect(isGoogleMapsURL('https://maps.google.evil.com/exploit')).toBe(false);
      expect(isGoogleMapsURL('https://fakegoogle.com/maps')).toBe(false);
      expect(isGoogleMapsURL('https://goo.gl.evil.com/maps/abc')).toBe(false);
    });

    it('host-anchor contract: hostname must END at google.{tld} — no suffix attack', () => {
      expect(isGoogleMapsURL('https://google.com.evil.com/maps/place/x')).toBe(false);
      expect(isGoogleMapsURL('https://www.google.com.evil.com/maps')).toBe(false);
      expect(isGoogleMapsURL('https://google.co.uk.evil.com/maps')).toBe(false);
      expect(isGoogleMapsURL('https://evil-google.com/maps')).toBe(false);
      expect(isGoogleMapsURL('https://notgoogle.com/maps')).toBe(false);
    });

    it('handles edge cases', () => {
      expect(isGoogleMapsURL('')).toBe(false);
      expect(isGoogleMapsURL('not a url')).toBe(false);
      expect(isGoogleMapsURL('ftp://google.com/maps')).toBe(false);
    });
  });

  describe('sanitizeFilename', () => {
    it('replaces path traversal sequences', () => {
      const result = sanitizeFilename('../../etc/passwd');
      expect(result).not.toContain('..');
      expect(result).not.toContain('/');
    });

    it('replaces special characters', () => {
      const result = sanitizeFilename('file<name>:with*bad?"chars|.txt');
      expect(result).not.toMatch(/[<>:*?"\\|]/);
    });

    it('removes control characters', () => {
      const result = sanitizeFilename('file\x00name\x1f.txt');
      expect(result).toBe('filename.txt');
    });

    it('truncates names longer than 200 characters', () => {
      const longName = 'a'.repeat(300) + '.txt';
      const result = sanitizeFilename(longName);
      expect(result.length).toBeLessThanOrEqual(200);
    });

    it('passes through normal filenames', () => {
      expect(sanitizeFilename('photo.png')).toBe('photo.png');
      expect(sanitizeFilename('my-file_v2.pdf')).toBe('my-file_v2.pdf');
    });

    it('replaces backslash (Windows-style paths)', () => {
      const result = sanitizeFilename('path\\to\\file.txt');
      expect(result).not.toContain('\\');
    });
  });

  describe('sanitizeMessage', () => {
    it('defuses @everyone', () => {
      const result = sanitizeMessage('hey @everyone look');
      expect(result).not.toContain('@everyone');
      expect(result).toContain('@\u200beveryone');
    });

    it('defuses @here', () => {
      const result = sanitizeMessage('yo @here check this');
      expect(result).not.toContain('@here');
      expect(result).toContain('@\u200bhere');
    });

    it('replaces user mentions (<@123>)', () => {
      const result = sanitizeMessage('thanks <@123456>');
      expect(result).toContain('[mention]');
      expect(result).not.toContain('<@123456>');
    });

    it('replaces nickname mentions (<@!123>)', () => {
      const result = sanitizeMessage('hi <@!789>');
      expect(result).toContain('[mention]');
    });

    it('replaces role mentions (<@&123>)', () => {
      const result = sanitizeMessage('ping <@&456>');
      expect(result).toContain('[mention]');
      expect(result).not.toContain('<@&456>');
    });

    it('passes clean text through unchanged', () => {
      const clean = 'Hello, this is a normal message.';
      expect(sanitizeMessage(clean)).toBe(clean);
    });

    it('handles case-insensitive @Everyone / @HERE', () => {
      expect(sanitizeMessage('@Everyone')).toContain('@\u200b');
      expect(sanitizeMessage('@HERE')).toContain('@\u200b');
    });

    it('strips bidi / zero-width / control codepoints (RLO spoofing defense)', () => {
      const rlo = String.fromCharCode(0x202E);
      const zwsp = String.fromCharCode(0x200B);
      const result = sanitizeMessage(`Hello${rlo}gnitsihP${zwsp}world`);
      expect(result).not.toMatch(/[\u202e\u200b]/);
      expect(result).toContain('Hello');
      expect(result).toContain('gnitsihP');
      expect(result).toContain('world');
    });

    it('strips zero-width chars that would otherwise obfuscate @-mentions', () => {
      const obfuscated = '@every\u200bone heads up';
      const result = sanitizeMessage(obfuscated);
      expect(result).toMatch(/@\u200beveryone/i);
    });
  });

  describe('isAllowedFileType', () => {
    it.each([
      ['image/png', true],
      ['image/jpeg', true],
      ['image/gif', true],
      ['application/pdf', true],
      ['video/mp4', true],
      ['audio/mpeg', true],
      ['text/plain', true],
      ['text/csv', true],
      ['application/zip', true],
      ['application/x-zip-compressed', true],
      ['application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', true],
      ['application/vnd.ms-excel', true],
      ['application/msword', true],
    ])('allows %s -> %s', (type, expected) => {
      expect(isAllowedFileType(type)).toBe(expected);
    });

    it.each([
      ['application/x-executable', false],
      ['text/html', false],
      ['application/javascript', false],
      ['application/x-sh', false],
    ])('blocks %s -> %s', (type, expected) => {
      expect(isAllowedFileType(type)).toBe(expected);
    });

    it('returns false for null', () => {
      expect(isAllowedFileType(null)).toBe(false);
    });

    it('returns false for undefined', () => {
      expect(isAllowedFileType(undefined)).toBe(false);
    });

    it('returns false for empty string', () => {
      expect(isAllowedFileType('')).toBe(false);
    });
  });

  describe('batchSettled', () => {
    it('processes items in batches of 5', async () => {
      const items = [1, 2, 3, 4, 5, 6, 7];
      const fn = jest.fn(async (x) => x * 2);

      const results = await batchSettled(items, fn, 5);

      expect(results).toHaveLength(7);
      expect(fn).toHaveBeenCalledTimes(7);
      results.forEach((r, i) => {
        expect(r.status).toBe('fulfilled');
        expect(r.value).toBe(items[i] * 2);
      });
    });

    it('captures partial failures without aborting', async () => {
      const items = ['a', 'b', 'c'];
      const fn = jest.fn(async (x) => {
        if (x === 'b') throw new Error('boom');
        return x.toUpperCase();
      });

      const results = await batchSettled(items, fn, 5);

      expect(results).toHaveLength(3);
      expect(results[0].status).toBe('fulfilled');
      expect(results[0].value).toBe('A');
      expect(results[1].status).toBe('rejected');
      expect(results[1].reason.message).toBe('boom');
      expect(results[2].status).toBe('fulfilled');
      expect(results[2].value).toBe('C');
    });

    it('handles an empty array', async () => {
      const results = await batchSettled([], jest.fn(), 5);
      expect(results).toEqual([]);
    });

    it('handles a single item', async () => {
      const results = await batchSettled([42], async (x) => x, 5);
      expect(results).toHaveLength(1);
      expect(results[0].value).toBe(42);
    });

    it('respects custom batch size', async () => {
      let concurrentCalls = 0;
      let maxConcurrent = 0;
      const items = [1, 2, 3, 4, 5, 6];

      const fn = jest.fn(async (x) => {
        concurrentCalls++;
        maxConcurrent = Math.max(maxConcurrent, concurrentCalls);
        await new Promise(r => setTimeout(r, 10));
        concurrentCalls--;
        return x;
      });

      await batchSettled(items, fn, 2);
      expect(maxConcurrent).toBeLessThanOrEqual(2);
    });
  });

  describe('expiryToISO', () => {
    beforeEach(() => {
      jest.useFakeTimers();
      jest.setSystemTime(new Date('2026-01-15T00:00:00.000Z'));
    });

    afterEach(() => {
      jest.useRealTimers();
    });

    it('parses 30m correctly', () => {
      const result = expiryToISO('30m');
      const expected = new Date('2026-01-15T00:30:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('parses 1h correctly', () => {
      const result = expiryToISO('1h');
      const expected = new Date('2026-01-15T01:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('parses 6h correctly', () => {
      const result = expiryToISO('6h');
      const expected = new Date('2026-01-15T06:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('parses 24h correctly', () => {
      const result = expiryToISO('24h');
      const expected = new Date('2026-01-16T00:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('parses 7d correctly', () => {
      const result = expiryToISO('7d');
      const expected = new Date('2026-01-22T00:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('defaults to 24h for invalid input', () => {
      const result = expiryToISO('invalid');
      const expected = new Date('2026-01-16T00:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('defaults to 24h for empty string', () => {
      const result = expiryToISO('');
      const expected = new Date('2026-01-16T00:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });

    it('defaults to 24h for input with wrong units', () => {
      const result = expiryToISO('5w');
      const expected = new Date('2026-01-16T00:00:00.000Z').toISOString();
      expect(result).toBe(expected);
    });
  });

  describe('isOnCooldown / setCooldown', () => {
    beforeEach(() => {
      sendCooldowns.clear();
    });

    it('returns false when user has no cooldown', () => {
      expect(isOnCooldown('user1')).toBe(false);
    });

    it('returns true immediately after setCooldown', () => {
      setCooldown('user2');
      expect(isOnCooldown('user2')).toBe(true);
    });

    it('returns false after cooldown period expires', () => {
      jest.useFakeTimers();
      setCooldown('user3');
      expect(isOnCooldown('user3')).toBe(true);
      jest.advanceTimersByTime(31000); // 31s > 30s cooldown
      expect(isOnCooldown('user3')).toBe(false);
      jest.useRealTimers();
    });
  });
});

describe('qURL client', () => {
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

  describe('createOneTimeLink', () => {
    it('sends correct POST body with one_time_use: true', async () => {
      globalThis.fetch = jest.fn().mockImplementation(async () => Response.json({
        data: { resource_id: 'res-1', crid: CRID_RESOURCE_ID, qurl_link: 'https://q.test/abc', expires_at: new Date(Date.now() + 86400000).toISOString() },
      }, { status: 201 }));

      const result = await qurl.createOneTimeLink('https://example.com', '24h', 'test label');

      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const [url, opts] = globalThis.fetch.mock.calls[0];
      expect(url).toBe('https://api.test.local/v1/qurls');
      expect(opts.method).toBe('POST');
      const body = JSON.parse(opts.body);
      expect(body.one_time_use).toBe(true);
      expect(body.target_url).toBe('https://example.com');
      expect(body.expires_in).toBe('24h');
      expect(body.label).toBe('test label');
      expect(body.name).toBe('test label');
      expect(body.description).toBeUndefined();

      expect(result.resource_id).toBe('res-1');
      expect(result.qurl_link).toBe('https://q.test/abc');
      expect(require('../src/logger').info).toHaveBeenCalledWith('Created one-time qURL', {
        resource_ref: resourceIdLogRef('res-1'), crid_ref: resourceIdLogRef(CRID_RESOURCE_ID), expires_in: '24h',
      });
    });

    it('throws on API error', async () => {
      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: false,
        status: 500,
        headers: { get: () => null },
        json: async () => ({ error: { status: 500, code: 'server_error', title: 'HTTP 500', detail: 'boom' } }),
      });

      await expect(qurl.createOneTimeLink('https://example.com', '1h', 'label'))
        .rejects.toThrow(/qURL API POST.*failed.*500/);
    });

    it('includes authorization header', async () => {
      globalThis.fetch = jest.fn().mockImplementation(async () => Response.json({
        data: { resource_id: 'r1', qurl_link: 'l1', expires_at: new Date(Date.now() + 86400000).toISOString() },
      }, { status: 201 }));

      await qurl.createOneTimeLink('https://example.com', '1h', 'label');

      const headers = globalThis.fetch.mock.calls[0][1].headers;
      expect(headers.Authorization).toBe('Bearer test-api-key');
      expect(require('../src/logger').info).toHaveBeenCalledWith('Created one-time qURL', {
        resource_ref: resourceIdLogRef('r1'), crid_ref: undefined, expires_in: '1h',
      });
    });
  });

  describe('revokeResource', () => {
    it('revokes a CRID through DELETE /v1/resources/{id}', async () => {
      globalThis.fetch = jest.fn().mockImplementation(async () => new Response(null, { status: 204 }));

      await qurl.revokeResource(CRID_RESOURCE_ID);

      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const [url, opts] = globalThis.fetch.mock.calls[0];
      expect(url).toBe(`https://api.test.local/v1/resources/${CRID_RESOURCE_ID}`);
      expect(opts.method).toBe('DELETE');
      const logger = require('../src/logger');
      expect(logger.info).toHaveBeenCalledWith('Revoked qURL resource', {
        resource_ref: resourceIdLogRef(CRID_RESOURCE_ID),
      });
    });

    it('reports a static resource path in auth telemetry', async () => {
      const logger = require('../src/logger');
      const { AUDIT_EVENTS } = require('../src/constants');
      const { resourceIdLogRef } = require('../src/utils/resource-id');
      logger.audit.mockClear();
      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: false,
        status: 401,
        headers: { get: () => null },
        json: async () => ({
          error: { status: 401, code: 'unauthorized', title: 'Unauthorized' },
        }),
      });

      await expect(qurl.revokeResource(CRID_RESOURCE_ID)).rejects.toThrow(/401/);
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      expect(logger.audit).toHaveBeenCalledWith(
        AUDIT_EVENTS.DEPENDENCY_AUTH_FAILURE,
        expect.objectContaining({
          dependency: 'qurl_service',
          status: 401,
          method: 'DELETE',
          path: '/resources/:resourceId',
        }),
      );
      expect(logger.debug).toHaveBeenCalledWith(
        'qURL API error',
        expect.objectContaining({ resource_ref: resourceIdLogRef(CRID_RESOURCE_ID) }),
      );
    });

    it('rejects a legacy private ID before network work', async () => {
      globalThis.fetch = jest.fn();

      await expect(qurl.revokeResource('r_legacy42')).rejects.toThrow(/qURL API DELETE.*failed \(client_validation\)/);
      expect(globalThis.fetch).not.toHaveBeenCalled();
    });

    it.each([
      ['path separators', '../qurls/x'],
      ['an overlong value', 'a'.repeat(1025)],
    ])('rejects %s before network work', async (_kind, resourceId) => {
      globalThis.fetch = jest.fn();

      await expect(qurl.revokeResource(resourceId)).rejects.toThrow(/Invalid resource ID format/);
      expect(globalThis.fetch).not.toHaveBeenCalled();
    });

    it('reports a 404 from the resource endpoint', async () => {
      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: false,
        status: 404,
        headers: { get: () => null },
        json: async () => ({
          error: {
            status: 404,
            code: 'not_found',
            title: 'HTTP 404',
            detail: 'sensitive response detail',
          },
        }),
      });

      const thrown = await qurl.revokeResource(CRID_RESOURCE_ID).then(
        () => null,
        (error) => error,
      );

      expect(thrown).toEqual(expect.any(Error));
      expect(thrown.status).toBe(404);
      expect(thrown.message).toMatch(/qURL API DELETE.*failed.*404/);
      expect(thrown.message).not.toContain('sensitive response detail');
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
    });
  });
});

describe('Connector client', () => {
  let connector;

  beforeEach(() => {
    jest.resetModules();
    jest.mock('../src/config', () => ({
      CONNECTOR_URL: 'https://connector.test.local',
      QURL_API_KEY: 'test-api-key',
    }));
    jest.mock('../src/logger', () => ({
      info: jest.fn(),
      warn: jest.fn(),
      error: jest.fn(),
      debug: jest.fn(),
      audit: jest.fn(),
    }));
    jest.mock('form-data', () => {
      return jest.fn().mockImplementation(() => ({
        append: jest.fn(),
        getHeaders: jest.fn(() => ({ 'content-type': 'multipart/form-data' })),
      }));
    });

    connector = require('../src/connector');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  describe('uploadToConnector', () => {
    it('downloads from source URL then uploads to connector', async () => {
      globalThis.fetch = jest.fn()
        .mockResolvedValueOnce({
          ok: true,
          headers: { get: jest.fn(() => '0') },
          arrayBuffer: async () => new ArrayBuffer(0),
        })
        .mockResolvedValueOnce({
          ok: true,
          json: async () => ({
            success: true,
            hash: 'abc123',
            resource_id: 'conn-res-1',
          }),
        });

      const result = await connector.uploadToConnector(
        'https://cdn.discordapp.com/file.png',
        'photo.png',
        'image/png',
      );

      expect(globalThis.fetch).toHaveBeenCalledTimes(2);

      expect(globalThis.fetch.mock.calls[0][0]).toBe('https://cdn.discordapp.com/file.png');

      const [uploadUrl, uploadOpts] = globalThis.fetch.mock.calls[1];
      expect(uploadUrl).toBe('https://connector.test.local/api/upload');
      expect(uploadOpts.method).toBe('POST');

      expect(result.success).toBe(true);
      expect(result.resource_id).toBe('conn-res-1');
    });

    it.each(['uploadToConnector', 'downloadAndUpload'])('%s records the CDN status without attempting an upload', async (method) => {
      globalThis.fetch = jest.fn().mockResolvedValueOnce({
        ok: false,
        status: 403,
      });

      await expect(connector[method]('https://cdn.discordapp.com/file.png', 'f.png', 'image/png'))
        .rejects.toMatchObject({ cdnStatus: 403, message: 'Failed to download from Discord CDN: 403' });
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
    });

    it('throws when connector upload fails', async () => {
      globalThis.fetch = jest.fn()
        .mockResolvedValueOnce({
          ok: true,
          headers: { get: jest.fn(() => '0') },
          arrayBuffer: async () => new ArrayBuffer(0),
        })
        .mockResolvedValueOnce({
          ok: false,
          status: 500,
          text: async () => 'Server Error',
        });

      await expect(connector.uploadToConnector('https://cdn.discordapp.com/f.png', 'f.png', 'image/png'))
        .rejects.toThrow(/Connector upload failed.*500/);
    });

    it('throws when connector returns success: false', async () => {
      globalThis.fetch = jest.fn()
        .mockResolvedValueOnce({
          ok: true,
          headers: { get: jest.fn(() => '0') },
          arrayBuffer: async () => new ArrayBuffer(0),
        })
        .mockResolvedValueOnce({
          ok: true,
          json: async () => ({ success: false }),
        });

      await expect(connector.uploadToConnector('https://cdn.discordapp.com/f.png', 'f.png', 'image/png'))
        .rejects.toThrow(/success: false/);
    });
  });

  describe('mintLinks', () => {
    it.each([
      ['a non-string resource ID', 12345],
      ['an overlong resource ID', 'a'.repeat(1025)],
    ])('rejects %s before minting', async (_kind, resourceId) => {
      globalThis.fetch = jest.fn();

      await expect(connector.mintLinks(resourceId, { expiresAt: 'date', n: 1 }))
        .rejects.toThrow(/Invalid resource ID format/);
      expect(globalThis.fetch).not.toHaveBeenCalled();
    });

    it('sends POST with correct body and returns links', async () => {
      const mockLinks = [
        { qurl_id: 'q_1', qurl_link: 'https://q.test/1', expires_at: new Date(Date.now() + 86400000).toISOString() },
        { qurl_id: 'q_2', qurl_link: 'https://q.test/2', expires_at: new Date(Date.now() + 86400000).toISOString() },
      ];

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ success: true, links: mockLinks }),
      });

      const result = await connector.mintLinks('conn-res-1', { expiresAt: '2026-01-16T00:00:00.000Z', n: 2 });

      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const [url, opts] = globalThis.fetch.mock.calls[0];
      expect(url).toBe('https://connector.test.local/api/mint_link/conn-res-1');
      expect(opts.method).toBe('POST');
      const body = JSON.parse(opts.body);
      expect(body.expires_at).toBe('2026-01-16T00:00:00.000Z');
      expect(body.n).toBe(2);
      expect(body.one_time_use).toBe(true);
      expect(result).toEqual(mockLinks);
    });

    it('throws on API error', async () => {
      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: false,
        status: 400,
        text: async () => 'Bad Request',
      });

      await expect(connector.mintLinks('bad', { expiresAt: 'date', n: 1 }))
        .rejects.toThrow(/Connector mint_link failed.*400/);
    });

    it('throws when success is false', async () => {
      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ success: false }),
      });

      await expect(connector.mintLinks('id', { expiresAt: 'date', n: 1 }))
        .rejects.toThrow(/success: false/);
    });
  });
});

describe('Places client', () => {
  let places;
  const configModule = require('../src/config');

  beforeEach(() => {
    jest.resetModules();
    jest.mock('../src/logger', () => ({
      info: jest.fn(),
      warn: jest.fn(),
      error: jest.fn(),
      debug: jest.fn(),
      audit: jest.fn(),
    }));
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  describe('searchPlaces', () => {
    it('calls Google Places API with correct parameters', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: 'test-google-key',
      }));
      places = require('../src/places');

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({
          status: 'OK',
          predictions: [
            {
              place_id: 'ChIJ1',
              structured_formatting: {
                main_text: 'Eiffel Tower',
                secondary_text: 'Paris, France',
              },
              description: 'Eiffel Tower, Paris, France',
            },
          ],
        }),
      });

      const results = await places.searchPlaces('Eiffel Tower');

      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const calledUrl = globalThis.fetch.mock.calls[0][0];
      expect(calledUrl).toContain('maps.googleapis.com/maps/api/place/autocomplete');
      expect(calledUrl).toContain('input=Eiffel');
      expect(calledUrl).toContain('key=test-google-key');
      expect(calledUrl).toContain('types=');

      expect(results).toHaveLength(1);
      expect(results[0].placeId).toBe('ChIJ1');
      expect(results[0].name).toBe('Eiffel Tower');
      expect(results[0].address).toBe('Paris, France');
    });

    it('returns empty array when API key is not set', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: undefined,
      }));
      places = require('../src/places');

      const results = await places.searchPlaces('test');
      expect(results).toEqual([]);
    });

    it('throws on HTTP error', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: 'key',
      }));
      places = require('../src/places');

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: false,
        status: 500,
      });

      await expect(places.searchPlaces('test')).rejects.toThrow(/Places API error: 500/);
    });

    it('throws on non-OK API status', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: 'key',
      }));
      places = require('../src/places');

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ status: 'REQUEST_DENIED' }),
      });

      await expect(places.searchPlaces('test')).rejects.toThrow(/Places API status: REQUEST_DENIED/);
    });

    it('returns empty array for ZERO_RESULTS', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: 'key',
      }));
      places = require('../src/places');

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ status: 'ZERO_RESULTS', predictions: [] }),
      });

      const results = await places.searchPlaces('xyznonexistent');
      expect(results).toEqual([]);
    });

    it('handles missing structured_formatting', async () => {
      jest.mock('../src/config', () => ({
        GOOGLE_MAPS_API_KEY: 'key',
      }));
      places = require('../src/places');

      globalThis.fetch = jest.fn().mockResolvedValue({
        ok: true,
        json: async () => ({
          status: 'OK',
          predictions: [
            {
              place_id: 'p1',
              description: 'Some Place, Country',
            },
          ],
        }),
      });

      const results = await places.searchPlaces('some');
      expect(results[0].name).toBe('Some Place, Country');
      expect(results[0].address).toBe('');
    });
  });
});

describe('handleAddRecipients', () => {
  let handleAddRecipients;
  let mockDb;
  let mockMintLinks;
  let mockDownloadAndUpload;
  let mockReUploadBuffer;
  let mockUploadJsonToConnector;
  let mockCreateOneTimeLink;
  let mockSendDM;

  beforeEach(() => {
    jest.resetModules();

    jest.mock('../src/config', () => ({
      QURL_API_KEY: 'test-api-key',
      QURL_ENDPOINT: 'https://api.test.local',
      CONNECTOR_URL: 'https://connector.test.local',
      GOOGLE_MAPS_API_KEY: 'test-google-key',
      QURL_SEND_COOLDOWN_MS: 30000,
      QURL_DETECT_COOLDOWN_MS: 30000,
      QURL_SEND_MAX_RECIPIENTS: 50,
    }));

    jest.mock('../src/logger', () => ({
      info: jest.fn(),
      warn: jest.fn(),
      error: jest.fn(),
      debug: jest.fn(),
      audit: jest.fn(),
    }));

    jest.mock('discord.js', () => ({
      SlashCommandBuilder: jest.fn().mockImplementation(() => {
        const builder = {
          setName: jest.fn().mockReturnThis(),
          setDescription: jest.fn().mockReturnThis(),
          addSubcommand: jest.fn().mockReturnThis(),
          addStringOption: jest.fn().mockReturnThis(),
          addUserOption: jest.fn().mockReturnThis(),
          addAttachmentOption: jest.fn().mockReturnThis(),
          addIntegerOption: jest.fn().mockReturnThis(),
          setDefaultMemberPermissions: jest.fn().mockReturnThis(),
          toJSON: jest.fn().mockReturnValue({}),
        };
        return builder;
      }),
      EmbedBuilder: jest.fn().mockImplementation(() => ({
        setColor: jest.fn().mockReturnThis(),
        setTitle: jest.fn().mockReturnThis(),
        setDescription: jest.fn().mockReturnThis(),
        setAuthor: jest.fn().mockReturnThis(),
        addFields: jest.fn().mockReturnThis(),
        setFooter: jest.fn().mockReturnThis(),
        setTimestamp: jest.fn().mockReturnThis(),
        setThumbnail: jest.fn().mockReturnThis(),
        setURL: jest.fn().mockReturnThis(),
      })),
      MessageFlags: jest.requireActual('discord.js').MessageFlags,
      PermissionFlagsBits: { ManageRoles: 1n, Administrator: 8n },
      ActionRowBuilder: jest.fn().mockImplementation(() => {
        const row = { components: [], addComponents: jest.fn(function (...args) {
          row.components.push(...args.flat());
          return row;
        }) };
        return row;
      }),
      ButtonBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setLabel: jest.fn().mockReturnThis(),
        setEmoji: jest.fn().mockReturnThis(),
        setStyle: jest.fn().mockReturnThis(),
        setURL: jest.fn().mockReturnThis(),
      })),
      ButtonStyle: { Primary: 1, Secondary: 2, Success: 3, Danger: 4, Link: 5 },
      ComponentType: { Button: 2, StringSelect: 3, UserSelect: 5 },
      StringSelectMenuBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setPlaceholder: jest.fn().mockReturnThis(),
        addOptions: jest.fn().mockReturnThis(),
      })),
      UserSelectMenuBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setPlaceholder: jest.fn().mockReturnThis(),
        setMinValues: jest.fn().mockReturnThis(),
        setMaxValues: jest.fn().mockReturnThis(),
        setDefaultValues: jest.fn().mockReturnThis(),
        addDefaultUsers: jest.fn().mockReturnThis(),
      })),
      MentionableSelectMenuBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setPlaceholder: jest.fn().mockReturnThis(),
        setMinValues: jest.fn().mockReturnThis(),
        setMaxValues: jest.fn().mockReturnThis(),
      })),
      ModalBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setTitle: jest.fn().mockReturnThis(),
        addComponents: jest.fn().mockReturnThis(),
      })),
      TextInputBuilder: jest.fn().mockImplementation(() => ({
        setCustomId: jest.fn().mockReturnThis(),
        setLabel: jest.fn().mockReturnThis(),
        setPlaceholder: jest.fn().mockReturnThis(),
        setStyle: jest.fn().mockReturnThis(),
        setMaxLength: jest.fn().mockReturnThis(),
        setRequired: jest.fn().mockReturnThis(),
      })),
      TextInputStyle: { Short: 1, Paragraph: 2 },
    }));

    mockDb = {
      getSendConfig: jest.fn(),
      saveSendConfig: jest.fn(),
      recordQURLSend: jest.fn(),
      recordQURLSendBatch: jest.fn(),
    getSendRecipient: jest.fn().mockResolvedValue(undefined),
      updateSendDMStatus: jest.fn(),
      markSendDMDelivered: jest.fn(),
      getRecentSends: jest.fn(() => []),
      getSendResourceIds: jest.fn(() => []),
    };
    jest.mock('../src/store', () => mockDb);

    mockSendDM = jest.fn().mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });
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
    jest.mock('../src/discord-rest', () => ({
      editDM: jest.fn().mockResolvedValue({ ok: true }),
    }));

    mockCreateOneTimeLink = jest.fn();
    jest.mock('../src/qurl', () => ({
      createOneTimeLink: mockCreateOneTimeLink,
      revokeResource: jest.fn(),
    }));

    mockMintLinks = jest.fn();
    mockDownloadAndUpload = jest.fn();
    mockReUploadBuffer = jest.fn();
    mockUploadJsonToConnector = jest.fn();
    jest.mock('../src/connector', () => ({
      uploadToConnector: jest.fn(),
      downloadAndUpload: mockDownloadAndUpload,
      reUploadBuffer: mockReUploadBuffer,
      mintLinks: mockMintLinks,
      uploadJsonToConnector: mockUploadJsonToConnector,
      isAllowedSourceUrl: (url) => typeof url === 'string' && url.startsWith('https://cdn.discordapp.com'),
    }));

    jest.mock('../src/places', () => ({
      searchPlaces: jest.fn(),
    }));

    jest.mock('form-data', () => {
      return jest.fn().mockImplementation(() => ({
        append: jest.fn(),
        getHeaders: jest.fn(() => ({ 'content-type': 'multipart/form-data; boundary=---' })),
      }));
    });

    const commands = require('../src/commands');
    handleAddRecipients = commands._test.handleAddRecipients;
  });

  function makeUsersCollection(users) {
    const map = new Map(users.map(u => [u.id, u]));
    map.filter = function (fn) {
      const filtered = new Map();
      for (const [k, v] of this) {
        if (fn(v, k, this)) filtered.set(k, v);
      }
      filtered.filter = map.filter.bind(filtered);
      filtered.map = map.map.bind(filtered);
      return filtered;
    };
    map.map = function (fn) {
      const arr = [];
      for (const [k, v] of this) {
        arr.push(fn(v, k, this));
      }
      return arr;
    };
    return map;
  }

  const mockOriginalInteraction = {
    user: { id: 'sender-1', username: 'TestSender' },
    channelId: 'ch-99',
  };

  it('returns error when send config is not found', async () => {
    mockDb.getSendConfig.mockReturnValue(undefined);

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'user1' },
    ]);

    const result = await handleAddRecipients('nonexistent-send', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('Send configuration not found.');
  });

  it('returns error when all recipients are bots', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      actual_url: 'https://example.com',
      expires_in: '24h',
    });

    const users = makeUsersCollection([
      { id: 'bot-1', bot: true, username: 'BotUser' },
      { id: 'bot-2', bot: true, username: 'AnotherBot' },
    ]);

    const result = await handleAddRecipients('send-1', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('No valid recipients selected (bots and yourself are excluded).');
  });

  it('returns error when only recipient is the sender', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      actual_url: 'https://example.com',
      expires_in: '24h',
    });

    const users = makeUsersCollection([
      { id: 'sender-1', bot: false, username: 'SenderSelf' },
    ]);

    const result = await handleAddRecipients('send-1', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('No valid recipients selected (bots and yourself are excluded).');
  });

  it('returns error when all recipients are bots or sender', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      actual_url: 'https://example.com',
      expires_in: '24h',
    });

    const users = makeUsersCollection([
      { id: 'sender-1', bot: false, username: 'SenderSelf' },
      { id: 'bot-1', bot: true, username: 'BotUser' },
    ]);

    const result = await handleAddRecipients('send-1', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('No valid recipients selected (bots and yourself are excluded).');
  });

  it('file send: mints new links via connector and delivers DMs', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'file',
      connector_resource_id: 'conn-res-42',
      actual_url: null,
      expires_in: '6h',
      personal_message: 'Here is the file',
      location_name: null,
      attachment_name: 'report.pdf',
      attachment_content_type: 'application/pdf',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/report.pdf',
    });

    mockDownloadAndUpload.mockResolvedValue({
      resource_id: 'conn-res-43',
      fileBuffer: new ArrayBuffer(8),
    });

    mockMintLinks.mockResolvedValue([
      { qurl_id: 'q_mint_1', qurl_link: 'https://q.test/mint-1', expires_at: new Date(Date.now() + 86400000).toISOString() },
      { qurl_id: 'q_mint_2', qurl_link: 'https://q.test/mint-2', expires_at: new Date(Date.now() + 86400000).toISOString() },
    ]);

    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Alice' },
      { id: 'rcpt-2', bot: false, username: 'Bob' },
    ]);

    const result = await handleAddRecipients('send-file-1', users, mockOriginalInteraction, 'test-api-key');

    expect(mockDownloadAndUpload).toHaveBeenCalledWith(
      'https://cdn.discordapp.com/attachments/1/2/report.pdf',
      'report.pdf',
      'application/pdf',
      'test-api-key',
      null,
    );
    expect(mockMintLinks).toHaveBeenCalledWith('conn-res-43', { expiresAt: expect.any(String), n: 2, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(mockCreateOneTimeLink).not.toHaveBeenCalled();
    expect(mockSendDM).toHaveBeenCalledTimes(2);
    expect(mockDb.recordQURLSendBatch).toHaveBeenCalledTimes(1);
    expect(mockDb.recordQURLSendBatch.mock.calls[0][0]).toHaveLength(2);
    expect(result.msg).toMatch(/Added 2 recipients/);
  });

  it('file send: inherits the original send\'s self-destruct timer into the re-upload', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'file',
      connector_resource_id: 'conn-res-42',
      actual_url: null,
      expires_in: '6h',
      personal_message: null,
      location_name: null,
      attachment_name: 'report.pdf',
      attachment_content_type: 'application/pdf',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/report.pdf',
      self_destruct_seconds: 30,
    });
    mockDownloadAndUpload.mockResolvedValue({ resource_id: 'conn-res-44', fileBuffer: new ArrayBuffer(8) });
    mockMintLinks.mockResolvedValue([{ qurl_id: 'q_mint_3', qurl_link: 'https://q.test/mint-3', expires_at: new Date(Date.now() + 86400000).toISOString() }]);
    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-3', bot: false, username: 'Carol' },
    ]);

    await handleAddRecipients('send-file-2', users, mockOriginalInteraction, 'test-api-key');

    expect(mockDownloadAndUpload).toHaveBeenCalledWith(
      'https://cdn.discordapp.com/attachments/1/2/report.pdf',
      'report.pdf',
      'application/pdf',
      'test-api-key',
      30,
    );
    expect(mockMintLinks).toHaveBeenCalledWith(
      'conn-res-44',
      { expiresAt: expect.any(String), n: 1, apiKey: 'test-api-key', selfDestructSeconds: 30 },
    );
  });

  it('URL send: uploads location JSON and mints links', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: 'https://example.com/doc',
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
    });

    mockUploadJsonToConnector.mockResolvedValue({
      resource_id: 'res-loc-1',
      hash: 'loc-hash',
    });
    mockMintLinks.mockResolvedValue([{ qurl_id: 'q_otl_1', qurl_link: 'https://q.test/otl-1', expires_at: new Date(Date.now() + 86400000).toISOString() }]);
    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Charlie' },
    ]);

    const result = await handleAddRecipients('send-url-1', users, mockOriginalInteraction, 'test-api-key');

    expect(mockUploadJsonToConnector).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'google-map', url: 'https://example.com/doc' }),
      'location.json', 'test-api-key',
      null,
    );
    expect(mockMintLinks).toHaveBeenCalledWith('res-loc-1', { expiresAt: expect.any(String), n: 1, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(mockSendDM).toHaveBeenCalledTimes(1);
    expect(mockDb.recordQURLSendBatch).toHaveBeenCalledTimes(1);
    expect(mockDb.recordQURLSendBatch.mock.calls[0][0]).toHaveLength(1);
    expect(result.msg).toMatch(/Added 1 recipient/);
  });

  it('URL/maps send: inherits the original send\'s self-destruct timer into the re-upload', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: 'https://example.com/doc',
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
      self_destruct_seconds: 300,
    });
    mockUploadJsonToConnector.mockResolvedValue({ resource_id: 'res-loc-2', hash: 'loc-hash' });
    mockMintLinks.mockResolvedValue([{ qurl_id: 'q_otl_2', qurl_link: 'https://q.test/otl-2', expires_at: new Date(Date.now() + 86400000).toISOString() }]);
    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-2', bot: false, username: 'Dave' },
    ]);

    await handleAddRecipients('send-url-2', users, mockOriginalInteraction, 'test-api-key');

    expect(mockUploadJsonToConnector).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'google-map', url: 'https://example.com/doc' }),
      'location.json',
      'test-api-key',
      300,
    );
    expect(mockMintLinks).toHaveBeenCalledWith(
      'res-loc-2',
      { expiresAt: expect.any(String), n: 1, apiKey: 'test-api-key', selfDestructSeconds: 300 },
    );
  });

  it('maps send: uploads location JSON with location_name and mints links', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'maps',
      connector_resource_id: null,
      actual_url: 'https://www.google.com/maps/place/Eiffel+Tower',
      expires_in: '1h',
      personal_message: null,
      location_name: 'Eiffel Tower',
      attachment_name: null,
    });

    mockUploadJsonToConnector.mockResolvedValue({
      resource_id: 'conn-loc-maps',
      hash: 'h-maps',
      success: true,
    });
    mockMintLinks.mockResolvedValue([{ qurl_id: 'q_maps_1', qurl_link: 'https://q.test/maps-1', expires_at: new Date(Date.now() + 86400000).toISOString() }]);
    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Dana' },
    ]);

    const result = await handleAddRecipients('send-maps-1', users, mockOriginalInteraction, 'test-api-key');

    expect(mockUploadJsonToConnector).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'google-map', url: 'https://www.google.com/maps/place/Eiffel+Tower', name: 'Eiffel Tower' }),
      'location.json', 'test-api-key',
      null,
    );
    expect(mockMintLinks).toHaveBeenCalledWith('conn-loc-maps', { expiresAt: expect.any(String), n: 1, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(mockCreateOneTimeLink).not.toHaveBeenCalled();
    expect(result.msg).toMatch(/Added 1 recipient/);
  });

  it('reports partial DM failures', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: 'https://example.com',
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
    });

    mockUploadJsonToConnector.mockResolvedValue({ resource_id: 'conn-loc-partial', hash: 'hp', success: true });
    mockMintLinks.mockResolvedValue([
      { qurl_id: 'q_link1', qurl_link: 'https://q.test/link1', expires_at: new Date(Date.now() + 86400000).toISOString() },
      { qurl_id: 'q_link2', qurl_link: 'https://q.test/link2', expires_at: new Date(Date.now() + 86400000).toISOString() },
    ]);

    mockSendDM
      .mockResolvedValueOnce({ ok: true, channelId: 'dm-c-1', messageId: 'dm-m-1' })
      .mockResolvedValueOnce({ ok: false });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Alice' },
      { id: 'rcpt-2', bot: false, username: 'Bob' },
    ]);

    const result = await handleAddRecipients('send-partial', users, mockOriginalInteraction, 'test-api-key');

    expect(result.msg).toMatch(/Added 1 recipient/);
    expect(result.msg).toMatch(/1 could not be reached/);
    expect(mockDb.markSendDMDelivered).toHaveBeenCalledWith('send-partial', 'rcpt-1', 'dm-c-1', 'dm-m-1');
    expect(mockDb.updateSendDMStatus).toHaveBeenCalledWith('send-partial', 'rcpt-2', 'failed');
  });

  it('returns error when send config is incomplete (no connector_resource_id and no actual_url)', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: null,
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
    });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Eve' },
    ]);

    const result = await handleAddRecipients('send-broken', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('Cannot add recipients \u2014 send configuration is incomplete.');
  });

  it('filters bots from mixed collection and sends only to real users', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: 'https://example.com',
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
    });

    mockUploadJsonToConnector.mockResolvedValue({ resource_id: 'conn-loc-mixed', hash: 'hm', success: true });
    mockMintLinks.mockResolvedValue([
      { qurl_id: 'q_link1', qurl_link: 'https://q.test/link1', expires_at: new Date(Date.now() + 86400000).toISOString() },
      { qurl_id: 'q_link2', qurl_link: 'https://q.test/link2', expires_at: new Date(Date.now() + 86400000).toISOString() },
    ]);

    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Alice' },
      { id: 'bot-1', bot: true, username: 'MusicBot' },
      { id: 'rcpt-2', bot: false, username: 'Bob' },
      { id: 'sender-1', bot: false, username: 'SenderSelf' },
    ]);

    const result = await handleAddRecipients('send-mixed', users, mockOriginalInteraction, 'test-api-key');

    expect(mockSendDM).toHaveBeenCalledTimes(2);
    expect(mockUploadJsonToConnector).toHaveBeenCalledTimes(1);
    expect(mockMintLinks).toHaveBeenCalledWith('conn-loc-mixed', { expiresAt: expect.any(String), n: 2, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(result.msg).toMatch(/Added 2 recipients/);
  });

  it('returns failure message when link creation throws', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'file',
      connector_resource_id: 'conn-res-1',
      actual_url: null,
      expires_in: '6h',
      personal_message: null,
      location_name: null,
      attachment_name: 'file.bin',
      attachment_content_type: 'application/octet-stream',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/file.bin',
    });

    mockDownloadAndUpload.mockResolvedValue({ resource_id: 'new-res', fileBuffer: new ArrayBuffer(4) });
    const partialErr = new Error('Connector mint_link failed (502)');
    partialErr.status = 502;
    partialErr.partialLinkCount = 2;
    partialErr.partialQurlIds = ['q_partial_one', 'q_partial_two'];
    mockMintLinks.mockRejectedValue(partialErr);

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Alice' },
    ]);

    const result = await handleAddRecipients('send-fail', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toMatch(/Failed to prepare links/);

    const logger = require('../src/logger');
    expect(logger.error).toHaveBeenCalledWith(
      'addRecipients file re-upload failed',
      expect.objectContaining({
        sendId: 'send-fail',
        status: 502,
        partial_link_count: 2,
        partial_qurl_ids: ['q_partial_one', 'q_partial_two'],
      }),
    );
    expect(JSON.stringify(logger.error.mock.calls)).not.toContain('qurl.link');
    expect(JSON.stringify(logger.error.mock.calls)).not.toContain('at_secret');
  });

  describe('apiDetail log-safety on both ERROR sites', () => {
    const FILE_CONFIG = {
      resource_type: 'file',
      connector_resource_id: 'conn-res-1',
      actual_url: null,
      expires_in: '6h',
      personal_message: null,
      location_name: null,
      attachment_name: 'file.bin',
      attachment_content_type: 'application/octet-stream',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/file.bin',
    };
    const MAPS_CONFIG = {
      resource_type: 'maps',
      connector_resource_id: null,
      actual_url: 'https://www.google.com/maps/place/Eiffel+Tower',
      expires_in: '1h',
      personal_message: null,
      location_name: 'Eiffel Tower',
      attachment_name: null,
    };
    const RAW = 'RAW-UNREDACTED-BODY lv_live_secretsecretsecretsecret';
    const sites = [
      ['file', 'addRecipients file re-upload failed', FILE_CONFIG, () => mockDownloadAndUpload],
      ['location', 'Failed to create links for additional recipients', MAPS_CONFIG, () => mockUploadJsonToConnector],
    ];
    const errWith = (fields) => Object.assign(new Error('upload failed'), fields);
    async function runSite(config, uploadMock, err) {
      mockDb.getSendConfig.mockReturnValue(config);
      uploadMock().mockRejectedValue(err);
      await handleAddRecipients('send-detail', makeUsersCollection([{ id: 'rcpt-1', bot: false, username: 'Alice' }]), mockOriginalInteraction, 'test-api-key');
      const logger = require('../src/logger');
      return logger.error.mock.calls;
    }
    const callFor = (calls, msg) => calls.find(c => c[0] === msg);

    it.each(sites)('%s site logs a connector-redacted apiDetail', async (_k, msg, config, uploadMock) => {
      const calls = await runSite(config, uploadMock, errWith({
        apiCode: 'qurl_creation_failed', status: 400, apiDetail: 'qURL API error (400): bad field', apiDetailRedacted: true,
      }));
      expect(callFor(calls, msg)[1]).toEqual(expect.objectContaining({
        apiCode: 'qurl_creation_failed', status: 400, apiDetail: 'qURL API error (400): bad field',
      }));
    });

    it.each(sites)('%s site never logs apiDetail for quota_exceeded (unredacted body text)', async (_k, msg, config, uploadMock) => {
      const calls = await runSite(config, uploadMock, errWith({ apiCode: 'quota_exceeded', apiDetail: RAW }));
      expect(callFor(calls, msg)[1]).not.toHaveProperty('apiDetail');
      expect(JSON.stringify(calls)).not.toContain('RAW-UNREDACTED-BODY');
    });

    it.each(sites)('%s site never logs a body-claimed qurl_creation_failed apiDetail without the local marker', async (_k, msg, config, uploadMock) => {
      const calls = await runSite(config, uploadMock, errWith({ apiCode: 'qurl_creation_failed', apiDetail: RAW }));
      expect(callFor(calls, msg)[1]).not.toHaveProperty('apiDetail');
      expect(JSON.stringify(calls)).not.toContain('RAW-UNREDACTED-BODY');
    });
  });

  it('file send: batches > 10 new recipients into multiple mintLinks calls', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'file',
      connector_resource_id: 'conn-res-50',
      actual_url: null,
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: 'big.pdf',
      attachment_content_type: 'application/pdf',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/big.pdf',
    });

    const userList = [];
    for (let i = 0; i < 12; i++) {
      userList.push({ id: `rcpt-${i}`, bot: false, username: `User${i}` });
    }

    const fileBuffer = new ArrayBuffer(16);
    mockDownloadAndUpload.mockResolvedValue({ resource_id: 'new-res-A', fileBuffer });
    mockReUploadBuffer.mockResolvedValue({ resource_id: 'new-res-B' });

    const batch1Links = Array.from({ length: 10 }, (_, i) => ({ qurl_id: `q_r_${i}`, qurl_link: `https://q.test/r-${i}`, expires_at: new Date(Date.now() + 86400000).toISOString() }));
    const batch2Links = Array.from({ length: 2 }, (_, i) => ({ qurl_id: `q_r2_${i}`, qurl_link: `https://q.test/r2-${i}`, expires_at: new Date(Date.now() + 86400000).toISOString() }));
    mockMintLinks
      .mockResolvedValueOnce(batch1Links)
      .mockResolvedValueOnce(batch2Links);

    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection(userList);
    const result = await handleAddRecipients('send-batch', users, mockOriginalInteraction, 'test-api-key');

    expect(mockDownloadAndUpload).toHaveBeenCalledTimes(1);
    expect(mockReUploadBuffer).not.toHaveBeenCalled();
    expect(mockMintLinks).toHaveBeenCalledTimes(2);
    expect(mockMintLinks).toHaveBeenCalledWith('new-res-A', { expiresAt: expect.any(String), n: 10, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(mockMintLinks).toHaveBeenCalledWith('new-res-A', { expiresAt: expect.any(String), n: 2, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(result.msg).toMatch(/Added 12 recipients/);
  });

  it('file send: addRecipients works for ≤ 10 new recipients', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'file',
      connector_resource_id: 'conn-res-ok',
      actual_url: null,
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: 'thing.pdf',
      attachment_content_type: 'application/pdf',
      attachment_url: 'https://cdn.discordapp.com/attachments/1/2/thing.pdf',
    });

    const userList = [];
    for (let i = 0; i < 8; i++) {
      userList.push({ id: `rcpt-${i}`, bot: false, username: `User${i}` });
    }

    mockDownloadAndUpload.mockResolvedValue({ resource_id: 'new-res-C', fileBuffer: new ArrayBuffer(8) });
    const links = Array.from({ length: 8 }, (_, i) => ({ qurl_id: `q_l_${i}`, qurl_link: `https://q.test/l-${i}`, expires_at: new Date(Date.now() + 86400000).toISOString() }));
    mockMintLinks.mockResolvedValueOnce(links);
    mockSendDM.mockResolvedValue({ ok: true, channelId: 'dm-c', messageId: 'dm-m' });

    const users = makeUsersCollection(userList);
    const result = await handleAddRecipients('send-ok', users, mockOriginalInteraction, 'test-api-key');

    expect(mockDownloadAndUpload).toHaveBeenCalledTimes(1);
    expect(mockMintLinks).toHaveBeenCalledTimes(1);
    expect(mockMintLinks).toHaveBeenCalledWith('new-res-C', { expiresAt: expect.any(String), n: 8, apiKey: 'test-api-key', selfDestructSeconds: null });
    expect(mockSendDM).toHaveBeenCalledTimes(8);
    expect(result.msg).toMatch(/Added 8 recipients/);
  });

  it('URL send: returns failure when uploadJsonToConnector rejects', async () => {
    mockDb.getSendConfig.mockReturnValue({
      resource_type: 'url',
      connector_resource_id: null,
      actual_url: 'https://example.com/failing',
      expires_in: '24h',
      personal_message: null,
      location_name: null,
      attachment_name: null,
    });

    mockUploadJsonToConnector.mockRejectedValue(new Error('Connector upload failed'));

    const users = makeUsersCollection([
      { id: 'rcpt-1', bot: false, username: 'Alice' },
      { id: 'rcpt-2', bot: false, username: 'Bob' },
    ]);

    const result = await handleAddRecipients('send-allfail', users, mockOriginalInteraction, 'test-api-key');
    expect(result.msg).toBe('Failed to create links for new recipients.');
    expect(mockSendDM).not.toHaveBeenCalled();
  });
});

describe('isGoogleMapsURL — additional URL parsing', () => {
  it('matches google.com.au/maps (two-part country TLD)', () => {
    expect(isGoogleMapsURL('https://www.google.com.au/maps/place/Sydney')).toBe(true);
    expect(isGoogleMapsURL('https://google.com.au/maps?q=melbourne')).toBe(true);
  });

  it('matches google.co.in/maps', () => {
    expect(isGoogleMapsURL('https://google.co.in/maps/place/TajMahal')).toBe(true);
  });

  it('matches maps.google.com.au', () => {
    expect(isGoogleMapsURL('https://maps.google.com.au/?q=sydney')).toBe(true);
  });

  it('matches maps.google.co.in', () => {
    expect(isGoogleMapsURL('https://maps.google.co.in/')).toBe(true);
  });

  it('rejects ftp://google.com/maps (protocol check)', () => {
    expect(isGoogleMapsURL('ftp://google.com/maps')).toBe(false);
    expect(isGoogleMapsURL('ftp://www.google.com/maps/place/test')).toBe(false);
  });

  it('rejects file:// protocol', () => {
    expect(isGoogleMapsURL('file://google.com/maps')).toBe(false);
  });

  it('rejects data: protocol', () => {
    expect(isGoogleMapsURL('data:text/html,google.com/maps')).toBe(false);
  });

  it('rejects google.com without /maps path', () => {
    expect(isGoogleMapsURL('https://www.google.com.au/search?q=maps')).toBe(false);
  });

  it('handles uppercase in hostname', () => {
    expect(isGoogleMapsURL('https://WWW.GOOGLE.COM/maps/place/test')).toBe(true);
  });

  it('handles trailing slash on maps path', () => {
    expect(isGoogleMapsURL('https://google.com.au/maps/')).toBe(true);
  });

  it('handles google.de/maps (single-part TLD)', () => {
    expect(isGoogleMapsURL('https://google.de/maps/place/Berlin')).toBe(true);
  });
});
