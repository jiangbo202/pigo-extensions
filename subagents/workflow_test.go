package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func workflowFixture(t *testing.T) (configuration, string, toolArgs) {
	t.Helper()
	scope, workspace, child := t.TempDir(), t.TempDir(), t.TempDir()
	pigo := filepath.Join(child, "pigo")
	script := `#!/bin/sh
while [ "$#" -gt 0 ]; do
    if [ "$1" = "--session-dir" ]; then
        case "$2" in /*) ;; *) exit 1 ;; esac
        /bin/mkdir -p "$2" && /bin/cat scout-input.txt > "$2/child-input.txt" || exit 1
        shift
    fi
    shift
done
/bin/cat scout-input.txt
`
	if err := os.WriteFile(pigo, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "main.go"), []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := configuration{Workspace: workspace, AgentDir: child, Pigo: pigo, Model: "fake/fast",
		Agents: map[string]agentProfile{"planner": {Instructions: "Propose an outline."}}}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scope, configName), data, 0600); err != nil {
		t.Fatal(err)
	}
	tasks := `[{"agent":"scout","task":"first check","files":[{"path":"main.go"}]},
	           {"agent":"planner","task":"second check","files":[{"path":"main.go","start_line":2}]}]`
	return cfg, scope, toolArgs{Mode: "chain", TasksJSON: tasks}
}

func TestWorkflowChainAndParallel(t *testing.T) {
	_, scope, args := workflowFixture(t)
	for _, mode := range []string{"chain", "parallel"} {
		t.Run(mode, func(t *testing.T) {
			args.Mode = mode
			result, err := run(t.Context(), scope, "workflow", args, toolHost{})
			chained := strings.Contains(result, "Previous agent's summary")
			if err != nil || !strings.Contains(result, "Agent: planner") || !strings.Contains(result, "2 | func main") || chained != (mode == "chain") {
				t.Fatalf("result=%q err=%v", result, err)
			}
		})
	}
}

func TestWorkflowDAGGateBlocksDependents(t *testing.T) {
	_, scope, args := workflowFixture(t)
	args.Mode = "dag"
	args.TasksJSON = `[
		{"id":"first","agent":"scout","task":"read","files":[{"path":"main.go"}],"acceptance":{"reject":["func main"]}},
		{"id":"dependent","depends_on":["first"],"agent":"planner","task":"review","files":[{"path":"main.go"}]},
		{"id":"independent","agent":"oracle","task":"verify","files":[{"path":"main.go"}]}
	]`
	_, err := run(t.Context(), scope, "workflow", args, toolHost{})
	if err == nil || !strings.Contains(err.Error(), "acceptance check failed") ||
		!strings.Contains(err.Error(), `skipped because dependency "first" did not succeed`) ||
		!strings.Contains(err.Error(), "Agent: oracle\nSummary:") {
		t.Fatalf("unexpected DAG result: %v", err)
	}
	args.TasksJSON = strings.Replace(args.TasksJSON, `["first"]`, `["independent"]`, 1)
	if _, err := run(t.Context(), scope, "workflow", args, toolHost{}); err == nil || !strings.Contains(err.Error(), "earlier tasks") {
		t.Fatalf("forward dependency validation: %v", err)
	}
}

func TestWorkflowJobLifecycleAndSessionScope(t *testing.T) {
	_, scope, args := workflowFixture(t)
	scope, err := filepath.EvalSymlinks(scope)
	if err != nil {
		t.Fatal(err)
	}
	workerScope := filepath.Join(t.TempDir(), "profile-alias")
	if err := os.Symlink(scope, workerScope); err != nil {
		t.Fatal(err)
	}
	statusDir := filepath.Join(scope, "extension-status", "subagents")
	host := toolHost{SessionID: "parent", StatusPath: filepath.Join(statusDir, "parent.json"), TaskPath: filepath.Join(statusDir, "parent.tasks.json")}
	args.Background = true
	args.Label = "labeled chain"
	receipt, err := run(t.Context(), scope, "workflow", args, host)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSuffix(strings.Fields(receipt)[2], ".")
	if _, _, err := inspectJob(scope, "another-session", "status", id); err == nil {
		t.Fatal("job visible to another parent")
	}
	ctx, cancel := context.WithCancel(t.Context())
	worker := make(chan error, 1)
	go func() { worker <- workQueue(ctx, workerScope) }()
	wait, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	result, err := manageJobs(wait, scope, "parent", toolArgs{Action: "wait", ID: id})
	cancel()
	if workerErr := <-worker; workerErr != nil {
		t.Fatal(workerErr)
	}
	if err != nil || !strings.Contains(result, "succeeded") || !strings.Contains(result, "second check") || !strings.Contains(result, "labeled chain") {
		t.Fatalf("job did not finish: %q, %v", result, err)
	}
	data, err := os.ReadFile(host.StatusPath)
	if err != nil || string(data) != `{"queued":0,"running":0,"finished":1}` {
		t.Fatalf("unexpected host snapshot: %s %v", data, err)
	}
	tasks, err := os.ReadFile(host.TaskPath)
	if err != nil || !strings.Contains(string(tasks), `"state":"succeeded"`) {
		t.Fatalf("unexpected task snapshot: %s %v", tasks, err)
	}
	inputPath := filepath.Join(scope, jobDirectory, "transcripts", id, "2", "child-input.txt")
	input, err := os.ReadFile(inputPath)
	if err != nil || !strings.Contains(string(input), "second check") {
		t.Fatalf("child did not receive the absolute transcript directory: %s %v", input, err)
	}
	if _, _, err := inspectJob(scope, "parent", "delete", id); err != nil {
		t.Fatal(err)
	}
	receipt, err = run(t.Context(), scope, "workflow", args, host)
	if err != nil {
		t.Fatal(err)
	}
	id = strings.TrimSuffix(strings.Fields(receipt)[2], ".")
	if result, _, err := inspectJob(scope, "parent", "stop", id); err != nil || !strings.Contains(result, "canceled") {
		t.Fatalf("queued stop: %q %v", result, err)
	}
	retry, err := run(t.Context(), scope, "job_control", toolArgs{Action: "retry", ID: id}, host)
	if err != nil || !strings.HasPrefix(retry, "Queued retry ") || !strings.HasSuffix(retry, id+".") {
		t.Fatalf("retry: %q %v", retry, err)
	}
	retryID := strings.Fields(retry)[2]
	if result, pending, err := inspectJob(scope, "parent", "status", retryID); err != nil || !pending || !strings.Contains(result, "queued") {
		t.Fatalf("retry status: %q %v", result, err)
	}
	if result, _, err := inspectJob(scope, "parent", "status", id); err != nil || !strings.Contains(result, "canceled") {
		t.Fatalf("original status after retry: %q %v", result, err)
	}
}
