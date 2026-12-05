---
name: project-check-report
description: Summarize observed results from a project's test, lint or build checks.
---
Summarize the project checks for {{.target}} from the following observed results.

{{.results}}

List the commands and their outcomes. For failures, cite the first actionable error and suggest a focused follow-up check. Flag checks that were skipped or could not run.
