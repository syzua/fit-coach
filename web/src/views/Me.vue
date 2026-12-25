<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, setToken } from '../api'
import { ACTIVITY, GOALS, activityLabel, goalLabel, todayStr, fmtDate, num } from '../util'
import BodyChart from '../components/BodyChart.vue'

const router = useRouter()
const form = reactive({ sex: 'male', age: '', height_cm: '', weight_kg: '', goal: 'bulk', activity_level: 'moderate' })
const nutrition = ref(null)
const saving = ref(false)
const toast = ref('')
let toastTimer = null

function say(msg) {
  toast.value = msg
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => (toast.value = ''), 2200)
}

function fill(p) {
  form.sex = p.sex || 'male'
  form.age = p.age || ''
  form.height_cm = p.height_cm || ''
  form.weight_kg = p.weight_kg || ''
  form.goal = p.goal || 'bulk'
  form.activity_level = p.activity_level || 'moderate'
}

onMounted(async () => {
  try {
    const r = await api('/profile')
    if (r.profile) {
      fill(r.profile)
      nutrition.value = r.nutrition
    }
  } catch (e) {
    say(e.message)
  }
})

async function save() {
  const age = Number(form.age)
  const h = Number(form.height_cm)
  const w = Number(form.weight_kg)
  if (!Number.isInteger(age) || age < 12 || age > 100) {
    say('年龄填 12-100 的整数')
    return
  }
  if (!(h >= 100 && h <= 250)) {
    say('身高填 100-250 cm')
    return
  }
  if (!(w >= 25 && w <= 300)) {
    say('体重填 25-300 kg')
    return
  }
  saving.value = true
  try {
    const r = await api('/profile', {
      method: 'PUT',
      body: { sex: form.sex, age, height_cm: h, weight_kg: w, goal: form.goal, activity_level: form.activity_level },
    })
    nutrition.value = r.nutrition
    say('档案已保存')
  } catch (e) {
    say(e.message)
  } finally {
    saving.value = false
  }
}

const importText = ref('')
const importing = ref(false)
const importResult = ref('')

async function importFitDay() {
  let payload
  try {
    payload = JSON.parse(importText.value)
  } catch {
    say('不是合法的 JSON，检查一下括号和引号')
    return
  }
  if (!payload || !Array.isArray(payload.records) || !payload.records.length) {
    say('需要 {"records":[...]} 格式且至少一条')
    return
  }
  importing.value = true
  try {
    const r = await api('/import/fitday', { method: 'POST', body: payload })
    let msg = `导入 ${r.imported} 条，跳过 ${r.skipped} 条`
    if (r.unknown_exercises && r.unknown_exercises.length) msg += '；未识别动作：' + r.unknown_exercises.join('、')
    importResult.value = msg
    say('导入完成')
  } catch (e) {
    say(e.message)
  } finally {
    importing.value = false
  }
}

const goalText = computed(() => goalLabel(form.goal))

function logout() {
  setToken('')
  router.replace('/login')
}

// ---- 身体数据：体重 + 围度，趋势曲线 ----
const bodyForm = reactive({ date: todayStr(), weight_kg: '', waist_cm: '', chest_cm: '', hip_cm: '' })
const metrics = ref([])
const metricSaving = ref(false)

async function loadMetrics() {
  try {
    const r = await api('/body?limit=200')
    metrics.value = r.items
  } catch (e) {
    say(e.message)
  }
}
onMounted(loadMetrics)

async function recordMetric() {
  const w = Number(bodyForm.weight_kg)
  if (!Number.isFinite(w) || w < 25 || w > 300) {
    say('体重填 25-300 kg')
    return
  }
  const v = (s) => (s === '' ? 0 : Number(s))
  const waist = v(bodyForm.waist_cm)
  const chest = v(bodyForm.chest_cm)
  const hip = v(bodyForm.hip_cm)
  for (const [name, val] of [['腰围', waist], ['胸围', chest], ['臀围', hip]]) {
    if (val !== 0 && (val < 30 || val > 200)) {
      say(name + '填 30-200 cm，不记就留空')
      return
    }
  }
  metricSaving.value = true
  try {
    const r = await api('/body', {
      method: 'POST',
      body: { date: bodyForm.date, weight_kg: w, waist_cm: waist, chest_cm: chest, hip_cm: hip },
    })
    say(r.updated ? '已更新这一天的身体数据' : '已记录')
    bodyForm.weight_kg = ''
    bodyForm.waist_cm = ''
    bodyForm.chest_cm = ''
    bodyForm.hip_cm = ''
    await loadMetrics()
    // 同步更新档案里的体重显示
    if (form.weight_kg) {
      form.weight_kg = String(w)
    }
  } catch (e) {
    say(e.message)
  } finally {
    metricSaving.value = false
  }
}

async function removeMetric(m) {
  if (!confirm('删除 ' + fmtDate(m.date) + ' 这条身体记录？')) return
  try {
    await api('/body/' + m.id, { method: 'DELETE' })
    await loadMetrics()
    say('已删除')
  } catch (e) {
    say(e.message)
  }
}
</script>

<template>
  <div class="page">
    <div class="topbar">
      <h1>我的</h1>
      <button class="link" @click="logout">退出登录</button>
    </div>

    <div class="card">
      <div class="row between" style="margin-bottom: 12px">
        <strong>身体档案</strong>
        <span class="muted tiny">用来算热量和蛋白质</span>
      </div>
      <div class="field">
        <label>性别</label>
        <div class="chips">
          <button class="chip" :class="{ on: form.sex === 'male' }" @click="form.sex = 'male'">男</button>
          <button class="chip" :class="{ on: form.sex === 'female' }" @click="form.sex = 'female'">女</button>
        </div>
      </div>
      <div class="grid3">
        <div class="field">
          <label>年龄</label>
          <input class="input" type="number" inputmode="numeric" v-model="form.age" placeholder="25" />
        </div>
        <div class="field">
          <label>身高 cm</label>
          <input class="input" type="number" inputmode="decimal" v-model="form.height_cm" placeholder="178" />
        </div>
        <div class="field">
          <label>体重 kg</label>
          <input class="input" type="number" inputmode="decimal" step="0.1" v-model="form.weight_kg" placeholder="75" />
        </div>
      </div>
      <div class="field">
        <label>训练目标</label>
        <div class="chips">
          <button v-for="g in GOALS" :key="g.key" class="chip" :class="{ on: form.goal === g.key }" @click="form.goal = g.key">
            {{ g.label }}
          </button>
        </div>
      </div>
      <div class="field">
        <label>日常活动量</label>
        <div class="chips">
          <button
            v-for="a in ACTIVITY"
            :key="a.key"
            class="chip"
            :class="{ on: form.activity_level === a.key }"
            @click="form.activity_level = a.key"
          >
            {{ a.label }}
          </button>
        </div>
      </div>
      <button class="btn block" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存档案' }}</button>
    </div>

    <div class="card">
      <div class="row between" style="margin-bottom: 4px">
        <strong>身体数据</strong>
        <span class="muted tiny">体重 + 围度趋势</span>
      </div>
      <BodyChart :points="metrics" />

      <div class="body-entry" style="margin-top: 14px">
        <div class="grid3">
          <div class="field">
            <label>日期</label>
            <input class="input" type="date" v-model="bodyForm.date" :max="todayStr()" />
          </div>
          <div class="field">
            <label>体重 kg</label>
            <input class="input" type="number" inputmode="decimal" step="0.1" v-model="bodyForm.weight_kg" placeholder="75" />
          </div>
          <div class="field">
            <label>腰围 cm</label>
            <input class="input" type="number" inputmode="decimal" step="0.5" v-model="bodyForm.waist_cm" placeholder="80" />
          </div>
        </div>
        <div class="grid3">
          <div class="field">
            <label>胸围 cm</label>
            <input class="input" type="number" inputmode="decimal" step="0.5" v-model="bodyForm.chest_cm" placeholder="95" />
          </div>
          <div class="field">
            <label>臀围 cm</label>
            <input class="input" type="number" inputmode="decimal" step="0.5" v-model="bodyForm.hip_cm" placeholder="95" />
          </div>
          <div class="field">
            <label>&nbsp;</label>
            <button class="btn small block" :disabled="metricSaving" @click="recordMetric">
              {{ metricSaving ? '保存中…' : '记录' }}
            </button>
          </div>
        </div>
        <p class="muted tiny" style="margin: 0; line-height: 1.7">同一天重复记录会覆盖；围度不记就留空。记录体重后，教练计算热量用的也会同步成最新值。</p>
      </div>

      <div v-if="metrics.length" class="metric-list">
        <div v-for="m in metrics.slice().reverse().slice(0, 8)" :key="m.id" class="metric-row">
          <span class="muted tiny" style="width: 52px; flex: none">{{ fmtDate(m.date) }}</span>
          <b class="grow">{{ num(m.weight_kg) }} kg</b>
          <span class="muted tiny">
            <template v-if="m.waist_cm">腰 {{ num(m.waist_cm) }}</template>
            <template v-if="m.chest_cm"> · 胸 {{ num(m.chest_cm) }}</template>
            <template v-if="m.hip_cm"> · 臀 {{ num(m.hip_cm) }}</template>
          </span>
          <button class="btn text" @click="removeMetric(m)">删</button>
        </div>
      </div>
    </div>

    <div v-if="nutrition && nutrition.calories" class="card">
      <div class="row between">
        <strong>每日营养目标</strong>
        <span class="muted tiny">Mifflin-St Jeor 公式</span>
      </div>
      <div class="kcal">
        <span class="kcal-num">{{ nutrition.calories }}</span>
        <small>kcal</small>
      </div>
      <div class="macro-row">
        <div class="macro"><b>{{ nutrition.protein_g }} g</b><span>蛋白质</span></div>
        <div class="macro"><b>{{ nutrition.carbs_g }} g</b><span>碳水</span></div>
        <div class="macro"><b>{{ nutrition.fat_g }} g</b><span>脂肪</span></div>
      </div>
      <p class="muted tiny" style="margin: 12px 0 0">
        基础代谢 {{ nutrition.bmr }} kcal · 维持热量 {{ nutrition.tdee }} kcal · {{ activityLabel(form.activity_level) }} / {{ goalText }}
      </p>
    </div>

    <div class="card">
      <div class="row between" style="margin-bottom: 6px">
        <strong>从 FitDay 导入</strong>
        <span class="muted tiny">JSON 适配层</span>
      </div>
      <p class="muted tiny" style="margin: 0 0 10px; line-height: 1.7">
        把 FitDay 的训练记录按下面的格式贴进来，动作名要和动作库一致（如 杠铃卧推、杠铃深蹲）。日期不合法、数值超范围或动作名不认识的记录会被跳过。
      </p>
      <textarea
        class="input"
        v-model="importText"
        placeholder='{"records":[{"date":"2026-12-20","exercise":"杠铃卧推","weight_kg":60,"reps":8,"sets":4,"rpe":8}]}'
      ></textarea>
      <p v-if="importResult" class="muted tiny" style="margin: 10px 0 0">{{ importResult }}</p>
      <button class="btn small" style="margin-top: 10px; width: 100%" :disabled="importing" @click="importFitDay">
        {{ importing ? '导入中…' : '导入训练记录' }}
      </button>
    </div>

    <div class="card">
      <strong>这个教练是怎么算的</strong>
      <p class="muted tiny" style="margin: 8px 0 0; line-height: 1.85">
        下次重量：规则引擎按渐进超负荷算——做到 8 次且 RPE 不高于 9.5 就加重（上肢 2.5 kg、下肢 5 kg，次数先回落到 5 次）；次数不够就保持重量多冲 1 次；同一重量连续停滞两次就减载 10%。<br />
        热量与蛋白质：Mifflin-St Jeor 算基础代谢，乘活动系数得到维持热量，再按减脂 −400 / 增肌 +300 kcal 调整；蛋白质按目标给 1.6-2.0 g/kg。<br />
        大模型只负责把数字解释成人话，并参考知识库给饮食建议；没配 <code>LLM_API_KEY</code> 时走内置模板，数字完全一致。
      </p>
    </div>

    <div v-if="toast" class="toast">{{ toast }}</div>
  </div>
</template>
