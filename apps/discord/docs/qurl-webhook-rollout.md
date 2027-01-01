# qURL webhook rollout — operator runbook

Powers the `👀 N viewed / M pending` counter on `/qurl send` + `/qurl map`
confirmation messages. The counter was stripped in
[`qurl-integrations#455`](https://github.com/layervai/qurl-integrations/pull/455)
because the upstream polling approach broke when `qurl-service` started
stripping the `qurls` array from `GET /v1/qurls/:id` responses for
type=transit resources (every Discord bot send is transit).

This rollout replaces the poll with a `qurl.accessed` webhook receiver.

## Architecture

Three pieces:

1. **`qurl-views` DDB table** — bot writes view events here on inbound
   webhook receipt; the slash-command monitor reads it.
2. **Bot HTTP service** — receives signed webhooks at `/webhooks/qurl`,
   verifies HMAC against `QURL_WEBHOOK_SECRET` (read once at boot from
   env-injected SSM), writes views to DDB.
3. **`webhook-registrar` Lambda** —
   [`apps/discord/lambda/webhook-registrar/`](../lambda/webhook-registrar/).
   Single-instance, race-free by construction. Runs once per deploy via
   Terraform `aws_lambda_invocation`. Creates / rotates / reuses the
   bot's default `qurl.accessed` subscription against qurl-service, writes
   the secret to SSM. The bot never registers that default subscription on
   boot; `/qurl-admin setup` still provisions guild BYOK subscriptions and records
   an owner-only mapping when a guild key resolves to the default owner.

## Why a Lambda (not on-boot self-registration)

An earlier auto-register-on-boot design ran the same registration code
inside the bot's HTTP-tier boot path. That has an unavoidable cold-
bootstrap race: on the very first deploy to a fresh environment, N
HTTP replicas concurrently `POST /v1/webhooks` → N duplicate
subscriptions, each with a distinct server-generated secret. SSM's
last-write-wins picks one; the surviving N-1 deliver to dead-secret
subs until manual cleanup. Mitigation in-app (dedupe-on-next-boot,
force-rotate) recovers but leaves a duplicate-webhook-traffic window
between the bad deploy and the next restart.

A single-instance Lambda triggered by Terraform sidesteps the race
entirely: only one execution per deploy, fail-fast on error (deploy
itself fails), no in-app coordination needed.

## Deploy flow

Terraform-side ordering (config lives in the infrastructure repository):

1. Apply the `qurl-views` DDB table and Terraform's `QURL_WEBHOOK_SECRET`
   SecureString seeded with `PLACEHOLDER`. The registrar replaces that public
   bootstrap value with the server's secret before bot tasks start. The bot
   rejects the sentinel at startup; it must never become an HMAC key.
   <!-- TODO(infra-sentinel-sync): keep this seed in sync with infra Terraform. -->
2. Apply the Lambda function + IAM role (scoped: `ssm:GetParameter` on
   the `QURL_API_KEY` + `QURL_WEBHOOK_SECRET` paths; `ssm:PutParameter`
   on the `QURL_WEBHOOK_SECRET` path; `logs:CreateLogGroup` +
   `logs:CreateLogStream` + `logs:PutLogEvents` — minimum CloudWatch
   grant; `logs:*` is overly broad).
3. `aws_lambda_invocation.webhook_registrar` runs synchronously during
   apply with the deploy-specific input (bridge URL, region, param
   names). If the Lambda fails (qurl-service down, IAM missing, etc.),
   the apply fails and the bot's task-def update doesn't fire — no
   half-registered state.
4. Bot ECS service task-def updates with the just-rotated
   `QURL_WEBHOOK_SECRET` injected from SSM as a `secrets` entry.
   Rolling deploy replaces tasks; new tasks read the current secret;
   receiver verifies inbound webhooks.

Every process that can call the guild webhook linker must receive
`QURL_WEBHOOK_SECRET` in a default-subscription deployment, including gateway
tasks that serve `/qurl-admin setup`. The one-shot backfill enforces this at startup;
`QURL_WEBHOOK_PURE_BYOK=true` is the explicit opt-out for deployments with no
default subscription. The flag has no effect while `QURL_WEBHOOK_SECRET` is
set. It is not a rollback switch for a deployment with a managed default
subscription: keep its secret configured and redeploy the previous image.

## Rotation

Re-invoke the Lambda (manual `aws lambda invoke`, scheduled EventBridge
rule, or operator-triggered Terraform plan) → SSM updated → force-
redeploy the bot's ECS service to pick up the new secret:

```
aws lambda invoke --function-name <name> --payload '{...}' /tmp/out.json
aws ecs update-service --cluster <c> --service <s> --force-new-deployment ...
```

The Lambda's reuse-path semantics mean a rotation only fires a server-
side `POST /v1/webhooks/{id}/secret` if the SSM secret has actually
changed. Re-invoking a stable system is idempotent (the registrar
finds the existing sub, sees the SSM secret matches, returns `reused`).

## Wire shape (pinned)

Before updating Discord, verify qurl-service signs every delivery attempt
and ingress preserves both signatures and the timestamp. An older sender
will receive HTTP 401. Keep the clocks synchronized.

- `QURL-Timestamp` contains the delivery time in Unix seconds. Retries have a
  new timestamp even when the event in the body is older than five minutes.
- `QURL-Signature-V2` contains the lowercase hex HMAC-SHA256 of the ASCII
  prefix `v2.<timestamp>.` followed by the exact body bytes. Accept at most
  300 seconds of clock skew in either direction. Check
  `qurl_webhook_replay_rejected` for missing proof or expired attempts.
  Keep event ID deduplication for repeats inside this window.

- Header: `QURL-Signature` = bare-hex HMAC-SHA256 over the raw body.
  No `sha256=` prefix — that's the GitHub wire shape, NOT this one.
- Body: `{id, type, data:{qurl_id, resource_id, access_count, consumed},
  owner_id, timestamp, api_version}` (peer is qurl-service's
  `WebhookEvent` payload). Field names matter: `type` is the event
  type, `id` is the per-event replay key. Receiver does NOT accept
  `event` / `event_id` as synonyms — see the regression test in
  `tests/qurl-webhook.test.js`.
- `src_ip` + `user_agent` are stripped server-side for type=transit
  resources (the connector-owned privacy boundary). Discord bot sends
  are always transit; we don't read those fields.

## Failure modes

- **Lambda fails during deploy.** Terraform apply fails, the bot
  task-def update is skipped, no traffic shifts. Existing bot tasks
  keep running with the previous (still-valid) secret. Root-cause in
  CloudWatch logs for the Lambda; re-run apply when fixed.
- **Bot reads the seed sentinel.** The
  receiver tier (`PROCESS_ROLE=http` or `combined`) fails in `startServer()`
  before listening: health, OAuth, and webhook delivery are unavailable on that
  tier. Gateway-only tasks keep serving commands. A combined task also
  loses its gateway; validation runs before it connects to Discord. Run the registrar and verify its SSM persist succeeded before
  starting replacement tasks.
- **Secret format drift.** The registrar and bot warn without logging secret
  material, preserve the exact returned bytes, and reuse them on restart.
  This does not validate arbitrary manual SSM edits: HMAC mismatches still
  reject deliveries. Restore the registrar-persisted secret, or clear SSM and
  re-invoke the Lambda (same recovery as the empty-secret case below).
- **Bot reads empty `QURL_WEBHOOK_SECRET`.** A whitespace-only value also
  reads as empty; nonblank signing keys retain their exact bytes. The Lambda never
  ran successfully OR ran but SSM `PutParameter` failed (IAM, network).
  Receiver returns 503 (qurl-service retries). Recover by running the
  Lambda manually and verifying CloudWatch logs for the persist call.
- **Guild links fail at `stage=owner-resolution`.** The default owner cannot
  be established safely, so all guild links fail closed rather than risk
  rotating the shared default secret. `error_code=DEFAULT_WEBHOOK_OWNER_UNDISCOVERED`
  means the bot key's owner has no listable subscriptions; invoke the registrar
  Lambda and verify the default subscription first. For qurl-service transport or
  contract failures, inspect the accompanying application warning in
  CloudWatch. `DEFAULT_WEBHOOK_OWNER_CONFIG` means the shared secret is missing
  without the explicit pure-BYOK flag, or the secret exists but the default API
  key or endpoint is missing; `DEFAULT_WEBHOOK_OWNER_CONTRACT` has two
  causes, distinguished by the warning message: the response `data` was not an
  array, or at least one response row omitted `owner_id` (strictly, even if a
  sibling row has an owner); `DEFAULT_WEBHOOK_OWNER_PAGE_CAP` means the 50-page
  listing cap was hit — unlike the others it is permanent, not transient (the
  key owns more subscriptions than discovery will walk), so alarm on it
  separately; `DEFAULT_WEBHOOK_OWNER_BUDGET` means one discovery walk exceeded its
  60-second wall-clock budget (a degraded or very slow qurl-service; transient); `DEFAULT_WEBHOOK_OWNER_CONFLICT` means one key
  listed multiple owners; `DEFAULT_WEBHOOK_OWNER_URL_MISMATCH` means the
  default owner has subscriptions but none targets this deployment's
  `BASE_URL/webhooks/qurl` (typically a qURL account shared across
  environments) — invoke the registrar Lambda for this environment. The
  `CANDIDATE_WEBHOOK_OWNER_CONTRACT`, `CANDIDATE_WEBHOOK_OWNER_PAGE_CAP`,
  `CANDIDATE_WEBHOOK_OWNER_BUDGET`, and
  `CANDIDATE_WEBHOOK_OWNER_CONFLICT` variants refer to the linking guild key, so inspect that account's
  subscriptions instead of rerunning the default registrar. The candidate walk is
  deliberately as strict as the default one: a row it cannot read could hide an
  alias of the default owner, and guessing would risk rotating the shared secret.
  The cost is that a customer's own malformed subscription state blocks that
  guild's link (setup itself still succeeds) until the account is repaired.
  `DEFAULT_WEBHOOK_OWNER_KEY_INVALID` means the saved guild key ciphertext
  cannot be decrypted; `DEFAULT_WEBHOOK_OWNER_KEY_CHANGED` means a concurrent
  re-key or other row update won, or the guild row was removed mid-link
  (re-run `/qurl-admin setup`). HTTP failures commonly use
  `error_code=Error`; network and timeout failures use their runtime error name.
  The `DEFAULT_WEBHOOK_OWNER_CONTRACT`, `_CONFLICT`, and `_PAGE_CAP` codes also
  fail receiver priming: while they persist, the registry scan cannot prime
  and every inbound `qurl.accessed` webhook gets 503, so view counts stop for
  all guilds, not just new links. Recovery is the same.
  Recovery differs by row state: a first link (API key saved, no webhook
  attributes) is picked up by `scripts/provision-guild-subscriptions.js`, but a
  failed re-key leaves the previous key's `webhook_id` / `webhook_owner_id` /
  `webhook_secret` on the row, so the backfill skips it and the receiver keeps
  the old owner and secret. After fixing the cause, re-run `/qurl-admin setup` for
  each re-keyed guild that logged the failure.
- **Guild links fail with `error_code=DEFAULT_WEBHOOK_SECRET_CONFLICT`** (at
  `stage=default-owner-persist`, or `stage=default-owner-cache` when the
  receiver cache holds the conflicting legacy secret; that check runs before the
  row is converted, so the guild row is left unchanged). A
  complete legacy DDB row may contain the only secret that still matches the
  default subscription after the old guild-link path rotated it. Do not clear
  that row before recovery. During a maintenance window: remove the
  default-secret SSM parameter; invoke the registrar Lambda so it deliberately
  rotates the subscription and recreates the parameter; then convert every
  complete DDB row for that default owner to owner-only state by retaining
  `webhook_owner_id` and conditionally removing its old `webhook_id` and
  `webhook_secret`. Complete DDB rows take precedence over the environment
  secret, so all of them must be converted before force-redeploying the bot
  service. After redeploy, verify signed webhook delivery and re-link the guild.
- **Guild links fail with `error_code=DEFAULT_WEBHOOK_OWNER_MISSING`.** The row
  has a secret without its owner and is not eligible for receiver caching.
  Inspect the row for partial/manual writes, remove the stale webhook fields,
  and re-run `/qurl-admin setup`; do not copy the default environment secret into it.
- **`qurl-views` table missing.** Bot's monitor `BatchGet` throws
  `ResourceNotFoundException`; the setInterval's try/catch logs
  `Link monitor poll failed` and the counter sticks at
  `0 viewed / N pending`. Recover by applying the terraform.
- **Some links missing `qurl_id`.** Connector running an older version
  (before `qurl_id` was surfaced from `MintLink`) — the bot's empty-
  `qurlId` boundary guard degrades the WHOLE monitor to the bare base
  message (no `👀` line at all) and emits one WARN per affected send.
  Recover by deploying the connector forward.

## Operational notes

- **`description` field staleness**: the human-readable description on
  the qurl-service subscription is written at create-time and not
  reconciled by subsequent Lambda invocations. Region/env rename
  leaves the qurl-service UI label stale until the subscription is
  recreated. Observability-only — the bot keeps working.
- **`bridgeUrl` change → orphaned old subscription**: if `BASE_URL`
  changes (domain migration, env rename, https/host swap), the
  Lambda's `canonicalUrl` match against the existing sub fails and a
  NEW subscription is created at the new URL. The OLD sub remains
  registered with qurl-service and keeps trying to deliver to the
  defunct URL until manually deleted. Recovery: run the manual
  `DELETE /v1/webhooks/{old_id}` curl from the appendix below for the
  old sub after confirming the new one is healthy.
- **Automatic cleanup requires explicit retirement (#827)**: before a URL
  migration, confirm that the old endpoint is retired in every region that
  shares the API owner and that the new subscription is healthy. To allow
  automatic cleanup, PATCH only the retired subscription's `description`,
  preserving its existing text and appending the exact suffix ` [ORPHAN]`.
  For example, `Discord bot view counter (region=us-east-2, env=sandbox)`
  becomes `Discord bot view counter (region=us-east-2, env=sandbox) [ORPHAN]`.
  Use `PATCH /v1/webhooks/{old_id}` with that `description` field; this uses
  the existing owner-authenticated webhook update API. Never mark a live
  peer because its delivery attempts fail. The registrar does not add this
  marker. Unmarked legacy subscriptions remain registered until an operator
  marks or deletes them. Marked rows must still pass the existing host, path,
  description-prefix and failed-delivery checks. Deploy the updated library
  to the central Lambda and all bot replicas before any shared-owner
  active-active rollout; old registrars still use the unsafe signal-only rule.
  Keep the sweep disabled until every registrar is confirmed upgraded.
  Any registrar sharing the API owner can clean a marked row; the marker is
  not scoped to one region or environment. If the last delivery succeeded,
  cleanup waits for failed deliveries even after marking. The API limits
  descriptions to 500 characters; preserve room for the nine-character suffix.
  A bounded INFO count reports matching rows retained without retirement;
  inspect the webhook list and this runbook before marking any row.
- **Rollback to a retired URL**: disable the URL-migration sweep in every
  registrar sharing the API owner, then wait for in-flight registrar invocations
  and DELETE requests to finish. The switch does not cancel work already started.
  Before reusing the old URL, remove every trailing ` [ORPHAN]` marker with an
  owner-authenticated description PATCH and read it back. Confirm that the
  restored subscription is healthy before enabling cleanup again. Reusing a
  marked row emits a WARN; that warning does not remove its marker or stop a
  different registrar from deleting it. Never use the warning as rollback safety.
- **API-key blast radius**: the Lambda's `QURL_API_KEY` can list /
  create / PATCH / rotate-secret / DELETE webhook subscriptions in
  addition to minting qURLs. Factor into rotation drills.
- **Guild re-key can strand an old BYOK subscription**: inline deletion is
  unsafe because sibling guilds can share the prior owner, and the new key
  cannot authorize deletion for that owner. Reference-aware reconciliation is
  tracked in [#1380](https://github.com/layervai/qurl-integrations/issues/1380).
- **Higher-severity log signal** (alarm on this): `webhook-registrar
  Lambda` CloudWatch error logs. The Lambda is the sole registration path for
  the default subscription; persistent failures can leave the bot unable to
  verify default-owner webhooks. The bot's `Webhook receiver not configured`
  503-response log is the downstream symptom when the shared default secret is
  absent. Complete DDB-backed BYOK subscriptions remain independently routable.
  Also alarm on bursts of `qurl_webhook_subscription_register_failed`
  (`QURL_WEBHOOK_SUBSCRIPTION_REGISTER_FAILED` in code) with
  `stage=owner-resolution`: that is the signal when the shared secret is
  configured but the default owner has no listable subscriptions, and every
  guild link is blocked.

## Appendix — manual operator recovery

If the Lambda is unavailable and you need to register manually:

```
# 1. Create the subscription (use the bot's QURL_API_KEY for owner-
#    scope; an admin token would attach the sub to the wrong owner_id
#    and events would silently filter out before delivery).
curl -X POST https://<qurl-service-host>/v1/webhooks \
  -H "Authorization: Bearer $(aws ssm get-parameter --name /<project>/QURL_API_KEY --with-decryption --query 'Parameter.Value' --output text)" \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://<bot-host>/webhooks/qurl",
    "events": ["qurl.accessed"],
    "description": "manual recovery"
  }'
# Capture the `secret` from the response.

# 2. Write it to SSM so the next bot deploy picks it up.
aws ssm put-parameter \
  --name "/<project>/QURL_WEBHOOK_SECRET" \
  --type SecureString \
  --value "<secret-from-step-1>" \
  --overwrite \
  --region <env-region>

# 3. Force a bot redeploy so tasks pick up the new secret from env.
aws ecs update-service \
  --cluster <cluster> \
  --service <bot-http-service> \
  --force-new-deployment \
  --region <env-region>
```

Once the Lambda is restored, the next invocation will find the
manually-created subscription, see the SSM secret matches, and return
`reused` — no double-registration.
