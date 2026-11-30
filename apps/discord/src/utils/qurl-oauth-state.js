// State token for the qURL OAuth flow (/qurl-admin setup → Auth0 → mint API key).
//
// Distinct from the GitHub OAuth state in commands.js because the binding
// shape is different: GitHub state binds discord_id only; qURL state binds
// guild_id + discord_user_id + nonce + expiry. Sharing OAUTH_STATE_SECRET
// with GitHub OAuth is fine — the differing payloads + a `kind` field make
// cross-purpose forgery (replay a GitHub state as a qURL state, or vice
// versa) impossible: the `kind` is HMAC-covered, so flipping it invalidates
// the signature.
//
// Format:
//   state = base64url(JSON({k: 'qurl-oauth', g: guildId, u: discordUserId,
//                           n: nonce, a?: authStartedAt, e: expirySec})) + '.' + sigHex
//   sig   = HMAC-SHA256(state secret, payload).hex
//
// 15-minute TTL. After Auth0 redirects back, the callback re-verifies the
// signature, parses the payload, checks `kind === 'qurl-oauth'`, and asserts
// expiry. Tampering across the boundary fails.
//
// Replay protection note: within the 15-minute TTL the same signed state
// CAN be presented to /callback multiple times by the same browser
// session — there's no consumed-nonce store. The practical impact is
// bounded because Auth0's `code` parameter is single-use and short-lived
// (so the second presentation needs a fresh Auth0 grant), and a re-mint
// on the bot side is conditional on the saved key and durable owner. The signed
// state is NOT a one-shot token; it's an integrity envelope. PR copy and
// route comments avoid the "single-use" framing for that reason.
const crypto = require('crypto');
const { nowEpochSeconds } = require('./time');
const { createStateSigner } = require('./oauth-state');

const STATE_KIND = 'qurl-oauth';
// The original setup link and OAuth completion share one 15-minute expiry.
// Redirects record a fresh authentication time without extending that expiry.
const STATE_TTL_SECONDS = 15 * 60;
const ACCOUNT_FINGERPRINT_CONTEXT = 'qurl-account-fingerprint:v1';

// Secret precedence (highest first): QURL_OAUTH_STATE_SECRET — the
// flow-dedicated key, preferred going forward so ops can rotate this
// signer on its own schedule — then OAUTH_STATE_SECRET, the legacy
// shared secret. kind-binding on the state token already prevents
// cross-purpose forgery, so sharing was secure; the precedence here is
// purely operational hygiene per PR #177 review (issue #184). The
// 32-char minimum secret length, the jest-only random fallback, and
// the rotation playbook all live in the shared signer — see
// utils/oauth-state.js.
const qurlOAuthStateSigner = createStateSigner({
  flowLabel: 'qURL OAuth state',
  secretConfigKeys: ['QURL_OAUTH_STATE_SECRET', 'OAUTH_STATE_SECRET'],
});

// Derive a purpose-specific HMAC subkey so published audit values never expose
// known-plaintext pairs for the live OAuth-state signing key. The fingerprint
// remains pseudonymous (not anonymous) and changes when the parent secret
// rotates. Compare values only within one reported key epoch. ':' also keeps
// these preimages outside verifyQurlOAuthState's base64url-only payload space.
function fingerprintQurlAccountSubject(subject) {
  if (typeof subject !== 'string' || !subject) {
    throw new TypeError('fingerprintQurlAccountSubject: subject must be a non-empty string');
  }
  return qurlOAuthStateSigner.signDerived(
    ACCOUNT_FINGERPRINT_CONTEXT,
    `qurl-account-subject:${subject}`,
  );
}

// Short, non-secret tag shared by every fingerprint produced under the same
// HMAC key. Audit queries group by this before comparing subjects, so a key
// rotation is visible rather than misclassified as an owner change.
function qurlAccountFingerprintKeyEpoch() {
  return qurlOAuthStateSigner.signDerived(
    ACCOUNT_FINGERPRINT_CONTEXT,
    'qurl-account-fingerprint-key-epoch:v1',
  )
    .slice(0, 12);
}

function b64urlEncode(buf) {
  return Buffer.from(buf).toString('base64')
    .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function b64urlDecode(str) {
  // Re-pad to a multiple of 4 — base64url-encoded payloads strip trailing '='.
  const padded = str + '='.repeat((4 - (str.length % 4)) % 4);
  return Buffer.from(padded.replace(/-/g, '+').replace(/_/g, '/'), 'base64');
}

function signQurlOAuthState(guildId, discordUserId) {
  if (typeof guildId !== 'string' || !guildId) {
    throw new TypeError('signQurlOAuthState: guildId must be a non-empty string');
  }
  if (typeof discordUserId !== 'string' || !discordUserId) {
    throw new TypeError('signQurlOAuthState: discordUserId must be a non-empty string');
  }
  const nonce = crypto.randomBytes(16).toString('hex');
  const expirySec = nowEpochSeconds() + STATE_TTL_SECONDS;
  const payload = {
    k: STATE_KIND,
    g: guildId,
    u: discordUserId,
    n: nonce,
    e: expirySec,
  };
  return signStatePayload(payload);
}

function signStatePayload(payload) {
  const encoded = b64urlEncode(JSON.stringify(payload));
  return `${encoded}.${qurlOAuthStateSigner.sign(encoded)}`;
}

function signQurlOAuthRedirectState(state) {
  const verified = verifyQurlOAuthState(state);
  if (!verified.ok) return null;
  const { guildId, discordUserId, expirySec } = verified.payload;
  return signStatePayload({
    k: STATE_KIND, g: guildId, u: discordUserId,
    n: crypto.randomBytes(16).toString('hex'),
    a: Math.floor(Date.now() / 1000), e: expirySec,
  });
}

// Returns { ok: true, payload } on success, or { ok: false, reason } on
// failure. Reasons are intentionally coarse-grained on the wire ("invalid",
// "expired") so a probing attacker can't distinguish "wrong format" from
// "wrong signature" — caller logs the granular reason for triage.
//
// Not total over misconfiguration: a missing or sub-floor signing secret
// THROWS (same contract as signing — see utils/oauth-state.js) rather
// than returning { ok: false }. Boot-time enforcement rules that out in
// production; in dev the route's error handling turns it into a 500.
function verifyQurlOAuthState(state) {
  if (typeof state !== 'string') return { ok: false, reason: 'not_a_string' };
  const parts = state.split('.');
  if (parts.length !== 2) return { ok: false, reason: 'malformed_parts' };
  const [encoded, sig] = parts;
  if (!/^[A-Za-z0-9_-]+$/.test(encoded) || !/^[0-9a-f]{64}$/.test(sig)) {
    return { ok: false, reason: 'malformed_chars' };
  }
  // The shared verify folds a comparison-shape failure (the old
  // 'sig_compare_threw' reason) into `false` — unreachable anyway now
  // that the charset regex above guarantees equal-length hex buffers.
  if (!qurlOAuthStateSigner.verify(encoded, sig)) {
    return { ok: false, reason: 'sig_mismatch' };
  }

  let payload;
  try {
    payload = JSON.parse(b64urlDecode(encoded).toString('utf8'));
  } catch {
    return { ok: false, reason: 'payload_unparseable' };
  }
  if (payload?.k !== STATE_KIND) return { ok: false, reason: 'wrong_kind' };
  if (typeof payload.g !== 'string' || !payload.g) return { ok: false, reason: 'no_guild_id' };
  if (typeof payload.u !== 'string' || !payload.u) return { ok: false, reason: 'no_user_id' };
  if (typeof payload.n !== 'string' || !/^[a-f0-9]{32}$/.test(payload.n)) return { ok: false, reason: 'invalid_nonce' };
  if (typeof payload.e !== 'number') return { ok: false, reason: 'no_expiry' };
  if (nowEpochSeconds() >= payload.e) return { ok: false, reason: 'expired' };
  return {
    ok: true,
    payload: { guildId: payload.g, discordUserId: payload.u, nonce: payload.n, expirySec: payload.e, authStartedAt: payload.a },
  };
}

module.exports = {
  signQurlOAuthState,
  signQurlOAuthRedirectState,
  verifyQurlOAuthState,
  fingerprintQurlAccountSubject,
  qurlAccountFingerprintKeyEpoch,
  STATE_KIND,
  STATE_TTL_SECONDS,
};
