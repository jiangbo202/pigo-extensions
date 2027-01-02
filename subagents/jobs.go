package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const jobDirectory = "subagents-jobs"

var validJobID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

type workflowJob struct {
	ID          string    `json:"id"`
	Owner       string    `json:"session_id,omitempty"`
	Status      string    `json:"status"`
	Host        toolHost  `json:"host"`
	Args        toolArgs  `json:"args"`
	Result      string    `json:"result,omitempty"`
	ResumeID    string    `json:"resume_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt int64     `json:"completed_at,omitempty"`
	Label       string    `json:"label,omitempty"`
	Delivery    string    `json:"delivery,omitempty"`
}

type jobQueue struct {
	*os.Root
	parent *os.Root
	scope  string
}

func (q *jobQueue) Close() error {
	return errors.Join(q.Root.Close(), q.parent.Close())
}

func openQueue(scope string) (*jobQueue, error) {
	if !filepath.IsAbs(scope) || filepath.Base(scope) == ".pigo" {
		return nil, errors.New("Subagents jobs require a user agent directory")
	}
	// The host passes a canonical status path, while operators may launch a
	// worker using a symlinked spelling of the same agent directory.
	resolved, err := filepath.EvalSymlinks(scope)
	if err != nil {
		return nil, err
	}
	if filepath.Base(resolved) == ".pigo" {
		return nil, errors.New("Subagents jobs require a user agent directory")
	}
	parent, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, err
	}
	var queue *os.Root
	defer func() {
		if queue == nil {
			_ = parent.Close()
		}
	}()
	if err := parent.Mkdir(jobDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(jobDirectory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("Subagents job directory must be a private directory")
	}
	queue, err = parent.OpenRoot(jobDirectory)
	if err != nil {
		return nil, err
	}
	return &jobQueue{Root: queue, parent: parent, scope: resolved}, nil
}

func queueLock(root *jobQueue, name string, nonblocking bool) (*os.File, error) {
	// Multiple submitters can race on the first open. If another process
	// created the lock, open that same file without following symlinks.
	const flags = os.O_RDWR | syscall.O_NOFOLLOW
	lock, err := root.OpenFile(name, flags|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
		lock, err = root.OpenFile(name, flags, 0)
	}
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX | syscall.LOCK_NB
	if !nonblocking {
		// Queue metadata operations are short, but keep a ceiling even when
		// another process is suspended with the metadata lock held.
		for range 40 {
			if err := syscall.Flock(int(lock.Fd()), mode); err == nil {
				return lock, nil
			} else if !errors.Is(err, syscall.EWOULDBLOCK) {
				lock.Close()
				return nil, err
			}
			time.Sleep(10 * time.Millisecond)
		}
		lock.Close()
		return nil, errors.New("Subagents queue is busy")
	}
	if err := syscall.Flock(int(lock.Fd()), mode); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func saveJob(root *jobQueue, job workflowJob) error {
	if job.CompletedAt == 0 {
		switch job.Status {
		case "succeeded", "failed", "canceled", "interrupted":
			job.CompletedAt = time.Now().UnixMilli()
		}
	}
	data, err := json.Marshal(job)
	if err != nil {
		return err
	}
	name := "stage-" + rand.Text()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := root.Rename(name, job.ID+".json"); err != nil {
		return err
	}
	publishJobStatus(root, job.Host)
	return nil
}

func loadJob(root *jobQueue, id string) (workflowJob, error) {
	var job workflowJob
	if !validJobID.MatchString(id) {
		return job, errors.New("invalid workflow job ID")
	}
	info, err := root.Lstat(id + ".json")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return job, errors.New("workflow job unavailable")
	}
	file, err := root.OpenFile(id+".json", os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return job, errors.New("workflow job unavailable")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (128<<10)+1))
	if err != nil || len(data) > 128<<10 || json.Unmarshal(data, &job) != nil || job.ID != id {
		return job, errors.New("invalid workflow job record")
	}
	return job, nil
}

func jobIDs(root *jobQueue) ([]string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if ok && validJobID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func enqueueWorkflow(scope string, host toolHost, args toolArgs, delivery string) (string, error) {
	root, err := openQueue(scope)
	if err != nil {
		return "", err
	}
	defer root.Close()
	lock, err := queueLock(root, "queue.lock", false)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	ids, err := jobIDs(root)
	if err != nil {
		return "", err
	}
	if len(ids) >= 100 {
		return "", errors.New("Subagents queue is full; delete completed jobs")
	}
	args.Background = false
	label := strings.TrimSpace(args.Label)
	if len(label) > 128 || strings.ContainsAny(label, "\r\n\t\x1b") {
		return "", errors.New("use a single-line workflow label of at most 128 bytes")
	}
	if !slices.Contains(host.Capabilities, "task_messages") {
		delivery = ""
	} else if delivery == "steer" && !slices.Contains(host.Capabilities, "task_steering") {
		delivery = "follow_up"
	}
	job := workflowJob{ID: rand.Text(), Owner: host.SessionID, Status: "queued", Host: host, Args: args, CreatedAt: time.Now().UTC(), Label: label, Delivery: delivery}
	if err := queueJob(root, job, args.autoWorker); err != nil {
		return "", err
	}
	if args.autoWorker {
		return fmt.Sprintf("Queued workflow %s. Worker active.", job.ID), nil
	}
	return fmt.Sprintf("Queued workflow %s. Start the Subagents worker for this agent directory if it is not running.", job.ID), nil
}

func manageJobs(ctx context.Context, scope, owner string, args toolArgs) (string, error) {
	if args.Action == "resume" {
		return resumeJob(scope, owner, args)
	}
	if args.Action == "transcript" {
		return readJobTranscript(scope, owner, args.ID, args.Step)
	}
	if args.Action == "wait" {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			result, pending, err := inspectJob(scope, owner, "status", args.ID)
			if err != nil || !pending {
				return result, err
			}
			select {
			case <-ctx.Done():
				return result, nil
			case <-ticker.C:
			}
		}
	}
	result, _, err := jobAction(scope, owner, args)
	return result, err
}

func inspectJob(scope, owner, action, id string) (string, bool, error) {
	return jobAction(scope, owner, toolArgs{Action: action, ID: id})
}

func jobAction(scope, owner string, args toolArgs) (string, bool, error) {
	action, id := args.Action, args.ID
	root, err := openQueue(scope)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	lock, err := queueLock(root, "queue.lock", false)
	if err != nil {
		return "", false, err
	}
	defer lock.Close()
	if action == "list" {
		ids, err := jobIDs(root)
		if err != nil {
			return "", false, err
		}
		var output strings.Builder
		for _, id := range ids {
			if job, err := loadJob(root, id); err == nil && job.Owner == owner {
				fmt.Fprintf(&output, "%s %s", job.ID, job.Status)
				if job.Label != "" {
					fmt.Fprintf(&output, " %q", job.Label)
				}
				output.WriteByte('\n')
			}
		}
		if output.Len() == 0 {
			return "No workflows for this session.", false, nil
		}
		return output.String(), false, nil
	}
	job, err := loadJob(root, id)
	if err != nil || job.Owner != owner {
		return "", false, errors.New("workflow job unavailable in this session")
	}
	pending := slices.Contains([]string{"queued", "running", "stopping"}, job.Status)
	switch action {
	case "status":
	case "stop":
		if job.Status == "queued" {
			job.Status = "canceled"
		} else if job.Status == "running" {
			job.Status = "stopping"
		}
		if err := saveJob(root, job); err != nil {
			return "", false, err
		}
	case "retry":
		if !slices.Contains([]string{"failed", "canceled", "interrupted"}, job.Status) || job.ResumeID != "" {
			return "", false, errors.New("retry requires a failed, canceled, or interrupted workflow without a resumed transcript")
		}
		ids, err := jobIDs(root)
		if err != nil || len(ids) >= 100 {
			return "", false, errors.New("Subagents queue unavailable or full")
		}
		previousID := job.ID
		job.ID, job.Status, job.Result, job.CreatedAt = rand.Text(), "queued", "", time.Now().UTC()
		job.CompletedAt = 0
		if err := queueJob(root, job, args.autoWorker); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("Queued retry %s from workflow %s.", job.ID, previousID), false, nil
	case "delete":
		if pending {
			return "", false, errors.New("stop the workflow before deleting it")
		}
		if err := root.RemoveAll(filepath.Join("transcripts", job.ID)); err != nil {
			return "", false, err
		}
		if err := root.Remove(job.ID + ".json"); err != nil {
			return "", false, err
		}
		publishJobStatus(root, job.Host)
		return "Deleted workflow " + job.ID, false, nil
	default:
		return "", false, errors.New("action must be list, status, wait, stop, retry, or delete")
	}
	header := fmt.Sprintf("%s %s", job.ID, job.Status)
	if job.Label != "" {
		header += fmt.Sprintf(" %q", job.Label)
	}
	return strings.TrimSpace(header + "\n" + job.Result), pending, nil
}

func workQueue(ctx context.Context, scope string) error {
	root, err := openQueue(scope)
	if err != nil {
		return err
	}
	defer root.Close()
	worker, err := queueLock(root, "worker.lock", true)
	if err != nil {
		return fmt.Errorf("could not acquire Subagents worker lock: %w", err)
	}
	return serveQueue(ctx, root, worker, 0)
}

func serveQueue(ctx context.Context, root *jobQueue, worker *os.File, idle time.Duration) error {
	defer worker.Close()
	lastActive := time.Now()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var release *os.File
		if idle > 0 && time.Since(lastActive) >= idle {
			release = worker
		}
		job, err := claimJob(root, release)
		if err != nil {
			return err
		}
		if job.ID == "" && release != nil {
			return nil
		}
		if job.ID != "" {
			if err := executeJob(ctx, root, job); err != nil {
				return err
			}
			lastActive = time.Now()
			continue
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}

func claimJob(root *jobQueue, release *os.File) (workflowJob, error) {
	lock, err := queueLock(root, "queue.lock", false)
	if err != nil {
		return workflowJob{}, err
	}
	defer lock.Close()
	ids, err := jobIDs(root)
	if err != nil {
		return workflowJob{}, err
	}
	var next workflowJob
	for _, id := range ids {
		job, err := loadJob(root, id)
		if err != nil {
			continue
		}
		switch job.Status {
		case "queued":
			if next.ID == "" || job.CreatedAt.Before(next.CreatedAt) {
				next = job
			}
		case "running", "stopping":
			// The singleton worker lock proves the previous owner has exited.
			job.Status, job.Result = "interrupted", "The worker exited before recording a result."
			if err := saveJob(root, job); err != nil {
				return workflowJob{}, err
			}
		}
	}
	if next.ID == "" {
		// Release ownership while queue.lock still excludes producers. A concurrent
		// enqueue either gets claimed above or observes an unlocked worker.lock.
		if release != nil {
			return workflowJob{}, release.Close()
		}
		return workflowJob{}, nil
	}
	next.Status = "running"
	return next, saveJob(root, next)
}

func executeJob(ctx context.Context, root *jobQueue, job workflowJob) error {
	jobCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return
			case <-ticker.C:
				state, err := loadJob(root, job.ID)
				if err == nil && state.Status == "stopping" {
					cancel()
				}
			}
		}
	}()
	job.Args.Background = false
	result, runErr := runBackgroundWorkflow(jobCtx, root, job)
	cancel()
	<-done

	lock, err := queueLock(root, "queue.lock", false)
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := loadJob(root, job.ID)
	if err != nil {
		return err
	}
	job.Status, job.Result = "succeeded", result
	if runErr != nil {
		job.Status, job.Result = "failed", runErr.Error()
	}
	if state.Status == "stopping" {
		job.Status = "canceled"
	} else if ctx.Err() != nil {
		job.Status = "interrupted"
	}
	job.Result = clip(job.Result, 15<<10)
	return saveJob(root, job)
}

// A status snapshot is optional and must never affect workflow execution.
func publishJobStatus(queue *jobQueue, host toolHost) {
	if !validStatusSession.MatchString(host.SessionID) {
		return
	}
	relative := filepath.Join("extension-status", extensionID, host.SessionID+".json")
	if host.StatusPath != filepath.Join(queue.scope, relative) {
		return
	}
	parent := queue.parent
	if err := parent.MkdirAll(filepath.Dir(relative), 0700); err != nil {
		return
	}
	ids, err := jobIDs(queue)
	if err != nil {
		return
	}
	var counts struct {
		Queued   int `json:"queued"`
		Running  int `json:"running"`
		Finished int `json:"finished"`
	}
	type taskRow struct {
		ID          string `json:"id"`
		Label       string `json:"label,omitempty"`
		State       string `json:"state"`
		CompletedAt int64  `json:"completed_at_ms,omitempty"`
		Delivery    string `json:"delivery,omitempty"`
		Completion  string `json:"completion,omitempty"`
	}
	tasks := make([]taskRow, 0, len(ids))
	for _, id := range ids {
		job, err := loadJob(queue, id)
		if err != nil || job.Owner != host.SessionID {
			continue
		}
		label := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, job.Label)
		task := taskRow{ID: id, Label: label, State: job.Status, CompletedAt: job.CompletedAt, Delivery: job.Delivery}
		if task.CompletedAt > 0 && task.Delivery != "" && task.Delivery != "off" {
			const action = "Parent action: Use subagents__jobs with action=status and this task ID to read the full result if needed."
			task.Completion = action
			if preview := strings.Join(strings.Fields(job.Result), " "); preview != "" {
				task.Completion = fmt.Sprintf("Child output preview (unverified): %q\n%s", clip(preview, 160), action)
				if len(task.Completion) > 512 {
					task.Completion = action
				}
			}
		}
		tasks = append(tasks, task)
		switch job.Status {
		case "queued":
			counts.Queued++
		case "running", "stopping":
			counts.Running++
		default:
			counts.Finished++
		}
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return
	}
	writeSnapshot(parent, relative, data)
	taskPath := strings.TrimSuffix(relative, ".json") + ".tasks.json"
	if host.TaskPath != filepath.Join(queue.scope, taskPath) {
		return
	}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(tasks) != nil {
		return
	}
	if body.Len() > 32<<10 {
		body.Reset()
		for i := range tasks {
			tasks[i].Completion = ""
		}
		if encoder.Encode(tasks) != nil {
			return
		}
	}
	if body.Len() > 32<<10 {
		body.Reset()
		for i := range tasks {
			tasks[i].Label = ""
		}
		if encoder.Encode(tasks) != nil {
			return
		}
	}
	if body.Len() <= 32<<10 {
		writeSnapshot(parent, taskPath, body.Bytes())
	}
}

func writeSnapshot(parent *os.Root, path string, data []byte) {
	stage := filepath.Join(filepath.Dir(path), "stage-"+rand.Text())
	file, err := parent.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	defer parent.Remove(stage)
	_, err = file.Write(data)
	if errors.Join(err, file.Close()) == nil {
		_ = parent.Rename(stage, path)
	}
}

var validStatusSession = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)

func runBackgroundWorkflow(ctx context.Context, queue *jobQueue, job workflowJob) (string, error) {
	cfg, err := readConfig(queue.scope, job.Host)
	if err != nil {
		return "", err
	}
	profiles, err := cfg.profiles()
	if err != nil {
		return "", err
	}
	workspace, err := os.OpenRoot(cfg.Workspace)
	if err != nil {
		return "", err
	}
	defer workspace.Close()
	relative := filepath.Join("transcripts", job.ID)
	if err := queue.MkdirAll(relative, 0700); err != nil {
		return "", err
	}
	transcripts, err := queue.OpenRoot(relative)
	if err != nil {
		return "", err
	}
	defer transcripts.Close()
	// Root.Name on Go 1.25 can return just the relative OpenRoot argument.
	sessionDir := filepath.Join(queue.scope, jobDirectory, relative)
	return cfg.workflow(ctx, queue.scope, workspace, profiles, job.Args, sessionDir, job.ResumeID)
}

func readJobTranscript(scope, owner, id string, step int) (string, error) {
	if step == 0 {
		step = 1
	}
	if step < 1 || step > maxWorkflowTasks {
		return "", errors.New("choose a workflow step from 1 to 4")
	}
	root, err := openQueue(scope)
	if err != nil {
		return "", err
	}
	defer root.Close()
	job, err := loadJob(root, id)
	if err != nil || job.Owner != owner {
		return "", errors.New("workflow job unavailable in this session")
	}
	path, err := transcriptPath(root, id, step)
	if err != nil {
		return "", err
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("invalid child transcript")
	}
	if info.Size() > 12<<10 {
		if _, err := file.Seek(-(12 << 10), io.SeekEnd); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, 12<<10))
	return strings.ToValidUTF8(string(data), ""), err
}

func transcriptPath(root *jobQueue, id string, step int) (string, error) {
	directory := filepath.Join("transcripts", id, fmt.Sprint(step))
	entries, err := fs.ReadDir(root.FS(), directory)
	if err != nil {
		return "", errors.New("no transcript was recorded for this step")
	}
	for _, entry := range entries {
		sessionID, ok := strings.CutSuffix(entry.Name(), ".jsonl")
		if entry.Type().IsRegular() && ok && validJobID.MatchString(sessionID) {
			return filepath.Join(directory, entry.Name()), nil
		}
	}
	return "", errors.New("no transcript was recorded for this step")
}

func resumeJob(scope, owner string, args toolArgs) (string, error) {
	step := args.Step
	if step == 0 {
		step = 1
	}
	if step < 1 || step > maxWorkflowTasks || strings.TrimSpace(args.Task) == "" || len(args.Task) > 4000 {
		return "", errors.New("choose a valid step and a follow-up task of at most 4000 bytes")
	}
	root, err := openQueue(scope)
	if err != nil {
		return "", err
	}
	defer root.Close()
	lock, err := queueLock(root, "queue.lock", false)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	original, err := loadJob(root, args.ID)
	if err != nil || original.Owner != owner || original.Status != "succeeded" {
		return "", errors.New("resume requires a successful workflow in this session")
	}
	var tasks []taskSpec
	if json.Unmarshal([]byte(original.Args.TasksJSON), &tasks) != nil || step > len(tasks) {
		return "", errors.New("the selected workflow step is unavailable")
	}
	ids, err := jobIDs(root)
	if err != nil || len(ids) >= 100 {
		return "", errors.New("Subagents queue unavailable or full")
	}
	oldPath, err := transcriptPath(root, original.ID, step)
	if err != nil {
		return "", err
	}
	spec := tasks[step-1]
	spec.Task = args.Task
	spec.ID, spec.DependsOn = "", nil
	data, err := json.Marshal([]taskSpec{spec})
	if err != nil {
		return "", err
	}
	id := rand.Text()
	dir := filepath.Join("transcripts", id)
	sessionName := filepath.Base(oldPath)
	if err := root.MkdirAll(filepath.Join(dir, "1"), 0700); err != nil {
		return "", err
	}
	if err := copyTranscript(root, oldPath, filepath.Join(dir, "1", sessionName)); err != nil {
		root.RemoveAll(dir)
		return "", err
	}
	job := workflowJob{ID: id, Owner: owner, Status: "queued", Host: original.Host, CreatedAt: time.Now().UTC(), Label: original.Label, Delivery: original.Delivery,
		Args: toolArgs{Mode: "single", TasksJSON: string(data)}, ResumeID: strings.TrimSuffix(sessionName, ".jsonl")}
	if err := queueJob(root, job, args.autoWorker); err != nil {
		root.RemoveAll(dir)
		return "", err
	}
	return fmt.Sprintf("Queued continuation %s from workflow %s step %d.", id, original.ID, step), nil
}

func copyTranscript(root *jobQueue, source, destination string) error {
	in, err := root.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	const maxTranscript = 16 << 20
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTranscript {
		return errors.New("child transcript is invalid or exceeds 16 MiB")
	}
	out, err := root.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, maxTranscript+1))
	closeErr := out.Close()
	if n > maxTranscript {
		return errors.New("child transcript exceeds 16 MiB")
	}
	return errors.Join(err, closeErr)
}
