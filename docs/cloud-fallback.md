# Managed `/v0` Cloud Upstream (`v0` API Key Accounts)

Suno2API (`suno2api-go`) supports two upstream account types in the same unified account pool:

- **`oauth`** — Self-hosted Suno web sessions (`__client` cookie) with automated Clerk JWT refresh and per-account proxies.
- **`v0`** — An API Key account for any `/v0`-compatible upstream (`base_url` + `Authorization: Bearer <api_key>`), routed through the same scheduling, resource affinity, and local media ingestion pipeline.

All **28 `/v0/*` data-plane endpoints** (`audio`, `covers`, `extensions`, `full-song`, `infill`, `mashups`, `vocals`, `instrumental`, `stems`, `midi`, `sounds`, `speech`, `lyrics`, `styles/upsample`, `analysis`, `lyrics-alignment`, `waveform`, `download`, `files`, `audio/uploads`, `midi/uploads`, `voices`, `tasks`) share one consistent contract documented in [`openapi.yaml`](../openapi.yaml) and at [suno2api.com](https://suno2api.com).

## Official Managed Cloud: HUM Music Cloud

**HUM Music Cloud** is the official managed `/v0` cloud service compatible with Suno2API:

- **Base URL**: `https://api.humdock.com`
- **API Key (`hum_...`)**: [https://www.humdock.com/developer?ref=suno2api-repo](https://www.humdock.com/developer?ref=suno2api-repo)
- **Website & Docs**: [https://suno2api.com](https://suno2api.com)

### Call Directly with `curl`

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

## Add an API Key account to your self-hosted account pool

1. In the admin console, open **Accounts** → **Add account** → **API Key Account** (Suno2API compatible).
2. Enter the **Base URL** of any instance or gateway that supports the Suno2API `/v0` protocol, for example `https://your-suno2api-host.com`.
3. Paste the **API Key** issued by that upstream without spaces or line breaks. Suno2API encrypts the key at rest and never returns it in plaintext.
4. Choose a group and set **Priority**. In **Priority (high-first)** mode, lower numbers run first. To use the new upstream as a fallback, leave your OAuth accounts at `0` and give the new upstream a higher number.
5. Select **Fetch latest models** to populate the whitelist from the upstream. Review the selection, then select **Add**.
