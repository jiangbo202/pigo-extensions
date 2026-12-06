package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type workflowPreset struct {
	Description string     `json:"description,omitempty"`
	Mode        string     `json:"mode"`
	Tasks       []taskSpec `json:"tasks"`
}

func (cfg configuration) listWorkflows() (string, error) {
	if len(cfg.Workflows) > 16 {
		return "", errors.New("configure at most 16 workflow presets")
	}
	type entry struct {
		Description string `json:"description,omitempty"`
		Mode        string `json:"mode"`
		Steps       int    `json:"steps"`
	}
	presets := make(map[string]entry, len(cfg.Workflows))
	for name, preset := range cfg.Workflows {
		if !validProfile.MatchString(name) || len(preset.Description) > 256 {
			return "", errors.New("workflow presets require a valid name and descriptions of at most 256 bytes")
		}
		if err := validateWorkflowSize(preset.Mode, len(preset.Tasks)); err != nil {
			return "", fmt.Errorf("preset %q: %w", name, err)
		}
		presets[name] = entry{preset.Description, preset.Mode, len(preset.Tasks)}
	}
	data, err := json.Marshal(presets)
	return string(data), err
}

func (cfg configuration) expandWorkflow(args toolArgs) (toolArgs, error) {
	if args.Preset == "" {
		if args.Task != "" {
			return args, errors.New("task is supported only for a workflow preset")
		}
		return args, nil
	}
	if len(cfg.Workflows) > 16 {
		return args, errors.New("configure at most 16 workflow presets")
	}
	if args.Mode != "" || args.TasksJSON != "" {
		return args, errors.New("provide a preset or an inline mode and tasks_json")
	}
	preset, ok := cfg.Workflows[args.Preset]
	if !ok || !validProfile.MatchString(args.Preset) {
		return args, errors.New("unknown workflow preset, use list_workflows")
	}
	tasks := append([]taskSpec(nil), preset.Tasks...)
	if input := strings.TrimSpace(args.Task); input != "" {
		for i := range tasks {
			tasks[i].Task += "\n\nInput for this run:\n" + input
		}
	}
	data, err := json.Marshal(tasks)
	if err != nil {
		return args, err
	}
	args.Mode, args.TasksJSON, args.Preset, args.Task = preset.Mode, string(data), "", ""
	return args, nil
}
