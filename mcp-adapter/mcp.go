package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const maxResponse = 2 << 20

type mcpClient struct {
	http    *http.Client
	server  serverConfig
	version string
	session string
	nextID  int
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func newHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *mcpClient) initialize(ctx context.Context) error {
	var init struct {
		Version      string `json:"protocolVersion"`
		Capabilities struct {
			Tools *struct{} `json:"tools"`
		} `json:"capabilities"`
	}
	err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    struct{}{},
		"clientInfo":      map[string]string{"name": "pigo-mcp-adapter", "version": extensionVersion},
	}, &init)
	if err != nil {
		return err
	}
	switch init.Version {
	case "2025-11-25", "2025-06-18", "2025-03-26":
		c.version = init.Version
	default:
		return errors.New("MCP server selected an unsupported protocol version")
	}
	if init.Capabilities.Tools == nil {
		return errors.New("MCP server does not advertise tools")
	}
	return c.rpc(ctx, "notifications/initialized", nil, nil)
}

func (c *mcpClient) send(ctx context.Context, method string, body []byte, lastEventID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.server.URL, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid MCP endpoint")
	}
	for name, value := range c.server.Headers {
		req.Header.Set(name, value)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	if method == http.MethodGet {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	if c.version != "" {
		req.Header.Set("MCP-Protocol-Version", c.version)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not connect to MCP server")
	}
	return resp, nil
}

func (c *mcpClient) rpc(ctx context.Context, method string, params any, result any) error {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	var id int
	if result != nil {
		c.nextID++
		id = c.nextID
		message["id"] = id
	}
	body, err := json.Marshal(message)
	if err != nil {
		return errors.New("could not encode MCP request")
	}
	resp, err := c.send(ctx, http.MethodPost, body, "")
	if err != nil {
		c.notifyCancellation(ctx, method, id)
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return fmt.Errorf("MCP %s returned HTTP %d", method, resp.StatusCode)
	}
	if method == "initialize" {
		c.session = resp.Header.Get("Mcp-Session-Id")
	}
	if result == nil {
		return resp.Body.Close()
	}
	reply, err := c.readReply(ctx, resp, id)
	if err != nil {
		if ctx.Err() != nil {
			c.notifyCancellation(ctx, method, id)
			return ctx.Err()
		}
		return fmt.Errorf("MCP %s: %w", method, err)
	}
	if reply.Error != nil {
		detail := c.rpcErrorDetail(reply.Error.Message)
		if detail != "" {
			return fmt.Errorf("MCP %s returned RPC error %d: %s", method, reply.Error.Code, detail)
		}
		return fmt.Errorf("MCP %s returned RPC error %d", method, reply.Error.Code)
	}
	if len(reply.Result) == 0 || bytes.Equal(reply.Result, []byte("null")) || json.Unmarshal(reply.Result, result) != nil {
		return fmt.Errorf("invalid MCP %s result", method)
	}
	return nil
}

func (c *mcpClient) rpcErrorDetail(message string) string {
	for name, value := range c.server.Headers {
		if value != "" {
			message = strings.ReplaceAll(message, value, "[redacted]")
		}
		if strings.EqualFold(name, "Authorization") {
			// Servers sometimes quote only the credential, without its scheme.
			if _, credential, ok := strings.Cut(value, " "); ok && strings.TrimSpace(credential) != "" {
				message = strings.ReplaceAll(message, strings.TrimSpace(credential), "[redacted]")
			}
		}
	}
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, message)
	return truncate(strings.TrimSpace(message), 512)
}

func (c *mcpClient) notifyCancellation(ctx context.Context, method string, id int) {
	if ctx.Err() == nil || id == 0 || method == "initialize" {
		return
	}
	notify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Millisecond)
	defer cancel()
	_ = c.rpc(notify, "notifications/cancelled", map[string]any{"requestId": id}, nil)
}

func (c *mcpClient) close(ctx context.Context) {
	if c.session == "" {
		return
	}
	budget := 300 * time.Millisecond
	if errors.Is(ctx.Err(), context.Canceled) {
		// The host gives the process about 100 ms after cancelling. Leave room
		// for the cancellation notification, which can use up to 60 ms.
		budget = 30 * time.Millisecond
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
	defer cancel()
	resp, err := c.send(cleanup, http.MethodDelete, nil, "")
	if err == nil {
		resp.Body.Close()
	}
}

func (c *mcpClient) readReply(ctx context.Context, resp *http.Response, id int) (rpcResponse, error) {
	contentType := responseMediaType(resp)
	if contentType == "text/event-stream" {
		return c.readEventReply(ctx, resp, id)
	}
	defer resp.Body.Close()
	if contentType != "application/json" {
		return rpcResponse{}, errors.New("expected an application/json or text/event-stream response")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return rpcResponse{}, errors.New("could not read MCP response within the size limit")
	}
	var reply rpcResponse
	if json.Unmarshal(data, &reply) != nil || reply.JSONRPC != "2.0" || reply.ID != id {
		return rpcResponse{}, errors.New("invalid JSON-RPC response")
	}
	return reply, nil
}

func responseMediaType(resp *http.Response) string {
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return contentType
}

func (c *mcpClient) listTools(ctx context.Context) ([]mcpTool, error) {
	var tools []mcpTool
	cursor := ""
	seen := map[string]bool{}
	for range 20 {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Tools      []mcpTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := c.rpc(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		tools = append(tools, page.Tools...)
		if len(tools) > 1024 {
			return nil, errors.New("MCP tool list exceeds 1024 entries")
		}
		cursor = page.NextCursor
		if cursor == "" {
			return tools, nil
		}
		if seen[cursor] {
			return nil, errors.New("MCP tool list repeated a page cursor")
		}
		seen[cursor] = true
	}
	return nil, errors.New("MCP tool list exceeds 20 pages")
}

func (c *mcpClient) callTool(ctx context.Context, name string, arguments map[string]json.RawMessage) (string, error) {
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments}, &result); err != nil {
		return "", err
	}
	var text []string
	for _, item := range result.Content {
		if item.Type == "text" {
			text = append(text, item.Text)
		}
	}
	output := strings.Join(text, "\n")
	if len(result.Structured) > 0 && output != string(result.Structured) {
		if output != "" {
			output += "\n"
		}
		output += string(result.Structured)
	}
	if result.IsError {
		if output == "" {
			return "", errors.New("MCP tool reported an error")
		}
		return "", fmt.Errorf("MCP tool reported an error: %s", output)
	}
	if output == "" {
		output = "MCP tool returned no text or structured content."
	}
	return output, nil
}
