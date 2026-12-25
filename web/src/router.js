import { createRouter, createWebHashHistory } from 'vue-router'
import { getToken } from './api'

const routes = [
  { path: '/login', name: 'login', component: () => import('./views/Login.vue') },
  { path: '/', name: 'home', component: () => import('./views/Home.vue'), meta: { tab: true } },
  { path: '/logs', name: 'logs', component: () => import('./views/Logs.vue'), meta: { tab: true } },
  { path: '/coach', name: 'coach', component: () => import('./views/Coach.vue'), meta: { tab: true } },
  { path: '/me', name: 'me', component: () => import('./views/Me.vue'), meta: { tab: true } },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

const router = createRouter({
  history: createWebHashHistory(),
  routes,
})

router.beforeEach((to) => {
  const authed = !!getToken()
  if (!authed && to.name !== 'login') return { name: 'login' }
  if (authed && to.name === 'login') return { name: 'home' }
  return true
})

export default router
