# Loom — 需求与范围说明

> 状态：v0.1（2026-12-04），由需求原文整理，作为设计与实现的唯一基线。
> 本文只记录“要什么、为什么、验收什么”，不记录实现细节；实现见 `docs/DESIGN.md`。

## 1. 一句话

**Loom（织机）** 是一个本地优先的终端应用：把 Claude Code、Codex 等 coding CLI 当作可互换的“织线”，在一个持续生长的会话里自由换线、换模型、换 agent，并用 Markdown 工作流与 RSI 机制让应用自身和任务流程持续进化。

英文 tagline：**One conversation, many engines.**

## 2. 命名提案（待拍板）

| 名称 | 含义 | 与需求的对应 | 备注 |
| --- | --- | --- | --- |
| **Loom（织机）** ✅ 推荐 | 经线是会话与上下文，纬线是不同 CLI / agent，提花程序是 workflow | 换线不断布 = 切 CLI/模型保持上下文；多根线 = 多 agent；重织 = RSI | 短、好拼、`loom` 可作二进制名；与视频工具 Loom 同名，但语境不冲突 |
| **Jacquard（提花机）** | 用打孔卡片编程的织机，是现代计算机的先驱 | workflow 即“打孔卡片”，驱动织机织出复杂图案 | 含义最贴切，但偏长、难拼 |
| **Chorus（合唱）** | 多个声部共同完成一部作品 | 多 agent 对话、A2A 协作 | 强调“对话”，弱化“换引擎/工作流” |
| **Agora（广场）** | 城邦中公民公开辩论的场所 | 多个 agent 在同一会话中交谈 | 有“公共/多租户”的歧义，与本地单用户定位略偏 |

**默认按 `Loom` 推进**；最终名称由你拍板，改名只影响目录名、模块名与二进制名，不影响架构。

## 3. 目标与非目标

### 3.1 目标

1. **CLI 无关**：以统一抽象接入 Claude Code（第一期）、Codex（第二期），上层会话/历史/agent 逻辑不感知具体 CLI。
2. **一条不断裂的会话**：正常对话、打断、中途插入问题、复用 session、查看/选择/删除历史。
3. **运行中换引擎**：同一会话内切换模型、切换 CLI，尽量保持上下文。
4. **多 agent**：可同时运行多个 CLI 实例作为不同 agent；用户可与任一 agent 对话；agent 之间可互相发消息。
5. **工作流即文档**：工作流与工作目录约定沉淀为 Markdown，不固化为应用代码。
6. **RSI**：应用能按第一性原理（需求、架构合理性、简洁优雅、可读性）改进自身架构，也能从任务执行中提炼/改进工作流；不考虑向后兼容。

### 3.2 非目标（第一期明确不做）

- 前端 / Web / GUI / TUI 框架（只做终端 REPL + 子命令）。
- 分布式、远程 daemon、多机同步。
- 数据库 / 对象存储（只做本地文件）。
- 多租户、鉴权、协作编辑。
- 通用 MCP / Plugin 市场；只保留 CLI 原生能力透传。
- 向后兼容旧数据格式（RSI 允许重构数据结构，需提供迁移或明确废弃）。
- 计费、配额、企业策略。

## 4. 功能需求

编号用于设计、测试与 RSI 追踪。`MUST` = 第一期必须；`SHOULD` = 尽量；`MAY` = 可选。

### FR-1 CLI 接入与抽象

- **FR-1.1 MUST** 定义 `Provider` 抽象：打开会话、执行一轮、软中断、设置模型、关闭、能力声明、模型列表。
- **FR-1.2 MUST** 第一期实现 Claude Code 适配器（`claude` / `ducc` 均可配置），使用 `--input-format stream-json --output-format stream-json` 常驻进程。
- **FR-1.3 MUST** Provider 能力差异必须显式声明（流式、软中断、中途注入、运行中换模型、原生 resume），上层按能力降级，而不是假定所有 CLI 一样。
- **FR-1.4 SHOULD** 提供 Codex 适配器：`codex exec --json` 每轮一个进程 + `codex exec resume <id>` 续接；能力降级正确。
- **FR-1.5 MUST** 新增 CLI 只需实现适配器 + 注册配置，不改 engine / store / CLI 层。
- **FR-1.6 MUST** 启动失败、CLI 崩溃、协议异常要给出可诊断错误（stderr 尾部、退出原因），不能静默卡死。

### FR-2 会话与历史

- **FR-2.1 MUST** 新建会话、继续会话（按 ID 选择）、列出历史会话（标题、时间、agent、模型、最后一条消息摘要）。
- **FR-2.2 MUST** 追加式持久化消息（JSONL），支持查看完整历史与最近 N 条。
- **FR-2.3 MUST** 删除会话：交互式二次确认；`--force` 非交互；删除时停止该会话所有常驻进程。
- **FR-2.4 MUST** 软中断：中断当前 turn，但会话与 CLI 进程尽量存活；后续 turn 继续同一上下文。
- **FR-2.5 MUST** 中途插入问题（steer）：turn 运行中可追加消息。支持 hook 注入的 CLI 立即注入；不支持的 CLI 排队为紧随其后的 turn，并明确提示。
- **FR-2.6 MUST** 每个 turn 记录元数据（provider、model、耗时、token、错误、中断原因），可审计。
- **FR-2.7 SHOULD** 会话标题自动生成（首条用户消息），支持重命名。
- **FR-2.8 MAY** 导出会话为 Markdown。

### FR-3 模型与 CLI 热切换

- **FR-3.1 MUST** 会话内 `/model <name>` 切换当前 agent 的模型，下一轮生效，上下文不丢。
- **FR-3.2 MUST** 支持原生 `set_model` 的 CLI 直接热切换；不支持的 CLI 用“重启 + 原生 resume + 新模型”降级。
- **FR-3.3 MUST** 会话内 `/provider <name>` 切换当前 agent 的 CLI，上下文尽量保持：
  - 目标 CLI 有原生线程 → resume，并补发它未见过的新消息（context sync）。
  - 目标 CLI 无原生线程 → 用归一化 transcript 做一次 handoff 预置。
- **FR-3.4 MUST** 明确记录“上下文是原生续接还是 transcript 重放”，用户可查（`/status`、事件日志）。
- **FR-3.5 MUST** 切换失败时回滚到切换前状态，不破坏会话。

### FR-4 多 Agent 与 Agent 间对话

- **FR-4.1 MUST** 通过 `agents.json` 定义多个 agent：名称、描述、provider、model、system prompt（可引用文件）。
- **FR-4.2 MUST** 每个 agent 拥有独立的 CLI 进程/native 线程，但共享同一会话 transcript 与工作目录。
- **FR-4.3 MUST** 用户用 `@name <text>` 指定本轮由哪个 agent 回答；`/agent <name>` 切换默认 agent。
- **FR-4.4 MUST** agent 之间可发消息：assistant 输出中的 `[[delegate:name]] message` 或行首 `@@name message` 被编排器解析，投递给目标 agent 执行一轮，回复写入共享 transcript。
- **FR-4.5 MUST** A2A 有防循环机制：最大深度/最大轮数可配置，超限终止并记录原因。
- **FR-4.6 SHOULD** 新 agent 首次在会话中发言时，自动获得共享 transcript 的 handoff。
- **FR-4.7 MAY** `/broadcast <text>` 串行广播给所有 agent。

### FR-5 工作流（Markdown，不写死代码）

- **FR-5.1 MUST** 工作流是带 frontmatter 的 Markdown 文件：`name/description/when_to_use/version` + 正文指令。
- **FR-5.2 MUST** 内置工作流（随二进制 embed）：`default`、`task-rsi`、`architecture-rsi`、`review`。
- **FR-5.3 MUST** 支持项目级 `.loom/workflows/*.md` 与全局 `<data>/workflows/*.md`，优先级：项目 > 全局 > 内置。
- **FR-5.4 MUST** `/workflow list|show|use <name>` 切换会话工作流；切换后下一轮生效。
- **FR-5.5 MUST** 工作流包含两部分：**工作流程**（步骤、检查点、完成定义）与**工作目录设计**（哪些文件、追加还是重写、如何 handoff）。
- **FR-5.6 MUST** 提供 `loom init` 脚手架：创建 `WORKSPACE.md`、追加式 `.loom/journal.jsonl`、`notes/`、`tasks/`、`handoffs/`。
- **FR-5.7 MUST** 内置工作流示范“追加式日志优先”，避免每轮读取并结构化重写整份文档。
- **FR-5.8 SHOULD** 工作流可声明推荐 agent 组合，但不强制。

### FR-6 RSI（递归自我改进）

- **FR-6.1 MUST** RSI 分两条独立回路：
  - **架构 RSI**：对 Loom 自身代码/文档做第一性原理审查与重构。
  - **任务工作流 RSI**：从真实会话与 journal 中提炼、修订工作流 Markdown。
- **FR-6.2 MUST** 架构 RSI 的评估维度固定为：需求匹配、架构合理性、模块边界、简洁优雅、可读性、可测试性；**不考虑向后兼容**。
- **FR-6.3 MUST** `loom rsi review` 产出提案（不改代码）；`loom rsi evolve` 只在独立 git 分支上实施，跑测试，产出 diff 与演进记录。
- **FR-6.4 MUST** 安全护栏：要求工作区干净、禁止直接改主分支、追加式 `docs/rsi/EVOLUTION.md`、测试失败不得宣称成功、可一键丢弃分支。
- **FR-6.5 MUST** `loom rsi distill <session>` 从一次任务会话中提炼工作流草案到 `.loom/workflows/proposed-*.md`，人工确认后启用。
- **FR-6.6 MUST** RSI 的“宪法”（不可变原则）与“当前架构说明”是版本化文档，RSI 只能在其约束内修改结构。
- **FR-6.7 SHOULD** 记录每次 RSI 的输入快照（commit、文档哈希）、提案、决策、结果，形成可回溯链条。

## 5. 非功能需求

- **NFR-1 简化**：单进程、单用户、本地文件；核心代码不引入第三方运行时依赖（Go 标准库优先）。
- **NFR-2 可读**：模块边界清晰；`domain` 不依赖基础设施；provider 适配器不依赖 engine。
- **NFR-3 可测**：核心逻辑可用 fake provider 单测；真实 CLI 只做少量 smoke。
- **NFR-4 可恢复**：进程崩溃/应用重启后，凭 native session id 与 transcript 恢复；JSONL 追加不破坏历史。
- **NFR-5 可观测**：每轮有事件日志；错误含 stderr 尾部；`/status` 展示 live 进程与线程映射。
- **NFR-6 可移植**：Linux/macOS 优先；进程组逻辑按平台分文件；Windows 降级为杀直接子进程。

## 6. 验收场景（端到端）

1. `loom ask "..."` 新建会话并得到流式回复；`loom sessions` 能看到；`loom history <id>` 完整。
2. 交互中 Ctrl-C / `/cancel` 中断长回答，随后继续提问，模型仍记得中断前内容。
3. 长回答过程中输入一段文字，作为插入问题被处理（Claude 立即注入；其他 CLI 紧随其后）。
4. `/model <name>` 后继续提问，模型切换且能引用前文。
5. `/provider codex`（或第二个 Claude provider 配置）后继续提问，新引擎能引用切换前内容（handoff 生效），`/status` 显示“transcript replay”。
6. `@reviewer 看一下这个设计` 由 reviewer 回答；reviewer 输出 `[[delegate:main]] ...` 后 main 被触发并回复，transcript 中两条都在。
7. `/workflow use task-rsi` 后，agent 按工作流要求写 journal、做 handoff；重启应用后 `/resume` 继续遵守同一工作流。
8. `loom rsi review` 生成提案；`loom rsi evolve` 在分支上修改并通过 `go test ./...`，`EVOLUTION.md` 追加记录；`git diff main` 可审查。
9. `loom rm <id> --force` 删除目录并停止相关进程；再次查询返回不存在。

## 7. 关键设计约束（需求层面）

- **会话是唯一事实源**：所有 agent/CLI 共享同一份追加式 transcript；native 线程只是它的“缓存视图”。
- **一切可降级**：能力缺失时退化为 transcript 重放 / 下一轮投递，不允许“因为 CLI 不支持所以功能不可用”。
- **工作流是数据不是代码**：新增工作流不改二进制；只有需要新能力时才改代码。
- **RSI 不是自动乱改**：提案与实施分离，实施必须可审查、可回滚、有测试证据。

## 8. 待确认问题（实现中采用默认值，可随时调整）

1. 默认 CLI 用 `claude` 还是本机 `ducc`？（默认 provider 名 `claude`，命令自动探测：`ducc` 存在则优先，可用环境变量覆盖。）
2. A2A 是否需要“自动回传并让发起者继续消化”？（v1 默认单跳投递，回复进入共享 transcript，不自动回环。）
3. 删除会话是否要软删除（trash）？（v1 硬删除 + 二次确认；目录可直接备份。）
4. 工作流是否需要版本锁？（v1 记录名称+内容哈希到会话事件，不锁。）
