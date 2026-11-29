<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  useDataStore,
  groupTagForNode,
  extractGroupPolicy,
  getGroupPolicyOptions,
  inspectGroupSelection,
} from '../store'
import * as api from '../api/honk'
import * as sysApi from '../api/sys'
import GeoMap from '../components/GeoMap.vue'
import NodeFlag from '../components/NodeFlag.vue'
import {
  nodePresentation,
  presentationSource,
  backgroundHealth,
  probeResults,
  PROBE_PROTOCOLS,
  probeProtocolLabel,
  buildProbeOptions,
  parseNodeLink,
  parseMistgateNodeMeta,
  formatNodeDisplayName,
  extractNodesFromConfig,
} from '../nodePresentation'
import {
  readMistgateConfig,
  saveMistgateConfig,
  saveManagementDraft,
  ensureGatewayHwid,
  normalizeMistgateSubscriptionUrl,
  parseSubscriptionUserinfo,
  isMistgatePlaceholderNode,
  providerTrafficToUserinfo,
  extractSubscriptionFromConfig,
  mistgateFormatToUa,
} from '../management-draft'

const data = useDataStore()
const route = useRoute()
const router = useRouter()

const showAdd = ref(false)
const newName = ref('')
const newLink = ref('')
const busy = ref('')
const switchingId = ref('')
const msg = ref('')
const msgKind = ref('ok')
let msgTimer = null

const activeId = computed(() => data.activeNodeId)
const showEmptyNodesGuide = computed(() => data.nodesLoaded && data.realNodes.length === 0)

const subDrawerOpen = ref(false)
const sysHealth = ref(null)
const sysAvailable = computed(() => Boolean(sysHealth.value && sysHealth.value.status === 'ok'))

const mistgate = ref(readMistgateConfig(typeof localStorage !== 'undefined' ? localStorage : null))
const mistgateConfigTouched = ref(false)
const mistgateConfigOpen = ref(!Boolean(String(mistgate.value.subscriptionUrl || '').trim()))
const syncingSub = ref(false)
const probingSub = ref(false)
const subProbeResult = ref(null)
const refreshingProvId = ref('')
const deletingProvId = ref('')
const draftMsg = ref('')
const draftKind = ref('ok')
const hwidCopied = ref(false)
let draftMsgTimer = null
let hwidCopyTimer = null

const providersList = computed(() => data.providers || [])
const activeSubProvider = computed(() => {
  const list = providersList.value
  return list.find((p) => p.kind === 'subscription' || p.name === 'mistgate') || null
})
const hasMistgateSub = computed(() => {
  return Boolean(
    activeSubProvider.value ||
    extractSubscriptionFromConfig(data.config)?.url ||
    mistgate.value?.subscriptionUrl
  )
})
const mistgateConfigured = computed(() => Boolean(String(mistgate.value.subscriptionUrl || '').trim()))
const mistgateConfigSummary = computed(() => {
  const fmt = mistgate.value.format === 'v2ray' ? '链接列表 (base64)' : 'Mihomo YAML'
  const vmess = mistgate.value.preserveLocalVmess ? '保留本地 VMess' : '覆盖本地节点'
  const guard = mistgate.value.blockPlaceholderNodes ? '拦截占位节点' : '未拦截占位'
  return `${fmt} · ${vmess} · ${guard}`
})
const localVmessCount = computed(() => {
  return (data.nodes || []).filter((n) => (n?.protocol || '').toLowerCase() === 'vmess').length
})
const subscriptionNodes = computed(() => {
  const list = data.nodes || []
  return list.filter(
    (n) =>
      n &&
      n.name !== 'direct' &&
      n.name !== 'block' &&
      (n.subscription_tag || (n.provider_id && n.provider_id !== 'inline')) &&
      !isMistgatePlaceholderNode(n.name)
  )
})
const placeholderAlert = computed(() => {
  const list = data.nodes || []
  const hit = list.find((n) => isMistgatePlaceholderNode(n.name || n.tag || ''))
  return hit ? hit.name || hit.tag : ''
})
const mistgateSubNodeCount = computed(() => subscriptionNodes.value.length)
const mistgateQuota = computed(() => {
  const liveUserinfo = providerTrafficToUserinfo(activeSubProvider.value)
  return parseSubscriptionUserinfo(liveUserinfo || mistgate.value?.userinfo)
})
const parsedUserinfo = mistgateQuota

const noticePaused = ref(false)

function formatByteSize(bytes) {
  const n = Number(bytes)
  if (!Number.isFinite(n) || n < 0) return '—'
  if (n === 0) return '0 B'
  if (n >= 1073741824) return `${(n / 1073741824).toFixed(2)} GB`
  if (n >= 1048576) return `${(n / 1048576).toFixed(n % 1048576 === 0 ? 0 : 1)} MB`
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${Math.round(n)} B`
}

function fmtQuotaBytes(bytes) {
  const n = Number(bytes) || 0
  if (n <= 0) return '0 B'
  const gb = n / 1073741824
  if (gb >= 1) return `${gb.toFixed(1)} GB`
  const mb = n / 1048576
  if (mb >= 0.1) return `${mb.toFixed(1)} MB`
  const kb = n / 1024
  if (kb >= 0.1) return `${kb.toFixed(1)} KB`
  return `${Math.round(n)} B`
}

// 计算每个节点的环形流量占比（订阅节点优先显示订阅套餐环形比，本地节点显示出站流量环形占比）
function nodeTrafficInfo(node) {
  const outbounds = data.outbounds || []
  const gTag = groupTagForNode(node.name)
  const isAct = node.id === activeId.value
  const matched = outbounds.find((o) => o.name === gTag || o.name === node.name)
  const proxyOut = isAct ? outbounds.find((o) => o.name === 'Proxy') : null
  const nodeBytes =
    (Number(matched?.download_bytes) || 0) +
    (Number(matched?.upload_bytes) || 0) +
    (Number(proxyOut?.download_bytes) || 0) +
    (Number(proxyOut?.upload_bytes) || 0)

  const totalOutBytes = outbounds.reduce(
    (acc, o) =>
      o.name === 'direct'
        ? acc
        : acc + (Number(o.download_bytes) || 0) + (Number(o.upload_bytes) || 0),
    0
  )

  if (isMistgateProvider(node) && mistgateQuota.value) {
    const pct = Math.max(0, Math.min(100, Number(mistgateQuota.value.percent) || 0))
    return {
      pct,
      usedText: fmtQuotaBytes(mistgateQuota.value.used),
      totalText: fmtQuotaBytes(mistgateQuota.value.total),
      label: `${fmtQuotaBytes(mistgateQuota.value.used)} / ${fmtQuotaBytes(mistgateQuota.value.total)}`,
      subLabel: mistgateQuota.value.expireText ? `有效期至 ${mistgateQuota.value.expireText}` : '订阅流量',
      color: pct >= 85 ? '#df6e44' : pct >= 65 ? '#d99a38' : '#748fe8',
      isSub: true,
    }
  }

  const pct = totalOutBytes > 0 ? Math.max(0, Math.min(100, Math.round((nodeBytes / totalOutBytes) * 100))) : (isAct ? 100 : 0)
  return {
    pct,
    usedText: fmtQuotaBytes(nodeBytes),
    totalText: fmtQuotaBytes(totalOutBytes),
    label: fmtQuotaBytes(nodeBytes),
    subLabel: `出站占比 ${pct}%`,
    color: isAct ? '#d99a38' : '#5c74c7',
    isSub: false,
  }
}

const topQuotaSummary = computed(() => {
  if (hasMistgateSub.value && mistgateQuota.value) {
    const pct = Math.max(0, Math.min(100, Number(mistgateQuota.value.percent) || 0))
    return {
      pct,
      title: `${fmtQuotaBytes(mistgateQuota.value.used)} / ${fmtQuotaBytes(mistgateQuota.value.total)}`,
      sub: mistgateQuota.value.expireText ? `有效期至 ${mistgateQuota.value.expireText}` : `Mistgate · ${mistgateSubNodeCount.value} 节点`,
      color: pct >= 85 ? '#df6e44' : pct >= 65 ? '#d99a38' : '#748fe8',
    }
  }
  const outbounds = data.outbounds || []
  const proxyOut = outbounds.find((o) => o.name === 'Proxy')
  const proxyBytes = (Number(proxyOut?.download_bytes) || 0) + (Number(proxyOut?.upload_bytes) || 0)
  const totalBytes = outbounds.reduce((acc, o) => acc + (Number(o.download_bytes) || 0) + (Number(o.upload_bytes) || 0), 0)
  const pct = totalBytes > 0 ? Math.max(0, Math.min(100, Math.round((proxyBytes / totalBytes) * 100))) : 0
  return {
    pct,
    title: `代理 ${fmtQuotaBytes(proxyBytes)} / ${fmtQuotaBytes(totalBytes)}`,
    sub: `主出口流量占比 ${pct}%`,
    color: '#d99a38',
  }
})

const editingNode = ref(null)
const editName = ref('')
const editLink = ref('')

// 从配置源内容中自动解析所有节点的链接信息（提取真实端口、协议、所在源文件及原始链接）
const extractedNodes = computed(() => extractNodesFromConfig(data.config))

function nodeConfigOf(node) {
  if (!node?.name) return null
  return extractedNodes.value[node.name] || null
}

function isMistgateProvider(node) {
  return Boolean(node?.subscription_tag || (node?.provider_id && node.provider_id !== 'inline'))
}

function sourceBadgeOf(node) {
  if (isMistgateProvider(node)) return 'Mistgate 订阅'
  return '本地配置'
}

function sourceNoteOf(node) {
  const cfg = nodeConfigOf(node)
  const meta = metaOf(node)
  const asnPart = [meta?.as, meta?.owner].filter(Boolean).join(' ')
  if (isMistgateProvider(node)) {
    const subName = node.subscription_tag || activeSubProvider.value?.name || 'mistgate'
    const proto = (node.protocol || 'vless').toUpperCase()
    const sec = securityTagOf(node)
    const tr = transportLabelOf(node)
    const parts = [`订阅源: ${subName}`, [proto, sec, tr !== '—' ? tr : ''].filter(Boolean).join(' / ')]
    if (cfg?.sni) parts.push(`SNI: ${cfg.sni}`)
    if (asnPart) parts.push(asnPart)
    return parts.filter(Boolean).join(' · ')
  }
  if (cfg) {
    const parts = []
    if (cfg.reality) {
      parts.push(`REALITY (${cfg.fp || 'chrome'})`)
      if (cfg.host) parts.push(`${cfg.host}:${cfg.port || 443}`)
      else if (cfg.sni) parts.push(`SNI: ${cfg.sni}`)
    } else {
      if (cfg.sni) parts.push(`SNI: ${cfg.sni}`)
      else if (cfg.host) parts.push(`${cfg.host}:${cfg.port || 443}`)
    }
    if (cfg.path && cfg.path !== '/') parts.push(cfg.path)
    if (asnPart) parts.push(asnPart)
    if (parts.length) return parts.join(' · ')
  }
  const base = node?.provider_id === 'inline' ? '本地内联节点' : (node?.provider_id || '本地内联节点')
  return asnPart ? `${base} · ${asnPart}` : base
}

function endpointOf(node) {
  const cfg = nodeConfigOf(node)
  const host = cfg?.host || cfg?.sni || node?.server || node?.address || ''
  const port = portOf(node)
  if (host && port && port !== '—') return `${host}:${port}`
  if (host) return host
  return port !== '—' ? `:${port}` : '直连端点'
}

function channelSummaryOf(node) {
  const tr = transportLabelOf(node)
  const sec = securityTagOf(node)
  if (tr !== '—' && sec) return `${tr} · ${sec}`
  if (tr !== '—') return tr
  if (sec) return sec
  return protoLabelOf(node)
}

function protoLabelOf(node) {
  const p = (nodeConfigOf(node)?.proto || node?.protocol || '').toLowerCase()
  if (p === 'hysteria2' || p === 'hy2') return 'HY2'
  return p.toUpperCase() || '—'
}

function securityTagOf(node) {
  const cfg = nodeConfigOf(node)
  if (cfg?.reality || /reality/i.test(node?.name || '')) return 'REALITY'
  const proto = (node?.protocol || '').toLowerCase()
  if (cfg?.tls || /tls/i.test(node?.name || '') || proto === 'hysteria2' || proto === 'hy2' || proto === 'trojan') return 'TLS'
  return ''
}

function transportLabelOf(node) {
  const cfg = nodeConfigOf(node)
  const t = (cfg?.type || node?.stream_transport || '').toLowerCase()
  if (!t) return '—'
  if (t === 'xhttp' || t === 'ws' || t === 'grpc' || t === 'tcp' || t === 'quic') return t.toUpperCase()
  return t
}

function startEdit(node) {
  editingNode.value = node
  editName.value = node.name
  editLink.value = nodeConfigOf(node)?.rawLink || ''
}

function cancelEdit() {
  editingNode.value = null
  editName.value = ''
  editLink.value = ''
}

function escapeRegExp(str) {
  return String(str).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

async function saveEdit() {
  if (busy.value || !editingNode.value) return
  const oldNode = editingNode.value
  const newN = editName.value.trim()
  const newL = editLink.value.trim()
  if (!newN || !newL) {
    msg.value = '节点名称与链接不能为空'
    msgKind.value = 'bad'
    return
  }
  if (!parseNodeLink(newL)) {
    msg.value = '节点链接格式无效，请检查协议头与参数后重试'
    msgKind.value = 'bad'
    return
  }
  busy.value = 'edit'
  msg.value = ''
  try {
    let updatedInSource = false
    const sources = data.config?.sources || []
    const preferredSourceId = nodeConfigOf(oldNode)?.sourceId
    const orderedSources = preferredSourceId
      ? [
          ...sources.filter((s) => s.id === preferredSourceId || s.path === preferredSourceId),
          ...sources.filter((s) => s.id !== preferredSourceId && s.path !== preferredSourceId),
        ]
      : sources

    const escapedOld = escapeRegExp(oldNode.name)
    const reg = new RegExp(
      `^([ \\t]*)(?:['"]${escapedOld}['"]|${escapedOld})[ \\t]*:[ \\t]*['"](?:vmess|vless|hysteria2|hy2|trojan|ss|tuic|socks5):\\/\\/[^'"]+['"]`,
      'm'
    )
    const formattedName = /^[a-zA-Z0-9_-]+$/.test(newN) ? newN : `'${newN}'`

    for (const s of orderedSources) {
      if (!s?.content) continue
      if (reg.test(s.content)) {
        const newContent = s.content.replace(reg, `$1${formattedName}: '${newL}'`)
        const vRes = await api.validateConfig(
          [{ path: s.path || 'config.d/10-nodes.dae', content: newContent }],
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
              .join('；') || '节点配置语法有误'
          throw new Error(`配置语法校验未通过：${detail}`)
        }
        const res = await api.writeConfigSource(s.id, newContent, '*')
        const opId = res?.operation_id || res?.id
        if (opId) await api.waitOperation(opId)
        if (oldNode.name !== newN) {
          await data.syncGroupsConfig(newN)
        }
        updatedInSource = true
        break
      }
    }
    if (!updatedInSource) {
      await api.deleteNode(oldNode.id)
      await data.createNode(newN, newL)
    }
    await data.refreshNodes()
    await data.refreshGroups()
    await data.refreshConfig()
    msg.value = `节点 ${newN} 已通过校验并保存更新`
    msgKind.value = 'ok'
    setTimeout(() => { msg.value = '' }, 3200)
    editingNode.value = null
  } catch (e) {
    msg.value = e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
  }
}

const query = ref('')
const onlyHealthy = ref(false)
const sort = ref('default')
const visibleNodes = computed(() => {
  const nodes = data.realNodes.filter(n => `${n.name} ${n.protocol || ''} ${nodeConfigOf(n)?.type || ''} ${metaOf(n)?.region || ''} ${metaOf(n)?.as || ''} ${metaOf(n)?.owner || ''}`.toLowerCase().includes(query.value.toLowerCase()) && (!onlyHealthy.value || healthOf(n).cls === 'ok'))
  if (sort.value === 'name') nodes.sort((a,b) => a.name.localeCompare(b.name))
  if (sort.value === 'latency') nodes.sort((a,b) => (healthOf(a).ms ?? Infinity) - (healthOf(b).ms ?? Infinity))
  return nodes
})
function metaOf(n) { return nodePresentation(n, data.nodeGeo) }
function badgesOf(n) { return parseMistgateNodeMeta(n?.name || '').badges || [] }
function portOf(n) { return n.port ?? nodeConfigOf(n)?.port ?? metaOf(n)?.port ?? '—' }
function healthOf(n) { return data.manualProbes[n.id] || backgroundHealth(n) }

function fmtMs(v) {
  if (v == null) return '—'
  return String(Math.round(v))
}

/* 多久之前测的：让数字"新不新"一目了然 */
function agoText(iso) {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  const diff = Date.now() - t
  // 网关与本机时钟可能差几秒，负数按“刚刚”处理，不要整段隐藏
  if (diff < 10_000) return '刚刚'
  const s = Math.round(diff / 1000)
  if (s < 60) return `${s}秒前`
  const m = Math.round(s / 60)
  if (m < 60) return `${m}分前`
  const h = Math.round(m / 60)
  if (h < 24) return `${h}小时前`
  return `${Math.round(h / 24)}天前`
}

async function switchTo(node) {
  if (!node || node.id === activeId.value || switchingId.value === node.id) return
  switchingId.value = node.id
  if (msgTimer) clearTimeout(msgTimer)
  msg.value = `已切换主出口至 ${node.name}`
  msgKind.value = 'ok'
  try {
    await data.switchNode(node.id)
  } catch (e) {
    msg.value = e.message || '切换失败'
    msgKind.value = 'bad'
  } finally {
    switchingId.value = ''
    msgTimer = setTimeout(() => {
      if (msgKind.value === 'ok') msg.value = ''
    }, 1800)
  }
}

async function remove(node) {
  if (busy.value) return
  if (!confirm(`删除节点 ${node.name}？`)) return
  busy.value = node.id
  try {
    await data.removeNode(node)
    msg.value = `已删除 ${node.name}`
    msgKind.value = 'ok'
  } catch (e) {
    msg.value = e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
  }
}

async function addNode() {
  if (busy.value) return
  if (!newName.value.trim() || !newLink.value.trim()) return
  busy.value = 'add'
  try {
    await data.createNode(newName.value.trim(), newLink.value.trim())
    msg.value = `已添加 ${newName.value}`
    msgKind.value = 'ok'
    showAdd.value = false
    newName.value = ''
    newLink.value = ''
  } catch (e) {
    msg.value = e.message
    msgKind.value = 'bad'
  } finally {
    busy.value = ''
  }
}

const probeKind = ref('tcp_connect')
const probeProtoLabel = computed(() => probeProtocolLabel(probeKind.value))

const selectedGroupId = ref('')
const policyDraft = ref('')
const policyBusy = ref(false)
const clearLockBusy = ref(false)

const manageableGroups = computed(() => {
  const singleNodeTags = new Set()
  for (const n of data.nodes || []) {
    if (!n?.name) continue
    singleNodeTags.add(groupTagForNode(n.name))
    singleNodeTags.add('G_' + String(n.name).replace(/[^a-zA-Z0-9]/g, '_'))
  }
  const list = (data.groups || []).filter((g) => {
    if (!g || !g.id) return false
    const name = String(g.name || g.id).trim()
    if (!name) return false
    // 过滤系统为单节点分流自动生成的内部包装组（G_*），仅保留真正的策略组
    if (name !== 'Proxy' && name.startsWith('G_')) {
      if (singleNodeTags.has(name)) return false
      const memberCount = Array.isArray(g.nodes)
        ? g.nodes.length
        : Array.isArray(g.members)
          ? g.members.length
          : null
      if (memberCount === null || memberCount <= 1) return false
    }
    return true
  })
  return [...list].sort((a, b) => {
    if (a.name === 'Proxy') return -1
    if (b.name === 'Proxy') return 1
    return String(a.name || a.id).localeCompare(String(b.name || b.id))
  })
})

const currentGroup = computed(() => {
  const list = manageableGroups.value
  if (!list.length) return data.activeGroup || null
  if (selectedGroupId.value) {
    const found = list.find((g) => g.id === selectedGroupId.value)
    if (found) return found
  }
  return list.find((g) => g.name === 'Proxy') || data.activeGroup || list[0]
})

const DEFAULT_GROUP_POLICY = 'min_moving_avg'

const currentGroupPolicy = computed(() => extractGroupPolicy(currentGroup.value))

const policyOptions = computed(() => {
  const opts = getGroupPolicyOptions(currentGroupPolicy.value)
  if (!currentGroupPolicy.value) {
    return opts.map((o) =>
      o.value === DEFAULT_GROUP_POLICY
        ? { ...o, label: `默认 (${o.value})` }
        : o
    )
  }
  return opts
})

const groupSelectionInfo = computed(() =>
  inspectGroupSelection(currentGroup.value, data.nodes)
)

watch(
  currentGroup,
  (g) => {
    if (g?.id && g.id !== selectedGroupId.value) {
      selectedGroupId.value = g.id
    }
    policyDraft.value = extractGroupPolicy(g) || DEFAULT_GROUP_POLICY
  },
  { immediate: true }
)

function showFlash(text, kind = 'ok', durationMs = 4000) {
  if (msgTimer) clearTimeout(msgTimer)
  msg.value = text
  msgKind.value = kind
  if (durationMs > 0) {
    msgTimer = setTimeout(() => {
      if (msg.value === text) msg.value = ''
    }, durationMs)
  }
}

async function applyGroupPolicy(nextPolicy) {
  const g = currentGroup.value
  const targetPolicy = String(nextPolicy || '').trim()
  if (!g?.id || !targetPolicy || policyBusy.value) return
  if (targetPolicy === currentGroupPolicy.value) {
    policyDraft.value = targetPolicy
    return
  }
  policyBusy.value = true
  policyDraft.value = targetPolicy
  try {
    await data.patchGroupConfig(g.id, { policy: targetPolicy }, g.etag || '*')
    showFlash(`分组 ${g.name || g.id} 调度策略已更新为 ${targetPolicy}`, 'ok', 3500)
  } catch (e) {
    policyDraft.value = currentGroupPolicy.value || DEFAULT_GROUP_POLICY
    showFlash(`更新分组策略失败：${e.message || '未知错误'}`, 'bad', 6000)
  } finally {
    policyBusy.value = false
  }
}

async function releaseManualSelection() {
  const g = currentGroup.value
  if (!g?.id || clearLockBusy.value) return
  clearLockBusy.value = true
  try {
    await data.clearGroupSelection(g.id, 'both')
    showFlash(`已清除 ${g.name || g.id} 手动选点，恢复自动调度`, 'ok', 3500)
  } catch (e) {
    showFlash(`恢复自动调度失败：${e.message || '未知错误'}`, 'bad', 6000)
  } finally {
    clearLockBusy.value = false
  }
}

/* 全部测速：honk 的 probes 接口需要 kind + target + transport，参数不对会 400 */
async function probeAll() {
  if (busy.value) return
  const opts = buildProbeOptions(probeKind.value)
  const protoLabel = probeProtocolLabel(opts.kind)
  busy.value = 'probe'
  msg.value = `正在执行 ${protoLabel} 测速…`
  msgKind.value = 'ok'
  try {
    const gid = currentGroup.value?.id || data.activeGroup?.id
    if (!gid) throw new Error('没有可测速的分组')

    const op = await api.probeGroup(gid, opts)
    const opId = op?.operation_id || op?.id
    const done = opId ? await api.waitOperation(opId) : op
    Object.assign(
      data.manualProbes,
      probeResults(done, data.realNodes.map((n) => n.id), { kind: opts.kind })
    )
    await data.refreshNodes({ skipGeo: true })

    if (done?.status === 'succeeded') {
      const n = done?.result?.results?.length
      showFlash(
        n ? `${protoLabel} 测速完成，已更新 ${n} 个节点延迟` : `${protoLabel} 测速完成`,
        'ok',
        6000
      )
    } else {
      const err = done?.error?.message || done?.error || done?.status || '未知原因'
      showFlash(
        `${protoLabel} 测速失败：${typeof err === 'string' ? err : JSON.stringify(err)}`,
        'bad',
        6000
      )
    }
  } catch (e) {
    showFlash(`${protoLabel} 测速失败：${e.message}`, 'bad', 6000)
  } finally {
    busy.value = ''
  }
}

/* 单节点测速 */
async function probeOne(node) {
  if (busy.value) return
  const opts = buildProbeOptions(probeKind.value)
  const protoLabel = probeProtocolLabel(opts.kind)
  busy.value = node.id
  msg.value = `正在对 ${node.name} 执行 ${protoLabel} 测速…`
  msgKind.value = 'ok'
  try {
    const op = await api.probeNode(node.id, opts)
    const opId = op?.operation_id || op?.id
    const done = opId ? await api.waitOperation(opId) : op
    Object.assign(data.manualProbes, probeResults(done, [node.id], { kind: opts.kind }))
    if (done?.status !== 'succeeded') throw new Error(done?.status === 'cancelled' ? '已取消' : '未成功完成')
    await data.refreshNodes({ skipGeo: true })
    showFlash(`${node.name} ${protoLabel} 测速完成`, 'ok', 5000)
  } catch (e) {
    showFlash(`${node.name} ${protoLabel} 测速失败：${e.message}`, 'bad', 5000)
  } finally {
    busy.value = ''
  }
}

function notifyDraft(text, kind = 'ok') {
  if (draftMsgTimer) clearTimeout(draftMsgTimer)
  draftMsg.value = text
  draftKind.value = kind
  draftMsgTimer = setTimeout(() => {
    if (draftMsg.value === text) draftMsg.value = ''
  }, 4500)
}

function toggleMistgateConfig() {
  mistgateConfigTouched.value = true
  mistgateConfigOpen.value = !mistgateConfigOpen.value
}

function resolveFixedHwid(storage) {
  const raw = String(mistgate.value.hwid || '').trim()
  if (/^honk-gw-[a-z0-9_-]{4,32}$/i.test(raw)) return raw
  return ensureGatewayHwid(storage)
}

function hydrateMistgateFromStore() {
  const storage = typeof localStorage !== 'undefined' ? localStorage : null
  const current = readMistgateConfig(storage)
  const subProv = activeSubProvider.value
  const cfgSub = extractSubscriptionFromConfig(data.config)
  const nextMg = { ...mistgate.value }
  if (!nextMg.hwid) nextMg.hwid = current.hwid
  if (cfgSub?.url && !mistgateConfigTouched.value) {
    nextMg.subscriptionUrl = cfgSub.url
    nextMg.format = cfgSub.format || nextMg.format
  }
  if (subProv) {
    const realTraffic = providerTrafficToUserinfo(subProv)
    if (realTraffic) nextMg.userinfo = realTraffic
    if (subProv.updated_at) {
      const dt = new Date(subProv.updated_at)
      if (!Number.isNaN(dt.getTime())) {
        nextMg.lastSyncedAt = dt.toLocaleString('zh-CN', { hour12: false })
      }
    }
  } else if (!nextMg.subscriptionUrl) {
    nextMg.userinfo = ''
  }
  mistgate.value = nextMg
  if (!mistgateConfigTouched.value) {
    mistgateConfigOpen.value = !Boolean(String(nextMg.subscriptionUrl || '').trim())
  }
  if (nextMg.subscriptionUrl && storage) {
    try {
      saveMistgateConfig(storage, nextMg)
    } catch {
      // ignore invalid url during passive hydration
    }
  }
}

async function probeSysControlPlane() {
  const health = await sysApi.getSysHealth()
  if (!health || health.status !== 'ok') {
    sysHealth.value = null
    return false
  }
  sysHealth.value = health
  return true
}

function openSubDrawer() {
  subDrawerOpen.value = true
  if (!sysHealth.value) {
    probeSysControlPlane().catch(() => {})
  }
  if (!data.providers?.length) {
    data.refreshProviders().catch(() => {})
  }
}

function closeSubDrawer() {
  subDrawerOpen.value = false
  if (route.query?.sub !== undefined) {
    const nextQuery = { ...route.query }
    delete nextQuery.sub
    router.replace({ query: nextQuery }).catch(() => {})
  }
}

async function copyHwid() {
  const val = String(mistgate.value.hwid || '').trim()
  if (!val) return
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(val)
    } else if (typeof document !== 'undefined') {
      const ta = document.createElement('textarea')
      ta.value = val
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
    }
    hwidCopied.value = true
    if (hwidCopyTimer) clearTimeout(hwidCopyTimer)
    hwidCopyTimer = setTimeout(() => {
      hwidCopied.value = false
    }, 2000)
    notifyDraft(`已复制设备标识 ${val}`, 'ok')
  } catch {
    notifyDraft('复制失败，请手动复制 X-HWID', 'bad')
  }
}

function regenerateHwid() {
  let hex = ''
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    const buf = new Uint8Array(4)
    crypto.getRandomValues(buf)
    hex = Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('')
  } else {
    hex = Math.random().toString(16).slice(2, 10).padEnd(8, '0')
  }
  const nextHwid = `honk-gw-${hex}`
  const storage = typeof localStorage !== 'undefined' ? localStorage : null
  mistgate.value = { ...mistgate.value, hwid: nextHwid }
  if (storage) {
    try {
      mistgate.value = saveMistgateConfig(storage, { ...mistgate.value, hwid: nextHwid })
    } catch {
      try {
        storage.setItem('honk.mistgate.hwid', nextHwid)
      } catch {
        // ignore storage errors
      }
    }
  }
  notifyDraft(`已生成并固定新的 X-HWID：${nextHwid}`, 'ok')
}

function saveMistgate() {
  const storage = typeof localStorage !== 'undefined' ? localStorage : null
  try {
    const fixedHwid = resolveFixedHwid(storage)
    const saved = saveMistgateConfig(storage, { ...mistgate.value, hwid: fixedHwid })
    mistgate.value = saved
    if (saved.subscriptionUrl && storage) {
      try {
        const u = new URL(saved.subscriptionUrl)
        saveManagementDraft(storage, u.origin)
      } catch {
        // ignore if origin draft not applicable
      }
    }
    notifyDraft('Mistgate 订阅与共存策略已保存', 'ok')
  } catch (e) {
    notifyDraft(e.message || '请输入有效的 Mistgate 订阅链接', 'bad')
  }
}

async function probeMistgateSubscription() {
  if (probingSub.value) return
  if (!sysAvailable.value) {
    await probeSysControlPlane().catch(() => false)
  }
  if (!sysAvailable.value) {
    notifyDraft('honkd 控制面未连接，无法执行服务端订阅探测', 'bad')
    return
  }

  let normalizedUrl = ''
  try {
    normalizedUrl = normalizeMistgateSubscriptionUrl(mistgate.value.subscriptionUrl)
  } catch (e) {
    mistgateConfigTouched.value = true
    mistgateConfigOpen.value = true
    notifyDraft(e.message || '请先填写完整的 Mistgate 订阅链接', 'bad')
    return
  }

  const storage = typeof localStorage !== 'undefined' ? localStorage : null
  const fixedHwid = resolveFixedHwid(storage)
  if (fixedHwid !== mistgate.value.hwid) {
    mistgate.value = { ...mistgate.value, hwid: fixedHwid }
  }

  probingSub.value = true
  draftMsg.value = ''
  subProbeResult.value = null
  try {
    const res = await sysApi.fetchSysSubscription({
      url: normalizedUrl,
      ua: mistgateFormatToUa(mistgate.value.format),
      hwid: fixedHwid,
      timeout_sec: 15,
    })
    const userinfoRaw = res?.headers?.subscription_userinfo || ''
    const parsed = parseSubscriptionUserinfo(userinfoRaw)
    subProbeResult.value = {
      ok: res?.status_code >= 200 && res?.status_code < 300,
      status_code: res?.status_code ?? 0,
      bytes: res?.bytes ?? 0,
      content_type: res?.content_type || '',
      userinfoRaw,
      parsedUserinfo: parsed,
      updateInterval: res?.headers?.profile_update_interval || '',
      error: '',
      probedAt: new Date().toLocaleTimeString('zh-CN', { hour12: false }),
    }
    if (userinfoRaw) {
      mistgate.value = { ...mistgate.value, userinfo: userinfoRaw }
      if (storage) {
        try {
          mistgate.value = saveMistgateConfig(storage, {
            ...mistgate.value,
            subscriptionUrl: normalizedUrl,
            hwid: fixedHwid,
            userinfo: userinfoRaw,
          })
        } catch {
          // ignore storage error
        }
      }
    }
    notifyDraft(
      `服务端探测完成：HTTP ${res?.status_code ?? '—'} · ${formatByteSize(res?.bytes ?? 0)}`,
      res?.status_code >= 200 && res?.status_code < 300 ? 'ok' : 'bad'
    )
  } catch (e) {
    subProbeResult.value = {
      ok: false,
      status_code: e?.status || 0,
      bytes: 0,
      content_type: '',
      userinfoRaw: '',
      parsedUserinfo: null,
      updateInterval: '',
      error: e?.message || '服务端探测订阅失败',
      probedAt: new Date().toLocaleTimeString('zh-CN', { hour12: false }),
    }
    notifyDraft('订阅探测失败：' + (e?.message || '未知错误'), 'bad')
  } finally {
    probingSub.value = false
  }
}

async function syncMistgateSubscription() {
  if (syncingSub.value) return
  let normalizedUrl = ''
  try {
    normalizedUrl = normalizeMistgateSubscriptionUrl(mistgate.value.subscriptionUrl)
  } catch (e) {
    mistgateConfigTouched.value = true
    mistgateConfigOpen.value = true
    notifyDraft(e.message || '请先填写完整的 Mistgate 订阅链接', 'bad')
    return
  }

  const storage = typeof localStorage !== 'undefined' ? localStorage : null
  const fixedHwid = resolveFixedHwid(storage)

  syncingSub.value = true
  draftMsg.value = ''
  try {
    const targetUa = mistgateFormatToUa(mistgate.value.format)
    const saved = storage
      ? saveMistgateConfig(storage, {
          ...mistgate.value,
          subscriptionUrl: normalizedUrl,
          hwid: fixedHwid,
        })
      : { ...mistgate.value, subscriptionUrl: normalizedUrl, hwid: fixedHwid }
    mistgate.value = saved

    // 1. 写入或更新 config.dae 的 subscription 块（按 Mistgate 下发规则写入对应 User-Agent + route: direct）
    let wroteConfigSub = false
    try {
      const cfg = await api.config()
      const mainSrc =
        cfg?.sources?.find((s) => s.kind === 'main' || s.path === 'config.dae' || s.id === 'config.dae') ||
        (typeof cfg?.content === 'string' ? { id: cfg.id || 'config.dae', content: cfg.content } : null)
      if (mainSrc?.content) {
        const subEntry = `subscription {\n    mistgate: {\n        url: '${normalizedUrl}'\n        ua: '${targetUa}'\n        route: direct\n    }\n}\n`
        let nextMain = mainSrc.content
        const subMatch = /\bsubscription\s*\{/.exec(nextMain)
        if (subMatch) {
          let depth = 0
          let endIdx = -1
          let inQuote = null
          for (let i = subMatch.index + subMatch[0].length - 1; i < nextMain.length; i++) {
            const ch = nextMain[i]
            if (inQuote) {
              if (ch === inQuote && nextMain[i - 1] !== '\\') inQuote = null
              continue
            }
            if (ch === "'" || ch === '"') { inQuote = ch; continue }
            if (ch === '{') depth++
            else if (ch === '}') {
              depth--
              if (depth === 0) { endIdx = i + 1; break }
            }
          }
          if (endIdx !== -1) {
            const tail = nextMain.slice(endIdx).replace(/^(?:\s*\})+\s*/, '\n').replace(/^\r?\n/, '')
            nextMain = nextMain.slice(0, subMatch.index) + subEntry + tail
          }
        } else {
          nextMain = nextMain.replace(/\s*$/, '\n' + subEntry)
        }
        if (nextMain !== mainSrc.content) {
          const wRes = await api.writeConfigSource(mainSrc.id || 'config.dae', nextMain, '*')
          const opId = wRes?.operation_id || wRes?.id
          if (opId) await api.waitOperation(opId)
        }
        wroteConfigSub = true
      }
    } catch {
      wroteConfigSub = false
    }

    // 2. 重新读取 /api/v1/providers 获取真实的 Provider UUID
    const provResp = await api.providers().catch(() => null)
    const list = provResp?.providers || (Array.isArray(provResp) ? provResp : [])
    let subProv = list.find((p) => p.kind === 'subscription' || p.name === 'mistgate')

    if (!wroteConfigSub && !subProv?.id) {
      const created = await api.addProvider('mistgate', normalizedUrl, {
        user_agent: targetUa,
        cache: true,
      })
      if (created?.id) subProv = created
    }

    // 3. 触发或等待 honk-core 订阅拉取完成（兼容重载后自动触发的 409 in-flight 状态）
    if (subProv?.id) {
      try {
        const refreshRes = await api.refreshProvider(subProv.id)
        const refreshOpId =
          refreshRes?.operation_id ||
          (refreshRes?.status && refreshRes?.id && !refreshRes?.kind ? refreshRes.id : null)
        if (refreshOpId) {
          await api.waitOperation(refreshOpId)
        }
      } catch (refreshErr) {
        if (refreshErr?.status !== 409) {
          throw refreshErr
        }
      }
    }

    // 4. 轮询确认 provider 与订阅节点已发布到运行时
    let latestSub = subProv
    for (let attempt = 0; attempt < 12; attempt++) {
      const [pResp, nResp] = await Promise.all([
        api.providers().catch(() => null),
        api.nodes().catch(() => null),
      ])
      const pList = pResp?.providers || (Array.isArray(pResp) ? pResp : [])
      if (pList.length || pResp) data.providers = pList
      latestSub = pList.find((p) => (subProv?.id && p.id === subProv.id) || p.kind === 'subscription' || p.name === 'mistgate')
      if (nResp?.nodes) data.nodes = nResp.nodes
      if (latestSub?.last_error) {
        throw new Error(latestSub.last_error.message || '订阅源拉取失败')
      }
      const hasSubNodes = (nResp?.nodes || []).some(
        (n) => n.subscription_tag === 'mistgate' || (latestSub?.id && n.provider_id === latestSub.id)
      )
      if (latestSub?.status === 'ok' && (hasSubNodes || latestSub.node_count === 0)) {
        break
      }
      await new Promise((r) => setTimeout(r, 600))
    }

    // 5. 将订阅节点 (subtag(mistgate)) 与本地 VMess 节点一起同步写入 20-groups.dae 的 Proxy 组
    await data.refreshNodes()
    await data.refreshProviders().catch(() => {})
    await data.syncGroupsConfig()
    await Promise.allSettled([
      data.refreshGroups(),
      data.refreshConfig(),
      data.refreshNodes(),
      data.refreshProviders(),
      data.refreshOutbounds(),
    ])

    const realUserinfo = providerTrafficToUserinfo(latestSub) || mistgate.value.userinfo
    const nowStr = new Date().toLocaleString('zh-CN', { hour12: false })
    const updatedCfg = {
      ...mistgate.value,
      subscriptionUrl: normalizedUrl,
      hwid: fixedHwid,
      userinfo: realUserinfo,
      lastSyncedAt: nowStr,
      profileTitle: mistgate.value.profileTitle || 'Mistgate · 边缘网关订阅',
      announce:
        mistgate.value.announce ||
        '支持 VLESS REALITY / Hysteria2 节点同步，已保留本地手动 VMess 节点共存。',
    }
    mistgate.value = storage ? saveMistgateConfig(storage, updatedCfg) : updatedCfg

    const pulledCount =
      subscriptionNodes.value.length ||
      latestSub?.node_count ||
      0
    const ruleLabel =
      mistgate.value.format === 'v2ray'
        ? '链接列表 (base64)'
        : 'Mihomo YAML'
    notifyDraft(
      `已按 Mistgate「${ruleLabel}」规则同步成功（共 ${pulledCount} 个订阅节点已并入 Proxy 组 · 本地 VMess 已保留）`,
      'ok'
    )
    showFlash(`Mistgate 订阅同步完成，${pulledCount} 个订阅节点已并入 Proxy 主组`, 'ok', 5000)
  } catch (e) {
    notifyDraft('订阅拉取失败：' + (e.message || '请检查订阅链接在网关上是否可访问'), 'bad')
    showFlash('订阅拉取失败：' + (e.message || '未知错误'), 'bad', 5000)
  } finally {
    syncingSub.value = false
  }
}

async function doRefreshProvider(prov) {
  if (!prov?.id || refreshingProvId.value) return
  refreshingProvId.value = prov.id
  try {
    const res = await api.refreshProvider(prov.id)
    const opId = res?.operation_id || res?.id
    if (opId) await api.waitOperation(opId, { retryAfter: res?.retryAfter })
    await Promise.allSettled([
      data.refreshProviders(),
      data.refreshNodes(),
      data.refreshGroups(),
    ])
    hydrateMistgateFromStore()
    notifyDraft(`订阅「${prov.name || prov.id}」已刷新`, 'ok')
    showFlash(`订阅「${prov.name || prov.id}」已刷新`, 'ok', 4000)
  } catch (e) {
    notifyDraft('刷新订阅失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    refreshingProvId.value = ''
  }
}

async function doDeleteProvider(prov) {
  if (!prov?.id || deletingProvId.value) return
  if (!confirm(`确认删除订阅源「${prov.name || prov.id}」？此操作不会删除本地手动 VMess 节点。`)) {
    return
  }
  deletingProvId.value = prov.id
  try {
    await api.deleteProvider(prov.id)
    await Promise.allSettled([
      data.refreshProviders(),
      data.refreshNodes(),
      data.refreshGroups(),
      data.refreshConfig(),
    ])
    hydrateMistgateFromStore()
    notifyDraft(`已删除订阅源「${prov.name || prov.id}」`, 'ok')
    showFlash(`已删除订阅源「${prov.name || prov.id}」`, 'ok', 4000)
  } catch (e) {
    notifyDraft('删除订阅失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    deletingProvId.value = ''
  }
}

function handleKeydown(e) {
  if (e.key === 'Escape' && subDrawerOpen.value) {
    closeSubDrawer()
  }
}

watch(
  [() => data.config, () => data.providers],
  () => {
    hydrateMistgateFromStore()
  },
  { immediate: true }
)

watch(
  () => route.query?.sub,
  (val) => {
    if (val === '1') {
      openSubDrawer()
    }
  },
  { immediate: true }
)

const inspectNode = ref(null)

onMounted(async () => {
  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', handleKeydown)
  }
  mistgate.value = readMistgateConfig(typeof localStorage !== 'undefined' ? localStorage : null)
  probeSysControlPlane().catch(() => {})
  if (!data.nodes.length || !data.config || !data.providers.length) {
    await data.refreshAll()
  }
  hydrateMistgateFromStore()
  if (route.query?.sub === '1') {
    openSubDrawer()
  }
})

onBeforeUnmount(() => {
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', handleKeydown)
  }
  if (msgTimer) clearTimeout(msgTimer)
  if (draftMsgTimer) clearTimeout(draftMsgTimer)
  if (hwidCopyTimer) clearTimeout(hwidCopyTimer)
})
</script>

<template>
  <div class="content">
    <div class="page-head">
      <div class="head-left">
        <div class="title-row">
          <div class="page-title">节点管理</div>
          <span class="active-out-chip">
            <i class="dot"></i>
            主出口: <strong>{{ data.activeNode?.name || '—' }}</strong>
          </span>
        </div>
      </div>

      <div class="page-actions">
        <!-- 顶部环形流量比小卡片（位于「概览拓扑」按钮左侧） -->
        <div
          class="top-quota-pill"
          title="点击打开 Mistgate 订阅管理抽屉"
          @click="openSubDrawer"
        >
          <div class="tq-ring">
            <svg viewBox="0 0 32 32">
              <circle class="tq-track" cx="16" cy="16" r="12.5" fill="none" stroke-width="3" />
              <circle
                class="tq-fill"
                cx="16"
                cy="16"
                r="12.5"
                fill="none"
                stroke-width="3"
                stroke-linecap="round"
                :stroke="topQuotaSummary.color"
                stroke-dasharray="78.54"
                :stroke-dashoffset="(78.54 * (1 - topQuotaSummary.pct / 100)).toFixed(2)"
              />
            </svg>
            <span class="tq-pct">{{ topQuotaSummary.pct }}%</span>
          </div>
          <div class="tq-meta">
            <div class="tq-main">{{ topQuotaSummary.title }}</div>
            <div class="tq-sub">{{ topQuotaSummary.sub }}</div>
          </div>
        </div>

        <button @click="router.push('/overview')" title="前往概览查看实时拓扑">
          概览拓扑
        </button>
        <button
          class="sub-mgr-btn"
          :class="{ active: subDrawerOpen }"
          title="管理 Mistgate 订阅、流量配额、服务端探测与固定 X-HWID"
          @click="openSubDrawer"
        >
          <span>订阅管理</span>
          <span v-if="mistgateSubNodeCount" class="sub-mgr-count mono">{{ mistgateSubNodeCount }}</span>
        </button>
        <div class="probe-action-group">
          <select
            v-model="probeKind"
            class="probe-proto-select"
            aria-label="测速协议"
            title="选择批量与单节点测速协议"
            :disabled="!!busy"
          >
            <option v-for="p in PROBE_PROTOCOLS" :key="p.value" :value="p.value">
              {{ p.label }}
            </option>
          </select>
          <button class="probe-all-btn" :disabled="!!busy" @click="probeAll">
            {{ busy === 'probe' ? `${probeProtoLabel} 测速中…` : `全部 ${probeProtoLabel} 测速` }}
          </button>
        </div>
        <button class="primary" @click="showAdd = !showAdd">
          {{ showAdd ? '取消' : '添加节点' }}
        </button>
      </div>
    </div>

    <div v-if="showEmptyNodesGuide" class="empty-nodes-banner" role="status">
      <div class="enb-body">
        <span class="enb-dot" aria-hidden="true"></span>
        <span class="enb-text">尚未配置任何代理节点：国内与局域网流量正常直连，海外流量暂不可用。前往「节点」添加节点或导入订阅。</span>
      </div>
      <div class="enb-actions">
        <button type="button" class="primary" @click="showAdd = true">添加节点</button>
        <button type="button" @click="openSubDrawer">导入订阅</button>
      </div>
    </div>

    <div v-if="msg" class="alert" :class="{ ok: msgKind === 'ok' }" style="margin-bottom: 14px">
      {{ msg }}
    </div>

    <div v-if="showAdd" class="card" style="margin-bottom: 14px">
      <div class="card-title">添加节点 (支持 VMess / VLESS REALITY / Hysteria2)</div>
      <div class="stack">
        <input v-model="newName" placeholder="节点名，例如 hk-01 或 🇭🇰 香港 · IPv6 · 经 RU" />
        <textarea v-model="newLink" rows="3" placeholder="支持 vmess://… / vless://… (REALITY) / hysteria2:// (hy2://) / trojan:// / ss://…" />
        <div class="row">
          <button class="primary" :disabled="busy === 'add'" @click="addNode">
            {{ busy === 'add' ? '添加中…' : '保存' }}
          </button>
        </div>
      </div>
    </div>

    <!-- 合并后的分组调度与筛选控制卡片 -->
    <div class="nodes-control-bar">
      <div v-if="currentGroup" class="ncb-row ncb-dispatch">
        <div class="gd-segment gd-group">
          <span class="gd-label">分组</span>
          <select
            v-if="manageableGroups.length > 1"
            v-model="selectedGroupId"
            class="gd-select mono"
            aria-label="切换管理分组"
          >
            <option v-for="g in manageableGroups" :key="g.id" :value="g.id">
              {{ g.name || g.id }}
            </option>
          </select>
          <span v-else class="gd-chip mono">{{ currentGroup.name || currentGroup.id }}</span>
        </div>

        <div class="gd-segment gd-policy">
          <span class="gd-label">调度策略</span>
          <select
            :value="policyDraft"
            class="gd-select gd-policy-select"
            aria-label="分组调度策略"
            :disabled="policyBusy"
            @change="applyGroupPolicy($event.target.value)"
          >
            <option v-for="opt in policyOptions" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
          <span v-if="policyBusy" class="gd-saving">应用中…</span>
        </div>

        <div class="gd-segment gd-selection">
          <span
            class="gd-mode-pill"
            :class="groupSelectionInfo.isManual ? 'manual' : 'auto'"
          >
            {{ groupSelectionInfo.isManual ? '手动锁定' : '自动调度' }}
          </span>
          <span class="gd-sel-text mono" :title="`TCP: ${groupSelectionInfo.tcpName} / UDP: ${groupSelectionInfo.udpName}`">
            <b>TCP</b> {{ groupSelectionInfo.tcpName }}
            <span class="gd-sep">·</span>
            <b>UDP</b> {{ groupSelectionInfo.udpName }}
          </span>
        </div>

        <div class="gd-actions">
          <button
            type="button"
            class="gd-clear-btn"
            :class="groupSelectionInfo.isManual ? 'is-manual' : 'is-subtle'"
            :disabled="clearLockBusy || policyBusy"
            title="清除当前分组的 TCP/UDP 手动选点，恢复按策略自动调度"
            @click="releaseManualSelection"
          >
            {{ clearLockBusy ? '恢复中…' : '恢复自动调度' }}
          </button>
        </div>
      </div>

      <div class="ncb-row ncb-filter" :class="{ 'has-divider': !!currentGroup }">
        <input v-model="query" aria-label="筛选节点" placeholder="搜索名称、协议…" />
        <label><input v-model="onlyHealthy" type="checkbox" /> 仅显示正常节点</label>
        <span class="grow"></span>
        <label>排序 <select v-model="sort"><option value="default">配置顺序</option><option value="name">名称</option><option value="latency">延迟优先</option></select></label>
        <span class="mute">{{ visibleNodes.length }} 个节点</span>
      </div>
    </div>
    <div class="nlist">
      <div
        v-for="node in visibleNodes"
        :key="node.id"
        class="nrow"
        :class="{ active: node.id === activeId, home: metaOf(node)?.gold, clickable: node.id !== activeId }"
        :title="node.id === activeId ? '当前正在使用 ' + node.name : '点击切换主出口至 ' + node.name"
        @click="switchTo(node)"
      >
        <div class="nbody">
          <div class="left">
            <div class="hostrow">
              <NodeFlag :code="metaOf(node)?.flag" />
              <span class="host">{{ formatNodeDisplayName(node.name) }}</span>
              <span class="host-pct">· {{ nodeTrafficInfo(node).pct }}%</span>
              <span v-if="node.id === activeId" class="active-pill">主用</span>
            </div>
            <div class="locrow">
              <span class="loc">{{ metaOf(node)?.region || '—' }}</span>
              <span class="loc-dot">·</span>
              <span class="nname">{{ metaOf(node)?.kind || '节点' }}</span>
              <span class="loc-dot">·</span>
              <span class="nname">{{ sourceBadgeOf(node) }}</span>
            </div>
            <div class="note">
              {{ sourceNoteOf(node) }}
            </div>
          </div>

          <div class="right">
            <span class="proto">
              <b>{{ protoLabelOf(node) }}</b>
              <i v-if="securityTagOf(node)">{{ securityTagOf(node) }}</i>
              <i>{{ transportLabelOf(node) }}</i>
              <em>{{ portOf(node) }}</em>
            </span>

            <div class="rfigs">
              <div class="fig">
                <div class="k">{{ healthOf(node).source }}</div>
                <div class="v" :class="healthOf(node).cls">
                  {{ healthOf(node).ms == null ? healthOf(node).label : fmtMs(healthOf(node).ms) }}<span class="u" v-if="healthOf(node).ms != null">ms</span>
                </div>
                <div class="k ago" v-if="healthOf(node).at">{{ agoText(healthOf(node).at) }}</div>
              </div>
              <!-- 节点环形流量比 -->
              <div class="fig quota-fig" :title="nodeTrafficInfo(node).subLabel">
                <div class="k">{{ nodeTrafficInfo(node).isSub ? '订阅流量' : '节点流量' }}</div>
                <div class="v-quota">
                  <div class="q-dial">
                    <svg viewBox="0 0 22 22">
                      <circle class="track" cx="11" cy="11" r="8.5" fill="none" stroke-width="2.3" />
                      <circle
                        cx="11"
                        cy="11"
                        r="8.5"
                        fill="none"
                        stroke-width="2.3"
                        stroke-linecap="round"
                        :stroke="nodeTrafficInfo(node).color"
                        stroke-dasharray="53.41"
                        :stroke-dashoffset="(53.41 * (1 - nodeTrafficInfo(node).pct / 100)).toFixed(2)"
                      />
                    </svg>
                    <span class="pct">{{ nodeTrafficInfo(node).pct }}</span>
                  </div>
                  <span class="q-val">{{ nodeTrafficInfo(node).label }}</span>
                </div>
                <div class="k ago">{{ nodeTrafficInfo(node).subLabel }}</div>
              </div>
              <div class="fig">
                <div class="k">出站角色</div>
                <div class="v small" :class="node.id === activeId ? 'ok' : ''">
                  {{ node.id === activeId ? 'Proxy 主出口' : groupTagForNode(node.name) + ' 待命' }}
                </div>
              </div>
            </div>

            <div class="acts" @click.stop>
              <button
                class="swbtn"
                :class="{ on: node.id === activeId }"
                :disabled="node.id === activeId"
                :title="node.id === activeId ? '当前使用中' : '切换到 ' + node.name"
                @click="switchTo(node)"
              >
                <svg class="swring" viewBox="0 0 36 36">
                  <circle class="swring-bg" cx="18" cy="18" r="16" />
                  <circle class="swring-fg" cx="18" cy="18" r="16" />
                </svg>
                <svg class="swbtn-ico" viewBox="0 0 24 24">
                  <path d="M12 3v8" />
                  <path d="M6.4 6.4a8 8 0 1 0 11.2 0" />
                </svg>
              </button>
              <button
                class="probe-mini"
                :disabled="!!busy"
                :title="'单测 ' + node.name + ' (' + probeProtoLabel + ')'"
                @click="probeOne(node)"
              >
                {{ busy === node.id ? '…' : `${probeProtoLabel} 测速` }}
              </button>
              <button class="edit-btn inspect-btn" title="查看节点详情与地图" @click="inspectNode = node">详情</button>
              <template v-if="!isMistgateProvider(node)">
                <button class="edit-btn row-sec-act" :disabled="!!busy" title="编辑节点" @click="startEdit(node)">编辑</button>
                <button class="del row-sec-act" :disabled="!!busy" @click="remove(node)">删除</button>
              </template>
              <button v-else class="edit-btn row-sec-act" :disabled="!!busy" title="打开 Mistgate 订阅管理抽屉" @click="openSubDrawer">订阅</button>
            </div>
          </div>
        </div>
      </div>

      <p v-if="!visibleNodes.length" class="mute" style="font-size: var(--fs-base)">暂无节点</p>
    </div>

    <!-- UniFi 风格右侧节点详情 Inspector 抽屉 -->
    <div v-if="inspectNode" class="sub-drawer-backdrop" @click="inspectNode = null"></div>
    <transition name="sub-drawer-slide">
      <aside
        v-if="inspectNode"
        class="st-drawer hp-drawer sub-drawer node-inspect-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="节点详情"
      >
        <header class="st-drawer-head">
          <div class="st-drawer-head-main">
            <div class="dr-kicker mono">NODE INSPECTOR</div>
            <div class="st-drawer-title-row">
              <NodeFlag :code="metaOf(inspectNode)?.flag" />
              <h2>{{ formatNodeDisplayName(inspectNode.name) }}</h2>
            </div>
            <p class="st-drawer-sub">{{ metaOf(inspectNode)?.region || '—' }} · {{ sourceBadgeOf(inspectNode) }}</p>
          </div>
          <button
            type="button"
            class="st-drawer-close"
            title="关闭详情"
            aria-label="关闭详情"
            @click="inspectNode = null"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M18 6L6 18M6 6l12 12" />
            </svg>
          </button>
        </header>

        <div class="st-drawer-body">
          <div class="st-col">
            <div
              v-if="typeof metaOf(inspectNode)?.lat === 'number' && typeof metaOf(inspectNode)?.lon === 'number'"
              class="ni-map-box"
            >
              <GeoMap :geo="metaOf(inspectNode)" />
            </div>

            <div class="ni-kv-group">
              <div class="ni-kv-row">
                <span>协议 / 传输</span>
                <strong class="mono">{{ protoLabelOf(inspectNode) }} {{ securityTagOf(inspectNode) }} {{ transportLabelOf(inspectNode) }} :{{ portOf(inspectNode) }}</strong>
              </div>
              <div class="ni-kv-row">
                <span>延迟探测</span>
                <strong class="mono" :class="healthOf(inspectNode).cls">
                  {{ healthOf(inspectNode).ms == null ? healthOf(inspectNode).label : `${fmtMs(healthOf(inspectNode).ms)} ms` }}
                </strong>
              </div>
              <div class="ni-kv-row">
                <span>流量配额</span>
                <strong class="mono">{{ nodeTrafficInfo(inspectNode).label }} ({{ nodeTrafficInfo(inspectNode).subLabel }})</strong>
              </div>
              <div class="ni-kv-row">
                <span>节点来源</span>
                <strong class="mono">{{ sourceNoteOf(inspectNode) }}</strong>
              </div>
            </div>

            <div v-if="badgesOf(inspectNode).length" class="ni-badges">
              <span v-for="b in badgesOf(inspectNode)" :key="b" class="tag">{{ b }}</span>
            </div>

            <div class="ni-actions">
              <button
                type="button"
                class="st-btn primary"
                :disabled="inspectNode.id === activeId"
                @click="switchTo(inspectNode)"
              >{{ inspectNode.id === activeId ? '当前为主出口' : '切换为主出口' }}</button>
              <button
                type="button"
                class="st-btn"
                :disabled="!!busy"
                @click="probeOne(inspectNode)"
              >{{ `${probeProtoLabel} 测速` }}</button>
              <button
                v-if="!isMistgateProvider(inspectNode)"
                type="button"
                class="st-btn"
                @click="startEdit(inspectNode); inspectNode = null"
              >编辑节点</button>
            </div>
          </div>
        </div>
      </aside>
    </transition>

    <!-- 编辑节点弹窗 -->
    <div v-if="editingNode" class="modal-backdrop" @click="cancelEdit">
      <div class="modal-card" @click.stop>
        <div class="card-title">编辑节点 - {{ editingNode.name }}</div>
        <div class="stack" style="margin-top: 12px; gap: 10px;">
          <div>
            <div class="field-lbl">节点名称</div>
            <input v-model="editName" placeholder="节点名，例如 hk-01" style="width: 100%; box-sizing: border-box;" />
          </div>
          <div>
            <div class="field-lbl">节点链接 (支持 vmess:// / vless:// REALITY / hysteria2:// / hy2:// / ss://)</div>
            <textarea v-model="editLink" rows="4" placeholder="粘贴 vmess://、vless:// (REALITY) 或 hysteria2:// (hy2://) 节点链接…" style="width: 100%; box-sizing: border-box; font-family: monospace; font-size: var(--fs-sm);" />
          </div>
          <div class="row" style="justify-content: flex-end; gap: 8px; margin-top: 6px;">
            <button class="btn-cancel" @click="cancelEdit">取消</button>
            <button class="primary" :disabled="busy === 'edit'" @click="saveEdit">
              {{ busy === 'edit' ? '保存中…' : '保存修改' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- Mistgate 订阅管理抽屉 -->
    <div v-if="subDrawerOpen" class="sub-drawer-backdrop" @click="closeSubDrawer"></div>
    <transition name="sub-drawer-slide">
      <aside
        v-if="subDrawerOpen"
        class="st-drawer hp-drawer sub-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="Mistgate 订阅管理"
      >
        <header class="st-drawer-head">
          <div class="st-drawer-head-main">
            <div class="dr-kicker mono">MISTGATE · SUBSCRIPTION</div>
            <div class="st-drawer-title-row">
              <h2>订阅管理</h2>
            </div>
            <p class="st-drawer-sub">管理 Mistgate 订阅配额、服务端探测、同步发布与固定 X-HWID</p>
          </div>
          <button
            type="button"
            class="st-drawer-close"
            title="关闭抽屉 (Esc)"
            aria-label="关闭抽屉"
            @click="closeSubDrawer"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M18 6L6 18M6 6l12 12" />
            </svg>
          </button>
        </header>

        <div class="st-drawer-body">
          <div class="st-col">
            <!-- 订阅概览与操作 -->
            <section class="st-card mistgate-card">
              <div class="st-card-head">
                <div>
                  <h2>订阅概览</h2>
                </div>
                <span class="st-chip" :class="mistgate.preserveLocalVmess ? 'ok-chip' : 'warn'">
                  {{ mistgate.preserveLocalVmess ? 'VMess 共存已启用' : 'VMess 覆盖模式' }}
                </span>
              </div>

              <div class="mg-summary">
                <div class="mg-summary-top">
                  <div class="mg-badges">
                    <span class="mg-proto-badge vless">VLESS REALITY</span>
                    <span class="mg-proto-badge hy2">Hysteria2</span>
                    <span class="mg-proto-badge vmess">VMess 本地保留 ({{ localVmessCount }})</span>
                  </div>
                </div>

                <div v-if="parsedUserinfo" class="mg-quota">
                  <div class="mg-quota-row">
                    <span class="mono">
                      已用 {{ fmtQuotaBytes(parsedUserinfo.used) }} / {{ fmtQuotaBytes(parsedUserinfo.total) }} ({{ parsedUserinfo.percent }}%) · 到期 {{ parsedUserinfo.expireText }}
                    </span>
                    <span class="mono mg-quota-nodes">{{ subscriptionNodes.length }} 节点</span>
                  </div>
                  <div class="mg-bar">
                    <div
                      class="mg-bar-fill"
                      :style="{
                        width: parsedUserinfo.percent + '%',
                        background: parsedUserinfo.percent >= 85 ? 'var(--bad)' : parsedUserinfo.percent >= 65 ? 'var(--warn)' : undefined,
                      }"
                    ></div>
                  </div>
                </div>
                <div v-else class="mg-quota-empty">
                  暂无订阅流量配额数据，填写订阅链接后可执行「探测订阅」或「同步订阅」获取。
                </div>

                <div v-if="subscriptionNodes.length" class="mg-pulled-nodes">
                  <span class="mg-pulled-label">已拉取订阅节点 ({{ subscriptionNodes.length }})：</span>
                  <div class="mg-pulled-chips">
                    <span
                      v-for="sn in subscriptionNodes"
                      :key="sn.id"
                      class="mono mg-pulled-chip"
                    >
                      {{ formatNodeDisplayName(sn.name) }} · {{ (sn.protocol || 'vless').toUpperCase() }}{{ sn.stream_transport ? '/' + sn.stream_transport.toUpperCase() : '' }} (已并入 Proxy)
                    </span>
                  </div>
                </div>

                <div v-if="placeholderAlert" class="mg-placeholder-alert" role="alert">
                  检测到 Mistgate 占位节点「{{ placeholderAlert }}」（流量已用完 / 订阅已到期 / 访问已暂停），已自动触发覆盖保护，保留现有正常节点。
                </div>
              </div>

              <div class="mg-quick-bar">
                <div class="st-inline">
                  <button
                    class="st-btn primary"
                    type="button"
                    :disabled="syncingSub || probingSub"
                    @click="syncMistgateSubscription"
                  >
                    {{ syncingSub ? '同步中…' : '同步订阅' }}
                  </button>
                  <button
                    class="st-btn"
                    type="button"
                    :disabled="probingSub || syncingSub"
                    :title="sysAvailable ? '经由 honkd 服务端探测订阅地址连通性、体积与流量配额头' : '需 honkd 控制面在线以执行服务端探测'"
                    @click="probeMistgateSubscription"
                  >
                    {{ probingSub ? '探测中…' : '探测订阅' }}
                  </button>
                  <button
                    type="button"
                    class="st-btn st-fold-toggle"
                    :aria-expanded="mistgateConfigOpen"
                    @click="toggleMistgateConfig"
                  >
                    <span>{{ mistgateConfigOpen ? '收起配置' : '编辑配置' }}</span>
                    <svg class="st-fold-chevron" :class="{ 'is-open': mistgateConfigOpen }" viewBox="0 0 24 24">
                      <path d="M6 9l6 6 6-6" />
                    </svg>
                  </button>
                  <span v-if="mistgate.lastSyncedAt" class="mg-sync-time mono">最近同步: {{ mistgate.lastSyncedAt }}</span>
                </div>

                <div v-if="subProbeResult" class="mg-probe-box" :class="subProbeResult.ok ? 'ok' : 'bad'">
                  <div class="mg-probe-head">
                    <div class="st-inline">
                      <span class="st-chip mono" :class="subProbeResult.ok ? 'ok-chip' : 'bad-chip'">
                        HTTP {{ subProbeResult.status_code || 'ERR' }}
                      </span>
                      <span class="mono mg-probe-meta">
                        体积 {{ formatByteSize(subProbeResult.bytes) }} ({{ subProbeResult.bytes }} B)
                      </span>
                      <span v-if="subProbeResult.content_type" class="mono mg-probe-meta">
                        {{ subProbeResult.content_type.split(';')[0] }}
                      </span>
                      <span v-if="subProbeResult.updateInterval" class="mono mg-probe-meta">
                        更新周期 {{ subProbeResult.updateInterval }}h
                      </span>
                    </div>
                    <button
                      type="button"
                      class="mg-probe-close"
                      aria-label="关闭探测结果"
                      @click="subProbeResult = null"
                    >×</button>
                  </div>
                  <div v-if="subProbeResult.error" class="mg-probe-detail bad-text">
                    {{ subProbeResult.error }}
                  </div>
                  <div v-else-if="subProbeResult.parsedUserinfo" class="mg-probe-detail mono">
                    流量配额：已用 {{ fmtQuotaBytes(subProbeResult.parsedUserinfo.used) }} /
                    {{ fmtQuotaBytes(subProbeResult.parsedUserinfo.total) }}
                    ({{ subProbeResult.parsedUserinfo.percent }}%) · 到期 {{ subProbeResult.parsedUserinfo.expireText }}
                  </div>
                  <div v-else-if="subProbeResult.userinfoRaw" class="mg-probe-detail mono">
                    Subscription-Userinfo: {{ subProbeResult.userinfoRaw }}
                  </div>
                  <div v-else class="mg-probe-detail">
                    响应成功，未携带 <code>Subscription-Userinfo</code> 流量配额头（探测时间 {{ subProbeResult.probedAt }}）
                  </div>
                </div>

                <div v-if="draftMsg" class="draft-message" :class="draftKind === 'bad' ? 'bad-text' : 'ok-text'">
                  {{ draftMsg }}
                </div>
              </div>
            </section>

            <!-- 已注册订阅源 -->
            <section v-if="providersList.length" class="st-card mistgate-card">
              <div class="st-prov-list">
                <div class="st-prov-head">已注册订阅源 ({{ providersList.length }})</div>
                <div v-for="p in providersList" :key="p.id" class="st-prov-item">
                  <div class="st-prov-info">
                    <span class="mono strong">{{ p.name || p.id }}</span>
                    <span class="st-prov-meta mono">
                      {{ p.node_count != null ? `${p.node_count} 节点` : (p.kind || 'subscription') }}
                    </span>
                  </div>
                  <div class="st-inline">
                    <button
                      class="st-btn sm"
                      type="button"
                      :disabled="refreshingProvId === p.id || syncingSub"
                      @click="doRefreshProvider(p)"
                    >
                      {{ refreshingProvId === p.id ? '刷新中…' : '刷新' }}
                    </button>
                    <button
                      class="st-btn sm danger"
                      type="button"
                      :disabled="deletingProvId === p.id || syncingSub"
                      @click="doDeleteProvider(p)"
                    >
                      {{ deletingProvId === p.id ? '删除中…' : '删除' }}
                    </button>
                  </div>
                </div>
              </div>
            </section>

            <!-- 订阅地址与同步选项 -->
            <section class="st-card mistgate-card">
              <div class="st-fold-section">
                <div class="st-fold-bar">
                  <div class="st-fold-meta">
                    <div class="st-fold-title-row">
                      <span class="st-fold-title">订阅地址与同步选项</span>
                      <span class="st-chip" :class="mistgateConfigured ? 'ok-chip' : 'warn'">
                        {{ mistgateConfigured ? '已配置' : '待配置' }}
                      </span>
                    </div>
                    <div class="st-fold-summary">{{ mistgateConfigSummary }}</div>
                  </div>
                  <button
                    type="button"
                    class="st-fold-toggle"
                    :aria-expanded="mistgateConfigOpen"
                    @click="toggleMistgateConfig"
                  >
                    <span>{{ mistgateConfigOpen ? '收起配置' : '展开配置' }}</span>
                    <svg class="st-fold-chevron" :class="{ 'is-open': mistgateConfigOpen }" viewBox="0 0 24 24">
                      <path d="M6 9l6 6 6-6" />
                    </svg>
                  </button>
                </div>

                <div v-if="mistgateConfigOpen" class="st-fold-body">
                  <div class="mg-profile-title">{{ mistgate.profileTitle || 'Mistgate · 边缘网关订阅' }}</div>
                  <div class="mg-announce">{{ mistgate.announce }}</div>

                  <div class="st-row">
                    <div class="st-meta">
                      <div class="t">订阅链接 (Mistgate Subscription URL)</div>
                      <div class="d">支持输入完整 Mistgate 订阅地址（如 <code>https://sub.example.com/&lt;secret-prefix&gt;/&lt;token&gt;</code>）并关联 <code>/api/v1/providers</code></div>
                    </div>
                    <div class="st-ctrl wide-ctrl">
                      <input
                        v-model="mistgate.subscriptionUrl"
                        type="url"
                        class="st-input"
                        placeholder="https://sub.example.com/secret-prefix/token"
                      />
                    </div>
                  </div>

                  <div class="st-row">
                    <div class="st-meta">
                      <div class="t">设备标识 <code>X-HWID</code></div>
                      <div class="d">自动生成并固定本地网关 HWID，防止每次拉取订阅占用新的 Mistgate 设备名额</div>
                    </div>
                    <div class="st-ctrl hwid-ctrl">
                      <input
                        v-model="mistgate.hwid"
                        type="text"
                        class="st-input hwid-input"
                        placeholder="honk-gw-c1e8a904"
                      />
                      <button type="button" class="st-btn sm" @click="copyHwid">
                        {{ hwidCopied ? '已复制' : '复制' }}
                      </button>
                      <button type="button" class="st-btn sm" title="重新生成并固定新的网关 X-HWID" @click="regenerateHwid">
                        重生成
                      </button>
                    </div>
                  </div>

                  <div class="st-row">
                    <div class="st-meta">
                      <div class="t">Mistgate 下发规则与格式匹配 <code>{{ mistgate.format === 'v2ray' ? 'UA: v2rayNG/1.8.0 → 链接列表 (base64)' : 'UA: mihomo/1.19.9 → Mihomo YAML' }}</code></div>
                      <div class="d">对应 Mistgate「订阅 → 下发规则」：<code>Mihomo YAML</code> 命中规则 1；<code>链接列表 (base64)</code> 命中兜底规则且天然不混入 AmneziaWG</div>
                    </div>
                    <div class="st-ctrl">
                      <div class="seg" role="radiogroup" aria-label="拉取格式">
                        <button
                          type="button"
                          :class="{ on: mistgate.format === 'mihomo' }"
                          @click="mistgate.format = 'mihomo'"
                        >Mihomo YAML</button>
                        <button
                          type="button"
                          :class="{ on: mistgate.format === 'v2ray' }"
                          @click="mistgate.format = 'v2ray'"
                        >链接列表 (base64)</button>
                      </div>
                    </div>
                  </div>

                  <div class="st-row">
                    <div class="st-meta">
                      <div class="t">保留本地手动 VMess 节点共存</div>
                      <div class="d">同步 Mistgate 订阅时，完整保留网关上手动添加或原有的独立 <code>vmess://</code> 节点</div>
                    </div>
                    <div class="st-ctrl">
                      <label class="sw">
                        <input v-model="mistgate.preserveLocalVmess" type="checkbox" />
                        <span class="track"></span>
                        <span class="lbl">{{ mistgate.preserveLocalVmess ? '保留' : '覆盖' }}</span>
                      </label>
                    </div>
                  </div>

                  <div class="st-row">
                    <div class="st-meta">
                      <div class="t">拦截 Mistgate 不可用占位节点</div>
                      <div class="d">自动识别“流量已用完 / 订阅已到期 / 访问已暂停”占位节点，防止异常订阅覆盖正常网关配置</div>
                    </div>
                    <div class="st-ctrl">
                      <label class="sw">
                        <input v-model="mistgate.blockPlaceholderNodes" type="checkbox" />
                        <span class="track"></span>
                        <span class="lbl">{{ mistgate.blockPlaceholderNodes ? '开启' : '关闭' }}</span>
                      </label>
                    </div>
                  </div>

                  <div class="mg-config-actions">
                    <button class="st-btn primary" type="button" @click="saveMistgate">保存配置</button>
                    <span class="mg-config-hint">仅保存本地订阅与共存策略；点击上方「同步订阅」写入网关配置并拉取节点</span>
                  </div>
                </div>
              </div>
            </section>

            <!-- 多协议共存状态 -->
            <section class="st-card">
              <div class="st-card-head">
                <div>
                  <h2>多协议共存状态</h2>
                  <p>Mistgate 下发与本地节点融合概览</p>
                </div>
                <span class="st-chip ok-chip">{{ subscriptionNodes.length }} 个订阅节点</span>
              </div>
              <dl class="st-kv">
                <div><dt>Mistgate 协议</dt><dd class="mono">VLESS REALITY / HY2</dd></div>
                <div><dt>本地保留协议</dt><dd class="mono strong">VMess (WS / TLS / TCP)</dd></div>
                <div><dt>固定设备标识</dt><dd class="mono">{{ mistgate.hwid }}</dd></div>
                <div><dt>占位节点保护</dt><dd>{{ mistgate.blockPlaceholderNodes ? '已启用拦截' : '未启用' }}</dd></div>
              </dl>
            </section>
          </div>
        </div>
      </aside>
    </transition>
  </div>
</template>

<style scoped>
/* 合并后的分组调度与筛选控制卡片 */
.nodes-control-bar {
  display: flex;
  flex-direction: column;
  margin-bottom: 10px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: rgba(20, 24, 28, 0.55);
  overflow: hidden;
}

.ncb-row {
  display: flex;
  align-items: center;
  gap: 8px 12px;
  flex-wrap: wrap;
  padding: 8px 12px;
}

.ncb-filter.has-divider {
  border-top: 1px solid var(--line-soft);
  background: rgba(14, 17, 19, 0.24);
}

.probe-action-group {
  display: inline-flex;
  align-items: stretch;
  border-radius: 8px;
  overflow: hidden;
  border: 1px solid var(--line);
  background: var(--subtle-fill);
}

.probe-proto-select {
  width: auto;
  min-width: 68px;
  padding: 0 8px;
  border: 0;
  border-right: 1px solid var(--line-soft);
  border-radius: 0;
  background: transparent;
  color: var(--ink-2);
  font-family: var(--mono);
  font-size: var(--fs-xs);
  font-weight: 600;
  cursor: pointer;
}

.probe-proto-select:focus {
  outline: none;
  background: var(--accent-wash);
}

.probe-action-group .probe-all-btn {
  border: 0;
  border-radius: 0;
  background: transparent;
}

.probe-action-group .probe-all-btn:hover:not(:disabled) {
  background: var(--subtle-fill);
}

.gd-segment {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.gd-label {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  white-space: nowrap;
}

.gd-chip {
  padding: 3px 9px;
  border-radius: 6px;
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
}

.gd-select {
  width: auto;
  min-width: 110px;
  padding: 5px 10px;
  font-size: var(--fs-sm);
  border-radius: 7px;
  background-color: var(--input-bg);
  color: var(--ink);
  border: 1px solid var(--line);
}

.gd-select option {
  background: var(--panel-solid);
  color: var(--ink);
}

.gd-policy-select {
  min-width: 195px;
}

.gd-saving {
  font-size: var(--fs-xs);
  color: var(--accent);
  white-space: nowrap;
}

.gd-selection {
  flex: 1 1 200px;
  overflow: hidden;
}

.gd-mode-pill {
  flex: 0 0 auto;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--fs-xs);
  font-weight: 600;
  white-space: nowrap;
}

.gd-mode-pill.auto {
  color: var(--ok);
  background: color-mix(in srgb, var(--ok) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--ok) 34%, transparent);
}

.gd-mode-pill.manual {
  color: var(--warn);
  background: color-mix(in srgb, var(--warn) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--warn) 36%, transparent);
}

.gd-sel-text {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.gd-sel-text b {
  color: var(--ink-3);
  font-weight: 600;
  margin-right: 3px;
}

.gd-sep {
  margin: 0 6px;
  color: var(--ink-3);
}

.gd-actions {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
}

.gd-clear-btn {
  padding: 5px 11px;
  font-size: var(--fs-sm);
  border-radius: 7px;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s, opacity 0.14s;
}

.gd-clear-btn.is-manual {
  background: color-mix(in srgb, var(--warn) 16%, transparent);
  border-color: color-mix(in srgb, var(--warn) 52%, transparent);
  color: var(--warn);
  font-weight: 600;
}

.gd-clear-btn.is-manual:hover:not(:disabled) {
  background: color-mix(in srgb, var(--warn) 24%, transparent);
  border-color: var(--warn);
}

.gd-clear-btn.is-subtle {
  padding: 4px 9px;
  font-size: var(--fs-xs);
  background: transparent;
  border-color: var(--line-soft);
  color: var(--ink-3);
  opacity: 0.78;
}

.gd-clear-btn.is-subtle:hover:not(:disabled) {
  opacity: 1;
  color: var(--ink-2);
  border-color: var(--line);
  background: var(--subtle-fill);
}

@media (max-width: 768px) {
  .probe-action-group {
    width: 100%;
  }

  .probe-proto-select {
    min-height: 38px;
    font-size: var(--fs-md);
  }

  .probe-action-group .probe-all-btn {
    flex: 1;
    min-height: 38px;
  }

  .ncb-row {
    padding: 10px 12px;
    gap: 10px;
  }

  .gd-segment {
    width: 100%;
    flex-wrap: wrap;
  }

  .gd-select,
  .gd-policy-select {
    flex: 1;
    min-width: 0;
    min-height: 38px;
    font-size: var(--fs-md);
  }

  .gd-actions {
    width: 100%;
    margin-left: 0;
  }

  .gd-clear-btn {
    width: 100%;
    min-height: 38px;
  }
}
.ncb-filter label { display:flex; align-items:center; gap:6px; color:var(--ink-2); font-size: var(--fs-sm); white-space:nowrap; }
.ncb-filter input[aria-label] { width:260px; max-width:100%; }
.ncb-filter select { width:auto; min-width:110px; }
.ncb-filter input[type=checkbox] { width:auto }
.content { min-height:100%; }
@media(max-width:650px) { .ncb-filter input[aria-label] { width:100% } }
.ncb-filter .grow { flex:1 }
.nmap :deep(a) { pointer-events:auto; z-index:8 }

.content {
  flex: 1;
  overflow: auto;
  padding: 16px 22px 40px;
  width: 100%;
  box-sizing: border-box;
}

.head-left {
  display: flex;
  flex-direction: column;
  gap: 0;
  min-width: 280px;
  flex: 1 1 420px;
  overflow: hidden;
}

.title-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

.active-out-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 9px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.04);
  border: 1px solid var(--line-soft);
  font-size: var(--fs-xs);
  font-family: var(--mono);
  color: var(--ink-2);
}

.active-out-chip .dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--gold);
  box-shadow: 0 0 6px rgba(217, 154, 56, 0.85);
}

.nodes-ticker-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 28px;
  padding: 0 11px;
  background: rgba(85, 107, 178, 0.08);
  border: 1px solid rgba(85, 107, 178, 0.2);
  border-radius: 999px;
  font-size: var(--fs-xs);
  font-family: var(--mono);
  color: var(--ink-2);
  overflow: hidden;
  cursor: pointer;
  user-select: none;
}

.nt-pin {
  flex: 0 0 auto;
  font-size: var(--fs-2xs);
  font-weight: 600;
  color: #9fb0ec;
  padding-right: 6px;
  border-right: 1px solid rgba(255, 255, 255, 0.08);
}

.nt-viewport {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  -webkit-mask-image: linear-gradient(90deg, transparent 0%, #000 3%, #000 97%, transparent 100%);
  mask-image: linear-gradient(90deg, transparent 0%, #000 3%, #000 97%, transparent 100%);
}

.nt-track {
  display: inline-flex;
  align-items: center;
  white-space: nowrap;
  will-change: transform;
  animation: nodesNoticeTicker 32s linear infinite;
}

.nodes-ticker-bar:hover .nt-track,
.nodes-ticker-bar.paused .nt-track {
  animation-play-state: paused;
}

@keyframes nodesNoticeTicker {
  0% {
    transform: translate3d(0, 0, 0);
  }
  100% {
    transform: translate3d(-50%, 0, 0);
  }
}

.nt-group {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  padding-right: 12px;
}

.nt-sep {
  font-style: normal;
  color: var(--line);
  opacity: 0.65;
}

.top-quota-pill {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  padding: 4px 12px 4px 8px;
  border-radius: 9px;
  background: rgba(20, 24, 28, 0.78);
  border: 1px solid var(--line-soft);
  cursor: pointer;
  transition: border-color 0.15s, background 0.15s;
}

.top-quota-pill:hover {
  border-color: rgba(116, 143, 232, 0.5);
  background: rgba(26, 31, 37, 0.9);
}

.tq-ring {
  position: relative;
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
}

.tq-ring svg {
  width: 100%;
  height: 100%;
  transform: rotate(-90deg);
  display: block;
}

.tq-track {
  stroke: rgba(255, 255, 255, 0.08);
}

.tq-pct {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  font-size: var(--fs-2xs);
  transform: scale(0.84);
  font-weight: 700;
  font-family: var(--mono);
  color: var(--ink);
}

.tq-meta {
  display: flex;
  flex-direction: column;
  gap: 1px;
  line-height: 1.2;
}

.tq-main {
  font-size: var(--fs-xs);
  font-weight: 600;
  font-family: var(--mono);
  color: var(--ink);
  white-space: nowrap;
}

.tq-sub {
  font-size: var(--fs-2xs);
  font-family: var(--mono);
  color: var(--ink-3);
  white-space: nowrap;
}

.host-pct {
  font-size: var(--fs-sm);
  font-weight: 600;
  font-family: var(--mono);
  color: var(--ink-2);
  opacity: 0.85;
}

.page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
  min-height: 36px;
  flex-wrap: wrap;
}

.page-title {
  font-size: var(--fs-xl);
  font-weight: 700;
  color: var(--ink);
  line-height: var(--lh-tight);
  letter-spacing: -0.01em;
}

.page-sub {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 2px;
  line-height: var(--lh-base);
  font-family: var(--sans);
}

.page-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.nlist {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

/* ---------- 节点行 ---------- */
.nrow {
  position: relative;
  height: 82px;
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  background: rgba(20, 24, 28, 0.55);
  overflow: hidden;
  transition: border-color 0.16s, box-shadow 0.16s;
}

.nrow.clickable {
  cursor: pointer;
}

.nrow:hover {
  border-color: var(--line);
  box-shadow: 0 2px 18px rgba(0, 0, 0, 0.34);
}

.active-pill {
  font-size: var(--fs-2xs);
  font-weight: 600;
  padding: 2px 7px;
  border-radius: 999px;
  background: rgba(82, 150, 101, 0.18);
  border: 1px solid rgba(82, 150, 101, 0.48);
  color: #96e0aa;
}

.nrow.home .active-pill {
  background: rgba(224, 168, 90, 0.16);
  border-color: rgba(224, 168, 90, 0.5);
  color: #f3c878;
}

.nrow.active {
  border-color: color-mix(in srgb, var(--accent) 60%, var(--line));
}

.nrow.active::before {
  content: '';
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  width: 2.5px;
  background: var(--accent);
  z-index: 5;
}

.nrow.home {
  border-color: color-mix(in srgb, #e0a85a 42%, transparent);
  background: rgba(20, 24, 28, 0.55);
}

.nrow.home:hover {
  border-color: color-mix(in srgb, #e0a85a 62%, transparent);
}

/* 地图 */
.nmap {
  position: absolute;
  left: 28%;
  top: 0;
  right: 0;
  bottom: 0;
  overflow: hidden;
  pointer-events: none;
  -webkit-mask-image: linear-gradient(90deg, transparent 0%, rgba(0, 0, 0, 0.35) 18%, #000 42%);
  mask-image: linear-gradient(90deg, transparent 0%, rgba(0, 0, 0, 0.35) 18%, #000 42%);
}

.nmap img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  opacity: 0.75;
  filter: invert(1) hue-rotate(180deg) brightness(0.42) contrast(1.1) saturate(0.12);
}

.nrow.home .nmap img {
  filter: invert(1) hue-rotate(180deg) brightness(0.62) contrast(0.92) saturate(0.5)
    sepia(0.6) hue-rotate(-12deg);
}

.pin {
  position: absolute;
  left: 50%;
  top: 50%;
  transform: translate(-50%, -50%);
  width: 10px;
  height: 10px;
}

.pin .halo {
  position: absolute;
  inset: -7px;
  border-radius: 50%;
  border: 1px solid rgba(85, 107, 178, 0.55);
  animation: pinPulse 2.6s ease-out infinite;
}

.nrow.active .pin .halo {
  border-color: rgba(85, 107, 178, 0.8);
}

.pin .core {
  position: absolute;
  inset: 0;
  border-radius: 50%;
  background: #93a6e0;
  box-shadow: 0 0 10px rgba(147, 166, 224, 0.9);
}

@keyframes pinPulse {
  0% { transform: scale(0.7); opacity: 0.9; }
  70% { transform: scale(1.6); opacity: 0; }
  100% { opacity: 0; }
}

.veil {
  position: absolute;
  inset: 0;
  z-index: 2;
  pointer-events: none;
  background: linear-gradient(
    90deg,
    rgba(14, 17, 19, 0.96) 0%,
    rgba(14, 17, 19, 0.86) 24%,
    rgba(14, 17, 19, 0.38) 46%,
    rgba(14, 17, 19, 0.32) 68%,
    rgba(14, 17, 19, 0.65) 88%,
    rgba(14, 17, 19, 0.78) 100%
  );
}

/* 内容 */
.nbody {
  position: relative;
  z-index: 4;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 0 14px;
}

.left {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 240px;
  flex: 1 1 300px;
}

.mid-route {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 5px 10px;
  border-radius: 7px;
  background: rgba(14, 17, 19, 0.54);
  backdrop-filter: blur(4px);
  -webkit-backdrop-filter: blur(4px);
  border: 1px solid rgba(255, 255, 255, 0.07);
  flex: 0 1 auto;
}

.mr-item {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.mr-k {
  font-size: var(--fs-2xs);
  letter-spacing: 0.03em;
  color: var(--ink-3);
  text-transform: uppercase;
  line-height: 1.2;
}

.mr-v {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  white-space: nowrap;
}

.mr-v.mono,
.mr-sub.mono {
  font-family: var(--mono);
}

.mr-badge {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  font-weight: 600;
  color: #a9b8f0;
  padding: 1px 6px;
  border-radius: 4px;
  background: rgba(92, 116, 199, 0.14);
  border: 1px solid rgba(92, 116, 199, 0.3);
}

.nrow.home .mr-badge {
  color: #f0c274;
  background: rgba(224, 168, 90, 0.14);
  border-color: rgba(224, 168, 90, 0.32);
}

.mr-sub {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
}

.mr-sep {
  width: 1px;
  height: 20px;
  background: var(--line-soft);
}

.hostrow {
  display: flex;
  align-items: center;
  gap: 7px;
}

.flag {
  font-size: var(--fs-lg);
  line-height: 1;
}

.host {
  font-size: var(--fs-md);
  font-weight: 600;
  line-height: var(--lh-tight);
  color: var(--ink);
  letter-spacing: -0.01em;
}

.loc-dot {
  color: var(--ink-3);
  opacity: 0.55;
}

.acts .row-sec-act {
  opacity: 0.7;
  transition: opacity 0.14s;
}

.nrow:hover .acts .row-sec-act,
.nrow:focus-within .acts .row-sec-act {
  opacity: 1;
}

.ni-map-box {
  position: relative;
  height: 150px;
  border-radius: 10px;
  overflow: hidden;
  border: 1px solid var(--line-soft);
}

.ni-kv-group {
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  background: var(--card-bg);
  overflow: hidden;
}

.ni-kv-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 14px;
  font-size: var(--fs-sm);
  border-top: 1px solid var(--line-soft);
}

.ni-kv-row:first-child {
  border-top: none;
}

.ni-kv-row span {
  color: var(--ink-3);
}

.ni-kv-row strong {
  color: var(--ink);
  text-align: right;
  word-break: break-all;
}

.ni-badges {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.ni-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.nrow.home .host {
  color: #e8b86d;
}

.locrow {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.loc {
  font-size: var(--fs-xs);
  color: var(--ink-2);
}

.nname {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  font-weight: 600;
  letter-spacing: 0.02em;
}

.tag {
  font-size: var(--fs-2xs);
  padding: 1px 6px;
  border-radius: 4px;
  border: 1px solid var(--line);
  color: var(--ink-3);
  background: rgba(14, 17, 19, 0.6);
}

.tag.gold {
  color: #e8b86d;
  border-color: color-mix(in srgb, #e0a85a 45%, transparent);
  background: color-mix(in srgb, #e0a85a 10%, transparent);
}

.note {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  font-family: var(--mono);
  opacity: 0.88;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 520px;
}

.note-dim {
  opacity: 0.5;
}

.right {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 0 0 auto;
  padding: 6px 8px 6px 12px;
  position: relative;
  z-index: 5;
  /* 地图会铺到右侧，给数据区加一层渐隐底衬，避免文字压在地图街道上 */
  background: linear-gradient(90deg, rgba(14, 17, 19, 0) 0%, rgba(14, 17, 19, 0.82) 22%, rgba(14, 17, 19, 0.92) 100%);
  border-radius: 8px;
}

.proto {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-2xs);
  font-family: var(--mono);
  padding: 2px 7px;
  border-radius: 5px;
  border: 1px solid var(--line);
  background: rgba(14, 17, 19, 0.72);
  color: var(--ink-3);
  white-space: nowrap;
}

.proto b {
  color: #9aa7e8;
  font-weight: 600;
}

.proto em {
  font-style: normal;
  opacity: 0.7;
}

.rfigs {
  display: flex;
  gap: 14px;
}

.fig {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 48px;
}

.rfigs > .fig:first-child {
  min-width: 84px;
}

.fig .k {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  line-height: var(--lh-tight);
}

.fig .v {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
  font-variant-numeric: tabular-nums;
}

.fig .v.small {
  font-size: var(--fs-xs);
  font-weight: 500;
}

.fig .v.ok {
  color: var(--ok);
}

.fig .v.warn {
  color: var(--warn);
}

.fig .v.bad {
  color: var(--bad);
}

.fig .u {
  font-size: var(--fs-2xs);
  margin-left: 1px;
  opacity: 0.65;
}

.fig .k.ago {
  font-size: var(--fs-2xs);
  opacity: 0.65;
  margin-top: 1px;
}

/* 流量配额：整合在 rfigs 内，统一对齐 */
.fig.quota-fig {
  min-width: 82px;
}

.v-quota {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  margin-top: 1px;
  height: 20px;
}

.v-quota .q-dial {
  position: relative;
  width: 20px;
  height: 20px;
  flex: 0 0 auto;
}

.v-quota .q-dial svg {
  transform: rotate(-90deg);
  display: block;
  width: 100%;
  height: 100%;
}

.v-quota .q-dial .track {
  stroke: var(--line-soft);
}

.v-quota .q-dial .pct {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  font-size: var(--fs-2xs);
  transform: scale(0.76);
  font-weight: 600;
  color: var(--ink-3);
  font-variant-numeric: tabular-nums;
}

.v-quota .q-val {
  font-size: var(--fs-xs);
  font-weight: 500;
  color: var(--ink-3);
  white-space: nowrap;
}

/* 电源开关 */
.acts {
  display: flex;
  align-items: center;
  gap: 6px;
}

.swbtn {
  position: relative;
  width: 32px;
  height: 32px;
  border-radius: 50%;
  padding: 0;
  cursor: pointer;
  display: grid;
  place-items: center;
  color: var(--ink-3);
  background: transparent;
  border: none;
}

.swbtn::before {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: 50%;
  border: 1px solid var(--line);
  transition: border-color 0.16s, background 0.16s;
}

.swbtn:hover:not(:disabled) {
  color: var(--ink);
}

.swbtn:hover:not(:disabled)::before {
  border-color: color-mix(in srgb, var(--accent) 50%, transparent);
}

.swbtn:disabled {
  cursor: default;
}

.swring {
  position: absolute;
  inset: 0;
  width: 32px;
  height: 32px;
  transform: rotate(-90deg);
}

.swring-bg {
  fill: none;
  stroke: transparent;
  stroke-width: 1.5;
}

.swring-fg {
  fill: none;
  stroke: var(--accent);
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-dasharray: 100.53;
  stroke-dashoffset: 100.53;
  transition: stroke-dashoffset 0.16s cubic-bezier(0.16, 1, 0.3, 1);
}

.swbtn-ico {
  position: relative;
  width: 14px;
  height: 14px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
}

.swbtn.on {
  color: var(--accent);
}

.swbtn.on::before {
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  border-color: transparent;
}

.swbtn.on .swring-fg {
  stroke-dashoffset: 0;
}

.nrow.home .swbtn.on {
  color: #e8b86d;
}

.nrow.home .swring-fg {
  stroke: #e8b86d;
}

.probe-mini {
  padding: 4px 8px;
  font-size: var(--fs-xs);
  border-radius: 6px;
  opacity: 0.55;
  background: rgba(14, 17, 19, 0.7);
  color: var(--ink-3);
}

.nrow:hover .probe-mini {
  opacity: 1;
}

.probe-mini:hover:not(:disabled) {
  border-color: var(--accent);
  color: #93a6e0;
}

.del {
  padding: 4px 8px;
  font-size: var(--fs-xs);
  border-radius: 6px;
  opacity: 0.55;
  background: rgba(14, 17, 19, 0.7);
}

.nrow:hover .del {
  opacity: 1;
}

.del:hover:not(:disabled) {
  border-color: var(--bad);
  color: var(--bad);
}

.edit-btn {
  padding: 4px 8px;
  font-size: var(--fs-xs);
  border-radius: 6px;
  opacity: 0.55;
  background: rgba(14, 17, 19, 0.7);
  color: var(--ink-2);
}

.nrow:hover .edit-btn {
  opacity: 1;
}

.edit-btn:hover:not(:disabled) {
  border-color: var(--accent);
  color: #a8b9f0;
}

.modal-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.75);
  backdrop-filter: blur(4px);
  z-index: 1000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
}

.modal-card {
  width: 100%;
  max-width: 520px;
  background: #15191e;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 12px;
  padding: 22px;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.7);
}

.field-lbl {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-bottom: 5px;
}

.btn-cancel {
  background: transparent;
  border: 1px solid var(--line);
  color: var(--ink-2);
  border-radius: 6px;
  padding: 7px 14px;
  font-size: var(--fs-base);
  cursor: pointer;
}

.btn-cancel:hover {
  background: rgba(255, 255, 255, 0.05);
  color: var(--ink);
}

/* 窄屏 */
@media (max-width: 1280px) {
  .mid-route {
    display: none;
  }
}

@media (max-width: 1180px) and (min-width: 769px) {
  .rfigs {
    display: none;
  }
}
</style>
<style scoped src="../nodes-prototype.css"></style>
<style scoped>
.content { --series-7:#8572d4 }
.rfigs {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 5px 12px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--surface) 74%, transparent);
  backdrop-filter: blur(3px) saturate(.6);
  border: 1px solid var(--line-soft);
}
.fig { display: flex; flex-direction: column; justify-content: center; min-width: 48px; }
.fig + .fig { padding-left: 12px; border-left: 1px solid var(--line-soft); }
.fig .k { font-size: var(--fs-2xs); letter-spacing: .03em; color: var(--ink-3); text-transform: uppercase; line-height: var(--lh-tight); }
.fig .v { font-size: var(--fs-base); font-weight: 600; color: var(--ink-2); line-height: 1.25; margin-top: 1px; }
.fig .v.small { font-size: var(--fs-xs); font-weight: 500; }
.fig.quota-fig { min-width: 78px; }

html.compact .nlist { gap: 6px; }
html.compact .nrow { height: 74px; }
html.compact .nbody { padding: 0 12px; }
.veil { background:linear-gradient(90deg,rgba(14,17,19,.96) 0%,rgba(14,17,19,.84) 24%,rgba(14,17,19,.34) 46%,rgba(14,17,19,.28) 68%,rgba(14,17,19,.52) 86%,rgba(14,17,19,.22) 100%) }
.nrow.home { background:linear-gradient(90deg,color-mix(in srgb,#e0a85a 9%,var(--surface)),var(--surface) 62%) }
.acts .swbtn { padding:0; background:transparent; border:0 }

/* ---------- Daytime / Light Mode (html[data-theme="light"]) ---------- */
html[data-theme="light"] .content {
  --series-7: #6d28d9;
}

html[data-theme="light"] .active-out-chip {
  background: var(--card-bg);
  border-color: var(--line-soft);
  color: var(--ink-2);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .active-out-chip strong {
  color: var(--ink);
}

html[data-theme="light"] .active-out-chip .dot {
  box-shadow: 0 0 0 3px rgba(201, 133, 0, 0.18);
}

html[data-theme="light"] .nodes-ticker-bar {
  background: color-mix(in srgb, var(--accent) 6%, var(--card-bg));
  border-color: rgba(42, 109, 244, 0.22);
  color: var(--ink-2);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .nt-pin {
  color: #1d58d8;
  border-right-color: var(--line-soft);
}

html[data-theme="light"] .top-quota-pill {
  background: var(--card-bg);
  border-color: var(--line);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .top-quota-pill:hover {
  background: var(--btn-hover);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

html[data-theme="light"] .tq-track,
html[data-theme="light"] .v-quota .q-dial .track {
  stroke: rgba(15, 23, 42, 0.09);
}

html[data-theme="light"] .tq-fill[stroke="#748fe8"],
html[data-theme="light"] .q-dial circle[stroke="#748fe8"],
html[data-theme="light"] .q-dial circle[stroke="#5c74c7"] {
  stroke: #1d58d8;
}

html[data-theme="light"] .tq-fill[stroke="#d99a38"],
html[data-theme="light"] .q-dial circle[stroke="#d99a38"] {
  stroke: #c98500;
}

html[data-theme="light"] .tq-fill[stroke="#df6e44"],
html[data-theme="light"] .q-dial circle[stroke="#df6e44"] {
  stroke: #ea580c;
}

html[data-theme="light"] .nodes-control-bar {
  background: var(--card-bg);
  border-color: var(--line-soft);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .ncb-filter.has-divider {
  background: var(--sunk);
}

html[data-theme="light"] .ncb-filter input[type="checkbox"] {
  accent-color: var(--accent);
}

html[data-theme="light"] .nrow {
  background: var(--card-bg);
  border-color: var(--line-soft);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .nrow:hover {
  border-color: var(--line);
  box-shadow: 0 6px 20px rgba(15, 23, 42, 0.08), 0 1px 3px rgba(15, 23, 42, 0.04);
}

html[data-theme="light"] .nrow.active {
  border-color: color-mix(in srgb, var(--accent) 58%, var(--line));
}

html[data-theme="light"] .nrow.home {
  background: linear-gradient(90deg, rgba(217, 154, 56, 0.07) 0%, #ffffff 60%);
  border-color: rgba(201, 133, 0, 0.34);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .nrow.home:hover {
  border-color: rgba(201, 133, 0, 0.56);
  box-shadow: 0 6px 20px rgba(180, 83, 9, 0.08), 0 1px 3px rgba(15, 23, 42, 0.04);
}

html[data-theme="light"] .active-pill {
  background: rgba(28, 166, 100, 0.1);
  border-color: rgba(28, 166, 100, 0.38);
  color: #15803d;
}

html[data-theme="light"] .nrow.home .active-pill {
  background: rgba(212, 136, 6, 0.1);
  border-color: rgba(212, 136, 6, 0.42);
  color: #b45309;
}

html[data-theme="light"] .nmap img,
html[data-theme="light"] .nrow .nmap :deep(.geo-map img) {
  opacity: 0.92;
  filter: brightness(1.02) contrast(0.88) saturate(0.28);
  transition: filter 0.2s ease, opacity 0.2s ease;
}

html[data-theme="light"] .nrow:hover .nmap img,
html[data-theme="light"] .nrow:hover .nmap :deep(.geo-map img) {
  opacity: 0.98;
  filter: brightness(1) contrast(0.94) saturate(0.42);
}

html[data-theme="light"] .nrow.home .nmap img,
html[data-theme="light"] .nrow.home .nmap :deep(.geo-map img) {
  opacity: 0.92;
  filter: brightness(1.02) contrast(0.88) saturate(0.34) sepia(0.16);
}

html[data-theme="light"] .nrow.home:hover .nmap img,
html[data-theme="light"] .nrow.home:hover .nmap :deep(.geo-map img) {
  opacity: 0.98;
  filter: brightness(1) contrast(0.94) saturate(0.46) sepia(0.2);
}

html[data-theme="light"] .nrow .nmap :deep(.map-pin) {
  border-color: #ffffff;
  box-shadow: 0 0 0 7px var(--accent-wash), 0 1px 3px rgba(15, 23, 42, 0.25);
}

html[data-theme="light"] .pin .halo {
  border-color: rgba(42, 109, 244, 0.45);
}

html[data-theme="light"] .nrow.active .pin .halo {
  border-color: rgba(42, 109, 244, 0.72);
}

html[data-theme="light"] .pin .core {
  background: #1d58d8;
  box-shadow: 0 0 0 2px #ffffff, 0 1px 4px rgba(29, 88, 216, 0.45);
}

html[data-theme="light"] .veil {
  background: linear-gradient(
    90deg,
    rgba(255, 255, 255, 0.97) 0%,
    rgba(255, 255, 255, 0.90) 26%,
    rgba(255, 255, 255, 0.46) 52%,
    rgba(255, 255, 255, 0.28) 72%,
    rgba(255, 255, 255, 0.54) 88%,
    rgba(255, 255, 255, 0.32) 100%
  );
}

html[data-theme="light"] .nrow.home .veil {
  background: linear-gradient(
    90deg,
    rgba(255, 252, 245, 0.97) 0%,
    rgba(255, 253, 249, 0.90) 26%,
    rgba(255, 255, 255, 0.46) 52%,
    rgba(255, 255, 255, 0.28) 72%,
    rgba(255, 255, 255, 0.54) 88%,
    rgba(255, 255, 255, 0.32) 100%
  );
}

html[data-theme="light"] .mid-route {
  background: rgba(255, 255, 255, 0.86);
  border-color: rgba(15, 23, 42, 0.09);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.04);
}

html[data-theme="light"] .mr-badge {
  color: #1d58d8;
  background: rgba(42, 109, 244, 0.09);
  border-color: rgba(42, 109, 244, 0.28);
}

html[data-theme="light"] .nrow.home .mr-badge {
  color: #b45309;
  background: rgba(212, 136, 6, 0.1);
  border-color: rgba(212, 136, 6, 0.34);
}

html[data-theme="light"] .host {
  color: var(--ink);
  text-shadow: 0 1px 4px rgba(255, 255, 255, 0.92);
}

html[data-theme="light"] .nrow.home .host {
  color: #b45309;
}

html[data-theme="light"] .tag {
  background: #f4f6f9;
  border-color: rgba(15, 23, 42, 0.09);
  color: var(--ink-2);
}

html[data-theme="light"] .tag.gold {
  color: #b45309;
  background: rgba(212, 136, 6, 0.1);
  border-color: rgba(212, 136, 6, 0.36);
}

html[data-theme="light"] .note {
  color: var(--ink-3);
  opacity: 0.95;
}

html[data-theme="light"] .right {
  background: linear-gradient(
    90deg,
    rgba(255, 255, 255, 0) 0%,
    rgba(255, 255, 255, 0.86) 22%,
    rgba(255, 255, 255, 0.95) 100%
  );
}

html[data-theme="light"] .proto {
  background: rgba(255, 255, 255, 0.86);
  border-color: rgba(15, 23, 42, 0.09);
  color: var(--ink-2);
}

html[data-theme="light"] .proto b {
  color: #1d58d8;
}

html[data-theme="light"] .proto em {
  color: var(--ink-3);
  opacity: 0.85;
}

html[data-theme="light"] .rfigs {
  background: rgba(255, 255, 255, 0.86);
  border-color: rgba(15, 23, 42, 0.09);
  backdrop-filter: blur(4px);
  -webkit-backdrop-filter: blur(4px);
}

html[data-theme="light"] .fig + .fig {
  border-left-color: var(--line-soft);
}

html[data-theme="light"] .fig .v {
  color: var(--ink);
}

html[data-theme="light"] .fig .v.small {
  color: var(--ink-2);
}

html[data-theme="light"] .fig .v.ok {
  color: #15803d;
}

html[data-theme="light"] .fig .v.warn {
  color: #b45309;
}

html[data-theme="light"] .fig .v.bad {
  color: #dc2626;
}

html[data-theme="light"] .fig .k.ago {
  opacity: 0.78;
}

html[data-theme="light"] .v-quota .q-dial .pct,
html[data-theme="light"] .v-quota .q-val {
  color: var(--ink-2);
}

html[data-theme="light"] .swbtn::before {
  background: rgba(255, 255, 255, 0.88);
  border-color: rgba(15, 23, 42, 0.14);
}

html[data-theme="light"] .swbtn.on::before {
  background: rgba(42, 109, 244, 0.1);
  border-color: transparent;
}

html[data-theme="light"] .nrow.home .swbtn.on {
  color: #b45309;
}

html[data-theme="light"] .nrow.home .swbtn.on::before {
  background: rgba(212, 136, 6, 0.12);
}

html[data-theme="light"] .nrow.home .swring-fg {
  stroke: #b45309;
}

html[data-theme="light"] .probe-mini,
html[data-theme="light"] .del,
html[data-theme="light"] .edit-btn {
  background: rgba(255, 255, 255, 0.88);
  border-color: rgba(15, 23, 42, 0.11);
  color: var(--ink-2);
  opacity: 0.85;
}

html[data-theme="light"] .nrow:hover .probe-mini,
html[data-theme="light"] .nrow:hover .del,
html[data-theme="light"] .nrow:hover .edit-btn {
  opacity: 1;
}

html[data-theme="light"] .probe-mini:hover:not(:disabled),
html[data-theme="light"] .edit-btn:hover:not(:disabled) {
  background: rgba(42, 109, 244, 0.08);
  border-color: var(--accent);
  color: #1d58d8;
}

html[data-theme="light"] .del:hover:not(:disabled) {
  background: rgba(220, 38, 38, 0.07);
  border-color: #dc2626;
  color: #dc2626;
}

html[data-theme="light"] .modal-backdrop {
  background: var(--modal-mask);
}

html[data-theme="light"] .modal-card {
  background: var(--panel-solid);
  border-color: var(--line-soft);
  box-shadow: var(--shadow-elevated);
}

html[data-theme="light"] .field-lbl {
  color: var(--ink-2);
}

html[data-theme="light"] .btn-cancel {
  background: var(--btn-bg);
  border-color: var(--line);
  color: var(--ink-2);
}

html[data-theme="light"] .btn-cancel:hover {
  background: var(--btn-hover);
  color: var(--ink);
}

/* ---------- Mobile Responsive (<= 768px) ---------- */
@media (max-width: 768px) {
  .content {
    padding: 14px 14px calc(76px + env(safe-area-inset-bottom));
    overflow-x: clip;
  }

  .page-head {
    flex-direction: column;
    align-items: stretch;
    gap: 12px;
    margin-bottom: 14px;
  }

  .head-left {
    min-width: 0;
    width: 100%;
    flex: 0 0 auto;
  }

  .title-row {
    flex-wrap: wrap;
    gap: 8px;
  }

  .page-actions {
    width: 100%;
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
  }

  .top-quota-pill {
    grid-column: 1 / -1;
    width: 100%;
    padding: 8px 12px;
    justify-content: flex-start;
  }

  .page-actions button {
    width: 100%;
    min-height: 40px;
    padding: 8px 10px;
    font-size: var(--fs-sm);
    white-space: nowrap;
  }

  .ncb-filter input[aria-label] {
    width: 100%;
    flex: 1 0 100%;
    min-height: 40px;
    font-size: var(--fs-lg);
  }

  .ncb-filter .grow {
    display: none;
  }

  .ncb-filter label {
    min-height: 36px;
    font-size: var(--fs-sm);
  }

  .ncb-filter select {
    min-height: 38px;
    font-size: 16px;
    padding: 5px 10px;
  }

  .ncb-filter > .mute {
    margin-left: auto;
    font-size: var(--fs-sm);
  }

  .nlist {
    gap: 10px;
  }

  .nrow {
    height: auto;
    min-height: 0;
  }

  .nmap {
    left: 0;
    right: 0;
    opacity: 0.34;
    -webkit-mask-image: linear-gradient(180deg, rgba(0, 0, 0, 0.45) 0%, rgba(0, 0, 0, 0.25) 100%);
    mask-image: linear-gradient(180deg, rgba(0, 0, 0, 0.45) 0%, rgba(0, 0, 0, 0.25) 100%);
  }

  .veil {
    background: linear-gradient(
      180deg,
      rgba(14, 17, 19, 0.88) 0%,
      rgba(14, 17, 19, 0.80) 52%,
      rgba(14, 17, 19, 0.92) 100%
    );
  }

  html[data-theme="light"] .veil,
  html[data-theme="light"] .nrow.home .veil {
    background: linear-gradient(
      180deg,
      rgba(255, 255, 255, 0.92) 0%,
      rgba(255, 255, 255, 0.84) 52%,
      rgba(255, 255, 255, 0.95) 100%
    );
  }

  .nbody {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    padding: 12px 13px;
  }

  .left {
    min-width: 0;
    width: 100%;
    flex: 0 0 auto;
    gap: 5px;
  }

  .hostrow {
    flex-wrap: wrap;
    gap: 6px;
  }

  .host {
    font-size: var(--fs-md);
    word-break: break-word;
  }

  .locrow {
    gap: 5px;
  }

  .note {
    max-width: 100%;
    white-space: normal;
    word-break: break-all;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
  }

  .right,
  html[data-theme="light"] .right {
    width: 100%;
    padding: 10px 0 0;
    border-top: 1px solid var(--line-soft);
    background: transparent;
    border-radius: 0;
    flex-direction: column;
    align-items: stretch;
    gap: 9px;
  }

  .proto {
    align-self: flex-start;
    max-width: 100%;
    flex-wrap: wrap;
    white-space: normal;
  }

  .rfigs {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 8px;
    padding: 8px 10px;
    width: 100%;
  }

  .fig,
  .rfigs > .fig:first-child,
  .fig.quota-fig {
    min-width: 0;
  }

  .fig + .fig {
    padding-left: 8px;
  }

  .fig .v {
    font-size: var(--fs-base);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .fig .k.ago {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .v-quota {
    min-width: 0;
  }

  .v-quota .q-val {
    font-size: var(--fs-xs);
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .acts {
    width: 100%;
    flex-wrap: wrap;
    justify-content: flex-start;
    gap: 8px;
  }

  .swbtn {
    width: 40px;
    height: 40px;
    flex: 0 0 40px;
  }

  .swring {
    width: 40px;
    height: 40px;
  }

  .probe-mini,
  .edit-btn,
  .del,
  html[data-theme="light"] .probe-mini,
  html[data-theme="light"] .edit-btn,
  html[data-theme="light"] .del {
    opacity: 1;
    min-height: 38px;
    padding: 6px 12px;
    font-size: var(--fs-sm);
    flex: 1 1 auto;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .modal-backdrop {
    align-items: flex-end;
    padding: calc(16px + env(safe-area-inset-top)) 10px calc(12px + env(safe-area-inset-bottom));
  }

  .modal-card {
    max-width: 100%;
    width: 100%;
    max-height: calc(100dvh - 32px - env(safe-area-inset-top) - env(safe-area-inset-bottom));
    overflow-y: auto;
    -webkit-overflow-scrolling: touch;
    border-radius: 16px;
    padding: 18px 16px calc(18px + env(safe-area-inset-bottom));
  }

  .modal-card textarea {
    font-size: 16px !important;
  }

  .modal-card .row button {
    flex: 1;
    min-height: 42px;
  }
}

@media (max-width: 400px) {
  .rfigs {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .rfigs > .fig:nth-child(3) {
    grid-column: 1 / -1;
    border-left: none;
    padding-left: 0;
    padding-top: 6px;
    border-top: 1px solid var(--line-soft);
    flex-direction: row;
    align-items: center;
    justify-content: space-between;
  }
}

/* ---------- 订阅管理按钮与滑出抽屉 ---------- */
.sub-mgr-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.sub-mgr-btn.active {
  border-color: var(--accent);
  background: var(--accent-wash);
  color: var(--ink);
}

.sub-mgr-count {
  font-size: var(--fs-xs);
  padding: 0 6px;
  border-radius: 999px;
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  color: var(--ink-2);
  line-height: 1.5;
}

.sub-drawer-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(8, 10, 12, 0.56);
  backdrop-filter: blur(2px);
  z-index: 940;
}

.st-drawer.hp-drawer.sub-drawer {
  position: fixed;
  top: 12px;
  right: 12px;
  bottom: 12px;
  width: 480px;
  max-width: calc(100vw - 24px);
  z-index: 950;
  display: flex;
  flex-direction: column;
  background: var(--panel-solid);
  border: 1px solid var(--line-soft);
  border-radius: 14px;
  box-shadow: var(--shadow-elevated);
  overflow: hidden;
}

.st-drawer-head {
  position: sticky;
  top: 0;
  z-index: 2;
  flex: 0 0 auto;
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 18px;
  border-bottom: 1px solid var(--line-soft);
  background: var(--panel-solid);
}

.st-drawer-head-main {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.dr-kicker {
  font-size: var(--fs-2xs);
  color: var(--accent);
  letter-spacing: 0.06em;
  text-transform: uppercase;
  font-weight: 650;
  line-height: 1.2;
}

.st-drawer-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.st-drawer-head h2 {
  margin: 0;
  font-size: var(--fs-lg);
  font-weight: 700;
  color: var(--ink);
  line-height: 1.3;
}

.st-drawer-sub {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  line-height: 1.45;
}

.st-drawer-close {
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  padding: 0;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: var(--btn-bg);
  color: var(--ink-2);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background 0.14s ease, color 0.14s ease, border-color 0.14s ease;
}

.st-drawer-close svg {
  width: 14px;
  height: 14px;
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  stroke-linecap: round;
  stroke-linejoin: round;
  display: block;
}

.st-drawer-close:hover {
  background: var(--btn-hover);
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

.st-drawer-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 16px 18px 36px;
  font-size: var(--fs-base);
  line-height: 1.5;
  background: var(--ground);
  -webkit-overflow-scrolling: touch;
}

.st-drawer-body::-webkit-scrollbar {
  width: 6px;
}

.st-drawer-body::-webkit-scrollbar-thumb {
  background: var(--line);
  border-radius: 99px;
}

.st-drawer-body .st-col {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.st-drawer-body .st-card {
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  box-shadow: var(--card-shadow);
}

.st-drawer-body .st-card.mistgate-card {
  border-color: color-mix(in srgb, var(--accent) 38%, var(--line-soft));
}

.st-drawer-body .st-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  padding: 0 0 10px;
  border-bottom: 1px solid var(--line-soft);
  flex-wrap: wrap;
}

.st-drawer-body .st-card-head h2 {
  margin: 0;
  font-size: var(--fs-base);
  font-weight: 600;
  line-height: 1.35;
  color: var(--ink);
}

.st-drawer-body .st-card-head p {
  margin: 3px 0 0;
  font-size: var(--fs-sm);
  line-height: 1.5;
  color: var(--ink-3);
}

.st-chip {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 24px;
  padding: 2px 9px;
  font-size: var(--fs-xs);
  line-height: 1.2;
  border-radius: 999px;
  border: 1px solid var(--line);
  color: var(--ink-3);
}

.st-chip.warn {
  color: #f3c878;
  border-color: rgba(224, 168, 90, 0.5);
  background: rgba(224, 168, 90, 0.1);
}

.st-chip.ok-chip {
  color: #9be4b0;
  border-color: rgba(82, 150, 101, 0.48);
  background: rgba(82, 150, 101, 0.12);
}

.st-chip.bad-chip {
  color: var(--bad);
  border-color: color-mix(in srgb, var(--bad) 45%, transparent);
  background: color-mix(in srgb, var(--bad) 12%, transparent);
}

html[data-theme="light"] .st-chip.warn {
  color: #b45309;
  border-color: rgba(212, 136, 6, 0.42);
  background: rgba(212, 136, 6, 0.1);
}

html[data-theme="light"] .st-chip.ok-chip {
  color: #15803d;
  border-color: rgba(28, 166, 100, 0.4);
  background: rgba(28, 166, 100, 0.1);
}

.mg-summary {
  margin: 12px 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mg-summary-top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.mg-badges {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.mg-proto-badge {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  padding: 2px 8px;
  border-radius: 6px;
  font-weight: 600;
  border: 1px solid var(--line);
}

.mg-proto-badge.vless {
  color: #93a6e0;
  border-color: rgba(85, 107, 178, 0.45);
  background: rgba(85, 107, 178, 0.14);
}

.mg-proto-badge.hy2 {
  color: #f3c878;
  border-color: rgba(217, 154, 56, 0.45);
  background: rgba(217, 154, 56, 0.12);
}

.mg-proto-badge.vmess {
  color: #9be4b0;
  border-color: rgba(82, 150, 101, 0.45);
  background: rgba(82, 150, 101, 0.12);
}

html[data-theme="light"] .mg-proto-badge.vless {
  color: #1d58d8;
  border-color: rgba(42, 109, 244, 0.36);
  background: rgba(42, 109, 244, 0.08);
}

html[data-theme="light"] .mg-proto-badge.hy2 {
  color: #b45309;
  border-color: rgba(201, 133, 0, 0.38);
  background: rgba(201, 133, 0, 0.09);
}

html[data-theme="light"] .mg-proto-badge.vmess {
  color: #15803d;
  border-color: rgba(28, 166, 100, 0.38);
  background: rgba(28, 166, 100, 0.09);
}

.mg-quota {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.mg-quota-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  flex-wrap: wrap;
}

.mg-quota-nodes {
  color: var(--ink-3);
}

.mg-quota-empty {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  line-height: 1.5;
}

.mg-bar {
  height: 6px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.07);
  overflow: hidden;
}

html[data-theme="light"] .mg-bar {
  background: rgba(15, 23, 42, 0.08);
}

.mg-bar-fill {
  height: 100%;
  border-radius: 999px;
  background: linear-gradient(90deg, var(--accent), var(--ok));
  transition: width 0.25s ease;
}

.mg-pulled-nodes {
  margin-top: 2px;
  padding-top: 10px;
  border-top: 1px dashed var(--line);
  display: flex;
  flex-direction: column;
  gap: 7px;
  font-size: var(--fs-sm);
}

.mg-pulled-label {
  color: var(--ink-2);
  font-weight: 500;
}

.mg-pulled-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.mg-pulled-chip {
  padding: 3px 8px;
  border-radius: 5px;
  background: color-mix(in srgb, var(--ok) 14%, transparent);
  color: var(--ok);
  font-size: var(--fs-xs);
}

.mg-placeholder-alert {
  padding: 8px 10px;
  border-radius: 7px;
  font-size: var(--fs-xs);
  color: #f3c878;
  background: rgba(224, 168, 90, 0.12);
  border: 1px solid rgba(224, 168, 90, 0.45);
}

html[data-theme="light"] .mg-placeholder-alert {
  color: #b45309;
  background: rgba(212, 136, 6, 0.1);
  border-color: rgba(212, 136, 6, 0.42);
}

.mg-quick-bar {
  padding: 10px 0 4px;
  border-top: 1px solid var(--line-soft);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.st-inline {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.mg-sync-time {
  flex: 1 0 100%;
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.mg-probe-box {
  margin-top: 2px;
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.mg-probe-box.ok {
  border-color: color-mix(in srgb, var(--ok) 35%, var(--line-soft));
  background: color-mix(in srgb, var(--ok) 6%, var(--subtle-fill));
}

.mg-probe-box.bad {
  border-color: color-mix(in srgb, var(--bad) 40%, var(--line-soft));
  background: color-mix(in srgb, var(--bad) 7%, var(--subtle-fill));
}

.mg-probe-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.mg-probe-meta {
  font-size: var(--fs-xs);
  color: var(--ink-2);
}

.mg-probe-close {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  cursor: pointer;
  font-size: var(--fs-md);
  line-height: 1;
  padding: 2px 5px;
  border-radius: 4px;
}

.mg-probe-close:hover {
  color: var(--ink);
  background: var(--subtle-fill);
}

.mg-probe-detail {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  line-height: 1.5;
  word-break: break-word;
}

.mg-probe-detail code {
  font-size: var(--fs-2xs);
  color: var(--ink-2);
  background: var(--badge-bg);
  padding: 1px 5px;
  border-radius: 4px;
}

.draft-message {
  font-size: var(--fs-sm);
  line-height: 1.45;
}

.ok-text {
  color: var(--ok);
}

.bad-text {
  color: #ff9b92;
}

html[data-theme="light"] .bad-text {
  color: var(--bad);
}

.st-prov-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.st-prov-head {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  font-weight: 600;
}

.st-prov-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 0;
  border-bottom: 1px solid var(--line-soft);
}

.st-prov-item:last-child {
  border-bottom: 0;
  padding-bottom: 0;
}

.st-prov-info {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
  flex-wrap: wrap;
}

.st-prov-meta {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--badge-bg);
}

.st-fold-section {
  display: flex;
  flex-direction: column;
}

.st-fold-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.st-fold-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1 1 200px;
}

.st-fold-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.st-fold-title {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
}

.st-fold-summary {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  line-height: 1.45;
}

.st-fold-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  padding: 4px 10px;
  font-size: var(--fs-sm);
  line-height: 1.4;
  border-radius: 7px;
  border: 1px solid var(--line);
  background: var(--btn-bg);
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
  flex: 0 0 auto;
}

.st-fold-chevron {
  width: 13px;
  height: 13px;
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  stroke-linecap: round;
  stroke-linejoin: round;
  transition: transform 0.18s ease;
  flex: 0 0 auto;
}

.st-fold-chevron.is-open {
  transform: rotate(180deg);
}

.st-fold-body {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--line-soft);
}

.mg-profile-title {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
}

.mg-announce {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 3px;
  line-height: 1.5;
}

.st-drawer-body .st-row {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
  padding: 11px 0;
  border-bottom: 1px solid var(--line-soft);
}

.st-drawer-body .st-row:last-of-type {
  border-bottom: 0;
}

.st-drawer-body .st-row:has(.sw) {
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.st-meta {
  flex: 1;
  min-width: 0;
}

.st-meta .t {
  font-size: var(--fs-base);
  font-weight: 550;
  color: var(--ink);
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.st-meta .t code,
.st-meta .d code {
  font-size: var(--fs-2xs);
  font-weight: 400;
  color: var(--ink-2);
  background: var(--subtle-fill);
  padding: 1px 5px;
  border-radius: 4px;
}

.st-meta .d {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 3px;
  line-height: 1.5;
}

.st-ctrl {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
}

.st-row:has(.sw) .st-ctrl {
  width: auto;
  flex: 0 0 auto;
  justify-content: flex-end;
}

.hwid-ctrl {
  display: flex;
  align-items: center;
  gap: 6px;
}

.hwid-input {
  flex: 1 1 auto;
  min-width: 0;
}

.st-input {
  width: 100%;
  box-sizing: border-box;
  padding: 7px 10px;
  font-size: var(--fs-sm);
  border-radius: 8px;
  background: var(--input-bg);
  border: 1px solid var(--line);
  color: var(--ink);
  font-family: var(--mono);
}

.st-btn {
  padding: 6px 12px;
  font-size: var(--fs-sm);
  line-height: 1.4;
  border-radius: 8px;
  min-height: 32px;
  border: 1px solid var(--line);
  background: var(--btn-bg);
  color: var(--ink-2);
  cursor: pointer;
}

.st-btn.sm {
  padding: 4px 10px;
  font-size: var(--fs-xs);
  min-height: 28px;
  border-radius: 6px;
  flex: 0 0 auto;
}

.st-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 600;
}

.st-btn.danger:hover:not(:disabled) {
  color: var(--bad);
  border-color: var(--bad);
}

.seg {
  display: inline-flex;
  padding: 3px;
  gap: 2px;
  border-radius: 9px;
  background: var(--input-bg);
  border: 1px solid var(--line-soft);
}

html[data-theme="light"] .seg {
  background: var(--sunk);
}

.seg button {
  padding: 5px 10px;
  font-size: var(--fs-sm);
  line-height: 1.3;
  min-height: 26px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: var(--ink-2);
  cursor: pointer;
}

.seg button.on {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
}

.sw {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  user-select: none;
  position: relative;
}

.sw input {
  position: absolute;
  opacity: 0;
  width: 0;
  height: 0;
}

.sw .track {
  position: relative;
  width: 38px;
  height: 21px;
  border-radius: 999px;
  background: var(--switch-track);
  transition: background 0.18s;
}

.sw .track::before {
  content: '';
  position: absolute;
  left: 3px;
  top: 3px;
  width: 15px;
  height: 15px;
  border-radius: 50%;
  background: #fff;
  transition: transform 0.18s;
}

.sw input:checked + .track {
  background: var(--accent);
}

.sw input:checked + .track::before {
  transform: translateX(17px);
}

.sw .lbl {
  font-size: var(--fs-sm);
  color: var(--ink-2);
  min-width: 24px;
}

.mg-config-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 0 2px;
  border-top: 1px dashed var(--line-soft);
}

.mg-config-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  line-height: 1.45;
}

.st-kv {
  display: flex;
  flex-direction: column;
  margin: 2px 0 0;
  padding: 0;
  width: 100%;
  min-width: 0;
}

.st-kv > div {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  width: 100%;
  min-width: 0;
  padding: 8px 0;
  border-bottom: 1px dashed var(--line-soft);
  font-size: var(--fs-sm);
  box-sizing: border-box;
}

.st-kv > div:last-child {
  border-bottom: 0;
  padding-bottom: 0;
}

.st-kv dt {
  margin: 0;
  padding: 0;
  color: var(--ink-3);
  flex: 0 0 auto;
  white-space: nowrap;
}

.st-kv dd {
  margin: 0;
  padding: 0 2px 0 0;
  flex: 1 1 auto;
  min-width: 0;
  color: var(--ink-2);
  text-align: right;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st-kv dd.strong {
  color: var(--ink);
  font-weight: 600;
}

.sub-drawer-slide-enter-active,
.sub-drawer-slide-leave-active {
  transition: transform 0.22s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.18s ease;
}

.sub-drawer-slide-enter-from,
.sub-drawer-slide-leave-to {
  transform: translateX(calc(100% + 16px));
  opacity: 0.4;
}

@media (max-width: 768px) {
  .st-drawer.hp-drawer.sub-drawer {
    top: 8px;
    right: 8px;
    bottom: 8px;
    left: 8px;
    width: auto;
    max-width: 100vw;
    border-radius: 12px;
  }

  .mg-quick-bar .st-inline .st-btn {
    flex: 1 1 auto;
    min-height: 38px;
  }

  .st-input {
    font-size: 16px;
    min-height: 40px;
  }
}

.empty-nodes-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 14px;
  padding: 11px 14px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--warn) 10%, var(--card-bg));
  border: 1px solid color-mix(in srgb, var(--warn) 44%, var(--line-soft));
  box-shadow: var(--card-shadow);
  color: var(--ink);
  font-size: var(--fs-sm);
}

.enb-body {
  display: flex;
  align-items: center;
  gap: 9px;
  flex: 1 1 300px;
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
</style>
