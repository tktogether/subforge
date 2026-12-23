import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import RuleSourcesPage from './RuleSourcesPage.vue'
import { endpoints, type RuleSourceStatus, type RuleSourcesResponse, type SelfNode } from '../api/endpoints'
import { HttpError } from '../api/client'
import { closeNotify, notifyState } from '../composables/useNotify'
import { clearConfirmQueue, confirmState, settleConfirm } from '../composables/useConfirm'

vi.mock('../api/endpoints', () => ({
  endpoints: {
    listRuleSources: vi.fn(),
    listSelfNodes: vi.fn(),
    editRuleSource: vi.fn(),
    updateRuleSources: vi.fn(),
    updateRuleSourceOne: vi.fn(),
    rollbackRuleSource: vi.fn(),
    generateMRS: vi.fn(),
    addRuleSource: vi.fn(),
    removeRuleSource: vi.fn(),
    listRuleSourceRules: vi.fn(),
    importRuleSourceRules: vi.fn(),
  },
}))

const mocked = vi.mocked(endpoints)

const DEFAULT_NODES: SelfNode[] = [
  { id: 1, link: 'vless://1', name: '节点一', enabled: true, sort_order: 1 },
  { id: 2, link: 'vless://2', name: '节点二', enabled: true, sort_order: 2 },
]

function source(overrides: Partial<RuleSourceStatus> = {}): RuleSourceStatus {
  return {
    name: 'src',
    url: 'https://example.com/rules.yaml',
    format: 'yaml',
    dir: '/data/rules/src',
    versions: ['v1'],
    latest: 'v1',
    origin: 'remote',
    input_format: 'ini',
    outbound_node: '',
    ...overrides,
  }
}

function listResponse(sources: RuleSourceStatus[]): RuleSourcesResponse {
  return {
    manifest_path: '/data/manifest.yaml',
    default_manifest_path: '/data/manifest.yaml',
    output_dir: '/data/rules',
    exists: true,
    sources,
  }
}

let wrapper: VueWrapper | null = null

async function mountPage(sources: RuleSourceStatus[], nodes: SelfNode[] = DEFAULT_NODES): Promise<VueWrapper> {
  mocked.listRuleSources.mockResolvedValue(listResponse(sources))
  mocked.listSelfNodes.mockResolvedValue(nodes)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/rule-sources', name: 'rule-sources', component: { template: '<div />' } }],
  })
  await router.push('/rule-sources')
  await router.isReady()
  wrapper = mount(RuleSourcesPage, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  await nextTick()
  return wrapper
}

function q<T extends Element = HTMLElement>(selector: string): T | null {
  return document.body.querySelector(selector) as T | null
}

function rowByName(name: string): HTMLElement {
  const rows = Array.from(document.body.querySelectorAll<HTMLElement>('[data-testid="source-row"]'))
  const row = rows.find((el) => el.querySelector('[data-testid="source-rules"]')?.textContent?.trim() === name)
  if (!row) throw new Error('未找到规则源行：' + name)
  return row
}

async function openEditFor(name: string): Promise<void> {
  const btn = rowByName(name).querySelector<HTMLButtonElement>('[data-testid="source-edit"]')
  if (!btn) throw new Error('未找到编辑按钮：' + name)
  btn.click()
  await nextTick()
}

async function setInput(testid: string, value: string): Promise<void> {
  const el = q<HTMLInputElement>(`[data-testid="${testid}"]`)
  if (!el) throw new Error('未找到输入框：' + testid)
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await nextTick()
}

async function setSelect(testid: string, value: string): Promise<void> {
  const el = q<HTMLSelectElement>(`[data-testid="${testid}"]`)
  if (!el) throw new Error('未找到下拉框：' + testid)
  el.value = value
  el.dispatchEvent(new Event('change', { bubbles: true }))
  await nextTick()
}

beforeEach(() => {
  vi.resetAllMocks()
  closeNotify()
  clearConfirmQueue()
  confirmState.open = false
  confirmState.options = null
  confirmState.resolve = null
  document.body.style.overflow = ''
  document.body.innerHTML = ''
})

afterEach(() => {
  if (wrapper !== null) {
    wrapper.unmount()
    wrapper = null
  }
  closeNotify()
  clearConfirmQueue()
  confirmState.open = false
  confirmState.options = null
  confirmState.resolve = null
  document.body.style.overflow = ''
  document.body.innerHTML = ''
})

describe('RuleSourcesPage 编辑入口', () => {
  it('打开编辑弹窗回填名称、地址、输入格式与出网节点（含历史格式和缺失节点回退）', async () => {
    await mountPage([
      source({
        name: 'remote-a',
        url: 'https://example.com/a.yaml',
        input_format: 'yaml',
        outbound_node: '999',
      }),
    ])
    await openEditFor('remote-a')

    const nameInput = q<HTMLInputElement>('[data-testid="edit-name"]')
    expect(nameInput?.value).toBe('remote-a')
    expect(nameInput?.getAttribute('aria-label')).toBe('名称')
    expect(nameInput?.getAttribute('aria-required')).toBe('true')
    const urlInput = q<HTMLInputElement>('[data-testid="edit-url"]')
    expect(urlInput?.value).toBe('https://example.com/a.yaml')
    expect(urlInput?.getAttribute('aria-label')).toBe('订阅地址')
    expect(urlInput?.getAttribute('aria-required')).toBe('true')

    const format = q<HTMLSelectElement>('[data-testid="edit-format"]')
    expect(format).not.toBeNull()
    expect(format?.value).toBe('yaml')
    expect(format?.getAttribute('aria-label')).toBe('输入格式')
    expect(format?.options[format.selectedIndex]?.textContent).toBe('yaml（历史值）')

    const outbound = q<HTMLSelectElement>('[data-testid="edit-outbound"]')
    expect(outbound).not.toBeNull()
    expect(outbound?.value).toBe('999')
    expect(outbound?.getAttribute('aria-label')).toBe('出网节点')
    expect(outbound?.options[outbound.selectedIndex]?.textContent).toBe('节点 999（不存在或已停用）')
  })

  it('修改四项后提交完整 payload、重新加载列表并关闭弹窗', async () => {
    await mountPage([
      source({
        name: 'old',
        url: 'https://example.com/old.yaml',
        input_format: 'ini',
        outbound_node: '',
      }),
    ])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'new' })

    await openEditFor('old')
    await setInput('edit-name', 'new')
    await setInput('edit-url', 'https://example.com/new.yaml')
    await setSelect('edit-format', 'clash')
    await setSelect('edit-outbound', '2')

    const confirm = q<HTMLButtonElement>('[data-testid="edit-confirm"]')
    expect(confirm?.disabled).toBe(false)
    confirm?.click()
    await flushPromises()
    await nextTick()

    expect(mocked.editRuleSource).toHaveBeenCalledTimes(1)
    expect(mocked.editRuleSource).toHaveBeenCalledWith({
      name: 'old',
      new_name: 'new',
      url: 'https://example.com/new.yaml',
      input_format: 'clash',
      outbound_node: '2',
    })
    expect(mocked.listRuleSources).toHaveBeenCalledTimes(2)
    expect(q('[data-testid="edit-name"]')).toBeNull()
    expect(notifyState.text).toContain('已改名为 new')
    expect(notifyState.text).toContain('地址或格式变更需点击「更新」后生效')
  })

  it('机场来源编辑按钮禁用，绕过 disabled 触发时 openEdit 仍拒绝打开', async () => {
    await mountPage([
      source({
        name: 'airport-a',
        origin: 'airport',
        input_format: '',
        outbound_node: '',
      }),
    ])
    const btn = rowByName('airport-a').querySelector<HTMLButtonElement>('[data-testid="source-edit"]')
    expect(btn?.disabled).toBe(true)
    expect(btn?.title).toContain('跟随机场')

    btn!.disabled = false
    btn?.click()
    await nextTick()
    expect(q('[data-testid="edit-name"]')).toBeNull()
  })

  it('保存失败时保留弹窗与草稿并显示内联错误和详情', async () => {
    await mountPage([source({ name: 'src', input_format: 'ini', outbound_node: '' })])
    mocked.editRuleSource.mockRejectedValue(
      new HttpError(409, JSON.stringify({ error: '规则源 "dup" 已存在', detail: 'rename target already exists' })),
    )

    await openEditFor('src')
    await setInput('edit-name', 'dup')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()

    expect(q('[data-testid="edit-name"]')).not.toBeNull()
    expect(q<HTMLInputElement>('[data-testid="edit-name"]')?.value).toBe('dup')
    expect(q('[data-testid="edit-error"]')?.textContent).toContain('规则源 "dup" 已存在')
    expect(q('[data-testid="edit-error"]')?.getAttribute('role')).toBe('alert')
    expect(q('[data-testid="edit-error-detail"]')?.textContent).toContain('rename target already exists')
    expect(notifyState.kind).toBe('error')
    expect(notifyState.text).toContain('规则源 "dup" 已存在')
  })

  it('未变更或必填为空时禁用保存按钮', async () => {
    await mountPage([source({ name: 'src', url: 'https://example.com/src.yaml', input_format: 'ini' })])
    await openEditFor('src')
    const confirm = q<HTMLButtonElement>('[data-testid="edit-confirm"]')
    expect(confirm?.disabled).toBe(true)

    await setInput('edit-name', '')
    expect(confirm?.disabled).toBe(true)

    await setInput('edit-name', 'src2')
    expect(confirm?.disabled).toBe(false)

    await setInput('edit-url', '   ')
    expect(confirm?.disabled).toBe(true)

    await setInput('edit-url', 'https://example.com/other.yaml')
    expect(confirm?.disabled).toBe(false)

    await setInput('edit-name', '  src  ')
    expect(confirm?.disabled).toBe(false)

    await setInput('edit-url', ' https://example.com/src.yaml ')
    expect(confirm?.disabled).toBe(true)
  })

  it('保存中禁用取消、保存与全部其它入口按钮，并阻止关闭弹窗', async () => {
    await mountPage([
      source({ name: 'src', input_format: 'ini' }),
      source({ name: 'other', input_format: 'ini' }),
    ])
    let resolveEdit: (value: { ok: boolean; manifest_path: string; name: string }) => void = () => {}
    mocked.editRuleSource.mockReturnValue(
      new Promise<{ ok: boolean; manifest_path: string; name: string }>((resolve) => {
        resolveEdit = resolve
      }),
    )

    await openEditFor('src')
    await setInput('edit-name', 'next')
    expect(q<HTMLButtonElement>('[data-testid="update-all"]')?.disabled).toBe(false)
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await nextTick()

    expect(mocked.editRuleSource).toHaveBeenCalledTimes(1)
    expect(q<HTMLButtonElement>('[data-testid="edit-cancel"]')?.disabled).toBe(true)
    expect(q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.disabled).toBe(true)
    for (const testid of ['update-all', 'source-add', 'source-edit', 'source-update', 'source-rollback', 'source-mrs', 'source-remove']) {
      const buttons = Array.from(document.body.querySelectorAll<HTMLButtonElement>(`[data-testid="${testid}"]`))
      expect(buttons.length).toBeGreaterThan(0)
      expect(buttons.every((b) => b.disabled)).toBe(true)
    }

    const closeBtn = q<HTMLButtonElement>('.sf-dialog button[aria-label="关闭"]')
    closeBtn?.click()
    await nextTick()
    expect(confirmState.open).toBe(false)
    expect(q('[data-testid="edit-name"]')).not.toBeNull()

    resolveEdit({ ok: true, manifest_path: '/data/manifest.yaml', name: 'next' })
    await flushPromises()
    await nextTick()
    expect(q('[data-testid="edit-name"]')).toBeNull()
  })

  it('有未保存修改时关闭弹窗触发确认，取消保留草稿、确认后关闭', async () => {
    await mountPage([source({ name: 'src', input_format: 'ini' })])
    await openEditFor('src')
    await setInput('edit-name', 'dirty')

    q<HTMLButtonElement>('.sf-dialog button[aria-label="关闭"]')?.click()
    await nextTick()
    expect(confirmState.open).toBe(true)
    expect(confirmState.options?.title).toBe('放弃未保存的更改？')
    expect(confirmState.options?.body).toBe('当前有未保存的更改，关闭后将丢失这些修改。')

    settleConfirm(false)
    await nextTick()
    await flushPromises()
    expect(q('[data-testid="edit-name"]')).not.toBeNull()
    expect(q<HTMLInputElement>('[data-testid="edit-name"]')?.value).toBe('dirty')

    q<HTMLButtonElement>('[data-testid="edit-cancel"]')?.click()
    await nextTick()
    expect(confirmState.open).toBe(true)

    settleConfirm(true)
    await nextTick()
    await flushPromises()
    expect(q('[data-testid="edit-name"]')).toBeNull()
    expect(mocked.editRuleSource).not.toHaveBeenCalled()
  })

  it('仅改名提示已改名为新名称，仅改出网提示已保存', async () => {
    await mountPage([source({ name: 'src', input_format: 'ini', outbound_node: '' })])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'renamed' })

    await openEditFor('src')
    await setInput('edit-name', 'renamed')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(notifyState.text).toBe('已改名为 renamed')

    await openEditFor('src')
    await setSelect('edit-outbound', 'direct')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(notifyState.text).toBe('已保存')
  })

  it('仅改地址或仅改格式且不改名时提示需要点击更新后生效', async () => {
    await mountPage([source({ name: 'src', url: 'https://example.com/src.yaml', input_format: 'ini' })])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'src' })

    await openEditFor('src')
    await setInput('edit-url', 'https://example.com/changed.yaml')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(notifyState.text).toBe('已保存，地址或格式变更需点击「更新」后生效')
    expect(mocked.editRuleSource).toHaveBeenLastCalledWith({
      name: 'src',
      new_name: 'src',
      url: 'https://example.com/changed.yaml',
      input_format: 'ini',
      outbound_node: '',
    })

    await openEditFor('src')
    await setSelect('edit-format', 'clash')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(notifyState.text).toBe('已保存，地址或格式变更需点击「更新」后生效')
    expect(mocked.editRuleSource).toHaveBeenLastCalledWith({
      name: 'src',
      new_name: 'src',
      url: 'https://example.com/src.yaml',
      input_format: 'clash',
      outbound_node: '',
    })
  })

  it('来源 input_format 为 auto 时未改格式原样回传 auto 且不误报格式变更', async () => {
    await mountPage([
      source({
        name: 'auto-src',
        url: 'https://example.com/auto.yaml',
        input_format: 'auto',
        outbound_node: '',
      }),
    ])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'auto-src' })

    await openEditFor('auto-src')
    expect(q<HTMLSelectElement>('[data-testid="edit-format"]')?.value).toBe('')
    await setSelect('edit-outbound', 'direct')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(mocked.editRuleSource).toHaveBeenLastCalledWith({
      name: 'auto-src',
      new_name: 'auto-src',
      url: 'https://example.com/auto.yaml',
      input_format: 'auto',
      outbound_node: 'direct',
    })
    expect(notifyState.text).toBe('已保存')
    expect(notifyState.text).not.toContain('地址或格式变更')

    await openEditFor('auto-src')
    await setInput('edit-name', 'auto-new')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(mocked.editRuleSource).toHaveBeenLastCalledWith({
      name: 'auto-src',
      new_name: 'auto-new',
      url: 'https://example.com/auto.yaml',
      input_format: 'auto',
      outbound_node: '',
    })
    expect(notifyState.text).toBe('已改名为 auto-new')
    expect(notifyState.text).not.toContain('地址或格式变更')
  })

  it('来源 input_format 为 ini 切换为自动识别时提交空串清空格式', async () => {
    await mountPage([source({ name: 'ini-src', url: 'https://example.com/ini.yaml', input_format: 'ini' })])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'ini-src' })

    await openEditFor('ini-src')
    await setSelect('edit-format', '')
    expect(q<HTMLSelectElement>('[data-testid="edit-format"]')?.value).toBe('')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(mocked.editRuleSource).toHaveBeenCalledWith({
      name: 'ini-src',
      new_name: 'ini-src',
      url: 'https://example.com/ini.yaml',
      input_format: '',
      outbound_node: '',
    })
    expect(notifyState.text).toBe('已保存，地址或格式变更需点击「更新」后生效')
  })

  it('历史输入格式 yaml 未改动仅修改地址时保留 yaml', async () => {
    await mountPage([source({ name: 'yaml-src', url: 'https://example.com/old.yaml', input_format: 'yaml' })])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'yaml-src' })

    await openEditFor('yaml-src')
    expect(q<HTMLSelectElement>('[data-testid="edit-format"]')?.value).toBe('yaml')
    await setInput('edit-url', 'https://example.com/new.yaml')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(mocked.editRuleSource).toHaveBeenCalledWith({
      name: 'yaml-src',
      new_name: 'yaml-src',
      url: 'https://example.com/new.yaml',
      input_format: 'yaml',
      outbound_node: '',
    })
    expect(notifyState.text).toBe('已保存，地址或格式变更需点击「更新」后生效')
  })

  it('未改动历史格式 surge 与缺失出网节点仅改地址时原样回传且提示需更新', async () => {
    await mountPage([
      source({
        name: 'src',
        url: 'https://example.com/old.yaml',
        input_format: 'surge',
        outbound_node: '999',
      }),
    ])
    mocked.editRuleSource.mockResolvedValue({ ok: true, manifest_path: '/data/manifest.yaml', name: 'src' })

    await openEditFor('src')
    const format = q<HTMLSelectElement>('[data-testid="edit-format"]')
    expect(format?.value).toBe('surge')
    expect(format?.options[format.selectedIndex]?.textContent).toBe('surge（历史值）')
    const outbound = q<HTMLSelectElement>('[data-testid="edit-outbound"]')
    expect(outbound?.value).toBe('999')
    expect(outbound?.options[outbound.selectedIndex]?.textContent).toBe('节点 999（不存在或已停用）')

    await setInput('edit-url', 'https://example.com/new.yaml')
    q<HTMLButtonElement>('[data-testid="edit-confirm"]')?.click()
    await flushPromises()
    await nextTick()
    expect(mocked.editRuleSource).toHaveBeenCalledWith({
      name: 'src',
      new_name: 'src',
      url: 'https://example.com/new.yaml',
      input_format: 'surge',
      outbound_node: '999',
    })
    expect(notifyState.text).toBe('已保存，地址或格式变更需点击「更新」后生效')
  })

  it('来源列仅在输入格式非空且非 auto 时显示提示', async () => {
    await mountPage([
      source({ name: 'with-format', input_format: 'yaml' }),
      source({ name: 'auto-format', input_format: 'AUTO' }),
      source({ name: 'empty-format', input_format: '' }),
      source({ name: 'missing-format', input_format: undefined }),
    ])

    expect(rowByName('with-format').querySelector('[data-testid="source-format"]')?.textContent).toBe('输入格式：yaml')
    expect(rowByName('auto-format').querySelector('[data-testid="source-format"]')).toBeNull()
    expect(rowByName('empty-format').querySelector('[data-testid="source-format"]')).toBeNull()
    expect(rowByName('missing-format').querySelector('[data-testid="source-format"]')).toBeNull()
  })

  it('不再渲染旧的改名与出网按钮', async () => {
    await mountPage([source({ name: 'src', input_format: 'ini', outbound_node: 'direct' })])

    expect(q('[data-testid="source-rename"]')).toBeNull()
    expect(q('[data-testid="source-outbound-btn"]')).toBeNull()
    expect(q('[data-testid="source-edit"]')).not.toBeNull()
  })
})
