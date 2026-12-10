import { PDFDataRangeTransport, getDocument, type PDFDocumentLoadingTask } from 'pdfjs-dist'
import { apiFetch } from '../api'

// ServeFile supports byte ranges. Route each chunk through the same entry-
// scoped client as JSON, so redirects cannot carry a token outside the API.
const CHUNK = 64 * 1024
export async function openApiPdf(path: string, password?: string) {
  const controller = new AbortController()
  const chunk = async (begin: number, end: number) => {
    const response = await apiFetch(path, {
      headers: { Range: `bytes=${begin}-${end - 1}` }, signal: controller.signal,
    })
    const bytes = new Uint8Array(await response.arrayBuffer())
    if (response.status === 200 && begin === 0) return { bytes, length: bytes.length }
    const range = /^bytes (\d+)-(\d+)\/(\d+)$/i.exec(response.headers.get('Content-Range') || '')
    if (response.status !== 206 || !range || Number(range[1]) !== begin ||
        Number(range[2]) !== Math.min(end, Number(range[3])) - 1 || bytes.length !== Number(range[2]) - begin + 1) {
      throw new Error('PDF 分段响应无效')
    }
    return { bytes, length: Number(range[3]) }
  }
  const { bytes, length } = await chunk(0, CHUNK)
  if (length === bytes.length) return getDocument({ data: bytes, password }).promise

  // PDF.js does not expose a range-error listener. Tear down its worker on
  // transport failure so both opening and in-flight rendering settle.
  let task: PDFDocumentLoadingTask
  let settled = false
  let fail: (reason: unknown) => void
  const failed = new Promise<never>((_, reject) => { fail = reject })
  // 防止文档已打开后后续分段失败时触发未捕获的 Promise Rejection。
  failed.catch(() => {})
  class RangeSource extends PDFDataRangeTransport {
    override requestDataRange(begin: number, end: number) {
      void chunk(begin, end).then((data) => {
        if (data.length !== length) throw new Error('预览文件已变更，请重试')
        if (!controller.signal.aborted) this.onDataRange(begin, data.bytes)
      }).catch(error => {
        if (controller.signal.aborted) return
        if (!settled) fail(error)
        void task.destroy().catch(() => {})
      })
    }
    override abort() { controller.abort() }
  }
  const range = new RangeSource(length, bytes, true)
  task = getDocument({ range, password, rangeChunkSize: CHUNK })
  try {
    return await Promise.race([task.promise, failed])
  } finally {
    settled = true
  }
}
