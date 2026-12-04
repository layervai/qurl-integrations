# Review a Streamlit dashboard privately

This qURL™ example checks a full Streamlit interaction. Selecting a build
runs the dashboard again on the publisher's computer and updates a metric
over its WebSocket. It uses sample data and needs no API keys.

## Start the dashboard

Use Python 3.11+ and the [qURL CLI](../../apps/cli/README.md#install).
From `docs/streamlit-demo`, in a macOS or Linux shell:

```sh
python3 -m venv .venv
. .venv/bin/activate
python -m pip install -r requirements.txt
streamlit run app.py
```

Open `http://127.0.0.1:8501`. Select **Candidate** and confirm that
**Passing checks** changes from **18 / 20** to **20 / 20**. The working
directory matters because Streamlit reads [.streamlit/config.toml](.streamlit/config.toml)
from there.

## Open the dashboard from a reviewer's browser

In another terminal, publish the dashboard and confirm the resource is private.
Replace `CRID` with the identifier that the first command prints.

```sh
qurl publish http://127.0.0.1:8501 --name "Release review"
qurl share CRID --ttl 5m --session-duration 15m
```

Send the complete single-use link privately to the reviewer. Once the link
opens, ask them to keep the tab open and send you just the **HTTPS origin**
from the destination page's address bar (scheme and hostname). The opener
link and its fragment grant access and should stay private.

If the page shows a loading skeleton, look for a rejected WebSocket origin in
the Streamlit terminal. The browser and connector can present different hosts.
Stop **only Streamlit** with Ctrl+C. Replace the example origin below with the
reviewer's exact origin, then restart in the same directory and virtual environment:

```sh
streamlit run app.py --server.corsAllowedOrigins=https://REPLACE-WITH-EXACT-SESSION-HOST
```

Have the reviewer reload the **same tab** and select **Candidate**. Seeing
**20 / 20** confirms the widget round trip. The override applies to this run
only. Keep CORS and XSRF protection enabled and allow only the exact origin.

Run `qurl stop CRID` before stopping Streamlit. Running `streamlit run app.py`
again restores the local configuration.

[LayerV guide to sharing Streamlit privately](https://layerv.ai/guides/share-streamlit-app-privately/)
