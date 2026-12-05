// 日志页的纯展示逻辑：分类/级别/关键字过滤、时间与单位格式化。
// 与 Vue 组件分离，便于单测覆盖筛选边界，也避免把格式化逻辑散在模板里。
import type { LogEntry, LogKind, LogLevel } from '../api/endpoints'

export type KindFilter = 'all' | LogKind
export type LevelFilter = 'all' | LogLevel

export interface LogFilter {
  kind: KindFilter
  level: LevelFilter
  keyword: string
}

export function levelOf(entry: LogEntry): LogLevel {
  if (entry.level === 'error' || entry.level === 'warn' || entry.level === 'info') {
    return entry.level
  }
  // 兼容旧后端：没有 level 字段时按文本粗分（含中文关键词）。
  const lower = entry.line.toLowerCase()
  if (lower.includes('error') || lower.includes('panic') || lower.includes('fatal') || lower.includes('错误')) {
    return 'error'
  }
  if (lower.includes('warn') || lower.includes('警告') || lower.includes('失败')) return 'warn'
  return 'info'
}

export function kindOf(entry: LogEntry): LogKind {
  if (entry.kind === 'request') return 'request'
  if (entry.kind === 'program') return 'program'
  // 兼容旧后端：请求摘要形如 "GET /sub -> 200 (...)"。
  return /^[A-Z]+ \S+ -> \d{3}/.test(entry.line) ? 'request' : 'program'
}

export function searchText(entry: LogEntry): string {
  return [
    entry.line,
    entry.method,
    entry.path,
    entry.clientIp,
    entry.userAgent,
    entry.requestId,
    entry.component,
    entry.format,
  ]
    .filter((part): part is string => typeof part === 'string' && part !== '')
    .join(' ')
    .toLowerCase()
}

export function matchesLog(entry: LogEntry, filter: LogFilter): boolean {
  if (filter.kind !== 'all' && kindOf(entry) !== filter.kind) {
    return false
  }
  if (filter.level !== 'all' && levelOf(entry) !== filter.level) {
    return false
  }
  const kw = filter.keyword.trim().toLowerCase()
  if (kw === '') return true
  return searchText(entry).includes(kw)
}

// sortNewest 返回新数组，最新（ID 最大）在前；不修改入参。
export function sortNewest(entries: LogEntry[]): LogEntry[] {
  return entries.slice().sort((a, b) => b.id - a.id)
}

// serverChanged 判断服务端是否重启：启动时间变化后旧 since 游标永远拉不到新日志。
export function serverChanged(previous: string, next: string | undefined): boolean {
  return previous !== '' && next !== undefined && next !== '' && previous !== next
}

export function levelText(level: LogLevel): string {
  if (level === 'error') return '错误'
  if (level === 'warn') return '警告'
  return '信息'
}

export function formatTs(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

export function formatDuration(ms: number | undefined): string {
  if (ms === undefined || !Number.isFinite(ms) || ms <= 0) return '—'
  if (ms < 1) return `${Math.round(ms * 1000)}µs`
  const rounded = Math.round(ms)
  if (rounded < 1000) return `${ms < 10 ? ms.toFixed(1) : rounded}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

export function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  const kb = bytes / 1024
  if (Math.round(kb * 10) / 10 < 1024) return `${kb.toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

// statusTone 映射到项目现有的徽标色调：2xx/3xx 正常，4xx 警告，5xx 错误。
export function statusTone(status: number | undefined): 'ok' | 'warn' | 'danger' | 'info' {
  if (status === undefined || status === 0) return 'info'
  if (status >= 500) return 'danger'
  if (status >= 400) return 'warn'
  if (status >= 300) return 'info'
  return 'ok'
}

// requestMeta 生成请求行的次级信息，空字段自动省略。
export function requestMeta(entry: LogEntry): string[] {
  const parts: string[] = []
  if (entry.clientIp) parts.push(entry.clientIp)
  if (entry.format) parts.push(entry.format)
  if (entry.nodes !== undefined && entry.nodes > 0) parts.push(`输入 ${entry.nodes} 节点`)
  if (entry.skipped !== undefined && entry.skipped > 0) parts.push(`跳过 ${entry.skipped}`)
  if (entry.requestId) parts.push(`rid ${entry.requestId}`)
  return parts
}
