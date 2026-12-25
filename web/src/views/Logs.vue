<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../api'
import { MUSCLES, fmtDate, num, todayStr } from '../util'

const today = todayStr()
const exercises = ref([])
const logs = ref([])
const toast = ref('')
const saving = ref(false)
let toastTimer = null

function say(msg) {
  toast.value = msg
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => (toast.value = ''), 2000)
}

const form = reactive({
  muscle: 'chest',
  exercise_id: 0,
  date: today,
  weight_kg: '',
  reps: '',
  sets: '',
  rpe: '',
  note: '',
})

const filtered = computed(() => exercises.value.filter((e) => e.muscle === form.muscle))

function pickMuscle(key) {
  form.muscle = key
  const first = exercises.value.find((e) => e.muscle === key)
  form.exercise_id = first ? first.id : 0
}

async function loadLogs() {
  try {
    const r = await api('/logs?limit=100')
    logs.value = r.items
  } catch (e) {
    say(e.message)
  }
}

onMounted(async () => {
  try {
    const r = await api('/exercises')
    exercises.value = r.items
    if (exercises.value.length) pickMuscle(form.muscle)
  } catch (e) {
    say(e.message)
  }
  await loadLogs()
})

const groups = computed(() => {
  const map = new Map()
  for (const l of logs.value) {
    if (!map.has(l.date)) map.set(l.date, [])
    map.get(l.date).push(l)
  }
  return Array.from(map.entries()).map(([date, list]) => ({ date, list }))
})

async function submit() {
  if (!form.exercise_id) {
    say('先选一个动作')
    return
  }
  const weight = Number(form.weight_kg === '' ? 0 : form.weight_kg)
  const reps = Number(form.reps)
  const sets = Number(form.sets)
  const rpe = form.rpe === '' ? 0 : Number(form.rpe)
  if (!Number.isFinite(weight) || weight < 0) {
    say('重量填 0 或正数（自重动作填 0）')
    return
  }
  if (!Number.isInteger(reps) || reps < 1) {
    say('次数填正整数')
    return
  }
  if (!Number.isInteger(sets) || sets < 1) {
    say('组数填正整数')
    return
  }
  if (!Number.isFinite(rpe) || rpe < 0 || rpe > 10) {
    say('RPE 在 0-10 之间，不填就留空')
    return
  }
  if (!form.date) {
    say('选个日期')
    return
  }
  saving.value = true
  try {
    const r = await api('/logs', {
      method: 'POST',
      body: { exercise_id: form.exercise_id, date: form.date, weight_kg: weight, reps, sets, rpe, note: form.note.trim() },
    })
    form.weight_kg = ''
    form.reps = ''
    form.sets = ''
    form.rpe = ''
    form.note = ''
    await loadLogs()
    say('已记录 · 连续训练 ' + r.streak + ' 天')
  } catch (e) {
    say(e.message)
  } finally {
    saving.value = false
  }
}

async function remove(l) {
  if (!confirm('删除这条「' + l.exercise + '」的记录？')) return
  try {
    await api('/logs/' + l.id, { method: 'DELETE' })
    await loadLogs()
    say('已删除')
  } catch (e) {
    say(e.message)
  }
}
</script>

<template>
  <div class="page">
    <div class="topbar">
      <h1>记录训练</h1>
      <span class="muted tiny">练完一组就记一条</span>
    </div>

    <div class="card">
      <div class="field">
        <label>肌群</label>
        <div class="chips">
          <button v-for="m in MUSCLES" :key="m.key" class="chip" :class="{ on: form.muscle === m.key }" @click="pickMuscle(m.key)">
            {{ m.label }}
          </button>
        </div>
      </div>
      <div class="field">
        <label>动作</label>
        <div class="chips">
          <button
            v-for="e in filtered"
            :key="e.id"
            class="chip"
            :class="{ on: form.exercise_id === e.id }"
            @click="form.exercise_id = e.id"
          >
            {{ e.name }}
          </button>
        </div>
      </div>
      <div class="grid3">
        <div class="field">
          <label>重量 kg</label>
          <input class="input" type="number" inputmode="decimal" step="0.5" min="0" v-model="form.weight_kg" placeholder="60" />
        </div>
        <div class="field">
          <label>次数</label>
          <input class="input" type="number" inputmode="numeric" min="1" v-model="form.reps" placeholder="8" />
        </div>
        <div class="field">
          <label>组数</label>
          <input class="input" type="number" inputmode="numeric" min="1" v-model="form.sets" placeholder="5" />
        </div>
      </div>
      <div class="row" style="gap: 8px; align-items: flex-start">
        <div class="field grow">
          <label>RPE（可选）</label>
          <input class="input" type="number" inputmode="decimal" step="0.5" min="0" max="10" v-model="form.rpe" placeholder="8" />
        </div>
        <div class="field grow">
          <label>日期</label>
          <input class="input" type="date" v-model="form.date" :max="today" />
        </div>
      </div>
      <div class="field">
        <label>备注（可选）</label>
        <input class="input" v-model="form.note" maxlength="100" placeholder="今天状态怎么样" />
      </div>
      <button class="btn block" :disabled="saving || !form.exercise_id" @click="submit">
        {{ saving ? '保存中…' : '记录这组训练' }}
      </button>
    </div>

    <template v-if="groups.length">
      <div class="section-title">
        <span>训练记录</span>
        <span>{{ logs.length }} 条</span>
      </div>
      <template v-for="g in groups" :key="g.date">
        <div class="day-tag">{{ fmtDate(g.date) }}<span v-if="g.date === today"> · 今天</span></div>
        <div class="card">
          <div v-for="l in g.list" :key="l.id" class="log-item">
            <div class="grow">
              <div class="strong">
                {{ l.exercise }}<span v-if="l.rpe" class="rpe">RPE {{ l.rpe }}</span>
              </div>
              <div class="muted tiny">
                {{ num(l.weight_kg) }} kg × {{ l.reps }} 次 × {{ l.sets }} 组<template v-if="l.volume_kg"> · 容量 {{ num(l.volume_kg) }} kg</template>
              </div>
              <div v-if="l.note" class="note">{{ l.note }}</div>
            </div>
            <button class="btn text" @click="remove(l)">删除</button>
          </div>
        </div>
      </template>
    </template>
    <div v-else class="empty">还没有训练记录，从上面记第一组开始</div>

    <div v-if="toast" class="toast">{{ toast }}</div>
  </div>
</template>
