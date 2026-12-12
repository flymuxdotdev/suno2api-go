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
| `POST /v0/voices` | 用源音频与验证录音（`file_id` 或 `file_url`、`verification_file_id` 或 `verification_file_url`、`phrase_id`、`name`）异步注册音色 |
| `POST /v0/voices/from-audio` | 从已有歌曲提取音色 |
| `POST /v0/audio/uploads` | 上传音频文件（`file_id` 或 `file_url`，可选 `title`）为歌曲 |
| `POST /v0/midi/uploads` | 上传 MIDI 文件（`file_id` 或 `file_url`），任务结果返回 `midi_upload.midi_upload_id` |
| `GET /v0/tasks/{id}` | 轮询异步任务（`submitted`、`queued`、`streaming`、`complete`、`error`） |
| `POST /v0/lyrics` | 同步生成歌词 |
| `POST /v0/styles/upsample` | 同步润色风格标签 |
| `POST /v0/audio/{id}/download` | 同步三态下载 MP3 / WAV |
| `GET /v0/audio/{id}` | 查询音频详情 |
| `GET /v0/audio/{id}/analysis` | 音频分析 |
| `GET /v0/audio/{id}/lyrics-alignment` | 查询逐词歌词时间轴 |
| `GET /v0/audio/{id}/waveform` | 查询音频波形 |
| `GET /v0/voices/phrase` | 获取限时音色朗读验证短语（可选 `language` 查询参数） |
| `GET /v0/voices/{id}` | 查询音色及其状态 |
| `POST /v0/files` | 存储文件：`multipart/form-data` 的 `file`（最大 80 MiB，直接返回 `status: "ready"`）或 JSON `file_url`（异步下载）；响应附带 `task_id`，用于轮询 `file_url` 文件的状态 |
| `GET /v0/files/{task_id}` | 用 `POST /v0/files` 返回的 `task_id` 轮询 `file_url` 文件状态（也可查 `GET /v0/tasks/{task_id}`），直到 `status` 为 `ready`，随后将响应中的 `id` 作为 `file_id` 传给上传接口 |

所有路由同时在 `/suno2api` 前缀下可用（如 `POST /suno2api/v0/audio`）。同时支持标准 OpenAI Responses 协议（`POST /v1/responses` 的 `stream`、`sync`、`background` 模式）。

## 计费

`suno2api-go` 的 `/v0/` 响应不上报积分，网关侧通过以下三个计费维度定价：

- `clips`：可计费生成条数或操作次数。音乐、音效、语音等双轨生成任务提交时预扣 2，完成后按实际 `status: "complete"` 的 clip 数结算；分轨、MIDI、音色及可计费同步操作上报 1，管理员可按需设为 0（免费）或配置极小单价防滥用；只读轮询辅助接口（`audio_get`、`audio_analysis`、`lyrics_alignment`、`audio_waveform`、`voice_phrase`、`voice_get`）和文件存储（`file_create`）上报 0；下载接口仅在返回 `status: "ok"` 时结算 1，避免轮询 `processing` 时重复扣费。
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
- 插件不提供文件删除功能。
- `suno2api-go` 接收的 multipart `POST /v0/files` 文件最大 80 MiB。New API 及其前面的代理都要放行这么大的请求体（包括 New API 自身的请求大小限制），否则请改用 `file_url`。
