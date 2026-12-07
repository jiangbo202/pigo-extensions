package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var logEscape = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
var logPrivateKey = regexp.MustCompile(`(?is)-----BEGIN [^-\n]*PRIVATE KEY-----.*?(?:-----END [^-\n]*PRIVATE KEY-----|$)`)
var logAuthorization = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,"';}\]]+`)
var logCredentials = regexp.MustCompile(`(?i)(\b[\w-]*(?:password|passwd|pwd|token|secret|api[_-]?key|authorization)["']?\s*[:=]\s*)(?:\[redacted\]|"(?:\\.|[^"\\])*"|'[^']*'|[^\s,;"'&}\]]+)`)
var logURLCredentials = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/@\s:]+:[^/@\s]+@`)
var logToken = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{12,}|AKIA[A-Z0-9]{16}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
var logKeyFragment = regexp.MustCompile(`(?m)(^|[\t ])(?:[A-Za-z0-9+/]{48,}={0,2})[\t ]*$`)

func parseLogFrames(data []byte, limited bool) ([]byte, error) {
	var output bytes.Buffer
	for len(data) > 0 {
		if len(data) < 8 {
			if limited {
				break
			}
			return nil, errors.New("Docker Engine returned an incomplete log frame")
		}
		if (data[0] != 1 && data[0] != 2) || data[1] != 0 || data[2] != 0 || data[3] != 0 {
			return nil, errors.New("Docker Engine returned an invalid log frame")
		}
		size := int(binary.BigEndian.Uint32(data[4:8]))
		data = data[8:]
		if size > len(data) {
			if limited {
				break
			}
			return nil, errors.New("Docker Engine returned an incomplete log frame")
		}
		output.Write(data[:size])
		data = data[size:]
	}
	return output.Bytes(), nil
}

func cleanText(text string) string {
	text = logEscape.ReplaceAllString(text, "")
	return strings.Map(func(r rune) rune {
		if r == '\r' || (r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))) {
			return -1
		}
		return r
	}, text)
}

func redactLogs(text string) string {
	text = cleanText(text)
	text = logPrivateKey.ReplaceAllString(text, "[redacted private key]")
	text = logAuthorization.ReplaceAllString(text, "[redacted]")
	text = logURLCredentials.ReplaceAllString(text, "${1}[redacted]@")
	text = logCredentials.ReplaceAllString(text, "${1}[redacted]")
	text = logToken.ReplaceAllString(text, "[redacted]")
	return logKeyFragment.ReplaceAllString(text, "${1}[redacted]")
}

func safeText(text string, limit int) string {
	text = strings.Join(strings.Fields(redactLogs(text)), " ")
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

func boundedLogs(body io.Reader, tty bool) (string, error) {
	const maxOutput = 3800 // At most three containers within Pigo's 16 KiB tool response.
	data, err := io.ReadAll(io.LimitReader(body, maxLogResponse+1))
	if err != nil {
		return "", errors.New("could not finish reading the Docker logs")
	}
	limited := len(data) > maxLogResponse
	data = data[:min(len(data), maxLogResponse)]
	if !tty {
		data, err = parseLogFrames(data, limited)
		if err != nil {
			return "", err
		}
	}
	if limited {
		// A clipped line may end halfway through a credential.
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	text := strings.TrimSpace(redactLogs(string(data)))
	if len(text) > maxOutput {
		cut := len(text) - maxOutput
		if line := strings.IndexByte(text[cut:], '\n'); line >= 0 && cut+line+1 < len(text) {
			cut += line + 1
		}
		for cut < len(text) && !utf8.RuneStart(text[cut]) {
			cut++
		}
		text = "[earlier log output truncated]\n" + text[cut:]
	}
	if limited {
		text += "\n[log output truncated]"
	}
	if text == "" {
		text = "No logs returned by Docker."
	}
	return strings.TrimSpace(text), nil
}
