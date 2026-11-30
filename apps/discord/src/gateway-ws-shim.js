// @discordjs/ws-backed gateway shim for the gateway tier (zero-
// downtime design, Pillar 2). Replaces the discord.js `Client` +
// `client.login()` shape with a direct `WebSocketManager` whose
// session callbacks point at the DDB-backed store
// (src/gateway-session-store.js).
//
// Why drop discord.js: under the event-shipper split (Pillar 1),
// the gateway tier doesn't run handlers in-process — it forwards
// every dispatch to SQS, and the worker tier reconstructs the
// interaction via `client.actions.InteractionCreate.handle`. The
// gateway's only job becomes "open a WebSocket, persist session,
// forward frames." discord.js's `Client` adds significant surface
// (REST cache, voice, presence, role/channel events, sharding
// helpers) that the gateway tier never uses. Dropping it shrinks
// the gateway's process to its essential role and removes the
// in-memory `WebSocketShard.sessionInfo` storage that prevents
// cross-process RESUME today.
//
// What stays in discord.js: the worker tier (PROCESS_ROLE=http +
// ENABLE_EVENT_SHIPPER=true) still constructs a Client for the
// reconstruction-and-dispatch path. So this shim is gateway-tier-
// only — flag-off keeps the legacy Client-on-gateway shape.
//
// Module shape: factory `createGatewayWsShim(...)` so tests inject
// dependencies (store mock, manager constructor mock) cleanly and
// multi-shard generalization in PR 14+ is a parameter change.
//
// ── Surface (called by index.js in the flag-on path) ──
//
//   - hydrate()          — read persisted session from DDB into the
//                          store's mirror; returns the hydrated info
//                          or null. Called once before start().
//   - start({ timeoutMs }) — wire callbacks, register dispatch
//                          listener, call manager.connect(). Resolves
//                          after the WS is open; rejects on timeout.
//   - stop({ flushFinal }) — stop dispatch work, flush the session
//                          store, do NOT call
//                          manager.destroy() (see SIGTERM contract
//                          below). The caller owns watchdog
//                          cancellation.
//   - isReady()          — true after the first READY dispatch.
//   - onDispatch(handler) — register a (payload) => void listener
//                          for every gateway dispatch. Returns an
//                          unsubscribe function. Multiple listeners
//                          supported (the event-publisher in
//                          commit 4 attaches one; the gateway-
//                          activity ticker attaches another).
//   - getAppId()         — application id from READY, or null
//                          before READY fires. Used by
//                          registerCommands.
//   - getRest()          — REST instance (constructed with the
//                          token); exposed for registerCommands.
//   - connect()          — drive a Pillar-3 connect from the leader
//                          / watchdog (start({connect:false}) seam).
//   - isConnected()      — sync mirror of the WS connection state
//                          (Ready/Resumed → true, Closed → false);
//                          read every tick by the watchdog and
//                          once per inbound-handoff by the leader.
//   - getGatewayHeartbeatState() — latest manager heartbeat ACK
//                          snapshot for the positive-signal alarm.
//   - getActiveGuildCount() — exact guild membership count. READY
//                          seeds it directly; pure RESUME lazily
//                          seeds it from Discord REST.
//   - isRecovering()     — true after Closed until Ready/Resumed;
//                          prevents the watchdog from racing the
//                          library's automatic reconnect.
//   - isStarted()        — true after start() resolves and before
//                          stop() runs; used by the Pillar 3 wiring
//                          for a boot-ordering belt-and-suspenders.
//
// ── SIGTERM contract: do NOT call manager.destroy() ──
//
// @discordjs/ws's `destroy()` calls `updateSessionInfo(shardId, null)`
// and sends a close-1000 frame unless `recover: Resume` is passed.
// Both signals invalidate the session on Discord's side. Cross-
// process RESUME requires Discord to PRESERVE the session in its
// ~60 s resume buffer past our exit, so the next process can
// RESUME (op 6) on it. The only way to achieve that is to drop the
// TCP connection without a clean close: persist final state, then
// `process.exit()` from the caller. Discord sees a network-level
// disconnect (not a clean close), holds the session, and the new
// process's IDENTIFY-or-RESUME decision goes through
// retrieveSessionInfo → returns the persisted row → @discordjs/ws
// issues RESUME.
//
// stop() therefore flushes the store's mirror to DDB and clears
// internal timers, but does not touch manager state. Caller is
// responsible for the `process.exit()` that drops the TCP socket.
//
// ── IDENTIFY budget guard ──
//
// Discord enforces a per-bot identify quota of 1000 per 24 h. An
// unexpected churn loop (e.g., another process contending for the
// same token, a malformed RESUME bouncing fresh sessions) can
// burn the entire budget in minutes. MAX_IDENTIFY_ATTEMPTS bounds
// the count of CONSECUTIVE IDENTIFYs without an intervening READY
// or RESUMED — when either successful session acknowledgement lands
// the counter resets to zero. The counter is process-global because
// today's deployment is one shard;
// multi-shard support must make the cap shard-aware.
//
// Reset-on-READY-or-RESUMED is what makes cap=1 safe for long-lived processes.
// Without it, the only IDENTIFY a task could ever do is its cold-
// start one — a network blip >60s (resume buffer expires on
// Discord's side) would burn the budget and ECS would crash-loop
// the task while Discord refused to accept fresh IDENTIFYs from
// the replacement. With reset-on-READY-or-RESUMED, every successful session
// gets a fresh budget for the next reconnect.
//
// What the cap still catches: IDENTIFY-without-READY loops. A
// token-contention scenario (two processes claiming the same
// identity) produces fast IDENTIFY-reject churn with no READY
// arriving between attempts — the counter never resets, the cap
// trips on the second attempt, and the terminal onFatal contract replaces the
// task instead of burning Discord's per-bot quota.

const {
  SimpleIdentifyThrottler,
  WebSocketManager,
  WebSocketShardEvents,
} = require('@discordjs/ws');
const { REST } = require('@discordjs/rest');
const { Routes, GatewayCloseCodes } = require('discord-api-types/v10');

// Tightly bounded per the budget rationale above. Enforcement lives
// at @discordjs/ws's identify-throttler boundary — session retrieval
// also happens during heartbeats and dispatch processing, so it is
// not an IDENTIFY signal. TODO(upstream-contract): @discordjs/ws v1.2.3
// calls buildIdentifyThrottler(manager), awaits waitForIdentify immediately
// before op 2, supplies a shard-close AbortSignal, and continues to the
// IDENTIFY send after a custom throttler rejection. Blocking an over-budget
// grant is therefore required; throwing would still allow the send.
const MAX_IDENTIFY_ATTEMPTS = 1;

// Default connect-timeout matches the legacy client.login() timeout
// (30 s in index.js). Discord's IDENTIFY → READY round-trip is
// typically under 5 s; 30 s is a generous ceiling that surfaces
// "Discord API unreachable" as a fast-fail rather than a hang.
const DEFAULT_CONNECT_TIMEOUT_MS = 30_000;
// TODO(upstream-contract): Discord caps GET /users/@me/guilds at 200 rows.
const USER_GUILDS_PAGE_LIMIT = 200;
// One shard supports at most 2,500 guilds; 25 pages leaves 2x headroom while
// bounding a malformed/non-advancing upstream pagination walk at 5,000 rows.
const MAX_USER_GUILDS_PAGES = 25;
// Three failed REST seed walks enter a one-hour cooldown instead of hammering
// REST or permanently losing the gauge on a long-lived RESUME.
const GUILD_SEED_MAX_ATTEMPTS = 3;
const GUILD_SEED_COOLDOWN_MS = 60 * 60 * 1000;

// The exact @discordjs/ws version whose WebSocketShard.onMessage
// dispatch ordering (shard.emit(Ready) BEFORE shard.emit(Dispatch))
// the connection mirror, heartbeat ackAt/latency payload, and custom
// identify throttler depend on. Re-verify all three contracts before changing
// the exact installed version.
const VERIFIED_DJS_WS_VERSION = '1.2.3';

// @discordjs/ws v1.2.x emits Closed before it decides whether to recover.
// These close codes take its terminal `destroy({ code })` branch, with no
// `recover` option. Every other current branch supplies Reconnect/Resume, or
// is the library's synthetic 4200 resuming code. The watchdog must stand down
// only when the library will really start its own recovery.
//
// TODO(upstream-contract): When VERIFIED_DJS_WS_VERSION changes, re-check
// WebSocketShard.onClose for both this terminal-code set and the 500 ms
// destroy({ recover }) reconnect delay before updating the verified marker.
const TERMINAL_GATEWAY_CLOSE_CODES = new Set([
  GatewayCloseCodes.AuthenticationFailed,
  GatewayCloseCodes.InvalidShard,
  GatewayCloseCodes.ShardingRequired,
  GatewayCloseCodes.InvalidAPIVersion,
  GatewayCloseCodes.InvalidIntents,
  GatewayCloseCodes.DisallowedIntents,
]);

function createGatewayWsShim({
  token,
  intents,
  store,
  logger,
  // Test seam: injectable WebSocketManager constructor + REST class.
  // Production passes neither and the @discordjs/ws/@discordjs/rest
  // imports above are used. Tests inject mocks to assert
  // construction args + emit fake dispatch events.
  WebSocketManagerCtor = WebSocketManager,
  RESTCtor = REST,
  IdentifyThrottlerCtor = SimpleIdentifyThrottler,
  rest, // pre-built REST instance (test seam); production constructs internally
  // Required terminal-process callback. It MUST initiate a bounded process
  // exit even when another shutdown path already owns its internal gate; the
  // shim fails readiness and blocks the over-budget grant but does not call
  // process.exit itself. Production gatewayFatalShutdown composes the two
  // bounded shutdown paths that satisfy this contract.
  onFatal,
} = {}) {
  if (!token) throw new Error('createGatewayWsShim: token is required');
  if (typeof intents !== 'number') throw new Error('createGatewayWsShim: intents (number) is required');
  if (!store) throw new Error('createGatewayWsShim: store is required');
  if (!logger) throw new Error('createGatewayWsShim: logger is required');
  if (typeof onFatal !== 'function') throw new Error('createGatewayWsShim: onFatal is required');

  // ── Internal state ──
  let manager = null;
  let restInstance = rest;
  let isReady = false;
  // Distinct from `isReady`. `isReady` powers /health — stays true
  // through transient reconnects so a momentary WS blip doesn't
  // flap ECS into replacing the task. `wsConnected` is the Pillar 3
  // leader/watchdog signal — "is a shard usable now?" — and flips
  // false on Closed. @discordjs/ws owns automatic reconnect after a
  // Closed event; `wsRecovering` keeps the watchdog from calling
  // manager.connect() during that internal reconnect.
  //
  // Single-shard assumption: this is a module-level boolean, not
  // a per-shardId map, because today's deployment has SHARD_ID=
  // '0:1' (one shard total). A future horizontal scale-out would
  // need to either (a) track wsConnected as a Map<shardId, boolean>
  // and have isConnected() return some aggregate ("all-Ready" for
  // the watchdog's purposes), or (b) split the shim into one
  // instance per shard. As-is, any shard dropping would flip the
  // flag false and the watchdog would re-call manager.connect()
  // on the whole manager — upstream rejects "Tried to connect a
  // shard that wasn't idle" for the still-Ready shards.
  let wsConnected = false;
  // @discordjs/ws exposes heartbeat ACK telemetry as a manager-level
  // HeartbeatComplete event rather than discord.js Client.ws shard fields.
  // Mirror the latest sample so gateway-metrics can keep the same positive-
  // signal alarm contract on the resume/hot-standby path. Same single-shard
  // assumption as wsConnected above: with multiple shards this newest ACK
  // could mask a stale shard, while the legacy sampler deliberately uses the
  // oldest. Generalize all three mirrors together before enabling sharding.
  let lastHeartbeatAckAt = null;
  let lastHeartbeatLatencyMs = -1;
  // READY carries the complete guild membership list. A pure RESUME does
  // not, so that path lazily seeds from Discord's paginated user-guilds
  // endpoint before publishing an exact ActiveGuildCount metric. Also single-
  // shard: each READY replaces the set wholesale; per-shard sets must be
  // unioned before deploying more than SHARD_ID=0:1.
  let activeGuildIds = null;
  let guildSeedPromise = null;
  let guildSeedAttempts = 0;
  let guildSeedRetryAt = 0;
  const pendingGuildAdds = new Set();
  const pendingGuildRemoves = new Set();
  let wsRecovering = false;
  let appId = null;
  let probeUserId = null;
  let probeGuildId = null;
  const probeUnavailableGuildIds = new Set();
  let identifyAttempts = 0;
  let identifyBudgetFatalSignaled = false;
  let missingAbortSignalLogged = false;
  let unusableAbortSignalLogged = false;
  // Two distinct flags:
  //
  //   `stopped`       — "drop late dispatches." Set by start()'s
  //                     catch on connect failure, an IDENTIFY-budget fatal,
  //                     AND by stop(). The
  //                     Dispatch listener guards on this to ignore
  //                     frames arriving in the boot-teardown race
  //                     or after stop().
  //   `stopCompleted` — "stop() has already run cleanup once." stop()
  //                     idempotency gate; without splitting these,
  //                     start()-fail → stopped=true → gracefulShutdown
  //                     calls shim.stop() → stop() short-circuits on
  //                     stopped=true → flushFinal + listener detach
  //                     never run. The split keeps the dispatch guard
  //                     wide AND lets stop() actually clean up on
  //                     the failed-start path.
  let stopped = false;
  let stopCompleted = false;
  // Set rather than array for O(1) unsubscribe. The fan-out path
  // (Dispatch listener) iterates this once per gateway frame; Set
  // iteration is fine at expected handler counts (~2-3 today:
  // event-publisher + noteGatewayActivity).
  const dispatchHandlers = new Set();

  function logBestEffort(level, ...args) {
    try {
      logger[level](...args);
    } catch {
      // A diagnostic must never turn the fail-closed throttle into an upstream
      // rejection; @discordjs/ws would continue to the IDENTIFY send.
    }
  }

  function abortReason(signal) {
    if (signal.reason !== undefined) return signal.reason;
    const error = new Error('gateway-ws-shim: shard aborted during identify throttle');
    error.name = 'AbortError';
    return error;
  }

  function buildRetrieveCallback() {
    // Pure pass-through. @discordjs/ws calls this during connect,
    // heartbeat, dispatch, and invalid-session processing; treating
    // a null read as an IDENTIFY attempt caused normal cold starts to
    // exhaust the cap before READY.
    return shardId => store.retrieveSessionInfo(shardId);
  }

  function waitForAbort(signal) {
    return new Promise((_, reject) => {
      // @discordjs/ws v1.2.3 always supplies the shard-close signal. If that
      // upstream contract drifts, blocking forever is the safe fail-closed
      // behavior: resolving or rejecting here could release an over-budget
      // IDENTIFY. The process is already unhealthy and its shutdown backstop
      // owns termination. TODO(upstream-contract): see version gate above.
      if (!signal) {
        if (!missingAbortSignalLogged) {
          missingAbortSignalLogged = true;
          logBestEffort(
            'error',
            'gateway-ws-shim: over-budget grant omitted shard abort signal; blocking forever',
          );
        }
        return;
      }
      if (signal.aborted) {
        reject(abortReason(signal));
        return;
      }
      if (typeof signal.addEventListener !== 'function') {
        if (!unusableAbortSignalLogged) {
          unusableAbortSignalLogged = true;
          logBestEffort(
            'error',
            'gateway-ws-shim: over-budget grant supplied unusable shard abort signal; blocking forever',
            { errorName: 'TypeError' },
          );
        }
        return;
      }
      try {
        signal.addEventListener('abort', () => reject(abortReason(signal)), { once: true });
      } catch (error) {
        if (!unusableAbortSignalLogged) {
          unusableAbortSignalLogged = true;
          logBestEffort(
            'error',
            'gateway-ws-shim: over-budget grant supplied unusable shard abort signal; blocking forever',
            { errorName: error?.name ?? typeof error },
          );
        }
      }
    });
  }

  function signalIdentifyBudgetFatal(error) {
    if (identifyBudgetFatalSignaled) return;
    identifyBudgetFatalSignaled = true;
    // This is a terminal process state. Fail health and reject any watchdog
    // reconnect immediately; production onFatal enters gracefulShutdown(),
    // which synchronously arms its independent 10-second force-exit backstop.
    // `stopped` also halts dispatch fan-out intentionally: publisher draining
    // starts as part of this terminal transition, so accepting new interactions
    // after that boundary could enqueue work after the drain snapshot. stop()
    // remains reachable because its idempotency uses stopCompleted.
    isReady = false;
    wsConnected = false;
    stopped = true;
    logBestEffort('error', 'gateway-ws-shim: IDENTIFY budget exhausted; shutting down', {
      attempt: identifyAttempts,
      cap: MAX_IDENTIFY_ATTEMPTS,
    });
    try {
      Promise.resolve(onFatal(error)).catch((fatalError) => {
        logBestEffort('error', 'gateway-ws-shim: fatal shutdown handler rejected', {
          error: fatalError?.message ?? String(fatalError),
        });
      });
    } catch (fatalError) {
      logBestEffort('error', 'gateway-ws-shim: fatal shutdown handler threw', {
        error: fatalError?.message ?? String(fatalError),
      });
    }
  }

  async function buildIdentifyThrottler(managerInstance) {
    let gatewayInfo;
    let rawMaxConcurrency;
    let gatewayInfoFetched = false;
    try {
      gatewayInfo = await managerInstance.fetchGatewayInformation();
      gatewayInfoFetched = true;
      rawMaxConcurrency = gatewayInfo?.session_start_limit?.max_concurrency;
    } catch (error) {
      // This callback is awaited inside @discordjs/ws's swallow-and-send
      // identify path. It must always return our guard: propagating the fetch
      // failure would let upstream send IDENTIFY without budget enforcement.
      logBestEffort(
        'warn',
        'gateway-ws-shim: gateway info fetch failed; defaulting max_concurrency to 1',
        {
          errorName: error?.name,
          errorCode: error?.code,
          status: error?.status,
        },
      );
    }
    const maxConcurrency = Number.isInteger(rawMaxConcurrency) && rawMaxConcurrency > 0
      ? rawMaxConcurrency
      : 1;
    if (gatewayInfoFetched && maxConcurrency !== rawMaxConcurrency) {
      logBestEffort(
        'warn',
        'gateway-ws-shim: gateway info has invalid max_concurrency; defaulting to 1',
        { observedMaxConcurrency: rawMaxConcurrency ?? null },
      );
    }
    let delegate;
    try {
      delegate = new IdentifyThrottlerCtor(maxConcurrency);
      if (typeof delegate?.waitForIdentify !== 'function') {
        throw new TypeError('Identify throttler has no waitForIdentify method');
      }
    } catch (error) {
      // The builder is awaited inside @discordjs/ws's swallow-and-send path,
      // so a constructor/export drift must not escape and remove our budget
      // guard. Today's deployment is exactly one shard; a budget-only delegate
      // safely gives up cross-shard pacing while retaining the hard cap. The
      // real export/manager-option contract test makes this fallback loud in CI.
      logBestEffort(
        'error',
        'gateway-ws-shim: identify throttler construction failed; using budget-only fallback',
        { errorName: error?.name, errorCode: error?.code },
      );
      delegate = {
        async waitForIdentify(_shardId, signal) {
          if (signal?.aborted) {
            throw abortReason(signal);
          }
        },
      };
    }
    // Budget state stays in the createGatewayWsShim closure, not on this
    // returned delegate. If upstream races two builder calls, both guards
    // therefore share one process-wide allowance.
    return {
      async waitForIdentify(shardId, signal) {
        // Once the budget has tripped, every later grant remains blocked on
        // the shard-close signal. Do not call the delegate or inflate the
        // diagnostic attempt count while shutdown is already in progress.
        if (identifyBudgetFatalSignaled) {
          return waitForAbort(signal);
        }
        // Delegate first for Discord's pacing. An abort suppresses upstream's
        // IDENTIFY and consumes no attempt. Any other delegate rejection is
        // swallowed by @discordjs/ws before it still sends IDENTIFY, so count
        // that attempted grant instead of letting it bypass the hard cap.
        try {
          await delegate.waitForIdentify(shardId, signal);
        } catch (error) {
          if (signal?.aborted) {
            throw abortReason(signal);
          }
          logBestEffort(
            'warn',
            'gateway-ws-shim: identify throttle delegate failed; counting attempted grant',
            { errorName: error?.name, errorCode: error?.code },
          );
        }
        // Concurrent grants may both enter before the first one trips the
        // budget. Re-check after the awaited delegate so only the first grant
        // records and reports the terminal over-budget attempt.
        if (identifyBudgetFatalSignaled) {
          return waitForAbort(signal);
        }
        // Upstream only suppresses IDENTIFY when an aborted throttle wait
        // rejects. If the shard closes exactly as the delegate releases,
        // reject with that reason before incrementing so its catch returns
        // instead of falling through to op 2.
        if (signal?.aborted) {
          throw abortReason(signal);
        }
        identifyAttempts += 1;
        if (identifyAttempts <= MAX_IDENTIFY_ATTEMPTS) {
          logBestEffort('info', 'gateway-ws-shim: IDENTIFY pending', {
            attempt: identifyAttempts,
            cap: MAX_IDENTIFY_ATTEMPTS,
          });
          return;
        }

        const error = new Error(
          `gateway-ws-shim: IDENTIFY budget exhausted (${identifyAttempts} attempts; cap ${MAX_IDENTIFY_ATTEMPTS})`,
        );
        error.code = 'GATEWAY_IDENTIFY_BUDGET';
        signalIdentifyBudgetFatal(error);

        // Do not throw. @discordjs/ws v1.2.3 catches custom throttler errors,
        // destroys/reconnects, and then falls through to its IDENTIFY send.
        // Holding this grant lets onFatal replace the process without leaking
        // an over-budget IDENTIFY or producing reconnect churn.
        // TODO(upstream-contract): re-verify on a ws minor bump.
        return waitForAbort(signal);
      },
    };
  }

  // Boot-time tripwire, not part of the identify throttler: a RESUME-only
  // process never builds the throttler, so checking there would stay silent
  // for exactly the long-lived tasks that cross Discord's sharding threshold
  // (close 4011 → IDENTIFY churn → budget trip). Fire-and-forget; connect()
  // fetches the same cached gateway info itself. Boot-only: a task that
  // crosses the threshold mid-life surfaces here on its post-trip restart.
  async function checkRecommendedShards(managerInstance) {
    let recommendedShards;
    try {
      recommendedShards = (await managerInstance.fetchGatewayInformation())?.shards;
    } catch (error) {
      logBestEffort(
        'warn',
        'gateway-ws-shim: gateway info fetch failed; shard recommendation unchecked',
        { errorName: error?.name, errorCode: error?.code, status: error?.status },
      );
      return;
    }
    if (Number.isInteger(recommendedShards) && recommendedShards > 1) {
      logBestEffort(
        'error',
        'gateway-ws-shim: Discord recommends more than one shard',
        { recommendedShards, configuredShards: 1 },
      );
    }
  }

  function buildUpdateCallback() {
    // Pass-through to the store. Throttle / write / delete behavior
    // is the store's concern; the shim doesn't second-guess.
    return (shardId, info) => store.updateSessionInfo(shardId, info);
  }

  return {
    // Pre-flight hydration. Called once by the caller before
    // start() so the manager's first retrieveSessionInfo invocation
    // sees the mirror, not null. Returns whatever the store
    // returned (info or null) so the caller can log the RESUME-
    // path-vs-cold-start SLI.
    async hydrate() {
      return store.hydrate();
    },

    async start({ timeoutMs = DEFAULT_CONNECT_TIMEOUT_MS, connect = true } = {}) {
      if (manager) {
        throw new Error('gateway-ws-shim: start() called twice (manager already constructed)');
      }
      if (stopped) {
        throw new Error('gateway-ws-shim: start() after stop() is unsupported');
      }
      // `connect: false` is the Pillar 3 hot-standby seam: construct
      // the manager + attach listeners without opening a WS, so both
      // replicas can boot without racing to IDENTIFY against the same
      // bot token (which Discord would resolve by flapping the session
      // identity). The watchdog/leader drives manager.connect() later
      // after winning the DDB lock or receiving an inbound handoff.

      // REST is lazy-constructed if the caller didn't inject one.
      // The single token-bound instance is reused by registerCommands
      // (which accepts REST + appId rather than a discord.js Client).
      if (!restInstance) {
        restInstance = new RESTCtor().setToken(token);
      }

      manager = new WebSocketManagerCtor({
        token,
        intents,
        rest: restInstance,
        // The IDENTIFY budget/readiness state is process-global today. Pin the
        // deployment to one shard so Discord's recommended count cannot change
        // that invariant silently; multi-shard support must make state per-shard.
        shardCount: 1,
        retrieveSessionInfo: buildRetrieveCallback(),
        updateSessionInfo: buildUpdateCallback(),
        buildIdentifyThrottler,
      });
      checkRecommendedShards(manager);

      // Dispatch listener: pluck the appId from READY, mirror the
      // legacy `client.once('ready')` semantics, and fan out to
      // user-registered handlers (the event-publisher, the
      // gateway-activity ticker).
      manager.on(WebSocketShardEvents.Dispatch, ({ data, shardId }) => {
        // Guard against the connect-timeout-then-late-WS-open race:
        // start() attaches listeners before Promise.race against the
        // connect timeout. If the race rejects but manager.connect()
        // continues opening the WS, dispatches arriving during the
        // gracefulShutdown(1) teardown window would otherwise trigger
        // downstream side effects (publish-to-SQS, registerCommands).
        if (stopped) return;
        const eventType = data?.t;
        if (eventType === 'READY') {
          // TODO(upstream-contract): Discord READY.d.guilds is the complete
          // guild-membership snapshot for this shard.
          // application.id is the OAuth2 application snowflake —
          // identical to client.application.id in the legacy path.
          // RegisterCommands needs this to address the global-
          // commands or guild-commands endpoint.
          appId = data?.d?.application?.id ?? null;
          probeUserId = data?.d?.user?.id ?? null;
          probeGuildId = null;
          probeUnavailableGuildIds.clear();
          for (const guild of Array.isArray(data?.d?.guilds) ? data.d.guilds : []) {
            if (guild?.unavailable === true) probeUnavailableGuildIds.add(guild.id);
          }
          isReady = true;
          // wsConnected is mirrored on the shard-level Ready/Resumed
          // listeners installed below — not here.
          // Reset the IDENTIFY budget: every successful READY
          // restores a fresh allowance for the next reconnect.
          // See module header.
          identifyAttempts = 0;
          // A READY without the guilds array is malformed, not "zero guilds":
          // leave state unknown so the REST seed publishes an honest count.
          activeGuildIds = Array.isArray(data?.d?.guilds)
            ? new Set(data.d.guilds.map((guild) => guild?.id).filter((id) => typeof id === 'string'))
            : null;
          if (activeGuildIds) {
            guildSeedAttempts = 0;
            guildSeedRetryAt = 0;
          }
          pendingGuildAdds.clear();
          pendingGuildRemoves.clear();
          logger.info('gateway-ws-shim: READY received', {
            shardId,
            appIdPrefix: appId ? appId.slice(0, 6) : null,
          });
        } else if (eventType === 'RESUMED') {
          // RESUMED is Discord's ACK that a `RESUME` op succeeded —
          // the production happy path for Pillar 2 (cross-process
          // resume from a persisted DDB row). Without flipping
          // isReady on this path, /health would stay 503, ECS would
          // replace the task after --start-period elapses, and the
          // resume win would be defeated.
          //
          // No appId update on resume — the application id doesn't
          // change between processes for the same bot identity, so
          // the value hydrated from the previous READY (or null if
          // we never observed one in this process) is fine. Reset
          // the IDENTIFY budget so a subsequent disconnect-then-
          // reconnect path gets a fresh allowance the same way
          // READY would.
          isReady = true;
          identifyAttempts = 0;
          logger.info('gateway-ws-shim: RESUMED received', { shardId });
        } else if (eventType === 'GUILD_CREATE' && typeof data?.d?.id === 'string') {
          const guildId = data.d.id;
          if (data.d.unavailable === true) probeUnavailableGuildIds.add(guildId);
          else probeUnavailableGuildIds.delete(guildId);
          if (activeGuildIds) {
            activeGuildIds.add(guildId);
          } else {
            pendingGuildRemoves.delete(guildId);
            pendingGuildAdds.add(guildId);
          }
        } else if (
          eventType === 'GUILD_DELETE'
          // TODO(upstream-contract): Discord marks temporary unavailability
          // with unavailable=true; other GUILD_DELETE events are real leaves.
          && data?.d?.unavailable !== true
          && typeof data?.d?.id === 'string'
        ) {
          const guildId = data.d.id;
          if (activeGuildIds) {
            activeGuildIds.delete(guildId);
          } else {
            pendingGuildAdds.delete(guildId);
            pendingGuildRemoves.add(guildId);
          }
        }
        if (eventType === 'GUILD_DELETE' && typeof data?.d?.id === 'string') {
          if (probeGuildId === data.d.id) probeGuildId = null;
          if (data.d.unavailable === true) probeUnavailableGuildIds.add(data.d.id);
          else probeUnavailableGuildIds.delete(data.d.id);
        }
        // Fan-out. Each handler runs synchronously; any thrown error
        // is caught and logged so one bad handler doesn't break the
        // others (matches discord.js's EventEmitter forgiveness shape).
        for (const handler of dispatchHandlers) {
          try {
            handler({ data, shardId });
          } catch (err) {
            logger.warn('gateway-ws-shim: dispatch handler threw', {
              error: err.message,
              eventType: data?.t,
            });
          }
        }
      });

      // Shard errors aren't fatal — @discordjs/ws reconnects
      // automatically on most failure shapes. Logging at warn
      // matches the legacy client.on('error') level.
      manager.on(WebSocketShardEvents.Error, ({ error, shardId }) => {
        logger.warn('gateway-ws-shim: shard error', {
          shardId,
          error: error?.message ?? String(error),
        });
      });

      // Pillar 3 wsConnected mirror. Listen on shard-level
      // Ready/Resumed (NOT the Dispatch fan-out) — @discordjs/ws's
      // manager.connect() awaits `once(Ready)` / `once(Resumed)`
      // and resolves immediately after the shard emits those, but
      // BEFORE the Dispatch fan-out fires. Mirroring on Dispatch
      // would leave a 1-tick window where connect() has resolved
      // and the watchdog sees `!isConnected() && !isConnecting` —
      // it would re-call connect() on a shard whose status is
      // already Ready, throwing "Tried to connect a shard that
      // wasn't idle" upstream as an unhandled rejection.
      //
      // Version contract: see VERIFIED_DJS_WS_VERSION above.
      // `stopped` guard mirrors the Dispatch listener: drops late
      // shard events between a failed-start catch and shim.stop().
      manager.on(WebSocketShardEvents.Ready, () => {
        if (stopped) return;
        wsConnected = true;
        wsRecovering = false;
      });
      manager.on(WebSocketShardEvents.Resumed, () => {
        if (stopped) return;
        wsConnected = true;
        wsRecovering = false;
      });
      // Note: @discordjs/ws v1.2.3 Closed payload is `{ code, shardId }`
      // only. We destructure `reason` defensively against a future
      // minor adding it (some Discord 4xxx close frames carry one);
      // today it's always undefined, logged as null.
      manager.on(WebSocketShardEvents.Closed, ({ code, reason, shardId }) => {
        probeGuildId = null;
        if (stopped) {
          logBestEffort('info', 'gateway-ws-shim: shard closed after stop', {
            shardId, code, reason: reason ?? null,
          });
          return;
        }
        wsConnected = false;
        store.rewindToDurableCheckpoint?.();
        // A new WS session must earn a fresh positive signal. Retaining the
        // previous session's ACK would briefly report healthy after RESUMED
        // even if the replacement connection never completes a heartbeat.
        lastHeartbeatAckAt = null;
        lastHeartbeatLatencyMs = -1;
        // Most closes make @discordjs/ws call destroy({ recover }) and start
        // its own reconnect after a deliberate 500 ms Idle window. Without
        // this latch, the watchdog can call manager.connect() in that window
        // and create a second live shard in the same process. Terminal close
        // codes call destroy({ code }) with no recovery, so leave the latch
        // clear and let the watchdog use its bounded explicit-connect path.
        wsRecovering = !TERMINAL_GATEWAY_CLOSE_CODES.has(code);
        logger.info('gateway-ws-shim: shard closed', {
          shardId, code, reason: reason ?? null, automatic_recovery: wsRecovering,
        });
      });
      // TODO(upstream-contract): VERIFIED_DJS_WS_MAJOR_MINOR and its package
      // declaration test pin @discordjs/ws's { ackAt, latency } payload.
      // ackAt is Date.now() epoch milliseconds, as readGatewayHealth requires.
      manager.on(WebSocketShardEvents.HeartbeatComplete, (payload) => {
        if (stopped) return;
        const { ackAt, latency } = payload ?? {};
        // The sample is atomic: a partial payload yields no opinion rather
        // than a fresh ACK paired with the -1 latency sentinel, which would
        // fail readGatewayHealth's ping gate and emit unhealthy every tick.
        if (typeof ackAt === 'number' && ackAt > 0 && typeof latency === 'number' && latency >= 0) {
          lastHeartbeatAckAt = ackAt;
          lastHeartbeatLatencyMs = latency;
        }
      });

      if (!connect) {
        return;
      }

      // Race connect() against a deadline. Without this, an
      // unreachable Discord API would hang the boot indefinitely
      // (same hazard the legacy client.login() timeout closed).
      // .unref() prevents the dangling timer from pinning the
      // event loop after a successful connect.
      //
      // On timeout, the losing side of Promise.race leaves
      // manager.connect()'s in-flight WS attempt pending. We don't
      // call manager.destroy() here (see SIGTERM contract in
      // module header); manager lifecycle is owned by stop().
      // The caller's gracefulShutdown(1) → process.exit() unwinds
      // the dangling promise as the process tears down — acceptable
      // because the boot is failing anyway.
      let timeoutHandle;
      try {
        await Promise.race([
          manager.connect(),
          new Promise((_, reject) => {
            timeoutHandle = setTimeout(
              () => reject(new Error(`gateway-ws-shim: connect timed out after ${timeoutMs}ms`)),
              timeoutMs,
            );
            timeoutHandle.unref();
          }),
        ]);
      } catch (err) {
        // Connect failed (timeout or a Discord-side rejection). IDENTIFY-budget
        // exhaustion deliberately keeps manager.connect() pending while its
        // independent onFatal path starts shutdown. Set `stopped=true` so the
        // Dispatch listener's guard drops any frames that arrive
        // in the race window between this throw and the caller's
        // gracefulShutdown → shim.stop() call (the legacy
        // gracefulShutdown awaits db.close() etc. before reaching
        // stop()). Without the early flip, a WS that finishes
        // opening mid-teardown would still side-effect through
        // registerCommands / eventPublisher / gateway-activity.
        // Leave the manager handle intact so stop() can clean
        // it up. Null restInstance: a future caller that retries
        // start() should hit the proper construction path, not
        // inherit a half-initialized REST.
        stopped = true;
        restInstance = null;
        if (timeoutHandle) clearTimeout(timeoutHandle);
        throw err;
      }
      if (timeoutHandle) clearTimeout(timeoutHandle);
    },

    async stop({ flushFinal: shouldFlush = true } = {}) {
      // Idempotent: a second SIGTERM/SIGINT racing the first shouldn't
      // re-flush the store or re-strip listeners.
      if (stopCompleted) return;
      stopCompleted = true;
      // Also flip `stopped` so the Dispatch listener drops any
      // frames that may still arrive on the way out. (start() may
      // have already set this on a failed-connect path; the flip
      // here is idempotent.)
      stopped = true;
      // Mirror state for invariant integrity: anything observing
      // wsConnected post-stop() sees the closed state immediately
      // rather than waiting on the Closed event from the eventual
      // socket teardown.
      wsConnected = false;
      wsRecovering = false;
      // Drop dispatch handlers so any late dispatch arriving on
      // the way out doesn't trigger a downstream side effect.
      dispatchHandlers.clear();
      if (shouldFlush) {
        // Persists the latest sequence so the next process's
        // RESUME picks up cleanly. After this, the store transitions
        // to stopped=true and rejects further updates.
        await store.flushFinal();
      } else {
        store.stop();
      }
      // NO manager.destroy() — see SIGTERM contract in module header.
      // The caller's process.exit() drops the TCP socket; Discord
      // holds the session in its 60 s buffer for the next process's
      // RESUME. Detach only the listeners we installed; an
      // unscoped removeAllListeners() could strip @discordjs/ws's
      // own internal listeners on the same emitter.
      //
      // Strip-safety check: the @discordjs/ws-internal close
      // handler attaches on the SHARD (the shim only sees events
      // via the strategy's shard→manager fanout), and the
      // strategy's own fanout listener attaches on shard.on(...),
      // not manager.on(...). So the per-event removals below only
      // strip listeners the shim itself installed.
      if (manager) {
        manager.removeAllListeners(WebSocketShardEvents.Dispatch);
        manager.removeAllListeners(WebSocketShardEvents.Error);
        manager.removeAllListeners(WebSocketShardEvents.Closed);
        manager.removeAllListeners(WebSocketShardEvents.Ready);
        manager.removeAllListeners(WebSocketShardEvents.Resumed);
        manager.removeAllListeners(WebSocketShardEvents.HeartbeatComplete);
      }
      manager = null;
    },

    isReady() {
      return isReady;
    },

    async getDispatchProbeTarget() {
      if (stopped || !isReady || !wsConnected) return null;
      // RESUMED has no READY user/guild snapshot; fetch only the bot and one guild.
      if (!probeUserId) {
        const user = await restInstance.get('/users/@me', { signal: AbortSignal.timeout(3000) });
        probeUserId = user.id;
      }
      let guildId = activeGuildIds
        ? [...activeGuildIds].find(id => !probeUnavailableGuildIds.has(id)) : probeGuildId;
      if (!activeGuildIds && !guildId) {
        const guilds = await restInstance.get('/users/@me/guilds', {
          query: new URLSearchParams({ limit: '1' }), signal: AbortSignal.timeout(3000),
        });
        const candidate = guilds[0]?.id;
        if (candidate && !pendingGuildRemoves.has(candidate) && !probeUnavailableGuildIds.has(candidate)) {
          probeGuildId = candidate;
          guildId = candidate;
        }
      }
      return guildId ? { guildId, userId: probeUserId } : null;
    },

    requestDispatchProbe(_target, packet) {
      // This shim's WebSocketManager owns one shard (shardCount: 1).
      return manager.send(0, packet);
    },

    onDispatch(handler) {
      if (typeof handler !== 'function') {
        throw new Error('gateway-ws-shim: onDispatch handler must be a function');
      }
      dispatchHandlers.add(handler);
      return () => dispatchHandlers.delete(handler);
    },

    // Null until the first READY in this process. Pure-RESUMED boots
    // (no IDENTIFY → no READY) leave this null for the process
    // lifetime — appId isn't persisted alongside the session row.
    // Callers MUST null-check before templating into a REST endpoint.
    getAppId() {
      return appId;
    },

    // Null until start() resolves.
    getRest() {
      return restInstance;
    },

    // ── Pillar 3 manager contract ──
    // The leader (gateway-leader.js) and connection watchdog
    // (gateway-connection-watchdog.js) require a manager handle
    // with `connect()` + `isConnected()` + `isRecovering()`. @discordjs/ws's
    // WebSocketManager exposes connect() but NOT isConnected() —
    // it has only async fetchStatus(). So the shim itself is the
    // contract-conforming handle: callers pass `gatewayShim`
    // directly into createGatewayLeader / createConnectionWatchdog.
    //
    // `connect()` delegates when the library is idle. It rejects while
    // @discordjs/ws owns an automatic reconnect so no caller can race
    // the library's 500 ms reconnect gap with a second connection.
    // `isConnected()` returns a sync mirror flag tracked via shard events
    // (Ready/Resumed/Closed listeners in start()) — both consumers
    // call it synchronously every tick, so awaiting fetchStatus()
    // there would be wrong.
    connect() {
      // `stopped` covers stop(), a failed start(), and the IDENTIFY-budget
      // fatal. Check it before `!manager` since stop() nulls manager; keep the
      // fatal diagnostic distinct so watchdog logs explain task replacement.
      if (stopped) {
        if (identifyBudgetFatalSignaled) {
          return Promise.reject(new Error(
            'gateway-ws-shim: connect() called after an IDENTIFY-budget fatal',
          ));
        }
        return Promise.reject(new Error(
          'gateway-ws-shim: connect() called after stop() or a failed start()',
        ));
      }
      if (!manager) {
        return Promise.reject(new Error(
          'gateway-ws-shim: connect() called before start() constructed the manager',
        ));
      }
      if (wsRecovering) {
        return Promise.reject(new Error(
          'gateway-ws-shim: connect() called while automatic recovery is in progress',
        ));
      }
      return manager.connect();
    },

    isConnected() {
      return wsConnected;
    },

    getGatewayHeartbeatState() {
      // A never-connected standby, a stopped process, and a disconnected
      // former leader have no gateway-health opinion. The positive-signal
      // missing-data alarm still catches the absence of a connected replica;
      // suppressing the companion unhealthy event prevents an idle standby
      // from emitting an unbounded false-unhealthy stream after demotion.
      // Before this connection earns its first ACK, the missing-data alarm
      // owns liveness; a normal heartbeat jitter must not emit unhealthy.
      if (stopped || !wsConnected || lastHeartbeatAckAt === null) return null;
      return {
        // The guard above already requires a connected shard, so isReady
        // here never reports a stale-ready disconnected shim as healthy.
        isReady,
        pingMs: lastHeartbeatLatencyMs,
        lastHeartbeatAckAt,
      };
    },

    async getActiveGuildCount() {
      // A hot standby must not publish a fabricated zero while it is not the
      // lock-holding gateway. The connected replica will provide the gauge.
      // `stopped`/REST guard also closes the failed-start race where READY can
      // land immediately before connect() times out and clears restInstance.
      if (stopped || !restInstance || !isReady || !wsConnected) return null;
      if (activeGuildIds) return activeGuildIds.size;

      if (!guildSeedPromise) {
        if (guildSeedAttempts >= GUILD_SEED_MAX_ATTEMPTS) {
          if (Date.now() < guildSeedRetryAt) return null;
          guildSeedAttempts = 0;
        }
        guildSeedAttempts += 1;
        guildSeedRetryAt = Date.now() + GUILD_SEED_COOLDOWN_MS;
        // The new REST snapshot includes prior events. Retain only changes
        // during this walk, bounding failed-seed event retention to cooldown.
        pendingGuildAdds.clear();
        pendingGuildRemoves.clear();
        guildSeedPromise = (async () => {
          const fetchedGuildIds = new Set();
          let after = null;

          for (let pageNumber = 1; ; pageNumber += 1) {
            if (pageNumber > MAX_USER_GUILDS_PAGES) {
              throw new Error(
                `gateway-ws-shim: current-user guild pagination exceeded page limit (${MAX_USER_GUILDS_PAGES})`,
              );
            }
            const query = new URLSearchParams({ limit: String(USER_GUILDS_PAGE_LIMIT) });
            // TODO(upstream-contract): Discord paginates this route in
            // ascending snowflake order via `after`; a short page is final.
            if (after) query.set('after', after);
            // TODO(upstream-contract): Routes.userGuilds() maps to Discord's
            // GET /users/@me/guilds endpoint.
            const page = await restInstance.get(Routes.userGuilds(), { query });
            // A late REST result must not repopulate state or report a disconnected gateway.
            if (stopped || !restInstance || !isReady || !wsConnected) {
              // A lifecycle abort is not a failed REST attempt.
              guildSeedAttempts = Math.max(0, guildSeedAttempts - 1);
              if (guildSeedAttempts < GUILD_SEED_MAX_ATTEMPTS) guildSeedRetryAt = 0;
              return null;
            }
            if (!Array.isArray(page)) {
              throw new Error('gateway-ws-shim: current-user guilds response was not an array');
            }
            for (const guild of page) {
              if (typeof guild?.id === 'string') fetchedGuildIds.add(guild.id);
            }
            if (page.length < USER_GUILDS_PAGE_LIMIT) break;

            const nextAfter = page[page.length - 1]?.id;
            if (typeof nextAfter !== 'string' || nextAfter === after) {
              throw new Error('gateway-ws-shim: current-user guild pagination did not advance');
            }
            after = nextAfter;
          }

          // READY may have supplied a newer exact snapshot while the REST
          // seed was in flight. Only install the seed if state is still
          // unknown, and fold in any guild lifecycle events observed during
          // the requests so the final count cannot lose a concurrent change.
          if (!activeGuildIds) {
            for (const guildId of pendingGuildRemoves) fetchedGuildIds.delete(guildId);
            for (const guildId of pendingGuildAdds) fetchedGuildIds.add(guildId);
            activeGuildIds = fetchedGuildIds;
            pendingGuildAdds.clear();
            pendingGuildRemoves.clear();
          }
          guildSeedAttempts = 0;
          guildSeedRetryAt = 0;
          return activeGuildIds.size;
        })().finally(() => {
          // On failure the next metric tick may retry, subject to cooldown.
          // sampleInFlight in gateway-metrics prevents overlapping sweeps.
          guildSeedPromise = null;
          if (!activeGuildIds && guildSeedAttempts >= GUILD_SEED_MAX_ATTEMPTS) {
            logger.warn('gateway-ws-shim: guild seed cooldown engaged', {
              retry_at: new Date(guildSeedRetryAt).toISOString(),
            });
          }
        });
      }
      return guildSeedPromise;
    },

    isRecovering() {
      return wsRecovering;
    },

    // True once start() has constructed the underlying manager and
    // before stop() has nulled it. Pillar 3 wiring uses this as a
    // belt-and-suspenders check at startHotStandby boot to surface
    // a shim-ordering regression as a clear error rather than a
    // delayed factory throw.
    isStarted() {
      return manager !== null;
    },

    // Null until start() constructs the WebSocketManager. Name
    // prefix marks the boundary explicitly: production code uses
    // connect()/isConnected()/isStarted() above; this exists for
    // test introspection so suites can interrogate the underlying
    // manager (e.g. assert listener counts, construction args).
    _getManagerForTest() {
      return manager;
    },

    // ── Test-only inspection ──
    _getIdentifyAttemptsForTest() {
      return identifyAttempts;
    },
  };
}

module.exports = {
  createGatewayWsShim,
  MAX_IDENTIFY_ATTEMPTS,
  DEFAULT_CONNECT_TIMEOUT_MS,
  MAX_USER_GUILDS_PAGES,
  VERIFIED_DJS_WS_VERSION,
};
