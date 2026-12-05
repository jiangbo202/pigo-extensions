package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const configFile = "mcp-adapter.json"

var validServerName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var validToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

type serverConfig struct {
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Description string            `json:"description"`
	AllowTools  []string          `json:"allowTools"`
}

type config struct {
	Servers map[string]serverConfig `json:"mcpServers"`
}

func readConfig(scope string) (config, error) {
	if filepath.Base(scope) == ".pigo" {
		return config{}, errors.New("install MCP Adapter in the user scope without --local")
	}
	root, err := os.OpenRoot(scope)
	if err != nil {
		return config{}, errors.New("could not open the Pigo agent directory")
	}
	defer root.Close()
	path := filepath.Join(scope, configFile)
	info, err := root.Lstat(configFile)
	if errors.Is(err, os.ErrNotExist) {
		return config{}, fmt.Errorf("create %s with mode 0600 and configure mcpServers entries with a Streamable HTTP url and allowTools", path)
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return config{}, fmt.Errorf("%s must be a regular private file (chmod 600)", path)
	}
	file, err := root.Open(configFile)
	if err != nil {
		return config{}, fmt.Errorf("could not read %s", path)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil || len(data) > 64<<10 {
		return config{}, fmt.Errorf("%s exceeds 64 KiB or could not be read", path)
	}
	var cfg config
	if json.Unmarshal(data, &cfg) != nil || cfg.Servers == nil || len(cfg.Servers) > 32 {
		return config{}, fmt.Errorf("%s must contain an mcpServers object with at most 32 entries", path)
	}
	return cfg, nil
}

func (s serverConfig) validate() error {
	endpoint, err := url.Parse(s.URL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return errors.New("configure a valid Streamable HTTP url for this MCP server")
	}
	if endpoint.Scheme != "https" && (endpoint.Scheme != "http" || !loopback(endpoint.Hostname())) {
		return errors.New("MCP endpoints require HTTPS or loopback HTTP")
	}
	if len(s.AllowTools) == 0 || len(s.AllowTools) > 256 || slices.ContainsFunc(s.AllowTools, func(name string) bool {
		return !validToolName.MatchString(name)
	}) {
		return errors.New("allowTools must name between 1 and 256 explicitly allowed read-only tools")
	}
	for name, value := range s.Headers {
		switch http.CanonicalHeaderKey(name) {
		case "Accept", "Content-Type", "Host", "Origin", "Mcp-Session-Id", "Mcp-Protocol-Version", "Connection", "Content-Length", "Transfer-Encoding", "Last-Event-Id":
			return errors.New("MCP configuration contains a reserved HTTP header")
		}
		if strings.ContainsAny(name+value, "\r\n") {
			return errors.New("MCP configuration contains an invalid HTTP header")
		}
	}
	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}
