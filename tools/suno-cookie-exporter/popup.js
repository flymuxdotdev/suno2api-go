const versionBadge = document.getElementById("versionBadge");
const langToggleBtn = document.getElementById("langToggleBtn");
const refreshBtn = document.getElementById("refreshBtn");
const settingsBtn = document.getElementById("settingsBtn");
const mainView = document.getElementById("mainView");
const settingsView = document.getElementById("settingsView");
const modePill = document.getElementById("modePill");
const storeText = document.getElementById("storeText");
const accountEmailEl = document.getElementById("accountEmail");

const refreshDot = document.getElementById("refreshDot");
const sessionDot = document.getElementById("sessionDot");
const tokenDot = document.getElementById("tokenDot");
const refreshTokenText = document.getElementById("refreshTokenText");
const sessionIdText = document.getElementById("sessionIdText");
const tokenText = document.getElementById("tokenText");
const clerkVersionText = document.getElementById("clerkVersionText");

const pushUpstreamBtn = document.getElementById("pushUpstreamBtn");
const copyJsonBtn = document.getElementById("copyJsonBtn");
const exportJsonBtn = document.getElementById("exportJsonBtn");
const statusBanner = document.getElementById("statusBanner");
const statusText = document.getElementById("statusText");

const serverUrlInput = document.getElementById("serverUrlInput");
const adminKeyInput = document.getElementById("adminKeyInput");
const testUpstreamBtn = document.getElementById("testUpstreamBtn");
const saveUpstreamBtn = document.getElementById("saveUpstreamBtn");
const backBtn = document.getElementById("backBtn");
const settingsBanner = document.getElementById("settingsBanner");
const settingsBannerText = document.getElementById("settingsBannerText");

const SESSION_STORAGE_KEY = "session_id";
const TOKEN_STORAGE_KEY = "access_token";
const CLERK_VERSION_STORAGE_KEY = "clerk_version";
const UPSTREAM_CONFIG_KEY = "suno2api_upstream_config";
const DEFAULT_CLERK_VERSION = "5.117.0";
const DEFAULT_CLERK_API_VERSION = "2025-11-10";
const AUTH_HOST_URL = "https://auth.suno.com/";
const SESSION_ID_RE = /^(sess|session)_/;

const { t, loadLang, setLang, getLang } = window.SunoI18n;

let lastState = {
  context: null,
  refreshToken: "",
  session: { sessionId: "", token: "", clerkVersion: "" },
  upstream: { serverUrl: "", adminApiKey: "" },
  view: "main",
  statusKey: "",
  statusParams: null,
  statusTone: "neutral",
  settingsStatusKey: "",
  settingsStatusTone: "neutral",
  contextError: "",
};

function applyStaticI18n() {
  for (const el of document.querySelectorAll("[data-i18n]")) {
    const key = el.getAttribute("data-i18n");
    if (key) el.textContent = t(key);
  }
  for (const el of document.querySelectorAll("[data-i18n-placeholder]")) {
    const key = el.getAttribute("data-i18n-placeholder");
    if (key) el.setAttribute("placeholder", t(key));
  }
  langToggleBtn.textContent = getLang() === "zh" ? "EN" : "中文";
  langToggleBtn.title = t("langToggleTitle");
  refreshBtn.title = t("refreshTitle");
  settingsBtn.title = t("settingsTitle");
}

function setSettingsStatus(key, tone = "neutral", params = null) {
  lastState.settingsStatusKey = key;
  lastState.settingsStatusTone = tone;
  lastState.settingsStatusParams = params;
  if (!key) {
    settingsBanner.hidden = true;
    return;
  }
  settingsBanner.hidden = false;
  settingsBanner.dataset.tone = tone;
  settingsBannerText.textContent = t(key, params);
}

function setView(view) {
  lastState.view = view;
  const isSettings = view === "settings";
  mainView.hidden = isSettings;
  settingsView.hidden = !isSettings;
  settingsBtn.dataset.active = String(isSettings);
}

function setStatus(key, tone = "neutral", params = null) {
  lastState.statusKey = key;
  lastState.statusTone = tone;
  lastState.statusParams = params;
  if (!key) {
    statusBanner.hidden = true;
    statusText.textContent = "";
    return;
  }
  statusBanner.hidden = false;
  statusBanner.dataset.tone = tone;
  statusText.textContent = t(key, params);
}

function toTimestampParts(date) {
  const pad = (n) => String(n).padStart(2, "0");
  return `${date.getFullYear()}${pad(date.getMonth() + 1)}${pad(date.getDate())}_${pad(date.getHours())}${pad(date.getMinutes())}${pad(date.getSeconds())}`;
}

function getCurrentTab() {
  return new Promise((resolve, reject) => {
    chrome.tabs.query({ active: true, currentWindow: true }, (tabs) => {
      if (chrome.runtime.lastError) {
        reject(new Error(chrome.runtime.lastError.message));
        return;
      }
      resolve(tabs?.[0] ? tabs[0] : null);
    });
  });
}

function getAllCookieStores() {
  return new Promise((resolve, reject) => {
    chrome.cookies.getAllCookieStores((stores) => {
      if (chrome.runtime.lastError) {
        reject(new Error(chrome.runtime.lastError.message));
        return;
      }
      resolve(Array.isArray(stores) ? stores : []);
    });
  });
}

async function resolveStoreId(tab, incognito) {
  if (tab.cookieStoreId) {
    return String(tab.cookieStoreId);
  }
  let stores = [];
  try {
    stores = await getAllCookieStores();
  } catch {
    stores = [];
  }

  const matchedStore = stores.find(
    (store) => Array.isArray(store.tabIds) && store.tabIds.includes(tab.id)
  );
  if (matchedStore?.id) {
    return matchedStore.id;
  }

  if (incognito) {
    // In Chromium, the regular profile store id is "0" while the incognito
    // store id is typically "1" (or another non-"0" id). In split incognito
    // mode, getAllCookieStores() may return empty tabIds or omit the tab id.
    const incognitoStore = stores.find((store) => store?.id && store.id !== "0");
    if (incognitoStore?.id) {
      return incognitoStore.id;
    }
    // In "incognito": "split" mode the popup runs inside the incognito
    // execution context, so omitting storeId makes chrome.cookies.getAll()
    // read the incognito cookie store directly.
    if (chrome.extension?.inIncognitoContext) {
      return "";
    }
    throw new Error("Cookie store not found");
  }

  const regularStore = stores.find((store) => store?.id === "0") || stores[0];
  return regularStore?.id || "";
}

async function getCurrentContext() {
  const tab = await getCurrentTab();
  if (!tab || typeof tab.id !== "number") {
    throw new Error("No active tab");
  }
  const incognito = Boolean(tab.incognito || chrome.extension?.inIncognitoContext);
  const storeId = await resolveStoreId(tab, incognito);
  return {
    tab,
    storeId,
    incognito,
  };
}

function getCookies(filter, storeId) {
  return new Promise((resolve, reject) => {
    const nextFilter = { ...(filter || {}) };
    if (storeId) nextFilter.storeId = storeId;
    chrome.cookies.getAll(nextFilter, (cookies) => {
      if (chrome.runtime.lastError) {
        reject(new Error(chrome.runtime.lastError.message));
        return;
      }
      resolve(Array.isArray(cookies) ? cookies : []);
    });
  });
}

async function collectRefreshToken(storeId) {
  const byUrl = await getCookies({ url: AUTH_HOST_URL }, storeId);
  const byDomain = await getCookies({ domain: "suno.com" }, storeId);
  const candidates = [...byUrl, ...byDomain];
  const seen = new Set();
  let authHostValue = "";
  let anyValue = "";
  for (const item of candidates) {
    if (item.name !== "__client") continue;
    const value = String(item.value || "").trim();
    if (!value) continue;
    const key = `${item.domain}|${item.path}|${item.name}`;
    if (seen.has(key)) continue;
    seen.add(key);
    if (!anyValue) anyValue = value;
    const isAuthHost = item.domain === "auth.suno.com";
    if (isAuthHost && !authHostValue) authHostValue = value;
  }
  return authHostValue || anyValue;
}

async function collectSessionCookie(storeId) {
  const byDomain = await getCookies({ domain: "suno.com" }, storeId);
  for (const item of byDomain) {
    if (item.name === "__session" || item.name.startsWith("__session_")) {
      const value = String(item.value || "").trim();
      if (value && value.split(".").length >= 2) return value;
    }
  }
  return "";
}

function getCapturedSession() {
  return new Promise((resolve) => {
    if (!chrome.storage?.session) {
      resolve({ sessionId: "", token: "", clerkVersion: "" });
      return;
    }
    chrome.storage.session.get(
      [SESSION_STORAGE_KEY, TOKEN_STORAGE_KEY, CLERK_VERSION_STORAGE_KEY],
      (result) => {
        if (chrome.runtime.lastError) {
          resolve({ sessionId: "", token: "", clerkVersion: "" });
          return;
        }
        resolve({
          sessionId: String(result?.[SESSION_STORAGE_KEY] || "").trim(),
          token: String(result?.[TOKEN_STORAGE_KEY] || "").trim(),
          clerkVersion: String(result?.[CLERK_VERSION_STORAGE_KEY] || "").trim(),
        });
      }
    );
  });
}

function decodeJwtPayload(jwt) {
  const parts = String(jwt || "").split(".");
  if (parts.length < 2) return null;
  try {
    let b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    b64 += "=".repeat((4 - (b64.length % 4)) % 4);
    const bin = atob(b64);
    const bytes = Uint8Array.from(bin, (ch) => ch.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    return null;
  }
}

function formatExpiresAt(expSeconds) {
  if (!Number.isFinite(expSeconds) || expSeconds <= 0) return "";
  const date = new Date(expSeconds * 1000);
  const pad = (n) => String(n).padStart(2, "0");
  return (
    `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}` +
    `T${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}:${pad(date.getUTCSeconds())}Z`
  );
}

function sanitizeAccountLabel(value) {
  const text = String(value || "")
    .replace(/[\u0000-\u001f\u007f]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  return text ? text.slice(0, 80) : "";
}

function extractEmailFromToken(token) {
  if (!token) return "";
  const claims = decodeJwtPayload(token);
  return sanitizeAccountLabel(claims?.["suno.com/claims/email"] || claims?.email || "");
}

async function ensureCaptureHook(tab) {
  if (!tab || typeof tab.id !== "number") return;
  if (!/^https:\/\/([a-z0-9-]+\.)?suno\.com\//.test(String(tab.url || ""))) return;
  try {
    await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      files: ["content-main.js"],
      world: "MAIN",
      injectImmediately: true,
    });
    await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      files: ["content-isolated.js"],
      injectImmediately: true,
    });
  } catch {
    // Host access or tab may not allow injection.
  }
}

async function readClerkFromPage(tab) {
  if (!tab || typeof tab.id !== "number") return { sessionId: "", clerkVersion: "" };
  if (!/^https:\/\/([a-z0-9-]+\.)?suno\.com\//.test(String(tab.url || ""))) {
    return { sessionId: "", clerkVersion: "" };
  }
  try {
    const results = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      world: "MAIN",
      func: () => {
        const clerk = window.Clerk;
        if (!clerk) return { sessionId: "", clerkVersion: "" };
        const sessionId = String(
          clerk.session?.id ||
            clerk.client?.lastActiveSessionId ||
            clerk.client?.sessions?.[0]?.id ||
            ""
        ).trim();
        const clerkVersion = String(clerk.version || "").trim();
        return { sessionId, clerkVersion };
      },
    });
    const out = results?.[0]?.result;
    return {
      sessionId: SESSION_ID_RE.test(String(out?.sessionId || "")) ? String(out.sessionId) : "",
      clerkVersion: String(out?.clerkVersion || "").trim(),
    };
  } catch {
    return { sessionId: "", clerkVersion: "" };
  }
}

async function fetchSessionIdFromClerkClient(clerkVersion) {
  try {
    const ver = encodeURIComponent(clerkVersion || DEFAULT_CLERK_VERSION);
    const apiVer = encodeURIComponent(DEFAULT_CLERK_API_VERSION);
    const resp = await fetch(
      `https://auth.suno.com/v1/client?__clerk_api_version=${apiVer}&_clerk_js_version=${ver}`,
      {
        method: "GET",
        credentials: "include",
        headers: { Accept: "application/json" },
      }
    );
    if (!resp.ok) return "";
    const body = await resp.json();
    const sid = String(
      body?.response?.last_active_session_id ||
        body?.response?.sessions?.[0]?.id ||
        body?.last_active_session_id ||
        body?.sessions?.[0]?.id ||
        ""
    ).trim();
    return SESSION_ID_RE.test(sid) ? sid : "";
  } catch {
    return "";
  }
}

async function resolveSession(context) {
  const captured = await getCapturedSession();
  let sessionId = captured.sessionId;
  let token = captured.token;
  let clerkVersion = captured.clerkVersion;

  if (!sessionId || !clerkVersion) {
    const pageInfo = await readClerkFromPage(context.tab);
    if (!sessionId && pageInfo.sessionId) sessionId = pageInfo.sessionId;
    if (!clerkVersion && pageInfo.clerkVersion) clerkVersion = pageInfo.clerkVersion;
  }

  if (!token) {
    const sessionJwt = await collectSessionCookie(context.storeId);
    if (sessionJwt) token = sessionJwt;
  }

  if (!sessionId && token) {
    const claims = decodeJwtPayload(token);
    const sid = String(claims?.sid || "").trim();
    if (SESSION_ID_RE.test(sid)) sessionId = sid;
  }

  if (!sessionId) {
    sessionId = await fetchSessionIdFromClerkClient(clerkVersion);
  }

  return { sessionId, token, clerkVersion };
}

function setDot(el, state) {
  el.className = `dot dot-${state}`;
}

function renderAll() {
  applyStaticI18n();

  if (lastState.contextError) {
    modePill.textContent = t("contextUnavailable");
    modePill.dataset.incognito = "false";
    storeText.textContent = "";
    accountEmailEl.textContent = "";
    setDot(refreshDot, "err");
    setDot(sessionDot, "muted");
    setDot(tokenDot, "muted");
    refreshTokenText.textContent = t("statusUnavailable");
    sessionIdText.textContent = t("statusUnavailable");
    tokenText.textContent = t("statusUnavailable");
    clerkVersionText.textContent = t("statusUnavailable");
    pushUpstreamBtn.disabled = true;
    copyJsonBtn.disabled = true;
    exportJsonBtn.disabled = true;
    setStatus("msgContextError", "err", { err: lastState.contextError });
    return;
  }

  const { context, refreshToken, session } = lastState;
  if (context) {
    modePill.textContent = context.incognito ? t("modeIncognito") : t("modeRegular");
    modePill.dataset.incognito = String(Boolean(context.incognito));
    storeText.textContent = context.storeId ? t("storeLabel", { id: context.storeId }) : "";
  }

  accountEmailEl.textContent = extractEmailFromToken(session.token);

  if (refreshToken) {
    setDot(refreshDot, "ok");
    refreshTokenText.dataset.state = "ok";
    refreshTokenText.textContent = t("refreshCaptured", { len: refreshToken.length });
  } else {
    setDot(refreshDot, "err");
    refreshTokenText.dataset.state = "err";
    refreshTokenText.textContent = t("refreshMissingHint");
  }

  if (session.sessionId) {
    setDot(sessionDot, "ok");
    sessionIdText.dataset.state = "ok";
    sessionIdText.textContent = session.sessionId;
  } else {
    setDot(sessionDot, "warn");
    sessionIdText.dataset.state = "warn";
    sessionIdText.textContent = t("sessionMissingHint");
  }

  if (session.token) {
    setDot(tokenDot, "ok");
    tokenText.dataset.state = "ok";
    tokenText.textContent = t("tokenCaptured", { len: session.token.length });
  } else {
    setDot(tokenDot, "warn");
    tokenText.dataset.state = "warn";
    tokenText.textContent = t("tokenMissingHint");
  }

  clerkVersionText.dataset.state = "ok";
  clerkVersionText.textContent = session.clerkVersion || DEFAULT_CLERK_VERSION;

  const canExport = Boolean(refreshToken);
  pushUpstreamBtn.disabled = !canExport;
  copyJsonBtn.disabled = !canExport;
  exportJsonBtn.disabled = !canExport;

  if (lastState.statusKey) {
    statusBanner.hidden = false;
    statusBanner.dataset.tone = lastState.statusTone;
    statusText.textContent = t(lastState.statusKey, lastState.statusParams);
  } else {
    statusBanner.hidden = true;
  }
  if (lastState.settingsStatusKey) {
    settingsBanner.hidden = false;
    settingsBanner.dataset.tone = lastState.settingsStatusTone;
    settingsBannerText.textContent = t(lastState.settingsStatusKey, lastState.settingsStatusParams);
  }
}

function buildPayload(refreshToken, session) {
  const payload = {
    refreshToken,
    clerkVersion: session.clerkVersion || DEFAULT_CLERK_VERSION,
  };
  if (session.sessionId) {
    payload.sessionId = session.sessionId;
  }
  let email = "";
  if (session.token) {
    const claims = decodeJwtPayload(session.token);
    email = extractEmailFromToken(session.token);
    payload.accessToken = session.token;
    const expiresAt = formatExpiresAt(Number(claims?.exp));
    if (expiresAt) payload.expiresAt = expiresAt;
  }
  if (email) payload.email = email;

  const fileTs = toTimestampParts(new Date());
  payload.name = email ? `suno-${email}` : `suno-${fileTs}`;
  return { payload, fileName: `suno2api-account-${fileTs}.json` };
}

function downloadJson(filename, data) {
  const blob = new Blob([JSON.stringify(data, null, 2)], {
    type: "application/json",
  });
  const url = URL.createObjectURL(blob);
  let targetId = null;
  let revoked = false;
  const cleanup = () => {
    if (revoked) return;
    revoked = true;
    if (chrome.downloads?.onChanged?.removeListener) {
      chrome.downloads.onChanged.removeListener(onChanged);
    }
    URL.revokeObjectURL(url);
  };
  const onChanged = (delta) => {
    if (targetId === null || delta.id !== targetId) return;
    const state = delta.state?.current;
    if (state === "complete" || state === "interrupted") {
      cleanup();
    }
  };
  if (chrome.downloads?.onChanged?.addListener) {
    chrome.downloads.onChanged.addListener(onChanged);
  }
  chrome.downloads.download({ url, filename, saveAs: true }, (downloadId) => {
    if (chrome.runtime.lastError || typeof downloadId !== "number") {
      cleanup();
      return;
    }
    targetId = downloadId;
    if (chrome.downloads?.search) {
      chrome.downloads.search({ id: downloadId }, (items) => {
        const state = items?.[0]?.state;
        if (state === "complete" || state === "interrupted") {
          cleanup();
        }
      });
    }
  });
}

async function scan(isManualRefresh = false) {
  try {
    const context = await getCurrentContext();
    await ensureCaptureHook(context.tab);
    const [session, refreshToken] = await Promise.all([
      resolveSession(context),
      collectRefreshToken(context.storeId),
    ]);
    lastState.context = context;
    lastState.refreshToken = refreshToken;
    lastState.session = session;
    lastState.contextError = "";

    if (!refreshToken) {
      setStatus("msgMissingRefresh", "warn");
    } else if (isManualRefresh) {
      setStatus("msgRefreshed", "ok");
    } else {
      setStatus("");
    }
    renderAll();
  } catch (error) {
    lastState.contextError = String(error?.message || error);
    renderAll();
  }
}

copyJsonBtn.addEventListener("click", async () => {
  try {
    await scan(false);
    if (!lastState.refreshToken) {
      setStatus("msgMissingRefresh", "warn");
      renderAll();
      return;
    }
    const { payload } = buildPayload(lastState.refreshToken, lastState.session);
    await navigator.clipboard.writeText(JSON.stringify(payload, null, 2));
    setStatus("msgCopied", "ok");
    renderAll();
  } catch {
    setStatus("msgCopyFailed", "err");
    renderAll();
  }
});

exportJsonBtn.addEventListener("click", async () => {
  try {
    await scan(false);
    if (!lastState.refreshToken) {
      setStatus("msgMissingRefresh", "warn");
      renderAll();
      return;
    }
    const { payload, fileName } = buildPayload(lastState.refreshToken, lastState.session);
    downloadJson(fileName, payload);
    const mode = lastState.context?.incognito ? t("modeIncognito") : t("modeRegular");
    setStatus("msgDownloaded", "ok", { mode });
    renderAll();
  } catch (error) {
    setStatus("msgExportFailed", "err", { err: String(error?.message || error) });
    renderAll();
  }
});

refreshBtn.addEventListener("click", () => {
  void scan(true);
});

langToggleBtn.addEventListener("click", async () => {
  const next = getLang() === "zh" ? "en" : "zh";
  await setLang(next);
  renderAll();
});

function loadUpstreamConfig() {
  return new Promise((resolve) => {
    if (!chrome.storage?.local) {
      resolve();
      return;
    }
    chrome.storage.local.get([UPSTREAM_CONFIG_KEY], (res) => {
      if (!chrome.runtime.lastError && res?.[UPSTREAM_CONFIG_KEY]) {
        const cfg = res[UPSTREAM_CONFIG_KEY];
        const serverUrl = String(cfg.serverUrl || "").trim();
        const adminApiKey = String(cfg.adminApiKey || "").trim();
        lastState.upstream = { serverUrl, adminApiKey };
        serverUrlInput.value = serverUrl;
        adminKeyInput.value = adminApiKey;
      }
      resolve();
    });
  });
}

function isUpstreamConfigured() {
  return Boolean(lastState.upstream.serverUrl && lastState.upstream.adminApiKey);
}

function normalizeServerUrl(raw) {
  return String(raw || "").trim().replace(/\/+$/, "");
}

// Plain http is allowed only for these hosts, the ones manifest.json's
// optional_host_permissions name for http.
function isLoopbackHost(hostname) {
  const h = String(hostname || "").toLowerCase();
  return h === "localhost" || h === "127.0.0.1" || h === "[::1]";
}

// The server is its origin: a path, query or hash typed after it is dropped,
// so requests always go to `${origin}/api/...`.
function validateServerUrl(raw) {
  const normalized = normalizeServerUrl(raw);
  let parsed;
  try {
    parsed = new URL(normalized);
  } catch {
    return { ok: false, reason: "invalid" };
  }
  if (parsed.protocol === "https:") {
    return { ok: true, url: parsed.origin, origin: parsed.origin };
  }
  if (parsed.protocol === "http:") {
    if (isLoopbackHost(parsed.hostname)) {
      return { ok: true, url: parsed.origin, origin: parsed.origin };
    }
    return { ok: false, reason: "https_required" };
  }
  return { ok: false, reason: "invalid" };
}

function originPatternFor(serverUrl) {
  const u = new URL(serverUrl);
  return { origin: u.origin, pattern: `${u.origin}/*` };
}

function ensureOriginPermission(serverUrl) {
  let origin = "";
  let pattern = "";
  try {
    ({ origin, pattern } = originPatternFor(serverUrl));
  } catch {
    return Promise.resolve({ ok: false, origin: "" });
  }
  return new Promise((resolve) => {
    if (!chrome.permissions) {
      resolve({ ok: true, origin });
      return;
    }
    try {
      chrome.permissions.contains({ origins: [pattern] }, (has) => {
        if (chrome.runtime.lastError) {
          resolve({ ok: false, origin });
          return;
        }
        if (has) {
          resolve({ ok: true, origin });
          return;
        }
        chrome.permissions.request({ origins: [pattern] }, (granted) => {
          if (chrome.runtime.lastError) {
            resolve({ ok: false, origin });
            return;
          }
          resolve({ ok: Boolean(granted), origin });
        });
      });
    } catch {
      resolve({ ok: false, origin });
    }
  });
}

async function parseErrorText(resp) {
  try {
    const body = await resp.json();
    if (body?.message) return String(body.message);
    if (body?.error) return String(body.error);
    if (body?.code) return String(body.code);
  } catch {
    // Non-JSON response body.
  }
  return `HTTP ${resp.status}`;
}

pushUpstreamBtn.addEventListener("click", async () => {
  await scan(false);
  if (!lastState.refreshToken) {
    setStatus("msgMissingRefresh", "warn");
    renderAll();
    return;
  }
  if (!isUpstreamConfigured()) {
    setSettingsStatus("msgUpstreamRequired", "warn");
    setView("settings");
    serverUrlInput.focus();
    return;
  }

  const { serverUrl, adminApiKey } = lastState.upstream;
  const check = validateServerUrl(serverUrl);
  if (!check.ok) {
    setStatus(
      check.reason === "https_required"
        ? "msgUpstreamHttpsRequired"
        : "msgUpstreamInvalid",
      "err"
    );
    renderAll();
    return;
  }
  pushUpstreamBtn.disabled = true;
  setStatus("msgPushing", "neutral");
  try {
    const perm = await ensureOriginPermission(check.url);
    if (!perm.ok) {
      setStatus("msgHostPermDenied", "warn", { origin: perm.origin || check.origin });
      return;
    }
    const credentials = {
      authType: "oauth",
      oauthRefreshToken: lastState.refreshToken,
    };
    if (lastState.session?.sessionId) {
      credentials.oauthSessionId = lastState.session.sessionId;
    }
    const resp = await fetch(`${check.url}/api/admin/suno/accounts/import`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${adminApiKey}`,
        "Content-Type": "application/json",
        "X-Requested-With": "XMLHttpRequest",
      },
      body: JSON.stringify({
        credentials,
        weight: 1,
      }),
    });
    if (!resp.ok) {
      const errMsg = await parseErrorText(resp);
      setStatus("msgPushFailed", "err", { err: errMsg });
      return;
    }
    const account = await resp.json();
    const displayName = String(account?.name || account?.id || "OK");
    setStatus("msgPushSuccess", "ok", { name: displayName });
  } catch (error) {
    setStatus("msgPushFailed", "err", { err: String(error?.message || error) });
  } finally {
    pushUpstreamBtn.disabled = !lastState.refreshToken;
    renderAll();
  }
});

settingsBtn.addEventListener("click", () => {
  if (lastState.view === "settings") {
    setView("main");
  } else {
    setSettingsStatus("");
    setView("settings");
  }
});

backBtn.addEventListener("click", () => {
  setView("main");
});

testUpstreamBtn.addEventListener("click", async () => {
  const check = validateServerUrl(serverUrlInput.value);
  const adminApiKey = adminKeyInput.value.trim();
  if (!check.ok || !adminApiKey) {
    setSettingsStatus(
      !check.ok && check.reason === "https_required"
        ? "msgUpstreamHttpsRequired"
        : "msgUpstreamInvalid",
      "err"
    );
    return;
  }
  testUpstreamBtn.disabled = true;
  setSettingsStatus("msgTesting", "neutral");
  try {
    const perm = await ensureOriginPermission(check.url);
    if (!perm.ok) {
      setSettingsStatus("msgHostPermDenied", "warn", {
        origin: perm.origin || check.origin,
      });
      return;
    }
    const resp = await fetch(`${check.url}/api/auth/me`, {
      method: "GET",
      headers: {
        Authorization: `Bearer ${adminApiKey}`,
        Accept: "application/json",
      },
    });
    if (!resp.ok) {
      const errMsg = await parseErrorText(resp);
      setSettingsStatus("msgTestFailed", "err", { err: errMsg });
      return;
    }
    const me = await resp.json();
    const email = String(me?.user?.email || me?.user?.displayName || "OK");
    const canImport = Boolean(me?.isSuper) ||
      (Array.isArray(me?.permissions) && me.permissions.includes("account:create"));
    if (!canImport) {
      setSettingsStatus("msgTestNoPerm", "warn", { email });
      return;
    }
    setSettingsStatus("msgTestSuccess", "ok", { email });
  } catch (error) {
    setSettingsStatus("msgTestFailed", "err", { err: String(error?.message || error) });
  } finally {
    testUpstreamBtn.disabled = false;
  }
});

saveUpstreamBtn.addEventListener("click", async () => {
  const check = validateServerUrl(serverUrlInput.value);
  const adminApiKey = adminKeyInput.value.trim();
  if (!check.ok || !adminApiKey) {
    setSettingsStatus(
      !check.ok && check.reason === "https_required"
        ? "msgUpstreamHttpsRequired"
        : "msgUpstreamInvalid",
      "err"
    );
    return;
  }
  saveUpstreamBtn.disabled = true;
  try {
    const perm = await ensureOriginPermission(check.url);
    if (!perm.ok) {
      setSettingsStatus("msgHostPermDenied", "warn", {
        origin: perm.origin || check.origin,
      });
      return;
    }
    serverUrlInput.value = check.url;
    lastState.upstream = { serverUrl: check.url, adminApiKey };
    if (chrome.storage?.local) {
      chrome.storage.local.set({ [UPSTREAM_CONFIG_KEY]: lastState.upstream }, () => {
        setSettingsStatus("msgUpstreamSaved", "ok");
        setStatus("msgUpstreamSaved", "ok");
        renderAll();
      });
    } else {
      setSettingsStatus("msgUpstreamSaved", "ok");
    }
  } catch (error) {
    setSettingsStatus("msgTestFailed", "err", { err: String(error?.message || error) });
  } finally {
    saveUpstreamBtn.disabled = false;
  }
});

async function init() {
  const manifest = chrome.runtime.getManifest();
  versionBadge.textContent = `v${manifest.version}`;
  await Promise.all([loadLang(), loadUpstreamConfig()]);
  applyStaticI18n();
  await scan(false);
}

void init();
