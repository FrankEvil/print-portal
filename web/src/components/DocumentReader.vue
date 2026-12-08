<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { PDFDocumentProxy, RenderTask } from 'pdfjs-dist'

const BASE_PAGE_WIDTH = 720

const props = withDefaults(defineProps<{
  doc: PDFDocumentProxy | null
  pageCount: number
  selectedPages: number[]
  grayscale?: boolean
  initialPage?: number
  initialScrollTop?: number
  loading?: boolean
  error?: string
}>(), {
  grayscale: false,
  initialPage: 1,
  initialScrollTop: 0,
  loading: false,
  error: '',
})

const emit = defineEmits<{
  (event: 'toggle-page', page: number): void
  (event: 'current-page', page: number): void
  (event: 'scroll', top: number): void
}>()

const scroller = ref<HTMLElement | null>(null)
const zoom = ref(1)
const showThumbnails = ref(true)
const onlySelected = ref(false)
const currentPage = ref(props.initialPage)
const pageAspect = ref(210 / 297)
const renderError = ref('')

const pageElements = new Map<number, HTMLElement>()
const canvases = new Map<number, HTMLCanvasElement>()
const renderedZoom = new Map<number, number>()
const activeTasks = new Map<number, RenderTask>()
const visiblePages = new Set<number>()

let observer: IntersectionObserver | null = null
let renderToken = 0
let scrollFrame = 0

const pagesToShow = computed<number[]>(() => {
  const total = Math.max(0, props.pageCount)
  if (onlySelected.value) return [...props.selectedPages].sort((a, b) => a - b)
  return Array.from({ length: total }, (_, index) => index + 1)
})

const selectedSet = computed(() => new Set(props.selectedPages))
const displayError = computed(() => props.error || renderError.value)
const pageCardStyle = computed(() => {
  const width = Math.round(BASE_PAGE_WIDTH * zoom.value)
  const minHeight = Math.round(width / Math.max(0.2, pageAspect.value))
  return {
    width: `${width}px`,
    minHeight: `${minHeight}px`,
  }
})

function isSelected(page: number): boolean {
  return selectedSet.value.has(page)
}

function setPageEl(page: number, el: unknown) {
  if (el instanceof HTMLElement) {
    pageElements.set(page, el)
  } else {
    pageElements.delete(page)
    visiblePages.delete(page)
  }
}

function setCanvas(page: number, el: unknown) {
  if (el instanceof HTMLCanvasElement) {
    canvases.set(page, el)
  } else {
    cancelPageTask(page)
    canvases.delete(page)
    renderedZoom.delete(page)
  }
}

function cancelPageTask(page: number) {
  const task = activeTasks.get(page)
  if (!task) return
  activeTasks.delete(page)
  try {
    task.cancel()
  } catch {
    // 已结束的任务无需处理
  }
}

function cancelAllTasks() {
  for (const page of Array.from(activeTasks.keys())) {
    cancelPageTask(page)
  }
}

async function detectPageAspect(doc: PDFDocumentProxy | null, token: number): Promise<void> {
  if (!doc) return
  try {
    const first = await doc.getPage(1)
    if (token !== renderToken) return
    const viewport = first.getViewport({ scale: 1 })
    if (viewport.width > 0 && viewport.height > 0) {
      pageAspect.value = viewport.width / viewport.height
    }
  } catch {
    // 保留默认 A4 比例
  }
}

async function renderPage(pageNo: number, token: number): Promise<void> {
  const doc = props.doc
  const canvas = canvases.get(pageNo)
  if (!doc || !canvas || token !== renderToken) return
  if (renderedZoom.get(pageNo) === zoom.value) return

  cancelPageTask(pageNo)
  try {
    const page = await doc.getPage(pageNo)
    if (token !== renderToken || canvases.get(pageNo) !== canvas) return
    const base = page.getViewport({ scale: 1 })
    const cssWidth = Math.max(1, Math.round(BASE_PAGE_WIDTH * zoom.value))
    const scale = (cssWidth / base.width) * Math.min(window.devicePixelRatio || 1, 2)
    const viewport = page.getViewport({ scale })
    canvas.width = Math.max(1, Math.floor(viewport.width))
    canvas.height = Math.max(1, Math.floor(viewport.height))
    const context = canvas.getContext('2d')
    if (!context) return
    context.fillStyle = '#fff'
    context.fillRect(0, 0, canvas.width, canvas.height)
    const task = page.render({ canvasContext: context, viewport })
    activeTasks.set(pageNo, task)
    await task.promise
    if (activeTasks.get(pageNo) === task) activeTasks.delete(pageNo)
    if (token === renderToken && canvases.get(pageNo) === canvas) {
      renderedZoom.set(pageNo, zoom.value)
      renderError.value = ''
    }
  } catch (err) {
    const name = (err as { name?: string })?.name
    if (name === 'RenderingCancelledException' || token !== renderToken) return
    console.warn(`[DocumentReader] 第 ${pageNo} 页渲染失败`, err)
    renderError.value = (err as Error)?.message || '阅读视图渲染失败'
  }
}

function renderVisiblePages(token: number) {
  if (!props.doc || token !== renderToken) return
  const targets = visiblePages.size > 0
    ? Array.from(visiblePages).sort((a, b) => a - b)
    : pagesToShow.value.slice(0, 3)
  for (const page of targets) {
    if (pagesToShow.value.includes(page)) {
      void renderPage(page, token)
    }
  }
}

function rebuildObserver() {
  observer?.disconnect()
  observer = null
  const root = scroller.value
  if (!root || typeof IntersectionObserver === 'undefined') {
    for (const page of pagesToShow.value) visiblePages.add(page)
    renderVisiblePages(renderToken)
    return
  }
  visiblePages.clear()
  observer = new IntersectionObserver(
    (entries) => {
      const token = renderToken
      for (const entry of entries) {
        const page = Number((entry.target as HTMLElement).dataset.page || 0)
        if (!page) continue
        if (entry.isIntersecting) {
          visiblePages.add(page)
          void renderPage(page, token)
        } else {
          visiblePages.delete(page)
        }
      }
    },
    { root, rootMargin: '450px 0px', threshold: 0.01 },
  )
  for (const page of pagesToShow.value) {
    const el = pageElements.get(page)
    if (el) observer.observe(el)
  }
}

async function resetAndRender(resetAspect = false): Promise<void> {
  const token = ++renderToken
  cancelAllTasks()
  renderedZoom.clear()
  renderError.value = ''
  if (resetAspect) await detectPageAspect(props.doc, token)
  if (token !== renderToken) return
  await nextTick()
  if (token !== renderToken) return
  rebuildObserver()
  renderVisiblePages(token)
}

function zoomIn() {
  zoom.value = Math.min(2.5, Number((zoom.value + 0.15).toFixed(2)))
}

function zoomOut() {
  zoom.value = Math.max(0.4, Number((zoom.value - 0.15).toFixed(2)))
}

function fitWidth() {
  const width = scroller.value?.clientWidth || 800
  zoom.value = Math.max(0.4, Math.min(2.5, Number(((width - 56) / BASE_PAGE_WIDTH).toFixed(2))))
}

function jumpToPage(page: number) {
  const target = pageElements.get(page)
  if (target && scroller.value) {
    scroller.value.scrollTop = target.offsetTop - scroller.value.offsetTop - 16
  }
  currentPage.value = page
  emit('current-page', page)
  void renderPage(page, renderToken)
}

function onScrollerScroll() {
  if (scrollFrame) return
  scrollFrame = window.requestAnimationFrame(() => {
    scrollFrame = 0
    const root = scroller.value
    if (!root) return
    emit('scroll', root.scrollTop)
    let closest = currentPage.value
    let distance = Number.POSITIVE_INFINITY
    for (const [page, el] of pageElements) {
      const d = Math.abs(el.offsetTop - root.offsetTop - root.scrollTop)
      if (d < distance) {
        distance = d
        closest = page
      }
    }
    if (closest !== currentPage.value) {
      currentPage.value = closest
      emit('current-page', closest)
    }
  })
}

watch(() => props.doc, () => {
  void resetAndRender(true)
})

watch([() => props.pageCount, zoom], () => {
  void resetAndRender(false)
})

watch(onlySelected, async () => {
  await nextTick()
  rebuildObserver()
  renderVisiblePages(renderToken)
})

watch(() => props.selectedPages.join(','), async () => {
  if (!onlySelected.value) return
  await nextTick()
  rebuildObserver()
  renderVisiblePages(renderToken)
})

watch(() => props.initialPage, (page) => {
  currentPage.value = page
})

onMounted(async () => {
  const width = scroller.value?.clientWidth || 0
  if (width > 0 && width - 56 < BASE_PAGE_WIDTH) {
    fitWidth()
  }
  await resetAndRender(true)
  await nextTick()
  if (props.initialPage > 1) jumpToPage(props.initialPage)
  else if (scroller.value && props.initialScrollTop) scroller.value.scrollTop = props.initialScrollTop
})

onBeforeUnmount(() => {
  renderToken++
  cancelAllTasks()
  observer?.disconnect()
  observer = null
  if (scrollFrame) window.cancelAnimationFrame(scrollFrame)
})
</script>

<template>
  <div class="reader">
    <div class="reader-toolbar">
      <div class="reader-toolbar-left">
        <button class="reader-icon-btn" type="button" title="缩小" @click="zoomOut">−</button>
        <span class="reader-zoom">{{ Math.round(zoom * 100) }}%</span>
        <button class="reader-icon-btn" type="button" title="放大" @click="zoomIn">＋</button>
        <button class="reader-text-btn" type="button" @click="fitWidth">适应宽度</button>
      </div>
      <div class="reader-toolbar-right">
        <span class="reader-page-indicator">{{ currentPage }} / {{ pageCount }}</span>
        <button class="reader-text-btn reader-thumbs-toggle" :class="{ active: showThumbnails }" type="button" @click="showThumbnails = !showThumbnails">缩略图</button>
        <button class="reader-text-btn" :class="{ active: onlySelected }" type="button" @click="onlySelected = !onlySelected">只看已选</button>
      </div>
    </div>

    <div class="reader-body">
      <aside v-if="showThumbnails" class="reader-thumbs">
        <button
          v-for="page in pagesToShow"
          :key="`thumb-${page}`"
          type="button"
          class="reader-thumb"
          :class="{ active: page === currentPage, selected: isSelected(page) }"
          @click="jumpToPage(page)"
        >
          <span class="reader-thumb-paper">
            <span class="reader-thumb-line"></span>
            <span class="reader-thumb-line"></span>
            <span class="reader-thumb-line short"></span>
          </span>
          <span class="reader-thumb-label">
            {{ page }}
            <i v-if="isSelected(page)" class="reader-thumb-dot"></i>
          </span>
        </button>
      </aside>

      <div ref="scroller" class="reader-scroll" @scroll="onScrollerScroll">
        <div v-if="loading && !pagesToShow.length" class="reader-state">正在准备阅读视图…</div>
        <div v-else-if="displayError" class="reader-state error">{{ displayError }}</div>
        <div v-else-if="!pagesToShow.length" class="reader-state">
          {{ onlySelected && pageCount > 0 ? '尚未选择任何打印页' : '暂无可阅读页面' }}
        </div>

        <div
          v-for="page in pagesToShow"
          :key="`page-${page}`"
          :ref="(el) => setPageEl(page, el)"
          :data-page="page"
          class="reader-page"
          :class="{ 'is-selected': isSelected(page), grayscale }"
          :style="pageCardStyle"
        >
          <canvas :ref="(el) => setCanvas(page, el)" class="reader-canvas"></canvas>
          <div class="reader-page-actions">
            <span class="reader-page-no">第 {{ page }} 页</span>
            <span v-if="isSelected(page)" class="reader-page-state selected">纳入打印</span>
            <span v-else class="reader-page-state">不打印</span>
            <button type="button" class="reader-page-toggle" @click="emit('toggle-page', page)">
              {{ isSelected(page) ? '取消此页' : '纳入打印' }}
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
