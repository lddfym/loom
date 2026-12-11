# 架构现状（Current Architecture）

> 本文描述**代码当前的真实结构**，是 RSI 架构审查的输入之一。结构改变时同步更新本文；
> 目标设计（为什么这样分层）见 [`DESIGN.md`](DESIGN.md)。
>
> 维护规则：只写能由代码/命令验证的事实；每个包必须能追溯到 `REQUIREMENTS.md`
> 的 FR/NFR；无法追溯的包应删除或说明理由。

## 1. 依赖方向

```mermaid
flowchart LR
  MAIN["main"] --> CLI["cli"]
  CLI --> ENG["engine"]
  CLI --> RSI["rsi"]
  CLI --> CFG["config"]
  CLI --> REG["provider"]
  CLI --> CL["provider/claude"]
  CLI --> CX["provider/codex"]
  CLI --> ST["store"]
  CLI --> WF["workflow"]
  RSI --> ENG
  ENG --> CFG
  ENG --> ST
  ENG --> WF
  ENG --> REG
  CL --> REG
  CL --> PU["procutil"]
  CX --> REG
  CX --> PU
  ST --> DOM["domain"]
  WF --> DOM
  CFG --> DOM
  REG --> DOM
  ENG --> DOM
```

硬性规则（`docs/rsi/CONSTITUTION.md` §3）：

1. `domain` 不导入本项目任何其他包。
2. `provider` 及其适配器不导入 `engine`、`store`、`config`、`cli`。
3. `engine` 不导入具体适配器（`provider/claude`、`provider/codex`），只依赖
   `provider.Provider` 接口；具体适配器只在 `cli/cli.go` 的注册点出现。
4. `rsi` 通过 `engine` 驱动会话，不直接操作 provider 进程。
5. 只有 `cli` 直接面对 `os.Stdin/Stdout` 与信号；其余包以参数接收 `io.Writer`/回调。

## 2. 包地图

| 包 | 行数（约） | 职责 | 关键入口 |
| --- | --- | --- | --- |
| `internal/domain` | 144 | 纯数据类型：Session/Thread/Message/TurnEvent/AgentSpec/ProviderSpec | `types.go` |
| `internal/config` | 476 | 路径、默认值、三个 JSON 配置、env 覆盖、agent→provider/model 解析 | `Load`, `Binding`, `EnsureDefaults` |
| `internal/store` | 437 | 会话目录、`meta.json` 原子写、`messages.jsonl`/`events.jsonl` 追加、seq 分配 | `CreateSession`, `AppendMessage`, `MessagesAfter` |
| `internal/procutil` | 191 | 子进程组、整组信号、平台差异 | `Start`, `TerminateGroup` |
| `internal/provider` | 188 | `Provider`/`Conversation` 接口、能力矩阵、注册表、错误类型 | `provider.go` |
| `internal/provider/claude` | 799 | stream-json 双向协议、hook 注入、set_model、软中断、resume | `New`, `Conversation.Turn` |
| `internal/provider/codex` | 437 | `codex exec --json` 每轮进程 + `resume` | `New`, `Conversation.Turn` |
| `internal/engine` | 1336 | 会话生命周期、turn 串行化、上下文交接、切换、A2A、steer | `Ask`, `runTurn`, `ensureConversation` |
| `internal/workflow` | 333 | frontmatter 解析、三级优先级、系统提示拼装、`init` 脚手架 | `Registry.Get`, `BuildSystemPrompt`, `Scaffold` |
| `internal/rsi` | 581 | review/evolve/distill 的提示、git 护栏、提案与演进记录 | `Runner.Review/Evolve/Distill` |
| `internal/cli` | 2116 | 子命令、REPL、渲染、信号、`--json` 输出 | `Main`, `cmdChat`, `cmdAsk` |
| `workflows/` | 225 | 内置工作流 Markdown（`go:embed`），同时是文档 | `embed.FS` |
| `main.go` | 8 | 调用 `cli.Main` | — |

`internal/engine` 的内部划分：

| 文件 | 关注点 |
| --- | --- |
| `engine.go` | 进程表与 mutex、指纹、Cancel/Close、状态查询、provider 信息 |
| `session.go` | 创建/删除/改名/切换 model、provider、workflow、default agent、事件写入 |
| `turn.go` | 一轮的完整生命周期、handoff 计算、线程保存、系统提示 |
| `a2a.go` | `@@agent:` / `[[delegate:agent]]` 解析与深度限制参数 |
| `prompt.go` | workflow + workspace 的提示拼装 |

## 3. 不变量（改代码前先读）

1. **transcript 是唯一事实源。** `messages.jsonl` 追加写；`Thread.NativeID` 只是缓存。
   任何“只存在于 CLI 进程内”的状态都必须在崩溃后可由 transcript 重建。
2. **一个 session 同时最多一个 turn。** `Engine.active[sessionID]` 是互斥标记，
   并发 `Ask` 直接返回 `ErrBusy`；REPL 在 busy 时只接收 steer，不并发发起新 turn。
3. **seq 单调且连续。** 只有 `store.AppendMessage` 分配 seq，写入前对 session 加锁。
4. **原生线程按 `(agent, provider)` 隔离。** `ThreadKey(agent, provider)` 是唯一键；
   模型不是键的一部分，模型切换不应产生新线程。
5. **能力缺失必须降级，不得假装支持。** 适配器在 `Capabilities` 中声明；engine 按声明
   选择 `SetModel` / 重开 / 排队 follow-up / 杀进程组。
6. **失败不推进 `LastSeq`。** 交接失败时下一轮重发 delta（at-least-once，宁可重复不可丢）。
7. **RSI 不自动合并。** `rsi` 只创建分支、写提案、追加记录；commit/merge 永远由人做。

## 4. Turn 生命周期

入口：`Engine.Ask` (`internal/engine/turn.go:76`)。

```mermaid
sequenceDiagram
  participant CLI as CLI/REPL
  participant E as Engine
  participant S as Store
  participant P as Provider Conversation
  CLI->>E: Ask(session, agent, prompt, opts)
  E->>E: 解析 binding、workflow、permission、system prompt
  E->>S: AppendMessage(kind=prompt 或 delegate)
  E->>E: ensureConversation()
  alt 指纹相同且模型相同
    E->>P: 复用 live conversation
  else 仅模型不同且支持 LiveModelSwitch
    E->>P: SetModel()
  else 指纹变化
    E->>P: Close 旧进程
    E->>P: Open(resume=NativeID, 新 system prompt)
  end
  E->>E: buildHandoff(): delta 或 handoff
  E->>P: Turn(prompt=handoff+prompt, OnText, OnTool, Supplement)
  P-->>CLI: 流式文本 / 工具事件
  E->>S: AppendMessage(reply/interrupted) + AppendEvent(turn.end)
  E->>S: Thread.LastSeq = session.LastSeq（仅成功）
  E->>E: parseDelegations() → 递归 runTurn(depth+1)
```

要点：

- **指纹** = `sha256(provider, systemPrompt, cwd, permissionMode)[:16]`（`engine.go:86`）。
  刻意**不含 model**：模型通过 `SetModel` 或单独比较处理，避免换模型时重启进程。
- **handoff vs delta**（`turn.go:504`）：
  - `Thread.NativeID == ""` → 取最近约 8k 字符 transcript，标记 `handoff`，`Handoffs++`；
  - 否则取 `MessagesAfter(LastSeq)` 作为 delta，只补该原生线程没见过的消息。
- **中断**：ctx cancel → `Conversation.Interrupt()`；适配器 5s 内未结束则杀进程组；
  已产出文本以 `kind=interrupted` 落盘，`LastSeq` 不推进到本轮（下一轮会补上）。
- **steer**：`Supplement` channel 由 CLI 在 busy 时写入。支持 `Capabilities.Steer` 的
  适配器在 turn 中注入（Claude 用 hook）；否则 engine 在本轮结束后消费队列，
  自动发起最多 `max_followups` 次 follow-up turn（事件 `turn.followup`）。
- **A2A**：reply 落盘后解析 `@@name: msg` / `[[delegate:name]] msg`；目标必须存在且不等于
  自己；先写 `kind=delegate` 的 user 消息，再以 `depth+1` 递归；超过 `max_depth` 或
  单次用户 turn 的 `max_turns` 时写 `a2a.limit` 事件并停止。

## 5. 上下文切换

### 5.1 模型

`SwitchModel`（`session.go:136`）：更新 `session.Agents[agent].Model`；若存在 live
conversation 且 provider 声明 `LiveModelSwitch`，调用 `SetModel` 并更新
`liveConv.model`；失败则回滚 session 状态。下一轮 `ensureConversation` 只比较模型，
指纹不变，因此不会重启。

### 5.2 Provider

`SwitchProvider`（`session.go:187`）：只改 `session.Agents[agent]`，**不关闭旧进程**，
旧线程保留在 `Threads[agent|oldProvider]` 供切回。下一次 `Ask` 时：

- 目标 provider 的 thread 已有 `NativeID` → 原生 resume + delta；
- 没有 → `Open` 新进程 + 全量 handoff。

两个方向都成立：A→B 是 handoff，B→A 时 A 的原生线程还在，只补 B 期间新增的消息。

### 5.3 系统提示 / 工作流

`fingerprint` 包含 system prompt（由 agent persona + workflow + workspace protocol 组成），
所以切换 workflow 会关闭并以 `NativeID` 重开（Claude），Codex 则在下一轮使用新前缀。
`SetWorkflow` 先验证工作流存在再落盘，失败不改会话。

## 6. 持久化

```
<loom home>/
  config.json  providers.json  agents.json
  sessions/<id>/
    meta.json        Session：threads、agents 绑定、last_seq
    messages.jsonl   Message，一行一条，O_APPEND + fsync
    events.jsonl     TurnEvent，审计与调试
  workspaces/<id>/   新会话默认 cwd（沙箱）
  workflows/         全局工作流
```

- `meta.json` 写临时文件 + rename；`messages.jsonl`/`events.jsonl` 只追加，不改写。
- 删除会话：先关闭该会话所有 live 进程 → 删 `sessions/<id>` → 若 cwd 在
  `workspaces/<id>` 下则一并删除（`DeleteSession`, `session.go:119`）。
- 会话 id 由 `store.NewUUID()` 生成；`resolveSessionArg` 支持 `last` 与唯一前缀。

## 7. 错误与恢复

| 场景 | 行为 |
| --- | --- |
| CLI 不存在/不可执行 | `provider "<p>" unavailable: exec: ...`，`loom providers` 可见 |
| CLI 进程崩溃 | `Turn` 返回含 stderr 尾部的错误；`NativeID` 保留，下一轮重启 + resume |
| 协议行超长 | reader buffer 32MB；扫描失败杀进程组并报错 |
| 用户 Ctrl-C | 软中断 → 5s → SIGTERM 组 → 2s → SIGKILL 组 |
| 交接/落盘失败 | 不推进 `LastSeq`；错误上报，下一轮重发 |
| 应用重启 | 仅凭 `meta.json` 的 `Threads` 恢复；首个 turn 前不启动任何进程 |

## 8. 测试地图

| 层 | 文件 | 覆盖 |
| --- | --- | --- |
| store | `store/store_test.go` | 生命周期、seq 单调、事件校验 |
| workflow | `workflow/workflow_test.go` | frontmatter、优先级、脚手架幂等、提示拼装 |
| engine | `engine/engine_test.go` | 持久化/复用线程、热切换模型、双向 provider 切换、A2A、深度限制、steer 降级、删除 |
| a2a | `engine/a2a_test.go` | 语法、去重、fence 忽略、非法地址 |
| claude 协议 | `provider/claude/claude_test.go` | init/set_model/assistant/result、Stop hook steer |
| claude 真实 CLI | `provider/claude/smoke_test.go` | opt-in：`LOOM_REAL_CLI` |
| codex | `provider/codex/codex_test.go` | argv 顺序、dash prompt、能力声明 |

## 9. 改哪里

| 想做的事 | 落点 |
| --- | --- |
| 接入新 CLI | 新增 `internal/provider/<name>`，实现两个接口，在 `cli/cli.go` 注册 |
| 改 turn 语义 | `internal/engine/turn.go`，同步更新 `engine_test.go` |
| 改上下文交接 | `buildHandoff` / `ensureConversation`，先加失败测试 |
| 新增内置工作流 | `workflows/*.md`，无需改代码 |
| 新增子命令 | `internal/cli/<name>.go` + `cli.go` switch + `usage()` |
| 改 RSI 流程 | `internal/rsi/rsi.go` 的提示 + `docs/rsi/CONSTITUTION.md` |
