import { computed, ref, shallowRef } from 'vue'
import type { AuthConfig } from './types'
import { entryBase, scopedApiUrl } from './entryPolicy'

export const basePath = entryBase(document.querySelector<HTMLBaseElement>('base[href]')?.href ?? '/', window.location.origin)
export const entry = shallowRef<AuthConfig | null>(null)
export const nasPicker = computed(() => entry.value?.capabilities.nas_picker === true)
const TOKEN_KEY = 'print_portal_admin_token'
export const adminToken = ref('')

export function apiUrl(path: string): string {
  return scopedApiUrl(path, basePath, window.location.origin)
}

// Bootstrap is the only unauthenticated mode lookup. Never infer credentials
// from the URL or fall back to Token when the proxy or gateway is unavailable.
export async function loadEntry(): Promise<void> {
  const res = await fetch(apiUrl('/api/auth/config'), { credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store' })
  if (!res.ok) throw new Error(`无法读取入口配置：HTTP ${res.status}`)
  const cfg: AuthConfig = await res.json()
  if ((cfg.mode !== 'fnos' && cfg.mode !== 'token') || cfg.base_path !== basePath ||
      typeof cfg.auth_required !== 'boolean' || cfg.token_login !== (cfg.mode === 'token') ||
      typeof cfg.capabilities?.nas_picker !== 'boolean' || (cfg.mode === 'token' && cfg.capabilities.nas_picker)) {
    throw new Error('入口配置与页面不一致，请检查网关路径后重试')
  }
  entry.value = cfg
  // Only a confirmed Direct entry ever reads the shared-origin storage.
  adminToken.value = cfg.mode === 'token' ? sessionStorage.getItem(TOKEN_KEY) || '' : ''
}

export function setAdminToken(token: string) {
  if (entry.value?.mode !== 'token') return
  adminToken.value = token
  if (token) sessionStorage.setItem(TOKEN_KEY, token)
  else sessionStorage.removeItem(TOKEN_KEY)
}

export class ApiRequestError extends Error {
  constructor(readonly status: number, readonly code: string, message: string) { super(message) }
}

function entryToken() {
  if (!entry.value) throw new Error('入口尚未初始化')
  return entry.value.mode === 'token' ? adminToken.value : ''
}

function noteStatus(status: number, token: string) {
  if (status === 401 && token && token === adminToken.value) setAdminToken('')
}

export async function apiFetch(path: string, init: RequestInit = {}): Promise<Response> {
  const url = apiUrl(path)
  const token = entryToken()
  const headers = new Headers(init.headers)
  if (token) headers.set('X-Admin-Token', token)
  else headers.delete('X-Admin-Token')
  const res = await fetch(url, { ...init, headers, mode: 'same-origin', credentials: 'same-origin', redirect: 'error', cache: 'no-store' })
  if (res.ok) return res
  noteStatus(res.status, token)
  const payload = await res.json().catch(() => null)
  throw new ApiRequestError(res.status, payload?.error?.code || 'request_failed', payload?.error?.message || `HTTP ${res.status}`)
}

async function request<T>(path: string, options: RequestInit = {}): Promise<T> {
  if (typeof options.body === 'string') options.headers = { 'Content-Type': 'application/json' }
  const res = await apiFetch(path, options)
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

export const api = {
  get<T>(path: string): Promise<T> { return request<T>(path) },
  post<T>(path: string, body?: unknown): Promise<T> {
    return request<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })
  },
  put<T>(path: string, body: unknown): Promise<T> { return request<T>(path, { method: 'PUT', body: JSON.stringify(body) }) },
  del<T>(path: string): Promise<T> { return request<T>(path, { method: 'DELETE' }) },
  upload<T>(path: string, form: FormData): Promise<T> { return request<T>(path, { method: 'POST', body: form }) },
  uploadWithProgress<T>(path: string, form: FormData, onProgress: (ratio: number) => void): Promise<T> {
    return new Promise<T>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      const url = apiUrl(path)
      const token = entryToken()
      xhr.open('POST', url)
      // XHR has no redirect: 'error' option. Browsers strip Authorization
      // on cross-origin redirects; do not use a custom token header here.
      if (token) xhr.setRequestHeader('Authorization', 'Bearer ' + token)
      xhr.upload.onprogress = (event) => {
        if (event.lengthComputable) onProgress(event.loaded / event.total)
      }
      xhr.onload = () => {
        let payload: any
        try { payload = JSON.parse(xhr.responseText) } catch { /* non-JSON error page */ }
        if (xhr.status >= 200 && xhr.status < 300 && payload != null) return resolve(payload as T)
        noteStatus(xhr.status, token)
        reject(new ApiRequestError(xhr.status, payload?.error?.code || 'request_failed', payload?.error?.message || `HTTP ${xhr.status}`))
      }
      xhr.onerror = () => reject(new ApiRequestError(0, 'network_error', '上传失败，请检查网络'))
      xhr.onabort = () => reject(new ApiRequestError(0, 'aborted', '已取消'))
      xhr.send(form)
    })
  },
}
