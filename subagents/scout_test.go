package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScoutNumberedSourceAndWorkspaceBoundary(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private.go")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "link.go")); err != nil {
		t.Fatal(err)
	}
	const filename = "入口 文件.go"
	if err := os.WriteFile(filepath.Join(workspace, filename), []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	source, err := readSource(root, toolArgs{Path: filename, StartLine: 2})
	if err != nil || !strings.Contains(source, "2 | func main()") || strings.Contains(source, "package main") {
		t.Fatalf("source=%q err=%v", source, err)
	}
	paths, err := findPaths(t.Context(), root.FS(), "入口")
	if err != nil || paths != filename {
		t.Fatalf("paths=%q err=%v", paths, err)
	}
	for _, path := range []string{outside, "../private.go", "link.go"} {
		if _, err := readSource(root, toolArgs{Path: path}); err == nil {
			t.Errorf("read escaped the workspace through %q", path)
		}
	}
}

func TestScoutRejectsParentAndProfileWithExtensions(t *testing.T) {
	parent := t.TempDir()
	child := t.TempDir()
	cfg := configuration{Pigo: "/bin/sh", AgentDir: parent, Model: "fake/test"}
	if err := cfg.validateChild(parent); err == nil {
		t.Fatal("accepted the parent profile")
	}
	cfg.AgentDir = child
	if err := os.Mkdir(filepath.Join(child, "extensions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.validateChild(parent); err == nil {
		t.Fatal("accepted a profile that can load extensions")
	}
}

func TestScoutCancelsChildProcess(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "pigo")
	entered := filepath.Join(dir, "entered")
	script := "#!/bin/sh\n: > '" + entered + "'\nexec /bin/sleep 30\n"
	if err := os.WriteFile(child, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := configuration{Pigo: child, Model: "fake/test", AgentDir: dir}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cfg.delegate(ctx, "task", "evidence", agentProfile{Instructions: "Find facts."})
		done <- err
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(entered); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("child exited before cancellation: %v", err)
		case <-ctx.Done():
			t.Fatal("child did not start")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("delegation error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("child did not stop")
	}
}

func TestProfileInheritance(t *testing.T) {
	scope := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	host := toolHost{Workspace: t.TempDir(), Pigo: exe, Model: "parent/current", Thinking: "high", Fast: true, Capabilities: []string{"child_model_profile", "child_session_rpc"}}
	cfg, err := readConfig(scope, host)
	if err != nil || cfg.modelProfile != scope || cfg.AgentDir != "" || cfg.Model != host.Model || cfg.Pigo != exe || cfg.Workspace != host.Workspace || !cfg.fast || cfg.thinking != "high" || !cfg.childRPC {
		t.Fatalf("default config %+v, %v", cfg, err)
	}
	if err := cfg.validateChild(scope); err != nil {
		t.Fatal(err)
	}
	legacy := configuration{AgentDir: t.TempDir(), FollowWorkspace: true, Model: "other/model"}
	cfg, err = legacy.withHost(scope, host)
	if err != nil || cfg.modelProfile != "" || cfg.Model != legacy.Model || cfg.AgentDir != legacy.AgentDir {
		t.Fatal("explicit child configuration was overridden")
	}
	shared := true
	legacy.InheritModel = &shared
	cfg, err = legacy.withHost(scope, host)
	if err != nil || cfg.modelProfile != scope || cfg.Model != legacy.Model {
		t.Fatal("explicit model override lost")
	}
	host.Capabilities = nil
	if _, err := legacy.withHost(scope, host); err == nil {
		t.Fatal("unsupported host allowed model sharing")
	}
}
