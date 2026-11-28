<script setup>
import { computed, onMounted, ref } from 'vue'
import {
  getSysNetbird,
  connectSysNetbird,
  disconnectSysNetbird,
  updateSysNetbirdConfig,
} from '../api/sys'

const DRAFT_KEY = 'honk.netbird.draft.v1'

const emit = defineEmits(['changed'])

const loading = ref(false)
const busy = ref('')
const backendReady = ref(false)
const statusData = ref(null)
const feedback = ref(null) // { kind: 'ok' | 'warn' | 'err', text: string }
const showKey = ref(false)
const showRulePreview = ref(false)

const form = ref({
  management_url: '',
  setup_key: '',
  hostname: '',
  proxy_wt0: true,
  disable_dns: true,
  auto_routing_bypass: true,
})

function loadLocalDraft() {
  try {
    const raw = localStorage.getItem(DRAFT_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object') return
    form.value = {
      management_url: String(parsed.management_url || ''),
      setup_key: String(parsed.setup_key || ''),
      hostname: String(parsed.hostname || ''),
      proxy_wt0: parsed.proxy_wt0 !== false,
      disable_dns: parsed.disable_dns !== false,
      auto_routing_bypass: parsed.auto_routing_bypass !== false,
    }
  } catch {
    // ignore storage parse error
  }
}

function saveLocalDraft() {
  try {
    localStorage.setItem(DRAFT_KEY, JSON.stringify({
      management_url: form.value.management_url.trim(),
      setup_key: form.value.setup_key.trim(),
      hostname: form.value.hostname.trim(),
      proxy_wt0: Boolean(form.value.proxy_wt0),
      disable_dns: Boolean(form.value.disable_dns),
      auto_routing_bypass: Boolean(form.value.auto_routing_bypass),
    }))
  } catch {
    // ignore storage error
  }
}

function syncFromBackend(data) {
  if (!data || typeof data !== 'object') return
  const cfg = data.config || {}
  if (cfg.management_url || data.management_url) {
    form.value.management_url = String(cfg.management_url || data.management_url || '')
  }
  if (cfg.hostname || data.hostname) {
    form.value.hostname = String(cfg.hostname || data.hostname || '')
  }
  if (typeof cfg.proxy_wt0 === 'boolean') form.value.proxy_wt0 = cfg.proxy_wt0
  if (typeof cfg.disable_dns === 'boolean') form.value.disable_dns = cfg.disable_dns
  if (typeof cfg.auto_routing_bypass === 'boolean') form.value.auto_routing_bypass = cfg.auto_routing_bypass
}

const managementHost = computed(() => {
  const raw = form.value.management_url.trim()
  if (!raw) return '<你的管理端域名>'
  try {
    const u = new URL(/^https?:\/\//i.test(raw) ? raw : `https://${raw}`)
    return u.hostname || '<你的管理端域名>'
  } catch {
    return raw.replace(/^https?:\/\//i, '').split('/')[0].split(':')[0] || '<你的管理端域名>'
  }
})

const statusBadge = computed(() => {
  if (!backendReady.value) {
    return { cls: 'pending', dot: 'warn', text: '后端待接入 · 面板就绪' }
  }
  const s = statusData.value
  if (!s || !s.installed) {
    return { cls: 'warn', dot: 'warn', text: '未安装 netbird' }
  }
  if (s.connected) {
    return { cls: 'ok', dot: 'ok', text: '已接入组网' }
  }
  if (s.service_active) {
    return { cls: 'warn', dot: 'warn', text: '服务运行中（未登录）' }
  }
  return { cls: '', dot: '', text: '未连接' }
})

const peersList = computed(() => {
  const list = statusData.value?.peers
  return Array.isArray(list) ? list : []
})

const connectedPeersCount = computed(() => {
  if (typeof statusData.value?.peers_connected === 'number') {
    return statusData.value.peers_connected
  }
  return peersList.value.filter((p) => p?.connected).length
})

const totalPeersCount = computed(() => {
  if (typeof statusData.value?.peers_total === 'number') {
    return statusData.value.peers_total
  }
  return peersList.value.length
})

const generatedRulesPreview = computed(() => {
  const lines = []
  if (form.value.auto_routing_bypass) {
    lines.push('# 30-routing.dae (顶部注入 · 放行打洞与防回环)')
    lines.push('pname(netbird) -> direct(must)')
    lines.push('dip(100.64.0.0/10) -> direct(must)')
    lines.push(`domain(full:${managementHost.value}) -> direct(must)`)
  }
  if (form.value.proxy_wt0) {
    if (lines.length) lines.push('')
    lines.push('# config.dae (场景 B · 远程设备借道 VLESS 出海)')
    lines.push('lan_interface: ens192, wt0')
  }
  if (form.value.disable_dns) {
    if (lines.length) lines.push('')
    lines.push('# netbird 启动参数 (不抢占 :53 端口)')
    lines.push(`netbird up --management-url ${form.value.management_url.trim() || 'https://<management>'} --disable-dns`)
  }
  return lines.join('\n') || '# 未启用任何自动联动项'
})

async function refresh() {
  loading.value = true
  try {
    const data = await getSysNetbird()
    backendReady.value = true
    statusData.value = data
    syncFromBackend(data)
  } catch (err) {
    if (err?.status === 404 || err?.status === 501 || err?.code === 'not_found') {
      backendReady.value = false
      statusData.value = null
    } else {
      backendReady.value = false
      feedback.value = { kind: 'warn', text: err?.message || '暂未检测到 /sys/netbird 接口，已切换为预配置模式' }
    }
  } finally {
    loading.value = false
  }
}

async function handleSaveConfig() {
  feedback.value = null
  saveLocalDraft()
  if (!backendReady.value) {
    feedback.value = { kind: 'ok', text: '预配置已暂存到本地浏览器，等后端 /sys/netbird 接入后可直接一键连接。' }
    return
  }
  busy.value = 'save'
  try {
    const res = await updateSysNetbirdConfig({
      management_url: form.value.management_url.trim(),
      hostname: form.value.hostname.trim(),
      proxy_wt0: Boolean(form.value.proxy_wt0),
      disable_dns: Boolean(form.value.disable_dns),
      auto_routing_bypass: Boolean(form.value.auto_routing_bypass),
    })
    statusData.value = res
    syncFromBackend(res)
    feedback.value = { kind: 'ok', text: 'NetBird 联动策略已保存并生效。' }
    emit('changed', 'config', res)
  } catch (err) {
    feedback.value = { kind: 'err', text: err?.message || '保存 NetBird 配置失败' }
  } finally {
    busy.value = ''
  }
}

async function handleConnect() {
  feedback.value = null
  const url = form.value.management_url.trim()
  if (!url) {
    feedback.value = { kind: 'warn', text: '请先填写自建管理端地址（Management URL）' }
    return
  }
  saveLocalDraft()
  if (!backendReady.value) {
    feedback.value = { kind: 'warn', text: '网关后端 /sys/netbird 尚未接入，配置已先保存在本地。' }
    return
  }
  busy.value = 'up'
  try {
    const res = await connectSysNetbird({
      management_url: url,
      setup_key: form.value.setup_key.trim(),
      hostname: form.value.hostname.trim(),
      proxy_wt0: Boolean(form.value.proxy_wt0),
      disable_dns: Boolean(form.value.disable_dns),
      auto_routing_bypass: Boolean(form.value.auto_routing_bypass),
    })
    statusData.value = res
    syncFromBackend(res)
    form.value.setup_key = ''
    feedback.value = { kind: 'ok', text: '已接入 NetBird 组网并完成路由联动。' }
    emit('changed', 'up', res)
  } catch (err) {
    feedback.value = { kind: 'err', text: err?.message || '接入 NetBird 失败' }
  } finally {
    busy.value = ''
  }
}

async function handleDisconnect() {
  feedback.value = null
  if (!backendReady.value) return
  busy.value = 'down'
  try {
    const res = await disconnectSysNetbird()
    statusData.value = res
    feedback.value = { kind: 'ok', text: '已断开 NetBird 组网，并还原 wt0 路由联动。' }
    emit('changed', 'down', res)
  } catch (err) {
    feedback.value = { kind: 'err', text: err?.message || '断开 NetBird 失败' }
  } finally {
    busy.value = ''
  }
}

onMounted(() => {
  loadLocalDraft()
  refresh()
})
</script>

<template>
  <div class="nb-wrap">
    <!-- 顶部状态条 -->
    <div class="nb-topbar">
      <div class="nb-status">
        <span class="nb-dot" :class="statusBadge.dot"></span>
        <span class="nb-status-text">{{ statusBadge.text }}</span>
        <span v-if="statusData?.version" class="nb-tag mono">v{{ statusData.version }}</span>
      </div>
      <button
        type="button"
        class="nb-btn ghost"
        :disabled="loading || Boolean(busy)"
        @click="refresh"
      >
        {{ loading ? '检测中…' : '刷新状态' }}
      </button>
    </div>

    <!-- 后端未接入提示条 -->
    <div v-if="!backendReady" class="nb-banner">
      <div class="nb-banner-title">面板已就绪 · 等待网关后端接入</div>
      <p class="nb-banner-desc">
        当前 <code>honkd</code> 尚未启用 <code>/sys/netbird</code> 模块。你可以先填好自建管理端地址与场景 B 策略暂存到本地，后续网关稳定并合入 <code>internal/netbird</code> 后直接点击连接即可生效。
      </p>
    </div>

    <!-- 运行态摘要（仅后端已接入时显示） -->
    <div v-else class="nb-metrics">
      <div class="nb-metric">
        <span class="nb-metric-k">虚拟网卡 (wt0)</span>
        <span class="nb-metric-v mono">{{ statusData?.wt0_ip || '—' }}</span>
      </div>
      <div class="nb-metric">
        <span class="nb-metric-k">在线节点 (Peers)</span>
        <span class="nb-metric-v mono">{{ connectedPeersCount }} / {{ totalPeersCount }}</span>
      </div>
      <div class="nb-metric">
        <span class="nb-metric-k">Exit Node 借道</span>
        <span class="nb-metric-v">{{ statusData?.wt0_in_lan ? '已纳入 VLESS' : '仅内网组网' }}</span>
      </div>
    </div>

    <!-- 自建管理端配置表单 -->
    <div class="nb-section">
      <div class="nb-section-head">
        <span class="nb-section-title">自建管理端连接</span>
        <span class="nb-section-note mono">Self-Hosted · 场景 B</span>
      </div>
      <section class="nb-card">
        <div class="nb-form">
          <label class="nb-field">
            <span class="nb-lbl">Management URL</span>
            <input
              v-model="form.management_url"
              type="text"
              class="nb-input mono"
              placeholder="https://netbird.yourdomain.com"
              autocomplete="off"
            />
          </label>

          <label class="nb-field">
            <span class="nb-lbl">Setup Key（一次性或可复用密钥）</span>
            <div class="nb-input-row">
              <input
                v-model="form.setup_key"
                :type="showKey ? 'text' : 'password'"
                class="nb-input mono"
                placeholder="XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX"
                autocomplete="new-password"
              />
              <button
                type="button"
                class="nb-btn ghost nb-eye"
                @click="showKey = !showKey"
              >
                {{ showKey ? '隐藏' : '显示' }}
              </button>
            </div>
          </label>

          <label class="nb-field">
            <span class="nb-lbl">节点名称（可选，留空用宿主机名）</span>
            <input
              v-model="form.hostname"
              type="text"
              class="nb-input mono"
              placeholder="honk-gw"
              autocomplete="off"
            />
          </label>
        </div>
      </section>
    </div>

    <!-- 与 honk-core 联动策略 -->
    <div class="nb-section">
      <div class="nb-section-head">
        <span class="nb-section-title">网关联动策略（与 VLESS 主力共存）</span>
      </div>
      <section class="nb-card">
        <div class="nb-switches">
          <label class="nb-switch-row">
            <div class="nb-switch-copy">
              <span class="nb-switch-title">远程设备借道 VLESS 出海（场景 B）</span>
              <span class="nb-switch-sub">将 <code>wt0</code> 加入 <code>config.dae</code> 的 <code>lan_interface</code>，远程客户端设本机为 Exit Node 后自动走 VLESS 分流。</span>
            </div>
            <input v-model="form.proxy_wt0" type="checkbox" class="nb-check" />
          </label>

          <label class="nb-switch-row">
            <div class="nb-switch-copy">
              <span class="nb-switch-title">禁用 NetBird 接管 DNS（<code>--disable-dns</code>）</span>
              <span class="nb-switch-sub">防止抢占本机 <code>:53</code> 端口，继续由 <code>honk-core</code> + <code>mosdns</code> 负责解析。</span>
            </div>
            <input v-model="form.disable_dns" type="checkbox" class="nb-check" />
          </label>

          <label class="nb-switch-row">
            <div class="nb-switch-copy">
              <span class="nb-switch-title">自动放行打洞与防回环规则</span>
              <span class="nb-switch-sub">在 <code>30-routing.dae</code> 顶部注入 <code>pname(netbird)</code>、<code>100.64.0.0/10</code> 及自建管理端域名直连，避开 STUN/TURN 拦截。</span>
            </div>
            <input v-model="form.auto_routing_bypass" type="checkbox" class="nb-check" />
          </label>
        </div>

        <!-- 规则预览折叠 -->
        <div class="nb-preview-box">
          <button
            type="button"
            class="nb-preview-toggle"
            @click="showRulePreview = !showRulePreview"
          >
            <span>{{ showRulePreview ? '收起联动配置预览' : '查看将自动注入的联动配置' }}</span>
            <span class="mono">{{ showRulePreview ? '▲' : '▼' }}</span>
          </button>
          <pre v-if="showRulePreview" class="nb-code mono">{{ generatedRulesPreview }}</pre>
        </div>
      </section>
    </div>

    <!-- 操作栏 -->
    <div class="nb-actions">
      <button
        type="button"
        class="nb-btn"
        :disabled="Boolean(busy)"
        @click="handleSaveConfig"
      >
        {{ busy === 'save' ? '保存中…' : (backendReady ? '保存策略' : '暂存预配置') }}
      </button>

      <button
        v-if="backendReady && statusData?.connected"
        type="button"
        class="nb-btn danger"
        :disabled="Boolean(busy)"
        @click="handleDisconnect"
      >
        {{ busy === 'down' ? '断开中…' : '断开组网' }}
      </button>

      <button
        type="button"
        class="nb-btn primary"
        :disabled="Boolean(busy) || !backendReady"
        :title="backendReady ? '使用当前配置连接 NetBird 自建管理端' : '等待网关后端接入 /sys/netbird 后启用'"
        @click="handleConnect"
      >
        {{ busy === 'up' ? '接入中…' : (statusData?.connected ? '重新接入' : '一键接入组网') }}
      </button>
    </div>

    <!-- 反馈提示 -->
    <div v-if="feedback" class="nb-feedback" :class="feedback.kind">
      {{ feedback.text }}
    </div>

    <!-- 在线 Peers 列表（后端返回时展示） -->
    <div v-if="backendReady && peersList.length > 0" class="nb-section">
      <div class="nb-section-head">
        <span class="nb-section-title">组网节点列表</span>
        <span class="nb-section-note mono">{{ connectedPeersCount }}/{{ totalPeersCount }} online</span>
      </div>
      <section class="nb-card">
        <div class="nb-peers">
          <div v-for="p in peersList" :key="p.ip || p.fqdn || p.name" class="nb-peer-row">
            <div class="nb-peer-main">
              <span class="nb-dot" :class="p.connected ? 'ok' : ''"></span>
              <span class="nb-peer-name">{{ p.name || p.fqdn || 'peer' }}</span>
              <span class="nb-peer-ip mono">{{ p.ip || '—' }}</span>
            </div>
            <div class="nb-peer-meta mono">
              <span>{{ p.connection_type || (p.connected ? 'P2P' : 'offline') }}</span>
              <span v-if="p.latency_ms != null">· {{ p.latency_ms }}ms</span>
            </div>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.nb-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.nb-topbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 0 2px;
}

.nb-status {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: var(--ink-2);
}

.nb-status-text {
  font-weight: 500;
  color: var(--ink-1);
}

.nb-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--ink-3);
  flex-shrink: 0;
}

.nb-dot.ok {
  background: var(--ok);
}

.nb-dot.warn {
  background: var(--warn);
}

.nb-tag {
  font-size: 11px;
  padding: 1px 6px;
  border-radius: 4px;
  border: 1px solid var(--line-soft);
  color: var(--ink-2);
}

.nb-banner {
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px dashed var(--line-soft);
  background: var(--card-bg);
}

.nb-banner-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--ink-1);
  margin-bottom: 4px;
}

.nb-banner-desc {
  margin: 0;
  font-size: 12px;
  line-height: 1.55;
  color: var(--ink-2);
}

.nb-metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.nb-metric {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
}

.nb-metric-k {
  font-size: 11px;
  color: var(--ink-3);
}

.nb-metric-v {
  font-size: 13px;
  font-weight: 600;
  color: var(--ink-1);
}

.nb-section {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.nb-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 4px;
  min-height: 18px;
}

.nb-section-title {
  font-size: 11px;
  font-weight: 500;
  color: var(--ink-3);
  line-height: 1.3;
}

.nb-section-note {
  font-size: 11px;
  color: var(--ink-3);
}

.nb-card {
  border-radius: 8px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  overflow: hidden;
}

.nb-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--line-soft);
}

.nb-card-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--ink-1);
}

.nb-chip {
  font-size: 11px;
  padding: 2px 7px;
  border-radius: 999px;
  border: 1px solid var(--line-soft);
  color: var(--ink-2);
}

.nb-form {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
}

.nb-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.nb-lbl {
  font-size: 12px;
  color: var(--ink-2);
}

.nb-input-row {
  display: flex;
  gap: 6px;
}

.nb-input {
  width: 100%;
  min-width: 0;
  height: 34px;
  padding: 0 10px;
  border-radius: 6px;
  border: 1px solid var(--line-soft);
  background: var(--bg-1, transparent);
  color: var(--ink-1);
  font-size: 12.5px;
  outline: none;
}

.nb-input:focus {
  border-color: var(--accent, #4f7cff);
}

.nb-eye {
  flex-shrink: 0;
  padding: 0 10px;
}

.nb-switches {
  display: flex;
  flex-direction: column;
}

.nb-switch-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  cursor: pointer;
}

.nb-switch-row + .nb-switch-row {
  border-top: 1px solid var(--line-soft);
}

.nb-switch-copy {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.nb-switch-title {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--ink-1);
}

.nb-switch-sub {
  font-size: 11.5px;
  line-height: 1.45;
  color: var(--ink-3);
}

.nb-check {
  width: 16px;
  height: 16px;
  margin-top: 2px;
  flex-shrink: 0;
  accent-color: var(--accent, #4f7cff);
  cursor: pointer;
}

.nb-preview-box {
  border-top: 1px solid var(--line-soft);
}

.nb-preview-toggle {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  border: 0;
  background: transparent;
  color: var(--ink-2);
  font-size: 12px;
  cursor: pointer;
}

.nb-preview-toggle:hover {
  color: var(--ink-1);
}

.nb-code {
  margin: 0;
  padding: 10px 12px;
  border-top: 1px solid var(--line-soft);
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--ink-2);
  overflow-x: auto;
  white-space: pre;
}

.nb-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.nb-btn {
  height: 32px;
  padding: 0 12px;
  border-radius: 6px;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  color: var(--ink-1);
  font-size: 12.5px;
  font-weight: 500;
  cursor: pointer;
}

.nb-btn:hover:not(:disabled) {
  border-color: var(--ink-3);
}

.nb-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.nb-btn.ghost {
  background: transparent;
  color: var(--ink-2);
}

.nb-btn.primary {
  border-color: transparent;
  background: var(--accent, #4f7cff);
  color: #fff;
}

.nb-btn.danger {
  border-color: rgba(239, 68, 68, 0.35);
  color: #ef4444;
}

.nb-feedback {
  padding: 8px 11px;
  border-radius: 6px;
  font-size: 12px;
  line-height: 1.45;
  border: 1px solid var(--line-soft);
  background: var(--card-bg);
  color: var(--ink-1);
}

.nb-feedback.ok {
  border-color: rgba(34, 197, 94, 0.35);
  color: var(--ok);
}

.nb-feedback.warn {
  border-color: rgba(245, 158, 11, 0.35);
  color: var(--warn);
}

.nb-feedback.err {
  border-color: rgba(239, 68, 68, 0.4);
  color: #ef4444;
}

.nb-peers {
  display: flex;
  flex-direction: column;
}

.nb-peer-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  font-size: 12px;
}

.nb-peer-row + .nb-peer-row {
  border-top: 1px solid var(--line-soft);
}

.nb-peer-main {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.nb-peer-name {
  font-weight: 500;
  color: var(--ink-1);
}

.nb-peer-ip,
.nb-peer-meta {
  font-size: 11.5px;
  color: var(--ink-3);
}

@media (max-width: 640px) {
  .nb-metrics {
    grid-template-columns: 1fr;
  }
}
</style>
