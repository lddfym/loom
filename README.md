# Loom（织机）

**Loom 是面向 AI 的知识、上下文与协作管理系统。**

在 Loom 的[产品目标](requirements/PRODUCT.md#产品目标)中，**[Agent 是能力视图](docs/CONCEPTS.md#agent-是能力视图)**。点名一位助手，就能复用它的专长。它通过[统一知识索引](docs/DESIGN.md#统一知识索引)查找分散在各处的资料和方法，根据当前任务选择适用的知识和工具，与其他成员协作，并把验证过的方法留给后续任务。

[系统设计](docs/DESIGN.md#系统边界)包含知识管理、实时协作和独立部署的 Runtime。知识管理系统维护可复用的资料索引。实时协作系统组织会话、调度助手，并为每轮工作准备所需的上下文。

附件、工具发布和回放的启用方式见[独立存储](docs/STORAGE.md)。模块边界与验收条件见[架构定稿](docs/ARCHITECTURE-PLAN.md)。以下使用说明对应当前版本。

## 当前版本

Loom 提供本地运行的多助手工作台，通过 Web 页面管理会话与资源。你可以在同一条会话里切换 Claude Code、Codex、模型和 agent，用 Markdown 工作流复用协作步骤。

- **跟踪交付**。随时为会话补充目标，子会话可并行推进，结果回传父会话。
- **复用专长**。在资源库创建全局助手，按问题匹配知识条目的说明、适用范围与出处。
- **继续对话**。用户可以查看完整轨迹。切换 CLI 时，助手仅补齐自己的历史和明确收到的交接。
- **委派任务**。agent 用一行 `@name 任务` 投递任务，回复写回同一份会话记录。
- **复用工作流**。把步骤和验收条件写进全局 Markdown 工作流，无需重新编译。

在工作台直接提问即可创建会话。首页示例只填入草稿。发送前可添加本地文件、导入 HTTPS 文件链接或用 `@` 指定助手。右上角可收起或展开助手面板。切换执行机和 Harness 后，点击「可选模型」从列表选择，或直接输入模型名。「查看配置来源」显示模型和思考强度的实际取值及来源。

独立的 `web/` 提供工作台，`loom-server` 提供 API 并调度任务，`loom-runtime` 在执行机启动编码工具。两者可同机部署，数据保存在本地文件中。开发前请先读[开发指南](AGENTS.md)。

## 快速开始

部署到独立目录时，执行 `./scripts/package.sh`。默认产物为 `dist/loom-<系统>-<架构>.tar.gz`。也可以传入输出目录，例如 `./scripts/package.sh ../loom-review/packages`。解压后按包内的 [README](docs/DEPLOY.md) 启动。部署包包含三个程序、Web 静态资源、Nginx 示例配置和使用说明。

从源码启动需要 Go 1.25+ 和 Nginx。在仓库根目录以普通用户执行以下命令。示例仅开放本机访问，执行端可将 `codex` 换成列表中其他已配置的工具。

```bash
go build -o bin/ ./cmd/...
./bin/loom-runtime --list
mkdir -p logs
nginx -p "$PWD/" -c deploy/nginx.conf
DEV_TOKEN=$(openssl rand -hex 32)
LOOM_RUNTIME_TOKENS="{\"dev\":\"${DEV_TOKEN}\"}" ./bin/loom-server \
  --host 127.0.0.1 --origin http://127.0.0.1:8555 &
server_pid=$!
LOOM_RUNTIME_TOKEN="$DEV_TOKEN" ./bin/loom-runtime --name dev \
  --server ws://127.0.0.1:7443 --root "$PWD" --harness codex &
runtime_pid=$!
```

打开 `http://127.0.0.1:8555`，使用 `.loom/web.password` 中的密码登录。执行任务前在「资源库与机器 → 机器」确认 Runtime 在线。省略 Runtime 和 Server 的 `LOOM_RUNTIME_TOKENS` 仍可管理资源和会话。启用附件和回放见[部署说明](docs/DEPLOY.md)。

在同一终端执行 `kill "$runtime_pid" "$server_pid"` 和 `nginx -p "$PWD/" -c deploy/nginx.conf -s quit` 停止示例服务。

新建会话时给初始助手指定工作目录，填 `.` 使用执行机允许的根目录，也可填写该根目录内的绝对路径或相对路径。点击路径可复制，执行详情保留本轮实际目录。其他成员首次执行前也要在「编辑」中指定各自的目录。先添加名为 `reviewer` 的助手，再试下面的并行分工。右侧选择默认助手、工具和模型，输入框下方可切换工作流。用 Shift + Enter 换行，在同一条消息中分工。

```text
@main 梳理项目结构，只读分析
@reviewer 检查关键测试覆盖，报告最重要的缺口
```

两个助手会并行执行，结果写回当前会话。刷新页面可继续查看进度。每项工作都可单独停止，输入框旁的「全部停止」取消本会话所有未结束的工作。关闭页面后服务继续运行。请勿让多个 Server 同时写同一个会话。

两个程序各自默认使用当前目录下的 `.loom/`，可用 `--home DIR` 或 `LOOM_HOME` 分别指定目录。
执行机 CLI 不在 `PATH` 时，可在启动 Runtime 前设置 `LOOM_CLAUDE_BIN` 或 `LOOM_CODEX_BIN`。

### 从其他机器访问

将 Nginx 的监听地址和域名改为实际入口，Server 的 `--origin` 设为浏览器的完整来源，例如 `https://loom.example.com`。代理须保留原始 Host、Origin、X-Loom 和 Cookie 请求头，以及 Set-Cookie 响应头。静态页面公开可读，工作台通过受保护的 API 获取用户数据。仅监听回环地址且未配置外部入口时，Server 允许本机免登录，切勿将这种配置用于代理。

登录有效期为 12 小时，刷新页面无需重新输入密码。可在侧栏底部退出登录。退出或重启服务后需重新登录。若提示无法保持登录，请检查浏览器是否允许当前站点使用 Cookie。

Loom 自身提供 HTTP，登录凭据和会话内容会以明文传输。在不可信网络上请使用 HTTPS 反向代理并限制对后端端口的直接访问。妥善保护密码文件，登录者可调用执行机已开放的编码工具。

## 命令

| 命令 | 作用 |
| --- | --- |
| `loom-server [--host 0.0.0.0] [--port 7331] [--origin URL]` | HTTP API 与任务调度 |
| `loom-runtime --list` | 在执行机查看可用的 Harness 配置名 |
| `loom-runtime --server URL --name NAME --root DIR --harness NAME` | 仅开放指定的 Harness，可多选 |
| `loom-runtime --server URL --name NAME --root DIR --discover` | 自动开放本机配置中可用的所有 Harness |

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

「资源库 → 资源目录」可跨资料、规则、技能、工作流与 MCP 服务搜索名称、适用范围、来源和引用。详情按资源类型编辑。模型由机器和 Harness 提供，手工关联在「模型」中管理。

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

在已验收的会话顶部点「沉淀经验与方法」。选择共享技能或全局工作流，输入已有名称可修订原文。点「请负责人起草」后检查并发送预填问题。收到回复后再次打开此窗口，选好目标，点「填入负责人最近的回复」，审核脱敏后保存。修改已有内容需要确认。也可在「资源库 → 工作流」登记全局 Markdown。

负责人关联全局助手且任务填写了业务时，还可保存个人经验。每个助手按业务保存一份可更新的摘要，后续任务须匹配原有条件。请只写通用判断和方法，保留时效性规则的索引引用。

### 授权助手按需选用能力

在全局助手设置中分别填写按需技能、工具和模型。在「会话详情」设置「自主调用预算」，默认为零。需要时助手可用独立回复申请一次临时续答，例如 `@use {"skills":["audit"],"tools":["docs.read"],"model":"m2","task":"核对回执"}`。未选字段可省略。一次获准的续答计一次，所有成员共享会话预算，失败也计入。工具还须经执行机开放，模型须列入对应机器的候选清单。续答结束后恢复原配置。

### 调整机器与并发

「资源库与机器 → 机器」显示每个工具的执行、空闲、排队数量和启动耗时均值。每个 Harness 默认最多 1 个进程，整机容量为所有开放配置上限之和。机器设置允许分别修改各池的上限、默认模型、思考强度，并设置公共空闲时间。调低上限时让正在运行的任务自然完成。

在执行机 `providers.json` 中可指定默认空闲时间，各工具可单独覆盖。未设置时保留 10 分钟。

```json
{
  "default": "dev",
  "idle_timeout": "30m",
  "providers": {
    "dev": {
      "type": "claude",
      "command": "claude",
      "max_concurrency": 3,
      "queue_limit": 256,
      "idle_timeout": "15m"
    }
  }
}
```

Runtime 只探测选中的命令。Codex 查询 app-server 的 model/list，Claude 查询 initialize。设置 models 可缩小候选范围，账号或命令没有返回候选时可使用原生默认值或手填模型。仅展示查到的思考强度。更改本机配置后重启 Runtime。

每个 Harness 的 `queue_limit` 默认 256。Server 把已下发且未确认出队的请求计入等待量，满载时保留待发分工。任意一项出队即可补发，无需等待执行结束。修改该值后重启 Runtime。进程并发数由 `max_concurrency` 独立控制。

`--root` 限定成员目录的可选范围。成员可填写范围内的绝对路径或相对路径，目录必须存在。确定工作目录后，会话成员同时绑定这台机器，模型仍可跟随全局设置。勾选「执行前补齐项目记录文件」后，Runtime 会在对应目录创建缺少的文件。删除会话只删除 Server 上的会话数据。

本版支持手工登记和关键词匹配。请把可公开给模型的摘要写进说明，凭据留在执行机。用户可查阅全部记录，助手之间通过明确点名交接内容。修改条目影响后续检索，历史消息保留。

### 从讨论到交付

1. 直接发消息即可开始讨论。需要跟进交付时，在「会话详情」填写目标、负责人和验收条件。未指定负责人时由默认助手协调。
2. 点「＋ 子会话」独立跟进一项工作。在目标里写明背景，可指定工作流和工作目录。进入子会话后向成员发消息。共享目录的文件变更对其他会话可见。
3. 请负责人按[跨群规则](docs/COLLABORATION.md#会话生命周期)主动汇报、返工。关闭子群不会自动唤醒父群。
4. 在会话详情填写结果并关闭，用户可确认验收。重开后可继续讨论，旧计划保持停用。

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

## 连续发消息和控制执行

- 默认连续发送，支持时追加到当前轮。独立消息从新一轮开始。点击消息编号可引用本群原文。
- 一次点名多位成员，各自收到完整正文。尚未提交时可撤回本人消息及本人引用链，或单独跳过某人的收件。提交后可停止执行。
- 离线跳过的收件可手动重新投递。「协作设置」调整群策略，「定时消息」安排提醒。

- 运行时可编辑助手或点「应用设置」更换工具、模型和思考强度。「等待下发」使用最新设置，「已提交」「执行机排队中」「执行中」沿用下发时的设置。

## 切换执行机、模型和工作流

在右侧「当前助手」依次选择执行机、Harness、模型和思考强度，点「应用设置」。清空模型后，助手会沿用匹配该机器的全局助手模型或服务默认模型。均未设置时由执行机选择。点助手旁的「编辑」指定 Harness 和工作目录。切换执行机需重新确认目录。切换 Harness 后从该成员的已投递记录接续对话。输入框下方可切换工作流。页面顶部的「导出」将当前会话记录下载为 Markdown。

## 多 Agent

在顶栏切换「全部轨迹」和成员姓名，查看各自的收发记录。点分工旁的「详情」核对投递、配置快照、工具名和结果。启用存储服务后，点「回放执行记录」查看该轮保留的工具调用参数、结果和用量。记录可能含工作区文件内容，请限制存储访问权限。筛选轨迹不会改变消息收件人。

- 在消息行首用 `@名称 消息` 明确分工，每行可以点名一位成员。单次点名不改变默认助手。
- 助手可在回复中另起一行写 `@main 检查完成，发现两处问题`。只有显式点名才继续投递。忽略代码块中的指令、自发自收、未知目标和同一回复内重复的委派。
- 可以连续发送普通消息。同一会话中同一助手按收件顺序处理，其他助手可并行。每次请求默认最多委派 3 层、共 8 次。多个助手写入同一项目时，请明确各自负责的文件。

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
  --server wss://loom.example.com:7443 --root "$PWD" \
  --harness codex --harness claude
```

- Runtime 通过一条 WebSocket 连接接收任务和控制消息。Server 的执行端口默认是 `127.0.0.1:7443`，只有回环 IP 可以用明文 WS。使用反向代理时需转发 `/v1/runtime` 的 WebSocket 升级请求、认证头和 `X-Loom-Runtime`。
- 断线暂停新启动，已启动工作继续。同一实例重连后补交未确认结果。结果仍未知时请先核对现场，再点「核对后继续」。原请求不会自动重跑。
- Claude Code 和 Codex 在上下文、目录和权限匹配时复用进程。Codex 需要支持 `app-server --stdio` 的 CLI，已用 0.178.0 验证。进程回收后按原生会话 ID 恢复。项目文件不会在机器间自动同步。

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

Server 先查找 `<home>/workflows/` 中的全局工作流，再使用内置模板
（`default`、`review`）。

内置工作流示范了两件容易被忽略的事：**工作流程**与**工作目录设计**。例如 journal 只追加、
只读尾部，避免每轮把整份文档读进上下文再结构化重写。见 [`docs/WORKFLOWS.md`](docs/WORKFLOWS.md)。

## 代码目录

`cmd/` 包含三个程序的入口，`internal/` 放共享协议和服务实现。各包职责及依赖关系见[当前架构](docs/ARCHITECTURE.md#服务与包)。

```text
loom/
├── cmd/
│   ├── loom-server/
│   ├── loom-runtime/
│   └── loom-storage/
└── internal/
    ├── api/       服务间共享的协议和数据类型
    ├── server/    知识管理、协作调度和 Web 工作台
    ├── runtime/   执行调度、Harness 适配和记录采集
    └── storage/   文件和执行记录的存储服务
```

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
| [`docs/EXECUTION.md`](docs/EXECUTION.md) | 消息、执行控制、包职责与恢复规则 |
| [`docs/ARCHITECTURE-PLAN.md`](docs/ARCHITECTURE-PLAN.md) | 整体架构定稿、协议、重构顺序与验收 |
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

在 Linux 上安装 Nginx、Python Playwright 和 Chromium 后，可对解压的部署包运行浏览器回归测试。脚本使用临时数据和模拟 CLI，覆盖首次发送失败后重试、移动端弹窗、多助手协作、资源管理、执行控制和附件回放。Nginx 不在 PATH 时可通过 `NGINX` 指定可执行文件的绝对路径。

```bash
./scripts/package.sh
tar -xzf "dist/loom-linux-$(go env GOARCH).tar.gz" -C dist
python3 scripts/test_web.py "dist/loom-linux-$(go env GOARCH)"
```

核心逻辑用模拟 Runtime 和临时目录测试。适配器使用模拟 CLI 验证协议。以下可选测试分别使用本机 Codex 配合回环模拟模型，以及已登录的 DUCC 访问实际模型。

```bash
LOOM_TEST_CODEX=1 go test ./internal/runtime/harness/codex -run TestLocalAppServer -count=1
LOOM_REAL_CLI=ducc LOOM_REAL_MODEL=DeepSeek-V4.1-Flash go test ./internal/runtime/harness/claude -run TestRealCLI -v
```
