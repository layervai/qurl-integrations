# qURL CLI and integrations

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Share an app running on your machine privately, with only the people you invite.**
[qURL™ by LayerV](https://layerv.ai/qurl/) turns a local app, an internal
dashboard, or a private API into a link you control. Your app stays where it
is: the CLI connects out to LayerV, so there is no port to open and nothing to
deploy. You invite people by email, and only they get in. Each one clicks the
invitation and confirms their email. They install nothing.

Keep the app running. Its own sign-in still applies. Protecting an existing
remote URL through qURL does not close any separate public route to that URL.

This repository holds the qURL CLI, qURL for Slack and Discord, the Gmail
extension for Chrome and Edge, and the Microsoft Teams integration source.
Teams deployment is managed separately; the source does not establish a public rollout.

## Quick start

| You want to… | How |
| --- | --- |
| Share a local app with one reviewer | `qurl publish http://127.0.0.1:3000 --access invite_only`, then `qurl access invite <CRID> --email ana@example.com` |
| See who you invited and who is in | `qurl access list_invitations <CRID>` · `qurl access list_grants <CRID>` |
| Take one person's access away | `qurl access revoke_grant <CRID> <decision-id> --version <current-version>` |
| Turn the app off and back on | `qurl stop <CRID>` · `qurl start <CRID>` |
| Let your coding agent do the sharing | Add the [qURL agent skill](apps/cli/README.md#let-a-coding-agent-share-your-app) |

With Homebrew on macOS or Linux, install the CLI and share the app on port 3000:

```bash
brew install layervai/tap/qurl
qurl publish http://127.0.0.1:3000 --access invite_only
qurl access invite <CRID> --email ana@example.com
```

For access removal, read the decision ID and current version from
`qurl access list_grants <CRID>` first.

`publish` prints the app's CRID. No account or API key is needed. The
[CLI guide](apps/cli/README.md) covers Windows, other installs, and every
command.

### For AI agents and tools

- Binary: `qurl` · install: `brew install layervai/tap/qurl`, or
  `curl -fsSL https://raw.githubusercontent.com/layervai/qurl-integrations/main/scripts/install.sh | sh` (no `sudo`)
- Auth: none to publish; the first command registers a device identity. Keep
  its local state to keep control of your resources.
- Core flow: `qurl publish <url> --access invite_only --name "<public name>" -o json`
  → confirm `private: true` and `consumer_access` in the reply →
  `qurl access invite <CRID> --email <address> -o json`
- Invite only the addresses the user named. Each recipient verifies their
  mailbox before access.
- With `-o json`, the first `publish` returns `terms_notice`; relay it to the user.
- The `--name` value is public: recipients see it on the link page.
- Agent skill: [layerv.ai/skills/qurl/SKILL.md](https://layerv.ai/skills/qurl/SKILL.md) ·
  plugins for [Claude Code](https://github.com/layervai/claude-plugins) and
  [Codex](https://github.com/layervai/codex-plugins)
- SDKs and MCP: [Python](https://github.com/layervai/qurl-python) ·
  [TypeScript](https://github.com/layervai/qurl-typescript) ·
  [Go](https://github.com/layervai/qurl-go) · [MCP server](https://github.com/layervai/qurl-mcp)

## Guides

qURL uses [OpenNHP](https://github.com/OpenNHP/opennhp) to authorize access to
protected resources. Start with the guide for the task you want to complete:

| Task | Guide |
| --- | --- |
| Share a local web app or API with a temporary link | [qURL CLI quickstart](apps/cli/README.md#publish-localhost-in-60-seconds) |
| Let Claude Code help with a first local-app share | [Agent skill setup](apps/cli/README.md#let-a-coding-agent-share-your-app) |
| Check app requests before and after reviewer approval | [Approval-first browser demo](docs/approval-first-demo/README.md) |
| Preview a pull request on its GitHub Actions runner | [Private PR preview workflow](docs/github-actions-preview/README.md) |
| Share a Vite frontend and its local API at one origin | [Vite proxy example](docs/vite-api-demo/README.md) |
| Review an interactive Streamlit dashboard | [Streamlit widget example](docs/streamlit-demo/README.md) |
| Test localhost from a remote Chromium session | [Cloud browser example](docs/cloud-browser-demo/README.md) |
| Let a hosted agent fetch a private localhost API | [Private localhost API example](docs/private-localhost-api/README.md) |
| Call a tool on a private Streamable HTTP MCP server | [Private MCP example](docs/private-mcp-demo/README.md) |
| Share internal resources from a Slack channel | [qURL for Slack](apps/slack/README.md) |
| Send one-time file or location links in Discord | [qURL Discord bot](apps/discord/README.md) |
| Share files in Gmail through expiring links | [Browser extension for Gmail](apps/chrome-extension/README.md) |
| Build or submit the Microsoft Edge extension | [Edge installation and release guide](apps/edge-extension/README.md) |
| Develop or deploy the Microsoft Teams integration | [Teams integration source and deployment guide](apps/teams/README.md) |
| Serve a private S3 static site through a connector | [Private S3 origin image](origins/s3-static-connector/README.md) |
| Mint links from Cloudflare, Netlify, or Vercel | [Edge function templates](templates/README.md) |

[Localhost quickstart](#share-a-localhost-web-app) ·
[File sharing](#share-files-and-documents) · [Vercel deployments](#protect-a-vercel-deployment) · [Sharing comparison](#choose-how-to-share-an-app-or-file) ·
[Sharing questions](#localhost-and-file-sharing-questions) ·
[Product overview](https://layerv.ai/qurl/) · [Private links](https://qurl.link/)

## Share a localhost web app

This flow creates a short-lived access link that anyone holding it can use.
For email-verified invitations, use the [quick start](#quick-start) above.

For example, let a teammate review a preview running on your laptop without
deploying a staging server. Your app stays on your machine; the CLI runs the
Connector that carries access to it.

1. Install the CLI. On macOS with Homebrew:

   ```bash
   brew install layervai/tap/qurl
   qurl version
   ```

   See the [CLI setup guide](apps/cli/README.md#authentication) for the
   authentication and deployment requirements of your installation, and
   [other installation options](apps/cli/README.md#install) for Linux or Windows.

2. Keep your existing app running on port 3000. To try a simple file-based
   preview, run this from a directory containing only files you intend to share:

   ```bash
   python3 -m http.server 3000 --bind 127.0.0.1
   ```

3. In a second terminal, publish that local HTTP service:

   ```bash
   qurl publish http://127.0.0.1:3000
   ```

4. Replace `REPLACE_WITH_CRID` with the resource identifier printed after the
   route is ready. Create a link with a requested five-minute access window:

   ```bash
   qurl share REPLACE_WITH_CRID --ttl 5m --session-duration 5m
   ```

   Send the returned full qURL link privately. A browser recipient opens the
   link; your app's own login still applies. The service can shorten the
   requested lifetime. Keep the app, publishing host, and background daemon
   available while the recipient uses it.

The CRID identifies the resource; the minted link grants access. CRID-based
link requests also depend on resource privacy and device grants. Read
[private CRIDs](apps/cli/README.md#private-crids) before handing a CRID to
someone else's CLI or agent.

When the preview is over, stop serving it:

```bash
qurl stop REPLACE_WITH_CRID
```

`stop` pauses serving without retiring the resource. See the
[command reference](apps/cli/README.md#commands) for restarting, deleting,
and managing individual links.

## Share files and documents

Choose a file workflow that matches where the file lives and how it should
reach the recipient:

| Use case | Workflow |
| --- | --- |
| Review files in a local preview directory | Serve a dedicated directory with a local HTTP server, publish its root address with the CLI, and share the access link. Recipients can reach the files that server exposes. |
| Send an uploaded document from Gmail | Use the [browser extension](apps/chrome-extension/README.md#quickstart) to upload selected files and insert expiring links into a compose draft. |
| Send separate file links to Discord recipients | Use [`/qurl send`](apps/discord/README.md#commands); the configured bot delivers recipient links by DM. |
| Let an AI agent share a selected PDF or image | Use the [MCP upload tools](https://github.com/layervai/qurl-mcp#upload-tools), with their supported file types, transport modes, and expiry limits. |

A localhost file server and an uploaded file are different resource lifecycles.
Local serving needs the host to remain available. Uploads use their configured
file service. Opening or testing a single-use link can consume it; create a
fresh recipient link when needed. Use each integration's guide for its actual
revocation support and file-size limits.

## Protect a Vercel deployment

qURL can put a Vercel app behind short-lived qURL links with nothing installed
on Vercel. Vercel's [Deployment Protection](https://vercel.com/docs/deployment-protection)
refuses requests that lack the project's *Protection Bypass for Automation*
secret. You give that secret to qURL as the resource's **origin header**, and
qURL adds it to every request it forwards to the app. Visitors never see it,
and if a visitor sends that header themselves, qURL replaces it.

1. In the Vercel project, open *Settings → Deployment Protection*. Choose the
   [**All Deployments**](https://vercel.com/docs/deployment-protection#all-deployments)
   scope, which Vercel offers on every plan: *Standard Protection* leaves
   production domains, such as `my-app.vercel.app`, open to everyone.
   Then
   create a *Protection Bypass for Automation* secret, and check that a direct
   request is refused: `curl -sI https://my-app.vercel.app` should answer
   `401` or redirect to Vercel's login page.
2. Protect the deployment URL with that secret. With the CLI (4.1.0 or later),
   which reads the secret from stdin or a hidden prompt, never from an
   argument (here `VERCEL_AUTOMATION_BYPASS_SECRET` is a variable you set in
   your own shell):

   ```bash
   CRID=$(printf '%s' "$VERCEL_AUTOMATION_BYPASS_SECRET" | qurl publish https://my-app.vercel.app --name "Preview app" --origin-header x-vercel-protection-bypass --quiet) &&
     qurl share "$CRID"
   ```

   If the URL is already published, publishing it again with
   `--origin-header` is refused and changes nothing: use `qurl origin-header set <CRID> x-vercel-protection-bypass`.

   Or use the
   [TypeScript SDK](https://github.com/layervai/qurl-typescript#protect-a-vercel-app):

   ```typescript
   const resource = await client.protectUrl('https://my-app.vercel.app', {
     name: 'Preview app',
     originHeader: {
       name: 'x-vercel-protection-bypass',
       value: process.env.VERCEL_AUTOMATION_BYPASS_SECRET!,
     },
   });
   const portal = await resource.createPortal({ validFor: '15m' });
   ```

   or the REST API: `POST /v1/resources` with
   `"origin_header": {"name": "x-vercel-protection-bypass", "value": "<secret>"}`.
3. Share the link (`qurl share` prints it; in the SDK it is `portal.link`).
   Requests through it reach the app; direct requests to the app's hostnames
   are refused by Vercel.

The secret is write-only: qURL shows only the header name
(`origin_header_name` in the API), never the value.

<!-- TODO(upstream-contract): Vercel plan availability of All Deployments and Protection Bypass for Automation; the qurl-router route cache TTL (60 s in production). -->

**Rotate or remove the secret.** qURL's gateways keep a resource's settings for
up to 60 seconds, so rotate in this order: add the new secret in Vercel, give
it to qURL, then remove the old secret in Vercel a few minutes later.

| | CLI | REST |
| --- | --- | --- |
| Rotate | `qurl origin-header set <CRID> x-vercel-protection-bypass` (reads the new secret like `publish`) | `PATCH /v1/resources/{id}` with a new `origin_header` |
| Remove | `qurl origin-header clear <CRID>` | `PATCH /v1/resources/{id}` with `"origin_header": null` |

In the REST paths, `{id}` is the CRID or the resource ID.

The same works for any origin that admits requests by one secret header, such
as an `Authorization` header for HTTP basic auth. An origin that needs two
headers, such as a Cloudflare Access service token, is not supported.

What this does and does not hide: the app is reachable only through qURL, but
Vercel's edge still answers on the public hostname, so the deployment's
existence is visible. A backend you run yourself can be fully hidden, answering
no one, by publishing it through qURL Connector instead.

## Choose how to share an app or file

A live preview, an internal API, and an uploaded report have different sharing requirements. Start with where the content should run and how the recipient should be authorized. qURL can connect these workflows through resource access links, while the publishing and file-upload components have their own setup and lifecycle.

| Approach | Where the app or content lives | Recipient access | Useful when |
| --- | --- | --- | --- |
| qURL local publishing | Your running app or HTTP file server, reached through the CLI's embedded Connector. | An issued access link, the resource's policy, and any app login. | A reviewer or agent needs temporary access to a particular local resource. |
| ngrok | Your running service behind an agent endpoint. | An endpoint URL with your configured Traffic Policy and app authentication. | You want a localhost endpoint for preview or integration testing. |
| Cloudflare Tunnel + Access | Your running origin connected through `cloudflared`. | The application's configured Access policies. | You want to manage application access through identities and groups. |
| Tailscale Serve | A service or files on a device in your tailnet. | Tailnet connectivity and access rules. | Your collaborators already use the private network. |
| S3 presigned URL | An object stored in an S3 bucket. | A signed URL for an operation, subject to its expiry and AWS policies. | Your artifact is in object storage and needs temporary download access. |
| Google Drive | A document or file stored in Drive. | Its configured viewer, commenter, editor, or link permissions. | Review and collaboration should continue through hosted document storage. |
| Vercel preview | A deployed application in a Preview environment. | A deployment URL and its configured protection. | Reviewers need a hosted build independent of your development machine. |

### qURL and ngrok for localhost sharing

Both tools can connect an app on your machine to remote users without inbound
port forwarding. The sharing workflow and access model are the useful points
to compare:

| Question | qURL local sharing | ngrok's documented localhost workflow |
| --- | --- | --- |
| What do I send? | An expiring access link for a published resource. | A public endpoint URL, which can be secured with Traffic Policy. |
| How is access controlled? | Resource identity, signed access grants, and the resource's link and session rules. The app can keep its own login. | Endpoint policies such as OAuth, OIDC, Basic Auth, and IP restrictions. |
| Does the origin need inbound port forwarding? | No; the Connector connects outbound. | No; the agent establishes an outbound tunnel. |

For private previews and temporary access to an internal app, qURL centers the
workflow on issuing access to a resource. ngrok also documents public endpoint
delivery, request inspection, and replay. Choose based on the access and
testing workflow you need. See [ngrok's localhost guide](https://ngrok.com/use-cases/share-localhost),
[ngrok security](https://ngrok.com/security), and the
[LayerV sharing FAQ](https://layerv.ai/faq/).

### Should I share the running app or deploy a preview?

For a teammate reviewing the app currently running on your laptop, qURL's [localhost quickstart](#share-a-localhost-web-app) publishes that service and then issues its access link. The app, host, and serving runtime must remain available. ngrok also connects to a running origin; using an outbound tunnel does not make either workflow a hosted deployment.

A [Vercel Preview deployment](https://vercel.com/docs/deployments/environments) gives reviewers a hosted version of the application. That is a useful choice when review should continue after your laptop goes offline or when you want to inspect a deployed build. It requires the application and environment to be configured for deployment. Use local sharing when the running development instance is the thing to review; use a hosted preview when a deployed version is the thing to review. Both need appropriate access controls.

### Should access follow an application identity or a private network?

[Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/) connects an origin outward without requiring a publicly routable origin IP. [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/choose-application-type/) adds application policies, including identity-provider groups and session controls. For an internal dashboard managed through an organization's identity system, that application-access model can be a good fit. Outbound origin connectivity is shared by Cloudflare Tunnel and qURL; it is not a unique reason to choose qURL.

[Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve) makes a service or files available within a tailnet, under its access rules. That fits collaborators who already have private-network connectivity. [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel) has a different audience: it makes the configured service reachable from the public internet. Check which mode you are choosing before treating a Tailscale URL as private.

With qURL, the CLI publishes an individual resource and issues access under its resource, link, and session policies. A browser recipient uses the returned link without installing a qURL SDK. The full link is an access credential; sending it to a named person or setting a label does not authenticate that person's identity. Retain the app's login where identity matters. Choose based on whether your workflow needs resource access links, identity-managed application access, or existing private-network membership.

### Should a file stay on the local host or be uploaded?

A qURL link to a local HTTP directory lets recipients read what that server exposes while the host remains available. It is useful for reviewing a current local output or static preview. Use a dedicated directory and the [file-sharing workflow](#share-files-and-documents). For selected PDF or image uploads, the [MCP tools](https://github.com/layervai/qurl-mcp#let-an-ai-agent-share-a-pdf-or-image) use a configured upload service; its format, expiry, and revocation limits differ from local serving. The SDK's link-issuing calls alone do not upload a file.

An [S3 presigned URL](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html) also provides temporary bearer access, scoped to an object and operation. For a download, the object must be in S3; your local machine does not serve that download. Its validity depends on the signing credentials and applicable policies. S3 checks expiry when a request starts, so a download already in progress can continue after URL expiry. Similarly, qURL link redemption and an admitted session have separate lifetimes. Expiring links are not an exclusive qURL capability, and expiry should not be described as erasing a downloaded copy.

[Google Drive sharing](https://support.google.com/drive/answer/2494822?hl=en) is useful when the document belongs in hosted storage with viewer, commenter, or editor permissions. Eligible work or school accounts can also set access expiration. Choose Drive for that document-sharing workflow, an S3 URL for an object-storage download, or qURL for access to a running resource or a supported qURL upload integration. These choices put the content in different places; wrapping a separate public URL does not restrict its original access path.

## Localhost and file-sharing questions

### Does sharing move my app to LayerV?

No. In the local workflow, the app runs on your host and the CLI's embedded
Connector carries access traffic. A sleeping laptop or stopped app cannot
serve the preview.

### Does a qURL make an existing public URL private?

Creating a qURL adds an access path. Close or restrict any separate public
route if access should be available only through qURL. For an origin that
can refuse requests without a secret header, such as a
[Vercel deployment](#protect-a-vercel-deployment), set an origin header so
qURL is the only path that carries it.

### Does the link's expiry end an open session?

Link expiry limits new redemption. An already admitted session has its own
lifetime. The quickstart requests both limits; the service enforces them.

### Is every link single-use, and does it replace application login?

Use limits depend on the link and issuing workflow. A link is an access
credential, so share it privately. It does not replace your app's login or
prove a recipient's identity merely because you sent it to a named person.

## Structure

```
apps/                Per-integration apps (released apps get independent release tracks)
  slack/             Slack Secure Access Agent — /qurl slash commands (Go)
  discord/           Discord app — one-time qURL links for files & locations (Node.js)
  chrome-extension/  Shared Chrome and Edge extension source (MV3)
  edge-extension/    Edge release metadata and store documents
  cli/               CLI — publish, share, and manage qURL resources by CRID (Go)
  teams/             Microsoft Teams Bot and OAuth integration (TypeScript)
origins/             Reusable origin images for qURL Connector-protected resources
  s3-static-connector/  Private S3 static site origin behind qURL Connector
shared/              Shared Go libraries used by the Go apps
  client/            qURL API client
  auth/              API key helpers
  observability/     OpenTelemetry setup
```

## Claude Code and Codex plugins

The qURL plugins live in their own repositories:
[layervai/claude-plugins](https://github.com/layervai/claude-plugins) for Claude
Code and [layervai/codex-plugins](https://github.com/layervai/codex-plugins) for
OpenAI Codex. Each bundles the qURL agent skill; none needs an account.

## SDKs & MCP server (separate repos)

Language SDKs and the qURL MCP server live in standalone repositories:

| Library | Install | Repo |
|---------|---------|------|
| Python SDK | `pip install qurl-python` | [layervai/qurl-python](https://github.com/layervai/qurl-python) |
| TypeScript SDK | `npm install @layervai/qurl` | [layervai/qurl-typescript](https://github.com/layervai/qurl-typescript) |
| Go SDK | `go get github.com/layervai/qurl-go/qurl` | [layervai/qurl-go](https://github.com/layervai/qurl-go) |
| MCP server | `npx @layervai/qurl-mcp` | [layervai/qurl-mcp](https://github.com/layervai/qurl-mcp) |

## Configuration

The Slack, Discord, and CLI apps connect to the qURL API:

- **Endpoint** — the qURL API is `https://api.layerv.ai`, set via `QURL_ENDPOINT`. Required for Slack; the CLI and Discord use it by default.
- **Authentication** — the CLI needs no account: the first command creates a restricted device identity. An existing account API key can still enroll a device once with `qurl login` or `QURL_API_KEY`; qurl does not store the account key. See [apps/cli/README.md](apps/cli/README.md#authentication).

The Chrome and Edge builds use the same extension source and upload to a qURL file server; see the [browser extension README](apps/chrome-extension/README.md) and [Edge release notes](apps/edge-extension/README.md).

## Slack Connector Onboarding

Onboarding is install-first: install the qURL Slack app, run `/qurl setup <email>`,
then an admin runs `/qurl-admin protect` to expose a resource in a channel and
anyone runs `/qurl get` to mint a one-time link.

See [apps/slack/README.md](apps/slack/README.md) for the full command reference
and onboarding walkthrough, and [apps/slack/docs/operating.md](apps/slack/docs/operating.md)
for deploying and operating the Secure Access Agent. See the
[Slack OAuth ingress runbook](docs/slack-oauth-ingress.md) for the trusted proxy
and source-IP rate-limit requirements.

## Development

```bash
# Install pre-commit hooks
pip install pre-commit && pre-commit install

# Run all checks for the Go apps, shared/, and the repo itself (fmt, vet, lint, test)
make check

# The Node.js suites are opt-in — run the one matching your change
# (make check-node runs all five, but that is five npm installs)
make check-discord

# Run all tests
go test ./...

# Run tests for a specific app
go test ./apps/slack/...

# Build Slack Lambda
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bootstrap ./apps/slack/cmd/
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for development workflow, PR requirements, and code conventions.

## Releases

This repo uses [Release Please](https://github.com/googleapis/release-please) in monorepo mode.
Each *released* app has an independent version track. A track is earned by cutting a semver
version stream that something downstream pins to — not by merely publishing an artifact.
`origins/s3-static-connector/` ships a container image but tags it only `:main` and `:<sha>`, and
`shared/` and `apps/teams/` ship nothing, so neither has a track:

- Commits scoped to an app bump only that app: `feat(slack): add thread replies` → `slack-v0.2.0`
- The CLI is the one component tagged **without** its prefix (`v0.2.0`, not `cli-v0.2.0`) so OSS
  GoReleaser can parse the tag — see the header of
  [`.github/workflows/release-please.yml`](.github/workflows/release-please.yml) before "normalizing" it
- Only commits touching an app's directory trigger its release; `shared/` changes ship with each
  app's next release
- Each released app gets its own `CHANGELOG.md` once its first release lands
- CLI release assets are keyless-signed (cosign/Sigstore) and ship per-archive SPDX SBOMs — the
  consumer verification recipe lives in [RELEASING.md](RELEASING.md)

## CI

Each app's workflow runs on every PR. A `changes` detector job inside it decides whether that
app's quality gates actually execute, and an always-reporting aggregate check — `slack / required`,
`discord / required`, `chrome-extension / required`, `edge-extension / required`,
`teams / required`, `cli / required`, `s3-static-connector / required`, `e2e / required`,
`shared / required` — summarizes the result. Branch protection requires those aggregates, never
the gates themselves. The full required-context set, and the rules for changing it, live in
[CONTRIBUTING.md](CONTRIBUTING.md#merge-result-checks) — keep this list in step with that one.

Path filtering deliberately lives in the detector rather than in `on: paths:`: a workflow skipped
by a trigger-level path filter never reports its checks at all, so a required aggregate would
block every PR that happens not to touch that app. The detector's filter is the source of truth
for which paths need validation, and `shared-test.yml` runs all Go app tests when `shared/`
is modified.

That pattern is itself under test. `internal/ciworkflows` reads every file in
`.github/workflows` and fails when a workflow grows a `required` aggregate with no registered
spec, leaves a quality gate out of `required.needs`, ships a verifier that treats a skipped gate
as a pass, or makes the contract check conditional. It also records every pull-request workflow's
intended `branches:` filter, so one recorded as deliberately narrow fails the moment it reports a
required context — including the nine aggregates, whose recorded filter is weighed against the
documented contexts rather than only against itself, so narrowing one cannot be laundered by
editing `requiredWorkflowSpecs` to match. This is the paths filter's trap inverted: a
workflow filtered off PRs stacked on a feature branch never registers its checks at all, and
protection guards only `main`, so the stacked PR reads green having run none of them
(#1183, #1185). Deleting the merged base does not recover the run: GitHub retargets the PR onto
`main`, but a base change arrives as the `edited` activity type, which no branch-filtered workflow
here takes, so the retarget re-runs nothing. The PR stalls on the check that never registered until
its next push (#1219). The package's own check — `Workflow Contract` — is unfiltered and reports
on every PR, because a check behind a paths filter cannot police the paths filters (#1081).

## License

[MIT](LICENSE) — Copyright (c) 2025-present LayerV, Inc.
