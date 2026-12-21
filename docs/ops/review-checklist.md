# SubForge 评审检查清单（Review Checklist）

## 门禁原则

1. 任何涉及主流程、平台基础、安全/恢复、数据操作完整性的缺口均为 **Foundation / Critical**，不得写入 backlog 或标 Minor 延后。
2. 派发任务评审、scoped 复审或验收时，必须原样附带 `project-lifecycle/references/foundation-gate-block.txt`。
3. 涉持久数据、缓存、秘密、配置、备份或迁移的任务，必须另行原样附带 `project-lifecycle/references/data-operation-gate-block.txt`。

## 任务类型 → 核查清单

| 任务类型 | 必查项 |
| --- | --- |
| **后端 API / 存储 / 缓存** | 输入校验、错误 JSON 契约（含 `X-Request-ID`）、原子写（temp+sync+rename）、权限（含凭据文件 `0600`/`0700`）、单写者/事务/`busy_timeout`、产物版本号守卫与 wake、孤儿缓存清理、真实 SQLite/httptest 测试 |
| **前端基座（`client`/`composables`/`ui`）** | 超时/中止、网络/JSON/HTTP 错误中文映射、401 并发去重、请求 seq 守卫与 `AbortController`、写锁防重提交、写成功与列表刷新失败解耦、Toast 队列/关闭/悬停暂停、Confirm 防悬挂、Dialog 嵌套滚动锁与脏关闭拦截 |
| **前端页面（`pages/*`）** | 五态（首屏骨架/后台刷新/空/成功/错误）、错误与空态严格互斥、反馈就近显示（禁止结果/报错堆页面底部）、无 `catch {}` 静默吞错、行级动作独立 loading/disabled、危险操作确认、分页复用 `SfPagination`、窄屏可用 |
| **验收 / 发布** | `go test ./...`、`pnpm typecheck`、`pnpm test`、`pnpm build`、真实隔离实例端到端验证（含失败注入与恢复路径）、无残留进程与测试目录 |
