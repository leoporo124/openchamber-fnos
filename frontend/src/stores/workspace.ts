import { defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import { trimSdk } from '../utils/trimSdk'
import { configApi } from '../api'
import type { WorkspaceData, WorkspaceItem } from '../types/api'

export const useWorkspaceStore = defineStore('workspace', () => {
  // WebSocket payloads replace the whole list. Session IDs need no deep proxies.
  const items = shallowRef<WorkspaceItem[]>([])
  const dataLibraryPath = ref('')

  function updateWorkspaceData(data: Partial<WorkspaceData>) {
    items.value = data.items?.filter(Boolean) ?? []
  }

  async function fetchDataLibraryPath(): Promise<void> {
    const res = await configApi.getConfig()
    if (res.success && res.data?.data_library_path) {
      dataLibraryPath.value = res.data.data_library_path
    }
  }

  async function openDataLibrary(): Promise<{ success: boolean; message?: string }> {
    if (!dataLibraryPath.value) {
      return { success: false, message: '数据目录路径未配置' }
    }
    return trimSdk.openFileManager(dataLibraryPath.value)
  }

  return {
    dataLibraryPath,
    items,
    updateWorkspaceData,
    fetchDataLibraryPath,
    openDataLibrary,
    openWorkspace: (path: string) => trimSdk.openFileManager(path)
  }
})
