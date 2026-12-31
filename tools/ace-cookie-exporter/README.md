# Suno2API ACE Cookie Exporter

Chrome / Edge / Chromium Manifest V3 browser extension for exporting `acemusic.ai` HttpOnly session cookies (`ace_rt` and optional `ace_at`) into Suno2API's ACE Music account pool.

## Features

- Reads HttpOnly `ace_rt` (30-day rolling refresh token) and optional `ace_at` (2h JWT) directly from `https://acemusic.ai` in the current browser window (including Incognito split profiles for multi-account isolation).
- Never calls `/api/me`, so exporting cookies does **not** trigger refresh-token rotation or invalidate your active browser session.
- **Copy JSON**: copies `{"refreshToken":"...","accessToken":"..."}` ready to paste into the Suno2API console (`/ace-accounts` → Add ACE account or Batch import).
- **Download JSON**: saves the exported JSON file locally.
- **Push to Suno2API**: optionally pushes credentials directly to `POST /api/admin/ace/accounts/import` using an Admin API Key.

## Installation

1. Open `chrome://extensions` (or `edge://extensions`).
2. Enable **Developer mode**.
3. Click **Load unpacked** and select `tools/ace-cookie-exporter`.
4. Sign in to `https://acemusic.ai`, click the extension icon, and copy/download/push the JSON.
