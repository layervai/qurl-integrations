import { loadEnv } from '../helpers/env';
import { api, getMe, DiscordApiError } from '../helpers/discord-api';
import { usesInlineAdminCommands } from '../helpers/discord-command-layout';

// Discord application-command option type for a subcommand.
// https://discord.com/developers/docs/interactions/application-commands#application-command-object-application-command-option-type
const SUBCOMMAND_OPTION_TYPE = 1;

// Discord application-command type for a chat-input (slash) command.
// https://discord.com/developers/docs/interactions/application-commands#application-command-object-application-command-types
const CHAT_INPUT_COMMAND_TYPE = 1;

interface ApplicationCommandOption {
  type: number;
  name: string;
  options?: ApplicationCommandOption[];
  required?: boolean;
  max_length?: number;
  choices?: Array<{ name: string; value: string | number }>;
}

interface ApplicationCommand {
  name: string;
  type?: number;
  default_member_permissions?: string | null;
  options?: ApplicationCommandOption[];
}

// Tag every fetched registration with the scope it came from. Guild-
// scoped ghost registrations (the Kevin-playground failure class) are
// the most interesting thing this test catches, and knowing WHICH scope
// leaked a stale subcommand starts failure triage at "guild scope has
// stale /qurl list" instead of "something, somewhere, has /qurl list".
type ScopedCommand = ApplicationCommand & { _scope: 'global' | 'guild' };

// Coverage scope: this test inspects global-scoped command registrations
// (visible in every guild the bot is in) plus guild-scoped registrations
// for exactly one guild — `env.GUILD_ID`, the configured E2E test guild.
// Stale subcommand leaks that survive only in a *different* production
// guild are invisible to this test. Walking `GET /users/@me/guilds` to
// spot-check more guilds is a legitimate follow-up if that failure class
// becomes observed rather than theoretical.
describe('Discord command registration (smoke)', () => {
  const env = loadEnv();
  const inlineAdmin = usesInlineAdminCommands(process.env.E2E_DISCORD_DEPLOYED_IMAGE_DIGEST);
  // Shared across the assertions so we only hit the Discord API twice per
  // run instead of four times (halves rate-limit exposure). Initialized
  // to `[]` so the type doesn't lie during the pre-beforeAll window.
  let registrations: ScopedCommand[] = [];
  let adminRegistrations: ScopedCommand[] = [];

  beforeAll(async () => {
    // Bot-identity sanity check. If BOT_TOKEN and BOT_CLIENT_ID drift —
    // e.g. one secret rotated but not the other — every later assertion
    // validates the *wrong* bot's command registrations and passes
    // green. smoke.test.ts has the same guard on the login path;
    // duplicating it here lets this file run in isolation
    // (`--testPathPattern=discord-commands.smoke`) and still fail fast
    // on misconfigured credentials.
    const me = await getMe(env.BOT_TOKEN);
    expect(me.id).toBe(env.BOT_CLIENT_ID);

    // Union of globally-registered and guild-scoped `/qurl` commands.
    // The bot registers `/qurl` globally in multi-tenant mode and
    // guild-scoped when GUILD_ID is set (see commands.js's
    // registerCommands). Fetching both scopes makes the assertion
    // robust across deploy configurations and catches ghost
    // registrations in whichever scope we're not actively using.
    //
    // The guild fetch is tolerated failing: if the bot isn't in the
    // configured GUILD_ID (403/404), treat it as "no guild-scoped
    // registrations" and fall through to global-only. Any other class
    // of failure (auth, network) still propagates out of beforeAll and
    // fails the suite loudly.
    //
    // NOTE on propagation: per Discord's docs, GLOBAL application
    // commands can take up to ~1 hour to propagate after a fresh
    // `commands.set()` call. Guild-scoped ones are effectively instant.
    // If this test fails right after a deploy that ADDS/RENAMES a
    // subcommand in multi-tenant mode, it may be the propagation window
    // rather than a real regression — wait ~5–10 min and re-run before
    // debugging. A removal-only change doesn't have this issue because
    // Discord reflects the new set via this API immediately; only the
    // user-visible autocomplete cache is what takes up to an hour.
    const [globalCommands, guildCommands] = await Promise.all([
      api<ApplicationCommand[]>(env.BOT_TOKEN, 'GET', `/applications/${env.BOT_CLIENT_ID}/commands`),
      api<ApplicationCommand[]>(env.BOT_TOKEN, 'GET', `/applications/${env.BOT_CLIENT_ID}/guilds/${env.GUILD_ID}/commands`)
        .catch((err: unknown) => {
          if (err instanceof DiscordApiError && (err.status === 403 || err.status === 404)) {
            // Surface the fall-through in CI logs so a silently-dropped
            // guild-scope coverage doesn't look identical to a bot that
            // legitimately has no guild-scoped registrations. The Kevin
            // incident was a guild-scoped ghost; we don't want this test
            // to go green on a misconfigured GUILD_ID.
            // eslint-disable-next-line no-console
            console.warn(
              `[discord-commands.smoke] Guild-scoped fetch for GUILD_ID=${env.GUILD_ID} returned 403/404 — ` +
              `bot may not be in this guild. Proceeding with global-only coverage.`,
            );
            return [] as ApplicationCommand[];
          }
          throw err;
        }),
    ]);
    const scopedCommands = [
      ...globalCommands.map(c => ({ ...c, _scope: 'global' as const })),
      ...guildCommands.map(c => ({ ...c, _scope: 'guild' as const })),
    ];
    registrations = scopedCommands.filter(c => c.name === 'qurl');
    adminRegistrations = scopedCommands.filter(c => c.name === 'qurl-admin');

    // Fail the whole suite loudly if Discord returned no /qurl registrations
    // at all. Without this guard the ghost-subcommand test below would
    // trivially pass on an empty array — green CI, false confidence.
    if (registrations.length === 0) {
      throw new Error(
        `No /qurl command registrations found in either global or guild scope for app ${env.BOT_CLIENT_ID}. ` +
        `Either the bot never called commands.set() on boot, or the Discord API returned an empty response. ` +
        `Check bot logs for a "Slash commands registered." line on the latest deploy.`,
      );
    }
  });

  it('admin actions match the deployed layout and its permission contract', () => {
    if (inlineAdmin) {
      expect(adminRegistrations).toEqual([]);
      return;
    }
    expect(adminRegistrations.map(command => command._scope).sort())
      .toEqual(registrations.map(command => command._scope).sort());
    for (const command of adminRegistrations) {
      expect(command.type ?? CHAT_INPUT_COMMAND_TYPE).toBe(CHAT_INPUT_COMMAND_TYPE);
      expect(command.default_member_permissions).toBe('32');
      expect((command.options ?? []).map(option => option.name).sort()).toEqual(['setup', 'status']);
    }
  });

  it('every /qurl registration exposes the expected chat-input subcommand set', () => {
    for (const qurl of registrations) {
      // Guard against accidental re-registration as a user- or
      // message-context command. `type` is absent in Discord's older
      // response shape and defaults to CHAT_INPUT — accept either.
      expect(qurl.type ?? CHAT_INPUT_COMMAND_TYPE).toBe(CHAT_INPUT_COMMAND_TYPE);

      const subcommands = (qurl.options ?? [])
        .filter((o) => o.type === SUBCOMMAND_OPTION_TYPE)
        .map((o) => o.name)
        .sort();
      // Prepend scope to the expectation so a mismatch surfaces which
      // scope regressed in the Jest failure header.
      //
      // `'map'` is conditional on the deploy-time MAP_COMMAND_ENABLED
      // toggle (see apps/discord/src/config.js + buildQurlCommandData).
      // The smoke runner has to read the same flag the bot reads.
      // Strict shape check: require the env var to be exactly "true"
      // or "false" — if a workflow regression drops the "Resolve
      // MAP_COMMAND_ENABLED" step (see e2e-smoke.yml in
      // the infrastructure repository), the env would be unset and the
      // smoke would silently default to a flag-off expectation,
      // masking a flag-on deploy as a regression. Failing the test
      // up front with a named workflow step is louder than chasing a
      // mystery subcommand-set diff. Resolved value also logged so
      // CI output shows what the smoke actually asserted.
      const rawMapFlag = process.env.MAP_COMMAND_ENABLED;
      if (rawMapFlag !== 'true' && rawMapFlag !== 'false') {
        throw new Error(
          `MAP_COMMAND_ENABLED must be set to "true" or "false" before this smoke runs (got: ${JSON.stringify(rawMapFlag)}). `
          + 'In CI it is set by the e2e-smoke workflow from the deploy env\'s tfvars; '
          + 'locally, run with e.g. `MAP_COMMAND_ENABLED=false npm test`.',
        );
      }
      const mapEnabled = rawMapFlag === 'true';
      // `detect` is conditional on DETECT_COMMAND_ENABLED (#1101), like `map` on
      // MAP_COMMAND_ENABLED — but LENIENT here (vs the map strict throw above):
      // it defaults OFF when the env is absent, matching the bot's default-OFF
      // flag, so this smoke is correct against a not-yet-activated deploy WITHOUT
      // requiring the e2e-smoke workflow to set the flag first. At detect
      // activation, the workflow should resolve DETECT_COMMAND_ENABLED from the
      // deploy env's tfvars (mirroring the map step) and make this strict too —
      // part of the detect-activation wiring (see the #1101 rollout ledger).
      const rawDetectFlag = process.env.DETECT_COMMAND_ENABLED;
      const detectEnabled = rawDetectFlag === 'true';
      // eslint-disable-next-line no-console
      console.log(`smoke: MAP_COMMAND_ENABLED="${rawMapFlag}" (mapEnabled=${mapEnabled}); DETECT_COMMAND_ENABLED="${rawDetectFlag}" (detectEnabled=${detectEnabled})`);
      // Base set (always present) + conditionally `detect` / `map`, then sorted to
      // match the actual subcommand list (also sorted, above).
      const expectedSubcommands = ['help', 'revoke', 'send'];
      if (inlineAdmin) expectedSubcommands.push('setup', 'status');
      if (detectEnabled) expectedSubcommands.push('detect');
      if (mapEnabled) expectedSubcommands.push('map');
      expectedSubcommands.sort();
      expect({ scope: qurl._scope, subcommands })
        .toEqual({ scope: qurl._scope, subcommands: expectedSubcommands });
      if (mapEnabled) {
        const sharedNames = ['recipients', 'expires-in', 'self-destruct', 'personal-message'];
        const sharedOptions = (name: string) => (qurl.options?.find(option => option.name === name)?.options ?? [])
          .filter(option => sharedNames.includes(option.name));
        const sendOptions = sharedOptions('send');
        expect(sendOptions.map(option => option.name)).toEqual(sharedNames);
        expect({ scope: qurl._scope, options: sharedOptions('map') })
          .toEqual({ scope: qurl._scope, options: sendOptions });
      }
    }
  });

  it('has no ghost subcommands from the Python-bot era or the pre-rename flow', () => {
    // Intentional overlap with the exact-set assertion above: that
    // test is the correctness invariant, this one is living
    // documentation for subcommands that USED to exist and must
    // never return.
    //
    // - `list`, `clear`: Python bot's catalog-era commands, removed
    //   when the bot was rewritten in Node.js.
    // - `file`: the post-7b.3 subcommand name for "share a file" before
    //   it was renamed to `/qurl send`. The dispatcher's stale-client
    //   arm in commands.js intentionally handles `sub === 'file'`
    //   submissions to surface a rename hint to clients with cached
    //   command defs (~1h global cache TTL); that's a runtime path,
    //   not a registration. The Discord registration must NEVER carry
    //   `file` again — Discord would route to a real arm and bypass
    //   the rename hint entirely.
    //
    // NOTE on `send`: there was an older legacy multi-step wizard
    // named `/qurl send` (removed in PR 7b.3). The CURRENT `/qurl send`
    // is the renamed `/qurl file` and is the expected active
    // registration — it's in the positive-set assertion above, not here.
    for (const qurl of registrations) {
      const subcommandNames = (qurl.options ?? [])
        .filter((o) => o.type === SUBCOMMAND_OPTION_TYPE)
        .map((o) => o.name);
      // Assert each ghost name individually. `expect.not.arrayContaining(subset)`
      // is the negation of "contains ALL of subset", so a single-ghost
      // leak (only `list` or only `clear`) would slip past a combined
      // `.not.arrayContaining(['list', 'clear'])`. Individual `.not.toContain`
      // is unambiguous per-name. Scope context is preserved by the
      // positive-set test's failure header, which fires first on any
      // regression that also changes the full set.
      expect(subcommandNames).not.toContain('list');
      expect(subcommandNames).not.toContain('clear');
      expect(subcommandNames).not.toContain('file');
    }
  });
});
