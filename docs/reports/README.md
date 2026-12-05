# 核查与验证报告目录

本目录存放 SubForge 的质量核查报告与发布验证报告。报告由核查人独立产出，
记录当时的核查范围、实测数据、发现的问题与最终结论，用于回答两个问题：

1. 这个版本当时是否达到了验收标准？
2. 报告中的结论是在什么条件下、用什么方法测出来的？

报告是**历史记录**，不随实现变化而回填。如果后续版本修复了报告中的问题，
应在新报告中体现，而不是修改旧报告。

---

## 一、报告清单

| 报告 | 类型 | 日期 | 结论 |
| --- | --- | --- | --- |
| [quality-audit.md](quality-audit.md) | M1 里程碑质量核查 | 2026-10-16 | 质量达标，验收通过 |
| [v0.1.2-release-verification.md](v0.1.2-release-verification.md) | 发布产物验证 | 2026-10-20 | 镜像双架构、自带版本号、默认镜像具备根证书；Release 资产为裸可执行文件 |
| [v0.1.4-release-verification.md](v0.1.4-release-verification.md) | 发布产物验证 | 2026-10-20 | 镜像开箱即用：裸跑即可从宿主机访问控制台并启用订阅管理；双架构、自带版本号、HTTPS 上游可抓取 |
| [v0.1.5-release-verification.md](v0.1.5-release-verification.md) | 发布产物验证 | 2026-10-20 | 控制台管线可参与转换、机场流量不再误报失败、规则源返回逐源结果、INI 内联规则集可展开；双架构与版本注入保持不变 |
| [openwrt-packaging-verification.md](openwrt-packaging-verification.md) | 打包链路验证 | 2026-10-20 | 可打包；原配方缺 `Build/Prepare` 会失败，修复后两个架构均成功 |
| [ux-e2e-full-flow-report.md](ux-e2e-full-flow-report.md) | Web 全流程操作核查（无头浏览器 E2E，三轮修复闭环） | 2026-10-21 | 86 个唯一用例 / 93 次执行全部 PASS；第一轮 24 项缺陷（P1 4 / P2 10 / P3 10）三轮全部闭环；对照矩阵 [ux-e2e-operation-matrix.md](ux-e2e-operation-matrix.md) |
| [subscription-fidelity-review-2026-11.md](subscription-fidelity-review-2026-11.md) | 订阅渲染保真与 v2rayn 目标验收（独立评审 + scoped 复审 + 生产部署） | 2026-11-29 | scoped PASS；C1/C2/I1-I5/M1 已闭环；M4/M5 为 Minor；已部署并验证，NekoBox 真机待测 |
| [v0.8.3-release-verification.md](v0.8.3-release-verification.md) | 发布产物验证 | 2026-11-29 | 工作流成功；Release 资产与校验和可复核；GHCR `v0.8.3`/`latest` 同摘要；生产容器已切换到官方镜像并通过内核校验 |
| [v0.8.4-release-verification.md](v0.8.4-release-verification.md) | 发布产物验证 | 2026-12-05 | 工作流成功；Release 资产与校验和可复核；GHCR `v0.8.4`/`latest` 同摘要，scratch 变体已推送；生产容器尚未升级 |
| [v0.8.5-release-verification.md](v0.8.5-release-verification.md) | 发布产物验证 | 2026-12-05 | 工作流成功；Release 资产与校验和可复核；GHCR `v0.8.5`/`latest` 同摘要；生产已升级，OpenClash 自定义规则已迁移并通过运行时校验 |
| [v0.8.6-release-verification.md](v0.8.6-release-verification.md) | 发布产物验证 | 2026-12-06 | 工作流成功；规则备注完成回填；全部分组字面量展开修复已同步 OpenClash，运行时节点/规则数校验通过 |

发布类报告（`vX.Y.Z-release-verification.md`）与里程碑报告的分工不同：里程碑报告回答
"这一版整体是否可交付"，发布报告只回答"这一次发布的产物是否可用、边界在哪"。
README 与 Wiki 中涉及具体数值的表述应链接到本目录，而不是把数值抄进正文
（见 [../style-guide.md](../style-guide.md) 第 9 节）。

---

## 二、核查维度说明

现有的 M1 报告按以下五个维度组织，后续报告建议沿用同一结构，便于横向对比。

| 维度 | 核查内容 | 常用手段 |
| --- | --- | --- |
| 功能完整性 | 全部目标格式的端到端转换、核心业务流程、边缘场景、负例处理 | 端到端转换脚本、目标格式全量遍历 |
| 性能达标率 | 关键路径的基准测试数值与内存分配 | `go test -bench`，与设计书预算对比 |
| 代码合规性 | 构建、静态检查、单元测试、许可证合规 | `go build`、`go vet`、`go test` |
| 稳定性 | 单元测试与集成测试通过率、兼容性测试、内存泄漏 | 全量测试、`-race`、长稳运行 |
| 安全与配置 | 鉴权、令牌、路径穿越、默认配置风险 | 代码审查与手工验证 |

---

## 三、新增报告的约定

1. **文件名**：使用小写连字符，包含里程碑或主题，例如 `quality-audit-m2.md`、
   `security-review-2026-11.md`。
2. **必备头部**：标题、日期、适用版本或里程碑、一句话结论。
3. **数据必须可复现**：给出测量命令与运行环境（操作系统、Go 版本、硬件规模），
   使读者可以自行复现同一组数值。
4. **区分事实与判断**：实测数值、命令输出属于事实；"是否达标"属于判断，
   必须写明所依据的阈值来自哪里（设计书预算、CI 门禁或团队约定）。
5. **未验证项要显式列出**：没有实际执行的检查项不得记为通过。
6. **完成后在本文件的清单表中登记一行。**

---

## 四、与其它文档的关系

- 与 [../compatibility.md](../compatibility.md) 的关系：兼容性差异表的条目通常来自
  核查过程中的金测（与参考实现逐字节或逐字段比对），差异表记录"差在哪"，
  核查报告记录"这一版整体是否可交付"。
- 与 [../design/](../design/) 的关系：核查报告中的性能阈值、验收标准引用设计书的预算，
  设计书是标准的来源，核查报告是达标情况的证据。
- 与仓库 [CONTRIBUTING.md](../../CONTRIBUTING.md) 的关系：CI 门禁的阈值定义在
  Makefile 与工作流中，核查报告可以引用门禁结果，但不应替代门禁本身。
