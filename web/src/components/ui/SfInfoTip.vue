<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch, type CSSProperties } from 'vue'
import { IconInfoCircle } from '@tabler/icons-vue'

const props = defineProps<{ text: string }>()

const triggerEl = ref<HTMLButtonElement | null>(null)
const popoverEl = ref<HTMLDivElement | null>(null)
const open = ref(false)
const pinned = ref(false)
const popStyle = ref<CSSProperties>({})

function positionPopover(): void {
  const trigger = triggerEl.value
  if (trigger === null || typeof window === 'undefined') {
    return
  }
  const rect = trigger.getBoundingClientRect()
  const maxWidth = Math.min(280, Math.max(160, window.innerWidth - 16))
  const popRect = popoverEl.value?.getBoundingClientRect()
  const popWidth = popRect?.width && popRect.width > 0 ? popRect.width : maxWidth
  const popHeight = popRect?.height && popRect.height > 0 ? popRect.height : 48

  let left = rect.left + rect.width / 2 - popWidth / 2
  left = Math.min(Math.max(8, left), Math.max(8, window.innerWidth - popWidth - 8))

  const spaceAbove = rect.top - 8
  const top = spaceAbove >= popHeight + 8 ? rect.top - popHeight - 8 : Math.min(rect.bottom + 8, Math.max(8, window.innerHeight - popHeight - 8))

  popStyle.value = {
    top: Math.round(top) + 'px',
    left: Math.round(left) + 'px',
    maxWidth: maxWidth + 'px',
  }
}

function close(): void {
  open.value = false
  pinned.value = false
}

function toggle(): void {
  if (pinned.value) {
    close()
    return
  }
  pinned.value = true
  open.value = true
}

function onPointerEnter(ev: PointerEvent): void {
  if (ev.pointerType === 'touch') {
    return
  }
  open.value = true
}

function onPointerLeave(ev: PointerEvent): void {
  if (ev.pointerType === 'touch' || pinned.value) {
    return
  }
  open.value = false
}

function onFocus(): void {
  open.value = true
}

function onBlur(): void {
  if (!pinned.value) {
    open.value = false
  }
}

function onKeydown(ev: KeyboardEvent): void {
  if (ev.key === 'Escape' && open.value) {
    ev.stopPropagation()
    close()
  }
}

function onOutsidePointerDown(ev: Event): void {
  const target = ev.target as Node | null
  if (target === null) {
    return
  }
  if (triggerEl.value?.contains(target) || popoverEl.value?.contains(target)) {
    return
  }
  close()
}

function onScroll(): void {
  if (open.value) {
    close()
  }
}

function attachListeners(): void {
  if (typeof window === 'undefined') {
    return
  }
  window.addEventListener('keydown', onKeydown, true)
  window.addEventListener('pointerdown', onOutsidePointerDown, true)
  window.addEventListener('scroll', onScroll, true)
  window.addEventListener('resize', positionPopover)
}

function detachListeners(): void {
  if (typeof window === 'undefined') {
    return
  }
  window.removeEventListener('keydown', onKeydown, true)
  window.removeEventListener('pointerdown', onOutsidePointerDown, true)
  window.removeEventListener('scroll', onScroll, true)
  window.removeEventListener('resize', positionPopover)
}

watch(open, (visible) => {
  if (visible) {
    attachListeners()
    positionPopover()
    void nextTick(positionPopover)
  } else {
    detachListeners()
  }
})

onBeforeUnmount(() => {
  detachListeners()
})
</script>

<template>
  <button
    v-if="props.text !== ''"
    ref="triggerEl"
    type="button"
    class="sf-infotip"
    :aria-label="props.text"
    :aria-expanded="open"
    @click.stop.prevent="toggle"
    @pointerenter="onPointerEnter"
    @pointerleave="onPointerLeave"
    @focus="onFocus"
    @blur="onBlur"
  >
    <IconInfoCircle :size="13.5" :stroke-width="1.8" aria-hidden="true" />
  </button>
  <Teleport to="body">
    <div v-if="open && props.text !== ''" ref="popoverEl" class="sf-infotip-pop" role="tooltip" :style="popStyle">
      {{ props.text }}
    </div>
  </Teleport>
</template>
