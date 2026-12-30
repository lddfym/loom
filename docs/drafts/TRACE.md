# Loom 从会话到回放的九项设计与协议

> 当前通信与采集字段见[执行协议](../EXECUTION.md)。本文原有报文仅保留讨论背景。

2026-12-25 · **整体评审稿。** 已确定由 Server 控制分工的提交顺序（方案 A）。表中列出九项讨论结论。下文标为「评审建议」的字段、接口路径、故障处理细节和默认值是本次补全，供实现验证。示例是目标协议，不能直接发送给当前二进制。正式需求和代码另行更新。各节示例中的短 ID 仅在该例内有效。

**阅读顺序。** 先看总体结论、整体评审和目录。协议对接从第 5 节开始。第 3、7、9 节分别提供记录、文件、Web 接口。第 10 节列出实现前的验证清单，第 11 节保留候选需求。

## 总体结论

**一次工作只交给一个地方决定。** Server 判断这轮能否提交，Runtime 判断现在能用哪个资源执行，Storage 决定数据如何保存和回收。Web 消费这三者各自提供的事实。知识管理与实时协作可独立演进，不要求一项业务对应一个服务。

| 议题 | 首版结论 | 解决的问题 |
| --- | --- | --- |
| [1. Record 数据模型](#1-record-数据模型) | RecordID 内部由 StreamID 和 Seq 组成，对外为单个字符串 | 能否还原这一轮真实发生的交互 |
| [2. 分叉与汇总](#2-分叉与汇总) | Execution 之间记录直接来源，支持多来源、跨会话 | 一个结论用到了谁的结果 |
| [3. Record Store](#3-record-store) | Store 管理待写数据、批量追加、重试、索引和回收 | 重试、查询和回收如何互不干扰 |
| [4. 断线与恢复](#4-断线与恢复) | 区分连接断开与实例替换，先对账再恢复 | 哪些工作可以继续，哪些必须核实 |
| [5. Server 与 Runtime 协议](#5-server-与-runtime-协议) | 每轮完整快照，撤回止于首次提交，终态持久化后 ACK | 控制如何穿过满队列，结果怎样只生效一次 |
| [6. Context 与采集](#6-context-与采集) | 可见对话归 Server，Adapter 在交互处按轮采集 | 如何兼顾续聊、实时进展和历史证据 |
| [7. Artifact 与存储直连](#7-artifact-与存储直连) | 引用随消息，内容直连 Storage，产物经 MCP 发布 | 如何跨机器传输且准确归属到本轮 |
| [8. Harness 发现与调度](#8-harness-发现与调度) | 原生发现、每个配置一条队列，按并发轮数调度 | 如何同时获得复用、公平和隔离 |
| [9. Web 工作台](#9-web-工作台) | 消息下看分工，详情中追溯和只读回放 | 普通用户能否使用并核对全部能力 |

[整体评审](#整体评审) · [服务和目录](#服务和目录) · [准备与调度](#准备与调度) · [WebSocket 报文](#报文样例与字段约定) · [记录接口](#记录读写协议) · [文件接口](#文件协议) · [验收场景](#10-验收场景) · [候选需求](#11-候选需求)

```mermaid
flowchart LR
    W[Web] <-->|会话、控制、进展| S[Server]
    R[Runtime] <-->|主动建连 WSS| S
    R -->|按轮调用| H[Harness Adapter]
    H <-->|原生协议| P[Harness]
    P -->|发布| M[Artifact MCP]
    W <-->|文件和授权回放| D[Storage]
    R <-->|附件读取、记录批写| D
    M -->|产物上传| D
    K[知识分析] -->|按权限读取| D
```

**对象边界。** Session 承载协作，可以补充目标、负责人、工作流和子会话，无需再建 Task。Agent 是可复用的能力视图，知识、技能、工具和工作流有独立来源。Workflow 首版由指令描述，调度器只处理明确依赖和唤醒。Context 从可见对话和投递结果形成，不单独调度。原生会话是执行资源，不能决定助手的业务身份。

**一次端到端分工。** 用户给 A、B 同时发消息。Server 保存一条消息和两项执行。A、B 独立，先满足条件的先提交。A 运行期间又收到普通消息，下一轮仍在 Server 等待。用户显式插话则直达 A 当前轮。B 先完成，只放行依赖已满足的工作。若显式要求汇总，两份结果都可用后才唤醒汇总者一次。用户随时可以查协作关系，打开本轮回放才读取 Record。

## 整体评审

**结论。** 三个服务的划分合理。Server 与 Runtime 天然处于不同网络，Storage 有独立的数据通路、权限与容量生命周期。首版允许同机部署。纯文本协作关闭采集、也不使用文件时无需启动 Storage。首版不引入消息中间件、协议协商层、第四个协调服务或全局事件日志。

| 审查点 | 处理结论 | 代价或限制 |
| --- | --- | --- |
| 顺序与调度 | Server 只放行各对话的队首，Runtime 统一评分。插话和终止直达目标 | 同一对话下一轮不能提前占 Runtime 队列 |
| 消息撤回 | Server 一次条件写入裁决首次提交和撤回。删掉跨机启动许可、跨池撤回锁和按消息分组协议 | 提交后即使尚未开始也只能停止，不能保证有撤回时间 |
| 配置与身份 | 完整快照随轮传递。删除独立配置帧、配置缓存、显式亲和标签和通用请求 ID | 配置重复传输，后续以实测字节数决定是否优化 |
| 持久性 | Server 的提交决定与结果是协作事实。Record 和临时流均不负责恢复调度 | 完成并不保证回放齐全，崩溃后不能承诺外部操作恰好一次 |
| 并发 | 仅每个 Harness 配置限制并发轮数。等待窗口限制在途请求，空闲回收控制驻留 | 并发上限不能替代操作系统的资源限制 |
| 记录与知识 | 只在产生交互之处采集一次。保留通用记录，Loom 关系放 Meta，存储按写入范围分组 | 无法获知 Harness 未公开的内部行为 |
| 控制与展示 | 只对终态做执行 ACK。插话、停止有业务回执，状态可重建，增量可丢弃 | 重连不保证补齐逐字输出 |
| 文件 | 所有正式文件统一 LRU，只有明确发布才成为交付物 | 存储的唯一副本也会失效，交付和长期归档须区分 |

### 实现前必须消除的矛盾

以下为重构前的审查记录。路径与行号对应当时的工作树，当前目录见[架构](../ARCHITECTURE.md#服务与包)。

| 风险 | 可复现条件与证据 | 目标行为 |
| --- | --- | --- |
| 高 · 下一轮越过未保存结果 | `internal/collaboration/scheduler.go:263-264,282-300` 保存失败后仍删除工作项并继续 pump | 保存失败保留阻塞和原回执，恢复时幂等补做后续工作 |
| 高 · 网络断开变成执行中断 | `internal/runtime/worker/client.go:96-115` 每次连接创建池，生命周期绑定 socket.Context | 池和未确认结果属于实例，断线只暂停新的启动 |
| 高 · 插话无回执 | `internal/runtime/worker/scheduler/pool.go:188-197` 未命中或通道满时没有拒绝分支 | 所有输入都有可查询结论，晚到回执不能覆盖下一条输入 |
| 高 · 满队列阻塞其他控制 | `internal/runtime/worker/client.go:127-183` 接收循环可能等待某个池的通道 | 读取、入队与执行分开，慢池不得占住连接读取循环 |
| 中 · 旧状态机增加分叉 | `internal/collaboration/start.go:53-75` 和 `internal/runtime/protocol/protocol.go` 仍要求启动策略和 MessageID | 一次替换两端协议，移除旧许可路径，不保留双栈 |
| 中 · 三种事实混淆 | `internal/web/static/app.js:110-154` 当前从配置与消息展示详情 | 明确区分下发值、可证实的实际值和存储回放 |

**正式文档切换清单。** 在整体批准后原地修订 `requirements/PRODUCT.md` 的撤回截止、并发单位与模型来源，修订 `requirements/TECHNICAL.md` 的进程上限、跨机许可和联合撤回条目。保留协议定义与本地接口的边界。无须兼容旧报文、历史进程布局或旧数据。实施前先用第 10 节失败场景验证原型，不能用现有测试通过代替新协议验收。

## 服务和目录

Server、Runtime 和 Storage 在一个 Go 模块内分别构建、部署和测试。三个入口统一放在 `cmd/` 下，各服务和共享协议统一放在 `internal/` 下。完整目录见[当前架构](../ARCHITECTURE.md#服务与包)。

Worker 管理实例启动、重连、停止接收新工作和退出。退出时先等待在途工作，再在退出期限内交付结果、请求 Store 刷新并清理资源。单次执行结束不等待整个实例的写入刷新。

### 准备与调度

**Worker 串起整轮执行。Prepare 准备输入。Scheduler 只对就绪请求分配执行资源。** WebSocket 读写和协议编解码归 Worker，Scheduler 无需了解连接、报文、文件服务或存储回执。

```mermaid
flowchart LR
    S[Server] <-->|WebSocket| W[Worker]
    W -->|准备输入| P[Prepare]
    P -->|就绪或失败| W
    P -->|读取附件| D[Storage]
    W -->|就绪请求| Q[Scheduler]
    Q -->|状态与结果| W
    Q -->|分配执行| A[Adapter]
    A -->|采集| R[Recorder]
    R -->|逐帧追加| C[Store 客户端]
    C -->|批量写入| D
```

| 阶段 | 持有工作的一方 | 占 Server 等待窗口 | 占 Harness 并发 | 收到停止 |
| --- | --- | --- | --- | --- |
| submitted | Server 已提交，等待对端登记 | 是 | 否 | 按原路由发送，断线先核对 |
| preparing | Worker 登记中的准备操作 | 是 | 否 | 取消准备，清理临时文件，禁止入队 |
| queued | Scheduler 唯一的就绪队列 | 是 | 否 | 按执行 ID 移除 |
| running | Scheduler 已分配，Adapter 执行 | 收到 running 后归还 | 是 | 路由至该轮，确认停下后释放 |
| finished | Worker 保存未确认的结果 | 若尚未归还则在 Server 收到终态时归还 | 否 | 返回原结局 |

1. Worker 收到执行后按 ExecutionID 登记并去重，异步调用 Prepare。无需下载时也须完成必要校验，通过后可直接入队。准备中的登记用于取消和重连核对，无需再建一条等待队列。
2. Prepare 校验工作目录、解析附件引用、按原生输入能力取得可读 URL 或临时路径，必要时准备 Skill 文件。返回已就绪输入和清理函数。具体的 Skill 与 MCP 装载、启动和恢复由 Adapter 决定。仍被原生会话引用的文件，在最后一个使用方释放后清理。
3. Worker 仅在准备成功且未取消时把请求交给 Scheduler。就绪交接与停止按同一执行串行裁决。若停止先到，迟到的成功回调只做清理。若入队先到，停止交给 Scheduler。准备失败直接返回失败终态，取消成功返回已停止，每轮只形成一个终态。
4. 等待加分和被超越补偿从进入就绪队列开始计算。保留 Worker 首次接收的本地顺序用于同分裁决。先收到但仍在下载的工作不会阻塞独立就绪工作。断线暂停新启动，已完成准备的工作可留在本地队列等待对账。
5. 插话和停止由 Worker 按执行路由，不经过准备和普通排队。Scheduler 与 Adapter 通过本地调用和结果通知协作。原生资源可安全复用时立即补位，清理临时数据、等待 Server ACK 和 Store 持久化均不占并发名额。

连接读写见 `internal/api/execution/socket.go`。`internal/runtime/worker/dispatch.go` 负责将协议帧与本地调度事件互相转换。`internal/runtime/scheduler/pool.go` 通过本地事件处理就绪、取消和执行结果，可脱离 WebSocket 独立测试。

### internal/api 目录边界

只有通信双方需要共同理解的协议定义才放在 `internal/api/`。如果某字段改名或改义需要通信双方协调升级，它属于共享协议。

| 目录 | 示例 | 实现归属 |
| --- | --- | --- |
| `internal/api/execution` | 注册清单、执行请求与快照、控制消息、状态、最终结果与确认 | WebSocket 连接登记归 Server，调度和 Harness 适配归 Runtime |
| `internal/api/resource` | 机器、Harness、模型及其能力声明 | 资源发现归 Runtime，机器登记归 Server |
| `internal/api/storage` | Artifact 引用、上传回执、Record 格式、批量追加与查询的请求和响应 | HTTP 路由、文件读写、索引和回收归 Storage |

三个服务只共享协议，互不导入对方的实现。发布工具由 Harness 按需启动，三个常驻服务可以同机运行。

## 1. Record 数据模型

Loom 希望从一次交付追溯使用过的知识、分工方式、实际输入和操作结果，评估哪些经验值得沉淀。采集范围止于 Harness 公开且允许保留的交互。Harness 内部如何改写模型输入、如何并发执行、模型内部推理均不作推断。

### RecordID

**一轮一个流，一帧一个 ID。** Loom 直接用 ExecutionID 作为 StreamID。每个流在同一存储命名空间内唯一，只有一个编号方。Seq 从 1 开始。两者组成唯一标识，不生成额外随机数。批量重试保留原标识和内容，用户主动重新执行则分配新的 ExecutionID。

```go
type RecordID struct {
    StreamID string
    Seq      uint64
}

type Record struct {
    ID         RecordID        `json:"id"`
    ObservedAt time.Time       `json:"observed_at"`
    Direction  Direction       `json:"direction"`
    Meta       json.RawMessage `json:"meta"`
    Data       json.RawMessage `json:"data"`
}
```

**编码约定。** Go 用结构化键比较、去重和排序，JSON 通过 RecordID 的 MarshalText 和 UnmarshalText 读写单个字符串 `<StreamID>-<Seq>`。例如 `exec-abc-10` 解析为流 `exec-abc` 的第 10 帧。即使记录单独导出，也能通过 ID 确定归属与位置。

- 按最后一个 ASCII 短横线拆分，前缀必须非空，按原值保留，允许包含短横线。后缀必须是无前导零的正十进制整数，范围为 1 至 18446744073709551615。拒绝缺少分隔符、空后缀、符号、空格、零及溢出。禁止计数器回绕。
- 同一流按数值 Seq 排序，所以 `exec-abc-2` 在 `exec-abc-10` 之前。跨流关系由第 2 节的显式来源决定。查询须精确匹配解析后的流键，不能用字符串前缀扫描代替归属判断。
- Record 只有一个标识字段 `id`。Meta 由来源系统定义，Store 无需读懂其中的执行关系，标识本身也不授予访问权限。

**一帧是一条被采集的输入或输出。** `ID.Seq` 表达执行内的观测顺序。初始请求、每次送达的插话和输出共用从 1 开始的序列。帧号的作用域是一次 Execution，独立于常驻进程、原生会话和网络分帧。过滤掉的心跳、文本增量等不占帧号。时间用于展示和耗时分析，文件行号和网络到达顺序均不决定回放顺序。

**首帧由 Recorder 判定。** 每次 Execution 的计数器从 0 开始。先过滤，再为保留的输入和输出串行分配帧号。仅 `ID.Seq == 1` 使用 `First`，其余一律使用 `Next`，包括后续插话。若初始输入提交失败，第一条实际采集的错误记录也使用 `First`。Store 重试时复用原流、帧号和不可变内容，不再次调用 Recorder。Adapter 只报告观测内容，无需传入首帧标志。

同一个常驻进程先后执行 E1、E2。E1 收到两次插话，用户另发的普通消息排队成为 E2。以下为两轮各自的采集结果。

| Execution | ID | Direction | 内容示例 | Meta |
| --- | --- | --- | --- | --- |
| E1 | `E1-1` | input | 初始请求「排查慢查询」 | E1.first |
| E1 | `E1-2` | output | 发起采样工具调用 | E1.next |
| E1 | `E1-3` | input | 插话「只做只读检查」已送达 | E1.next |
| E1 | `E1-4` | output | 采样工具返回结果 | E1.next |
| E1 | `E1-5` | input | 插话「只看最近一小时」已送达 | E1.next |
| E1 | `E1-6` | output | 分析结论 | E1.next |
| E1 | `E1-7` | output | 本轮执行结果与实际用量 | E1.next |
| E2 | `E2-1` | input | 下一轮请求「整理复核清单」 | E2.first |
| E2 | `E2-2` | output | 复核清单 | E2.next |
| E2 | `E2-3` | output | 本轮执行结果与实际用量 | E2.next |

插话在 Server 提交、Runtime 受理和 Adapter 确认投递是三个时点。只有确认投递时才记录相应输入。写入成功无法证明模型已经遵循要求。未送达的插话在 Context 中保留投递状态。复用原生会话时仅记录本轮实际追加的输入，不复制旧轮次内容。

### Record 字段

| 字段 | 约束 |
| --- | --- |
| `ID` | 一个 RecordID，含流标识和流内序号。仅序号 1 使用首帧元数据。 |
| `ObservedAt` | 交互被观察到的时间。 |
| `Meta` | 来源系统提供的首帧或后续帧元数据。 |
| `Direction` | 固定枚举 `input`、`output`，以 Harness 边界为准。 |
| `Data` | 唯一的内容字段，保存本帧获准保留的内容。 |

输入和输出属于方向分类。方向与内容类型分别表达，例如插话是 `input`，Harness 对外报告的工具调用及工具结果都是 `output`。如果某个 Adapter 确实向 Harness 回填工具结果，那次写入计为 `input`。标准接口的 Kind 描述交互类型。原生内容保留其格式和调用标识，Record 顶层无需重复 Kind、业务 ID 或 ParentIDs。

## 2. 分叉与汇总

**Execution 是关联执行轨迹的最小单位。** 一条消息点名多名助手可以触发多次独立执行。消息分组、整条撤回由 Server 维护。Loom 只声明可核实的直接关系，可以跨 Session。相邻时间、同一助手、同一次点名、复用同一个原生会话都不足以证明依赖。

例如负责人同时委派两项检查，数据库分析结果交给另一位助手复核，负责人最后汇总网络检查和数据库复核的结果。

```mermaid
flowchart LR
    E1["E1 负责人"] -->|委派| E2["E2 数据库分析"]
    E1 -->|委派| E3["E3 网络检查"]
    E2 -->|结果交接| E4["E4 数据库复核"]
    E3 -->|汇总| E5["E5 最终报告"]
    E4 -->|汇总| E5
```

每个下游执行声明实际使用的直接上游。E5 引用 E3、E4，沿 E4 可追溯到 E2。并行的 E2 和 E3 无需全局排序。另一个独立问题即使穿插在此期间，也不会进入报告的来源图。关联本身不授予跨会话读取权限。

### Loom 元数据

> 本节及下文的 v1 报文保留原设计背景。当前交互协议和 record_meta 草案见[Runtime 通信协议第 8、9 节](RUNTIME_PROTOCOL.md)。同一交互 id 贯穿 Runtime Execution 与 Record 流。输入位置由通信层跟踪，Record 只保留实际观察到的交互。

Server 首次下发时随每次 execute 提供 `record_meta.first` 和 `record_meta.next` 两份独立数据。Recorder 将前者原样附在首条记录上，后者原样附在每条后续记录上。Runtime 无需解释、合并或推导业务字段，也不把元数据发送给 Harness。

以下是 E5 的格式示例。Loom 根据来源和版本选择知识轨迹解析器。解析器按执行归组并读取首条记录的上游关系，能够从完整的 Record 集合重建执行分支。未投递的消息等协作历史仍由 Server 提供。

```json
{
  "record_meta": {
    "first": {
      "source": "loom",
      "version": 1,
      "execution_id": "E5",
      "session_id": "S1",
      "agent_id": "A1",
      "links": [
        {"execution_id": "E3", "relation": "aggregate"},
        {"execution_id": "E4", "relation": "aggregate"}
      ]
    },
    "next": {"source": "loom", "version": 1, "execution_id": "E5"}
  }
}
```

关系名建议使用 `delegate`（委派）、`handoff`（结果交接）、`aggregate`（汇总）。明确延续某次工作时可用 `continue`。执行开始后才发生的交接不能预写进首条记录。

**评审建议。** 提交前由 Server 校验可见性、直接来源和无环依赖。首帧只声明提交时已知的关系。运行中发生的交接由 Server 在确认投递后附到该次插话，原始首帧不改写。首版仅凭 Record 可重建提交时声明的关系，查询完整的动态协作轨迹还需读取 Server 的投递关系。禁止根据时间相近或消息内容推断归属。

## 3. Record Store

Record Store 提供可替换的读写接口，首版实现文件存储。支持批量追加、按 RecordID 读取、查询及按需构建索引。索引的构建时机由 Store 决定。记录在采集时已经完整，Store 不分配观测顺序。Loom 专属的关系解析由知识系统负责。

| 故障或操作 | 处理方式 |
| --- | --- |
| Server 离线，Store 可用 | 已启动的 Harness 继续执行，Store 客户端继续提交待写批次。独立存储的可用性不依赖控制连接。 |
| Store 暂不可用 | Store 客户端保留未确认数据并按 RecordID 原样重试，收到持久化确认后释放。Recorder 不保存重试副本。 |
| 执行结束 | Server 持久化最终结果后确认，Runtime 才释放执行回执。该确认不证明 Record 已全部保存。 |
| Runtime 崩溃 | 未确认数据可能丢失。缺少首尾或中间记录时标明缺口，无法核实则显示未知，不能通过重跑工具补齐。 |

**Store 的职责跨越网络两端。** Worker 为每轮打开绑定好写入范围的 Store 写入器，注入 Recorder。远端尚未收到的数据由运行在 Runtime 侧的 Store 客户端管理。客户端负责接收不可变记录、暂存、组批、重试和处理确认，生命周期可跨越多轮。远端 Storage 负责校验、幂等追加、持久化确认、索引和回收。两端都属于存储实现，Recorder 无需感知 HTTP、缓冲容量或重试策略。

记录的写入确认由存储实现提供。主 WebSocket 不传 Record 正文，也不承载 Record ACK。存储批量追加与 WebSocket 消息是否打包相互独立。详见[连接与实例恢复](#4-断线与恢复)。

### 记录读写协议

**同一批可包含多个执行。** Store 客户端只合并同一存储、同一分组和同一授权范围的记录。组键和组创建时间保留在批次上，用于整组回收。每条记录的 ID 已标明所属流，批次不再指定单一流。每条记录与末帧声明均须通过权限检查。同一流一旦绑定分组就不能换组。

Record Store 插件提供批量追加、按 RecordID 获取和分页查询。文件实现按流追加 JSONL，索引可重建。下例通过 `POST /v1/records/batches` 一并写入 E1 和 E2 的记录。E1 已结束，E2 仍在运行。

```json
{
  "group":"S1","group_created_at":"2026-12-25T02:00:00Z",
  "records":[
    {"id":"E1-1","observed_at":"2026-12-25T02:01:00Z","direction":"input",
     "meta":{"source":"loom","version":1,"session_id":"S1","agent_id":"A1","execution_id":"E1","links":[]},
     "data":{"format":"adapter","kind":"prompt","text":"检查文档"}},
    {"id":"E2-1","observed_at":"2026-12-25T02:01:01Z","direction":"input",
     "meta":{"source":"loom","version":1,"session_id":"S1","agent_id":"A2","execution_id":"E2","links":[]},
     "data":{"format":"adapter","kind":"prompt","text":"检查代码"}},
    {"id":"E1-2","observed_at":"2026-12-25T02:01:02Z","direction":"output",
     "meta":{"source":"loom","version":1,"execution_id":"E1"},
     "data":{"format":"adapter","kind":"result","outcome":"completed","text":"检查完成","actual":{"harness":"codex","model":"m1","effort":"medium"}}}
  ],
  "last_ids":["E1-2"]
}
```

**评审建议。** 可选 `last_ids` 列出本批声明的各流末帧 ID，每个流最多一个。可随末帧提交或单独补交。存储从 ID 解析所属流与末序号。没有声明的流仍可继续追加。收尾只用于检查记录完整性，不参与 Server 的执行 ACK。

全部持久化后返回 `200`。下例仅 E1 有末帧声明且没有缺号。E2 的第一帧已保存，整轮完整性仍未知。

```json
{"accepted_ids":["E1-1","E2-1","E1-2"],"complete":{"E1":true,"E2":null}}
```

| 调用 | 语义 |
| --- | --- |
| `POST /v1/records/batches` | 相同 ID 与相同内容重复写入视为成功。同 ID 不同内容、分组冲突或矛盾的末帧声明返回 409，保留原数据。授权不足则在写入前拒绝整批。部分落盘后可原样重试，客户端不得无限重试确定性冲突。 |
| `GET /v1/records/E1-2` | 按完整 ID 读取授权记录，返回单个五字段对象。 |
| `GET /v1/records?stream=E1&after=0&limit=100` | 精确匹配 StreamID，按数值 Seq 返回大于 after 的记录。after 和 next_after 用十进制字符串表达，0 仅为起始游标。响应含 records、next_after、last_id 和 complete。next_after 为空仅表示当前页已到可见末尾。 |
| `GET /v1/records?group=S1&limit=100` | 按组列出获授权的流和分页游标，供知识分析逐轮读取。 |

- **完整性。** 完整只覆盖允许采集的交互。只有收到一致的末帧声明且 1 至 N 每帧唯一、无缺口，才报告完整。已知缺号时 complete 为 false，无缺号但无末帧声明时为 null。不得接受超过已声明末帧的新记录，也不得接受小于已存最大序号的末帧声明。补传可能填补早期缺口，回放刷新时从缺口前重新读取。首帧缺失仍可按流查到后续记录，但不能猜测来源。
- **容量与回收。** 评审建议以首次写入建立活跃流，持续写入续期。较长空闲期可用最近已写入的一条记录原样重试以续期，完整收尾后释放。已完成流的重复写入不重新激活该流。多写入方按流独立判断，整组没有活跃流才能回收。断电后超时释放，离线超过期限无法保证数据仍在。按已回收流键保留失效标记，迟到重试返回 410，不复活旧流。同组新 Execution 可继续写。实际时限及标记保存成本需压测。
- **降级。** Store 客户端的待写缓冲按字节有界，短暂故障异步重试。达到上限时保留已接收数据，由 Store 报告缺口并停止接收受影响流的后续帧，不伪造完整收尾。批写或存储故障不能阻塞 Harness、终态和对话。需要无损采集的场景另行评估，不声称内存缓冲可抵御进程崩溃。
- **恢复。** 先恢复已持久化的完整记录，再构建或校验索引。尾部不完整行不能计入已确认数据，内容冲突不得静默覆盖。采集顺序由 Recorder 决定，存储不补编帧号。

## 4. 断线与恢复

**Server 异常对于 Runtime 来说，应当尽可能等价于网络降速。Runtime 异常对于 Server 来说，应当类似于更换执行环境。**

- **Server 重启或网络中断。** Runtime 检测到断线后暂停启动新工作，保留队列，让已经开始的 Harness 继续运行。默认持续退避重连，暂存未确认的执行结果和控制回执。重连后核对排队、运行、结束和待处理控制请求，恢复队列容量计数，再继续调度。按原标识补交回执，不重复执行或插话。临时文本增量允许丢失，[Record 写入与重试](#3-record-store)独立进行。
- **Runtime 进程被替换。** Server 保留 Agent 绑定、消息和已收到的结果，重新核对可用的 Harness 与工作目录。原生线程不再沿用，下一轮按该助手可见的对话交接。仅能确认不会再启动且从未开始的工作可以自动重新安排。可能已经执行但无法核实结果的工作标为 `unknown`，交由用户核对，避免重复产生副作用。

### 身份与接替

Agent 绑定稳定的 `RuntimeID`，首次配置的注册名作为稳定标识。网页显示名可以修改。升级或重启沿用原注册名和有效凭据，换用其他注册名则视为独立的执行端。每台机器通常运行一个 Runtime，允许不同注册名的 Runtime 在同机共存。

Runtime 每次启动生成一个 `InstanceID`，同一进程重连时保持不变。Server 持久化每个 Runtime 当前获准的实例及已下发执行的归属。单纯断线不能证明进程崩溃。

1. 同一实例重连，核对状态后恢复。恢复请求只能匹配当前实例，不能申请接替。
2. 新进程首次注册时，若其他实例在线则拒绝重复注册。原实例离线后，Server 可按已配置的授权策略接受新实例接替，先持久化新的归属再允许启动。
3. 已被接替的进程即使稍后重连，也不得恢复旧队列或接管新实例的执行。已经开始的外部操作可能仍在运行，不能据此认定已停止。

例如 `dev/A` 断线，`dev/B` 接替后也断线。即便此时没有活动连接，Server 重启后仍只接受 B 的恢复请求。A 不得以首次注册的方式重试。

### 重连对账规则

**评审建议。** 连接建立不等于恢复执行。每次连接先冻结新启动，旧连接退出接收并完成已接收操作的登记，再生成注册清单。Runtime 保留准备中、排队、运行中、终态待确认四类执行及插话结论。Server 只处理当前连接，先核对身份、恢复窗口并下发未决停止，再打开调度。属于同一实例的重连不能重置窗口。已报告未确认终态的工作先等补交，绝不重派。冻结期间已有执行可结束，登记清单后产生的变化排在清单之后发送。

| Server 持久事实 | 同实例报告 | 恢复动作 |
| --- | --- | --- |
| 已提交但从未确认接收 | 准备、排队或执行中 | 恢复状态和窗口，不重发执行 |
| 已提交但从未确认接收 | 完整清单无此项，实例保证未遗忘任何未 ACK 的工作 | 确认未接收才按原 ID 和原快照补发。已有停止意图则本地结束，禁止补发 |
| 曾确认接收 | 清单缺失或实例无完整状态 | 标记待核实，不能推断未执行 |
| 未保存终态 | 有未确认的最终结果 | 补交 finished，持久化后 ACK |
| 已保存终态 | 补交相同结果 | 仅补 ACK，不重复发消息、登记文件或唤醒 |
| 当前路由有未确认停止 | 同实例仍持有此项 | 在恢复启动前应用停止。执行已结束则保留真实结果 |
| 当前轮有未确认插话 | 已保留对应结论 | 按 InputID 补回结论。确实未接收且目标仍可插话时才可重送原输入 |
| 原实例已被替换 | 新实例没有原执行 | 原已提交项默认待核实。只对能证明没有启动的工作重新安排，新轮换新 ID，保留原结果与原因 |

**身份边界。** 首次注册和恢复分开。首次接入的确认若丢失，同一实例可再次报到。已有绑定发生变化须由 Server 明确批准接替，持久化被替换身份，不能凭旧连接超时自动抢回。对账未完成、清单不完整或身份冲突均保持暂停。单纯网络分区不能证明旧进程已停止。已发给外部工具的写入无法撤销，不能承诺跨崩溃恰好执行一次。

**终态与后续工作。** 评审建议 Server 以每个会话的持久化操作串行决定提交、撤回与完成。将终态、最终回复、产物引用和需继续的动作作为一次可恢复的提交。跨会话唤醒以来源执行和目标动作去重，重启后补做已保存但未完成的动作。禁止先确认后保存。未知结果只阻塞相关对话和依赖，用户核对后可继续新一轮，旧轮保留未知标记。

## 5. Server 与 Runtime 协议

### 方案 A 的协议约定

Runtime 主动建立经认证的双向 WebSocket 长连接。Server 只提交已满足业务依赖的 Execution，Runtime 负责准备输入、竞争执行资源和运行 Harness。普通消息留在 Server 等待时，Web 仍能看到逻辑 Execution。每条 execute 都携带提交时固定的完整执行快照。Top K 仅发生在 Runtime 内部。

| 归属 | 数据和决定 |
| --- | --- |
| 仅 Server | Message 与 Execution 的对应关系、对话顺序、前置条件、汇总、可见上下文、待发配置 |
| Server 与 Runtime 间 | 注册与能力、执行快照和单轮输入、插话与终止、执行状态、临时展示、最终结果与确认 |
| 仅 Runtime | 复用评分、等待补偿、会话保留价值、资源分配、进程与原生会话的映射 |
| 直连 Storage | 文件内容、Record 批量写入和查询。执行快照与结果仅携带文件引用 |

**标识约定。** 连接绑定 RuntimeID 和本次启动的 InstanceID。ExecutionID 标识一轮，InputID 仅标识轮内一次追加输入。消息分组、撤回、前序依赖由 Server 管理，执行协议无需 MessageID、GroupID、SessionSeq 或前序列表。业务标识可以存在于不透明的 [RecordMeta](#loom-元数据) 中，调度器不读取这些字段。Native Session ID 只用于恢复与复用。

### 消息顺序与并行执行

方案 A 将普通消息顺序和依赖留给 Server。用户提交时即可生成 Message、ExecutionID 和等待状态，便于查看、撤回。前序、依赖、路由、下发窗口全部满足时才生成并保存本轮执行快照。Server 未下发的消息内容不进入 Runtime，也不计入该 Harness 的等待队列。

Session 保留消息接收顺序。沿用产品需求的并行边界，同一 Session 内同一 Agent 的普通请求依次下发。显式交接和汇总受依赖约束。独立 Agent 可以并行，插话显式指向正在执行的那一轮。切换模型、Harness 或 Runtime 不改变前序约束。

例如同一会话先后出现 M1（@A）、M2（@A）、M3（@B）。若 B 的工作独立，Server 可以在 M2 等待时提交 M3，同一 Agent 的顺序仍然成立。若 M3 依赖 M2 的结果，Server 等该结果可用后再提交。

### 插话和普通消息的顺序

方案 A 只约束新一轮普通 Execution 的下发。当前轮的补充输入需要在这一轮结束之前到达，不能经过普通请求的队首检查或 Top K 评分。调度循环无空闲并发名额时仍须能处理控制消息。

以同一助手的三次输入为例，用户先发 M1「修改代码」，再发 M2「下一轮写测试」，最后选择将 M3「先不要改公开接口」插入当前轮。

| 用户操作 | Server 处理 | Harness 可见输入 |
| --- | --- | --- |
| M1 普通发送 | 提交 E1 | E1 收到 M1 |
| M2 普通发送 | 保留待执行的 E2 | 暂时不可见 |
| M3 明确插入 E1 | 沿 E1 原有连接发送 steer，按 ExecutionID 和 InputID 关联回执 | E1 接受补充输入后收到 M3 |
| E1 结束且结果已保存 | 按顺序放行 E2 | E2 收到 M2 |

用户提交顺序为 M1、M2、M3。插话送达时，实际输入顺序为 M1、M3、M2。Web 应展示发送顺序及目标轮次，Record 按实际可观察的输入顺序采集。M2 仍可单独撤回，M3 不改变 E2 的身份。即使用户修改了后续模型或 Runtime，M3 也只能投给 E1 原来所在的执行实例。

**结束竞态。** Server 受理和 Harness 接受补充输入分别确认。插话与结束同时发生时按目标执行和输入标识核对。已确定未送达时明确提示，回执缺失时保留待核实状态。禁止把迟到的 M3 投给 E2 或自动转成普通消息。若要改发，必须由用户明确选择。控制消息共用现有连接，逻辑上绕过执行队列仍可能遭遇传输背压。

**首版插话入口。** 发送新消息时选择插入当前轮。若要把排队的 M2 改作插话，可在整条消息仍可撤回时先撤回，确认成功后再主动发送插话。首版不提供一键转换，避免同一要求既被排队执行又被插入当前轮。

### 顺序执行的准入

**先满足顺序约束，再按收益排序。** 对明确要求 E1 → E2 的两次执行，Server 在 E1 的终态得到确认并持久化之前不提交 E2。故任意一轮 Runtime 评分最多看到其中一个。这个约束同时覆盖排队、执行中、取消中和结果待核实。上一轮结束后才为下一轮生成输入与配置快照，切换执行环境不改变顺序。

| 场景 | Server 可以提交的工作 |
| --- | --- |
| 同一会话同一 Agent 的连续普通输入 | 按持久化的接收顺序只提交最前一项，包括首轮尚无原生 ID 的情况 |
| 同一消息同时委派给 A、B | 两个分支可同时提交，谁先结束都合法 |
| B 必须使用 A 的结果，或 C 要汇总 A、B | 等必要结果全部可用才提交，失败或取消不能当作成功交付 |
| 跨 Agent 的独立消息 | 可并行下发，执行和完成顺序可不同。若业务要求跨 Agent 串行，也按前一项终态放行 |
| 插话 | 明确指向执行中的 Execution，不新建一轮来参与评分 |

**前序限制无需专用协议。** Server 依据 ExecutionID 核对终态回执，保存后再推进顺序。无需等待 Runtime 收到 ACK，也无需依赖网络顺序、Native Session ID 或 Record 帧号。撤回截止点为 Server 首次提交，不再设置跨机启动许可。

- 正常结束、已确认失败或取消、撤回成功均可结束该轮的顺序等待。后续有结果依赖的工作还须满足业务条件。发出取消请求不代表执行已停止。
- 断线、取消超时、结果未知或终态保存失败时不推进，重连或重启后先核对回执和持久化状态。无法确定的工作保留待核实状态，不自动重发。旧回执按 ExecutionID 幂等处理，不能释放新一轮的限制。

### 通信内容

以下名称表示逻辑操作，同一条连接传输。每个操作只携带本身的字段。握手、刷新、提交、控制、进展和确认共 12 种报文。

| 分类 | 方向 | 操作 | 含义 |
| --- | --- | --- | --- |
| 连接管理 | Runtime → Server / Server → Runtime | register / sync | 上报所开放的 Harness、原生模型与强度、能力、队列阈值及实例状态。同步资源设置、存储入口和重连核对结果 |
| 能力管理 | Server → Runtime / Runtime → Server | refresh / inventory | 指定 Harness 刷新并回报能力或错误。普通执行不重复探测 |
| 提交 | Server → Runtime | execute | ExecutionID、完整配置快照、当轮输入、附件引用、可选原生恢复信息、按轮授权和 RecordMeta |
| 实时控制 | Server → Runtime | steer、interrupt | 对指定执行追加输入或请求停止。按原执行路由，绕过普通队列和 Top K，不占新名额 |
| 状态与控制回执 | Runtime → Server | status、control_result | 报告准备、排队、执行及当前可插话性，返回插话和终止的处理结果 |
| 临时展示 | Runtime → Server | stream | 文本增量和允许公开的进度摘要，可合并或丢弃，不传原始工具正文 |
| 最终结果 | Runtime → Server | finished | 执行结局、最终正文、错误、可确认的实际模型与用量、原生会话 ID、文件引用和尚待核对的插话结果 |
| 确认 | Server → Runtime | ack | 按 ExecutionID 确认已保存的最终结果。无需逐个确认文本块、普通进度或 Record |

### 状态与流量控制

- **pending** 仅存在于 Server。可因前序未结束、依赖不齐、机器离线或下发窗口已满而等待。修改配置影响之后生成的快照。
- **submitted** 表示 Server 已持久化本轮快照和提交决定，随后尝试下发，不能据此认定对端已收到。**preparing、queued** 由 Runtime 确认，分别表示准备附件等输入和等待本地调度。提交后即使还在排队也不重写快照。
- **running** 表示已出队并开始占用执行资源，包含启动 Harness 的时间。启动期间 can_steer 为 false，原生接口就绪后再更新。终止请求被受理时可显示停止中，收到终态才释放实际执行能力。
- **finished** 报告完成、失败或已终止。拒绝和排队期间停止可直接进入终态。撤回仅属于 Server 侧消息状态。断线后待核实由 Server 标记，迟到的进度不能把已完成的执行改回运行中。

Server 按 Runtime 实例和 Harness 维护等待窗口。发送前预占一个等待名额，submitted、preparing 和 queued 都占用。首次收到 running 时归还。未运行即结束的请求由终态归还。按 ExecutionID 只归还一次。重连时先核对存量再恢复发送，旧连接的迟到状态不能释放新连接名额。

队列阈值限制已预占发送名额且尚未出队的数量。Runtime 的 max_concurrency 限制已预留及执行中的数量。Server 无需复刻进程池或依赖周期性队列长度报告。只有 execute 受下发窗口限制。控制、确认和终态需保留传输空间，不能排在无限增长的文本流之后。队列或通道满时不得静默丢弃插话。

### 撤回与终止

撤回截止点为 Server 第一次持久化提交分工时。当前正式需求以任何分工开始执行为界。新方案会缩短撤回窗口，尤其是在 Runtime 本地排队时间较长时。

| 位置 | 撤回整条消息 | 停止某项工作 |
| --- | --- | --- |
| 全部分工仍为 pending | Server 本地撤回并阻止提交 | 由 Server 取消未发出的分工 |
| 任一分工已持久化提交，包括发送中、准备中、排队中 | 整条消息不可再撤回，即使其他分工仍为 pending | 已提交的分工按 ExecutionID 请求 interrupt，未提交的在 Server 取消 |
| 执行中或已结束 | 保留消息与历史 | 执行中等待实际终止结果，已结束返回原结局 |

撤回和首次提交使用同一个持久化条件更新。撤回先成功则不得发送任何执行。提交先成功则同时保存路由、输入与配置快照，关闭整条消息的撤回入口，再发送 execute。提交后即使网络断开，也不能仅因未收到回执就重新开放撤回。状态未知时先对账。

Server 的撤回不跨 WebSocket。删除 start_policy、ready、start、withdraw、revoke 和 revoked，取消跨机启动许可与跨进程池联合撤回。Runtime 对已收到的工作直接调度。终止命令仍需确认，按原路由排在其 execute 之后。终止不删除消息，不承诺回滚副作用，调度和终止同时发生时以实际结果为准。

### 执行快照

**Server 在提交时固定配置，每条 `execute` 独立携带完整快照。** Runtime 无需从同一连接的历史报文推断配置。管理层的 `sync` 仍用于同步资源设置和存储入口。

- 快照包括 Harness、工作目录、模型、思考强度、系统指令、Skill 和 MCP 声明。当轮输入、附件引用、原生恢复信息、采集元数据和按轮授权在同一请求中传递。文件内容由 Storage 提供。
- 配置修改只影响尚未提交的工作。已提交的请求即使还在排队，也使用原快照。Runtime 校验每轮配置，缺失或无效时明确拒绝，禁止继承其他执行的配置或授权。
- 断线对账后确需补发时，Server 沿用原 ExecutionID 和快照。重发不得导致重复执行。

**后续优化。** 如果实测发现重复传输配置的开销显著，可由 Server 预先下发不可变配置，执行帧通过 `config_id` 引用。届时再定义缓存失效、引用缺失和重连补发规则。首版无需独立配置帧或配置缓存。

### 插话标识

ExecutionID 定位正在执行的轮次，InputID 区分同一轮里的每次插话。初始输入随 execute 提交，其重试由 ExecutionID 去重。InputID 只在插话及其回执中出现，既不排序也不参与调度。

- E1 收到 I1「继续」。若送达回执丢失，重复的 (E1, I1) 返回已知处理结果，不再次往 Harness 写入。若同一标识带来不同内容，拒绝该冲突。
- 用户随后又主动发送一次「继续」，分配 I2。两条文字相同仍分别处理。回执必须匹配轮次和输入，迟到的 I1 回执不能清除 I2 的等待状态。
- 可直接复用 Server 为这次插话保存的稳定消息标识。协议字段为 input_id。一次逻辑输入只生成一个值。若 Web 也支持重试，须从首次提交起复用同一标识或建立相应幂等映射。
- 即使一次只允许一条待送达插话，仍需区分重发与新输入。Runtime 按 (ExecutionID, InputID) 保留处理结论至本轮最终 ACK。受理、送达、拒绝和无法确认分别展示。Runtime 崩溃后若无法核实已送达与否，不能只靠标识证明恰好送达一次，禁止盲目重放。

### 报文样例与字段约定

**评审建议。** Runtime 主动连接 `/v1/runtime`。跨机用 WSS，握手完成身份认证，注册校验该身份可绑定的 RuntimeID。每条 WebSocket 文本消息传一个 JSON 对象，`kind` 决定允许的字段。下列数组仅用于按顺序展示多条报文。示例 ID 和模型名为占位值。ID 为非空字符串，时间使用带时区的 RFC 3339，耗时以毫秒计。可选字段未报告即未知，空列表明确表示没有。禁止用上一轮值填空。

#### 建立连接和刷新能力

```json
[
  {"kind":"register","runtime_id":"dev","instance_id":"boot1","mode":"new",
   "harnesses":[{"harness":"code-a","adapter":"codex","queue_limit":64,"max_concurrency":3,
     "models":[{"id":"m1","efforts":["low","medium","high"],"inputs":["text","image"]}],
     "features":["resume","steer","interrupt","artifact_publish"]}],
   "active":[],"unacked":[]},
  {"kind":"sync","decision":"accept","interrupt":[],"settings":[{"harness":"code-a","max_concurrency":3,"idle_ms":600000}],
   "storage":[{"id":"store1","url":"https://storage.example","version":1}]},
  {"kind":"refresh","harness":"code-a"},
  {"kind":"inventory","harness":"code-a","queue_limit":64,"max_concurrency":3,
   "models":[{"id":"m1","efforts":["low","medium","high"],"inputs":["text","image"]}],
   "features":["resume","steer","interrupt","artifact_publish"]}
]
```

- `harness` 是本机已开放配置的稳定键，`adapter` 是类型。同一种适配器可有多个配置。`queue_limit` 为正整数，限制等待窗口。`max_concurrency` 为正整数，仅限制执行。`settings` 只调整资源，变小不杀已运行请求。管理设置变化时可再次发送 sync，应用后由 inventory 报告实际值。`idle_ms` 是空闲回收时间。
- `features` 表示实现可支持的操作。能否向当前轮插话以 status 为准。刷新按 Harness 合并在途请求，失败用 `inventory.error` 报告，不提供臆测的候选项。`inventory` 也可报告 `running`、`queued` 和 `idle` 的观测值，供 Web 展示，不参与窗口扣减。
- `register.mode` 取 `new` 或 `resume`。`active` 是已接收未结束的执行清单，`unacked` 只列未确认终态 ID，正文逐条补交。`sync.decision` 取 `accept` 或 `reject`，拒绝时附 error 并关闭连接。首次 accept 前禁止启动。`interrupt` 为恢复前须处理的执行 ID 列表，避免刚恢复就启动用户已要求停止的排队工作。

#### 提交一次执行

```json
{
  "kind":"execute","execution_id":"E1",
  "snapshot":{
    "harness":"code-a","cwd":"/work/app","model":"m1","effort":"medium",
    "system_prompt":"你负责文档检查。",
    "skills":[{"name":"review","version":"1","text":"列出失效链接。"}],
    "mcp":[{"name":"publish","package":"artifact-mcp","version":"1","tools":["publish_file"]}]
  },
  "prompt":"检查文档","attachments":[{"storage_id":"store1","artifact_id":"F1"}],
  "record_scope":{"storage_id":"store1","group":"S1","group_created_at":"2026-12-25T02:00:00Z"},
  "record_meta":{
    "first":{"source":"loom","version":1,"session_id":"S1","agent_id":"A1","execution_id":"E1","links":[]},
    "next":{"source":"loom","version":1,"execution_id":"E1"}
  }
}
```

| 字段 | 出现条件与校验 |
| --- | --- |
| `execution_id`、`snapshot`、`prompt` | 必填。首轮输入由 ID 去重。prompt 为本轮已组装的文本，至少有文本或附件。 |
| `snapshot.harness`、`cwd` | 必填。按目标配置和工作目录校验。可覆盖项按 Harness、Runtime、Agent 逐层覆盖，工作目录只由会话中的 Agent 指定。 |
| `model`、`effort`、`system_prompt`、`skills`、`mcp` | 可选。省略模型或强度表示使用指定 Harness 默认值，省略指令和能力表示未追加。要求但无法提供的能力应拒绝。不得隐式继承前轮权限。 |
| `native_session_id` | 可选。只在可安全恢复时发送，首次、替换实例或不兼容时省略。恢复失败要明确报告，不可静默丢失历史后按原任务运行。 |
| `attachments`、`grants` | 按需。前者只含文件引用，后者为本轮限定的存储授权。凭据独立于可保存的业务快照，按原授权范围续期，不写入 Prompt、记录、日志或回放。 |
| `record_scope`、`record_meta` | 成对出现，省略二者即关闭采集。scope 指定存储和分组，Worker 直接将 execution_id 传作 Recorder 的 StreamID，meta 原样传入。两者均不进入原生输入或评分。 |

#### 状态、插话、流式展示和结果

以下展示另一轮 E2，假定它已提交并启用发布能力。各例相互独立。

```json
[
  {"kind":"status","execution_id":"E2","state":"preparing"},
  {"kind":"status","execution_id":"E2","state":"queued"},
  {"kind":"status","execution_id":"E2","state":"running","can_steer":false},
  {"kind":"status","execution_id":"E2","state":"running","can_steer":true},
  {"kind":"stream","execution_id":"E2","type":"text","delta":"正在检查"},
  {"kind":"steer","execution_id":"E2","input_id":"I1","text":"只看中文文档"},
  {"kind":"control_result","execution_id":"E2","op":"steer","input_id":"I1","state":"accepted"},
  {"kind":"control_result","execution_id":"E2","op":"steer","input_id":"I1","state":"delivered"},
  {"kind":"stream","execution_id":"E2","type":"tool","name":"publish_file","phase":"end","duration_ms":85,"ok":true},
  {"kind":"finished","execution_id":"E2","outcome":"completed","text":"已检查中文文档",
   "actual":{"harness":"codex","model":"m1","effort":"medium"},"native_session_id":"N2",
   "duration_ms":1920,"usage":{"input_tokens":120,"output_tokens":24},
   "artifacts":[{"storage_id":"store1","artifact_id":"F2"}],
   "inputs":[{"input_id":"I1","state":"delivered"}]},
  {"kind":"ack","execution_id":"E2"}
]
```

- `status` 仅报告 preparing、queued、running。无需准备时可跳过 preparing，直接拒绝时可直接 finished。状态只能向前，running 可更新 can_steer。实时展示的 `stream.type` 取 text 或 tool，工具阶段为 start 或 end，未知耗时或成败省略。
- `steer` 必须有目标、InputID 和非空文本。首版同轮最多一条待确认插话。`accepted` 只表示已受理，`delivered` 表示已投递给 Harness，`rejected` 明确未送达，`unknown` 表示无法证明。目标已结束、不支持或缓冲已满要拒绝并说明。终态 `inputs` 汇总本轮所有已受理或已拒绝的已知结论，不能留 accepted。终态后才到的插话单独拒绝。
- `finished` 必带 ID、outcome 和 text，正文可为空。outcome 为 completed、failed、cancelled 或 rejected。失败和拒绝须给出 error，后者只用于确认尚未启动。已开始而结果无法判断由 Server 挂起核实，不伪造失败。实际配置、用量、耗时、原生 ID、产物和插话列表按可得性携带。最终正文始终可独立展示。终态 ACK 只确认 Server 已保存结果。
- 所有 `error` 采用 `{"code":"...","message":"..."}`，只包含可公开的原因。未知报文、身份错配或缺少关联 ID 时断开并对账。可识别的单项无效请求只拒绝该项。同 ID 不同业务内容属于协议冲突，保留原工作，断开并核对，不生成第二份终态。

#### 停止和拒绝

```json
[
  {"kind":"interrupt","execution_id":"E3"},
  {"kind":"control_result","execution_id":"E3","op":"interrupt","state":"accepted"},
  {"kind":"finished","execution_id":"E3","outcome":"cancelled","text":"已检查第一章"},
  {"kind":"ack","execution_id":"E3"},
  {"kind":"control_result","execution_id":"E3","op":"steer","input_id":"I2","state":"rejected","error":{"code":"turn_closed","message":"目标轮次已结束"}},
  {"kind":"finished","execution_id":"E4","outcome":"rejected","text":"","error":{"code":"invalid_snapshot","message":"目标执行机未开放该工具"}},
  {"kind":"ack","execution_id":"E4"}
]
```

interrupt 按 ExecutionID 幂等。收到 accepted 后显示停止中，实际结局以 finished 为准，正常完成可能先到。若目标不存在或当前无法安全中断，明确返回 rejected 和原因。停止意图须先保存，已经受理的停止不能因连接中断消失。停止全部由 Server 逐项执行，不新增组协议。

#### 同实例重连

```json
[
  {"kind":"register","runtime_id":"dev","instance_id":"boot1","mode":"resume",
   "harnesses":[{"harness":"code-a","adapter":"codex","queue_limit":64,"max_concurrency":3}],
   "active":[{"execution_id":"E6","harness":"code-a","state":"queued"},
             {"execution_id":"E7","harness":"code-a","state":"running","can_steer":true,
              "inputs":[{"input_id":"I7","state":"delivered"}]}],
   "unacked":["E8"]},
  {"kind":"sync","decision":"accept","interrupt":["E6"]},
  {"kind":"finished","execution_id":"E8","outcome":"completed","text":"已完成检查"},
  {"kind":"ack","execution_id":"E8"},
  {"kind":"finished","execution_id":"E6","outcome":"cancelled","text":""},
  {"kind":"ack","execution_id":"E6"}
]
```

E7 继续运行，I7 不再投递。E6 在本地恢复调度前即从等待队列移除。E8 即使此前 ACK 已发过也可再次确认。注册清单必须完整，不能截断后把缺项当作未接收。过大时应明确失败并保持暂停，首版需验证可支持的最大在途数。

**评审建议 · 防止重放。** 对账后只重建仍然需要发送的消息，禁止直接重放旧连接的发送缓冲。相同执行正在等待或运行时返回当前状态，已有结果则重发原结果。ACK 后 Server 不再向该实例发起该 ID 的执行。Runtime 只保留必要的已确认 ID 用于拒绝重复启动，可在旧连接彻底隔离且新连接对账完毕后回收。未确认的结果和控制结论禁止随连接释放。积压接近本地容量时暂停接收新工作，优先发送回执并为在途执行预留空间。

**连接内顺序与背压。** 每端一个读循环和一个有序写循环。读取只做校验、登记和路由，禁止等待附件、进程、持久化或满载的单池队列。状态和控制按每轮因果顺序写出，预留控制与终态容量。临时流可合并或丢弃。满载超出可接收范围时，对确未入队的执行明确返回 rejected。可靠消息无法登记时主动断开对账，不静默丢弃，不在锁内等待网络。

## 6. Context 与采集

| 数据 | 由谁维护 | 可以回答的问题 |
| --- | --- | --- |
| Context | Server 根据消息、可见范围、投递和已读进度组织 | 谁向谁说了什么？插话是否送达？换工具后本轮应交接哪些对话？ |
| Record | Runtime 采集并直接写入 Record Store | Harness 收到了什么？工具做了什么？执行返回了什么？ |
| Knowledge | 获授权的知识系统解析和核验 | 哪些知识和工作方法在什么条件下有效？ |

Context 是协作数据的视图。未下发就撤回的消息只留在协作侧。关闭采集或存储暂不可用时，Server 仍能组织对话、执行、交接和恢复。切换原生会话时按权限传递相关对话，默认不带历史工具日志。知识分析独立读取获授权的数据，分析结论与原始记录分开保存。

**交接规则。** 原生会话可用时，只发新增的有效输入。更换模型、Harness 或机器时先核对原生会话能否安全续用。无法续用则 Server 按 Session 和 Agent 的可见范围重建输入，包含明确交接、已送达插话、有效附件引用和已确认的结果。过滤已撤回、未送达及无权读取的内容。没有必需文件时提示补充，不能靠旧工具日志补齐。上下文只在需要时组装，避免把全量消息和知识目录常驻在系统指令里。

### 输入、输出和最终结果

- 执行逻辑使用标准输入、固定可枚举的输出类型及对应字段。输出包括文本增量、完整文本、工具调用、工具结果、文件和错误，调用返回本轮结果。未知原生内容仅在采集路径按授权保留，执行逻辑不依赖解析原始 JSON。
- Stream 提供临时展示。Record 默认保留完整文本段，避免逐个增量重复落盘。中断时保留已观察的部分内容并注明中断。文本段跨越工具调用或插话时需保留边界，不能把前文移到插话之后。
- 启用采集时每次执行结束仅记录一次最终结果，包含可确认的实际 Harness、模型、思考强度、用量、耗时和结束原因。未暴露的信息保持未知，不拿请求值填充，也不额外调用 CLI 探测。异常退出丢失尾部时标记完整性未知。
- 初始化握手、进程调度和心跳留在运行日志中。影响本轮的错误需要可见。凭据、环境变量和未授权的原始内容不得落盘。原生内容与本地组装内容应能区分。

### 在 Adapter 内采集

Runtime 在调用 Adapter 时按 Execution 创建一个 Recorder，通过本轮调用传给 Adapter。各 Adapter 在提交实际输入、确认插话、解析原生输出时调用它。Recorder 过滤内容、分配帧号、选择元数据并逐帧交给 Store。进程和原生会话可以复用，Recorder 随本轮结束而结束。

### 按执行注入采集接口

没有调用 Harness 的撤回、准备失败和排队取消只保留协作状态，无需合成输入输出。首版使用 Go 接口和构造函数注入。各 Adapter 只调用本轮的采集函数。Runtime 负责初始化、收尾和替换采集实现。存储介质通过第 3 节的写入接口单独替换。

```go
type Capture func(direction Direction, data json.RawMessage)

type Recorder interface {
    Observe(direction Direction, data json.RawMessage)
    Finish(result Result)
}

// 每轮绑定一个流。实现由 Store 提供，返回时不等待远端持久化。
type RecordWriter interface {
    Append(frame Record)
    Seal(lastID RecordID)
}

type NewRecorder func(streamID string, meta RecordMeta, writer RecordWriter) Recorder
```

1. Runtime 通过注入的工厂为每次进入 Adapter 的执行创建一个 Recorder，只把绑定到该实例的 `rec.Observe` 作为 `Execute` 的可选 `Capture` 参数传入。关闭采集时可以注入空实现。常驻进程不持有可随意覆盖的全局 Recorder。
2. Adapter 按本轮实际输入和输出的先后触发回调。先确认归属，再发布已授权的内容。若存在并发读写，在本轮统一确定观察顺序。异步排队前复制会复用的读缓冲区。采集路径不等待磁盘或网络。
3. 正常完成、失败和中断统一由本轮调用方执行一次 `Finish`。先收齐本轮回调，再追加唯一的终态帧并封闭本轮。Adapter 已捕获的原生结果交给收尾逻辑合并，避免重复记账。Recorder 将末帧的完整 ID 传给 Seal，Store 自行完成异步写入。Seal 仅结束该流的追加，不代表持久化成功。
4. 常驻进程有原生轮次标识时据此路由。缺少标识时，确认上一轮输出已经结束后才复用。无法确定边界时放弃复用，防止迟到输出被记入下一轮。封闭后的回调不得写入其他轮次。
5. 采集错误由 Recorder 报告，写入错误和持久化缺口由 Store 报告。标准 HarnessOutput 只承载执行消费者需要的类型与数据，默认不为采集增加 Raw 字段。Data 中的 format 区分 native 与 adapter，原生类型和版本由对应解析器读取。默认仅保留允许字段，先过滤敏感值再进入缓冲区。无法安全保留时仅记录脱敏摘要和缺失原因。

### 工具进度与原始数据

| 去向 | 默认传递的内容 | 可靠性 |
| --- | --- | --- |
| Runtime → Server → Web | Stream 提供工具名、阶段，能确认时附调用标识、耗时和成败 | 可合并，允许丢失，不逐条确认，不进入后续 Prompt |
| Record Store | 获授权且脱敏后的调用参数、结果、原生标识及观测时刻 | 按 Record 写入策略重试，历史详情按权限查询 |
| Server 执行控制 | 控制回执、实际影响执行的失败、最终结果 | 走可靠的控制或结果通路，不依赖临时进度 |

实时进度默认省略完整命令、原始参数、工具输出和文件正文。仅有结束通知时，不能推断成功或精确耗时。即使关闭采集，Web 仍能看到实时进度。没有接入 Record Store 查询时，Web 只能提供已收到的摘要和执行结果。

## 7. Artifact 与存储直连

**已确定的方向。** Web 和 Runtime 直接访问 Artifact Store 和 Record Store。Loom Server 登记存储服务，管理会话中的引用、权限和交付状态。就文件和记录而言，Server 只流转元数据。普通消息、执行控制、实时进展和最终结果仍按第 5 节传递。

| 调用方 | Artifact Store | Record Store |
| --- | --- | --- |
| Web | 上传用户文件、发起 URL 转存、预览和下载 | 按权限直接查询历史记录 |
| Runtime | 读取本轮输入，管理本机临时副本 | Store 客户端批量追加并处理确认 |
| 发布 MCP | 读取获准的本地文件并直传 Storage | 无需访问 |
| 知识分析 | 按授权读取引用的文件快照 | 按来源解析授权范围内的执行轨迹 |

### 存储发现与访问（建议）

- Web 初始化、Runtime 注册时取得各自可访问的服务地址和配置版本，缓存复用。配置有变化时通知刷新，重连时核对版本。每个客户端必须能访问为它提供的地址。浏览器与执行机可使用不同入口指向同一存储。
- 服务地址与权限分开。登录或注册时可一并取得限定范围的短期凭据，在有效范围内复用。到期续期，访问范围变化时更新授权。存储服务逐次校验访问权限，不必每次传输都向 Server 查询地址。浏览器不持有存储管理密钥，Record 读取按可见范围裁剪。
- 独立的 loom-storage 首版使用本地文件，为 Artifact 和 Record 分别提供 HTTP 接口。两者可共用服务入口与认证，各自维护配额和数据保留策略。
- 引用建议保存稳定的存储标识和 ArtifactID，文件名、媒体类型和大小供展示。临时访问 URL 按需生成，不写进历史记录。Server 绑定引用前校验对象已就绪且调用方有权分享。

### 输入与交付（流程草案）

| 来源 | 文件通路 | 交付条件 |
| --- | --- | --- |
| 用户电脑上的文件 | 用户选择文件，浏览器直接上传到 Artifact Store | 存储确认后，Web 把引用附到消息 |
| 用户作为附件提交的外部 URL | Web 请求 Artifact Store 导入一次，成功后固定文件快照。普通对话链接不自动抓取 | 转存失败时告知用户，可改用本地上传 |
| 执行机工作目录中的文件 | Harness 调用 Loom 下发的发布 MCP。工具校验授权路径并直传 Storage | Storage 返回稳定的文件引用。Server 只登记已确认的交付元数据 |

同一图片分派给五名助手只转存一次，各执行引用同一个 ArtifactID。Runtime 可为支持 URL 且可访问存储的 Harness 获取临时读取地址，其他情况下载到本机。快照可用期间，即使外链变化也沿用已转存内容。普通工作区文件留在执行机，发布时固定内容，更新版本使用新引用。

首版不额外设置附件下载并发上限。Server 的下发窗口限制每个 Harness 已提交且尚未确认出队的执行数，单次执行可能有多份附件，因此窗口不等于下载数或总字节数上限。准备输入期间占等待名额，可请求终止，不可撤回，不占用 Harness 并发。输入就绪后参与调度。正式引用只指向 Storage 已确认的对象。文件失效时明确提示补充附件。

URL 导入只允许获准的来源和目标地址，限制大小与耗时，默认不自动跟随重定向。导入服务不继承用户的浏览器凭据。安全设计参考 [OWASP 的 URL 获取防护建议](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)和[逐次授权检查](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。

### Loom 下发 MCP，Harness 按标准路径装载

1. Server 在每轮执行快照中下发 MCP 声明，包含受信的包或服务引用、版本和开放工具。执行机按本地策略验证来源、工作目录与授权。凭据按范围提供，不能把任务正文作为安装命令执行。
2. Adapter 沿用 Harness 的标准 MCP 配置和启动流程。发布工作区文件时，工具须能读取执行机上被授权的路径。可由 Harness 启动本地 stdio MCP。远程服务仅收到路径字符串时无法据此读取执行机文件。
3. MCP 直接将文件上传到 Storage 并取得引用。Runtime 不内置发布工具，不解析工具正文来识别产物，也不扫描工作目录。复用进程前须确认本轮工具配置和权限仍匹配，禁止沿用上一轮的交付归属。
4. **已确定的交付方式。** 发布 MCP 仅在 Storage 确认写入后返回结构化的 `ArtifactID`。使用本次发布工具配置中的存储标识。MCP 无需知道 ExecutionID 或 SessionID，Server 无需预分配上传分组。
5. Adapter 通过原生会话、轮次和工具调用关联，将已确认的发布结果归入对应 Execution 的回执。只接受指定发布工具的结构化结果，无需解析模型正文或依赖 Record。并发执行时禁止按进程当前轮次或回执到达顺序猜测。若 Harness 无法可靠关联工具结果，须明确标示此交付能力不可用。
6. Server 在交付可用前校验文件状态和分享权限，按 ExecutionID、存储标识和 ArtifactID 去重登记。Runtime 已取得引用而 Server 暂时离线时，沿用执行回执补传。若文件已写入但工具结果在 Adapter 取得引用前丢失，Loom 无法自动找回该次交付。已观察到的发布调用缺少结果时提示交付未确认，不自动重新上传。未关联文件仍按 Storage 的 LRU 策略回收。

### 文件失效与容量回收

Storage 独立维护两类配额。达到容量阈值决定**何时回收**，各自的淘汰规则决定**先回收谁**。首版所有正式 Artifact 都参加 LRU，不提供 Pin。

| 数据 | 回收单位 | 优先级 | 不受影响的内容 |
| --- | --- | --- | --- |
| Artifact | 单个文件 | 最近一次实际读取时间最早的文件优先 | 消息和 Record 中的引用、工作区原件 |
| Record | 同一个 Session 的全部执行记录和对应索引 | 最老的可回收 Session 优先 | Server 中的会话、对话、执行状态和其他会话的轨迹 |

#### 水位与配额（建议）

- 高水位 `high_watermark` 决定何时启动。已用容量加上预留写入量达到高水位时开始回收。
- 低水位 `low_watermark` 决定何时停止。目标是让预计占用降到低水位或以下，为后续写入留出余量，避免刚释放少量空间就再次触发。
- 容量上限是硬边界。低水位是目标，整文件或整组回收可能低于目标。没有可回收对象时，仍可在剩余配额内写入。超过配额的单次写入先拒绝。

例如配额 100 GiB，高水位 90%，低水位 80%。已用 88 GiB，另有 4 GiB 待写入，预计占用 92 GiB。此时目标回收 12 GiB，写入完成后约占 80 GiB。90% 和 80% 是示例值。

#### Artifact 回收

新文件以写入完成时间作为初始访问时间。实际读取内容才刷新访问时间，查元数据、展示引用、列目录均不刷新。跳过传输中的文件，未完成上传单独超时清理。会话、Record 或知识引用均不自动延长文件寿命。

Storage 可能存放唯一副本。回收后 Web 在原引用处显示文件已失效。新执行需要失效文件时提示用户重新提供，不静默抓取可能已变化的原始 URL。重新发布产生新引用。

#### Record 回收

“最老”按 Session 创建时间升序确定，读取轨迹不改变优先级。一个创建很早、刚刚又用过的会话，在本轮记录写完后仍可能优先被回收。

建议将分组和排序依据放在存储写入范围中。Loom 为同一 Session 的所有执行提供一致的分组键和创建时间，Runtime 透传给 Record Writer。Storage 仅根据通用的键与时间处理，无需解析 RecordMeta 或查询 Loom 的业务数据。同组且授权一致的多轮记录可以合批。Storage 解析各条 ID 来判断流是否仍活跃。

多个 Runtime 写入同一组时，任一写入方仍在执行或补传都应保护整组，不能只看此刻是否正在写磁盘。活跃流的续期和迟到写入按第 3 节规则验证。整组回收后保留历史缺口提示，用户在原会话继续工作时，新记录不得被误认为完整历史。跨会话链接指向已回收的来源时显示来源已失效。

### Runtime 本地副本

这里的 Runtime Cache 仅指执行机下载的附件副本。支持直接读取授权 URL 的 Harness 可省去下载。仅接受本地文件的 Harness 由 Runtime 准备可用路径。若同机多个执行需要同一附件，可在校验访问权限后按存储标识和 ArtifactID 复用下载。

首版按需准备临时文件，保护执行中及原生会话仍需要的路径，不额外建设持久缓存服务。回收本地副本不删除 Storage 原件。新请求不能通过旧缓存绕过存储失效或权限变更。Harness 进程池、原生会话恢复和 Record 待写缓冲均独立管理。

### 文件协议

**评审建议。** 地址按 storage_id 解析。Web 和 Runtime 使用各自的授权，Storage 按对象、动作与有效范围校验。示例省略请求头中的凭据。文件内容不嵌入 execute、finished 或 Record。

| HTTP 请求 | 请求体与返回值 |
| --- | --- |
| `POST /v1/artifacts` | multipart 的 file 字段，Web 上传本地文件或 MCP 发布产物。完成持久化后返回 201 与下方对象。 |
| `POST /v1/artifacts/import` | `{"url":"https://files.example/guide.pdf"}`，Storage 完成转存后返回相同结构。 |
| `GET /v1/artifacts/F2` | 返回元数据，用于确认可见性、状态与引用。只查元数据不刷新 LRU。 |
| `GET /v1/artifacts/F2/content` | 返回内容，支持按需读取。原生接口可安全访问时传限定范围和期限的读取 URL，否则 Runtime 下载后传本地路径。 |
| `POST /v1/artifacts/F2/access` | 请求临时读取地址，返回 url 和 expires_at。访问到期重新申请，文件已回收则不能续期。 |

```json
{"storage_id":"store1","artifact_id":"F2","name":"report.txt","media_type":"text/plain","size":2048,"state":"ready"}
```

`publish_file` 的 MCP 工具参数与返回值如下。协议外壳由原生 MCP 实现提供。工具按当前执行的工作目录和授权解析路径，返回已保存对象的稳定引用。

```json
[
  {"name":"publish_file","arguments":{"path":"out/report.txt"}},
  {"structuredContent":{"artifact_id":"F2"},"isError":false}
]
```

共享 HTTP 错误采用 error 对象。400 表示输入无效，401 或 403 表示凭据或授权问题，404 表示不可查，410 表示已确认回收，413 表示单项超限，507 表示当前配额不足。授权已失效不能按网络错误无限重试。上传成功但回执未知时不得把同名文件当成同一对象。

**评审建议。** Server 保存完执行结果和文件引用即可 ACK。Storage 暂不可用时标记文件待核实，恢复后独立校验，再允许共享和依赖该文件的下游执行。文件失效须有独立结论，不能把已完成的 Harness 执行改回运行中。

## 8. Harness 发现与调度

### 原生能力发现与进程复用

**已明确的方向。** 按需启动，优先保留队列中即将用到的会话和进程。只有一段连续对话时，即使并发上限为五，也只需要一个兼容进程。Runtime 只对已启用的 Harness 做原生能力发现，用户仍可指定开放哪些 Harness。

探测使用对应的命令、启动环境和账号。模型、思考强度和输入模态只采用原生返回值。缺失字段显示未知，探测失败允许重试，禁止通过读取缓存文件或手填列表补齐。插话、软中断和动态配置等操作还须当前适配器已实现且当前进程可用。启动时查询，重连上报本实例已知结果，支持手动刷新，发现过程不发送用户 Prompt。

#### 并发执行与会话驻留（建议）

每个 Harness 配置实例只给用户一个并发参数 `max_concurrency`，表示最多同时在执行的轮数。一个 Native Session 同时只执行一轮普通请求，插话并入当前 Execution。同一 Loom Session 内不同 Agent 可各有独立的 Native Session。首次执行尚未取得原生 ID 时，依然要在启动前计入并发。等待输入准备、排队和空闲驻留不占执行名额，中断中的执行到确认结束才释放。

| 度量 | 如何变化 |
| --- | --- |
| 同时执行的轮数 | Scheduler 在派发前预留，结束或启动失败后释放，不得越过并发上限 |
| 已加载的原生会话数 | 包含执行中和空闲的会话，受原生限制、资源压力和空闲回收策略影响 |
| 实际进程数 | 由 Adapter 根据原生并发能力、配置兼容性和隔离要求按需决定 |

五个不同原生会话同时请求执行，若一个进程可安全并发五轮且配置兼容，复用一个进程即可。只能串行的进程即使能加载多个会话，也要有五个可用进程才能同时执行五轮。一个进程若最多并发两轮，在相同假设下需要三个。没有新请求时，按空闲超时释放资源，避免不同配置的空闲进程无限累积。并发上限不等同于内存预算。

| 组件 | 职责 |
| --- | --- |
| Scheduler | 持有唯一等待队列和并发计数。决定执行顺序，将原生会话的保留价值传给 Adapter |
| Adapter | 根据原生能力和当前资源评估复用收益，按选中批次分配资源，结合会话保留价值决定具体卸载或关闭对象 |
| Process | Adapter 内部对一个实际进程的封装。维护协议连接、原生会话和执行的对应关系，将输出、插话、中断和工具结果路由到正确的一轮 |

#### Scheduler 与 Adapter 的分工

每个 Harness 配置实例有一条等待队列和一个 Scheduler，各实例复用同一套调度算法。Server 决定请求交给哪个 Runtime 和 Harness，负责准入与控制。Scheduler 决定执行顺序，并告诉 Adapter 哪些原生会话值得保留。Adapter 管理本实例的原生资源，不另建任务队列。Scheduler 无需感知进程布局或理解原生协议。

通用逻辑由 Runtime 共享。Scheduler 维护等待时间、越过次数、权重、排序、补位和并发记账。进程启停与清理、耗时统计、按保留价值比较候选以及 Recorder 的生命周期也可提供公共实现。各 Adapter 只需明确该 Harness 能否并发、哪些配置可复用、哪些会话会随某项资源一起释放，以及如何通过原生协议执行和控制。单进程单会话的适配器只需检查空闲与配置兼容性，无需模拟多会话管理。

### 批量评分、分配与逐项执行（建议）

每个 Harness 配置由单个调度循环串行决定资源归属。只有真正的执行并发运行。批量只用于看全候选和匹配资源，批内没有共同完成条件。队列持有可按 ID 查找和移除的条目，通道只用于通知或短暂转交。

| 操作 | 调用方与返回值 | 约束 |
| --- | --- | --- |
| `Score(candidates)` | Adapter 按 Execution 返回可执行性及预计节省的时间 | 仅读取本地状态，不等待原生 I/O |
| 选择 Top K | Scheduler 计算总分，按总分降序、Worker 首次接收顺序升序选择 | 同分先到先执行，未选中的请求留在唯一队列 |
| 本地资源分配 | Adapter 根据选中顺序和会话保留价值，在启动 goroutine 前标记资源归属 | 同一份独占资源只能分配一次，支持并发的进程可按原生容量共享 |
| `Execute(ctx, assignment)` | 每项已分配资源的工作在自己的 goroutine 中阻塞执行，结束后单独通知 Scheduler | 立即释放本项并发名额并尝试补位，不等待其他项 |

1. **按需触发。** 只有已满足[顺序约束](#顺序执行的准入)的请求可参与评分。请求就绪、执行结束、终止释放名额或资源变为可用时重新调度。令 `K = max(0, max_concurrency - running - reserved)`。已在本地分配、尚未进入执行的请求只计入 reserved，转入 running 时不重复计数。K 为零时等待，有空位时立即调度。
2. **统一排序。** 建议采用 `priority = wait + bypass_count × compensation + min(cap, reuse_weight × saved_time)`。各加数均为时长。复用权重默认 1，设为 0 时关闭复用加分，仍可实际复用资源。只有同一队列中原本可执行、确实被后到请求越过且未获本批名额的请求才获得补偿。建议每批最多记一次。暂不可用、永久不支持和零收益分别处理。
3. **按顺序分配。** 先保护整批直接命中的会话。Scheduler 将其余排队会话的保留价值提供给 Adapter，仅用于回收。打分相同只影响先后，能否同时执行取决于原生容量。例如两个独立会话都能用同一串行进程，先到者取得它，后一项可改用另一兼容进程或按需新建。若无可用资源则留队并保留原就绪时间，调度器可继续检查后面的候选。资源不足时等待变化通知。分配在本地串行完成，无需多个 goroutine 抢占、失败重排或额外的网络预留协议。
4. **逐项执行。** Runtime 收到已提交的执行后按本地资源情况直接调度。终止、拒绝、启动失败时及时释放对应名额。已提交给 Harness 的执行结果未知时不自动重发。每项独立中断、回传和确认。禁止在调度循环中等待整批任务结束。需要等待全部结果的业务汇总留给 Server，不占 Runtime 执行名额。

例如可用名额为二，A、B、C 的等待与补偿合计分别为 9、8、7 秒，Adapter 预计分别可节省 0、0、3 秒。权重为 1 且上限至少为 3 秒时，Scheduler 选择 C、A，B 仅贡献会话保留价值。C 先结束就可调度 B，无需等待 A。若权重为 0，Scheduler 首轮选择 A、B。

### 资源回收（建议）

并发上限决定能同时执行几轮。原生资源不足、配置不兼容或空闲超时才可能触发回收。按需分配，能直接加载会话时不必卸载其他会话。只释放满足本次缺口所需的资源。

- 保护所有运行中、已预留和本批即将直接复用的资源。只有确实需要替换时，才从其余空闲资源中选择。
- 有多个候选时，优先选择没有等待需求的会话，再选择保留价值最低的会话。价值相同时选择空闲最久者，便于复现和测试。
- 能单独卸载会话时优先保留进程，确保需要的历史仍可恢复。必须关闭整个进程时，排除含受保护会话的进程，其余按将失去的最高会话保留价值比较。共享进程的中断与输出必须隔离，进程异常退出后逐项核对受影响的执行。
- 若已加载目标会话与本轮配置不兼容，Adapter 按配置生效范围选择恢复或另启进程，禁止复用旧权限。

以下例子假设原生资源恰好能保留五个独立会话 A 至 E，可以逐个替换，每个新会话需要一份驻留空间。这个假设只用于说明回收规则。

| 已在运行 | 本批按优先级选中 | 需要回收的对象 |
| --- | --- | --- |
| 无 | F | 只释放一个，按 A 至 E 的保留价值选择 |
| A、B | F、D | 保护 A、B、D，只需在 C、E 之间选一个 |
| 无 | F、A、B、C、D | 先保护 A 至 D，只能释放 E |
| 无 | F、G、A、B、C | 保护 A 至 C，需释放 D、E |
| 无 | A、B、C、D、E | 全部命中，无需回收 |

**动态配置。** 逐项检查模型、思考强度、目录、指令、Skill 与 MCP。新配置只对后续提交生效。能在相应作用域内安全切换并确认的就切换，换进程才能生效的就按需重启并尝试恢复。原生会话不兼容时由 Server 交接可见对话。无法满足的必需能力明确报错，禁止沿用已撤销的授权。每轮的 Recorder 和结果必须独立。

### Adapter 本地契约

**评审建议。** 以下是进程内接口草图。协议层不传 Go 回调、锁、进程句柄或保留分数。

```go
type Adapter interface {
    Discover(ctx context.Context) (Inventory, error)
    Score(candidates []Candidate) []Estimate
    Assign(ranked []Candidate, limit int, keep map[string]time.Duration) []Assignment
    Execute(ctx context.Context, job Assignment, input TurnInput, emit func(Output), capture Capture) (Result, error)
    Steer(ctx context.Context, executionID, inputID, text string) (Delivery, error)
    Interrupt(ctx context.Context, executionID string) error
    Release(job Assignment)
    Reap(ctx context.Context, idle time.Duration) error
}
```

- Candidate 含本轮标识、配置与可选原生会话。Estimate 按执行返回可执行性、预计节省时长和不可用原因。Scheduler 只把已排序的可行候选传给 Assign，由它在资源允许时依次匹配，最多取 K。保留价值按同一原生会话的最高候选总分计算。无原生 ID 时不得把两个空值当同一会话。
- Score、Assign、Release 只改本地状态。每项分配在所有退出路径释放一次。进程创建、关闭、输入和等待均在调度循环之外。中断与插话按执行路由，禁止调用方持有调度锁等待原生 I/O。每个池只管理自身资源，连接层不在持锁时跨池调用。
- TurnInput 承载本轮已组装指令、输入、准备完成的附件和续接信息。Output 使用固定 kind 与对应字段。`text_delta(delta)`、`text(text)`、`tool_call(name,call_id?)`、`tool_result(call_id?,ok?,duration_ms?)`、`artifact(ref)`、`error(code,message)`。不能标准化的原生数据只按授权交给 Capture。最终 Result 经 Execute 返回一次，含最终正文、实际配置、用量、原生 ID 和已确认的产物。不能将最后一个增量当作最终结果。
- 优雅退出先用 Harness 原生中断或关闭会话，再关闭空闲进程，超时才终止进程组并等待回收。共享进程仍有其他轮时禁止为单轮强杀整个进程，无法隔离则禁用该共享模式。父进程异常退出后检查子进程与管道是否释放。

**首版参数建议。** 启动耗时按同一配置从冷启动到原生就绪计时，成功样本进入 EWMA，首个样本直接作为初值，随后新样本权重 0.2。缺样本时预计节省为零。默认复用权重 1，复用加分上限 5 秒，每个被后到请求越过的批次补偿 1 秒。上限只限制复用收益，等待与补偿持续增加。空闲回收默认 10 分钟。以上是可调试的初始值，首版只向用户开放并发和空闲时长，不增加一组评分配置。

## 9. Web 工作台

首版沿用现有会话列表、对话区、助手设置、资源库与机器、执行详情。用列表、表单和折叠详情覆盖操作。协作轨迹和执行回放从同一条分工进入，暂不做独立回放页面、关系图编辑器或按时间自动播放。

### 操作入口

| 入口 | 可完成的操作 |
| --- | --- |
| 会话列表与会话设置 | 登录和退出，按状态或标签筛选，新建、恢复、重命名、导出和确认删除。管理子会话、负责人、目标、验收条件和工作流。查看交付、关闭、追问，验收后发布经验、技能或工作流。 |
| 助手与成员 | 查找、创建、邀请和移除助手，设置默认回答者、标签、职责、工作目录、知识、Skill、MCP、创建权限和人数及委派限制。按助手查看参与的会话。 |
| 执行设置 | 依次选择执行机、Harness、模型、思考强度。使用原生发现结果，可刷新，未知能力明确提示。修改只影响尚未提交的工作。 |
| 资源库与机器 | 检索和维护知识索引、规则、技能、工作流与工具，查看来源、适用范围及冲突。管理机器名称，查看在线状态、开放的 Harness、并发、排队与空闲情况，设置并发上限和空闲回收时间。执行机本地决定开放哪些 Harness。 |
| 消息输入区 | 普通发送、单人或多人 @ 分工，选择本地附件或显式导入外部链接。文件就绪后发送，失败可重试或移除。插话须选定支持该操作的当前执行，显示投递结果，不自动改发普通消息。 |
| 消息与分工 | 每条消息列出各助手的状态、等待原因、输出和结果。普通消息首次提交前可整条撤回。可单独停止一项或全部停止，按实际回执更新状态。支持核对未知结果后继续。交付文件可按权限预览、下载，失效时可重新提供。 |
| 分工详情 | 核对本轮输入、插话、提交快照、实际模型与思考强度、耗时、用量、错误和交付。实际值缺失时标明未知。可进入关联分工、原会话或本轮回放。 |

### 实时进展、协作轨迹与历史回放

1. **实时进展。** 按第 5 节状态分别展示每项分工。运行中显示流式文本和可公开的工具摘要。刷新或重连后从 Server 恢复会话和各轮状态，按 ExecutionID 更新原条目。最终回复替换临时文本，迟到的增量不覆盖终态。
2. **协作轨迹。** 可按助手筛选收发消息。展开分工可查看 Server 维护的直接来源和去向，标明委派、交接、汇总或延续。允许多来源和跨会话跳转，逐项校验权限。第 2 节中从 E5 可分别进入 E3 和 E4，再从 E4 找到 E2。并行分支不按时间推断依赖。
3. **本轮回放。** 用户展开回放时，Web 才按权限直查 Record Store。按 ExecutionID 分页读取，按完整 ID 去重，按流内数值 Seq 展示实际输入、已送达的插话、可见工具调用和输出。支持逐条前后查看、展开详情和加载更多。回放只读，不调用 Harness，不重发消息或执行工具，不向后续上下文添加记录。
4. **缺失与权限。** 已知缺帧时在原位标出缺口。无法核实尾帧时标为完整性未知，不能从执行成功推断记录完整。按可确认的情况区分未采集、暂不可用、已回收和无权查看，不泄露无权读取的内容。存储异常不阻塞普通对话，文件与记录的可用性分别展示。

### Web 侧操作协议

**评审建议。** Web 路由只属 Server。复用会话、助手和资源设置的操作，为执行控制提供以下最小约定。示例路径未要求保留现有接口别名。用户身份从登录态取得，每次读写都按会话和目标执行校验权限。

| 操作 | 请求与响应 |
| --- | --- |
| 普通发送 | `POST /v1/sessions/S1/messages`，提交下方第一个对象，返回第二个对象。相同消息 ID 的重复提交返回同一分工，不重复调度。 |
| 整条撤回 | `POST /v1/sessions/S1/messages/M1/withdraw`，成功返回 withdrawn。已提交返回 409 与当前状态。 |
| 插话 | `POST /v1/executions/E1/steer`，提交 `{"input_id":"I1","text":"只查文档"}`。202 表示已登记，最终投递结论见执行详情。 |
| 停止 | `POST /v1/executions/E1/interrupt`，返回当前停止状态或已知终态。pending 在 Server 处理。 |
| 刷新与追溯 | `GET /v1/sessions/S1` 返回消息、各项执行状态与结果。`GET /v1/executions/E1` 返回详情、可见来源和去向、文件引用及回放范围。 |
| 临时进展 | `GET /v1/sessions/S1/events` 可用单向事件流传递状态更新与文本摘要。重连取最新会话，避免依赖完整增量历史。 |
| 存储入口 | `GET /v1/storage` 返回可访问的存储地址及版本，读取回放和文件时仅签发该用户该范围所需的临时访问权限。 |

```json
[
  {"message_id":"M1","text":"@A 检查文档\n@B 检查代码","attachments":[{"storage_id":"store1","artifact_id":"F1"}]},
  {"message_id":"M1","executions":[{"execution_id":"E1","agent_id":"A","state":"pending"},{"execution_id":"E2","agent_id":"B","state":"pending"}]}
]
```

普通消息 ID 只在 Web 和 Server 之间分组，Runtime 看不到消息分组。插话复用这次追加消息自身的稳定标识。界面可撤回、可插话等提示仅供展示，最终仍由操作处理方按当前状态裁决。

## 10. 验收场景

1. 同一常驻进程先后服务两轮，两轮从 1 独立编号，首帧元数据各出现一次，迟到输出不得串入下一轮。
2. 按第 1 节执行两轮，另加一次未送达和一次重复投递的插话。核对输入帧没有多记、两轮帧号各自连续、终态各出现一次。
3. 两台机器执行第 2 节的分支，乱序写入并重试同一记录，按执行还原顺序，从 E5 追溯到 E1 且排除无关执行。
4. 分别断开 Server、暂停 Store、终止 Runtime，核对执行回执、采集完整性和重复写入。关闭采集后正常对话与协作仍可用。
5. 切换模型或 Harness 后只交接有权查看的对话。确认未授权的原始数据不会出现在存储、回放及知识提取中。
6. 让两个 Adapter 使用同一个测试采集实现，验证插话、失败、中断和无采集四种路径。模拟旧轮迟到输出，确认新轮未收到旧内容。
7. 模拟含敏感参数的工具调用，检查离开 Runtime 的进度消息中没有命令正文，关闭采集后进度仍正常展示。
8. 过滤握手后初始输入提交失败，首条错误记录使用首帧元数据。模拟写入成功但确认丢失，重试后同一流的同一帧只保存一份。
9. 用户上传一个附件并同时分派给不同 Runtime，核对 Server 仅处理元数据、两端使用同一份内容、外部源变更不影响已转存的文件。
10. Adapter 收到发布工具返回的 ArtifactID 后、登记前中断 Server 连接。恢复后只交付一次，Web 可在授权范围内直接查看文件和记录。验证凭据到期、配置切换及拒绝越权读取。
11. 分别构建、启动三个服务，检查只依赖公开协议。两种 Harness 按标准路径加载同一发布工具，切换授权后不能复用旧权限或将文件交付到上一轮。
12. 用小配额模拟容量回收，验证冷文件先失效、查元数据不刷新访问时间、活跃传输和 Record 不受影响。旧消息显示失效，重发产生新引用。
13. Record 使用独立的小配额。让两个 Runtime 同时向最老的 Session 写入或补传，回收时先跳过该组。全部写完后按创建时间整组回收，核对原会话可继续对话，引用失效可见。
14. 检查三个 cmd 入口可分别构建，各服务没有跨目录导入其他服务的实现，api 不依赖服务实现。
15. 将并发上限设为五，一个原生会话连续执行只启动一个兼容进程。六个独立会话同时请求时最多执行五轮。分别模拟单进程并发、单进程串行、只能单会话的 Harness，验证空闲会话不占执行名额。
16. 一个进程加载两个原生会话，轮流执行并切换模型和工具权限。检查对话、插话、工具结果、文件归属和 Record 均不串轮。能力查询失败时不展示猜测的选项。
17. 五个会话共用一个进程，单独中断一轮并卸载对应会话。其他四轮继续执行，工具和输出不能串轮。模拟只能容纳五个会话的情况，验证先淘汰近期无请求的空闲会话。
18. 同一进程两轮并发发布同名文件，反转回执顺序，核对交付归属。模拟写入成功但工具结果丢失，验证不误报交付、不会按文件名猜测归属。
19. 同一条消息分派给 A、B。A 已开始，B 可在同进程并发。随后给 A 的下一条普通消息应留在 Server 且仍可撤回。让两个同分的独立请求匹配同一个串行进程，确认先到者先取得该资源、没有重复分配，后到者原等待时间保留。
20. 按第 8 节表格核对批次匹配与回收。将并发上限设为五，已有两项运行、一项预留时最多再预留两项。调换同批冷热请求顺序，验证不会提前回收本批即将复用的会话。
21. 用第 8 节的 A、B、C 样例验证权重为 0 和 1 的选择差异。模拟 A 长时间阻塞，C 先结束，验证 B 立即得到可用名额，A 的中断仍可送达，且 Adapter 没有另一条排队路径。
22. 在同一会话先后给 A 两条普通消息，再给 B 一条。核对接收顺序和 A 的下发顺序。B 独立时可以与第一轮并行，显式依赖 A 第二轮时必须等到结果可用。
23. 让 E2 的复用收益高于前序 E1，分别在同机和切换 Runtime 两种情况下核对 E1 终态保存前 E2 从未进入 Runtime 候选集。模拟取消未确认、终态保存失败、断线重启和重复回执，核对恢复后只推进一次。
24. 先并行执行 A、B，再由 C 汇总。让 B 先完成，检查 C 不会抢先执行，独立的其他会话仍能补位。
25. 并发上限为一，E1 运行、E2 排队时插入 M3，检查 E1 能接收 M3 且 E2 仍在等待。模拟用户切换 Runtime、E1 恰好结束或插话回执丢失，验证未确认输入不会串到 E2 或被自动重发。
26. 仅一个等待名额时，模拟附件准备、排队、运行、拒绝和重复状态。验证等待名额只释放一次。发送窗口满时仍可插话、终止和确认。
27. 对一条跨机器分工的消息并发发起撤回和首次提交，分别模拟提交前崩溃、提交后发送前崩溃、仅部分分工已提交。验证撤回成功则没有任何分工发出，否则拒绝整条撤回，重启也不改变决定。
28. E1、E2 已提交，E3 在 Server 等待。修改模型后提交 E3，让 E3 先于 E2 运行。验证仅 E3 使用新模型，给 E1 的插话仍沿用原配置。终态 ACK 丢失时核对消息、文件和后续工作只登记一次。
29. 同一轮先后主动发送两条内容相同的插话，中途丢失第一条回执。核对重试沿用原 InputID，第二次主动输入使用新 ID，回执不串轮。无法核实时不自动重投。
30. 多名 Agent 按 A、B、A 交错提交。重连对账后补发未收到的请求，验证仅凭该请求即可确定原配置。缺失或非法快照须被拒绝，空工具列表不得继承旧授权。
31. 仅通过 Web 配置两名助手、切换工作流、上传本地附件并导入外部链接。并行分工后对一项插话，停止另一项。刷新后核对每项的状态、回复和文件归属，再完成验收和知识发布。
32. 从第 2 节的 E5 打开两条来源，沿交接跨会话查看 E2，切换助手筛选。核对无关分工不混入，撤销权限后不能从链接读取受限内容。关闭 Record Store 后仍可查看有权访问的协作关系。
33. 分页回放时模拟乱序、重复、缺帧和尾帧未知。核对显示顺序、缺口和插话投递，确保前后翻阅不会触发执行。分别模拟文件过期、记录回收和存储中断，验证仍能继续对话。
34. 在准备附件、排队、执行和终态待确认时分别断网。让用户离线发出停止，重连时先应用停止，再开放新启动。对账清单生成期间让一项执行结束，验证状态与回执均不丢失。
35. 模拟实例 A 断线、B 接替、Server 重启、A 迟到恢复。确认旧实例不能重新启动排队工作，不把可能已执行的请求交给 B 重跑。
36. 并发写入同组两个流，模拟丢失末批、部分落盘、同流同帧内容冲突、尾帧先到与回收后迟到重试。验证缺口、冲突、失效和继续使用原会话的行为。
37. 压满一条 Harness 队列并持续发送文本，向另一条队列发送控制。验证插话明确受理或拒绝、停止可达、终态可补交，无跨池锁等待。
38. 在保存终态后、触发汇总前重启 Server。重放两份上游回执，确认只有一次汇总。单独中断 Storage，确认普通对话正常，依赖未核实文件的工作不会提前启动。
39. 用同一常驻进程先后写 E1 和 E2，两轮首帧均为 1。分别读取 E1-1 和 E2-1，验证跨流独立、重试幂等和按数值排序。终态后模拟 Store 短暂离线，确认补传无需重新创建 Recorder。
40. 同一 Harness 的两项独立工作中，第一项缓慢下载多个附件，第二项直接就绪。验证第二项先执行，准备中的第一项可取消，停止与下载完成竞态不重复入队、释放窗口或发送终态。断开 WebSocket 后独立验证 Scheduler 的排序和取消。
41. 对 exec-abc-2 和 exec-abc-10 做序列化与反序列化，验证流名和数值顺序。拒绝空前缀、零、前导零、非数字和溢出，精确区分 exec 与 exec-abc。
42. 将同组同授权的 E1、E2 交错合批，仅提交 E1 的末帧声明。验证两轮独立确认完整性、乱序补齐和重复提交。跨组或授权不一致时拆批，拒绝越权写入及冲突的末帧声明。

### 实施顺序与验证范围

- 先用内存执行端验证 Server 的顺序、撤回、提交、恢复和终态持久化，覆盖 22 至 30、34、35、38、40。
- 再用受控的模拟 Harness 验证独立调度、回收、输出隔离与控制，覆盖 6、7、15 至 21、37。对每个真实 Harness 单独验证原生发现、续接、并发、插话、停止与 MCP 结果归属，未验证的共享能力默认关闭。
- 完成记录和文件直连后验证 1 至 5、8 至 14、36、39、41、42。最后用两台执行机和浏览器走查 31 至 33，断网、进程崩溃与配额回收必须分别演练。

以上是目标验收计划。现有代码只用于定位风险。此前本机受控环境的观察保留如下，不能作为目标版本的验证结果。

**验证范围。** 本机 Codex CLI 0.178.0 的单个 app-server 使用隔离的临时目录和本机模拟模型服务。五个不同的临时 thread 发起 turn 后，模拟服务等收到五个请求才允许返回。只中断 A，其他四轮均完成。对 A 执行 thread/unsubscribe，收到 thread/closed 后用 thread/loaded/list 核对只剩另外四个。原生取消订阅后可能延迟卸载，不能立即把内存视为已释放。此测试未覆盖真实模型吞吐、持久会话恢复、MCP 权限隔离或 Loom 集成，不能据此断言等效于五个独立进程。其他 Harness 需独立验证。参考 [Codex App Server](https://developers.openai.com/codex/app-server/)。

## 11. 候选需求

保留首次提需和最近修改日期。最终评审时核对范围，再将通过的条目分别纳入产品需求和技术需求。

### 产品需求

| 需求 | 首次提需日期 | 修改日期 |
| --- | --- | --- |
| 用户能按顺序回看一次协作中的提问、分工、插话、工具调用及结果、最终回复和交付文件。 | 2026-12-24 | 2026-12-24 |
| 用户能在同一会话中区分独立问题，并从汇总结果追溯各分支的委派和结果交接，包括跨会话的分工。 | 2026-12-24 | 2026-12-24 |
| 获授权的用户可核对助手实际提交给编码工具的内容和工具返回的结果，评估所选知识和工作方法是否有效。 | 2026-12-24 | 2026-12-24 |
| 用户回看时能识别已知缺口和无法确认完整性的情况。 | 2026-12-24 | 2026-12-25 |
| 用户断线重连后不会看到重复步骤。 | 2026-12-24 | 2026-12-25 |
| 用户可逐步回看一项分工，查看历史不会再次触发任何操作。 | 2026-12-25 | 2026-12-25 |
| 助手在延续或切换对话时默认只接收有权查看的相关对话内容，不自动带入历史工具调用和执行日志。 | 2026-12-24 | 2026-12-24 |
| 获授权的知识分析人员或助手可以从交付结果追溯可见的操作与证据，核对哪些经验可以复用。 | 2026-12-24 | 2026-12-24 |
| 执行端升级或重启后，用户无需为原有助手重新选择该执行端。 | 2026-12-24 | 2026-12-24 |
| 服务短暂中断时，正在执行的工作可继续，恢复连接后用户能收到期间产生的结果。 | 2026-12-24 | 2026-12-24 |
| 执行端异常退出并恢复后，用户可在原会话中沿用已有对话继续提问。 | 2026-12-24 | 2026-12-24 |
| 用户可将电脑上的文件或外部链接指向的文件作为附件发送，附件有效期间查看和分派均使用提交时保存的同一份内容。 | 2026-12-25 | 2026-12-25 |
| 助手可以将指定产物交付给用户或其他获授权的助手，工作区内的其他文件保持私有。 | 2026-12-25 | 2026-12-25 |
| 附件失效后，用户仍可识别原文件，并在需要时重新提供文件。 | 2026-12-25 | 2026-12-25 |
| 所有分工均未提交时，用户可撤回整条消息。任一分工已提交后，用户能看到撤回已关闭，并可请求停止未结束的分工。 | 2026-12-25 | 2026-12-25 |

### 技术需求

| 需求 | 首次提需日期 | 修改日期 |
| --- | --- | --- |
| Server 的对话续接、协作调度和结果交付须能在关闭 Record 采集时独立运行。 | 2026-12-24 | 2026-12-24 |
| Runtime 须在每次 Execution 内统一记录 Harness 输入和输出的观测顺序，包括实际送达的插话。 | 2026-12-24 | 2026-12-24 |
| Loom 须按 Execution 提供可识别来源的首帧和后续帧元数据，Runtime 无需解析业务关系。 | 2026-12-24 | 2026-12-24 |
| Harness Adapter 须向执行逻辑提供固定可枚举的输出类型，原生格式变化由 Adapter 处理。 | 2026-12-24 | 2026-12-24 |
| Runtime 须可直接向可替换的 Record Store 批量追加记录，首版支持文件存储。 | 2026-12-24 | 2026-12-24 |
| 每条记录须以流标识和正整数序号组成 RecordID，对外编码为一个字符串。 | 2026-12-24 | 2026-12-25 |
| Record Store 须按 RecordID 去重，同一 ID 的不同内容不得覆盖原记录。 | 2026-12-24 | 2026-12-25 |
| 同组同授权的不同执行可合批写入，各执行的完整性须独立判断。 | 2026-12-25 | 2026-12-25 |
| 待写记录、组批和重试由 Store 管理，Recorder 只生成并提交每帧。 | 2026-12-25 | 2026-12-25 |
| Worker 负责 WebSocket 通信并调用 Prepare，Scheduler 只调度已就绪的执行。 | 2026-12-25 | 2026-12-25 |
| Harness Adapter 须允许按执行接入可替换的采集实现，同一常驻进程复用时各轮记录独立。 | 2026-12-25 | 2026-12-25 |
| Web 与 Runtime 须从 Loom 获取服务信息并直连 Artifact Store 和 Record Store，Server 只传递相关元数据。 | 2026-12-25 | 2026-12-25 |
| 三个服务的入口须集中在根目录 `cmd/` 下，共享协议和服务实现统一放在 `internal/` 下，各服务可独立构建和部署。 | 2026-12-25 | 2026-12-25 |
| 发布 MCP 须由 Loom 下发，通过 Harness 的标准 MCP 路径装载，Runtime 不内置发布工具。 | 2026-12-25 | 2026-12-25 |
| 发布 MCP 须返回 ArtifactID，并发执行时每个文件引用须能准确归属到发布它的那次执行。 | 2026-12-25 | 2026-12-25 |
| Storage 须独立决定文件的失效与回收，无需查询 Loom 的业务数据。 | 2026-12-25 | 2026-12-25 |
| Storage 首版须对所有已完成的 Artifact 统一采用 LRU 回收。 | 2026-12-25 | 2026-12-25 |
| Record 容量达到回收阈值时，须优先整组淘汰最老会话的执行记录。 | 2026-12-25 | 2026-12-25 |
| Runtime 首版仅通过已启用的 Harness 原生接口发现模型及其可选能力。 | 2026-12-25 | 2026-12-25 |
| 每个 Harness 配置可独立限制同时执行的轮数，空闲会话不占并发名额。 | 2026-12-25 | 2026-12-25 |
| 调度器须向适配器提供原生会话的保留价值，适配器分配和回收资源时须优先保留即将复用的会话与进程。 | 2026-12-25 | 2026-12-25 |
| Server 须在普通执行的顺序和结果依赖满足后才提交快照，Runtime 只对已提交的独立工作调度。 | 2026-12-25 | 2026-12-25 |
| Server 须在保存前序执行的终态后才确认结果并放行依赖该终态的后续执行。 | 2026-12-25 | 2026-12-25 |
| 插话和终止须指向目标执行，不得等待普通执行队列出现空位。 | 2026-12-25 | 2026-12-25 |
| Server 须在同一持久化操作中确定首次执行提交与消息撤回的互斥结果。 | 2026-12-25 | 2026-12-25 |
| 每条 execute 须携带提交时固定的完整配置快照，补发同一 Execution 时须沿用原快照。 | 2026-12-25 | 2026-12-25 |
