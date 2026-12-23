# Loom（织机）

**Loom 是面向 AI 的知识、上下文与协作管理系统。**

在 Loom 的[产品目标](requirements/PRODUCT.md#产品目标)中，**[Agent 是能力视图](docs/CONCEPTS.md#agent-是能力视图)**。点名一位助手，就能复用它的专长。它通过[统一知识索引](docs/DESIGN.md#统一知识索引)查找分散在各处的资料和方法，根据当前任务选择适用的知识和工具，与其他成员协作，并把验证过的方法留给后续任务。

[系统设计](docs/DESIGN.md#系统边界)分为两个系统。知识管理系统维护可复用的资料索引。实时协作系统组织会话、调度助手，并为每轮工作准备所需的上下文。

## 当前版本

Loom 提供本地运行的多助手工作台，通过 Web 页面管理会话与资源。你可以在同一条会话里切换 Claude Code、Codex、模型和 agent，用 Markdown 工作流复用协作步骤。

- **跟踪交付**。普通会话可原地转为任务，子任务分别推进，交付结果回到父会话。
- **复用专长**。在资源库创建全局助手，按问题匹配知识条目的说明、适用范围与出处。
- **继续对话**。所有 agent 共享一份追加式会话记录。切换 CLI 时，新线程收到近期对话，已有线程只补充未见过的消息。
- **委派任务**。agent 用一行 `@name 任务` 投递任务，回复写回同一份会话记录。
- **复用工作流**。把步骤和验收条件写进项目或全局 Markdown 文件，无需重新编译。

`loom-server` 提供 Web 工作台并调度任务，`loom-runtime` 在执行机启动编码工具。两者可同机部署，数据保存在本地文件中。开发前请先读[开发指南](AGENTS.md)。

## 快速开始

要求 Go 1.22+。先编译并在执行机查看候选工具。查看列表无需启动 Server。

```bash
go build -o bin/ ./cmd/...
./bin/loom-runtime --list
```

以下示例在同一台机器上用两个终端运行。先用 `openssl rand -hex 32` 生成独立令牌，在两个终端分别通过 `read -rsp 'Runtime token: ' DEV_TOKEN` 输入同一个值。令牌只用于 Runtime 连接。

**终端一**启动 Server，允许名为 `dev` 的 Runtime 连接。

```bash
LOOM_RUNTIME_TOKENS="{\"dev\":\"${DEV_TOKEN}\"}" ./bin/loom-server
```

**终端二**启动 Runtime。将 `codex` 替换为列表中要开放的配置名，将工作根目录设为实际项目目录。

```bash
LOOM_RUNTIME_TOKEN="$DEV_TOKEN" ./bin/loom-runtime --name dev \
  --server http://127.0.0.1:7443 --cwd "$PWD" --harness codex
```

只运行 `./bin/loom-server` 也能管理资源和会话。未配置 Runtime 凭据时不会开启任务端口，Server 也不会使用本机安装的编码工具。执行任务前先在「资源库与机器 → 机器」确认 Runtime 在线。

Web 默认监听全部 IPv4 网卡（`0.0.0.0:7331`）。本机打开 `http://127.0.0.1:7331`，其他机器使用开发机的实际 IP。在开发机另一个终端执行 `cat .loom/web.password` 查看首次启动时生成的密码，在登录页只需填写该密码。重启后密码不变。

新建会话时填写 Server 上的项目目录或留空创建独立工作区。助手实际在 Runtime 的工作根目录下执行，可在成员设置中指定子目录。先添加名为 `reviewer` 的助手，再试下面的并行分工。右侧选择默认助手、工具和模型，输入框下方可切换工作流。用 Shift + Enter 换行，在同一条消息中分工。

```text
@main 梳理项目结构，只读分析
@reviewer 检查关键测试覆盖，报告最重要的缺口
```

两个助手会并行执行，结果写回当前会话。刷新页面可继续查看进度，「停止」取消整个批次。关掉页面后进程继续工作，在启动终端按 Ctrl-C 结束服务。不要让多个 Loom 进程同时写同一个会话。

两个程序各自默认使用当前目录下的 `.loom/`，可用 `--home DIR` 或 `LOOM_HOME` 分别指定目录。
执行机 CLI 不在 `PATH` 时，可在启动 Runtime 前设置 `LOOM_CLAUDE_BIN` 或 `LOOM_CODEX_BIN`。

### 从其他机器访问

默认启动时，页面和 API 都需要登录。如需仅允许本机访问，可运行 `./bin/loom-server --host 127.0.0.1`。只监听回环地址且未配置外部入口时，无需登录。

通过反向代理访问时，追加 `--origin https://loom.example.com`，填写浏览器实际使用的协议、域名及非默认端口。代理须保留原始 Host、Origin、X-Loom 和 Cookie 请求头，以及 Set-Cookie 响应头，入口路由需在代理侧配置。配置外部入口后，本机访问也须登录。

登录有效期为 12 小时，刷新页面无需重新输入密码。可在侧栏底部退出登录。退出或重启服务后需重新登录。若提示无法保持登录，请检查浏览器是否允许当前站点使用 Cookie。

Loom 自身提供 HTTP，登录凭据和会话内容会以明文传输。在不可信网络上请使用 HTTPS 反向代理并限制对后端端口的直接访问。妥善保护密码文件，登录者可调用执行机已开放的编码工具。

## 命令

| 命令 | 作用 |
| --- | --- |
| `loom-server [--host 0.0.0.0] [--port 7331] [--origin URL]` | Web 工作台与任务调度 |
| `loom-runtime --list` | 在执行机查看可用的 Harness 配置名 |
| `loom-runtime --server URL --name NAME --cwd DIR --harness NAME` | 仅开放指定的 Harness，可多选 |
| `loom-runtime --server URL --name NAME --cwd DIR --discover` | 自动开放本机配置中可用的所有 Harness |

## 配置

Server 的 `.loom/config.json` 中，`default_provider` 指向 Runtime 名称。

```json
{
  "default_provider": "dev",
  "default_agent": "main",
  "default_workflow": "default",
  "turn_timeout_seconds": 1800,
  "a2a": { "enabled": true, "max_depth": 3, "max_turns": 8 }
}
```

执行机的 `.loom/providers.json` 定义 CLI 实例。`type` 选择适配器，`command` 是实际可执行文件，
因此同一适配器可以实例化多次（例如 `claude` 与 `ducc` 并存）：

```json
{
  "default": "ducc",
  "providers": {
    "ducc": {
      "type": "claude",
      "command": "ducc",
      "default_model": "DeepSeek-V4.1-Flash",
      "models": ["DeepSeek-V4.1-Flash"]
    },
    "codex": {
      "type": "codex",
      "command": "codex",
      "permission_mode": "workspace-write"
    }
  }
}
```

Claude Code 默认使用本机 CLI 选定的模型。如需指定模型，请填写当前服务支持的名称。Claude Code 和 ducc 默认沿用各自的权限策略。以 root 或 sudo 启动时，Claude 会拒绝 `bypassPermissions`。若已有配置触发此错误，请检查执行机 `.loom/providers.json` 中的 `permission_mode`，移除相应设置并重启 Runtime。Codex 的 `workspace-write` 保持不变。

`.loom/agents.json` 定义新会话的初始参与者。多个助手共享会话记录，各自使用独立线程。Server 的 `provider` 填 Runtime 名称，省略时沿用默认值。

```json
{
  "default": "main",
  "agents": [
    { "name": "main", "provider": "dev", "description": "generalist; chairs the session" },
    {
      "name": "reviewer",
      "provider": "dev",
      "description": "strict reviewer; reads before agreeing",
      "system_prompt_file": "reviewer.md"
    }
  ]
}
```

`system_prompt_file` 相对配置文件所在目录。更多示例见 [`examples/`](examples/)。

环境变量：`LOOM_HOME`、`LOOM_PROVIDER`、`LOOM_AGENT`、`LOOM_MODEL`、`LOOM_WORKFLOW`、
`LOOM_TIMEOUT`、`LOOM_CLAUDE_BIN`、`LOOM_CODEX_BIN`。

## 在网页上组建团队

### 从知识到助手

1. 在「资源库与机器 → 知识索引」新建 `refund`。填写说明、适用边界、出处及关键词，例如「退款, 到账, 超时」。出处可以指向原始文档、技能、工作流或工具。受限条目只向明确授权的助手提供。
2. 在「全局助手」创建 `pay`，填写职责、基础指令、业务标签、默认工具和模型。将 `refund` 填入「优先知识与受限条目授权」。可以通过「知识索引 → 按助手试查」验证哪些条目可见。
3. 新建会话时选择 `pay`，或在现有会话中点「邀请助手」，选择全局助手。多个会话可同时使用同一助手，各自保留对话。成员编辑器可以覆盖本会话的模型、执行位置和工具。留空的模型和默认工具跟随全局配置。
4. 发送 `@pay 这笔退款多久到账？`。Loom 用本轮问题、任务目标以及技能和工作流的显式引用查找最多五个条目或规则主题，作为参考发给该助手。模型可以依据条目说明继续核实。索引不会自行打开链接、执行工具或授予外部访问权限。

### 让不同助手共用一条业务规则

1. 在「业务规则」登记来源 `渠道甲手册`，规则值填 `3 个工作日`。每个来源名对应一条可单独核对的值。
2. 编辑索引 `refund`，将来源填为 `渠道甲手册`，规则主题填 `退款时限`，条件填 `渠道=甲, 生效期=2026`。同一问题的其他来源使用相同主题。普通文档引用无需填主题。
3. 在「按助手试查」输入「退款」，试着先留空条件，再填完整条件。任务中在「已知条件」填写同样的内容。用 `业务=支付` 限制条目时，任务里单独填写「业务」为「支付」。
4. 技能和工作流正文可写 `[[refund]]` 引用索引。助手每轮按权限查当前值。修改手册对应的业务规则后再执行，展开消息下的「本轮依据」可以分别核对新旧值。来源缺失、条件不足或同条件值不一致时页面会提示。

### 把已验收的成果交给后续任务

已交付任务顶部点「沉淀经验与方法」。选择共享技能或全局工作流，输入已有名称可修订原文。点「请负责人起草」后检查并发送预填问题。收到回复后再次打开此窗口，选好目标，点「填入负责人最近的回复」，审核脱敏后保存。修改已有内容需要确认。项目工作流优先于同名全局工作流。

负责人关联全局助手且任务填写了业务时，还可保存个人经验。每个助手按业务保存一份可更新的摘要，后续任务须匹配原有条件。请只写通用判断和方法，保留时效性规则的索引引用。

### 授权助手按需选用能力

在全局助手设置中分别填写按需技能、工具和模型。为任务设置「自主调用预算」，默认为零。需要时助手可用独立回复申请一次临时续答，例如 `@use {"skills":["audit"],"tools":["docs.read"],"model":"m2","task":"核对回执"}`。未选字段可省略。一次获准的续答计一次，所有成员共享任务预算，失败也计入。工具还须经执行机开放，模型须列入对应机器的候选清单。续答结束后恢复原配置。

### 调整机器与并发

「资源库与机器 → 机器」显示已占用和可用总名额。运行时的 `--name` 仍为连接标识，网页可修改显示名、默认目录、整机和各 Harness 并发上限。设置随标识持久保存。整机上限最多为启动参数 `--parallel`，单工具上限留空继承整机上限。

`providers.json` 各配置的 `cwd` 是 Harness 默认目录。机器默认目录可覆盖它，助手目录优先级最高。目录均相对于 Runtime 的 `--cwd` 工作根目录解析，显式填 `.` 表示使用根目录。越界或不存在会在执行时报错。

本版支持手工登记和关键词匹配。请把可公开给模型的摘要写进说明，凭据留在执行机。获准助手在共享对话中主动发出的回复对会话成员可见。修改条目影响后续检索，历史消息保留。

### 从讨论到交付

1. 在已有讨论上方点「转为任务」，填写目标、负责人和验收条件。原会话的参与者与消息保留。输入框下方可选工作流或「无工作流」。
2. 点「＋ 子任务」分解工作。子会话沿用成员配置，有独立消息和线程。把需要共享的背景写入子任务目标。项目目录留空会创建独立工作区，成员单独指定的工作目录仍然优先。共享项目目录的文件变更对其他会话可见。
3. 点「交给负责人」检查预填消息并发送，或直接用 `@名称` 分派工作。通过「父会话」和「子任务」往返。在父任务详情中选择「等待子任务」，最后一项直接子任务交付或取消时，调度器会自动向父任务负责人发起一次请求。
4. 在子任务详情里填写结果或选用最近的回复，确认「已交付」。结果回传父会话，完整讨论留在子会话。交付或取消后锁定任务信息，仍可在原会话追问。停止某轮模型执行和取消业务任务是两个独立操作。
5. 侧栏「只看任务」支持搜索目标、助手和标签。也可从全局助手打开它参与的任务。顶栏「用量」按请求展示模型、耗时和用量。

### 多助手分工

可在同一消息中分别写两行 `@dev 实现接口` 和 `@tester 编写测试`。需要助手自行组队时，在全局助手 `lead` 的「允许邀请或创建的助手」中填入 `dev`，并授予覆盖目标助手的技能、工具、知识与邀请权限。协调者可在回复中使用以下指令。

```text
@invite dev 实现查询接口
@spawn dev tests 编写查询接口测试
```

第一行邀请已有全局助手并分工，第二行为同一助手配置创建会话内别名。自动创建的成员沿用发起者的执行位置。手动添加与自动邀请共用会话人数上限，可在「标签与上限」调整。委派深度、次数及实际执行容量分别受限。

### 管理技能、MCP 和模型

资源库保存在 `<home>/catalog.json`，由 Web 页面维护。编辑后在下一轮读取。全局助手和技能名称支持中文、英文字母、数字、短横线和下划线。助手名保留 `spawn` 和 `invite`。

- **技能**使用可复用的 Markdown 指令。Loom 将所选内容加入该助手的系统上下文。助手的技能或工具留空时继承全局助手设置，填写名称列表时使用该列表，填 `-` 关闭该项。
- **MCP 服务**在资源库登记服务名和说明，在全局助手或会话成员中授权具体工具，例如 `docs.search`。执行机上的 Harness 直接调用工具。机器页面显示配置的工具名，实际可用性取决于服务的运行状态。
- **模型**按工具接受的标识登记，可关联多个工具实例名或 `Runtime 名/Harness`。留空表示所有工具均列出。候选列表合并用户登记和执行机配置，不探测厂商账户的实际额度或访问权限。

### 在执行机配置 MCP

1. 在运行 Harness 的机器上准备服务。网络服务须使用 HTTPS 或回环 IP 的 HTTP 地址。对于 stdio 服务，先在本机安装程序。
2. 在该机 `<home>/providers.json` 中给相应的 Harness 添加 `mcp`。下面是 `providers` 下一个条目的示例。替换示例地址、可执行文件和工具名，重启该机的 `loom-runtime`。
3. 在「资源库与机器 → MCP 服务」登记同名服务。给只读助手填写 `docs.search`，另给需要写入的助手填写 `docs.search, docs.write`。在「机器」页核对该 Harness 配置的工具名。

```json
{
  "codex": {
    "type": "codex",
    "command": "codex",
    "permission_mode": "workspace-write",
    "mcp": {
      "docs": {"url": "https://docs.example.org/mcp", "tools": ["search", "write"]},
      "tests": {"command": "/opt/bin/test-mcp", "args": ["--stdio"], "tools": ["list"], "auto_approve": true}
    }
  }
}
```

`tools` 限定执行机愿意开放的操作。助手请求的任一操作未配置时，整轮报错。服务名支持英文字母、数字、连字符和下划线，不能用连续下划线或以下划线结尾。工具名支持英文字母、数字、连字符和下划线。

**审批与凭据**。默认沿用 Harness 的审批规则。非交互执行时需要人工批准的操作可能被拒绝。仅对可信服务开启 `auto_approve`，它允许自动批准本次已授权的工具。不要将密钥放在服务说明、URL 或进程参数中。凭据交给执行机上的服务或本机启动程序管理。

**运行限制**。Runtime 直接在执行机上启动支持 MCP 的 Harness。Claude Code 需要支持严格 MCP 配置和 PreToolUse 回调。Codex 需要支持 `--ignore-user-config`，每次运行都跳过用户 `config.toml`，包括其中的模型渠道等配置。使用自定义渠道时，请先在执行机的 Harness 启动参数中显式配置。详见[执行边界](docs/DESIGN.md#12-执行位置与工具授权)。

## 切换执行机、模型和工作流

在右侧「当前助手」选择执行机和模型。清空模型后，助手会沿用匹配该机器的全局助手模型或服务默认模型。均未设置时由执行机选择。点助手旁的「编辑」指定 Harness 和工作目录。切换 Harness 后从共享消息接续对话。输入框下方可切换工作流。页面顶部的「导出」将当前会话记录下载为 Markdown。

## 多 Agent

- 在消息行首用 `@名称 消息` 明确分工，每行可以点名一位成员。单次点名不改变默认助手。
- 助手可在回复中另起一行写 `@main 检查完成，发现两处问题`。只有显式点名才继续投递。忽略代码块中的指令、自发自收、未知目标和同一回复内重复的委派。
- 同一会话一次处理一个批次。不同助手并行，同一助手按收件顺序处理。默认最多委派 3 层、共 8 次。多个助手写入同一项目时，请明确各自负责的文件。

## 选择执行机上的 Harness

| Runtime 参数 | 行为 |
| --- | --- |
| `--list` | 只在本机打印候选配置名并退出，不连接 Server |
| `--harness codex` | 只开放 `codex` |
| `--harness codex,claude` | 等同于 `--harness codex --harness claude`，第一项为默认，重复项去重 |
| `--discover` | 启动时自动开放所有可用项，优先使用配置的默认项，否则按名称排序选第一项 |

`--harness` 使用执行机 `providers.json` 中的名称。同一适配器可以配置多份，例如 `codex-dev` 和 `codex-review`，只开放其中一份即可。没有该文件时，候选为 `claude`、`codex` 和 `ducc`。可用性检查只确认支持本地运行且能找到可执行文件，不验证账户登录和模型额度。

注册时必须在 `--harness` 和 `--discover` 中二选一。指定名称不存在或命令不可用时，整个选择失败。`providers.json` 只接受本机启动配置，未知字段（包括旧 SSH 字段）会导致加载失败。跨机器执行时，在目标机器启动 Runtime。修改开放范围后重启 Runtime。Server 只能调度已上报的配置，Runtime 在执行时再次检查。该限制约束 Loom 的任务分派，操作系统权限和工具自身的 shell 访问需另外管理。

### 执行机主动连接 Loom

每台机器通常启动一个 Runtime。准备独立的随机令牌并在两端安全注入相同的 `DEV_TOKEN`。Server 仅需授权 Runtime 名称和令牌。跨机示例如下。

```bash
LOOM_RUNTIME_LISTEN=:7443 \
LOOM_RUNTIME_CERT=/etc/loom/fullchain.pem \
LOOM_RUNTIME_KEY=/etc/loom/key.pem \
LOOM_RUNTIME_TOKENS="{\"dev\":\"${DEV_TOKEN}\"}" ./bin/loom-server
```

执行机只需能访问 Server 的任务端口。提前准备好项目、工具和登录凭据。

```bash
LOOM_RUNTIME_TOKEN="$DEV_TOKEN" ./bin/loom-runtime --name dev \
  --server https://loom.example.com:7443 --cwd "$PWD" \
  --harness codex --harness claude --parallel 2
```

- `--parallel` 控制该 Runtime 的总并发数，默认 2。多个任务可以使用同一个 Harness 配置。
- Runtime 接口默认监听 `127.0.0.1:7443`。非回环监听必须提供证书和密钥。使用 HTTPS 反向代理时保留认证头和 `X-Loom-Runtime` 请求头，并将读取超时设为大于 20 秒。
- 在「资源库与机器 → 机器」查看在线状态与已开放的工具。编辑助手时选择 Runtime、具体 Harness 和工作目录。项目文件不会自动同步。
- 等待领取超过 10 秒或执行中 15 秒未收到更新时，Server 会报告失败。Runtime 会重新连接，已领取的任务不会自动重跑。

更多设计见[多助手协作与 Web 界面](docs/COLLABORATION.md)。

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
（`default`、`review`）。

内置工作流示范了两件容易被忽略的事：**工作流程**与**工作目录设计**。例如 journal 只追加、
只读尾部，避免每轮把整份文档读进上下文再结构化重写。见 [`docs/WORKFLOWS.md`](docs/WORKFLOWS.md)。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [`requirements/README.md`](requirements/README.md) | 需求文档规范 |
| [`requirements/PRODUCT.md`](requirements/PRODUCT.md) | 产品目标、需求与交付状态 |
| [`requirements/TECHNICAL.md`](requirements/TECHNICAL.md) | 技术需求 |
| [`requirements/PRINCIPLES.md`](requirements/PRINCIPLES.md) | 框架迭代原则与验收要求 |
| [`requirements/IDEAS.md`](requirements/IDEAS.md) | 未来设想，包括模型评估和自动调度 |
| [`AGENTS.md`](AGENTS.md) | 开发指南与必读文档 |
| [`docs/CONCEPTS.md`](docs/CONCEPTS.md) | 知识索引、能力视图、数据归属、会话、任务和运行时 |
| [`docs/COLLABORATION.md`](docs/COLLABORATION.md) | 当前的多助手协作、Web 界面和跨机执行 |
| [`docs/DESIGN.md`](docs/DESIGN.md) | 设计说明：接口、切换、A2A、数据布局、取舍 |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | 当前代码结构 |
| [`docs/PROVIDERS.md`](docs/PROVIDERS.md) | 协议细节与新增适配器指南 |
| [`docs/WORKFLOWS.md`](docs/WORKFLOWS.md) | 工作流格式、优先级、目录约定 |
| [`docs/RESEARCH.md`](docs/RESEARCH.md) | 同类项目调研结论 |
| [`research/`](research/) | 原始调研笔记 |

## 测试

```bash
go build ./...
go test ./...
```

核心逻辑用模拟 Runtime 和临时目录测试。Claude 适配器用假 CLI 脚本验证协议；
Codex 适配器验证 argv 与能力声明。真实 CLI 的 smoke 测试默认跳过：

```bash
LOOM_REAL_CLI=ducc LOOM_REAL_MODEL=DeepSeek-V4.1-Flash go test ./internal/harness/claude -run TestRealCLI -v
```
