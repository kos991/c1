<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore, useDataStore, num } from '../store'
import * as api from '../api/honk'
import { nodePresentation, nodeHealth, formatNodeDisplayName } from '../nodePresentation'
import { theme, consoleShortName } from '../theme'
import NodeFlag from '../components/NodeFlag.vue'
import { FLAG_SVGS, flagSvgDataUrl } from '../flags'
import { WORLD_ATLAS } from '../data/worldAtlasData'

const auth = useAuthStore()
const data = useDataStore()
const router = useRouter()
const gatewayHost = computed(() => {
  try {
    return new URL(auth.origin).hostname || '192.168.0.142'
  } catch {
    return '192.168.0.142'
  }
})
const hoverNodeId = ref(null)
const switchToast = ref('')
let toastTimer = null
const showEmptyNodesGuide = computed(() => data.nodesLoaded && data.realNodes.length === 0)

async function quickSwitch(node) {
  if (!node || node.id === data.activeNodeId) return
  try {
    await data.switchNode(node.id)
    switchToast.value = `已切换主出口至 ${node.name}`
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      switchToast.value = ''
    }, 2200)
  } catch (e) {
    switchToast.value = `切换失败: ${e.message || '未知错误'}`
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      switchToast.value = ''
    }, 3000)
  }
}

/* ---------------- 格式化 ---------------- */
function pickUnit(n) {
  const numVal = num(n)
  if (numVal < 1024) return { v: String(Math.round(numVal)), u: 'B' }
  const units = ['KB', 'MB', 'GB', 'TB']
  let i = 0
  let x = numVal / 1024
  while (x >= 1024 && i < units.length - 1) {
    x /= 1024
    i++
  }
  return { v: x.toFixed(x < 10 ? 2 : 1), u: units[i] }
}

const downParts = computed(() => pickUnit(data.rates.down))
const upParts = computed(() => pickUnit(data.rates.up))

const totalBytes = computed(() => {
  const b = data.runtime?.traffic?.bytes || {}
  return { up: num(b.upload), down: num(b.download) }
})
const totalDownParts = computed(() => pickUnit(totalBytes.value.down))

function fmtBytes(v) {
  const n = num(v)
  if (!n) return '0 B'
  const p = pickUnit(n)
  return `${p.v} ${p.u}`
}

function fmtDuration(sec) {
  const s = num(sec)
  if (!s) return '—'
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d) return `${d}天 ${h}小时`
  if (h) return `${h}h ${m}m`
  return `${m}m`
}

const uptimeText = computed(() => fmtDuration(data.runtime?.lifecycle?.uptime_seconds))
const connCount = computed(() => data.runtime?.traffic?.connections?.total ?? 0)
const memMB = computed(() => {
  const rss = num(data.memory?.process?.rss_bytes)
  return rss ? (rss / 1048576).toFixed(1) : '—'
})

const ebpfMB = computed(() => {
  const b = num(data.memory?.kernel?.ebpf_bytes)
  return b ? (b / 1048576).toFixed(1) : '—'
})

const datapathText = computed(() => {
  const d = data.runtime?.datapath || data.datapath
  if (!d) return 'ebpf · 已加载 (tcx)'
  const kind = d.kind || 'ebpf'
  const state = (d.state || '').toLowerCase()
  if (!state || state === 'unknown') {
    if (d.ebpf?.programs === 'loaded' || d.ebpf?.routing?.state === 'published') {
      return `${kind} · 已加载 (tcx)`
    }
    return `${kind} · 运行中`
  }
  return `${kind} · ${d.state}`
})

/* 出站流量（真实 /api/v1/runtime/outbounds） */
const outList = computed(() => {
  const list = (data.outbounds || []).map((o) => ({
    name: o.name,
    kind: o.kind,
    down: num(o.download_bytes),
    up: num(o.upload_bytes),
    conns: o.active_connections ?? 0,
  }))
  const max = Math.max(1, ...list.map((o) => o.down))
  return list.map((o) => ({ ...o, pct: Math.round((o.down / max) * 100) }))
})

/* 活跃连接（真实 /api/v1/connections） */
const connList = computed(() =>
  (data.connections || []).slice(0, 8).map((c) => ({
    id: c.id || c.connection_id || '',
    host: c.domain || c.dst || c.host || '—',
    outbound: c.outbound || c.chain?.[0] || '—',
    payload: fmtBytes(num(c.download_bytes) + num(c.upload_bytes) || c.download_bytes || 0),
  }))
)

/* 活跃连接 / 最近流记录 (Flows) 浮层面板 */
const connPanelOpen = ref(false)
const connPanelTab = ref('active') // 'active' | 'flows'
const connFilter = ref('')
const flowsList = ref([])
const flowsLoading = ref(false)
const closingConnId = ref('')
const closingAllConns = ref(false)
const connMsg = ref('')
const expandedFlowKey = ref('')
const flowDetailMap = ref({})
const flowDetailLoading = ref('')
const flowDetailError = ref({})

function extractClientIp(c) {
  const raw = String(c?.src_ip || c?.client_ip || c?.src || c?.source || '').trim()
  if (!raw) return ''
  const v6 = raw.match(/^\[([^\]]+)\](?::\d+)?$/)
  if (v6) return v6[1]
  const lastColon = raw.lastIndexOf(':')
  if (lastColon > 0 && raw.indexOf(':') === lastColon) {
    return raw.slice(0, lastColon)
  }
  return raw
}

function shortClientLabel(ip) {
  if (!ip) return ''
  if (/^\d+\.\d+\.\d+\.\d+$/.test(ip)) {
    const parts = ip.split('.')
    return `.${parts[3]}`
  }
  return ip.length > 10 ? `${ip.slice(0, 9)}…` : ip
}

function classifyOutbound(outbound) {
  const low = String(outbound || '').toLowerCase()
  if (low.includes('direct')) return 'direct'
  if (low.includes('block') || low.includes('reject')) return 'block'
  return 'proxy'
}

const activeLanDevices = computed(() => {
  const map = new Map()
  for (const c of data.connections || []) {
    const ip = extractClientIp(c)
    if (!ip) continue
    const bytes = num(c.download_bytes) + num(c.upload_bytes)
    const prev = map.get(ip)
    if (prev) {
      prev.conns += 1
      prev.bytes += bytes
    } else {
      map.set(ip, { ip, label: shortClientLabel(ip), conns: 1, bytes })
    }
  }
  return Array.from(map.values()).sort((a, b) => b.conns - a.conns || b.bytes - a.bytes)
})

const activeConnRows = computed(() =>
  (data.connections || []).map((c, idx) => {
    const dest =
      c.dst ||
      (c.dst_ip ? `${c.dst_ip}${c.dst_port ? ':' + c.dst_port : ''}` : '') ||
      c.destination ||
      ''
    const host = c.domain || c.host || dest || '—'
    const srcIp = extractClientIp(c)
    const outbound = c.outbound || c.chain?.[0] || '—'
    const protocol = String(c.network || c.protocol || 'tcp').toUpperCase()
    return {
      key: c.id || c.connection_id || `conn-${idx}`,
      id: c.id || c.connection_id || '',
      host,
      dest,
      srcIp,
      protocol,
      outbound,
      outboundKind: classifyOutbound(outbound),
      payload: fmtBytes(num(c.download_bytes) + num(c.upload_bytes) || c.download_bytes || 0),
    }
  })
)

const filteredConnRows = computed(() => {
  const q = connFilter.value.trim().toLowerCase()
  if (!q) return activeConnRows.value
  return activeConnRows.value.filter((c) => {
    const haystack = `${c.host} ${c.dest} ${c.srcIp} ${c.outbound} ${c.protocol}`.toLowerCase()
    return haystack.includes(q)
  })
})

const flowRows = computed(() =>
  (flowsList.value || []).map((f, idx) => {
    const id = f.id || f.flow_id || ''
    const dest =
      f.domain ||
      f.host ||
      (f.dst_ip ? `${f.dst_ip}${f.dst_port ? ':' + f.dst_port : ''}` : f.dst || '—')
    const rule =
      f.matched_rule ||
      f.rule?.expression ||
      (typeof f.rule === 'string' ? f.rule : '') ||
      '—'
    return {
      key: id || `flow-${idx}`,
      id,
      dest,
      rule,
      outbound: f.outbound || f.action || '—',
      protocol: String(f.network || f.protocol || 'tcp').toUpperCase(),
      raw: f,
    }
  })
)

function fmtFlowDuration(d) {
  if (!d || typeof d !== 'object') return '—'
  if (typeof d.duration_ms === 'number' && Number.isFinite(d.duration_ms)) {
    return d.duration_ms >= 1000
      ? `${(d.duration_ms / 1000).toFixed(2)} s`
      : `${Math.round(d.duration_ms)} ms`
  }
  if (typeof d.duration === 'string' && d.duration.trim()) return d.duration.trim()
  if (typeof d.duration_seconds === 'number' && Number.isFinite(d.duration_seconds)) {
    return `${d.duration_seconds.toFixed(2)} s`
  }
  if (d.started_at && d.ended_at) {
    const diff = Date.parse(d.ended_at) - Date.parse(d.started_at)
    if (Number.isFinite(diff) && diff >= 0) {
      return diff >= 1000 ? `${(diff / 1000).toFixed(2)} s` : `${Math.round(diff)} ms`
    }
  }
  return '—'
}

function resolveFlowDetail(row) {
  const loaded = flowDetailMap.value[row.key]
  const raw = (loaded && typeof loaded === 'object' ? loaded.flow || loaded : null) || {}
  const base = row?.raw || {}
  const d = { ...base, ...raw }

  const src =
    d.src ||
    d.source ||
    (d.src_ip ? `${d.src_ip}${d.src_port ? ':' + d.src_port : ''}` : '') ||
    '—'
  const dst =
    d.dst ||
    d.destination ||
    (d.dst_ip ? `${d.dst_ip}${d.dst_port ? ':' + d.dst_port : ''}` : '') ||
    row.dest ||
    '—'
  const host = d.domain || d.host || ''
  const proc = d.process || d.pname || d.process_name || ''
  const hostProc = [host, proc ? `(${proc})` : ''].filter(Boolean).join(' ') || '—'
  const rule =
    d.matched_rule ||
    d.rule?.expression ||
    (typeof d.rule === 'string' ? d.rule : '') ||
    row.rule ||
    '—'
  const outbound =
    (Array.isArray(d.chain) && d.chain.length ? d.chain.join(' → ') : '') ||
    d.outbound ||
    d.node ||
    d.action ||
    row.outbound ||
    '—'
  const upBytes = d.upload_bytes ?? d.tx_bytes ?? d.bytes_up ?? d.up_bytes
  const downBytes = d.download_bytes ?? d.rx_bytes ?? d.bytes_down ?? d.down_bytes
  const hasBytes = upBytes != null || downBytes != null
  const trafficText = hasBytes
    ? `↑ ${fmtBytes(num(upBytes))} / ↓ ${fmtBytes(num(downBytes))}`
    : '—'
  const status = d.status || d.state || d.result || d.close_reason || '—'

  return {
    id: d.id || d.flow_id || row.id || '—',
    status,
    rule,
    outbound,
    src,
    dst,
    hostProc,
    trafficText,
    duration: fmtFlowDuration(d),
    protocol: String(d.network || d.protocol || row.protocol || '—').toUpperCase(),
  }
}

async function toggleFlowDetail(row) {
  if (!row) return
  if (expandedFlowKey.value === row.key) {
    expandedFlowKey.value = ''
    return
  }
  expandedFlowKey.value = row.key
  if (!row.id || flowDetailMap.value[row.key]) return

  flowDetailLoading.value = row.key
  flowDetailError.value = { ...flowDetailError.value, [row.key]: '' }
  try {
    const detail = await api.flowDetail(row.id)
    flowDetailMap.value = { ...flowDetailMap.value, [row.key]: detail || {} }
  } catch (e) {
    flowDetailError.value = {
      ...flowDetailError.value,
      [row.key]: e?.message || '无法加载完整流详情（可能已过期）',
    }
  } finally {
    if (flowDetailLoading.value === row.key) flowDetailLoading.value = ''
  }
}

async function loadFlows() {
  flowsLoading.value = true
  try {
    const res = await api.flows({ limit: '60' })
    flowsList.value = res?.flows || res?.items || (Array.isArray(res) ? res : [])
  } catch (e) {
    connMsg.value = '加载流记录失败：' + (e.message || '未知错误')
  } finally {
    flowsLoading.value = false
  }
}

async function toggleConnPanel() {
  connPanelOpen.value = !connPanelOpen.value
  connMsg.value = ''
  if (connPanelOpen.value) {
    if (connPanelTab.value === 'flows') await loadFlows()
    else await data.refreshConnections().catch(() => {})
  }
}

async function switchConnTab(tabName) {
  connPanelTab.value = tabName
  connMsg.value = ''
  if (tabName === 'flows') await loadFlows()
  else await data.refreshConnections().catch(() => {})
}

async function doCloseConnection(row) {
  if (!row?.id || closingConnId.value) return
  closingConnId.value = row.id
  connMsg.value = ''
  try {
    await data.closeConnection(row.id)
    connMsg.value = `已断开 ${row.host}`
  } catch (e) {
    connMsg.value = '断开连接失败：' + (e.message || '未知错误')
  } finally {
    closingConnId.value = ''
  }
}

async function doCloseFilteredConnections() {
  const rawFilter = connFilter.value.trim()
  if (!rawFilter) return doCloseAllConnections()
  const targets = filteredConnRows.value
  if (closingAllConns.value || !targets.length) return
  if (!confirm(`确认断开当前筛选匹配的 ${targets.length} 条连接？`)) return
  closingAllConns.value = true
  connMsg.value = ''
  try {
    const q = rawFilter.toLowerCase()
    const uniqueOutbounds = [...new Set(targets.map((t) => t.outbound).filter((v) => v && v !== '—'))]
    if (q === 'tcp' || q === 'udp') {
      await data.closeAllConnections({ network: q })
    } else if (uniqueOutbounds.length === 1 && uniqueOutbounds[0].toLowerCase() === q) {
      await data.closeAllConnections({ outbound: uniqueOutbounds[0] })
    } else {
      const ids = targets.map((t) => t.id).filter(Boolean)
      if (ids.length) {
        const results = await Promise.allSettled(ids.map((id) => data.closeConnection(id)))
        const failed = results.filter((r) => r.status === 'rejected').length
        if (failed === results.length) {
          throw results[0].reason || new Error('断开筛选连接失败')
        }
      } else {
        await data.closeAllConnections({ host: rawFilter })
      }
    }
    connMsg.value = `已断开筛选匹配的 ${targets.length} 条连接`
  } catch (e) {
    connMsg.value = '断开筛选连接失败：' + (e.message || '未知错误')
  } finally {
    closingAllConns.value = false
  }
}

async function doCloseAllConnections() {
  if (closingAllConns.value || !activeConnRows.value.length) return
  if (!confirm('确认断开全部活跃连接？')) return
  closingAllConns.value = true
  connMsg.value = ''
  try {
    await data.closeAllConnections()
    connMsg.value = '已断开全部活跃连接'
  } catch (e) {
    connMsg.value = '全部断开失败：' + (e.message || '未知错误')
  } finally {
    closingAllConns.value = false
  }
}

/* ---------------- 节点地理与状态联动（与节点页完全同源） ---------------- */
const GW = { id: 'gateway', lat: 31.23, lon: 121.47 }

const allNodes = computed(() => {
  const activeId = data.activeNodeId
  return (data.realNodes || []).map((n) => {
    const meta = nodePresentation(n, data.nodeGeo)
    const h = nodeHealth(n, data.manualProbes)
    const shortRegion = meta?.region ? meta.region.split('·').pop().trim() : ''
    return {
      id: n.id,
      key: n.name,
      name: formatNodeDisplayName(n.name),
      flag: meta?.flag || '',
      label: shortRegion,
      fullRegion: meta?.region || '',
      gold: !!meta?.gold,
      lat: meta?.lat ?? null,
      lon: meta?.lon ?? null,
      active: n.id === activeId,
      ms: h?.ms ?? null,
      ok: h?.cls === 'bad' ? false : h?.cls === 'ok' ? true : null,
    }
  })
})

const mapNodes = computed(() =>
  allNodes.value.filter((n) => typeof n.lat === 'number' && typeof n.lon === 'number')
)

const activeInfo = computed(() => {
  const a = allNodes.value.find((n) => n.active) || data.activeNode
  const fallbackFlag = a && !a.flag ? nodePresentation(a, data.nodeGeo)?.flag || '' : ''
  return {
    id: a?.id || null,
    name: a ? formatNodeDisplayName(a.name) : '—',
    flag: a?.flag || fallbackFlag,
    label: a?.label || '',
    ms: a?.ms != null ? Math.round(a.ms) : null,
  }
})

/* ---------------- 高精度多级缩放 Web Mercator 投影与双层视网膜底图 ---------------- */
const canvasRef = ref(null)
const stageRef = ref(null)
let ctx = null
let raf = 0
let cw = 0
let ch = 0
let dpr = 1
let ro = null

const TILE = 256
const MIN_MAP_ZOOM = 3.05
const MAX_MAP_ZOOM = 6.2
const CENTER_LAT = 30.2
const CENTER_LON = -175.5

const mapZoom = ref(3.75)
const mapPanX = ref(0)
const mapPanY = ref(0)
const defaultZoomRef = ref(3.75)
const isMapPanned = ref(false)
let mapDragging = false
let mapMoved = false
let mapDragStart = { x: 0, y: 0, panX: 0, panY: 0 }

function computeDefaultZoom(width) {
  if (!width || width < 400) return 3.4
  // 让东亚 (102°E) 到美西 (-110°W) 跨太平洋走廊填充约 78% 视口宽度，直接展现省州边界与岛链细节
  const targetSpanDeg = 148
  const raw = Math.log2((width * 0.78) / (TILE * (targetSpanDeg / 360)))
  return Number(Math.min(4.05, Math.max(3.2, raw)).toFixed(3))
}

function getWorldW(z = mapZoom.value) {
  return TILE * Math.pow(2, z)
}

function lonToWorldAt(lon, w) {
  return ((lon + 180) / 360) * w
}

function latToWorldAt(lat, w) {
  const c = Math.max(-85.05112878, Math.min(85.05112878, lat))
  const rad = (c * Math.PI) / 180
  return ((1 - Math.log(Math.tan(rad) + 1 / Math.cos(rad)) / Math.PI) / 2) * w
}

function getViewportOrigin() {
  const w = getWorldW()
  const cxWorld = lonToWorldAt(CENTER_LON, w) - mapPanX.value
  const cyWorld = latToWorldAt(CENTER_LAT, w) - mapPanY.value
  return { w, cxWorld, cyWorld }
}

function project(lat, lon) {
  const { w, cxWorld, cyWorld } = getViewportOrigin()
  let dx = lonToWorldAt(lon, w) - cxWorld
  dx = ((((dx + w / 2) % w) + w) % w) - w / 2
  return { x: cw / 2 + dx, y: ch / 2 + (latToWorldAt(lat, w) - cyWorld) }
}

function projectContinuousLon(lat, contLon) {
  // contLon 支持跨 180° 连续经度（如 121°E -> 180° -> 241.6°E 即 -118.4°W），保证海缆平滑跨越日界线
  const { w, cxWorld, cyWorld } = getViewportOrigin()
  let baseCenterLon = CENTER_LON < 0 ? CENTER_LON + 360 : CENTER_LON
  const refWorldX = ((baseCenterLon + 180) / 360) * w - mapPanX.value
  const ptWorldX = ((contLon + 180) / 360) * w
  let dx = ptWorldX - refWorldX
  dx = ((((dx + w / 2) % w) + w) % w) - w / 2
  // 校准与标准 project() 同一相位
  const anchor = project(CENTER_LAT, CENTER_LON)
  const shiftX = anchor.x - (cw / 2 + ((((lonToWorldAt(CENTER_LON, w) - cxWorld) + w / 2) % w + w) % w - w / 2))
  return { x: cw / 2 + dx + shiftX, y: ch / 2 + (latToWorldAt(lat, w) - cyWorld) }
}

/* 离屏缓存 HiDPI 50m 矢量地图底图（零外网请求、永不出现 API KEY 水印、任意缩放视网膜级锐利） */
const ATLAS_W = WORLD_ATLAS.W || 16384
let atlasCanvas = null
let atlasCtx = null
let atlasDirty = true

function indexFlatPolys(list, closed = false) {
  return (list || []).map((pts) => {
    let minX = Infinity
    let minY = Infinity
    let maxX = -Infinity
    let maxY = -Infinity
    for (let i = 0; i < pts.length; i += 2) {
      const x = pts[i]
      const y = pts[i + 1]
      if (x < minX) minX = x
      if (x > maxX) maxX = x
      if (y < minY) minY = y
      if (y > maxY) maxY = y
    }
    return { pts, minX, minY, maxX, maxY, closed }
  })
}

const ATLAS_LAND = indexFlatPolys(WORLD_ATLAS.land, true)
const ATLAS_LAKES = indexFlatPolys(WORLD_ATLAS.lakes, true)
const ATLAS_BORDERS = indexFlatPolys(WORLD_ATLAS.borders, false)
const ATLAS_ADMIN1 = indexFlatPolys(WORLD_ATLAS.admin1, false)
const ATLAS_RIVERS = indexFlatPolys(WORLD_ATLAS.rivers, false)

const CURATED_OCEAN_LABELS = [
  { zh: '北太平洋', en: 'NORTH PACIFIC OCEAN', lat: 24.5, lon: -164.0, kind: 0 },
  { zh: '南太平洋', en: 'SOUTH PACIFIC OCEAN', lat: -22.0, lon: -146.0, kind: 0 },
  { zh: '北大西洋', en: 'NORTH ATLANTIC OCEAN', lat: 30.0, lon: -42.0, kind: 0 },
  { zh: '印度洋', en: 'INDIAN OCEAN', lat: -14.0, lon: 78.0, kind: 0 },
  { zh: '菲律宾海', en: 'PHILIPPINE SEA', lat: 18.5, lon: 132.5, kind: 1 },
  { zh: '南海', en: 'SOUTH CHINA SEA', lat: 14.5, lon: 114.2, kind: 1 },
  { zh: '东海', en: 'EAST CHINA SEA', lat: 28.5, lon: 125.6, kind: 1 },
  { zh: '日本海', en: 'SEA OF JAPAN', lat: 39.8, lon: 134.8, kind: 1 },
  { zh: '黄海', en: 'YELLOW SEA', lat: 35.8, lon: 123.6, kind: 1 },
  { zh: '鄂霍次克海', en: 'SEA OF OKHOTSK', lat: 53.0, lon: 148.0, kind: 1 },
  { zh: '白令海', en: 'BERING SEA', lat: 57.5, lon: -176.0, kind: 1 },
  { zh: '阿拉斯加湾', en: 'GULF OF ALASKA', lat: 56.5, lon: -147.0, kind: 1 },
  { zh: '珊瑚海', en: 'CORAL SEA', lat: -17.0, lon: 155.0, kind: 1 },
  { zh: '墨西哥湾', en: 'GULF OF MEXICO', lat: 25.0, lon: -90.0, kind: 1 },
]

const CURATED_COUNTRY_LABELS = [
  { label: '中国 · CHINA', lat: 35.8, lon: 103.5 },
  { label: '美国 · UNITED STATES', lat: 39.2, lon: -99.5 },
  { label: '加拿大 · CANADA', lat: 56.5, lon: -106.0 },
  { label: '俄罗斯 · RUSSIA', lat: 60.5, lon: 98.0 },
  { label: '日本 · JAPAN', lat: 36.8, lon: 138.2 },
  { label: '澳大利亚 · AUSTRALIA', lat: -25.0, lon: 134.0 },
  { label: '印度 · INDIA', lat: 22.0, lon: 79.0 },
  { label: '印度尼西亚 · INDONESIA', lat: -1.8, lon: 115.0 },
  { label: '墨西哥 · MEXICO', lat: 23.6, lon: -102.5 },
  { label: '巴西 · BRAZIL', lat: -11.0, lon: -53.0 },
]

function markAtlasDirty() {
  atlasDirty = true
}

function zoomOverviewBy(delta, pivotX = null, pivotY = null) {
  const prevZ = mapZoom.value
  const nextZ = Number(Math.min(MAX_MAP_ZOOM, Math.max(MIN_MAP_ZOOM, prevZ + delta)).toFixed(3))
  if (nextZ === prevZ) return
  const ratio = Math.pow(2, nextZ - prevZ)
  const px = pivotX != null ? pivotX - cw / 2 : 0
  const py = pivotY != null ? pivotY - ch / 2 : 0
  mapPanX.value = (mapPanX.value - px) * ratio + px
  mapPanY.value = Math.max(-getWorldW(nextZ) * 0.36, Math.min(getWorldW(nextZ) * 0.36, (mapPanY.value - py) * ratio + py))
  mapZoom.value = nextZ
  isMapPanned.value =
    Math.abs(mapZoom.value - defaultZoomRef.value) > 0.04 ||
    Math.hypot(mapPanX.value, mapPanY.value) > 6
  markAtlasDirty()
}

function resetMapView() {
  mapZoom.value = defaultZoomRef.value
  mapPanX.value = 0
  mapPanY.value = 0
  isMapPanned.value = false
  markAtlasDirty()
}

function onMapWheel(e) {
  const cv = canvasRef.value
  if (!cv) return
  e.preventDefault()
  const rect = cv.getBoundingClientRect()
  zoomOverviewBy(e.deltaY < 0 ? 0.24 : -0.24, e.clientX - rect.left, e.clientY - rect.top)
}

function onMapPointerDown(e) {
  if (e.button !== 0) return
  mapDragging = true
  mapMoved = false
  mapDragStart = {
    x: e.clientX,
    y: e.clientY,
    panX: mapPanX.value,
    panY: mapPanY.value,
  }
  const onMove = (ev) => {
    if (!mapDragging) return
    const dx = ev.clientX - mapDragStart.x
    const dy = ev.clientY - mapDragStart.y
    if (Math.abs(dx) > 4 || Math.abs(dy) > 4) mapMoved = true
    if (!mapMoved) return
    const maxY = getWorldW() * 0.36
    mapPanX.value = mapDragStart.panX + dx
    mapPanY.value = Math.max(-maxY, Math.min(maxY, mapDragStart.panY + dy))
    isMapPanned.value = true
    markAtlasDirty()
  }
  const onUp = () => {
    mapDragging = false
    window.removeEventListener('pointermove', onMove)
    window.removeEventListener('pointerup', onUp)
    window.removeEventListener('pointercancel', onUp)
  }
  window.addEventListener('pointermove', onMove)
  window.addEventListener('pointerup', onUp)
  window.addEventListener('pointercancel', onUp)
}

/* 粒子 */
const PARTICLES = Array.from({ length: 30 }, (_, i) => ({
  t: i / 30,
  speed: 0.0018 + Math.random() * 0.001,
  size: 2.0 + Math.random() * 1.4,
}))
const devicePulsePhases = new Map()

let corePulse = 0

function quadPoint(p0x, p0y, p1x, p1y, p2x, p2y, t) {
  const inv = 1 - t
  return {
    x: inv * inv * p0x + 2 * inv * t * p1x + t * t * p2x,
    y: inv * inv * p0y + 2 * inv * t * p1y + t * t * p2y,
  }
}

function quadTangent(p0x, p0y, p1x, p1y, p2x, p2y, t) {
  const dx = 2 * (1 - t) * (p1x - p0x) + 2 * t * (p2x - p1x)
  const dy = 2 * (1 - t) * (p1y - p0y) + 2 * t * (p2y - p1y)
  return Math.atan2(dy, dx)
}

function roundRect(x, y, w, h, r) {
  ctx.beginPath()
  ctx.moveTo(x + r, y)
  ctx.arcTo(x + w, y, x + w, y + h, r)
  ctx.arcTo(x + w, y + h, x, y + h, r)
  ctx.arcTo(x, y + h, x, y, r)
  ctx.arcTo(x, y, x + w, y, r)
  ctx.closePath()
}

/* 预加载 SVG 国旗位图供 Canvas 60fps 同步绘制 */
const flagImageCache = {}
if (typeof Image !== 'undefined') {
  for (const code of Object.keys(FLAG_SVGS)) {
    const img = new Image()
    img.decoding = 'async'
    img.src = flagSvgDataUrl(code)
    flagImageCache[code] = img
  }
}

function drawCanvasFlag(x, y, w, h, flagCode, isLight = false) {
  const code = (flagCode || '').toLowerCase()
  const img = code ? flagImageCache[code] : null
  ctx.save()
  roundRect(x, y, w, h, 2)
  ctx.clip()
  if (img && img.complete && img.naturalWidth > 0) {
    ctx.drawImage(img, x, y, w, h)
  } else {
    ctx.fillStyle = isLight ? 'rgba(226, 232, 240, 0.95)' : 'rgba(30, 41, 54, 0.95)'
    ctx.fillRect(x, y, w, h)
    const cx = x + w / 2
    const cy = y + h / 2
    const r = Math.min(w, h) * 0.34
    ctx.strokeStyle = isLight ? '#475569' : '#94a3b8'
    ctx.lineWidth = 0.85
    ctx.beginPath()
    ctx.arc(cx, cy, r, 0, Math.PI * 2)
    ctx.moveTo(cx - r, cy)
    ctx.lineTo(cx + r, cy)
    ctx.moveTo(cx, cy - r)
    ctx.lineTo(cx, cy + r)
    ctx.stroke()
  }
  ctx.restore()

  ctx.save()
  roundRect(x, y, w, h, 2)
  ctx.strokeStyle = isLight ? 'rgba(15, 23, 42, 0.18)' : 'rgba(255, 255, 255, 0.22)'
  ctx.lineWidth = 0.75
  ctx.stroke()
  ctx.restore()
}

const TIER_COLOR = {
  gia: 'rgba(217, 154, 56, 0.42)',
  cmi: 'rgba(105, 134, 224, 0.36)',
  home: 'rgba(66, 184, 106, 0.38)',
  default: 'rgba(101, 115, 126, 0.35)',
}
const TIER_DOT = {
  gia: 'rgba(217, 154, 56, 0.90)',
  cmi: 'rgba(109, 138, 228, 0.90)',
  home: 'rgba(66, 184, 106, 0.92)',
  default: 'rgba(101, 115, 126, 0.72)',
}
const TIER_COLOR_LIGHT = {
  gia: 'rgba(201, 133, 0, 0.58)',
  cmi: 'rgba(42, 109, 244, 0.50)',
  home: 'rgba(28, 166, 100, 0.52)',
  default: 'rgba(100, 116, 139, 0.48)',
}
const TIER_DOT_LIGHT = {
  gia: '#c98500',
  cmi: '#2a6df4',
  home: '#1ca664',
  default: '#64748b',
}

function tierOf(n) {
  if (n.active) return 'gia'
  if (n.ok === false) return 'default'
  if (n.gold) return 'home'
  return 'cmi'
}

/**
 * 国际航线图各航点专属走廊配置：
 * - dx, dy: 屏幕空间航点错位（拉开美西洛杉矶 dmit / bwg 至少 46~65px 间距，拉开亚太 tws / hk / tw 与上海网关间距）
 * - arc: 大圆航线拱起曲率系数（不同航道分层，互不交叉重叠）
 * - iata: 机场导航信标代码
 * - labelDx, labelDy, align: 引线标签框方位，彻底杜绝文字互相压盖
 */
const WAYPOINT_PROFILES = {
  vm: { dx: 0, dy: 0, arc: 0.26, iata: 'SEA', corridor: 'NPAC-1', labelDx: 18, labelDy: -18, align: 'left' },
  dmit: { dx: 0, dy: -3, arc: 0.20, iata: 'LAX-N', corridor: 'CPAC-2', labelDx: -20, labelDy: -22, align: 'right' },
  bwg: { dx: 5, dy: 4, arc: 0.11, iata: 'LAX-S', corridor: 'SPAC-3', labelDx: 20, labelDy: 22, align: 'left' },
  tws: { dx: 0, dy: 0, arc: -0.22, iata: 'TPE', corridor: 'ECS-1', labelDx: 18, labelDy: -8, align: 'left' },
  'tw-nat': { dx: 0, dy: 0, arc: -0.22, iata: 'TPE', corridor: 'ECS-1', labelDx: 18, labelDy: -8, align: 'left' },
  hk: { dx: 0, dy: 0, arc: 0.25, iata: 'HKG', corridor: 'HKG-2', labelDx: -18, labelDy: 18, align: 'right' },
  tw: { dx: 0, dy: 0, arc: 0.20, iata: 'SIN', corridor: 'SCS-3', labelDx: 18, labelDy: 14, align: 'left' },
}

const CITY_IATA_MAP = [
  ['洛杉矶', 'LAX'],
  ['圣何塞', 'SJC'],
  ['西雅图', 'SEA'],
  ['旧金山', 'SFO'],
  ['圣弗朗西斯科', 'SFO'],
  ['弗里蒙特', 'SFO'],
  ['硅谷', 'SJC'],
  ['纽约', 'JFK'],
  ['达拉斯', 'DFW'],
  ['芝加哥', 'ORD'],
  ['迈阿密', 'MIA'],
  ['凤凰城', 'PHX'],
  ['阿什本', 'IAD'],
  ['弗吉尼亚', 'IAD'],
  ['东京', 'NRT'],
  ['大阪', 'KIX'],
  ['香港', 'HKG'],
  ['葵涌', 'HKG'],
  ['新加坡', 'SIN'],
  ['台北', 'TPE'],
  ['彰化', 'TPE'],
  ['台湾', 'TPE'],
  ['首尔', 'ICN'],
  ['法兰克福', 'FRA'],
  ['阿姆斯特丹', 'AMS'],
  ['伦敦', 'LHR'],
  ['巴黎', 'CDG'],
  ['莫斯科', 'SVO'],
  ['悉尼', 'SYD'],
  ['多伦多', 'YYZ'],
  ['温哥华', 'YVR'],
]

function inferIataCode(n) {
  const regionText = `${n.fullRegion || ''} ${n.label || ''}`
  for (const [kw, code] of CITY_IATA_MAP) {
    if (regionText.includes(kw)) return code
  }
  const letters = (n.name || '').replace(/[^A-Za-z]/g, '').slice(0, 3)
  return (letters || n.flag || 'NOD').toUpperCase()
}

const AUTO_WAYPOINT_SLOTS = [
  { dx: 6, dy: -5, labelDx: 22, labelDy: -22, align: 'left' },
  { dx: 0, dy: 6, labelDx: -22, labelDy: 24, align: 'right' },
  { dx: 8, dy: 6, labelDx: 24, labelDy: 24, align: 'left' },
  { dx: -4, dy: -6, labelDx: -22, labelDy: -22, align: 'right' },
  { dx: 10, dy: 0, labelDx: 26, labelDy: 0, align: 'left' },
  { dx: -4, dy: 2, labelDx: -26, labelDy: 2, align: 'right' },
  { dx: 3, dy: 10, labelDx: 20, labelDy: 42, align: 'left' },
  { dx: 3, dy: -10, labelDx: 20, labelDy: -40, align: 'left' },
]
const AUTO_WAYPOINT_ARCS = [0.155, 0.25, 0.065, 0.31, 0.13, 0.22]

let renderedScreenNodes = []

function getProjectedNodes() {
  const list = mapNodes.value
  const result = new Array(list.length)
  const seenCoords = {}
  const usedArcsByCoord = {}
  const occupied = []

  list.forEach((n, index) => {
    const prof = WAYPOINT_PROFILES[n.key] || WAYPOINT_PROFILES[n.name]
    if (!prof) return
    const p = project(n.lat, n.lon)
    const coordKey = `${Math.round(n.lat)}_${Math.round(n.lon)}`
    seenCoords[coordKey] = (seenCoords[coordKey] || 0) + 1
    if (!usedArcsByCoord[coordKey]) usedArcsByCoord[coordKey] = []
    usedArcsByCoord[coordKey].push(prof.arc)
    const sx = p.x + prof.dx
    const sy = p.y + prof.dy
    occupied.push({
      sx,
      sy,
      labelY: sy + prof.labelDy,
      align: prof.align,
    })
    result[index] = {
      ...n,
      sx,
      sy,
      arc: prof.arc,
      iata: prof.iata,
      corridor: prof.corridor,
      labelDx: prof.labelDx,
      labelDy: prof.labelDy,
      labelAlign: prof.align,
    }
  })

  list.forEach((n, index) => {
    if (result[index]) return
    const p = project(n.lat, n.lon)
    const coordKey = `${Math.round(n.lat)}_${Math.round(n.lon)}`
    const clusterCount = seenCoords[coordKey] || 0
    seenCoords[coordKey] = clusterCount + 1
    if (!usedArcsByCoord[coordKey]) usedArcsByCoord[coordKey] = []

    const hasNearby = occupied.some((o) => Math.hypot(o.sx - p.x, o.sy - p.y) < 24)
    let chosen
    if (clusterCount === 0 && !hasNearby) {
      chosen = { dx: 0, dy: 0, labelDx: 18, labelDy: -14, align: 'left' }
    } else {
      let bestSlot = AUTO_WAYPOINT_SLOTS[0]
      let bestScore = -Infinity
      for (const slot of AUTO_WAYPOINT_SLOTS) {
        const cx = p.x + slot.dx
        const cy = p.y + slot.dy
        const labelY = cy + slot.labelDy
        let minDist = Infinity
        let labelPenalty = 0
        for (const o of occupied) {
          const d = Math.hypot(cx - o.sx, cy - o.sy)
          if (d < minDist) minDist = d
          if (o.align === slot.align && Math.abs(labelY - o.labelY) < 26 && Math.abs(cx - o.sx) < 120) {
            labelPenalty += 45
          }
        }
        const score = (Number.isFinite(minDist) ? minDist : 100) - labelPenalty
        if (score > bestScore) {
          bestScore = score
          bestSlot = slot
        }
      }
      chosen = bestSlot
    }

    const usedArcs = usedArcsByCoord[coordKey]
    let chosenArc = AUTO_WAYPOINT_ARCS[index % AUTO_WAYPOINT_ARCS.length]
    if (usedArcs.length) {
      let bestArcGap = -1
      for (const cand of AUTO_WAYPOINT_ARCS) {
        const minGap = Math.min(...usedArcs.map((u) => Math.abs(Math.abs(u) - Math.abs(cand))))
        if (minGap > bestArcGap) {
          bestArcGap = minGap
          chosenArc = cand
        }
      }
    }
    usedArcs.push(chosenArc)

    const sx = p.x + chosen.dx
    const sy = p.y + chosen.dy
    occupied.push({
      sx,
      sy,
      labelY: sy + chosen.labelDy,
      align: chosen.align,
    })

    result[index] = {
      ...n,
      sx,
      sy,
      arc: chosenArc,
      iata: inferIataCode(n),
      corridor: `AIR-${index + 1}`,
      labelDx: chosen.labelDx,
      labelDy: chosen.labelDy,
      labelAlign: chosen.align,
    }
  })

  return result
}

function computeFlightGeometry(gwPt, node) {
  const dx = node.sx - gwPt.x
  const dy = node.sy - gwPt.y
  const span = Math.hypot(dx, dy) || 1
  const midX = (gwPt.x + node.sx) / 2
  const midY = (gwPt.y + node.sy) / 2

  // 跨太平洋长航线：按各自曲率系数在北太平洋不同高度层拱起
  if (dx > 140) {
    const arch = span * Math.abs(node.arc || 0.18)
    const cx = midX - dy * 0.08
    const cy = Math.min(gwPt.y, node.sy) - arch
    const gxCtrl = midX
    const gyCtrl = midY - arch * 0.16
    return { cx, cy, gxCtrl, gyCtrl, span }
  }

  // 亚太区域航线（东海 / 南海走廊）：沿弦线法向量优雅拱起
  const nx = -dy / span
  const ny = dx / span
  const arch = Math.max(span, 120) * (node.arc || 0.2)
  const cx = midX + nx * arch
  const cy = midY + ny * arch - 12
  const gxCtrl = midX + nx * (arch * 0.18)
  const gyCtrl = midY + ny * (arch * 0.18)
  return { cx, cy, gxCtrl, gyCtrl, span }
}

function drawJetIcon(x, y, angle, scale = 1, color = '#fff', glow = '#ebae4e', outline = null) {
  ctx.save()
  ctx.translate(x, y)
  ctx.rotate(angle)
  ctx.scale(scale, scale)
  ctx.fillStyle = color
  ctx.shadowColor = glow
  ctx.shadowBlur = 10

  // 机身与后掠机翼（Flightradar 风格喷气机剪影）
  ctx.beginPath()
  ctx.moveTo(8.5, 0) // 机鼻
  ctx.lineTo(3.5, 1.3)
  ctx.lineTo(-1.2, 7.2) // 右主翼尖
  ctx.lineTo(-3.2, 7.2)
  ctx.lineTo(-1.0, 1.4)
  ctx.lineTo(-5.8, 1.1)
  ctx.lineTo(-7.8, 3.8) // 右水平尾翼
  ctx.lineTo(-8.8, 3.8)
  ctx.lineTo(-7.4, 0)
  ctx.lineTo(-8.8, -3.8) // 左水平尾翼
  ctx.lineTo(-7.8, -3.8)
  ctx.lineTo(-5.8, -1.1)
  ctx.lineTo(-1.0, -1.4)
  ctx.lineTo(-3.2, -7.2) // 左主翼尖
  ctx.lineTo(-1.2, -7.2)
  ctx.lineTo(3.5, -1.3)
  ctx.closePath()
  ctx.fill()
  if (outline) {
    ctx.shadowBlur = 0
    ctx.strokeStyle = outline
    ctx.lineWidth = 0.9
    ctx.stroke()
  }
  ctx.restore()
}

function drawCometPulse(p0x, p0y, cx, cy, p2x, p2y, headT, isLight = false) {
  const steps = 18
  const tailLen = 0.15
  for (let i = steps; i >= 1; i--) {
    const tA = headT - (i / steps) * tailLen
    const tB = headT - ((i - 1) / steps) * tailLen
    if (tB <= 0) continue
    const clampedA = Math.max(0, tA)
    const clampedB = Math.max(0, tB)
    const ptA = quadPoint(p0x, p0y, cx, cy, p2x, p2y, clampedA)
    const ptB = quadPoint(p0x, p0y, cx, cy, p2x, p2y, clampedB)
    const ratio = 1 - i / steps
    ctx.strokeStyle = isLight
      ? `rgba(201, 133, 0, ${0.10 + ratio * 0.82})`
      : `rgba(252, 214, 138, ${0.06 + ratio * 0.78})`
    ctx.lineWidth = 0.8 + ratio * 2.8
    ctx.beginPath()
    ctx.moveTo(ptA.x, ptA.y)
    ctx.lineTo(ptB.x, ptB.y)
    ctx.stroke()
  }
  const headPt = quadPoint(p0x, p0y, cx, cy, p2x, p2y, headT)
  const angle = quadTangent(p0x, p0y, cx, cy, p2x, p2y, headT)
  if (isLight) {
    drawJetIcon(headPt.x, headPt.y, angle, 0.92, '#b45309', 'rgba(201, 133, 0, 0.48)', 'rgba(255, 255, 255, 0.92)')
  } else {
    drawJetIcon(headPt.x, headPt.y, angle, 0.92, '#fff8e7', '#f5b84c')
  }
}

function drawFlightCallsignPill(gwPt, cx, cy, node, isLight = false) {
  const apex = quadPoint(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, 0.48)
  const latTxt = node.ms != null ? `${Math.round(node.ms)}ms` : 'CRUISE'
  const text = `✈ ${node.name.toUpperCase()} · ${node.iata} · ${latTxt}`
  const fw = 14
  const fh = 10

  ctx.save()
  ctx.font = '600 10px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  const tw = ctx.measureText(text).width
  const pw = tw + fw + 23
  const ph = 20
  const px = apex.x - pw / 2
  const py = apex.y - ph - 9

  // 垂线引标连接弧顶与航班标牌
  ctx.strokeStyle = isLight ? 'rgba(201, 133, 0, 0.62)' : 'rgba(235, 174, 78, 0.5)'
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(apex.x, apex.y)
  ctx.lineTo(apex.x, py + ph)
  ctx.stroke()

  roundRect(px, py, pw, ph, 10)
  if (isLight) {
    ctx.shadowColor = 'rgba(15, 23, 42, 0.10)'
    ctx.shadowBlur = 8
    ctx.shadowOffsetY = 2
  }
  ctx.fillStyle = isLight ? 'rgba(255, 255, 255, 0.94)' : 'rgba(13, 17, 22, 0.90)'
  ctx.fill()
  if (isLight) {
    ctx.shadowColor = 'transparent'
    ctx.shadowBlur = 0
    ctx.shadowOffsetY = 0
  }
  ctx.strokeStyle = isLight ? 'rgba(201, 133, 0, 0.65)' : 'rgba(235, 174, 78, 0.68)'
  ctx.lineWidth = 1.1
  ctx.stroke()

  drawCanvasFlag(px + 8, py + (ph - fh) / 2, fw, fh, node.flag, isLight)

  ctx.font = '600 10px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  ctx.fillStyle = isLight ? '#b45309' : '#f6c870'
  ctx.textBaseline = 'middle'
  ctx.fillText(text, px + 8 + fw + 5, py + ph / 2 + 0.5)
  ctx.restore()
}

function drawWaypointBeacon(node, now, isLight = false) {
  const hovered = hoverNodeId.value === node.id
  const active = node.active
  const tier = tierOf(node)
  const dotColor = isLight
    ? active
      ? '#c98500'
      : hovered
        ? '#b45309'
        : node.ok === false
          ? '#dc2626'
          : TIER_DOT_LIGHT[tier]
    : active
      ? '#f0b347'
      : hovered
        ? '#f3c878'
        : TIER_DOT[tier]
  const ringRadius = active ? 11.5 : hovered ? 9.5 : 7.5

  ctx.save()

  // 1. 活跃节点动态雷达扩散波
  if (active) {
    const pulse = (Math.sin(now / 300) + 1) / 2
    ctx.strokeStyle = isLight
      ? `rgba(201, 133, 0, ${0.32 + pulse * 0.48})`
      : `rgba(235, 174, 78, ${0.28 + pulse * 0.45})`
    ctx.lineWidth = 1.8
    ctx.beginPath()
    ctx.arc(node.sx, node.sy, 13 + pulse * 9, 0, Math.PI * 2)
    ctx.stroke()
  }

  // 2. VOR 航空导航罗盘外环 + 四向精密刻度线
  ctx.strokeStyle = isLight
    ? active
      ? 'rgba(201, 133, 0, 0.90)'
      : hovered
        ? 'rgba(180, 83, 9, 0.82)'
        : node.ok === false
          ? 'rgba(220, 38, 38, 0.68)'
          : node.gold
            ? 'rgba(28, 166, 100, 0.68)'
            : 'rgba(42, 109, 244, 0.65)'
    : active
      ? 'rgba(240, 179, 71, 0.85)'
      : hovered
        ? 'rgba(243, 200, 120, 0.78)'
        : node.gold
          ? 'rgba(66, 184, 106, 0.52)'
          : 'rgba(109, 138, 228, 0.52)'
  ctx.lineWidth = active || hovered ? 1.4 : 1.1
  ctx.beginPath()
  ctx.arc(node.sx, node.sy, ringRadius, 0, Math.PI * 2)
  ctx.stroke()

  for (let a = 0; a < 4; a++) {
    const rad = (a * Math.PI) / 2
    const rIn = ringRadius - 2.2
    const rOut = ringRadius + 2.4
    ctx.beginPath()
    ctx.moveTo(node.sx + Math.cos(rad) * rIn, node.sy + Math.sin(rad) * rIn)
    ctx.lineTo(node.sx + Math.cos(rad) * rOut, node.sy + Math.sin(rad) * rOut)
    ctx.stroke()
  }

  // 3. 航点中心发光信标芯
  ctx.fillStyle = dotColor
  if (active || hovered) {
    ctx.shadowColor = isLight ? 'rgba(201, 133, 0, 0.45)' : dotColor
    ctx.shadowBlur = isLight ? 8 : 10
  }
  ctx.beginPath()
  ctx.arc(node.sx, node.sy, active ? 4.4 : hovered ? 3.8 : 3.2, 0, Math.PI * 2)
  ctx.fill()
  ctx.shadowBlur = 0

  // 4. 机场引线与防重叠航点铭牌框
  const anchorX = node.sx + (node.labelDx || 16)
  const anchorY = node.sy + (node.labelDy || 14)
  const alignRight = node.labelAlign === 'right'
  const msStr = node.ms != null ? `${Math.round(node.ms)}ms` : '待命'
  const titleText = `${node.name}`
  const metaText = `${node.iata} · ${msStr}`

  const fw = 15
  const fh = 10.5
  ctx.font = active || hovered ? '600 11px system-ui, sans-serif' : '600 10.5px system-ui, sans-serif'
  const w1 = ctx.measureText(titleText).width
  ctx.font = '500 9.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  const w2 = ctx.measureText(metaText).width
  const boxW = Math.round(fw + 5 + w1 + w2 + 20)
  const boxH = 21
  const boxX = alignRight ? anchorX - boxW : anchorX
  const boxY = anchorY - boxH / 2

  // 引线：从罗盘外环连向铭牌边缘
  const dirX = anchorX - node.sx
  const dirY = anchorY - node.sy
  const dirLen = Math.hypot(dirX, dirY) || 1
  const startX = node.sx + (dirX / dirLen) * (ringRadius + 2)
  const startY = node.sy + (dirY / dirLen) * (ringRadius + 2)

  ctx.strokeStyle = isLight
    ? active
      ? 'rgba(201, 133, 0, 0.78)'
      : hovered
        ? 'rgba(180, 83, 9, 0.72)'
        : 'rgba(100, 116, 139, 0.50)'
    : active
      ? 'rgba(240, 179, 71, 0.72)'
      : hovered
        ? 'rgba(243, 200, 120, 0.65)'
        : 'rgba(138, 156, 178, 0.42)'
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(startX, startY)
  ctx.lineTo(anchorX, anchorY)
  ctx.stroke()

  // 航点铭牌底衬
  roundRect(boxX, boxY, boxW, boxH, 5)
  if (isLight) {
    ctx.shadowColor = 'rgba(15, 23, 42, 0.09)'
    ctx.shadowBlur = 7
    ctx.shadowOffsetY = 1.5
  }
  ctx.fillStyle = isLight
    ? active
      ? 'rgba(255, 252, 244, 0.95)'
      : hovered
        ? 'rgba(255, 255, 255, 0.96)'
        : 'rgba(255, 255, 255, 0.92)'
    : active
      ? 'rgba(24, 21, 16, 0.90)'
      : hovered
        ? 'rgba(20, 24, 30, 0.92)'
        : 'rgba(13, 17, 21, 0.84)'
  ctx.fill()
  if (isLight) {
    ctx.shadowColor = 'transparent'
    ctx.shadowBlur = 0
    ctx.shadowOffsetY = 0
  }
  ctx.strokeStyle = isLight
    ? active
      ? 'rgba(201, 133, 0, 0.68)'
      : hovered
        ? 'rgba(201, 133, 0, 0.55)'
        : node.ok === false
          ? 'rgba(220, 38, 38, 0.36)'
          : node.gold
            ? 'rgba(28, 166, 100, 0.38)'
            : 'rgba(15, 23, 42, 0.14)'
    : active
      ? 'rgba(235, 174, 78, 0.68)'
      : hovered
        ? 'rgba(235, 174, 78, 0.55)'
        : node.gold
          ? 'rgba(66, 184, 106, 0.35)'
          : 'rgba(92, 116, 199, 0.32)'
  ctx.lineWidth = 1
  ctx.stroke()

  drawCanvasFlag(boxX + 6.5, boxY + (boxH - fh) / 2, fw, fh, node.flag, isLight)

  const textStartX = boxX + 6.5 + fw + 5
  ctx.textBaseline = 'middle'
  ctx.font = active || hovered ? '600 11px system-ui, sans-serif' : '600 10.5px system-ui, sans-serif'
  ctx.fillStyle = isLight
    ? active
      ? '#b45309'
      : hovered
        ? '#9a5b00'
        : '#0f172a'
    : active
      ? '#f7c96e'
      : hovered
        ? '#f3d08a'
        : '#e6eef4'
  ctx.fillText(titleText, textStartX, boxY + boxH / 2 + 0.5)

  ctx.font = '500 9.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  ctx.fillStyle = isLight
    ? active
      ? '#b45309'
      : node.ok === false
        ? '#dc2626'
        : node.gold
          ? '#15803d'
          : '#1d58d8'
    : active
      ? '#ebae4e'
      : node.gold
        ? '#74d493'
        : '#95abeb'
  ctx.fillText(metaText, textStartX + w1 + 6, boxY + boxH / 2 + 0.5)

  ctx.restore()
}

let renderedGatewayHit = null
let renderedClientHits = []
const hoverGateway = ref(false)
const hoverClientIp = ref('')

function hitGateway(mx, my) {
  if (!renderedGatewayHit) return false
  const { box, pill } = renderedGatewayHit
  const inBox = mx >= box.x && mx <= box.x + box.w && my >= box.y && my <= box.y + box.h
  const inPill = mx >= pill.x && mx <= pill.x + pill.w && my >= pill.y && my <= pill.y + pill.h
  return inBox || inPill
}

function hitClient(mx, my) {
  for (const c of renderedClientHits) {
    if (Math.hypot(mx - c.x, my - c.y) <= 14) return c
    if (mx >= c.lx && mx <= c.x + 8 && my >= c.y - 9 && my <= c.y + 9) return c
  }
  return null
}

function onCanvasMove(e) {
  const cv = canvasRef.value
  if (!cv) return
  const rect = cv.getBoundingClientRect()
  const mx = e.clientX - rect.left
  const my = e.clientY - rect.top

  const cli = hitClient(mx, my)
  if (cli) {
    hoverClientIp.value = cli.ip
    hoverGateway.value = false
    hoverNodeId.value = null
    cv.style.cursor = 'pointer'
    return
  }
  hoverClientIp.value = ''

  if (hitGateway(mx, my)) {
    hoverGateway.value = true
    hoverNodeId.value = null
    cv.style.cursor = 'pointer'
    return
  }
  hoverGateway.value = false

  let hit = null
  for (const n of renderedScreenNodes) {
    const dist = Math.hypot(mx - n.sx, my - n.sy)
    if (dist <= 22) {
      hit = n
      break
    }
  }
  hoverNodeId.value = hit ? hit.id : null
  cv.style.cursor = hit && !hit.active ? 'pointer' : 'default'
}

function onCanvasClick(e) {
  if (mapMoved) return
  const cv = canvasRef.value
  if (!cv) return
  const rect = cv.getBoundingClientRect()
  const mx = e.clientX - rect.left
  const my = e.clientY - rect.top

  const cli = hitClient(mx, my)
  if (cli) {
    router.push({ path: '/settings', query: { client: cli.ip } })
    return
  }

  if (hitGateway(mx, my)) {
    router.push('/settings')
    return
  }

  for (const n of renderedScreenNodes) {
    if (Math.hypot(mx - n.sx, my - n.sy) <= 22) {
      quickSwitch(n)
      break
    }
  }
}

/* 跨太平洋与亚太海底光缆骨干走廊（真实海缆走向采样） */
const SUBMARINE_CABLES = [
  {
    name: 'FASTER · 60T',
    labelIdx: 3,
    pts: [
      [31.55, 121.92],
      [33.2, 130.2],
      [34.98, 139.95],
      [41.8, 165.0],
      [45.6, -162.0],
      [44.2, -138.0],
      [43.12, -124.42],
    ],
  },
  {
    name: 'NCP / TPE',
    labelIdx: 3,
    pts: [
      [30.92, 122.18],
      [25.18, 121.44],
      [28.6, 146.0],
      [33.5, 176.0],
      [35.2, -152.0],
      [34.4, -132.0],
      [33.86, -118.4],
    ],
  },
  {
    name: 'JUPITER',
    labelIdx: 2,
    pts: [
      [34.98, 139.95],
      [38.2, 166.0],
      [39.4, -164.0],
      [37.2, -138.0],
      [33.86, -118.4],
    ],
  },
  {
    name: 'PLCN / AAG',
    labelIdx: 3,
    pts: [
      [22.22, 114.22],
      [19.8, 122.4],
      [13.48, 144.78],
      [18.2, 174.0],
      [21.3, -157.85],
      [28.4, -136.0],
      [33.86, -118.4],
    ],
  },
  {
    name: 'SJC / APCN-2',
    labelIdx: 2,
    pts: [
      [1.32, 103.86],
      [7.8, 108.6],
      [15.4, 112.8],
      [22.22, 114.22],
      [24.6, 120.8],
      [31.2, 122.1],
      [35.12, 129.06],
      [34.98, 139.95],
    ],
  },
]

const GLOBAL_IXP_HUBS = [
  { code: 'TYO', name: '东京', lat: 35.68, lon: 139.76 },
  { code: 'ICN', name: '首尔', lat: 37.56, lon: 126.98 },
  { code: 'TPE', name: '台北', lat: 25.04, lon: 121.56 },
  { code: 'HKG', name: '香港', lat: 22.32, lon: 114.17 },
  { code: 'SIN', name: '新加坡', lat: 1.35, lon: 103.82 },
  { code: 'GUM', name: '关岛', lat: 13.48, lon: 144.78 },
  { code: 'HNL', name: '檀香山', lat: 21.31, lon: -157.86 },
  { code: 'SEA', name: '西雅图', lat: 47.61, lon: -122.33 },
  { code: 'SJC', name: '圣何塞', lat: 37.34, lon: -121.89 },
  { code: 'LAX', name: '洛杉矶', lat: 34.05, lon: -118.24 },
  { code: 'JFK', name: '纽约', lat: 40.71, lon: -74.01 },
  { code: 'FRA', name: '法兰克福', lat: 50.11, lon: 8.68 },
]

function projectPolylineUnwrapped(pts) {
  const w = getWorldW()
  const out = []
  for (let i = 0; i < pts.length; i++) {
    const raw = project(pts[i][0], pts[i][1])
    let px = raw.x
    if (i > 0) {
      const prevX = out[i - 1].x
      while (px - prevX > w / 2) px -= w
      while (px - prevX < -w / 2) px += w
    }
    out.push({ x: px, y: raw.y })
  }
  return out
}

function strokeAtlasItems(c2d, items, scaleAtlas, copyOx, oy, padAtlas = 80) {
  const leftAtlas = (-copyOx) / scaleAtlas - padAtlas
  const rightAtlas = (cw - copyOx) / scaleAtlas + padAtlas
  const topAtlas = (-oy) / scaleAtlas - padAtlas
  const botAtlas = (ch - oy) / scaleAtlas + padAtlas

  for (const item of items) {
    if (item.maxX < leftAtlas || item.minX > rightAtlas || item.maxY < topAtlas || item.minY > botAtlas) {
      continue
    }
    const pts = item.pts
    if (pts.length < 4) continue
    c2d.moveTo(copyOx + pts[0] * scaleAtlas, oy + pts[1] * scaleAtlas)
    for (let i = 2; i < pts.length; i += 2) {
      c2d.lineTo(copyOx + pts[i] * scaleAtlas, oy + pts[i + 1] * scaleAtlas)
    }
    if (item.closed) c2d.closePath()
  }
}

function renderAtlasCache(isLight) {
  if (!cw || !ch || typeof document === 'undefined') return
  if (!atlasCanvas) {
    atlasCanvas = document.createElement('canvas')
    atlasCtx = atlasCanvas.getContext('2d')
  }
  const targetW = Math.max(1, Math.round(cw * dpr))
  const targetH = Math.max(1, Math.round(ch * dpr))
  if (atlasCanvas.width !== targetW || atlasCanvas.height !== targetH) {
    atlasCanvas.width = targetW
    atlasCanvas.height = targetH
  }
  const c2d = atlasCtx
  c2d.setTransform(dpr, 0, 0, dpr, 0, 0)
  c2d.clearRect(0, 0, cw, ch)

  const { w, cxWorld, cyWorld } = getViewportOrigin()
  const scaleAtlas = w / ATLAS_W
  const ox = cw / 2 - cxWorld
  const oy = ch / 2 - cyWorld
  const minCopy = Math.floor(-ox / w) - 1
  const maxCopy = Math.ceil((cw - ox) / w) + 1

  // 1. 海洋深浅渐变背景
  const oceanGrad = c2d.createRadialGradient(cw * 0.5, ch * 0.45, Math.min(cw, ch) * 0.08, cw * 0.5, ch * 0.48, Math.max(cw, ch) * 0.78)
  if (isLight) {
    oceanGrad.addColorStop(0, '#e6eef7')
    oceanGrad.addColorStop(0.58, '#dde6f1')
    oceanGrad.addColorStop(1, '#d3dfec')
  } else {
    oceanGrad.addColorStop(0, '#0f1724')
    oceanGrad.addColorStop(0.6, '#0b121c')
    oceanGrad.addColorStop(1, '#080d14')
  }
  c2d.fillStyle = oceanGrad
  c2d.fillRect(0, 0, cw, ch)

  // 2. Web Mercator 经纬网格与坐标刻度
  const gridStroke = isLight ? 'rgba(30, 58, 95, 0.055)' : 'rgba(148, 163, 184, 0.07)'
  const specialStroke = isLight ? 'rgba(37, 99, 235, 0.16)' : 'rgba(96, 165, 250, 0.16)'
  const tickColor = isLight ? 'rgba(71, 85, 105, 0.55)' : 'rgba(148, 163, 184, 0.44)'
  const lonStep = mapZoom.value >= 4.4 ? 15 : 30

  c2d.font = '500 8.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  c2d.textBaseline = 'bottom'
  c2d.textAlign = 'center'

  for (let c = minCopy; c <= maxCopy; c++) {
    for (let lon = -180; lon < 180; lon += lonStep) {
      const sx = ox + c * w + lonToWorldAt(lon, w)
      if (sx < -10 || sx > cw + 10) continue
      const isIdl = Math.abs(lon) === 180
      c2d.save()
      c2d.strokeStyle = isIdl ? specialStroke : gridStroke
      c2d.lineWidth = isIdl ? 1.05 : 0.75
      if (isIdl) c2d.setLineDash([4, 4])
      c2d.beginPath()
      c2d.moveTo(sx, 0)
      c2d.lineTo(sx, ch)
      c2d.stroke()
      c2d.restore()

      if (sx > 52 && sx < cw - 52) {
        const lbl =
          lon === 0 ? '0°' : Math.abs(lon) === 180 ? '180° IDL' : lon > 0 ? `${lon}°E` : `${Math.abs(lon)}°W`
        c2d.fillStyle = tickColor
        c2d.fillText(lbl, sx, ch - 4)
      }
    }
  }

  const latLines = [
    { lat: 60, label: '60°N' },
    { lat: 45, label: '45°N' },
    { lat: 30, label: '30°N' },
    { lat: 23.44, label: '23.5°N', dashed: true },
    { lat: 15, label: '15°N' },
    { lat: 0, label: '0° EQ', special: true },
    { lat: -15, label: '15°S' },
    { lat: -30, label: '30°S' },
  ]
  c2d.textAlign = 'left'
  c2d.textBaseline = 'bottom'
  for (const item of latLines) {
    const sy = ch / 2 + (latToWorldAt(item.lat, w) - cyWorld)
    if (sy < 46 || sy > ch - 28) continue
    c2d.save()
    c2d.strokeStyle = item.special || item.dashed ? specialStroke : gridStroke
    c2d.lineWidth = item.special ? 1.0 : 0.75
    if (item.dashed) c2d.setLineDash([5, 5])
    c2d.beginPath()
    c2d.moveTo(0, sy)
    c2d.lineTo(cw, sy)
    c2d.stroke()
    c2d.restore()
    c2d.fillStyle = tickColor
    c2d.fillText(item.label, 8, sy - 2)
  }

  // 3. 按世界周期绘制 50m 高精度矢量大陆、大陆架等深线晕、湖泊、水系、省州界与国界
  const shelfOuter = isLight ? 'rgba(147, 197, 253, 0.22)' : 'rgba(56, 189, 248, 0.045)'
  const shelfInner = isLight ? 'rgba(96, 165, 250, 0.22)' : 'rgba(56, 189, 248, 0.08)'
  const landFill = isLight ? '#f4f6f9' : '#161f2b'
  const coastStroke = isLight ? 'rgba(100, 124, 152, 0.56)' : 'rgba(96, 130, 168, 0.42)'
  const admin1Stroke = isLight ? 'rgba(148, 163, 184, 0.42)' : 'rgba(71, 85, 105, 0.42)'
  const borderStroke = isLight ? 'rgba(100, 116, 139, 0.62)' : 'rgba(100, 122, 148, 0.56)'
  const lakeFill = isLight ? '#dbe5f0' : '#0d1520'
  const riverStroke = isLight ? 'rgba(96, 145, 214, 0.34)' : 'rgba(56, 128, 204, 0.24)'

  for (let c = minCopy; c <= maxCopy; c++) {
    const copyOx = ox + c * w

    // 大陆闭合路径
    c2d.beginPath()
    strokeAtlasItems(c2d, ATLAS_LAND, scaleAtlas, copyOx, oy, 120)

    // 大陆架外层等深晕带（营造海陆过渡层次感）
    c2d.save()
    c2d.lineJoin = 'round'
    c2d.lineCap = 'round'
    c2d.strokeStyle = shelfOuter
    c2d.lineWidth = 10
    c2d.stroke()
    c2d.strokeStyle = shelfInner
    c2d.lineWidth = 4
    c2d.stroke()
    c2d.restore()

    // 填充大陆板块并描摹海岸线
    c2d.fillStyle = landFill
    c2d.fill()
    c2d.strokeStyle = coastStroke
    c2d.lineWidth = 0.95
    c2d.stroke()

    // 省/州行政区界（细发丝线，大幅提升陆地细节）
    c2d.beginPath()
    strokeAtlasItems(c2d, ATLAS_ADMIN1, scaleAtlas, copyOx, oy, 80)
    c2d.strokeStyle = admin1Stroke
    c2d.lineWidth = 0.6
    c2d.stroke()

    // 内陆主要河流水系
    c2d.beginPath()
    strokeAtlasItems(c2d, ATLAS_RIVERS, scaleAtlas, copyOx, oy, 80)
    c2d.strokeStyle = riverStroke
    c2d.lineWidth = 0.7
    c2d.stroke()

    // 内陆湖泊
    c2d.beginPath()
    strokeAtlasItems(c2d, ATLAS_LAKES, scaleAtlas, copyOx, oy, 60)
    c2d.fillStyle = lakeFill
    c2d.fill()
    c2d.strokeStyle = coastStroke
    c2d.lineWidth = 0.6
    c2d.stroke()

    // 国际陆地国界
    c2d.beginPath()
    strokeAtlasItems(c2d, ATLAS_BORDERS, scaleAtlas, copyOx, oy, 80)
    c2d.strokeStyle = borderStroke
    c2d.lineWidth = 0.95
    c2d.stroke()
  }

  // 4. 海域与大洋地理水文注记
  c2d.save()
  c2d.textAlign = 'center'
  c2d.textBaseline = 'middle'
  for (const m of CURATED_OCEAN_LABELS) {
    const pt = project(m.lat, m.lon)
    if (pt.x < 40 || pt.x > cw - 40 || pt.y < 54 || pt.y > ch - 54) continue
    c2d.font = m.kind === 0
      ? '600 10.5px "PingFang SC", "Microsoft YaHei", system-ui, sans-serif'
      : '500 9.5px "PingFang SC", "Microsoft YaHei", system-ui, sans-serif'
    c2d.fillStyle = isLight ? 'rgba(71, 95, 128, 0.56)' : 'rgba(120, 152, 192, 0.38)'
    c2d.fillText(m.zh, pt.x, pt.y - 5)
    c2d.font = '500 7.5px ui-monospace, SFMono-Regular, Menlo, Consolas, sans-serif'
    c2d.fillStyle = isLight ? 'rgba(90, 114, 145, 0.44)' : 'rgba(100, 130, 168, 0.28)'
    c2d.fillText(m.en, pt.x, pt.y + 6)
  }
  c2d.restore()

  // 5. 国家水印标签
  c2d.save()
  c2d.textAlign = 'center'
  c2d.textBaseline = 'middle'
  c2d.font = '600 9.5px "PingFang SC", "Microsoft YaHei", system-ui, sans-serif'
  c2d.fillStyle = isLight ? 'rgba(71, 85, 105, 0.46)' : 'rgba(148, 163, 184, 0.34)'
  for (const co of CURATED_COUNTRY_LABELS) {
    const pt = project(co.lat, co.lon)
    if (pt.x < 50 || pt.x > cw - 50 || pt.y < 52 || pt.y > ch - 52) continue
    c2d.fillText(co.label, pt.x, pt.y)
  }
  c2d.restore()

  // 6. 分级城市点位与防碰撞地名标注
  const maxRank = mapZoom.value >= 4.5 ? 2 : mapZoom.value >= 3.65 ? 1 : 0
  const occupied = []
  c2d.save()
  c2d.font = '500 8.5px system-ui, -apple-system, "Segoe UI", sans-serif'
  c2d.textBaseline = 'middle'
  c2d.textAlign = 'left'
  const cityDotColor = isLight ? 'rgba(71, 85, 105, 0.55)' : 'rgba(148, 163, 184, 0.48)'
  const cityTxtColor = isLight ? 'rgba(51, 65, 85, 0.70)' : 'rgba(148, 163, 184, 0.54)'

  for (const pl of WORLD_ATLAS.places || []) {
    const [name, pwx, pwy, rank] = pl
    if (rank > maxRank) continue
    const latApproxX = ((pwx / ATLAS_W) * 360) - 180
    let dx = lonToWorldAt(latApproxX, w) - cxWorld
    dx = ((((dx + w / 2) % w) + w) % w) - w / 2
    const sx = cw / 2 + dx
    const sy = oy + pwy * scaleAtlas
    if (sx < 36 || sx > cw - 72 || sy < 52 || sy > ch - 46) continue

    const tw = c2d.measureText(name).width
    const box = { x1: sx - 4, y1: sy - 7, x2: sx + 8 + tw, y2: sy + 7 }
    let collide = false
    for (const o of occupied) {
      if (!(box.x2 < o.x1 || box.x1 > o.x2 || box.y2 < o.y1 || box.y1 > o.y2)) {
        collide = true
        break
      }
    }
    if (collide) continue
    occupied.push(box)

    c2d.fillStyle = cityDotColor
    c2d.beginPath()
    c2d.arc(sx, sy, rank === 0 ? 1.8 : 1.3, 0, Math.PI * 2)
    c2d.fill()

    c2d.fillStyle = cityTxtColor
    c2d.fillText(name, sx + 5, sy + 0.5)
  }
  c2d.restore()

  // 7. 跨洋海底光缆骨干走廊
  const cableGlow = isLight ? 'rgba(37, 99, 235, 0.08)' : 'rgba(56, 189, 248, 0.06)'
  const cableCore = isLight ? 'rgba(37, 99, 235, 0.28)' : 'rgba(96, 165, 250, 0.24)'
  const cableLabelFill = isLight ? 'rgba(29, 78, 216, 0.62)' : 'rgba(147, 197, 253, 0.50)'

  for (const cable of SUBMARINE_CABLES) {
    const baseChain = projectPolylineUnwrapped(cable.pts)
    for (const shift of [-w, 0, w]) {
      const chain = baseChain.map((p) => ({ x: p.x + shift, y: p.y }))
      const minX = Math.min(...chain.map((p) => p.x))
      const maxX = Math.max(...chain.map((p) => p.x))
      if (maxX < -40 || minX > cw + 40) continue

      c2d.save()
      c2d.strokeStyle = cableGlow
      c2d.lineWidth = 3.2
      c2d.beginPath()
      c2d.moveTo(chain[0].x, chain[0].y)
      for (let i = 0; i < chain.length - 1; i++) {
        const p0 = chain[i]
        const p1 = chain[i + 1]
        const mx = (p0.x + p1.x) / 2
        const my = (p0.y + p1.y) / 2
        if (i === 0) c2d.lineTo(mx, my)
        else c2d.quadraticCurveTo(p0.x, p0.y, mx, my)
      }
      c2d.lineTo(chain[chain.length - 1].x, chain[chain.length - 1].y)
      c2d.stroke()

      c2d.strokeStyle = cableCore
      c2d.lineWidth = 1.05
      c2d.setLineDash([3, 4])
      c2d.stroke()
      c2d.setLineDash([])

      c2d.fillStyle = cableCore
      for (let i = 1; i < chain.length - 1; i++) {
        c2d.beginPath()
        c2d.arc(chain[i].x, chain[i].y, 1.5, 0, Math.PI * 2)
        c2d.fill()
      }

      const lp = chain[cable.labelIdx]
      if (lp && lp.x > 60 && lp.x < cw - 60 && lp.y > 54 && lp.y < ch - 60) {
        c2d.font = '600 8.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
        c2d.textAlign = 'center'
        c2d.textBaseline = 'bottom'
        c2d.fillStyle = cableLabelFill
        c2d.fillText(cable.name, lp.x, lp.y - 4)
      }
      c2d.restore()
    }
  }

  atlasDirty = false
}

function drawCartographicAtlas(gwPt, nodes, isLight) {
  if (atlasDirty || !atlasCanvas) {
    renderAtlasCache(isLight)
  }
  if (atlasCanvas) {
    ctx.drawImage(atlasCanvas, 0, 0, cw, ch)
  }

  // IXP 辅助坐标点自动避让网关与动态节点
  ctx.save()
  for (const hub of GLOBAL_IXP_HUBS) {
    const pt = project(hub.lat, hub.lon)
    if (pt.x < 36 || pt.x > cw - 36 || pt.y < 52 || pt.y > ch - 52) continue
    if (Math.hypot(pt.x - gwPt.x, pt.y - gwPt.y) < 46) continue
    const nearNode = nodes.some((n) => Math.hypot(pt.x - n.sx, pt.y - n.sy) < 46)
    if (nearNode) continue

    ctx.strokeStyle = isLight ? 'rgba(51, 65, 85, 0.36)' : 'rgba(148, 163, 184, 0.34)'
    ctx.lineWidth = 0.9
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, 3.0, 0, Math.PI * 2)
    ctx.stroke()

    ctx.fillStyle = isLight ? 'rgba(51, 65, 85, 0.58)' : 'rgba(148, 163, 184, 0.54)'
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, 1.1, 0, Math.PI * 2)
    ctx.fill()

    ctx.font = '600 8.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillStyle = isLight ? 'rgba(51, 65, 85, 0.64)' : 'rgba(148, 163, 184, 0.58)'
    ctx.fillText(hub.code, pt.x + 6, pt.y + 0.5)
  }
  ctx.restore()
}

function drawFrame() {
  if (!ctx) return
  const now = Date.now()
  const isLight = theme.value === 'light'
  ctx.clearRect(0, 0, cw, ch)

  const gwPt = project(GW.lat, GW.lon)
  const nodes = getProjectedNodes()
  renderedScreenNodes = nodes

  drawCartographicAtlas(gwPt, nodes, isLight)

  // 先画所有待命航线，再画主用巡航航线（确保主用走廊与飞机处于顶层）
  const orderedRoutes = [
    ...nodes.filter((n) => !n.active),
    ...nodes.filter((n) => n.active),
  ]

  orderedRoutes.forEach((node) => {
    const { cx, cy, gxCtrl, gyCtrl } = computeFlightGeometry(gwPt, node)
    const hovered = hoverNodeId.value === node.id

    // 1. 地面航迹投影线 (Ground Track Shadow) —— 营造 3D 国际航班高空走廊高度感
    ctx.save()
    ctx.beginPath()
    ctx.moveTo(gwPt.x, gwPt.y)
    ctx.quadraticCurveTo(gxCtrl, gyCtrl, node.sx, node.sy)
    ctx.strokeStyle = isLight
      ? node.active
        ? 'rgba(180, 83, 9, 0.28)'
        : hovered
          ? 'rgba(51, 65, 85, 0.28)'
          : 'rgba(71, 85, 105, 0.18)'
      : node.active
        ? 'rgba(217, 154, 56, 0.22)'
        : hovered
          ? 'rgba(180, 200, 230, 0.22)'
          : 'rgba(120, 140, 165, 0.13)'
    ctx.lineWidth = node.active ? 1.2 : 0.9
    ctx.setLineDash([2, 5])
    ctx.stroke()
    ctx.restore()

    // 2. 高空高度标尺垂线 (Altitude Drop Struts)
    if (node.active || hovered) {
      ctx.save()
      ctx.strokeStyle = isLight
        ? node.active
          ? 'rgba(201, 133, 0, 0.34)'
          : 'rgba(42, 109, 244, 0.30)'
        : node.active
          ? 'rgba(235, 174, 78, 0.22)'
          : 'rgba(150, 175, 225, 0.20)'
      ctx.lineWidth = 0.9
      ctx.setLineDash([2, 3])
      for (const t of [0.28, 0.5, 0.72]) {
        const skyPt = quadPoint(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, t)
        const gndPt = quadPoint(gwPt.x, gwPt.y, gxCtrl, gyCtrl, node.sx, node.sy, t)
        ctx.beginPath()
        ctx.moveTo(skyPt.x, skyPt.y)
        ctx.lineTo(gndPt.x, gndPt.y)
        ctx.stroke()
      }
      ctx.restore()
    }

    // 3. 高空大圆航线主走廊
    if (node.active) {
      // 外层暖金航道光晕
      ctx.save()
      ctx.beginPath()
      ctx.moveTo(gwPt.x, gwPt.y)
      ctx.quadraticCurveTo(cx, cy, node.sx, node.sy)
      ctx.strokeStyle = isLight ? 'rgba(201, 133, 0, 0.20)' : 'rgba(217, 154, 56, 0.26)'
      ctx.lineWidth = 6.5
      ctx.shadowColor = isLight ? 'rgba(201, 133, 0, 0.35)' : '#d99a38'
      ctx.shadowBlur = isLight ? 10 : 14
      ctx.stroke()
      ctx.restore()

      // 内层高亮巡航航迹线
      ctx.save()
      ctx.beginPath()
      ctx.moveTo(gwPt.x, gwPt.y)
      ctx.quadraticCurveTo(cx, cy, node.sx, node.sy)
      ctx.strokeStyle = isLight ? 'rgba(201, 133, 0, 0.94)' : 'rgba(246, 196, 102, 0.92)'
      ctx.lineWidth = 2.2
      ctx.stroke()
      ctx.restore()

      // 沿贝塞尔切线巡航的双架次流光彗尾客机脉冲
      const t1 = (now / 4200) % 1
      const t2 = (t1 + 0.5) % 1
      drawCometPulse(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, t1, isLight)
      drawCometPulse(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, t2, isLight)

      // 弧顶航班呼号标牌 (Flight Callsign Pill)
      drawFlightCallsignPill(gwPt, cx, cy, node, isLight)
    } else {
      // 待命航线：柔和航道底衬 + 动态航空导航虚线
      ctx.save()
      ctx.beginPath()
      ctx.moveTo(gwPt.x, gwPt.y)
      ctx.quadraticCurveTo(cx, cy, node.sx, node.sy)
      ctx.strokeStyle = isLight
        ? hovered
          ? 'rgba(201, 133, 0, 0.20)'
          : node.gold
            ? 'rgba(28, 166, 100, 0.12)'
            : 'rgba(42, 109, 244, 0.11)'
        : hovered
          ? 'rgba(235, 174, 78, 0.22)'
          : node.gold
            ? 'rgba(66, 184, 106, 0.12)'
            : 'rgba(92, 116, 199, 0.12)'
      ctx.lineWidth = hovered ? 3.6 : 2.6
      ctx.stroke()

      ctx.beginPath()
      ctx.moveTo(gwPt.x, gwPt.y)
      ctx.quadraticCurveTo(cx, cy, node.sx, node.sy)
      ctx.strokeStyle = isLight
        ? hovered
          ? 'rgba(180, 83, 9, 0.88)'
          : TIER_COLOR_LIGHT[tierOf(node)]
        : hovered
          ? 'rgba(243, 200, 120, 0.85)'
          : TIER_COLOR[tierOf(node)]
      ctx.lineWidth = hovered ? 1.6 : 1.25
      ctx.setLineDash([6, 5])
      ctx.lineDashOffset = -((now / 85) % 22)
      ctx.stroke()
      ctx.setLineDash([])

      // 待命航线中段航向箭头刻度
      const midPt = quadPoint(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, 0.52)
      const midAng = quadTangent(gwPt.x, gwPt.y, cx, cy, node.sx, node.sy, 0.52)
      ctx.translate(midPt.x, midPt.y)
      ctx.rotate(midAng)
      ctx.fillStyle = isLight
        ? hovered
          ? '#b45309'
          : TIER_DOT_LIGHT[tierOf(node)]
        : hovered
          ? '#f3c878'
          : TIER_DOT[tierOf(node)]
      ctx.beginPath()
      ctx.moveTo(4, 0)
      ctx.lineTo(-3, 2.6)
      ctx.lineTo(-1.5, 0)
      ctx.lineTo(-3, -2.6)
      ctx.closePath()
      ctx.fill()
      ctx.restore()
    }
  })

  drawGateway(gwPt, now, nodes, isLight)

  // 绘制所有机场信标式航点 (VOR / Waypoint Beacons)
  orderedRoutes.forEach((node) => {
    drawWaypointBeacon(node, now, isLight)
  })

  raf = requestAnimationFrame(drawFrame)
}

function drawGateway(gw, now, nodes, isLight = false) {
  const gx = gw.x
  const gy = gw.y
  const devices = activeLanDevices.value
  const nextClientHits = []

  // 活跃时用干净的同心呼吸光环替代散射连线，避免遮挡底图与台湾航线
  if (devices.length > 0 || connCount.value > 0) {
    const wave = (now % 2600) / 2600
    ctx.strokeStyle = isLight
      ? `rgba(16, 185, 129, ${(1 - wave) * 0.30})`
      : `rgba(74, 222, 128, ${(1 - wave) * 0.28})`
    ctx.lineWidth = 1.1
    ctx.beginPath()
    ctx.arc(gx, gy, 18 + wave * 16, 0, Math.PI * 2)
    ctx.stroke()

    const wave2 = ((now + 1300) % 2600) / 2600
    ctx.strokeStyle = isLight
      ? `rgba(16, 185, 129, ${(1 - wave2) * 0.18})`
      : `rgba(74, 222, 128, ${(1 - wave2) * 0.16})`
    ctx.lineWidth = 0.9
    ctx.beginPath()
    ctx.arc(gx, gy, 18 + wave2 * 16, 0, Math.PI * 2)
    ctx.stroke()
  }

  roundRect(gx - 16, gy - 12, 32, 24, 6)
  if (isLight) {
    ctx.shadowColor = 'rgba(15, 23, 42, 0.12)'
    ctx.shadowBlur = 8
    ctx.shadowOffsetY = 2
  }
  ctx.fillStyle = isLight ? 'rgba(255, 255, 255, 0.95)' : 'rgba(18, 22, 26, 0.92)'
  ctx.fill()
  if (isLight) {
    ctx.shadowColor = 'transparent'
    ctx.shadowBlur = 0
    ctx.shadowOffsetY = 0
  }
  ctx.strokeStyle = isLight
    ? corePulse > 0.05
      ? `rgba(16, 185, 129, ${0.5 + corePulse * 0.4})`
      : 'rgba(15, 23, 42, 0.16)'
    : corePulse > 0.05
      ? `rgba(74, 222, 128, ${0.45 + corePulse * 0.4})`
      : 'rgba(50, 60, 70, 0.85)'
  ctx.lineWidth = 1.4
  ctx.stroke()

  ctx.fillStyle = isLight ? '#10b981' : '#4ade80'
  ctx.fillRect(gx - 18, gy - 4, 3, 8)
  ctx.fillStyle = isLight ? '#c98500' : '#d99a38'
  ctx.fillRect(gx + 15, gy - 4, 3, 8)

  const rot = now / 700
  ctx.strokeStyle = isLight ? 'rgba(42, 109, 244, 0.85)' : 'rgba(85, 107, 178, 0.75)'
  ctx.lineWidth = 1.2
  ctx.beginPath()
  ctx.arc(gx, gy, 7, rot, rot + Math.PI * 1.2)
  ctx.stroke()

  ctx.strokeStyle = isLight ? 'rgba(16, 185, 129, 0.85)' : 'rgba(74, 222, 128, 0.75)'
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.arc(gx, gy, 4, -rot * 1.5, -rot * 1.5 + Math.PI * 1.2)
  ctx.stroke()

  corePulse *= 0.92
  ctx.fillStyle = isLight
    ? corePulse > 0.05
      ? '#059669'
      : '#2a6df4'
    : corePulse > 0.05
      ? '#86efac'
      : '#556bb2'
  ctx.shadowColor = isLight ? 'rgba(42, 109, 244, 0.45)' : '#556bb2'
  ctx.shadowBlur = 8 + corePulse * 8
  ctx.beginPath()
  ctx.arc(gx, gy, 2.2, 0, Math.PI * 2)
  ctx.fill()
  ctx.shadowBlur = 0

  const titleStr = `本机网关 · ${gatewayHost.value}`
  const subStr = hoverGateway.value
    ? '点击进入导流图 →'
    : devices.length > 0
      ? `eBPF tcx · ${devices.length} 台活跃设备`
      : connCount.value > 0
        ? `eBPF tcx · ${connCount.value} 活跃连接`
        : 'eBPF tcx · 待机'

  ctx.save()
  ctx.font = '600 10.5px system-ui, sans-serif'
  const wTitle = ctx.measureText(titleStr).width
  ctx.font = '500 9px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  const wSub = ctx.measureText(subStr).width
  const pillW = Math.round(Math.max(wTitle, wSub) + 18)
  const pillH = 30
  const pillX = Math.round(gx - pillW / 2)
  const pillY = Math.round(gy - 16 - pillH - 6)

  renderedClientHits = nextClientHits
  renderedGatewayHit = {
    box: { x: gx - 20, y: gy - 16, w: 40, h: 32 },
    pill: { x: pillX, y: pillY, w: pillW, h: pillH },
  }

  ctx.strokeStyle = isLight ? 'rgba(15, 23, 42, 0.16)' : 'rgba(148, 163, 184, 0.28)'
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(gx, pillY + pillH)
  ctx.lineTo(gx, gy - 12)
  ctx.stroke()

  roundRect(pillX, pillY, pillW, pillH, 7)
  if (isLight) {
    ctx.shadowColor = 'rgba(15, 23, 42, 0.09)'
    ctx.shadowBlur = 8
    ctx.shadowOffsetY = 2
  }
  ctx.fillStyle = isLight ? 'rgba(255, 255, 255, 0.93)' : 'rgba(15, 20, 26, 0.88)'
  ctx.fill()
  ctx.shadowColor = 'transparent'
  ctx.shadowBlur = 0
  ctx.shadowOffsetY = 0
  ctx.strokeStyle = hoverGateway.value
    ? (isLight ? 'rgba(42, 109, 244, 0.65)' : 'rgba(122, 162, 247, 0.72)')
    : (isLight ? 'rgba(15, 23, 42, 0.12)' : 'rgba(148, 163, 184, 0.22)')
  ctx.lineWidth = hoverGateway.value ? 1.4 : 1
  ctx.stroke()

  ctx.textAlign = 'center'
  ctx.textBaseline = 'middle'
  ctx.fillStyle = isLight ? '#0f172a' : '#e6eef4'
  ctx.font = '600 10.5px system-ui, sans-serif'
  ctx.fillText(titleStr, gx, pillY + 10.5)

  ctx.fillStyle = isLight ? '#059669' : '#6ee7b7'
  ctx.font = '500 9px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
  ctx.fillText(subStr, gx, pillY + 21.5)
  ctx.restore()
}

function resize() {
  const stage = stageRef.value
  const cv = canvasRef.value
  if (!stage || !cv) return
  dpr = window.devicePixelRatio || 1
  const firstMeasure = cw === 0
  cw = stage.clientWidth
  ch = stage.clientHeight
  const fitZ = computeDefaultZoom(cw)
  defaultZoomRef.value = fitZ
  if (firstMeasure || !isMapPanned.value) {
    mapZoom.value = fitZ
  }
  cv.width = Math.round(cw * dpr)
  cv.height = Math.round(ch * dpr)
  cv.style.width = cw + 'px'
  cv.style.height = ch + 'px'
  ctx = cv.getContext('2d')
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  markAtlasDirty()
}

watch(theme, () => {
  markAtlasDirty()
})

/* HUD 显隐 */

const hudVisible = ref(true)
const HUD_POS_KEY = 'honk.overview.hud.v1'

function loadHudState() {
  try {
    const raw = localStorage.getItem(HUD_POS_KEY)
    if (raw) {
      const parsed = JSON.parse(raw)
      if (parsed && typeof parsed === 'object') return parsed
    }
  } catch {}
  return {}
}

const savedHud = loadHudState()
const hudOffsets = ref({
  tl: savedHud.offsets?.tl || { x: 0, y: 0 },
  tr: savedHud.offsets?.tr || { x: 0, y: 0 },
  bl: savedHud.offsets?.bl || { x: 0, y: 0 },
  br: savedHud.offsets?.br || { x: 0, y: 0 },
})
const hudCollapsed = ref({
  tl: !!savedHud.collapsed?.tl,
  tr: !!savedHud.collapsed?.tr,
  bl: !!savedHud.collapsed?.bl,
  br: !!savedHud.collapsed?.br,
})
const draggingKey = ref(null)

function persistHudState() {
  try {
    localStorage.setItem(
      HUD_POS_KEY,
      JSON.stringify({ offsets: hudOffsets.value, collapsed: hudCollapsed.value })
    )
  } catch {}
}

function toggleHudCollapse(key) {
  hudCollapsed.value[key] = !hudCollapsed.value[key]
  persistHudState()
}

function resetHudLayout() {
  hudOffsets.value = {
    tl: { x: 0, y: 0 },
    tr: { x: 0, y: 0 },
    bl: { x: 0, y: 0 },
    br: { x: 0, y: 0 },
  }
  hudCollapsed.value = { tl: false, tr: false, bl: false, br: false }
  hudVisible.value = true
  persistHudState()
}

const hasCustomHudOffset = computed(() => {
  return Object.values(hudOffsets.value).some((o) => o.x !== 0 || o.y !== 0)
})

function hudStyle(key) {
  const o = hudOffsets.value[key] || { x: 0, y: 0 }
  if (!o.x && !o.y) return {}
  return {
    transform: `translate3d(${o.x}px, ${o.y}px, 0)`,
  }
}

let dragSession = null

function startHudDrag(key, e) {
  if (e.button !== undefined && e.button !== 0) return
  if (e.target?.closest('button')) return
  const pt = e.touches ? e.touches[0] : e
  const cur = hudOffsets.value[key] || { x: 0, y: 0 }
  dragSession = {
    key,
    startX: pt.clientX,
    startY: pt.clientY,
    origX: cur.x,
    origY: cur.y,
  }
  draggingKey.value = key
  window.addEventListener('mousemove', onHudDragMove)
  window.addEventListener('mouseup', onHudDragEnd)
  window.addEventListener('touchmove', onHudDragMove, { passive: false })
  window.addEventListener('touchend', onHudDragEnd)
}

function onHudDragMove(e) {
  if (!dragSession) return
  if (e.cancelable) e.preventDefault()
  const pt = e.touches ? e.touches[0] : e
  const dx = pt.clientX - dragSession.startX
  const dy = pt.clientY - dragSession.startY
  hudOffsets.value[dragSession.key] = {
    x: Math.round(dragSession.origX + dx),
    y: Math.round(dragSession.origY + dy),
  }
}

function onHudDragEnd() {
  if (!dragSession) return
  dragSession = null
  draggingKey.value = null
  persistHudState()
  window.removeEventListener('mousemove', onHudDragMove)
  window.removeEventListener('mouseup', onHudDragEnd)
  window.removeEventListener('touchmove', onHudDragMove)
  window.removeEventListener('touchend', onHudDragEnd)
}

/* 流量迷你走势 */
const tickerPaused = ref(false)
const sparkPath = computed(() => {
  const s = data.traffic || []
  if (s.length < 2) return ''
  const vals = s.slice(-40).map((x) => num(x.download_bytes_per_second))
  const max = Math.max(1, ...vals)
  return vals
    .map((v, i) => {
      const x = (i / (vals.length - 1)) * 68
      const y = 16 - (v / max) * 13
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`
    })
    .join(' ')
})

onMounted(async () => {
  resize()
  ro = new ResizeObserver(() => resize())
  if (stageRef.value) ro.observe(stageRef.value)
  drawFrame()
  if (!data.runtime || !data.nodes.length) await data.refreshAll()
  else await Promise.allSettled([data.refreshNodes(), data.refreshGroups()])
})

onUnmounted(() => {
  onHudDragEnd()
  cancelAnimationFrame(raf)
  if (ro) ro.disconnect()
  if (toastTimer) clearTimeout(toastTimer)
})
</script>

<template>
  <div class="canvas-stage" ref="stageRef">
    <canvas
      ref="canvasRef"
      class="bg-canvas"
      @pointerdown="onMapPointerDown"
      @wheel="onMapWheel"
      @mousemove="onCanvasMove"
      @mouseleave="hoverNodeId = null"
      @click="onCanvasClick"
    ></canvas>
    <div class="vignette"></div>

    <!-- 顶部合并滚动状态栏（合并原 4 个小卡片：流量态势 + 运行时 + 出站流量 + 活跃连接） -->
    <div
      class="top-ticker-bar"
      :class="{ paused: tickerPaused }"
      @click="tickerPaused = !tickerPaused"
      :title="tickerPaused ? '已暂停滚动 · 点击继续' : '悬停或点击可暂停滚动'"
    >
      <div class="ticker-fixed">
        <div class="brand-chip">
          <span class="dot"></span>
          <span>{{ consoleShortName }} / {{ gatewayHost }}</span>
          <span v-if="switchToast" class="switch-toast">{{ switchToast }}</span>
        </div>

        <span class="t-sep"></span>

        <div class="traffic-inline">
          <span class="t-rate down" title="实时下行速率">
            <i>↓</i>
            <b>{{ downParts.v }}</b>
            <em>{{ downParts.u === 'B' ? 'B/s' : downParts.u + '/s' }}</em>
          </span>
          <span class="t-rate up" title="实时上行速率">
            <i>↑</i>
            <b>{{ upParts.v }}</b>
            <em>{{ upParts.u === 'B' ? 'B/s' : upParts.u + '/s' }}</em>
          </span>
          <span class="t-rate total" title="累计下行流量">
            <em>累计</em>
            <b>{{ totalDownParts.v }}</b>
            <em>{{ totalDownParts.u }}</em>
          </span>
          <svg v-if="sparkPath" class="mini-spark" viewBox="0 0 68 18" preserveAspectRatio="none">
            <path
              :d="sparkPath"
              fill="none"
              :stroke="theme === 'light' ? 'var(--accent)' : '#6d8ae4'"
              stroke-width="1.35"
              vector-effect="non-scaling-stroke"
            />
          </svg>
          <button
            type="button"
            class="t-conn-pill"
            :class="{ active: connPanelOpen }"
            title="展开活跃连接与流记录面板"
            @click.stop="toggleConnPanel"
          >{{ connCount }} 连接</button>
        </div>
      </div>

      <div class="ticker-viewport">
        <div class="ticker-track">
          <div class="ticker-group" v-for="dup in 2" :key="dup" :aria-hidden="dup === 2">
            <!-- ① 运行时 -->
            <span class="tk-sec">
              <b class="tk-tag">运行时</b>
              <span class="tk-kv"><em>时长</em> {{ uptimeText }}</span>
              <i class="tk-dot">·</i>
              <span class="tk-kv"><em>进程内存</em> {{ memMB }} MB</span>
              <i class="tk-dot">·</i>
              <span class="tk-kv"><em>eBPF</em> {{ ebpfMB }} MB</span>
              <i class="tk-dot">·</i>
              <span class="tk-kv tk-ok">{{ datapathText }}</span>
            </span>

            <span class="tk-div">|</span>

            <!-- ② 出站流量 -->
            <span class="tk-sec">
              <b class="tk-tag">出站流量</b>
              <template v-if="outList.length">
                <span class="tk-out" v-for="o in outList" :key="dup + '_' + o.name">
                  <i
                    class="bullet"
                    :style="{
                      background:
                        o.name === 'direct'
                          ? theme === 'light'
                            ? '#1ca664'
                            : '#529665'
                          : theme === 'light'
                            ? '#c98500'
                            : '#d99a38',
                    }"
                  ></i>
                  <span class="tk-out-name">{{ o.name }}</span>
                  <span v-if="o.name === 'Proxy' && activeInfo.name !== '—'" class="proxy-bind">
                    → <NodeFlag v-if="activeInfo.flag" :code="activeInfo.flag" class="tk-inline-flag" />{{ activeInfo.name }}
                  </span>
                  <span class="tk-out-val">{{ fmtBytes(o.down) }}</span>
                </span>
              </template>
              <span v-else class="tk-empty">暂无出站数据</span>
            </span>

            <span class="tk-div">|</span>

            <!-- ③ 活跃连接 -->
            <span class="tk-sec">
              <b class="tk-tag">活跃连接</b>
              <template v-if="connList.length">
                <span class="tk-conn" v-for="(c, i) in connList" :key="dup + '_c_' + i">
                  <i class="cdot"></i>
                  <span class="tk-host">{{ c.host }}</span>
                  <span class="aspill">{{ c.outbound }}</span>
                  <span class="tk-val">{{ c.payload }}</span>
                </span>
              </template>
              <span v-else class="tk-empty">暂无活跃连接</span>
            </span>

            <span class="tk-div">|</span>
          </div>
        </div>
      </div>
    </div>

    <!-- 空节点引导提示条 -->
    <div v-if="showEmptyNodesGuide" class="empty-nodes-banner" role="status">
      <div class="enb-body">
        <span class="enb-dot" aria-hidden="true"></span>
        <span class="enb-text">尚未配置任何代理节点：国内与局域网流量正常直连，海外流量暂不可用。前往「节点」添加节点或导入订阅。</span>
      </div>
      <div class="enb-actions">
        <button type="button" class="enb-btn primary" @click="router.push('/nodes')">前往「节点」</button>
        <button type="button" class="enb-btn" @click="router.push({ path: '/nodes', query: { sub: '1' } })">导入订阅</button>
      </div>
    </div>

    <!-- 活跃连接 / 最近流记录 (Flows) 浮层面板 -->
    <aside v-if="connPanelOpen" class="conn-inspector" @click.stop>
      <div class="ci-head">
        <div class="ci-tabs" role="tablist">
          <button
            type="button"
            class="ci-tab"
            :class="{ active: connPanelTab === 'active' }"
            @click="switchConnTab('active')"
          >
            活跃连接 <span class="ci-count">{{ activeConnRows.length }}</span>
          </button>
          <button
            type="button"
            class="ci-tab"
            :class="{ active: connPanelTab === 'flows' }"
            @click="switchConnTab('flows')"
          >
            最近流记录 <span class="ci-count">{{ flowRows.length }}</span>
          </button>
        </div>
        <div class="ci-actions">
          <button
            v-if="connPanelTab === 'active' && connFilter.trim()"
            type="button"
            class="ci-btn danger"
            :disabled="closingAllConns || !filteredConnRows.length"
            @click="doCloseFilteredConnections"
          >
            {{ closingAllConns ? '断开中…' : `断开筛选 (${filteredConnRows.length})` }}
          </button>
          <button
            v-if="connPanelTab === 'active'"
            type="button"
            class="ci-btn danger"
            :disabled="closingAllConns || !activeConnRows.length"
            @click="doCloseAllConnections"
          >
            {{ closingAllConns ? '断开中…' : '全部断开' }}
          </button>
          <button
            type="button"
            class="ci-btn"
            :disabled="flowsLoading"
            @click="connPanelTab === 'flows' ? loadFlows() : data.refreshConnections()"
          >
            {{ flowsLoading ? '…' : '刷新' }}
          </button>
          <button type="button" class="ci-close" title="关闭面板" @click="connPanelOpen = false">×</button>
        </div>
      </div>

      <div v-if="connPanelTab === 'active'" class="ci-filter-bar">
        <input
          v-model="connFilter"
          class="ci-filter-input"
          type="text"
          aria-label="筛选活跃连接"
          placeholder="筛选域名、来源设备 IP、出站或协议 (tcp/udp)…"
        />
        <span v-if="connFilter.trim()" class="ci-filter-meta mono">
          {{ filteredConnRows.length }}/{{ activeConnRows.length }}
        </span>
        <button
          v-if="connFilter.trim()"
          type="button"
          class="ci-filter-clear"
          title="清除筛选"
          @click="connFilter = ''"
        >
          清除
        </button>
      </div>

      <div v-if="connMsg" class="ci-msg">{{ connMsg }}</div>

      <div class="ci-body">
        <template v-if="connPanelTab === 'active'">
          <table v-if="filteredConnRows.length" class="ci-table">
            <thead>
              <tr>
                <th>目标</th>
                <th style="width: 64px">协议</th>
                <th style="width: 98px">出站</th>
                <th style="width: 84px; text-align: right">流量</th>
                <th style="width: 68px; text-align: right">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="c in filteredConnRows" :key="c.key" class="ci-row">
                <td class="ci-host-cell">
                  <div
                    class="ci-host mono"
                    :title="c.dest && c.dest !== c.host ? `${c.host} (${c.dest})` : c.host"
                  >
                    {{ c.host }}
                  </div>
                  <div v-if="c.srcIp" class="ci-sub mono">{{ c.srcIp }}</div>
                </td>
                <td>
                  <span class="ci-pill mono" :class="c.protocol === 'UDP' ? 'proto-udp' : 'proto-tcp'">
                    {{ c.protocol }}
                  </span>
                </td>
                <td>
                  <span class="ci-pill ci-out-pill mono" :class="`out-${c.outboundKind}`" :title="c.outbound">
                    {{ c.outbound }}
                  </span>
                </td>
                <td class="mono ci-val">{{ c.payload }}</td>
                <td class="ci-act-cell">
                  <button
                    type="button"
                    class="ci-row-btn danger"
                    :disabled="!c.id || closingConnId === c.id"
                    @click="doCloseConnection(c)"
                  >
                    {{ closingConnId === c.id ? '…' : '断开' }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ci-empty">
            {{ connFilter.trim() ? '无匹配筛选条件的活跃连接' : '暂无活跃连接' }}
          </div>
        </template>

        <template v-else>
          <table v-if="flowRows.length" class="ci-table">
            <thead>
              <tr>
                <th>目标地址</th>
                <th style="width: 64px">协议</th>
                <th>命中规则</th>
                <th style="width: 98px">出站</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="f in flowRows" :key="f.key">
                <tr
                  class="ci-flow-row"
                  :class="{ expanded: expandedFlowKey === f.key }"
                  title="点击展开流记录详情"
                  @click="toggleFlowDetail(f)"
                >
                  <td class="mono ci-host" :title="f.dest">
                    <span class="ci-caret">{{ expandedFlowKey === f.key ? '▾' : '▸' }}</span>{{ f.dest }}
                  </td>
                  <td>
                    <span class="ci-pill mono" :class="f.protocol === 'UDP' ? 'proto-udp' : 'proto-tcp'">
                      {{ f.protocol }}
                    </span>
                  </td>
                  <td class="mono ci-rule" :title="f.rule">{{ f.rule }}</td>
                  <td>
                    <span class="ci-pill ci-out-pill mono" :class="`out-${classifyOutbound(f.outbound)}`" :title="f.outbound">
                      {{ f.outbound }}
                    </span>
                  </td>
                </tr>
                <tr v-if="expandedFlowKey === f.key" class="ci-detail-row">
                  <td colspan="4">
                    <div class="ci-detail-box">
                      <div v-if="flowDetailLoading === f.key" class="ci-detail-loading">
                        正在加载流记录详情…
                      </div>
                      <div v-if="flowDetailError[f.key]" class="ci-detail-warn">
                        {{ flowDetailError[f.key] }}（以下展示摘要字段）
                      </div>
                      <div class="ci-detail-grid">
                        <div class="ci-kv">
                          <span class="k">状态</span>
                          <span class="v mono">{{ resolveFlowDetail(f).status }}</span>
                        </div>
                        <div class="ci-kv">
                          <span class="k">耗时</span>
                          <span class="v mono">{{ resolveFlowDetail(f).duration }}</span>
                        </div>
                        <div class="ci-kv">
                          <span class="k">来源</span>
                          <span class="v mono">{{ resolveFlowDetail(f).src }}</span>
                        </div>
                        <div class="ci-kv">
                          <span class="k">目标</span>
                          <span class="v mono">{{ resolveFlowDetail(f).dst }}</span>
                        </div>
                        <div class="ci-kv">
                          <span class="k">域名 / 进程</span>
                          <span class="v mono">{{ resolveFlowDetail(f).hostProc }}</span>
                        </div>
                        <div class="ci-kv">
                          <span class="k">流量 (上/下)</span>
                          <span class="v mono">{{ resolveFlowDetail(f).trafficText }}</span>
                        </div>
                        <div class="ci-kv wide">
                          <span class="k">命中规则</span>
                          <span class="v mono">{{ resolveFlowDetail(f).rule }}</span>
                        </div>
                        <div class="ci-kv wide">
                          <span class="k">出站链路</span>
                          <span class="v mono">{{ resolveFlowDetail(f).outbound }}</span>
                        </div>
                      </div>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
          <div v-else class="ci-empty">{{ flowsLoading ? '正在加载流记录…' : '暂无最近流记录' }}</div>
        </template>
      </div>
    </aside>

    <div class="bottom-dock">
      <div class="dock-left" title="当前 Proxy 主出站节点">
        <span class="pulse-dot"></span>
        <span class="dock-active-wrap">
          出站:
          <NodeFlag v-if="activeInfo.flag" :code="activeInfo.flag" class="dock-active-flag" />
          <strong>{{ activeInfo.name }}</strong>
          <template v-if="activeInfo.label"> · {{ activeInfo.label }}</template>
          <template v-if="activeInfo.ms != null"> · {{ activeInfo.ms }}ms</template>
        </span>
      </div>

      <div class="dock-nodes" v-if="allNodes.length">
        <button
          v-for="n in allNodes"
          :key="n.id"
          class="dock-node-pill"
          :class="{ active: n.active, home: n.gold }"
          :title="n.active ? '当前主出口: ' + n.name : '点击秒切至 ' + n.name + (n.fullRegion ? ' (' + n.fullRegion + ')' : '')"
          @click="quickSwitch(n)"
        >
          <i class="ndot" :class="{ active: n.active, home: n.gold, bad: n.ok === false }"></i>
          <NodeFlag :code="n.flag" class="dock-pill-flag" />
          <span>{{ n.name }}</span>
          <em v-if="n.ms != null">{{ Math.round(n.ms) }}ms</em>
        </button>
      </div>

      <div class="dock-legend">
        <span><i style="background:var(--tier-gia)"></i>主出站</span>
        <span><i style="background:var(--tier-cmi)"></i>机房</span>
        <span><i style="background:var(--tier-home)"></i>家宽</span>
      </div>
      <div class="dock-zoom-group" role="group" aria-label="地图缩放">
        <button type="button" class="dock-zoom-btn" title="缩小地图" @click="zoomOverviewBy(-0.35)">−</button>
        <button type="button" class="dock-zoom-btn" title="放大地图" @click="zoomOverviewBy(0.35)">+</button>
        <button v-if="isMapPanned" type="button" class="dock-zoom-btn reset" title="复位视角" @click="resetMapView">复位</button>
      </div>
      <button
        class="dock-btn"
        :class="{ active: connPanelOpen }"
        title="查看并管理活跃连接与最近流记录"
        @click="toggleConnPanel"
      >
        连接/流
      </button>
      <button class="dock-btn" title="进入节点管理页面" @click="router.push('/nodes')">
        节点页
      </button>
    </div>
  </div>
</template>

<style scoped>
.canvas-stage {
  position: relative;
  flex: 1 1 auto;
  height: 100%;
  min-height: 100%;
  overflow: hidden;
  background: #080d14;
}

.bg-canvas {
  position: absolute;
  inset: 0;
  z-index: 2;
  display: block;
  touch-action: none;
}

.vignette {
  position: absolute;
  inset: 0;
  z-index: 3;
  pointer-events: none;
  background:
    radial-gradient(1400px 800px at 50% 45%, transparent 52%, rgba(8, 12, 18, 0.22) 100%);
}

/* 顶部合并状态滚动条（毛玻璃胶囊衬底，避免与高清地图标注互相干扰） */
.top-ticker-bar {
  position: absolute;
  left: 14px;
  right: 14px;
  top: 10px;
  z-index: 20;
  height: 30px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 12px;
  background: rgba(16, 20, 26, 0.78);
  border: 1px solid var(--line-soft);
  border-radius: 999px;
  box-shadow: 0 4px 16px rgba(0, 0, 0, 0.24);
  backdrop-filter: blur(12px);
  -webkit-backdrop-filter: blur(12px);
  font-size: var(--fs-xs);
  font-family: var(--mono);
  color: var(--ink-2);
  opacity: 0.94;
  text-shadow: none;
  transition: opacity 0.18s ease, background 0.18s ease;
  overflow: hidden;
  cursor: pointer;
  user-select: none;
}

.top-ticker-bar:hover,
.top-ticker-bar.paused {
  background: rgba(18, 23, 30, 0.88);
  border-color: var(--line);
  opacity: 1;
}

.ticker-fixed {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 0 0 auto;
  white-space: nowrap;
}

.brand-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--ink);
  font-weight: 600;
}

.brand-chip .dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--ok);
  box-shadow: 0 0 5px rgba(82, 150, 101, 0.75);
}

.t-sep {
  width: 1px;
  height: 11px;
  background: rgba(255, 255, 255, 0.12);
}

.traffic-inline {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.t-rate {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
  font-variant-numeric: tabular-nums;
}

.t-rate i {
  font-style: normal;
  font-size: var(--fs-2xs);
  opacity: 0.75;
}

.t-rate b {
  font-weight: 600;
  font-size: var(--fs-2xs);
}

.t-rate em {
  font-style: normal;
  font-size: var(--fs-2xs);
  color: rgba(160, 172, 186, 0.62);
}

.t-rate.down {
  color: rgba(126, 152, 238, 0.88);
}

.t-rate.up {
  color: rgba(223, 118, 78, 0.88);
}

.t-rate.total b {
  color: rgba(220, 228, 236, 0.82);
}

.mini-spark {
  width: 48px;
  height: 12px;
  overflow: visible;
  opacity: 0.65;
}

.t-conn-pill {
  padding: 2px 7px;
  color: rgba(160, 172, 186, 0.85);
  font-size: var(--fs-2xs);
  border-radius: 999px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  background: rgba(255, 255, 255, 0.04);
  cursor: pointer;
  line-height: 1.3;
}
.t-conn-pill:hover,
.t-conn-pill.active {
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line));
  background: var(--accent-wash);
}

.ticker-viewport {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  position: relative;
  -webkit-mask-image: linear-gradient(90deg, transparent 0%, #000 4%, #000 94%, transparent 100%);
  mask-image: linear-gradient(90deg, transparent 0%, #000 4%, #000 94%, transparent 100%);
}

.ticker-track {
  display: inline-flex;
  align-items: center;
  white-space: nowrap;
  will-change: transform;
  animation: overviewTicker 42s linear infinite;
}

.top-ticker-bar:hover .ticker-track,
.top-ticker-bar.paused .ticker-track {
  animation-play-state: paused;
}

@keyframes overviewTicker {
  0% {
    transform: translate3d(0, 0, 0);
  }
  100% {
    transform: translate3d(-50%, 0, 0);
  }
}

.ticker-group {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  padding-right: 12px;
}

.tk-sec {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  background: transparent;
}

.tk-tag {
  font-size: var(--fs-2xs);
  font-weight: 600;
  padding: 0 3px;
  background: transparent;
  border: none;
  color: rgba(154, 174, 236, 0.78);
}

.tk-kv {
  color: rgba(190, 200, 212, 0.66);
  font-size: var(--fs-2xs);
}

.tk-kv em {
  font-style: normal;
  color: rgba(150, 162, 176, 0.56);
  margin-right: 2px;
}

.tk-ok {
  color: rgba(132, 210, 153, 0.78);
}

.tk-dot {
  font-style: normal;
  color: rgba(160, 172, 186, 0.38);
}

.tk-div {
  color: rgba(255, 255, 255, 0.14);
}

.tk-out {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  background: transparent;
}

.tk-out-name {
  color: rgba(190, 200, 212, 0.68);
  background: transparent;
}

.tk-out-val {
  color: rgba(220, 228, 236, 0.78);
  font-weight: 600;
  background: transparent;
}

.tk-conn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  background: transparent;
}

.tk-host {
  color: rgba(190, 200, 212, 0.64);
  background: transparent;
}

.tk-val {
  color: rgba(150, 162, 176, 0.56);
  font-size: var(--fs-2xs);
}

.tk-empty {
  color: rgba(150, 162, 176, 0.52);
  font-size: var(--fs-2xs);
}

.bullet {
  width: 4px;
  height: 4px;
  border-radius: 50%;
  display: inline-block;
  opacity: 0.85;
}

.cdot {
  width: 3.5px;
  height: 3.5px;
  border-radius: 50%;
  background: var(--ok);
  opacity: 0.75;
  flex: 0 0 auto;
}

.aspill {
  padding: 0 3px;
  color: rgba(217, 154, 56, 0.78);
  font-size: var(--fs-2xs);
}

.bottom-dock {
  position: absolute;
  left: 50%;
  bottom: 14px;
  transform: translateX(-50%);
  z-index: 30;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 6px 14px;
  background: rgba(20, 24, 28, 0.78);
  border: 1px solid var(--line-soft);
  border-radius: 999px;
  backdrop-filter: blur(14px);
  -webkit-backdrop-filter: blur(14px);
  font-size: var(--fs-xs);
  font-family: var(--mono);
  color: var(--ink-2);
  white-space: nowrap;
}

.dock-left {
  display: flex;
  align-items: center;
  gap: 6px;
}

.pulse-dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--gold);
  box-shadow: 0 0 7px rgba(217, 154, 56, 0.8);
}

.dock-legend {
  display: flex;
  align-items: center;
  gap: 9px;
  font-size: var(--fs-2xs);
  color: var(--ink-3);
}

.dock-legend span {
  display: flex;
  align-items: center;
  gap: 4px;
}

.dock-legend i {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  display: inline-block;
}

.dock-btn {
  padding: 2px 9px;
  font-size: var(--fs-2xs);
  border-radius: 999px;
  background: transparent;
  border: 1px solid var(--line);
  color: var(--ink-2);
  cursor: pointer;
}

.dock-btn:hover {
  border-color: var(--accent);
  color: var(--ink);
}

.dock-nodes {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 0 6px;
  border-left: 1px solid var(--line-soft);
  border-right: 1px solid var(--line-soft);
}

.dock-node-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid transparent;
  background: rgba(255, 255, 255, 0.04);
  color: var(--ink-2);
  font-size: var(--fs-2xs);
  font-family: var(--mono);
  cursor: pointer;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.dock-node-pill:hover {
  background: rgba(255, 255, 255, 0.09);
  border-color: var(--line);
  color: var(--ink);
}

.dock-node-pill.active {
  background: rgba(217, 154, 56, 0.16);
  border-color: rgba(217, 154, 56, 0.55);
  color: #f3c878;
  font-weight: 600;
}

.dock-node-pill em {
  font-style: normal;
  font-size: var(--fs-2xs);
  opacity: 0.72;
}

.ndot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: #5c74c7;
  display: inline-block;
}

.ndot.home {
  background: #42b86a;
}

.ndot.active {
  background: #d99a38;
  box-shadow: 0 0 6px rgba(217, 154, 56, 0.9);
}

.ndot.bad {
  background: var(--bad);
}

.switch-toast {
  margin-left: 6px;
  padding: 1px 7px;
  border-radius: 999px;
  background: rgba(82, 150, 101, 0.2);
  border: 1px solid rgba(82, 150, 101, 0.5);
  color: #9be4b0;
  font-size: var(--fs-2xs);
}

.proxy-bind {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  color: rgba(235, 174, 78, 0.82);
  padding: 0 2px;
}

.tk-inline-flag {
  width: 13px;
  height: 9px;
  border-radius: 1.5px;
  box-shadow: 0 0 0 0.6px rgba(255, 255, 255, 0.22);
}

.dock-active-wrap {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.dock-active-flag {
  width: 15px;
  height: 10.5px;
  border-radius: 2px;
  box-shadow: 0 0 0 0.7px rgba(255, 255, 255, 0.22);
}

.dock-pill-flag {
  width: 14px;
  height: 10px;
  border-radius: 2px;
  box-shadow: 0 0 0 0.7px rgba(255, 255, 255, 0.2);
}

html[data-theme="light"] .tk-inline-flag,
html[data-theme="light"] .dock-active-flag,
html[data-theme="light"] .dock-pill-flag {
  box-shadow: 0 0 0 0.7px rgba(15, 23, 42, 0.16);
}

.dock-zoom-group {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding-left: 6px;
  border-left: 1px solid var(--line-soft);
}

.dock-zoom-btn {
  height: 20px;
  min-width: 22px;
  padding: 0 6px;
  font-size: var(--fs-2xs);
  line-height: 1;
  border-radius: 999px;
  background: transparent;
  border: 1px solid var(--line);
  color: var(--ink-2);
  cursor: pointer;
}

.dock-zoom-btn:hover {
  border-color: var(--accent);
  color: var(--ink);
}

.dock-zoom-btn.reset {
  color: var(--accent);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

/* ---------------- 日间浅色主题覆盖 ---------------- */
html[data-theme="light"] .canvas-stage {
  background: #dce4ee;
}

html[data-theme="light"] .world-tiles {
  filter: contrast(1.06) brightness(0.99) saturate(0.85);
  opacity: 1;
}

html[data-theme="light"] .vignette {
  background: radial-gradient(1300px 760px at 50% 45%, transparent 52%, rgba(148, 163, 184, 0.22) 100%);
}

html[data-theme="light"] .bottom-dock {
  background: rgba(255, 255, 255, 0.9);
  border-color: var(--line);
  box-shadow: 0 4px 20px rgba(15, 23, 42, 0.08);
}

html[data-theme="light"] .top-ticker-bar {
  background: rgba(255, 255, 255, 0.86);
  border-color: var(--line-soft);
  box-shadow: 0 2px 12px rgba(15, 23, 42, 0.06);
  backdrop-filter: blur(12px);
  -webkit-backdrop-filter: blur(12px);
  text-shadow: none;
}

html[data-theme="light"] .top-ticker-bar:hover,
html[data-theme="light"] .top-ticker-bar.paused {
  background: rgba(255, 255, 255, 0.94);
  border-color: var(--line);
}

html[data-theme="light"] .brand-chip .dot {
  box-shadow: 0 0 5px rgba(28, 166, 100, 0.5);
}

html[data-theme="light"] .t-sep {
  background: rgba(15, 23, 42, 0.14);
}

html[data-theme="light"] .tk-div {
  color: rgba(15, 23, 42, 0.14);
}

html[data-theme="light"] .t-rate em,
html[data-theme="light"] .t-conn-pill,
html[data-theme="light"] .tk-kv em,
html[data-theme="light"] .tk-val,
html[data-theme="light"] .tk-empty,
html[data-theme="light"] .tk-dot {
  color: #64748b;
}

html[data-theme="light"] .t-rate.down {
  color: #1d58d8;
}

html[data-theme="light"] .t-rate.up {
  color: #c2410c;
}

html[data-theme="light"] .t-rate.total b {
  color: #0f172a;
}

html[data-theme="light"] .mini-spark {
  opacity: 0.88;
}

html[data-theme="light"] .tk-tag {
  color: #1d58d8;
}

html[data-theme="light"] .tk-kv,
html[data-theme="light"] .tk-out-name,
html[data-theme="light"] .tk-host {
  color: #334155;
}

html[data-theme="light"] .tk-out-val {
  color: #0f172a;
}

html[data-theme="light"] .tk-ok {
  color: #15803d;
}

html[data-theme="light"] .bullet,
html[data-theme="light"] .cdot {
  opacity: 0.95;
}

html[data-theme="light"] .aspill,
html[data-theme="light"] .proxy-bind {
  color: #b45309;
}

html[data-theme="light"] .switch-toast {
  background: rgba(28, 166, 100, 0.12);
  border-color: rgba(28, 166, 100, 0.4);
  color: #15803d;
}

html[data-theme="light"] .pulse-dot {
  box-shadow: 0 0 6px rgba(201, 133, 0, 0.55);
}

html[data-theme="light"] .dock-left strong {
  color: #0f172a;
}

html[data-theme="light"] .dock-node-pill {
  background: rgba(15, 23, 42, 0.045);
  color: var(--ink-2);
}

html[data-theme="light"] .dock-node-pill:hover {
  background: rgba(15, 23, 42, 0.085);
  border-color: var(--line);
  color: var(--ink);
}

html[data-theme="light"] .dock-node-pill.active {
  background: rgba(201, 133, 0, 0.14);
  border-color: rgba(201, 133, 0, 0.48);
  color: #9a5b00;
}

html[data-theme="light"] .ndot {
  background: #2a6df4;
}

html[data-theme="light"] .ndot.home {
  background: #1ca664;
}

html[data-theme="light"] .ndot.active {
  background: #c98500;
  box-shadow: 0 0 6px rgba(201, 133, 0, 0.55);
}

html[data-theme="light"] .ndot.bad {
  background: var(--bad);
}

@media (max-width: 768px) {
  .top-ticker-bar {
    left: 10px;
    right: 10px;
    top: calc(8px + env(safe-area-inset-top));
    height: auto;
    flex-direction: column;
    align-items: stretch;
    gap: 4px;
    padding: 6px 10px;
    border-radius: 12px;
    background: rgba(14, 17, 19, 0.76);
    border: 1px solid var(--line-soft);
    backdrop-filter: blur(12px);
    -webkit-backdrop-filter: blur(12px);
    opacity: 0.96;
    text-shadow: none;
  }

  .top-ticker-bar:hover,
  .top-ticker-bar.paused {
    background: rgba(14, 17, 19, 0.86);
    border: 1px solid var(--line);
  }

  html[data-theme="light"] .top-ticker-bar,
  html[data-theme="light"] .top-ticker-bar:hover,
  html[data-theme="light"] .top-ticker-bar.paused {
    background: rgba(255, 255, 255, 0.88);
    border: 1px solid var(--line);
    box-shadow: 0 3px 14px rgba(15, 23, 42, 0.08);
    backdrop-filter: blur(12px);
    -webkit-backdrop-filter: blur(12px);
    text-shadow: none;
  }

  .ticker-fixed {
    width: 100%;
    min-width: 0;
    justify-content: space-between;
    gap: 8px;
  }

  .brand-chip {
    min-width: 0;
    flex: 1 1 auto;
    overflow: hidden;
  }

  .brand-chip > span:not(.dot):not(.switch-toast) {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .t-sep,
  .mini-spark,
  .t-rate.total {
    display: none;
  }

  .traffic-inline {
    flex: 0 0 auto;
    gap: 6px;
  }

  .ticker-viewport {
    width: 100%;
    border-top: 1px solid rgba(255, 255, 255, 0.07);
    padding-top: 3px;
  }

  html[data-theme="light"] .ticker-viewport {
    border-top-color: rgba(15, 23, 42, 0.08);
  }

  .dock-legend {
    display: none;
  }

  .bottom-dock {
    left: 10px;
    right: 10px;
    bottom: calc(64px + env(safe-area-inset-bottom));
    transform: none;
    width: auto;
    max-width: none;
    border-radius: 14px;
    padding: 8px 10px;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 7px 8px;
    font-size: var(--fs-xs);
    white-space: normal;
    overflow: hidden;
  }

  .dock-left {
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
  }

  .dock-active-wrap {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .dock-btn {
    order: 2;
    flex: 0 0 auto;
    min-height: 30px;
    padding: 4px 10px;
    font-size: var(--fs-xs);
  }

  .dock-nodes {
    order: 3;
    flex: 1 0 100%;
    width: 100%;
    padding: 7px 0 0;
    border-left: none;
    border-right: none;
    border-top: 1px solid var(--line-soft);
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
    scrollbar-width: none;
    gap: 6px;
  }

  .dock-nodes::-webkit-scrollbar {
    display: none;
  }

  .dock-node-pill {
    flex: 0 0 auto;
    min-height: 32px;
    padding: 4px 10px;
    font-size: var(--fs-xs);
  }
}

@media (max-width: 480px) {
  .top-ticker-bar {
    left: 8px;
    right: 8px;
    padding: 5px 9px;
    font-size: var(--fs-2xs);
  }

  .t-conn-pill {
    display: none;
  }

  .t-rate b {
    font-size: var(--fs-2xs);
  }

  .bottom-dock {
    left: 8px;
    right: 8px;
    padding: 7px 9px;
    gap: 6px;
  }

  .dock-left {
    font-size: var(--fs-2xs);
  }

  .dock-node-pill {
    padding: 4px 9px;
    font-size: var(--fs-2xs);
  }
}

/* 活跃连接 / Flows 浮层面板 */
.dock-btn.active {
  border-color: color-mix(in srgb, var(--accent) 60%, var(--line));
  background: var(--accent-wash);
  color: var(--ink);
}

.conn-inspector {
  position: absolute;
  top: 58px;
  right: 16px;
  z-index: 32;
  width: min(680px, calc(100vw - 32px));
  max-height: calc(100% - 136px);
  display: flex;
  flex-direction: column;
  background: var(--panel);
  backdrop-filter: blur(18px);
  -webkit-backdrop-filter: blur(18px);
  border: 1px solid var(--line);
  border-radius: 14px;
  box-shadow: var(--shadow-elevated);
  overflow: hidden;
}

.ci-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--line-soft);
  flex-wrap: wrap;
}

.ci-tabs {
  display: inline-flex;
  gap: 3px;
  background: var(--sunk);
  padding: 3px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
}

.ci-tab {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  padding: 5px 11px;
  font-size: var(--fs-sm);
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
  transition: background 0.15s, color 0.15s;
}

.ci-tab:hover:not(.active) {
  color: var(--ink);
}

.ci-tab.active {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.14);
}

.ci-count {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  padding: 0 5px;
  border-radius: 99px;
  background: rgba(127, 127, 127, 0.14);
}

.ci-tab.active .ci-count {
  background: rgba(255, 255, 255, 0.22);
  color: #fff;
}

.ci-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.ci-btn {
  padding: 5px 11px;
  font-size: var(--fs-xs);
  font-weight: 500;
  border-radius: 7px;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.ci-btn.danger,
.ci-row-btn.danger {
  color: var(--bad);
  border-color: color-mix(in srgb, var(--bad) 36%, transparent);
  background: transparent;
}

.ci-btn.danger:hover:not(:disabled),
.ci-row-btn.danger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--bad) 10%, transparent);
  border-color: var(--bad);
}

.ci-close {
  width: 28px;
  height: 28px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-lg);
  line-height: 1;
  border-radius: 7px;
}

.ci-msg {
  padding: 6px 14px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  background: var(--subtle-fill);
  border-bottom: 1px solid var(--line-soft);
}

.ci-filter-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 14px;
  border-bottom: 1px solid var(--line-soft);
  background: color-mix(in srgb, var(--sunk) 65%, transparent);
}

.ci-filter-input {
  flex: 1 1 auto;
  min-width: 0;
  padding: 6px 11px;
  font-size: var(--fs-sm);
  border-radius: 8px;
}

.ci-filter-meta {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.ci-filter-clear {
  padding: 4px 9px;
  font-size: var(--fs-xs);
  border-radius: 6px;
  flex: 0 0 auto;
  white-space: nowrap;
}

.ci-flow-row {
  cursor: pointer;
  transition: background 0.12s;
}

.ci-flow-row:hover {
  background: var(--subtle-fill);
}

.ci-flow-row.expanded {
  background: var(--accent-wash);
}

.ci-caret {
  display: inline-block;
  width: 12px;
  color: var(--ink-3);
  margin-right: 3px;
}

.ci-detail-row td {
  padding: 0;
  background: var(--sunk);
}

.ci-detail-box {
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ci-detail-loading {
  font-size: var(--fs-xs);
  color: var(--accent);
}

.ci-detail-warn {
  font-size: var(--fs-xs);
  color: var(--warn);
}

.ci-detail-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px 12px;
}

.ci-kv {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.ci-kv.wide {
  grid-column: 1 / -1;
}

.ci-kv .k {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
}

.ci-kv .v {
  font-size: var(--fs-xs);
  color: var(--ink);
  word-break: break-all;
}

.ci-body {
  overflow: auto;
  max-height: 410px;
  padding: 0;
}

.ci-table {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  font-size: var(--fs-sm);
}

.ci-table th,
.ci-table td {
  padding: 7px 12px;
  text-align: left;
  vertical-align: middle;
  border-bottom: 1px solid var(--line-soft);
}

.ci-table th {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--ink-3);
  background: var(--table-th-bg);
  position: sticky;
  top: 0;
  z-index: 1;
  padding-top: 8px;
  padding-bottom: 8px;
}

.ci-row {
  transition: background 0.12s;
}

.ci-row:hover {
  background: var(--subtle-fill);
}

.ci-host-cell {
  min-width: 0;
}

.ci-host,
.ci-rule {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ink);
  font-size: var(--fs-sm);
  font-weight: 500;
}

.ci-sub {
  margin-top: 1px;
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ci-pill {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  padding: 2px 7px;
  border-radius: 5px;
  font-size: var(--fs-2xs);
  font-weight: 600;
  line-height: 1.35;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ci-pill.proto-tcp {
  color: var(--ink-2);
  background: color-mix(in srgb, var(--ink-3) 12%, transparent);
}

.ci-pill.proto-udp {
  color: #b45309;
  background: rgba(245, 158, 11, 0.14);
}

.ci-out-pill.out-proxy {
  color: var(--accent);
  background: var(--accent-wash);
}

.ci-out-pill.out-direct {
  color: #15803d;
  background: rgba(22, 163, 74, 0.12);
}

.ci-out-pill.out-block {
  color: var(--bad);
  background: color-mix(in srgb, var(--bad) 12%, transparent);
}

.ci-val {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  white-space: nowrap;
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.ci-act-cell {
  text-align: right;
  white-space: nowrap;
}

.ci-row-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 3px 10px;
  font-size: var(--fs-xs);
  font-weight: 500;
  line-height: 1.35;
  border-radius: 6px;
  white-space: nowrap;
  flex-shrink: 0;
  transition: background 0.14s, border-color 0.14s;
}

.ci-empty {
  padding: 28px 14px;
  text-align: center;
  font-size: var(--fs-sm);
  color: var(--ink-3);
}

@media (max-width: 768px) {
  .conn-inspector {
    top: auto;
    left: 10px;
    right: 10px;
    bottom: 72px;
    width: auto;
    max-height: 55vh;
  }

  .ci-body {
    max-height: calc(55vh - 64px);
  }
}

.empty-nodes-banner {
  position: absolute;
  top: 46px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 25;
  width: min(760px, calc(100% - 32px));
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 10px 14px;
  border-radius: 12px;
  background: var(--panel);
  backdrop-filter: blur(14px);
  -webkit-backdrop-filter: blur(14px);
  border: 1px solid color-mix(in srgb, var(--warn) 48%, var(--line));
  box-shadow: var(--shadow-elevated);
  color: var(--ink);
  font-size: var(--fs-sm);
}

.enb-body {
  display: flex;
  align-items: center;
  gap: 9px;
  flex: 1 1 320px;
  min-width: 0;
}

.enb-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: 0 0 auto;
  background: var(--warn);
  box-shadow: 0 0 8px color-mix(in srgb, var(--warn) 70%, transparent);
}

.enb-text {
  line-height: 1.45;
  color: var(--ink);
}

.enb-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 0 0 auto;
}

.enb-btn {
  padding: 5px 12px;
  border-radius: 8px;
  font-size: var(--fs-xs);
  font-weight: 500;
  white-space: nowrap;
}

@media (max-width: 768px) {
  .empty-nodes-banner {
    top: calc(84px + env(safe-area-inset-top));
    width: calc(100% - 20px);
    padding: 9px 12px;
  }

  .enb-actions {
    width: 100%;
    justify-content: flex-end;
  }
}
</style>
