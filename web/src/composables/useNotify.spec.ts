import { beforeEach, describe, expect, it } from 'vitest'
import { closeNotify, dismissNotify, notify, notifyQueue, notifyState } from './useNotify'

describe('useNotify', () => {
  beforeEach(() => {
    closeNotify()
    notifyState.open = false
    notifyState.text = ''
    notifyState.kind = 'ok'
    notifyState.seq = 0
  })

  it('notify 不传 kind 时默认为 ok，并写入 text、打开弹层', () => {
    notify('x')
    expect(notifyState.kind).toBe('ok')
    expect(notifyState.text).toBe('x')
    expect(notifyState.open).toBe(true)
    expect(notifyQueue).toHaveLength(1)
  })

  it('notify 支持 error 与 info 两种 kind', () => {
    notify('y', 'error')
    expect(notifyState.kind).toBe('error')
    expect(notifyState.text).toBe('y')
    expect(notifyState.open).toBe(true)

    notify('z', 'info')
    expect(notifyState.kind).toBe('info')
    expect(notifyState.text).toBe('z')
    expect(notifyState.open).toBe(true)
  })

  it('每次 notify 递增 seq：连续弹同一条也能重置计时（SfToast 依赖）', () => {
    notify('a')
    const first = notifyState.seq
    notify('a')
    expect(notifyState.seq).toBe(first + 1)
  })

  it('closeNotify 只关闭弹层，保留 text 与 kind', () => {
    notify('y', 'error')
    closeNotify()
    expect(notifyState.open).toBe(false)
    expect(notifyState.text).toBe('y')
    expect(notifyState.kind).toBe('error')
    expect(notifyQueue).toHaveLength(0)
  })

  it('队列最多 3 条，后续 info/ok 不会顶掉 error', () => {
    notify('err-1', 'error', { detail: 'd1', sticky: true })
    notify('ok-1', 'ok')
    notify('info-1', 'info')
    expect(notifyQueue).toHaveLength(3)

    notify('ok-2', 'ok')
    expect(notifyQueue).toHaveLength(3)
    expect(notifyQueue.some((i) => i.text === 'err-1' && i.kind === 'error' && i.detail === 'd1' && i.sticky)).toBe(true)
    expect(notifyQueue.some((i) => i.text === 'ok-1')).toBe(false)
    expect(notifyQueue.some((i) => i.text === 'ok-2')).toBe(true)
  })

  it('全部 3 条都是 error 时，新来的 info/ok 不会顶掉任何 error，新 error 会挤掉最早一条', () => {
    notify('e1', 'error')
    notify('e2', 'error')
    notify('e3', 'error')
    notify('i1', 'info')
    expect(notifyQueue.map((i) => i.text)).toEqual(['e1', 'e2', 'e3'])
    notify('e4', 'error')
    expect(notifyQueue.map((i) => i.text)).toEqual(['e2', 'e3', 'e4'])
  })

  it('dismissNotify 按 id 移除单条并在清空后关闭 notifyState.open', () => {
    notify('a', 'ok')
    notify('b', 'error')
    const firstId = notifyQueue[0].id
    dismissNotify(firstId)
    expect(notifyQueue).toHaveLength(1)
    expect(notifyState.open).toBe(true)
    dismissNotify(notifyQueue[0].id)
    expect(notifyQueue).toHaveLength(0)
    expect(notifyState.open).toBe(false)
  })
})
