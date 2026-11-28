// Tags verified against v2fly/domain-list-community and geoip data files; see SERVICE-SOURCES.md.
export const serviceGroups = [
  { key: 'media', drawerTitle: '全球主流流媒体（独立分流）', modalTitle: '流媒体服务' },
  { key: 'ai', drawerTitle: 'AI 智能服务（独立分流）', modalTitle: 'AI 智能服务' },
  { key: 'social', drawerTitle: '社交与即时通讯（独立分流）', modalTitle: '社交与即时通讯' },
  { key: 'dev', drawerTitle: '开发者与生产力（独立分流）', modalTitle: '开发者与生产力' },
]

export const granularServices = [
  // media (10)
  { key: 'disney', name: 'Disney+', shortName: 'Disney+', icon: '🏰', group: 'media', geosite: 'disney' },
  { key: 'netflix', name: 'Netflix', shortName: 'Netflix', icon: '🍿', group: 'media', geosite: 'netflix' },
  { key: 'youtube', name: 'YouTube', shortName: 'YouTube', icon: '▶️', group: 'media', geosite: 'youtube' },
  { key: 'spotify', name: 'Spotify', shortName: 'Spotify', icon: '🎵', group: 'media', geosite: 'spotify' },
  { key: 'tiktok', name: 'TikTok', shortName: 'TikTok', icon: '🎵', group: 'media', geosite: 'tiktok' },
  { key: 'bahamut', name: '巴哈姆特动画疯', shortName: '动画疯', icon: '📺', group: 'media', geosite: 'bahamut' },
  { key: 'hbo', name: 'HBO / Max', shortName: 'HBO', icon: '🎬', group: 'media', geosite: 'hbo' },
  { key: 'viu', name: 'Viu', shortName: 'Viu', icon: '💛', group: 'media', geosite: 'viu' },
  { key: 'tvb', name: 'myTV SUPER / TVB', shortName: 'TVB', icon: '📡', group: 'media', geosite: 'tvb' },
  { key: 'now', name: 'Now E / Now TV', shortName: 'Now TV', icon: '⚡', group: 'media', geosite: 'now' },
  // ai (6)
  { key: 'openai', name: 'OpenAI (ChatGPT)', shortName: 'ChatGPT', icon: '🤖', group: 'ai', geosite: 'openai' },
  { key: 'claude', name: 'Claude (Anthropic)', shortName: 'Claude', icon: '🧠', group: 'ai', geosite: 'anthropic' },
  { key: 'gemini', name: 'Google Gemini', shortName: 'Gemini', icon: '✨', group: 'ai', geosite: 'google-gemini' },
  { key: 'xai', name: 'Grok (xAI)', shortName: 'Grok', icon: '✖️', group: 'ai', geosite: 'xai' },
  { key: 'perplexity', name: 'Perplexity', shortName: 'Perplexity', icon: '🧭', group: 'ai', geosite: 'perplexity' },
  { key: 'cursor', name: 'Cursor', shortName: 'Cursor', icon: '⌨️', group: 'ai', geosite: 'cursor' },
  // social (8)
  { key: 'telegram', name: 'Telegram', shortName: 'Telegram', icon: '✈️', group: 'social', geosite: 'telegram', geoip: 'telegram' },
  { key: 'x', name: 'X (Twitter)', shortName: 'X', icon: '𝕏', group: 'social', geosite: 'x', geoip: 'twitter' },
  { key: 'discord', name: 'Discord', shortName: 'Discord', icon: '🎮', group: 'social', geosite: 'discord' },
  { key: 'whatsapp', name: 'WhatsApp', shortName: 'WhatsApp', icon: '💬', group: 'social', geosite: 'whatsapp' },
  { key: 'instagram', name: 'Instagram', shortName: 'Instagram', icon: '📷', group: 'social', geosite: 'instagram' },
  { key: 'facebook', name: 'Facebook', shortName: 'Facebook', icon: '📘', group: 'social', geosite: 'facebook' },
  { key: 'reddit', name: 'Reddit', shortName: 'Reddit', icon: '👽', group: 'social', geosite: 'reddit' },
  { key: 'line', name: 'LINE', shortName: 'LINE', icon: '🟢', group: 'social', geosite: 'line' },
  // dev (4)
  { key: 'github', name: 'GitHub', shortName: 'GitHub', icon: '🐙', group: 'dev', geosite: 'github' },
  { key: 'google', name: 'Google 服务', shortName: 'Google', icon: '🔍', group: 'dev', geosite: 'google' },
  { key: 'docker', name: 'Docker', shortName: 'Docker', icon: '🐳', group: 'dev', geosite: 'docker' },
  { key: 'huggingface', name: 'Hugging Face', shortName: 'Hugging Face', icon: '🤗', group: 'dev', geosite: 'huggingface' },
]

export const createServiceForm = () => Object.fromEntries([
  ...granularServices.map((s) => [s.key, 'none']), ['base', 'none'],
])

const MAC_RE = /^[\da-f]{2}(?::[\da-f]{2}){5}$/i
const IPV4_RE = /^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/

export function isValidMac(value) {
  return typeof value === 'string' && MAC_RE.test(value.trim())
}

export function isValidIp(value) {
  if (typeof value !== 'string') return false
  const s = value.trim()
  if (!s) return false
  if (IPV4_RE.test(s)) return true
  // Basic IPv6 validation (contains colons, valid hex groups, at most one ::)
  if (!s.includes(':') || !/^[0-9a-f:]+$/i.test(s)) return false
  const dbl = s.split('::')
  if (dbl.length > 2) return false
  const groups = s.split(':').filter((g) => g.length > 0)
  if (dbl.length === 1 && groups.length !== 8) return false
  if (dbl.length === 2 && groups.length > 7) return false
  return groups.every((g) => g.length <= 4)
}

export function normalizeDeviceTarget(targetOrId) {
  if (typeof targetOrId !== 'string') throw new Error('无效的设备标识')
  const raw = targetOrId.trim()
  if (raw.toLowerCase().startsWith('mac:')) {
    const mac = raw.slice(4).trim().toLowerCase()
    if (!isValidMac(mac)) throw new Error('无效的 MAC 地址')
    return { kind: 'mac', value: mac, id: `mac:${mac}`, exprPrefix: `mac('${mac}')` }
  }
  if (raw.toLowerCase().startsWith('ip:')) {
    const ip = raw.slice(3).trim().toLowerCase()
    if (!isValidIp(ip)) throw new Error('无效的 IP 地址')
    return { kind: 'ip', value: ip, id: `ip:${ip}`, exprPrefix: `sip('${ip}')` }
  }
  if (isValidMac(raw)) {
    const mac = raw.toLowerCase()
    return { kind: 'mac', value: mac, id: `mac:${mac}`, exprPrefix: `mac('${mac}')` }
  }
  if (isValidIp(raw)) {
    const ip = raw.toLowerCase()
    return { kind: 'ip', value: ip, id: `ip:${ip}`, exprPrefix: `sip('${ip}')` }
  }
  throw new Error('无效的 MAC 或 IP 地址')
}

export function deviceRuleId(parsed) {
  if (!parsed) return null
  if (parsed.mac) return `mac:${parsed.mac}`
  if (parsed.ip) return `ip:${parsed.ip}`
  return null
}

// Only the complete, supported grammar is editable through device controls.
// Extra predicates, negation, mixed domain+dip on one line and multiple MACs/IPs remain untouched in custom rules.
export function parseDeviceRule(expr) {
  if (typeof expr !== 'string') return null
  const match = expr.trim().match(
    /^(mac|sip)\(\s*(['"]?)([^'"(),\s]+)\2\s*\)(?:\s*&&\s*(domain|dip)\(([^()]+)\))?$/i
  )
  if (!match) return null
  const fn = match[1].toLowerCase()
  const rawAddr = match[3].trim().toLowerCase()
  if (fn === 'mac' && !isValidMac(rawAddr)) return null
  if (fn === 'sip' && !isValidIp(rawAddr)) return null

  const kind = match[4]?.toLowerCase()
  let tags = []
  let geoips = []
  if (kind) {
    const terms = match[5].split(',').map((s) => s.trim())
    if (!terms.length || terms.some((s) => !s)) return null
    if (kind === 'domain') {
      if (terms.some((s) => !/^geosite:[\w@.-]+$/.test(s))) return null
      tags = terms.map((s) => s.slice(8))
    } else if (kind === 'dip') {
      if (terms.some((s) => !/^geoip:[\w@.-]+$/.test(s))) return null
      geoips = terms.map((s) => s.slice(6))
    } else {
      return null
    }
  }

  return fn === 'mac'
    ? { mac: rawAddr, tags, geoips }
    : { ip: rawAddr, tags, geoips }
}

export function matchesScenario(expr, scenario) {
  if (/\b(?:mac|sip)\s*\(/i.test(expr)) return false
  const normalize = (s) => s.replace(/\s+/g, '')
  return scenario.exprs.some((e) => normalize(expr) === normalize(e))
}

export function splitDeviceRules(rules, targetOrId) {
  const target = normalizeDeviceTarget(targetOrId)
  return rules.flatMap((r) => {
    const d = parseDeviceRule(r.expr)
    if (deviceRuleId(d) !== target.id) return [{ ...r }]
    if (d.tags.length >= 2) {
      return d.tags.map((tag) => ({ ...r, expr: `${target.exprPrefix} && domain(geosite:${tag})` }))
    }
    if (d.geoips.length >= 2) {
      return d.geoips.map((tag) => ({ ...r, expr: `${target.exprPrefix} && dip(geoip:${tag})` }))
    }
    return [{ ...r }]
  })
}

export function updateDeviceService(rules, targetOrId, serviceKey, outbound) {
  const target = normalizeDeviceTarget(targetOrId)
  const svc = granularServices.find((s) => s.key === serviceKey)
  if (serviceKey !== 'base' && !svc) throw new Error('未知服务')
  let next = splitDeviceRules(rules, target.id)
  const isTarget = (r) => {
    const d = parseDeviceRule(r.expr)
    if (deviceRuleId(d) !== target.id) return false
    if (serviceKey === 'base') return !d.tags.length && !d.geoips.length
    return (
      (d.tags.length === 1 && d.tags[0] === svc.geosite) ||
      (Boolean(svc.geoip) && d.geoips.length === 1 && d.geoips[0] === svc.geoip)
    )
  }
  let index = next.findIndex(isTarget)
  const previous = index >= 0 ? next[index] : undefined
  next = next.filter((r) => !isTarget(r))
  if (outbound !== 'none') {
    if (index < 0) {
      index = next.findIndex((r) => deviceRuleId(parseDeviceRule(r.expr)) === target.id)
      if (index < 0) index = Math.min(3, next.length)
    }
    const must = previous?.must ?? true
    if (serviceKey === 'base') {
      next.splice(index, 0, {
        ...previous,
        expr: target.exprPrefix,
        outbound,
        must,
      })
    } else {
      const inserted = [
        {
          ...previous,
          expr: `${target.exprPrefix} && domain(geosite:${svc.geosite})`,
          outbound,
          must,
        },
      ]
      if (svc.geoip) {
        inserted.push({
          ...previous,
          expr: `${target.exprPrefix} && dip(geoip:${svc.geoip})`,
          outbound,
          must,
        })
      }
      next.splice(index, 0, ...inserted)
    }
  }
  // Move only this device's base rules, retaining the order of all service rules.
  const bases = next.filter((r) => {
    const d = parseDeviceRule(r.expr)
    return deviceRuleId(d) === target.id && !d.tags.length && !d.geoips.length
  })
  const lastService = next.findLastIndex((r) => {
    const d = parseDeviceRule(r.expr)
    return deviceRuleId(d) === target.id && (d.tags.length > 0 || d.geoips.length > 0)
  })
  if (lastService >= 0 && bases.some((r) => next.indexOf(r) < lastService)) {
    next = next.filter((r) => !bases.includes(r))
    const after = next.findLastIndex((r) => deviceRuleId(parseDeviceRule(r.expr)) === target.id) + 1
    next.splice(after, 0, ...bases)
  }
  return next
}

export async function waitForSave(result, waitOperation) {
  const id = result?.operation_id || result?.id
  if (!id) throw new Error('保存响应缺少 operation ID，无法确认生效')
  const op = await waitOperation(id)
  if (op?.status !== 'succeeded') throw new Error(op?.error?.message || `保存操作未成功（${op?.status || 'unknown'}）`)
  return op
}
