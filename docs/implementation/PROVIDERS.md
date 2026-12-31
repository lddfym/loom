# Harness 适配器

> 目标：新增一个 coding CLI 只需要写一个包，不改 `collaboration`、`store`、`web` 的业务逻辑。
> 本文记录接口契约、两个现有适配器的真实协议，以及新增适配器的步骤。

## 1. 契约

Server 的执行边界是 `protocol.Executor`。它获取已注册机器的公开清单，下发并发设置，并通过 `Execute(ctx, task, stream)` 请求一次执行。任务含明确的 Harness 名称、目录、模型、提示、授权工具名和可选恢复标识。返回值为 `*protocol.Result` 和错误。

执行机的本地适配器实现 `harness.Runner`。Runtime 从 `providers.json` 读取本机命令、环境与 MCP 设置。只有明确开放的配置会进入清单。Worker 持有进程池。支持常驻的会话可多次调用 `Turn`，回收时才调用 `Close`。

## 2. 能力声明

`Runner.Capabilities()` 返回 `resource.Capabilities`。机器页面展示适配器能力。Web 可终止一项执行或停止会话内全部工作。插话通过各自的原生控制接口投递。模型变更对尚未下发的工作生效。

| 字段 | Claude Code | Codex App Server |
| --- | --- | --- |
| Persistent | 支持 | 支持 |
| Streaming | 文本片段 | 文本增量与完成条目 |
| SoftInterrupt | 支持 | turn/interrupt |
| Steer | Hook 注入 | turn/steer |
| LiveModelSwitch | set_model | 下一次 turn/start 指定 model |
| NativeResume | --resume | thread/resume |

## 3. Claude Code 适配器（`internal/runtime/harness/claude`）

适配器使用 Claude Code 的 stream-json 协议。使用其他封装命令时，需要同时支持严格 MCP 配置、工具清单和 PreToolUse 回调。见[执行位置与工具授权](#执行位置与工具授权)。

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
| `Close` 宽限 | 5s |

stderr 保留尾部 2KB，进程异常退出时附在错误里。

## 4. Codex 适配器（`internal/runtime/harness/codex`）

一个 Conversation 独占一个 `codex app-server --stdio` 进程及一个 Thread。不同 Conversation 可在同一调度池并行。进程按需启动，闲置时由调度池回收。

1. 通过 `initialize` 和 `initialized` 握手。读取工作目录的 `config/read`，在 `thread/start` 或 `thread/resume` 设置工作目录、sandbox、开发者指令和 MCP 授权。禁用已有 MCP 服务，若与 Loom 授权同名则拒绝启动，可为该配置指定独立 CODEX_HOME。用 `mcpServerStatus/list` 验证清单。没有人工审批入口时，拒绝交互式审批请求。
2. 每轮通过 `turn/start` 发送输入、模型和思考强度。RPC ID 关联应答，Thread ID 加 Turn ID 关联通知。先到的通知暂存到确认本轮 ID 后再处理。文本增量走实时展示，完整消息、工具结果和用量走采集。最终回答由交互策略决定是否发表，已通过工具提交的发言独立保留。
3. `turn/steer` 使用 expectedTurnId，收到匹配的 turnId 才确认已送达。`turn/interrupt` 指定 threadId 和 turnId，等待该轮 `turn/completed`。五秒内无法确认终态就关闭进程。正常软中断保留原生会话。
4. `rpc.go` 负责 stdio 传输和生命周期，`codex.go` 负责会话和轮次控制，`events.go` 解析进度、工具结果和用量，`mcp.go` 负责授权。

原生交互按 Execution 采集。Claude Code 从 stream-json 保留 assistant、工具结果、压缩边界与 result。Codex 保留匹配当前轮次的动作、完成消息、用量和终态。握手、审批通信和逐字增量不进记录库。两者均不扫描原生会话文件。采集范围和权限见[存储说明](../guides/STORAGE.md)。

本机可用真实 Codex CLI 配合回环模拟模型验证执行、插话、软中断和恢复。

```sh
LOOM_TEST_CODEX=1 go test ./internal/runtime/harness/codex -run TestLocalAppServer -count=1
```

## 5. 新增一个适配器

1. **建包** `internal/runtime/harness/<name>/`，实现 `Runner` + `Conversation`。
   不要导入 `collaboration`、`store`、`config`、`web`。
2. **声明能力**：逐项问“真的支持吗？”，不支持就写 false，并在包注释里写降级后果。
3. **翻译事件**：把 CLI 的私有 JSON 收敛成 `OnText` / `OnTool` / `*protocol.Result`；
   允许采集的交互通过本轮 `Observer.Input` 和 `Observer.Output` 交给 Recorder。
4. **托管进程**：用 `procutil` 建独立进程组；stdout 扫描 buffer 至少 32MB；
   stderr 保留尾部；`Close` 可重复调用。
5. **注册**：在 `internal/runtime/worker/run.go` 的 `localAdapter` 中添加构造分支。
6. **配置**：在 `providers.json` 里 `"type"` 指向该名字，可实例化多份（不同 command/env）。
7. **测试**：
   - argv/能力：纯函数单测（参考 `internal/runtime/harness/codex/codex_test.go`）；
   - 协议：用假 CLI 脚本喂固定 JSONL（参考 `internal/runtime/harness/claude/claude_test.go`）；
   - 真实 CLI：`LOOM_REAL_CLI=<bin>` 的 opt-in smoke，默认跳过。

## 6. 常见错误

| 现象 | 原因 |
| --- | --- |
| `provider "x" unavailable` | 二进制不在 PATH；用 `command` 或 `LOOM_*_BIN` 指定 |
| turn 永远不结束 | 没等到终止帧（如 `result`），或 stdin 被提前关闭 |
| 换模型后上下文丢失 | 重启进程时没带 `--resume` / `thread/resume` |
| 中断后进程残留 | 只杀了子进程，没杀进程组 |
| steer 串到子 agent | 没过滤 `parent_tool_use_id` / `agent_id` |

## 执行位置与工具授权

Server 按 Runtime 注册名选择执行机，再从本机开放清单选择 Harness。指定名称不可用时拒绝执行。启动参数见[选择执行机上的 Harness](../../README.md#选择执行机上的-harness)。

每轮由 Server 确定获准工具名，Runtime 通过 `harness.ResolveMCP` 对照本机配置解析。接入新工具时需要同时检查服务端授权和本机开放范围。Claude 通过严格配置和工具回调检查，Codex 在创建或恢复线程时核对有效配置和工具清单。工具授权与自动批准分开，工作目录、进程和网络权限仍需在执行环境中管理。

## 群内主动发言

构建使用 Go 1.25 或更高版本。该功能按成员授权，已有配置保持原有文本协作方式。Server 和 Runtime 需要一起更新。

1. 在 Runtime 的 `providers.json` 中，把下方片段合入需要启用的 Claude 或 Codex 配置。保留原有其他服务，重启 Runtime 更新清单。远程 Server 使用受信任的 HTTPS 地址。明文 HTTP 仅用于回环 IP。
2. Server 启用 `a2a.enabled`，知识目录的 MCP 服务登记 `loom`，给发送成员授权 `loom.send_message`。仅为可信任的执行环境启用自动批准。浏览器免密走查不会授予工具权限。
3. 输入模板列出本群可联系成员的 ID。可用目标由本轮授权确定，不能投给自己。Server 根据执行确定发送者、所在群和权限。每次新操作指定新的 operation_id，网络重试保留原参数。

```json
{
  "mcp": {
    "loom": {
      "url": "http://127.0.0.1:7331/mcp",
      "tools": ["send_message"],
      "auto_approve": true
    }
  }
}
```

例如 `send_message` 的调用参数为 `{"operation_id":"verify-1","to":["b5"],"text":"请复测登录页。"}`。返回的 `published` 表示发言已保存，`waiting` 表示投递待放行。两者都不能证明对方已经完成工作。重复目标只投递一次。同一轮使用相同操作标识修改参数会失败。

`to: []` 仅发表。可填同群成员 ID 和至多一个本轮授权的直接子团队 ID。负责人向父群汇报时单独填写父群 ID。回执的 `deliveries` 列出提交时逐目标决定，包括待消费、真人可取、离线跳过和待批准。重试返回该次操作的原始决定。向父群发言的额度按父群独立计算。

最终文本中的点名不会再次触发投递。返回 `[[silent]]` 可免发最终文本，已发布的文件仍保留。普通最终答复会另发一条消息。

Server 在本次执行首帧附带临时授权。Runtime 通过进程环境提供给 CLI，工具请求使用 Bearer 认证。该执行结束后关闭对应进程，后续仍可按原有条件恢复原生会话。仅在可信工作目录和可信 Runtime 上使用，避免将环境或执行请求转储到日志。

用 `go test -run TestMemberMCP ./internal/server` 验证收发。安装两种 CLI 后可运行 `LOOM_TEST_MCP_CLI=1 go test -count=1 -run TestCLIDiscovery ./internal/server/transport/mcp` 检查原生工具发现。可用 `LOOM_TEST_CLAUDE_BIN` 指定 Claude 可执行文件。该检查使用本地模拟模型端点。
