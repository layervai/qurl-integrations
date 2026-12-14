"""Loopback-only Streamable HTTP fixture with one read-only MCP tool."""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PROTOCOL = "2025-11-25"
TOOL = {
    "name": "ping",
    "description": "Return pong from the private demo server.",
    "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
}


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_error(405 if self.path == "/mcp" else 404)

    def do_POST(self):
        if self.path != "/mcp":
            self.send_error(404)
            return

        origin = self.headers.get("Origin")
        if origin is not None:
            self.send_error(403)
            return

        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 65536:
                raise ValueError
            request = json.loads(self.rfile.read(size))
            if not isinstance(request, dict) or request.get("jsonrpc") != "2.0":
                raise ValueError
        except ValueError:
            self.send_error(400)
            return

        method = request.get("method")
        params = request.get("params")
        if not isinstance(params, dict):
            params = {}
        if "id" not in request:
            self.send_response(202)
            self.end_headers()
            return

        response = {"jsonrpc": "2.0", "id": request["id"]}
        if method == "initialize":
            response["result"] = {
                "protocolVersion": PROTOCOL,
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "private-mcp-demo", "version": "1.0.0"},
            }
        elif method == "tools/list":
            response["result"] = {"tools": [TOOL]}
        elif method == "tools/call" and params.get("name") == "ping":
            response["result"] = {"content": [{"type": "text", "text": "pong"}]}
        else:
            response["error"] = {"code": -32601, "message": "Method or tool not found"}

        body = json.dumps(response).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    with ThreadingHTTPServer(("127.0.0.1", 8768), Handler) as server:
        print("Demo MCP server listening on http://127.0.0.1:8768/mcp", flush=True)
        server.serve_forever()
