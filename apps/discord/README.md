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
| `/qurl-admin setup` | *(admin)* Connect this server to qURL |
| `/qurl-admin status` | *(admin)* Verify the stored key and show its prefix and scopes |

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

## Proxy hop contract

`TRUST_PROXY` is a whole, non-negative hop count. Invalid values such as `true`,
`1oops`, or a fractional count stop HTTP startup. Use `0` for a direct connection.
The default is `0` outside production and `1` in production.

The managed deployment pins `TRUST_PROXY=1`: clients reach one ALB, that ALB
appends their address to `X-Forwarded-For`, and the task security group accepts
port 3000 only from that ALB. The app uses the nearest forwarded address;
client-supplied addresses farther left do not change the OAuth rate-limit key.
The HTTP server refuses startup if middleware changed the configured hop count.
Gateway-only processes do not start HTTP, so an unused invalid HTTP setting
does not stop their gateway connection.

For a self-hosted proxy chain, set the count to the number of trusted hops.
Every route to the app must have that same trusted path; block shorter direct
paths and make the last trusted proxy append or replace the client address.
Do not use a boolean to trust every address. Check the
[Express proxy guidance](https://expressjs.com/en/guide/behind-proxies/) before
changing the ingress path or hop count.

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
server admin can run `/qurl-admin setup` to complete or replace a connection for the same qURL owner. A different owner is refused. The
key is stored **encrypted at rest** and scoped to the server. Run `/qurl-admin status`
to confirm the connection.

Every Add to Discord and `/qurl-admin setup` asks for a fresh qURL sign-in, even if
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
until the work settles, including after the 13-minute result wait if needed.
The revoke work deadline is 12 minutes. The same signal stops queued resource
work, connector requests, SDK calls, DynamoDB requests/pages, and recipient DM
edits. Confirmed deletes are finalized before best-effort DM edits. Waiting on
Discord's queue is also bounded by the remaining deadline. Already confirmed
children remain confirmed; all others stay unconfirmed
and the durable intent remains for retry. An abort can race a completed remote
write, so retry reconciles uncertain results instead of claiming success.
Ordinary SDK revokes use one attempt per read/delete: SDK GET Retry-After sleeps
do not accept caller cancellation, so transient failures return for an explicit
retry. The connector retains its one bounded admission retry. Store checks still
enforce ownership and prevent new recipients across processes.

While the connector route is off, each resource re-probes it on every retry.
The SDK then tries up to ten child GETs to find a parent. Watermarked children
all return 404 through this fallback, so a retry can repeat all ten GETs per
resource, across two child batches at once. An ordinary batch can also need up to
ten sequential child DELETEs after its parent is found. Each SDK operation uses one attempt; transient failures require an explicit retry. Do not stop parent lookup after a few 404s: a later ordinary child can still identify the parent.
The 13-minute message bounds the interaction wait; the 12-minute work deadline
stops further destructive work.
Enable the connector route through its normal validation and rollout gates;
measure large-send throughput separately (#1489).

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

Saved queries for `Failed to prepare QURL links` must use
`Failed to prepare qURL links` after this source is deployed. API names,
environment variables, headers, and storage method names keep their exact spelling.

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

## Command registration scope changes

Set `GUILD_ID` to a guild snowflake for single-guild commands, or leave it
unset for global commands. Set `PREVIOUS_COMMAND_SCOPE` only during a reviewed
scope change: `global` for an old global namespace, or the old guild snowflake.
The infra runtime must forward it before startup. It works without a guild cache.

Boot registers the active scope first, then clears the explicitly named inactive
scope. It never clears the active scope or scans every joined guild's command API.
A normal single-guild boot leaves global commands alone. Global commands belong
to the application: deployments with different command modes must use separate
Discord applications. Never clear a namespace still used by another deployment.

Before the first rollout, identify known historical namespaces that need cleanup.
Carry each as the previous scope in turn; arbitrary guild leftovers are no longer
cleared automatically. Keep the setting until that namespace is verified empty,
then clear it. Cleanup failures are logged and a later boot retries the setting.

Verify active and inactive namespaces after old tasks drain. Old tasks can
register old commands again while running. Discord clients may cache prior
registrations; the dispatch-time command filter remains in place.

## Resource log references

Upload, mint, create and revoke logs use `resource_ref`, computed by the existing
`resourceIdLogRef` helper. A returned CRID uses `crid_ref`. Each string reference
is `sha256:` followed by the first 12 hexadecimal digest characters. Missing or
non-string IDs produce a type marker. API requests,
responses and stored IDs are unchanged. Update saved queries that used the raw
`resource_id` or `crid` log fields.

To find logs for an ID you already obtained through an authorized resource lookup,
run this offline prompt from the repo root. It accepts resource IDs and CRIDs.
The ID is not part of shell history, but terminal input is echoed into scrollback:

```sh
cd apps/discord
node -e '
const { createInterface } = require("node:readline");
const { validateResourceId, resourceIdLogRef } = require("./src/utils/resource-id");
const input = createInterface({ input: process.stdin, output: process.stdout });
input.question("Resource ID: ", id => {
  try {
    validateResourceId(id);
    console.log(resourceIdLogRef(id));
  } catch {
    console.error("Invalid resource ID format");
    process.exitCode = 1;
  } finally {
    input.close();
  }
});
'
```

Filter `@message` for the printed reference in Logs Insights. It is a correlation
hint, not a unique ID or an access credential. It is not a lookup key; a known
candidate ID can be hashed and compared, so a reference does not conceal a
guessable ID. Confirm the actual resource through the authorized API before action.

For an orphaned-resource error, start with its logged `qurlId`. With the same
owner's API key, `GET /v1/qurls/{id}` accepts that qURL ID and returns the parent
resource. Compare the logged reference against the returned `resource_id` or
`crid`, then use the existing connector child-revoke path for the logged qURL IDs.
Keep a foreign/unknown child's 404 or a reference mismatch as a stop condition.
Do not delete the parent resource: it may contain other recipients' links.
Verify this lookup on the deployed API before adopting these log-field changes;
the source contract alone is not a served-API check.

## Configuration

[deploy-manifest.json](deploy-manifest.json) is the deployment contract for
runtime environment names, the container port and the health path. The image
bundles it at `/app/deploy-manifest.json`. The managed preflight reads that
file from the selected immutable image and checks the saved Terraform plan
before runtime apply. Both Sandbox and production run production-mode images.

The manifest lists unconditional and production requirements, optional app and
SDK settings, forbidden production hooks, and dependencies of enabled features.
Tests check declarations against actual runtime environment reads and the
installed SDK. New settings must update this file with the code that reads them.
Use direct `process.env.NAME` or literal-key reads and `intEnv`; a new access
style also needs a scanner update. Undeclared Node or SDK settings such as
`NODE_OPTIONS` and `AWS_MAX_ATTEMPTS` also fail the managed preflight; declare
and test them deliberately before adding task bindings.
Boot validators still check actual secret values, OAuth setup, default-webhook/
BYOK rules and role/resume/shipper combinations. A matching name or secret
reference does not prove valid credentials.
The preflight requires an explicit `NODE_ENV=production` task binding even though
the image also defaults to it. Enabled features must have their listed dependencies
before deployment; this is stricter than a feature failing only when called.
Dependency flags enable only on the literal string `true`, matching config.
`DDB_TABLE_PREFIX` is required because DynamoDB is the only supported store.

Enabled detect also fails boot if the bot API key is missing, blank or the seed
sentinel, or if the target tunnel slug is missing/blank. The native detect flow
uses that key and slug; it does not require the retired static access token.

While the gateway is disconnected, a pending inbound handoff connect uses the
watchdog's existing 20-second recovery budget. On expiry, it releases the owned lock, bounds peer-row cleanup
and takes the fatal shutdown path. It never starts a second overlapping connect.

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
| `QURL_API_KEY` | `/qurl detect`; Production when `QURL_WEBHOOK_SECRET` is set | Requires `qurl:read` and `qurl:write` for detect; also the fallback for send operations without a server key from `/qurl-admin setup`. |
| `QURL_ENDPOINT` | No | qURL API base URL (defaults to production; localhost in dev) |
| `QURL_WEBHOOK_SECRET` | Default webhook | Shared HMAC secret written by the registrar Lambda; required in every process that links guild webhooks when a default subscription exists. |
| `QURL_WEBHOOK_PURE_BYOK` | No | Set to `true` only when the deployment intentionally has no default webhook subscription. |
| `QURL_WEBHOOK_SETUP_WAIT_MS` | No | Primary subscription-confirmation wait in milliseconds, 1–5000 (default 3000). A timeout shows a view-counting notice and leaves accepted work running. |
| `CONNECTOR_URL` | No | qURL connector URL for file upload + serving |
| `BASE_URL` | OAuth setup | Public `https://` origin of the bot; required to complete OAuth setup (defaults to `http://localhost:3000`). Local customer-install testing must use `localhost` or HTTPS because its `__Host-` session cookie is always `Secure`. |
| `AUTH0_EMAIL_CONNECTION` | No | Auth0 connection pinned on setup/install authorize redirects (e.g. `email`). Unset or `PLACEHOLDER` sends no pin; a malformed value blocks every `/qurl-admin setup` entry path until corrected. |
| `RATE_LIMIT_INSTALL_MAX_REQUESTS` | No | Per-IP ceiling for the public `/oauth/discord/install` page per rate-limit window (default 120). Completed installs are still bounded by `RATE_LIMIT_MAX_REQUESTS` (two callback slots per install). Both limits are per bot task, not global. |
| `KEY_ENCRYPTION_KEY` | Setup, sends, webhooks and flows | 32 random bytes, base64 — encrypts stored keys at rest |
| `METRICS_TOKEN` | Production | Bearer token guarding the `/metrics` endpoint |
| `MAP_COMMAND_ENABLED` | No | Set to `true` to enable `/qurl map` (default off) |
| `DETECT_COMMAND_ENABLED` | No | Set to `true` to enable `/qurl detect` (default off) |
| `QURL_DEPLOYMENT` | Native `/qurl detect` | Environment-specific public SDK trust: JSON or an absolute JSON file path, with `issuers` and `cells` |
| `DETECT_TUNNEL_SLUG` | `/qurl detect` | qURL tunnel resource slug used to mint short-lived `/api/detect/discord/<guild_id>` qURLs |
| `DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS` | No | Comma-separated extra non-prod `QURL_ENDPOINT` hosts for `/qurl detect` (extends the built-in set below) |
| `DETECT_EXTRA_NON_PROD_HOST_SUFFIXES` | No | Comma-separated extra `qurl_site` suffixes granted for the hosts above; each entry must start with `.` |
| `GOOGLE_MAPS_API_KEY` | `/qurl map` | Google Maps key for location autocomplete (needed when map is enabled) |
| `GUILD_ID` | No | Scope commands to a single server; unset runs the multi-tenant public bot |
| `PREVIOUS_COMMAND_SCOPE` | No | Inactive namespace to clear during a scope change: `global` or the old guild snowflake; unset by default |
| `PORT` | No | HTTP listen port (default 3000) |

Map autocomplete has a per-user burst budget of ten new Places requests,
refilling one request per second. Cache hits and shared in-flight results spend
no tokens. Prefix and guild changes share that budget. Short queries,
pasted URLs and disabled or unsupported contexts use no tokens. Throttled or
unidentified interactions receive an empty suggestion list before Places I/O.
The process keeps at most 10,000 active user budgets; at capacity, new users
receive empty suggestions until the oldest budget is idle for ten seconds.
This protects each process; it is not a global multi-replica limit or a billing
cap. Move to a shared store if cross-replica abuse requires a global budget.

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

Production `QURL_ENDPOINT` accepts only `*.qurl.site`. Non-prod deployments
must set both the API host allowlist and their tunnel suffixes. Local endpoint
fixtures (`localhost`, `127.0.0.1`, `[::1]`, `api.test.local`) also need explicit
tunnel suffix configuration. Unknown endpoint hosts fail closed to production
suffixes. Apply private deployment config before adopting this source change.
If tunnel routing changes, update the detect host-pin/path tests before enabling
`DETECT_COMMAND_ENABLED`.
Configure the deployment with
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
`METRICS_TOKEN`. Set `KEY_ENCRYPTION_KEY` for local setup, sends, webhooks and flows too. Without
it, a non-OAuth development process may boot, but strict writes fail; live
credentials are never stored as plaintext.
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

Setup and status are registered under `/qurl-admin`, with the Manage Server
permission. `/qurl` keeps send, revoke, help and enabled optional user actions.
Old cached `/qurl setup` and `/qurl status` submissions still reach the same
runtime permission checks; they are absent from the new public command list.

Running the bot locally (`npm run dev`) needs a DynamoDB endpoint — `docker-compose.yml` spins
up a local DynamoDB and `scripts/provision-ddb-local.js` creates the tables.
See `.env.example` for the local-development environment setup.

The provisioner reads `scripts/ddb-local-schema.json`. Infrastructure CI compares
that data file from upstream `main` with mocked Sandbox and production plans:
table names, keys and types, GSIs and projections, and TTL. Schema changes need
a paired infrastructure check. Existing local tables are not migrated; recreate
only your disposable local tables when needed. The provisioner fails with a
repair instruction if an existing table lacks a required GSI. It never drops data.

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

## Architecture

- **Multi-tenant by default** — the bot serves every server it's invited to.
  Each server connects its own qURL account via `/qurl-admin setup`; keys are
  envelope-encrypted (AES-256-GCM) at rest in DynamoDB.
- **qURL API client** — creates one-time links and revokes them, with an
  SSRF guard on target URLs.
- **Connector** — uploads and serves shared files through the qURL connector
  behind an SSRF-guarded fetch.
- **HTTP surface** — `/health` for load-balancer probes, `/metrics` (bearer
  authenticated), `/oauth/discord/install` plus its callback for customer
  installs, and the qURL OAuth start/callback routes used by `/qurl-admin setup`.

The authenticated JSON `/metrics?view=consumer` response includes `eventConsumer` for this
process: `running`, `qurl_bot_event_inflight`, `qurl_bot_event_inflight_limit`,
`qurl_bot_event_polls_total`, `qurl_bot_event_atcap_polls_total`, and
`qurl_bot_event_dispatch_handler_rejections_total`. The in-flight gauge reads the
current handler set, including changes between polls. Counters last for the
process lifetime and reset on restart; an inactive consumer reports `running:
false`. No message, user, or shard IDs are retained for these metrics. Workers
can consume events from multiple gateway shards, so these are worker metrics.
Workers are HTTP-role processes with `ENABLE_EVENT_SHIPPER` enabled; they serve
this same listener. Gateway-only tasks serve a separate health listener.

The consumer-only view omits aggregate store stats and performs no table scan.
The default `/metrics` response retains its legacy totals, which scan tables;
use the consumer-only view for routine pressure scrapes. Unknown or repeated
`view` values return 400 without scans. These are JSON fields, not Prometheus
exposition text.

For a dashboard, scrape each worker as a stable target; a load-balanced URL
mixes replicas and cannot supply valid counter deltas. Chart
`qurl_bot_event_inflight / qurl_bot_event_inflight_limit` for utilization and
`delta(qurl_bot_event_atcap_polls_total) / delta(qurl_bot_event_polls_total)`
for the fraction of poll attempts at capacity. Ignore reset intervals and zero
denominators. Polls include attempts that later fail at SQS. This is a poll
fraction, not elapsed time at capacity: capped polls back off. Chart deltas of
`qurl_bot_event_dispatch_handler_rejections_total` for rejected tracked promises;
synchronous throws and untracked work are not included. These source fields do
not establish a deployed dashboard or observed capacity.

Gateway session persistence runs one background write at a time, with one
replaceable latest-state slot. Old puts and clears cannot finish after newer
writes from this process. Count-only backpressure warnings are limited to one
per minute. Final flush drains accepted work and retries the last local state.
A standby that only hydrated a peer's checkpoint cannot write or delete it.
An abrupt process or backend failure can still require a fresh IDENTIFY.

A gateway-only standby uses leader-tick progress for `/health`. Readiness fails
if the loop does not enter a tick for more than 15 seconds, including a stuck
database or handoff operation. Slow calls count too: the default two-second
tick interval leaves about 13 seconds for each tick. The deadline uses a
monotonic clock. Confirm the threshold with managed health checks in Sandbox.

## Troubleshooting

**"qURL is not configured"** — an admin needs to run `/qurl-admin setup` on this
server. Check the current state with `/qurl-admin status`.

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

## Guild-scoped revoke history migration (#83)

The send writer now adds `guild_sender_id = JSON.stringify([guildId, senderDiscordId])`
using the shared `utils/guild-sender-key` encoder. New sends with no recorded
guild use `[null, senderId]`, the same explicit legacy bucket as the backfill.
This is an additive preparation step. The current
revoke reader still uses the existing sender index, so old records remain visible.

The infrastructure change must add `guild_sender_id-created_at-index` with the
same metadata projection as `sender_discord_id-created_at-index`. Deploy the
writer to every send path, including Add Recipients, before the backfill's final
verification. DynamoDB indexes rows that already carry the tuple automatically;
the offline backfill only needs rows that predate writer adoption and lack it.
A paginated offline backfill must derive the tuple from each row's
stored `guild_id` and `sender_discord_id`, and condition its update on both source
fields still matching. It must neither overwrite a different existing tuple nor
infer a guild for an unscoped historical row. Missing, NULL or empty guilds
use the separate `[null, senderId]` tuple without changing their stored guild. Check remaining unindexed and
ambiguous rows before switching the reader. Preserve a deliberate recovery path
for any legacy revocable records; do not use a bounded cross-guild scan as the
normal guild-scoped query. Index creation, backfill, reader cutover and a two-guild
Sandbox revoke journey are still required before closing #83.

Run the offline audit from `apps/discord` with the approved environment's AWS
profile and explicit region/table. It defaults to dry-run:

```sh
AWS_PROFILE=layerv-integrations AWS_REGION=us-east-2 node scripts/backfill-guild-sender-index.js qurl-bot-discord-sandbox-qurl-sends
```

Only add `--apply` in the authorized migration window. The scan reads at most 100
rows per page and projects identity/index fields, never links. It uses constant
page memory but scans the whole table, so budget the offline read/write cost.
Each update is conditional on the row, guild, sender and creation time still
matching, with no existing tuple. Interrupted runs can be repeated. A concurrent
writer, invalid identity/timestamp or conflicting tuple is counted and left
unchanged; these unresolved counts cause exit 2. The `unscoped` count reports
legacy rows; these can be indexed in the explicit legacy bucket. Other failures stop the
run with exit 1. A dry-run can exit 0 with `candidates > 0`: it does not establish
migration completion. After all writers are adopted, rerun the audit until
`candidates`, `invalid`, `conflicting` and `raced` are zero. Verify both the
current-guild and explicit legacy recovery queries before the reader cutover. An indexed-row count
does not verify that the GSI is ACTIVE, IAM is refreshed, or index reads work.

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
startup and once an hour, only when the endpoint host is explicitly listed in
`DETECT_EXTRA_NON_PROD_QURL_ENDPOINT_HOSTS`. The production API is always refused.
The flag defaults off. The canary uses the same failure audit
function as `/qurl send`, with `synthetic=true` and
`send_id=TEST-mint-failure-canary`. It sends no Discord message and creates no
qURL, resource, token or other authority. Shutdown stops its timer.

Deploy the capable bot image and the infra filters that exclude synthetic
samples from customer metrics before enabling the Sandbox flag. Companion
infra PR #1813 adds separate per-role CloudWatch metrics and labeled
missing-sample alarms. Keep the flag off until those filters are live. The alarms
check three consecutive hourly windows. This checks the audit path, not whether
a customer can send a file. Production must keep the flag off.

### Recover an id-less legacy send

The original send time and duration do not prove current expiry: an owner can
extend a link. If a legacy row has no child ID, keep it unconfirmed until an
operator independently verifies that every upstream link for that send is
closed. Do not use a recipient resolve/knock as a read-only expiry check.

After that verification, use the bounded one-shot tool below from the repo
root. First confirm the approved AWS account/profile, region and table prefix.
The deployed bot must enforce the durable `revoking_at` guard on Add Recipients
writes. These commands use normal AWS credentials; no bot or qURL API key is
needed.

```sh
export AWS_PROFILE='<approved-profile>'
export AWS_REGION='<region>'
export DDB_TABLE_PREFIX='<env-prefix-ending-in-dash>'
aws sts get-caller-identity
node apps/discord/scripts/finalize-legacy-send.js --send-id '<send-id>' --sender-id '<sender-id>'
```

The default dry run reports aggregate local eligibility only. It does not
verify upstream closure. After reviewing that result and the independent
upstream evidence, repeat the same command with both write flags:

```sh
node apps/discord/scripts/finalize-legacy-send.js --send-id '<send-id>' --sender-id '<sender-id>' --apply --confirm-upstream-closed
```

The tool reads one send partition with strong consistency. Each snapshot is
bounded to 200 pages of 100 evaluated rows; apply takes two snapshots within
one 60-second operation budget. It rejects foreign,
malformed or identified rows, establishes the existing no-more-recipients
barrier, then re-reads the same rows before a conditional finalization. It only
updates the send-config bookkeeping and records
`legacy_close_reason=operator_attested_upstream_closed`. It leaves recipient
rows and upstream resources unchanged. It reads no bearer links or encrypted
config fields and prints no participant identifiers.

A failure can leave the intent barrier set, and a lost write response can mean
the finalization committed. Re-run the dry run against the same target. Do not
remove the barrier blindly; use normal revoke/repair when the rows changed.
A `local_record_already_closed` result describes local bookkeeping, not
upstream proof.

### Send-confirm audit counts

`send_confirm_opened` records a successfully delivered `/qurl file` or `/qurl map`
card. It carries resource type, recipient count, picker state, expiry, and flags
for self-destruct and a personal message. It does not carry message text or
recipient lists. `send_confirm_picked` counts committed valid picker changes.
`send_confirm_cancelled` counts only a successful version-fenced cancellation;
its dwell uses the original `created_at`, because picker activity renews expiry.
Unknown creation time omits dwell. Failed claims and failed delivery do not count
as opened cards; failed or losing cancels do not count as cancellations.

For the observed card-to-delivery funnel, use this Logs Insights query on the
relevant bot log groups:

```text
fields audit.event, audit.send_nonce
| filter ispresent(audit.send_nonce)
| filter audit.event in ["send_confirm_opened", "dispatch_sent"]
| stats count_distinct(audit.send_nonce) as cards by audit.event
```

Compare the two distinct-card counts, not raw dispatch rows: one card can send
to many recipients. The bounded random `send_nonce` links the initial pipeline
to its opened card. Add Recipients and legacy callers without that reference
are excluded. High-cardinality distinct counts can be approximate. A time-window
boundary can include only one side of a card's journey. Missing successful
delivery also includes failures and in-progress cards, so this is an observed
completion funnel, not proof of abandonment. Confirm the query against approved
Sandbox traffic after rollout before using it in a production dashboard.

TTL deletion does not emit `send_confirm_expired`: DynamoDB reaping is delayed
and no stream hook is added here. Exact expiry-event counts are unavailable.
Do not infer an exact expiry count from open-minus-delivered cards.

### Setup and shutdown budgets

Setup confirmation ends when the primary subscription is persisted and usable;
slow best-effort sibling propagation does not delay a successful setup reply.
Accepted work remains tracked through propagation and rollback DELETEs.
Normal shutdown drains it for up to 10 seconds before session sealing and storage
close. Its total hard ceiling is 25 seconds, preserving the prior 10-second
teardown allowance plus five seconds for final cleanup. Configure a container stop grace of at least 30 seconds.
Managed Fargate tasks use that window. Active gateway push handoff keeps its
existing 12-second ceiling. Fatal shutdown keeps its existing 10-second graceful
budget inside its 15-second backstop. Both paths stop new link admissions but
skip the accepted-link drain to preserve session shutdown deadlines. Accepted
work can be interrupted on those paths; this change does not establish complete
shutdown safety for every gateway topology.

## Sandbox application metadata

Use the LayerV-owned sandbox Discord application, not the previous personal
developer-portal app:

- Application ID: `1511450217789128885`
- Public Key: `f951fb4d407da2ac37ebb862f074e311d530b6e95940984695a320a1ac9f00ea`

1. https://discord.com/developers/applications → `qURL (sandbox)`
2. General Information → set the application name to **qURL (sandbox)**, upload
   `assets/discord-app-icon.png`, add the description from
   `discord-metadata.json`, and set the privacy/terms URLs listed there.
3. Bot → set the bot username to `qURL` (`bot.username` in
   `discord-metadata.json`); the application/profile branding remains
   **qURL**. Upload `assets/discord-avatar.png`, and enable **Server Members
   Intent** under Privileged Gateway Intents.
4. Installation → default install settings should request `bot` and
   `applications.commands` with permissions `2147503104` (View Channels, Send
   Messages, Embed Links, Use Slash Commands).
5. Copy the bot token.

This script targets the sandbox app only. A production apply needs a separate
reviewed metadata change.

The repeatable metadata source of truth is `discord-metadata.json`. With a
target bot token in `DISCORD_TOKEN`, operators can apply the bot/app fields
that Discord exposes through API (`description`, `icon`, `cover_image`, tags,
install params, bot username, avatar, and banner). The script refuses to run if
the token belongs to any Discord application other than LayerV sandbox app
`1511450217789128885`.

The bot-user API receives `bot.username` exactly. An exact name match is complete
regardless of the discriminator; case differences are applied as name changes.
Discord keeps bots on their existing username system; this script does not wait
for human-account username migration. See the [Discord developer guidance](https://support-dev.discord.com/hc/en-us/articles/13667755828631-Updating-Apps-to-Support-Unique-Usernames).

```bash
npm run apply-discord-metadata
```

Preview the API payload without making changes:

```bash
npm run apply-discord-metadata -- --dry-run
```

Unless `--skip-images` is set, dry-run verifies that every asset referenced by `discord-metadata.json`
exists, can be read, stays under the local byte cap for its Discord surface,
and matches the local dimension rules.

For a repeat apply with unchanged images, use
`npm run apply-discord-metadata -- --skip-images` (also works with `--dry-run`).
This preserves all four stored images and does not read or upload local image
files. Omit the flag for the first branding apply or after changing an asset.
Discord CDN hashes are not source-file hashes, so the script does not guess
whether local images match. Application text/install metadata is still applied
on every run to restore the configured state; its log says "Applied" rather
than claiming those fields changed.

Run the live apply as an operator step after seeding the LayerV-owned token; do
not wire it as an unconditional CI job until image/app PATCH idempotency lands
in https://github.com/layervai/qurl-integrations/issues/588. Username and
image updates are separate Discord `/users/@me` PATCHes, so respect
`retry_after` and rerun instead of looping if either edit is rate-limited.

After the live metadata apply, restart the bot with the same token/app pair
so automatic command registration updates Discord's slash-command picker.
Keep `DISCORD_CLIENT_ID` aligned with the metadata application
ID; the script verifies the token's app, while command registration and invite
links read the client ID from environment/SSM/infra wiring.

Exit codes:
- `0` — API fields applied, including the configured bot username `qURL`;
  application/profile branding remains **qURL**.
- `1` — invalid arguments, local configuration/assets, or a partial API apply.
  Argument and local-validation failures occur before writes. After writes
  start, warnings identify skipped fields; other fields can already be applied.
  The script prints `retry_after` for rate-limited edits and does not retry them
  automatically. Wait for that delay before rerunning.
- `2` — API writes completed, but the application name still differs from
  `discord-metadata.json`; update the name in Developer Portal.
- `3` — fatal application metadata PATCH failure. The application fields did
  not finish applying; earlier bot fields may already be applied. Inspect the
  Discord response, wait for `retry_after` if
  present, and rerun after fixing the API error.
- `4` — pre-flight verification failed before writes. This includes identity
  mismatches, network errors, timeouts and temporary API refusals. Check the
  error first: fix a token/app mismatch, or wait for `retry_after` when the
  failure is temporary. No fields were written by that run.

Application name and legal URLs are Developer Portal-only. Discord's
Edit Current Application API does not list legal URLs as writable fields, so
verify the privacy and terms links directly in Developer Portal after editing
them.

The live apply uses Discord v10's documented current-user fields
(`username`, `avatar`, `banner`) and current-application fields (`description`,
`icon`, `cover_image`, `tags`, `install_params`); an application PATCH failure
is fatal, while bot image failures are reported as partial applies.

### Mint batches and account limits

File and location sends upload once per preparation, then mint against the returned resource in requests of at most ten links. Ten is a request size, not a share limit. The current service reports `max_tokens_per_qurl: -1` as a deprecated compatibility field: there is no per-resource qURL cap. Re-uploading identical content can return the same resource and does not reset account usage. Other account limits, access rules and resource status still apply. Structured `quota_exceeded` failures direct users to their account usage; they do not promise that another upload will fix the limit.

Add Recipients still resolves the retained file or location through the connector once before minting. It does not re-upload between batches. If a later mint or persistence step fails, known child links are still revoked before delivery. The standalone load test follows the same single-upload pattern and retains old re-upload counters only to read historical report inputs.

### Guild scope in the revoke menu

In multi-tenant mode, `/qurl revoke` lists only sends recorded for the invoking guild. Legacy rows without `guild_id` stay hidden; the bot does not infer their guild from the sender. Both send-recording methods write the provided guild on each recipient row. Before live adoption, verify that retained rows have the scope needed for the menu or complete their approved retirement path. The sender-index search remains bounded to ten pages of 100 rows; heavy history in other guilds can exhaust that window. This change does not claim complete cross-guild history coverage or backfill legacy records.

### Recipient-cap policy

Keep one `QURL_SEND_MAX_RECIPIENTS` setting for explicit users, role expansion, voice/stage expansion, `@everyone`, and recipient pickers. Its source default remains 20,000, including the previously selected voice/stage size. A workspace that uses that default also gets the same ceiling for non-voice selections; `@everyone` still requires its existing permission. Operators who need a smaller blast radius must lower the shared setting, which also lowers the voice ceiling. No separate voice-only setting is introduced.

The ceiling is a selection bound, not a delivery-rate or large-send capacity guarantee. Other permissions and operation limits still apply. The large-send warning is visibility, not permission or proof that a send can finish within its interaction window. Keep the existing main-adoption, quota, load and rollout gates; this policy decision does not authorize a live blast or remove those gates.

### Member-cache prewarm

HTTP-only workers reuse a completed member walk for 60 seconds. The cache object
and its size must still match. Failed, capped or stalled walks do not establish
freshness. An exact gateway member count keeps its existing completeness check.
New joiners can be missed during this short window; the existing HTTP-only
cache can also retain departed members. Each send still uses its normal
recipient and grant checks. The worker does not retain a separate guild-ID map
for completion timestamps.

With `LOG_LEVEL=debug`, use this CloudWatch Logs Insights query on the Discord
worker log group to compare completed walks with both hot-cache paths. It returns
aggregate counts and cache sizes, without guild or user IDs:

```text
fields @timestamp, @message
| filter @message like /members pre-warm (short-circuited|complete|failed|hit safety cap)/
| parse @message /members pre-warm (?<event>short-circuited \([^)]*\)|complete|failed|hit safety cap)/
| parse @message /"cache_size":(?<cache_size>[0-9]+)/
| stats count(*) as events, max(cache_size) as largest_cache by event, bin(5m)
```

The event groups distinguish recent walks, exact-count hot caches and failures.
No matching rows with debug logging off means unavailable telemetry.
The retired `/unlinked` command no longer uses an approximate-count threshold.
Long slash-command walks offer progress every ten full pages, with at most one
outstanding edit per interaction. A slow edit cannot stall the walk or other
senders; each sender waits for its own outstanding edit before its final reply.
A failed progress edit does not abort a successfully completed walk or prevent
that completed walk from being marked fresh.


### Corrupt confirm-option warnings

Invalid saved expiry and timer options keep their existing safe menu defaults.
Each warning kind is claimed once on the existing flow row, regardless of value. The claim checks the
current nonce, encrypted payload and expiry; it does not change version, payload
or TTL. Normal flow transitions preserve the markers. New flow creation clears
them with the rest of the old row.

A 64-entry LRU avoids repeated reads. The conditional row claim preserves dedup
across eviction and worker restart. Diagnostic work runs outside the UI path,
with at most four active claims and a three-second SDK request budget. It has no
queued backlog. Failed claims can retry on later renders. Legacy rows without a
nonce consult their durable marker instead of caching completion across lifecycles.
A process crash after a successful claim can omit its warning; this is an
at-most-once diagnostic, not a guaranteed log-delivery system.

`DDB_TEST_ENDPOINT=http://127.0.0.1:<port> node scripts/smoke-flow-warning.js`
runs the native conditional-write proof. It only accepts a loopback endpoint,
uses fake credentials and deletes its own unique fixture table. Discord Docker
CI runs the same proof against its existing local DynamoDB service.

### Sender counter reconciliation

The sender monitor reads a full source snapshot first. For sends above 100
recipients, a confirmed display floor and a recent complete snapshot let healthy
ticks read the sharded aggregate instead of all recipient IDs. Smaller sends
keep one source BatchGet per unchanged tick. The confirmed initial send edit
seeds floor zero, and large sends initialize a zero shard without resetting an
existing count. Missing or partial aggregate reads, counts below
the known floor, legacy/no-floor rows, recipient additions and clock rollback
force a source read. A known invalid count disables further aggregate reads for
that monitor. Incomplete source reads fail; they never establish freshness.

The aggregate remains an optimization. The source fact and shard increment are
not atomic. During dense polling, source reads repeat every 30 seconds to repair
a crash between those writes. At steady intervals above 30 seconds, each tick
still reads source. This keeps the normal five-second poll cadence and existing
webhook fast path, but a new source-only crash gap can take 30 seconds plus the
next tick/read time to repair instead of the old next-tick recovery. Known floors
never move backward, and a failed final edit does not stop the monitor or advance
the stored floor. Reconciliation repairs undercounts only: it cannot lower an
already confirmed floor, including an old overcount created by pre-upgrade
workers. Rolling-worker and old-row behavior still needs the held Sandbox proof.
Source facts are checked with a strong read before aggregate
completion can settle the monitor. Each candidate final count gets one complete
strong audit; a contradicted floor then uses normal source reads rather than
repeating strong full-fanout reads. An already confirmed external floor does not
trigger a duplicate edit. Recipient additions during an edit keep polling the
new total; a late edit receipt after stop cannot write a floor.

Each shard increment uses a one-item DynamoDB transaction with one random
request token per call and a three-second request bound. Transaction conflicts
retry at most six times with jitter and the same command/token. SDK retries with that
token cannot double-count a committed write after a lost response. Transactions
use two write phases, so this costs more writes than the old non-idempotent ADD.
The shard layout stays the same for rolling workers; this is no capacity claim.

The local `scripts/smoke-view-counter.js` proof measures 200 source BatchGet calls
for 20,000 IDs versus one 64-key aggregate call. It also creates a real source-only
crash gap and replays the exact increment transaction to prove it counts once.
The gap remains visible to source reads; monitor tests prove recovery. These
are local request counts, not production latency or capacity
measurements. Main rollout and real cross-replica Sandbox proof remain held.

Setup redirects opened before this nonce change can fail verification. Start setup
again with `/qurl-admin setup` or Add to Discord; no saved guild key is changed.

### Pending credential cleanup

Guild OAuth setup stores the minted key ID and marks the key as dedicated to
that guild. A supplied admin key remains shared. Re-entering the same key
preserves its existing mint provenance.

A replacement saves the old encrypted credential and webhook reference in a
`credential-lifecycle` job in the same DynamoDB transaction as the new key.
If that job cannot be saved, setup fails and keeps the saved key. These jobs
have no TTL. They must remain until upstream cleanup is confirmed. Legacy
keys with unknown provenance require operator review; do not revoke a key
that may be used outside this guild. Bootstrap the lifecycle table before
this writer is deployed. This writer alone does not revoke keys or delete
webhooks; the cleanup worker and reference migration remain required.

If a write reply is lost, setup checks the exact saved generation with a strong
read. If it cannot confirm the outcome, it returns a confirmation-needed error
and does not revoke the potentially active key. Operators must inspect the
current guild generation and pending jobs before a customer repeats setup.

Before the first lifecycle-aware credential write, stop all older Gateway,
HTTP and event writers. Restore service only with lifecycle-aware images after
storage and task-role access are verified. Keep the counter-aware writer and
canonical recipient reader floors as well. An older writer can replace a key
without saving a cleanup job and can leave stale key provenance beside the new
ciphertext. Do not roll back to such an image or activate cleanup after an
unverified mixed-writer interval. Reconcile credential identity and pending
facts first; elapsed flow TTL does not prove credential provenance.

Key rotation must also re-encrypt both secret fields in pending lifecycle jobs.
Keep the previous wrapping key until those retained facts use the current key;
they have no TTL and cannot be declared drained by elapsed flow lifetime.

If webhook linking cannot save its local record, it queues reference-aware
cleanup instead of deleting the remote subscription. This also applies to a
newly created subscription: another guild may have linked it concurrently.
The cleanup-only job cannot revoke the active key. If the queue write fails,
the cleanup-enqueue failure audit requires operator reconciliation using the
saved guild credential. A missing webhook owner requires owner verification
before deletion. Automatic deletion still requires the reference migration
and cleanup worker; these records alone do not enable it.

Cleanup-only jobs also retain any returned webhook secret in encrypted form.
A failed local write must not discard a newly rotated secret needed for
operator reconciliation. These retained facts do not enable automatic repair
or remote deletion before the reference migration and live checks finish.

### Installation identity and activation gate

`ENABLE_CREDENTIAL_LIFECYCLE` is off by default. Do not enable this foundation
alone: the cleanup worker, transactional webhook references, approved legacy
migration, storage bootstrap and Sandbox removal/reinstall journeys must be
complete first. Boot requires the event shipper and durable Gateway resume path.

When enabled, setup verifies the bot's current join time and the user's current
Manage Server permission through the shared Discord REST client. It stores that
installation with the key. Gateway observations fence older in-flight callbacks,
even before a key exists. A replay cannot reactivate the same removed installation
or mark a newer one removed. Key reads use a strong read and reject missing,
removed or mismatched installations before global-key fallback. Legacy bindings
without an installation identity require approved reauthorization; do not infer
one from a row's update time.

Gateway removal jobs contain no credentials. The old encrypted key remains in
the guild row until a worker atomically retires the exact generation into cleanup
facts. An unknown cold-resume installation requires provider reconciliation.
Gateway observations and jobs must finish before later interactions for that
guild are forwarded and before a resume checkpoint advances.

For a local database check:

```sh
DDB_TEST_ENDPOINT=http://127.0.0.1:8000 node scripts/smoke-guild-lifecycle.js
```

The check refuses cloud endpoints and real AWS key shapes, creates disposable
local tables, and deletes them afterward.


Webhook writers keep an owner/subscription head and one member per guild in the
lifecycle table. Attaches reject a deletion claim; detach and replacement update
the count in the same transaction as the guild row. A replaced mapping retains
its encrypted cleanup capability before losing its fields. Same-owner key
rotation retains or registers that reference. A new installation with a new owner
clears the old webhook mapping and detaches it with the key replacement. A
verified default-subscription conversion records a system reference even when
no guild member remains. A mismatched webhook response owner is rejected.

The local lifecycle check covers shared references, relink during deletion,
owner replacement, legacy reference registration, propagation, and protected
default mappings. CI runs it against its existing DynamoDB Local service. The
cleanup worker and full-fleet reference backfill still gate physical deletion.

Credential cleanup worker (draft, off by default):

`ENABLE_CREDENTIAL_CLEANUP_WORKER=true` requires the lifecycle writers and
`CREDENTIAL_CLEANUP_SCOPE`. Do not enable it until the upstream self-revocation
route is deployed and the real Sandbox journey passes. Only HTTP replicas run
this worker. Jobs have fenced five-minute claims, bounded retries, and no TTL.
Unknown membership, uncertain remote replies, missing capabilities, and exhausted
jobs retain their encrypted facts for operator recovery. Manual jobs emit
`credential_cleanup_failed`; the rollout must wire this signal to
an operational alarm before enabling the worker. A crash on the final attempt
does not prevent a new worker from claiming the job for manual review. Failed
webhook links that still have shared references require manual reconciliation;
the worker keeps their encrypted returned secret for that repair.

Before enabling physical webhook deletion, establish a single authoritative
writer region and table for this bot application. Every writer in every region
must use the transactional reference code; direct or older writers invalidate the
proof. Set the same scope on the worker and migration task. Run
`node scripts/backfill-credential-references.js` for a read-only count, then run
it with `--apply --all-writers-adopted` only after recording full fleet adoption.
The migration protects known global subscription capabilities and counts legacy
rows, including inactive rows. Changed rows fail the migration. A failed or
interrupted migration grants no authority; rerun after its one-hour migration
lease expires. It starts again and uses idempotent members. A completed migration
is not overwritten. Changing topology or admitting an old writer requires stopping
cleanup and establishing a new scope and full backfill.

Key attachment, replacement and retirement also maintain atomic key references.
A key minted for one guild can be pasted into another, so dedicated provenance
alone does not authorize revocation. Cleanup must claim a zero-reference key head;
setup cannot attach that key after the claim. A remaining reference requires
manual reconciliation and retains the encrypted capability. Reference records
store a SHA-256 key fingerprint, never the plaintext key. Backfill includes keys
without webhooks and attests `key_references_version=1`. An older webhook-only
attestation cannot authorize key revocation: stop cleanup and use a new scope
after all writers adopt the key-reference protocol. Rollback must retain it.

Never turn a `manual` job into `complete` on the basis of a cold HTTP 401 or a
generic HTTP 404. Recover with the correct owner credential, confirm remote state,
and preserve the installation observation row. The worker does not delete shared
or global API keys. Completed jobs erase their retained credential and webhook
secret; retry and manual jobs preserve both.

With lifecycle handling enabled, OAuth setup retains an encrypted compensation
job before replying to a failed save. Known failed saves can revoke their unused
dedicated key through the worker. An uncertain save, an unverified returned key,
or a usable mint response with no key ID requires operator recovery unless the
key is confirmed active.
No uncertain outcome triggers inline revocation. If compensation storage also
fails, the existing known-failure best-effort delete remains available; uncertain
saves still preserve the key and emit the cleanup failure alarm. A lost mint
response with no usable secret still needs upstream issuance recovery evidence.

`credential_cleanup_result` records aggregate read-only dry-run counts, confirmed
webhook deletion/already-absent outcomes, and completed jobs. Dry-run counts are
an inventory, not deletion authority. They contain no owner or guild identifiers
and never grant migration authority. Per-job results carry only job/webhook IDs
and controlled outcome fields.
