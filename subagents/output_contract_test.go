package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOutputContract(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"line":{"type":"integer"}},"required":["line"],"additionalProperties":false}`)
	contract, err := compileOutputContract(raw, acceptanceGate{Require: []string{`"line":2`}})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		input, result, failure string
	}{
		{`{"line": 2}`, `{"line":2}`, ""},
		{`{"line": "2"}`, "", "schema validation"},
		{`{"line": 3}`, "", "acceptance check failed"},
		{`{"line": 2} {"line": 2}`, "", "exactly one JSON value"},
	} {
		result, err := contract.validate(test.input)
		if result != test.result || (test.failure == "" && err != nil) ||
			(test.failure != "" && (err == nil || !strings.Contains(err.Error(), test.failure))) {
			t.Errorf("validate(%q) = %q, %v", test.input, result, err)
		}
	}
	_, err = compileOutputContract(json.RawMessage(`{"$ref":"file:///no-such-schema.json"}`), acceptanceGate{})
	if err == nil || !strings.Contains(err.Error(), "external schema references are disabled") {
		t.Fatalf("external schema ref: %v", err)
	}
}
