<template>
  <n-config-provider :theme="currentTheme" :theme-overrides="currentThemeOverrides">
    <n-global-style />
      <n-dialog-provider>
          <n-message-provider>
            <!-- 整体视口容器：Naive UI 原生 Layout -->
            <n-layout has-sider position="absolute" class="h-full w-full bg-fnos-bg" content-style="overflow: hidden;">
              <!-- 桌面端侧边栏 Sider：Naive UI 原生 NLayoutSider -->
              <n-layout-sider bordered :width="240" :native-scrollbar="false" class="hidden sm:block select-none z-10"
                content-style="display: flex; flex-direction: column; justify-content: space-between; height: 100%;">
                <!-- 顶部品牌与主导航菜单 -->
                <div class="flex flex-col gap-3 p-3">
                  <!-- 应用品牌标题卡片：点击打开 GitHub 仓库 / Releases -->
                  <n-tooltip trigger="hover" placement="right">
                    <template #trigger>
                      <div @click="openRepo"
                        class="flex items-center gap-3 px-3 py-3 rounded-2xl bg-slate-50 dark:bg-white/[0.04] border border-slate-100/80 dark:border-white/[0.06] transition-colors duration-200 hover:border-slate-200 dark:hover:border-white/[0.12] hover:bg-slate-100/50 dark:hover:bg-white/[0.07] cursor-pointer group select-none">
                        <svg viewBox="-50 -50 100 100" fill="none" aria-hidden="true"
                          class="w-8 h-8 shrink-0 text-slate-700 dark:text-slate-200">
                          <defs>
                            <linearGradient id="oc-admin-logo-left" gradientUnits="userSpaceOnUse" x1="-42" y1="-20" x2="-2" y2="12">
                              <stop offset="0" stop-color="currentColor" stop-opacity=".025" />
                              <stop offset=".72" stop-color="currentColor" stop-opacity=".143" />
                              <stop offset="1" stop-color="currentColor" stop-opacity=".198" />
                            </linearGradient>
                            <linearGradient id="oc-admin-logo-right" gradientUnits="userSpaceOnUse" x1="40" y1="3" x2="3" y2="-16">
                              <stop offset="0" stop-color="currentColor" stop-opacity=".071" />
                              <stop offset=".68" stop-color="currentColor" stop-opacity=".174" />
                              <stop offset="1" stop-color="currentColor" stop-opacity=".223" />
                            </linearGradient>
                          </defs>
                          <path d="M-41.568 -24 L-41.568 24 L0 0 Z" fill="url(#oc-admin-logo-left)" />
                          <path d="M41.568 -24 L0 0 L41.568 24 Z" fill="url(#oc-admin-logo-right)" />
                          <path d="M0 -48 L41.568 -24 L0 0 L-41.568 -24 Z" fill="currentColor" fill-opacity=".08" />
                          <path d="M0 -43.2 L33.254 -24 L0 -4.8 L-33.254 -24 Z" fill="currentColor" fill-opacity=".22" />
                          <path d="M0 -37.92 L24.109 -24 L0 -10.08 L-24.109 -24 Z" fill="currentColor" fill-opacity=".27" />
                          <path d="M0 -32.64 L14.964 -24 L0 -15.36 L-14.964 -24 Z" fill="currentColor" fill-opacity=".85" />
                          <g stroke="currentColor" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round">
                            <path d="M0 -48 L-41.568 -24 L0 0 L41.568 -24 Z" />
                            <path d="M-41.568 -24 L-41.568 24 L0 48 L41.568 24 L41.568 -24" />
                            <path d="M0 0 L0 48" />
                          </g>
                        </svg>
                        <div class="min-w-0 flex-1">
                          <div class="flex items-center justify-between gap-1.5">
                            <div
                              class="text-sm font-bold text-slate-800 dark:text-slate-100 leading-tight truncate group-hover:text-fnos-blue dark:group-hover:text-blue-400 transition-colors">
                             OpenChamber
                             </div>
                            <span v-if="appHasUpdate"
                              class="text-[10px] font-mono px-1.5 py-0.5 rounded-full bg-blue-50 dark:bg-blue-950/60 border border-blue-200/80 dark:border-blue-800/60 text-fnos-blue dark:text-blue-400 font-semibold leading-none shrink-0 shadow-xs">
                              Update
                            </span>
                          </div>
                          <div class="text-[11px] text-slate-400 dark:text-slate-500 font-medium truncate mt-0.5">
                              Admin
                          </div>
                        </div>
                      </div>
                    </template>
                    <span>{{ appHasUpdate ? `发现 Admin 新版本 v${appRemoteVersion}，前往 GitHub Releases 下载` : '访问 OpenChamber fnOS 项目仓库' }}</span>
                  </n-tooltip>

                  <!-- 主导航菜单 -->
                  <n-menu :value="tab" :options="menuOptions" @update:value="handleMenuSelect" />
                </div>

                <!-- 底部设置项：统一采用 NMenu 驱动交互与主题高亮 -->
                <div class="p-3">
                  <n-divider class="!my-2" />
                  <n-menu :value="tab" :options="settingsMenuOptions" @update:value="handleMenuSelect" />
                </div>
              </n-layout-sider>

              <!-- 右侧主界面（滚动 Content + 移动端 Footer） -->
              <n-layout class="h-full min-h-0 min-w-0 flex-1 flex flex-col overflow-hidden bg-fnos-bg"
                content-style="display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: hidden;">
                <!-- 主内容滚动区域：Naive UI 原生 NLayoutContent -->
                <n-layout-content :native-scrollbar="false" content-class="app-content-scroll"
                  content-style="min-height: 100%; display: flex; flex-direction: column; align-items: center;"
                  class="flex-1 min-h-0 min-w-0">
                  <!-- 全局统一宽度约束容器 -->
                  <div class="w-full max-w-6xl flex-1 flex flex-col min-h-0">
                    <KeepAlive>
                      <Suspense>
                        <component :is="currentView" :key="tab" />
                      </Suspense>
                    </KeepAlive>
                  </div>
                  <n-back-top :bottom="70" :right="20" class="sm:!bottom-8 sm:!right-8" />
                </n-layout-content>

                <!-- 移动端底部导航 Tabbar：全套纯正 Naive UI 组件 -->
                <n-layout-footer bordered position="absolute"
                  class="sm:hidden z-50 !bg-fnos-card/95 !backdrop-blur-md px-1 pt-1 shadow-lg mobile-tabbar-footer">
                  <n-flex justify="space-around" align="center" :wrap="false" class="w-full">
                    <n-button v-for="t in mobileTabs" :key="t.key" text :type="tab === t.key ? 'primary' : 'default'"
                      @click="tab = t.key" class="flex-1 !py-1 !px-0">
                      <div class="flex flex-col items-center gap-0.5 select-none">
                        <n-icon :size="20">
                          <component :is="t.icon" />
                        </n-icon>
                        <span class="text-[10.5px] leading-tight transition-colors duration-150 whitespace-nowrap"
                          :class="tab === t.key ? 'font-bold text-fnos-blue dark:text-blue-400' : 'font-normal text-slate-500 dark:text-slate-400'">
                          {{ t.label }}
                        </span>
                      </div>
                    </n-button>
                  </n-flex>
                </n-layout-footer>
              </n-layout>
            </n-layout>
          </n-message-provider>
      </n-dialog-provider>
  </n-config-provider>
</template>

<script setup lang="ts">
import { h, ref, computed, watch, onMounted, defineAsyncComponent, type Component } from 'vue'
import {
  NConfigProvider,
  NGlobalStyle,
  NMessageProvider,
  NDialogProvider,
  NLayout,
  NLayoutSider,
  NLayoutContent,
  NLayoutFooter,
  NMenu,
  NDivider,
  NFlex,
  NButton,
  NBackTop,
  NIcon,
  NTooltip,
  darkTheme,
  useOsTheme,
  type MenuOption
} from 'naive-ui'
import {
  Dashboard,
  Folder,
  FileText,
  Settings,
   History
} from '@vicons/tabler'
import { getThemeOverrides } from './theme'
import Overview from './views/Overview.vue'
import { useAppStore } from './stores/app'
import { useSystemStore } from './stores/system'
import { trimSdk } from './utils/trimSdk'

// 首屏只加载概览，其余标签页按需加载，避免一次性打进入口包。
const Logs = defineAsyncComponent(() => import('./views/Logs.vue'))
const SettingsView = defineAsyncComponent(() => import('./views/Settings.vue'))
const Workspace = defineAsyncComponent(() => import('./views/Workspace.vue'))
const Snapshots = defineAsyncComponent(() => import('./views/Snapshots.vue'))

const appStore = useAppStore()
const systemStore = useSystemStore()
const appHasUpdate = computed(() => systemStore.statusData.app_has_update)
const appRemoteVersion = computed(() => systemStore.statusData.app_remote_version)
const repositoryUrl = 'https://github.com/leoporo124/openchamber-fnos'
const osTheme = useOsTheme()

function getInitialTheme(): 'light' | 'dark' {
  const seededTheme = document.documentElement.dataset.theme
  if (seededTheme === 'dark' || seededTheme === 'light') return seededTheme
  return osTheme.value === 'dark' ? 'dark' : 'light'
}

const themeMode = ref<'light' | 'dark'>(getInitialTheme())

// 监听系统偏好自动切换（当非宿主覆盖时）
watch(osTheme, (newOsTheme) => {
  if (trimSdk.isStandaloneWeb || !trimSdk.isWeb) {
    themeMode.value = newOsTheme === 'dark' ? 'dark' : 'light'
  }
})

// 同步 HTML 根节点 class 与 dataset
watch(themeMode, (mode) => {
  document.documentElement.dataset.theme = mode
  if (mode === 'dark') {
    document.documentElement.classList.add('dark')
  } else {
    document.documentElement.classList.remove('dark')
  }
}, { immediate: true })

const currentTheme = computed(() => (themeMode.value === 'dark' ? darkTheme : null))
const currentThemeOverrides = computed(() => getThemeOverrides(themeMode.value))

type TabKey = 'overview' | 'workspace' | 'snapshots' | 'logs' | 'settings'

const tabLabels: Record<TabKey, string> = {
  overview: '概览 · OpenChamber Admin',
  workspace: '工作区 · OpenChamber Admin',
  snapshots: '快照管理 · OpenChamber Admin',
  logs: '运行日志 · OpenChamber Admin',
  settings: '应用设置 · OpenChamber Admin'
}

const views: Record<TabKey, Component> = {
  overview: Overview,
  workspace: Workspace,
  logs: Logs,
  snapshots: Snapshots,
  settings: SettingsView
}

function renderIcon(icon: Component) {
  return () => h(NIcon, null, { default: () => h(icon) })
}

const menuOptions: MenuOption[] = [
  { key: 'overview', label: '概览', icon: renderIcon(Dashboard) },
  { key: 'workspace', label: '工作区', icon: renderIcon(Folder) },
  { key: 'snapshots', label: '快照管理', icon: renderIcon(History) },
  { key: 'logs', label: '运行日志', icon: renderIcon(FileText) }
]

const settingsMenuOptions: MenuOption[] = [
  { key: 'settings', label: '应用设置', icon: renderIcon(Settings) }
]

const mobileTabs = [
  { key: 'overview' as TabKey, label: '概览', icon: Dashboard },
  { key: 'workspace' as TabKey, label: '工作区', icon: Folder },
  { key: 'snapshots' as TabKey, label: '快照', icon: History },
  { key: 'logs' as TabKey, label: '日志', icon: FileText },
  { key: 'settings' as TabKey, label: '设置', icon: Settings }
]

const tab = computed<TabKey>({
  get: () => Object.prototype.hasOwnProperty.call(views, appStore.currentTab) ? appStore.currentTab as TabKey : 'overview',
  set: (v) => appStore.setTab(v)
})

watch(tab, (newTab) => {
  trimSdk.setTitle(tabLabels[newTab] || 'OpenChamber Admin')
}, { immediate: true })

const handleMenuSelect = (key: string) => {
  tab.value = key as TabKey
}

const currentView = computed(() => views[tab.value])

function openRepo() {
  const url = appHasUpdate.value
    ? `${repositoryUrl}/releases/latest`
    : repositoryUrl
  trimSdk.openURL(url, '_blank')
}

onMounted(() => {
  appStore.init()
  trimSdk.initPlatformTheme((theme) => {
    themeMode.value = theme
  })
})
</script>

<style scoped>
:deep(.app-content-scroll) {
  padding: 14px 14px calc(68px + env(safe-area-inset-bottom, 0px)) 14px;
}

.mobile-tabbar-footer {
  padding-bottom: calc(8px + env(safe-area-inset-bottom, 0px));
}

@media (min-width: 640px) {
  :deep(.app-content-scroll) {
    padding: 24px;
  }
}
</style>
