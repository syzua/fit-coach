export const MUSCLES = [
  { key: 'chest', label: '胸' },
  { key: 'back', label: '背' },
  { key: 'legs', label: '腿' },
  { key: 'shoulders', label: '肩' },
  { key: 'arms', label: '手臂' },
  { key: 'core', label: '核心' },
]
export const MUSCLE_LABEL = Object.fromEntries(MUSCLES.map((m) => [m.key, m.label]))

export const GOALS = [
  { key: 'cut', label: '减脂' },
  { key: 'maintain', label: '维持' },
  { key: 'bulk', label: '增肌' },
]
export const ACTIVITY = [
  { key: 'sedentary', label: '久坐' },
  { key: 'light', label: '轻度活动' },
  { key: 'moderate', label: '中等活动' },
  { key: 'high', label: '高强度活动' },
]

export function todayStr() {
  const d = new Date()
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

export function fmtDate(s) {
  if (!s) return ''
  const parts = s.split('-')
  if (parts.length !== 3) return s
  return `${Number(parts[1])}月${Number(parts[2])}日`
}

export function num(v) {
  const n = Math.round(Number(v || 0) * 10) / 10
  return Number.isInteger(n) ? String(n) : n.toFixed(1)
}

export function actionLabel(a) {
  return { up: '加重', hold: '保持', deload: '减载', start: '开始' }[a] || a
}

export function goalLabel(g) {
  return { cut: '减脂', maintain: '维持', bulk: '增肌' }[g] || g || ''
}

export function activityLabel(a) {
  return { sedentary: '久坐', light: '轻度活动', moderate: '中等活动', high: '高强度活动' }[a] || a || ''
}

export function sourceText(s) {
  if (s === 'local') return '本地规则编排'
  if (s === 'local-fallback') return '本地兜底'
  return '模型 ' + (s || '')
}

// toolLabel 把工具名翻译成界面上的中文步骤名
export function toolLabel(name) {
  return (
    {
      recommend_next_load: '计算下次重量',
      calc_nutrition: '计算每日营养',
      get_training_history: '查询训练记录',
      search_knowledge_base: '检索健身知识库',
    }[name] || name
  )
}

export function clip(s, n) {
  const arr = Array.from(String(s || '').trim())
  return arr.length <= n ? arr.join('') : arr.slice(0, n).join('') + '…'
}
