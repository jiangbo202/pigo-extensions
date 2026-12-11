package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

const extensionID = "pigo-kube"

type request struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Version int             `json:"protocol_version"`
		Name    string          `json:"name"`
		Args    json.RawMessage `json:"arguments"`
		Host    struct {
			StatusPath string `json:"status_path"`
			Workspace  string `json:"workspace"`
		} `json:"host"`
	} `json:"params"`
}

type response struct {
	ID     int               `json:"id"`
	Result any               `json:"result,omitempty"`
	Error  map[string]string `json:"error,omitempty"`
}

type result struct {
	Status string `json:"status"`
	Output string `json:"output"`
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "preview-worker" {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		runPreviewWorker(ctx, os.Args[2])
		return
	}
	serve(os.Stdin, os.Stdout)
}

func serve(input io.Reader, output io.Writer) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var req request
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			return
		}
		reply := response{ID: req.ID}
		switch {
		case req.Method == "cancel" || req.Method == "shutdown":
			return
		case req.Method == "initialize" && req.Params.Version == 1:
			reply.Result = map[string]any{"protocol_version": 1, "extension_id": extensionID}
		case req.Method == "tool/call":
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			value, err := call(ctx, req)
			cancel()
			if err != nil {
				reply.Result = result{Status: "failed", Output: err.Error()}
			} else {
				reply.Result = result{Status: "ok", Output: value}
			}
		default:
			reply.Error = map[string]string{"code": "unsupported_request"}
		}
		if encoder.Encode(reply) != nil {
			return
		}
	}
}

type settings struct {
	Kubeconfig    string `json:"kubeconfig"`
	Context       string `json:"context"`
	Namespace     string `json:"namespace"`
	PrometheusURL string `json:"prometheus_url"`
}

func agentDirectory(statusPath string) (string, error) {
	idDir := filepath.Dir(statusPath)
	statusDir := filepath.Dir(idDir)
	if !filepath.IsAbs(statusPath) || filepath.Base(idDir) != extensionID || filepath.Base(statusDir) != "extension-status" {
		return "", errors.New("install and enable Pigo Kube as a package so it can locate the Pigo agent directory")
	}
	return filepath.Dir(statusDir), nil
}

func profileConfig(statusPath string) (settings, error) {
	var config settings
	dir, err := agentDirectory(statusPath)
	if err != nil {
		return config, err
	}
	file, err := os.Open(filepath.Join(dir, "pigo-kube.json"))
	if err != nil {
		return config, errors.New("create pigo-kube.json in the Pigo agent directory with an absolute kubeconfig path, context and namespace")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (8<<10)+1))
	if err != nil || len(data) > 8<<10 || json.Unmarshal(data, &config) != nil ||
		!filepath.IsAbs(config.Kubeconfig) || config.Context == "" || len(config.Context) > 253 ||
		len(validation.IsDNS1123Label(config.Namespace)) != 0 {
		return config, errors.New("invalid pigo-kube.json; provide an absolute kubeconfig path, context and one valid namespace")
	}
	return config, nil
}

func validName(name string) bool {
	return len(validation.IsDNS1123Subdomain(name)) == 0
}

func call(ctx context.Context, req request) (string, error) {
	if req.Params.Name == "preview" {
		return previewCall(req)
	}
	var args struct {
		Deployment    string `json:"deployment"`
		Kustomization string `json:"kustomization"`
		HelmRelease   string `json:"helm_release"`
	}
	if json.Unmarshal(req.Params.Args, &args) != nil {
		return "", errors.New("expected tool arguments")
	}
	switch req.Params.Name {
	case "rollout", "collector":
		if !validName(args.Deployment) {
			return "", errors.New("provide an exact Deployment name")
		}
	case "flux":
		if (args.Kustomization == "" && args.HelmRelease == "") ||
			(args.Kustomization != "" && !validName(args.Kustomization)) ||
			(args.HelmRelease != "" && !validName(args.HelmRelease)) {
			return "", errors.New("provide a valid Flux Kustomization or HelmRelease name")
		}
	default:
		return "", errors.New("unknown Pigo Kube tool")
	}
	config, err := profileConfig(req.Params.Host.StatusPath)
	if err != nil {
		return "", err
	}
	cluster, err := openCluster(config)
	if err != nil {
		return "", err
	}
	switch req.Params.Name {
	case "rollout":
		return cluster.rollout(ctx, args.Deployment, false)
	case "collector":
		return cluster.rollout(ctx, args.Deployment, true)
	default:
		return cluster.flux(ctx, args.Kustomization, args.HelmRelease)
	}
}
