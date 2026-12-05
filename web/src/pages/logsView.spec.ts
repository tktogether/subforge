import { describe, it, expect } from 'vitest'
import type { LogEntry } from '../api/endpoints'
import {
  formatBytes,
  formatDuration,
  formatTs,
  kindOf,
  levelOf,
  levelText,
  matchesLog,
  requestMeta,
  searchText,
  serverChanged,
  sortNewest,
  statusTone,
} from './logsView'

function entry(partial: Partial<LogEntry>): LogEntry {
  return {
    id: 1,
    ts: '2026-12-05T08:00:00Z',
    kind: 'program',
    level: 'info',
    line: 'hello',
    ...partial,
  }
}

describe('levelOf', () => {
  it('使用后端显式级别', () => {
    expect(levelOf(entry({ level: 'error' }))).toBe('error')
    expect(levelOf(entry({ level: 'warn' }))).toBe('warn')
    expect(levelOf(entry({ level: 'info' }))).toBe('info')
  })

  it('兼容旧后端按文本推断', () => {
    expect(levelOf(entry({ level: undefined, line: 'panic: boom' }))).toBe('error')
    expect(levelOf(entry({ level: undefined, line: 'FATAL error' }))).toBe('error')
    expect(levelOf(entry({ level: undefined, line: '错误：保存失败' }))).toBe('error')
    expect(levelOf(entry({ level: undefined, line: 'warning: slow' }))).toBe('warn')
    expect(levelOf(entry({ level: undefined, line: '部分来源失败' }))).toBe('warn')
    expect(levelOf(entry({ level: undefined, line: 'all good' }))).toBe('info')
  })
})

describe('kindOf', () => {
  it('识别请求/程序日志', () => {
    expect(kindOf(entry({ kind: 'request' }))).toBe('request')
    expect(kindOf(entry({ kind: 'program' }))).toBe('program')
    expect(kindOf(entry({ kind: undefined, line: 'hello' }))).toBe('program')
    expect(kindOf(entry({ kind: undefined, line: 'GET /sub -> 200 (1ms)' }))).toBe('request')
    expect(kindOf(entry({ kind: 'weird' as never }))).toBe('program')
  })
})

describe('searchText 与 matchesLog', () => {
  const req = entry({
    kind: 'request',
    level: 'warn',
    line: 'GET /sub -> 404',
    method: 'GET',
    path: '/sub',
    clientIp: '10.0.0.2',
    userAgent: 'v2rayNG/1.9.16',
    requestId: 'rid-1',
    component: '',
    format: 'clash.meta',
  })

  it('拼出可搜索字段并忽略空值', () => {
    const text = searchText(req)
    expect(text).toContain('get')
    expect(text).toContain('/sub')
    expect(text).toContain('10.0.0.2')
    expect(text).toContain('v2rayng/1.9.16')
    expect(text).toContain('rid-1')
    expect(text).not.toContain('undefined')
  })

  it('按分类、级别与关键字匹配', () => {
    expect(matchesLog(req, { kind: 'all', level: 'all', keyword: '' })).toBe(true)
    expect(matchesLog(req, { kind: 'request', level: 'all', keyword: '' })).toBe(true)
    expect(matchesLog(req, { kind: 'program', level: 'all', keyword: '' })).toBe(false)
    expect(matchesLog(req, { kind: 'all', level: 'warn', keyword: '' })).toBe(true)
    expect(matchesLog(req, { kind: 'all', level: 'error', keyword: '' })).toBe(false)
    expect(matchesLog(req, { kind: 'all', level: 'all', keyword: 'V2RAYNG' })).toBe(true)
    expect(matchesLog(req, { kind: 'all', level: 'all', keyword: 'nope' })).toBe(false)
  })
})

describe('serverChanged', () => {
  it('仅在前后都非空且不同时判定重启', () => {
    expect(serverChanged('', 'a')).toBe(false)
    expect(serverChanged('a', undefined)).toBe(false)
    expect(serverChanged('a', '')).toBe(false)
    expect(serverChanged('a', 'a')).toBe(false)
    expect(serverChanged('a', 'b')).toBe(true)
  })
})

describe('sortNewest', () => {
  it('按 ID 倒序且不修改入参', () => {
    const input = [entry({ id: 1 }), entry({ id: 3 }), entry({ id: 2 })]
    const out = sortNewest(input)
    expect(out.map((e) => e.id)).toEqual([3, 2, 1])
    expect(input.map((e) => e.id)).toEqual([1, 3, 2])
  })
})

describe('格式化函数', () => {
  it('levelText', () => {
    expect(levelText('error')).toBe('错误')
    expect(levelText('warn')).toBe('警告')
    expect(levelText('info')).toBe('信息')
  })

  it('formatTs 处理非法与合法时间', () => {
    expect(formatTs('not-a-date')).toBe('not-a-date')
    expect(formatTs('2026-12-05T08:00:00Z')).not.toBe('')
  })

  it('formatDuration 覆盖各量级', () => {
    expect(formatDuration(undefined)).toBe('—')
    expect(formatDuration(0)).toBe('—')
    expect(formatDuration(-1)).toBe('—')
    expect(formatDuration(Number.NaN)).toBe('—')
    expect(formatDuration(0.3)).toBe('300µs')
    expect(formatDuration(2.44)).toBe('2.4ms')
    expect(formatDuration(240)).toBe('240ms')
    expect(formatDuration(999.4)).toBe('999ms')
    expect(formatDuration(999.6)).toBe('1.00s')
    expect(formatDuration(1240)).toBe('1.24s')
  })

  it('formatBytes 覆盖各量级', () => {
    expect(formatBytes(undefined)).toBe('0 B')
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(-5)).toBe('0 B')
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(2048)).toBe('2.0 KB')
    expect(formatBytes(1048575)).toBe('1.00 MB')
    expect(formatBytes(3 * 1024 * 1024)).toBe('3.00 MB')
  })

  it('statusTone 覆盖状态段', () => {
    expect(statusTone(undefined)).toBe('info')
    expect(statusTone(0)).toBe('info')
    expect(statusTone(500)).toBe('danger')
    expect(statusTone(404)).toBe('warn')
    expect(statusTone(302)).toBe('info')
    expect(statusTone(200)).toBe('ok')
  })
})

describe('requestMeta', () => {
  it('空字段自动省略', () => {
    expect(requestMeta(entry({}))).toEqual([])
  })

  it('按顺序生成次级信息', () => {
    const meta = requestMeta(
      entry({
        clientIp: '10.0.0.2',
        format: 'clash.meta',
        nodes: 12,
        skipped: 3,
        requestId: 'rid-1',
      }),
    )
    expect(meta).toEqual(['10.0.0.2', 'clash.meta', '输入 12 节点', '跳过 3', 'rid rid-1'])
  })

  it('零值与缺省不产生条目', () => {
    const meta = requestMeta(entry({ clientIp: '', format: '', nodes: 0, skipped: 0, requestId: '' }))
    expect(meta).toEqual([])
  })
})
