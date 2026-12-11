# Loom（织机）

**One conversation, many engines.**

Loom 是一个本地优先的终端应用：把 Claude Code、Codex 等 coding CLI 当作可互换的“织线”，
在一条持续生长的会话里自由换线、换模型、换 agent，并用 Markdown 工作流与 RSI 机制
让应用自身和任务方法持续进化。

> 经线是会话与上下文，纬线是不同的 CLI 与 agent，提花程序是 workflow，重织是 RSI。
> 换线不断布，是这个名字的全部含义。

- 单二进制、纯 Go 标准库、无数据库、无前端、无服务端。
- Claude Code 适配器已用真实 CLI（`ducc`）验证，`claude` 走同一协议；Codex 适配器覆盖基本路径。
- 需求基线见 [`REQUIREMENTS.md`](REQUIREMENTS.md)，设计见 [`docs/DESIGN.md`](docs/DESIGN.md)。

## 它解决什么问题

同时用几个 coding agent 时，真正麻烦的不是“调用模型”，而是：

1. 一个会话里换了模型/CLI，前文就丢了；
2. agent 之间只能由人复制粘贴；
3. 方法论散落在聊天记录里，下次还得重新讲一遍；
4. 应用自己也无法被“第一性原理”地持续改进。

Loom 的答案是把这四件事都收敛到**一份追加式 transcript** 上：

- 所有 agent、所有 CLI 共享同一条会话记录；CLI 的原生线程只是它的缓存视图。
- 切换 CLI 时，新引擎要么用原生 resume，要么收到它未见过消息的增量交接。
- agent 之间用一行 `@@name: message` 投递任务，回复写回同一条 transcript。
- 工作流是 Markdown，不是代码；新增流程不用重新编译。
- RSI 有两条回路：改应用架构、改任务工作流，都在人类门禁下进行。

## 快速开始

要求 Go 1.22+，以及至少一个可用的 CLI（`claude`、`ducc`，或 `codex`）。

```bash
git clone <repo> loom && cd loom
go build -o bin/loom .

# 第一次运行会生成 .loom/ 下的三个配置文件
./bin/loom providers          # 哪个 CLI 可用、支持哪些能力
./bin/loom ask "用三句话解释这个仓库的结构"
./bin/loom chat               # 进入交互
```

默认数据目录是当前目录下的 `.loom/`，可用 `--home DIR` 或 `LOOM_HOME` 改到别处。
`providers` 显示 `missing` 说明二进制不在 `PATH`，用环境变量指定即可：

```bash
export LOOM_CLAUDE_BIN=/path/to/ducc
export LOOM_PROVIDER=ducc
```

### 交互示例

```text
$ loom chat
loom 0.1.0 · session 3f2a1c08
agent main · claude/sonnet · workflow default
cwd   /home/me/project

main> 看一下 internal/engine 的锁粒度
...
main> @reviewer 复核上面的结论，只挑最弱的一点
[reviewer]
...
reviewer> @@main: 你已经验证过并发写了吗？
[main (delegated)]
...
```

运行中按 Ctrl-C 中断当前 turn（进程与上下文保留）；turn 运行中直接输入文字会作为
**插入问题**（steer）送入模型。空闲时连按两次 Ctrl-C 退出。

## 命令

| 命令 | 作用 |
| --- | --- |
| `loom chat` | 交互 REPL（终端下的默认命令） |
| `loom ask "<prompt>"` | 执行一轮并输出，可 `--json` 输出 NDJSON 事件 |
| `loom sessions [--json]` | 历史会话：标题、时间、agent、模型、消息数 |
| `loom history <id> [--limit N] [--preview N]` | 查看 transcript；`--events` 看审计事件 |
| `loom show <id>` | 会话详情：线程映射、handoff 次数、最近事件 |
| `loom rm <id> [--force]` | 删除会话及其沙箱 |
| `loom rename <id> "<title>"` | 重命名 |
| `loom agents` / `providers` / `models` | 当前配置与能力 |
| `loom workflows [--cwd DIR]` | 列出可见工作流及来源 |
| `loom init [DIR]` | 生成 `WORKSPACE.md`、`.loom/journal.jsonl`、`notes/` 等 |
| `loom status <id>` | 会话元数据、原生线程、live 进程 |
| `loom rsi ...` | 架构/工作流 RSI（见下） |

会话参数可写在命令前或后，`<id>` 支持 `last` 与唯一前缀：

```bash
loom ask -s 3f2a "继续"
loom history last --events
loom chat -s 3f2a -a reviewer -m opus
```

REPL 内：`/new /sessions /resume /history /agent /agents /model /provider /workflow
/status /cancel /steer /title /export /init /delete /quit`。

## 配置

`.loom/config.json`：

```json
{
  "default_provider": "claude",
  "default_agent": "main",
  "default_workflow": "default",
  "permission_mode": "bypassPermissions",
  "turn_timeout_seconds": 1800,
  "max_followups": 5,
  "a2a": { "enabled": true, "max_depth": 3, "max_turns": 8 }
}
```

`.loom/providers.json` 定义 CLI 实例。`type` 选择适配器，`command` 是实际可执行文件，
因此同一适配器可以实例化多次（例如 `claude` 与 `ducc` 并存）：

```json
{
  "default": "ducc",
  "providers": {
    "ducc": {
      "type": "claude",
      "command": "ducc",
      "default_model": "DeepSeek-V4.1-Flash",
      "models": ["DeepSeek-V4.1-Flash"],
      "permission_mode": "bypassPermissions"
    },
    "codex": {
      "type": "codex",
      "command": "codex",
      "permission_mode": "workspace-write"
    }
  }
}
```

`.loom/agents.json` 定义参与者。多个 agent 共享会话与工作目录，但各有独立进程/原生线程：

```json
{
  "default": "main",
  "agents": [
    { "name": "main", "provider": "ducc", "description": "generalist; chairs the session" },
    {
      "name": "reviewer",
      "provider": "ducc",
      "description": "strict reviewer; reads before agreeing",
      "system_prompt_file": "reviewer.md"
    }
  ]
}
```

`system_prompt_file` 相对配置文件所在目录。更多示例见 [`examples/`](examples/)。

环境变量：`LOOM_HOME`、`LOOM_PROVIDER`、`LOOM_AGENT`、`LOOM_MODEL`、`LOOM_WORKFLOW`、
`LOOM_TIMEOUT`、`LOOM_CLAUDE_BIN`、`LOOM_CODEX_BIN`。

## 模型与 CLI 热切换

```text
main> /model opus          # 支持 set_model 的 CLI 原地切换，进程与上下文不动
main> /provider codex      # 换 CLI：原生线程保留；下次切回来只补发增量
main> /status              # 看每个 (agent, provider) 原生线程的 last_seq / handoffs
```

能力不足时自动降级：没有 `set_model` 就“关闭 + 原生 resume + 新模型”；没有原生线程就
用 transcript 做一次 handoff。降级路径会写进 `events.jsonl`，不静默发生。

## 多 Agent

- 用户侧：`@reviewer 请复核`（只路由，不产生额外消息），`/agent reviewer` 改变默认发言者。
- agent 侧：输出行首写 `@@reviewer: 请检查锁粒度`，或 `[[delegate:reviewer]] ...`。
- 每次投递生成目标 agent 的一轮回复，写入共享 transcript；深度默认上限 3，单轮投递上限 8。
- 新 agent 第一次发言时自动收到 transcript 交接；已有原生线程只收增量。
- `-p/-m` 只覆盖**本轮发言的 agent**；被 `@` 或被 delegate 的 agent 使用各自配置。
  多 agent 共用同一个 CLI 时，把 `default_provider` 设为它（或 `export LOOM_PROVIDER=...`），
  而不是只传一次 `-p`。

协议细节见 [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)。

## 工作流即文档

工作流是带 frontmatter 的 Markdown，注入系统提示，不进入代码分支：

```markdown
---
name: review
description: Read-only review with concrete evidence; no edits
when_to_use: Code review, design critique, or a second opinion before merging
version: 1
---

## Workflow: review
...
```

加载优先级：`<cwd>/.loom/workflows/` > `<home>/workflows/` > 内置
（`default`、`task-rsi`、`architecture-rsi`、`review`）。

内置工作流示范了两件容易被忽略的事：**工作流程**与**工作目录设计**。例如 journal 只追加、
只读尾部，避免每轮把整份文档读进上下文再结构化重写。见 [`docs/WORKFLOWS.md`](docs/WORKFLOWS.md)。

## RSI（递归自我改进）

```bash
loom rsi status                     # 提案/草案/演进记录概览
loom rsi review                     # 只读审查（plan 模式），写 docs/rsi/proposals/*.md
loom rsi evolve --apply             # 在 rsi/<timestamp> 分支实施提案，跑 build/test
loom rsi distill last --name tdd    # 把一次会话提炼为工作流草案
```

护栏：审查与实施分离；实施必须干净工作区 + 独立分支；测试失败不得宣称成功；
不自动 commit/merge；工作流草案不自动启用。约束写在
[`docs/rsi/CONSTITUTION.md`](docs/rsi/CONSTITUTION.md)，演进记录追加在
[`docs/rsi/EVOLUTION.md`](docs/rsi/EVOLUTION.md)。详见 [`docs/RSI.md`](docs/RSI.md)。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [`REQUIREMENTS.md`](REQUIREMENTS.md) | 需求基线、验收场景、非目标 |
| [`docs/DESIGN.md`](docs/DESIGN.md) | 设计说明：接口、切换、A2A、数据布局、取舍 |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | 当前代码结构（RSI 的输入） |
| [`docs/PROVIDERS.md`](docs/PROVIDERS.md) | 协议细节与新增适配器指南 |
| [`docs/WORKFLOWS.md`](docs/WORKFLOWS.md) | 工作流格式、优先级、目录约定 |
| [`docs/RSI.md`](docs/RSI.md) | 两条 RSI 回路与安全边界 |
| [`docs/RESEARCH.md`](docs/RESEARCH.md) | 同类项目调研结论 |
| [`research/`](research/) | 原始调研笔记 |

## 测试

```bash
go build ./...
go test ./...
```

核心逻辑用 fake provider 与临时目录单测；Claude 适配器用假 CLI 脚本验证协议；
Codex 适配器验证 argv 与能力声明。真实 CLI 的 smoke 测试默认跳过：

```bash
LOOM_REAL_CLI=ducc LOOM_REAL_MODEL=DeepSeek-V4.1-Flash go test ./internal/provider/claude -run TestRealCLI -v
```

## 范围

第一期明确不做：前端/GUI、分布式与远程 daemon、数据库、多租户鉴权、插件市场、
向后兼容旧数据格式。理由与取舍见 `REQUIREMENTS.md` §3.2 与 `docs/DESIGN.md` §11。
