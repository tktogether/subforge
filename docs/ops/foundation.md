# SubForge 地基完整性清单（Foundation Checklist）

- **项目**：SubForge（Go + chi + SQLite + Vue 3 + Vite）
- **基线 HEAD**：`44e6bd6`
- **建立日期**：2026-12-21
- **更新日期**：2026-12-21（G0 + G1 + G2 + G3 全部验收闭环）
- **适用阶段**：交互与产物缓存生命周期修复（`docs/plans/2026-12-21-cache-and-ux-remediation.md`）

| 项目 | 目标平台事实 | 当前能力 | 缺口 | 验证方法（命令/操作） | 通过判据 | 证据 | 状态 | 对应 Task |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 主流程：远端加节点后网页刷新生效 | 服务端 + 浏览器控制台 + `/subscribe` | `refreshOneAirport` 更新 `source_cache`、单次 bump `artifact_version` 并 `wakeArtifactRebuild()`；`?with_rules=1` 单拉复用原文；`withSourceBumpTracker` 防冷启动自失效 | 无 | `go test ./...`（含 `TestE2E_NodeRefreshCacheBackupRoundTrip`） | `/subscribe` 立即返回含新节点正文、ETag 变化、仅 1 次上游拉取 | `internal/api/e2e_cache_backup_test.go` PASS，退出码 0；G0 独立复查 PASS | ✅ | Task 3 |
| 主流程：机场启停切换不丢配置 | 机场管理页 `PUT /api/airports/{id}` | 后端 `PatchAirport` 单事务真部分更新，前端 `toggleEnabled` 仅传 `{ enabled }` | 无 | `go test ./internal/api -run TestAirportPartialUpdate` + G1+G2 评审 | `pipeline`、`failure_policy`、`outbound_node` 省略即保留 | `internal/api/airport_partial_update_test.go` PASS；`AirportsPage.vue:177` 仅传 `{ enabled }` | ✅ | Task 1, 9 |
| 入口可达：缓存状态与强制重建 | 控制台 + HTTP API | 已提供 `GET /api/artifacts/status`、`POST /api/artifacts/rebuild?force_fetch=1` 及设置页诊断/重建面板、机场页「同步节点与缓存」 | 无 | `TestAPIArtifactsStatus_RedactedAndAccurate`、`TestAPIArtifactsRebuild_ForceFetchUpdatesSubscribeOutput` + 前端构建 | 可看到版本号/缓存年龄/陈旧状态，一键触发重建并立即生效 | `internal/api/artifacts_status.go` + `SettingsPage.vue` + `AirportsPage.vue`；双门禁复查 PASS | ✅ | Task 4, 9, 10a |
| 入口可达：访问令牌弹窗可关闭 | `TokenDialog` + `SfDialog` | `TokenDialog.vue` 改为 `:open` + `@close`；`SfDialog` 维护栈顶 Esc 与滚动锁并暴露 `requestClose` | 无 | `pnpm --dir web test`（`TokenDialog.spec.ts`, `SfDialog.spec.ts`） | 弹窗立即关闭且不阻塞页面 | 27/27 test files、355/355 tests PASS | ✅ | Task 5 |
| 平台基础：请求超时/取消/竞态/错误恢复 | 浏览器 SPA + Go API | `client.ts`（`createRequestSignal` 覆盖 `request`/`requestBlob`/`requestFormData`）+ `useAsync`/`useCrud` `seq` 守卫 + `useNotify` 堆叠队列 + `useConfirm` 排队 + `LogsPage` `fetchSeq` | 无 | `pnpm --dir web typecheck; pnpm --dir web test; pnpm --dir web build` | 超时/网络/401/500 均有中文提示与重试入口，无竞态覆写 | `EXIT_CODES typecheck=0 test=0 build=0`；G1+G2 独立复查 PASS | ✅ | Task 6, 7, 8, 9, 10a/10b/10c |
| 平台基础：容器日志与磁盘空间治理 | Docker 容器 + SQLite WAL + 磁盘缓存 | `docker-compose.yml` 配 `json-file` `10m×3` 轮转；中间件跳过高频成功噪声日志；重建失败沿节流；`fetch.Cache.Prune`（含 `.*.tmp-*`）/ `mrs.PruneCache` / `.backup-tmp/` 周期清理；SQLite `journal_size_limit=64MB` + `wal_checkpoint(TRUNCATE)` | 无（宿主机需重建容器生效） | `go test ./internal/fsutil ./internal/fetch ./internal/mrs ./internal/scheduler ./internal/api` | 容器日志限额轮转、失败日志节流、缓存有上限并自动清理、WAL 受控收缩 | 全部单测 PASS，退出码 0；G0 独立复查 PASS | ✅ | Task 4 |
| 数据操作/原子写与秘密保护 | SQLite + 本地缓存/模板/规则源 | 统一 `fsutil.WriteFileAtomic`（回滚 perm=`0`）；`SetSettings`/`PatchAirport` 单事务；DSN `_pragma`（含 Windows `file:///C:/...` 修复）；`user_version=1` + 非 WAL 迁移前备份；在线 `VACUUM INTO` + `POST /api/backup/verify`（413 + `immutable=1`）+ 离线 `subforge restore`（流式/symlink/降级拒绝/自动回滚）；`status` 与 `warnings` 脱敏 | POSIX `0600`/`0700` 权限断言需在 Linux/Docker 环境实跑补充（Windows 环境 Skip）；静态加密与周期自动备份属架构取舍 | `go test ./... && go vet ./...` | 原子写、设置/机场单事务、`user_version` + 迁移前备份、备份校验与脱敏 | `go test ./... && go vet ./...` 退出码 0；G0 & G1+G2 双门禁 PASS | ✅ | Task 2, 4 |
| 安全/恢复：失败态与草稿保护 | 浏览器 SPA + 表单/弹窗 | 错误与空态互斥、反馈置顶就近显示、弹窗遮罩/×/Esc/取消统一 `:dirty` 确认、`resetDefaults` 布尔默认值修复+确认、`strategyLoaded` 防误覆盖、无静默 API `catch {}` | 无 | `pnpm --dir web typecheck; pnpm --dir web test; pnpm --dir web build` + 静态检索 | 错误与空态互斥、反馈就近显示、脏表单关闭拦截、危险操作需确认 | `EXIT_CODES typecheck=0 test=0 build=0`；0 处 `<template data-testid>`；G1+G2 独立复查 PASS | ✅ | Task 5, 8, 9, 10a/10b/10c |

## Backlog 边界

- **允许进 backlog**：可选视觉美化、未来新协议支持、跨节点集群缓存、非关键性能微调、定时自动备份任务、模板 INI `:dirty` 提示。
- **禁止进 backlog**：上述任一主流程断裂、缓存陈旧误报、静默丢数据/丢配置、非原子写、死按钮、报错白屏或缺失预期恢复入口。
