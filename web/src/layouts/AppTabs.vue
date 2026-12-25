<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NDropdown, NIcon, useThemeVars } from 'naive-ui'
import { CloseOutline, EllipsisHorizontal } from '@vicons/ionicons5'
import {
  activateTab,
  closeAllTabs,
  closeAppTab,
  closeOtherTabs,
  isTabRoute,
  trackRoute,
  useAppTabs,
} from '@/composables/useAppTabs'

/**
 * 顶部标签栏（导航条本体，没有单独页面名）。
 *
 * 版式对齐「电气无忧」：整条导航栏就是标签栏，标签顶角圆、底角直角并撑满条高；
 * 激活标签用页面底色并与下方内容区连成一片（底部 1px 同色阴影盖住导航条下边框）。
 * 每个标签等宽（文字区 8em + 关闭按钮与内边距 34px），标题超长省略；
 * 页面实例由 MainLayout 的 keep-alive 保留，切标签不丢浏览位置。
 * 交互：点击切换、点「×」关闭（只剩一枚时不可关闭）、鼠标中键关闭；
 * 首个标签前的「⋯」可以批量关闭。
 *
 * 当前页不是标签页（如 404）时，在末尾补一枚不可关闭的当前页签，
 * 导航条才不会出现「没有任何标签是激活的」而看不出自己在哪。
 */
const route = useRoute()
const router = useRouter()
const { tabs, activeKey } = useAppTabs()
const vars = useThemeVars()

// 每次路由变化同步标签：打开 / 更新当前标签；离开到公共页时取消激活态
watch(
  () => route.fullPath,
  () => trackRoute(route),
  { immediate: true },
)

/** 当前页不是标签页时，它的页面名（作为不可关闭的临时签显示）。 */
const currentChip = computed(() => {
  if (isTabRoute(route)) return null
  return typeof route.meta.title === 'string' && route.meta.title ? route.meta.title : null
})

function onAuxClick(event: MouseEvent, key: string): void {
  if (event.button !== 1) return
  event.preventDefault()
  closeAppTab(router, key)
}

/** 首个标签前的「⋯」菜单：批量关闭标签。 */
const menuOptions = computed(() => [
  { label: '关闭其他标签页', key: 'others', disabled: tabs.value.length <= 1 },
  { label: '关闭所有标签页', key: 'all', disabled: tabs.value.length === 0 },
])

function onMenuSelect(key: string): void {
  if (key === 'others') closeOtherTabs()
  else if (key === 'all') closeAllTabs(router)
}

// 标签一多就会横向滚动：切换后把激活标签滚进可视区，别让它停在屏幕外
const scroller = ref<HTMLElement | null>(null)
async function scrollToActive(): Promise<void> {
  await nextTick()
  const box = scroller.value
  const el = box?.querySelector<HTMLElement>('.app-tab.is-active')
  if (!box || !el) return
  const left = el.offsetLeft
  const right = left + el.offsetWidth
  if (left < box.scrollLeft) box.scrollTo({ left, behavior: 'smooth' })
  else if (right > box.scrollLeft + box.clientWidth) box.scrollTo({ left: right - box.clientWidth, behavior: 'smooth' })
}
watch(activeKey, () => void scrollToActive())
// 刷新后恢复的标签可能不在可视区（当前标签排在后面）：首屏也滚一次
onMounted(() => void scrollToActive())

// 颜色取当前主题的变量，浅色 / 深色不用各写一套
const themeVars = computed<Record<string, string>>(() => ({
  '--tab-text-strong': vars.value.textColor1,
  '--tab-muted': vars.value.textColor3,
  '--tab-hover': vars.value.hoverColor,
  '--tab-primary': vars.value.primaryColor,
  // 与内容区同色：激活标签贴着页面，不是浮在导航条上的色块
  '--tab-bg': vars.value.bodyColor,
}))
</script>

<template>
  <div ref="scroller" class="app-tabs" :style="themeVars" role="tablist" aria-label="已打开的页面">
    <n-dropdown trigger="click" placement="bottom-start" :options="menuOptions" @select="onMenuSelect">
      <button type="button" class="app-tabs-more" aria-label="标签页操作" title="标签页操作">
        <n-icon :size="16"><EllipsisHorizontal /></n-icon>
      </button>
    </n-dropdown>
    <div
      v-for="tab in tabs"
      :key="tab.key"
      class="app-tab"
      :class="{ 'is-active': tab.key === activeKey }"
      role="tab"
      :aria-selected="tab.key === activeKey"
      :title="tab.title"
      tabindex="0"
      @click="activateTab(router, tab.key)"
      @keydown.enter.prevent="activateTab(router, tab.key)"
      @keydown.space.prevent="activateTab(router, tab.key)"
      @auxclick="onAuxClick($event, tab.key)"
    >
      <span class="app-tab-label">{{ tab.title }}</span>
      <button
        v-if="tabs.length > 1"
        type="button"
        class="app-tab-close"
        :aria-label="`关闭 ${tab.title}`"
        :title="`关闭 ${tab.title}`"
        @click.stop="closeAppTab(router, tab.key)"
      >
        <n-icon :size="12"><CloseOutline /></n-icon>
      </button>
    </div>
    <!-- 当前页不是标签页（如 404）：临时签，不可关闭、不参与标签列表 -->
    <div v-if="currentChip" class="app-tab app-tab--current is-active" :title="currentChip" aria-current="page">
      <span class="app-tab-label">{{ currentChip }}</span>
    </div>
  </div>
</template>

<style scoped>
/* 导航条本体即标签栏，版式对齐「电气无忧」：
   不设背景、不在上下方向留内边距，标签撑满整条高度（扁平样式）。
   等宽：文字区正好放下 8 个中文字——1 个中文字 = 1em（= 标签字号 13px），
   所以文字区 8em = 104px，再加右侧关闭按钮 18px 与左右内边距，
   用固定 width 保证每枚完全一致；标题过长一律省略号，绝不被内容撑宽。 */
.app-tabs {
  --app-tab-font-size: 13px;
  /* 文字区：8 个中文字宽 */
  --app-tab-text-width: 8em;
  /* 左右装饰：左内边距 12px + 关闭按钮 18px + 右内边距 4px */
  --app-tab-decoration-width: 34px;
  /* 标签之间的横向间距 */
  --app-tab-gap: 4px;
  position: relative;
  display: flex;
  flex: 1;
  min-width: 0;
  height: 100%;
  align-items: stretch;
  gap: var(--app-tab-gap);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}
.app-tabs::-webkit-scrollbar {
  display: none;
}
/* 首个标签前的「⋯」批量操作入口：与标签同高同形（上圆下直），不参与标签列表 */
.app-tabs-more {
  display: grid;
  flex: none;
  width: 28px;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 8px 8px 0 0;
  color: var(--tab-muted);
  background: transparent;
  cursor: pointer;
  transition:
    background-color 0.16s ease,
    color 0.16s ease;
}
.app-tabs-more:hover,
.app-tabs-more:focus-visible {
  background: var(--tab-hover);
  color: var(--tab-text-strong);
  outline: none;
}
/* 标签形状：上方两角圆、底部两角是直角——激活标签贴着页面，不是四角圆角块。
   激活态靠颜色区分：底色取页面背景（与下方内容区同色），文字用主题色。
   底部再用 1px 同色阴影盖住导航条的下边框，激活标签与页面背景无缝连成一片。 */
.app-tab {
  display: flex;
  flex: none;
  width: calc(var(--app-tab-text-width) + var(--app-tab-decoration-width));
  align-items: center;
  gap: 4px;
  padding: 0 4px 0 12px;
  border-radius: 8px 8px 0 0;
  color: var(--tab-muted);
  font-size: var(--app-tab-font-size);
  line-height: 1;
  cursor: pointer;
  transition:
    background-color 0.16s ease,
    color 0.16s ease;
}
.app-tab:not(.is-active):hover {
  background: var(--tab-hover);
  color: var(--tab-text-strong);
}
.app-tab:focus-visible {
  outline: 2px solid var(--tab-primary);
  outline-offset: -2px;
}
.app-tab.is-active {
  background: var(--tab-bg);
  box-shadow: 0 1px 0 var(--tab-bg);
  color: var(--tab-primary);
  font-weight: 600;
}
/* 单据页 / 404 的临时签：与标签同宽同高，不可关闭、不参与标签列表 */
.app-tab--current {
  cursor: default;
}
.app-tab-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.app-tab-close {
  display: grid;
  flex: none;
  width: 18px;
  height: 18px;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 4px;
  color: inherit;
  background: transparent;
  cursor: pointer;
  opacity: 0.65;
}
.app-tab-close:hover,
.app-tab-close:focus-visible {
  background: rgb(127 139 158 / 18%);
  outline: none;
  opacity: 1;
}
</style>
