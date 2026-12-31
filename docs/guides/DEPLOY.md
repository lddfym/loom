# Loom 部署包

本版须同时替换 Server、Runtime 和 Web，使用全新的 Server 数据目录。会话格式为 schema 3，旧目录不自动迁移。已有环境请保留原目录和整套旧程序，回退时成套切换。若启动提示跨群提交中断，请先备份并核对 pending-pair.json 所列两群的消息和收件，再处理标记。

解压后进入 `loom-<系统>-<架构>/`。三个可执行程序在 `bin/`，工作台静态资源在 `web/`。使用相同版本的程序和页面。部署包不含运行数据、密码和第三方编码工具。

## 单机启动

机器需安装 Nginx 和 OpenSSL。以普通用户在同一个 Bash 终端里运行，确保该用户可读取 `web/`。以下示例将运行数据保存在包外的私有目录。首次部署时运行一次密钥生成步骤，重启时复用密钥文件。

```bash
umask 077
export PATH="$PWD/bin:$PATH"
state="$(cd .. && pwd)/data"
mkdir -p "$state"/{server,runtime,storage,workspaces}
for name in runtime storage; do
    test -s "$state/$name.token" || openssl rand -hex 32 > "$state/$name.token"
done
loom-runtime --home "$state/runtime" --list
```

确认目标机器已安装并登录要开放的 Harness。下例选用 codex，可换成清单中的其他名称。

```bash
LOOM_STORAGE_TOKEN="$(cat "$state/storage.token")" \
LOOM_WEB_ORIGIN=http://127.0.0.1:8555 \
  loom-storage --dir "$state/storage" &
storage_pid=$!

LOOM_STORAGE_SAME_ORIGIN=1 LOOM_STORAGE_URL=http://127.0.0.1:7332 \
LOOM_STORAGE_TOKEN="$(cat "$state/storage.token")" \
LOOM_RUNTIME_TOKENS="{\"dev\":\"$(cat "$state/runtime.token")\"}" \
  loom-server --home "$state/server" --host 127.0.0.1 --origin http://127.0.0.1:8555 &
server_pid=$!

LOOM_RUNTIME_TOKEN="$(cat "$state/runtime.token")" \
  loom-runtime --name dev --server ws://127.0.0.1:7443 \
    --home "$state/runtime" --root "$state/workspaces" --harness codex &
runtime_pid=$!

mkdir -p logs
nginx -p "$PWD/" -c nginx.conf -t && nginx -p "$PWD/" -c nginx.conf
```

在本机打开 http://127.0.0.1:8555，首次启动后从 `$state/server/web.password` 读取登录密码。选择工作目录 `.` 即使用 `$state/workspaces`。停止时在原终端中执行 `nginx -p "$PWD/" -c nginx.conf -s quit` 和 `kill "$runtime_pid" "$server_pid" "$storage_pid"`。长期部署请用服务管理器托管。

## 反向代理

远程访问应使用受保护的 HTTPS 入口。将浏览器的完整来源（协议、主机及非默认端口）同时传入 Server 的 `--origin` 和 Storage 的 `LOOM_WEB_ORIGIN`。代理保留 Host、Origin、X-Loom 和认证头。只在可信机器开放执行端口。

示例配置只监听本机 8555，远程部署时同时调整 `listen` 和 `server_name`。Nginx 的根目录只指向公开的 `web/`。更换页面时可单独替换这个目录，保持 API 契约一致即可。严禁把数据、凭据或二进制放到静态目录中。

| 路径 | 处理方 |
| --- | --- |
| `/api/` | Server 处理登录、会话和控制请求 |
| `/mcp` | Server 处理执行期工具调用，代理不转发登录 Cookie |
| `/v1/` | Storage 处理文件与记录，代理不转发登录 Cookie |
| 其他 | Nginx 读取 `web/`，缺失的文件返回 404 |

共用入口时 Server 设置 `LOOM_STORAGE_SAME_ORIGIN=1`，浏览器使用相对授权地址。Runtime 通过 `LOOM_STORAGE_URL` 直连 Storage。若浏览器直接使用独立的 HTTPS 存储域名，去掉该变量，设置双方可达的存储地址，并在静态页面的 Content-Security-Policy 中将该域名加入 `connect-src`。

## 可选的走查登录

仅在受信任的走查环境为 Server 设置 `LOOM_REVIEW=1` 并指定 `--origin`。在部署机上用 Python 3 生成一次性链接，参数与 Server 的 `--home` 和 `--origin` 一致。

```sh
python3 bin/review-link.py "$state/server" https://review.example.com
```

持有链接的人可以操作工作台和执行机。仅私下交给授权用户，避免把输出写入日志。链接在签发后 24 小时内可用一次，首次进入后请收藏普通首页。同一浏览器可保持登录至签发后 7 天，退出立即失效。更换设备或清空 Cookie 后需新链接或密码。走查结束时移走 `$state/server/review` 目录即可立即撤销全部邀请及走查登录，移除环境变量并重启 Server 可关闭此功能。普通密码登录仍有效。
