---
changelogVersion: 1
plugin: "suno2api"
version: "1.4.0"
locale: "zh-CN"
---
# Changelog

## [1.4.0]

### Added

- 新增音频详情、音频分析、歌词时间轴和波形查询，均上报 0 个计费单位。

## [1.3.1]

### Fixed

- 修复 `POST /v0/audio/uploads`、`POST /v0/midi/uploads` 拒绝直传 `file_url` 以及 `POST /v0/voices` 拒绝直传 `file_url` / `verification_file_url` 的问题，与 `suno2api-go` 一致支持 `*_id` 与 `*_url` 二选一。

## [1.3.0]

### Changed

- 跟随 `suno2api-go` 将音色注册简化为两步流：`GET /v0/voices/phrase` 不再需要 `voice_recording_id`，`POST /v0/voices` 改为异步任务（操作 `voice_create`），接收 `{file_id, verification_file_id, phrase_id, name}` 并返回 `task_id`（通过 `GET /v0/tasks/{id}` 轮询结果）。
- 移除已废弃的 `/v0/voices/recordings`、`/v0/voices/verifications` 和 `/v0/voices/verifications/{id}` 路由及对应计费操作枚举。

## [1.2.0]

### Changed

- 跟随 `suno2api-go` 移除 `upload_url`：`POST /v0/files` 只接收 `multipart/form-data` 的 `file`（上限提高到 80 MiB，边接收边存储，响应中即为 `ready`）或 JSON `file_url`。没有 `file_url` 的 JSON 请求在插件侧直接拒绝，文件状态不再有 `awaiting_upload`。

## [1.1.1]

### Changed

- 将 `file_url` 和 `upload_url` 模式的 `POST /v0/files` 接入 New API 原生异步任务轮询（响应附带 `task_id`），并将 `GET /v0/files/{task_id}` 改为 `type: "query"` 路由，支持标准无请求体的 HTTP `GET` 轮询，彻底避免 415 报错。

## [1.1.0]

### Changed

- 新增文件存储接口 `POST /v0/files`（支持 multipart `file`、JSON `file_url`，或 `{}` 获取 `upload_url`）和 `GET /v0/files/{id}`，计费 `clips: 0`（操作 `file_create`、`file_get`）。
- `POST /v0/audio/uploads`（操作 `upload`）、`POST /v0/midi/uploads`（操作 `midi_upload`）和 `POST /v0/voices/recordings`（操作 `voice_recording`）改为异步任务，统一接收已存储文件的 `file_id`；移除 `/v0/audio/imports` 及旧上传会话 / MIDI complete 路由。

## [1.0.0]

### Added

- 支持 `suno2api-go` `/v0/` 协议全部异步生成接口（音乐、翻唱、续写、拼接完整歌曲、局部重绘、混音、加人声、加伴奏、分轨、转 MIDI、音效、语音、音色提取）及 `GET /v0/tasks/{id}` 单任务轮询。
- 支持同步直返接口（`POST /v0/lyrics`、`POST /v0/styles/upsample`、`POST /v0/audio/{id}/download`、`POST /v0/voices/verifications`、`POST /v0/voices`），采用即时完成且不持久化结果体。
- 支持生成音频、封面图、分轨音频与 MIDI 文件的 Artifacts 列表及免鉴权下载代理。
- 提供基于 `clips`、`operation`（细分 `stems_two`、`stems_twelve`、`stems_extract`、`download_mp3`、`download_wav`）与 `max_mode` 的计费事实，支持灵活定价及防滥用收费。
- 支持 OpenAI Responses 协议（`stream`、`sync`、`background`）与 `new_api` 级联上游。
- 补齐完整声纹注册查询路由（`GET /v0/voices/phrase`、`GET /v0/voices/verifications/{id}`、`GET /v0/voices/{id}`，计费 `clips: 0`）；修复 OpenAI Responses 在 `instrumental` 模式下保留 `input` 到 `description`，并将字符串形态的 `metadata`（`"true"`、`"120"`、JSON `controls`）自动转换为网关原生类型。
- 任务查询在 New API 自身判定 `FAILURE`（超时、轮询出错）时返回 `status: "error"`，不再返回其保留的旧上游结果；`metadata` 中空串或纯空白的数值字段视为未设置，不再原样转发或被转成 `0`。
