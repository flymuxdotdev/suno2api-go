# Suno2API 安装指南

[English](INSTALL.md) | 简体中文 | [日本語](INSTALL_JA.md) | [给 AI 助手的安装手册](INSTALL_AGENT.md)

本文介绍如何部署 Suno2API 并完成首次配置。

> **想让 AI 帮你装？** 把下面这句话发给 Claude Code、Codex 等能执行命令的 AI 助手：
>
> ```text
> 按 https://github.com/flymuxdotdev/suno2api-go/blob/main/docs/INSTALL_AGENT.md 在这台服务器上安装 Suno2API
> ```

## 目录

- [1. 选择部署方式](#1-选择部署方式)
- [2. Docker Compose 部署（推荐）](#2-docker-compose-部署推荐)
- [3. 首次配置](#3-首次配置)
- [4. 单容器 docker run](#4-单容器-docker-run)
- [5. 预编译二进制](#5-预编译二进制)
- [6. 从源码构建](#6-从源码构建)
- [7. MCP Server](#7-mcp-server)
- [8. HTTPS 与反向代理](#8-https-与反向代理)
- [9. 配置参考](#9-配置参考)

## 1. 选择部署方式

Suno2API 依赖 PostgreSQL、Redis 和一个 S3 兼容的对象存储（存放生成的音频与封面）。

| 方式 | 适合 | 自带依赖 |
|------|------|----------|
| [Docker Compose](#2-docker-compose-部署推荐) | 大多数单机部署，**推荐** | PostgreSQL 18、Redis 8、RustFS（可选）、MCP（可选） |
| [单容器 docker run](#4-单容器-docker-run) | 已有 PostgreSQL / Redis / S3 | 无 |
| [预编译二进制](#5-预编译二进制) | 不用 Docker，交给 systemd 管理 | 无 |
| [从源码构建](#6-从源码构建) | 需要自行修改或打包 | 无 |

镜像（`linux/amd64`、`linux/arm64`）发布在 GHCR：`ghcr.io/flymuxdotdev/suno2api-go` 与 `ghcr.io/flymuxdotdev/suno2api-go-mcp`。二进制包（`linux/amd64`、`linux/arm64`、`darwin/arm64`、`windows/amd64`）在 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases)。

默认端口：

| 端口 | 用途 | 是否对外 |
|------|------|----------|
| `8000` | 管理后台 + `/api/` + `/v0/` 网关 | 是（建议经 HTTPS 反代） |
| `9000` | 内置 RustFS 的 S3 接口 | 是：客户端用预签名链接从这里下载媒体 |
| `9001` | RustFS 控制台 | 否（只绑定 `127.0.0.1`） |
| `8090` | MCP Server（可选） | 按需 |
| `9464` | Prometheus 指标 | 否 |

## 2. Docker Compose 部署（推荐）

前置要求：Docker 20.10+、Docker Compose v2、`openssl`、`git`。

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy

# 生成 .env：随机加密密钥、数据库 / Redis / RustFS 密码、初始超管账号（权限 600）
bash init.sh

docker compose up -d
```

`init.sh` 会在终端打印**初始超管的邮箱和密码**以及 RustFS 的访问密钥，这些值也写在 `deploy/.env` 里。不要用 `--force` 重新生成已经在用的 `.env`：加密密钥一变，数据库里加密保存的凭证就无法解密了。

启动后确认服务正常：

```bash
docker compose ps                           # suno2api 显示 healthy，suno2api-init 显示 exited (0)
curl -fsS http://127.0.0.1:8000/api/health  # {"status":"ok"}
```

首次启动时 `suno2api-init` 会执行数据库迁移，并在 `users` 表为空时用 `.env` 里的 `SUPERUSER_EMAIL` / `SUPERUSER_PASSWORD` 创建超管。想手动创建超管，把这两项留空，启动后执行：

```bash
docker compose exec -it suno2api ./server -conf /data/conf create-superuser
```

`.env` 中常改的项：

| 变量 | 说明 |
|------|------|
| `SUNO2API_VERSION` | 镜像标签，默认 `latest`；生产环境建议固定为某个版本 |
| `COMPOSE_PROFILES` | `rustfs`（内置对象存储，默认开启）、`mcp`（MCP Server），逗号分隔 |
| `BIND_HOST` / `HTTP_PORT` | 主服务绑定地址与端口；放在同机反代后面时把 `BIND_HOST` 设为 `127.0.0.1` |
| `SUNO2API_AUTH_COOKIE_SECURE` | 通过 HTTPS 访问时设为 `true`；纯 HTTP 访问必须保持 `false`，否则无法保持登录 |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | 反代的 IP / CIDR，用来识别真实客户端 IP |

修改 `.env` 后执行 `docker compose up -d` 让它生效。

## 3. 首次配置

### 3.1 登录

打开 `http://<服务器地址>:8000`，用初始超管登录，然后在个人资料里改掉 `init.sh` 生成的密码。

### 3.2 配置对象存储（必需）

没有对象存储就无法保存生成的音频和封面。进入「系统设置 → 对象存储」：

**使用内置 RustFS**（`COMPOSE_PROFILES` 含 `rustfs`）：

| 字段 | 值 |
|------|----|
| 类型 | S3 兼容 |
| Endpoint | `http://rustfs:9000`（容器内部地址） |
| 公网访问端点 URL | `http://<服务器地址>:9000`，或你为 RustFS 配置的 HTTPS 域名 |
| Bucket | `suno2api`，并开启「不存在时自动建桶」 |
| Access Key / Secret Key | `.env` 中的 `RUSTFS_ACCESS_KEY` / `RUSTFS_SECRET_KEY` |
| 寻址方式 | Path-style |

公网访问端点会写进返回给客户端的预签名下载链接，必须是**客户端能访问到的地址**，不能填 `rustfs:9000` 或 `127.0.0.1`。

**使用外部 S3 / Cloudflare R2 / 阿里云 OSS / 七牛云等**：把 `rustfs` 从 `COMPOSE_PROFILES` 中删掉，执行 `docker compose up -d --remove-orphans`，再在同一页面填写外部存储的参数。

保存前可以用页面上的连接测试确认配置可用。

### 3.3 下一步

部署到这里就完成了。接下来在「账号管理」中添加 Suno 账号（用 [Suno Cookie Exporter](../tools/suno-cookie-exporter/README.md) 导出），在「API 密钥」中创建 Key，就可以调用 `/v0/` 接口了，用法见 [README](../README_CN.md#api-概览)。

## 4. 单容器 docker run

适合已经有 PostgreSQL 15+、Redis 7+ 和 S3 兼容存储的环境。

```bash
docker pull ghcr.io/flymuxdotdev/suno2api-go:latest

# 加密密钥：生成一次后妥善保存
SECRET_KEY="$(openssl rand -base64 48)"
DB='postgres://user:pass@db:5432/suno2api?sslmode=disable'

# 创建初始超管（会先执行数据库迁移）
docker run --rm -it \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_DATABASE_SOURCE="$DB" \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server -conf /data/conf create-superuser

# 启动
docker run -d --name suno2api \
  --restart unless-stopped \
  --stop-timeout 240 \
  -p 8000:8000 \
  -p 127.0.0.1:9464:9464 \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_AUTH_COOKIE_SECURE='true' \
  -e SUNO2API_DATABASE_SOURCE="$DB" \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

`--stop-timeout 240` 不能省：停止时要等正在提交的 Suno 任务完成（最长 200 秒），被强行中断的任务会重新提交，再扣一次上游积分。之后按 [首次配置](#3-首次配置) 继续。

## 5. 预编译二进制

从 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 下载 `suno2api_<version>_<os>_<arch>`，包内有 `suno2api` 可执行文件和 `configs/config.yaml`。需要自备 PostgreSQL 15+、Redis 7+ 和 S3 兼容存储。

```bash
sudo useradd --system --home /opt/suno2api --shell /usr/sbin/nologin suno2api
sudo mkdir -p /opt/suno2api
sudo tar -xzf suno2api_<version>_linux_amd64.tar.gz -C /opt/suno2api
sudo chown -R suno2api:suno2api /opt/suno2api

# 环境变量文件
sudo tee /etc/suno2api.env >/dev/null <<EOF
SUNO2API_AUTH_SECRET_KEY=$(openssl rand -base64 48 | tr -d '\n')
SUNO2API_DATABASE_SOURCE=postgres://user:pass@127.0.0.1:5432/suno2api?sslmode=disable
SUNO2API_REDIS_ADDR=127.0.0.1:6379
EOF
sudo chmod 600 /etc/suno2api.env

# 创建初始超管
sudo -u suno2api env $(sudo cat /etc/suno2api.env | xargs) \
  /opt/suno2api/suno2api -conf /opt/suno2api/configs create-superuser
```

systemd 单元 `/etc/systemd/system/suno2api.service`：

```ini
[Unit]
Description=Suno2API
After=network-online.target
Wants=network-online.target

[Service]
User=suno2api
WorkingDirectory=/opt/suno2api
EnvironmentFile=/etc/suno2api.env
ExecStart=/opt/suno2api/suno2api -conf /opt/suno2api/configs
Restart=always
RestartSec=3
# 必须大于 SUNO2API_WORKER_SHUTDOWN_TIMEOUT（默认 200s）
TimeoutStopSec=240

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now suno2api
```

## 6. 从源码构建

前置要求：Go 1.26+、Node.js 26+、pnpm 12+。

```bash
make build      # 构建前端并嵌入，输出 bin/server
make build-api  # 只构建 API 服务端，不含 Web UI
make build-mcp  # MCP Server，输出 bin/suno2api-mcp
```

官方构建使用 `CGO_ENABLED=0` 和 `-tags embedwebui,aacfdk,mp3lame`。`aacfdk` 启用纯 Go 的 AAC 解码器（音色克隆用它解析手机录音），`mp3lame` 启用纯 Go 的 LAME MP3 编码器（`POST /v0/audio/{id}/download` 按需 MP3 转码使用），两者均来自 `go-mediatoolkit`；不需要时可按需去掉。运行方式同 [预编译二进制](#5-预编译二进制)。

本地开发环境见 [README](../README_CN.md#本地开发)。

## 7. MCP Server

MCP Server 是独立的无状态服务，把 `/v0/` 网关封装成 MCP 工具。它不保存 API Key，每次调用都把客户端的 `Authorization: Bearer` 原样转给网关。

**随 Compose 启动**：在 `.env` 的 `COMPOSE_PROFILES` 中加入 `mcp`（如 `rustfs,mcp`），执行 `docker compose up -d`，端点为 `http://<服务器地址>:8090/mcp`。

**单独运行**：

```bash
# 直连 suno2api-go（direct，30 个工具）
docker run -d --name suno2api-mcp --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://suno.example.com' \
  -e SUNO2API_MCP_PROFILE='direct' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# 对接装了 plugins/new-api 的 New API（gateway，18 个工具）
docker run -d --name suno2api-mcp --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://new-api.example.com/suno2api' \
  -e SUNO2API_MCP_PROFILE='gateway' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest
```

也可以用 Releases 中的 `suno2api-mcp_*` 二进制，环境变量相同。

| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `SUNO2API_MCP_ADDR` | `:8090` | 监听地址 |
| `SUNO2API_MCP_PATH` | `/mcp` | MCP 端点路径 |
| `SUNO2API_MCP_UPSTREAM_URL` | `http://127.0.0.1:8000` | 上游 `/v0/` 网关地址 |
| `SUNO2API_MCP_PROFILE` | `gateway` | `gateway`（18 个工具）或 `direct`（30 个工具） |
| `SUNO2API_MCP_WAIT_TIMEOUT` / `_POLL_INTERVAL` | `50s` / `3s` | `task-wait` / `audio-wait` 的最长等待和轮询间隔 |
| `SUNO2API_MCP_REQUIRE_AUTH_HEADER` | `false` | 是否对所有请求（含 `initialize`、`tools/list`）强制要求 `Authorization` |
| `SUNO2API_MCP_CORS_ORIGINS` | `*` | 允许的 CORS 来源；`*`、逗号分隔列表或留空关闭 |

客户端接入示例见 [README](../README_CN.md#mcp-server)。

## 8. HTTPS 与反向代理

生产环境应通过 HTTPS 对外提供服务。以 Nginx 为例（Suno2API 与 Nginx 同机）：

```nginx
server {
    listen 443 ssl http2;
    server_name suno.example.com;
    # ssl_certificate / ssl_certificate_key ...

    client_max_body_size 82m;   # POST /v0/files 最大 80 MiB

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_request_buffering off;  # 上传边传边存
        proxy_buffering off;          # 账号测试的 SSE 流
        proxy_read_timeout 300s;
    }
}
```

同时在 `.env` 中设置：

```bash
BIND_HOST=127.0.0.1
SUNO2API_AUTH_COOKIE_SECURE=true
SUNO2API_HTTP_TRUSTED_PROXIES=172.16.0.0/12   # Compose 网桥网段；或填反代的实际 IP
```

**内置 RustFS 也要对外**：客户端直接用预签名链接从 RustFS 下载，因此给它单独配一个域名（如 `s3.example.com` → `127.0.0.1:9000`），并保留 `proxy_set_header Host $host;`（签名包含 Host）。然后设置 `RUSTFS_BIND_HOST=127.0.0.1`，并把「公网访问端点 URL」改成 `https://s3.example.com`。

**MCP**：对 `/mcp` 同样要关闭响应缓冲（`proxy_buffering off;`）。

## 9. 配置参考

[`configs/config.yaml`](../configs/config.yaml) 是完整的配置模板。其中每个 `${NAME:default}` 占位符都可以用环境变量 `SUNO2API_<NAME>` 覆盖。时长要写成秒，例如 `"900s"`；写成 `"15m"` 会在启动时报错。

| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `SUNO2API_AUTH_SECRET_KEY` | *(必填)* | 32 字节以上的随机密钥（`openssl rand -base64 48`），用于加密数据库中的凭证。务必备份；多副本部署时所有副本必须一致 |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | HTTPS 部署设为 `true` |
| `SUNO2API_DATABASE_SOURCE` | 本地开发库 | PostgreSQL 连接串 |
| `SUNO2API_DATABASE_AUTO_MIGRATE` | `true` | 启动时自动迁移。关闭后用 `server migrate` 手动执行 |
| `SUNO2API_REDIS_MODE` | `standalone` | `standalone`、`sentinel` 或 `cluster` |
| `SUNO2API_REDIS_ADDR` / `_ADDRS` | `127.0.0.1:26379` | Redis 地址；Sentinel / Cluster 用 `_ADDRS` 逗号分隔 |
| `SUNO2API_REDIS_PASSWORD` | *(空)* | Redis 密码 |
| `SUNO2API_REDIS_MASTER_NAME` | *(空)* | Sentinel 模式的 master 名称 |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | *(空)* | 可信反代 IP / CIDR，逗号分隔 |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus 指标地址；留空关闭，不要暴露到公网 |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | 内置后台任务队列及并发数 |
| `SUNO2API_WORKER_SHUTDOWN_TIMEOUT` | `200s` | 停止时等待进行中任务的时间，最小 `200s`；容器或 systemd 的停止宽限期要比它更长 |

其余设置（站点地址、SSO、SMTP、验证码求解器、网关参数等）在管理后台「系统设置」中在线修改，无需重启。
