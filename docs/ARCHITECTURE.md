# 架构现状（Current Architecture）

> 本文说明当前代码结构。调整模块边界时同步更新，迭代遵循[框架迭代原则](../requirements/PRINCIPLES.md)。
> 产品与技术需求见[需求文档](../requirements/README.md)，设计取舍见[设计说明](DESIGN.md)。

`AgentSpec` 提供初始成员，`Session.Agents` 保存会话实例。全局资源由 `Catalog` 管理。全局助手由会话成员按名称引用，交付信息保存在可选的 `Session.Task` 中。知识管理系统与实时协作系统的目标划分见[系统边界](DESIGN.md#系统边界)，对象关系见[概念与关系](CONCEPTS.md)。

## 1. 依赖方向

下图表示 Go 包的主要依赖。两端通过 `runtime` 的任务协议通信。

```mermaid
flowchart LR
  S[loom-server] --> A[server]
  A --> W[web]
  A --> D[store]
  A --> C[collaboration]
  A --> K[knowledge]
  W --> C
  D --> C
  D --> K
  C --> K
  C --> CFG[config]
  C --> P[runtime]
  A --> G[runtime/registry]
  G --> P
  R[loom-runtime] --> E[runtime/worker]
  E --> P
  E --> CFG
  E --> L[harness/claude 和 harness/codex]
  E --> H[harness]
  L --> H
  L --> U[procutil]
  H --> P
```

- `knowledge` 只依赖标准库。它维护可复用的定义与引用，不读取会话状态，不发起模型请求。
- `collaboration` 定义 `WorkflowSource` 和 `Repository` 两个接口。工作流来源和存储实现由 Server 注入。协作调度、取消和恢复均可在没有 HTTP 服务的情况下运行。
- `store` 实现协作模块要求的持久化操作。它使用协作模块定义的消息和会话结构，协作模块无需了解 JSONL 或本地文件格式。
- `runtime/worker` 选择并启动具体 Harness。Server 和执行机共用协议，Server 没有具体 CLI 适配器依赖。即使同机部署，执行机也必须显式选择开放范围。

## 2. 包地图

| 包 | 负责的决策 | 主要入口 |
| --- | --- | --- |
| `internal/server` | 解析启动参数、组装组件、监听端口、恢复调度和关闭资源 | `Run` |
| `internal/knowledge` | 知识索引、技能、MCP 公开引用、模型目录与工作流定义 | `Index.Search`、`Resources.Check`、`Workflows.Get` |
| `internal/collaboration` | 助手、会话、交付、唤醒、委派和上下文 | `Scheduler`、`Engine.Ask` |
| `internal/runtime` | 能力清单、任务和增量更新的通信格式 | `Machine`、`Task`、`Update` |
| `internal/runtime/registry` | 认证、上线状态、任务领取、超时和取消 | `Endpoint.Execute`、`Endpoint.ServeHTTP` |
| `internal/runtime/worker` | 限定开放范围和工作目录、执行任务 | `LoadHarnesses`、`Client.Run` |
| `internal/harness` | 执行接口、工具配置和本机 MCP 授权检查 | `Runner`、`ResolveMCP` |
| `internal/harness/claude`、`internal/harness/codex` | CLI 启动参数、协议解析、原生会话恢复 | `New`、`Turn` |
| `internal/web` | 登录、HTTP 请求、响应和内嵌页面 | `NewHandler`、`static/` |
| `internal/store` | 文件持久化、序号分配和并发更新 | `CreateSession`、`AppendMessage`、`SaveThread` |
| `internal/config` | 服务端默认值和共用的数据目录定位 | `LoadServer`、`PathsFor` |
| `internal/procutil` | 子进程组和信号处理 | `SetProcessGroup`、`Terminate` |

### 知识管理

| 文件 | 关注点 |
| --- | --- |
| `index.go` | 索引、关联、可见性和检索排序 |
| `resource.go` | 资源集合及跨资源引用校验 |
| `skill.go` | 技能命名、内容校验和按选择顺序加载 |
| `mcp.go` | 服务名与公开工具引用，启动命令和凭据留在执行机 |
| `rules.go` | 按主题核对条件与当前值，生成可追溯的依据 |
| `workflow.go`、`registry.go`、`builtin/` | Markdown 解析、工作流优先级与内置模板 |

### 实时协作

| 文件 | 关注点 |
| --- | --- |
| `agent.go`、`capabilities.go` | 全局助手、会话成员、授权链和本轮可见资源 |
| `session.go`、`tasks.go` | 会话生命周期、任务状态与子任务交付 |
| `review.go` | 已交付任务的经验、技能和全局工作流发布 |
| `selection.go` | 按需授权、校验可用能力与共享预算 |
| `scheduler.go` | 异步请求、进度快照、取消、负责人唤醒与重启恢复 |
| `dispatch.go` | 同一批次的收件人队列、并发和委派预算 |
| `message.go`、`event.go` | 消息、点名语法与审计事件 |
| `context.go`、`prompt.go` | 原生线程游标、消息交接和工作流提示拼装 |
| `engine.go`、`turn.go` | 组件接口、运行状态、单轮执行与结果写回 |
| `repository.go`、`workspace.go` | 持久化接口、会话创建参数与工作区初始化 |

## 3. 状态归属

- 知识库保存可复用的定义。会话成员引用全局助手，只保存本地选择。页面和执行计划都从 `resolveDefaults` 取得助手的执行机和模型。
- 一次会话最多运行一个批次。批次内按收件人排队，不同收件人可并行。调度器处理等待、唤醒和交付。只有实际执行的轮次需要机器和 Harness 名额。
- Server 持久化共享消息和各助手的线程进度。Runtime 负责本机启动配置、工具授权和子进程。两端共享 `runtime` 协议，Server 无需加载 Harness 包。

## 4. 一轮执行

```mermaid
sequenceDiagram
  participant S as Scheduler
  participant E as Engine
  participant D as Store
  participant R as Registry
  participant W as Worker
  participant H as Harness
  S->>E: Ask，分派给收件人
  E->>D: 读取会话和资源
  E->>E: plan 校验授权、解析机器、拼装本轮输入
  E->>D: 追加输入，记录 turn.start
  E->>R: Execute(task, stream)
  R->>R: 核对开放清单并取得执行名额
  W->>R: 主动领取
  R-->>W: 返回任务
  W->>H: 校验本机配置，Open / Turn
  H-->>W: 文本、工具事件和结果
  W-->>R: 增量事件
  W->>H: Close
  W-->>R: 最终结果
  R-->>E: 返回结果，释放名额
  E->>D: 保存回复和线程，记录 turn.end
```

`Session.LastSeq` 是消息记录的末尾。`Thread.LastSeq` 只表示该线程已处理的连续进度。并行执行时，另一名助手可能先写入回复。当前线程不能越过尚未看到的消息。各轮通过 `UpdateSession` 在最新版本上合并修改。

## 5. 续接与切换

| 场景 | 下一轮使用的上下文 |
| --- | --- |
| 同一会话、助手、机器 | 使用已保存的原生 ID，并补充线程尚未看到的其他成员消息 |
| 切换模型或工作流 | 重新构造本轮参数和指令，允许续接原线程 |
| 切换机器 | 查找该机器上的独立线程。没有原生 ID 时从共享记录构造交接内容 |
| 变更 Harness、执行目录、业务或适用条件 | 放弃不匹配的原生上下文，从共享记录接续 |
| 上轮临时选用能力，或已引用资料不再可见 | 放弃原生上下文，重新检查授权和资料可见范围 |

`Engine.plan` 根据同一份机器清单确定 Harness 与目录。排队时若该 Harness 已撤下，调度端拒绝任务。执行机按本地开放列表和工作根目录再次校验。共享记录中的可见消息会参与交接，私有资料按当前可见范围重新选择。

## 6. 持久化

```
<loom home>/
  config.json  providers.json  agents.json  catalog.json
  sessions/<id>/
    meta.json        Session：threads、agents 绑定、last_seq
    messages.jsonl   Message，一行一条，O_APPEND + fsync
    events.jsonl     TurnEvent，审计与调试
  workspaces/<id>/   新会话默认 cwd（沙箱）
  workflows/         全局工作流
```

- `meta.json` 写临时文件 + rename；`messages.jsonl`/`events.jsonl` 只追加，不改写。
- 运行中的会话须先停止。删除空闲会话时，仅在目录恰好等于该会话的默认工作区时一并清理工作区。
- 会话 id 由 `collaboration.NewUUID()` 生成。

## 7. 错误与恢复

| 场景 | 行为 |
| --- | --- |
| CLI 不存在/不可执行 | 执行机显式选择失败，`loom-runtime --list` 只显示可用工具 |
| CLI 进程崩溃或任务失败 | 返回错误，保留已收到的文本。有可用原生 ID 时继续恢复，否则按共享记录交接 |
| 用户点击停止 | 取消整个批次，执行机中断对应任务，按适配器策略清理进程组 |
| 交接或落盘失败 | 返回错误，未成功保存的进度不会作为已处理进度 |
| 应用重启 | 调度器先补交结果再恢复等待，执行时按线程记录恢复上下文 |

## 8. 测试地图

| 层 | 文件 | 覆盖 |
| --- | --- | --- |
| store | `store/store_test.go` | 生命周期、seq 单调、事件校验 |
| 协作 | `collaboration/scheduler_test.go`、`collaboration/context_test.go` | 负责人唤醒、重启补交、脚手架幂等与提示拼装 |
| knowledge | `knowledge/index_test.go`、`knowledge/resource_test.go`、`knowledge/workflow_test.go` | 关键词、优先顺序、受限条目与关联可见性 |
| runtime | `runtime/worker/options_test.go`、`runtime/worker/client_test.go`、`runtime/registry/listener_test.go`、`collaboration/runtime_test.go` | 开放范围、认证、原生线程隔离、任务执行与取消 |
| web | `web/access_test.go`、`web/server_test.go` | 本机与远程访问边界、登录凭证过期与撤销、并行请求、停止 |
| collaboration | `collaboration/engine_test.go`、`collaboration/tasks_test.go` | 持久化/复用线程、模型继承与切换、跨机器交接、工作流切换与权限、A2A、深度限制、删除 |
| a2a | `collaboration/message_test.go` | 语法、去重、fence 忽略、非法地址 |
| claude 协议 | `harness/claude/claude_test.go` | init/set_model/assistant/result、Stop hook steer |
| claude 真实 CLI | `harness/claude/smoke_test.go` | opt-in：`LOOM_REAL_CLI` |
| codex | `harness/codex/codex_test.go` | argv 顺序、dash prompt、能力声明 |

## 9. 改哪里

| 想做的事 | 落点 |
| --- | --- |
| 接入新 CLI | 新增 `internal/harness/<name>`，实现两个接口，在 `runtime/worker/run.go` 的 `localAdapter` 中构建 |
| 改 turn 语义 | `internal/collaboration/turn.go`，同步更新 `engine_test.go` |
| 改上下文交接 | `Session.thread`、`buildHandoff`、`Engine.plan`，先加失败测试 |
| 新增内置工作流 | `internal/knowledge/builtin/*.md`，同步更新 `TestBuiltinWorkflows` |
| 修改唤醒条件 | `collaboration/scheduler.go`，用 `scheduler_test.go` 验证正常交付和恢复 |


## 10. 跨模块验收

| 场景 | 对应测试 |
| --- | --- |
| 可见范围、缺失条件、规则冲突、来源失效 | `knowledge/rules_test.go` |
| 交付、更新、业务隔离、技能与工作流共用规则、历史依据 | `collaboration/review_test.go` |
| 临时授权、超预算、越权拒绝与下一轮恢复 | `collaboration/review_test.go` |
| 工作目录继承、两级名额、取消与让出 | `runtime/registry/server_test.go` |
| 等待、重启补交与负责人离线恢复 | `collaboration/scheduler_test.go` |
