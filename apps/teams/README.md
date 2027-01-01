# qURL for Microsoft Teams

**Share private internal links from a Microsoft Teams channel.**
qURL™ for Teams lets an admin protect an internal URL, or a service behind the
qURL Connector, right from a team channel. After that, anyone in the channel
mentions the bot with `get` and receives a fresh one-time link, posted in
place or sent to them privately. The person who gets the link just clicks.

This directory holds the Teams bot. Your operator builds the app package for
the deployment, and a tenant admin uploads it as a custom app; see
[App package (sideloading)](#app-package-sideloading).

## Common tasks

Open a personal chat with the bot first. Then, in a team channel, mention
the bot and type the command:

| You want to… | How |
| --- | --- |
| Connect your tenant to qURL | `setup you@company.com` |
| Protect an internal URL (admin) | `protect-url url:https://internal.example.com as:$docs` |
| Protect a service with the qURL Connector (admin) | `protect-connector internal-web env:compose service:web port:8080 alias:$web` |
| Get a one-time link | `get $docs` |
| Get the link in a private chat instead | `get $docs dm:true` |
| See what this channel can reach | `list` |

Setup links, Connector enrollment tokens, and `dm:true` links arrive in your
personal chat with the bot, so open that chat first.

### For AI agents and tools

- Commands: `help`, `setup <email>`, `list`, `aliases`,
  `get $<crid|alias> [dm:true] [reason:"..."]`
- Admin commands: `protect-url`, `protect-connector`, `set-alias`,
  `unset-alias`, `set-display-name`, `unset-display-name`, `revoke`,
  `add @user`, `remove @user`, `admins`, `uninstall`
- Resource commands run in team channels; the personal-chat menu lists `help`,
  `setup`, and `admins`
- The first member to complete `setup <email>` becomes the tenant owner
- Resources are visible per channel; `revoke $<crid>` revokes tenant-wide
- Connector installs: Docker, Docker Compose, ECS/Fargate, and Kubernetes
- Build and run: Node.js 22, `npm ci && npm run build`; entrypoint
  `qurl-teams`; [Configuration](#configuration) · [Deployment](#deployment)
- Other ways to share: [qURL for Slack](../slack/README.md) ·
  [qURL CLI](../cli/README.md) · [Discord](../discord/README.md) ·
  [MCP server](https://github.com/layervai/qurl-mcp)

## Architecture

This package is the deployable, dependency-injected TypeScript implementation
for the qURL Microsoft Teams integration. It implements opaque one-shot state,
PKCE S256, OIDC nonce binding, a hardened confidential-client token exchange,
ID-token verification, and a production provider-binding adapter.

The Bot implementation is exposed from `src/bot.ts`, `src/qurl-client.ts`,
and the official `@microsoft/teams.apps` adapter in `src/server.ts` and
`src/teams-sdk.ts`. `src/setup-link.ts` is the
boundary to the existing OAuth core: it creates links into the local start
route and reuses the current state manager and confidential client without
duplicating OAuth callbacks or token verification. `src/server.ts` provides
the qURL HTTP entrypoint, and `src/teams-data.ts` contains DynamoDB
document-client adapters for the normalized principals, channel policies,
personal conversations, and tenant credentials tables. The official Teams SDK
owns inbound Activity handling, Bot Framework token validation, and outbound
Connector calls. Its OAuth/Signin features are intentionally not enabled.

## Tenant trust boundary

The Teams SDK must remain the only public ingress for `/api/messages`: it
authenticates the Microsoft Bot Framework service using the token's signature,
issuer, bot-application audience and signed service URL before exposing an
Activity. Customer tenant and actor identity come from the Teams-supplied
Activity delivered by that authenticated service over HTTPS. This adapter does
not provide a customer-tenant claim binding; `BOT_TENANT_ID` selects the bot
registration tenant and must not be substituted for the customer's tenant.
`deriveScope` rejects contradictory `channelData.tenant.id` and
`conversation.tenantId` values. Recheck this upstream SDK/Teams trust contract
on upgrades. See Microsoft's [Bot Framework authentication contract](https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication?view=azure-bot-service-4.0).
Do not add a route that invokes the bot directly with caller-supplied Activity
objects; doing so would violate this tenant-isolation trust boundary.

### Removing channel visibility

`unset-alias` removes the alias row only; the resource stays exposed in that
channel, so `list` still shows it and `get $<crid>` still mints links
there. That is deliberate — the alias is a shortcut, not the grant. Today the
only way to remove a resource's channel visibility is the tenant-wide `revoke`.

Use the **CRID** returned by `list` to identify a protected resource, or use its
channel alias. A CRID is permanent and does not grant access by itself; a qURL
is the temporary access link. Commands accept CRIDs and keep the existing
channel grants intact. Older resources and alias rows without CRIDs still use
their public keys. New alias rows retain the returned CRID for display while
their authorization and cleanup keys stay unchanged.

`list`, `aliases`, and `admins` keep complete entries within a single reply's
size budget and report how many entries were omitted. Long catalogues are
previews, with no pagination yet. A known CRID or alias still works with `get`
even when it does not fit in the preview. These replies reserve space below
[Teams' message size limit](https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/format-your-bot-messages);
setup links and Connector instructions are never truncated by this formatter.

`revoke $<crid>` can retry an ordinary revoked resource after partial channel
cleanup. If the service no longer retains its identity, use a surviving alias
or ask the operator to clean up using the retained public key; the bot does
not claim local cleanup succeeded when that mapping is unavailable.

### Minted qURLs in channel history

`get` replies in place by default, so the minted one-time link lands in channel
history where any member — and any export/eDiscovery path — can consume it
inside its window before the requester does. `dm:true` sends it privately
instead. This is a deliberate difference from the setup link, which is *never*
posted in a channel: a setup link binds the tenant account, a minted qURL is
scoped to one already-protected resource that everyone in the channel can mint
for themselves anyway. Revisit if channel-scoped exposure stops implying that.

### Setup-link handling and the forged-start residual

The setup URL carries the opaque one-shot state handle, so `qurl setup` replies
in the originating conversation with a confirmation only and sends the link
itself to the requester's personal chat. Never change that to an in-place reply:
in a shared channel it would put a bearer capability into persistent history and
into every channel-export path.

`/oauth/qurl/start` necessarily accepts a `state` handle from anyone and issues
the double-submit cookie itself, so the cookie cannot defend against a *forged
start*. Residual risk: an attacker with their own Teams tenant mints a setup
link for a victim's email and gets the victim to open it; if the victim has a
live Auth0 session for that address and clicks through consent, the attacker's
tenant binds to the victim's qURL account. The chain requires a deliberate
consent click, so it is not a drive-by, but it is not fully closed either.
Closing it needs an interstitial on `/oauth/qurl/start` naming the Teams tenant
and target email before redirecting — tracked as follow-up, not shipped here.

The Bot supports setup, resource listing/get, URL and connector protection,
aliases, display names, admin membership, uninstall, feedback, and private
Teams delivery. Policies and principals are stored as normalized rows matching
the `qurl-teams-ddb` Terraform module; OAuth state uses `state_handle_hash`
and numeric `expires_at`. Tenant administrators can manage tenant-wide resource
metadata and revocation from any channel; channel aliases and visibility remain
scope-specific.

## Connector flow

As in Slack, an administrator protects a Connector from a team channel; the bot
sends install instructions and a separate one-time enrollment token to their
personal chat. Open that personal chat first. For example:

```text
qurl protect-connector internal-web env:compose service:web port:8080 alias:$docs
qurl get $docs dm:true
```

Supported installs are Docker, Docker Compose, ECS/Fargate, and Kubernetes.
The flow resolves the account owner, creates or reuses the Connector resource,
restarts sharing, and issues a credential restricted to enrollment of that
Connector. Failed instruction/token delivery revokes the credential and restores
previously disabled sharing. Install snippets persist the daemon identity so
warm restarts do not require another token. Re-running protection supplies new
bootstrap instructions; `list`, `aliases`, and `get` use the channel exposure,
and administrators can `revoke $docs` to revoke the resource tenant-wide.

The install must run alongside the HTTP service: `service:` identifies the
Docker container or Compose service, while ECS/Kubernetes share the task/Pod
network. `port:` is that service's local HTTP port. Verify enrollment and a
minted link in the sandbox before production rollout.

## App package (sideloading)

`manifest/` holds the Teams app manifest template, the two required icons, and
a deterministic builder. The template carries placeholders; an operator builds
the package manually using the target environment's bot app ID and hostname
from the private infrastructure configuration. The deployment workflow does
not build or upload the Teams app package.

```bash
npm run manifest -- --env sandbox \
  --app-id <bot-application-client-id> \
  --domain <bot-hostname>
# -> manifest/dist/qurl-teams-sandbox.zip  (+ sha256)
```

Use `--env production` for the production package. Use separate bot registrations
for sandbox and production: each registration has one messaging endpoint.
`--app-id` must match the deployed `TEAMS_APP_ID`, and `--domain` must match the
host in `TEAMS_BASE_URL`. Build from the same application commit as the runtime.
Upload the zip in Teams (Apps -> Manage your apps -> Upload a custom app) or
import it in the Developer Portal. Rebuilds are byte-identical for identical inputs
and the same Node.js/zlib toolchain; record that toolchain with the package digest.
When changing an installed app's manifest or package configuration, increment
`version` in `manifest/manifest.template.json` and commit it with the change before
building from that deployed app commit. [Teams app updates require a higher app
version](https://learn.microsoft.com/en-us/microsoftteams/platform/concepts/deploy-and-publish/appsource/post-publish/overview#publish-updates-to-your-app);
do not hand-edit the generated ZIP.

The manifest uses supported schema **1.28**; newer versions are unnecessary for
these capabilities. See [Microsoft's GA schema list](https://learn.microsoft.com/en-us/microsoftteams/platform/resources/schema/manifest-schema).
Command menus are scoped to the implemented behavior: resource operations run
in team channels; personal chat supports setup, administration, and private delivery.

**Prerequisites:** a Microsoft 365 tenant that permits custom-app upload, a bot
registration with the Teams channel enabled and messaging endpoint
`https://<domain>/api/messages`, and the six required `/qurl-bot-teams/*` SSM
parameters seeded in the target environment using the infrastructure rollout order.
The registration can be [Teams-managed](https://microsoft.github.io/teams-sdk/cli/concepts/bot-locations/)
without an Azure subscription. Our Auth0 flow runs in the AWS-hosted application;
Teams-managed OAuth connections and Teams SSO are not used. The manifest therefore
has no `webApplicationInfo` or Application ID URI requirement. Entra app registration
alone does not configure the bot's messaging endpoint or install the Teams app.

## Development

```bash
npm ci
npm run typecheck
npm run lint
npm test
npm run build
```

Node.js 22 is pinned in `.nvmrc`, matching the repository's shipped Discord
runtime convention.

Tests report V8 coverage over all production TypeScript files and enforce the
thresholds in `vitest.config.ts`. From the repository root,
`make check-teams-docker` builds and smoke-tests the ARM64 production image
with synthetic configuration and networking disabled. Docker with Buildx is
required. The application owns `apps/teams/Dockerfile`; PR CI and infrastructure
deployment use that same recipe.

The npm overrides in `package.json` pin `fast-xml-parser`, `brace-expansion`,
and `nanoid` to audited versions. Review these overrides when upgrading
dependencies, especially the `nanoid` major-version constraint, so security
fixes do not become stale or conflict with a future transitive requirement.

## Configuration

Every variable below is read in `src/server.ts`. The required ones are read
through a helper that throws `<NAME> is required` on an empty or missing value,
so the process fails at startup rather than mid-request. Provisioning the
backing AWS resources (tables and KMS keys) lives in the
infrastructure repository; Microsoft registration is an operator task, and this table is the contract the process
itself enforces.

| Variable | Required | Notes |
|---|---|---|
| `TEAMS_TRUSTED_PROXY_HOPS` | yes | Required before starting the new image. Use 0 only for direct connections. Configure the exact enforced proxy count (1–9) behind ingress. Express also trusts forwarded protocol and host from the proxy. |
| `TEAMS_BASE_URL` | yes | Public HTTPS origin serving the OAuth routes. The callback is derived as `<origin>/oauth/qurl/callback`. Origin only — no path, query, fragment, or credentials. |
| `QURL_ENDPOINT` | yes | qURL API HTTPS origin, same origin-only rule. |
| `AWS_REGION` | yes | Region for the DynamoDB and KMS clients. |
| `TEAMS_APP_ID` | yes | Bot Framework app (client) id. |
| `TEAMS_APP_PASSWORD` | yes | Bot Framework client secret. |
| `BOT_TENANT_ID` | yes | Entra tenant UUID where the bot is registered. Passed explicitly to the Teams SDK; independent of the customer tenant in each Activity. |
| `TEAMS_SERVICE_URL` | no | Pins the outbound Bot Framework service URL. Validated against the trusted-host allowlist in `src/teams-sdk.ts`; unset lets the SDK use the inbound Activity's own service URL. |
| `QURL_IMAGE` | yes | Released qURL CLI image (`ghcr.io/layervai/qurl@sha256:...`) rendered into Connector installs, which run `qurl daemon run`. The retired standalone `qurl-connector` image is rejected. Validated by `validateTunnelImageRef`. |
| `QURL_CONNECTOR_HUB_HOST` | no | Canonical LayerV-owned NHP Hub hostname, forwarded to the Connector environment. Set all three `QURL_CONNECTOR_HUB_*` values together; omission uses the CLI image’s embedded production pin. A different sandbox Hub or an image without that pin requires the triple. |
| `QURL_CONNECTOR_HUB_PORT` | no | NHP Hub UDP port, exactly `443`. |
| `QURL_CONNECTOR_HUB_SERVER_PUBLIC_KEY_B64` | no | Base64 NHP Hub server public key pinned by rendered installs. |
| `QURL_TEAMS_TENANT_PRINCIPALS_TABLE` | yes | Owner row with its installation ID and administrator set. |
| `QURL_TEAMS_CHANNEL_POLICIES_TABLE` | yes | Channel alias and resource-visibility rows. Must carry the `resource_scopes` GSI (`tenant_resource_key` / `scope_item_type_key`, KEYS_ONLY) — `revoke` queries it directly, so a table without it fails at revoke time rather than at startup. |
| `QURL_TEAMS_PERSONAL_CONVERSATIONS_TABLE` | yes | Personal-chat references used by `dm:true` and connector bootstrap delivery. |
| `QURL_TEAMS_TENANT_CREDENTIALS_TABLE` | yes | Encrypted tenant qURL API keys. Keyed by `tenant_id`, not `teams_tenant_id` — see the note in `src/teams-data.ts`. |
| `QURL_TEAMS_TENANT_CREDENTIALS_KMS_KEY_ARN` | yes | KMS key for the tenant credential envelope. The encryption context binds each ciphertext to its tenant, so this key must stay stable across deploys or stored credentials become undecryptable. |
| `OAUTH_STATE_TABLE` | yes | One-shot OAuth state. Rows carry a numeric `expires_at` in epoch seconds; expiry is enforced in the consume condition, so a table TTL on that attribute is cleanup, not the security control. |
| `AUTH0_DOMAIN` | yes | OIDC issuer. Compared as an exact string against the ID token's `iss`, including the root slash. |
| `AUTH0_CLIENT_ID` | yes | Confidential client id; also the expected ID-token audience. |
| `AUTH0_CLIENT_SECRET` | yes | Confidential client secret. |
| `AUTH0_CLIENT_SECRET_FALLBACK` | no | Second secret accepted during a rotation window. Remove it once the primary is cut over. |
| `AUTH0_AUDIENCE` | yes | Access-token audience requested for the qURL API. |
| `AUTH0_EXPECTED_AUDIENCE` | no | Deployment's independently configured expectation for `AUTH0_AUDIENCE`. A mismatch fails startup before listening. The managed runtime sets this to its reviewed qURL API origin; unset or blank preserves custom audience identifiers. Values are trimmed before comparison. |
| `EMF_METRIC_NAMESPACE` | no | Shared runtime-injected CloudWatch namespace. Enables dimensionless `SignatureFailures` counts for SDK 401 responses on `POST /api/messages`. Missing tokens and invalid claims count as inbound authentication failures; body-limit, OAuth and other routes do not. Unset emits no metric. |
| `HOST` | no | Listen address, default `127.0.0.1`. See the deployment note below. |
| `PORT` | no | Listen port, default `3000`. Rejected unless an integer in 1-65535. |

The runtime uses client-secret authentication for Azure and Teams-managed bot
registrations. For Azure `SingleTenant`, `BOT_TENANT_ID` must match the bot's
registration tenant. For Teams-managed bots, including `myOrg` and
`multipleOrgs`, map the Teams CLI's generated `CLIENT_ID`, `CLIENT_SECRET`, and
`TENANT_ID` to `TEAMS_APP_ID`, `TEAMS_APP_PASSWORD`, and `BOT_TENANT_ID`.
The runtime validates the tenant UUID and does not fall back to the SDK's
ambient `TENANT_ID` or shared `botframework.com` authority. See Microsoft's
[app authentication configuration](https://learn.microsoft.com/en-us/microsoftteams/platform/teams-sdk/essentials/app-authentication/overview)
and [Teams CLI registration options](https://microsoft.github.io/teams-sdk/cli/commands/app/create/).

At most 50 message activities run per process, matching Slack's default async
work limit. The authenticated SDK middleware returns HTTP 503 for excess work
before any bot side effect or success acknowledgement. Slots stay occupied
through final reply delivery, and rejected activities can be retried after
capacity frees up. This is not a durable queue or a guarantee that Teams will
automatically redeliver every rejected activity.

Admitted message activities are acknowledged before command completion,
so a slow qURL request or reply does not hold Teams' 15-second retry window
open. The 30-second activity signal also cancels DynamoDB queries and deletes
in uninstall and revoke cleanup. Final replies use the SDK-backed adapter's
15-second HTTP timeout independently of that activity signal while
preserving the inbound service URL, conversation ID, and reply ID.
[Teams retry behavior](https://learn.microsoft.com/en-us/microsoftteams/platform/bots/bot-concepts).

SIGTERM and SIGINT stop new HTTP connections and let admitted requests and
activity work, including compensation and final replies, drain for up to 25
seconds within the managed ECS task's 30-second stop window. Shutdown does not
abort activity signals early. If the drain expires, the process logs a warning
and exits unsuccessfully; a forced stop can still leave partial work to inspect
or retry.

### Known limitations

- Accepted message work runs in this service process. A process restart can
  interrupt a command; acknowledgement is not a durable queue or an exactly-once
  delivery guarantee. Retry handling for side effects remains the command's
  existing idempotency contract.
- The activity budget is cooperative. Other DynamoDB operations, credential
  KMS decryption, and the SDK's MSAL token acquisition do not receive that
  activity signal, so it is not a hard deadline for the whole command.
- Personal chat messages update one conversation reference per tenant/actor
  before binding. These rows have no TTL, and never-bound tenants cannot use
  normal owner-authorized uninstall cleanup. Choose a retention/deletion policy
  before activation.
- Each OAuth route allows 120 requests per IPv4 address or IPv6 /64 per minute per
  process. Each fixed window tracks 4096 clients and evicts the least recently used client on
  overflow. Start and callback have separate counters. Keep per-client WAF
  limits across replicas. IPv6 address rotation can defeat local counters.
- An explicit zero trusts only the socket peer. With one sidecar this
  creates a shared per-task limit for all tenants. Before activation, set
  `TEAMS_TRUSTED_PROXY_HOPS` (0–9) to the exact proxy count only when all
  paths have that length, direct access is blocked and each hop appends
  the real source to X-Forwarded-For. A shorter path permits spoofing.

## Deployment

Production runs use `NODE_ENV=production`, as set by the Dockerfile.
The production entrypoint listens on `127.0.0.1:3000` by default; `HOST` and
`PORT` can override those values. Container deployments that receive traffic
from a sidecar or external load balancer must explicitly set `HOST=0.0.0.0`.
For ECS/Fargate, set `HOST` in the container's task-definition environment;
otherwise the process is reachable only from the task itself.
Put it behind an HTTPS/TLS terminator before exposing `/oauth/qurl/start`,
`/oauth/qurl/callback`, or `/api/messages`.
OAuth cookies are marked `Secure`, and the configured `TEAMS_BASE_URL` must be
the public HTTPS origin used for the callback. The proxy should forward the
Teams messaging route and the OAuth routes to the same server instance.

The first tenant member who runs `setup <email>` and completes the verified,
email-bound OAuth flow becomes the tenant owner. This first-authenticated-
installer behavior is intentional; later setup attempts are owner-gated and
cannot silently rebind the tenant to another qURL account.

### Auth0 application setup

Reuse the environment's Teams application if it exists. For sandbox, name it
`qURL Teams (sandbox)` and select **Regular Web Application**.

<!-- TODO(upstream-contract): Recheck Auth0 dashboard labels against the linked
client-grants documentation when Auth0 changes the application settings UI. -->

1. Set **Allowed Callback URLs** to the deployed `TEAMS_BASE_URL` followed by
   `/oauth/qurl/callback`. Match the runtime's normalized HTTPS URL: lowercase
   host, no default `:443` port, and no trailing slash after `callback`.
2. Enable only **Authorization Code**. The runtime does not use **Implicit**,
   **Client Credentials**, or **Refresh Token** grants.
   Set token endpoint authentication to **Post** and ID-token signing to **RS256**.
3. In the application's **API Access** tab, select **Edit** for the qURL API
   whose identifier matches `AUTH0_AUDIENCE`. Under **User-Delegated Access**,
   select **Grant Access**, select `qurl:read`, `qurl:write`, and `qurl:agent`,
   then save. These permissions must exist on the API. If API RBAC is enabled,
   the user must also hold them. Leave **Client Access** ungranted. See
   [Auth0 client grants](https://auth0.com/docs/get-started/applications/application-access-to-apis-client-grants).
4. Enable the passwordless **email** connection on the application. Use the same
   identity connection as the qURL dashboard so the owner subject matches.
   Setup requires `email_verified: true`; an unverified address is rejected.
5. Store the application's domain, client ID, and client secret in the target
   environment's `AUTH0_DOMAIN`, `AUTH0_CLIENT_ID`, and `AUTH0_CLIENT_SECRET`
   secret parameters. Set `AUTH0_AUDIENCE` to the API identifier, and configure
   the API's trusted Teams client ID to match this application. For secret
   rotation, see `AUTH0_CLIENT_SECRET_FALLBACK` in the configuration table.

The runtime builds the callback from `TEAMS_BASE_URL` and requests
the standard `openid email` scopes, the API permissions above, and renewed
consent. No source change is needed for a new environment. Keep real environment
URLs and credentials in the private deployment configuration. The managed
sandbox audience matches its API origin; `AUTH0_EXPECTED_AUDIENCE` checks that
expectation. Custom deployments can set a different expected audience or leave
the optional check unset.

### Setup and uninstall lifecycle

Setup uses a stable per-tenant idempotency key, as Slack does. A new setup can
recover a failed local credential save within the service's 24-hour replay
window. Every returned or reused API key is checked through `/v1/me` against
the verified owner's subject before setup succeeds. The stored credential
includes the upstream binding and key IDs; failed persistence logs these
non-secret recovery IDs. Tenant keys use KMS GenerateDataKey/Decrypt with local
AES-256-GCM and tenant-bound encryption context (`kms:v2:`). This prelaunch
format does not read old prototype ciphertext or migrate prototype admin rows;
remove any such test installation before the first rollout.

Uninstall attempts to revoke the tenant key before deleting local state.
Upstream timeouts or service failures preserve local recovery state for a
retry. Credential-read or KMS decryption failures also preserve the rows;
restore the configured CMK and its access before retrying. For unrecoverable
ciphertext, complete owner-authorized upstream key/binding/replay cleanup
before a deliberate operator reset of local state. A transient outage must
not erase the recovery records. A rejected/revoked credential (401/403)
permits local disconnect and
logs the key ID for operator cleanup; it does not prove upstream revocation.
The upstream binding remains until its qURL owner deletes it through
`DELETE /v1/external-identity-bindings/{binding_id}` with an owner-authorized
JWT. That deletion also removes the matching replay record; key revocation
alone does not. If setup reports a retained binding, complete this cleanup
before reinstalling. Enrollment credentials and enrolled devices have their
own lifecycle, as in the other integrations.

### Inbound authentication and launch capacity

The app emits `SignatureFailures` through the redacting JSON logger with
`Dimensions: [[]]`, matching the shared runtime alarm. It records one count
per completed inbound SDK 401 response, with the same case and trailing-slash
matching as its Express route, without request headers, payloads,
identities, or query values. It does not perform a second JWT verification.
`SignatureFailures` is the shared alarm name; the count includes missing JWTs
and rejected claims as well as invalid signatures.

The Teams runtime remains in private infrastructure PR #1442; current
infrastructure main has only the credential-state stack. Before a production
launch, the rollout owner must prove metric/alarm binding on an approved test
request, verify client IP attribution through the proxy chain, and approve WAF limits against measured task capacity. The held runtime's
10,000-request per-source five-minute limit, two small production tasks, and
absence of a global cap are not capacity proof. Keep production launch on hold
until an approved load test sets both the per-source and fleet limits and
checks normal Teams traffic and distributed invalid-auth traffic. Teams uses
SDK JWT validation; a Slack/Discord HMAC-presence WAF rule cannot replace it.
This source change does not deploy the runtime or approve that capacity posture.
