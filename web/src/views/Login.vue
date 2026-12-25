<script setup>
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, setToken } from '../api'

const router = useRouter()
const mode = ref('login')
const form = reactive({ nickname: '', password: '' })
const err = ref('')
const busy = ref(false)

function switchMode(m) {
  mode.value = m
  err.value = ''
}

async function submit() {
  err.value = ''
  const nickname = form.nickname.trim()
  if (!nickname) {
    err.value = '先填个昵称吧'
    return
  }
  if (form.password.length < 6) {
    err.value = '密码至少 6 位'
    return
  }
  busy.value = true
  try {
    const path = mode.value === 'login' ? '/auth/login' : '/auth/register'
    const data = await api(path, { method: 'POST', body: { nickname, password: form.password } })
    setToken(data.token)
    router.replace('/')
  } catch (e) {
    err.value = e.message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="auth">
    <div class="logo">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
        <path d="M6.5 6.5v11M17.5 6.5v11M3.5 9.5v5M20.5 9.5v5M6.5 12h11" />
      </svg>
    </div>
    <h1>AI 健身教练</h1>
    <p class="slogan">记录每一次重量，让下一次更强。</p>

    <div class="seg">
      <button :class="{ on: mode === 'login' }" @click="switchMode('login')">登录</button>
      <button :class="{ on: mode === 'register' }" @click="switchMode('register')">注册</button>
    </div>

    <form @submit.prevent="submit">
      <div class="field">
        <label>昵称</label>
        <input class="input" v-model="form.nickname" maxlength="16" placeholder="教练怎么称呼你" autocomplete="username" />
      </div>
      <div class="field">
        <label>密码</label>
        <input
          class="input"
          type="password"
          v-model="form.password"
          maxlength="32"
          placeholder="至少 6 位"
          :autocomplete="mode === 'login' ? 'current-password' : 'new-password'"
        />
      </div>
      <p v-if="err" class="error">{{ err }}</p>
      <button class="btn block" style="margin-top: 8px" :disabled="busy">
        {{ busy ? '稍等…' : mode === 'login' ? '进入训练' : '创建账号' }}
      </button>
    </form>

    <p class="auth-note">没配大模型 Key 也能完整使用：由内置规则给出重量和饮食建议。</p>
  </div>
</template>
