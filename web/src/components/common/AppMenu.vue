<script setup lang="ts">
import { computed, h, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NIcon, NMenu, type MenuOption } from 'naive-ui'
import {
  FolderOpenOutline,
  GitNetworkOutline,
  SearchOutline,
  ShareSocialOutline,
} from '@vicons/ionicons5'
import { filesRoute } from '@/utils/path'

defineProps<{ collapsed?: boolean }>()
const emit = defineEmits<{ navigate: [] }>()

const route = useRoute()
const router = useRouter()

const icon = (c: Component) => () => h(NIcon, null, { default: () => h(c) })

/**
 * 业务端侧栏。管理类页面（用户 / 桶 / 系统 / 服务）不在业务菜单里：
 * 管理员从左下角用户菜单进入 `/admin` 管理控制台，普通用户看不到入口。
 */
const options = computed<MenuOption[]>(() => [
  { label: '文件', key: 'files', icon: icon(FolderOpenOutline) },
  { label: '搜索', key: 'search', icon: icon(SearchOutline) },
  { label: '我的分享', key: 'shares', icon: icon(ShareSocialOutline) },
  { label: '连接方式', key: 'mount', icon: icon(GitNetworkOutline) },
])

const active = computed(() => (typeof route.name === 'string' ? route.name : ''))

function onSelect(key: string): void {
  emit('navigate')
  if (key === active.value && key !== 'files') return
  if (key === 'files') void router.push(filesRoute('/'))
  else void router.push({ name: key })
}
</script>

<template>
  <n-menu
    :value="active"
    :options="options"
    :collapsed="collapsed"
    :collapsed-width="64"
    :collapsed-icon-size="22"
    :indent="20"
    @update:value="onSelect"
  />
</template>
