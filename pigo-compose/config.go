package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

const maxConfigSize = 256 << 10

var yamlLine = regexp.MustCompile(`\bline ([0-9]{1,8})\b`)

type configFile struct {
	name string
	data []byte
}

func readWorkspaceFile(root *os.Root, name string) ([]byte, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxConfigSize {
		return nil, errors.New("expected a regular file of at most 256 KiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err != nil || len(data) > maxConfigSize {
		return nil, errors.New("could not read the complete workspace file")
	}
	return data, nil
}

func findComposeFiles(root *os.Root, selected string) ([]configFile, error) {
	if selected != "" {
		if !filepath.IsLocal(selected) || selected != filepath.Clean(selected) ||
			(!strings.HasSuffix(selected, ".yaml") && !strings.HasSuffix(selected, ".yml")) {
			return nil, errors.New("choose a clean workspace-relative .yaml or .yml path")
		}
		data, err := readWorkspaceFile(root, selected)
		if err != nil {
			return nil, errors.New("cannot read the selected Compose file inside the workspace")
		}
		return []configFile{{selected, data}}, nil
	}
	var base configFile
	for _, name := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		data, err := readWorkspaceFile(root, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read %s as a local regular file", name)
		}
		base = configFile{name, data}
		break
	}
	if base.name == "" {
		return nil, errors.New("no Compose file found in the current working directory; provide a workspace-relative file")
	}
	files := []configFile{base}
	for _, name := range []string{"compose.override.yml", "compose.override.yaml", "docker-compose.override.yml", "docker-compose.override.yaml"} {
		data, err := readWorkspaceFile(root, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read %s as a local regular file", name)
		}
		files = append(files, configFile{name, data})
		break
	}
	return files, nil
}

func checkComposeYAML(file configFile) error {
	decoder := yaml.NewDecoder(bytes.NewReader(file.data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if line := yamlLine.FindString(err.Error()); line != "" {
			return fmt.Errorf("invalid YAML in %s (%s)", safeText(file.name, 180), line)
		}
		return fmt.Errorf("cannot parse Compose YAML in %s", safeText(file.name, 180))
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("expected a Compose mapping in %s", safeText(file.name, 180))
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("Compose validation accepts one YAML document per file")
	}
	// Walk the syntax tree without expanding aliases. Compose can load other
	// resources through these keys; validating a snapshot must stay local.
	stack := []*yaml.Node{document.Content[0]}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Kind == yaml.MappingNode {
			for i := 0; i < len(node.Content); i += 2 {
				key := node.Content[i]
				switch key.Value {
				case "include", "extends", "label_file":
					return fmt.Errorf("Compose validation does not follow %s in %s (line %d)", key.Value, safeText(file.name, 180), key.Line)
				}
			}
		}
		stack = append(stack, node.Content...)
	}
	return nil
}

func dockerExecutable() (string, error) {
	for _, path := range []string{"/usr/bin/docker", "/usr/local/bin/docker", "/opt/homebrew/bin/docker", "/Applications/Docker.app/Contents/Resources/bin/docker"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return "", errors.New("Docker CLI is required for Compose validation; install Docker with the Compose plugin")
}

func validateCompose(ctx context.Context, workspace, selected string) (string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", errors.New("cannot open the current workspace")
	}
	defer root.Close()
	files, err := findComposeFiles(root, selected)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		if err := checkComposeYAML(file); err != nil {
			return "", err
		}
	}
	env, err := readWorkspaceFile(root, ".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("cannot read the workspace .env file safely")
	}
	docker, err := dockerExecutable()
	if err != nil {
		return "", err
	}
	return runValidation(ctx, docker, workspace, files, env)
}

func runValidation(ctx context.Context, docker, workspace string, files []configFile, env []byte) (string, error) {
	dir, err := os.MkdirTemp("", "pigo-compose-")
	if err != nil {
		return "", errors.New("cannot create a private validation directory")
	}
	defer os.RemoveAll(dir)
	pluginConfig, err := json.Marshal(map[string][]string{"cliPluginsExtraDirs": {
		"/Applications/Docker.app/Contents/Resources/cli-plugins", "/Applications/OrbStack.app/Contents/MacOS/xbin", "/opt/homebrew/lib/docker/cli-plugins",
	}})
	if err != nil || os.WriteFile(filepath.Join(dir, "config.json"), pluginConfig, 0600) != nil {
		return "", errors.New("cannot configure the Docker Compose validator")
	}
	envPath := filepath.Join(dir, "project.env")
	if err := os.WriteFile(envPath, env, 0600); err != nil {
		return "", errors.New("cannot stage the local Compose environment")
	}
	args := []string{"--config", dir, "compose", "--project-directory", workspace, "--env-file", envPath}
	var names []string
	for i, file := range files {
		path := filepath.Join(dir, fmt.Sprintf("compose-%d.yaml", i))
		if err := os.WriteFile(path, file.data, 0600); err != nil {
			return "", errors.New("cannot stage a local Compose file")
		}
		args = append(args, "--file", path)
		names = append(names, safeText(file.name, 180))
	}
	args = append(args, "config", "--quiet", "--no-env-resolution")
	cmd := exec.CommandContext(ctx, docker, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin", "LANG=C.UTF-8"}
	cmd.WaitDelay = 250 * time.Millisecond
	stderr := &diagnostics{}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("Docker Compose validation timed out")
		}
		return "", fmt.Errorf("%s (%s)", validationError(stderr.String()), strings.Join(names, ", "))
	}
	return "Compose configuration is valid: " + strings.Join(names, ", ") + ". Service health is checked separately with status.", nil
}

type diagnostics struct{ bytes.Buffer }

func (d *diagnostics) Write(data []byte) (int, error) {
	size := len(data)
	if remaining := (16 << 10) - d.Len(); remaining > 0 {
		_, _ = d.Buffer.Write(data[:min(remaining, size)])
	}
	return size, nil
}

// Compose errors can include expanded variables or configuration values. Return
// a reason category instead of forwarding raw validator output.
func validationError(stderr string) string {
	text := strings.ToLower(stderr)
	switch {
	case strings.Contains(text, "is not a docker command"), strings.Contains(text, "unknown flag: --no-env-resolution"), strings.Contains(text, "unknown flag: --project-directory"):
		return "a Docker Compose plugin supporting config --no-env-resolution is required"
	case strings.Contains(text, "undefined service"), strings.Contains(text, "dependency"):
		return "Compose validation failed: check service dependencies"
	case strings.Contains(text, "required variable"), strings.Contains(text, "required value"), strings.Contains(text, "missing a value"):
		return "Compose validation failed: a required interpolation value is missing"
	case strings.Contains(text, "ports"), strings.Contains(text, "invalid containerport"):
		return "Compose validation failed: check service port definitions"
	case strings.Contains(text, "additional propert"), strings.Contains(text, "must be"), strings.Contains(text, "invalid type"):
		return "Compose validation failed: check for unsupported properties or invalid field types"
	default:
		return "Docker Compose rejected the local configuration; use docker compose config --quiet locally for details"
	}
}
