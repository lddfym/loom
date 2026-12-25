# 架构与验收范围

[当前架构](ARCHITECTURE.md)和[执行协议](EXECUTION.md)描述代码。九项议题的设计取舍、参考报文与完整验收清单保留在[评审稿](drafts/TRACE.md)。

| 检查目标 | 验证入口 |
| --- | --- |
| 按执行编号、严格解析、缺口和末帧 | internal/api/storage、internal/storage |
| 跨会话委派和汇总 | internal/server/collaboration/coordination_test.go |
| 重连、实例接替、停止和进程复用 | internal/runtime/worker、internal/server/registry |
| 快照、队列、撤回和终态 | internal/server/collaboration、internal/runtime/scheduler |
| 两种原生查询协议与适配 | internal/runtime/harness 及其子包 |
| 直传、LRU、发布和回放 | internal/storage/service_test.go、internal/server/httpapi、web |

当前执行适配以单个进程同一时刻服务一轮为边界。一个进程并行托管多个原生会话、高负载时跨机器长期掉线、提交与派生工作之间的崩溃点、持久化待写日志和真实账号的多版本兼容性仍需单独验证。记录只保留允许采集的内容，工具参数、命令正文、文件正文和内部推理不进入工具进度。
