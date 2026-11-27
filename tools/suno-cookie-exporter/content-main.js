(() => {
  if (window.__suno2apiCaptureHooked) return;
  window.__suno2apiCaptureHooked = true;

  const MSG_TYPE = "suno2api-capture";
  const ALLOWED_API_HOST_RE = /^([a-z0-9-]+\.)?suno\.(com|ai)$/i;
  const CLERK_CLIENT_URL = /\/v1\/client(\?|$)/;
  const CLERK_SESSION_URL = /\/v1\/client\/sessions\/([^/?#]+)/;
  const CLERK_VERSION_PARAM = /[?&]_clerk_js_version=([^&#]+)/;
  const SESSION_ID_RE = /^(sess|session)_/;

  function parseAllowedApiUrl(rawUrl) {
    if (!rawUrl) return null;
    try {
      const parsed = new URL(rawUrl, window.location.href);
      if (parsed.protocol !== "https:") return null;
      if (!ALLOWED_API_HOST_RE.test(parsed.hostname)) return null;
      return parsed;
    } catch {
      return null;
    }
  }

  function safeDecodeURIComponent(value) {
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  }

  function headerValue(headers, name) {
    if (!headers) return "";
    const target = name.toLowerCase();
    if (typeof Headers !== "undefined" && headers instanceof Headers) {
      return String(headers.get(name) || headers.get(target) || "").trim();
    }
    if (Array.isArray(headers)) {
      for (const item of headers) {
        if (!item) continue;
        if (Array.isArray(item) && String(item[0] || "").toLowerCase() === target) {
          return String(item[1] || "").trim();
        }
        if (typeof item === "object" && String(item.name || "").toLowerCase() === target) {
          return String(item.value || "").trim();
        }
      }
      return "";
    }
    if (typeof headers === "object") {
      for (const [key, value] of Object.entries(headers)) {
        if (String(key).toLowerCase() === target) {
          return String(value || "").trim();
        }
      }
    }
    return "";
  }

  function requestUrl(input, init) {
    if (typeof input === "string") return input;
    if (typeof URL !== "undefined" && input instanceof URL) return input.href;
    if (input && typeof input.url === "string") return input.url;
    if (input && typeof input.href === "string") return input.href;
    if (init && typeof init.url === "string") return init.url;
    return "";
  }

  function stripBearer(value) {
    const text = String(value || "").trim();
    if (text.slice(0, 7).toLowerCase() === "bearer ") {
      return text.slice(7).trim();
    }
    return text;
  }

  function publishCapture(fields) {
    const payload = { type: MSG_TYPE };
    const sessionId = String(fields.sessionId || "").trim();
    const token = stripBearer(fields.token);
    const clerkVersion = String(fields.clerkVersion || "").trim();
    if (sessionId && SESSION_ID_RE.test(sessionId)) payload.session_id = sessionId;
    if (token) payload.access_token = token;
    if (clerkVersion) payload.clerk_version = clerkVersion;
    if (!payload.session_id && !payload.access_token && !payload.clerk_version) return;
    window.postMessage(payload, window.location.origin);
  }

  // Request-side capture: Authorization on Suno/Clerk API calls only, plus
  // the Clerk version / session id that appear in FAPI URLs.
  function captureFromRequest(input, init) {
    const parsed = parseAllowedApiUrl(requestUrl(input, init));
    if (!parsed) return;
    const url = parsed.href;
    let token = "";
    if (typeof Request !== "undefined" && input instanceof Request) {
      token = headerValue(input.headers, "authorization");
    }
    if (init && init.headers) {
      token = token || headerValue(init.headers, "authorization");
    }

    let sessionId = "";
    let clerkVersion = "";
    if (parsed.pathname.includes("/v1/client")) {
      const pathMatch = url.match(CLERK_SESSION_URL);
      if (pathMatch && SESSION_ID_RE.test(pathMatch[1])) sessionId = pathMatch[1];
      const versionMatch = url.match(CLERK_VERSION_PARAM);
      if (versionMatch) clerkVersion = safeDecodeURIComponent(versionMatch[1]);
    }
    publishCapture({ sessionId, token, clerkVersion });
  }

  // Response-side capture: /v1/client carries last_active_session_id, and
  // .../tokens carries the fresh access JWT. webRequest cannot read bodies,
  // so this page hook is the only way to see them.
  function readClerkJson(url, body) {
    if (!body || typeof body !== "object") return;
    if (CLERK_CLIENT_URL.test(url)) {
      const active = body?.response?.last_active_session_id;
      const fallback = body?.response?.sessions?.[0]?.id;
      const sessionId = String(active || fallback || "").trim();
      if (sessionId) publishCapture({ sessionId });
      return;
    }
    const pathMatch = url.match(CLERK_SESSION_URL);
    if (pathMatch && /\/tokens(\?|$)/.test(url) && body?.jwt) {
      publishCapture({ token: body.jwt, sessionId: pathMatch[1] });
    }
  }

  const originalFetch = window.fetch;
  window.fetch = function (input, init) {
    let parsedUrl = null;
    try {
      parsedUrl = parseAllowedApiUrl(requestUrl(input, init));
      if (parsedUrl) {
        captureFromRequest(input, init);
      }
    } catch {
      // Never interfere with the page request.
    }
    const result = originalFetch.apply(this, arguments);
    try {
      if (
        parsedUrl &&
        parsedUrl.pathname.includes("/v1/client") &&
        result &&
        typeof result.then === "function"
      ) {
        const href = parsedUrl.href;
        result.then(
          (response) => {
            if (response && typeof response.clone === "function") {
              try {
                response
                  .clone()
                  .json()
                  .then((body) => readClerkJson(href, body))
                  .catch(() => {});
              } catch {
                // clone can throw on an already-consumed body; ignore.
              }
            }
          },
          () => {}
        );
      }
    } catch {
      // Never interfere with the page request.
    }
    return result;
  };

  const originalOpen = XMLHttpRequest.prototype.open;
  const originalSetRequestHeader = XMLHttpRequest.prototype.setRequestHeader;
  const originalSend = XMLHttpRequest.prototype.send;

  XMLHttpRequest.prototype.open = function (method, url) {
    this.__suno2apiUrl = String(url || "");
    this.__suno2apiToken = "";
    return originalOpen.apply(this, arguments);
  };

  XMLHttpRequest.prototype.setRequestHeader = function (name, value) {
    if (String(name || "").toLowerCase() === "authorization") {
      this.__suno2apiToken = String(value || "");
    }
    return originalSetRequestHeader.apply(this, arguments);
  };

  XMLHttpRequest.prototype.send = function () {
    try {
      const parsed = parseAllowedApiUrl(this.__suno2apiUrl);
      if (parsed) {
        const href = parsed.href;
        if (this.__suno2apiToken || parsed.pathname.includes("/v1/client")) {
          captureFromRequest(href, {
            headers: this.__suno2apiToken
              ? { authorization: this.__suno2apiToken }
              : undefined,
          });
        }
        if (parsed.pathname.includes("/v1/client")) {
          this.addEventListener("load", () => {
            try {
              let body = null;
              if (this.responseType === "json") {
                // responseText throws for responseType "json"; response is
                // already the parsed object.
                body = this.response;
              } else if (this.responseType === "" || this.responseType === "text") {
                body = JSON.parse(this.responseText);
              }
              readClerkJson(href, body);
            } catch {
              // Response body may be non-JSON; nothing to capture then.
            }
          });
        }
      }
    } catch {
      // Same as fetch: never interfere with the page request.
    }
    return originalSend.apply(this, arguments);
  };
})();
