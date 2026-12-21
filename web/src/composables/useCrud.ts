import { computed, ref, type Ref } from 'vue'
import { errorMessage } from './useAsync'

export interface CrudResource<T> {
  list: () => Promise<T[]>
  create: (item: T) => Promise<unknown>
  update: (item: T) => Promise<unknown>
  remove: (item: T) => Promise<unknown>
}

export interface CrudState<T> {
  items: Ref<T[]>
  error: Ref<string>
  loadError: Ref<string>
  actionError: Ref<string>
  loading: Ref<boolean>
  refreshing: Ref<boolean>
  saving: Ref<boolean>
  deleting: Ref<boolean>
  load: () => Promise<void>
  save: (draft: T, existing: T | null) => Promise<boolean>
  destroy: (item: T) => Promise<boolean>
}

export function useCrud<T>(resource: CrudResource<T>): CrudState<T> {
  const items = ref<T[]>([]) as Ref<T[]>
  const loadError = ref('')
  const actionError = ref('')
  const error = computed<string>({
    get: () => loadError.value || actionError.value,
    set: (value: string) => {
      loadError.value = value
      if (value === '') {
        actionError.value = ''
      }
    },
  })
  const loading = ref(false)
  const refreshing = ref(false)
  const saving = ref(false)
  const deleting = ref(false)
  let loadSeq = 0
  let hasLoaded = false

  async function load(): Promise<void> {
    const mySeq = ++loadSeq
    loading.value = true
    refreshing.value = hasLoaded && items.value.length > 0
    loadError.value = ''
    try {
      const list = await resource.list()
      if (mySeq !== loadSeq) {
        return
      }
      items.value = list
      hasLoaded = true
    } catch (err) {
      if (mySeq !== loadSeq) {
        return
      }
      loadError.value = errorMessage(err)
    } finally {
      if (mySeq === loadSeq) {
        loading.value = false
        refreshing.value = false
      }
    }
  }

  async function save(draft: T, existing: T | null): Promise<boolean> {
    if (saving.value) {
      return false
    }
    saving.value = true
    actionError.value = ''
    try {
      try {
        if (existing === null) {
          await resource.create(draft)
        } else {
          await resource.update(draft)
        }
      } catch (err) {
        actionError.value = errorMessage(err)
        return false
      }
      // 写入已成功；即使随后列表刷新失败，也仍返回 true，避免诱导用户重复提交。
      await load()
      return true
    } finally {
      saving.value = false
    }
  }

  async function destroy(item: T): Promise<boolean> {
    if (deleting.value) {
      return false
    }
    deleting.value = true
    actionError.value = ''
    try {
      try {
        await resource.remove(item)
      } catch (err) {
        actionError.value = errorMessage(err)
        return false
      }
      await load()
      return true
    } finally {
      deleting.value = false
    }
  }

  return { items, error, loadError, actionError, loading, refreshing, saving, deleting, load, save, destroy }
}
