(() => {
  if (globalThis.__suno2apiCaptureListener) return;
  globalThis.__suno2apiCaptureListener = true;

  const MSG_TYPE = "suno2api-capture";
  const SUNO_ORIGIN_RE = /^https:\/\/([a-z0-9-]+\.)?suno\.com$/i;

  window.addEventListener("message", (event) => {
    if (event.source !== window) return;
    if (!SUNO_ORIGIN_RE.test(String(event.origin || ""))) return;
    const data = event.data;
    if (!data || data.type !== MSG_TYPE) return;
    const payload = {
      type: MSG_TYPE,
      session_id: String(data.session_id || "").trim(),
      access_token: String(data.access_token || "").trim(),
      clerk_version: String(data.clerk_version || "").trim(),
    };
    if (!payload.session_id && !payload.access_token && !payload.clerk_version) return;
    try {
      chrome.runtime.sendMessage(payload, () => {
        // Ignore lastError when the service worker is waking up or unloaded.
        void chrome.runtime.lastError;
      });
    } catch {
      // Extension context invalidated after reload.
    }
  });
})();
