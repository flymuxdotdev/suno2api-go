---
locale: en
translations:
  zh-CN: README.zh-CN.md
---
# Suno2API

Connects New API to a `suno2api-go` gateway using the `/v0/` API for music generation, covers, extensions, infill, mashups, stems, MIDI transcription, sound effects, speech, and voice workflows.

## Channel setup

Create a **Task Plugin** (type 61) channel, bind it to the `suno2api` plugin, set the Base URL to your `suno2api-go` address (for example `https://suno.example.com`), and enter your `suno2api-go` client API key. All upstream requests authenticate with `Authorization: Bearer <api_key>`.

This plugin also declares `new_api` upstream support and can be bound to a **New API** (type 60) channel to cascade through another gateway that has `suno2api` installed.

## Models and endpoints

Declared models: `v6` (default), `v6-mini` (default for speech), `v6-wild`, `chirp-v5`, `chirp-v4-5`, `chirp-v4`, and `chirp-v3-5`. Custom models configured in `suno2api-go` global model mapping can be routed via channel `model_mapping`.

| Endpoint | Behavior |
| --- | --- |
| `POST /v0/audio` | Generate music (Simple `description` or Custom `lyrics`/`style`) |
| `POST /v0/audio/{id}/covers` | Cover an existing clip |
| `POST /v0/audio/{id}/extensions` | Extend a clip from `continue_at` |
| `POST /v0/audio/{id}/full-song` | Join an extension or infill chain |
| `POST /v0/audio/{id}/infill` | Replace a section between `start_s` and `end_s` |
| `POST /v0/audio/{id}/mashups` | Blend two clips |
| `POST /v0/audio/{id}/vocals` | Add vocals over an instrumental |
| `POST /v0/audio/{id}/instrumental` | Add instrumental backing under vocals |
| `POST /v0/audio/{id}/stems` | Split stems (`two`, `twelve`, or `extract` + `stem_name`) |
| `POST /v0/audio/{id}/midi` | Transcribe a clip into multi-track MIDI |
| `POST /v0/sounds` | Generate sound effects |
| `POST /v0/speech` | Generate spoken-word audio |
| `POST /v0/voices/recordings` | Extract a voice recording from a stored file (`file_id`) |
| `POST /v0/voices/from-audio` | Extract a reusable voice from a clip |
| `POST /v0/audio/uploads` | Upload a stored file (`file_id`, optional `title`) as a clip |
| `POST /v0/midi/uploads` | Upload a stored MIDI file (`file_id`); the task returns `midi_upload.midi_upload_id` |
| `GET /v0/tasks/{id}` | Poll an asynchronous task (`submitted`, `queued`, `streaming`, `complete`, `error`) |
| `POST /v0/lyrics` | Synchronous lyrics generation |
| `POST /v0/styles/upsample` | Synchronous style tag refinement |
| `POST /v0/audio/{id}/download` | Synchronous three-state MP3/WAV download |
| `GET /v0/voices/phrase` | Fetch short-lived verification phrase (`voice_recording_id` query param) |
| `POST /v0/voices/verifications` | Synchronous voice verification submission |
| `GET /v0/voices/verifications/{id}` | Poll voice verification status (`pending`, `approved`, `rejected`) |
| `POST /v0/voices` | Synchronous voice creation |
| `GET /v0/voices/{id}` | Look up a voice and its rebuild status |
| `POST /v0/files` | Store a file: `multipart/form-data` `file` (up to 80 MiB, returns `status: "ready"` immediately) or JSON `file_url` (downloaded asynchronously). Also includes `task_id` for polling a `file_url` file |
| `GET /v0/files/{task_id}` | Poll a `file_url` file via its `task_id` (or `GET /v0/tasks/{task_id}`) until `status` is `ready`, then pass `id` as `file_id` |

All routes are also served under the `/suno2api` prefix (for example `POST /suno2api/v0/audio`). Standard OpenAI Responses requests (`POST /v1/responses`) are supported in `stream`, `sync`, and `background` modes.

## Billing

`suno2api-go` does not report credits in `/v0/` responses. Pricing is configured on the gateway using three usage facts:

- `clips`: billable clip or operation count. Generation operations reserve 2 clips and settle on the number of clips that finish with `status: "complete"`. Stems, MIDI, voice extraction, and billable synchronous operations report 1 unit so administrators can price them or set them to zero. Read/poll helpers (`voice_phrase`, `voice_verification_get`, `voice_get`) and file storage (`file_create`) report 0 units. Download operations only settle 1 unit when the response returns `status: "ok"`.
- `operation`: operation category, including separate values for `stems_two`, `stems_twelve`, `stems_extract`, `download_mp3`, and `download_wav`.
- `max_mode`: boolean indicating whether Suno Max Mode was enabled.

## Example

```bash
curl https://gateway.example.com/v0/audio \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -d '{"model": "v6", "description": "upbeat lo-fi synthwave instrumental", "instrumental": true}'
```

Poll `GET /v0/tasks/{task_id}` until `status` is `complete`. Returned `clips[].id` values are real Suno clip IDs and can be passed directly to derivative routes.

## Limits

- Routes that accept an empty body on `suno2api-go` (`covers`, `full-song`, `midi`) must send `{}` with `Content-Type: application/json` through New API native routes.
- Do not send `duration_guidance` or `duration_strict`; `suno2api-go` rejects both with 400.
- Live audio `GET` resource lookups (`GET /v0/audio/{id}`, `analysis`, `lyrics-alignment`, `waveform`) and `DELETE /v0/files/{id}` are not exposed by this task plugin due to gateway routing constraints; call `suno2api-go` directly when those endpoints are required.
- `suno2api-go` takes a multipart `POST /v0/files` file of up to 80 MiB. New API and any proxy in front of it must let a request body that large through (New API's own request size limit included); otherwise send a `file_url`.
