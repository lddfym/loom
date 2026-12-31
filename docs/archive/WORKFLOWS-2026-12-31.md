# 工作流

> 全局工作流可直接修改，无需重新编译。内置模板随程序编译发布。每份工作流包含
> **工作流程**（步骤、检查点、完成定义）与**工作目录设计**（文件布局、追加还是重写、
> 如何交接）。

在会话中选择「无工作流」或使用保留名 `none` 时，Loom 跳过工作流正文，保留会话信息与助手指令。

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
<loom home>/workflows/*.md      全局（跨项目）
internal/server/knowledge/builtin/*.md  内置（go:embed）
```

在 Web 输入框下方选择工作流。选择作用于当前成员，从下一轮生效。

## 3. 内置工作流

| 名称 | 用途 | 关键约束 |
| --- | --- | --- |
| `default` | 日常编码、问答、探索 | 先读后写；journal 一行；结束时说清验证了什么 |
| `review` | 只读评审 | 不改文件；结论必须有可复现的输入/状态 |

## 4. 工作目录设计（最重要的部分）

在成员设置中勾选初始化后，Runtime 在执行前补齐以下结构。重复初始化会保留已有文件。

```
WORKSPACE.md          稳定概览，极少修改
.loom/journal.jsonl    追加式事件日志，一行一个 JSON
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
{"ts":"2026-12-04T18:20:00Z","task":"t-42","event":"frame","goal":"修复流式输出丢字","done_when":"go test ./internal/runtime/harness/claude -run TestConversationHandshakeAndTurn 通过","risk":"假 CLI 与真实帧不一致"}
{"ts":"2026-12-04T18:31:00Z","task":"t-42","event":"verify","command":"go test ./...","exit":0}
```

只写“下一次需要知道的事”：做了什么、看到什么、下一步。不要贴大段原始输出，
长输出放 `notes/<task>-<step>.log`。

## 5. 系统提示如何拼装

Server 在准备首批输入时读取当前成员的工作流。`collaboration/plan.go` 组织材料，再由交互策略的 `Build` 生成系统指令和本轮输入。

- `text/v1` 在 [standard/policy.go](../../internal/server/policies/interaction/standard/policy.go) 中组合身份、全局和成员指令、技能、群信息、工作流及工作纪律。工作流选为 `none` 时跳过工作流正文。
- `hybrid/v2` 复用标准构建逻辑。实际启用发言工具时，再追加[工具协作模板](../../internal/server/policies/interaction/hybrid/prompt.tmpl)。
- 后续追加沿用当前轮次的策略。新轮次若系统指令摘要变化，Server 会放弃旧原生绑定并按可见历史重建输入。工作流只提供指令，实际工具权限由本轮授权和执行机配置决定。

完整分布见[提示词来源](../implementation/CODE-MAP.md#提示词从哪里来)。

## 6. 写一份新工作流

在「资源库 → 工作流」新建 `check`，或在 Server 的 `<loom home>/workflows/check.md` 中写入以下内容。

```markdown
---
name: check
description: 复现故障并验证修复
when_to_use: 已有可复现的错误报告
version: 1
---

1. 用最小输入复现问题，记录预期结果和实际结果。
2. 添加能触发该问题的测试，确认它在修复前失败。
3. 修复后重跑该测试和相关测试，报告命令与结果。
4. 将复现命令和验证结果追加到 .loom/journal.jsonl，长输出放在 notes/。
```

在会话的工作流列表中选择 `check`。
