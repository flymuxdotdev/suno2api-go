(() => {
  const LANG_STORAGE_KEY = "suno2api_exporter_lang";

  const MESSAGES = {
    zh: {
      appTitle: "Suno2API",
      appSubtitle: "凭据导出助手",
      langToggleTitle: "Switch to English",
      refreshTitle: "重新检测凭据",
      settingsTitle: "上游服务设置",
      btnBack: "返回",
      btnPushUpstream: "推送到 Suno2API",
      sectionUpstream: "上游服务设置",
      badgeSoon: "预留",
      labelServerUrl: "服务地址",
      placeholderServerUrl: "https://your-suno2api.example.com",
      labelAdminApiKey: "管理后台 API Key",
      placeholderAdminApiKey: "sk-admin-…",
      btnSaveUpstream: "保存设置",
      btnTestUpstream: "测试连接",
      msgUpstreamSaved: "已保存上游服务配置。",
      msgUpstreamRequired: "尚未配置上游服务地址或管理 API Key，请先在设置中填写并保存。",
      msgUpstreamInvalid: "请填写有效的服务地址（https://，或本机 http://localhost）和管理后台 API 密钥。",
      msgUpstreamHttpsRequired: "远程服务地址必须使用 https://（仅本机 localhost / 127.0.0.1 允许使用 http://）。",
      msgHostPermDenied: "未授予访问 {{origin}} 的权限，请允许后重试。",
      msgTesting: "正在测试连接…",
      msgTestSuccess: "连接成功（{{email}}）。",
      msgTestNoPerm: "连接成功（{{email}}），但缺少 account:create 权限。",
      msgTestFailed: "连接失败：{{err}}",
      msgPushing: "正在推送到 Suno2API…",
      msgPushSuccess: "推送成功！已导入账号：{{name}}",
      msgPushFailed: "推送失败：{{err}}",
      upstreamHint: "在管理后台「个人资料 → 管理 API 密钥」中创建 sk-admin-… 密钥。",
      contextChecking: "正在检测浏览器环境…",
      contextUnavailable: "无法读取 Cookie 环境",
      modeRegular: "常规窗口",
      modeIncognito: "无痕窗口",
      storeLabel: "Store {{id}}",
      sectionCredentials: "凭据状态",
      labelRefreshToken: "Refresh Token",
      labelSessionId: "Session ID",
      labelAccessToken: "Access Token",
      labelClerkVersion: "Clerk 版本",
      badgeRequired: "必填",
      badgeOptional: "可选",
      statusChecking: "检测中…",
      statusUnavailable: "不可用",
      statusNotFound: "未找到",
      statusNotCaptured: "未捕获",
      refreshCaptured: "__client · {{len}} 字符",
      refreshMissingHint: "请先在当前浏览器登录 suno.com",
      sessionMissingHint: "可留空，导入时后台会自动获取",
      tokenCaptured: "JWT · {{len}} 字符",
      tokenMissingHint: "仅用于识别邮箱，导入时后台会重新刷新",
      btnCopyJson: "复制 JSON",
      btnDownloadJson: "下载 JSON",
      msgReadyRegular: "就绪，可直接复制或下载导入 JSON。",
      msgReadyIncognito: "已检测到无痕模式，将从独立 Cookie 空间导出。",
      msgMissingRefresh: "未找到 __client Cookie，请先在当前窗口登录 suno.com。",
      msgCopied: "已复制完整 JSON，可直接粘贴到后台「Refresh Token」输入框。",
      msgCopyFailed: "复制失败，请改用「下载 JSON」。",
      msgDownloaded: "已导出 JSON 文件（{{mode}}）。",
      msgContextError: "无法获取 Cookie 空间：{{err}}",
      msgExportFailed: "导出失败：{{err}}",
      msgRefreshed: "已重新检测当前标签页凭据。",
      footerHint: "导出后粘贴到管理后台「账号 → 导入」即可自动填充。",
    },
    en: {
      appTitle: "Suno2API",
      appSubtitle: "Credential Exporter",
      langToggleTitle: "切换到中文",
      refreshTitle: "Re-scan credentials",
      settingsTitle: "Upstream settings",
      btnBack: "Back",
      btnPushUpstream: "Push to Suno2API",
      sectionUpstream: "Upstream Settings",
      badgeSoon: "Preview",
      labelServerUrl: "Server URL",
      placeholderServerUrl: "https://your-suno2api.example.com",
      labelAdminApiKey: "Admin API Key",
      placeholderAdminApiKey: "sk-admin-…",
      btnSaveUpstream: "Save",
      btnTestUpstream: "Test",
      msgUpstreamSaved: "Upstream settings saved.",
      msgUpstreamRequired: "Server URL or Admin API Key is not set yet. Please configure it in Settings first.",
      msgUpstreamInvalid: "Please enter a valid Server URL (https://, or http://localhost) and Admin API Key.",
      msgUpstreamHttpsRequired: "Remote server URLs must use https:// (http:// is only allowed for localhost / 127.0.0.1).",
      msgHostPermDenied: "Host permission for {{origin}} was denied.",
      msgTesting: "Testing connection…",
      msgTestSuccess: "Connected as {{email}}.",
      msgTestNoPerm: "Connected as {{email}}, but missing account:create permission.",
      msgTestFailed: "Connection failed: {{err}}",
      msgPushing: "Pushing to Suno2API…",
      msgPushSuccess: "Pushed! Imported account: {{name}}",
      msgPushFailed: "Push failed: {{err}}",
      upstreamHint: "Create an sk-admin-… key in Admin Console → Profile → Admin API keys.",
      contextChecking: "Checking browser context…",
      contextUnavailable: "Cookie store unavailable",
      modeRegular: "Regular",
      modeIncognito: "Incognito",
      storeLabel: "Store {{id}}",
      sectionCredentials: "Credentials",
      labelRefreshToken: "Refresh Token",
      labelSessionId: "Session ID",
      labelAccessToken: "Access Token",
      labelClerkVersion: "Clerk Version",
      badgeRequired: "Required",
      badgeOptional: "Optional",
      statusChecking: "Checking…",
      statusUnavailable: "Unavailable",
      statusNotFound: "Not found",
      statusNotCaptured: "Not captured",
      refreshCaptured: "__client · {{len}} chars",
      refreshMissingHint: "Sign in to suno.com in this window first",
      sessionMissingHint: "Optional — auto-discovered on import",
      tokenCaptured: "JWT · {{len}} chars",
      tokenMissingHint: "Informational only; refreshed on import",
      btnCopyJson: "Copy JSON",
      btnDownloadJson: "Download JSON",
      msgReadyRegular: "Ready. Copy or download JSON to import into Suno2API.",
      msgReadyIncognito: "Incognito window detected. Using isolated cookie jar.",
      msgMissingRefresh: "No __client cookie found. Sign in to suno.com first.",
      msgCopied: "JSON copied — paste directly into the Refresh Token field.",
      msgCopyFailed: "Clipboard copy failed. Use Download JSON instead.",
      msgDownloaded: "Exported JSON from {{mode}} store.",
      msgContextError: "Unable to detect cookie store: {{err}}",
      msgExportFailed: "Export failed: {{err}}",
      msgRefreshed: "Re-scanned credentials for the active tab.",
      footerHint: "Paste the exported JSON into Admin Console → Accounts → Import.",
    },
  };

  function detectDefaultLang() {
    const raw = String(
      (typeof chrome !== "undefined" && chrome.i18n?.getUILanguage?.()) ||
        navigator.language ||
        "en"
    ).toLowerCase();
    return raw.startsWith("zh") ? "zh" : "en";
  }

  let currentLang = detectDefaultLang();

  function loadLang() {
    return new Promise((resolve) => {
      if (!chrome.storage?.local) {
        resolve(currentLang);
        return;
      }
      chrome.storage.local.get([LANG_STORAGE_KEY], (res) => {
        if (!chrome.runtime.lastError) {
          const saved = res?.[LANG_STORAGE_KEY];
          if (saved === "zh" || saved === "en") {
            currentLang = saved;
          }
        }
        document.documentElement.lang = currentLang === "zh" ? "zh-CN" : "en";
        resolve(currentLang);
      });
    });
  }

  function setLang(lang) {
    if (lang !== "zh" && lang !== "en") return Promise.resolve(currentLang);
    currentLang = lang;
    document.documentElement.lang = currentLang === "zh" ? "zh-CN" : "en";
    return new Promise((resolve) => {
      if (!chrome.storage?.local) {
        resolve(currentLang);
        return;
      }
      chrome.storage.local.set({ [LANG_STORAGE_KEY]: currentLang }, () => {
        resolve(currentLang);
      });
    });
  }

  function t(key, params) {
    const dict = MESSAGES[currentLang] || MESSAGES.en;
    let text = dict[key] ?? MESSAGES.en[key] ?? key;
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        text = text.replaceAll(`{{${k}}}`, String(v));
      }
    }
    return text;
  }

  window.SunoI18n = {
    getLang: () => currentLang,
    loadLang,
    setLang,
    t,
  };
})();
