<script setup lang="ts">
import { onBeforeUnmount, watch } from 'vue'
import { IconCircleCheck, IconAlertTriangle, IconInfoCircle, IconX } from '@tabler/icons-vue'
import { dismissNotify, notifyQueue, type NotifyItem } from '../../composables/useNotify'

interface TimerEntry {
  timer?: number
  remaining: number
  startedAt: number
  paused: boolean
}

const timers = new Map<number, TimerEntry>()
const icons = { ok: IconCircleCheck, error: IconAlertTriangle, info: IconInfoCircle } as const

function defaultDuration(item: NotifyItem): number {
  return item.kind === 'error' ? 6000 : 3400
}

function clearEntry(id: number): void {
  const entry = timers.get(id)
  if (entry?.timer !== undefined) {
    window.clearTimeout(entry.timer)
  }
  timers.delete(id)
}

function scheduleEntry(id: number, delay: number): void {
  const entry = timers.get(id)
  if (entry === undefined) {
    return
  }
  if (entry.timer !== undefined) {
    window.clearTimeout(entry.timer)
  }
  entry.remaining = Math.max(0, delay)
  entry.startedAt = Date.now()
  entry.paused = false
  entry.timer = window.setTimeout(() => {
    clearEntry(id)
    dismissNotify(id)
  }, entry.remaining)
}

function pauseToast(id: number): void {
  const entry = timers.get(id)
  if (entry === undefined || entry.paused) {
    return
  }
  if (entry.timer !== undefined) {
    window.clearTimeout(entry.timer)
    entry.timer = undefined
  }
  const elapsed = Date.now() - entry.startedAt
  entry.remaining = Math.max(200, entry.remaining - elapsed)
  entry.paused = true
}

function resumeToast(id: number): void {
  const entry = timers.get(id)
  if (entry === undefined || !entry.paused) {
    return
  }
  scheduleEntry(id, entry.remaining)
}

watch(
  () => notifyQueue.map((item) => item.id),
  (ids) => {
    const active = new Set(ids)
    for (const id of timers.keys()) {
      if (!active.has(id)) {
        clearEntry(id)
      }
    }
    for (const item of notifyQueue) {
      if (item.sticky === true || timers.has(item.id)) {
        continue
      }
      timers.set(item.id, { remaining: defaultDuration(item), startedAt: Date.now(), paused: false })
      scheduleEntry(item.id, defaultDuration(item))
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  for (const id of Array.from(timers.keys())) {
    clearEntry(id)
  }
})
</script>

<template>
  <Teleport to="body">
    <div class="sf-toast-region" aria-live="polite">
      <TransitionGroup name="sf-toast">
        <div
          v-for="item in notifyQueue"
          :key="item.id"
          class="sf-toast"
          :class="'sf-toast--' + item.kind"
          :role="item.kind === 'error' ? 'alert' : 'status'"
          aria-atomic="true"
          @mouseenter="pauseToast(item.id)"
          @mouseleave="resumeToast(item.id)"
        >
          <component
            :is="icons[item.kind]"
            :size="17"
            :stroke-width="1.8"
            class="sf-toast__icon"
            :style="{ color: item.kind === 'error' ? 'var(--sf-danger)' : item.kind === 'info' ? 'var(--sf-info)' : 'var(--sf-ok)' }"
          />
          <div class="sf-toast__content">
            <span class="sf-toast__text">{{ item.text }}</span>
            <span v-if="item.detail" class="sf-toast__detail">{{ item.detail }}</span>
          </div>
          <button
            class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm sf-toast__close"
            type="button"
            aria-label="关闭通知"
            @click="dismissNotify(item.id)"
          >
            <IconX :size="14" :stroke-width="1.8" />
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>
