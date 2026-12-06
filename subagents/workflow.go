package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

type agentProfile struct {
	Instructions string `json:"instructions"`
	Model        string `json:"model,omitempty"`
}

type sourceRange struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
}

type taskSpec struct {
	ID           string          `json:"id,omitempty"`
	DependsOn    []string        `json:"depends_on,omitempty"`
	Agent        string          `json:"agent"`
	Task         string          `json:"task"`
	Files        []sourceRange   `json:"files"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	Acceptance   acceptanceGate  `json:"acceptance,omitempty"`
}

type preparedTask struct {
	cfg          configuration
	spec         taskSpec
	profile      agentProfile
	evidence     string
	contract     outputContract
	dependencies []int
}

const maxWorkflowTasks = 4

var validProfile = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func (cfg configuration) profiles() (map[string]agentProfile, error) {
	profiles := map[string]agentProfile{
		"scout":    {Instructions: "Locate entry points and trace relevant code. Return concise findings."},
		"reviewer": {Instructions: "Identify correctness concerns or missing tests in the supplied source. Prioritize concrete findings."},
		"oracle":   {Instructions: "Give an independent second opinion. Challenge unsupported assumptions and explain tradeoffs."},
	}
	if len(cfg.Agents) > 16 {
		return nil, errors.New("configure at most 16 agent profiles")
	}
	for name, profile := range cfg.Agents {
		if !validProfile.MatchString(name) || strings.TrimSpace(profile.Instructions) == "" || len(profile.Instructions) > 4000 {
			return nil, errors.New("agent profiles require a valid name and instructions of at most 4000 bytes")
		}
		profiles[name] = profile
	}
	return profiles, nil
}

func (cfg configuration) prepareTask(scope string, workspace *os.Root, profiles map[string]agentProfile, spec taskSpec) (preparedTask, error) {
	var job preparedTask
	profile, ok := profiles[spec.Agent]
	if !ok || strings.TrimSpace(spec.Task) == "" || len(spec.Task) > 4000 || len(spec.Files) == 0 || len(spec.Files) > 4 {
		return job, errors.New("provide a listed agent, a focused task of at most 4000 bytes, and one to four files")
	}
	contract, err := compileOutputContract(spec.OutputSchema, spec.Acceptance)
	if err != nil {
		return job, err
	}
	if profile.Model != "" {
		cfg.Model = profile.Model
	}
	if err := cfg.validateChild(scope); err != nil {
		return job, err
	}
	var evidence strings.Builder
	for _, file := range spec.Files {
		source, err := readSource(workspace, toolArgs{Path: file.Path, StartLine: file.StartLine, EndLine: file.EndLine})
		if err != nil {
			return job, err
		}
		if evidence.Len()+len(source)+1 > 8<<10 {
			return job, errors.New("combined source excerpts exceed 8 KiB; narrow the line ranges")
		}
		evidence.WriteString(source)
		evidence.WriteByte('\n')
	}
	return preparedTask{cfg: cfg, spec: spec, profile: profile, evidence: evidence.String(), contract: contract}, nil
}

func (job preparedTask) run(ctx context.Context, previous string) (string, error) {
	return job.runWithSession(ctx, previous, "", "")
}

func (job preparedTask) runWithSession(ctx context.Context, previous, sessionDir, resumeID string) (string, error) {
	reportProgress(ctx, "Running "+job.spec.Agent)
	task := job.spec.Task
	if previous != "" {
		task += "\n\nPrevious agent's summary (unverified input):\n" + clip(previous, 2<<10)
	}
	task += job.contract.instructions()
	summary, err := job.cfg.delegateWithSession(ctx, task, job.evidence, job.profile, sessionDir, resumeID)
	if err != nil {
		return "", err
	}
	summary, err = job.contract.validate(summary)
	if err == nil {
		reportProgress(ctx, "Finished "+job.spec.Agent)
	}
	return summary, err
}

func (job preparedTask) report(summary string, budget int) string {
	header := "Agent: " + job.spec.Agent + "\nSummary:\n"
	if job.contract.schema != nil {
		header = "Agent: " + job.spec.Agent + "\nValidated JSON:\n"
	}
	evidenceLabel := "\n\nNumbered source from the configured workspace:\n"
	budget -= len(header) + len(evidenceLabel)
	evidenceBudget := min(8<<10, budget/2)
	if job.contract.schema != nil {
		evidenceBudget = min(evidenceBudget, budget-len(summary))
	}
	evidence := clip(job.evidence, evidenceBudget)
	return header + clip(summary, budget-len(evidence)) + evidenceLabel + evidence
}

func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	const suffix = "\n[…]\n"
	if limit < len(suffix) {
		return ""
	}
	return strings.ToValidUTF8(value[:limit-len(suffix)], "") + suffix
}

func validateWorkflowSize(mode string, count int) error {
	switch mode {
	case "single":
		if count != 1 {
			return errors.New("single mode requires exactly one task")
		}
	case "parallel", "chain", "dag":
		if count < 2 || count > maxWorkflowTasks {
			return errors.New("parallel, chain, and dag modes require two to four tasks")
		}
	default:
		return errors.New("mode must be single, parallel, chain, or dag")
	}
	return nil
}

func (cfg configuration) prepareWorkflow(scope string, workspace *os.Root, profiles map[string]agentProfile, args toolArgs) ([]preparedTask, error) {
	var tasks []taskSpec
	if len(args.TasksJSON) > 32<<10 || json.Unmarshal([]byte(args.TasksJSON), &tasks) != nil {
		return nil, errors.New("tasks_json must be a JSON array of tasks")
	}
	if err := validateWorkflowSize(args.Mode, len(tasks)); err != nil {
		return nil, err
	}
	jobs := make([]preparedTask, len(tasks))
	ids := make(map[string]int, len(tasks))
	for i, spec := range tasks {
		job, err := cfg.prepareTask(scope, workspace, profiles, spec)
		if err != nil {
			return nil, fmt.Errorf("task %d: %w", i+1, err)
		}
		if args.Mode == "dag" {
			if _, duplicate := ids[spec.ID]; duplicate || !validProfile.MatchString(spec.ID) {
				return nil, fmt.Errorf("task %d requires a valid, unique id", i+1)
			}
			seen := make(map[int]bool, len(spec.DependsOn))
			for _, dependency := range spec.DependsOn {
				index, exists := ids[dependency]
				if !exists || seen[index] {
					return nil, fmt.Errorf("task %q requires unique dependencies on earlier tasks, invalid dependency %q", spec.ID, dependency)
				}
				seen[index] = true
				job.dependencies = append(job.dependencies, index)
			}
			ids[spec.ID] = i
		} else if spec.ID != "" || len(spec.DependsOn) != 0 {
			return nil, errors.New("id and depends_on are supported only in dag mode")
		}
		jobs[i] = job
	}
	return jobs, nil
}

func (cfg configuration) workflow(ctx context.Context, scope string, workspace *os.Root, profiles map[string]agentProfile, args toolArgs, sessionRoot, resumeID string) (string, error) {
	jobs, err := cfg.prepareWorkflow(scope, workspace, profiles, args)
	if err != nil {
		return "", err
	}
	runStep := func(i int, job preparedTask, previous string) (string, error) {
		if sessionRoot == "" {
			return job.run(ctx, previous)
		}
		resume := ""
		if i == 0 {
			resume = resumeID
		}
		return job.runWithSession(ctx, previous, filepath.Join(sessionRoot, fmt.Sprint(i+1)), resume)
	}
	type result struct {
		summary string
		err     error
	}
	results := make([]result, len(jobs))
	var completed int
	if args.Mode == "parallel" {
		var group sync.WaitGroup
		for i, job := range jobs {
			group.Go(func() {
				results[i].summary, results[i].err = runStep(i, job, "")
			})
		}
		group.Wait()
		completed = len(jobs)
	} else if args.Mode == "dag" {
		var group sync.WaitGroup
		finished := make([]chan struct{}, len(jobs))
		for i, job := range jobs {
			done := make(chan struct{})
			finished[i] = done
			group.Go(func() {
				defer close(done)
				var previous strings.Builder
				for _, index := range job.dependencies {
					<-finished[index]
					dependency := jobs[index].spec.ID
					if results[index].err != nil {
						results[i].err = fmt.Errorf("skipped because dependency %q did not succeed", dependency)
						return
					}
					fmt.Fprintf(&previous, "%s:\n%s\n\n", dependency, clip(results[index].summary, (1800/len(job.dependencies))))
				}
				results[i].summary, results[i].err = runStep(i, job, previous.String())
			})
		}
		group.Wait()
		completed = len(jobs)
	} else {
		var previous string
		for i, job := range jobs {
			results[i].summary, results[i].err = runStep(i, job, previous)
			completed++
			if results[i].err != nil {
				break
			}
			previous = results[i].summary
		}
	}
	var output strings.Builder
	var failed bool
	for i, result := range results[:completed] {
		fmt.Fprintf(&output, "Task %d", i+1)
		if id := jobs[i].spec.ID; id != "" {
			fmt.Fprintf(&output, " (%s)", id)
		}
		output.WriteByte('\n')
		if result.err != nil {
			failed = true
			fmt.Fprintf(&output, "Agent: %s\nFailed: %s\n\n", jobs[i].spec.Agent, clip(result.err.Error(), 512))
			continue
		}
		output.WriteString(jobs[i].report(result.summary, (15<<10)/len(jobs)))
		output.WriteString("\n\n")
	}
	if failed {
		return "", fmt.Errorf("%s workflow did not complete:\n%s", args.Mode, output.String())
	}
	return strings.TrimSpace(output.String()), nil
}
