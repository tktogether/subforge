# 订阅渲染保真与 v2rayn 目标验收报告

- 日期：2026-11-29
- 适用版本：工作区 HEAD `bcf10bf` + 未提交改动；已部署版本 `0.8.3 (commit bcf10bf-dirty)`
- 结论：**scoped PASS**；部署已完成并验证；NekoBox 真机导入仍待执行

## 0. 生命周期适配状态

SubForge 属于 `project-lifecycle` 的“其他项目”。仓库当前没有 `docs/ops`、Foundation 清单与本次改动的 SDD 计划/ledger；按技能规则，不能宣称完整生命周期复用。本报告是 scoped 修复的评审/验收记录，Foundation verdict 仅覆盖本次改动范围。完整适配需另行完成 `adaptation-checklist` 并由用户确认。

## 1. 范围与问题

用户报告：同一订阅配置在不同 target 下输出节点数不同，NekoBox 无法解析 sing-box 订阅，只有 Clash 目标可用。

已确认的直接原因与缺陷：

1. sing-box 渲染器把 Clash 的证书 `fingerprint`（证书 SHA-256）写入 `tls.utls.fingerprint`。sing-box 1.14.6 在 `initialize outbound` 阶段直接 Fatal（`unknown uTLS fingerprint`），整份订阅不可加载。
2. `v2ray` target 按 subconverter 旧语义只输出 vmess，现代 v2rayN/NekoBox 可用的 ss/vless/trojan/hysteria2/tuic 等被收窄掉。
3. 传输、端口跳跃、SS 插件、TUIC/AnyTLS 字段映射存在缺口；部分缺口会生成“能加载但连不上”的节点。
4. NekoBox 的真实 UA 含 `Prefer ClashMeta Format`，此前新增的 `NekoBox → v2rayn` 规则不可达。

## 2. 变更摘要

- 新增 `v2rayn` target：不收窄协议，输出全部可序列化的分享链接；`v2ray` 保持旧语义。`/api/targets`、前端下拉、Content-Type、下载名同步。
- UA 推断：`Nekoray`、`SagerNet`、`hiddify`、`v2rayN` → `v2rayn`；NekoBox 真实 UA 仍落 `clash.meta`（其 UA 声明偏好），需要 `v2rayn` 时显式传 target。
- sing-box 渲染：
  - 证书 `fingerprint` 不再写入 `utls`；无等价字段时丢弃，未跳过证书校验时逐节点告警。
  - hysteria2 `ports`/`mport` → `server_ports`；单端口写 `N:N`，接受字符串与数字。
  - vmess/vless/trojan：`http`/`h2` → `transport.type=http`；`httpupgrade` 从 `ws-opts` 读取 path/Host；`ws + v2ray-http-upgrade` → `httpupgrade`；`quic` → `quic`。
  - `xhttp` 等不支持的传输、VLESS 非 `none` encryption：跳过并告警，不静默降级为裸 TCP。
  - SS 插件：`obfs` → `obfs-local`，`v2ray-plugin` 按 SIP003 透传；`shadow-tls` 无插件实现，跳过并告警。
  - TUIC：`udp_relay_mode` ← `udp-relay-mode`，`zero_rtt_handshake` ← `reduce-rtt`。
  - AnyTLS：`idle_session_*` ← `idle-session-*`，int 秒或纯数字字符串转 `Ns`。
- 文档与前端：target 计数统一为 37/39；传输与 UA 行为描述更新；转换页新增 `v2rayn` 含义并修正 `v2ray` 文案。

## 3. 独立评审与修复

### 3.1 第一轮独立评审

结论：**FAIL**。发现项：

- Critical：C1 hysteria2 单端口 `server_ports` 非法；C2 AnyTLS 时长为无单位 Duration。
- Important：I1 双指纹静默丢证书 pin；I2 httpupgrade path/Host 丢失；I3 trojan xhttp 静默降级；I4 NekoBox UA 规则不可达；I5 前端仍引导选择 vmess-only 的 `v2ray`。
- Minor：M1 下载名与 target 不符；M2/M3 文档计数与行为描述残留；M4 `X-Node-Count` 为输入节点数；M5 新测试文件未跟踪。

### 3.2 修复与 scoped 复审

修复后由独立代理执行 scoped 复审，结论：**PASS**。C1、C2、I1-I5、M1、M2/M3 全部 CLOSED；M4、M5 作为 Minor 遗留，不阻塞 scoped PASS。

复审过程中提出的 N1（`list=1` 覆盖链接 target 时文件名可能变成 `v2ray.txt`）经复核为前提不成立：`resolveTarget` 对已识别的 link target 返回 `mixed`，`target=v2ray&list=1` 的产物就是 mixed，文件名为 `v2ray.txt` 与产物一致；只有配置形态 target（如 `clash.meta`）才会被 `list=1` 覆盖为 `list.txt`。已新增 `TestConvert_ListWithLinkTarget` 固化该行为。

## 4. 门禁与证据

执行环境：Windows 10.0.22631 x64、Go 1.26.3、sing-box 1.14.6、pnpm 11.28.5、Vue/TypeScript（`vue-tsc`）。

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| Go 渲染/转换测试 | `go test ./internal/render/... ./internal/convert/... -count=1` | 全部 `ok` |
| Go API 测试 | `go test ./internal/api/ -count=1` | `ok` |
| UA/文件名/目标测试 | `go test ./internal/api/ -run 'TestGuessTarget\|TestConvert_LinkTargets\|TestCondContentTypeFor\|TestCondFilenameFor\|TestWebUI_Targets' -count=1` | 全部 PASS |
| sing-box 内核校验 | 9 个夹具 `convert -format sing-box` 后 `sing-box check` | 全部退出码 0 |
| 前端类型检查 | `cd web && pnpm typecheck` | 通过 |
| 前端单元测试 | `cd web && pnpm test` | 16 个文件、301 个用例通过 |
| 静态检查 | `go vet`、`gofmt -l`、`git diff --check` | 无输出 |

关键行为证据：

- `server_ports` 单端口输出 `["40000:40000"]`，数字 `ports: 40000` 同样生效。
- AnyTLS int `30` 与字符串 `"30"` 均输出 `"30s"`。
- 双指纹夹具 stderr 出现证书指纹告警，产物只保留 `utls.fingerprint=chrome`。
- httpupgrade 两种真实形态均输出 `transport.type=httpupgrade`，path/Host 完整。
- trojan xhttp 夹具无代理出站，stderr 有 xhttp 跳过告警。
- `v2rayn` 对 8 协议夹具输出 8 条链接；`v2ray` 只输出 1 条 vmess，为 `v2rayn` 子集。

## 5. Foundation verdict

| 项 | 结论 | 说明 |
| --- | --- | --- |
| 主流程 | ✅ | CLI 与 HTTP 转换主路径、错误路径均实测；9 个夹具 `sing-box check` 全部 0。 |
| 平台基础 | ✅ | Windows 绝对路径输入/输出可用；未新增平台依赖；网络出口沿用既有 netguard。 |
| 入口可达 | ✅ | `/api/targets` 37 项含 `v2rayn`；`/api/convert`、CLI、前端下拉入口均存在。 |
| 安全/恢复 | ✅ | 未新增持久化写路径；鉴权与 `/subscribe` 豁免测试通过；失败返回 4xx/5xx。 |
| 缺口处置 | ✅ | scoped 范围内无阻塞性 Foundation 缺口；M4/M5 为 Minor 遗留。 |

无 Foundation ⚠️ 项。完整项目 Foundation 清单仍缺失，见第 0 节。

## 6. 数据操作 verdict

**N/A**。本次改动只影响进程内渲染与既有 HTTP/CLI 输出，不新增或修改持久数据、秘密存储、缓存键、备份、同步、升级、卸载或 schema；未发现新增写路径或秘密泄露。

## 7. 未关闭项与限制

| 项 | 级别 | 状态与处置 |
| --- | --- | --- |
| M4 `X-Node-Count` 仍为管线后、渲染前节点数 | Minor | 代码未改；已在本报告与 Wiki 标注口径，渲染跳过数见 `X-Convert-Skipped`。建议后续在响应头/历史中区分输入数与有效出站数。 |
| M5 新测试文件未跟踪 | Minor（交付项） | `internal/render/singbox/singbox_fidelity_test.go` 需在提交时 `git add`，否则 C1/C2/I2/I3 回归测试不会入库。 |
| 生产实例部署 | 已完成 | 2026-11-29 部署 `0.8.3 (bcf10bf-dirty)`；容器 `subforge` 运行本地镜像 `subforge:20261129-fix`；详见第 10 节。 |
| NekoBox 真机导入 | BLOCKED | 本机无法运行 Android 客户端；当前以 sing-box 1.14.6 内核校验与 NekoBox 解析源码分析作为替代证据。 |
| 客户端能力边界 | 已知限制 | snell、shadowsocks `shadow-tls` 插件、xhttp + VLESS ML-KEM 在 sing-box 1.14 无实现，sing-box 目标会跳过；Clash 目标可保留。证书 pin 在 sing-box 无等价字段，丢弃并告警；服务端若使用自签证书且未跳过校验，相关节点可能 TLS 失败。 |

## 8. 复现说明

- 临时夹具与 sing-box 二进制位于仓库外（`D:/sf-diag/`），未写入仓库。
- 报告不包含真实主机、凭据或订阅令牌。
- 本次改动与报告一并提交，发布标签为 `v0.8.3`；部署时先使用本地构建镜像，发布后可由 GHCR 官方镜像替代。`git status` 中的 `fix-artifact-report.md`、`fix-parse-report.md` 与本主题无关。

## 9. 后续

1. 提交时加入 `internal/render/singbox/singbox_fidelity_test.go`，并按仓库流程提交全部改动。
2. 在 NekoBox 真机导入 sing-box 与 v2rayn 订阅，记录节点数与可连接性；ShadowTLS、xhttp、ML-KEM 节点预期只能由 Clash 侧使用。
3. 视需要处理 M4 的计数口径。
4. `v0.8.3` 已发布：GitHub Release 与 GHCR `v0.8.3`/`latest` 均已产出，生产容器已切换到官方镜像；详见 [v0.8.3-release-verification.md](v0.8.3-release-verification.md)。

## 10. 部署记录（2026-11-29）

- 目标：生产实例（内网 Docker 主机），Alpine Linux x86_64，Docker 容器 `subforge`，端口 25500，数据卷 `/root/subforgedata:/data`。
- 构建：本地 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 交叉编译，版本 `0.8.3`、commit `bcf10bf-dirty`；前端 `pnpm build` 后嵌入 `internal/api/web/dist`。
- 镜像：以旧镜像为基底，仅替换 `/usr/local/bin/subforge`；新镜像 `subforge:20261129-fix`。旧镜像保留为 `subforge:rollback-20261129`。
- 容器切换：旧容器停止并重命名为 `subforge-old-20261129`（restart=no，避免重启后与新容器抢端口）；新容器以相同 `SUBFORGE_TOKEN`、端口与数据卷启动，`--restart=always`。
- 数据备份：`/root/subforgedata-backup-20261129.tar.gz`（1.9 MB）。
- 缓存失效：订阅产物全局版本号 `2277 → 2278`（一次性 SQLite 更新），触发后台重建；随后三个令牌均命中 `version=2278`。
- 验证：
  - `/api/version` = `subforge 0.8.3 (commit bcf10bf-dirty, built 2026-11-29T00:31:43Z)`。
  - `/api/targets` 37 项，包含 `v2rayn`。
  - sing-box 订阅：148 个代理出站，`sing-box 1.14.6 check` 退出码 0；`server_ports` 已输出。
  - v2ray 订阅仍为 15 条 vmess（旧语义）；Clash 订阅 2.74 MB。
  - 前端 `/` 与 `ConvertPage` 资源包含 `v2rayn` 文案。
  - 数据计数保持不变：7 个机场、3 个方案、3 个令牌、80 个分组、5 个规则源。
- 回滚：`docker rm -f subforge && docker rename subforge-old-20261129 subforge && docker start subforge`；如需恢复数据，解压备份 tar。旧容器保留用于回滚，确认稳定后可删除。

### 官方镜像切换（2026-11-29）

- 发布 `v0.8.3` 后，生产容器已从本地镜像 `subforge:20261129-fix` 切换到官方镜像 `ghcr.io/tktogether/subforge:v0.8.3`；`v0.8.3` 与 `latest` 摘要均为 `sha256:1977af78cc1e982b0b1134dc010d1bef768d254886159d4e7a4b2e31e6420011`。
- 运行版本：`subforge v0.8.3 (commit a4763d59, built 2026-11-29T01:31:55Z)`；`/api/targets` 37 项含 `v2rayn`；sing-box 订阅 148 个代理出站，`sing-box 1.14.6 check` 退出码 0；数据计数不变。
- 本地修复容器重命名为 `subforge-local-20261129` 并设 `restart=no`；v0.8.2 容器 `subforge-old-20261129` 同样保留为回滚点。
