# MCP Adapter changelog

## 1.0.0 (release candidate)

- Discover allowlisted MCP tools, inspect input schemas, and call tools through a single Pigo entry point.
- Connect over Streamable HTTP with optional static authorization headers. Accept JSON and SSE results.
- Resume interrupted SSE responses when the server supplies event IDs. Attempt to close stateful sessions after completion, cancellation, or timeout.
- Report the configuration path and expected format, and include bounded RPC error details.
- Provide a loopback echo server for verifying discovery, schema lookup, and calls without a remote MCP service.
