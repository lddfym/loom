# Loom 当前架构

> 本文说明现有实现。重构以[整体架构定稿](ARCHITECTURE-PLAN.md)为准，目标协议扩展见第 8 节，验收见第 11 节。

Loom 管理 AI 工作所需的知识、上下文与协作。知识目录维护可复用资源和边界，协作系统维护对话、成员和执行关系。两者同在 Server 内。用户只需创建 Session，也可以为它指定目标、负责人、验收条件和子会话。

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

根目录保留一个 Go 模块。`cmd/` 只放可执行入口，`internal/` 按共享协议和三个服务分包。前端源码在 `web/`，Go 构建只嵌入内置工作流。构建命令仍为 `go build -o bin/ ./cmd/...`。

[打包脚本](../scripts/package.sh)将三个程序和同版 Web 资源放在一个可独立解压的目录中。Nginx 从 `web/` 直接提供页面和脚本，转发 `/api/` 给 Server，转发 `/v1/` 给 Storage。前端可独立替换。部署目录与可写数据目录分开，升级程序无需覆盖数据。详见[部署说明](DEPLOY.md)。

工作台用 `app.js` 管理当前会话和请求，`composer.js` 管理草稿示例与待发送附件，`defaults.js` 根据执行机报告和用户配置预览默认值。`directories.js` 展示路径预览、执行机确认的目录和共享提示。`workspace.js` 管理资源库和执行机设置，`sessions.js` 管理会话目标、子会话与验收。

| 目录 | 决策和数据 |
| --- | --- |
| cmd/loom-server、cmd/loom-runtime、cmd/loom-storage | 分别构建三个程序 |
| internal/api/execution、internal/api/resource | 执行帧、能力清单、模型与运行设置 |
| internal/api/storage | 单帧标识、存储批次、对象元数据与访问授权 |
| internal/server | 启动、注册监听、装配和关闭 |
| internal/server/knowledge | 资源索引、可见范围、条件和工作流加载 |
| internal/server/collaboration | 发布、逐人投递、成员调度、上下文选择、模型输入输出转换、计划与交接 |
| internal/server/collaboration/execution | 尝试、输入证据、来源与下发窗口 |
| internal/server/registry | 连接、实例归属、能力清单、路由和终态确认 |
| internal/server/store、internal/server/config | 本机会话、消息、用量、配置和目录 |
| web | 工作台页面、交互和 API 调用 |
| internal/server/httpapi | 浏览器登录、会话管理、执行控制和存储授权 |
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

`Engine` 装配 Workspace 与成员 Scheduler。HTTP 和时钟从 Engine 进入。发送、撤回、审批、成员参与设置及计划操作与成员提交共用准入锁，业务变更写入成功后才通知相关调度。AI 成员共用一份调度实现，各群各成员分别维护队首和等待状态。

| 组件职责 | 代码位置 | 生效边界 |
| --- | --- | --- |
| Messaging | `messaging.go`、`publication.go`、`coordination.go` | 在会话写事务中发布正文、核验目标、建立逐人投递和计数。待审批动作保留成员 ID 和完整分工。跨群只保存目标群 ID，实际投递时解析现任 Owner |
| AI Member | `ai_member.go`、`context_selection.go`、`prompt.go` | Scheduler 决定合并、追加和开新轮。正式提交时记录输入来源与本轮可寻址的成员和群 |
| 结果处理 | `result.go`、`recovery.go` | 实时和恢复结果共用收尾事务。成功后才通知其他群和确认回执 |
| Runtime 管理 | `registry/server.go`、`start.go` | Registry 维护实例、代次和逐输入证据。调度按代次恢复未出队占位，核对前不放行该连接上的新首帧 |

这些边界在同一进程内通过方法与数据约定实现。文件存储与准入锁仍会串行化部分跨群操作。

| 决策 | 实现 | 写入或读出 |
| --- | --- | --- |
| 发布给谁 | messaging.go、coordination.go | 静态 Message、群位置、Delivery 或待放行目标 |
| 何时创建消息 | trigger.go | 到期检查、创建者、目标、下次触发时间 |
| 每名成员何时消费 | ai_member.go、start.go | 从 Delivery 派生 Inbox，提交时建立 Execution 与输入映射 |
| 带哪些历史、如何表达 | context_selection.go、prompt.go、thread.go | Context Selection 选择历史和递归引用，临时 PromptData 交给渲染逻辑 |
| 如何收尾 | result.go、recovery.go | 逐项交付、终态、回复、协作决定及计数，提交成功后确认回执 |

## 一轮执行

1. 发布时保存一份原文，按成员去重收件。消息和尝试的 ID 独立。群内序号用于引用，投递顺序用于成员消费，交互 index 用于逐帧确认。
2. 每名成员只检查自己的队首。提交前可合并连续项，提交后可追加到当前交互。独立项划分新轮起点。此时固定环境和输入来源。
3. Runtime 准备文件，按池调度，Adapter 调用 Harness。执行过程通过 Recorder 单独记录。预览不进入群历史。
4. 正常与恢复路径共同调用 commitResult。输出转为一条新消息，显式点名可产生新的收件关系。用户发言使旧待批项过期。
5. 确定未送达的追加优先另开一轮。交付未知与执行结果未知分别保存，只阻塞相关成员。跳过、重投和撤回规则见[协作说明](COLLABORATION.md)。

## 文件提交范围

首版由单个 Server 独占数据目录。一个群的事实、收件、计划和尝试在同一份 schema 2 的 `meta.json` 中，以临时文件替换提交。运行事件仍写入独立的 `events.jsonl`。跨群变更在同一进程锁下更新两个文件，失败时尝试还原目标群。启动若发现 `pending-pair.json` 会停止恢复，须核对所列两群及备份后再清理标记。两次替换没有断电原子性。当前按秒检查计划及可用性，大群组的扫描和快照写入成本仍需实测。

## 续接与切换

Agent 是能力视图。对话续接使用该助手有权查看的消息和明确交付。原生线程按会话和助手隔离。Runtime 实例、工具、工作目录、业务范围或知识可见性发生不兼容变化时重建输入。原生会话与进程相互独立，进程回收后仍可按原生 ID 恢复。Claude 和 Codex 均复用兼容进程并支持软中断。Claude 在 Hook 里投递插话。Codex 每个常驻 App Server 绑定一个 Thread，按 Turn ID 发送插话和中断。两者通过本轮 Observer 将原生交互交给 Recorder，Server 只接收标准进度和执行结果。

## 错误与恢复

Server 异常对 Runtime 尽量等价于网络降速。Runtime 异常对 Server 按更换执行环境处理。连接中断后冻结新的启动，已运行的工作继续，完成回执留在内存。同一实例重连时先核对清单与未决停止，再开放新启动。Server 按注册名在 owners 下持久化当前实例与已被替换的实例，拒绝旧实例接管。

无法证明操作结果时标为未知，阻塞该助手的后续普通请求。用户核对现场后可放行。核对前先确认旧进程未在执行相关写操作。终态确认与 Record 持久化相互独立。

具体报文见[执行协议](EXECUTION.md)。配置与限制见[存储服务](STORAGE.md)。[验收范围](ARCHITECTURE-PLAN.md)区分当前覆盖与后续工作。
