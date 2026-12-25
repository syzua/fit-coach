<script setup>
import { nextTick, onMounted, reactive, ref } from 'vue'
import { streamAgent, listSessions, getSession, deleteSession } from '../api'
import { clip, sourceText, toolLabel } from '../util'

const suggestions = [
  '我深蹲 60kg 做了 8 次，下次该练多少？',
  '今天怎么吃？',
  '减脂期每天蛋白质吃多少？',
  '什么是双渐进法？',
  '肌酸要不要吃，怎么吃？',
  '训练后多久吃东西比较好？',
]
const messages = ref([])
const sessions = ref([])
const sessionId = ref(null) // 当前会话 id，null 表示还没创建
const input = ref('')
const loading = ref(false)
const toast = ref('')
let toastTimer = null

function say(msg) {
  toast.value = msg
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => (toast.value = ''), 2200)
}

async function scrollBottom() {
  await nextTick()
  window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'smooth' })
}

async function refreshSessions() {
  try {
    const data = await listSessions()
    sessions.value = data.sessions || []
  } catch {
    /* 列表加载失败不打断聊天 */
  }
}

function newSession() {
  sessionId.value = null
  messages.value = []
}

async function openSession(id) {
  if (loading.value) return
  try {
    const data = await getSession(id)
    sessionId.value = id
    messages.value = (data.messages || []).map((m) => {
      if (m.role === 'assistant') {
        return {
          role: 'ai',
          text: m.content,
          steps: m.steps || [],
          citations: m.citations || [],
          source: '',
          latency: 0,
          rounds: 0,
          tokens: 0,
          streaming: false,
        }
      }
      return { role: 'user', text: m.content }
    })
    scrollBottom()
  } catch (e) {
    say(e.message)
  }
}

async function removeSession(id) {
  if (!confirm('删除这个会话？')) return
  try {
    await deleteSession(id)
    if (sessionId.value === id) newSession()
    refreshSessions()
  } catch (e) {
    say(e.message)
  }
}

async function ask(preset) {
  const q = (preset !== undefined ? preset : input.value).trim()
  if (q.length < 2) {
    say('多打几个字再问')
    return
  }
  if (loading.value) return
  messages.value.push({ role: 'user', text: q })
  const ai = reactive({
    role: 'ai',
    text: '',
    steps: [],
    citations: [],
    source: '',
    latency: 0,
    rounds: 0,
    tokens: 0,
    streaming: true,
  })
  messages.value.push(ai)
  input.value = ''
  loading.value = true
  scrollBottom()
  try {
    // 多轮会话：把本轮之前的对话（最多最近 6 轮）作为 history 传给后端，让追问能接上上下文
    const history = messages.value
      .slice(0, -2) // 去掉刚 push 的 user + ai 占位
      .filter((m) => m.role === 'user' || m.role === 'ai')
      .slice(-6)
      .map((m) => ({ role: m.role === 'ai' ? 'assistant' : 'user', content: m.text }))
    await streamAgent(
      q,
      history,
      {
        onDelta: (t) => {
          ai.text += t
          scrollBottom()
        },
        onStep: (s) => {
          // 模型在调工具前可能先吐了一小段过渡话，工具卡片出现时清掉，只保留最终回答
          if (!ai.steps.length) ai.text = ''
          ai.steps.push(s)
          scrollBottom()
        },
        onDone: (d) => {
          if (d.answer) ai.text = d.answer
          if (Array.isArray(d.steps)) ai.steps = d.steps
          if (Array.isArray(d.citations)) ai.citations = d.citations
          ai.source = d.source || ''
          ai.latency = d.latency_ms || 0
          ai.rounds = d.rounds || 0
          ai.tokens = (d.usage && d.usage.total_tokens) || 0
          ai.streaming = false
          // 后端返回 session_id（新建或续接）就记下，之后刷新/追问都能持久化
          if (d.session_id) {
            sessionId.value = d.session_id
            refreshSessions()
          }
        },
      },
      sessionId.value
    )
  } catch (e) {
    ai.streaming = false
    if (!ai.text) {
      ai.source = 'local'
      ai.text = '出错了：' + e.message
    }
    say(e.message)
  } finally {
    ai.streaming = false
    loading.value = false
    scrollBottom()
  }
}

onMounted(refreshSessions)
</script>

<template>
  <div class="page chat-page">
    <div class="topbar">
      <h1>问教练</h1>
      <span class="muted tiny">AI 智能体 · 工具调用 + 知识库</span>
    </div>

    <div v-if="sessions.length" class="sessions">
      <button class="session-item" :class="{ active: sessionId === null }" @click="newSession">＋ 新对话</button>
      <button
        v-for="s in sessions"
        :key="s.id"
        class="session-item"
        :class="{ active: sessionId === s.id }"
        @click="openSession(s.id)"
      >
        <span class="session-title">{{ s.title || '未命名会话' }}</span>
        <span class="session-del" @click.stop="removeSession(s.id)">×</span>
      </button>
    </div>

    <template v-if="!messages.length">
      <div class="card">
        <strong>会查数据、会算、也会翻书的健身教练</strong>
        <p class="muted tiny" style="margin: 6px 0 0; line-height: 1.8">
          它会自己决定调用哪些工具：查你的训练记录、按渐进超负荷算下次重量、按档案算每日热量和蛋白质，再去健身知识库里找依据。每一步调用了什么、结果是什么都会列出来；答不了会直说，不硬编。
        </p>
      </div>
      <div class="section-title"><span>试试这几个问题</span></div>
      <div class="chips">
        <button v-for="q in suggestions" :key="q" class="chip" @click="ask(q)">{{ q }}</button>
      </div>
    </template>

    <div v-else class="chat">
      <div v-for="(m, i) in messages" :key="i" class="msg" :class="m.role">
        <div class="bubble">
          <template v-if="m.role === 'ai'">
            <div v-if="m.source" class="tiny muted" style="margin-bottom: 4px">
              {{ sourceText(m.source) }}<template v-if="m.latency"> · {{ m.latency }} ms</template
              ><template v-if="m.rounds > 1"> · {{ m.rounds }} 轮</template
              ><template v-if="m.tokens > 0"> · {{ m.tokens }} tokens</template>
            </div>
            <div v-if="m.steps && m.steps.length" class="steps">
              <div v-for="(s, k) in m.steps" :key="k" class="step" :class="{ err: s.error }">
                <div class="step-head">
                  <span class="step-no">{{ k + 1 }}</span>
                  <span class="step-name">{{ toolLabel(s.tool) }}</span>
                  <span class="step-ms">{{ s.ms }} ms</span>
                </div>
                <div class="step-body">{{ clip(s.summary, 72) }}</div>
              </div>
            </div>
            <div v-if="m.text" class="msg-text">{{ m.text }}<span v-if="m.streaming" class="caret">▍</span></div>
            <div v-else-if="m.streaming" class="msg-text muted">正在判断要查什么、翻哪几页…</div>
            <div v-if="m.citations && m.citations.length" class="cites">
              <div v-for="(c, j) in m.citations" :key="j" class="cite">
                <div class="cite-head">[{{ j + 1 }}] {{ c.doc }} · {{ c.heading }}</div>
                <div class="cite-body">{{ clip(c.content, 76) }}</div>
              </div>
            </div>
          </template>
          <template v-else>
            <div class="msg-text">{{ m.text }}</div>
          </template>
        </div>
      </div>
    </div>

    <form class="ask-bar" @submit.prevent="ask()">
      <input class="input" v-model="input" maxlength="300" placeholder="问训练、饮食，或让教练排下次重量…" />
      <button class="btn" :disabled="loading">发送</button>
    </form>
    <div v-if="toast" class="toast">{{ toast }}</div>
  </div>
</template>
