# 规则源编辑界面验收报告

- **日期**：2026-12-23
- **基线 HEAD**：`528df01`
- **计划文档**：`docs/plans/2026-12-23-rule-source-edit.md`（Rev 2）
- **设计文档**：`docs/superpowers/specs/2026-12-23-rule-source-edit-design.md`
- **地基清单**：[foundation.md](../ops/foundation.md)
- **SDD 台账**：`.superpowers/sdd/2026-12-23-rule-source-edit/progress.md`（本地台账，不入库）
- **最终结论**：**PASS**（未提交至 git，工作区保留供用户审阅）

---

## 一、交付内容

### 1. 后端

- 新增 `POST /api/rule-sources/edit`：一次提交修改规则源名称、订阅地址、输入格式与出网节点；成功返回 `{ok, manifest_path, name}`。
- `GET /api/rule-sources` 每个来源新增 `input_format` 字段，供界面回填。
- 全量编辑语义：`new_name` 为空沿用当前名称；`input_format` 为空表示自动识别（新值允许 `auto/ini/clash/yaml` 历史值并统一小写归一化；未改动的历史值如 `surge`/大小写形态按原值保留）；`outbound_node` 为空表示跟随默认（未改动且指向已删除自建节点的旧值按原值保留）。
- 校验：来源存在性、机场来源不可编辑、新名称合法性、重名（大小写不敏感）、`airport-` 保留前缀（大小写不敏感）、禁止仅大小写改名、URL 非空、修改后的输入格式合法、修改后的出网节点语法与自建节点存在性；未改动的旧值不触发格式/节点校验；参数错误 400、来源不存在 404、新名称冲突 409、内部失败 500、写锁忙碌 503。
- 清单写回使用 YAML 节点级最小修改（`manifest.EditSource`），只改目标来源的目标键，保留注释、未知键（如来源级 `format:`）、其它来源、`output` 与相对路径；写回前自动生成 `<清单>.bak`，清单与 `.bak` 在 POSIX 下权限为 `0600`。
- 名称变更复用改名流程：预检并迁移版本文件、`.current-versions.json` 指针、方案 `rule_sources` 绑定与 `rule:<名>` 最终组覆盖键；失败按阶段反向回滚。
- `Manager` 增加 `ruleSourcesMu`，所有规则源写操作使用 `lockRuleSources(ctx)`（最多等待 500ms，超时返回 `ErrRuleSourcesBusy`）；避免慢上游拉取期间编辑请求长时间挂起。
- `RemoveRuleSource` 成功后清理 `.current-versions.json` 对应键，保留版本文件；`EnsureRuleManifest(force)` 同样收紧既有清单与备份权限。
- 现有 `/api/rule-sources/rename`、`/api/rule-sources/outbound` 接口保留并共享名称/出网校验规则。

### 2. 前端

- 规则源行操作新增「编辑」（`data-testid="source-edit"`）；移除独立「改名」「出网」按钮与弹窗；机场来源编辑按钮禁用并在 `openEdit` 中防御。
- 编辑弹窗字段：名称、订阅地址、输入格式（自动识别/ini/clash，历史值保留选项）、出网节点（缺失节点追加回退选项）；含程序化标签、`aria-required` 与错误 `role="alert"`。
- 弹窗回填四项；未修改、必填为空、保存中或 `updating` 时禁用保存；脏关闭经 `SfDialog` 确认；保存中禁止关闭并禁用取消；保存期间所有规则源变更入口共享 `updating` 禁用。
- 成功按变更内容提示：地址或格式变更提示需点击「更新」后生效；仅改名提示已改名为新名称；仅出网等提示已保存。失败保留弹窗与草稿，显示内联错误、可展开详情与错误通知。
- 输入格式未被用户切换时回传原始值（`auto` 不被空串删除；`yaml` 保留）；来源列在输入格式非空且非 auto 时显示「输入格式：xxx」。

### 3. 文档

- 更新 `docs/wiki/HTTP-API-参考.md`、`docs/wiki/规则工厂与规则源.md`、`docs/wiki/Web-控制台使用指南.md`、`web/src/content/help.ts` 与 `docs/ops/foundation.md`。

---

## 二、验证证据

| 验证项 | 命令 | 结果 |
| --- | --- | --- |
| 全量 Go 静态检查 | `go vet ./...` | **退出码 0**（无输出） |
| 全量 Go 测试 | `go test ./... -count=1` | **退出码 0**（全部测试包通过，日志 `.superpowers/sdd/2026-12-23-rule-source-edit/go-test-full-final.log`） |
| Linux 竞态检测 | WSL Ubuntu Go 1.26.11：`CGO_ENABLED=1 go test -race ./internal/subforge/ ./internal/api/ -count=1` | **退出码 0**（`subforge 65.657s`、`api 135.064s`，日志 `wsl-race-3.log`；复跑前次 `wsl-race-2.log`） |
| POSIX 权限测试 | WSL Linux：`go test ./internal/manifest/ ./internal/subforge/ -run 'Perm0600\|TightensExistingPerm' -count=1 -v` | **4 项 PASS**（新文件/既有 0644 清单/force 覆盖的 `0600` 权限断言，`wsl-race-3.log`） |
| 前端类型检查 | `pnpm --dir web typecheck` | **退出码 0** |
| 前端测试 | `pnpm --dir web test -- --run` | **退出码 0**（28 个测试文件、376 项通过，含 `RuleSourcesPage.spec.ts` 15 项、`endpoints.spec.ts` 108 项） |
| 前端构建 | `pnpm --dir web build` | **退出码 0**（`vite build` 完成并保持 `.gitkeep`） |
| 后端接口 E2E | 隔离数据目录启动真实二进制，Python 脚本走 HTTP API | **E2E_OK**（24 项 PASS 断言通过，日志 `e2e-api.log`） |
| 浏览器 UI E2E | 隔离实例 `http://127.0.0.1:25992/rule-sources` 与 `http://127.0.0.1:25993/rule-sources`，ZCode 内置浏览器操作 | 成功路径：编辑弹窗回填、四项修改保存、成功提示、列表行回显「出网：直连 / 输入格式：ini」、刷新后持久化、机场来源编辑按钮禁用；失败路径：历史格式 `surge` 仅改地址保存成功并保留清单原值、重名 409 保持弹窗/草稿/内联错误/`role=alert`、必填为空时保存禁用；服务端日志 `e2e-ui-server.log`、`e2e-ui-failure-server.log`，断言记录 `e2e-ui-failure-observations.txt`（浏览器人工观察记录 + 服务日志，无截图/自动化 DOM 断言） |
| 文档自检 | `node scripts/check-docs.mjs` | **退出码 0**（新计划与验收报告中的新文档引用改为代码路径文本，避免检查脚本对未跟踪链接报错；既有文档无新增错误） |

### 真实隔离实例 E2E 场景（后端）

- 新增来源（`input_format=auto`）→ 列表回显 `input_format=auto`，生成清单且无旧 `.bak`。
- 预置版本文件与 `.current-versions.json` → 一次 `POST /api/rule-sources/edit` 完成改名 `demo → demo2`、更新地址/格式/出网 → 清单、版本文件、指针同步迁移，`.bak` 存在，列表回显新字段。
- 重名改名 409、来源不存在 404、缺失自建节点 400、非法输入格式 400、保留前缀 400。
- 删除来源 200 且 `.current-versions.json` 中对应键被清理。
- 验证结束后按 PID 终止隔离服务进程，删除隔离数据目录与临时二进制。

### 真实隔离实例 E2E 场景（浏览器 UI）

- 预置 `manifest.yaml`（远程源 `demo` + 机场源 `airport-1-demo`）启动隔离实例。
- 打开 `/rule-sources`：远程源「编辑」可用，机场源「编辑」禁用；打开编辑弹窗后四项回填正确，焦点位于名称输入框。
- 修改名称、订阅地址、输入格式与出网节点并保存：服务器返回 200，列表行更新为 `demo-renamed 远程 出网：直连 输入格式：ini`，出现成功提示「已保存，已改名为 demo-renamed；地址或格式变更需点击「更新」后生效」，弹窗关闭，刷新页面后状态保持。
- 再次打开编辑弹窗仅修改订阅地址并保存：成功提示、清单落盘为最终地址、弹窗关闭。
- 失败与旧值场景（隔离实例 25993，清单含 `alpha`（`input_format: surge`）与 `beta`）：
  - 打开 `alpha` 编辑弹窗，格式选项显示并选中「surge（历史值）」；仅修改订阅地址保存 → POST 200，清单仍保留 `input_format: surge`，提示需点击「更新」。
  - 将 `alpha` 改名为已存在的 `beta` 并保存 → POST 409「规则源 "beta" 已存在」；弹窗保持打开，名称草稿仍为 `beta`，格式仍为 `surge`，内联错误 `role=alert` 与错误提示均显示 409 文案。
  - 清空订阅地址为空白 → 保存按钮变为禁用。
- 说明：内置浏览器页面处于后台隐藏状态，CSS 过渡帧与 `requestAnimationFrame` 会延迟；验收中通过观察 DOM 与刷新确认状态一致，弹窗关闭动画在组件测试与可见浏览器中的行为由 `SfDialog` 既有测试覆盖。

---

## 三、评审与修复

| 阶段 | 结论 | 关键闭环 |
| --- | --- | --- |
| 计划独立评审（fresh read-only） | CHANGES REQUESTED → Rev 2 处置 | 采纳：单写者锁、YAML 节点级保留、保留前缀与大小写、输入格式校验、全量字段语义、回显与测试、前端锁与脏关闭、wake、文档；既有 C2 崩溃恢复、C4 文件统一备份、I7 schema 版本列为残余风险 |
| Task 1 后端初审 | CHANGES REQUESTED（F1–F6） | 修复轮 1：Add 保留前缀、已有清单/`.bak` 权限 0600、有限等待锁与 503、错误分类、相对路径回退、测试强化 |
| Task 1 scoped 复审 | CHANGES REQUESTED（N1–N4） | 修复轮 2：来源不存在与自建节点不存在错误分流（400/404）、`EnsureRuleManifest(force)` 权限、init/机场导入 busy 503、出网校验 DB 错误分流 |
| Task 1 scoped 复审（第 2 次） | **PASS** | N1–N4 全部 CLOSED；N5/N6 为 Minor 非阻塞建议 |
| Task 2 前端初审 | CHANGES REQUESTED（Important 1 + Minor 1–3） | 修复轮 1：未修改 `input_format: auto` 原样保留、可访问性、测试缺口、行尾 LF |
| Task 2 scoped 复审 | **PASS** | 原 Important 与 Minor 全部 CLOSED，375 项测试通过 |
| 终审（fresh 只读独立代理） | CHANGES REQUESTED | Important I-1（旧历史格式/已删除出网节点未修改时被后端 400）、I-2（验收报告计数与证据范围不准确）、I-3（浏览器失败场景未验证）；Minor M1–M5；既有 C2/C4/I7 残余仍按计划记录 |
| 终审修复 | 已完成 | 后端 I-1：未修改的历史 `input_format`/`outbound_node` 原样保留；M1 注释、M3 内部错误文案、M4 跨来源大小写重名冲突；前端补 `surge` + 缺失节点仅改地址契约测试；文档/验收报告计数与 Foundation 证据范围修正、`check-docs` 通过；浏览器补 409 失败草稿与必填禁用验证 |
| 终审 scoped 复核 | **PASS（本次功能交付范围）** | I-1/I-2/I-3/M1–M4 CLOSED；N-1 文档契约同步、N-2 日志路径修正 CLOSED；无新增阻塞项；既有平台残余 C2/C4/I7 按控制器范围裁决保留未闭环记录 |

---

## 四、残余风险与边界

1. **既有多阶段改名崩溃窗口（C2）**：清单、版本文件、指针与 SQLite 绑定跨存储写入，进程在阶段间崩溃仍需人工按 `.bak` 与错误提示恢复；本次编辑沿用了既有改名流程，未新增阶段，未引入持久化恢复日志。
2. **规则源文件统一备份/恢复 API（C4）**：现有 `/api/backup` 覆盖 SQLite；清单自动生成 `.bak` 且已收紧为 `0600`，手工恢复路径见 Wiki，统一文件备份/恢复接口仍为既有平台能力缺口。
3. **清单/指针 schema 版本声明（I7）**：本次不改变字段集合，编辑保留未知键与注释；存储格式版本化迁移未实现。
4. **单实例假设**：规则源写锁为进程内互斥锁；多实例同时写同一数据目录不在支持范围，已在文档说明。
5. **Minor 非阻塞建议**：`handleAPIRuleSourceOutbound` 仍存在裸文本「不存在」映射（窄竞态）；刷新 `with_rules` 路径的 busy 错误仍随逐机场结果返回 200；`ErrRuleSourceRenameInternal` 注释仍限定改名（N7）；纯空白历史 `input_format`/`outbound_node` 清空边界（N8）；大写历史值与原始空白形态测试覆盖可继续补强（N9）。以上不影响本次主流程。
6. **环境说明**：Windows 下 POSIX 权限测试自动跳过，已通过 WSL Ubuntu（Go 1.26.11 + gcc）实跑 4 项权限断言与 `-race` 测试补证；内置浏览器后台隐藏导致的过渡帧延迟属验证环境现象。
7. **保留文件**：未跟踪文件 `coverage/`、`fix-artifact-report.md`、`fix-parse-report.md` 全程未改动、未删除。
8. **控制器范围裁决**：C2（多阶段改名崩溃恢复）、C4（规则源文件统一备份/恢复 API）、I7（清单/指针 schema 版本声明）为本次任务之前的既有系统级能力缺口；本次交付范围为规则源编辑界面，已如实记录为残余风险，不声称已解决，本次实现未新增迁移阶段或写路径恶化上述缺口。独立终审的 Foundation 4/5 ⚠️/❌ 原始记录保留在审查结论与本报告中，不因该范围裁决删除。
