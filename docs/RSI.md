# RSI：递归自我改进

> 目标不是“自动改代码”，而是把**改进方法本身**固定下来：从第一性原理审查、提案与实施
> 分离、证据可复核、失败不掩盖。两条回路共用 `internal/rsi`，但输入与护栏不同。

## 1. 两条回路

```
架构 RSI：  review（只读） → proposal.md → 人工确认 → evolve（分支） → build/test → EVOLUTION.md
任务 RSI：  session transcript → distill → candidate workflow.md → 人工 review → 选择启用
```

共同点：

- 都通过 `engine` 驱动一次普通会话，因此可以用 `loom history <session>` 完整回看。
- 都不自动 commit、不自动 merge、不自动启用。
- 都把“方法”写在文档里：`docs/rsi/CONSTITUTION.md`、`workflows/architecture-rsi.md`，
  二进制里只有提示模板与 git 护栏。

## 2. 架构 RSI

### 2.1 评估维度（固定顺序）

1. **需求匹配**：每个包能否追溯到 `REQUIREMENTS.md` 的 FR/NFR？追溯不到就删除或说明。
2. **边界合理性**：依赖方向是否符合 `docs/ARCHITECTURE.md`？适配器导入 store、
   engine 导入具体适配器，都是缺陷。
3. **简洁**：两个模块能否合一？接口能否消失？新人改一处代码要记住几个概念？
4. **可读性**：命名、文件大小、测试名。读者能否在搜索前猜到改动落点？
5. **可测试性**：能否只用 fake provider + 临时目录验证？不能通常意味着边界错了。

**向后兼容不在评估范围内。** 结构错了就删；迁移成本写进提案，而不是用来否决删除。

### 2.2 review（只读）

```bash
loom rsi review [--repo DIR] [-a AGENT] [-p PROVIDER] [-m MODEL]
```

- 以 `permission_mode=plan` 运行，模型不允许写文件。
- 读取 `docs/rsi/CONSTITUTION.md`、`REQUIREMENTS.md`、`docs/ARCHITECTURE.md`、
  `workflows/architecture-rsi.md`。
- 产出一份完整 Markdown（诊断、目标结构、删除清单、迁移步骤、风险、范围外），
  Loom 写到 `docs/rsi/proposals/<timestamp>-architecture.md`。
- 每条发现必须引用 `path:line` 与具体代价（bug 类型、改动摩擦、上下文体积）。

`review` 失败（无文本、CLI 错误）不会产生提案文件。

### 2.3 evolve（写实现）

```bash
loom rsi evolve --apply [--branch rsi/20261204-190000] [--repo DIR]
```

执行顺序（`internal/rsi/rsi.go:141`）：

1. 检查 `--apply`；没有就拒绝——这是写阶段，必须是显式动作。
2. 校验仓库（`go.mod` 包含 `module loom`）。
3. 要求 `git status --porcelain` 为空；脏工作区直接拒绝。
4. 创建并切到 `rsi/<timestamp>`（或 `--branch`）。
5. 取 `docs/rsi/proposals/` 中最新提案；没有提案则要求模型先做一次短审查。
6. 驱动模型在分支上实施；提示明确禁止 commit、禁止切分支。
7. Loom 自己运行 `GOTOOLCHAIN=local go build ./...` 与 `go test ./...`。
8. 无论成功失败，追加一条 `docs/rsi/EVOLUTION.md`（时间、分支、会话、提案、
   build/test、失败输出尾部、状态：等待人工 review）。
9. 返回结果：失败时保留分支并以非零退出，**不宣称成功**。

人工随后：`git diff` → review → 自己 commit/merge，或直接删分支。

### 2.4 安全边界

| 风险 | 护栏 |
| --- | --- |
| 自动改坏自己 | 提案与实施分离；实施必须 `--apply` |
| 主分支被污染 | 干净工作区检查 + 强制独立分支 |
| 掩盖失败 | build/test 由 Loom 执行，失败输出写入 EVOLUTION |
| 无法回滚 | 不 commit/不 merge；分支可整条丢弃 |
| 规则被自我修改 | `CONSTITUTION.md` 本身是 review 的输入，evolve 提示禁止改它 |
| 大改无法审查 | 提案要求“独立可测的迁移步骤”，每步都要 build/test |

## 3. 任务工作流 RSI

### 3.1 运行中自省（task-rsi）

`task-rsi` 工作流要求每个任务结束时写 `notes/<task>-retro.md`：

1. 哪一步被重复或重新推导？能否变成检查项？
2. 哪次读取是浪费的？什么索引/摘要能避免？
3. 当前工作流哪条指令被忽略或含糊？
4. 提出**一条**具体修改（一句话、目录变化或检查），不静默应用。

### 3.2 distill（会话 → 工作流草案）

```bash
loom rsi distill <session-id|last> [--name NAME] [--out PATH] [--force]
```

- 读取 transcript，截断到约 24k 字符，要求模型只输出一份完整 Markdown 工作流：
  frontmatter + 步骤（每步带可观察检查）+ 目录布局 + 失败模式 + 完成定义。
- 名称优先级：`--name` > 模型 frontmatter 的 `name` > `distilled-<session8>`。
- 输出位置：仓库有 `.loom/` → `<repo>/.loom/workflows/<name>.md`；
  否则 `<loom home>/workflows/<name>.md`；显式 `--out` 优先。
- 已存在不覆盖：自动加时间戳；`--force` 才覆盖。
- 草案**不自动启用**。review 后用 `-w <name>` 或 `/workflow <name>` 选择。

## 4. 状态

```bash
loom rsi status [--repo DIR] [--json]
```

显示：仓库、当前分支、工作区是否干净、提案列表、工作流草案列表、EVOLUTION 条数与
最后一条时间。`status` 不调用模型，可随时运行。

## 5. 什么时候值得跑 RSI

- 连续几次改动都落在同一批文件，且每次都要重新理解同一段代码 → 边界可能错了。
- 同一个工作流被反复绕开 → 不是模型不听话，而是流程不可执行。
- 一次任务结束后，你发现“下次还要再讲一遍” → `distill`。
- 删掉一个包/接口后没有测试失败 → 它本来就不该存在。

不建议：功能刚写完就 review（噪声大）；工作区有未提交改动时 evolve；
把 distill 当成自动文档生成器（草案需要人判断）。
