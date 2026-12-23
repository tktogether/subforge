# 规则源编辑界面实施计划（Rev 2）

- **Goal**：为规则源补齐编辑入口，单个弹窗与单个后端接口完成名称、订阅地址、输入格式与出网节点的修改，并保证改名迁移与失败回滚的一致性。
- **Architecture**：Go（chi + SQLite）提供 `POST /api/rule-sources/edit`，`Manager.EditRuleSource` 与现有改名共用一条清单节点级修改与跨文件迁移流程；Vue SPA 规则源页用编辑弹窗替换独立改名与出网弹窗。
- **Tech Stack**：Go 1.26.3、Vue 3.5、TypeScript、Vite 8.3、Vitest 5.0。
- **Spec**：`docs/superpowers/specs/2026-12-23-rule-source-edit-design.md`
- **约束**：
  - 不提交 git，工作区交给用户审阅。
  - 不修改未跟踪文件 `coverage/`、`fix-artifact-report.md`、`fix-parse-report.md`。
  - 不删除现有 `/api/rule-sources/rename`、`/api/rule-sources/outbound` 接口。
  - 遵循既有中文错误文案与 `{"error":"..."}` JSON 契约。
  - UI 沿用现有 Sf 组件与设计令牌，不新增原生弹窗。
  - 产品按单实例部署，规则源写操作用进程内互斥锁串行化；多实例写同一数据目录不在支持范围并在文档说明。
- **Foundation**：见 [docs/ops/foundation.md](../ops/foundation.md)。本次补齐「规则源编辑」入口缺口，完成后在清单记录证据。
- **Review Focus**：
  - 改名与字段更新同次执行不得留下「版本已迁移但清单未写」「清单已写但绑定未迁移」等中间状态。
  - 机场来源不可编辑；重名、保留前缀、仅大小写变更、非法名称、空地址、非法输入格式、非法出网节点必须在写盘前拒绝。
  - 清单写回只改目标来源目标字段，保留未知字段、注释、其他来源与 `output`。
  - 前端失败时保留弹窗与草稿，不静默吞错；机场来源按钮禁用；保存期间禁止关闭与并发操作。

## Data Operations

### 资产与操作矩阵

| 资产 | 位置 | 操作 | 写入路径 / 原子性 | 失败恢复 | 测试 |
| --- | --- | --- | --- | --- | --- |
| `manifest.yaml` | `rules.manifest_path` 或数据目录 | 更新来源字段；可选改名 | YAML 节点级最小修改 → 结构校验 → `fsutil.WriteFileAtomic` + `.bak`（新文件 `0600`） | 写失败保留原文件；`.bak` 为编辑前完整内容 | Task 1 |
| 版本文件 `<源>-<时间戳>.<ext>` | 规则输出目录 | 改名时逐个重命名 | 预检目标不存在后 `os.Rename`，失败反向恢复 | 反向重命名已改文件 | Task 1 |
| `.current-versions.json` | 规则输出目录 | 改名时迁移键与文件名；删除时清理键 | 加锁读改写，`fsutil.WriteFileAtomic` | 改名失败恢复旧指针 | Task 1 |
| 方案 `rule_sources` / 最终组 `rule:<名>` 覆盖 | SQLite `profiles` | 改名时更新绑定与覆盖键 | `UpdateProfileBindings` 单事务 | 失败恢复清单、指针与版本文件 | Task 1 |
| `input_format` 列表回显 | `GET /api/rule-sources` | 只读新增字段 | — | — | Task 1 |

### 写路径与锁顺序

- `Manager` 增加规则源写锁 `ruleSourcesMu`（互斥），覆盖：`EnsureRuleManifest`、`AddRuleSource`、`SetRuleSourceOutbound`、`RemoveRuleSource`、`RenameRuleSource`/`EditRuleSource` 共享流程、`UpdateRuleSourceOne`、`UpdateRuleSources`、`RollbackRuleSource`、`SaveAirportRuleSource`。
- 共享流程内先持有 `ruleSourcesMu`，内部调用 `currentVersionsMu`；其他路径不得反向获取，避免死锁。
- `RemoveRuleSource` 在成功删除后清理 `.current-versions.json` 中该源的键（失败不阻断删除，保留版本文件）。
- 多实例并发写同一数据目录不支持；Wiki 与 foundation 说明单实例假设。

### 预期但缺失操作（含评审处置）

- 机场规则源不允许在此编辑：由机场维护，明确返回 400，不属缺口。
- `output.format`、`output.path` 不在规则源编辑范围：由设置或清单管理。
- `update_interval`、`type` 当前不参与调度/逻辑，不提供编辑。
- 保存编辑不自动拉取上游：界面提示需点击「更新」。
- 编辑不新增/删除版本文件：当前版本保持，下一次更新生成新版本。
- 既有系统级限制（本次不改造，记录为残余风险并在验收报告注明）：
  - 多阶段改名的进程崩溃恢复日志（C2）——所有现有改名路径共有，需独立设计。
  - 规则源文件纳入统一备份/恢复 API（C4）——SQLite 备份已存在，清单 `.bak` 为手工恢复路径，属既有平台能力缺口。
  - 清单/指针 schema 版本声明（I7）——本次不改变字段集合，编辑保留未知字段。

### 兼容

- `input_format` 历史值 `yaml`、`clash` 保留可读；编辑归一化允许 `auto/ini/clash/yaml` 与空。
- 新增 API 字段与端点均为增量；旧 `/rename`、`/outbound` 保留。
- 旧程序读取编辑后的清单：未修改字段与未知键保持原样。

## 任务

### Task 1：后端编辑接口、节点级清单修改与并发保护

**文件**
- 修改 `internal/subforge/subforge.go`（`Manager` 增加 `ruleSourcesMu`）
- 修改 `internal/subforge/rulesources.go`（`RuleSourceStatus` 增加 `InputFormat`、列表填充、EnsureRuleManifest 权限、UpdateRuleSources/Rollback 锁）
- 修改 `internal/subforge/rulesources_write.go`（写锁、共享变更流程、`EditRuleSource`、保留前缀/大小写校验、删除清理指针）
- 修改 `internal/subforge/airport_rules.go`（`SaveAirportRuleSource` 持锁，`upsertManifestSource` 为内部无锁助手）
- 修改 `internal/manifest/save.go`（节点级 source 修改 + 字节写回函数）
- 修改 `internal/api/rule_sources.go`（`handleAPIRuleSourceEdit`、Add 输入格式校验）
- 修改 `internal/api/server.go`（路由）
- 新建 `internal/manifest/save_edit_test.go`
- 新建 `internal/subforge/rulesource_edit_test.go`
- 新建 `internal/api/rule_sources_edit_test.go`

**接口与实现**
1. `RuleSourceStatus` 增加 `InputFormat string `json:"input_format"``，`ListRuleSources` 填入 `s.InputFormat`。
2. `manifest/save.go` 增加节点级修改 API（名称可按实现调整，但语义固定）：
   - 输入原清单字节、旧名称、字段补丁（`Name`/`URL`/`InputFormat`/`OutboundNode` 可为“不修改”或新值）；输出新字节。
   - 使用 `yaml.Node` 定位 `sources` 中有效名称等于旧名称的映射节点；只修改/追加/删除目标键；保留注释、未知键（如来源级 `format:`）、其他来源、`output` 与原有相对路径。
   - 修改后反序列化校验（URL 非空、名称唯一）；校验通过才返回。
   - 增加字节写回函数（`fsutil.WriteFileAtomic(path, b, 0, true)`）。
3. `rulesources_write.go`：
   - 增加 `RuleSourceEdit{Name, NewName, URL, InputFormat, OutboundNode string}` 与 `EditRuleSource(ctx, edit) (string, error)`。
   - 输入归一化：所有字段 `TrimSpace`；`NewName` 为空沿用 `Name`；`InputFormat` 转小写并校验允许集合（空/`auto`/`ini`/`clash`/`yaml`）；`OutboundNode` 用 `NormalizeOutboundNode` 并校验自建节点存在；`URL` 非空。
   - 拒绝机场来源；新名称变化时调用 `validateRuleSourceRenameName`，并在共享校验中拒绝 `airport-` 前缀（大小写不敏感）；名称变化若仅大小写不同则拒绝（RenameRuleSource 与 EditRuleSource 同口径）。
   - 重构 `RenameRuleSource` 与 `EditRuleSource` 共用内部流程：清单读取、存在/重名校验、版本文件预检、方案绑定/覆盖键预检、清单节点级修改与校验、旧清单字节读取、按需文件重命名、清单字节写入、按需方案绑定事务、失败按既有顺序回滚。改名分支的对外错误文案与既有测试保持兼容。
   - 无改名时跳过版本文件、指针与方案绑定迁移，仅原子写回清单。
   - 为共享流程与所有规则源写方法加 `m.ruleSourcesMu`；`RemoveRuleSource` 清理 `.current-versions.json` 键；`AddRuleSource` 使用归一化/校验后的输入格式。
4. `internal/api/rule_sources.go` 新增 `handleAPIRuleSourceEdit`：
   - 仅 POST；解析 `{name,new_name,url,input_format,outbound_node}`。
   - 调用 `EditRuleSource`；`ErrRuleSourceRenameInternal` 或内部失败返回 500；错误文本含「不存在」返回 404；含「已存在」返回 409；其余 400。
   - 成功返回 `{"ok": true, "manifest_path": path, "name": <去空白后的生效名称>}`，调用 `wakeArtifactRebuild()`。
5. `server.go` 增加路由 `r.Post("/api/rule-sources/edit", s.handleAPIRuleSourceEdit)`。
6. `EnsureRuleManifest` 新文件权限改 `0600`；`AddRuleSource` 输入格式校验与前端一致。

**测试（先失败后通过）**
- `manifest`：节点级修改保留注释、未知键、其他来源 `format:`、`output` 相对路径；改名成功；校验失败；`.bak` 等于编辑前完整字节。
- `subforge`：
  - 仅编辑 URL/输入格式/出网节点：清单字段更新，其他字段与来源保留，`.bak` 生成且内容等于旧清单。
  - 改名同时编辑字段：版本文件、指针、方案绑定、最终组覆盖键共同迁移。
  - 校验：空名、空 URL、机场来源、不存在来源、重名、非法新名称、`airport-` 保留前缀、仅大小写改名、非法输入格式、非法出网节点/不存在自建节点；失败时清单与版本文件不变。
  - 同名编辑不触发迁移；省略字段语义（空 `new_name` 保名、空 `input_format` 清空、空 `outbound_node` 清空）。
  - 输入格式归一化（`INI` → `ini`、非法值拒绝）；Add 路径校验。
  - 写入失败回滚（改名+字段更新+方案绑定失败时清单、版本、指针、绑定恢复）。
  - 删除清理指针键。
  - 并发写测试：并发编辑不同来源/新增来源后两项修改均存在。
- `api`：405、503、200 且列表返回 `input_format`、400、404、409、500（含 `detail` 或错误文案）。
- 回归：既有改名/删除/新增测试全部通过。

**完成标准**：`go vet ./...`、`go test ./internal/manifest/ ./internal/subforge/ ./internal/api/ -count=1` 通过；`go test -race ./internal/subforge/ ./internal/api/` 通过。

### Task 2：前端编辑弹窗

**文件**
- 修改 `web/src/api/endpoints.ts`
- 修改 `web/src/api/endpoints.spec.ts`
- 修改 `web/src/pages/RuleSourcesPage.vue`
- 新建 `web/src/pages/RuleSourcesPage.spec.ts`

**接口与实现**
1. `RuleSourceStatus` 增加 `input_format?: string`。
2. `endpoints.ts` 增加：
   `editRuleSource(body: { name: string; new_name?: string; url: string; input_format?: string; outbound_node?: string }): Promise<{ ok: boolean; manifest_path: string; name: string }>`，请求 `POST /api/rule-sources/edit`。
3. `RuleSourcesPage.vue`：
   - 移除独立改名与出网按钮、状态与弹窗；行操作新增「编辑」按钮（`source-edit`），机场来源禁用；`openEdit` 同样拒绝机场来源。
   - 编辑弹窗字段与 testid：`edit-name`、`edit-url`、`edit-format`（下拉：自动识别/ini/clash，历史值保留）、`edit-outbound`（下拉，缺失节点保留并提示）、`edit-cancel`、`edit-confirm`、`edit-error`、`edit-error-detail`。
   - 打开时回填当前名称、URL、`input_format ?? ''`、`outbound_node ?? ''`；记录 trim 后快照计算变更状态；字段未变、必填为空或保存中禁用保存；`SfDialog` 传 `:dirty` 与关闭确认文案；保存期间禁止关闭弹窗。
   - 保存期间设置 `updating` 与 `editSaving`；新增、删除、更新、回滚、编辑等所有变更入口统一检查 `updating` 并禁用按钮。
   - 成功后关闭、按名称/地址格式变化提示并 `await load()`；失败设置内联错误与详情并 `notify`，保持弹窗打开。
   - 来源列在输入格式为非空且非自动识别时显示「输入格式：xxx」。
   - 保留 `renameRuleSource`、`setRuleSourceOutbound` 端点封装与后端接口。
4. 测试：
   - `endpoints.spec.ts` 增加 `editRuleSource` URL、方法、请求体断言。
   - `RuleSourcesPage.spec.ts` 覆盖：打开回填含输入格式/出网；修改四项提交并重载；机场来源编辑按钮禁用；保存失败保留弹窗并显示错误；必填为空或未变更禁用保存；保存中关闭被阻止；脏关闭确认；输入格式回显；旧改名/出网按钮不存在。

**完成标准**：`pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build` 全部通过。

### Task 3：文档与验收

- 更新 `docs/wiki/HTTP-API-参考.md`（路由表、`/api/rule-sources` 说明，补齐 `/rename`、`/outbound`、`/edit` 与单实例假设）。
- 更新 `docs/wiki/规则工厂与规则源.md`、`docs/wiki/Web-控制台使用指南.md`（编辑弹窗、API 列表、单实例与 .bak 恢复说明）。
- 更新 `web/src/content/help.ts`（规则源编辑说明）。
- 更新 `docs/ops/foundation.md` 基线与日期，增加规则源编辑入口行与证据。
- 运行全量验证：`go vet ./...`、`go test ./...`、`go test -race ./internal/subforge/ ./internal/api/`、`pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build`。
- 隔离实例端到端验证：真实构建二进制 + 隔离数据目录，验证编辑成功、400/404/409、机场来源禁用、保存失败草稿保留、改名迁移、删除清理指针；记录浏览器或 HTTP 证据、进程清理与临时目录清理。
- 写验收报告 `docs/reports/2026-12-23-rule-source-edit-acceptance.md`，并注明 C2/C4/I7 残余风险。

## 计划评审 Findings 处置（2026-12-23）

- C1 并发无锁 → 采纳，Task 1 增加 `ruleSourcesMu` 与并发测试；多实例在文档声明不支持。
- C2 崩溃恢复 → 本次不改造，列为残余风险（既有改名路径共有）。
- C3 未知字段/注释丢失 → 采纳，Task 1 改为 YAML 节点级最小修改并测试保留。
- C4 规则源文件备份恢复 API → 本次不改造，列为残余风险（既有平台能力缺口；`.bak` 手工恢复已文档化）。
- C5 保留前缀死源 → 采纳，名称校验拒绝 `airport-` 前缀并测试。
- C6 删除指针残留 → 采纳指针清理；同名重建仍会展示保留的历史版本文件（删除确认已说明版本文件不删除），列为产品语义。
- I1 输入格式校验 → 采纳，Edit/Add 归一化校验，前端下拉。
- I2 字段省略语义 → 采纳，明确全量编辑语义并测试。
- I3 列表回显 → 采纳，来源列显示非自动输入格式提示。
- I4 测试缺口 → 采纳，补齐节点保留、校验、回滚、并发、API 与前端测试。
- I5 真实验收 → 采纳，Task 3 增加隔离实例端到端场景。
- I6 前端锁/关闭竞态 → 采纳，所有变更入口共享 `updating`，保存中禁关闭。
- I7 schema 版本声明 → 本次不改造，列为残余风险（不改变字段集合，保留未知字段）。
- I8 URL 权限/秘密边界 → 采纳权限收紧（新清单 `.bak` 0600），提示不输出 URL。
- M1 wake 缺失 → 采纳，编辑成功调用 `wakeArtifactRebuild()`。
- M2 键盘/机场防御 → 采纳 `openEdit` 防御；沿用 SfDialog Esc/焦点。
- M3 文档范围 → 采纳，Task 3 覆盖路由表、控制台 API、帮助与 foundation 基线。
- M4 大小写改名 → 采纳，禁止仅大小写不同的改名并测试。
- M5 竞态/权限验证 → 采纳 `-race` 命令；POSIX 权限在验收报告注明需 Linux/Docker 实跑。
