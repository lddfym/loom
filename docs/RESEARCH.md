# 调研结论

> 原始笔记（含 `path:line` 证据与 UNVERIFIED 标注）在 [`research/`](../research/)：
> `notes-protocols.md`、`notes-orchestration.md`、`notes-workflow-rsi.md`。
> 本文只保留影响 Loom 设计的结论。

## 1. 调研范围

| 项目 | 看什么 | 结论 |
| --- | --- | --- |
| `coder/agentapi` | PTY + HTTP/SSE 包装 CLI | 反面教材：屏幕抓取不可靠 |
| `claude-agent-sdk-python` | Claude Code stream-json / control 协议 | 第一期适配器的协议依据 |
| `openai/codex` | `exec --json` 与 app-server JSON-RPC | 第二期适配器；app-server 是升级路径 |
| `claude-squad` | tmux + git worktree + 多实例 | 进程/工作区隔离可借鉴，状态抓取不可取 |
| `opencode` | 大型 TS monorepo 的会话/事件设计 | 只借数据契约，不复制框架 |
| `ruvnet/claude-flow` | swarm、workflow、flywheel | 大部分“智能”是营销；flywheel 门禁值得借 |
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

**Loom 的选择**：这些细节全部封在 `internal/provider/claude`，engine 只看到能力矩阵。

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
3. `write temp → rename` 用于 meta；JSONL 只 `O_APPEND`；一个 session 一个 turn（`ErrBusy`）。
4. 不做每 agent 一个 worktree（v1）：共享 cwd + 工作流约束，避免复杂度；留给 RSI 评估。

## 6. claude-flow：营销与真实机制

可复核的部分：

- “15 agent swarm” 的 worker 是 `setTimeout` 占位；“consensus” 是随机数；“HNSW 加速”
  背后是内存 `Map`。这些不能作为设计依据。
- 真正值得借的是 **flywheel 的门禁合取**：held-out 提升、anchor 不退步、drift 可接受、
  replay 可复现、canary 不更差，全部满足才允许晋级；提案者与晋级者分离；receipt 不可变。
- 工作流定义按用途分裂：Markdown 给判断，JSON/JS 给确定性 fan-out，YAML 只是元数据。
  这支持了 Loom “工作流是 Markdown 数据”的选择。

**Loom 的选择**：不复制 swarm 运行时；只保留“提案/实施/人工合并”的骨架与证据要求。
受单机定位限制，v1 不做离线 A/B 与统计显著性，用 build/test + 人工 review 作为门禁。

## 7. claude-code-router：注册表与降级

- 有序策略链（custom → profile → rules → client model → built-in → default），首个匹配生效；
- 注册表以 `(provider, model, protocol)` 为键，歧义显式报错而不是静默选一个；
- 配置在加载期编译成诊断，而不是请求期才失败；
- fallback 只对可重试错误（429/408/409/5xx）生效，4xx 直接失败。

**Loom 的选择**：provider 注册表 + 显式能力 + 启动期可用性检查；
`loom providers` 直接显示 `missing` 与原因，不在 turn 里才发现。

## 8. 最终设计取舍

| 决策 | 依据 |
| --- | --- |
| 共享 transcript 为唯一事实源，原生线程只是视图 | 跨 CLI 切换必须能重建上下文 |
| `Thread.LastSeq` + delta / handoff | 避免每次切换全量重放，又不丢消息 |
| 能力矩阵 + 降级，而不是统一成最小公倍数 | Claude 的软中断/注入不应被 Codex 拖平 |
| 一个 session 一个 turn，busy 时输入变 steer | 多 agent 递归下仍需确定性 |
| A2A 只做单跳投递、有深度/轮数上限 | 避免 agent 回环与成本失控 |
| 工作流是 Markdown，目录约定写进工作流 | 方法演进而不用重新编译 |
| RSI 提案/实施分离、分支隔离、不自动合并 | 自我修改必须有可回滚的证据链 |
| 标准库、单二进制、本地文件 | 明确非目标，拒绝框架化 |

## 9. 仍未验证 / 后续

- Claude `initialize` 响应结构、`--resume` 是否受 cwd 限制；
- Codex app-server 的 `turn/steer` 语义与逐工具权限回调；
- 不同 CLI 版本对 flags 的兼容性——适配器启动时应做一次廉价握手探测；
- 多 agent 共享 cwd 的文件冲突：v1 用工作流约束，是否值得 per-agent worktree 留给 RSI。
