"""Run the standard Subagents extension with an installed Pigo and a local fake model."""

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
import re
from pathlib import Path
import subprocess
import sys
from threading import Thread


PATH_TOOL = "subagents__list_paths"
DELEGATE = "subagents__delegate"
SOURCE = "示例 入口.go"


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        names = {tool["function"]["name"] for tool in request["tools"]}
        if self.server.shared:
            assert self.path == "/parent" and self.headers.get("Authorization") == "Bearer shared-test-value"
        if self.path == "/child" or (self.server.shared and names == {"read"}):
            assert names == {"read"}, names
            prompt = json.dumps(request["messages"], ensure_ascii=False)
            assert "2 | func main()" in prompt and "parent-only marker" not in prompt, prompt
            self.server.child_calls += 1
            if "follow-up verification" in prompt:
                assert "main is on line 2" in prompt, prompt
            if "Combine both findings" in prompt:
                assert "locate:\\nmain is on line 2" in prompt and "verify:\\nmain is on line 2" in prompt, prompt
                if "follow-up verification" not in prompt:
                    assert "verify the configured entry point" in prompt, prompt
            content = '{"line":2}' if "Return exactly one JSON value" in prompt else "main is on line 2"
            self.complete({"content": content}, "stop")
            return
        assert self.path == "/parent" and {PATH_TOOL, DELEGATE, "subagents__workflow", "subagents__jobs"} <= names, names
        results = [json.loads(message["content"])["output"] for message in request["messages"] if message["role"] == "tool"]
        index = len(results)
        if index == 0:
            name, args = PATH_TOOL, {"query": "入口"}
        elif index == 1:
            assert SOURCE in results[0], results[0]
            name, args = DELEGATE, {"agent": "scout", "path": SOURCE, "task": "Locate func main"}
        elif index == 2:
            assert "main is on line 2" in results[-1] and "2 | func main()" in results[-1], results[-1]
            name, args = "subagents__workflow", {"mode": "parallel", "tasks_json": workflow_tasks("parallel")}
        elif index == 3:
            assert all(marker in results[-1] for marker in ("Agent: scout", "Agent: oracle", 'Validated JSON:\n{"line":2}')), results[-1]
            name, args = "subagents__workflow", {
                "preset": "entry-point", "background": True, "task": "verify the configured entry point",
            }
        elif index == 4:
            match = re.search(r"Queued workflow ([A-Z2-7]{26})", results[-1])
            assert match, results[-1]
            name, args = "subagents__jobs", {"action": "wait", "id": match[1]}
        elif index == 5:
            assert all(marker in results[-1] for marker in ("succeeded", "Agent: scout", "Agent: oracle", "Task 3 (combine)")), results[-1]
            job_id = re.search(r"Queued workflow ([A-Z2-7]{26})", results[3])[1]
            name, args = "subagents__jobs", {"action": "transcript", "id": job_id, "step": 3}
        elif index == 6:
            assert "main is on line 2" in results[-1], results[-1]
            job_id = re.search(r"Queued workflow ([A-Z2-7]{26})", results[3])[1]
            name, args = "subagents__job_control", {
                "action": "resume", "id": job_id, "step": 3, "task": "follow-up verification",
            }
        elif index == 7:
            match = re.search(r"Queued continuation ([A-Z2-7]{26})", results[-1])
            assert match, results[-1]
            name, args = "subagents__jobs", {"action": "wait", "id": match[1]}
        else:
            assert "succeeded" in results[-1] and "main is on line 2" in results[-1], results[-1]
            self.complete({"content": "Standalone Scout smoke passed"}, "stop")
            return
        self.complete({"tool_calls": [{
            "index": 0, "id": f"call_{index}", "type": "function",
            "function": {"name": name, "arguments": json.dumps(args, ensure_ascii=False)},
        }]}, "tool_calls")

    def complete(self, delta, reason):
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n".encode())

    def log_message(self, _format, *args):
        pass



def workflow_tasks(mode):
    tasks = [
        {"agent": "scout", "task": "Locate func main", "files": [{"path": SOURCE}]},
        {"agent": "oracle", "task": "Check the actual line number", "files": [{"path": SOURCE}]},
    ]
    if mode == "parallel":
        tasks[1]["output_schema"] = {
            "type": "object", "properties": {"line": {"type": "integer"}},
            "required": ["line"], "additionalProperties": False,
        }
        tasks[1]["acceptance"] = {"require": ['"line":2']}
    else:
        tasks[0]["id"], tasks[1]["id"] = "locate", "verify"
        tasks.append({"id": "combine", "depends_on": ["locate", "verify"],
                      "agent": "reviewer", "task": "Combine both findings", "files": [{"path": SOURCE}]})
    return json.dumps(tasks, ensure_ascii=False)

def configure_model(profile, endpoint, provider):
    (profile / "models.json").write_text(json.dumps({"providers": [{
        "id": provider, "protocol": "openai-chat-completions", "endpoint": endpoint,
        "noAuth": True, "models": [
            {"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True},
        ],
    }]}))


def main(pigo, agent, mode="independent"):
    with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
        server.child_calls = 0
        server.shared = mode != "independent"
        endpoint = f"http://127.0.0.1:{server.server_port}"
        child = agent.parent / "scout profile"
        workspace = agent.parent / "scout workspace"
        env = os.environ.copy()
        workspace.mkdir()
        (workspace / SOURCE).write_text("package main\nfunc main() {}\n")
        configure_model(agent, endpoint + "/parent", "parent")
        if server.shared:
            catalog = agent / "models.json"
            data = json.loads(catalog.read_text())
            provider = data["providers"][0]
            del provider["noAuth"]
            provider["credentialEnv"] = "PIGO_SCOUT_TEST_KEY"
            catalog.write_text(json.dumps(data))
            if mode in ("saved", "command"):
                auth = agent / "auth.json"
                auth.touch(mode=0o600, exist_ok=False)
                key = "!printf shared-test-value" if mode == "command" else "shared-test-value"
                auth.write_text(json.dumps({"parent": {"type": "api_key", "key": key}}))
                child.mkdir()
            else:
                env["PIGO_SCOUT_TEST_KEY"] = "shared-test-value"
            (agent / "AGENTS.md").write_text("parent-only marker")
        else:
            child.mkdir()
            configure_model(child, endpoint + "/child", "scout")
        config = agent / "subagents.json"
        config.touch(mode=0o600, exist_ok=False)
        config.write_text(json.dumps({
            "workspace": str(workspace),
            **({"agentDir": str(child), "inheritModel": True} if mode == "saved" else {}),
            **({} if server.shared else {"pigo": pigo, "agentDir": str(child), "model": "scout/test"}),
            "workflows": {"entry-point": {"mode": "dag", "tasks": json.loads(workflow_tasks("dag"))}},
        }))
        executable, = (agent / "packages/subagents").glob("*/extensions/subagents/scout")
        # Older Pigo releases have no background_worker capability.
        automatic = os.getenv("PIGO_TEST_AUTO_WORKER") == "1"
        worker = None if automatic else subprocess.Popen([executable, "worker", agent])
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            result = subprocess.run(
                [pigo, "--agent-dir", agent, "--no-session", "--mode", "json", "--allow-write", "--model", "parent/test",
                 "-p", "Delegate a question about the entry point. parent-only marker"],
                env=env, capture_output=True, text=True, timeout=35,
            )
        finally:
            if worker is not None:
                worker.terminate()
                worker.wait(timeout=5)
            server.shutdown()
            thread.join()
        assert result.returncode == 0 and "Standalone Scout smoke passed" in result.stdout, (result.stdout, result.stderr)
        if automatic:
            assert "Worker active." in result.stdout and "Start the Subagents worker" not in result.stdout
        assert "shared-test-value" not in result.stdout + result.stderr
        for folder in ["extension-status", "subagents-jobs"]:
            for path in (agent / folder).rglob("*"):
                if path.is_file():
                    assert b"shared-test-value" not in path.read_bytes(), path
        events = [json.loads(line) for line in result.stdout.splitlines()]
        progress = [event for event in events if event["type"] == "tool_progress"]
        assert len(progress) == 6, progress
        for event in progress:
            assert event["tool_name"] in {DELEGATE, "subagents__workflow"} and event["tool_call_id"], event
            assert event["seq"] < next(e["seq"] for e in events
                                       if e["type"] == "tool_finished" and e["tool_call_id"] == event["tool_call_id"]), event
        if server.shared:
            assert not (child / "auth.json").exists()
        assert server.child_calls == 7, server.child_calls
        snapshots = agent / "extension-status/subagents"
        snapshot, = (p for p in snapshots.glob("*.json") if not p.name.endswith(".tasks.json"))
        assert json.loads(snapshot.read_text()) == {"queued": 0, "running": 0, "finished": 2}, (snapshot.name, snapshot.read_text())
        tasks = json.loads(snapshot.with_suffix(".tasks.json").read_text())
        assert len(tasks) == 2 and all(task["state"] == "succeeded" and task["delivery"] == "steer" for task in tasks), tasks
        assert all("Parent action:" in task["completion"] and "main is on line 2" in task["completion"] for task in tasks), tasks
        frames = [
            {"id": 1, "method": "initialize", "params": {"protocol_version": 1}},
            {"id": 2, "method": "task/inspect", "params": {"session_id": snapshot.stem, "task_id": tasks[0]["id"]}},
            {"id": 3, "method": "task/inspect", "params": {"session_id": "other-session", "task_id": tasks[0]["id"]}},
            {"method": "shutdown"},
        ]
        inspection = subprocess.run([executable], input="\n".join(map(json.dumps, frames)) + "\n",
                                    capture_output=True, text=True, timeout=5, check=True)
        _, same, other = map(json.loads, inspection.stdout.splitlines())
        assert "succeeded" in same["result"]["text"] and other["error"]["code"] == "task_unavailable", (same, other)
        print("Verified installed Scout, tool progress events, background task panel data, parallel structured output, background DAG preset, transcript resume, source evidence, and child tool permissions.")


if __name__ == "__main__":
    main(sys.argv[1], Path(sys.argv[2]), *sys.argv[3:])
