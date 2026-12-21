import { describe, it, expect, beforeEach } from 'vitest'
import { clearConfirmQueue, confirmAction, settleConfirm, confirmState } from './useConfirm'

describe('useConfirm', () => {
  beforeEach(() => {
    clearConfirmQueue()
    confirmState.open = false
    confirmState.options = null
    confirmState.resolve = null
  })

  it('confirmAction 打开确认框并暂存选项', () => {
    const pending = confirmAction({ title: '删除分组', body: '不可撤销', danger: true })
    expect(pending).toBeInstanceOf(Promise)
    expect(confirmState.open).toBe(true)
    expect(confirmState.options).toMatchObject({ title: '删除分组', danger: true })
  })

  it('确认 → Promise 解析为 true，并清理待决状态', async () => {
    const pending = confirmAction({ title: 't' })
    settleConfirm(true)
    await expect(pending).resolves.toBe(true)
    expect(confirmState.open).toBe(false)
    expect(confirmState.resolve).toBeNull()
  })

  it('取消 → Promise 解析为 false', async () => {
    const pending = confirmAction({ title: 't' })
    settleConfirm(false)
    await expect(pending).resolves.toBe(false)
  })

  it('没有待决确认时 settleConfirm 不抛错', () => {
    expect(() => settleConfirm(true)).not.toThrow()
    expect(confirmState.open).toBe(false)
  })

  it('连续两次 confirmAction 按队列顺序弹出并逐个解析，绝不丢失旧 Promise', async () => {
    const first = confirmAction({ title: 'first' })
    const second = confirmAction({ title: 'second' })
    expect(confirmState.options?.title).toBe('first')

    settleConfirm(false)
    await expect(first).resolves.toBe(false)
    expect(confirmState.open).toBe(true)
    expect(confirmState.options?.title).toBe('second')

    settleConfirm(true)
    await expect(second).resolves.toBe(true)
    expect(confirmState.open).toBe(false)
  })
})
