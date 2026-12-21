import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SfTable from './SfTable.vue'

describe('SfTable', () => {
  const columns = [
    { key: 'name', label: '名称' },
    { key: 'value', label: '值' },
  ]

  it('首屏 loading 且无数据时默认渲染 5 行骨架', () => {
    const wrapper = mount(SfTable, {
      props: {
        columns,
        rows: [],
        rowKey: (row) => String(row.id),
        loading: true,
      },
    })
    expect(wrapper.findAll('tbody tr')).toHaveLength(5)
    expect(wrapper.findAll('.sf-skeleton').length).toBe(10)
    expect(wrapper.find('.sf-table-progress').exists()).toBe(false)
  })

  it('后台刷新 loading 且已有数据时保留数据行、展示进度条并降透明', () => {
    const wrapper = mount(SfTable, {
      props: {
        columns,
        rows: [{ id: 1, name: 'A', value: '1' }],
        rowKey: (row) => String(row.id),
        loading: true,
      },
    })
    expect(wrapper.find('.sf-table-progress').exists()).toBe(true)
    expect(wrapper.find('tbody').classes()).toContain('is-refreshing')
    expect(wrapper.text()).toContain('A')
    expect(wrapper.findAll('.sf-skeleton')).toHaveLength(0)
  })
})
