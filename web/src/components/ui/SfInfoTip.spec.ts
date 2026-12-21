import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SfInfoTip from './SfInfoTip.vue'

describe('SfInfoTip', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('点击切换 Teleport 到 body 的浮层，Esc 与外部点击均可关闭', async () => {
    const wrapper = mount(SfInfoTip, {
      props: { text: '说明文案' },
      attachTo: document.body,
    })

    const btn = wrapper.find('button')
    expect(btn.attributes('aria-label')).toBe('说明文案')
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    await btn.trigger('click')
    await nextTick()
    const pop = document.body.querySelector('[role="tooltip"]')
    expect(pop).not.toBeNull()
    expect(pop?.textContent?.trim()).toBe('说明文案')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    await btn.trigger('click')
    await nextTick()
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    wrapper.unmount()
  })
})
