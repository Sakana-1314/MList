<script setup lang="ts">
import { computed, h, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NIcon, NMenu, type MenuOption } from 'naive-ui'
import {
  CubeOutline,
  OptionsOutline,
  PeopleOutline,
  ServerOutline,
} from '@vicons/ionicons5'

/**
 * 管理端（`/admin`）侧栏菜单：与业务菜单共用同一套布局与样式，
 * 只是菜单项换成系统管理页面。业务侧栏里不再出现这些入口。
 */
defineProps<{ collapsed?: boolean }>()
const emit = defineEmits<{ navigate: [] }>()

const route = useRoute()
const router = useRouter()

const icon = (c: Component) => () => h(NIcon, null, { default: () => h(c) })

const options = computed<MenuOption[]>(() => [
  { label: '用户管理', key: 'admin-users', icon: icon(PeopleOutline) },
  { label: '桶管理', key: 'admin-buckets', icon: icon(CubeOutline) },
  { label: '系统管理', key: 'admin-system', icon: icon(OptionsOutline) },
  { label: '服务状态', key: 'admin-services', icon: icon(ServerOutline) },
])

const active = computed(() => (typeof route.name === 'string' ? route.name : ''))

function onSelect(key: string): void {
  emit('navigate')
  if (key === active.value) return
  void router.push({ name: key })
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
