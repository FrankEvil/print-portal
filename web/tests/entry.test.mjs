import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'vite'

const origin = 'http://print.test'
const storage = new Map()
let activeBase = '/'
let readCount = 0
globalThis.window = { location: { origin } }
globalThis.document = {
  querySelector: () => ({ href: origin + activeBase }),
  createElement: () => ({}),
}
globalThis.sessionStorage = {
  getItem(k) { readCount++; return storage.get(k) },
  setItem(k, v) { storage.set(k, v) },
  removeItem(k) { storage.delete(k) },
}

test('dual-entry API and authentication contract', async (t) => {
  const server = await createServer({ configFile: false, server: { middlewareMode: true, hmr: false }, optimizeDeps: { noDiscovery: true } })
  t.after(() => server.close())
  const policy = await server.ssrLoadModule('/src/entryPolicy.ts')
  assert.equal(policy.scopedApiUrl('/api/jobs?limit=8', '/app/print-portal/', origin), '/app/print-portal/api/jobs?limit=8')
  assert.equal(policy.scopedApiUrl(origin + '/app/print-portal/api/jobs', '/app/print-portal/', origin), '/app/print-portal/api/jobs')
  assert.throws(() => policy.scopedApiUrl('https://other.test/api/jobs', '/', origin))
  assert.throws(() => policy.scopedApiUrl(origin + '/api/jobs', '/app/print-portal/', origin))
  assert.equal(policy.loginReturnPath('//other.test'), '/')
  assert.equal(policy.loginReturnPath('/scan?side=1'), '/scan?side=1')

  for (const mode of ['token', 'fnos']) {
    activeBase = mode === 'token' ? '/' : '/app/print-portal/'
    const client = await server.ssrLoadModule('/src/api.ts?entry=' + mode)
    const cfg = { mode, token_login: mode === 'token', auth_required: true, base_path: activeBase, capabilities: { nas_picker: mode === 'fnos' } }
    let code = 200, body = cfg, last
    globalThis.fetch = async (url, options) => {
      last = { url, options }
      return Response.json(body, { status: code })
    }
    storage.set('print_portal_admin_token', 'synthetic-test-token')
    readCount = 0
    await client.loadEntry()
    assert.equal(last.url, activeBase + 'api/auth/config')
    assert.equal(last.options.headers, undefined)
    assert.equal(readCount, mode === 'fnos' ? 0 : 1)
    assert.equal(client.nasPicker.value, mode === 'fnos')
    await client.api.get('/api/jobs')
    assert.equal(last.url, activeBase + 'api/jobs')
    assert.equal(last.options.headers.get('X-Admin-Token'), mode === 'token' ? 'synthetic-test-token' : null)
    assert.equal(last.options.redirect, 'error')

    if (mode === 'token') {
      code = 403
      await assert.rejects(client.api.get('/api/jobs'), /403/)
      assert.equal(client.adminToken.value, 'synthetic-test-token')
      code = 401
      await assert.rejects(client.api.get('/api/jobs'), /401/)
      assert.equal(client.adminToken.value, '')
      assert.equal(storage.has('print_portal_admin_token'), false)
    } else {
      client.setAdminToken('ignored')
      assert.equal(storage.get('print_portal_admin_token'), 'synthetic-test-token')
    }
    code = 200
    body = { ...cfg, base_path: '/wrong/' }
    await assert.rejects(client.loadEntry(), /不一致/)
  }
})
