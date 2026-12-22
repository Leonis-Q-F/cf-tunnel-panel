# 隔离环境端到端验收

在仓库根目录使用同一个 Bash 会话执行。需要 Go 1.27、golangci-lint v2、Node.js 22 或更新版本、npm、Docker Compose、支持两个 Linux 架构的 Buildx、`curl`、`file`、`jq` 和 Chrome。跨架构执行需要原生节点或已配置模拟器。保留每条命令的退出码、镜像架构和浏览器结果，截图避开密码、令牌与 Cookie。

本流程使用临时卷、独立 Docker 网络、内存中的 Cloudflare 辅助服务和本地源站。仅在回环地址发布 18080、18787 端口。测试期间只使用下文中的测试凭据，保持 `fake-cf` 运行以保留模拟的远端状态。

## 1. 从干净检出验证构建

```bash
set -eu
work=$(mktemp -d)
run="cf-test-$(date +%s)-$$"
docker buildx inspect --bootstrap
docker compose config --quiet
go build ./...
go test ./...
gofmt -l .
go vet ./...
golangci-lint run ./...
go test -race -count=1 ./...
(cd web && npm ci && npm run lint && npm run typecheck && npm run build)
CGO_ENABLED=0 go build -tags embedweb -o "$work/panel" ./cmd/server
go test -tags embedweb ./...
```

未生成 `web/dist` 时，默认构建使用占位首页。`gofmt` 输出应为空，其他命令应成功退出。集成测试使用临时 SQLite、真实 HTTP 服务、HTTP、HTTPS、TCP 源站和子进程，覆盖初始化、CSRF、登录限流、密钥丢失与不匹配、并发写入、写入结果未知时禁止重试、DNS 冲突、令牌归属、退避重试和脱敏日志。

## 2. 双架构镜像与 ELF

```bash
make docker-build-multiarch OCI_ARCHIVE="$work/panel.oci.tar"
tar -xOf "$work/panel.oci.tar" index.json | jq .
for arch in amd64 arm64; do
  tag="cf-tunnel-panel:$run-$arch"
  docker buildx build --platform "linux/$arch" --load -t "$tag" .
  id=$(docker run --rm -d --platform "linux/$arch" -e PANEL_LISTEN_ADDR=:19080 "$tag")
  docker exec "$id" id
  docker exec "$id" cf-tunnel-panel -healthcheck
  docker exec "$id" cloudflared --version
  for bin in cf-tunnel-panel cloudflared; do
    docker cp "$id:/usr/local/bin/$bin" "$work/$bin-$arch"
    file "$work/$bin-$arch"
  done
  docker stop "$id"
done
```

核对两个二进制。amd64 对应 ELF x86-64，arm64 对应 ELF ARM aarch64。面板应为静态链接，连接器版本为 2026.12.0，运行身份为 `1000:1000`。使用非默认端口时，`-healthcheck` 也应返回 0。若首次检查时进程尚未就绪，待服务开始监听后再检查。OCI 导出需要支持该导出器的构建器。

## 3. 创建隔离服务和数据卷

选择与本机 Docker 引擎匹配的平台，生成可执行的测试连接器脚本。脚本检查启动参数与环境变量，并输出可识别的测试字符串。镜像内官方二进制保持原样。

```bash
case "$(docker info -f '{{.Architecture}}')" in
  arm64|aarch64) native=arm64 ;;
  amd64|x86_64) native=amd64 ;;
  *) exit 1 ;;
esac
img="cf-tunnel-panel:$run-$native"
panel="$run-panel"
fake="$run-fake"
api=http://127.0.0.1:18787/client/v4
remote="$api/accounts/11111111111111111111111111111111/cfd_tunnel/tun1"
base=http://127.0.0.1:18080
CGO_ENABLED=0 GOOS=linux GOARCH=$native go build -o "$work/fake-cf" ./cmd/fake-cf
printf '%s\n' '#!/bin/sh' 'set -eu' \
  'test "$*" = "tunnel --no-autoupdate --metrics 127.0.0.1:0 run"' \
  'test -n "$TUNNEL_TOKEN"' 'test "$NO_AUTOUPDATE" = true' \
  'echo "test TUNNEL_TOKEN=$TUNNEL_TOKEN Bearer sample-bearer --token test-arg fake-api-token"' \
  'while true; do echo ready; sleep 2; done' > "$work/connector"
printf '%s\n' '#!/bin/sh' 'read -r request' \
  'printf "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"' > "$work/origin"
chmod 755 "$work/fake-cf" "$work/connector" "$work/origin"
docker network create "$run"
docker volume create "$run"
docker run --rm -d --name "$fake" --network "$run" --network-alias fake \
  --no-healthcheck -p 127.0.0.1:18787:8787 \
  -v "$work/fake-cf:/tmp/fake-cf:ro" --entrypoint /tmp/fake-cf "$img" -listen :8787
docker run --rm -d --name "$panel" --network "$run" \
  -p 127.0.0.1:18080:8080 -v "$run:/data" \
  -v "$work/connector:/tmp/connector:ro" -v "$work/origin:/tmp/origin:ro" \
  -e PANEL_CLOUDFLARED_BINARY=/tmp/connector \
  -e PANEL_CF_API_BASE_URL=http://fake:8787/client/v4 "$img"
curl -fsS --retry 8 --retry-all-errors "$base/healthz"
curl -fsS http://127.0.0.1:18787/healthz
docker exec "$panel" id
docker exec "$panel" stat -c '%u:%g %a %n' /data /data/master.key /data/setup.token
docker exec "$panel" cf-tunnel-panel -healthcheck
docker top "$panel"
docker exec -d "$panel" nc -lk -p 8081 -e /tmp/origin
docker exec "$panel" wget -qO- http://127.0.0.1:8081
```

面板健康响应为 `{"status":"ok"}`，源站返回 `ok`。卷目录属主为 `1000:1000`，权限 `700`，两个凭据文件权限为 `600`。启动源站前，进程列表中应只有面板。等待 Docker 首次健康检查后执行 `docker inspect -f '{{.State.Health.Status}}' "$panel"`，应返回 `healthy`。

## 4. 浏览器初始化与静态资源

1. 使用新浏览器配置文件打开 [本机面板](http://127.0.0.1:18080/)，宽屏视口设为 1440 × 900。在本机终端执行 `docker exec "$panel" cat /data/setup.token`，将值填入「一次性初始化令牌」，创建测试管理员。执行 `docker exec "$panel" test ! -e /data/setup.token` 验证令牌已删除。检查启动日志仅提示文件路径，未输出令牌。
2. 在「凭据与安全设置」添加凭据，名称填 `test`，Cloudflare API Token 填 `fake-api-token`，默认账号 ID 填 `11111111111111111111111111111111`，勾选「设为当前凭据」。保存后验证权限，检查两个账号、各项能力和凭据掩码。切换到 Secondary 后应看到不同隧道，再切回 Main。将默认账号 ID 暂改为测试令牌，确认表单拦截后恢复原账号 ID。
3. 打开 `nas-prod`，在 `/tunnels/tun1` 刷新。应能加载转发规则和版本 v0。检查浏览器网络面板，首页使用 `no-cache`，带哈希的 JS、CSS、SVG 响应包含正确 MIME 和 `immutable`。`/assets/missing.js` 返回 404，`/api/v1/missing` 返回 404 和 JSON 错误码 `NOT_FOUND`。所有变更请求都有 `X-CF-Panel-Request: 1`。SSE 为同源 GET，使用会话 Cookie。
4. 切换深色模式，视口改为 390 × 844，打开规则抽屉，检查标题、输入框、底部操作区与滚动。取消编辑，切回浅色和宽屏。检查 `local-demo` 仅显示只读信息，`empty` 可初始化空配置。随后回到 `nas-prod`。

## 5. 规则、冲突与回滚

1. 点击 `app.example.com` 行的探测按钮，预期 HTTP 200。进入编辑抽屉，源站地址改为 `127.0.0.1:8082`，在高级设置中将连接超时改为 20 秒，匹配顺序改为第 2 条。点击「预览变更」，核对地址、整数秒和位置。检查旧格式 `keepAliveTimeout` 警告。应用变更，确认版本变为 v1，备份中出现 v0。
2. 在终端读取辅助服务保存的原始 JSON，确认未修改字段未丢失。另一个 SSH 规则移动到首位，兜底仍在末尾。

```bash
curl -fsS -H 'Authorization: Bearer fake-api-token' "$remote/configurations" |
  jq -e '.result.version == 1 and (.result.config |
    .["warp-routing"].enabled and .ingress[0].other == false and
    (.ingress[1].extra | has("nullable")) and
    .ingress[1].originRequest.connectTimeout == 20 and
    .ingress[1].originRequest.tlsTimeout == 0 and
    .ingress[1].originRequest.keepAliveTimeout == "90s" and
    .ingress[1].originRequest.custom.tags == ["one","two"] and
    .ingress[-1].catchExtra and .ingress[-1].service == "http_status:404")'
```

3. 再次编辑该规则，将端口改为 8083。停留在预览页，在终端执行下列请求模拟外部写入，之后点击「应用到 Cloudflare」。

```bash
curl -fsS -H 'Authorization: Bearer fake-api-token' -H 'Content-Type: application/json' \
  -d '{}' "$remote/external-edit" -o /dev/null
```

4. 预期 PUT 返回 `409 CONFIG_CONFLICT`。核对「远端最新变更」和「你的变更与远端配置对比」，远端端口仍为 8082，备份数量未变。点击「重新加载远端最新配置」。如需单独验证散列检查，重新预览后以 `{"same_version":true}` 重复外部编辑。
5. 在「备份与回滚」选择 v0 的「对比差异」，填写原因并执行「安全回滚」。检查原地址和顺序已恢复、版本递增，并新增一条「回滚前」备份。

6. 首次初始化新隧道时，辅助服务返回 `result: null`。确认界面仅允许初始化。将测试凭据改为 `missing-config`，重读已有隧道后应看到上游未返回正文的只读提示。恢复 `fake-api-token`。
7. 在辅助服务中给单条规则设置带密码的测试 URL 和 `/keyjson` 路径。打开抽屉，仅修改连接超时。核对预览及提交请求均只传 `origin_request_patch`，辅助服务中的 URL 和路径保持原值。再次编辑时，端口 0、65536 应触发表单错误，`测试.example.com` 和合法端口应能预览。

## 6. DNS 与源站

- 将首条规则域名改为 `conflict.example.com`，预览后提交。进入「DNS 解析」，确认 A 记录 `192.0.2.1` 可见，冲突项没有创建按钮。`ssh.example.com` 初始缺失，点击「创建代理 CNAME」，重新检测后显示已匹配，目标为 `tun1.cfargotunnel.com`，代理已开启。
- 在已登录页面的开发者工具控制台执行以下请求。预期 `409 DNS_CONFLICT`，返回已有记录详情，原记录保持不变。

```js
const result = await fetch('/api/v1/accounts/11111111111111111111111111111111/tunnels/tun1/dns/cname', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-CF-Panel-Request': '1' },
  body: JSON.stringify({ hostname: 'conflict.example.com', zone_id: 'z1' }),
})
console.log(result.status, await result.json())
```

- 在「健康与探测」分别探测 `http://127.0.0.1:8081`、`http_status:404` 和 `http://169.254.169.254`。预期显示 HTTP 200、固定状态码 404、禁止访问元数据地址。探测全部源站时，未启动的 SSH 端口应显示连接失败。

## 7. 连接器、日志与持久化

1. 进入「本机连接器」，初始模式为仅管理，启动按钮禁用。`docker top "$panel"` 应只显示面板和本地测试源站。切换到「管理并在本机运行」，点击「通过 API Token 拉取 Tunnel Token」。保持自动运行和允许多副本关闭。
2. 点击「启动」，应收到 `409 REMOTE_CONNECTOR_ACTIVE`，确认窗口列出活跃连接。此时仍无连接器进程。点击「确认本次重复启动」，检查 PID、启动时间和实时终端。`docker top "$panel"` 中可见 `/tmp/connector`，参数中无令牌。
3. 日志出现 `ready` 和 `[REDACTED]`。历史日志、实时日志和网络响应中均不应含测试脚本输出的明文密钥。检查日志流为 `text/event-stream`，包含 `status`、`log` 和每 15 秒一次的 `ping`。点击停止，PID 清空。再次启动仍应被远端活跃连接拦截，取消确认。
4. 保留辅助服务和卷，重启面板。检查管理员、原凭据、备份和审计记录仍在。新浏览器会话用原密码登录，验证权限并重新打开隧道。已保存的 Tunnel Token 应显示「API 拉取」，无需再次获取即可触发重复启动确认。确认后启动再停止，验证重启后解密可用。重启时保留原浏览器日志页，重连后核对 `boot_id` 已更换，从 `seq=1` 开始显示新日志，并核对断线期间的日志未重复。

```bash
docker restart "$panel"
curl -fsS --retry 8 --retry-all-errors "$base/healthz"
docker exec "$panel" cf-tunnel-panel -healthcheck
docker exec "$panel" test ! -e /data/setup.token
docker top "$panel"
```

5. 分别在密码修改和退出登录操作前清除浏览器会话 Cookie，提交后应收到 `401` 并回到登录页。两次验证之间重新登录。

6. 通过本地反向代理访问面板，先允许所有请求并登录。在代理上仅阻断 `/runner/logs/stream`，切换隧道再打开本机连接器页。应在 SSE 尚未建立时看到历史日志。恢复转发并重新进入，检查日志序号未重复。
7. 在本地代理上让 `POST /api/v1/auth/logout` 返回 503，然后点击退出。面板应显示错误并保持登录状态。恢复转发后再次退出，确认回到登录页。
8. 将测试凭据改为 `deny-delete`。在有活跃连接的测试隧道上勾选清理连接并删除，确认面板报告连接已清理、删除失败，列表仍有该隧道且连接数已更新。恢复 `fake-api-token`。

测试源站由 `docker exec` 启动，重启后如需再次探测，请重跑第 3 节的 `nc` 命令。最后只清理本次创建的测试资源。

```bash
docker stop "$panel" "$fake"
docker volume rm "$run"
docker network rm "$run"
docker image rm "cf-tunnel-panel:$run-amd64" "cf-tunnel-panel:$run-arm64"
find "$work" -maxdepth 1 -type f -delete
rmdir "$work"
```
