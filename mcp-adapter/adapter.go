package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxOutput = 16 << 10

type toolArgs struct {
	Action    string `json:"action"`
	Server    string `json:"server"`
	Query     string `json:"query"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments_json"`
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

func run(ctx context.Context, client *http.Client, scope string, args toolArgs) (string, error) {
	cfg, err := readConfig(scope)
	if err != nil {
		return "", err
	}
	if args.Action == "servers" {
		type serverSummary struct {
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
		}
		servers := []serverSummary{}
		for name, server := range cfg.Servers {
			if validServerName.MatchString(name) {
				servers = append(servers, serverSummary{name, truncate(server.Description, 200)})
			}
		}
		sort.Slice(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
		return jsonOutput(servers)
	}
	if args.Action != "search" && args.Action != "describe" && args.Action != "call" {
		return "", errors.New("action must be servers, search, describe, or call")
	}
	server, ok := cfg.Servers[args.Server]
	if !ok || !validServerName.MatchString(args.Server) {
		return "", errors.New("choose a configured server from action=servers")
	}
	if err := server.validate(); err != nil {
		return "", fmt.Errorf("%s server %q: %w", filepath.Join(scope, configFile), args.Server, err)
	}
	if args.Action != "search" && !slices.Contains(server.AllowTools, args.Tool) {
		return "", errors.New("that tool is not in the server's allowTools")
	}
	var arguments map[string]json.RawMessage
	if args.Action == "call" {
		arguments = map[string]json.RawMessage{}
		if args.Arguments != "" && (len(args.Arguments) > 8192 || json.Unmarshal([]byte(args.Arguments), &arguments) != nil || arguments == nil) {
			return "", errors.New("arguments_json must be a JSON object of at most 8192 bytes")
		}
	}
	conn := mcpClient{http: client, server: server}
	defer conn.close(ctx)
	if err := conn.initialize(ctx); err != nil {
		return "", err
	}
	if args.Action == "call" {
		return conn.callTool(ctx, args.Tool, arguments)
	}
	tools, err := conn.listTools(ctx)
	if err != nil {
		return "", err
	}
	if args.Action == "describe" {
		for _, tool := range tools {
			if tool.Name == args.Tool {
				return jsonOutput(tool)
			}
		}
		return "", errors.New("the server did not list that tool")
	}
	return searchTools(tools, server.AllowTools, args.Query)
}

func searchTools(tools []mcpTool, allowed []string, query string) (string, error) {
	const limit = 20
	var matches []mcpTool
	words := strings.Fields(strings.ToLower(query))
	for _, tool := range tools {
		if !slices.Contains(allowed, tool.Name) {
			continue
		}
		haystack := strings.ToLower(tool.Name + " " + tool.Description)
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(haystack, word) }) {
			continue
		}
		matches = append(matches, mcpTool{Name: tool.Name, Description: truncate(tool.Description, 400)})
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Name < matches[j].Name })
	return jsonOutput(struct {
		Tools   []mcpTool `json:"tools"`
		Matches int       `json:"matches"`
	}{append([]mcpTool{}, matches[:min(len(matches), limit)]...), len(matches)})
}

func jsonOutput(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", errors.New("could not encode MCP data")
	}
	if len(data) > maxOutput {
		return "", fmt.Errorf("MCP data exceeds %d bytes; narrow the search or choose a smaller tool", maxOutput)
	}
	return string(data), nil
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit - len("…")
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}
