import { TrimApp } from '@trimjs/web-app'

let sdkInstance: TrimApp | null = null

function getSdk(): TrimApp {
  if (!sdkInstance) {
    sdkInstance = new TrimApp()
  }
  return sdkInstance
}

function normalizeTheme(value: unknown): 'dark' | 'light' | null {
  if (value === 'dark' || value === 'light') return value
  if (!value || typeof value !== 'object') return null

  const payload = value as { theme?: unknown; data?: unknown }
  if (payload.theme === 'dark' || payload.theme === 'light') return payload.theme
  if (payload.data && typeof payload.data === 'object') {
    const theme = (payload.data as { theme?: unknown }).theme
    if (theme === 'dark' || theme === 'light') return theme
  }
  return null
}

/**
 * 飞牛 SDK 统一服务封装
 */
export const trimSdk = {
  get sdk(): TrimApp {
    return getSdk()
  },

  get isStandaloneWeb(): boolean {
    return Boolean(this.sdk.isStandaloneWeb)
  },

  get isWeb(): boolean {
    return Boolean(this.sdk.isWeb)
  },

  async ready(): Promise<void> {
    try {
      await this.sdk.ready()
    } catch {
      // 独立浏览器或非微应用环境静默忽略
    }
  },

  async openFileManager(path: string): Promise<{ success: boolean; message?: string }> {
    await this.ready()
    if (this.isStandaloneWeb) {
      return { success: false, message: '请在飞牛系统桌面内使用文件管理定位' }
    }
    try {
      await this.sdk.openFileManager(path)
      return { success: true }
    } catch (e: any) {
      return { success: false, message: e?.message || String(e) }
    }
  },

  async openURL(url: string, target = '_blank'): Promise<void> {
    await this.ready()
    try {
      await this.sdk.openURL(url, target)
    } catch {
      window.open(url, target)
    }
  },

  async setTitle(title: string): Promise<void> {
    await this.ready()
    try {
      await this.sdk.setTitle(title)
    } catch {
      document.title = title
    }
  },

  async setExitPageTips(params?: { title?: string; content?: string }): Promise<void> {
    await this.ready()
    try {
      await this.sdk.setExitPageTips(params)
    } catch {
      // 宿主不支持时静默忽略
    }
  },

  async clearExitPageTips(): Promise<void> {
    await this.ready()
    try {
      await this.sdk.setExitPageTips()
    } catch {
      // 宿主不支持时静默忽略
    }
  },

  async initPlatformTheme(onThemeChange: (theme: 'dark' | 'light') => void): Promise<void> {
    await this.ready()
    try {
      const config = await this.sdk.getPlatformConfig()
      const theme = normalizeTheme(config?.theme)
      if (theme) onThemeChange(theme)
    } catch {
      // 非宿主环境忽略
    }

    if (this.isWeb && !this.isStandaloneWeb) {
      try {
        await this.sdk.$on('os/theme', (value: unknown) => {
          const theme = normalizeTheme(value)
          if (theme) onThemeChange(theme)
        })
      } catch {
        // 宿主不支持事件时忽略
      }
    }
  }
}
