# Cloudflare Tunnel 管理面板

自托管面板用于查看 Cloudflare 账号、区域、隧道和活跃连接器，编辑远程托管隧道的转发规则，检查 DNS 并探测源站。默认采用仅管理模式。已有连接器可继续在原主机上运行。

## 部署

在包含本仓库的目录中执行以下命令。镜像在本机构建，面板端口仅映射到宿主机回环地址。

### Docker Compose

```sh
docker compose up -d --build
docker compose ps
docker compose exec panel cat /data/setup.token
```

### Docker CLI

```sh
docker build -t cf-tunnel-panel:local .
docker volume create cf-panel-data
docker run -d --name cf-panel --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v cf-panel-data:/data cf-tunnel-panel:local
docker exec cf-panel cat /data/setup.token
```

两种部署方式任选一种。访问 [管理面板](http://127.0.0.1:8080)，填写管理员用户名、密码和一次性初始化令牌。密码至少 8 字节。令牌仅保存在权限为 `0600` 的 `setup.token` 文件中，启动日志只记录文件路径。初始化请求的令牌字段为 `setup_token`。账号创建成功后，面板删除文件并建立会话。限制容器日志和数据卷的读取权限。

无人值守部署可在首次启动前同时设置 `PANEL_ADMIN_USER` 和 `PANEL_ADMIN_PASSWORD`，跳过初始化令牌步骤。已有管理员的密码在面板中修改。修改成功后，其他会话会失效。

容器以 UID 1000、GID 1000 运行。使用绑定挂载时，先在宿主机创建专用目录并授予该用户读写权限，例如在 Linux 执行 `sudo install -d -o 1000 -g 1000 -m 0700 /srv/cf-panel`，再将卷映射替换为 `/srv/cf-panel:/data`。远程访问时可在受控网络中配置 HTTPS 反向代理，保留原 Host，覆盖转发协议和客户端地址头，关闭日志流的响应缓冲。

## 凭据与权限

在「凭据与安全设置」添加 **Cloudflare API Token**，设为当前凭据并验证权限。面板通过 Cloudflare API v4 读取和管理授权资源。建议将令牌限定在实际使用的账号和区域，按功能授予权限。

| 功能 | 权限建议 |
| --- | --- |
| 列出账号 | Account Settings Read。账号列表为空或访问被拒绝时，可在凭据中填写 32 位十六进制默认账号 ID |
| 查看隧道、配置与连接器 | Cloudflare Tunnel Read |
| 创建、删除隧道，修改配置，拉取连接器令牌 | Cloudflare Tunnel Write |
| 查找区域、检查记录 | Zone Read、DNS Read |
| 按需创建代理 CNAME | 目标区域的 DNS Write |

权限名称和适用范围可查阅 [Cloudflare API 令牌权限](https://developers.cloudflare.com/fundamentals/api/reference/permissions/) 与 [通过 API 创建隧道](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/get-started/create-remote-tunnel-api/)。验证页会尝试访问部分资源，各账号和区域的授权可能不同。

**Tunnel Token** 用于运行单条隧道的 `cloudflared` 连接器。在「本机连接器」中手动输入或通过 API 获取。面板核对令牌内的账号和隧道 ID，将令牌通过子进程的 `TUNNEL_TOKEN` 环境变量传入。凭据在界面中仅显示掩码。

- `manage_only` 为默认模式，面板不启动本机连接器。
- `manage_and_run` 允许启动、停止、重启和配置面板启动时自动运行。每次启动和退避重试都检查远端托管来源与活跃连接。连接状态未知时阻止启动。已有连接时，可单次确认重复启动，或显式启用高可用多副本。每个副本都需要能访问相应源站。
- 停止本机连接器会取消重试并等待子进程退出。删除隧道时另有清理远端连接的选项，操作前核对其他主机的连接器。
- 源站探测在面板容器内执行。`localhost` 和 `127.0.0.1` 指向容器自身，同一 Docker 网络中的其他服务可使用服务名和容器端口。自定义 CA 证书需以只读方式挂载到允许的目录。

## 架构与数据

React、TypeScript、Tailwind CSS 和 shadcn/ui 构成单页应用。Vite 构建结果通过 Go `embed` 写入面板二进制。Go `net/http` 同时提供前端资源、`/api/v1`、SSE 日志流与 `/healthz`。Docker 镜像另含官方 `cloudflared` 二进制。容器内各连接器由面板作为独立子进程管理。

`/data/panel.db` 使用纯 Go SQLite 和 WAL，保存管理员、会话、凭据、连接器设置、配置基线、备份和审计记录。密码使用 Argon2id 哈希。API Token、Tunnel Token、配置快照和备份使用 AES-256-GCM 加密。未配置外部密钥时，首次启动会创建权限为 `0600` 的 `/data/master.key`。密钥缺失或校验失败时，已有数据库拒绝启动。

- 只读展示本地托管隧道。远程配置在来源、版本及规则有效时允许编辑。预览仅修改选定字段，保留未知字段、显式零值、未编辑的规则和末尾兜底规则。超时字段以整数秒提交。
- 写入与回滚按账号和隧道串行执行。提交前重读远端配置，核对版本号和规范化 JSON 的 SHA-256。发生变化返回 `409 CONFIG_CONFLICT`，界面展示远端变更和待提交内容与远端的差异。重新加载后再编辑。检查与远端写入是两次独立请求，写入后面板再次读取并核对规则和原有顶层字段。远端版本号跳跃时，面板显示警告并记录审计日志。遇到超时先刷新确认实际状态。
- 写入前自动保存原配置。「备份与回滚」可预览整份配置的差异并回滚，回滚前同样备份。首次初始化前的空配置备份仅供核对。DNS 和连接器设置单独管理。DNS 创建前会重新查询同账号下匹配度最高的活动区域，已有冲突记录时返回 `409 DNS_CONFLICT`，已匹配的记录不会重复创建。
- 启动和配置连接器时记录当前凭据。自启与退避重试优先使用已绑定的凭据。绑定的凭据已删除时，面板使用当前凭据重新检查远端状态。旧卷没有绑定记录时，自启先尝试当前凭据，再依次检查其余凭据。面板会保存首个能够核对隧道与连接状态的凭据 ID。连接器状态未知时禁止启动。
- 做离线备份时先停面板，完整复制数据卷，包括数据库及 WAL 文件。妥善保管原主密钥，使用外部密钥时单独备份。恢复时挂载同一份数据和原密钥。删除卷会同时删除卷内备份。

## 环境变量

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `PANEL_LISTEN_ADDR` | `:8080` | HTTP 监听地址。健康检查使用同端口的 `127.0.0.1` |
| `PANEL_DATA_DIR` | `/data` | 持久化目录。未设置时兼容 `DATA_DIR` |
| `PANEL_MASTER_KEY` | 空 | 可指定 32 字节密钥、对应的标准 Base64 或 64 位十六进制编码 |
| `PANEL_ADMIN_USER`、`PANEL_ADMIN_PASSWORD` | 空 | 首次启动时成对设置管理员凭据 |
| `PANEL_CF_API_BASE_URL` | `https://api.cloudflare.com/client/v4` | Cloudflare API 地址。隔离测试时才指向本地服务，API Token 会发送至该地址 |
| `PANEL_CLOUDFLARED_BINARY` | `cloudflared` | 连接器可执行文件路径或命令名 |
| `PANEL_CA_CERT_DIR` | 空 | 探测可读取的 CA 文件根目录，空值禁用自定义 CA |
| `PANEL_TRUST_PROXY` | `false` | 信任反向代理设置的协议和来源地址头 |
| `PANEL_SESSION_TTL` | `24h` | 会话有效期 |
| `PANEL_LOG_RING_SIZE` | `500` | 每条隧道在内存保留的日志行数，范围为 1 至 100000 |
| `PANEL_PROBE_TIMEOUT` | `5s` | 单次源站探测超时上限 |
| `PANEL_ALLOW_LOOPBACK_PROBE` | `true` | 是否允许探测回环地址 |

## 开发与构建

使用 Go 1.27、Node.js 22 的最新补丁版本、npm 和 golangci-lint v2。在仓库根目录执行以下命令。

```sh
make lint
make test
make build
PANEL_DATA_DIR="$PWD/data" ./bin/cf-tunnel-panel
```

`make build-web` 单独生成 `web/dist`。默认 `go build ./...` 和 `go test ./...` 使用占位首页，可在未安装前端依赖时运行。执行 `make build` 会先构建前端，再使用 `-tags embedweb` 编译完整面板。`./bin/cf-tunnel-panel -healthcheck` 仅检查正在运行的本机面板。

```sh
make docker-build
make docker-build-multiarch
```

第一条命令将当前架构的镜像载入本机。第二条命令使用支持多平台和 OCI 导出的 Buildx 构建器，生成包含 `linux/amd64` 和 `linux/arm64` 的 `dist/cf-tunnel-panel.oci.tar`，可通过 `IMAGE` 和 `OCI_ARCHIVE` 指定镜像名和归档路径。隔离测试和逐架构运行步骤见 [端到端验收](docs/E2E.md)。
