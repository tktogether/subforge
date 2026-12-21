import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SfDialog from './SfDialog.vue'
import { clearConfirmQueue, confirmState, settleConfirm } from '../../composables/useConfirm'

describe('SfDialog', () => {
  beforeEach(() => {
    clearConfirmQueue()
    confirmState.open = false
    confirmState.options = null
    confirmState.resolve = null
    document.body.style.overflow = ''
    document.body.innerHTML = ''
  })

  afterEach(() => {
    document.body.style.overflow = ''
    document.body.innerHTML = ''
  })

  it('嵌套弹窗使用计数栈：关闭内层时不提前解锁 body 滚动，全关才恢复', async () => {
    const outer = mount(SfDialog, { props: { open: true, title: 'Outer' }, attachTo: document.body })
    await nextTick()
    expect(document.body.style.overflow).toBe('hidden')

    const inner = mount(SfDialog, { props: { open: true, title: 'Inner' }, attachTo: document.body })
    await nextTick()
    expect(document.body.style.overflow).toBe('hidden')

    await inner.setProps({ open: false })
    await nextTick()
    expect(document.body.style.overflow).toBe('hidden')

    inner.unmount()
    expect(document.body.style.overflow).toBe('hidden')

    await outer.setProps({ open: false })
    await nextTick()
    expect(document.body.style.overflow).toBe('')

    outer.unmount()
    expect(document.body.style.overflow).toBe('')
  })

  it('dirty=true 时关闭需经 confirmAction 确认，取消不 emit close，确认才 emit', async () => {
    const wrapper = mount(SfDialog, {
      props: { open: true, title: '编辑', dirty: true, closeConfirmText: '确定丢弃草稿？' },
      attachTo: document.body,
    })
    await nextTick()

    const closeBtn = document.body.querySelector('button[aria-label="关闭"]') as HTMLButtonElement
    closeBtn.click()
    await nextTick()

    expect(confirmState.open).toBe(true)
    expect(confirmState.options?.title).toBe('放弃未保存的更改？')
    expect(confirmState.options?.body).toBe('确定丢弃草稿？')
    expect(confirmState.options?.danger).toBe(true)
    expect(wrapper.emitted('close')).toBeUndefined()

    settleConfirm(false)
    await nextTick()
    await Promise.resolve()
    expect(wrapper.emitted('close')).toBeUndefined()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(confirmState.open).toBe(true)
    settleConfirm(true)
    await nextTick()
    await Promise.resolve()
    expect(wrapper.emitted('close')).toHaveLength(1)

    wrapper.unmount()
  })

  it('关闭后安全回焦到打开前聚焦的元素', async () => {
    const opener = document.createElement('button')
    opener.textContent = 'open'
    document.body.appendChild(opener)
    opener.focus()
    expect(document.activeElement).toBe(opener)

    const wrapper = mount(SfDialog, { props: { open: true, title: 'Focus' }, attachTo: document.body })
    await nextTick()
    opener.blur()
    expect(document.activeElement).not.toBe(opener)

    await wrapper.setProps({ open: false })
    await nextTick()
    await nextTick()
    expect(document.activeElement).toBe(opener)

    wrapper.unmount()
  })
})
