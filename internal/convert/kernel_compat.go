// Clash 系产物的内核兼容性裁剪。
//
// Clash 配置里只要有一个 proxy 无法被内核构造，`mihomo -t` 与客户端加载都会
// 整份失败（例如 Snell v6 需要 mihomo 1.19.34+，而当前内嵌与大量存量客户端
// 仍是更早的内核）。节点级的不兼容必须在渲染前裁掉：保留其余节点、给出告警，
// 与 sing-box/list 渲染器"跳过无法表达的节点并上报"的既有口径一致。
//
// 内嵌内核版本同时是 Clash 产物的兼容下限：升级 go.mod 的 mihomo 会放宽这里的
// 裁剪范围（例如升到 1.19.34 后 Snell v6 不再被跳过）。升级前先确认目标客户端
// 群体的内核版本，否则会把新协议重新漏给旧客户端。
package convert

import (
	"fmt"
	"strings"

	"github.com/tktogether/subforge/internal/model"
	"github.com/tktogether/subforge/internal/parse"
	"github.com/tktogether/subforge/internal/render"
)

// kernelCompatibleNodes 按内嵌 mihomo 的加载能力裁剪节点。
//
// 只作用于 Clash 系渲染器：其他目标有自己的节点级跳过逻辑（sing-box 不支持的
// 协议、分享链接无法序列化的协议），不该重复套用 Clash 内核的口径。
// 返回值中的 dropped 是节点名集合，供分组字面量成员清理使用。
func kernelCompatibleNodes(nodes model.NodeList, rendererName string) (model.NodeList, map[string]bool, []string) {
	if !isClashConfigRenderer(rendererName) || nodes.IsEmpty() {
		return nodes, nil, nil
	}
	kept := make(model.NodeList, 0, nodes.Len())
	dropped := make(map[string]bool)
	var warns []string
	for _, n := range nodes {
		if err := parse.Validate(n.Raw); err != nil {
			if n.Name != "" {
				dropped[n.Name] = true
			}
			warns = append(warns, fmt.Sprintf("%v；该节点已跳过（当前内嵌 mihomo 无法加载，SubForge 升级内核后可恢复）", err))
			continue
		}
		kept = append(kept, n)
	}
	return kept, dropped, warns
}

// isClashConfigRenderer 判断渲染器名是否产出 Clash 配置（YAML 或 JSON）。
// registry 里这两种形态共用 clashmeta 渲染器，Name() 分别返回
// "clash.meta" 与 "clash.meta.json"。
func isClashConfigRenderer(name string) bool {
	return strings.HasPrefix(name, "clash.meta")
}

// pruneDroppedMembers 从分组里剔除指向已裁剪节点的字面量成员。
// 正则成员在 ResolveGroups 阶段已按裁剪后的节点名展开，不会命中被裁节点；
// 只有机场自带分组里的裸节点名（尤其不是合法正则的名字）需要在这里清理。
// 成员被清空时按 resolveMembers 的同一口径兜底 DIRECT——mihomo 拒绝空
// proxies 分组。节点与分组同名会被 mihomo 判为 duplicate name，因此无需
// 额外排除组名引用。
func pruneDroppedMembers(groups []render.Group, dropped map[string]bool) []render.Group {
	if len(dropped) == 0 || len(groups) == 0 {
		return groups
	}
	out := make([]render.Group, len(groups))
	copy(out, groups)
	for i := range out {
		if len(out[i].Proxies) == 0 {
			continue
		}
		kept := make([]string, 0, len(out[i].Proxies))
		for _, member := range out[i].Proxies {
			if dropped[member] {
				continue
			}
			kept = append(kept, member)
		}
		if len(kept) == 0 {
			kept = []string{"DIRECT"}
		}
		out[i].Proxies = kept
	}
	return out
}
