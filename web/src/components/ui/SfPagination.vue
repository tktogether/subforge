<script setup lang="ts">
import { computed } from 'vue'
import { IconChevronLeft, IconChevronRight } from '@tabler/icons-vue'

const props = defineProps<{
  total: number
  limit: number
  offset: number
  pageSizes?: number[]
}>()

const emit = defineEmits<{
  (e: 'update:offset', value: number): void
  (e: 'update:limit', value: number): void
  (e: 'change', payload: { offset: number; limit: number; page: number }): void
}>()

const page = computed(() => Math.floor(props.offset / Math.max(props.limit, 1)) + 1)
const pages = computed(() => Math.max(1, Math.ceil(props.total / Math.max(props.limit, 1))))
const showPageSizes = computed(() => props.total > 0 && props.pageSizes !== undefined && props.pageSizes.length > 0)

function go(next: number): void {
  const clamped = Math.min(Math.max(next, 1), pages.value)
  const nextOffset = (clamped - 1) * props.limit
  emit('update:offset', nextOffset)
  emit('change', { offset: nextOffset, limit: props.limit, page: clamped })
}

function setLimit(next: number): void {
  emit('update:limit', next)
  emit('update:offset', 0)
  emit('change', { offset: 0, limit: next, page: 1 })
}
</script>

<template>
  <div class="sf-pagination">
    <span class="sf-pagination__info">PAGE {{ page }} / {{ pages }} · 共 {{ total }} 条</span>
    <span class="sf-spacer" />
    <label v-if="showPageSizes" class="sf-pagination__size">
      <span class="sf-faint" style="font-size: 12px">每页</span>
      <span class="sf-select-wrap" style="width: 76px">
        <select
          class="sf-select sf-select--sm"
          data-testid="page-size"
          :value="String(limit)"
          @change="setLimit(Number(($event.target as HTMLSelectElement).value))"
        >
          <option v-for="n in pageSizes" :key="n" :value="String(n)">{{ n }}</option>
        </select>
      </span>
    </label>
    <template v-if="pages > 1">
      <button class="sf-btn sf-btn--ghost sf-btn--icon sf-btn--sm" type="button" aria-label="上一页" :disabled="page <= 1" @click="go(page - 1)">
        <IconChevronLeft :size="15" :stroke-width="1.8" />
      </button>
      <button class="sf-btn sf-btn--ghost sf-btn--icon sf-btn--sm" type="button" aria-label="下一页" :disabled="page >= pages" @click="go(page + 1)">
        <IconChevronRight :size="15" :stroke-width="1.8" />
      </button>
    </template>
  </div>
</template>
