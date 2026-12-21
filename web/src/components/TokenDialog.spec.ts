import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import TokenDialog from './TokenDialog.vue'

describe('TokenDialog', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    document.body.style.overflow = ''
  })

  it('点击关闭按钮 / 遮罩 / Esc 均可触发 update:modelValue(false)', async () => {
    const wrapper = mount(TokenDialog, {
      props: { modelValue: true },
      attachTo: document.body,
    })
    await nextTick()

    const closeBtn = document.body.querySelector('button[aria-label="关闭"]') as HTMLButtonElement
    expect(closeBtn).not.toBeNull()
    closeBtn.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([false])

    const scrim = document.body.querySelector('.sf-dialog-scrim') as HTMLElement
    scrim.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.[1]).toEqual([false])

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.[2]).toEqual([false])

    wrapper.unmount()
  })
})
