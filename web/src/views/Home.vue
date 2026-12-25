<script setup>
import { computed, onMounted, ref } from 'vue'
import { api } from '../api'
import { actionLabel, fmtDate, goalLabel, num, sourceText } from '../util'

const dash = ref(null)
const advice = ref(null)
const selectedId = ref(0)
const loading = ref(true)
const coachLoading = ref(false)
const toast = ref('')
let toastTimer = null

function say(msg) {
  toast.value = msg
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => (toast.value = ''), 2000)
}

async function load() {
  loading.value = true
  try {
    const d = await api('/dashboard')
    dash.value = d
    if (d.latest_advice) {
      advice.value = d.latest_advice
      selectedId.value = d.latest_advice.exercise ? d.latest_advice.exercise.id : 0
    }
    if (!selectedId.value && d.exercises_tracked.length) {
      selectedId.value = d.exercises_tracked[0].exercise_id
    }
  } catch (e) {
    say(e.message)
  } finally {
    loading.value = false
  }
}
onMounted(load)

const stats = computed(() => (dash.value ? dash.value.stats : null))
const nutrition = computed(() => (dash.value ? dash.value.nutrition : null))
const tracked = computed(() => (dash.value ? dash.value.exercises_tracked : []))
const recent = computed(() => (dash.value ? dash.value.recent_logs : []))
const profileComplete = computed(() => !!(dash.value && dash.value.profile_complete))
const nickname = computed(() => (dash.value ? dash.value.user.nickname : ''))
const selectedExercise = computed(() => tracked.value.find((t) => t.exercise_id === selectedId.value))

async function askCoach() {
  if (!selectedId.value) {
    say('先在「训练」里记一条，教练才有数据')
    return
  }
  coachLoading.value = true
  try {
    const r = await api('/ai/coach', { method: 'POST', body: { exercise_id: selectedId.value } })
    advice.value = r
    say(r.source === 'local' ? '已生成（本地规则模式）' : '教练已给出建议')
  } catch (e) {
    say(e.message)
  } finally {
    coachLoading.value = false
  }
}
</script>

<template>
  <div class="page">
    <div class="topbar">
      <h1>今天也要好好练</h1>
      <span v-if="dash" class="muted tiny">{{ fmtDate(dash.today) }}</span>
    </div>

    <template v-if="dash">
      <div class="hero">
        <div class="hero-kicker">{{ nickname }} · 本周训练</div>
        <div class="hero-nums">
          <div>
            <div class="hero-num accent">{{ stats.week_workouts }}</div>
            <div class="hero-label">天训练</div>
          </div>
          <div>
            <div class="hero-num">{{ num(stats.week_volume_kg) }}</div>
            <div class="hero-label">kg 总容量</div>
          </div>
          <div>
            <div class="hero-num">{{ stats.streak }}</div>
            <div class="hero-label">天连续</div>
          </div>
        </div>
        <div class="hero-foot">本周 {{ fmtDate(stats.week_start) }} – {{ fmtDate(stats.week_end) }} · 累计 {{ stats.total_logs }} 条记录</div>
      </div>

      <!-- 营养目标 -->
      <div v-if="profileComplete && nutrition" class="card" style="margin-top: 12px">
        <div class="row between">
          <strong>每日营养目标</strong>
          <router-link to="/me" class="muted tiny">改档案 ›</router-link>
        </div>
        <div class="kcal">
          <span class="kcal-num">{{ nutrition.calories }}</span>
          <small>kcal · {{ goalLabel(nutrition.goal) }}</small>
        </div>
        <div class="macro-row">
          <div class="macro"><b>{{ nutrition.protein_g }} g</b><span>蛋白质</span></div>
          <div class="macro"><b>{{ nutrition.carbs_g }} g</b><span>碳水</span></div>
          <div class="macro"><b>{{ nutrition.fat_g }} g</b><span>脂肪</span></div>
        </div>
      </div>
      <div v-else class="card" style="margin-top: 12px">
        <div class="row between">
          <strong>还差一步</strong>
          <router-link to="/me" class="btn small">去填档案</router-link>
        </div>
        <p class="muted tiny" style="margin: 6px 0 0">填好身高、体重和训练目标，教练才能算出每天该吃多少，以及下次该练多重。</p>
      </div>

      <!-- AI 教练 -->
      <div class="card" style="margin-top: 12px">
        <div class="row between">
          <strong>AI 教练</strong>
          <span v-if="advice" class="muted tiny">{{ sourceText(advice.source) }}</span>
        </div>

        <template v-if="tracked.length">
          <p class="muted tiny" style="margin: 6px 0 10px">选一个动作，教练结合你的历史给下次重量，再按档案给今天的吃法。</p>
          <div class="chips" style="margin-bottom: 12px">
            <button
              v-for="t in tracked"
              :key="t.exercise_id"
              class="chip"
              :class="{ on: selectedId === t.exercise_id }"
              @click="selectedId = t.exercise_id"
            >
              {{ t.exercise }}
            </button>
          </div>
          <button class="btn block" :disabled="coachLoading || !profileComplete" @click="askCoach">
            {{ coachLoading ? '教练正在看你的训练记录…' : selectedExercise ? '问教练：' + selectedExercise.exercise + '下次怎么练' : '让教练看看' }}
          </button>
          <p v-if="!profileComplete" class="muted tiny" style="margin: 8px 0 0">先在「我的」里填好身体档案。</p>

          <div v-if="advice" class="advice">
            <div class="next-box">
              <div>
                <div class="muted tiny">{{ advice.exercise.name }} · 下次建议</div>
                <div class="next-weight">{{ num(advice.next.weight_kg) }}<small>kg</small></div>
              </div>
              <span class="act" :class="advice.next.action">{{ actionLabel(advice.next.action) }}</span>
            </div>
            <div class="next-plan">{{ advice.next.sets }} 组 × {{ advice.next.reps }} 次</div>
            <p class="advice-text">{{ advice.advice }}</p>
            <div v-if="advice.citations && advice.citations.length" class="cites">
              <div class="tiny muted">知识库依据</div>
              <div v-for="(c, i) in advice.citations" :key="i" class="cite">
                <div class="cite-head">《{{ c.doc }} · {{ c.heading }}》</div>
              </div>
            </div>
          </div>
        </template>
        <p v-else class="muted tiny" style="margin: 8px 0 0">还没有训练记录。先去「训练」记一条，教练才有数据可看。</p>
      </div>

      <!-- 最近训练 -->
      <template v-if="recent.length">
        <div class="section-title">
          <span>最近训练</span>
          <router-link to="/logs" class="tiny">全部 ›</router-link>
        </div>
        <div class="card">
          <div v-for="l in recent" :key="l.id" class="log-row">
            <div class="log-date">{{ fmtDate(l.date) }}</div>
            <div class="grow">
              <div class="strong">{{ l.exercise }}</div>
              <div class="muted tiny">{{ num(l.weight_kg) }} kg × {{ l.reps }} 次 × {{ l.sets }} 组<span v-if="l.rpe"> · RPE {{ l.rpe }}</span></div>
            </div>
          </div>
        </div>
      </template>
    </template>

    <div v-else-if="!loading" class="empty">加载失败了，刷新页面再试一次</div>
    <div v-if="toast" class="toast">{{ toast }}</div>
  </div>
</template>
