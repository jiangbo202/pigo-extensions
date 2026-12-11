"""Exercise installed Pigo Kube through a local model and mock or disposable APIs."""

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from threading import Thread
import time
from urllib.parse import parse_qs, urlsplit
from uuid import uuid4


NS = "pigo-kube-smoke"
SECRET = "fixture-sensitive-value"


def construct(name, uid, owner=None):
    obj = {"name": name, "uid": uid, "generation": 2}
    if owner:
        kind, owner_uid = owner
        obj["ownerReferences"] = [{"kind": kind, "uid": owner_uid, "controller": True}]
    return obj


class Fixtures(BaseHTTPRequestHandler):
    def log_message(self, _format, *args):
        pass

    def send(self, data, status=200):
        self.send_response(status)
        self.end_headers()
        self.wfile.write(data if isinstance(data, bytes) else json.dumps(data).encode())

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = payload["messages"]
        prompt = next(message["content"] for message in reversed(messages) if message["role"] == "user")
        tool, args = self.server.cases[prompt]
        last = messages[-1]
        if last["role"] == "tool":
            self.server.results[prompt] = json.loads(last["content"])
            delta, reason = {"content": f"Kube smoke completed: {prompt}"}, "stop"
        else:
            name = "pigo-kube__" + tool
            if name not in {item["function"]["name"] for item in payload["tools"]}:
                self.send({}, 400)
                return
            delta, reason = {"tool_calls": [{"index": 0, "id": "kube-call", "type": "function",
                                           "function": {"name": name, "arguments": json.dumps(args)}}]}, "tool_calls"
        event = {"choices": [{"index": 0, "delta": delta, "finish_reason": reason}]}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\ndata: [DONE]\n\n".encode())

    def do_GET(self):
        path, query = urlsplit(self.path).path, parse_qs(urlsplit(self.path).query)
        if path == "/api/v1/query":
            promql = query["query"][0]
            if 'namespace="pigo-kube-smoke"' not in promql or 'pod=~"collector-owned"' not in promql:
                self.send({}, 400)
                return
            values = {"receiver_accepted": "80", "exporter_send_failed": "12"}
            value = next((value for key, value in values.items() if key in promql), None)
            result = [{"value": [1, value]}] if value else []
            self.send({"status": "success", "data": {"resultType": "vector", "result": result}})
            return
        api, separator, target = path.partition("/namespaces/")
        namespace, _, resource = target.partition("/")
        if not separator:
            self.send({}, 404)
            return
        # client-go does not send authentication over plain HTTP.
        if namespace != NS or self.headers.get("Authorization") is not None:
            self.send({}, 403)
            return
        if resource == "deployments/collector" and api == "/apis/apps/v1":
            self.send({"metadata": construct("collector", "deployment"),
                       "spec": {"replicas": 1, "selector": {"matchLabels": {"app": "collector"}}},
                       "status": {"observedGeneration": 2, "updatedReplicas": 1}})
        elif resource == "replicasets" and query.get("labelSelector") == ["app=collector"]:
            self.send({"items": [{"metadata": construct("collector-v2", "rs2", ("Deployment", "deployment"))},
                                 {"metadata": construct("foreign-set", "rs3", ("Deployment", "foreign"))}]})
        elif resource == "pods" and query.get("labelSelector") == ["app=collector"]:
            self.send({"items": [
                {"metadata": construct("collector-owned", "pod1", ("ReplicaSet", "rs2")),
                 "status": {"phase": "Running", "containerStatuses": [
                    {"name": "app", "restartCount": 4, "state": {"waiting": {"reason": "CrashLoopBackOff"}},
                     "lastState": {"terminated": {"reason": "Error", "exitCode": 7}}}]}},
                {"metadata": construct("foreign-pod", "pod2", ("ReplicaSet", "rs3"))},
            ]})
        elif resource == "events":
            if query.get("fieldSelector") == ["involvedObject.uid=pod1"]:
                self.send({"items": [{"involvedObject": {"uid": "pod1"}, "type": "Warning",
                                      "reason": "BackOff", "message": "container restarted"}]})
            else:
                self.send({}, 403)
        elif resource == "pods/collector-owned/log":
            assert query.get("tailLines") == ["25"], query
            if self.server.previous_unavailable and query.get("previous") == ["true"]:
                self.send(b"unable to retrieve container logs for containerd://missing")
            else:
                expected = ["false"] if self.server.previous_unavailable else ["true"]
                assert query.get("previous") == expected, query
                self.send(f"exporter unavailable password={SECRET}\n".encode())
        elif resource == "kustomizations/checkout" and api == "/apis/kustomize.toolkit.fluxcd.io/v1":
            self.send({"metadata": construct("checkout", "flux"),
                       "spec": {"path": "./clusters/staging", "sourceRef": {"kind": "GitRepository", "name": "apps"}},
                       "status": {"observedGeneration": 2, "lastAppliedRevision": "main@sha1:old",
                                  "lastAttemptedRevision": "main@sha1:new", "conditions": [
                                      {"type": "Ready", "status": "False", "reason": "HealthCheckFailed"}]}})
        elif resource == "gitrepositories/apps" and api == "/apis/source.toolkit.fluxcd.io/v1":
            self.send({"status": {"artifact": {"revision": "main@sha1:new"}}})
        elif resource == "helmreleases/checkout" and api == "/apis/helm.toolkit.fluxcd.io/v2":
            self.send({"spec": {"chartRef": {"kind": "OCIRepository", "name": "apps", "namespace": "elsewhere"}},
                       "status": {"history": [{"chartVersion": "1.4.2", "status": "failed", "version": 3}]}})
        else:
            self.send({}, 404)


def fixture_kubeconfig(path, endpoint):
    path.write_text(json.dumps({
        "apiVersion": "v1", "kind": "Config", "current-context": "other",
        "clusters": [{"name": "fixture", "cluster": {"server": endpoint}}],
        "users": [{"name": "fixture", "user": {"token": "kube-fixture-credential"}}],
        "contexts": [{"name": "fixture", "context": {"cluster": "fixture", "user": "fixture", "namespace": "other"}}],
    }))


def real_kind(kubeconfig, agent, run):
    kubectl = ["kubectl", "--kubeconfig", str(kubeconfig)]
    context = subprocess.check_output(kubectl + ["config", "current-context"], text=True).strip()
    assert context.startswith("kind-pigo-kube-"), "use a dedicated kind cluster named pigo-kube-*"
    kubectl += ["--context", context]
    namespace = "pigo-kube-smoke-" + uuid4().hex[:10]
    subprocess.run(kubectl + ["create", "namespace", namespace], check=True, timeout=15)

    def scoped(*args, data=None):
        return subprocess.check_output(kubectl + ["--namespace", namespace, *args], input=data,
                                       text=True, timeout=20)

    readonly = agent / "kind-readonly-kubeconfig"
    try:
        permission_fixture = [
            {"apiVersion": "v1", "kind": "ServiceAccount", "metadata": {"name": "pigo"}},
            {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": {"name": "pigo"},
             "rules": [
                 {"apiGroups": ["apps"], "resources": ["deployments"], "verbs": ["get"]},
                 {"apiGroups": ["apps"], "resources": ["replicasets"], "verbs": ["list"]},
                 {"apiGroups": [""], "resources": ["pods", "events"], "verbs": ["list"]},
                 {"apiGroups": [""], "resources": ["pods/log"], "verbs": ["get"]},
             ]},
            {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": {"name": "pigo"},
             "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "pigo"},
             "subjects": [{"kind": "ServiceAccount", "name": "pigo", "namespace": namespace}]},
        ]
        scoped("create", "-f", "-", data=json.dumps({"apiVersion": "v1", "kind": "List", "items": permission_fixture}))
        token = scoped("create", "token", "pigo", "--duration=10m").strip()
        endpoint = json.loads(scoped("config", "view", "--raw", "--minify", "-o", "json"))["clusters"]
        readonly.touch(mode=0o600, exist_ok=False)
        readonly.write_text(json.dumps({
            "apiVersion": "v1", "kind": "Config", "current-context": context, "clusters": endpoint,
            "users": [{"name": "pigo", "user": {"token": token}}],
            "contexts": [{"name": context, "context": {"cluster": endpoint[0]["name"], "user": "pigo", "namespace": namespace}}],
        }))
        deployments = []
        for name, image, command, probes in (
            ("image-failure", "registry.invalid/pigo/test:missing", ["sleep", "600"], {}),
            ("crashing", "busybox:latest", ["sh", "-c", "echo failing-on-purpose; sleep 2; exit 7"],
             {"terminationMessagePolicy": "FallbackToLogsOnError"}),
            ("readiness", "busybox:latest", ["sleep", "600"],
             {"readinessProbe": {"exec": {"command": ["false"]}, "periodSeconds": 1}}),
        ):
            labels = {"app": name}
            container = {"name": "app", "image": image, "imagePullPolicy": "IfNotPresent", "command": command, **probes}
            deployments.append({"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": name},
                                "spec": {"selector": {"matchLabels": labels}, "template": {
                                    "metadata": {"labels": labels}, "spec": {"containers": [container]}}}})
        scoped("create", "-f", "-", data=json.dumps({"apiVersion": "v1", "kind": "List", "items": deployments}))
        (agent / "pigo-kube.json").write_text(json.dumps({
            "kubeconfig": str(readonly), "context": context, "namespace": namespace,
        }))
        deadline = time.monotonic() + 150
        while time.monotonic() < deadline:
            pods = json.loads(scoped("get", "pods", "-o", "json"))
            statuses = {item["metadata"]["labels"]["app"]: item["status"].get("containerStatuses", [{}])[0]
                        for item in pods["items"] if item["status"].get("containerStatuses")}
            events = scoped("get", "events", "-o", "json")
            if (statuses.get("crashing", {}).get("lastState", {}).get("terminated", {}).get("exitCode") == 7 and
                "Readiness probe failed" in events and "ImagePullBackOff" in str(statuses.get("image-failure"))):
                break
            time.sleep(2)
        else:
            raise AssertionError(f"kind workloads did not reach expected states: {statuses}")
        run("kind failed image pull", "rollout", {"deployment": "image-failure"}, ["ImagePullBackOff"])
        run("kind previous logs", "rollout", {"deployment": "crashing"}, ["exit=7", "previous=true", "failing-on-purpose"])
        run("kind failed readiness", "rollout", {"deployment": "readiness"}, ["Readiness probe failed", "ready=false"])
    finally:
        readonly.unlink(missing_ok=True)
        subprocess.run(kubectl + ["delete", "namespace", namespace, "--wait=false"], check=True, timeout=20)


def preview_kind(kind, root, agent, run):
    docker = shutil.which("docker")
    assert docker
    image = "busybox:latest"
    (agent / "pigo-kube-preview.json").write_text(json.dumps({
        "workspace": str(root), "kind": str(kind), "docker": docker,
        "node_image": os.environ.get("PIGO_KUBE_PREVIEW_NODE_IMAGE", "kindest/node:v1.35.0"),
    }))
    workload = {
        "apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "preview-app", "namespace": "staging"},
        "spec": {"selector": {"matchLabels": {"app": "preview-app"}},
                 "template": {"metadata": {"labels": {"app": "preview-app"}},
                              "spec": {"containers": [{"name": "app", "image": "unused:staging",
                                                      "command": ["sleep", "300"]}]}}},
    }
    manifest = root / "preview fixture.yaml"
    manifest.write_text(json.dumps(workload))

    def start():
        evidence = run("preview start", "preview", {"action": "start", "manifest": manifest.name, "image": image}, ["Job ID:"])
        return re.search(r"Job ID: ([a-z2-7]{26})", evidence).group(1)

    def wait(job, message=None):
        deadline = time.monotonic() + 390
        while time.monotonic() < deadline:
            evidence = run("preview status", "preview", {"action": "status", "job": job}, [job])
            state = evidence.splitlines()[0].rsplit(" · ", 1)[-1]
            if state != "running" or (message and message in evidence):
                return state, evidence
            time.sleep(2)
        raise AssertionError(f"Preview did not progress: {evidence}")

    def clean(job):
        name = "pigo-preview-" + job
        for command in (["ps", "-aq", "--filter", f"label=io.x-k8s.kind.cluster={name}"],
                        ["network", "ls", "--filter", f"name=^{name}$", "-q"]):
            assert not subprocess.check_output([docker, "--host", "unix:///var/run/docker.sock", *command], text=True).strip(), name

    job = start()
    state, report = wait(job)
    assert state == "succeeded" and "available=1" in report and "were removed" in report, report
    clean(job)
    workload["spec"]["template"]["spec"]["containers"][0]["readinessProbe"] = {
        "exec": {"command": ["false"]}, "periodSeconds": 1,
    }
    workload["spec"]["progressDeadlineSeconds"] = 15
    manifest.write_text(json.dumps(workload))
    job = start()
    state, report = wait(job)
    assert state == "failed" and "Readiness probe failed" in report and "were removed" in report, report
    clean(job)
    job = start()
    state, report = wait(job, "Waiting for the preview Deployment")
    assert state == "running", report
    run("preview cancel", "preview", {"action": "cancel", "job": job}, ["Cancellation requested"])
    state, report = wait(job)
    assert state == "canceled" and "were removed" in report, report
    clean(job)
    print("Verified real kind preview success, readiness failure evidence, and cancellation cleanup.")


def main(pigo, agent):
    with tempfile.TemporaryDirectory(prefix="pigo-kube-smoke-") as tmp, ThreadingHTTPServer(("127.0.0.1", 0), Fixtures) as server:
        server.cases, server.results = {}, {}
        server.previous_unavailable = False
        root = Path(tmp).resolve()
        endpoint = f"http://127.0.0.1:{server.server_port}"
        (agent / "models.json").write_text(json.dumps({"providers": [{
            "id": "mock", "protocol": "openai-chat-completions", "endpoint": endpoint + "/model",
            "noAuth": True, "models": [{"id": "test", "contextTokens": 32000, "maxOutputTokens": 1024, "tools": True}],
        }]}))
        kubeconfig = root / "fixtures"
        fixture_kubeconfig(kubeconfig, endpoint)
        (agent / "pigo-kube.json").write_text(json.dumps({
            "kubeconfig": str(kubeconfig), "context": "fixture", "namespace": NS, "prometheus_url": endpoint,
        }))
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()

        def run(prompt, tool, args, expected, rejected=()):
            server.cases[prompt] = (tool, args)
            command = [str(pigo), "--agent-dir", str(agent), "--no-session", "--model", "mock/test", "-p", prompt]
            result = subprocess.run(command, cwd=root, capture_output=True, text=True, timeout=25)
            assert result.returncode == 0 and f"Kube smoke completed: {prompt}" in result.stdout, (result.stdout, result.stderr)
            result = server.results[prompt]
            assert result["status"] == "ok" and all(text in result["output"] for text in expected), result
            assert all(text not in result["output"] for text in (*rejected, SECRET, "kube-fixture-credential")), result
            return result["output"]

        try:
            run("rollout evidence", "rollout", {"deployment": "collector"},
                ["CrashLoopBackOff", "exit=7", "password=[redacted]", "Events unavailable (HTTP 403)", "BackOff"], ["foreign-pod"])
            run("flux revisions", "flux", {"kustomization": "checkout", "helm_release": "checkout"},
                ["main@sha1:old", "main@sha1:new", "HealthCheckFailed", "Source artifact revision", "chart=1.4.2", "outside the configured namespace"])
            run("collector forwarding", "collector", {"deployment": "collector"},
                ["Receiver accepted spans: 80.00", "Exporter failed span sends: 12.00", "Exporter sent spans: no usable samples", "exporter unavailable"])
            server.previous_unavailable = True
            run("log retrieval fallback", "rollout", {"deployment": "collector"},
                ["previous=true unavailable", "previous=false (untrusted)", "password=[redacted]"],
                ["containerd://missing"])
            if os.environ.get("PIGO_KUBE_KIND_CONFIG"):
                real_kind(Path(os.environ["PIGO_KUBE_KIND_CONFIG"]).resolve(), agent, run)
                print("Verified image pull failure, crash logs and readiness failure against real Kubernetes.")
            if os.environ.get("PIGO_KUBE_PREVIEW_KIND"):
                preview_kind(Path(os.environ["PIGO_KUBE_PREVIEW_KIND"]).resolve(), root, agent, run)
        finally:
            server.shutdown()
            thread.join()
    print("Verified Pigo Kube rollout, Flux revisions, and Collector counters through the installed extension.")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
