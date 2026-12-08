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

**セルフホスト型マルチアカウント Suno API ゲートウェイプラットフォーム**

[English](README.md) | [中文](README_CN.md) | 日本語

</div>

## ⚠️ 重要なお知らせ

本プロジェクトをご利用になる前に、以下の内容を必ずよくお読みください：

- **🚨 利用規約のリスク**：本プロジェクトの使用は、Suno をはじめとする上流プロバイダーの利用規約に違反する可能性があります。ご利用前に各プロバイダーのユーザー規約を必ずご確認ください。使用により生じるすべてのリスクはユーザーご自身が負うものとします。
- **⚖️ 法令遵守**：お住まいの国または地域の法令（著作権、音声の肖像権・同意、AI 生成コンテンツに関する規制を含む）を遵守した上で本プロジェクトをご利用ください。いかなる違法な目的での使用も固く禁じます。
- **📖 免責事項**：本プロジェクトは技術的な学習および研究の目的でのみ提供されます。本プロジェクトの使用により生じたアカウントの停止、クレジットの損失、サービスの中断、データの損失、その他一切の直接的または間接的な損害について、作者は一切の責任を負いません。
- **🚫 商用利用の非許諾**：本プロジェクトの開発者は、いかなる個人または組織に対しても、本プロジェクトを利用したいかなる形態の商業運営も一切許諾していません。本プロジェクトの名義で、または本プロジェクトに基づいて行われる商業行為はすべて本プロジェクトおよびその開発者とは無関係であり、それにより生じる一切の紛争、損失、法的責任は行為者自身が負うものとします。

<!--
## ❤️ スポンサー

<details open>
<summary>クリックで折りたたむ</summary>

<table>
<tr>
<td width="180" align="center"><a href="http://suno2api.com"><img src="webui/src/assets/brand/suno2api-logo.webp" alt="Suno2API" width="150"></a></td>
<td><a href="http://suno2api.com">Suno2API (suno2api.com)</a> のご支援に感謝します！</td>
</tr>
</table>

</details>
-->

## 概要

Suno2API は、セルフホスト可能でマルチレプリカ構成に対応した Suno 向け API ゲートウェイプラットフォームです。クライアントはゲートウェイが発行した API キーを用いて統一された `/v0/` スタイルの非同期 REST API を呼び出すことができ、サーバー側で複数の上流 Suno アカウント、セッション更新、クレジット同期、スマートスケジューリング、フェイルオーバー、S3 互換オブジェクトストレージへの非同期メディア保存、およびアカウント非依存のボイスクローン再構築を一元管理します。

## 主な機能

- **上流アカウントプール管理** — 複数の Suno アカウント（Web OAuth / Clerk セッション）を一元管理し、オンデマンド JWT 更新、5 分間のクレジット・請求キャッシュ、ヘルスチェックに対応。ワンクリックで Cookie をエクスポートできる Chrome 拡張機能（[`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)）も同梱。
- **スマートスケジューリング＆フェイルオーバー** — 優先度・バランス選択、アカウントごとのプロキシ設定（HTTP/HTTPS/SOCKS5）、3 次元クールダウン（障害/レート制限・クレジット・独立した WAV ダウンロード枠）、後続操作を元アカウントへルーティングするリソースアフィニティに対応。
- **統一 `/v0/` データプレーン＆ `Suno-API` 互換** — 音楽生成、カバー、延長（Extension）、フルソング、インフィル、マッシュアップ、ボーカル追加（Add Vocals）、伴奏追加（Add Instrumental）、ステム分離、MIDI 書き起こし、歌詞生成、スタイル拡張、波形取得・音声解析、歌詞アライメント、ロスレス/変換 WAV ダウンロード（移行済み外部 clip ID 対応）、効果音（Sounds）、音声（Speech）、オーディオ/MIDI アップロード、ボイスクローン（録音・生成クリップからの抽出に対応）を提供する `/v0/` スタイル REST API。さらに [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) 互換レイヤー（`/suno/submit/{action}`、`/suno/fetch`、`/suno/fetch/{id}`）とグローバルモデルマッピングも内蔵。
- **スタンドアロン MCP サーバー** — ステートレスな **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) サーバー（[`cmd/mcp`](cmd/mcp)）を同梱し、最大 29 種の Suno ツール（生成、カバー、延長、ステム、MIDI、歌詞、波形・解析、ファイルアップロード、ボイスクローン、ブロッキング `task-wait`）を Claude Code や Cursor などの MCP クライアントへ公開（詳細は [MCP Server](#mcp-server) を参照）。
- **非同期メディアパイプライン＆オブジェクトストレージ** — Asynq ワーカーによるノンブロッキング生成。生成された音声とカバー画像は S3 互換ストレージ（RustFS、MinIO、AWS S3、Cloudflare R2、OSS、COS 等）に自動保存され、署名付き URL で配信。
- **アカウント非依存ボイスクローン** — ゲートウェイ独自の `voice_id`（録音認証または `/v0/voices/from-audio` による生成クリップからの抽出）を管理し、元アカウントが利用できなくなった際も別の健全なアカウントへ自動でボイスを再構築。再構築時は **システム設定 → ボイスクローン** で設定したクローンプロバイダー（Volcengine（Doubao）または SiliconFlow（IndexTTS-2。リクエスト内でクローンし、プロバイダー側に音色を保存せず、サンプルの文字起こしも不要です。現在 zh/en に対応しています。他の言語で登録された音色は、再構築時に英語のフレーズで処理されます（音色は言語に依存しません）。既定は国際サイト `api.siliconflow.com` で、中国国内アカウントは設定でエンドポイントを変更できます））が Suno の検証フレーズを読み上げます。再構築 1 回あたりフレーズ 1 文の料金のみがかかります。
- **クライアント API キー管理** — API キーの発行、グループ化、ローテーション、有効/無効化に対応し、キーごとの呼び出し統計、リクエスト単位の使用量ログと試行トレースを提供。ゲートウェイはクライアントに課金せず、キーにクォータはありません。
- **マルチレプリカ高可用性** — PostgreSQL と Redis（Standalone / Sentinel / Cluster）をバックエンドとするステートレス構成、分散リフレッシュロック、定期ジョブの重複排除を実装。
- **管理コンソール＆ IAM** — React 19 製の管理画面をバイナリに組み込み済み。RBAC 権限管理、OpenID Connect (OIDC) SSO、Prometheus メトリクス（`/metrics`）、認証付き Swagger UI（`/swagger`）を搭載。

## スクリーンショット

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/dashboard.png" alt="Dashboard" />
      <br />
      <sub><b>ダッシュボード</b> — タスク推移、成功率、クレジット消費、主要キー統計</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/accounts.png" alt="Account Pool" />
      <br />
      <sub><b>アカウントプール</b> — 稼働状況、クレジット残高、プロキシ、クールダウン管理</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/api-keys.png" alt="API Keys" />
      <br />
      <sub><b>API キー</b> — クライアントキーの発行、グループ化、呼び出し統計</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/usage-logs.png" alt="Usage Logs" />
      <br />
      <sub><b>使用量ログ</b> — リクエスト単位のトレースとフェイルオーバー経路</sub>
    </td>
  </tr>
</table>

## 技術スタック

| コンポーネント | 技術 |
|----------------|------|
| バックエンド | Go 1.26, Kratos v3, Ent, Asynq |
| フロントエンド | React 19, Vite, TanStack Router / Query, shadcn/ui, Tailwind CSS v4 |
| データベース | PostgreSQL 15+（Atlas / Goose バージョン管理マイグレーション） |
| キャッシュ・キュー | Redis 7+（Standalone / Sentinel / Cluster） |
| オブジェクトストレージ | S3 互換ストレージ（RustFS、MinIO、AWS S3、R2、OSS、COS） |
| MCP サーバー | ステートレス Streamable HTTP（`modelcontextprotocol/go-sdk`）、18 / 29 Suno ツール |

---

## API 概要

クライアントは `Authorization: Bearer <api_key>` ヘッダーで `/v0/` データプレーンにアクセスします：

```bash
# 音楽生成リクエストを送信
curl -X POST http://localhost:8000/v0/audio \
  -H "Authorization: Bearer <your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "description": "Upbeat synthwave track for late-night coding",
    "instrumental": true
  }'

# タスクの状態をポーリングし、クリップと署名付きメディア URL を取得
curl http://localhost:8000/v0/tasks/<task_id> \
  -H "Authorization: Bearer <your-api-key>"
```

- **API 仕様と範囲**：パスおよびフィールド設計は Suno `/v0/` スタイルを参考にしていますが、公式 `/v0/` の 100% ドロップイン互換**ではありません**。正確な仕様は [`openapi.yaml`](openapi.yaml) を参照してください。長時間処理はすべて統一的に `task_id` を返して `GET /v0/tasks/{id}` でポーリングする設計となっており、`infill`、`vocals`、`instrumental`、`lyrics`、`styles/upsample`、`waveform`、`voices/from-audio` などの拡張エンドポイントを備える一方、単一アカウント依存の個人ライブラリ・ソーシャル系（`/v0/me`、`/v0/library`、いいね、プレイリスト、ワークスペース、`GET /v0/voices` 一覧）および `/v0/visuals/*` は意図的に非公開としています。
- **ファイルはゲートウェイ経由でアップロード**：`POST /v0/files` は `multipart/form-data` の `file`（最大 80 MiB、受信しながらオブジェクトストレージへ書き込み、レスポンス時点で `ready`）か、ゲートウェイがダウンロードする JSON `file_url` を受け付けます。クライアントがオブジェクトストレージへ直接接続することはありません。ゲートウェイ前段のリバースプロキシはこのリクエストを通す必要があります（nginx の例：`client_max_body_size 82m;`、ファイルをそのまま流す `proxy_request_buffering off;`、`proxy_read_timeout 300s;`）。
- **`Suno-API/Suno-API` 互換エンドポイント**：同じ `Authorization: Bearer <api_key>` 認証で `POST /suno/submit/{action}`（`MUSIC` 生成・延長および `LYRICS` 歌詞生成）、`POST /suno/fetch`（バッチ取得）、`GET /suno/fetch/{id}` を提供しており、既存の [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) クライアントや中継基盤（New API など）をそのまま接続できます。旧モデル名（例：`chirp-v3-0`）は管理画面の「システム設定 → ゲートウェイ設定 → グローバルモデルマッピング」で一括書き換え可能です。
- **New API タスクプラグイン**：公式の New API タスクプラグイン（[`plugins/new-api/`](plugins/new-api/README.md)、[GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) でも配布）を同梱しており、`/v0/` API 全機能、OpenAI Responses プロトコル、操作別の課金連携、`new_api` カスケード転送に対応しています。
- **課金は呼び出し側で**：`/v0/` API はクレジットを通知しません（ヘッダーも追加のクレジット/使用量 JSON フィールドもなし）。各タスクの結果（操作の種類と完了したクリップ数）に基づいて課金してください。管理画面の使用量ログとダッシュボードには、各生成で消費された上流クレジットが引き続き表示されます。
- **API ドキュメント**：完全な OpenAPI 仕様は [`openapi.yaml`](openapi.yaml) に生成されており、起動後は `/swagger` から参照できます（要ログイン）。

---

## MCP Server

Suno2API には `/v0/` ゲートウェイ前段で動作するスタンドアロン・ステートレスな **Streamable HTTP** MCP サーバー（[`cmd/mcp`](cmd/mcp)、[`Dockerfile.mcp`](Dockerfile.mcp)）が含まれており、Claude Code、Cursor、Windsurf などの AI エージェントから Suno の音楽生成・編集・待機・ダウンロードを直接実行できます。

- **認証パススルー**：MCP サーバー側に API キーは保存しません。各ツール呼び出しはクライアントが送る `Authorization: Bearer <api_key>` ヘッダーを上流の `/v0/` ゲートウェイへそのまま転送します。
- **ツールプロファイル**：
  - `gateway` *（デフォルト、18 ツール）* — `suno2api-go` 直接接続および New API 中継（[`plugins/new-api/`](plugins/new-api/README.md)）の双方で共通利用可能：`audio-create`、`audio-covers-create`、`audio-extensions-create`、`audio-full-song`、`audio-infill-create`、`audio-mashups-create`、`audio-vocals-create`、`audio-instrumental-create`、`audio-stems-create`、`audio-midi`、`sounds-create`、`speech-create`、`voice-from-audio`、`lyrics-create`、`styles-upsample`、`task-retrieve`、`task-wait`、`audio-download`。
  - `direct` *（30 ツール）* — `suno2api-go` 直結専用の 12 ツールを追加：`audio-retrieve`、`audio-wait`、`audio-analysis`、`audio-lyrics-alignment`、`audio-waveform`、`file-create`、`file-retrieve`、`audio-upload`、`midi-upload`、`voice-retrieve`、`voice-phrase`、`voice-create`。
  - `audio-create` → `task-wait` → 後続編集/ダウンロードの手順を案内する `getting-started` プロンプトも内蔵しています。

### MCP サーバーのデプロイ

各リリースでマルチアーキテクチャイメージ（`linux/amd64`、`linux/arm64`）が GHCR（`ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`）に公開され、[GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) にはビルド済みバイナリ（`suno2api-mcp_<version>_<os>_<arch>`）も添付されます。

**方法 1：Docker（推奨）：**

```bash
docker pull ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# direct モード（suno2api-go へ直接接続、30 ツール）
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://suno.example.com' \
  -e SUNO2API_MCP_PROFILE='direct' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# gateway モード（plugins/new-api 導入済み New API 中継へ接続、18 ツール）
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://new-api.example.com/suno2api' \
  -e SUNO2API_MCP_PROFILE='gateway' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest
```

**方法 2：ビルド済みバイナリ：**

```bash
tar -xzf suno2api-mcp_<version>_linux_amd64.tar.gz

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./suno2api-mcp
```

**方法 3：ソースからビルド：**

```bash
# ローカルビルド（イメージを自作する場合は `docker build -f Dockerfile.mcp -t suno2api-mcp .`）
make build-mcp

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./bin/suno2api-mcp
```

MCP エンドポイントは `http://127.0.0.1:8090/mcp` で待ち受け、`GET /health` でヘルスチェックを提供します（CLI：`./suno2api-mcp healthcheck`）。Nginx や Caddy などのリバースプロキシ経由で公開する場合は、Streamable HTTP が途切れないよう `/mcp` のレスポンスバッファリングを無効にしてください。

### MCP クライアントからの接続

**Claude Code：**

```bash
claude mcp add --transport http suno http://127.0.0.1:8090/mcp \
  --header "Authorization: Bearer <your-api-key>"
```

**Cursor / 汎用 Streamable HTTP MCP クライアント設定：**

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

### MCP 環境変数

すべての設定は環境変数または CLI フラグで指定可能です（一覧は `./bin/suno2api-mcp -h` を参照）：

| 環境変数 | デフォルト | 説明 |
|----------|------------|------|
| `SUNO2API_MCP_ADDR` | `:8090` | HTTP 待受アドレス |
| `SUNO2API_MCP_PATH` | `/mcp` | Streamable HTTP MCP エンドポイントパス |
| `SUNO2API_MCP_UPSTREAM_URL` | `http://127.0.0.1:8000` | 上流 `/v0/` ベース URL（`suno2api-go` または New API 中継） |
| `SUNO2API_MCP_PROFILE` | `gateway` | ツールプロファイル：`gateway`（18 ツール）または `direct`（30 ツール） |
| `SUNO2API_MCP_WAIT_TIMEOUT` / `_POLL_INTERVAL` | `50s` / `3s` | `task-wait` / `audio-wait` の最大待機時間とポーリング間隔 |
| `SUNO2API_MCP_REQUIRE_AUTH_HEADER` | `false` | `initialize` や `tools/list` を含むすべての MCP HTTP リクエストで `Authorization: Bearer` を必須にする |
| `SUNO2API_MCP_CORS_ORIGINS` | `*` | 許可する CORS オリジン（`*`、カンマ区切り、空で無効化） |

---

## デプロイ方法

### 方法 1：Docker Compose / Docker（推奨）

各リリースでマルチアーキテクチャイメージ（`linux/amd64`、`linux/arm64`）が GHCR（`ghcr.io/flymuxdotdev/suno2api-go:latest` および `ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`）に公開されます。組み込み Web UI とデフォルトの [`configs/config.yaml`](configs/config.yaml) が含まれています。

#### オプション A：Docker Compose 一括起動（`deploy/`）

[`deploy/`](deploy/README.md) ディレクトリに本番向けの自己完結型 Compose スタック（PostgreSQL 18、Redis 8、オプションの内蔵 RustFS S3 ストレージ、オプションの MCP サーバー、空 DB 時の初期管理者自動作成）を用意しています：

```bash
cd deploy
bash init.sh          # ランダムなシークレットで .env を生成（chmod 600）
docker compose up -d  # スタックを起動し、空 DB の場合は初期管理者を自動作成
```

外部 S3 / R2 / OSS 利用、`mcp` プロファイル有効化、リバースプロキシ設定、およびアップグレード手順（`docker compose pull && docker compose up -d`）は [`deploy/README.md`](deploy/README.md) を参照してください。

#### オプション B：単体 `docker run`

#### 前提条件

- Docker 20.10+
- PostgreSQL 15+
- Redis 7+
- S3 互換オブジェクトストレージ（MinIO、RustFS、AWS S3、Cloudflare R2 等）

#### クイックスタート

```bash
# 1. イメージを取得（またはローカルで `docker build -t suno2api .` を実行）
docker pull ghcr.io/flymuxdotdev/suno2api-go:latest

# 2. 暗号化キーを生成（複数レプリカ間で同一の値を使用してください）
SECRET_KEY="$(openssl rand -base64 48)"

# 3. 初期スーパー管理者を作成（マイグレーションも自動適用されます）
docker run --rm -it \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server -conf /data/conf create-superuser

# 4. Suno2API を起動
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

> **補足**：公開 URL、セッション/トークン有効期限、Swagger UI スイッチ、OIDC SSO、メール（SMTP）、Captcha ソルバー、オブジェクトストレージ（S3）、ボイスクローン、および Suno ゲートウェイのチューニング設定は、管理コンソールへサインイン後に「システム設定」から再起動なしでオンライン構成できます。`SUNO2API_DATABASE_AUTO_MIGRATE=false` に設定した場合は、`./server -conf /data/conf migrate` を個別に実行してください。

---

### 方法 2：ビルド済みバイナリ

[GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) から対象プラットフォームのサーバー / MCP アーカイブ（`suno2api_*` / `suno2api-mcp_*`：`linux/amd64`、`linux/arm64`、`darwin/arm64`、`windows/amd64`）、Chrome Cookie エクスポート拡張機能（`.crx` / `.zip`）、および New API タスクプラグイン（`.js` / `.zip`）をダウンロードできます。

```bash
tar -xzf suno2api_<version>_linux_amd64.tar.gz

export SUNO2API_AUTH_SECRET_KEY="$(openssl rand -base64 48)"
export SUNO2API_DATABASE_SOURCE='postgres://user:pass@127.0.0.1:5432/suno2api?sslmode=disable'
export SUNO2API_REDIS_ADDR='127.0.0.1:6379'

# 初期スーパー管理者を作成
./suno2api -conf ./configs create-superuser

# サーバーを起動
./suno2api -conf ./configs
```

---

### 方法 3：ソースからのビルド＆ローカル開発

#### 前提条件

- Go 1.26+
- Node.js 26+ & pnpm 12+（[`webui/package.json`](webui/package.json) 参照）
- Docker & Docker Compose（ローカルの Postgres、Redis、RustFS S3、Mailpit 用）
- `buf`（Protobuf コード生成用、`make init` で導入）

#### ローカル開発

```bash
# ローカル依存サービスを起動：Postgres (:25432), Redis (:26379), S3/RustFS (:29000), Mailpit (:28025)
make dev-up

# 初期スーパー管理者を作成
make create-superuser

# バックエンド (:8000) と Vite Web UI (:5173) を同時に起動
make dev
```

#### ソースからの本番ビルド

```bash
# Web UI をビルドし、静的ピュア Go バイナリ (bin/server) に組み込む
make build

# Web UI を組み込まずに API のみビルドする場合
make build-api
```

> **ビルドタグについて**：公式リリースおよび `make build` は `CGO_ENABLED=0` と `-tags embedwebui,aacfdk` を使用します。`aacfdk` タグはボイスクローンでスマートフォンの録音データ（AAC）をデコードするためのピュア Go デコーダー（`go-mediatoolkit` 経由）を有効にします。AAC デコードが不要な場合や FDK-AAC 由来コードを除外したい場合は、`aacfdk` タグを外してビルドしてください。

---

## 設定

[`configs/config.yaml`](configs/config.yaml) に全設定項目が定義されています。すべての `${NAME:default}` プレースホルダーは環境変数 `SUNO2API_<NAME>` で上書き可能です：

| 環境変数 | デフォルト | 説明 |
|----------|------------|------|
| `SUNO2API_AUTH_SECRET_KEY` | *(必須)* | 32 バイト以上のランダム鍵（`openssl rand -base64 48`）。DB 内の機密情報を暗号化（全レプリカで共通） |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | HTTPS 環境では `true` に設定 |
| `SUNO2API_DATABASE_SOURCE` | ローカル compose Postgres | PostgreSQL 接続文字列（`postgres://user:pass@host:5432/db?sslmode=...`） |
| `SUNO2API_DATABASE_AUTO_MIGRATE` | `true` | 起動時に未適用マイグレーションを自動実行（アドバイザリロック付き） |
| `SUNO2API_REDIS_MODE` | `standalone` | `standalone`、`sentinel`、または `cluster` |
| `SUNO2API_REDIS_ADDR` / `_ADDRS` | `127.0.0.1:26379` | Redis アドレス（Sentinel/Cluster はカンマ区切り） |
| `SUNO2API_REDIS_PASSWORD` | *(空)* | Redis パスワード / ACL 認証情報 |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | *(空)* | 信頼するリバースプロキシの IP/CIDR（カンマ区切り） |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus メトリクス待受アドレス（空で無効化、パブリック非公開推奨） |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | 組み込み Asynq ワーカーの有効化と並列数 |
| `SUNO2API_WORKER_SHUTDOWN_TIMEOUT` | `200s` | 停止するインスタンスが実行中のタスクの完了を待つ時間（最低 `200s`。中断された Suno への送信は別のインスタンスで再送信され、再度課金されます）。コンテナの停止猶予はさらに長く：`docker run --stop-timeout 240`、Compose `stop_grace_period: 4m`、Kubernetes `terminationGracePeriodSeconds: 240` |

### ヘルスチェックとオブザーバビリティ

- **ヘルスチェック**：`GET /api/health`（認証不要）は正常時に `200 {"status":"ok"}`、Postgres または Redis が応答しない場合に `503 {"status":"degraded"}` を返します。
- **メトリクス**：`server.metrics` が `:9464/metrics` にて Go ランタイム指標およびオペレーション別のリクエスト数・レイテンシを公開します。
- **Redis モード**：`standalone`、`sentinel`、`cluster` すべてに対応しています（`make test-redis-modes` で検証可能）。

---

## プロジェクト構成

```text
suno2api-go/
├── api/                         # Protobuf 定義（iam/v1, suno/v1, suno/v0, suno/sunoapi）と生成スタブ
├── cmd/
│   ├── server/                  # サーバーエントリポイント、CLI（migrate, create-superuser, healthcheck）
│   ├── mcp/                     # /v0/ 前段のスタンドアロン Streamable HTTP MCP サーバー
│   └── migration/               # Atlas スキーマ差分・マイグレーション検証ツール
├── configs/                     # デフォルト config.yaml（${ENV:default} プレースホルダー）
├── docs/screenshots/            # 管理コンソールのスクリーンショット
├── internal/
│   ├── biz/                     # ドメインモデル、ユースケース、リポジトリ・ドライバー IF
│   ├── conf/                    # 設定用 Protobuf
│   ├── data/                    # Ent/Postgres、Redis、S3、SMTP、Suno 上流・音声ドライバー実装
│   ├── mcp/                     # MCP ツール・プロンプトと /v0/ ゲートウェイクライアント
│   ├── pkg/                     # 共通ヘルパー（セキュアトークン、クライアント IP）
│   ├── server/                  # Kratos HTTP サーバー、コーデック、Asynq ワーカー、メトリクス
│   └── service/                 # コントロールプレーン (/api/)・データプレーン (/v0/) アダプター
├── plugins/
│   └── new-api/                 # /v0/ ゲートウェイ向け New API タスクプラグイン
├── tools/
│   ├── suno-cookie-exporter/    # Suno セッションエクスポート用 Chrome 拡張機能
│   └── v0-probe/                # ブラックボックス /v0/ 合成プローブ CLI スイート
├── webui/                       # React 19 + Vite + shadcn/ui 管理コンソール
├── docker-compose.yml           # ローカル開発用 Postgres、Redis（単体/Sentinel/Cluster）、S3、Mailpit
├── Dockerfile                   # サーバーイメージ（Web UI 埋め込み）
├── Dockerfile.mcp               # MCP サーバーイメージ
├── openapi.yaml                 # Protobuf から生成した OpenAPI 仕様
├── LICENSES/                    # サードパーティライセンス全文
├── LICENSE                      # Apache License 2.0
└── NOTICE                       # サードパーティ帰属・著作権表示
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

## スポンサー支援

本プロジェクトの継続的なオープンソースメンテナンスを支援いただける場合は、Telegram（[@dollons](https://t.me/dollons)）またはメール（[jelixnian@gmail.com](mailto:jelixnian@gmail.com)）までご連絡ください。

---

## ライセンス

本プロジェクトは [Apache License 2.0](LICENSE) の下で公開されています。

サードパーティコンポーネントおよび帰属表示については [NOTICE](NOTICE) と [`LICENSES/`](LICENSES/) を参照してください。特記事項：

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) は **BSD-4-Clause** ライセンスの下で提供されています（[`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)）。
- `-tags aacfdk` 付きでビルドされた場合（Makefile、Dockerfile、および公式リリースではデフォルト有効）、[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) は **Fraunhofer FDK AAC Codec Library for Android** 由来のピュア Go 実装（[`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)）を含みます。このライセンスはパーミッシブ（非コピーレフト）ですが、特許ライセンスは付与されません。

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**このプロジェクトが役に立ったら、ぜひ Star をお願いします！**

</div>
