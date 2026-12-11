package main

import (
	"crypto/rand"
	"crypto/sha256"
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
)

const previewNamespace = "pigo-preview"
const previewDeadline = 5 * time.Minute

var previewID = regexp.MustCompile(`^[a-z2-7]{26}$`)
var previewImage = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,254}$`)

type previewConfig struct {
	Workspace string `json:"workspace"`
	Kind      string `json:"kind"`
	Docker    string `json:"docker"`
	NodeImage string `json:"node_image"`
}

type previewJob struct {
	Config     previewConfig     `json:"config"`
	Image      string            `json:"image"`
	Deployment string            `json:"deployment"`
	Resources  []previewResource `json:"resources"`
}

type previewReport struct {
	State   string `json:"state"`
	Message string `json:"message"`
}

func previewCall(req request) (string, error) {
	var args struct {
		Action   string `json:"action"`
		Job      string `json:"job"`
		Manifest string `json:"manifest"`
		Image    string `json:"image"`
	}
	if json.Unmarshal(req.Params.Args, &args) != nil {
		return "", errors.New("expected preview arguments")
	}
	agent, err := agentDirectory(req.Params.Host.StatusPath)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(req.Params.Host.Workspace) {
		return "", errors.New("preview requires an absolute workspace path from Pigo")
	}
	workspace, err := filepath.EvalSymlinks(req.Params.Host.Workspace)
	if err != nil {
		return "", errors.New("cannot open the current workspace")
	}
	// Use the host workspace so users can recover reports in later sessions.
	scope := filepath.Join(agent, "kube-previews", fmt.Sprintf("%x", sha256.Sum256([]byte(workspace))))
	switch args.Action {
	case "start":
		if args.Job != "" || !previewImage.MatchString(args.Image) {
			return "", errors.New("start requires a manifest path and an exact local image reference")
		}
		return startPreview(agent, scope, workspace, args.Manifest, args.Image)
	case "status", "cancel":
		if !previewID.MatchString(args.Job) || args.Manifest != "" || args.Image != "" {
			return "", errors.New("provide the preview job ID returned by start")
		}
		dir := filepath.Join(scope, args.Job)
		report, err := readPreviewReport(dir)
		if err != nil {
			return "", err
		}
		if args.Action == "cancel" && report.State == "running" {
			if err := os.WriteFile(filepath.Join(dir, "cancel"), nil, 0600); err != nil {
				return "", errors.New("could not request preview cancellation")
			}
			return "Cancellation requested. Check preview status for the cleanup result.", nil
		}
		return fmt.Sprintf("Preview %s · %s\n%s", args.Job, report.State, report.Message), nil
	default:
		return "", errors.New("preview action must be start, status or cancel")
	}
}

func startPreview(agent, scope, workspace, manifest, image string) (string, error) {
	var config previewConfig
	configPath := filepath.Join(agent, "pigo-kube-preview.json")
	if err := readPreviewJSON(configPath, 8<<10, &config); err != nil ||
		!filepath.IsAbs(config.Workspace) || !previewImage.MatchString(config.NodeImage) {
		return "", errors.New("enable preview by configuring workspace, kind, docker and node_image in the agent directory's pigo-kube-preview.json")
	}
	allowed, err := filepath.EvalSymlinks(config.Workspace)
	if err != nil || allowed != workspace {
		return "", errors.New("this workspace is not enabled in pigo-kube-preview.json")
	}
	for _, path := range []*string{&config.Kind, &config.Docker} {
		if !filepath.IsAbs(*path) {
			return "", errors.New("kind and docker must be absolute executable paths in preview configuration")
		}
		resolved, err := filepath.EvalSymlinks(*path)
		if err != nil {
			return "", errors.New("cannot resolve the configured kind or docker executable")
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return "", errors.New("configured kind and docker must be executable files")
		}
		*path = resolved
	}
	resources, deployment, err := previewManifest(workspace, manifest, image)
	if err != nil {
		return "", err
	}
	id := strings.ToLower(rand.Text())
	dir := filepath.Join(scope, id)
	if os.MkdirAll(scope, 0700) != nil || os.Mkdir(dir, 0700) != nil {
		return "", errors.New("cannot create a private preview job directory")
	}
	job := previewJob{Config: config, Image: image, Deployment: deployment, Resources: resources}
	if err := writePreviewJSON(dir, "request.json", job); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New("cannot save the preview request")
	}
	if err := writePreviewJSON(dir, "report.json", previewReport{"running", "Starting the disposable local cluster."}); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New("cannot save the preview report")
	}
	executable, err := os.Executable()
	if err == nil {
		cmd := exec.Command(executable, "preview-worker", dir)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		err = cmd.Start()
		if err == nil {
			_ = cmd.Process.Release()
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New("could not start the preview worker")
	}
	return fmt.Sprintf("Preview started. Job ID: %s\nUse preview status with this ID to check the result. Use preview cancel to stop it.", id), nil
}

func readPreviewJSON(path string, limit int64, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return errors.New("preview file could not be read or was oversized")
	}
	return json.Unmarshal(data, target)
}

func writePreviewJSON(dir, name string, value any) error {
	tmp, err := os.CreateTemp(dir, ".preview-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(value)
	closeErr := tmp.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

func readPreviewReport(dir string) (previewReport, error) {
	var report previewReport
	path := filepath.Join(dir, "report.json")
	if err := readPreviewJSON(path, 64<<10, &report); err != nil {
		return report, errors.New("preview job was not found in this workspace")
	}
	if info, err := os.Stat(path); err == nil && report.State == "running" && time.Since(info.ModTime()) > previewDeadline+2*time.Minute {
		report.State = "unknown"
		report.Message += "\nWorker did not report completion. Check the local kind cluster and Docker network named pigo-preview-" + filepath.Base(dir) + "."
	}
	return report, nil
}
