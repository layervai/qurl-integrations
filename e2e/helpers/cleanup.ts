/**
 * Per-run test-resource hygiene shared by the suites that mint real qURL
 * resources or post real Discord messages.
 *
 * Generalizes the two patterns proven in location-variants.test.ts
 * (added for qurl-integrations#657; that file now imports them from
 * here):
 *
 *  - RUN_NONCE / withRunNonce(): qurl-service dedups resources by
 *    (owner_id, target_url, type), so a generic fixture URL like
 *    `https://example.com/parallel-0` would resolve to the SAME live
 *    resource across runs (and across concurrently-running suites).
 *    Tagging every minted target_url with a per-run nonce keeps each
 *    run's resources private to that run — which is what makes the
 *    afterAll revocation below unambiguously safe: this run only ever
 *    revokes resources no other run can be holding.
 *
 *  - trackedQurlResources(): record the resource_id of every mint BEFORE
 *    asserting on the mint result (track-before-validate, so a failing
 *    expect can't leak an already-minted resource past cleanup), then
 *    revoke them all in afterAll. Cleanup attempts every tracked child and
 *    source, retains failed entries for retry, then fails the hook if any
 *    revocation was not confirmed. Neither confirms native CLOSED.
 *
 *  - trackedDiscordMessages(): the same idea for the Discord suites,
 *    whose leaked "resources" are bot messages piling up in the shared
 *    test channel — track every sent message, best-effort delete in
 *    afterAll.
 */

import * as discord from './discord-api';
import * as qurl from './qurl-api';
import { CleanupRetryBudget } from './http';

// Additional retry waits total at most 10 seconds per sweep, not per entry.
const CLEANUP_RETRY_WAIT_MS = 10_000;

/** Per-run nonce baked into every minted target_url. URL-safe
 * (alphanumeric + hyphen), so it never alters the escaping a fixture
 * exercises. Module-private: consumers go through withRunNonce().
 * Under Jest's per-file module sandbox this evaluates once per test
 * FILE, so each suite gets its own nonce — even more isolation than
 * the per-run framing above implies. */
const RUN_NONCE = `e2e-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;

/** Append RUN_NONCE as a query param without disturbing the URL's shape:
 * inserted before any `#fragment`, `?` vs `&` chosen from the existing
 * query. Deliberately NOT a `new URL()` round-trip — that would
 * percent-encode the raw unicode / special chars location-variants'
 * fixtures exist to exercise. */
export function withRunNonce(url: string): string {
  const hashIdx = url.indexOf('#');
  const base = hashIdx === -1 ? url : url.slice(0, hashIdx);
  const fragment = hashIdx === -1 ? '' : url.slice(hashIdx);
  const sep = base.includes('?') ? '&' : '?';
  return `${base}${sep}_e2e_nonce=${RUN_NONCE}${fragment}`;
}

export interface QurlResourceTracker {
  /** Record a minted resource for afterAll revocation. Call BEFORE
   * asserting on the mint result. Guarded on a defined id so a malformed
   * mint fails only its own assertions, not also a spurious
   * `revokeLink(undefined)` warning in afterAll. */
  track(resourceId: string | undefined): void;
  /** Record each returned child before assertions. Child failures fail cleanup;
   * source revocation does not cascade to shared-tunnel children. */
  trackChild(qurlId: string): void;
  /** Revoke a tracked resource NOW, with the tracker's credentials, and
   * drop it from the afterAll ledger on success (so cleanup doesn't
   * re-revoke it and warn about the expected not-ok); on failure it
   * stays tracked for the afterAll retry. Returns revokeLink's boolean
   * so revoke-under-test call sites assert on it directly — which is why this
   * path CONFIRMS: on an NHP-protected resource it waits out qurl-service's
   * protection-update 503, costing up to REVOKE_CONFIRM_WAIT_MS. Size a test
   * budget off that export. revokeAll skips the wait via an option deliberately
   * NOT exposed here: opting out is cleanup's call, not a caller's. Negative
   * revoke tests (wrong key, nonexistent id) should keep calling
   * qurl.revokeLink directly — those must not touch the ledger. */
  revoke(resourceId: string): Promise<boolean>;
  /** Revoke everything still tracked, then throw if any entry failed.
   * All tracked entries are attempted before throwing. Wire up as
   * `afterAll(() => tracked.revokeAll())`. */
  revokeAll(): Promise<void>;
}

export function trackedQurlResources(env: {
  MINT_API_URL: string;
  QURL_API_KEY: string;
}, childOwnerKey = env.QURL_API_KEY): QurlResourceTracker {
  // A Set, not an array: qurl-service may dedup two mints of the same
  // target_url to one resource_id (link-lifecycle's same-target test),
  // and one revoke per resource is enough.
  const ids = new Set<string>();
  const children = new Set<string>();
  // Shared by revoke() and revokeAll() so EVERY successful revoke —
  // test-time or cleanup-time — drops the id from the ledger.
  // Cleanup only retries rate limits; test-time revokes confirm the update.
  const revoke = async (
    resourceId: string,
    { confirmPending = true, cleanupRetryBudget }: { confirmPending?: boolean; cleanupRetryBudget?: CleanupRetryBudget } = {},
  ): Promise<boolean> => {
    const ok = await qurl.revokeLink(
      env.MINT_API_URL, env.QURL_API_KEY, resourceId, { confirmPending, cleanupRetryBudget },
    );
    if (ok) ids.delete(resourceId);
    return ok;
  };
  return {
    track(resourceId) {
      if (resourceId) ids.add(resourceId);
    },
    trackChild(qurlId) {
      children.add(qurlId);
    },
    revoke,
    async revokeAll() {
      const cleanupRetryBudget = { remainingMs: CLEANUP_RETRY_WAIT_MS };
      const failedChildren: string[] = [];
      const failedSources: string[] = [];
      for (const id of children) {
        try {
          // The connector owns viewer children. Uploads still belong to the caller.
          await qurl.revokeChild(env.MINT_API_URL, childOwnerKey, id, undefined, cleanupRetryBudget);
          children.delete(id);
        } catch (error) {
          const status = (error as { status?: unknown } | null)?.status;
          const detail = typeof status === 'number' && Number.isInteger(status)
            ? `HTTP ${status}` : error instanceof TypeError ? 'TypeError' : 'Error';
          failedChildren.push(`${id} (${detail})`);
        }
      }
      // Deliberately serial WITH a short pause between requests
      // (symmetric with deleteAll): a
      // burst — even a serial back-to-back one, ~50-60 DELETEs after the
      // concurrency stress test — invites 429s that would leave
      // stragglers leaked until their TTL, the exact failure this module
      // exists to prevent. Gentleness beats wall-clock here; consumers
      // that track enough resources to threaten jest's hook budget own
      // that math via an afterAll timeout override (concurrency.test.ts).
      // Snapshot the ids: revoke() deletes from the Set mid-iteration.
      let first = true;
      for (const id of [...ids]) {
        if (!first) await new Promise((r) => setTimeout(r, 250));
        first = false;
        try {
          const ok = await revoke(id, { confirmPending: false, cleanupRetryBudget });
          // HTTP failures return false; network failures throw. Report both.
          if (!ok) {
            failedSources.push(`${id} (not confirmed)`);
          }
        } catch (error) {
          const status = (error as { status?: unknown } | null)?.status;
          const detail = typeof status === 'number' && Number.isInteger(status)
            ? `HTTP ${status}` : error instanceof TypeError ? 'TypeError' : 'Error';
          failedSources.push(`${id} (${detail})`);
        }
      }
      const failures: string[] = [];
      if (failedChildren.length) failures.push(`Child cleanup failed for: ${failedChildren.join(', ')}`);
      if (failedSources.length) failures.push(`Source cleanup failed for: ${failedSources.join(', ')}`);
      if (failures.length) throw new Error(failures.join('; '));
    },
  };
}

export interface DiscordMessageTracker {
  /** Record a bot-sent message for afterAll deletion. Call right after
   * the send, before asserting on it. */
  track(msg: { id: string; channel_id: string }): void;
  /** Best-effort deletion of every tracked message (bots may always
   * delete their own posts). Wire up as
   * `afterAll(() => sentMessages.deleteAll())`. */
  deleteAll(): Promise<void>;
}

export function trackedDiscordMessages(env: { BOT_TOKEN: string }): DiscordMessageTracker {
  // Keyed by message id (symmetric with the resource tracker's Set):
  // tracking the same message twice must not queue a second delete
  // that would 404 and emit a spurious warning.
  const messages = new Map<string, string>(); // message id -> channel_id
  return {
    track(msg) {
      messages.set(msg.id, msg.channel_id);
    },
    async deleteAll() {
      const cleanupRetryBudget = { remainingMs: CLEANUP_RETRY_WAIT_MS };
      // Serial for the same reason as revokeAll, PLUS a short pause
      // between deletes: Discord's per-channel delete bucket rate-limits
      // bursts. Any 429 retry shares the sweep's bounded wait allowance.
      let first = true;
      for (const [id, channelId] of messages) {
        if (!first) await new Promise((r) => setTimeout(r, 250));
        first = false;
        try {
          await discord.deleteMessage(env.BOT_TOKEN, channelId, id, cleanupRetryBudget);
        } catch (err) {
          // Best-effort: stale test messages are channel noise, not live
          // grants — warn for visibility, never fail the run.
          console.warn(`afterAll: best-effort delete of message ${id} threw: ${String(err)}`);
        }
      }
    },
  };
}
