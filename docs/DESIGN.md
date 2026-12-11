# Loom — 设计说明

> 配套文档：`REQUIREMENTS.md`（要什么）、`docs/ARCHITECTURE.md`（当前代码结构，RSI 的输入）、`docs/PROVIDERS.md`（接入新 CLI）、`docs/WORKFLOWS.md`、`docs/RSI.md`。
> 设计原则：**单进程、单用户、本地文件、标准库优先**；任何 CLI 能力缺失都必须可降级。

## 1. 总体架构

```mermaid
flowchart TB
  subgraph UI["终端界面"]
    REPL["chat REPL<br/>流式输出 / 打断 / 插入 / 斜杠命令"]
    CMD["ask / sessions / history / rm / rsi ..."]
  end

  subgraph CORE["内核"]
    ENG["engine<br/>turn 生命周期 / 多 agent / A2A / 上下文交接"]
    WF["workflow<br/>Markdown 加载 / 系统提示拼装"]
    RSI["rsi<br/>review / evolve / distill"]
  end

  subgraph INFRA["基础设施"]
    ST["store<br/>JSON / JSONL 追加写"]
    REG["provider registry<br/>按能力路由"]
    PROC["procutil<br/>进程组 / 行协议"]
  end

  subgraph ADAPTERS["Provider 适配器"]
    CL["claude<br/>常驻 stream-json"]
    CX["codex<br/>每轮 exec --json + resume"]
    FK["fake<br/>测试"]
  end

  REPL --> ENG
  CMD --> ENG
  RSI --> ENG
  ENG --> WF
  ENG --> ST
  ENG --> REG
  REG --> CL
  REG --> CX
  REG --> FK
  CL --> PROC
  CX --> PROC
```

**依赖方向**：`cli → engine → (store, workflow, provider) → procutil`；`domain` 被所有层引用但不依赖任何层；`provider/claude`、`provider/codex` 只依赖 `provider`（接口）与 `procutil`，不依赖 `engine/store`。

## 2. 模块划分

| 模块 | 职责 | 不做什么 |
| --- | --- | --- |
| `internal/domain` | 纯数据类型：Session、Message、Thread、TurnEvent、Agent、ProviderInfo | 不做 IO、不读配置 |
| `internal/config` | 路径解析、默认配置、`config.json`/`providers.json`/`agents.json`、env 覆盖 | 不创建 session |
| `internal/store` | 会话/消息/事件/线程的本地持久化；seq 分配；删除 | 不调用 CLI |
| `internal/procutil` | 子进程组、整组信号、stdin 帧写入、stderr 缓冲 | 不懂协议 |
| `internal/provider` | `Provider`/`Conversation` 接口、能力矩阵、注册表、错误类型 | 不持久化会话 |
| `internal/provider/claude` | Claude Code stream-json 适配：常驻进程、软中断、set_model、hook 注入 | 不做 agent 路由 |
| `internal/provider/codex` | `codex exec --json` 适配：每轮进程、resume、模型参数 | 同上 |
| `internal/engine` | 会话生命周期、turn 串行化、模型/Provider 切换、上下文交接、A2A、steer 降级 | 不解析 CLI 私有协议 |
| `internal/workflow` | Markdown frontmatter 解析、内置/全局/项目优先级、系统提示拼装、脚手架 | 不执行工作流 |
| `internal/rsi` | 架构 RSI 与工作流 RSI 的提示构造、git 护栏、提案/演进记录 | 不自动合并 |
| `internal/cli` | 子命令解析、REPL、流式渲染、信号处理 | 不写业务状态 |
| `workflows/` | 内置工作流 Markdown（`go:embed`），同时是人类可读文档 | — |

## 3. 核心接口

### 3.1 Provider

```go
type Capabilities struct {
    Streaming       bool // token/块级流式文本
    SoftInterrupt   bool // 中断 turn 但保留进程与原生上下文
    Steer           bool // turn 运行中注入新消息
    LiveModelSwitch bool // 不重启进程切换模型
    NativeResume    bool // 可用原生 session id 续接
}

type Provider interface {
    Name() string
    Capabilities() Capabilities
    Models() []string
    Open(ctx context.Context, opts OpenOptions) (Conversation, error)
}

type OpenOptions struct {
    Model, ResumeID, Cwd, SystemPrompt, PermissionMode string
    Env []string
}

type Conversation interface {
    Turn(ctx context.Context, req TurnRequest) (*TurnResult, error)
    Interrupt() error          // 软中断；不支持时由 engine 走 ctx cancel
    SetModel(ctx context.Context, model string) error
    NativeID() string
    Model() string
    Close() error
}
```

`TurnRequest` 携带 `Prompt`、`OnText`、`OnTool`、`OnEvent`、`Supplement <-chan string`、`OnSupplementDelivered`。`Turn` 必须阻塞到本轮结束或 ctx 取消。

**能力降级矩阵**：

| 需求 | Claude | Codex（v1 适配） | 降级策略 |
| --- | --- | --- | --- |
| 流式文本 | 是（`--include-partial-messages` 可选） | 事件级（item 完成） | 无则整段输出 |
| 软中断 | 是（`control_request/interrupt`） | 否 | 杀进程组，原生 thread 可 resume |
| 中途插入 | 是（hook additionalContext / Stop block） | 否 | engine 排队，本轮结束后自动补一轮 |
| 运行中换模型 | 是（`set_model`） | 否 | 关闭 + `resume` + 新 model 重开 |
| 原生 resume | 是（`--resume`） | 是（`exec resume <id>`） | 无则 transcript 重放 |
| CLI 间切换 | 原生线程 + transcript delta | 同左 | 无原生线程时全量 handoff |

### 3.2 会话与线程

**关键不变量：会话 transcript 是唯一事实源，CLI 原生线程只是它的视图。**

```go
type Session struct {
    ID, Title, Cwd, DefaultAgent, Workflow string
    LastSeq   int64
    Threads   map[string]Thread // key = agent + "|" + provider
    Agents    map[string]AgentState // agent -> 当前 provider/model
    CreatedAt, UpdatedAt time.Time
}

type Thread struct {
    Agent, Provider, NativeID, Model string
    LastSeq   int64 // 该原生线程已经见过的最大 transcript seq
    UpdatedAt time.Time
}

type Message struct {
    Seq int64
    Role, Agent, Provider, Model string
    Kind string // prompt | reply | steer | delegate | handoff | event
    Text string
    From string // A2A 发起者
    Depth int   // A2A 深度
}
```

每个 `(session, agent, provider)` 对应一个 `Thread`。`Thread.LastSeq` 是上下文交接的核心：

1. turn 开始前，取 `messages(seq > thread.LastSeq)` 作为 **delta**。
2. 若 `NativeID == ""`（该 provider 从未服务过此 agent），取最近 N 字的完整 transcript 作为 **handoff**。
3. 把 delta/handoff 作为前缀消息随本轮 prompt 发送。
4. turn 成功后，`LastSeq = session.LastSeq`（包含本轮 user + assistant）。

因此：Claude → Codex → Claude 的切换中，每个引擎只补发自己没见过的消息，不重复灌入已有上下文。

### 3.3 模型 / Provider 切换

`/model m`：
1. 更新 `session.Agents[agent].Model = m`。
2. 若 live conversation 的 model 不同：
   - 能力支持 → `SetModel`；
   - 否则 → `Close` + 以 `ResumeID` + 新 model 重开（下一轮生效）。
3. 失败则回滚会话状态并报告，不关闭旧进程。

`/provider p`：
1. 更新 `session.Agents[agent].Provider = p`。
2. 不立即关闭旧进程（保留 native 线程供切回）。
3. 下一轮按新 provider 的 thread 决定 handoff / resume。
4. 旧进程在会话关闭或超过 `idle_timeout` 时回收（v1：会话结束/删除/应用退出时回收）。

### 3.4 系统提示拼装

每个 `(agent, provider, workflow, model)` 的 open 配置有指纹。内容：

```
[Loom base]
You are "<agent>" in a shared Loom session. Other agents may also speak.
The shared transcript is the source of truth. ...
[Delegation]  (仅多 agent 时)
To hand work to another agent, emit exactly one line:
  @@<agent>: <message>
[Native resume] (仅新线程)
This is the first turn of a new native thread; a handoff summary follows if needed.
[Workflow: <name> vX]
<workflow body>
[Workspace protocol]
- append-only journal at .loom/journal.jsonl
- decisions.md, notes/, tasks/, handoffs/
```

指纹变化（workflow 切换、system prompt 文件变更）→ 关闭并以 `NativeID` 重开（Claude），或更新 Codex 的下一轮前缀。

## 4. Turn 生命周期

```mermaid
sequenceDiagram
  participant U as 用户
  participant E as Engine
  participant S as Store
  participant P as Provider
  U->>E: Ask(session, agent, prompt)
  E->>E: 获取 session 级 turn 锁（串行）
  E->>S: AppendMessage(user, kind=prompt)
  E->>E: ensureConversation() / 计算 handoff
  E->>P: Turn(prompt=handoff+prompt, OnText=流式)
  P-->>E: text chunks / tool events
  E-->>U: 实时输出
  U->>E: /cancel 或 Ctrl-C → ctx cancel
  E->>P: Interrupt()（软）/ ctx cancel
  P-->>E: result 或 ctx.Err()
  E->>S: AppendMessage(assistant) + AppendEvent
  E->>S: Thread.LastSeq = session.LastSeq
  E->>E: 解析 [[delegate]]，按深度投递
  E-->>U: 本轮结果 + 元数据
```

- **串行化**：同一会话同一时刻只允许一个 turn（含 A2A 递归）。REPL 在 busy 时输入走 steer，不并发开新 turn。
- **中断**：ctx cancel → provider interrupt；若 CLI 5s 内不响应 → 杀进程组；已产出的部分文本以 `kind=interrupted` 落盘。
- **插入**：支持 Steer 的 provider 直接注入；否则 engine 在 turn 结束后消费队列，自动发起后续 turn（最多 `max_followups` 轮）。
- **A2A**：turn 完成后解析 delegation；每次投递先写 `kind=delegate` 的 user 消息，再运行目标 agent；深度/次数上限写事件并终止。

### 4.1 A2A 协议

用户侧：`@reviewer 请审阅`（路由，不产生 delegate 消息）。
Agent 侧（输出中）：

```
@@reviewer: 请检查 internal/engine 的锁粒度
```

或 `[[delegate:reviewer]] 请检查...`。解析规则：

- 行首 `@@name:` 或任意位置 `[[delegate:name]]`，消息为**该行剩余部分**（一行一条）。
- 目标必须是已配置 agent 且不等于自己；未知目标写事件，不报错。
- 每条 delegation 生成一个目标 agent 的 turn，`Depth+1`、`From=发送者`。
- 深度 ≥ `a2a.max_depth`（默认 3）或单用户 turn 的 delegation 总数 ≥ `a2a.max_turns`（默认 8）→ 停止投递并记录原因。
- 回复写入共享 transcript；发起者不会自动被再次唤醒（避免回环），除非目标显式 `@@` 回去。v1 默认单跳。

## 5. 本地数据布局

```
<LOOM_HOME>/                       默认 ./.loom（可用 LOOM_HOME 覆盖）
  config.json                      默认 provider / agent / 超时 / A2A 上限
  providers.json                   provider 注册与模型列表
  agents.json                      多 agent 定义
  sessions/<id>/
    meta.json                      Session（含 Threads / Agents / LastSeq）
    messages.jsonl                 追加式 transcript（含 seq）
    events.jsonl                   追加式 turn 事件（provider/model/耗时/token/错误/切换）
  workspaces/<id>/                 默认工作目录（沙箱）
```

`loom init` 在项目目录创建：

```
WORKSPACE.md
.loom/journal.jsonl                追加式，只 append
.loom/workflows/                   项目级工作流
notes/ decisions.md tasks/ handoffs/
```

所有 JSON 写入使用临时文件 + rename；JSONL 使用 `O_APPEND` + fsync。删除会话 = 关闭 live 进程 → 删除 `sessions/<id>` → 若 workspace 位于 `workspaces/` 下则一并删除。

## 6. 工作流

- 文件格式：frontmatter（`name/description/when_to_use/version`）+ 正文。
- 加载优先级：`<cwd>/.loom/workflows` > `<LOOM_HOME>/workflows` > 内置（`workflows/*.md`，`go:embed`）。
- 工作流只影响系统提示，不进入代码分支；新增工作流无需编译。
- 每轮把 `workflow name + sha256` 写入 `events.jsonl`，保证可追溯。
- 内置：
  - `default`：普通协作，短 journal。
  - `task-rsi`：任务执行 + 自我总结；append-only journal、检查点、完成定义。
  - `architecture-rsi`：Loom 自身架构审查/重构流程。
  - `review`：只读审查，输出问题清单与验证证据。

## 7. RSI

两条回路共用 `internal/rsi`，但输入/护栏不同：

### 7.1 架构 RSI

```
输入：CONSTITUTION.md（不可变原则）、ARCHITECTURE.md、README、git ls-files、最近 EVOLUTION 记录、测试结果
步骤：review（只读）→ proposal.md → 人工确认 → evolve（独立分支）→ 实现 → go test → 记录 → 人工合并
护栏：工作区干净；禁止在主分支实现；提案与实施分离；测试失败不得宣称成功；分支可丢弃
```

`rsi review` 用 `plan` 权限模式（只读）；`rsi evolve` 用独立 git 分支 + `bypassPermissions`，结束后由 Loom 自己运行 `go test ./...` 并把结果追加到 `docs/rsi/EVOLUTION.md`。

### 7.2 任务工作流 RSI

```
输入：某会话的 transcript + .loom/journal.jsonl + 现有工作流
输出：.loom/workflows/proposed-<name>.md（草案，不自动启用）
步骤：观察重复动作 → 提炼检查点/目录约定 → 写草案 → 人工 review → /workflow use
```

RSI 的“第一性原理”约束写在 `docs/rsi/CONSTITUTION.md`：需求优先于兼容、模块边界优先于复用、可读性优先于抽象、删除优先于新增。

## 8. CLI 表面

```
loom [chat] [-s <session>] [-a <agent>] [-p <provider>] [-m <model>] [-w <workflow>] [--cwd <dir>]
loom ask [flags] "<prompt>"
loom sessions [--json]            历史会话
loom history <id> [--limit N]     查看历史
loom show <id>                    会话详情/线程映射
loom rm <id> [--force]            删除历史
loom rename <id> "<title>"
loom agents | providers | models [-p name]
loom workflows [--cwd dir]
loom init [dir]
loom status <id>
loom rsi review|evolve|distill <session>|status
loom version | help
```

REPL 斜杠命令：`/help /new /sessions /resume /delete /history /agent /agents /model /provider /workflow /status /cancel /steer /title /export /quit`。busy 时：`/cancel`、`/steer`、`/status`，其余文本视为插入问题。

## 9. 错误处理与恢复

- CLI 启动失败：返回 `provider "<p>" unavailable: exec: ...`，提示 `loom providers`。
- 进程崩溃：`Conversation.Turn` 返回含 stderr 尾部的错误；线程 `NativeID` 保留，下一轮自动重启 + resume。
- 协议行过大：reader buffer 32MB；扫描错误时杀掉进程组并报告。
- 应用重启：session meta 中的 `Threads` 足以恢复；首次 turn 前不需要启动进程。
- 中断超时：软中断 5s 无响应 → SIGTERM 组 → 2s → SIGKILL 组。
- 上下文交接失败：不更新 `LastSeq`，下一轮重发 delta（at-least-once，可能重复但不会丢）。

## 10. 测试策略

| 层 | 方式 |
| --- | --- |
| `store` | 临时目录单测：seq 单调、追加、删除、线程更新、原子写 |
| `workflow` | frontmatter 解析、优先级、内置加载、系统提示 |
| `engine` | fake provider：turn、模型切换、provider 切换 handoff、A2A 深度、steer 排队、删除 |
| `provider/claude` | 假 CLI 脚本（JSONL）验证：init/resume、assistant 文本、set_model、interrupt、进程组清理 |
| `provider/codex` | 固定 JSONL fixture 解析；假 codex 脚本验证 argv（exec vs resume） |
| 真实 CLI | 1 条 `loom ask` smoke（极短 prompt），人工执行，不进 CI |

## 11. 风险与取舍

| 风险 | 取舍 |
| --- | --- |
| 不同 CLI 的上下文无法真正共享 | 明确“原生优先 + transcript delta 补齐”，并在 `/status` 标注 handoff 次数 |
| Codex 无软中断/注入 | 能力降级为杀进程 + 下一轮补发；UI 明确提示 |
| 多 agent 共享 cwd 可能互相踩文件 | 工作流要求“谁改什么”写清；v1 不做 per-agent worktree（避免复杂化），可在 RSI 中演进 |
| 长 transcript 导致 handoff 过大 | 预算截断（默认 8k runes）+ 工作流要求 journal/handoff 摘要 |
| 自动 RSI 改坏自己 | 提案/实施分离、分支隔离、测试门禁、人工合并 |
| 终端 busy 时输入与流式输出混杂 | v1 接受；提供 `/steer` 作为确定性入口，后续可引入 raw-mode 输入行 |

## 12. 与 mini-multica 的关系

复用了其经过验证的核心：常驻 stream-json 进程、软中断、进程组托管、hook 注入、每 (session, agent) 独立 native 线程、共享 transcript。Loom 在此之上增加：

1. Provider 抽象与能力矩阵（不再绑定 ducc）。
2. 每 (agent, provider) 线程 + `LastSeq` 上下文交接（支持跨 CLI 切换）。
3. 模型/工作流热切换与会话级状态机。
4. A2A delegation。
5. Markdown 工作流注册表与脚手架。
6. RSI 两条回路。
7. 子命令 + 更完整的会话管理（删除/选择/状态）。
