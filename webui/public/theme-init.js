// Apply the saved color mode and preset before the app renders, so the
// first paint already has the right palette. Mirrors ThemeProvider
// (cookie vite-ui-theme) and ThemePresetProvider (cookie theme_preset).
// Loaded via <script src="/theme-init.js"> rather than inline to comply with
// the server's strict `script-src 'self'` Content-Security-Policy.
;(function () {
  function cookie(name) {
    var m = document.cookie.match(new RegExp('(?:^|; )' + name + '=([^;]*)'))
    return m ? m[1] : ''
  }
  try {
    var theme = cookie('vite-ui-theme') || 'system'
    if (theme === 'system') {
      theme = matchMedia('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
    }
    var isDark = theme === 'dark'
    document.documentElement.classList.add(isDark ? 'dark' : 'light')
    var meta = document.querySelector("meta[name='theme-color']")
    if (meta) {
      meta.setAttribute('content', isDark ? '#090908' : '#eceef2')
    }
    var preset = cookie('theme_preset')
    document.body.setAttribute(
      'data-theme-preset',
      preset === 'graphite-light' ? 'graphite-light' : 'graphite'
    )
  } catch (e) {}
})()
