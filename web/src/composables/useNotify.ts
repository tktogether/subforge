import { reactive } from 'vue'

export type NotifyKind = 'ok' | 'error' | 'info'

export interface NotifyOptions {
  detail?: string
  sticky?: boolean
}

export interface NotifyItem {
  id: number
  text: string
  kind: NotifyKind
  detail?: string
  sticky?: boolean
}

export interface NotifyState {
  open: boolean
  text: string
  kind: NotifyKind
  // seq 让「连续弹出同一条通知」也能重置计时并触发过渡。
  seq: number
}

const MAX_TOASTS = 3
let nextId = 0

export const notifyQueue = reactive<NotifyItem[]>([])
export const notifyState = reactive<NotifyState>({ open: false, text: '', kind: 'ok', seq: 0 })

function makeSpaceFor(kind: NotifyKind): boolean {
  if (notifyQueue.length < MAX_TOASTS) {
    return true
  }
  const nonErrorIdx = notifyQueue.findIndex((item) => item.kind !== 'error')
  if (nonErrorIdx !== -1) {
    notifyQueue.splice(nonErrorIdx, 1)
    return true
  }
  // 当前队列全为错误条时：非错误通知不顶掉错误条。
  if (kind !== 'error') {
    return false
  }
  notifyQueue.shift()
  return true
}

export function notify(text: string, kind: NotifyKind = 'ok', options?: NotifyOptions): void {
  if (!makeSpaceFor(kind)) {
    return
  }
  notifyState.text = text
  notifyState.kind = kind
  notifyState.open = true
  notifyState.seq = notifyState.seq + 1
  notifyQueue.push({
    id: ++nextId,
    text,
    kind,
    detail: options?.detail,
    sticky: options?.sticky,
  })
}

export function dismissNotify(id: number): void {
  const idx = notifyQueue.findIndex((item) => item.id === id)
  if (idx !== -1) {
    notifyQueue.splice(idx, 1)
  }
  if (notifyQueue.length === 0) {
    notifyState.open = false
  }
}

export function closeNotify(): void {
  notifyQueue.splice(0, notifyQueue.length)
  notifyState.open = false
}
