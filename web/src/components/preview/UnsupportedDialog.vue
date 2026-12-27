<script setup lang="ts">
import { computed } from 'vue'
import { NButton, NIcon, NModal } from 'naive-ui'
import { DownloadOutline, OpenOutline } from '@vicons/ionicons5'
import type { Entry } from '@/api/types'
import { fsApi } from '@/api/fs'
import FileIcon from '@/components/common/FileIcon.vue'
import { KIND_META } from '@/utils/fileKind'
import { formatDate, formatSize } from '@/utils/format'
import { triggerDownload } from '@/utils/download'

/**
 * 不支持在线预览的文件：只给一个紧凑的说明窗（名称 / 类型 / 大小 / 时间 / 下载），
 * 不再用占满屏幕的预览浮层。
 */
const props = defineProps<{ entry: Entry | null }>()
const emit = defineEmits<{ close: [] }>()

const show = computed({
  get: () => props.entry !== null,
  set: (value: boolean) => {
    if (!value) emit('close')
  },
})

function openRaw(): void {
  if (props.entry) window.open(fsApi.rawUrl(props.entry.path), '_blank', 'noopener')
}
</script>

<template>
  <n-modal
    v-model:show="show"
    preset="card"
    title="文件信息"
    :bordered="false"
    :style="{ width: 'min(380px, 92vw)' }"
    :mask-closable="true"
  >
    <div v-if="entry" class="body">
      <file-icon :entry="entry" :size="52" />
      <div class="name" :title="entry.name">{{ entry.name }}</div>
      <div class="desc">该文件类型暂不支持在线预览</div>
      <dl>
        <dt>类型</dt>
        <dd>
          {{ KIND_META[entry.kind]?.label ?? '其他' }}<template v-if="entry.mime"> · {{ entry.mime }}</template>
        </dd>
        <dt>大小</dt>
        <dd>{{ formatSize(entry.size) }}（{{ entry.size.toLocaleString() }} 字节）</dd>
        <dt>修改时间</dt>
        <dd>{{ formatDate(entry.mod_time, 'YYYY-MM-DD HH:mm:ss') }}</dd>
        <dt>路径</dt>
        <dd class="path" :title="entry.path">{{ entry.path }}</dd>
      </dl>
      <div class="actions">
        <n-button type="primary" @click="triggerDownload(entry.path, entry.name)">
          <template #icon><n-icon :component="DownloadOutline" /></template>
          下载文件
        </n-button>
        <n-button @click="openRaw">
          <template #icon><n-icon :component="OpenOutline" /></template>
          打开原文件
        </n-button>
      </div>
    </div>
  </n-modal>
</template>

<style scoped>
.body {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  text-align: center;
}
.name {
  max-width: 100%;
  font-size: 16px;
  font-weight: 600;
  word-break: break-all;
}
.desc {
  font-size: 13px;
  opacity: 0.6;
}
dl {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 6px 14px;
  width: 100%;
  margin: 8px 0 14px;
  text-align: left;
  font-size: 13px;
}
dt {
  opacity: 0.55;
  white-space: nowrap;
}
dd {
  margin: 0;
  min-width: 0;
  word-break: break-all;
}
.path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
}
</style>
