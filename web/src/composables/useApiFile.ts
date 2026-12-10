import { onScopeDispose, ref, watch, type Ref } from 'vue'
import { apiFetch } from '../api'

// Native iframe/img/download requests cannot attach a Direct entry's token.
// Fetch once and expose only an object URL with a known passive media type.
export function useApiFile(source: Ref<string>, mediaType: Ref<string>) {
  const url = ref('')
  const error = ref('')
  const stop = watch([source, mediaType], ([path, mime], _, onCleanup) => {
    url.value = ''
    error.value = ''
    if (!path) return
    const controller = new AbortController()
    let owned = ''
    onCleanup(() => {
      controller.abort()
      if (owned) URL.revokeObjectURL(owned)
    })
    void apiFetch(path, { signal: controller.signal }).then(async (response) => {
      const type = response.headers.get('Content-Type')?.split(';')[0].trim().toLowerCase()
      if (type !== mime) throw new Error('服务未返回预期的文件格式')
      const blob = await response.blob()
      if (!controller.signal.aborted) url.value = owned = URL.createObjectURL(blob)
    }).catch((e) => { if (!controller.signal.aborted) error.value = (e as Error).message })
  }, { immediate: true })
  onScopeDispose(stop)
  return { url, error }
}
