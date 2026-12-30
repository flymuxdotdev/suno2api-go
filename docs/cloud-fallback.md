# Managed `/v0` Cloud Upstream (`v0` API Key Accounts)

Suno2API (`suno2api-go`) supports two upstream account types in the same unified account pool:

- **`oauth`** — Self-hosted Suno web sessions (`__client` cookie) with automated Clerk JWT refresh and per-account proxies.
- **`v0`** — Any `/v0`-compatible API Key upstream (`base_url` + `Authorization: Bearer <api_key>`), routed through the same scheduling, resource affinity, and local media ingestion pipeline.

All **28 `/v0/*` data-plane endpoints** (`audio`, `covers`, `extensions`, `full-song`, `infill`, `mashups`, `vocals`, `instrumental`, `stems`, `midi`, `sounds`, `speech`, `lyrics`, `styles/upsample`, `analysis`, `lyrics-alignment`, `waveform`, `download`, `files`, `audio/uploads`, `midi/uploads`, `voices`, `tasks`) share one consistent contract documented in [`openapi.yaml`](../openapi.yaml) and at [suno2api.com](https://suno2api.com).

## Official Managed Cloud: HUM Music Cloud

**HUM Music Cloud** is the official managed `/v0` cloud service compatible with Suno2API:

- **Base URL**: `https://api.humdock.com`
- **API Key (`hum_...`)**: [https://www.humdock.com/developer?ref=suno2api-repo](https://www.humdock.com/developer?ref=suno2api-repo)
- **Website & Docs**: [https://suno2api.com](https://suno2api.com)

### 1. Call Directly with `curl`

```bash
# Submit an async generation task
curl -X POST https://api.humdock.com/v0/audio \
  -H "Authorization: Bearer hum_your_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "description": "Upbeat synthwave track for late-night coding",
    "instrumental": true
  }'

# Poll task progress and retrieve clips
curl https://api.humdock.com/v0/tasks/<task_id> \
  -H "Authorization: Bearer hum_your_api_key"
```

### 2. Add to Your Self-Hosted Suno2API Account Pool

1. Open the Suno2API Admin Console → **Accounts** → **Add account** → **API Key upstream**.
2. Click **Prefill HUM Music Cloud** (fills `https://api.humdock.com`) or enter any custom `/v0` gateway root URL.
3. Paste your `hum_...` API Key (stored encrypted at rest; never returned in plaintext).
4. Adjust group assignment and **Priority** (default `0`; under a group's **Priority (high-first)** dispatch mode, lower numbers are scheduled first — e.g. set your self-hosted OAuth accounts to `0` and a cloud upstream to a higher number if you want it used as fallback).
