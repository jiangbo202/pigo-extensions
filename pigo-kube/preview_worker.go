package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type previewRunner struct {
	dir, temp, name string
	job             previewJob
}

func runPreviewWorker(parent context.Context, dir string) {
	var job previewJob
	if !filepath.IsAbs(dir) || !previewID.MatchString(filepath.Base(dir)) {
		return
	}
	requestPath := filepath.Join(dir, "request.json")
	report := func(state, message string) {
		_ = writePreviewJSON(dir, "report.json", previewReport{state, message})
	}
	if err := readPreviewJSON(requestPath, 4<<20, &job); err != nil {
		report("failed", "Could not read the staged preview request.")
		return
	}
	_ = os.Remove(requestPath)
	temp, err := os.MkdirTemp(dir, "runtime-")
	if err != nil {
		report("failed", "Could not create private preview storage.")
		return
	}
	defer os.RemoveAll(temp)
	runner := previewRunner{dir: dir, temp: temp, name: "pigo-preview-" + filepath.Base(dir), job: job}
	ctx, stop := context.WithTimeout(parent, previewDeadline)
	defer stop()
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(filepath.Join(dir, "cancel")); err == nil {
				stop()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	var networkCreated, kindStarted bool
	evidence, err := runner.run(ctx, &networkCreated, &kindStarted)
	state := "succeeded"
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		state = "canceled"
		evidence = "Preview canceled."
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		state = "failed"
		evidence = "Preview reached its five-minute deadline. " + evidence
	case err != nil:
		state = "failed"
		evidence = err.Error() + "\n" + evidence
	}
	report("running", "Collecting cleanup results for "+runner.name+".")
	cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var cleanupErr error
	if kindStarted {
		_, cleanupErr = runner.command(cleanup, job.Config.Kind, "delete", "cluster", "--name", runner.name, "--kubeconfig", runner.kubeconfig())
	}
	if networkCreated {
		cleanupErr = errors.Join(cleanupErr, runner.removeNetwork(cleanup))
	}
	if cleanupErr != nil {
		state = "cleanup_failed"
		evidence += "\nCleanup was incomplete. Inspect the local kind cluster and Docker network named " + runner.name + "."
	} else if networkCreated {
		evidence += "\nTemporary kind and Docker resources were removed."
	}
	report(state, strings.TrimSpace(evidence))
}

func (r previewRunner) kubeconfig() string { return filepath.Join(r.temp, "kubeconfig") }
func (r previewRunner) docker() string     { return filepath.Join(r.temp, "docker") }

func (r previewRunner) networkLabel() string { return "pigo.kube.preview=" + r.name }

func (r previewRunner) removeNetwork(ctx context.Context) error {
	networks, err := r.command(ctx, r.docker(), "network", "ls", "--filter", "label="+r.networkLabel(), "--format", "{{.Name}}")
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(networks) {
		if name == r.name {
			_, err := r.command(ctx, r.docker(), "network", "rm", r.name)
			return err
		}
	}
	return nil
}

func (r previewRunner) stage(message string) {
	_ = writePreviewJSON(r.dir, "report.json", previewReport{"running", message})
}

func (r previewRunner) run(ctx context.Context, networkCreated, kindStarted *bool) (string, error) {
	config := r.job.Config
	if err := os.Symlink(config.Docker, r.docker()); err != nil {
		return "", errors.New("could not configure the local Docker runtime")
	}
	platform, err := r.command(ctx, r.docker(), "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", config.NodeImage)
	if err != nil {
		return "", fmt.Errorf("could not inspect the cached kind node image: %w", err)
	}
	if platform != "linux/arm64" && platform != "linux/amd64" {
		return "", errors.New("the configured kind node image must already exist in local Docker for linux/arm64 or linux/amd64")
	}
	if _, err := r.command(ctx, r.docker(), "image", "inspect", "--format", "{{.Id}}", r.job.Image); err != nil {
		return "", errors.New("the application image must already exist in local Docker")
	}
	r.stage("Exporting the local application image.")
	archive := filepath.Join(r.temp, "application.tar")
	if _, err := r.command(ctx, r.docker(), "image", "save", "--platform", platform, "--output", archive, r.job.Image); err != nil {
		return "", errors.New("could not export the local image for the kind node platform; verify that image variant and Docker image save --platform support")
	}
	r.stage("Creating the disposable local kind cluster.")
	// Docker may have accepted network creation just before cancellation.
	*networkCreated = true
	if _, err := r.command(ctx, r.docker(), "network", "create", "--label", r.networkLabel(), r.name); err != nil {
		return "", fmt.Errorf("could not create the private Docker network: %w", err)
	}
	*kindStarted = true
	if _, err := r.command(ctx, config.Kind, "create", "cluster", "--name", r.name, "--image", config.NodeImage,
		"--kubeconfig", r.kubeconfig(), "--wait", "120s"); err != nil {
		return "", fmt.Errorf("could not create the local kind cluster: %w", err)
	}
	r.stage("Loading the local image into the temporary kind cluster.")
	if _, err := r.command(ctx, config.Kind, "load", "image-archive", archive, "--name", r.name); err != nil {
		return "", fmt.Errorf("could not load the local image into kind: %w", err)
	}
	_ = os.Remove(archive)
	c, err := openCluster(settings{Kubeconfig: r.kubeconfig(), Context: "kind-" + r.name, Namespace: previewNamespace})
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(c.url.Hostname()); c.url.Scheme != "https" || ip == nil || !ip.IsLoopback() {
		return "", errors.New("kind did not produce a verified local Kubernetes endpoint")
	}
	r.stage("Applying the staged workload to the temporary cluster.")
	namespace := core.Namespace{
		TypeMeta: meta.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: meta.ObjectMeta{Name: previewNamespace, Labels: map[string]string{
			"pod-security.kubernetes.io/enforce": "baseline",
		}},
	}
	nsPath := coreAPI + "/namespaces"
	if err := c.previewCreate(ctx, nsPath, namespace); err != nil {
		return "", fmt.Errorf("could not create the preview namespace (%w)", err)
	}
	for _, resource := range r.job.Resources {
		if err := c.previewCreate(ctx, c.namespaced(resource.API, resource.Kind), resource.Body); err != nil {
			return "", fmt.Errorf("could not create %s/%s (%w)", resource.Kind, resource.Name, err)
		}
	}
	r.stage("Waiting for the preview Deployment and collecting rollout evidence.")
	rolloutErr := c.waitPreviewDeployment(ctx, r.job.Deployment)
	evidence, err := c.rollout(ctx, r.job.Deployment, false)
	if err != nil {
		evidence = "Rollout evidence unavailable: " + err.Error()
	}
	return evidence, rolloutErr
}

func (r previewRunner) command(ctx context.Context, executable string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = r.temp
	cmd.Env = []string{
		"HOME=" + r.temp, "TMPDIR=" + r.temp, "PATH=" + r.temp + ":/usr/bin:/bin",
		"LANG=C.UTF-8", "DOCKER_HOST=unix:///var/run/docker.sock",
		"KIND_EXPERIMENTAL_PROVIDER=docker", "KIND_EXPERIMENTAL_DOCKER_NETWORK=" + r.name,
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var output, diagnostic commandTail
	cmd.Stdout, cmd.Stderr = &output, &diagnostic
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %s", err, safeText(diagnostic.text+" "+output.text, 650))
	}
	return strings.TrimSpace(output.text), nil
}

type commandTail struct{ text string }

func (t *commandTail) Write(p []byte) (int, error) {
	const limit = 4096
	t.text += string(p[max(len(p)-limit, 0):])
	t.text = t.text[max(len(t.text)-limit, 0):]
	return len(p), nil
}

func (c cluster) previewCreate(ctx context.Context, path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return errors.New("could not encode the preview resource")
	}
	endpoint := c.url.JoinPath(path)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid preview request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return errors.New("local Kubernetes request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		var status meta.Status
		data, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
		_ = json.Unmarshal(data, &status)
		return fmt.Errorf("HTTP %d %s", res.StatusCode, safeText(string(status.Reason), 80))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return nil
}

func (c cluster) waitPreviewDeployment(ctx context.Context, deployment string) error {
	wait, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var item apps.Deployment
		if c.json(wait, c.namespaced(appsAPI, "deployments/"+deployment), nil, &item) == nil {
			desired := int32(1)
			if item.Spec.Replicas != nil {
				desired = *item.Spec.Replicas
			}
			if item.Status.ObservedGeneration >= item.Generation &&
				item.Status.UpdatedReplicas == desired && item.Status.AvailableReplicas == desired {
				return nil
			}
			for _, condition := range item.Status.Conditions {
				if condition.Type == apps.DeploymentProgressing && condition.Status == core.ConditionFalse &&
					condition.Reason == "ProgressDeadlineExceeded" {
					return errors.New("preview Deployment exceeded its progress deadline")
				}
			}
		}
		select {
		case <-wait.Done():
			return errors.New("preview Deployment did not become available before the readiness deadline")
		case <-ticker.C:
		}
	}
}
