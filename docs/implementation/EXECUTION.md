# Server 与 Runtime 的消息协议

> 本文说明现有实现。重构以[整体架构定稿](../design/ARCHITECTURE-PLAN.md)为准，目标协议扩展见第 8 节，验收见第 11 节。

Server 负责群消息、收件人、分工和上下文。它为一次执行尝试分配一个 `id`。一条群消息投给两个助手时会获得两个交互标识。每个交互可接收多次输入，成功时有一个最终 output。Loom 的 Message 拥有独立 ID。执行期间成员可通过已授权的 MCP 操作多次发言，最终输出是否发布由交互策略决定。Runtime 以同一 `id` 创建一个 Execution，贯穿准备、排队、调用 Harness 和收尾。复用原生会话不会复用交互标识。

## WebSocket

Runtime 主动连接 `/v1/runtime`，携带 `X-Loom-Runtime` 和 Bearer 凭据。每帧一个 JSON 对象。Server 与 Runtime 需一起升级。下例省略部分能力、授权和统计字段。

```jsonl
{"kind":"register","runtime_id":"dev","instance_id":"boot-A","workspace_root":"/srv/work","harnesses":[{"name":"codex","primary":true,"max_concurrency":2,"queue_limit":256,"models":[{"id":"m","name":"Example","efforts":["high"]}],"capabilities":{"resume":true,"steer":true,"interrupt":true}}]}
{"kind":"register","runtime_id":"dev","instance_id":"boot-A","page":0,"last":true}
{"kind":"sync","ready":true,"settings":{"limits":{"codex":2},"idle_timeout":"10m"}}
{"kind":"inventory","harness":"codex","running":0,"queued":0,"idle":0,"max_concurrency":2,"startup_ms":0}
{"kind":"message","id":"e-7","type":"input","index":0,"content":[{"type":"text","text":"检查目录"}],"snapshot":{"harness":"codex","cwd":".","model":"m","effort":"high"},"record_meta":{"group":"s1","group_created_at":"2026-12-25T01:00:00Z","first":{"source":"loom","version":2,"session_id":"s1","member_id":"d780ba15","agent_id":"main"},"next":{"source":"loom","version":2}}}
{"kind":"status","id":"e-7","index":0,"state":"preparing"}
{"kind":"status","id":"e-7","index":0,"state":"queued","resolved_cwd":"/srv/work"}
{"kind":"message","id":"e-7","type":"input","index":1,"content":[{"type":"text","text":"只读检查"}]}
{"kind":"status","id":"e-7","index":1,"state":"queued"}
{"kind":"status","id":"e-7","index":0,"state":"running","resolved_cwd":"/srv/work"}
{"kind":"status","id":"e-7","index":1,"state":"running"}
{"kind":"status","id":"e-7","index":0,"state":"delivered","resolved_cwd":"/srv/work","can_steer":true}
{"kind":"status","id":"e-7","index":1,"state":"delivered"}
{"kind":"message","id":"e-7","type":"delta","index":0,"content":[{"type":"text","text":"正在检查"}]}
{"kind":"message","id":"e-7","type":"output","index":1,"content":[{"type":"text","text":"检查完毕"},{"type":"artifact","artifact_id":"f1"}],"result":{"native_session_id":"thread-9","model":"m"}}
{"kind":"ack","id":"e-7"}
```

## 输入和输出

- 每个方向从 0 独立编号。首个 `input` 固定 `snapshot`，可指定 `native_session_id`。附件用 `artifact_id` 引用，下载授权放在 `snapshot.read_grants`。首帧 `content` 中的文本与附件块保留原有顺序。准备时按 ID 下载一次，在每个文件块所在位置填入本地路径。Runtime 准备成功后报告绝对目录 `resolved_cwd`，保留下发快照中的目录原值。
- 同一交互的追加只接受文本。Adapter 取走首批输入前按顺序合并，取走后等待原生插话。重发沿用原 `id`、`index` 和内容，跳号或内容冲突会被拒绝。每个位置单独上报。`running` 释放一次下发名额，`delivered` 表示适配器已确认交付，`rejected` 表示明确未交付，`unknown` 表示交付结果待核实。后续输入不能越过未决的原生写入。
- `delta` 和 `output` 共用输出编号。预览缺帧时停止拼接。终态解析只读取 `output` 中完整的文本和附件。空数组表示本次没有最终正文，已由 MCP 提交的发言仍然有效。工具调用明细经 Recorder 进入 Storage。
- `record_meta.group` 和 `group_created_at` 用于存储分组与淘汰。首条记录使用 `first`，其余使用 `next`。`member_id` 是群内独立生成的短标识。上游关系使用 `links[].stream_id`。本轮流标识取自交互 `id`，Record 仍按实际观测从 1 独立编号。

## 撤回、停止与恢复

撤回截止于 Server 首次持久化提交。提交后可按交互停止。准备中取消下载，排队中移出队列，运行中请求原生中断。已完成的外部操作不会回滚。

```jsonl
{"kind":"interrupt","id":"e-8"}
{"kind":"status","id":"e-8","state":"cancelled"}
{"kind":"ack","id":"e-8"}
```

成功以 `output` 结束，异常以无 `index` 的 `failed` 或 `cancelled` 状态结束。Server 保存终态后才发 ACK。Runtime 保留未确认的终态与逐条交付结论，重连时随 `register.reports` 发送。首次 `sync` 同步资源设置、Storage 接入信息和待处理的停止。对仍然活跃、确定缺少最后一条追加的交互，Server 按原位置补发。无法确认是否执行时保留现场，等待核实。负载在连接恢复后上报，之后每 5 秒检查一次变化，不参与下发决策。

注册首帧仅发身份、目录和能力。随后每页带原实例、运行机、从零连续的 page 及 reports，末页 last 为 true。无回执也有空尾页。每页按 JSON 字节数分割，低于 16 MiB。清单不完整时重新连接，不提前放行。首次 sync 必须给出 ready。单项超限会报错。

Web 通过 ask 发送，newTurn 为 true 表示独立消息。Server 判断能否追加，使用同一交互的下一输入位置。withdraw、skip、redeliver、interrupt、confirm 分别操作整组消息、单份收件、重新投递、停止执行和人工核对。终态与追加交叉时先按原位置重查未决追加的回执，不从输出编号推断交付。

运行 `go test ./...` 验证执行生命周期。
