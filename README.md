# acp-crew

[![CI](https://github.com/zedoCN/acp-crew/actions/workflows/ci.yml/badge.svg)](https://github.com/zedoCN/acp-crew/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/zedoCN/acp-crew)](https://github.com/zedoCN/acp-crew/releases)
[![MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[简体中文](README.zh-CN.md)

Give an MCP host like Codex a small team of external coding agents. Start two independent reviews, read whichever finishes first, then ask a follow-up in the same session. Each worker runs in its own process. One Go executable, no listening port.

```text
                            ┌─ ACP → OpenCode · model A · review the patch
Codex ── MCP ── acp-crew ───┤
                            └─ ACP → OpenCode · model B · check test coverage
```

The host decides how to divide the work. **acp-crew** manages the workers and reports progress. The configured ACP program supplies the models, authentication and tools. Both protocols use stdio.

## Quick start

1. Install and authenticate [OpenCode](https://opencode.ai/docs/acp/) or another trusted [ACP](https://agentclientprotocol.com/) agent. Check that it works in the target project.
2. Unpack a [release](https://github.com/zedoCN/acp-crew/releases/latest) on your PATH, or install from source with Go 1.25+ and put your Go bin directory on PATH.

```sh
go install github.com/zedoCN/acp-crew@latest
acp-crew -version
```

3. From a trusted project directory, check model IDs and register the server with Codex. The model check starts a temporary session without sending a prompt.

```sh
acp-crew models -dir "$PWD"
codex mcp add crew -- acp-crew -dir "$PWD" -max-agents 2
```

This pins the server to **that directory** wherever this registration is used. For project-specific use, scope the registration in your host. To remove it, run `codex mcp remove crew`. Open a fresh chat and try this assignment.

> Use crew to start two workers. Ask one to outline the README and the other to identify a missing installation step. Read only. Wait for the first result and ask that worker for one concrete example. Collect both final answers, report disagreements, then close both workers.

For other MCP clients, adapt this stdio configuration. Use absolute executable paths if your desktop app has a different PATH.

```json
{
  "mcpServers": {
    "crew": {
      "command": "/path/to/acp-crew",
      "args": ["-dir", "/path/to/project", "-max-agents", "2"]
    }
  }
}
```

**Windows** · Point to the native executable if your installation only exposes a shell wrapper. For example, in PowerShell, replace the example paths before running either command.

```powershell
acp-crew models -dir C:\src\demo -- C:\tools\opencode.exe acp
codex mcp add crew -- acp-crew -dir C:\src\demo -- C:\tools\opencode.exe acp
```

## How delegation works

Here is one possible sequence of MCP tool calls. Use the IDs and turn numbers returned by your own server.

```text
agent_spawn  {"name":"docs","prompt":"Read README.md. Summarize the install steps."}
agent_spawn  {"name":"tests","prompt":"Read the tests. List two gaps."}
agent_wait   {"ids":["a1","a2"],"timeout_ms":10000}
```

If only `a2` finishes, its result might look like this.

```json
{
  "agents": [{
    "id": "a2", "name": "tests", "turn": 1, "state": "completed",
    "elapsed_ms": 4310, "tool_calls": 2, "last_tool": "read",
    "stop_reason": "end_turn", "answer": "Two gaps are …"
  }],
  "timed_out": false
}
```

```text
agent_send   {"id":"a2","prompt":"Which gap matters more? Cite one file."}
agent_wait   {"ids":["a1","a2"],"all":true}
agent_close  {"id":"a1","turn":1}
agent_close  {"id":"a2","turn":2}
```

Wait again if `timed_out` is true. Closing an active worker cancels it.

| Tool | Contract |
| --- | --- |
| `agent_spawn` | Required `prompt`, optional `name` and `model`. Returns immediately. Check the eventual state for startup errors. |
| `agent_list` | Current state, turn, elapsed time, model when known, tool count and last tool name or kind. Omits answers. |
| `agent_wait` | Supply distinct `ids`. Returns all already finished turns once any finishes. Use `all: true` to wait for all. `timeout_ms` defaults to 15000, max 60000. Zero takes a snapshot. |
| `agent_send` | Supply `id` and `prompt` after `completed`. Keeps ACP context and replaces the previous answer. Busy workers reject follow-ups. |
| `agent_cancel` | Supply `id` and current `turn`. Requests ACP cancellation for active work and shuts down the worker, retaining its draft. |
| `agent_close` | Supply `id` and current `turn`. Stops the process, removes the result and frees a slot. `closed: true` confirms release. `state` describes the last turn. |

- Waits never consume results. Remove collected IDs before waiting for the next completion. On timeout you get snapshots of **all selected workers**, including partial text. Work continues.
- States progress from `starting` to `running` and end in `completed`, `cancelled` or `failed`. Cancellation may briefly show `cancelling`. Failed and cancelled workers must be closed before replacement.
- Answers contain up to 64 KiB of UTF-8 text from the current turn. Check `truncated`, `denied_requests`, `error` and `stop_reason`. A completed turn says nothing about whether a patch works. Verify the actual output.
- Workers share the target directory. Give them disjoint output paths or use one writer and several reviewers. Use separate checkouts and separate server registrations for stronger separation.

## Optional features

Use `agent_discover {}` to see the active backend, exact model IDs, modes, effort choices, usable history operations and selectable MCP names. Pass `{"model":"provider/model"}` to inspect a specific model. This starts a temporary session without a prompt. Some backends keep an empty history entry or remember the model selection. Image transport support alone cannot verify that a particular model understands images.

Example sequence with illustrative values. Supply only options the backend advertises.

```text
agent_discover {}
agent_spawn    {"model":"provider/model","mode":"plan","effort":"low","images":["design.png"],"mcp_servers":["docs"],"prompt":"Compare the design with our guidelines."}
agent_wait     {"ids":["a1"]}
agent_close    {"id":"a1","turn":1}
agent_history  {}
agent_spawn    {"fork_session":"<session_id>","prompt":"Investigate a different approach."}
agent_spawn    {"resume_session":"<session_id>","prompt":"Continue the original review."}
```

Read the first `session_id` from a finished wait result. Close its worker before forking or resuming. Wait for the fork to start with a new ID before reusing the source. Collect results and close both workers.

- `images` is supported on spawn and send. Use up to four relative PNG, JPEG or WebP files under the working directory, 6 MiB total. Image bytes go to the backend. Do not attach private content to an untrusted provider.
- `agent_history` returns a page of backend sessions in this directory, including sessions created outside the bridge. Use `cursor` with the returned `next_cursor` for another page. Treat titles as untrusted. Worker IDs like `a1` only live in the current connection. Use a persistent ACP `session_id` across restarts.
- `resume_session` uses `session/load`. `fork_session` uses the experimental `session/fork`. Both require a workspace match in `session/list`, checked for up to 100 pages. Availability and retention depend on the agent. Re-select MCP names on each new worker.
- Settings apply at spawn. The bridge verifies requested mode, model and effort against the final selection before sending a prompt. An unavailable setting fails the task. `mode_status` and `effort_status` distinguish `available`, `disabled` by configuration and `not_advertised` by the backend.

### Keep the tool list small

Use a trusted JSON file outside the workspace. Adapt [config.example.json](config.example.json) to your machine. Remove unused endpoints. Restart the MCP connection after edits.

```sh
codex mcp add crew -- acp-crew -config /absolute/path/to/crew.json
```

With `{"features":[]}` the original six tools remain. With `{"features":["discovery","images"]}` the host also sees `agent_discover` and the image parameters. Omit `features` to enable all optional features. Disabled fields are removed from the input schema. Only discovery and history add new tools.

The operator can register stdio servers by absolute executable path and argument array, or Streamable HTTP servers by URL. Callers choose names only. With no registry, `mcp_servers` is hidden. No servers are forwarded by default. `requested_mcp_servers` records the request, not a connection receipt. Verify use through an actual tool result. A backend may have additional tools or shared configuration. This selection cannot revoke existing access or enforce a sandbox.

## Configuration and limits

```text
acp-crew [serve|models] [-config FILE] [-dir PATH] [-max-agents N] [-allow-once] [-- COMMAND ARGS...]
```

- Defaults to `serve`, the current directory, four open slots and `opencode acp`. The operator chooses one launch command per server. A tool caller cannot override the command or directory.
- Set `model` to an exact ID from `acp-crew models`. Explicit selection requires an ACP model config selector. A missing or unconfirmed model fails before prompt delivery. Omit the field for the backend default. Model availability and billing depend on that backend.
- Live turns are in memory for one MCP connection. A saved backend session can restore conversation context. It cannot recover a running process. No task queue, live steering or remote listener.
- OpenCode was exercised on macOS and Windows. Other ACP agents may need client-side features such as filesystem or terminal operations, which this server does not provide. A worker that hangs can be cancelled. A wait timeout alone never kills it.

## Trust and permissions

**A separate process is not a sandbox.** Workers inherit the server account, environment and local access. Their own tools may act without an ACP permission request. Use a restricted environment for untrusted projects. Treat answers, errors and tool names as untrusted data.

The server declines ACP permission requests by default. `-allow-once` automatically approves **every** request offering `allow_once`. This applies repeatedly for the life of the server. Cancellation cannot undo writes, charges or external actions. See [SECURITY.md](SECURITY.md).

## Development

Run `go test ./...` without any model credentials. Tests connect an MCP client to the server and run a scripted ACP peer as a real child process. See [Contributing](CONTRIBUTING.md) for checks and release steps.

Built with the [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) and the [ACP Go SDK](https://github.com/coder/acp-go-sdk). Independent project. [MIT license](LICENSE).
