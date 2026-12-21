/// <reference types="vitest/config" />
import path from 'path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import { playwright } from '@vitest/browser-playwright'
import { readFileSync } from 'node:fs'

// Where `pnpm dev` forwards API calls. Override when the backend runs elsewhere:
//   API_PROXY_TARGET=http://127.0.0.1:8001 pnpm dev
const apiProxyTarget = process.env.API_PROXY_TARGET ?? 'http://127.0.0.1:8000'

// The version shown in the sidebar: `make webui` passes the same
// `git describe` the Go binary is stamped with; otherwise package.json's.
function appVersion(): string {
  if (process.env.APP_VERSION) {
    return process.env.APP_VERSION.trim().replace(/^v+/i, '')
  }
  const pkg = JSON.parse(
    readFileSync(path.resolve(__dirname, 'package.json'), 'utf8')
  ) as { version: string }
  return pkg.version.trim().replace(/^v+/i, '')
}

// https://vite.dev/config/
export default defineConfig({
  define: {
    __APP_VERSION__: JSON.stringify(appVersion()),
  },
  plugins: [
    tanstackRouter({
      target: 'react',
      autoCodeSplitting: true,
    }),
    react(),
    tailwindcss(),
  ],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  optimizeDeps: {
    // Pre-bundled up front so vitest's browser mode does not discover them
    // mid-run, reload, and end up with two copies of React.
    include: [
      'date-fns',
      'date-fns/locale',
      'motion/react',
      'react-i18next',
      'i18next',
      '@tanstack/react-query',
      '@radix-ui/react-avatar',
      '@radix-ui/react-checkbox',
      '@radix-ui/react-dialog',
      '@radix-ui/react-dropdown-menu',
      '@radix-ui/react-popover',
      '@radix-ui/react-select',
      '@radix-ui/react-separator',
      '@radix-ui/react-switch',
      '@radix-ui/react-tabs',
      '@radix-ui/react-tooltip',
    ],
  },
  build: {
    // Emit straight into the Go package that embeds it (built with the
    // embedwebui tag; see internal/server/webui).
    outDir: path.resolve(__dirname, '../internal/server/webui/dist'),
    // Required because outDir is outside Vite's root; also stops stale
    // content-hashed assets from piling up in the binary.
    emptyOutDir: true,
  },
  server: {
    // Same-origin dev loop: the browser only talks to the Vite port, so no
    // CORS is needed in development.
    proxy: {
      // The trailing slash is load-bearing: a bare '/api' key matches by
      // prefix and would also swallow SPA routes that merely start with
      // "api" (e.g. '/api-keys'), returning backend JSON on reload.
      '/api/': {
        target: apiProxyTarget,
        // Disable proxy idle timeouts so long-running requests and streams
        // (SSE) are not cut off mid-response.
        timeout: 0,
        proxyTimeout: 0,
      },
      '/v0/': {
        target: apiProxyTarget,
        timeout: 0,
        proxyTimeout: 0,
      },
      '/media/': {
        target: apiProxyTarget,
        timeout: 0,
        proxyTimeout: 0,
      },
      '/swagger': {
        target: apiProxyTarget,
      },
    },
  },
  test: {
    silent: 'passed-only',
    unstubEnvs: true,
    setupFiles: ['./src/test-utils/setup.ts'],
    browser: {
      enabled: true,
      provider: playwright(),
      instances: [{ browser: 'chromium' }],
    },
    coverage: {
      // include: ['src/**/*.{js,jsx,ts,tsx}'], // Uncomment to expand the report to all src/**/* so untested modules appear as 0% coverage.
      exclude: [
        'src/components/ui/**',
        'src/client/**',
        'src/assets/**',
        'src/tanstack-table.d.ts',
        'src/routeTree.gen.ts',
        'src/test-utils/**',
        'src/routes/**',
      ],
    },
  },
})
