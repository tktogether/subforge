import { describe, it, expect, vi } from 'vitest'
import { useCrud } from './useCrud'

describe('useCrud', () => {
  it('load 成功：pending 时 loading 为 true，await 后 items/loading/error 更新', async () => {
    let resolveList!: (v: any[]) => void
    const pending = new Promise<any[]>((res) => {
      resolveList = res
    })
    const resource = {
      list: vi.fn().mockReturnValue(pending),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const p = crud.load()
    expect(crud.loading.value).toBe(true)
    expect(crud.error.value).toBe('')
    resolveList([{ id: 1 }])
    await p
    expect(crud.items.value).toEqual([{ id: 1 }])
    expect(crud.loading.value).toBe(false)
    expect(crud.error.value).toBe('')
  })

  it('load 失败：error 为错误消息，loading 为 false', async () => {
    const resource = {
      list: vi.fn().mockRejectedValue(new Error('boom')),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    await crud.load()
    expect(crud.error.value).toBe('boom')
    expect(crud.loading.value).toBe(false)
  })

  it('save(draft, null)：调用 create，随后 list，返回 true', async () => {
    const resource = {
      list: vi.fn().mockResolvedValue([{ id: 2 }]),
      create: vi.fn().mockResolvedValue(undefined),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const ok = await crud.save({ id: 2 }, null)
    expect(ok).toBe(true)
    expect(resource.create).toHaveBeenCalledWith({ id: 2 })
    expect(resource.list).toHaveBeenCalled()
    expect(crud.items.value).toEqual([{ id: 2 }])
  })

  it('save(draft, existing)：调用 update 不调用 create，随后 list，返回 true', async () => {
    const resource = {
      list: vi.fn().mockResolvedValue([{ id: 3 }]),
      create: vi.fn(),
      update: vi.fn().mockResolvedValue(undefined),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const ok = await crud.save({ id: 3 }, { id: 1 })
    expect(ok).toBe(true)
    expect(resource.update).toHaveBeenCalledWith({ id: 3 })
    expect(resource.create).not.toHaveBeenCalled()
    expect(resource.list).toHaveBeenCalled()
  })

  it('save 失败（create 抛错）：error 为错误消息，返回 false', async () => {
    const resource = {
      list: vi.fn(),
      create: vi.fn().mockRejectedValue(new Error('create failed')),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const ok = await crud.save({ id: 4 }, null)
    expect(ok).toBe(false)
    expect(crud.error.value).toBe('create failed')
  })

  it('destroy 成功：调用 remove，随后 list，返回 true', async () => {
    const resource = {
      list: vi.fn().mockResolvedValue([]),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn().mockResolvedValue(undefined),
    }
    const crud = useCrud<any>(resource)
    const ok = await crud.destroy({ id: 5 })
    expect(ok).toBe(true)
    expect(resource.remove).toHaveBeenCalledWith({ id: 5 })
    expect(resource.list).toHaveBeenCalled()
    expect(crud.items.value).toEqual([])
  })

  it('destroy 失败：error 为错误消息，返回 false', async () => {
    const resource = {
      list: vi.fn(),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn().mockRejectedValue(new Error('remove failed')),
    }
    const crud = useCrud<any>(resource)
    const ok = await crud.destroy({ id: 6 })
    expect(ok).toBe(false)
    expect(crud.error.value).toBe('remove failed')
    expect(crud.actionError.value).toBe('remove failed')
  })

  it('load 竞态守卫：晚到的旧响应不覆盖新列表', async () => {
    const resolvers: Array<(v: any[]) => void> = []
    const resource = {
      list: vi.fn(() => new Promise<any[]>((res) => { resolvers.push(res) })),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const p1 = crud.load()
    const p2 = crud.load()
    resolvers[1]([{ id: 2 }])
    await p2
    resolvers[0]([{ id: 1 }])
    await p1
    expect(crud.items.value).toEqual([{ id: 2 }])
  })

  it('save 重入锁：进行中再次调用直接返回 false 且不重复请求', async () => {
    let resolveCreate!: () => void
    const resource = {
      list: vi.fn().mockResolvedValue([]),
      create: vi.fn(() => new Promise<void>((r) => { resolveCreate = r })),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const p1 = crud.save({ id: 1 }, null)
    expect(crud.saving.value).toBe(true)
    const duplicate = await crud.save({ id: 2 }, null)
    expect(duplicate).toBe(false)
    expect(resource.create).toHaveBeenCalledTimes(1)
    resolveCreate()
    await expect(p1).resolves.toBe(true)
    expect(crud.saving.value).toBe(false)
  })

  it('destroy 重入锁：进行中再次调用直接返回 false', async () => {
    let resolveRemove!: () => void
    const resource = {
      list: vi.fn().mockResolvedValue([]),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(() => new Promise<void>((r) => { resolveRemove = r })),
    }
    const crud = useCrud<any>(resource)
    const p1 = crud.destroy({ id: 1 })
    expect(crud.deleting.value).toBe(true)
    expect(await crud.destroy({ id: 2 })).toBe(false)
    expect(resource.remove).toHaveBeenCalledTimes(1)
    resolveRemove()
    await expect(p1).resolves.toBe(true)
    expect(crud.deleting.value).toBe(false)
  })

  it('写入成功但随后的 list 失败：save/destroy 仍返回 true 并记录 loadError', async () => {
    const resource = {
      list: vi.fn().mockRejectedValue(new Error('reload boom')),
      create: vi.fn().mockResolvedValue(undefined),
      update: vi.fn(),
      remove: vi.fn().mockResolvedValue(undefined),
    }
    const crud = useCrud<any>(resource)
    const saved = await crud.save({ id: 1 }, null)
    expect(saved).toBe(true)
    expect(crud.actionError.value).toBe('')
    expect(crud.loadError.value).toBe('reload boom')
    expect(crud.error.value).toBe('reload boom')

    const deleted = await crud.destroy({ id: 1 })
    expect(deleted).toBe(true)
    expect(crud.loadError.value).toBe('reload boom')
  })

  it('有旧数据时重拉 refreshing=true', async () => {
    let resolveSecond!: (v: any[]) => void
    const resource = {
      list: vi
        .fn()
        .mockResolvedValueOnce([{ id: 1 }])
        .mockImplementationOnce(() => new Promise<any[]>((r) => { resolveSecond = r })),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    await crud.load()
    const p2 = crud.load()
    expect(crud.refreshing.value).toBe(true)
    resolveSecond([{ id: 1 }, { id: 2 }])
    await p2
    expect(crud.refreshing.value).toBe(false)
    expect(crud.items.value).toHaveLength(2)
  })

  it('error setter 写入并清空 loadError/actionError，过期请求抛错不覆写新错误', async () => {
    let rejectFirst!: (err: Error) => void
    const resource = {
      list: vi
        .fn()
        .mockImplementationOnce(() => new Promise((_r, rej) => { rejectFirst = rej }))
        .mockResolvedValueOnce([{ id: 9 }]),
      create: vi.fn(),
      update: vi.fn(),
      remove: vi.fn(),
    }
    const crud = useCrud<any>(resource)
    const p1 = crud.load()
    await crud.load()
    rejectFirst(new Error('stale fail'))
    await p1
    expect(crud.loadError.value).toBe('')
    expect(crud.items.value).toEqual([{ id: 9 }])

    crud.error.value = 'manual'
    expect(crud.loadError.value).toBe('manual')
    crud.error.value = ''
    expect(crud.loadError.value).toBe('')
    expect(crud.actionError.value).toBe('')
  })
})
