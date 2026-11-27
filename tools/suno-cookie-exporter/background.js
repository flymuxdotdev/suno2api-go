const SESSION_STORAGE_KEY = "session_id";
const TOKEN_STORAGE_KEY = "access_token";
const CLERK_VERSION_STORAGE_KEY = "clerk_version";
const AUTH_HEADER = "authorization";
const SUNO_TABS = ["https://*.suno.com/*"];
const OBSERVED_URLS = ["https://*.suno.com/*", "https://*.suno.ai/*"];

// Clerk FAPI calls look like
//   /v1/client/sessions/<sid>/tokens?__clerk_api_version=…&_clerk_js_version=…
// The sid in the path is the sessionId suno2api needs, and the query param
// carries the Clerk JS version the import form wants.
const CLERK_SESSION_PATH = /\/v1\/client\/sessions\/([^/?#]+)/;
const CLERK_VERSION_PARAM = /[?&]_clerk_js_version=([^&#]+)/;
const SESSION_ID_RE = /^(sess|session)_/;
const SUNO_TAB_URL_RE = /^https:\/\/([a-z0-9-]+\.)?suno\.com(\/|$)/i;

function safeDecodeURIComponent(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function headerValue(headers, name) {
  if (!Array.isArray(headers)) return "";
  const target = name.toLowerCase();
  for (const item of headers) {
    if (String(item.name || "").toLowerCase() === target) {
      return String(item.value || "").trim();
    }
  }
  return "";
}

function stripBearer(value) {
  const text = String(value || "").trim();
  if (text.slice(0, 7).toLowerCase() === "bearer ") {
    return text.slice(7).trim();
  }
  return text;
}

function decodeJwtSid(jwt) {
  const parts = String(jwt || "").split(".");
  if (parts.length < 2) return "";
  try {
    let b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    b64 += "=".repeat((4 - (b64.length % 4)) % 4);
    const claims = JSON.parse(atob(b64));
    const sid = String(claims?.sid || "").trim();
    return SESSION_ID_RE.test(sid) ? sid : "";
  } catch {
    return "";
  }
}

function persistSession(fields) {
  if (!chrome.storage?.session) return;
  const patch = {};
  const token = stripBearer(fields.token);
  let sessionId = String(fields.sessionId || "").trim();
  if (!sessionId && token) {
    sessionId = decodeJwtSid(token);
  }
  const clerkVersion = String(fields.clerkVersion || "").trim();
  if (sessionId && SESSION_ID_RE.test(sessionId)) patch[SESSION_STORAGE_KEY] = sessionId;
  if (token) patch[TOKEN_STORAGE_KEY] = token;
  if (clerkVersion) patch[CLERK_VERSION_STORAGE_KEY] = clerkVersion;
  if (Object.keys(patch).length === 0) return;
  chrome.storage.session.set(patch);
}

chrome.runtime.onMessage.addListener((message, sender) => {
  if (!message || message.type !== "suno2api-capture") return;
  const tabUrl = String(sender?.tab?.url || "");
  if (!SUNO_TAB_URL_RE.test(tabUrl)) return;
  persistSession({
    sessionId: message.session_id,
    token: message.access_token,
    clerkVersion: message.clerk_version,
  });
});

chrome.webRequest.onBeforeSendHeaders.addListener(
  (details) => {
    const url = String(details.url || "");

    let sessionId = "";
    let clerkVersion = "";
    if (url.includes("/v1/client")) {
      const pathMatch = url.match(CLERK_SESSION_PATH);
      if (pathMatch && SESSION_ID_RE.test(pathMatch[1])) sessionId = pathMatch[1];
      const versionMatch = url.match(CLERK_VERSION_PARAM);
      if (versionMatch) clerkVersion = safeDecodeURIComponent(versionMatch[1]);
    }

    // Studio API calls carry the live access JWT in Authorization; the page
    // never attaches cookies there, so the header is the only signal.
    const token = headerValue(details.requestHeaders, AUTH_HEADER);

    persistSession({ sessionId, token, clerkVersion });
  },
  { urls: OBSERVED_URLS },
  ["requestHeaders", "extraHeaders"]
);

async function injectCaptureHooks(tabId) {
  if (typeof tabId !== "number") return;
  try {
    await chrome.scripting.executeScript({
      target: { tabId },
      files: ["content-main.js"],
      world: "MAIN",
      injectImmediately: true,
    });
    await chrome.scripting.executeScript({
      target: { tabId },
      files: ["content-isolated.js"],
      injectImmediately: true,
    });
  } catch {
    // Tab may not be a Suno page, or the user has not granted host access.
  }
}

async function injectIntoOpenSunoTabs() {
  const tabs = await chrome.tabs.query({ url: SUNO_TABS });
  await Promise.all(tabs.map((tab) => injectCaptureHooks(tab.id)));
}

chrome.runtime.onInstalled.addListener(() => {
  injectIntoOpenSunoTabs();
});

chrome.runtime.onStartup.addListener(() => {
  injectIntoOpenSunoTabs();
});
