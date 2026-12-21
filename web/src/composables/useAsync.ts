import { ref, type Ref } from 'vue'
import { HttpError } from '../api/client'

export function errorMessage(err: unknown): string {
  if (err instanceof Error) {
    return err.message
  }
  return String(err)
}

// errorDetail 取出 HttpError 的可折叠原始报文（例如服务端内部错误）供 AsyncSection
// 的折叠块展示。其他错误没有详情，返回空串，界面就不显示折叠块。
export function errorDetail(err: unknown): string {
  if (err instanceof HttpError) {
    return err.detail
  }
  return ''
}

export function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError'
}

export interface AsyncState<T> {
  data: Ref<T | null>
  error: Ref<string>
  detail: Ref<string>
  loading: Ref<boolean>
  refreshing: Ref<boolean>
  load: () => Promise<void>
}

export function useAsync<T>(loader: (signal?: AbortSignal) => Promise<T>): AsyncState<T> {
  const data = ref<T | null>(null) as Ref<T | null>
  const error = ref('')
  const detail = ref('')
  const loading = ref(false)
  const refreshing = ref(false)
  let seq = 0
  let controller: AbortController | null = null

  async function load(): Promise<void> {
    const mySeq = ++seq
    if (controller !== null) {
      controller.abort()
    }
    const myController = new AbortController()
    controller = myController

    const hasData = data.value !== null
    loading.value = true
    refreshing.value = hasData
    error.value = ''
    detail.value = ''
    try {
      const result = await loader(myController.signal)
      if (mySeq !== seq) {
        return
      }
      data.value = result
    } catch (err) {
      if (mySeq !== seq || isAbortError(err) || myController.signal.aborted) {
        return
      }
      error.value = errorMessage(err)
      detail.value = errorDetail(err)
    } finally {
      if (mySeq === seq) {
        controller = null
        loading.value = false
        refreshing.value = false
      }
    }
  }

  return { data, error, detail, loading, refreshing, load }
}
