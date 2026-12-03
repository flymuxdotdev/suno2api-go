---
changelogVersion: 1
plugin: "suno2api"
version: "1.0.0"
locale: "zh-CN"
---
# Changelog

## [1.0.0]

### Added

- 支持 `suno2api-go` `/v0/` 协议全部异步生成接口（音乐、翻唱、续写、拼接完整歌曲、局部重绘、混音、加人声、加伴奏、分轨、转 MIDI、音效、语音、音色提取）及 `GET /v0/tasks/{id}` 单任务轮询。
- 支持同步直返接口（`POST /v0/lyrics`、`POST /v0/styles/upsample`、`POST /v0/audio/{id}/download`、`POST /v0/voices/verifications`、`POST /v0/voices`），采用即时完成且不持久化结果体。
- 支持生成音频、封面图、分轨音频与 MIDI 文件的 Artifacts 列表及免鉴权下载代理。
- 提供基于 `clips`、`operation`（细分 `stems_two`、`stems_twelve`、`stems_extract`、`download_mp3`、`download_wav`）与 `max_mode` 的计费事实，支持灵活定价及防滥用收费。
- 支持 OpenAI Responses 协议（`stream`、`sync`、`background`）与 `new_api` 级联上游。
- 支持 `POST /v0/audio/imports`（操作 `import`）：从公网链接 `url` 导入音频，由网关下载并上传，上传得到的 clip 通过 `GET /v0/tasks/{id}` 返回。
- 补齐完整声纹注册查询路由（`GET /v0/voices/phrase`、`GET /v0/voices/verifications/{id}`、`GET /v0/voices/{id}`，计费 `clips: 0`）；修复 OpenAI Responses 在 `instrumental` 模式下保留 `input` 到 `description`，并将字符串形态的 `metadata`（`"true"`、`"120"`、JSON `controls`）自动转换为网关原生类型。
- 任务查询在 New API 自身判定 `FAILURE`（超时、轮询出错）时返回 `status: "error"`，不再返回其保留的旧上游结果；`metadata` 中空串或纯空白的数值字段视为未设置，不再原样转发或被转成 `0`。
