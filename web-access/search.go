package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	exaEndpoint = "https://mcp.exa.ai/mcp?tools=web_search_exa"
	maxResponse = 256 << 10
	maxOutput   = 15 << 10
)

var exaClient = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type searchArgs struct {
	Query     string `json:"query"`
	Objective string `json:"objective"`
	Limit     int    `json:"limit"`
}

func (args *searchArgs) validate() bool {
	args.Query = strings.TrimSpace(args.Query)
	args.Objective = strings.TrimSpace(args.Objective)
	return args.Query != "" && utf8.RuneCountInString(args.Query) <= 400 &&
		args.Objective != "" && utf8.RuneCountInString(args.Objective) <= 600 &&
		args.Limit >= 1 && args.Limit <= 6
}

type exaResponse struct {
	ID     json.RawMessage `json:"id"`
	Error  json.RawMessage `json:"error"`
	Result *struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func search(ctx context.Context, client *http.Client, endpoint string, args searchArgs) outcome {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "web_search_exa",
			"arguments": map[string]any{
				"query": args.Query, "objective": args.Objective, "numResults": args.Limit,
			},
		},
	})
	failure := outcome{Status: "failed", Output: "Exa search could not complete. Check the arguments or retry later."}
	if err != nil {
		return failure
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return failure
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-03-26")
	req.Header.Set("User-Agent", "pigo-web-access/"+extensionVersion)
	resp, err := client.Do(req)
	if err != nil {
		return outcome{Status: "failed", Output: "Exa search could not connect or timed out."}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return outcome{Status: "failed", Output: fmt.Sprintf("Exa search returned HTTP %d.", resp.StatusCode)}
	}
	result, err := readExaResponse(resp)
	if err != nil || result.Result == nil || result.Result.IsError || len(result.Error) != 0 {
		return failure
	}
	var sources []source
	var hasText bool
	for _, part := range result.Result.Content {
		if part.Type == "text" {
			hasText = hasText || strings.TrimSpace(part.Text) != ""
			sources = appendSources(sources, part.Text, args.Limit)
		}
		if len(sources) == args.Limit {
			break
		}
	}
	if len(sources) == 0 && hasText {
		return outcome{Status: "ok", Output: "Exa returned no sources with a usable URL."}
	}
	return formatSources(sources)
}

func readExaResponse(resp *http.Response) (exaResponse, error) {
	var result exaResponse
	stream := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		return readExaEvents(stream)
	}
	data, err := io.ReadAll(stream)
	if err != nil {
		return exaResponse{}, err
	}
	if stream.N == 0 {
		return exaResponse{}, errors.New("Exa response exceeded the size limit")
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return exaResponse{}, err
	}
	if string(result.ID) != "1" {
		return exaResponse{}, errors.New("Exa returned an unexpected response ID")
	}
	return result, nil
}

func readExaEvents(stream *io.LimitedReader) (exaResponse, error) {
	lines := bufio.NewScanner(stream)
	lines.Buffer(make([]byte, 4096), maxResponse)
	lines.Split(scanEventLine)
	var data bytes.Buffer
	firstLine := true
	for lines.Scan() {
		line := lines.Bytes()
		if firstLine {
			line = bytes.TrimPrefix(line, []byte("\ufeff"))
			firstLine = false
		}
		if len(line) != 0 {
			field, value, _ := bytes.Cut(line, []byte(":"))
			if string(field) == "data" {
				data.Write(bytes.TrimPrefix(value, []byte(" ")))
				data.WriteByte('\n')
			}
			continue
		}
		if len(bytes.TrimSpace(data.Bytes())) == 0 {
			data.Reset()
			continue
		}
		var result exaResponse
		if err := json.Unmarshal(data.Bytes(), &result); err != nil {
			return exaResponse{}, err
		}
		if string(result.ID) == "1" && stream.N > 0 {
			return result, nil
		}
		data.Reset()
	}
	if stream.N == 0 {
		return exaResponse{}, errors.New("Exa response exceeded the size limit")
	}
	if err := lines.Err(); err != nil {
		return exaResponse{}, err
	}
	return exaResponse{}, errors.New("Exa returned no search response")
}

func scanEventLine(data []byte, eof bool) (int, []byte, error) {
	if end := bytes.IndexAny(data, "\r\n"); end >= 0 {
		width := 1
		if data[end] == '\r' {
			if end+1 == len(data) && !eof {
				return 0, nil, nil
			}
			if end+1 < len(data) && data[end+1] == '\n' {
				width++
			}
		}
		return end + width, data[:end], nil
	}
	// A final event without a terminating blank line is incomplete.
	if eof {
		return len(data), nil, nil
	}
	return 0, nil, nil
}

var sourceHeader = regexp.MustCompile(`(?m)^Title:[ \t]+([^\n]*)\nURL:[ \t]+([^\n]*)`)

type source struct {
	title, link, excerpt string
}

func appendSources(sources []source, text string, limit int) []source {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	headers := sourceHeader.FindAllStringSubmatchIndex(text, -1)
	for i, header := range headers {
		link := strings.TrimSpace(text[header[4]:header[5]])
		parsed, err := url.Parse(link)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.Hostname() == "" || parsed.User != nil || strings.ContainsAny(link, " \t") {
			continue
		}
		end := len(text)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		sources = append(sources, source{
			title:   strings.TrimSpace(text[header[2]:header[3]]),
			link:    link,
			excerpt: strings.TrimSpace(text[header[1]:end]),
		})
		if len(sources) == limit {
			break
		}
	}
	return sources
}

func formatSources(sources []source) outcome {
	if len(sources) == 0 {
		return outcome{Status: "ok", Output: "Exa returned no matching sources."}
	}
	remaining := maxOutput - 80
	truncated := false
	var headers, excerpts []string
	for _, source := range sources {
		title := truncateText(source.title, 256)
		header := "Title: " + title + "\nURL: " + source.link
		// Reserve space for every complete link before adding any excerpts.
		if len(header)+3 > remaining {
			truncated = true
			continue
		}
		truncated = truncated || title != source.title
		remaining -= len(header) + 3
		headers = append(headers, header)
		excerpts = append(excerpts, source.excerpt)
	}
	if len(headers) == 0 {
		return outcome{Status: "ok", Output: "Exa source URLs exceeded the output limit.", Truncated: true}
	}
	for i, excerpt := range excerpts {
		text := truncateText(excerpt, remaining/(len(excerpts)-i))
		truncated = truncated || text != excerpt
		remaining -= len(text)
		if text != "" {
			headers[i] += "\n" + text
		}
	}
	return outcome{
		Status:    "ok",
		Output:    fmt.Sprintf("Exa · %d results\n\n%s", len(headers), strings.Join(headers, "\n\n")),
		Truncated: truncated,
	}
}

func truncateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const ellipsis = "…"
	if limit < len(ellipsis) {
		return ""
	}
	end := limit - len(ellipsis)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + ellipsis
}
