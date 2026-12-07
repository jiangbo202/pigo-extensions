package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const extensionID = "pigo-compose"

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type request struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Version int             `json:"protocol_version"`
		Name    string          `json:"name"`
		Args    json.RawMessage `json:"arguments"`
		Host    struct {
			Workspace string `json:"workspace"`
		} `json:"host"`
	} `json:"params"`
}

type response struct {
	ID     int               `json:"id"`
	Result any               `json:"result,omitempty"`
	Error  map[string]string `json:"error,omitempty"`
}

type outcome struct {
	Status string `json:"status"`
	Output string `json:"output"`
}

type composeTools struct {
	engine engine
}

func main() {
	serve(os.Stdin, os.Stdout, composeTools{engine: localEngine()})
}

func serve(input io.Reader, output io.Writer, tools composeTools) {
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
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			value, err := tools.call(ctx, req)
			cancel()
			if err != nil {
				reply.Result = outcome{Status: "failed", Output: err.Error()}
			} else {
				reply.Result = outcome{Status: "ok", Output: value}
			}
		default:
			reply.Error = map[string]string{"code": "unsupported_request"}
		}
		if encoder.Encode(reply) != nil {
			return
		}
	}
}

func (t composeTools) call(ctx context.Context, req request) (string, error) {
	workspace := req.Params.Host.Workspace
	if !filepath.IsAbs(workspace) {
		return "", errors.New("Pigo Compose requires a workspace path from the host")
	}
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", errors.New("cannot open the current workspace")
	}
	switch req.Params.Name {
	case "status":
		var args struct {
			Project string `json:"project"`
		}
		if json.Unmarshal(req.Params.Args, &args) != nil || (args.Project != "" && !projectName.MatchString(args.Project)) {
			return "", errors.New("project must be a valid Compose project name")
		}
		return t.engine.status(ctx, workspace, args.Project)
	case "logs":
		args := struct {
			Service string `json:"service"`
			Project string `json:"project"`
			Tail    int    `json:"tail"`
		}{Tail: 50}
		if json.Unmarshal(req.Params.Args, &args) != nil || !serviceName.MatchString(args.Service) ||
			(args.Project != "" && !projectName.MatchString(args.Project)) || args.Tail < 1 || args.Tail > 100 {
			return "", errors.New("provide a valid service, an optional Compose project name, and a tail from 1 to 100")
		}
		return t.engine.logs(ctx, workspace, args.Project, args.Service, args.Tail)
	case "connectivity":
		var args struct {
			Project string `json:"project"`
			From    string `json:"from"`
			To      string `json:"to"`
		}
		if json.Unmarshal(req.Params.Args, &args) != nil || !serviceName.MatchString(args.From) ||
			!serviceName.MatchString(args.To) || args.From == args.To ||
			(args.Project != "" && !projectName.MatchString(args.Project)) {
			return "", errors.New("provide two distinct Compose service names and an optional project")
		}
		return t.engine.connectivity(ctx, workspace, args.Project, args.From, args.To)
	case "validate":
		var args struct {
			File string `json:"file"`
		}
		if json.Unmarshal(req.Params.Args, &args) != nil {
			return "", errors.New("file must be a workspace-relative Compose file")
		}
		return validateCompose(ctx, workspace, args.File)
	default:
		return "", errors.New("unknown Pigo Compose tool")
	}
}
