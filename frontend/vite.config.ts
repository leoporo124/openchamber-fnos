import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath } from 'node:url'

// Let Vite keep components used only by lazy views out of the first page.
export default defineConfig({
  plugins: [vue()],
  base: './',
  build: {
    rolldownOptions: {
      input: {
        main: fileURLToPath(new URL('./index.html', import.meta.url)),
        'fnos-bridge': fileURLToPath(new URL('./src/fnosBridge.ts', import.meta.url))
      },
      output: {
        entryFileNames: chunk => chunk.name === 'fnos-bridge' ? 'assets/fnos-bridge.js' : 'assets/[name]-[hash].js'
      }
    }
  }
})
