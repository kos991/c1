<script setup>
import { computed, ref, watch } from 'vue'
import * as sysApi from '../api/sys'
import {
  buildConfigDiffLines,
  buildNewUiUrl,
  extractIpFromCidrOrIp,
  validateNetworkInput,
} from '../networkConfig'

const props = defineProps({
  sysAvailable: { type: Boolean, default: false },
  networkInfo: { type: Object, default: null },
  loading: { type: Boolean, default: false },
  pending: { type: Object, default: null },
  remainingSec: { type: Number, default: 0 },
  confirmUrl: { type: String, default: '' },
})

const emit = defineEmits(['applied', 'confirmed', 'rolled-back', 'refresh'])

const addressDraft = ref('')
const gatewayDraft = ref('')
const draftTouched = ref(false)
const busy = ref('') // '' | 'preview' | 'apply' | 'confirm' | 'rollback'
const feedback = ref(null) // { kind: 'ok' | 'bad' | 'warn', text: string }
const previewState = ref(null)

function syncDraftFromInfo(info, { force = false } = {}) {
  if (!info || typeof info !== 'object') return
  if (!force && draftTouched.value) return
  addressDraft.value = String(info.address || info.runtime_address || '').trim()
  gatewayDraft.value = String(info.gateway || info.runtime_gateway || '').trim()
}

watch(
  () => props.networkInfo,
  (info) => {
    syncDraftFromInfo(info, { force: !draftTouched.value })
  },
  { immediate: true }
)

const isSupported = computed(() => Boolean(props.networkInfo?.supported))
const canEdit = computed(() =>
  Boolean(props.sysAvailable && props.networkInfo && isSupported.value && !props.pending)
)

const validation = computed(() => validateNetworkInput(addressDraft.value, gatewayDraft.value))

const validationMessage = computed(() => {
  if (!draftTouched.value) return ''
  return validation.value.error || ''
})

const isUnchangedStatic = computed(() => {
  const info = props.networkInfo
  if (!info || info.method !== 'static') return false
  return (
    addressDraft.value.trim() === String(info.address || '').trim() &&
    gatewayDraft.value.trim() === String(info.gateway || '').trim()
  )
})

const canApply = computed(() =>
  Boolean(canEdit.value && !busy.value && validation.value.valid && !isUnchangedStatic.value)
)

const statusChip = computed(() => {
  if (!props.sysAvailable) {
    return { cls: '', text: '控制面离线' }
  }
  if (props.loading && !props.networkInfo) {
    return { cls: '', text: '读取中…' }
  }
  if (props.pending) {
    return { cls: 'warn', text: `待确认 · ${props.remainingSec}s` }
  }
  if (!props.networkInfo) {
    return { cls: '', text: '未获取' }
  }
  const iface = props.networkInfo.interface || 'unknown'
  const backend = props.networkInfo.backend || 'unknown'
  return {
    cls: isSupported.value ? 'ok-chip' : 'warn',
    text: `${iface} · ${backend}`,
  }
})

const methodLabel = computed(() => {
  const m = String(props.networkInfo?.method || '').toLowerCase()
  if (m === 'static') return '静态 (static)'
  if (m === 'dhcp') return 'DHCP'
  return m || '未知'
})

const runtimeDiffText = computed(() => {
  const info = props.networkInfo
  if (!info) return ''
  const diffs = []
  if (info.runtime_address && info.address && info.runtime_address !== info.address) {
    diffs.push(`运行时 IP: ${info.runtime_address}`)
  }
  if (info.runtime_gateway && info.gateway && info.runtime_gateway !== info.gateway) {
    diffs.push(`运行时网关: ${info.runtime_gateway}`)
  }
  return diffs.join(' · ')
})

const ipChangedInPending = computed(() => {
  const p = props.pending
  if (!p) return false
  const prevIp = extractIpFromCidrOrIp(p.previous?.address || '')
  const nextIp = extractIpFromCidrOrIp(p.applied?.address || '')
  return Boolean(prevIp && nextIp && prevIp !== nextIp)
})

const diffLines = computed(() => {
  if (!previewState.value) return []
  return buildConfigDiffLines(previewState.value.before, previewState.value.after)
})

function onDraftInput() {
  draftTouched.value = true
  if (feedback.value) feedback.value = null
}

function resetDraft() {
  draftTouched.value = false
  feedback.value = null
  syncDraftFromInfo(props.networkInfo, { force: true })
}

function closePreview() {
  if (busy.value === 'apply') return
  previewState.value = null
}

async function handlePreviewApply() {
  draftTouched.value = true
  feedback.value = null
  if (!canEdit.value || busy.value) return
  if (!validation.value.valid) {
    feedback.value = { kind: 'bad', text: validation.value.error }
    return
  }

  const targetIface = props.networkInfo?.interface || undefined
  const addr = addressDraft.value.trim()
  const gw = gatewayDraft.value.trim()

  busy.value = 'preview'
  try {
    const res = await sysApi.applySysNetwork({
      interface: targetIface,
      address: addr,
      gateway: gw,
      dryRun: true,
    })
    const href = typeof window !== 'undefined' ? window.location.href : 'http://127.0.0.1:9528/ui/'
    previewState.value = {
      interface: res?.interface || targetIface || '—',
      address: addr,
      gateway: gw,
      before: res?.before || '',
      after: res?.after || '',
      newUiUrl: buildNewUiUrl(href, addr),
      prevAddress: props.networkInfo?.address || props.networkInfo?.runtime_address || '—',
      prevGateway: props.networkInfo?.gateway || props.networkInfo?.runtime_gateway || '—',
    }
  } catch (err) {
    if (err?.code === 'network_pending' || err?.status === 409) {
      feedback.value = { kind: 'warn', text: err?.message || '当前已有未确认的网络变更，请先确认或回滚' }
      emit('refresh')
    } else {
      feedback.value = { kind: 'bad', text: err?.message || '生成变更预览失败' }
    }
  } finally {
    busy.value = ''
  }
}

async function confirmAndApply() {
  if (!previewState.value || busy.value) return
  busy.value = 'apply'
  feedback.value = null
  try {
    const res = await sysApi.applySysNetwork({
      interface: previewState.value.interface !== '—' ? previewState.value.interface : undefined,
      address: previewState.value.address,
      gateway: previewState.value.gateway,
      dryRun: false,
    })
    previewState.value = null
    draftTouched.value = false
    feedback.value = {
      kind: 'ok',
      text: `配置已下发，请在 ${res?.rollback_after_sec || 60} 秒内确认保留，超时将自动回滚`,
    }
    emit('applied', res)
  } catch (err) {
    previewState.value = null
    if (err?.code === 'network_pending' || err?.status === 409) {
      feedback.value = { kind: 'warn', text: err?.message || '已有待确认的网络变更' }
      emit('refresh')
    } else {
      feedback.value = { kind: 'bad', text: err?.message || '应用网络配置失败' }
    }
  } finally {
    busy.value = ''
  }
}

async function handleConfirmKeep() {
  if (busy.value) return
  busy.value = 'confirm'
  feedback.value = null
  try {
    await sysApi.confirmSysNetwork()
    draftTouched.value = false
    feedback.value = { kind: 'ok', text: '网络配置已确认保留，自动回滚已取消' }
    emit('confirmed')
  } catch (err) {
    feedback.value = { kind: 'bad', text: err?.message || '确认保留失败' }
    emit('refresh')
  } finally {
    busy.value = ''
  }
}

async function handleRollbackNow() {
  if (busy.value) return
  busy.value = 'rollback'
  feedback.value = null
  try {
    await sysApi.rollbackSysNetwork()
    draftTouched.value = false
    feedback.value = { kind: 'ok', text: '已回滚至原网络配置' }
    emit('rolled-back')
  } catch (err) {
    feedback.value = { kind: 'bad', text: err?.message || '回滚网络配置失败' }
    emit('refresh')
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <section class="st-card st-network-card">
    <div class="st-card-head">
      <div>
        <h2>网络地址</h2>
        <p>修改网关本机 IPv4 地址 (CIDR) 与上级网关，默认开启 60 秒未确认自动回滚</p>
      </div>
      <span class="st-chip mono" :class="statusChip.cls">{{ statusChip.text }}</span>
    </div>

    <div v-if="sysAvailable && networkInfo" class="net-meta-bar">
      <span class="net-meta-item">网卡 <strong class="mono">{{ networkInfo.interface || '—' }}</strong></span>
      <span class="net-meta-sep">·</span>
      <span class="net-meta-item">后端 <strong class="mono">{{ networkInfo.backend || '—' }}</strong></span>
      <span class="net-meta-sep">·</span>
      <span class="net-meta-item">方式 <strong class="mono">{{ methodLabel }}</strong></span>
      <template v-if="Array.isArray(networkInfo.dns) && networkInfo.dns.length">
        <span class="net-meta-sep">·</span>
        <span class="net-meta-item">DNS <strong class="mono">{{ networkInfo.dns.join(', ') }}</strong></span>
      </template>
      <template v-if="runtimeDiffText">
        <span class="net-meta-sep">·</span>
        <span class="net-meta-item warn-note mono">{{ runtimeDiffText }}</span>
      </template>
    </div>

    <div v-if="!sysAvailable" class="net-notice">
      honkd 控制面未连接，暂无法读取或修改宿主机网络配置。
    </div>

    <div v-else-if="networkInfo && !networkInfo.supported" class="net-notice warn" role="alert">
      {{ networkInfo.reason || `当前网络管理后端 (${networkInfo.backend || 'unknown'}) 暂不支持在线写入，仅支持只读查看。` }}
    </div>

    <div class="net-form-row">
      <div class="net-inputs">
        <div
          class="net-input-group"
          :class="{
            invalid: draftTouched && Boolean(validation.addressError),
            disabled: !canEdit || Boolean(busy),
          }"
        >
          <input
            v-model="addressDraft"
            type="text"
            class="net-input mono"
            placeholder="192.168.8.41/24"
            aria-label="本机 IP 地址 (CIDR)"
            :disabled="!canEdit || Boolean(busy)"
            @input="onDraftInput"
            @keydown.enter.prevent="handlePreviewApply"
          />
          <span class="net-addon">本机</span>
        </div>

        <div
          class="net-input-group"
          :class="{
            invalid: draftTouched && Boolean(validation.gatewayError),
            disabled: !canEdit || Boolean(busy),
          }"
        >
          <input
            v-model="gatewayDraft"
            type="text"
            class="net-input mono"
            placeholder="192.168.8.2"
            aria-label="上级网关 IP"
            :disabled="!canEdit || Boolean(busy)"
            @input="onDraftInput"
            @keydown.enter.prevent="handlePreviewApply"
          />
          <span class="net-addon">上级</span>
        </div>
      </div>

      <div class="net-form-actions">
        <button
          v-if="draftTouched && canEdit && !busy"
          type="button"
          class="st-btn"
          @click="resetDraft"
        >重置</button>
        <button
          type="button"
          class="st-btn primary"
          :disabled="!canApply"
          @click="handlePreviewApply"
        >
          {{ busy === 'preview' ? '预览中…' : busy === 'apply' ? '应用中…' : '应用' }}
        </button>
      </div>
    </div>

    <div v-if="validationMessage" class="net-feedback bad-text" role="alert">
      {{ validationMessage }}
    </div>
    <div
      v-else-if="feedback"
      class="net-feedback"
      :class="feedback.kind === 'bad' ? 'bad-text' : feedback.kind === 'warn' ? 'warn-text' : 'ok-text'"
      role="status"
    >
      {{ feedback.text }}
    </div>

    <!-- 60 秒待确认倒计时条 -->
    <div v-if="pending" class="net-pending-box" role="region" aria-label="网络变更确认倒计时">
      <div class="net-pending-top">
        <div class="net-pending-title">
          <span class="net-pending-dot"></span>
          <span>网络配置变更待确认</span>
        </div>
        <span class="net-countdown mono">
          {{ remainingSec > 0 ? `剩余 ${remainingSec}s 自动回滚` : '正在检查回滚状态…' }}
        </span>
      </div>

      <div class="net-pending-diff mono">
        <div>
          <span class="k">本机</span>
          <span>{{ pending.previous?.address || '—' }} → <strong>{{ pending.applied?.address || '—' }}</strong></span>
        </div>
        <div>
          <span class="k">上级</span>
          <span>{{ pending.previous?.gateway || '—' }} → <strong>{{ pending.applied?.gateway || '—' }}</strong></span>
        </div>
      </div>

      <div v-if="ipChangedInPending && (confirmUrl || pending.new_ui_url)" class="net-confirm-link-box">
        <div class="net-confirm-link-hint">
          本机 IP 已变更，若当前页面无法响应，请点击下方新地址完成一键确认（无需重新登录）：
        </div>
        <div class="net-confirm-link-row">
          <a
            :href="confirmUrl || pending.new_ui_url"
            target="_blank"
            rel="noopener"
            class="st-btn primary sm"
          >
            {{ confirmUrl ? '新地址一键确认' : '打开新管理地址' }}
          </a>
          <code class="net-confirm-url mono">{{ confirmUrl || pending.new_ui_url }}</code>
        </div>
      </div>

      <div class="net-pending-actions">
        <button
          type="button"
          class="st-btn primary"
          :disabled="Boolean(busy)"
          @click="handleConfirmKeep"
        >
          {{ busy === 'confirm' ? '确认中…' : '确认保留' }}
        </button>
        <button
          type="button"
          class="st-btn warn-btn"
          :disabled="Boolean(busy)"
          @click="handleRollbackNow"
        >
          {{ busy === 'rollback' ? '回滚中…' : '立即回滚' }}
        </button>
      </div>
    </div>

    <!-- Dry-Run 差异预览与风险确认弹窗 -->
    <Teleport to="body">
      <div v-if="previewState" class="net-modal-backdrop" @click="closePreview">
        <div
          class="net-modal-card"
          role="dialog"
          aria-modal="true"
          aria-label="确认修改网络地址"
          @click.stop
        >
          <div class="net-modal-head">
            <div>
              <h3>确认修改网络地址</h3>
              <p class="mono">网卡 {{ previewState.interface }} · {{ previewState.prevAddress }} → {{ previewState.address }}</p>
            </div>
            <button
              type="button"
              class="net-modal-close"
              aria-label="关闭弹窗"
              :disabled="busy === 'apply'"
              @click="closePreview"
            >×</button>
          </div>

          <div class="net-modal-warnings">
            <div class="net-warn-item">
              <span class="num">①</span>
              <div>
                <strong>新管理地址：</strong>
                <code class="mono">{{ previewState.newUiUrl || '—' }}</code>
                <span class="sub">（修改本机 IP 后当前连接可能断开，请通过新地址访问并确认）</span>
              </div>
            </div>
            <div class="net-warn-item">
              <span class="num">②</span>
              <div>
                <strong>局域网终端同步：</strong>局域网内将本机作为默认网关或 DNS 服务器的设备，需同步修改对应网关/DNS 配置。
              </div>
            </div>
            <div class="net-warn-item">
              <span class="num">③</span>
              <div>
                <strong>60 秒自动回滚保护：</strong>生效后若在 60 秒内未确认保留，系统将自动恢复原配置（<code>{{ previewState.prevAddress }}</code> / <code>{{ previewState.prevGateway }}</code>）。
              </div>
            </div>
          </div>

          <div class="net-diff-wrap">
            <div class="net-diff-head">
              <span>/etc/network/interfaces 变更预览</span>
              <span class="mono">dry-run</span>
            </div>
            <div class="net-diff-body mono">
              <div
                v-for="(line, idx) in diffLines"
                :key="idx"
                class="net-diff-line"
                :class="`is-${line.type}`"
              >
                <span class="sig">{{ line.type === 'add' ? '+' : line.type === 'del' ? '-' : ' ' }}</span>
                <span class="txt">{{ line.text }}</span>
              </div>
            </div>
          </div>

          <div class="net-modal-foot">
            <button
              type="button"
              class="st-btn"
              :disabled="busy === 'apply'"
              @click="closePreview"
            >取消</button>
            <button
              type="button"
              class="st-btn primary"
              :disabled="busy === 'apply'"
              @click="confirmAndApply"
            >
              {{ busy === 'apply' ? '下发中…' : '确认应用（60s 自动回滚）' }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.st-card {
  border: 1px solid var(--line-soft);
  border-radius: 12px;
  background: var(--card-bg);
  box-shadow: var(--card-shadow);
  padding: 4px 20px 14px;
}

.st-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 0 10px;
  border-bottom: 1px solid var(--line-soft);
  flex-wrap: wrap;
}

.st-card-head h2 {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--ink);
}

.st-card-head p {
  margin: 3px 0 0;
  font-size: var(--fs-sm);
  color: var(--ink-3);
  line-height: 1.45;
}

.st-chip {
  flex: 0 0 auto;
  font-size: var(--fs-xs);
  padding: 2px 9px;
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

.net-meta-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 10px 0 2px;
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.net-meta-item strong {
  color: var(--ink-2);
  font-weight: 600;
}

.net-meta-item.warn-note {
  color: var(--warn);
}

.net-meta-sep {
  opacity: 0.5;
}

.net-notice {
  margin-top: 10px;
  padding: 8px 11px;
  border-radius: 8px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
  background: var(--sunk);
  border: 1px solid var(--line-soft);
  line-height: 1.5;
}

.net-notice.warn {
  color: #f3c878;
  background: rgba(224, 168, 90, 0.1);
  border-color: rgba(224, 168, 90, 0.4);
}

html[data-theme="light"] .net-notice.warn {
  color: #b45309;
  background: rgba(212, 136, 6, 0.09);
  border-color: rgba(212, 136, 6, 0.35);
}

.net-form-row {
  display: flex;
  align-items: stretch;
  gap: 10px;
  margin-top: 12px;
  flex-wrap: wrap;
}

.net-inputs {
  display: flex;
  align-items: stretch;
  gap: 10px;
  flex: 1 1 280px;
  min-width: 0;
  flex-wrap: wrap;
}

.net-input-group {
  display: flex;
  align-items: stretch;
  flex: 1 1 155px;
  min-width: 0;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--input-bg);
  overflow: hidden;
  transition: border-color 0.14s, box-shadow 0.14s;
}

.net-input-group:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 18%, transparent);
}

.net-input-group.invalid {
  border-color: var(--bad);
}

.net-input-group.disabled {
  opacity: 0.6;
}

.net-input {
  flex: 1 1 auto;
  min-width: 0;
  width: 100%;
  border: 0 !important;
  border-radius: 0 !important;
  background: transparent !important;
  box-shadow: none !important;
  outline: none !important;
  padding: 7px 10px;
  font-size: var(--fs-sm);
  color: var(--ink);
}

.net-addon {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0 11px;
  background: rgba(255, 255, 255, 0.06);
  border-left: 1px solid var(--line);
  color: var(--ink-2);
  font-size: var(--fs-xs);
  font-weight: 500;
  white-space: nowrap;
  user-select: none;
}

html[data-theme="light"] .net-addon {
  background: var(--sunk);
  color: var(--ink-2);
}

.net-form-actions {
  display: flex;
  align-items: stretch;
  gap: 8px;
  flex: 0 0 auto;
}

.st-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 6px 14px;
  font-size: var(--fs-sm);
  line-height: 1.4;
  border-radius: 8px;
  cursor: pointer;
  background: var(--btn-bg);
  border: 1px solid var(--line);
  color: var(--ink-2);
  text-decoration: none;
  white-space: nowrap;
  transition: background 0.14s, border-color 0.14s, color 0.14s;
}

.st-btn:hover:not(:disabled) {
  background: var(--btn-hover);
  color: var(--ink);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}

.st-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.st-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 600;
}

.st-btn.primary:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 86%, #fff);
  color: #fff;
}

html[data-theme="light"] .st-btn.primary:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent) 88%, #0f172a);
  border-color: color-mix(in srgb, var(--accent) 88%, #0f172a);
  color: #fff;
}

.st-btn.sm {
  padding: 4px 10px;
  font-size: var(--fs-xs);
  border-radius: 6px;
}

.st-btn.warn-btn {
  color: var(--warn);
  border-color: color-mix(in srgb, var(--warn) 42%, transparent);
}

.st-btn.warn-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--warn) 12%, transparent);
  border-color: var(--warn);
  color: var(--warn);
}

.net-feedback {
  margin-top: 8px;
  font-size: var(--fs-xs);
  line-height: 1.45;
}

.ok-text {
  color: var(--ok);
}

.warn-text {
  color: var(--warn);
}

.bad-text {
  color: #ff9b92;
}

html[data-theme="light"] .bad-text {
  color: var(--bad);
}

.net-pending-box {
  margin-top: 12px;
  padding: 12px 13px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--warn) 10%, var(--sunk));
  border: 1px solid color-mix(in srgb, var(--warn) 42%, var(--line));
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.net-pending-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.net-pending-title {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--ink);
}

.net-pending-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--warn);
  box-shadow: 0 0 8px color-mix(in srgb, var(--warn) 70%, transparent);
}

.net-countdown {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--warn);
}

.net-pending-diff {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--fs-xs);
  color: var(--ink-2);
}

.net-pending-diff .k {
  display: inline-block;
  min-width: 34px;
  color: var(--ink-3);
}

.net-pending-diff strong {
  color: var(--ink);
}

.net-confirm-link-box {
  padding: 9px 10px;
  border-radius: 8px;
  background: var(--card-bg);
  border: 1px solid var(--line-soft);
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.net-confirm-link-hint {
  font-size: var(--fs-xs);
  color: var(--ink-2);
  line-height: 1.45;
}

.net-confirm-link-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.net-confirm-url {
  flex: 1 1 180px;
  min-width: 0;
  font-size: var(--fs-2xs);
  color: var(--ink-2);
  background: var(--sunk);
  padding: 4px 8px;
  border-radius: 6px;
  word-break: break-all;
  user-select: all;
}

.net-pending-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

@media (max-width: 520px) {
  .net-form-actions {
    width: 100%;
    justify-content: flex-end;
  }

  .net-input {
    font-size: 16px;
  }
}
</style>

<style>
.net-modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 2100;
  background: var(--modal-mask);
  backdrop-filter: blur(4px);
  -webkit-backdrop-filter: blur(4px);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
}

.net-modal-card {
  width: 100%;
  max-width: 600px;
  max-height: calc(100dvh - 32px);
  overflow-y: auto;
  background: var(--panel-solid);
  border: 1px solid var(--line);
  border-radius: 12px;
  padding: 18px 20px;
  box-shadow: var(--shadow-elevated);
  display: flex;
  flex-direction: column;
  gap: 14px;
  color: var(--ink);
}

.net-modal-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.net-modal-head h3 {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--ink);
}

.net-modal-head p {
  margin: 4px 0 0;
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.net-modal-close {
  width: 28px;
  height: 28px;
  padding: 0;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--ink-3);
  font-size: 18px;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.net-modal-close:hover:not(:disabled) {
  background: var(--subtle-fill);
  color: var(--ink);
}

.net-modal-warnings {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 11px 12px;
  border-radius: 9px;
  background: color-mix(in srgb, var(--warn) 9%, var(--sunk));
  border: 1px solid color-mix(in srgb, var(--warn) 38%, var(--line-soft));
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--ink-2);
}

.net-warn-item {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.net-warn-item .num {
  flex: 0 0 auto;
  color: var(--warn);
  font-weight: 700;
}

.net-warn-item strong {
  color: var(--ink);
}

.net-warn-item code {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--subtle-fill);
  color: var(--ink);
  word-break: break-all;
}

.net-warn-item .sub {
  color: var(--ink-3);
}

.net-diff-wrap {
  border: 1px solid var(--line-soft);
  border-radius: 9px;
  overflow: hidden;
  background: var(--ground);
}

.net-diff-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 11px;
  background: var(--sunk);
  border-bottom: 1px solid var(--line-soft);
  font-size: var(--fs-xs);
  color: var(--ink-3);
}

.net-diff-body {
  max-height: 220px;
  overflow: auto;
  padding: 6px 0;
  font-size: 11.5px;
  line-height: 1.5;
}

.net-diff-line {
  display: flex;
  gap: 8px;
  padding: 0 11px;
  white-space: pre-wrap;
  word-break: break-all;
}

.net-diff-line .sig {
  flex: 0 0 10px;
  user-select: none;
  color: var(--ink-3);
}

.net-diff-line.is-ctx {
  color: var(--ink-2);
}

.net-diff-line.is-del {
  background: color-mix(in srgb, var(--bad) 14%, transparent);
  color: #ff9b92;
}

.net-diff-line.is-del .sig {
  color: var(--bad);
}

.net-diff-line.is-add {
  background: color-mix(in srgb, var(--ok) 14%, transparent);
  color: #9be4b0;
}

.net-diff-line.is-add .sig {
  color: var(--ok);
}

html[data-theme="light"] .net-diff-line.is-del {
  color: #b91c1c;
}

html[data-theme="light"] .net-diff-line.is-add {
  color: #15803d;
}

.net-modal-foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
  flex-wrap: wrap;
}
</style>
