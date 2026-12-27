<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  NButton,
  NCard,
  NEmpty,
  NGrid,
  NGridItem,
  NIcon,
  NSkeleton,
  NTag,
  useThemeVars,
} from 'naive-ui'
import { CloudOutline, DesktopOutline, GlobeOutline, RefreshOutline, ServerOutline } from '@vicons/ionicons5'
import type { ServiceStatus, SystemInfo } from '@/api/types'
import { systemApi } from '@/api/system'

/**
 * 管理控制台 → 服务状态：服务器版本、地址、ffmpeg 与各协议的运行状态。
 * 业务端的「连接方式」只保留用户需要的连接说明，不再展示这些运维信息。
 */
const vars = useThemeVars()

const info = ref<SystemInfo | null>(null)
const loading = ref(true)
const failed = ref(false)

async function load(): Promise<void> {
  loading.value = true
  failed.value = false
  try {
    info.value = await systemApi.info()
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
onMounted(load)

function statusTag(s: ServiceStatus | null): { type: 'success' | 'error' | 'default' | 'warning'; text: string } {
  if (!s || !s.enabled) return { type: 'default', text: '未启用' }
  if (s.error) return { type: 'error', text: '异常' }
  if (s.running) return { type: 'success', text: '运行中' }
  return { type: 'warning', text: '未运行' }
}

const services = computed(() => {
  const i = info.value
  if (!i) return []
  return [
    { key: 'http', name: 'Web / HTTP', icon: GlobeOutline, status: { enabled: true, running: true, port: i.http_port } as ServiceStatus },
    { key: 'webdav', name: 'WebDAV', icon: CloudOutline, status: i.services.webdav },
    { key: 'smb', name: 'SMB', icon: DesktopOutline, status: i.services.smb },
    { key: 's3', name: 'S3', icon: ServerOutline, status: i.services.s3 },
  ]
})
</script>

<template>
  <div class="page">
    <h2 class="page-title">服务状态</h2>

    <div v-if="loading && !info">
      <n-skeleton height="90px" :sharp="false" style="margin-bottom: 16px" />
      <n-skeleton height="220px" :sharp="false" />
    </div>
    <n-empty v-else-if="failed && !info" description="无法获取系统信息">
      <template #extra><n-button size="small" @click="load">重试</n-button></template>
    </n-empty>

    <template v-else-if="info">
      <n-card size="small" class="mb">
        <div class="host-row">
          <div class="host-info">
            <div class="label">服务器</div>
            <div class="value">MList <span class="ver">v{{ info.version }}</span></div>
            <div class="label sub">主机名：{{ info.hostname || '-' }}</div>
          </div>
          <div class="host-info addresses">
            <div class="label">地址</div>
            <div class="value mono">{{ info.addresses.length ? info.addresses.join(' · ') : '-' }}</div>
          </div>
          <div class="host-info">
            <div class="label">ffmpeg</div>
            <div class="value">
              <n-tag size="small" :bordered="false" :type="info.ffmpeg ? 'success' : 'warning'">
                {{ info.ffmpeg ? '可用' : '未安装，视频转码不可用' }}
              </n-tag>
            </div>
          </div>
          <n-button quaternary circle :loading="loading" @click="load">
            <template #icon><n-icon :component="RefreshOutline" /></template>
          </n-button>
        </div>
      </n-card>

      <n-grid cols="1 s:2 l:4" responsive="screen" :x-gap="12" :y-gap="12">
        <n-grid-item v-for="s in services" :key="s.key">
          <n-card size="small" class="svc">
            <div class="svc-head">
              <n-icon :component="s.icon" size="20" :color="vars.primaryColor" />
              <span class="svc-name">{{ s.name }}</span>
              <n-tag size="small" round :bordered="false" :type="statusTag(s.status).type">{{ statusTag(s.status).text }}</n-tag>
            </div>
            <div class="svc-body">
              <div>端口：<b>{{ s.status.port || '-' }}</b></div>
              <div v-if="s.status.error" class="svc-err">{{ s.status.error }}</div>
            </div>
          </n-card>
        </n-grid-item>
      </n-grid>

      <p class="config-hint">服务开关与端口在服务器 <code>config.yaml</code> 的 <code>services</code> 中配置，修改后重启生效。</p>
    </template>
  </div>
</template>

<style scoped>
.mb {
  margin-bottom: 16px;
}
.host-row {
  display: flex;
  gap: 28px;
  align-items: flex-end;
  flex-wrap: wrap;
}
.host-info {
  min-width: 0;
}
.host-info .label {
  margin-bottom: 4px;
  font-size: 12px;
  opacity: 0.6;
}
.host-info .value {
  font-weight: 600;
}
.host-info .sub {
  margin-top: 4px;
  font-weight: 400;
}
.addresses {
  flex: 1;
  min-width: 180px;
}
.addresses .value {
  font-size: 12.5px;
  font-weight: 400;
  word-break: break-all;
}
.ver {
  margin-left: 4px;
  font-size: 12px;
  font-weight: 400;
  opacity: 0.6;
}
.svc {
  height: 100%;
}
.svc-head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.svc-name {
  flex: 1;
  font-weight: 600;
}
.svc-body {
  margin-top: 8px;
  font-size: 13px;
}
.svc-err {
  color: #d03050;
  word-break: break-all;
}
.config-hint {
  margin: 16px 0 0;
  font-size: 12.5px;
  opacity: 0.65;
}
</style>
