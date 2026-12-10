import { createRouter, createWebHistory } from 'vue-router'
import { watch } from 'vue'
import { adminToken, entry, basePath } from './api'

export function makeRouter() {
  const router = createRouter({
    history: createWebHistory(basePath),
    routes: [
      { path: '/', name: 'print', component: () => import('./views/PrintView.vue') },
      { path: '/scan', name: 'scan', component: () => import('./views/ScanView.vue') },
      { path: '/admin/login', name: 'admin-login', component: () => import('./views/AdminLogin.vue') },
      {
        path: '/admin',
        component: () => import('./views/AdminLayout.vue'),
        children: [
          { path: '', name: 'admin-dashboard', component: () => import('./views/DashboardView.vue') },
          { path: 'printers', name: 'admin-printers', component: () => import('./views/PrintersView.vue') },
          { path: 'sharing', name: 'admin-sharing', component: () => import('./views/SharingView.vue') },
          { path: 'drivers', name: 'admin-drivers', component: () => import('./views/DriversView.vue') },
          { path: 'cups', name: 'admin-cups', component: () => import('./views/CupsView.vue') },
          { path: 'jobs', name: 'admin-jobs', component: () => import('./views/JobsView.vue') },
          { path: 'settings', name: 'admin-settings', component: () => import('./views/SettingsView.vue') },
          { path: 'logs', name: 'admin-logs', component: () => import('./views/LogsView.vue') },
        ],
      },
    ],
  })

  router.beforeEach((to) => {
    const cfg = entry.value!
    if (cfg.mode === 'fnos' && to.name === 'admin-login') return { path: '/' }
    if (cfg.mode === 'token' && cfg.auth_required && !adminToken.value && to.name !== 'admin-login') {
      return { name: 'admin-login', query: { redirect: to.fullPath } }
    }
    return true
  })
  watch(adminToken, (token) => {
    const current = router.currentRoute.value
    if (!token && entry.value?.mode === 'token' && entry.value.auth_required && current.name !== 'admin-login') {
      void router.replace({ name: 'admin-login', query: { redirect: current.fullPath } })
    }
  })
  return router
}
