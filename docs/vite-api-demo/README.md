# Share a Vite app and its local API

A reviewer clicks **Read server time** and gets a timestamp from your machine.
The browser calls `/api/time` on the page's own origin. Vite forwards that
request to a second loopback port. Only Vite needs a qURL™ resource.

## Run both servers

Install Node.js 22.12 or later (or Node 20 from 20.19 onward) and the [qURL CLI](../../apps/cli/README.md#install).
From `docs/vite-api-demo`, start the API:

```sh
npm ci
npm run api
```

In a second terminal in the same directory, run `npm run dev`. Open
`http://127.0.0.1:5173` and click the button. You can also run
`curl -fsS http://127.0.0.1:5173/api/time` to check the proxy directly.

## Share the frontend

```sh
qurl publish http://127.0.0.1:5173 --name "Clock review"
qurl share CRID --ttl 5m --session-duration 10m
```

Replace `CRID` with the identifier printed by `publish` and confirm the
resource is private. Send the complete single-use link privately to one
reviewer. In their browser, clicking the button should show a fresh UTC time.
The network panel should show `/api/time` on the same host as the page.

[The Vite config](vite.config.js) fixes the frontend port and permits the
forwarded qURL hostname. The proxy changes the API request's Host header to
its loopback target. A browser-side URL like `http://localhost:8000` would
point at the reviewer's own machine. The API terminal must stay running.

Run `qurl stop CRID` before stopping the two servers with Ctrl+C.

[LayerV guide to sharing a frontend and its local API](https://layerv.ai/guides/share-a-frontend-and-its-local-api/)
