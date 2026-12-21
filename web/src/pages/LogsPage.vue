<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { endpoints, type LogEntry } from '../api/endpoints'
import { copyText } from '../utils/clipboard'
import { errorMessage } from '../composables/useAsync'
import { notify } from '../composables/useNotify'
import SfPageHead from '../components/ui/SfPageHead.vue'
import SfSwitch from '../components/ui/SfSwitch.vue'
import SfDialog from '../components/ui/SfDialog.vue'
import SfCodeBlock from '../components/ui/SfCodeBlock.vue'
import SfNote from '../components/ui/SfNote.vue'
import { IconRefresh, IconEraser, IconCrosshair, IconTerminal2 } from '@tabler/icons-vue'
import {
  formatBytes,
  formatDuration,
  formatTs,
  kindOf,
  levelOf,
  levelText,
  matchesLog,
  requestMeta,
  serverChanged,
  sortNewest,
  statusTone,
  type KindFilter,
  type LevelFilter,
} from './logsView'

const logs = ref<LogEntry[]>([])
const pendingLogs = ref<LogEntry[]>([])
const counts = ref<{ request: number; program: number } | null>(null)
const keyword = ref('')
const kindFilter = ref<KindFilter>('all')
const levelFilter = ref<LevelFilter>('all')
const autoRefresh = ref(false)
const error = ref('')
const loading = ref(false)
const container = ref<HTMLElement | null>(null)
const detailEntry = ref<LogEntry | null>(null)
const detailOpen = ref(false)
let timer: ReturnType<typeof setInterval> | null = null
let lastId = 0
let serverStartedAt = ''
let inFlight = false
let fetchSeq = 0

const KIND_OPTIONS: { title: string; value: KindFilter }[] = [
  { title: '全部', value: 'all' },
  { title: '请求日志', value: 'request' },
  { title: '程序日志', value: 'program' },
]

const LEVEL_OPTIONS: { title: string; value: LevelFilter }[] = [
  { title: '全部', value: 'all' },
  { title: '错误', value: 'error' },
  { title: '警告', value: 'warn' },
  { title: '信息', value: 'info' },
]

const localCounts = computed(() => {
  let request = 0
  let program = 0
  for (const entry of logs.value) {
    if (kindOf(entry) === 'request') request += 1
    else program += 1
  }
  return { request, program }
})

// 服务端返回的 counts 是保留总数（不受当前列表清空影响）；旧后端没有 counts 时
// 退化为当前已加载条数。
const displayCounts = computed(() => counts.value ?? localCounts.value)

const filteredLogs = computed(() =>
  sortNewest(
    logs.value.filter((entry) =>
      matchesLog(entry, {
        kind: kindFilter.value,
        level: levelFilter.value,
        keyword: keyword.value,
      }),
    ),
  ),
)

function countOf(kind: KindFilter): number {
  if (kind === 'all') return displayCounts.value.request + displayCounts.value.program
  return displayCounts.value[kind]
}

const emptyTitle = computed(() => {
  if (kindFilter.value === 'request') return '暂无请求日志'
  if (kindFilter.value === 'program') return '暂无程序日志'
  return '暂无日志'
})

const emptyDesc = computed(() => {
  if (kindFilter.value === 'request') return '客户端请求 /sub、/subscribe 或控制台 API 后会显示在这里。'
  if (kindFilter.value === 'program') return '机场拉取、订阅重建、规则源更新等后台输出会显示在这里。'
  return '执行转换或请求订阅后，日志会显示在这里。'
})

const detailJson = computed(() =>
  detailEntry.value === null ? '' : JSON.stringify(detailEntry.value, null, 2),
)

function longLine(entry: LogEntry): boolean {
  return entry.line.length > 220 || entry.line.includes('\n')
}

function kindTitle(entry: LogEntry): string {
  return kindOf(entry) === 'request' ? '请求' : '程序'
}

function kindBadgeClass(entry: LogEntry): string {
  return kindOf(entry) === 'request' ? 'sf-badge--info' : 'sf-badge--accent'
}

async function fetchLogs(force = false): Promise<void> {
  if (inFlight && !force) return
  const seq = ++fetchSeq
  inFlight = true
  loading.value = true
  error.value = ''
  if (force) {
    logs.value = []
    pendingLogs.value = []
    lastId = 0
    counts.value = null
  }
  try {
    let res = await endpoints.logs(lastId, { limit: 1000 })
    if (seq !== fetchSeq) return
    // 服务端进程重启后 ID 从 1 重新开始；旧 since 永远拉不到新日志。
    if (serverChanged(serverStartedAt, res.startedAt)) {
      logs.value = []
      pendingLogs.value = []
      lastId = 0
      counts.value = null
      res = await endpoints.logs(0, { limit: 1000 })
      if (seq !== fetchSeq) return
    }
    if (res.startedAt !== undefined) {
      serverStartedAt = res.startedAt
    }
    const newEntries = res.logs ?? []
    const incoming: LogEntry[] = []
    for (const entry of newEntries) {
      if (entry.id <= lastId) continue
      incoming.push(entry)
      lastId = entry.id
    }
    if (incoming.length > 0) {
      const scrolledDown = !force && logs.value.length > 0 && typeof window !== 'undefined' && window.scrollY > 240
      if (scrolledDown) {
        pendingLogs.value.push(...incoming)
      } else {
        logs.value.push(...incoming)
        if (logs.value.length > 1000) {
          logs.value = logs.value.slice(-1000)
        }
      }
    }
    if (res.counts !== undefined) {
      counts.value = res.counts
    }
  } catch (err) {
    if (seq !== fetchSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === fetchSeq) {
      inFlight = false
      loading.value = false
    }
  }
}

function flushPendingLogs(): void {
  if (pendingLogs.value.length === 0) return
  logs.value.push(...pendingLogs.value)
  pendingLogs.value = []
  if (logs.value.length > 1000) {
    logs.value = logs.value.slice(-1000)
  }
  scrollToLatest()
}

function onAutoChange(value: boolean): void {
  autoRefresh.value = value
  if (autoRefresh.value) {
    if (timer === null) {
      timer = setInterval(() => {
        void fetchLogs()
      }, 3000)
    }
  } else if (timer !== null) {
    clearInterval(timer)
    timer = null
  }
}

function clear(): void {
  const maxId = Math.max(lastId, ...logs.value.map((e) => e.id), ...pendingLogs.value.map((e) => e.id))
  logs.value = []
  pendingLogs.value = []
  lastId = maxId
}

function scrollToLatest(): void {
  if (typeof window !== 'undefined' && typeof window.scrollTo === 'function') {
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }
  const latest = container.value?.querySelector('[data-testid="log-row"]')
  if (latest !== null && latest !== undefined && typeof latest.scrollIntoView === 'function') {
    latest.scrollIntoView({ block: 'start' })
  }
}

function openDetail(entry: LogEntry): void {
  detailEntry.value = entry
  detailOpen.value = true
}

function closeDetail(): void {
  detailOpen.value = false
}

async function copyDetail(): Promise<void> {
  if (detailEntry.value === null) return
  const ok = await copyText(detailEntry.value.line)
  notify(ok ? '已复制日志内容' : '复制失败', ok ? 'ok' : 'error')
}

async function copyDetailJson(): Promise<void> {
  if (detailEntry.value === null) return
  const ok = await copyText(detailJson.value)
  notify(ok ? '已复制完整日志 JSON' : '复制失败', ok ? 'ok' : 'error')
}

onMounted(() => {
  void fetchLogs()
})

onUnmounted(() => {
  if (timer !== null) {
    clearInterval(timer)
    timer = null
  }
})
</script>

<template>
  <div>
    <SfPageHead />

    <SfNote class="sf-rise sf-d1" tone="info" style="margin-bottom: 16px">
      请求日志与程序日志分通道保留，各最多 500 条；最新在前。请求日志含状态、耗时、客户端与产物摘要，程序日志含组件与级别。
    </SfNote>

    <section class="sf-panel sf-rise sf-d1">
      <div class="sf-panel__body lg-toolbar" style="padding: 12px 16px">
        <span class="sf-seg" role="group" aria-label="日志分类">
          <button
            v-for="opt in KIND_OPTIONS"
            :key="opt.value"
            type="button"
            class="sf-seg__btn"
            :class="{ 'is-active': kindFilter === opt.value }"
            :data-testid="'log-kind-' + opt.value"
            @click="kindFilter = opt.value"
          >
            {{ opt.title }}
            <span class="lg-count" title="服务端保留总数；清空显示不会删除服务端日志">{{ countOf(opt.value) }}</span>
          </button>
        </span>
        <SfSwitch :model-value="autoRefresh" data-testid="auto-refresh" label="自动刷新（3s）" @update:model-value="onAutoChange" />
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" data-testid="refresh" :disabled="loading" @click="fetchLogs(true)">
          <IconRefresh :size="14" :stroke-width="1.8" :class="{ 'lg-spin': loading }" />
          刷新
        </button>
      </div>

      <div class="sf-panel__body lg-toolbar lg-toolbar--secondary" style="padding: 0 16px 12px">
        <span class="sf-seg" role="group" aria-label="级别筛选">
          <button
            v-for="opt in LEVEL_OPTIONS"
            :key="opt.value"
            type="button"
            class="sf-seg__btn"
            :class="{ 'is-active': levelFilter === opt.value }"
            :data-testid="'log-level-' + opt.value"
            @click="levelFilter = opt.value"
          >{{ opt.title }}</button>
        </span>
        <input v-model="keyword" class="sf-input sf-input--mono lg-search" placeholder="搜索方法、路径、UA、组件、内容…" data-testid="log-filter" />
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--subtle sf-btn--sm" type="button" data-testid="clear" @click="clear">
          <IconEraser :size="14" :stroke-width="1.8" />
          清空显示
        </button>
        <button class="sf-btn sf-btn--subtle sf-btn--sm" type="button" data-testid="scroll-bottom" @click="scrollToLatest">
          <IconCrosshair :size="14" :stroke-width="1.8" />
          回到最新（顶部）
        </button>
      </div>

      <button
        v-if="pendingLogs.length > 0"
        type="button"
        class="lg-pending-bar"
        data-testid="logs-pending-banner"
        @click="flushPendingLogs"
      >
        有 {{ pendingLogs.length }} 条新日志 · 点击查看
      </button>

      <div v-if="error !== ''" class="sf-field__error" style="padding: 0 16px 10px" data-testid="log-error">{{ error }}</div>

      <div v-if="logs.length === 0 && !loading" class="sf-empty" style="border-top: 1px solid var(--sf-border)">
        <div class="sf-empty__icon"><IconTerminal2 :size="30" :stroke-width="1.4" /></div>
        <div class="sf-empty__title">{{ emptyTitle }}</div>
        <p class="sf-empty__desc">{{ emptyDesc }}</p>
      </div>

      <div v-else ref="container" class="lg-list" data-testid="log-container">
        <div v-if="filteredLogs.length === 0 && logs.length > 0" class="lg-nomatch" data-testid="log-filter-empty">
          没有匹配当前筛选条件的日志
        </div>
        <article
          v-for="entry in filteredLogs"
          :key="entry.id"
          data-testid="log-row"
          class="lg-row"
          :class="['lg-row--' + kindOf(entry), 'lg-row--' + levelOf(entry)]"
        >
          <span class="lg-led" :class="'lg-led--' + levelOf(entry)" aria-hidden="true" />
          <div class="lg-main">
            <div class="lg-line1">
              <template v-if="kindOf(entry) === 'request'">
                <span class="sf-badge lg-status" :class="'sf-badge--' + statusTone(entry.status)">{{ entry.status ?? '—' }}</span>
                <span class="lg-method">{{ entry.method }}</span>
                <span class="lg-path sf-mono">{{ entry.path }}</span>
                <span class="lg-dim">{{ formatDuration(entry.durationMs) }}</span>
                <span class="lg-dim">{{ formatBytes(entry.bytes) }}</span>
              </template>
              <template v-else>
                <span class="lg-level" :class="'lg-level--' + levelOf(entry)">{{ levelText(levelOf(entry)) }}</span>
                <span v-if="entry.component !== undefined && entry.component !== ''" class="sf-badge sf-badge--accent">{{ entry.component }}</span>
              </template>
              <span class="lg-time sf-mono">{{ formatTs(entry.ts) }}</span>
            </div>

            <template v-if="kindOf(entry) === 'request'">
              <div class="lg-line2">
                <span v-for="part in requestMeta(entry)" :key="part" class="lg-chip">{{ part }}</span>
                <span
                  v-if="entry.userAgent !== undefined && entry.userAgent !== ''"
                  class="lg-ua"
                  :title="entry.userAgent"
                >{{ entry.userAgent }}</span>
                <button class="sf-btn sf-btn--subtle sf-btn--sm lg-more" type="button" data-testid="log-detail-open" @click="openDetail(entry)">
                  详情
                </button>
              </div>
            </template>
            <template v-else>
              <div class="lg-msg" :class="{ 'lg-msg--clamped': longLine(entry) }">{{ entry.line }}</div>
              <button v-if="longLine(entry)" class="sf-btn sf-btn--subtle sf-btn--sm lg-more" type="button" data-testid="log-detail-open" @click="openDetail(entry)">
                查看完整内容
              </button>
            </template>
          </div>
        </article>
      </div>
    </section>

    <SfDialog :open="detailOpen" label="LOG DETAIL" title="日志详情" wide @close="closeDetail">
      <template v-if="detailEntry !== null">
        <div class="lg-detail-meta">
          <span class="sf-mono">{{ formatTs(detailEntry.ts) }}</span>
          <span class="sf-badge" :class="kindBadgeClass(detailEntry)">{{ kindTitle(detailEntry) }}</span>
          <span class="sf-badge" :class="'sf-badge--' + (levelOf(detailEntry) === 'error' ? 'danger' : levelOf(detailEntry) === 'warn' ? 'warn' : 'info')">
            {{ levelText(levelOf(detailEntry)) }}
          </span>
          <span v-if="detailEntry.component !== undefined && detailEntry.component !== ''" class="sf-badge sf-badge--accent">{{ detailEntry.component }}</span>
        </div>

        <dl v-if="kindOf(detailEntry) === 'request'" class="lg-detail-grid">
          <dt>方法</dt><dd class="sf-mono">{{ detailEntry.method }}</dd>
          <dt>路径</dt><dd class="sf-mono">{{ detailEntry.path }}</dd>
          <dt>状态</dt><dd><span class="sf-badge" :class="'sf-badge--' + statusTone(detailEntry.status)">{{ detailEntry.status ?? '—' }}</span></dd>
          <dt>耗时</dt><dd>{{ formatDuration(detailEntry.durationMs) }}</dd>
          <dt>响应字节</dt><dd>{{ formatBytes(detailEntry.bytes) }}</dd>
          <dt>客户端</dt><dd class="sf-mono">{{ detailEntry.clientIp ?? '—' }}</dd>
          <dt>User-Agent</dt><dd class="lg-detail-ua">{{ detailEntry.userAgent ?? '—' }}</dd>
          <dt>格式</dt><dd>{{ detailEntry.format ?? '—' }}</dd>
          <dt>输入节点数</dt><dd>{{ detailEntry.nodes ?? '—' }}</dd>
          <dt>跳过</dt><dd>{{ detailEntry.skipped ?? '—' }}</dd>
          <dt>请求 ID</dt><dd class="sf-mono">{{ detailEntry.requestId ?? '—' }}</dd>
        </dl>

        <SfCodeBlock :code="detailEntry.line" plain />
      </template>
      <template #foot>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="log-detail-copy" @click="copyDetail">复制摘要</button>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="log-detail-copy-json" @click="copyDetailJson">复制 JSON</button>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="log-detail-close" @click="closeDetail">关闭</button>
      </template>
    </SfDialog>
  </div>
</template>

<style scoped>
.lg-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px 12px;
}

.lg-toolbar--secondary {
  padding-top: 0;
}

.lg-count {
  margin-left: 4px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--sf-surface-dim);
  color: var(--sf-text-faint);
  font: 500 10px/1.6 var(--sf-font-mono);
}

.sf-seg__btn.is-active .lg-count {
  background: var(--sf-accent-dim);
  color: var(--sf-accent);
}

.lg-search {
  max-width: 280px;
  min-width: 190px;
  flex: 1 1 190px;
}

.lg-spin {
  animation: lg-rotate 0.9s linear infinite;
}

@keyframes lg-rotate {
  to {
    transform: rotate(360deg);
  }
}

/* 日志流：随页面自然滚动，消除嵌套双滚动条 */
.lg-list {
  border-top: 1px solid var(--sf-border);
  padding: 6px 0;
}

.lg-pending-bar {
  width: 100%;
  padding: 8px 16px;
  border: 0;
  border-top: 1px solid var(--sf-accent-border);
  background: var(--sf-accent-dim);
  color: var(--sf-accent);
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
  text-align: center;
}

.lg-nomatch {
  padding: 18px 16px;
  font-size: 12.5px;
  color: var(--sf-text-faint);
}

.lg-row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 8px 16px;
  transition: background var(--sf-t-fast) var(--sf-ease);
}

.lg-row:hover {
  background: var(--sf-surface-dim);
}

.lg-row--error {
  background: oklch(from var(--sf-danger) l c h / 0.05);
}

.lg-row--error:hover {
  background: oklch(from var(--sf-danger) l c h / 0.09);
}

.lg-row--request {
  padding-top: 9px;
  padding-bottom: 9px;
}

.lg-led {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex: none;
  margin-top: 6px;
  background: var(--sf-text-faint);
}

.lg-led--error {
  background: var(--sf-danger);
  box-shadow: 0 0 6px oklch(from var(--sf-danger) l c h / 0.6);
}

.lg-led--warn {
  background: var(--sf-warn);
}

.lg-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.lg-line1,
.lg-line2 {
  display: flex;
  align-items: center;
  gap: 6px 8px;
  flex-wrap: wrap;
  min-width: 0;
}

.lg-line1 {
  gap: 8px;
}

.lg-time {
  margin-left: auto;
  font-size: 11px;
  color: var(--sf-text-faint);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.lg-status {
  min-width: 3.1em;
  justify-content: center;
}

.lg-method {
  font: 600 11px/1.6 var(--sf-font-mono);
  letter-spacing: 0.04em;
  color: var(--sf-text);
  white-space: nowrap;
}

.lg-path {
  min-width: 0;
  max-width: 46em;
  font-size: 12.5px;
  color: var(--sf-text-muted);
  overflow-wrap: anywhere;
}

.lg-dim {
  font: 500 11px/1.6 var(--sf-font-mono);
  color: var(--sf-text-faint);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.lg-level {
  font: 600 10.5px/1.5 var(--sf-font-mono);
  letter-spacing: 0.08em;
  white-space: nowrap;
}

.lg-level--error { color: var(--sf-danger); }
.lg-level--warn { color: var(--sf-warn); }
.lg-level--info { color: var(--sf-text-faint); }

.lg-msg {
  flex: 1;
  min-width: 0;
  font-family: var(--sf-font-code);
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--sf-text-muted);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  word-break: break-word;
}

.lg-row--error .lg-msg {
  color: var(--sf-text);
}

.lg-msg--clamped {
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.lg-more {
  flex: none;
  margin-top: 0;
}

.lg-chip {
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 6px;
  border: 1px solid var(--sf-border);
  border-radius: var(--sf-radius-sm);
  background: var(--sf-surface-dim);
  color: var(--sf-text-faint);
  font: 500 10.5px/1 var(--sf-font-mono);
  letter-spacing: 0.02em;
  white-space: nowrap;
}

.lg-ua {
  min-width: 0;
  max-width: 30em;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font: 400 11px/1.6 var(--sf-font-mono);
  color: var(--sf-text-faint);
}

.lg-detail-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 12.5px;
  color: var(--sf-text-muted);
}

.lg-detail-grid {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: 8px 14px;
  margin: 14px 0;
  font-size: 12.5px;
  line-height: 1.6;
}

.lg-detail-grid dt {
  color: var(--sf-text-faint);
}

.lg-detail-grid dd {
  margin: 0;
  min-width: 0;
  overflow-wrap: anywhere;
}

.lg-detail-ua {
  font-family: var(--sf-font-mono);
  color: var(--sf-text-muted);
}

@media (max-width: 640px) {
  .lg-toolbar {
    gap: 8px;
  }

  .lg-search {
    max-width: none;
    flex-basis: 100%;
  }

  .lg-time {
    margin-left: 0;
  }

  .lg-path {
    max-width: 100%;
  }

  .lg-ua {
    max-width: 100%;
  }
}
</style>
