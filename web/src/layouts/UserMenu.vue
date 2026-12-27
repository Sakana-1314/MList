<script setup lang="ts">
import { computed, h, ref, type Component } from 'vue'
import { useRouter } from 'vue-router'
import { NDropdown, NIcon, useThemeVars, type DropdownOption } from 'naive-ui'
import {
  ArrowBackOutline,
  CheckmarkOutline,
  ContrastOutline,
  LogOutOutline,
  MoonOutline,
  PersonCircleOutline,
  SettingsOutline,
  SunnyOutline,
} from '@vicons/ionicons5'
import AccountModal from '@/components/common/AccountModal.vue'
import { useAuthStore } from '@/stores/auth'
import { usePrefsStore, type ThemePref } from '@/stores/prefs'
import { useNavigationStore } from '@/stores/navigation'
import { resetAppTabs } from '@/composables/useAppTabs'
import { filesRoute } from '@/utils/path'

/**
 * 侧栏（移动端抽屉）左下角的用户区，版式对齐「电气无忧」：
 * 一个整宽的用户按钮（头像 + 用户名 + 角色），下拉向上展开，
 * 里面是「外观」子菜单（自动 / 浅色 / 深色）、账号设置与退出登录。
 *
 * 侧栏折叠时只保留用户图标；移动端抽屉里由调用方传入更高的 z-index，
 * 否则 teleport 到 body 的下拉会被抽屉盖住。
 */
const props = withDefaults(
  defineProps<{
    /** 侧栏折叠时只保留用户图标 */
    collapsed?: boolean
    /** 下拉浮层的 z-index（移动端抽屉内需要高于抽屉） */
    zIndex?: number
    /** 管理端：菜单项换成「返回文件管理」，与业务端的「管理控制台」对称 */
    admin?: boolean
  }>(),
  { collapsed: false, zIndex: undefined, admin: false },
)
const emit = defineEmits<{ navigate: [] }>()

const router = useRouter()
const auth = useAuthStore()
const prefs = usePrefsStore()
const navigation = useNavigationStore()
const vars = useThemeVars()
const accountOpen = ref(false)

const renderIcon = (icon: Component) => () => h(NIcon, null, { default: () => h(icon) })

const themeIcon = computed(() =>
  prefs.theme === 'auto' ? ContrastOutline : prefs.theme === 'dark' ? MoonOutline : SunnyOutline,
)

const THEMES: { key: ThemePref; label: string }[] = [
  { key: 'auto', label: '跟随系统' },
  { key: 'light', label: '浅色' },
  { key: 'dark', label: '深色' },
]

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
  {
    key: 'theme',
    label: '外观',
    icon: renderIcon(themeIcon.value),
    children: THEMES.map((item) => ({
      key: `theme:${item.key}`,
      label: item.label,
      icon: prefs.theme === item.key ? renderIcon(CheckmarkOutline) : undefined,
    })),
  },
  ...(props.admin
    ? [{ key: 'business-console', label: '返回文件管理', icon: renderIcon(ArrowBackOutline) }]
    : auth.isAdmin
      ? [{ key: 'admin-console', label: '管理控制台', icon: renderIcon(SettingsOutline) }]
      : []),
  { key: 'account', label: '账号设置', icon: renderIcon(PersonCircleOutline) },
  { key: 'logout', label: '退出登录', icon: renderIcon(LogOutOutline) },
])

async function logout(): Promise<void> {
  // 标签页属于账号会话：退出时一并清掉，避免下一个登录的人看到上一个账号的页面
  resetAppTabs()
  navigation.reset()
  await auth.logout()
  await router.replace({ name: 'login' })
}

function onSelect(key: string): void {
  if (key === 'admin-console') {
    emit('navigate')
    void router.push({ name: 'admin-users' })
    return
  }
  if (key === 'business-console') {
    emit('navigate')
    void router.push(filesRoute('/'))
    return
  }
  if (key === 'account') {
    emit('navigate')
    accountOpen.value = true
    return
  }
  if (key === 'logout') {
    emit('navigate')
    void logout()
    return
  }
  if (key.startsWith('theme:')) {
    const theme = key.slice('theme:'.length)
    if (theme === 'auto' || theme === 'light' || theme === 'dark') prefs.theme = theme
  }
}

// 悬停底色 / 边框跟随主题色
const styleVars = computed<Record<string, string>>(() => ({
  '--user-hover': `color-mix(in srgb, ${vars.value.primaryColor} 10%, transparent)`,
  '--user-border': `color-mix(in srgb, ${vars.value.primaryColor} 30%, transparent)`,
  '--user-text': vars.value.textColor1,
  '--user-muted': vars.value.textColor3,
}))
</script>

<template>
  <div class="user-menu" :style="styleVars">
    <n-dropdown
      :options="userOptions"
      placement="top-start"
      trigger="click"
      :z-index="zIndex"
      @select="onSelect"
    >
      <button
        type="button"
        class="user-trigger"
        :class="{ compact: collapsed }"
        aria-label="打开用户菜单"
      >
        <span class="user-icon" aria-hidden="true">
          <n-icon :size="18"><PersonCircleOutline /></n-icon>
        </span>
        <span v-if="!collapsed" class="user-summary">
          <span class="user-name">{{ auth.user?.username }}</span>
          <span class="user-role">{{ auth.isAdmin ? '管理员' : '普通用户' }}</span>
        </span>
        <span v-if="!collapsed" class="user-caret" aria-hidden="true" />
      </button>
    </n-dropdown>
    <account-modal v-model:show="accountOpen" />
  </div>
</template>

<style scoped>
.user-menu {
  width: 100%;
}
/* 默认轻量，仅悬停与键盘聚焦时用主色浅背景 + 弱边框（与侧栏菜单项的交互一致） */
.user-trigger {
  display: flex;
  width: 100%;
  min-height: 44px;
  align-items: center;
  gap: 10px;
  padding: 6px 10px;
  border: 1px solid transparent;
  border-radius: 10px;
  color: inherit;
  background: transparent;
  cursor: pointer;
  transition:
    background-color 0.2s ease,
    border-color 0.2s ease;
}
.user-trigger:hover,
.user-trigger:focus-visible {
  border-color: var(--user-border);
  background: var(--user-hover);
  outline: none;
}
.user-trigger.compact {
  justify-content: center;
  padding: 6px 0;
}
.user-icon {
  display: grid;
  flex: none;
  place-items: center;
  color: var(--user-muted);
}
.user-summary {
  display: grid;
  flex: 1 1 auto;
  min-width: 0;
  gap: 2px;
  text-align: left;
}
.user-name,
.user-role {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-name {
  color: var(--user-text);
  font-size: 13px;
  font-weight: 600;
  line-height: 1.25;
}
.user-role {
  color: var(--user-muted);
  font-size: 12px;
  line-height: 1.25;
}
/* 下拉向上展开，箭头指向上方（与「电气无忧」的用户菜单一致） */
.user-caret {
  flex: none;
  width: 7px;
  height: 7px;
  margin-top: 3px;
  border-right: 1.5px solid var(--user-muted);
  border-bottom: 1.5px solid var(--user-muted);
  transform: rotate(-135deg);
}
</style>

<style>
/* 下拉里的账号抬头（teleport 到 body，scoped 样式带不上，放全局） */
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
