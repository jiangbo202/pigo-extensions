# Pi Subagents compatibility

The reference is the [pi-subagents 0.90.0 release](https://github.com/nicobailon/pi-subagents/releases/tag/v0.90.0). Pigo Subagents is independently installed and uses Pigo's package format and tool namespace. The host integrations listed here require a compatible Pigo build.

| Area | Pigo Subagents 1.2.0 behavior | Remaining parity work |
| --- | --- | --- |
| Roles and profiles | Read-only Scout, Reviewer, Oracle and user-defined profiles with optional model overrides. Compatible hosts share the active model and login by default and support independent profiles. | Writable Worker, research tools, per-role capability ceilings, agent lifecycle commands and composition. |
| Foreground tasks | One-file delegation, multiple source excerpts per step, bounded parallel jobs, sequential chains, dependency graphs, reusable workflow presets, JSON Schema output and literal acceptance checks. | Pi-compatible scripted workflows, nested jobs and script-based acceptance gates. |
| Background tasks | On-demand worker with idle exit and optional persistent worker, durable job records, session-scoped status/list/wait, stop/delete, child transcripts, explicit retry, resume from a successful step and interrupted-job detection on worker restart. | Host-managed worker lifecycle, steering a running child, automatic continuation, and broader resume and retry contracts. |
| Terminal and events | Generic host context, step progress, live session task list and details, and deduplicated completion messages that steer an active parent or wake an idle parent. Foreground and background children share the Pigo session RPC runner. | Embedded foreground sessions, interactive fleet controls and transcript browsing, streaming child output, and full event/SDK parity. |
| Isolation and integrations | Read-only child in a temporary directory, evidence bounded to the configured workspace. | Writable worktree isolation and handoff, sandbox contracts, MCP and external runners, artifacts, sharing and durable missions. |

[Pi tool reference](https://github.com/nicobailon/pi-subagents/blob/v0.90.0/docs/tool-reference.md)
