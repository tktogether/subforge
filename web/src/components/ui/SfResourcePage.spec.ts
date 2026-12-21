import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SfResourcePage from './SfResourcePage.vue'
import { closeNotify, notifyQueue } from '../../composables/useNotify'

describe('SfResourcePage', () => {
  const columns = [{ key: 'name', title: '名称' }]
  const fields = [{ key: 'name', label: '名称', type: 'text' }]
  const mountGlobal = {
    stubs: {
      SfPageHead: { template: '<div class="head-stub"><slot name="actions" /></div>' },
    },
  }

  beforeEach(() => {
    closeNotify()
    document.body.innerHTML = ''
    document.body.style.overflow = ''
  })

  afterEach(() => {
    closeNotify()
    document.body.innerHTML = ''
    document.body.style.overflow = ''
  })

  it('首屏加载展示 5 行骨架', async () => {
    let resolveList!: (rows: Record<string, unknown>[]) => void
    const resource = {
      list: vi.fn(() => new Promise<Record<string, unknown>[]>((r) => { resolveList = r })),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const wrapper = mount(SfResourcePage, {
      props: { pageTitle: '测试', columns, fields, resource },
      global: mountGlobal,
    })
    await nextTick()
    expect(wrapper.findAll('[data-testid="skeleton-row"]')).toHaveLength(5)
    resolveList([])
    await flushPromises()
    wrapper.unmount()
  })

  it('加载失败且无数据时严禁渲染「暂无数据」空态，仅展示错误态', async () => {
    const resource = {
      list: vi.fn().mockRejectedValue(new Error('network down')),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const wrapper = mount(SfResourcePage, {
      props: { pageTitle: '测试', columns, fields, resource },
      global: mountGlobal,
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="error-state"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('network down')
    expect(wrapper.text()).not.toContain('暂无数据')
    expect(wrapper.find('[data-testid="page-size"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('保存失败在弹窗内展示内联错误条；保存中禁用提交按钮', async () => {
    let rejectCreate!: (err: Error) => void
    const resource = {
      list: vi.fn().mockResolvedValue([{ id: 1, name: 'A' }]),
      create: vi.fn(() => new Promise((_r, rej) => { rejectCreate = rej })),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const wrapper = mount(SfResourcePage, {
      props: { pageTitle: '测试', columns, fields, resource },
      attachTo: document.body,
      global: mountGlobal,
    })
    await flushPromises()

    await wrapper.find('[data-testid="add"]').trigger('click')
    await nextTick()

    const submitBtn = document.body.querySelector('[data-testid="dialog-submit"]') as HTMLButtonElement
    submitBtn.click()
    await nextTick()
    expect(submitBtn.disabled).toBe(true)
    expect(submitBtn.textContent).toContain('保存中…')

    rejectCreate(new Error('名称已存在'))
    await flushPromises()
    const dialogErr = document.body.querySelector('[data-testid="dialog-error"]')
    expect(dialogErr?.textContent).toContain('名称已存在')
    expect(submitBtn.disabled).toBe(false)

    wrapper.unmount()
  })

  it('写入成功但随后的列表刷新失败时，弹窗正常关闭并弹出 info 提醒', async () => {
    const resource = {
      list: vi
        .fn()
        .mockResolvedValueOnce([{ id: 1, name: 'A' }])
        .mockRejectedValueOnce(new Error('list timeout')),
      create: vi.fn().mockResolvedValue(undefined),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const wrapper = mount(SfResourcePage, {
      props: { pageTitle: '测试', columns, fields, resource },
      attachTo: document.body,
      global: mountGlobal,
    })
    await flushPromises()

    await wrapper.find('[data-testid="add"]').trigger('click')
    await nextTick()
    const submitBtn = document.body.querySelector('[data-testid="dialog-submit"]') as HTMLButtonElement
    submitBtn.click()
    await flushPromises()

    expect(document.body.querySelector('[data-testid="dialog-submit"]')).toBeNull()
    expect(notifyQueue.some((i) => i.kind === 'info' && i.text.includes('已保存，但列表刷新失败'))).toBe(true)

    wrapper.unmount()
  })
})
