# qURL for Slack

**Share a private internal link from any Slack channel with one command.**
An admin protects an internal service (through the qURL™ Connector) or an
existing URL once, from Slack. After that, anyone in the channel runs
`/qurl get` and receives a fresh qURL link. The link works for the first
person who opens it, then burns, and it expires on its own. The person who
gets it just clicks.

## Common tasks

| You want to… | How |
| --- | --- |
| Connect your workspace | `/qurl setup you@company.com` |
| Protect an internal service or URL in this channel | `/qurl-admin protect` (guided form) |
| Get a one-time link | `/qurl get $docs` |
| Get the link privately instead of in the channel | `/qurl get $docs dm:true` |
| See what this channel can reach | `/qurl list` |
| Shut a resource and all of its links off | `/qurl-admin revoke $docs` |

## Quickstart

1. **Install** the qURL app into your workspace from the install link your
   qURL operator gave you.
2. **Connect** qURL to the workspace: run `/qurl setup you@company.com` in
   Slack. The first person to run this becomes the workspace **owner**.
3. **Protect a resource** (admins): run `/qurl-admin protect` and follow the
   guided form to expose a service or an existing URL in the current channel.
4. **Share a link**: anyone in that channel runs `/qurl get $id`
   to mint a one-time qURL.

Run `/qurl help` (or `/qurl-admin help`) any time for the exact commands your
workspace's Secure Access Agent supports.

Marketplace submission owners should fill and exercise the
[Slack Marketplace reviewer test path](docs/marketplace-reviewer-test-path.md)
before giving Slack reviewer instructions. Keep credentials and reviewer
personal data out of the repository.

### For AI agents and tools

- Slash commands: `/qurl` for everyone, `/qurl-admin` for the owner and admins
- Install: the workspace install link from your qURL operator, then
  `/qurl setup <email>`; the first person to complete setup becomes the owner
- Core flow: `/qurl-admin protect` → `/qurl get <$id|$alias>` → a one-time
  link that burns on first open
- `/qurl crid <CRID>` mints a fresh link by a resource's permanent CRID
  (slash command only; agent tools use aliases)
- Resources are channel-scoped: `/qurl list`, `/qurl aliases`, and `/qurl get`
  show only what the current channel can reach
- `/qurl help` and `/qurl-admin help` list the exact commands your workspace has enabled
- Running it yourself: [docs/operating.md](docs/operating.md)
- Other ways to share: [qURL CLI](../cli/README.md) ·
  [Discord](../discord/README.md) · [Gmail extension](../chrome-extension/README.md) ·
  [MCP server](https://github.com/layervai/qurl-mcp)

## Concepts

- **Resource** — something you can mint links for. Two kinds: a **qURL
  Connector** (fronts a service running in your own environment) or a **URL
  resource** (an existing web URL). Admins create resources with the
  `/qurl-admin protect…` commands.
- **`$id`** — a resource's name for Slack commands. Pass it to `/qurl get`
  to mint a link. The resource's permanent identifier is its **CRID**.
- **Alias** — an alternate name for a resource within a channel. Several
  aliases can point at one resource. Use an alias anywhere you'd use a `$id`.
- **Channel scope** — resources are available per channel. A resource shows up
  only in the channels it's been protected in. `/qurl list`, `/qurl aliases`,
  and `/qurl get` all agree on what's available in a given channel — including
  for admins. For why this scoping is a confidentiality boundary and how it
  fails closed (e.g. in DMs), see [docs/list-disclosure.md](docs/list-disclosure.md).
- **Owner & admins** — the owner is whoever first connected qURL to the
  workspace. Owners and admins can run the `/qurl-admin` commands.

## Commands

### Everyone — `/qurl`

| Command | What it does |
|---------|--------------|
| `/qurl setup <email>` | Connect qURL to your workspace. The first person to run it becomes the owner and is the only one who can re-run it. |
| `/qurl setup <email> --rotate` | Owner-only: revoke the stored workspace key and replace it with a new one, on the same qURL account. Signing in with a *different* qURL account is detected and routed to an operator-assisted transfer (same as `--repoint`), not silently rotated. |
| `/qurl setup <email> --repoint` | Owner-only: move the workspace to a different qURL account. Signing in with the account that already holds the key behaves like `--rotate`; a genuine cross-account move is detected and routed to an operator-assisted transfer (qURL does not let one account take over another's workspace connection automatically). |
| `/qurl get <$id\|$alias>` | Mint a one-time qURL link for a resource in this channel. |
| `/qurl get <$id\|$alias> dm:true` | Mint the link and DM it to you instead of posting it in the channel. |
| `/qurl get <$id\|$alias> reason:"…"` | Mint the link and record a reason in the audit log. |
| `/qurl get <$id\|$alias> rule:"…"` | Owner/admin only: mint the link with an access rule: `Anyone with the link`, `One-time link`, or a rule saved on the workspace's qURL account. |
| `/qurl crid <CRID>` | Mint a one-time qURL link for a resource in this channel, by its permanent CRID. |
| `/qurl crid <CRID> dm:true` | Mint the CRID's link and DM it to you instead of posting it in the channel. |
| `/qurl crid <CRID> reason:"…"` | Mint the CRID's link and record a reason in the audit log. |
| `/qurl crid <CRID> rule:"…"` | Owner/admin only: mint the CRID's link with an access rule, as for `/qurl get`. |
| `/qurl list` | List the resources available to you in this channel. |
| `/qurl aliases` | List this channel's aliases and the resource each one points to. |
| `/qurl uninstall` | Owner/admin-gated: shows a confirmation card that expires after five minutes. Click **Disconnect qURL** and confirm to disconnect Slack commands and clear the admin list, channel access, and aliases. Reconnecting requires setting up channel access and aliases again. This is a **local-only disconnect** — it does **not** revoke the workspace's qURL API key outside Slack (an API key can't revoke itself), so if you're disconnecting because the key may be exposed, revoke it through qURL key management or your operator. |
| `/qurl uninstall --local-only` | Owner/admin-gated emergency disconnect when upstream is unavailable. Confirm the warning to clear local Slack access without calling upstream. The key remains live until you revoke it through qURL key management or your operator; the reply identifies its stored key ID. |

| `/qurl feedback` | Send a bug report or feature request to the qURL team. |
| `/qurl help` | Show the user command help. |

If qURL is disconnected and the recorded workspace owner is unavailable,
contact your qURL operator to recover or reassign ownership before reconnecting.

### Admins — `/qurl-admin`

Admin commands live under a separate `/qurl-admin` slash command. They're
enforced by the Secure Access Agent: only the owner and admins can run them.

Most setup runs through `/qurl-admin protect`, a guided picker. The typed
command variants below it are for power users and scripting.

**Protect resources**

| Command | What it does |
|---------|--------------|
| `/qurl-admin protect` | Guided picker — choose **qURL Connector** or **URL**; qURL Connector setup then asks whether you're protecting an existing service or S3 hosted website. The recommended starting point. |
| `/qurl-admin protect-connector` | Guided setup for an existing-service qURL Connector; opens a form and returns copy-paste deploy steps. |
| `/qurl-admin protect-connector <id> [env:…] [port:8080] [alias:$alias]` | Typed existing-service connector setup for power users. |
| `/qurl-admin protect-url` | Guided setup to protect an existing URL resource. |
| `/qurl-admin protect-url $<alias> [as:$channel-alias]` | Typed: protect a URL resource that **already has an alias** in this channel. |
| `/qurl-admin protect-url url:<target-url> as:$channel-alias` | Typed: protect a URL that **has no alias yet** by its target URL. |

**Aliases**

| Command | What it does |
|---------|--------------|
| `/qurl-admin set-alias $<alias> $<id>` | Point an alias at a resource in this channel. |
| `/qurl-admin unset-alias $<alias>` | Remove an alias from this channel. |

**Manage resources**

| Command | What it does |
|---------|--------------|
| `/qurl-admin set-display-name $<id> <name>` | Set the friendly name shown in `/qurl list`. |
| `/qurl-admin unset-display-name $<id>` | Reset a resource's display name to the default. |
| `/qurl-admin revoke $<id>` | Revoke a protected resource and all of its qURLs. |

**Admins**

| Command | What it does |
|---------|--------------|
| `/qurl-admin add @user` | Promote a Slack user to admin. |
| `/qurl-admin remove @user` | Demote a Slack user from admin. |
| `/qurl-admin transfer-ownership @user` | Owner-only: hand off who may reconnect qURL for this workspace. This changes the Slack owner gate only; the qURL account/key changes only if the new owner later runs `/qurl setup`. |
| `/qurl-admin admins` | List the owner and the current admins. |
| `/qurl-admin help` | Show the admin command help. |

Existing Slack installs must re-run the Slack install flow before ownership
transfer can verify targets, because the command requires the `users:read` bot
scope. The previous owner remains an admin after transfer and can be removed
with `/qurl-admin remove @user` if needed. Enterprise Grid org-level bot tokens
are not used for ownership transfer; use a workspace-level install/token until
workspace-member verification lands.

## Protecting a resource

`/qurl-admin protect` is the guided entry point. It asks whether you're
exposing a **qURL Connector** or an existing **URL**. The qURL Connector path
then asks whether you're protecting an existing service or an S3 hosted
website. Both make the resource available **in the current channel** — to reach
more channels, use the **Edit** button on the resource's `/qurl list` row and
pick additional channels.

**qURL Connector for an existing service** — for a service that already runs in
your own environment. The guided form asks for the connector ID, an optional
channel alias, the local port, and where you'll run it (Docker, Docker Compose,
ECS/Fargate, or Kubernetes). qURL replies with copy-paste deploy steps tailored
to that choice, plus a one-shot enrollment token that expires after one hour.

ECS/Fargate output includes separate config YAML, container JSON, and task-volume JSON
artifacts. The volume sample enables EFS IAM and transit encryption. Replace
its file-system and access-point placeholders, then create separate per-slug
state, config, and bootstrap access points as the output describes. Keep one
active sidecar per state access point; use a different slug and access points
for concurrent sidecars. Put `share.yaml` at the config access-point root, which
mounts at `/etc/qurl/share.yaml`. The earlier `/work/qurl-proxy.yaml` layout is
retired. The temporary enrollment file goes at the bootstrap access-point root;
keep the state volume after enrollment. The task-volume `rootDirectory` stays
`/`: the access point supplies the per-slug root.

Seed config/bootstrap files through their access points from a separate
provisioning principal with mount/write access. Keep the runtime task role
read-only on those access points. Attach an explicit file-system policy; the
absent/default policy permits full mount-target access. Scope grants to each
role and access point, and deny config/bootstrap writes for the task role only,
without denying the provisioning principal. See the [ECS EFS task volume
contract](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/specify-efs-config.html),
[EFS access-point directory rules](https://docs.aws.amazon.com/efs/latest/ug/enforce-root-directory-access-point.html),
and [EFS IAM/default-policy rules](https://docs.aws.amazon.com/efs/latest/ug/iam-access-control-nfs-efs.html).

**qURL Connector for an S3 hosted website** — for a private S3 static website.
The guided form asks for the connector ID, optional channel alias, target
environment, bucket, region, optional prefix, and index document. qURL replies
with deploy steps for both the qURL Connector and the private S3 origin
container, plus a one-shot enrollment token that expires after one hour. The
origin currently requires a non-dotted, DNS-compatible bucket name; the form
rejects dotted buckets before generating deployment instructions.

Remove the enrollment token from your environment once the Connector logs show
it has connected; the machine keeps the device credential produced by
enrollment. If you run the paste block from a non-interactive shell, set the
legacy-named `QURL_BOOTSTRAP_KEY` variable from your secret manager instead of
typing the token at the prompt. If you generate setup more than once, use the
newest Slack message and discard older install blocks.

**URL resource** — for an existing web URL. Point an alias at it and it's
immediately available for `/qurl get` in the channel.

## Sharing a link

`/qurl get $id` mints a one-time qURL link for any resource available in the
current channel (pass a resource `$id` or a channel `$alias`). The reply
includes how long the link stays valid. By default every link is single-use:
it burns on first open. Add `dm:true` to receive the link privately, or
`reason:"…"` to note why you minted it in the audit log.

A workspace owner or admin can add `rule:"…"` to share with an access rule
instead, by name or ID (such as `rule:once`; use the ID for a name with a
`"` in it): one of the Default access rules (`Anyone with the link`,
`One-time link`) or a saved rule ("Your rules"). Saved rules are the ones on
the qURL account that connected this workspace; they are managed in qURL
Desktop or the qURL CLI. The link then follows only the rule's limits,
without the default single-session cap, so an owner or admin can mint an
`Anyone with the link` link that opens more than once, by more than one person. Like every `/qurl get` reply, the link is
shown only to the member who ran the command (or sent by DM with `dm:true`).
If the saved rules can't be read, only a Default access rule's ID applies
(`rule:builtin.public` or `rule:once`), since a name could belong to a saved
rule. Slack mints links on existing resources only, so it refuses a rule that decides
who can open the resource (`People you invite`, `People you approve`, email,
device or paid rules) and a rule with settings from a newer qURL app; share
with those from qURL Desktop or the qURL CLI.
Other members keep the default one-time, one-minute link flow. Agent rule
requests recheck the owner/admin role when the user confirms.

`/qurl crid <CRID>` is the same command addressed by a resource's permanent
CRID instead of a `$id` or `$alias`. It is channel-scoped exactly like
`/qurl get`: a CRID mints only in a channel where its resource is available.
Every successful CRID mint records a `qurl_mint_crid` audit event with the
workspace, channel, user, and resource IDs, including when no reason is given.
This command is available through slash commands; agent tools still use aliases.

## FAQ

**"qURL isn't connected to this workspace yet."** Someone needs to run
`/qurl setup <email>` first. The first person to do so becomes the owner.

**I can't re-run `/qurl setup`.** Only the owner — the person who first
connected qURL — can re-run setup. This stops the workspace from being
re-pointed at a different qURL account. Ask the owner, or use the
`/qurl-admin` commands for everyday admin tasks.

**How do I rotate the workspace key?** The owner runs
`/qurl setup <email> --rotate`, then completes the Auth0 prompt. Slack revokes
the old workspace key before storing the replacement, so a failed rotation does
not leave an extra live key behind.
If rotation fails after revoking the old key, retry with `--rotate` or
`--repoint`; plain setup will not mint around the stored old key identity.
If that old identity was deleted at qURL rather than revoked, Slack fails closed
until an operator verifies the stale identity or rotates the key from qURL
account/API-key management.
Workspaces connected before Slack stored qURL key identity may need to rotate
from the qURL dashboard first; Slack refuses to guess which key to revoke.

**How do I move the workspace to a different qURL account?** The owner runs
`/qurl setup <email> --repoint` and signs in with the destination qURL account.
If that account already holds the key, `--repoint` just rotates it. If a
*different* qURL account holds it, Slack detects the cross-account move and
routes you to an operator-assisted transfer instead of silently leaving the old
account's key live alongside a new one — qURL deliberately does not let one
account take over another's workspace connection
([issue #790](https://github.com/layervai/qurl-integrations/issues/790)).
Workspaces connected before Slack recorded the qURL account behind the key can't
verify a cross-account move: the current owner can refresh with `--rotate`
(which records the account for next time), or contact LayerV support for the
transfer.

**A resource I expected isn't in `/qurl list`.** Resources are channel-scoped.
Run the command in the channel where the resource was protected, or ask an
admin to add this channel via the **Edit** button on the resource's
`/qurl list` row.

**`/qurl-admin` says I'm not allowed.** Admin commands are limited to the
owner and admins. Ask the owner to add you with `/qurl-admin add @you`.

**Guided connector setup says it needs the latest app install.** Ask a
workspace admin to open the qURL install link your operator provided to
reinstall the app, then run `/qurl-admin protect-connector` again.

**Some commands aren't in `/qurl help`.** Help only lists what your
workspace's Secure Access Agent deployment has enabled. Run `/qurl help` or
`/qurl-admin help` for the authoritative list.

## Self-hosting

Running the Secure Access Agent yourself? See [docs/operating.md](docs/operating.md) for
endpoints, environment variables, Slack app configuration, and local
development.

The HTTP server uses `PORT` (default `8080`). Set it to an integer from `1` through `65535`, and use the same port in the container mapping and load balancer target group. Invalid values stop boot before any infrastructure clients start.

## Durable lifecycle cleanup

Local runs need disposable AWS resources or compatible local SQS/DynamoDB emulators.
A loopback HTTP FIFO queue URL is accepted for local tests; use synthetic credentials
and the exact local table names. The ordinary mocked unit suite needs no cloud setup.

Every runtime requires `SLACK_LIFECYCLE_QUEUE_URL` (an HTTPS FIFO SQS queue)
and the workspace mapping, channel policy and agent state tables, even when
agent events are disabled. Lifecycle callbacks return success only after SQS
accepts a metadata-only job. Publish failure returns 503 so Slack can retry.
Jobs contain partition IDs and the original event cutoff; they contain no
Slack tokens, qURL credentials or event bodies.

Two workers use one-message receives, a 90-second work budget and a 120-second
visibility lease. A job is completed only after all required local stores
report success. Replays use the original cutoff. FIFO deduplication is a
five-minute service window, not a permanent exactly-once guarantee. Failed
jobs retry, then remain in the dead-letter queue for operator repair and
redrive; both queues retain work for 14 days. Monitor dead letters and queue
age. Very large partitions can require repair or smaller persisted work units.

The rate-counter reader requires the sparse `rate-limit-partition` index.
Deploy the index-writing and timestamp preparation first, drain all old writer
tasks, create the index, and backfill legacy counter metadata. A fresh complete
verification scan must find zero eligible or malformed counters before this
consumer is deployed. Keep the old image's Scan permission until those tasks
are gone. The reader queries 16 workspace shards with bounded pages and keeps
the conditional timestamp check on each delete. Index reads are eventually
consistent; TTL remains the backstop for transient counter residue. This does
not complete upstream key revocation or the separate late-writer fence work.

## Access links in group DMs

The typed `/qurl get` command and the list's **Create qURL** button refuse to
mint a link when Slack confirms that the source conversation is a group DM
(`is_mpim`). They use the same conversation check as agent confirmations.
This prevents a one-time link from being created for an ephemeral response
whose visibility in a group DM has not been proved. Use a channel, private
channel or 1:1 DM instead. A typed `get ... dm:true` can send the link directly
to the requester when direct-message delivery is configured.

Group DMs can have `C` or `G` IDs, so an ID prefix cannot distinguish them
from channels. The app checks `conversations.info` for non-DM delivery when
no authoritative Events API channel type is available, with a bounded timeout.
If metadata is unavailable or `mpim:read` is missing, the existing ephemeral
fallback stays in place; the app does not post the link into shared history.
That fallback does not prove group-DM visibility. A `D`-prefixed 1:1 DM needs
no extra metadata request. Local tests do not establish live Slack rendering
or notification-prefetch behavior.

## License

[MIT](../../LICENSE) — Copyright (c) 2025-present LayerV, Inc.
