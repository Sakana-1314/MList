<script setup lang="ts">
import { computed, h, ref, watch, type Component } from 'vue'
import { useRoute, useRouter, type RouteLocationNormalizedLoaded } from 'vue-router'
import {
  NButton,
  NDrawer,
  NDrawerContent,
  NDropdown,
  NIcon,
  NLayout,
  NLayoutContent,
  NLayoutHeader,
  NLayoutSider,
  NTooltip,
  type DropdownOption,
} from 'naive-ui'
import {
  ContrastOutline,
  LogOutOutline,
  MenuOutline,
  MoonOutline,
  PersonCircleOutline,
  SearchOutline,
  SunnyOutline,
} from '@vicons/ionicons5'
import AppLogo from '@/components/common/AppLogo.vue'
import AppMenu from '@/components/common/AppMenu.vue'
import AccountModal from '@/components/common/AccountModal.vue'
import UploadQueuePanel from '@/components/files/UploadQueuePanel.vue'
import AppTabs from '@/layouts/AppTabs.vue'
import { useAuthStore } from '@/stores/auth'
import { usePrefsStore } from '@/stores/prefs'
import { useIsMobile } from '@/composables/useIsMobile'
import { isTabRoute, MAX_APP_TABS, resetAppTabs, tabCacheKey } from '@/composables/useAppTabs'
import { normalizePath } from '@/utils/path'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const prefs = usePrefsStore()
const isMobile = useIsMobile()

const drawerOpen = ref(false)
const accountOpen = ref(false)

watch(
  () => route.fullPath,
  () => (drawerOpen.value = false),
)
watch(isMobile, (m) => {
  if (!m) drawerOpen.value = false
})

const themeIcon = computed(() => (prefs.theme === 'auto' ? ContrastOutline : prefs.theme === 'dark' ? MoonOutline : SunnyOutline))
const themeLabel = computed(() =>
  prefs.theme === 'auto' ? '主题：跟随系统' : prefs.theme === 'dark' ? '主题：深色' : '主题：浅色',
)

const renderIcon = (c: Component) => () => h(NIcon, null, { default: () => h(c) })

const userOptions = computed<DropdownOption[]>(() => [
  {
    key: 'header',
    type: 'render',
    render: () =>
      h('div', { class: 'user-head' }, [
        h('div', { class: 'user-head-name' }, auth.user?.username ?? ''),
        h('div', { class: 'user-head-role' }, auth.isAdmin ? '管理员' : '普通用户'),
      ]),
  },
  { key: 'd1', type: 'divider' },
  { key: 'account', label: '账号设置', icon: renderIcon(PersonCircleOutline) },
  { key: 'logout', label: '退出登录', icon: renderIcon(LogOutOutline) },
])

async function onUserSelect(key: string): Promise<void> {
  if (key === 'account') accountOpen.value = true
  else if (key === 'logout') {
    // 标签页属于账号会话：退出时一并清掉，避免下一个登录的人看到上一个账号的页面
    resetAppTabs()
    await auth.logout()
    await router.replace({ name: 'login' })
  }
}

/** 当前页是否作为标签页打开（决定走 keep-alive 还是每次重新挂载）。 */
function isTabPage(current: RouteLocationNormalizedLoaded): boolean {
  return isTabRoute(current) && typeof current.name === 'string'
}

// Inside a folder the header search button carries that folder along as the
// search scope, so the query only looks at what the user is browsing.
const searchScope = computed(() => {
  if (route.name !== 'files') return ''
  const segs = Array.isArray(route.params.path) ? route.params.path : []
  const p = normalizePath('/' + segs.join('/'))
  return p === '/' ? '' : p
})

function goSearch(): void {
  if (route.name === 'search') {
    void router.push({ name: 'search', query: { ...route.query } })
    return
  }
  const path = searchScope.value
  void router.push({ name: 'search', query: path ? { path } : {} })
}
</script>

<template>
  <n-layout has-sider position="absolute" class="main-layout">
    <n-layout-sider
      v-if="!isMobile"
      bordered
      collapse-mode="width"
      :collapsed-width="64"
      :width="220"
      :collapsed="prefs.siderCollapsed"
      show-trigger="bar"
      :native-scrollbar="false"
      @collapse="prefs.siderCollapsed = true"
      @expand="prefs.siderCollapsed = false"
    >
      <app-logo :collapsed="prefs.siderCollapsed" />
      <app-menu :collapsed="prefs.siderCollapsed" />
    </n-layout-sider>

    <n-drawer v-if="isMobile" v-model:show="drawerOpen" placement="left" :width="240">
      <n-drawer-content :native-scrollbar="false" body-content-style="padding: 0">
        <app-logo />
        <app-menu @navigate="drawerOpen = false" />
      </n-drawer-content>
    </n-drawer>

    <n-layout>
      <n-layout-header bordered class="header">
        <n-button v-if="isMobile" quaternary circle @click="drawerOpen = true">
          <template #icon><n-icon :component="MenuOutline" /></template>
        </n-button>
        <!-- 导航条本体就是标签栏：当前页由激活标签呈现，不再单独写页面名 -->
        <app-tabs />
        <n-button class="header-search" quaternary circle @click="goSearch">
          <template #icon><n-icon :component="SearchOutline" /></template>
        </n-button>
        <n-tooltip>
          <template #trigger>
            <n-button quaternary circle @click="prefs.cycleTheme()">
              <template #icon><n-icon :component="themeIcon" /></template>
            </n-button>
          </template>
          {{ themeLabel }}（点击切换）
        </n-tooltip>
        <n-dropdown trigger="click" :options="userOptions" placement="bottom-end" @select="onUserSelect">
          <n-button quaternary class="user-btn">
            <template #icon><n-icon :component="PersonCircleOutline" /></template>
            <span v-if="!isMobile" class="user-name">{{ auth.user?.username }}</span>
          </n-button>
        </n-dropdown>
      </n-layout-header>

      <n-layout-content position="absolute" class="content">
        <router-view v-slot="{ Component, route: r }">
          <div class="page-host" :class="{ 'is-full': r.meta.fullHeight }">
            <!-- 标签页里的页面全部 keep-alive（上限与标签数一致）：
                 切标签只做激活 / 停用，不重新挂载（需要刷新数据由页面自己在 activated 时决定）；
                 关闭标签或超限淘汰时把实例代号 +1，下次打开是干净的新实例。
                 非标签页（404、登录、分享）不进缓存，保持每次进入重新初始化。 -->
            <keep-alive :max="MAX_APP_TABS">
              <component
                :is="Component"
                v-if="isTabPage(r)"
                :key="tabCacheKey(String(r.name))"
              />
            </keep-alive>
            <component
              :is="Component"
              v-if="!isTabPage(r)"
              :key="`plain:${String(r.name)}`"
            />
          </div>
        </router-view>
      </n-layout-content>
    </n-layout>

    <account-modal v-model:show="accountOpen" />
    <upload-queue-panel />
  </n-layout>
</template>

<style scoped>
.header {
  height: 56px;
  display: flex;
  align-items: center;
  gap: 8px;
  /* 左侧收紧：标签栏最左边的「⋯」尽量贴近侧栏，不在前面留一大片空白 */
  padding: 0 16px 0 8px;
}
.user-btn {
  padding: 0 8px;
}
.user-name {
  margin-left: 1px;
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.content {
  top: 56px;
}
/* 页面宿主：文件页需要撑满整个内容区（内部自己滚动），其余页面按内容高度排列 */
.page-host {
  min-height: 100%;
}
.page-host.is-full {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
}
@media (max-width: 768px) {
  .header {
    padding: 0 8px;
    gap: 2px;
  }
}
</style>

<style>
.user-head {
  padding: 8px 14px 6px;
}
.user-head-name {
  font-weight: 600;
}
.user-head-role {
  font-size: 12px;
  opacity: 0.6;
}
</style>
