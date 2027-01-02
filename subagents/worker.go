package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const workerIdle = 30 * time.Second

// The caller holds queue.lock until the job is durable. Reserve worker.lock
// before exec and pass the same open file to the worker, so two submitters
// never start competing consumers. Start failures leave no stranded job.
func queueJob(root *jobQueue, job workflowJob, automatic bool) error {
	if automatic {
		if err := ensureWorker(root); err != nil {
			return fmt.Errorf("could not start Subagents worker: %w", err)
		}
	}
	return saveJob(root, job)
}

func ensureWorker(root *jobQueue) error {
	lock, err := queueLock(root, "worker.lock", true)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "auto-worker", root.scope)
	// The host removes the extension's scratch directory and terminates the
	// tool process group after each call. Do not keep its pipes or environment.
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TMPDIR=/tmp", "HOME=/var/empty"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{lock}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func autoWorker(ctx context.Context, scope string, idle time.Duration) error {
	lock := os.NewFile(3, "worker.lock")
	if lock == nil {
		return errors.New("missing worker lock")
	}
	syscall.CloseOnExec(3)
	root, err := openQueue(scope)
	if err != nil {
		lock.Close()
		return err
	}
	defer root.Close()
	expected, err := root.Lstat("worker.lock")
	actual, statErr := lock.Stat()
	if err != nil || statErr != nil || !actual.Mode().IsRegular() || !os.SameFile(expected, actual) || syscall.Flock(3, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()
		return errors.New("invalid worker lock")
	}
	return serveQueue(ctx, root, lock, idle)
}
