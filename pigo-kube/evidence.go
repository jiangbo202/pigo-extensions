package main

import (
	"bytes"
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

func logEvidence(data []byte, clipped bool) string {
	if clipped {
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	text := redactLogs(string(data))
	if len(text) > 1700 {
		text = safeText(text, 1700)
		clipped = true
	}
	if clipped {
		text += "\n[log output truncated]"
	}
	return strings.TrimSpace(text)
}
