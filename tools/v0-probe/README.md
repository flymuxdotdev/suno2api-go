# `/v0/` Synthetic Probe Suite (`tools/v0-probe`)

Pure-Go black-box HTTP probe CLI for Suno2API's `/v0/` data plane. Works against local, staging, or production instances using only `SUNO2API_BASE_URL` and a client Bearer API key (`SUNO2API_API_KEY`).

## Suites

| Suite | Credit Cost | Coverage |
|---|---|---|
| `free` *(default)* | **0** | Auth (401), blocked personal/list routes (404), validation (400), `POST /v0/lyrics`, `POST /v0/styles/upsample`, file storage (multipart, including a 33 MiB upload, and `file_url` when `SUNO2API_PROBE_FILE_URL` is set; ready files remain in storage unless idle cleanup is enabled) with audio and MIDI uploads, file and upload refusals (400/404/409), async missing-WAV 404, plus read-only checks on `--clip-id` / `--external-clip-id` / `--voice-id` (`GET /v0/audio/{id}`, `analysis`, `lyrics-alignment`, `waveform` & external `waveform` fallback, `mp3` download, `wav` preview) |
| `core` | ~62–72 | `POST /v0/audio` (simple, custom + controls + duration, instrumental + Max Mode, explicit `v6.1` / `chirp-junco` & `v6.1-wild` / `chirp-junco-wild` model verification, custom + `lyrics` + `style` + `midi_upload_id` reusing `midi_upload` from `free` and verifying 2 downloadable clips), async `POST /v0/audio/{id}/download` (`wav`, verifies RIFF/WAVE header & S3 cache hit), external clip WAV fallback, `POST /v0/sounds` (`task: "sound"` / `chirp-sfx`, 2 credits), `POST /v0/speech` (`v6-mini` + `controls`) |
| `derivatives` | ~90–120 | `covers` (`instrumental`, `vocal_gender`, `controls`), `extensions` (`vocal_gender`, `controls`) → `full-song`, `infill` (`max_mode`, `negative_style`, `vocal_gender`, `controls.variety` + sliders) → `full-song` (`is_infill: true`), `mashups` (`instrumental`, `vocal_gender`, `controls`), `vocals` (`overpainting`), `instrumental` (`underpainting`), `stems` (`mode: "two"` + optional `--external-clip-id` cross-account migrate), `midi` (verifies `instruments[].notes[]` + `MThd` MIDI file + optional `--external-clip-id` cross-account migrate) |
| `voice` | ~30 | `POST /v0/voices/from-audio` (extracts clip voice into `/v0/voices` & feeds downstream when `--voice-id` is unset; plus optional `--external-clip-id` cross-account migrate), `GET /v0/voices/{id}`, `POST /v0/audio` (`voice_id`), `covers` (`vox_cover`), `extensions` (`vox_extend`), plus optional 2-step `--voice-enroll` (`GET /v0/voices/phrase` + `POST /v0/voices` with `--voice-sample` & `--voice-verification`) |
| `sunoapi` | ~40 | `Suno-API/Suno-API` & New API SunoAPI plugin compatibility: auth/error envelopes (`401`/`400`/`404`), `POST /suno/submit/{LYRICS,lyrics}`, `POST /suno/submit/MUSIC` (default `mv=chirp-v3-0`, custom + `negative_tags` + `notify_hook`, `make_instrumental=true`, `continue_clip_id` + `continue_at` extend), `POST /suno/fetch` batch & `GET /suno/fetch/{id}` single fetch, numeric timestamps, and downloadable `audio_url` + `image_url` |
| `admin` *(explicit opt-in)* | **0** | Control-plane `/api/admin/suno/groups` (`allowedTiers`) and `/api/admin/suno/accounts` (`tier`) via `--admin-token` (`SUNO2API_ADMIN_TOKEN`, `sk-admin-...`). Excluded from default `free` and `all`; read-only by default, and performs a `defer`-restored PATCH round-trip only when `--admin-group-id` / `--admin-account-id` are explicitly supplied |
| `all` | ~210–250 | Runs `free` → `core` → `free` read-only → `derivatives` → `voice` → `sunoapi` in DAG order, automatically feeding generated clips (and extracted clip voice) downstream (never includes `admin`) |

## Usage

```bash
# List all available probe cases
go run ./tools/v0-probe --list

# 0-credit smoke test against local gateway (reusing an existing clip)
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe --suite=free --clip-id="<clip-id>"

# Full regression against staging/prod with Markdown + JSON reports
SUNO2API_BASE_URL="https://suno.example.com" \
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe \
    --suite=all \
    --voice-id="<ready-voice-id>" \
    --external-clip-id="<migrated-clip-id>" \
    --report-md=./probe-report.md \
    --report-json=./probe-report.json

# Include the file_url download (skipped without a link)
SUNO2API_API_KEY="sk-suno-..." \
SUNO2API_PROBE_FILE_URL="https://cdn.example.com/sample.mp3" \
  go run ./tools/v0-probe --suite=free

# Test 2-step voice enrolment:
# 1) Fetch phrase
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe --only=voice_enroll_flow --voice-enroll --voice-lang=zh
# 2) Submit source + spoken phrase verification audio with the returned phrase_id
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe --only=voice_enroll_flow --voice-enroll \
    --voice-phrase-id="<phrase-id>" \
    --voice-sample=./source.wav \
    --voice-verification=./verify.wav

# Run specific cases only (e.g. v6.1 models & infill + full-song)
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe --only=audio_create_v61,audio_create_v61_wild,infill_and_full_song --clip-id="<clip-id>"

# External/migrated clip fallback probes (waveform + stems + midi + voice_from_audio)
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe \
    --only=audio_waveform_external,stems_external_migrate,midi_external_migrate,voice_from_audio_external_migrate \
    --external-clip-id="<external-clip-id>"

# Explicit opt-in admin control-plane probes (read-only by default; pass IDs for defer-restored write round-trip)
SUNO2API_ADMIN_TOKEN="sk-admin-..." \
  go run ./tools/v0-probe --suite=admin
SUNO2API_ADMIN_TOKEN="sk-admin-..." \
  go run ./tools/v0-probe --suite=admin --admin-group-id="<group-uuid>" --admin-account-id="<account-uuid>"

# Override default generation model (e.g. v6, v6.1, v6.1-wild, v6-mini, v6-wild)
SUNO2API_API_KEY="sk-suno-..." \
  go run ./tools/v0-probe --suite=core --model=v6.1

# Via Makefile
make probe-v0 SUNO2API_API_KEY="sk-suno-..." PROBE_ARGS="--suite=free --clip-id=<clip-id>"
```

## Notes

- `voice_extend` (`POST /v0/audio/{id}/extensions` with `voice_id` / `task: "vox_extend"`) automatically extends the voice-created clip from `voice_create_audio` (when running `--suite=voice` or `--suite=all`). Live probes confirmed that Suno's upstream `vox_extend` silently stalls in `submitted` when given a non-voice clip, whereas extending a `vox` clip completes normally (~15s). When running `--only=voice_extend` standalone, pass a `vox`-generated `--clip-id`.
