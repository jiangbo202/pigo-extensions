"""Exercise the installed package through separate Pigo sessions and projects."""

import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import subprocess
import sys
import tempfile
from threading import Thread


NOTE = "用伪终端验收中文 文件路径"
SOURCE = "docs/验收 说明.md"
TOPIC = "终端验收"
OTHER_NOTE = "用浏览器检查发布页面"


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        prompt = next(message["content"] for message in reversed(messages) if message["role"] == "user")
        results = [message["content"] for message in messages if message["role"] == "tool"]
        if prompt.startswith("context-"):
            context = [message for message in messages if
                       str(message.get("content", "")).startswith("Historical project reference from enabled extensions")]
            if prompt in {"context-trusted", "context-no-tools", "context-resumed"}:
                assert len(context) == 1 and context[0]["role"] == "user", context
                assert all(value in context[0]["content"] for value in (NOTE, SOURCE, self.server.note_id)), context
                assert OTHER_NOTE not in context[0]["content"], context
            else:
                assert not context, context
            delta, reason = {"content": f"Memory smoke passed: {prompt}"}, "stop"
        elif results:
            expected = {
                "remember": ["Saved project note"],
                "remember-other": ["Saved project note"],
                "recall": [NOTE, SOURCE, "Session:"],
                "isolated": ["No project notes saved yet"],
                "organize": ["Saved topic", TOPIC],
                "topic": [TOPIC, self.server.note_id],
                "select": ["Selected 1 project note"],
                "clear": ["Selected 0 project note"],
            }[prompt]
            assert all(value in results[-1] for value in expected), results
            delta, reason = {"content": f"Memory smoke passed: {prompt}"}, "stop"
        else:
            name, args = {
                "remember": ("remember", {"note": NOTE, "source": SOURCE}),
                "remember-other": ("remember", {"note": OTHER_NOTE, "source": SOURCE}),
                "recall": ("recall", {"query": "伪终端 中文"}),
                "isolated": ("recall", {"query": "伪终端 中文"}),
                "organize": ("organize", {"name": TOPIC, "summary": "保留项目的伪终端验收经验", "notes": self.server.note_id}),
                "topic": ("topic", {"name": TOPIC}),
                "select": ("startup", {"notes": self.server.note_id}),
                "clear": ("startup", {"clear": True}),
            }[prompt]
            tool = "pigo-memory__" + name
            assert tool in {item["function"]["name"] for item in request["tools"]}
            delta = {"tool_calls": [{"index": 0, "id": "memory-call", "type": "function",
                                     "function": {"name": tool, "arguments": json.dumps(args, ensure_ascii=False)}}]}
            reason = "tool_calls"
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n".encode())

    def log_message(self, _format, *args):
        pass


def main(pigo, agent):
    with HTTPServer(("127.0.0.1", 0), Fixture) as server, tempfile.TemporaryDirectory() as scratch:
        server.note_id = ""
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        (agent / "models.json").write_text(json.dumps({"providers": [{
            "id": "mock", "protocol": "openai-chat-completions", "endpoint": f"http://127.0.0.1:{server.server_port}/model",
            "noAuth": True, "models": [
                {"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True},
                {"id": "plain", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": False},
            ],
        }]}))
        workspace, other = Path(scratch) / "中文 项目", Path(scratch) / "其他项目"
        workspace.mkdir()
        other.mkdir()
        command = [str(pigo), "--agent-dir", str(agent)]

        def prompt_case(prompt, cwd=workspace, write=False, model="test", resume=None):
            options = ["--model", f"mock/{model}"]
            if write:
                options.append("--allow-write")
            if resume:
                options.extend(["--resume", resume])
            result = subprocess.run(command + options + ["-p", prompt], cwd=cwd, capture_output=True, text=True, timeout=25)
            assert result.returncode == 0 and f"Memory smoke passed: {prompt}" in result.stdout, (result.stdout, result.stderr)

        try:
            prompt_case("remember", write=True)
            notes = list((workspace / ".pigo" / "memory").glob("*.json"))
            assert len(notes) == 1 and json.loads(notes[0].read_text())["source"] == SOURCE
            server.note_id = notes[0].stem
            prompt_case("remember-other", write=True)
            prompt_case("recall")
            prompt_case("isolated", cwd=other)
            prompt_case("organize", write=True)
            prompt_case("topic")
            prompt_case("select", write=True)
            prompt_case("context-untrusted")
            subprocess.run(command + ["--trust-workspace"], cwd=workspace, capture_output=True, check=True, timeout=10)
            prompt_case("context-trusted")
            journal, = (path for path in (agent / "sessions").rglob("*.jsonl")
                        if '"value":"context-trusted"' in path.read_text().lower())
            records = [json.loads(line) for line in journal.read_text().splitlines()]
            sections = [section for rec in records for section in rec.get("prompt_snapshot", {}).get("sections", [])]
            assert any(section["name"] == "historical_project_reference" and SOURCE in section["text"] for section in sections)
            prompt_case("context-resumed", resume=journal.stem)
            prompt_case("context-no-tools", model="plain")
            prompt_case("context-other", cwd=other)
            prompt_case("clear", write=True)
            prompt_case("context-cleared", resume=journal.stem)
            assert not (other / ".pigo").exists()
        finally:
            server.shutdown()
            thread.join()
    print("Verified Pigo Memory persistence, topic queries, trusted startup references and clearing, and workspace isolation.")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
