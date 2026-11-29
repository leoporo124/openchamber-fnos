import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { runInNewContext } from 'node:vm'

const source = readFileSync(new URL('../../cmd/openchamber/templates/gateway_base.js', import.meta.url), 'utf8')

class TestMediaQueryListEvent {
  constructor(type, init = {}) {
    this.type = type
    this.matches = Boolean(init.matches)
    this.media = init.media || ''
  }
}

function createMediaQuery(media, matches) {
  const listeners = new Set()
  return {
    media,
    matches,
    addEventListener(type, listener) { if (type === 'change') listeners.add(listener) },
    removeEventListener(type, listener) { if (type === 'change') listeners.delete(listener) },
    dispatchEvent(event) { listeners.forEach((listener) => listener(event)); return true }
  }
}

function runGateway({ parentTheme = 'light', stored = null, nativeDark = false, standalone = false } = {}) {
  const darkQuery = createMediaQuery('(prefers-color-scheme: dark)', nativeDark)
  const otherQuery = createMediaQuery('(hover: none)', false)
  const windowListeners = new Map()
  const values = new Map(stored ? [['os-theme-mode', stored]] : [])
  const window = {
    matchMedia(query) { return query === '(prefers-color-scheme: dark)' ? darkQuery : otherQuery },
    addEventListener(type, listener) {
      if (!windowListeners.has(type)) windowListeners.set(type, new Set())
      windowListeners.get(type).add(listener)
    },
    fetch() {},
    setTimeout() {},
    clearTimeout() {}
  }
  window.parent = standalone ? window : {
    document: { body: { getAttribute: () => parentTheme === 'dark' ? 'dark' : null } }
  }

  const prototype = (field) => {
    const Constructor = function () {}
    Object.defineProperty(Constructor.prototype, field, {
      configurable: true,
      get() { return this.value || '' },
      set(value) { this.value = value }
    })
    return Constructor
  }
  const XMLHttpRequest = function () {}
  XMLHttpRequest.prototype.open = function () {}
  const Element = function () {}
  Element.prototype.setAttribute = function () {}

  runInNewContext(source, {
    window,
    location: { origin: 'https://nas.example.test' },
    document: { baseURI: 'https://nas.example.test/app/openchamber/fngateway/' },
    history: { pushState() {}, replaceState() {} },
    navigator: {},
    localStorage: {
      getItem(key) { return values.get(key) ?? null },
      setItem(key, value) { values.set(key, value) }
    },
    URL,
    Request: function () {},
    XMLHttpRequest,
    HTMLLinkElement: prototype('href'),
    HTMLScriptElement: prototype('src'),
    HTMLImageElement: prototype('src'),
    HTMLSourceElement: prototype('src'),
    Element,
    MediaQueryListEvent: TestMediaQueryListEvent
  })

  return {
    window,
    darkQuery,
    otherQuery,
    emitTheme(theme) {
      windowListeners.get('openchamber:fnos-theme')?.forEach((listener) => listener({ detail: theme }))
    }
  }
}

test('启动屏在官方脚本前读取飞牛宿主主题', () => {
  assert.equal(runGateway({ parentTheme: 'dark' }).window.matchMedia('(prefers-color-scheme: dark)').matches, true)
  assert.equal(runGateway({ parentTheme: 'light' }).window.matchMedia('(prefers-color-scheme: dark)').matches, false)
})

test('无法读取宿主时回退到飞牛本地主题设置', () => {
  assert.equal(runGateway({ standalone: true, stored: '20' }).window.matchMedia('(prefers-color-scheme: dark)').matches, true)
  assert.equal(runGateway({ standalone: true, stored: '10' }).window.matchMedia('(prefers-color-scheme: dark)').matches, false)
  assert.equal(runGateway({ standalone: true, stored: '30', nativeDark: true }).window.matchMedia('(prefers-color-scheme: dark)').matches, true)
})

test('宿主主题事件更新已存在的媒体查询监听', () => {
  const gateway = runGateway({ parentTheme: 'light' })
  const query = gateway.window.matchMedia('(prefers-color-scheme: dark)')
  const changes = []
  query.addEventListener('change', (event) => changes.push(event.matches))
  gateway.emitTheme('dark')
  gateway.emitTheme('light')
  assert.equal(query.matches, false)
  assert.deepEqual(changes, [true, false])
  assert.equal(gateway.window.matchMedia('(hover: none)'), gateway.otherQuery)
})
