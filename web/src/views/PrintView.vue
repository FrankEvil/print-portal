<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import type { PDFDocumentProxy } from 'pdfjs-dist'
import { TrimApp } from '@trimjs/web-app'
import { adminToken, api, apiUrl, ApiRequestError } from '../api'
import { toast } from '../toast'
import type { Job, LayoutGeometry, PaperArea, PPDOption, Printer } from '../types'
import { formatJobParams } from '../jobDisplay'
import { mergeById, createPoller, type TaskOptions } from '../utils/refresh'
import StatusBadge from '../components/StatusBadge.vue'
import DocumentReader from '../components/DocumentReader.vue'
import LongImageSplitter from '../components/LongImageSplitter.vue'
import IdCardPrintPanel from '../components/IdCardPrintPanel.vue'
import InvoicePrintPanel from '../components/InvoicePrintPanel.vue'
import ImagePrintPanel from '../components/ImagePrintPanel.vue'
import BookletPrintPanel from '../components/BookletPrintPanel.vue'
import { isPdfPasswordError, usePdfPreview } from '../composables/usePdfPreview'

type PreviewView = 'reading' | 'sheet'
type ParamIntent = 'source-pages' | 'sheet-layout' | 'appearance' | 'meta'

const previewView = ref<PreviewView>('reading')
const manualViewUntil = ref(0)
const readerState = ref({ page: 1, scrollTop: 0 })
const duplexSide = ref<'all' | 'front' | 'back'>('all')
const pdfPreview = usePdfPreview()

const printMode = ref<'document' | 'idcard' | 'invoice' | 'photos' | 'booklet'>('document')
const printers = ref<Printer[]>([])
const selectedPrinter = ref<number | null>(null)
const ppdOptions = ref<PPDOption[]>([])
const paperAreas = ref<PaperArea[]>([])
const file = ref<File | null>(null)
const nasPath = ref('')
const nasPicking = ref(false)
const authMode = ref<'token' | 'fnos'>('token')
const fileUrl = ref('')
const dragging = ref(false)
const submitting = ref(false)
const jobs = ref<Job[]>([])
const pageCount = ref<number | null>(null)
const previewUrl = ref('')
const readerDoc = shallowRef<PDFDocumentProxy | null>(null)
const readerUrl = ref('')
const excelFitWidth = ref(true)
const pdfPassword = ref('')
const pdfPasswordInput = ref('')
const pdfPasswordPrompt = ref<'none' | 'required' | 'incorrect'>('none')
const longImageMode = ref(false)
const longImageCuts = ref<number[]>([])
const longImageMarginMm = ref(8)
const imageDims = ref<{ width: number; height: number } | null>(null)
const previewLoading = ref(false)
const previewError = ref('')
const previewProgress = ref({ done: 0, total: 0, stage: '' })
const uploadProgress = ref(0)
const previewGeometry = ref<LayoutGeometry | null>(null)
const previewSheetUrls = ref<Record<number, string>>({})
let previewBuildToken = 0
let readerLoadToken = 0
let selectionExplicitEmpty = false
let syncingPageRange = false
const selectedPages = ref<number[]>([])
const extraPPDOptions = ref<Record<string, string>>({})
let nasReaderSessionId = ''
let nasReaderSessionPromise: Promise<string> | null = null
let previewSessionId = ''
let previewSessionPromise: Promise<string> | null = null

const form = ref({
  page_range: '',
  page_parity: 'all',
  output_order: 'normal',
  duplex: 'one-sided',
  copies: 1,
  paper_size: 'A4',
  orientation: 'portrait',
  color_mode: 'monochrome',
  scaling: 'auto',
})

const layout = ref({
  pages_per_sheet: 1,
  direction: 'lrtb',
  border: false,
  reverse: false,
  flip_horizontal: false,
})

const nasName = computed(() => nasPath.value.split(/[\\/]/).pop() || '')
const nasPreviewUrl = computed(() => nasPath.value ? apiUrl(`/api/nas/preview?path=${encodeURIComponent(nasPath.value)}`) : '')
const isNasPdf = computed(() => nasPath.value.toLowerCase().endsWith('.pdf'))
const isNasImage = computed(() => ['.jpg', '.jpeg', '.png', '.webp'].some((ext) => nasPath.value.toLowerCase().endsWith(ext)))
const isPdf = computed(() => !!(file.value && file.value.name.toLowerCase().endsWith('.pdf')))
const isExcel = computed(() => {
  const n = (file.value?.name || nasPath.value || '').toLowerCase()
  return ['.xlsx', '.xls', '.ods'].some((ext) => n.endsWith(ext))
})
const showPageRange = computed(() => (!isImage.value && !isNasImage.value) || longImageMode.value)
const isTallImage = computed(() => !!(imageDims.value && imageDims.value.width > 0 && imageDims.value.height / imageDims.value.width >= 2.0))
const paperPhysicalSize = computed(() => {
  let [width, height] = paperSizeMm[form.value.paper_size] || paperSizeMm.A4
  if (form.value.orientation === 'landscape') [width, height] = [height, width]
  return { width, height }
})
const isImage = computed(() => {
  const n = file.value?.name.toLowerCase() || ''
  return ['.jpg', '.jpeg', '.png', '.webp'].some((ext) => n.endsWith(ext))
})
const hasPrinters = computed(() => printers.value.length > 0)

const paperChoices = computed(() => {
  const opt = ppdOptions.value.find((o) => o.keyword === 'PageSize' || /page size/i.test(o.text))
  if (opt && opt.choices.length) return opt.choices
  return ['A4', 'A5', 'Letter']
})

const paperSizeMm: Record<string, [number, number]> = {
  A4: [210, 297],
  A5: [148, 210],
  A6: [105, 148],
  B5: [176, 250],
  B6: [125, 176],
  L: [89, 127],
  Postcard: [100, 148],
  TPostcard: [148, 100],
  ENV10: [105, 241],
  EnvDL: [110, 220],
  ENVC6: [114, 162],
  Letter: [216, 279],
  Legal: [216, 356],
}

const currentPaperArea = computed<PaperArea | null>(() => {
  const area = paperAreas.value.find((item) => item.page_size === form.value.paper_size)
  if (!area) return null
  if (form.value.orientation === 'landscape') {
    return {
      ...area,
      width: area.height,
      height: area.width,
      left: area.bottom,
      right: area.top,
      bottom: area.right,
      top: area.left,
    }
  }
  return area
})

const printablePaperSize = computed<[number, number]>(() => {
  const area = currentPaperArea.value
  if (!area) return paperSizeMm[form.value.paper_size] || paperSizeMm.A4
  return [
    Math.max(1, area.width - area.left - area.right),
    Math.max(1, area.height - area.bottom - area.top),
  ]
})

const previewAspect = computed(() => {
  let [width, height] = paperSizeMm[form.value.paper_size] || paperSizeMm.A4
  if (form.value.orientation === 'landscape') [width, height] = [height, width]
  return `${width} / ${height}`
})

const previewSheetAspect = computed(() => previewAspect.value)

const previewFilter = computed(() => form.value.color_mode === 'monochrome' ? 'grayscale(1)' : 'none')

const previewObjectFit = computed(() => {
  switch (form.value.scaling) {
    case 'fill': return 'cover'
    case 'none': return 'none'
    default: return 'contain'
  }
})

const previewLabel = computed(() => {
  const orientation = form.value.orientation === 'landscape' ? '横向' : '纵向'
  const color = form.value.color_mode === 'color' ? '彩色' : '黑白'
  const duplex = form.value.duplex === 'one-sided' ? '单面' : '双面'
  const scaling = { auto: '自动', fit: '适应页面', fill: '填满页面', none: '原始大小' }[form.value.scaling] || form.value.scaling
  return `${form.value.paper_size} · ${orientation} · ${color} · ${duplex} · ${scaling}`
})

const previewPage = computed(() => {
  const match = form.value.page_range.match(/\d+/)
  return match ? Number(match[0]) : 1
})

const previewSheets = computed(() => previewGeometry.value?.sheets || [])
const visiblePreviewSheets = computed(() => {
  const sheets = previewSheets.value
  if (form.value.duplex === 'one-sided' || duplexSide.value === 'all') return sheets
  return sheets.filter((sheet) => (duplexSide.value === 'front' ? sheet.index % 2 === 0 : sheet.index % 2 === 1))
})

function formatSheetLabel(sheetIndex: number): string {
  if (form.value.duplex !== 'one-sided') {
    const physicalSheet = Math.floor(sheetIndex / 2) + 1
    const side = sheetIndex % 2 === 0 ? '正面' : '背面'
    return `第 ${physicalSheet} 张 · ${side}`
  }
  return `第 ${sheetIndex + 1} 张（共 ${previewSheets.value.length} 张）`
}

function formatSinglePageLabel(sheetIndex: number, page: number): string {
  if (form.value.duplex !== 'one-sided') {
    const physicalSheet = Math.floor(sheetIndex / 2) + 1
    const side = sheetIndex % 2 === 0 ? '正面' : '背面'
    return `第 ${page} 页（第 ${physicalSheet} 张${side}）`
  }
  return `第 ${page} 页`
}

function switchView(view: PreviewView, source: 'manual' | 'auto') {
  if (previewView.value !== view) previewView.value = view
  if (source === 'manual') manualViewUntil.value = Date.now() + 8000
}

function maybeSwitchView(intent: ParamIntent) {
  if (Date.now() < manualViewUntil.value) return
  if (intent === 'source-pages') switchView('reading', 'auto')
  if (intent === 'sheet-layout') switchView('sheet', 'auto')
}

let pageRangeTimer: number | undefined

function onParamChange(intent: ParamIntent) {
  if (intent === 'source-pages') {
    if (pageRangeTimer) window.clearTimeout(pageRangeTimer)
    pageRangeTimer = window.setTimeout(() => {
      pageRangeTimer = undefined
      refreshPreview()
      maybeSwitchView(intent)
    }, 300)
    return
  }
  refreshPreview()
  maybeSwitchView(intent)
}

const canSelectPages = computed(() => !isImage.value && !isNasImage.value && (pageCount.value || 0) > 0)

function onPreviewImageLoad(e: Event) {
  const img = e.target as HTMLImageElement | null
  if (!img || !img.naturalWidth || !img.naturalHeight) return
  imageDims.value = { width: img.naturalWidth, height: img.naturalHeight }
}

function toggleLongImageMode(enable: boolean) {
  longImageMode.value = enable
  if (enable) {
    pageCount.value = longImageCuts.value.length + 1
  } else {
    pageCount.value = 1
    form.value.page_range = ''
    form.value.page_parity = 'all'
  }
}

const hasSelectedPages = computed(() => {
  if (!canSelectPages.value) return true
  return selectedPages.value.length > 0
})

const layoutOptionsPayload = computed(() => ({
  ...layout.value,
  orientation: form.value.orientation,
}))

// clearSheets drops the drawn sheets but keeps the open document, so a print
// parameter change can redraw without re-fetching anything.
function clearSheets() {
  for (const url of Object.values(previewSheetUrls.value)) {
    if (url.startsWith('blob:')) URL.revokeObjectURL(url)
  }
  previewSheetUrls.value = {}
  previewGeometry.value = null
}

// clearPdfPages drops the document too. Only a file change needs this.
function clearPdfPages() {
  readerLoadToken++
  void closePreviewDoc()
  readerDoc.value = null
  clearSheets()
  selectedPages.value = []
  selectionExplicitEmpty = false
}

function compactPages(pages: number[]): string {
  const sorted = [...new Set(pages)].sort((a, b) => a - b)
  const parts: string[] = []
  let start = sorted[0]
  let prev = sorted[0]
  for (let i = 1; i <= sorted.length; i++) {
    const current = sorted[i]
    if (current !== undefined && current === prev + 1) {
      prev = current
      continue
    }
    if (start !== undefined) {
      parts.push(prev === start ? `${start}` : `${start}-${prev}`)
    }
    start = current
    prev = current
  }
  return parts.join(',')
}

function syncPageRangeFromSelection() {
  const total = pageCount.value || 0
  syncingPageRange = true
  try {
    // 勾选页码属于显式页码列表，清空奇偶筛选以免二次叠加
    form.value.page_parity = 'all'
    if (!selectedPages.value.length) {
      selectionExplicitEmpty = true
      form.value.page_range = ''
      return
    }
    selectionExplicitEmpty = false
    form.value.page_range = selectedPages.value.length >= total ? '' : compactPages(selectedPages.value)
  } finally {
    syncingPageRange = false
  }
}

function isPageSelected(page: number): boolean {
  return selectedPages.value.includes(page)
}

function togglePage(page: number) {
  const next = new Set(selectedPages.value)
  if (next.has(page)) next.delete(page)
  else next.add(page)
  selectedPages.value = Array.from(next).sort((a, b) => a - b)
  syncPageRangeFromSelection()
  onParamChange('source-pages')
}

function parsePageSelection(value: string, total: number, parity = form.value.page_parity): number[] | null {
  const text = value.trim()
  const pages = new Set<number>()
  if (!text) {
    for (let page = 1; page <= total; page++) pages.add(page)
  } else {
    for (const token of text.split(/[\s,]+/).filter(Boolean)) {
      const match = token.match(/^(\d+)(?:-(\d+))?$/)
      if (!match) return null
      const start = Number(match[1])
      const end = match[2] ? Number(match[2]) : start
      if (start < 1 || end < start || end > total) return null
      for (let page = start; page <= end; page++) pages.add(page)
    }
  }
  return Array.from(pages)
    .filter((page) => parity === 'all' || (parity === 'odd' ? page % 2 === 1 : page % 2 === 0))
    .sort((a, b) => a - b)
}

function applyPageSelection() {
  if (isImage.value || isNasImage.value) return
  const total = pageCount.value || 0
  if (!total) return
  if (selectionExplicitEmpty && !form.value.page_range.trim() && form.value.page_parity === 'all') {
    selectedPages.value = []
    return
  }
  const parsed = parsePageSelection(form.value.page_range, total)
  if (parsed) selectedPages.value = parsed
}

function onPageRangeInput() {
  selectionExplicitEmpty = false
  applyPageSelection()
}

const colorOption = computed(() => ppdOptions.value.find((o) => {
  const keyword = o.keyword.toLowerCase()
  const text = o.text.toLowerCase()
  const hasColorChoice = o.choices.some((c) => /color|colour|rgb|cmyk/i.test(c))
  const hasMonoChoice = o.choices.some((c) => /mono|gray|grey|black/i.test(c))
  return keyword.includes('color') || keyword.includes('colour') || keyword === 'ink' ||
    text.includes('color') || text.includes('colour') || text.includes('grayscale') ||
    (hasColorChoice && hasMonoChoice)
}))

const supportsColor = computed(() => !!colorOption.value)

const duplexOption = computed(() => ppdOptions.value.find((o) => {
  const keyword = o.keyword.toLowerCase()
  const text = o.text.toLowerCase()
  return keyword.includes('duplex') || text.includes('duplex') || text.includes('2-sided') || text.includes('双面')
}))

const supportsDuplex = computed(() => !!duplexOption.value && duplexOption.value.choices.length > 1)

const duplexChoices = computed(() => {
  const choices = duplexOption.value?.choices.map((c) => c.toLowerCase()) || []
  const items = [{ value: 'one-sided', label: '单面' }]
  if (choices.some((c) => c.includes('duplex') && !c.includes('duplextumble'))) {
    items.push({ value: 'two-sided-long-edge', label: '双面（长边翻页）' })
  }
  if (choices.some((c) => c.includes('duplextumble'))) {
    items.push({ value: 'two-sided-short-edge', label: '双面（短边翻页）' })
  }
  if (items.length === 1 && supportsDuplex.value) items.push({ value: 'two-sided-long-edge', label: '双面（长边翻页）' })
  return items
})

const corePPDKeywords = computed(() => {
  const keys = new Set<string>()
  const pageSize = ppdOptions.value.find((o) => o.keyword === 'PageSize' || /page size/i.test(o.text))
  if (pageSize) keys.add(pageSize.keyword.toLowerCase())
  if (duplexOption.value) keys.add(duplexOption.value.keyword.toLowerCase())
  if (colorOption.value) keys.add(colorOption.value.keyword.toLowerCase())
  return keys
})

const extraPPDOptionList = computed(() =>
  ppdOptions.value.filter((o) => !corePPDKeywords.value.has(o.keyword.toLowerCase())),
)

function resetExtraPPDOptions() {
  const values: Record<string, string> = {}
  for (const option of extraPPDOptionList.value) {
    values[option.keyword] = option.default || option.choices[0] || ''
  }
  extraPPDOptions.value = values
}

const ppdOptionLabels: Record<string, string> = {
  resolution: '分辨率',
  inputslot: '纸张来源',
  mediatype: '介质类型',
  brlasereconomode: '省墨模式',
  brightness: '亮度',
  contrast: '对比度',
  saturation: '饱和度',
  color: '色彩',
  colour: '色彩',
  colormodel: '色彩模式',
  colormode: '色彩模式',
  orientation: '方向',
  outputbin: '输出纸盒',
  finisher: '装订器',
  staple: '装订',
  punch: '打孔',
  copies: '份数',
}

const ppdChoiceLabels: Record<string, Record<string, string>> = {
  resolution: { '600dpi': '600 dpi', '1200dpi': '1200 dpi' },
  inputslot: { auto: '自动', tray1: '纸盒 1', tray2: '纸盒 2', tray3: '纸盒 3', mptray: '手动进纸', manual: '手动', 'multi-purpose': '多用途纸盒' },
  mediatype: {
    plain: '普通纸',
    thin: '薄纸',
    thick: '厚纸',
    thicker: '更厚纸',
    bond: '证券纸',
    trans: '透明胶片',
    env: '信封',
    'env-thick': '厚信封',
    'env-thin': '薄信封',
    plain_normal: '普通纸（标准）',
    env_normal: '信封（标准）',
  },
  brlasereconomode: { false: '关闭', true: '开启' },
  outputbin: { auto: '自动', default: '默认' },
}

function ppdOptionLabel(option: PPDOption): string {
  return ppdOptionLabels[option.keyword.toLowerCase()] || option.text || option.keyword
}

function ppdChoiceLabel(keyword: string, choice: string): string {
  return ppdChoiceLabels[keyword.toLowerCase()]?.[choice.toLowerCase()] || choice
}

function defaultColorMode(): 'color' | 'monochrome' {
  const def = colorOption.value?.default?.toLowerCase() || ''
  return /mono|gray|grey|black/.test(def) ? 'monochrome' : 'color'
}

const pageRangePlaceholder = computed(() => {
  if (pageCount.value) return `全部（共 ${pageCount.value} 页），如 1-${Math.min(pageCount.value, 2)}`
  return '全部，如 1-2 或 1-5 8'
})

async function loadPPDOptions() {
  if (!selectedPrinter.value) return
  try {
    const [res, areaRes] = await Promise.all([
      api.get<{ options: PPDOption[] }>(`/api/printers/${selectedPrinter.value}/ppd-options`),
      api.get<{ areas: PaperArea[] }>(`/api/printers/${selectedPrinter.value}/paper-areas`).catch(() => ({ areas: [] })),
    ])
    ppdOptions.value = res.options
    paperAreas.value = areaRes.areas || []
    form.value.color_mode = colorOption.value ? defaultColorMode() : 'monochrome'
    if (!supportsDuplex.value) form.value.duplex = 'one-sided'
    if (!paperChoices.value.includes(form.value.paper_size)) form.value.paper_size = paperChoices.value[0] || 'A4'
    resetExtraPPDOptions()
  } catch {
    ppdOptions.value = []
    paperAreas.value = []
    extraPPDOptions.value = {}
  }
}

let previewAbort: AbortController | null = null
let previewTimer: number | undefined

function clearPreview() {
  if (previewUrl.value) URL.revokeObjectURL(previewUrl.value)
  previewUrl.value = ''
  readerUrl.value = ''
  clearPdfPages()
  previewError.value = ''
  previewProgress.value = { done: 0, total: 0, stage: '' }
}

function previewSource() {
  return {
    file: file.value,
    nasPath: nasPath.value,
    isPdf: isPdf.value,
    isNasPdf: isNasPdf.value,
    nasPreviewUrl: (path: string) => apiUrl(`/api/nas/preview?path=${encodeURIComponent(path)}`),
    pdfUrl: readerUrl.value || undefined,
    password: pdfPassword.value || undefined,
  }
}

function submitPdfPassword() {
  const pw = pdfPasswordInput.value
  if (!pw) {
    toast.error('请输入 PDF 打开密码')
    return
  }
  pdfPassword.value = pw
  pdfPasswordPrompt.value = 'none'
  previewError.value = ''
  void refreshPreviewNow()
}

async function closePreviewDoc() {
  await pdfPreview.closeDocument()
}

async function loadPreviewDocument(): Promise<PDFDocumentProxy | null> {
  return pdfPreview.loadDocument(previewSource())
}

async function measurePreviewDocument(doc: PDFDocumentProxy): Promise<{ count: number; aspect: number }> {
  return pdfPreview.measureDocument(doc)
}


// fetchGeometry asks the server how the pages land on each sheet. The response
// is a few kilobytes, so this costs one round trip instead of a file transfer.
async function fetchGeometry(count: number, aspect: number): Promise<LayoutGeometry> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (adminToken.value) headers['X-Admin-Token'] = adminToken.value
  const res = await fetch(apiUrl('/api/preview/geometry'), {
    method: 'POST',
    headers,
    body: JSON.stringify({
      printer_id: selectedPrinter.value || 0,
      layout_options: layoutOptionsPayload.value,
      page_range: form.value.page_range,
      page_parity: form.value.page_parity,
      paper_size: form.value.paper_size,
      orientation: form.value.orientation,
      page_count: count,
      page_aspect: aspect,
    }),
  })
  if (!res.ok) {
    let message = '版面计算失败'
    try {
      const payload = await res.json()
      message = payload?.error?.message || message
    } catch {
      /* ignore */
    }
    throw new Error(message)
  }
  return (await res.json()) as LayoutGeometry
}

// drawSheet paints one physical sheet: white paper, then every page placed at
// the cell and rotation the server specified.
async function drawSheet(doc: PDFDocumentProxy, geometry: LayoutGeometry, sheetIndex: number): Promise<Blob | null> {
  const sheet = geometry.sheets[sheetIndex]
  if (!sheet) return null
  const scale = 2.4 // device pixels per point, enough for a crisp thumbnail
  const canvas = document.createElement('canvas')
  canvas.width = Math.round(geometry.paper_width * scale)
  canvas.height = Math.round(geometry.paper_height * scale)
  const context = canvas.getContext('2d')
  if (!context) return null
  context.fillStyle = '#fff'
  context.fillRect(0, 0, canvas.width, canvas.height)

  const boxWidth = geometry.paper_width - geometry.margin_left - geometry.margin_right
  const boxHeight = geometry.paper_height - geometry.margin_top - geometry.margin_bottom
  const cellWidth = (boxWidth / geometry.cols) * scale
  const cellHeight = (boxHeight / geometry.rows) * scale

  for (const slot of sheet.slots) {
    const page = await doc.getPage(slot.page)
    const base = page.getViewport({ scale: 1 })
    const rotated = slot.rotate === 90
    const fitWidth = rotated ? base.height : base.width
    const fitHeight = rotated ? base.width : base.height
    const fit = Math.min(cellWidth / fitWidth, cellHeight / fitHeight)
    const viewport = page.getViewport({ scale: fit, rotation: (base.rotation + slot.rotate) % 360 })
    const left = (geometry.margin_left / geometry.paper_width) * canvas.width + slot.col * cellWidth
    const top = (geometry.margin_top / geometry.paper_height) * canvas.height + slot.row * cellHeight
    context.save()
    context.translate(left + cellWidth / 2, top + cellHeight / 2)
    if (geometry.flip_horizontal) context.scale(-1, 1)
    if (geometry.reverse) context.rotate(Math.PI)
    context.drawImage(
      await pdfPreview.renderPageToCanvas(page, viewport),
      -viewport.width / 2,
      -viewport.height / 2,
    )
    context.restore()
    if (geometry.border) {
      context.strokeStyle = '#111827'
      context.lineWidth = 2
      context.strokeRect(left + 1, top + 1, cellWidth - 2, cellHeight - 2)
    }
  }
  return new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.85))
}


// buildPreview 统一承担 PDF 与服务端转换后 Office/PS 文档的预览管线：
// 测量文档页数与比例 → 请求版面几何 → 本地绘制每一张打印纸。
async function buildPreview(): Promise<void> {
  if (isImage.value || isNasImage.value) return
  if (!isPdf.value && !isNasPdf.value && !readerUrl.value) return
  const token = ++previewBuildToken
  previewLoading.value = true
  previewError.value = ''
  previewProgress.value = { done: 0, total: 0, stage: '正在读取文档' }
  try {
    // loadPreviewDocument 按文件源缓存已打开的 PDFDocumentProxy，
    // 切换纸张、方向、每张页数时不会重新下载或重新转换。
    const doc = await loadPreviewDocument()
    readerDoc.value = doc
    if (token !== previewBuildToken) return
    if (!doc) return
    pdfPasswordPrompt.value = 'none'
    const { count, aspect } = await measurePreviewDocument(doc)
    if (token !== previewBuildToken) return
    pageCount.value = count
    if (selectionExplicitEmpty && !form.value.page_range.trim() && form.value.page_parity === 'all') {
      selectedPages.value = []
      clearSheets()
      return
    }
    applyPageSelection()
    if (!selectedPages.value.length && !form.value.page_range.trim() && form.value.page_parity === 'all') {
      selectedPages.value = Array.from({ length: count }, (_, index) => index + 1)
    }
    if (!selectedPages.value.length) {
      clearSheets()
      return
    }
    previewProgress.value = { done: 0, total: 0, stage: '正在计算版面' }
    const geometry = await fetchGeometry(count, aspect)
    if (token !== previewBuildToken) return
    // Double buffer: the previous sheets stay on screen until every new sheet
    // is rendered, then geometry and URLs are swapped in one update.
    const nextUrls: Record<number, string> = {}
    previewProgress.value = { done: 0, total: geometry.sheets.length, stage: '正在渲染版面预览' }
    for (let index = 0; index < geometry.sheets.length; index++) {
      if (token !== previewBuildToken) {
        for (const url of Object.values(nextUrls)) URL.revokeObjectURL(url)
        return
      }
      const blob = await drawSheet(doc, geometry, index)
      if (!blob) continue
      nextUrls[index] = URL.createObjectURL(blob)
      previewProgress.value = { done: index + 1, total: geometry.sheets.length, stage: '正在渲染版面预览' }
    }
    if (token !== previewBuildToken) {
      for (const url of Object.values(nextUrls)) URL.revokeObjectURL(url)
      return
    }
    const previousUrls = previewSheetUrls.value
    previewSheetUrls.value = nextUrls
    previewGeometry.value = geometry
    for (const url of Object.values(previousUrls)) {
      if (url.startsWith('blob:')) URL.revokeObjectURL(url)
    }
  } catch (e) {
    if (token !== previewBuildToken) return
    const pwErr = isPdfPasswordError(e)
    if (pwErr) {
      pdfPasswordPrompt.value = pwErr
      readerDoc.value = null
      clearSheets()
      previewError.value = ''
      return
    }
    previewError.value = (e as Error).message || '版面预览生成失败'
  } finally {
    if (token === previewBuildToken) previewLoading.value = false
  }
}

async function ensurePreviewSession(): Promise<string> {
  if (previewSessionId) return previewSessionId
  if (!file.value) throw new Error('请先选择文件')
  if (!previewSessionPromise) {
    const fd = new FormData()
    fd.append('file', file.value)
    if (isExcel.value) fd.append('excel_fit_width', excelFitWidth.value ? '1' : '0')
    if (pdfPassword.value) fd.append('pdf_password', pdfPassword.value)
    uploadProgress.value = 0
    previewProgress.value = { done: 0, total: 0, stage: '正在上传文件' }
    previewSessionPromise = api.uploadWithProgress<{ preview_id: string }>(
      '/api/preview/session',
      fd,
      (ratio) => {
        uploadProgress.value = ratio
        if (ratio >= 1) {
          previewProgress.value = { done: 0, total: 0, stage: '正在服务端转换为 PDF…' }
        }
      },
    )
      .then((res) => {
        previewSessionId = res.preview_id
        uploadProgress.value = 1
        return res.preview_id
      })
      .finally(() => {
        previewSessionPromise = null
      })
  }
  return previewSessionPromise
}

async function ensureNasReaderSession(): Promise<string> {
  if (nasReaderSessionId) return nasReaderSessionId
  if (!nasReaderSessionPromise) {
    previewProgress.value = { done: 0, total: 0, stage: '正在服务端转换为 PDF…' }
    nasReaderSessionPromise = api.post<{ preview_id: string }>('/api/preview/session-from-nas', {
      nas_path: nasPath.value,
      excel_fit_width: isExcel.value ? excelFitWidth.value : false,
      pdf_password: pdfPassword.value || undefined,
    })
      .then((res) => {
        nasReaderSessionId = res.preview_id
        return res.preview_id
      })
      .finally(() => { nasReaderSessionPromise = null })
  }
  return nasReaderSessionPromise
}

async function refreshPreviewNow() {
  previewAbort?.abort()
  previewAbort = null
  if (!file.value && !nasPath.value) {
    clearPreview()
    return
  }
  // Images are rendered directly by the browser; converting them to PDF and
  // running Ghostscript for every parameter change makes the preview sluggish.
  if (isImage.value || isNasImage.value) {
    previewLoading.value = false
    clearPreview()
    switchView('sheet', 'auto')
    return
  }
  if (isPdf.value || isNasPdf.value) {
    await buildPreview()
    return
  }
  // 非 PDF 文档（Office / PostScript）首次经服务端转成 PDF 会话后，
  // 统一复用前端 PDF.js 多页阅读与 N-up 版面预览管线。
  const controller = new AbortController()
  previewAbort = controller
  previewLoading.value = true
  previewError.value = ''
  try {
    const sessionId = file.value ? await ensurePreviewSession() : await ensureNasReaderSession()
    if (previewAbort !== controller) return
    readerUrl.value = apiUrl(`/api/printmode/preview/${sessionId}`)
    await buildPreview()
  } catch (e) {
    if (previewAbort !== controller) return
    if ((e as Error).name === 'AbortError') return
    previewError.value = (e as Error).message || '文档转换预览失败'
    previewLoading.value = false
  }
}

function refreshPreview() {
  if (previewTimer) clearTimeout(previewTimer)
  previewTimer = window.setTimeout(() => { void refreshPreviewNow() }, 200)
}

watch([file, nasPath], () => {
  manualViewUntil.value = 0
  readerState.value = { page: 1, scrollTop: 0 }
  duplexSide.value = 'all'
  nasReaderSessionId = ''
  nasReaderSessionPromise = null
  readerUrl.value = ''
  readerLoadToken++
  pdfPassword.value = ''
  pdfPasswordInput.value = ''
  pdfPasswordPrompt.value = 'none'
  longImageMode.value = false
  longImageCuts.value = []
  imageDims.value = null
  selectionExplicitEmpty = false
  clearPdfPages()
  switchView('reading', 'auto')
  refreshPreview()
})

watch(() => longImageCuts.value.length, (len) => {
  if (longImageMode.value) pageCount.value = len + 1
})

watch(excelFitWidth, () => {
  if (!isExcel.value || (!file.value && !nasPath.value)) return
  previewSessionId = ''
  previewSessionPromise = null
  nasReaderSessionId = ''
  nasReaderSessionPromise = null
  readerUrl.value = ''
  pageCount.value = null
  clearPdfPages()
  void refreshPreviewNow()
})

watch(selectedPrinter, () => {
  void loadPPDOptions()
  onParamChange('meta')
})

watch(() => form.value.page_range, () => {
  if (syncingPageRange) return
  onParamChange('source-pages')
})
watch(() => form.value.page_parity, () => {
  if (syncingPageRange) return
  selectionExplicitEmpty = false
  applyPageSelection()
  onParamChange('source-pages')
})

watch(
  [() => form.value.paper_size, () => form.value.orientation, () => form.value.duplex,
    () => form.value.scaling, () => form.value.output_order,
    () => layout.value.pages_per_sheet, () => layout.value.direction, () => layout.value.border,
    () => layout.value.reverse, () => layout.value.flip_horizontal],
  () => onParamChange('sheet-layout'),
)

watch(() => form.value.duplex, (value) => {
  if (value === 'one-sided') duplexSide.value = 'all'
})

async function loadPrinters() {
  try {
    const res = await api.get<{ printers: Printer[] }>('/api/printers')
    printers.value = res.printers
    if (!selectedPrinter.value && res.printers.length) {
      const def = res.printers.find((p) => p.is_default) || res.printers[0]
      selectedPrinter.value = def.id
    }
  } catch (e) {
    toast.error((e as Error).message)
  }
}

const JOBS_ACTIVE_STATUSES = ['pending', 'converting', 'submitted', 'queued', 'printing', 'held', 'paused']

async function loadJobs(opts: TaskOptions = { quiet: false, force: true }) {
  try {
    const res = await api.get<{ jobs: Job[] }>('/api/jobs?limit=8')
    jobs.value = mergeById(jobs.value, res.jobs || [], { force: opts.force })
    jobsPoller.sync()
  } catch (e) {
    if (!opts.quiet) toast.error((e as Error).message)
    throw e
  }
}

const jobsPoller = createPoller(loadJobs, {
  interval: 5000,
  activeWhen: () => jobs.value.some((j) => JOBS_ACTIVE_STATUSES.includes(j.status)),
})

function refreshJobs() {
  jobsPoller.refresh()
}

function canViewJobFile(j: Job) {
  return (j.source === 'web' || j.source === 'maintenance') && ['submitted', 'queued', 'printing', 'completed', 'failed'].includes(j.status)
}
function canCancelJob(j: Job) {
  return ['pending', 'converting', 'submitted', 'queued', 'printing', 'held', 'paused'].includes(j.status)
}
function canRetryJob(j: Job) {
  return ['failed', 'cancelled'].includes(j.status) && j.source === 'web'
}


async function setFile(f: File | null) {
  previewSessionId = ''
  previewSessionPromise = null
  if (fileUrl.value) URL.revokeObjectURL(fileUrl.value)
  if (f) nasPath.value = ''
  file.value = f
  form.value.page_range = ''
  form.value.page_parity = 'all'
  fileUrl.value = f ? URL.createObjectURL(f) : ''
  pageCount.value = null
  if (!f) return
  if (isImage.value) pageCount.value = 1
  // A PDF's page count is reported by the preview pipeline, which already opens
  // the document; parsing it again here would be wasted work.
}

function clearSource() {
  nasPath.value = ''
  void setFile(null)
}

async function pickNasFile() {
  nasPicking.value = true
  toast.info('正在打开 NAS 文件选择器…')
  try {
    const sdk = new TrimApp()
    console.log('[PrintPortal] TrimApp', { isWeb: sdk.isWeb, isStandaloneWeb: sdk.isStandaloneWeb })
    if (sdk.isStandaloneWeb) {
      toast.error('请从飞牛应用中心打开后选择 NAS 文件')
      return
    }
    const result = await sdk.pickUserFile({
      directory: false,
      multiple: false,
      title: '选择要打印的文件',
      okText: '选择',
      accept: ['.pdf', '.jpg', '.jpeg', '.png', '.webp', '.doc', '.docx', '.xls', '.xlsx', '.ppt', '.pptx', '.ps'],
      sidebarGroup: ['myFiles', 'otherShare', 'favorites'],
    })
    console.log('[PrintPortal] pickUserFile result', result)
    const path = result?.data?.[0]
    if (path) {
      previewSessionId = ''
      previewSessionPromise = null
      nasPath.value = path
      file.value = null
      if (fileUrl.value) URL.revokeObjectURL(fileUrl.value)
      fileUrl.value = ''
      pageCount.value = null
      toast.success('已从 NAS 选择文件')
      // The preview pipeline opens the PDF through PDF.js and reads numPages
      // from the file header. Downloading the whole file just to count pages
      // cost a full transfer before the first sheet could appear.
      if (isNasImage.value) {
        pageCount.value = 1
        form.value.page_range = ''
      }
    } else {
      toast.error(`未选择文件${result?.msg ? `：${result.msg}` : ''}`)
    }
  } catch (e) {
    console.error('[PrintPortal] pickUserFile failed', e)
    toast.error((e as Error).message || '选择 NAS 文件失败')
  } finally {
    nasPicking.value = false
  }
}

async function loadAuthMode() {
  try {
    const cfg = await api.get<{ mode: 'token' | 'fnos' }>('/api/auth/config')
    authMode.value = cfg.mode
  } catch {
    /* default token */
  }
}

function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  if (input.files?.length) void setFile(input.files[0])
  input.value = ''
}

function onDrop(e: DragEvent) {
  dragging.value = false
  const f = e.dataTransfer?.files?.[0]
  if (f) void setFile(f)
}

function validatePageRange(range: string, total: number): string {
  const text = range.trim()
  if (!text) return ''
  const tokens = text.split(/[\s,]+/).filter(Boolean)
  for (const token of tokens) {
    const m = token.match(/^(\d+)(?:-(\d+))?$/)
    if (!m) return '页码格式不正确，请使用 1-2 或 1-5 8'
    const start = Number(m[1])
    const end = m[2] ? Number(m[2]) : start
    if (start < 1 || end < start || end > total) {
      return `页码范围不能超过文件页数（共 ${total} 页）`
    }
  }
  return ''
}

async function submit() {
  if (!file.value && !nasPath.value) return toast.error('请先选择文件')
  if (!selectedPrinter.value) return toast.error('请先选择打印机')
  if (pdfPasswordPrompt.value !== 'none') return toast.error('请先输入 PDF 打开密码解锁')
  if (!hasSelectedPages.value) return toast.error('请至少选择一页')
  if (pageCount.value) {
    const rangeError = validatePageRange(form.value.page_range, pageCount.value)
    if (rangeError) return toast.error(rangeError)
  }
  submitting.value = true
  try {
    let res: { job_id: number; printer: string }
    if (longImageMode.value && (isImage.value || isNasImage.value)) {
      const composeFd = new FormData()
      if (file.value) composeFd.append('file', file.value)
      else composeFd.append('nas_path', nasPath.value)
      composeFd.append('cuts', JSON.stringify(longImageCuts.value))
      composeFd.append('paper_width_mm', String(paperPhysicalSize.value.width))
      composeFd.append('paper_height_mm', String(paperPhysicalSize.value.height))
      composeFd.append('margin_mm', String(longImageMarginMm.value))
      const composed = await api.upload<{ preview_id: string; page_count: number }>('/api/printmode/longimage', composeFd)
      const printFd = new FormData()
      printFd.append('preview_id', composed.preview_id)
      printFd.append('print_mode', 'longimage')
      printFd.append('printer_id', String(selectedPrinter.value))
      for (const [k, v] of Object.entries(form.value)) printFd.append(k, String(v))
      printFd.append('ppd_options', JSON.stringify(extraPPDOptions.value))
      printFd.append('layout_options', JSON.stringify(layoutOptionsPayload.value))
      res = await api.upload<{ job_id: number; printer: string }>('/api/print', printFd)
    } else if (nasPath.value) {
      const sendNas = (usePreviewId: boolean) => api.post<{ job_id: number; printer: string }>('/api/print/nas', {
        printer_id: selectedPrinter.value,
        path: nasPath.value,
        preview_id: usePreviewId && nasReaderSessionId ? nasReaderSessionId : undefined,
        pdf_password: pdfPassword.value || undefined,
        excel_fit_width: isExcel.value ? excelFitWidth.value : false,
        ...form.value,
        ppd_options: JSON.stringify(extraPPDOptions.value),
        layout_options: JSON.stringify(layoutOptionsPayload.value),
      })
      try {
        res = await sendNas(true)
      } catch (e) {
        if (e instanceof ApiRequestError && e.code === 'preview_not_found') {
          nasReaderSessionId = ''
          res = await sendNas(false)
        } else {
          throw e
        }
      }
    } else {
      const makeForm = () => {
        const fd = new FormData()
        // Reuse the document already uploaded for the preview: on a slow link
        // re-uploading tens of megabytes would delay printing by minutes.
        if (previewSessionId) fd.append('preview_id', previewSessionId)
        else fd.append('file', file.value!)
        if (pdfPassword.value) fd.append('pdf_password', pdfPassword.value)
        if (isExcel.value) fd.append('excel_fit_width', excelFitWidth.value ? '1' : '0')
        fd.append('printer_id', String(selectedPrinter.value))
        for (const [k, v] of Object.entries(form.value)) fd.append(k, String(v))
        fd.append('ppd_options', JSON.stringify(extraPPDOptions.value))
        fd.append('layout_options', JSON.stringify(layoutOptionsPayload.value))
        return fd
      }
      try {
        res = await api.upload<{ job_id: number; printer: string }>('/api/print', makeForm())
      } catch (e) {
        // The preview cache can expire while the file is still on screen.
        // Fall back to uploading the original file once, then continue.
        if (file.value && e instanceof ApiRequestError && e.code === 'preview_not_found') {
          previewSessionId = ''
          res = await api.upload<{ job_id: number; printer: string }>('/api/print', makeForm())
        } else {
          throw e
        }
      }
    }
    toast.success(`已提交打印任务 #${res.job_id}（${res.printer}）`)
    // Keep the selected file and its preview: users often print the same
    // document again with different settings. They can clear it with the × button.
    refreshJobs()
  } catch (e) {
    if (e instanceof ApiRequestError && (e.code === 'pdf_password_required' || e.code === 'invalid_pdf_password')) {
      pdfPasswordPrompt.value = e.code === 'invalid_pdf_password' ? 'incorrect' : 'required'
    }
    toast.error((e as Error).message)
  } finally {
    submitting.value = false
  }
}

function openJobFile(id: number) {
  window.open(apiUrl(`/api/jobs/${id}/file`), '_blank')
}

async function cancelJob(id: number) {
  try {
    await api.del(`/api/jobs/${id}`)
    toast.success(`任务 #${id} 已取消`)
    refreshJobs()
  } catch (e) {
    toast.error((e as Error).message)
  }
}

async function retryJob(id: number) {
  try {
    const res = await api.post<{ job_id: number }>(`/api/jobs/${id}/retry`)
    toast.success(`已重新提交为任务 #${res.job_id}`)
    refreshJobs()
  } catch (e) {
    toast.error((e as Error).message)
  }
}

function formatSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

function formatTime(iso: string) {
  if (!iso) return ''
  return new Date(iso).toLocaleString('zh-CN', { hour12: false })
}

function openInNewWindow() {
  window.open(window.location.href, '_blank', 'noopener')
}

onMounted(async () => {
  await loadAuthMode()
  await loadPrinters()
  await loadPPDOptions()
  jobsPoller.refresh()
  jobsPoller.start()
})

onUnmounted(() => {
  jobsPoller.stop()
  if (previewTimer) clearTimeout(previewTimer)
  if (pageRangeTimer) clearTimeout(pageRangeTimer)
  previewAbort?.abort()
  clearPdfPages()
  if (fileUrl.value) URL.revokeObjectURL(fileUrl.value)
  if (previewUrl.value) URL.revokeObjectURL(previewUrl.value)
})
</script>

<template>
  <main class="page">
    <header class="topbar">
      <div class="brand">
        <div class="brand-mark">P</div>
        <div>
          <div class="brand-name">Print Portal</div>
          <div class="brand-sub">局域网打印门户</div>
        </div>
      </div>
      <nav class="nav">
        <router-link to="/" class="router-link-active">打印</router-link>
        <router-link to="/scan">扫描</router-link>
        <router-link to="/admin">管理</router-link>
        <button class="nav-link-btn" type="button" @click="openInNewWindow">新窗口</button>
      </nav>
    </header>

    <div v-if="!hasPrinters" class="card">
      <div class="empty">
        还没有配置打印机。请先进入
        <router-link to="/admin/printers">管理 → 打印机</router-link>
        添加设备。
      </div>
    </div>

    <template v-else>
      <div class="mode-bar">
        <button class="mode-pill" :class="{ active: printMode === 'document' }" type="button" @click="printMode = 'document'">普通文档</button>
        <button class="mode-pill" :class="{ active: printMode === 'idcard' }" type="button" @click="printMode = 'idcard'">身份证</button>
        <button class="mode-pill" :class="{ active: printMode === 'invoice' }" type="button" @click="printMode = 'invoice'">发票</button>
        <button class="mode-pill" :class="{ active: printMode === 'photos' }" type="button" @click="printMode = 'photos'">图片打印</button>
        <button class="mode-pill" :class="{ active: printMode === 'booklet' }" type="button" @click="printMode = 'booklet'">书籍打印</button>
      </div>
      <div v-if="printMode === 'document'" class="print-layout" :class="{ 'has-preview': file || nasPath }">
      <section class="card">
        <div class="section-head">
          <div>
            <h2 class="card-title">{{ file || nasPath ? '文档预览' : '选择文件' }}</h2>
            <p class="card-desc">支持 PDF、图片、Word / Excel / PPT、PostScript，单次一个文件</p>
            <div v-if="file || nasPath" class="preview-view-tabs">
              <button
                v-if="!isImage && !isNasImage"
                type="button"
                class="preview-view-tab"
                :class="{ active: previewView === 'reading' }"
                @click="switchView('reading', 'manual')"
              >
                阅读视图
              </button>
              <button
                type="button"
                class="preview-view-tab"
                :class="{ active: previewView === 'sheet' }"
                @click="switchView('sheet', 'manual')"
              >
                打印版面
              </button>
            </div>
          </div>
          <button v-if="authMode === 'fnos'" class="btn btn-ghost btn-sm" type="button" :disabled="nasPicking" @click="pickNasFile">
            {{ nasPicking ? '打开选择器…' : '从 NAS 选择' }}
          </button>
        </div>

        <label
          v-if="!file && !nasPath"
          class="dropzone"
          :class="{ dragging }"
          @dragover.prevent="dragging = true"
          @dragleave.prevent="dragging = false"
          @drop.prevent="onDrop"
        >
          <input type="file" accept=".pdf,.jpg,.jpeg,.png,.webp,.doc,.docx,.xls,.xlsx,.ods,.ppt,.pptx,.ps" @change="onFileChange" />
          <div class="dropzone-icon">＋</div>
          <div><strong>拖拽文件到这里</strong>，或点击选择</div>
          <div class="file-sub">最大 200MB</div>
        </label>

        <div v-else-if="nasPath" class="preview-shell">
          <button class="preview-remove" title="移除文件" aria-label="移除文件" @click="clearSource">×</button>
          <div class="preview-head">
            <span class="file-name">{{ nasName }}</span>
            <span class="file-sub">来自 NAS · 已授权<template v-if="pageCount"> · 原文档 {{ pageCount }} 页</template><template v-if="canSelectPages"> · 已选 {{ selectedPages.length }} 页<template v-if="!isNasImage && layout.pages_per_sheet > 1"> · 每张 {{ layout.pages_per_sheet }} 页 → 预计 {{ previewSheets.length }} 张纸</template></template></span>
          </div>
          <div v-if="pdfPasswordPrompt !== 'none'" class="pdf-password-box">
            <div class="pdf-password-title">该 PDF 已加密，需要密码才能预览和打印</div>
            <p class="pdf-password-desc">
              {{ pdfPasswordPrompt === 'incorrect' ? '密码不正确，请重新输入打开密码（密码仅用于本次临时解密，不会保存到服务器）。' : '请输入打开密码（密码仅用于本次临时解密，不会保存到服务器）。' }}
            </p>
            <form class="pdf-password-form" @submit.prevent="submitPdfPassword">
              <input v-model="pdfPasswordInput" type="password" class="input" placeholder="输入 PDF 打开密码" autocomplete="off" />
              <button class="btn btn-primary btn-sm" type="submit">解锁预览</button>
            </form>
          </div>
          <template v-else>
          <div v-if="form.duplex !== 'one-sided' && previewView === 'sheet' && !isNasImage && previewSheets.length" class="duplex-switch">
            <button type="button" :class="{ active: duplexSide === 'all' }" @click="duplexSide = 'all'">全部</button>
            <button type="button" :class="{ active: duplexSide === 'front' }" @click="duplexSide = 'front'">正面</button>
            <button type="button" :class="{ active: duplexSide === 'back' }" @click="duplexSide = 'back'">背面</button>
          </div>
          <div v-if="previewView === 'reading' && !isNasImage" class="reader-shell">
            <DocumentReader
              :doc="readerDoc"
              :page-count="pageCount || 0"
              :selected-pages="selectedPages"
              :grayscale="form.color_mode === 'monochrome'"
              :initial-page="readerState.page"
              :initial-scroll-top="readerState.scrollTop"
              :loading="previewLoading"
              :error="previewError"
              @toggle-page="togglePage"
              @current-page="readerState.page = $event"
              @scroll="readerState.scrollTop = $event"
            />
          </div>
          <div v-else-if="!isNasImage" class="pdf-page-grid">
            <div v-if="!previewLoading && previewSheets.length && !visiblePreviewSheets.length" class="duplex-empty">
              当前打印内容仅 {{ previewSheets.length }} 面，没有背面内容
            </div>
            <div
              v-for="sheet in visiblePreviewSheets"
              :key="sheet.index"
              class="pdf-sheet-card"
              :class="{ 'single-page': sheet.slots.length === 1 }"
              :style="{ aspectRatio: previewSheetAspect }"
            >
              <img v-if="previewSheetUrls[sheet.index]" :src="previewSheetUrls[sheet.index]" alt="打印版面预览" class="pdf-sheet-image" :style="{ filter: previewFilter }" loading="lazy" />
              <div v-else class="pdf-page-loading">正在生成版面预览…</div>
              <label v-if="sheet.slots.length === 1" class="pdf-page-select" @click.stop>
                <input type="checkbox" :checked="isPageSelected(sheet.slots[0].page)" @change="togglePage(sheet.slots[0].page)" />
                {{ formatSinglePageLabel(sheet.index, sheet.slots[0].page) }}
              </label>
              <div v-else class="pdf-sheet-label">{{ formatSheetLabel(sheet.index) }}</div>
            </div>
            <div v-if="previewLoading && previewSheets.length" class="preview-refresh-badge">更新中…</div>
            <div v-if="previewLoading && !previewSheets.length" class="preview-loading">
              <template v-if="previewProgress.stage === '正在上传文件'">
                正在上传文件 {{ Math.round(uploadProgress * 100) }}%
                <span class="preview-loading-hint">大文件首次上传较慢，之后会复用</span>
              </template>
              <template v-else>{{ previewProgress.stage || '正在生成版面预览…' }}</template>
            </div>
          </div>
          <div v-else-if="isNasImage && longImageMode">
            <div class="long-banner">
              <span>已开启长图分页切割（共 {{ longImageCuts.length + 1 }} 页）</span>
              <button type="button" class="btn btn-ghost btn-sm" @click="toggleLongImageMode(false)">切回单页原图</button>
            </div>
            <LongImageSplitter
              :src="nasPreviewUrl"
              :paper-width-mm="paperPhysicalSize.width"
              :paper-height-mm="paperPhysicalSize.height"
              :grayscale="form.color_mode === 'monochrome'"
              v-model:cuts="longImageCuts"
              v-model:margin-mm="longImageMarginMm"
              @meta="imageDims = $event"
            />
          </div>
          <div v-else>
            <div v-if="isNasImage" class="long-banner" :class="{ 'is-highlight': isTallImage }">
              <span v-if="isTallImage">检测到长图（{{ imageDims?.width }} × {{ imageDims?.height }}），建议切片分页以免文字过小</span>
              <span v-else>单页图片预览</span>
              <button type="button" class="btn btn-sm" :class="isTallImage ? 'btn-primary' : 'btn-ghost'" @click="toggleLongImageMode(true)">
                长图分页切割
              </button>
            </div>
            <div class="print-paper" :style="{ aspectRatio: previewAspect }">
              <img :src="nasPreviewUrl" alt="文件预览" class="preview-image" :style="{ filter: previewFilter, objectFit: previewObjectFit }" @load="onPreviewImageLoad" />
            </div>
          </div>
          </template>
          <div class="print-preview-meta">{{ previewLabel }}</div>
          <p v-if="previewError" class="preview-error">{{ previewError }}</p>
        </div>

        <div v-else-if="file" class="preview-shell">
          <button class="preview-remove" title="移除文件" aria-label="移除文件" @click="setFile(null)">×</button>
          <div class="preview-head">
            <span class="file-name">{{ file.name }}</span>
            <span class="file-sub">{{ formatSize(file.size) }}<template v-if="pageCount"> · 原文档 {{ pageCount }} 页</template><template v-if="canSelectPages"> · 已选 {{ selectedPages.length }} 页<template v-if="!isImage && layout.pages_per_sheet > 1"> · 每张 {{ layout.pages_per_sheet }} 页 → 预计 {{ previewSheets.length }} 张纸</template></template></span>
          </div>
          <div v-if="pdfPasswordPrompt !== 'none'" class="pdf-password-box">
            <div class="pdf-password-title">该 PDF 已加密，需要密码才能预览和打印</div>
            <p class="pdf-password-desc">
              {{ pdfPasswordPrompt === 'incorrect' ? '密码不正确，请重新输入打开密码（密码仅用于本次临时解密，不会保存到服务器）。' : '请输入打开密码（密码仅用于本次临时解密，不会保存到服务器）。' }}
            </p>
            <form class="pdf-password-form" @submit.prevent="submitPdfPassword">
              <input v-model="pdfPasswordInput" type="password" class="input" placeholder="输入 PDF 打开密码" autocomplete="off" />
              <button class="btn btn-primary btn-sm" type="submit">解锁预览</button>
            </form>
          </div>
          <template v-else>
          <div v-if="form.duplex !== 'one-sided' && previewView === 'sheet' && !isImage && previewSheets.length" class="duplex-switch">
            <button type="button" :class="{ active: duplexSide === 'all' }" @click="duplexSide = 'all'">全部</button>
            <button type="button" :class="{ active: duplexSide === 'front' }" @click="duplexSide = 'front'">正面</button>
            <button type="button" :class="{ active: duplexSide === 'back' }" @click="duplexSide = 'back'">背面</button>
          </div>
          <div v-if="previewView === 'reading' && !isImage" class="reader-shell">
            <DocumentReader
              :doc="readerDoc"
              :page-count="pageCount || 0"
              :selected-pages="selectedPages"
              :grayscale="form.color_mode === 'monochrome'"
              :initial-page="readerState.page"
              :initial-scroll-top="readerState.scrollTop"
              :loading="previewLoading"
              :error="previewError"
              @toggle-page="togglePage"
              @current-page="readerState.page = $event"
              @scroll="readerState.scrollTop = $event"
            />
          </div>
          <div v-else-if="!isImage" class="pdf-page-grid">
            <div v-if="!previewLoading && previewSheets.length && !visiblePreviewSheets.length" class="duplex-empty">
              当前打印内容仅 {{ previewSheets.length }} 面，没有背面内容
            </div>
            <div
              v-for="sheet in visiblePreviewSheets"
              :key="sheet.index"
              class="pdf-sheet-card"
              :class="{ 'single-page': sheet.slots.length === 1 }"
              :style="{ aspectRatio: previewSheetAspect }"
            >
              <img v-if="previewSheetUrls[sheet.index]" :src="previewSheetUrls[sheet.index]" alt="打印版面预览" class="pdf-sheet-image" :style="{ filter: previewFilter }" loading="lazy" />
              <div v-else class="pdf-page-loading">正在生成版面预览…</div>
              <label v-if="sheet.slots.length === 1" class="pdf-page-select" @click.stop>
                <input type="checkbox" :checked="isPageSelected(sheet.slots[0].page)" @change="togglePage(sheet.slots[0].page)" />
                {{ formatSinglePageLabel(sheet.index, sheet.slots[0].page) }}
              </label>
              <div v-else class="pdf-sheet-label">{{ formatSheetLabel(sheet.index) }}</div>
            </div>
            <div v-if="previewLoading && previewSheets.length" class="preview-refresh-badge">更新中…</div>
            <div v-if="previewLoading && !previewSheets.length" class="preview-loading">
              <template v-if="previewProgress.stage === '正在上传文件'">
                正在上传文件 {{ Math.round(uploadProgress * 100) }}%
                <span class="preview-loading-hint">大文件首次上传较慢，之后会复用</span>
              </template>
              <template v-else>{{ previewProgress.stage || '正在生成版面预览…' }}</template>
            </div>
          </div>
          <div v-else-if="isImage && longImageMode">
            <div class="long-banner">
              <span>已开启长图分页切割（共 {{ longImageCuts.length + 1 }} 页）</span>
              <button type="button" class="btn btn-ghost btn-sm" @click="toggleLongImageMode(false)">切回单页原图</button>
            </div>
            <LongImageSplitter
              :src="fileUrl"
              :paper-width-mm="paperPhysicalSize.width"
              :paper-height-mm="paperPhysicalSize.height"
              :grayscale="form.color_mode === 'monochrome'"
              v-model:cuts="longImageCuts"
              v-model:margin-mm="longImageMarginMm"
              @meta="imageDims = $event"
            />
          </div>
          <div v-else>
            <div v-if="isImage" class="long-banner" :class="{ 'is-highlight': isTallImage }">
              <span v-if="isTallImage">检测到长图（{{ imageDims?.width }} × {{ imageDims?.height }}），建议切片分页以免文字过小</span>
              <span v-else>单页图片预览</span>
              <button type="button" class="btn btn-sm" :class="isTallImage ? 'btn-primary' : 'btn-ghost'" @click="toggleLongImageMode(true)">
                长图分页切割
              </button>
            </div>
            <div class="print-paper" :style="{ aspectRatio: previewAspect }">
              <img :src="fileUrl" alt="文件预览" class="preview-image" :style="{ filter: previewFilter, objectFit: previewObjectFit }" @load="onPreviewImageLoad" />
            </div>
          </div>
          </template>
          <div class="print-preview-meta">{{ previewLabel }}</div>
          <p v-if="previewError" class="preview-error">{{ previewError }}</p>
        </div>
      </section>

      <section class="card">
        <div class="section-head">
          <div>
            <h2 class="card-title">打印设置</h2>
            <p class="card-desc">参数会根据所选打印机的 PPD 能力生效</p>
          </div>
        </div>

        <div class="params">
          <div class="field full">
            <label>打印机</label>
            <select v-model="selectedPrinter" class="select">
              <option v-for="p in printers" :key="p.id" :value="p.id">
                {{ p.name }}{{ p.is_default ? '（默认）' : '' }}
              </option>
            </select>
          </div>
          <div v-if="isExcel" class="field full">
            <label class="excel-fit-toggle">
              <input v-model="excelFitWidth" type="checkbox" />
              <span>
                <strong>表格所有列缩放到一页宽</strong>
                <small>横向自动适配纸宽，纵向按行数自然分页，避免末列被切到下一页</small>
              </span>
            </label>
          </div>
          <div v-if="showPageRange" class="field">
            <label>页码范围<span v-if="pageCount" class="field-hint"> 共 {{ pageCount }} 页</span></label>
            <input v-model="form.page_range" class="input" :placeholder="pageRangePlaceholder" @input="onPageRangeInput" />
          </div>
          <div v-else class="field full">
            <label>页码范围</label>
            <div class="field-hint">图片固定为 1 页，无需设置页码范围</div>
          </div>
          <div class="field">
            <label>份数</label>
            <input v-model.number="form.copies" type="number" min="1" max="99" class="input" />
          </div>
          <div class="field">
            <label>双面</label>
            <select v-model="form.duplex" class="select" :disabled="!supportsDuplex">
              <option v-for="choice in duplexChoices" :key="choice.value" :value="choice.value">{{ choice.label }}</option>
            </select>
            <div v-if="!supportsDuplex" class="field-hint">当前打印机不支持双面</div>
          </div>
          <div class="field">
            <label>纸张</label>
            <select v-model="form.paper_size" class="select">
              <option v-for="c in paperChoices" :key="c" :value="c">{{ c }}</option>
            </select>
          </div>
          <div class="field">
            <label>方向</label>
            <select v-model="form.orientation" class="select">
              <option value="portrait">纵向</option>
              <option value="landscape">横向</option>
            </select>
          </div>
          <div v-if="supportsColor" class="field">
            <label>颜色</label>
            <select v-model="form.color_mode" class="select">
              <option value="monochrome">黑白</option>
              <option value="color">彩色</option>
            </select>
          </div>
          <div class="field">
            <label>缩放</label>
            <select v-model="form.scaling" class="select">
              <option value="auto">自动</option>
              <option value="fit">适应页面</option>
              <option value="fill">填满页面</option>
              <option value="none">原始大小</option>
            </select>
          </div>
          <details class="layout-section">
            <summary>纸张设置</summary>
            <div class="layout-grid">
              <div class="field">
                <label>待打印张数</label>
                <select v-model="form.page_parity" class="select">
                  <option value="all">所有张数</option>
                  <option value="odd">奇数页</option>
                  <option value="even">偶数页</option>
                </select>
                <div class="field-hint">在「页码范围」内筛选，范围为空时作用于全文</div>
              </div>
              <div class="field">
                <label>纸张顺序</label>
                <select v-model="form.output_order" class="select">
                  <option value="normal">自动 / 正序</option>
                  <option value="reverse">倒序</option>
                </select>
                <div class="field-hint">只影响出纸顺序，不影响版面</div>
              </div>
            </div>
          </details>
          <details class="layout-section">
            <summary>布局</summary>
            <div class="layout-grid">
              <div class="field">
                <label>每张页数</label>
                <select v-model.number="layout.pages_per_sheet" class="select">
                  <option :value="1">1</option>
                  <option :value="2">2</option>
                  <option :value="4">4</option>
                  <option :value="6">6</option>
                  <option :value="9">9</option>
                  <option :value="16">16</option>
                </select>
              </div>
              <div class="field">
                <label>布局方向</label>
                <select v-model="layout.direction" class="select">
                  <option value="lrtb">从左到右，从上到下</option>
                  <option value="rltb">从右到左，从上到下</option>
                  <option value="tblr">从上到下，从左到右</option>
                  <option value="btlr">从下到上，从左到右</option>
                </select>
                <div v-if="layout.pages_per_sheet === 1" class="field-hint">仅每张页数大于 1 时生效</div>
              </div>
              <div class="field">
                <label>边框</label>
                <select v-model="layout.border" class="select">
                  <option :value="false">无</option>
                  <option :value="true">细线</option>
                </select>
              </div>
              <div class="field">
                <label>颠倒页面方向</label>
                <select v-model="layout.reverse" class="select">
                  <option :value="false">关闭</option>
                  <option :value="true">开启</option>
                </select>
              </div>
              <div class="field">
                <label>水平翻转</label>
                <select v-model="layout.flip_horizontal" class="select">
                  <option :value="false">关闭</option>
                  <option :value="true">开启</option>
                </select>
              </div>
            </div>
          </details>
          <details v-if="extraPPDOptionList.length" class="extra-ppd-section">
            <summary>更多打印机选项（{{ extraPPDOptionList.length }} 项）</summary>
            <div class="extra-ppd-grid">
              <div v-for="option in extraPPDOptionList" :key="option.keyword" class="field">
                <label>{{ ppdOptionLabel(option) }}</label>
                <select v-model="extraPPDOptions[option.keyword]" class="select">
                  <option v-for="choice in option.choices" :key="choice" :value="choice">{{ ppdChoiceLabel(option.keyword, choice) }}</option>
                </select>
              </div>
            </div>
          </details>
        </div>

        <button class="btn btn-primary" style="width: 100%; margin-top: 18px" :disabled="submitting || (!file && !nasPath) || !hasSelectedPages" @click="submit">
          {{ submitting ? '提交中…' : '打印' }}
        </button>
        <p class="card-desc" style="text-align: center; margin-top: 10px">提交后即可离开，任务在后台排队处理</p>
      </section>
      </div>
      <IdCardPrintPanel v-else-if="printMode === 'idcard'" :printers="printers" v-model:printer-id="selectedPrinter" :nas-enabled="authMode === 'fnos'" @submitted="refreshJobs" />
      <InvoicePrintPanel v-else-if="printMode === 'invoice'" :printers="printers" v-model:printer-id="selectedPrinter" :nas-enabled="authMode === 'fnos'" @submitted="refreshJobs" />
      <ImagePrintPanel v-else-if="printMode === 'photos'" :printers="printers" v-model:printer-id="selectedPrinter" :paper-choices="paperChoices" :paper-areas="paperAreas" :nas-enabled="authMode === 'fnos'" @submitted="refreshJobs" />
      <BookletPrintPanel v-else :printers="printers" v-model:printer-id="selectedPrinter" :paper-choices="paperChoices" :paper-areas="paperAreas" :duplex-supported="supportsDuplex" :nas-enabled="authMode === 'fnos'" @submitted="refreshJobs" />
    </template>

    <section class="card" style="margin-top: 20px">
      <div class="section-head">
        <div>
          <h2 class="card-title">最近任务</h2>
          <p class="card-desc">任务进度会自动刷新</p>
        </div>
      </div>
      <div v-if="!jobs.length" class="empty">暂无任务</div>
      <div v-else class="job-list">
        <div v-for="j in jobs" :key="j.id" class="job-item">
          <div class="job-main">
            <div class="job-title">#{{ j.id }} · {{ j.filename }}</div>
            <div class="job-sub">
              {{ j.printer_name }} · {{ formatJobParams(j) }}
              <span v-if="j.error_message" style="color: var(--danger)"> · {{ j.error_message }}</span>
            </div>
            <div class="job-sub">{{ formatTime(j.created_at) }}</div>
          </div>
          <StatusBadge :status="j.status" />
          <div class="job-actions">
            <button class="btn btn-ghost btn-sm" :class="{ 'is-hidden': !canViewJobFile(j) }" :disabled="!canViewJobFile(j)" @click="openJobFile(j.id)">查看文件</button>
            <button class="btn btn-ghost btn-sm" :class="{ 'is-hidden': !canCancelJob(j) }" :disabled="!canCancelJob(j)" @click="cancelJob(j.id)">取消</button>
            <button class="btn btn-ghost btn-sm" :class="{ 'is-hidden': !canRetryJob(j) }" :disabled="!canRetryJob(j)" @click="retryJob(j.id)">重试</button>
          </div>
        </div>
      </div>
    </section>

    <footer class="footer" style="margin-top: 28px; text-align: center; color: var(--text-3); font-size: 12px">
      单用户 · 局域网 · 自带 CUPS · PPD + RAW
    </footer>
  </main>
</template>
