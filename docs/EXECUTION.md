# 消息与执行控制

## 代码结构与职责

Server 保存消息和分工关系。一次投递给一个助手形成一个 Execution。Runtime 只接收可独立调度的执行。每次插话使用新的 input_id，重试同一次插话沿用原值。Web 发送操作时保留原执行编号。

## 撤回与终止

撤回和首次提交都在 Server 的协作调度锁内修改同一会话。整条消息仍在等待下发时允许撤回，撤回时移除输入和附件引用。任何一项已提交后只允许单独停止。准备中的执行取消下载，排队中的移出队列，运行中的通过 Adapter 请求中断。已产生的外部操作不会回滚。

## 通信

Runtime 主动连接 /v1/runtime，携带 X-Loom-Runtime 和 Bearer 凭据。每条 WebSocket 消息承载一个 JSON 对象。下面省略未使用的选项和运行统计。执行 ID 在一次操作中保持稳定。

```json
{"kind":"register","instance_id":"boot-A","machine":{"Harnesses":[{"Name":"dev","Primary":true,"QueueLimit":256,"Models":["example"]}]}}
{"kind":"sync","settings":{"limits":{"dev":2}}}
{"kind":"execute","execution_id":"e-7","prompt":"检查目录","snapshot":{"harness":"dev","cwd":".","model":"example","effort":"high"},"record_meta":{"group":"s1","group_created_at":"2026-12-25T01:00:00Z","first":{"source":"loom","version":1,"execution_id":"e-7","session_id":"s1","agent_id":"main"},"next":{"source":"loom","version":1,"execution_id":"e-7"}}}
{"kind":"status","execution_id":"e-7","state":"preparing"}
{"kind":"status","execution_id":"e-7","state":"queued"}
{"kind":"status","execution_id":"e-7","state":"running","can_steer":true}
{"kind":"steer","execution_id":"e-7","input_id":"i-1","text":"只读检查"}
{"kind":"control_result","execution_id":"e-7","op":"steer","input_id":"i-1","state":"delivered","text":"只读检查"}
{"kind":"stream","execution_id":"e-7","type":"text","text":"正在检查"}
{"kind":"finished","execution_id":"e-7","outcome":"completed","result":{"Text":"检查完毕","NativeID":"thread-9"}}
{"kind":"ack","execution_id":"e-7"}
```

- 注册时 reports 携带在途状态和未确认的 finished。首次 sync 可携带 Storage 连接信息和需优先处理的 interrupt。修改运行器并发或空闲时间也使用 sync。
- execute 可携带 native_session_id。snapshot 的 artifacts 为文件标识列表，read_grants 为按标识签发的下载权限。业务来源只在 record_meta 中透传。
- interrupt 只需 kind 和 execution_id。control_result 的 accepted 表示已接收，delivered 才允许将插话写入对话。rejected 表示未投递。轮次终态通过 finished 表达，取值 completed、cancelled 或 failed。
- inventory 更新资源统计，stream 提供可丢弃的进度。控制与终态保留发送空间。拥塞或重连可能丢失增量，结果以终态为准。记录正文与文件内容走独立 HTTP。
- Web 调用 POST /api/ask，提交 id、agent、text 和可选的 artifacts。withdraw 接受 messageID，interrupt、steer、confirm 接受 executionID。各操作都需会话 id。浏览器接口需要 X-Loom 请求头，登录策略见 README。

## 依赖验收

运行 go test ./... 验证执行生命周期。使用 go list -deps ./cmd/loom-server 检查生产依赖，Server 无需安装编码工具。
