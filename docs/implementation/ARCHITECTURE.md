# Loom 当前架构

> 本文说明现有实现。重构以[整体架构定稿](../design/ARCHITECTURE-PLAN.md)为准，目标协议扩展见第 8 节，验收见第 11 节。

Web 与 Harness 共用一个 HTTP 监听器，分别使用浏览器认证和执行期授权。Web、Trigger、MCP 主动发言及 Harness 最终答复均以 `member.Outgoing` 提交给 `commitOutgoing`。发表可不带收件人，自动投递另行计数。同一尝试可主动发表多次，再独立决定是否发布最终答复。

Loom 管理 AI 工作所需的知识、上下文与协作。知识目录维护可复用资源和边界，协作系统维护对话、成员和执行关系。两者同在 Server 内。用户只需创建 Session，用消息说明目标，为群设置负责人、验收条件和子会话。工作流由各 AI 成员独立选择。

```mermaid
flowchart LR
  Web <-->|会话、授权、控制| Server
  Runtime -->|主动建立 WebSocket| Server
  Runtime -->|启动、复用| Harness
  Runtime -->|附件下载、记录批写| Storage
  Web -->|直传、下载、回放| Storage
  Harness -->|发布工具| Storage
```

## 服务与包

[代码地图](CODE-MAP.md)按目录列出组件、协议、策略接口和提示词来源，并给出一次协作的调用路径。

根目录保留一个 Go 模块。`cmd/` 只放可执行入口，`internal/` 按共享协议和三个服务分包。前端源码在 `web/`，Go 构建只嵌入内置工作流。构建命令仍为 `go build -o bin/ ./cmd/...`。

[打包脚本](../../scripts/package.sh)将三个程序和同版 Web 资源放在一个可独立解压的目录中。Nginx 从 `web/` 直接提供页面和脚本，转发 `/api/` 和 `/mcp` 给 Server，转发 `/v1/` 给 Storage。前端可独立替换。部署目录与可写数据目录分开，升级程序无需覆盖数据。详见[部署说明](../guides/DEPLOY.md)。

工作台用 `app.js` 管理当前会话和请求，`composer.js` 管理草稿示例与待发送附件，`defaults.js` 根据执行机报告和用户配置预览默认值。`directories.js` 展示路径预览、执行机确认的目录和共享提示。`workspace.js` 管理资源库和执行机设置，`sessions.js` 管理群策略、子会话与验收。

| 目录 | 决策和数据 |
| --- | --- |
| cmd/loom-server、cmd/loom-runtime、cmd/loom-storage | 分别构建三个程序 |
| internal/api/execution、internal/api/resource | 执行帧、能力清单、模型与运行设置 |
| internal/api/storage | 单帧标识、存储批次、对象元数据与访问授权 |
| internal/server | 启动、注册监听、装配和关闭 |
| internal/server/knowledge | 资源索引、可见范围、条件和工作流加载 |
| internal/server/collaboration | 跨组件业务操作、事务和执行循环 |
| internal/server/collaboration/session | 设置、负责人校验、群策略参数 |
| internal/server/collaboration/messaging | 消息原文、群内顺序、收件唯一性、审批记录与撤回 |
| internal/server/collaboration/member | 按成员 ID 组织收件视图、地址与引用解析、Outgoing 发言意图 |
| internal/server/collaboration/member/human | 将编辑器文本、附件和默认目标转换为发言意图 |
| internal/server/collaboration/member/ai | 成员绑定、合并与追加判断、上下文选择、输入构建、主动发送、交互策略接口 |
| internal/server/collaboration/trigger | 定时、周期和空闲计划的进度 |
| internal/server/collaboration/member/ai/execution | 尝试、输入证据、来源与下发窗口 |
| internal/server/runtimemanager | 连接、实例归属、能力清单、路由和终态确认 |
| internal/server/store、internal/server/config | 本机会话、消息、用量、配置和目录 |
| web | 工作台页面、交互和 API 调用 |
| internal/server/transport/http | 共享监听入口的路由、Host、Origin 和请求大小限制 |
| internal/server/transport/webapi | /api/ 下的 Web 登录、会话管理、执行控制和存储授权 |
| internal/server/transport/mcp | /mcp 上的 Streamable HTTP 和执行级身份绑定 |
| internal/server/policies/coordination/owner | 为本群未寻址答复提名负责人，默认关闭 |
| internal/server/policies/context/sender | 从可见背景中优先选择同一发言者的消息 |
| internal/server/policies/context/recent | 在可见候选中按时间倒序选择近期背景 |
| internal/server/policies/interaction/standard | 系统提示、当前与追加输入、知识与上下文重建的表达、文本协作语法 |
| internal/server/policies/interaction/hybrid | 复用标准渲染，增加 MCP 说明模板、字面答复与静默约定 |
| internal/runtime/config、internal/runtime/worker | 本地命令配置、连接、重连、在途请求与控制回执 |
| internal/runtime/execution | 一次交互的输入顺序、首批合并、原生追加、交付结论与输出编号 |
| internal/runtime/prepare | 校验工作目录和准备附件，失败或取消不进入就绪队列 |
| internal/runtime/scheduler | 每个配置一个事件循环，处理就绪队列、评分、分配和回收时机 |
| internal/runtime/harness | 资源匹配、进程复用、模型发现、执行和回收。claude、codex 各自解析原生协议 |
| internal/runtime/procutil | 进程组、管道和退出等待 |
| internal/runtime/recorder | 每轮独立编号，组装允许记录的交互 |
| internal/runtime/storageclient | 临时文件下载、内存缓冲、批写与退避重试 |
| internal/storage | 记录索引、持久化、文件、配额、授权及发布工具 |

`internal/` 限制仓库外的 Go 代码导入这些包。仓库内的依赖方向另行约定。每个入口只引入对应服务，三个服务的生产代码只共享 `internal/api`，协议包不依赖服务实现。Server 本机如需执行，也启动独立 Runtime。服务之间的测试可用真实 HTTP 与 WebSocket 连接。

## 组件关系与数据

`transport/webapi` 接收 Web 操作，`transport/mcp` 处理 Streamable HTTP。编辑器发言由 human.Draft.Compose 组织，工具发言由 ai.Send.Compose 组织。二者都返回 member.Outgoing，在会话提交范围内复核目标并写入 messaging.Ledger。定时消息保持固定收件人，正文按原文投递。

AI 调度器按 MemberID 读取待消费收件，按投递位置排序。切换来源群时强制分轮。项目消息的 Delivery 位于团队负责人的收件序列中，origin_session 定位原群，正文只在原群历史中保存。显式向父群汇报时，父群只记录团队署名，子群私有的 ProjectPost 关联实际操作者和尝试。收件目标在投递时确定，换人不迁移存量 Delivery。

Server 分别装配 `ai.ContextSelection`、`ai.Interaction` 和可选的 `ai.Coordination`。注册时读取 ID、工具参数定义和说明，执行快照固定所选版本及负责人 ID。交互策略将输出转为 `member.Draft`，草稿的有序内容、收件名单和代表目标分别表达。协作策略只能提名本群收件人。成员按执行快照和当前参与关系核实身份，Messaging 复核正文与内容块一致性、去重及审批额度。跨群代表逻辑集中在 `representation.go`。

`ai.Binding.Next` 按成员身份、队首、参与状态和在途执行决定等待、准备或追加。根包负责下发窗口、快照复核与跨组件提交。首次观察到断线时保存 `offline_at`，重连前先按冻结的期限处理积压。Scheduler 取得名额后用快照在共享锁外准备输入。正式提交时复核成员、策略、队首、所选背景、目录授权、工作流和执行机代次。撤回使预留失效。执行中追加和在线执行的终态解析也在锁外调用策略。重连时先在锁内核对全批收件与在途执行，按执行 ID 占用恢复资格。各成员并行、同一成员顺序解析，解析完成后重新加锁提交，成功才确认回执。AI Member 先验证和展开必需引用，再把允许选择的历史文本交给背景策略。策略返回候选 ID，成员端复核范围、数量与字节预算，按原始顺序装入输入。清空时保存群历史位置，后续只自动选择该位置之后的新背景。外群输入关闭自动背景。群可选择已注册版本。执行快照记录背景、交互和可选协作策略的版本，后续追加、MCP 工具说明和结果解析沿用原交互版本。MCP 请求携带当前执行的授权，服务据此选择该版本的工具定义。

成员在渲染前按本轮投递和显式引用确定附件 ID 序列。交互策略产出有序文本和附件块。成员核对附件清单与顺序，Runtime 按块就地替换为下载路径，同一输入中的同一文件只取一次。引用选区只取指定文本。可选背景无法授予附件权限。

同步 Ask 在待投递或在途工作仍属于本群本次请求时等待。撤回、下线跳过或调用方取消均可能终止等待。调用方取消仅跳过自己的待处理项，不撤回原文。

`ai.Interaction` 处理模型表达。同一个策略负责首条与追加的 Render、系统与单轮输入的 Build、最终输出的 Decode 及工具说明。标准策略与 hybrid 通过 Go 组合复用。协议字段、授权、投递顺序、引用有效性、实际入账和提交点固定。成员发言的工具权限由服务端复核。策略没有存储和调度依赖。

`thread.go` 只保存与判断原生会话绑定。选择策略或交互策略 ID、实际系统指令、已用知识项或其规则值改变时，停止复用旧绑定。旧执行补回时只按原交互策略解析，版本不匹配则记录错误。选择可见历史时按尝试和交付证据还原本人的输入、递归引用及发言。模型只接收策略渲染后的有界材料。新负责人默认不接收前任记录，用户可在空闲换人时明确交接。交接保存可重建的尝试关联，不复制原生会话。

`Engine` 装配 Workspace 与成员 Scheduler。HTTP 和时钟从 Engine 进入。发送、撤回、审批、成员参与设置及计划操作与成员提交共用准入锁，业务变更写入成功后才通知相关调度。AI 成员共用一份调度实现，各群各成员分别维护队首和等待状态。

| 组件职责 | 代码位置 | 生效边界 |
| --- | --- | --- |
| Messaging | `messaging.go`、`publication.go`、`representation.go` | 在会话写事务中发布正文、核验目标、建立逐人投递和计数。同群待审批动作保留原消息 ID 和收件成员 ID。跨群只保存目标群 ID，实际投递时解析现任 Owner |
| AI Member | `ai_member.go`、`member/ai/`、`plan.go`、`history.go` | Scheduler 决定合并、追加和开新轮。正式提交时记录输入来源与本轮可寻址的成员和群 |
| 结果处理 | `result.go`、`recovery.go` | 实时和恢复结果共用收尾事务。成功后才通知其他群和确认回执 |
| Runtime 管理 | `runtimemanager/server.go`、`start.go` | RuntimeManager 维护实例、代次和逐输入证据。调度按代次恢复未出队占位，核对前不放行该连接上的新首帧 |

这些边界在同一进程内通过方法与数据约定实现。文件存储与准入锁仍会串行化部分跨群操作。

| 决策 | 实现 | 写入或读出 |
| --- | --- | --- |
| 发布给谁 | messaging/、messaging.go、representation.go | 静态 Message、群位置、Delivery 或待放行目标 |
| 何时创建消息 | trigger.go | 到期检查、创建者、目标、下次触发时间 |
| 每名成员何时消费 | ai_member.go、start.go | 从 Delivery 派生 Inbox，提交时建立 Execution 与输入映射 |
| 带哪些历史、如何表达 | member/ai/context_selection.go、history.go、plan.go、policies/context/、policies/interaction/ | Context Selection 选择历史和递归引用，临时 PromptData 交给渲染逻辑 |
| 如何收尾 | result.go、recovery.go | 逐项交付、终态、回复、协作决定及计数，提交成功后确认回执 |

## 新增和替换策略

策略目录、接口及默认值见[代码地图](CODE-MAP.md#策略插拔位置)。实现遵循以下约定。

- 在 `internal/server/policies/` 对应目录新增实现，在 `internal/server/server.go` 注册。策略 ID 对应一份固定行为。行为变化时使用新 ID，跨部署恢复旧执行时仍需注册旧版本。配置的 `revision` 单独用于检查并发修改。
- 交互策略将输出解码为 `ai.Final`。其中 `member.Draft.Parts` 表达有序正文，`Recipients` 提供收件人，`Group` 指定目标群。明确的空名单表示仅发表，未指定名单时才允许协作策略提名。空答复且无输出附件时允许静默。已经通过工具发布的消息保留。
- 工具名固定为 `send_message`。交互策略提供参数类型、说明和到 `ai.Send` 的转换，传输层据此生成工具定义。发送者由本次执行授权确定。
- 替换回归见 [structure_test.go](../../internal/server/structure_test.go) 和 [member_mcp_test.go](../../internal/server/member_mcp_test.go)。切换语法或工具参数后仍要验证权限、幂等、审批和计数。

## 一轮执行

1. 发布时保存一份原文，按成员去重收件。消息和尝试的 ID 独立。群内序号用于引用，投递顺序用于成员消费，交互 index 用于逐帧确认。
2. 每名成员只检查自己的队首。提交前可合并连续项，提交后可追加到当前交互。独立项划分新轮起点。此时固定环境和输入来源。
3. Runtime 准备文件，按池调度，Adapter 调用 Harness。执行过程通过 Recorder 单独记录。预览不进入群历史。
4. 正常与恢复路径共同调用 commitResult。执行内可通过 MCP 独立发言多次。最终输出经策略解析后可以静默，也可以产生一条发言和相应收件。用户发言使旧待批项过期。
5. 确定未送达的追加优先另开一轮。交付未知与执行结果未知分别保存，只阻塞相关成员。跳过、重投和撤回规则见[协作说明](../guides/COLLABORATION.md)。

## 文件提交范围

首版由单个 Server 独占数据目录。一个群的事实、收件、计划和尝试在同一份 schema 3 的 `meta.json` 中，以临时文件替换提交。运行事件仍写入独立的 `events.jsonl`。跨群变更在同一进程锁下更新两个文件，失败时尝试还原目标群。启动若发现 `pending-pair.json` 会停止恢复，须核对所列两群及备份后再清理标记。两次替换没有断电原子性。当前按秒检查计划及可用性，大群组的扫描和快照写入成本仍需实测。

## 续接与切换

Agent 是能力视图。对话续接使用该助手有权查看的消息和明确交付。原生线程按会话和助手隔离。Runtime 实例、工具、工作目录、业务范围或知识可见性发生不兼容变化时重建输入。原生会话与进程相互独立，进程回收后仍可按原生 ID 恢复。Claude 和 Codex 均复用兼容进程并支持软中断。Claude 在 Hook 里投递插话。Codex 每个常驻 App Server 绑定一个 Thread，按 Turn ID 发送插话和中断。两者通过本轮 Observer 将原生交互交给 Recorder，Server 只接收标准进度和执行结果。

## 错误与恢复

Server 异常对 Runtime 尽量等价于网络降速。Runtime 异常对 Server 按更换执行环境处理。连接中断后冻结新的启动，已运行的工作继续，完成回执留在内存。同一实例重连时先核对清单与未决停止，再开放新启动。Server 按注册名在 owners 下持久化当前实例与已被替换的实例，拒绝旧实例接管。

无法证明操作结果时标为未知，阻塞该助手的后续普通请求。用户核对现场后可放行。核对前先确认旧进程未在执行相关写操作。终态确认与 Record 持久化相互独立。

具体报文见[执行协议](EXECUTION.md)。配置与限制见[存储服务](../guides/STORAGE.md)。[验收范围](../design/ARCHITECTURE-PLAN.md)区分当前覆盖与后续工作。
