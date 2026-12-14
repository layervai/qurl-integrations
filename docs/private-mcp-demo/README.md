# Connect a remote client to a private local MCP server

Use qURL™ to give a remote MCP client access to a Streamable HTTP server
on localhost. The server stays on loopback. Run the Go bridge on the same
machine as the MCP client. The client connects to the bridge over local HTTP.

This fixture has one tool, `ping`, which returns `pong`. It returns JSON over
Streamable HTTP and serves no private data. For real tools, keep your MCP server's authorization enabled. Use a
trusted client device and network. A non-browser qURL session grants access
by network address. This example needs a client that can reach its local
bridge, such as Claude Code or Cursor. A hosted client that only accepts a
remote URL needs a different connection setup.

## Start and publish the fixture

On the publisher, install Python 3 and the [qURL CLI](../../apps/cli/README.md)
4.9.0 or later. From this example directory, run:

```sh
python3 server.py
```

In a second terminal, run:

```sh
qurl publish http://127.0.0.1:8768 --id "private-mcp-demo-$(date +%s)" --name "Private MCP demo" --foreground -o json
```

Check `private: true` and `found_existing: false`. Keep both processes running.
Publish the origin without a path. The client appends `/mcp`.

In a third terminal, use the returned CRID to issue a link:

```sh
qurl share 'CRID' --ttl 10m --session-duration 15m
```

Send the unopened link only to the intended recipient.

## Connect and call the tool

On the recipient machine, [build and run the Go bridge](https://layerv.ai/data/qurl-mcp-bridge/README.md)
using Go 1.26.6 or later. This example was verified with the bridge built
against qURL Go SDK v0.31.0. Paste the link into the bridge's hidden prompt.
The bridge listens on `127.0.0.1:8808`.

In Claude Code, add the server as Streamable HTTP:

```sh
claude mcp add --transport http qurl-private-demo http://127.0.0.1:8808/mcp
```

In Cursor, use the same endpoint as the server URL. Ask the client to call
the demo's `ping` tool and check for `pong`. The publisher should see POST
requests to `/mcp`. The [full MCP guide](https://layerv.ai/guides/hide-your-mcp-server/)
covers setup and troubleshooting.

## End the test

Stop the bridge and remove the demo server from the client. On the publisher,
run `qurl stop 'CRID'` and stop the Python server. A new test needs a fresh
one-time link.
