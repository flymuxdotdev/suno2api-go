const ACE_URL = "https://acemusic.ai/";
const UPSTREAM_STORAGE_KEY = "ace_upstream_config";

let state = {
  refreshToken: "",
  accessToken: "",
  rtExpiresAt: null,
  atExpiresAt: null,
  storeId: "",
  incognito: false,
  subjectLabel: "",
};

function maskSecret(val) {
  const s = String(val || "").trim();
  if (!s) return "";
  if (s.length <= 16) return `${s.slice(0, 4)}…${s.slice(-4)}`;
  return `${s.slice(0, 8)}…${s.slice(-6)} (${s.length})`;
}

function decodeJwtPayload(jwt) {
  const parts = String(jwt || "").split(".");
  if (parts.length < 2) return null;
  try {
    let b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    b64 += "=".repeat((4 - (b64.length % 4)) % 4);
    return JSON.parse(atob(b64));
  } catch {
    return null;
  }
}

function setBanner(id, textId, tone, message) {
  const banner = document.getElementById(id);
  const textEl = document.getElementById(textId);
  if (!banner || !textEl) return;
  if (!message) {
    banner.hidden = true;
    return;
  }
  banner.hidden = false;
  banner.dataset.tone = tone;
  textEl.textContent = message;
}

function showStatus(tone, message) {
  setBanner("statusBanner", "statusText", tone, message);
}

function showSettingsStatus(tone, message) {
  setBanner("settingsBanner", "settingsBannerText", tone, message);
}

async function resolveCookieStore() {
  const win = await chrome.windows.getCurrent({ populate: true });
  const incognito = Boolean(win?.incognito);
  const stores = await chrome.cookies.getAllCookieStores();
  const tabIds = new Set((win?.tabs || []).map((tb) => tb.id));
  const matched = stores.find((s) => (s.tabIds || []).some((id) => tabIds.has(id)));
  const storeId = matched?.id || (incognito ? "1" : "0");
  return { storeId, incognito };
}

async function readAceCookies() {
  const { storeId, incognito } = await resolveCookieStore();
  const all = await chrome.cookies.getAll({ url: ACE_URL, storeId });
  const rtCookie = all.find((c) => c.name === "ace_rt");
  const atCookie = all.find((c) => c.name === "ace_at");

  const refreshToken = String(rtCookie?.value || "").trim();
  const accessToken = String(atCookie?.value || "").trim();

  let subjectLabel = "";
  if (accessToken) {
    const claims = decodeJwtPayload(accessToken);
    subjectLabel = String(claims?.email || claims?.name || claims?.sub || "").trim();
  }

  state = {
    refreshToken,
    accessToken,
    rtExpiresAt: rtCookie?.expirationDate ? rtCookie.expirationDate * 1000 : null,
    atExpiresAt: atCookie?.expirationDate ? atCookie.expirationDate * 1000 : null,
    storeId,
    incognito,
    subjectLabel,
  };
}

function buildExportObject() {
  const out = { refreshToken: state.refreshToken };
  if (state.accessToken) {
    out.accessToken = state.accessToken;
  }
  return out;
}

function render() {
  const modePill = document.getElementById("modePill");
  const storeText = document.getElementById("storeText");
  const accountLabel = document.getElementById("accountLabel");
  const rtDot = document.getElementById("rtDot");
  const rtText = document.getElementById("rtText");
  const atDot = document.getElementById("atDot");
  const atText = document.getElementById("atText");
  const copyBtn = document.getElementById("copyJsonBtn");
  const exportBtn = document.getElementById("exportJsonBtn");
  const pushBtn = document.getElementById("pushUpstreamBtn");

  modePill.textContent = state.incognito ? t("modeIncognito") : t("modeNormal");
  modePill.dataset.incognito = state.incognito ? "true" : "false";
  storeText.textContent = `store:${state.storeId}`;
  accountLabel.textContent = state.subjectLabel || "";

  const hasRt = Boolean(state.refreshToken);
  rtDot.className = `dot ${hasRt ? "dot-ok" : "dot-err"}`;
  rtText.dataset.state = hasRt ? "ok" : "err";
  rtText.textContent = hasRt ? maskSecret(state.refreshToken) : t("missingRt");

  const hasAt = Boolean(state.accessToken);
  atDot.className = `dot ${hasAt ? "dot-ok" : "dot-muted"}`;
  atText.dataset.state = hasAt ? "ok" : "muted";
  atText.textContent = hasAt ? maskSecret(state.accessToken) : t("missingAt");

  copyBtn.disabled = !hasRt;
  exportBtn.disabled = !hasRt;
  pushBtn.disabled = !hasRt;

  if (hasRt) {
    showStatus("ok", t("statusReady"));
  } else {
    showStatus("warn", t("statusMissingRt"));
  }
}

async function refreshAll() {
  await readAceCookies();
  render();
}

async function copyJson() {
  if (!state.refreshToken) return;
  const payload = JSON.stringify(buildExportObject());
  await navigator.clipboard.writeText(payload);
  showStatus("ok", t("statusCopied"));
}

async function downloadJson() {
  if (!state.refreshToken) return;
  const payload = JSON.stringify(buildExportObject(), null, 2);
  const blob = new Blob([payload], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
  try {
    await chrome.downloads.download({
      url,
      filename: `ace-account-${stamp}.json`,
      saveAs: false,
    });
    showStatus("ok", t("statusDownloaded"));
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  }
}

async function loadUpstreamConfig() {
  const res = await chrome.storage.local.get(UPSTREAM_STORAGE_KEY);
  const cfg = res[UPSTREAM_STORAGE_KEY] || {};
  return {
    serverUrl: String(cfg.serverUrl || "").trim(),
    adminKey: String(cfg.adminKey || "").trim(),
  };
}

function normalizeServerOrigin(rawUrl) {
  try {
    const u = new URL(rawUrl.trim());
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    return u.origin;
  } catch {
    return null;
  }
}

async function saveUpstreamSettings() {
  const serverUrl = document.getElementById("serverUrlInput").value.trim().replace(/\/+$/, "");
  const adminKey = document.getElementById("adminKeyInput").value.trim();
  if (serverUrl && !normalizeServerOrigin(serverUrl)) {
    showSettingsStatus("err", t("settingsInvalidUrl"));
    return;
  }
  await chrome.storage.local.set({
    [UPSTREAM_STORAGE_KEY]: { serverUrl, adminKey },
  });
  showSettingsStatus("ok", t("settingsSaved"));
}

async function pushToUpstream() {
  if (!state.refreshToken) return;
  const cfg = await loadUpstreamConfig();
  const origin = normalizeServerOrigin(cfg.serverUrl);
  if (!origin || !cfg.adminKey) {
    showStatus("warn", t("statusPushNoConfig"));
    return;
  }

  const originPattern = `${origin}/*`;
  const hasPerm = await chrome.permissions.contains({ origins: [originPattern] });
  if (!hasPerm) {
    const granted = await chrome.permissions.request({ origins: [originPattern] });
    if (!granted) {
      showStatus("warn", t("statusPushPermDenied"));
      return;
    }
  }

  const pushBtn = document.getElementById("pushUpstreamBtn");
  pushBtn.disabled = true;
  showStatus("neutral", t("statusPushing"));
  try {
    const resp = await fetch(`${cfg.serverUrl}/api/admin/ace/accounts/import`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${cfg.adminKey}`,
        "X-Requested-With": "fetch",
      },
      body: JSON.stringify({
        credentials: {
          refreshToken: state.refreshToken,
          accessToken: state.accessToken || "",
        },
      }),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const msg = data?.message || data?.error || `HTTP ${resp.status}`;
      showStatus("err", t("statusPushFailed", { error: msg }));
      return;
    }
    showStatus("ok", t("statusPushOk", { name: data?.name || "OK" }));
  } catch (err) {
    showStatus("err", t("statusPushFailed", { error: err?.message || String(err) }));
  } finally {
    pushBtn.disabled = !state.refreshToken;
  }
}

function toggleSettingsView(show) {
  document.getElementById("mainView").hidden = show;
  document.getElementById("settingsView").hidden = !show;
  document.getElementById("settingsBtn").dataset.active = show ? "true" : "false";
  if (show) {
    showSettingsStatus("neutral", "");
  }
}

async function main() {
  const manifest = chrome.runtime.getManifest();
  const badge = document.getElementById("versionBadge");
  if (badge && manifest?.version) {
    badge.textContent = `v${manifest.version}`;
  }

  await initI18n();

  const cfg = await loadUpstreamConfig();
  document.getElementById("serverUrlInput").value = cfg.serverUrl;
  document.getElementById("adminKeyInput").value = cfg.adminKey;

  document.getElementById("refreshBtn").addEventListener("click", () => {
    void refreshAll();
  });
  document.getElementById("copyJsonBtn").addEventListener("click", () => {
    void copyJson();
  });
  document.getElementById("exportJsonBtn").addEventListener("click", () => {
    void downloadJson();
  });
  document.getElementById("pushUpstreamBtn").addEventListener("click", () => {
    void pushToUpstream();
  });
  document.getElementById("settingsBtn").addEventListener("click", () => {
    const isOpen = !document.getElementById("settingsView").hidden;
    toggleSettingsView(!isOpen);
  });
  document.getElementById("backBtn").addEventListener("click", () => {
    toggleSettingsView(false);
  });
  document.getElementById("saveUpstreamBtn").addEventListener("click", () => {
    void saveUpstreamSettings();
  });
  document.getElementById("langToggleBtn").addEventListener("click", async () => {
    await toggleLanguage();
    render();
  });

  await refreshAll();
}

document.addEventListener("DOMContentLoaded", () => {
  void main();
});
