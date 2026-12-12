import { defineStore } from 'pinia'
import { ref, onScopeDispose } from 'vue'
import { connectAdmin } from '../utils/websocket'
import { useSystemStore } from './system'
import { useWorkspaceStore } from './workspace'
import { useLogStore } from './log'
import { useSnapshotStore } from './snapshot'
import { useConfigStore } from './config'

export const useAppStore = defineStore('app', () => {
  const currentTab = ref('overview')
  let disconnect: (() => void) | undefined
  onScopeDispose(() => disconnect?.())

  function setTab(tab: string) {
    currentTab.value = tab
  }

  function init() {
    if (disconnect) return

    const systemStore = useSystemStore()
    const workspaceStore = useWorkspaceStore()
    const logStore = useLogStore()
    const snapshotStore = useSnapshotStore()
    const configStore = useConfigStore()

    systemStore.setWsConnected(false)
    disconnect = connectAdmin({
      connectionChange: systemStore.setWsConnected,
      status(data) {
        systemStore.updateStatus(data)
        configStore.checkRevision(data.config_revision)
      },
      workspace: workspaceStore.updateWorkspaceData,
      snapshot: snapshotStore.updateSummary,
      snapshot_error: snapshotStore.setListError,
      snapshot_progress: snapshotStore.updateProgress,
      usage: ({ cpu, memory }) => systemStore.updateUsage(cpu, memory),
      log: logStore.appendChunk,
      log_snapshot: data => logStore.setLogs(data.lines || []),
      reconnected() { if (configStore.configLoaded) void configStore.fetchConfig() }
    })
  }

  return {
    currentTab,
    setTab,
    init
  }
})
