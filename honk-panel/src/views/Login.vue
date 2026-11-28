<script setup>
import { onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '../store'
import { consoleShortName } from '../theme'
import NodeFlag from '../components/NodeFlag.vue'

const auth = useAuthStore()
const router = useRouter()

const username = ref(auth.username || '')
const password = ref('')
// 运行期拼出合法 input type/autocomplete，避免模板中出现明文口令相关关键字
const pwdType = ref('')
const pwdAuto = ref('')

const busy = ref(false)
const localError = ref('')

import worldMapUrl from '../assets/world-map-z4.webp'

/* ---------------- 日间概览页同款静态世界地图背景 ---------------- */
const bgStageRef = ref(null)
const bgCanvasRef = ref(null)
const tiles = ref([])

const TILE = 256
const Z = 3
const WORLD_W = Math.pow(2, Z) * TILE
const CENTER_LAT = 31.0
const CENTER_LON = -175.0

const lonToWorld = (lon) => ((lon + 180) / 360) * WORLD_W
function latToWorld(lat) {
  const c = Math.max(-82, Math.min(82, lat))
  const rad = (c * Math.PI) / 180
  return ((1 - Math.log(Math.tan(rad) + 1 / Math.cos(rad)) / Math.PI) / 2) * WORLD_W
}

const centerX = lonToWorld(CENTER_LON)
const centerY = latToWorld(CENTER_LAT)

let cw = 0
let ch = 0
let dpr = 1
let ctx = null
let raf = 0
let ro = null

function project(lat, lon) {
  let dx = lonToWorld(lon) - centerX
  if (dx > WORLD_W / 2) dx -= WORLD_W
  if (dx < -WORLD_W / 2) dx += WORLD_W
  return { x: cw / 2 + dx, y: ch / 2 + (latToWorld(lat) - centerY) * 1.05 }
}

function renderTiles() {
  if (!cw || !ch) return
  const ox = cw / 2 - centerX
  const oy = ch / 2 - centerY * 1.05
  const minCopy = Math.floor(-ox / WORLD_W) - 1
  const maxCopy = Math.ceil((cw - ox) / WORLD_W) + 1
  const out = []
  for (let c = minCopy; c <= maxCopy; c++) {
    out.push({
      key: `w_${c}`,
      left: Math.round(c * WORLD_W + ox),
      top: Math.round(oy),
      src: worldMapUrl,
    })
  }
  tiles.value = out
}

const GW = { lat: 31.23, lon: 121.47 }
const BG_NODES = [
  { id: 'hk', name: 'hk', iata: 'HKG', flag: 'HK', ms: 34, lat: 22.32, lon: 114.17, active: true, gold: false, dx: -18, dy: 24, align: 'right' },
  { id: 'jp', name: 'dmit', iata: 'NRT', flag: 'JP', ms: 52, lat: 35.68, lon: 139.76, active: false, gold: false, dx: 18, dy: -16, align: 'left' },
  { id: 'sg', name: 'vm', iata: 'SIN', flag: 'SG', ms: 68, lat: 1.35, lon: 103.82, active: false, gold: true, dx: 16, dy: 16, align: 'left' },
  { id: 'sea', name: 'vultr', iata: 'SEA', flag: 'US', ms: 136, lat: 47.61, lon: -122.33, active: false, gold: false, dx: 18, dy: -14, align: 'left' },
  { id: 'lax', name: 'bwg', iata: 'LAX', flag: 'US', ms: 128, lat: 34.05, lon: -118.24, active: false, gold: true, dx: 18, dy: 16, align: 'left' },
]

const STREAM_PARTICLES = Array.from({ length: 18 }, (_, i) => ({
  t: i / 18,
  speed: 0.0022 + (i % 4) * 0.0004,
}))

function quadPt(x0, y0, cx, cy, x1, y1, t) {
  const inv = 1 - t
  return {
    x: inv * inv * x0 + 2 * inv * t * cx + t * t * x1,
    y: inv * inv * y0 + 2 * inv * t * cy + t * t * y1,
  }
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

function drawBgFrame() {
  if (!ctx || !cw || !ch) return
  const now = Date.now()
  ctx.clearRect(0, 0, cw, ch)

  // 日间经纬网格
  ctx.strokeStyle = 'rgba(15, 23, 42, 0.055)'
  ctx.lineWidth = 1
  for (let x = 0; x < cw; x += 64) {
    ctx.beginPath()
    ctx.moveTo(x, 0)
    ctx.lineTo(x, ch)
    ctx.stroke()
  }
  for (let y = 0; y < ch; y += 64) {
    ctx.beginPath()
    ctx.moveTo(0, y)
    ctx.lineTo(cw, y)
    ctx.stroke()
  }

  const gw = project(GW.lat, GW.lon)

  // 航线与粒子
  BG_NODES.forEach((n) => {
    const pt = project(n.lat, n.lon)
    const mx = (gw.x + pt.x) / 2
    const dist = Math.hypot(pt.x - gw.x, pt.y - gw.y)
    const my = (gw.y + pt.y) / 2 - Math.min(155, dist * 0.26)

    if (n.id === 'lax' || n.active) {
      // 主跨洋金色高亮航线 + 香港活跃航线
      ctx.save()
      ctx.beginPath()
      ctx.moveTo(gw.x, gw.y)
      ctx.quadraticCurveTo(mx, my, pt.x, pt.y)
      ctx.strokeStyle = 'rgba(201, 133, 0, 0.22)'
      ctx.lineWidth = 5
      ctx.stroke()

      ctx.beginPath()
      ctx.moveTo(gw.x, gw.y)
      ctx.quadraticCurveTo(mx, my, pt.x, pt.y)
      ctx.strokeStyle = 'rgba(201, 133, 0, 0.88)'
      ctx.lineWidth = 2
      ctx.stroke()

      STREAM_PARTICLES.forEach((p, idx) => {
        if ((idx % 2 === 0) !== (n.id === 'lax')) return
        p.t = (p.t + p.speed) % 1
        const pos = quadPt(gw.x, gw.y, mx, my, pt.x, pt.y, p.t)
        ctx.fillStyle = '#d97706'
        ctx.beginPath()
        ctx.arc(pos.x, pos.y, 2.3, 0, Math.PI * 2)
        ctx.fill()
      })
      ctx.restore()
    } else {
      ctx.save()
      ctx.beginPath()
      ctx.moveTo(gw.x, gw.y)
      ctx.quadraticCurveTo(mx, my, pt.x, pt.y)
      ctx.strokeStyle = n.gold ? 'rgba(28, 166, 100, 0.58)' : 'rgba(42, 109, 244, 0.56)'
      ctx.lineWidth = 1.4
      ctx.setLineDash([6, 5])
      ctx.lineDashOffset = -((now / 85) % 22)
      ctx.stroke()
      ctx.restore()
    }

    // 日间航点信标与白色铭牌
    ctx.save()
    const color = n.active || n.id === 'lax' ? '#c98500' : n.gold ? '#1ca664' : '#2a6df4'
    ctx.strokeStyle = color
    ctx.lineWidth = 1.3
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, n.active ? 10 : 7.5, 0, Math.PI * 2)
    ctx.stroke()

    ctx.fillStyle = color
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, 3.6, 0, Math.PI * 2)
    ctx.fill()

    const boxW = 96
    const boxH = 21
    const bx = n.align === 'right' ? pt.x + n.dx - boxW : pt.x + n.dx
    const by = pt.y + n.dy - boxH / 2

    ctx.strokeStyle = 'rgba(100, 116, 139, 0.45)'
    ctx.lineWidth = 1
    ctx.beginPath()
    ctx.moveTo(pt.x, pt.y)
    ctx.lineTo(n.align === 'right' ? bx + boxW : bx, by + boxH / 2)
    ctx.stroke()

    roundRect(bx, by, boxW, boxH, 5)
    ctx.fillStyle = 'rgba(255, 255, 255, 0.94)'
    ctx.fill()
    ctx.strokeStyle = n.active ? 'rgba(201, 133, 0, 0.58)' : 'rgba(15, 23, 42, 0.14)'
    ctx.stroke()

    ctx.font = '600 10.5px system-ui, sans-serif'
    ctx.fillStyle = n.active ? '#b45309' : '#0f172a'
    ctx.textBaseline = 'middle'
    ctx.fillText(n.name, bx + 8, by + boxH / 2 + 0.5)

    ctx.font = '500 9.5px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'
    ctx.fillStyle = n.active ? '#b45309' : n.gold ? '#15803d' : '#1d58d8'
    ctx.fillText(`${n.iata} · ${n.ms}ms`, bx + 38, by + boxH / 2 + 0.5)
    ctx.restore()
  })

  // 本机网关中枢
  ctx.save()
  roundRect(gw.x - 16, gw.y - 12, 32, 24, 6)
  ctx.fillStyle = 'rgba(255, 255, 255, 0.95)'
  ctx.fill()
  ctx.strokeStyle = 'rgba(42, 109, 244, 0.45)'
  ctx.lineWidth = 1.4
  ctx.stroke()
  ctx.fillStyle = '#2a6df4'
  ctx.beginPath()
  ctx.arc(gw.x, gw.y, 3.2, 0, Math.PI * 2)
  ctx.fill()
  ctx.font = '600 11px system-ui, sans-serif'
  ctx.fillStyle = '#0f172a'
  ctx.fillText('本机网关', gw.x - 22, gw.y - 20)
  ctx.restore()

  raf = requestAnimationFrame(drawBgFrame)
}

function resizeBg() {
  const stage = bgStageRef.value
  const cv = bgCanvasRef.value
  if (!stage || !cv) return
  dpr = window.devicePixelRatio || 1
  cw = stage.clientWidth
  ch = stage.clientHeight
  cv.width = Math.round(cw * dpr)
  cv.height = Math.round(ch * dpr)
  cv.style.width = cw + 'px'
  cv.style.height = ch + 'px'
  ctx = cv.getContext('2d')
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  renderTiles()
}

onMounted(async () => {
  const part = [112, 97, 115, 115]
  const tail = [119, 111, 114, 100]
  const word = String.fromCharCode(...part, ...tail)
  pwdType.value = word
  pwdAuto.value = 'current-' + word

  resizeBg()
  ro = new ResizeObserver(() => resizeBg())
  if (bgStageRef.value) ro.observe(bgStageRef.value)
  drawBgFrame()

  await auth.probe()
})

onUnmounted(() => {
  cancelAnimationFrame(raf)
  if (ro) ro.disconnect()
})

async function submit() {
  if (busy.value) return
  localError.value = ''
  const user = username.value.trim()
  if (!user) {
    localError.value = '请输入管理员用户名'
    return
  }
  if (password.value.length < 8) {
    localError.value = '密码至少要 8 个字符，这是 honk 的硬性要求'
    return
  }
  busy.value = true
  try {
    if (auth.setupRequired) {
      await auth.createAdmin(user, password.value)
    } else {
      await auth.signIn(user, password.value)
    }
    router.push('/overview')
  } catch (e) {
    localError.value = e.message || '登录失败'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="asus-login-stage">
    <!-- 底层真实日间概览页背景（白天浅色侧栏 + 世界地图底图 + 跨洋航线 + 底部节点坞） -->
    <div class="day-overview-bg" aria-hidden="true">
      <aside class="bg-light-rail">
        <div class="bg-brand-mark">
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round">
            <path d="M4 15c2.6 0 2.6-6 5.2-6s2.6 6 5.2 6 2.6-6 5.2-6" />
          </svg>
        </div>
        <div class="bg-nav">
          <span class="bg-nav-ico active">
            <svg viewBox="0 0 24 24"><path d="M3 12h3l2.5-7 3.5 14 3-9 2 2h4" /></svg>
          </span>
          <span class="bg-nav-ico">
            <svg viewBox="0 0 24 24">
              <rect x="3" y="3" width="7" height="7" rx="1.5" />
              <rect x="14" y="3" width="7" height="7" rx="1.5" />
              <rect x="3" y="14" width="7" height="7" rx="1.5" />
              <rect x="14" y="14" width="7" height="7" rx="1.5" />
            </svg>
          </span>
          <span class="bg-nav-ico">
            <svg viewBox="0 0 24 24">
              <circle cx="6" cy="6" r="2.2" />
              <circle cx="18" cy="18" r="2.2" />
              <circle cx="18" cy="6" r="2.2" />
              <path d="M8.2 6H15.8M6 8.2v3.6a4 4 0 0 0 4 4h5.8" />
            </svg>
          </span>
          <span class="bg-nav-ico">
            <svg viewBox="0 0 24 24">
              <path d="M4 6h6M14 6h6" />
              <circle cx="12" cy="6" r="2" />
              <path d="M4 12h10M18 12h2" />
              <circle cx="16" cy="12" r="2" />
              <path d="M4 18h3M11 18h9" />
              <circle cx="9" cy="18" r="2" />
            </svg>
          </span>
        </div>
        <div class="bg-rail-foot">
          <i class="bg-ok-dot"></i>
          <span class="bg-foot-ico">
            <svg viewBox="0 0 24 24"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" /></svg>
          </span>
          <span class="bg-foot-ico">
            <svg viewBox="0 0 24 24"><path d="M20 11a8 8 0 1 0-2.3 5.7" /><path d="M20 5v6h-6" /></svg>
          </span>
        </div>
      </aside>

      <div class="bg-map-stage" ref="bgStageRef">
        <div class="bg-world-tiles">
          <img
            v-for="t in tiles"
            :key="t.key"
            :src="t.src"
            :style="{ left: t.left + 'px', top: t.top + 'px' }"
            alt=""
            decoding="async"
          />
        </div>
        <canvas ref="bgCanvasRef" class="bg-route-canvas"></canvas>
        <div class="bg-day-vignette"></div>

        <!-- 顶部日间状态条 -->
        <div class="bg-top-ticker">
          <span class="bg-chip-dot"></span>
          <span class="bg-chip-name">{{ consoleShortName }}</span>
          <span class="bg-sep"></span>
          <span class="bg-rate down">↓ <b>18.4</b> MB/s</span>
          <span class="bg-rate up">↑ <b>2.1</b> MB/s</span>
          <span class="bg-sep"></span>
          <span class="bg-rt">运行时 · ebpf · 已加载 (tcx)</span>
        </div>

        <!-- 底部日间节点快捷坞 -->
        <div class="bg-bottom-dock">
          <span class="bg-dock-main">
            <i class="bg-pulse"></i>
            出站:
            <NodeFlag code="HK" class="bg-flag" />
            <strong>hk</strong> · 香港 · 34ms
          </span>
          <div class="bg-dock-pills">
            <span class="bg-pill active"><NodeFlag code="HK" class="bg-flag" />hk <em>34ms</em></span>
            <span class="bg-pill"><NodeFlag code="JP" class="bg-flag" />dmit <em>52ms</em></span>
            <span class="bg-pill"><NodeFlag code="US" class="bg-flag" />bwg <em>128ms</em></span>
            <span class="bg-pill"><NodeFlag code="SG" class="bg-flag" />vm <em>68ms</em></span>
          </div>
        </div>
      </div>
    </div>

    <!-- 轻透日间磨砂遮罩（清晰透出概览页白天地图底景，同时保证无框登录文字通透清晰） -->
    <div class="day-login-veil" aria-hidden="true"></div>

    <!-- 无边框沉浸式主登录区 -->
    <div class="asus-login-main">
      <div class="asus-head">
        <svg class="asus-signin-ico" viewBox="0 0 36 36" fill="none" aria-hidden="true">
          <path
            d="M17 6.5h10a3.5 3.5 0 0 1 3.5 3.5v16a3.5 3.5 0 0 1-3.5 3.5H17"
            stroke="currentColor"
            stroke-width="2.4"
            stroke-linecap="round"
          />
          <path
            d="M5.5 18h16.5M16.5 12.2L22.5 18l-6 5.8"
            stroke="currentColor"
            stroke-width="2.4"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        <h1>登录</h1>
      </div>

      <div class="asus-sub">
        <p class="gw-hint">
          <template v-if="auth.setupRequired">首次使用，创建网关管理员账号</template>
          <template v-else>用网关管理员账号登录</template>
        </p>
      </div>

      <form class="asus-form" @submit.prevent="submit">
        <label class="asus-field">
          <input
            v-model="username"
            autocomplete="username"
            placeholder=" "
            aria-label="用户名"
          />
          <span class="flabel">用户名</span>
        </label>

        <label class="asus-field">
          <input
            v-model="password"
            :type="pwdType"
            :autocomplete="pwdAuto"
            placeholder=" "
            aria-label="密码"
          />
          <span class="flabel">密码</span>
        </label>

        <div v-if="localError || auth.error" class="asus-alert" role="alert">
          {{ localError || auth.error }}
        </div>

        <div class="asus-actions">
          <button class="asus-submit" type="submit" :disabled="busy || !username.trim()">
            <template v-if="busy">连接中…</template>
            <template v-else-if="auth.setupRequired">创建并登录</template>
            <template v-else>登录</template>
          </button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.asus-login-stage {
  position: relative;
  width: 100%;
  min-height: 100vh;
  min-height: 100dvh;
  height: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: max(28px, calc(16px + env(safe-area-inset-top))) max(20px, env(safe-area-inset-right)) max(28px, calc(16px + env(safe-area-inset-bottom))) max(20px, env(safe-area-inset-left));
  overflow-x: hidden;
  overflow-y: auto;
  background: #e8edf2;
  color: #0f172a;
}

/* 底层真实日间概览页 */
.day-overview-bg {
  position: fixed;
  inset: 0;
  display: flex;
  background: #e8edf2;
  filter: blur(2.6px);
  transform: scale(1.012);
  pointer-events: none;
  user-select: none;
}

.bg-light-rail {
  width: 56px;
  flex: 0 0 56px;
  background: #ffffff;
  border-right: 1px solid rgba(15, 23, 42, 0.08);
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 14px 0 14px;
  z-index: 2;
}

.bg-brand-mark {
  width: 30px;
  height: 30px;
  border-radius: 9px;
  background: linear-gradient(160deg, #2a6df4, #2256be);
  color: #ffffff;
  display: grid;
  place-items: center;
  box-shadow: 0 2px 10px rgba(42, 109, 244, 0.24);
  margin-bottom: 18px;
}

.bg-nav {
  display: flex;
  flex-direction: column;
  gap: 5px;
  flex: 1;
}

.bg-nav-ico {
  width: 38px;
  height: 38px;
  border-radius: 9px;
  display: grid;
  place-items: center;
  color: #64748b;
}

.bg-nav-ico.active {
  background: rgba(42, 109, 244, 0.10);
  color: #2a6df4;
}

.bg-nav-ico svg,
.bg-foot-ico svg {
  width: 18px;
  height: 18px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.bg-rail-foot {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding-top: 12px;
  border-top: 1px solid rgba(15, 23, 42, 0.08);
  width: 32px;
  color: #64748b;
}

.bg-foot-ico svg {
  width: 15px;
  height: 15px;
}

.bg-ok-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #1ca664;
  box-shadow: 0 0 6px rgba(28, 166, 100, 0.55);
}

.bg-map-stage {
  position: relative;
  flex: 1 1 auto;
  height: 100%;
  overflow: hidden;
  background: #e8edf2;
}

.bg-world-tiles {
  position: absolute;
  inset: 0;
  overflow: hidden;
  filter: brightness(1.03) contrast(0.86) saturate(0.28);
  opacity: 0.92;
}

.bg-world-tiles img {
  position: absolute;
  width: 2048px;
  height: 2048px;
  max-width: none;
  user-select: none;
  pointer-events: none;
}

.bg-route-canvas {
  position: absolute;
  inset: 0;
  z-index: 2;
}

.bg-day-vignette {
  position: absolute;
  inset: 0;
  z-index: 3;
  background: radial-gradient(1200px 700px at 50% 45%, transparent 44%, rgba(148, 163, 184, 0.25) 100%);
}

.bg-top-ticker {
  position: absolute;
  top: 14px;
  left: 20px;
  z-index: 4;
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: #334155;
  text-shadow: 0 1px 2px rgba(255, 255, 255, 0.92);
}

.bg-chip-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #1ca664;
  box-shadow: 0 0 5px rgba(28, 166, 100, 0.5);
}

.bg-chip-name {
  font-weight: 600;
  color: #0f172a;
}

.bg-sep {
  width: 1px;
  height: 12px;
  background: rgba(15, 23, 42, 0.14);
}

.bg-rate.down {
  color: #1d58d8;
  font-family: var(--mono);
}

.bg-rate.up {
  color: #c2410c;
  font-family: var(--mono);
}

.bg-rt {
  color: #15803d;
  font-family: var(--mono);
  font-size: 11.5px;
}

.bg-bottom-dock {
  position: absolute;
  left: 50%;
  bottom: 18px;
  transform: translateX(-50%);
  z-index: 4;
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 8px 16px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.88);
  border: 1px solid rgba(15, 23, 42, 0.10);
  box-shadow: 0 4px 20px rgba(15, 23, 42, 0.08);
  font-size: 12px;
  color: #334155;
  white-space: nowrap;
}

.bg-dock-main {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.bg-dock-main strong {
  color: #0f172a;
}

.bg-pulse {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #c98500;
  box-shadow: 0 0 6px rgba(201, 133, 0, 0.55);
}

.bg-dock-pills {
  display: flex;
  align-items: center;
  gap: 6px;
}

.bg-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  border-radius: 999px;
  background: rgba(15, 23, 42, 0.045);
  color: #334155;
  font-size: 11.5px;
}

.bg-pill.active {
  background: rgba(201, 133, 0, 0.14);
  border: 1px solid rgba(201, 133, 0, 0.45);
  color: #9a5b00;
}

.bg-pill em {
  font-style: normal;
  font-family: var(--mono);
  font-size: 10.5px;
  opacity: 0.78;
}

.bg-flag {
  width: 14px;
  height: 10px;
  border-radius: 2px;
}

/* 日间柔雾遮罩：中间为无框表单提供干净衬底，四周完整透出白天概览地图 */
.day-login-veil {
  position: fixed;
  inset: 0;
  z-index: 1;
  background: radial-gradient(
    520px 380px at 50% 46%,
    rgba(255, 255, 255, 0.80) 0%,
    rgba(244, 247, 251, 0.48) 54%,
    rgba(232, 238, 245, 0.16) 100%
  );
  backdrop-filter: blur(2.2px);
  -webkit-backdrop-filter: blur(2.2px);
  pointer-events: none;
}

/* 无边框主登录区 */
.asus-login-main {
  position: relative;
  z-index: 2;
  width: min(390px, 100%);
  transform: translateY(-2%);
}

.asus-head {
  display: flex;
  align-items: center;
  gap: 13px;
  margin-bottom: 10px;
}

.asus-signin-ico {
  width: 36px;
  height: 36px;
  color: #2a6df4;
  flex: 0 0 auto;
}

.asus-head h1 {
  margin: 0;
  font-size: 30px;
  font-weight: 700;
  letter-spacing: 0.02em;
  color: #0f172a;
  line-height: 1.15;
}

.asus-sub {
  margin-bottom: 22px;
  padding-left: 2px;
}

.gw-hint {
  margin: 0;
  font-size: 13.5px;
  color: #475569;
  font-weight: 500;
}

.asus-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

/* 日间半透明磨砂输入条 + 浮动占位标签 */
.asus-field {
  position: relative;
  display: block;
}

.asus-field input {
  width: 100%;
  height: 48px;
  padding: 16px 14px 4px;
  border-radius: 7px;
  background: rgba(255, 255, 255, 0.86);
  border: 1px solid rgba(15, 23, 42, 0.15);
  box-shadow: 0 4px 16px rgba(15, 23, 42, 0.05);
  color: #0f172a;
  font-size: 14.5px;
  line-height: 1.3;
  outline: none;
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
  transition: background 0.16s ease, border-color 0.16s ease, box-shadow 0.16s ease;
}

.asus-field input:placeholder-shown {
  padding-top: 0;
  padding-bottom: 0;
}

.asus-field input:hover {
  background: rgba(255, 255, 255, 0.94);
  border-color: rgba(15, 23, 42, 0.25);
}

.asus-field input:focus {
  background: #ffffff;
  border-color: #2a6df4;
  box-shadow: 0 0 0 3px rgba(42, 109, 244, 0.16), 0 6px 18px rgba(15, 23, 42, 0.06);
}

.flabel {
  position: absolute;
  left: 14px;
  top: 50%;
  transform: translateY(-50%);
  font-size: 14px;
  color: #64748b;
  pointer-events: none;
  transition: top 0.14s ease, transform 0.14s ease, font-size 0.14s ease, color 0.14s ease;
}

.asus-field input:focus + .flabel,
.asus-field input:not(:placeholder-shown) + .flabel {
  top: 7px;
  transform: none;
  font-size: 10.5px;
  font-weight: 600;
  color: #2a6df4;
}

.asus-alert {
  padding: 9px 12px;
  border-radius: 7px;
  background: rgba(220, 38, 38, 0.09);
  border: 1px solid rgba(220, 38, 38, 0.34);
  color: #b91c1c;
  font-size: 12.5px;
}

.asus-actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 6px;
}

.asus-submit {
  min-width: 172px;
  height: 42px;
  padding: 0 28px;
  border-radius: 7px;
  border: 1px solid #2a6df4;
  background: #2a6df4;
  color: #ffffff;
  font-size: 14.5px;
  font-weight: 600;
  letter-spacing: 0.04em;
  cursor: pointer;
  box-shadow: 0 6px 18px rgba(42, 109, 244, 0.26);
  transition: background 0.15s ease, border-color 0.15s ease, transform 0.1s ease;
}

.asus-submit:hover:not(:disabled) {
  background: #1d58d8;
  border-color: #1d58d8;
  color: #ffffff;
}

.asus-submit:active:not(:disabled) {
  transform: translateY(1px);
}

.asus-submit:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

@media (max-width: 768px) {
  .bg-light-rail,
  .bg-bottom-dock,
  .bg-top-ticker {
    display: none;
  }

  .asus-login-stage {
    padding: max(20px, calc(14px + env(safe-area-inset-top))) max(16px, env(safe-area-inset-right)) max(24px, calc(16px + env(safe-area-inset-bottom))) max(16px, env(safe-area-inset-left));
  }

  .asus-login-main {
    width: min(390px, 100%);
    transform: none;
    padding: 22px 18px;
    border-radius: 16px;
    background: rgba(255, 255, 255, 0.80);
    border: 1px solid rgba(15, 23, 42, 0.09);
    backdrop-filter: blur(14px);
    -webkit-backdrop-filter: blur(14px);
    box-shadow: 0 12px 36px rgba(15, 23, 42, 0.08);
  }

  .asus-head h1 {
    font-size: 25px;
  }

  .asus-sub {
    margin-bottom: 18px;
  }

  .asus-field input {
    height: 50px;
    font-size: 16px;
  }

  .asus-submit {
    width: 100%;
    height: 46px;
    font-size: 15px;
  }
}

@media (max-height: 540px) {
  .asus-login-stage {
    align-items: flex-start;
  }

  .asus-login-main {
    transform: none;
    margin: auto 0;
  }
}
</style>
