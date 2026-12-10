# Suno2API インストールガイド

[English](INSTALL.md) | [简体中文](INSTALL_CN.md) | 日本語 | [AI エージェント向け手順書](INSTALL_AGENT.md)

このガイドでは、Suno2API のデプロイと初回設定を説明します。

> **AI にインストールさせたい場合**：Claude Code や Codex など、コマンドを実行できる AI アシスタントに次の一文を渡してください。
>
> ```text
> https://github.com/flymuxdotdev/suno2api-go/blob/main/docs/INSTALL_AGENT.md に従って、このサーバーに Suno2API をインストールして
> ```

管理コンソールは英語と中国語に対応しています。本文中の画面名は英語表記です。

## 目次

- [1. デプロイ方法の選択](#1-デプロイ方法の選択)
- [2. Docker Compose（推奨）](#2-docker-compose推奨)
- [3. 初回設定](#3-初回設定)
- [4. 単体 docker run](#4-単体-docker-run)
- [5. ビルド済みバイナリ](#5-ビルド済みバイナリ)
- [6. ソースからのビルド](#6-ソースからのビルド)
- [7. MCP サーバー](#7-mcp-サーバー)
- [8. HTTPS とリバースプロキシ](#8-https-とリバースプロキシ)
- [9. 設定リファレンス](#9-設定リファレンス)

## 1. デプロイ方法の選択

Suno2API には PostgreSQL、Redis、S3 互換オブジェクトストレージ（生成した音声とカバー画像の保存先）が必要です。

| 方法 | 向いているケース | 同梱される依存サービス |
|------|------------------|------------------------|
| [Docker Compose](#2-docker-compose推奨) | 多くの単一ホスト構成、**推奨** | PostgreSQL 18、Redis 8、RustFS（任意）、MCP（任意） |
| [単体 docker run](#4-単体-docker-run) | PostgreSQL / Redis / S3 が既にある | なし |
| [ビルド済みバイナリ](#5-ビルド済みバイナリ) | Docker を使わず systemd で管理する | なし |
| [ソースからのビルド](#6-ソースからのビルド) | 自分で改変・パッケージングする | なし |

イメージ（`linux/amd64`、`linux/arm64`）は GHCR の `ghcr.io/flymuxdotdev/suno2api-go` と `ghcr.io/flymuxdotdev/suno2api-go-mcp` で公開しています。バイナリ（`linux/amd64`、`linux/arm64`、`darwin/arm64`、`windows/amd64`）は [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) にあります。

既定のポート：

| ポート | 用途 | 外部公開 |
|--------|------|----------|
| `8000` | 管理コンソール + `/api/` + `/v0/` ゲートウェイ | する（HTTPS リバースプロキシ経由を推奨） |
| `9000` | 内蔵 RustFS の S3 API | する：クライアントは署名付き URL でここからメディアをダウンロードする |
| `9001` | RustFS コンソール | しない（`127.0.0.1` のみにバインド） |
| `8090` | MCP サーバー（任意） | 必要に応じて |
| `9464` | Prometheus メトリクス | しない |

## 2. Docker Compose（推奨）

前提条件：Docker 20.10+、Docker Compose v2、`openssl`、`git`。

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy

# .env を生成：ランダムな暗号化キー、DB / Redis / RustFS のパスワード、初期スーパー管理者（パーミッション 600）
bash init.sh

docker compose up -d
```

`init.sh` は**初期スーパー管理者のメールアドレスとパスワード**、RustFS のキーを表示します。同じ値は `deploy/.env` にも書かれています。運用中の `.env` を `--force` で作り直さないでください。暗号化キーが変わると、データベース内で暗号化された認証情報を復号できなくなります。

起動を確認します。

```bash
docker compose ps                            # suno2api が healthy、suno2api-init が exited (0)
curl -fsS http://127.0.0.1:8000/api/health   # {"status":"ok"}
```

初回起動時、`suno2api-init` がデータベースのマイグレーションを適用し、`users` テーブルが空のときだけ `.env` の `SUPERUSER_EMAIL` / `SUPERUSER_PASSWORD` でスーパー管理者を作成します。対話的に作成したい場合は、この 2 つを空にして起動し、次を実行します。

```bash
docker compose exec -it suno2api ./server -conf /data/conf create-superuser
```

`.env` でよく変更する項目：

| 変数 | 説明 |
|------|------|
| `SUNO2API_VERSION` | イメージタグ。既定は `latest`。本番では特定のバージョンに固定することを推奨 |
| `COMPOSE_PROFILES` | `rustfs`（内蔵オブジェクトストレージ、既定で有効）、`mcp`（MCP サーバー）。カンマ区切り |
| `BIND_HOST` / `HTTP_PORT` | メインサービスのバインドアドレスとポート。同じホストのリバースプロキシの背後に置く場合は `BIND_HOST=127.0.0.1` |
| `SUNO2API_AUTH_COOKIE_SECURE` | HTTPS で提供する場合は `true`。HTTP のみの場合は `false` のままにしないとログインが維持されない |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | リバースプロキシの IP / CIDR。実際のクライアント IP の判定に使う |

`.env` を編集したら、もう一度 `docker compose up -d` を実行します。

## 3. 初回設定

### 3.1 サインイン

`http://<ホスト>:8000` を開き、初期スーパー管理者でサインインして、プロフィール画面で `init.sh` が生成したパスワードを変更します。

### 3.2 オブジェクトストレージの設定（必須）

オブジェクトストレージがないと、生成した音声とカバー画像を保存できません。**System Settings → Object storage** を開きます。

**内蔵 RustFS を使う場合**（`COMPOSE_PROFILES` に `rustfs` を含む）：

| 項目 | 値 |
|------|----|
| Provider | S3-compatible |
| Endpoint | `http://rustfs:9000`（コンテナ内部のアドレス） |
| Public endpoint URL | `http://<ホスト>:9000`、または RustFS に割り当てた HTTPS ドメイン |
| Bucket | `suno2api`。**Create bucket if missing** を有効にする |
| Access key / Secret key | `.env` の `RUSTFS_ACCESS_KEY` / `RUSTFS_SECRET_KEY` |
| Bucket lookup | Path-style |

Public endpoint はクライアントに返す署名付きダウンロード URL に使われるため、**クライアントから到達できるアドレス**でなければなりません。`rustfs:9000` や `127.0.0.1` は指定できません。

**外部の S3 / Cloudflare R2 / Aliyun OSS / Qiniu などを使う場合**：`COMPOSE_PROFILES` から `rustfs` を外して `docker compose up -d --remove-orphans` を実行し、同じ画面で外部ストレージの設定を入力します。

保存する前に、画面の接続テストで設定を確認できます。

### 3.3 次のステップ

デプロイはここまでで完了です。続いて **Accounts** で Suno アカウントを追加し（[Suno Cookie Exporter](../tools/suno-cookie-exporter/README.md) でエクスポート）、**API Keys** でキーを作成すれば、[README](../README_JA.md#api-概要) のとおり `/v0/` API を呼び出せます。

## 4. 単体 docker run

PostgreSQL 15+、Redis 7+、S3 互換ストレージが既にある環境向けです。

```bash
docker pull ghcr.io/flymuxdotdev/suno2api-go:latest

# 暗号化キー：一度だけ生成して安全に保管する
SECRET_KEY="$(openssl rand -base64 48)"
DB='postgres://user:pass@db:5432/suno2api?sslmode=disable'

# 初期スーパー管理者を作成（先にマイグレーションを適用する）
docker run --rm -it \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_DATABASE_SOURCE="$DB" \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server -conf /data/conf create-superuser

# 起動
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

`--stop-timeout 240` は省略しないでください。停止時には送信中の Suno タスクを最大 200 秒待ちます。途中で打ち切られたタスクは再送信され、上流のクレジットを二重に消費します。続きは [初回設定](#3-初回設定) を参照してください。

## 5. ビルド済みバイナリ

[GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases) から `suno2api_<version>_<os>_<arch>` をダウンロードします。アーカイブには実行ファイル `suno2api` と `configs/config.yaml` が入っています。PostgreSQL 15+、Redis 7+、S3 互換ストレージは別途用意してください。

```bash
sudo useradd --system --home /opt/suno2api --shell /usr/sbin/nologin suno2api
sudo mkdir -p /opt/suno2api
sudo tar -xzf suno2api_<version>_linux_amd64.tar.gz -C /opt/suno2api
sudo chown -R suno2api:suno2api /opt/suno2api

# 環境変数ファイル
sudo tee /etc/suno2api.env >/dev/null <<EOF
SUNO2API_AUTH_SECRET_KEY=$(openssl rand -base64 48 | tr -d '\n')
SUNO2API_DATABASE_SOURCE=postgres://user:pass@127.0.0.1:5432/suno2api?sslmode=disable
SUNO2API_REDIS_ADDR=127.0.0.1:6379
EOF
sudo chmod 600 /etc/suno2api.env

# 初期スーパー管理者を作成
sudo -u suno2api env $(sudo cat /etc/suno2api.env | xargs) \
  /opt/suno2api/suno2api -conf /opt/suno2api/configs create-superuser
```

systemd ユニット `/etc/systemd/system/suno2api.service`：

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
# SUNO2API_WORKER_SHUTDOWN_TIMEOUT（既定 200s）より長くすること
TimeoutStopSec=240

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now suno2api
```

## 6. ソースからのビルド

前提条件：Go 1.26+、Node.js 26+、pnpm 12+。

```bash
make build      # Web UI をビルドして組み込み、bin/server を出力
make build-api  # API サーバーのみ（Web UI なし）
make build-mcp  # MCP サーバー、bin/suno2api-mcp を出力
```

公式ビルドは `CGO_ENABLED=0` と `-tags embedwebui,aacfdk,mp3lame` を使います。`aacfdk` はピュア Go の AAC デコーダー（ボイスクローンがスマートフォンの録音を読み込むために使用）、`mp3lame` はピュア Go の LAME MP3 エンコーダー（`POST /v0/audio/{id}/download` のオンデマンド MP3 変換に使用）を有効にします（いずれも `go-mediatoolkit` 由来）。不要なタグは外してかまいません。実行方法は [ビルド済みバイナリ](#5-ビルド済みバイナリ) と同じです。

ローカル開発環境については [README](../README_JA.md#ローカル開発) を参照してください。

## 7. MCP サーバー

MCP サーバーは独立したステートレスなサービスで、`/v0/` ゲートウェイを MCP ツールとして公開します。API キーは保存せず、呼び出しごとにクライアントの `Authorization: Bearer` ヘッダーをそのままゲートウェイに転送します。

**Compose で起動する場合**：`.env` の `COMPOSE_PROFILES` に `mcp` を加え（例：`rustfs,mcp`）、`docker compose up -d` を実行します。エンドポイントは `http://<ホスト>:8090/mcp` です。

**単体で起動する場合**：

```bash
# suno2api-go に直接接続（direct、30 ツール）
docker run -d --name suno2api-mcp --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://suno.example.com' \
  -e SUNO2API_MCP_PROFILE='direct' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# plugins/new-api を導入した New API 経由（gateway、25 ツール）
docker run -d --name suno2api-mcp --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://new-api.example.com/suno2api' \
  -e SUNO2API_MCP_PROFILE='gateway' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest
```

Releases の `suno2api-mcp_*` バイナリも同じ環境変数で動きます。

| 環境変数 | 既定値 | 説明 |
|----------|--------|------|
| `SUNO2API_MCP_ADDR` | `:8090` | 待ち受けアドレス |
| `SUNO2API_MCP_PATH` | `/mcp` | MCP エンドポイントのパス |
| `SUNO2API_MCP_UPSTREAM_URL` | `http://127.0.0.1:8000` | 上流の `/v0/` ゲートウェイ |
| `SUNO2API_MCP_PROFILE` | `gateway` | `gateway`（25 ツール）または `direct`（30 ツール） |
| `SUNO2API_MCP_WAIT_TIMEOUT` / `_POLL_INTERVAL` | `50s` / `3s` | `task-wait` / `audio-wait` の最大待ち時間とポーリング間隔 |
| `SUNO2API_MCP_REQUIRE_AUTH_HEADER` | `false` | `initialize` と `tools/list` を含むすべてのリクエストで `Authorization` を必須にする |
| `SUNO2API_MCP_CORS_ORIGINS` | `*` | 許可する CORS オリジン。`*`、カンマ区切りのリスト、または空で無効 |

クライアントの接続例は [README](../README_JA.md#mcp-server) にあります。

## 8. HTTPS とリバースプロキシ

本番環境では HTTPS で提供してください。Nginx を Suno2API と同じホストに置く例：

```nginx
server {
    listen 443 ssl http2;
    server_name suno.example.com;
    # ssl_certificate / ssl_certificate_key ...

    client_max_body_size 82m;   # POST /v0/files は最大 80 MiB

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_request_buffering off;  # アップロードをそのままストレージへ流す
        proxy_buffering off;          # アカウントテストの SSE ストリーム
        proxy_read_timeout 300s;
    }
}
```

あわせて `.env` に次を設定します。

```bash
BIND_HOST=127.0.0.1
SUNO2API_AUTH_COOKIE_SECURE=true
SUNO2API_HTTP_TRUSTED_PROXIES=172.16.0.0/12   # Compose のブリッジ範囲、またはプロキシの実際の IP
```

**内蔵 RustFS も外部に公開が必要です**：クライアントは署名付き URL で RustFS から直接ダウンロードします。RustFS に専用のドメイン（例：`s3.example.com` → `127.0.0.1:9000`）を割り当て、署名に Host が含まれるため `proxy_set_header Host $host;` を残してください。そのうえで `RUSTFS_BIND_HOST=127.0.0.1` を設定し、**Public endpoint URL** を `https://s3.example.com` に変更します。

**MCP**：`/mcp` でもレスポンスバッファリングを無効にしてください（`proxy_buffering off;`）。

## 9. 設定リファレンス

[`configs/config.yaml`](../configs/config.yaml) が設定の完全なテンプレートです。その中の `${NAME:default}` プレースホルダーは、すべて環境変数 `SUNO2API_<NAME>` で上書きできます。時間は `"900s"` のように秒で書きます。`"15m"` は起動時にエラーになります。

| 環境変数 | 既定値 | 説明 |
|----------|--------|------|
| `SUNO2API_AUTH_SECRET_KEY` | *(必須)* | データベース内の認証情報を暗号化する 32 バイト以上のランダムキー（`openssl rand -base64 48`）。必ずバックアップし、複数レプリカでは全レプリカで同じ値を使う |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | HTTPS の背後では `true` |
| `SUNO2API_DATABASE_SOURCE` | ローカル開発用 DB | PostgreSQL の接続文字列 |
| `SUNO2API_DATABASE_AUTO_MIGRATE` | `true` | 起動時にマイグレーションを適用。無効にした場合は `server migrate` を手動で実行 |
| `SUNO2API_REDIS_MODE` | `standalone` | `standalone`、`sentinel`、`cluster` |
| `SUNO2API_REDIS_ADDR` / `_ADDRS` | `127.0.0.1:26379` | Redis のアドレス。Sentinel / Cluster はカンマ区切りの `_ADDRS` |
| `SUNO2API_REDIS_PASSWORD` | *(空)* | Redis のパスワード |
| `SUNO2API_REDIS_MASTER_NAME` | *(空)* | Sentinel モードのマスター名 |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | *(空)* | 信頼するリバースプロキシの IP / CIDR。カンマ区切り |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus メトリクスのアドレス。空で無効。外部に公開しないこと |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | 内蔵バックグラウンドタスクキューとその並列数 |
| `SUNO2API_WORKER_SHUTDOWN_TIMEOUT` | `200s` | 停止時に実行中タスクを待つ時間。最小 `200s`。コンテナや systemd の停止猶予はこれより長くすること |

その他の設定（サイト URL、SSO、SMTP、キャプチャソルバー、ゲートウェイ設定など）は、管理コンソールの **System Settings** で再起動せずに変更できます。
