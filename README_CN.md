<div align="center">

<img src="webui/src/assets/brand/suno2api-mark.png" alt="Suno2API Logo" width="128" />

# Suno2API

<p>
  <a href="https://golang.org/"><img src="https://img.shields.io/badge/Go-1.26-00ADD8.svg" alt="Go" height="20" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB.svg" alt="React" height="20" /></a>
  <a href="https://www.postgresql.org/"><img src="https://img.shields.io/badge/PostgreSQL-15+-336791.svg" alt="PostgreSQL" height="20" /></a>
  <a href="https://redis.io/"><img src="https://img.shields.io/badge/Redis-7+-DC382D.svg" alt="Redis" height="20" /></a>
  <a href="https://www.docker.com/"><img src="https://img.shields.io/badge/Docker-Ready-2496ED.svg" alt="Docker" height="20" /></a>
  <a href="#mcp-server"><img src="https://img.shields.io/badge/MCP-Streamable%20HTTP-7C3AED.svg" alt="MCP Server" height="20" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue.svg" alt="License" height="20" /></a>
</p>

**自托管多账号 Suno API 网关平台**

[English](README.md) | 中文 | [日本語](README_JA.md)

</div>

## ⚠️ 重要提醒

使用本项目前，请务必仔细阅读以下内容：

- **🚨 服务条款风险**：使用本项目可能违反 Suno 等上游服务商的服务条款。请在使用前仔细阅读相关服务商的用户协议，由此产生的一切风险由用户自行承担。
- **⚖️ 合规使用**：请在符合您所在国家或地区法律法规的前提下使用本项目（包括版权、声音肖像权与授权、AI 生成内容合规等要求），严禁将其用于任何违法违规用途。
- **📖 免责声明**：本项目仅供技术学习与研究使用，作者不对因使用本项目导致的账户封禁、积分损失、服务中断、数据丢失或其他任何直接或间接损失承担责任。
- **🚫 无商业授权**：本项目从未授权任何个人或组织基于本项目开展任何形式的商业化运营。任何以本项目名义或基于本项目从事的商业行为均与本项目及其开发者无关，由此产生的一切纠纷、损失和法律责任由行为主体自行承担。

<!--
## ❤️ 赞助商

<details open>
<summary>点击折叠</summary>

<table>
<tr>
<td width="180" align="center"><a href="http://suno2api.com"><img src="webui/src/assets/brand/suno2api-logo.webp" alt="Suno2API" width="150"></a></td>
<td>感谢 <a href="http://suno2api.com">Suno2API (suno2api.com)</a> 赞助本项目！</td>
</tr>
</table>

</details>
-->

## 项目简介

Suno2API 是一个自托管、支持多副本水平扩展的 Suno API 网关平台。客户端只需使用网关签发的 API Key 调用统一的 `/v0/` 风格异步 REST API，服务端即可集中管理上游 Suno 账号池、自动保活与刷新会话、同步积分余额、智能调度与故障转移、异步抓取媒体至 S3 对象存储，并支持跨账号音色克隆重建。

## 核心特性

- **上游账号池管理** — 集中管理多个 Suno 账号（Web OAuth / Clerk 会话），支持按需自动刷新 JWT、5 分钟按需积分与账单缓存、健康度监控，并附带配套 Chrome 扩展（[`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)）一键导出账号 Cookie。
- **智能调度与故障转移** — 支持优先级与均衡调度、单账号独立代理绑定（HTTP/HTTPS/SOCKS5）、三维度账号冷却（故障/限流、积分、独立 WAV 下载配额），以及资源亲和路由（后续操作自动路由回原账号）。
- **统一 `/v0/` 数据面与 `Suno-API` 协议兼容** — 提供统一的 `/v0/` 风格异步 REST API，涵盖音乐生成、翻唱（Cover）、续写（Extension）、完整歌曲、局部重绘（Infill）、混音（Mashup）、加人声（Add Vocals）、加伴奏（Add Instrumental）、分轨（Stems）、MIDI 转录、歌词生成、风格扩写、音频波形与分析、歌词对齐、无损/转码 WAV 下载（兼容外部迁移 clip ID）、音效（Sounds）、语音（Speech）、音频/MIDI 上传及音色克隆（支持录音录入与从生成歌曲提取）；同时内置 [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) 兼容协议（`/suno/submit/{action}`、`/suno/fetch`、`/suno/fetch/{id}`）及全局模型映射。
- **独立 MCP Server** — 内置无状态 **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) 服务（[`cmd/mcp`](cmd/mcp)），提供多达 29 个 Suno 工具（音乐生成、翻唱、续写、分轨、MIDI、歌词、波形与分析、文件上传、音色克隆及阻塞式 `task-wait`），可直接接入 Claude Code、Cursor 等任意 MCP 客户端，详见 [MCP Server](#mcp-server)。
- **异步媒体管线与对象存储** — 基于 Asynq 后台队列实现非阻塞生成；生成的音频与封面自动转存至任意 S3 兼容对象存储（RustFS、MinIO、AWS S3、Cloudflare R2、OSS、COS 等），通过预签名 URL 分发。
- **跨账号音色克隆** — 网关独立维护 `voice_id`（支持录音验证创建或通过 `/v0/voices/from-audio` 从生成歌曲提取），当原上游账号不可用时，可自动将音色重建至其他健康账号，无需客户端重新录制。重建时由「系统设置 → 音色克隆」配置的克隆服务商读出 Suno 验证短语，可选火山引擎（豆包）或 SiliconFlow（IndexTTS-2，请求内克隆、不在服务商侧保留音色、不需要样本的文字转写；目前克隆中/英两种语言，其他语种登记的音色在重建时改用英文短语（音色与语言无关）；默认使用国际站 `api.siliconflow.com`，国内站账号可在设置中改端点）；每次重建只按一条短语计费。
- **客户端 API Key 管理** — 支持签发、分组、轮换、启停客户端 API Key，提供每个 Key 的调用统计、逐请求的用量日志与重试链路追踪。网关不向客户计费，Key 没有配额。
- **多副本高可用架构** — 无状态 API 节点搭配 PostgreSQL 与 Redis（支持 Standalone、Sentinel、Cluster 三种模式），内置分布式刷新锁与定时任务去重。
- **管理控制台与权限体系** — 内置 React 19 管理后台，支持基于角色的权限控制（RBAC）、OpenID Connect (OIDC) 单点登录、Prometheus 指标监控（`/metrics`）与鉴权 Swagger 文档（`/swagger`）。

## 界面预览

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/zh/dashboard.png" alt="仪表盘" />
      <br />
      <sub><b>仪表盘</b> — 任务趋势、成功率、上游积分消耗与密钥排行</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/zh/accounts.png" alt="账号管理" />
      <br />
      <sub><b>账号池管理</b> — 多账号健康度、积分余额、代理绑定与冷却状态</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/zh/api-keys.png" alt="API 密钥" />
      <br />
      <sub><b>API 密钥</b> — 客户端密钥签发、分组管理与调用统计</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/zh/usage-logs.png" alt="使用日志" />
      <br />
      <sub><b>使用日志</b> — 逐请求用量记录与多账号换号重试链路追踪</sub>
    </td>
  </tr>
</table>

## 技术栈

| 组件 | 技术选型 |
|------|----------|
| 后端 | Go 1.26, Kratos v3, Ent, Asynq |
| 前端 | React 19, Vite, TanStack Router / Query, shadcn/ui, Tailwind CSS v4 |
| 数据库 | PostgreSQL 15+（Atlas / Goose 版本化迁移） |
| 缓存与队列 | Redis 7+（Standalone / Sentinel / Cluster） |
| 对象存储 | 任意 S3 兼容存储（RustFS、MinIO、AWS S3、R2、OSS、COS） |
| MCP 服务 | 无状态 Streamable HTTP（`modelcontextprotocol/go-sdk`），18 / 29 个 Suno 工具 |

---

## API 概览

客户端通过 `Authorization: Bearer <api_key>` 调用 `/v0/` 数据面接口：

```bash
# 提交音乐生成任务
curl -X POST http://localhost:8000/v0/audio \
  -H "Authorization: Bearer <your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "description": "Upbeat synthwave track for late-night coding",
    "instrumental": true
  }'

# 轮询任务状态并获取各条 clip 与预签名媒体链接
curl http://localhost:8000/v0/tasks/<task_id> \
  -H "Authorization: Bearer <your-api-key>"
```

- **协议定位与范围**：路径与字段设计参考 Suno `/v0/` 风格，但**并非**官方 `/v0/` 的 100% drop-in 兼容，请以 [`openapi.yaml`](openapi.yaml) 为权威契约。所有耗时操作统一返回 `task_id` 并通过 `GET /v0/tasks/{id}` 轮询；网关额外提供 `infill`、`vocals`、`instrumental`、`lyrics`、`styles/upsample`、`waveform`、`voices/from-audio` 等扩展能力；刻意不暴露与单账号绑定的个人库/社交接口（`/v0/me`、`/v0/library`、点赞、歌单、工作区、`GET /v0/voices` 列表）及 `/v0/visuals/*`。
- **文件经网关上传**：`POST /v0/files` 接收 `multipart/form-data` 的 `file`（最大 80 MiB，边接收边写入对象存储，响应时即为 `ready`）或由网关下载的 JSON `file_url`，客户端不直连对象存储。网关前的反向代理要放行这样的请求，以 nginx 为例：`client_max_body_size 82m;`、`proxy_request_buffering off;`（让文件边传边存）和 `proxy_read_timeout 300s;`。
- **`Suno-API/Suno-API` 协议兼容**：同时提供 `POST /suno/submit/{action}`（支持 `MUSIC` 生成/续写与 `LYRICS` 歌词生成）、`POST /suno/fetch`（批量查询）和 `GET /suno/fetch/{id}`（单条查询），沿用相同的 `Authorization: Bearer <api_key>` 鉴权，可直接接入现有 [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) 客户端及中转平台（如 New API）。旧模型名（例如 `chirp-v3-0`）可在管理后台「系统设置 → 网关设置 → 全局模型映射」中统一改写。
- **New API 任务插件**：官方提供开箱即用的 New API 任务插件（详见 [`plugins/new-api/`](plugins/new-api/README.zh-CN.md)，同时随 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 发布），完整支持 `/v0/` 协议、OpenAI Responses 协议、按操作维度计费以及 `new_api` 级联上游转发。
- **计费由调用方负责**：`/v0/` 接口不上报积分（没有响应头，也不加额外的积分/额度 JSON 字段）。请按每个任务的结果计费：是什么操作、完成了几条 clip。管理后台的用量日志和看板仍会显示每次生成消耗的上游积分。
- **接口文档**：完整 OpenAPI 文档位于 [`openapi.yaml`](openapi.yaml)，服务运行后可通过 `/swagger` 在线查看（需登录管理后台）。

---

## MCP Server

Suno2API 内置独立的无状态 **Streamable HTTP** MCP 服务（[`cmd/mcp`](cmd/mcp)、[`Dockerfile.mcp`](Dockerfile.mcp)），对接 `/v0/` 网关，让 Claude Code、Cursor、Windsurf 等 AI 助手与 Agent 可直接生成、编辑、轮询并下载 Suno 音乐。

- **密钥透传**：MCP 服务端不保存任何 API Key，每次工具调用都会将客户端携带的 `Authorization: Bearer <api_key>` 原样透传至上游 `/v0/` 网关。
- **工具集档位（Profile）**：
  - `gateway` *（默认，18 个工具）* — 同时兼容直连 `suno2api-go` 与 New API 中转（[`plugins/new-api/`](plugins/new-api/README.zh-CN.md)）：`audio-create`、`audio-covers-create`、`audio-extensions-create`、`audio-full-song`、`audio-infill-create`、`audio-mashups-create`、`audio-vocals-create`、`audio-instrumental-create`、`audio-stems-create`、`audio-midi`、`sounds-create`、`speech-create`、`voice-from-audio`、`lyrics-create`、`styles-upsample`、`task-retrieve`、`task-wait`、`audio-download`。
  - `direct` *（30 个工具）* — 额外开启 12 个直连 `suno2api-go` 专属工具：`audio-retrieve`、`audio-wait`、`audio-analysis`、`audio-lyrics-alignment`、`audio-waveform`、`file-create`、`file-retrieve`、`audio-upload`、`midi-upload`、`voice-retrieve`、`voice-phrase`、`voice-create`。
  - 内置 `getting-started` Prompt，引导 Agent 按 `audio-create` → `task-wait` → 后续编辑/下载的流程调用。

### 部署 MCP Server

每次发布均会自动构建并推送多架构镜像（`linux/amd64`、`linux/arm64`）至 GHCR（`ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`），同时在 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 提供四端预编译二进制包（`suno2api-mcp_<version>_<os>_<arch>`）。

**方式一：Docker 部署（推荐）：**

```bash
docker pull ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# 直连模式（对接 suno2api-go，30 个工具）
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://suno.example.com' \
  -e SUNO2API_MCP_PROFILE='direct' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# 或中转模式（对接已安装 plugins/new-api 的 New API 网关，18 个工具）
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://new-api.example.com/suno2api' \
  -e SUNO2API_MCP_PROFILE='gateway' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest
```

**方式二：预编译二进制部署：**

```bash
tar -xzf suno2api-mcp_<version>_linux_amd64.tar.gz

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./suno2api-mcp
```

**方式三：源码编译启动：**

```bash
# 本地编译二进制（或执行 `docker build -f Dockerfile.mcp -t suno2api-mcp .` 本地构建镜像）
make build-mcp

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./bin/suno2api-mcp
```

服务默认监听 `http://127.0.0.1:8090/mcp`，并提供 `GET /health` 健康检查接口（命令行探活：`./suno2api-mcp healthcheck`）。若通过 Nginx / Caddy 等反向代理对外暴露，建议对 `/mcp` 路径关闭响应缓冲（如 `proxy_buffering off;`）以保证 Streamable HTTP 正常流式返回。

### 客户端接入示例

**Claude Code：**

```bash
claude mcp add --transport http suno http://127.0.0.1:8090/mcp \
  --header "Authorization: Bearer <your-api-key>"
```

**Cursor / 通用 Streamable HTTP MCP 客户端配置：**

```json
{
  "mcpServers": {
    "suno": {
      "url": "http://127.0.0.1:8090/mcp",
      "headers": {
        "Authorization": "Bearer <your-api-key>"
      }
    }
  }
}
```

### MCP 常用环境变量

所有配置项同时支持环境变量与命令行参数（运行 `./bin/suno2api-mcp -h` 查看全部参数）：

| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `SUNO2API_MCP_ADDR` | `:8090` | HTTP 监听地址 |
| `SUNO2API_MCP_PATH` | `/mcp` | Streamable HTTP MCP 端点路径 |
| `SUNO2API_MCP_UPSTREAM_URL` | `http://127.0.0.1:8000` | 上游 `/v0/` 网关地址（`suno2api-go` 或 New API 中转） |
| `SUNO2API_MCP_PROFILE` | `gateway` | 工具集档位：`gateway`（18 个工具）或 `direct`（30 个工具） |
| `SUNO2API_MCP_WAIT_TIMEOUT` / `_POLL_INTERVAL` | `50s` / `3s` | `task-wait` / `audio-wait` 最大等待时间与轮询间隔 |
| `SUNO2API_MCP_REQUIRE_AUTH_HEADER` | `false` | 是否对包括 `initialize` 和 `tools/list` 在内的所有 HTTP 请求强制校验 `Authorization: Bearer` |
| `SUNO2API_MCP_CORS_ORIGINS` | `*` | 允许的 CORS 来源（`*`、逗号分隔列表，或留空关闭） |

---

## 部署指南

### 方式一：Docker Compose / Docker 部署（推荐）

每次发布均会自动构建并推送多架构镜像（`linux/amd64`、`linux/arm64`）至 GHCR（`ghcr.io/flymuxdotdev/suno2api-go:latest` 与 `ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`），镜像内已打包前端 Web UI 与默认 [`configs/config.yaml`](configs/config.yaml)。

#### 方案 A：Docker Compose 开箱一键启动（`deploy/`）

[`deploy/`](deploy/README.md) 目录提供面向生产部署的完整 Compose 编排（内置 PostgreSQL 18、Redis 8、可选 RustFS S3 对象存储、可选 MCP 服务及空库自动建超管）：

```bash
cd deploy
bash init.sh          # 生成包含随机密钥的 .env（chmod 600）
docker compose up -d  # 启动全套服务，空库时自动初始化超管
```

外置对象存储（S3 / R2 / OSS / 七牛云）、开启 `mcp` profile、反代配置及无损升级（`docker compose pull && docker compose up -d`）详见 [`deploy/README.md`](deploy/README.md)。

#### 方案 B：单容器 `docker run`

#### 前置要求

- Docker 20.10+
- PostgreSQL 15+
- Redis 7+
- 任意 S3 兼容对象存储（MinIO、RustFS、AWS S3、Cloudflare R2 等）

#### 快速启动

```bash
# 1. 拉取镜像（或本地执行 `docker build -t suno2api .` 构建）
docker pull ghcr.io/flymuxdotdev/suno2api-go:latest

# 2. 生成加密密钥（多副本部署时所有实例必须保持一致）
SECRET_KEY="$(openssl rand -base64 48)"

# 3. 创建初始超级管理员（会自动执行数据库迁移）
docker run --rm -it \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server -conf /data/conf create-superuser

# 4. 启动 Suno2API
docker run -d --name suno2api \
  --stop-timeout 240 \
  -p 8000:8000 \
  -p 127.0.0.1:9464:9464 \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_AUTH_COOKIE_SECURE='true' \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

> **提示**：站点公网地址、会话/令牌有效期、Swagger 文档开关、OIDC 单点登录、邮件（SMTP）、验证码求解器、对象存储（S3）、音色克隆以及网关设置参数均可在登录管理后台后通过「系统设置」在线配置并多副本实时生效（无需重启）。如果设置了 `SUNO2API_DATABASE_AUTO_MIGRATE=false`，可单独运行 `./server -conf /data/conf migrate` 执行迁移。

---

### 方式二：预编译二进制包

前往 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 下载对应平台的主服务或 MCP 预编译包（`suno2api_*` / `suno2api-mcp_*`，支持 `linux/amd64`、`linux/arm64`、`darwin/arm64`、`windows/amd64`）、配套 Chrome Cookie 导出扩展（`.crx` / `.zip`）以及 New API 任务插件（`.js` / `.zip`）。

```bash
tar -xzf suno2api_<version>_linux_amd64.tar.gz

export SUNO2API_AUTH_SECRET_KEY="$(openssl rand -base64 48)"
export SUNO2API_DATABASE_SOURCE='postgres://user:pass@127.0.0.1:5432/suno2api?sslmode=disable'
export SUNO2API_REDIS_ADDR='127.0.0.1:6379'

# 创建初始超级管理员
./suno2api -conf ./configs create-superuser

# 启动服务
./suno2api -conf ./configs
```

---

### 方式三：源码编译与本地开发

#### 前置要求

- Go 1.26+
- Node.js 26+ & pnpm 12+（详见 [`webui/package.json`](webui/package.json)）
- Docker 与 Docker Compose（用于启动本地 Postgres、Redis、RustFS S3、Mailpit）
- `buf`（Protobuf 代码生成，运行 `make init` 安装）

#### 本地开发

```bash
# 启动本地依赖服务：Postgres (:25432)、Redis (:26379)、S3/RustFS (:29000)、Mailpit (:28025)
make dev-up

# 创建初始超级管理员
make create-superuser

# 同时启动后端 (:8000) 与前端 Vite 开发服务器 (:5173)
make dev
```

#### 从源码构建生产二进制

```bash
# 构建前端并打包为内嵌 Web UI 的纯 Go 静态二进制（bin/server）
make build

# 或仅构建 API 服务端（不含内嵌 Web UI）
make build-api
```

> **构建标签说明**：官方发布与 `make build` 默认使用 `CGO_ENABLED=0` 与 `-tags embedwebui,aacfdk` 构建。其中 `aacfdk` 标签启用纯 Go AAC 解码器（来自 `go-mediatoolkit`），用于音色克隆功能解析手机录音。如不需要 AAC 解码或希望二进制中不包含 FDK-AAC 衍生代码，编译时可移除 `aacfdk` 标签。

---

## 配置说明

[`configs/config.yaml`](configs/config.yaml) 为完整配置模板，其中所有 `${NAME:default}` 占位符均可通过环境变量 `SUNO2API_<NAME>` 覆盖：

| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `SUNO2API_AUTH_SECRET_KEY` | *(必填)* | 32 字节以上随机密钥（`openssl rand -base64 48`），用于加密数据库中的敏感凭证（多副本须保持一致） |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | HTTPS 部署时请设为 `true` |
| `SUNO2API_DATABASE_SOURCE` | 本地 compose Postgres | PostgreSQL 连接串（`postgres://user:pass@host:5432/db?sslmode=...`） |
| `SUNO2API_DATABASE_AUTO_MIGRATE` | `true` | 启动时自动执行数据库迁移（内置分布式咨询锁） |
| `SUNO2API_REDIS_MODE` | `standalone` | Redis 模式：`standalone`、`sentinel` 或 `cluster` |
| `SUNO2API_REDIS_ADDR` / `_ADDRS` | `127.0.0.1:26379` | Redis 地址（Sentinel/Cluster 模式使用逗号分隔多地址） |
| `SUNO2API_REDIS_PASSWORD` | *(空)* | Redis 密码 / ACL 凭证 |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | *(空)* | 信任的反向代理 IP/CIDR（逗号分隔），用于识别真实客户端 IP |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus 指标监听地址（留空关闭；请勿暴露到公网） |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | 是否启用内置 Asynq 后台任务队列及并发数 |
| `SUNO2API_WORKER_SHUTDOWN_TIMEOUT` | `200s` | 实例停止时等待进行中任务完成的时间（至少 `200s`：被中断的 Suno 提交会在别的实例上重新提交并再次扣费）。容器的停止宽限期要更长：`docker run --stop-timeout 240`、Compose `stop_grace_period: 4m`、Kubernetes `terminationGracePeriodSeconds: 240` |

### 健康检查与可观测性

- **健康检查**：`GET /api/health`（免鉴权），正常返回 `200 {"status":"ok"}`，Postgres 或 Redis 不可达时返回 `503 {"status":"degraded"}`。
- **指标监控**：`server.metrics` 在 `:9464/metrics` 暴露 Go 运行时指标及接口级请求计数与耗时直方图。
- **Redis 多模式**：原生兼容 `standalone`、`sentinel` 与 `cluster` 模式（可通过 `make test-redis-modes` 验证）。

---

## 项目结构

```text
suno2api-go/
├── api/                         # Protobuf 接口定义（iam/v1, suno/v1, suno/v0, suno/sunoapi）与生成代码
├── cmd/
│   ├── server/                  # 服务端入口及 CLI 子命令（migrate, create-superuser, healthcheck）
│   ├── mcp/                     # 独立的 Streamable HTTP MCP 服务入口（对接 /v0/）
│   └── migration/               # Atlas 数据库迁移生成与漂移检查工具
├── configs/                     # 默认 config.yaml（支持 ${ENV:default} 环境变量覆盖）
├── docs/screenshots/            # 管理后台截图
├── internal/
│   ├── biz/                     # 领域模型、核心用例、仓储与上游驱动接口
│   ├── conf/                    # 配置结构 Protobuf 定义
│   ├── data/                    # Ent/Postgres、Redis、S3、SMTP、Suno 上游与音频解码实现
│   ├── mcp/                     # MCP 工具、提示词与 /v0/ 网关客户端
│   ├── pkg/                     # 通用工具（安全令牌、客户端 IP）
│   ├── server/                  # Kratos HTTP 服务、双平面编解码器、Asynq Worker 与监控指标
│   └── service/                 # 控制面（/api/）与数据面（/v0/）传输适配层
├── plugins/
│   └── new-api/                 # New API 任务插件（对接 /v0/ 网关）
├── tools/
│   ├── suno-cookie-exporter/    # 配套 Chrome 扩展，用于一键导出 Suno 会话
│   └── v0-probe/                # 黑盒 /v0/ 合成拨测工具套件
├── webui/                       # React 19 + Vite + shadcn/ui 管理控制台
├── docker-compose.yml           # 本地开发依赖：Postgres、Redis（单机/哨兵/集群）、S3 与 Mailpit
├── Dockerfile                   # 服务端镜像（内嵌 Web UI）
├── Dockerfile.mcp               # MCP 服务镜像
├── openapi.yaml                 # 由 Protobuf 生成的 OpenAPI 文档
├── LICENSES/                    # 第三方开源许可文本
├── LICENSE                      # Apache License 2.0
└── NOTICE                       # 第三方署名与版权声明
```

## Star History

<a href="https://star-history.dera.page/#flymuxdotdev/suno2api-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
   <img alt="Star History Chart" src="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
 </picture>
</a>

---

## 赞助支持

如果您希望赞助本项目的开源维护，欢迎通过 Telegram 联系 [@dollons](https://t.me/dollons)，或发送邮件至 [jelixnian@gmail.com](mailto:jelixnian@gmail.com)。

---

## 开源协议

本项目基于 [Apache License 2.0](LICENSE) 开源。

第三方依赖与署名声明详见 [NOTICE](NOTICE) 与 [`LICENSES/`](LICENSES/) 目录。特别说明：

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) 采用 **BSD-4-Clause** 协议（[`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)）。
- 当使用 `-tags aacfdk` 构建时（Makefile、Dockerfile 与官方 Release 默认开启），[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) 会链接源自 **Fraunhofer FDK AAC Codec Library for Android** 的纯 Go 实现（[`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)），该协议为非传染性宽松协议且不包含专利授权。

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**如果这个项目对你有帮助，欢迎点一个 Star 支持一下！**

</div>
