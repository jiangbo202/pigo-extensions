package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const searchRequest = `{"id":2,"method":"tool/call","params":{"name":"search","arguments":{"query":"Go","objective":"Release"}}}`

func TestServeCancelsActiveHTTP(t *testing.T) {
	input, host := io.Pipe()
	defer host.Close()
	started, canceled := make(chan struct{}), make(chan struct{})
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			close(started)
			<-req.Context().Done()
			close(canceled)
			return nil, req.Context().Err()
		}),
	}
	var output bytes.Buffer
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		serve(input, &output, client)
	}()
	if _, err := io.WriteString(host, searchRequest+"\n"); err != nil {
		t.Fatal(err)
	}
	await := func(signal <-chan struct{}, message string) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(time.Second):
			t.Fatal(message)
		}
	}
	await(started, "search did not reach HTTP client")
	if _, err := io.WriteString(host, `{"method":"cancel","params":{"request_id":2}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	await(canceled, "cancel did not reach the HTTP request")
	await(finished, "extension did not exit after cancel")
	if output.Len() != 0 {
		t.Fatalf("unexpected cancellation response: %s", &output)
	}
}

func TestServeReturnsPendingResultAtEOF(t *testing.T) {
	const initialize = `{"id":1,"method":"initialize","params":{"protocol_version":1}}`
	var output bytes.Buffer
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":1,"result":{"content":[]}}`)),
		}, nil
	})}
	serve(io.NopCloser(strings.NewReader(initialize+"\n"+searchRequest+"\n")), &output, client)
	if got := output.String(); !strings.Contains(got, `"protocol_version":1`) ||
		!strings.Contains(got, `"id":2,"result":{"status":"ok"`) {
		t.Fatalf("unexpected protocol output: %s", got)
	}
}
