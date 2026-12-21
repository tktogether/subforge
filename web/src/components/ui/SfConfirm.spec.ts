import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SfConfirm from './SfConfirm.vue'
import { clearConfirmQueue, confirmAction, confirmState, settleConfirm } from '../../composables/useConfirm'

describe('SfConfirm', () => {
  beforeEach(() => {
    clearConfirmQueue()
    confirmState.open = false
    confirmState.options = null
    confirmState.resolve = null
    document.body.innerHTML = ''
    document.body.style.overflow = ''
  })

  afterEach(() => {
    clearConfirmQueue()
    confirmState.open = false
    confirmState.options = null
    confirmState.resolve = null
    document.body.innerHTML = ''
    document.body.style.overflow = ''
  })

  it('danger=true 时打开确认框默认聚焦「取消」按钮', async () => {
    const wrapper = mount(SfConfirm, { attachTo: document.body })
    void confirmAction({ title: '删除条目', body: '不可恢复', confirmText: '删除', cancelText: '再想想', danger: true })
    await nextTick()
    await nextTick()
    await nextTick()

    const buttons = Array.from(document.body.querySelectorAll('button'))
    const cancelBtn = buttons.find((b) => b.textContent?.trim() === '再想想')
    expect(cancelBtn).toBeDefined()
    expect(document.activeElement).toBe(cancelBtn)

    settleConfirm(false)
    await nextTick()
    wrapper.unmount()
  })
})
