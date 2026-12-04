# Private pull request previews on GitHub Actions

Let reviewers open a pull request's static site straight from its GitHub-hosted
runner. The example grants access to their qURL™ device keys and posts the
command to open that specific commit on the PR.

## Add the preview to your repository

1. On each reviewer's computer, install the [qURL CLI](../../apps/cli/README.md#install)
   and run `qurl whoami -o json | jq -r .device_public_key_b64`. Collect the public keys.
2. In the destination repository's **Settings → Secrets and variables → Actions → Variables**,
   create `QURL_REVIEWER_KEYS` with the keys on one line, separated by spaces.
3. Copy [pr-preview.yml](pr-preview.yml) to `.github/workflows/pr-preview.yml`.
   Commit a `public/index.html` and its static assets. For a working sample, copy the
   [two review pages](../approval-first-demo/site/) into `public/`. The workflow serves
   only the committed contents of that directory and rejects symlinks.
4. Open a same-repository PR that changes the page. The workflow checks out the
   PR head, serves it on loopback and comments with the short commit SHA and
   `qurl get <CRID>`. The job needs permission to write PR comments. Fork PRs skip the job.
5. Run the comment's command on an approved device and check the changed page.
   A device outside the list should receive a “not found” response. The CRID
   can appear on the PR because opening it requires a granted key. Send any
   bearer link minted separately in private.

Each run holds one runner for up to 15 review minutes plus setup. A new push
requests a replacement, and closing the PR requests cancellation. The runner
also checks the PR's state and head commit before posting its comment and
between 20-second sleeps. If the PR closes, its head changes, or GitHub cannot
confirm its state, the job proceeds to cleanup. Access can continue until
the runner detects the change and deletes the resource.

Look for the CLI's deletion confirmation in the run log. Then retry
`qurl get <CRID>` on a previously approved device to confirm access ended.
Losing the runner also stops its local server and connector.

[LayerV guide to private pull request previews](https://layerv.ai/guides/private-pull-request-previews-on-github-actions/)
