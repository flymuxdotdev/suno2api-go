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

[English](README.md) | 中文 | [日本語](README_JA.md) · [官方文档 (suno2api.com)](https://suno2api.com) · [云端上游指南](docs/cloud-fallback.md) · [`llms.txt`](llms.txt)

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

Suno2API 是一个自托管、支持多副本水平扩展的 Suno API 网关平台。客户端只需使用网关签发的 API Key 调用统一的 `/v0/` 风格异步 REST API，服务端即可集中管理上游 Suno 账号池、自动保活与刷新会话、同步积分余额、账号调度与故障转移、异步抓取媒体至对象存储，并支持跨账号音色克隆重建。

## 核心特性

- **双类型上游账号池（`oauth` + `/v0` API Key）** — 在同一账号池中统一管理自托管 Suno Web OAuth 会话（按需自动刷新 Clerk JWT、5 分钟积分账单缓存、配套 Chrome 扩展 [`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)）与 `/v0` API Key 上游（如 [HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo) 或级联部署的 Suno2API 实例）。
- **账号调度与故障转移** — 支持优先级与均衡调度、单账号独立代理绑定（HTTP/HTTPS/SOCKS5）、三维度账号冷却（故障/限流、积分、独立 WAV 下载配额），以及资源亲和路由（后续操作自动路由回原账号）。
- **统一 `/v0/` 数据面与 `Suno-API` 协议兼容** — 提供统一的 `/v0/` 风格异步 REST API，涵盖音乐生成、翻唱（Cover）、续写（Extension）、完整歌曲、局部重绘（Infill）、混音（Mashup）、加人声（Add Vocals）、加伴奏（Add Instrumental）、分轨（Stems）、MIDI 转录、歌词生成、风格扩写、音频波形与分析、歌词对齐、无损/转码 WAV 下载（兼容外部迁移 clip ID）、音效（Sounds）、语音（Speech）、音频/MIDI 上传及音色克隆（支持录音录入与从生成歌曲提取）；同时内置 [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) 兼容协议（`/suno/submit/{action}`、`/suno/fetch`、`/suno/fetch/{id}`）及全局模型映射。
- **独立 MCP Server** — 内置无状态 **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) 服务（[`cmd/mcp`](cmd/mcp)），提供多达 29 个 Suno 工具（音乐生成、翻唱、续写、分轨、MIDI、歌词、波形与分析、文件上传、音色克隆及阻塞式 `task-wait`），可直接接入 Claude Code、Cursor 等任意 MCP 客户端，详见 [MCP Server](#mcp-server)。
- **异步媒体管线与灵活存储** — 支持内置数据库异步任务队列（免 Redis）及多副本 Asynq + Redis 模式；生成的音频与封面默认写入本地文件系统存储（签名 `/media/*` 分发，与 S3 Key 保持纯净 1:1 映射），也可随时在后台热切换至任意 S3 兼容对象存储（RustFS、MinIO、AWS S3、Cloudflare R2、OSS、COS、UCloud US3、七牛云 Kodo 等）。
- **音色克隆与跨账号自动重建** — 单账号音色录入（`GET /v0/voices/phrase`、`POST /v0/voices`、`POST /v0/voices/from-audio`）无需外部 TTS API 即可开箱使用；如需在原上游账号不可用时自动跨账号重建，可在「系统设置 → 音色克隆」中启用火山引擎（豆包）、SiliconFlow（IndexTTS-2）或自托管 **OpenAI 兼容** `/audio/speech` TTS 服务（需支持 `references[].audio` data URI 扩展，支持 HTTP/HTTPS、本机回环或私网地址，API Key 可选）。
- **客户端 API Key 管理** — 支持签发、分组、轮换、启停客户端 API Key，提供每个 Key 的调用统计、逐请求的用量日志与重试链路追踪。网关不向客户计费，Key 没有配额。
- **零配置单机到多副本平滑演进** — 默认单二进制或单容器零配置开箱即用（内置纯 Go SQLite、DB 会话与异步队列、本地文件系统媒体、自动持久化 `secret.key`）；需要水平扩展时，可按需正交接入 PostgreSQL、Redis（Standalone / Sentinel / Cluster）与 S3 对象存储。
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
| 数据库 | SQLite（纯 Go，零配置默认）或 PostgreSQL 15+（Atlas / Goose 版本化迁移） |
| 缓存与队列 | 内置 DB 会话与任务队列（默认）或 Redis 7+（Standalone / Sentinel / Cluster） |
| 对象存储 | 本地文件系统（签名 `/media/*`，默认）或任意 S3 兼容存储（RustFS、MinIO、AWS S3、R2、OSS、COS、UCloud US3、七牛云 Kodo） |
| MCP 服务 | 无状态 Streamable HTTP（`modelcontextprotocol/go-sdk`），30 个 Suno 工具 |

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
- **New API 任务插件**：提供配套的 New API 任务插件（详见 [`plugins/new-api/`](plugins/new-api/README.zh-CN.md)，同时随 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 发布），完整支持 `/v0/` 协议、OpenAI Responses 协议、按操作维度计费以及 `new_api` 级联上游转发。
- **计费由调用方负责**：`/v0/` 接口不上报积分（没有响应头，也不加额外的积分/额度 JSON 字段）。请按每个任务的结果计费：是什么操作、完成了几条 clip。管理后台的用量日志和看板仍会显示每次生成消耗的上游积分。
- **接口文档**：完整 OpenAPI 文档位于 [`openapi.yaml`](openapi.yaml)，服务运行后可通过 `/swagger` 在线查看（需登录管理后台）。

---

## MCP Server

Suno2API 内置独立的无状态 **Streamable HTTP** MCP 服务（[`cmd/mcp`](cmd/mcp)、[`Dockerfile.mcp`](Dockerfile.mcp)），对接 `/v0/` 网关，让 Claude Code、Cursor、Windsurf 等 AI 助手与 Agent 可直接生成、编辑、轮询并下载 Suno 音乐。

- **密钥透传**：MCP 服务端不保存任何 API Key，每次工具调用都会将客户端携带的 `Authorization: Bearer <api_key>` 请求头（或 URL 查询参数 `?token=<api_key>`）原样透传至上游 `/v0/` 网关。
- 直连和 [New API 中转](plugins/new-api/README.zh-CN.md)均提供 **30 个 MCP 工具**
  - `audio-create`、`audio-covers-create`、`audio-extensions-create`、`audio-full-song`、`audio-infill-create`、`audio-mashups-create`、`audio-vocals-create`、`audio-instrumental-create`、`audio-stems-create`、`audio-midi`、`sounds-create`、`speech-create`、`voice-from-audio`、`lyrics-create`、`styles-upsample`、`task-retrieve`、`task-wait`、`audio-download`、`file-create`、`file-retrieve`、`audio-upload`、`midi-upload`、`voice-retrieve`、`voice-phrase`、`voice-create`。
  - `audio-retrieve`、`audio-wait`、`audio-analysis`、`audio-lyrics-alignment`、`audio-waveform`。
  - 内置 `getting-started` Prompt，引导 Agent 按 `audio-create` → `task-wait` → 后续编辑/下载的流程调用。

### 部署 MCP Server

可以用 Docker Compose（`mcp` profile）、Docker 或预编译二进制运行，命令和环境变量见安装指南的 [MCP Server](docs/INSTALL_CN.md#7-mcp-server) 一节。

### 客户端接入示例

**Codex CLI（URL Query Token）：**

```bash
codex mcp add suno --url "http://127.0.0.1:8090/mcp?token=<your-api-key>"
```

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

---

## 部署指南

### 零配置单机快速上手（单二进制 / 单容器）

无需部署 PostgreSQL、Redis 或 S3，直接运行即可自动在 `./data/` 下持久化 SQLite 数据库、媒体文件与自动生成的 `secret.key`：

**单二进制运行**（从 [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) 下载）：

```bash
./server create-superuser   # 创建初始超级管理员
./server                    # 零参数启动，默认监听 http://localhost:8000
```

**单容器 `docker run` 一键启动：**

```bash
# 1. 创建初始超级管理员
docker run --rm -it \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server create-superuser

# 2. 启动服务（数据库、媒体与 secret.key 自动持久化在 /app/data；
#    --stop-timeout 240 覆盖默认 200s 优雅排空期）
docker run -d --name suno2api \
  --restart unless-stopped \
  --stop-timeout 240 \
  -p 8000:8000 \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

打开 `http://<服务器地址>:8000` 登录即可使用（本地媒体存储默认生效）；后续可按需独立升级为 PostgreSQL、Redis 或云端 S3 对象存储。

### 生产 / 多副本部署（Docker Compose）

用 Docker Compose 快速启动（PostgreSQL + Redis + 可选 RustFS S3）：

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy
bash init.sh          # 生成包含随机密钥和初始超管的 .env
docker compose up -d
```

然后打开 `http://<服务器地址>:8000` 登录，在「系统设置 → 对象存储」中配置对象存储。

所有部署方式（Docker Compose、`docker run`、二进制 + systemd、源码构建）以及 MCP Server、HTTPS 和配置说明见**安装指南**：[English](docs/INSTALL.md) · [简体中文](docs/INSTALL_CN.md) · [日本語](docs/INSTALL_JA.md)。

想让 Claude Code、Codex 等 AI 助手代为安装，把 [给 AI 助手的安装手册](docs/INSTALL_AGENT.md) 交给它即可。

### 本地开发

前置要求：Go 1.26+、Node.js 26+ 与 pnpm 12+、`buf`（`make init` 安装）。Docker 与 Docker Compose 为可选项（仅在 `make dev-up`、集成测试或 PostgreSQL 迁移校验时需要）。

```bash
# 创建初始超级管理员（默认使用 ./data 下的本地 SQLite）
make create-superuser

# 同时启动后端 (:8000) 与前端 Vite 开发服务器 (:5173)
make dev

# 可选：启动 Postgres (:25432)、Redis (:26379)、S3/RustFS (:29000)、Mailpit (:28025)
make dev-up
```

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
│   ├── suno-cookie-exporter/    # 配套 Chrome 扩展，用于导出 Suno 会话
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

<a href="https://www.star-history.com/#flymuxdotdev/suno2api-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
 </picture>
</a>

---

## 贡献者

<a href="https://github.com/flymuxdotdev/suno2api-go/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=flymuxdotdev/suno2api-go" alt="Contributors" />
</a>

---

## 官方托管云与生态

| 项目 | 定位 | 说明 |
|------|------|------|
| **[HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo)** | `官方托管云` | 开箱即用的托管 `/v0` Suno API 服务（`https://api.humdock.com`），免维护 Cookie 与代理，可直接调用或作为 API Key 上游接入 Suno2API（[接入指南](docs/cloud-fallback.md)）。 |
| **[FlyMux](https://flymux.com)** | `官方生态` | 同团队打造的多模型统一 LLM API 网关（`https://api.flymux.com`）。 |
| **[suno2api.com](https://suno2api.com)** | `官方文档站` | 架构文档、`/v0` 接口参考与部署指南。 |

---

## 赞助支持

如果您希望赞助本项目的开源维护（或申请代理/基础设施合作位），欢迎访问 [suno2api.com/sponsor](https://suno2api.com/sponsor)，发送邮件至 [sponsor@suno2api.com](mailto:sponsor@suno2api.com)，或通过 Telegram 联系 [@dollons](https://t.me/dollons)。

---

## 开源协议

本项目基于 [Apache License 2.0](LICENSE) 开源。

第三方依赖与署名声明详见 [NOTICE](NOTICE) 与 [`LICENSES/`](LICENSES/) 目录。特别说明：

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) 采用 **BSD-4-Clause** 协议（[`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)）。
- 当使用 `-tags aacfdk` 构建时（Makefile、Dockerfile 与官方 Release 默认开启），[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) 会链接源自 **Fraunhofer FDK AAC Codec Library for Android** 的纯 Go 实现（[`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)），该协议为非传染性宽松协议且不包含专利授权。
- 当使用 `-tags mp3lame` 构建时（Makefile、Dockerfile 与官方 Release 默认开启），[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) 会链接源自 **LAME** 的纯 Go MP3 编码实现，采用 **LGPL-2.0-or-later** 许可（[`LICENSES/lgpl-2.0.txt`](LICENSES/lgpl-2.0.txt)）。

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**如果这个项目对你有帮助，欢迎点一个 Star 支持一下！**

</div>
