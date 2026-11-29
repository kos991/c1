<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useDataStore, num } from '../store'
import { formatNodeDisplayName } from '../nodePresentation'
import { buildClientTopology, resolveReverseLookup } from '../topologyModel'

const props = defineProps({
  runtimeInfo: { type: Object, default: null },
  tuneData: { type: Object, default: null },
  dnsEngine: { type: Object, default: null },
  sysMetrics: { type: Object, default: null },
  sysAvailable: { type: Boolean, default: false },
  sysServiceState: { type: Object, default: null },
  dialMode: { type: String, default: '' },
  engineVer: { type: String, default: '' },
  activeTab: { type: String, default: '' },
  changedCount: { type: Number, default: 0 },
  kernelRunning: { type: Boolean, default: false },
  doctorHasIssues: { type: Boolean, default: false },
  tracedClientIp: { type: String, default: '' },
  reverseEgress: { type: String, default: '' },
  upgradeSummary: {
    type: Object,
    default: () => ({
      coreHasUpdate: false,
      geoHasUpdate: false,
      cnIpMissing: false,
      cnIpGuardActive: false,
      cnIpCount: 0,
      geodataAssetCount: 0,
      totalUpdates: 0,
      coreNodeUpdates: 0,
      dnsNodeNeedsAttention: false,
    }),
  },
  subNodeCount: { type: Number, default: 0 },
  localVmessCount: { type: Number, default: 0 },
  flowEnabled: { type: Boolean, default: true },
  drawerOpen: { type: Boolean, default: false },
  hostKernelText: { type: String, default: '' },
  hostKernelHasUpdate: { type: Boolean, default: false },
  geoUpdated: { type: String, default: '' },
  isSuspended: { type: Boolean, default: false },
  mistgateConfigured: { type: Boolean, default: false },
  isFullscreen: { type: Boolean, default: false },
})

const emit = defineEmits([
  'navigate',
  'route',
  'trace-client',
  'reverse-egress',
  'clear-focus',
  'canvas-blank-click',
  'toggle-flow',
  'toggle-fullscreen',
])

const data = useDataStore()

/* ---------------- 格式化工具 ---------------- */
function formatRate(bytesPerSec) {
  const n = num(bytesPerSec)
  if (!n || n < 0) return '0 B/s'
  if (n < 1024) return `${Math.round(n)} B/s`
  const units = ['KB/s', 'MB/s', 'GB/s', 'TB/s']
  let val = n / 1024
  let idx = 0
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx++
  }
  return `${val.toFixed(val < 10 ? 1 : 0)} ${units[idx]}`
}

function formatBytes(bytes) {
  const n = num(bytes)
  if (!n || n < 0) return '0 B'
  if (n < 1024) return `${Math.round(n)} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let val = n / 1024
  let idx = 0
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx++
  }
  return `${val.toFixed(val < 10 ? 1 : 0)} ${units[idx]}`
}

function truncateText(text, maxChars = 22) {
  const s = String(text || '').trim()
  if (!s) return '—'
  if (s.length <= maxChars) return s
  return `${s.slice(0, maxChars - 1)}…`
}

/* ---------------- 拓扑坐标定义 (POS) ---------------- */
const CONTENT_W = 1172
const CONTENT_H = 500
const MIN_SCALE = 0.48
const MAX_SCALE = 1.6
const DRAWER_WIDTH = 410

const POS = {
  clientsX: 24,
  clientsY: [44, 146, 248, 350],
  clientW: 190,
  clientH: 88,
  host: { x: 274, y: 174, w: 204, h: 116 },
  core: { x: 552, y: 161, w: 224, h: 142 },
  dns: { x: 552, y: 365, w: 224, h: 116 },
  proxy: { x: 898, y: 44, w: 224, h: 100 },
  direct: { x: 898, y: 164, w: 224, h: 96 },
  block: { x: 898, y: 280, w: 224, h: 96 },
  sub: { x: 898, y: 400, w: 224, h: 74 },
}

/* ---------------- 画布平移与缩放 ---------------- */
const wrapEl = ref(null)
const scale = ref(0.88)
const tx = ref(18)
const ty = ref(16)
const panning = ref(false)
let resizeObs = null

const zoomPct = computed(() => `${Math.round(scale.value * 100)}%`)

const stageStyle = computed(() => ({
  transform: `translate(${tx.value}px, ${ty.value}px) scale(${scale.value})`,
}))

function fitView() {
  const el = wrapEl.value
  if (!el) return
  const r = el.getBoundingClientRect()
  if (r.width < 40 || r.height < 40) return
  const availW = props.drawerOpen && r.width > 900 ? Math.max(360, r.width - DRAWER_WIDTH - 12) : r.width
  const sx = (availW - 40) / CONTENT_W
  const sy = (r.height - 64) / CONTENT_H
  const nextScale = Math.min(0.94, Math.max(0.5, Math.min(sx, sy)))
  scale.value = Number(nextScale.toFixed(3))
  tx.value = Math.round((availW - CONTENT_W * scale.value) / 2)
  ty.value = Math.round((r.height - CONTENT_H * scale.value) / 2 - 4)
}

function zoomBy(delta, pivotClientX = null, pivotClientY = null) {
  const el = wrapEl.value
  const prev = scale.value
  const next = Math.min(MAX_SCALE, Math.max(MIN_SCALE, Number((prev + delta).toFixed(3))))
  if (next === prev) return
  if (el && pivotClientX != null && pivotClientY != null) {
    const r = el.getBoundingClientRect()
    const cx = pivotClientX - r.left
    const cy = pivotClientY - r.top
    const ratio = next / prev
    tx.value = Math.round(cx - (cx - tx.value) * ratio)
    ty.value = Math.round(cy - (cy - ty.value) * ratio)
  }
  scale.value = next
}

function onWheel(e) {
  e.preventDefault()
  zoomBy(e.deltaY < 0 ? 0.08 : -0.08, e.clientX, e.clientY)
}

function onPointerDown(e) {
  if (e.button !== 0) return
  if (e.target.closest?.('.hp-node, .hp-controls, .hp-legend')) return
  const startX = e.clientX
  const startY = e.clientY
  const origTx = tx.value
  const origTy = ty.value
  let moved = false
  panning.value = true

  const onMove = (ev) => {
    const dx = ev.clientX - startX
    const dy = ev.clientY - startY
    if (Math.abs(dx) > 3 || Math.abs(dy) > 3) moved = true
    tx.value = origTx + dx
    ty.value = origTy + dy
  }

  const onUp = () => {
    panning.value = false
    window.removeEventListener('pointermove', onMove)
    window.removeEventListener('pointerup', onUp)
    window.removeEventListener('pointercancel', onUp)
    if (!moved) {
      emit('canvas-blank-click')
    }
  }

  window.addEventListener('pointermove', onMove)
  window.addEventListener('pointerup', onUp)
  window.addEventListener('pointercancel', onUp)
}

onMounted(() => {
  nextTick(() => {
    fitView()
    if (typeof ResizeObserver !== 'undefined' && wrapEl.value) {
      resizeObs = new ResizeObserver(() => {
        fitView()
      })
      resizeObs.observe(wrapEl.value)
    }
  })
})

onBeforeUnmount(() => {
  if (resizeObs) {
    resizeObs.disconnect()
    resizeObs = null
  }
})

defineExpose({ fitView })

/* ---------------- 业务数据聚合 ---------------- */
const clientTopo = computed(() => buildClientTopology(data.connections || [], 4))

const dnsEngineActive = computed(() =>
  Boolean(props.dnsEngine?.installed && props.dnsEngine?.enabled && props.dnsEngine?.service_active)
)

const reverseLookup = computed(() =>
  resolveReverseLookup(props.reverseEgress, clientTopo.value.allClients, {
    dnsEngineActive: dnsEngineActive.value,
  })
)

const isTraceMode = computed(() => Boolean(props.tracedClientIp || props.reverseEgress))

const focusedClients = computed(() => {
  if (props.tracedClientIp) {
    const c = clientTopo.value.byIp.get(props.tracedClientIp)
    return c ? [c] : []
  }
  if (props.reverseEgress) {
    return reverseLookup.value.matchedClients
  }
  return clientTopo.value.allClients
})

const focusedIpSet = computed(() => new Set(focusedClients.value.map((c) => c.ip)))

const visibleClientCards = computed(() => {
  const list = clientTopo.value.visible
  if (!list.length) return []

  return list.map((c, idx) => {
    const pCnt = c.outboundCounts.proxy || 0
    const dCnt = c.outboundCounts.direct || 0
    const bCnt = c.outboundCounts.block || 0
    const sumCnt = Math.max(1, pCnt + dCnt + bCnt)
    const pPct = Math.round((pCnt / sumCnt) * 100)
    const dPct = Math.round((dCnt / sumCnt) * 100)
    const bPct = bCnt > 0 ? Math.max(6, 100 - pPct - dPct) : 0
    const displayName = c.shortLabel.startsWith('.')
      ? `终端 ${c.shortLabel}`
      : truncateText(c.ip, 16)

    return {
      ...c,
      y: POS.clientsY[idx] ?? 44 + idx * 102,
      displayName,
      rateLabel: c.totalBytes > 0 ? formatBytes(c.totalBytes) : `${c.conns} 连`,
      connLabel: `${c.conns} 连接`,
      pPct,
      dPct,
      bPct,
      selected: props.tracedClientIp === c.ip,
      dimmed: isTraceMode.value && !focusedIpSet.value.has(c.ip),
      litClass:
        props.reverseEgress && focusedIpSet.value.has(c.ip) ? `lit-${props.reverseEgress}` : '',
    }
  })
})

/* 实时速率与汇总 */
const liveUpRate = computed(() => num(data.traffic?.up ?? props.runtimeInfo?.traffic?.rate?.upload_bps))
const liveDownRate = computed(() => num(data.traffic?.down ?? props.runtimeInfo?.traffic?.rate?.download_bps))
const totalRate = computed(() => liveUpRate.value + liveDownRate.value)

const focusedStats = computed(() => {
  const list = focusedClients.value
  let proxyConns = 0
  let directConns = 0
  let blockConns = 0
  let dnsConns = 0
  let proxyBytes = 0
  let directBytes = 0
  let totalBytes = 0
  let totalConns = 0

  for (const c of list) {
    proxyConns += c.outboundCounts.proxy || 0
    directConns += c.outboundCounts.direct || 0
    blockConns += c.outboundCounts.block || 0
    dnsConns += c.outboundCounts.dns || 0
    totalConns += c.conns || 0
    totalBytes += c.totalBytes || 0
    for (const r of c.connections || []) {
      if (r.egressKind === 'proxy') proxyBytes += r.totalBytes || 0
      else if (r.egressKind === 'direct') directBytes += r.totalBytes || 0
    }
  }
  return {
    proxyConns,
    directConns,
    blockConns,
    dnsConns,
    proxyBytes,
    directBytes,
    totalBytes,
    totalConns,
  }
})

const totalActiveConns = computed(() => {
  const fromTopo = clientTopo.value.rows.length
  if (fromTopo > 0) return fromTopo
  return num(props.runtimeInfo?.traffic?.connections?.active ?? props.runtimeInfo?.traffic?.connections?.total)
})

/* ---------------- 节点文案与状态 ---------------- */
// 01 宿主机协议栈
const hostTag = computed(() => {
  if (props.kernelRunning) return { text: '内核升级中', cls: 'tag-dns' }
  if (props.hostKernelHasUpdate) return { text: '内核可升', cls: 'tag-dns' }
  if (props.doctorHasIssues) return { text: '待体检', cls: 'tag-block' }
  if (!props.sysAvailable) return { text: '仅数据面', cls: 'tag-ctrl' }
  return { text: '最新', cls: 'tag-direct' }
})

const hostTuneLine = computed(() => {
  if (!props.sysAvailable) return 'honkd 控制面未连接'
  const t = props.tuneData
  const cc = String(t?.current?.tcp_congestion_control || t?.congestion_control || 'bbr').toUpperCase()
  const qdisc = String(t?.current?.default_qdisc || t?.qdisc || 'fq').toUpperCase()
  const bw = num(t?.params?.bandwidth_mbps || t?.bandwidth_mbps)
  return bw > 0 ? `${cc} / ${qdisc} · ${bw}M` : `${cc} / ${qdisc} · 已就绪`
})

const hostKernelLine = computed(() => {
  const k = String(props.hostKernelText || '').trim()
  if (!k || k === '—') return 'Linux 内核信息探测中'
  return `Linux ${truncateText(k, 18)}`
})

const hostFootVal = computed(() => {
  if (totalRate.value > 0) return formatRate(totalRate.value)
  if (focusedStats.value.totalConns > 0) return `${focusedStats.value.totalConns} 条活跃连接`
  return '0 B/s'
})

// 02 honk-core
const engineVerShort = computed(() => truncateText(props.engineVer || 'honk-core', 14))

const coreTag = computed(() => {
  const u = props.upgradeSummary || {}
  if (u.coreHasUpdate && u.geoHasUpdate) return { text: '核心+规则可升', cls: 'tag-dns' }
  if (u.coreHasUpdate) return { text: '核心可升', cls: 'tag-dns' }
  if (u.geoHasUpdate) return { text: 'GeoData可升', cls: 'tag-dns' }
  return { text: engineVerShort.value, cls: 'tag-proxy' }
})

const coreLanIf = computed(() => {
  const rt = props.runtimeInfo || data.runtime
  const lan = rt?.datapath?.lan_interface || rt?.config?.lan_interface || rt?.lan_interface || 'eth0'
  return truncateText(lan, 10)
})

const coreGeoShort = computed(() => {
  if (props.geoUpdated) {
    const m = String(props.geoUpdated).match(/(\d{1,2}[-/]\d{1,2})/)
    if (m) return m[1]
  }
  const cnt = num(props.upgradeSummary?.geodataAssetCount)
  return cnt > 0 ? `${cnt} 规则库` : '就绪'
})

const coreLine1 = computed(() => `eBPF tcx · ${coreLanIf.value} · ${props.dialMode || 'domain'}`)
const coreLine2 = computed(() => `核心 ${engineVerShort.value} · GeoData ${coreGeoShort.value}`)
const coreLine3 = computed(() => {
  if (props.isSuspended) return '已挂起 · 仅直连放行'
  return `转发中 · ${totalActiveConns.value} 条连接`
})
const coreFootVal = computed(() => `${focusedClients.value.length} 台活跃`)

// 03 mosdns
const dnsTag = computed(() => {
  const u = props.upgradeSummary || {}
  if (u.dnsNodeNeedsAttention) return { text: 'CN IP 可升', cls: 'tag-dns' }
  if (dnsEngineActive.value) return { text: '已最新', cls: 'tag-direct' }
  if (props.dnsEngine?.installed) return { text: '未启用', cls: 'tag-dns' }
  return { text: '内置 DNS', cls: 'tag-ctrl' }
})

const dnsLine1 = computed(() => {
  const eng = props.dnsEngine
  if (eng?.installed) {
    const cnP = eng.cn_port || 5353
    const rmP = eng.remote_port || 5354
    return `CN :${cnP} / 海外 :${rmP}`
  }
  return 'honk-core 内置分流解析'
})

const dnsLine2 = computed(() => {
  const u = props.upgradeSummary || {}
  const cnt = num(u.cnIpCount ?? props.dnsEngine?.cn_ip?.entry_count)
  const guard = Boolean(u.cnIpGuardActive ?? props.dnsEngine?.cn_ip?.guard_active)
  if (cnt > 0) return `CN IP ${cnt.toLocaleString()} 条 · 防污染 ${guard ? 'ON' : 'OFF'}`
  return `防污染 ${guard ? 'ON' : 'OFF'} · 等待规则库`
})

const dnsFootVal = computed(() => {
  if (focusedStats.value.dnsConns > 0) return `${focusedStats.value.dnsConns} 活跃查询`
  const cacheSize = num(props.dnsEngine?.cache_cn_size) + num(props.dnsEngine?.cache_remote_size)
  if (cacheSize > 0) return `缓存 ${Math.round(cacheSize / 1024)}K`
  return dnsEngineActive.value ? 'mosdns 就绪' : '内置解析'
})

const dnsDim = computed(() => Boolean(props.reverseEgress && props.reverseEgress !== 'dns'))

// 04 Proxy 代理出站
const activeNodeObj = computed(() => data.activeNode || null)
const activeNodeName = computed(() => {
  const node = activeNodeObj.value
  if (!node) return '未选择主节点'
  const raw = formatNodeDisplayName(node) || node.name || 'Proxy'
  return truncateText(raw, 18)
})
const activeNodeDelay = computed(() => {
  const node = activeNodeObj.value
  const d = num(node?.delay ?? node?.latency ?? node?.rtt_ms)
  return d > 0 ? `${Math.round(d)}ms` : ''
})

const proxyDim = computed(
  () =>
    (Boolean(props.reverseEgress) && props.reverseEgress !== 'proxy') ||
    (Boolean(props.tracedClientIp) && focusedStats.value.proxyConns === 0)
)
const proxyFootVal = computed(() => {
  if (focusedStats.value.proxyBytes > 0) return formatBytes(focusedStats.value.proxyBytes)
  if (focusedStats.value.proxyConns > 0) return `${focusedStats.value.proxyConns} 连接`
  if (!isTraceMode.value && totalRate.value > 0) return formatRate(totalRate.value)
  return '0 连接'
})

// Direct 国内直连
const directDim = computed(
  () =>
    (Boolean(props.reverseEgress) && props.reverseEgress !== 'direct') ||
    (Boolean(props.tracedClientIp) && focusedStats.value.directConns === 0)
)
const directFootVal = computed(() => {
  if (focusedStats.value.directBytes > 0) return formatBytes(focusedStats.value.directBytes)
  if (focusedStats.value.directConns > 0) return `${focusedStats.value.directConns} 连接`
  return '0 连接'
})

// Block 规则拦截
const blockDim = computed(
  () =>
    (Boolean(props.reverseEgress) && props.reverseEgress !== 'block') ||
    (Boolean(props.tracedClientIp) && focusedStats.value.blockConns === 0)
)
const blockFootVal = computed(() => `${focusedStats.value.blockConns} 条拦截`)

// Mistgate 控制面
const mistgateSubLine = computed(() => {
  if (props.subNodeCount > 0) {
    return `${props.subNodeCount} 订阅节点 · ${props.localVmessCount} 本地 VMess`
  }
  return props.mistgateConfigured
    ? `订阅已配置 · ${props.localVmessCount} 本地 VMess`
    : `未配置订阅 · ${props.localVmessCount} 本地 VMess`
})

/* ---------------- SVG 连线计算 ---------------- */
function cubicPath(x1, y1, x2, y2) {
  const dx = Math.max(28, Math.abs(x2 - x1) * 0.46)
  return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`
}

function labelBoxWidth(text) {
  let units = 0
  for (const ch of String(text || '')) {
    units += (ch.codePointAt(0) || 0) > 0x2e7f ? 1.85 : 1
  }
  return Math.max(54, Math.round(units * 6.8 + 16))
}

const isFlowPaused = computed(() => !props.flowEnabled || props.isSuspended)

const edges = computed(() => {
  const out = []
  const hostInX = POS.host.x
  const hostInY = POS.host.y + POS.host.h / 2
  const hostOutX = POS.host.x + POS.host.w
  const hostOutY = hostInY
  const coreInX = POS.core.x
  const coreInY = POS.core.y + POS.core.h / 2
  const coreOutX = POS.core.x + POS.core.w
  const coreOutY = coreInY

  // 1. LAN 终端 -> 01 宿主机协议栈
  if (visibleClientCards.value.length > 0) {
    for (const c of visibleClientCards.value) {
      const x1 = POS.clientsX + POS.clientW
      const y1 = c.y + POS.clientH / 2
      const active = !isTraceMode.value || focusedIpSet.value.has(c.ip)
      let tone = 'proxy'
      if (props.reverseEgress === 'direct') tone = 'direct'
      else if (props.reverseEgress === 'block') tone = 'block'
      else if (props.reverseEgress === 'dns') tone = 'dns'
      else tone = (c.outboundCounts.proxy || 0) >= (c.outboundCounts.direct || 0) ? 'proxy' : 'direct'

      const width = Math.min(3.4, Math.max(1.6, 1.4 + Math.log10(Math.max(1, c.conns) + 1) * 1.4))
      out.push({
        id: `cli-${c.ip}`,
        d: cubicPath(x1, y1, hostInX - 4, hostInY),
        tone,
        marker: `arr-${tone}`,
        width,
        active,
        flow: true,
        dashed: false,
        rev: false,
      })
    }
  } else {
    // 待机卡虚线连向宿主机（与顶部 44px 对齐）
    out.push({
      id: 'cli-idle',
      d: cubicPath(POS.clientsX + POS.clientW, POS.clientsY[0] + POS.clientH / 2, hostInX - 4, hostInY),
      tone: 'ctrl',
      marker: 'arr-ctrl',
      width: 1.5,
      active: true,
      flow: false,
      dashed: true,
      rev: false,
    })
  }

  // 2. 01 宿主机协议栈 -> 02 honk-core
  const corePipeLabel = totalRate.value > 0 ? formatRate(totalRate.value) : 'TCP/UDP'
  out.push({
    id: 'host-core',
    d: `M ${hostOutX} ${hostOutY} L ${coreInX - 4} ${coreInY}`,
    tone: 'proxy',
    marker: 'arr-proxy',
    width: 2.6,
    active: true,
    flow: true,
    dashed: false,
    rev: false,
    label: corePipeLabel,
    lx: (hostOutX + coreInX) / 2,
    ly: Math.min(hostOutY, coreInY) - 14,
  })

  // 3. 02 honk-core <-> 03 mosdns 双向垂直闭环
  const dnsAct = !props.reverseEgress || props.reverseEgress === 'dns'
  const dnsMidY = (POS.core.y + POS.core.h + POS.dns.y) / 2
  const dnsDownX = POS.core.x + 74
  const dnsUpX = POS.core.x + 150
  out.push({
    id: 'core-dns-down',
    d: `M ${dnsDownX} ${POS.core.y + POS.core.h} L ${dnsDownX} ${POS.dns.y - 4}`,
    tone: 'dns',
    marker: 'arr-dns',
    width: 2,
    active: dnsAct,
    flow: true,
    dashed: false,
    rev: false,
    label: 'DNS 查询',
    lx: POS.core.x + 28,
    ly: dnsMidY,
  })
  out.push({
    id: 'dns-core-up',
    d: `M ${dnsUpX} ${POS.dns.y} L ${dnsUpX} ${POS.core.y + POS.core.h + 4}`,
    tone: 'dns',
    marker: 'arr-dns',
    width: 1.8,
    active: dnsAct,
    flow: true,
    dashed: false,
    rev: true,
    label: '分流回写',
    lx: POS.core.x + 196,
    ly: dnsMidY,
  })

  // 4. 02 honk-core -> 04 Proxy 代理出站
  const egressMidX = Math.round((coreOutX + POS.proxy.x) / 2)
  const pAct = !proxyDim.value && (!props.tracedClientIp || focusedStats.value.proxyConns > 0)
  const pLabel =
    focusedStats.value.proxyConns > 0
      ? `Proxy · ${focusedStats.value.proxyConns}`
      : 'Proxy'
  out.push({
    id: 'core-proxy',
    d: cubicPath(coreOutX, coreOutY - 18, POS.proxy.x - 4, POS.proxy.y + POS.proxy.h / 2),
    tone: 'proxy',
    marker: 'arr-proxy',
    width: focusedStats.value.proxyConns > 0 ? 2.6 : 1.9,
    active: pAct,
    flow: focusedStats.value.proxyConns > 0 || !isTraceMode.value,
    dashed: false,
    rev: false,
    label: pLabel,
    lx: egressMidX,
    ly: 146,
  })

  // 5. 02 honk-core -> Direct 国内直连
  const dAct = !directDim.value && (!props.tracedClientIp || focusedStats.value.directConns > 0)
  const dLabel =
    focusedStats.value.directConns > 0
      ? `Direct · ${focusedStats.value.directConns}`
      : 'Direct'
  out.push({
    id: 'core-direct',
    d: cubicPath(coreOutX, coreOutY, POS.direct.x - 4, POS.direct.y + POS.direct.h / 2),
    tone: 'direct',
    marker: 'arr-direct',
    width: focusedStats.value.directConns > 0 ? 2.4 : 1.8,
    active: dAct,
    flow: focusedStats.value.directConns > 0 || !isTraceMode.value,
    dashed: false,
    rev: false,
    label: dLabel,
    lx: egressMidX,
    ly: 222,
  })

  // 6. 02 honk-core -> Block 规则拦截
  const bAct = !blockDim.value && (!props.tracedClientIp || focusedStats.value.blockConns > 0)
  const bLabel =
    focusedStats.value.blockConns > 0
      ? `DROP · ${focusedStats.value.blockConns}`
      : 'DROP'
  out.push({
    id: 'core-block',
    d: cubicPath(coreOutX, coreOutY + 18, POS.block.x - 4, POS.block.y + POS.block.h / 2),
    tone: 'block',
    marker: 'arr-block',
    width: 1.8,
    active: bAct,
    flow: focusedStats.value.blockConns > 0,
    dashed: false,
    rev: false,
    label: bLabel,
    lx: egressMidX,
    ly: 296,
  })

  // 7. Mistgate 订阅源 -> 04 Proxy（右侧虚线控制面反馈弧）
  const subMidY = POS.sub.y + POS.sub.h / 2
  const proxyMidY = POS.proxy.y + POS.proxy.h / 2
  out.push({
    id: 'sub-proxy-ctrl',
    d: `M ${POS.sub.x + POS.sub.w + 2} ${subMidY} C ${POS.sub.x + POS.sub.w + 38} ${subMidY}, ${POS.proxy.x + POS.proxy.w + 38} ${proxyMidY}, ${POS.proxy.x + POS.proxy.w + 4} ${proxyMidY}`,
    tone: 'ctrl',
    marker: 'arr-ctrl',
    width: 1.5,
    active: !isTraceMode.value,
    flow: false,
    dashed: true,
    rev: false,
  })

  return out.map((e) => ({
    ...e,
    bw: e.label ? labelBoxWidth(e.label) : 0,
  }))
})

const legendItems = [
  { id: 'proxy', label: 'Proxy', dotClass: 'dot-proxy' },
  { id: 'direct', label: 'Direct', dotClass: 'dot-direct' },
  { id: 'dns', label: 'DNS', dotClass: 'dot-dns' },
  { id: 'block', label: 'Block', dotClass: 'dot-block' },
]

watch(
  () => props.drawerOpen,
  () => {
    nextTick(() => fitView())
  }
)
</script>

<template>
  <div
    ref="wrapEl"
    class="hp-canvas-wrap"
    :class="{ panning }"
    @pointerdown="onPointerDown"
    @wheel="onWheel"
  >
    <div class="hp-stage" :style="stageStyle">
      <!-- 区域标题 -->
      <div class="zone-title" :style="{ left: `${POS.clientsX}px`, top: '14px' }">LAN 终端</div>
      <div class="zone-title" :style="{ left: `${POS.host.x}px`, top: '14px' }">网关处理管线</div>
      <div class="zone-title" :style="{ left: `${POS.proxy.x}px`, top: '14px' }">出站分流</div>

      <!-- SVG 连线与流动光束层 -->
      <svg class="hp-svg" viewBox="0 0 1200 540" aria-hidden="true">
        <defs>
          <marker id="arr-proxy" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto-start-reverse">
            <path d="M1 1.5 L9 5 L1 8.5 z" class="arr-fill-proxy" />
          </marker>
          <marker id="arr-direct" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto-start-reverse">
            <path d="M1 1.5 L9 5 L1 8.5 z" class="arr-fill-direct" />
          </marker>
          <marker id="arr-dns" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto-start-reverse">
            <path d="M1 1.5 L9 5 L1 8.5 z" class="arr-fill-dns" />
          </marker>
          <marker id="arr-block" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto-start-reverse">
            <path d="M1 1.5 L9 5 L1 8.5 z" class="arr-fill-block" />
          </marker>
          <marker id="arr-ctrl" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto-start-reverse">
            <path d="M1 1.5 L9 5 L1 8.5 z" class="arr-fill-ctrl" />
          </marker>
        </defs>

        <g>
          <template v-for="edge in edges" :key="edge.id">
            <path
              class="edge-path"
              :class="`edge-stroke-${edge.tone}`"
              :d="edge.d"
              :stroke-width="edge.width"
              :opacity="edge.active ? 0.92 : 0.12"
              :stroke-dasharray="edge.dashed ? '5 5' : undefined"
              :marker-end="edge.marker ? `url(#${edge.marker})` : undefined"
            />
            <path
              v-if="edge.flow && !edge.dashed && edge.active"
              class="edge-flow"
              :class="{ rev: edge.rev, paused: isFlowPaused }"
              :d="edge.d"
              :stroke-width="Math.max(1.3, edge.width - 0.5)"
              :opacity="isFlowPaused ? 0 : 0.68"
            />
            <g v-if="edge.label && edge.active">
              <rect
                class="edge-lbl-bg"
                :x="edge.lx - edge.bw / 2"
                :y="edge.ly - 10"
                :width="edge.bw"
                height="20"
                rx="6"
              />
              <text class="edge-lbl-txt" :x="edge.lx" :y="edge.ly">{{ edge.label }}</text>
            </g>
          </template>
        </g>
      </svg>

      <!-- HTML 拓扑节点卡片层 -->
      <div class="hp-node-layer">
        <!-- 第 1 列：LAN 在线终端 -->
        <template v-if="visibleClientCards.length > 0">
          <div
            v-for="cli in visibleClientCards"
            :key="cli.ip"
            class="hp-node hp-client"
            :class="[{ selected: cli.selected, dim: cli.dimmed }, cli.litClass]"
            :style="{
              left: `${POS.clientsX}px`,
              top: `${cli.y}px`,
              width: `${POS.clientW}px`,
              height: `${POS.clientH}px`,
            }"
            role="button"
            tabindex="0"
            :title="`点击追踪终端 ${cli.ip}`"
            @click.stop="emit('trace-client', cli.ip)"
            @keydown.enter.prevent="emit('trace-client', cli.ip)"
          >
            <div class="cl-row">
              <div class="cl-id-box">
                <div class="cl-name">{{ cli.displayName }}</div>
                <div class="cl-ip mono">{{ cli.ip }}</div>
              </div>
              <div class="cl-rate-box">
                <div class="cl-rate mono">{{ cli.rateLabel }}</div>
                <div class="cl-conns mono">{{ cli.connLabel }}</div>
              </div>
            </div>
            <div class="cl-bar" aria-hidden="true">
              <div class="cl-seg-p" :style="{ width: `${cli.pPct}%` }"></div>
              <div class="cl-seg-d" :style="{ width: `${cli.dPct}%` }"></div>
              <div class="cl-seg-b" :style="{ width: `${cli.bPct}%` }"></div>
            </div>
            <div class="nd-foot cl-foot">
              <span class="mono">P {{ cli.outboundCounts.proxy }} · D {{ cli.outboundCounts.direct }}</span>
              <span class="mono" :class="cli.outboundCounts.block ? 'cl-block-hi' : 'cl-block-zero'">
                B {{ cli.outboundCounts.block }}
              </span>
            </div>
          </div>

          <!-- 超出 4 台终端的紧凑溢出提示胶囊 -->
          <div
            v-if="clientTopo.overflowCount > 0"
            class="hp-node hp-client-overflow"
            :style="{
              left: `${POS.clientsX}px`,
              top: `${POS.clientsY[3] + POS.clientH + 10}px`,
              width: `${POS.clientW}px`,
            }"
            role="button"
            tabindex="0"
            title="还有更多在线终端，点击查看全部代理来源"
            @click.stop="emit('reverse-egress', 'proxy')"
            @keydown.enter.prevent="emit('reverse-egress', 'proxy')"
          >
            <span class="mono">+{{ clientTopo.overflowCount }} 台在线终端</span>
            <span class="nd-hint">全部 →</span>
          </div>
        </template>

        <!-- 无活跃连接时的友好在线待机卡 -->
        <div
          v-else
          class="hp-node hp-client hp-client-idle"
          :style="{
            left: `${POS.clientsX}px`,
            top: '44px',
            width: `${POS.clientW}px`,
            height: `${POS.clientH}px`,
          }"
          role="button"
          tabindex="0"
          title="当前暂无活跃连接，点击跳转概览"
          @click.stop="emit('route', '/overview')"
          @keydown.enter.prevent="emit('route', '/overview')"
        >
          <div class="nd-hd">
            <span class="nd-name">LAN 终端待机</span>
            <span class="nd-tag tag-direct mono">在线</span>
          </div>
          <div class="nd-sub mono">暂无活跃连接流</div>
          <div class="nd-foot cl-foot">
            <span class="mono">0 台活跃</span>
            <span class="nd-hint">概览 →</span>
          </div>
        </div>

        <!-- 第 2 列：01 宿主机协议栈 -->
        <div
          class="hp-node"
          :class="{ selected: activeTab === 'host' }"
          :style="{
            left: `${POS.host.x}px`,
            top: `${POS.host.y}px`,
            width: `${POS.host.w}px`,
            height: `${POS.host.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('navigate', 'host')"
          @keydown.enter.prevent="emit('navigate', 'host')"
        >
          <div class="nd-hd">
            <span class="nd-name"><span class="nd-step mono">01</span><span>宿主机协议栈</span></span>
            <span class="nd-tag mono" :class="hostTag.cls">{{ hostTag.text }}</span>
          </div>
          <div class="nd-sub mono" :title="hostTuneLine">{{ hostTuneLine }}</div>
          <div class="nd-sub mono" :title="hostKernelText">{{ hostKernelLine }}</div>
          <div class="nd-foot">
            <span class="nd-val mono">{{ hostFootVal }}</span>
            <span class="nd-hint">调优 / 内核 <span class="nd-arr">→</span></span>
          </div>
        </div>

        <!-- 第 3 列上：02 honk-core -->
        <div
          class="hp-node"
          :class="{ selected: activeTab === 'general' }"
          :style="{
            left: `${POS.core.x}px`,
            top: `${POS.core.y}px`,
            width: `${POS.core.w}px`,
            height: `${POS.core.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('navigate', 'general')"
          @keydown.enter.prevent="emit('navigate', 'general')"
        >
          <div class="nd-hd">
            <span class="nd-name"><span class="nd-step mono">02</span><span>honk-core</span></span>
            <span class="nd-tag mono" :class="coreTag.cls">{{ coreTag.text }}</span>
          </div>
          <div class="nd-sub mono" :title="coreLine1">{{ coreLine1 }}</div>
          <div class="nd-sub mono" :title="coreLine2">{{ coreLine2 }}</div>
          <div class="nd-sub mono" :title="coreLine3">{{ coreLine3 }}</div>
          <div class="nd-foot">
            <span class="nd-val mono">{{ coreFootVal }}</span>
            <span class="nd-hint">参数 / 升级 <span class="nd-arr">→</span></span>
          </div>
        </div>

        <!-- 第 3 列下：03 mosdns -->
        <div
          class="hp-node"
          :class="{
            selected: activeTab === 'dns',
            dim: dnsDim,
            'lit-dns': reverseEgress === 'dns',
          }"
          :style="{
            left: `${POS.dns.x}px`,
            top: `${POS.dns.y}px`,
            width: `${POS.dns.w}px`,
            height: `${POS.dns.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('navigate', 'dns')"
          @keydown.enter.prevent="emit('navigate', 'dns')"
        >
          <div class="nd-hd">
            <span class="nd-name"><span class="nd-step mono">03</span><span>mosdns</span></span>
            <span class="nd-tag mono" :class="dnsTag.cls">{{ dnsTag.text }}</span>
          </div>
          <div class="nd-sub mono" :title="dnsLine1">{{ dnsLine1 }}</div>
          <div class="nd-sub mono" :title="dnsLine2">{{ dnsLine2 }}</div>
          <div class="nd-foot">
            <span class="nd-val mono">{{ dnsFootVal }}</span>
            <span class="nd-hint">规则库 / 预热 <span class="nd-arr">→</span></span>
          </div>
        </div>

        <!-- 第 4 列上：04 Proxy 代理出站（唯一 Proxy 卡片） -->
        <div
          class="hp-node"
          :class="{
            selected: activeTab === 'subscription',
            dim: proxyDim,
            'lit-proxy': reverseEgress === 'proxy',
          }"
          :style="{
            left: `${POS.proxy.x}px`,
            top: `${POS.proxy.y}px`,
            width: `${POS.proxy.w}px`,
            height: `${POS.proxy.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('navigate', 'subscription')"
          @keydown.enter.prevent="emit('navigate', 'subscription')"
        >
          <div class="nd-hd">
            <span class="nd-name"><span class="nd-step mono">04</span><span>Proxy 代理出站</span></span>
            <span class="nd-tag tag-proxy mono">Proxy</span>
          </div>
          <div class="nd-sub mono" :title="activeNodeName">
            主节点：{{ activeNodeName }}<template v-if="activeNodeDelay"> · {{ activeNodeDelay }}</template>
          </div>
          <div class="nd-foot">
            <span class="nd-val mono">{{ proxyFootVal }}</span>
            <span class="nd-hint">节点 / 订阅 <span class="nd-arr">→</span></span>
          </div>
        </div>

        <!-- 第 4 列中：Direct 国内直连 -->
        <div
          class="hp-node"
          :class="{
            dim: directDim,
            'lit-direct': reverseEgress === 'direct',
          }"
          :style="{
            left: `${POS.direct.x}px`,
            top: `${POS.direct.y}px`,
            width: `${POS.direct.w}px`,
            height: `${POS.direct.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('reverse-egress', 'direct')"
          @keydown.enter.prevent="emit('reverse-egress', 'direct')"
        >
          <div class="nd-hd">
            <span class="nd-name">Direct 国内直连</span>
            <span class="nd-tag tag-direct mono">WAN</span>
          </div>
          <div class="nd-sub mono">geosite:cn / geoip:cn 直通</div>
          <div class="nd-foot">
            <span class="nd-val mono">{{ directFootVal }}</span>
            <span class="nd-hint">反查来源 →</span>
          </div>
        </div>

        <!-- 第 4 列下：Block 规则拦截 -->
        <div
          class="hp-node"
          :class="{
            dim: blockDim,
            'lit-block': reverseEgress === 'block',
          }"
          :style="{
            left: `${POS.block.x}px`,
            top: `${POS.block.y}px`,
            width: `${POS.block.w}px`,
            height: `${POS.block.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('route', '/rules')"
          @keydown.enter.prevent="emit('route', '/rules')"
        >
          <div class="nd-hd">
            <span class="nd-name">Block 规则拦截</span>
            <span class="nd-tag tag-block mono">DROP</span>
          </div>
          <div class="nd-sub mono">广告 / 遥测黑名单</div>
          <div class="nd-foot">
            <span class="nd-val mono">DNS + 路由拦截</span>
            <span class="nd-hint">拦截规则 →</span>
          </div>
        </div>

        <!-- 第 4 列底虚线框：Mistgate 订阅源（控制面） -->
        <div
          class="hp-node hp-node-ctrl"
          :class="{ dim: isTraceMode }"
          :style="{
            left: `${POS.sub.x}px`,
            top: `${POS.sub.y}px`,
            width: `${POS.sub.w}px`,
            height: `${POS.sub.h}px`,
          }"
          role="button"
          tabindex="0"
          @click.stop="emit('navigate', 'subscription')"
          @keydown.enter.prevent="emit('navigate', 'subscription')"
        >
          <div class="nd-hd">
            <span class="nd-name nd-name-muted">Mistgate 订阅源</span>
            <span class="nd-tag tag-ctrl mono">控制面</span>
          </div>
          <div class="nd-sub mono" :title="mistgateSubLine">{{ mistgateSubLine }}</div>
        </div>
      </div>
    </div>

    <!-- 左下角出站反查图例浮层 -->
    <div class="hp-legend" role="group" aria-label="按出站反查来源">
      <button
        v-for="item in legendItems"
        :key="item.id"
        type="button"
        class="lg-btn"
        :class="{ on: reverseEgress === item.id }"
        @click.stop="emit('reverse-egress', item.id)"
      >
        <span class="lg-dot" :class="item.dotClass"></span>
        <span>{{ item.label }}</span>
      </button>
    </div>

    <!-- 底部居中一体化 UniFi 画布控制栏 -->
    <div class="hp-controls" role="group" aria-label="拓扑视图控制">
      <button type="button" class="hp-ctrl-btn" title="缩小" @click.stop="zoomBy(-0.1)">−</button>
      <span class="hp-zoom-lbl mono">{{ zoomPct }}</span>
      <button type="button" class="hp-ctrl-btn" title="放大" @click.stop="zoomBy(0.1)">+</button>
      <button type="button" class="hp-ctrl-btn" title="适应画布" @click.stop="fitView()">适应</button>
      <span class="hp-ctrl-sep" aria-hidden="true"></span>
      <button
        type="button"
        class="hp-ctrl-btn hp-ctrl-toggle"
        :class="{ on: flowEnabled }"
        title="切换流向光束动画"
        @click.stop="emit('toggle-flow')"
      >
        <i class="hp-ctrl-dot" :class="{ on: flowEnabled }"></i>
        <span>动效</span>
      </button>
      <button
        type="button"
        class="hp-ctrl-btn hp-ctrl-toggle"
        :class="{ on: isFullscreen }"
        :title="isFullscreen ? '退出全屏' : '全屏查看拓扑'"
        @click.stop="emit('toggle-fullscreen')"
      >{{ isFullscreen ? '退出全屏' : '全屏' }}</button>
    </div>
  </div>
</template>

<style scoped>
.hp-canvas-wrap {
  width: 100%;
  height: 100%;
  min-height: 0;
  position: relative;
  overflow: hidden;
  user-select: none;
  touch-action: none;
  background-color: var(--hp-canvas-bg, #111519);
  background-image:
    radial-gradient(circle at 46% 42%, var(--hp-radial-glow, rgba(85, 107, 178, 0.08)), transparent 58%),
    radial-gradient(var(--hp-dot-grid, rgba(255, 255, 255, 0.05)) 1px, transparent 1px);
  background-size: 100% 100%, 22px 22px;
  cursor: grab;
}

.hp-canvas-wrap.panning {
  cursor: grabbing;
}

.hp-stage {
  position: absolute;
  inset: 0;
  transform-origin: 0 0;
  will-change: transform;
  transition: transform 0.2s cubic-bezier(0.22, 1, 0.36, 1);
}

.hp-canvas-wrap.panning .hp-stage {
  transition: none;
}

.hp-svg {
  position: absolute;
  top: 0;
  left: 0;
  width: 1200px;
  height: 540px;
  overflow: visible;
  pointer-events: none;
}

.hp-node-layer {
  position: absolute;
  top: 0;
  left: 0;
  width: 1200px;
  height: 540px;
  pointer-events: none;
}

.zone-title {
  position: absolute;
  font-size: var(--fs-xs);
  font-weight: 600;
  letter-spacing: 0.04em;
  color: var(--ink-3);
  text-transform: uppercase;
  pointer-events: none;
  white-space: nowrap;
}

/* ── 拓扑节点卡片（UniFi 风格圆角、清晰层次、细腻悬停微交互） ── */
.hp-node {
  position: absolute;
  pointer-events: auto;
  box-sizing: border-box;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  border-radius: 12px;
  padding: 10px 12px;
  cursor: pointer;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  transition:
    transform 0.16s cubic-bezier(0.22, 1, 0.36, 1),
    border-color 0.15s ease,
    box-shadow 0.16s ease,
    opacity 0.18s ease,
    background 0.15s ease;
  box-shadow: var(--hp-node-shadow, 0 2px 6px rgba(15, 23, 42, 0.045), 0 8px 20px rgba(15, 23, 42, 0.03));
}

.hp-node:hover,
.hp-node:focus-visible {
  outline: none;
  transform: translateY(-1.5px);
  border-color: color-mix(in srgb, var(--accent) 42%, var(--line));
  background: var(--hp-card-hi, var(--card-bg));
  box-shadow: 0 6px 18px rgba(15, 23, 42, 0.07), 0 1px 3px rgba(15, 23, 42, 0.04);
}

.hp-node.selected {
  border-color: var(--accent);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 20%, transparent), 0 8px 24px var(--accent-wash);
  background: var(--hp-card-hi, var(--card-bg));
}

.hp-node.dim {
  opacity: 0.24;
}

.hp-node.lit-proxy {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 55%, transparent);
}

.hp-node.lit-direct {
  border-color: var(--ok);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--ok) 55%, transparent);
}

.hp-node.lit-dns {
  border-color: var(--warn);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--warn) 55%, transparent);
}

.hp-node.lit-block {
  border-color: var(--bad);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--bad) 55%, transparent);
}

.hp-node-ctrl {
  border-style: dashed;
  justify-content: center;
  gap: 5px;
}

.nd-hd {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  margin-bottom: 2px;
}

.nd-name {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  display: flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  line-height: 1.3;
}

.nd-step {
  font-size: 10px;
  font-weight: 700;
  line-height: 1;
  padding: 2.5px 5px;
  border-radius: 5px;
  color: var(--ink-3);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  flex-shrink: 0;
}

.hp-node.selected .nd-step {
  color: var(--accent);
  background: var(--accent-wash);
  border-color: color-mix(in srgb, var(--accent) 36%, transparent);
}

.nd-name-muted {
  color: var(--ink-2);
}

.nd-tag {
  font-size: var(--fs-2xs);
  font-weight: 600;
  line-height: 1.25;
  padding: 1.5px 7px;
  border-radius: 999px;
  border: 1px solid var(--line-soft);
  color: var(--ink-2);
  background: var(--subtle-fill);
  white-space: nowrap;
  flex-shrink: 0;
}

.tag-proxy {
  color: var(--hp-proxy-ink, var(--accent));
  border-color: color-mix(in srgb, var(--accent) 42%, transparent);
  background: var(--accent-wash);
}

.tag-direct {
  color: var(--hp-direct-ink, var(--ok));
  border-color: color-mix(in srgb, var(--ok) 42%, transparent);
  background: var(--hp-direct-soft, color-mix(in srgb, var(--ok) 14%, transparent));
}

.tag-dns {
  color: var(--hp-dns-ink, var(--warn));
  border-color: color-mix(in srgb, var(--warn) 42%, transparent);
  background: var(--hp-dns-soft, color-mix(in srgb, var(--warn) 14%, transparent));
}

.tag-block {
  color: var(--hp-block-ink, var(--bad));
  border-color: color-mix(in srgb, var(--bad) 42%, transparent);
  background: var(--hp-block-soft, color-mix(in srgb, var(--bad) 14%, transparent));
}

.tag-ctrl {
  color: var(--ink-2);
  border-style: dashed;
}

.nd-sub {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  line-height: 1.38;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nd-foot {
  margin-top: 4px;
  padding-top: 5px;
  border-top: 1px solid var(--line-soft);
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  gap: 6px;
}

.nd-val {
  font-size: var(--fs-xs);
  color: var(--ink);
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nd-hint {
  font-size: var(--fs-2xs);
  color: var(--hp-proxy-ink, var(--accent));
  white-space: nowrap;
  flex-shrink: 0;
  font-weight: 500;
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.nd-arr {
  display: inline-block;
  transition: transform 0.15s ease;
}

.hp-node:hover .nd-arr {
  transform: translateX(2px);
}

/* ── 终端卡片 ── */
.hp-client {
  padding: 9px 11px;
}

.hp-client-idle {
  border-style: dashed;
}

.hp-client-overflow {
  height: 28px;
  padding: 0 11px;
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  border-style: dashed;
  border-radius: 10px;
}

.cl-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 6px;
}

.cl-id-box {
  min-width: 0;
  flex: 1;
}

.cl-name {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  line-height: 1.25;
}

.cl-ip {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  margin-top: 1px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.cl-rate-box {
  text-align: right;
  flex-shrink: 0;
}

.cl-rate {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--ink);
  white-space: nowrap;
  line-height: 1.25;
}

.cl-conns {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  margin-top: 1px;
  white-space: nowrap;
}

.cl-bar {
  margin-top: 5px;
  height: 4px;
  border-radius: 99px;
  background: var(--hp-bar-track, rgba(255, 255, 255, 0.08));
  overflow: hidden;
  display: flex;
}

.cl-seg-p {
  background: var(--accent);
}

.cl-seg-d {
  background: var(--ok);
}

.cl-seg-b {
  background: var(--bad);
}

.cl-foot {
  margin-top: 5px;
  padding-top: 4px;
  font-size: var(--fs-2xs);
}

.cl-block-hi {
  color: var(--hp-block-ink, var(--bad));
  font-weight: 600;
}

.cl-block-zero {
  color: var(--ink-3);
}

/* ── SVG 箭头与连线动效（直连全局主题 Token） ── */
.arr-fill-proxy { fill: var(--accent); }
.arr-fill-direct { fill: var(--ok); }
.arr-fill-dns { fill: var(--warn); }
.arr-fill-block { fill: var(--bad); }
.arr-fill-ctrl { fill: var(--hp-ctrl, var(--ink-3)); }

.edge-stroke-proxy { stroke: var(--accent); }
.edge-stroke-direct { stroke: var(--ok); }
.edge-stroke-dns { stroke: var(--warn); }
.edge-stroke-block { stroke: var(--bad); }
.edge-stroke-ctrl { stroke: var(--hp-ctrl, var(--ink-3)); }

.edge-path {
  fill: none;
  stroke-linecap: round;
  transition: opacity 0.18s, stroke-width 0.18s;
}

.edge-flow {
  fill: none;
  stroke: var(--hp-flow-beam, #ffffff);
  stroke-linecap: round;
  stroke-dasharray: 5 11;
  animation: hpFlow 1.05s linear infinite;
  transition: opacity 0.18s;
}

.edge-flow.rev {
  animation: hpFlowRev 1.2s linear infinite;
}

.edge-flow.paused {
  animation-play-state: paused;
}

@keyframes hpFlow {
  from { stroke-dashoffset: 32; }
  to { stroke-dashoffset: 0; }
}

@keyframes hpFlowRev {
  from { stroke-dashoffset: 0; }
  to { stroke-dashoffset: 32; }
}

.edge-lbl-bg {
  fill: var(--hp-edge-lbl-bg, var(--panel-solid));
  stroke: var(--hp-edge-lbl-stroke, var(--line));
  stroke-width: 1;
}

.edge-lbl-txt {
  font-size: var(--fs-2xs);
  font-family: var(--mono);
  fill: var(--hp-edge-lbl-ink, var(--ink-2));
  text-anchor: middle;
  dominant-baseline: central;
}

/* ── 底部双浮层（对齐 Rules.vue .mode-capsule 胶囊风格） ── */
.hp-legend {
  position: absolute;
  left: 14px;
  bottom: 14px;
  z-index: 20;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  padding: 4px;
  display: flex;
  align-items: center;
  gap: 2px;
  box-shadow: var(--card-shadow);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
}

.lg-btn {
  height: 26px;
  padding: 0 10px;
  border-radius: 7px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-sm);
  line-height: 1;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s, color 0.14s, border-color 0.14s;
}

.lg-btn:hover {
  color: var(--ink);
  background: var(--subtle-fill);
  border-color: transparent;
}

.lg-btn.on {
  color: var(--ink);
  background: var(--sunk);
  border-color: var(--line);
  font-weight: 600;
}

.lg-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}

.dot-proxy { background: var(--accent); }
.dot-direct { background: var(--ok); }
.dot-dns { background: var(--warn); }
.dot-block { background: var(--bad); }

.hp-controls {
  position: absolute;
  left: 50%;
  bottom: 14px;
  transform: translateX(-50%);
  z-index: 20;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  padding: 4px;
  display: flex;
  align-items: center;
  gap: 2px;
  box-shadow: var(--card-shadow);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
}

.hp-ctrl-btn {
  height: 26px;
  min-width: 28px;
  padding: 0 8px;
  border: 1px solid transparent;
  border-radius: 7px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-xs);
  font-weight: 500;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s, color 0.14s, border-color 0.14s;
}

.hp-ctrl-btn:hover {
  background: var(--subtle-fill);
  color: var(--ink);
  border-color: transparent;
}

.hp-ctrl-toggle.on {
  color: var(--ink);
  background: var(--sunk);
  border-color: var(--line-soft);
  font-weight: 600;
}

.hp-ctrl-sep {
  width: 1px;
  height: 14px;
  margin: 0 3px;
  background: var(--line-soft);
  flex-shrink: 0;
}

.hp-ctrl-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ink-3);
  transition: background 0.15s, box-shadow 0.15s;
}

.hp-ctrl-dot.on {
  background: var(--accent);
  box-shadow: 0 0 6px color-mix(in srgb, var(--accent) 65%, transparent);
}

.hp-zoom-lbl {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  padding: 0 6px;
  min-width: 38px;
  text-align: center;
}

.mono {
  font-family: var(--mono);
  font-variant-numeric: tabular-nums;
}
</style>
