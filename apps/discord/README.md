# qURL Discord Bot

Share files and locations in Discord as **one-time, expiring qURL™ links** —
delivered privately to each recipient's DMs, never posted in the channel, and
revocable at any time.

## Features

- **One-time links** — each recipient gets their own link that works exactly
  once.
- **Private delivery** — links arrive as a DM, never in the channel.
- **Expiry & self-destruct** — links expire (default 24 hours) and can start a
  countdown after the first open.
- **Personal message** — attach a note shown to each recipient.
- **Revoke anytime** — kill every link from a previous share with one command.
- **Per-server setup** — each server connects its own qURL account; keys are
  encrypted at rest.

## Commands

| Command | Description |
|---------|-------------|
| `/qurl send` | Share a file as one-time qURL links, DM'd to the recipients you pick |
| `/qurl map` | Share a Google Maps location as one-time qURL links *(where enabled)* |
| `/qurl revoke` | Revoke every link from a previous send |
| `/qurl help` | Show the command reference |
| `/qurl setup` | *(admin)* Connect this server to qURL |
| `/qurl status` | *(admin)* Verify the stored key and show its prefix and scopes |

### `/qurl send` options

| Option | Required | Description |
|--------|----------|-------------|
| `attachment` | Yes | The file to share |
| `recipients` | No | Paste `@mentions`. Leave blank to pick from a menu. |
| `expires-in` | No | How long the links stay valid (default: 24 hours) |
| `self-destruct` | No | Countdown after the first open (default: no timer) |
| `personal-message` | No | A note included in each recipient's DM |

When `MAP_COMMAND_ENABLED=true`, `/qurl map` shares a location instead of a
file: it takes a required `location` (a Google Maps URL, or a place/address to
search) in place of `attachment`, the
same `recipients` / `expires-in` / `self-destruct` / `personal-message` options,
and an optional `location-name` to override the label recipients see.

## Getting started

### 1. Add the bot to your server

Use the **Add to Discord** link on layerv.ai. It opens the bot's
`/oauth/discord/install` endpoint, where the deployment builds the matching
Discord authorization URL and chains the install into qURL sign-in. The
Discord OAuth request includes `identify` because the callback uses
`/users/@me` to bind setup to the installing admin. The Discord application
must register the deployment's exact `/oauth/discord/callback` URL and enable
**Require OAuth2 Code Grant** so Discord waits for the callback exchange before
finishing the bot installation. The callback always binds the server from the
authoritative guild in Discord's token response. Grant only **View Channels**,
**Send Messages**, **Embed Links**, and **Use Application Commands**
(permission bitfield `2147503104`).

After seeding or rotating `DISCORD_CLIENT_SECRET`, restart the HTTP service;
ECS injects the SSM value and the bot derives install readiness only at process
start.

**Require OAuth2 Code Grant** applies to the entire Discord application. Deploy
the callback endpoint and register its exact URL before enabling the setting;
legacy static invite links do not complete installation after it is enabled.

> On the multi-tenant public bot, slash commands can take up to an hour to
> appear the first time the bot joins a server, while Discord propagates the
> global command registration. Single-server deployments register per-guild,
> so commands appear right away.

### 2. Connect qURL (admin)

The Add to Discord flow prompts the installing admin to sign in to qURL and
connects the server automatically. For a bot that is already installed, a
server admin can run `/qurl setup` to complete or replace a connection for the
same qURL owner. A different owner is refused. The
key is stored **encrypted at rest** and scoped to the server. Run `/qurl status`
to confirm the connection.

Every Add to Discord and `/qurl setup` asks for a fresh qURL sign-in, even if
the browser is already signed in, so a guild is never silently bound to
whichever qURL account that browser session belongs to. See
[setup ownership and recovery](docs/setup-ownership.md) for legacy keys and
operator-assisted recovery.

### 3. Share

```
/qurl send attachment:<file> recipients:@alice @bob
```

Each recipient receives a DM with a one-time link. Use `/qurl revoke` to
invalidate the links from any previous send.

> Recipients must allow direct messages from server members to receive their
> link.

## Child revocation rollout

This release uses `@layervai/qurl` 4.3.1. Native detect completes the NHP
cookie proof instead of treating its first challenge as platform busy. It uses CRIDs
and binds the signed link to the expected CRID. The image omits the optional
native state store; the bot does not use producer state.

For feature activation, deploy and validate the connector revoke endpoint
before enabling consumer revocation. A preparation deployment may replace the
legacy caller while the connector endpoint remains off. Keep existing grants
and callbacks, drain every old replica, and reconcile historical sends before
changing owners or enabling the endpoint. This preparation does not qualify
production revocation. Until that endpoint is enabled, ordinary children use the SDK
fallback. Watermarked children cannot be confirmed through that fallback;
the send stays available for retry. Legacy send rows with no usable `qurl_id`
also remain unconfirmed after endpoint activation; deleting their shared parent
is not a safe recovery. A repeated connector 429 fails closed
after one bounded retry, without an SDK fallback. Revoke buttons and selects
share a process-local guard for each sender and send. The guard remains active
after the 13-minute result wait while revocation continues. Store checks still
enforce ownership and prevent new recipients across processes.

Guild setup verifies the key owner through `/v1/me` and saves `qurl_owner_id`
with the encrypted key in the same update. The subscription registry also
publishes the verified fallback owner in `__default_owner__`; it refuses to
change that owner automatically. Default discovery is strict: malformed upstream
rows or a marker conflict keep default delivery closed while BYOK stays
available. Persistent discovery or marker failures emit
`qurl_webhook_default_discovery_fail` once per outage at the third failed scan. Deploy this binding producer and reconcile
existing configured guilds before enabling connector guild-owner enforcement.
During a default-owner cutover, drain old replicas before updating the marker.
Historical attribution without a verified owner stays retained but must not
identify recipients. The coordinated rollout is tracked in infrastructure
issue #1555 and the #1664 rollout ledger.

When the connector keeps the previous owner's shared-tunnel children, preserve
its existing Discord webhook before changing the bot default key. After the
updated callers deploy and old callers drain, store one operator-managed
`__connector_webhook__` row in `guild_configs`: `webhook_owner_id`, `webhook_id`,
and `webhook_secret` encrypted with the existing application key. Do not store
`qurl_api_key` or `qurl_owner_id` in this row. Verify the exact owner, webhook ID,
canonical callback URL, and current secret first. This metadata keeps the
receiver's connector-owner entry while the new default owner is discovered.
Guild setup for an alias of the connector owner reuses this subscription with
read-only discovery; it cannot rotate its secret. Missing or conflicting
bindings fail closed. Drain old-owner send writers and reconcile active sends
before the default-key cutover; preserve the connector key and shared parent.


Before deployment, configure alarms for `Connector mint_link returned a link
without a valid qurl_id`, `Connector mint_link over-minted`, `Connector mint_link
returned more partial links than requested`, `Minted link revoke incomplete`,
and `Revoke select acknowledgement failed`. Update any filters or saved queries
that use `Failed to revoke QURL`, `missing resource identity`, or the partial-mint
`resource_id` field: these become `Failed to revoke qURL`, `missing resource or
token identity`, and `resource_ref`. The load-test warning now says
`carried no usable resource identifier`.

Upload, mint, create, and revoke logs use `resource_ref` instead of raw
`resource_id`; create logs also use `crid_ref` instead of raw `crid`.
To find a known resource in logs, compute its reference from the repository root:

```sh
node -e 'console.log(require("./apps/discord/src/utils/resource-id").resourceIdLogRef(process.argv[1]))' RESOURCE_ID
```

The reference is `sha256:` plus the first 12 lowercase hex digits of the
SHA-256 hash of the exact UTF-8 identifier. It is a log lookup hint; confirm
the resource in the owner-scoped store before taking action. Update saved
queries that used the old raw ID fields.

Each mint request allows 65 seconds for the connector’s 55-second deadline
and response transport. Only the connector’s `request_admission_rejected` or
`tenant_admission_rejected` 429
with `success: false` and an empty `links` array is retried, up to five times,
with bounded backoff and a 100-second total mint budget. Other errors and
partial results are never retried. A failing mint and its cleanup can take
up to 290 seconds before the error is reported; earlier batches add time.
Cleanup can continue after that reply; under degraded service a 30-child
resource can take about 17 minutes. Check completion logs before manual cleanup.
Load-test upload records rejected by SDK 2.x stay in the cleanup ledger;
remove them only after cleanup or link expiry is confirmed.

## Configuration

The bot is a Node.js service (**Node ≥ 22**) backed by DynamoDB. Copy
`.env.example` to `.env` and fill it in — every variable is documented inline.
The variables below are the ones most deployments need; see `.env.example` for
the complete reference, including advanced operational and per-deployment knobs.

In the **Required** column: **Yes**/**No** means always/never required; **Production**
means required when `NODE_ENV=production`; a feature label (e.g. `/qurl map`, OAuth
setup) means required to use that feature.

| Variable | Required | Description |
|----------|----------|-------------|
| `DISCORD_TOKEN` | Yes | Discord bot token |
| `DISCORD_CLIENT_ID` | Customer install | Numeric Discord application ID for the one-click Add to Discord flow; `PLACEHOLDER` or a malformed value disables that flow |
| `DISCORD_CLIENT_SECRET` | Customer install | Discord OAuth2 client secret for the one-click Add to Discord flow |
| `DISCORD_INSTALL_HASHED_STATE` | Rollout | `false` by default. Enable after every callback replica supports hashed state. Invalid values disable customer install. See the install-state rollout below. |
| `QURL_API_KEY` | `/qurl detect`; Production when `QURL_WEBHOOK_SECRET` is set | Requires `qurl:read` and `qurl:write` for detect; also the fallback for send operations without a server key from `/qurl setup`. |
| `QURL_ENDPOINT` | No | qURL API base URL (defaults to production; localhost in dev) |
| `QURL_WEBHOOK_SECRET` | Default webhook | Shared HMAC secret written by the registrar Lambda; required in every process that links guild webhooks when a default subscription exists. |
| `QURL_WEBHOOK_PURE_BYOK` | No | Set to `true` only when the deployment intentionally has no default webhook subscription. |
| `CONNECTOR_URL` | No | qURL connector URL for file upload + serving |
| `BASE_URL` | OAuth setup | Public `https://` origin of the bot; required to complete OAuth setup (defaults to `http://localhost:3000`). Local customer-install testing must use `localhost` or HTTPS because its `__Host-` session cookie is always `Secure`. |
| `AUTH0_EMAIL_CONNECTION` | No | Auth0 connection pinned on setup/install authorize redirects (e.g. `email`). Unset or `PLACEHOLDER` sends no pin; a malformed value blocks every `/qurl setup` entry path until corrected. |
| `RATE_LIMIT_INSTALL_MAX_REQUESTS` | No | Per-IP ceiling for the public `/oauth/discord/install` page per rate-limit window (default 120). Completed installs are still bounded by `RATE_LIMIT_MAX_REQUESTS` (two callback slots per install). Both limits are per bot task, not global. |
| `KEY_ENCRYPTION_KEY` | Production and guild setup | 32 random bytes, base64 — encrypts stored keys at rest |
| `METRICS_TOKEN` | Production | Bearer token guarding the `/metrics` endpoint |
| `MAP_COMMAND_ENABLED` | No | Set to `true` to enable `/qurl map` (default off) |
| `DETECT_COMMAND_ENABLED` | No | Set to `true` to enable `/qurl detect` (default off) |
| `QURL_DEPLOYMENT` | Native `/qurl detect` | Environment-specific public SDK trust: JSON or an absolute JSON file path, with `issuers` and `cells` |
| `DETECT_TUNNEL_SLUG` | `/qurl detect` | qURL tunnel resource slug used to mint short-lived `/api/detect/discord/<guild_id>` qURLs |
| `DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS` | No | Comma-separated extra non-prod `QURL_ENDPOINT` hosts for `/qurl detect` (extends the built-in set below) |
| `DETECT_EXTRA_NON_PROD_HOST_SUFFIXES` | No | Comma-separated extra `qurl_site` suffixes granted for the hosts above; each entry must start with `.` |
| `GOOGLE_MAPS_API_KEY` | `/qurl map` | Google Maps key for location autocomplete (needed when map is enabled) |
| `GUILD_ID` | No | Scope commands to a single server; unset runs the multi-tenant public bot |
| `PORT` | No | HTTP listen port (default 3000) |

Discord uses `@layervai/qurl/node` to open current `qv2t1` links. Set
`QURL_ENDPOINT` and `QURL_DEPLOYMENT` for the same environment. The deployment
settings contain trusted issuer public keys (`kid`, `spki_der_b64`) and cell
endpoints (`host`, `port`, `server_public_key_b64`). No trust root is embedded
in the bot image. The SDK verifies the link and opens native UDP access, then
Discord sends the image to the authenticated detect endpoint. Each request
closes its opener on success or failure. Detect requires a signed native link.
The bot mints `target_path=/api/detect/discord/<guild_id>` from the authenticated
Discord interaction. The image request carries no API key or guild header.
The detect service uses one exact guild-scoped attribution read. The private
binding route remains separate and does not accept these guild-scoped rows.

Run `npm run test:detect:live` with the deployment environment above and
`DETECT_SMOKE_GUILD_ID` set to a test server ID. The check mints, opens, and
POSTs an unmarked PNG through the real tunnel, and requires a no-match result.
To check known attribution, add `DETECT_SMOKE_QURL_ID` and run
`npm run test:detect:live -- /absolute/path/to/watermarked.png`.

When enabling `/qurl detect`, the minted `qurl_site` must be host-only. The
detect target is constructed from that value, so both have the same hostname
after URL case normalization. Validation retains that equality as a fail-closed
invariant if the target source changes later. The hostname must also sit under a
supported qURL tunnel suffix. A qURL site may use an `r_<11 chars>` Traefik
routing label, but that label carries no resource identity and is not compared
with the resource's opaque public-key ID.

The authenticated mint is the authority for that hostname, so any hostname
with only non-empty labels that it returns beneath an allowlisted suffix is
accepted after the URL and SSRF guards, including hostnames with multiple
routing labels. The suffix allowlist constrains the target to a trusted qURL
tunnel namespace; it is not a tenant identity signal. The authenticated native
target must match the exact expected URL before image bytes leave the bot.
The mint response also must echo the selected resource ID and guild path.
Both the qURL expiry and access-session duration are set to five minutes;
expiring a qURL does not shorten an already-open session.

Production `QURL_ENDPOINT` accepts only `*.qurl.site`; sandbox/staging
tunnel suffixes are accepted as a non-prod set only for explicit non-prod qURL API hosts
(`localhost`, `127.0.0.1`, `[::1]`, `api.test.local`,
`api.staging.layerv.ai`); the endpoint host does not bind to one specific
non-prod suffix. Unknown endpoint hosts, including unlisted `.local` hosts, fail
closed to production tunnel suffixes. If tunnel infra adds a suffix or a
path-based `qurl_site`, update the detect host-pin/path contract and tests before
flipping `DETECT_COMMAND_ENABLED=true`.
The built-in non-prod set above can be extended via
`DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS` and `DETECT_EXTRA_NON_PROD_HOST_SUFFIXES`
(comma-separated, trimmed, lowercased; suffixes must start with `.`) — e.g.
`DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS=api.sandbox.example` paired with
`DETECT_EXTRA_NON_PROD_HOST_SUFFIXES=.tunnel.sandbox.example` — so a private
deploy can grant its own non-prod tunnel suffix without a code change to this
public repo. A malformed suffix (missing the leading `.`) fails the bot at boot.
The bot lists the detect resource by slug only and filters active resources
client-side because the live API rejects combining `slug` and `status`; the SDK
auto-paginator walks historical revoked rows for this single dark-launch slug.
If a tunnel rotation creates more than one active resource for the slug, detect
fails closed instead of guessing which tunnel should receive the image POST.
Persistent hard failures arm a short process-wide retry backoff for
the single dark-launch slug so a broken tunnel does not re-walk the full slug
history on every detect attempt. Before broad enablement, keep the detect slug's
revoked-resource history trimmed or add upstream server-side active filtering;
cold-cache and backoff-recovery scans grow with accumulated historical rows.

Generate `KEY_ENCRYPTION_KEY` with:

```bash
node -e "console.log(require('crypto').randomBytes(32).toString('base64'))"
```

In production the process refuses to boot without `KEY_ENCRYPTION_KEY` and
`METRICS_TOKEN`. Guild setup also requires `KEY_ENCRYPTION_KEY` in local development.
Without it, the bot refuses to store a guild API key.

The bot's Discord application must have the **Server Members Intent** privileged
gateway intent enabled (Developer Portal → Bot → Privileged Gateway Intents).
It is required to resolve recipients for `/qurl send` and `/qurl map`, and the
bot fails to start without it.

## Development

```bash
npm ci
npm run dev   # node --watch
npm test      # jest
npm run lint  # eslint, zero warnings
```

Slash commands register automatically when the bot starts.

The default `npm test` run mocks the AWS SDK and needs no external services.
The real SDK flow contract is opt-in. With DynamoDB Local running:

```bash
NODE_OPTIONS=--experimental-vm-modules DDB_TEST_ENDPOINT=http://127.0.0.1:8000 \
  npm test -- --runInBand --coverage=false flow-state-ddb-local.test.js
```

The contract test needs Node VM modules as well as the loopback endpoint.
A normal test run with only the development endpoint exported skips it.


This uses synthetic credentials and a unique temporary table, then deletes it.
The contract test rejects non-loopback endpoints. The VM flag lets Jest load the real SDK modules.
Running the bot locally (`npm run dev`) needs a DynamoDB endpoint — `docker-compose.yml` spins
up a local DynamoDB and `scripts/provision-ddb-local.js` creates the tables.
See `.env.example` for the local-development environment setup.

## Architecture

- **Multi-tenant by default** — the bot serves every server it's invited to.
  Each server connects its own qURL account via `/qurl setup`; keys are
  envelope-encrypted (AES-256-GCM) at rest in DynamoDB.
- **qURL API client** — creates one-time links and revokes them, with an
  SSRF guard on target URLs.
- **Connector** — uploads and serves shared files through the qURL connector
  behind an SSRF-guarded fetch.
- **HTTP surface** — `/health` for load-balancer probes, `/metrics` (bearer
  authenticated), `/oauth/discord/install` plus its callback for customer
  installs, and the qURL OAuth start/callback routes used by `/qurl setup`.

## Troubleshooting

**"qURL is not configured"** — an admin needs to run `/qurl setup` on this
server. Check the current state with `/qurl status`.

**Recipients didn't get a DM** — each recipient must allow direct messages from
server members. The link is delivered privately, never in the channel.

**Slash commands don't appear** — after a first invite, global commands can take
up to an hour to propagate (single-server installs appear right away). If they
still don't show, confirm the bot was invited with the **Use Application
Commands** permission.

**Add Recipients failed after a storage timeout** — a final guarded transaction
can commit while its response is lost. The bot sends no DMs and tries to revoke
the qURLs just minted for the new recipients. Successful cleanup can leave
`qurl_sends` rows pointing at revoked children; treat these as failed-delivery
residue during status/revoke triage. If cleanup fails or exceeds its wait
budget, revocation is unconfirmed. Check the grants before manual row cleanup.

## License

[MIT](../../LICENSE) — Copyright (c) 2025-present LayerV, Inc.

Setup and install cookies use `__Host-` names with `Secure`, `HttpOnly`,
`SameSite=Lax`, and `Path=/`. Use HTTPS (or browser-supported localhost) for
local setup tests. Cookies from deployments that used older cookie names do
not qualify; those admins must start again. The hashed-state rollout below
preserves the current cookie format and active install callbacks.

### Install-state rollout

The callback accepts a SHA-256 hash of the browser's private session cookie as
OAuth state, with cookie syntax, expiry, and constant-time comparison enforced.
This follows [RFC 6749 section 10.12](https://www.rfc-editor.org/rfc/rfc6749#section-10.12).

1. Deploy hash-capable callbacks to every replica with
   `DISCORD_INSTALL_HASHED_STATE=false`. Older callback replicas can finish their
   work while newly issued install URLs still use the legacy format.
2. Confirm every callback replica runs the new code. Set
   `DISCORD_INSTALL_HASHED_STATE=true` through normal deployment. New install URLs
   carry only the hash. Existing legacy callbacks remain valid until their
   original 30-minute expiry, so active installs can still finish.
3. Test the browser flow across replicas and reject a copied URL without its
   original cookie. Never log the cookie. During rollback, retain hash-capable
   callbacks until 30 minutes after the last hashed install was minted. Setting
   the switch back to false is safe on the current code. Older binaries cannot
   verify hashed states, so do not deploy them until that window drains.

The source change alone does not complete this rollout. Keep the related item
in #1456 open until fleet adoption and the real browser install pass.

### Sandbox mint-failure audit canary

`MINT_FAILURE_CANARY_ENABLED=true` enables a synthetic audit sample at process
startup and once an hour, only when `QURL_ENDPOINT` has the sandbox host
`api.layerv.xyz`. The flag defaults off. The canary uses the same failure audit
function as `/qurl send`, with `synthetic=true` and
`send_id=TEST-mint-failure-canary`. It sends no Discord message and creates no
qURL, resource, token or other authority. Shutdown stops its timer.

Deploy the capable bot image and the infra filters that exclude synthetic
samples from customer metrics before enabling the Sandbox flag. Companion
infra PR #1813 adds separate per-role CloudWatch metrics and labeled
missing-sample alarms. Keep the flag off until those filters are live. The alarms
check three consecutive hourly windows. This checks the audit path, not whether
a customer can send a file. Production must keep the flag off.

### Guild scope in the revoke menu

In multi-tenant mode, `/qurl revoke` lists only sends recorded for the invoking guild. Legacy rows without `guild_id` stay hidden; the bot does not infer their guild from the sender. Both send-recording methods write the provided guild on each recipient row. Before live adoption, verify that retained rows have the scope needed for the menu or complete their approved retirement path. The sender-index search remains bounded to ten pages of 100 rows; heavy history in other guilds can exhaust that window. This change does not claim complete cross-guild history coverage or backfill legacy records.
