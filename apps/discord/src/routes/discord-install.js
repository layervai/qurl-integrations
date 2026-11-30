const { nowEpochSeconds } = require('../utils/time');
// Stage-2 entry point — "Add to Discord, select server" install flow.
//
// User-facing experience:
//   1. Admin clicks "Add to Discord" on layerv.ai, which opens this
//      router's /install endpoint and redirects to Discord.
//   2. Discord shows the standard "Which server?" picker → admin selects.
//   3. Discord shows the bot's permission consent → admin clicks Authorize.
//   4. Discord redirects HERE: /oauth/discord/callback?code=…&state=…
//      (`guild_id` may also be present as an advisory hint).
//   5. This route exchanges the Discord code for an access_token, calls
//      /users/@me to get the admin's Discord user ID, then 302-chains to
//      Auth0 with a qURL OAuth state binding (guildId + discordUserId)
//      so the existing /oauth/qurl/callback can finish the flow (mint
//      qURL API key on qurl-service, persist to guild_configs, DM admin).
//
// One unbroken click chain from "Add to Discord" → "qURL is ready" — no
// admin-visible step between Discord consent and Auth0 consent.
//
// CSRF posture (LOAD-BEARING — do not remove without replacing):
//   /install keeps a random secret in a host-only, HttpOnly, SameSite=Lax
//   cookie. After callback-fleet adoption, URLs carry only its SHA-256 hash.
//   /callback verifies this browser binding before exchanging Discord's code.
//   Existing legacy states remain valid until their original cookie expiry.
//   A callback URL forwarded from another browser therefore fails closed
//   before it can bind that browser's qURL account to the attacker's guild.
//   The cookie is intentionally single-slot: a second /install request in
//   the same browser invalidates the first tab (last writer wins).
//   A cross-site request can also start a second install and overwrite that
//   slot; this can interrupt consent but cannot bind an account or guild.
//   State consumption is enforced by the browser accepting the clear-cookie
//   response, not by a server-side ledger. Discord's authorization code is
//   itself single-use, so reattaching the cookie cannot repeat a successful
//   code exchange.
//   The first-party entrypoint removes the cross-repo signed-state contract
//   previously proposed in #179; the service that verifies state now mints it.

const crypto = require('crypto');
const express = require('express');
const config = require('../config');
const logger = require('../logger');
const { signQurlOAuthState, signQurlOAuthRedirectState, verifyQurlOAuthState } = require('../utils/qurl-oauth-state');
const { createPkcePair } = require('../utils/oauth-pkce');
const { buildAuth0AuthorizeUrl } = require('../utils/auth0-authorize-url');
const { rateLimit, installRateLimit } = require('../utils/oauth-rate-limit');
const {
  DISCORD_INSTALL_SESSION_COOKIE,
  setQurlOAuthCookie,
  setQurlOAuthPkceCookie,
  setDiscordInstallSessionCookie,
  clearDiscordInstallSessionCookie,
  DISCORD_INSTALL_COOKIE_TTL_SECONDS,
} = require('../utils/oauth-cookies');
const { readCookie, timingSafeStringEqual } = require('../utils/cookies');
const { singleStringParam } = require('../utils/query-params');
const { renderNotConfiguredPage } = require('../utils/oauth-not-configured');

// Network-call timeouts — same shape as routes/qurl-oauth.js. Centralized
// so a future "Discord OAuth2 is slow under load" tuning is one constant
// to flip.
const DISCORD_TIMEOUT_MS = 15000;
// View Channels + Send Messages + Embed Links + Use Application Commands.
const DISCORD_BOT_PERMISSION_BITS = [10, 11, 14, 31];
const DISCORD_BOT_PERMISSION_VALUE = DISCORD_BOT_PERMISSION_BITS
  .reduce((permissions, bit) => permissions | (1n << BigInt(bit)), 0n);
const DISCORD_BOT_PERMISSIONS = DISCORD_BOT_PERMISSION_VALUE.toString();
// Discord serializes permission bitfields as decimal strings so they can grow
// beyond JavaScript's safe integer range. BigInt keeps future high bits intact;
// the length bound caps attacker-controlled log and parse work.
const DISCORD_PERMISSION_VALUE_RE = /^\d{1,100}$/;
const DISCORD_INSTALL_SCOPES = 'identify bot applications.commands';
// Discord requires the authorize request and token exchange to use a
// byte-for-byte identical redirect URI. Keep one builder for both legs.
function discordRedirectUri() {
  return `${config.BASE_URL}/oauth/discord/callback`;
}

const router = express.Router();

// `detail` describes the immediate failure; we append a remediation
// hint that fits any failure during the callback. Discord's external
// Require OAuth2 Code Grant setting determines whether the bot is already
// installed, so offer both safe recovery paths. Configuration failures use
// renderNotConfiguredPage instead because no callback retry can repair them.
// Callers MUST pass literal headline/detail strings, never provider or query text.
function renderError(res, statusCode, headline, detail) {
  return res.status(statusCode).send(res.renderPage({
    title: 'Discord Install Failed',
    icon: '❌',
    heading: headline,
    message: `If the bot is already in your server, run /qurl-admin setup there. If it is not, start again from Add to Discord. Details: ${detail}`,
    type: 'error',
  }));
}

// The cookie is `<expiry epoch seconds>.<32 random bytes, base64url>`. The expiry
// needs no signature: it is only honoured when the browser also presents the
// matching __Host- cookie, which an attacker cannot plant, so the server
// enforces the same TTL as the cookie's Max-Age instead of trusting the browser.
const INSTALL_STATE_RE = /^(\d{1,12})\.[A-Za-z0-9_-]{43}$/;

function mintInstallCookie() {
  const expirySec = nowEpochSeconds() + DISCORD_INSTALL_COOKIE_TTL_SECONDS;
  return `${expirySec}.${crypto.randomBytes(32).toString('base64url')}`;
}

function installStateForCookie(cookieState) {
  return crypto.createHash('sha256').update(cookieState).digest('hex');
}

function inspectInstallState(req, state) {
  const cookieState = readCookie(req, DISCORD_INSTALL_SESSION_COOKIE);
  const cookieMatch = INSTALL_STATE_RE.exec(cookieState || '');
  const matches = Boolean(cookieMatch && state && (
    timingSafeStringEqual(installStateForCookie(cookieState), state)
    // shortcut: active legacy installs need raw state, remove after fleet-wide hashed minting for 30 minutes.
    || timingSafeStringEqual(cookieState, state)
  ));
  const expirySec = matches ? Number(cookieMatch[1]) : NaN;
  return {
    hasCookie: Boolean(cookieState),
    matches,
    valid: matches && expirySec > nowEpochSeconds(),
  };
}

router.get('/install', installRateLimit, (req, res) => {
  // Every refusal also clears any earlier install session so none survives a
  // failed gate.
  if (!config.isDiscordInstallConfigured) {
    clearDiscordInstallSessionCookie(res);
    return renderNotConfiguredPage(res, 'discord-install-entry', config.discordInstallNotConfiguredReason);
  }
  // Refuse before Discord installs the bot: without the encryption key, the
  // chained qURL authorization cannot persist the new guild credential.
  // renderNotConfiguredPage owns the single sanitized (info-level) log line;
  // production boot already fails loud on a missing key when OAuth is
  // configured (boot-requirements.js), so this is a non-prod safety net.
  if (!process.env.KEY_ENCRYPTION_KEY) {
    clearDiscordInstallSessionCookie(res);
    return renderNotConfiguredPage(res, 'discord-install-entry', 'KEY_ENCRYPTION_KEY unset');
  }

  const cookieState = mintInstallCookie();
  setDiscordInstallSessionCookie(res, cookieState);
  const state = config.DISCORD_INSTALL_HASHED_STATE
    ? installStateForCookie(cookieState)
    : cookieState;
  const authorizeUrl = new URL('https://discord.com/oauth2/authorize');
  authorizeUrl.searchParams.set('client_id', config.DISCORD_CLIENT_ID);
  authorizeUrl.searchParams.set('permissions', DISCORD_BOT_PERMISSIONS);
  // Pin the server-install context. Without this, enabling user installs in
  // Discord later could produce a callback with no authoritative guild.
  authorizeUrl.searchParams.set('integration_type', '0');
  // `identify` is load-bearing: the callback uses the resulting user token
  // for GET /users/@me so it can bind setup to the installing Discord admin.
  authorizeUrl.searchParams.set('scope', DISCORD_INSTALL_SCOPES);
  authorizeUrl.searchParams.set('response_type', 'code');
  authorizeUrl.searchParams.set('redirect_uri', discordRedirectUri());
  authorizeUrl.searchParams.set('state', state);
  return res.redirect(302, authorizeUrl.toString());
});

router.get('/callback', rateLimit, async (req, res) => {
  if (!config.isDiscordInstallConfigured) {
    // Single sanitized log line lives in renderNotConfiguredPage; config
    // centralizes the ordered fail-closed reason for both install routes.
    clearDiscordInstallSessionCookie(res);
    return renderNotConfiguredPage(res, 'discord-install', config.discordInstallNotConfiguredReason);
  }
  const installState = singleStringParam(req.query.state);
  const stateInspection = inspectInstallState(req, installState);
  if (!stateInspection.valid) {
    logger.warn('Discord install callback rejected invalid session state', {
      ip: req.ip,
      hasCookie: stateInspection.hasCookie,
      stateMatched: stateInspection.matches,
    });
    // No cookie at all is the mobile in-app-browser handoff signature: the
    // callback landed in a different browser context than /install.
    return renderError(res, 400, 'Invalid install link', stateInspection.hasCookie
      ? 'This install session is invalid or expired.'
      : 'This install session is invalid or expired. No install session was found in this browser, so finish the install in the same browser you started it in.');
  }

  // State must authenticate the browser before we trust even the error
  // parameters. This deliberately means an expired/malformed decline returns
  // "Invalid install link" instead of reflecting an unauthenticated provider
  // status as "Authorization declined". A decline redeems nothing, so it is
  // reported before the encryption-key gate (no operator alarm on a Cancel).
  // Round-9 item #5: funnel through singleStringParam for symmetry.
  const errorParam = singleStringParam(req.query.error);
  if (errorParam) {
    // Both values are attacker-controlled; cap the log work like the
    // permissions check below.
    logger.warn('Discord install callback received error from Discord', {
      error: errorParam.slice(0, 200),
      errorDescription: singleStringParam(req.query.error_description).slice(0, 200),
      ip: req.ip,
    });
    return renderError(res, 400, 'Authorization declined', 'You declined consent or Discord returned an error.');
  }
  // Fail-fast: same encryption-at-rest guard as /oauth/qurl/start. When
  // Require OAuth2 Code Grant is enabled, Discord has not installed the bot
  // yet at this point — but that Developer Portal setting is external to this
  // service, so we cannot assume it. Without this guard we would burn the
  // Discord code on a token exchange + a /users/@me round-trip + an Auth0
  // round-trip before failing at the qURL callback's persist-time guard.
  if (!process.env.KEY_ENCRYPTION_KEY) {
    // Unlike /install's gates, keep the session cookie: nothing was redeemed,
    // so there is nothing to invalidate. (Fixing the key needs a task restart,
    // which usually outlives Discord's code, so recovery restarts at /install.)
    // An admin may already have completed Discord consent here, so keep an
    // error-level signal beside the shared info-level not-configured line.
    logger.error('Refusing /oauth/discord/callback: KEY_ENCRYPTION_KEY is not set');
    return renderNotConfiguredPage(res, 'discord-install', 'KEY_ENCRYPTION_KEY unset');
  }
  const code = singleStringParam(req.query.code);
  const guildHint = singleStringParam(req.query.guild_id);
  const grantedPermissions = singleStringParam(req.query.permissions);
  if (!code) {
    return renderError(res, 400, 'Missing authorization code', 'Discord did not return an authorization code.');
  }
  // Stage a Set-Cookie deletion on the response immediately before the first
  // external call. Declined/malformed callbacks preserve the session because
  // no Discord code could have been redeemed; once exchange begins, a timeout
  // can leave redemption ambiguous and recovery intentionally restarts at /install.
  clearDiscordInstallSessionCookie(res);
  if (grantedPermissions) {
    const grantedPermissionValue = DISCORD_PERMISSION_VALUE_RE.test(grantedPermissions)
      ? BigInt(grantedPermissions)
      : null;
    const missingRequiredPermission = grantedPermissionValue !== null
      && (grantedPermissionValue & DISCORD_BOT_PERMISSION_VALUE) !== DISCORD_BOT_PERMISSION_VALUE;
    // Diagnostic only: a superset is healthy and must not create warning
    // noise. Warn when a required bit is absent or the callback is malformed;
    // command-side checks still give the admin the actionable channel fix.
    if (grantedPermissionValue === null || missingRequiredPermission) {
      logger.warn('Discord install callback reported different bot permissions', {
        grantedPermissions: grantedPermissionValue === null ? '<malformed>' : grantedPermissions,
        requestedPermissions: DISCORD_BOT_PERMISSIONS,
        ip: req.ip,
      });
    }
  }

  // The shared Auth0 builder requests fresh login + consent on this path and
  // /qurl-admin setup alike. Neither parameter depends on prior guild config, so no
  // DDB read is needed before exchanging the Discord code.

  // 1. Exchange code at Discord for an access_token and authoritative
  //    installed guild. The token itself
  //    isn't long-lived state we keep — we only use it to call /users/@me
  //    once and learn the installing user's Discord ID, which we then
  //    bind into the qURL OAuth state.
  let discordUserId;
  let guildId;
  try {
    const tokenResp = await fetch('https://discord.com/api/oauth2/token', {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({
        client_id: config.DISCORD_CLIENT_ID,
        client_secret: config.DISCORD_CLIENT_SECRET,
        grant_type: 'authorization_code',
        code,
        redirect_uri: discordRedirectUri(),
      }),
      signal: AbortSignal.timeout(DISCORD_TIMEOUT_MS),
    });
    if (!tokenResp.ok) {
      // Drain for connection reuse, but never log the upstream body: an OAuth
      // provider or intermediary can reflect the authorization code or other
      // credential material into an error response.
      await tokenResp.text().catch(() => undefined);
      logger.error('Discord token exchange failed', { status: tokenResp.status });
      return renderError(res, 502, 'Authorization failed', 'Could not complete the Discord install.');
    }
    const tokenJson = await tokenResp.json();
    const accessToken = tokenJson.access_token;
    if (!accessToken) {
      logger.error('Discord token response missing access_token');
      return renderError(res, 502, 'Authorization failed', 'Discord returned an unexpected response.');
    }
    // TODO(upstream-contract): Discord's token response `guild` object is
    // currently the authoritative install result. Revalidate this contract
    // when Discord publishes a versioned replacement for OAuth2 bot installs.
    guildId = tokenJson?.guild?.id;
    if (!config.isDiscordSnowflake(guildId)) {
      logger.error('Discord token response missing or malformed installed guild', {
        responseKeys: tokenJson ? Object.keys(tokenJson) : null,
      });
      return renderError(res, 502, 'Authorization failed', 'Discord returned an unexpected response.');
    }
    // Discord documents callback guild_id as a hint only. Bind qURL setup
    // to the guild returned by the code exchange and reject any tampered hint
    // before calling /users/@me or starting the Auth0 leg.
    if (guildHint && guildId !== guildHint) {
      logger.warn('Discord install callback guild hint did not match token response', { ip: req.ip });
      return renderError(res, 400, 'Server mismatch', 'The selected server did not match Discord\'s authorization response.');
    }
    // 2. /users/@me — minimal-scope identity probe. The install request's
    //    explicit `identify` scope authorizes this call and gives us the
    //    admin's Discord user ID so the qURL OAuth
    //    state can bind to it (matches the existing /qurl-admin setup state).
    const userResp = await fetch('https://discord.com/api/users/@me', {
      headers: { 'Authorization': `Bearer ${accessToken}` },
      signal: AbortSignal.timeout(DISCORD_TIMEOUT_MS),
    });
    if (!userResp.ok) {
      logger.error('Discord /users/@me failed', { status: userResp.status });
      return renderError(res, 502, 'Authorization failed', 'Could not identify the installing user.');
    }
    const user = await userResp.json();
    discordUserId = user?.id;
    if (typeof discordUserId !== 'string' || !discordUserId) {
      // Log the response shape (key set) but NOT the values — Discord's
      // /users/@me payload can include username, global_name, avatar
      // hash, locale, and (with email scope) email. None of those are
      // safe to retain in operational logs without an explicit infosec
      // sign-off; key names alone tell us why the contract drifted.
      logger.error('Discord /users/@me returned no user id', {
        responseKeys: user ? Object.keys(user) : null,
      });
      return renderError(res, 502, 'Authorization failed', 'Discord returned an unexpected response.');
    }
  } catch (err) {
    logger.error('Discord OAuth handshake threw', { error: err?.message });
    return renderError(res, 502, 'Authorization failed', 'A network error occurred during the Discord handshake.');
  }

  // 3. Now we have (guildId, discordUserId) — the same shape as the
  //    /qurl-admin setup slash-command state. Mint a qURL OAuth state and
  //    redirect to Auth0; the existing /oauth/qurl/callback will finish
  //    the flow (mint qurl-service API key, persist, DM admin).
  const qurlState = signQurlOAuthRedirectState(signQurlOAuthState(guildId, discordUserId));
  const qurlStateVerified = verifyQurlOAuthState(qurlState);
  if (!qurlStateVerified.ok) {
    logger.error('Generated qURL setup state failed verification', { reason: qurlStateVerified.reason });
    return renderError(res, 500, 'Could not start qURL setup', 'Please start again from Add to Discord.');
  }
  const { codeVerifier, codeChallenge } = createPkcePair();
  // Same double-submit CSRF cookie /oauth/qurl/start sets — Stage-2
  // chain shares the cookie with the qurl-oauth callback. Together with
  // the host-prefixed install-session cookie checked above, both OAuth legs
  // remain bound to the browser that began the first-party install flow.
  // Both setup cookies also use host prefixes to reject sibling-domain cookies.
  setQurlOAuthCookie(res, req, qurlState);
  setQurlOAuthPkceCookie(res, req, codeVerifier);
  const authorizeUrl = buildAuth0AuthorizeUrl({ state: qurlState, codeChallenge, nonce: qurlStateVerified.payload.nonce });
  logger.info('Discord install complete; chaining to Auth0', { guildId, discordUserId });
  return res.redirect(302, authorizeUrl.toString());
});

module.exports = router;
