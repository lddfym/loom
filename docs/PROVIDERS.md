# Harness 适配器

> 目标：新增一个 coding CLI 只需要写一个包，不改 `collaboration`、`store`、`web` 的业务逻辑。
> 本文记录接口契约、两个现有适配器的真实协议，以及新增适配器的步骤。

## 1. 契约

Server 的执行边界是 `runtime.Executor`。它获取已注册机器的公开清单，下发并发设置，并通过 `Execute(ctx, task, stream)` 请求一次执行。任务含明确的 Harness 名称、目录、模型、提示、授权工具名和可选恢复标识。返回值为 `runtime.Result` 和错误。

执行机的本地适配器实现 `harness.Runner`。Runtime 从 `providers.json` 读取本机命令、环境与 MCP 设置。只有明确开放的配置会进入清单。每轮由 Worker 调用 `Open`、`Turn`、`Close`。原生线程可跨轮恢复，进程由当前轮次持有。

## 2. 能力声明

`Runner.Capabilities()` 返回 `runtime.Capabilities`。机器页面展示适配器能力。当前 Web 调度允许停止整批任务，模型变更在下一轮生效。运行中的补充消息与进程内切换模型只属于本地适配器接口。

| 字段 | Claude Code | Codex exec |
| --- | --- | --- |
| Streaming | 文本片段 | 完成的条目 |
| SoftInterrupt | 支持 | 终止进程组 |
| Steer | Hook 注入 | 不支持 |
| LiveModelSwitch | set_model | 不支持 |
| NativeResume | --resume | exec resume |

## 3. Claude Code 适配器（`internal/harness/claude`）

适配器使用 Claude Code 的 stream-json 协议。使用其他封装命令时，需要同时支持严格 MCP 配置、工具清单和 PreToolUse 回调。见[执行位置与工具授权](DESIGN.md#12-执行位置与工具授权)。

### 3.1 进程模型

每次打开 `Conversation` 启动一个进程，保持 stdin 打开以处理控制请求。

```bash
claude -p \
  --input-format stream-json \
  --output-format stream-json \
  --verbose \
  [--model <model>] \
  [--permission-mode <mode>] \
  --append-system-prompt <prompt> \
  [--resume <native-id>]
```

- 未指定模型时省略 `--model`，由本机 CLI 选择可用的默认模型。
- 仅在该机的 Harness 显式配置权限模式时传入 `--permission-mode`。
- 只有任务带有可用原生 ID 时才传入 `--resume`。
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

适配器通过以下 hook 接收补充消息。

```
UserPromptSubmit, PreToolUse, PostToolUse, PostToolUseFailure, Stop
```

当 CLI 发来 `hook_callback`（`callback_id == "loom-steer-<Event>"`）时：

- 队列里有待注入文本：
  - `Stop` → `{"decision":"block","reason": text}`，让同一循环带着新消息继续；
  - 其他事件 → `hookSpecificOutput.additionalContext = text`；
  - 触发 `OnSupplementDelivered`。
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

## 4. Codex 适配器（`internal/harness/codex`）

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
- 能力声明：`Streaming=true`（item 级，不是 token 级）、`NativeResume=true`，其余三项为 `false`。

Codex 的常驻 app-server（JSON-RPC `thread/start`、`turn/start`、`turn/steer`、
`turn/interrupt`）是未来升级路径；届时只替换这个包，engine 不动。

## 5. 新增一个适配器

1. **建包** `internal/harness/<name>/`，实现 `Runner` + `Conversation`。
   不要导入 `collaboration`、`store`、`config`、`web`。
2. **声明能力**：逐项问“真的支持吗？”，不支持就写 false，并在包注释里写降级后果。
3. **翻译事件**：把 CLI 的私有 JSON 收敛成 `OnText` / `OnTool` / `runtime.Result`；
   原始事件通过 `OnEvent` 透传用于调试。
4. **托管进程**：用 `procutil` 建独立进程组；stdout 扫描 buffer 至少 32MB；
   stderr 保留尾部；`Close` 可重复调用。
5. **注册**：在 `internal/runtime/worker/run.go` 的 `localAdapter` 中添加构造分支。
6. **配置**：在 `providers.json` 里 `"type"` 指向该名字，可实例化多份（不同 command/env）。
7. **测试**：
   - argv/能力：纯函数单测（参考 `harness/codex/codex_test.go`）；
   - 协议：用假 CLI 脚本喂固定 JSONL（参考 `harness/claude/claude_test.go`）；
   - 真实 CLI：`LOOM_REAL_CLI=<bin>` 的 opt-in smoke，默认跳过。

## 6. 常见错误

| 现象 | 原因 |
| --- | --- |
| `provider "x" unavailable` | 二进制不在 PATH；用 `command` 或 `LOOM_*_BIN` 指定 |
| turn 永远不结束 | 没等到终止帧（如 `result`），或 stdin 被提前关闭 |
| 换模型后上下文丢失 | 重启进程时没带 `--resume` / `resume <id>` |
| 中断后进程残留 | 只杀了子进程，没杀进程组 |
| steer 串到子 agent | 没过滤 `parent_tool_use_id` / `agent_id` |
