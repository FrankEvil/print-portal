// Paths supplied by the server's <base>, not by the browser's current route.
export function entryBase(href: string, origin: string): string {
  const url = new URL(href, origin)
  if (url.origin !== origin || url.username || url.password || url.search || url.hash || !url.pathname.endsWith('/')) {
    throw new Error('入口路径无效，请检查反向代理配置')
  }
  return url.pathname
}

export function scopedApiUrl(path: string, base: string, origin: string): string {
  const url = new URL(path.startsWith('/api/') ? base + path.slice(1) : path, origin)
  if (url.origin !== origin || url.username || url.password || url.hash || !url.pathname.startsWith(base + 'api/')) {
    throw new Error('无效的入口 API 地址')
  }
  return url.pathname + url.search
}

export function loginReturnPath(value: unknown): string {
  return typeof value === 'string' && /^\/(?![\/\\])/.test(value) && !value.includes('\\') && !/^\/admin\/login(?:[?#/]|$)/.test(value) ? value : '/'
}
