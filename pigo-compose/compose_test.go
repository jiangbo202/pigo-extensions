package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func fakeResponse(body []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}
}

func framed(text string) []byte {
	frame := make([]byte, 8, len(text)+8)
	frame[0] = 1
	binary.BigEndian.PutUint32(frame[4:], uint32(len(text)))
	return append(frame, text...)
}

func TestStatusAndLogsScopeAndRedaction(t *testing.T) {
	workspace := t.TempDir()
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	api, db, foreign := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	items := []container{
		{ID: api, Labels: map[string]string{workingDirLabel: workspace, projectLabel: "local", serviceLabel: "api"}, Status: "Exited (1)"},
		{ID: db, Labels: map[string]string{workingDirLabel: workspace, projectLabel: "local", serviceLabel: "db"}, Status: "Up (health: starting)"},
		{ID: foreign, Labels: map[string]string{workingDirLabel: t.TempDir(), projectLabel: "local", serviceLabel: "api"}, Status: "Different project"},
	}
	wire, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	docker := engine{client: &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.Host != "docker" {
			t.Fatalf("unexpected Docker request: %s %s", req.Method, req.URL)
		}
		switch req.URL.Path {
		case "/containers/json":
			if req.URL.Query().Get("all") != "1" || !strings.Contains(req.URL.Query().Get("filters"), workingDirLabel) {
				t.Fatalf("missing Docker filters: %s", req.URL)
			}
			return fakeResponse(wire), nil
		case "/containers/" + api + "/json":
			return fakeResponse([]byte(`{"Config":{"Tty":false,"Env":["PASSWORD=never-read-this"]},"State":{"Status":"exited","ExitCode":1}}`)), nil
		case "/containers/" + db + "/json":
			return fakeResponse([]byte(`{"State":{"Status":"running","Health":{"Status":"starting"}}}`)), nil
		case "/containers/" + api + "/logs":
			if req.URL.Query().Get("tail") != "5" || req.URL.Query().Get("timestamps") != "1" || req.URL.Query().Get("follow") != "" {
				t.Fatalf("unbounded log request: %s", req.URL)
			}
			return fakeResponse(append(framed("db connection refused\nAuthorization: Bearer secret-"),
				framed("bearer\n{\"password\":\"top secret phrase\"}\npostgres://alice:topsecret@db/app\n")...)), nil
		default:
			t.Fatalf("request for an unexpected container or action: %s", req.URL)
			return nil, nil
		}
	})}}
	status, err := docker.status(t.Context(), root, "")
	if err != nil || !strings.Contains(status, "exit=1") || !strings.Contains(status, "health=starting") || strings.Contains(status, "never-read-this") {
		t.Fatalf("unexpected status: %q (%v)", status, err)
	}
	logs, err := docker.logs(t.Context(), root, "", "api", 5)
	if err != nil || !strings.Contains(logs, "connection refused") || !strings.Contains(logs, "[redacted]") {
		t.Fatalf("unexpected logs: %q (%v)", logs, err)
	}
	for _, secret := range []string{"secret-bearer", "top secret phrase", "alice", "topsecret"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret leaked: %q", logs)
		}
	}
}

func TestBoundedLogsPreferRecentEvidence(t *testing.T) {
	text := strings.Repeat("older evidence\n", 330) + "last line is useful\n"
	output, err := boundedLogs(strings.NewReader(text), true)
	if err != nil || !strings.Contains(output, "earlier log output truncated") || !strings.Contains(output, "last line is useful") {
		t.Fatalf("recent evidence lost: %q (%v)", output, err)
	}
	if _, err := boundedLogs(bytes.NewReader([]byte{1, 0}), false); err == nil {
		t.Fatal("accepted an incomplete Docker frame")
	}
}

func TestValidateRejectsUnsafeReferencesBeforeStartingDocker(t *testing.T) {
	workspace := t.TempDir()
	path := filepath.Join(workspace, "compose.yaml")
	for _, tc := range []struct {
		text, expected string
	}{
		{"services: [\n", "invalid YAML"},
		{"include: [oci://example/image]\n", "does not follow include"},
		{"services:\n  api:\n    extends: {file: ../secret.yaml}\n", "does not follow extends"},
		{"services:\n  api:\n    label_file: ../secret\n", "does not follow label_file"},
	} {
		if err := os.WriteFile(path, []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := validateCompose(t.Context(), workspace, ""); err == nil || !strings.Contains(err.Error(), tc.expected) {
			t.Fatalf("expected %q, got %v", tc.expected, err)
		}
	}
	if _, err := validateCompose(t.Context(), workspace, "../compose.yaml"); err == nil {
		t.Fatal("validated a file outside the workspace")
	}
}
