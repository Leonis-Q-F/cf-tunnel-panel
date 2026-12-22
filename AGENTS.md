# AGENTS.md — Cloudflare Tunnel Docker 管理面板

本项目为独立自托管 Docker 管理面板，用于管理 Cloudflare Zero Trust 远程托管隧道（`cfd_tunnel`），并按需在本机运行一个或多个 `cloudflared` 连接器。

## 技术栈

- 后端：Go（标准库 `net/http` 路由 + 纯 Go SQLite `modernc.org/sqlite`，零 CGO 便于 `linux/amd64` 与 `linux/arm64` 多架构构建）
- 前端：React + TypeScript + Vite + Tailwind CSS + shadcn/ui，构建产物内嵌至 Go 二进制
- 容器：单 Docker 容器，内置官方 `cloudflared` 二进制，持久化数据挂载 `/data`（SQLite 数据库、`master.key`、备份等），支持 `linux/amd64` 与 `linux/arm64`

## 编码规范（强制执行）

- 架构与控制流：高内聚、低耦合；优先线性控制流，通过早返回避免深层嵌套。
- 接口与参数：显式暴露内部状态与参数，仅在面向用户的外部接口（环境变量、HTTP API 请求缺省项）设置默认值。
- 代码与静态约束：代码自解释，不编写文档注释与解释性注释，仅保留少量阐明设计动因（Why）的注释；以静态检查替代人为约定。
- 测试策略：单元测试禁用 Mock，统一采用集成测试模式（使用真实本地 SQLite、真实 HTTP 辅助服务 `fakecloudflare`、真实本地源站监听、真实子进程）；执行完整的文档驱动端到端（E2E）测试（含 Docker 容器与真实浏览器）。

## 核心架构与安全红线

1. **凭据分离与加密**：
   - 严格区分 **Cloudflare API Token**（管理账号、域名、隧道、配置与 DNS）与 **Tunnel Token**（运行 `cloudflared` 连接器）。
   - 所有敏感凭据在本地使用 AES-256-GCM 加密后写入 SQLite，主密钥来自 `PANEL_MASTER_KEY` 或 `${DATA_DIR}/master.key`（权限 `0600`）。
   - 严禁向前端返回明文 Token；严禁通过命令行参数传递 Tunnel Token（使用 `TUNNEL_TOKEN` 环境变量）；严禁在任何应用日志、HTTP 访问日志或 `cloudflared` 实时日志中输出未脱敏密钥。
2. **远程托管配置无损读写与并发保护**：
   - 首版仅读写 `config_src == "cloudflare"` 的远程托管配置，对 `config_src == "local"` 隧道仅只读展示，不处理本地 `config.yml`。
   - 解析并保留原始 JSON 树（`config` 顶层未知字段、每条 `ingress` 规则的未知字段、每个 `originRequest` 内部未知字段、规则顺序与末尾兜底规则），仅修改用户显式编辑的单条规则字段。
   - 提交 `PUT /configurations` 前必须重读远端最新配置并比对 `version` 与规范化 JSON SHA-256；发生并发变更必须返回 `409 Conflict` 并返回差异，严禁静默覆盖。
   - 每次写入或回滚前必须自动创建 SQLite 备份快照。
3. **DNS 冲突保护**：
   - 检测目标域名在授权 Zone 下的全部现有记录；存在冲突（A/AAAA/指向其他目标的 CNAME 等）时必须明确报告冲突记录详情，严禁静默覆盖。仅在无冲突时按需创建 `proxied: true` 的 CNAME（`<tunnel_id>.cfargotunnel.com`）。
4. **双模式运行与已有连接器防护**：
   - 支持「仅管理现有隧道（`manage_only`，默认）」与「管理并在本机运行（`manage_and_run`）」两种模式。
   - `manage_only` 模式下绝不启动本地 `cloudflared` 进程。
   - 启动本地连接器前检测远端活跃连接器；若远端已有活跃连接器，默认阻断重复启动并展示活跃连接器信息，仅在用户显式确认高可用多副本覆写时才允许启动。
5. **Cloudflare API v4 字段约定**：
   - `originRequest` 中的 `connectTimeout`、`tlsTimeout`、`keepAliveTimeout`、`tcpKeepAlive` 为整数秒（integer），而非 YAML 字符串。
   - `GET /accounts/{account_id}/cfd_tunnel/{tunnel_id}/token` 的 `result` 为 JSON 字符串。

## 静态检查与测试命令

- 后端格式与检查：`gofmt -l .`、`go vet ./...`、`golangci-lint run ./...`
- 后端集成测试：`go test -race -count=1 ./...`
- 前端检查与构建：`cd web && npm run lint && npm run typecheck && npm run build`
- 容器构建与验收：见 `docs/E2E.md`
