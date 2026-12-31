import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  meta, native, buildSubmitRequest, parseSubmitResponse, extractUsage, extractUsageOnComplete,
} from './plugin.js'

test('native routes cover the v0 contract without file deletion', () => {
  const proto = readFileSync(new URL('../../api/suno/v0/gateway.proto', import.meta.url), 'utf8')
  const routes = [...proto.matchAll(/(get|post|delete|put|patch):\s*"(\/v0\/[^"]+)"/g)]
    .map(([, method, path]) => method.toUpperCase() + ' ' + path.replace('{id}', ':id'))
  assert.deepEqual(meta.routes.map(r => r.method + ' ' + r.path).sort(), routes.sort())
  assert.ok(!routes.includes('DELETE /v0/files/:id'))
})

for (const suffix of ['', '/analysis', '/lyrics-alignment', '/waveform']) {
  test('GET /v0/audio/:id' + suffix, () => {
    const route = meta.routes.find(r => r.method === 'GET' && r.path === '/v0/audio/:id' + suffix)
    assert.equal(route.retainResult, false)
    assert.throws(() => native[route.decode]({ params: {} }), /audio id/)
    const decoded = native[route.decode]({ params: { id: 'clip+1' } })
    assert.equal(decoded.action, route.action)
    assert.ok(meta.usageSchema.operation.enum.includes(route.action))
    for (const kind of ['vendor', 'new_api']) {
      const ctx = { ...decoded, upstream: { kind }, baseUrl: 'https://example.org', apiKey: 'key', publicTaskId: 'task' }
      const req = buildSubmitRequest(ctx)
      const prefix = kind === 'new_api' ? '/suno2api' : ''
      assert.equal(req.url, ctx.baseUrl + prefix + '/v0/audio/clip%2B1' + suffix)
      assert.equal(req.method, 'GET')
      assert.equal(req.headers.Authorization, 'Bearer key')
      assert.equal(req.body, undefined)
      const body = { id: 'clip+1', status: 'streaming', samples: [0, 0.5] }
      const result = parseSubmitResponse(ctx, { body })
      assert.equal(result.immediate.status, 'SUCCESS')
      assert.deepEqual(native[route.render](ctx, { data: result.taskData }), body)
      assert.equal(extractUsage(ctx).clips, 0)
      assert.equal(extractUsageOnComplete(result, {}, body).clips, 0)
    }
  })
}
