---
locale: zh-CN
---
# Suno2API

将 New API 接入 `suno2api-go` 网关的 `/v0/` 协议，支持音乐生成、翻唱、续写、局部重绘、混音、分轨、MIDI 转录、音效、语音及音色流程。

## 渠道设置

新建一个 **Task Plugin（类型 61）** 渠道，绑定 `suno2api` 插件，Base URL 填写你的 `suno2api-go` 地址（例如 `https://suno.example.com`），密钥填写 `suno2api-go` 的客户端 API Key。所有上游请求均使用 `Authorization: Bearer <api_key>` 鉴权。

本插件同时声明了 `new_api` 上游支持，也可绑定到 **New API（类型 60）** 渠道用于级联转发。

## 模型与接口

内置声明模型：`v6`（默认）、`v6-mini`（语音默认）、`v6-wild`、`chirp-v5`、`chirp-v4-5`、`chirp-v4`、`chirp-v3-5`。在 `suno2api-go` 全局模型映射中配置的自定义模型名可通过渠道 `model_mapping` 路由。

| 接口 | 说明 |
| --- | --- |
| `POST /v0/audio` | 生成音乐（Simple `description` 或 Custom `lyrics`/`style`） |
| `POST /v0/audio/{id}/covers` | 翻唱已有歌曲 |
| `POST /v0/audio/{id}/extensions` | 从 `continue_at` 续写歌曲 |
| `POST /v0/audio/{id}/full-song` | 拼接续写或局部重绘完整歌曲 |
| `POST /v0/audio/{id}/infill` | 替换 `start_s` 至 `end_s` 区间音频 |
| `POST /v0/audio/{id}/mashups` | 混音合成两首歌曲 |
| `POST /v0/audio/{id}/vocals` | 为伴奏添加人声 |
| `POST /v0/audio/{id}/instrumental` | 为人声添加伴奏 |
| `POST /v0/audio/{id}/stems` | 分轨（`two`、`twelve` 或 `extract` + `stem_name`） |
| `POST /v0/audio/{id}/midi` | 转录为多轨 MIDI |
| `POST /v0/sounds` | 生成音效 |
| `POST /v0/speech` | 生成语音 |
| `POST /v0/voices/recordings` | 用已存储的文件（`file_id`）提取音色录音 |
| `POST /v0/voices/from-audio` | 从已有歌曲提取音色 |
| `POST /v0/audio/uploads` | 把已存储的文件（`file_id`，可选 `title`）上传为歌曲 |
| `POST /v0/midi/uploads` | 上传已存储的 MIDI 文件（`file_id`），任务结果返回 `midi_upload.midi_upload_id` |
| `GET /v0/tasks/{id}` | 轮询异步任务（`submitted`、`queued`、`streaming`、`complete`、`error`） |
| `POST /v0/lyrics` | 同步生成歌词 |
| `POST /v0/styles/upsample` | 同步润色风格标签 |
| `POST /v0/audio/{id}/download` | 同步三态下载 MP3 / WAV |
| `GET /v0/voices/phrase` | 获取限时音色朗读验证短语（需传 `voice_recording_id` 查询参数） |
| `POST /v0/voices/verifications` | 同步提交音色验证 |
| `GET /v0/voices/verifications/{id}` | 轮询音色验证状态（`pending`、`approved`、`rejected`） |
| `POST /v0/voices` | 同步创建音色 |
| `GET /v0/voices/{id}` | 查询音色及其状态 |
| `POST /v0/files` | 存储文件：`multipart/form-data` 的 `file`（直接返回 `status: "ready"`）、JSON `file_url`（异步下载），或 `{}` 获取 `upload_url` 再 `PUT` 文件内容；响应附带 `task_id` 用于轮询异步文件状态 |
| `GET /v0/files/{task_id}` | 用 `POST /v0/files` 返回的 `task_id` 轮询 `file_url` / `upload_url` 文件状态（也可查 `GET /v0/tasks/{task_id}`），直到 `status` 为 `ready`，随后将响应中的 `id` 作为 `file_id` 传给上传接口 |

所有路由同时在 `/suno2api` 前缀下可用（如 `POST /suno2api/v0/audio`）。同时支持标准 OpenAI Responses 协议（`POST /v1/responses` 的 `stream`、`sync`、`background` 模式）。

## 计费

`suno2api-go` 的 `/v0/` 响应不上报积分，网关侧通过以下三个计费维度定价：

- `clips`：可计费生成条数或操作次数。音乐、音效、语音等双轨生成任务提交时预扣 2，完成后按实际 `status: "complete"` 的 clip 数结算；分轨、MIDI、音色及可计费同步操作上报 1，管理员可按需设为 0（免费）或配置极小单价防滥用；只读轮询辅助接口（`voice_phrase`、`voice_verification_get`、`voice_get`）和文件存储（`file_create`）上报 0；下载接口仅在返回 `status: "ok"` 时结算 1，避免轮询 `processing` 时重复扣费。
- `operation`：操作类型，已细分 `stems_two`、`stems_twelve`、`stems_extract`、`download_mp3`、`download_wav` 等。
- `max_mode`：布尔值，标识是否启用 Suno Max Mode。

## 示例

```bash
curl https://gateway.example.com/v0/audio \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -d '{"model": "v6", "description": "轻快的合成器波纯音乐", "instrumental": true}'
```

轮询 `GET /v0/tasks/{task_id}` 直至 `status` 为 `complete`。返回的 `clips[].id` 为真实 Suno clip ID，可直接透传给翻唱、续写、分轨、下载等接口。

## 限制

- 在 `suno2api-go` 上允许空请求体的 POST 接口（`covers`、`full-song`、`midi`），通过 New API 原生路由调用时需发送空对象 `{}` 并携带 `Content-Type: application/json`。
- 请勿传入 `duration_guidance` 或 `duration_strict`，上游网关会直接返回 400。
- 受限于网关任务插件路由机制，音频实时 `GET` 查询接口（`GET /v0/audio/{id}`、`analysis`、`lyrics-alignment`、`waveform`）和 `DELETE /v0/files/{id}` 未包含在本插件中，需直接访问 `suno2api-go`。
- `suno2api-go` 限制 multipart 方式的 `POST /v0/files` 请求体最大 32 MiB；更大的文件（最大 80 MiB）请用 `file_url` 或 `upload_url`。
