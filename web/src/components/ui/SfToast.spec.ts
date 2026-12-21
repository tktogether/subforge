import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SfToast from './SfToast.vue'
import { closeNotify, notify, notifyQueue } from '../../composables/useNotify'

describe('SfToast', () => {
  beforeEach(() => {
    closeNotify()
    document.body.innerHTML = ''
  })

  afterEach(() => {
    closeNotify()
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  it('队列渲染多条通知、支持手动关闭 X 与悬停暂停倒计时', async () => {
    vi.useFakeTimers()
    const wrapper = mount(SfToast, { attachTo: document.body })

    notify('已保存', 'ok')
    notify('出错了', 'error', { detail: '500 boom' })
    await nextTick()

    const toasts = Array.from(document.body.querySelectorAll('.sf-toast'))
    expect(toasts).toHaveLength(2)
    expect(document.body.textContent).toContain('500 boom')

    // 先走 1000ms，再悬停暂停 ok 通知倒计时（剩余约 2400ms）；悬停 2000ms（总计 3000ms < 6000ms）
    vi.advanceTimersByTime(1000)
    toasts[0].dispatchEvent(new Event('mouseenter'))
    vi.advanceTimersByTime(2000)
    await nextTick()
    expect(notifyQueue).toHaveLength(2)

    // 移开后恢复倒计时：再走 2000ms（总计 5000ms）两条仍在；再走 500ms（总计 5500ms）ok 自动关闭、error 仍在
    toasts[0].dispatchEvent(new Event('mouseleave'))
    vi.advanceTimersByTime(2000)
    await nextTick()
    expect(notifyQueue).toHaveLength(2)

    vi.advanceTimersByTime(500)
    await nextTick()
    expect(notifyQueue.map((i) => i.text)).toEqual(['出错了'])

    // 手动关闭错误通知
    const closeBtn = document.body.querySelector('.sf-toast__close') as HTMLButtonElement
    closeBtn.click()
    await nextTick()
    expect(notifyQueue).toHaveLength(0)

    wrapper.unmount()
  })

  it('sticky=true 的通知不会自动消失', async () => {
    vi.useFakeTimers()
    const wrapper = mount(SfToast, { attachTo: document.body })
    notify('请处理', 'error', { sticky: true })
    await nextTick()

    vi.advanceTimersByTime(15000)
    await nextTick()
    expect(notifyQueue).toHaveLength(1)

    wrapper.unmount()
  })
})
