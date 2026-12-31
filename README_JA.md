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

[English](README.md) | [中文](README_CN.md) | 日本語 · [公式ドキュメント (suno2api.com)](https://suno2api.com) · [クラウド接続ガイド](docs/cloud-fallback.md) · [`llms.txt`](llms.txt)

</div>

## ⚠️ 重要なお知らせ

本プロジェクトをご利用になる前に、以下の内容を必ずよくお読みください：

- **🚨 利用規約のリスク**：本プロジェクトの使用は、Suno をはじめとする上流プロバイダーの利用規約に違反する可能性があります。ご利用前に各プロバイダーのユーザー規約を必ずご確認ください。使用により生じるすべてのリスクはユーザーご自身が負うものとします。
- **⚖️ 法令遵守**：お住まいの国または地域の法令（著作権、音声の肖像権・同意、AI 生成コンテンツに関する規制を含む）を遵守した上で本プロジェクトをご利用ください。いかなる違法な目的での使用も固く禁じます。
- **📖 免責事項**：本プロジェクトは技術的な学習および研究の目的でのみ提供されます。本プロジェクトの使用により生じたアカウントの停止、クレジットの損失、サービスの中断、データの損失、その他一切の直接的または間接的な損害について、作者は一切の責任を負いません。
- **🚫 Suno2API 名義での商業活動**：本プロジェクトは、無関係な第三者に対し、Suno2API の名義で事業を運営したり料金を徴収したりすることを許可していません。下記のエコシステム関連サービスやホスティングサービスは独立した事業者が提供し、各事業者が法令遵守の責任を負います。

## 概要

Suno2API は、セルフホスト可能でマルチレプリカ構成に対応した Suno 向け API ゲートウェイプラットフォームです。クライアントはゲートウェイが発行した API キーを用いて統一された `/v0/` スタイルの非同期 REST API を呼び出すことができ、サーバー側で複数の上流 Suno アカウント、セッション更新、クレジット同期、スマートスケジューリング、フェイルオーバー、S3 互換オブジェクトストレージへの非同期メディア保存、およびアカウント非依存のボイスクローン再構築を一元管理します。

## 主な機能

- **2 種類の上流アカウント（`oauth` + `/v0` API Key）** — セルフホストの Suno Web OAuth セッション（Clerk JWT の自動更新、5 分間のクレジット・請求情報キャッシュ、Chrome 拡張機能 [`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)）と、`/v0` API Key で接続する上流サービス（[HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo) や別の Suno2API インスタンスなど）を同じプールで一元管理できます。
- **スマートスケジューリング＆フェイルオーバー** — 優先度・バランス選択、アカウントごとのプロキシ設定（HTTP/HTTPS/SOCKS5）、3 次元クールダウン（障害/レート制限・クレジット・独立した WAV ダウンロード枠）、後続操作を元アカウントへルーティングするリソースアフィニティに対応。
- **統一 `/v0/` データプレーン＆ `Suno-API` 互換** — 音楽生成、カバー、延長（Extension）、フルソング、インフィル、マッシュアップ、ボーカル追加（Add Vocals）、伴奏追加（Add Instrumental）、ステム分離、MIDI 書き起こし、歌詞生成、スタイル拡張、波形取得・音声解析、歌詞アライメント、ロスレス/変換 WAV ダウンロード（移行済み外部 clip ID 対応）、効果音（Sounds）、音声（Speech）、オーディオ/MIDI アップロード、ボイスクローン（録音・生成クリップからの抽出に対応）を提供する `/v0/` スタイル REST API。さらに [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) 互換レイヤー（`/suno/submit/{action}`、`/suno/fetch`、`/suno/fetch/{id}`）とグローバルモデルマッピングも内蔵。
- **スタンドアロン MCP サーバー** — ステートレスな **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) サーバー（[`cmd/mcp`](cmd/mcp)）を同梱し、最大 29 種の Suno ツール（生成、カバー、延長、ステム、MIDI、歌詞、波形・解析、ファイルアップロード、ボイスクローン、ブロッキング `task-wait`）を Claude Code や Cursor などの MCP クライアントへ公開（詳細は [MCP Server](#mcp-server) を参照）。
- **非同期メディアパイプライン＆柔軟なストレージ** — Redis 不要の組み込み DB ジョブキューからマルチレプリカ向け Asynq + Redis まで対応。生成された音声とカバー画像は既定でローカルファイルシステム（署名付き `/media/*`、S3 キーと 1:1 対応）へ保存され、管理画面からいつでも S3 互換ストレージ（RustFS、MinIO、AWS S3、Cloudflare R2、OSS、COS、UCloud US3、Qiniu Kodo）へ切り替え可能。
- **ボイスクローン＆アカウント非依存の再構築** — 単一アカウントでのボイス登録（`GET /v0/voices/phrase`、`POST /v0/voices`、`POST /v0/voices/from-audio`）は外部 TTS API なしでそのまま利用可能。元アカウント障害時の自動クロスアカウント再構築を有効にする場合は、**システム設定 → ボイスクローン** で Volcengine（Doubao）、SiliconFlow（IndexTTS-2）、または `references[].audio` data URI 拡張に対応したセルフホスト **OpenAI 互換** `/audio/speech` TTS サーバー（HTTP/HTTPS・localhost・プライベート LAN 対応、API キー任意）を設定できます。
- **クライアント API キー管理** — API キーの発行、グループ化、ローテーション、有効/無効化に対応し、キーごとの呼び出し統計、リクエスト単位の使用量ログと試行トレースを提供。ゲートウェイはクライアントに課金せず、キーにクォータはありません。
- **ゼロ設定シングルホストからマルチレプリカまで対応** — 単一バイナリや単一 Docker コンテナでそのまま起動でき（純 Go SQLite、DB 永続セッション・ジョブ、ローカルメディア、自動生成 `secret.key`）、必要に応じて PostgreSQL・Redis（Standalone / Sentinel / Cluster）・S3 互換ストレージを個別に組み合わせてスケール可能。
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
| データベース | SQLite（純 Go・ゼロ設定の既定）または PostgreSQL 15+（Atlas / Goose バージョン管理マイグレーション） |
| キャッシュ・キュー | 組み込み DB セッション・ジョブキュー（既定）または Redis 7+（Standalone / Sentinel / Cluster） |
| オブジェクトストレージ | ローカルファイルシステム（署名付き `/media/*`・既定）または S3 互換ストレージ（RustFS、MinIO、AWS S3、R2、OSS、COS、UCloud US3、Qiniu Kodo） |
| MCP サーバー | ステートレス Streamable HTTP（`modelcontextprotocol/go-sdk`）、30 Suno ツール |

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

- **認証パススルー**：MCP サーバー側に API キーは保存しません。各ツール呼び出しはクライアントが送る `Authorization: Bearer <api_key>` ヘッダー（または URL クエリパラメータ `?token=<api_key>`）を上流の `/v0/` ゲートウェイへそのまま転送します。
- 直接接続と [New API 経由](plugins/new-api/README.md)の両方で **30 個の MCP ツール**を利用できます
  - `audio-create`、`audio-covers-create`、`audio-extensions-create`、`audio-full-song`、`audio-infill-create`、`audio-mashups-create`、`audio-vocals-create`、`audio-instrumental-create`、`audio-stems-create`、`audio-midi`、`sounds-create`、`speech-create`、`voice-from-audio`、`lyrics-create`、`styles-upsample`、`task-retrieve`、`task-wait`、`audio-download`、`file-create`、`file-retrieve`、`audio-upload`、`midi-upload`、`voice-retrieve`、`voice-phrase`、`voice-create`。
  - `audio-retrieve`、`audio-wait`、`audio-analysis`、`audio-lyrics-alignment`、`audio-waveform`。
  - `audio-create` → `task-wait` → 後続編集/ダウンロードの手順を案内する `getting-started` プロンプトも内蔵しています。

### MCP サーバーのデプロイ

Docker Compose（`mcp` プロファイル）、Docker、ビルド済みバイナリで起動できます。コマンドと環境変数はインストールガイドの [MCP サーバー](docs/INSTALL_JA.md#7-mcp-サーバー) を参照してください。

### MCP クライアントからの接続

**Codex CLI（URL クエリトークン）：**

```bash
codex mcp add suno --url "http://127.0.0.1:8090/mcp?token=<your-api-key>"
```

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

---

## デプロイ方法

### ゼロ設定クイックスタート（単一バイナリ / 単一コンテナ）

外部の PostgreSQL・Redis・S3 なしでそのまま起動でき、SQLite データベース、ローカルメディア、自動生成 `secret.key` は `./data/` 配下に自動保存されます：

**単一バイナリ**（[GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) から取得）：

```bash
./server create-superuser   # 初期スーパー管理者を作成
./server                    # 引数なしで起動（既定で http://localhost:8000）
```

**単一 Docker コンテナ（`docker run`）：**

```bash
# 1. 初期スーパー管理者を作成
docker run --rm -it \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server create-superuser

# 2. サーバーを起動（DB・メディア・secret.key を /app/data に永続化、
#    --stop-timeout 240 で 200 秒のグレースフルドレイン期間を確保）
docker run -d --name suno2api \
  --restart unless-stopped \
  --stop-timeout 240 \
  -p 8000:8000 \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

`http://<ホスト>:8000` にサインインしてすぐ利用できます。マルチレプリカ構成が必要になった際は、PostgreSQL・Redis・S3 互換ストレージを個別に移行できます。

### 本番・マルチレプリカ構成（Docker Compose）

Docker Compose でのクイックスタート（PostgreSQL + Redis + 任意の RustFS S3）：

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy
bash init.sh          # ランダムなシークレットと初期管理者を含む .env を生成
docker compose up -d
```

続いて `http://<ホスト>:8000` にサインインし、**System Settings → Object storage** でオブジェクトストレージを設定します。

すべてのデプロイ方法（Docker Compose、`docker run`、バイナリ + systemd、ソースからのビルド）と MCP サーバー、HTTPS、設定については**インストールガイド**を参照してください：[English](docs/INSTALL.md) · [简体中文](docs/INSTALL_CN.md) · [日本語](docs/INSTALL_JA.md)。

Claude Code や Codex などの AI アシスタントにインストールさせる場合は、[AI エージェント向け手順書](docs/INSTALL_AGENT.md) を渡してください。

### ローカル開発

前提条件：Go 1.26+、Node.js 26+ と pnpm 12+、`buf`（`make init` で導入）。Docker と Docker Compose は任意です（`make dev-up`、結合テスト、PostgreSQL マイグレーション検証時のみ必要）。

```bash
# 初期スーパー管理者を作成（デフォルトで ./data 配下の SQLite を使用）
make create-superuser

# バックエンド (:8000) と Vite Web UI (:5173) を同時に起動
make dev

# 任意：Postgres (:25432), Redis (:26379), S3/RustFS (:29000), Mailpit (:28025) を起動
make dev-up
```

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

<a href="https://www.star-history.com/#flymuxdotdev/suno2api-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
 </picture>
</a>

---

## コントリビューター

<a href="https://github.com/flymuxdotdev/suno2api-go/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=flymuxdotdev/suno2api-go" alt="Contributors" />
</a>

---

## 公式クラウドとエコシステム

| プロジェクト | 役割 | 概要 |
|---------|------|-------------|
| **[HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo)** | `公式マネージドクラウド` | Cookie やプロキシの管理が不要な `/v0` Suno API サービス（`https://api.humdock.com`）。直接呼び出すほか、Suno2API の上流として API Key で接続できます（[接続ガイド](docs/cloud-fallback.md)）。 |
| **[FlyMux](https://flymux.com)** | `エコシステム` | 同じ開発チームによる複数の LLM に対応した統合 API ゲートウェイ（`https://api.flymux.com`）。 |
| **[suno2api.com](https://suno2api.com)** | `公式ドキュメント` | アーキテクチャの概要、API リファレンス、デプロイガイド。 |

---

## スポンサー支援

本プロジェクトの継続的なオープンソースメンテナンスを支援いただける場合は、[suno2api.com/sponsor](https://suno2api.com/sponsor) をご覧いただくか、Telegram（[@dollons](https://t.me/dollons)）またはメール（[sponsor@suno2api.com](mailto:sponsor@suno2api.com)）までご連絡ください。

---

## ライセンス

本プロジェクトは [Apache License 2.0](LICENSE) の下で公開されています。

サードパーティコンポーネントおよび帰属表示については [NOTICE](NOTICE) と [`LICENSES/`](LICENSES/) を参照してください。特記事項：

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) は **BSD-4-Clause** ライセンスの下で提供されています（[`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)）。
- `-tags aacfdk` 付きでビルドされた場合（Makefile、Dockerfile、および公式リリースではデフォルト有効）、[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) は **Fraunhofer FDK AAC Codec Library for Android** 由来のピュア Go 実装（[`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)）を含みます。このライセンスはパーミッシブ（非コピーレフト）ですが、特許ライセンスは付与されません。
- `-tags mp3lame` 付きでビルドされた場合（Makefile、Dockerfile、および公式リリースではデフォルト有効）、[`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) は **LAME** 由来のピュア Go MP3 エンコーダー実装（**LGPL-2.0-or-later**、[`LICENSES/lgpl-2.0.txt`](LICENSES/lgpl-2.0.txt)）を含みます。

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**このプロジェクトが役に立ったら、ぜひ Star をお願いします！**

</div>
