import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { runInNewContext } from 'node:vm'
import ts from 'typescript'

const source = readFileSync(new URL('../src/utils/trimSdk.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 }
})

function loadSdk({ theme = 'light', configError = false, standalone = false } = {}) {
  let instance
  class TrimApp {
    constructor() {
      instance = this
      this.isWeb = true
      this.isStandaloneWeb = standalone
      this.listeners = new Map()
    }
    async ready() {}
    async getPlatformConfig() {
      if (configError) throw new Error('config unavailable')
      return { theme }
    }
    async $on(event, callback) { this.listeners.set(event, callback) }
  }

  const exports = {}
  runInNewContext(outputText, {
    require(id) {
      assert.equal(id, '@trimjs/web-app')
      return { TrimApp }
    },
    exports
  })
  return { trimSdk: exports.trimSdk, get instance() { return instance } }
}

test('初始平台主题按字符串读取', async () => {
  const sdk = loadSdk({ theme: 'dark' })
  const changes = []
  await sdk.trimSdk.initPlatformTheme((theme) => changes.push(theme))
  assert.deepEqual(changes, ['dark'])
})

test('飞牛主题事件兼容对象和嵌套 data 载荷', async () => {
  const sdk = loadSdk()
  const changes = []
  await sdk.trimSdk.initPlatformTheme((theme) => changes.push(theme))
  const listener = sdk.instance.listeners.get('os/theme')
  assert.equal(typeof listener, 'function')

  listener({ theme: 'dark' })
  listener({ data: { theme: 'light' } })
  listener({ theme: 'invalid' })
  assert.deepEqual(changes, ['light', 'dark', 'light'])
})

test('读取平台配置失败后仍订阅主题事件', async () => {
  const sdk = loadSdk({ configError: true })
  const changes = []
  await sdk.trimSdk.initPlatformTheme((theme) => changes.push(theme))
  const listener = sdk.instance.listeners.get('os/theme')
  assert.equal(typeof listener, 'function')
  listener({ theme: 'dark' })
  assert.deepEqual(changes, ['dark'])
})

test('独立浏览器不订阅飞牛主题事件', async () => {
  const sdk = loadSdk({ standalone: true })
  await sdk.trimSdk.initPlatformTheme(() => {})
  assert.equal(sdk.instance.listeners.size, 0)
})
