# Provider 适配器

> 目标：新增一个 coding CLI 只需要写一个包，不改 `engine`、`store`、`cli` 的业务逻辑。
> 本文记录接口契约、两个现有适配器的真实协议，以及新增适配器的步骤。

## 1. 契约

```go
type Provider interface {
    Name() string
    Capabilities() Capabilities
    Models() []string
    Open(ctx context.Context, opts OpenOptions) (Conversation, error)
}

type Conversation interface {
    Turn(ctx context.Context, req TurnRequest) (*TurnResult, error)
    Interrupt() error
    SetModel(ctx context.Context, model string) error
    NativeID() string
    Model() string
    Close() error
}
```

`Open` 拿到的是**不可变配置**（model、resume id、cwd、系统提示、权限模式、额外 env）。
`Turn` 必须阻塞到本轮结束或 ctx 取消；取消时应尽量软中断。`Close` 必须可重复调用。

适配器只做三件事：**翻译输入帧、翻译输出事件、托管进程**。它不知道 session、agent、
A2A、工作流，也不写任何文件。

## 2. 能力声明

```go
type Capabilities struct {
    Streaming       bool // 文本块级流式（否则整段返回）
    SoftInterrupt   bool // 中断后进程与原生上下文仍存活
    Steer           bool // turn 运行中注入新消息
    LiveModelSwitch bool // 不重启进程换模型
    NativeResume    bool // 可用原生 session id 续接
}
```

engine 只依据这份声明做决策：

| 能力为 false 时 | engine 的降级 |
| --- | --- |
| `SoftInterrupt` | `ctx` 取消 → 适配器/engine 杀进程组；下一轮用 `NativeID` resume |
| `Steer` | 插入文本入队，本轮结束后作为 follow-up turn 执行（`max_followups` 限制） |
| `LiveModelSwitch` | `Close` → 用同一个 `NativeID` + 新 model 重新 `Open` |
| `NativeResume` | 每次都按新线程处理，用 transcript handoff 开头 |
| `Streaming` | 不等流式回调，直接使用 `TurnResult.Text` |

**不要为了“看起来完整”而声明未实现的能力。** 上层的行为差异全部来自这张表。

## 3. Claude Code 适配器（`internal/provider/claude`）

同时兼容 `claude` 与百度 `ducc` 等 stream-json 兼容实现；区别只是 `command`。

### 3.1 进程模型

一个 `Conversation` = 一个常驻进程，stdin 在整个会话期间保持打开：

```bash
claude -p \
  --input-format stream-json \
  --output-format stream-json \
  --verbose \
  --model <model> \
  --permission-mode <mode> \
  --append-system-prompt <prompt> \
  [--resume <native-id>]
```

- `-p` 与双向 stream-json 是常驻的前提；没有它，每次 turn 都要重启进程。
- `--resume` 只在**必须重启**时使用：崩溃、应用重启、或 engine 要求换系统提示。
- `--append-system-prompt` 把 Loom 的 agent 身份、工作流、工作目录协议追加到 CLI
  自己的系统提示之后，不覆盖它。
- 进程启动在独立进程组中（`procutil.SetProcessGroup`），中断/退出按组发信号。

### 3.2 帧

**输入**（Loom → CLI）：

```json
{"type":"user","message":{"role":"user","content":"..."},"parent_tool_use_id":null,"session_id":"default"}
```

**输出**（CLI → Loom），Loom 关心的帧：

| 帧 | 用途 |
| --- | --- |
| `system` / `subtype=init` | 拿 `session_id`，完成握手 |
| `assistant` | `message.content[]` 的 `text` 块 → `OnText`；`tool_use` → `OnTool` |
| `result` | 本轮结束；`is_error`、`usage`、最终文本 |
| `control_request` | CLI 请求 Loom 响应（hook 回调、初始化等） |
| `control_response` | 对 Loom 发出的控制请求的应答 |

**控制请求**（Loom → CLI，带 `request_id` 等待应答）：

| subtype | 作用 |
| --- | --- |
| `initialize` | 握手，声明 hook 回调 |
| `set_model` | 运行中换模型（保持进程与上下文） |
| `interrupt` | 软中断当前 turn |

### 3.3 中途注入（steer）

Claude 的 hook 是唯一的“turn 运行中把文本送进模型”的通道。Loom 注册五个事件：

```
UserPromptSubmit, PreToolUse, PostToolUse, PostToolUseFailure, Stop
```

当 CLI 发来 `hook_callback`（`callback_id == "loom-steer-<Event>"`）时：

- 队列里有待注入文本：
  - `Stop` → `{"decision":"block","reason": text}`，让同一循环带着新消息继续；
  - 其他事件 → `hookSpecificOutput.additionalContext = text`；
  - 触发 `OnSupplementDelivered`，CLI 显示“steer delivered”。
- 队列为空 → 返回空成功响应，绝不让 CLI 阻塞等待。
- 子 agent 的 hook（`parent_tool_use_id` / `agent_id` 非空）不注入，避免串话。

### 3.4 超时与清理

| 阶段 | 超时 |
| --- | --- |
| 初始化握手 | 10s |
| `set_model` 控制请求 | 8s |
| 软中断到进程退出 | 5s，随后 SIGTERM 组 |
| SIGTERM 到 SIGKILL | 2s |
| `Close` 宽限 | 1.5s |

stderr 保留尾部 2KB，进程异常退出时附在错误里。

## 4. Codex 适配器（`internal/provider/codex`）

`codex exec` 是**每轮一个进程**，因此能力天然更窄：

```bash
codex exec --json --skip-git-repo-check \
  [-C <cwd>] [--model <model>] [--sandbox <mode>] \
  [resume <thread-id>] -- <prompt>
```

- `--json` 输出 JSONL 事件；`thread.started` 里的 thread id 由 engine 持久化。
- 下一轮用 `codex exec resume <id>` 续接原生上下文。
- `--` 防止以 `-` 开头的 prompt 被当成 flag。
- `SetModel` 只改状态：下一轮用新的 `--model` + 同一个 thread id 起进程。
- `Interrupt` 杀当前进程组；thread 仍可 resume。
- 能力声明：`Streaming=true`（item 级，不是 token 级）、其余四项均为 `false`。

Codex 的常驻 app-server（JSON-RPC `thread/start`、`turn/start`、`turn/steer`、
`turn/interrupt`）是未来升级路径；届时只替换这个包，engine 不动。

## 5. 新增一个适配器

1. **建包** `internal/provider/<name>/`，实现 `Provider` + `Conversation`。
   不要导入 `engine`、`store`、`config`、`cli`。
2. **声明能力**：逐项问“真的支持吗？”，不支持就写 false，并在包注释里写降级后果。
3. **翻译事件**：把 CLI 的私有 JSON 收敛成 `OnText` / `OnTool` / `TurnResult`；
   原始事件通过 `OnEvent` 透传用于调试。
4. **托管进程**：用 `procutil` 建独立进程组；stdout 扫描 buffer 至少 32MB；
   stderr 保留尾部；`Close` 可重复调用。
5. **注册**：在 `internal/cli/cli.go` 的 `reg.Register("<type>", <pkg>.New)` 加一行。
6. **配置**：在 `providers.json` 里 `"type"` 指向该名字，可实例化多份（不同 command/env）。
7. **测试**：
   - argv/能力：纯函数单测（参考 `provider/codex/codex_test.go`）；
   - 协议：用假 CLI 脚本喂固定 JSONL（参考 `provider/claude/claude_test.go`）；
   - 真实 CLI：`LOOM_REAL_CLI=<bin>` 的 opt-in smoke，默认跳过。

## 6. 常见错误

| 现象 | 原因 |
| --- | --- |
| `provider "x" unavailable` | 二进制不在 PATH；用 `command` 或 `LOOM_*_BIN` 指定 |
| turn 永远不结束 | 没等到终止帧（如 `result`），或 stdin 被提前关闭 |
| 换模型后上下文丢失 | 重启进程时没带 `--resume` / `resume <id>` |
| 中断后进程残留 | 只杀了子进程，没杀进程组 |
| steer 串到子 agent | 没过滤 `parent_tool_use_id` / `agent_id` |
