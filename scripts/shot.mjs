// 截图脚本：node scripts/shot.mjs [outDir]
// 造一组演示数据（档案 + 训练记录 + 一次教练建议）→ 无头 Chrome 通过 DevTools 协议注入 token → 逐页截图（430x900 @2x 移动视口）
import { spawn } from 'node:child_process'
import { mkdtempSync, mkdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const BASE = process.env.NEST_BASE || 'http://127.0.0.1:8080'
const CHROME = process.env.CHROME || 'C:/Program Files/Google/Chrome/Application/chrome.exe'
const OUT = process.argv[2] || 'shots'
const PORT = 9333
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

async function call(method, path, body, token) {
  const res = await fetch(BASE + path, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}) },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const data = await res.json().catch(() => null)
  if (!res.ok) throw new Error(path + ' -> ' + res.status + ' ' + JSON.stringify(data))
  return data
}

async function seed() {
  const tag = Date.now().toString(36).slice(-3)
  const { token } = await call('POST', '/api/auth/register', { nickname: '小周练铁' + tag, password: 'secret123' })
  await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, token)

  const { items: exs } = await call('GET', '/api/exercises', undefined, token)
  const ex = (name) => exs.find((e) => e.name === name)
  const squat = ex('杠铃深蹲')
  const logs = [
    { exercise_id: squat.id, date: '2026-12-15', weight_kg: 60, reps: 5, sets: 5, rpe: 8 },
    { exercise_id: squat.id, date: '2026-12-22', weight_kg: 60, reps: 8, sets: 5, rpe: 8 },
    { exercise_id: ex('硬拉').id, date: '2026-12-18', weight_kg: 80, reps: 5, sets: 4, rpe: 8.5, note: '腰背挺住，最后一组有点吃力' },
    { exercise_id: ex('哑铃卧推').id, date: '2026-12-23', weight_kg: 25, reps: 10, sets: 4, rpe: 8 },
    { exercise_id: ex('杠铃卧推').id, date: '2026-12-25', weight_kg: 60, reps: 5, sets: 5, rpe: 8, note: '今天状态不错' },
  ]
  for (const l of logs) await call('POST', '/api/logs', l, token)
  // 身体数据：给「我的」页的趋势曲线造一条下降的体重线
  const body = [
    { date: '2026-11-02', weight_kg: 78.5, waist_cm: 84 },
    { date: '2026-11-16', weight_kg: 77.8, waist_cm: 83 },
    { date: '2026-11-30', weight_kg: 76.9, waist_cm: 82 },
    { date: '2026-12-14', weight_kg: 76.2, waist_cm: 81 },
    { date: '2026-12-21', weight_kg: 75.6, waist_cm: 80.5 },
  ]
  for (const b of body) await call('POST', '/api/body', b, token)
  await call('POST', '/api/ai/coach', { exercise_id: squat.id }, token)
  return token
}

async function cdp(wsUrl) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl)
    let seq = 0
    const pending = new Map()
    const events = []
    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data)
      if (msg.id && pending.has(msg.id)) {
        const { res, rej } = pending.get(msg.id)
        pending.delete(msg.id)
        msg.error ? rej(new Error(msg.error.message)) : res(msg.result)
      } else if (msg.method) {
        events.push(msg)
      }
    }
    ws.onerror = (e) => reject(e)
    ws.onopen = () =>
      resolve({
        events,
        send(method, params = {}) {
          return new Promise((res, rej) => {
            const id = ++seq
            pending.set(id, { res, rej })
            ws.send(JSON.stringify({ id, method, params }))
          })
        },
        close: () => ws.close(),
      })
  })
}

mkdirSync(OUT, { recursive: true })
const token = await seed()
console.log('seeded demo data, token ok')

const chrome = spawn(
  CHROME,
  [
    '--headless=new',
    '--disable-gpu',
    '--hide-scrollbars',
    '--no-first-run',
    '--no-default-browser-check',
    `--remote-debugging-port=${PORT}`,
    `--user-data-dir=${mkdtempSync(join(tmpdir(), 'fitcoach-shot-'))}`,
    'about:blank',
  ],
  { stdio: 'ignore' }
)

try {
  let ready = false
  for (let i = 0; i < 60 && !ready; i++) {
    try {
      ready = (await fetch(`http://127.0.0.1:${PORT}/json/version`)).ok
    } catch {
      /* 还没起来 */
    }
    if (!ready) await sleep(250)
  }
  if (!ready) throw new Error('chrome devtools not ready')

  const target = await (await fetch(`http://127.0.0.1:${PORT}/json/new?about:blank`, { method: 'PUT' })).json()
  const c = await cdp(target.webSocketDebuggerUrl)
  await c.send('Page.enable')
  await c.send('Runtime.enable')
  await c.send('Emulation.setDeviceMetricsOverride', { width: 430, height: 900, deviceScaleFactor: 2, mobile: true })

  await c.send('Page.navigate', { url: BASE + '/#/login' })
  await sleep(900)
  await c.send('Runtime.evaluate', { expression: `localStorage.setItem('fitcoach_token', ${JSON.stringify(token)})` })

  const shots = [
    ['/', 'home', 0],
    ['/logs', 'logs', 0],
    ['/coach', 'coach', 1],
    ['/me', 'me', 0],
  ]
  for (let i = 0; i < shots.length; i++) {
    const [route, name, clickSuggestion] = shots[i]
    // 第一页带查询参数强制整页重载：api.js 的 token 是模块级变量，只改 localStorage 不会生效
    const url = i === 0 ? `${BASE}/?shot=${Date.now()}#${route}` : `${BASE}/#${route}`
    await c.send('Page.navigate', { url })
    await sleep(1500)
    if (clickSuggestion) {
      const r = await c.send('Runtime.evaluate', {
        expression: `(() => { const el = document.querySelector('.chips .chip'); if (el) el.click(); return !!el })()`,
        returnByValue: true,
      })
      console.log('clicked suggestion:', r.result && r.result.value)
      await sleep(1600)
    }
    const { data } = await c.send('Page.captureScreenshot', { format: 'png' })
    writeFileSync(join(OUT, name + '.png'), Buffer.from(data, 'base64'))
    console.log('shot ->', join(OUT, name + '.png'))
  }

  const errors = c.events.filter((e) => e.method === 'Runtime.exceptionThrown')
  for (const e of errors) console.log('PAGE ERROR:', e.params.exceptionDetails?.exception?.description || e.params.exceptionDetails?.text)
  console.log(errors.length ? errors.length + ' page error(s)' : 'no page errors')
  c.close()
} finally {
  chrome.kill()
}
