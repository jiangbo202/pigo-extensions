package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCancellationNotifiesServer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := serverConfig{URL: "https://example.test/mcp"}
	conn := mcpClient{server: server, version: "2025-06-18", session: "sample"}
	var methods []string
	conn.http = &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			methods = append(methods, req.Method)
			if req.Context().Err() != nil || req.Header.Get("Mcp-Session-Id") != "sample" {
				t.Errorf("invalid cleanup request: %v", req.Context().Err())
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		}
		var message struct {
			Method string `json:"method"`
			Params struct {
				RequestID int `json:"requestId"`
			} `json:"params"`
		}
		if err := json.NewDecoder(req.Body).Decode(&message); err != nil {
			t.Fatal(err)
		}
		methods = append(methods, message.Method)
		if message.Method == "tools/call" {
			cancel()
			return nil, req.Context().Err()
		}
		if message.Method != "notifications/cancelled" || message.Params.RequestID != 1 ||
			req.Header.Get("Mcp-Session-Id") != "sample" || req.Context().Err() != nil {
			t.Errorf("unexpected cancellation: %+v", message)
		}
		return &http.Response{StatusCode: 202, Body: http.NoBody}, nil
	})}
	_, err := conn.callTool(ctx, "read_docs", nil)
	conn.close(ctx)
	if !errors.Is(err, context.Canceled) || strings.Join(methods, ",") != "tools/call,notifications/cancelled,DELETE" {
		t.Fatalf("err=%v methods=%v", err, methods)
	}
}

func TestReadReplyRejectsInvalidOrOversizedResponse(t *testing.T) {
	for name, body := range map[string]string{
		"wrong ID":  `{"jsonrpc":"2.0","id":2,"result":{}}`,
		"too large": strings.Repeat(" ", maxResponse+1),
	} {
		t.Run(name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
			if _, err := (&mcpClient{}).readReply(t.Context(), resp, 1); err == nil {
				t.Fatal("accepted an invalid response")
			}
		})
	}
}

func TestReadConfigRejectsProjectAndNonPrivateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(dir); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("wanted a private config error, got %v", err)
	}
	if _, err := readConfig(filepath.Join(dir, ".pigo")); err == nil || !strings.Contains(err.Error(), "user scope") {
		t.Fatalf("wanted a project scope error, got %v", err)
	}
}

func TestURLValidationAndRedirectPolicy(t *testing.T) {
	for _, endpoint := range []string{"http://example.test/mcp", "https://name:pass@example.test/mcp", "file:///tmp/mcp"} {
		if err := (serverConfig{URL: endpoint, AllowTools: []string{"read_docs"}}).validate(); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	if err := (serverConfig{URL: "http://[::1]:8080/mcp", AllowTools: []string{"read_docs"}}).validate(); err != nil {
		t.Fatal(err)
	}
	if err := newHTTPClient().CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirect policy returned %v", err)
	}
}

func TestHostProtocolHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	input, output := io.Pipe()
	t.Cleanup(func() { input.Close(); output.Close() })
	done := make(chan string, 1)
	go func() {
		var reply strings.Builder
		serve(input, &reply, nil, "")
		done <- reply.String()
	}()
	if _, err := io.WriteString(output, "{\"id\":1,\"method\":\"initialize\"}\n"); err != nil {
		t.Fatal(err)
	}
	output.Close()
	select {
	case reply := <-done:
		if !strings.Contains(reply, `"extension_id":"mcp-adapter"`) {
			t.Fatalf("unexpected handshake: %s", reply)
		}
	case <-ctx.Done():
		t.Fatal("extension did not finish its handshake")
	}
}

func TestExpiredSessionContextStillAllowsClose(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	sent := false
	conn := mcpClient{
		server: serverConfig{URL: "https://example.test/mcp"}, session: "expired",
		http: &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			sent = true
			if req.Context().Err() != nil || req.Method != http.MethodDelete || req.Header.Get("Mcp-Session-Id") != "expired" {
				t.Errorf("unexpected cleanup request: %s, %v", req.Method, req.Context().Err())
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})},
	}
	conn.close(ctx)
	if !sent {
		t.Fatal("deadline prevented MCP session cleanup")
	}
}

func TestRPCErrorPreservesBoundedDiagnostic(t *testing.T) {
	conn := mcpClient{
		server: serverConfig{URL: "https://example.test/mcp", Headers: map[string]string{"Authorization": "Bearer secret-value"}},
		http: &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			response := `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Send arguments.text. secret-value.\u001b ` +
				strings.Repeat("字", 512) + `"}}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(response))}, nil
		})},
	}
	_, err := conn.callTool(t.Context(), "echo", nil)
	if err == nil || !strings.Contains(err.Error(), "-32602: Send arguments.text.") ||
		strings.Contains(err.Error(), "secret-value") || strings.ContainsRune(err.Error(), 0x1b) || len(err.Error()) > 560 {
		t.Fatalf("unexpected RPC error: %v", err)
	}
}

func TestMissingConfigNamesPathAndOptions(t *testing.T) {
	dir := t.TempDir()
	_, err := readConfig(dir)
	for _, expected := range []string{filepath.Join(dir, configFile), "0600", "Streamable HTTP url", "allowTools"} {
		if err == nil || !strings.Contains(err.Error(), expected) {
			t.Fatalf("configuration error omitted %q: %v", expected, err)
		}
	}
}

func TestMCPStreamWaitsForRetryAndUsesLastCompleteEventID(t *testing.T) {
	sent := time.Now()
	conn := mcpClient{
		server: serverConfig{URL: "https://example.test/mcp"}, version: "2025-11-25", session: "sample",
		http: &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.Header.Get("Last-Event-ID") != "ready" ||
				req.Header.Get("Mcp-Session-Id") != "sample" || req.Header.Get("MCP-Protocol-Version") != "2025-11-25" ||
				req.Header.Get("Accept") != "text/event-stream" || time.Since(sent) < 10*time.Millisecond {
				t.Errorf("invalid resume request: %s, %v", req.Method, req.Header)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader("id: final\ndata: " + `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n\n"))}, nil
		})},
	}
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader("id: ready\ndata:\n\nretry: 10\n\nid: incomplete\n"))}
	reply, err := conn.readReply(t.Context(), resp, 1)
	if err != nil || string(reply.Result) != "{}" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
}
