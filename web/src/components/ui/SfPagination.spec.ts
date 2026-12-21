import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SfPagination from './SfPagination.vue'

describe('SfPagination', () => {
  it('传入 pageSizes 且 total>0 时渲染每页条数选择器并 emit update:limit/offset/change', async () => {
    const wrapper = mount(SfPagination, {
      props: { total: 40, limit: 10, offset: 20, pageSizes: [10, 25, 50] },
    })
    const select = wrapper.find('[data-testid="page-size"]')
    expect(select.exists()).toBe(true)

    await select.setValue('25')
    expect(wrapper.emitted('update:limit')?.[0]).toEqual([25])
    expect(wrapper.emitted('update:offset')?.[0]).toEqual([0])
    expect(wrapper.emitted('change')?.[0]).toEqual([{ offset: 0, limit: 25, page: 1 }])
  })

  it('total=0 时不渲染冗余每页条数选择器', () => {
    const wrapper = mount(SfPagination, {
      props: { total: 0, limit: 10, offset: 0, pageSizes: [10, 25, 50] },
    })
    expect(wrapper.find('[data-testid="page-size"]').exists()).toBe(false)
  })

  it('仅传 total/limit/offset 保持向后兼容', async () => {
    const wrapper = mount(SfPagination, {
      props: { total: 30, limit: 10, offset: 0 },
    })
    expect(wrapper.find('[data-testid="page-size"]').exists()).toBe(false)
    await wrapper.find('button[aria-label="下一页"]').trigger('click')
    expect(wrapper.emitted('update:offset')?.[0]).toEqual([10])
    expect(wrapper.emitted('change')?.[0]).toEqual([{ offset: 10, limit: 10, page: 2 }])
  })
})
