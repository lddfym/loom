# Orchestration notes: claude-squad vs opencode

Scope: read-only study for a local-first, single-process, no-frontend Go app that supervises
coding-agent CLIs, keeps session/history, switches models, and runs several named agents.
Nothing was built or modified.

Sources:
- `repos/claude-squad` @ `070eb938` (2026-11-13), full working tree.
- `repos/opencode` was an interrupted fetch: `.git/objects/pack/tmp_pack_4V1G0H`, no refs/HEAD.
  To avoid touching it I read `sst/opencode` (redirects to `anomalyco/opencode`) `dev` @
  `db5d3a8c` via the GitHub API/raw files. Current `dev` is a large Effect-TS monorepo
  (`packages/core`, `packages/ai`, `packages/schema`). Paths below are from that revision.
  Claims are marked UNVERIFIED where they depend on a CLI version I could not execute.

## 1. Proposed architecture (mermaid)
```mermaid
flowchart LR
  subgraph App["our Go process (single process)"]
    API["control API<br/>stdin JSONL or unix socket/SSE"]
    ORCH["orchestrator<br/>agents, sessions, turn queue"]
    SESS["session actor<br/>one goroutine per session"]
    BUS["event bus<br/>typed publish/subscribe"]
    STORE["store<br/>JSONL event log + snapshots"]
    WS["workspace<br/>dir / git worktree"]
    ADP["CLI adapter<br/>Claude Code, later others"]
  end
  API <--> ORCH
  ORCH --> SESS
  SESS <--> BUS
  SESS --> STORE
  SESS --> WS
  SESS <--> ADP
  ADP -->|"spawn, write prompt, signal"| CLI["agent CLI child<br/>(claude -p / interactive)"]
  CLI -->|"stdout events / PTY bytes"| ADP
  BUS --> API
  STORE -. "replay on restart" .-> SESS
```

Boundary rule: the app owns **process + session + event history**; the CLI owns **model calls,
tools, permissions, context compaction**. Anything else is duplication.

## 2. claude-squad: what is essential
**Model.** One `Instance` = title/path/branch/status/program + a tmux session + a git worktree
(`session/instance.go:32-69`). Start creates the worktree, then a detached tmux session running the
program (`session/instance.go:203-285`, `session/tmux/tmux.go:95-157`).

**Persistence.** A single `state.json` holds an array of `InstanceData` (title, path, branch,
status, program, worktree coordinates, diff stats — `session/storage.go:10-42`). Saving rewrites
the whole file (`config/state.go:90-107`).

**Attach/detach.** Attach opens a second PTY running `tmux attach-session`; two goroutines copy
stdout to the terminal and stdin to the PTY; Ctrl-Q detaches (`session/tmux/tmux.go:269-344`,
`347-421`). The UI blocks until the attach channel closes (`app/app.go:779-811`).

**Status detection.** `capture-pane -p -e -J`, SHA-256 the pane text, and treat "hash changed since
last poll" as activity (`session/tmux/tmux.go:204-267`). Prompt detection is substring matching on
English UI strings (`tmux.go:253-260`). The app maps changed→`Running`, prompt→press Enter, else
`Ready` (`app/app.go:238-260`).

**Prompt injection / interrupt.** Writes raw bytes to the PTY, sleeps 100 ms, then sends Enter
(`session/instance.go:632-650`). There is no interrupt API; you type keys or kill the process.
"AutoYes" is a detached daemon that polls every ~1 s and presses Enter on any detected prompt
(`daemon/daemon.go:44-72`).

**Pause/resume.** Pause commits dirty work, detaches tmux, removes the worktree but keeps the branch;
resume re-adds it (`session/instance.go:423-572`, `session/git/worktree_ops.go:116-160`).

**Essential vs incidental.** Essential ideas: per-agent isolated cwd; explicit
start/pause/resume lifecycle; persisted identity↔workspace mapping; a view (attach) that is not the
source of truth; one serialized writer per session. Incidental: tmux as substrate, PTY attach
plumbing, the Bubble Tea TUI, git-worktree-only assumption, the auto-enter daemon, the `gh`
prerequisite.

## 3. opencode: patterns worth copying
### 3.1 Provider/model abstraction and switching
- A model is a value, not a client: `Model.Ref{providerID, id, variant}`, parseable as
  `provider/model#variant` (`packages/schema/src/model.ts:20-50`). Capabilities, cost and limits
  live beside it (`model.ts:100-140`).
- A session stores an optional current `model` and `agent` (`packages/schema/src/session.ts:40-41`).
  Switching is an explicit domain operation that records the previous value and appends a
  transcript event (`packages/core/src/session/session.ts:106-128`).
- Every assistant message stamps the `model` and `agent` that produced it
  (`packages/schema/src/session-message.ts:225-254`), so history is self-describing.
- Selection precedence is: session-level model → agent default → model of the last assistant
  message → provider fallback (`core/src/session/runner/model.ts:98-114`). "Last model" is a cheap
  query over the newest assistant row (`core/src/session/store.ts:214-224`).
- Requests are assembled at send time from stored messages using the **current** model
  (`core/src/session/model-request.ts:129-136`); nothing is bound to a provider client for the life
  of the session.

### 3.2 Keeping context across model/provider changes
This is the most valuable part and the hardest to get right.

- Portable text is always kept; provider-private replay data (`Native`) is stored per content part
  and echoed verbatim (`packages/schema/src/session-message.ts:37-44`).
- On conversion to the next request: call-side native proof (Gemini thought signatures, OpenAI
  encrypted reasoning) is replayed **only to the same model**; hosted-tool results are replayed to
  the same provider; readable reasoning text survives a switch; cut-off/unexecuted tool calls are
  dropped, input errors stay (`core/src/session/runner/to-llm-message.ts:148-226`, especially
  `183-213`).
- Media the target model cannot read is replaced with explicit error text rather than sent
  (`model-request.ts:218-222`). Output limits are refitted to the new context window
  (`model-request.ts:97-105`).
- Model/agent switches themselves are transcript records and become synthetic control messages on
  replay (`session-message.ts:46-60`; `to-llm-message.ts:236-245`).

### 3.3 Session storage
- Current shape is SQLite: `session_v2` (model/agent/permissions/usage), `session_message`
  (`type`, per-session `seq`, JSON `data`), `session_part`, `session_inbox`
  (`core/src/session/sql.ts:28-153`). The message payload is a typed union, not a free blob
  (`packages/schema/src/session-message.ts:313-338`).
- Per-session monotonic `seq` gives ordered history and keyset pagination
  (`core/src/session/store.ts:116-150`).
- A write-ahead execution claim detects turns that died mid-flight; claims survive only crashes,
  and recovery is a DB property, not a shutdown hook (`core/src/session/execution.ts:84-90`,
  `store.ts:274-322`).

For our app, copy the **contract**, not SQLite: one append-only JSONL file per session, each line
`{seq, ts, type, data}`, with an in-memory/index snapshot for fast list/search.

### 3.4 Streaming event bus
- Events are typed definitions split into durable vs ephemeral (`core/src/bus.ts:99-101`). Durable
  events get a per-aggregate sequence and schema version; ephemeral events are live-only
  (`bus.ts:52-101`). Consumers either subscribe live or replay the durable log with a "synced"
  watermark (`bus.ts:146-195`).
- Provider stream deltas are ephemeral and batched at 100 ms; only terminal facts are durable
  (`core/src/session/runner/publish-stream-event.ts:97-108`, `139-161`, `281`, `458-519`). The
  event vocabulary is `session.step.started|streamed|first-token|ended|failed`,
  `session.text.*`, `session.reasoning.*`, `session.tool.called|success|failed|progress`,
  `session.execution.*` (`packages/schema/src/session-event.ts:736-750`).
- In-memory "live text" overlays the persisted message so late joiners see a partial turn without
  duplicating it in storage (`publish-stream-event.ts:281`; `store.ts:203-207`).

### 3.5 Tool and permission model
- Tools are a registry of `{name, input schema, executor}`; each request gets an immutable tool
  snapshot filtered by policy (`core/src/tool.ts:69-164`).
- Permission is `allow|ask|deny` evaluated over action + resources; rules come from agent, session
  and saved project grants, in that order; "unattended" mode converts every ask into deny
  (`core/src/permission.ts:151-158`, `248-294`).
- `ask` creates a pending request, publishes an event, and awaits a reply; the tool call blocks
  until allow/decline (`permission.ts:307-379`, `392-430`). Shell/edit tools call
  `permission.assert` with the session/agent/message/call identity
  (`core/src/tool/plugin/shell.ts:349-386`).

### 3.6 Concurrency, queue and interrupt
- One execution per session key via a coordinator; `interrupt` only acknowledges, and cleanup
  settles asynchronously (`core/src/session/run-coordinator.ts:8-30`, `155-173`;
  `execution.ts:23-47`, `200-216`).
- Input queue distinguishes `steer` (delivered at the next step boundary inside the current turn)
  from `queue` (next turn) (`core/src/session/inbox.ts:66-78`, `275-292`, `510-534`).

## 4. Patterns to adopt
1. **Append-only, typed session log with per-session `seq`.** Basis for resume, replay, pagination
   and crash recovery; avoids the claude-squad whole-file rewrite. (3.3)
2. **Model/agent as a stored value plus explicit switch records; stamp every assistant message.**
   Makes switching auditable and history portable. (3.1)
3. **Selection precedence session → agent → last-used → default.** "Last-used" is what stops a
   resumed session from silently moving to a new global default. (3.1)
4. **Preserve provider-native blobs but gate replay by model/provider; degrade to portable text.**
   Necessary for reasoning signatures and tool-call replay without poisoning a new provider. (3.2)
5. **Separate durable facts from ephemeral deltas.** Persist step/tool terminals; stream deltas in
   memory with coalescing. Keeps the log small and live output cheap. (3.4)
6. **One serialized execution per session + a two-mode input queue.** `steer` vs `queue` maps
   cleanly onto "nudge the running agent" vs "next prompt". (3.6)
7. **Async permission request/reply keyed by tool-call ID.** Works even with no UI (deny by
   default), and leaves a durable audit trail. (3.5)
8. **Write-ahead claim for in-flight turns.** On startup, an open claim means "interrupted, not
   finished"; resume or mark it failed instead of guessing. (3.3)

## 5. Anti-patterns / avoid
- **Screen-scraping for status and prompts.** claude-squad hashes rendered pane text and matches
  English strings such as `"No, and tell Claude what to do differently"` (`tmux.go:246-267`). It
  breaks on copy changes, locale, theme, ANSI width. Prefer a structured CLI event stream; fall back
  to scraping only behind one adapter with tests.
- **Blind auto-approval.** The daemon presses Enter on any detected prompt (`daemon.go:51-52`).
  This approves arbitrary tool execution. If auto-approve exists, make it an explicit policy
  (allow-list + deny-list), never "output changed ⇒ press Enter".
- **Fixed-sleep byte injection.** `SendKeys` + `sleep(100ms)` + Enter (`instance.go:632-650`), plus
  a "nuke first 64 stdin bytes" heuristic on attach (`tmux.go:316-327`). No delivery ack, no
  idempotency. Use a write-then-parse-ack loop, or the CLI's stdin protocol.
- **One global mutable state file with two writers.** TUI and daemon both rewrite `state.json`
  (`config/state.go:90-107`; `daemon.go:84-86`), with no lock, fsync or atomic rename. Use
  per-session files + flock + `write temp → rename`.
- **Abort-on-first-bad-record loading.** `LoadInstances` fails the whole list on one bad instance
  (`storage.go:84-92`); the code even acknowledges this (`instance.go:249-254`). Skip/quarantine
  bad records instead.
- **Identity coupled to display name.** Title becomes the tmux name and cannot change after start
  (`instance.go:405-411`; `tmux.go:68-72`); sanitization can collide. Use an immutable UUID plus a
  mutable label.
- **Relying on tmux scrollback as history.** `history-limit 10000` and `capture-pane -S - -E -`
  (`tmux.go:136-140`, `instance.go:652-658`) is not a durable transcript. Persist messages.
- **Copying opencode's framework.** Effect-TS layers, Drizzle, dozens of migrations, dozens of
  provider adapters and a full event-sourcing system (`bus.ts`, `sql.ts`, migrations) are product-scale.
  Copy the data contracts and the durable/ephemeral split; do not copy the framework or build a
  provider matrix we will delegate to CLIs.
- **Per-instance 500 ms polling.** claude-squad re-captures every active pane on a timer
  (`app/app.go:954-982`). With N agents that is N terminal reads/sec. Push events from adapters.

## 6. Proposed module split (7 modules)
| Module | Owns | Key interface |
|---|---|---|
| `internal/adapter` | CLI specifics: flags, spawn, stdin/stdout framing, session-ID mapping, interrupt signal, capability probe | `Adapter.Start(ctx, Spec) (Run, error)`, `Run.Send`, `Run.Interrupt`, `Run.Events() <-chan Event` |
| `internal/agent` | Child process supervision: PTY or pipes, cwd/env, restart, exit codes, log capture | `Process` (spawn/wait/signal) used by adapters |
| `internal/session` | Domain: Session, Message union, model/agent selection, turn state machine, queue (`steer`/`queue`) | pure functions + `Actor.Submit`, `Actor.Interrupt` |
| `internal/store` | Append-only JSONL per session, `seq`, atomic write/flock, snapshot index, replay | `Append(sessionID, Event)`, `Read(fromSeq)`, `List/Get` |
| `internal/bus` | Typed in-process pub/sub; ephemeral deltas vs durable events; SSE/JSONL fan-out | `Publish(Event)`, `Subscribe(filter) <-chan Event` |
| `internal/workspace` | Project registry, plain dirs, optional git worktree create/remove/prune, branch naming | `Prepare(agentID) (Path, error)`, `Pause/Resume/Cleanup` |
| `internal/orchestrator` + `cmd/` | Registry of named agents/sessions, lifecycle, concurrency, control API (stdin JSONL / unix socket) | `CreateAgent`, `CreateSession`, `Prompt`, `SwitchModel`, `Attach` |

Suggested data model (one JSONL line per message/event):

```json
{"seq":42,"ts":"2026-12-04T10:00:00Z","type":"assistant","data":{"agent":"reviewer","model":{"providerID":"anthropic","id":"claude-sonnet-4-5"},"content":[{"type":"text","text":"..."}]}}
{"seq":43,"ts":"...","type":"model-switched","data":{"model":{"providerID":"anthropic","id":"claude-opus-4-1"},"previous":{"providerID":"anthropic","id":"claude-sonnet-4-5"}}}
```

## 7. Own vs delegate
| Concern | Own it | Delegate to CLI |
|---|---|---|
| Process lifecycle, cwd, env, signals | yes | — |
| Session identity + resume token | yes (map our UUID ↔ CLI session id) | CLI stores conversation |
| Message/event log, `seq`, replay | yes | — |
| Model catalog, auth, pricing | cache/display only | yes |
| Model switch mechanics | record intent + orchestrate restart/flag | yes |
| Streaming tokens, tool calls, approvals | consume/forward/audit | yes (produce) |
| Permission policy | per-agent/session allow/ask/deny overlay | enforcement inside CLI |
| Context compaction | record the event | yes |
| Status | derive from adapter events | yes (emit) |
| Git worktrees | yes (if multi-agent isolation needed) | no |

**Practical consequence for Claude Code first:** treat the CLI as the provider. Our `SwitchModel`
should append a `model-switched` record, then either pass the model flag on the next resume or use
the CLI's in-session model command, whichever the installed version supports. Which of these works,
and whether the CLI keeps the same session ID across a model restart, is **UNVERIFIED** here — probe
`claude --help`/version at startup and keep it inside one adapter.

## 8. UNVERIFIED / gaps
- Claude Code CLI flags for model selection, resume and structured streaming; behavior may differ by
  version. The sibling `notes-protocols.md` covers the SDK/stream-json contract and should be the
  authority before implementing the adapter.
- Whether a Claude Code session can switch models without process restart while preserving context.
- opencode `dev` moves fast; line numbers are tied to `db5d3a8c`. The release line may still use the
  older JSON-file storage instead of the SQLite schema described here.
- claude-squad's `Status` values are inferred from the app's mapping (`app.go:238-260`); the enum
  itself is only `Running/Ready/Loading/Paused` (`instance.go:18-29`), not a real agent state.
- `tmux` capture behavior/ANSI wrapping varies by terminal and tmux version; the scrape heuristics
  were not executed against Claude Code here.
