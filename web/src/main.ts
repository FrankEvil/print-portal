import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { makeRouter } from './router'
import { loadEntry } from './api'
import './theme'
import './styles.css'

async function start() {
  const root = document.getElementById('app')!
  root.textContent = '正在连接打印门户…'
  try {
    await loadEntry()
    const router = makeRouter()
    createApp(App).use(createPinia()).use(router).mount(root)
  } catch (error) {
    root.textContent = ''
    const box = document.createElement('main')
    box.className = 'page'
    const title = document.createElement('h1')
    title.textContent = '打印门户暂时无法连接'
    const detail = document.createElement('p')
    detail.textContent = error instanceof Error ? error.message : '无法加载入口配置'
    const retry = document.createElement('button')
    retry.className = 'btn btn-primary'
    retry.textContent = '重试'
    retry.addEventListener('click', start, { once: true })
    box.append(title, detail, retry)
    root.append(box)
  }
}
void start()
