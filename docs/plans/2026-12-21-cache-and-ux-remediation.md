# SubForge 交互体验与产物缓存生命周期修复实施计划（Rev 2）

- **Goal**：彻底修复（1）远端新增节点后网页刷新不触发 `source_cache` 与 `sub_artifacts` 刷新的断链缺陷与数据原子性/恢复缺口；（2）全站前端在刷新、加载、失败、竞态、信息架构与“结果堆底部”等交互反模式问题。
- **Architecture**：Go (`chi/v5`) + SQLite (`modernc.org/sqlite`) + 内嵌 Vue 3 + Vite + TypeScript SPA。后端通过统一的 `internal/fsutil.WriteFileAtomic`、DSN 级 PRAGMA、事务化 `SetSettings`、`refreshOneAirport → source_cache → BumpArtifactVersion → wakeCh → rebuildArtifacts` 闭环及 `/api/artifacts/*`、`/api/backup*` 可观测与恢复接口解决缓存与数据完整性；前端通过加固 `api/client`、`useAsync`/`useCrud`/`useNotify`/`useConfirm`、`SfDialog`/`SfToast`/`SfTable`/`SfResourcePage`/`SfPagination` 并逐页重构布局与反馈落点解决交互问题。
- **Tech Stack**：Go 1.26.3、`modernc.org/sqlite`、`chi/v5`、Node 24.21.0、pnpm 11.28.5、Vue 3.5、Vite 8.3、Vitest 5.0、vue-tsc 3.3。
- **Spec / Basis**：
  - [docs/ops/foundation.md](../ops/foundation.md)
  - [docs/ops/review-checklist.md](../ops/review-checklist.md)
  - [docs/superpowers/specs/2026-11-15-subscribe-pregeneration-design.md](../superpowers/specs/2026-11-15-subscribe-pregeneration-design.md)
- **Global Constraints**：
  - 单进程单 SQLite，遵循既有中文错误文案与 `{"error":"..."}` JSON 契约；
  - 保留现有 `artifact_mode` 一键关闭开关、`SaveSubArtifact` 版本守卫与既有 `data-testid` 契约（确需调整时同步更新对应 spec）；
  - 不修改/删除用户未跟踪文件 `fix-artifact-report.md`、`fix-parse-report.md`；
  - 不泄露任何凭据/令牌/完整订阅 URL 到日志、状态接口或报告；
  - 每个 Task 遵循 TDD（先写/补失败测试 → 实现 → 定向与回归测试通过）；涉数据 Task 评审原样附带 `data-operation-gate-block.txt`。
- **Adaptation**：已完成 SubForge 与 TKtermial 的技术栈、平台、术语、ops 文档及依赖差异替换。
- **Foundation**：见 [docs/ops/foundation.md](../ops/foundation.md)，全部缺口已映射为本计划阻塞 Task，无任何地基缺口写入 backlog。

---

## Data Operations 完整矩阵（回应 F1/F2/F3/F4）

### D0 数据资产表

| 资产 | 形态 / Schema | 位置 | 加密 / 权限 | 写入者 | 保留 / 清理 | 备份 / 恢复 | 版本 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `subforge.db`（及 `-wal`/`-shm`） | SQLite 主库（含 `airports`/`self_nodes`/`proxy_groups`/`rules`/`rule_providers`/`profiles`/`sub_tokens`/`scripts`/`pipelines`/`source_pipelines`/`config`/`fetch_audit`/`source_cache`/`sub_artifacts`） | `<dataDir>/subforge.db` | 明文含凭据（订阅 URL/节点密码/令牌）；目标权限 `0600`，目录 `0700` | 单进程 `store.DB` | `fetch_audit` 留 500 条；`source_cache` 改 URL/删机场清理；删令牌级联删 `sub_artifacts` | `VACUUM INTO` 在线快照导出 + 完整性校验 + 恢复指引 | 幂等 `migrate()` + `config` 键 |
| `config['subscribe.artifact_version']` | 整数计数器文本 | `subforge.db` | 无 | `BumpArtifactVersion` | 常驻 | 随 DB | 递增整数 |
| `source_cache` | `(url, content, fetched_at)` | `subforge.db` | 明文含节点凭据 | `engine.prefetchSources`, `SourceRefreshJob`, `refreshOneAirport` | 改 URL/删机场/启动后清理孤儿 | 可重建（重拉上游） | 无独立 schema version |
| `sub_artifacts` | `(token, profile_id, target, version, body, etag, generated_at)` | `subforge.db` | 明文含节点凭据 | `backfillSubArtifact`, `rebuildOneToken` | 删令牌级联删 | 可重建 | `version` 守卫 + `target` |
| `fetch.Cache` | `<sha256>.body` + `.meta.json` | `<dataDir>/cache/`（或指定缓存目录） | 明文含订阅原文；目录 `0700`、文件 `0600`（旧文件写时收敛） | `fetch.Fetcher` | 无界（列后续运维关注，本次收紧原子写与权限） | 可重建 | 无 |
| `template.ini` / `override.*` | INI / YAML 文本文件 | `-config` / `template.path` / `override.path` | 含规则与配置；保留原权限/symlink 目标 | `template_api`, `override_api`, 外部编辑 | 保留 `.bak` | 可从 `.bak` 恢复 | 无 |
| 规则源清单与版本文件 | `manifest.yaml`, `.current-versions.json`, `<src>-<ts>.yaml`, `.mrs` | 规则源输出目录 | 明文 | `manifest`, `mrs`, `rulesources`, `rulesources_write` | 多版本文件保留 | 内建 `rollbackRuleSource` + `.bak` | 时间戳版本 + 指针 |
| 自建节点临时文件 | 分享链接临时文件 | `os.MkdirTemp` | 明文 `0600` | `subscription.go:1164` | 请求/重建 `defer cleanup()` 清理 | 可重建 | 无 |
| 在线备份临时快照 | `<dataDir>/.backup-tmp/<rand>.db` | `<dataDir>/.backup-tmp/` | 明文含凭据；目录 `0700`、文件 `0600` | `GET /api/backup` | 流式传输后立即删除 + 服务启动清理残留 | 仅中转 | `PRAGMA integrity_check` |

### D1 生命周期操作矩阵

| 操作 | 应有 | 现状 | UI/API 入口 | 写路径 / 原子性 | 失败后状态 / 恢复入口 | 测试 |
| --- | --- | --- | --- | --- | --- | --- |
| 创建 / 读取 / 更新 / 删除（业务资源） | 是 | 是（有缺陷：`PUT /api/airports/{id}` 清空 `pipeline`） | REST `/api/*` + 控制台 | SQLite 参数化 + `touchArtifacts` | 错误 JSON 契约；前端保留草稿 | Task 1 |
| 手动刷新远端节点并刷新产物缓存 | 是 | 缺（只改 `node_count`/traffic） | `POST /api/airports/{id}/refresh`、`/api/airports/refresh` | 先写 `source_cache` 再 `BumpArtifactVersion` + 末尾 `wake` | 失败保留旧流量/记 `traffic_err`；仍可重试或强制重建 | Task 2 |
| 产物缓存状态查询（脱敏） | 是 | 否（Expected & Missing） | `GET /api/artifacts/status` + 设置页 | 只读（**不返回完整订阅 URL 或令牌**） | — | Task 4 |
| 强制重建产物缓存 | 是 | 否（Expected & Missing） | `POST /api/artifacts/rebuild?force_fetch=1` + 设置页 | 可选清空/强拉源缓存 → bump → 立即唤醒/执行重建 | 返回逐源/逐令牌结果与错误，保留健康旧值 | Task 4 |
| 孤儿 `source_cache` 清理 | 是 | 否（Expected & Missing） | `UpdateAirport`（改 URL）/`DeleteAirport` + `/api/artifacts/rebuild` | SQLite DELETE 无引用 URL | 不影响健康机场 | Task 3 |
| 配置文件原子写与 `.bak` | 是 | 部分（`template`/`override`/`manifest`/`mrs`/`rulesources` 非原子） | `PUT /api/template`, `/api/override`, 规则源写入 | `fsutil.WriteFileAtomic`（同目录 `CreateTemp` + `Sync` + `Close` + `Rename`，保留 symlink 目标/权限，Windows/bind-mount 回退） | 失败保留原文件与 `.bak` | Task 3 |
| 设置批量原子保存 | 是 | 否（无事务、N 次 bump） | `PUT /api/settings` | 单个 SQLite `tx` 内直写 SQL（不调 `setConfig` 防单连接死锁）→ 提交后 1 次 bump + wake | 中途失败全回滚，旧设置保留 | Task 3 |
| 数据库在线备份导出 | 是 | 否（Expected & Missing） | `GET /api/backup` + 设置页（未设 `-token` 时强警告） | `VACUUM INTO` 指向 `dataDir/.backup-tmp/` 下**尚未存在**的文件路径，`0600`，响应 `no-store` + `attachment` | 失败清理临时文件；启动时清理 `.backup-tmp/` | Task 4 |
| 数据库备份校验 & 恢复 | 是 | 否（Expected & Missing） | `POST /api/backup/verify`（只读校验 `integrity_check` + 表清单）+ 受控 CLI `subforge restore`（或明确停机替换说明 + 校验入口） | 上传到临时 `0600` 文件校验 `PRAGMA integrity_check`；恢复仅在离线/受控命令执行并自动留 `.bak` | 损坏文件拒绝恢复，原 DB 保持不动 | Task 4 |
| 崩溃 / 断电恢复 | 是 | 部分（WAL 模式） | 启动自动 | DSN `_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)` + 启动清理 `.backup-tmp/` | SQLite WAL 自动回滚；文件写入保留原文件/`.bak` | Task 3, 4 |
| 迁移 / 升级 / 卸载 | 是 | 幂等 `migrate()`；无桌面卸载器（N/A） | 启动自动 | 幂等建表/加列 + `SyncArtifactBuild` | 失败直接中止启动不损坏原数据 | 既有 + 回归 |
| 主密钥轮换 | N/A | N/A（无客户端加密密钥库） | — | — | — | N/A |

### D2 写路径与一致性检查

- **单连接池不死锁原则**：`store.Open` 固定 `SetMaxOpenConns(1)`；任何 `BeginTx` 内部**严禁**调用会经 `d.db.ExecContext` / `m.db.Raw()` 的方法（如 `setConfig`/`deleteConfig`/`touchArtifacts`）。`SetSettings` 在 `tx` 内直接 `INSERT/DELETE`，`Commit()` 成功后仅调用 1 次 `BumpArtifactVersion` + `wakeArtifactRebuild`。
- **DSN 级 PRAGMA**：`busy_timeout=5000`、`foreign_keys=1`、`journal_mode=WAL` 通过 SQLite DSN `_pragma=...` 参数设置，保证 `ConnMaxLifetime(1h)` 轮换连接后参数不丢失。
- **原子写范围**：覆盖 `internal/fetch/cache.go`、`internal/api/template_api.go`、`internal/api/override_api.go`、`internal/manifest/manifest.go`、`internal/manifest/save.go`、`internal/mrs/mrs.go`、`internal/subforge/rulesources.go`、`internal/subforge/rulesources_write.go`。
- **先内容、后版本、最后唤醒**：所有刷新链路必须遵循 `PutSourceCache` →（全部副作用完成，如 `importRulesAfterRefresh`）→ `BumpArtifactVersion` → `wakeArtifactRebuild()`，避免半更新状态被提前重建。

### D3 失败矩阵

| 失败模式 | 停留状态 | 数据受损 | 旧值保留 | 恢复入口 |
| --- | --- | --- | --- | --- |
| 手动刷新上游失败 | `traffic_err` 已记录 | 否 | 流量/缓存原文保留 | 行内重试 / 检测可用性 / 强制重建 |
| `?with_rules=1` 规则导入失败 | 节点与缓存已更新，`import.err` 返回原因 | 否 | 旧规则源保留 | 页面内结果条明确提示，独立重试「更新规则源」 |
| `SetSettings` 写入中途失败 | 事务回滚 | 否 | 原设置全部保留 | 表单保留草稿，修正后重试保存 |
| `WriteFileAtomic` 写盘/rename 失败 | 清理临时文件并返回错误 | 否 | 原文件完整 + `.bak` | 前端保留编辑草稿，可重试保存 |
| `VACUUM INTO` / 备份导出失败 | 清理临时快照并返回 JSON 错误 | 否 | 主 DB 无任何改动 | 设置页显示错误与重试按钮 |
| 备份文件损坏（校验/恢复） | `integrity_check != ok` 拒绝 | 否 | 原 DB 无任何改动 | 提示具体校验失败原因 |
| 并发写 / 外部 CLI 读锁 | `busy_timeout=5000` 等待后正常完成或返回明确错误 | 否 | 是 | 可重试 |
| 进程崩溃 / SIGKILL | 重启后 WAL 自动恢复 + 清理 `.backup-tmp/` | 否 | 原文件与主库完好 | 自动恢复 |

### D4 秘密与数据丢失矩阵

- **脱敏约束**：`GET /api/artifacts/status` 仅返回 `airport_id`、`name`、`cache_age_sec`、`cache_bytes`、`stale`、`content_hash_short`（前 12 位 hex）、令牌 `name`、`token_masked`（前 4 + `…` + 后 4）、`target`、`version`、`generated_at`；**严禁返回完整订阅 URL、原始 `sub_token` 或节点内容**。
- **权限收敛**：`fetch.Cache` 目录 `0700`、文件 `0600`；`.backup-tmp` 目录 `0700`、临时快照 `0600`；`subforge.db` 若已存在则启动时 `chmod 0600`（Windows 上忽略 POSIX chmod 差异不报错）。
- **无鉴权提示**：未配置服务 `-token` 时，设置页备份导出区显式展示高风险警告（「当前未设置访问令牌，任何可访问控制台的人均可下载含凭据的数据库快照」）。

### D5 兼容与版本

- 保持既有 `TestBumpArtifactVersion_TrafficNoBump` 语义（`UpdateAirportTraffic` / `UpdateAirportNodeCount` 本身不 bump；bump 落在 `refreshOneAirport` / `RefreshAirportTraffic` 层）。
- `PUT /api/airports/{id}` 升级为向后兼容的部分更新（所有字段改为指针，省略=保留原值，空串=清空）；既传全量字段的调用行为不变。
- `POST /api/airports/refresh?with_rules=1` 复用已拉取原文（单次上游拉取）；同步改写依赖双拉行为的既有测试 `TestAPIAirportsRefreshWithRulesImportFailureDoesNotFailRefresh`。
- `401` JSON 化保留 `WWW-Authenticate` 头；前端 `client.ts` 保留 `stripStatusPrefix` 兼容既有纯文本 401 单测。
- `useNotify` 保留 `notifyState.{open,text,kind,seq}` 映射最新通知以兼容 `useNotify.spec.ts`；`useCrud` 保留 `error`（computed `loadError || actionError`）以兼容 `useCrud.spec.ts`。

---

## 任务清单（调整依赖顺序，回应 F5/F6/F7/F8）

### 批次 G0：后端缓存闭环、原子写、备份与接口契约
- **Task 1（机场部分更新契约）**：`internal/api/subscription.go` 的 `PUT /api/airports/{id}` 全部字段改为可选指针（`*string`/`*bool`，省略即保留原值，显式传入才校验并更新），补 API 单测验证省略 `pipeline` 不清空、仅传 `{enabled: false}` 可正常切换。
- **Task 2（原子写、DSN PRAGMA、事务化设置与孤儿缓存清理）**：
  - 新增 `internal/fsutil/atomic.go`（`WriteFileAtomic(path, data, perm, backup)`：同目录 `os.CreateTemp` + `Sync` + `Close` + `Rename`，保留 symlink 目标/权限，失败清理临时文件，Windows/bind-mount 目标存在时安全替换）；
  - 接入 `internal/fetch/cache.go`（目录 `0700`、文件 `0600`）、`internal/api/template_api.go`、`internal/api/override_api.go`、`internal/manifest/manifest.go`、`internal/manifest/save.go`、`internal/mrs/mrs.go`、`internal/subforge/rulesources.go`、`internal/subforge/rulesources_write.go`；
  - `internal/fetch/fetcher.go`：`res.FromCache == true` 时跳过 Fallback UA 补取，补 304 回归测试；
  - `internal/store/store.go`：DSN 注入 `_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)`（验证 `ConnMaxLifetime` 重连后仍生效）；新增 `DeleteSourceCache`、`PruneSourceCache`、`CountOrphanSourceCache`；在 `UpdateAirport`（改 URL 时）与 `DeleteAirport` 后清理孤儿缓存；
  - `internal/subforge/settings.go`：`SetSettings` 使用 `BeginTx` 直接在 `tx` 内执行 `INSERT`/`DELETE`（**不调 `setConfig`/`deleteConfig` 防死锁**），`Commit()` 成功后仅调用 1 次 `BumpArtifactVersion`，并补“失败全回滚 + 成功仅 bump 1 次 + 无死锁”单测。
- **Task 3（打通节点缓存刷新闭环 + wake channel）**：
  - `internal/subforge/traffic.go`：`TrafficRefreshResult` 增加非 JSON 字段 `Content []byte` 与 `ContentChanged bool`；`refreshOneAirport` 拉取成功后对比旧 `source_cache`，无旧缓存或内容变化则写入 `PutSourceCache` 并置 `ContentChanged=true`；`RefreshAirportTraffic` 与 `RefreshAirportTrafficByID` 在 `ContentChanged || failed` 时 bump `artifact_version`（**不改 `UpdateAirportTraffic`/`UpdateAirportNodeCount`**，保留 `TestBumpArtifactVersion_TrafficNoBump`）；
  - `internal/api/traffic.go` & `import_rules.go`：`?with_rules=1` 时复用已拉到的 `res.Content` 消除双重拉取，仅在整次 handler 末尾（`importRulesAfterRefresh` 之后）发送一次 wake；`import_rules.go` 与 `preview.go` 补传 `Outbound: a.OutboundNode`；同步更新 `TestAPIAirportsRefreshWithRulesImportFailureDoesNotFailRefresh`（用解析失败/写库失败验证不阻断刷新）；
  - `internal/convert/engine.go`：`prefetchSources` 在 TTL 过期/未命中写回 `source_cache` 前后对比旧内容，若变化则调用可选 `OnSourceChanged` 回调触发 bump；
  - `internal/api/artifact_rebuild.go` & `server.go`：增加缓冲为 1 的非阻塞 `wakeCh`（先消耗信号再执行 `rebuildArtifacts`，防漏唤醒）；在手动刷新、`SetSettings`、`template_api`、`override_api`、规则源更新后触发 `wakeArtifactRebuild()`。
- **Task 4（产物缓存可观测性、强制重建、DB 备份校验/导出、JSON 401 & 磁盘膨胀/日志治理闭环）**：
  - `GET /api/artifacts/status`：返回版本号、开关、刷新间隔、各令牌产物摘要（**`token_masked`，不含原始令牌/完整订阅 URL**）、各机场 `source_cache` 年龄/字节数/短哈希、孤儿数量、磁盘缓存体积（`fetch.Cache` 文件数/字节数、`subforge.db` / `-wal` 字节数）；
  - `POST /api/artifacts/rebuild`：可选 `?force_fetch=1`（强制刷新启用机场并更新 `source_cache` + 清理孤儿缓存 + 执行缓存 prune + `wal_checkpoint(TRUNCATE)` + bump + 同步重建并返回结果摘要）；
  - `GET /api/backup`：在 `<dataDir>/.backup-tmp/`（`0700`）下用**尚未创建**的随机路径执行 `VACUUM INTO`，设 `0600`、`PRAGMA integrity_check` 通过后流式下载（`Content-Disposition: attachment` + `Cache-Control: no-store`），结束删除；启动时自动清理残留 `.backup-tmp/`；
  - `POST /api/backup/verify`：接收上传 SQLite 快照，在临时 `0600` 文件执行只读 `PRAGMA integrity_check` 与关键表清单检查（返回是否可恢复 + 说明），不覆盖运行中主库；并提供 `subforge restore -db <path> -from <backup>` 受控离线恢复子命令（恢复前校验 `integrity_check` 并保留原库 `.bak`）；
  - **schema 版本与迁移前备份**：`internal/store/store.go` 增加 `PRAGMA user_version` 声明（当前版本 1）；非新库启动执行 `migrate()` 前自动留一份 `subforge.db.pre-migrate.bak`（仅在 `user_version < current` 时）；DSN 注入 `_pragma=journal_size_limit(67108864)`，启动与定期维护执行 `PRAGMA wal_checkpoint(TRUNCATE);`；
  - **磁盘膨胀与日志治理（根治容器盘满）**：
    - `docker-compose.yml` 增加 `logging: { driver: json-file, options: { max-size: "10m", max-file: "3" } }`；
    - `internal/api/middleware.go`：`console.Println` 过滤高频低价值噪音（`/healthz`、`/api/logs`、`/api/version`、`/api/metrics`、`/assets/*`、`/favicon.*`，状态 >= 400 仍打印）；
    - `internal/api/artifact_rebuild.go`：将 `rebuildOneToken` 的构建/引擎/必失败源/读版本号/列令牌错误全部接入状态迁移节流器（同一令牌连续失败仅首次与恢复时各记一行，绝不每 5s 刷屏）；
    - `internal/fetch/cache.go`：新增 `Prune(maxAge, maxBytes)`（按 mtime 清理过期及超限最旧条目）与 `Stats()`（文件数/总字节）；默认 `30 天 / 256MB`；
    - `internal/mrs/mrs.go`：新增 `PruneCache(cacheDir, maxAge)` 清理过期 `.mrs`；
    - 启动清理与定时维护（`scheduler` 每日或每小时维护任务）：清理 `dataDir/.backup-tmp/`、过期 `fetch.Cache`、孤儿 `source_cache`、过期 `.mrs`、执行 `wal_checkpoint(TRUNCATE)`；清理 `/tmp` 中遗留的 `subforge-self-*` / `subforge-text-*`（mtime > 1h，避免误删并发请求）；
    - `internal/api/middleware.go`：401 统一输出 JSON `{"error":"...","code":"unauthorized","request_id":"..."}`（保留 `WWW-Authenticate`）；
  - **无未决风险收口**：如仍使用明文 SQLite（无静态加密口令层），在 `docs/ops/foundation.md` 与 `SettingsPage` 显式声明依赖操作系统 `0600`/`0700` 与访问令牌 `-token` 保护（绝不默默忽略）。

### 批次 G1：前端交互基础设施加固
- **Task 5**：修复 `TokenDialog.vue` `v-model:open` → `:open` + `@close`；升级 `SfDialog.vue`（嵌套打开计数栈控制 `body.style.overflow`、`dirty` 关闭拦截与回焦触发元素）；加固 `SfConfirm.vue`（危险框默认聚焦取消）与 `SfCopyButton.vue`（失败 toast + unmount 清 timer）；优化 `SfInfoTip.vue`（防滚动容器裁切、支持点击展开）。
- **Task 6**：升级 `web/src/api/client.ts` 与 `token.ts`：默认超时（可按请求覆盖）、安全 JSON 解析、网络/超时/取消中文错误文案、捕获 `X-Request-ID` 存入 `HttpError`、401 并发去重（单次弹框不风暴）、保留 `stripStatusPrefix` 兼容既有单测。
- **Task 7**：升级 `web/src/composables/`：
  - `useAsync.ts`：seq 守卫 + `AbortController` + 区分 `loading`/`refreshing` + `errorDetail`；
  - `useCrud.ts`：拆分 `saving`/`deleting`/`loadError`/`actionError`，保留 `error` computed 别名兼容 `useCrud.spec.ts`；写成功但重载失败不误报写入失败；
  - `useNotify.ts` + `SfToast.vue`：队列堆叠（最多 3 条）、手动关闭按钮、悬停暂停、错误不自动被 info/ok 覆盖，同时保持 `notifyState.{open,text,kind,seq}` 映射最新条目兼容 `useNotify.spec.ts`；
  - `useConfirm.ts`：并发确认排队不悬挂。
- **Task 8**：升级 `SfTable.vue`（刷新保留已有行 + 轻量顶部进度指示，首屏多行骨架）、`SfResourcePage.vue`（5 行骨架、错误与空态严格互斥、弹窗 `saving` 锁与内联错误、复用 `SfPagination`）、`SfPagination.vue`（集成每页条数选择、仅在需要时展示、翻页通知滚回表头）。

### 批次 G2：逐页交互修复与信息架构/布局重构（拆分为 9 / 10a / 10b / 10c）
- **Task 9（`AirportsPage` 核心改造）**：
  - 顶栏明确区分 **刷新列表** 与 **同步节点与缓存**（触发上游刷新+写缓存+重建产物，可选连带更新规则源）与 **检测全部**；
  - 将刷新/导入/检测摘要与错误移至表格上方紧凑可关闭结果区（消除表底堆积），行级刷新/检测加独立 loading/disabled；
  - `refreshAll` 自动 `await load()`；`confirmImportRules` 保持弹窗显示 loading 并消除双 `notify` 覆写；
  - `toggleEnabled` 仅传 `{ enabled: value }`（依赖 Task 1 真正部分更新）；
  - 操作列优化（触屏友好）、窄屏可看订阅地址、清除静默 `catch {}`、`previewProcess` 加竞态守卫。
- **Task 10a（`SettingsPage` & `SubscriptionsPage`）**：
  - `SettingsPage`：补渲染 `error` + 重试；`loadTemplate` 区分 404 与其他错误；**修复 `resetDefaults()` 按 `kind === 'bool'` 回填默认值（`artifact_mode='true'`，其余 bool `'false'`，非 bool `''`）并加二次确认**；粘性底部保存栏（脏状态 + 放弃更改）；新增「产物缓存状态 & 强制重建」与「数据库备份导出 / 校验」（无 `-token` 显式高风险警示）面板；
  - `SubscriptionsPage`：移除底部重复「刷新全部机场」面板（保留跳转机场页指引，如既有 spec 引用 `block-refresh` 则同步更新）；`loadStrategy` 失败禁用保存避免默认值覆写；令牌弹窗加 `saving` 锁与内联错误；加载中不闪空态；删当前令牌自动选中下一个。
- **Task 10b（`RuleSourcesPage` / `RulesPage` / `ProfilesPage`）**：
  - `RuleSourcesPage`：Manifest 路径收敛为紧凑可折叠信息条；更新结果移至表格上方可关闭；`updateAll` 准确区分部分失败；`updateOne` 补成功提示；规则选择器搜索/翻页加竞态守卫；
  - `RulesPage`：规则集 `raw_json` 改为**行内展开**（不再掉表底）；规则建议增加粘性待应用栏；清除静默 `catch {}`；
  - `ProfilesPage`：给 12 区块超长编辑弹窗增加分区锚点 Tab 导航（`基础 / 规则源 / 最终组 / 节点来源 / 层顺序`）与脏关闭保护；弹窗内错误与 `saving` 锁；预览失败留在弹窗内可重试。
- **Task 10c（`LogsPage` / `OverviewPage` / `TasksPage` / `ConvertPage` / `ScriptsPage` / `PipelinesPage` / `SelfNodesPage` / `AppTopBar`）**：
  - `LogsPage`：取消 640px 双滚动条嵌套，自动刷新改为「有 N 条新日志 · 点击查看」不打断阅读提示条，修正 `scroll-bottom` 语义；防轮询重叠；
  - `OverviewPage`：仅在空数据时展开「首次使用路径」，有数据时折叠为紧凑入口；首屏骨架；`Promise.allSettled` 隔离局部失败；清理重复 `.ov-resources` CSS；
  - `TasksPage`：翻译 `source-refresh` 中文名、首屏骨架；
  - `ConvertPage`：拆分为「转换 / 对比」Tab；错误就近展示（不再掉双栏底部）；结果面板显示转换中 loading 与「参数已变更」提示；
  - `ScriptsPage` / `PipelinesPage`：拆分删除错误与列表错误；
  - `SelfNodesPage`：管线配置与节点列表刷新联动并上提；
  - `AppTopBar` / `AppShell`：引擎状态灯支持点击重探并监听 `visibilitychange`。

### 批次 G3：验证、独立代码评审与实机验收
- 后端：`go test ./...`（含新增 `fsutil` 原子写、DSN PRAGMA 重连、`SetSettings` 事务回滚与单次 bump、`refreshOneAirport` 节点变化→`source_cache`→bump→wake、`VACUUM INTO` 备份与 `integrity_check` 校验、`artifacts/status` 脱敏断言、JSON 401）；
- 前端：`pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build`；
- 真实隔离端到端验证：启动隔离 SQLite 数据目录 + 本地 mock 上游 HTTP 服务 → 初始 `/subscribe` 命中产物缓存 → mock 上游**新增 1 个节点（规则不变）** → 调用刷新接口 → 验证上游仅拉取 1 次、`/subscribe` 立即返回新节点与新 ETag、`GET /api/artifacts/status` 无完整订阅 URL/令牌、`GET /api/backup` 下载并通过 `POST /api/backup/verify`；
- 清理隔离进程（按 PID）与临时目录，归档验收报告 `docs/reports/2026-12-21-cache-and-ux-acceptance.md`。
