"""Verify installed background memory review with a local model and real RPC."""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from queue import Queue
import subprocess
import sys
import tempfile
from threading import Event, Thread
import time


PROPOSAL = "Keep the verified Chinese-path terminal check."


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        if messages[0]["content"].startswith("Review historical project material"):
            assert not request.get("tools"), request
            turns = json.loads(messages[-1]["content"])["completed_turns"]
            assert len(turns) == 3, turns
            item = next(entry for entry in turns[-1]["entries"] if entry["kind"] == "user")
            assert item["text"] == "review turn 3", item
            self.server.calls += 1
            self.server.review_started.set()
            assert self.server.finish_review.wait(15), "foreground did not settle during background review"
            text = json.dumps({"findings": [
                {"kind": "note", "text": PROPOSAL, "evidence": [item["id"]]},
                {"kind": "note", "text": "discard invalid citation", "evidence": ["invented"]},
            ]})
            return self.reply({"content": text})
        prompt = next(item["content"] for item in reversed(messages) if item["role"] == "user")
        if prompt == "read review proposals":
            results = [item["content"] for item in messages if item["role"] == "tool"]
            if results:
                assert PROPOSAL in results[-1] and "discard invalid citation" not in results[-1], results
                return self.reply({"content": "Proposals found"})
            return self.reply({"tool_calls": [{"index": 0, "id": "review-list", "type": "function",
                              "function": {"name": "pigo-memory__reviews", "arguments": "{}"}}]}, "tool_calls")
        if prompt.startswith(("disabled ", "stopped reviewing ")):
            assert not any(item["function"]["name"].startswith("pigo-memory__") for item in request.get("tools", []))
        self.reply({"content": "Foreground completed for " + prompt})

    def reply(self, delta, reason="stop"):
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n".encode())

    def log_message(self, _format, *args):
        pass


def rpc_session(command, workspace, steps):
    with subprocess.Popen(command + ["--mode", "rpc"], cwd=workspace, text=True,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
        frames = Queue()

        def read_frames():
            for line in proc.stdout:
                frames.put(json.loads(line))

        reader = Thread(target=read_frames, daemon=True)
        reader.start()

        def request(request_id, method, params=None):
            proc.stdin.write(json.dumps({"id": request_id, "method": method, "params": params or {}}) + "\n")
            proc.stdin.flush()
            while (frame := frames.get(timeout=10)).get("id") != request_id:
                pass
            assert "error" not in frame, frame

        def prompt(request_id, text):
            request(request_id, "prompt", {"text": text})
            result = None
            while (frame := frames.get(timeout=10)).get("method") != "session/idle":
                if frame.get("method") == "run/event" and frame["params"]["event"]["type"] == "run_finished":
                    result = frame["params"]["event"]["status"]
            assert result == "succeeded", (text, result)

        try:
            request(1, "initialize", {"protocol_version": 1})
            steps(prompt)
            request(99, "shutdown")
            assert proc.wait(timeout=5) == 0, proc.stderr.read()
        finally:
            if proc.poll() is None:
                proc.kill()


def main(pigo, agent):
    with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server, tempfile.TemporaryDirectory() as scratch:
        server.calls = 0
        server.review_started, server.finish_review = Event(), Event()
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        (agent / "models.json").write_text(json.dumps({"providers": [{
            "id": "mock", "protocol": "openai-chat-completions", "endpoint": f"http://127.0.0.1:{server.server_port}",
            "noAuth": True, "models": [{"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True}],
        }]}))
        workspace = Path(scratch) / "复盘 项目"
        workspace.mkdir()
        command = [str(pigo), "--agent-dir", str(agent), "--model", "mock/test"]

        def enabled(prompt):
            for index in range(1, 4):
                prompt(index + 1, f"review turn {index}")
            assert server.review_started.wait(10), "automatic review did not start"
            prompt(5, "review turn 4")
            server.finish_review.set()
            for _ in range(100):
                if list((agent / "extension-reviews" / "pigo-memory").rglob("review-*.json")):
                    break
                time.sleep(0.05)
            else:
                raise AssertionError("review did not save")
            prompt(6, "read review proposals")
            assert not (workspace / ".pigo").exists(), "background review wrote to the project"
            subprocess.run([pigo, "--agent-dir", agent, "package", "disable", "pigo-memory"], check=True, capture_output=True)
            for index in range(7, 10):
                prompt(index, f"stopped reviewing {index}")

        def disabled(prompt):
            for index in range(1, 4):
                prompt(index + 1, f"disabled turn {index}")

        try:
            rpc_session(command, workspace, enabled)
            assert server.calls == 1, server.calls
            rpc_session(command, workspace, disabled)
            assert server.calls == 1, server.calls
        finally:
            server.finish_review.set()
            server.shutdown()
            thread.join()

    print("Verified automatic review, concurrent foreground prompts, evidence validation, and disable behavior.")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
