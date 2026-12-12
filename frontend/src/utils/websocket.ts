import type { StatusData, WorkspaceData, SnapshotSummary, SnapshotProgressTask, LogData } from '../types/api'

type Payloads = {
  status: StatusData
  workspace: WorkspaceData
  snapshot: SnapshotSummary
  snapshot_error: string
  usage: { cpu: string; memory: string }
  log: string
  log_snapshot: LogData
  snapshot_progress: SnapshotProgressTask
}

type Handlers = { [K in keyof Payloads]: (data: Payloads[K]) => void } & {
  connectionChange(connected: boolean): void
  reconnected(): void
}

let socket: WebSocket | undefined
let workspaceVisible = false

function send(type: string) {
  if (socket?.readyState !== WebSocket.OPEN) return
  try {
    socket.send(JSON.stringify({ type }))
  } catch {
    socket.close()
  }
}

export function setWorkspaceVisible(visible: boolean) {
  if (visible === workspaceVisible) return
  workspaceVisible = visible
  send(visible ? 'workspace_subscribe' : 'workspace_unsubscribe')
}

// Admin 只有一个连接，每类消息由一个 store 接收。心跳也计入活动时间。
export function connectAdmin({ connectionChange, reconnected, ...handlers }: Handlers) {
  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const url = `${protocol}//${location.host}/app/openchamber/api/ws?workspace=on-demand`
  let retry: number | undefined
  let heartbeat: number | undefined
  let delay = 1000
  let openedOnce = false
  let lastActivity = 0

  function stopHeartbeat() {
    if (heartbeat !== undefined) {
      window.clearInterval(heartbeat)
      heartbeat = undefined
      connectionChange(false)
    }
  }

  function disconnected() {
    socket = undefined
    stopHeartbeat()
    retry = window.setTimeout(connect, delay)
    delay = Math.min(delay * 1.5, 10000)
  }

  function connect() {
    if (socket && socket.readyState <= WebSocket.OPEN) return
    window.clearTimeout(retry)
    stopHeartbeat()
    try {
      socket = new WebSocket(url)
    } catch {
      disconnected()
      return
    }
    const current = socket
    current.onopen = () => {
      if (socket !== current) return
      delay = 1000
      lastActivity = Date.now()
      if (workspaceVisible) send('workspace_subscribe')
      connectionChange(true)
      if (openedOnce) reconnected()
      openedOnce = true
      heartbeat = window.setInterval(() => {
        if (Date.now() - lastActivity > 25000) current.close()
        else send('ping')
      }, 10000)
    }
    current.onmessage = event => {
      if (socket !== current) return
      lastActivity = Date.now()
      if (typeof event.data !== 'string') return
      try {
        const { type, data } = JSON.parse(event.data)
        if (Object.hasOwn(handlers, type)) handlers[type as keyof Payloads](data)
      } catch {
        // 无效消息不应影响后续推送。
      }
    }
    current.onerror = () => current.close()
    current.onclose = () => { if (current === socket) disconnected() }
  }

  function resume() { if (!document.hidden) connect() }
  document.addEventListener('visibilitychange', resume)
  connect()
  return () => {
    document.removeEventListener('visibilitychange', resume)
    window.clearTimeout(retry)
    window.clearInterval(heartbeat)
    socket?.close()
    socket = undefined
  }
}
