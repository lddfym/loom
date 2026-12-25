# Loom 当前架构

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

| 目录 | 决策和数据 |
| --- | --- |
| cmd/loom-server、cmd/loom-runtime、cmd/loom-storage | 分别构建三个程序 |
| internal/api/execution、internal/api/resource | 执行帧、能力清单、模型与运行设置 |
| internal/api/storage | 单帧标识、存储批次、对象元数据与访问授权 |
| internal/server | 启动、注册监听、装配和关闭 |
| internal/server/knowledge | 资源索引、可见范围、条件和工作流加载 |
| internal/server/collaboration | 按助手组织输入，持久化分工、交接、等待和汇总 |
| internal/server/collaboration/execution | 执行状态、来源、撤回条件和等待窗口 |
| internal/server/registry | 连接、实例归属、能力清单、路由和终态确认 |
| internal/server/store、internal/server/config | 本机会话、消息、用量、配置和目录 |
| web | 工作台页面、交互和 API 调用 |
| internal/server/httpapi | 浏览器登录、会话管理、执行控制和存储授权 |
| internal/runtime/config、internal/runtime/worker | 本地命令配置、连接、重连、在途请求与控制回执 |
| internal/runtime/prepare | 校验工作目录和准备附件，失败或取消不进入就绪队列 |
| internal/runtime/scheduler | 每个配置一个事件循环，处理就绪队列、评分、分配和回收时机 |
| internal/runtime/harness | 资源匹配、进程复用、模型发现、执行和回收。claude、codex 各自解析原生协议 |
| internal/runtime/procutil | 进程组、管道和退出等待 |
| internal/runtime/recorder | 每轮独立编号，组装允许记录的交互 |
| internal/runtime/storageclient | 临时文件下载、内存缓冲、批写与退避重试 |
| internal/storage | 记录索引、持久化、文件、配额、授权及发布工具 |

`internal/` 限制仓库外的 Go 代码导入这些包。仓库内的依赖方向另行约定。每个入口只引入对应服务，三个服务的生产代码只共享 `internal/api`，协议包不依赖服务实现。Server 本机如需执行，也启动独立 Runtime。服务之间的测试可用真实 HTTP 与 WebSocket 连接。

## 一轮执行

1. 用户消息可以拆为多项分工。每个会话内同一助手只放行第一条普通请求，其他助手可并行。插话按正在运行的执行直接路由。
2. Server 确认依赖、机器与窗口后固定快照。Runtime 准备工作区和输入。准备中与排队中均计入等待窗口。
3. 各池按等待时长、超越补偿和预计节省的启动时间选择工作。复用收益上限 5 秒，无样本取零，被后到项超越的每个批次增加 1 秒。同分按就绪顺序。进程启动与等待在独立 goroutine 内，一轮结束即可补位。
4. 每个 Adapter 观察到输入、工具进展和最终结果时，按该轮独立记录。Server 接收进度、结果和控制回执。Web 读取协作轨迹时不需要访问记录库。
5. Server 保存结果与终态后确认。明确的委派会产生新执行。父会话选择等待时，所有直接子会话关闭并完成交接后才唤醒负责人。

## 续接与切换

Agent 是能力视图。对话续接使用该助手有权查看的消息和明确交付。原生线程按会话和助手隔离。Runtime 实例、工具、工作目录、业务范围或知识可见性发生不兼容变化时重建输入。原生会话与进程相互独立，进程回收后仍可按原生 ID 恢复。Claude 和 Codex 均复用兼容进程并支持软中断。Claude 在 Hook 里投递插话。Codex 每个常驻 App Server 绑定一个 Thread，按 Turn ID 发送插话和中断。两者通过本轮 Observer 将原生交互交给 Recorder，Server 只接收标准进度和执行结果。

## 错误与恢复

Server 异常对 Runtime 尽量等价于网络降速。Runtime 异常对 Server 按更换执行环境处理。连接中断后冻结新的启动，已运行的工作继续，完成回执留在内存。同一实例重连时先核对清单与未决停止，再开放新启动。Server 按注册名在 owners 下持久化当前实例与已被替换的实例，拒绝旧实例接管。

无法证明操作结果时标为未知，阻塞该助手的后续普通请求。用户核对现场后可放行。核对前先确认旧进程未在执行相关写操作。终态确认与 Record 持久化相互独立。

具体报文见[执行协议](EXECUTION.md)。配置与限制见[存储服务](STORAGE.md)。[验收范围](ARCHITECTURE-PLAN.md)区分当前覆盖与后续工作。
