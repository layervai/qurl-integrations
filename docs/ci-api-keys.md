# CLI automation credentials

For production CLI releases, use [hosted key renewal](../ops/cli-journey/README.md). The GitHub API key secret below remains in use for Sandbox.

CLI CI uses one dedicated qURL™ API key for trusted setup and cleanup. It never
requests an Auth0 client-credentials token. The customer processes receive only
the two run-specific child keys, which expire within 24 hours.

Before enabling the changed workflows:

1. Deploy qurl-service PR #1498 with the `qurl:keys` permission.
2. Use an unlimited dedicated CI account. Create its automation key through an
   authenticated account-management session whose JWT holds `qurl:keys` and
   `qurl:agent`, with these exact key scopes:
   `qurl:agent`, `qurl:keys`, `qurl:read`, `qurl:resolve`, `qurl:write`.
3. Store the key as GitHub environment secret `QURL_JOURNEY_API_KEY`. Set
   environment secret `QURL_JOURNEY_OWNER_ID` to the matching `/v1/me` owner.
   The value must have `lv_test_` or `lv_live_` followed by 43 base64url characters;
   a bad paste fails with `automation API key is malformed` before network access.
   Prefer a finite key with at least three hours remaining when setup starts.
   Cleanup needs its operation budget plus five minutes: 20 minutes for primary
   cleanup and 45 minutes for fallback cleanup.
4. Run all scheduled/release customer lanes and the cleanup workflow. Check that
   the run keys are distinct, device enrollment completes, and cleanup revokes
   only the run's keys and resources. The automation key must survive cleanup.
5. Remove `QURL_JOURNEY_AUTH_CLIENT_ID`, `QURL_JOURNEY_AUTH_CLIENT_SECRET`, and
   `QURL_JOURNEY_AUTH_TOKEN_ENDPOINT`, then revoke the old custom-API Auth0 grant.

Keep the existing CI owner when migrating so cleanup can reach old run records.
A key for a different account cannot clean up those records. If the old owner is
an Auth0 machine subject, account administrators must provision the replacement
under that same canonical owner through the approved administrative procedure;
do not bypass ownership by changing database rows.

The parent key never enters artifacts or the customer process environment.
Children cannot hold `qurl:keys`, exceed parent scopes, or outlive their parent.
Interactive Discord, Slack, and Teams login is unchanged.

The draft CLI release proof also uses the primary child key to mint one
one-hour `target=agent` enrollment token. The exact packaged binary performs
externally supervised cold login, then a fresh process performs warm login
after the token file is removed. Node supplies the same in-memory wrapping key
through a fresh inherited descriptor for each process; neither process gets an
account API key. The independent production cleanup revokes the exact run-named
enrollment token if still active, revokes the device, and retires its assignment
using the existing `failure` AgentID. It needs no runner credential artifact.

This gate requires a real released Connector version that supports Windows
inherited local keys. The source-only Windows protocol fixture does not satisfy
it, and adding the gate is not evidence that production enrollment has passed.

The unlimited requirement is the account plan, not a recommendation to keep
credentials forever. Rotate the automation key at least every 90 days: create
a replacement under the same owner, update both protected environments, verify
setup and cleanup, then revoke the old key. For suspected compromise, revoke
it immediately and revoke its remaining children through account management.

## Protected macOS network

The hosted macOS runner needs `QURL_JOURNEY_WIREGUARD_CONFIG` in the
`cli-customer-journey` environment. GitHub's Mac network can otherwise use different
public IPs for native UDP admission and TCP traffic. The sandbox CI gateway makes
both protocols use one IP; `/32` admission and the customer tests are unchanged.

The setup step consumes the configuration and removes its private key from the
configuration file after installation. Cleanup removes the runner's tunnel
interface and routes; the gateway peer remains configured.
The workflow serializes only the macOS lane because the gateway has one peer.
The CI operator provisions the gateway and installs the protected environment
secret before enabling this lane. Update that secret whenever the gateway keys
change; never copy the configuration into logs, source files, or artifacts.

## Anonymous public CRID fixture

Set `QURL_JOURNEY_CELL0_PUBLIC_KEY_B64` in `cli-customer-journey` to the
canonical standard-base64 cell0 public key from sandbox's
`/sandbox/nhp/qurl-link/browser-config` (`serverStaticPubB64`). Refresh it when
that cell identity changes. This is a published cell key, not a credential.
The anonymous probe adds that cell and the existing protected relay URL to its
own deployment file; it preserves the pinned issuer and carries no publisher
credential. The publisher's fragment-only settings stay unchanged.

Operator soaks use a separate concurrency group for each exact source commit.
Every source still runs all customer lanes and the full 80-minute soak; the
single protected macOS peer keeps its existing serialization.

## Browser session continuity and native replacement

The production CLI proof retains one admitted browser request across stop/start
and restart. It requires the same request to return the exact fixture content
before its original deadline and to reach the fixture backend. A new CLI read
and a changed serving epoch do not replace this browser capability. This follows
the API session-retention contract.

This check does not prove that an old native Connector/controller session is
refused after replacement. That separate native-replacement rollout task remains open.
HTTP 200 alone is not proof of content, and no production proof run is claimed
by this source correction.
