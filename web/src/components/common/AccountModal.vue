<script setup lang="ts">
import { NDescriptions, NDescriptionsItem, NModal, NSwitch, NTabPane, NTabs, NTag } from 'naive-ui'
import ChangePasswordForm from './ChangePasswordForm.vue'
import TokensTab from '@/components/account/TokensTab.vue'
import S3KeysTab from '@/components/account/S3KeysTab.vue'
import { useAuthStore } from '@/stores/auth'
import { usePrefsStore } from '@/stores/prefs'
import { formatDate } from '@/utils/format'

const show = defineModel<boolean>('show', { default: false })
const auth = useAuthStore()
const prefs = usePrefsStore()
</script>

<template>
  <n-modal
    v-model:show="show"
    preset="card"
    title="账号设置"
    style="width: 720px; max-width: calc(100vw - 32px)"
    :mask-closable="false"
  >
    <n-tabs v-if="show" type="line" animated>
      <n-tab-pane name="info" tab="账号">
        <n-descriptions v-if="auth.user" :column="1" label-placement="left" size="small">
          <n-descriptions-item label="用户名">{{ auth.user.username }}</n-descriptions-item>
          <n-descriptions-item label="角色">
            <n-tag size="small" :type="auth.isAdmin ? 'warning' : 'default'" :bordered="false">
              {{ auth.isAdmin ? '管理员' : '普通用户' }}
            </n-tag>
          </n-descriptions-item>
          <n-descriptions-item label="创建时间">{{ formatDate(auth.user.created_at) }}</n-descriptions-item>
          <n-descriptions-item label="授权桶">
            <div class="mounts">
              <n-tag v-for="m in auth.user.grants" :key="m.bucket_id" size="small" :type="m.writable ? 'success' : 'default'" :bordered="false">
                {{ m.name }} · {{ m.writable ? '可写' : '只读' }}
              </n-tag>
              <span v-if="!auth.user.grants.length" class="muted">无</span>
            </div>
          </n-descriptions-item>
        </n-descriptions>
        <div class="pwd">
          <change-password-form show-cancel @done="show = false" @cancel="show = false" />
        </div>
      </n-tab-pane>

      <n-tab-pane name="tokens" tab="访问令牌"><tokens-tab /></n-tab-pane>
      <n-tab-pane name="s3" tab="S3 密钥"><s3-keys-tab /></n-tab-pane>
      <n-tab-pane name="play" tab="播放">
        <div class="pref">
          <div class="pref-text">
            <div class="pref-title">预缓存视频</div>
            <div class="pref-desc">
              浏览目录时提前把视频的开头（小视频则整段）缓存到浏览器与 CDN，点开播放更快。
              省流模式、2G/3G 或非 4G 蜂窝网络下会自动跳过。
            </div>
          </div>
          <n-switch v-model:value="prefs.precacheVideo" />
        </div>
      </n-tab-pane>
    </n-tabs>
  </n-modal>
</template>

<style scoped>
.mounts {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.pwd {
  max-width: 400px;
  margin-top: 20px;
}
.muted {
  opacity: 0.6;
}
.pref {
  display: flex;
  align-items: flex-start;
  gap: 16px;
  justify-content: space-between;
}
.pref-text {
  min-width: 0;
}
.pref-title {
  font-weight: 600;
}
.pref-desc {
  margin-top: 4px;
  font-size: 12.5px;
  line-height: 1.6;
  opacity: 0.65;
}
</style>
