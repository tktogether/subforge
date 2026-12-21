import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  HttpError,
  buildQuery,
  request,
  api,
  setTokenProvider,
  setUnauthorizedHandler,
} from './client'

function mockResponse(init: {
  ok: boolean
  status: number
  text?: string
  contentType?: string
}): Response {
  const headers = new Headers()
  if (init.contentType !== undefined) {
    headers.set('Content-Type', init.contentType)
  }
  return {
    ok: init.ok,
    status: init.status,
    statusText: '',
    headers,
    text: async () => init.text ?? '',
  } as unknown as Response
}

describe('HttpError', () => {
  it('body 为空串时 message 恰为 "HTTP 404"', () => {
    const err = new HttpError(404, '')
    expect(err.message).toBe('HTTP 404')
  })

  it('body 非空时 message 为 "HTTP 500: boom"', () => {
    const err = new HttpError(500, 'boom')
    expect(err.message).toBe('HTTP 500: boom')
  })

  it('name / status / body 字段正确', () => {
    const err = new HttpError(400, 'bad request')
    expect(err.name).toBe('HttpError')
    expect(err.status).toBe(400)
    expect(err.body).toBe('bad request')
  })
})

describe('buildQuery', () => {
  it('参数 undefined → 返回空串', () => {
    expect(buildQuery(undefined)).toBe('')
  })

  it('undefined / null 的键被跳过', () => {
    expect(buildQuery({ a: undefined, b: null, c: 1 })).toBe('?c=1')
  })

  it('全部被跳过 → 空串', () => {
    expect(buildQuery({ a: undefined, b: null })).toBe('')
  })

  it('正常对象 → "?a=1&b=x&c=true"', () => {
    expect(buildQuery({ a: 1, b: 'x', c: true })).toBe('?a=1&b=x&c=true')
  })

  it('含特殊字符的值被 URL 编码', () => {
    expect(buildQuery({ msg: 'hello world', q: 'a&b' })).toBe('?msg=hello+world&q=a%26b')
  })
})

describe('request', () => {
  beforeEach(() => {
    setTokenProvider(() => '')
    setUnauthorizedHandler(() => {})
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('401 时调用未授权处理器（供界面弹出令牌输入框）', async () => {
    const onUnauthorized = vi.fn()
    setUnauthorizedHandler(onUnauthorized)
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(mockResponse({ ok: false, status: 401, text: '401: 缺少或错误的访问令牌' })),
    )
    await expect(request('GET', '/api/version')).rejects.toThrow('HTTP 401')
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
  })

  it('其它错误状态不触发未授权处理器', async () => {
    const onUnauthorized = vi.fn()
    setUnauthorizedHandler(onUnauthorized)
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(mockResponse({ ok: false, status: 500, text: 'boom' })))
    await expect(request('GET', '/api/version')).rejects.toThrow('HTTP 500')
    expect(onUnauthorized).not.toHaveBeenCalled()
  })

  it('401 的响应体进入 HttpError.body，便于界面显示服务端提示', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(mockResponse({ ok: false, status: 401, text: '401: 缺少或错误的访问令牌' })),
    )
    await expect(request('GET', '/api/version')).rejects.toMatchObject({
      status: 401,
      body: '401: 缺少或错误的访问令牌',
    })
  })

  it('token 为空 → 请求头没有 X-Token', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'ok', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await request('GET', '/x')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const init = fetchMock.mock.calls[0][1] as RequestInit
    const headers = init.headers as Record<string, string>
    expect(headers['X-Token']).toBeUndefined()
  })

  it('setTokenProvider(() => "tok") 后 X-Token = "tok"', async () => {
    setTokenProvider(() => 'tok')
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'ok', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await request('GET', '/x')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    const headers = init.headers as Record<string, string>
    expect(headers['X-Token']).toBe('tok')
  })

  it('body 非 undefined → Content-Type application/json 且 body 为 JSON 字符串', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: '{"ok":true}', contentType: 'application/json' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await request('POST', '/x', { body: { a: 1 } })
    const init = fetchMock.mock.calls[0][1] as RequestInit
    const headers = init.headers as Record<string, string>
    expect(headers['Content-Type']).toBe('application/json')
    expect(init.body).toBe('{"a":1}')
  })

  it('response.ok 为 false → 抛出 HttpError 且 status/body 正确', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: false, status: 500, text: 'boom', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    let caught: unknown
    try {
      await request('GET', '/x')
    } catch (e) {
      caught = e
    }
    expect(caught).toBeInstanceOf(HttpError)
    const err = caught as HttpError
    expect(err.status).toBe(500)
    expect(err.body).toBe('boom')
  })

  it('status 204 → 返回 undefined', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 204, text: '' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const result = await request('DELETE', '/x')
    expect(result).toBeUndefined()
  })

  it('200 且空文本 → 返回 undefined', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: '' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const result = await request('GET', '/x')
    expect(result).toBeUndefined()
  })

  it('Content-Type 含 application/json → 返回 JSON.parse 的对象', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: '{"a":1,"b":"x"}', contentType: 'application/json' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const result = await request<{ a: number; b: string }>('GET', '/x')
    expect(result).toEqual({ a: 1, b: 'x' })
  })

  it('Content-Type 为 text/plain → 原样返回字符串', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'hello world', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const result = await request<string>('GET', '/x')
    expect(result).toBe('hello world')
  })

  it('Content-Type 头缺失 → 原样返回字符串', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'raw text' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const result = await request<string>('GET', '/x')
    expect(result).toBe('raw text')
  })
})

describe('api', () => {
  beforeEach(() => {
    setTokenProvider(() => '')
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('api.get method 为 GET', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'ok', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await api.get('/x')
    const call = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(call[0]).toBe('/x')
    expect(call[1].method).toBe('GET')
  })

  it('api.post method 为 POST 且 body 透传进 fetch', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: '{}', contentType: 'application/json' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await api.post('/x', { name: 'n' })
    const call = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(call[0]).toBe('/x')
    expect(call[1].method).toBe('POST')
    expect(call[1].body).toBe('{"name":"n"}')
  })

  it('api.put method 为 PUT 且 body 透传进 fetch', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: '{}', contentType: 'application/json' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await api.put('/x', { name: 'n' })
    const call = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(call[0]).toBe('/x')
    expect(call[1].method).toBe('PUT')
    expect(call[1].body).toBe('{"name":"n"}')
  })

  it('api.del method 为 DELETE', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 204, text: '' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await api.del('/x')
    const call = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(call[0]).toBe('/x')
    expect(call[1].method).toBe('DELETE')
  })
})


describe('D-18/D-22 错误文案治理', () => {
  it('D-18：401 纯文本正文只出现一次状态码（服务端前缀被去掉）', () => {
    const err = new HttpError(401, '401: 缺少或错误的访问令牌')
    expect(err.message).toBe('HTTP 401: 缺少或错误的访问令牌')
    expect(err.message.match(/\d{3}/g)?.length).toBe(1)
  })

  it('D-22：JSON 错误体只取 error 字段做主文案，原始报文进 detail', () => {
    const body = '{"error":"请求参数格式不正确：字段 interval 需要整数","detail":"json: cannot unmarshal string into Go struct field .interval of type int"}'
    const err = new HttpError(400, body)
    expect(err.message).toBe('HTTP 400: 请求参数格式不正确：字段 interval 需要整数')
    expect(err.message).not.toContain('cannot unmarshal')
    expect(err.body).toBe(body)
    expect(err.detail).toBe('json: cannot unmarshal string into Go struct field .interval of type int')
  })

  it('D-22：500 的主文案取 error 字段，detail 保留原始信息', () => {
    const err = new HttpError(500, '{"error":"服务端内部错误（请求 ID abc）","detail":"boom: 内部细节"}')
    expect(err.message).toBe('HTTP 500: 服务端内部错误（请求 ID abc）')
    expect(err.detail).toBe('boom: 内部细节')
  })

  it('D-22：非 JSON 长文本被截断到 200 字（详情保留到 2000 字）', () => {
    const long = 'x'.repeat(500)
    const err = new HttpError(500, long)
    expect(err.message).toBe('HTTP 500: ' + 'x'.repeat(200) + '…')
    expect(err.detail).toBe(long)
  })

  it('D-22：短的非 JSON 报文原样展示', () => {
    expect(new HttpError(404, 'not found').message).toBe('HTTP 404: not found')
    expect(new HttpError(500, 'ConvertToMrs: invalid input').message).toBe('HTTP 500: ConvertToMrs: invalid input')
  })

  it('D-22：空 body 没有正文也没有详情', () => {
    const err = new HttpError(401, '')
    expect(err.message).toBe('HTTP 401')
    expect(err.detail).toBe('')
  })

  it('D-22：非法 JSON 的 body 按纯文本处理', () => {
    const err = new HttpError(400, '{bad json')
    expect(err.message).toBe('HTTP 400: {bad json')
    expect(err.detail).toBe('{bad json')
  })

  it('D-22：JSON 体但没有 error 字段时退回纯文本展示', () => {
    const err = new HttpError(400, '{"a":1}')
    expect(err.message).toBe('HTTP 400: {"a":1}')
    expect(err.detail).toBe('{"a":1}')
  })
})

describe('default tokenProvider (fresh module)', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('未调用 setTokenProvider 时默认返回空串 → 无 X-Token', async () => {
    vi.resetModules()
    const mod = await import('./client')
    const fetchMock = vi.fn().mockResolvedValue(
      mockResponse({ ok: true, status: 200, text: 'ok', contentType: 'text/plain' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await mod.request('GET', '/x')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    const headers = init.headers as Record<string, string>
    expect(headers['X-Token']).toBeUndefined()
  })
})

describe('request hardening (Task 6)', () => {
  beforeEach(() => {
    setTokenProvider(() => '')
    setUnauthorizedHandler(() => {})
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('超时触发中文 TimeoutError 并中止 fetch signal', async () => {
    vi.useFakeTimers()
    let capturedSignal: AbortSignal | undefined
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((_url: string, init: RequestInit) => {
        capturedSignal = init.signal ?? undefined
        return new Promise((_resolve, reject) => {
          init.signal?.addEventListener('abort', () => {
            const abortErr = new Error('aborted')
            abortErr.name = 'AbortError'
            reject(abortErr)
          })
        })
      }),
    )

    const p = request('GET', '/slow', { timeoutMs: 30000 })
    const assertion = expect(p).rejects.toMatchObject({
      name: 'TimeoutError',
      message: '请求超时（30s），请重试',
    })
    await vi.advanceTimersByTimeAsync(30000)
    await assertion
    expect(capturedSignal?.aborted).toBe(true)
  })

  it('外部 signal 取消时保留 AbortError，不误报为超时', async () => {
    const ext = new AbortController()
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((_url: string, init: RequestInit) => {
        return new Promise((_resolve, reject) => {
          init.signal?.addEventListener('abort', () => {
            const abortErr = new Error('user cancelled')
            abortErr.name = 'AbortError'
            reject(abortErr)
          })
        })
      }),
    )

    const p = request('GET', '/cancel', { signal: ext.signal, timeoutMs: 5000 })
    ext.abort()
    await expect(p).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('网络错误 TypeError 翻译为中文提示', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    await expect(request('GET', '/offline')).rejects.toThrow('网络连接失败，请检查服务是否在线')
  })

  it('Content-Type 为 application/json 但响应非合法 JSON 时抛出 HttpError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        mockResponse({ ok: true, status: 200, text: '{not-json', contentType: 'application/json' }),
      ),
    )
    await expect(request('GET', '/bad-json')).rejects.toMatchObject({
      name: 'HttpError',
      status: 200,
      message: 'HTTP 200: 响应格式错误（非合法 JSON）',
    })
  })

  it('错误响应从 X-Request-ID 头提取 requestId，detail 为空时并入 detail', async () => {
    const headers = new Headers()
    headers.set('X-Request-ID', 'req-hdr-123')
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: false,
        status: 502,
        statusText: '',
        headers,
        text: async () => '',
      } as unknown as Response),
    )
    let caught: unknown
    try {
      await request('GET', '/err')
    } catch (e) {
      caught = e
    }
    expect(caught).toBeInstanceOf(HttpError)
    const err = caught as HttpError
    expect(err.requestId).toBe('req-hdr-123')
    expect(err.detail).toBe('请求 ID: req-hdr-123')
  })

  it('JSON 错误体含 request_id 且无 header 时也可提取到 HttpError.requestId', () => {
    const err = new HttpError(500, '{"error":"boom","request_id":"req-body-9"}')
    expect(err.requestId).toBe('req-body-9')
    expect(err.detail).toBe('{"error":"boom","request_id":"req-body-9"}')
  })

  it('api.blob 支持 X-Token、Blob 返回、401 回调、超时、取消、网络错误与透传', async () => {
    const unauth = vi.fn()
    setTokenProvider(() => 'tok-blob')
    setUnauthorizedHandler(unauth)
    const blob = new Blob(['sqlite-bytes'])
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      headers: new Headers(),
      blob: async () => blob,
    })
    vi.stubGlobal('fetch', fetchMock)
    const got = await api.blob('/api/backup')
    expect(got).toBe(blob)
    expect((fetchMock.mock.calls[0][1].headers as Record<string, string>)['X-Token']).toBe('tok-blob')

    // 401
    fetchMock.mockResolvedValueOnce({ ok: false, status: 401, headers: new Headers(), text: async () => 'unauth' })
    await expect(api.blob('/api/backup')).rejects.toMatchObject({ status: 401 })
    expect(unauth).toHaveBeenCalledTimes(1)

    // 网络错误 & 普通错误透传
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(api.blob('/api/backup')).rejects.toThrow('网络连接失败')
    fetchMock.mockRejectedValueOnce(new Error('raw-blob-err'))
    await expect(api.blob('/api/backup')).rejects.toThrow('raw-blob-err')

    // 外部 signal 取消
    const ext = new AbortController()
    ext.abort(new Error('stop'))
    fetchMock.mockRejectedValueOnce(Object.assign(new Error('aborted'), { name: 'AbortError' }))
    await expect(api.blob('/api/backup', { signal: ext.signal })).rejects.toMatchObject({ name: 'AbortError' })

    // 非 Error 的 Abort 拒绝
    const ext2 = new AbortController()
    ext2.abort()
    fetchMock.mockRejectedValueOnce('cancelled')
    await expect(api.blob('/api/backup', { signal: ext2.signal })).rejects.toMatchObject({ name: 'AbortError' })

    // 超时
    vi.useFakeTimers()
    fetchMock.mockImplementationOnce((_u: string, init: RequestInit) => new Promise((_res, rej) => {
      init.signal?.addEventListener('abort', () => rej(Object.assign(new Error('aborted'), { name: 'AbortError' })))
    }))
    const bp = api.blob('/api/backup', { timeoutMs: 100 })
    const bAssert = expect(bp).rejects.toMatchObject({ name: 'TimeoutError' })
    await vi.advanceTimersByTimeAsync(100)
    await bAssert
  })

  it('api.upload 支持 X-Token、空响应、非法 JSON、401、超时、取消、网络错误与透传', async () => {
    const unauth = vi.fn()
    setTokenProvider(() => 'tok-up')
    setUnauthorizedHandler(unauth)
    const fd = new FormData()
    fd.append('file', new Blob(['abc']), 'snap.db')
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      headers: new Headers(),
      text: async () => '{"ok":true}',
    })
    vi.stubGlobal('fetch', fetchMock)
    expect(await api.upload('/api/backup/verify', fd)).toEqual({ ok: true })
    expect((fetchMock.mock.calls[0][1].headers as Record<string, string>)['X-Token']).toBe('tok-up')

    // 空响应
    fetchMock.mockResolvedValueOnce({ ok: true, status: 200, headers: new Headers(), text: async () => '' })
    expect(await api.upload('/api/backup/verify', fd)).toBeUndefined()

    // 非法 JSON
    fetchMock.mockResolvedValueOnce({ ok: true, status: 200, headers: new Headers(), text: async () => '{bad' })
    await expect(api.upload('/api/backup/verify', fd)).rejects.toMatchObject({ status: 200 })

    // 401
    fetchMock.mockResolvedValueOnce({ ok: false, status: 401, headers: new Headers(), text: async () => 'no' })
    await expect(api.upload('/api/backup/verify', fd)).rejects.toMatchObject({ status: 401 })
    expect(unauth).toHaveBeenCalledTimes(1)

    // 网络错误 & 普通错误透传
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(api.upload('/api/backup/verify', fd)).rejects.toThrow('网络连接失败')
    fetchMock.mockRejectedValueOnce(new Error('raw-up-err'))
    await expect(api.upload('/api/backup/verify', fd)).rejects.toThrow('raw-up-err')

    // 外部 signal 取消（Error 与非 Error）
    const ext = new AbortController()
    ext.abort()
    fetchMock.mockRejectedValueOnce(Object.assign(new Error('aborted'), { name: 'AbortError' }))
    await expect(api.upload('/api/backup/verify', fd, { signal: ext.signal })).rejects.toMatchObject({ name: 'AbortError' })
    const ext2 = new AbortController()
    ext2.abort()
    fetchMock.mockRejectedValueOnce('cancelled')
    await expect(api.upload('/api/backup/verify', fd, { signal: ext2.signal })).rejects.toMatchObject({ name: 'AbortError' })

    // 超时
    vi.useFakeTimers()
    fetchMock.mockImplementationOnce((_u: string, init: RequestInit) => new Promise((_res, rej) => {
      init.signal?.addEventListener('abort', () => rej(Object.assign(new Error('aborted'), { name: 'AbortError' })))
    }))
    const up = api.upload('/api/backup/verify', fd, { timeoutMs: 100 })
    const uAssert = expect(up).rejects.toMatchObject({ name: 'TimeoutError' })
    await vi.advanceTimersByTimeAsync(100)
    await uAssert
  })

  it('request 覆盖无 headers.get、Failed to fetch 非 TypeError、非 Error Abort 与未知错误透传', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 500,
      headers: undefined,
      text: async () => 'err',
    })
    vi.stubGlobal('fetch', fetchMock)
    await expect(request('GET', '/no-hdr')).rejects.toMatchObject({ status: 500, requestId: undefined })

    fetchMock.mockRejectedValueOnce(new Error('Failed to fetch'))
    await expect(request('GET', '/net-msg')).rejects.toThrow('网络连接失败')

    const ext = new AbortController()
    ext.abort()
    fetchMock.mockRejectedValueOnce('plain-abort')
    await expect(request('GET', '/plain-abort', { signal: ext.signal })).rejects.toMatchObject({ name: 'AbortError' })

    fetchMock.mockRejectedValueOnce(new Error('other-boom'))
    await expect(request('GET', '/other-boom')).rejects.toThrow('other-boom')
  })
})
