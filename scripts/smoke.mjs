// 接口冒烟测试：node scripts/smoke.mjs [baseUrl]
// 不依赖大模型 key（走本地教练模板）也能完整跑通。
const BASE = process.argv[2] || 'http://127.0.0.1:8080'

let failed = 0
function check(name, cond, extra) {
  if (cond) console.log('  ok  ' + name)
  else {
    failed++
    console.log('  FAIL ' + name + (extra !== undefined ? ' -> ' + JSON.stringify(extra).slice(0, 300) : ''))
  }
}

async function call(method, path, body, token) {
  const res = await fetch(BASE + path, {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  let data = null
  const text = await res.text()
  try { data = JSON.parse(text) } catch { data = text }
  return { status: res.status, data }
}

const tag = Date.now().toString(36).slice(-5)
const A = { nickname: '铁友' + tag, password: 'secret123' }
const B = { nickname: '路人' + tag, password: 'secret123' }

console.log('1. 健康检查与账号')
const hz = await call('GET', '/healthz')
check('healthz 带 kb_chunks', hz.status === 200 && hz.data.kb_chunks >= 20, hz.data)
const ra = await call('POST', '/api/auth/register', A)
check('注册成功', ra.status === 200 && ra.data.token, ra)
const ta = ra.data.token
const rb = await call('POST', '/api/auth/register', B)
const tb = rb.data.token
check('第二个用户注册', rb.status === 200 && !!tb, rb)
check('重名 409', (await call('POST', '/api/auth/register', A)).status === 409)
check('密码太短 400', (await call('POST', '/api/auth/register', { nickname: 'x' + tag, password: '123' })).status === 400)
check('错密码 401', (await call('POST', '/api/auth/login', { nickname: A.nickname, password: 'wrong-pass' })).status === 401)
check('未登录 401', (await call('GET', '/api/dashboard')).status === 401)
check('未登录访问 AI 401', (await call('POST', '/api/ai/ask', { question: '蛋白质吃多少' })).status === 401)

console.log('2. 身体档案与营养计算')
const p0 = await call('GET', '/api/profile', undefined, ta)
check('初始没有档案', p0.status === 200 && p0.data.profile === null && p0.data.nutrition === null, p0.data)
check('性别非法 400', (await call('PUT', '/api/profile', { sex: 'x', age: 25, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, ta)).status === 400)
check('年龄越界 400', (await call('PUT', '/api/profile', { sex: 'male', age: 5, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, ta)).status === 400)
check('目标非法 400', (await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 75, goal: 'lean', activity_level: 'moderate' }, ta)).status === 400)
const p1 = await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, ta)
check('保存档案', p1.status === 200 && p1.data.profile.height_cm === 178, p1)
check('BMR ≈ 1743', Math.abs(p1.data.nutrition.bmr - 1743) <= 1, p1.data.nutrition)
check('TDEE ≈ 2701', Math.abs(p1.data.nutrition.tdee - 2701) <= 1, p1.data.nutrition)
check('增肌热量 ≈ 3001', Math.abs(p1.data.nutrition.calories - 3001) <= 1, p1.data.nutrition)
check('蛋白 ≈ 135g', Math.abs(p1.data.nutrition.protein_g - 135) <= 1, p1.data.nutrition)
const p2 = await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 76, goal: 'cut', activity_level: 'moderate' }, ta)
check('再次保存是覆盖（减脂热量 = TDEE - 400）', p2.status === 200 && p2.data.profile.weight_kg === 76 && Math.abs(p2.data.nutrition.calories - Math.round(p2.data.nutrition.tdee - 400)) <= 1, p2.data.nutrition)
// 改回增肌档，后续教练结果按这个口径断言
await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, ta)

console.log('3. 动作库')
const exs = await call('GET', '/api/exercises', undefined, ta)
const exList = exs.data.items || []
check('动作库 >= 20 个', exs.status === 200 && exList.length >= 20, exList.length)
const find = (name) => exList.find((e) => e.name === name)
const squat = find('杠铃深蹲'), bench = find('杠铃卧推'), dumbbell = find('哑铃卧推')
check('包含 杠铃深蹲/杠铃卧推/哑铃卧推', !!(squat && bench && dumbbell), exList.map((e) => e.name))
check('按肌群过滤 legs', (await call('GET', '/api/exercises?muscle=legs', undefined, ta)).data.items.every((e) => e.muscle === 'legs'))

console.log('4. 训练记录')
check('动作不存在 400', (await call('POST', '/api/logs', { exercise_id: 99999, weight_kg: 60, reps: 5, sets: 5 }, ta)).status === 400)
check('未来日期 400', (await call('POST', '/api/logs', { exercise_id: squat.id, date: '2099-01-01', weight_kg: 60, reps: 5, sets: 5 }, ta)).status === 400)
check('次数为 0 的 400', (await call('POST', '/api/logs', { exercise_id: squat.id, weight_kg: 60, reps: 0, sets: 5 }, ta)).status === 400)
check('RPE 11 的 400', (await call('POST', '/api/logs', { exercise_id: squat.id, weight_kg: 60, reps: 5, sets: 5, rpe: 11 }, ta)).status === 400)

const l1 = await call('POST', '/api/logs', { exercise_id: squat.id, date: '2026-12-15', weight_kg: 60, reps: 5, sets: 5, rpe: 8 }, ta)
check('记录深蹲 12-15 60kg×5×5', l1.status === 200 && l1.data.item.volume_kg === 1500 && l1.data.item.exercise === '杠铃深蹲', l1)
const l2 = await call('POST', '/api/logs', { exercise_id: squat.id, date: '2026-12-22', weight_kg: 60, reps: 8, sets: 5, rpe: 8 }, ta)
check('记录深蹲 12-22 60kg×8×5', l2.status === 200 && l2.data.item.volume_kg === 2400, l2)
const l3 = await call('POST', '/api/logs', { exercise_id: bench.id, weight_kg: 60, reps: 5, sets: 5, rpe: 8, note: '今天状态不错' }, ta)
check('记录卧推（不传日期=今天）', l3.status === 200 && l3.data.item.note === '今天状态不错' && l3.data.streak === 1, l3)
check('同日 .0 千克不四舍五入错', l3.data.item.weight_kg === 60, l3.data.item)
check('B 看不到 A 的记录', (await call('GET', '/api/logs', undefined, tb)).data.items.length === 0)
const ll = await call('GET', `/api/logs?exercise_id=${squat.id}`, undefined, ta)
check('按动作过滤得到 2 条且按日期倒序', ll.data.items.length === 2 && ll.data.items[0].date === '2026-12-22', ll.data.items.map((x) => x.date))
const ldel = await call('DELETE', '/api/logs/' + l3.data.item.id, undefined, ta)
check('删除自己的记录', ldel.status === 200, ldel)
check('重复删除 404', (await call('DELETE', '/api/logs/' + l3.data.item.id, undefined, ta)).status === 404)
check('删别人的记录 404', (await call('DELETE', '/api/logs/' + l1.data.item.id, undefined, tb)).status === 404)
// 删掉今天那条再补一条，后面 dashboard 的周统计用
const l3b = await call('POST', '/api/logs', { exercise_id: bench.id, weight_kg: 60, reps: 5, sets: 5, rpe: 8 }, ta)

console.log('5. Dashboard 聚合')
const d1 = await call('GET', '/api/dashboard', undefined, ta)
const st = d1.data.stats
check('dashboard 200 且 profile_complete', d1.status === 200 && d1.data.profile_complete === true, d1.status)
check('本周训练天数 = 2（12-22 与今天）', st.week_workouts === 2, st)
check('本周组数 = 10、总容量 = 3900', st.week_sets === 10 && st.week_volume_kg === 3900, st)
check('总记录数 3、连续天数 1', st.total_logs === 3 && st.streak === 1, st)
check('recent_logs 3 条', d1.data.recent_logs.length === 3, d1.data.recent_logs.length)
const trSquat = d1.data.exercises_tracked.find((x) => x.exercise === '杠铃深蹲')
check('ex_by_exercise 聚合深蹲 2 次训练、最近 60kg×8×5', !!trSquat && trSquat.sessions === 2 && trSquat.last_reps === 8 && trSquat.last_sets === 5, trSquat)
check('还没生成过建议 latest_advice 为 null', d1.data.latest_advice === null, d1.data.latest_advice)
check('营养目标随 dashboard 返回', d1.data.nutrition && Math.abs(d1.data.nutrition.calories - 3001) <= 1, d1.data.nutrition)

console.log('6. AI 教练：下次重量 + 饮食建议')
const c0 = await call('POST', '/api/ai/coach', {}, tb)
check('没填档案的人被拦下 400', c0.status === 400 && /我的/.test(c0.data.error || ''), c0)
const cNone = await call('POST', '/api/ai/coach', {}, ta)
const cSquat = await call('POST', '/api/ai/coach', { exercise_id: squat.id }, ta)
check('深蹲建议 200', cSquat.status === 200, cSquat)
check('动作信息正确', cSquat.data.exercise.name === '杠铃深蹲' && cSquat.data.exercise.muscle === 'legs', cSquat.data.exercise)
check('历史两节课', cSquat.data.history.length === 2 && cSquat.data.history[1].reps === 8, cSquat.data.history)
check('规则：次数到 8 且 RPE 8 → 下肢加重 5kg 到 65，组数 5，次数回落到 5', cSquat.data.next.action === 'up' && cSquat.data.next.weight_kg === 65 && cSquat.data.next.sets === 5 && cSquat.data.next.reps === 5, cSquat.data.next)
check('理由里带渐进超负荷', /渐进超负荷|加重/.test(cSquat.data.next.reason || ''), cSquat.data.next.reason)
check('营养结果随建议返回', Math.abs(cSquat.data.nutrition.calories - 3001) <= 1 && Math.abs(cSquat.data.nutrition.protein_g - 135) <= 1, cSquat.data.nutrition)
check('建议文本非空且引用数字一致', cSquat.data.advice.includes('65 kg') && cSquat.data.advice.includes('3001'), cSquat.data.advice)
check('建议带知识库引用', Array.isArray(cSquat.data.citations) && cSquat.data.citations.length >= 1, cSquat.data.citations)
check('未配 key 时 source = local', cSquat.data.source === 'local', cSquat.data.source)
const cDefault = await call('POST', '/api/ai/coach', undefined, ta)
check('不传 exercise_id 时默认取最近练的动作（卧推）', cDefault.status === 200 && cDefault.data.exercise.name === '杠铃卧推', cDefault.data.exercise)

const d2 = await call('GET', '/api/dashboard', undefined, ta)
check('dashboard 带出最近一次建议', !!d2.data.latest_advice && d2.data.latest_advice.next && d2.data.latest_advice.next.weight_kg === 60 && d2.data.latest_advice.exercise.name === '杠铃卧推', d2.data.latest_advice)
const cBody = await call('POST', '/api/ai/coach', { exercise_id: squat.id + '' }, ta)
check('exercise_id 类型不对 400', cBody.status === 400, cBody.status)

console.log('7. RAG 知识库问答')
const ask1 = await call('POST', '/api/ai/ask', { question: '减脂期每天蛋白质吃多少' }, ta)
check('问答 200', ask1.status === 200 && ask1.data.answer.length > 4, ask1)
check('命中蛋白质/减脂相关文档', ask1.data.citations.length >= 1 && /蛋白质|减脂/.test(ask1.data.citations[0].doc), ask1.data.citations.map((c) => [c.doc, c.heading, c.score]))
check('回答里带出处', /蛋白质|减脂/.test(ask1.data.answer), ask1.data.answer)
check('引用分数是数字', typeof ask1.data.citations[0].score === 'number', ask1.data.citations[0])
const ask2 = await call('POST', '/api/ai/ask', { question: '深蹲重量上不去怎么办' }, ta)
check('平台期问题 top3 命中训练重量/平台期/渐进超负荷相关文档', ask2.status === 200 && ask2.data.citations.some((c) => /平台期|渐进超负荷|训练重量|减载/.test(c.doc)), ask2.data.citations.map((c) => c.doc))
const ask3 = await call('POST', '/api/ai/ask', { question: '今天股市涨了吗' }, ta)
check('无关问题拒答且不引用', ask3.status === 200 && ask3.data.citations.length === 0 && /没有找到/.test(ask3.data.answer), ask3.data)
const ask4 = await call('POST', '/api/ai/ask', { question: '红烧肉怎么做才好吃' }, ta)
check('边界负样本（带「怎么做」）同样拒答', ask4.status === 200 && ask4.data.citations.length === 0 && /没有找到/.test(ask4.data.answer), ask4.data)
check('问题太短 400', (await call('POST', '/api/ai/ask', { question: '?' }, ta)).status === 400)
check('问题过长 400', (await call('POST', '/api/ai/ask', { question: '啊'.repeat(201) }, ta)).status === 400)

console.log('8. FitDay 导入适配')
const imp = await call('POST', '/api/import/fitday', {
  records: [
    { date: '2026-12-10', exercise: '杠铃卧推', weight_kg: 55, reps: 8, sets: 4, rpe: 8 },
    { date: '2026-12-12', exercise: '哑铃卧推', weight_kg: 20, reps: 10, sets: 4 },
    { date: '2026-12-12', exercise: '史密斯机推举', weight_kg: 40, reps: 8, sets: 4 },
    { date: '2099-01-01', exercise: '杠铃卧推', weight_kg: 55, reps: 8, sets: 4 },
    { date: '2026-12-12', exercise: '杠铃卧推', weight_kg: 55, reps: 0, sets: 4 },
  ],
}, ta)
check('导入 2 条、跳过 3 条', imp.status === 200 && imp.data.imported === 2 && imp.data.skipped === 3, imp)
check('未知动作名被单独列出', imp.data.unknown_exercises.includes('史密斯机推举'), imp.data.unknown_exercises)
check('空 records 400', (await call('POST', '/api/import/fitday', { records: [] }, ta)).status === 400)
const d3 = await call('GET', '/api/dashboard', undefined, ta)
check('导入后总记录 5 条、覆盖 3 个动作', d3.data.stats.total_logs === 5 && d3.data.exercises_tracked.length === 3, [d3.data.stats.total_logs, d3.data.exercises_tracked.length])

console.log('9. 身体数据趋势（体重 / 围度）')
check('体重非法 400', (await call('POST', '/api/body', { weight_kg: 10 }, ta)).status === 400)
check('体重缺省 400', (await call('POST', '/api/body', { waist_cm: 80 }, ta)).status === 400)
check('围度越界 400', (await call('POST', '/api/body', { weight_kg: 75, waist_cm: 500 }, ta)).status === 400)
check('未来日期 400', (await call('POST', '/api/body', { date: '2099-01-01', weight_kg: 75 }, ta)).status === 400)
const bm1 = await call('POST', '/api/body', { date: '2026-12-01', weight_kg: 77.5, waist_cm: 82 }, ta)
check('记录 12-01 体重 77.5 腰围 82', bm1.status === 200 && bm1.data.item.weight_kg === 77.5 && bm1.data.item.waist_cm === 82 && bm1.data.updated === false, bm1)
const bm2 = await call('POST', '/api/body', { date: '2026-12-15', weight_kg: 76.2 }, ta)
check('记录 12-15 体重 76.2', bm2.status === 200 && bm2.data.item.weight_kg === 76.2, bm2)
const bm3 = await call('POST', '/api/body', { date: '2026-12-01', weight_kg: 77.0 }, ta)
check('同日重复记录是覆盖（updated=true）', bm3.status === 200 && bm3.data.updated === true && bm3.data.item.weight_kg === 77, bm3)
const bl = await call('GET', '/api/body', undefined, ta)
check('身体数据按日期升序返回 2 条', bl.status === 200 && bl.data.items.length === 2 && bl.data.items[0].date === '2026-12-01' && bl.data.items[1].date === '2026-12-15', bl.data.items.map((x) => x.date))
check('B 看不到 A 的身体数据', (await call('GET', '/api/body', undefined, tb)).data.items.length === 0)
check('删别人的身体记录 404', (await call('DELETE', '/api/body/' + bm1.data.item.id, undefined, tb)).status === 404)
const bdel = await call('DELETE', '/api/body/' + bm2.data.item.id, undefined, ta)
check('删除自己的身体记录', bdel.status === 200, bdel)
const bl2 = await call('GET', '/api/body', undefined, ta)
check('删除后剩 1 条', bl2.data.items.length === 1, bl2.data.items.length)
// 记录最新体重会同步到档案
const bmSync = await call('POST', '/api/body', { date: '2026-12-20', weight_kg: 74.5 }, ta)
check('记录新体重后档案体重同步为 74.5', bmSync.status === 200 && (await call('GET', '/api/profile', undefined, ta)).data.profile.weight_kg === 74.5, bmSync)
// 把档案体重改回 75，避免影响后面智能体的营养断言（保持 75kg 的 3001 kcal 口径）
await call('PUT', '/api/profile', { sex: 'male', age: 25, height_cm: 178, weight_kg: 75, goal: 'bulk', activity_level: 'moderate' }, ta)

console.log('10. AI 智能体（工具编排 + 流式输出）')
check('未登录访问智能体 401', (await call('POST', '/api/ai/agent', { message: '蛋白质吃多少' })).status === 401)
check('message 太短 400', (await call('POST', '/api/ai/agent', { message: '?' }, ta)).status === 400)
check('message 缺失 400', (await call('POST', '/api/ai/agent', { foo: 'bar' }, ta)).status === 400)

const ag1 = await call('POST', '/api/ai/agent', { message: '我深蹲 60kg 做了 8 次，下次该练多少，今天怎么吃？' }, ta)
check('agent 200 且答案非空', ag1.status === 200 && ag1.data.answer.length > 10, ag1)
const agTools = (ag1.data.steps || []).map((s) => s.tool)
check('按需调用了 推荐重量 / 算营养 / 查知识库 三个工具', ['recommend_next_load', 'calc_nutrition', 'search_knowledge_base'].every((t) => agTools.includes(t)), agTools)
const stepNext = (ag1.data.steps || []).find((s) => s.tool === 'recommend_next_load')
check('从整句里解析出 杠铃深蹲 并给出 65 kg', !!stepNext && /杠铃深蹲/.test(stepNext.summary) && /65 kg/.test(stepNext.summary) && stepNext.args.exercise.includes('深蹲'), stepNext)
check('营养步骤给出 3001 kcal / 135 g', (ag1.data.steps || []).some((s) => s.tool === 'calc_nutrition' && /3001 kcal/.test(s.summary) && /135 g/.test(s.summary)), (ag1.data.steps || []).map((s) => s.summary))
check('答案同时包含「下次怎么练」与「今天怎么吃」', /下次怎么练/.test(ag1.data.answer) && /今天怎么吃/.test(ag1.data.answer) && ag1.data.answer.includes('65 kg'), ag1.data.answer)
check('答案带知识库引用依据', (ag1.data.citations || []).length >= 1 && /依据/.test(ag1.data.answer), { cites: ag1.data.citations && ag1.data.citations.length, answer: ag1.data.answer })
check('未配 key 时 source = local、rounds = 1', ag1.data.source === 'local' && ag1.data.rounds === 1, [ag1.data.source, ag1.data.rounds])

const ag2 = await call('POST', '/api/ai/agent', { message: '减脂期每天蛋白质吃多少？' }, ta)
check('纯知识问题只调检索工具', ag2.status === 200 && ag2.data.steps.length === 1 && ag2.data.steps[0].tool === 'search_knowledge_base', ag2.data.steps)
check('回答命中蛋白质/减脂文档并带编号', ag2.data.citations.length >= 1 && /蛋白质|减脂/.test(ag2.data.citations[0].doc) && /(^|\n)1\.\s/.test(ag2.data.answer), { ans: ag2.data.answer, doc: ag2.data.citations[0] && ag2.data.citations[0].doc })

const ag3 = await call('POST', '/api/ai/agent', { message: '今天股市涨了吗' }, ta)
check('无关问题拒答、无引用', ag3.status === 200 && ag3.data.citations.length === 0 && /没有找到/.test(ag3.data.answer), ag3.data)

// 多轮会话：带 history 的追问，应被正常接受（本地模式下 history 并入上下文参与关键词判断）
const agH = await call('POST', '/api/ai/agent', {
  message: '那再给我加点碳水',
  history: [
    { role: 'user', content: '我今天该吃多少' },
    { role: 'assistant', content: '每日 3001 kcal，蛋白 135 g，碳水 447 g' },
  ],
}, ta)
check('带 history 的追问 200 且算营养', agH.status === 200 && (agH.data.steps || []).some((s) => s.tool === 'calc_nutrition'), agH.data.steps)
check('history 超过 8 轮被拒 400', (await call('POST', '/api/ai/agent', { message: '再给我加点碳水', history: Array(9).fill({ role: 'user', content: 'x' }) }, ta)).status === 400)

const agB = await call('POST', '/api/ai/agent', { message: '我下次该练多少，今天怎么吃？' }, tb)
check('没档案没记录的用户拿不到别人的数字', agB.status === 200 && !agB.data.answer.includes('65 kg') && !agB.data.answer.includes('3001'), agB.data.answer)
check('失败的工具步骤带 error 字段', agB.data.steps.some((s) => s.tool === 'calc_nutrition' && s.error) && agB.data.steps.some((s) => s.tool === 'recommend_next_load' && s.error), agB.data.steps)

// SSE：解析 event/data 帧，验证 step → delta → done 顺序与 delta 拼接
async function sse(path, body, token) {
  const res = await fetch(BASE + path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}) },
    body: JSON.stringify(body),
  })
  const raw = await res.text()
  const events = []
  for (const frame of raw.split('\n\n')) {
    const ev = /^event: (.+)$/m.exec(frame)
    const data = /^data: (.+)$/m.exec(frame)
    if (ev && data) events.push({ ev: ev[1].trim(), data: JSON.parse(data[1]) })
  }
  return { status: res.status, ct: res.headers.get('content-type') || '', accel: res.headers.get('x-accel-buffering') || '', events }
}
const st1 = await sse('/api/ai/agent/stream', { message: '我深蹲 60kg 做了 8 次，下次该练多少？' }, ta)
const evNames = st1.events.map((e) => e.ev)
check('SSE 200 且 content-type = text/event-stream', st1.status === 200 && /text\/event-stream/.test(st1.ct), st1.ct)
check('SSE 带 X-Accel-Buffering: no（防 Nginx 缓冲）', st1.accel === 'no', st1.accel)
check('事件顺序：step → delta → done', evNames.includes('step') && evNames.includes('delta') && evNames[evNames.length - 1] === 'done' && evNames.indexOf('step') < evNames.indexOf('delta'), evNames.slice(0, 8))
const streamed = st1.events.filter((e) => e.ev === 'delta').map((e) => e.data.text).join('')
const doneEv = st1.events[st1.events.length - 1].data
check('delta 分片拼接 === done.answer 且含 65 kg', streamed === doneEv.answer && /65 kg/.test(doneEv.answer), { streamed, answer: doneEv.answer })
check('done 带 steps / citations / latency_ms', Array.isArray(doneEv.steps) && doneEv.steps.length >= 1 && Array.isArray(doneEv.citations) && typeof doneEv.latency_ms === 'number', { steps: doneEv.steps && doneEv.steps.length, latency: doneEv.latency_ms })
check('SSE 未登录 401', (await call('POST', '/api/ai/agent/stream', { message: '蛋白质吃多少' })).status === 401)

console.log('')
console.log(failed === 0 ? 'ALL PASSED' : failed + ' CHECK(S) FAILED')
process.exit(failed === 0 ? 0 : 1)
