<template>
  <div class="flex items-center gap-1.5">
    <span :class="textClass">{{ label }}</span>
    <n-tooltip :trigger="touch ? 'click' : 'hover'">
      <template #trigger>
        <n-icon size="14" class="text-slate-400 dark:text-slate-500 cursor-help transition-colors active:text-fnos-blue dark:active:text-blue-400">
          <Help />
        </n-icon>
      </template>
      <slot />
    </n-tooltip>
  </div>
</template>

<script setup lang="ts">
import { NIcon, NTooltip } from 'naive-ui'
import { Help } from '@vicons/tabler'

defineProps<{ label: string; touch: boolean; textClass?: string }>()
</script>
