# 调研结论

> 原始笔记（含 `path:line` 证据与 UNVERIFIED 标注）在 [`research/`](../research/)：
> `notes-protocols.md`、`notes-orchestration.md`、`notes-workflow.md`。
> 本文只保留影响 Loom 设计的结论。

## 1. 调研范围

| 项目 | 看什么 | 结论 |
| --- | --- | --- |
| `coder/agentapi` | PTY + HTTP/SSE 包装 CLI | 反面教材：屏幕抓取不可靠 |
| `claude-agent-sdk-python` | Claude Code stream-json / control 协议 | 第一期适配器的协议依据 |
| `openai/codex` | `exec --json` 与 app-server JSON-RPC | 第二期适配器；app-server 是升级路径 |
| `claude-squad` | tmux + git worktree + 多实例 | 进程/工作区隔离可借鉴，状态抓取不可取 |
| `opencode` | 大型 TS monorepo 的会话/事件设计 | 只借数据契约，不复制框架 |
| `ruvnet/claude-flow` | agent、workflow | Markdown 适合描述由 agent 判断的步骤 |
| `musistudio/claude-code-router` | 模型路由、能力探测、fallback | 有序策略链 + 显式能力，不做 transformer 注册表 |

## 2. agentapi：为什么不能用屏幕抓取

它用一个常驻 PTY 子进程 + HTTP 服务，把终端渲染结果 25ms 轮询成“消息”。结果是：
工具调用、token 流、session id、usage、权限、图片全部丢失；TUI 一改版映射就坏；
中断只能往 PTY 写 Ctrl-C；所谓“保存状态”保存的是抓取到的文本，不是可 resume 的会话。

**Loom 的选择**：只接结构化事件流；抓取类方案最多作为某个适配器的内部实现，且有测试。

## 3. Claude Code：协议事实

- 常驻进程：`claude -p --input-format stream-json --output-format stream-json --verbose`，
  stdin 全程打开，一帧 user 进、一帧 result 出。
- 输入帧 `{"type":"user","message":{...}}`；输出关心 `system/init`、`assistant`、`result`、
  `control_request/response`。
- 控制请求是**带内**的：`initialize`、`set_model`、`interrupt`，用 `request_id` 配对。
- `--resume <id>` 只在进程必须重启时使用（崩溃/应用重启/系统提示变化）。
- hook 回调是 turn 运行中注入文本的唯一稳定通道：`UserPromptSubmit`、`PreToolUse`、
  `PostToolUse`、`PostToolUseFailure`、`Stop`；`Stop` 用 `decision=block` 让循环继续。
- 中断后进程与原生 session 仍在，这是“软中断”能成立的原因。

**Loom 的选择**：这些细节全部封在 `internal/harness/claude`，engine 只看到能力矩阵。

## 4. Codex：能力更窄，路径清晰

`codex exec --json` 是每轮一个进程，`thread.started.thread_id` 可用
`codex exec resume <id>` 续接。因此：

- 有原生 resume，但没有软中断、没有中途注入、不能 live 换模型；
- 中断只能杀进程组，且 interrupted turn **不发终止事件**，包装层必须自己合成“已中断”；
- 常驻 app-server（JSON-RPC：`thread/start`、`turn/start`、`turn/steer`、`turn/interrupt`）
  才能补齐这些能力，是明确升级路径。

**Loom 的选择**：v1 用 `exec`，如实声明 4 个 false，由 engine 降级；不为了对齐 Claude
而伪造能力。

## 5. claude-squad / opencode：编排层该拥有什么

- claude-squad 的 `Instance = 标题 + 路径 + 分支 + tmux` 说明“一个 agent 一个工作区”可行，
  但它的状态靠抓取 pane 文本、自动回车批准权限、`state.json` 双写无锁——都不能抄。
- opencode 的“durable facts vs ephemeral deltas”分界值得抄：只持久化 turn/item 的终态，
  流式增量留在内存；而 Effect/Drizzle/迁移体系是产品级复杂度，不适用于单机 Go 应用。

**Loom 的选择**：

1. 应用拥有**进程、会话身份、事件日志、seq**；模型调用、工具、权限、压缩交给 CLI。
2. 持久化只写 message 与 turn event，不写流式 delta。
3. `write temp → rename` 用于 meta；JSONL 只 `O_APPEND`；一个 session 一个批次（`ErrBusy`）。
4. 不做每 agent 一个 worktree（v1）：共享 cwd + 工作流约束，避免复杂度。

## 6. claude-flow 的工作流定义

claude-flow 用 Markdown 表达需要 agent 判断的步骤，用 JSON 或 JS 编排确定性任务。
Loom 将工作流写成 Markdown，由 agent 读取执行。进程管理、委派次数限制等确定性约束由 Go 代码负责。

## 7. claude-code-router：注册表与降级

- 有序策略链（custom → profile → rules → client model → built-in → default），首个匹配生效；
- 注册表以 `(provider, model, protocol)` 为键，歧义显式报错而不是静默选一个；
- 配置在加载期编译成诊断，而不是请求期才失败；
- fallback 只对可重试错误（429/408/409/5xx）生效，4xx 直接失败。

**Loom 的选择**：provider 注册表 + 显式能力 + 启动期可用性检查；
执行机可用 `loom-runtime --list` 预览本地候选工具。

## 8. 最终设计取舍

| 决策 | 依据 |
| --- | --- |
| 共享 transcript 为唯一事实源，原生线程只是视图 | 跨 CLI 切换必须能重建上下文 |
| `Thread.LastSeq` + delta / handoff | 避免每次切换全量重放，又不丢消息 |
| 能力矩阵 + 降级，而不是统一成最小公倍数 | Claude 的软中断/注入不应被 Codex 拖平 |
| 一个 session 一个批次，busy 时输入变 steer | 同一助手按顺序收件 |
| A2A 显式投递，有深度和轮数上限 | 避免 agent 回环与成本失控 |
| 工作流是 Markdown，目录约定写进工作流 | 方法演进而不用重新编译 |
| 标准库、单二进制、本地文件 | 明确非目标，拒绝框架化 |

## 9. 仍未验证 / 后续

- Claude `initialize` 响应结构、`--resume` 是否受 cwd 限制；
- Codex app-server 的 `turn/steer` 语义与逐工具权限回调；
- 不同 CLI 版本对 flags 的兼容性——适配器启动时应做一次廉价握手探测；
