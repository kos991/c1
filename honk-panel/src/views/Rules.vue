<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useDataStore, groupTagForNode } from '../store'
import * as api from '../api/honk'
import { getLanDevices } from '../api/trace'
import { nodePresentation, formatNodeDisplayName } from '../nodePresentation'
import ServiceIcon from '../components/ServiceIcon.vue'
import MosdnsEngineCard from '../components/MosdnsEngineCard.vue'
import {
  serviceGroups,
  granularServices,
  createServiceForm,
  parseDeviceRule,
  deviceRuleId,
  isValidMac,
  isValidIp,
  normalizeDeviceTarget,
  matchesScenario,
  updateDeviceService,
  waitForSave,
} from '../serviceRouting'

const mediaGeositeExpr = `domain(${granularServices.filter((s) => s.group === 'media').map((s) => `geosite:${s.geosite}`).join(', ')})`

const DEBUG_STORAGE_KEY = 'honk_debug_mode'
const route = useRoute()
const data = useDataStore()
const mosdnsCardRef = ref(null)

function readInitialDebugMode() {
  if (route.query?.debug === '1') {
    try { sessionStorage.setItem(DEBUG_STORAGE_KEY, '1') } catch {}
    return true
  }
  try { return sessionStorage.getItem(DEBUG_STORAGE_KEY) === '1' } catch { return false }
}

const debugMode = ref(readInitialDebugMode())
const tab = ref(debugMode.value && route.query?.tab === 'dns' ? 'dns' : 'traffic')
const view = ref('semantic')
const query = ref('')
const refreshing = ref(false)
const busy = ref('')
const msg = ref('')
const msgKind = ref('ok')

let titleClickCount = 0
let titleClickTimer = null
function onTitleClick() {
  titleClickCount += 1
  if (titleClickTimer) clearTimeout(titleClickTimer)
  titleClickTimer = setTimeout(() => { titleClickCount = 0 }, 2000)
  if (titleClickCount >= 5) {
    titleClickCount = 0
    clearTimeout(titleClickTimer)
    debugMode.value = !debugMode.value
    try {
      if (debugMode.value) sessionStorage.setItem(DEBUG_STORAGE_KEY, '1')
      else sessionStorage.removeItem(DEBUG_STORAGE_KEY)
    } catch {}
    if (!debugMode.value) tab.value = 'traffic'
    msg.value = debugMode.value ? '已解锁高级调试模式' : '已退出高级调试模式'
    msgKind.value = 'ok'
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 2500)
  }
}

function exitDebugMode() {
  debugMode.value = false
  tab.value = 'traffic'
  try { sessionStorage.removeItem(DEBUG_STORAGE_KEY) } catch {}
  msg.value = '已退出高级调试模式'
  msgKind.value = 'ok'
  setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 2500)
}

watch(
  () => route.query?.debug,
  (d) => {
    if (d === '1') {
      debugMode.value = true
      try { sessionStorage.setItem(DEBUG_STORAGE_KEY, '1') } catch {}
    }
  }
)

watch(
  () => route.query?.tab,
  (t) => {
    if (t && debugMode.value) tab.value = t
  }
)

/* ---------------- 30-routing.dae 配置源 ---------------- */
const routingSource = computed(() =>
  data.config?.sources?.find((s) => s.path?.includes('30-routing.dae')) || null
)

const BUILTIN_OUTBOUNDS = new Set(['direct', 'block', 'must_direct', 'must_rules'])

function resolveDefaultProxyOutbound() {
  const names = []
  for (const g of data.groups || []) {
    const name = typeof g === 'string' ? g.trim() : String(g?.name || g?.id || '').trim()
    if (name && !BUILTIN_OUTBOUNDS.has(name.toLowerCase()) && !names.includes(name)) {
      names.push(name)
    }
  }
  if (names.includes('Proxy')) return 'Proxy'
  const ciProxy = names.find((n) => n.toLowerCase() === 'proxy')
  if (ciProxy) return ciProxy
  if (names.length > 0) return names[0]
  return 'Proxy'
}

const defaultProxyOutbound = computed(() => resolveDefaultProxyOutbound())

function resolveScenarioDefaultOutbound(sc) {
  if (!sc) return resolveDefaultProxyOutbound()
  if (sc.defaultOutbound === 'direct' || sc.defaultOutbound === 'block') return sc.defaultOutbound
  if (sc.defaultOutbound === 'Proxy') return resolveDefaultProxyOutbound()
  return sc.defaultOutbound || resolveDefaultProxyOutbound()
}

function parseRoutingDae(text) {
  const defaultProxy = resolveDefaultProxyOutbound()
  if (!text) return { rules: [], fallback: defaultProxy }
  const m = text.match(/routing\s*\{([\s\S]*?)\}/)
  if (!m) return { rules: [], fallback: defaultProxy }
  const body = m[1]
  const rules = []
  let fallback = defaultProxy
  for (const line of body.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    let code = trimmed
    let comment = ''
    const hashIdx = trimmed.indexOf('#')
    if (hashIdx >= 0) {
      code = trimmed.slice(0, hashIdx).trim()
      comment = trimmed.slice(hashIdx).trim()
    }
    if (!code) continue
    if (code.startsWith('fallback:')) {
      fallback = code.replace('fallback:', '').trim()
      continue
    }
    const parts = code.split('->')
    if (parts.length === 2) {
      const expr = parts[0].trim()
      const outPart = parts[1].trim()
      const must = outPart.includes('(must)')
      const outbound = outPart.replace('(must)', '').trim()
      rules.push(comment ? { expr, outbound, must, comment } : { expr, outbound, must })
    }
  }
  return { rules, fallback }
}

function generateRoutingDae(rules, fallback = resolveDefaultProxyOutbound()) {
  const lines = ['# managed: routing rules', 'routing {']
  for (const r of rules) {
    const mustStr = r.must ? '(must)' : ''
    const commentStr = r.comment ? ` ${r.comment}` : ''
    lines.push(`    ${r.expr} -> ${r.outbound}${mustStr}${commentStr}`)
  }
  lines.push(`    fallback: ${fallback}`)
  lines.push('}\n')
  return lines.join('\n')
}

function normalizeRuleExpr(expr) {
  return String(expr || '').replace(/\s+/g, '').toLowerCase()
}

function isPreservedProtectionRule(r) {
  if (!r || r.outbound !== 'direct') return false
  const expr = String(r.expr || '').trim()
  if (/pname\([^)]*\bmosdns\b/i.test(expr) && /dport\(\s*53\s*\)/i.test(expr)) return true
  if (r.must && /^pname\s*\(/i.test(expr)) return true
  if (r.must && /^dip\s*\(/i.test(expr)) return true
  if (r.must && /^domain\s*\(/i.test(expr)) return true
  if (r.must && /l4proto\(\s*udp\s*\)/i.test(expr) && /dport\(\s*443\s*\)/i.test(expr)) return true
  return false
}

function buildModeProtectionRules(existingRules = [], { ensureQuicDirect = false } = {}) {
  const result = []
  const seen = new Set()
  const pushUnique = (rule) => {
    const key = normalizeRuleExpr(rule.expr)
    if (!key || seen.has(key)) return
    seen.add(key)
    result.push({ ...rule })
  }

  for (const r of existingRules) {
    if (isPreservedProtectionRule(r)) {
      pushUnique(r)
    }
  }

  const hasNexttrace = result.some((r) => /pname\([^)]*\bnexttrace\b/i.test(r.expr))
  if (!hasNexttrace) {
    pushUnique({ expr: 'pname(nexttrace)', outbound: 'direct', must: true })
  }
  const hasPrivateDip = result.some((r) => normalizeRuleExpr(r.expr) === 'dip(geoip:private)')
  if (!hasPrivateDip) {
    pushUnique({ expr: 'dip(geoip:private)', outbound: 'direct', must: true })
  }
  if (ensureQuicDirect) {
    const hasQuicDirect = result.some(
      (r) => /l4proto\(\s*udp\s*\)/i.test(r.expr) && /dport\(\s*443\s*\)/i.test(r.expr)
    )
    if (!hasQuicDirect) {
      pushUnique({ expr: 'l4proto(udp) && dport(443)', outbound: 'direct', must: true })
    }
  }
  return result
}

/* ---------------- 路由主模式 ---------------- */
const currentMode = computed(() => {
  const parsed = parseRoutingDae(routingSource.value?.content)
  const hasCnDirect = parsed.rules.some((r) => r.expr.includes('geosite:cn'))
  if (parsed.fallback === 'direct' && !hasCnDirect) return 'direct'
  if (!hasCnDirect && (parsed.fallback === defaultProxyOutbound.value || parsed.fallback === 'Proxy')) return 'proxy'
  return 'rule'
})

const modes = [
  { key: 'rule', name: '规则分流' },
  { key: 'direct', name: '全部直连' },
  { key: 'proxy', name: '全局代理' },
]

async function switchMode(modeKey) {
  if (busy.value || currentMode.value === modeKey || !routingSource.value) return
  busy.value = 'mode_' + modeKey
  msg.value = ''
  try {
    const defaultProxy = resolveDefaultProxyOutbound()
    const currentParsed = parseRoutingDae(routingSource.value.content)
    const protections = buildModeProtectionRules(currentParsed.rules, {
      ensureQuicDirect: modeKey === 'rule',
    })
    let newContent = ''
    if (modeKey === 'direct') {
      newContent = generateRoutingDae(protections, 'direct')
    } else if (modeKey === 'proxy') {
      newContent = generateRoutingDae(protections, defaultProxy)
    } else {
      newContent = generateRoutingDae(
        [
          ...protections,
          { expr: 'domain(geosite:cn)', outbound: 'direct', must: false },
          { expr: 'dip(geoip:cn)', outbound: 'direct', must: false },
        ],
        defaultProxy
      )
    }

    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    msg.value = `已切换为【${modes.find((m) => m.key === modeKey)?.name}】`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '切换模式失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 节点出口选项 ---------------- */
const targetNodeOptions = computed(() => {
  const defaultProxy = defaultProxyOutbound.value
  const list = [
    { value: defaultProxy, label: `出口代理池 (${defaultProxy})` },
    { value: 'direct', label: '直接连网 (direct)' },
  ]
  for (const n of data.realNodes) {
    const meta = nodePresentation(n, data.nodeGeo)
    const loc = meta?.region ? ` · ${meta.region}` : ''
    const gVal = groupTagForNode(n.name)
    const legacyGVal = 'G_' + n.name.replace(/[^a-zA-Z0-9]/g, '_')
    const dispName = formatNodeDisplayName(n.name)
    const shortName = dispName.length > 14 ? (dispName.split(/\s*·\s*/)[0] || dispName) : dispName
    list.push({
      value: gVal,
      legacyValue: legacyGVal,
      rawName: shortName,
      label: `${shortName}${loc}`,
    })
  }
  return list
})

const scenarioOutboundOptions = computed(() => {
  const list = [...targetNodeOptions.value]
  const seen = new Set(list.map((o) => o.value))
  for (const g of data.groups || []) {
    const name = typeof g === 'string' ? g.trim() : String(g?.name || g?.id || '').trim()
    if (!name || BUILTIN_OUTBOUNDS.has(name.toLowerCase()) || seen.has(name)) continue
    if (name.startsWith('G_') && list.some((o) => o.value === name || o.legacyValue === name)) continue
    seen.add(name)
    list.push({ value: name, label: `策略组 (${name})` })
  }
  list.push({ value: 'block', label: '拦截丢弃 (block)' })
  return list
})

function formatOutboundBadge(outbound) {
  if (!outbound || outbound === 'none') return '跟随默认'
  if (outbound === defaultProxyOutbound.value || outbound === 'Proxy') return `代理池 (${outbound})`
  if (outbound === 'direct') return '直连 (direct)'
  if (outbound === 'block') return '拦截 (block)'
  if (outbound.startsWith('G_')) {
    const match = targetNodeOptions.value.find((o) => o.value === outbound || o.legacyValue === outbound)
    if (match) return match.label
  }
  return outbound
}

function formatShortOutboundBadge(outbound) {
  if (!outbound || outbound === 'none') return '默认'
  if (outbound === defaultProxyOutbound.value || outbound === 'Proxy') return '代理池'
  if (outbound === 'direct') return '直连'
  if (outbound === 'block') return '拦截'
  if (outbound.startsWith('G_')) {
    const match = targetNodeOptions.value.find((o) => o.value === outbound || o.legacyValue === outbound)
    if (match) return match.rawName
  }
  return outbound
}

/* ---------------- 支持细分配置的平台清单 (Disney+, Netflix, YouTube, ChatGPT, Claude...) ---------------- */


/* ---------------- 局域网设备专属定向 ---------------- */
const lanDevices = ref([])
const lanLoading = ref(false)
const showAddDeviceModal = ref(false)
const expandedDevId = ref(null) // 展开明细设置的设备 ID (mac:... 或 ip:...)

const bindMode = ref('mac') // 'mac' | 'ip'
const selectedDeviceMac = ref('')
const selectedDeviceIp = ref('')
const deviceName = ref('')
const modalFormServices = ref(createServiceForm())

let activeLanLoad = null

async function loadLanDevices() {
  if (activeLanLoad) {
    await activeLanLoad
    return loadLanDevices()
  }
  lanLoading.value = true
  activeLanLoad = (async () => {
    try {
      const devs = await getLanDevices()
      lanDevices.value = devs || []
    } catch (e) {
      console.warn('Load LAN devices error:', e)
    } finally {
      lanLoading.value = false
      activeLanLoad = null
    }
  })()
  return activeLanLoad
}

function openAddDeviceModal() {
  showAddDeviceModal.value = true
  loadLanDevices()
}

function onSelectDevice(d) {
  selectedDeviceMac.value = d.mac || ''
  selectedDeviceIp.value = d.ip || ''
  if (!d.mac && d.ip) bindMode.value = 'ip'
  if (!deviceName.value) {
    deviceName.value = `设备 (${d.ip || d.mac})`
  }
}

function getStoredDeviceName(devId, fallbackMac = '') {
  if (devId) {
    const byId = localStorage.getItem('honk_dev_' + devId.toLowerCase())
    if (byId) return byId
  }
  if (fallbackMac) {
    const byMac = localStorage.getItem('honk_dev_' + fallbackMac.toLowerCase())
    if (byMac) return byMac
  }
  return ''
}

// 解析出局域网内所有已配置专属规则的设备及其细分平台走向（支持 MAC 与 IP）
const configuredDevices = computed(() => {
  const parsed = parseRoutingDae(routingSource.value?.content)
  const map = {}
  parsed.rules.forEach((r) => {
    const deviceRule = parseDeviceRule(r.expr)
    const id = deviceRuleId(deviceRule)
    if (deviceRule && id) {
      if (!map[id]) {
        const isMac = Boolean(deviceRule.mac)
        const found = isMac
          ? lanDevices.value.find((d) => d.mac?.toLowerCase() === deviceRule.mac)
          : lanDevices.value.find((d) => d.ip?.toLowerCase() === deviceRule.ip)
        const displayAddr = isMac ? deviceRule.mac : deviceRule.ip
        map[id] = {
          id,
          kind: isMac ? 'mac' : 'ip',
          target: displayAddr,
          mac: deviceRule.mac || found?.mac || null,
          ip: deviceRule.ip || found?.ip || null,
          label: getStoredDeviceName(id, deviceRule.mac) || (found?.ip ? `设备 (${found.ip})` : isMac ? '指定 MAC 设备' : `设备 (${deviceRule.ip})`),
          services: {},
          base: 'none',
        }
      }

      // 匹配具体细分平台
      let matchedSvc = false
      for (const svc of granularServices) {
        if (deviceRule.tags.includes(svc.geosite) || (svc.geoip && deviceRule.geoips.includes(svc.geoip))) {
          map[id].services[svc.key] ??= r.outbound
          matchedSvc = true
        }
      }
      // 基础默认流量
      if (!matchedSvc && !deviceRule.tags.length && !deviceRule.geoips.length) {
        map[id].base = r.outbound
      }
    }
  })
  return Object.values(map)
})

const unconfiguredLanDevices = computed(() => {
  const configured = configuredDevices.value
  const macSet = new Set(configured.map((d) => d.mac?.toLowerCase()).filter(Boolean))
  const ipSet = new Set(configured.map((d) => d.ip?.toLowerCase()).filter(Boolean))
  return (lanDevices.value || []).filter((d) => {
    const m = d.mac?.toLowerCase()
    const ip = d.ip?.toLowerCase()
    if (m && macSet.has(m)) return false
    if (ip && ipSet.has(ip)) return false
    return Boolean(m || ip)
  })
})

async function quickAssignDevice(dev, outbound) {
  const devId = dev.mac ? `mac:${dev.mac.toLowerCase()}` : `ip:${dev.ip.toLowerCase()}`
  await setDeviceServiceRoute(devId, 'base', outbound || defaultProxyOutbound.value || 'Proxy')
  expandedDevId.value = devId
}

// 为指定设备修改某个具体平台的走向（比如修改 Disney+ 走香港，Netflix 走台湾）
async function setDeviceServiceRoute(devId, serviceKey, newOutbound) {
  if (busy.value || !routingSource.value) return
  busy.value = `dev_${devId}_${serviceKey}`
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    parsed.rules = updateDeviceService(parsed.rules, devId, serviceKey, newOutbound)

    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    const svcObj = granularServices.find((s) => s.key === serviceKey)
    const svcName = svcObj ? svcObj.name : '基础常规流量'
    msg.value = `已更新【${svcName}】走向`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '更新失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

const canSubmitDevice = computed(() => {
  if (bindMode.value === 'ip') return isValidIp(selectedDeviceIp.value)
  return isValidMac(selectedDeviceMac.value)
})

// 保存弹窗中添加的设备及其细分配置
async function submitAddDevice() {
  let target
  try {
    if (bindMode.value === 'ip') {
      if (!isValidIp(selectedDeviceIp.value)) {
        msg.value = '请输入合法的 IPv4 或 IPv6 地址'
        msgKind.value = 'bad'
        return
      }
      target = normalizeDeviceTarget('ip:' + selectedDeviceIp.value)
    } else {
      if (!isValidMac(selectedDeviceMac.value)) {
        msg.value = '请输入合法的 12 位 MAC 地址'
        msgKind.value = 'bad'
        return
      }
      target = normalizeDeviceTarget('mac:' + selectedDeviceMac.value)
    }
  } catch (e) {
    msg.value = e.message
    msgKind.value = 'bad'
    return
  }
  if (busy.value || !routingSource.value) return
  if (configuredDevices.value.some((d) => d.id === target.id)) {
    msg.value = '该设备已有策略，请在列表中展开细分设置'
    msgKind.value = 'bad'
    return
  }
  busy.value = 'add_dev'
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    const rulesToInsert = []
    // 插入细分平台规则
    for (const svc of granularServices) {
      const ob = modalFormServices.value[svc.key]
      if (ob && ob !== 'none') {
        rulesToInsert.push({
          expr: `${target.exprPrefix} && domain(geosite:${svc.geosite})`,
          outbound: ob,
          must: true,
        })
        if (svc.geoip) {
          rulesToInsert.push({
            expr: `${target.exprPrefix} && dip(geoip:${svc.geoip})`,
            outbound: ob,
            must: true,
          })
        }
      }
    }
    // 插入默认基础流量规则（若选跟随全局，则不插入单设备兜底，让其自然命中下方全局规则）
    if (modalFormServices.value.base && modalFormServices.value.base !== 'none') {
      rulesToInsert.push({
        expr: target.exprPrefix,
        outbound: modalFormServices.value.base,
        must: true,
      })
    }

    const insertIdx = Math.min(3, parsed.rules.length)
    parsed.rules.splice(insertIdx, 0, ...rulesToInsert)

    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    if (deviceName.value.trim()) localStorage.setItem('honk_dev_' + target.id, deviceName.value.trim())
    showAddDeviceModal.value = false
    selectedDeviceMac.value = ''
    selectedDeviceIp.value = ''
    deviceName.value = ''
    modalFormServices.value = createServiceForm()
    msg.value = `设备专属细分策略已保存并实时生效！`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '保存设备失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function removeDeviceAllRules(devId) {
  const dev = configuredDevices.value.find((d) => d.id === devId)
  const label = dev?.label || devId
  if (!confirm(`确定清除设备「${label}」的全部专属分流规则？`)) return
  if (!routingSource.value) return
  busy.value = 'del_all_' + devId
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    parsed.rules = parsed.rules.filter((r) => deviceRuleId(parseDeviceRule(r.expr)) !== devId)
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    localStorage.removeItem('honk_dev_' + devId)
    if (dev?.mac) localStorage.removeItem('honk_dev_' + dev.mac.toLowerCase())
    if (expandedDevId.value === devId) expandedDevId.value = null
    msg.value = `已清除设备分流规则`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '移除失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 全局兜底常用场景 ---------------- */
const SCENARIOS_STORAGE_KEY = 'honk_custom_scenarios_v1'

const DEFAULT_SCENARIOS = [
  {
    key: 'telegram',
    title: '全局 Telegram 即时通讯',
    desc: 'Telegram · 域名 + MTProto IP 双栈',
    note: '域名 + MTProto IP 双栈',
    serviceKeys: ['telegram'],
    defaultOutbound: 'Proxy',
    placement: 'normal',
    rulesExprs: ['domain(geosite:telegram)', 'dip(geoip:telegram)'],
  },
  {
    key: 'social',
    title: '全局 社交与国际通讯',
    desc: 'X · Discord · WhatsApp · Instagram · Facebook · Reddit · LINE',
    serviceKeys: ['x', 'discord', 'whatsapp', 'instagram', 'facebook', 'reddit', 'line'],
    defaultOutbound: 'Proxy',
    placement: 'normal',
    rulesExprs: [
      'domain(geosite:x, geosite:discord, geosite:whatsapp, geosite:instagram, geosite:facebook, geosite:reddit, geosite:line)',
      'dip(geoip:twitter)',
    ],
  },
  {
    key: 'ai',
    title: '全局 AI 智能服务',
    desc: 'ChatGPT · Claude · Gemini · Grok · Perplexity · Cursor',
    serviceKeys: ['openai', 'claude', 'gemini', 'xai', 'perplexity', 'cursor'],
    defaultOutbound: 'Proxy',
    placement: 'normal',
    rulesExprs: [
      'domain(geosite:openai, geosite:anthropic, geosite:google-gemini, geosite:xai, geosite:perplexity, geosite:cursor)',
    ],
    legacyExprs: [
      'domain(geosite:openai, geosite:anthropic, geosite:google-gemini)',
      'domain(geosite:openai, geosite:anthropic)',
      'domain(geosite:openai)',
    ],
  },
  {
    key: 'media',
    title: '全局 主流流媒体',
    desc: granularServices.filter((s) => s.group === 'media').map((s) => s.name).join(' · '),
    serviceKeys: granularServices.filter((s) => s.group === 'media').map((s) => s.key),
    defaultOutbound: 'Proxy',
    placement: 'normal',
    rulesExprs: [mediaGeositeExpr],
    legacyExprs: [
      'domain(geosite:disney, geosite:netflix, geosite:youtube, geosite:spotify, geosite:bahamut, geosite:hbo, geosite:viu, geosite:tvb, geosite:now)',
      'domain(geosite:netflix, geosite:youtube, geosite:disney, geosite:spotify)',
      'domain(geosite:netflix)',
    ],
  },
  {
    key: 'dev',
    title: '全局 开发者与生产力',
    desc: 'GitHub · Google · Docker · Hugging Face',
    serviceKeys: ['github', 'google', 'docker', 'huggingface'],
    defaultOutbound: 'Proxy',
    placement: 'normal',
    rulesExprs: ['domain(geosite:github, geosite:google, geosite:docker, geosite:huggingface)'],
  },
  {
    key: 'cn',
    title: '中国大陆常用服务',
    desc: '国内直连加速 · 微信语音 · 百度 · 阿里 · 腾讯 · B站',
    defaultOutbound: 'direct',
    placement: 'cn',
    rulesExprs: ['domain(geosite:cn)', 'dip(geoip:cn)'],
  },
]

const PROTECTION_TOGGLES = [
  {
    key: 'ads',
    title: '广告与隐私拦截',
    desc: '阻断广告联盟、行为分析与追踪埋点',
    defaultOutbound: 'block',
    placement: 'block',
    builtin: true,
    rulesExprs: ['domain(geosite:category-ads-all)'],
    exprs: ['domain(geosite:category-ads-all)'],
  },
  {
    key: 'dot_block',
    title: '阻断 DoT (853)',
    desc: '阻断 853 端口，防止终端绕过本地 DNS 调度',
    defaultOutbound: 'block',
    placement: 'block',
    builtin: true,
    rulesExprs: ['dport(853)'],
    exprs: ['dport(853)'],
  },
  {
    key: 'webrtc_block',
    title: '阻断 WebRTC',
    desc: '拦截 STUN/TURN 端口，防浏览器泄露真实 IP',
    defaultOutbound: 'block',
    placement: 'block',
    builtin: true,
    rulesExprs: ['dport(3478, 5349, 19302-19309)'],
    exprs: ['dport(3478, 5349, 19302-19309)'],
  },
  {
    key: 'ipv6_block',
    title: '阻断 IPv6',
    desc: '阻断 IPv6 出站，防纯 IPv4 代理环境下直连绕过',
    defaultOutbound: 'block',
    placement: 'block',
    builtin: true,
    rulesExprs: ['ipversion(6)'],
    exprs: ['ipversion(6)'],
  },
]

const PROTECTION_TOGGLE_KEYS = new Set(PROTECTION_TOGGLES.map((item) => item.key))

function dedupeExprList(list) {
  const out = []
  const seen = new Set()
  for (const raw of list || []) {
    const trimmed = String(raw || '').trim()
    if (!trimmed) continue
    const key = normalizeRuleExpr(trimmed)
    if (!seen.has(key)) {
      seen.add(key)
      out.push(trimmed)
    }
  }
  return out
}

function isSameAsDefaultScenario(def, candidate) {
  if (!def || !candidate) return false
  if (String(candidate.title || '').trim() !== def.title) return false
  if (String(candidate.desc || '').trim() !== def.desc) return false
  const defOut = resolveScenarioDefaultOutbound(def)
  const candOut = resolveScenarioDefaultOutbound(candidate)
  if (defOut !== candOut) return false
  const candExprs = dedupeExprList(candidate.rulesExprs)
  if (candExprs.length !== def.rulesExprs.length) return false
  return candExprs.every((e, i) => normalizeRuleExpr(e) === normalizeRuleExpr(def.rulesExprs[i]))
}

function buildScenarioEntry(base, override = null, builtin = true) {
  const rulesExprs = dedupeExprList(override?.rulesExprs?.length ? override.rulesExprs : base.rulesExprs)
  const title = String(override?.title ?? base.title ?? '').trim() || base.title
  const desc = String(override?.desc ?? base.desc ?? '').trim()
  const defaultOutbound = String(override?.defaultOutbound ?? base.defaultOutbound ?? 'Proxy').trim() || 'Proxy'
  const modified = builtin && Boolean(override) && !isSameAsDefaultScenario(base, { title, desc, defaultOutbound, rulesExprs })
  const exprs = dedupeExprList([
    ...rulesExprs,
    ...(!modified && Array.isArray(base.legacyExprs) ? base.legacyExprs : []),
  ])
  const placement =
    base.placement ||
    (defaultOutbound === 'block' ? 'block' : base.key === 'cn' ? 'cn' : 'normal')
  return {
    key: base.key,
    builtin,
    modified,
    title,
    desc,
    note: !modified ? base.note : undefined,
    serviceKeys: !modified ? base.serviceKeys : undefined,
    defaultOutbound,
    placement,
    rulesExprs,
    exprs,
  }
}

function readScenarioStorage() {
  try {
    const raw = localStorage.getItem(SCENARIOS_STORAGE_KEY)
    if (!raw) return { overrides: {}, custom: [] }
    const parsed = JSON.parse(raw)
    const rawOverrides = parsed?.overrides && typeof parsed.overrides === 'object' ? parsed.overrides : {}
    const overrides = {}
    for (const [k, v] of Object.entries(rawOverrides)) {
      if (!PROTECTION_TOGGLE_KEYS.has(k)) overrides[k] = v
    }
    const custom = Array.isArray(parsed?.custom)
      ? parsed.custom.filter((item) => item && !PROTECTION_TOGGLE_KEYS.has(String(item.key || '')))
      : []
    return { overrides, custom }
  } catch {
    return { overrides: {}, custom: [] }
  }
}

function writeScenarioStorage(store) {
  try {
    localStorage.setItem(SCENARIOS_STORAGE_KEY, JSON.stringify(store))
  } catch (e) {
    console.warn('Persist scenarios failed:', e)
  }
}

function buildScenariosFromStorage(store = readScenarioStorage()) {
  const list = DEFAULT_SCENARIOS.map((def) => buildScenarioEntry(def, store.overrides?.[def.key] || null, true))
  const seenKeys = new Set(list.map((s) => s.key))
  for (const item of store.custom || []) {
    if (!item || !item.key || PROTECTION_TOGGLE_KEYS.has(String(item.key)) || seenKeys.has(item.key)) continue
    const rulesExprs = dedupeExprList(item.rulesExprs || item.exprs)
    if (!rulesExprs.length) continue
    seenKeys.add(item.key)
    list.push(
      buildScenarioEntry(
        {
          key: String(item.key),
          title: String(item.title || '自定义场景').trim(),
          desc: String(item.desc || '').trim(),
          defaultOutbound: String(item.defaultOutbound || 'Proxy').trim(),
          placement: item.defaultOutbound === 'block' ? 'block' : 'normal',
          rulesExprs,
        },
        null,
        false
      )
    )
  }
  return list
}

const scenarios = ref(buildScenariosFromStorage())

function syncScenariosToStorage(nextStore) {
  writeScenarioStorage(nextStore)
  scenarios.value = buildScenariosFromStorage(nextStore)
}

function parseAndValidateScenarioExprs(text) {
  const rawLines = String(text || '').split(/\r?\n/)
  const exprs = []
  const seen = new Set()
  for (let i = 0; i < rawLines.length; i++) {
    const trimmed = rawLines[i].trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    if (trimmed.includes('->')) {
      throw new Error(`第 ${i + 1} 行只需填写匹配表达式，不要包含 "->" 或出站目标`)
    }
    if (/^fallback\s*:/i.test(trimmed)) {
      throw new Error(`第 ${i + 1} 行不能使用 fallback 规则`)
    }
    if (/\bmac\s*\(/i.test(trimmed)) {
      throw new Error(`第 ${i + 1} 行包含 mac(...)，设备级规则请在「局域网设备专属分流」中配置`)
    }
    let parenDepth = 0
    for (const ch of trimmed) {
      if (ch === '(') parenDepth++
      if (ch === ')') parenDepth--
      if (parenDepth < 0) throw new Error(`第 ${i + 1} 行表达式圆括号 ( ) 不匹配`)
    }
    if (parenDepth !== 0) {
      throw new Error(`第 ${i + 1} 行表达式圆括号 ( ) 未闭合`)
    }
    const key = normalizeRuleExpr(trimmed)
    if (!seen.has(key)) {
      seen.add(key)
      exprs.push(trimmed)
    }
  }
  if (!exprs.length) {
    throw new Error('请至少填写一条有效的匹配表达式')
  }
  return exprs
}

function insertScenarioRules(rules, sc, outbound) {
  const existingKeys = new Set(rules.map((r) => normalizeRuleExpr(r.expr)))
  const toInsert = (sc.rulesExprs || [])
    .map((e) => String(e || '').trim())
    .filter((e) => e && !existingKeys.has(normalizeRuleExpr(e)))
    .map((expr) => ({ expr, outbound, must: false }))
  if (!toInsert.length) return
  if (sc.placement === 'cn' || sc.key === 'cn') {
    rules.push(...toInsert)
    return
  }
  const cnSc = scenarios.value.find((s) => s.key === 'cn')
  if (sc.placement === 'block') {
    const idx = rules.findIndex(
      (r) =>
        scenarios.value.some(
          (other) => other.key !== sc.key && other.placement !== 'block' && matchesScenario(r.expr, other)
        ) ||
        (cnSc && matchesScenario(r.expr, cnSc))
    )
    if (idx >= 0) rules.splice(idx, 0, ...toInsert)
    else rules.push(...toInsert)
    return
  }
  const idx = cnSc ? rules.findIndex((r) => matchesScenario(r.expr, cnSc)) : -1
  if (idx >= 0) rules.splice(idx, 0, ...toInsert)
  else rules.push(...toInsert)
}

function replaceScenarioRulesInPlace(rules, oldSc, newRulesExprs, targetOutbound) {
  const newExprKeys = new Set(newRulesExprs.map((e) => normalizeRuleExpr(e)))
  let insertAt = -1
  const remaining = []
  for (const r of rules) {
    const isOld = matchesScenario(r.expr, oldSc)
    const isDupNew = newExprKeys.has(normalizeRuleExpr(r.expr))
    if (isOld || isDupNew) {
      if (isOld && insertAt < 0) insertAt = remaining.length
      continue
    }
    remaining.push(r)
  }
  const replacement = newRulesExprs.map((expr) => ({ expr, outbound: targetOutbound, must: false }))
  if (insertAt >= 0) remaining.splice(insertAt, 0, ...replacement)
  else remaining.push(...replacement)
  return remaining
}

function getScenarioRule(sc) {
  const parsed = parseRoutingDae(routingSource.value?.content)
  return parsed.rules.find((r) => matchesScenario(r.expr, sc)) || null
}

function isScenarioActive(sc) {
  return !!getScenarioRule(sc)
}

function getScenarioOutbound(sc) {
  const r = getScenarioRule(sc)
  return r?.outbound || resolveScenarioDefaultOutbound(sc)
}

async function toggleScenario(sc) {
  if (busy.value || !routingSource.value) return
  busy.value = 'sc_' + sc.key
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    const hasExisting = parsed.rules.some((r) => matchesScenario(r.expr, sc))
    let successMessage = ''
    if (hasExisting) {
      parsed.rules = parsed.rules.filter((r) => !matchesScenario(r.expr, sc))
      successMessage = `已停用【${sc.title}】`
    } else {
      insertScenarioRules(parsed.rules, sc, resolveScenarioDefaultOutbound(sc))
      successMessage = `已启用【${sc.title}】`
    }
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    if (!hasExisting && (!sc.builtin || sc.modified)) {
      await validateRoutingContent(newContent)
    }
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    msg.value = successMessage
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '更新场景失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function changeScenarioOutbound(sc, newOutbound) {
  if (busy.value || !routingSource.value) return
  busy.value = 'sc_out_' + sc.key
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    const hasMatched = parsed.rules.some((r) => matchesScenario(r.expr, sc))
    if (hasMatched) {
      parsed.rules = replaceScenarioRulesInPlace(parsed.rules, sc, sc.rulesExprs || [], newOutbound)
    } else {
      insertScenarioRules(parsed.rules, sc, newOutbound)
    }
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    msg.value = `已更新【${sc.title}】走向`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '更新失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 全局场景内联编辑 / 新增 / 删除 / 恢复默认 ---------------- */
const editingScenarioKey = ref(null)
const scenarioEditForm = ref({
  title: '',
  desc: '',
  exprsText: '',
  defaultOutbound: 'Proxy',
})
const scenarioEditError = ref('')

function toggleScenarioEditor(sc) {
  scenarioEditError.value = ''
  if (editingScenarioKey.value === sc.key) {
    editingScenarioKey.value = null
    return
  }
  editingScenarioKey.value = sc.key
  scenarioEditForm.value = {
    title: sc.title,
    desc: sc.desc || '',
    exprsText: (sc.rulesExprs || []).join('\n'),
    defaultOutbound: resolveScenarioDefaultOutbound(sc),
  }
}

function closeScenarioEditor() {
  editingScenarioKey.value = null
  scenarioEditError.value = ''
}

async function saveScenarioEdit(sc) {
  if (busy.value) return
  scenarioEditError.value = ''
  const title = String(scenarioEditForm.value.title || '').trim()
  const desc = String(scenarioEditForm.value.desc || '').trim()
  const defaultOutbound = String(scenarioEditForm.value.defaultOutbound || resolveDefaultProxyOutbound()).trim()
  if (!title) {
    scenarioEditError.value = '请输入场景名称'
    return
  }
  let rulesExprs = []
  try {
    rulesExprs = parseAndValidateScenarioExprs(scenarioEditForm.value.exprsText)
  } catch (e) {
    scenarioEditError.value = e.message
    return
  }

  busy.value = 'sc_edit_' + sc.key
  msg.value = ''
  try {
    const parsed = routingSource.value ? parseRoutingDae(routingSource.value.content) : null
    const matchedRule = parsed?.rules?.find((r) => matchesScenario(r.expr, sc)) || null
    const wasActive = Boolean(matchedRule)

    if (wasActive && routingSource.value && parsed) {
      const prevDefault = resolveScenarioDefaultOutbound(sc)
      const outboundChanged = defaultOutbound !== prevDefault
      const targetOutbound = outboundChanged ? defaultOutbound : matchedRule.outbound
      parsed.rules = replaceScenarioRulesInPlace(parsed.rules, sc, rulesExprs, targetOutbound)
      const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
      await validateRoutingContent(newContent)
      const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
      await waitForSave(res, api.waitOperation)
      await data.refreshConfig()
      await data.refreshRules()
    }

    const store = readScenarioStorage()
    if (sc.builtin) {
      const def = DEFAULT_SCENARIOS.find((d) => d.key === sc.key)
      const candidate = { title, desc, defaultOutbound, rulesExprs }
      if (def && isSameAsDefaultScenario(def, candidate)) {
        delete store.overrides[sc.key]
      } else {
        store.overrides[sc.key] = candidate
      }
    } else {
      const idx = store.custom.findIndex((c) => c.key === sc.key)
      const updated = { key: sc.key, title, desc, defaultOutbound, rulesExprs }
      if (idx >= 0) store.custom[idx] = updated
      else store.custom.push(updated)
    }
    syncScenariosToStorage(store)
    editingScenarioKey.value = null
    msg.value = `已保存【${title}】配置${wasActive ? '并同步生效' : ''}`
    msgKind.value = 'ok'
  } catch (e) {
    scenarioEditError.value = e.message || '保存失败'
    msg.value = '保存场景失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function resetScenarioToDefault(sc) {
  if (busy.value || !sc.builtin) return
  const def = DEFAULT_SCENARIOS.find((d) => d.key === sc.key)
  if (!def) return
  busy.value = 'sc_reset_' + sc.key
  msg.value = ''
  try {
    const parsed = routingSource.value ? parseRoutingDae(routingSource.value.content) : null
    const matchedRule = parsed?.rules?.find((r) => matchesScenario(r.expr, sc)) || null
    const wasActive = Boolean(matchedRule)

    if (wasActive && routingSource.value && parsed) {
      const modifiedDefault = resolveScenarioDefaultOutbound(sc)
      const defaultOut = resolveScenarioDefaultOutbound(def)
      const targetOutbound =
        matchedRule.outbound === modifiedDefault && modifiedDefault !== defaultOut
          ? defaultOut
          : matchedRule.outbound
      parsed.rules = replaceScenarioRulesInPlace(parsed.rules, sc, def.rulesExprs, targetOutbound)
      const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
      const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
      await waitForSave(res, api.waitOperation)
      await data.refreshConfig()
      await data.refreshRules()
    }

    const store = readScenarioStorage()
    delete store.overrides[sc.key]
    syncScenariosToStorage(store)
    if (editingScenarioKey.value === sc.key) {
      editingScenarioKey.value = null
      scenarioEditError.value = ''
    }
    msg.value = `已恢复【${def.title}】默认配置`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '恢复默认失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function deleteCustomScenario(sc) {
  if (busy.value || sc.builtin) return
  const active = isScenarioActive(sc)
  if (!confirm(`确定删除自定义场景「${sc.title}」？${active ? '其生效中的路由规则也将一并移除。' : ''}`)) return
  busy.value = 'sc_del_' + sc.key
  msg.value = ''
  try {
    if (active && routingSource.value) {
      const parsed = parseRoutingDae(routingSource.value.content)
      parsed.rules = parsed.rules.filter((r) => !matchesScenario(r.expr, sc))
      const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
      const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
      await waitForSave(res, api.waitOperation)
      await data.refreshConfig()
      await data.refreshRules()
    }
    const store = readScenarioStorage()
    store.custom = store.custom.filter((c) => c.key !== sc.key)
    syncScenariosToStorage(store)
    if (editingScenarioKey.value === sc.key) {
      editingScenarioKey.value = null
      scenarioEditError.value = ''
    }
    msg.value = `已删除自定义场景【${sc.title}】`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '删除场景失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

const showAddScenarioModal = ref(false)
const newScenarioForm = ref({
  title: '',
  desc: '',
  exprsText: '',
  defaultOutbound: resolveDefaultProxyOutbound(),
  activateNow: true,
})
const newScenarioError = ref('')

const scenarioExprPicks = [
  { val: 'domain(geosite:steam)', label: 'Steam' },
  { val: 'domain(geosite:apple)', label: 'Apple' },
  { val: 'domain(geosite:microsoft)', label: 'Microsoft' },
  { val: 'dip(geoip:us)', label: '美国 IP' },
  { val: 'dport(853)', label: '端口 853' },
]

function openCreateScenarioModal() {
  newScenarioError.value = ''
  newScenarioForm.value = {
    title: '',
    desc: '',
    exprsText: '',
    defaultOutbound: resolveDefaultProxyOutbound(),
    activateNow: true,
  }
  showAddScenarioModal.value = true
}

function appendScenarioExprPick(expr) {
  const cur = String(newScenarioForm.value.exprsText || '').trim()
  const lines = cur ? cur.split(/\r?\n/).map((l) => l.trim()).filter(Boolean) : []
  if (!lines.some((l) => normalizeRuleExpr(l) === normalizeRuleExpr(expr))) {
    lines.push(expr)
    newScenarioForm.value.exprsText = lines.join('\n')
  }
}

async function submitCreateScenario() {
  if (busy.value) return
  newScenarioError.value = ''
  const title = String(newScenarioForm.value.title || '').trim()
  const desc = String(newScenarioForm.value.desc || '').trim()
  const defaultOutbound = String(newScenarioForm.value.defaultOutbound || resolveDefaultProxyOutbound()).trim()
  const activateNow = Boolean(newScenarioForm.value.activateNow)

  if (!title) {
    newScenarioError.value = '请输入场景名称'
    return
  }
  let rulesExprs = []
  try {
    rulesExprs = parseAndValidateScenarioExprs(newScenarioForm.value.exprsText)
  } catch (e) {
    newScenarioError.value = e.message
    return
  }

  const key = 'custom_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 6)
  const entry = buildScenarioEntry(
    {
      key,
      title,
      desc: desc || rulesExprs.join(' · '),
      defaultOutbound,
      placement: defaultOutbound === 'block' ? 'block' : 'normal',
      rulesExprs,
    },
    null,
    false
  )

  busy.value = 'sc_create'
  msg.value = ''
  try {
    if (activateNow && routingSource.value) {
      const parsed = parseRoutingDae(routingSource.value.content)
      insertScenarioRules(parsed.rules, entry, resolveScenarioDefaultOutbound(entry))
      const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
      await validateRoutingContent(newContent)
      const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
      await waitForSave(res, api.waitOperation)
      await data.refreshConfig()
      await data.refreshRules()
    }

    const store = readScenarioStorage()
    store.custom.push({
      key: entry.key,
      title: entry.title,
      desc: entry.desc,
      defaultOutbound: entry.defaultOutbound,
      rulesExprs: entry.rulesExprs,
    })
    syncScenariosToStorage(store)
    showAddScenarioModal.value = false
    msg.value = `已新增场景策略【${entry.title}】${activateNow && routingSource.value ? '并启用' : ''}`
    msgKind.value = 'ok'
  } catch (e) {
    newScenarioError.value = e.message || '创建失败'
    msg.value = '新增场景失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 自定义条件规则 ---------------- */
const trafficRules = computed(() => data.rules || [])

function isFallbackEntry(rule) {
  if (!rule) return false
  return Boolean(rule.is_fallback || /^fallback\s*:/i.test(String(rule.expression || '').trim()))
}

const nonFallbackTrafficRules = computed(() =>
  trafficRules.value.filter((r) => !isFallbackEntry(r))
)

const effectiveFallbackRule = computed(() => {
  if (data.fallbackRule) return data.fallbackRule
  const found = trafficRules.value.find((r) => isFallbackEntry(r))
  if (!found) return null
  const out = found.outbound || String(found.expression || '').replace(/^fallback\s*:\s*/i, '').trim()
  return out ? { ...found, outbound: out } : null
})

const customRules = computed(() => {
  return nonFallbackTrafficRules.value
    .filter((r) => {
      const e = r.expression || ''
      const device = parseDeviceRule(e)
      if (
        device &&
        ((!device.tags.length && !device.geoips.length) ||
          (device.tags.every((tag) => granularServices.some((s) => s.geosite === tag)) &&
            device.geoips.every((g) => granularServices.some((s) => s.geoip === g))))
      ) {
        return false
      }
      if (scenarios.value.some((sc) => matchesScenario(e, sc))) return false
      if (PROTECTION_TOGGLES.some((p) => matchesScenario(e, p))) return false
      return true
    })
    .filter((r) => `${r.expression} ${r.outbound}`.toLowerCase().includes(query.value.toLowerCase()))
})

function isProtectionRule(rule) {
  const expr = String(rule?.expression || '').trim()
  if (rule?.must) return true
  if (/pname\([^)]*\bmosdns\b/i.test(expr) && /dport\(\s*53\s*\)/i.test(expr)) return true
  if (/pname\([^)]*\bnexttrace\b/i.test(expr)) return true
  if (expr === 'dip(192.168.0.142)' || expr === 'dip(geoip:private)') return true
  if (/^domain\([^)]*\bsuffix:/i.test(expr) && rule?.must) return true
  if (/^dport\(\s*853\s*\)$/i.test(expr) || /^ipversion\(\s*6\s*\)$/i.test(expr) || /^dport\(\s*5223\s*\)$/i.test(expr)) return true
  if (expr.includes('3478') || expr.includes('19302')) return true
  if (/l4proto\(\s*udp\s*\)/i.test(expr) && /dport\(\s*443\s*\)/i.test(expr)) return true
  if (expr.includes('dport(53)') && rule?.outbound === 'block') return true
  return false
}

function semanticTitle(rule) {
  const expr = (rule.expression || '').trim()
  if (/pname\([^)]*\bmosdns\b/i.test(expr) && /dport\(\s*53\s*\)/i.test(expr)) return 'mosdns 本地 DNS 回环保护'
  if (/pname\([^)]*\bnexttrace\b/i.test(expr)) return 'NextTrace 路由诊断直连'
  if (expr === 'dip(192.168.0.142)') return '网关控制台回环保护'
  if (expr === 'dip(geoip:private)') return '局域网私网网段直连'
  if (/l4proto\(\s*udp\s*\)/i.test(expr) && /dport\(\s*443\s*\)/i.test(expr)) return 'QUIC (UDP/443) 直连回退保护'
  if (/^dport\(\s*853\s*\)$/i.test(expr)) return '阻断 DoT (853) 防绕过'
  if (expr.includes('3478') || expr.includes('19302')) return '阻断 WebRTC STUN 防 IP 泄露'
  if (/^ipversion\(\s*6\s*\)$/i.test(expr)) return '阻断 IPv6 防 DNS/流量泄露'
  if (expr === 'dport(5223)') return 'Apple APNs 消息推送直连'
  if (expr.includes('geosite:tencent')) return '微信 / 腾讯与苹果推送直连'
  if (expr === 'dip(geoip:telegram)') return 'Telegram MTProto IP 网段'
  if (expr === 'dip(geoip:twitter)') return 'X (Twitter) IP 网段'
  if (expr === 'dip(geoip:cn)') return '中国大陆 IP 网段直连'
  if (expr.includes('dport(53)')) return rule.outbound === 'block' ? '外部 DNS 端口阻断' : '公共 DNS 端口直连'
  if (/^domain\([^)]*\bsuffix:/i.test(expr)) return rule.must ? '节点/管理域名直连保护' : '自定义域名规则'
  if (/^domain\(/.test(expr)) return '域名规则'
  if (/^dip\(/.test(expr)) return '目标 IP 规则'
  if (/^dport\(/.test(expr)) return '目标端口规则'
  return '自定义规则'
}

const openEditIdx = ref(null)
const editExpr = ref('')
const editOutbound = ref('direct')
const editMust = ref(false)

function toggleEdit(idx, rule) {
  if (openEditIdx.value === idx) {
    openEditIdx.value = null
    return
  }
  openEditIdx.value = idx
  editExpr.value = rule.expression || ''
  editOutbound.value = rule.outbound || 'direct'
  editMust.value = !!rule.must
}

const exprPicks = [
  { val: 'domain(geosite:cn)', label: '国内网站' },
  { val: 'dip(geoip:cn)', label: '国内 IP 段' },
  { val: 'domain(geosite:tencent)', label: '微信 / 腾讯' },
  { val: 'domain(geosite:category-ads-all)', label: '广告域名' },
  { val: 'domain(google.com)', label: '指定域名' },
  { val: 'dip(geoip:private)', label: '局域网私网' },
  { val: 'dport(443)', label: '指定端口' },
]

async function validateRoutingContent(newContent) {
  if (!newContent || !/routing\s*\{[\s\S]*\}/.test(newContent)) {
    throw new Error('语法错误：缺少完整的 routing { ... } 块结构')
  }
  let braceDepth = 0
  for (const ch of newContent) {
    if (ch === '{') braceDepth++
    if (ch === '}') braceDepth--
    if (braceDepth < 0) throw new Error('语法错误：大括号 { } 不匹配')
  }
  if (braceDepth !== 0) throw new Error('语法错误：大括号 { } 未闭合')

  const m = newContent.match(/routing\s*\{([\s\S]*)\}/)
  if (m) {
    const lines = m[1].split(/\r?\n/)
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim()
      if (!trimmed || trimmed.startsWith('#')) continue
      const code = trimmed.split('#')[0].trim()
      if (!code || code.startsWith('fallback:')) continue
      const parts = code.split('->')
      if (parts.length !== 2 || !parts[0].trim() || !parts[1].trim()) {
        throw new Error(`语法错误（第 ${i + 1} 行）：规则必须为「条件表达式 -> 出站目标」格式`)
      }
      let parenDepth = 0
      for (const ch of parts[0]) {
        if (ch === '(') parenDepth++
        if (ch === ')') parenDepth--
        if (parenDepth < 0) throw new Error(`语法错误（第 ${i + 1} 行）：圆括号 ( ) 不匹配`)
      }
      if (parenDepth !== 0) {
        throw new Error(`语法错误（第 ${i + 1} 行）：条件表达式括号未闭合`)
      }
    }
  }

  const vRes = await api.validateConfig(
    [{ path: routingSource.value?.path || 'config.d/30-routing.dae', content: newContent }],
    'syntax'
  )
  if (
    vRes?.valid === false ||
    vRes?.diagnostics?.some((d) => d.severity === 'error' || d.severity === 'fatal')
  ) {
    const detail =
      vRes?.diagnostics
        ?.map((d) => d.message)
        .filter(Boolean)
        .join('；') || '内核配置语法校验未通过'
    throw new Error(`语法校验失败：${detail}`)
  }
}

async function saveRuleEdit(idx) {
  if (busy.value || !routingSource.value || !editExpr.value.trim()) return
  busy.value = 'save_rule_' + idx
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    if (idx < parsed.rules.length) {
      parsed.rules[idx] = {
        expr: editExpr.value.trim(),
        outbound: editOutbound.value,
        must: editMust.value,
      }
    }
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    await validateRoutingContent(newContent)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    openEditIdx.value = null
    msg.value = '规则更改已通过语法校验并保存'
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '保存失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function deleteRule(idx) {
  if (busy.value || !routingSource.value || !confirm('确定删除此分流规则？')) return
  busy.value = 'del_rule_' + idx
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    if (idx < parsed.rules.length) parsed.rules.splice(idx, 1)
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    openEditIdx.value = null
    msg.value = '规则已删除'
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '删除失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 添加规则 ---------------- */
const showAddModal = ref(false)
const newExpr = ref('')
const newOutbound = ref(resolveDefaultProxyOutbound())
const newMust = ref(false)

watch(defaultProxyOutbound, (next, prev) => {
  if (!showAddModal.value && (!newOutbound.value || newOutbound.value === prev || newOutbound.value === 'Proxy')) {
    newOutbound.value = next
  }
})

function openAddRuleModal() {
  newOutbound.value = resolveDefaultProxyOutbound()
  showAddModal.value = true
}

async function submitAddRule() {
  if (busy.value || !newExpr.value.trim() || !routingSource.value) return
  busy.value = 'add_rule'
  msg.value = ''
  try {
    const parsed = parseRoutingDae(routingSource.value.content)
    parsed.rules.push({
      expr: newExpr.value.trim(),
      outbound: newOutbound.value,
      must: newMust.value,
    })
    const newContent = generateRoutingDae(parsed.rules, parsed.fallback)
    await validateRoutingContent(newContent)
    const res = await api.writeConfigSource(routingSource.value.id, newContent, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    showAddModal.value = false
    newExpr.value = ''
    newMust.value = false
    msg.value = '自定义规则已通过语法校验并添加'
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '添加规则失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 代码视图 ---------------- */
const codeDraft = ref('')
const codeDirty = ref(false)

watch(
  () => routingSource.value?.content,
  (c) => {
    if (!codeDirty.value) codeDraft.value = c || ''
  },
  { immediate: true }
)

function onCodeInput() { codeDirty.value = true }
function resetCode() { codeDraft.value = routingSource.value?.content || ''; codeDirty.value = false }

async function saveCodeDraft() {
  if (busy.value || !routingSource.value) return
  busy.value = 'save_code'
  msg.value = ''
  try {
    await validateRoutingContent(codeDraft.value)
    const res = await api.writeConfigSource(routingSource.value.id, codeDraft.value, '*')
    await waitForSave(res, api.waitOperation)
    await data.refreshConfig()
    await data.refreshRules()
    codeDirty.value = false
    msg.value = '配置已通过语法校验并保存生效'
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '保存失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

/* ---------------- 路由测试 ---------------- */
const showTest = ref(false)
const testDomain = ref('google.com')
const testPort = ref(443)
const testing = ref(false)
const testResult = ref(null)
const testError = ref('')
const presets = ['google.com', 'gemini.google.com', 'github.com', 'baidu.com', 'bilibili.com', 'openai.com']

const testVerdictInfo = computed(() => {
  const ev = testResult.value?.evaluations?.[0]
  if (!ev) return null
  if (ev.outbound) {
    const matched = (ev.rules || []).find((r) => r.result === 'matched')
    return {
      outbound: ev.outbound,
      label: formatOutboundBadge(ev.outbound),
      ruleExpr: matched?.expression || null,
      dstIp: ev.dst_ip || null,
    }
  }
  const parsedRouting = parseRoutingDae(routingSource.value?.content)
  const fbOut = data.fallbackRule?.outbound || parsedRouting.fallback || resolveDefaultProxyOutbound()

  // 当 decision === 'indeterminate'（例如未带 dst_ip 导致前序 dip 规则 indeterminate）时，检查已命中或最终兜底的规则
  const rules = ev.rules || []
  const matched = rules.find((r) => r.result === 'matched' || r.result === 'match' || r.matched === true)
  if (matched) {
    const expr = (matched.expression || '').trim()
    let out = matched.outbound || matched.target || matched.action || ''
    if (!out && expr.includes('->')) {
      out = expr.split('->').pop().replace('(must)', '').trim()
    }
    if (!out && expr.startsWith('fallback:')) {
      out = expr.replace('fallback:', '').trim()
    }
    if (!out && expr) {
      const normExpr = expr.replace(/\s+/g, '')
      const parsedHit = parsedRouting.rules.find((r) => (r.expr || '').replace(/\s+/g, '') === normExpr)
      if (parsedHit?.outbound) {
        out = parsedHit.outbound
      } else {
        const apiHit = (data.rules || []).find((r) => {
          const rawExpr = String(r?.expression || r?.expr || '').trim()
          const lhs = rawExpr.includes('->') ? rawExpr.split('->')[0].trim() : rawExpr
          return lhs.replace(/\s+/g, '') === normExpr
        })
        if (apiHit) {
          out = apiHit.outbound || apiHit.target || apiHit.action || ''
          if (!out && typeof apiHit.expression === 'string' && apiHit.expression.includes('->')) {
            out = apiHit.expression.split('->').pop().replace('(must)', '').trim()
          }
        }
      }
    }
    if (!out) out = fbOut
    return {
      outbound: out,
      label: formatOutboundBadge(out),
      ruleExpr: expr,
      dstIp: ev.dst_ip || null,
    }
  }
  return {
    outbound: fbOut,
    label: formatOutboundBadge(fbOut) + ' (兜底 fallback)',
    ruleExpr: 'fallback: ' + fbOut,
    dstIp: ev.dst_ip || null,
  }
})

async function runTest() {
  const d = testDomain.value.trim()
  if (testing.value) return
  if (!d || !Number.isInteger(testPort.value) || testPort.value < 1 || testPort.value > 65535) {
    testError.value = '请输入域名与 1–65535 的端口'
    return
  }
  testing.value = true
  testError.value = ''
  testResult.value = null
  try {
    testResult.value = await api.routingTrace(d, testPort.value)
  } catch (e) {
    testError.value = e.message
  } finally {
    testing.value = false
  }
}

/* ---------------- 刷新 ---------------- */
async function refreshAllRules() {
  if (refreshing.value) return
  refreshing.value = true
  msg.value = ''
  try {
    await Promise.all([
      data.refreshConfig(),
      data.refreshRules(),
      data.refreshDnsRules(),
      data.refreshGroups(),
      loadLanDevices(),
      mosdnsCardRef.value?.refresh?.().catch(() => null),
    ])
    msg.value = '配置已刷新'
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = '刷新失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    refreshing.value = false
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

async function onMosdnsEngineChanged() {
  await Promise.allSettled([
    data.refreshConfig(),
    data.refreshRules(),
    data.refreshDnsRules(),
    loadDnsCache(),
  ])
}

/* ---------------- DNS 规则与缓存 ---------------- */
const dnsRequestRules = computed(() => (data.dnsRules || []).filter((r) => r.stage !== 'response'))
const dnsResponseRules = computed(() => (data.dnsRules || []).filter((r) => r.stage === 'response'))

function formatDnsAction(r) {
  if (!r) return '—'
  if (typeof r === 'string') return `上游: ${r}`
  if (r.action === 'upstream' && r.upstream) return `上游: ${r.upstream}`
  if (r.upstream && (!r.action || r.action === 'upstream')) return `上游: ${r.upstream}`
  if (r.action === 'upstream' && r.expression?.includes('->')) {
    const target = r.expression.split('->').pop().trim()
    if (target) return `上游: ${target}`
  }
  return r.action || r.outbound || '—'
}

function outboundClass(r) {
  if (!r) return ''
  const act = typeof r === 'string' ? r : r.action || r.outbound || ''
  if (act === 'reject' || act === 'block') return 'block'
  if (act === 'upstream' || act === 'direct' || r.upstream || typeof r === 'string') return 'direct'
  return 'proxy'
}

const dnsCacheList = ref([])
const cacheLoading = ref(false)
const cacheFilter = ref('')
const cacheTotal = ref(0)
const cacheUsage = ref(null)
const flushingDns = ref(false)
const deletingDnsKey = ref('')

// DNS 在线解析测试
const dnsQueryDomain = ref('')
const dnsQueryType = ref('A')
const dnsQueryCacheMode = ref('normal')
const dnsQuerying = ref(false)
const dnsQueryResult = ref(null)
const dnsQueryError = ref('')

// DNS 解析日志
const showDnsLog = ref(false)
const dnsLogLoading = ref(false)
const dnsLogList = ref([])
const dnsLogError = ref('')

async function loadDnsCache() {
  cacheLoading.value = true
  try {
    const c = await api.dnsCache()
    if (c) {
      dnsCacheList.value = c.entries || []
      cacheTotal.value = c.total ?? dnsCacheList.value.length
      cacheUsage.value = c.usage || null
    }
  } catch (e) {
    console.warn('Load DNS cache failed:', e)
  } finally {
    cacheLoading.value = false
  }
}

async function doDeleteDnsCacheEntry(entry) {
  const entryId = entry?.entry_id || entry?.id
  const key = entryId || `${entry?.domain || ''}:${entry?.type || ''}`
  if (!key || deletingDnsKey.value) return
  deletingDnsKey.value = key
  try {
    if (entryId) {
      await api.deleteDnsCacheEntry(entryId)
    } else if (entry?.domain) {
      await api.deleteDnsCacheByName({ domain: entry.domain, ...(entry.type ? { type: entry.type } : {}) })
    }
    dnsCacheList.value = dnsCacheList.value.filter(
      (e) => (e.entry_id || e.id || `${e.domain || ''}:${e.type || ''}`) !== key
    )
    cacheTotal.value = Math.max(0, cacheTotal.value - 1)
    msg.value = `已删除 DNS 缓存：${entry?.domain || key}`
    msgKind.value = 'ok'
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 2500)
  } catch (e) {
    msg.value = '删除缓存失败：' + (e.message || '未知错误')
    msgKind.value = 'bad'
  } finally {
    deletingDnsKey.value = ''
  }
}

async function runDnsQuery() {
  const domain = dnsQueryDomain.value.trim()
  if (!domain || dnsQuerying.value) return
  dnsQuerying.value = true
  dnsQueryError.value = ''
  dnsQueryResult.value = null
  try {
    dnsQueryResult.value = await api.dnsQuery({
      domain,
      type: dnsQueryType.value,
      cache_mode: dnsQueryCacheMode.value,
    })
  } catch (e) {
    dnsQueryError.value = e.message || 'DNS 解析测试失败'
  } finally {
    dnsQuerying.value = false
  }
}

function extractDnsAnswers(res) {
  if (!res || typeof res !== 'object') return []
  const raw = res.answers || res.records || res.ips || res.results || []
  if (!Array.isArray(raw)) return []
  return raw.map((a) => {
    if (typeof a === 'string') return a
    if (a && typeof a === 'object') {
      const val = a.value || a.data || a.address || a.ip || a.target || JSON.stringify(a)
      return [a.type, val, a.ttl != null ? `TTL ${a.ttl}s` : ''].filter(Boolean).join(' · ')
    }
    return String(a)
  })
}

async function loadDnsLog() {
  dnsLogLoading.value = true
  dnsLogError.value = ''
  try {
    const res = await api.dnsLog(100)
    dnsLogList.value = res?.entries || res?.logs || res?.items || (Array.isArray(res) ? res : [])
  } catch (e) {
    dnsLogError.value = e.message || '读取 DNS 日志失败'
  } finally {
    dnsLogLoading.value = false
  }
}

async function toggleDnsLog() {
  showDnsLog.value = !showDnsLog.value
  if (showDnsLog.value && !dnsLogList.value.length) {
    await loadDnsLog()
  }
}

function fmtDnsLogTime(raw) {
  if (!raw) return '—'
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? String(raw) : d.toLocaleTimeString('zh-CN', { hour12: false })
}

async function doFlushDns() {
  if (!confirm('确定清空全部 DNS 缓存？后续解析将重新向上游查询。')) return
  flushingDns.value = true
  msg.value = ''
  try {
    const res = await api.flushDnsCache()
    const count = res?.deleted ?? cacheTotal.value
    msg.value = `DNS 缓存已清空${count != null ? `（${count} 条）` : ''}`
    msgKind.value = 'ok'
    await loadDnsCache()
  } catch (e) {
    msg.value = '清空失败：' + e.message
    msgKind.value = 'bad'
  } finally {
    flushingDns.value = false
    setTimeout(() => { if (msgKind.value === 'ok') msg.value = '' }, 3000)
  }
}

const shownCache = computed(() => {
  const q = cacheFilter.value.trim().toLowerCase()
  const list = q
    ? dnsCacheList.value.filter((e) => (e.domain || '').toLowerCase().includes(q))
    : dnsCacheList.value
  return list.slice(0, 100)
})

function ttl(e) {
  if (!e.expires_at) return '—'
  const ms = new Date(e.expires_at).getTime() - Date.now()
  if (ms <= 0) return '已过期'
  const s = Math.round(ms / 1000)
  return s > 60 ? Math.round(s / 60) + ' 分' : s + ' 秒'
}

function statusClass(s) {
  if (!s) return ''
  return s === 'NOERROR' ? 'ok' : 'warn'
}

const dnsTabBadge = computed(() => cacheTotal.value || data.dnsRules.length || 0)

watch(tab, (t) => {
  if (t === 'dns' && !dnsCacheList.value.length) loadDnsCache()
})

onMounted(async () => {
  loadDnsCache()
  loadLanDevices()
  if (!data.rules.length || !data.config || !data.dnsRules.length || !data.groups.length) {
    await Promise.allSettled([data.refreshConfig(), data.refreshRules(), data.refreshDnsRules(), data.refreshGroups()])
  }
})
</script>

<template>
  <div class="rules-view">
    <!-- 顶栏：UniFi 风格单行紧凑顶栏 -->
    <header class="top-nav">
      <div class="nav-left">
        <h1 class="title">{{ debugMode ? '路由与分流策略' : '设备分流' }}</h1>
      </div>

      <!-- 核心路由主模式：紧凑胶囊切换 -->
      <div class="mode-capsule" role="radiogroup" aria-label="路由主模式">
        <button
          v-for="m in modes"
          :key="m.key"
          class="mode-item"
          :class="{ active: currentMode === m.key }"
          :disabled="!!busy"
          @click="switchMode(m.key)"
        >
          <span class="dot" v-if="currentMode === m.key"></span>
          {{ m.name }}
        </button>
      </div>

      <div class="nav-actions">
        <button
          class="ghost-btn"
          :class="{ 'debug-badge': debugMode }"
          :title="debugMode ? '切换回标准设备分流视图' : '展开底层路由、DNS 与配置源'"
          @click="debugMode ? exitDebugMode() : (debugMode = true)"
        >
          {{ debugMode ? '专家模式 · 开' : '专家模式' }}
        </button>
        <button v-if="debugMode" class="ghost-btn" @click="showTest = true">
          <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
            <path d="M4 12h16M14 6l6 6-6 6" />
          </svg>
          测试
        </button>
        <button class="ghost-btn" :disabled="refreshing" @click="refreshAllRules">
          {{ refreshing ? '…' : '刷新' }}
        </button>
      </div>
    </header>

    <!-- 顶部消息通知 -->
    <div v-if="msg" class="top-toast" :class="{ ok: msgKind === 'ok' }">
      {{ msg }}
    </div>

    <!-- 导航 Tabs（高级调试模式下显示 DNS 与配置源） -->
    <nav v-if="debugMode" class="sub-tabs">
      <button :class="{ on: tab === 'traffic' }" @click="tab = 'traffic'">
        分流策略 <span class="badge-num">{{ nonFallbackTrafficRules.length }}</span>
      </button>
      <button :class="{ on: tab === 'dns' }" @click="tab = 'dns'">
        DNS 调度与缓存 <span class="badge-num">{{ dnsTabBadge }}</span>
      </button>
      <button :class="{ on: tab === 'files' }" @click="tab = 'files'">
        配置源 <span class="badge-num">{{ data.config?.sources?.length || 0 }}</span>
      </button>
    </nav>

    <!-- TAB 1: 分流策略 (重点重构：支持设备级 Disney+/Netflix/AI 平台细分) -->
    <main v-if="tab === 'traffic'" class="main-flow">
      <!-- 模块 1：局域网设备专属定向（支持按平台精准指定） -->
      <section class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            
            <div class="ph-title-wrap">
              <span class="ph-title">局域网设备专属分流</span>
              <span class="ph-sub">按设备指定服务出口，展开明细后独立调整</span>
            </div>
          </div>
          <button class="cta-btn" @click="openAddDeviceModal">
            + 添加设备专属策略
          </button>
        </div>

        <!-- 设备专属表格 -->
        <div v-if="configuredDevices.length" class="table-wrap">
          <table class="clean-table">
            <thead>
              <tr>
                <th style="min-width: 200px">设备标识 (IP / MAC)</th>
                <th style="min-width: 320px">已配置的细分平台走向</th>
                <th style="min-width: 170px">其它默认流量</th>
                <th style="width: 110px; text-align: center">细分配置</th>
                <th style="width: 44px; text-align: center">移除</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="dev in configuredDevices" :key="dev.id">
                <tr :class="{ 'row-expanded': expandedDevId === dev.id }">
                  <td>
                    <div class="dev-cell">
                      <div>
                        <div class="dev-cell-name">{{ dev.label }}</div>
                        <div class="dev-cell-meta mono">
                          <span v-if="dev.ip" class="ip-chip">{{ dev.ip }}</span>
                          <span v-if="dev.mac" class="mac-text">{{ dev.mac }}</span>
                          <span v-else class="mac-text">IP 匹配</span>
                        </div>
                      </div>
                    </div>
                  </td>

                  <!-- 细分走向摘要徽章 (Disney+、Netflix、OpenAI...) -->
                  <td>
                    <div class="svc-badges-wrap">
                      <template v-if="Object.keys(dev.services).length">
                        <span
                          v-for="(ob, sKey) in dev.services"
                          :key="sKey"
                          class="svc-chip"
                          :class="granularServices.find(s => s.key === sKey)?.group || 'media'"
                          :title="`${granularServices.find(s => s.key === sKey)?.name || sKey} ➔ ${formatOutboundBadge(ob)}`"
                        >
                          <ServiceIcon :name="sKey" :size="14" />
                          <span class="chip-name">{{ granularServices.find(s => s.key === sKey)?.shortName || granularServices.find(s => s.key === sKey)?.name || sKey }}:</span>
                          <span class="chip-target">{{ formatShortOutboundBadge(ob) }}</span>
                        </span>
                      </template>
                      <span v-else class="mute small">未单独细分，跟随默认流量</span>
                    </div>
                  </td>

                  <!-- 基础默认流量 -->
                  <td>
                    <div class="select-cell">
                      <select
                        class="clean-select base sm"
                        :value="dev.base || 'none'"
                        :disabled="!!busy"
                        @change="setDeviceServiceRoute(dev.id, 'base', $event.target.value)"
                      >
                        <option value="none">跟随全局规则 (推荐 - 智能分流)</option>
                        <option :value="defaultProxyOutbound">全局代理池 ({{ defaultProxyOutbound }})</option>
                        <option value="direct">全部直连 (不走代理)</option>
                        <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                          {{ opt.label }}
                        </option>
                      </select>
                    </div>
                  </td>

                  <!-- 展开/收起细分设置 -->
                  <td style="text-align: center">
                    <button
                      class="ghost-btn sm detail-toggle"
                      :aria-expanded="expandedDevId === dev.id"
                      :class="{ primary: expandedDevId === dev.id }"
                      @click="expandedDevId = expandedDevId === dev.id ? null : dev.id"
                    >
                      {{ expandedDevId === dev.id ? '收起明细' : '细分设置' }}
                    </button>
                  </td>

                  <!-- 移除设备 -->
                  <td style="text-align: center">
                    <button
                      class="icon-btn del"
                      title="移除此设备全部规则"
                      @click="removeDeviceAllRules(dev.id)"
                    >
                      ×
                    </button>
                  </td>
                </tr>

                <!-- 手风琴展开行：对每个平台精准下拉选择走向 -->
                <tr v-if="expandedDevId === dev.id" class="expanded-drawer-row">
                  <td colspan="5" class="drawer-td">
                    <div class="device-drawer-box">
                      <div
                        v-for="(grp, gIdx) in serviceGroups"
                        :key="grp.key"
                        class="drawer-section"
                        :style="gIdx > 0 ? { marginTop: '12px' } : undefined"
                      >
                        <div class="ds-title"><span>{{ grp.drawerTitle }}</span></div>
                        <div class="ds-grid">
                          <div
                            v-for="svc in granularServices.filter(s => s.group === grp.key)"
                            :key="svc.key"
                            class="ds-item"
                          >
                            <span class="ds-item-label">
                              <ServiceIcon :name="svc.key" :size="18" />
                              <b>{{ svc.name }}</b>
                            </span>
                            <select
                              class="clean-select sm"
                              :class="grp.key"
                              :value="dev.services[svc.key] || 'none'"
                              :disabled="!!busy"
                              @change="setDeviceServiceRoute(dev.id, svc.key, $event.target.value)"
                            >
                              <option value="none">跟随默认 (未单独指定)</option>
                              <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                                {{ opt.label }}
                              </option>
                            </select>
                          </div>
                        </div>
                      </div>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>

        <div v-else-if="!unconfiguredLanDevices.length" class="empty-state" @click="openAddDeviceModal">
          <span class="es-text">暂未配置设备专属分流，点击从在线设备列表中添加（支持 Disney+ 走香港、Netflix 走台湾等精准分流）</span>
        </div>

        <!-- UniFi 风格：局域网在线终端即点即配 -->
        <div v-if="unconfiguredLanDevices.length" class="online-clients-box">
          <div class="oc-head">
            <span class="oc-title">局域网在线终端 ({{ unconfiguredLanDevices.length }})</span>
            <button type="button" class="ghost-btn sm" :disabled="lanLoading" @click="loadLanDevices">
              {{ lanLoading ? '扫描中…' : '刷新终端' }}
            </button>
          </div>
          <div class="oc-grid">
            <div v-for="d in unconfiguredLanDevices" :key="d.mac || d.ip" class="oc-row">
              <div class="oc-info">
                <span class="oc-dot"></span>
                <span class="oc-ip mono">{{ d.ip || '—' }}</span>
                <span v-if="d.mac" class="oc-mac mono">{{ d.mac }}</span>
                <span v-if="d.conns" class="oc-conns mono">{{ d.conns }} 连接</span>
              </div>
              <div class="oc-actions">
                <select
                  class="clean-select sm"
                  :disabled="!!busy"
                  :aria-label="`为 ${d.ip || d.mac} 选择默认出口`"
                  @change="$event.target.value && quickAssignDevice(d, $event.target.value)"
                >
                  <option value="">快速指派出口…</option>
                  <option :value="defaultProxyOutbound">全局代理 ({{ defaultProxyOutbound }})</option>
                  <option value="direct">全部直连</option>
                  <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                    {{ opt.label }}
                  </option>
                </select>
                <button
                  type="button"
                  class="ghost-btn sm"
                  :disabled="!!busy"
                  @click="openAddDeviceModal(); onSelectDevice(d)"
                >配置细分</button>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- 模块 2：全局兜底分流场景（仅调试模式可见） -->
      <section v-if="debugMode" class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            <div class="ph-title-wrap">
              <span class="ph-title">全局兜底分流场景</span>
              <span class="ph-sub">按需开启常用分流策略，支持自由编辑或新增自定义场景</span>
            </div>
          </div>
          <button class="cta-btn sm" :disabled="!!busy" @click="openCreateScenarioModal">
            + 新增场景策略
          </button>
        </div>

        <div class="scenario-list">
          <div
            v-for="sc in scenarios"
            :key="sc.key"
            class="scenario-row"
            :class="{ active: isScenarioActive(sc), open: editingScenarioKey === sc.key }"
          >
            <div class="sr-main">
              <div class="sr-left">
                <div class="sr-info">
                  <div class="sr-title-row">
                    <span class="sr-title">{{ sc.title }}</span>
                    <span v-if="!sc.builtin" class="sr-badge custom">自定义</span>
                    <span v-else-if="sc.modified" class="sr-badge modified">已修改</span>
                    <span v-else-if="sc.placement === 'block'" class="sr-badge block">防护</span>
                  </div>
                  <div v-if="!sc.modified && sc.serviceKeys?.length" class="sr-desc sr-desc-icons">
                    <span
                      v-for="svc in sc.serviceKeys.map(k => granularServices.find(s => s.key === k)).filter(Boolean)"
                      :key="svc.key"
                      class="sr-svc-mini"
                    >
                      <ServiceIcon :name="svc.key" :size="14" />
                      <span>{{ svc.shortName || svc.name }}</span>
                    </span>
                    <span v-if="sc.note" class="sr-svc-note">{{ sc.note }}</span>
                  </div>
                  <div v-else class="sr-desc">{{ sc.desc }}</div>
                </div>
              </div>

              <div class="sr-right" @click.stop>
                <div v-if="isScenarioActive(sc)" class="sr-outbound-wrap">
                  <span class="sr-label">走向:</span>
                  <select
                    :value="getScenarioOutbound(sc)"
                    class="clean-select sm"
                    :disabled="!!busy"
                    @change="changeScenarioOutbound(sc, $event.target.value)"
                  >
                    <option v-for="opt in scenarioOutboundOptions" :key="opt.value" :value="opt.value">
                      {{ opt.label }}
                    </option>
                    <option
                      v-if="!scenarioOutboundOptions.some(o => o.value === getScenarioOutbound(sc))"
                      :value="getScenarioOutbound(sc)"
                    >
                      {{ getScenarioOutbound(sc) }}
                    </option>
                  </select>
                </div>

                <div class="sr-actions">
                  <button
                    v-if="sc.builtin && sc.modified"
                    type="button"
                    class="ghost-btn sm"
                    :disabled="!!busy"
                    title="恢复该内置场景为默认配置"
                    @click="resetScenarioToDefault(sc)"
                  >
                    恢复默认
                  </button>
                  <button
                    v-if="!sc.builtin"
                    type="button"
                    class="ghost-btn sm del"
                    :disabled="!!busy"
                    title="删除此自定义场景"
                    @click="deleteCustomScenario(sc)"
                  >
                    删除
                  </button>
                  <button
                    type="button"
                    class="ghost-btn sm"
                    :class="{ primary: editingScenarioKey === sc.key }"
                    :disabled="!!busy"
                    @click="toggleScenarioEditor(sc)"
                  >
                    {{ editingScenarioKey === sc.key ? '收起' : '编辑' }}
                  </button>
                </div>

                <button
                  class="switch-pill"
                  :class="{ on: isScenarioActive(sc) }"
                  :disabled="!!busy"
                  :title="isScenarioActive(sc) ? '点击停用' : '点击启用'"
                  @click="toggleScenario(sc)"
                >
                  <span class="switch-dot"></span>
                </button>
              </div>
            </div>

            <!-- 内联场景编辑器 -->
            <div v-if="editingScenarioKey === sc.key" class="sr-editor" @click.stop>
              <div class="sr-editor-grid">
                <label class="form-field">
                  <span>场景名称</span>
                  <input
                    v-model="scenarioEditForm.title"
                    class="clean-input"
                    placeholder="例如：全局 AI 智能服务"
                  />
                </label>
                <label class="form-field">
                  <span>启用时默认出站</span>
                  <select v-model="scenarioEditForm.defaultOutbound" class="clean-select">
                    <option v-for="opt in scenarioOutboundOptions" :key="opt.value" :value="opt.value">
                      {{ opt.label }}
                    </option>
                    <option
                      v-if="scenarioEditForm.defaultOutbound && !scenarioOutboundOptions.some(o => o.value === scenarioEditForm.defaultOutbound)"
                      :value="scenarioEditForm.defaultOutbound"
                    >
                      {{ scenarioEditForm.defaultOutbound }}
                    </option>
                  </select>
                </label>
              </div>

              <label class="form-field" style="margin-top: 10px">
                <span>场景说明</span>
                <input
                  v-model="scenarioEditForm.desc"
                  class="clean-input"
                  placeholder="简要描述该场景匹配的服务或用途"
                />
              </label>

              <label class="form-field" style="margin-top: 10px">
                <span>匹配表达式（每行一条）</span>
                <textarea
                  v-model="scenarioEditForm.exprsText"
                  class="code-textarea mono sr-expr-textarea"
                  rows="3"
                  spellcheck="false"
                  placeholder="domain(geosite:openai, geosite:anthropic)&#10;dip(geoip:telegram)"
                ></textarea>
              </label>

              <div v-if="scenarioEditError" class="sr-editor-err">{{ scenarioEditError }}</div>

              <div class="sr-editor-foot">
                <span class="sr-editor-hint">
                  {{ isScenarioActive(sc) ? '当前已启用：保存将同步替换生效中的路由规则。' : '当前未启用：保存后将在下次开启时按新规则生效。' }}
                </span>
                <div class="sr-editor-btns">
                  <button
                    v-if="sc.builtin && sc.modified"
                    type="button"
                    class="ghost-btn sm"
                    :disabled="!!busy"
                    @click="resetScenarioToDefault(sc)"
                  >
                    恢复默认
                  </button>
                  <button
                    v-if="!sc.builtin"
                    type="button"
                    class="ghost-btn sm del"
                    :disabled="!!busy"
                    @click="deleteCustomScenario(sc)"
                  >
                    删除
                  </button>
                  <button type="button" class="ghost-btn sm" :disabled="!!busy" @click="closeScenarioEditor">
                    取消
                  </button>
                  <button type="button" class="cta-btn sm" :disabled="!!busy" @click="saveScenarioEdit(sc)">
                    {{ busy === 'sc_edit_' + sc.key ? '保存中…' : '保存更改' }}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- 模块 3：自定义与底层规则（仅调试模式可见） -->
      <section v-if="debugMode" class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            
            <div class="ph-title-wrap">
              <span class="ph-title">自定义条件与底层保护规则 ({{ customRules.length }})</span>
              <span class="ph-sub">包含 NextTrace 诊断直连、私网保护与自定义表达式</span>
            </div>
          </div>

          <div class="panel-actions">
            <input
              v-model="query"
              class="search-mini"
              placeholder="搜索条件或动作…"
            />
            <div class="view-pill-group">
              <button :class="{ on: view === 'semantic' }" @click="view = 'semantic'">语义</button>
              <button :class="{ on: view === 'code' }" @click="view = 'code'">代码</button>
            </div>
            <button class="ghost-btn primary" @click="openAddRuleModal">
              + 添加规则
            </button>
          </div>
        </div>

        <!-- 代码模式 -->
        <div v-if="view === 'code'" class="code-box">
          <textarea
            v-model="codeDraft"
            class="code-textarea mono"
            rows="12"
            spellcheck="false"
            @input="onCodeInput"
          ></textarea>
          <div class="code-foot">
            <button :disabled="!codeDirty || !!busy" class="ghost-btn" @click="resetCode">还原</button>
            <button class="cta-btn" :disabled="!codeDirty || !!busy" @click="saveCodeDraft">
              {{ busy === 'save_code' ? '保存中…' : '保存并应用' }}
            </button>
          </div>
        </div>

        <!-- 规则精简列表 -->
        <div v-else class="compact-rules-list">
          <div
            v-for="r in customRules"
            :key="r.rule_id || r.index"
            class="cr-row"
            :class="{ open: openEditIdx === r.index }"
            @click="toggleEdit(r.index, r)"
          >
            <div class="cr-main">
              <span class="cr-idx mono">#{{ r.index }}</span>
              <div class="cr-info">
                <span class="cr-kind" :class="isProtectionRule(r) ? 'protect' : 'custom'">
                  {{ isProtectionRule(r) ? '底层保护' : '自定义' }}
                </span>
                <span class="cr-title">{{ semanticTitle(r) }}</span>
                <code class="cr-expr mono">{{ r.expression }}</code>
                <span v-if="r.must" class="cr-must">must</span>
              </div>
              <div class="cr-action" @click.stop>
                <span
                  class="pill-tag"
                  :class="
                    r.outbound === 'direct'
                      ? 'direct'
                      : ['block', 'reject'].includes(r.outbound)
                      ? 'block'
                      : 'proxy'
                  "
                >
                  {{ r.outbound }}
                </span>
                <button class="icon-btn edit" @click="toggleEdit(r.index, r)">⋯</button>
              </div>
            </div>

            <!-- 内联快捷编辑 -->
            <div v-if="openEditIdx === r.index" class="cr-editor" @click.stop>
              <div class="editor-row">
                <input v-model="editExpr" class="cr-input expr" placeholder="表达式" />
                <select v-model="editOutbound" class="clean-select">
                  <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                    {{ opt.label }}
                  </option>
                  <option value="block">block (阻断)</option>
                </select>
                <button class="ghost-btn del" :disabled="!!busy" @click="deleteRule(r.index)">删除</button>
                <button class="cta-btn sm" :disabled="!!busy" @click="saveRuleEdit(r.index)">保存</button>
              </div>
            </div>
          </div>

          <!-- 兜底规则 -->
          <div v-if="effectiveFallbackRule" class="cr-row fallback">
            <div class="cr-main">
              <span class="cr-idx mono">↳</span>
              <div class="cr-info">
                <span class="cr-title">默认兜底出站 (Fallback)</span>
                <code class="cr-expr mono">fallback: {{ effectiveFallbackRule.outbound }}</code>
              </div>
              <div class="cr-action">
                <span class="pill-tag proxy">{{ effectiveFallbackRule.outbound }}</span>
              </div>
            </div>
          </div>
        </div>
      </section>
    </main>

    <!-- TAB 2: DNS 规则与缓存 -->
    <main v-if="tab === 'dns'" class="main-flow">
      <!-- mosdns 后端引擎 & CN IP 防污染 -->
      <MosdnsEngineCard ref="mosdnsCardRef" variant="panel" @changed="onMosdnsEngineChanged" />

      <section class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            
            <div class="ph-title-wrap">
              <span class="ph-title">DNS 调度解析规则</span>
              <span class="ph-sub">40-dns.dae · 请求路由 {{ dnsRequestRules.length }} 条 · 响应路由 {{ dnsResponseRules.length }} 条</span>
            </div>
          </div>
        </div>

        <div class="table-wrap">
          <table class="clean-table">
            <thead>
              <tr>
                <th style="width: 50px">#</th>
                <th>匹配表达式</th>
                <th style="width: 150px">走向动作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(r, i) in dnsRequestRules" :key="'req' + i">
                <td class="mono mute">#{{ r.index ?? i }}</td>
                <td class="mono">{{ r.expression || r.matcher || '—' }}</td>
                <td>
                  <span class="pill-tag" :class="outboundClass(r)">
                    {{ formatDnsAction(r) }}
                  </span>
                </td>
              </tr>
              <tr v-if="data.dnsFallback" class="fallback-tr">
                <td class="mono mute">↳</td>
                <td class="mono mute">fallback 兜底解析</td>
                <td>
                  <span class="pill-tag" :class="outboundClass(data.dnsFallback)">{{ formatDnsAction(data.dnsFallback) }}</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <!-- DNS 在线解析测试 -->
      <section class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            <div class="ph-title-wrap">
              <span class="ph-title">DNS 在线解析测试</span>
              <span class="ph-sub">通过 /api/v1/dns/query 实时探测上游解析与缓存命中</span>
            </div>
          </div>
        </div>
        <div class="dns-test-bar">
          <input
            v-model="dnsQueryDomain"
            placeholder="输入测试域名，如 google.com"
            class="clean-input dns-test-domain"
            @keydown.enter.prevent="runDnsQuery"
          />
          <select v-model="dnsQueryType" class="clean-select dns-test-select" aria-label="记录类型">
            <option value="A">A</option>
            <option value="AAAA">AAAA</option>
            <option value="HTTPS">HTTPS</option>
          </select>
          <select v-model="dnsQueryCacheMode" class="clean-select dns-test-select" aria-label="缓存模式">
            <option value="normal">正常缓存 (normal)</option>
            <option value="bypass">绕过缓存 (bypass)</option>
          </select>
          <button
            class="cta-btn dns-test-btn"
            :disabled="dnsQuerying || !dnsQueryDomain.trim()"
            @click="runDnsQuery"
          >
            {{ dnsQuerying ? '解析中…' : '解析测试' }}
          </button>
        </div>
        <div v-if="dnsQueryError" class="dns-test-err">{{ dnsQueryError }}</div>
        <div v-else-if="dnsQueryResult" class="dns-test-res">
          <div class="dns-test-meta">
            <span class="pill-tag" :class="statusClass(dnsQueryResult.status || dnsQueryResult.rcode)">
              {{ dnsQueryResult.status || dnsQueryResult.rcode || 'OK' }}
            </span>
            <span v-if="dnsQueryResult.upstream" class="mono mute">上游: {{ dnsQueryResult.upstream }}</span>
            <span v-if="dnsQueryResult.latency_ms != null || dnsQueryResult.duration_ms != null" class="mono mute">
              {{ dnsQueryResult.latency_ms ?? dnsQueryResult.duration_ms }} ms
            </span>
            <span v-if="dnsQueryResult.cached != null" class="mono mute">
              {{ dnsQueryResult.cached ? '命中缓存' : '实时查询' }}
            </span>
          </div>
          <div v-if="extractDnsAnswers(dnsQueryResult).length" class="dns-test-ans mono">
            <span v-for="(ans, idx) in extractDnsAnswers(dnsQueryResult)" :key="idx" class="dns-ans-tag">
              {{ ans }}
            </span>
          </div>
          <div v-else class="mute" style="font-size: var(--fs-sm); margin-top: 6px">无返回记录</div>
        </div>
      </section>

      <!-- 实时 DNS 缓存记录表 -->
      <section class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            
            <div class="ph-title-wrap">
              <span class="ph-title">实时 DNS 缓存记录 ({{ dnsCacheList.length }})</span>
              <span class="ph-sub">容量上限 {{ cacheUsage?.entry_capacity || '65536' }}</span>
            </div>
          </div>
          <div class="panel-actions">
            <input v-model="cacheFilter" placeholder="搜索域名…" class="search-mini" />
            <button class="ghost-btn del" :disabled="flushingDns || !dnsCacheList.length" @click="doFlushDns">
              {{ flushingDns ? '…' : '清空全部缓存' }}
            </button>
            <button class="ghost-btn" :disabled="cacheLoading" @click="loadDnsCache">
              {{ cacheLoading ? '…' : '刷新' }}
            </button>
          </div>
        </div>

        <div v-if="shownCache.length" class="table-wrap">
          <table class="clean-table">
            <thead>
              <tr>
                <th>域名</th>
                <th style="width: 70px">类型</th>
                <th style="width: 100px">解析状态</th>
                <th style="width: 90px">剩余 TTL</th>
                <th style="width: 72px">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(e, i) in shownCache" :key="e.entry_id || e.id || i">
                <td class="mono dev-cell-name">{{ e.domain || '—' }}</td>
                <td class="mono mute">{{ e.type || 'A' }}</td>
                <td>
                  <span class="pill-tag" :class="statusClass(e.status)">{{ e.status || 'NOERROR' }}</span>
                </td>
                <td class="mono mute">{{ ttl(e) }}</td>
                <td>
                  <button
                    class="ghost-btn sm del"
                    :disabled="deletingDnsKey === (e.entry_id || e.id || `${e.domain || ''}:${e.type || ''}`)"
                    @click="doDeleteDnsCacheEntry(e)"
                  >
                    {{ deletingDnsKey === (e.entry_id || e.id || `${e.domain || ''}:${e.type || ''}`) ? '…' : '删除' }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="empty-state">
          {{ cacheLoading ? '正在读取缓存…' : '暂无匹配的缓存记录' }}
        </div>
      </section>

      <!-- DNS 解析日志 -->
      <section class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            <div class="ph-title-wrap">
              <span class="ph-title">DNS 解析日志 ({{ dnsLogList.length }})</span>
              <span class="ph-sub">最近域名解析记录 · /api/v1/dns/log</span>
            </div>
          </div>
          <div class="panel-actions">
            <button v-if="showDnsLog" class="ghost-btn" :disabled="dnsLogLoading" @click="loadDnsLog">
              {{ dnsLogLoading ? '…' : '刷新日志' }}
            </button>
            <button class="ghost-btn" @click="toggleDnsLog">
              {{ showDnsLog ? '收起日志' : '展开解析日志' }}
            </button>
          </div>
        </div>

        <template v-if="showDnsLog">
          <div v-if="dnsLogError" class="dns-test-err">{{ dnsLogError }}</div>
          <div v-if="dnsLogList.length" class="table-wrap">
            <table class="clean-table">
              <thead>
                <tr>
                  <th style="width: 82px">时间</th>
                  <th>域名</th>
                  <th style="width: 64px">类型</th>
                  <th style="width: 110px">上游</th>
                  <th style="width: 96px">状态</th>
                  <th style="width: 72px">耗时</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(item, idx) in dnsLogList" :key="item.id || idx">
                  <td class="mono mute">{{ fmtDnsLogTime(item.timestamp || item.ts || item.time) }}</td>
                  <td class="mono dev-cell-name">{{ item.domain || item.qname || '—' }}</td>
                  <td class="mono mute">{{ item.type || item.qtype || '—' }}</td>
                  <td class="mono mute">{{ item.upstream || item.action || '—' }}</td>
                  <td>
                    <span class="pill-tag" :class="statusClass(item.status || item.rcode)">
                      {{ item.status || item.rcode || '—' }}
                    </span>
                  </td>
                  <td class="mono mute">
                    {{ item.latency_ms != null ? item.latency_ms + 'ms' : (item.duration_ms != null ? item.duration_ms + 'ms' : '—') }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="empty-state">
            {{ dnsLogLoading ? '正在读取解析日志…' : '暂无 DNS 解析日志记录' }}
          </div>
        </template>
        <div v-else class="empty-state" style="padding: 18px 14px">
          点击「展开解析日志」查看最近的域名解析记录与上游命中情况
        </div>
      </section>
    </main>

    <!-- TAB 3: 配置源 -->
    <main v-if="tab === 'files'" class="main-flow">
      <section v-for="s in data.config?.sources || []" :key="s.id || s.path" class="card-panel">
        <div class="panel-head">
          <div class="ph-left">
            <span class="mono bold" style="color: var(--ink)">{{ s.path }}</span>
            <span class="ph-sub mono">{{ s.bytes }} 字节 · {{ s.line_count || '—' }} 行</span>
          </div>
          <span class="pill-tag" :class="{ direct: s.writable }">{{ s.writable ? '可写' : '只读' }}</span>
        </div>
        <pre class="code-preview mono">{{ s.content }}</pre>
      </section>
    </main>

    <!-- 弹窗：添加设备专属分流 (支持细分平台精准配置) -->
    <div v-if="showAddDeviceModal" class="modal-mask" @click.self="showAddDeviceModal = false">
      <div class="modal-box lg" role="dialog" aria-modal="true">
        <div class="modal-header">
          <div class="mh-title">添加局域网设备专属分流策略</div>
          <button class="x-close" @click="showAddDeviceModal = false">×</button>
        </div>

        <div class="modal-content">
          <!-- 在线设备快捷气泡 -->
          <div class="lan-devices-picker">
            <div class="picker-header">
              <span class="picker-label">在线设备识别：</span>
              <button type="button" class="ghost-btn sm" :disabled="lanLoading" @click="loadLanDevices">
                {{ lanLoading ? '刷新中…' : '刷新' }}
              </button>
            </div>
            <div class="chips-row">
              <button
                v-for="d in lanDevices"
                :key="(d.mac || '') + '_' + (d.ip || '')"
                type="button"
                class="chip-item"
                :class="{
                  active: bindMode === 'mac'
                    ? (d.mac && selectedDeviceMac.toLowerCase() === d.mac.toLowerCase())
                    : (d.ip && selectedDeviceIp === d.ip)
                }"
                @click="onSelectDevice(d)"
              >
                <b>{{ d.ip }}</b>
                <span class="mono">{{ d.mac || '无 MAC' }}</span>
              </button>
            </div>
          </div>

          <div style="display: flex; align-items: center; justify-content: space-between; margin-bottom: 10px">
            <span style="font-size: var(--fs-sm); color: var(--mute)">设备识别方式</span>
            <div class="view-pill-group">
              <button type="button" :class="{ on: bindMode === 'mac' }" @click="bindMode = 'mac'">MAC 地址</button>
              <button type="button" :class="{ on: bindMode === 'ip' }" @click="bindMode = 'ip'">IP 地址</button>
            </div>
          </div>

          <div class="form-grid" style="margin-bottom: 12px">
            <label v-if="bindMode === 'mac'" class="form-field">
              <span>物理 MAC 地址</span>
              <input v-model="selectedDeviceMac" class="clean-input mono" placeholder="aa:bb:cc:dd:ee:ff" />
            </label>
            <label v-else class="form-field">
              <span>局域网 IP 地址</span>
              <input v-model="selectedDeviceIp" class="clean-input mono" placeholder="192.168.1.100" />
            </label>
            <label class="form-field">
              <span>设备名称备注</span>
              <input v-model="deviceName" class="clean-input" placeholder="例如 客厅 Apple TV / 电脑" />
            </label>
          </div>

          <!-- 精准指定各平台走向 -->
          <div class="routes-config-box">
            <template v-for="grp in serviceGroups" :key="grp.key">
              <div class="rc-label">
                <span>{{ grp.modalTitle }}</span>
              </div>
              <div class="form-grid rc-grid" style="margin-bottom: 12px">
                <label v-for="svc in granularServices.filter(s => s.group === grp.key)" :key="svc.key" class="rc-field">
                  <span class="rc-tag-wrap">
                    <ServiceIcon :name="svc.key" :size="18" />
                    <span class="rc-tag" :class="grp.key">{{ svc.name }}</span>
                  </span>
                  <select v-model="modalFormServices[svc.key]" class="clean-select sm" :class="grp.key" :disabled="!!busy">
                    <option value="none">跟随默认</option>
                    <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
                  </select>
                </label>
              </div>
            </template>

            <div class="rc-label" style="margin-top: 10px">
              <span>其它常规未指定流量：</span>
            </div>
            <div class="rc-field base-field">
              <select v-model="modalFormServices.base" class="clean-select">
                <option value="none">跟随全局分流规则 (推荐 - 智能分流)</option>
                <option :value="defaultProxyOutbound">出口代理池 ({{ defaultProxyOutbound }})</option>
                <option value="direct">全部直接连网 (不走任何代理)</option>
                <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                  {{ opt.label }}
                </option>
              </select>
            </div>
          </div>

          <div class="modal-footer">
            <button class="ghost-btn" @click="showAddDeviceModal = false">取消</button>
            <button class="cta-btn" :disabled="!canSubmitDevice || !!busy" @click="submitAddDevice">
              {{ busy === 'add_dev' ? '保存中…' : '保存设备专属策略' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 弹窗：新增全局场景策略 -->
    <div v-if="showAddScenarioModal" class="modal-mask" @click.self="showAddScenarioModal = false">
      <div class="modal-box sm" role="dialog" aria-modal="true">
        <div class="modal-header">
          <div class="mh-title">新增全局场景策略</div>
          <button class="x-close" @click="showAddScenarioModal = false">×</button>
        </div>
        <div class="modal-content">
          <div class="form-grid" style="margin-bottom: 12px">
            <label class="form-field">
              <span>场景名称</span>
              <input v-model="newScenarioForm.title" class="clean-input" placeholder="例如：游戏商店与下载" />
            </label>
            <label class="form-field">
              <span>启用时默认出站</span>
              <select v-model="newScenarioForm.defaultOutbound" class="clean-select">
                <option v-for="opt in scenarioOutboundOptions" :key="opt.value" :value="opt.value">
                  {{ opt.label }}
                </option>
              </select>
            </label>
          </div>

          <label class="form-field" style="margin-bottom: 12px">
            <span>场景说明（可选）</span>
            <input v-model="newScenarioForm.desc" class="clean-input" placeholder="例如：Steam · Epic · 游戏平台加速" />
          </label>

          <label class="form-field" style="margin-bottom: 8px">
            <span>匹配表达式（每行一条）</span>
            <textarea
              v-model="newScenarioForm.exprsText"
              class="code-textarea mono sr-expr-textarea"
              rows="4"
              spellcheck="false"
              placeholder="domain(geosite:steam)&#10;dip(geoip:us)"
            ></textarea>
          </label>

          <div class="chips-row" style="margin-bottom: 12px">
            <button
              v-for="p in scenarioExprPicks"
              :key="p.val"
              type="button"
              class="chip-item"
              @click="appendScenarioExprPick(p.val)"
            >
              + {{ p.label }}
            </button>
          </div>

          <label class="sr-check-row" style="margin-bottom: 14px">
            <input v-model="newScenarioForm.activateNow" type="checkbox" />
            <span>创建后立即启用此场景</span>
          </label>

          <div v-if="newScenarioError" class="sr-editor-err" style="margin-bottom: 12px">{{ newScenarioError }}</div>

          <div class="modal-footer">
            <button class="ghost-btn" :disabled="!!busy" @click="showAddScenarioModal = false">取消</button>
            <button class="cta-btn" :disabled="!newScenarioForm.title.trim() || !newScenarioForm.exprsText.trim() || !!busy" @click="submitCreateScenario">
              {{ busy === 'sc_create' ? '创建中…' : '创建场景' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 弹窗：添加自定义规则 -->
    <div v-if="showAddModal" class="modal-mask" @click.self="showAddModal = false">
      <div class="modal-box sm" role="dialog" aria-modal="true">
        <div class="modal-header">
          <div class="mh-title">添加自定义规则</div>
          <button class="x-close" @click="showAddModal = false">×</button>
        </div>
        <div class="modal-content">
          <label class="form-field" style="margin-bottom: 12px">
            <span>规则匹配条件 (表达式)</span>
            <input v-model="newExpr" class="clean-input mono" placeholder="domain(google.com) 或 dip(8.8.8.8)" />
          </label>

          <div class="chips-row" style="margin-bottom: 14px">
            <button
              v-for="p in exprPicks"
              :key="p.val"
              type="button"
              class="chip-item"
              @click="newExpr = p.val"
            >
              {{ p.label }}
            </button>
          </div>

          <div class="form-grid" style="margin-bottom: 16px">
            <label class="form-field">
              <span>出站走向</span>
              <select v-model="newOutbound" class="clean-select">
                <option v-for="opt in targetNodeOptions" :key="opt.value" :value="opt.value">
                  {{ opt.label }}
                </option>
                <option value="block">block (阻断)</option>
              </select>
            </label>
            <label class="form-field">
              <span>强制生效 (Must)</span>
              <select :value="newMust ? 'yes' : 'no'" class="clean-select" @change="newMust = $event.target.value === 'yes'">
                <option value="no">否 (标准优先级)</option>
                <option value="yes">是 (must 强制)</option>
              </select>
            </label>
          </div>

          <div class="modal-footer">
            <button class="ghost-btn" @click="showAddModal = false">取消</button>
            <button class="cta-btn" :disabled="!newExpr.trim() || !!busy" @click="submitAddRule">
              {{ busy === 'add_rule' ? '添加中…' : '添加并生效' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 弹窗：路由探测测试 -->
    <div v-if="showTest" class="modal-mask" @click.self="showTest = false">
      <div class="modal-box" role="dialog" aria-modal="true">
        <div class="modal-header">
          <div class="mh-title">路由分流判定模拟</div>
          <button class="x-close" @click="showTest = false">×</button>
        </div>
        <div class="modal-content">
          <div class="test-row">
            <input v-model="testDomain" class="clean-input mono" placeholder="输入测试域名，例如 google.com" @keyup.enter="runTest" />
            <input v-model.number="testPort" type="number" class="clean-input mono" style="width: 80px" placeholder="443" />
            <button class="cta-btn" :disabled="testing" @click="runTest">
              {{ testing ? '…' : '测试' }}
            </button>
          </div>

          <div class="chips-row" style="margin: 10px 0 14px">
            <button v-for="p in presets" :key="p" class="chip-item" @click="testDomain = p; runTest()">
              {{ p }}
            </button>
          </div>

          <div v-if="testError" class="test-verdict" style="color: var(--bad); border-color: color-mix(in srgb, var(--bad) 40%, transparent)">
            {{ testError }}
          </div>

          <div v-if="testVerdictInfo" class="test-verdict" style="flex-direction: column; align-items: flex-start; gap: 6px">
            <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
              <span>判定出站：</span>
              <span
                class="pill-tag"
                :class="testVerdictInfo.outbound === 'direct' ? 'direct' : ['block', 'reject'].includes(testVerdictInfo.outbound) ? 'block' : 'proxy'"
                style="font-size: var(--fs-base); padding: 3px 10px"
              >
                {{ testVerdictInfo.label }}
              </span>
              <span v-if="testVerdictInfo.dstIp" class="mono mute" style="font-size: var(--fs-xs)">
                (解析 IP: {{ testVerdictInfo.dstIp }})
              </span>
            </div>
            <div v-if="testVerdictInfo.ruleExpr" class="mono mute" style="font-size: var(--fs-xs)">
              命中规则：{{ testVerdictInfo.ruleExpr }}
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.rules-view {
  padding: 16px 22px 40px;
  min-width: 0;
  flex: 1;
  width: 100%;
  min-height: 100%;
  box-sizing: border-box;
  overflow-y: auto;
}

/* 顶栏与主模式胶囊切换器 */
.top-nav {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}

.nav-left {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0;
}

.title {
  font-size: var(--fs-xl);
  font-weight: 700;
  line-height: var(--lh-tight);
  color: var(--ink);
  letter-spacing: -0.01em;
  margin: 0;
}

.meta-tag {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 2px;
  line-height: var(--lh-base);
  font-family: var(--sans);
}

.mode-capsule {
  display: inline-flex;
  align-items: center;
  background: var(--input-bg);
  border: 1px solid var(--line-soft);
  border-radius: 9px;
  padding: 3px;
  gap: 2px;
}

.mode-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 12px;
  border-radius: 6px;
  border: none;
  background: transparent;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  cursor: pointer;
  transition: background 0.14s ease, color 0.14s ease;
}

.mode-item:hover:not(.active) {
  color: var(--ink);
  background: rgba(255, 255, 255, 0.05);
}

.mode-item.active {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
  box-shadow: 0 1px 6px rgba(0, 0, 0, 0.35);
}

.mode-item .dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #9be4b0;
  box-shadow: 0 0 6px rgba(155, 228, 176, 0.8);
}

.nav-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.top-toast {
  padding: 9px 14px;
  border-radius: 8px;
  background: rgba(82, 150, 101, 0.12);
  border: 1px solid rgba(82, 150, 101, 0.5);
  color: #9be4b0;
  font-size: var(--fs-sm);
  margin-bottom: 14px;
}

.sub-tabs {
  display: flex;
  gap: 6px;
  border-bottom: 1px solid var(--line-soft);
  padding-bottom: 10px;
  margin-bottom: 16px;
}

.sub-tabs button {
  background: transparent;
  border: 1px solid transparent;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  padding: 6px 14px;
  border-radius: 8px;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  transition: background 0.14s, color 0.14s, border-color 0.14s;
}

.sub-tabs button:hover:not(.on) {
  color: var(--ink-2);
  background: var(--subtle-fill);
}

.sub-tabs button.on {
  background: var(--card-bg);
  border-color: var(--line);
  color: var(--ink);
  font-weight: 600;
  box-shadow: var(--card-shadow);
}

.badge-num {
  font-size: var(--fs-2xs);
  font-family: var(--mono);
  color: var(--ink-3);
}

.main-flow {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.card-panel {
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  border-radius: 12px;
  overflow: hidden;
  box-shadow: var(--card-shadow);
}

.panel-head {
  padding: 15px 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  border-bottom: 1px solid var(--line-soft);
  gap: 12px;
  flex-wrap: wrap;
}

.ph-left {
  display: flex;
  align-items: center;
  gap: 10px;
}

.ph-icon {
  font-size: var(--fs-lg);
}

.ph-title-wrap {
  display: flex;
  flex-direction: column;
}

.ph-title {
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--ink);
}

.ph-sub {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 3px;
}

.panel-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

/* 表格与手风琴细分设置 */
.table-wrap {
  overflow-x: auto;
}

.clean-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--fs-sm);
  font-family: var(--sans);
}

.clean-table th {
  text-align: left;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  font-weight: 600;
  padding: 11px 20px;
  background: var(--table-th-bg);
  border-bottom: 1px solid var(--line-soft);
  white-space: nowrap;
}

.clean-table td {
  padding: 13px 20px;
  border-bottom: 1px solid var(--line-soft);
  vertical-align: middle;
}

.clean-table tr:hover td {
  background: color-mix(in srgb, var(--panel) 40%, transparent);
}

.row-expanded td {
  background: color-mix(in srgb, var(--panel) 30%, transparent) !important;
}

/* 设备单元格 */
.dev-cell {
  display: flex;
  align-items: center;
  gap: 10px;
}

.dev-cell-icon {
  font-size: var(--fs-lg);
  width: 28px;
  height: 28px;
  border-radius: 6px;
  background: var(--sunk);
  display: grid;
  place-items: center;
  border: 1px solid var(--line-soft);
}

.dev-cell-name {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
}

.dev-cell-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
}

.ip-chip {
  font-size: var(--fs-xs);
  padding: 1px 5px;
  border-radius: 3px;
  background: var(--sunk);
  color: var(--ink-2);
  font-family: var(--mono);
}

.mac-text {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  font-family: var(--mono);
}

/* 细分平台徽章列表 */
.svc-badges-wrap {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}

.svc-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-sm);
  line-height: 1.4;
  padding: 3px 8px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  white-space: nowrap;
}

.svc-chip.media {
  border-color: rgba(248, 113, 113, 0.3);
  background: rgba(248, 113, 113, 0.08);
}

.svc-chip.ai {
  border-color: rgba(96, 165, 250, 0.3);
  background: rgba(96, 165, 250, 0.08);
}

.svc-chip.social {
  border-color: rgba(56, 189, 248, 0.3);
  background: rgba(56, 189, 248, 0.08);
}

.svc-chip.dev {
  border-color: rgba(52, 211, 153, 0.3);
  background: rgba(52, 211, 153, 0.08);
}

.chip-name {
  color: var(--ink-2);
  font-weight: 500;
  font-size: var(--fs-sm);
}

.chip-target {
  color: var(--ink);
  font-family: var(--mono);
  font-size: var(--fs-xs);
  font-weight: 600;
}

/* 抽屉行 (Drawer Box) */
.expanded-drawer-row td {
  padding: 0 !important;
  background: color-mix(in srgb, var(--sunk) 40%, transparent) !important;
  border-bottom: 1px solid var(--line-soft);
}

.device-drawer-box {
  padding: 14px 18px 16px;
  border-left: 3px solid var(--accent);
}

.ds-title {
  font-size: var(--fs-sm);
  font-weight: 700;
  color: var(--ink-2);
  margin-bottom: 8px;
  display: flex;
  align-items: center;
  gap: 7px;
}

.ds-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 10px 18px;
}

.ds-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 6px 10px;
  background: var(--surface);
  border: 1px solid var(--line-soft);
  border-radius: var(--radius-sm);
}

.ds-item-label {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-sm);
  color: var(--ink);
}

.clean-select {
  font-size: var(--fs-sm);
  padding: 5px 9px;
  border-radius: var(--radius-sm);
  background: var(--sunk);
  border: 1px solid var(--line);
  color: var(--ink);
  outline: none;
  cursor: pointer;
  font-family: var(--sans);
}

.clean-select:focus {
  border-color: var(--accent);
}

.clean-select.ai {
  border-color: color-mix(in srgb, #60a5fa 35%, var(--line));
}

.clean-select.media {
  border-color: color-mix(in srgb, #f87171 35%, var(--line));
}

.clean-select.social {
  border-color: color-mix(in srgb, #38bdf8 35%, var(--line));
}

.clean-select.dev {
  border-color: color-mix(in srgb, #34d399 35%, var(--line));
}

.clean-select.sm {
  font-size: var(--fs-sm);
  padding: 4px 8px;
  width: auto;
  white-space: nowrap;
}

/* 全局场景列表 */
.scenario-list {
  display: flex;
  flex-direction: column;
}

.scenario-row {
  border-bottom: 1px solid var(--line-soft);
}

.scenario-row:last-child {
  border-bottom: none;
}

.sr-main {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 20px;
  gap: 16px;
}

.scenario-row:hover > .sr-main {
  background: color-mix(in srgb, var(--panel) 40%, transparent);
}

.scenario-row.open > .sr-main {
  background: color-mix(in srgb, var(--accent) 7%, transparent);
}

.sr-left {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.sr-info {
  min-width: 0;
}

.sr-icon {
  font-size: var(--fs-xl);
  width: 32px;
  height: 32px;
  border-radius: 7px;
  background: var(--sunk);
  display: grid;
  place-items: center;
  border: 1px solid var(--line-soft);
  flex-shrink: 0;
}

.sr-title-row {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
}

.sr-title {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
}

.sr-badge {
  font-size: var(--fs-2xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  line-height: 1.4;
}

.sr-badge.custom {
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
}

.sr-badge.modified {
  color: #f59e0b;
  background: rgba(245, 158, 11, 0.12);
  border: 1px solid rgba(245, 158, 11, 0.28);
}

.sr-badge.block {
  color: #f87171;
  background: rgba(248, 113, 113, 0.1);
  border: 1px solid rgba(248, 113, 113, 0.25);
}

.sr-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.sr-editor {
  padding: 14px 20px 16px;
  background: color-mix(in srgb, var(--sunk) 68%, transparent);
  border-top: 1px solid var(--line-soft);
}

.sr-editor-grid {
  display: grid;
  grid-template-columns: 1fr 220px;
  gap: 10px 14px;
}

.sr-expr-textarea {
  resize: vertical;
  min-height: 68px;
}

.sr-editor-err {
  margin-top: 8px;
  font-size: var(--fs-sm);
  color: #f87171;
}

.sr-editor-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 12px;
  flex-wrap: wrap;
}

.sr-editor-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.sr-editor-btns {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.sr-check-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-sm);
  color: var(--ink-2);
  cursor: pointer;
  user-select: none;
}

.sr-check-row input {
  accent-color: var(--accent);
}

.sr-desc {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 2px;
}

.sr-desc-icons {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 4px;
}

.sr-svc-mini {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  border-radius: 5px;
  padding: 2px 6px;
}

.sr-svc-note {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  margin-left: 2px;
}

.sr-right {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-shrink: 0;
  white-space: nowrap;
}

.sr-outbound-wrap {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.sr-label {
  font-size: var(--fs-sm);
  color: var(--ink-2);
  white-space: nowrap;
  flex-shrink: 0;
  line-height: 1;
}

.switch-pill {
  width: 38px;
  height: 21px;
  border-radius: 999px;
  background: var(--switch-track);
  border: none;
  position: relative;
  cursor: pointer;
  padding: 0;
  transition: background 0.18s ease;
}

.switch-pill.on {
  background: var(--accent);
}

.switch-dot {
  position: absolute;
  left: 3px;
  top: 3px;
  width: 15px;
  height: 15px;
  border-radius: 50%;
  background: #fff;
  transition: transform 0.18s ease;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.4);
}

.switch-pill.on .switch-dot {
  transform: translateX(17px);
}

/* 自定义规则列表 */
.compact-rules-list {
  display: flex;
  flex-direction: column;
}

.cr-row {
  border-bottom: 1px solid var(--line-soft);
  cursor: pointer;
}

.cr-row:last-child {
  border-bottom: none;
}

.cr-row:hover {
  background: color-mix(in srgb, var(--panel) 40%, transparent);
}

.cr-main {
  padding: 12px 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.cr-idx {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  width: 28px;
}

.cr-info {
  flex: 1;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.cr-title {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  white-space: nowrap;
}

.cr-kind {
  flex: 0 0 auto;
  font-size: var(--fs-2xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  white-space: nowrap;
}

.cr-kind.protect {
  color: var(--ink-2);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
}

.cr-kind.custom {
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
}

.cr-expr {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cr-must {
  font-size: var(--fs-2xs);
  padding: 1px 4px;
  border-radius: 3px;
  background: rgba(255, 171, 0, 0.15);
  color: #ffb300;
  font-family: var(--mono);
}

.cr-action {
  display: flex;
  align-items: center;
  gap: 8px;
}

.pill-tag {
  font-size: var(--fs-xs);
  padding: 2px 7px;
  border-radius: 4px;
  font-family: var(--mono);
}

.pill-tag.direct {
  background: rgba(52, 211, 153, 0.12);
  color: #34d399;
}

.pill-tag.proxy {
  background: rgba(96, 165, 250, 0.12);
  color: #60a5fa;
}

.pill-tag.block {
  background: rgba(248, 113, 113, 0.12);
  color: #f87171;
}

.cr-editor {
  padding: 8px 16px 12px;
  background: color-mix(in srgb, var(--sunk) 60%, transparent);
  border-top: 1px solid var(--line-soft);
}

.editor-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cr-input.expr {
  flex: 1;
  font-size: var(--fs-xs);
  padding: 5px 9px;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  color: var(--ink);
}

/* 按钮通用 */
.cta-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  font-size: var(--fs-sm);
  line-height: 1.4;
  font-weight: 600;
  padding: 6px 14px;
  border-radius: 8px;
  background: var(--accent);
  color: #fff;
  border: 1px solid var(--accent);
  cursor: pointer;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.cta-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 86%, #fff);
  color: #fff;
}

.cta-btn.sm {
  font-size: var(--fs-xs);
  padding: 4px 10px;
}

.ghost-btn {
  font-size: var(--fs-sm);
  line-height: 1.4;
  padding: 6px 14px;
  border-radius: 8px;
  background: var(--btn-bg);
  border: 1px solid var(--line);
  color: var(--ink-2);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.ghost-btn:hover:not(:disabled) {
  background: var(--btn-hover);
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

.ghost-btn.sm {
  font-size: var(--fs-xs);
  padding: 4px 10px;
}

.ghost-btn.primary {
  border-color: var(--accent);
  color: #a9b8f0;
  background: rgba(85, 107, 178, 0.12);
}

.ghost-btn.del {
  border-color: rgba(248, 113, 113, 0.3);
  color: #f87171;
}

.icon-btn {
  background: transparent;
  border: none;
  font-size: var(--fs-md);
  color: var(--ink-3);
  cursor: pointer;
  padding: 2px 6px;
  border-radius: 4px;
}

.icon-btn.del:hover {
  color: #f87171;
}

.search-mini {
  font-size: var(--fs-sm);
  padding: 5px 10px;
  background: var(--input-bg);
  border: 1px solid var(--line);
  border-radius: 8px;
  color: var(--ink);
  outline: none;
  width: 150px;
}

.view-pill-group {
  display: inline-flex;
  background: var(--input-bg);
  border: 1px solid var(--line-soft);
  border-radius: 8px;
  padding: 2px;
  gap: 2px;
}

.view-pill-group button {
  padding: 4px 10px;
  font-size: var(--fs-xs);
  background: transparent;
  border: none;
  color: var(--ink-3);
  border-radius: 6px;
  cursor: pointer;
  transition: background 0.12s, color 0.12s;
}

.view-pill-group button:hover:not(.on) {
  color: var(--ink);
  background: rgba(255, 255, 255, 0.05);
}

.view-pill-group button.on {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.3);
}

.empty-state {
  padding: 24px;
  text-align: center;
  color: var(--ink-3);
  font-size: var(--fs-sm);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  cursor: pointer;
}

.code-box {
  padding: 12px 16px;
}

.code-textarea {
  width: 100%;
  font-size: var(--fs-sm);
  line-height: 1.5;
  background: var(--sunk);
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  color: var(--ink);
  padding: 10px;
  box-sizing: border-box;
}

.code-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}

.code-preview {
  margin: 0;
  padding: 12px 16px;
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--ink-2);
  background: var(--sunk);
  max-height: 280px;
  overflow-y: auto;
}

/* 模态弹窗 */
.modal-mask {
  position: fixed;
  inset: 0;
  background: rgba(8, 10, 12, 0.7);
  backdrop-filter: blur(6px);
  z-index: 200;
  display: grid;
  place-items: center;
  padding: 14px;
}

.modal-box {
  width: min(540px, 92vw);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 12px;
  box-shadow: var(--shadow-elevated);
  overflow: hidden;
}

.modal-box.lg {
  width: min(680px, 95vw);
  max-height: 92vh;
  display: flex;
  flex-direction: column;
}

.modal-box.sm {
  width: min(440px, 92vw);
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-soft);
}

.mh-title {
  font-size: var(--fs-base);
  font-weight: 700;
  color: var(--ink);
}

.x-close {
  background: transparent;
  border: none;
  font-size: var(--fs-xl);
  color: var(--ink-3);
  cursor: pointer;
}

.modal-content {
  padding: 16px;
  overflow-y: auto;
}

.lan-devices-picker {
  margin-bottom: 12px;
}

.picker-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 6px;
}

.picker-label {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  display: block;
}

.chips-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.chip-item {
  font-size: var(--fs-xs);
  padding: 4px 8px;
  border-radius: 4px;
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  color: var(--ink-2);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.chip-item.active {
  border-color: var(--accent);
  color: var(--accent);
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 10px;
}

.form-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.form-field span {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.clean-input {
  font-size: var(--fs-sm);
  padding: 6px 10px;
  border-radius: var(--radius-sm);
  background: var(--sunk);
  border: 1px solid var(--line);
  color: var(--ink);
  outline: none;
}

.routes-config-box {
  margin: 12px 0;
  padding: 12px;
  border-radius: var(--radius-sm);
  background: var(--sunk);
  border: 1px solid var(--line-soft);
}

.rc-label {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  margin-bottom: 8px;
  display: flex;
  align-items: center;
  gap: 7px;
}

.form-grid.rc-grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 12px;
}

.rc-field {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  background: var(--surface);
  border: 1px solid var(--line-soft);
  border-radius: var(--radius-sm);
  min-width: 0;
  overflow: hidden;
}

.rc-field.base-field {
  padding: 0;
  background: transparent;
  border: none;
}

.rc-field.base-field > .clean-select {
  width: 100%;
  flex: 1 1 auto;
}

.rc-tag-wrap {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  flex: 1 1 auto;
  overflow: hidden;
}

.rc-tag {
  font-size: var(--fs-sm);
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.rc-field > .clean-select.sm,
.ds-item > .clean-select.sm {
  flex: 0 0 132px;
  width: 132px;
  max-width: 46%;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.rc-tag.ai { color: #60a5fa; }
.rc-tag.media { color: #f87171; }
.rc-tag.social { color: #38bdf8; }
.rc-tag.dev { color: #34d399; }

.modal-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 14px;
}

.test-row {
  display: flex;
  gap: 8px;
}

.test-verdict {
  margin-top: 10px;
  padding: 10px;
  border-radius: var(--radius-sm);
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-sm);
}

button { white-space: nowrap; flex-shrink: 0; }
.detail-toggle { min-width: 88px; }
.nav-left { flex-wrap: wrap; }
.svc-badges-wrap { max-height: 64px; overflow-y: auto; }
.ds-grid { grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); }
.ds-item, .rc-field, .ph-left { min-width: 0; }
.clean-select { max-width: 100%; }
.top-toast:not(.ok) { color: var(--bad); background: color-mix(in srgb, var(--bad) 12%, transparent); border-color: var(--bad); }

/* ---------- 白天浅色模式适配 (保持深色模式 100% 不变) ---------- */
html[data-theme="light"] .meta-tag,
html[data-theme="light"] .ph-sub,
html[data-theme="light"] .sr-desc,
html[data-theme="light"] .mac-text,
html[data-theme="light"] .cr-idx,
html[data-theme="light"] .mute {
  color: #5b6573;
}

html[data-theme="light"] .mode-capsule {
  background: var(--sunk);
  border-color: var(--line);
}

html[data-theme="light"] .mode-item:not(.active) {
  color: var(--ink-2);
}

html[data-theme="light"] .mode-item:hover:not(.active):not(:disabled) {
  color: var(--ink);
  background: var(--subtle-hover);
}

html[data-theme="light"] .mode-item.active {
  box-shadow: 0 2px 6px rgba(42, 109, 244, 0.28);
}

html[data-theme="light"] .mode-item .dot {
  background: #bbf7d0;
  box-shadow: 0 0 6px rgba(187, 247, 208, 0.85);
}

html[data-theme="light"] .top-toast {
  color: #15803d;
  background: rgba(21, 128, 61, 0.08);
  border-color: rgba(21, 128, 61, 0.38);
}

html[data-theme="light"] .top-toast:not(.ok) {
  color: #b91c1c;
  background: rgba(220, 38, 38, 0.07);
  border-color: rgba(220, 38, 38, 0.38);
}

html[data-theme="light"] .sub-tabs {
  border-bottom-color: var(--line-soft);
}

html[data-theme="light"] .sub-tabs button {
  color: var(--ink-2);
}

html[data-theme="light"] .sub-tabs button:hover:not(.on) {
  color: var(--ink);
  background: var(--subtle-fill);
}

html[data-theme="light"] .sub-tabs button.on {
  background: var(--card-bg);
  border-color: var(--line);
  color: var(--ink);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .badge-num {
  color: var(--ink-2);
}

html[data-theme="light"] .sub-tabs button.on .badge-num {
  color: var(--accent);
  font-weight: 600;
}

html[data-theme="light"] .card-panel {
  background: var(--card-bg);
  border-color: color-mix(in srgb, var(--line) 60%, var(--line-soft));
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .clean-table th {
  background: var(--table-th-bg);
  color: var(--ink-2);
}

html[data-theme="light"] .clean-table td.mono:not(.mute) {
  color: var(--ink);
}

html[data-theme="light"] .clean-table tr:hover td {
  background: var(--row-hover);
}

html[data-theme="light"] .fallback-tr td,
html[data-theme="light"] .cr-row.fallback {
  background: rgba(15, 23, 42, 0.02);
}

html[data-theme="light"] .row-expanded td {
  background: color-mix(in srgb, var(--accent) 6%, #f8fafc) !important;
}

html[data-theme="light"] .expanded-drawer-row td {
  background: var(--table-th-bg) !important;
}

html[data-theme="light"] .ds-item {
  background: var(--card-bg);
  border-color: var(--line-soft);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
}

html[data-theme="light"] .ip-chip {
  background: var(--sunk);
  color: var(--ink-2);
  border: 1px solid var(--line-soft);
}

html[data-theme="light"] .svc-chip {
  background: var(--badge-bg);
  border-color: var(--line-soft);
}

html[data-theme="light"] .svc-chip.media {
  border-color: rgba(220, 38, 38, 0.26);
  background: rgba(220, 38, 38, 0.06);
}

html[data-theme="light"] .svc-chip.ai {
  border-color: rgba(29, 88, 216, 0.26);
  background: rgba(29, 88, 216, 0.06);
}

html[data-theme="light"] .svc-chip.social {
  border-color: rgba(2, 132, 199, 0.26);
  background: rgba(2, 132, 199, 0.06);
}

html[data-theme="light"] .svc-chip.dev {
  border-color: rgba(5, 150, 105, 0.26);
  background: rgba(5, 150, 105, 0.06);
}

html[data-theme="light"] .rules-view :deep(.svc-brand-icon) {
  filter: drop-shadow(0 0.5px 1px rgba(15, 23, 42, 0.16));
}

html[data-theme="light"] .rules-view :deep(.svc-brand-icon[alt="openai"]),
html[data-theme="light"] .rules-view :deep(.svc-brand-icon[alt="tvb"]),
html[data-theme="light"] .rules-view :deep(.svc-brand-icon[alt="bahamut"]) {
  box-shadow: 0 0 0 1px rgba(15, 23, 42, 0.12);
}

html[data-theme="light"] .rules-view :deep(.svc-brand-icon[alt="viu"]) {
  background: #1e242b;
  padding: 2px;
  box-sizing: border-box;
  box-shadow: 0 0 0 1px rgba(15, 23, 42, 0.12);
  filter: none;
}

html[data-theme="light"] .scenario-row:hover > .sr-main {
  background: var(--row-hover);
}

html[data-theme="light"] .scenario-row.open > .sr-main {
  background: color-mix(in srgb, var(--accent) 5%, #f8fafc);
}

html[data-theme="light"] .sr-editor {
  background: var(--table-th-bg);
}

html[data-theme="light"] .sr-badge.modified {
  color: #b45309;
  background: rgba(180, 83, 9, 0.08);
  border-color: rgba(180, 83, 9, 0.28);
}

html[data-theme="light"] .sr-badge.block {
  color: #b91c1c;
  background: rgba(220, 38, 38, 0.07);
  border-color: rgba(220, 38, 38, 0.26);
}

html[data-theme="light"] .sr-editor-err {
  color: #dc2626;
}

html[data-theme="light"] .sr-svc-mini {
  background: var(--sunk);
  border-color: color-mix(in srgb, var(--line) 55%, var(--line-soft));
  color: var(--ink-2);
}

html[data-theme="light"] .switch-pill:not(.on) {
  background: var(--switch-track);
  box-shadow: inset 0 0 0 1px rgba(15, 23, 42, 0.12);
}

html[data-theme="light"] .switch-pill:hover:not(:disabled):not(.on) {
  background: rgba(15, 23, 42, 0.24);
}

html[data-theme="light"] .switch-dot {
  box-shadow: 0 1px 3px rgba(15, 23, 42, 0.26), 0 0 0 0.5px rgba(15, 23, 42, 0.12);
}

html[data-theme="light"] .cr-row:hover {
  background: var(--row-hover);
}

html[data-theme="light"] .cr-row.open > .cr-main {
  background: color-mix(in srgb, var(--accent) 5%, #f8fafc);
}

html[data-theme="light"] .cr-expr {
  color: var(--ink-2);
}

html[data-theme="light"] .cr-must {
  background: rgba(180, 83, 9, 0.07);
  color: #b45309;
  border: 1px solid rgba(180, 83, 9, 0.28);
}

html[data-theme="light"] .pill-tag {
  background: var(--badge-bg);
  color: var(--ink-2);
  border: 1px solid var(--line-soft);
}

html[data-theme="light"] .pill-tag.direct,
html[data-theme="light"] .pill-tag.ok {
  background: rgba(21, 128, 61, 0.07);
  color: #15803d;
  border-color: rgba(21, 128, 61, 0.26);
}

html[data-theme="light"] .pill-tag.proxy {
  background: rgba(29, 88, 216, 0.09);
  color: #1d58d8;
  border-color: rgba(29, 88, 216, 0.26);
}

html[data-theme="light"] .pill-tag.block {
  background: rgba(220, 38, 38, 0.07);
  color: #b91c1c;
  border-color: rgba(220, 38, 38, 0.26);
}

html[data-theme="light"] .pill-tag.warn {
  background: rgba(180, 83, 9, 0.07);
  color: #b45309;
  border-color: rgba(180, 83, 9, 0.28);
}

html[data-theme="light"] .cr-editor {
  background: var(--table-th-bg);
}

html[data-theme="light"] .cr-input.expr {
  background: var(--input-bg);
  border-color: var(--line);
}

html[data-theme="light"] .cta-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 88%, #0f172a);
  border-color: color-mix(in srgb, var(--accent) 88%, #0f172a);
  color: #fff;
}

html[data-theme="light"] .ghost-btn {
  background: var(--btn-bg);
  border-color: var(--line);
  color: var(--ink-2);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
}

html[data-theme="light"] .ghost-btn.primary {
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line));
  color: #1d58d8;
  background: var(--accent-wash);
  box-shadow: none;
}

html[data-theme="light"] .ghost-btn.primary:hover:not(:disabled) {
  border-color: var(--accent);
  color: #1e40af;
  background: rgba(42, 109, 244, 0.16);
}

html[data-theme="light"] .ghost-btn.del {
  border-color: rgba(220, 38, 38, 0.35);
  color: #dc2626;
  background: rgba(220, 38, 38, 0.04);
  box-shadow: none;
}

html[data-theme="light"] .ghost-btn.del:hover:not(:disabled) {
  border-color: #dc2626;
  color: #b91c1c;
  background: rgba(220, 38, 38, 0.1);
}

html[data-theme="light"] .icon-btn,
html[data-theme="light"] .x-close {
  color: var(--ink-2);
}

html[data-theme="light"] .icon-btn:hover:not(:disabled),
html[data-theme="light"] .x-close:hover:not(:disabled) {
  background: var(--subtle-fill);
  color: var(--ink);
}

html[data-theme="light"] .icon-btn.del:hover:not(:disabled) {
  color: #dc2626;
  background: rgba(220, 38, 38, 0.08);
}

html[data-theme="light"] .search-mini {
  background: var(--table-th-bg);
  border-color: var(--line);
}

html[data-theme="light"] .clean-select {
  background: var(--input-bg);
  border-color: var(--line);
}

html[data-theme="light"] .clean-select.ai {
  border-color: color-mix(in srgb, #1d58d8 32%, var(--line));
}

html[data-theme="light"] .clean-select.media {
  border-color: color-mix(in srgb, #dc2626 30%, var(--line));
}

html[data-theme="light"] .clean-select.social {
  border-color: color-mix(in srgb, #0284c7 32%, var(--line));
}

html[data-theme="light"] .clean-select.dev {
  border-color: color-mix(in srgb, #059669 32%, var(--line));
}

html[data-theme="light"] .clean-input {
  background: var(--input-bg);
  border-color: var(--line);
}

html[data-theme="light"] .search-mini::placeholder,
html[data-theme="light"] .clean-input::placeholder,
html[data-theme="light"] .cr-input::placeholder {
  color: var(--ink-3);
  opacity: 1;
}

html[data-theme="light"] .search-mini:focus,
html[data-theme="light"] .clean-input:focus,
html[data-theme="light"] .cr-input.expr:focus,
html[data-theme="light"] .clean-select:focus {
  background: var(--input-bg);
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-wash);
}

html[data-theme="light"] .view-pill-group {
  background: var(--sunk);
  border-color: var(--line);
}

html[data-theme="light"] .view-pill-group button:not(.on) {
  color: var(--ink-2);
}

html[data-theme="light"] .view-pill-group button:hover:not(.on) {
  color: var(--ink);
  background: var(--subtle-hover);
}

html[data-theme="light"] .view-pill-group button.on {
  box-shadow: 0 1px 4px rgba(42, 109, 244, 0.26);
}

html[data-theme="light"] .empty-state {
  color: var(--ink-2);
}

html[data-theme="light"] .empty-state:hover {
  background: var(--row-hover);
  color: var(--ink);
}

html[data-theme="light"] .code-textarea {
  background: #f8fafc;
  border-color: var(--line);
}

html[data-theme="light"] .code-textarea:focus {
  background: var(--input-bg);
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-wash);
}

html[data-theme="light"] .code-preview {
  background: #f8fafc;
  color: var(--ink);
}

html[data-theme="light"] .modal-mask {
  background: var(--modal-mask);
}

html[data-theme="light"] .modal-box {
  background: var(--panel-solid);
  border-color: var(--line-soft);
  box-shadow: var(--shadow-elevated);
}

html[data-theme="light"] .picker-label,
html[data-theme="light"] .form-field span {
  color: var(--ink-2);
}

html[data-theme="light"] .chip-item {
  background: var(--sunk);
  border-color: var(--line);
  color: var(--ink-2);
}

html[data-theme="light"] .chip-item b {
  color: var(--ink);
}

html[data-theme="light"] .chip-item:hover:not(:disabled) {
  background: var(--subtle-hover);
  border-color: var(--line);
  color: var(--ink);
}

html[data-theme="light"] .chip-item.active {
  background: var(--accent-wash);
  border-color: var(--accent);
  color: #1d58d8;
}

html[data-theme="light"] .chip-item.active b {
  color: #1d58d8;
}

html[data-theme="light"] .routes-config-box {
  background: var(--table-th-bg);
  border-color: var(--line-soft);
}

html[data-theme="light"] .rc-field:not(.base-field) {
  background: var(--card-bg);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
}

html[data-theme="light"] .rc-tag.ai {
  color: #1d58d8;
}

html[data-theme="light"] .rc-tag.media {
  color: #dc2626;
}

html[data-theme="light"] .rc-tag.social {
  color: #0284c7;
}

html[data-theme="light"] .rc-tag.dev {
  color: #059669;
}

html[data-theme="light"] .test-verdict {
  background: #f8fafc;
  border-color: var(--line-soft);
  color: var(--ink);
}

@media (max-width: 768px) {
  .rules-view {
    padding: 14px 14px calc(76px + env(safe-area-inset-bottom));
    overflow-x: clip;
  }

  .top-nav {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    margin-bottom: 14px;
  }

  .nav-left {
    width: 100%;
  }

  .mode-capsule {
    width: 100%;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .mode-item {
    justify-content: center;
    min-height: 36px;
    padding: 6px 6px;
    font-size: var(--fs-sm);
  }

  .nav-actions {
    width: 100%;
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 8px;
  }

  .nav-actions .ghost-btn {
    min-height: 40px;
    width: 100%;
  }

  .sub-tabs {
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
    scrollbar-width: none;
    flex-wrap: nowrap;
    margin-bottom: 14px;
  }

  .sub-tabs::-webkit-scrollbar {
    display: none;
  }

  .sub-tabs button {
    flex: 0 0 auto;
    min-height: 38px;
    padding: 7px 13px;
    white-space: nowrap;
  }

  .panel-head {
    padding: 13px 14px;
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
  }

  .panel-head > .cta-btn {
    width: 100%;
    min-height: 40px;
  }

  .panel-actions {
    width: 100%;
    flex-wrap: wrap;
    gap: 8px;
  }

  .search-mini {
    width: 100%;
    flex: 1 0 100%;
    font-size: var(--fs-lg);
    min-height: 40px;
  }

  .view-pill-group {
    flex: 0 0 auto;
  }

  .view-pill-group button {
    min-height: 36px;
    padding: 5px 12px;
  }

  .panel-actions .ghost-btn {
    flex: 1 1 auto;
    min-height: 38px;
  }

  .table-wrap {
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
  }

  .clean-table th,
  .clean-table td {
    padding: 10px 12px;
  }

  .device-drawer-box {
    padding: 12px;
  }

  .ds-grid,
  .form-grid,
  .form-grid.rc-grid {
    grid-template-columns: 1fr;
    gap: 8px;
  }

  .ds-item,
  .rc-field {
    flex-wrap: wrap;
    gap: 8px;
    padding: 8px 10px;
  }

  .ds-item > .clean-select.sm,
  .rc-field > .clean-select.sm {
    flex: 1 1 140px;
    width: auto;
    max-width: 100%;
    min-height: 38px;
    font-size: var(--fs-lg);
  }

  .sr-main {
    padding: 12px 14px;
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
  }

  .sr-right {
    width: 100%;
    max-width: 100%;
    flex-wrap: wrap;
    justify-content: space-between;
    gap: 8px 10px;
    white-space: normal;
  }

  .sr-outbound-wrap {
    flex: 1 1 100%;
    min-width: 0;
  }

  .sr-outbound-wrap .clean-select.sm {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 38px;
    font-size: var(--fs-lg);
  }

  .sr-actions {
    flex-wrap: wrap;
  }

  .sr-editor {
    padding: 12px 14px 14px;
  }

  .sr-editor-grid {
    grid-template-columns: 1fr;
    gap: 8px;
  }

  .sr-editor-foot {
    flex-direction: column;
    align-items: stretch;
  }

  .sr-editor-btns {
    justify-content: flex-end;
  }

  .switch-pill {
    flex: 0 0 auto;
  }

  .cr-main {
    padding: 11px 14px;
    flex-wrap: wrap;
    gap: 8px;
  }

  .cr-idx {
    width: auto;
  }

  .cr-info {
    flex: 1 1 calc(100% - 48px);
    flex-wrap: wrap;
    gap: 4px 8px;
  }

  .cr-expr {
    flex: 1 0 100%;
    white-space: normal;
    word-break: break-all;
  }

  .cr-action {
    width: 100%;
    justify-content: space-between;
    padding-top: 4px;
  }

  .cr-editor {
    padding: 10px 14px 12px;
  }

  .editor-row {
    flex-direction: column;
    align-items: stretch;
    gap: 8px;
  }

  .cr-input.expr,
  .cr-editor .clean-select,
  .clean-input,
  .clean-select {
    font-size: 16px;
    min-height: 40px;
  }

  .editor-row .ghost-btn,
  .editor-row .cta-btn {
    width: 100%;
    min-height: 38px;
  }

  .code-box {
    padding: 12px;
  }

  .code-textarea {
    font-size: 16px;
  }

  .code-preview {
    padding: 12px;
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
  }

  .modal-mask {
    display: flex;
    align-items: flex-end;
    justify-content: center;
    padding: calc(16px + env(safe-area-inset-top)) 10px calc(12px + env(safe-area-inset-bottom));
  }

  .modal-box,
  .modal-box.lg,
  .modal-box.sm {
    width: 100%;
    max-width: 100%;
    max-height: calc(100dvh - 32px - env(safe-area-inset-top) - env(safe-area-inset-bottom));
    display: flex;
    flex-direction: column;
    border-radius: 16px;
  }

  .modal-header {
    flex: 0 0 auto;
    padding: 13px 16px;
  }

  .x-close {
    min-width: 36px;
    min-height: 36px;
    display: grid;
    place-items: center;
  }

  .modal-content {
    flex: 1 1 auto;
    padding: 14px 14px calc(16px + env(safe-area-inset-bottom));
    overflow-y: auto;
    -webkit-overflow-scrolling: touch;
  }

  .test-row {
    flex-wrap: wrap;
  }

  .test-row > .clean-input:first-child {
    flex: 1 0 100%;
  }

  .test-row > .clean-input:nth-child(2) {
    flex: 1 1 90px;
    width: auto !important;
  }

  .test-row > .cta-btn {
    flex: 1 1 110px;
    min-height: 40px;
  }

  .modal-footer {
    flex-wrap: wrap;
  }

  .modal-footer button {
    flex: 1;
    min-height: 42px;
  }
}

/* DNS 在线解析测试与日志 */
.dns-test-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 18px 14px;
  flex-wrap: wrap;
}
.dns-test-domain {
  flex: 1 1 220px;
  min-width: 160px;
}
.dns-test-select {
  width: auto;
  flex: 0 0 auto;
}
.dns-test-btn {
  flex: 0 0 auto;
  white-space: nowrap;
}
.dns-test-err {
  margin: 0 18px 14px;
  padding: 8px 12px;
  border-radius: 8px;
  font-size: var(--fs-sm);
  color: var(--bad);
  background: color-mix(in srgb, var(--bad) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--bad) 35%, transparent);
}
.dns-test-res {
  margin: 0 18px 14px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
}
.dns-test-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
}
.dns-test-ans {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.dns-ans-tag {
  padding: 2px 8px;
  border-radius: 5px;
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  color: var(--ink);
  font-size: var(--fs-xs);
}

@media (max-width: 768px) {
  .dns-test-bar {
    flex-direction: column;
    align-items: stretch;
    padding: 10px 12px 12px;
  }
  .dns-test-domain,
  .dns-test-select,
  .dns-test-btn {
    width: 100%;
    min-height: 40px;
  }
  .dns-test-err,
  .dns-test-res {
    margin: 0 12px 12px;
  }
}
.online-clients-box {
  margin-top: 0;
  border-top: 1px solid var(--line-soft);
  padding: 14px 20px 18px;
}

.oc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}

.oc-title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--ink-2);
}

.oc-grid {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.oc-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  background: var(--subtle-fill);
  flex-wrap: wrap;
}

.oc-info {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.oc-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--ok);
  flex-shrink: 0;
}

.oc-ip {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
}

.oc-mac,
.oc-conns {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.oc-actions {
  display: flex;
  align-items: center;
  gap: 6px;
}

</style>
