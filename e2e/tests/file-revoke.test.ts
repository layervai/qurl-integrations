/**
 * File upload → revoke → revoked status E2E flow.
 *
 * Also requires native type:url uploads to display the exact web-app iframe;
 * these fixtures use the same tracked child/source cleanup.
 *
 * Covers the revoke path for actual file resources (images/PDFs/etc.) — the
 * other revoke tests (smoke.test.ts, link-lifecycle.test.ts) only exercise
 * URL-based qURLs (`target_url=https://example.com/...`). This file fills
 * the gap by uploading a real file via the connector's `/upload` endpoint,
 * minting a per-recipient render-at-mint view (`POST /api/mint_link`) and
 * confirming it serves through the tunnel, then revoking by resource_id and
 * confirming the qURL resource is marked revoked via getResourceStatus.
 *
 * Source DELETE is checked only through canonical source status. It does not
 * cascade to the separately minted shared-tunnel children (#1552). Cleanup
 * revokes each tracked child separately; exact native CLOSED still requires
 * the recorded owner/operator reconciliation.
 *
 * Without this coverage, a regression in the revoke API for
 * connector-uploaded resources would ship silently (URL-mint revoke
 * already covered by smoke.test.ts).
 *
 * Also home to the knock-driven SINGLE-USE enforcement test ("a consumed
 * one-time link does not serve a second knock"), driven by viewViaQurlLink. The
 * URL-target equivalent lives in url-target-one-time.test.ts. Bare-fetch suites
 * don't run the SPA knock, so their status checks pin counter coherence
 * rather than enforcement.
 *
 * Also pins two render-at-mint security guarantees (#1027, EPIC #1019), in the
 * "distinct-per-viewer watermark + `_` route-label SNI" test below:
 *
 *   - DISTINCT-PER-VIEWER WATERMARK: two qURLs minted for the SAME uploaded file
 *     resolve to two DIFFERENT `views/<mint-id>` objects — each a per-recipient
 *     baked copy. This is THE leak-traceability guarantee: a leaked image is
 *     attributable to the specific recipient whose `views/<mint-id>` it is.
 *     #1027 defines distinctness AS "different `views/` objects"; the mint-id is
 *     hex(16 random bytes), distinct per mint by construction. (The watermark
 *     itself is an INVISIBLE neural meta-seal mark — `watermark_metaseal_enabled`
 *     in sandbox — so distinctness lives in bits the harness can't see via bytes;
 *     the distinct `views/<mint-id>` object key is the strongest OBSERVABLE
 *     backstop. See the test for why a rendered-byte hash isn't asserted.)
 *   - SNI / DNS for the opaque `r_<route-label>` host: the public management
 *     `resource_id` is a key and must not be parsed as a hostname. A 200 through
 *     the actual tunnel URL proves DNS + wildcard-cert presentation for the
 *     `_`-bearing routing label end-to-end.
 */

import * as path from 'path';
import { randomUUID } from 'crypto';

import { trackedQurlResources } from '../helpers/cleanup';
import { loadEnv } from '../helpers/env';
import * as qurl from '../helpers/qurl-api';
import { runTargetPathInput } from '../helpers/targetPathInput';
import { sandboxOrigins } from '../helpers/nativeBrowserCleanup';
import { resolve } from 'node:path';
let targetPathInputSeedChild = '';
import { mintIdFromTunnelViewUrl, viewViaQurlLink, checkOwnershipConfig } from '../helpers/tunnelView';

// Explicit per-test budgets must include both views' bounded cleanup when enabled.
const nativeCleanupTestTimeout = (normal: number) =>
  process.env.QURL_NATIVE_CLEANUP_ENABLED === '1' ? 12 * 60_000 : normal;

const env = loadEnv();

// Track-before-validate, same as every other minting suite: an upload is
// recorded before any expect() can throw, so a failed knock/assertion
// can't strand the resource past cleanup (previously this file revoked
// only inline, leaking to TTL on a mid-test failure). In-test revokes go
// through tracked.revoke so the assertion stays while the ledger syncs.
const tracked = trackedQurlResources(env);

beforeAll(() => checkOwnershipConfig());

afterAll(() => tracked.revokeAll());

// Valid 1x1 transparent PNG (standard test fixture — widely used, CRC/zlib
// checks pass). Exercises the image-upload path including the fileviewer's
// watermark-stamping flow end-to-end, so a regression in image handling
// fails this test loudly.
//
// Source: the canonical "smallest valid PNG" (67 bytes) — base64 form is
// `iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=`.
// Hex-literal spelling below keeps the test self-contained and easy to
// diff if bytes need swapping for a different fixture.
const ONE_PIXEL_PNG = Uint8Array.from(
  Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
    'base64',
  ),
);

describe('File Revoke', () => {
  // TODO(upstream-contract): infra verify-native-url-smoke-result.sh requires this exact test title.
  test('type:url upload renders the exact web app through a native recipient view', async () => {
    const target = `https://example.com/?release=${randomUUID()}`;
    const upload = await qurl.uploadFile(env.UPLOAD_API_URL, {
      bytes: Buffer.from(JSON.stringify({ type: 'url', content: target })),
      filename: 'native-web-app.json', mime: 'application/json',
    }, env.QURL_API_KEY);
    tracked.track(upload.resource_id);
    const minted = await qurl.mintConnectorView(env.UPLOAD_API_URL, upload.resource_id, env.QURL_API_KEY, {
      expiresAt: new Date(Date.now() + 10 * 60 * 1000).toISOString(), oneTimeUse: true,
    });
    tracked.trackChild(minted.qurl_id);
    const view = await viewViaQurlLink(minted.qurl_link, {
      ownership: { resource_id: upload.resource_id, qurl_id: minted.qurl_id, expires_at: minted.expires_at },
      expectedIframeSrc: target,
    });
    expect(view.status).toBe(200);
    expect(mintIdFromTunnelViewUrl(view.url)).toMatch(/^[0-9a-f]{32}$/);
  }, nativeCleanupTestTimeout(90_000));

  test('upload file → view 200 → revoke → resource status revoked', async () => {
    const upload = await qurl.uploadFile(
      env.UPLOAD_API_URL,
      { bytes: ONE_PIXEL_PNG, filename: 'revoke-test.png', mime: 'image/png' },
      env.QURL_API_KEY,
    );
    tracked.track(upload.resource_id);

    // Mint the RECIPIENT view, then drive the real knock against THAT link.
    // Why not reuse upload.qurl_link: in render-at-mint mode the /upload qurl_link
    // is the connector's "never-shared per-upload qURL" (its knock 404s).
    // Recipients only ever reach content through a per-recipient view minted via
    // POST /api/mint_link, whose knock resolves to
    // r_<tunnel>.qurl.site/views/<mint-id>. expires_at is required by
    // render-at-mint (1h here; the connector clamps to its own cap).
    const expiresAt = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    const minted = await qurl.mintConnectorView(env.UPLOAD_API_URL, upload.resource_id, env.QURL_API_KEY, {
      expiresAt,
      oneTimeUse: true,
    });
    tracked.trackChild(minted.qurl_id);

    // View through the REAL recipient path: qurl.link → NHP knock → tunnel view.
    // #1111 decommissioned the legacy fileviewer host, so only a real browser
    // completes the SPA-driven knock (the SPA reads the signed fragment in JS). A
    // 200 means the baked image served end-to-end through the tunnel.
    const view = await viewViaQurlLink(minted.qurl_link, { ownership: { resource_id: upload.resource_id, qurl_id: minted.qurl_id, expires_at: minted.expires_at } });
    expect(view.status).toBe(200);

    // Resource-level canary guarding the post-revoke lifecycle assertion.
    const pre = await qurl.pollResourceStatus(
      env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id, (s) => s !== null,
    );
    qurl.assertStatusVisible(pre, `pre-revoke uploaded resource_id ${upload.resource_id}`);

    const revoked = await tracked.revoke(upload.resource_id);
    expect(revoked).toBe(true);

    // Canonical post-revoke assertion: management reads retain the resource and
    // report `revoked` (matches smoke.test.ts). (Synchronous delete-on-revoke of the
    // baked object is tracked separately under the render-at-mint cleanup path.)
    const status = await qurl.getResourceStatus(
      env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id,
    );
    expect(status.status).toBe('revoked');
    targetPathInputSeedChild = minted.qurl_id;
    // Preserve the 90s upload/browser budget and add one confirmation wait.
  }, nativeCleanupTestTimeout(90_000 + qurl.REVOKE_CONFIRM_WAIT_MS));

  test('distinct-per-viewer watermark + DNS-safe route-label SNI on the tunnel', async () => {
    // ONE upload → TWO minted recipient views. The whole point of render-at-mint:
    // each recipient gets their OWN baked `views/<mint-id>` object, so a leak is
    // traceable to the specific recipient.
    const upload = await qurl.uploadFile(
      env.UPLOAD_API_URL,
      { bytes: ONE_PIXEL_PNG, filename: 'distinct-viewer.png', mime: 'image/png' },
      env.QURL_API_KEY,
    );
    tracked.track(upload.resource_id);

    // Mint two independent views for the SAME resource. expires_at is required by
    // render-at-mint (1h; the connector clamps to its own cap). One-time-use, so
    // each link is consumed by exactly one knock — matching one viewViaQurlLink call.
    // Sequential, NOT Promise.all: this mirrors the proven single-mint path exactly
    // (the existing test above, green in the sandbox gate) rather than introducing a
    // concurrent per-resource double-bake the gate has never exercised — robustness
    // for the first post-merge run, at the cost of one extra mint round-trip.
    const expiresAt = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    const mintedA = await qurl.mintConnectorView(env.UPLOAD_API_URL, upload.resource_id, env.QURL_API_KEY, {
      expiresAt,
      oneTimeUse: true,
    });
    tracked.trackChild(mintedA.qurl_id);
    const mintedB = await qurl.mintConnectorView(env.UPLOAD_API_URL, upload.resource_id, env.QURL_API_KEY, {
      expiresAt,
      oneTimeUse: true,
    });
    tracked.trackChild(mintedB.qurl_id);
    // Each mint MUST yield its own distinct qurl.link, or the two viewers below
    // would just be re-driving the same one-time link (and the second would 404).
    expect(mintedA.qurl_link).not.toBe(mintedB.qurl_link);

    // Drive BOTH minted links through the real recipient path (qurl.link → NHP
    // knock → tunnel view). Sequential, NOT Promise.all: each call launches its own
    // cold chromium and these run on a single jest worker (maxWorkers:1) — serial
    // keeps peak memory to one browser and avoids the two knocks racing for the
    // shared CI egress IP's WAF budget.
    // Open B first so its real existing object path is known. Its browser closes
    // before A opens; A's same-session probe never follows B's admission link.
    const viewB = await viewViaQurlLink(mintedB.qurl_link, { ownership: { resource_id: upload.resource_id, qurl_id: mintedB.qurl_id, expires_at: mintedB.expires_at } });
    const viewA = await viewViaQurlLink(mintedA.qurl_link, {
      ownership: { resource_id: upload.resource_id, qurl_id: mintedA.qurl_id, expires_at: mintedA.expires_at },
      siblingViewPath: new URL(viewB.url).pathname,
    });

    // Both recipients get a served (200) per-recipient object end-to-end.
    expect(viewA.status).toBe(200);
    expect(viewB.status).toBe(200);

    // ── Distinct-per-viewer watermark (THE leak-traceability guarantee) ──
    // Each view resolves to its OWN `views/<mint-id>` object. The mint-id is a
    // 128-bit crypto-random hex token, distinct per mint by construction, so two
    // mints for the same upload land on two DIFFERENT baked objects — which IS how
    // #1027 defines "distinct watermarks: different `views/` objects". This is the
    // strongest OBSERVABLE assertion: the watermark is an invisible neural
    // meta-seal mark (`watermark_metaseal_enabled` in sandbox), so a rendered-byte
    // hash can't witness distinctness — on a 1×1 transparent fixture the mark has
    // no spatial capacity and the re-encode could be byte-identical OR differ only
    // by encoder nondeterminism, so a byte comparison would be meaningless or flaky
    // either way. Forensic bit-level distinctness is the watermark service's
    // /detect contract (covered by the connector's verify-watermark tooling), not
    // something this browser harness can see. The distinct `views/<mint-id>` object
    // key is the pinned guarantee here.
    const mintIdA = mintIdFromTunnelViewUrl(viewA.url);
    const mintIdB = mintIdFromTunnelViewUrl(viewB.url);
    expect(mintIdA).toMatch(/^[0-9a-f]+$/); // hex mint-id (mintid.go: isHexMintID)
    expect(mintIdB).toMatch(/^[0-9a-f]+$/);
    expect(mintIdA).not.toBe(mintIdB); // ← distinct per-recipient `views/` objects

    // Each recipient uses a fresh 256-bit base32 browser routing label.
    // Both successful views must pass DNS and TLS SNI on that exact label.
    for (const url of [viewA.url, viewB.url]) {
      const host = new URL(url).hostname;
      expect(host).toMatch(/^q-[a-z2-7]{52}\.qurl\.site(?:\.|$)/);
    }

    expect(new URL(viewA.url).origin).not.toBe(new URL(viewB.url).origin);

    // Source cleanup only; shared-tunnel children require owner cleanup (#1552).
    const revoked = await tracked.revoke(upload.resource_id);
    expect(revoked).toBe(true);
    const status = await qurl.getResourceStatus(
      env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id,
    );
    expect(status.status).toBe('revoked');
    // Keep the 180s total for two browser views; spend 35s of existing margin
    // on confirmation. This case took 10.3s in the final sandbox run.
  }, nativeCleanupTestTimeout(145_000 + qurl.REVOKE_CONFIRM_WAIT_MS));

  test('a consumed one-time link does not serve a second knock (single-use enforced)', async () => {
    // THE knock-driven enforcement guard for one-time links. The URL-mint
    // suites (smoke/concurrency) can only exercise the bare-fetch path —
    // the SPA knock that CONSUMES a use is client-side JS, so their
    // status checks pin counter coherence, not enforcement (a bare GET
    // may never advance use_count; URL-target knock coverage is #951).
    // This test drives the real recipient flow twice: the first knock
    // serves the view (consuming the link); a second knock on the SAME
    // link must not serve.
    const upload = await qurl.uploadFile(
      env.UPLOAD_API_URL,
      { bytes: ONE_PIXEL_PNG, filename: 'single-use.png', mime: 'image/png' },
      env.QURL_API_KEY,
    );
    tracked.track(upload.resource_id);

    const expiresAt = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    const minted = await qurl.mintConnectorView(env.UPLOAD_API_URL, upload.resource_id, env.QURL_API_KEY, {
      expiresAt,
      oneTimeUse: true,
    });
    tracked.trackChild(minted.qurl_id);

    const first = await viewViaQurlLink(minted.qurl_link, { ownership: { resource_id: upload.resource_id, qurl_id: minted.qurl_id, expires_at: minted.expires_at } });
    expect(first.status).toBe(200);

    // Both rejection messages are valid "did not serve" shapes (knock
    // rejected → no …/views/ response at all, or a non-200 view). A
    // RESOLVING second view fails this assertion — the exact
    // reusable-links bug. Message-narrowed so an unrelated goto/network
    // failure still reds instead of false-passing as "not served".
    // Reduced budget for the negative arm: a real view lands in seconds
    // (tunnelView.ts's sandbox-proven note), so 20s amply proves "did
    // not serve" without spending the default 30s on a pass-by-timeout.
    await expect(
      viewViaQurlLink(minted.qurl_link, { timeoutMs: 20_000, expectedNoAdmission: true, ownership: { resource_id: upload.resource_id, qurl_id: minted.qurl_id, expires_at: minted.expires_at } }),
    ).rejects.toThrow(/no tunnel-view response|tunnel-view returned/);

    // Cleanup as assertion (tracked.revoke also syncs the afterAll ledger).
    const revoked = await tracked.revoke(upload.resource_id);
    expect(revoked).toBe(true);
    // Check retained resource state after the confirmed protection update.
    const status = await qurl.getResourceStatus(
      env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id,
    );
    expect(status.status).toBe('revoked');
    // Keep the 150s total for one view plus a 20s negative knock and revoke.
    // The confirmation wait uses existing margin; measured work took 34.9s.
  }, nativeCleanupTestTimeout(115_000 + qurl.REVOKE_CONFIRM_WAIT_MS));

  test('double revoke on file is idempotent', async () => {
    const upload = await qurl.uploadFile(
      env.UPLOAD_API_URL,
      { bytes: ONE_PIXEL_PNG, filename: 'double-revoke.png', mime: 'image/png' },
      env.QURL_API_KEY,
    );
    tracked.track(upload.resource_id);

    const first = await tracked.revoke(upload.resource_id);
    expect(first).toBe(true);

    // Second revoke should not throw. `revokeLink` is typed Promise<boolean>
    // and the smoke/link-lifecycle sibling test uses the same "does not
    // throw" contract. Covered by `resolves.not.toThrow()` for the
    // explicit contract expression.
    // confirmPending: false — this call's boolean is DISCARDED (the contract
    // pinned here is "does not reject"), so waiting out a protection-update
    // directive would spend up to REVOKE_CONFIRM_WAIT_MS computing a value
    // nobody reads.
    await expect(
      qurl.revokeLink(env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id, {
        confirmPending: false,
      }),
    ).resolves.not.toThrow();

    // Resource is still revoked after the redundant call.
    const status = await qurl.getResourceStatus(
      env.MINT_API_URL, env.QURL_API_KEY, upload.resource_id,
    );
    expect(status.status).toBe('revoked');
    // Keep the 120s total for upload and two DELETEs; only the first confirms.
    // Measured 9.8s without a retry, 48.0s with a retry in the earlier run.
  }, nativeCleanupTestTimeout(85_000 + qurl.REVOKE_CONFIRM_WAIT_MS));
});

// Only the reviewed normal file workflow enables this operator probe.
(process.env.QURL_TARGET_PATH_INPUT_PROBE === '1' ? test : test.skip)(
  'both target-path mint routes on the existing owned Connector parent', async () => {
    await runTargetPathInput(targetPathInputSeedChild, env.QURL_API_KEY,
      resolve('owned-target-path-input-journal.jsonl'), sandboxOrigins().api);
  }, 900_000,
);
