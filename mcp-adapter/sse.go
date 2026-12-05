package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type eventCursor struct {
	id    string
	retry time.Duration
}

func (c *mcpClient) readEventReply(ctx context.Context, resp *http.Response, id int) (rpcResponse, error) {
	const maxResumes = 8
	var cursor eventCursor
	budget := &io.LimitedReader{N: maxResponse + 1}
	for resumed := 0; ; resumed++ {
		budget.R = resp.Body
		reply, matched := cursor.read(budget, id)
		resp.Body.Close()

		if budget.N == 0 {
			return rpcResponse{}, errors.New("MCP event stream exceeds response size limit")
		}
		if matched {
			return reply, nil
		}
		if cursor.id == "" {
			return rpcResponse{}, errors.New("MCP event stream ended without a matching response or resume ID")
		}
		if resumed == maxResumes {
			return rpcResponse{}, errors.New("MCP event stream exceeded the reconnect limit")
		}
		timer := time.NewTimer(cursor.retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return rpcResponse{}, ctx.Err()
		case <-timer.C:
		}
		next, err := c.send(ctx, http.MethodGet, nil, cursor.id)
		if err != nil {
			return rpcResponse{}, fmt.Errorf("could not resume MCP event stream: %w", err)
		}
		if next.StatusCode < 200 || next.StatusCode >= 300 || responseMediaType(next) != "text/event-stream" {
			next.Body.Close()
			return rpcResponse{}, fmt.Errorf("MCP event stream resume expected SSE and received HTTP %d", next.StatusCode)
		}
		resp = next
	}
}

func (cursor *eventCursor) read(body io.Reader, id int) (rpcResponse, bool) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxResponse+1)
	var data strings.Builder
	eventID := cursor.id
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			cursor.id = eventID
			var reply rpcResponse
			if data.Len() > 0 && json.Unmarshal([]byte(data.String()), &reply) == nil && reply.JSONRPC == "2.0" && reply.ID == id && (reply.Result != nil || reply.Error != nil) {
				return reply, true
			}
			data.Reset()
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		case "id":
			if !strings.ContainsRune(value, 0) {
				eventID = value
			}
		case "retry":
			if millis, err := strconv.ParseUint(value, 10, 64); err == nil {
				// The operation deadline is shorter than this cap.
				cursor.retry = time.Duration(min(millis, uint64(time.Hour/time.Millisecond))) * time.Millisecond
			}
		}
	}
	return rpcResponse{}, false
}
