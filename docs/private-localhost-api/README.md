# Give a hosted AI agent private access to a localhost API

Use qURL™ to give an agent on a second machine access to a local HTTP API. The
publisher keeps the API on loopback and approves the agent's device key. The API
has no public app port. The agent needs a shell that can run the qURL CLI.

This example serves one static JSON response. Use it before you share an API
with real data. See the [private localhost access guide](https://layerv.ai/for-agents/private-localhost-access-for-ai-agents/)
for browser access and other recipient types.

## Start the API on the publisher machine

Install [qURL CLI](../../apps/cli/README.md) 4.9.0 or later on both machines.
Install Python 3 on the publisher. From this example directory, run:

```sh
python3 server.py
```

Leave the server running. It serves only the sample JSON response.

## Authorize the agent

In the remote agent's environment, run:

```sh
qurl whoami -o json
```

Send the `device_public_key_b64` value to the publisher over a trusted channel.
Use separate qURL device identities. The agent keeps its own private key and
state directory.

On the publisher, replace `RECIPIENT_PUBLIC_KEY` and run this in a second terminal:

```sh
qurl publish http://127.0.0.1:8767 --id "private-api-demo-$(date +%s)" --name "Private localhost API demo" --allow-device-key 'RECIPIENT_PUBLIC_KEY' --foreground -o json
```

Check that the result has `private: true` and `found_existing: false`. Keep the
publisher running and give its `crid` to the authorized agent.

## Fetch the API and end access

In the agent's environment, replace `CRID` with the returned value:

```sh
qurl get 'CRID' --file -
```

Success returns `{"status":"ok","service":"private-localhost-demo"}`. The publisher
also sees a successful GET in the Python server log. A device without a grant
should receive “not found.”

On the publisher, remove the agent's grant when the task ends:

```sh
qurl grants 'CRID' --remove 'RECIPIENT_PUBLIC_KEY'
```

Repeat the fetch from the agent and check that it fails. Stop the foreground
publisher and Python server when you finish. Keep your own API authorization
when you adapt the example.
