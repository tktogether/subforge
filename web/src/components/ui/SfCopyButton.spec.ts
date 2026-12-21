import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import SfCopyButton from './SfCopyButton.vue'
import { closeNotify, notifyQueue, notifyState } from '../../composables/useNotify'

const copyTextMock = vi.fn()
vi.mock('../../utils/clipboard', () => ({
  copyText: (text: string) => copyTextMock(text),
}))

describe('SfCopyButton', () => {
  beforeEach(() => {
    copyTextMock.mockReset()
    closeNotify()
    notifyState.text = ''
    notifyState.kind = 'ok'
    notifyState.seq = 0
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('copyText 返回 false 时调用 notify error 提示手动复制', async () => {
    copyTextMock.mockResolvedValue(false)
    const wrapper = mount(SfCopyButton, { props: { text: 'secret' } })
    await wrapper.find('button').trigger('click')
    expect(notifyQueue).toHaveLength(1)
    expect(notifyQueue[0].kind).toBe('error')
    expect(notifyQueue[0].text).toBe('复制失败，请手动复制')
    wrapper.unmount()
  })

  it('成功复制后卸载会清理定时器不报错', async () => {
    vi.useFakeTimers()
    const clearSpy = vi.spyOn(window, 'clearTimeout')
    copyTextMock.mockResolvedValue(true)
    const wrapper = mount(SfCopyButton, { props: { text: 'hello' } })
    await wrapper.find('button').trigger('click')
    expect(wrapper.text()).toContain('已复制')
    wrapper.unmount()
    expect(clearSpy).toHaveBeenCalled()
    vi.advanceTimersByTime(2000)
  })
})
