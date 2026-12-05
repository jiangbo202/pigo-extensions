# MCP Adapter for Pigo

MCP Adapter exposes one model tool, `mcp-adapter__mcp`. Pigo discovers permitted tools by server, loads a tool's parameter schema when needed, and calls it with JSON arguments. Thanks to [Pi MCP Adapter](https://github.com/nicobailon/pi-mcp-adapter) for the on-demand discovery and proxy tool design.

[Changelog](CHANGELOG.md) · [Shared build and release guide](../README.en.md#building-and-releasing)

## Install

Once the release is published, install with a Pigo version that supports platform-specific GitHub packages.

```sh
pigo package install github:jiangbo202/pigo-extensions/mcp-adapter@1.0.0
pigo package list
```

Install the new package version to activate it. Restart an open Pigo session to load its updated tool definition.

For a local build, run these commands in the `pigo-extensions` repository. Use the OS and architecture of your Pigo executable for the archive.

```sh
stage=$(mktemp -d)
python3 scripts/build_release.py mcp-adapter-v1.0.0 "$stage/assets"
mkdir "$stage/package"
tar -xzf "$stage/assets/mcp-adapter_1.0.0_darwin_arm64.tar.gz" -C "$stage/package"
pigo package install "$stage/package"
```

## Configure

Create `~/.pigo/agent/mcp-adapter.json` with mode `0600`. For a custom `PIGO_AGENT_DIR` or `--agent-dir`, use that directory for both installation and configuration. Install at user scope. The adapter reads this file on each call. Write the configuration outside your repository and keep credentials in the private file. After creating or editing it, run the following for the default directory.

```sh
chmod 600 "$HOME/.pigo/agent/mcp-adapter.json"
```

```json
{
  "mcpServers": {
    "deepwiki": {
      "url": "https://mcp.deepwiki.com/mcp",
      "description": "Read documentation for public repositories",
      "allowTools": ["read_wiki_structure", "read_wiki_contents"]
    }
  }
}
```

List only tools you have verified are read-only. `allowTools` accepts exact names. Pigo treats the proxy as a read tool, and the adapter relies on your allowlist for the behavior of each remote tool. For authenticated HTTPS servers, add a `headers` object to that server entry, such as `{"Authorization":"Bearer YOUR_TOKEN"}`. Tool calls send arguments to the configured service. Use public repository names and other data appropriate for the service. [DeepWiki setup](https://docs.devin.ai/work-with-devin/deepwiki-mcp)

## Use

In Pigo, try “Use the deepwiki MCP server to show the documentation topics for golang/go.”

| Action | Arguments |
| --- | --- |
| `servers` | Lists server names and descriptions from local configuration. |
| `search` | Provide `server` and optional `query` to find allowed tools by name or description. |
| `describe` | Provide `server` and `tool` to get the input schema. |
| `call` | Provide `server`, `tool`, and optional `arguments_json`, a JSON object encoded as a string. |

## Compatibility

Use a Streamable HTTP `url` with HTTPS for remote servers or loopback HTTP for local servers. The adapter accepts JSON and SSE responses under MCP protocol versions `2025-03-26`, `2025-06-18`, and `2025-11-25`. For SSE, the server can supply event IDs so the adapter can resume over GET with `Last-Event-ID` without submitting the tool call again. Resumption shares the 13-second operation deadline, honors the server's retry delay, and requires an event ID from a complete event. Each operation uses a short-lived MCP session and attempts to close stateful sessions after completion, cancellation, or timeout.

For authentication, configure static `headers`. Support is limited to Streamable HTTP tool discovery and calls with text or structured results. stdio `command` and `args`, legacy HTTP+SSE endpoints, and interactive OAuth require a different client. Run `pigo package disable mcp-adapter` to deactivate the package.

## Try a local MCP server

Start the [echo server](examples/echo_server.py) from the `pigo-extensions` directory. It uses the Python 3 standard library and listens only on loopback.

```sh
python3 mcp-adapter/examples/echo_server.py
```

If the configuration already exists, merge only the `echo` entry into `mcpServers`. For a new file, use this complete example and set its permissions with the command above.

```json
{
  "mcpServers": {
    "echo": {
      "url": "http://127.0.0.1:8765/mcp",
      "allowTools": ["echo"]
    }
  }
}
```

Ask Pigo “先查看 `echo` 服务的 `echo` 工具参数，然后回显 `你好 Pigo`。” In the tool trace, look for these two requests in order.

```jsonl
{"action":"describe","server":"echo","tool":"echo"}
{"action":"call","server":"echo","tool":"echo","arguments_json":"{\"text\":\"你好 Pigo\"}"}
```

The tool result should show `MCP echo: 你好 Pigo`. Stop the server with Ctrl+C. If port 8765 is occupied, start the server with `--port` and use the same port in the URL.
