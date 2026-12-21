<script lang="ts">
// 模块级计数栈：解决嵌套弹窗关闭内层时误解锁背景滚动，并让 Esc 只关最顶层弹窗。
let openCount = 0
const dialogStack: symbol[] = []

function lockScroll(): void {
  openCount += 1
  if (openCount === 1 && typeof document !== 'undefined') {
    document.body.style.overflow = 'hidden'
  }
}

function unlockScroll(): void {
  if (openCount <= 0) {
    return
  }
  openCount -= 1
  if (openCount === 0 && typeof document !== 'undefined') {
    document.body.style.overflow = ''
  }
}

function pushStack(id: symbol): void {
  if (!dialogStack.includes(id)) {
    dialogStack.push(id)
  }
}

function removeStack(id: symbol): void {
  const idx = dialogStack.indexOf(id)
  if (idx !== -1) {
    dialogStack.splice(idx, 1)
  }
}
</script>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, watch } from 'vue'
import { IconX } from '@tabler/icons-vue'
import { confirmAction } from '../../composables/useConfirm'

const props = withDefaults(
  defineProps<{
    open: boolean
    title?: string
    label?: string
    wide?: boolean
    dirty?: boolean
    closeConfirmText?: string
  }>(),
  { title: '', label: '', wide: false, dirty: false, closeConfirmText: '' },
)

const emit = defineEmits<{ (e: 'close'): void }>()

const instanceId = Symbol('sf-dialog')
let holdsLock = false
let lastFocused: HTMLElement | null = null
let confirmingClose = false

async function requestClose(): Promise<void> {
  if (!props.open || confirmingClose) {
    return
  }
  if (!props.dirty) {
    emit('close')
    return
  }
  confirmingClose = true
  try {
    const ok = await confirmAction({
      title: '放弃未保存的更改？',
      body: props.closeConfirmText !== '' ? props.closeConfirmText : '当前有未保存的更改，关闭后将丢失这些修改。',
      confirmText: '放弃更改',
      cancelText: '继续编辑',
      danger: true,
    })
    if (ok && props.open) {
      emit('close')
    }
  } finally {
    confirmingClose = false
  }
}

function onKeydown(ev: KeyboardEvent): void {
  if (ev.key === 'Escape' && props.open && dialogStack[dialogStack.length - 1] === instanceId) {
    ev.stopPropagation()
    void requestClose()
  }
}

function activate(): void {
  if (holdsLock) {
    return
  }
  holdsLock = true
  lastFocused = typeof document !== 'undefined' && document.activeElement instanceof HTMLElement ? document.activeElement : null
  pushStack(instanceId)
  lockScroll()
  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', onKeydown)
  }
}

function deactivate(restoreFocus: boolean): void {
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onKeydown)
  }
  removeStack(instanceId)
  if (holdsLock) {
    holdsLock = false
    unlockScroll()
  }
  const target = lastFocused
  lastFocused = null
  if (restoreFocus && target !== null && target.isConnected && typeof target.focus === 'function') {
    void nextTick(() => {
      if (target.isConnected) {
        target.focus()
      }
    })
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      activate()
    } else {
      deactivate(true)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  deactivate(false)
})
</script>

<template>
  <Teleport to="body">
    <Transition name="sf-fade">
      <div v-if="open" class="sf-dialog-scrim" @click="requestClose" />
    </Transition>
    <Transition name="sf-pop">
      <div
        v-if="open"
        class="sf-dialog"
        :class="{ 'sf-dialog--wide': wide }"
        role="dialog"
        aria-modal="true"
        :aria-label="title || label || '对话框'"
      >
        <div class="sf-dialog__head">
          <div style="flex: 1; min-width: 0">
            <span v-if="label" class="sf-dialog__label">{{ label }}</span>
            <div class="sf-dialog__title">{{ title }}</div>
          </div>
          <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="关闭" @click="requestClose">
            <IconX :size="16" :stroke-width="1.8" />
          </button>
        </div>
        <div class="sf-dialog__body">
          <slot />
        </div>
        <div v-if="$slots.foot" class="sf-dialog__foot">
          <slot name="foot" :request-close="requestClose" />
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
