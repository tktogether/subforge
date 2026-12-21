# SubForge 交互、产物缓存与磁盘治理修复验收报告

- **日期**：2026-12-21
- **基线 HEAD**：`44e6bd6`
- **计划文档**：[2026-12-21-cache-and-ux-remediation.md](../plans/2026-12-21-cache-and-ux-remediation.md)
- **地基清单**：[foundation.md](../ops/foundation.md)
- **SDD 台账**：`.superpowers/sdd/2026-12-21-cache-and-ux-remediation/progress.md`（本地台账，不入库）
- **最终结论**：**PASS**（未提交至 git，保留工作区供用户审阅与部署）

---

## 一、三大核心问题与根因闭环

### 1. 远端新增节点后网页刷新不触发产物缓存失效（Issue 2）
- **根因**：`refreshOneAirport` 拉取到新原文后只更新流量与 `node_count`，未写 `source_cache`、未 bump `subscribe.artifact_version`；`?with_rules=1` 双重拉取上游且产物构建仍读旧缓存；`StartArtifactRebuilder` 无主动唤醒通道；`preview-process` / `import-rules` 漏传 `OutboundNode`。
- **修复**：
  - `internal/subforge/traffic.go`：刷新成功写 `source_cache`，原文变化或失败时整轮单次 `BumpArtifactVersion`；透传 `Content` 给 `?with_rules=1` 实现单次拉取。
  - `internal/api/artifact_rebuild.go`、`internal/api/server.go`、`internal/api/traffic.go`：接入 `artifactWakeCh` 与 `withSourceBumpTracker`（防冷启动自失效）。
  - `internal/api/import_rules.go`、`internal/api/preview.go`：补全 `Outbound: a.OutboundNode`。
  - `internal/api/artifacts_status.go`：新增脱敏状态查询 `GET /api/artifacts/status` 与强制重建 `POST /api/artifacts/rebuild?force_fetch=1`。

### 2. 前端交互设计、异常处理与页面反模式（Issue 1）
- **基座修复（G1：Task 5–8）**：
  - `client.ts`：统一 `createRequestSignal`（覆盖 `request`/`requestBlob`/`requestFormData`），超时/取消/断网翻译为中文，提取 `X-Request-ID`。
  - `token.ts`：401 弹框去重；`TokenDialog.vue` 修复 `v-model:open` → `:open` + `@close` 死按钮。
  - `useAsync.ts` / `useCrud.ts`：`seq` 竞态守卫、重入锁、`loadError`/`actionError` 分离、写入成功后重载失败仍视为保存成功。
  - `useNotify.ts` / `SfToast.vue`：最多 3 条堆叠队列，非错误不覆盖错误，支持悬停暂停与关闭。
  - `useConfirm.ts` / `SfConfirm.vue`：排队队列 + 危险操作默认聚焦取消。
  - `SfDialog.vue`：滚动锁计数栈、Esc 栈顶处理、回焦、`:dirty` 关闭确认并将 `requestClose` 暴露给 `#foot` 插槽。
  - `SfTable.vue` / `SfPagination.vue` / `SfResourcePage.vue` / `SfInfoTip.vue` / `SfCopyButton.vue`：首屏 5 行骨架、刷新进度条、错误与空态互斥、弹窗内联错误与保存锁、Teleport 浮层、复制失败提示。
- **页面改造（G2：Task 9, 10a, 10b, 10c）**：
  - `AirportsPage.vue`：语义区分「刷新列表 / 同步节点与缓存 / 检测全部」，结果与错误置顶可关闭，`toggleEnabled` 真部分更新 `{ enabled }`，`refreshAll` 回拉列表，导入规则失败留窗，移动端显示地址。
  - `SettingsPage.vue`：补齐错误条与 404 区分、`resetDefaults()` 布尔默认值修复（`subscribe.artifact_mode='true'`，其余 `'false'`）+ 确认、吸底未保存更改条、产物缓存状态与强制重建面板、数据库备份导出与上传校验面板（含 `!auth_enabled` 与未知态警告）。
  - `SubscriptionsPage.vue`：移除底部重复刷新区块并改为跳转链接，`!strategyLoaded` 禁保存防覆盖，令牌弹窗 `dirty`/`saving`/内联错误。
  - `RuleSourcesPage.vue` / `RulesPage.vue` / `ProfilesPage.vue`：manifest 折叠条、更新结果置顶、逐源失败提示、`raw_json` 改为行内展开、建议应用条吸顶、方案弹窗拆分为 5 个 `SfTabs` 并保护未保存编辑。
  - `LogsPage.vue` / `OverviewPage.vue` / `TasksPage.vue` / `ConvertPage.vue` / `ScriptsPage.vue` / `PipelinesPage.vue` / `SelfNodesPage.vue` / `AppTopBar.vue` / `AppShell.vue`：消除 640px 嵌套双滚动条、新日志横幅防跳动、`fetchSeq` 防竞态、`Promise.allSettled` 局部失败隔离、翻译 `source-refresh`/`maintenance`、转换/对比分 tab、健康灯可点击重探与 `visibilitychange` 恢复探测。
  - 消除 `web/src/pages/*.vue` 中全部静默吞没 API 错误的 `catch {}`（仅余 5 处本地 `Date`/`JSON.parse`/错误体解析兜底）。

### 3. 容器频繁磁盘爆满问题（5 个代码/部署根因）
1. `docker-compose.yml` 缺少日志轮转 → 已补齐 `json-file`（`max-size: "10m"`, `max-file: "3"`）。
2. `internal/api/middleware.go` 无条件打印全量请求 → 已过滤 `/healthz`、`/api/logs`、`/api/version`、`/api/metrics`、`/assets/*`、`/favicon.*` 的成功请求（`<400`），且 401 统一输出 JSON。
3. `internal/api/artifact_rebuild.go` 失败日志每 5s 无节流刷屏 → 已实现边沿/窗口节流。
4. `internal/fetch/cache.go` 与 `internal/mrs/mrs.go` 无 TTL/容量清理 → 已接入 `Prune(30d, 256MB)`（含陈旧 `.*.tmp-*`）与 `PruneCache(7d)`。
5. SQLite 无 `journal_size_limit`/checkpoint 与遗留临时文件清理 → 已设置 `journal_size_limit(67108864)`、启动及每日 03:30 `MaintenanceJob` 清理 `.backup-tmp/` 与 `subforge-self-*`/`subforge-text-*` 并执行 `wal_checkpoint(TRUNCATE)`。

---

## 二、测试与评审证据

| 验证项 | 命令 | 结果 |
| --- | --- | --- |
| 全量 Go 测试 + 静态检查（含真实 SQLite + mock 上游 E2E `TestE2E_NodeRefreshCacheBackupRoundTrip`） | `go test ./... && go vet ./...` | **退出码 0**（全部 39 个测试包通过） |
| 前端类型检查 | `pnpm --dir web typecheck` | **退出码 0**（`vue-tsc --noEmit` 0 错误） |
| 前端单元测试 | `pnpm --dir web test` | **退出码 0**（`27 passed (27)`, `355 passed (355)`） |
| 前端生产构建 | `pnpm --dir web build` | **退出码 0**（`built in 2.84s`） |
| `<template data-testid>` 静态检查 | `Select-String -Path "web\src\pages\*.vue" -Pattern "<template[^>]*data-testid="` | **0 匹配**（退出码 0） |
| G0 独立代码评审 + scoped re-review | 只读评审代理 `1548d31a-d031-4b9c-85a1-f88743d1f3be` | 初审 Findings 1–7 → 全修 → **PASS**（Foundation & Data-Op 双门禁通过） |
| G1+G2 独立代码评审 + scoped re-review | 只读评审代理 `5faf88ab-28aa-42df-919f-c81f491ac2a6` | 初审 3 Important + 8 Minor + 门禁 ⚠️ → 全修 → **PASS**（Foundation & Data-Op 双门禁通过） |

---

## 三、边界声明与部署后核对项

1. **环境限制**：本机为 Windows，涉及 Linux POSIX `0600`/`0700` 文件权限的断言测试（`TestWriteFileAtomic_PermInheritAndSet`）在 Windows 上 Skip；部署至 Linux/Docker 后可复跑确认实际权限。
2. **数据安全边界**：SQLite 主库及导出备份快照为明文存储（含机场订阅地址与令牌），已通过 `SUBFORGE_TOKEN` 鉴权、`0600`/`0700` 权限收敛、API 状态/警告脱敏及 UI 危险/明文提示防护；生产部署务必启用 `SUBFORGE_TOKEN`。
3. **离线恢复约定**：数据库恢复故意限定为离线 CLI（`subforge restore -db <data-dir>/subforge.db -from <backup.db>`），执行前请先停止 `subforge serve`；不支持在线热覆盖运行中主库。
4. **未实现增强项（非阻断）**：数据库静态加密、定时自动备份轮转、转换模板 INI `:dirty` 未保存提示条。
5. **容器磁盘问题上线生效**：更新代码与 `docker-compose.yml` 后需执行 `docker compose up -d --force-recreate` 使日志轮转（`10m × 3`）生效；并建议在宿主机核对旧容器历史日志或数据卷中是否有非 SubForge 产生的大文件。
6. **保留文件**：根目录未跟踪文件 `fix-artifact-report.md` 与 `fix-parse-report.md` 全程未改动、未删除。
