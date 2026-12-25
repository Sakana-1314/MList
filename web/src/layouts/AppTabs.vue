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
 * 顶部标签栏（就是导航条本身，不再单独显示页面名）。
 *
 * 每个打开过的页面一枚等宽标签，标题超长省略；页面实例由 MainLayout 的 keep-alive 保留，
 * 切标签不丢浏览位置（页面可按需在 activated 时刷新数据）。交互：点击切换、点「×」关闭（只剩一枚时不可关闭）、
 * 鼠标中键关闭；首个标签前的「⋯」可以批量关闭。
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
  '--tab-text': vars.value.textColor2,
  '--tab-text-strong': vars.value.textColor1,
  '--tab-muted': vars.value.textColor3,
  '--tab-hover': vars.value.hoverColor,
  '--tab-primary': vars.value.primaryColor,
}))
</script>

<template>
  <div class="app-tabs" :style="themeVars">
    <n-dropdown trigger="click" placement="bottom-start" :options="menuOptions" @select="onMenuSelect">
      <button type="button" class="app-tabs-more" aria-label="标签页操作" title="标签页操作">
        <n-icon :size="16"><EllipsisHorizontal /></n-icon>
      </button>
    </n-dropdown>
    <div ref="scroller" class="app-tabs-scroll" role="tablist" aria-label="已打开的页面">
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
  </div>
</template>

<style scoped>
.app-tabs {
  --tab-width: 128px;
  display: flex;
  flex: 1;
  min-width: 0;
  height: 100%;
  align-items: center;
  gap: 4px;
}
/* 批量操作入口：不占标签宽度，始终可见 */
.app-tabs-more {
  display: grid;
  flex: none;
  width: 24px;
  height: 24px;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 7px;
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
.app-tabs-scroll {
  /* 让标签的 offsetLeft 相对滚动容器计算（激活标签滚进可视区时要用） */
  position: relative;
  display: flex;
  flex: 1;
  min-width: 0;
  height: 100%;
  align-items: center;
  gap: 4px;
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}
.app-tabs-scroll::-webkit-scrollbar {
  display: none;
}
/* 等宽标签：标题再长也省略，不把后面的标签挤出去 */
.app-tab {
  display: flex;
  flex: none;
  width: var(--tab-width);
  height: 32px;
  align-items: center;
  gap: 2px;
  padding: 0 4px 0 10px;
  border-radius: 8px;
  color: var(--tab-text);
  font-size: 13px;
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
  color: var(--tab-primary);
  background: color-mix(in srgb, var(--tab-primary) 13%, transparent);
  font-weight: 600;
}
/* 不是标签的当前页：与标签同宽同高，不可关闭 */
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
  background: color-mix(in srgb, var(--tab-primary) 18%, transparent);
  outline: none;
  opacity: 1;
}
@media (max-width: 768px) {
  .app-tabs {
    --tab-width: 104px;
  }
  .app-tab {
    font-size: 12px;
  }
}
</style>
