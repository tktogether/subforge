<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { HttpError } from '../api/client'
import {
  endpoints,
  type ArtifactRebuildResponse,
  type ArtifactStatusResponse,
  type BackupVerifyResult,
  type SettingItem,
} from '../api/endpoints'
import { errorMessage } from '../composables/useAsync'
import { notify } from '../composables/useNotify'
import { confirmAction } from '../composables/useConfirm'
import { fieldHelp } from '../content/help'
import { formatBytes } from '../format'
import SfPageHead from '../components/ui/SfPageHead.vue'
import SfSwitch from '../components/ui/SfSwitch.vue'
import SfInfoTip from '../components/ui/SfInfoTip.vue'
import SfNote from '../components/ui/SfNote.vue'
import {
  IconRefresh,
  IconDeviceFloppy,
  IconArrowBackUp,
  IconAlertTriangle,
  IconDownload,
  IconShieldCheck,
  IconDatabase,
} from '@tabler/icons-vue'

const error = ref('')
const loading = ref(false)
const settings = ref<SettingItem[]>([])
const savedSnapshot = ref<Record<string, string>>({})
const saving = ref(false)

const dirtyCount = computed(() => {
  let n = 0
  for (const it of settings.value) {
    if ((savedSnapshot.value[it.key] ?? '') !== it.value) n += 1
  }
  return n
})
const isDirty = computed(() => dirtyCount.value > 0)

function snapshotSettings(list: SettingItem[]): void {
  const snap: Record<string, string> = {}
  for (const it of list) {
    snap[it.key] = it.value
  }
  savedSnapshot.value = snap
}

function discardChanges(): void {
  for (const it of settings.value) {
    it.value = savedSnapshot.value[it.key] ?? ''
  }
}

// 转换模板（INI）：只有启动时指定 -config 才存在；保存后若路径就是 -config，服务会热重载。
const templatePath = ref('')
const templateContent = ref('')
const templateAvailable = ref(false)
const templateLoading = ref(false)
const templateSaving = ref(false)
const templateError = ref('')
const templateNotConfigured = ref(false)

async function loadTemplate(): Promise<void> {
  templateLoading.value = true
  templateError.value = ''
  templateNotConfigured.value = false
  try {
    const r = await endpoints.getTemplate()
    templatePath.value = r.path
    templateContent.value = r.content
    templateAvailable.value = true
  } catch (err) {
    templateAvailable.value = false
    templatePath.value = ''
    templateContent.value = ''
    if (err instanceof HttpError && err.status === 404) {
      templateNotConfigured.value = true
    } else {
      templateError.value = errorMessage(err)
    }
  } finally {
    templateLoading.value = false
  }
}

async function saveTemplate(): Promise<void> {
  if (templateSaving.value) return
  templateSaving.value = true
  templateError.value = ''
  try {
    await endpoints.putTemplate(templateContent.value)
    notify('模板已保存', 'ok')
    await loadTemplate()
  } catch (err) {
    templateError.value = errorMessage(err)
    notify(errorMessage(err), 'error')
  } finally {
    templateSaving.value = false
  }
}

let loadSeq = 0
async function load(): Promise<void> {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const st = await endpoints.listSettings()
    if (seq !== loadSeq) return
    settings.value = st.settings ?? []
    snapshotSettings(settings.value)
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

function setSwitch(item: SettingItem, value: boolean): void {
  item.value = value ? 'true' : 'false'
}

// 数字输入框在部分浏览器会把值转成 number；统一回字符串，后端设置项只接受字符串。
function setNumber(item: SettingItem, value: unknown): void {
  item.value = value == null ? '' : String(value)
}

async function resetDefaults(): Promise<void> {
  const ok = await confirmAction({
    title: '重置所有运行参数为默认值？',
    body: '这将把页面中的布尔项重置为有效默认值（订阅产物缓存保持开启，其余关闭），其他项清空。需要点击「保存设置」才会生效。',
    confirmText: '重置草稿',
  })
  if (!ok) return
  for (const it of settings.value) {
    if (it.kind === 'bool') {
      it.value = it.key === 'subscribe.artifact_mode' ? 'true' : 'false'
    } else {
      it.value = ''
    }
  }
}

async function save(): Promise<void> {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const payload: Record<string, string> = {}
    for (const it of settings.value) {
      payload[it.key] = it.value
    }
    const r = await endpoints.updateSettings(payload)
    settings.value = r.settings ?? (await endpoints.listSettings()).settings ?? []
    snapshotSettings(settings.value)
    notify('已保存', 'ok')
    void loadArtifactStatus()
  } catch (err) {
    error.value = errorMessage(err)
    notify(errorMessage(err), 'error')
  } finally {
    saving.value = false
  }
}

// 产物缓存状态 & 强制重建
const artifactStatus = ref<ArtifactStatusResponse | null>(null)
const statusLoading = ref(false)
const statusError = ref('')
const rebuilding = ref(false)
const rebuildResult = ref<ArtifactRebuildResponse | null>(null)
const rebuildError = ref('')

async function loadArtifactStatus(): Promise<void> {
  statusLoading.value = true
  statusError.value = ''
  try {
    artifactStatus.value = await endpoints.artifactsStatus()
  } catch (err) {
    statusError.value = errorMessage(err)
  } finally {
    statusLoading.value = false
  }
}

async function triggerRebuild(forceFetch: boolean): Promise<void> {
  if (rebuilding.value) return
  if (forceFetch) {
    const ok = await confirmAction({
      title: '强制拉取所有机场并重建产物？',
      body: '将重新请求全部启用机场订阅、更新节点原文缓存、清理孤儿与过期磁盘缓存，并立即重建全部订阅产物。',
      confirmText: '强制拉取并重建',
    })
    if (!ok) return
  }
  rebuilding.value = true
  rebuildError.value = ''
  rebuildResult.value = null
  try {
    const res = await endpoints.rebuildArtifacts(forceFetch)
    rebuildResult.value = res
    notify(
      res.warnings.length > 0
        ? `重建完成（版本 v${res.version}，有 ${res.warnings.length} 条告警）`
        : `重建完成（版本 v${res.version}）`,
      res.warnings.length > 0 ? 'info' : 'ok',
    )
    await loadArtifactStatus()
  } catch (err) {
    rebuildError.value = errorMessage(err)
    notify(errorMessage(err), 'error')
  } finally {
    rebuilding.value = false
  }
}

function formatAge(sec: number): string {
  if (sec < 60) return sec + 's'
  const min = Math.floor(sec / 60)
  if (min < 60) return min + 'm'
  const h = Math.floor(min / 60)
  if (h < 24) return h + 'h ' + (min % 60) + 'm'
  return Math.floor(h / 24) + 'd'
}

// 数据库备份导出 & 校验
const exportingBackup = ref(false)
const backupError = ref('')
const verifyFile = ref<File | null>(null)
const verifyingBackup = ref(false)
const verifyResult = ref<BackupVerifyResult | null>(null)
const verifyError = ref('')

async function exportBackup(): Promise<void> {
  if (exportingBackup.value) return
  exportingBackup.value = true
  backupError.value = ''
  try {
    const blob = await endpoints.downloadBackup()
    const now = new Date()
    const pad = (n: number) => String(n).padStart(2, '0')
    const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `subforge-backup-${stamp}.db`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    notify('已导出数据库备份', 'ok')
  } catch (err) {
    backupError.value = errorMessage(err)
    notify(errorMessage(err), 'error')
  } finally {
    exportingBackup.value = false
  }
}

function onVerifyFileChange(e: Event): void {
  const input = e.target as HTMLInputElement
  verifyFile.value = input.files?.[0] ?? null
  verifyResult.value = null
  verifyError.value = ''
}

async function runVerifyBackup(): Promise<void> {
  if (verifyFile.value === null || verifyingBackup.value) return
  verifyingBackup.value = true
  verifyError.value = ''
  verifyResult.value = null
  try {
    verifyResult.value = await endpoints.verifyBackup(verifyFile.value)
  } catch (err) {
    verifyError.value = errorMessage(err)
  } finally {
    verifyingBackup.value = false
  }
}

const settingCount = computed(() => settings.value.length)

onMounted(() => {
  void load()
  void loadTemplate()
  void loadArtifactStatus()
})
</script>

<template>
  <div class="set-page">
    <SfPageHead>
      <template #actions>
        <button class="sf-btn sf-btn--subtle" type="button" data-testid="settings-reset" :disabled="saving || settings.length === 0" @click="resetDefaults">
          <IconArrowBackUp :size="15" :stroke-width="1.8" />
          重置为默认
        </button>
        <button class="sf-btn sf-btn--primary" type="button" data-testid="settings-save" :disabled="saving || !isDirty" @click="save">
          <IconDeviceFloppy :size="15" :stroke-width="1.8" />
          {{ saving ? '保存中…' : '保存设置' }}
        </button>
      </template>
    </SfPageHead>

    <div v-if="error !== ''" class="sf-note sf-note--danger sf-rise" data-testid="settings-error" style="margin-bottom: 16px">
      <IconAlertTriangle :size="16" :stroke-width="1.8" class="sf-note__icon" />
      <span class="sf-note__body">{{ error }}</span>
      <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" @click="load">重试</button>
    </div>

    <section class="sf-panel sf-rise sf-d1" style="margin-bottom: 16px">
      <div class="sf-panel__head">
        <span class="sf-label-mono">RUNTIME / 运行参数</span>
        <span class="sf-spacer" />
        <span class="sf-faint" style="font-size: 12px">{{ settingCount }} 项 · 清空输入框表示恢复默认值</span>
      </div>

      <div v-if="loading && settings.length === 0" style="padding: 18px; display: flex; flex-direction: column; gap: 10px">
        <span v-for="n in 4" :key="n" class="sf-skeleton" :style="{ width: 40 + n * 12 + '%' }" />
      </div>

      <div v-else-if="settings.length === 0 && error === ''">
        <SfNote tone="info" style="margin: 16px">当前没有可配置项。</SfNote>
      </div>

      <template v-else-if="settings.length > 0">
        <div v-for="item in settings" :key="item.key" data-testid="setting-row" class="set-row">
          <div class="set-row__label">
            <div class="set-row__name">
              <span data-testid="setting-label">{{ item.label }}</span>
              <SfInfoTip v-if="(fieldHelp(item.key)?.hint ?? '') !== ''" :text="fieldHelp(item.key)?.hint ?? ''" />
            </div>
            <div data-testid="setting-desc" class="set-row__desc">{{ item.description }}</div>
            <code data-testid="setting-key" class="set-row__key">{{ item.key }}</code>
          </div>
          <div class="set-row__control">
            <SfSwitch
              v-if="item.kind === 'bool'"
              data-testid="setting-switch"
              :model-value="item.value === 'true'"
              @update:model-value="setSwitch(item, $event)"
            />
            <span v-else-if="item.kind === 'select'" class="sf-select-wrap" style="max-width: 320px">
              <select
                data-testid="setting-select"
                class="sf-select"
                :value="item.value"
                @change="item.value = ($event.target as HTMLSelectElement).value"
              >
                <option v-for="opt in item.options ?? []" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
              </select>
            </span>
            <input
              v-else-if="item.kind === 'number'"
              data-testid="setting-number"
              class="sf-input sf-table__num"
              style="max-width: 200px"
              type="number"
              min="0"
              :value="item.value"
              :placeholder="item.placeholder"
              @input="setNumber(item, ($event.target as HTMLInputElement).value)"
            />
            <input
              v-else
              v-model="item.value"
              data-testid="setting-input"
              class="sf-input"
              style="max-width: 360px"
              :placeholder="item.placeholder"
              spellcheck="false"
            />
            <div v-if="item.is_default === true" data-testid="setting-default-badge" class="set-row__meta">当前为默认值</div>
            <div v-if="item.placeholder" data-testid="setting-placeholder" class="set-row__meta">默认：{{ item.placeholder }}</div>
          </div>
        </div>
      </template>
    </section>

    <!-- 产物缓存状态 & 强制重建 -->
    <section class="sf-panel sf-rise sf-d2" data-testid="artifacts-status-card" style="margin-bottom: 16px">
      <div class="sf-panel__head">
        <span class="sf-panel__title">产物缓存状态与重建</span>
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--subtle sf-btn--sm" type="button" data-testid="artifacts-status-refresh" :disabled="statusLoading" @click="loadArtifactStatus">
          <IconRefresh :size="14" :stroke-width="1.8" :class="{ 'set-spin': statusLoading }" />
          刷新状态
        </button>
        <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" data-testid="artifacts-rebuild" :disabled="rebuilding" @click="triggerRebuild(false)">
          {{ rebuilding ? '重建中…' : '重建产物' }}
        </button>
        <button class="sf-btn sf-btn--primary sf-btn--sm" type="button" data-testid="artifacts-force-rebuild" :disabled="rebuilding" @click="triggerRebuild(true)">
          {{ rebuilding ? '重建中…' : '强制拉取并重建' }}
        </button>
      </div>
      <div class="sf-panel__body">
        <div v-if="statusError !== ''" class="sf-note sf-note--danger" style="margin-bottom: 12px">
          <span class="sf-note__body">{{ statusError }}</span>
          <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" @click="loadArtifactStatus">重试</button>
        </div>
        <div v-if="rebuildError !== ''" class="sf-note sf-note--danger" style="margin-bottom: 12px">{{ rebuildError }}</div>
        <SfNote v-if="rebuildResult !== null" :tone="rebuildResult.warnings.length > 0 ? 'warn' : 'ok'" data-testid="artifacts-rebuild-result" style="margin-bottom: 12px">
          <div>
            重建完成：版本 <b>v{{ rebuildResult.version }}</b>
            <template v-if="rebuildResult.force_fetch"> · 已刷新机场 {{ rebuildResult.refreshed }} 个</template>
            · 清理孤儿缓存 {{ rebuildResult.orphan_pruned }} 条
            · 淘汰磁盘缓存 {{ rebuildResult.cache_pruned_files }} 项（{{ formatBytes(rebuildResult.cache_freed_bytes) }}）
          </div>
          <ul v-if="rebuildResult.warnings.length > 0" class="set-warn-list">
            <li v-for="(w, i) in rebuildResult.warnings" :key="i">{{ w }}</li>
          </ul>
        </SfNote>

        <div v-if="statusLoading && artifactStatus === null" style="display: flex; flex-direction: column; gap: 8px">
          <span v-for="n in 3" :key="n" class="sf-skeleton" :style="{ width: 45 + n * 12 + '%' }" />
        </div>
        <template v-else-if="artifactStatus !== null">
          <div class="sf-grid-stats" style="margin-bottom: 14px">
            <div class="sf-stat">
              <div class="sf-stat__label">缓存模式</div>
              <div class="sf-stat__value sf-stat__value--sm">{{ artifactStatus.enabled ? '已开启' : '已关闭' }}</div>
              <div class="sf-stat__hint">刷新间隔 {{ artifactStatus.refresh_minutes }} 分钟</div>
            </div>
            <div class="sf-stat">
              <div class="sf-stat__label">全局版本</div>
              <div class="sf-stat__value sf-stat__value--sm sf-mono">v{{ artifactStatus.version }}</div>
              <div class="sf-stat__hint">孤儿原文缓存 {{ artifactStatus.orphan_source_cache }} 条</div>
            </div>
            <div class="sf-stat">
              <div class="sf-stat__label">SQLite 主库 / WAL</div>
              <div class="sf-stat__value sf-stat__value--sm">{{ formatBytes(artifactStatus.storage.db_bytes) }}</div>
              <div class="sf-stat__hint">WAL {{ formatBytes(artifactStatus.storage.wal_bytes) }} · Schema v{{ artifactStatus.storage.schema_version }}</div>
            </div>
            <div class="sf-stat">
              <div class="sf-stat__label">磁盘 HTTP 缓存</div>
              <div class="sf-stat__value sf-stat__value--sm">{{ formatBytes(artifactStatus.fetch_cache.bytes) }}</div>
              <div class="sf-stat__hint">{{ artifactStatus.fetch_cache.files }} 个文件</div>
            </div>
          </div>

          <div v-if="artifactStatus.airports.length > 0" style="margin-bottom: 14px">
            <div class="sf-label-mono" style="margin-bottom: 8px">SOURCE CACHE / 机场原文缓存（已脱敏）</div>
            <div class="sf-table-wrap">
              <table class="sf-table">
                <thead>
                  <tr>
                    <th>机场</th>
                    <th>缓存状态</th>
                    <th style="text-align: right">大小</th>
                    <th style="text-align: right">年龄</th>
                    <th>短指纹</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="a in artifactStatus.airports" :key="a.airport_id">
                    <td>{{ a.name }}<span v-if="!a.enabled" class="sf-faint">（停用）</span></td>
                    <td>
                      <span class="sf-badge" :class="!a.cache_present ? 'sf-badge--warn' : a.stale ? 'sf-badge--warn' : 'sf-badge--ok'">
                        {{ !a.cache_present ? '无缓存' : a.stale ? '待刷新' : '新鲜' }}
                      </span>
                    </td>
                    <td class="sf-table__num" style="text-align: right">{{ a.cache_present ? formatBytes(a.cache_bytes) : '—' }}</td>
                    <td class="sf-table__num" style="text-align: right">{{ a.cache_present ? formatAge(a.cache_age_sec) : '—' }}</td>
                    <td><code class="sf-mono">{{ a.content_hash_short || '—' }}</code></td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>

          <div v-if="artifactStatus.artifacts.length > 0">
            <div class="sf-label-mono" style="margin-bottom: 8px">SUB ARTIFACTS / 令牌预生成产物</div>
            <div class="sf-table-wrap">
              <table class="sf-table">
                <thead>
                  <tr>
                    <th>令牌</th>
                    <th>名称</th>
                    <th>目标</th>
                    <th style="text-align: right">版本</th>
                    <th style="text-align: right">大小</th>
                    <th>状态</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(art, idx) in artifactStatus.artifacts" :key="idx + '-' + art.token_masked + '-' + art.profile_id + '-' + art.target">
                    <td><code class="sf-mono">{{ art.token_masked }}</code></td>
                    <td>{{ art.name || '—' }}</td>
                    <td class="sf-faint">{{ art.target || 'default' }}</td>
                    <td class="sf-table__num" style="text-align: right">v{{ art.version }}</td>
                    <td class="sf-table__num" style="text-align: right">{{ art.body_bytes > 0 ? formatBytes(art.body_bytes) : '—' }}</td>
                    <td>
                      <span class="sf-badge" :class="art.stale ? 'sf-badge--warn' : 'sf-badge--ok'">
                        {{ art.stale ? '待重建' : '最新' }}
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </template>
      </div>
    </section>

    <!-- 数据库备份导出 & 校验 -->
    <section class="sf-panel sf-rise sf-d2" data-testid="backup-card" style="margin-bottom: 16px">
      <div class="sf-panel__head">
        <IconDatabase :size="15" :stroke-width="1.8" class="sf-faint" />
        <span class="sf-panel__title">数据库备份导出与校验</span>
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--primary sf-btn--sm" type="button" data-testid="backup-export" :disabled="exportingBackup" @click="exportBackup">
          <IconDownload :size="14" :stroke-width="1.8" />
          {{ exportingBackup ? '导出中…' : '导出备份' }}
        </button>
      </div>
      <div class="sf-panel__body">
        <SfNote v-if="artifactStatus !== null && !artifactStatus.auth_enabled" tone="danger" data-testid="backup-auth-warning" style="margin-bottom: 12px">
          <b>安全警告：</b>当前未配置访问令牌 <code>SUBFORGE_TOKEN</code>，任何能访问本服务地址的用户均可下载包含完整订阅链接与令牌的明文备份文件。请先设置访问令牌再用于生产环境。
        </SfNote>
        <SfNote v-else-if="artifactStatus === null && statusError !== ''" tone="warn" data-testid="backup-auth-unknown" style="margin-bottom: 12px">
          暂无法确认服务端是否已配置访问令牌 <code>SUBFORGE_TOKEN</code>；导出明文备份前请确认访问受控。
        </SfNote>
        <SfNote tone="info" style="margin-bottom: 12px">
          SQLite 数据库与导出快照均为明文存储（含机场订阅地址与令牌），请妥善保管并限制访问权限。离线恢复须先停止服务，再执行 <code>subforge restore -db &lt;data-dir&gt;/subforge.db -from &lt;backup.db&gt;</code>。
        </SfNote>
        <div v-if="backupError !== ''" class="sf-field__error" style="margin-bottom: 10px">{{ backupError }}</div>

        <div class="set-verify-bar">
          <input
            type="file"
            accept=".db,.sqlite,.sqlite3"
            data-testid="backup-verify-input"
            class="sf-input set-verify-file"
            @change="onVerifyFileChange"
          />
          <button
            class="sf-btn sf-btn--ghost sf-btn--sm"
            type="button"
            data-testid="backup-verify-btn"
            :disabled="verifyFile === null || verifyingBackup"
            @click="runVerifyBackup"
          >
            <IconShieldCheck :size="15" :stroke-width="1.8" />
            {{ verifyingBackup ? '校验中…' : '校验备份文件' }}
          </button>
        </div>
        <div v-if="verifyError !== ''" class="sf-field__error" style="margin-top: 8px">{{ verifyError }}</div>
        <SfNote
          v-if="verifyResult !== null"
          :tone="verifyResult.ok ? 'ok' : 'danger'"
          data-testid="backup-verify-result"
          style="margin-top: 10px"
        >
          <div>
            校验结果：<b>{{ verifyResult.ok ? '通过' : '未通过' }}</b>
            · integrity: <code class="sf-mono">{{ verifyResult.integrity }}</code>
            · schema: <code class="sf-mono">v{{ verifyResult.schema_version }}</code>
          </div>
          <div v-if="verifyResult.missing_tables.length > 0" style="margin-top: 4px">
            缺失表：{{ verifyResult.missing_tables.join(', ') }}
          </div>
          <div v-if="verifyResult.ok && verifyResult.restore_hint" style="margin-top: 4px">
            离线恢复命令：<code class="sf-mono">{{ verifyResult.restore_hint }}</code>
          </div>
        </SfNote>
      </div>
    </section>

    <section class="sf-panel sf-rise sf-d2" data-testid="template-card">
      <div class="sf-panel__head">
        <span class="sf-panel__title">转换模板（INI）</span>
        <span class="sf-spacer" />
        <button class="sf-btn sf-btn--subtle sf-btn--sm" type="button" data-testid="template-reload" :disabled="templateLoading" @click="loadTemplate">
          <IconRefresh :size="14" :stroke-width="1.8" :class="{ 'set-spin': templateLoading }" />
          重新加载
        </button>
      </div>
      <div class="sf-panel__body">
        <div v-if="templateLoading" style="display: flex; flex-direction: column; gap: 10px">
          <span v-for="n in 5" :key="n" class="sf-skeleton" :style="{ width: 30 + n * 13 + '%' }" />
        </div>
        <template v-else-if="templateAvailable">
          <p data-testid="template-path" class="sf-field__hint" style="margin: 0 0 10px">路径：{{ templatePath }}</p>
          <textarea
            v-model="templateContent"
            data-testid="template-content"
            class="sf-textarea set-template-editor"
            rows="16"
            spellcheck="false"
          ></textarea>
          <div style="display: flex; align-items: center; gap: 12px; margin-top: 12px; flex-wrap: wrap">
            <button class="sf-btn sf-btn--primary" type="button" data-testid="template-save" :disabled="templateSaving" @click="saveTemplate">
              {{ templateSaving ? '保存中…' : '保存模板' }}
            </button>
            <span class="sf-field__hint">保存后若该路径就是启动时的 -config，服务会在约 1 秒内热重载。</span>
          </div>
        </template>
        <SfNote v-else-if="templateNotConfigured" tone="info" data-testid="template-unavailable">
          当前未启用转换模板（启动时未指定 -config）。如需自定义模板，请使用 <code>-config /data/template.ini</code> 指定模板文件后重新启动。
        </SfNote>
        <div v-if="templateError !== ''" data-testid="template-error" class="sf-note sf-note--danger" style="margin-top: 10px">
          <span class="sf-note__body">{{ templateError }}</span>
          <button class="sf-btn sf-btn--ghost sf-btn--sm" type="button" @click="loadTemplate">重试</button>
        </div>
      </div>
    </section>

    <!-- 吸底未保存更改条 -->
    <div v-if="isDirty" class="set-dirty-bar" data-testid="settings-dirty-bar">
      <span class="set-dirty-bar__text">有 {{ dirtyCount }} 项未保存更改</span>
      <span class="sf-spacer" />
      <button class="sf-btn sf-btn--subtle sf-btn--sm" type="button" :disabled="saving" @click="discardChanges">放弃修改</button>
      <button class="sf-btn sf-btn--primary sf-btn--sm" type="button" :disabled="saving" @click="save">
        <IconDeviceFloppy :size="14" :stroke-width="1.8" />
        {{ saving ? '保存中…' : '保存设置' }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.set-page {
  padding-bottom: 64px;
}

.set-row {
  display: grid;
  grid-template-columns: minmax(220px, 1fr) minmax(220px, 380px);
  gap: 20px;
  align-items: start;
  padding: 14px 18px;
  border-bottom: 1px solid oklch(from var(--sf-border) l c h / 0.55);
}

.set-row:last-of-type {
  border-bottom: 0;
}

.set-row__name {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
  font-size: 13.5px;
}

.set-row__desc {
  margin-top: 2px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--sf-text-muted);
}

.set-row__key {
  display: inline-block;
  margin-top: 5px;
  color: var(--sf-text-faint);
  font-family: var(--sf-font-mono);
  font-size: 10.5px;
  letter-spacing: 0.03em;
}

.set-row__control {
  min-width: 0;
}

.set-row__meta {
  margin-top: 6px;
  font-size: 12px;
  color: var(--sf-text-faint);
}

.set-warn-list {
  margin: 6px 0 0;
  padding-left: 18px;
  line-height: 1.6;
}

.set-verify-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.set-verify-file {
  max-width: 360px;
  padding: 6px 10px;
}

.set-dirty-bar {
  position: sticky;
  bottom: 12px;
  z-index: 20;
  margin-top: 16px;
  padding: 10px 16px;
  border: 1px solid var(--sf-accent-border);
  border-radius: var(--sf-radius-lg);
  background: var(--sf-surface);
  box-shadow: 0 8px 24px oklch(0 0 0 / 0.18);
  display: flex;
  align-items: center;
  gap: 10px;
}

.set-dirty-bar__text {
  font-size: 13px;
  font-weight: 600;
  color: var(--sf-accent);
}

@media (max-width: 700px) {
  .set-row {
    grid-template-columns: 1fr;
    gap: 8px;
  }
}

.set-template-editor {
  font-family: var(--sf-font-code);
  font-size: 12px;
  line-height: 1.6;
  min-height: 360px;
}

.set-spin {
  animation: set-rotate 0.9s linear infinite;
}

@keyframes set-rotate {
  to {
    transform: rotate(360deg);
  }
}
</style>
