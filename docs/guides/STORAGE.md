# 附件与执行回放

纯对话只需 Server 和 Runtime。启用附件与记录时另启动 Storage。以下假设浏览器和三个进程都在本机。为 Storage 单独生成随机密钥，使用同一安全配置源注入 Server 和 Storage。Runtime 无需配置存储主密钥。

```bash
export LOOM_STORAGE_URL=http://127.0.0.1:7332
export LOOM_WEB_ORIGIN=http://127.0.0.1:8555
read -rsp 'Storage token: ' LOOM_STORAGE_TOKEN
export LOOM_STORAGE_TOKEN
./bin/loom-storage --dir .loom/storage
```

Server 启动前设置相同的 LOOM_STORAGE_URL 和 LOOM_STORAGE_TOKEN。Runtime 初次连接获取存储地址及写入凭据。更换存储地址或密钥后重启相关进程。跨机需配置可达的 HTTPS 入口，Storage 可放在 TLS 反向代理后，LOOM_WEB_ORIGIN 要与浏览器地址的协议、主机和端口完全一致。配置 LOOM_IMPORT_HOSTS 为逗号分隔的可信 HTTPS 主机名可开启链接转存，默认关闭，拒绝重定向。

## 数据流

若反向代理将浏览器同源的 `/v1/` 路由到 Storage，可在 Server 设置 `LOOM_STORAGE_SAME_ORIGIN=1`。浏览器拿到相对路径，Runtime 仍使用 `LOOM_STORAGE_URL`。Storage 的 `LOOM_WEB_ORIGIN` 应与浏览器入口一致。见[部署说明](DEPLOY.md)。

- Web 选择文件或输入允许的链接。浏览器从 /api/storage 取得短期授权后直接访问 /v1/artifacts 或 /v1/artifacts/import。上传授权绑定当前群与发送成员。Storage 在上传或转存完成后返回 `artifact_id` 和 15 分钟内有效的 `receipt`，Web 将这两项作为 `artifacts` 数组的元素随消息提交。Server 核验归属、有效期和重复项，失败时整条消息不进入群历史。凭据过期需重新上传。会话只保存引用。Runtime 在助手工作目录中创建临时输入目录，下载完成才排队，结束后清理。文件按 ID 命名，目前作为本地路径提供给工具。
- 在执行详情下载输入或产物，使用“回放执行记录”查看该轮保留的输入、已送达插话、原生调用与结果、用量及最终回复。记录可能包含系统指令、命令与文件内容。常见凭据字段和凭据格式会被遮盖，但无法识别任意文本中的全部敏感信息。部署时限制读取权限，将存储目录置于助手可访问工作区之外。
- `data.format=native` 表示经过筛选的原生事件，`adapter` 表示 Loom 组装的输入或执行摘要。执行摘要中的 `data.cwd` 是 Runtime 准备后交给 Harness 的绝对路径。正常回放只按 RecordID 排序，结尾摘要中的用量与原生用量不累加。完整性只校验已采集帧的连续性。无效或超过 4 MiB 的单帧会以 omitted 标明内容缺失。
- Runtime 通过 POST /v1/records/batches 批写。存储按批次写入不可变文件，启动时重建内存索引。GET /v1/records?stream=e-7 查询该轮，按序号分页。e-7-10 表示流 e-7 的第 10 帧。complete 为 true 需要尾帧声明且从 1 开始连续。false 表示存在缺口，null 表示尾帧仍未知。
- 默认文件上限 1 GiB，记录上限 128 MiB，参数为 --artifact-bytes 和 --record-bytes。超过上限时尽量降至 80%。文件按最近内容读取时间回收。记录按最早创建的会话整组回收，跳过一小时内仍有未完成流的组。已回收项返回 410。

Web、Server 与 Storage 需同版更新。上传凭据只用于发送前的归属校验，不能读取文件。组内委派附件及获准的跨群派发使用已发布的文件引用，下载授权单独签发。上述上传凭据只覆盖 Web，Runtime 产物仍信任已登记实例与其关联的发布工具回执。

## 发布产物

将 loom-storage 放到执行机 PATH 后启动 Runtime。在 Web 登记 delivery 并授权 delivery.publish_file。该工具按 stdio 协议读取相对工作目录的普通文件，成功后返回 artifact_id。执行机注入上传授权。工具进程须继承 LOOM_STORAGE_URL 和 LOOM_UPLOAD_GRANT。适配器只从相应工具的成功结果提取引用。Server 按轮下发发布工具配置，Runtime 校验完整命令和授权，其余自定义 MCP 保留执行机本地配置。

## 故障边界

执行回执和待写批次分别保留在 Runtime 内存。待写缓冲约 32 MiB，网络错误退避重试。确定性冲突停止重试。缓冲不足时停止记录受影响的流，不生成虚假的完整声明。正常退出时 Runtime 等待存储写入，最多 3 秒。进程崩溃或超时可能丢失未确认记录。Storage 单进程独占数据目录，记录索引常驻内存。首版面向同一可信工作区，部署者需要隔离不同信任域。
