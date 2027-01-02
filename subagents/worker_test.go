package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Re-exec the test binary with the production lock hand-off and a short idle
// interval. The parent test still goes through the real submission path.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "auto-worker" {
		if autoWorker(context.Background(), os.Args[2], 400*time.Millisecond) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestAutomaticWorker(t *testing.T) {
	_, scope, args := workflowFixture(t)
	args.Background = true
	host := toolHost{SessionID: "test", Capabilities: []string{"background_worker"}}
	root, err := openQueue(scope)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	submit := func() string {
		msg, err := run(t.Context(), scope, "workflow", args, host)
		if err != nil {
			t.Error(err)
			return ""
		}
		return strings.TrimSuffix(strings.Fields(msg)[2], ".")
	}
	wait := func(id string) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		text, err := manageJobs(ctx, scope, host.SessionID, toolArgs{Action: "wait", ID: id})
		if err != nil || !strings.Contains(text, "succeeded") {
			t.Fatalf("%s %v", text, err)
		}
	}
	idle := func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			lock, err := queueLock(root, "worker.lock", true)
			if err == nil {
				lock.Close()
				return
			}
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatal(err)
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatal("worker did not release lock after idle timeout")
	}
	ids := make(chan string, 4)
	for range cap(ids) {
		go func() { ids <- submit() }()
	}
	submitted := make([]string, cap(ids))
	for i := range submitted {
		submitted[i] = <-ids
	}
	if t.Failed() {
		t.FailNow()
	}
	for _, id := range submitted {
		wait(id)
	}
	idle()
	id := submit()
	wait(id)
	idle()

	// Both control actions must wake a cold queue, even if the original
	// workflow came from a host that did not support automatic startup.
	if err := root.WriteFile(filepath.Join("transcripts", id, "1", id+".jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resumed, err := run(t.Context(), scope, "job_control", toolArgs{Action: "resume", ID: id, Task: "continue"}, host)
	if err != nil {
		t.Fatal(err)
	}
	wait(strings.Fields(resumed)[2])
	idle()
	legacy := toolHost{SessionID: host.SessionID}
	receipt, err := run(t.Context(), scope, "workflow", args, legacy)
	if err != nil {
		t.Fatal(err)
	}
	stopped := strings.TrimSuffix(strings.Fields(receipt)[2], ".")
	if _, err := run(t.Context(), scope, "job_control", toolArgs{Action: "stop", ID: stopped}, host); err != nil {
		t.Fatal(err)
	}
	retried, err := run(t.Context(), scope, "job_control", toolArgs{Action: "retry", ID: stopped}, host)
	if err != nil {
		t.Fatal(err)
	}
	wait(strings.Fields(retried)[2])
	idle()
}

func TestIdleWorkerClaimsLastMinuteJob(t *testing.T) {
	_, scope, args := workflowFixture(t)
	root, err := openQueue(scope)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	worker, err := queueLock(root, "worker.lock", true)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	args.Background = true
	if _, err := run(t.Context(), scope, "workflow", args, toolHost{Capabilities: []string{"background_worker"}}); err != nil {
		t.Fatal(err)
	}
	job, err := claimJob(root, worker)
	if err != nil || job.Status != "running" {
		t.Fatalf("expected pending work, got %q %v", job.Status, err)
	}
	if lock, err := queueLock(root, "worker.lock", true); !errors.Is(err, syscall.EWOULDBLOCK) {
		if lock != nil {
			lock.Close()
		}
		t.Fatal("idle exit released ownership with pending work")
	}
}

func TestConcurrentQueueLockCreation(t *testing.T) {
	for range 30 {
		scope := t.TempDir()
		start := make(chan struct{})
		done := make(chan error, 8)
		for range cap(done) {
			go func() {
				<-start
				root, err := openQueue(scope)
				if err == nil {
					var f *os.File
					f, err = queueLock(root, "queue.lock", false)
					if err == nil {
						err = f.Close()
					}
					root.Close()
				}
				done <- err
			}()
		}
		close(start)
		for range cap(done) {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
}
