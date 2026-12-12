/**
 * 异步防并发锁定包装器：在 Promise 未完成前自动忽略后续重复点击
 */
export function withAsyncLock<Args extends unknown[]>(fn: (...args: Args) => Promise<void>) {
  let isRunning = false
  return async (...args: Args) => {
    if (isRunning) return
    isRunning = true
    try {
      await fn(...args)
    } finally {
      isRunning = false
    }
  }
}
