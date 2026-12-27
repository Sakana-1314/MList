import { defineStore } from 'pinia'
import { ref } from 'vue'
import { normalizePath } from '@/utils/path'

/**
 * 最近浏览的目录。
 *
 * 导航条右上角的搜索入口要以「当前目录」为默认范围，但当前页面不一定是文件页
 * （播放页、分享页、管理页都可能没有「当前目录」参数），所以由文件页 / 播放页
 * 在加载成功后写入这里，供布局层读取。
 */
export const useNavigationStore = defineStore('navigation', () => {
  const currentDir = ref('/')

  function setCurrentDir(path: string): void {
    currentDir.value = normalizePath(path)
  }

  function reset(): void {
    currentDir.value = '/'
  }

  return { currentDir, setCurrentDir, reset }
})
