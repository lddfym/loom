# 工作流

> 工作流是**数据，不是代码**：新增或修改流程不需要改二进制。它由两部分组成：
> **工作流程**（步骤、检查点、完成定义）与**工作目录设计**（文件布局、追加还是重写、
> 如何交接）。

## 1. 文件格式

```markdown
---
name: review
description: Read-only review with concrete evidence; no edits
when_to_use: Code review, design critique, or a second opinion before merging
version: 1
---

## Workflow: review

（正文：给模型的指令）
```

frontmatter 是刻意裁剪的 YAML 子集，只识别四个键，均为 `key: value`：

| 键 | 必填 | 用途 |
| --- | --- | --- |
| `name` | 否 | 工作流名；缺省取文件名，须匹配 `[A-Za-z0-9_-]{1,64}` |
| `description` | 否 | 列表展示 + 注入系统提示 |
| `when_to_use` | 否 | 帮助模型/人选择工作流 |
| `version` | 否 | 默认 `1`；参与内容哈希 |

正文不能为空。加载时计算 `sha256(name|version|body)[:12]` 作为 `Hash`，用于追溯
“这一轮用的是哪一版工作流”。

## 2. 发现与优先级

同名工作流按以下顺序覆盖：

```
<cwd>/.loom/workflows/*.md      项目级（随仓库走）
<loom home>/workflows/*.md      全局（跨项目）
workflows/*.md                  内置（go:embed）
```

`loom workflows --cwd DIR` 显示来源。`/workflow <name>` 或 `loom chat -w <name>`
切换当前会话的工作流；切换后下一轮生效，并触发原生线程以同一 resume id 重开
（系统提示变了，指纹随之变化）。

## 3. 内置工作流

| 名称 | 用途 | 关键约束 |
| --- | --- | --- |
| `default` | 日常编码、问答、探索 | 先读后写；journal 一行；结束时说清验证了什么 |
| `task-rsi` | 多步实现/调试/调研，方法本身也重要 | frame → plan → 追加证据 → checkpoint → verify → retro |
| `architecture-rsi` | Loom 自身架构审查与演进 | 只读提案与写实现分离；必须删东西或说明为何纯增量 |
| `review` | 只读评审 | 不改文件；结论必须有可复现的输入/状态 |

## 4. 工作目录设计（最重要的部分）

`loom init [DIR]` 生成并保证幂等：

```
WORKSPACE.md          稳定概览，极少修改
.loom/journal.jsonl    追加式事件日志，一行一个 JSON
.loom/workflows/      项目级工作流
notes/                长文笔记，一主题一文件，只增不改
tasks/<task>.md       每个任务一份活计划（复选框，不是散文）
handoffs/<task>-<n>.md 可恢复的状态快照
decisions.md          追加式决策记录：日期、决定、原因、否决项
```

三条纪律，直接对应“减少上下文反复加载”：

1. **追加，不重写。** journal、decisions、notes 历史不可改写；要修正就追加一条
   新的，并指向旧的。
2. **读尾部，不读全文。** `tail -n 50 .loom/journal.jsonl` 或按 task id grep；
   把整份日志读进上下文是最常见的浪费。
3. **日志膨胀时写摘要，不整理原文。** 新建 `notes/<topic>-summary-<date>.md`，
   在 journal 追加一条指针；旧文件保持原样。

### journal 行示例

```json
{"ts":"2026-12-04T18:20:00Z","task":"t-42","event":"frame","goal":"修复流式输出丢字","done_when":"go test ./internal/provider/claude -run TestStream 通过","risk":"假 CLI 与真实帧不一致"}
{"ts":"2026-12-04T18:31:00Z","task":"t-42","event":"verify","command":"go test ./...","exit":0}
```

只写“下一次需要知道的事”：做了什么、看到什么、下一步。不要贴大段原始输出，
长输出放 `notes/<task>-<step>.log`。

## 5. 系统提示如何拼装

`workflow.BuildSystemPrompt` 生成的稳定文本（顺序固定）：

```
You are "<agent>" — <description>.
<agent persona / 全局 base prompt>

## Loom session
Session / Working directory / Agents in this session
共享 transcript 是事实源；回答要自包含

## Talking to other agents        （仅多 agent）
@@<agent>: <message> 的规则与限制

## Active workflow: <name> (v<version>)
<description>
<正文>

## Working discipline
先验证再断言；持久状态写文件；只追加；读最小切片；冲突时提出更小的改动
```

这段文本参与 conversation 指纹。persona、工作流、cwd、权限模式任一变化都会导致
原生线程重开（带 resume id），但 transcript 不丢。

## 6. 自总结工作流（task RSI）

不需要预先设计所有流程。跑完一个任务后：

```bash
loom rsi distill last --name my-task
```

它读取会话 transcript，让模型输出一份带 frontmatter 的工作流草案，写到：

- 仓库有 `.loom/` → `<repo>/.loom/workflows/<name>.md`
- 否则 → `<loom home>/workflows/<name>.md`

已存在的文件默认不覆盖（加时间戳），`--force` 才覆盖。草案**不会自动启用**：
人工 review 后用 `-w <name>` 或 `/workflow <name>` 选择。

判断一份草案是否值得留下：

- 它是否减少了重复解释（每次都要重新交代的步骤）？
- 它是否规定了目录与追加策略，而不只是“要仔细”？
- 它的完成定义是否可被一条命令验证？
- 删掉它，任务会变慢吗？如果不会，就不要留。

## 7. 写一份新工作流

```markdown
---
name: migrate
description: Schema migration with reversible steps
when_to_use: Any change to persisted data layout
version: 1
---

## Workflow: migrate

### Working flow
1. Write the old→new mapping in `notes/migrate-<date>.md`.
2. Add a reader that accepts both shapes; verify with a fixture.
3. Backfill in batches; append one journal line per batch.
4. Only then delete the old reader.
5. `done_when`: a fresh process reads a migrated fixture; rollback command documented.

### Working directory design
- `notes/migrate-<date>.md` — mapping and rollback, append-only
- `.loom/journal.jsonl` — one line per batch: `{batch, rows, errors}`
- Do not read the whole migration log; `tail` the last batch.
```

要点：**步骤可验证、目录有约定、失败可恢复**。不要写“要小心”“要全面”这类无法执行的
形容词。
