import { onActivated, onDeactivated, ref } from 'vue'

// KeepAlive 切页和浏览器切到后台都不会卸载视图。
export function useViewVisibility() {
  const visible = ref(false)
  const sync = () => { visible.value = !document.hidden }

  onActivated(() => {
    document.addEventListener('visibilitychange', sync)
    sync()
  })
  onDeactivated(() => {
    document.removeEventListener('visibilitychange', sync)
    visible.value = false
  })
  return visible
}
