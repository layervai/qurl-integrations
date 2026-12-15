# Test localhost from a cloud browser

A remote Chromium session opens a private qURL™ link, clicks a link in the
publisher's local app and confirms the second page loaded. The browser runs the
opener JavaScript and keeps its cookies for the whole test. This uses the
repository's [two-page review fixture](../approval-first-demo/site/).

## Start the app and the browser

1. Install Node.js 20+ and the [qURL CLI](../../apps/cli/README.md#install).
   From the repository root, start the fixture with Python 3.7+:

   ```sh
   python3 -m http.server 8767 --bind 127.0.0.1 --directory docs/approval-first-demo/site
   ```

2. In a second terminal, run `qurl publish http://127.0.0.1:8767 --name "Browser review"`.
   Confirm the resource is private and keep its CRID for the commands below.
3. Start a dedicated Chromium session with a provider that offers Chrome DevTools
   Protocol (CDP). For example, Browserbase returns a `connectUrl` when you
   [create a session](https://docs.browserbase.com/reference/api/create-a-session).
   Set `BROWSER_CDP_URL` to that value in your shell using your usual secret
   manager. It grants control of the browser. The browser provider can see the
   test session, so use the sample app or a dedicated test account.

   With a [Cloudbrowser virtual browser](https://cloudbrowser.tv/virtual-browser),
   start a dedicated Chrome browser and create a CDP URL in its Settings →
   CDP links. Set `BROWSER_CDP_URL` to the full URL. Keep using that browser’s
   default profile for the review. If your CDP client disconnects, you can
   reconnect to the same browser and reload the review page while the qURL
   session is valid. A fresh browser context needs its own opener link.

## Exercise the app

In the second terminal, from the repository root:

```sh
cd docs/cloud-browser-demo
npm ci
qurl share CRID --ttl 5m --session-duration 5m --quiet | npm run --silent review
```

Replace `CRID` with the published identifier. The opener link passes directly
to the script on stdin. Let the script open it first. Fetching the URL with an
HTTP client only retrieves the opener page because HTTP omits URL fragments.

Success prints **Review confirmed in the remote browser**. The Python server
should log requests for `/` and `/review-confirmed.html`. If a run consumes the
link and then fails, start a fresh browser session and repeat the pipeline to
mint a new link. To test your own app, change the two locators in [review.js](review.js).

Run `qurl stop CRID`, stop the local server with Ctrl+C and end the hosted
session in your provider's dashboard if it is still running.

[LayerV guide to cloud browser testing](https://layerv.ai/guides/let-a-cloud-browser-agent-test-your-local-app/)
