import type {
  ApiResponse,
  RequestResult,
  StatusData,
  CheckUpdateResult,
  RuntimeVersionsResult,
  SettingsConfig,
  CreateSnapshotParams
} from '../types/api'

async function request<T>(path: string, options: RequestInit = {}, timeout = 30000): Promise<RequestResult<T>> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeout)
  try {
    const response = await fetch(`api/${path}`, { ...options, signal: controller.signal })
    const code = response.ok ? 502 : response.status
    if (!response.headers.get('content-type')?.includes('application/json')) {
      return { success: false, code, message: '管理接口未返回 JSON，请检查飞牛登录状态或网关连接' }
    }
    let body: ApiResponse<T>
    try {
      body = await response.json()
    } catch (error) {
      if (controller.signal.aborted) throw error
      return { success: false, code: 502, message: '管理接口返回的 JSON 无效，请重新连接后重试' }
    }
    if (typeof body?.message !== 'string' || !Number.isInteger(body.code)) {
      return { success: false, code, message: typeof body?.message === 'string' ? body.message : '管理接口响应格式无效' }
    }
    if (!response.ok || body.code !== 0) {
      return { success: false, code: response.ok ? body.code : response.status, message: body.message || `请求失败 (HTTP ${response.status})` }
    }
    return { success: true, data: body.data, message: body.message, timestamp: body.timestamp }
  } catch (error) {
    if (controller.signal.aborted) return { success: false, code: 408, message: '网络请求超时，请检查服务状态' }
    return { success: false, code: -1, message: error instanceof Error ? error.message : '网络连接异常，请重试' }
  } finally {
    clearTimeout(timer)
  }
}

function post<T>(path: string, data?: unknown, headers?: Record<string, string>) {
  return request<T>(path, { method: 'POST', headers: { 'Content-Type': 'application/json', ...headers }, body: JSON.stringify(data) })
}

export const systemApi = {
  getStatus: () => request<StatusData>('status'),
  checkUpdate: () => request<CheckUpdateResult>('check-update', {}, 45000),
  getRuntimeVersions: () => request<RuntimeVersionsResult>('deploy/versions'),
  sendAction: (action: string, payload?: Record<string, unknown>) => post<StatusData>('action', { action, ...payload })
}

export const logApi = {
  clearLogs: () => request<boolean>('logs', { method: 'DELETE' }),
  getDownloadUrl: () => 'api/logs/download'
}

export const configApi = {
  getConfig: () => request<SettingsConfig>('config'),
  saveConfig: (config: SettingsConfig, revision: string) =>
    post<SettingsConfig>('config', config, { 'If-Match': JSON.stringify(revision) })
}

export const snapshotApi = {
  create: (params: CreateSnapshotParams) => post<{ name: string }>('snapshots', params),
  cancel: () => post('snapshots/cancel'),
  restore: (id: string) => post<{ id: string; name: string }>(`snapshots/${encodeURIComponent(id)}/restore`),
  delete: (id: string) => request(`snapshots/${encodeURIComponent(id)}`, { method: 'DELETE' })
}
