# qURL CLI

Publish an app running on your machine with one command:

```bash
qurl publish http://127.0.0.1:3000
```

qURL™ gives the app a permanent **CRID** you can give to recipients in chat,
documentation, or an agent prompt. `qurl share` and `qurl get` turn a CRID
into a short-lived access link using this device's identity. They work on the
resource owner's devices and, for a private resource, on the devices the
publisher allowed; any other device gets "not found".

[Publish localhost in 60 seconds](#publish-localhost-in-60-seconds) ·
[Agent setup](#let-a-coding-agent-share-your-app) ·
[Command reference](#commands) · [Scripting](#scripting-contract)

## Publish localhost in 60 seconds

### 1. Install the CLI

On macOS with Homebrew:

```bash
brew install layervai/tap/qurl
qurl version
```

On Windows, download the Windows `.zip` from the
[latest release](https://github.com/layervai/qurl-integrations/releases),
extract `qurl.exe`, add its directory to your user `PATH`, and run
`qurl version` in PowerShell.

Local lifecycle commands require qURL CLI 2.0.0 or newer. If the version is older,
update the tap and upgrade the CLI before continuing:

```bash
brew update
brew upgrade qurl
```

Using another package format? See [Install](#install).

### 2. Start your app, then publish it

The first `publish` or `share` shows the LayerV Terms notice on stderr.
With `-o json`, the result carries `terms_notice` instead; agents must relay
that notice to the user. It needs no prompt and keeps bare stdout unchanged,
including under `--quiet`. The private user state records the shown Terms
version (currently 2.0). A new version, or a reset state directory, shows it
again. If notice state is unavailable, the command still runs and the notice
can repeat. Text mode records the notice when stderr accepts it, even if a
later API call fails. A failed JSON result does not mark an unseen notice as shown.

No account, API key, or browser sign-in is required. The first command creates
and registers a device identity automatically. Keep its local state to keep
control of your resources. <!-- TODO(upstream-contract): qurl-service owns the anonymous resource and link caps. -->
Anonymous devices can publish up to three active
resources with links valid for at most 24 hours.

Keep your app running in one terminal. If you only want to try the flow, start
Python's built-in web server:

```bash
python3 -m http.server 3000 --bind 127.0.0.1
```

In a second terminal:

```bash
qurl publish http://127.0.0.1:3000
```

When the route is ready, qURL prints:

```text
Published

  Target:  http://127.0.0.1:3000
  Access:  private — only you and the people you allow can open it
  Status:  serving

CRID: <CRID>
```

The command exits after the route is serving. A per-user background daemon
keeps the share available and resumes it after login, sleep, wake, or a network
change. Run `qurl stop <CRID>` to turn it off and `qurl start <CRID>` to turn it
back on. Publishing the same target later reuses the same CRID.

Background lifecycle management is available on Linux, macOS, and Windows.
Linux uses the native systemd user manager. Use `--foreground` for CI or
debugging. When another program owns the daemon process, run it with
`qurl daemon run --supervision external` instead — see
[External supervision](#external-supervision).

### 3. Open or share it

`qurl get` uses this device's identity. On the machine that published the app,
open it with:

```bash
qurl get <CRID>
```

The app is private: your own devices can open it, and no other device can
until you allow it. To allow another device, or to publish a public resource
instead, see [Private CRIDs](#private-crids).

Your app still listens only on your machine. The CLI connects outward to qURL;
you do not need public DNS, a public IP, or custom Connector configuration.

Publishing a remote URL instead? `qurl publish https://api.example.com/reports --name "Reports API"`
prints its CRID and exits immediately.

Sharing a local app with qURL for the first time?
[Volunteer for a short pilot](https://github.com/layervai/qurl-integrations/discussions/2062)
and tell us where the steps were clear or where you got stuck.

### If the first run fails

| What you see | What to do |
|--------------|------------|
| `only HTTPS URLs are allowed` or no `start`, `stop`, `restart`, and `status` commands | You have the legacy CLI. Run `brew update`, `brew upgrade qurl`, and confirm `qurl version` reports 2.0.0 or newer. |
| Using a new device identity | Run `qurl account setup` to enable recovery |
| The key lacks `qurl:agent` | Add that scope in the dashboard, update your key file, and retry |
| The local app cannot be reached | Check it with `curl http://127.0.0.1:3000` and use the same URL with `qurl publish` |
| `This Connector needs its qURL platform assignment refreshed` | Upgrade qURL. Current releases refresh stale assignments automatically with bounded backoff; no approval flag is required. |
| The route is rejected or times out | Run the command once more; if it repeats, contact LayerV support |

For direct UDP access to qURL resources, use CLI 4.4.2 or later. The CLI
completes the server's cookie challenge automatically.

## Let a coding agent share your app

If you use the `skills` installer, you can add the existing public qURL skill
to your project. This installs the main instructions, not the qURL CLI, and
does not publish an app.
[Install the CLI](#install) first.

<!-- TODO(upstream-contract): skills 1.9.0 needs Node.js >=22.20 and supports public SKILL.md downloads plus project-local --agent/--copy installation. -->
This tested example needs Node.js 22.20 or later. The installer writes to
`.claude/skills/qurl` in the current project for Claude Code:

```bash
DISABLE_TELEMETRY=1 npx --yes skills@1.9.0 add https://layerv.ai/skills/qurl/SKILL.md \
  --agent claude-code --skill qurl --yes --copy
```

The URL follows the latest public skill, so later installs can receive updated
instructions. Review `.claude/skills/qurl/SKILL.md` before use. The skill explains
how to fetch its public reference files when needed; this single-file download
does not install them. Then ask your agent:

> Use the qURL skill to help me share a local app with one reviewer. Ask which
> app to share and get my approval before publishing it privately.

The `DISABLE_TELEMETRY=1` prefix disables the installer's telemetry and remote
audit requests. Remove it to use the installer's defaults. See the
[installer documentation](https://skills.sh/docs/cli)
for other agents and options. Installing a skill is not a successful share:
confirm that your intended reviewer can load the actual app.

## Install

**Homebrew** (macOS / Linux):

```bash
brew install layervai/tap/qurl
```

Homebrew also installs the man pages and the bash/zsh/fish completions
shipped in the release archive.

To verify Go dependencies in a source checkout, run `go mod verify` from the repository root.

**Install script** (macOS / Linux, no Homebrew or `sudo` needed):

```bash
curl -fsSL https://raw.githubusercontent.com/layervai/qurl-integrations/main/scripts/install.sh | sh
```

The script verifies the download against the release's `checksums.txt`.
It installs to `/usr/local/bin` when that is writable and otherwise to
`~/.local/bin`, printing a `PATH` hint if needed. It never runs `sudo`, so it
also works unattended for coding agents and CI. Set `INSTALL_DIR` to choose
the directory, or run the script with `sudo` for a system-wide install.

The CLI supports remote and local background qURL commands on macOS, Windows,
and Linux. Linux uses the native systemd user manager. Containers and sandboxes
often run without one; there, `qurl publish` says so and points to
`qurl publish <url> --foreground` or `qurl daemon run --supervision external`.

qURL refuses to keep its state or run its background job under a directory
other users can write to. With `umask 002` (the Ubuntu and Fedora default), a
`~/.local` or `~/bin` created by another tool can end up mode `0775`; the error
names the directory. Run `chmod go-w <directory>`, or set
`QURL_CONNECTOR_STATE_DIR` (or `XDG_STATE_HOME`) to a directory you own that
other users can't write to.

**Debian / RPM** — download the `.deb` or `.rpm` for your architecture from
the [latest release](https://github.com/layervai/qurl-integrations/releases)
and install it with `dpkg -i` / `rpm -i`.

**Windows** — download the Windows `.zip` for your architecture from the
[latest release](https://github.com/layervai/qurl-integrations/releases),
extract `qurl.exe`, and put its directory on your user `PATH`. The first local
`publish` or `start` installs an owner-only per-user Task Scheduler job. It
does not require administrator access or store an account API key.

**Prebuilt binaries** — download the archive for your OS and architecture
(`linux`, `darwin`, `windows` × `amd64`, `arm64`) from the
[releases page](https://github.com/layervai/qurl-integrations/releases),
extract it, and put the `qurl` binary on your `PATH`. The archive carries
the man pages and completion files alongside the binary.

Confirm the install:

```bash
qurl version
```

## Authentication

The CLI creates a registered device identity automatically for ordinary commands.
Account access is optional:

```bash
qurl account setup
```

On an SSH server, run `ssh -o ExitOnForwardFailure=yes -L 8765:127.0.0.1:8765 app@your-server` from your
computer, then `qurl account setup --headless` in that server session. Open the
printed URL in your computer's browser. Finish within 15 minutes. This uses the
same PKCE browser flow and loopback callback; it does not use a device code.
`account recover --headless` uses the same tunnel. Account tokens stay in memory.

Setup reports the linked `account_id`. `qurl whoami -o json` also reports it when
the service supports account identity echo. `qurl whoami` shows the linked email
when the service returns `account_email`; JSON retains both fields. The device
`owner_id` stays unchanged.
Choose the device in the dashboard's Protected Resources owner selector to manage
its existing resources. Account linking does not move resources or change CRIDs.

Commands that open device state, including `list` and `whoami`, create a device identity on first use.
`get <CRID>` manages access to your own resource; it is not a recipient link opener.

The browser first opens a local page with email-code and Google choices, plus
a password option for existing accounts. Credentials are entered only on
LayerV's secure sign-in page. Choose the same email address as your account.

Sign in through the browser to link the current resources to your account.
Existing resource IDs and links stay unchanged. On a new device, run
`QURL_CONNECTOR_STATE_DIR=~/.qurl-recovered qurl account recover` to regain management access.
Use an unused directory and keep existing device state intact. If the account has several
resource owners, select the owner with `--owner`. Recovery does not copy local
files or restart apps from the previous device. Keep the device state until
account linking completes. Recovery requires a linked account or a saved copy of the device state.

Existing account API keys remain supported through `qurl login` and environment
variables. Use a key with `qurl:agent` for explicit account enrollment.

There is deliberately no `--api-key` flag — command-line arguments leak into
shell history and process lists. `qurl login` reads it from a hidden prompt or
piped standard input. Scripts and CI can set `QURL_API_KEY` or
`QURL_API_KEY_FILE` for the same first bootstrap or for an explicit recovery.
Webhook and domain account automation also accept these sources when you explicitly
select `--api-key-auth`. This mode verifies a durable account key and its scopes.

`QURL_API_KEY_FILE` must be an exact absolute path. Its contents must be the
key bytes followed by one LF or CRLF line ending, with no BOM, spaces, or
second newline.
On Unix, the file must be owned by you, have mode `0400` or `0600`, and have
exactly one hard link. Create it with
`(umask 077; printf '%s\n' "$QURL_API_KEY" > "$path")`.

On Windows, `QURL_API_KEY_FILE` must name a file that is owned by the current
user and has a protected, owner-only ACL. PowerShell's normal CRLF line ending
is accepted. To write UTF-8 without a BOM:

```powershell
[IO.File]::WriteAllText($path, $key + "`n", [Text.UTF8Encoding]::new($false))
icacls.exe $path /setowner $env:USERNAME | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'Could not set the API-key file owner.' }
icacls.exe $path /inheritance:r /grant:r "${env:USERNAME}:(F)" '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'Could not protect the API-key file ACL.' }
```

Create a new file inside an owner-only temporary directory. Set its owner
explicitly: an elevated PowerShell process can create a file with a different
default owner. Remove the file immediately after `qurl login`.
The CLI rejects an inherited or broadly readable ACL with the exact failing
ACL condition. For most Windows CI jobs, use the one-command `QURL_API_KEY`
environment value instead; qurl consumes it only for enrollment and does not
store it.

The CLI validates the account key and uses it once to enroll a restricted
device identity. Only that device identity and its restricted credential enter
the owner-only local state directory. The account API key and one-time
enrollment credential remain in memory and are not stored by qurl. A warm
command reuses the device identity and does not read `QURL_API_KEY`.

If enrollment stops before it completes, run `qurl login` again with a key for
the same account. The CLI resumes enrollment with the saved device identity.
Keep the local state directory unchanged for this retry.

`qurl whoami` checks the registered device and shows its account.

Authenticated resource commands need the owner-only local state directory to
remain writable. `QURL_API_KEY` can bootstrap missing or explicitly rejected device
credentials, but it is not a steady-state bypass for that durable identity.
Each resource command verifies the saved device identity with the qURL
platform before it calls the resource API. If the platform cannot verify that
identity, read-only commands such as `qurl list` are unavailable too. An
account API key does not bypass this boundary.

One native state directory belongs to one account. To switch accounts, first
revoke the registered device key in the qURL dashboard. Then move or remove the
complete state directory and run `qurl login` with the other account. Do not
edit or delete individual state files; qurl rejects cross-account reuse and
prints the exact directory and device-key ID needed for this recovery.

This release requires CRID continuity and version 3 of the Connector resource
journal. It does not convert old journals or use the old protocol. Preserve
old state and finish unresolved operations with its matching binary before
replacing that environment. To start fresh, stop the daemon, revoke its device
key in the dashboard, move the complete state directory aside, then run
`qurl login` and publish again. Fresh publication creates new CRIDs. Do not
copy individual bindings or pending requests into the new state.

### Supervised installs

All commands that open device state, including `list`, `whoami`, and `get`, must
use the state's supervision mode. For an externally supervised namespace, set
`QURL_DAEMON_SUPERVISION=external` or pass `--supervision external`. A fresh
externally supervised namespace must first enroll with `login --anonymous` or
the enrollment-token login flow. Both require the sealed key-provider settings
below and preserve an existing external identity.

For account-free enrollment, invoke `qurl login --anonymous --supervision external
-o json` with the same sealed key provider and inherited descriptor. This form
refuses account API-key environment variables and `--enrollment-token-file`.
Its JSON result contains `owner_id`, `auth_type`, `device_key_id` when available,
and `device_enrolled: true`. Retain the complete state namespace and wrapping
key across launches; failure never authorizes deleting or replacing them.

Supervisors can use `qurl request METHOD /v1/... --supervision external -o json`
for the registered device's existing resource operations. It requires the same
sealed key provider as enrollment and refuses natively supervised namespaces and
account API-key configuration, so it never enrolls or recovers a device
implicitly. The selected sealed device authorizes this raw request directly:
there is no preliminary `/v1/me` call, local share-owner lookup, or identity cache.
The service checks that credential and resource ownership on the requested route;
login and publish still validate and bind the local share owner. Opening state may
maintain filesystem locks, but does not enroll, refresh, recover, or change shares.
For POST, PUT and PATCH, pipe an optional JSON body through stdin;
when there is no body, redirect stdin from the null device (`/dev/null`, or
`NUL` on Windows) rather than closing it, because a closed stdin is a read
error. The CLI sets no timeout, so impose a deadline on the process; it covers
both the stdin read and the HTTP call. GET and DELETE never read stdin. Responses have
`{status, headers, body}`; headers contain only `content-type`, `retry-after`
and `x-request-id`. Empty responses use `body: null`; non-JSON responses use a
string. HTTP failures also return this envelope with exit zero; local and
transport failures exit nonzero. Requests make one attempt. When retrying a
mutation, pass the same `--idempotency-key` (32–256 ASCII letters, digits,
hyphens or underscores; never on GET); it protects only routes where the qURL
service implements idempotency. Bodies are limited to 1 MiB including
surrounding whitespace. Absolute URLs and routes outside the registered-device
allowlist (mirrored locally from the SDK) are refused. Queries are supported
only for `GET /v1/resources` and `GET /v1/resources/{id}/qurls`; the CLI and the
SDK both reject queries on other routes. Response bodies also have a 1 MiB cap;
exceeding it returns a nonzero exit. Responses can carry capability material
such as newly minted qURL links; do not log stdout durably.

The allowed routes are `GET /v1/me`, `POST /v1/account/link`, `POST /v1/qurls`,
`GET` and `POST /v1/resources`, and for one resource: `GET`, `PATCH` and
`DELETE /v1/resources/{id}`; `GET` and `PUT .../sharing`;
`POST .../sharing/restart`; `POST .../share`; `GET` and `POST .../qurls`;
`PATCH` and `DELETE .../qurls/{id}`; `GET` and `DELETE .../sessions`; and
`DELETE .../sessions/{id}`. These operations require matching service-side
device authorization. The bridge only forwards the HTTP call: it does not
update this machine's share registry or reload the daemon, so use `qurl start`,
`qurl stop`, `qurl restart` and `qurl delete` for resources shared from this
machine rather than the `sharing` and resource `DELETE` routes. Sessions are
unpaginated, so a session list larger than the 1 MiB response cap fails; terminate all sessions to recover. API key
creation, account owner enumeration, billing, quota and usage are refused. So
are the routes for access requests and approved people: use `qurl requests`,
`qurl approve`, `qurl deny` and `qurl grants` for those.

For example, account linking uses `POST /v1/account/link` with
`{"account_token":"<account access token>"}` on stdin. Keep that token out of
argv, environment variables, logs and durable files. The device credential
stays inside the CLI. Before recording success, verify the returned `owner_id`
matches this device and `account_id` matches the intended account.

A program that runs the daemon itself (see
[External supervision](#external-supervision)) never hands qurl an account API
key. From its own signed-in session it mints a one-time enrollment token for
target `agent` through the qURL API — the same kind of token `qurl login`
mints for itself from an account key — writes it to a private file, and runs:

```bash
qurl login --enrollment-token-file /abs/path/to/token --supervision external
```

The command reads the file once, only while enrolling; a warm namespace never
opens it. It reads no account key from anywhere and refuses to run while
`QURL_API_KEY` or `QURL_API_KEY_FILE` holds a non-empty value (exit code 2).
Create the file in an owner-only directory and delete it on every exit path,
including failures. The path must be absolute and clean, and the file must be
a regular file — never a symlink — that you own, with exactly one hard link
and, on Unix, mode `0400` or `0600`. Windows requires a protected ACL granting
access only to your user, SYSTEM and Administrators, and refuses reparse points.
The file holds one non-empty token without whitespace, at
most 16 KiB, and at most one trailing line ending. This reader is stricter than the
projected-secret reader behind `qurl daemon run --enrollment-token-file` in
[headless deployments](#headless-deployments): links and group access are
never accepted.

A supervised install keeps its daemon state sealed rather than in plaintext.
The command requires `LAYERV_KEY_PROVIDER=local-key` and `LAYERV_LOCAL_KEY_FD`
naming an inherited descriptor (3 or higher): a pipe or connected local stream
socket that delivers exactly 32 key bytes and closes, so the wrapping key never
appears in arguments, the environment, or a file. Every `qurl` process the
supervisor runs against that state directory — `daemon run` and the lifecycle
commands included — inherits the same two settings, each with a descriptor of
its own. The sealed envelope (`agent_state.sealed.json`) and the plaintext one
(`agent_state.json`) never share a directory. With a sealing provider set
(anything but `file`), a directory that already holds plaintext state is
refused. Without it, a
directory sealed by `local-key` is refused, and the error names the
variable to set. Omitting the provider is an error for token-file login. Native
account-key enrollment uses the default [key storage](#key-storage): sealed to
the TPM where one is usable, otherwise plaintext. Switching providers
is therefore a fresh namespace, not an in-place migration. There is no flag for the provider; the supervisor that owns the key
sets the environment. The token-file reader and the inherited-descriptor key
transport are available on macOS and Linux.

An unusable token file also returns exit code 4. Correct the file and retry
with the same state directory; this error does not require a new namespace.
Use the error message to distinguish it from a wrong-kind device below.

The enrolled device must be owner-scoped. A token minted for target
`connector` enrolls a credential that native session operations refuse, so
`login` fails with exit code 4. By then the directory is already marked
externally supervised and holds a sealed envelope with the wrong-kind
credential, so it is left resumable but unusable: move it aside and enroll
into a fresh one. Retrying in place with a corrected token does not work. On
success the usual login document is printed; with `-o json` it carries
`device_key_id` next to `owner_id`, the two values a supervisor records.
`device_key_id` is omitted rather than empty when the account API reports no
key object.

## Configuration

Every setting resolves through the same precedence chain:

```
command-line flag > environment variable > profile/config file > built-in default
```

| Setting | Flag | Environment | Config key | Default |
|---------|------|-------------|------------|---------|
| API endpoint | `--endpoint` | `QURL_ENDPOINT` | `endpoint` | `https://api.layerv.ai` |
| Output format | `-o, --output` | `QURL_OUTPUT` | `output` | `text` |
| Color | `--color` | `QURL_COLOR` | `color` | `auto` |
| Connector ID | `--id` | `QURL_CONNECTOR_ID` | `connector_id` | Stable opaque ID for local `publish` |
| Session group mode | `--share-group-mode` (`daemon run`) | `QURL_SHARE_GROUP_MODE` | `share_group_mode` | `single` — see [Session group modes](#session-group-modes) |
| Daemon supervision | `--supervision` | `QURL_DAEMON_SUPERVISION` | `daemon_supervision` | `native` — see [External supervision](#external-supervision) |

Config files are YAML. The default file is `~/.config/qurl/config.yaml`; a
named profile lives at `~/.config/qurl/profiles/<name>.yaml` and is
selected with `--profile` or `QURL_PROFILE`. A missing file simply means
defaults apply. **Config files never hold secrets** — a file carrying an
`api_key` entry is rejected outright rather than silently honored.

`QURL_CONNECTOR_STATE_DIR` selects the durable state namespace for all
commands and `QURL_CONNECTOR_RUNTIME_DIR` (environment-only) selects the
directory that holds its control socket; see
[External supervision](#external-supervision).

`QURL_CLIENT_PRODUCT` (environment-only) lets a host app bundling the CLI
identify its product/version, for example `qurl-desktop/1.2.3`. Set it in the
environment that runs the CLI. Native background jobs carry
the validated value from installation, including an explicit empty value.
Setting a valid product or an explicit empty value changes or clears the
managed daemon on the next publish/start. An unset or invalid value preserves
a running native daemon's installed attribution.
External supervisors set it in their own daemon environment; CLI invocations
can name a different product without restarting that external daemon.
A terminal with no product variable can use the host app's running daemon
without replacing it. An explicit native product change replaces the job and
briefly restarts its desired-on shares.
It must be a single RFC 9110
`name/version` product with nonempty token-only parts, at most 64 bytes in
total, and not named `qurl-cli` (case-insensitive). Valid values prefix the User-Agent:
`qurl-desktop/1.2.3 qurl-cli/<version>`. Unset, empty, or invalid values leave
the CLI User-Agent unchanged; invalid values produce a one-line note only with
`--verbose`. Use only a product name and version, no user or device
identifiers. Only the CLI's own qURL API client sends it; the connector
runtime's own requests do not carry it.

Also honored: `QURL_DEPLOYMENT` (a sandbox or custom deployment settings file;
production settings are included in releases; environment-only, with no profile override), `NO_COLOR` (disables color while `--color` is `auto`), and
`QURL_BROWSER` / `BROWSER` (which browser `qurl get` opens). Pointing the
CLI at a plain-`http` endpoint on a non-local address warns that the key
would travel unencrypted; loopback endpoints are exempt.

### Key storage

The local agent state holds this device's credential and identity. When a new
state directory is created on a machine with a TPM 2.0 that `qurl` can use,
that state is sealed to the TPM (`agent_state.sealed.json`). Everywhere else,
the state is a plaintext owner-only file (`agent_state.json`). "Usable" means
the Linux kernel resource manager `/dev/tpmrm0`, which usually requires
membership in the `tss` group, or TPM Base Services on Windows. macOS has no
TPM. The check is made by the process that creates the directory, with that
process's groups: `qurl` run under `sudo -u`, in a container, or from a
session without `tss` creates plaintext state even where an interactive shell
would seal it. A TPM that is present but not responding (busy, starting, or
timing out) fails with exit code 11 instead of falling back to plaintext,
because the choice is permanent; retry, or set `LAYERV_KEY_PROVIDER=file`.

A TPM-sealed directory needs no environment to reopen, so the natively
supervised background job serves it as usual. It opens only on this machine's
TPM as it was when the state was sealed. A backup restored onto other
hardware, a VM clone or image, a TPM clear, or another system later taking
ownership of the TPM (most commonly Windows on a dual-boot machine) leaves it
unreadable, and the error says which. The recovery is to move the state
directory aside and enroll again, which creates a new device identity.
<!-- TODO(upstream-contract): "the error says which" relies on qurl-connector
pkg/agentstate's TPM unseal diagnostics. -->

Under native supervision `qurl` prints a one-time notice on stderr just
before it seals a new directory to the TPM. With `--quiet`, or under an
external supervisor (which normally sets the provider itself), the same
permanent choice is made without it; `qurl whoami` shows the result.

The background job must be able to reach the TPM too. On Linux a systemd user
manager keeps the groups it started with, so after adding yourself to `tss`,
log out fully (or reboot) before the first `qurl publish`; otherwise a
foreground command can seal state that the background job, still without
`tss`, cannot open. Its error then names the TPM.

Existing directories keep the
envelope they were created with and are never migrated in place. `qurl
whoami` shows which one this device uses (`Key storage:`, or `key_storage`
with `-o json`).

`LAYERV_KEY_PROVIDER` overrides that choice when a directory is created.
`file` keeps it plaintext even where a TPM is available, and `tpm` requires
the TPM: without a usable one it exits 3, and with one that is not responding
it exits 11. The other providers seal the state under a key held elsewhere. With
`local-key`, the 32-byte wrapping key arrives on the inherited descriptor
named by `LAYERV_LOCAL_KEY_FD`. Unix supervisors use an anonymous pipe or
socketpair. Windows supervisors use Node.js/libuv's inherited CRT pipe table.
There is deliberately no
flag: the supervisor that owns the key (for example qURL Desktop) sets the
environment. A namespace sealed by such a provider requires `--supervision
external`, because the background job `qurl` installs under native
supervision carries no environment and cannot inherit a key descriptor. Every
command that checks the namespace's supervision policy (`publish`, `start`,
`stop`, `restart`, `delete`, `login` and `daemon run`) therefore refuses that
namespace under native supervision with exit code 3, not only the commands
that would install a job. Read-only commands do not run that check and open
the sealed envelope normally.

A state directory holds exactly one envelope. `qurl` refuses a directory
sealed by an environment provider when that provider's variables are missing.
It also refuses a directory whose envelope conflicts with
`LAYERV_KEY_PROVIDER`: a plaintext directory with a sealing provider set, or a
sealed directory with `file` set. `file` over a plaintext directory is the
ordinary case and opens normally. Both refusals exit with code 3. Use a different state directory rather
than switching in place.

## Account API keys

Account key administration uses a fresh browser sign-in for each command. The
account token stays in memory. Listing requests read access; mutations also request
write access. Creating a key with `qurl:agent` or `qurl:keys` asks for that permission
explicitly in browser consent. Normal resource commands keep using this machine's
device identity. If your account has several owners, select one with `--owner`.
Without `--owner`, an account with several owners returns the available IDs and
makes no change.

```sh
qurl api-keys list --owner 'auth0|example' --output json
qurl api-keys create --owner 'auth0|example' --name 'CI reader' --scopes qurl:read --output json
qurl api-keys update key_Ab0123456789 --owner 'auth0|example' --name 'Build reader'
qurl api-keys revoke key_Ab0123456789 --owner 'auth0|example'
```

Creation prints the new secret in `api_key` for JSON, in the text result, or by
itself with `--quiet`. Keep that result in your secret store. Listing and renaming
never print a secret. A list is one bounded page; use `next_cursor` from JSON with
`--cursor` to read the next page. `--status all` includes revoked credentials and
unknown future credential kinds remain visible.

If creation or writing its result fails, the error gives an `--idempotency-key`.
Repeat the same name, scopes and owner with that key within 24 hours to recover
the original result. Changing the request under the same key is a conflict.
This command does not store the browser token or replace the device credential.

## Account webhooks

Webhook commands use a fresh browser sign-in by default. They manage subscriptions
owned by that account. Linked device-owner selection is not supported. Browser
tokens stay in memory. Browser reads request read access; writes also request
write access.

```sh
qurl webhooks events --output json
qurl webhooks list --limit 20 --output json
qurl webhooks create --url https://receiver.example/hook --events qurl.created,qurl.revoked --output json
qurl webhooks get wh_0123456789abcdef
qurl webhooks update wh_0123456789abcdef --description '' --status disabled
qurl webhooks deliveries wh_0123456789abcdef --limit 20 --output json
qurl webhooks rotate-secret wh_0123456789abcdef --output json
qurl webhooks delete wh_0123456789abcdef
```

Create and rotate-secret print the signing secret in `secret` for JSON, in the
text result, or alone with `--quiet`. Store it securely and configure your
receiver. Rotation immediately invalidates the old secret. Other commands omit
signing secrets. Delivery output also omits endpoint response bodies and error
text, which can contain secrets.

Writes make one HTTP attempt and do not send an idempotency key. After an
uncertain create, list your webhooks before another create. If the endpoint
exists but its secret is unavailable, explicitly rotate its secret. After an
uncertain rotation or failed secret output, explicitly rotate again and configure
the latest secret. Do not put these writes in an automatic retry loop.

Lists and deliveries return one page. Use JSON `next_cursor` with `--cursor` for
the next page. The event catalog is not a delivery guarantee. The API reference
currently marks `qurl.expired` and `resource.closed` as not yet delivered.

### Account automation

For webhook and domain automation, explicitly select `--api-key-auth` and supply
`QURL_API_KEY_FILE` or `QURL_API_KEY`. Prefer an owner-private key file. The CLI
checks `/v1/me` before the operation: the credential must be a durable account
API key with `qurl:read`, plus `qurl:write` for changes. Device, setup and unknown
credential kinds are refused. Invalid or missing explicit credentials do not
fall back to browser sign-in.

```sh
QURL_API_KEY_FILE=/run/secrets/qurl-account qurl webhooks list --api-key-auth --output json
QURL_API_KEY_FILE=/run/secrets/qurl-account qurl domains list --api-key-auth --output json
```

The mode never stores the account key or opens the machine's device identity.
Without `--api-key-auth`, these commands ignore account-key environment values
and use browser sign-in. The `api-keys` commands always require browser sign-in.

## Account custom domains

Domain commands use the same browser or explicit API-key account authority as
webhooks. They manage domains owned by that account. Registration requires an enterprise plan;
the API checks that entitlement. These commands print DNS instructions and never
change your DNS provider.

```sh
qurl domains list --limit 20 --output json
qurl domains add secure.example.com --output json
qurl domains get secure.example.com --output json
qurl domains verify secure.example.com --output json
qurl domains regenerate-token secure.example.com --output json
qurl domains delete secure.example.com
```

Configure the returned TXT, ACME CNAME and traffic-routing records at your DNS
provider. Verification checks DNS once; it does not wait for propagation. Exit
zero means the API returned the checks. Inspect `status` and each `verified`
value before using the domain. Quiet verification prints the reported status.
Other quiet domain commands print the normalized domain name. Missing optional
readiness remains unknown rather than false.

The verification token can expire. For a pending or failed domain, use
`regenerate-token`, replace the TXT record with the new value, and verify again.
The previous token is invalidated immediately. Writes make one HTTP attempt
without a replay key. If a write or its output is uncertain, use `domains get`
to inspect current state and read the latest token before another write.

Domain lists return one page. Use JSON `next_cursor` with `--cursor` for the next
page. DNS values and check errors are quoted in human output and preserved in
JSON. Browser tokens are never saved or substituted for this machine's device
credential.

## Commands

| Command | Description |
|---------|-------------|
| `qurl api-keys list/create/update/revoke` | Manage account credentials after a fresh browser sign-in |
| `qurl webhooks` | Manage account webhook subscriptions, signing secrets, and delivery metadata |
| `qurl domains` | Manage enterprise custom domains and inspect DNS verification |
| `qurl publish <target-url>` | Publish a remote URL or serve a local app, and get its CRID |
| `qurl share <CRID>` | Share a CRID as a short-lived access link |
| `qurl grants <CRID>` | Show or change the devices and people allowed to open a private resource |
| `qurl rules list`, `create`, `save`, `delete`, `sync`, `resolve` | Manage saved access rules; works locally before account linking |
| `qurl access <action> <CRID> [<decision-id>]` | Manage private consumer policies, invitations, and grants |
| `qurl requests [<CRID>]` | List access requests, or turn them on or off for a private resource |
| `qurl approve <CRID> <code>` | Approve one person's request for access to a private resource |
| `qurl deny <CRID> <device id>` | Refuse one person's request for access to a private resource |
| `qurl get <CRID>` | Fetch what a CRID points to: browser on a terminal, or download with `--file` |
| `qurl list` | List your active published resources |
| `qurl start <CRID>` | Turn on a previously published local share |
| `qurl stop <CRID>` | Turn off a local share without deleting it |
| `qurl restart <CRID>` | Rotate and restart a local share, or move it to a new loopback target with `--target` |
| `qurl status <CRID>` | Show desired and platform-observed sharing state |
| `qurl inspect <CRID>` | Inspect the same authoritative resource or sharing state |
| `qurl daemon run` | Run the local sharing daemon directly for headless or supervised use |
| `qurl delete <CRID>` | Delete a published resource |
| `qurl account setup` | Link this device to an account for recovery and other devices |
| `qurl account recover` | Restore account resource access on a new device |
| `qurl login` | Enroll this device with a one-time account key, from a supervisor's enrollment token file, or anonymously for a supervisor |
| `qurl whoami` | Show which account this registered device belongs to |
| `qurl publisher` | Show the publisher name shown with your CRIDs; `set <name>` and `clear` change it |
| `qurl origin-header set <CRID> <name>` | Set or rotate the secret header qURL adds to requests to a remote URL; `clear <CRID>` removes it |
| `qurl request METHOD PATH` | Make a device-authorized JSON request for a supervising app (see [Supervised installs](#supervised-installs)) |
| `qurl completion <shell>` | Generate shell completions (`bash`, `zsh`, `fish`, `powershell`) |
| `qurl version` | Print version information |

Run `qurl <command> --help` for the full help text; installed man pages
cover the same surface (`man qurl`, `man qurl-publish`, …).

Commands that take a CRID assess it locally first: a likely typo (bad
checksum, wrong alphabet) is warned about and still forwarded — the server
is the only authoritative validator. Sending a **test-environment CRID to
the production endpoint** is refused unless `--yes` is given; a production
CRID aimed at a non-production endpoint warns and proceeds.

### qurl daemon run

`qurl daemon run` runs the long-running sharing process in the foreground for
a headless deployment or for a program that supervises the daemon itself.
With no headless flags, it serves the local shares already stored under
`--state-dir`.

#### Headless deployments

Generated Docker, Kubernetes, and other headless deployment instructions can
also supply `--headless-config <share.yaml>`. This is a non-secret, read-only
version 2 YAML file for exactly one share. Use the generated file as-is; its
identifiers bind the deployment to that share.

The first start of a new state volume also requires
`--enrollment-token-file <path>`. This file contains a one-time enrollment
credential, not an account API key. It must be a read-only regular file or a
Kubernetes projected-secret link, and only its owner or the process's dedicated
group can read it. Keep the same file available until the first start finishes.
If bootstrap stops before registration finishes, retry with the same still-valid
one-time credential. In the next deployment revision, remove the flag but keep
the secret recoverable. Verify that the warm start connects, then remove the
secret mount and delete the one-time secret. A complete warm start does not read
or require that file.

#### External supervision

When another program — a desktop app, a service manager — owns the daemon
process instead of qURL's per-user background job, start the daemon with
`--supervision external` and run every lifecycle command against that state
directory with the same setting (flag `--supervision`, environment
`QURL_DAEMON_SUPERVISION`, config key `daemon_supervision`):

Use a dedicated, fresh state directory rather than the native default. Enroll
without an account using `qurl login --anonymous --supervision external -o json`,
or use the one-shot token file described in [Supervised installs](#supervised-installs),
then start the daemon. For each command below, the supervising process must
attach a fresh inherited key descriptor and set `LAYERV_KEY_PROVIDER` and
`LAYERV_LOCAL_KEY_FD` as described above. Exporting a descriptor number alone
does not supply the wrapping key:

```bash
# Each command also needs the provider settings and a fresh inherited key fd.
export QURL_CONNECTOR_STATE_DIR="$STATE_DIR"
export QURL_DAEMON_SUPERVISION=external
qurl login --enrollment-token-file "$TOKEN_FILE"
qurl daemon run # keep running under the supervisor
```

Once the daemon is running, lifecycle commands in another process use the same
state, supervision, and key-provider settings. A dedicated state directory
avoids marking the native default namespace by accident; use a different
directory to return to native supervision instead of deleting a marker beside durable credentials.

External supervision changes three things:

- Anonymous or token-file login marks the
  state directory as externally supervised (`runtime_mode.json`). It accepts
  only a directory that holds no natively managed state, and the mark is
  permanent. Starting the daemon before enrollment exits nonzero with
  `no durable account owner`; enroll first rather than retrying that startup.
- `publish`, `start`, and `restart` reload the running daemon and never
  install or replace a background job. When the daemon is not running they
  fail with exit code 11 and roll their own cloud change back, so the
  supervisor can start the daemon and retry.
- `publish`, `start`, `restart`, `stop`, `delete`, `login`, and `daemon run`
  refuse a state directory whose mark does not match their `--supervision`
  setting (exit code 3). A plain `qurl` command therefore never installs a
  background job over a supervised daemon, and a supervised command never
  adopts a natively managed directory. This check applies to the namespace,
  including commands for remote resources. Read-only sharing commands work
  either way, but can still enroll a device and write authentication state.

Private file origins can use a canonical `http+unix:///absolute/socket/path`
target on macOS and Linux (at most 100 path bytes). Windows accepts only
`http+npipe:///layerv-qurl-file-<64 lowercase hex profile SHA256>-<32 lowercase hex launch nonce>`,
which maps to the local `\\.\pipe\layerv-qurl-file-...` namespace. Each pipe
connection verifies that the server owner is the current Windows user before
sending bytes. Neither private transport falls back to TCP. Request-header
overlays still require a trusted TLS tunnel connection.
Use a stable explicit `--id` when publishing a Windows private origin: without
one (or another configured Connector ID), each new launch nonce derives a new
Connector ID, resource, and CRID.

Windows Desktop sharing remains disabled pending packaged-app qualification;
this prepares the CLI transport and does not enable that product feature.

To convert existing supervised file shares, first stop and verify the daemon
has exited, bind the private origin, then run:

```sh
qurl daemon retarget-local --supervision external -o json <<'JSON'
{"owner_id":"<account-owner>","connector_id_prefix":"qurl-file-","target":"http+unix:///absolute/socket/path"}
JSON
```

On Windows, supply the canonical `http+npipe` target to the same command.
Private Unix origins require Unix. Windows supports external enrollment with a
protected credential file and a wrapping key supplied through Node.js/libuv's
inherited pipe.

The Windows CI matrix tests the pinned Connector dependency with Node's inherited
key pipe, the protected one-shot token reader, cold registration from an empty
namespace, and reopening sealed device state after process restart. A wrong key
must fail without network access or a state change. Registration uses local
Hub/cell fixtures with public conformance replies. The draft-release production
journey separately requires the exact packaged CLI to pass supervised cold and
warm login against the real service before publication. Packaged Desktop
acceptance remains a separate requirement.

The command uses the normal profile/state-directory settings. It requires an
existing externally supervised namespace and matching durable owner, reserves
the daemon IPC endpoint and lifetime lock, and atomically retargets every saved
row matching the prefix, including stopped shares. It preserves resource IDs,
qURLs, desired state and serving epochs, makes no network requests, and returns
`{"changed":N}` (`0` on an unchanged retry or when the selected prefix has no rows).
Conversion durably reserves one private-origin prefix per namespace even when
`changed` is zero. Older CLI binaries then refuse this registry, and current
writers cannot publish or retarget that prefix back to TCP, even at a newer epoch.
The supervisor owns the exact prefix; it must use the same constant for publishing
and conversion. An owner-bound profile with no file shares is a valid empty set.
On Unix, the origin must be bound inside an owner-only (0700) directory controlled by
the supervisor, with ancestors other users cannot replace; do not use a socket
directly under a shared temporary directory. The supervisor owns the ancestor
boundary; publish, restart, and the daemon refuse a socket whose parent is not
an owned `0700` directory. The daemon withholds only that share and retries
after backoff. On Windows,
the CLI verifies the connected pipe's owner SID matches the current user before
sending bytes. The supervisor must require the per-launch proxy token on every
request, including local preview, and rotate the nonce when starting a new origin.
The Windows default pipe DACL is not owner-only; same-user malware and
administrators remain outside this isolation boundary. Conversion is offline
and may precede binding the origin, so it does not dial the target.
On Unix, set the same `QURL_CONNECTOR_RUNTIME_DIR` environment value for daemon startup
and conversion (including any value supplied through daemon run's hidden
`--runtime-dir` flag), so the IPC reservation also excludes older daemon binaries.
A live or ambiguous daemon at that endpoint blocks conversion. Start the daemon only after conversion succeeds. New daemon binaries
hold the lifetime lock before loading credentials, closing the startup race.

A supervisor enrolls the device once per state directory with the token-file
form of `qurl login` (see [Supervised installs](#supervised-installs)) and
then follows one lifecycle:

1. Start `qurl daemon run --state-dir "$STATE_DIR" --supervision external`
   and keep the process. On every process start, including warm and headless
   starts, the daemon holds its first reconcile for up to 30 seconds so that
   runtime state is restored before any route is served. After that bound
   it serves the stored shares on its own.
2. Release the first reconcile with `PUT /overlay` (below) or `POST /reload`
   on the control socket. Every lifecycle command sends a reload as well.
3. Poll `GET /status`. The document carries `job_version`, `pid`, `running`
   (resource ID to CRID for every route the session group manages, one
   waiting out a retry included), and `resources`, the same redacted
   per-share diagnostics `qurl inspect` shows; a route is serving only when
   its `resources` entry says so. `pid` is the daemon's
   own process ID, so a daemon the supervisor found running can be stopped
   like one it spawned. Older daemons can report `pid: 0`; treat zero as
   absent and never pass it to `kill`.
4. Stop the daemon with SIGTERM (or SIGINT). It stops its Connector session
   and exits with code 130. Stopping the daemon is a local act: it changes no
   sharing state, so the shares resume on the next start. `qurl stop <CRID>`
   is the opposite: it is cloud-first, turns the share off on the qURL
   platform, and the share stays off until `qurl start <CRID>`. Use it to turn
   a share off, never to pause the daemon.

The control socket is `<state dir>/daemon.sock` when that path fits the
platform's socket-address limit, otherwise an owner-only per-user directory
below `/tmp`.

The environment-only `QURL_CONNECTOR_RUNTIME_DIR` pins it: set to a short
absolute path — a relative path, the filesystem root, and a path whose socket
would exceed the platform limit are all rejected — and the daemon and every
`qurl` command resolve exactly `<dir>/daemon.sock`, which is what a host whose
state path is long, an app container for example, needs.

Name a directory qURL owns. Startup creates missing directories with mode
`0700`. An existing directory must be owned by the caller, must not be a
symlink, and must already have mode `0700`; startup rejects it otherwise
without changing its permissions. Use a separate directory for each state
namespace. New control requests identify their namespace and refuse a daemon
serving another one, before reloading it or replacing a native job.

After binding, the daemon saves its runtime directory in the owner-only
`daemon-runtime-dir.json` file in its state directory. A later command without
`QURL_CONNECTOR_RUNTIME_DIR` recovers that address, so a plain terminal can
reach a daemon started by Desktop. An explicit runtime directory still takes
precedence. An invalid or unsafe marker is an error; the command does not fall
back to another address and install a competing job. At startup, the namespace
owner can replace a corrupt regular marker; unsafe file types still fail.
This recovery requires
the daemon to have started with this CLI version. Older clients omit the new
namespace header and retain their existing control behavior; use this CLI
version for namespace isolation. A running native job at an unknown socket is
never replaced automatically. A native job that refuses its arguments reports
its ownership without opening routes, so the next start, restart, or publish
can replace it safely. Wait for startup, or restart the owning app
with the updated CLI. Commands wait up to three seconds for a starting native
job, and read its runtime hint again before deciding it is unreachable.

An older daemon using a pinned runtime directory needs an owner-controlled
stop before the updated CLI can install its replacement. This includes an
older binary holding a refused job without IPC, or a job at a moved socket.
`qurl restart` is a
resource command and cannot bypass this ownership check. Quit the app that
started a foreground daemon. For a native job, first inspect its arguments
in launchd, systemd, or Task Scheduler and confirm `--state-dir` names your
namespace. Then stop that exact job through the same service manager. Retry
`qurl start <resource>` or publish with the updated CLI. The stopped job can
be replaced; a running job with unverified ownership cannot.
A refused native job also keeps the namespace lease: foreground mode cannot
take over until that owner stops. Use a background start/publish to replace
a verified refused job, or stop its owner before foreground mode.

The saved runtime hint persists after shutdown or a reboot. A deleted runtime
directory is recreated by its owner. Unsetting the environment variable does
not clear the saved choice. To return to automatic address selection, stop the
verified owner, remove only `daemon-runtime-dir.json` from its state directory,
then start the owner again without an explicit runtime directory.

Windows named pipes have no length limit, so the pipe address ignores this
variable entirely: a value left in the environment there has no effect and is
not an error.

Upgrading from a release before 2.6 moves the derived fallback socket
(`/tmp/layerv-qurl-<uid>/<hash>.sock` becomes
`/tmp/qurl-<uid>-<hash>/daemon.sock`) and adds `pid` to the status document.
Stop the running daemon across an upgrade or a downgrade over that boundary:
a native background job replaces itself, but an externally supervised daemon
keeps listening on the old address until its supervisor restarts it, and a
client released before external supervision cannot decode `pid`. The old
`/tmp/layerv-qurl-<uid>/` directory is left behind and can be removed by hand.

The socket speaks HTTP. When it is in the state directory:

```bash
curl --unix-socket "$STATE_DIR/daemon.sock" http://localhost/status
curl --unix-socket "$STATE_DIR/daemon.sock" -X POST http://localhost/reload
```

All daemon routes verify the tunnel server certificate with the system trust
store and the hostname from authenticated NHP admission. The hosted deployment
uses `connect.layerv.ai` in production and the host from your deployment profile in Sandbox.
Certificate and key renewal does not require client updates. Runtime origin
headers are now available on the default per-user daemon without a CA file.

Upgrade note: deployments that previously accepted a self-signed or private-CA
tunnel certificate must now provide `--tunnel-ca-file`. Container images must
include system CA certificates unless a custom CA file is supplied.

<!-- TODO(upstream-contract): NHP infra owns the hosted tunnel domain names. -->

For a private CA, use `qurl daemon run --tunnel-ca-file
/etc/qurl/tunnel-ca.pem`. The PEM file must use an absolute path and replaces
the system CA certificates for that daemon. Use
`--tunnel-server-name <name>` only when the deployment requires a different
certificate identity, such as a server reached by IP address. Invalid trust
configuration fails before enrollment. These options do not provision a server
certificate.

<!-- TODO(upstream-contract): qurl-connector MaxGroupRoutes, header validation
limits, route re-registration, and session rotation/drain semantics. -->

`PUT /overlay` attaches request headers to routes at runtime. The body is
`{"route_request_headers": {"<connector_id>": {"Header-Name": "value"}}}`,
keyed by each share's Connector ID — a supervisor should publish with an
explicit `--id` so it knows this key. The daemon sends the headers over verified TLS to the tunnel server, which
adds them to requests for that share's local origin. The tunnel operator must
therefore be trusted with these credentials. The origin must reject missing
or invalid credentials. Each request replaces
the whole overlay: a route the body does not name loses its headers, and `{"route_request_headers": {}}` clears
it. A valid body is answered with 204. A body over 64 KiB, with unknown
fields, with more than 2,000 routes, with more than 16 headers or 1,024
name-and-value bytes for one route, or with an invalid, reserved, or
case-variant duplicate header name or an invalid value is answered with 400
and a fixed message that never echoes a header. All limits apply together;
larger route entries reduce the number that fits within 64 KiB.

Send secret overlay values from the supervisor process; do not put them in
shell arguments or history.

The overlay lives in process memory only: it is never written to disk, never
reported by `/status` or `qurl inspect`, never logged, and a restarted daemon
starts with an empty one — which is why step 2 pushes it before the first
reconcile. Stopping a share retains its headers until the next overlay
replacement. Republishing the same Connector ID reuses them; replace or clear
the entry before reusing that ID with different credentials. Changing a route's headers re-registers only that route on the
live session; its siblings are untouched. Re-registration may interrupt
in-flight requests. During renewal, a retired session can keep active requests
and their original headers until those requests finish or their original
authorization expires. A header update is not immediate revocation; remove the
route or stop the publisher to close its old work. See
[docs/session-groups.md](../../docs/session-groups.md#runtime-request-headers).

### Saved access rules

Access rules are named presets for future shares. They work before account
linking; `qurl rules sync` merges them with your linked account (`login`,
`account setup` and `account recover` also sync, uploading rules saved before
linking), and different edits to the same rule need
`qurl rules resolve <id-or-name> --use local|account` (until then no pending
edit is uploaded). A sync that stays local
exits 0; read the JSON `sync` field. Changing or deleting a rule never changes
existing shares.

```sh
qurl rules create Reviewers --mode review --approvals-last 7d
qurl publish http://127.0.0.1:3000 --rule Reviewers
qurl publish http://127.0.0.1:8080 --rule once
```

| Flag | Applies to | Values |
|------|------------|--------|
| `--expires-in` | public | `1m` to `30d` (required with any link limit) |
| `--once` (alias `--one-browser`) | public | only the first person to open the link gets in |
| `--stays-open-for` (alias `--session-length`) | public | `1s` to `24h` |
| `--approvals-last` | review, keys | `1d`, `7d`, `30d`, `90d` or `never` (default) |
| `--stripe-price` | contract | a Stripe price ID such as `price_123`; makes the rule People who pay |
| `--payment-access-seconds` | contract with `--stripe-price` | `0` (default, the resource lifetime) to `315360000`; subscriptions require `0` |

A paid rule saves `"payment": {"price_id": "price_123", "access_seconds": 0}`
(both members required, contract mode only) and never a Stripe account.
Sharing with it reads the account connected now, like `qurl payments account`,
and publishes the same payment policy as `--stripe-account`/`--stripe-price`,
including when you publish the same target again; if a different Stripe
account is connected by then, that publish fails as a conflict (exit 7)
without changing the item. With no connected account
it fails (exit 8) before publishing or changing access; run
`qurl payments connect`. If the account cannot be checked, such as while
payments are unavailable, it fails with exit 11.

```sh
qurl payments connect
qurl rules create Buyers --mode contract --contract buyers --stripe-price price_123
qurl publish http://127.0.0.1:3000 --rule Buyers
```

A public rule with link limits makes `publish` mint a temporary link (`Link:`,
JSON `link`) and keeps the limits for later `qurl share <CRID>` links on this
device. Link limits shape the links this device makes; they are not access
control, and the CRID still opens a public item. Approvals last is part of the resource policy and the service enforces
it. Publishing again to an existing item with a different access policy fails
without changing it. If this device has no saved limits for an existing public
item, an explicit rule saves its link limits and mints a link. This also recovers
a first publish whose response or local save was lost. Existing saved limits
and approval lifetimes are kept; when they differ from the requested rule,
JSON reports `"settings_differ": true`. A successfully minted limited link
explicitly reports `"settings_differ": false` when the requested settings apply.

When get, share, or republish confirms that the resource is tombstoned, the CLI
removes its saved link limits from this device. A missing or hidden resource
(404), an expired link, or a failed request keeps them. Limits for active
resources are never evicted to make room for another item.

If publication succeeds but a requested limited link cannot be created or
verified, `-o json` emits the confirmed `crid`, `resource_id`, `private` and
`found_existing` (when known), plus `settings_differ` and
`"error":"link_creation_failed"`, and exits non-zero. The IDs name the confirmed resource; there is no usable
link in this result. For local origins, link creation runs after serving starts; this result does not report serving status.
Keep checking the exit code; do not treat this document as a successful share.

Supervising apps call `qurl rules capabilities -o json` (offline), read and edit
with `rules list|save|delete|sync|resolve -o json` (`save` reads one rule from
`--file -` and needs `--version <local_version>`), and pass a complete rule on
standard input with `publish --rule-file -` or
`access configure <CRID> --rule-file - --version <policy_version>`.

### qurl publish

`qurl publish` handles both local apps and remote URLs:

| Target | What happens |
|--------|--------------|
| `http://127.0.0.1:3000` | qURL starts the background share, waits for serving, prints its CRID, and exits |
| `https://api.example.com/reports` | qURL registers the remote URL, prints its CRID, and exits |

Every new resource needs a public name, set with `--name` (one line, up to
100 characters). Recipients see it on the link page and in the passkey they
save, so it is public. A local app defaults to its Connector ID. In a terminal
only, it otherwise defaults to the name of the directory you run `qurl publish`
in, and the terminal shows `Name for a new resource: <name> (change with --name)`
first. A script without `--name` or a Connector ID sends no name: publishing an
existing app works, and creating one asks for `--name`. A remote URL has no
default, because its address may be private: an interactive terminal asks for
the name, and a script must pass `--name` to create a resource. Publishing a
target again needs no name and keeps the one it has; change it with
`qurl preview set <CRID> --name`.

#### Private consumer policies

On a deployment that supports consumer policies, choose private access with
`--access invite_only`, `email_capture`, `email_domain`, `review`, `keys`, or `contract`.
For a company mailbox domain, use `--access email_domain --email-domain example.com`.
The domain must be lowercase and exact: it does not include subdomains or other domains.
Consumers verify their mailbox before access.
Contract mode also needs `--contract <identifier>`. These flags cannot be
combined with `--public`, legacy access requests, or legacy device allowlists.
The reply must confirm `private: true` and the requested `consumer_access` policy.

For a share controlled only by the publisher:

```bash
qurl publish http://127.0.0.1:3000 --access invite_only -o json
qurl access invite <CRID> --email ana@example.com -o json
qurl access list_invitations <CRID> -o json
```

For everyone with a verified company mailbox:

```bash
qurl publish http://127.0.0.1:8080 --access email_domain --email-domain example.com -o json
```

To change an existing private resource, read its current policy version first:

```bash
qurl access configure <CRID> --mode email_domain --email-domain example.com --version <current-version>
```

Publishing the same origin again must confirm the same email domain; it never
silently changes an existing policy. Publishing a URL also does not close its
public origin. Keep the application private and remove alternate public routes.

An accepted email delivery is not proof that the recipient has enrolled.
The recipient must verify mailbox control and bind a credential. Invite-only
resources do not accept access requests from other consumers.

For review, list grants and approve only the verified mailbox that the
publisher authorized, using the returned decision ID and version:

```bash
qurl access list_grants <CRID> -o json
qurl access approve <CRID> <decision-id> --version <version> -o json
qurl access revoke_grant <CRID> <decision-id> --version <current-version> -o json
```

Email capture and review disclose the consumer's verified email to the
publisher; they are not anonymous access. Mailbox verification does not prove
legal identity. Contract grants use an opaque consumer reference. Without a
Stripe payment policy, approve contract access only from a trusted publisher
backend receipt and expiration; these commands do not verify payment.
The publisher backend can subscribe to `consumer.subscribed` webhooks.
If its notification is pending, repeat the same receipt, expiry and version.

Publish your app, then set a price on the returned CRID:

```bash
qurl payments setup <CRID> --price 5.00
```

Complete Stripe setup in your browser when prompted. qURL creates the price on
your Stripe account and prints the paid link. It uses the public CRID name for
checkout. Use `--name` to set a different name. This setup makes the CRID private.
Add `--interval month` or `--interval year` for a subscription. For a one-time
payment, `--payment-access-seconds` sets the access duration. Zero lasts for the
resource lifetime. Subscription access lasts for the paid invoice period.
LayerV verifies the payment and collects 3%, including on renewals.

If you already have a fixed Stripe price, you can use `--stripe-account` and
`--stripe-price` when publishing or configuring contract access.

Run `qurl payments account -o json` to check whether Stripe has enabled charges and payouts.
Adding payment with `qurl access configure` makes an existing public CRID private.
Removing payment keeps it private. Publishing the same target again does not
change its payment policy.

`qurl payments disconnect` stops every subscription from renewing, then removes
LayerV from the Stripe account. Buyers keep access until their paid period ends
and are not charged again. New purchases stop until you connect the same or a
different account. It asks first; scripts pass `--yes`. If it reports that it
did not finish, run it again: LayerV stays connected until every renewal has stopped. Scripts should read `outcome` in `-o json`: with `--yes` no status is read, so
`disconnected: true` only means nothing is connected any more, and
`released_revoked` means subscriptions must still be canceled in Stripe.

To charge pilot credits for a private URL, sign in with a publisher account in
the environment that serves the CRID. For Sandbox, run:

```sh
qurl --endpoint https://api.sandbox.example.test publish https://example.com/reports --name "Reports" --credit-price 2
qurl --endpoint https://api.sandbox.example.test access configure "$CRID" --credit-price 2
```

Set a whole number from 1 to 10 for one hour of access. The configure command
reads the current policy version. A price change creates a new policy version
and can end access granted under the old version. If the API reports that
session cleanup is pending, repeat the command with `--version` and the policy
version in the error.

`qurl access --help` lists all owner actions. Other policy and decision changes
require the current version. If session removal is pending, retry the exact removal and version;
report it as complete only when `session_cleanup` is `complete`. A policy
change uses `access configure` with the current policy version. If that update
returns a pending-session error, retry the same update. Do not invent a newer
version or fall back to public or legacy access.

<!-- TODO(upstream-contract): email backup follows qurl-service consumer access. -->
When consumer access is enabled, the hosted preview card offers
**Email me an access link** as a backup to passkeys, except for Stripe paid
contracts, which require a passkey. Publishers cannot disable the backup for
other policies. The recipient verifies the mailbox and consents to disclose it to
the publisher. Invitations, approval, entitlement, expiry, and revocation still
apply. Email-backed grants are separate from passkey-backed grants; first use
must pass the configured invitation, approval, or entitlement checks. Revoke
each grant separately. Later email logins reuse the email grant. Contract grant
replies still omit email.

#### Local apps

```bash
qurl publish http://127.0.0.1:3000
```

The CRID appears only after the route is ready. Once the daemon owns the
durable local share, temporary assignment, sleep/wake, and network failures
recover automatically without a customer approval step.

Restarting the same app on the same machine reuses its resource and CRID. Use
`--id` only when you want to choose the Connector ID yourself.
After `qurl delete`, you can reuse that ID to create a new resource with a new CRID.
Old links remain invalid. This also applies to IDs set through `QURL_CONNECTOR_ID`
or the profile's `connector_id`.

If publishing reports an identity conflict after deletion, repeat
`qurl delete <CRID> --yes` with the deleted resource's CRID, then publish again.
This retries the service's name release.
If you no longer have the deleted resource's CRID, publish with a different `--id`.

Local publishing accepts `http://localhost:<port>` and IPv4 or IPv6 loopback
addresses. It intentionally rejects HTTPS, paths, queries, fragments,
credentials, wildcard listeners, and localhost subdomains. These restrictions
keep the one-command path unambiguous. `--foreground` runs the same production
daemon engine in the current process for CI and debugging. Scripts can use
`--quiet` to read the full CRID on the first line; an item shared with link
limits adds its new link on a second line.

#### Streamlit widgets stay on the loading screen

<!-- TODO(upstream-contract): Streamlit origin checks, corsAllowedOrigins and log text verified on 1.67.0. -->

Streamlit 1.67.0 can serve its page through qURL but reject the widget WebSocket
because the browser's origin differs from the forwarded host. Check the Streamlit
log for `Rejecting WebSocket connection with disallowed Origin or Host header`.
A page load alone does not prove that widgets work.

After opening an authorized link, copy only the browser origin
(`https://q-<session>.qurl.site`, without a path or access link fragment).
Restart Streamlit with that exact origin as a temporary command-line setting:

```bash
streamlit run app.py --server.address=127.0.0.1 --server.corsAllowedOrigins=https://q-REPLACE-WITH-YOUR-SESSION.qurl.site
```

Replace the example with the origin shown in your browser, then reload that
same session. This keeps Streamlit bound to loopback and avoids storing a review
origin in a committed config file. Preserve any other trusted origins your app
requires. If a later link opens a different origin, restart with that origin;
restarting can reset active Streamlit session state. Do not allow all `qurl.site`
subdomains or disable CORS/XSRF protection to make the preview load.

With qURL CLI 4.4.3 and Streamlit 1.67.0, a browser link issued from an approved
device loaded the app and a button updated server-side session state with this
exact origin setting. The command-line option also passed an exact-origin
WebSocket handshake check and refused an unlisted origin. These checks did not
cover uploads, custom components, or older Streamlit versions. Device approval
and the browser link's limits still apply.

#### Remote URLs

```bash
qurl publish https://api.example.com/reports --name "Reports API"
```

Remote targets must use HTTP or HTTPS, include a host and valid port, and must
not contain embedded credentials. The CLI validates them before reading your
credential or making a network request.

| Flag | Description |
|------|-------------|
| `--name` | Public name recipients see, up to 100 characters. Configured non-production HTTPS profiles can use the homepage title or hostname. Local apps default to the Connector ID or directory name |
| `--public` | Let anyone who has the CRID open the resource. Without it the resource is private |
| `--allow-device-key <public-key>` | Allow a recipient's device to open the private resource (repeatable) |
| `--allow-requests` | Let people ask you for access to the private resource, also when the target is already published; you approve each person by a code they give you |
| `--description <text>` | Human-readable description stored with the resource |
| `--tag <tag>` | Tag stored with the resource (repeatable) |
| `--alias <name>` | Memorable handle stored with the resource |
| `--origin-header <name>` | Header qURL adds to every request it forwards to the target; the secret value is read from stdin or a hidden prompt, never from an argument |
| `--id <id>` | Connector ID for a local publish; local-only |

Description, tags, alias, and origin header apply only to remote resources. `--id` applies
only to a local publish. Mixing those options fails loudly instead of being
silently ignored.

#### Origin headers

An origin that admits only requests carrying a secret header, such as a
Vercel deployment with Deployment Protection, can be published so that qURL
adds the header to every request it forwards:

```bash
printf '%s' "$VERCEL_BYPASS_SECRET" | \
  qurl publish https://app.example.vercel.app --name App --origin-header x-vercel-protection-bypass
```

The value is a secret: it is read from standard input or typed at a hidden
prompt, never passed as an argument, and no command shows it again. Output
shows only the header name, in canonical form (`X-Vercel-Protection-Bypass`).
`Authorization` is allowed for basic or bearer origins and replaces the
visitor's own; headers qURL manages itself (`Host`, `Cookie`,
`X-Forwarded-*`, and the like) are refused.

Publishing a target again without `--origin-header` keeps the header it has.
Publishing it again with another header name or value (a new secret
included), or with a header for a target that has none, is refused and
changes nothing. Change it with `qurl origin-header set <CRID> <name>` (the
value again from stdin or a hidden prompt) and remove it with
`qurl origin-header clear <CRID>`; `qurl status <CRID>` shows its name. To
rotate without an outage, add the new secret at the origin first, then set it
in qURL, then remove the old secret from the origin a few minutes later: qURL
may keep sending the old value for about a minute.

#### Private or public

A resource is private unless you publish it with `--public`, for a local app
and for a remote URL alike. The text output says which it is in one row, and
`-o json` says it as `private`:

```text
  Access:  private — only you and the people you allow can open it
  Access:  public — anyone who has the CRID can open it
```

Privacy is set when a resource is first published and cannot be changed
afterwards. Publishing a target again reuses its resource, with the privacy it
has. A flag that asks for what that resource is not is refused with exit code
7 and prints nothing on stdout: `--allow-device-key` or `--allow-requests` for
a target that is published as public, `--public` for one that is private, and
`--allow-device-key` with a list other than the one the resource has. The
message says what to do: publish without that flag, change the allowed devices
with `qurl grants`, or delete the resource with `qurl delete <CRID>` and
publish again to get a new resource and a new CRID. `--allow-device-key` and
`--allow-requests` cannot be combined with `--public`. See
[Private CRIDs](#private-crids) for who can open each kind.

With `--allow-requests`, the output also says what to send to people who have
no qURL CLI and what happens next. See
[qurl requests, approve and deny](#qurl-requests-approve-and-deny).

`--allow-requests` also works for a target that is already published as a
private resource: the command turns access requests on for the resource it
finds, and says so in one line ("This target was already published. Access
requests are now on for it."), in the document in text mode and on stderr with
`-o json` and `--quiet`. If they cannot be turned on, the resource stays as it
was, private, and the command fails with the reason and the command that tries
again, `qurl requests <CRID> --on`, with the resource's CRID in it. For a
target that is already published as public it is the exit code 7 above.

**If you published with an earlier release.** Releases from before private
became the default published a public resource unless you asked for a private
one, and those resources are still public. `qurl publish` for such a target
with no privacy flag keeps working: it returns the existing resource, shows
the public `Access:` row, and warns you.

```text
Warning: this target was published as public before, and it stays public: anyone who has the CRID can open it. To make it private, delete it with `qurl delete <CRID>` and publish again; the new resource gets a new CRID.
```

The warning is part of the text output, and goes to stderr with `-o json` and
`--quiet`; JSON says `private: false` and `kept_public: true`. The resource
stays as it is until you delete it. A publish never turns a public resource
private, and it never makes a new public resource unless you pass `--public`.

In either mode, the CRID is last and alone on its line; `--quiet` prints the
CRID first, then any link minted with saved or rule link limits. Publishing the same target again does not create a duplicate while
its resource is active: the existing CRID is returned and the output says so.
JSON reports a known outcome as `found_existing: true` or `false`; if recovery
cannot prove which happened, it omits the field rather than guessing. Delete
the resource first if you intentionally want a new CRID.

### Move a local share

Use `qurl restart <CRID> --target http://127.0.0.1:4000` to move an existing
local share to a new loopback HTTP or platform-specific private origin. The destination must be reachable;
the old origin can already be stopped. The CRID and Connector ID stay the same.

| Flag | Description |
|------|-------------|
| `--target <url>` | Move the share to a loopback HTTP or platform-specific private origin |

The destination follows the [local publish rules](#local-apps) — a loopback
HTTP origin without path, query, fragment, or credentials; anything else is a
usage error (exit code 2) before any request is made — and it is the
destination that is preflighted, not the stored origin, which may already be
gone. The platform restart runs as usual, then the new target is stored
together with the serving epoch it returned in one registry write, so no
durable state pairs the old target with the new epoch or the new target with
the old one. The text and JSON documents (`target_url`) report the new target,
and `list` and `status` show the new `Target:` against the unchanged CRID.
`--target` also turns the share back on if it was off, the same way a plain
`restart` does. Without `--target`, `restart` is unchanged.

If the command fails after saving the new target, it keeps that target.
A failed daemon handoff attempts to stop the share; a readiness timeout leaves
it trying to start. Use `qurl inspect <CRID>` to check its state and target
before taking further action. A later `qurl start <CRID>` uses the saved target.

For a share published without `--id`, the default Connector ID remains based
on its original origin. Publishing that original origin again reuses the same
resource. Publishing the new origin without an explicit ID uses a different
identity. Use the share's existing `--id` when publishing it again by ID.

### qurl share

`qurl share <CRID>` mints a short-lived share link for the resource the
CRID names. Treat the minted link as a secret: it is a bearer credential.
The command uses this device's identity. It works on the resource owner's
devices and, for a private resource, on the devices the publisher allowed;
any other device gets "not found".
The link expires on its own; share again whenever you need a fresh one.

`share` also tells you who published the resource and when it was created:

```text
https://qurl.link/#…

  Publisher: "Acme Docs" — UNVERIFIED (self-declared name, not confirmed by LayerV)
  Created:   2026-03-01 (1d ago)
  Expires in 5m (single use)
```

The publisher name is whatever the publisher typed. A publisher is
`verified by LayerV` only when the service reports it as verified; otherwise it is
`UNVERIFIED`, and its name is a claim, not proof. A publisher that set no
name shows `no name provided`.
The name is always printed in quotes with unusual characters escaped.

When stdout is not a terminal the command prints the bare link on stdout,
ready to hand out or open, and one notice on stderr:

```text
Warning: UNVERIFIED publisher "Acme Docs" (self-declared name, not confirmed by LayerV). Created 2026-03-01.
```

`--quiet` prints only the link and no notice. `-o json` puts
`resource_created_at` and `publisher` in the document and prints no notice.
That date is when the resource was created, not when the link was minted.

The link opens in a browser. Passing it to a tool like curl fetches the
page that opens the link, not the content itself — to download content
from a script, use `qurl get <CRID> --file <path>`.

| Flag | Description |
|------|-------------|
| `--ttl <duration>` | Requested link lifetime in whole seconds (e.g. `5m`, `1h`). The service may grant less; a shorter grant is reported on stderr, never silent. Sub-second or negative values are refused rather than rounded. |
| `--session-duration <duration>` | Lifetime of each admitted session, e.g. `5m` or `1h`. Zero or omission uses the service default. The service enforces resource limits. |
| `--not-before <timestamp>` | Future start time for a scheduled link. Requires `--expires-at`. |
| `--expires-at <timestamp>` | End time for the link and active sessions. Requires `--not-before`. |
| `--one-time-use` | Allow one successful use of a scheduled link. Defaults to the saved rule or true. Use `--one-time-use=false` for a reusable scheduled link. |
| `--yes` | Proceed without confirmation, including sending a test CRID to production |

Use RFC 3339 timestamps at whole seconds for both scheduled link flags. An
early open shows the start time and does not consume a single-use link.
For a scheduled link, the effective expiry also ends active sessions. For
other links, the session duration controls when an active session ends.

Production share verification needs no extra settings. Sandbox and custom
deployments use the settings described under `qurl get`.
Before anything is printed, the CLI verifies the signed link against
the CRID you asked for; a mismatched answer is discarded and the command
exits with code 12 without printing a link.

### qurl grants

`qurl grants <CRID>` shows who can open a private resource besides its owner,
and changes that for the resource owner. There are two lists: the public keys
of the devices you allowed, and the people you approved after they asked for
access. With no flag it prints the resource with both lists and says whether
people can still ask; `-o json` has them as `allowed_device_keys`,
`approved_people` and `access_requests`.

The service sends the list of approved people with every resource, as an
empty list when nobody is approved. When an answer has no list at all, the
command says `not said` where the count would be, and never `none`: the
service did not say who is approved, which is not the same as nobody.
`-o json` then has no `approved_people` member.

```bash
qurl grants <CRID>
qurl grants <CRID> --add <public-key>
qurl grants <CRID> --add <public-key> --remove <other-public-key>
qurl grants <CRID> --remove <device id>
qurl grants <CRID> --clear
```

| Flag | Description |
|------|-------------|
| `--add <public-key>` | Allow a device (repeatable) |
| `--remove <public-key>` | Take a device off the list (repeatable) |
| `--remove <device id>` | Take an approved person's access away; the id has the form `xxxx-xxxx-xxxx-xxxx` (repeatable) |
| `--clear` | Take every public key off the list; approved people stay |
| `--yes` | Proceed without confirmation when a change is sent for a test CRID to production. Reading the list never needs it |

`--add` and `--remove` can be used in one command, which is applied as one
change. A public key that is already on the list, or already off it, is left
as it is, so a command can be repeated safely. Every change prints the
complete lists that result. The same public key cannot be given to both
flags, and `--clear` cannot be combined with either.

An approved person is shown with the name they typed, in quotes, the id of
their device, and when you approved them. The name proves nothing about who
they are. `--remove <device id>` takes that person's access away, for at most
256 people in one command.

The command reads the list first and checks every device id against it before
it takes any access away. A device id that is not on the list is an error
(exit code 5) and removes nothing, wherever it stands among the others, so a
mistyped id is never mistaken for access taken away. Then each person is
removed with a change of their own, before any change to public keys in the
same command.

From the first person removed on, every failure says exactly what happened:
from whom access was taken away, what failed, and who still has access as far
as the command knows. That holds for a removal that fails or finds nobody, for
a list that cannot be read again after the removals, and for a list that still
shows a person the service said it removed. Access that was taken away never
reads as "nothing was removed". A failure that says none of this came before
any access was taken away. `qurl grants <CRID>` shows who has access now.

A removal is reported as done only when the list the service sends afterwards
confirms it. The service sends the list of approved people with every
resource, as an empty list when nobody is approved. An answer without the list
means that the service did not say who is approved, and it is never read as
"nobody has access". After a removal, such an answer confirms nothing, and the
command says that the service answered each removal as made and that the
removal is not confirmed (exit code 10). It prints no lists. What it says next
depends on the answer the service gave before the removals. If the list was
there then, one answer left it out: the removal is not confirmed yet, and
`qurl grants <CRID>` shows who has access now. If the list was missing then
too, this service does not show who has access, so the removal cannot be
confirmed from here, and `qurl grants <CRID>` does not show it either.

The same holds when a command that also names public keys removes every person
and then fails to change the keys, or stops before it gets to them. The
command says from whom access was taken away, what failed and why, and the
command that makes the change to the public keys alone. Run that command to
finish: the first one, run again, would stop at the device ids that are
already off the list.

A list holds at most 256 devices. `--add` and `--remove` each take at most 256
public keys in one command, which is checked before anything is sent. The
limit on the list that results is the service's: it refuses a change that
would leave more than 256 devices, and the list stays as it was.

The command checks the service's answer before it reports a change: every
added key must be on the returned list, and no removed key may be. That check
covers the keys the command named, not the rest of the list. What keeps the
other grants in place is the request itself, which carries only the keys to
add and to remove and never the whole list, so it cannot replace it. An answer
that does not show the change fails the check with exit code 10 and nothing
on stdout. A service that cannot add or remove single grants yet answers that
way; `qurl grants <CRID>` then shows the list as it is.

When several changes to one resource arrive together, the service can answer
that this one lost to the others (exit code 11). Nothing was changed, and the
command does not send it again on its own: run it again.

Earlier releases replaced the complete list with
`qurl grants <CRID> --allow-device-key <public-key>`. That form is removed and
is now a usage error that names `--add`, so the command no longer sends a
list that replaces the grants it did not name. `qurl publish
--allow-device-key` still sets the first list when you publish.

### qurl requests, approve and deny

These commands share a private resource with people who have no qURL CLI.
`qurl request`, without the s, is another command: it makes one request for a
supervising app (see [Supervised installs](#supervised-installs)). Each of the
two names the other in its usage error.

1. Turn access requests on: publish with `--allow-requests`, whether or not
   the target is already published as a private resource, or run
   `qurl requests <CRID> --on`. The output says what to send to people: the
   resource's address, when this install knows the web address for its
   deployment, and otherwise the CRID.
2. A person opens it in a browser, sees who published the resource, and asks
   for access. They are shown a six-digit code and give it to you.
3. `qurl requests` lists who asked: the name each person typed and the id of
   their device. It never shows a code. When the person you mean to let in
   gives you their code, approve it with `qurl approve <CRID> <code>`. Refuse
   a request with `qurl deny <CRID> <device id>`.

The address and the CRID are safe to send to anyone: a private resource opens
only for you and the people you allow.

**Approve a code only when the person you mean to let in gave it to you
themselves, in a way you know it is them:** in person, on a call, or in a
conversation you already have with them. Anyone who has the address or the
CRID can ask for access and send you a code. A code shows only that it came
from the screen that asked, not who is at that screen. The name on a request
is typed by whoever asked and proves nothing: anyone can type any name. A
message that gives a name and a code tells you no more about who sent it than
the name alone.

The code is shown only to the person who asked. No qURL command shows it, in
any output mode. If a listing showed the codes, you, or an agent that runs
these commands for you, could approve straight from the list, and all the list
knows about a person is the name they typed. An agent that runs these commands
for you must approve only codes you passed on to it.

```bash
qurl publish https://wiki.example.com/team --name "Team wiki" --allow-requests
qurl requests                    # pending requests of all your resources
qurl requests <CRID>             # pending requests of one resource
qurl requests <CRID> --on        # let people ask; prints what to send them
qurl requests <CRID> --off       # stop new requests
qurl approve <CRID> 123456       # the code they gave you; also 123 456 and 123-456
qurl deny <CRID> <device id>     # the device id from the listing
qurl grants <CRID>               # who has access now
qurl grants <CRID> --remove <device id>
```

A listing shows, for each request, the name in quotes, the id of the person's
device, how long ago they asked, and when the request expires; the listing of
all resources also shows the CRID. It shows no code. It ends with one line
that says how a person is let in. In the listing of one resource, that line
has the resource's CRID in the command, where the sample below has `<CRID>`.

```text
NAME         DEVICE ID            REQUESTED  EXPIRES
"Ana Lopez"  abcd-efgh-2345-mnop  2m ago     in 58m

To let one of these people in, ask them for the six-digit code on their screen and run `qurl approve <CRID> <code>`; a name can be typed by anyone, and a code shows only that it came from the screen that asked, so approve a code only when the person you mean to let in gave it to you themselves, in a way you know it is them (in person, on a call, or in a conversation you already have with them).
```

The listing of all your resources is bounded, and it has no next page: the
service takes no cursor for it, so the command has none to pass. When there
may be more requests than it shows, it says so after the rows, and `-o json`
has `has_more: true`. List one resource with `qurl requests <CRID>` to see all
the requests for that resource. The listing of one resource holds at most 20
requests.

`qurl requests <CRID> --on` prints what to send to people only when the
service's answer says that the resource is private. If the answer says that
the resource is public, or does not say, the command fails (exit code 10) and
prints no address: access requests are for a private resource, and a public
one opens for anyone who has the CRID.

`qurl approve` prints who now has access and the command that takes it away
again. `qurl deny` removes the request and gives no access. It takes the
device id the listing shows, in the form `xxxx-xxxx-xxxx-xxxx`. It also takes
a six-digit code in the same place, for a request whose code you were given
and want to refuse. A code that is not pending counts toward the service's
limit on wrong codes: after 5 wrong codes for one resource within an hour, it
refuses every code for that resource for a time, in `qurl approve` too. A
denial by device id never counts, and is the usual way to refuse a request. A
request that is neither approved nor denied gives no access and expires by
itself. `--off` stops new requests and says how many approved people still
have access.

| Command | Flag | Description |
|---------|------|-------------|
| `requests` | `--on` | Let people ask for access to this private resource |
| `requests` | `--off` | Stop new requests for access to this resource |
| `requests --on`, `requests --off`, `approve`, `deny` | `--yes` | Proceed without confirmation when a change is sent for a test CRID to production. Listing requests never needs it |

A code that is not pending for the resource is exit code 5. The message says
that it may have expired, or been approved or denied already, and says nothing
about which codes are pending. A device id with no pending request gets the
same answer from `qurl deny`. A value that can never be a code, or for
`qurl deny` neither a device id nor a code, is refused before any request
(exit code 8). Access requests can be turned on only for a private resource.

The service limits wrong codes. After 5 wrong codes for one resource within an
hour, it answers `qurl approve`, and `qurl deny` with a code, with "too many
requests" (exit code 9) for a time, whatever the code, a right one included.
The command shows the service's message and how long to wait, and does not try
again by itself: another attempt could be one more wrong code. Ask the person
for the code on their screen. `qurl deny` with a device id is not limited.

With `--verbose`, the request line of an approval, and of a denial with a
code, shows `******` in place of the code. A device id is shown as it is.

A service that does not offer access requests yet answers every one of these
commands with "this service does not offer access requests yet" and exit code
11, never with a success, and prints nothing on stdout. That holds whichever
way such a service treats the setting it does not know: `requests <CRID> --on`
and `--off` get that message when it ignores the setting, and when it refuses
the request.

For `publish --allow-requests` the message also says what became of the
publish, and prints no CRID in either case. A service that ignores the setting
published the resource as private, without access requests: run the command
again without `--allow-requests` to see its CRID. A service that refuses the
setting published nothing: run the command again without `--allow-requests` to
publish the resource as private.

### qurl get

`qurl get <CRID>` mints a share link exactly like `qurl share`, with this
device's identity and the same access rule, verifies it, then opens or
downloads — nothing is ever acted on unverified:

- **On a terminal**, get prints the link with the publisher and creation
  date, exactly as `qurl share` does, then opens it in your browser (set
  `QURL_BROWSER` or `BROWSER` to choose which one).
- **With `--file <path>`** it downloads to that path instead. For links
  that need a browser to open, get asks the qURL platform for direct
  access and downloads the granted content — it never saves the
  in-browser page in place of your file. The download is atomic: bytes
  arrive in `<path>.part`, which becomes `<path>` only when the download
  completes. Existing files are never replaced unless `--force` is given,
  and an access link that expires mid-download is refreshed and retried
  once automatically.
- **With `--file -`** the raw bytes stream to stdout, clean for piping —
  gate pipelines on the exit status, since a mid-stream failure leaves
  already-written bytes behind.

Where the deployment offers it, a public resource can also be fetched on any
machine with only its CRID: no account and no setup. The deployment this
release ships does not offer it yet. Where it is offered, `get` asks for a
link this way first. On Linux and macOS a device that has an identity asks as
this device, so it can also get a link this way for a private resource it is
allowed to open. On other systems it asks with the CRID alone. A machine that
has an account key in its environment and no device identity yet asks first
too, with the CRID alone. Only when no link is given do these mint a share
link. On a machine with no device identity and no account key the answer is
final, and that machine creates no device identity. The three most common
answers when no link is given:

| Answer | Exit code | What it means |
|--------|-----------|---------------|
| not found | 5 | The CRID is mistyped, the resource was removed, or it is not open to this machine. |
| can't give a link right now | 11 | Nothing is wrong with the CRID. Try again later. |
| too many requests | 9 | Wait, then try again. |

Asking for a link this way has a cost. The service limits these requests for
each source address, so machines that reach the service from one shared
address use the same limit.

- A machine with no device identity and no account key sends one request for
  each link.
- A device that has an identity sends one request for a public resource. For
  any other CRID it sends up to two on Linux and macOS: when the first answer
  is "not found", it asks once more as this device. On other systems it sends
  one.
- A machine that has an account key and no device identity yet sends one
  request for each link before it mints a share link, and that request counts
  in the limit. For a resource it may share, that is one request more than it
  sent before `get` asked this way first.
- A download whose link expired before any content arrived asks again in the
  same way.

Asking first also costs time when the service does not answer. A device that
has an identity, and a machine that has an account key, wait up to 10 seconds
for the answer before they mint a share link. If no answer came in that time,
and the attempt to mint a share link ends in "not found", `get` asks once more
with the CRID alone and waits longer for that answer, as it did before it
asked this way first. So a slow service does not cost a link. That request
counts in the limit too.

When the limit is reached, a device that has an identity mints a share link,
as it does for every answer that is not a link, and so does a machine that has
an account key. That gives a link when this device may share the resource.
When it may not, the answer is "too many requests", as it is on a machine with
no device identity and no account key. Wait, then try again.

With `--session-duration`, `get` mints the share link first, as it did before,
because only a share link can carry that lifetime.

| Flag | Description |
|------|-------------|
| `--file <path>` | Download to this path instead of opening a browser (`-` = raw bytes to stdout) |
| `--force` | Allow `--file` to replace an existing file |
| `--session-duration <duration>` | Lifetime of each admitted session, e.g. `5m` or `1h`. Zero or omission uses the service default. The service enforces resource limits. |
| `--yes` | Proceed without confirmation, including sending a test CRID to production |

With `--file`, the publisher notice goes to stderr before the content is
fetched, so you see it before the download: ahead of the saved message for
`--file <path>`, and ahead of the bytes for `--file -`. `--quiet` omits it.
The publisher is `UNVERIFIED`, so decide whether to use the content on what
you know about the CRID's source, not on the name.

When stdout is not a terminal, get never opens a browser: pass `--file`,
or use `qurl share` if you only need the link. With `-o json`, get is a
machine asking for data, so browser mode and `--file -` are refused
loudly; `--file <path> -o json` downloads and emits the outcome document,
which includes `resource_created_at` (the resource's creation date, not the
link's) and `publisher`.

Releases include the production settings used by `share` and `get` to verify
the signed link and its CRID. Production needs no deployment file. For sandbox
or a custom deployment, set `QURL_DEPLOYMENT` to that deployment's settings file. Without usable settings, the command
fails with exit code 3 before printing a link, opening a browser, or downloading.
Direct or pre-signed URLs in share responses are rejected because they cannot
be checked against the advertised CRID.

### qurl list

`qurl list` prints one row per active resource published under your account.
Use `qurl list --status revoked` to see deleted resources, or pass
`--status active,revoked` to include both in scripts that need a full inventory.
An empty `--status` uses the API default. Text, JSON, and
`--quiet` all carry the full CRID. The text table can be wide because it does
not shorten identifiers or local targets.

| Flag | Description |
|------|-------------|
| `--limit <n>` | Maximum resources per page, 1–100 (default: service decides) |
| `--cursor <cursor>` | Continue from a previous page's cursor |
| `--status <status>` | Resource statuses to list: `active` (default), `revoked`, or `active,revoked` |
| `--type <kind>` | Only resources of this kind: `url` or `tunnel` |

When more results exist, text mode says so on stderr with the `--cursor`
value to pass next. See [JSON output](#json-output--o-json) for the
pagination contract scripts should follow.

`-o json` additionally carries each row's `type` and its publish-time
`description` and `tags` — the metadata `qurl publish --description` and
`--tag` set. Tunnel rows also carry `desired_state` and an explicit
`serving_epoch`, including epoch zero. The text table keeps publish metadata
out of its six operational columns. Scripts that recognize resources by the
label their publisher gave them read the JSON document:

```bash
cursor=""
while :; do
  if [ -n "$cursor" ]; then
    page=$(qurl list --status active -o json --cursor "$cursor")
  else
    page=$(qurl list --status active -o json)
  fi
  jq -r '.resources[] | select((.description // "") | test("safe to delete")) | .crid' <<<"$page"
  jq -e '.has_more' <<<"$page" >/dev/null || break
  cursor=$(jq -r '.next_cursor // empty' <<<"$page")
  [ -n "$cursor" ] || break
done
```

The loop is the point: a single `qurl list` call returns one page, so a
sweeper that reads only `.resources[]` from one invocation silently misses
everything behind `has_more`. `(.description // "")` matters too — the key is
absent on rows that carry no description, and `null | test(...)` is a jq
error, not a non-match.

`--status active` matters for a different reason: deleting a resource flips
its status rather than removing the row, so an unfiltered listing keeps
returning resources you have already deleted. Pass it on anything that walks
the whole listing.

### qurl delete

`qurl delete <CRID>` deletes a published resource. Deletion cannot be
undone: the CRID can no longer be shared, and republishing the same target
later mints a different CRID.

| Flag | Description |
|------|-------------|
| `--yes` | Skip the confirmation prompt (required when stdin is not a terminal) |

Interactive runs confirm first; scripts and pipelines must pass `--yes` —
without a terminal the command refuses rather than hanging. Deleting an
already-deleted resource succeeds idempotently and says so (JSON sets
`already_gone`).

### qurl start / stop / restart / status / inspect

Local shares are durable desired state, managed by their full CRID:

```bash
qurl stop <CRID>
qurl start <CRID>
qurl restart <CRID>
qurl status <CRID>
qurl inspect <CRID>
```

`stop` disables the cloud route first and then tells an already-running local
daemon to reconcile; it never starts the daemon. `start` is idempotent and
requires the saved local target to be reachable. `restart` re-registers just
that share on the Connector session under a fresh serving epoch, so a stale
session cannot keep serving it; the other shares are not disturbed. `status`
and `inspect` use the same authoritative view. Both work for remote resources
and include the local target only when this machine owns one. Both also show
the `Publisher` and `Created` rows that people who request a link are shown;
`qurl grants` prints the same rows. `start`, `stop`, and `restart` report the
change and print no publisher rows. All five return `publisher` and
`created_at` in `-o json`.

`restart --target <origin>` additionally moves the share to a different
loopback origin on this machine, keeping its CRID and links; see
[Move a local share](#move-a-local-share).

Custom deployments must support the current CLI resource-status API. The CLI
does not scan the full account inventory when one resource-status request
fails.

One daemon serves every local share on **one Connector session**: it knocks,
logs in, and holds one heartbeat stream once for the whole machine, then serves
each share as its own route on that session. A share can fail, restart, or be
added or removed on its own without touching the others, and the daemon still
recovers assignment, sleep/wake, and network failures automatically with
persisted bounded backoff — customers never need a refresh approval flag. One
machine serves up to 2000 local shares (see [Scale](#scale)). On macOS the
first local `publish` or `start` installs an owner-only LaunchAgent. On Windows
it installs a least-privilege per-user Task Scheduler job. The installed `qurl`
path survives normal upgrades, and a binary-version change reloads the resident
daemon deliberately. On macOS, replacement waits for the prior daemon to finish
its configured shutdown before it retries startup. If that shutdown times out,
retry the command to restore the background job.
Ordinary lifecycle commands reload desired state over an
owner-only local control channel without restarting healthy sibling shares.

<!-- TODO(upstream-contract): the grace mirrors qurl-connector groupControlRecoveryGrace. -->
If the tunnel control connection cannot restore its proxy table within 25
seconds, the daemon retires that session and requests fresh admission. Brief
connection losses can recover with the existing session.

### Scale

A single machine can publish up to 2000 local shares under one account. Every
share is one route on the daemon's single Connector session rather than its own
session, so the whole set costs one knock, one login, one authorization stream,
and one heartbeat stream — not one of each per share. Publishing, starting,
stopping, or restarting a share reconciles the live session in place: a new
share joins without a second knock, a stopped or deleted share is dropped, and
a restart re-registers only that share's route. See
[docs/session-groups.md](../../docs/session-groups.md) for the model and its
per-share failure isolation.

`qurl list` prints every full CRID. For locally registered tunnel rows it also
prints the canonical loopback target and durable desired state. The paged list
does not make one live API request per row, so its observed column is
`unknown`; use `qurl status <CRID>` for the authoritative `stopped`,
`connecting`, or `serving` observation. If the owner-only local registry is
unavailable, list omits local targets and emits one warning.

### Session group modes

The daemon has two ways of mapping local shares onto Connector sessions,
selected by the `QURL_SHARE_GROUP_MODE` setting (flag `--share-group-mode` on
`qurl daemon run`, config key `share_group_mode`):

| Mode | What it does | When to use it |
|------|--------------|----------------|
| `single` (default) | Every share is one route on **one** session: one knock, one login, one heartbeat stream for the whole machine. | The target model; use it whenever the platform authorizes every route of a Connector on one session. |
| `per-share` | Every share runs on **its own** session: one knock, one login, and one journal per share, rotated per share. | The compatibility mode for a platform that admits a session's routes only for the one resource that session was signed for. In `single` mode against such a platform, every share beyond the first is refused and shows as `retrying` / `platform_denied` in `qurl inspect`. |

Both modes keep the same lifecycle semantics — `publish` adds a share, `stop`
removes it, `restart` re-registers only that share, and a refused or
permanently denied share never disturbs its siblings — and the same `qurl
status` / `qurl inspect` output. `per-share` simply pays the per-session cost
for each share, so the per-owner platform budgets for sessions and heartbeat
streams cap it well below the [2000-share scale](#scale) of `single`; above
300 shares the daemon logs a warning so a retrying excess can be attributed
to that budget. Start-up in `per-share` mode admits the shares one after
another on the same shared admission path, so a large fleet takes roughly one
knock round-trip per share to come fully up.

The mode is part of the daemon's job definition. To switch a machine that is
already sharing, set the mode durably and run any command that installs the
job — `qurl start <CRID>`, `qurl restart <CRID>`, or `qurl publish` — which
replaces the resident daemon in the new mode, exactly as a version upgrade
would:

```bash
printf 'share_group_mode: per-share\n' >> ~/.config/qurl/config.yaml
qurl start <CRID>
```

Setting only the environment variable works the same way but lasts one
command: the next lifecycle command run without it resolves `single` again and
switches the daemon back. Put the setting in the config file for anything
durable. A headless `qurl daemon run` reads the same setting, or takes
`--share-group-mode` directly.

### qurl login / whoami

`qurl login` reads the account key from piped stdin or a hidden interactive
prompt — never as an argument — validates it, enrolls the registered device,
checks that the device belongs to the same account, and discards the account
key. `qurl whoami` checks the registered device and shows its account identity
and the device's public key (`device_public_key_b64` in `-o json`), plus which
[key storage](#key-storage) protects local state (`key_storage`), with no plan
or usage data. It never shows the device's private key or any part of an API
key secret: since 3.2.0 it no longer prints the key prefix (`lv_live_…`), and
`-o json` no longer has `api_key.key_prefix`; use `api_key.key_id` to identify
the key. `--quiet` prints just the owner id.

```bash
op read op://team/qurl/key | qurl login
qurl whoami -o json
```

A supervisor such as qURL Desktop can instead run
`qurl login --enrollment-token-file /absolute/path/to/token --supervision external -o json`.
It must supply a one-time token minted for `target=agent`, set
`LAYERV_KEY_PROVIDER=local-key`, and pass the 32-byte wrapping key through the
inherited descriptor named by `LAYERV_LOCAL_KEY_FD`. Do not set `QURL_API_KEY`
or `QURL_API_KEY_FILE` for this form. Token-file login is tested on macOS,
Linux, and Windows. Other platforms reject token-file login.

The token file must be an owner-owned regular file with one hard link and
mode `0400` or `0600` on Unix. Windows requires a protected ACL allowing only
the current user, SYSTEM and Administrators. The supervisor must finish writing
and close the file before invoking the CLI, which reads it only when enrollment
needs it. Remove the file after the command exits, including on failure.
An enrolled device can log in again with the same path after the file is
removed. Invalid command options return exit code 2; an unusable token file
returns 4; incompatible encrypted-state settings return 3. Correct a token
file error and retry with the same state directory. A namespace with a different
supervision mode returns 3; one bound to another account returns 7.
If the stored device credential is revoked, this form cannot recover it with
account-key authority: preserve the old state directory and enroll a new
namespace with a fresh token. Login JSON includes
`owner_id`, `auth_type`, `device_enrolled`, and `device_key_id` when the
service supplies a key ID.

### qurl publisher

`qurl publisher` shows the publisher profile people see with your CRIDs.
Anyone who requests a link with `qurl share` or `qurl get` is shown the name
you set here, or `no name provided` when you set none.

```bash
qurl publisher                    # show the current profile
qurl publisher set "Acme Docs"    # set or replace the name
qurl publisher clear              # remove the name
```

```text
Publisher: "Acme Docs" — UNVERIFIED (self-declared name, not confirmed by LayerV)
```

The name is optional and self-declared. Setting one does not confirm who you
are or request verification. The service decides the verification status;
the CLI shows a publisher as `verified by LayerV` only when the service reports it.

The same name appears on every CRID this device's owner publishes, including
ones already published, so people can tell those CRIDs come from the same
publisher.

<!-- TODO(upstream-contract): qurl-service owns the publisher naming rules. -->
A name is 1 to 64 characters: letters, digits, single spaces, and common
punctuation. It cannot spell "verified", "LayerV" or "qURL", even split by
spaces or punctuation. The service checks the name; a refused name exits
with code 8 and the reason on stderr.

`-o json` prints `{"publisher": {"name": "...", "verified": false}}`, with
`name` omitted when none is set. `--quiet` prints only the name, with any
non-printing characters escaped, and nothing when none is set.

### Supervised device credential recovery

A supervisor can repair a revoked device credential in its existing sealed
namespace:

```sh
qurl login --recovery-token-file /abs/path/to/capability --supervision external
```

The capability comes from a fresh same-owner sign-in;
this command does not mint an ordinary account API key or enroll a replacement
device. It uses the same private token-file and inherited wrapping-key descriptor
contract as supervised enrollment, requires an existing externally supervised
owner-scoped device, and is available on macOS and Linux. Windows rejects this
handoff before opening native state. Ordinary account-key login remains unchanged.

`qurl whoami --local -o json` reads only local public identity metadata without
contacting the API: `agent_id`, nullable `device_key_id`, `recovery_pending`, and
`recovery_issue_pending`. It requires the wrapping-key descriptor for sealed
state and does not assert current server authorization. Preserve the same
capability while `recovery_issue_pending` is true: replay must keep the secret
bound to the pending native Issue. A terminal authentication rejection uses exit
code 4; a new intentional sign-in may authorize a new attempt only after that
pending Issue has cleared. Successful recovery retains the login JSON identity
contract; human output identifies recovery rather than enrollment.

### qurl completion

`qurl completion <shell>` writes a completion script to stdout for
`bash`, `zsh`, `fish`, or `powershell`:

```bash
eval "$(qurl completion bash)"
qurl completion zsh > "${fpath[1]}/_qurl"
qurl completion fish > ~/.config/fish/completions/qurl.fish
```

Homebrew installs the bash/zsh/fish completions for you.

### qurl version

`qurl version` prints one line — `qurl version <version> (<os>/<arch>)` —
and its shape is a stable contract, so scripts may parse it
(`qurl version | awk '{print $3}'`).

If Go is installed, run `go version -m "$(command -v qurl)"` in a POSIX shell
to check the modules in the installed binary. The
`github.com/layervai/qurl-connector` entry shows the bundled Connector version.

`qurl version`, `qurl completion`, and `qurl help` deliberately read no
configuration, credentials, or network: a broken config file can never
brick shell startup or a version check.

A coding agent that uses qURL keeps a copy of the qURL agent skill in its
skills folder (`~/.claude/skills/qurl/SKILL.md` for Claude Code) and reads
that copy in every session, so the copy never updates by itself. When a
saved copy is older than the release works with, `qurl version`,
`qurl --version`, and `qurl publish` say so in one note on stderr, with the
command that replaces it. Stdout is unchanged, `--quiet` leaves the note
out, and nothing is said when no copy is saved. The CLI only reads the file:
it downloads nothing and changes nothing.

There is also a hidden maintenance command, `qurl docs [man|markdown] -d
<dir>`, which generates the man pages and markdown docs from the command
tree itself; release packaging runs it to produce the man pages shipped
in every archive.

## Global flags

| Flag | Description |
|------|-------------|
| `-o, --output text\|json` | Output format (JSON shapes are a stable contract) |
| `-q, --quiet` | Print only the primary value, one per line — for scripts |
| `--color auto\|always\|never` | Colorize output (`NO_COLOR` is honored) |
| `--endpoint <url>` | qURL API endpoint |
| `--profile <name>` | Configuration profile |
| `-v, --verbose` | Request diagnostics on stderr (credentials always redacted) |
| `--supervision native\|external` | Who runs the sharing daemon: qurl's per-user background job, or another program running `qurl daemon run` — see [External supervision](#external-supervision) |

## Scripting contract

- **stdout carries data, stderr carries everything else.** `qurl share`
  piped into another command prints the bare link and nothing more on
  stdout; notes, warnings, and confirmation prompts go to stderr.
- **`qurl share` and `qurl get --file` report the publisher on stderr** as
  one line: `Warning: UNVERIFIED publisher "<name>" (...)`. stdout is
  unchanged, so `link="$(qurl share <CRID>)"` still captures only the link.
  Do not parse that line: read `publisher` from `-o json`. Pass `--quiet`
  when a script requires an empty stderr.
- **`--quiet` prints only the primary value**, one per line: the CRID for
  `publish`, the link for `share`, full CRIDs for `list`, the
  destination path for a `get --file` download, the owner id for
  `whoami` and `login`, the publisher name for `publisher`, the device id
  for `requests <CRID>`, the CRID and the device id for `requests` with no
  argument, the device id or the code you gave for `deny`, the CRID for
  `requests --on` and `--off`, and the device id for `approve`. A listing
  that may be incomplete says so on stderr.
- **Verification is built in:** before printing anything, `qurl share`
  and `qurl get` check the service's answer against the CRID you asked
  for and discard mismatches (exit 12).

`publish -o json` always includes `private`: `true` unless the resource was
published with `--public`, or was already published as public and kept. In
that second case, a publish with no privacy flag that kept an existing public
resource, the document also has `kept_public: true`; the member is absent
otherwise. It is how a script tells that case from `--public` on an existing
resource, which has the same `private: false` and `found_existing: true`,
without reading stderr. `--quiet` prints only the CRID in both cases.

`list` and resource status JSON include `private` when known and an
`allowed_device_keys` array, including `[]` when no devices are allowed. The
text resource list includes a `PRIVATE` column. Grant changes show the
resulting complete device list in text and JSON output.

Access requests in `-o json`:

| Command | Members |
|---------|---------|
| `publish` | `access_requests` when the service's answer says whether people can ask; `resource_url`, the resource's address for people with no CLI, only when access requests are on and this install knows the web address for its deployment |
| `requests`, `requests <CRID>` | `requests`: an array, `[]` when there are none, of `name` (omitted when the person typed none), `name_verified` (always `false`), `device_id`, `requested_at`, `expires_at`, `crid`. No member holds a request's code. Beside it, `approval_rule`: always present, one sentence; and `has_more`: always present, `true` when there may be more requests than the listing shows. There is no cursor and no next page |
| `requests <CRID> --on`, `--off` | `crid`, `access_requests`, and `resource_url` under the same rule as `publish` |
| `approve` | `crid`, `approved` (`true`), `device_id`, `name`, `name_verified` (always `false`), `approved_at`, and `name_note`: always present, one sentence |
| `deny` | `crid`, `denied` (`true`), and what you named the request by: `device_id`, or `code` |
| `grants` | the resource document with `allowed_device_keys`; `approved_people` when the service's answer has the list (an array, `[]` when nobody is approved, of `name`, `name_verified`, `device_id`, `approved_at`); and `access_requests` when the service says. A missing `approved_people` means that the service did not say who is approved, never that nobody is |
| `grants --remove <device id>` that did not finish | `crid` and three arrays that are always present and together hold every device id the command named: `removed`, `not_found`, `not_removed`. `public_keys_changed` (`false`) when the command also named public keys and stopped before it reached that change, because a removal failed or the removals were not confirmed: the change comes after the removals, so it was not made. A key change that was reached and failed has no such member, and may have changed a key: `public_keys_command` without `public_keys_changed` beside it is that case. `public_keys_command` when every person was removed and the change to the public keys failed or was not reached: the command that makes that change alone |

A requester's `name` is that person's own text, exactly like a publisher's:
quote or escape it before showing it. It proves nothing about who asked.
`name_verified` is always present and always `false`.

Two members carry, for a reader of JSON, the sentences the text output has.
An agent that runs these commands reads JSON, so the rule it must follow is
in the document it reads:

- `approval_rule`, in both listings: "To let one of these people in, ask them
  for the six-digit code on their screen and run `qurl approve <CRID> <code>`;
  a name can be typed by anyone, and a code shows only that it came from the
  screen that asked, so approve a code only when the person you mean to let in
  gave it to you themselves, in a way you know it is them (in person, on a
  call, or in a conversation you already have with them)." It is one member
  beside `requests`, not one for each request, and it is there for an empty
  listing too. In the listing of one resource it has that resource's CRID in
  place of `<CRID>`.
- `name_note`, in the `approve` document: "The name was typed by the person
  who asked. Nobody checked it."

A removal that fails is the one failure that writes a document to stdout:
exit code 5 when a device id was not found, with the message on stderr as in
text mode. Read `removed` before deciding what to do next: the service
answered the removal of those people as made, whatever the exit code says. The
document is written for every failure from the first person removed on; a
failure with no document came before any access was taken away. When
`public_keys_command` is present, every person was removed and only the change
to the public keys is left: running that command finishes the job.

### Exit codes

Exit codes are stable. The meanings below mirror the CLI's single
exit-code authority in code (`apps/cli/internal/exitcode`):

| Code | Name | Meaning |
|-----:|------|---------|
| 0 | success | The command did what was asked. |
| 1 | general | An unclassified failure, including features not yet available in this build. |
| 2 | usage | The command line itself was wrong: flags, arguments, or missing confirmation. |
| 3 | configuration | Settings or profiles are invalid, or this CRID needs a newer CLI. |
| 4 | authentication | No credential, an implausible credential, or the service rejected the credential. |
| 5 | not found | The resource does not exist or is retired — revoked and tombstoned resources included; the stderr message distinguishes them. `share` and `get` also get this answer on a device that is neither the owner's nor allowed; the service does not say which. Also an access-request code or device id that is not pending for the resource, and a device id that is not among its approved people. |
| 6 | permission | The credential lacks permission for this operation. |
| 7 | conflict | The request conflicts with current state — including `--file` refusing to replace an existing destination without `--force`, and `publish` with a flag that asks for what the already published resource is not: the other privacy, or another list of allowed devices. |
| 8 | invalid input | An operand or request rejected as invalid (by the service, or locally for inputs that can never be valid). |
| 9 | rate limited | Still rate limited after the CLI's bounded automatic retries. |
| 10 | server error | The service failed or answered outside its contract — including a `publish` answer that does not confirm the privacy that was asked for, and a `grants` answer that does not show the change that was asked for. |
| 11 | unavailable | The service cannot be reached or is not serving this surface: HTTP 503, network failures, timeouts, and a service that does not offer access requests yet. Also a local TPM that is not responding. |
| 12 | verification failed | The response failed CRID-anchored verification. Nothing was printed — treat it as tampering, not transience. |
| 130 | interrupted | The foreground daemon or another command was canceled with Ctrl-C or SIGTERM. |

### JSON output (`-o json`)

Every command's `-o json` document uses field names owned by this repo —
a stable contract independent of upstream renames. Fields that only
sometimes apply (`found_existing`, `kept_public`, `already_gone`) are omitted
rather than emitted empty. Every resource result requires a verified `crid`.

For `qurl list`, **`has_more` — not `next_cursor` presence — is the
pagination terminator.** The service legitimately serves short and even
zero-item pages with `"has_more": true`, so consumers must keep following
`next_cursor` until `"has_more": false`; `has_more` is always emitted for
exactly that reason.

```bash
qurl list -o json | jq -r '.resources[].crid'
```

Where the publisher appears:

| Command | Text | `-o json` |
|---------|------|-----------|
| `share` | `Publisher` and `Created` rows on a terminal; one stderr notice when piped | `publisher`, `resource_created_at` |
| `get` | Same rows before the browser opens; one stderr notice before a `--file` download | `publisher`, `resource_created_at` (`--file <path>`) |
| `status`, `inspect`, `grants` | `Publisher` and `Created` rows | `publisher`, `created_at` |
| `publisher`, `publisher set`, `publisher clear` | `Publisher` row | `publisher` |
| `publish`, `list` | Not shown | `publisher`, `created_at` |
| `start`, `stop`, `restart` | Not shown | `publisher`, `created_at` |

```json
"resource_created_at": "2026-03-01T00:00:00Z",
"publisher": { "name": "Acme Docs", "verified": false }
```

`verified` is always present and carries the service's verification status.
Setting a publisher name cannot set it to `true`. `name` is omitted when the
publisher set none.

The resource's creation date has two keys. `share` and `get --file` describe
a minted link, so they name it `resource_created_at`: it is the resource's
creation date, not the link's. `publish`, `status`, `inspect`, `grants`,
`start`, `stop`, `restart`, and `list` rows describe the resource itself and
use `created_at`. Either key is omitted when the service did not report the
date.

A name is the publisher's own text: quote or escape it before showing it, and
never show it without its `verified` status. An agent that acts for a person
must tell that person whether the service reports the publisher as verified
or unverified.

```bash
qurl share <CRID> -o json | jq '{link: .qurl, publisher: .publisher}'
```

Account setup and recovery return `owner_id` and `status` (`linked` or
`recovered`) with `-o json`. With `--quiet`, they print only the owner ID.

### Optional passkeys for email access

For `email_capture`, `email_domain`, `invite_only` and `review`, recipients verify
their email first. They can continue without a passkey or choose to save one.
Domain, invitation and review checks still apply.

Use `--require-passkey` when the application needs it:

```bash
qurl publish https://example.com/app --name "Team app" \
  --access email_domain --email-domain example.com --require-passkey
qurl rules create "Team access" --mode email_domain \
  --email-domain example.com --require-passkey
qurl access configure <CRID> --mode email_domain \
  --email-domain example.com --version 3 --require-passkey=false
```

The last command makes passkey setup optional again; pass the current policy
version with `--version`. When editing an existing email policy without a saved
rule, omitting this flag keeps its current passkey requirement. A saved rule
replaces the policy with that rule. Changing the policy ends existing grants,
including passkey grants; recipients must enroll again.
Inspect with `qurl inspect <CRID> -o json` to check `consumer_access.require_passkey`.
An omitted or false value permits email-only access. The server enforces true,
including for older clients. This needs a service that supports the field.

### Private CRIDs

A resource is private unless you publish it with `--public`
(`qurl publish <target-url> --public`). A private resource is limited to its
owner and the devices allowed with `--allow-device-key <public-key>`. This
works for remote URLs and local apps. Earlier releases published a public
resource unless `--private` was given; that flag is still accepted and asks
for what a publish does anyway, except that it is refused for a target that is
already published as public. A resource those releases published is still
public, and `qurl publish` with no privacy flag keeps it and says so; see
[Private or public](#private-or-public).

`qurl share <CRID>` and `qurl get <CRID>` use this device's identity, so an
allowed device needs no LayerV account or browser login. They work on the
resource owner's devices and, for a private resource, on the devices the
publisher allowed; any other device gets "not found". To be allowed on a
private resource, a recipient sends the publisher their device's public key
from `qurl whoami -o json`.

Where the deployment offers it, a public resource can also be opened by anyone
who has its CRID. The deployment this release ships does not offer it yet. See
[`qurl get`](#qurl-get) for how that works.

Read the current list with `qurl grants <CRID>`. With `-o json` it is
`allowed_device_keys`, an empty array when there are no grants. The publisher
allows a device, or takes one off the list, without touching the others:

```sh
qurl grants <CRID> --add <public-key>
qurl grants <CRID> --remove <public-key>
qurl grants <CRID> --clear
```

<!-- TODO(upstream-contract): keep the grant limit and key encoding in sync with qurl-service. -->
`--clear` removes all device grants. The list accepts up to 256 canonical
X25519 public keys. Privacy is set at creation; a retry cannot change it.
Device grants have no effect on a public resource.
Removing a device stops new link requests. Previously issued links retain
their expiry and revocation rules.

A device key is for a recipient who runs the qURL CLI. For people who do not,
turn on access requests and approve each person by the code they give you:
see [qurl requests, approve and deny](#qurl-requests-approve-and-deny).

### CRID preview metadata

Each CRID has its own optional description and up to four media items. Description
is public preview text, separate from private owner notes. The name is
public and required, with a limit of 100 characters: `qurl publish` sets it,
and `--name` changes it but cannot remove it. Omitted text fields stay
unchanged; an empty `--description` removes the description. Media needs a verified
publisher. Use the same registered device identity as other publisher commands:

```sh
qurl preview get "$CRID"
qurl preview set "$CRID" --name "API guide" --description "A guide to our API"
qurl preview upload "$CRID" ./demo.gif --alt "The API in use"
qurl preview upload "$CRID" ./new-demo.mp4 --alt "Updated demo" --replace "$MEDIA_ID"
qurl preview remove "$CRID" "$MEDIA_ID"
qurl preview clear "$CRID"
```

`clear` removes description and media and cancels pending uploads; the name stays. Upload streams
directly to private storage without the API credential. Processing is asynchronous;
read `preview get` again to check it. A failed replacement keeps the current item.

In text mode, `--quiet` keeps its existing description-only output; use
`-o json` to read the name in scripts.
Limits: description 500 characters; still images 10 MB; GIF/video 25 MB and 15
seconds. GIFs become silent video clips. Viewers load one small still first, with
video only after Play. Use `-o json` for structured revision, media and job state.
A revision conflict never retries automatically. The API owns verification and
all limits. Supervisors may also GET/PATCH `/v1/resources/{id}/preview` and POST
`/v1/resources/{id}/preview/uploads` through the existing `qurl request` command.

### Access codes

`qurl access-codes` requires a system-tier account for management. The account
must own the resource. Browser sign-in is the default. For automation, select
`--api-key-auth` with an explicit durable account key in `QURL_API_KEY_FILE` or
`QURL_API_KEY`. List requires `qurl:read`; create and delete also require
`qurl:write`. Device credentials and linked-device owner selection are not used.

```sh
qurl access-codes create RESOURCE --name "Build preview" --max-uses 1 -o json
qurl access-codes list --limit 20 -o json
qurl access-codes list --limit 20 --cursor OPAQUE_NEXT_CURSOR -o json
qurl access-codes delete acd_EXAMPLE_ID
qurl access-codes redeem
```

RESOURCE is a public resource key or CRID. `--expires-at` accepts a future
RFC3339 timestamp. `--max-uses 0` means unlimited use. Create prints the secret
once; keep stdout secure. Quiet create prints only that secret. Lists contain
metadata and never the secret. `delete` revokes the nonsecret `acd_` ID.

Redeem reads the `ac_` secret from stdin or a hidden terminal prompt. Never put
the secret in argv or a shell command literal. A secret-manager pipe is suitable.
Redemption sends no account credential, waits until three seconds have passed
since input began, then prints the returned HTTPS link. It does not open the
link. This measured delay meets the service input-timing rule.

Writes and redemption make one request. If creation or output fails, list the
records, identify the known unused record, and revoke its ID before creating
another. The CLI cannot recover the secret or safely guess which code to revoke.
An uncertain redemption can have consumed a use; do not retry automatically.
Ask the code owner for help if no link reached stdout.

Pagination requires the producer account-page change (qurl-service #2021).
Creation also requires that change's full-fleet exclusion of one-time codes from
shared response replay. Local HTTP tests are not a Sandbox account journey.

### Batch URL creation

`qurl batch create --file batch.json -o json` sends up to 100 URL-create items
in one account request. Omit `--file` or use `--file -` to read stdin. Input is
limited to 1 MiB. Use fresh browser sign-in by default. For automation, select
`--api-key-auth` with an explicit durable account key and `qurl:read,qurl:write`.
The batch API denies device credentials; the CLI does not open a saved device.
Use the exact lowercase API field names. Mixed-case aliases and Unicode
spellings are rejected before sign-in so they cannot replace another field.

```json
{"items":[
  {"target_url":"https://app.example.com","expires_in":"1h"},
  {"target_url":"https://other.example.com","one_time_use":false,"max_sessions":0}
]}
```

Each item uses the public URL-create fields: `target_url`, optional `type: url`,
`private`, `expires_in`, `one_time_use`, `max_sessions`, `session_duration`,
`access_policy`, `label`, and `custom_domain`. Unknown item fields, duplicate
fields and explicit nulls fail before sign-in. The service validates nested
access policy, duration, plan limits and custom-domain ownership. Omitted
privacy creates new resources as private and keeps an existing resource's
privacy. Explicit false and zero values are preserved.

The command sends one HTTP request, without automatic split, retry or generic
response-cache replay. It returns every indexed result in input order. Any
failed item gives a nonzero exit status, including a mixed 207 response or an
all-failed 400 response. JSON stdout retains all results on those failures.
Quiet stdout contains only successful links; failed-item details go to stderr.
Keep stdout secure: successful results contain access links.

Do not recreate successful items when a batch partly fails. Read each failed
item's code and message before a new request. An unknown result or failed
stdout can mean that links were created. Inspect the account's resources and
links before retrying the whole batch. Local fixture tests do not prove the
real Sandbox account journey.
### A local publish that fails after creation

If local setup fails after the API confirms a resource, `qurl publish -o json`
keeps its nonzero exit and prints one recovery receipt. It contains `crid`,
`resource_id`, `error: "publication_setup_failed"`, the confirmed `private`
setting, `settings_differ`, and `found_existing` when the service knows it.
It contains no share link or successful serving status. Check the exit code
before treating any publish output as success. Text and quiet modes keep stdout
empty and put the recovery hint on stderr.

The receipt identifies a resource to inspect; it does not authorize automatic
deletion. Existing or uncertain resources stay unchanged. An unconfirmed create
returns no recovery identity. The separate `link_creation_failed` receipt means
setup reached serving but link creation failed; that valid publication remains.

## Signed identity for your app

In an environment that offers signed identity, you can require it for your own
private URL or Connector resource. No per-resource operator enablement is needed.
Production is not enabled yet. The Sandbox endpoint is `https://api.sandbox.example.test`.

First make your HTTPS origin refuse requests without your secret origin header,
and verify `X-QURL-Identity` on every request. Then publish with email access:

```sh
qurl --endpoint https://api.sandbox.example.test publish https://your-app.example.com \
  --name "My app" --access email_capture --origin-header X-Origin-Secret
# Enter the origin secret at the hidden prompt. Save the returned CRID.
CRID='your-crid'
qurl --endpoint https://api.sandbox.example.test identity enable "$CRID"
qurl --endpoint https://api.sandbox.example.test identity status "$CRID"
printf 'https://link.sandbox.example.test/%s\n' "$CRID"
```

Share the printed CRID address. It opens the existing email-access page;
`qurl share` creates device-authorized links and does not bypass consumer access.
The visitor opens the address and completes email verification. qURL sends a fresh,
short-lived signed JWT on each authorized app request, including static assets.
Email is included only with verified mailbox control and disclosure consent.

Pin the Sandbox issuer `https://link.sandbox.example.test`, your CRID as both audience
and `crid`, and your resource owner ID as `tenant_id`. Use public keys from
`https://api.sandbox.example.test/.well-known/jwks.json`. Require `alg=Ed25519` (not legacy
`EdDSA`) and `typ=qurl-identity+jwt`; verify the signature, required claims and
`iat`/`nbf`/`exp`. Lifetime is at most 60 seconds, with at most 15 seconds of clock
leeway. Check `auth_time` against your app's authentication-age requirement.
Require exactly one identity header on every request, even with an app session.
Map users by verified issuer plus subject, not email alone. Your app still
controls permissions and CSRF protection. Never log or reflect an assertion.

Cache JWKS for 60 seconds. Permit one bounded refresh for an unknown key ID,
limit refresh frequency, and fail closed if the key cannot be resolved. Never
use a key URL from a token. Keep the origin reachable only through your trusted
qURL path; an assertion is a bearer credential until expiry, not a single-use token.

To stop new assertions:

```sh
qurl --endpoint https://api.sandbox.example.test identity disable "$CRID"
```

Your app will refuse requests while it still requires signed identity. Disabling
does not revoke already-issued assertions before their short expiry. Setting
identity does not change grants or login state; an older session may need fresh
email verification. CLI settings are confirmed by the API; an older service that
ignores the field is reported as an error, never as successful enablement.


The protected anonymous Sandbox journey also needs `QURL_SANDBOX_CRID_CELL_HOST`
and `QURL_SANDBOX_CRID_LINK_ORIGIN` from its deployment profile. CI reads these
from `QURL_JOURNEY_CELL0_HOST` and `QURL_JOURNEY_LINK_ORIGIN` in the protected
environment. Set them before adopting the source change; the journey fails
before its public-resource creation if either is absent. Keep the existing
pinned cell key and relay allowlist.

The homepage-title capability requires `QURL_HOMEPAGE_TITLE_API_ORIGIN` to match
the selected non-production HTTPS API origin. Missing metadata keeps the normal
name flow. Production and an explicit `--name` never use this opt-in. The protected
CLI journey supplies this value from its existing endpoint setting.

The custom-domain Sandbox workflow also requires `QURL_JOURNEY_CONNECTOR_DOMAIN`
in the protected environment. Its test reads `QURL_SANDBOX_CONNECTOR_DOMAIN`
before it creates a resource; there is no compiled test hostname.
