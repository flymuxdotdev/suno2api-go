import { defineConfig } from '@hey-api/openapi-ts'

// `pnpm gen:client` (or `make gen-client` from the repo root, which first
// re-exports openapi.json from the backend). The output is committed.
export default defineConfig({
  input: './openapi.json',
  output: {
    path: './src/client',
  },
  plugins: [
    {
      name: '@hey-api/client-axios',
      // Same-origin cookies + CSRF header; see src/lib/api-client.ts.
      runtimeConfigPath: './src/lib/api-client',
      // The OpenAPI paths already start with /api.
      baseUrl: false,
    },
    '@hey-api/typescript',
    '@hey-api/sdk',
    '@tanstack/react-query',
  ],
})
