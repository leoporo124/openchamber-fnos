import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { configApi } from '../api'
import type { SettingsConfig, RequestResult } from '../types/api'

const defaults = {
  server_port: 3000,
  proxy_port: 3001,
  heap_memory_limit: 0,
  network_proxy: '',
  proxy_runtime: false,
  npm_registry: 'https://registry.npmmirror.com',
  update_channel: 'latest',
  access_mode: 'fngateway',
  reverse_proxy_url: '',
  access_password: ''
} satisfies SettingsConfig
const editable = Object.keys(defaults) as (keyof typeof defaults)[]

export const useConfigStore = defineStore('config', () => {
  const config = ref<SettingsConfig>({ ...defaults })
  const savedConfig = ref<SettingsConfig | null>(null)
  const loading = ref(false)
  const saving = ref(false)
  const loadError = ref(false)
  const lastErrorMessage = ref('')
  const configLoaded = computed(() => savedConfig.value !== null)
  const remoteChanged = ref(false)

  const isChanged = computed(() => {
    const saved = savedConfig.value
    return !!saved && editable.some(key => config.value[key] !== saved[key])
  })

  // GET 与保存返回同一种配置；兼容旧版缺省字段和自定义地址。
  function accept(data: SettingsConfig) {
    savedConfig.value = {
      ...defaults, ...data,
      access_mode: data.access_mode || (data.reverse_proxy_url ? 'custom' : 'fngateway'),
      heap_memory_limit: data.heap_memory_limit ?? 0,
      npm_registry: data.npm_registry || defaults.npm_registry,
      update_channel: data.update_channel || defaults.update_channel
    }
    resetConfig()
    remoteChanged.value = false
  }

  // 放弃修改，还原为当前已保存的服务器配置
  function resetConfig() {
    if (savedConfig.value) {
      config.value = { ...savedConfig.value }
    }
  }

  // 加载服务端配置
  async function fetchConfig(discardChanges = false): Promise<void> {
    if (loading.value || saving.value) return
    const draft = JSON.stringify(config.value)
    loading.value = true
    loadError.value = false
    lastErrorMessage.value = ''
    try {
      const res = await configApi.getConfig()
      if (res.success && res.data) {
        if (JSON.stringify(config.value) !== draft || (!discardChanges && isChanged.value)) {
          remoteChanged.value = savedConfig.value?.revision !== res.data.revision
          return
        }
        accept(res.data)
      } else {
        loadError.value = true
        lastErrorMessage.value = res.message || '加载配置失败'
      }
    } catch (e: any) {
      loadError.value = true
      lastErrorMessage.value = e?.message || '加载配置失败'
    } finally {
      loading.value = false
    }
  }

  function checkRevision(revision?: string) {
    if (!configLoaded.value || !revision || revision === savedConfig.value?.revision || saving.value) return
    remoteChanged.value = true
    if (!isChanged.value) void fetchConfig()
  }

  // 手动保存配置
  async function saveConfig(): Promise<RequestResult<SettingsConfig>> {
    if (saving.value || loading.value) {
      return { success: false, message: '正在读取或保存设置，请稍候' }
    }
    if (remoteChanged.value || !savedConfig.value?.revision) {
      return { success: false, message: '请重新加载服务端设置后再保存' }
    }
    saving.value = true
    try {
      const res = await configApi.saveConfig(config.value, savedConfig.value.revision)
      if (res.success && res.data) {
        accept(res.data)
      } else if (!res.success && res.code === 412) {
        remoteChanged.value = true
      }
      return res
    } finally {
      saving.value = false
    }
  }

  return {
    config,
    savedConfig,
    loading,
    saving,
    loadError,
    lastErrorMessage,
    configLoaded,
    remoteChanged,
    isChanged,
    fetchConfig,
    checkRevision,
    saveConfig,
    resetConfig
  }
})
