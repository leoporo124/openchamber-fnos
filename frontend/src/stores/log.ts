import { defineStore } from 'pinia'
import { ref, computed, shallowRef } from 'vue'
import { logApi } from '../api'

export const useLogStore = defineStore('log', () => {
  const logLines = shallowRef<string[]>([])
  const logAutoScroll = ref(true)
  const fetching = ref(true)

  const MAX_LOG_LINES = 300
  const FLUSH_INTERVAL = 80

  let pendingBuffer = ''
  let flushTimer: ReturnType<typeof setTimeout> | null = null

  function splitLines(text: string): string[] {
    return text.match(/[^\n]*\n|[^\n]+$/g) ?? []
  }

  function flushPending() {
    flushTimer = null
    if (!pendingBuffer) return
    logLines.value = logLines.value.concat(splitLines(pendingBuffer)).slice(-MAX_LOG_LINES)
    pendingBuffer = ''
  }

  function appendChunk(chunk: string) {
    pendingBuffer += chunk
    if (flushTimer === null) {
      flushTimer = setTimeout(flushPending, FLUSH_INTERVAL)
    }
  }

  function setLogs(lines: string[]) {
    pendingBuffer = ''
    if (flushTimer !== null) clearTimeout(flushTimer)
    flushTimer = null
    fetching.value = false
    logLines.value = lines.flatMap(splitLines).slice(-MAX_LOG_LINES)
  }

  const displayedText = computed(() => logLines.value.join(''))

  function downloadLogs(): void {
    window.open(logApi.getDownloadUrl(), '_blank')
  }

  return {
    logLines,
    logAutoScroll,
    fetching,
    displayedText,
    appendChunk,
    setLogs,
    clearLogs: logApi.clearLogs,
    downloadLogs
  }
})
