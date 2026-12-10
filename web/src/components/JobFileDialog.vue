<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted } from 'vue'
import { useApiFile } from '../composables/useApiFile'

const props = defineProps<{ jobId: number }>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement | null>(null)
const source = computed(() => `/api/jobs/${props.jobId}/file`)
const { url, error } = useApiFile(source, ref('application/pdf'))

function onBackdropClick(e: MouseEvent) {
  if (e.target === dialog.value) dialog.value?.close()
}

onMounted(() => dialog.value?.showModal())
onUnmounted(() => dialog.value?.close())
</script>

<template>
  <dialog ref="dialog" class="job-file-dialog" aria-labelledby="job-file-title" @click="onBackdropClick" @close="emit('close')">
    <div class="job-file-inner">
      <header class="job-file-head">
        <strong id="job-file-title">任务 #{{ jobId }} 打印文件</strong>
        <div class="job-file-actions">
          <a v-if="url" class="btn btn-ghost btn-sm" :href="url" :download="`print-job-${jobId}.pdf`">下载 PDF</a>
          <button class="btn btn-ghost btn-sm" type="button" autofocus @click="dialog?.close()">关闭</button>
        </div>
      </header>
      <p v-if="error" class="job-file-error" role="alert">{{ error }}</p>
      <iframe v-else-if="url" :src="url" title="打印文件预览"></iframe>
      <p v-else class="job-file-loading">正在读取打印文件…</p>
    </div>
  </dialog>
</template>

<style scoped>
.job-file-dialog {
  width: min(92vw, 900px);
  max-height: 92vh;
  margin: auto;
  padding: 0;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: var(--surface);
  color: var(--text);
  box-shadow: var(--shadow-md);
  overflow: hidden;
}
.job-file-dialog::backdrop {
  background: rgb(15 23 42 / 55%);
  backdrop-filter: blur(2px);
}
.job-file-inner {
  display: flex;
  flex-direction: column;
  padding: 16px;
  gap: 12px;
}
.job-file-head {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 12px;
  align-items: center;
  justify-content: space-between;
}
.job-file-head strong {
  font-size: 15px;
  color: var(--text);
}
.job-file-actions {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-shrink: 0;
}
.job-file-error {
  margin: 0;
  padding: 12px 14px;
  border-radius: 10px;
  background: var(--danger-soft);
  color: var(--danger);
  font-size: 14px;
}
.job-file-loading {
  margin: 0;
  padding: 24px 0;
  text-align: center;
  color: var(--text-2);
  font-size: 14px;
}
iframe {
  width: 100%;
  height: 72vh;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface-2);
}
@media (max-width: 640px) {
  .job-file-dialog {
    width: calc(100vw - 24px);
    max-width: none;
  }
  .job-file-inner {
    padding: 12px;
  }
  iframe {
    height: 64vh;
  }
}
</style>
