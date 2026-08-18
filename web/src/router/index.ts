import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'

const routes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/LoginView.vue'),
    meta: { public: true, layout: 'blank' },
  },
  { path: '/', name: 'dashboard', component: () => import('@/views/DashboardView.vue') },
  { path: '/spaces', name: 'spaces', component: () => import('@/views/SpacesView.vue') },
  {
    path: '/spaces/:id',
    name: 'space',
    component: () => import('@/views/SpaceDetailView.vue'),
    props: true,
  },
  { path: '/stacks', name: 'stacks', component: () => import('@/views/StacksView.vue') },
  {
    path: '/stacks/:id',
    name: 'stack',
    component: () => import('@/views/StackDetailView.vue'),
    props: true,
  },
  { path: '/nodes', name: 'nodes', component: () => import('@/views/NodesView.vue') },
  { path: '/networks', name: 'networks', component: () => import('@/views/NetworksView.vue') },
  { path: '/containers', name: 'containers', component: () => import('@/views/ContainersView.vue') },
  { path: '/firewall', name: 'firewall', component: () => import('@/views/FirewallView.vue') },
  { path: '/volumes', name: 'volumes', component: () => import('@/views/VolumesView.vue') },
  { path: '/images', name: 'images', component: () => import('@/views/ImagesView.vue') },
  {
    path: '/cloudflare',
    name: 'cloudflare',
    component: () => import('@/views/CloudflareView.vue'),
  },
  { path: '/backups', name: 'backups', component: () => import('@/views/BackupsView.vue') },
  { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory('/'),
  routes,
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  await auth.fetchState()

  if (to.meta.public) {
    // авторизованному на логине делать нечего
    if (auth.authenticated && !auth.setupRequired) return { name: 'dashboard' }
    return true
  }

  if (!auth.authenticated) {
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined }
  }
  return true
})

export default router
