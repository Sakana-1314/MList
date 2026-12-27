import {
  createRouter,
  createWebHashHistory,
  createWebHistory,
  type LocationQuery,
  type RouteLocationRaw,
  type RouteRecordRaw,
} from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { feedback } from '@/composables/feedback'
import MainLayout from '@/layouts/MainLayout.vue'
import { filesRoute, watchRoute } from '@/utils/path'
import { documentTitle } from '@/utils/tabLabels'
import { USE_HASH_ROUTER } from '@/utils/routeMode'

declare module 'vue-router' {
  interface RouteMeta {
    /** 浏览器标题，同时也是顶部标签页的名字 */
    title?: string
    /** 公共页：不参与登录态检查，也不进标签页 */
    public?: boolean
    /** 仅管理员可访问 */
    admin?: boolean
    /** 需要撑满整个内容区的页面（文件页自己管滚动） */
    fullHeight?: boolean
  }
}

const APP_NAME = 'MList'

/**
 * 虚拟路径的承载方式：
 * - History 路由（默认）：`/files#/dir`、`/watch#/dir/a.mp4`，路径只放在 `#` 后，
 *   服务端只需处理 `/files`、`/watch` 两个入口，不再需要任意深路径的 SPA 回退；
 * - hash 路由（静态托管 / 演示站）：`#/files/dir`、`#/watch/dir/a.mp4`（hash 里不能再嵌一层 `#`）。
 */
const filesRecord: RouteRecordRaw = USE_HASH_ROUTER
  ? {
      path: 'files/:path(.*)*',
      name: 'files',
      component: () => import('@/views/FilesView.vue'),
      meta: { title: '文件', fullHeight: true },
    }
  : {
      path: 'files',
      name: 'files',
      component: () => import('@/views/FilesView.vue'),
      meta: { title: '文件', fullHeight: true },
    }

const watchRecord: RouteRecordRaw = USE_HASH_ROUTER
  ? {
      path: 'watch/:path(.*)*',
      name: 'watch',
      component: () => import('@/views/WatchView.vue'),
      meta: { title: '视频播放', fullHeight: true },
    }
  : {
      path: 'watch',
      name: 'watch',
      component: () => import('@/views/WatchView.vue'),
      meta: { title: '视频播放', fullHeight: true },
    }

/** 逐段解码：旧链接里的文件名可能带空格 / 中文 / 百分号。 */
function decodePath(raw: string): string {
  return raw
    .split('/')
    .map((s) => {
      try {
        return decodeURIComponent(s)
      } catch {
        return s
      }
    })
    .join('/')
}

/**
 * 未匹配路径：
 * - 旧格式 `/files/<path>`、`/watch/<path>` 迁移到新的 hash 格式（保留 query）；
 * - 其它一律回到文件页根目录（需求：404 自动重定向 / 根目录）。
 */
function legacyRedirect(to: { path: string; query: LocationQuery }): RouteLocationRaw {
  if (!USE_HASH_ROUTER) {
    const match = /^\/(files|watch)\/(.+)$/.exec(to.path)
    if (match) {
      const target = '/' + decodePath(match[2]!)
      return match[1] === 'files' ? filesRoute(target, to.query) : watchRoute(target, to.query)
    }
  }
  return filesRoute('/')
}

const routes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/LoginView.vue'),
    meta: { title: '登录', public: true },
  },
  {
    // 分享链接：无需登录的只读文件夹浏览
    path: '/s/:token',
    name: 'share-public',
    component: () => import('@/views/PublicShareView.vue'),
    meta: { title: '文件分享', public: true },
  },
  {
    path: '/',
    component: MainLayout,
    children: [
      { path: '', redirect: '/files' },
      filesRecord,
      watchRecord,
      {
        path: 'search',
        name: 'search',
        component: () => import('@/views/SearchView.vue'),
        meta: { title: '搜索' },
      },
      {
        path: 'shares',
        name: 'shares',
        component: () => import('@/views/SharesView.vue'),
        meta: { title: '我的分享' },
      },
      {
        path: 'mount',
        name: 'mount',
        component: () => import('@/views/MountView.vue'),
        meta: { title: '连接方式' },
      },
    ],
  },
  {
    // 管理控制台：与业务端共用同一套布局 / 标签栏 / 用户菜单，只是侧栏换成管理菜单。
    // 业务侧栏不再出现用户 / 桶 / 系统 / 服务入口，管理员从左下角用户菜单进入这里。
    path: '/admin',
    component: MainLayout,
    props: { admin: true },
    redirect: { name: 'admin-users' },
    meta: { admin: true, title: '管理控制台' },
    children: [
      {
        path: 'users',
        name: 'admin-users',
        component: () => import('@/views/admin/UsersView.vue'),
        meta: { title: '用户管理', admin: true },
      },
      {
        path: 'buckets',
        name: 'admin-buckets',
        component: () => import('@/views/admin/BucketsView.vue'),
        meta: { title: '桶管理', admin: true },
      },
      {
        path: 'system',
        name: 'admin-system',
        component: () => import('@/views/admin/SystemView.vue'),
        meta: { title: '系统管理', admin: true },
      },
      {
        path: 'services',
        name: 'admin-services',
        component: () => import('@/views/admin/ServicesView.vue'),
        meta: { title: '服务状态', admin: true },
      },
    ],
  },
  {
    // 未知路径不留在标签栏里：旧格式迁移，其余回文件页根目录
    path: '/:pathMatch(.*)*',
    redirect: legacyRedirect,
  },
]

export const router = createRouter({
  // 部署到子路径时（Vite base）路由也必须带上同样的前缀。
  history: USE_HASH_ROUTER
    ? createWebHashHistory(import.meta.env.BASE_URL)
    : createWebHistory(import.meta.env.BASE_URL),
  routes,
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  feedback.loadingBar?.start()
  const auth = useAuthStore()

  if (auth.token && !auth.user) await auth.fetchMe()

  if (to.meta.public) {
    if (to.name === 'login' && auth.isLoggedIn) {
      const redirect = typeof to.query.redirect === 'string' ? to.query.redirect : '/files'
      return redirect.startsWith('/') && !redirect.startsWith('//') ? redirect : '/files'
    }
    return true
  }

  if (!auth.isLoggedIn) {
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined }
  }

  if (to.matched.some((record) => record.meta.admin) && !auth.isAdmin) {
    feedback.message?.warning('需要管理员权限')
    return filesRoute('/')
  }
  return true
})

router.afterEach((to, _from, failure) => {
  if (failure) feedback.loadingBar?.error()
  else feedback.loadingBar?.finish()
  const title = documentTitle(to)
  document.title = title ? `${title} · ${APP_NAME}` : APP_NAME
})

router.onError(() => feedback.loadingBar?.error())
