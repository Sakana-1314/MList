<script setup lang="ts">
import { computed, ref, watch, type CSSProperties } from 'vue'
import { useRoute, useRouter, type RouteLocationNormalizedLoaded } from 'vue-router'
import {
  NDrawer,
  NDrawerContent,
  NIcon,
  NLayout,
  NLayoutContent,
  NLayoutHeader,
  NLayoutSider,
  NTooltip,
  useThemeVars,
} from 'naive-ui'
import { MenuOutline, SearchOutline } from '@vicons/ionicons5'
import AppLogo from '@/components/common/AppLogo.vue'
import AppMenu from '@/components/common/AppMenu.vue'
import UploadQueuePanel from '@/components/files/UploadQueuePanel.vue'
import AdminMenu from '@/layouts/AdminMenu.vue'
import AppTabs from '@/layouts/AppTabs.vue'
import UserMenu from '@/layouts/UserMenu.vue'
import { usePrefsStore } from '@/stores/prefs'
import { useNavigationStore } from '@/stores/navigation'
import { useIsMobile } from '@/composables/useIsMobile'
import { isTabRoute, MAX_APP_TABS, tabCacheKey } from '@/composables/useAppTabs'

const route = useRoute()
const router = useRouter()
const prefs = usePrefsStore()
const navigation = useNavigationStore()
const isMobile = useIsMobile()
const vars = useThemeVars()

/** `/admin` 路由组传入 true：换成管理端菜单与品牌，业务菜单里不再放管理入口。 */
const props = withDefaults(defineProps<{ admin?: boolean }>(), { admin: false })

const drawerOpen = ref(false)

watch(
  () => route.fullPath,
  () => (drawerOpen.value = false),
)
watch(isMobile, (m) => {
  if (!m) drawerOpen.value = false
})

/**
 * 侧栏与移动抽屉都改成纵向弹性容器：品牌行、菜单、左下角用户菜单三段。
 * 覆盖滚动容器自带的 `overflow: auto`，让滚动只发生在菜单区，
 * 用户菜单固定在左下角、不随菜单滚走。
 */
// 高度必须给满：Naive 的滚动容器内容层默认按内容高度，不给 100% 时
// flex:1 的菜单区撑不开，用户区会停在菜单下方而不是贴住侧栏底部。
const columnStyle: CSSProperties = { display: 'flex', flexDirection: 'column', height: '100%', overflow: 'hidden' }

/** 顶部导航条与移动端菜单按钮的主题色（避免在样式里写死颜色） */
const shellVars = computed<Record<string, string>>(() => ({
  '--shell-primary': vars.value.primaryColor,
  '--shell-surface': vars.value.cardColor,
  // 内容区与激活标签共用同一个底色，标签才能和页面无缝连成一片
  '--shell-bg': vars.value.bodyColor,
}))

/** 当前页是否作为标签页打开（决定走 keep-alive 还是每次重新挂载）。 */
function isTabPage(current: RouteLocationNormalizedLoaded): boolean {
  return isTabRoute(current) && typeof current.name === 'string'
}

/**
 * 打开搜索页：以最近浏览的目录为默认范围。
 * 搜索页本身是标签页，已打开时直接激活；不在搜索页时点击才导航，避免清空正在输入的搜索。
 */
function openSearch(): void {
  if (route.name === 'search') return
  const dir = navigation.currentDir
  void router.push({ name: 'search', query: dir === '/' ? {} : { path: dir } })
}

const brandSubtitle = computed(() => (props.admin ? '管理控制台' : undefined))
</script>

<template>
  <n-layout has-sider position="absolute" class="main-layout" :style="shellVars">
    <n-layout-sider
      v-if="!isMobile"
      bordered
      collapse-mode="width"
      :collapsed-width="64"
      :width="220"
      :collapsed="prefs.siderCollapsed"
      show-trigger="bar"
      :native-scrollbar="false"
      :content-style="columnStyle"
      @collapse="prefs.siderCollapsed = true"
      @expand="prefs.siderCollapsed = false"
    >
      <div class="sider-brand">
        <app-logo :collapsed="prefs.siderCollapsed" :subtitle="brandSubtitle" />
      </div>
      <div class="sider-menu">
        <admin-menu v-if="props.admin" :collapsed="prefs.siderCollapsed" />
        <app-menu v-else :collapsed="prefs.siderCollapsed" />
      </div>
      <!-- 左下角用户菜单：外观 / 账号设置 / 退出登录，与「电气无忧」的位置一致 -->
      <div class="sider-user"><user-menu :collapsed="prefs.siderCollapsed" :admin="props.admin" /></div>
    </n-layout-sider>

    <n-drawer v-if="isMobile" v-model:show="drawerOpen" placement="left" :width="240">
      <n-drawer-content
        :native-scrollbar="false"
        body-content-style="padding: 0; display: flex; flex-direction: column; overflow: hidden; height: 100%"
      >
        <div class="drawer-brand"><app-logo :subtitle="brandSubtitle" /></div>
        <div class="drawer-menu">
          <admin-menu v-if="props.admin" @navigate="drawerOpen = false" />
          <app-menu v-else @navigate="drawerOpen = false" />
        </div>
        <div class="drawer-user">
          <!-- 抽屉内的下拉浮层挂在 body 上，必须显式高于抽屉（2000），否则会被抽屉与遮罩压住 -->
          <user-menu :z-index="2001" :admin="props.admin" @navigate="drawerOpen = false" />
        </div>
      </n-drawer-content>
    </n-drawer>

    <n-layout>
      <!-- 导航条本体就是标签栏（版式对齐「电气无忧」）：当前页由激活标签呈现，不再单独写页面名，
           也不在条上放搜索 / 主题 / 用户按钮——它们都收进了左下角用户菜单。 -->
      <n-layout-header bordered class="header">
        <button
          v-if="isMobile"
          type="button"
          class="menu-toggle"
          aria-label="打开导航菜单"
          @click="drawerOpen = true"
        >
          <n-icon :size="18"><MenuOutline /></n-icon>
        </button>
        <app-tabs />
        <n-tooltip v-if="!props.admin">
          <template #trigger>
            <button type="button" class="header-search" aria-label="搜索当前目录" @click="openSearch">
              <n-icon :size="17"><SearchOutline /></n-icon>
            </button>
          </template>
          搜索当前目录
        </n-tooltip>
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

    <upload-queue-panel />
  </n-layout>
</template>

<style scoped>
/* 顶部导航条：40px（移动端 48px）的扁平条，本体就是标签栏。
   半透明表面 + 毛玻璃与「电气无忧」一致，右侧留 28px 与内容区对齐，
   左侧收到 8px 让首个「⋯」贴近侧栏。 */
.header {
  display: flex;
  height: 40px;
  align-items: stretch;
  gap: 8px;
  padding: 0 28px 0 8px;
  background: color-mix(in srgb, var(--shell-surface) 92%, transparent);
  backdrop-filter: blur(12px);
}
.menu-toggle {
  display: grid;
  flex: none;
  align-self: center;
  width: 40px;
  height: 40px;
  place-items: center;
  padding: 0;
  border: 1px solid transparent;
  border-radius: 9px;
  color: inherit;
  background: transparent;
  cursor: pointer;
  transition:
    background-color 0.2s ease,
    border-color 0.2s ease;
}
.menu-toggle:hover,
.menu-toggle:focus-visible {
  border-color: color-mix(in srgb, var(--shell-primary) 30%, transparent);
  background: color-mix(in srgb, var(--shell-primary) 10%, transparent);
  outline: none;
}
/* 导航条最右侧的搜索入口：与左侧菜单按钮同一套轻量样式 */
.header-search {
  display: grid;
  flex: none;
  align-self: center;
  width: 32px;
  height: 32px;
  place-items: center;
  padding: 0;
  border: 1px solid transparent;
  border-radius: 8px;
  color: inherit;
  background: transparent;
  cursor: pointer;
  transition:
    background-color 0.2s ease,
    border-color 0.2s ease;
}
.header-search:hover,
.header-search:focus-visible {
  border-color: color-mix(in srgb, var(--shell-primary) 30%, transparent);
  background: color-mix(in srgb, var(--shell-primary) 10%, transparent);
  outline: none;
}
.content {
  top: 40px;
  background: var(--shell-bg);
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
/* 侧栏三段：品牌 / 菜单 / 用户区；滚动只发生在菜单区 */
.sider-brand,
.drawer-brand {
  flex: none;
}
.sider-menu {
  flex: 1 1 auto;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  padding-bottom: 8px;
}
.sider-user {
  flex: none;
  padding: 8px 10px 12px;
  border-top: 1px solid rgb(127 139 158 / 18%);
}
.drawer-menu {
  flex: 1 1 auto;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  padding: 8px 0;
}
.drawer-user {
  flex: none;
  padding: 10px 12px calc(12px + env(safe-area-inset-bottom));
  border-top: 1px solid rgb(127 139 158 / 18%);
}
@media (max-width: 768px) {
  .header {
    height: 48px;
    padding: 0 12px;
  }
  .content {
    top: 48px;
  }
}
</style>
