package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const extensionID = "pigo-memory"

type request struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Version    int             `json:"protocol_version"`
		Workspace  string          `json:"workspace"`
		SessionID  string          `json:"session_id"`
		ReviewPath string          `json:"review_path"`
		Turns      []reviewTurn    `json:"turns"`
		Text       string          `json:"text"`
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
		Host       struct {
			Workspace  string `json:"workspace"`
			SessionID  string `json:"session_id"`
			ReviewPath string `json:"review_path"`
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

func main() {
	serve(os.Stdin, os.Stdout)
}

func serve(input io.Reader, output io.Writer) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	encoder := json.NewEncoder(output)
	var review *reviewJob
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
		case req.Method == "context/project" && filepath.IsAbs(req.Params.Workspace):
			text, err := projectReference(req.Params.Workspace)
			if err != nil {
				reply.Error = map[string]string{"code": "project_memory_unavailable"}
			} else {
				reply.Result = map[string]string{"text": text}
			}
		case req.Method == "review/plan":
			var plan reviewPlan
			var err error
			review, plan, err = planReview(reviewInput{req.Params.Workspace, req.Params.SessionID, req.Params.Turns, req.Params.ReviewPath})
			if err != nil {
				reply.Error = map[string]string{"code": "review_unavailable"}
			} else {
				reply.Result = plan
			}
		case req.Method == "review/finish" && review != nil:
			if err := finishReview(review, req.Params.Text); err != nil {
				reply.Error = map[string]string{"code": "review_not_saved"}
			} else {
				reply.Result = map[string]bool{"saved": true}
			}
			review = nil
		case req.Method == "tool/call":
			value, err := call(req)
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

func call(req request) (string, error) {
	workspace := req.Params.Host.Workspace
	if !filepath.IsAbs(workspace) {
		return "", fmt.Errorf("Pigo Memory requires a working directory supplied by the host")
	}
	switch req.Params.Name {
	case "remember":
		var args struct {
			Note   string `json:"note"`
			Source string `json:"source"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return "", fmt.Errorf("remember requires a note and a source")
		}
		if !normalize(&args.Note, 800) || !normalize(&args.Source, 200) {
			return "", fmt.Errorf("provide a note of 1 to 800 characters and a source of 1 to 200 characters")
		}
		return remember(workspace, args.Note, args.Source, req.Params.Host.SessionID)
	case "recall":
		args := struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}{Limit: 3}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || !normalize(&args.Query, 200) || args.Limit < 1 || args.Limit > 3 {
			return "", fmt.Errorf("provide a query of 1 to 200 characters and a limit from 1 to 3")
		}
		return recall(workspace, args.Query, args.Limit)
	case "organize":
		var args struct {
			Name    string `json:"name"`
			Summary string `json:"summary"`
			Notes   string `json:"notes"`
			Related string `json:"related"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || !normalize(&args.Name, 60) || !normalize(&args.Summary, 700) {
			return "", fmt.Errorf("provide a topic name and a summary of 1 to 700 characters")
		}
		ids, err := parseNoteIDs(args.Notes, 8)
		if err != nil {
			return "", err
		}
		var related []string
		if strings.TrimSpace(args.Related) != "" {
			related = strings.Split(args.Related, ",")
			if len(related) > 6 {
				return "", fmt.Errorf("provide at most 6 related topic names")
			}
			for i := range related {
				if !normalize(&related[i], 60) {
					return "", fmt.Errorf("related topic names must have 1 to 60 characters")
				}
			}
		}
		return organize(workspace, memoryTopic{Name: args.Name, Summary: args.Summary, Notes: ids, Related: related})
	case "topic":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || (args.Name != "" && !normalize(&args.Name, 60)) {
			return "", fmt.Errorf("provide a topic name or omit it to list topics")
		}
		return showTopics(workspace, args.Name)
	case "startup":
		var args struct {
			Notes string `json:"notes"`
			Clear bool   `json:"clear"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || (args.Clear && strings.TrimSpace(args.Notes) != "") {
			return "", fmt.Errorf("provide note IDs or explicitly clear the selection")
		}
		if args.Clear {
			return setPinned(workspace, nil)
		}
		ids, err := parseNoteIDs(args.Notes, 3)
		if err != nil {
			return "", err
		}
		return setPinned(workspace, ids)
	case "reviews":
		args := struct {
			Limit int `json:"limit"`
		}{Limit: 3}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || args.Limit < 1 || args.Limit > 3 {
			return "", fmt.Errorf("provide a limit from 1 to 3")
		}
		return listReviews(req.Params.Host.ReviewPath, args.Limit)
	default:
		return "", fmt.Errorf("unknown Pigo Memory tool")
	}
}

func normalize(text *string, limit int) bool {
	*text = strings.Join(strings.Fields(*text), " ")
	return *text != "" && utf8.RuneCountInString(*text) <= limit && strings.IndexFunc(*text, unicode.IsControl) == -1
}
