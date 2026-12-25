<script setup>
import { computed } from 'vue'
import { num } from '../util'

// 轻量 SVG 折线图：展示体重随时间的变化，不引入任何图表库。
const props = defineProps({
  // 数据点：日期升序 { date, weight_kg }
  points: { type: Array, default: () => [] },
})

const W = 420
const H = 140
const PAD = { l: 8, r: 8, t: 16, b: 22 }

const chart = computed(() => {
  const pts = props.points.filter((p) => p.weight_kg > 0)
  if (pts.length === 0) return null
  const ws = pts.map((p) => p.weight_kg)
  const min = Math.min(...ws)
  const max = Math.max(...ws)
  // 上下各留 8% 余量，避免曲线贴边；体重全相等时给固定跨度
  const span = max - min || 1
  const lo = min - span * 0.12
  const hi = max + span * 0.12
  const iw = W - PAD.l - PAD.r
  const ih = H - PAD.t - PAD.b
  const x = (i) => (pts.length === 1 ? PAD.l + iw / 2 : PAD.l + (i / (pts.length - 1)) * iw)
  const y = (w) => PAD.t + (1 - (w - lo) / (hi - lo)) * ih
  const xy = pts.map((p, i) => ({ ...p, x: x(i), y: y(p.weight_kg) }))
  let line = ''
  let area = ''
  xy.forEach((p, i) => {
    line += (i === 0 ? 'M' : 'L') + p.x.toFixed(1) + ' ' + p.y.toFixed(1)
    area += (i === 0 ? 'M' : 'L') + p.x.toFixed(1) + ' ' + p.y.toFixed(1)
  })
  if (xy.length) {
    area += ` L${xy[xy.length - 1].x.toFixed(1)} ${(PAD.t + ih).toFixed(1)} L${xy[0].x.toFixed(1)} ${(PAD.t + ih).toFixed(1)} Z`
  }
  const ticks = [lo + (hi - lo) * 0, lo + (hi - lo) * 0.5, hi].map((v) => ({ v, y: y(v) }))
  return { xy, line, area, ticks, latest: xy[xy.length - 1], first: xy[0] }
})

const delta = computed(() => {
  const c = chart.value
  if (!c || c.xy.length < 2) return null
  return c.latest.weight_kg - c.first.weight_kg
})
</script>

<template>
  <div v-if="chart" class="body-chart">
    <div class="chart-head">
      <span class="muted tiny">体重变化 · {{ chart.xy.length }} 条记录</span>
      <span v-if="delta !== null" class="tiny" :class="delta > 0 ? 'up' : delta < 0 ? 'down' : 'flat'">
        累计 {{ delta > 0 ? '+' : '' }}{{ num(delta) }} kg
      </span>
    </div>
    <svg :viewBox="`0 0 ${W} ${H}`" class="chart-svg" preserveAspectRatio="xMidYMid meet">
      <defs>
        <linearGradient id="wcFill" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="#ff5a2f" stop-opacity="0.22" />
          <stop offset="100%" stop-color="#ff5a2f" stop-opacity="0" />
        </linearGradient>
      </defs>
      <g class="grid">
        <line
          v-for="t in chart.ticks"
          :key="'g' + t.y"
          :x1="PAD.l"
          :y1="t.y"
          :x2="W - PAD.r"
          :y2="t.y"
        />
        <text
          v-for="t in chart.ticks"
          :key="'t' + t.y"
          :x="PAD.l"
          :y="t.y - 3"
          class="tick-text"
        >{{ num(t.v) }}</text>
      </g>
      <path :d="chart.area" fill="url(#wcFill)" />
      <path :d="chart.line" fill="none" stroke="#ff5a2f" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
      <g>
        <circle
          v-for="(p, i) in chart.xy"
          :key="'p' + i"
          :cx="p.x"
          :cy="p.y"
          r="3"
          class="pt"
          :class="{ last: i === chart.xy.length - 1 }"
        />
      </g>
      <g class="x-labels">
        <text :x="chart.first.x" :y="H - 6" text-anchor="middle" class="tick-text">{{ chart.first.date.slice(5) }}</text>
        <text :x="chart.latest.x" :y="H - 6" text-anchor="middle" class="tick-text">{{ chart.latest.date.slice(5) }}</text>
      </g>
    </svg>
  </div>
  <div v-else class="empty">记下第一次体重，这里就会出现趋势曲线</div>
</template>

<style scoped>
.body-chart {
  margin-top: 4px;
}
.chart-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 4px;
}
.chart-head .up {
  color: var(--ok);
}
.chart-head .down {
  color: var(--brand-deep);
}
.chart-head .flat {
  color: var(--muted);
}
.chart-svg {
  width: 100%;
  height: auto;
  display: block;
}
.grid line {
  stroke: var(--line);
  stroke-width: 1;
}
.tick-text {
  font-size: 10px;
  fill: var(--muted);
}
.pt {
  fill: #fff;
  stroke: #ff5a2f;
  stroke-width: 1.6;
}
.pt.last {
  fill: #ff5a2f;
}
</style>
