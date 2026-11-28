// Explicit presentation overrides for gateway nodes
export const presentationSource = '网关节点地理与家宽标识库'

export const presentation = {
  dmit: { region: '美国 · 洛杉矶', kind: '机房 IP', flag: 'us', lat: 34.0522, lon: -118.2437, z: 10, port: 443 },
  vm: { region: '美国 · 西雅图', kind: '机房 IP', flag: 'us', lat: 47.6062, lon: -122.3321, z: 10, port: 443 },
  hk: { region: '中国香港 · 葵涌', kind: '家庭住宅 IP', flag: 'hk', gold: true, lat: 22.356, lon: 114.13, z: 11, port: 443 },
  bwg: { region: '美国 · 洛杉矶', kind: '机房 IP', flag: 'us', lat: 34.0522, lon: -118.2437, z: 10, port: 443 },
  tw: { region: '新加坡', kind: '机房 IP', flag: 'sg', lat: 1.3521, lon: 103.8198, z: 11, port: 20086 },
  tws: { region: '中国台湾 · 彰化', kind: '家庭住宅 IP', flag: 'tw', gold: true, lat: 23.9833, lon: 120.45, z: 11, port: 20002 },
  'tw-nat': { region: '中国台湾 · 彰化', kind: '家庭住宅 IP', flag: 'tw', gold: true, lat: 23.9833, lon: 120.45, z: 11, port: 20002 },
}

/**
 * 解析 Mistgate 节点名称后缀元数据（如 "· IPv6"、"· 经 RU"、"· via XX"）
 */
export function formatNodeDisplayName(rawName) {
  if (!rawName || typeof rawName !== 'string') return ''
  const hadEmoji = /^[\u{1F1E6}-\u{1F1FF}]{2}/u.test(rawName)
  let cleaned = rawName.replace(/^[\u{1F1E6}-\u{1F1FF}]{2}\s*/u, '').trim()
  if (hadEmoji) {
    cleaned = cleaned.replace(/^(?:us|hk|tw|jp|sg|kr|de|nl|gb|uk|fr|ru|ca|au)\s*·\s*/i, '').trim()
  }
  return cleaned || rawName.trim()
}

export function parseMistgateNodeMeta(rawName) {
  if (!rawName || typeof rawName !== 'string') {
    return { baseName: '', ipv6: false, relay: null, badges: [] }
  }
  const parts = rawName.split(/\s*·\s*/).map((s) => s.trim()).filter(Boolean)
  const baseParts = []
  let ipv6 = false
  let relay = null
  const badges = []

  for (const part of parts) {
    if (/^ipv6$/i.test(part)) {
      ipv6 = true
      badges.push('IPv6')
      continue
    }
    const relayMatch = part.match(/^(?:经|via)\s+([A-Za-z0-9_-]+)$/i)
    if (relayMatch) {
      relay = relayMatch[1].toUpperCase()
      badges.push(part.startsWith('经') ? `经 ${relay}` : `via ${relay}`)
      continue
    }
    baseParts.push(part)
  }

  return {
    baseName: baseParts.join(' · ') || rawName.trim(),
    ipv6,
    relay,
    badges,
  }
}

const MISTGATE_FLAG_GEO = {
  us: { region: '美国', kind: 'Mistgate 节点', flag: 'us', lat: 37.7749, lon: -122.4194, z: 10, port: 443 },
  hk: { region: '中国香港', kind: 'Mistgate 节点', flag: 'hk', lat: 22.3193, lon: 114.1694, z: 11, port: 443 },
  tw: { region: '中国台湾', kind: 'Mistgate 节点', flag: 'tw', lat: 25.033, lon: 121.5654, z: 11, port: 443 },
  jp: { region: '日本 · 东京', kind: 'Mistgate 节点', flag: 'jp', lat: 35.6762, lon: 139.6503, z: 10, port: 443 },
  sg: { region: '新加坡', kind: 'Mistgate 节点', flag: 'sg', lat: 1.3521, lon: 103.8198, z: 11, port: 443 },
  kr: { region: '韩国 · 首尔', kind: 'Mistgate 节点', flag: 'kr', lat: 37.5665, lon: 126.978, z: 10, port: 443 },
  de: { region: '德国 · 法兰克福', kind: 'Mistgate 节点', flag: 'de', lat: 50.1109, lon: 8.6821, z: 10, port: 443 },
  nl: { region: '荷兰 · 阿姆斯特丹', kind: 'Mistgate 节点', flag: 'nl', lat: 52.3676, lon: 4.9041, z: 10, port: 443 },
  gb: { region: '英国 · 伦敦', kind: 'Mistgate 节点', flag: 'gb', lat: 51.5072, lon: -0.1276, z: 10, port: 443 },
  fr: { region: '法国 · 巴黎', kind: 'Mistgate 节点', flag: 'fr', lat: 48.8566, lon: 2.3522, z: 10, port: 443 },
  ru: { region: '俄罗斯 · 莫斯科', kind: 'Mistgate 节点', flag: 'ru', lat: 55.7558, lon: 37.6173, z: 10, port: 443 },
  ca: { region: '加拿大', kind: 'Mistgate 节点', flag: 'ca', lat: 43.6532, lon: -79.3832, z: 10, port: 443 },
  au: { region: '澳大利亚 · 悉尼', kind: 'Mistgate 节点', flag: 'au', lat: -33.8688, lon: 151.2093, z: 10, port: 443 },
}

function extractFlagCodeFromMistgateName(name) {
  if (!name || typeof name !== 'string') return ''
  const flagMatch = name.match(/[\u{1F1E6}-\u{1F1FF}]{2}/u)
  if (flagMatch) {
    const cps = [...flagMatch[0]].map((c) => c.codePointAt(0) - 0x1f1e6 + 65)
    if (cps.length === 2 && cps.every((n) => n >= 65 && n <= 90)) {
      return String.fromCharCode(...cps).toLowerCase()
    }
  }
  const clean = name.replace(/^[\u{1F1E6}-\u{1F1FF}]{2}\s*/u, '').trim()
  const prefixMatch = clean.match(/^([A-Za-z]{2})(?:\s*·|\s+)/)
  if (prefixMatch) {
    const iso = prefixMatch[1].toLowerCase()
    if (MISTGATE_FLAG_GEO[iso]) return iso
    if (iso === 'uk') return 'gb'
  }
  return ''
}

function findDynamicGeo(node, geoMap) {
  if (!geoMap || typeof geoMap !== 'object' || !node) return null
  if (node.id && geoMap[node.id]) return geoMap[node.id]
  if (node.name) {
    const byName = Object.values(geoMap).find((item) => item && item.name === node.name)
    if (byName) return byName
    if (geoMap[node.name]) return geoMap[node.name]
  }
  return null
}

export function nodePresentation(node, geoMap = null) {
  if (!node || !node.name) return null
  const dynGeo = findDynamicGeo(node, geoMap)
  const meta = parseMistgateNodeMeta(node.name)
  if (presentation[node.name]) {
    return {
      ...presentation[node.name],
      ...(dynGeo
        ? {
            as: dynGeo.as || null,
            owner: dynGeo.owner || null,
            ip: dynGeo.ip || null,
          }
        : {}),
    }
  }
  if (dynGeo) {
    return {
      region: dynGeo.region || [dynGeo.country, dynGeo.city].filter(Boolean).join(' · ') || '',
      kind: dynGeo.kind || '机房 IP',
      flag: (dynGeo.flag || '').toLowerCase(),
      lat: dynGeo.lat ?? null,
      lon: dynGeo.lon ?? null,
      z: dynGeo.z || 10,
      as: dynGeo.as || null,
      owner: dynGeo.owner || null,
      ip: dynGeo.ip || null,
      source: 'nexttrace',
      ipv6: meta.ipv6,
      relay: meta.relay,
      badges: meta.badges,
    }
  }
  if (meta.baseName && meta.baseName !== node.name && presentation[meta.baseName]) {
    return {
      ...presentation[meta.baseName],
      ipv6: meta.ipv6,
      relay: meta.relay,
      badges: meta.badges,
    }
  }
  const flagIso = extractFlagCodeFromMistgateName(node.name)
  if (flagIso && MISTGATE_FLAG_GEO[flagIso]) {
    return {
      ...MISTGATE_FLAG_GEO[flagIso],
      ipv6: meta.ipv6,
      relay: meta.relay,
      badges: meta.badges,
    }
  }
  return null
}

/** 统一获取节点健康与延迟（优先使用手动 TCP 测速结果，与节点页和概览页完全同步） */
export function nodeHealth(node, manualProbes = {}) {
  if (!node) return { label: '未测', cls: '', ms: null, source: '后台 HTTP health' }
  return manualProbes?.[node.id] || backgroundHealth(node)
}

function safeDecodeURIComponent(str) {
  if (!str) return ''
  try {
    return decodeURIComponent(str)
  } catch {
    return str
  }
}

/** 从分享链接中解析节点端口、主机、REALITY 参数与 Hysteria2 参数 */
export function parseNodeLink(link) {
  if (!link || typeof link !== 'string') return null
  const raw = link.trim().replace(/^['"]|['"]$/g, '')
  if (raw.startsWith('vmess://')) {
    try {
      const b64 = raw.replace('vmess://', '').replace(/-/g, '+').replace(/_/g, '/')
      const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4)
      const d = JSON.parse(atob(padded))
      const net = d.net || 'tcp'
      const isTls = d.tls === 'tls' || d.tls === true
      return {
        proto: 'vmess',
        host: d.add || d.host || '',
        port: Number(d.port) || 443,
        sni: d.sni || d.host || d.add || '',
        path: d.path || '/',
        type: net,
        transport: net,
        tls: isTls,
        security: isTls ? 'tls' : 'none',
        reality: false,
        pbk: '',
        sid: '',
        fp: d.fp || '',
        flow: '',
        mode: d.mode || '',
        obfs: '',
        obfsPassword: '',
        name: d.ps || '',
      }
    } catch {
      return null
    }
  }

  if (raw.startsWith('hysteria2://') || raw.startsWith('hy2://')) {
    try {
      const normalized = raw.startsWith('hy2://') ? 'hysteria2://' + raw.slice(6) : raw
      const u = new URL(normalized)
      const q = u.searchParams
      const port = Number(u.port) || 443
      const type = q.get('type') || 'quic'
      const obfs = q.get('obfs') || ''
      const obfsPassword = q.get('obfs-password') || ''
      return {
        proto: 'hysteria2',
        host: u.hostname,
        port,
        sni: q.get('sni') || q.get('peer') || u.hostname || '',
        path: safeDecodeURIComponent(q.get('path') || ''),
        type,
        transport: type,
        tls: true,
        security: 'tls',
        reality: false,
        pbk: '',
        sid: '',
        fp: q.get('fp') || q.get('pinSHA256') || '',
        flow: '',
        mode: '',
        obfs,
        obfsPassword,
        insecure: q.get('insecure') === '1' || q.get('insecure') === 'true',
        name: u.hash ? safeDecodeURIComponent(u.hash.slice(1)) : '',
      }
    } catch {
      const m = raw.match(/@([^:/?#]+)(?::(\d+))?/)
      if (m) {
        return {
          proto: 'hysteria2',
          host: m[1],
          port: Number(m[2]) || 443,
          sni: m[1],
          path: '',
          type: 'quic',
          transport: 'quic',
          tls: true,
          security: 'tls',
          reality: false,
          pbk: '',
          sid: '',
          fp: '',
          flow: '',
          mode: '',
          obfs: '',
          obfsPassword: '',
          name: '',
        }
      }
      return null
    }
  }

  if (raw.startsWith('vless://')) {
    try {
      const u = new URL(raw)
      const q = u.searchParams
      const security = q.get('security') || 'none'
      const type = q.get('type') || 'tcp'
      const pbk = q.get('pbk') || ''
      const sid = q.get('sid') || ''
      const fp = q.get('fp') || ''
      const sni = q.get('sni') || q.get('host') || ''
      const flow = q.get('flow') || ''
      const mode = q.get('mode') || ''
      const reality = security.toLowerCase() === 'reality' || Boolean(pbk)
      const tls = reality || security.toLowerCase() === 'tls'
      return {
        proto: 'vless',
        host: u.hostname,
        port: Number(u.port) || 443,
        sni,
        path: safeDecodeURIComponent(q.get('path') || '/'),
        type,
        transport: type,
        tls,
        security,
        reality,
        pbk,
        sid,
        fp,
        flow,
        mode,
        obfs: '',
        obfsPassword: '',
        name: u.hash ? safeDecodeURIComponent(u.hash.slice(1)) : '',
      }
    } catch {
      const m = raw.match(/@([^:/?#]+):(\d+)/)
      if (m) {
        return {
          proto: 'vless',
          host: m[1],
          port: Number(m[2]) || 443,
          sni: '',
          path: '/',
          type: 'tcp',
          transport: 'tcp',
          tls: false,
          security: 'none',
          reality: false,
          pbk: '',
          sid: '',
          fp: '',
          flow: '',
          mode: '',
          obfs: '',
          obfsPassword: '',
          name: '',
        }
      }
      return null
    }
  }

  if (raw.startsWith('trojan://') || raw.startsWith('ss://')) {
    const proto = raw.split('://')[0].toLowerCase()
    try {
      const u = new URL(raw)
      const q = u.searchParams
      const type = q.get('type') || 'tcp'
      const security = q.get('security') || (proto === 'trojan' ? 'tls' : 'none')
      const pbk = q.get('pbk') || ''
      const reality = security.toLowerCase() === 'reality' || Boolean(pbk)
      const tls = reality || security.toLowerCase() === 'tls' || proto === 'trojan'
      return {
        proto,
        host: u.hostname,
        port: Number(u.port) || 443,
        sni: q.get('sni') || q.get('peer') || q.get('host') || (proto === 'trojan' ? u.hostname : ''),
        path: safeDecodeURIComponent(q.get('path') || '/'),
        type,
        transport: type,
        tls,
        security,
        reality,
        pbk,
        sid: q.get('sid') || '',
        fp: q.get('fp') || '',
        flow: q.get('flow') || '',
        mode: q.get('mode') || '',
        obfs: q.get('obfs') || q.get('plugin') || '',
        obfsPassword: '',
        name: u.hash ? safeDecodeURIComponent(u.hash.slice(1)) : '',
      }
    } catch {
      const m = raw.match(/@([^:/?#]+):(\d+)/)
      if (m) {
        return {
          proto,
          host: m[1],
          port: Number(m[2]) || 443,
          sni: proto === 'trojan' ? m[1] : '',
          path: '/',
          type: 'tcp',
          transport: 'tcp',
          tls: proto === 'trojan',
          security: proto === 'trojan' ? 'tls' : 'none',
          reality: false,
          pbk: '',
          sid: '',
          fp: '',
          flow: '',
          mode: '',
          obfs: '',
          obfsPassword: '',
          name: '',
        }
      }
    }
  }
  return null
}

/**
 * 遍历 config?.content 和 config?.sources（包括 config.dae 和 config.d/10-nodes.dae 等所有 source），
 * 提取每个节点名对应的原始分享链接 rawLink、所在 sourceId、sourcePath，以及 parseNodeLink(rawLink) 解析出的详细连接参数。
 */
export function extractNodesFromConfig(config) {
  if (!config || typeof config !== 'object') return {}
  const map = {}
  const sourcesToScan = []
  if (typeof config.content === 'string' && config.content.trim()) {
    sourcesToScan.push({
      id: config.id || 'config.dae',
      path: config.path || 'config.dae',
      content: config.content,
    })
  }
  if (Array.isArray(config.sources)) {
    for (const s of config.sources) {
      if (s && typeof s.content === 'string' && s.content.trim()) {
        sourcesToScan.push({
          id: s.id || s.path || 'config.dae',
          path: s.path || s.id || 'config.dae',
          content: s.content,
        })
      }
    }
  }

  const NODE_LINK_RE =
    /^(?:['"]([^'"]+)['"]|([a-zA-Z0-9_.一-龥-]+))\s*:\s*['"]((?:vmess|vless|hysteria2|hy2|trojan|ss|tuic|socks5):\/\/[^'"]+)['"]/i

  for (const src of sourcesToScan) {
    const lines = src.content.split(/\r?\n/)
    for (const line of lines) {
      const trimmed = line.trim()
      if (!trimmed || trimmed.startsWith('#')) continue
      const m = trimmed.match(NODE_LINK_RE)
      if (!m) continue
      const nodeName = (m[1] || m[2] || '').trim()
      const rawLink = (m[3] || '').trim()
      if (!nodeName || !rawLink) continue
      const parsed = parseNodeLink(rawLink)
      map[nodeName] = {
        ...(parsed || {}),
        name: nodeName,
        linkName: parsed?.name || '',
        rawLink,
        sourceId: src.id,
        sourcePath: src.path,
        parsed: parsed || null,
      }
    }
  }
  return map
}

// Web Mercator world pixels. Tiles remain 256px at every viewport size.
export function mapTiles(geo, rangeX = 2) {
  if (!geo || typeof geo.lat !== 'number' || typeof geo.lon !== 'number') return []
  const z = geo.z || 10
  const n = 2 ** z
  const lat = Math.max(-85.05112878, Math.min(85.05112878, geo.lat)) * Math.PI / 180
  const x = (geo.lon + 180) / 360 * n
  const y = (1 - Math.asinh(Math.tan(lat)) / Math.PI) / 2 * n
  const tiles = []
  for (let dx = -rangeX; dx <= rangeX; dx++) for (let dy = -1; dy <= 1; dy++) {
    const tx = Math.floor(x) + dx, ty = Math.floor(y) + dy
    if (ty < 0 || ty >= n) continue
    tiles.push({
      key: `${tx}/${ty}`,
      url: `https://tile.openstreetmap.org/${z}/${((tx % n) + n) % n}/${ty}.png`,
      left: (tx - x) * 256,
      top: (ty - y) * 256,
    })
  }
  return tiles
}

/**
 * 后台 HTTP health 状态
 */
export function backgroundHealth(node) {
  const list = (node?.health || []).filter(h => h.purpose === 'data' && h.warmth !== 'cold')
  const latest = list.sort((a, b) => (Date.parse(b.observed_at) || 0) - (Date.parse(a.observed_at) || 0))[0]
  if (!latest) return { label: '未测', cls: '', ms: null, source: '后台 HTTP health' }
  const raw = latest.latency_ms
  const ok = latest.state === 'healthy' && !latest.error && typeof raw === 'number' && Number.isFinite(raw) && raw >= 0
  return {
    label: ok ? '正常' : latest.state === 'unhealthy' ? '超时' : '不可用',
    cls: ok ? 'ok' : 'bad',
    ms: ok ? Math.max(1, Math.round(raw)) : null,
    at: latest.observed_at,
    source: '后台 HTTP health',
  }
}

export const PROBE_PROTOCOLS = [
  { value: 'tcp_connect', label: 'TCP' },
  { value: 'http', label: 'HTTP' },
  { value: 'udp', label: 'UDP' },
  { value: 'dns', label: 'DNS' },
]

export function probeProtocolLabel(kind = 'tcp_connect') {
  const hit = PROBE_PROTOCOLS.find((p) => p.value === kind)
  if (hit) return hit.label
  const raw = String(kind || '').trim()
  return raw ? raw.toUpperCase() : 'TCP'
}

export function buildProbeOptions(kind = 'tcp_connect') {
  const normalized = PROBE_PROTOCOLS.some((p) => p.value === kind) ? kind : 'tcp_connect'
  return {
    kind: normalized,
    transport: normalized === 'udp' ? ['udp'] : ['tcp'],
  }
}

/**
 * 手动 probes job 结果
 */
export function probeResults(operation, nodeIds, options = {}) {
  const kind = options?.kind || operation?.result?.kind || operation?.kind || 'tcp_connect'
  const protoLabel = probeProtocolLabel(kind)
  const succeeded = operation?.status === 'succeeded'
  const rows = operation?.result?.results || []
  const idOf = (r) => r?.member_id || r?.node_id || r?.resolved_leaf_node_id || r?.target?.node_id || null

  return Object.fromEntries(nodeIds.map(id => {
    const row = rows.find(r => idOf(r) === id) || (nodeIds.length === 1 && rows.length === 1 ? rows[0] : null)
    const failed =
      !succeeded ||
      !!row?.error ||
      ['failed', 'cancelled', 'unhealthy', 'unavailable'].includes(row?.status || row?.state)
    const raw = row?.latency_ms
    const usable = typeof raw === 'number' && Number.isFinite(raw) && raw >= 0
    const ms = !failed && usable ? Math.max(1, Math.round(raw)) : null
    return [
      id,
      {
        ms,
        cls: failed ? 'bad' : ms == null ? '' : 'ok',
        label: failed
          ? operation?.status === 'cancelled'
            ? '已取消'
            : '失败'
          : ms == null
            ? '暂无数据'
            : '完成',
        kind,
        protocol: protoLabel,
        source: `手动 ${protoLabel} 测速`,
        at: operation?.finished_at || new Date().toISOString(),
      },
    ]
  }))
}
