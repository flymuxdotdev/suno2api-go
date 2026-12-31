const ACE_I18N = {
  zh: {
    appTitle: "ACE Music",
    appSubtitle: "Suno2API 凭据导出器",
    sectionCredentials: "acemusic.ai Cookie 凭据",
    labelRefreshToken: "刷新令牌 (ace_rt)",
    labelAccessToken: "访问令牌 (ace_at)",
    badgeRequired: "必需",
    badgeOptional: "可选",
    btnPushUpstream: "一键推送到 Suno2API",
    btnCopyJson: "复制 JSON",
    btnDownloadJson: "下载 JSON",
    footerHint: "仅在本地读取 HttpOnly Cookie，不会触发浏览器会话轮转。",
    modeNormal: "标准窗口",
    modeIncognito: "无痕窗口",
    missingRt: "未找到 ace_rt，请先登录 acemusic.ai",
    missingAt: "未找到（可选，后端将自动刷新）",
    statusReady: "凭据就绪，可直接复制 JSON 或推送至 Suno2API。",
    statusMissingRt: "请先在当前浏览器窗口中登录 https://acemusic.ai，然后点击刷新。",
    statusCopied: "已复制 ACE 账号导入 JSON 到剪贴板。",
    statusDownloaded: "已下载 ACE 账号导入 JSON 文件。",
    statusPushing: "正在推送至 Suno2API…",
    statusPushOk: "已成功导入 ACE 账号：{{name}}",
    statusPushNoConfig: "请先点击右上角设置图标填写 Suno2API 服务地址和管理员 API 密钥。",
    statusPushPermDenied: "未授予目标服务器访问权限，已取消推送。",
    statusPushFailed: "推送失败：{{error}}",
    sectionUpstream: "Suno2API 服务配置",
    labelServerUrl: "服务地址",
    labelAdminApiKey: "管理员 API 密钥",
    placeholderServerUrl: "https://your-suno2api.example.com",
    placeholderAdminApiKey: "sk-admin-...",
    btnSaveUpstream: "保存",
    btnBack: "返回",
    upstreamHint: "直接推送到 POST /api/admin/ace/accounts/import。",
    settingsSaved: "配置已保存。",
    settingsInvalidUrl: "请输入有效的 http(s) 服务地址。",
  },
  en: {
    appTitle: "ACE Music",
    appSubtitle: "Cookie Exporter for Suno2API",
    sectionCredentials: "acemusic.ai Cookies",
    labelRefreshToken: "Refresh Token (ace_rt)",
    labelAccessToken: "Access Token (ace_at)",
    badgeRequired: "Required",
    badgeOptional: "Optional",
    btnPushUpstream: "Push to Suno2API",
    btnCopyJson: "Copy JSON",
    btnDownloadJson: "Download JSON",
    footerHint: "Reads HttpOnly cookies locally without rotating your browser session.",
    modeNormal: "Standard Window",
    modeIncognito: "Incognito Window",
    missingRt: "Missing ace_rt — sign in to acemusic.ai first",
    missingAt: "Not present (optional, auto-refreshed by backend)",
    statusReady: "Credentials ready. Copy JSON or push directly to Suno2API.",
    statusMissingRt: "Sign in to https://acemusic.ai in this browser window, then click Refresh.",
    statusCopied: "Copied ACE account import JSON to clipboard.",
    statusDownloaded: "Downloaded ACE account import JSON.",
    statusPushing: "Pushing to Suno2API…",
    statusPushOk: "Imported ACE account: {{name}}",
    statusPushNoConfig: "Open Settings first to enter your Suno2API Server URL and Admin API Key.",
    statusPushPermDenied: "Host permission denied for the configured server URL.",
    statusPushFailed: "Push failed: {{error}}",
    sectionUpstream: "Upstream Settings",
    labelServerUrl: "Server URL",
    labelAdminApiKey: "Admin API Key",
    placeholderServerUrl: "https://your-suno2api.example.com",
    placeholderAdminApiKey: "sk-admin-...",
    btnSaveUpstream: "Save",
    btnBack: "Back",
    upstreamHint: "Pushes credentials directly to POST /api/admin/ace/accounts/import.",
    settingsSaved: "Settings saved.",
    settingsInvalidUrl: "Please enter a valid http(s) server URL.",
  },
};

const LANG_KEY = "ace_exporter_lang";
let currentLang = "zh";

function t(key, vars = {}) {
  const dict = ACE_I18N[currentLang] || ACE_I18N.en;
  let text = dict[key] || ACE_I18N.en[key] || key;
  for (const [k, v] of Object.entries(vars)) {
    text = text.replaceAll(`{{${k}}}`, String(v));
  }
  return text;
}

function applyI18n() {
  document.documentElement.lang = currentLang === "zh" ? "zh-CN" : "en";
  for (const el of document.querySelectorAll("[data-i18n]")) {
    el.textContent = t(el.dataset.i18n);
  }
  for (const el of document.querySelectorAll("[data-i18n-placeholder]")) {
    el.placeholder = t(el.dataset.i18nPlaceholder);
  }
  const toggleBtn = document.getElementById("langToggleBtn");
  if (toggleBtn) toggleBtn.textContent = currentLang === "zh" ? "EN" : "中";
}

async function initI18n() {
  try {
    const res = await chrome.storage.local.get(LANG_KEY);
    if (res[LANG_KEY] === "zh" || res[LANG_KEY] === "en") {
      currentLang = res[LANG_KEY];
    } else {
      const nav = (navigator.language || "").toLowerCase();
      currentLang = nav.startsWith("zh") ? "zh" : "en";
    }
  } catch {
    currentLang = "zh";
  }
  applyI18n();
}

async function toggleLanguage() {
  currentLang = currentLang === "zh" ? "en" : "zh";
  try {
    await chrome.storage.local.set({ [LANG_KEY]: currentLang });
  } catch {
    // ignore
  }
  applyI18n();
}
