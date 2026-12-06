package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

type acceptanceGate struct {
	Require []string `json:"require,omitempty"`
	Reject  []string `json:"reject,omitempty"`
}

type outputContract struct {
	schema *jsonschema.Schema
	source string
	gate   acceptanceGate
}

func compileOutputContract(raw json.RawMessage, gate acceptanceGate) (outputContract, error) {
	checks := append(append([]string(nil), gate.Require...), gate.Reject...)
	if len(checks) > 8 {
		return outputContract{}, errors.New("provide at most eight acceptance checks")
	}
	for _, text := range checks {
		if strings.TrimSpace(text) == "" || len(text) > 256 {
			return outputContract{}, errors.New("acceptance checks require literal text of at most 256 bytes")
		}
	}
	contract := outputContract{gate: gate}
	if len(raw) == 0 {
		return contract, nil
	}
	if len(raw) > 4<<10 {
		return outputContract{}, errors.New("output_schema exceeds 4 KiB")
	}
	const uri = "https://pigo.invalid/subagents-output.json"
	compiler := jsonschema.NewCompiler()
	compiler.Draft = jsonschema.Draft2020
	// A model-supplied schema can reference local definitions. It must not
	// cause the extension to read files or fetch arbitrary URLs.
	compiler.LoadURL = func(string) (io.ReadCloser, error) {
		return nil, errors.New("external schema references are disabled")
	}
	if err := compiler.AddResource(uri, bytes.NewReader(raw)); err != nil {
		return outputContract{}, fmt.Errorf("invalid output_schema: %w", err)
	}
	schema, err := compiler.Compile(uri)
	if err != nil {
		return outputContract{}, fmt.Errorf("invalid output_schema: %w", err)
	}
	contract.schema, contract.source = schema, string(raw)
	return contract, nil
}

func (contract outputContract) instructions() string {
	var task strings.Builder
	if contract.schema != nil {
		task.WriteString("\n\nReturn exactly one JSON value with no Markdown fences or surrounding text. It must satisfy this output schema:\n")
		task.WriteString(contract.source)
	}
	for _, text := range contract.gate.Require {
		fmt.Fprintf(&task, "\nOutput must contain this exact text: %q", text)
	}
	for _, text := range contract.gate.Reject {
		fmt.Fprintf(&task, "\nOutput must omit this exact text: %q", text)
	}
	return task.String()
}

func (contract outputContract) validate(output string) (string, error) {
	if contract.schema != nil {
		data := []byte(strings.TrimSpace(output))
		if len(data) > 2<<10 || !json.Valid(data) {
			return "", errors.New("structured output must be exactly one JSON value of at most 2 KiB")
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			return "", errors.New("could not decode structured output")
		}
		if err := contract.schema.Validate(value); err != nil {
			return "", fmt.Errorf("output failed schema validation: %w", err)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err != nil {
			return "", err
		}
		output = compact.String()
	}
	for _, text := range contract.gate.Require {
		if !strings.Contains(output, text) {
			return "", fmt.Errorf("acceptance check failed: missing %q", text)
		}
	}
	for _, text := range contract.gate.Reject {
		if strings.Contains(output, text) {
			return "", fmt.Errorf("acceptance check failed: found %q", text)
		}
	}
	return output, nil
}
