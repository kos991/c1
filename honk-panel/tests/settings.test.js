import test from 'node:test'
import { normalizeConsoleTitle, DEFAULT_CONSOLE_TITLE } from '../src/theme.js'
import assert from 'node:assert/strict'
import { readSettings, buildSettingsChange, saveSettings, normalizeOrigin, confirmOperation } from '../src/settings.js'

const config = () => ({ revision: 'revision-1', sources: [
  { id: 'global-id', path: 'config.d/global.dae', content: '# comment\r\nglobal {\r\n  log_level: info # keep\r\n  tproxy_port: 12345\r\n  unknown: untouched\r\n}\r\nnode {\r\n  secret: "vmess://PRIVATE-CREDENTIAL"\r\n}\r\n' },
  { id: 'rules-id', path: 'config.d/routing.dae', content: 'routing {\n fallback: Proxy\n}\n' },
] })

test('only existing unambiguous global scalars are editable', () => {
  assert.deepEqual(readSettings(config()).map((f) => f.key), ['log_level', 'tproxy_port'])
  const c = config()
  c.sources[0].content += '\nglobal {\n log_level: debug\n}\n'
  assert.deepEqual(readSettings(c).map((f) => f.key), ['tproxy_port'])
  c.sources[0].content = '# global {\n# log_level: info\n# }\nnode {\n global {\n log_level: info\n }\n}'
  assert.equal(readSettings(c).length, 0)
  c.sources[0].content = 'global {\n log_level: UNKNOWN\n tproxy_port: 0\n}'
  assert.equal(readSettings(c).length, 0)
})
test('edits preserve comments, CRLF, unknown fields, credentials and every other source', () => {
  const c = config(), before = structuredClone(c)
  const change = buildSettingsChange(c, { log_level: 'debug', tproxy_port: '23456' })
  assert.equal(change.content, c.sources[0].content.replace('info # keep', 'debug # keep').replace('12345', '23456'))
  assert.equal(change.sources[1].content, c.sources[1].content)
  assert.deepEqual(c, before)
  for (const value of ['0', '65536', '1.5', '22\nnode { }']) assert.throws(() => buildSettingsChange(c, { tproxy_port: value }))
  assert.throws(() => buildSettingsChange({ ...c, revision: '*' }, { log_level: 'debug' }))
})
function mock({ revision = 'revision-1', valid = true, diagnostics = [], status = 'succeeded', response = { operation_id: 'op-id' } } = {}) {
  const calls = []
  const api = {
    config: async () => { calls.push('read'); return { ...config(), revision } },
    validateConfig: async (sources, mode) => { calls.push('validate'); assert.equal(mode, 'full'); assert.equal(sources.length, 2); return { valid, diagnostics } },
    writeConfigSource: async (id, content, rev) => { calls.push('write'); assert.equal(id, 'global-id'); assert.equal(rev, 'revision-1'); assert.ok(content.includes('log_level: debug')); return response },
    waitOperation: async (id) => { calls.push('wait'); assert.equal(id, 'op-id'); return { status, error: { message: 'vmess://PRIVATE-CREDENTIAL' } } },
  }
  return { api, calls }
}
test('save reads current revision, validates all sources, writes, waits and refreshes', async () => {
  const { api, calls } = mock()
  await saveSettings(api, config(), { log_level: 'debug' })
  assert.deepEqual(calls, ['read', 'validate', 'write', 'wait', 'read'])
})
test('conflicts and invalid or missing validation results never write', async () => {
  for (const opts of [{ revision: 'changed' }, { valid: false }, { valid: null }, { diagnostics: [{ severity: 'error' }] }]) {
    const { api, calls } = mock(opts)
    await assert.rejects(saveSettings(api, config(), { log_level: 'debug' }))
    assert.equal(calls.includes('write'), false)
  }
})
test('failed, cancelled, missing operations and polling failures never report success or leak diagnostics', async () => {
  for (const opts of [{ status: 'failed' }, { status: 'cancelled' }, { status: 'running' }, { response: {} }]) {
    const { api } = mock(opts)
    await assert.rejects(saveSettings(api, config(), { log_level: 'debug' }), (e) => !e.message.includes('PRIVATE-CREDENTIAL'))
  }
  await assert.rejects(confirmOperation({ waitOperation: async () => { throw Error('secret') } }, { id: 'op-id' }), (e) => !e.message.includes('secret'))
})
test('connection origin rejects credentials, paths, queries and unsafe protocols', () => {
  assert.equal(normalizeOrigin(' http://localhost:9527/ '), 'http://localhost:9527')
  for (const value of ['https://user:secret@host', 'https://host/api', 'https://host?token=secret', 'https://host/#secret', 'javascript:alert(1)', 'host:9527']) assert.throws(() => normalizeOrigin(value))
})

test('normalizeConsoleTitle trims custom names and falls back to honk 控制台 when blank', () => {
  assert.equal(normalizeConsoleTitle('  飞哥的网关  '), '飞哥的网关')
  assert.equal(normalizeConsoleTitle('   '), DEFAULT_CONSOLE_TITLE)
  assert.equal(normalizeConsoleTitle(''), DEFAULT_CONSOLE_TITLE)
})

test('live global performance and resolver fields parse, preserve quotes/formatting, and validate cleanly', () => {
  const liveCfg = {
    revision: 'rev-live',
    sources: [
      {
        id: 'main-id',
        path: 'config.dae',
        content: [
          'global {',
          '    log_level: info',
          "    bootstrap_resolver: '223.5.5.5:53' # primary",
          "    fallback_resolver: '119.29.29.29:53'",
          '    preconnect_node_count: 16',
          '    udp_warm_node_count: 4',
          '    max_concurrent_dials: 256',
          '    sniffing_timeout: 50ms',
          '}',
          '',
        ].join('\n'),
      },
    ],
  }

  const parsed = readSettings(liveCfg)
  const map = Object.fromEntries(parsed.map((f) => [f.key, f.value]))
  assert.deepEqual(map, {
    log_level: 'info',
    bootstrap_resolver: '223.5.5.5:53',
    fallback_resolver: '119.29.29.29:53',
    preconnect_node_count: '16',
    udp_warm_node_count: '4',
    max_concurrent_dials: '256',
    sniffing_timeout: '50ms',
  })

  // Unchanged fields throw '没有可保存的修改'
  assert.throws(() => buildSettingsChange(liveCfg, { ...map }))

  // Editing preserves quotes, comments, and formatting
  const ch = buildSettingsChange(liveCfg, {
    ...map,
    bootstrap_resolver: '114.114.114.114:53',
    preconnect_node_count: '24',
    sniffing_timeout: '80ms',
  })
  assert.ok(ch.content.includes("    bootstrap_resolver: '114.114.114.114:53' # primary"))
  assert.ok(ch.content.includes("    fallback_resolver: '119.29.29.29:53'"))
  assert.ok(ch.content.includes('    preconnect_node_count: 24'))
  assert.ok(ch.content.includes('    sniffing_timeout: 80ms'))

  // Invalid values rejected
  assert.throws(() => buildSettingsChange(liveCfg, { ...map, bootstrap_resolver: 'not-a-resolver' }))
  assert.throws(() => buildSettingsChange(liveCfg, { ...map, sniffing_timeout: '50px' }))
  assert.throws(() => buildSettingsChange(liveCfg, { ...map, max_concurrent_dials: '0' }))
})
