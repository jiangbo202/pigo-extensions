package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSearch(t *testing.T) {
	const endpoint = "https://example.invalid/mcp"
	const result = `{"id":1,"result":{"content":[{"type":"text","text":"Title: Go 版本\nURL: https://go.dev/dl/\nExcerpt\n\nTitle: Another source\nURL: https://example.com"}]}}`
	for _, tc := range []struct {
		name, contentType, body, status, want string
		code                                  int
	}{
		{"JSON", "application/json", result, "ok", "https://go.dev/dl/", 200},
		{"SSE", "text/event-stream; charset=utf-8", ": comment\ndata: {\"id\":2}\n\ndata: " + result + "\n\n", "ok", "https://go.dev/dl/", 200},
		{"multiline SSE", "text/event-stream", "\ufeff: comment\r\nevent: message\r\ndata: " +
			strings.Replace(result, `,"result"`, ",\r\ndata: \"result\"", 1) + "\r\n\r\n", "ok", "https://go.dev/dl/", 200},
		{"SSE with CR", "text/event-stream", "data: " + result + "\r\r", "ok", "https://go.dev/dl/", 200},
		{"incomplete SSE", "text/event-stream", "data: " + result + "\n", "failed", "could not complete", 200},
		{"oversized SSE", "text/event-stream", strings.Repeat(": comment\n", maxResponse/10+1) +
			"data: " + result + "\n\n", "failed", "could not complete", 200},
		{"unstructured text", "application/json", `{"id":1,"result":{"content":[{"type":"text","text":"No results found"}]}}`,
			"ok", "no sources with a usable URL", 200},
		{"empty content", "application/json", `{"id":1,"result":{"content":[]}}`, "ok", "no matching sources", 200},
		{"redirect", "", "", "failed", "HTTP 302", 302},
		{"upstream error", "application/json", `{"id":1,"error":{"code":-1}}`, "failed", "could not complete", 200},
		{"oversized response", "application/json", result + strings.Repeat(" ", maxResponse), "failed", "could not complete", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := *exaClient
			client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
				var request struct {
					Method string `json:"method"`
					Params struct {
						Name      string `json:"name"`
						Arguments struct {
							Query      string `json:"query"`
							Objective  string `json:"objective"`
							NumResults int    `json:"numResults"`
						} `json:"arguments"`
					} `json:"params"`
				}
				defer req.Body.Close()
				if req.Method != http.MethodPost || req.URL.String() != endpoint ||
					req.Header.Get("MCP-Protocol-Version") != "2025-03-26" ||
					json.NewDecoder(req.Body).Decode(&request) != nil {
					t.Fatalf("unexpected search request: %s %s", req.Method, req.URL)
				}
				args := request.Params.Arguments
				if request.Method != "tools/call" || request.Params.Name != "web_search_exa" ||
					args.Query != "Go" || args.Objective != "Release" || args.NumResults != 1 {
					t.Fatalf("unexpected search payload: %+v", request)
				}
				return &http.Response{
					StatusCode: tc.code,
					Header: http.Header{
						"Content-Type": {tc.contentType},
						"Location":     {"https://redirect.invalid/"},
					},
					Body: io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			})
			got := search(t.Context(), &client, endpoint, searchArgs{Query: "Go", Objective: "Release", Limit: 1})
			if got.Status != tc.status || !strings.Contains(got.Output, tc.want) ||
				strings.Contains(got.Output, "Another source") {
				t.Fatalf("unexpected result: %+v", got)
			}
		})
	}
}

func TestAppendSourcesRequiresUsableURL(t *testing.T) {
	text := "Results follow.\r\n\r\nTitle: Empty host\r\nURL: https://\r\nNot a source.\r\n" +
		"Title: Go\r\nURL: https://go.dev/dl/?mode=json\r\nRelease downloads.\r\n" +
		"Title: Another source\r\nURL: https://example.com\r\n" +
		"Title: Invalid scheme\r\nURL: file:///tmp/local\r\n"
	got := appendSources(nil, text, 2)
	if len(got) != 2 || got[0] != (source{title: "Go", link: "https://go.dev/dl/?mode=json", excerpt: "Release downloads."}) ||
		got[1] != (source{title: "Another source", link: "https://example.com"}) {
		t.Fatalf("unexpected sources: %+v", got)
	}
}

func TestFormatSourcesTruncatesUTF8(t *testing.T) {
	const link = "https://go.dev/"
	got := formatSources([]source{{title: strings.Repeat("标题", maxOutput), link: link, excerpt: strings.Repeat("网页", maxOutput)}})
	if !got.Truncated || len(got.Output) > maxOutput || !utf8.ValidString(got.Output) ||
		!strings.HasSuffix(got.Output, "…") || !strings.Contains(got.Output, "\nURL: "+link+"\n") {
		t.Fatal("source output was not truncated cleanly")
	}
}
