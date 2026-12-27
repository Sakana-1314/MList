<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NEmpty,
  NIcon,
  NSelect,
  NSkeleton,
  NTabPane,
  NTabs,
} from 'naive-ui'
import { RefreshOutline } from '@vicons/ionicons5'
import type { ServiceStatus, SystemInfo } from '@/api/types'
import { systemApi } from '@/api/system'
import CopyBlock from '@/components/common/CopyBlock.vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()

const info = ref<SystemInfo | null>(null)
const loading = ref(true)
const failed = ref(false)
const host = ref('')

// The browser knows how this page was actually reached (reverse proxy, HTTPS,
// custom port), which the server cannot tell from its own interface list.
const CURRENT = '__current__'
const currentHost = location.host
const currentOrigin = location.origin.replace(/\/+$/, '')
// location.hostname keeps the brackets of an IPv6 literal; SMB wants the bare
// address while URL templates want them back.
const currentHostname = location.hostname.replace(/^\[|\]$/g, '')
const usingCurrent = computed(() => host.value === CURRENT)

async function load(): Promise<void> {
  loading.value = true
  failed.value = false
  try {
    info.value = await systemApi.info()
    if (!host.value || !hostOptions.value.some((o) => o.value === host.value)) host.value = hostOptions.value[0]?.value ?? ''
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
onMounted(load)

/** Bare host (no port) used by SMB, which never follows the HTTP port. */
const selectedHostname = computed(() => {
  if (usingCurrent.value) return currentHostname
  const v = host.value
  return v.startsWith('[') ? v.slice(1, v.indexOf(']')) : v.split(':')[0]
})

const hostOptions = computed(() => {
  const opts: { label: string; value: string }[] = [{ label: `当前访问（${currentHost}）`, value: CURRENT }]
  const i = info.value
  if (!i) return opts
  for (const a of i.addresses) {
    if (a === currentHostname || a === currentHost) continue
    opts.push({ label: a, value: a.includes(':') && !a.startsWith('[') ? `[${a}]` : a })
  }
  return opts
})

const username = computed(() => auth.user?.username ?? 'USER')
const mounts = computed(() => (auth.mountNames.length ? auth.mountNames : ['<目录名>']))
const firstMount = computed(() => mounts.value[0] ?? '<目录名>')

// ---------- WebDAV ----------
const webdav = computed<ServiceStatus | null>(() => info.value?.services.webdav ?? null)
const webdavBase = computed(() => {
  const i = info.value
  if (!i) return ''
  const prefix = (webdav.value?.path || '/dav').replace(/\/+$/, '')
  if (usingCurrent.value) return `${currentOrigin}${prefix}/`
  const port = i.http_port || Number(location.port) || 80
  return `http://${host.value}${port === 80 ? '' : ':' + port}${prefix}/`
})
const davSnippets = computed(() => {
  const url = webdavBase.value
  const u = username.value
  return {
    windowsGui: `1. 打开“此电脑” → 右键“网络” → “映射网络驱动器”\n2. 文件夹填写：${url}\n3. 勾选“使用其他凭据连接”，输入用户名 ${u} 与密码（或访问令牌）`,
    windowsCmd: `net use Z: ${url} /user:${u} *`,
    windowsReg: `reg add HKLM\\SYSTEM\\CurrentControlSet\\Services\\WebClient\\Parameters /v BasicAuthLevel /t REG_DWORD /d 2 /f\nreg add HKLM\\SYSTEM\\CurrentControlSet\\Services\\WebClient\\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f\nnet stop WebClient && net start WebClient`,
    linux: `sudo apt install davfs2        # Debian/Ubuntu\nsudo mkdir -p /mnt/mlist\nsudo mount -t davfs ${url} /mnt/mlist -o uid=$(id -u),gid=$(id -g)\n# 按提示输入用户名 ${u} 与密码（或访问令牌）`,
    fstab: `${url} /mnt/mlist davfs user,noauto,uid=1000,gid=1000 0 0\n# 凭据写入 /etc/davfs2/secrets：\n${url} ${u} <密码或访问令牌>`,
    rclone: `rclone config create mlist webdav url=${url} vendor=other user=${u} pass=$(rclone obscure '<密码或访问令牌>')\nrclone ls mlist:${firstMount.value}\nrclone mount mlist: ~/mlist --vfs-cache-mode writes`,
  }
})

// ---------- SMB ----------
const smb = computed<ServiceStatus | null>(() => info.value?.services.smb ?? null)
const smbPort = computed(() => smb.value?.port || 445)
const smbDefaultPort = computed(() => smbPort.value === 445)
/** SMB 共享名：优先使用服务端返回的 shares 映射，缺省为挂载名 */
const smbShares = computed(() => mounts.value.map((n) => smb.value?.shares?.[n] || n))
const smbSnippets = computed(() => {
  const hst = selectedHostname.value
  const u = smb.value?.account || username.value
  const port = smbPort.value
  const m = smbShares.value[0] ?? firstMount.value
  return {
    windowsPaths: smbShares.value.map((n) => `\\\\${hst}\\${n}`).join('\n'),
    windowsCmd: `net use Z: \\\\${hst}\\${m} /user:${u} *`,
    macos: smbShares.value.map((n) => `smb://${u}@${hst}${smbDefaultPort.value ? '' : ':' + port}/${n}`).join('\n'),
    linux: `sudo apt install cifs-utils    # Debian/Ubuntu\nsudo mkdir -p /mnt/${m}\nsudo mount -t cifs //${hst}/${m} /mnt/${m} -o username=${u},port=${port},vers=3.0,uid=$(id -u),gid=$(id -g)`,
  }
})

// ---------- S3 ----------
// S3 shares the main HTTP port and lives under /s3, so the endpoint is just
// the address the user reached the page with plus that prefix.
const s3 = computed<ServiceStatus | null>(() => info.value?.services.s3 ?? null)
const s3Path = computed(() => (s3.value?.path || '/s3').replace(/\/+$/, ''))
const s3Endpoint = computed(() =>
  usingCurrent.value
    ? `${currentOrigin}${s3Path.value}`
    : `http://${host.value}${(info.value?.http_port || 0) === 80 ? '' : ':' + info.value?.http_port}${s3Path.value}`,
)
const s3Region = 'auto'
const s3Snippets = computed(() => {
  const ep = s3Endpoint.value
  const region = s3Region
  const m = firstMount.value
  return {
    summary: `Endpoint:   ${ep}\nRegion:     ${region}\nBuckets:    ${mounts.value.join(', ')}`,
    awsConfig: `aws configure set aws_access_key_id <ACCESS_KEY> --profile mlist\naws configure set aws_secret_access_key <SECRET_KEY> --profile mlist\naws configure set region ${region} --profile mlist\naws configure set s3.addressing_style path --profile mlist`,
    awsUse: `aws --profile mlist --endpoint-url ${ep} s3 ls\naws --profile mlist --endpoint-url ${ep} s3 ls s3://${m}/\naws --profile mlist --endpoint-url ${ep} s3 cp ./photo.jpg s3://${m}/photo.jpg`,
    rcloneConf: `[mlist-s3]\ntype = s3\nprovider = Other\naccess_key_id = <ACCESS_KEY>\nsecret_access_key = <SECRET_KEY>\nendpoint = ${ep}\nregion = ${region}\nforce_path_style = true`,
    rcloneMount: `# rclone.conf 位置：rclone config file\nrclone lsd mlist-s3:\nrclone mount mlist-s3:${m} ~/mnt/${m} --vfs-cache-mode writes`,
  }
})

</script>

<template>
  <div class="page">
    <h2 class="page-title">连接方式</h2>

    <div v-if="loading && !info">
      <n-skeleton height="90px" :sharp="false" style="margin-bottom: 16px" />
      <n-skeleton height="320px" :sharp="false" />
    </div>
    <n-empty v-else-if="failed && !info" description="无法获取系统信息">
      <template #extra><n-button size="small" @click="load">重试</n-button></template>
    </n-empty>

    <template v-else-if="info">
      <n-card size="small" class="mb" :bordered="true">
        <div class="host-row">
          <div class="host-info">
            <div class="label">示例中使用的地址</div>
            <n-select v-model:value="host" size="small" :options="hostOptions" style="width: 260px" />
          </div>
          <n-button quaternary circle :loading="loading" @click="load">
            <template #icon><n-icon :component="RefreshOutline" /></template>
          </n-button>
        </div>
      </n-card>

      <n-card size="small">
        <n-tabs type="line" animated>
          <!-- WebDAV -->
          <n-tab-pane name="webdav" tab="WebDAV">
            <n-alert v-if="!webdav?.enabled" type="warning" :bordered="false" class="mb">
              WebDAV 服务未启用，请联系管理员。
            </n-alert>
            <copy-block label="WebDAV 地址" :code="webdavBase" />
            <n-tabs type="segment" size="small" class="os-tabs">
              <n-tab-pane name="win" tab="Windows">
                <copy-block label="资源管理器" :code="davSnippets.windowsGui" />
                <copy-block label="命令行（cmd）" :code="davSnippets.windowsCmd" />
                <copy-block :code="davSnippets.windowsReg" />
              </n-tab-pane>
              <n-tab-pane name="mac" tab="macOS">
                <copy-block :code="webdavBase" />
              </n-tab-pane>
              <n-tab-pane name="linux" tab="Linux">
                <copy-block label="davfs2 挂载" :code="davSnippets.linux" />
                <copy-block label="/etc/fstab（可选）" :code="davSnippets.fstab" />
              </n-tab-pane>
              <n-tab-pane name="rclone" tab="rclone">
                <copy-block :code="davSnippets.rclone" />
              </n-tab-pane>
            </n-tabs>
          </n-tab-pane>

          <!-- SMB -->
          <n-tab-pane name="smb" tab="SMB">
            <n-alert v-if="!smb?.enabled" type="warning" :bordered="false" class="mb">
              SMB 服务未启用，请联系管理员。
            </n-alert>
            <n-alert v-if="!smbDefaultPort" type="info" :bordered="false" class="mb">
              当前 SMB 端口为 {{ smbPort }}（非 445）。Windows 资源管理器只能连接 445 端口，请使用 macOS / Linux 或修改端口。
            </n-alert>
            <n-tabs type="segment" size="small" class="os-tabs">
              <n-tab-pane name="win" tab="Windows">
                <copy-block label="在资源管理器地址栏输入" :code="smbSnippets.windowsPaths" />
                <copy-block label="映射为网络驱动器（cmd）" :code="smbSnippets.windowsCmd" />
              </n-tab-pane>
              <n-tab-pane name="mac" tab="macOS">
                <copy-block :code="smbSnippets.macos" />
              </n-tab-pane>
              <n-tab-pane name="linux" tab="Linux">
                <copy-block label="cifs 挂载" :code="smbSnippets.linux" />
              </n-tab-pane>
            </n-tabs>
          </n-tab-pane>

          <!-- S3 -->
          <n-tab-pane name="s3" tab="S3">
            <n-alert v-if="!s3?.enabled" type="warning" :bordered="false" class="mb">
              S3 服务未启用，请联系管理员。
            </n-alert>
            <copy-block label="连接参数" :code="s3Snippets.summary" />
            <n-tabs type="segment" size="small" class="os-tabs">
              <n-tab-pane name="aws" tab="AWS CLI">
                <copy-block label="配置" :code="s3Snippets.awsConfig" />
                <copy-block label="使用" :code="s3Snippets.awsUse" />
              </n-tab-pane>
              <n-tab-pane name="rclone" tab="rclone">
                <copy-block label="rclone.conf" :code="s3Snippets.rcloneConf" />
                <copy-block label="挂载为本地目录" :code="s3Snippets.rcloneMount" />
              </n-tab-pane>
            </n-tabs>
          </n-tab-pane>
        </n-tabs>
      </n-card>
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
.host-info .label {
  font-size: 12px;
  opacity: 0.6;
  margin-bottom: 4px;
}
.os-tabs {
  margin-top: 12px;
}
</style>
