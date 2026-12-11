# Protocol notes: agentapi, Claude Agent SDK (Python), Codex

Scope: transport/CLI contracts a local-first Go app needs to wrap several coding-agent CLIs.
Read from the checked-out sources; inferred items are marked UNVERIFIED. No repos modified, nothing
built. Roots: `repos/agentapi` (coder/agentapi, deprecated upstream),
`repos/claude-agent-sdk-python`, `repos/codex` (partial working tree — missing files read via
`git show HEAD:...`, HEAD `f5089a5a6a9c07719eaf648e8fb0f896ccdfc685`, 2026-12-04).

## 1. agentapi — HTTP/SSE over a PTY, not a provider interface

One long-lived child per conversation on a PTY, plus an HTTP server that scrapes the terminal
screen. `SetupProcess` spawns the CLI (`lib/httpapi/setup.go:27-51`); an experimental ACP transport
replaces the PTY with pipes (`setup.go:53-123`, `x/acpio/acpio.go`).

Routes (`lib/httpapi/server.go:386-430`): `GET /status`, `GET /messages`, `POST /message`,
`POST /upload`, SSE `GET /events`, `GET /internal/screen` (raw screen), `GET /chat` (static UI).

Message model (`lib/httpapi/models.go:12-90`): `Message{id, content, role, time}`, `MessageType` =
`user|raw` (14-17), `Transport` = `pty|acp` (28-33). `POST /message` accepts only `{content, type}`
(68-71; handler `server.go:473-493`); `type:"raw"` writes bytes straight to the PTY. No model,
session id, token, cost, tool-call, or approval field exists anywhere.

```json
POST /message  {"content": "fix the failing test", "type": "user"}
GET  /status   {"status": "running", "agent_type": "claude", "transport": "pty"}
```

Events (`lib/httpapi/events.go:17-31`): `message_update`, `status_change`, `screen_update`,
`agent_error`; `AgentStatus` is only `running|stable`. Subscribers get a full initial snapshot then
live deltas (`server.go:540-578`). Screen polling is ~25 ms (`snapshotInterval` in `server.go`), so
semantic updates are quantized to the refresh rate (exact constant UNVERIFIED).

**No provider adapter exists.** `msgfmt.AgentType` enumerates `claude, goose, aider, codex, gemini,
copilot, amp, cursor, auggie, amazonq, opencode, custom` (`lib/msgfmt/msgfmt.go:232-248`) but only
selects text heuristics: `FormatAgentMessage` (278-307) strips echoed input and box-drawing,
`format_tool_call.go:128-156` reformats tool output, `agent_readiness.go` matches per-agent
readiness strings. All of it consumes rendered terminal text.

**Interrupt/resume.** No interrupt endpoint; callers write Ctrl-C via `type:"raw"` or kill the
process. `SaveState()` serializes *scraped* messages plus the initial prompt
(`lib/screentracker/pty_conversation.go:618+`, load 707-760) — not a resumable agent session. The
ACP path creates a session in-process (`x/acpio/acpio.go:157-172`) and cancels on stop (176-178);
no cross-process resume observed.

**Cannot unify:** structured tool calls, token streaming, thinking, model selection, session
ids/resume, usage/cost, structured permissions, images, subagents. Any TUI change also breaks the
screen→message mapping.

## 2. claude-agent-sdk-python — bidirectional stream-json + in-band control

Spawn `claude` with `--output-format stream-json --verbose --input-format stream-json`
(`_internal/transport/subprocess_cli.py:568-835`; output format 576, input format always appended
831-833; `--verbose` is always emitted).

User frame (`client.py:248-256`, 289-297):

```json
{"type":"user","message":{"role":"user","content":"hello"},"parent_tool_use_id":null,"session_id":"default"}
```

Output frames (parser `_internal/message_parser.py:73-95`; types `types.py`):
- `assistant` — `{type, message:{content:[blocks]}, parent_tool_use_id, session_id, uuid}`; blocks
  `text`/`thinking`/`tool_use`/`tool_result` (`types.py:1245-1274`).
- `user` — tool results echoed back (`types.py:1424-1435`).
- `system` — subtype-tagged; `init` carries session metadata (`SystemInitData`,
  `types.py:1532-1584`: `session_id`, `cwd`, `model`, `tools`, `mcp_servers`, `permissionMode`,
  `slash_commands`, `skills`, `plugins`, `capabilities`).
- `result` — terminal frame per turn (`ResultMessage`, `types.py:1766-1824`: `session_id`, `usage`,
  `total_cost_usd`, `model_usage`, `permission_denials`, `structured_output`, `terminal_reason`,
  `user_message_uuid(s)`).
- `stream_event` — only with `--include-partial-messages` (`subprocess_cli.py:730-731`); wraps raw
  Anthropic streaming events, e.g. `{"type":"stream_event","uuid":"...","session_id":"...",
  "event":{"type":"message_start"}}` (`tests/test_message_parser.py:925-933`).

```json
{"type":"system","subtype":"init","session_id":"5f0c...","model":"claude-...","cwd":"/work","tools":[...],"permissionMode":"default"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Looking..."}]},"session_id":"5f0c...","uuid":"..."}
{"type":"result","subtype":"success","session_id":"5f0c...","is_error":false,"total_cost_usd":0.012,"usage":{...},"terminal_reason":"end_turn"}
```

**Control protocol (in-band, same stdin/stdout).** Envelope
`{"type":"control_request","request_id":"req_1_ab12","request":{...}}` (`_internal/query.py:761-806`);
reply `{"type":"control_response","response":{"subtype":"success","request_id":...,"response":{...}}}`
(types `types.py:2921-3025`). Subtypes: `initialize`, `interrupt`, `set_permission_mode`,
`set_model`, plus reverse CLI→SDK `can_use_tool`, `hook_callback`, `mcp_message`, and
`rewind_files`, `mcp_reconnect`, `mcp_toggle`, `stop_task`.

- `initialize` is sent first, registers hooks/agents before the first user frame
  (`query.py:339-417`); response stored as server info (`client.py:540-564`). Response fields are
  untyped `dict` — UNVERIFIED beyond "whatever the CLI returns".
- `interrupt` takes no arguments (`query.py:847-849`); the turn ends with a `result` whose
  `terminal_reason` is `aborted_streaming` or `aborted_tools`.
- `set_model` / `set_permission_mode` take effect mid-session (`query.py:851-867`).
- Permission prompt: CLI sends `can_use_tool`; SDK answers
  `{"behavior":"allow","updatedInput":{...},"updatedPermissions":[...]}` or
  `{"behavior":"deny","message":"...","interrupt":true}` (`query.py:631-759`, `types.py:294-316`).
  Needs `--permission-prompt-tool` or equivalent wiring (`subprocess_cli.py:655-661`).

```json
{"type":"control_request","request_id":"req_2_9f","request":{"subtype":"interrupt"}}
{"type":"control_request","request_id":"req_3_1c","request":{"subtype":"set_model","model":"claude-..."}}
{"type":"control_request","request_id":"req_4_22","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{...}}}
{"type":"control_response","response":{"subtype":"success","request_id":"req_4_22","response":{"behavior":"allow","updatedInput":{...}}}}
```

**Sessions.** `--session-id <uuid>` pins a new session's id (`subprocess_cli.py:678-682`);
`--resume=<id>` (671-676); `--continue` (668-669); `--fork-session` (739-740);
`--resume-session-at <uuid>` and `--resume-drops-turn` (742-759). `--settings` is passed as two argv
entries (684-693) — a Go wrapper must not join them.

**Negotiate at startup:** `--model` (644-645), `--permission-mode` (663-666; values
`default|acceptEdits|plan|bypassPermissions|dontAsk|auto`, `types.py:25-27`), thinking/effort
(`--thinking*`, `--effort`, 793-818), structured output (`--json-schema`, 820-829), `--add-dir`,
MCP config, strict-mcp-config, subagents.

## 3. codex — `codex exec --json` (one-shot) and app-server (JSON-RPC)

**Two surfaces, one engine.** `codex exec` is a thin in-process app-server client
(`codex-rs/exec/src/lib.rs:22-29`); it drives `thread/start` / `thread/resume` / `turn/start` and
projects the result onto a reduced JSONL schema. A long-lived Go app should prefer app-server.

### 3a. `codex exec --json`

Flags: `--json` (`codex-rs/exec/src/cli.rs:95-102`), `-o/--output-last-message` (104-111);
subcommands `resume`, `fork`, `review` (204-214). One JSON object per line on stdout, emitted at
`event_processor_with_jsonl_output.rs:109-118`; item ids are `item_0`, `item_1`, ...

Event types (`codex-rs/exec/src/exec_events.rs:9-38`): `thread.started`, `turn.started`,
`item.started`, `item.updated`, `item.completed`, `turn.completed`, `turn.failed`, `error`.

```json
{"type":"thread.started","thread_id":"0199..."}
{"type":"turn.started"}
{"type":"item.started","item":{"id":"item_0","type":"command_execution","command":"bash -lc ls","aggregated_output":"","exit_code":null,"status":"in_progress"}}
{"type":"item.completed","item":{"id":"item_0","type":"command_execution","command":"bash -lc ls","aggregated_output":"a.txt\n","exit_code":0,"status":"completed"}}
{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"Done."}}
{"type":"turn.completed","usage":{"input_tokens":1234,"cached_input_tokens":1000,"output_tokens":56}}
```

Item types (`exec_events.rs:106-134`): `agent_message`, `reasoning`, `command_execution`,
`file_change`, `mcp_tool_call`, `collab_tool_call`, `web_search`, `todo_list`, `error`.
`turn.failed` and `error` carry `{message}` (`exec_events.rs:40-95`; mapping
`event_processor_with_jsonl_output.rs:437-616`). An interrupted turn emits **no terminal event** —
the processor just shuts down (`...jsonl_output.rs:573-577`); error/truncation exits 1
(`exec/src/lib.rs:1686-1696`).

**Resume.** `codex exec resume <SESSION_ID|name> "<prompt>"`, or `--last` (`exec/src/cli.rs:269-286`).
Internally `thread/resume` with `{thread_id, model, cwd, approval_policy, sandbox, permissions,
exclude_turns}` (`exec/src/lib.rs:1176-1205`, params 1855-1882); new threads use `thread/start` with
model/provider/approval/sandbox/permissions/ephemeral (`lib.rs:1730-1756`).

**Control.** Sandboxes `read-only|workspace-write|danger-full-access`
(`utils/cli/src/sandbox_mode_cli_arg.rs:11-27`); approval policy plus
`--dangerously-bypass-approvals-and-sandbox` (alias `yolo`), `--approve-for-me`
(`utils/cli/src/shared_options.rs:15-81`); `--model/-m`, `--profile/-p`, `--cd/-C`, `--add-dir`.
**Interrupt** is SIGINT/SIGTERM, mapped to in-band `turn/interrupt` (`exec/src/lib.rs:1368-1384`,
send 1553-1581); SIGKILL cannot be intercepted.

### 3b. app-server JSON-RPC

Newline-delimited JSON-RPC 2.0 over stdio (also websocket/unix; `codex app-server`,
`codex-rs/cli/src/main.rs:175,571-637`). Framing: one JSON per line in and out
(`app-server-transport/src/transport/stdio.rs:59-73`, reader 118-127).

Methods (`app-server-protocol/src/protocol/common.rs`): `initialize` (531), `thread/start` (583),
`thread/resume` (589), `thread/fork` (595), `turn/start` (1145), `turn/steer` (1158),
`turn/interrupt` (1164). Notifications: `thread/started`, `turn/started`, `turn/completed`,
`item/started`, `item/completed`, `hook/started`, `hook/completed`, `turn/plan/updated`, `error`
(common.rs:2100-2150).

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"myapp","version":"0.1"},"capabilities":{}}}
{"jsonrpc":"2.0","id":2,"method":"thread/start","params":{"model":"gpt-...","cwd":"/work","approvalPolicy":"on-request","sandbox":"workspace-write"}}
{"jsonrpc":"2.0","id":3,"method":"turn/start","params":{"threadId":"0199...","input":[{"type":"text","text":"hi"}]}}
{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"0199...","turn":{"id":"...","status":"completed"}}}
{"jsonrpc":"2.0","id":4,"method":"turn/interrupt","params":{"threadId":"0199...","turnId":"..."}}
```

Types: `InitializeParams{clientInfo, capabilities}` (`protocol/v1.rs:29-74`); `ThreadStartParams`
(`v2/thread.rs:64-174`); `ThreadResumeParams{thread_id, history?, path?, model, cwd,
approval_policy, sandbox, permissions, exclude_turns}` (`v2/thread.rs:379-458`); `TurnStartParams`
(`v2/turn.rs:181-316`); `TurnInterruptParams{thread_id, turn_id}` (370-376); `TurnStatus` =
`completed|interrupted|failed|inProgress` (`v2/turn.rs:31-39`). `UserInput` is a tagged union
(`protocol/src/user_input.rs:17-61`): `text` (with `text_elements`), `image`, `local_image`,
`audio`, `local_audio`, `skill`, `mention` — model these, not just strings.

## Capability mapping

| Capability | Claude (stream-json) | Codex (app-server / exec) |
|---|---|---|
| Transport | NDJSON in+out, one process per session | NDJSON JSON-RPC over stdio (or ws/unix) |
| User input | `user` frame, string or content blocks | `turn/start` `input: UserInput[]` |
| Streaming tokens | `stream_event` via `--include-partial-messages` | `item/updated`; exec `item.updated` |
| Tool calls | `tool_use` / `tool_result` blocks | typed `ThreadItem`s (`command_execution`, `file_change`, `mcp_tool_call`, ...) |
| Thinking | `thinking` block; `--thinking`, `--effort` | `reasoning` item |
| Permission prompt | reverse `can_use_tool` → allow/deny + updatedInput | approval policy + sandbox; no per-call callback in exec (app-server shape UNVERIFIED) |
| Mid-turn model change | `set_model` control request | `thread/resume`/`thread/start` params; `turn/steer` (semantics UNVERIFIED) |
| Interrupt | `interrupt` request; `terminal_reason=aborted_*` | SIGINT/SIGTERM → `turn/interrupt`; exec emits no terminal event |
| Session id | `system/init.session_id`, echoed per frame | `thread.started.thread_id` / `thread/start` result |
| Resume | `--resume=<id>`, `--continue`, `--fork-session`, `--resume-session-at` | `thread/resume`; `exec resume <id>|--last` |
| Usage / cost | `result.usage`, `total_cost_usd`, `model_usage` | `turn.completed.usage` (tokens only) |
| Subagents | `init` + `parent_tool_use_id`; `forwardSubagentText` | `collab_tool_call` item |

Not unifiable without loss: Claude cost/`model_usage` and structured output have no Codex
equivalent; Codex's sandbox/approval pair has no Claude equivalent (Claude has permission modes plus
a per-call callback); Claude thinking blocks carry signatures, Codex reasoning items do not.

## Design implications for a Go `Provider` interface

- Model the domain as **Session → Turn → Item**, not messages; both CLIs already agree on this.
- Keep **transport separate from semantics**: `Codec` (NDJSON framing) + `Protocol` (method
  dispatch) + `Provider` (domain verbs). agentapi's mistake was fusing scraped text into all three.
- `Provider` verbs: `Start(ctx, Config) (Session, error)`, `Send(ctx, Input)`, `Interrupt(ctx)`,
  `Close(ctx)`, plus `Events() <-chan Event`.
- `Event` is a tagged union: session-started, turn-started, item-started/updated/completed,
  turn-completed/failed/interrupted, permission-requested, error.
- Items stay generic (`Kind`, `ID`, `Status`, `json.RawMessage`) with typed accessors per kind; do
  not force one struct over both schemas.
- Input is a union (text/image/local file/skill/mention) or you lose Codex features and Claude
  blocks.
- Session identity: opaque `SessionID` plus adapter-specific `ResumeToken`; never assume UUID vs
  name (Codex accepts names and `--last`, Claude only UUIDs).
- Interrupt has two layers: graceful (in-band request or signal) and hard (kill with timeout). Prefer
  the app-server for Codex when interrupt matters; its in-band path beats signal handling.
- Treat crash/SIGKILL as a terminal state: Codex exec emits no terminal event on interrupt, so the
  wrapper must synthesize `turn.interrupted` on process exit.
- Normalize permissions to `PermissionRequest{ItemID, Tool, Input, Choices}` and
  `Decision{Allow, UpdatedInput, Remember, Interrupt}`; map Claude `can_use_tool` directly and
  Codex policy to automatic decisions.
- Negotiate capabilities at handshake and gate UI on them (thinking, cost, structured output,
  images) instead of per-provider `if`s.
- Keep raw bytes alongside every decoded frame; schema drift is guaranteed and raw traces are the
  cheapest recovery path.
- One supervisor goroutine per child owns stdin/stdout with backpressure; a blocked consumer must
  never stall the read loop.
- Do not persist scraped text as conversation state. Persist `SessionID` + your own event log and
  resume by id (Claude `--resume`, Codex `thread/resume`).
- Usage: `Usage{InputTokens, CachedInputTokens, OutputTokens, CostUSD *float64}`; leave `CostUSD`
  nil for Codex and compute externally.
- Error model: transport (bad frame/EOF), protocol (JSON-RPC `error`, Claude `is_error`), and agent
  (`turn.failed`, `error` item) — different retry semantics.
- Version-pin by probing: run a cheap `initialize`/`thread/start` smoke turn and assert expected
  notification names, not just `--version`.

### UNVERIFIED / gaps

- agentapi's exact screen snapshot constant and the Huma SSE `event:` line framing.
- Claude `initialize` response schema (typed only as `dict` in the Python SDK).
- Codex app-server per-tool-call approval callback shape (exec exposes only policy + sandbox).
- `turn/steer` semantics and whether it can mutate the in-flight turn's input.
- Codex structured output / JSON-schema equivalent.
- Whether Claude `--resume` rejects a session id created under a different cwd (docs imply cwd-scoped).
