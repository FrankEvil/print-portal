<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { adminToken } from '../api'

const props = withDefaults(defineProps<{
  src: string
  paperWidthMm: number
  paperHeightMm: number
  grayscale?: boolean
  cuts: number[]
  marginMm: number
}>(), {
  grayscale: false,
})

const emit = defineEmits<{
  (event: 'update:cuts', value: number[]): void
  (event: 'update:marginMm', value: number): void
  (event: 'meta', value: { width: number; height: number }): void
}>()

const tab = ref<'edit' | 'preview'>('edit')
const stageEl = ref<HTMLElement | null>(null)
const displaySrc = ref('')
let ownBlobUrl = ''
const naturalSize = ref({ width: 0, height: 0 })
const draggingIndex = ref<number | null>(null)
const addMode = ref(false)
const previewDataUrls = ref<string[]>([])
let loadedImg: HTMLImageElement | null = null
let rowEnergies: Float32Array | null = null
let energyHeight = 0

const pageCount = computed(() => props.cuts.length + 1)

const segments = computed(() => {
  const stops = [0, ...props.cuts, 1]
  return stops.slice(0, -1).map((start, index) => ({
    index,
    start,
    end: stops[index + 1],
  }))
})

const paperAspect = computed(() => `${props.paperWidthMm} / ${props.paperHeightMm}`)

async function resolveImageUrl(rawSrc: string): Promise<string> {
  if (ownBlobUrl) {
    URL.revokeObjectURL(ownBlobUrl)
    ownBlobUrl = ''
  }
  if (!rawSrc) return ''
  // NAS 图片地址在 token 模式下需要携带 X-Admin-Token 请求头，转为本地 Blob URL 以便 Canvas 读取像素
  if (!rawSrc.startsWith('blob:') && !rawSrc.startsWith('data:')) {
    const headers: Record<string, string> = {}
    if (adminToken.value) headers['X-Admin-Token'] = adminToken.value
    const res = await fetch(rawSrc, { headers })
    if (!res.ok) throw new Error(`加载图片失败：HTTP ${res.status}`)
    const blob = await res.blob()
    ownBlobUrl = URL.createObjectURL(blob)
    return ownBlobUrl
  }
  return rawSrc
}

function buildRowEnergies(img: HTMLImageElement) {
  const maxW = 480
  const scale = Math.min(1, maxW / Math.max(1, img.naturalWidth))
  const w = Math.max(1, Math.round(img.naturalWidth * scale))
  const h = Math.max(1, Math.round(img.naturalHeight * scale))
  const canvas = document.createElement('canvas')
  canvas.width = w
  canvas.height = h
  const ctx = canvas.getContext('2d', { willReadFrequently: true })
  if (!ctx) {
    rowEnergies = null
    energyHeight = 0
    return
  }
  ctx.fillStyle = '#fff'
  ctx.fillRect(0, 0, w, h)
  ctx.drawImage(img, 0, 0, w, h)
  const data = ctx.getImageData(0, 0, w, h).data
  const energies = new Float32Array(h)
  // 每行计算邻接像素亮度梯度 + 偏离白色程度，纯白/纯底色空白行得分最低
  for (let y = 0; y < h; y++) {
    let diffSum = 0
    let darkSum = 0
    let prevLuma = 255
    const rowOffset = y * w * 4
    for (let x = 0; x < w; x++) {
      const idx = rowOffset + x * 4
      const luma = 0.299 * data[idx] + 0.587 * data[idx + 1] + 0.114 * data[idx + 2]
      if (x > 0) diffSum += Math.abs(luma - prevLuma)
      darkSum += 255 - luma
      prevLuma = luma
    }
    energies[y] = (diffSum / Math.max(1, w - 1)) * 2.5 + (darkSum / w) * 0.35
  }
  rowEnergies = energies
  energyHeight = h
}

function snapToBlankRow(ratio: number, halfWindowRatio: number): number {
  if (!rowEnergies || energyHeight <= 4) return ratio
  const center = Math.round(ratio * (energyHeight - 1))
  const radius = Math.max(4, Math.round(halfWindowRatio * energyHeight))
  const minY = Math.max(2, center - radius)
  const maxY = Math.min(energyHeight - 3, center + radius)
  let bestY = center
  let bestScore = Number.POSITIVE_INFINITY
  for (let y = minY; y <= maxY; y++) {
    // 叠加 3 行窗口平滑，优先落在至少 3px 连续空白缝隙中，并轻微偏好接近目标位置
    const windowEnergy = (rowEnergies[y - 1] + rowEnergies[y] * 2 + rowEnergies[y + 1]) / 4
    const distPenalty = (Math.abs(y - center) / Math.max(1, radius)) * 3.0
    const score = windowEnergy + distPenalty
    if (score < bestScore) {
      bestScore = score
      bestY = y
    }
  }
  return Number((bestY / energyHeight).toFixed(4))
}

function autoSplit(smartSnap = true) {
  const { width, height } = naturalSize.value
  if (!width || !height) return
  const printableW = Math.max(10, props.paperWidthMm - props.marginMm * 2)
  const printableH = Math.max(10, props.paperHeightMm - props.marginMm * 2)
  const sliceH = width * (printableH / printableW)
  if (sliceH <= 0 || height <= sliceH * 1.05) {
    emit('update:cuts', [])
    return
  }
  const pages = Math.ceil(height / sliceH)
  const next: number[] = []
  const halfWindow = (sliceH / height) * 0.08
  for (let i = 1; i < pages; i++) {
    const raw = (i * sliceH) / height
    if (raw <= 0.02 || raw >= 0.98) continue
    const snapped = smartSnap ? snapToBlankRow(raw, halfWindow) : Number(raw.toFixed(4))
    const prev = next[next.length - 1] ?? 0
    if (snapped > prev + 0.03 && snapped < 0.98) {
      next.push(snapped)
    }
  }
  emit('update:cuts', next)
}

function addCutInLongestSegment() {
  let bestStart = 0
  let bestEnd = 1
  for (const seg of segments.value) {
    if (seg.end - seg.start > bestEnd - bestStart) {
      bestStart = seg.start
      bestEnd = seg.end
    }
  }
  if (bestEnd - bestStart < 0.06) return
  const mid = snapToBlankRow((bestStart + bestEnd) / 2, (bestEnd - bestStart) * 0.15)
  const next = [...props.cuts, mid].sort((a, b) => a - b)
  emit('update:cuts', next)
}

function removeCut(index: number) {
  const next = props.cuts.filter((_, i) => i !== index)
  emit('update:cuts', next)
}

function onStageClick(event: MouseEvent) {
  if (!addMode.value || !stageEl.value) return
  const rect = stageEl.value.getBoundingClientRect()
  if (rect.height <= 0) return
  const ratio = Number(Math.max(0.02, Math.min(0.98, (event.clientY - rect.top) / rect.height)).toFixed(4))
  if (props.cuts.some((c) => Math.abs(c - ratio) < 0.02)) return
  emit('update:cuts', [...props.cuts, ratio].sort((a, b) => a - b))
  addMode.value = false
}

function startDrag(index: number, event: PointerEvent) {
  event.stopPropagation()
  event.preventDefault()
  draggingIndex.value = index
  window.addEventListener('pointermove', onPointerMove)
  window.addEventListener('pointerup', stopDrag)
  window.addEventListener('pointercancel', stopDrag)
}

function onPointerMove(event: PointerEvent) {
  const idx = draggingIndex.value
  const stage = stageEl.value
  if (idx === null || !stage) return
  const rect = stage.getBoundingClientRect()
  if (rect.height <= 0) return
  const prev = idx > 0 ? props.cuts[idx - 1] + 0.025 : 0.02
  const nextBound = idx < props.cuts.length - 1 ? props.cuts[idx + 1] - 0.025 : 0.98
  const raw = (event.clientY - rect.top) / rect.height
  const clamped = Number(Math.max(prev, Math.min(nextBound, raw)).toFixed(4))
  const updated = [...props.cuts]
  updated[idx] = clamped
  emit('update:cuts', updated)
}

function stopDrag() {
  draggingIndex.value = null
  window.removeEventListener('pointermove', onPointerMove)
  window.removeEventListener('pointerup', stopDrag)
  window.removeEventListener('pointercancel', stopDrag)
}

function rebuildPreviewPages() {
  const img = loadedImg
  if (!img || !img.naturalWidth || !img.naturalHeight) {
    previewDataUrls.value = []
    return
  }
  const outW = 420
  const outH = Math.round(outW * (props.paperHeightMm / Math.max(1, props.paperWidthMm)))
  const marginPx = Math.round((props.marginMm / Math.max(1, props.paperWidthMm)) * outW)
  const boxW = Math.max(10, outW - marginPx * 2)
  const boxH = Math.max(10, outH - marginPx * 2)
  const urls: string[] = []
  for (const seg of segments.value) {
    const sy = Math.round(seg.start * img.naturalHeight)
    const sh = Math.max(1, Math.round((seg.end - seg.start) * img.naturalHeight))
    const canvas = document.createElement('canvas')
    canvas.width = outW
    canvas.height = outH
    const ctx = canvas.getContext('2d')
    if (!ctx) continue
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, outW, outH)
    const scale = Math.min(boxW / img.naturalWidth, boxH / sh)
    const dw = Math.round(img.naturalWidth * scale)
    const dh = Math.round(sh * scale)
    const dx = marginPx + Math.round((boxW - dw) / 2)
    ctx.drawImage(img, 0, sy, img.naturalWidth, sh, dx, marginPx, dw, dh)
    urls.push(canvas.toDataURL('image/jpeg', 0.85))
  }
  previewDataUrls.value = urls
}

async function loadImage() {
  loadedImg = null
  rowEnergies = null
  energyHeight = 0
  previewDataUrls.value = []
  try {
    const resolved = await resolveImageUrl(props.src)
    displaySrc.value = resolved
    if (!resolved) return
    const img = new Image()
    img.crossOrigin = 'anonymous'
    await new Promise<void>((resolve, reject) => {
      img.onload = () => resolve()
      img.onerror = () => reject(new Error('图片解码失败'))
      img.src = resolved
    })
    loadedImg = img
    naturalSize.value = { width: img.naturalWidth, height: img.naturalHeight }
    emit('meta', { width: img.naturalWidth, height: img.naturalHeight })
    buildRowEnergies(img)
    if (!props.cuts.length) {
      autoSplit(true)
    } else if (tab.value === 'preview') {
      rebuildPreviewPages()
    }
  } catch {
    displaySrc.value = props.src
  }
}

watch(() => props.src, () => {
  void loadImage()
}, { immediate: true })

watch([() => props.cuts.join(','), () => props.marginMm, () => props.paperWidthMm, () => props.paperHeightMm, tab], () => {
  if (tab.value === 'preview') rebuildPreviewPages()
})

onBeforeUnmount(() => {
  stopDrag()
  if (ownBlobUrl) URL.revokeObjectURL(ownBlobUrl)
})
</script>

<template>
  <div class="long-splitter">
    <div class="long-splitter-bar">
      <div class="long-splitter-tabs">
        <button type="button" :class="{ active: tab === 'edit' }" @click="tab = 'edit'">拖动分页线</button>
        <button type="button" :class="{ active: tab === 'preview' }" @click="tab = 'preview'">分页预览（{{ pageCount }} 页）</button>
      </div>
      <div class="long-splitter-tools">
        <label class="long-margin-select">
          <span>页边距</span>
          <select :value="marginMm" class="select select-compact" @change="emit('update:marginMm', Number(($event.target as HTMLSelectElement).value))">
            <option :value="0">0 mm</option>
            <option :value="5">5 mm</option>
            <option :value="8">8 mm</option>
            <option :value="12">12 mm</option>
          </select>
        </label>
        <button type="button" class="reader-text-btn" @click="autoSplit(true)">自动避字分页</button>
        <button type="button" class="reader-text-btn" @click="addCutInLongestSegment">＋ 加分页线</button>
        <button type="button" class="reader-text-btn" :class="{ active: addMode }" @click="addMode = !addMode">
          {{ addMode ? '点图插入中…' : '点图插线' }}
        </button>
      </div>
    </div>

    <div v-if="tab === 'edit'" class="long-splitter-scroll">
      <p class="long-splitter-hint">
        上下拖动红色分页线微调切割位置（已自动尝试避开文字行）· 共切成 <strong>{{ pageCount }}</strong> 页
        <template v-if="naturalSize.width"> · 原图 {{ naturalSize.width }} × {{ naturalSize.height }} px</template>
      </p>
      <div
        ref="stageEl"
        class="long-stage"
        :class="{ 'is-adding': addMode }"
        @click="onStageClick"
      >
        <img v-if="displaySrc" :src="displaySrc" alt="长图分页编辑" class="long-stage-img" :class="{ grayscale }" draggable="false" />
        <div
          v-for="seg in segments"
          :key="`seg-${seg.index}`"
          class="long-seg-badge"
          :style="{ top: `${seg.start * 100}%` }"
        >
          第 {{ seg.index + 1 }} 页
        </div>
        <div
          v-for="(cut, idx) in cuts"
          :key="`cut-${idx}`"
          class="long-cut-line"
          :class="{ dragging: draggingIndex === idx }"
          :style="{ top: `${cut * 100}%` }"
          @pointerdown="startDrag(idx, $event)"
        >
          <span class="long-cut-handle">
            <span>↕ 第 {{ idx + 1 }} / {{ idx + 2 }} 页分界</span>
            <button type="button" class="long-cut-del" title="删除分页线" @pointerdown.stop @click.stop="removeCut(idx)">×</button>
          </span>
        </div>
      </div>
    </div>

    <div v-else class="long-preview-grid">
      <div v-for="(url, idx) in previewDataUrls" :key="`lp-${idx}`" class="long-preview-card" :style="{ aspectRatio: paperAspect }">
        <img :src="url" :alt="`第 ${idx + 1} 页`" class="long-preview-img" :class="{ grayscale }" />
        <span class="long-preview-label">第 {{ idx + 1 }} 页 / 共 {{ previewDataUrls.length }} 页</span>
      </div>
    </div>
  </div>
</template>
