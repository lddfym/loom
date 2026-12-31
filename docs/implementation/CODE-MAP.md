# Loom 代码地图

2026-12-31 · refactor/member-collaboration · 基于 d21224b 的工作区，含未提交文件

本文按实际源码定位。目录树表示物理位置，分层表示职责，箭头表示运行时调用或数据流。每一行文件继承所在目录的组件和主要层级。根包内的文件共享 Go 包边界，拆成多份文件并不限制互相调用。

## 先从目录定位

```text
loom/
├── cmd/                          三个二进制入口
├── web/                          Human 的操作与展示
├── internal/
│   ├── api/                      执行、资源、存储的跨服务契约
│   ├── server/
│   │   ├── server.go             唯一的生产装配入口
│   │   ├── transport/            HTTP 路由、Web API、MCP
│   │   ├── collaboration/        会话聚合、业务提交、AI 调度循环
│   │   │   ├── session/          群设置与策略选择数据
│   │   │   ├── messaging/        通信数据及不变量
│   │   │   ├── member/           发言草稿、寻址、收件视图
│   │   │   │   ├── human/        编辑器动作转换
│   │   │   │   └── ai/           AI 消费规则、策略接口
│   │   │   │       └── execution/ 执行状态、快照、下发窗口
│   │   │   └── trigger/          时间条件与计划状态
│   │   ├── policies/             context、interaction、coordination 的实现
│   │   ├── knowledge/            内容、规则与内置工作流
│   │   ├── runtimemanager/       Runtime 连接与执行回执
│   │   ├── store/                会话和目录的本地持久化
│   │   └── config/               Server 配置来源
│   ├── runtime/                  执行协议终点、资源池与原生 Harness
│   └── storage/                  轨迹和附件的独立服务
├── deploy/  scripts/  examples/  部署、验证、配置样例
└── docs/                         文档导航
    ├── requirements/             产品需求、技术约束与未来设想
    ├── design/                   概念、目标架构与评审原则
    ├── implementation/           当前架构、代码地图与协议
    ├── guides/                   使用与部署
    ├── todo/                     进行中的重构方案、实验和评审
    └── archive/                  历史方案、调研和阶段性评审
```

根目录 go.mod 和 go.sum 管理 Go 依赖。README.md 是使用入口，AGENTS.md 是开发约定。[需求与规划](../README.md#需求与规划)集中在 docs/requirements/，research/ 存放调研，dist/ 为打包产物。本索引覆盖 cmd、internal、web、deploy、scripts、examples 下除 Go 测试以外的文件，末尾按目录列出 Go 测试文件。

## 协议与组件怎样连接

| 交互 | 契约或入口 | 接收与转换 |
| --- | --- | --- |
| 人操作群 | Web 发起 POST /api/{action}，JSON | transport/http 分流，webapi/server.go 解析。ask 构造 human.Draft 交给 commands.go，policy 等动作直接走管理操作 |
| AI 主动发言 | Harness 请求 /mcp，Streamable HTTP，send_message | transport/mcp 按执行授权绑定身份，策略参数转 ai.Send，经 member_send.go 送交成员侧 |
| AI 最终答复 | Runtime 执行终态 | result.go 按本轮版本 Decode，再由 publication.go 处理，可静默。一次执行可以另有多次工具发言 |
| 群内发布与投递 | 进程内 member.Outgoing | collaboration/messaging.go 的 commitOutgoing 接收意图，messaging.Ledger 持有 Message 和 Delivery。无收件人也可发表 |
| 跨群代表 | 进程内 Group、Delivery.Origin、ProjectPost | representation.go 将项目收件纳入团队 Owner 队列。对外署名由团队承担，真实执行关联保留在内部 |
| Server 与 Runtime | Runtime 主动连 WebSocket，internal/api/execution 定义 Frame | runtimemanager 与 runtime/worker 对接。message 传输入输出，status 反映执行或输入状态，还有注册、控制和恢复帧 |
| Runtime 与 Harness | 本机 Runner、Conversation 和原生子进程协议 | runtime/harness 下两个适配器分别处理 CLI 流式事件和 app-server RPC |
| 轨迹与附件 | /v1/records/batches、/v1/artifacts 等 HTTP 路径 | storageclient 批写，浏览器按授权访问 Storage。publish_file 另走 stdio MCP，和发言工具分开 |

**名字相近时按职责寻找。** 群内 Message.ID 标识发言，Delivery 关联消息和成员，Inbox 是其视图。执行帧的 ID 关联一次执行，Index 区分相应输入或输出，群内引用编号使用 Message.Seq。Server 的 execution 保存关联及证据，Runtime 的 execution 管理实际输入消费。server/store 管会话，internal/storage 管轨迹与文件。

## 代码组织与依赖

- **进程边界**　cmd 按可执行程序划分，internal 首层按服务与共享契约划分。三个服务通过 internal/api 共享类型。Web 操作的请求结构留在 transport/webapi，MCP 的协议适配留在 transport/mcp。
- **职责边界**　transport 按交互协议分，member 按参与者分。Web 既有 Human 发言也有管理页面。AI 同时可以走 MCP 和执行终态两个入口。接入协议与成员类型没有一一对应关系。
- **依赖方向**　server.go 同时了解接口和具体实现。collaboration 声明 Repository，store 实现它。member/ai 声明策略接口，policies 下的具体实现依赖这些契约。messaging 子包不导入 Loom 内部其他包。architecture_test.go 对生产文件的导入关系做检查。
- **共享状态**　collaboration/session.go 定义 Session 聚合，session/ 子包只放设置与参数。collaboration/messaging.go 协调业务提交，messaging/ 子包实现通信规则。二者同名容易误读，排查时先看操作是否跨组件。

## 一次协作经过哪些文件

1. **发表**　Web、工具、终态答复和定时触发都可以构造 Outgoing。定时触发使用固定收件人和字面正文。根包组织存储提交，messaging/ 执行唯一性、审批与额度规则。
2. **决定是否消费**　member/inbox.go 排列待消费项。ai_member.go 驱动循环，member/ai/scheduler.go 决定等待、首批或追加。start.go 预留、准备并复核，member/ai/execution/window.go 控制下发容量。Runtime 的 scheduler/ 只在执行端安排进程资源。
3. **生成输入**　首批走 PrepareInput → SelectContext → Interaction.Render → plan.go → Interaction.Build。追加走 ai_member.go → SelectContext → Render，沿用本轮交互版本，不重复拼整份系统提示。
4. **执行与回传**　turn.go → Executor → runtimemanager → worker → prepare / execution / scheduler → harness。工具发言可在执行中独立提交。终态返回后按执行快照解析，恢复路径由 recovery.go 对账。
5. **存储与复用**　repository.go 定义仓储契约，store/store.go 实现 UpdateSession 和 UpdatePair。thread.go 记录原生绑定和摘要，plan.go 检查复用条件，需要时从 history.go 取可见材料重建。

## 策略插拔位置

| 可更换的行为 | 接口在 collaboration/member/ai/ | 实现在 internal/server/policies/ | 固定规则 |
| --- | --- | --- | --- |
| 可选背景 | context_selection.go · Select | context/recent 默认 recent/v1，context/sender 为 same-sender/v1 | 候选范围、显式引用、去重、预算由成员侧控制。默认 recent_history_limit 为 0 |
| 模型交互 | interaction.go · Render、Build、Decode、SendTool | interaction/hybrid 默认 hybrid/v2，interaction/standard 为 text/v1 | 组合分轮、实际授权、发送操作名、地址与引用复核、执行协议 |
| 收件人提名 | coordination.go · Recipients | coordination/owner 为 owner/v1，默认关闭 | 仅对符合条件的本地无寻址最终答复生效。明确空名单也跳过。审批和额度仍统一检查 |

**换策略的路径**　server.go 注册实现 → collaboration/policies.go 保存 ID 和元数据 → webapi/state.go 暴露选项 → web/sessions.js 通过 /api/policy 更新 → SetPolicy 检查 revision → 新执行固定本轮选择。增加新实现需要编译和注册。已注册版本可以在线切换。旧执行恢复依赖原版本仍然可用。

**参数与开关**　session/policy.go 给出默认深度 3、自动投递上限 30、离线宽限 60 秒。examples/policy.defaults.json 仍为示例。另有 session/settings.go 的业务及验收字段、config/config.go 的 A2A 配置，深度由根群设置。选中 hybrid/v2 后还需要启用协作并实际授予 loom.send_message，工具分支才会生效。没有该工具时沿用标准文本交互。

## 提示词从哪里来

| 分类 | 主要文件 | 实际影响 |
| --- | --- | --- |
| 系统指令材料 | server/config、collaboration/agent.go、member/ai/binding.go、knowledge/builtin/*.md | 全局 system_prompt、助手 Profile、群内 Local、Skill 与 Workflow。工作流全局同名文件可覆盖内置内容 |
| 选材与授权 | capabilities.go、history.go、member/ai/context_selection.go、plan.go | 准备知识证据、经验、可见历史、引用、候选能力、成员名册。knowledge/rules.go 还会生成模型可见的证据提示 |
| 核心提示词 | policies/interaction/standard/policy.go | system 生成身份、角色、技能、群信息、工作流和工作纪律。contextPrompt、offer、handoff 等放入当前输入。handoff 还有历史截断预算 |
| 消息渲染 | standard/render.go | 群历史、引用、当前消息、附件顺序、项目代表说明。首次与追加共享 |
| 工具协作 | hybrid/prompt.tmpl 和 hybrid/policy.go | 模板追加在标准系统提示后。工具说明、参数字段说明也会影响模型，静默标记由 Decode 解释 |
| 解析与复用 | standard/directives.go、member/syntax.go、thread.go | 输出语法与输入说明要同步。thread.go 维护摘要与原生绑定信息 |
| 原生交付 | runtime/prepare/input.go、runtime/execution/execution.go、runtime/harness 下的原生适配器 | 附件转路径文本，原生 Turn 前可合并输入。Claude 追加系统指令，Codex 使用 developerInstructions。原生工具还会看到 storage/publish.go 的文件发布说明 |

**改动影响**　改 standard/policy.go 或 render.go 同时影响标准和混合策略。仅改 hybrid/prompt.tmpl 只影响启用工具的混合交互。改 member/syntax.go 需同时回归 Web 和标准文本路径。新增独立语法可以直接返回 member.Draft，无需改共享解析器。

**当前边界**　成员消费决策已独立，循环和跨群提交仍集中在 collaboration 根包。协作策略目前只负责收件人提名。知识选材、工作流正文、附件路径提示、工具描述分布在不同组件，不能通过更换一份模板全部替换。

## 文件索引

下列路径从仓库根开始。标记“正文”指模型可见的直接指令或模板，“材料”指可能进入上下文的数据来源，“承载”指传输或调用。策略版本按生产装配列出，测试策略只在测试中出现。

### 入口与协议

#### cmd/loom-server/ · 装配 · Server入口

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [main.go](../../cmd/loom-server/main.go) | 启动 server.Run | — |

#### cmd/loom-runtime/ · 装配 · Runtime入口

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [main.go](../../cmd/loom-runtime/main.go) | 启动 worker.Main | — |

#### cmd/loom-storage/ · 装配 · Storage入口

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [main.go](../../cmd/loom-storage/main.go) | 存储服务与文件发布工具的命令行入口 | — |

#### internal/api/execution/ · 协议 · Server与Runtime

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [protocol.go](../../internal/api/execution/protocol.go) | Executor 与 ExecutionRequest，输入、追加、流式回调、结果、RecordMeta | 承载 |
| [frame.go](../../internal/api/execution/frame.go) | WebSocket 帧，message 的 id、type、index、content，状态、终态与控制字段 | 承载 |
| [pages.go](../../internal/api/execution/pages.go) | 重连时分批传输在途报告 | — |
| [registration.go](../../internal/api/execution/registration.go) | Harness 清单、模型和能力注册 | — |
| [socket.go](../../internal/api/execution/socket.go) | WebSocket 连接、发送队列、读写与关闭 | — |

#### internal/api/resource/ · 协议 · 资源描述

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [machine.go](../../internal/api/resource/machine.go) | 执行机与 Settings 合并解析 | — |
| [harness.go](../../internal/api/resource/harness.go) | Harness 能力和运行统计 | — |
| [model.go](../../internal/api/resource/model.go) | 模型清单、校验与合并 | — |

#### internal/api/storage/ · 协议 · 存储契约

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [access.go](../../internal/api/storage/access.go) | 临时访问授权、上传回执和写入身份 | — |
| [record.go](../../internal/api/storage/record.go) | RecordID、Record、Batch、Artifact 数据格式 | — |

### Web 与 Server 接入

#### web/ · 交互 · Human工作台

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [index.html](../../web/index.html) | 工作台结构、交互控件与页面入口 | — |
| [app.js](../../web/app.js) | 维护当前会话，调用 /api/，组织消息与成员视图 | — |
| [composer.js](../../web/composer.js) | 草稿、示例和待发送附件 | — |
| [defaults.js](../../web/defaults.js) | 根据执行机信息预览默认执行配置 | — |
| [directories.js](../../web/directories.js) | 预览工作路径和目录共享情况 | — |
| [sessions.js](../../web/sessions.js) | 会话、子群、验收及协作设置表单，携带修订号 | 配置 |
| [workspace.js](../../web/workspace.js) | 编辑执行机、助手与知识资源 | 材料 |
| [login.html](../../web/login.html) | 登录界面 | — |
| [login.js](../../web/login.js) | 登录请求与返回 | — |
| [style.css](../../web/style.css) | 页面样式 | — |

#### internal/server/ · 装配 · Server

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [server.go](../../internal/server/server.go) | 创建 Engine，注册具体策略，接入 Web、MCP、Runtime、Store 和定时 Tick | 注册 |

#### internal/server/transport/http/ · 接入 · HTTP路由

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [router.go](../../internal/server/transport/http/router.go) | 分流 /api/ 和 /mcp，校验 Host、Origin 和请求大小 | — |

#### internal/server/transport/webapi/ · 接入 · Web操作

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [server.go](../../internal/server/transport/webapi/server.go) | 解析动作与请求体，分派 ask、policy、trigger、approve 等操作 | — |
| [state.go](../../internal/server/transport/webapi/state.go) | 聚合工作台状态、成员和策略选项 | 配置 |
| [access.go](../../internal/server/transport/webapi/access.go) | 浏览器授权、登录凭据和会话 | — |
| [review.go](../../internal/server/transport/webapi/review.go) | 审阅链接兑换和撤销 | — |
| [storage.go](../../internal/server/transport/webapi/storage.go) | 申请附件读写权限、验证上传凭据 | — |

#### internal/server/transport/mcp/ · 接入 · AI发言工具

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [server.go](../../internal/server/transport/mcp/server.go) | 绑定执行身份，按策略生成 send_message 的输入 schema 并调用成员能力 | 承载 |

### Server 协作根包

#### internal/server/collaboration/ · 编排 · 协作应用

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [engine.go](../../internal/server/collaboration/engine.go) | Engine 与 Workspace 组合，暴露服务能力和工具清单 | 注册 |
| [repository.go](../../internal/server/collaboration/repository.go) | Repository 契约、SessionSpec 和标识生成 | — |
| [session.go](../../internal/server/collaboration/session.go) | Session 聚合数据，嵌入 Ledger，维护成员、执行、策略和触发器 | — |
| [lifecycle.go](../../internal/server/collaboration/lifecycle.go) | 负责人、子群创建、深度检查与设置变更 | — |
| [agent.go](../../internal/server/collaboration/agent.go) | 全局助手与群内成员配置、授权、绑定、工作流及执行默认值 | 材料 |
| [participation.go](../../internal/server/collaboration/participation.go) | 成员主动上下线、观察运行可用性、处理积压收件 | — |
| [policies.go](../../internal/server/collaboration/policies.go) | 注册与选择策略，缓存元数据，校验版本与配置更新 | 注册 |
| [commands.go](../../internal/server/collaboration/commands.go) | Human 发言入口，解析草稿、提交并唤起调度 | — |
| [member_send.go](../../internal/server/collaboration/member_send.go) | 执行期绑定 AI 身份，受理工具发言，按操作键去重并生成回执 | — |
| [messaging.go](../../internal/server/collaboration/messaging.go) | 校验并提交 Outgoing，协调发言、投递和审批计划 | — |
| [publication.go](../../internal/server/collaboration/publication.go) | 最终答复转为发言意图，解析成员、邀请、临时能力和跨群目标 | — |
| [representation.go](../../internal/server/collaboration/representation.go) | 校验跨群寻址，投给团队 Owner，对外使用团队署名，内部保留关联 | — |
| [withdraw.go](../../internal/server/collaboration/withdraw.go) | 撤回、跳过、重投、审批和清理原生上下文的业务操作 | — |
| [trigger.go](../../internal/server/collaboration/trigger.go) | 创建和扫描计划，到期消息进入发言链路 | — |
| [review.go](../../internal/server/collaboration/review.go) | 用户验收后发布技能、经验或工作流，保存全局工作流 | 材料 |
| [event.go](../../internal/server/collaboration/event.go) | TurnEvent 和事件记录 | — |
| [scheduler.go](../../internal/server/collaboration/scheduler.go) | 调度循环的共享状态、生命周期、停止和成员交接 | — |
| [ai_member.go](../../internal/server/collaboration/ai_member.go) | 驱动 pump、在途追加、确认和恢复，追加调用 Render | 承载 |
| [start.go](../../internal/server/collaboration/start.go) | 预留、首批输入准备、提交前复核、容量释放与补位 | 承载 |
| [execution.go](../../internal/server/collaboration/execution.go) | 在途 work、请求批次、执行状态记录、中断和流式事件 | — |
| [turn.go](../../internal/server/collaboration/turn.go) | 同步 Ask 与单次 runTurn，组装调用元数据并接收执行反馈 | 承载 |
| [plan.go](../../internal/server/collaboration/plan.go) | 汇集身份、成员指令、技能和工作流，调用 Build 并判断是否重建 | 装配 |
| [history.go](../../internal/server/collaboration/history.go) | 选取重建时可见的成员历史及关联材料 | 材料 |
| [thread.go](../../internal/server/collaboration/thread.go) | 原生绑定、系统指令和知识摘要、复用条件，无提示词正文 | 复用 |
| [capabilities.go](../../internal/server/collaboration/capabilities.go) | 按授权和业务条件查找个人经验、知识证据 | 材料 |
| [selection.go](../../internal/server/collaboration/selection.go) | 可选能力范围和临时申请的规范化、校验 | — |
| [result.go](../../internal/server/collaboration/result.go) | 解码执行结果，调用协作策略，处理终态并提交答复 | 调用 |
| [recovery.go](../../internal/server/collaboration/recovery.go) | 重连对账，恢复执行、补交结果和确认 | — |

### Server 协作组件

#### internal/server/collaboration/session/ · 领域 · 群设置

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [settings.go](../../internal/server/collaboration/session/settings.go) | Owner、状态、业务条件、验收和结果校验 | — |
| [policy.go](../../internal/server/collaboration/session/policy.go) | 群配置字段、默认值、修订号和范围校验 | 配置 |

#### internal/server/collaboration/messaging/ · 领域 · 通信规则

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [message.go](../../internal/server/collaboration/messaging/message.go) | Message、Block、有序内容一致性、附件与引用选区 | — |
| [history.go](../../internal/server/collaboration/messaging/history.go) | Ledger、群历史编号、发言和收件查找 | — |
| [delivery.go](../../internal/server/collaboration/messaging/delivery.go) | Delivery、同一消息对同一成员的收件唯一性 | — |
| [approval.go](../../internal/server/collaboration/messaging/approval.go) | 自动收件计划、扣额、审批重置和过期 | — |
| [withdraw.go](../../internal/server/collaboration/messaging/withdraw.go) | 递归引用、权限和消费约束下的撤回 | — |

#### internal/server/collaboration/member/ · 领域 · 成员公共能力

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [draft.go](../../internal/server/collaboration/member/draft.go) | 有序草稿和独立收件意图，解析地址、引用选区与文件位置 | — |
| [syntax.go](../../internal/server/collaboration/member/syntax.go) | Web 和标准文本策略共享的点名、引用等语法解析 | 共享语法 |
| [send.go](../../internal/server/collaboration/member/send.go) | Outgoing，成员交给发布端的消息、收件人、群目标和分轮意图 | — |
| [inbox.go](../../internal/server/collaboration/member/inbox.go) | 按成员和投递顺序形成待消费视图 | — |
| [name.go](../../internal/server/collaboration/member/name.go) | 成员名称校验 | — |

#### internal/server/collaboration/member/human/ · 适配 · Human成员

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [adapter.go](../../internal/server/collaboration/member/human/adapter.go) | 编辑器 Draft 转换，核对点名身份、仅发表与默认收件人 | — |

#### internal/server/collaboration/member/ai/ · 适配 · AI成员

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [adapter.go](../../internal/server/collaboration/member/ai/adapter.go) | AI 主动发送 Send、授权目标转换和投递回执 | — |
| [binding.go](../../internal/server/collaboration/member/ai/binding.go) | AI 身份、执行配置、指令、可用性及离线期限 | 材料 |
| [scheduler.go](../../internal/server/collaboration/member/ai/scheduler.go) | Next 决定等待、准备、追加，FirstInput 和 CanAppend 固定分轮规则 | — |
| [input.go](../../internal/server/collaboration/member/ai/input.go) | 消费时构造 Assignment，准备检索文本和输入块，调用 Render | 装配 |
| [context_selection.go](../../internal/server/collaboration/member/ai/context_selection.go) | ContextSelection 接口，限定候选与预算，展开引用并组装 PromptData | 接口 |
| [interaction.go](../../internal/server/collaboration/member/ai/interaction.go) | Interaction 接口，PromptInput、Prompt、Final 和工具参数契约 | 接口 |
| [coordination.go](../../internal/server/collaboration/member/ai/coordination.go) | Coordination 接口和可提名收件人的条件 | 接口 |

#### internal/server/collaboration/member/ai/execution/ · 状态 · Server执行

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [execution.go](../../internal/server/collaboration/member/ai/execution/execution.go) | Execution、输入证据、执行快照、来源关联及允许的地址 | — |
| [window.go](../../internal/server/collaboration/member/ai/execution/window.go) | 下发容量窗口和等候顺序 | — |
| [recovery.go](../../internal/server/collaboration/member/ai/execution/recovery.go) | 根据已有状态判断恢复方式 | — |

#### internal/server/collaboration/trigger/ · 领域 · 触发计划

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [schedule.go](../../internal/server/collaboration/trigger/schedule.go) | 定时、周期、空闲触发条件与进度更新 | — |

### 策略实现与知识来源

#### internal/server/policies/context/recent/ · 策略 · 背景选择

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [recent.go](../../internal/server/policies/context/recent/recent.go) | recent/v1，优先最近候选，默认实现 | 策略 |

#### internal/server/policies/context/sender/ · 策略 · 背景选择

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [sender.go](../../internal/server/policies/context/sender/sender.go) | same-sender/v1，仅选当前输入作者的既往发言 | 策略 |

#### internal/server/policies/interaction/standard/ · 策略 · 文本交互

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [policy.go](../../internal/server/policies/interaction/standard/policy.go) | text/v1，系统指令、工作纪律、协作语法、会话条件、能力申请、知识证据和历史重建 | 正文 |
| [render.go](../../internal/server/policies/interaction/standard/render.go) | Render，当前输入、追加、引用、背景、附件及跨群身份说明 | 正文 |
| [directives.go](../../internal/server/policies/interaction/standard/directives.go) | 解析最终文本中的协作指令、邀请和能力申请 | 解码 |

#### internal/server/policies/interaction/hybrid/ · 策略 · 工具交互

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [policy.go](../../internal/server/policies/interaction/hybrid/policy.go) | hybrid/v2，复用标准实现，定义工具说明和参数、模板追加与静默解码 | 正文 |
| [prompt.tmpl](../../internal/server/policies/interaction/hybrid/prompt.tmpl) | Go 模板，工具使用、重试键、显式收件人、跨群与静默规则 | 正文 |

#### internal/server/policies/coordination/owner/ · 策略 · 协作提名

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [policy.go](../../internal/server/policies/coordination/owner/policy.go) | owner/v1，向符合条件的答复提名本群 Owner，默认关闭 | 策略 |

#### internal/server/config/ · 配置 · Server配置

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [agent.go](../../internal/server/config/agent.go) | AgentSpec，含 system_prompt 与 system_prompt_file | 材料 |
| [config.go](../../internal/server/config/config.go) | 加载配置文件、环境与全局提示，解析助手指令文件 | 材料 |

#### internal/server/knowledge/ · 领域 · 知识目录

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [catalog.go](../../internal/server/knowledge/catalog.go) | 资源目录与知识链接检查 | — |
| [resource.go](../../internal/server/knowledge/resource.go) | 资源集合、依赖与引用检查 | — |
| [index.go](../../internal/server/knowledge/index.go) | 知识条目的可见性和检索 | 材料 |
| [rules.go](../../internal/server/knowledge/rules.go) | 按条件解析证据，生成缺失、冲突和来源不可用等提示 | 材料 |
| [experience.go](../../internal/server/knowledge/experience.go) | 业务经验数据 | 材料 |
| [skill.go](../../internal/server/knowledge/skill.go) | 技能集合与校验 | 材料 |
| [mcp.go](../../internal/server/knowledge/mcp.go) | MCP 服务与工具引用校验 | — |
| [workflow.go](../../internal/server/knowledge/workflow.go) | 解析工作流元数据和正文 | 材料 |
| [workflow_registry.go](../../internal/server/knowledge/workflow_registry.go) | 嵌入、加载、查找、发布工作流，同名全局文件优先 | 材料 |

#### internal/server/knowledge/builtin/ · 资源 · 内置工作流

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [default.md](../../internal/server/knowledge/builtin/default.md) | 默认工作方式和记录要求 | 正文 |
| [review.md](../../internal/server/knowledge/builtin/review.md) | 审查任务的指令和范围 | 正文 |

### 运行连接与本地存储

#### internal/server/runtimemanager/ · 适配 · Runtime连接

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [listener.go](../../internal/server/runtimemanager/listener.go) | 配置执行端点、鉴权和监听 | — |
| [server.go](../../internal/server/runtimemanager/server.go) | Endpoint 实现 Executor，维护连接、执行机清单、发送与终态确认 | — |
| [identity.go](../../internal/server/runtimemanager/identity.go) | 运行实例归属和停止执行 | — |
| [exchange.go](../../internal/server/runtimemanager/exchange.go) | 一次执行的追加、预览、状态与输入关闭 | — |

#### internal/server/store/ · 持久化 · Server文件存储

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [store.go](../../internal/server/store/store.go) | 实现 Repository，保存会话、目录、事件与线程，支持单群和双群更新 | — |

### Runtime 执行与资源

#### internal/runtime/config/ · 配置 · Runtime配置

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [config.go](../../internal/runtime/config/config.go) | 加载本机 Harness 配置和提供方名称 | — |

#### internal/runtime/worker/ · 编排 · Runtime进程

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [run.go](../../internal/runtime/worker/run.go) | 启动、选择本地适配器和组装客户端 | — |
| [options.go](../../internal/runtime/worker/options.go) | 命令参数和目录解析 | — |
| [client.go](../../internal/runtime/worker/client.go) | 建立连接、重连、启动资源池 | — |
| [dispatch.go](../../internal/runtime/worker/dispatch.go) | 按帧分派请求、追加和控制，回传状态与结果 | — |
| [inventory.go](../../internal/runtime/worker/inventory.go) | 上报本地清单和负载 | — |

#### internal/runtime/execution/ · 状态 · Runtime执行

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [execution.go](../../internal/runtime/execution/execution.go) | 按输入索引接收、合并、追加和回执，输出编号及终态重放 | 承载 |

#### internal/runtime/prepare/ · 适配 · 执行准备

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [workspace.go](../../internal/runtime/prepare/workspace.go) | 校验并解析工作目录 | — |
| [input.go](../../internal/runtime/prepare/input.go) | 初始化工作区，按内容块顺序把附件转换为本地路径提示 | 注入 |
| [scaffold.go](../../internal/runtime/prepare/scaffold.go) | 创建目录和 WORKSPACE.md 等文件，供工作流读取 | 材料 |

#### internal/runtime/scheduler/ · 编排 · Harness资源调度

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [pool.go](../../internal/runtime/scheduler/pool.go) | 资源池的事件循环、排队、运行与回收 | — |
| [scheduler.go](../../internal/runtime/scheduler/scheduler.go) | next 选择待执行任务和匹配资源 | — |

#### internal/runtime/harness/ · 适配 · Harness契约与实现

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [harness.go](../../internal/runtime/harness/harness.go) | Runner、Conversation、Observer、TurnRequest 等本机适配契约 | 承载 |
| [spec.go](../../internal/runtime/harness/spec.go) | 启动规格和 MCP 服务定义 | — |
| [local.go](../../internal/runtime/harness/local.go) | 本机适配器实例、并发和队列配置 | — |
| [command.go](../../internal/runtime/harness/command.go) | 工作目录、环境变量及执行授权注入 | — |
| [resource.go](../../internal/runtime/harness/resource.go) | 资源匹配、绑定、调用、复用和淘汰 | 承载 |
| [mcp.go](../../internal/runtime/harness/mcp.go) | 校验服务工具名并解析可用工具 | — |
| [model.go](../../internal/runtime/harness/model.go) | 发现模型列表 | — |
| [publication.go](../../internal/runtime/harness/publication.go) | 从成功的 publish_file 工具回执提取附件 | — |

#### internal/runtime/harness/claude/ · 适配 · Claude原生协议

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [claude.go](../../internal/runtime/harness/claude/claude.go) | 进程、原生会话、输入输出与 --append-system-prompt | 注入 |
| [hooks.go](../../internal/runtime/harness/claude/hooks.go) | 响应原生控制请求与工具钩子 | — |
| [wire.go](../../internal/runtime/harness/claude/wire.go) | 流式事件结构、用量与工具详情 | — |
| [mcp.go](../../internal/runtime/harness/claude/mcp.go) | 生成原生 MCP 配置并检查工具可用性 | — |

#### internal/runtime/harness/codex/ · 适配 · Codex原生协议

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [codex.go](../../internal/runtime/harness/codex/codex.go) | thread 与 turn 调用，系统内容映射到 developerInstructions | 注入 |
| [rpc.go](../../internal/runtime/harness/codex/rpc.go) | 启动 app-server，管理 RPC 请求与响应 | — |
| [events.go](../../internal/runtime/harness/codex/events.go) | 原生通知、执行项与记录转换 | — |
| [mcp.go](../../internal/runtime/harness/codex/mcp.go) | 隔离本机已有配置，装配并核验授权工具 | — |

#### internal/runtime/procutil/ · 基础设施 · 子进程

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [procutil.go](../../internal/runtime/procutil/procutil.go) | 输入管道、并发缓冲和等待退出 | — |
| [procgroup_unix.go](../../internal/runtime/procutil/procgroup_unix.go) | Unix 进程组信号和清理 | — |
| [procgroup_windows.go](../../internal/runtime/procutil/procgroup_windows.go) | Windows 进程控制和清理 | — |

#### internal/runtime/recorder/ · 记录 · 轨迹

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [recorder.go](../../internal/runtime/recorder/recorder.go) | 观察 Harness 输入输出，记录步骤与终态 | — |
| [filter.go](../../internal/runtime/recorder/filter.go) | 过滤、清理记录内容 | — |

#### internal/runtime/storageclient/ · 适配 · 存储客户端

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [client.go](../../internal/runtime/storageclient/client.go) | 记录缓冲、批写重试、下载和上传授权 | — |

### Storage 与部署

#### internal/storage/ · 持久化 · 记录与附件服务

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [http.go](../../internal/storage/http.go) | /v1/ 路由、授权、记录读写和文件提交 | — |
| [records.go](../../internal/storage/records.go) | 记录流、批次、索引与查询 | — |
| [artifacts.go](../../internal/storage/artifacts.go) | 附件摄取、配额、保存与下载 | — |
| [import.go](../../internal/storage/import.go) | 从 URL 导入附件 | — |
| [publish.go](../../internal/storage/publish.go) | stdio MCP 的 publish_file 说明和上传实现 | 工具说明 |

#### deploy/ · 部署 · 反向代理

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [nginx.conf](../../deploy/nginx.conf) | 静态资源，转发 /api/、/mcp、/v1/ | — |

#### scripts/ · 工程 · 打包与验收

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [package.sh](../../scripts/package.sh) | 组装三个程序和 Web 静态资源 | — |
| [review-link.py](../../scripts/review-link.py) | 创建审阅链接 | — |
| [test_web.py](../../scripts/test_web.py) | 浏览器回归脚本 | — |

#### examples/ · 示例 · 配置样例

| 文件 | 职责与协议 | 策略或提示词 |
| --- | --- | --- |
| [README.md](../../examples/README.md) | 示例说明 | — |
| [agents.json](../../examples/agents.json) | 助手配置示例 | 材料 |
| [providers.json](../../examples/providers.json) | 提供方配置示例 | — |
| [reviewer.md](../../examples/reviewer.md) | 审查者指令示例 | 材料 |
| [policy.defaults.json](../../examples/policy.defaults.json) | 目标默认配置示例，当前服务未读取 | 配置 |

## 验证入口

重点从 internal/server/architecture_test.go 核对生产导入限制，从 structure_test.go 查看独立策略、配置冲突和跨群回归，从 member_mcp_test.go 查看工具绑定与幂等。浏览器流程见 scripts/test_web.py。

| 测试目录 | Go 测试文件 |
| --- | --- |
| internal/api/execution/ | [frame_test.go](../../internal/api/execution/frame_test.go)、[pages_test.go](../../internal/api/execution/pages_test.go)、[socket_test.go](../../internal/api/execution/socket_test.go) |
| internal/api/storage/ | [record_test.go](../../internal/api/storage/record_test.go) |
| internal/runtime/config/ | [config_test.go](../../internal/runtime/config/config_test.go) |
| internal/runtime/execution/ | [execution_test.go](../../internal/runtime/execution/execution_test.go) |
| internal/runtime/harness/ | [command_test.go](../../internal/runtime/harness/command_test.go)、[mcp_test.go](../../internal/runtime/harness/mcp_test.go)、[model_test.go](../../internal/runtime/harness/model_test.go) |
| internal/runtime/harness/claude/ | [claude_test.go](../../internal/runtime/harness/claude/claude_test.go)、[cleanup_linux_test.go](../../internal/runtime/harness/claude/cleanup_linux_test.go)、[mcp_test.go](../../internal/runtime/harness/claude/mcp_test.go)、[smoke_test.go](../../internal/runtime/harness/claude/smoke_test.go) |
| internal/runtime/harness/codex/ | [codex_test.go](../../internal/runtime/harness/codex/codex_test.go)、[mcp_test.go](../../internal/runtime/harness/codex/mcp_test.go)、[smoke_test.go](../../internal/runtime/harness/codex/smoke_test.go)、[turn_test.go](../../internal/runtime/harness/codex/turn_test.go) |
| internal/runtime/prepare/ | [ordered_test.go](../../internal/runtime/prepare/ordered_test.go)、[scaffold_test.go](../../internal/runtime/prepare/scaffold_test.go) |
| internal/runtime/procutil/ | [buffer_test.go](../../internal/runtime/procutil/buffer_test.go) |
| internal/runtime/recorder/ | [filter_test.go](../../internal/runtime/recorder/filter_test.go) |
| internal/runtime/scheduler/ | [pool_test.go](../../internal/runtime/scheduler/pool_test.go) |
| internal/runtime/storageclient/ | [client_test.go](../../internal/runtime/storageclient/client_test.go) |
| internal/runtime/worker/ | [client_test.go](../../internal/runtime/worker/client_test.go)、[options_test.go](../../internal/runtime/worker/options_test.go)、[pool_test.go](../../internal/runtime/worker/pool_test.go) |
| internal/server/ | [architecture_test.go](../../internal/server/architecture_test.go)、[member_mcp_test.go](../../internal/server/member_mcp_test.go)、[structure_test.go](../../internal/server/structure_test.go) |
| internal/server/collaboration/ | [agent_test.go](../../internal/server/collaboration/agent_test.go)、[boundary_test.go](../../internal/server/collaboration/boundary_test.go)、[coordination_test.go](../../internal/server/collaboration/coordination_test.go)、[delivery_test.go](../../internal/server/collaboration/delivery_test.go)、[dispatch_test.go](../../internal/server/collaboration/dispatch_test.go)、[engine_test.go](../../internal/server/collaboration/engine_test.go)、[execution_test.go](../../internal/server/collaboration/execution_test.go)、[flow_test.go](../../internal/server/collaboration/flow_test.go)、[independent_review_test.go](../../internal/server/collaboration/independent_review_test.go)、[lifecycle_test.go](../../internal/server/collaboration/lifecycle_test.go)、[review_test.go](../../internal/server/collaboration/review_test.go)、[runtime_test.go](../../internal/server/collaboration/runtime_test.go)、[scheduler_test.go](../../internal/server/collaboration/scheduler_test.go) |
| internal/server/collaboration/member/ai/ | [decision_test.go](../../internal/server/collaboration/member/ai/decision_test.go)、[scheduler_test.go](../../internal/server/collaboration/member/ai/scheduler_test.go) |
| internal/server/collaboration/member/ai/execution/ | [recovery_test.go](../../internal/server/collaboration/member/ai/execution/recovery_test.go)、[window_test.go](../../internal/server/collaboration/member/ai/execution/window_test.go) |
| internal/server/collaboration/member/human/ | [adapter_test.go](../../internal/server/collaboration/member/human/adapter_test.go) |
| internal/server/collaboration/messaging/ | [ledger_test.go](../../internal/server/collaboration/messaging/ledger_test.go) |
| internal/server/collaboration/trigger/ | [schedule_test.go](../../internal/server/collaboration/trigger/schedule_test.go) |
| internal/server/config/ | [runtime_test.go](../../internal/server/config/runtime_test.go) |
| internal/server/knowledge/ | [catalog_test.go](../../internal/server/knowledge/catalog_test.go)、[index_test.go](../../internal/server/knowledge/index_test.go)、[resource_test.go](../../internal/server/knowledge/resource_test.go)、[rules_test.go](../../internal/server/knowledge/rules_test.go)、[workflow_test.go](../../internal/server/knowledge/workflow_test.go) |
| internal/server/policies/context/sender/ | [sender_test.go](../../internal/server/policies/context/sender/sender_test.go) |
| internal/server/policies/interaction/standard/ | [directives_test.go](../../internal/server/policies/interaction/standard/directives_test.go)、[policy_test.go](../../internal/server/policies/interaction/standard/policy_test.go) |
| internal/server/runtimemanager/ | [listener_test.go](../../internal/server/runtimemanager/listener_test.go)、[server_test.go](../../internal/server/runtimemanager/server_test.go) |
| internal/server/store/ | [store_test.go](../../internal/server/store/store_test.go) |
| internal/server/transport/mcp/ | [cli_test.go](../../internal/server/transport/mcp/cli_test.go) |
| internal/server/transport/webapi/ | [access_test.go](../../internal/server/transport/webapi/access_test.go)、[server_test.go](../../internal/server/transport/webapi/server_test.go)、[upload_test.go](../../internal/server/transport/webapi/upload_test.go) |
| internal/storage/ | [service_test.go](../../internal/storage/service_test.go) |
