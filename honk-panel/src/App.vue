<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore, useDataStore } from './store'
import { theme, toggleTheme, consoleTitle, setConsoleTitle } from './theme'
import { fetchUiMeta } from './api/updater'

const auth = useAuthStore()
const data = useDataStore()
const route = useRoute()
const router = useRouter()
const navOpen = ref(false)
const cmdOpen = ref(false)
const cmdQuery = ref('')
const cmdInputEl = ref(null)
const isLight = computed(() => theme.value === 'light')
const themeLabel = computed(() => (isLight.value ? '切换深色模式' : '切换白天模式'))

const cmdItems = computed(() => {
  const q = cmdQuery.value.trim().toLowerCase()
  const items = [
    { id: 'nav-overview', group: '页面', label: '概览拓扑', run: () => router.push('/overview') },
    { id: 'nav-nodes', group: '页面', label: '节点管理', run: () => router.push('/nodes') },
    { id: 'nav-rules', group: '页面', label: '设备分流', run: () => router.push('/rules') },
    { id: 'nav-dns', group: '页面', label: 'DNS 调度与解析', run: () => router.push('/dns') },
    { id: 'nav-settings', group: '页面', label: '系统设置', run: () => router.push('/settings') },
    { id: 'act-theme', group: '操作', label: themeLabel.value, run: () => toggleTheme() },
    { id: 'act-refresh', group: '操作', label: '刷新网关状态', run: () => data.refreshAll() },
  ]
  for (const n of data.realNodes || []) {
    if (!n?.name) continue
    items.push({
      id: `node-${n.id}`,
      group: '切换节点',
      label: `切换主出口 → ${n.name}`,
      active: n.id === data.activeNode?.id,
      run: () => data.selectNode(n.id),
    })
  }
  if (!q) return items
  return items.filter((it) => it.label.toLowerCase().includes(q) || it.group.toLowerCase().includes(q))
})

function openCmdPalette() {
  if (!auth.authed || isLogin.value) return
  cmdQuery.value = ''
  cmdOpen.value = true
  nextTick(() => cmdInputEl.value?.focus?.())
}

function runCmdItem(item) {
  cmdOpen.value = false
  item?.run?.()
}

function handleGlobalKeydown(e) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    if (cmdOpen.value) cmdOpen.value = false
    else openCmdPalette()
  } else if (e.key === 'Escape' && cmdOpen.value) {
    cmdOpen.value = false
  }
}

const nav = [
  { path: '/overview', label: '概览' },
  { path: '/nodes', label: '节点' },
  { path: '/rules', label: '规则' },
  { path: '/settings', label: '设置' },
]

const isLogin = computed(() => route.path === '/login')
const activeNode = computed(() => data.activeNode?.name || '—')
const healthState = computed(() => (data.activeGroup ? 'ok' : 'warn'))
const isSseLive = computed(() => data.eventsStatus === 'open')
const syncBadgeClass = computed(() => {
  if (data.eventsStatus === 'open') return 'live'
  if (data.eventsStatus === 'reconnecting' || data.eventsStatus === 'connecting') return 'warn'
  return 'poll'
})
const syncBadgeTooltip = computed(() => {
  if (data.eventsStatus === 'open') return 'SSE 实时推送已连接 · 6s 心跳'
  if (data.eventsStatus === 'reconnecting') return 'SSE 重连中 · 2.5s 轮询兜底'
  if (data.eventsStatus === 'connecting') return 'SSE 连接中 · 2.5s 轮询'
  return '轮询同步模式 · 2.5s'
})

async function signOut() {
  stopPolling()
  await auth.signOut()
  router.push('/login')
}

let lightTimer = null
let historyTimer = null

function scheduleLightTimer() {
  if (lightTimer) clearInterval(lightTimer)
  lightTimer = null
  if (!auth.authed) return
  const intervalMs = data.eventsStatus === 'open' ? 6000 : 2500
  lightTimer = setInterval(() => data.refreshLight(), intervalMs)
}

function startPolling() {
  stopPolling()
  data.refreshAll()
  data.startEventStream()
  scheduleLightTimer()
  historyTimer = setInterval(() => data.refreshHistory(), 10000)
}

function stopPolling() {
  if (lightTimer) clearInterval(lightTimer)
  if (historyTimer) clearInterval(historyTimer)
  lightTimer = null
  historyTimer = null
  data.stopEventStream()
}

watch(
  () => auth.authed,
  (authed) => {
    if (authed) startPolling()
    else stopPolling()
  },
  { immediate: true }
)

watch(
  () => data.eventsStatus === 'open',
  () => {
    if (auth.authed) scheduleLightTimer()
  }
)

onMounted(() => {
  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', handleGlobalKeydown)
  }
  fetchUiMeta()
    .then((meta) => {
      if (meta?.console_title) setConsoleTitle(meta.console_title)
    })
    .catch(() => {})
})

onUnmounted(() => {
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', handleGlobalKeydown)
  }
  stopPolling()
})

function clearNetConfirmBanner() {
  data.clearNetworkConfirmToast()
}

let netConfirmAutoHideTimer = null
watch(
  () => data.networkConfirmToast,
  (toast) => {
    if (netConfirmAutoHideTimer) {
      clearTimeout(netConfirmAutoHideTimer)
      netConfirmAutoHideTimer = null
    }
    if (toast && (toast.kind === 'ok' || toast.kind === 'warn')) {
      netConfirmAutoHideTimer = setTimeout(() => {
        data.clearNetworkConfirmToast()
      }, 9000)
    }
  }
)

onUnmounted(() => {
  stopPolling()
  if (netConfirmAutoHideTimer) {
    clearTimeout(netConfirmAutoHideTimer)
    netConfirmAutoHideTimer = null
  }
})
</script>

<template>
  <div
    v-if="data.networkConfirmToast"
    class="global-net-toast"
    :class="data.networkConfirmToast.kind"
    role="status"
  >
    <span class="global-net-toast-dot"></span>
    <span class="global-net-toast-text">{{ data.networkConfirmToast.text }}</span>
    <button
      type="button"
      class="global-net-toast-close"
      aria-label="关闭提示"
      @click="clearNetConfirmBanner"
    >×</button>
  </div>

  <div v-if="isLogin" class="login-shell">
    <router-view />
  </div>

  <div v-else class="shell">
    <aside class="side" :class="{ open: navOpen }">
      <div class="brand" :data-label="consoleTitle" :title="consoleTitle">
        <div class="brand-mark">
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none"
               stroke="currentColor" stroke-width="2.1" stroke-linecap="round">
            <path d="M4 15c2.6 0 2.6-6 5.2-6s2.6 6 5.2 6 2.6-6 5.2-6" />
          </svg>
        </div>
      </div>

      <nav class="nav">
        <router-link
          v-for="item in nav"
          :key="item.path"
          :to="item.path"
          class="nav-item"
          active-class="active"
          :data-label="item.label"
          @click="navOpen = false"
        >
          <svg v-if="item.path === '/overview'" viewBox="0 0 24 24">
            <path d="M3 12h3l2.5-7 3.5 14 3-9 2 2h4" />
          </svg>
          <svg v-else-if="item.path === '/nodes'" viewBox="0 0 24 24">
            <rect x="3" y="3" width="7" height="7" rx="1.5" />
            <rect x="14" y="3" width="7" height="7" rx="1.5" />
            <rect x="3" y="14" width="7" height="7" rx="1.5" />
            <rect x="14" y="14" width="7" height="7" rx="1.5" />
          </svg>
          <svg v-else-if="item.path === '/rules'" viewBox="0 0 24 24">
            <circle cx="6" cy="6" r="2.2" />
            <circle cx="18" cy="18" r="2.2" />
            <circle cx="18" cy="6" r="2.2" />
            <path d="M8.2 6H15.8M6 8.2v3.6a4 4 0 0 0 4 4h5.8" />
          </svg>
          <svg v-else-if="item.path === '/dns'" viewBox="0 0 24 24">
            <circle cx="12" cy="12" r="8.5" />
            <ellipse cx="12" cy="12" rx="4" ry="8.5" />
            <path d="M3.8 12h16.4" />
          </svg>
          <svg v-else viewBox="0 0 24 24" class="settings-sliders-ico">
            <path d="M4 6h6M14 6h6" />
            <circle cx="12" cy="6" r="2" />
            <path d="M4 12h10M18 12h2" />
            <circle cx="16" cy="12" r="2" />
            <path d="M4 18h3M11 18h9" />
            <circle cx="9" cy="18" r="2" />
          </svg>
          <span class="nav-label">{{ item.label }}</span>
        </router-link>

        <button
          type="button"
          class="nav-item mobile-theme-btn"
          :title="themeLabel"
          :aria-label="themeLabel"
          @click="toggleTheme"
        >
          <svg v-if="isLight" viewBox="0 0 24 24">
            <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
          </svg>
          <svg v-else viewBox="0 0 24 24">
            <circle cx="12" cy="12" r="4" />
            <path d="M12 2.5v2.2M12 19.3v2.2M4.9 4.9l1.6 1.6M17.5 17.5l1.6 1.6M2.5 12h2.2M19.3 12h2.2M4.9 19.1l1.6-1.6M17.5 6.5l1.6-1.6" />
          </svg>
          <span class="nav-label">{{ isLight ? '深色' : '白天' }}</span>
        </button>
      </nav>

      <div class="side-foot">
        <button class="icon-btn" title="快捷命令 (Ctrl+K)" data-label="命令 (Ctrl+K)" @click="openCmdPalette">
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round">
            <circle cx="11" cy="11" r="7" />
            <path d="M20 20l-3.5-3.5" />
          </svg>
        </button>
        <span class="status-dot-wrap" :data-label="healthState === 'ok' ? '运行中 · ' + activeNode : '状态待确认'">
          <span class="status-dot" :class="healthState"></span>
        </span>
        <span
          class="sync-pill"
          :class="syncBadgeClass"
          :data-label="syncBadgeTooltip"
          :aria-label="syncBadgeTooltip"
        >
          {{ isSseLive ? 'SSE' : 'POLL' }}
        </span>
        <button
          type="button"
          class="icon-btn"
          :title="themeLabel"
          :aria-label="themeLabel"
          :data-label="themeLabel"
          @click="toggleTheme"
        >
          <svg v-if="isLight" viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor"
               stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
            <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
          </svg>
          <svg v-else viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor"
               stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
            <circle cx="12" cy="12" r="4" />
            <path d="M12 2.5v2.2M12 19.3v2.2M4.9 4.9l1.6 1.6M17.5 17.5l1.6 1.6M2.5 12h2.2M19.3 12h2.2M4.9 19.1l1.6-1.6M17.5 6.5l1.6-1.6" />
          </svg>
        </button>
        <button class="icon-btn" title="刷新" data-label="刷新" :disabled="data.loading" @click="data.refreshAll()">
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor"
               stroke-width="1.8" stroke-linecap="round">
            <path d="M20 11a8 8 0 1 0-2.3 5.7" />
            <path d="M20 5v6h-6" />
          </svg>
        </button>
        <button class="icon-btn" title="退出登录" data-label="退出登录" @click="signOut">
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor"
               stroke-width="1.8" stroke-linecap="round">
            <path d="M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4" />
            <path d="M10 8l-4 4 4 4M6 12h9" />
          </svg>
        </button>
      </div>
    </aside>

    <main class="main">
      <div v-if="data.error" class="alert" style="margin: 12px 16px 0">{{ data.error }}</div>
      <router-view />
    </main>

    <div v-if="cmdOpen" class="cmd-backdrop" @click="cmdOpen = false">
      <div class="cmd-box" role="dialog" aria-modal="true" aria-label="快捷命令面板" @click.stop>
        <input
          ref="cmdInputEl"
          v-model="cmdQuery"
          type="text"
          class="cmd-input"
          placeholder="搜索页面、节点或快捷操作… (Esc 关闭)"
          @keydown.enter.prevent="cmdItems.length && runCmdItem(cmdItems[0])"
        />
        <div class="cmd-list">
          <button
            v-for="item in cmdItems"
            :key="item.id"
            type="button"
            class="cmd-item"
            @click="runCmdItem(item)"
          >
            <span class="cmd-group">{{ item.group }}</span>
            <span class="cmd-label">{{ item.label }}</span>
            <span v-if="item.active" class="cmd-active">当前</span>
          </button>
          <div v-if="!cmdItems.length" class="cmd-empty">无匹配命令</div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.shell {
  display: flex;
  height: 100%;
  height: 100vh;
  height: 100dvh;
  background: var(--ground);
  overflow: hidden;
}

.login-shell {
  width: 100%;
  min-height: 100%;
  min-height: 100vh;
  min-height: 100dvh;
  height: 100%;
  padding: 0;
  overflow-x: hidden;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  position: relative;
  background: #e8edf2;
}

.global-net-toast {
  position: fixed;
  top: 16px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 2000;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: min(560px, calc(100vw - 24px));
  padding: 9px 12px 9px 14px;
  border-radius: 10px;
  background: var(--panel-solid);
  border: 1px solid var(--line);
  color: var(--ink);
  font-size: var(--fs-sm);
  box-shadow: var(--shadow-elevated);
}

.global-net-toast.ok {
  border-color: color-mix(in srgb, var(--ok) 55%, var(--line));
}

.global-net-toast.warn {
  border-color: color-mix(in srgb, var(--warn) 55%, var(--line));
}

.global-net-toast.bad {
  border-color: color-mix(in srgb, var(--bad) 55%, var(--line));
}

.global-net-toast-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: 0 0 auto;
  background: var(--accent);
}

.global-net-toast.ok .global-net-toast-dot {
  background: var(--ok);
}

.global-net-toast.warn .global-net-toast-dot {
  background: var(--warn);
}

.global-net-toast.bad .global-net-toast-dot {
  background: var(--bad);
}

.global-net-toast-text {
  line-height: 1.4;
}

.global-net-toast-close {
  flex: 0 0 auto;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--ink-3);
  font-size: 16px;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.global-net-toast-close:hover {
  background: var(--subtle-fill);
  color: var(--ink);
}

/* ---------- 左侧图标导轨 ---------- */
.side {
  width: 56px;
  flex: 0 0 56px;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 14px 0 12px;
  border-right: 1px solid var(--line-soft);
  background: rgba(14, 17, 19, 0.6);
}

html[data-theme="light"] .side {
  background: var(--surface);
}

.brand {
  position: relative;
  margin-bottom: 18px;
}

.brand-mark {
  width: 30px;
  height: 30px;
  border-radius: 9px;
  background: linear-gradient(160deg, #5d74bd, #45569a);
  color: #eaf0f6;
  display: grid;
  place-items: center;
  box-shadow: 0 2px 10px rgba(85, 107, 178, 0.28);
}

html[data-theme="light"] .brand-mark {
  background: linear-gradient(160deg, var(--accent), color-mix(in srgb, var(--accent) 76%, #1e293b));
  color: #ffffff;
  box-shadow: 0 2px 10px rgba(37, 99, 235, 0.24);
}

.nav {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex: 1;
}

.nav-item {
  position: relative;
  width: 38px;
  height: 38px;
  border-radius: 9px;
  display: grid;
  place-items: center;
  color: var(--ink-3);
  transition: background 0.16s, color 0.16s;
}

.nav-item.mobile-theme-btn {
  display: none;
  background: transparent;
  border: none;
  padding: 0;
}

.nav-label {
  display: none;
}

.nav-item svg {
  width: 18px;
  height: 18px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.nav-item:hover {
  background: var(--subtle-fill);
  color: var(--ink-2);
}

html[data-theme="light"] .nav-item:hover {
  color: var(--ink);
}

.nav-item.active {
  background: var(--accent-wash);
  color: #93a6e0;
}

html[data-theme="light"] .nav-item.active {
  color: var(--accent);
}

.nav-item.active::before {
  content: '';
  position: absolute;
  left: -9px;
  top: 50%;
  transform: translateY(-50%);
  width: 2px;
  height: 16px;
  border-radius: 2px;
  background: var(--accent);
}

/* 悬停提示 */
.brand[data-label]::after,
.nav-item::after,
.status-dot-wrap::after,
.sync-pill[data-label]::after,
.icon-btn[data-label]::after {
  content: attr(data-label);
  position: absolute;
  left: calc(100% + 10px);
  top: 50%;
  transform: translateY(-50%) scale(0.96);
  background: var(--tooltip-bg);
  border: 1px solid var(--line);
  color: var(--ink-2);
  font-size: var(--fs-xs);
  padding: 3px 9px;
  border-radius: 6px;
  white-space: nowrap;
  opacity: 0;
  pointer-events: none;
  box-shadow: var(--tooltip-shadow);
  transition: opacity 0.14s, transform 0.14s;
  z-index: 60;
}

html[data-theme="light"] .brand[data-label]::after,
html[data-theme="light"] .nav-item::after,
html[data-theme="light"] .status-dot-wrap::after,
html[data-theme="light"] .sync-pill[data-label]::after,
html[data-theme="light"] .icon-btn[data-label]::after {
  color: var(--ink);
}

.brand[data-label]:hover::after,
.nav-item:hover::after,
.status-dot-wrap:hover::after,
.sync-pill[data-label]:hover::after,
.icon-btn[data-label]:hover::after {
  opacity: 1;
  transform: translateY(-50%) scale(1);
}

.side-foot {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--line-soft);
  width: 32px;
}

.sync-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 32px;
  padding: 1.5px 4px;
  border-radius: 5px;
  font-family: var(--mono);
  font-size: var(--fs-2xs);
  transform: scale(0.84);
  font-weight: 600;
  letter-spacing: 0.04em;
  line-height: 1.25;
  color: var(--ink-3);
  background: var(--subtle-fill);
  border: 1px solid var(--line-soft);
  user-select: none;
  cursor: default;
}

.sync-pill.live {
  color: var(--ok);
  background: color-mix(in srgb, var(--ok) 14%, transparent);
  border-color: color-mix(in srgb, var(--ok) 38%, transparent);
}

.sync-pill.warn {
  color: var(--warn);
  background: color-mix(in srgb, var(--warn) 12%, transparent);
  border-color: color-mix(in srgb, var(--warn) 35%, transparent);
}

.status-dot-wrap {
  position: relative;
  padding: 6px 0;
  display: grid;
  place-items: center;
}

.status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--ink-3);
  box-shadow: 0 0 0 3px rgba(82, 150, 101, 0.1);
}

.status-dot.ok {
  background: var(--ok);
  box-shadow: 0 0 8px color-mix(in srgb, var(--ok) 65%, transparent);
}

.status-dot.warn {
  background: var(--warn);
  box-shadow: 0 0 8px color-mix(in srgb, var(--warn) 60%, transparent);
}

.icon-btn {
  position: relative;
  width: 30px;
  height: 30px;
  padding: 0;
  display: grid;
  place-items: center;
  background: transparent;
  border: none;
  color: var(--ink-3);
  border-radius: 8px;
}

.icon-btn:hover:not(:disabled) {
  background: var(--subtle-fill);
  color: var(--ink-2);
}

html[data-theme="light"] .icon-btn:hover:not(:disabled) {
  color: var(--ink);
}

.main {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  overflow-x: clip;
  -webkit-overflow-scrolling: touch;
  background: radial-gradient(1000px 520px at 92% -10%, var(--accent-wash), transparent 64%);
}

.main > * {
  flex: 0 0 auto;
}

@media (hover: none), (pointer: coarse) {
  .brand[data-label]::after,
  .nav-item::after,
  .status-dot-wrap::after,
  .icon-btn[data-label]::after {
    display: none !important;
  }
}

/* ---------- 手机端：底部导航 ---------- */
@media (max-width: 768px) {
  .shell {
    flex-direction: column;
    height: 100vh;
    height: 100dvh;
  }

  .side {
    position: fixed;
    left: 0;
    right: 0;
    bottom: 0;
    width: 100%;
    height: calc(56px + env(safe-area-inset-bottom));
    flex: 0 0 auto;
    flex-direction: row;
    align-items: center;
    justify-content: space-around;
    padding: 0 max(8px, env(safe-area-inset-left)) env(safe-area-inset-bottom) max(8px, env(safe-area-inset-right));
    border-right: none;
    border-top: 1px solid var(--line-soft);
    background: rgba(20, 24, 28, 0.94);
    backdrop-filter: blur(20px);
    -webkit-backdrop-filter: blur(20px);
    z-index: 100;
  }

  html[data-theme="light"] .side {
    background: rgba(255, 255, 255, 0.94);
    box-shadow: 0 -2px 14px rgba(15, 23, 42, 0.06);
  }

  .brand,
  .side-foot {
    display: none;
  }

  .nav {
    flex-direction: row;
    align-items: center;
    justify-content: space-around;
    width: 100%;
    height: 56px;
    gap: 2px;
  }

  .nav-item {
    min-width: 48px;
    min-height: 44px;
    width: auto;
    height: 46px;
    padding: 0 10px;
    border-radius: 10px;
    display: inline-flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 2px;
    -webkit-tap-highlight-color: transparent;
  }

  .nav-item.mobile-theme-btn {
    display: inline-flex;
  }

  .nav-label {
    display: block;
    font-size: var(--fs-2xs);
    line-height: 1.1;
    font-weight: 500;
    white-space: nowrap;
  }

  .nav-item.active::before {
    display: none;
  }

  .nav-item::after {
    display: none !important;
  }

  .main {
    flex: 1 1 auto;
    height: 100%;
    min-height: 0;
    padding-bottom: 0;
  }
}

.cmd-backdrop {
  position: fixed;
  inset: 0;
  z-index: 990;
  background: rgba(8, 10, 12, 0.56);
  backdrop-filter: blur(3px);
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding-top: 14vh;
}

.cmd-box {
  width: min(520px, calc(100vw - 32px));
  background: var(--panel-solid);
  border: 1px solid var(--line);
  border-radius: 14px;
  box-shadow: var(--shadow-elevated);
  overflow: hidden;
}

.cmd-input {
  width: 100%;
  box-sizing: border-box;
  border: none;
  border-bottom: 1px solid var(--line-soft);
  background: transparent;
  padding: 13px 16px;
  font-size: var(--fs-md);
  color: var(--ink);
  outline: none;
}

.cmd-list {
  max-height: 320px;
  overflow-y: auto;
  padding: 6px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cmd-item {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--ink);
  font-size: var(--fs-sm);
  text-align: left;
  cursor: pointer;
}

.cmd-item:hover {
  background: var(--subtle-hover);
}

.cmd-group {
  font-size: var(--fs-2xs);
  color: var(--ink-3);
  min-width: 52px;
}

.cmd-label {
  flex: 1 1 auto;
}

.cmd-active {
  font-size: var(--fs-2xs);
  color: var(--ok);
}

.cmd-empty {
  padding: 18px;
  text-align: center;
  font-size: var(--fs-xs);
  color: var(--ink-3);
}
</style>
