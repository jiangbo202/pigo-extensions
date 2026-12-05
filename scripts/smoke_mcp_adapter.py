"""Exercise an installed MCP Adapter through Pigo with local HTTP fixtures."""

import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import subprocess
import sys
from threading import Thread


TOOL = "mcp-adapter__mcp"
SCHEMA = {"type": "object", "properties": {"repo": {"type": "string"}}, "required": ["repo"]}
STEPS = [
    ({"action": "servers"}, "docs"),
    ({"action": "search", "server": "docs", "query": "项目文档"}, "read_docs"),
    ({"action": "describe", "server": "docs", "tool": "read_docs"}, "inputSchema"),
    ({"action": "call", "server": "docs", "tool": "read_docs",
      "arguments_json": '{"message":"wrong field"}'}, "Supply arguments.repo"),
    ({"action": "call", "server": "docs", "tool": "read_docs",
      "arguments_json": json.dumps({"repo": "示例 项目"}, ensure_ascii=False)}, "MCP fixture result"),
    ({"action": "call", "server": "docs", "tool": "unapproved"}, "not in the server's allowTools"),
]


class Fixture(BaseHTTPRequestHandler):
    methods = []

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/model":
            self.model(request)
        elif self.path == "/mcp":
            self.mcp(request)
        else:
            self.send_error(404)

    def do_GET(self):
        assert self.path == "/mcp"
        assert self.headers["Mcp-Session-Id"] == "fixture-session"
        assert self.headers["MCP-Protocol-Version"] == "2025-06-18"
        assert self.headers["Accept"] == "text/event-stream"
        assert self.headers["Last-Event-ID"] == "fixture-tool-start"
        self.methods.append("resume")
        self.rpc({"id": self.server.pending_id},
                 {"content": [{"type": "text", "text": "MCP fixture result"}]}, sse=True)

    def do_DELETE(self):
        assert self.path == "/mcp"
        assert self.headers["Mcp-Session-Id"] == "fixture-session"
        self.methods.append("delete")
        self.reply(200)

    def model(self, request):
        names = {tool["function"]["name"] for tool in request["tools"]}
        assert TOOL in names, names
        assert "read_docs" not in names, names
        results = [message["content"] for message in request["messages"] if message["role"] == "tool"]
        for result, (_, expected) in zip(results, STEPS):
            assert expected in result, result
        if len(results) == 2:
            assert "inputSchema" not in results[-1] and "unapproved" not in results[-1]
        index = len(results)
        if index == len(STEPS):
            delta, reason = {"content": "MCP adapter smoke passed"}, "stop"
        else:
            arguments, _ = STEPS[index]
            delta = {"tool_calls": [{
                "index": 0, "id": f"call_{index}", "type": "function",
                "function": {"name": TOOL, "arguments": json.dumps(arguments, ensure_ascii=False)},
            }]}
            reason = "tool_calls"
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.reply(200, f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n", "text/event-stream")

    def mcp(self, request):
        method = request["method"]
        self.methods.append(method)
        if method == "initialize":
            result = {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}},
                      "serverInfo": {"name": "fixture", "version": "1.0.0"}}
            return self.rpc(request, result, session=True)
        assert self.headers["MCP-Protocol-Version"] == "2025-06-18"
        assert self.headers["Mcp-Session-Id"] == "fixture-session"
        if method == "notifications/initialized":
            return self.reply(202)
        if method == "tools/list":
            if request["params"].get("cursor") == "next":
                return self.rpc(request, {"tools": [
                    {"name": "read_docs", "description": "查询项目文档", "inputSchema": SCHEMA},
                ]})
            return self.rpc(request, {"tools": [
                {"name": "unapproved", "description": "项目文档", "inputSchema": SCHEMA},
            ], "nextCursor": "next"})
        assert method == "tools/call", method
        if request["params"] == {"name": "read_docs", "arguments": {"message": "wrong field"}}:
            data = {"jsonrpc": "2.0", "id": request["id"],
                    "error": {"code": -32602, "message": "Supply arguments.repo"}}
            return self.reply(200, json.dumps(data), "application/json")
        assert request["params"] == {"name": "read_docs", "arguments": {"repo": "示例 项目"}}
        self.server.pending_id = request["id"]
        self.reply(200, "id: fixture-tool-start\ndata:\n\nretry: 10\n\n", "text/event-stream")

    def rpc(self, request, result, session=False, sse=False):
        data = json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result})
        if sse:
            self.reply(200, f": fixture\n\ndata: {data}\n\n", "text/event-stream")
        else:
            self.reply(200, data, "application/json", session)

    def reply(self, status, text="", content_type=None, session=False):
        self.send_response(status)
        if content_type:
            self.send_header("Content-Type", content_type)
        if session:
            self.send_header("Mcp-Session-Id", "fixture-session")
        self.end_headers()
        self.wfile.write(text.encode())

    def log_message(self, _format, *args):
        pass


def main(pigo, agent):
    with HTTPServer(("127.0.0.1", 0), Fixture) as server:
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        endpoint = f"http://127.0.0.1:{server.server_port}"
        adapter = agent / "mcp-adapter.json"
        adapter.touch(mode=0o600, exist_ok=False)
        adapter.write_text(json.dumps({"mcpServers": {
            "docs": {"url": f"{endpoint}/mcp", "allowTools": ["read_docs"]},
        }}))
        (agent / "models.json").write_text(json.dumps({"providers": [{
            "id": "mock", "protocol": "openai-chat-completions", "endpoint": f"{endpoint}/model",
            "noAuth": True, "models": [
                {"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True},
            ],
        }]}))
        try:
            run = subprocess.run(
                [pigo, "--agent-dir", agent, "--no-session", "--model", "mock/test", "-p", "Test MCP"],
                capture_output=True, text=True, timeout=45,
            )
        finally:
            server.shutdown()
            thread.join()
        assert run.returncode == 0 and "MCP adapter smoke passed" in run.stdout, (run.stdout, run.stderr)
        list_session = ["initialize", "notifications/initialized", "tools/list", "tools/list", "delete"]
        call_session = ["initialize", "notifications/initialized", "tools/call", "delete"]
        assert Fixture.methods == list_session * 2 + call_session + call_session[:-1] + ["resume", "delete"], Fixture.methods
        print("Verified MCP discovery, schema lookup, RPC diagnostics, SSE resumption, and allowlist through Pigo.")


if __name__ == "__main__":
    main(sys.argv[1], Path(sys.argv[2]))
