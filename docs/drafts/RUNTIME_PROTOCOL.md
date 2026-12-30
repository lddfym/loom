# Loom Server 与 Runtime 通信协议

**讨论稿 · 2026-12-28**　协议首版已实现。实际字段见[执行协议](../EXECUTION.md)，协作层的后续策略见第 10 节。

Runtime 主动连接 Server 的 `/v1/runtime`。一条 WebSocket 可以并行承载多轮交互，每帧传一个 JSON 对象。Server 组织投递和会话轨迹，Runtime 负责把输入交给 Harness 并回传实际结果。Server 无需了解进程复用，Runtime 无需解释群组、成员、点名、分工或等待条件。

## 1. 七种操作

| kind | 方向 | 用途 |
| --- | --- | --- |
| message | 双向 | input 提交或补充内容，delta 预览，output 完整回复 |
| status | Runtime → Server | 逐条报告输入状态，异常结束时报告失败或取消 |
| interrupt | Server → Runtime | 按 id 停止正在准备、排队或运行的交互 |
| ack | Server → Runtime | 确认终态已可靠保存，允许释放回执 |
| register | Runtime → Server | 注册身份与能力，重连时带回待核对的记录 |
| sync | Server → Runtime | 同步资源设置、存储入口及重连时待处理的停止指令 |
| inventory | Runtime → Server | 展示各 Harness 的当前负载，辅助判断延迟原因 |

Message 与 Control 是逻辑分类。报文按 kind 直接分派。下文的 JSONL 每行是一条独立报文，示例机器、模型和路径均为占位值。

## 2. 消息与编号

每个 message 必须携带 `id`、`type`、`index` 和 `content`。

- Server 为一次交互分配唯一 id，可直接沿用本次执行尝试的内部标识。初始输入、追加、增量输出和最终回复共用同一个 id。重传沿用原 id，重新执行使用新 id。
- 每个 id 的输入和输出分别从 0 连续编号。输出方向的 delta 与 output 共享编号。控制操作不占号。`(id, 方向, index)` 唯一定位一帧。同位置重发复用已有结果，内容、类型或配置冲突时报错。
- 同一条群消息可以给 A 追加为 R1 的输入 2，同时在 B 开启 R2 的输入 0。Server 保存原始消息和每份投递的映射。两个方向的编号不推导因果或交付，Harness 侧实际观测顺序由 Record 记录。
- `content` 是有序的文本和附件引用。文件经 Storage 直传，读授权单独传递。可选的 `record_meta` 透传给 Recorder。关闭采集不影响会话恢复。

| type | 位置 | 规则 |
| --- | --- | --- |
| input | index = 0 | 唯一能开启交互的帧。携带不可变 snapshot，可携带 native_session_id 续接原生会话。 |
| input | index > 0 | 追加输入，沿用本轮配置。不得更换模型、目录或原生会话。 |
| delta | 输出方向从 0 开始 | 仅供预览。预览缺帧时停止拼接，等待完整结果。 |
| output | 接在最后一帧 delta 后，无预览时为 0 | 含完整结果，覆盖预览。空数组表示成功但无正式回复。 |

**连续与独立。** 独立消息开启下一轮，后续连续消息仍可补充它。Server 按收件人的有序 Delivery.new_turn 决定是否允许接续，发送者可以不同。AI 默认新开，Trigger 固定新开。该属性不随协议下发。R1 正在执行、独立消息已排队等待 R2 时，新补充归 R2。Server 在提交前按投递顺序合并，保留作者提示、摘录、附件和原文边界。提交后追加由 Runtime 按实际进度处理，初始输入交给 Harness 前可以合入，之后使用原生插话。同一输入只能走一条路径。首版建议提交后只追加文本，带附件的补充完整保留到补充轮。

## 3. 逐条状态和最终确认

日常 status 必须带 `id` 和 `index`，指向一条输入。每个位置按实际经历的阶段报告，包含位置 0。无需再发送一份整轮进度，也不设累计交付位置。

| 输入状态 | 含义 |
| --- | --- |
| preparing | 正在准备工作目录或附件 |
| queued | 等待调度 |
| running | 所属工作已出队，占用执行资源，可能仍在启动 Harness |
| delivered | 这条输入已达到适配器可观测的交付点 |
| rejected | 明确未交付，例如当前轮已关闭追加 |
| unknown | 交付结果无法确认，需要核对 |

合并进初始输入的各条补充也分别报告 delivered。原生插话的交付证据取决于 Harness。当前 Codex 核对返回的轮次，Claude 确认目标 hook 响应已写出。两者都无法证明模型已理解要求。running 也不能证明输入已交付。

**收尾建议。** 每轮只产生一个终态。成功时用 output，一轮最多发布一条正式回复。整轮失败或取消时用不带 index 的 status，state 只允许 failed 或 cancelled。这个例外使已交付的输入可以保留 delivered，同时表达随后发生的执行失败。没有额外的 completed 帧。仅终态需要 Server ACK。

**下发窗口。** 新 id 首次提交时按 Runtime 实例和 Harness 预占一个名额。首次收到该 id 的 running 时归还一次。若直接进入终态则补归还。多个输入同时报告 running 也只归还一次。追加和控制不占新名额。重连时按活跃交互对账后再发放名额。

## 4. 注册、同步和观测

Runtime 经认证后注册。runtime_id 是稳定绑定，instance_id 在进程重启时变化，同一进程断线重连时保持不变。Server 确认实例归属、同步配置后才允许启动新工作。

```jsonl
{"kind":"register","runtime_id":"dev-01","instance_id":"P1","harnesses":[{"name":"codex","max_concurrency":4,"queue_limit":64,"models":[{"id":"example-model","efforts":["low","medium","high"]}],"capabilities":{"resume":true,"steer":true,"interrupt":true}}],"reports":[]}
{"kind":"sync","settings":{"limits":{"codex":3},"idle_timeout":"30m"},"storage":{"url":"https://storage.example.com","writer":"<credential>"}}
{"kind":"inventory","harness":"codex","running":3,"queued":5,"idle":0}
```

注册携带可用 Harness、原生能力、模型、思考强度和排队软限制。sync 更新通用资源设置。已提交的交互继续使用原快照。inventory 按 Harness 展示正在执行数、等待数及空闲常驻进程数。建议连接恢复后报一次完整负载，随后只在变化时合并上报，默认每 5 秒最多一次，保持不变时静默。实际调度不依赖观测数据。

## 5. 从初始输入到最终回复

用户先要求检查登录页，排队期间补充移动端要求，运行时又提出暗色模式。输入 0 和 1 合并送达，输入 2 通过原生接口交付。输出方向独立从 0 开始。

```jsonl
{"kind":"message","id":"R1","type":"input","index":0,"snapshot":{"harness":"codex","model":"example-model","effort":"medium","cwd":"/work/site"},"native_session_id":"N1","content":[{"type":"text","text":"检查登录页。"}]}
{"kind":"status","id":"R1","index":0,"state":"preparing"}
{"kind":"status","id":"R1","index":0,"state":"queued"}
{"kind":"message","id":"R1","type":"input","index":1,"content":[{"type":"text","text":"重点看移动端。"}]}
{"kind":"status","id":"R1","index":1,"state":"queued"}
{"kind":"status","id":"R1","index":0,"state":"running","resolved_cwd":"/work/site"}
{"kind":"status","id":"R1","index":1,"state":"running"}
{"kind":"status","id":"R1","index":0,"state":"delivered"}
{"kind":"status","id":"R1","index":1,"state":"delivered"}
{"kind":"message","id":"R1","type":"delta","index":0,"content":[{"type":"text","text":"正在检查移动端"}]}
{"kind":"message","id":"R1","type":"input","index":2,"content":[{"type":"text","text":"也请验证暗色模式。"}]}
{"kind":"status","id":"R1","index":2,"state":"delivered"}
{"kind":"message","id":"R1","type":"output","index":1,"content":[{"type":"text","text":"已检查移动端和暗色模式，详见截图。"},{"type":"artifact","artifact_id":"F1"}],"result":{"native_session_id":"N1","model":"example-model"}}
{"kind":"ack","id":"R1"}
```

只含附件也可发布回复。文件由 MCP 发布并返回 Artifact ID。临时预览不触发点名、汇报或下游投递。若 Harness 只提供增量，由 Adapter 在确认正常结束后组装完整回复。Server 按[业务提交与结果确认](COLLABORATION.md#业务提交与结果确认)将终态、逐条交付结论及对应协作变化原子提交后发送 ACK。业务是否验收另行判断。

## 6. 追加未送达、主动停止和原生会话失效

下面摘录不同交互的关键报文。R2 和 R3 已经启动。

**追加未送达。** Runtime 必须按序交付，缺少较早输入先核对。输入明确未交付时，后续补充不能越过它。按已确认的目标设计，Server 在本轮之后、下一独立轮之前安排可补发内容。自动补充轮尚待实现。用户明确停止时不自动补发。

```jsonl
{"kind":"message","id":"R2","type":"input","index":1,"content":[{"type":"text","text":"补充检查平板。"}]}
{"kind":"status","id":"R2","index":1,"state":"rejected","error_code":"steer_unavailable"}
```

**主动停止。** 撤回截止于 Server 首次持久化提交。提交后按 id 停止，准备或排队时取消工作，运行时优先调用原生中断。若工作已先完成，保留真实终态。

```jsonl
{"kind":"interrupt","id":"R3"}
{"kind":"status","id":"R3","state":"cancelled"}
{"kind":"ack","id":"R3"}
```

**原生会话失效。** 仅在确认本轮输入从未被接受时使用下例错误码。Server 按原快照和提交时的成员历史范围重建，包含已确定未交付的追加。新 id R5 不再携带失效的 N1。关联由 Server 保存，无需专用重建指令。

```jsonl
{"kind":"status","id":"R4","state":"failed","error_code":"native_session_unavailable_before_input","error":"原生会话失效，本轮输入未被接受"}
{"kind":"ack","id":"R4"}
{"kind":"message","id":"R5","type":"input","index":0,"snapshot":{"harness":"codex","model":"example-model","effort":"medium","cwd":"/work/site"},"content":[{"type":"text","text":"此前已检查移动端登录页。"},{"type":"text","text":"请复查平板布局。"}]}
```

## 7. 断线恢复

断线后 Runtime 暂停新启动，已运行的 Harness 可以继续工作。保留队列、每条输入的交付结论和未确认终态，持续重连。同一实例重连时，register.reports 携带活跃状态和未确认回执，sync 先应用未决停止，核对完毕再恢复调度。下面演示 R6 的最终 ACK 丢失，Server 已保存结果。

```jsonl
{"kind":"register","runtime_id":"dev-01","instance_id":"P1","harnesses":[{"name":"codex","max_concurrency":4,"queue_limit":64,"models":[{"id":"example-model","efforts":["low","medium","high"]}],"capabilities":{"resume":true,"steer":true,"interrupt":true}}],"reports":[{"kind":"status","id":"R6","index":0,"state":"delivered"},{"kind":"message","id":"R6","type":"output","index":0,"content":[{"type":"text","text":"检查完成。"}]}]}
{"kind":"sync","settings":{"limits":{"codex":3},"idle_timeout":"30m"},"storage":{"url":"https://storage.example.com","writer":"<credential>"}}
{"kind":"ack","id":"R6"}
```

- 若 R6 对应的业务提交已完成且结果一致，只补 ACK。尚未提交则走与正常收包相同的结果处理逻辑。重复回执不重复发布回复、登记附件或唤醒成员。
- 输入与输出可能在网络中交错。已关闭输入的交互拒绝迟到追加。输出 index 无法推断输入交付情况。若仍有在途输入，先核对每个位置再确认终态。原生写入后结果不明时保留 unknown，不能盲目重发。
- 同实例明确未接收的输入沿用原 id、index、内容及快照补传。实例更换时保留稳定绑定，拒绝旧实例恢复队列。缺少回执无法证明外部操作未发生。执行结果未知时只暂停相关成员的后续提交，等待核实。

## 8. Runtime 内部只维护一个 Execution

**一次协议交互对应一次 Runtime 执行尝试。** `Message.id = Execution.ID = RecordID.StreamID`。Server 保留群消息、收件人、投递与交互的映射。Runtime 只按协议 id 查找执行。Execution 是 Runtime 唯一的执行对象。调度到资源后，它调用适配器的 `Conversation.Turn(...)` 完成这轮工作。Turn 只在适配器中作为方法名或原生协议术语出现。Runtime 无需再为它分配 ID、维护状态或单独调度。

| 对象 | 生命周期与关系 |
| --- | --- |
| 协议 Message | 每帧是一次输入、一次预览或最终回复。同一 id 的多帧归入同一 Execution。 |
| Runtime Execution | 接受首帧时建立，贯穿准备、排队、运行和收尾。准备失败或排队取消时，Execution 可以在调用 Harness 前结束。 |
| 原生会话与进程 | 同一原生会话可以跨多次 Execution 延续。进程可以复用。两者均不决定一条回执的归属。 |
| Record | 每次执行至多一个采集流，一次调用可观察到多条记录。关闭采集或未进入 Harness 阶段时可为零条。 |

### 状态归属与调用边界

| 阶段 | 归属 | 行为 |
| --- | --- | --- |
| 接收 | worker | 新 id 的 input[0] 建立 Execution 并登记路由。后续输入、重传和 interrupt 交给该实例。连接断开不销毁实例。 |
| 准备 | prepare | 按首帧快照准备工作目录和文件，返回本轮可用资源或错误。追加文本进该实例的有序输入队列。 |
| 排队 | scheduler | 只调度已就绪实例。队列顺序、等待时间、超越次数、并发限制和资源分配由调度器维护。追加输入不重复排队。 |
| 执行 | execution 与 harness | Execution 按序合并首批输入并自行跟踪交付状态。Adapter 接收配置、合并后的内容、追加通道及观测接口。进程启动和原生协议细节留在 Adapter。 |
| 收尾 | execution 与 worker | Execution 将结果转换为唯一终态。Worker 保留输入结论、终态和去重依据，执行资源即可释放或归还。ACK 后清理可重放的回执。 |

由 `internal/runtime/execution` 统一维护快照、输入位置及交付结论、输出编号、取消和终态。Worker 持有路由，Scheduler 持有队列项，两者指向同一实例。沿用同一实例不要求各模块直接改写它。由 Execution 串行决定某次追加归入首批还是进入插话通道，并保证终态只能形成一次。网络、下载和 Harness I/O 在临界区外执行。调度器不持有连接锁等待回执。

**初始输入的边界是 Adapter 取走首批内容的时刻。** 在此之前到达的输入可以合并，之后到达的有序等待原生插话入口就绪。每条输入只能走一条路径。收到 running 仍可能只是进程启动，须依据实际交付结果更新各个位置。追加失败不能越过下一条独立消息的分轮边界。

### Harness 内部的执行如何归属

以第 5 节的 R1 为例，假设原生会话为 N1，原生轮次为 T7。Adapter 为本次调用绑定 R1 的回调和 Recorder。T7 只用于识别 Harness 的原生事件。若原生协议提供轮次、工具或子任务 ID，按原生标识校验事件归属，并在允许采集的原生数据中保留。原生标识缺失时只采用能够确定归属的调用上下文，不虚构 ID 或内部因果关系。

- R1 中途追加 input[2]、调用多次工具或发出多条增量，都沿用 R1。工具调用不另建 Runtime Execution。
- 下一轮 R7 即使继续使用 N1 和同一进程，也重新绑定输入、取消、输出计数和 Recorder。迟到的 T7 数据不得写入 R7。不能安全隔离时停止复用该资源。
- 若工具操作使 Loom 实际向另一名成员下发新工作，Server 为那次交互分配新 id，并按可核实的委派关系关联。Harness 自行启动的内部子步骤不触发此规则。
- 重传仍用 R1，不重复调用 Harness。原生会话失效且明确未接受输入后，由 Server 发起新交互并记录重试关系。旧交互可能没有对应的原生轮次。

## 9. record_meta 与执行轨迹

**设计约束。** 首帧携带可选 `record_meta`，后续输入沿用。Server 生成 Loom 元数据。Runtime 只传递分组信息和首条、后续两份元数据，不解释协作关系，也不把它们写进模型输入。以下是建议的 v2 字段，适用于第 5 节的 R1。示例补充了来自 R0 的委派。

```json
{
  "record_meta": {
    "group": "S1",
    "group_created_at": "2026-12-28T08:00:00Z",
    "first": {
      "source": "loom",
      "version": 2,
      "session_id": "S1",
      "member_id": "B",
      "agent_id": "A1",
      "links": [{"relation": "delegate", "stream_id": "R0"}]
    },
    "next": {"source": "loom", "version": 2}
  }
}
```

- `group` 和 `group_created_at` 用于存储分组及淘汰。`first` 归属第一条实际保留的 Record，包括首次调用失败而仅产生错误记录的情况。其余记录统一使用 `next`。
- 本次身份从 RecordID 的流标识取得，避免再维护一份可能冲突的 execution_id。`member_id` 区分同一 Agent 在一个 Session 内的不同成员身份。`agent_id` 只在有绑定时携带。
- `links` 指向直接上游交互，允许委派 delegate、交接 handoff、汇总 aggregate、续接 continue 和重试 retry。只写提交时确知的关系。后续新增的协作关系由 Server 按投递事实维护，首条记录保持不可变。采集未开启或调用前已失败的上游可能没有可读的 Record。
- Record 结构和采集接口保持不变。Recorder 记录 Harness 边界实际观察到的输入和输出。协议输入编号只用于交付管理，不写入 Record。原生会话、轮次和工具调用标识按实际可观测信息保留。
- 采集流按本次执行的实际观测顺序从 1 编号，输入输出共用计数器。协议 index 在每个方向从 0 独立编号。RecordID 以最后一个短横线分隔，按数值序号排序。预览可以合并或丢弃，不为每个 delta 强造一条 Record。

### R1 的采集示例

假设两条输入在开工前合并，运行中又插入一条。下面是简化后的存储示例，工具事件仅用于说明归属，具体字段随原生格式变化。

```jsonl
{"id":"R1-1","observed_at":"2026-12-28T08:01:00Z","direction":"input","meta":{"source":"loom","version":2,"session_id":"S1","member_id":"B","agent_id":"A1","links":[{"relation":"delegate","stream_id":"R0"}]},"data":{"format":"adapter","text":"检查登录页。\n重点看移动端。"}}
{"id":"R1-2","observed_at":"2026-12-28T08:01:01Z","direction":"output","meta":{"source":"loom","version":2},"data":{"format":"native","event":{"turn_id":"T7","call_id":"C1","type":"tool_call"}}}
{"id":"R1-3","observed_at":"2026-12-28T08:01:02Z","direction":"input","meta":{"source":"loom","version":2},"data":{"format":"adapter","text":"也请验证暗色模式。"}}
{"id":"R1-4","observed_at":"2026-12-28T08:01:03Z","direction":"output","meta":{"source":"loom","version":2},"data":{"format":"native","event":{"turn_id":"T7","call_id":"C1","type":"tool_result"}}}
{"id":"R1-5","observed_at":"2026-12-28T08:01:04Z","direction":"output","meta":{"source":"loom","version":2},"data":{"format":"adapter","outcome":"completed","native_id":"N1","model":"example-model","text":"已检查移动端和暗色模式，详见截图。","artifacts":["F1"]}}
```

R1-1 记录合并后实际交付的文本，R1-3 记录运行中实际送达的补充。Server 通过交互 id 关联整个 Record 流，另按输入 index 保存各次投递的状态。单靠 Record 无法还原合并前的消息边界，也不按内容或时间戳猜测对应关系。采集、批量重试和 ACK 相互独立。

## 10. 实施边界

- 通信和采集采用本文的七种操作与 v2 元数据。首版成员标识沿用会话内的助手标识。独立 Member、按收件人有序归并和明确拒收后的补充轮仍属于协作层设计。
- 重连时优先核对保留的输入状态和终态。仅当 Runtime 仍持有该交互且报告的位置能证明缺少待送达的最后一条追加时，Server 才自动补发该追加。没有执行证据时保留待确认状态。
- Codex 续接返回错误的线程标识时，在提交输入前明确失败。原生异常文本不用于推断可安全重试。自动重建历史并发起新交互尚待协作层实现。
