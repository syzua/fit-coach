const TOKEN_KEY = 'fitcoach_token'
let token = localStorage.getItem(TOKEN_KEY) || ''

export function setToken(t) {
  token = t || ''
  if (token) localStorage.setItem(TOKEN_KEY, token)
  else localStorage.removeItem(TOKEN_KEY)
}

export function getToken() {
  return token
}

// 统一请求封装：401 时清掉登录态并回登录页；其他错误抛出后端返回的中文提示。
export async function api(path, { method = 'GET', body } = {}) {
  const res = await fetch('/api' + path, {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  let data = null
  try {
    data = await res.json()
  } catch {
    data = null
  }
  if (!res.ok) {
    if (res.status === 401 && path !== '/auth/login') {
      setToken('')
      if (location.hash !== '#/login') location.hash = '#/login'
    }
    const err = new Error((data && data.error) || '网络开小差了，稍后再试')
    err.status = res.status
    throw err
  }
  return data
}

// streamAgent 调智能体的 SSE 接口（POST + fetch 流式读取）。
// 后端事件：step（一次工具调用）→ delta（正文增量，多次）→ done（完整结果），运行期异常走 error。
// history 是之前的对话 [{role:'user'|'assistant', content}]，旧在前，可省略（单轮）。
// sessionId 传了就走「跨刷新持久化会话」，后端会把这轮问答落进该会话，done 里返回 session_id。
export async function streamAgent(message, history, { onDelta, onStep, onDone } = {}, sessionId) {
  const body = { message, history: history && history.length ? history : undefined }
  if (sessionId) body.session_id = sessionId
  const res = await fetch('/api/ai/agent/stream', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
    },
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    let msg = '网络开小差了，稍后再试'
    try {
      const data = await res.json()
      if (data && data.error) msg = data.error
    } catch {
      /* 非 JSON 响应 */
    }
    if (res.status === 401) {
      setToken('')
      if (location.hash !== '#/login') location.hash = '#/login'
    }
    throw new Error(msg)
  }
  if (!res.body) throw new Error('当前浏览器不支持流式响应')

  const reader = res.body.getReader()
  const decoder = new TextDecoder('utf-8')
  let buf = ''
  let finished = false

  const handleFrame = (frame) => {
    let event = 'message'
    let data = ''
    for (const line of frame.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data += line.slice(5).trim()
    }
    if (!data) return
    let payload
    try {
      payload = JSON.parse(data)
    } catch {
      return
    }
    if (event === 'delta' && onDelta) onDelta(payload.text || '')
    else if (event === 'step' && onStep) onStep(payload)
    else if (event === 'done') {
      finished = true
      if (onDone) onDone(payload)
    } else if (event === 'error') {
      throw new Error(payload.error || '服务端出错')
    }
  }

  while (true) {
    const { value, done } = await reader.read()
    if (done) break
    buf += decoder.decode(value, { stream: true }).replace(/\r\n/g, '\n')
    let idx
    while ((idx = buf.indexOf('\n\n')) >= 0) {
      const frame = buf.slice(0, idx)
      buf = buf.slice(idx + 2)
      handleFrame(frame)
    }
  }
  if (!finished) throw new Error('连接中断了，再问一次试试')
}

// ---- 会话持久化 ----

export function listSessions() {
  return api('/sessions')
}

export function getSession(id) {
  return api('/sessions/' + id)
}

export function deleteSession(id) {
  return api('/sessions/' + id, { method: 'DELETE' })
}
