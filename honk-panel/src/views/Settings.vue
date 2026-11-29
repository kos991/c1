<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore, useDataStore } from '../store'
import { theme, setTheme, consoleTitle, setConsoleTitle, DEFAULT_CONSOLE_TITLE } from '../theme'
import * as api from '../api/honk'
import * as sysApi from '../api/sys'
import { getSysMetrics } from '../api/sys'
import { checkCoreUpdate, upgradeCore, fetchUiMeta, saveUiMeta } from '../api/updater'
import { readSettings, saveSettings, confirmOperation } from '../settings'
import { formatNodeDisplayName } from '../nodePresentation'
import TrafficFlowTopology from '../components/TrafficFlowTopology.vue'
import MosdnsEngineCard from '../components/MosdnsEngineCard.vue'
import UpgradeCenterDrawer from '../components/UpgradeCenterDrawer.vue'
import ClientTraceDrawer from '../components/ClientTraceDrawer.vue'
import NetbirdDrawer from '../components/NetbirdDrawer.vue'
import NetworkAddressCard from '../components/NetworkAddressCard.vue'
import { computeUpgradeSummary } from '../topologyModel'
import {
  readManagementDraft,
  saveManagementDraft,
  readMistgateConfig,
  saveMistgateConfig,
  normalizeMistgateSubscriptionUrl,
  parseSubscriptionUserinfo,
  isMistgatePlaceholderNode,
  providerTrafficToUserinfo,
  extractSubscriptionFromConfig,
  extractSubscriptionUrlFromConfig,
  mistgateFormatToUa,
} from '../management-draft'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const data = useDataStore()

const DEBUG_STORAGE_KEY = 'honk_debug_mode'
const DEBUG_ONLY_DRAWERS = new Set([
  'host',
  'general',
  'dns',
  'subscription',
  'diagnostics',
  'console',
])

function readInitialDebugMode() {
  if (route.query?.debug === '1') {
    try { sessionStorage.setItem(DEBUG_STORAGE_KEY, '1') } catch {}
    return true
  }
  try { return sessionStorage.getItem(DEBUG_STORAGE_KEY) === '1' } catch { return false }
}

const debugMode = ref(readInitialDebugMode())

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
    if (!debugMode.value && DEBUG_ONLY_DRAWERS.has(activeDrawer.value)) {
      activeDrawer.value = ''
    }
    notify(debugMode.value ? '已解锁高级调试模式' : '已退出高级调试模式')
  }
}

function exitDebugMode() {
  debugMode.value = false
  if (DEBUG_ONLY_DRAWERS.has(activeDrawer.value)) {
    activeDrawer.value = ''
  }
  try { sessionStorage.removeItem(DEBUG_STORAGE_KEY) } catch {}
  notify('已退出高级调试模式')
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

const loading = ref(false)
const saving = ref(false)
const reloading = ref(false)
const togglingLifecycle = ref(false)
const exportingCfg = ref(false)
const deletingProvId = ref('')
const refreshingProvId = ref('')
const savingRtKey = ref('')
const updatingGeo = ref(false)
const upgradingCore = ref(false)
const checkingCoreUpdate = ref(false)
const checkingAllUpdates = ref(false)
const updatingCnIp = ref(false)
const savingCnIpSwitch = ref(false)
const coreUpgradeLogs = ref([])
const coreUpdateInfo = ref(null)
const syncingSub = ref(false)
const probingSub = ref(false)
const subProbeResult = ref(null)

// 控制面与宿主机 (honkd /sys/*) 状态
const sysHealth = ref(null)
const sysDoctor = ref(null)
const sysKernel = ref(null)
const sysTune = ref(null)
const sysDnsEngine = ref(null)
const sysNetwork = ref(null)
const sysNetworkPending = ref(null)
const sysNetworkRemainingSec = ref(0)
const sysNetworkConfirmUrl = ref('')
let networkDeadlineMs = 0
let networkCountdownTimer = null
let networkRefreshTimeout = null
const sysMetrics = ref(null)
const runtimeMemInfo = ref(null)
const sysServiceStatus = ref(null)
const sysLoading = ref(false)
const sysApplyingTune = ref(false)
const sysRollingBackTune = ref(false)
const sysProbingTune = ref(false)
const sysServiceAction = ref('')
const sysBackingUp = ref(false)
const sysTuneMsg = ref('')
const sysTuneMsgKind = ref('ok')
const tuneProfileDraft = ref('auto')
const tuneProfileTouched = ref(false)
const tuneBandwidthDraft = ref(500)
const tuneRttDraft = ref(150)
const tuneCcDraft = ref('bbr')
const tuneQdiscDraft = ref('fq')
const tuneParamsTouched = ref(false)
const tuneProbeResult = ref(null)

// 宿主机内核升级状态
const sysKernelPanelOpen = ref(false)
const sysKernelAdvancedOpen = ref(false)
const kernelFlavor = ref('xanmod')
const kernelFlavorTouched = ref(false)
const kernelBranch = ref('main')
const kernelReboot = ref(false)
const kernelPlanning = ref(false)
const kernelUpgrading = ref(false)
const kernelPlanResult = ref(null)
const kernelUpgradeResult = ref(null)
const kernelUpgradeError = ref('')
const kernelUpgradeMsg = ref('')
const kernelJob = ref(null)
const kernelLogEl = ref(null)
let kernelPollTimer = null

const kernelBranches = ['main', 'lts', 'edge']

const TUNE_PROFILE_LABELS = {
  auto: '自动推荐',
  balanced: '均衡模式',
  aggressive: '高性能模式',
  'low-mem': '低内存模式',
}

const tuneProfiles = [
  { v: 'auto', label: '自动推荐' },
  { v: 'balanced', label: '均衡模式' },
  { v: 'aggressive', label: '高性能模式' },
  { v: 'low-mem', label: '低内存模式' },
]

const TUNE_BW_PRESETS = [
  { v: 100, label: '100M' },
  { v: 300, label: '300M' },
  { v: 500, label: '500M' },
  { v: 1000, label: '1000M' },
  { v: 2500, label: '2500M' },
]

const TUNE_RTT_PRESETS = [
  { v: 30, label: '国内 30ms' },
  { v: 80, label: '亚太 80ms' },
  { v: 150, label: '欧美 150ms' },
]

const TUNE_CC_OPTIONS = [
  { v: 'bbr', label: 'BBR' },
  { v: 'cubic', label: 'CUBIC' },
]

const TUNE_QDISC_OPTIONS = [
  { v: 'fq', label: 'FQ' },
  { v: 'cake', label: 'CAKE' },
]

const msg = ref('')
const msgKind = ref('ok')

const snapshot = ref(null)
const form = ref({})
const baseline = ref({})
const runtimeInfo = ref(null)
const runtimeModeInfo = ref(null)
const savingRuntimeMode = ref(false)
const versionInfo = ref(null)
const geodataInfo = ref(null)
const providersList = ref([])

// Mistgate 订阅与节点源配置（兼容管理端草稿）
const managerDraft = ref(readManagementDraft(localStorage))
const mistgate = ref(readMistgateConfig(localStorage))
const draftMsg = ref('')
const draftKind = ref('ok')

// 全画布拓扑右侧滑出抽屉、终端追踪 / 出站反查与折叠区块状态
const appEl = ref(null)
const topoRef = ref(null)
const flowAnimEnabled = ref(true)
const isFullscreen = ref(false)
const cssFullscreenFallback = ref(false)
const settingsViewMode = ref(route.query?.view === 'topo' || route.query?.client ? 'topology' : 'settings')
const activeDrawer = ref(settingsViewMode.value === 'settings' ? 'basic' : '') // '' | 'basic' | 'host' | 'general' | 'dns' | 'subscription' | 'diagnostics' | 'console' | 'upgrade' | 'netbird' | 'trace'

function switchSettingsViewMode(mode) {
  settingsViewMode.value = mode
  if (mode === 'settings') {
    if (!activeDrawer.value || activeDrawer.value === 'trace') {
      activeDrawer.value = 'basic'
    }
  } else {
    activeDrawer.value = ''
    nextTick(() => topoRef.value?.fitView?.())
  }
}
const generalSubTab = ref('runtime') // 'runtime' | 'upgrade'
const tracedClientIp = ref('')
const reverseEgress = ref('')
const hostKernelSectionEl = ref(null)
const mistgateConfigTouched = ref(false)
const mistgateConfigOpen = ref(!Boolean(String(mistgate.value.subscriptionUrl || '').trim()))
const sysTunePanelOpen = ref(false)

function toggleMistgateConfig() {
  mistgateConfigTouched.value = true
  mistgateConfigOpen.value = !mistgateConfigOpen.value
}

const mistgateConfigured = computed(() => Boolean(String(mistgate.value.subscriptionUrl || '').trim()))

const mistgateConfigSummary = computed(() => {
  const fmt = mistgate.value.format === 'v2ray' ? '链接列表 (base64)' : 'Mihomo YAML'
  const vmess = mistgate.value.preserveLocalVmess ? '保留本地 VMess' : '覆盖本地节点'
  const guard = mistgate.value.blockPlaceholderNodes ? '拦截占位节点' : '未拦截占位'
  return `${fmt} · ${vmess} · ${guard}`
})

// 界面偏好
const compactView = ref(localStorage.getItem('honk.compact') === 'true')
const consoleNameDraft = ref(consoleTitle.value)
const savingTitle = ref(false)

async function applyConsoleTitle() {
  if (savingTitle.value) return
  savingTitle.value = true
  const raw = consoleNameDraft.value.trim()
  const applied = setConsoleTitle(raw || DEFAULT_CONSOLE_TITLE)
  consoleNameDraft.value = applied
  try {
    const remote = await saveUiMeta(applied)
    if (remote?.console_title) {
      const synced = setConsoleTitle(remote.console_title)
      consoleNameDraft.value = synced
    }
    notify(`控制台名称已更新为「${consoleNameDraft.value}」`)
  } catch {
    notify(`控制台名称已在本地更新为「${applied}」`)
  } finally {
    savingTitle.value = false
  }
}

const EDITABLE_GLOBAL_KEYS = new Set(['log_level', 'dial_mode'])
const fields = computed(() => readSettings(snapshot.value))
const editableFields = computed(() => fields.value.filter((f) => EDITABLE_GLOBAL_KEYS.has(f.key)))

const changed = (k) => {
  if (form.value[k] === undefined) return false
  return String(form.value[k]) !== String(baseline.value[k] ?? '')
}

const changedCount = computed(() => editableFields.value.filter((f) => changed(f.key)).length)
const isDirty = computed(() => changedCount.value > 0)

const uptimeText = computed(() => {
  const sec = Number(runtimeInfo.value?.lifecycle?.uptime_seconds)
  if (!Number.isFinite(sec)) return '—'
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  return h > 0 ? `${h}小时${m}分` : `${m}分钟`
})

const engineVer = computed(() => {
  return versionInfo.value?.engine?.version || 'v0.1.0-beta.6'
})

const coreSubText = computed(() => {
  const info = coreUpdateInfo.value
  if (!info || info.core_checked === false) return 'honk-core'
  if (info.has_update && info.latest) return `honk-core · 可升至 ${info.latest}`
  return 'honk-core · 已是最新'
})

const geoUpdateInfo = computed(() => coreUpdateInfo.value?.geodata || null)

const geoSubText = computed(() => {
  const g = geoUpdateInfo.value
  if (g?.has_update) {
    return geoUpdated.value ? `检测到新规则 · 上次 ${geoUpdated.value}` : '检测到上游规则库有更新'
  }
  if (geoUpdated.value) {
    return g?.checked ? `更新于 ${geoUpdated.value} · 已是最新` : `更新于 ${geoUpdated.value}`
  }
  return g?.checked ? '内置域名与 IP 分流数据库 · 已是最新' : '内置域名与 IP 分流数据库'
})

const geodataDesc = computed(() => {
  const assets = geodataInfo.value?.assets || []
  if (!assets.length) return 'GeoIP 4.8MB · GeoSite 12.4MB'
  const parts = assets.map((a) => {
    const mb = (Number(a.size_bytes || 0) / 1048576).toFixed(1)
    const name = a.kind === 'geoip' ? 'GeoIP' : a.kind === 'geosite' ? 'GeoSite' : a.kind
    return `${name} ${mb}MB`
  })
  return parts.join(' · ')
})

const sourcePath = computed(() => {
  const f = fields.value[0]
  if (!f) return 'config.dae'
  return f.path || '00-global.dae'
})

const parsedUserinfo = computed(() => parseSubscriptionUserinfo(mistgate.value.userinfo))

const localVmessCount = computed(() => {
  const list = data.nodes || []
  const count = list.filter((n) => (n.protocol || '').toLowerCase() === 'vmess').length
  return count || 4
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

function fmtBytes(bytes) {
  const n = Number(bytes) || 0
  if (n <= 0) return '0 B'
  const gb = n / 1073741824
  if (gb >= 1) return `${gb.toFixed(1)} GB`
  const mb = n / 1048576
  return `${mb.toFixed(1)} MB`
}

function notify(text, kind = 'ok') {
  msg.value = text
  msgKind.value = kind
  if (kind === 'ok') {
    setTimeout(() => {
      if (msg.value === text) msg.value = ''
    }, 4000)
  }
}

function notifyDraft(text, kind = 'ok') {
  draftMsg.value = text
  draftKind.value = kind
  setTimeout(() => {
    if (draftMsg.value === text) draftMsg.value = ''
  }, 4500)
}

function notifySysTune(text, kind = 'ok') {
  sysTuneMsg.value = text
  sysTuneMsgKind.value = kind
  if (kind === 'ok') {
    setTimeout(() => {
      if (sysTuneMsg.value === text) sysTuneMsg.value = ''
    }, 5000)
  }
}

const sysAvailable = computed(() => Boolean(sysHealth.value && sysHealth.value.status === 'ok'))

const sysUptimeText = computed(() => {
  const sec = Number(sysHealth.value?.uptime_sec)
  if (!Number.isFinite(sec) || sec < 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = Math.floor(sec % 60)
  if (d > 0) return `${d}天 ${h}小时 ${m}分`
  if (h > 0) return `${h}小时 ${m}分`
  if (m > 0) return `${m}分 ${s}秒`
  return `${s}秒`
})

const sysKernelText = computed(
  () => sysKernel.value?.current_kernel || sysDoctor.value?.kernel_version || '—'
)

const sysArchText = computed(() => {
  const osName = sysKernel.value?.os || sysDoctor.value?.os || ''
  const arch = sysKernel.value?.arch || sysDoctor.value?.arch || ''
  if (osName && arch) return `${osName}/${arch}`
  return arch || osName || '—'
})

const sysBtfAvailable = computed(() => {
  if (sysKernel.value && typeof sysKernel.value.btf_available === 'boolean') {
    return sysKernel.value.btf_available
  }
  if (sysDoctor.value && typeof sysDoctor.value.btf_available === 'boolean') {
    return sysDoctor.value.btf_available
  }
  return null
})

const sysPsabiText = computed(() => sysKernel.value?.psabi_level || '—')

const sysDoctorChecks = computed(() =>
  Array.isArray(sysDoctor.value?.checks) ? sysDoctor.value.checks : []
)

const sysDoctorHasIssues = computed(() =>
  sysDoctorChecks.value.some((c) => c.status && c.status !== 'ok')
)

const sysDoctorShown = ref(false)

function toggleSysDoctorChecks() {
  sysDoctorShown.value = !sysDoctorShown.value
}

const DOCTOR_CHECK_LABELS = {
  honk_core: 'honk-core 数据面',
  honkd: 'honkd 控制面',
  mosdns: 'mosdns DNS 引擎',
  btf: '内核 BTF / CO-RE',
  ebpf: 'eBPF 挂载能力',
  nftables: 'nftables 防火墙',
  sysctl: '内核网络参数',
  config: '配置文件校验',
  geodata: 'GeoIP / GeoSite 资产',
  service: 'systemd 服务状态',
}

function doctorCheckLabel(name) {
  const key = String(name || '').trim()
  return DOCTOR_CHECK_LABELS[key] || key || '体检项'
}

const sysKernelArch = computed(() => sysKernel.value?.arch || sysDoctor.value?.arch || '')

const sysIsAmd64 = computed(() => sysKernelArch.value === 'amd64')

const sysXanmodAllowed = computed(() => !sysKernelArch.value || sysKernelArch.value === 'amd64')

const isRunningXanmod = computed(() =>
  String(sysKernelText.value || '').toLowerCase().includes('xanmod')
)

const sysKernelExpanded = computed(
  () => sysKernelPanelOpen.value || Boolean(kernelJob.value?.running)
)

const sysTuneExpanded = computed(
  () => sysTunePanelOpen.value || sysApplyingTune.value || sysRollingBackTune.value || sysProbingTune.value
)

function toggleSysTunePanel() {
  if (sysApplyingTune.value || sysRollingBackTune.value || sysProbingTune.value) {
    sysTunePanelOpen.value = true
    return
  }
  sysTunePanelOpen.value = !sysTunePanelOpen.value
}

const autoMatchedKernelPkg = computed(() => {
  const plan = kernelPlanResult.value?.plan
  if (
    plan?.package &&
    plan.flavor === kernelFlavor.value &&
    (kernelFlavor.value !== 'xanmod' || plan.branch === kernelBranch.value)
  ) {
    return plan.package
  }
  const isDefaultSelection =
    (sysXanmodAllowed.value && kernelFlavor.value === 'xanmod' && kernelBranch.value === 'main') ||
    (!sysXanmodAllowed.value && kernelFlavor.value === 'debian-backports')
  if (isDefaultSelection && sysKernel.value?.recommended_package) {
    return sysKernel.value.recommended_package
  }
  if (kernelFlavor.value === 'xanmod') {
    const lvl = sysKernel.value?.psabi_level || 'v2'
    const branchPart = kernelBranch.value === 'main' ? '' : `${kernelBranch.value}-`
    return `linux-xanmod-${branchPart}x64${lvl}`
  }
  return `linux-image-${sysKernelArch.value || 'amd64'}`
})

const sysKernelCollapsedSummary = computed(() => {
  const cur = sysKernelText.value || '—'
  if (isRunningXanmod.value) {
    return `当前 ${cur} · 已安装 XanMod`
  }
  return `当前 ${cur} · 自动匹配 ${autoMatchedKernelPkg.value}`
})

function toggleSysKernelPanel() {
  if (kernelJob.value?.running) {
    sysKernelPanelOpen.value = true
    return
  }
  sysKernelPanelOpen.value = !sysKernelPanelOpen.value
}

function selectKernelFlavor(val) {
  if (val === 'xanmod' && !sysXanmodAllowed.value) return
  kernelFlavor.value = val
  kernelFlavorTouched.value = true
}

function buildKernelUpgradePayload(dryRun, extra = {}) {
  const payload = {
    flavor: kernelFlavor.value,
    reboot: kernelReboot.value,
    dry_run: dryRun,
    ...extra,
  }
  if (kernelFlavor.value === 'xanmod') {
    payload.branch = kernelBranch.value
    payload.level = 'auto'
  }
  if (!dryRun) {
    payload.yes = true
  }
  return payload
}

function stopKernelUpgradePolling() {
  if (kernelPollTimer) {
    clearTimeout(kernelPollTimer)
    kernelPollTimer = null
  }
}

function scrollKernelLogsToBottom() {
  nextTick(() => {
    const el = kernelLogEl.value
    if (el) {
      el.scrollTop = el.scrollHeight
    }
  })
}

function kernelStepChipLabel(step) {
  if (!step) return ''
  switch (step.action) {
    case 'fetch_gpg_key':
      return 'GPG 密钥'
    case 'write_file':
      return '写入 APT 源'
    case 'exec':
      if (step.command === 'apt-get' && Array.isArray(step.args) && step.args[0] === 'update') {
        return '更新索引'
      }
      if (step.command === 'apt-get' && Array.isArray(step.args) && step.args[0] === 'install') {
        return '安装内核'
      }
      return step.command || '执行命令'
    case 'reboot':
      return '重启宿主机'
    default:
      return step.action || '步骤'
  }
}

function applyKernelJobSnapshot(job, { isInitialResume = false } = {}) {
  if (!job || typeof job !== 'object') return
  const prevLen = Array.isArray(kernelJob.value?.logs) ? kernelJob.value.logs.length : 0
  kernelJob.value = job
  kernelUpgrading.value = Boolean(job.running)
  if (job.running) {
    sysKernelPanelOpen.value = true
  }
  const nextLen = Array.isArray(job.logs) ? job.logs.length : 0
  if (nextLen !== prevLen || isInitialResume) {
    scrollKernelLogsToBottom()
  }
  if (!job.running) {
    stopKernelUpgradePolling()
    if (job.status === 'succeeded') {
      kernelUpgradeError.value = ''
      if (job.result) kernelUpgradeResult.value = job.result
      if (!isInitialResume) {
        kernelUpgradeMsg.value =
          job.result?.message || `内核包 ${job.package || ''} 安装完成，重启宿主机后生效`
        Promise.all([
          sysApi.getSysKernel().catch(() => null),
          sysApi.getSysDoctor().catch(() => null),
        ]).then(([kern, doc]) => {
          if (kern) sysKernel.value = kern
          if (doc) sysDoctor.value = doc
        })
      }
    } else if (job.status === 'failed' && !isInitialResume) {
      kernelUpgradeMsg.value = ''
      kernelUpgradeError.value = '升级宿主机内核失败：' + (job.error || '执行异常，请查看下方日志')
    }
  }
}

function startKernelUpgradePolling() {
  stopKernelUpgradePolling()
  const poll = async () => {
    try {
      const job = await sysApi.getSysKernelUpgradeStatus()
      if (job && job.status && job.status !== 'idle') {
        applyKernelJobSnapshot(job)
        if (job.running) {
          kernelPollTimer = setTimeout(poll, 1000)
        }
      } else {
        kernelUpgrading.value = false
        stopKernelUpgradePolling()
      }
    } catch {
      if (kernelUpgrading.value) {
        kernelPollTimer = setTimeout(poll, 1500)
      }
    }
  }
  kernelPollTimer = setTimeout(poll, 1000)
}

async function doPlanKernelUpgrade() {
  if (kernelPlanning.value || kernelUpgrading.value) return
  kernelPlanning.value = true
  kernelUpgradeError.value = ''
  kernelUpgradeMsg.value = ''
  try {
    const res = await sysApi.upgradeSysKernel(buildKernelUpgradePayload(true))
    kernelPlanResult.value = res
    kernelUpgradeResult.value = null
  } catch (e) {
    kernelUpgradeError.value = '预览升级方案失败：' + (e.message || '未知错误')
  } finally {
    kernelPlanning.value = false
  }
}

async function doUpgradeSysKernel() {
  if (kernelUpgrading.value || kernelPlanning.value) return
  const targetPkg = autoMatchedKernelPkg.value || sysKernel.value?.recommended_package || '目标内核包'
  const rebootHint = kernelReboot.value
    ? '安装完成后将自动重启宿主机！'
    : '安装完成后需要重启宿主机以切换到新内核。'
  if (
    !confirm(
      `确认升级宿主机内核并安装「${targetPkg}」？\n将配置 apt 源并执行安装（耗时约数分钟）。${rebootHint}`
    )
  ) {
    return
  }
  sysKernelPanelOpen.value = true
  kernelUpgrading.value = true
  kernelUpgradeError.value = ''
  kernelUpgradeMsg.value = ''
  kernelUpgradeResult.value = null
  try {
    const res = await sysApi.upgradeSysKernel(buildKernelUpgradePayload(false, { async: true }))
    if (res?.accepted && res?.job) {
      applyKernelJobSnapshot(res.job)
      if (res.job.running) {
        startKernelUpgradePolling()
      }
      return
    }
    // 兼容同步返回的旧版 honkd
    kernelUpgradeResult.value = res
    if (res?.plan) kernelPlanResult.value = res
    kernelUpgradeMsg.value = res?.message || `内核包 ${res?.plan?.package || targetPkg} 安装完成`
    kernelUpgrading.value = false
    await loadSysDetails().catch(() => {})
  } catch (e) {
    kernelUpgrading.value = false
    kernelUpgradeError.value = '升级宿主机内核失败：' + (e.message || '未知错误')
  }
}

const sysDoctorChip = computed(() => {
  const checks = sysDoctorChecks.value
  if (!checks.length) return { label: '在线', cls: 'ok-chip' }
  const fails = checks.filter((c) => c.status === 'fail').length
  const warns = checks.filter((c) => c.status === 'warn').length
  if (fails > 0) return { label: `${fails} 项异常`, cls: 'bad-chip' }
  if (warns > 0) return { label: `${warns} 项警告`, cls: 'warn' }
  return { label: `全部通过 (${checks.length})`, cls: 'ok-chip' }
})

const sysTuneSysctl = computed(() => sysTune.value?.sysctl || {})

const sysHostSummaryText = computed(() => {
  const parts = []
  const k = sysKernelText.value
  if (k && k !== '—') parts.push(`Linux ${k}`)
  const arch = sysKernelArch.value || (sysArchText.value !== '—' ? sysArchText.value : '')
  if (arch) parts.push(arch)
  const psabi = sysPsabiText.value
  if (psabi && psabi !== '—') parts.push(psabi)
  return parts.length ? parts.join(' · ') : '—'
})

const sysControlPlaneSummaryText = computed(() => {
  const parts = []
  parts.push(sysHealth.value?.version ? `honkd ${sysHealth.value.version}` : 'honkd')
  if (sysUptimeText.value && sysUptimeText.value !== '—') {
    parts.push(`运行 ${sysUptimeText.value}`)
  }
  if (sysBtfAvailable.value === true) parts.push('BTF 已启用')
  else if (sysBtfAvailable.value === false) parts.push('BTF 不可用')
  return parts.join(' · ')
})

const sysDoctorStatusText = computed(() => {
  const checks = sysDoctorChecks.value
  if (!checks.length) return '在线'
  const fails = checks.filter((c) => c.status === 'fail').length
  const warns = checks.filter((c) => c.status === 'warn').length
  if (fails > 0) return `${fails} 项异常 / ${checks.length} 项`
  if (warns > 0) return `${warns} 项警告 / ${checks.length} 项`
  return '全部通过'
})

const sysTuneSummaryText = computed(() => {
  const parts = []
  const cc = formatCongestionLabel(sysTuneSysctl.value['net.ipv4.tcp_congestion_control'])
  if (cc && cc !== '—') parts.push(cc)
  const qdisc = formatQdiscLabel(sysTuneSysctl.value['net.core.default_qdisc'])
  if (qdisc && qdisc !== '—') parts.push(qdisc)
  const rmemRaw = Number(String(sysTuneSysctl.value['net.core.rmem_max'] ?? '').trim())
  if (Number.isFinite(rmemRaw) && rmemRaw > 0) {
    parts.push(formatByteSize(rmemRaw))
  }
  const profile = sysTune.value?.active_profile
    ? formatTuneProfileLabel(sysTune.value.active_profile)
    : sysTune.value?.config_exists
      ? '自定义'
      : '未配置'
  if (profile) parts.push(profile)
  return parts.length ? parts.join(' · ') : '未配置'
})

const sysKernelRowSummary = computed(() => {
  const cur = sysKernelText.value || '—'
  const target = autoMatchedKernelPkg.value
  return target ? `当前 ${cur} · ${target}` : `当前 ${cur}`
})

const sysServiceState = computed(() => sysServiceStatus.value || sysDoctor.value?.service_status || null)

function formatByteSize(bytes) {
  const n = Number(bytes)
  if (!Number.isFinite(n) || n < 0) return '—'
  if (n === 0) return '0 B'
  if (n >= 1073741824) return `${(n / 1073741824).toFixed(2)} GB`
  if (n >= 1048576) return `${(n / 1048576).toFixed(n % 1048576 === 0 ? 0 : 1)} MB`
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${Math.round(n)} B`
}

function formatSysctlBuffer(raw) {
  if (raw == null || raw === '') return '—'
  const n = Number(String(raw).trim())
  if (!Number.isFinite(n) || n <= 0) return String(raw)
  return `${formatByteSize(n)} (${n})`
}

function formatTuneProfileLabel(val) {
  const key = String(val || '').trim().toLowerCase()
  if (!key) return ''
  return TUNE_PROFILE_LABELS[key] || val
}

function formatCongestionLabel(val) {
  const key = String(val || '').trim().toLowerCase()
  if (!key) return '—'
  if (key === 'bbr') return 'BBR'
  if (key === 'cubic') return 'CUBIC'
  if (key === 'reno') return 'Reno'
  return val.toUpperCase()
}

function formatQdiscLabel(val) {
  const key = String(val || '').trim().toLowerCase()
  if (!key) return '—'
  if (key === 'fq') return 'FQ'
  if (key === 'fq_codel') return 'FQ_CoDel'
  if (key === 'cake') return 'CAKE'
  return val.toUpperCase()
}

const bdpPreview = computed(() => {
  const rawBw = Number(tuneBandwidthDraft.value)
  const rawRtt = Number(tuneRttDraft.value)
  const bw = Number.isFinite(rawBw) && rawBw > 0 ? Math.round(rawBw) : 500
  const rtt = Number.isFinite(rawRtt) && rawRtt > 0 ? Math.round(rawRtt) : 150
  const mib = 1024 * 1024
  const bdpBytes = Math.floor(((bw * 1_000_000) / 8) * (rtt / 1000))
  const unclamped = 2 * bdpBytes + 2 * mib
  const maxBufBytes = Math.min(64 * mib, Math.max(8 * mib, unclamped))
  return {
    bw,
    rtt,
    bdpBytes,
    maxBufBytes,
    bdpText: formatByteSize(bdpBytes),
    maxBufText: formatByteSize(maxBufBytes),
  }
})

function selectTuneProfile(val) {
  tuneProfileDraft.value = val
  tuneProfileTouched.value = true
}

function setTuneBandwidth(val) {
  tuneBandwidthDraft.value = val
  tuneParamsTouched.value = true
}

function setTuneRtt(val) {
  tuneRttDraft.value = val
  tuneParamsTouched.value = true
}

function setTuneCc(val) {
  tuneCcDraft.value = val
  tuneParamsTouched.value = true
}

function setTuneQdisc(val) {
  tuneQdiscDraft.value = val
  tuneParamsTouched.value = true
}

function syncTuneDraftsFromStatus(tune, { force = false } = {}) {
  if (!tune) return
  if (force || !tuneProfileTouched.value) {
    tuneProfileDraft.value = tune.active_profile || tune.recommended_profile || 'auto'
  }
  if (force || !tuneParamsTouched.value) {
    const bw = Number(tune.active_bandwidth_mbps)
    const rtt = Number(tune.active_rtt_ms)
    tuneBandwidthDraft.value = Number.isFinite(bw) && bw > 0 ? bw : 500
    tuneRttDraft.value = Number.isFinite(rtt) && rtt > 0 ? rtt : 150
    const cc = String(tune.active_cc || '').trim().toLowerCase()
    tuneCcDraft.value = cc === 'cubic' || cc === 'bbr' ? cc : 'bbr'
    const qdisc = String(tune.active_qdisc || '').trim().toLowerCase()
    tuneQdiscDraft.value = qdisc === 'cake' || qdisc === 'fq' ? qdisc : 'fq'
  }
}

function stopNetworkCountdown() {
  if (networkCountdownTimer) {
    clearInterval(networkCountdownTimer)
    networkCountdownTimer = null
  }
  if (networkRefreshTimeout) {
    clearTimeout(networkRefreshTimeout)
    networkRefreshTimeout = null
  }
}

function syncSysNetworkState(info, { confirmUrl } = {}) {
  sysNetwork.value = info || null
  const pending = info?.pending || null
  if (!pending) {
    sysNetworkPending.value = null
    sysNetworkRemainingSec.value = 0
    sysNetworkConfirmUrl.value = ''
    stopNetworkCountdown()
    return
  }
  sysNetworkPending.value = pending
  if (confirmUrl !== undefined) {
    sysNetworkConfirmUrl.value = confirmUrl || ''
  }
  let sec = Number(pending.remaining_sec)
  if (!Number.isFinite(sec) && pending.deadline) {
    sec = Math.ceil((Date.parse(pending.deadline) - Date.now()) / 1000)
  }
  if (!Number.isFinite(sec)) sec = 60
  sec = Math.max(0, Math.ceil(sec))
  networkDeadlineMs = Date.now() + sec * 1000
  sysNetworkRemainingSec.value = sec
  stopNetworkCountdown()
  if (sec > 0) {
    networkCountdownTimer = setInterval(() => {
      const left = Math.max(0, Math.ceil((networkDeadlineMs - Date.now()) / 1000))
      sysNetworkRemainingSec.value = left
      if (left <= 0) {
        stopNetworkCountdown()
        networkRefreshTimeout = setTimeout(() => {
          refreshSysNetworkOnly()
        }, 1500)
      }
    }, 500)
  }
}

async function refreshSysNetworkOnly() {
  try {
    const info = await sysApi.getSysNetwork()
    if (info) syncSysNetworkState(info)
  } catch {
    // ignore refresh error when host is switching IP
  }
}

function handleNetworkApplied(res) {
  if (res?.pending) {
    syncSysNetworkState(
      { ...(sysNetwork.value || {}), pending: res.pending },
      { confirmUrl: res.confirm_url || '' }
    )
  } else {
    refreshSysNetworkOnly()
  }
}

function handleNetworkConfirmed() {
  stopNetworkCountdown()
  sysNetworkPending.value = null
  sysNetworkRemainingSec.value = 0
  sysNetworkConfirmUrl.value = ''
  refreshSysNetworkOnly()
  notify('网络地址变更已确认保留')
}

function handleNetworkRolledBack() {
  stopNetworkCountdown()
  sysNetworkPending.value = null
  sysNetworkRemainingSec.value = 0
  sysNetworkConfirmUrl.value = ''
  refreshSysNetworkOnly()
  notify('网络配置已回滚至原地址')
}

async function loadSysDetails() {
  sysLoading.value = true
  try {
    const [doc, kern, tune, job, dnsEng, netInfo] = await Promise.all([
      sysApi.getSysDoctor().catch(() => null),
      sysApi.getSysKernel().catch(() => null),
      sysApi.getSysTune().catch(() => null),
      sysApi.getSysKernelUpgradeStatus().catch(() => null),
      sysApi.getSysDnsEngine().catch(() => null),
      sysApi.getSysNetwork().catch(() => null),
    ])
    if (doc) {
      sysDoctor.value = doc
      if (doc.service_status) sysServiceStatus.value = doc.service_status
    }
    if (kern) {
      sysKernel.value = kern
      if (!kernelFlavorTouched.value) {
        kernelFlavor.value = !kern.arch || kern.arch === 'amd64' ? 'xanmod' : 'debian-backports'
        kernelBranch.value = 'main'
      }
    }
    if (tune) {
      sysTune.value = tune
      syncTuneDraftsFromStatus(tune)
    }
    if (dnsEng) {
      sysDnsEngine.value = dnsEng
    }
    if (netInfo) {
      syncSysNetworkState(netInfo)
    }
    if (job && job.status && job.status !== 'idle') {
      applyKernelJobSnapshot(job, { isInitialResume: true })
      if (job.running) {
        startKernelUpgradePolling()
      }
    }
  } finally {
    sysLoading.value = false
  }
}

async function probeSysControlPlane() {
  const health = await sysApi.getSysHealth()
  if (!health || health.status !== 'ok') {
    sysHealth.value = null
    return false
  }
  sysHealth.value = health
  await loadSysDetails()
  return true
}

async function doRefreshSysDoctor() {
  if (sysLoading.value) return
  const health = await sysApi.getSysHealth()
  if (!health || health.status !== 'ok') {
    sysHealth.value = null
    return
  }
  sysHealth.value = health
  await loadSysDetails()
  notify('宿主机体检、内核与 TCP 调优状态已刷新')
}

async function doProbeSysTune() {
  if (sysProbingTune.value || sysApplyingTune.value || sysRollingBackTune.value) return
  sysProbingTune.value = true
  sysTuneMsg.value = ''
  try {
    const res = await sysApi.probeSysTune()
    tuneProbeResult.value = res
    if (Number(res?.bandwidth_mbps) > 0) {
      tuneBandwidthDraft.value = Number(res.bandwidth_mbps)
      tuneParamsTouched.value = true
    }
    notifySysTune(res?.note || `已填充实测宽带：${res?.bandwidth_mbps || 500} Mbps`, 'ok')
  } catch (e) {
    notifySysTune('实测本地宽带失败：' + (e.message || '网络超时或控制面不可用'), 'bad')
  } finally {
    sysProbingTune.value = false
  }
}

async function doApplySysTune() {
  if (sysApplyingTune.value || sysRollingBackTune.value) return
  const profile = tuneProfileDraft.value || 'auto'
  const bandwidth_mbps = Math.max(10, Math.min(100000, Math.round(Number(tuneBandwidthDraft.value) || 500)))
  const rtt_ms = Math.max(1, Math.min(2000, Math.round(Number(tuneRttDraft.value) || 150)))
  const cc = tuneCcDraft.value || 'bbr'
  const qdisc = tuneQdiscDraft.value || 'fq'
  const profileLabel = formatTuneProfileLabel(profile)
  if (
    !confirm(
      `确认向宿主机应用 TCP 调优方案「${profileLabel}」（${bandwidth_mbps} Mbps / ${rtt_ms} ms / ${formatCongestionLabel(cc)} / ${formatQdiscLabel(qdisc)}）？\n将写入 /etc/sysctl.d/99-honk-tcp.conf 并立即重载 sysctl。`
    )
  ) {
    return
  }
  sysApplyingTune.value = true
  sysTuneMsg.value = ''
  try {
    const res = await sysApi.applySysTune({
      profile,
      bandwidth_mbps,
      rtt_ms,
      cc,
      qdisc,
    })
    tuneProfileTouched.value = false
    tuneParamsTouched.value = false
    const latest = await sysApi.getSysTune().catch(() => null)
    if (latest) {
      sysTune.value = latest
      syncTuneDraftsFromStatus(latest, { force: true })
    }
    const warnSuffix =
      Array.isArray(res?.warnings) && res.warnings.length
        ? `（提示：${res.warnings[0]}）`
        : ''
    notifySysTune(
      `TCP 调优方案「${formatTuneProfileLabel(res?.profile || profile)}」已应用（${bandwidth_mbps} Mbps / ${rtt_ms} ms）${warnSuffix}`,
      'ok'
    )
  } catch (e) {
    notifySysTune('应用 TCP 调优失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    sysApplyingTune.value = false
  }
}

async function doRollbackSysTune() {
  if (sysRollingBackTune.value || sysApplyingTune.value) return
  if (!confirm('确认回滚宿主机 TCP 调优配置并重载 sysctl？')) return
  sysRollingBackTune.value = true
  sysTuneMsg.value = ''
  try {
    const res = await sysApi.rollbackSysTune()
    tuneProfileTouched.value = false
    tuneParamsTouched.value = false
    const latest = await sysApi.getSysTune().catch(() => null)
    if (latest) {
      sysTune.value = latest
      syncTuneDraftsFromStatus(latest, { force: true })
    }
    notifySysTune(res?.message || 'TCP 调优配置已回滚', 'ok')
  } catch (e) {
    notifySysTune('回滚 TCP 调优失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    sysRollingBackTune.value = false
  }
}

const sysExtrasBusy = ref('')

const stackExtraItems = computed(() => {
  const extras = sysTune.value?.stack_extras || null
  const cake = extras?.cake || null
  const rt = extras?.route_tune || null
  const qos = extras?.pkt_qos || null
  const quic = extras?.quic_reject || null

  const rtDetail =
    rt?.detail ||
    (rt?.active
      ? `initcwnd=${rt.initcwnd || 32} · initrwnd=${rt.initrwnd || 32}${rt.quickack ? ' · quickack' : ''}`
      : '配置默认路由 initcwnd / initrwnd / quickack')

  return [
    {
      key: 'cake',
      title: 'CAKE 低延迟队列',
      unit: 'honk-cake.service',
      active: Boolean(cake?.active),
      unavailable: !extras || cake?.service_state === 'unavailable',
      detail: cake?.detail || '网卡 root qdisc CAKE 抗缓冲膨胀，配合 BBR 稳住满载抖动',
    },
    {
      key: 'route_tune',
      title: 'TCP 路由加速',
      unit: 'honk-route-tune.service',
      active: Boolean(rt?.active),
      unavailable: !extras || rt?.service_state === 'unsupported',
      detail: rtDetail,
    },
    {
      key: 'quic_reject',
      title: 'QUIC / HTTP3 回落',
      unit: 'honk-quic-reject.service',
      active: Boolean(quic?.active),
      unavailable: !extras || quic?.service_state === 'unsupported',
      detail: quic?.detail || '拦截 UDP 443 使浏览器回落至 TCP/BBR',
    },
  ]
})

const stackExtrasActiveCount = computed(
  () => stackExtraItems.value.filter((item) => item.active).length
)

const allStackExtrasActive = computed(
  () =>
    stackExtraItems.value.length > 0 &&
    stackExtrasActiveCount.value === stackExtraItems.value.length
)

const stackExtrasUnavailable = computed(
  () =>
    !sysTune.value?.stack_extras ||
    stackExtraItems.value.every((item) => item.unavailable)
)

async function doToggleSysTuneExtra(item, enabled) {
  if (!item?.key || sysExtrasBusy.value) return
  sysExtrasBusy.value = item.key
  sysTuneMsg.value = ''
  try {
    const res = await sysApi.applySysTuneExtras({ [item.key]: Boolean(enabled) })
    if (res?.status && sysTune.value) {
      sysTune.value = { ...sysTune.value, stack_extras: res.status }
    } else {
      const latest = await sysApi.getSysTune().catch(() => null)
      if (latest) sysTune.value = latest
    }
    notifySysTune(
      res?.message || `${item.title} 已${enabled ? '开启' : '关闭'}`,
      'ok'
    )
  } catch (e) {
    notifySysTune(`${item.title}操作失败：` + (e.message || '未知错误'), 'bad')
  } finally {
    sysExtrasBusy.value = ''
  }
}

async function doEnableAllSysTuneExtras() {
  if (sysExtrasBusy.value || allStackExtrasActive.value || stackExtrasUnavailable.value) return
  sysExtrasBusy.value = 'all'
  sysTuneMsg.value = ''
  try {
    const res = await sysApi.applySysTuneExtras({
      cake: true,
      route_tune: true,
      quic_reject: true,
    })
    if (res?.status && sysTune.value) {
      sysTune.value = { ...sysTune.value, stack_extras: res.status }
    } else {
      const latest = await sysApi.getSysTune().catch(() => null)
      if (latest) sysTune.value = latest
    }
    notifySysTune(res?.message || '网络栈加速模块已全部开启', 'ok')
  } catch (e) {
    notifySysTune('一键开启加速模块失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    sysExtrasBusy.value = ''
  }
}

async function doSysService(action) {
  if (sysServiceAction.value) return
  const label = action === 'reload' ? '重载配置 (reload)' : action === 'restart' ? '重启引擎 (restart)' : action
  const confirmText =
    action === 'restart'
      ? '确认通过 systemd 重启 honk-core 服务？重启期间网络连接会短暂中断数秒。'
      : '确认通过 systemd 重载 honk-core 配置？'
  if (!confirm(confirmText)) return
  sysServiceAction.value = action
  try {
    const res = await sysApi.runSysService(action)
    if (res?.status) sysServiceStatus.value = res.status
    notify(`honk-core ${label} 已完成`)
    if (action === 'restart') {
      setTimeout(() => {
        doRefreshSysDoctor().catch(() => {})
      }, 1500)
    } else {
      sysApi.getSysDoctor().then((doc) => {
        if (doc) {
          sysDoctor.value = doc
          if (doc.service_status) sysServiceStatus.value = doc.service_status
        }
      }).catch(() => {})
    }
  } catch (e) {
    if (e?.details?.status) sysServiceStatus.value = e.details.status
    const errText = `服务操作「${label}」失败：${e.message || '未知错误'}`
    notify(errText, 'bad')
  } finally {
    sysServiceAction.value = ''
  }
}

async function doDownloadSysBackup() {
  if (sysBackingUp.value) return
  sysBackingUp.value = true
  try {
    const res = await sysApi.downloadSysBackup()
    const okText = `配置归档已开始下载：${res.filename} (${formatByteSize(res.size)})`
    notify(okText)
  } catch (e) {
    const errText = '导出配置归档失败：' + (e.message || '未知错误')
    notify(errText, 'bad')
  } finally {
    sysBackingUp.value = false
  }
}

async function probeMistgateSubscription() {
  if (probingSub.value || !sysAvailable.value) return
  let normalizedUrl = ''
  try {
    normalizedUrl = normalizeMistgateSubscriptionUrl(mistgate.value.subscriptionUrl)
  } catch (e) {
    mistgateConfigTouched.value = true
    mistgateConfigOpen.value = true
    notifyDraft(e.message || '请先填写完整的 Mistgate 订阅链接', 'bad')
    return
  }

  probingSub.value = true
  draftMsg.value = ''
  subProbeResult.value = null
  try {
    const res = await sysApi.fetchSysSubscription({
      url: normalizedUrl,
      ua: mistgateFormatToUa(mistgate.value.format),
      hwid: mistgate.value.hwid,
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
    notifyDraft('订阅探测失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    probingSub.value = false
  }
}

async function loadAll() {
  loading.value = true
  msg.value = ''
  try {
    const [cfg, rt, ver, geo, prov, , , rtMode, rtMem, hostMetrics] = await Promise.all([
      api.config().catch((e) => {
        if (e.status === 401) notify('登录会话已失效，请重新登录', 'warn')
        return null
      }),
      api.runtime().catch(() => null),
      api.version().catch(() => null),
      api.geodataStatus().catch(() => null),
      api.providers().catch(() => null),
      data.refreshCapabilities().catch(() => null),
      data.refreshRuntimeSettings().catch(() => null),
      api.runtimeMode().catch(() => null),
      api.runtimeMemory().catch(() => null),
      getSysMetrics().catch(() => null),
      data.refreshGroups().catch(() => null),
      data.refreshOutbounds().catch(() => null),
      data.refreshLight().catch(() => null),
    ])

    snapshot.value = cfg
    runtimeInfo.value = rt
    runtimeModeInfo.value = rtMode && typeof rtMode === 'object' ? rtMode : null
    if (rt) data.runtime = rt
    if (rtMem && typeof rtMem === 'object') {
      runtimeMemInfo.value = rtMem
      data.memory = rtMem
    }
    if (hostMetrics && typeof hostMetrics === 'object') {
      sysMetrics.value = hostMetrics
    }
    versionInfo.value = ver
    geodataInfo.value = geo
    providersList.value = prov?.providers || (Array.isArray(prov) ? prov : [])

    checkCoreUpdate(ver?.engine?.version || engineVer.value)
      .then((u) => {
        coreUpdateInfo.value = u
      })
      .catch(() => {})

    fetchUiMeta()
      .then((m) => {
        if (m?.console_title) {
          const synced = setConsoleTitle(m.console_title)
          consoleNameDraft.value = synced
        }
      })
      .catch(() => {})

    probeSysControlPlane().catch(() => {})

    await data.refreshNodes().catch(() => {})
    const subProv = providersList.value.find((p) => p.kind === 'subscription' || p.name === 'mistgate')
    const cfgSub = extractSubscriptionFromConfig(cfg)
    const nextMg = { ...mistgate.value }
    if (cfgSub?.url) {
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
    if (nextMg.subscriptionUrl) {
      try {
        saveMistgateConfig(localStorage, nextMg)
      } catch {}
    }

    if (cfg) {
      const parsed = readSettings(cfg)
      const vals = {}
      for (const f of parsed) {
        vals[f.key] = f.value
      }
      form.value = { ...vals }
      baseline.value = { ...vals }
    }
  } finally {
    loading.value = false
  }
}

function resetForm() {
  form.value = { ...baseline.value }
  notify('已还原未保存的修改')
}

async function saveGlobalConfig() {
  if (saving.value || !isDirty.value || !snapshot.value) return
  saving.value = true
  msg.value = ''
  try {
    const updatedConfig = await saveSettings(api, snapshot.value, form.value)
    snapshot.value = updatedConfig
    const parsed = readSettings(updatedConfig)
    const vals = {}
    for (const f of parsed) {
      vals[f.key] = f.value
    }
    form.value = { ...vals }
    baseline.value = { ...vals }
    notify('运行参数已成功保存并校验生效！')
    runtimeInfo.value = await api.runtime().catch(() => runtimeInfo.value)
  } catch (e) {
    notify('保存失败：' + (e.message || '配置未通过校验'), 'bad')
  } finally {
    saving.value = false
  }
}

const operationsAvailable = computed(
  () => data.capabilities?.resources?.operations?.available !== false
)
const lifecycleState = computed(
  () => runtimeInfo.value?.lifecycle?.state || data.lifecycleState || 'running'
)
const isSuspended = computed(() => String(lifecycleState.value).toLowerCase() === 'suspended')

const activeSubProvider = computed(
  () =>
    providersList.value.find((p) => p.kind === 'subscription' || p.name === 'mistgate') ||
    providersList.value[0] ||
    null
)

async function doReload() {
  if (reloading.value) return
  if (!confirm('确认热重载网关配置？可能会短暂影响已有数据流。')) return
  reloading.value = true
  try {
    const op = await api.reloadConfig()
    await confirmOperation(api, op)
    notify('网关配置已热重载成功')
    await loadAll()
  } catch (e) {
    notify('重载失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    reloading.value = false
  }
}

async function doToggleLifecycle() {
  if (togglingLifecycle.value || !operationsAvailable.value) return
  const suspending = !isSuspended.value
  if (
    suspending &&
    !confirm('确认挂起代理数据面？挂起期间流量将不再经由代理转发，可随时一键恢复。')
  ) {
    return
  }
  togglingLifecycle.value = true
  try {
    if (suspending) {
      await data.suspendEngine()
      notify('代理已挂起')
    } else {
      await data.resumeEngine()
      notify('代理已恢复运行')
    }
    const rt = await api.runtime().catch(() => null)
    if (rt) {
      runtimeInfo.value = rt
      data.runtime = rt
    }
  } catch (e) {
    notify(`${suspending ? '挂起' : '恢复'}失败：${e.message || '未知错误'}`, 'bad')
  } finally {
    togglingLifecycle.value = false
  }
}

async function doExportConfig() {
  if (exportingCfg.value) return
  exportingCfg.value = true
  try {
    const exported = await api.exportConfig()
    const content =
      exported && typeof exported === 'object' && typeof exported.raw === 'string' && Object.keys(exported).length === 1
        ? exported.raw
        : JSON.stringify(exported ?? {}, null, 2)
    const blob = new Blob([content], { type: 'application/json;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const now = new Date()
    const stamp = [
      now.getFullYear(),
      String(now.getMonth() + 1).padStart(2, '0'),
      String(now.getDate()).padStart(2, '0'),
      '-',
      String(now.getHours()).padStart(2, '0'),
      String(now.getMinutes()).padStart(2, '0'),
      String(now.getSeconds()).padStart(2, '0'),
    ].join('')
    const a = document.createElement('a')
    a.href = url
    a.download = `honk-config-${stamp}.json`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    notify('配置已导出为 JSON 文件')
  } catch (e) {
    notify('导出配置失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    exportingCfg.value = false
  }
}

async function doRefreshProvider(prov) {
  if (!prov?.id || refreshingProvId.value) return
  refreshingProvId.value = prov.id
  try {
    const res = await api.refreshProvider(prov.id)
    const opId = res?.operation_id || res?.id
    if (opId) await api.waitOperation(opId, { retryAfter: res?.retryAfter })
    const provResp = await api.providers().catch(() => null)
    providersList.value = provResp?.providers || (Array.isArray(provResp) ? provResp : [])
    await Promise.allSettled([data.refreshProviders(), data.refreshNodes()])
    notify(`订阅「${prov.name || prov.id}」已刷新`)
  } catch (e) {
    notify('刷新订阅失败：' + (e.message || '未知错误'), 'bad')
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
    const provResp = await api.providers().catch(() => null)
    providersList.value = provResp?.providers || (Array.isArray(provResp) ? provResp : [])
    await Promise.allSettled([data.refreshProviders(), data.refreshNodes(), data.refreshGroups()])
    notifyDraft(`已删除订阅源「${prov.name || prov.id}」`, 'ok')
    notify(`已删除订阅源「${prov.name || prov.id}」`)
  } catch (e) {
    notifyDraft('删除订阅失败：' + (e.message || '未知错误'), 'bad')
    notify('删除订阅失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    deletingProvId.value = ''
  }
}

/* ---------- 后端能力矩阵 (GET /api/v1/capabilities) ---------- */
function resolveCapFlag(val) {
  if (typeof val === 'boolean') return val ? 'ok' : 'off'
  if (val && typeof val === 'object') {
    if (Array.isArray(val)) return val.length > 0 ? 'ok' : 'off'
    if (typeof val.available === 'boolean') return val.available ? 'ok' : 'off'
    if (typeof val.enabled === 'boolean') return val.enabled ? 'ok' : 'off'
    if (typeof val.writable === 'boolean') return val.writable ? 'ok' : 'off'
    if (typeof val.supported === 'boolean') return val.supported ? 'ok' : 'off'
    return Object.keys(val).length > 0 ? 'ok' : 'unknown'
  }
  return 'unknown'
}

function firstCapStatus(candidates) {
  for (const c of candidates) {
    if (c === undefined || c === null) continue
    const st = resolveCapFlag(c)
    if (st !== 'unknown') return st
  }
  return 'unknown'
}

const capabilityBadges = computed(() => {
  const caps = data.capabilities
  const res = caps?.resources || {}
  const rec = caps?.recorders || {}
  const feat = caps?.features || {}
  const streams = caps?.streams || caps?.sse || {}
  const exts = caps?.extensions

  const hasXHonk = (() => {
    if (Array.isArray(exts)) {
      return exts.some((e) => String(e).toLowerCase().includes('honk'))
    }
    if (exts && typeof exts === 'object') {
      if ('x-honk' in exts) return exts['x-honk']
      if ('honk' in exts) return exts.honk
    }
    return undefined
  })()

  const items = [
    {
      key: 'config_writable',
      label: '配置写入',
      status: firstCapStatus([
        res.config?.writable,
        caps?.config?.writable,
        feat.config_write,
        res.config?.available,
      ]),
    },
    {
      key: 'operations',
      label: '运维控制',
      status: firstCapStatus([
        res.operations?.available,
        caps?.operations?.available,
        feat.operations,
      ]),
    },
    {
      key: 'sse_logs',
      label: 'SSE 日志流',
      status: firstCapStatus([
        res.logs?.available,
        streams.logs?.available ?? streams.logs,
        rec.logs?.available,
        feat.logs,
      ]),
    },
    {
      key: 'sse_events',
      label: 'SSE 事件流',
      status: firstCapStatus([
        res.events?.available,
        streams.events?.available ?? streams.events,
        feat.events,
      ]),
    },
    {
      key: 'flows',
      label: 'Flows 流记录',
      status: firstCapStatus([
        res.flows?.available,
        rec.flows?.available ?? rec.flows,
        feat.flows,
      ]),
    },
    {
      key: 'dns_log',
      label: 'DNS 日志记录',
      status: firstCapStatus([
        res.dns_log?.available,
        res['dns/log']?.available,
        res.dns?.log?.available,
        rec.dns_log?.available ?? rec.dns_log,
        feat.dns_log,
      ]),
    },
    {
      key: 'x_honk',
      label: 'x-honk 扩展',
      optional: true,
      status: firstCapStatus([
        hasXHonk,
        res['x-honk']?.available,
        feat.x_honk,
      ]),
    },
  ]

  return items
    .filter((item) => !(item.optional && item.status === 'unknown'))
    .map((item) => ({
      ...item,
      text: item.status === 'ok' ? '支持' : item.status === 'off' ? '不可用' : '未知',
    }))
})

const capabilitySupportedCount = computed(
  () => capabilityBadges.value.filter((c) => c.status === 'ok').length
)

/* ---------- 运行模式切换 (GET/PUT /api/v1/x-honk/runtime/mode) ---------- */
const RUNTIME_MODE_LABELS = {
  rule: '规则分流',
  global: '全局代理',
  direct: '全局直连',
  script: '脚本模式',
}

const currentRuntimeMode = computed(() => {
  const m = runtimeModeInfo.value
  if (!m || typeof m !== 'object') return ''
  const raw = m.mode ?? m.current ?? m.runtime_mode ?? ''
  return typeof raw === 'string' ? raw.trim() : ''
})

const runtimeModeSupported = computed(() => Boolean(currentRuntimeMode.value))

const runtimeModeOptions = computed(() => {
  const m = runtimeModeInfo.value || {}
  const rawList = m.supported_modes || m.modes || m.available || m.options
  const base =
    Array.isArray(rawList) && rawList.length
      ? rawList.map((v) => String(v).trim()).filter(Boolean)
      : ['rule', 'global', 'direct']
  const cur = currentRuntimeMode.value
  const list = cur && !base.includes(cur) ? [...base, cur] : base
  return list.map((v) => ({
    value: v,
    label: RUNTIME_MODE_LABELS[v.toLowerCase()] || v,
  }))
})

async function applyRuntimeMode(nextMode) {
  const target = String(nextMode || '').trim()
  if (!target || savingRuntimeMode.value || target === currentRuntimeMode.value) return
  savingRuntimeMode.value = true
  try {
    const res = await api.setRuntimeMode({ mode: target })
    if (res && typeof res === 'object' && (res.mode || res.current || res.runtime_mode)) {
      runtimeModeInfo.value = { ...(runtimeModeInfo.value || {}), ...res }
    } else {
      const fresh = await api.runtimeMode().catch(() => null)
      runtimeModeInfo.value = fresh || { ...(runtimeModeInfo.value || {}), mode: target }
    }
    await data.refreshLight().catch(() => {})
    notify(`运行模式已切换为「${RUNTIME_MODE_LABELS[target.toLowerCase()] || target}」`)
  } catch (e) {
    notify('切换运行模式失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    savingRuntimeMode.value = false
  }
}

/* ---------- 运行时热设置 (GET/PATCH /api/v1/runtime/settings) ---------- */
const rtSettings = computed(() => data.runtimeSettings)

const rtLogLevelInfo = computed(() => {
  const rs = rtSettings.value
  if (!rs || typeof rs !== 'object') return null
  if (rs.log && typeof rs.log === 'object' && 'level' in rs.log) {
    return { nested: true, value: String(rs.log.level || 'info').toLowerCase() }
  }
  if ('log_level' in rs) {
    return { nested: false, value: String(rs.log_level || 'info').toLowerCase() }
  }
  return null
})

const RECORDER_META = [
  { key: 'flows', label: '连接流记录', desc: '记录最近连接流供概览页排查与回溯' },
  { key: 'logs', label: '引擎日志缓冲', desc: '保留运行日志供实时 SSE 流与诊断读取' },
  { key: 'dns_log', label: 'DNS 解析日志', desc: '记录域名解析请求、命中上游与耗时' },
]

const rtRecorderItems = computed(() => {
  const rs = rtSettings.value
  if (!rs || typeof rs !== 'object') return []
  const items = []
  for (const meta of RECORDER_META) {
    const inRecorders = rs.recorders && typeof rs.recorders === 'object' && meta.key in rs.recorders
    const atRoot = meta.key in rs
    if (!inRecorders && !atRoot) continue
    const raw = inRecorders ? rs.recorders[meta.key] : rs[meta.key]
    let shape = 'string'
    let value = raw
    let options = ['off', 'memory']
    if (typeof raw === 'boolean') {
      shape = 'boolean'
    } else if (raw && typeof raw === 'object') {
      if ('mode' in raw) {
        shape = 'object_mode'
        value = raw.mode
        if (Array.isArray(raw.supported_modes) && raw.supported_modes.length) {
          options = raw.supported_modes
        } else if (value && !options.includes(value)) {
          options = ['off', value]
        }
      } else if ('enabled' in raw) {
        shape = 'object_enabled'
        value = !!raw.enabled
      } else {
        continue
      }
    } else if (typeof raw === 'string') {
      shape = 'string'
      if (['on', 'off'].includes(raw)) options = ['off', 'on']
      else if (['enabled', 'disabled'].includes(raw)) options = ['disabled', 'enabled']
      else if (raw === 'ring' || raw === 'ring_buffer') options = ['off', raw]
      else if (raw && !options.includes(raw)) options = ['off', raw]
    } else {
      continue
    }
    items.push({ ...meta, inRecorders, shape, value, options })
  }
  return items
})

async function applyRuntimeLogLevel(level) {
  const info = rtLogLevelInfo.value
  if (!info || savingRtKey.value) return
  savingRtKey.value = 'log.level'
  try {
    const patch = info.nested ? { log: { level } } : { log_level: level }
    await data.updateRuntimeSettings(patch)
    notify(`运行时日志级别已热更新为 ${level}`)
  } catch (e) {
    notify('更新运行时日志级别失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    savingRtKey.value = ''
  }
}

async function applyRuntimeRecorder(item, nextVal) {
  if (!item || savingRtKey.value) return
  savingRtKey.value = item.key
  try {
    let fieldVal = nextVal
    if (item.shape === 'object_mode') fieldVal = { mode: nextVal }
    else if (item.shape === 'object_enabled') fieldVal = { enabled: !!nextVal }
    const patch = item.inRecorders
      ? { recorders: { [item.key]: fieldVal } }
      : { [item.key]: fieldVal }
    await data.updateRuntimeSettings(patch)
    notify(`「${item.label}」热设置已更新`)
  } catch (e) {
    notify(`更新「${item.label}」失败：` + (e.message || '未知错误'), 'bad')
  } finally {
    savingRtKey.value = ''
  }
}

/* ---------- 实时引擎日志 (SSE) ---------- */
const MAX_LOG_LINES = 300
const logLines = ref([])
const logStatus = ref('idle') // idle | connecting | open | reconnecting | error | closed
const logPaused = ref(false)
const logLevelFilter = ref('all')
const logError = ref('')
let logStreamHandle = null
let logSeq = 0

function normalizeLogEntry(ev) {
  const j = ev?.json
  if (j && typeof j === 'object') {
    const level = String(j.level || j.severity || 'info').toLowerCase()
    const time = j.timestamp || j.ts || j.time || ''
    const target = j.target || j.module || j.component || ''
    const message = j.message || j.msg || ev.data || ''
    return {
      seq: ++logSeq,
      time: time ? formatLogTime(time) : formatLogTime(new Date().toISOString()),
      level,
      target,
      message: typeof message === 'string' ? message : JSON.stringify(message),
    }
  }
  const raw = String(ev?.data || '')
  const matched = raw.match(/\b(trace|debug|info|warn|warning|error|fatal)\b/i)
  const rawLvl = matched ? matched[1].toLowerCase() : 'info'
  return {
    seq: ++logSeq,
    time: formatLogTime(new Date().toISOString()),
    level: rawLvl === 'warning' ? 'warn' : rawLvl,
    target: '',
    message: raw,
  }
}

function formatLogTime(ts) {
  try {
    const d = new Date(ts)
    if (Number.isNaN(d.getTime())) return String(ts).slice(0, 19)
    return d.toLocaleTimeString('zh-CN', { hour12: false })
  } catch {
    return ''
  }
}

const logConnected = computed(() =>
  ['connecting', 'open', 'reconnecting'].includes(logStatus.value)
)

const logStatusLabel = computed(() => {
  if (logPaused.value && logConnected.value) return '已暂停'
  switch (logStatus.value) {
    case 'open': return '实时连接中'
    case 'connecting': return '正在连接…'
    case 'reconnecting': return '断线重连中…'
    case 'error': return '连接异常'
    default: return '未连接'
  }
})

const filteredLogLines = computed(() => {
  const f = logLevelFilter.value
  if (f === 'all') return logLines.value
  return logLines.value.filter((l) => {
    if (f === 'warn') return l.level === 'warn' || l.level === 'warning'
    if (f === 'error') return l.level === 'error' || l.level === 'fatal'
    return l.level === f
  })
})

function startLogStream() {
  stopLogStream()
  logPaused.value = false
  logError.value = ''
  logStreamHandle = api.streamLogs({
    onStatus(status, detail) {
      logStatus.value = status
      if (status === 'error' && detail?.message) {
        logError.value = detail.message
      } else if (status === 'open') {
        logError.value = ''
      }
    },
    onEvent(ev) {
      if (logPaused.value) return
      const entry = normalizeLogEntry(ev)
      const next = logLines.value.length >= MAX_LOG_LINES
        ? [...logLines.value.slice(logLines.value.length - MAX_LOG_LINES + 1), entry]
        : [...logLines.value, entry]
      logLines.value = next
    },
  })
}

function stopLogStream() {
  if (logStreamHandle) {
    logStreamHandle.close()
    logStreamHandle = null
  }
  logStatus.value = 'idle'
  logPaused.value = false
}

function toggleLogStream() {
  if (!logConnected.value) {
    startLogStream()
  } else {
    logPaused.value = !logPaused.value
  }
}

function clearLogLines() {
  logLines.value = []
}

/* ---------- 面板与系统日志 (/sys/logs) ---------- */
const LOG_SOURCE_OPTIONS = [
  { id: 'live', label: '内核实时日志 (honk-core)' },
  { id: 'honkd', label: '面板日志 (honkd)' },
  { id: 'honk-core', label: '内核历史日志 (journald)' },
]
const SYS_LOG_LINE_OPTIONS = [100, 200, 500]

const logSource = ref('live') // 'live' | 'honkd' | 'honk-core'
const sysLogLineLimit = ref(200)
const sysLogLines = ref([])
const sysLogCount = ref(0)
const sysLogFile = ref('')
const sysLogLoading = ref(false)
const sysLogLoaded = ref(false)
const sysLogError = ref('')
const sysLogCopied = ref(false)
let sysLogController = null
let sysLogCopyTimer = null

function abortSystemLogFetch() {
  if (sysLogController) {
    sysLogController.abort()
    sysLogController = null
  }
}

async function fetchSystemLogs(targetSource) {
  const src = targetSource || logSource.value
  if (src !== 'honkd' && src !== 'honk-core') return
  abortSystemLogFetch()
  const controller = new AbortController()
  sysLogController = controller
  sysLogLoading.value = true
  sysLogError.value = ''
  try {
    const res = await sysApi.getSystemLogs(src, sysLogLineLimit.value, controller.signal)
    if (sysLogController !== controller || logSource.value !== src) return
    sysLogLines.value = Array.isArray(res?.lines) ? res.lines : []
    sysLogCount.value = typeof res?.count === 'number' ? res.count : sysLogLines.value.length
    sysLogFile.value = res?.log_file || ''
    sysLogLoaded.value = true
  } catch (e) {
    if (e?.name === 'AbortError' || sysLogController !== controller) return
    sysLogError.value = e?.message || '读取系统日志失败'
  } finally {
    if (sysLogController === controller) {
      sysLogLoading.value = false
      sysLogController = null
    }
  }
}

function switchLogSource(src) {
  if (logSource.value === src) {
    if (src !== 'live' && !sysLogLoading.value) fetchSystemLogs(src)
    return
  }
  logSource.value = src
  sysLogCopied.value = false
  if (src === 'live') {
    abortSystemLogFetch()
    sysLogLoading.value = false
    return
  }
  sysLogLines.value = []
  sysLogCount.value = 0
  sysLogFile.value = ''
  sysLogLoaded.value = false
  sysLogError.value = ''
  fetchSystemLogs(src)
}

function classifyRawLogLine(text) {
  const s = String(text || '')
  if (/\b(?:level=(?:error|fatal)|ERROR|FATAL)\b/i.test(s)) return 'is-error'
  if (/\b(?:level=(?:warn|warning)|WARN|WARNING)\b/i.test(s)) return 'is-warn'
  return ''
}

async function copySystemLogs() {
  const content = sysLogLines.value.join('\n')
  if (!content) return
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(content)
    } else {
      const ta = document.createElement('textarea')
      ta.value = content
      ta.setAttribute('readonly', '')
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
    }
    sysLogCopied.value = true
    if (sysLogCopyTimer) clearTimeout(sysLogCopyTimer)
    sysLogCopyTimer = setTimeout(() => {
      sysLogCopied.value = false
    }, 2000)
  } catch (e) {
    notify('复制日志失败：' + (e?.message || '浏览器未授权剪贴板'), 'bad')
  }
}

function downloadSystemLogs() {
  const content = sysLogLines.value.join('\n')
  if (!content) return
  const src = logSource.value === 'honk-core' ? 'honk-core' : 'honkd'
  const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)
  const blob = new Blob([content + '\n'], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  try {
    const a = document.createElement('a')
    a.href = url
    a.download = `${src}-logs-${stamp}.log`
    a.style.display = 'none'
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}

function pushCoreUpgradeLog(text, kind = '') {
  const now = new Date()
  const pad = (n) => String(n).padStart(2, '0')
  const time = `${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`
  coreUpgradeLogs.value = [...coreUpgradeLogs.value.slice(-39), { time, text, kind }]
}

async function doCheckCoreUpdate() {
  if (checkingCoreUpdate.value || upgradingCore.value) return
  checkingCoreUpdate.value = true
  pushCoreUpgradeLog(`开始检查 honk-core 更新（当前 ${engineVer.value}）…`)
  try {
    const check = await checkCoreUpdate(engineVer.value)
    coreUpdateInfo.value = check
    if (check?.has_update && check?.latest) {
      pushCoreUpgradeLog(`发现新版本 ${check.latest}（来源：${check.channel || 'GitHub Releases'}）`, 'ok')
      notify(`检测到新内核版本 ${check.latest}（当前 ${check.current || engineVer.value}）`)
    } else if (check?.core_checked === false) {
      pushCoreUpgradeLog('未能连接上游更新源，请稍后重试', 'warn')
      notify('未能连接上游更新源，请稍后重试', 'warn')
    } else {
      pushCoreUpgradeLog(`当前内核 ${check?.current || engineVer.value} 已是最新版本`, 'ok')
      notify(`当前内核 ${check?.current || engineVer.value} 已是最新版本`)
    }
  } catch (e) {
    const errText = e.message || '无法连接升级服务'
    pushCoreUpgradeLog(`检查更新失败：${errText}`, 'bad')
    notify('检查内核更新失败：' + errText, 'bad')
  } finally {
    checkingCoreUpdate.value = false
  }
}

async function doUpgradeCore() {
  if (upgradingCore.value) return
  upgradingCore.value = true
  msg.value = ''
  coreUpgradeLogs.value = []
  pushCoreUpgradeLog(`校验上游 honk-core 发布版本（当前 ${engineVer.value}）…`)
  try {
    const check = await checkCoreUpdate(engineVer.value)
    coreUpdateInfo.value = check
    if (!check.has_update) {
      pushCoreUpgradeLog('上游未检测到更高版本，向升级服务确认中…')
      const res = await upgradeCore().catch(() => null)
      const infoText = res?.message || `当前内核 ${check.current || engineVer.value} 已是上游最新版本`
      pushCoreUpgradeLog(infoText, 'ok')
      notify(infoText)
      return
    }
    pushCoreUpgradeLog(`目标版本 ${check.latest} 已就绪，等待用户确认…`, 'warn')
    if (
      !confirm(
        `检测到新内核版本 ${check.latest}（当前 ${engineVer.value}），确认立即下载并升级 honk-core？升级期间连接会短暂中断数秒。`
      )
    ) {
      pushCoreUpgradeLog('已取消升级操作')
      return
    }
    pushCoreUpgradeLog(`正在下载并替换 honk-core 至 ${check.latest}，请勿关闭页面…`)
    const res = await upgradeCore()
    if (res.status === 'upgraded') {
      pushCoreUpgradeLog(`内核升级成功：${res.version}，正在重载并同步运行状态…`, 'ok')
      notify(`内核已成功升级至 ${res.version}，正在同步运行状态…`)
      await loadAll()
      pushCoreUpgradeLog('运行状态与版本信息同步完成', 'ok')
    } else {
      const doneText = res.message || `当前内核 ${engineVer.value} 已是最新版本`
      pushCoreUpgradeLog(doneText, 'ok')
      notify(doneText)
    }
  } catch (e) {
    const errText = e.message || '无法连接升级服务或上游发布源'
    pushCoreUpgradeLog(`升级失败：${errText}`, 'bad')
    notify('内核升级失败：' + errText, 'bad')
  } finally {
    upgradingCore.value = false
  }
}

async function doUpdateGeo() {
  if (updatingGeo.value) return
  if (!confirm('确认从网络下载并更新 GeoIP / GeoSite 规则库？')) return
  updatingGeo.value = true
  try {
    const op = await api.updateGeodata()
    await confirmOperation(api, op)
    notify('规则库已更新完毕')
    const [geo, up] = await Promise.all([
      api.geodataStatus().catch(() => null),
      checkCoreUpdate(engineVer.value).catch(() => coreUpdateInfo.value),
    ])
    geodataInfo.value = geo
    coreUpdateInfo.value = up
  } catch (e) {
    notify('更新规则库失败：' + (e.message || '下载超时或网络错误'), 'bad')
  } finally {
    updatingGeo.value = false
  }
}

function formatCnIpDateTime(raw) {
  if (!raw) return ''
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return String(raw)
  const pad = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const cnIpInfo = computed(() => sysDnsEngine.value?.cn_ip || null)
const cnIpGuardActive = computed(() => Boolean(cnIpInfo.value?.guard_active))
const cnIpEntryCountText = computed(() => {
  const count = Number(cnIpInfo.value?.entry_count || 0)
  return count > 0 ? `${count.toLocaleString('en-US')} 条中国 IPv4 段` : '暂无 CN IP 列表'
})
const cnIpAutoUpdateEnabled = computed(() => sysDnsEngine.value?.config?.cn_ip_auto_update !== false)
const cnIpModifiedText = computed(() => formatCnIpDateTime(cnIpInfo.value?.modified_at))

const upgradeSummary = computed(() =>
  computeUpgradeSummary({
    coreUpdateInfo: coreUpdateInfo.value,
    geodataInfo: geodataInfo.value,
    dnsEngine: sysDnsEngine.value,
  })
)

const consoleHasUpdate = computed(() => upgradeSummary.value.totalUpdates > 0)

async function doToggleCnIpSetting(field, checked) {
  if (savingCnIpSwitch.value || !sysDnsEngine.value) return
  const cfg = sysDnsEngine.value.config || {}
  savingCnIpSwitch.value = true
  try {
    const payload = {
      cn_upstreams: Array.isArray(cfg.cn_upstreams) ? cfg.cn_upstreams : ['223.5.5.5', '119.29.29.29'],
      remote_upstreams: Array.isArray(cfg.remote_upstreams)
        ? cfg.remote_upstreams
        : ['https://1.1.1.1/dns-query', 'https://8.8.8.8/dns-query'],
      cache_size_cn: cfg.cache_size_cn ?? 65536,
      cache_size_remote: cfg.cache_size_remote ?? 131072,
      lazy_cache_ttl: cfg.lazy_cache_ttl ?? 86400,
      cn_ip_guard: cfg.cn_ip_guard !== false,
      cn_fallback_threshold_ms: cfg.cn_fallback_threshold_ms || 150,
      cn_ip_auto_update: cfg.cn_ip_auto_update !== false,
      warmup_packs: Array.isArray(cfg.warmup_packs) ? [...cfg.warmup_packs] : [],
      custom_warmup_domains: Array.isArray(cfg.custom_warmup_domains) ? [...cfg.custom_warmup_domains] : [],
      [field]: Boolean(checked),
    }
    const st = await sysApi.updateSysDnsEngineConfig(payload)
    if (st && typeof st === 'object') {
      sysDnsEngine.value = st
    }
    const label = field === 'cn_ip_guard' ? 'CN IP 防污染开关' : 'CN IP 每日自动更新'
    notify(`${label}已${checked ? '开启' : '关闭'}`, 'ok')
  } catch (e) {
    notify('保存 CN IP 配置失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    savingCnIpSwitch.value = false
  }
}

async function doCheckAllUpdates() {
  if (checkingAllUpdates.value || checkingCoreUpdate.value) return
  checkingAllUpdates.value = true
  try {
    const [check, geo, dnsEng] = await Promise.all([
      checkCoreUpdate(engineVer.value),
      api.geodataStatus().catch(() => null),
      sysAvailable.value ? sysApi.getSysDnsEngine().catch(() => null) : Promise.resolve(null),
    ])
    if (check) coreUpdateInfo.value = check
    if (geo) geodataInfo.value = geo
    if (dnsEng) sysDnsEngine.value = dnsEng

    const updates = []
    if (check?.has_update) updates.push(`内核可升至 ${check.latest || '新版本'}`)
    if (check?.geodata?.has_update) updates.push('分流规则库有更新')
    if (updates.length) {
      notify(`检测到可用更新：${updates.join('、')}`)
    } else if (check?.core_checked === false) {
      notify('未能连接上游更新源，请稍后重试', 'warn')
    } else {
      notify('内核与规则库均已是最新版本')
    }
  } catch (e) {
    notify('检查更新失败：' + (e.message || '无法连接更新服务'), 'bad')
  } finally {
    checkingAllUpdates.value = false
  }
}

async function doUpdateCnIp() {
  if (updatingCnIp.value) return
  updatingCnIp.value = true
  try {
    const res = await sysApi.updateSysDnsEngineCnIp()
    const countPart = res?.entry_count ? `${Number(res.entry_count).toLocaleString('en-US')} 条 CN IPv4 段` : ''
    const restartPart = res?.restarted ? '，已重启 mosdns 生效' : ''
    const fallbackText = res?.unchanged
      ? `CN IP 列表已是最新（${countPart}）`
      : `CN IP 列表已更新（${countPart}）${restartPart}`
    notify(res?.message || fallbackText, 'ok')
    await refreshDnsEngineOnly()
  } catch (e) {
    notify('更新 CN IP 列表失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    updatingCnIp.value = false
  }
}

function toggleCompact() {
  localStorage.setItem('honk.compact', String(compactView.value))
  document.documentElement.classList.toggle('compact', compactView.value)
}

function saveMistgate() {
  try {
    const saved = saveMistgateConfig(localStorage, mistgate.value)
    mistgate.value = saved
    if (saved.subscriptionUrl) {
      try {
        const u = new URL(saved.subscriptionUrl)
        managerDraft.value = saveManagementDraft(localStorage, u.origin)
      } catch {
        // ignore if origin draft not applicable
      }
    }
    notifyDraft('Mistgate 订阅与共存策略已保存', 'ok')
  } catch (e) {
    notifyDraft(e.message || '请输入有效的 Mistgate 订阅链接', 'bad')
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

  syncingSub.value = true
  draftMsg.value = ''
  try {
    const targetUa = mistgateFormatToUa(mistgate.value.format)
    const saved = saveMistgateConfig(localStorage, {
      ...mistgate.value,
      subscriptionUrl: normalizedUrl,
    })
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

    // 2. 重新读取 /api/v1/providers 获取真实的 Provider UUID（honk-core 刷新接口要求 UUID 而非名称 'mistgate'）
    let provResp = await api.providers().catch(() => null)
    let list = provResp?.providers || (Array.isArray(provResp) ? provResp : [])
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
      providersList.value = pList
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
    await Promise.allSettled([data.refreshGroups(), data.refreshConfig(), data.refreshNodes()])

    const realUserinfo = providerTrafficToUserinfo(latestSub) || mistgate.value.userinfo
    const nowStr = new Date().toLocaleString('zh-CN', { hour12: false })
    mistgate.value = saveMistgateConfig(localStorage, {
      ...mistgate.value,
      userinfo: realUserinfo,
      lastSyncedAt: nowStr,
      profileTitle: mistgate.value.profileTitle || 'Mistgate · 边缘网关订阅',
      announce:
        mistgate.value.announce ||
        '支持 VLESS REALITY / Hysteria2 节点同步，已保留本地手动 VMess 节点共存。',
    })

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
    notify(`Mistgate 订阅同步完成，${pulledCount} 个订阅节点已并入 Proxy 主组`)
  } catch (e) {
    notifyDraft('订阅拉取失败：' + (e.message || '请检查订阅链接在 142 网关上是否可访问'), 'bad')
    notify('订阅拉取失败：' + (e.message || '未知错误'), 'bad')
  } finally {
    syncingSub.value = false
  }
}

async function doLogout() {
  if (!confirm('确认退出当前登录？')) return
  try {
    await api.logout()
  } catch {
    // ignore
  }
  auth.signOut()
  router.push('/login')
}

/* ---------- 枚举与辅助计算 ---------- */
const logLevels = [
  { v: 'trace', label: 'Trace' },
  { v: 'debug', label: 'Debug' },
  { v: 'info', label: 'Info' },
  { v: 'warn', label: 'Warn' },
  { v: 'error', label: 'Error' },
  { v: 'fatal', label: 'Fatal' },
]
const logHints = {
  trace: '追踪每个数据包与内部函数调用细节，仅用于深度排障',
  debug: '输出详细调试信息，便于定位分流与连接问题',
  info: '常规运行日志，兼顾可观测性与系统开销（推荐）',
  warn: '仅记录异常警告与潜在风险事件',
  error: '仅记录导致连接或操作失败的错误',
  fatal: '仅记录导致核心进程退出的致命错误',
}
const dialModes = [
  { v: 'domain', label: 'Domain', hint: '使用嗅探到的域名建立出站连接，交由远端解析（推荐）' },
  { v: 'ip', label: 'IP', hint: '直接使用目标 IP 建立出站连接，不做域名重置' },
  { v: 'domain+', label: 'Domain+', hint: '域名拨号并忽略连接目标 IP 校验，适合特殊 CDN 场景' },
  { v: 'domain++', label: 'Domain++', hint: '强制使用嗅探域名重新路由并拨号' },
]
const logHint = computed(() => logHints[form.value.log_level] || '')
const dialHint = computed(() => dialModes.find((m) => m.v === form.value.dial_mode)?.hint || '')

const LEGACY_CONSOLE_TABS = new Set(['maintenance', 'appearance', 'session'])
const PIPELINE_DRAWERS = new Set(['host', 'general', 'dns', 'subscription'])

const pipelineQuickTabs = [
  { id: 'host', step: '01', label: '宿主机调优' },
  { id: 'general', step: '02', label: '数据面内核' },
  { id: 'dns', step: '03', label: 'DNS 引擎' },
  { id: 'subscription', step: '04', label: '代理出站' },
]

const activePipelineNode = computed(() =>
  PIPELINE_DRAWERS.has(activeDrawer.value) ? activeDrawer.value : ''
)

const hostKernelHasUpdate = computed(() => {
  if (!sysAvailable.value || !sysKernel.value) return false
  if (typeof sysKernel.value.upgrade_available === 'boolean') {
    return sysKernel.value.upgrade_available
  }
  return !isRunningXanmod.value && Boolean(sysKernel.value.recommended_package)
})

const hostMemChipText = computed(() => {
  if (memMetricsReady.value) {
    const m = sysMetrics.value.memory
    const usedBytes = Number(m.used_bytes) || 0
    const totalBytes = Number(m.total_bytes) || 0
    const totalG = totalBytes / 1073741824
    if (totalG >= 1) {
      return `${(usedBytes / 1073741824).toFixed(1)}/${totalG.toFixed(1)}G`
    }
    return `${Math.round(usedBytes / 1048576)}/${Math.round(totalBytes / 1048576)}M`
  }
  return `MEM ${memPctText.value}`
})

const tracePillText = computed(() => {
  if (tracedClientIp.value) return `追踪终端: ${tracedClientIp.value}`
  if (reverseEgress.value) return `反查出站: ${reverseEgress.value.toUpperCase()}`
  return ''
})

const EGRESS_DRAWER_LABELS = {
  proxy: 'Proxy 代理出站反查',
  direct: 'Direct 直连出站反查',
  dns: 'DNS 解析旁路反查',
  block: 'Block 策略拦截反查',
}

const drawerMeta = computed(() => {
  switch (activeDrawer.value) {
    case 'host':
      return {
        kicker: '01 · HOST TUNING',
        step: '01',
        title: '宿主机调优与内核',
        sub: 'honkd 控制面体检、TCP 拥塞与网络栈加速、宿主机 Linux 内核升级',
      }
    case 'general':
      return {
        kicker: '02 · DATAPLANE CORE',
        step: '02',
        title: '数据面内核 (honk-core)',
        sub: '全局运行参数、运行时热调整与核心 / Geo 规则库升级',
      }
    case 'dns':
      return {
        kicker: '03 · DNS ENGINE',
        step: '03',
        title: 'DNS 引擎 (mosdns)',
        sub: 'CN IP 防污染规则库、国内外分流上游与缓存预热管理',
      }
    case 'subscription':
      return {
        kicker: '04 · PROXY & SUBSCRIPTION',
        step: '04',
        title: '代理出站 & Mistgate 订阅',
        sub: 'Mistgate 订阅同步、VLESS/HY2 与本地 VMess 共存管理',
      }
    case 'basic':
      return {
        kicker: 'GENERAL SETTINGS',
        step: '常规',
        title: '常规设置',
        sub: '网关运行控制、控制台品牌名称与登录会话',
      }
    case 'upgrade':
      return {
        kicker: 'UPGRADE CENTER',
        step: '升级',
        title: '核心与规则库升级中心',
        sub: '统一管理 honk-core、GeoData 分流库、mosdns CN IP 库与宿主机内核',
      }
    case 'netbird':
      return {
        kicker: 'NETBIRD MESH · EXIT NODE',
        step: '组网',
        title: 'NetBird 异地组网',
        sub: '自建管理端接入、远程设备借道 VLESS 出海（场景 B）与防回环规则联动',
      }
    case 'diagnostics':
      return {
        kicker: 'DIAGNOSTICS & LOGS',
        step: '诊断',
        title: '日志与诊断',
        sub: '实时引擎日志流、系统控制面日志检索与后端能力矩阵',
      }
    case 'console':
      return {
        kicker: 'CONSOLE & MAINTENANCE',
        step: '运维',
        title: '维护与控制台',
        sub: '服务热重载、代理启停、配置备份、界面偏好与登录会话',
      }
    case 'trace':
      if (tracedClientIp.value) {
        return {
          kicker: 'CLIENT TRACE',
          step: '追踪',
          title: `终端流向追踪 · ${tracedClientIp.value}`,
          sub: '局域网终端实时活跃连接、流量统计与出站命中明细',
        }
      }
      return {
        kicker: 'EGRESS REVERSE LOOKUP',
        step: '反查',
        title: EGRESS_DRAWER_LABELS[reverseEgress.value] || '出站来源反查',
        sub: '按出站通道反向定位命中的局域网来源终端与活跃连接',
      }
    default:
      return { kicker: '', step: '', title: '', sub: '' }
  }
})

async function refreshDnsEngineOnly() {
  try {
    const eng = await sysApi.getSysDnsEngine()
    if (eng) sysDnsEngine.value = eng
  } catch (_) {}
}

function handleDnsEngineChanged(_action, nextEngine) {
  if (nextEngine && typeof nextEngine === 'object') {
    sysDnsEngine.value = nextEngine
  } else {
    refreshDnsEngineOnly()
  }
}

const activeNodeDisplayName = computed(() => {
  const node = data.activeNode
  if (!node?.name) return '自动调度'
  return formatNodeDisplayName(node.name)
})

function openDrawer(tabId, opts = {}) {
  if (!tabId) return
  const target = LEGACY_CONSOLE_TABS.has(tabId) ? 'console' : tabId
  if (DEBUG_ONLY_DRAWERS.has(target) && !debugMode.value) {
    return
  }
  if (target !== 'trace') {
    tracedClientIp.value = ''
    reverseEgress.value = ''
  }
  if (target === 'general' && opts.subTab) {
    generalSubTab.value = opts.subTab
  }
  activeDrawer.value = target
  if (target === 'host' && opts.openKernel) {
    sysKernelPanelOpen.value = true
    nextTick(() => {
      hostKernelSectionEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    })
  }
}

watch(
  () => route.query?.tab,
  (t) => {
    if (!t) return
    const key = String(t)
    openDrawer(key)
  },
  { immediate: true }
)

watch(
  () => route.query?.client,
  (ip) => {
    if (!ip) return
    settingsViewMode.value = 'topology'
    handleTraceClient(String(ip))
  },
  { immediate: true }
)

function closeDrawer() {
  if (activeDrawer.value === 'trace') {
    tracedClientIp.value = ''
    reverseEgress.value = ''
  }
  if (settingsViewMode.value === 'topology') {
    activeDrawer.value = ''
  }
}

function handleTopologyNavigate(tabId) {
  if (!tabId) return
  openDrawer(tabId)
}

function handleTraceClient(ip) {
  if (!ip) return
  if (tracedClientIp.value === ip && activeDrawer.value === 'trace') {
    handleClearFocus()
    return
  }
  reverseEgress.value = ''
  tracedClientIp.value = ip
  activeDrawer.value = 'trace'
}

function handleReverseEgress(kind) {
  if (!kind) return
  if (reverseEgress.value === kind && activeDrawer.value === 'trace') {
    handleClearFocus()
    return
  }
  tracedClientIp.value = ''
  reverseEgress.value = kind
  activeDrawer.value = 'trace'
}

function handleClearFocus() {
  tracedClientIp.value = ''
  reverseEgress.value = ''
  if (activeDrawer.value === 'trace') {
    activeDrawer.value = ''
  }
}

function handleCanvasBlankClick() {
  tracedClientIp.value = ''
  reverseEgress.value = ''
  activeDrawer.value = ''
}

function handleFullscreenChange() {
  if (typeof document === 'undefined') return
  const active = Boolean(document.fullscreenElement && document.fullscreenElement === appEl.value)
  if (active) {
    isFullscreen.value = true
    cssFullscreenFallback.value = false
  } else if (!cssFullscreenFallback.value) {
    isFullscreen.value = false
  }
  nextTick(() => topoRef.value?.fitView?.())
}

async function toggleFullscreen() {
  if (typeof document === 'undefined') return
  if (cssFullscreenFallback.value) {
    cssFullscreenFallback.value = false
    isFullscreen.value = false
    nextTick(() => topoRef.value?.fitView?.())
    return
  }
  if (document.fullscreenElement) {
    try {
      await document.exitFullscreen()
    } catch {
      isFullscreen.value = false
    }
    nextTick(() => topoRef.value?.fitView?.())
    return
  }
  const el = appEl.value
  if (el?.requestFullscreen) {
    try {
      await el.requestFullscreen()
      isFullscreen.value = true
      nextTick(() => topoRef.value?.fitView?.())
      return
    } catch {
      // fall through to CSS fullscreen fallback
    }
  }
  cssFullscreenFallback.value = true
  isFullscreen.value = true
  nextTick(() => topoRef.value?.fitView?.())
}

function openHostKernelUpgrade() {
  openDrawer('host', { openKernel: true })
}

function openDnsDrawerFromUpgrade() {
  openDrawer('dns')
}

function handleDrawerKeydown(e) {
  if (e.key !== 'Escape') return
  if (activeDrawer.value) {
    closeDrawer()
  } else if (tracedClientIp.value || reverseEgress.value) {
    handleClearFocus()
  } else if (cssFullscreenFallback.value) {
    cssFullscreenFallback.value = false
    isFullscreen.value = false
    nextTick(() => topoRef.value?.fitView?.())
  }
}

watch(activeDrawer, (tab, prevTab) => {
  if (LEGACY_CONSOLE_TABS.has(tab)) {
    activeDrawer.value = 'console'
    return
  }
  if (tab === 'host' && kernelJob.value?.logs?.length) {
    scrollKernelLogsToBottom()
  }
  if (tab === 'diagnostics') {
    if (logSource.value === 'live' && !logConnected.value) {
      startLogStream()
    }
  } else if (prevTab === 'diagnostics' && logConnected.value) {
    stopLogStream()
  }
})
const connTotal = computed(() => runtimeInfo.value?.traffic?.connections?.total ?? '0')
const datapathText = computed(() => {
  const d = runtimeInfo.value?.datapath || data.runtime?.datapath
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
const geoUpdated = computed(() => {
  const t = geodataInfo.value?.assets?.map((a) => a.updated_at || a.modified_at).filter(Boolean).sort().pop()
  if (!t) return ''
  const d = new Date(t)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleString('zh-CN', { hour12: false })
})

/* ---------- 宿主机实时 CPU / 内存指标与 3s 轮询 ---------- */
function metricLevelClass(pct) {
  if (pct == null || !Number.isFinite(pct)) return ''
  if (pct > 85) return 'bad'
  if (pct >= 60) return 'warn'
  return 'ok'
}

function formatHostMemBytes(bytes) {
  const n = Number(bytes)
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  if (n >= 1073741824) return `${(n / 1073741824).toFixed(1)} GB`
  if (n >= 1048576) return `${Math.round(n / 1048576)} MB`
  if (n >= 1024) return `${Math.round(n / 1024)} KB`
  return `${Math.round(n)} B`
}

const cpuMetricsReady = computed(() =>
  Boolean(sysMetrics.value?.available && sysMetrics.value?.cpu)
)
const cpuUsagePct = computed(() => {
  if (!cpuMetricsReady.value) return null
  const v = Number(sysMetrics.value.cpu.usage_pct)
  return Number.isFinite(v) ? Math.max(0, Math.min(100, v)) : null
})
const cpuPctText = computed(() =>
  cpuUsagePct.value == null ? '—' : `${cpuUsagePct.value.toFixed(1)}%`
)
const cpuLevelClass = computed(() => metricLevelClass(cpuUsagePct.value))
const cpuBarWidth = computed(() =>
  cpuUsagePct.value == null ? '0%' : `${cpuUsagePct.value.toFixed(1)}%`
)
const cpuSubText = computed(() => {
  if (!cpuMetricsReady.value) {
    return sysAvailable.value ? '指标采集中…' : '宿主机指标不可用'
  }
  const c = sysMetrics.value.cpu
  const l1 = Number.isFinite(Number(c.load1)) ? Number(c.load1).toFixed(2) : '—'
  const l5 = Number.isFinite(Number(c.load5)) ? Number(c.load5).toFixed(2) : '—'
  const cores = Number(c.cores) > 0 ? `${c.cores} 核` : ''
  return cores ? `负载 ${l1} / ${l5} · ${cores}` : `负载 ${l1} / ${l5}`
})

const memMetricsReady = computed(() =>
  Boolean(
    sysMetrics.value?.available &&
      sysMetrics.value?.memory &&
      Number(sysMetrics.value.memory.total_bytes) > 0
  )
)
const memUsedPct = computed(() => {
  if (!memMetricsReady.value) return null
  const v = Number(sysMetrics.value.memory.used_pct)
  return Number.isFinite(v) ? Math.max(0, Math.min(100, v)) : null
})
const memPctText = computed(() =>
  memUsedPct.value == null ? '—' : `${memUsedPct.value.toFixed(1)}%`
)
const memLevelClass = computed(() => metricLevelClass(memUsedPct.value))
const memBarWidth = computed(() =>
  memUsedPct.value == null ? '0%' : `${memUsedPct.value.toFixed(1)}%`
)
const honkCoreRssBytes = computed(() => {
  const src = runtimeMemInfo.value || data.memory
  const raw = src?.process?.rss_bytes ?? src?.rss_bytes ?? 0
  const n = Number(raw)
  return Number.isFinite(n) && n > 0 ? n : 0
})
const memSubText = computed(() => {
  const coreSuffix =
    honkCoreRssBytes.value > 0 ? ` · 内核 ${formatHostMemBytes(honkCoreRssBytes.value)}` : ''
  if (!memMetricsReady.value) {
    if (honkCoreRssBytes.value > 0) {
      return `内核 ${formatHostMemBytes(honkCoreRssBytes.value)}`
    }
    return sysAvailable.value ? '指标采集中…' : '宿主机指标不可用'
  }
  const m = sysMetrics.value.memory
  return `已用 ${formatHostMemBytes(m.used_bytes)} / ${formatHostMemBytes(m.total_bytes)}${coreSuffix}`
})

let metricsPollTimer = null
let metricsPollTick = 0
let metricsAbortController = null

function abortMetricsFetch() {
  if (metricsAbortController) {
    try {
      metricsAbortController.abort()
    } catch {
      // ignore
    }
    metricsAbortController = null
  }
}

async function fetchHostMetricsAndRuntime({ includeSlow = false } = {}) {
  if (typeof document !== 'undefined' && document.hidden) return
  abortMetricsFetch()
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  metricsAbortController = ctrl

  const tasks = [
    getSysMetrics(ctrl?.signal)
      .then((res) => {
        if (res && typeof res === 'object') {
          sysMetrics.value = res
        }
      })
      .catch(() => {}),
    api
      .runtimeMemory()
      .then((mem) => {
        if (mem && typeof mem === 'object') {
          runtimeMemInfo.value = mem
          data.memory = mem
        }
      })
      .catch(() => {}),
    api
      .runtime('summary')
      .then((rt) => {
        if (rt && typeof rt === 'object') {
          runtimeInfo.value = rt
          data.runtime = rt
        }
      })
      .catch(() => {}),
  ]

  if (includeSlow) {
    tasks.push(
      data.refreshGroups().catch(() => {}),
      data.refreshOutbounds().catch(() => {})
    )
    if (sysAvailable.value) {
      tasks.push(
        sysApi
          .getSysTune()
          .then((tune) => {
            if (tune) {
              sysTune.value = tune
              syncTuneDraftsFromStatus(tune)
            }
          })
          .catch(() => {}),
        sysApi
          .getSysDnsEngine()
          .then((eng) => {
            if (eng) sysDnsEngine.value = eng
          })
          .catch(() => {})
      )
    }
  }

  await Promise.allSettled(tasks)
  if (metricsAbortController === ctrl) {
    metricsAbortController = null
  }
}

function startMetricsPolling() {
  stopMetricsPolling()
  metricsPollTick = 0
  metricsPollTimer = setInterval(() => {
    if (typeof document !== 'undefined' && document.hidden) return
    metricsPollTick += 1
    fetchHostMetricsAndRuntime({ includeSlow: metricsPollTick % 5 === 0 })
  }, 3000)
}

function stopMetricsPolling() {
  if (metricsPollTimer) {
    clearInterval(metricsPollTimer)
    metricsPollTimer = null
  }
  abortMetricsFetch()
}

function handleMetricsVisibilityChange() {
  if (typeof document === 'undefined') return
  if (document.hidden) {
    abortMetricsFetch()
  } else {
    fetchHostMetricsAndRuntime({ includeSlow: false })
  }
}

onMounted(() => {
  loadAll()
  startMetricsPolling()
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', handleMetricsVisibilityChange)
    document.addEventListener('fullscreenchange', handleFullscreenChange)
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', handleDrawerKeydown)
  }
})

onBeforeUnmount(() => {
  stopMetricsPolling()
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', handleMetricsVisibilityChange)
    document.removeEventListener('fullscreenchange', handleFullscreenChange)
  }
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', handleDrawerKeydown)
  }
})

onUnmounted(() => {
  stopLogStream()
  abortSystemLogFetch()
  stopKernelUpgradePolling()
  stopNetworkCountdown()
  if (titleClickTimer) {
    clearTimeout(titleClickTimer)
    titleClickTimer = null
  }
  if (sysLogCopyTimer) {
    clearTimeout(sysLogCopyTimer)
    sysLogCopyTimer = null
  }
})
</script>

<template>
  <div
    ref="appEl"
    class="content st-page st-topo-page hp-app"
    :class="{ 'is-css-fullscreen': cssFullscreenFallback, 'is-settings-mode': settingsViewMode === 'settings' }"
  >
    <!-- UniFi 风格单行紧凑顶栏 -->
    <header class="page-head st-page-head">
      <div class="head-left st-page-head-l">
        <div class="title-row">
          <h1 class="page-title">系统设置</h1>
          <span class="st-status-pill" :class="isSuspended ? 'warn' : 'ok'">
            <i class="dot" :class="{ warn: isSuspended }"></i>
            <span>{{ isSuspended ? '代理已挂起' : '运行中' }}</span>
            <span v-if="uptimeText !== '—'" class="st-status-uptime mono">· {{ uptimeText }}</span>
          </span>
          <span v-if="tracePillText" class="hp-trace-pill show">
            <span class="mono">{{ tracePillText }}</span>
            <button
              type="button"
              class="hp-trace-x"
              title="退出追踪"
              aria-label="退出追踪"
              @click="handleClearFocus"
            >×</button>
          </span>
        </div>
      </div>

      <div class="st-mode-capsule" role="tablist" aria-label="设置视图模式">
        <button
          type="button"
          class="st-mode-item"
          :class="{ active: settingsViewMode === 'settings' }"
          @click="switchSettingsViewMode('settings')"
        >系统配置</button>
        <button
          type="button"
          class="st-mode-item"
          :class="{ active: settingsViewMode === 'topology' }"
          @click="switchSettingsViewMode('topology')"
        >流量拓扑</button>
      </div>

      <div class="page-actions st-page-actions">
        <button
          v-if="sysNetworkPending"
          type="button"
          class="st-btn st-head-btn warn-btn mono"
          title="点击查看网络变更确认倒计时"
          @click="switchSettingsViewMode('settings'); openDrawer('basic')"
        >
          <span>待确认网络变更 · {{ sysNetworkRemainingSec }}s</span>
        </button>
        <button
          type="button"
          class="st-btn st-head-btn"
          :disabled="loading"
          @click="loadAll"
        >{{ loading ? '刷新中…' : '刷新' }}</button>
      </div>
    </header>

    <!-- 卡片化交互流量拓扑主舞台 / UniFi 双栏设置舞台 -->
    <div class="st-canvas-wrap" :class="{ 'unifi-settings-stage': settingsViewMode === 'settings' }">
      <!-- 左上角宿主机实时状态胶囊（仅拓扑模式显示） -->
      <button
        v-if="settingsViewMode === 'topology'"
        type="button"
        class="st-host-hud mono"
        :class="{ active: activeDrawer === 'host' }"
        :title="`CPU ${cpuPctText} (${cpuSubText}) · ${memSubText} · 点击进入宿主机调优`"
        @click="openDrawer('host')"
      >
        <i class="dot" :class="{ warn: isSuspended }"></i>
        <span>HOST · CPU <strong>{{ cpuPctText }}</strong> · <strong>{{ hostMemChipText }}</strong></span>
      </button>

      <!-- 右上角轻量画布控制（仅拓扑模式且抽屉收起时显示） -->
      <div v-if="settingsViewMode === 'topology'" v-show="!activeDrawer" class="st-canvas-actions">
        <button
          type="button"
          class="st-hud-btn"
          :class="{ active: flowAnimEnabled }"
          title="切换拓扑实时光束动画"
          @click="flowAnimEnabled = !flowAnimEnabled"
        >流向动效</button>
        <button
          type="button"
          class="st-hud-btn"
          :class="{ active: isFullscreen }"
          title="全屏查看拓扑"
          @click="toggleFullscreen"
        >{{ isFullscreen ? '退出全屏' : '全屏' }}</button>
      </div>

      <!-- 浮动操作提示条 -->
      <div v-if="msg" class="hp-toast show" :class="msgKind" role="status">{{ msg }}</div>

      <TrafficFlowTopology
        v-if="settingsViewMode === 'topology'"
        ref="topoRef"
        :runtime-info="runtimeInfo"
        :tune-data="sysTune"
        :dns-engine="sysDnsEngine"
        :sys-metrics="sysMetrics"
        :sys-available="sysAvailable"
        :sys-service-state="sysServiceState"
        :dial-mode="form.dial_mode"
        :engine-ver="engineVer"
        :active-tab="activePipelineNode"
        :changed-count="changedCount"
        :kernel-running="Boolean(kernelJob?.running)"
        :doctor-has-issues="sysDoctorHasIssues"
        :traced-client-ip="tracedClientIp"
        :reverse-egress="reverseEgress"
        :upgrade-summary="upgradeSummary"
        :sub-node-count="subscriptionNodes.length"
        :local-vmess-count="localVmessCount"
        :flow-enabled="flowAnimEnabled"
        :drawer-open="Boolean(activeDrawer)"
        :host-kernel-text="sysKernelText"
        :host-kernel-has-update="hostKernelHasUpdate"
        :geo-updated="geoUpdated"
        :is-suspended="isSuspended"
        :mistgate-configured="mistgateConfigured"
        @navigate="handleTopologyNavigate"
        @route="(path) => router.push(path)"
        @trace-client="handleTraceClient"
        @reverse-egress="handleReverseEgress"
        @clear-focus="handleClearFocus"
        @canvas-blank-click="handleCanvasBlankClick"
      />

      <!-- UniFi 风格左侧分类导航（仅系统配置模式显示） -->
      <nav v-if="settingsViewMode === 'settings'" class="unifi-settings-nav" aria-label="系统设置分类">
        <div class="unifi-nav-group">
          <div class="unifi-nav-title">基础设置</div>
          <button type="button" :class="{ on: activeDrawer === 'basic' }" @click="openDrawer('basic')">
            <span>常规与网络</span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'netbird' }" @click="openDrawer('netbird')">
            <span>NetBird 组网</span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'upgrade' }" @click="openDrawer('upgrade')">
            <span>组件升级</span>
            <span v-if="upgradeSummary.totalUpdates > 0" class="st-ops-badge warn mono">{{ upgradeSummary.totalUpdates }}</span>
          </button>
        </div>

        <div class="unifi-nav-group">
          <div class="unifi-nav-title">高级运维</div>
          <button type="button" :class="{ on: activeDrawer === 'host' }" @click="openDrawer('host')">
            <span>宿主机调优</span>
            <span v-if="hostKernelHasUpdate || kernelJob?.running" class="hp-mini-dot"></span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'general' }" @click="openDrawer('general')">
            <span>数据面内核</span>
            <span v-if="upgradeSummary.coreHasUpdate || upgradeSummary.geoHasUpdate || changedCount > 0" class="hp-mini-dot"></span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'dns' }" @click="openDrawer('dns')">
            <span>DNS 引擎</span>
            <span v-if="upgradeSummary.dnsNodeNeedsAttention" class="hp-mini-dot"></span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'subscription' }" @click="openDrawer('subscription')">
            <span>出站与订阅</span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'diagnostics' }" @click="openDrawer('diagnostics')">
            <span>日志与诊断</span>
            <span v-if="logConnected && !logPaused" class="hp-live-dot"></span>
          </button>
          <button type="button" :class="{ on: activeDrawer === 'console' }" @click="openDrawer('console')">
            <span>备份与维护</span>
          </button>
        </div>
      </nav>

      <!-- 右侧配置面板（拓扑模式下为悬浮抽屉，系统配置模式下为宽敞主面板） -->
      <transition name="hp-drawer-slide">
        <aside
          v-if="activeDrawer || settingsViewMode === 'settings'"
          class="st-drawer hp-drawer"
          :class="{ 'is-unifi-inline': settingsViewMode === 'settings' }"
          role="complementary"
          :aria-label="drawerMeta.title"
        >
        <header class="st-drawer-head">
          <h2>{{ drawerMeta.title }}</h2>
          <button
            v-if="settingsViewMode === 'topology'"
            type="button"
            class="st-drawer-close"
            title="关闭抽屉 (Esc)"
            aria-label="关闭抽屉"
            @click="closeDrawer"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M18 6L6 18M6 6l12 12" />
            </svg>
          </button>
        </header>

        <div class="st-drawer-body">
    <!-- 抽屉 02：数据面内核（运行参数 + 组件升级子页签） -->
    <div
      v-if="activeDrawer === 'general'"
      id="st-panel-general"
      class="st-native-stack"
    >
      <div class="st-drawer-subtabs" role="tablist" aria-label="数据面内核分区">
        <button
          type="button"
          role="tab"
          class="st-drawer-subtab"
          :class="{ active: generalSubTab === 'runtime' }"
          :aria-selected="generalSubTab === 'runtime'"
          @click="generalSubTab = 'runtime'"
        >
          <span>运行参数</span>
          <span v-if="changedCount > 0" class="st-ops-badge warn mono">{{ changedCount }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="st-drawer-subtab"
          :class="{ active: generalSubTab === 'upgrade' }"
          :aria-selected="generalSubTab === 'upgrade'"
          @click="generalSubTab = 'upgrade'"
        >
          <span>组件升级</span>
          <span v-if="upgradeSummary.coreNodeUpdates > 0" class="st-ops-badge warn mono">
            {{ upgradeSummary.coreNodeUpdates }}
          </span>
        </button>
      </div>

      <template v-if="generalSubTab === 'runtime'">
        <section class="st-native-section">
          <div class="st-native-group-head">
            <span class="st-native-group-title" :title="sourcePath">运行参数</span>
            <span v-if="changedCount" class="st-native-head-note warn">{{ changedCount }} 项待保存</span>
          </div>
          <div class="st-native-group">
            <div class="st-native-row">
              <div class="st-native-row-left">
                <div class="st-native-label" :title="`log_level${logHint ? ' — ' + logHint : ''}`">
                  <span>日志级别</span>
                  <i v-if="changed('log_level')" class="chg" title="已修改"></i>
                </div>
                <div
                  v-if="rtLogLevelInfo && form.log_level && form.log_level !== rtLogLevelInfo.value"
                  class="st-native-meta mono"
                >
                  运行中: {{ rtLogLevelInfo.value }}
                </div>
              </div>
              <div class="st-native-row-right">
                <button
                  v-if="rtLogLevelInfo && form.log_level && form.log_level !== rtLogLevelInfo.value"
                  type="button"
                  class="st-native-btn ghost"
                  :disabled="savingRtKey === 'log.level'"
                  title="仅热更新当前运行中内核的日志级别，不修改磁盘配置文件"
                  @click="applyRuntimeLogLevel(form.log_level)"
                >
                  {{ savingRtKey === 'log.level' ? '生效中…' : '仅热生效' }}
                </button>
                <select
                  v-model="form.log_level"
                  class="st-native-select"
                  aria-label="日志级别"
                  :disabled="saving || form.log_level === undefined"
                >
                  <option v-for="o in logLevels" :key="o.v" :value="o.v">{{ o.label }}</option>
                </select>
              </div>
            </div>

            <div class="st-native-row">
              <div class="st-native-row-left">
                <div class="st-native-label" :title="`dial_mode${dialHint ? ' — ' + dialHint : ''}`">
                  <span>拨号模式</span>
                  <i v-if="changed('dial_mode')" class="chg" title="已修改"></i>
                </div>
              </div>
              <div class="st-native-row-right">
                <select
                  v-model="form.dial_mode"
                  class="st-native-select"
                  aria-label="拨号模式"
                  :disabled="saving || form.dial_mode === undefined"
                >
                  <option v-for="o in dialModes" :key="o.v" :value="o.v">{{ o.label }}</option>
                </select>
              </div>
            </div>
          </div>
        </section>

        <!-- 运行时热设置 -->
        <section v-if="runtimeModeSupported || rtRecorderItems.length > 0" class="st-native-section">
          <div class="st-native-group-head">
            <span class="st-native-group-title">运行时热设置</span>
          </div>
          <div class="st-native-group">
            <div v-if="runtimeModeSupported" class="st-native-row">
              <div class="st-native-row-left">
                <div class="st-native-label" title="runtime/mode">运行模式</div>
              </div>
              <div class="st-native-row-right">
                <select
                  class="st-native-select"
                  aria-label="运行模式"
                  :value="currentRuntimeMode"
                  :disabled="savingRuntimeMode"
                  @change="applyRuntimeMode($event.target.value)"
                >
                  <option v-for="m in runtimeModeOptions" :key="m.value" :value="m.value">{{ m.label }}</option>
                </select>
              </div>
            </div>

            <div v-for="rec in rtRecorderItems" :key="rec.key" class="st-native-row">
              <div class="st-native-row-left">
                <div class="st-native-label" :title="rec.desc ? `${rec.key} — ${rec.desc}` : rec.key">
                  {{ rec.label }}
                </div>
              </div>
              <div class="st-native-row-right">
                <input
                  v-if="rec.shape === 'boolean' || rec.shape === 'object_enabled'"
                  type="checkbox"
                  class="drawer-switch"
                  role="switch"
                  :aria-label="rec.label"
                  :checked="!!rec.value"
                  :disabled="savingRtKey === rec.key"
                  @change="applyRuntimeRecorder(rec, $event.target.checked)"
                />
                <select
                  v-else
                  class="st-native-select"
                  :aria-label="rec.label"
                  :value="rec.value"
                  :disabled="savingRtKey === rec.key"
                  @change="applyRuntimeRecorder(rec, $event.target.value)"
                >
                  <option v-for="opt in rec.options" :key="opt" :value="opt">{{ opt }}</option>
                </select>
              </div>
            </div>
          </div>
        </section>
      </template>

      <UpgradeCenterDrawer
        v-else
        mode="core-geo"
        :engine-ver="engineVer"
        :core-update-info="coreUpdateInfo"
        :geodata-info="geodataInfo"
        :geodata-desc="geodataDesc"
        :geo-updated="geoUpdated"
        :dns-engine="sysDnsEngine"
        :sys-available="sysAvailable"
        :sys-kernel-text="sysKernelText"
        :sys-kernel-summary="sysKernelCollapsedSummary"
        :kernel-running="Boolean(kernelJob?.running)"
        :upgrade-summary="upgradeSummary"
        :checking-all-updates="checkingAllUpdates"
        :checking-core-update="checkingCoreUpdate"
        :upgrading-core="upgradingCore"
        :updating-geo="updatingGeo"
        :updating-cn-ip="updatingCnIp"
        :saving-cn-ip-switch="savingCnIpSwitch"
        :core-upgrade-logs="coreUpgradeLogs"
        @check-all="doCheckAllUpdates"
        @check-core="doCheckCoreUpdate"
        @upgrade-core="doUpgradeCore"
        @update-geo="doUpdateGeo"
        @open-upgrade-center="openDrawer('upgrade')"
      />
    </div>

    <!-- 抽屉 03：DNS 引擎 -->
    <div
      v-else-if="activeDrawer === 'dns'"
      id="st-panel-dns"
      class="st-col st-single-stack st-dns-panel"
    >
      <MosdnsEngineCard
        variant="panel"
        :drawer-mode="true"
        :external-engine="sysDnsEngine"
        @changed="handleDnsEngineChanged"
        @open-upgrade-center="openDrawer('upgrade')"
      />

      <div class="st-dns-links-acts" style="display:flex;gap:8px;justify-content:flex-end;">
        <button type="button" class="st-btn" @click="router.push('/dns')">DNS 规则与测试 →</button>
        <button type="button" class="st-btn" @click="router.push('/rules')">分流与拦截规则 →</button>
      </div>
    </div>

    <!-- 抽屉 04：代理出站 -->
    <div
      v-else-if="activeDrawer === 'subscription'"
      id="st-panel-subscription"
      class="st-grid"
    >
      <div class="st-col">
        <!-- Mistgate 订阅与节点源（支持 VMess 共存） -->
        <section class="st-card mistgate-card">
          <div class="st-card-head">
            <div>
              <h2>订阅概览</h2>
            </div>
            <span class="st-chip ok-chip">VMess 共存已启用</span>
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
                  已用 {{ fmtBytes(parsedUserinfo.used) }} / {{ fmtBytes(parsedUserinfo.total) }} ({{ parsedUserinfo.percent }}%) · 到期 {{ parsedUserinfo.expireText }}
                </span>
              </div>
              <div class="mg-bar">
                <div class="mg-bar-fill" :style="{ width: parsedUserinfo.percent + '%' }"></div>
              </div>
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


          <!-- 快捷操作栏（常驻） -->
          <div class="mg-quick-bar">
            <div class="st-inline">
              <button
                class="st-btn primary"
                type="button"
                :disabled="syncingSub"
                @click="syncMistgateSubscription"
              >
                {{ syncingSub ? '同步中…' : '立即同步订阅' }}
              </button>
              <button
                v-if="sysAvailable"
                class="st-btn"
                type="button"
                :disabled="probingSub || syncingSub"
                title="经由 honkd 服务端探测订阅地址连通性、体积与流量配额头"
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
              <button
                v-if="activeSubProvider && providersList.length === 0"
                class="st-btn danger"
                type="button"
                :disabled="deletingProvId === activeSubProvider.id"
                @click="doDeleteProvider(activeSubProvider)"
              >
                {{ deletingProvId === activeSubProvider.id ? '删除中…' : '删除订阅' }}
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
                流量配额：已用 {{ fmtBytes(subProbeResult.parsedUserinfo.used) }} /
                {{ fmtBytes(subProbeResult.parsedUserinfo.total) }}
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
                  :disabled="refreshingProvId === p.id"
                  @click="doRefreshProvider(p)"
                >
                  {{ refreshingProvId === p.id ? '刷新中…' : '刷新' }}
                </button>
                <button
                  class="st-btn sm danger"
                  type="button"
                  :disabled="deletingProvId === p.id"
                  @click="doDeleteProvider(p)"
                >
                  {{ deletingProvId === p.id ? '删除中…' : '删除' }}
                </button>
              </div>
            </div>
          </div>


        </section>

        <section class="st-card mistgate-card">
          <!-- 默认折叠（已配置时收起）：订阅地址与同步选项 -->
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
                <div class="t">设备标识<code>X-HWID</code></div>
                <div class="d">自动生成并固定本地网关 HWID，防止每次拉取订阅占用新的 Mistgate 设备名额</div>
              </div>
              <div class="st-ctrl">
                <input
                  v-model="mistgate.hwid"
                  type="text"
                  class="st-input hwid-input"
                  placeholder="honk-gw-c1e8a904"
                />
              </div>
            </div>

            <div class="st-row">
              <div class="st-meta">
                <div class="t">Mistgate 下发规则与格式匹配<code>{{ mistgate.format === 'v2ray' ? 'UA: v2rayNG/1.8.0 → 链接列表 (base64)' : 'UA: mihomo/1.19.9 → Mihomo YAML' }}</code></div>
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
                <span class="mg-config-hint">仅保存本地订阅与共存策略；点击上方「立即同步订阅」写入网关配置并拉取节点</span>
              </div>
            </div>
          </div>
        </section>
      </div>

      <aside class="st-col side">
        <section class="st-card">
          <div class="st-card-head">
            <div><h2>多协议共存状态</h2><p>Mistgate 下发与本地节点融合概览</p></div>
            <span class="st-chip ok-chip">在线</span>
          </div>
          <dl class="st-kv">
            <div><dt>Mistgate 协议</dt><dd class="mono">VLESS REALITY / HY2</dd></div>
            <div><dt>本地保留协议</dt><dd class="mono strong">VMess (WS / TLS / TCP)</dd></div>
            <div><dt>固定设备标识</dt><dd class="mono">{{ mistgate.hwid }}</dd></div>
            <div><dt>占位节点保护</dt><dd>{{ mistgate.blockPlaceholderNodes ? '已启用拦截' : '未启用' }}</dd></div>
          </dl>
        </section>
      </aside>
    </div>

    <!-- 抽屉 01：宿主机与调优 -->
    <div
      v-else-if="activeDrawer === 'host'"
      id="st-panel-host"
      class="st-native-stack"
    >
      <template v-if="sysAvailable">
      <!-- 1. 宿主机状态 -->
      <section class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">宿主机状态</span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">宿主机</div>
              <div class="st-native-meta mono" :title="sysHostSummaryText">{{ sysHostSummaryText }}</div>
            </div>
          </div>

          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">控制面</div>
              <div class="st-native-meta mono" :title="sysControlPlaneSummaryText">{{ sysControlPlaneSummaryText }}</div>
            </div>
          </div>

          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">系统体检</div>
              <div class="st-native-meta" :class="sysDoctorHasIssues ? 'warn-text' : 'ok-text'">
                {{ sysDoctorStatusText }}
              </div>
            </div>
            <div class="st-native-row-right">
              <button
                type="button"
                class="st-native-btn"
                :disabled="sysLoading"
                @click="doRefreshSysDoctor"
              >
                {{ sysLoading ? '刷新中…' : '刷新' }}
              </button>
              <button
                v-if="sysDoctorChecks.length"
                type="button"
                class="st-native-disclosure"
                :aria-expanded="sysDoctorShown"
                @click="toggleSysDoctorChecks"
              >
                <span>详情</span>
                <span class="st-native-caret" :class="{ open: sysDoctorShown }" aria-hidden="true">▸</span>
              </button>
            </div>
          </div>

          <div v-if="sysDoctorChecks.length && sysDoctorShown" class="st-native-sublist">
            <div v-for="chk in sysDoctorChecks" :key="chk.name" class="st-native-check-row">
              <span class="st-native-check-name" :title="chk.name">{{ doctorCheckLabel(chk.name) }}</span>
              <span class="st-native-check-detail mono" :title="chk.detail">{{ chk.detail }}</span>
              <span
                class="st-native-check-status mono"
                :class="chk.status === 'ok' ? 'ok' : chk.status === 'warn' ? 'warn' : 'fail'"
              >
                {{ (chk.status || 'unknown').toUpperCase() }}
              </span>
            </div>
          </div>
        </div>
      </section>

      <!-- 2. TCP 与网络栈加速 -->
      <section class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">TCP 与网络栈加速</span>
          <button
            v-if="sysTune && !allStackExtrasActive && !stackExtrasUnavailable"
            type="button"
            class="st-native-head-action"
            :disabled="Boolean(sysExtrasBusy) || sysApplyingTune || sysRollingBackTune"
            @click="doEnableAllSysTuneExtras"
          >
            {{ sysExtrasBusy === 'all' ? '开启中…' : '全部开启' }}
          </button>
        </div>

        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">TCP 调优</div>
              <div class="st-native-meta mono" :title="sysTuneSummaryText">{{ sysTuneSummaryText }}</div>
            </div>
            <div class="st-native-row-right">
              <button
                type="button"
                class="st-native-disclosure"
                :disabled="sysApplyingTune || sysRollingBackTune || sysProbingTune"
                :aria-expanded="sysTuneExpanded"
                @click="toggleSysTunePanel"
              >
                <span>调优</span>
                <span class="st-native-caret" :class="{ open: sysTuneExpanded }" aria-hidden="true">▸</span>
              </button>
            </div>
          </div>

          <div v-if="sysTuneExpanded" class="st-native-subpanel">
            <div class="st-native-form-row">
              <label class="st-native-form-label" for="st-tune-profile">调优模式</label>
              <select
                id="st-tune-profile"
                class="st-native-select"
                :value="tuneProfileDraft"
                :disabled="sysApplyingTune || sysRollingBackTune"
                @change="selectTuneProfile($event.target.value)"
              >
                <option v-for="p in tuneProfiles" :key="p.v" :value="p.v">
                  {{ p.label }}{{ sysTune?.recommended_profile === p.v ? ' (推荐)' : '' }}
                </option>
              </select>
            </div>

            <div class="st-native-form-row wrap">
              <label class="st-native-form-label" for="st-tune-bw">出口宽带</label>
              <div class="st-native-form-ctrl">
                <input
                  id="st-tune-bw"
                  v-model.number="tuneBandwidthDraft"
                  type="number"
                  min="10"
                  max="100000"
                  step="10"
                  class="st-native-num"
                  aria-label="本机宽带速率 (Mbps)"
                  :disabled="sysApplyingTune || sysRollingBackTune || sysProbingTune"
                  @input="tuneParamsTouched = true"
                />
                <span class="st-native-unit">Mbps</span>
                <button
                  type="button"
                  class="st-native-btn"
                  :disabled="sysProbingTune || sysApplyingTune || sysRollingBackTune"
                  @click="doProbeSysTune"
                >
                  {{ sysProbingTune ? '实测中…' : '实测' }}
                </button>
              </div>
              <div class="st-native-presets">
                <button
                  v-for="bp in TUNE_BW_PRESETS"
                  :key="bp.v"
                  type="button"
                  class="st-native-preset"
                  :class="{ on: Number(tuneBandwidthDraft) === bp.v }"
                  :disabled="sysApplyingTune || sysRollingBackTune"
                  @click="setTuneBandwidth(bp.v)"
                >{{ bp.label }}</button>
              </div>
              <div v-if="tuneProbeResult?.note" class="st-native-probe-note">
                {{ tuneProbeResult.note }}
              </div>
            </div>

            <div class="st-native-form-row wrap">
              <label class="st-native-form-label" for="st-tune-rtt">目标 RTT</label>
              <div class="st-native-form-ctrl">
                <input
                  id="st-tune-rtt"
                  v-model.number="tuneRttDraft"
                  type="number"
                  min="1"
                  max="2000"
                  step="5"
                  class="st-native-num"
                  aria-label="目标链路延迟 (ms)"
                  :disabled="sysApplyingTune || sysRollingBackTune || sysProbingTune"
                  @input="tuneParamsTouched = true"
                />
                <span class="st-native-unit">ms</span>
              </div>
              <div class="st-native-presets">
                <button
                  v-for="rp in TUNE_RTT_PRESETS"
                  :key="rp.v"
                  type="button"
                  class="st-native-preset"
                  :class="{ on: Number(tuneRttDraft) === rp.v }"
                  :disabled="sysApplyingTune || sysRollingBackTune"
                  @click="setTuneRtt(rp.v)"
                >{{ rp.label }}</button>
              </div>
            </div>

            <div class="st-native-form-row">
              <label class="st-native-form-label" for="st-tune-cc">拥塞控制</label>
              <select
                id="st-tune-cc"
                class="st-native-select"
                :value="tuneCcDraft"
                :disabled="sysApplyingTune || sysRollingBackTune"
                @change="setTuneCc($event.target.value)"
              >
                <option v-for="opt in TUNE_CC_OPTIONS" :key="opt.v" :value="opt.v">{{ opt.label }}</option>
              </select>
            </div>

            <div class="st-native-form-row">
              <label class="st-native-form-label" for="st-tune-qdisc">队列调度</label>
              <select
                id="st-tune-qdisc"
                class="st-native-select"
                :value="tuneQdiscDraft"
                :disabled="sysApplyingTune || sysRollingBackTune"
                @change="setTuneQdisc($event.target.value)"
              >
                <option v-for="opt in TUNE_QDISC_OPTIONS" :key="opt.v" :value="opt.v">{{ opt.label }}</option>
              </select>
            </div>

            <div class="st-native-subpanel-foot">
              <span class="st-native-meta mono">
                BDP {{ bdpPreview.bdpText }} · 上限 {{ bdpPreview.maxBufText }}
              </span>
              <div class="st-native-row-right">
                <button
                  type="button"
                  class="st-native-btn"
                  :disabled="sysRollingBackTune || sysApplyingTune"
                  @click="doRollbackSysTune"
                >
                  {{ sysRollingBackTune ? '回滚中…' : '回滚' }}
                </button>
                <button
                  type="button"
                  class="st-native-btn primary"
                  :disabled="sysApplyingTune || sysRollingBackTune"
                  @click="doApplySysTune"
                >
                  {{ sysApplyingTune ? '应用中…' : '应用调优' }}
                </button>
              </div>
            </div>
          </div>

          <div v-if="sysTuneMsg" class="st-native-feedback" :class="sysTuneMsgKind === 'bad' ? 'bad-text' : 'ok-text'">
            {{ sysTuneMsg }}
          </div>

          <div
            v-for="item in stackExtraItems"
            :key="item.key"
            class="st-native-row"
          >
            <div class="st-native-row-left">
              <div class="st-native-label" :title="item.unit">{{ item.title }}</div>
              <div class="st-native-meta mono" :title="item.detail">{{ item.detail }}</div>
            </div>
            <div class="st-native-row-right">
              <input
                type="checkbox"
                class="drawer-switch"
                role="switch"
                :aria-label="item.title"
                :checked="item.active"
                :disabled="Boolean(sysExtrasBusy) || sysApplyingTune || sysRollingBackTune || item.unavailable || !sysTune"
                @change="doToggleSysTuneExtra(item, $event.target.checked)"
              />
            </div>
          </div>
        </div>
      </section>

      <!-- 3. Linux 内核升级 -->
      <section ref="hostKernelSectionEl" class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">Linux 内核升级</span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">内核升级</div>
              <div class="st-native-meta mono" :title="sysKernelRowSummary">{{ sysKernelRowSummary }}</div>
            </div>
            <div class="st-native-row-right">
              <button
                type="button"
                class="st-native-disclosure"
                :aria-expanded="sysKernelPanelOpen"
                @click="sysKernelPanelOpen = !sysKernelPanelOpen"
              >
                <span>选项</span>
                <span class="st-native-caret" :class="{ open: sysKernelPanelOpen }" aria-hidden="true">▸</span>
              </button>
              <button
                type="button"
                class="st-native-btn primary"
                :disabled="kernelUpgrading || kernelPlanning || Boolean(kernelJob?.running)"
                @click="doUpgradeSysKernel"
              >
                {{ kernelUpgrading || kernelJob?.running ? '升级中…' : '升级内核' }}
              </button>
            </div>
          </div>

          <div v-if="sysKernelPanelOpen" class="st-native-subpanel">
            <div class="st-native-form-row">
              <label class="st-native-form-label" for="st-kernel-flavor">内核源</label>
              <select
                id="st-kernel-flavor"
                class="st-native-select"
                :value="kernelFlavor"
                :disabled="kernelPlanning || kernelUpgrading"
                @change="selectKernelFlavor($event.target.value)"
              >
                <option value="xanmod" :disabled="!sysXanmodAllowed">XanMod</option>
                <option value="debian-backports">Debian Backports</option>
              </select>
            </div>

            <div v-if="kernelFlavor === 'xanmod'" class="st-native-form-row">
              <label class="st-native-form-label" for="st-kernel-branch">分支</label>
              <select
                id="st-kernel-branch"
                v-model="kernelBranch"
                class="st-native-select"
                :disabled="kernelPlanning || kernelUpgrading"
              >
                <option v-for="b in kernelBranches" :key="b" :value="b">{{ b }}</option>
              </select>
            </div>

            <div class="st-native-form-row">
              <label class="st-native-form-label" for="st-kernel-reboot">安装后自动重启</label>
              <input
                id="st-kernel-reboot"
                v-model="kernelReboot"
                type="checkbox"
                class="drawer-switch"
                role="switch"
                :disabled="kernelPlanning || kernelUpgrading"
              />
            </div>

            <div class="st-native-subpanel-foot">
              <span class="st-native-meta mono" :title="autoMatchedKernelPkg">
                {{ autoMatchedKernelPkg }}
              </span>
              <button
                type="button"
                class="st-native-btn"
                :disabled="kernelPlanning || kernelUpgrading"
                @click="doPlanKernelUpgrade"
              >
                {{ kernelPlanning ? '生成中…' : '预览方案' }}
              </button>
            </div>
          </div>

          <div v-if="kernelUpgradeError" class="st-native-feedback bad-text">
            {{ kernelUpgradeError }}
          </div>
          <div v-else-if="kernelUpgradeMsg" class="st-native-feedback ok-text">
            {{ kernelUpgradeMsg }}
          </div>

          <!-- 实时内核升级进度与日志 -->
          <div
            v-if="kernelJob && kernelJob.status && kernelJob.status !== 'idle'"
            class="st-native-kprog"
            :class="`is-${kernelJob.status}`"
          >
            <div class="st-native-kprog-head">
              <div class="st-native-kprog-title">
                <span class="mono">{{ kernelJob.package || autoMatchedKernelPkg }}</span>
                <span class="st-native-meta">{{ kernelJob.step_label || '处理中' }}</span>
              </div>
              <div class="st-native-row-right">
                <span class="st-native-meta mono">{{ kernelJob.percent ?? 0 }}%</span>
                <span
                  class="st-native-check-status mono"
                  :class="kernelJob.status === 'succeeded' ? 'ok' : kernelJob.status === 'failed' ? 'fail' : 'warn'"
                >
                  {{ kernelJob.status === 'running' ? '升级中' : kernelJob.status === 'succeeded' ? '已完成' : '失败' }}
                </span>
                <button
                  v-if="!kernelJob.running"
                  type="button"
                  class="st-native-btn ghost"
                  @click="kernelJob = null"
                >收起</button>
              </div>
            </div>

            <div class="sys-kprog-bar" role="progressbar" :aria-valuenow="kernelJob.percent ?? 0" aria-valuemin="0" aria-valuemax="100">
              <div
                class="sys-kprog-fill"
                :class="`is-${kernelJob.status}`"
                :style="{ width: Math.min(100, Math.max(0, Number(kernelJob.percent) || 0)) + '%' }"
              ></div>
            </div>

            <div ref="kernelLogEl" class="st-native-terminal mono">
              <template v-if="Array.isArray(kernelJob.logs) && kernelJob.logs.length">
                <div v-for="(line, idx) in kernelJob.logs" :key="idx" class="sys-kprog-log-line">{{ line }}</div>
              </template>
              <div v-else class="sys-kprog-log-empty">等待命令输出…</div>
            </div>
          </div>

          <!-- Dry-run 方案预览 -->
          <div v-if="kernelPlanResult?.plan" class="st-native-kplan">
            <div class="st-native-kprog-head">
              <span class="st-native-meta mono">方案预览 · {{ kernelPlanResult.plan.package }}</span>
              <button
                type="button"
                class="st-native-btn ghost"
                @click="kernelPlanResult = null"
              >收起</button>
            </div>
            <div v-if="kernelUpgradeResult?.message" class="st-native-meta ok-text">
              {{ kernelUpgradeResult.message }}
            </div>
            <pre v-if="kernelPlanResult.plan.commands?.length" class="st-native-pre mono">{{ kernelPlanResult.plan.commands.join('\n') }}</pre>
            <pre v-if="kernelUpgradeResult?.outputs?.length" class="st-native-pre mono">{{ kernelUpgradeResult.outputs.join('\n') }}</pre>
          </div>
        </div>
      </section>
      </template>

      <section v-else class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">控制面状态</span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <div class="st-native-label">honkd 未接入</div>
              <div class="st-native-meta">未探测到宿主机 /sys/* 控制面服务</div>
            </div>
            <div class="st-native-row-right">
              <button type="button" class="st-native-btn primary" :disabled="loading" @click="loadAll">
                {{ loading ? '探测中…' : '重新探测' }}
              </button>
            </div>
          </div>
        </div>
      </section>
    </div>

    <!-- 抽屉：日志与诊断 -->
    <div
      v-else-if="activeDrawer === 'diagnostics'"
      id="st-panel-diagnostics"
      class="st-grid"
    >
      <div class="st-col">
        <!-- 系统与引擎日志 -->
        <section class="st-card">
          <div class="st-card-head">
            <div>
              <h2>系统与引擎日志</h2>
              <p v-if="logSource === 'live'">
                流式订阅 <code>/api/v1/logs</code> · 环形缓冲最多保留 {{ MAX_LOG_LINES }} 行
              </p>
              <p v-else-if="logSource === 'honkd'">
                控制面与面板日志 <code>/sys/logs?source=honkd</code>
              </p>
              <p v-else>
                Systemd journald 内核历史日志 <code>/sys/logs?source=honk-core</code>
              </p>
            </div>
            <span
              v-if="logSource === 'live'"
              class="st-chip"
              :class="logStatus === 'open' && !logPaused ? 'ok-chip' : logStatus === 'error' ? 'bad-chip' : logPaused || logStatus === 'reconnecting' ? 'warn' : ''"
            >
              {{ logStatusLabel }}
            </span>
            <span
              v-else
              class="st-chip mono"
              :class="sysLogError ? 'bad-chip' : sysLogLoaded && !sysLogLoading ? 'ok-chip' : ''"
            >
              {{ sysLogLoading ? '读取中…' : sysLogError ? '读取失败' : sysLogLoaded ? `已加载 ${sysLogCount} 行` : '未加载' }}
            </span>
          </div>

          <div class="log-source-bar">
            <div class="st-drawer-subtabs st-drawer-subtabs-3" role="tablist" aria-label="日志来源">
              <button
                v-for="opt in LOG_SOURCE_OPTIONS"
                :key="opt.id"
                type="button"
                role="tab"
                class="st-drawer-subtab"
                :aria-selected="logSource === opt.id"
                :class="{ active: logSource === opt.id }"
                @click="switchLogSource(opt.id)"
              >
                {{ opt.label }}
              </button>
            </div>
          </div>

          <template v-if="logSource === 'live'">
            <div class="log-toolbar">
              <div class="st-inline">
                <button
                  type="button"
                  class="st-btn"
                  :class="!logConnected ? 'primary' : ''"
                  @click="toggleLogStream"
                >
                  {{ !logConnected ? '连接日志流' : (logPaused ? '恢复输出' : '暂停输出') }}
                </button>
                <button
                  v-if="logConnected"
                  type="button"
                  class="st-btn danger"
                  @click="stopLogStream"
                >
                  断开
                </button>
                <button
                  type="button"
                  class="st-btn"
                  :disabled="!logLines.length"
                  @click="clearLogLines"
                >
                  清空
                </button>
              </div>

              <div class="log-filter-wrap">
                <span class="log-count mono">{{ filteredLogLines.length }}/{{ logLines.length }}</span>
                <select v-model="logLevelFilter" class="st-native-select log-level-select" aria-label="日志级别过滤">
                  <option value="all">全部级别</option>
                  <option value="debug">Debug</option>
                  <option value="info">Info</option>
                  <option value="warn">Warn</option>
                  <option value="error">Error</option>
                </select>
              </div>
            </div>

            <div v-if="logError" class="log-error">{{ logError }}</div>

            <div class="log-console mono">
              <template v-if="filteredLogLines.length">
                <div v-for="line in filteredLogLines" :key="line.seq" class="log-line">
                  <span class="log-ts">{{ line.time }}</span>
                  <span class="log-lvl" :class="'lvl-' + line.level">{{ line.level.toUpperCase() }}</span>
                  <span v-if="line.target" class="log-target">[{{ line.target }}]</span>
                  <span class="log-msg">{{ line.message }}</span>
                </div>
              </template>
              <div v-else class="log-empty">
                {{ logConnected ? '已连接，等待引擎日志输出…' : '点击「连接日志流」实时查看 honk 引擎日志' }}
              </div>
            </div>
          </template>

          <template v-else>
            <div class="log-toolbar">
              <div class="st-inline">
                <button
                  type="button"
                  class="st-btn primary"
                  :disabled="sysLogLoading"
                  @click="fetchSystemLogs()"
                >
                  <svg viewBox="0 0 24 24" :class="{ spin: sysLogLoading }"><path d="M20 11a8 8 0 1 0-2.3 5.7" /><path d="M20 5v6h-6" /></svg>
                  {{ sysLogLoading ? '读取中…' : '刷新日志' }}
                </button>
                <button
                  type="button"
                  class="st-btn"
                  :disabled="!sysLogLines.length"
                  @click="copySystemLogs"
                >
                  {{ sysLogCopied ? '已复制' : '复制' }}
                </button>
                <button
                  type="button"
                  class="st-btn"
                  :disabled="!sysLogLines.length"
                  @click="downloadSystemLogs"
                >
                  下载
                </button>
              </div>

              <div class="log-filter-wrap">
                <span class="log-count mono">{{ sysLogCount }} 行</span>
                <select
                  v-model.number="sysLogLineLimit"
                  class="log-level-select"
                  aria-label="日志行数"
                  :disabled="sysLogLoading"
                  @change="fetchSystemLogs()"
                >
                  <option v-for="n in SYS_LOG_LINE_OPTIONS" :key="n" :value="n">
                    最近 {{ n }} 行
                  </option>
                </select>
              </div>
            </div>

            <div v-if="sysLogFile" class="log-file-bar">
              <span>日志文件</span>
              <code class="mono">{{ sysLogFile }}</code>
            </div>

            <div v-if="sysLogError" class="log-error">{{ sysLogError }}</div>

            <div class="log-console mono">
              <template v-if="sysLogLines.length">
                <div
                  v-for="(line, idx) in sysLogLines"
                  :key="idx"
                  class="log-line sys-log-line"
                  :class="classifyRawLogLine(line)"
                >
                  <span class="sys-log-idx">{{ idx + 1 }}</span>
                  <span class="sys-log-text">{{ line }}</span>
                </div>
              </template>
              <div v-else class="log-empty">
                {{
                  sysLogLoading
                    ? '正在读取系统日志…'
                    : sysLogError
                      ? '未能获取日志，请点击「刷新日志」重试'
                      : (logSource === 'honkd' ? '暂无面板日志输出' : '暂无内核历史日志输出')
                }}
              </div>
            </div>
          </template>
        </section>
      </div>

      <aside class="st-col side">
        <!-- 后端能力矩阵 (Capabilities) -->
        <section class="st-card">
          <div class="st-card-head">
            <div>
              <h2>后端能力矩阵</h2>
              <p>基于 <code>/api/v1/capabilities</code> 实时检测引擎特性</p>
            </div>
            <span class="st-chip mono" :class="data.capabilities ? 'ok-chip' : ''">
              {{ data.capabilities ? `${capabilitySupportedCount}/${capabilityBadges.length} 已支持` : '未提供' }}
            </span>
          </div>

          <div class="cap-grid side-cap-grid">
            <div
              v-for="cap in capabilityBadges"
              :key="cap.key"
              class="cap-badge"
              :class="'cap-' + cap.status"
            >
              <i class="cap-dot"></i>
              <span class="cap-name">{{ cap.label }}</span>
              <span class="cap-state">{{ cap.text }}</span>
            </div>
          </div>
        </section>
      </aside>
    </div>

    <!-- 抽屉：维护与控制台（网络地址 + 系统维护 + 界面偏好 + 账号会话） -->
    <div
      v-else-if="activeDrawer === 'console'"
      id="st-panel-console"
      class="st-console-grid"
    >
      <NetworkAddressCard
        :sys-available="sysAvailable"
        :network-info="sysNetwork"
        :loading="sysLoading"
        :pending="sysNetworkPending"
        :remaining-sec="sysNetworkRemainingSec"
        :confirm-url="sysNetworkConfirmUrl"
        @applied="handleNetworkApplied"
        @confirmed="handleNetworkConfirmed"
        @rolled-back="handleNetworkRolledBack"
        @refresh="refreshSysNetworkOnly"
      />

      <section class="st-card st-maint-card">
        <div class="st-card-head">
          <div>
            <h2>系统维护</h2>
            <p>服务热重载、代理启停、引擎重启与配置备份导出</p>
          </div>
          <span
            v-if="sysAvailable"
            class="st-chip mono"
            :class="
              !sysServiceState
                ? ''
                : !sysServiceState.available
                  ? 'warn'
                  : sysServiceState.active
                    ? 'ok-chip'
                    : 'bad-chip'
            "
          >
            {{
              !sysServiceState
                ? 'systemd 未知'
                : !sysServiceState.available
                  ? 'systemctl 不可用'
                  : `${sysServiceState.active_state || 'unknown'}${sysServiceState.sub_state ? ' (' + sysServiceState.sub_state + ')' : ''}`
            }}
          </span>
        </div>

        <div class="st-act">
          <div class="st-act-head">
            <div class="ico"><svg viewBox="0 0 24 24"><path d="M21 12a9 9 0 1 1-3-6.7" /><path d="M21 4v5h-5" /></svg></div>
            <div class="st-meta">
              <div class="t">服务控制</div>
              <div class="d">
                <template v-if="sysAvailable && sysServiceState?.unit">
                  <code>{{ sysServiceState.unit }}</code>
                  <template v-if="sysServiceState.main_pid"> · PID <span class="mono">{{ sysServiceState.main_pid }}</span></template>
                  · 重新挂载 eBPF 程序、挂起恢复或重启核心引擎
                </template>
                <template v-else>重新挂载 eBPF 程序，或挂起 / 恢复转发</template>
              </div>
            </div>
          </div>
          <div class="st-act-btns">
            <button class="st-btn" :disabled="reloading" @click="doReload">{{ reloading ? '重载中…' : '热重载配置' }}</button>
            <button
              class="st-btn"
              :class="isSuspended ? 'primary' : 'warn-btn'"
              :disabled="togglingLifecycle || !operationsAvailable"
              :title="!operationsAvailable ? '当前内核能力声明不支持运维操作' : ''"
              @click="doToggleLifecycle"
            >
              {{
                togglingLifecycle
                  ? (isSuspended ? '恢复中…' : '挂起中…')
                  : (isSuspended ? '恢复代理' : '挂起代理')
              }}
            </button>
            <button
              v-if="sysAvailable"
              type="button"
              class="st-btn warn-btn"
              :disabled="Boolean(sysServiceAction) || (sysServiceState && !sysServiceState.available)"
              @click="doSysService('restart')"
            >
              {{ sysServiceAction === 'restart' ? '重启中…' : '重启引擎' }}
            </button>
          </div>
        </div>

        <div class="st-act">
          <div class="st-act-head">
            <div class="ico"><svg viewBox="0 0 24 24"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" /><path d="M7 10l5 5 5-5" /><path d="M12 15V3" /></svg></div>
            <div class="st-meta">
              <div class="t">配置备份导出</div>
              <div class="d">
                {{ sysAvailable ? '打包下载宿主机完整配置目录 (.tar.gz) 归档' : '导出当前配置为 JSON 备份快照' }}
              </div>
            </div>
          </div>
          <div class="st-act-btns">
            <button
              v-if="sysAvailable"
              type="button"
              class="st-btn"
              :disabled="sysBackingUp"
              @click="doDownloadSysBackup"
            >
              {{ sysBackingUp ? '打包中…' : '导出配置归档 (.tar.gz)' }}
            </button>
            <button
              v-else
              type="button"
              class="st-btn"
              :disabled="exportingCfg"
              @click="doExportConfig"
            >
              {{ exportingCfg ? '导出中…' : '导出配置快照' }}
            </button>
          </div>
        </div>
      </section>

      <div class="st-col">
        <section class="st-card st-pref-card">
        <div class="st-card-head">
          <div><h2>界面偏好</h2><p>自定义控制台名称、外观主题与显示密度</p></div>
        </div>
        <div class="st-row">
          <div class="st-meta">
            <div class="t">控制台名称</div>
            <div class="d">网页标题与概览顶栏名称（留空恢复默认 <code>honk 控制台</code>）</div>
          </div>
          <div class="st-ctrl console-name-ctrl-inline">
            <input
              v-model="consoleNameDraft"
              type="text"
              class="st-input console-name-input"
              placeholder="honk 控制台"
              maxlength="48"
              aria-label="控制台名称"
              @keydown.enter.prevent="applyConsoleTitle"
            />
            <button
              type="button"
              class="st-btn primary"
              :disabled="savingTitle"
              @click="applyConsoleTitle"
            >{{ savingTitle ? '保存中…' : '保存' }}</button>
          </div>
        </div>
        <div class="st-row pref-row">
          <div class="st-meta">
            <div class="t">外观主题</div>
            <div class="d">深色模式与白天浅色主题切换</div>
          </div>
          <div class="st-ctrl">
            <div class="seg" role="radiogroup" aria-label="外观主题">
              <button
                type="button"
                :class="{ on: theme === 'dark' }"
                @click="setTheme('dark')"
              >深色</button>
              <button
                type="button"
                :class="{ on: theme === 'light' }"
                @click="setTheme('light')"
              >白天</button>
            </div>
          </div>
        </div>
        <div class="st-row tight">
          <div class="st-meta">
            <div class="t">紧凑视图</div>
            <div class="d">减小表格行高与卡片留白间距</div>
          </div>
          <label class="sw">
            <input v-model="compactView" type="checkbox" @change="toggleCompact" />
            <span class="track"></span>
          </label>
        </div>
        </section>

        <section class="st-card st-session-card">
        <div class="st-card-head">
          <div><h2>账号会话</h2><p>当前控制台登录凭据与网关连接</p></div>
        </div>
        <dl class="st-kv">
          <div><dt>账号</dt><dd class="mono strong">{{ auth.username || 'admin' }}</dd></div>
          <div><dt>网关</dt><dd class="mono">{{ auth.origin }}</dd></div>
          <div><dt>鉴权</dt><dd>Password Auth</dd></div>
        </dl>
        <div class="st-session-foot">
          <button class="st-btn danger" @click="doLogout">
            <svg viewBox="0 0 24 24"><path d="M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4" /><path d="M10 8l-4 4 4 4M6 12h9" /></svg>
            退出登录
          </button>
        </div>
        </section>
      </div>
    </div>

    <!-- 抽屉：常规设置（网关运行控制、控制台名称与会话，对齐升级中心原生分组风格） -->
    <div
      v-else-if="activeDrawer === 'basic'"
      id="st-panel-basic"
      class="st-native-stack"
    >
      <div class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">网关服务</span>
          <span class="st-native-head-note" :class="isSuspended ? 'warn' : ''">
            {{ isSuspended ? '已挂起' : '运行中' }}
          </span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <span class="st-native-label">转发状态</span>
              <span class="st-native-meta">{{ isSuspended ? '代理已挂起（直连放行）' : '代理转发运行中' }}</span>
            </div>
            <div class="st-native-row-right">
              <button
                type="button"
                class="st-native-btn"
                :class="isSuspended ? 'primary' : ''"
                :disabled="togglingLifecycle || !operationsAvailable"
                :title="!operationsAvailable ? '当前内核能力声明不支持运维操作' : ''"
                @click="doToggleLifecycle"
              >
                {{
                  togglingLifecycle
                    ? (isSuspended ? '恢复中…' : '挂起中…')
                    : (isSuspended ? '恢复代理' : '挂起代理')
                }}
              </button>
              <button
                type="button"
                class="st-native-btn"
                :disabled="reloading"
                @click="doReload"
              >
                {{ reloading ? '重载中…' : '热重载' }}
              </button>
            </div>
          </div>

          <div v-if="runtimeModeSupported" class="st-native-row">
            <div class="st-native-row-left">
              <span class="st-native-label">运行模式</span>
              <span class="st-native-meta">切换网关全局代理/分流模式</span>
            </div>
            <div class="st-native-row-right">
              <div class="seg" role="radiogroup" aria-label="运行模式">
                <button
                  v-for="m in runtimeModeOptions"
                  :key="m.value"
                  type="button"
                  :class="{ on: currentRuntimeMode === m.value }"
                  :disabled="savingRuntimeMode"
                  @click="applyRuntimeMode(m.value)"
                >{{ m.label }}</button>
              </div>
            </div>
          </div>
        </div>
      </div>

      <NetworkAddressCard
        :sys-available="sysAvailable"
        :network-info="sysNetwork"
        :loading="sysLoading"
        :pending="sysNetworkPending"
        :remaining-sec="sysNetworkRemainingSec"
        :confirm-url="sysNetworkConfirmUrl"
        @applied="handleNetworkApplied"
        @confirmed="handleNetworkConfirmed"
        @rolled-back="handleNetworkRolledBack"
        @refresh="refreshSysNetworkOnly"
      />

      <div class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">控制台与视图</span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <span class="st-native-label">控制台名称</span>
              <span class="st-native-meta">网页标题与侧栏品牌提示</span>
            </div>
            <div class="st-native-row-right">
              <input
                v-model="consoleNameDraft"
                type="text"
                class="st-native-num"
                style="width: 128px; text-align: left;"
                placeholder="honk 控制台"
                maxlength="48"
                aria-label="控制台名称"
                @keydown.enter.prevent="applyConsoleTitle"
              />
              <button
                type="button"
                class="st-native-btn primary"
                :disabled="savingTitle"
                @click="applyConsoleTitle"
              >{{ savingTitle ? '保存中…' : '保存' }}</button>
            </div>
          </div>

          <div class="st-native-row">
            <div class="st-native-row-left">
              <span class="st-native-label">紧凑视图</span>
              <span class="st-native-meta">减小列表行高与卡片留白</span>
            </div>
            <div class="st-native-row-right">
              <label class="sw">
                <input v-model="compactView" type="checkbox" @change="toggleCompact" />
                <span class="track"></span>
              </label>
            </div>
          </div>
        </div>
      </div>

      <div class="st-native-section">
        <div class="st-native-group-head">
          <span class="st-native-group-title">当前会话</span>
        </div>
        <div class="st-native-group">
          <div class="st-native-row">
            <div class="st-native-row-left">
              <span class="st-native-label">{{ auth.username || 'admin' }}</span>
              <span class="st-native-meta mono" :title="auth.origin">{{ auth.origin }}</span>
            </div>
            <div class="st-native-row-right">
              <button type="button" class="st-native-btn danger" @click="doLogout">
                退出登录
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 抽屉：统一升级中心 -->
    <div
      v-else-if="activeDrawer === 'upgrade'"
      id="st-panel-upgrade"
      class="st-col st-single-stack"
    >
      <UpgradeCenterDrawer
        mode="full"
        :engine-ver="engineVer"
        :core-update-info="coreUpdateInfo"
        :geodata-info="geodataInfo"
        :geodata-desc="geodataDesc"
        :geo-updated="geoUpdated"
        :dns-engine="sysDnsEngine"
        :sys-available="sysAvailable"
        :sys-kernel-text="sysKernelText"
        :sys-kernel-summary="sysKernelCollapsedSummary"
        :kernel-running="Boolean(kernelJob?.running)"
        :upgrade-summary="upgradeSummary"
        :checking-all-updates="checkingAllUpdates"
        :checking-core-update="checkingCoreUpdate"
        :upgrading-core="upgradingCore"
        :updating-geo="updatingGeo"
        :updating-cn-ip="updatingCnIp"
        :saving-cn-ip-switch="savingCnIpSwitch"
        :core-upgrade-logs="coreUpgradeLogs"
        @check-all="doCheckAllUpdates"
        @check-core="doCheckCoreUpdate"
        @upgrade-core="doUpgradeCore"
        @update-geo="doUpdateGeo"
        @update-cnip="doUpdateCnIp"
        @toggle-cnip-guard="(val) => doToggleCnIpSetting('cn_ip_guard', val)"
        @toggle-cnip-auto="(val) => doToggleCnIpSetting('cn_ip_auto_update', val)"
        @open-host-kernel="openHostKernelUpgrade"
        @open-dns-drawer="openDnsDrawerFromUpgrade"
      />
    </div>

    <!-- 抽屉：NetBird 异地组网 -->
    <div
      v-else-if="activeDrawer === 'netbird'"
      id="st-panel-netbird"
      class="st-col st-single-stack"
    >
      <NetbirdDrawer />
    </div>

    <!-- 抽屉：终端流向追踪 / 出站反查 -->
    <div
      v-else-if="activeDrawer === 'trace'"
      id="st-panel-trace"
      class="st-col st-single-stack"
    >
      <ClientTraceDrawer
        :traced-client-ip="tracedClientIp"
        :reverse-egress="reverseEgress"
        :dns-engine-active="Boolean(sysDnsEngine?.enabled && sysDnsEngine?.service_active)"
        @select-client="handleTraceClient"
        @clear="handleClearFocus"
        @navigate="handleTopologyNavigate"
      />
    </div>
        </div>
      </aside>
    </transition>
    </div>

    <!-- 底部未保存浮动栏（仅调试模式内核配置修改时展示） -->
    <transition name="bar">
      <div v-if="changedCount" class="st-savebar">
        <span class="st-savebar-txt"><i class="chg"></i>{{ changedCount }} 项运行参数已修改，尚未保存</span>
        <div class="st-inline">
          <button class="st-btn" :disabled="saving" @click="resetForm">还原修改</button>
          <button class="st-btn primary" :disabled="saving" @click="saveGlobalConfig">
            {{ saving ? '正在校验并保存…' : '校验并保存' }}
          </button>
        </div>
      </div>
    </transition>
  </div>
</template>

<style scoped>
.st-page { padding: 20px 28px 90px; width: 100%; max-width: 1520px; margin: 0 auto; box-sizing: border-box; }
.st-page :is(h1, h2, p, dl, dd) { margin: 0; }
code { font-family: var(--mono); }
.mono { font-family: var(--mono); }

/* 头部 */
.st-head { display: flex; align-items: center; justify-content: space-between; gap: 16px; margin-bottom: 12px; flex-wrap: wrap; }
.st-head-left { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
.st-head-title { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.st-head h1 { font-size: var(--fs-xl); font-weight: 700; color: var(--ink); letter-spacing: -0.01em; }
.st-head p { font-size: var(--fs-sm); color: var(--ink-3); }
.st-status-pill {
  display: inline-flex; align-items: center; gap: 6px;
  padding: 2px 10px; border-radius: 999px; font-size: var(--fs-xs); font-weight: 600;
  border: 1px solid var(--line); background: var(--badge-bg); color: var(--ink-2);
}
.st-status-pill.ok {
  color: var(--ok);
  border-color: color-mix(in srgb, var(--ok) 40%, transparent);
  background: color-mix(in srgb, var(--ok) 11%, transparent);
}
.st-status-pill.warn {
  color: var(--warn);
  border-color: color-mix(in srgb, var(--warn) 44%, transparent);
  background: color-mix(in srgb, var(--warn) 11%, transparent);
}
.st-status-uptime { font-weight: 500; opacity: 0.82; font-size: var(--fs-xs); }

/* 按钮 */
.st-btn {
  display: inline-flex; align-items: center; justify-content: center; gap: 6px;
  padding: 6px 14px; font-size: var(--fs-sm); line-height: 1.4; border-radius: 8px; cursor: pointer;
  background: var(--btn-bg); border: 1px solid var(--line); color: var(--ink-2);
  transition: background .14s, border-color .14s, color .14s; white-space: nowrap;
}
.st-btn svg { width: 13px; height: 13px; fill: none; stroke: currentColor; stroke-width: 1.8; stroke-linecap: round; stroke-linejoin: round; }
.st-btn:hover:not(:disabled) { background: var(--btn-hover); color: var(--ink); border-color: color-mix(in srgb, var(--accent) 45%, var(--line)); }
.st-btn:disabled { opacity: .45; cursor: not-allowed; }
.st-btn.primary { background: var(--accent); border-color: var(--accent); color: #fff; font-weight: 600; }
.st-btn.primary:hover:not(:disabled) { background: color-mix(in srgb, var(--accent) 86%, #fff); color: #fff; }
html[data-theme="light"] .st-btn.primary:hover:not(:disabled) { background: color-mix(in srgb, var(--accent) 88%, #0f172a); border-color: color-mix(in srgb, var(--accent) 88%, #0f172a); color: #fff; }
.st-btn.danger { color: var(--bad); border-color: color-mix(in srgb, var(--bad) 38%, transparent); }
.st-btn.danger:hover:not(:disabled) { background: color-mix(in srgb, var(--bad) 12%, transparent); border-color: var(--bad); color: var(--bad); }
.st-btn.block { width: 100%; margin-top: 14px; }
.spin { animation: spin .9s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

/* 提示条 */
.st-toast { margin-bottom: 14px; padding: 9px 14px; border-radius: 8px; font-size: var(--fs-sm); border: 1px solid var(--line); background: var(--btn-bg); color: var(--ink-2); }
.st-toast.ok { color: #9be4b0; border-color: rgba(82,150,101,.5); background: rgba(82,150,101,.12); }
.st-toast.bad { color: #ff9b92; border-color: rgba(224,86,76,.5); background: rgba(224,86,76,.12); }
.st-toast.warn { color: #f3c878; border-color: rgba(224,168,90,.5); background: rgba(224,168,90,.12); }

html[data-theme="light"] .st-toast.ok { color: #15803d; border-color: rgba(28,166,100,.42); background: rgba(28,166,100,.10); }
html[data-theme="light"] .st-toast.bad { color: #c81e1e; border-color: rgba(217,56,58,.42); background: rgba(217,56,58,.08); }
html[data-theme="light"] .st-toast.warn { color: #b45309; border-color: rgba(212,136,6,.42); background: rgba(212,136,6,.10); }

/* 紧凑四段运行摘要带 */
.st-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  align-items: stretch;
  margin-bottom: 14px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  box-shadow: var(--card-shadow);
  overflow: hidden;
}
.st-strip-cell {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 4px;
  padding: 8px 13px;
  min-width: 0;
  border-right: 1px solid var(--line-soft);
}
.st-strip-cell:last-child { border-right: 0; }
.st-strip-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 20px;
  min-width: 0;
}
.st-strip-main {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
}
.st-strip-cell .k {
  font-size: var(--fs-xs);
  line-height: 1.3;
  color: var(--ink-3);
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  white-space: nowrap;
}
.st-up-badge { font-size: var(--fs-2xs); line-height: 1.35; padding: 0 5px; border-radius: 999px; color: #f3c878; background: rgba(224,168,90,.14); border: 1px solid rgba(224,168,90,.45); font-weight: 600; flex: 0 0 auto; }
html[data-theme="light"] .st-up-badge { color: #b45309; background: rgba(212,136,6,.10); border-color: rgba(212,136,6,.40); }
.st-mini-act {
  display: inline-flex; align-items: center; justify-content: center; gap: 3.5px;
  height: 20px; padding: 1px 7px; border-radius: 5px;
  border: 1px solid var(--line); background: transparent; color: var(--ink-2);
  font-size: var(--fs-2xs); font-weight: 500; line-height: 1; cursor: pointer;
  white-space: nowrap; flex: 0 0 auto;
  transition: background .14s, border-color .14s, color .14s;
}
.st-mini-act svg { width: 10.5px; height: 10.5px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; flex: 0 0 auto; }
.st-mini-act:hover:not(:disabled) { background: var(--subtle-hover); color: var(--ink); border-color: color-mix(in srgb, var(--accent) 45%, var(--line)); }
.st-mini-act:disabled { opacity: .45; cursor: not-allowed; }
.st-mini-act.primary {
  background: color-mix(in srgb, var(--accent) 16%, transparent);
  border-color: color-mix(in srgb, var(--accent) 52%, transparent);
  color: color-mix(in srgb, var(--accent) 82%, #fff);
  font-weight: 600;
}
.st-mini-act.primary:hover:not(:disabled) { background: var(--accent); border-color: var(--accent); color: #fff; }
html[data-theme="light"] .st-mini-act { background: var(--subtle-fill); border-color: var(--line); color: var(--ink-2); }
html[data-theme="light"] .st-mini-act:hover:not(:disabled) { background: var(--subtle-hover); color: var(--ink); }
html[data-theme="light"] .st-mini-act.primary { background: var(--accent-wash); border-color: color-mix(in srgb, var(--accent) 42%, transparent); color: var(--accent); }
html[data-theme="light"] .st-mini-act.primary:hover:not(:disabled) { background: var(--accent); border-color: var(--accent); color: #fff; }
.st-strip-cell .v { font-size: var(--fs-base); line-height: 1.3; font-weight: 650; color: var(--ink); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 0 1 auto; }
.st-strip-cell .v.small { font-size: var(--fs-sm); font-weight: 600; }
.st-strip-cell .v.ok { color: var(--ok); }
.st-strip-cell .v.warn { color: var(--warn); }
.st-strip-cell .v.bad { color: var(--bad); }
.st-strip-cell .s { font-size: var(--fs-2xs); line-height: 1.35; color: var(--ink-3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
.st-strip-metric { gap: 3px; }
.st-strip-metric .v { font-size: var(--fs-base); flex: 0 0 auto; }
.st-meter {
  width: 100%;
  height: 3px;
  border-radius: 999px;
  background: var(--subtle-fill);
  overflow: hidden;
  margin: 1px 0;
}
.st-meter-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--accent);
  transition: width 0.35s ease, background-color 0.25s ease;
}
.st-meter-fill.ok { background: var(--ok); }
.st-meter-fill.warn { background: var(--warn); }
.st-meter-fill.bad { background: var(--bad); }
.dot { width: 6.5px; height: 6.5px; border-radius: 50%; background: var(--ok); box-shadow: 0 0 8px color-mix(in srgb, var(--ok) 75%, transparent); flex: 0 0 auto; }
.dot.warn { background: var(--warn); box-shadow: 0 0 8px color-mix(in srgb, var(--warn) 75%, transparent); }

/* 左右双栏工作区：左侧垂直链路轨 + 右侧主舞台 */
.st-mobile-nav {
  display: none;
}

.st-workspace {
  display: grid;
  grid-template-columns: 262px minmax(0, 1fr);
  gap: 22px;
  align-items: start;
}

.st-rail {
  position: sticky;
  top: 16px;
  display: flex;
  flex-direction: column;
  gap: 0;
  padding-right: 18px;
  border-right: 1px solid var(--line-soft);
  background: transparent;
  min-width: 0;
}

.st-rail-sep {
  height: 1px;
  background: var(--line-soft);
  margin: 12px 0;
}

.st-rail-ops {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.st-rail-section-lbl {
  font-size: var(--fs-xs);
  font-weight: 650;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  color: var(--ink-3);
  padding: 0 2px 4px;
  user-select: none;
}

.st-rail-ops-btn {
  display: flex;
  align-items: center;
  gap: 9px;
  width: 100%;
  padding: 8px 11px;
  border-radius: 9px;
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-sm);
  font-weight: 500;
  line-height: 1.35;
  text-align: left;
  cursor: pointer;
  transition: background 0.16s ease, border-color 0.16s ease, color 0.16s ease;
}

.st-rail-ops-btn:hover:not(.on) {
  background: color-mix(in srgb, var(--accent) 5%, transparent);
  border-color: color-mix(in srgb, var(--accent) 52%, var(--line));
  color: var(--ink);
}

.st-rail-ops-btn:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 1px;
}

.st-rail-ops-btn.on {
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  border-color: var(--accent);
  color: var(--accent);
  font-weight: 650;
}

.st-rail-ops-ico {
  width: 14px;
  height: 14px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.85;
  stroke-linecap: round;
  stroke-linejoin: round;
  flex: 0 0 auto;
  opacity: 0.85;
}

.st-rail-ops-btn.on .st-rail-ops-ico {
  opacity: 1;
}

.st-rail-ops-label {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st-rail-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 12px;
  padding: 8px 2px 0;
  border-top: 1px dashed var(--line-soft);
}

.st-rail-legend {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  white-space: nowrap;
}

.lg-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex: 0 0 auto;
}

.lg-dot.accent { background: var(--accent); }
.lg-dot.dns { background: var(--series-6, #8572d4); }
.lg-dot.ok { background: var(--ok); }

.st-stage {
  min-width: 0;
}

/* 网格与卡片 */
.st-grid { display: grid; grid-template-columns: minmax(0, 1fr) 300px; gap: 16px; align-items: start; }
.st-console-grid { display: grid; grid-template-columns: minmax(0, 1.15fr) minmax(290px, 1fr); gap: 16px; align-items: start; }
.st-col { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.st-single-stack { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.st-maint-card { padding-bottom: 10px; }
.st-maint-card .st-act { justify-content: space-between; }
.st-maint-card .st-act-head { flex: 1 1 auto; }
.st-pref-card { padding-bottom: 10px; }
.st-session-card { padding-bottom: 18px; }
.console-name-ctrl-inline { display: flex; align-items: center; gap: 8px; width: 260px; max-width: 100%; }
.st-session-foot { display: flex; justify-content: flex-end; margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--line-soft); }

.st-card { border: 1px solid var(--line-soft); border-radius: 12px; background: var(--card-bg); box-shadow: var(--card-shadow); padding: 4px 20px 6px; }
.st-card.mistgate-card { border-color: color-mix(in srgb, var(--accent) 38%, var(--line-soft)); }
.st-card-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; padding: 16px 0 12px; border-bottom: 1px solid var(--line-soft); }
.st-card-head h2 { font-size: var(--fs-md); font-weight: 650; color: var(--ink); }
.st-card-head p { font-size: var(--fs-sm); color: var(--ink-3); margin-top: 3px; line-height: 1.5; }
.st-card-head code { color: var(--ink-2); background: var(--subtle-fill); padding: 1px 6px; border-radius: 4px; font-size: var(--fs-xs); }
.side .st-card { padding-bottom: 18px; }

.st-chip { flex: 0 0 auto; font-size: var(--fs-xs); padding: 2px 9px; border-radius: 999px; border: 1px solid var(--line); color: var(--ink-3); }
.st-chip.warn { color: #f3c878; border-color: rgba(224,168,90,.5); background: rgba(224,168,90,.1); }
.st-chip.ok-chip { color: #9be4b0; border-color: rgba(82,150,101,.48); background: rgba(82,150,101,.12); }

html[data-theme="light"] .st-chip.warn { color: #b45309; border-color: rgba(212,136,6,.42); background: rgba(212,136,6,.10); }
html[data-theme="light"] .st-chip.ok-chip { color: #15803d; border-color: rgba(28,166,100,.40); background: rgba(28,166,100,.10); }

/* Mistgate 摘要区 */
.mg-summary { margin: 14px 0 4px; padding: 12px 14px; border-radius: 10px; background: rgba(12, 15, 18, .65); border: 1px solid var(--line-soft); display: flex; flex-direction: column; gap: 10px; }
html[data-theme="light"] .mg-summary { background: #f8fafc; }
.mg-summary-top { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.mg-profile-title { font-size: var(--fs-base); font-weight: 650; color: var(--ink); }
.mg-announce { font-size: var(--fs-xs); color: var(--ink-3); margin-top: 3px; line-height: 1.45; }
.mg-badges { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.mg-proto-badge { font-family: var(--mono); font-size: var(--fs-2xs); padding: 2px 8px; border-radius: 6px; font-weight: 600; border: 1px solid var(--line); }
.mg-proto-badge.vless { color: #93a6e0; border-color: rgba(85,107,178,.45); background: rgba(85,107,178,.14); }
.mg-proto-badge.hy2 { color: #f3c878; border-color: rgba(217,154,56,.45); background: rgba(217,154,56,.12); }
.mg-proto-badge.vmess { color: #9be4b0; border-color: rgba(82,150,101,.45); background: rgba(82,150,101,.12); }

html[data-theme="light"] .mg-proto-badge.vless { color: #1d58d8; border-color: rgba(42,109,244,.36); background: rgba(42,109,244,.08); }
html[data-theme="light"] .mg-proto-badge.hy2 { color: #b45309; border-color: rgba(201,133,0,.38); background: rgba(201,133,0,.09); }
html[data-theme="light"] .mg-proto-badge.vmess { color: #15803d; border-color: rgba(28,166,100,.38); background: rgba(28,166,100,.09); }

.mg-quota { display: flex; flex-direction: column; gap: 6px; }
.mg-quota-row { display: flex; justify-content: space-between; align-items: center; gap: 10px; font-size: var(--fs-xs); color: var(--ink-2); flex-wrap: wrap; }
.mg-quota-row code { font-size: var(--fs-2xs); color: var(--ink-3); }
.mg-bar { height: 6px; border-radius: 999px; background: rgba(255,255,255,.07); overflow: hidden; }
html[data-theme="light"] .mg-bar { background: rgba(15,23,42,.08); }
.mg-bar-fill { height: 100%; border-radius: 999px; background: linear-gradient(90deg, var(--accent), var(--ok)); transition: width .25s ease; }
.mg-placeholder-alert { padding: 8px 10px; border-radius: 7px; font-size: var(--fs-xs); color: #f3c878; background: rgba(224,168,90,.12); border: 1px solid rgba(224,168,90,.45); }
html[data-theme="light"] .mg-placeholder-alert { color: #b45309; background: rgba(212,136,6,.10); border-color: rgba(212,136,6,.42); }
.mg-footer { padding: 12px 0 10px; display: flex; flex-direction: column; gap: 8px; }
.mg-sync-time { font-size: var(--fs-xs); color: var(--ink-3); }

/* 表单行 */
.st-row { display: flex; align-items: center; justify-content: space-between; gap: 20px; padding: 16px 0; border-bottom: 1px solid var(--line-soft); }
.st-row:last-child { border-bottom: 0; }
.st-row.pref-row { padding: 13px 0; }
.st-row.tight { padding: 13px 0 4px; border-bottom: 0; }
.st-meta { flex: 1; min-width: 0; }
.st-meta .t { font-size: var(--fs-base); font-weight: 550; color: var(--ink); display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.st-meta .t code { font-size: var(--fs-2xs); font-weight: 400; color: var(--ink-3); background: var(--subtle-fill); padding: 1px 6px; border-radius: 4px; }
.st-meta .d { font-size: var(--fs-sm); color: var(--ink-3); margin-top: 4px; line-height: 1.55; }
.st-meta .d.warn-text { color: color-mix(in srgb, var(--warn) 85%, var(--ink-3)); }
.st-ctrl { flex: 0 0 auto; display: flex; justify-content: flex-end; }
.st-ctrl.wide-ctrl { width: 320px; max-width: 100%; }
.hwid-input { width: 210px; max-width: 100%; }
.chg { width: 6px; height: 6px; border-radius: 50%; background: var(--gold); box-shadow: 0 0 6px color-mix(in srgb, var(--gold) 80%, transparent); display: inline-block; }

/* 分段选择器 */
.seg { display: inline-flex; padding: 3px; gap: 2px; border-radius: 9px; background: var(--input-bg); border: 1px solid var(--line-soft); flex-wrap: wrap; }
html[data-theme="light"] .seg { background: var(--sunk); }
.seg button { padding: 5px 12px; font-size: var(--fs-sm); border: 0; border-radius: 6px; background: transparent; color: var(--ink-3); cursor: pointer; font-family: var(--mono); transition: background .12s, color .12s; }
.seg button:hover:not(:disabled):not(.on) { color: var(--ink); background: var(--subtle-fill); }
.seg button.on { background: var(--accent); color: #fff; font-weight: 600; box-shadow: 0 1px 6px rgba(0,0,0,.22); }
.seg button:disabled { opacity: .45; cursor: not-allowed; }

/* 开关 */
.sw { display: inline-flex; align-items: center; gap: 9px; cursor: pointer; user-select: none; }
.sw input { position: absolute; opacity: 0; width: 0; height: 0; }
.sw .track { position: relative; width: 38px; height: 21px; border-radius: 999px; background: var(--switch-track); transition: background .18s; flex: 0 0 auto; }
.sw .track::before { content: ''; position: absolute; left: 3px; top: 3px; width: 15px; height: 15px; border-radius: 50%; background: #fff; transition: transform .18s; box-shadow: 0 1px 3px rgba(0,0,0,.3); }
.sw input:checked + .track { background: var(--accent); }
.sw.danger input:checked + .track { background: var(--bad); }
.sw input:checked + .track::before { transform: translateX(17px); }
.sw input:focus-visible + .track { outline: 2px solid var(--accent); outline-offset: 2px; }
.sw input:disabled + .track { opacity: .45; }
.sw .lbl { font-size: var(--fs-sm); color: var(--ink-2); min-width: 24px; }

/* 维护动作行 */
.st-act { display: flex; align-items: center; gap: 14px; padding: 15px 0; border-bottom: 1px solid var(--line-soft); }
.st-act:last-child { border-bottom: 0; }
.st-act .ico { width: 34px; height: 34px; border-radius: 9px; display: grid; place-items: center; background: var(--accent-wash); border: 1px solid color-mix(in srgb, var(--accent) 32%, transparent); flex: 0 0 auto; }
.st-act .ico svg { width: 16px; height: 16px; fill: none; stroke: #93a6e0; stroke-width: 1.7; stroke-linecap: round; stroke-linejoin: round; }
html[data-theme="light"] .st-act .ico svg { stroke: var(--accent); }

/* 键值列表 */
.st-kv { display: flex; flex-direction: column; margin: 2px 0 0; padding: 0; width: 100%; min-width: 0; }
.st-kv > div { display: flex; justify-content: space-between; align-items: center; gap: 12px; width: 100%; min-width: 0; padding: 8px 0; border-bottom: 1px dashed var(--line-soft); font-size: var(--fs-sm); box-sizing: border-box; }
.st-kv > div:last-child { border-bottom: 0; }
.st-kv dt { margin: 0; padding: 0; color: var(--ink-3); flex: 0 0 auto; white-space: nowrap; font-size: var(--fs-sm); }
.st-kv dd { margin: 0; padding: 0 2px 0 0; flex: 1 1 auto; min-width: 0; color: var(--ink-2); text-align: right; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--fs-sm); }
.st-kv dd.strong { color: var(--ink); font-weight: 600; font-size: var(--fs-base); }
.st-kv dd.mono { font-family: var(--mono); font-size: var(--fs-sm); }

.st-note { font-size: var(--fs-sm); color: var(--ink-3); line-height: 1.6; margin: 12px 0 10px; }
.console-name-row { flex-direction: column; align-items: stretch; gap: 10px; padding: 14px 0; border-bottom: 1px solid var(--line-soft); }
.console-name-ctrl { display: flex; align-items: center; gap: 8px; width: 100%; }
.console-name-input { flex: 1 1 auto; min-width: 0; font-family: var(--sans) !important; }
.st-input { width: 100%; box-sizing: border-box; padding: 7px 10px; font-size: var(--fs-sm); border-radius: 8px; background: var(--input-bg); border: 1px solid var(--line); color: var(--ink); font-family: var(--mono); }
.st-input:focus { outline: none; border-color: var(--accent); }
.st-inline { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.ok-text { font-size: var(--fs-sm); color: var(--ok); }
.bad-text { font-size: var(--fs-sm); color: #ff9b92; }
html[data-theme="light"] .bad-text { color: var(--bad); }

/* 底部浮动保存栏 */
.st-savebar {
  position: sticky; bottom: 16px; margin-top: 18px; z-index: 20;
  display: flex; align-items: center; justify-content: space-between; gap: 16px;
  padding: 11px 16px; border-radius: 12px;
  background: rgba(24, 28, 33, .92); border: 1px solid rgba(224,168,90,.45);
  backdrop-filter: blur(14px); -webkit-backdrop-filter: blur(14px);
  box-shadow: 0 12px 36px rgba(0,0,0,.5);
}
html[data-theme="light"] .st-savebar {
  background: rgba(255, 255, 255, 0.94);
  border-color: rgba(212, 136, 6, 0.45);
  box-shadow: 0 12px 32px rgba(15, 23, 42, 0.12);
}
.st-savebar .st-inline { margin: 0; }
.st-savebar-txt { display: inline-flex; align-items: center; gap: 9px; font-size: var(--fs-sm); color: var(--ink); }
.bar-enter-active, .bar-leave-active { transition: opacity .18s, transform .18s; }
.bar-enter-from, .bar-leave-to { opacity: 0; transform: translateY(10px); }

/* 响应式适配 */
@media (max-width: 1220px) {
  .st-grid { grid-template-columns: 1fr; }
}

@media (max-width: 1180px) {
  .st-stats { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .st-console-grid { grid-template-columns: 1fr; }
}

@media (max-width: 768px) {
  .st-page {
    padding: 14px 14px calc(96px + env(safe-area-inset-bottom));
    overflow-x: clip;
  }

  .st-head {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    margin-bottom: 10px;
  }

  .st-head .st-btn {
    width: 100%;
    min-height: 40px;
  }

  .st-stats {
    gap: 8px;
    margin-bottom: 12px;
  }

  .st-stat {
    padding: 8px 10px;
  }

  .st-stat .v {
    font-size: var(--fs-base);
  }

  .st-card {
    padding: 4px 14px 8px;
  }

  .st-card-head {
    flex-wrap: wrap;
    gap: 8px;
    padding: 14px 0 10px;
  }

  .st-row {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    padding: 14px 0;
  }

  /* 开关类设置项在手机端保持与标签同行，更符合移动端直觉 */
  .st-row:has(.sw),
  .st-row.tight {
    flex-direction: row;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
  }

  .st-row:has(.sw) .st-ctrl {
    width: auto;
    flex: 0 0 auto;
    justify-content: flex-end;
  }

  .st-ctrl,
  .st-ctrl.wide-ctrl,
  .console-name-ctrl-inline,
  .hwid-input {
    width: 100%;
    justify-content: flex-start;
  }

  .st-session-foot .st-btn {
    width: 100%;
    min-height: 42px;
  }

  .st-input,
  .hwid-input,
  .console-name-input {
    font-size: 16px;
    min-height: 42px;
  }

  .console-name-ctrl .st-btn {
    min-height: 42px;
    flex: 0 0 auto;
  }

  .seg {
    width: 100%;
    display: flex;
  }

  .seg button {
    flex: 1 1 auto;
    min-height: 36px;
    padding: 6px 8px;
    text-align: center;
  }

  .st-act {
    flex-wrap: wrap;
    align-items: center;
    gap: 10px 12px;
    padding: 13px 0;
  }

  .st-act .st-meta {
    flex: 1 1 calc(100% - 50px);
  }

  .st-act .st-btn {
    width: 100%;
    min-height: 40px;
  }

  .mg-footer .st-inline {
    width: 100%;
  }

  .mg-footer .st-inline .st-btn {
    flex: 1 1 auto;
    min-height: 40px;
  }

  .mg-sync-time {
    flex: 1 0 100%;
  }

  .st-btn.block {
    min-height: 42px;
  }

  .st-savebar {
    position: sticky;
    bottom: calc(64px + env(safe-area-inset-bottom));
    z-index: 90;
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    padding: 12px 14px;
  }

  .st-savebar .st-inline {
    width: 100%;
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 8px;
  }

  .st-savebar .st-btn {
    width: 100%;
    min-height: 40px;
  }
}

.st-btn.sm { padding: 4px 10px; font-size: var(--fs-xs); border-radius: 6px; }
.st-btn.warn-btn { color: var(--warn); border-color: color-mix(in srgb, var(--warn) 42%, transparent); }
.st-btn.warn-btn:hover:not(:disabled) { background: color-mix(in srgb, var(--warn) 12%, transparent); border-color: var(--warn); color: var(--warn); }
.st-chip.bad-chip { color: var(--bad); border-color: color-mix(in srgb, var(--bad) 45%, transparent); background: color-mix(in srgb, var(--bad) 12%, transparent); }

.st-act-btns { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; flex: 0 0 auto; }
.st-empty-note { padding: 14px 0 12px; font-size: var(--fs-sm); color: var(--ink-3); }

/* 内联运行时日志级别标注与热生效按钮 */
.st-inline-badge {
  font-size: var(--fs-2xs);
  font-weight: 500;
  padding: 1px 7px;
  border-radius: 999px;
  color: var(--ok);
  background: color-mix(in srgb, var(--ok) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--ok) 32%, transparent);
}
.st-ctrl-stack {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 6px;
}
.rt-apply-btn {
  padding: 3px 9px;
  font-size: var(--fs-xs);
  border-radius: 6px;
}

/* 右侧栏系统维护与能力矩阵适配 */
.side-maint-card .st-act {
  flex-direction: column;
  align-items: stretch;
  gap: 10px;
  padding: 13px 0;
}
.side-maint-card .st-act:last-child {
  padding-bottom: 2px;
}
.st-act-head {
  display: flex;
  align-items: flex-start;
  gap: 11px;
  min-width: 0;
}
.side-maint-card .st-act-btns {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  width: 100%;
}
.side-maint-card .st-act-btns .st-btn,
.side-act-full {
  width: 100%;
  padding: 6px 10px;
  font-size: var(--fs-sm);
}
.side-act-span {
  grid-column: 1 / -1;
}
.side-svc-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.side-svc-chip {
  font-size: var(--fs-2xs);
  padding: 1px 7px;
}

/* 后端能力矩阵 */
.cap-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(156px, 1fr));
  gap: 8px;
  padding: 12px 0 14px;
}

.side-cap-grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 7px;
  padding: 12px 0 2px;
}

.side-cap-grid .cap-badge {
  padding: 6px 8px;
  gap: 6px;
  font-size: var(--fs-xs);
}

.side-cap-grid .cap-state {
  font-size: var(--fs-2xs);
}

.cap-badge {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  font-size: var(--fs-sm);
  min-width: 0;
}

.cap-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex: 0 0 auto;
  background: var(--ink-3);
}

.cap-badge.cap-ok {
  border-color: color-mix(in srgb, var(--ok) 32%, var(--line-soft));
  background: color-mix(in srgb, var(--ok) 8%, var(--subtle-fill));
}

.cap-badge.cap-ok .cap-dot {
  background: var(--ok);
  box-shadow: 0 0 6px color-mix(in srgb, var(--ok) 60%, transparent);
}

.cap-badge.cap-off .cap-dot {
  background: var(--warn);
}

.cap-name {
  color: var(--ink);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex: 1 1 auto;
}

.cap-state {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  flex: 0 0 auto;
}

.cap-badge.cap-ok .cap-state {
  color: var(--ok);
}

.cap-badge.cap-off .cap-state {
  color: var(--warn);
}

/* 订阅源列表 */
.st-prov-list { margin-top: 8px; padding: 10px 0 6px; border-top: 1px solid var(--line-soft); display: flex; flex-direction: column; gap: 8px; }
.st-prov-head { font-size: var(--fs-xs); color: var(--ink-3); font-weight: 600; }
.st-prov-item { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding: 8px 10px; border-radius: 8px; border: 1px solid var(--line-soft); background: var(--subtle-fill); flex-wrap: wrap; }
.st-prov-info { display: flex; align-items: center; gap: 8px; min-width: 0; flex-wrap: wrap; }
.st-prov-meta { font-size: var(--fs-xs); color: var(--ink-3); padding: 1px 6px; border-radius: 4px; background: var(--badge-bg); }

/* 订阅服务端探测结果 */
.mg-probe-box {
  margin-top: 4px;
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

/* 控制面与宿主机 (honkd) */
.st-card.sys-card {
  border-color: color-mix(in srgb, var(--ok) 28%, var(--line-soft));
}
.sys-block {
  padding: 14px 0;
  border-bottom: 1px solid var(--line-soft);
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sys-block-last {
  border-bottom: 0;
  padding-bottom: 14px;
}
.sys-block-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.sys-block-title {
  font-size: var(--fs-base);
  font-weight: 600;
  color: var(--ink);
}
.sys-block-sub {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  margin-top: 3px;
  line-height: 1.5;
}
.sys-block-sub code {
  font-size: var(--fs-2xs);
  color: var(--ink-2);
  background: var(--subtle-fill);
  padding: 1px 5px;
  border-radius: 4px;
}
.sys-meta-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}
.sys-meta-item {
  padding: 9px 11px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.sys-meta-item .k {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
.sys-meta-item .v {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sys-meta-item .v.ok-val { color: var(--ok); }
.sys-meta-item .v.bad-val { color: var(--bad); }
.sys-meta-item .s {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sys-checks-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  flex-wrap: wrap;
}
.sys-checks-summary {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: var(--fs-sm);
  font-weight: 500;
  color: var(--ink-2);
}
.sys-checks-summary.has-issue {
  color: var(--warn);
}
.sys-checks {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sys-check-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 7px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
}
.sys-check-main {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1 1 auto;
  flex-wrap: wrap;
}
.sys-check-name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--ink);
  flex: 0 0 auto;
}
.sys-check-code {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  background: var(--badge-bg);
  padding: 1px 5px;
  border-radius: 4px;
  flex: 0 0 auto;
}
.sys-check-detail {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1 1 160px;
}
.sys-badge {
  flex: 0 0 auto;
  font-size: var(--fs-2xs);
  font-weight: 700;
  padding: 2px 7px;
  border-radius: 999px;
  border: 1px solid var(--line);
  color: var(--ink-2);
}
.sys-badge.ok {
  color: var(--ok);
  border-color: color-mix(in srgb, var(--ok) 45%, transparent);
  background: color-mix(in srgb, var(--ok) 12%, transparent);
}
.sys-badge.warn {
  color: var(--warn);
  border-color: color-mix(in srgb, var(--warn) 48%, transparent);
  background: color-mix(in srgb, var(--warn) 12%, transparent);
}
.sys-badge.fail {
  color: var(--bad);
  border-color: color-mix(in srgb, var(--bad) 48%, transparent);
  background: color-mix(in srgb, var(--bad) 12%, transparent);
}
.sys-tune-metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}
.sys-metric {
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.sys-metric .k {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
.sys-metric .v {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sys-tune-row {
  padding: 6px 0 0 !important;
  border-bottom: 0 !important;
}
.sys-tune-ctrl {
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
}
.sys-rec-hint {
  font-size: var(--fs-2xs);
  color: var(--ok);
  background: color-mix(in srgb, var(--ok) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--ok) 32%, transparent);
  padding: 1px 7px;
  border-radius: 999px;
  font-weight: 500;
}
.sys-kernel-head {
  align-items: center;
}
.sys-kernel-head-main {
  min-width: 0;
  flex: 1 1 auto;
}
.sys-kernel-head-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  flex-wrap: wrap;
}
.sys-metric .v.ok-val { color: var(--ok); }
.sys-kernel-panel {
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  display: flex;
  flex-direction: column;
  gap: 11px;
}
.sys-kernel-detect {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px 14px;
  flex-wrap: wrap;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
}
.sys-kernel-detect-hw {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
  color: var(--ink-2);
}
.sys-kernel-detect-hw code {
  font-size: var(--fs-xs);
  color: var(--ink);
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  border-radius: 5px;
  padding: 1px 5px;
}
.sys-kernel-detect-tag {
  font-size: var(--fs-2xs);
  font-weight: 600;
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 32%, transparent);
  border-radius: 999px;
  padding: 1px 7px;
  white-space: nowrap;
}
.sys-kernel-detect-target {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--fs-sm);
  color: var(--ink-2);
  white-space: nowrap;
}
.sys-kernel-detect-target strong {
  color: var(--ink);
  font-size: var(--fs-sm);
  font-weight: 650;
}
.sys-kernel-adv-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.sys-kernel-adv-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 9px;
  border-radius: 6px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  color: var(--ink-2);
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: border-color 0.14s, color 0.14s;
}
.sys-kernel-adv-toggle:hover {
  border-color: var(--line);
  color: var(--ink);
}
.sys-kernel-adv-caret {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
}
.sys-kernel-adv-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
.sys-kernel-controls {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.sys-kernel-field {
  display: grid;
  grid-template-columns: 78px minmax(0, 1fr);
  align-items: center;
  gap: 10px;
}
.sys-kernel-field .seg {
  justify-self: start;
}
.sys-kernel-label {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  font-weight: 500;
  white-space: nowrap;
}
.sys-kernel-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding-top: 10px;
  border-top: 1px dashed var(--line-soft);
}
.sys-kernel-check {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  width: auto;
  font-size: var(--fs-sm);
  color: var(--ink-2);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
  flex-shrink: 0;
}
.sys-kernel-check input[type="checkbox"] {
  width: 15px;
  height: 15px;
  flex: 0 0 auto;
  margin: 0;
  padding: 0;
  accent-color: var(--accent);
  cursor: pointer;
}
.sys-kernel-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}
.sys-dismiss-btn {
  padding: 3px 9px;
  font-size: var(--fs-xs);
  border-radius: 6px;
}

/* 实时内核升级进度卡片 */
.sys-kernel-progress {
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.sys-kernel-progress.is-running {
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line-soft));
}
.sys-kernel-progress.is-succeeded {
  border-color: color-mix(in srgb, var(--ok) 45%, var(--line-soft));
}
.sys-kernel-progress.is-failed {
  border-color: color-mix(in srgb, var(--bad) 45%, var(--line-soft));
}
.sys-kprog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.sys-kprog-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  min-width: 0;
  font-size: var(--fs-sm);
  color: var(--ink);
}
.sys-kprog-step {
  font-size: var(--fs-sm);
  color: var(--ink-2);
}
.sys-kprog-meta {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}
.sys-kprog-pct {
  font-size: var(--fs-sm);
  font-weight: 700;
  color: var(--ink);
  min-width: 36px;
  text-align: right;
}
.sys-kprog-bar {
  width: 100%;
  height: 8px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--line) 75%, transparent);
  overflow: hidden;
}
.sys-kprog-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--accent);
  transition: width 0.35s ease;
}
.sys-kprog-fill.is-running {
  background: linear-gradient(90deg, var(--accent), color-mix(in srgb, var(--accent) 70%, #60a5fa), var(--accent));
  background-size: 200% 100%;
  animation: kprog-shimmer 1.8s linear infinite;
}
.sys-kprog-fill.is-succeeded {
  background: var(--ok);
}
.sys-kprog-fill.is-failed {
  background: var(--bad);
}
@keyframes kprog-shimmer {
  0% { background-position: 200% 0; }
  100% { background-position: -200% 0; }
}
.sys-kprog-steps {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.sys-kprog-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--fs-xs);
  color: var(--ink-3);
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
}
.sys-kprog-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--line);
  flex: 0 0 auto;
}
.sys-kprog-chip.done {
  color: var(--ok);
  border-color: color-mix(in srgb, var(--ok) 40%, transparent);
  background: color-mix(in srgb, var(--ok) 10%, transparent);
}
.sys-kprog-chip.done .sys-kprog-dot {
  background: var(--ok);
}
.sys-kprog-chip.active {
  color: var(--accent);
  border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  font-weight: 600;
}
.sys-kprog-chip.active .sys-kprog-dot {
  background: var(--accent);
  box-shadow: 0 0 6px var(--accent);
}
.sys-kprog-chip.failed {
  color: var(--bad);
  border-color: color-mix(in srgb, var(--bad) 45%, transparent);
  background: color-mix(in srgb, var(--bad) 10%, transparent);
}
.sys-kprog-chip.failed .sys-kprog-dot {
  background: var(--bad);
}
.sys-kprog-terminal {
  max-height: 220px;
  min-height: 84px;
  overflow: auto;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid rgba(148, 163, 184, 0.2);
  background: #0f172a;
  color: #e2e8f0;
  font-size: var(--fs-xs);
  line-height: 1.55;
}
.sys-kprog-log-line {
  white-space: pre-wrap;
  word-break: break-word;
}
.sys-kprog-log-empty {
  color: #94a3b8;
  font-family: var(--sans);
  font-size: var(--fs-sm);
}

/* TCP BDP 调优面板 */
.sys-extras-box {
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.sys-extras-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.sys-extras-title-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.sys-extras-title {
  font-size: var(--fs-sm);
  font-weight: 650;
  color: var(--ink);
}
.sys-extras-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}
.sys-extra-card {
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  display: flex;
  flex-direction: column;
  gap: 7px;
  min-width: 0;
  transition: border-color 0.14s, background 0.14s;
}
.sys-extra-card.active {
  border-color: color-mix(in srgb, var(--ok) 38%, var(--line-soft));
  background: color-mix(in srgb, var(--ok) 5%, var(--card-bg));
}
.sys-extra-top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
}
.sys-extra-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.sys-extra-name-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.sys-extra-name {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
}
.sys-extra-status {
  font-size: var(--fs-2xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 999px;
  white-space: nowrap;
}
.sys-extra-status.ok {
  color: var(--ok);
  background: color-mix(in srgb, var(--ok) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--ok) 35%, transparent);
}
.sys-extra-status.off,
.sys-extra-status.dim {
  color: var(--ink-3);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
}
.sys-extra-unit {
  font-size: var(--fs-xs);
  font-family: var(--mono);
  color: var(--ink-3);
}
.sys-extra-sw {
  flex: 0 0 auto;
}
.sys-extra-detail {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  line-height: 1.45;
  word-break: break-word;
}

/* 全局高级性能参数网格 */
.adv-perf-section {
  padding: 12px 0 4px;
  border-top: 1px dashed var(--line-soft);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.adv-perf-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.adv-perf-title {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
}
.adv-perf-sub {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
.adv-perf-sub code {
  font-family: var(--mono);
  font-size: var(--fs-xs);
  color: var(--ink-2);
}
.adv-perf-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px 12px;
}
.adv-perf-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
}
.adv-perf-field.is-missing {
  opacity: 0.68;
}
.adv-perf-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--ink);
}
.adv-perf-label code {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  background: var(--subtle-fill);
  padding: 1px 5px;
  border-radius: 4px;
}
.adv-perf-input {
  width: 100%;
  padding: 5px 9px;
  font-size: var(--fs-sm);
}
.adv-perf-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  line-height: 1.35;
}

.sys-tune-panel {
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sys-tune-field-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px 16px;
  flex-wrap: wrap;
  padding-bottom: 12px;
  border-bottom: 1px dashed var(--line-soft);
}
.sys-tune-field-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  flex: 1 1 220px;
  min-width: 0;
}
.sys-tune-field-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
}
.sys-tune-field-desc {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  line-height: 1.45;
}
.sys-tune-seg button {
  font-family: var(--sans);
}
.sys-tune-input-stack {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 7px;
  flex: 0 1 auto;
}
.sys-tune-input-line {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.sys-tune-num-input {
  width: 110px;
  padding: 5px 9px;
  font-size: var(--fs-sm);
  text-align: right;
}
.sys-tune-unit {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  font-family: var(--mono);
  min-width: 28px;
}
.sys-tune-chips {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
.sys-preset-chip {
  padding: 3px 8px;
  font-size: var(--fs-xs);
  line-height: 1.35;
  border-radius: 6px;
  border: 1px solid var(--line);
  background: var(--card-bg);
  color: var(--ink-2);
  cursor: pointer;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
  white-space: nowrap;
}
.sys-preset-chip:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line));
  color: var(--ink);
}
.sys-preset-chip.on {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 600;
}
.sys-preset-chip:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.sys-probe-note {
  font-size: var(--fs-xs);
  color: var(--ok);
  line-height: 1.45;
  text-align: right;
}
.sys-tune-algo-grid {
  display: flex;
  align-items: center;
  gap: 12px 24px;
  flex-wrap: wrap;
}
.sys-tune-algo-item {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.sys-tune-algo-label {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  font-weight: 500;
  white-space: nowrap;
}
.sys-bdp-preview {
  padding: 9px 12px;
  border-radius: 8px;
  border: 1px solid color-mix(in srgb, var(--accent) 28%, var(--line-soft));
  background: color-mix(in srgb, var(--accent) 7%, var(--card-bg));
}
.sys-bdp-preview-items {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
  color: var(--ink-2);
}
.sys-bdp-item strong {
  color: var(--ink);
  font-weight: 650;
}
.sys-bdp-sep {
  color: var(--ink-3);
}
.sys-bdp-formula {
  margin-left: auto;
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
.sys-tune-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding-top: 2px;
}
.sys-tune-footer-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.sys-kernel-plan {
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.sys-kernel-plan-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--fs-sm);
  color: var(--ink-2);
  flex-wrap: wrap;
}
.sys-kernel-plan-head strong {
  color: var(--ink);
}
.sys-kernel-plan-msg {
  font-size: var(--fs-sm);
  line-height: 1.5;
}
.sys-kernel-pre {
  margin: 0;
  padding: 8px 10px;
  border-radius: 7px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  color: var(--ink-2);
  font-size: var(--fs-xs);
  line-height: 1.55;
  overflow-x: auto;
  max-height: 200px;
  white-space: pre-wrap;
  word-break: break-word;
}
.sys-feedback {
  font-size: var(--fs-sm);
  line-height: 1.5;
}

/* 系统与引擎日志 */
.log-source-bar { padding-top: 12px; }
.log-source-seg button { font-family: var(--sans); }
.log-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding: 12px 0 10px; flex-wrap: wrap; }
.log-filter-wrap { display: flex; align-items: center; gap: 8px; }
.log-count { font-size: var(--fs-xs); color: var(--ink-3); }
.log-level-select { width: auto; min-width: 104px; padding: 5px 10px; font-size: var(--fs-sm); }
.log-file-bar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-bottom: 8px; font-size: var(--fs-xs); color: var(--ink-3); }
.log-file-bar code { font-size: var(--fs-xs); color: var(--ink-2); background: var(--sunk); border: 1px solid var(--line-soft); border-radius: 5px; padding: 1px 6px; word-break: break-all; }
.log-error { margin-bottom: 8px; padding: 7px 10px; border-radius: 7px; font-size: var(--fs-sm); color: var(--bad); background: color-mix(in srgb, var(--bad) 10%, transparent); border: 1px solid color-mix(in srgb, var(--bad) 35%, transparent); }
.log-console { margin-bottom: 14px; max-height: 280px; min-height: 110px; overflow: auto; padding: 10px 12px; border-radius: 9px; border: 1px solid var(--line-soft); background: var(--sunk); font-size: var(--fs-xs); line-height: 1.55; }
.log-line { display: flex; align-items: baseline; gap: 7px; padding: 1px 0; word-break: break-word; }
.sys-log-idx { color: var(--ink-3); flex: 0 0 auto; min-width: 28px; text-align: right; font-size: var(--fs-2xs); user-select: none; opacity: .75; }
.sys-log-text { color: var(--ink); flex: 1 1 auto; min-width: 0; white-space: pre-wrap; }
.sys-log-line.is-warn .sys-log-text { color: var(--warn); }
.sys-log-line.is-error .sys-log-text { color: var(--bad); }
.log-ts { color: var(--ink-3); flex: 0 0 auto; font-size: var(--fs-xs); }
.log-lvl { flex: 0 0 auto; font-size: var(--fs-2xs); font-weight: 700; padding: 0 5px; border-radius: 4px; background: var(--subtle-fill); color: var(--ink-2); }
.log-lvl.lvl-info { color: var(--ok); background: color-mix(in srgb, var(--ok) 14%, transparent); }
.log-lvl.lvl-warn, .log-lvl.lvl-warning { color: var(--warn); background: color-mix(in srgb, var(--warn) 14%, transparent); }
.log-lvl.lvl-error, .log-lvl.lvl-fatal { color: var(--bad); background: color-mix(in srgb, var(--bad) 14%, transparent); }
.log-lvl.lvl-debug, .log-lvl.lvl-trace { color: var(--accent); background: color-mix(in srgb, var(--accent) 14%, transparent); }
.log-target { color: var(--ink-3); flex: 0 0 auto; font-size: var(--fs-xs); }
.log-msg { color: var(--ink); flex: 1 1 auto; min-width: 0; }
.log-empty { color: var(--ink-3); text-align: center; padding: 28px 10px; font-family: var(--sans); font-size: var(--fs-sm); }

/* 分组导航栏 (Segmented Tabs) */
.st-tabs {
  margin-bottom: 16px;
  overflow-x: auto;
  overflow-y: hidden;
  -webkit-overflow-scrolling: touch;
  scrollbar-width: none;
}
.st-tabs::-webkit-scrollbar { display: none; }
.st-tabs-track {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px;
  border-radius: 11px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  box-shadow: var(--card-shadow);
  min-width: max-content;
}
html[data-theme="light"] .st-tabs-track {
  background: var(--card-bg);
  border-color: var(--line);
}
.st-tabs-group-lbl {
  font-size: var(--fs-2xs);
  font-weight: 600;
  letter-spacing: 0.04em;
  color: var(--ink-3);
  padding: 0 5px 0 8px;
  user-select: none;
  white-space: nowrap;
  flex: 0 0 auto;
}
.st-tabs-divider {
  width: 1px;
  height: 18px;
  background: var(--line);
  margin: 0 4px;
  flex: 0 0 auto;
}
.st-tab-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 7px 13px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-base);
  font-weight: 500;
  line-height: 1.35;
  cursor: pointer;
  white-space: nowrap;
  transition: background .15s ease, color .15s ease, box-shadow .15s ease;
}
.st-tab-step {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 1px 5px;
  border-radius: 4px;
  font-size: var(--fs-2xs);
  font-weight: 700;
  line-height: 1.3;
  color: var(--ink-3);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  transition: background .15s ease, color .15s ease, border-color .15s ease;
}
.st-tab-btn:hover:not(.on) .st-tab-step {
  color: var(--accent);
  border-color: color-mix(in srgb, var(--accent) 36%, var(--line));
  background: color-mix(in srgb, var(--accent) 10%, transparent);
}
.st-tab-btn.on .st-tab-step {
  color: #fff;
  background: rgba(255, 255, 255, 0.22);
  border-color: rgba(255, 255, 255, 0.32);
}

/* DNS 引擎页签快捷入口条 */
.st-dns-panel :deep(.mosdns-card.is-card) {
  margin-bottom: 0;
}
.st-dns-links-card {
  padding: 14px 18px;
}
.st-dns-links-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
}
.st-dns-links-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1 1 280px;
}
.st-dns-links-title {
  font-size: var(--fs-base);
  font-weight: 650;
  color: var(--ink);
}
.st-dns-links-sub {
  font-size: var(--fs-sm);
  color: var(--ink-3);
  line-height: 1.5;
}
.st-dns-links-sub code {
  color: var(--ink-2);
  background: var(--subtle-fill);
  padding: 1px 5px;
  border-radius: 4px;
  font-size: var(--fs-xs);
}
.st-dns-links-acts {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  flex: 0 0 auto;
}
.st-tab-btn:hover:not(.on) {
  color: var(--ink);
  background: var(--subtle-fill);
}
.st-tab-btn:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 1px;
}
.st-tab-btn.on {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
  box-shadow: 0 2px 8px color-mix(in srgb, var(--accent) 34%, transparent);
}
.st-tab-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 6px;
  border-radius: 999px;
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  font-weight: 700;
  line-height: 1;
}
.st-tab-badge.warn {
  color: #f3c878;
  background: rgba(224, 168, 90, 0.18);
  border: 1px solid rgba(224, 168, 90, 0.45);
}
html[data-theme="light"] .st-tab-badge.warn {
  color: #b45309;
  background: rgba(212, 136, 6, 0.14);
  border-color: rgba(212, 136, 6, 0.42);
}
.st-tab-btn.on .st-tab-badge.warn {
  color: #fff;
  background: rgba(255, 255, 255, 0.22);
  border-color: rgba(255, 255, 255, 0.38);
}
.st-tab-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: 0 0 auto;
}
.st-tab-dot.live {
  background: var(--ok);
  box-shadow: 0 0 7px color-mix(in srgb, var(--ok) 75%, transparent);
}
.st-tab-btn.on .st-tab-dot.live {
  background: #86efac;
  box-shadow: 0 0 7px rgba(134, 239, 172, 0.85);
}
.st-tab-dot.warn {
  background: var(--warn);
  box-shadow: 0 0 7px color-mix(in srgb, var(--warn) 75%, transparent);
}
.st-tab-btn.on .st-tab-dot.warn {
  background: #fde047;
  box-shadow: 0 0 7px rgba(253, 224, 71, 0.85);
}
.st-tab-dot.running {
  background: var(--accent);
  box-shadow: 0 0 0 0 color-mix(in srgb, var(--accent) 65%, transparent);
  animation: st-tab-pulse 1.5s ease-out infinite;
}
.st-tab-btn.on .st-tab-dot.running {
  background: #fff;
  box-shadow: 0 0 0 0 rgba(255, 255, 255, 0.7);
}
@keyframes st-tab-pulse {
  0% { box-shadow: 0 0 0 0 currentColor; opacity: 1; }
  70% { box-shadow: 0 0 0 6px transparent; opacity: 0.85; }
  100% { box-shadow: 0 0 0 0 transparent; opacity: 1; }
}

/* 统一折叠区块样式 */
.st-card-head:last-child {
  border-bottom: 0;
}
.st-card-head-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  flex-wrap: wrap;
}
.st-host-stack {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}
.sys-card-body {
  padding: 14px 0 12px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.st-fold-section {
  border-top: 1px solid var(--line-soft);
  padding: 12px 0 10px;
}
.st-row + .st-fold-section {
  border-top: 0;
}
.st-fold-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--line-soft);
  background: var(--subtle-fill);
  flex-wrap: wrap;
}
.st-fold-meta {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1 1 220px;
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
  font-size: var(--fs-xs);
  line-height: 1.4;
  border-radius: 7px;
  border: 1px solid var(--line);
  background: var(--btn-bg);
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
  flex: 0 0 auto;
  transition: background .14s, border-color .14s, color .14s;
}
.st-btn.st-fold-toggle {
  padding: 6px 14px;
  font-size: var(--fs-sm);
  border-radius: 8px;
}
.st-fold-toggle:hover:not(:disabled) {
  background: var(--btn-hover);
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}
.st-fold-toggle:disabled {
  opacity: .45;
  cursor: not-allowed;
}
.st-fold-chevron {
  width: 13px;
  height: 13px;
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  stroke-linecap: round;
  stroke-linejoin: round;
  transition: transform .18s ease;
  flex: 0 0 auto;
}
.st-fold-chevron.sm {
  width: 11.5px;
  height: 11.5px;
}
.st-fold-chevron.is-open {
  transform: rotate(180deg);
}
.st-fold-body {
  margin-top: 6px;
  padding: 0 2px;
}

/* Mistgate 快捷栏与已拉取节点样式 */
.mg-pulled-nodes {
  margin-top: 2px;
  padding-top: 10px;
  border-top: 1px dashed var(--line);
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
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
.mg-quick-bar {
  padding: 12px 0 10px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.mg-config-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 0 4px;
  border-top: 1px dashed var(--line-soft);
}
.mg-config-hint {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  line-height: 1.45;
}

/* 紧凑视图适配 */
html.compact .st-strip-cell { padding: 6px 11px; }
html.compact .st-workspace { gap: 16px; }
html.compact .st-rail { padding-right: 14px; }
html.compact .st-rail-sep { margin: 9px 0; }
html.compact .st-rail-ops-btn { padding: 6px 10px; font-size: var(--fs-sm); }
html.compact .st-console-grid { gap: 12px; }
html.compact .st-tabs { margin-bottom: 10px; }
html.compact .st-tabs-track { padding: 3px; }
html.compact .st-tab-btn { padding: 5px 11px; font-size: var(--fs-sm); }
html.compact .st-grid,
html.compact .st-col,
html.compact .st-single-stack,
html.compact .st-host-stack { gap: 12px; }
html.compact .st-card { padding: 2px 16px 4px; }
html.compact .st-dns-links-card { padding: 11px 16px; }
html.compact .st-card-head { padding: 12px 0 9px; }
html.compact .st-row { padding: 11px 0; }
html.compact .st-fold-section { padding: 9px 0 7px; }
html.compact .st-fold-bar { padding: 8px 10px; }
html.compact .sys-card-body { padding: 11px 0 9px; gap: 9px; }

@media (max-width: 768px) {
  .st-tabs { margin-bottom: 14px; }
  .st-tabs-track { width: max-content; }
  .st-tab-btn { min-height: 36px; padding: 6px 12px; font-size: var(--fs-sm); }
  .st-card-head-right { width: 100%; justify-content: space-between; }
  .st-fold-bar { align-items: flex-start; }
  .mg-quick-bar .st-inline { width: 100%; }
  .mg-quick-bar .st-inline .st-btn { flex: 1 1 auto; min-height: 40px; }
  .mg-config-actions .st-btn { width: 100%; min-height: 40px; }
  .st-act-btns { width: 100%; display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
  .st-act-btns .st-btn { width: 100%; min-height: 40px; }
  .log-filter-wrap { width: 100%; justify-content: space-between; }
  .log-level-select { min-height: 38px; font-size: 16px; }
  .sys-meta-grid,
  .sys-tune-metrics { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .sys-extras-grid,
  .adv-perf-grid { grid-template-columns: 1fr; }
  .sys-kernel-detect { flex-direction: column; align-items: flex-start; }
  .sys-kernel-field { grid-template-columns: 1fr; gap: 6px; }
  .sys-tune-ctrl { align-items: stretch; width: 100%; }
  .sys-tune-input-stack { align-items: flex-start; width: 100%; }
  .sys-tune-chips { justify-content: flex-start; }
  .sys-probe-note { text-align: left; }
  .sys-bdp-formula { margin-left: 0; }
}

@media (max-width: 960px) {
  .st-strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .st-strip-cell:nth-child(2n) {
    border-right: 0;
  }
  .st-strip-cell:nth-child(-n + 2) {
    border-bottom: 1px solid var(--line-soft);
  }
  .st-mobile-nav {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin-bottom: 12px;
  }
  .st-mobile-nav .st-tabs {
    margin-bottom: 0;
  }
  .st-mobile-topo-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    align-self: flex-start;
    padding: 5px 11px;
    border-radius: 8px;
    border: 1px solid var(--line);
    background: transparent;
    color: var(--ink-2);
    font-size: var(--fs-sm);
    line-height: 1.35;
    cursor: pointer;
    transition: background 0.14s ease, border-color 0.14s ease, color 0.14s ease;
  }
  .st-mobile-topo-btn svg {
    width: 13px;
    height: 13px;
    fill: none;
    stroke: currentColor;
    stroke-width: 1.8;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
  .st-mobile-topo-btn:hover {
    background: var(--subtle-fill);
    border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
    color: var(--ink);
  }
  .st-workspace {
    grid-template-columns: 1fr;
    gap: 14px;
  }
  .st-rail {
    display: none;
    position: static;
    padding: 12px 14px;
    border-right: 0;
    border: 1px solid var(--line-soft);
    border-radius: 12px;
    background: var(--card-bg);
    max-width: 320px;
    width: 100%;
    margin: 0 auto;
  }
  .st-rail.is-mobile-open {
    display: flex;
  }
  .st-rail-sep,
  .st-rail-ops {
    display: none;
  }
  .st-console-grid {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 680px) {
  .st-dns-links-acts {
    width: 100%;
  }

  .st-dns-links-acts .st-btn {
    flex: 1 1 auto;
    min-height: 38px;
  }
}

@media (max-width: 520px) {
  .st-strip {
    grid-template-columns: 1fr;
  }
  .st-strip-cell {
    border-right: 0;
    border-bottom: 1px solid var(--line-soft);
  }
  .st-strip-cell:last-child {
    border-bottom: 0;
  }
}

/* ==========================================================================
   统一 SaaS 布局：标准页面留白 + 对齐 Nodes/Rules 顶栏与子页签 + 卡片化拓扑舞台 + 悬浮圆角抽屉
   完全继承全局设计 Token (style.css Dark & Light)
   ========================================================================== */
.st-page.st-topo-page.hp-app {
  --hp-bg: var(--ground);
  --hp-surface: var(--surface);
  --hp-canvas-bg: #111519;
  --hp-card: var(--card-bg);
  --hp-card-hi: color-mix(in srgb, var(--panel-solid) 92%, var(--ink) 8%);
  --hp-glass: color-mix(in srgb, var(--panel-solid) 94%, transparent);
  --hp-border: var(--line-soft);
  --hp-border-hi: var(--line);
  --hp-dot-grid: rgba(255, 255, 255, 0.05);
  --hp-radial-glow: rgba(85, 107, 178, 0.08);
  --hp-node-shadow: 0 3px 12px rgba(0, 0, 0, 0.28);

  --hp-proxy: var(--accent);
  --hp-proxy-ink: color-mix(in srgb, var(--accent) 42%, #ffffff);
  --hp-proxy-soft: var(--accent-wash);
  --hp-direct: var(--ok);
  --hp-direct-ink: color-mix(in srgb, var(--ok) 48%, #ffffff);
  --hp-direct-soft: color-mix(in srgb, var(--ok) 15%, transparent);
  --hp-dns: var(--warn);
  --hp-dns-ink: color-mix(in srgb, var(--warn) 48%, #ffffff);
  --hp-dns-soft: color-mix(in srgb, var(--warn) 16%, transparent);
  --hp-block: var(--bad);
  --hp-block-ink: color-mix(in srgb, var(--bad) 48%, #ffffff);
  --hp-block-soft: color-mix(in srgb, var(--bad) 16%, transparent);
  --hp-ctrl: var(--ink-3);
  --hp-flow-beam: #ffffff;
  --hp-edge-lbl-bg: var(--panel-solid);
  --hp-edge-lbl-stroke: var(--line);
  --hp-edge-lbl-ink: var(--ink-2);
  --hp-bar-track: rgba(255, 255, 255, 0.08);

  flex: 1 1 auto;
  height: 100%;
  min-height: 100%;
  width: 100%;
  max-width: 100%;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 0;
  overflow: hidden;
  position: relative;
  background: var(--hp-canvas-bg);
  color: var(--ink);
  box-sizing: border-box;
}

html[data-theme="light"] .st-page.st-topo-page.hp-app {
  --hp-canvas-bg: #fafbfd;
  --hp-card: var(--card-bg);
  --hp-card-hi: #f8fafc;
  --hp-glass: rgba(255, 255, 255, 0.96);
  --hp-border: var(--line-soft);
  --hp-border-hi: var(--line);
  --hp-dot-grid: rgba(15, 23, 42, 0.065);
  --hp-radial-glow: rgba(37, 99, 235, 0.045);
  --hp-node-shadow: 0 2px 8px rgba(15, 23, 42, 0.05);

  --hp-proxy: var(--accent);
  --hp-proxy-ink: #1d4ed8;
  --hp-proxy-soft: var(--accent-wash);
  --hp-direct: var(--ok);
  --hp-direct-ink: #15803d;
  --hp-direct-soft: color-mix(in srgb, var(--ok) 11%, transparent);
  --hp-dns: var(--warn);
  --hp-dns-ink: #b45309;
  --hp-dns-soft: color-mix(in srgb, var(--warn) 12%, transparent);
  --hp-block: var(--bad);
  --hp-block-ink: #b91c1c;
  --hp-block-soft: color-mix(in srgb, var(--bad) 11%, transparent);
  --hp-ctrl: #64748b;
  --hp-flow-beam: rgba(255, 255, 255, 0.94);
  --hp-edge-lbl-bg: #ffffff;
  --hp-edge-lbl-stroke: var(--line);
  --hp-edge-lbl-ink: var(--ink-2);
  --hp-bar-track: rgba(15, 23, 42, 0.08);
}

.st-page.st-topo-page.hp-app:fullscreen,
.st-page.st-topo-page.hp-app.is-css-fullscreen {
  position: fixed;
  inset: 0;
  width: 100vw;
  height: 100vh;
  height: 100dvh;
  padding: 0;
  overflow: hidden;
  z-index: 200;
  border-radius: 0;
}

.st-page.st-topo-page.hp-app:fullscreen .st-page-head,
.st-page.st-topo-page.hp-app.is-css-fullscreen .st-page-head {
  padding: 12px 18px 0;
  margin-bottom: 10px;
}

.st-page.st-topo-page.hp-app:fullscreen .st-debug-bar,
.st-page.st-topo-page.hp-app.is-css-fullscreen .st-debug-bar {
  margin: 68px 18px 8px;
}

.st-page.st-topo-page.hp-app:fullscreen .st-canvas-wrap,
.st-page.st-topo-page.hp-app.is-css-fullscreen .st-canvas-wrap {
  flex: 1 1 auto;
  height: auto;
  min-height: 0;
  border-radius: 0;
  border: none;
  box-shadow: none;
}

.st-page.st-topo-page.hp-app:fullscreen .st-general-section,
.st-page.st-topo-page.hp-app.is-css-fullscreen .st-general-section {
  display: none;
}

/* ── 统一页面顶栏（悬浮于全屏导流图背景之上） ── */
.st-page-head {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  z-index: 22;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 20px 8px;
  margin: 0;
  flex-wrap: wrap;
  flex-shrink: 0;
  pointer-events: none;
  background: linear-gradient(180deg, color-mix(in srgb, var(--hp-canvas-bg) 82%, transparent) 0%, transparent 100%);
}

.st-page-head-l,
.st-page-actions {
  pointer-events: auto;
}

.st-page-head-l {
  display: flex;
  flex-direction: column;
  gap: 0;
  min-width: 0;
  flex: 1 1 380px;
}

.st-page-head .title-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.st-page-head .page-title {
  font-size: var(--fs-xl);
  font-weight: 700;
  color: var(--ink);
  letter-spacing: -0.01em;
  line-height: 1.25;
  margin: 0;
}

.st-status-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 10px;
  min-height: 24px;
  border-radius: 999px;
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  font-size: var(--fs-xs);
  line-height: 1.3;
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.st-status-chip strong {
  color: var(--ink);
  font-weight: 600;
}

.st-status-chip .chip-ok {
  color: var(--ok);
}

.st-status-chip .chip-warn {
  color: var(--warn);
}

.st-status-chip:hover {
  background: var(--subtle-hover);
  border-color: color-mix(in srgb, var(--accent) 42%, var(--line));
  color: var(--ink);
}

.st-status-chip.active {
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line));
  background: var(--accent-wash);
  color: var(--ink);
}

.st-status-chip .dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ok);
  box-shadow: 0 0 6px color-mix(in srgb, var(--ok) 75%, transparent);
  flex-shrink: 0;
}

.st-status-chip .dot.warn {
  background: var(--warn);
  box-shadow: 0 0 6px color-mix(in srgb, var(--warn) 75%, transparent);
}

html[data-theme="light"] .st-status-chip {
  background: var(--card-bg);
  border-color: var(--line-soft);
  color: var(--ink-2);
  box-shadow: var(--card-shadow);
}

html[data-theme="light"] .st-status-chip:hover {
  background: var(--btn-hover);
  border-color: color-mix(in srgb, var(--accent) 42%, var(--line));
  color: var(--ink);
}

html[data-theme="light"] .st-status-chip.active {
  background: var(--accent-wash);
  border-color: color-mix(in srgb, var(--accent) 48%, var(--line));
  color: #1d4ed8;
}

.st-page-sub {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  margin-top: 4px;
  line-height: 1.45;
}

.hp-trace-pill {
  height: 22px;
  padding: 0 9px;
  border-radius: 999px;
  background: var(--hp-proxy-soft);
  border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
  color: var(--hp-proxy-ink);
  font-size: var(--fs-xs);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}

.hp-trace-x {
  background: none;
  border: none;
  color: inherit;
  cursor: pointer;
  font-size: var(--fs-md);
  line-height: 1;
  padding: 0 2px;
  min-width: 16px;
  height: 16px;
  border-radius: 999px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.hp-trace-x:hover {
  background: color-mix(in srgb, var(--accent) 20%, transparent);
  border-color: transparent;
  color: inherit;
}

.st-page-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.st-head-btn {
  min-height: 28px;
  height: 28px;
  padding: 0 11px;
  border-radius: 7px;
  font-size: var(--fs-sm);
  line-height: 1;
  background: var(--btn-bg);
  border: 1px solid var(--line);
  color: var(--ink-2);
}

html[data-theme="light"] .st-head-btn {
  border-color: var(--line-soft);
  box-shadow: var(--card-shadow);
}

.st-head-btn:hover:not(:disabled) {
  background: var(--btn-hover);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
  color: var(--ink);
}

.st-head-btn.active {
  color: var(--hp-proxy-ink);
  border-color: color-mix(in srgb, var(--accent) 52%, transparent);
  background: var(--accent-wash);
  font-weight: 600;
  box-shadow: none;
}

.st-upgrade-btn {
  gap: 5px;
}

.st-upgrade-btn .st-upgrade-sep {
  color: var(--ink-3);
}

.st-upgrade-btn .chip-ok {
  color: var(--ok);
  font-weight: 600;
}

.st-upgrade-btn .chip-warn {
  color: var(--warn);
  font-weight: 600;
}

.st-upgrade-btn.has-updates:not(.active) {
  border-color: color-mix(in srgb, var(--warn) 42%, var(--line-soft));
  background: color-mix(in srgb, var(--warn) 8%, var(--btn-bg));
}

.st-host-hud {
  position: absolute;
  top: 54px;
  left: 20px;
  z-index: 20;
  display: inline-flex;
  align-items: center;
  gap: 7px;
  height: 32px;
  padding: 0 12px;
  border-radius: 10px;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  box-shadow: var(--card-shadow);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
  font-size: var(--fs-sm);
  line-height: 1;
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.st-host-hud strong {
  color: var(--ink);
  font-weight: 600;
}

.st-host-hud .dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ok);
  box-shadow: 0 0 6px color-mix(in srgb, var(--ok) 75%, transparent);
  flex-shrink: 0;
}

.st-host-hud .dot.warn {
  background: var(--warn);
  box-shadow: 0 0 6px color-mix(in srgb, var(--warn) 75%, transparent);
}

.st-host-hud:hover {
  background: var(--btn-hover);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
  color: var(--ink);
}

.st-host-hud.active {
  background: var(--accent-wash);
  border-color: color-mix(in srgb, var(--accent) 52%, transparent);
  color: var(--hp-proxy-ink);
}

.hp-live-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ok);
  box-shadow: 0 0 6px color-mix(in srgb, var(--ok) 75%, transparent);
  flex-shrink: 0;
}

.hp-mini-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warn);
  box-shadow: 0 0 5px color-mix(in srgb, var(--warn) 70%, transparent);
  flex-shrink: 0;
}

/* ── 隐藏调试工具栏 & 画布顶部控制 ── */
.st-head-btn.debug-badge {
  color: var(--hp-dns-ink);
  border-color: color-mix(in srgb, var(--warn) 46%, transparent);
  background: var(--hp-dns-soft);
  font-weight: 600;
}

.st-head-btn.debug-badge:hover {
  border-color: var(--warn);
  color: var(--hp-dns-ink);
}

.st-debug-bar {
  position: relative;
  z-index: 21;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 6px 12px;
  margin: 52px 20px 6px;
  border-radius: 10px;
  border: 1px dashed color-mix(in srgb, var(--warn) 45%, var(--line));
  background: color-mix(in srgb, var(--warn) 6%, var(--card-bg));
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
  flex-shrink: 0;
  flex-wrap: wrap;
}

.st-page.has-debug-bar .st-host-hud {
  top: 12px;
}

.st-debug-tag {
  font-size: var(--fs-2xs);
  font-weight: 700;
  letter-spacing: 0.08em;
  padding: 2px 7px;
  border-radius: 5px;
  color: var(--hp-dns-ink);
  background: var(--hp-dns-soft);
  border: 1px solid color-mix(in srgb, var(--warn) 38%, transparent);
  flex-shrink: 0;
}

.st-debug-list {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1 1 auto;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.st-debug-list::-webkit-scrollbar {
  display: none;
}

.st-debug-list button {
  background: transparent;
  border: 1px solid transparent;
  font-size: var(--fs-sm);
  line-height: 1.35;
  color: var(--ink-2);
  padding: 5px 11px;
  border-radius: 7px;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
  transition: background 0.14s, color 0.14s, border-color 0.14s;
}

.st-debug-list button:hover:not(.on) {
  background: var(--subtle-fill);
  color: var(--ink);
}

.st-debug-list button.on {
  background: var(--card-bg);
  border-color: var(--line);
  color: var(--ink);
  font-weight: 600;
  box-shadow: var(--card-shadow);
}

.st-debug-list button .step {
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  font-weight: 600;
}

.st-debug-list button.on .step {
  color: var(--accent);
}

.st-debug-exit {
  flex: 0 0 auto;
  height: 28px;
  padding: 0 11px;
  border-radius: 7px;
  font-size: var(--fs-xs);
  font-weight: 500;
  border: 1px solid color-mix(in srgb, var(--warn) 42%, var(--line));
  background: var(--btn-bg);
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
}

.st-debug-exit:hover {
  border-color: var(--warn);
  color: var(--ink);
  background: var(--btn-hover);
}

.st-host-hud.is-readonly {
  cursor: default;
}

.st-host-hud.is-readonly:hover {
  background: var(--card-bg);
  border-color: var(--line-soft);
  color: var(--ink-2);
}

.st-canvas-actions {
  position: absolute;
  top: 72px;
  right: 20px;
  z-index: 20;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.st-hud-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 30px;
  padding: 0 11px;
  border-radius: 9px;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  box-shadow: var(--card-shadow);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
  font-size: var(--fs-xs);
  font-weight: 500;
  line-height: 1;
  color: var(--ink-2);
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.st-hud-btn:hover {
  background: var(--btn-hover);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
  color: var(--ink);
}

.st-hud-btn.active {
  background: var(--accent-wash);
  border-color: color-mix(in srgb, var(--accent) 52%, transparent);
  color: var(--hp-proxy-ink);
  font-weight: 600;
}

/* ── 全屏背景化拓扑主舞台 ── */
.st-canvas-wrap {
  flex: 1 1 auto;
  height: 100%;
  min-height: 0;
  position: relative;
  overflow: hidden;
  border-radius: 0;
  border: none;
  background: var(--hp-canvas-bg);
  box-shadow: none;
}

/* 浮动提示条（fixed 确保滚动到常规设置区域时依然可见） */
.hp-toast {
  position: fixed;
  top: 18px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 300;
  padding: 8px 14px;
  border-radius: 8px;
  font-size: var(--fs-sm);
  background: var(--panel-solid);
  border: 1px solid color-mix(in srgb, var(--ok) 48%, transparent);
  color: var(--hp-direct-ink);
  box-shadow: var(--shadow-elevated);
  pointer-events: none;
  max-width: min(540px, calc(100vw - 32px));
  text-align: center;
}

.hp-toast.bad {
  border-color: color-mix(in srgb, var(--bad) 52%, transparent);
  color: var(--hp-block-ink);
}

.hp-toast.warn {
  border-color: color-mix(in srgb, var(--warn) 52%, transparent);
  color: var(--hp-dns-ink);
}

/* ── 右侧悬浮滑出抽屉（460px，原生系统设置风格） ── */
.st-drawer.hp-drawer {
  position: absolute;
  top: 66px;
  right: 16px;
  bottom: 16px;
  width: 460px;
  max-width: calc(100vw - 32px);
  z-index: 26;
  display: flex;
  flex-direction: column;
  background: var(--panel-solid);
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  box-shadow: var(--shadow-elevated);
  overflow: hidden;
}

.st-drawer-head {
  position: sticky;
  top: 0;
  z-index: 2;
  isolation: isolate;
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line-soft);
  background: var(--panel-solid);
  backdrop-filter: none;
}

.st-drawer-head h2 {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--ink);
  line-height: 1.3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st-drawer-close {
  flex: 0 0 auto;
  width: 26px;
  height: 26px;
  padding: 0;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--ink-3);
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
  background: var(--subtle-fill);
  color: var(--ink);
}

.st-drawer-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 12px 16px 64px;
  font-size: var(--fs-base);
  line-height: 1.45;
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

/* ── UniFi 风格系统配置模式（左栏导航 + 右栏宽敞表单） ── */
.st-mode-capsule {
  display: inline-flex;
  align-items: center;
  padding: 3px;
  border-radius: 10px;
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  gap: 2px;
  pointer-events: auto;
}

.st-mode-item {
  height: 26px;
  padding: 0 12px;
  border: none;
  border-radius: 7px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-sm);
  font-weight: 500;
  cursor: pointer;
  transition: background 0.14s, color 0.14s;
}

.st-mode-item.active {
  background: var(--accent);
  color: #fff;
  font-weight: 600;
}

.is-settings-mode .st-page-head {
  position: relative;
  background: var(--surface);
  border-bottom: 1px solid var(--line-soft);
  pointer-events: auto;
}

.unifi-settings-stage {
  display: flex;
  flex-direction: row;
  flex: 1 1 auto;
  min-height: 0;
  background: var(--ground);
}

.unifi-settings-nav {
  width: 216px;
  flex: 0 0 216px;
  padding: 16px 12px;
  border-right: 1px solid var(--line-soft);
  background: var(--surface);
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 18px;
}

.unifi-nav-group {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.unifi-nav-title {
  padding: 0 10px 4px;
  font-size: var(--fs-2xs);
  font-weight: 600;
  letter-spacing: 0.04em;
  color: var(--ink-3);
  text-transform: uppercase;
}

.unifi-settings-nav button {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-sm);
  font-weight: 500;
  text-align: left;
  cursor: pointer;
  transition: background 0.14s, color 0.14s;
}

.unifi-settings-nav button:hover {
  background: var(--subtle-fill);
  color: var(--ink);
}

.unifi-settings-nav button.on {
  background: var(--accent-wash);
  color: var(--accent);
  font-weight: 600;
}

.st-drawer.hp-drawer.is-unifi-inline {
  position: static;
  top: auto;
  right: auto;
  bottom: auto;
  width: 100%;
  max-width: 840px;
  flex: 1 1 auto;
  margin: 0 auto;
  border: none;
  border-radius: 0;
  background: transparent;
  box-shadow: none;
}

.st-drawer.hp-drawer.is-unifi-inline .st-drawer-head {
  background: transparent;
  padding: 18px 24px 10px;
  border-bottom: 1px solid var(--line-soft);
}

.st-drawer.hp-drawer.is-unifi-inline .st-drawer-body {
  padding: 16px 24px 64px;
  background: transparent;
}

@media (max-width: 860px) {
  .unifi-settings-stage {
    flex-direction: column;
  }
  .unifi-settings-nav {
    width: 100%;
    flex: 0 0 auto;
    flex-direction: row;
    overflow-x: auto;
    border-right: none;
    border-bottom: 1px solid var(--line-soft);
    padding: 8px 12px;
    gap: 12px;
  }
  .unifi-nav-group {
    flex-direction: row;
    align-items: center;
  }
  .unifi-nav-title {
    display: none;
  }
  .unifi-settings-nav button {
    width: auto;
    white-space: nowrap;
  }
}

/* 抽屉内部自适应单列流 */
.st-drawer-body .st-grid,
.st-drawer-body .st-console-grid {
  grid-template-columns: 1fr;
  gap: 12px;
}

.st-drawer-body .st-col,
.st-drawer-body .st-single-stack,
.st-drawer-body .st-host-stack {
  gap: 12px;
}

.st-drawer-body .st-card,
.st-drawer-body .upgrade-card {
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  box-shadow: none;
}

.st-drawer-body .st-card.mistgate-card {
  border-color: var(--line-soft);
}

.st-drawer-body .st-card-head {
  padding: 0 0 8px;
  gap: 8px;
  flex-wrap: wrap;
}

.st-drawer-body .st-card-head h2,
.st-drawer-body .st-card-head h3,
.st-drawer-body .upgrade-card h2,
.st-drawer-body .upgrade-card h3 {
  font-size: 13px;
  font-weight: 600;
  line-height: 1.35;
  color: var(--ink);
}

.st-drawer-body .st-card-head p,
.st-drawer-body .st-meta .d,
.st-drawer-body .st-note,
.st-drawer-body .st-empty-note,
.st-drawer-body .mg-announce {
  font-size: var(--fs-sm);
  line-height: 1.45;
  color: var(--ink-3);
}

.st-drawer-body .st-meta .t,
.st-drawer-body .mg-profile-title {
  font-size: var(--fs-base);
  font-weight: 500;
  color: var(--ink);
}

.st-drawer-body .st-row {
  flex-direction: column;
  align-items: stretch;
  gap: 6px;
  padding: 9px 0;
}

.st-drawer-body .st-row:has(.sw),
.st-drawer-body .st-row.tight {
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.st-drawer-body .st-act {
  padding: 9px 0;
  gap: 10px;
}

.st-drawer-body .st-act .ico {
  display: none;
}

.st-drawer-body .st-kv > div {
  padding: 7px 0;
  font-size: var(--fs-sm);
  gap: 12px;
}

.st-drawer-body .mg-summary {
  margin: 10px 0 4px;
  padding: 10px 12px;
  border-radius: 8px;
  gap: 8px;
}

.st-drawer-body .st-ctrl,
.st-drawer-body .st-ctrl.wide-ctrl,
.st-drawer-body .hwid-input {
  width: 100%;
  justify-content: flex-start;
}

.st-drawer-body .st-row:has(.sw) .st-ctrl {
  width: auto;
  flex: 0 0 auto;
  justify-content: flex-end;
}

.st-drawer-body .sys-stat-grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

/* 抽屉内遗留组件按钮/输入框基线（排除原生控件与 UpgradeCenterDrawer） */
.st-drawer-body :is(button, .st-btn):not(.st-drawer-subtab):not(.seg-btn):not(.mg-probe-close):not(.st-drawer-close):not(.st-native-btn):not(.st-native-disclosure):not(.st-native-head-action):not(.st-native-preset),
.st-drawer-body :deep(button:not(.de-subtab):not(.de-chip):not(.ct-btn):not(.ct-close-conn):not(.ct-inline-link):not(.ct-client-row):not(.uc-btn)) {
  padding: 5px 10px;
  font-size: var(--fs-sm);
  line-height: 1.35;
  border-radius: 6px;
  min-height: 28px;
}

.st-drawer-body .st-btn.primary,
.st-drawer-body button.primary,
.st-drawer-body :deep(button.primary) {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 500;
}

.st-drawer-body .seg {
  padding: 2px;
  border-radius: 7px;
}

.st-drawer-body .seg button {
  padding: 4px 9px;
  font-size: var(--fs-sm);
  line-height: 1.25;
  min-height: 24px;
  border-radius: 5px;
}

.st-drawer-body :is(input:not([type="checkbox"]):not([type="radio"]):not(.st-native-num), select:not(.st-native-select), textarea),
.st-drawer-body :deep(:is(input:not([type="checkbox"]):not([type="radio"]):not(.st-native-num), select:not(.st-native-select), textarea)) {
  padding: 6px 9px;
  font-size: var(--fs-sm);
  border-radius: 6px;
}

.st-drawer-body .st-chip,
.st-drawer-body .badge,
.st-drawer-body :deep(.badge) {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 22px;
  padding: 2px 8px;
  font-size: var(--fs-xs);
  line-height: 1.2;
}

/* 抽屉内二级页签：原生分段控件 */
.st-drawer-subtabs {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px;
  padding: 2px;
  border-radius: 7px;
  border: 1px solid var(--line-soft);
  background: var(--sunk);
  width: 100%;
}

.st-drawer-subtabs.st-drawer-subtabs-3 {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

.st-drawer-subtab {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 26px;
  min-height: 26px;
  padding: 0 10px;
  border-radius: 5px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--ink-2);
  font-size: 12px;
  line-height: 1;
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.14s ease, color 0.14s ease, border-color 0.14s ease, box-shadow 0.14s ease;
}

.st-drawer-subtab:hover:not(.active) {
  color: var(--ink);
}

.st-drawer-subtab.active {
  background: var(--card-bg);
  color: var(--ink);
  font-weight: 600;
  border-color: var(--line-soft);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.08);
}

/* ── 原生系统设置风格组件（macOS System Settings / Desktop Inspector） ── */
.st-native-stack {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.st-native-section {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.st-native-group-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 4px;
  min-height: 18px;
}

.st-native-group-title {
  font-size: 11px;
  font-weight: 500;
  color: var(--ink-3);
  line-height: 1.3;
}

.st-native-head-note {
  font-size: 11px;
  color: var(--ink-3);
}

.st-native-head-note.warn {
  color: var(--warn);
}

.st-native-head-action {
  background: transparent;
  border: 0;
  padding: 0 2px;
  height: 18px;
  min-height: 18px;
  font-size: 11px;
  font-weight: 500;
  color: var(--accent);
  cursor: pointer;
  border-radius: 4px;
}

.st-native-head-action:hover:not(:disabled) {
  background: transparent;
  text-decoration: underline;
  color: var(--accent);
}

.st-native-group {
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  overflow: hidden;
}

.st-native-group > * + * {
  border-top: 1px solid var(--line-soft);
}

.st-native-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 38px;
  padding: 8px 12px;
}

.st-native-row-left {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}

.st-native-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 500;
  color: var(--ink);
  line-height: 1.35;
}

.st-native-meta {
  font-size: 11.5px;
  color: var(--ink-3);
  line-height: 1.35;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.st-native-meta.ok-text {
  color: var(--ok);
}

.st-native-meta.warn-text {
  color: var(--warn);
}

.st-native-row-right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.st-native-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 26px;
  min-height: 26px;
  padding: 0 10px;
  font-size: 12px;
  line-height: 1;
  border-radius: 6px;
  background: var(--btn-bg);
  border: 1px solid var(--line);
  color: var(--ink-2);
  white-space: nowrap;
  cursor: pointer;
}

.st-native-btn:hover:not(:disabled) {
  background: var(--btn-hover);
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

.st-native-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 500;
}

.st-native-btn.primary:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 86%, #fff);
  border-color: var(--accent);
  color: #fff;
}

html[data-theme="light"] .st-native-btn.primary:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 88%, #0f172a);
  border-color: color-mix(in srgb, var(--accent) 88%, #0f172a);
  color: #fff;
}

.st-native-btn.ghost {
  background: transparent;
  border-color: transparent;
  color: var(--ink-2);
  padding: 0 7px;
}

.st-native-btn.ghost:hover:not(:disabled) {
  background: var(--subtle-fill);
  border-color: transparent;
  color: var(--ink);
}

.st-native-btn.danger {
  color: var(--bad);
  border-color: color-mix(in srgb, var(--bad) 36%, var(--line));
  background: color-mix(in srgb, var(--bad) 7%, var(--btn-bg));
}

.st-native-btn.danger:hover:not(:disabled) {
  border-color: var(--bad);
  background: color-mix(in srgb, var(--bad) 14%, var(--btn-bg));
  color: var(--bad);
}

.st-native-disclosure {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 26px;
  min-height: 26px;
  padding: 0 8px;
  font-size: 12px;
  line-height: 1;
  border-radius: 6px;
  background: transparent;
  border: 1px solid transparent;
  color: var(--ink-2);
  white-space: nowrap;
  cursor: pointer;
}

.st-native-disclosure:hover:not(:disabled) {
  background: var(--subtle-fill);
  border-color: transparent;
  color: var(--ink);
}

.st-native-caret {
  display: inline-block;
  font-size: 11px;
  line-height: 1;
  transition: transform 0.14s ease;
}

.st-native-caret.open {
  transform: rotate(90deg);
}

.st-native-select {
  appearance: none;
  -webkit-appearance: none;
  width: auto;
  min-width: 110px;
  max-width: 180px;
  height: 30px;
  padding: 0 26px 0 10px;
  font-size: 12px;
  line-height: 1.2;
  color: var(--ink);
  background-color: var(--input-bg);
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 24 24' fill='none' stroke='%2376808e' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M6 9l6 6 6-6'/%3E%3C/svg%3E");
  background-repeat: no-repeat;
  background-position: right 7px center;
  border: 1px solid var(--line);
  border-radius: 6px;
  cursor: pointer;
}

.st-native-select:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

.st-native-select:focus {
  border-color: var(--accent);
}

.st-native-select option {
  background: var(--panel-solid);
  color: var(--ink);
}

.st-native-sublist {
  background: var(--sunk);
  padding: 4px 0;
}

.st-native-check-row {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 5px 12px;
  font-size: 11.5px;
}

.st-native-check-row + .st-native-check-row {
  border-top: 1px solid color-mix(in srgb, var(--line-soft) 65%, transparent);
}

.st-native-check-name {
  color: var(--ink-2);
  white-space: nowrap;
}

.st-native-check-detail {
  color: var(--ink-3);
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: right;
}

.st-native-check-status {
  font-size: 10.5px;
  font-weight: 600;
  white-space: nowrap;
}

.st-native-check-status.ok { color: var(--ok); }
.st-native-check-status.warn { color: var(--warn); }
.st-native-check-status.fail { color: var(--bad); }

.st-native-subpanel {
  background: var(--sunk);
  padding: 8px 12px 10px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.st-native-form-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 28px;
}

.st-native-form-row.wrap {
  flex-wrap: wrap;
}

.st-native-form-label {
  font-size: 12px;
  color: var(--ink-2);
  white-space: nowrap;
}

.st-native-form-ctrl {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.st-native-num {
  width: 76px;
  height: 26px;
  padding: 0 7px;
  font-size: 12px;
  font-family: var(--mono);
  text-align: right;
  color: var(--ink);
  background: var(--input-bg);
  border: 1px solid var(--line);
  border-radius: 6px;
}

.st-native-unit {
  font-size: 11.5px;
  color: var(--ink-3);
}

.st-native-presets {
  width: 100%;
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 4px;
}

.st-native-preset {
  height: 22px;
  min-height: 22px;
  padding: 0 7px;
  font-size: 11px;
  line-height: 1;
  border-radius: 5px;
  background: var(--btn-bg);
  border: 1px solid var(--line-soft);
  color: var(--ink-3);
  cursor: pointer;
}

.st-native-preset:hover:not(:disabled) {
  color: var(--ink);
  border-color: var(--line);
}

.st-native-preset.on {
  color: var(--accent);
  border-color: color-mix(in srgb, var(--accent) 55%, var(--line));
  background: var(--accent-wash);
  font-weight: 500;
}

.st-native-probe-note {
  width: 100%;
  font-size: 11px;
  color: var(--ink-3);
  text-align: right;
}

.st-native-subpanel-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 8px;
  margin-top: 2px;
  border-top: 1px solid var(--line-soft);
}

.st-native-feedback {
  padding: 7px 12px;
  font-size: 11.5px;
  line-height: 1.4;
  background: var(--sunk);
}

.st-native-kprog,
.st-native-kplan {
  background: var(--sunk);
  padding: 9px 12px;
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.st-native-kprog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
}

.st-native-kprog-title {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  overflow: hidden;
}

.st-native-terminal,
.st-native-pre {
  margin: 0;
  padding: 8px 10px;
  border-radius: 6px;
  border: 1px solid var(--line-soft);
  background: var(--ground);
  color: var(--ink-2);
  font-size: 11px;
  line-height: 1.45;
  max-height: 150px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
}

.st-ops-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  font-size: var(--fs-2xs);
  font-weight: 700;
  line-height: 1;
}

.st-ops-badge.warn {
  color: var(--hp-dns-ink);
  background: var(--hp-dns-soft);
  border: 1px solid color-mix(in srgb, var(--warn) 42%, transparent);
}

/* 控制面离线占位卡片 */
.st-sys-unavail-body {
  padding-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  font-size: var(--fs-sm);
  color: var(--ink-2);
  line-height: 1.5;
}

/* 抽屉右侧滑入过渡 */
.hp-drawer-slide-enter-active,
.hp-drawer-slide-leave-active {
  transition: transform 0.22s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.18s ease;
}

.hp-drawer-slide-enter-from,
.hp-drawer-slide-leave-to {
  transform: translateX(calc(100% + 16px));
  opacity: 0.4;
}

/* 未保存浮动栏需浮于画布与抽屉之上 */
.st-page.st-topo-page .st-savebar {
  position: fixed;
  bottom: 16px;
  left: 50%;
  transform: translateX(-50%);
  margin-top: 0;
  z-index: 150;
  max-width: calc(100vw - 32px);
}

/* ── 常规设置：极简紧凑单卡 ── */
.st-general-section {
  margin-top: var(--sp-4);
  width: 100%;
  max-width: 100%;
  box-sizing: border-box;
}

.st-gen-card.st-gen-slim {
  display: flex;
  flex-direction: column;
  padding: 4px 16px;
  width: 100%;
  max-width: 100%;
  min-width: 0;
  box-sizing: border-box;
}

.st-slim-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 0;
  border-bottom: 1px solid var(--line-soft);
  flex-wrap: wrap;
  min-width: 0;
}

.st-slim-row:last-child {
  border-bottom: 0;
}

.st-slim-label {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex: 1 1 220px;
  flex-wrap: wrap;
}

.st-slim-label .t {
  font-size: var(--fs-base);
  font-weight: 500;
  color: var(--ink);
  white-space: nowrap;
}

.st-slim-label .d {
  font-size: var(--fs-xs);
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.st-slim-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  min-width: 0;
  max-width: 100%;
}

.st-slim-compact {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  cursor: pointer;
  user-select: none;
  padding-left: 4px;
}

.st-gen-card .st-btn {
  height: 28px;
  min-height: 28px;
  padding: 0 10px;
  font-size: var(--fs-sm);
  border-radius: 7px;
}

.st-gen-card .st-input {
  height: 28px;
  padding: 0 9px;
  font-size: var(--fs-sm);
  border-radius: 7px;
}

.st-gen-card .seg {
  padding: 2px;
  border-radius: 7px;
}

.st-gen-card .seg button {
  height: 24px;
  padding: 0 9px;
  font-size: var(--fs-sm);
  border-radius: 5px;
}

.st-gen-card .sw .track {
  width: 34px;
  height: 19px;
}

.st-gen-card .sw .track::before {
  width: 13px;
  height: 13px;
}

.st-gen-card .sw input:checked + .track::before {
  transform: translateX(15px);
}

.st-title-ctrl {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 210px;
  max-width: 100%;
}

html.compact .st-gen-card.st-gen-slim {
  padding: 2px 12px;
}

html.compact .st-slim-row {
  padding: 7px 0;
}

@media (max-width: 768px) {
  .st-page.st-topo-page.hp-app {
    height: auto;
    min-height: 100%;
    padding: 14px 14px 76px;
  }
  .st-page-head {
    margin-bottom: 10px;
    gap: 10px;
  }
  .st-canvas-wrap {
    height: clamp(340px, 46vh, 430px);
    min-height: 320px;
  }
  .st-gen-card,
  .st-gen-card.st-session-card {
    padding: 12px 14px;
  }
  .st-gen-metrics {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 6px;
  }
  .st-title-ctrl {
    width: 100%;
  }
  .st-drawer.hp-drawer {
    top: 8px;
    right: 8px;
    bottom: 8px;
    left: 8px;
    width: auto;
    max-width: 100vw;
    border-radius: 12px;
  }
}

/* Drawer content uses one surface per section. */
.st-drawer-body .sys-extras-box,
.st-drawer-body .sys-extra-card,
.st-drawer-body .mg-summary {
  background: transparent;
  border: 0;
  border-radius: 0;
  box-shadow: none;
  padding: 0;
}
.st-drawer-body .sys-extras-grid { grid-template-columns: minmax(0, 1fr); gap: 0; }
.st-drawer-body .sys-extra-card { padding: 12px 0; border-bottom: 1px solid var(--line-soft); }
.st-drawer-body .sys-extra-card:last-child { border-bottom: 0; }
.st-drawer-body .sys-extra-top { align-items: center; gap: 8px; }
.st-drawer-body .sys-extra-meta { flex: 1; min-width: 0; }
.st-drawer-body .sys-extra-status { flex-shrink: 0; }
.st-drawer-body .sys-extra-unit { overflow-wrap: anywhere; }
.st-drawer-body .sys-extra-detail { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 8px; }
.sys-extra-param { padding: 2px 6px; border-radius: 5px; background: var(--sunk); color: var(--ink-2); font-size: var(--fs-xs); }
.st-drawer-body .mg-summary { margin: 12px 0; gap: 12px; }
.st-drawer-body .mg-sync-time { flex: 1 0 100%; }
.st-drawer-body .st-prov-item { padding: 8px 0; background: transparent; border: 0; border-bottom: 1px solid var(--line-soft); border-radius: 0; flex-wrap: nowrap; }
.st-drawer-body .st-prov-info { flex: 1; overflow-wrap: anywhere; }
.st-drawer-body .st-prov-item > .st-inline { flex-shrink: 0; }
.st-drawer-body .mistgate-card .st-btn.danger { color: var(--ink-2); background: var(--btn-bg); border-color: var(--line); }
.st-drawer-body .mistgate-card .st-btn.danger:hover,
.st-drawer-body .mistgate-card .st-btn.danger:focus-visible { color: var(--bad); border-color: var(--bad); }
.st-drawer-body .mistgate-card .st-prov-list { margin: 0; padding: 0; border: 0; }
.st-drawer-body .mistgate-card .st-fold-bar { background: transparent; border: 0; padding: 0; border-radius: 0; }
</style>
