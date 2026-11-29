import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { runInNewContext } from 'node:vm'
import ts from 'typescript'

const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8')
const appSource = readFileSync(new URL('../src/App.vue', import.meta.url), 'utf8')
const bootstrap = html.match(/<script>([\s\S]*?)<\/script>/)?.[1]
assert.ok(bootstrap, 'Admin 必须包含最早执行的主题初始化脚本')

function runBootstrap({ parentTheme = null, stored = null, nativeDark = false, standalone = false, parentBlocked = false } = {}) {
  const classes = new Set()
  const values = new Map(stored ? [['os-theme-mode', stored]] : [])
  const document = {
    documentElement: {
      dataset: {},
      classList: {
        toggle(name, force) {
          if (force) classes.add(name)
          else classes.delete(name)
        }
      }
    }
  }
  const window = {
    matchMedia(query) {
      assert.equal(query, '(prefers-color-scheme: dark)')
      return { matches: nativeDark }
    }
  }
  window.parent = standalone ? window : {
    document: {
      body: {
        getAttribute(name) {
          assert.equal(name, 'theme-mode')
          if (parentBlocked) throw new Error('cross-origin')
          return parentTheme
        }
      }
    }
  }

  runInNewContext(bootstrap, {
    window,
    document,
    localStorage: {
      getItem(key) { return values.get(key) ?? null }
    }
  })
  return { theme: document.documentElement.dataset.theme, dark: classes.has('dark') }
}

function resolveAppTheme(seededTheme, browserTheme) {
  const source = appSource.match(/function getInitialTheme\(\): 'light' \| 'dark' \{[\s\S]*?\n\}/)?.[0]
  assert.ok(source, 'App 必须提供首屏主题读取函数')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 }
  })
  const context = {
    document: { documentElement: { dataset: seededTheme ? { theme: seededTheme } : {} } },
    osTheme: { value: browserTheme }
  }
  runInNewContext(`${outputText}\nresult = getInitialTheme()`, context)
  return context.result
}

test('Admin 首屏脚本先于入口脚本读取飞牛亮色主题', () => {
  assert.ok(html.indexOf(bootstrap) < html.indexOf('<script type="module"'))
  assert.match(html, /html\.dark\s*\{[^}]*background:\s*#120f0e/)
  assert.deepEqual(runBootstrap({ parentTheme: 'light', nativeDark: true }), { theme: 'light', dark: false })
})

test('飞牛深色主题优先于浏览器亮色偏好', () => {
  assert.deepEqual(runBootstrap({ parentTheme: 'dark', nativeDark: false }), { theme: 'dark', dark: true })
})

test('无法读取宿主时回退到飞牛本地主题设置', () => {
  assert.deepEqual(runBootstrap({ standalone: true, stored: '20', nativeDark: false }), { theme: 'dark', dark: true })
  assert.deepEqual(runBootstrap({ standalone: true, stored: '10', nativeDark: true }), { theme: 'light', dark: false })
  assert.deepEqual(runBootstrap({ parentBlocked: true, stored: '30', nativeDark: true }), { theme: 'dark', dark: true })
})

test('独立浏览器没有飞牛设置时按浏览器偏好启动', () => {
  assert.deepEqual(runBootstrap({ standalone: true, nativeDark: true }), { theme: 'dark', dark: true })
  assert.deepEqual(runBootstrap({ standalone: true, nativeDark: false }), { theme: 'light', dark: false })
})

test('Admin 首次渲染沿用提前主题，不再先按浏览器偏好猜测', () => {
  assert.match(appSource, /const themeMode = ref<'light' \| 'dark'>\(getInitialTheme\(\)\)/)
  assert.equal(resolveAppTheme('light', 'dark'), 'light')
  assert.equal(resolveAppTheme('dark', 'light'), 'dark')
  assert.equal(resolveAppTheme(null, 'dark'), 'dark')
  assert.equal(resolveAppTheme(null, 'light'), 'light')
})
