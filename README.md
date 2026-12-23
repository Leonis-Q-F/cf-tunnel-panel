# cf-tunnel-panel

A self-hosted Docker panel for managing remotely configured Cloudflare Tunnels and optionally running local `cloudflared` connectors.

[English](README.md) | [简体中文](README.zh-CN.md)

[![CI](https://github.com/Leonis-Q-F/cf-tunnel-panel/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Leonis-Q-F/cf-tunnel-panel/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue)](https://github.com/Leonis-Q-F/cf-tunnel-panel/blob/main/LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8)](https://github.com/Leonis-Q-F/cf-tunnel-panel/blob/main/go.mod)
[![React 19](https://img.shields.io/badge/React-19-087EA4)](https://github.com/Leonis-Q-F/cf-tunnel-panel/blob/main/web/package.json)
[![Docker: amd64 / arm64](https://img.shields.io/badge/Docker-amd64%20%2F%20arm64-2496ED)](https://github.com/Leonis-Q-F/cf-tunnel-panel/blob/main/Makefile)
[![cloudflared 2026.12.0](https://img.shields.io/badge/cloudflared-2026.12.0-F38020)](https://github.com/Leonis-Q-F/cf-tunnel-panel/blob/main/Dockerfile)

## Overview and key features

Select a credential and account to inspect tunnels, connections and zones. The default `manage_only` mode leaves existing connectors on their hosts and never starts a local connector.

- **Ingress rules.** Edit individual fields on remote tunnels. The panel preserves unknown JSON fields, explicit zero values and the final catch-all. Rule order changes only when you move a rule. Locally managed tunnels are read-only.
- **Conflict detection and rollback.** Before writing, the panel refetches the configuration and compares its version and canonical JSON SHA-256 hash with the editing baseline. A mismatch returns `409 CONFIG_CONFLICT` with the remote changes and a comparison against your proposal. Reload and reapply your changes. Each write or rollback first saves the previous configuration in SQLite.
- **Permissions and DNS.** Check read and write access in one pass. Inspect all records for a hostname and create a proxied CNAME only on request. Conflicts return `409 DNS_CONFLICT` with record details.
- **Local connectors.** In `manage_and_run` mode, the panel checks active remote connections before launch. Unknown status blocks startup. An active connector requires explicit confirmation or an enabled high-availability replica setting. Follow redacted logs over Server-Sent Events (SSE).
- **Origin probes.** Check HTTP, HTTPS and TCP connectivity from the panel container with address checks to mitigate SSRF. Loopback refers to the container itself.
- **Deployment.** A single image per platform includes the UI, server and connector for `linux/amd64` or `linux/arm64`.

## Screenshots

All examples use synthetic data from `fakecloudflare`. The interface is in Simplified Chinese.

![Ingress rules and probe results in light mode](docs/screenshots/rules-light.png)

| Dark mode | Permission verification |
| --- | --- |
| ![Ingress rules](docs/screenshots/rules-dark.png) | ![Read and write access](docs/screenshots/verify-permissions.png) |
| **Change preview** | **DNS inspection** |
| ![Origin and timeout changes](docs/screenshots/diff-preview.png) | ![Conflicting and missing records](docs/screenshots/dns-inspector.png) |

## Architecture

```mermaid
flowchart LR
    Browser["Browser"] -->|HTTP and SSE| Panel
    subgraph Docker["Docker"]
        Panel["Go server + embedded React UI"] --> DB["SQLite in /data"]
        Panel -->|Optional process| Connector["cloudflared"]
    end
    Panel -->|API Token| API["Cloudflare API v4"]
    Connector -->|Tunnel Token| Edge["Cloudflare network"]
    Connector --> Origin["Origin services"]
    Panel -->|Probes| Origin
```

Go `net/http` serves the Vite build, `/api/v1` and `/healthz`. Pure-Go SQLite uses WAL mode in `/data/panel.db`. Mount `/data` persistently. The container runs as UID/GID `1000:1000` with `NO_AUTOUPDATE=true`.

## Quick start

Run one of the following methods from the repository root. Both build locally and publish only on the host loopback interface.

### Docker Compose

```sh
docker compose up -d --build
docker compose ps
docker compose exec panel cat /data/setup.token
```

Open [the panel](http://127.0.0.1:8080), enter the one-time token and create an administrator with a password of at least eight bytes. The panel deletes the token file and signs you in. Add a credential under **凭据与安全设置**, activate it and select **验证权限**.

**Unattended bootstrap.** Before the first start, copy [.env.example](.env.example) to `.env`, run `chmod 600 .env` and set both `PANEL_ADMIN_USER` and `PANEL_ADMIN_PASSWORD`. Start Compose and sign in directly. Remove both values and recreate the container after setup. Change an existing password in the UI.

### Standalone Docker

```sh
docker build -t cf-tunnel-panel:local .
docker volume create cf-panel-data
docker run -d --name cf-panel --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v cf-panel-data:/data cf-tunnel-panel:local
docker exec cf-panel cat /data/setup.token
```

Complete the same browser setup. For a Linux bind mount, first run `sudo install -d -o 1000 -g 1000 -m 0700 /srv/cf-panel` and replace the volume mapping with `/srv/cf-panel:/data`.

## Reverse proxy configuration

Use a trusted HTTPS reverse proxy on the same host. Restrict direct access to the panel, set `PANEL_TRUST_PROXY: "true"` under `services.panel.environment` in [docker-compose.yml](docker-compose.yml) and run `docker compose up -d`. Preserve the original Host, overwrite forwarding headers and disable response buffering for SSE.

### Nginx

Place this location inside the HTTPS server block.

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_buffering off;
}
```

### Caddy

```caddyfile
panel.example.com {
    reverse_proxy 127.0.0.1:8080 {
        header_up Host {http.request.hostport}
        header_up X-Forwarded-Proto {scheme}
        header_up X-Forwarded-For {remote_host}
        flush_interval -1
    }
}
```

## Cloudflare API Token permissions

Scope the **API Token** to the accounts and zones you manage. The panel uses it for management requests to API v4.

| Permission | Purpose |
| --- | --- |
| Account: Read (Account Settings) | List accounts |
| Zone: Read | Discover authorized zones |
| Cloudflare Tunnel: Read/Edit | Read tunnels, configurations and connections. Add Edit to create or delete tunnels, update configuration or fetch a connector token. |
| DNS: Read/Edit (optional) | Read records to check conflicts. Add Edit to create a proxied CNAME. |

Verification supports User and Account API Tokens. For an Account API Token, supply the 32-digit hexadecimal default account ID. If user verification is denied, the panel retries against that account.

A single verification run discovers accounts and zones, samples tunnel access in up to five accounts and DNS access in up to ten zones, and checks available token policies for write access. It performs no trial writes and requires no additional `API Tokens:Read` grant. **Readable · Write unconfirmed** (`可读 · 写入待确认`) means reads succeeded and the available policy data leaves write access unresolved. Review the token scope before making changes.

A **Tunnel Token** runs `cloudflared` for one tunnel. Enter it under **本机连接器** or retrieve it via the API. The panel checks the account and tunnel IDs and passes the token in the child process's `TUNNEL_TOKEN` environment variable, keeping it out of command arguments.

## Security model

- Passwords use Argon2id. The server writes `setup.token` with mode `0600` and logs only the file path. It never prints the token to stdout or logs.
- Sessions use an `HttpOnly`, `SameSite=Lax` cookie with `Secure` over HTTPS. Login is limited to eight attempts per IP per minute.
- State-changing requests require `X-CF-Panel-Request: 1`. When present, `Origin` must match the request scheme and host.
- AES-256-GCM protects stored tokens, configuration snapshots and backups. Redaction includes the current request's API token. Connector logs are filtered before streaming.
- Probes check every resolved IP and dial those addresses directly. They block link-local unicast, unspecified addresses and metadata endpoints including `100.100.100.200` and `fd00:ec2::254`. HTTP probes do not follow redirects. Private networks remain reachable. Set `PANEL_ALLOW_LOOPBACK_PROBE=false` to exclude loopback.
- The non-root [Docker image](Dockerfile) copies `cloudflared` 2026.12.0 from an upstream image pinned by SHA-256 digest.

## Backup, restore and zero-data-loss upgrade

Keep `/data/panel.db` and the matching `/data/master.key` together. If you supplied `PANEL_MASTER_KEY`, back it up separately and supply the same value on every start. Protect the archive as a secret. In-panel rollback restores remote tunnel configuration only. **Never run `docker compose down -v` on data you want to keep.**

For the supplied Compose volume, stop the panel gracefully so SQLite can checkpoint its WAL. Archive the entire volume read-only, including any remaining WAL files. This also stops local connectors, so plan for downtime.

```sh
set -e
umask 077
docker compose stop
volume=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$(docker compose ps -aq panel)")
test -n "$volume"
archive="$HOME/cf-panel-$(date +%Y%m%d-%H%M%S).tgz"
docker run --rm -v "$volume:/data:ro" --entrypoint tar cf-tunnel-panel:local \
  -C /data -czf - . > "$archive"
tar -tzf "$archive"
```

**Upgrade.** Check that the archive contains the database and any generated key. Update the checkout, keep the same Compose project name, volume and key, then rebuild and verify health.

```sh
docker compose up -d --build --wait
docker compose exec panel cf-tunnel-panel -healthcheck
```

**Restore.** Stop the existing panel. Use a new Compose project name with an empty volume and the matching source version. Keep this project name for subsequent Compose commands. Set `archive` to the backup path and restore any external key before startup. Verify login, credentials and configuration before retiring the old volume.

```sh
set -e
test -s "$archive"
export COMPOSE_PROJECT_NAME="cf-restore-$(date +%s)"
docker compose create --build panel
volume=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$(docker compose ps -aq panel)")
test -n "$volume"
docker run --rm -i -v "$volume:/data" --entrypoint tar cf-tunnel-panel:local \
  -C /data -xzf - < "$archive"
docker compose up -d --wait
docker compose exec panel cf-tunnel-panel -healthcheck
```

## Environment variables

[Configuration source](internal/config/config.go) · [Template](.env.example). Compose interpolates only the two bootstrap fields and `PANEL_MASTER_KEY` from `.env`. Set other overrides in `services.panel.environment`. For standalone Docker, add `--env-file .env` before the image name.

| Variable | Default | Purpose |
| --- | --- | --- |
| `PANEL_LISTEN_ADDR` | `:8080` | HTTP listen address. Match the container port mapping. |
| `PANEL_DATA_DIR` | `/data` | Data directory. Falls back to `DATA_DIR` when unset or empty, then `/data`. The image explicitly sets this variable. |
| `PANEL_CF_API_BASE_URL` | `https://api.cloudflare.com/client/v4` | API base URL. Tokens go to this endpoint. Override only for trusted isolated tests. |
| `PANEL_CLOUDFLARED_BINARY` | `cloudflared` | Connector command or executable path |
| `PANEL_CA_CERT_DIR` | Empty | Allowed CA file root for probes. Empty disables custom CA files. |
| `PANEL_MASTER_KEY` | Empty | 32 raw bytes, standard Base64 of 32 bytes or 64 hex digits. Empty uses `master.key` (mode `0600`). |
| `PANEL_ADMIN_USER` | Empty | Initial username. Set together with the password. |
| `PANEL_ADMIN_PASSWORD` | Empty | Initial password. Applies only before an administrator exists. |
| `PANEL_TRUST_PROXY` | `false` | Trust `X-Forwarded-Proto` and `X-Forwarded-For` from the proxy |
| `PANEL_SESSION_TTL` | `24h` | Session lifetime, positive Go duration |
| `PANEL_LOG_RING_SIZE` | `500` | In-memory log lines per tunnel, 1–100000 |
| `PANEL_PROBE_TIMEOUT` | `5s` | Probe timeout ceiling, positive Go duration |
| `PANEL_ALLOW_LOOPBACK_PROBE` | `true` | Allow probes to loopback addresses |

## Local development, testing and multi-architecture builds

Use Go 1.27, Node.js 22 with npm, golangci-lint v2, Make and Docker Buildx. Run the [Makefile](Makefile) targets from the repository root.

```sh
make lint
make test
make build
go test -tags embedweb ./...
PANEL_DATA_DIR="$PWD/data" PANEL_LISTEN_ADDR=127.0.0.1:18080 ./bin/cf-tunnel-panel
```

- `make lint` checks Go formatting, vet, golangci-lint, ESLint and TypeScript. `make test` runs `go test -race -count=1 ./...`. Integration tests use temporary SQLite databases, a local `fakecloudflare` HTTP service, live origin listeners and child processes without mocks.
- `make build-web` generates `web/dist`. `make build` runs it and builds `bin/cf-tunnel-panel` with `CGO_ENABLED=0` and `-tags embedweb`. The default Go build serves a placeholder page.
- `make docker-build` loads a native image. `make docker-build-multiarch` exports both Linux architectures to `dist/cf-tunnel-panel.oci.tar` using a Buildx builder with OCI export. Override `IMAGE`, `PLATFORMS` or `OCI_ARCHIVE` as needed.

### Browser tests

Stop the local development server first. Follow the [isolated E2E guide](docs/E2E.md) for Docker, Chrome, conflict handling and persistence. To run the [Playwright credential tests](e2e/profiles.cjs), use the same Bash session after section 3 with Chrome installed. Start a separate panel with a fresh anonymous volume and the guide's `fake` service. The test login below is for this disposable container only.

```bash
(
  set -e
  tools=$(mktemp -d)
  trap 'rm -rf "$tools"' EXIT
  npm install --prefix "$tools" playwright
  id=$(docker run --rm -d --network "$run" -p 127.0.0.1:18467:18467 \
    -e PANEL_LISTEN_ADDR=:18467 -e PANEL_CF_API_BASE_URL=http://fake:8787/client/v4 \
    -e PANEL_ADMIN_USER=qa -e PANEL_ADMIN_PASSWORD=isolated-qa-only "$img")
  trap 'docker stop "$id" >/dev/null; rm -rf "$tools"' EXIT
  curl -fsS --retry 8 --retry-all-errors http://127.0.0.1:18467/healthz
  NODE_PATH="$tools/node_modules" PANEL_E2E_PORT=18467 node --test e2e/profiles.cjs
)
```

## Contributing, security and license

Read [AGENTS.md](AGENTS.md) before submitting a pull request. Include the relevant integration tests and E2E results. Report vulnerabilities privately under the [security policy](SECURITY.md). Distributed under the [MIT License](LICENSE).
