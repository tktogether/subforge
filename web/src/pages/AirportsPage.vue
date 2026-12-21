<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  endpoints,
  type Airport,
  type AirportInput,
  type ImportRulesOutcome,
  type ImportRulesResult,
  type SubscheckResult,
  type NodePreviewResult,
  type TrafficRefreshResult,
} from '../api/endpoints'
import { errorMessage } from '../composables/useAsync'
import { notify } from '../composables/useNotify'
import { confirmAction } from '../composables/useConfirm'
import { fieldHelp } from '../content/help'
import SfPageHead from '../components/ui/SfPageHead.vue'
import SfField from '../components/ui/SfField.vue'
import SfSwitch from '../components/ui/SfSwitch.vue'
import SfDialog from '../components/ui/SfDialog.vue'
import SfNote from '../components/ui/SfNote.vue'
import SfEmpty from '../components/ui/SfEmpty.vue'
import SfPagination from '../components/ui/SfPagination.vue'
import SfNodePreview from '../components/ui/SfNodePreview.vue'
import { formatBytes, formatDuration, formatExpire } from '../format'
import {
  IconPlus,
  IconRefresh,
  IconPencil,
  IconTrash,
  IconActivity,
  IconFileImport,
  IconRadar,
  IconInbox,
  IconAlertTriangle,
  IconX,
} from '@tabler/icons-vue'

type AirportRow = Airport & {
  upload: number
  download: number
  total: number
  expire: number
  node_count: number
  traffic_at: number
  traffic_err: string
}

const nameHelp = fieldHelp('airport.name')
const urlHelp = fieldHelp('airport.subscription_url')
const remarksHelp = fieldHelp('airport.remarks')
const failurePolicyHelp = fieldHelp('airport.failure_policy')
const outboundHelp = fieldHelp('airport.outbound_node')

const failurePolicyItems = [
  { title: '忽略该来源，继续生成订阅', value: 'ignore' },
  { title: '整份订阅报错，客户端保留旧配置', value: 'error' },
]

const selfNodeOptions = ref<{ title: string; value: string }[]>([])
const optionsWarnings = ref<string[]>([])
function addOptionsWarning(msg: string): void {
  if (!optionsWarnings.value.includes(msg)) optionsWarnings.value.push(msg)
}
const outboundItems = computed(() => {
  const items = [
    { title: '跟随默认出网节点', value: '' },
    { title: '强制直连', value: 'direct' },
    ...selfNodeOptions.value,
  ]
  const current = draft.value.outbound_node ?? ''
  if (current !== '' && current !== 'direct' && !items.some((i) => i.value === current)) {
    items.push({ title: `节点 ${current}（不存在）`, value: current })
  }
  return items
})
const selfNodeNames = computed(() => new Map(selfNodeOptions.value.map((o) => [o.value, o.title])))
function outboundLabel(value: string): string {
  if (value === 'direct') return '直连'
  return selfNodeNames.value.get(value) ?? `节点 ${value}`
}

async function loadSelfNodeOptions(): Promise<void> {
  try {
    const list = await endpoints.listSelfNodes()
    selfNodeOptions.value = list.map((n) => ({
      title: (n.name || `节点 ${n.id}`) + (n.enabled ? '' : '（已停用）'),
      value: String(n.id),
    }))
  } catch (err) {
    selfNodeOptions.value = []
    optionsWarnings.value = optionsWarnings.value.filter((w) => !w.startsWith('出网节点列表加载失败'))
    addOptionsWarning('出网节点列表加载失败：' + errorMessage(err))
  }
}

const loading = ref(false)
const error = ref('')
const rows = ref<AirportRow[]>([])

const dialog = ref(false)
const editing = ref<AirportRow | null>(null)
const draft = ref<AirportInput>({ name: '', subscription_url: '', remarks: '', enabled: true, pipeline: '', failure_policy: 'ignore', outbound_node: '' })
const draftSnapshot = ref('')
const saving = ref(false)
const dialogError = ref('')

const isDirty = computed(() => JSON.stringify(draft.value) !== draftSnapshot.value)

const pipelineOptions = ref<{ title: string; value: string }[]>([])
const previewOpen = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
const previewResult = ref<NodePreviewResult | null>(null)
let previewSeq = 0

async function previewProcess(): Promise<void> {
  if (editing.value === null) return
  const seq = ++previewSeq
  previewOpen.value = true
  previewLoading.value = true
  previewError.value = ''
  previewResult.value = null
  try {
    const res = await endpoints.previewAirportProcess(editing.value.id, draft.value.pipeline ?? '')
    if (seq !== previewSeq) return
    previewResult.value = res
  } catch (err) {
    if (seq !== previewSeq) return
    previewError.value = errorMessage(err)
  } finally {
    if (seq === previewSeq) {
      previewLoading.value = false
    }
  }
}
const pipelineItems = computed(() => {
  const items = [...pipelineOptions.value]
  const current = draft.value.pipeline ?? ''
  if (current !== '' && !items.some((i) => i.value === current)) {
    items.unshift({ title: current, value: current })
  }
  return items
})

async function loadPipelineOptions(): Promise<void> {
  try {
    const list = await endpoints.pipelines('')
    pipelineOptions.value = list.filter((p) => p.enabled).map((p) => ({ title: p.name, value: p.name }))
  } catch (err) {
    pipelineOptions.value = []
    optionsWarnings.value = optionsWarnings.value.filter((w) => !w.startsWith('管线列表加载失败'))
    addOptionsWarning('管线列表加载失败：' + errorMessage(err))
  }
}

const page = ref(1)
const itemsPerPage = ref(10)
const pageCount = computed(() => Math.max(1, Math.ceil(rows.value.length / itemsPerPage.value)))
watch([rows, itemsPerPage], () => {
  page.value = Math.min(page.value, pageCount.value)
})
const pagedRows = computed(() => {
  const start = (page.value - 1) * itemsPerPage.value
  return rows.value.slice(start, start + itemsPerPage.value)
})

function onPageOffset(nextOffset: number): void {
  page.value = Math.floor(nextOffset / itemsPerPage.value) + 1
}

function setPageSize(next: number): void {
  itemsPerPage.value = next
  page.value = 1
}

const toggling = ref<number | null>(null)

async function toggleEnabled(row: AirportRow, value: boolean): Promise<void> {
  toggling.value = row.id
  try {
    await endpoints.updateAirport(row.id, { enabled: value })
    row.enabled = value
    notify(value ? '已启用 ' + row.name : '已停用 ' + row.name)
  } catch (err) {
    notify(errorMessage(err), 'error')
  } finally {
    toggling.value = null
  }
}

const refreshing = ref(false)
const refreshingId = ref<number | null>(null)
const syncWithRules = ref(true)
const refreshSummary = ref<{ ok: number; fail: number } | null>(null)
const imports = ref<ImportRulesOutcome[]>([])
const refreshError = ref('')
const refreshResults = ref<TrafficRefreshResult[]>([])

const checking = ref(false)
const checkingId = ref<number | null>(null)
const checkResults = ref<SubscheckResult[]>([])
const checkError = ref('')
const checkAt = ref('')
const checkSummary = computed(() => {
  const total = checkResults.value.length
  const ok = checkResults.value.filter((r) => r.ok).length
  return { ok, fail: total - ok, total }
})

function dismissRefreshFeedback(): void {
  refreshSummary.value = null
  refreshError.value = ''
  refreshResults.value = []
  imports.value = []
}

function dismissCheckFeedback(): void {
  checkError.value = ''
  checkResults.value = []
  checkAt.value = ''
}

let loadSeq = 0
async function load(): Promise<void> {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const data = (await endpoints.listAirports()) as AirportRow[]
    if (seq !== loadSeq) return
    rows.value = data
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

function blank(): AirportInput {
  return { name: '', subscription_url: '', remarks: '', enabled: true, pipeline: '', failure_policy: 'ignore', outbound_node: '' }
}

function openCreate(): void {
  draft.value = blank()
  draftSnapshot.value = JSON.stringify(draft.value)
  editing.value = null
  dialogError.value = ''
  optionsWarnings.value = []
  void loadPipelineOptions()
  void loadSelfNodeOptions()
  dialog.value = true
}

function openEdit(row: AirportRow): void {
  draft.value = {
    name: row.name,
    subscription_url: row.subscription_url,
    remarks: row.remarks,
    enabled: row.enabled,
    pipeline: row.pipeline ?? '',
    failure_policy: row.failure_policy ?? 'ignore',
    outbound_node: row.outbound_node ?? '',
  }
  draftSnapshot.value = JSON.stringify(draft.value)
  editing.value = row
  dialogError.value = ''
  optionsWarnings.value = []
  void loadPipelineOptions()
  void loadSelfNodeOptions()
  dialog.value = true
}

async function submit(): Promise<void> {
  if (saving.value) return
  saving.value = true
  dialogError.value = ''
  const isCreate = editing.value === null
  try {
    if (isCreate) {
      await endpoints.createAirport(draft.value)
    } else {
      await endpoints.updateAirport(editing.value!.id, draft.value)
    }
    draftSnapshot.value = JSON.stringify(draft.value)
    dialog.value = false
    notify(isCreate ? '已新增' : '已更新')
    await load()
  } catch (err) {
    dialogError.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function askDelete(row: AirportRow): Promise<void> {
  const ok = await confirmAction({
    title: '确认删除机场「' + row.name + '」？',
    body: '删除机场会把它从所有方案的规则源绑定里解绑；规则源作为历史快照保留在「规则源」页，可稍后删除。已创建的规则/分组不会自动删除。',
    confirmText: '删除',
    danger: true,
  })
  if (!ok) {
    return
  }
  try {
    await endpoints.deleteAirport(row.id)
    notify('已删除')
    await load()
  } catch (err) {
    notify(errorMessage(err), 'error')
  }
}

async function refreshOne(row: AirportRow): Promise<void> {
  if (refreshingId.value !== null || refreshing.value) return
  refreshingId.value = row.id
  refreshError.value = ''
  try {
    const r = await endpoints.refreshAirport(row.id, syncWithRules.value)
    refreshSummary.value = { ok: r.result.ok ? 1 : 0, fail: r.result.ok ? 0 : 1 }
    refreshResults.value = [r.result]
    imports.value = r.import ? [r.import] : []
    notify(
      r.result.ok ? `已同步 ${row.name}（${r.result.node_count} 节点）` : r.result.err,
      r.result.ok ? 'ok' : 'error',
    )
    await load()
  } catch (err) {
    refreshError.value = errorMessage(err)
    notify(errorMessage(err), 'error')
  } finally {
    refreshingId.value = null
  }
}

// 导入规则弹窗（契约 v2 §6.4）：规则与分组已是全局库，导入时不再选方案；
// 导入的规则来源固定为 airport:<机场名>，只保留「自动创建缺失的目标分组」。
const importDialog = ref(false)
const importTarget = ref<AirportRow | null>(null)
const importCreateGroups = ref(true)
const importingRules = ref(false)
const importError = ref('')
const manualImport = ref<{ name: string; result: ImportRulesResult } | null>(null)

function openImportDialog(row: AirportRow): void {
  importTarget.value = row
  importCreateGroups.value = true
  importError.value = ''
  importDialog.value = true
}

async function confirmImportRules(): Promise<void> {
  const row = importTarget.value
  if (row === null || importingRules.value) {
    return
  }
  importingRules.value = true
  importError.value = ''
  try {
    const r = await endpoints.importAirportRules(row.id, {
      create_groups: importCreateGroups.value,
    })
    let text = (r.rule_source_rules ?? 0) > 0
      ? '规则源已更新：' + r.rule_source_rules + ' 条'
      : '未发现可保存的规则'
    if (r.groups_created !== undefined && r.groups_created > 0) {
      text += '，新建分组 ' + r.groups_created
    }
    if (r.warnings && r.warnings.length > 0) {
      text += '（告警：' + r.warnings[0] + '）'
    }
    manualImport.value = { name: row.name, result: r }
    importDialog.value = false
    notify(text, 'ok')
    await load()
  } catch (err) {
    importError.value = errorMessage(err)
  } finally {
    importingRules.value = false
  }
}

async function checkOne(row: AirportRow): Promise<void> {
  if (checking.value || checkingId.value !== null) return
  checkingId.value = row.id
  try {
    await runCheck([row.id])
  } finally {
    checkingId.value = null
  }
}

async function checkAll(): Promise<void> {
  if (checking.value || checkingId.value !== null) return
  await runCheck(undefined)
}

async function runCheck(ids?: number[]): Promise<void> {
  checking.value = true
  checkError.value = ''
  try {
    const r = await endpoints.checkAirports(ids)
    checkResults.value = r.results
    checkAt.value = r.at ?? ''
  } catch (err) {
    checkError.value = errorMessage(err)
  } finally {
    checking.value = false
  }
}

async function refreshAll(): Promise<void> {
  if (refreshing.value || refreshingId.value !== null) return
  refreshing.value = true
  refreshError.value = ''
  try {
    const r = await endpoints.refreshAllAirports(syncWithRules.value)
    refreshSummary.value = { ok: r.ok, fail: r.fail }
    imports.value = r.imports ?? []
    refreshResults.value = r.results ?? []
    notify(`同步完成：成功 ${r.ok}，失败 ${r.fail}`, r.fail > 0 ? 'error' : 'ok')
    await load()
  } catch (err) {
    refreshError.value = errorMessage(err)
  } finally {
    refreshing.value = false
  }
}

function trafficText(row: AirportRow): string {
  if (row.total <= 0) {
    return '未知'
  }
  return formatBytes(row.upload + row.download) + ' / ' + formatBytes(row.total)
}

function expireText(row: AirportRow): string {
  if (row.expire <= 0) {
    return '未知'
  }
  return formatExpire(row.expire)
}

function trafficPercent(row: AirportRow): number {
  if (row.total <= 0) {
    return 0
  }
  return Math.min(100, ((row.upload + row.download) / row.total) * 100)
}

function formatCheckAt(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString('zh-CN', { hour12: false })
}

function relativeTime(ts: number): string {
  const diffMs = Date.now() - ts * 1000
  const minutes = Math.max(0, Math.floor(diffMs / 60000))
  if (minutes < 60) {
    return minutes + ' 分钟'
  }
  const hours = Math.floor(minutes / 60)
  if (hours < 24) {
    return hours + ' 小时'
  }
  return Math.floor(hours / 24) + ' 天'
}

const hasRefreshFeedback = computed(
  () => refreshSummary.value !== null || refreshError.value !== '' || refreshResults.value.length > 0 || imports.value.length > 0,
)

onMounted(() => {
  void load()
  void loadPipelineOptions()
  void loadSelfNodeOptions()
  void restoreLastCheck()
})

async function restoreLastCheck(): Promise<void> {
  try {
    const r = await endpoints.lastAirportCheck()
    checkResults.value = r.results
    checkAt.value = r.at ?? ''
  } catch (err) {
    checkError.value = '恢复上次检测结果失败：' + errorMessage(err)
  }
}
</script>

<template>
  <div>
    <SfPageHead>
      <template #actions>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="add" @click="openCreate">
          <IconPlus :size="15" :stroke-width="2" />
          新增
        </button>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="refresh" :disabled="loading" @click="load">
          <IconRefresh :size="15" :stroke-width="1.8" :class="{ 'ap-spin': loading }" />
          刷新列表
        </button>
        <label class="ap-sync-opt" title="同步节点与缓存时是否同时提取并更新机场自带规则源">
          <input v-model="syncWithRules" type="checkbox" class="sf-checkbox" data-testid="sync-with-rules" />
          <span>含规则源</span>
        </label>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="refresh-traffic-all" :disabled="refreshing || refreshingId !== null" @click="refreshAll">
          <IconActivity :size="15" :stroke-width="1.8" :class="{ 'ap-spin': refreshing }" />
          {{ refreshing ? '同步中…' : '同步节点与缓存' }}
        </button>
        <button class="sf-btn sf-btn--ghost" type="button" data-testid="check-all" :disabled="checking || checkingId !== null" @click="checkAll">
          <IconRadar :size="15" :stroke-width="1.8" />
          {{ checking ? '检测中…' : '检测全部' }}
        </button>
      </template>
    </SfPageHead>

    <!-- 顶部可关闭反馈区（替代原页底堆叠） -->
    <div v-if="manualImport !== null" class="sf-note sf-note--ok sf-rise" data-testid="manual-import-result" style="margin-bottom: 12px">
      <span class="sf-note__body">
        <b>{{ manualImport.name }}</b>——
        <template v-if="(manualImport.result.rule_source_rules ?? 0) > 0">规则源已更新 {{ manualImport.result.rule_source_rules }} 条</template>
        <template v-else>未发现可保存的规则</template>
        <template v-if="(manualImport.result.groups_created ?? 0) > 0">，新建分组 {{ manualImport.result.groups_created }}</template>
      </span>
      <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="关闭" @click="manualImport = null">
        <IconX :size="14" />
      </button>
    </div>

    <div v-if="hasRefreshFeedback" class="sf-panel sf-rise ap-feedback" data-testid="refresh-feedback">
      <div class="sf-panel__head">
        <span class="sf-panel__title">
          <span v-if="refreshSummary !== null" data-testid="refresh-summary">
            同步完成：成功 {{ refreshSummary.ok }}，失败 {{ refreshSummary.fail }}
          </span>
          <template v-else>同步结果</template>
        </span>
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="关闭同步结果" @click="dismissRefreshFeedback">
          <IconX :size="14" />
        </button>
      </div>
      <div class="sf-panel__body ap-feedback__body">
        <div v-if="refreshError !== ''" data-testid="refresh-error" class="sf-field__error">{{ refreshError }}</div>
        <div v-if="imports.length > 0" data-testid="imports" class="sf-note sf-note--ok">
          <span class="sf-note__body">
            <div v-for="imp in imports" :key="imp.airport_id + '-' + imp.name" class="ap-import-line">
              <b>{{ imp.name }}</b>——规则源 {{ imp.rule_source_rules ?? 0 }} 条 · 提供者 {{ imp.providers_added }}<template v-if="(imp.groups_created ?? 0) > 0"> · 新建分组 {{ imp.groups_created }}</template><span v-if="imp.err !== ''" style="color: var(--sf-danger)"> · {{ imp.err }}</span>
            </div>
          </span>
        </div>
        <div v-if="refreshResults.length > 0" data-testid="refresh-results" class="sf-note">
          <span class="sf-note__body">
            <div v-for="res in refreshResults" :key="res.airport_id" data-testid="refresh-result-row" class="ap-import-line">
              <b>{{ res.name }}</b>——<span :style="{ color: res.ok ? 'var(--sf-ok)' : 'var(--sf-danger)' }">{{ res.ok ? '成功' : '失败' }}</span><template v-if="res.err !== ''"><span style="color: var(--sf-danger)"> · {{ res.err }}</span></template><template v-else-if="res.note !== undefined"> · {{ res.note }}</template>
            </div>
          </span>
        </div>
      </div>
    </div>

    <div v-if="checkError !== ''" data-testid="check-error" class="sf-note sf-note--danger sf-rise" style="margin-bottom: 12px">
      <IconAlertTriangle :size="16" :stroke-width="1.8" class="sf-note__icon" />
      <span class="sf-note__body">{{ checkError }}</span>
      <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="关闭" @click="checkError = ''">
        <IconX :size="14" />
      </button>
    </div>

    <section v-if="checkResults.length > 0" data-testid="check-results" class="sf-panel sf-rise" aria-live="polite" style="margin-bottom: 14px">
      <div class="sf-panel__head">
        <div>
          <div class="sf-panel__title">可用性检测结果 · {{ checkSummary.total }} 项（可用 {{ checkSummary.ok }} / 异常 {{ checkSummary.fail }}）</div>
          <div v-if="checkAt !== ''" class="sf-field__hint" style="margin-top: 2px">检测时间：{{ formatCheckAt(checkAt) }}</div>
        </div>
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="关闭检测结果" @click="dismissCheckFeedback">
          <IconX :size="14" />
        </button>
      </div>
      <div class="ap-check-list">
        <div
          v-for="(res, index) in checkResults"
          :key="res.url + '-' + index"
          data-testid="check-result-row"
          class="ap-check-item"
        >
          <span class="sf-led" :class="res.ok ? 'sf-led--ok' : 'sf-led--danger'" />
          <span class="ap-check-item__status" :style="{ color: res.ok ? 'var(--sf-ok)' : 'var(--sf-danger)' }">{{ res.ok ? '可用' : '不可用' }}</span>
          <span class="ap-check-item__name" :title="res.url">{{ res.name || res.url }}</span>
          <span class="ap-check-item__meta sf-table__num">
            <template v-if="res.ok">HTTP {{ res.status_code }} · {{ formatDuration(res.latency_ms ?? 0) }}</template>
            <template v-else-if="res.status_code > 0">HTTP {{ res.status_code }}</template>
            <template v-else>连接失败</template>
          </span>
          <div v-if="!res.ok && res.err !== ''" class="ap-check-item__error" :title="res.err">{{ res.err }}</div>
        </div>
      </div>
    </section>

    <div v-if="error !== ''" class="sf-note sf-note--danger sf-rise" style="margin-bottom: 16px">
      <IconAlertTriangle :size="16" :stroke-width="1.8" class="sf-note__icon" />
      <span class="sf-note__body">{{ error }}</span>
      <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" @click="load">重试</button>
    </div>

    <div v-if="rows.length === 0 && !loading && error === ''" class="sf-panel">
      <SfEmpty title="还没有机场" desc="添加上游订阅地址后，SubForge 会定时采集节点、流量与规则。">
        <template #icon><IconInbox :size="30" :stroke-width="1.4" /></template>
        <template #action>
          <button class="sf-btn sf-btn--primary sf-btn--sm" type="button" @click="openCreate">
            <IconPlus :size="14" :stroke-width="2" />
            新增机场
          </button>
        </template>
      </SfEmpty>
    </div>

    <template v-else>
      <div class="sf-table-wrap sf-rise sf-d1" :class="{ 'is-refreshing': loading && rows.length > 0 }" data-testid="table">
        <div v-if="loading && rows.length > 0" class="sf-table-progress" aria-hidden="true" />
        <table class="sf-table sf-table--scroll">
          <thead>
            <tr>
              <th style="min-width: 150px">名称</th>
              <th class="ap-col-url">订阅地址</th>
              <th style="width: 70px">启用</th>
              <th style="text-align: right; width: 70px">节点数</th>
              <th style="min-width: 150px; text-align: right">流量 / 到期</th>
              <th style="min-width: 140px">采集状态</th>
              <th style="width: 186px; text-align: right">操作</th>
            </tr>
          </thead>
          <tbody>
            <template v-if="loading && rows.length === 0">
              <tr v-for="r in 5" :key="'sk-' + r">
                <td v-for="n in 7" :key="n"><span class="sf-skeleton" style="width: 60%" /></td>
              </tr>
            </template>
            <tr v-for="row in pagedRows" v-else :key="row.id">
              <td>
                <div class="ap-name" :title="row.subscription_url">{{ row.name }}</div>
                <div class="ap-url-mobile sf-mono" :title="row.subscription_url">{{ row.subscription_url }}</div>
                <div class="ap-pipeline" data-testid="airport-pipeline-text">
                  处理：{{ row.pipeline || '不处理' }}<template v-if="row.failure_policy === 'error'"> · 失败时报错</template><template v-if="row.outbound_node"> · 出网：{{ outboundLabel(row.outbound_node) }}</template>
                </div>
              </td>
              <td class="ap-col-url"><span class="sf-mono ap-url" :title="row.subscription_url">{{ row.subscription_url }}</span></td>
              <td>
                <SfSwitch
                  :model-value="row.enabled"
                  :disabled="toggling === row.id"
                  data-testid="airport-enabled"
                  @update:model-value="toggleEnabled(row, $event)"
                />
              </td>
              <td class="sf-table__num" style="text-align: right">{{ row.node_count }}</td>
              <td style="text-align: right">
                <div class="ap-traffic">
                  <span><span class="sf-table__num" :data-testid="row.total <= 0 ? 'traffic-unknown' : 'traffic-value'">{{ trafficText(row) }}</span><span class="ap-expire"> · 到期 <span :data-testid="row.expire <= 0 ? 'expire-unknown' : 'expire-value'">{{ expireText(row) }}</span></span></span>
                  <div v-if="row.total > 0" class="sf-meter ap-meter" aria-hidden="true">
                    <span
                      class="sf-meter__fill"
                      :class="trafficPercent(row) >= 90 ? 'sf-meter__fill--danger' : trafficPercent(row) >= 70 ? 'sf-meter__fill--warn' : ''"
                      :style="{ width: trafficPercent(row) + '%' }"
                    />
                  </div>
                  <span v-if="row.traffic_err !== ''" data-testid="traffic-error" class="ap-traffic-err" :title="row.traffic_err + ' · 余额仍是上次成功值，没有被清零'">余额未更新</span>
                </div>
              </td>
              <td>
                <div class="ap-status">
                  <span v-if="row.traffic_err !== ''" data-testid="traffic-err" class="sf-status" :title="row.traffic_err">
                    <span class="sf-led sf-led--danger" />
                    <span style="color: var(--sf-danger)">采集失败</span>
                  </span>
                  <span v-else data-testid="traffic-status-ok" class="sf-status">
                    <span class="sf-led sf-led--ok" />
                    <span>正常</span>
                  </span>
                  <span v-if="row.traffic_at <= 0" data-testid="traffic-at" class="ap-status-time">尚未采集</span>
                  <span v-else data-testid="traffic-stale" class="ap-status-time" :title="'上次成功：' + formatExpire(row.traffic_at)">
                    上次成功 {{ relativeTime(row.traffic_at) }}前
                  </span>
                </div>
              </td>
              <td>
                <span class="sf-table__actions">
                  <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="编辑机场" data-testid="edit" @click="openEdit(row)">
                    <span class="sf-tip" data-tip="编辑机场" style="display: inline-flex"><IconPencil :size="15" :stroke-width="1.7" /></span>
                  </button>
                  <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="同步节点与缓存" data-testid="refresh-traffic" :disabled="refreshing || refreshingId !== null" @click="refreshOne(row)">
                    <span class="sf-tip" data-tip="同步节点与缓存" style="display: inline-flex"><IconRefresh :size="15" :stroke-width="1.7" :class="{ 'ap-spin': refreshingId === row.id }" /></span>
                  </button>
                  <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="更新规则源" data-testid="import-rules" :disabled="importingRules" @click="openImportDialog(row)">
                    <span class="sf-tip" data-tip="更新规则源" style="display: inline-flex"><IconFileImport :size="15" :stroke-width="1.7" /></span>
                  </button>
                  <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm" type="button" aria-label="检测订阅可用性" data-testid="check-one" :disabled="checking || checkingId !== null" @click="checkOne(row)">
                    <span class="sf-tip" data-tip="检测订阅可用性" style="display: inline-flex"><IconRadar :size="15" :stroke-width="1.7" :class="{ 'ap-spin': checkingId === row.id }" /></span>
                  </button>
                  <button class="sf-btn sf-btn--subtle sf-btn--icon sf-btn--sm sf-btn--del" type="button" aria-label="删除机场" data-testid="delete" @click="askDelete(row)">
                    <span class="sf-tip" data-tip="删除机场" style="display: inline-flex"><IconTrash :size="15" :stroke-width="1.7" /></span>
                  </button>
                </span>
              </td>
            </tr>
          </tbody>
        </table>
        <SfPagination
          :total="rows.length"
          :limit="itemsPerPage"
          :offset="(page - 1) * itemsPerPage"
          :page-sizes="[10, 25, 50, 100]"
          @update:offset="onPageOffset"
          @update:limit="setPageSize"
        />
      </div>
    </template>

    <!-- 编辑机场 -->
    <SfDialog
      :open="dialog"
      :label="editing === null ? 'CREATE AIRPORT' : 'EDIT AIRPORT'"
      :title="editing === null ? '新增机场' : '编辑机场'"
      :dirty="isDirty"
      @close="dialog = false"
    >
      <div v-if="optionsWarnings.length > 0" class="sf-note sf-note--warn" style="margin-bottom: 10px">{{ optionsWarnings.join('；') }}</div>
      <div v-if="dialogError !== ''" class="sf-note sf-note--danger" data-testid="airport-dialog-error" style="margin-bottom: 10px">{{ dialogError }}</div>
      <SfField :hint="nameHelp?.hint ?? ''">
        <template #label><span class="sf-field__label">名称</span></template>
        <input v-model="draft.name" class="sf-input" data-testid="airport-name" :placeholder="nameHelp?.example ?? ''" spellcheck="false" />
      </SfField>
      <SfField :hint="urlHelp?.hint ?? ''">
        <template #label><span class="sf-field__label">订阅地址</span></template>
        <input v-model="draft.subscription_url" class="sf-input sf-input--mono" data-testid="airport-url" :placeholder="urlHelp?.example ?? ''" spellcheck="false" />
      </SfField>
      <SfField :hint="remarksHelp?.hint ?? ''">
        <template #label><span class="sf-field__label">备注</span></template>
        <input v-model="draft.remarks" class="sf-input" data-testid="airport-remarks" :placeholder="remarksHelp?.example ?? ''" spellcheck="false" />
      </SfField>
      <SfField :hint="failurePolicyHelp?.hint ?? ''">
        <template #label><span class="sf-field__label">拉取失败时</span></template>
        <span class="sf-select-wrap">
          <select v-model="draft.failure_policy" class="sf-select" data-testid="airport-failure-policy">
            <option v-for="opt in failurePolicyItems" :key="opt.value" :value="opt.value">{{ opt.title }}</option>
          </select>
        </span>
      </SfField>
      <SfField :hint="outboundHelp?.hint ?? ''">
        <template #label><span class="sf-field__label">出网节点</span></template>
        <span class="sf-select-wrap">
          <select v-model="draft.outbound_node" class="sf-select" data-testid="airport-outbound">
            <option v-for="opt in outboundItems" :key="opt.value" :value="opt.value">{{ opt.title }}</option>
          </select>
        </span>
      </SfField>
      <SfField hint="机场节点先经过这条管线，再与其他来源合并；留空表示不处理。">
        <template #label><span class="sf-field__label">处理管线</span></template>
        <span class="sf-select-wrap">
          <select v-model="draft.pipeline" class="sf-select" data-testid="airport-pipeline">
            <option value="">不处理</option>
            <option v-for="item in pipelineItems" :key="item.value" :value="item.value">{{ item.title }}</option>
          </select>
        </span>
      </SfField>
      <SfSwitch v-model="draft.enabled" label="启用" data-testid="airport-enabled-new" />
      <template #foot="{ requestClose }">
        <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" data-testid="airport-preview-process" :disabled="editing === null || previewLoading" @click="previewProcess">
          预览处理
        </button>
        <span class="sf-field__hint ap-dialog-foot-hint">{{ editing === null ? '保存机场后可预览处理结果' : '按已保存地址与当前草稿管线预览' }}</span>
        <button class="sf-btn sf-btn--subtle" type="button" :disabled="saving" @click="requestClose()">取消</button>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="airport-save" :disabled="saving" @click="submit">{{ saving ? '保存中…' : '保存' }}</button>
      </template>
    </SfDialog>

    <!-- 更新规则源 -->
    <SfDialog :open="importDialog" label="IMPORT RULES" :title="'更新规则源' + (importTarget === null ? '' : '：' + importTarget.name)" @close="!importingRules && (importDialog = false)">
      <div v-if="importError !== ''" class="sf-note sf-note--danger" data-testid="import-rules-error" style="margin-bottom: 10px">{{ importError }}</div>
      <label class="ap-check-row" data-testid="import-rules-create-groups">
        <input v-model="importCreateGroups" type="checkbox" class="sf-checkbox" :disabled="importingRules" />
        <span>自动创建缺失的目标分组</span>
      </label>
      <SfNote tone="info" data-testid="import-rules-hint">
        系统会从机场订阅提取规则并保存为规则源；在方案中绑定后生效。
      </SfNote>
      <template #foot>
        <button class="sf-btn sf-btn--subtle" type="button" data-testid="import-rules-cancel" :disabled="importingRules" @click="importDialog = false">取消</button>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="import-rules-confirm" :disabled="importingRules" @click="confirmImportRules">{{ importingRules ? '更新中…' : '确认更新' }}</button>
      </template>
    </SfDialog>

    <SfNodePreview
      :open="previewOpen"
      title="机场处理预览"
      :loading="previewLoading"
      :error="previewError"
      :result="previewResult"
      @close="previewOpen = false"
    />
  </div>
</template>

<style scoped>
.ap-spin {
  animation: ap-rotate 0.9s linear infinite;
}

@keyframes ap-rotate {
  to {
    transform: rotate(360deg);
  }
}

.ap-sync-opt {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  color: var(--sf-text-muted);
  cursor: pointer;
  padding: 0 4px;
  white-space: nowrap;
}

.ap-feedback {
  margin-bottom: 14px;
}

.ap-feedback__body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ap-name {
  font-weight: 600;
  white-space: nowrap;
}

.ap-url-mobile {
  display: none;
  margin-top: 2px;
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 11px;
  color: var(--sf-text-muted);
}

.ap-pipeline {
  margin-top: 2px;
  color: var(--sf-text-faint);
  font-size: 11.5px;
  white-space: nowrap;
}

.ap-url {
  display: inline-block;
  max-width: 210px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: middle;
  font-size: 11.5px;
  color: var(--sf-text-muted);
}

.ap-traffic {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}

.ap-meter {
  width: 110px;
}

.ap-expire {
  color: var(--sf-text-faint);
  font-size: 11px;
  white-space: nowrap;
}

.ap-traffic-err {
  color: var(--sf-danger);
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: help;
  font-size: 11px;
}

.ap-status {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
}

.ap-status-time {
  color: var(--sf-text-faint);
  font-size: 11px;
  white-space: nowrap;
}

.ap-col-url {
  min-width: 160px;
}

@media (max-width: 1200px) {
  .ap-col-url {
    display: none;
  }

  .ap-url-mobile {
    display: block;
  }
}

.ap-import-line {
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.ap-check-list {
  display: flex;
  flex-direction: column;
}

.ap-check-item {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 10px;
  padding: 10px 18px;
  border-bottom: 1px solid oklch(from var(--sf-border) l c h / 0.55);
}

.ap-check-item:last-child {
  border-bottom: 0;
}

.ap-check-item__status {
  min-width: 3.5em;
  font-size: 12.5px;
  font-weight: 600;
}

.ap-check-item__name {
  flex: 1 1 180px;
  min-width: 0;
  font-weight: 500;
  overflow-wrap: anywhere;
}

.ap-check-item__meta {
  color: var(--sf-text-faint);
  font-size: 12px;
  white-space: nowrap;
}

.ap-check-item__error {
  flex-basis: 100%;
  color: var(--sf-danger);
  font-size: 12px;
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.ap-dialog-foot-hint {
  margin-right: auto;
}

@media (max-width: 560px) {
  .ap-dialog-foot-hint {
    display: none;
  }
}

.ap-check-row {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  cursor: pointer;
  font-size: 13.5px;
}
</style>
