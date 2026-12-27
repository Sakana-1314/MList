<script setup lang="ts">
import { computed, nextTick, onDeactivated, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NButton, NIcon, NResult, NSpin, useMessage, useThemeVars } from 'naive-ui'
import {
  ChevronBackOutline,
  ChevronForwardOutline,
  CopyOutline,
  DownloadOutline,
  FolderOpenOutline,
  OpenOutline,
} from '@vicons/ionicons5'
import type { Entry } from '@/api/types'
import { fsApi } from '@/api/fs'
import { ApiError } from '@/api/http'
import VideoPlayer from '@/components/player/VideoPlayer.vue'
import { sortEntries } from '@/components/files/sort'
import { dropAppTab, replaceTabPath } from '@/composables/useAppTabs'
import { useCopy } from '@/composables/useCopy'
import { useNavigationStore } from '@/stores/navigation'
import { baseName, filesRoute, parentPath, virtualPath, watchRoute } from '@/utils/path'
import { formatDate, formatDuration, formatSize } from '@/utils/format'
import { triggerDownload } from '@/utils/download'

const route = useRoute()
const router = useRouter()
const message = useMessage()
const copy = useCopy()
const navigation = useNavigationStore()
const vars = useThemeVars()
const styleVars = computed<Record<string, string>>(() => ({ '--watch-accent': vars.value.primaryColor }))

/** 当前视频路径：只在 watch 路由下读取，避免切到别的页面时误触发重新加载。 */
const videoPath = computed(() => (route.name === 'watch' ? virtualPath(route) : ''))

const entry = ref<Entry | null>(null)
const playlist = ref<Entry[]>([])
const loading = ref(true)
const error = ref<{ status: number; title: string; desc: string } | null>(null)
let loadSeq = 0

const playlistRef = ref<HTMLElement | null>(null)

function redirectToRoot(tip: string): void {
  message.warning(tip)
  dropAppTab('watch')
  void router.replace(filesRoute('/'))
}

function describeError(e: unknown): { status: number; title: string; desc: string } {
  const err = e instanceof ApiError ? e : new ApiError(0, '加载失败')
  if (err.status === 403) return { status: 403, title: '无权访问', desc: err.message }
  return { status: err.status, title: '无法播放', desc: err.message || '请稍后重试' }
}

async function load(): Promise<void> {
  const path = videoPath.value
  if (!path || path === '/') {
    redirectToRoot('路径不存在，已返回根目录')
    return
  }
  const seq = ++loadSeq
  loading.value = true
  error.value = null
  try {
    const e = await fsApi.stat(path, { silent: true })
    if (seq !== loadSeq) return
    if (e.is_dir || e.kind !== 'video') {
      // 不是视频（目录 / 图片等）：交回文件页按类型处理
      dropAppTab('watch')
      void router.replace(filesRoute(path))
      return
    }
    entry.value = e
    const parent = parentPath(path)
    navigation.setCurrentDir(parent)
    // 直接打开旧的文件页地址时，文件标签可能被记成了视频文件本身；
    // 这里把它纠正回视频所在目录，点「文件」标签才能回到文件夹。
    replaceTabPath(
      'files',
      router.resolve(filesRoute(path)).fullPath,
      router.resolve(filesRoute(parent)).fullPath,
    )
    try {
      const r = await fsApi.list(parent, { silent: true, digest: false })
      if (seq !== loadSeq) return
      const videos = r.entries.filter((x) => !x.is_dir && x.kind === 'video')
      playlist.value = sortEntries(videos, { key: 'name', order: 'ascend' })
      if (!playlist.value.some((x) => x.path === e.path)) playlist.value = [e]
    } catch {
      if (seq === loadSeq) playlist.value = [e]
    }
  } catch (e) {
    if (seq !== loadSeq) return
    const err = e instanceof ApiError ? e : new ApiError(0, '加载失败')
    if (err.status === 401) return
    if (err.status === 404) {
      redirectToRoot('视频不存在，已返回根目录')
      return
    }
    entry.value = null
    error.value = describeError(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  videoPath,
  (path) => {
    if (!path) return
    void load()
  },
  { immediate: true },
)

/** 播放列表里当前视频的位置；用于上一条 / 下一条。 */
const currentIndex = computed(() => {
  const path = entry.value?.path
  return path ? playlist.value.findIndex((x) => x.path === path) : -1
})
const hasPrev = computed(() => currentIndex.value > 0)
const hasNext = computed(() => currentIndex.value >= 0 && currentIndex.value < playlist.value.length - 1)

function go(path: string): void {
  if (!path || path === entry.value?.path) return
  void router.replace(watchRoute(path))
}

function goPrev(): void {
  if (hasPrev.value) go(playlist.value[currentIndex.value - 1]!.path)
}
function goNext(): void {
  if (hasNext.value) go(playlist.value[currentIndex.value + 1]!.path)
}

function backToFolder(): void {
  const path = entry.value?.path || videoPath.value
  if (path) void router.push(filesRoute(parentPath(path)))
}

function download(): void {
  if (entry.value) triggerDownload(entry.value.path, entry.value.name)
}

function openRaw(): void {
  if (entry.value) window.open(fsApi.rawUrl(entry.value.path), '_blank', 'noopener')
}

function copyLink(): void {
  const path = entry.value?.path
  if (!path) return
  const href = new URL(router.resolve(watchRoute(path)).href, location.href).href
  void copy(href, '播放链接已复制')
}

/** 切列表时把当前项滚进可视区。 */
watch(
  () => entry.value?.path,
  async () => {
    await nextTick()
    playlistRef.value?.querySelector<HTMLElement>('.pl-item.is-active')?.scrollIntoView({ block: 'nearest' })
  },
)

onDeactivated(() => {
  // 播放器自己会在 deactivated 时暂停；这里只清掉一次性的错误态，切回来会重新加载。
  error.value = null
})
</script>

<template>
  <div class="watch-page" :style="styleVars">
    <div class="watch-main">
      <div class="stage" :class="{ 'is-empty': !entry }">
        <n-spin v-if="loading && !entry" class="center" size="large" />
        <video-player v-else-if="entry" :key="entry.path" :entry="entry" />
        <n-result
          v-else-if="error"
          class="center"
          :status="error.status === 403 ? '403' : 'error'"
          :title="error.title"
          :description="error.desc"
        >
          <template #footer>
            <n-button @click="backToFolder">返回所在文件夹</n-button>
            <n-button type="primary" style="margin-left: 8px" @click="load">重试</n-button>
          </template>
        </n-result>
      </div>

      <div v-if="entry" class="head">
        <h1 class="title" :title="entry.name">{{ entry.name }}</h1>
        <div class="meta">
          {{ formatSize(entry.size) }}
          <template v-if="entry.duration"> · {{ formatDuration(entry.duration) }}</template>
          <template v-if="entry.width && entry.height"> · {{ entry.width }}×{{ entry.height }}</template>
          · {{ formatDate(entry.mod_time) }}
        </div>
        <div class="actions">
          <n-button size="small" :disabled="!hasPrev" @click="goPrev">
            <template #icon><n-icon :component="ChevronBackOutline" /></template>
            上一个
          </n-button>
          <n-button size="small" :disabled="!hasNext" @click="goNext">
            下一个
            <template #icon><n-icon :component="ChevronForwardOutline" /></template>
          </n-button>
          <span class="action-gap" />
          <n-button size="small" @click="download">
            <template #icon><n-icon :component="DownloadOutline" /></template>
            下载
          </n-button>
          <n-button size="small" @click="copyLink">
            <template #icon><n-icon :component="CopyOutline" /></template>
            复制链接
          </n-button>
          <n-button size="small" @click="openRaw">
            <template #icon><n-icon :component="OpenOutline" /></template>
            原文件
          </n-button>
          <n-button size="small" quaternary @click="backToFolder">
            <template #icon><n-icon :component="FolderOpenOutline" /></template>
            {{ baseName(parentPath(entry.path)) || '全部目录' }}
          </n-button>
        </div>
      </div>
    </div>

    <aside v-if="entry" class="playlist">
      <div class="pl-head">
        <span>播放列表</span>
        <span class="pl-count">{{ playlist.length }}</span>
      </div>
      <div ref="playlistRef" class="pl-list">
        <button
          v-for="item in playlist"
          :key="item.path"
          type="button"
          class="pl-item"
          :class="{ 'is-active': item.path === entry.path }"
          :title="item.name"
          @click="go(item.path)"
        >
          <span class="pl-name">{{ item.name }}</span>
          <span class="pl-time">{{ item.duration ? formatDuration(item.duration) : '' }}</span>
        </button>
      </div>
    </aside>
  </div>
</template>

<style scoped>
.watch-page {
  display: flex;
  flex: 1;
  min-height: 0;
  gap: 16px;
  padding: 12px 16px 16px;
}
.watch-main {
  display: flex;
  flex: 1;
  min-width: 0;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}
.stage {
  position: relative;
  flex: 1;
  min-height: 0;
  border-radius: 8px;
  background: #000;
  overflow: hidden;
}
.stage.is-empty {
  background: transparent;
}
.center {
  margin: auto;
}
.head {
  flex: none;
  min-width: 0;
}
.title {
  margin: 0;
  overflow: hidden;
  font-size: 18px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.meta {
  margin-top: 3px;
  font-size: 12.5px;
  opacity: 0.62;
}
.actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
}
.action-gap {
  flex: 1;
}
.playlist {
  display: flex;
  flex: none;
  flex-direction: column;
  width: clamp(240px, 22%, 320px);
  min-height: 0;
  padding: 10px;
  border: 1px solid rgb(127 139 158 / 18%);
  border-radius: 10px;
  background: rgb(127 139 158 / 4%);
}
.pl-head {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  padding: 0 4px 8px;
  font-size: 13px;
  font-weight: 600;
}
.pl-count {
  font-weight: 400;
  opacity: 0.55;
}
.pl-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}
.pl-item {
  display: flex;
  width: 100%;
  align-items: center;
  gap: 8px;
  padding: 7px 8px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: inherit;
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}
.pl-item:hover {
  background: rgb(127 139 158 / 12%);
}
.pl-item.is-active {
  background: color-mix(in srgb, var(--watch-accent) 16%, transparent);
  color: var(--watch-accent);
  font-weight: 600;
}
.pl-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pl-time {
  flex: none;
  font-size: 11px;
  opacity: 0.6;
  font-variant-numeric: tabular-nums;
}
@media (max-width: 900px) {
  .watch-page {
    flex-direction: column;
    overflow-y: auto;
  }
  .watch-main {
    flex: none;
    min-height: auto;
  }
  .stage {
    flex: none;
    aspect-ratio: 16 / 9;
  }
  .playlist {
    width: 100%;
    max-height: 240px;
  }
}
@media (max-width: 768px) {
  .watch-page {
    padding: 8px 10px 12px;
  }
  .title {
    font-size: 16px;
  }
  .actions {
    gap: 6px;
  }
}
</style>
