---
changelogVersion: 1
plugin: "suno2api"
version: "1.4.0"
locale: "en"
translations:
  zh-CN: CHANGELOG.zh-CN.md
---
# Changelog

## [1.4.0]

### Added

- Add clip retrieval, analysis, lyrics alignment and waveform lookups. All four report zero billable clips.

## [1.3.1]

### Fixed

- Allow direct `file_url` on `POST /v0/audio/uploads` and `POST /v0/midi/uploads`, and `file_url` / `verification_file_url` on `POST /v0/voices`, matching `suno2api-go` (each pair accepts either `*_id` or `*_url`, not both).

## [1.3.0]

### Changed

- Simplify voice enrolment to a 2-step flow matching `suno2api-go`: `GET /v0/voices/phrase` no longer takes `voice_recording_id`, and `POST /v0/voices` is now an asynchronous task (`action: "voice_create"`) taking `{file_id, verification_file_id, phrase_id, name}` and returning `task_id` (poll `GET /v0/tasks/{id}`).
- Remove the obsolete `/v0/voices/recordings`, `/v0/voices/verifications`, and `/v0/voices/verifications/{id}` routes and usage operation values.

## [1.2.0]

### Changed

- Follow `suno2api-go` dropping `upload_url`: `POST /v0/files` takes a `multipart/form-data` `file` (now up to 80 MiB, stored as it arrives and `ready` in the reply) or a JSON `file_url`. A JSON body without `file_url` is refused before it reaches the gateway, and the `awaiting_upload` file status is gone.

## [1.1.1]

### Changed

- Track `file_url` and `upload_url` `POST /v0/files` creations as native New API async tasks (`task_id` included in the reply) and serve `GET /v0/files/{task_id}` as a `type: "query"` route so standard body-less HTTP `GET` polling works without triggering 415 errors.

## [1.1.0]

### Changed

- Add file storage routes `POST /v0/files` (multipart `file`, JSON `file_url`, or `{}` for an `upload_url`) and `GET /v0/files/{id}` with zero-clip usage reporting (`file_create`, `file_get`).
- Switch `POST /v0/audio/uploads` (`upload`), `POST /v0/midi/uploads` (`midi_upload`), and `POST /v0/voices/recordings` (`voice_recording`) to asynchronous tasks taking a stored `file_id`; remove `/v0/audio/imports` and the legacy upload-session / MIDI complete routes.

## [1.0.0]

### Added

- Support for `suno2api-go` `/v0/` asynchronous music, cover, extension, full-song, infill, mashup, add-vocals, add-instrumental, stems, MIDI, sounds, speech, and voice extraction endpoints with single-task polling on `GET /v0/tasks/{id}`.
- Support for synchronous `/v0/` endpoints (`POST /v0/lyrics`, `POST /v0/styles/upsample`, `POST /v0/audio/{id}/download`, `POST /v0/voices/verifications`, and `POST /v0/voices`) using immediate completion without retained task payloads.
- Artifact listing and credentialless content proxying for generated clip audio, cover images, separated stems, and MIDI files.
- Operation-aware usage reporting with `clips`, `operation` (including `stems_two`, `stems_twelve`, `stems_extract`, `download_mp3`, and `download_wav`), and `max_mode` for flexible pricing and anti-abuse controls.
- OpenAI Responses protocol support (`stream`, `sync`, and `background`) and `new_api` upstream cascading.
- Complete voice enrolment routes (`GET /v0/voices/phrase`, `GET /v0/voices/verifications/{id}`, `GET /v0/voices/{id}`) with zero-clip usage reporting, and OpenAI Responses `instrumental` prompt preservation plus string-typed `metadata` coercion (`"true"`, `"120"`, JSON `controls`).
- Task queries report New API's own `FAILURE` (timeouts, polling errors) as `status: "error"` instead of the last upstream answer it kept, and empty or blank numeric `metadata` values are treated as unset instead of being forwarded or coerced to `0`.
