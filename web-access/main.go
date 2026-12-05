package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"
)

const extensionVersion = "1.0.0"

type request struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		RequestID int             `json:"request_id"`
	} `json:"params"`
}

type response struct {
	ID     int               `json:"id"`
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
	serve(os.Stdin, os.Stdout, exaClient)
}

func serve(input io.ReadCloser, output io.Writer, client *http.Client) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	defer input.Close()
	requests := make(chan request)
	go readRequests(ctx, input, requests)
	encoder := json.NewEncoder(output)

	var pending <-chan response
	var callID int
	var cancelCall context.CancelFunc
	defer func() {
		if pending != nil {
			cancelCall()
			<-pending
		}
	}()
	for requests != nil || pending != nil {
		select {
		case result := <-pending:
			cancelCall()
			pending = nil
			if encoder.Encode(result) != nil {
				return
			}
		case req, ok := <-requests:
			if !ok {
				requests = nil
				continue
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
				res.Result = map[string]any{"protocol_version": 1, "extension_id": "web-access"}
			case "tool/call":
				if pending == nil {
					callCtx, cancel := context.WithCancel(ctx)
					results := make(chan response, 1)
					pending, callID, cancelCall = results, req.ID, cancel
					go func() { results <- response{ID: req.ID, Result: call(callCtx, client, req)} }()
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

func call(ctx context.Context, client *http.Client, req request) outcome {
	started := time.Now()
	args := searchArgs{Limit: 4}
	result := outcome{Status: "failed", Output: "Web search requires a query, an objective, and a limit between 1 and 6."}
	if req.Params.Name == "search" && json.Unmarshal(req.Params.Arguments, &args) == nil && args.validate() {
		result = search(ctx, client, exaEndpoint, args)
	}
	result.DurationMS = max(1, time.Since(started).Milliseconds())
	return result
}
