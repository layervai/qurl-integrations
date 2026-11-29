// DDB-backed @discordjs/ws session store. Persists
// `WebSocketShard.sessionInfo`
// (`{sessionId, resumeURL, sequence, shardId, shardCount}`)
// so a process restart can RESUME from a confirmed dispatch checkpoint
// instead of IDENTIFYing fresh — Discord replays buffered events
// from the last sequence within its ~60 s resume buffer window.
//
// Factory `createGatewaySessionStore` returns a store instance with
// its own mirror + throttle state, so tests run isolated. Production is
// limited to shard 0:1 until the process IDENTIFY budget becomes shard-aware.
//
// ── Load-bearing contracts ──
//
// 1. In-memory mirror, not DDB-per-callback. `retrieveSessionInfo`
//    is called by @discordjs/ws every reconnect — possibly in a
//    tight IDENTIFY-reject loop. Reading DDB on each call adds
//    ~10-100 ms per iteration AND can't observe in-process state
//    changes made by an earlier `updateSessionInfo(null)`. Mirror
//    is hydrated once at boot; subsequent reads are pure-local.
//
// 2. Null-clear respected locally. A rejected RESUME clears the mirror
//    immediately, so the next retrieve cannot repeat that rejected session.
//    The cross-process delete is best-effort: failure or write backpressure
//    can leave stale resume data for Discord to reject on the next boot.
//    Final flush drains admitted writes and retries an explicit local clear.
//
// 3. Write throttling. READY or an expired write budget starts a checkpoint;
//    other updates use one scheduled flush. Mirror always reflects the latest
//    dispatch. With a healthy backend DDB follows at WRITE_THROTTLE_MS;
//    failures or the in-flight cap can leave it stale until a later update
//    or final flush. The cursor deliberately follows attempted writes to
//    avoid a write storm during an outage.
//
// 4. Final flush on SIGTERM. `flushFinal()` cancels any pending
//    timer and writes the mirror's current state synchronously
//    after the publication gate. Failed publication keeps the earlier checkpoint.
//    Reconnect rewinds the local mirror to that last confirmed row too.

const { PutCommand, GetCommand, DeleteCommand } = require('@aws-sdk/lib-dynamodb');

// 1 Hz throttle on sequence updates. Tighter than the design doc's
// "at most once per second" guidance only insofar as the actual
// dispatch rate determines the steady-state — a low-traffic bot
// writes less often than 1/s anyway. The cap protects against the
// busy case (interaction storm during a feature launch).
const DEFAULT_WRITE_THROTTLE_MS = 1000;
// Serialization is required for checkpoint ordering; this is not a tuning knob.
const MAX_IN_FLIGHT_WRITES = 1;
const BACKPRESSURE_LOG_INTERVAL_MS = 60_000;

function parseShardKey(value) {
  const match = /^(0|[1-9]\d*):([1-9]\d*)$/.exec(value);
  if (!match) return null;
  const parsed = {
    shardId: Number(match[1]),
    shardCount: Number(match[2]),
  };
  if (!Number.isSafeInteger(parsed.shardId)
      || !Number.isSafeInteger(parsed.shardCount)
      || parsed.shardId >= parsed.shardCount) {
    return null;
  }
  return parsed;
}

function createGatewaySessionStore({
  ddbClient,
  tableName,
  shardId,
  logger,
  // Injected for deterministic throttle tests. Production uses Date.now.
  clock = () => Date.now(),
  writeThrottleMs = DEFAULT_WRITE_THROTTLE_MS,
  beforePersist,
} = {}) {
  if (!ddbClient) throw new Error('createGatewaySessionStore: ddbClient is required');
  if (!tableName) throw new Error('createGatewaySessionStore: tableName is required');
  if (!shardId) throw new Error('createGatewaySessionStore: shardId is required');
  if (!logger) throw new Error('createGatewaySessionStore: logger is required');
  if (beforePersist !== undefined && typeof beforePersist !== 'function') {
    throw new Error('createGatewaySessionStore: beforePersist must be a function');
  }
  const configuredShard = parseShardKey(shardId);
  if (!configuredShard) {
    throw new Error('createGatewaySessionStore: shardId must be a valid k:n shard key');
  }
  // IDENTIFY attempts are capped once per process today. Supporting a wider
  // shard geometry here before that cap is shard-aware would let one shard
  // consume another shard's allowance and fail the whole gateway task.
  if (configuredShard.shardId !== 0 || configuredShard.shardCount !== 1) {
    throw new Error(
      'createGatewaySessionStore: only shard 0 of 1 is supported until the IDENTIFY budget is shard-aware',
    );
  }

  // ── Mirror state ──
  //
  // `mirror` holds the latest SessionInfo (or null after a clear).
  // `lastWrittenSessionId` lets us detect a READY-fresh-session
  // transition cheaply (sessionId change → write immediately) vs a
  // sequence-only update (defer to throttle). `lastWriteAt` is the
  // throttle anchor. `pendingFlush` is the deferred-write timer
  // handle, cleared by every immediate-write path AND by stop().
  let mirror = null;
  let durableMirror = null;
  let explicitlyCleared = false;
  let geometryMismatchLogged = false;
  let lastWrittenSessionId = null;
  let lastWriteAt = 0;
  let pendingFlush = null;
  let stopped = false;
  let flushed = false;
  let locallyUpdated = false;
  let pendingWrite = null;
  // The active fire-and-forget DDB write. Its promise
  // self-removes on settle; flushFinal awaits Promise.allSettled
  // across the live set so SIGTERM never exits mid-write.
  const inFlightWrites = new Set();
  let lastBackpressureWarningAt = null;
  let skippedWrites = 0;

  async function persistRow(info, final = false) {
    if (beforePersist) {
      await beforePersist();
      if (stopped && !final) return;
    }
    // Wall-clock epoch ms for `updated_at`. Matches the design
    // doc's table schema. DDB Number type takes JS Number directly;
    // no marshaling concerns up to 2^53.
    await ddbClient.send(new PutCommand({
      TableName: tableName,
      Item: {
        shard_id: shardId,
        session_id: info.sessionId,
        resume_url: info.resumeURL,
        sequence: info.sequence,
        session_shard_id: info.shardId,
        session_shard_count: info.shardCount,
        updated_at: clock(),
      },
    }));
    durableMirror = { ...info };
  }

  async function deleteRow() {
    await ddbClient.send(new DeleteCommand({
      TableName: tableName,
      Key: { shard_id: shardId },
    }));
    durableMirror = null;
  }

  function cancelPendingFlush() {
    if (pendingFlush) {
      clearTimeout(pendingFlush);
      pendingFlush = null;
    }
  }

  // Fire-and-forget DDB write. Cursor (lastWrittenSessionId +
  // lastWriteAt) updates synchronously so the next call's
  // sessionChanged + throttleExpired checks reflect the in-flight
  // write — without it, two same-sessionId updates in quick
  // succession would both fire immediate writes (each sees a
  // stale cursor). On failure the cursor isn't rolled back; the
  // throttle's next flush retries, and SIGTERM's flushFinal is
  // the backstop. Sustained failure logs every retry.
  //
  // Intentional design choice: a failed READY write (sessionId
  // change → immediate write → DDB rejects) does NOT get a high-
  // priority retry. The cursor's lastWrittenSessionId has already
  // advanced to the new sessionId, so the next dispatch's
  // sessionChanged check is false and the write defers to the
  // throttle's 1Hz flush. This is the desired behavior — the
  // mirror holds the correct in-memory state, and DDB catches up
  // within ~1s. Burst-retrying on every dispatch would amplify
  // a DDB outage into a hot loop without changing the eventual
  // outcome.
  //
  // Admit a write factory before it starts, then track it until settlement. Two
  // layers of catch by design: callers (firePersist, null-clear)
  // attach an inner .catch that LOGS the rejection — that's the
  // only place the failure surfaces to operators. The outer .catch
  // here is purely a shape guarantee that the tracked promise
  // never carries a rejected state, so a caller who forgot to
  // pre-catch can't leak an unhandled rejection. Don't drop the
  // outer catch and lean on the inner one: a future call site that
  // passes a raw persistRow/deleteRow factory without wrapping
  // would silently break.
  function fireWrite(write) {
    if (inFlightWrites.size >= MAX_IN_FLIGHT_WRITES) {
      // Each checkpoint is complete: replace queued work with the latest state.
      pendingWrite = write;
      skippedWrites++;
      const now = clock();
      if (lastBackpressureWarningAt === null || now - lastBackpressureWarningAt >= BACKPRESSURE_LOG_INTERVAL_MS || now < lastBackpressureWarningAt) {
        logger.warn('gateway-session-store: write backpressure', {
          in_flight_writes: inFlightWrites.size, skipped_writes: skippedWrites,
        });
        lastBackpressureWarningAt = now;
        skippedWrites = 0;
      }
      return;
    }
    let promise;
    try {
      promise = write();
    } catch (error) {
      promise = Promise.reject(error);
    }
    const wrapped = Promise.resolve(promise).catch(() => { /* shape guarantee */ });
    const p = wrapped.finally(() => {
      inFlightWrites.delete(p);
      const next = pendingWrite;
      pendingWrite = null;
      if (next && !stopped) fireWrite(next);
    });
    inFlightWrites.add(p);
  }
  function firePersist(info) {
    lastWrittenSessionId = info.sessionId;
    lastWriteAt = clock();
    fireWrite(() => persistRow(info).catch((err) => {
      logger.warn('gateway-session-store: write failed', { error: err.message });
    }));
  }

  // Schedule a deferred write at (lastWriteAt + writeThrottleMs).
  // Idempotent — if a timer is already pending, leave it; the
  // existing timer fires `firePersist(mirror)` with whatever's
  // current at the time. .unref() so a process exit isn't pinned
  // by a pending session-flush timer (flushFinal handles the
  // final write at SIGTERM).
  function scheduleFlush() {
    if (pendingFlush) return;
    if (stopped) return;
    const delay = Math.max(0, writeThrottleMs - (clock() - lastWriteAt));
    pendingFlush = setTimeout(() => {
      pendingFlush = null;
      // Mirror may have been null-cleared between schedule and
      // fire; if so, the null-clear path already issued a Delete
      // and there's nothing to write here.
      if (!mirror || stopped) return;
      firePersist(mirror);
    }, delay);
    pendingFlush.unref();
  }

  return {
    // ── @discordjs/ws callback surface ──
    //
    // `retrieveSessionInfo` is documented sync-or-async in
    // @discordjs/ws; we keep it sync to make the null-clear race
    // analysis trivial (no await between the callback firing and
    // the value @discordjs/ws sees). The (shardId) arg is unused
    // today — single-shard means we always serve the one row —
    // but accepted for forward-compat when sharding lands.
    //
    // Returns a shallow copy. @discordjs/ws's contract doesn't
    // explicitly forbid mutation of the returned object, and if a
    // future minor mutates `sequence` in place between dispatches
    // the mirror would silently desync. Cost is one 5-field object
    // per retrieval (connect, heartbeat, and dispatch processing),
    // so the defensive copy is still free.
    retrieveSessionInfo(_shardId) {
      return mirror ? { ...mirror } : null;
    },

    // `updateSessionInfo(shardId, info)` — info=null means Discord
    // rejected the RESUME and @discordjs/ws fell back to IDENTIFY.
    //
    // Synchronous resolution from @discordjs/ws's perspective:
    // returns before DDB I/O completes so a slow DDB write doesn't
    // back-pressure the per-frame WS dispatch loop. Writes fire-
    // and-forget; flushFinal awaits the most recent one before
    // exit so the next process's hydrate sees current state.
    updateSessionInfo(_shardId, info) {
      if (stopped) return;

      if (info === null) {
        explicitlyCleared = true;
        locallyUpdated = true;
        mirror = null;
        lastWrittenSessionId = null;
        cancelPendingFlush();
        // Clear after any earlier write; a later READY can replace this queued clear.
        // The local mirror clears without waiting on DDB.
        fireWrite(() => deleteRow().catch((err) => {
          logger.warn('gateway-session-store: null-clear delete failed', { error: err.message });
        }));
        lastWriteAt = clock();
        return;
      }

      // Reject before touching the mirror or write cursor: a mismatched
      // session must not be served back to @discordjs/ws, claim a write
      // that never happened, or poison flushFinal's last-known-good row.
      if (info.shardId !== configuredShard.shardId || info.shardCount !== configuredShard.shardCount) {
        // Updates arrive on every dispatch; report persistent drift only once.
        if (!geometryMismatchLogged) {
          geometryMismatchLogged = true;
          logger.warn('gateway-session-store: ignoring session with mismatched shard geometry', {
            shardId: info.shardId,
            shardCount: info.shardCount,
          });
        }
        return;
      }

      // Mirror always updated synchronously so retrieveSessionInfo
      // sees the latest sequence even if the DDB write is throttled.
      locallyUpdated = true;
      mirror = { ...info };
      explicitlyCleared = false;

      const sessionChanged = info.sessionId !== lastWrittenSessionId;
      const throttleExpired = (clock() - lastWriteAt) >= writeThrottleMs;
      if (sessionChanged || throttleExpired) {
        cancelPendingFlush();
        firePersist(mirror);
      } else {
        scheduleFlush();
      }
    },

    // ── Lifecycle ──
    //
    // Hydrate the mirror from DDB at boot. Called once before
    // `manager.connect()` so the first `retrieveSessionInfo` call
    // (inside @discordjs/ws's identify-or-resume decision) sees
    // the persisted session if one exists. Returns the hydrated
    // info or null — caller may log it as a "RESUME path vs cold
    // start" SLI.
    async hydrate() {
      try {
        const result = await ddbClient.send(new GetCommand({
          TableName: tableName,
          Key: { shard_id: shardId },
        }));
        if (!result.Item) {
          logger.info('gateway-session-store: hydrate found no row (cold start)');
          return null;
        }
        // Validate the shape: a malformed row (missing field, wrong
        // type) is treated as "no session" rather than throwing —
        // the bot must boot even if the DDB row is corrupted, and
        // IDENTIFY recovers the session on the next READY.
        const {
          session_id,
          resume_url,
          sequence,
          session_shard_id,
          session_shard_count,
        } = result.Item;
        // Rows written before the full SessionInfo schema shipped do not have
        // the two explicit shard columns. Their primary key already encodes
        // the same `index:count`, so derive only when both fields are absent.
        // A partially migrated or contradictory row is malformed and must
        // cold-start rather than silently RESUME under the wrong shard shape.
        const rowHasNoSessionShard = session_shard_id === undefined
          && session_shard_count === undefined;
        const hydratedShardId = rowHasNoSessionShard
          ? configuredShard.shardId
          : session_shard_id;
        const hydratedShardCount = rowHasNoSessionShard
          ? configuredShard.shardCount
          : session_shard_count;
        if (typeof session_id !== 'string'
            || typeof resume_url !== 'string'
            || typeof sequence !== 'number'
            || !Number.isSafeInteger(hydratedShardId)
            || !Number.isSafeInteger(hydratedShardCount)
            || hydratedShardId !== configuredShard.shardId
            || hydratedShardCount !== configuredShard.shardCount) {
          // Log only the type signature, not the row contents. The
          // session_id and resume_url are session-bound credentials —
          // a Discord-side gateway endpoint reachable by anyone holding
          // resume_url within the ~60 s resume window. CloudWatch
          // shouldn't carry them in plaintext from a malformed-row path.
          logger.warn('gateway-session-store: hydrate found malformed row, treating as cold start', {
            types: {
              session_id: typeof session_id,
              resume_url: typeof resume_url,
              sequence: typeof sequence,
              session_shard_id: typeof session_shard_id,
              session_shard_count: typeof session_shard_count,
            },
          });
          return null;
        }
        mirror = {
          sessionId: session_id,
          resumeURL: resume_url,
          sequence,
          shardId: hydratedShardId,
          shardCount: hydratedShardCount,
        };
        durableMirror = { ...mirror };
        lastWrittenSessionId = session_id;
        // Note: NOT setting lastWriteAt here — the next dispatch
        // should hit the immediate-write path (throttleExpired=true
        // since lastWriteAt=0) so the first post-RESUME sequence
        // update lands in DDB without delay.
        logger.info('gateway-session-store: hydrated session from DDB', {
          sessionIdPrefix: session_id.slice(0, 8),
          sequence,
        });
        return mirror;
      } catch (err) {
        // Hydrate failure is non-fatal: the bot boots into IDENTIFY
        // mode and rebuilds the session from scratch. Log loudly
        // so a sustained read-fail surfaces — without it, every
        // deploy silently regresses to IDENTIFY and the operator
        // can't tell.
        logger.warn('gateway-session-store: hydrate failed, treating as cold start', {
          error: err.message,
        });
        return null;
      }
    },

    // Reconnect may replay acknowledged events; use the proven floor rather than skip an uncertain send.
    rewindToDurableCheckpoint() {
      if (!beforePersist || explicitlyCleared) return;
      mirror = durableMirror ? { ...durableMirror } : null;
      lastWrittenSessionId = mirror?.sessionId ?? null;
      lastWriteAt = 0;
      cancelPendingFlush();
    },

    // Final flush on SIGTERM. Cancels any pending throttle timer,
    // awaits the most recently fired DDB write (write or null-
    // clear), then writes the mirror's current state synchronously
    // so the next process's hydrate sees current state.
    //
    // Failure here is the worst case for the migration: the next
    // boot's hydrate returns a stale sequence and Discord replays
    // a few seconds of events (best case) or rejects the RESUME
    // and the new process IDENTIFYs (acceptable degradation). Log
    // error-level so operators can correlate a failed flush with
    // a degraded RESUME on the next boot.
    async flushFinal() {
      // Idempotent: a second SIGTERM/SIGINT racing the first must
      // not re-write the mirror to DDB. The shim's stop() is also
      // idempotent and is the production caller, but a test or a
      // future caller that drops the shim coordinator could call
      // flushFinal directly twice — this is the backstop.
      if (flushed) return;
      flushed = true;
      stopped = true;
      pendingWrite = null;
      cancelPendingFlush();
      // Drain the active write and its coalesced successor before the final write.
      // Inner .catch handlers in firePersist/null-clear already
      // logged each error.
      while (inFlightWrites.size) await Promise.allSettled([...inFlightWrites]);
      // Hydration alone grants no authority to overwrite an active peer.
      if (!locallyUpdated) return;
      try {
        if (mirror) await persistRow(mirror, true); else await deleteRow();
        lastWrittenSessionId = mirror?.sessionId ?? null;
        lastWriteAt = clock();
      } catch (err) {
        logger.error('gateway-session-store: final flush failed', { error: err.message });
      }
    },

    // Test-only / shutdown-only: drop all timers without flushing.
    // Used by gracefulShutdown when flushFinal has already run, OR
    // by tests that want to assert "no timers leak." Distinct from
    // flushFinal so the call-sites stay readable (the spec is
    // "flush then stop", which reads as `flushFinal()` followed by
    // `stop()`; the latter is implicit because flushFinal sets
    // `stopped=true`).
    stop() {
      stopped = true;
      pendingWrite = null;
      cancelPendingFlush();
    },

    // ── Test-only inspection ──
    //
    // Exposed for unit tests to assert mirror state without
    // round-tripping through DDB. Production code should NOT use
    // this — `retrieveSessionInfo` is the public API.
    _getMirrorForTest() {
      return mirror;
    },
    _getLastWriteAtForTest() {
      return lastWriteAt;
    },
    _getInFlightCountForTest() {
      return inFlightWrites.size;
    },
    // Synchronizes a test on every in-flight fire-and-forget DDB
    // write. Production callers never await this (the WS dispatch
    // loop must remain non-blocking); flushFinal handles the
    // pre-exit synchronization.
    async _awaitInFlightForTest() {
      while (inFlightWrites.size) await Promise.allSettled([...inFlightWrites]);
    },
  };
}

module.exports = {
  createGatewaySessionStore,
  DEFAULT_WRITE_THROTTLE_MS,
};
