# Subagents

Subagents is an optional Pigo package for read-only delegation and workflows. It runs each child in an independent Pigo subprocess. Use `subagents__list_paths` to find workspace files, `subagents__list_agents` to discover roles, and `subagents__delegate` to inspect a file or line range. The tool returns the child summary together with numbered source evidence.

## Install

Use a Pigo binary that supports platform-specific extension packages and a model that supports tool calls. Use the current Pigo build for child RPC, task inspection, and interactive completion delivery. Shared login requires Pigo v0.1.10 or later and user-scope installation. Automatic worker startup requires Pigo v0.1.11 or later.

```sh
pigo package install github:jiangbo202/pigo-extensions/subagents@1.2.0
```

For a local build, run these commands from the `pigo-extensions` repository. The example uses macOS ARM64. Select the archive that matches your Pigo executable.

```sh
stage=$(mktemp -d)
python3 scripts/build_release.py subagents-v1.2.0 "$stage/assets"
mkdir "$stage/package"
tar -xzf "$stage/assets/subagents_1.2.0_darwin_arm64.tar.gz" -C "$stage/package"
../pigo/pigo package install "$stage/package"
```

Run `pigo package list` to confirm the package is active. For a clean check or a refreshed build of the same candidate version, use a temporary `--agent-dir` for installation, configuration, and the parent session.

## Configure

### Use the current login

With a compatible host, start Pigo in your project and delegate a task. No configuration file or second login is required. The child follows the parent workspace for source selection and uses the running Pigo executable, selected model, thinking level and fast mode. Each child runs read-only in a temporary workspace. Its profile and session are separate. It receives task evidence without the parent conversation, user instructions, extensions or tool permissions.

Saved API keys and ChatGPT login are read from the parent model profile. ChatGPT token refresh uses the same lock and credential store. For environment variables and password-manager commands, the running parent handles inference over a private local socket for its selected model. Keep the parent running until those tasks finish. For unattended jobs or another model, use a saved login.

Optional settings go in `~/.pigo/agent/subagents.json` with mode 0600. Set `model` to select another model in the shared catalog, or override it per role. To migrate an existing dedicated `agentDir`, add `"inheritModel": true` and use a compatible `pigo` executable. The directory continues to isolate the child settings.

### Use a separate login

An existing explicit `agentDir` keeps its independent model catalog and credentials by default. To configure this from scratch, create the directory and sign in there.

```sh
mkdir -p "$HOME/.pigo/scout-agent"
./pigo/pigo --agent-dir "$HOME/.pigo/scout-agent"
```

Use `/login` in that session if the child model needs credentials. Keep this profile free of installed packages, extension files, skills and workspace trust records. Provider settings and credentials come from this profile. A fast model is useful because the host limits an extension call to 15 seconds.

In the parent session's agent directory, create `subagents.json`. Replace the absolute paths and model with your own values. Use user-scope installation.

```json
{
  "workspace": "/absolute/path/to/my/project",
  "pigo": "/absolute/path/to/pigo",
  "inheritModel": false,
  "agentDir": "/absolute/path/to/.pigo/scout-agent",
  "model": "provider/model-id"
}
```

`workspace` is the directory that Scout can inspect. Keep it set to the project you mean to delegate. It is independent of the shell directory from which the parent is launched. For the default parent profile, set file permissions with `chmod 600 "$HOME/.pigo/agent/subagents.json"`.

## Verify

Start the parent Pigo as usual and ask “请用 Scout 子代理检查 `cmd/pigo/main.go`，告诉我 `main()` 在哪一行，以及它最后调用了什么。” Look for the `subagents__delegate` call and compare its answer with the numbered source in its tool result. Use a small line range for files that exceed 8 KiB of numbered source. While the tool is running, Ctrl+C stops the child along with the parent call.

To verify background execution, ask Pigo to run the Scout task in the background. Check the job in `/extension-tasks`, press Enter to inspect it, and look for the completion message in the originating conversation. A result already delivered to a saved session is skipped when you resume that session.

The child uses a temporary working directory and read-only tools. The configured provider receives only the supplied task text and excerpts as project context. The built-in roles are `scout`, `reviewer`, and `oracle`. Add a user-defined role with an `agents` object, for example `"agents":{"planner":{"instructions":"Compare implementation options.","model":"provider/model-id"}}`. The model override is optional. With a host supporting extension context, omit `model` to use the current parent model, or set `followWorkspace: true` in place of a fixed `workspace`.

## Workflows and background jobs

`subagents__workflow` accepts `mode` (`single`, `parallel`, `chain`, or `dag`) and `tasks_json` (a JSON-encoded array with one task in single mode and two to four tasks otherwise). Each task has an `agent`, a `task`, and a `files` array. Each file takes a relative `path` and optional `start_line` and `end_line`. The extension validates and snapshots the excerpts before starting a synchronous workflow. A chain passes each summary to the next agent and stops at a failing step. In DAG mode, give each task a unique `id` and an optional `depends_on` array of earlier task IDs. Independent tasks run in parallel. Dependent tasks receive excerpts of the summaries they depend on and are skipped if a dependency fails. Synchronous runs share the host's 15-second tool call window.

A task can provide an `output_schema` to require a single JSON value that passes JSON Schema validation. Schemas can use local references and must fit within 4 KiB. The result must fit within 2 KiB. A task can also provide an `acceptance` object with `require` and `reject` arrays of case-sensitive literal strings. Checks run on the returned summary or compact JSON. Validation failures mark the task as failed.

Save reusable workflows in the `workflows` object of `subagents.json`. Each name maps to an object with `mode`, a `tasks` array, and an optional `description`. Discover the names with `subagents__list_workflows`, then pass `preset` to `subagents__workflow`. An optional `task` adds input to each step for this run. Background jobs retain the expanded task definitions when queued.

On a compatible host, the first background submission, retry or continuation starts a worker automatically. Concurrent submissions share one worker per user agent directory. It exits after 30 seconds without work. Foreground calls and status queries never start one. Saved credentials allow work to continue after the parent exits if the workspace remains available. Environment and command credentials require the original parent to stay open.

For older hosts or an optional long-running worker, run this command before queuing work. A manual worker stays active until stopped and handles new tasks without a second worker.

```sh
"$HOME/.pigo/agent/packages/subagents/1.2.0/extensions/subagents/scout" worker "$HOME/.pigo/agent"
```

Set `background: true` on the workflow tool to queue it. An optional `label` appears in the job list. The worker runs one queued workflow at a time, with a two-minute deadline per workflow, and stores its result under `subagents-jobs/`. Background tasks read their configured workspace again when the worker starts them. Use `subagents__jobs` with `list`, `status`, `wait`, or `transcript`. For a transcript, provide the job ID and the one-based step number. Background steps save Pigo session records locally, and deleting a finished job removes its records. Use `subagents__job_control` with `stop` to cancel, or `delete` to remove a finished record, or `resume` with the job ID, a step and a new task to queue a follow-up from a successful child. Resume copies the source session into a new record and leaves the original transcript available. The host applies its write approval rules to these control actions. On a compatible Pigo build, the active session's queued, running, and finished counts appear beside the editor.

Use `retry` to start a fresh job from a failed, canceled, or interrupted workflow with the original task inputs. The original job and transcript remain available. Use `resume` from the original successful step to retry a follow-up.

On a compatible Pigo build, foreground steps report when each child starts and finishes. Use `/extension-tasks` to browse the active session's background jobs and Enter to inspect the selected job. A job that finishes while the session is open also produces a terminal status notice. Use `subagents__jobs` to retrieve a child transcript.

The interactive parent receives an attributed message when a background job finishes. It includes a short child output preview when space permits and tells the parent how to read the full result. The default `completionDelivery: "steer"` wakes an idle parent or delivers the message in the next model turn of an active run after the current tool batch completes. Use `"follow_up"` to wait until the parent run finishes, `"append"` to keep the message for later prompts, or `"off"` to show task status in the panel only. A job keeps the policy selected when it was queued. Hosts that only support completion messages use `"follow_up"` for new `"steer"` jobs. Headless callers can use the job tools to collect results.

Foreground and background children use the same Pigo session RPC on a compatible host. Each child still runs in a separate Pigo process with its dedicated profile. The print-mode runner remains available for older hosts.

Stop a separately launched worker with Ctrl+C in its terminal. Run `pigo package disable subagents` to deactivate the package in the parent profile.

[Compatibility with Pi](COMPATIBILITY.md) · [Changelog](CHANGELOG.md)
