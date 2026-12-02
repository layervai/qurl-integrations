// Exercise the actual live-suite assertions without credentials or network calls.
describe.each([
  { name: 'preserved inline admin image', digest: 'sha256:f6b2b25eca46b5be7501980cab5461e60a6c236682ff1b26ed9dbdf6ea3d5437', inline: true },
  { name: 'split admin image', digest: 'sha256:' + 'a'.repeat(64), inline: false },
])('$name', ({ digest, inline }) => {
  const previous = { digest: process.env.E2E_DISCORD_DEPLOYED_IMAGE_DIGEST, map: process.env.MAP_COMMAND_ENABLED, detect: process.env.DETECT_COMMAND_ENABLED };
  beforeAll(() => {
    process.env.MAP_COMMAND_ENABLED = 'false';
    process.env.DETECT_COMMAND_ENABLED = 'false';
  });
  afterAll(() => {
    for (const [key, value] of Object.entries({ E2E_DISCORD_DEPLOYED_IMAGE_DIGEST: previous.digest, MAP_COMMAND_ENABLED: previous.map, DETECT_COMMAND_ENABLED: previous.detect })) {
      if (value === undefined) delete process.env[key]; else process.env[key] = value;
    }
  });
  jest.isolateModules(() => {
    process.env.E2E_DISCORD_DEPLOYED_IMAGE_DIGEST = digest;
    jest.doMock('../helpers/env', () => ({ loadEnv: () => ({ BOT_TOKEN: 'fixture', BOT_CLIENT_ID: 'bot', GUILD_ID: 'guild' }) }));
    const subcommands = ['help', 'revoke', 'send', ...(inline ? ['setup', 'status'] : [])];
    jest.doMock('../helpers/discord-api', () => ({
      DiscordApiError: class extends Error {},
      getMe: async () => ({ id: 'bot' }),
      api: async (_token: string, _method: string, path: string) => path.includes('/guilds/') ? [] : [
        { name: 'qurl', type: 1, options: subcommands.map(name => ({ name, type: 1 })) },
        ...(!inline ? [{ name: 'qurl-admin', type: 1, default_member_permissions: '32', options: ['setup', 'status'].map(name => ({ name, type: 1 })) }] : []),
      ],
    }));
    require('../tests/discord-commands.smoke.test');
  });
});
