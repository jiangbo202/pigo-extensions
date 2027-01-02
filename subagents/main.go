package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const extensionID = "subagents"

type toolHost struct {
	ModelSocket  string   `json:"model_socket,omitempty"`
	Pigo         string   `json:"pigo,omitempty"`
	Thinking     string   `json:"thinking,omitempty"`
	Fast         bool     `json:"fast,omitempty"`
	Workspace    string   `json:"workspace"`
	Model        string   `json:"model"`
	SessionID    string   `json:"session_id"`
	StatusPath   string   `json:"status_path"`
	TaskPath     string   `json:"task_path,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type request struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		RequestID int             `json:"request_id"`
		Host      toolHost        `json:"host"`
		SessionID string          `json:"session_id"`
		TaskID    string          `json:"task_id"`
	} `json:"params"`
}

type response struct {
	ID     int               `json:"id,omitempty"`
	Method string            `json:"method,omitempty"`
	Params any               `json:"params,omitempty"`
	Result any               `json:"result,omitempty"`
	Error  map[string]string `json:"error,omitempty"`
}

type outcome struct {
	Status     string `json:"status"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

func main() {
	if len(os.Args) == 3 && (os.Args[1] == "worker" || os.Args[1] == "auto-worker") {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		var err error
		if os.Args[1] == "auto-worker" {
			err = autoWorker(ctx, os.Args[2], workerIdle)
		} else {
			err = workQueue(ctx, os.Args[2])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	scope := filepath.Clean(filepath.Join(filepath.Dir(executable), "..", "..", "..", "..", ".."))
	serve(os.Stdin, os.Stdout, scope)
}

func serve(input io.ReadCloser, output io.Writer, scope string) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	defer input.Close()
	requests := make(chan request)
	go readRequests(ctx, input, requests)
	encoder := json.NewEncoder(output)

	var pending <-chan response
	progress := make(chan response)
	var callID int
	var cancelCall context.CancelFunc
	defer func() {
		if pending != nil {
			cancelCall()
			<-pending
		}
	}()
	for {
		select {
		case update := <-progress:
			if encoder.Encode(update) != nil {
				return
			}
		case result := <-pending:
			cancelCall()
			pending = nil
			if encoder.Encode(result) != nil {
				return
			}
		case req, ok := <-requests:
			if !ok {
				return
			}
			res := response{ID: req.ID}
			switch req.Method {
			case "shutdown":
				return
			case "cancel":
				if pending != nil && req.Params.RequestID == callID {
					return
				}
				continue
			case "initialize":
				res.Result = map[string]any{"protocol_version": 1, "extension_id": extensionID}
			case "task/inspect":
				if !validStatusSession.MatchString(req.Params.SessionID) {
					res.Error = map[string]string{"code": "invalid_session"}
				} else if text, _, err := inspectJob(scope, req.Params.SessionID, "status", req.Params.TaskID); err == nil {
					res.Result = map[string]string{"text": clip(text, 16<<10)}
				} else {
					res.Error = map[string]string{"code": "task_unavailable"}
				}
			case "tool/call":
				if pending == nil {
					callCtx, cancel := context.WithCancel(ctx)
					if slices.Contains(req.Params.Host.Capabilities, "tool_progress") {
						callCtx = context.WithValue(callCtx, progressKey{}, func(ctx context.Context, text string) {
							select {
							case progress <- response{Method: "tool/progress", Params: map[string]any{"request_id": req.ID, "text": text}}:
							case <-ctx.Done():
							}
						})
					}
					results := make(chan response, 1)
					pending, callID, cancelCall = results, req.ID, cancel
					go func() { results <- response{ID: req.ID, Result: call(callCtx, scope, req)} }()
					continue
				}
				res.Error = map[string]string{"code": "busy"}
			default:
				res.Error = map[string]string{"code": "unknown_method"}
			}
			if encoder.Encode(res) != nil {
				return
			}
		}
	}
}

type progressKey struct{}

func reportProgress(ctx context.Context, text string) {
	if report, ok := ctx.Value(progressKey{}).(func(context.Context, string)); ok {
		report(ctx, text)
	}
}

func readRequests(ctx context.Context, input io.Reader, requests chan<- request) {
	defer close(requests)
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 128<<10)
	for scanner.Scan() {
		var req request
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			return
		}
		select {
		case requests <- req:
		case <-ctx.Done():
			return
		}
	}
}

func call(ctx context.Context, scope string, req request) outcome {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	result := outcome{Status: "failed", Output: "Invalid Subagents arguments."}
	var args toolArgs
	if json.Unmarshal(req.Params.Arguments, &args) == nil {
		output, err := run(ctx, scope, req.Params.Name, args, req.Params.Host)
		if err != nil {
			result.Output = err.Error()
		} else {
			result.Status, result.Output = "ok", output
		}
	}
	const maxOutput = 16 << 10
	if len(result.Output) > maxOutput {
		result.Output = strings.ToValidUTF8(result.Output[:maxOutput], "")
		result.Truncated = true
	}
	result.DurationMS = max(1, time.Since(started).Milliseconds())
	return result
}
