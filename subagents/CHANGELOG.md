# Subagents changelog

## 1.2.0

- Start one background worker per user profile on submission, retry or resume on compatible Pigo hosts. Reuse existing workers and exit automatically after 30 idle seconds.
- Keep the manual worker available for older hosts and persistent queues.

## 1.1.0

- Follow the active Pigo model, thinking level, fast mode and login by default on compatible hosts.
- Preserve independent profiles and role overrides. Existing child profiles can opt in with `inheritModel`.
- Keep child sessions read-only and separate across foreground, parallel and background workflows.

## 1.0.0

- Add read-only Reviewer and Oracle, configurable roles, and per-role model overrides.
- Add bounded parallel, sequential, and dependency-based workflows with multiple numbered source excerpts per step.
- Validate structured task results with JSON Schema and support literal acceptance checks.
- Discover and run reusable workflow presets from the user profile.
- Add a persistent background queue, a standalone worker, and session-scoped job status, controls, child transcripts, explicit retries, and resume from successful steps.
- Use optional Pigo host context for workspace/model defaults and the task counts shown in the terminal.
- Publish foreground step progress events and session-scoped background task rows and completion notices.
- Deliver background completions once to the originating interactive conversation with a short result preview. By default, the notice enters the next model turn of an active run or starts a follow-up when the parent is idle.
- Run foreground and background child sessions through Pigo RPC on compatible hosts.
- Resolve queue status and child session paths correctly with the Go 1.25 release toolchain.

## Earlier unpublished prototypes

- Prototyped synchronous Scout delegation in process.
- Moved Scout to a standard JSONL extension using a separate Pigo subprocess.
- Configure the allowed workspace, Scout executable, model and isolated agent profile explicitly.
- Find workspace paths and delegate questions about a bounded excerpt with real source line numbers.
- Propagate host cancellation and package precompiled binaries for macOS and Linux.
