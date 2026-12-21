<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { IconPlus, IconRefresh, IconPencil, IconTrash } from '@tabler/icons-vue'
import { useCrud, type CrudResource } from '../../composables/useCrud'
import { notify } from '../../composables/useNotify'
import { confirmAction } from '../../composables/useConfirm'
import { fieldHelp } from '../../content/help'
import SfPageHead from './SfPageHead.vue'
import SfDialog from './SfDialog.vue'
import SfField from './SfField.vue'
import SfSwitch from './SfSwitch.vue'
import SfEmpty from './SfEmpty.vue'
import SfInfoTip from './SfInfoTip.vue'
import SfPagination from './SfPagination.vue'
import { IconInbox, IconAlertTriangle } from '@tabler/icons-vue'

type Row = Record<string, unknown>

export interface ResourceField {
  key: string
  label: string
  type: string
  hint?: string
  example?: string
  options?: { title: string; value: number | string }[]
  default?: boolean | number | string
  // 可选：按当前编辑行决定是否显示该字段（例如机场导入分组的成员由导入维护）。
  when?: (row: Record<string, unknown>) => boolean
}

export interface ResourceColumn {
  key: string
  title: string
  mono?: boolean
  width?: string
  align?: 'left' | 'right' | 'center'
}

const props = withDefaults(
  defineProps<{
    pageTitle: string
    pageDesc?: string
    columns: ResourceColumn[]
    fields: ResourceField[]
    resource: CrudResource<Row>
    readonlyMode?: boolean
    emptyTitle?: string
    emptyDesc?: string
    addLabel?: string
  }>(),
  { pageDesc: '', readonlyMode: false, emptyTitle: '暂无数据', emptyDesc: '', addLabel: '新增' },
)

const { items, loadError, actionError, loading, refreshing, saving, deleting, load, save, destroy } = useCrud<Row>(props.resource)

const dialog = ref(false)
const draft = ref<Row>({})
const editing = ref<Row | null>(null)
const initialSnapshot = ref('')
const dialogError = ref('')
const page = ref(1)
const itemsPerPage = ref(10)

const isDirty = computed(() => dialog.value && JSON.stringify(draft.value) !== initialSnapshot.value)

const allColumns = computed<ResourceColumn[]>(() => {
  if (props.readonlyMode) {
    return props.columns
  }
  return props.columns.concat([{ key: 'actions', title: '操作', width: '96px', align: 'right' }])
})

const pageCount = computed(() => Math.max(1, Math.ceil(items.value.length / itemsPerPage.value)))
const pagedItems = computed(() => {
  const start = (page.value - 1) * itemsPerPage.value
  return items.value.slice(start, start + itemsPerPage.value)
})

// 表单字段可按当前行隐藏；blank() 仍为全部字段写入默认值，提交不受影响。
const formFields = computed(() => props.fields.filter((field) => field.when === undefined || field.when(draft.value)))

watch([items, itemsPerPage], () => {
  page.value = Math.min(page.value, pageCount.value)
})

function setPageSize(next: number): void {
  itemsPerPage.value = next
  page.value = 1
}

function fieldHint(field: ResourceField): string {
  if (field.hint !== undefined && field.hint !== '') {
    return field.hint
  }
  const fromHelp = fieldHelp(field.key)
  return fromHelp !== undefined && fromHelp.hint !== undefined ? fromHelp.hint : ''
}

function fieldExample(field: ResourceField): string {
  if (field.example !== undefined && field.example !== '') {
    return field.example
  }
  const fromHelp = fieldHelp(field.key)
  return fromHelp !== undefined && fromHelp.example !== undefined ? fromHelp.example : ''
}

function blank(): Row {
  const row: Row = {}
  for (const field of props.fields) {
    if (field.default !== undefined) {
      row[field.key] = field.default
      continue
    }
    row[field.key] = field.type === 'switch' ? true : field.type === 'number' ? 0
      : field.type === 'select' ? (field.options !== undefined && field.options.length > 0 ? field.options[0].value : '')
      : ''
  }
  return row
}

function reload(): void {
  void load()
}

function openCreate(): void {
  const next = blank()
  draft.value = next
  editing.value = null
  initialSnapshot.value = JSON.stringify(next)
  dialogError.value = ''
  dialog.value = true
}

function openEdit(row: Row): void {
  const next = { ...row }
  draft.value = next
  editing.value = row
  initialSnapshot.value = JSON.stringify(next)
  dialogError.value = ''
  dialog.value = true
}

async function submit(): Promise<void> {
  if (saving.value) {
    return
  }
  dialogError.value = ''
  const isCreate = editing.value === null
  const ok = await save(draft.value, editing.value)
  if (ok) {
    dialog.value = false
    if (loadError.value !== '') {
      notify('已保存，但列表刷新失败，请点击重试', 'info')
    } else {
      notify(isCreate ? '已新增' : '已更新')
    }
  } else {
    dialogError.value = actionError.value
    notify(actionError.value, 'error')
  }
}

async function askDelete(row: Row): Promise<void> {
  if (deleting.value) {
    return
  }
  const name = typeof row['name'] === 'string' ? String(row['name']) : ''
  const ok = await confirmAction({
    title: '确认删除？',
    body: (name !== '' ? '「' + name + '」' : '该条目') + '删除后不可恢复。',
    confirmText: '删除',
    danger: true,
  })
  if (!ok) {
    return
  }
  const done = await destroy(row)
  if (done) {
    if (loadError.value !== '') {
      notify('已删除，但列表刷新失败，请点击重试', 'info')
    } else {
      notify('已删除')
    }
  } else {
    notify(actionError.value, 'error')
  }
}

reload()
</script>

<template>
  <div>
    <SfPageHead :title="props.pageTitle" :desc="props.pageDesc">
      <template #actions>
        <button v-if="!props.readonlyMode" class="sf-btn sf-btn--primary" type="button" data-testid="add" @click="openCreate">
          <IconPlus :size="15" :stroke-width="2" />
          {{ props.addLabel }}
        </button>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="refresh" :disabled="loading" @click="reload">
          <IconRefresh :size="15" :stroke-width="1.8" :class="{ 'sf-res-spin': loading }" />
          刷新
        </button>
      </template>
    </SfPageHead>

    <div v-if="loadError !== ''" class="sf-note sf-note--danger sf-rise">
      <IconAlertTriangle :size="16" :stroke-width="1.8" class="sf-note__icon" />
      <span class="sf-note__body">{{ loadError }}</span>
      <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" @click="reload">重试</button>
    </div>

    <div class="sf-rise sf-d1">
      <div class="sf-table-wrap">
        <div v-if="refreshing" class="sf-table-progress" aria-hidden="true" />
        <table class="sf-table" data-testid="table">
          <thead>
            <tr>
              <th v-for="col in allColumns" :key="col.key" :style="{ width: col.width, textAlign: col.align }">{{ col.title }}</th>
            </tr>
          </thead>
          <tbody :class="{ 'is-refreshing': refreshing }">
            <template v-if="loading && items.length === 0">
              <tr v-for="n in 5" :key="'skeleton-' + n" data-testid="skeleton-row">
                <td v-for="col in allColumns" :key="col.key">
                  <span class="sf-skeleton" :style="{ width: 40 + ((n * 17 + col.key.length * 13) % 50) + '%' }" />
                </td>
              </tr>
            </template>
            <tr v-else-if="items.length === 0 && loadError !== ''" data-testid="error-state">
              <td :colspan="allColumns.length" style="padding: 0">
                <div class="sf-empty">
                  <div class="sf-empty__icon" style="color: var(--sf-danger)">
                    <IconAlertTriangle :size="28" :stroke-width="1.5" />
                  </div>
                  <div class="sf-empty__title">加载失败</div>
                  <div class="sf-empty__desc">{{ loadError }}</div>
                  <div class="sf-empty__action">
                    <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" data-testid="retry-inline" @click="reload">重试</button>
                  </div>
                </div>
              </td>
            </tr>
            <tr v-else-if="items.length === 0">
              <td :colspan="allColumns.length" style="padding: 0">
                <SfEmpty :title="props.emptyTitle" :desc="props.emptyDesc">
                  <template #icon><IconInbox :size="30" :stroke-width="1.4" /></template>
                  <template v-if="!props.readonlyMode" #action>
                    <button class="sf-btn sf-btn--primary sf-btn--sm" type="button" @click="openCreate">
                      <IconPlus :size="14" :stroke-width="2" />
                      {{ props.addLabel }}
                    </button>
                  </template>
                </SfEmpty>
              </td>
            </tr>
            <tr v-for="row in pagedItems" v-else :key="String(row['id'] ?? JSON.stringify(row).slice(0, 40))">
              <td v-for="col in allColumns" :key="col.key" :class="{ 'sf-table__num': col.mono }" :style="{ textAlign: col.align }">
                <slot :name="'cell-' + col.key" :row="row" :value="row[col.key]">
                  <template v-if="col.key === 'enabled'">
                    <span class="sf-status">
                      <span class="sf-led" :class="row['enabled'] ? 'sf-led--ok' : 'sf-led--idle'" />
                      <span>{{ row['enabled'] ? '启用' : '停用' }}</span>
                    </span>
                  </template>
                  <template v-else-if="col.key === 'actions'">
                    <span class="sf-table__actions">
                      <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="编辑" data-testid="edit" @click="openEdit(row)">
                        <IconPencil :size="15" :stroke-width="1.7" />
                      </button>
                      <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm sf-btn--del" type="button" aria-label="删除" data-testid="delete" :disabled="deleting" @click="askDelete(row)">
                        <IconTrash :size="15" :stroke-width="1.7" />
                      </button>
                    </span>
                  </template>
                  <template v-else>{{ row[col.key] }}</template>
                </slot>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <SfPagination
        v-if="items.length > 0"
        :total="items.length"
        :limit="itemsPerPage"
        :offset="(page - 1) * itemsPerPage"
        :page-sizes="[10, 25, 50, 100]"
        style="border: none; padding: 12px 2px"
        @update:offset="(next) => (page = Math.floor(next / itemsPerPage) + 1)"
        @update:limit="setPageSize"
      />
    </div>

    <SfDialog
      :open="dialog"
      :label="editing === null ? 'CREATE' : 'EDIT'"
      :title="editing === null ? '新增' : '编辑'"
      :dirty="isDirty"
      @close="dialog = false"
    >
      <div v-if="dialogError !== ''" class="sf-note sf-note--danger" role="alert" data-testid="dialog-error">
        <IconAlertTriangle :size="16" :stroke-width="1.8" class="sf-note__icon" />
        <span class="sf-note__body">{{ dialogError }}</span>
      </div>
      <form class="sf-form" @submit.prevent="submit">
        <SfField v-for="field in formFields" :key="field.key" :hint="fieldHint(field)">
          <template #label>
            <span class="sf-field__label">{{ field.label }} <SfInfoTip v-if="fieldHint(field) !== ''" :text="fieldHint(field)" /></span>
          </template>
          <SfSwitch
            v-if="field.type === 'switch'"
            v-model="draft[field.key] as boolean"
            data-testid="field-switch"
          />
          <input
            v-else-if="field.type === 'number'"
            v-model.number="draft[field.key]"
            type="number"
            class="sf-input sf-table__num"
            data-testid="field-number"
          />
          <span v-else-if="field.type === 'select'" class="sf-select-wrap">
            <select v-model="draft[field.key]" class="sf-select" data-testid="field-select">
              <option v-for="opt in field.options ?? []" :key="String(opt.value)" :value="opt.value">{{ opt.title }}</option>
            </select>
          </span>
          <input
            v-else
            v-model="draft[field.key] as string"
            class="sf-input"
            :placeholder="fieldExample(field)"
            data-testid="field-text"
            spellcheck="false"
          />
        </SfField>
      </form>
      <template #foot="{ requestClose }">
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="dialog-cancel" :disabled="saving" @click="requestClose()">取消</button>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="dialog-submit" :disabled="saving" @click="submit">{{ saving ? '保存中…' : '保存' }}</button>
      </template>
    </SfDialog>
  </div>
</template>

<style scoped>
.sf-res-spin {
  animation: res-rotate 0.9s linear infinite;
}

@keyframes res-rotate {
  to {
    transform: rotate(360deg);
  }
}
</style>
