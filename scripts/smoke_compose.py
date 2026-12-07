"""Exercise an installed Pigo Compose with a local model and optional Docker fixture."""

import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from threading import Thread
import time


SECRET = "fixture-docker-login-value"


class Model(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        prompt = next(message["content"] for message in reversed(messages) if message["role"] == "user")
        tool, args, expected_status, expected = self.server.cases[prompt]
        last = messages[-1]
        if last["role"] == "tool":
            result = json.loads(last["content"])
            self.server.results[prompt] = result
            delta, reason = {"content": f"Compose smoke completed: {prompt}"}, "stop"
        else:
            name = "pigo-compose__" + tool
            assert name in {item["function"]["name"] for item in request["tools"]}, name
            delta, reason = {"tool_calls": [{"index": 0, "id": "compose-call", "type": "function",
                                           "function": {"name": name, "arguments": json.dumps(args)}}]}, "tool_calls"
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n".encode())

    def log_message(self, _format, *args):
        pass


def docker_cases(workspace, project, run_case):
    docker = shutil.which("docker")
    assert docker, "Docker is required for PIGO_COMPOSE_SMOKE_DOCKER=1"
    file = workspace / "compose.yaml"
    file.write_text(json.dumps({"services": {
        "api": {"image": "busybox:latest", "network_mode": "none",
                "command": ["sh", "-c", f"echo 'database not ready'; echo 'password={SECRET}'; exit 7"]},
        "frontend": {"image": "busybox:latest", "command": ["sleep", "180"]},
        "db": {"image": "busybox:latest", "command": ["sleep", "180"], "expose": ["5432"],
               "healthcheck": {"test": ["CMD", "false"], "start_period": "30s", "interval": "1s"}},
    }}), encoding="utf-8")
    (workspace / "invalid model.yaml").write_text("services:\n  api:\n    image: busybox:latest\n    depends_on: [missing]\n")
    command = [docker, "--host", "unix:///var/run/docker.sock", "compose", "--project-name", project, "--file", str(file)]
    try:
        started = subprocess.run(command + ["up", "--detach", "--no-build", "--pull", "never"],
                                 cwd=workspace, capture_output=True, text=True, timeout=40)
        assert started.returncode == 0, started.stderr
        for _ in range(20):
            state = subprocess.run(command + ["ps", "--all", "--format", "json", "api"],
                                   cwd=workspace, capture_output=True, text=True, timeout=5, check=True)
            if '"State":"exited"' in state.stdout.replace(" ", ""):
                break
            time.sleep(0.15)
        else:
            raise AssertionError("Compose API fixture did not exit")
        run_case("status", "status", {"project": project}, "ok", ["exit=7", "health=starting"], workspace)
        run_case("redacted logs", "logs", {"project": project, "service": "api", "tail": 5},
                 "ok", ["database not ready", "password=[redacted]"], workspace)
        run_case("network evidence", "connectivity", {"project": project, "from": "frontend", "to": "db"},
                 "ok", ["Shared Docker networks (1/1 running pairs)", "Target service alias present on 1/1 pairs", "5432/tcp"], workspace)
        run_case("valid model", "validate", {}, "ok", ["Compose configuration is valid"], workspace)
        run_case("invalid model", "validate", {"file": "invalid model.yaml"}, "failed", ["check service dependencies"], workspace)
    finally:
        cleaned = subprocess.run(command + ["down", "--timeout", "0"], cwd=workspace, capture_output=True, text=True, timeout=30)
        assert cleaned.returncode == 0, cleaned.stderr


def main(pigo, agent):
    with ThreadingHTTPServer(("127.0.0.1", 0), Model) as server, tempfile.TemporaryDirectory(prefix="pigo-compose-smoke-") as tmp:
        root = Path(tmp).resolve()
        workspace = root / "Compose 测试项目"
        workspace.mkdir()
        server.cases, server.results = {}, {}
        (agent / "models.json").write_text(json.dumps({"providers": [{
            "id": "mock", "protocol": "openai-chat-completions", "endpoint": f"http://127.0.0.1:{server.server_port}/model",
            "noAuth": True, "models": [{"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True}],
        }]}))
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()

        def run_case(prompt, tool, args, status, expected, cwd):
            server.cases[prompt] = (tool, args, status, expected)
            command = [str(pigo), "--agent-dir", str(agent), "--no-session", "--model", "mock/test", "-p", prompt]
            result = subprocess.run(command, cwd=cwd, capture_output=True, text=True, timeout=25)
            assert result.returncode == 0 and f"Compose smoke completed: {prompt}" in result.stdout, (result.stdout, result.stderr)
            result = server.results[prompt]
            assert result["status"] == status and all(text in result["output"] for text in expected), result
            assert SECRET not in result["output"], result

        try:
            (workspace / "compose.yaml").write_text("services: [\n")
            run_case("invalid yaml", "validate", {}, "failed", ["invalid YAML", "compose.yaml"], workspace)
            if os.environ.get("PIGO_COMPOSE_SMOKE_DOCKER") == "1":
                docker_cases(workspace, "pigo-compose-smoke-" + root.name.lower().rsplit("-", 1)[-1], run_case)
        finally:
            server.shutdown()
            thread.join()
    print("Verified Pigo Compose tool registration and configuration validation through Pigo.")
    if os.environ.get("PIGO_COMPOSE_SMOKE_DOCKER") == "1":
        print("Verified real Docker container exit status, dependency health, redacted logs, and network topology.")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
