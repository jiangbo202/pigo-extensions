#!/usr/bin/env python3
"""A local, stateless MCP echo server for testing Pigo's MCP Adapter."""

import argparse
from http.server import BaseHTTPRequestHandler, HTTPServer
import json


PROTOCOL_VERSION = "2025-06-18"
TOOL = {
    "name": "echo",
    "description": "Echo a string to verify the local MCP connection.",
    "inputSchema": {
        "type": "object",
        "properties": {"text": {"type": "string"}},
        "required": ["text"],
        "additionalProperties": False,
    },
}


class EchoHandler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/mcp":
            self.send_error(404)
            return

        try:
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 64 * 1024:
                self.send_error(400)
                return
            request = json.loads(self.rfile.read(length))
        except ValueError:
            self.send_error(400)
            return

        if not isinstance(request, dict) or request.get("jsonrpc") != "2.0":
            self.send_error(400)
            return

        if "id" not in request:
            self.send_response(202)
            self.end_headers()
            return

        method = request.get("method")
        if method == "initialize":
            self.reply(request, result={
                "protocolVersion": PROTOCOL_VERSION,
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "pigo-echo-demo", "version": "1.0.0"},
            })
        elif method == "ping":
            self.reply(request, result={})
        elif method == "tools/list":
            self.reply(request, result={"tools": [TOOL]})
        elif method == "tools/call":
            params = request.get("params")
            arguments = params.get("arguments") if isinstance(params, dict) else None
            if not isinstance(params, dict) or params.get("name") != "echo":
                self.reply(request, error={"code": -32602, "message": "Unknown tool. Use echo."})
            elif not isinstance(arguments, dict) or set(arguments) != {"text"} or not isinstance(arguments["text"], str):
                self.reply(request, error={"code": -32602, "message": "Send a string in arguments.text."})
            else:
                self.reply(request, result={
                    "content": [{"type": "text", "text": f"MCP echo: {arguments['text']}"}],
                })
        else:
            self.reply(request, error={"code": -32601, "message": "Method not found."})

    def do_GET(self):
        self.send_error(405 if self.path == "/mcp" else 404)

    def reply(self, request, **response):
        body = json.dumps({"jsonrpc": "2.0", "id": request["id"], **response}, ensure_ascii=False).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8765, help="loopback port (default: 8765)")
    args = parser.parse_args()
    with HTTPServer(("127.0.0.1", args.port), EchoHandler) as server:
        print(f"MCP echo server listening at http://127.0.0.1:{server.server_port}/mcp", flush=True)
        try:
            server.serve_forever()
        except KeyboardInterrupt:
            pass


if __name__ == "__main__":
    main()
