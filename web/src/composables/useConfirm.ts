import { reactive } from 'vue'

export interface ConfirmOptions {
  title: string
  body?: string
  confirmText?: string
  cancelText?: string
  danger?: boolean
}

interface ConfirmState {
  open: boolean
  options: ConfirmOptions | null
  resolve: ((value: boolean) => void) | null
}

interface ConfirmRequest {
  options: ConfirmOptions
  resolve: (value: boolean) => void
}

const confirmQueue: ConfirmRequest[] = []

export const confirmState = reactive<ConfirmState>({ open: false, options: null, resolve: null })

function showNextConfirm(): void {
  const next = confirmQueue.shift()
  if (next === undefined) {
    confirmState.open = false
    confirmState.options = null
    confirmState.resolve = null
    return
  }
  confirmState.options = next.options
  confirmState.resolve = next.resolve
  confirmState.open = true
}

// confirmAction 弹出确认框并返回 Promise：true=确认，false=取消/关闭。
// 若已有确认框打开，新请求会排队等待当前确认框结算后再弹出，不丢弃旧 Promise。
export function confirmAction(options: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    if (confirmState.open || confirmState.resolve !== null) {
      confirmQueue.push({ options, resolve })
      return
    }
    confirmState.options = options
    confirmState.resolve = resolve
    confirmState.open = true
  })
}

export function settleConfirm(value: boolean): void {
  const resolve = confirmState.resolve
  confirmState.open = false
  confirmState.resolve = null
  resolve?.(value)
  showNextConfirm()
}

export function clearConfirmQueue(): void {
  confirmQueue.splice(0, confirmQueue.length)
}
