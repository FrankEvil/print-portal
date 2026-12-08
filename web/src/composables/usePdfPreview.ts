import * as pdfjsLib from 'pdfjs-dist'
import pdfjsWorker from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
import type { PDFDocumentProxy, PDFPageProxy, PageViewport } from 'pdfjs-dist'
import { adminToken } from '../api'

pdfjsLib.GlobalWorkerOptions.workerSrc = new URL(pdfjsWorker, document.baseURI).href

export interface PdfPreviewSource {
  file: File | null
  nasPath: string
  isPdf: boolean
  isNasPdf: boolean
  nasPreviewUrl: (path: string) => string
  pdfUrl?: string
  password?: string
}

export function isPdfPasswordError(err: unknown): 'required' | 'incorrect' | null {
  if (!err || typeof err !== 'object') return null
  const e = err as { name?: string; code?: number; message?: string }
  if (e.name === 'PasswordException') {
    return e.code === 2 ? 'incorrect' : 'required'
  }
  const msg = (e.message || '').toLowerCase()
  if (msg.includes('incorrect password')) return 'incorrect'
  if (msg.includes('no password given') || msg.includes('password required')) return 'required'
  return null
}

export function usePdfPreview() {
  let doc: PDFDocumentProxy | null = null
  let docKey = ''
  let loadSeq = 0

  function keyFor(source: PdfPreviewSource): string {
    const pw = source.password || ''
    if (source.file && source.isPdf) {
      return `file:${source.file.name}:${source.file.size}:${source.file.lastModified}:${pw}`
    }
    if (source.nasPath && source.isNasPdf) return `nas:${source.nasPath}:${pw}`
    if (source.pdfUrl) return `url:${source.pdfUrl}:${pw}`
    return ''
  }

  async function closeDocument(): Promise<void> {
    loadSeq++
    const current = doc
    doc = null
    docKey = ''
    if (current) await current.destroy()
  }

  // 文档按文件源缓存，不按打印参数缓存：切换打印机、纸张或版面时直接复用已打开的 PDF。
  async function loadDocument(source: PdfPreviewSource): Promise<PDFDocumentProxy | null> {
    const key = keyFor(source)
    if (doc && docKey === key) return doc
    await closeDocument()
    if (!key) return null
    const seq = ++loadSeq
    const httpHeaders = adminToken.value ? { 'X-Admin-Token': adminToken.value } : undefined
    const password = source.password || undefined
    let loaded: PDFDocumentProxy
    if (source.file && source.isPdf) {
      const data = await source.file.arrayBuffer()
      loaded = await pdfjsLib.getDocument({ data, password }).promise
    } else if (source.pdfUrl) {
      loaded = await pdfjsLib.getDocument({ url: source.pdfUrl, httpHeaders, password }).promise
    } else {
      loaded = await pdfjsLib.getDocument({ url: source.nasPreviewUrl(source.nasPath), httpHeaders, password }).promise
    }
    if (seq !== loadSeq) {
      await loaded.destroy()
      return null
    }
    doc = loaded
    docKey = key
    return doc
  }

  async function measureDocument(document: PDFDocumentProxy): Promise<{ count: number; aspect: number }> {
    let total = 0
    for (let index = 0; index < document.numPages; index++) {
      const page = await document.getPage(index + 1)
      const viewport = page.getViewport({ scale: 1 })
      if (viewport.height > 0) total += viewport.width / viewport.height
    }
    return { count: document.numPages, aspect: total > 0 ? total / document.numPages : 0.7071 }
  }

  async function renderPageToCanvas(page: PDFPageProxy, viewport: PageViewport): Promise<HTMLCanvasElement> {
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.floor(viewport.width))
    canvas.height = Math.max(1, Math.floor(viewport.height))
    const context = canvas.getContext('2d')
    if (!context) throw new Error('浏览器不支持 Canvas')
    await page.render({ canvasContext: context, viewport }).promise
    return canvas
  }

  return {
    closeDocument,
    loadDocument,
    measureDocument,
    renderPageToCanvas,
    currentDocument: () => doc,
    currentKey: () => docKey,
  }
}
