// Package model 定义 SubForge 的内部领域模型。
//
// 核心约定（见 docs/adr/0001）：节点的唯一事实源是原始 Clash 配置 map
// （map[string]any）。内核 outbound 适配器没有 Marshal 方法，无法从适配器还原配置，
// 因此渲染一律走 raw map 往返；Node 上的 Name/Type/Server/Port 只是只读派生视图，
// 供过滤、排序、去重使用，改配置必须改 Raw 再重新派生。
package model

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Node 是一个代理节点。
type Node struct {
	// Raw 原始 Clash 配置 map，渲染的唯一事实源。
	Raw map[string]any
	// Name 派生自 Raw["name"]。
	Name string
	// Type 派生自 Raw["type"]（如 vmess/vless/ss/ssr/trojan/hysteria2/anytls/tuic）。
	Type string
	// Server 派生自 Raw["server"]。
	Server string
	// Port 派生自 Raw["port"]，统一为字符串（内核可能给出字符串或数字）。
	Port string
	// Source 标记节点来源（订阅名或导入批次），用于溯源与调试。
	Source string
}

// NodeFromRaw 从原始配置 map 构造节点，派生只读视图字段。
func NodeFromRaw(raw map[string]any, source string) Node {
	return Node{
		Raw:    raw,
		Name:   MapString(raw, "name"),
		Type:   MapString(raw, "type"),
		Server: MapString(raw, "server"),
		Port:   MapString(raw, "port"),
		Source: source,
	}
}

// PortInt 返回端口整数；缺失或非法时返回错误。
func (n Node) PortInt() (int, error) {
	s := strings.TrimSpace(n.Port)
	if s == "" {
		return 0, fmt.Errorf("节点 %q 缺 port", n.Name)
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("节点 %q 的 port %q 非法", n.Name, n.Port)
	}
	return v, nil
}

// Fingerprint 返回去重/分组用的身份指纹：类型 + 服务器 + 端口 + 协议凭据。
// 对齐设计书 Q1 的归一化指纹思路（服务器 + 端口 + 协议 + 凭据）。
func (n Node) Fingerprint() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s", n.Type, n.Server, n.Port)
	for _, k := range []string{"uuid", "id", "password", "key", "secret"} {
		if v := MapString(n.Raw, k); v != "" {
			fmt.Fprintf(&b, "|%s=%s", k, v)
		}
	}
	return b.String()
}

// Provider 是一个 mihomo proxy-provider 定义（订阅来源代理）。
// Raw 是 provider 配置的原始 map，与 Node.Raw 同构：原样透传，不丢扩展字段
// （type / url / interval / path / health-check / filter…）。
type Provider struct {
	// Name provider 名，proxy-groups 里通过 use 引用它。
	Name string
	// Raw 原始配置 map，渲染的唯一事实源。
	Raw map[string]any
}

// UpstreamGroup 是机场订阅自带的 proxy-group 定义。
// Members 只保留 proxies 列表（use 引用 provider 的分组暂不支持），供导入时落库。
type UpstreamGroup struct {
	Name     string
	Type     string
	URL      string
	Interval int
	Members  []string
}

// RuleProvider 是一个 mihomo rule-provider 定义（规则集来源）。
// Raw 是 rule-provider 配置的原始 map，与 Provider.Raw 同构：原样透传，
// 不丢扩展字段（type / behavior / url / path / interval / format / proxy…）。
type RuleProvider struct {
	// Name rule-provider 名，rules 段里通过 RULE-SET,<name>,<policy> 引用它。
	Name string
	// Raw 原始配置 map，渲染的唯一事实源。
	Raw map[string]any
}

// NodeList 是一组节点；顺序敏感（渲染结果受顺序影响）。
type NodeList []Node

// NewNodeList 从原始配置 map 批量构造节点。
func NewNodeList(raws []map[string]any, source string) NodeList {
	out := make(NodeList, len(raws))
	for i, raw := range raws {
		out[i] = NodeFromRaw(raw, source)
	}
	return out
}

// Len 返回节点数。
func (ns NodeList) Len() int { return len(ns) }

// IsEmpty 报告是否为空。
func (ns NodeList) IsEmpty() bool { return len(ns) == 0 }

// Raws 按原顺序返回原始配置 map（渲染入口）。
func (ns NodeList) Raws() []map[string]any {
	out := make([]map[string]any, len(ns))
	for i, n := range ns {
		out[i] = n.Raw
	}
	return out
}

// Names 按原顺序返回节点名。
func (ns NodeList) Names() []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Name
	}
	return out
}

// DistinctTypes 返回去重并按字典序排列的协议类型列表。
func (ns NodeList) DistinctTypes() []string {
	seen := make(map[string]bool)
	for _, n := range ns {
		if n.Type != "" {
			seen[n.Type] = true
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// Filter 返回满足谓词的子集（保持原顺序）。
func (ns NodeList) Filter(pred func(Node) bool) NodeList {
	var out NodeList
	for _, n := range ns {
		if pred(n) {
			out = append(out, n)
		}
	}
	return out
}

// Dedupe 保留首次出现的节点，按 Fingerprint 去重。
func (ns NodeList) Dedupe() NodeList {
	seen := make(map[string]bool, len(ns))
	var out NodeList
	for _, n := range ns {
		key := n.Fingerprint()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, n)
	}
	return out
}

// EnsureNodeNames 保证每个节点名称非空，并让本次生成的兜底名在整批内唯一。
// 已有非空名称保持原样，不重命名，避免改变分组/规则的既有引用。
//
// reserved 是同一配置里不能占用的名称（代理组名、内置出站），生成名会避让。
// 名称写回 Raw["name"]，Raw 仍是事实源；返回的 NodeList 切片是浅拷贝，
// 但 Raw 与入参共享。解析边界和渲染前都要过这一层：空名会让 Clash 客户端
// 与 provider 同步脚本整份拒收。
func (ns NodeList) EnsureNodeNames(reserved ...string) NodeList {
	out, _ := ns.ensureNodeNames(false, reserved...)
	return out
}

// EnsureUniqueNodeNames 在 EnsureNodeNames 基础上，把已有重名节点也追加序号，
// 返回重命名说明供转换告警使用。合并多个来源后渲染前使用。
//
// 重名时保留首个节点的名称，后续节点改名；这样原分组里按名称的引用仍指向
// 首个节点，改名事实通过返回的告警暴露，避免静默改变路由。
func (ns NodeList) EnsureUniqueNodeNames(reserved ...string) (NodeList, []string) {
	return ns.ensureNodeNames(true, reserved...)
}

func (ns NodeList) ensureNodeNames(dedupeExisting bool, reserved ...string) (NodeList, []string) {
	out := make(NodeList, len(ns))
	copy(out, ns)
	used := make(map[string]bool, len(out)+len(reserved))
	for _, name := range reserved {
		if strings.TrimSpace(name) != "" {
			used[name] = true
		}
	}
	// 已有名称（含重复名）全部占位，生成名不能与之冲突。
	for i := range out {
		if name := nodeName(out[i]); strings.TrimSpace(name) != "" {
			used[name] = true
		}
	}

	seen := make(map[string]bool, len(out))
	var warnings []string
	for i := range out {
		name := nodeName(out[i])
		if !needsGeneratedName(name) {
			// 派生字段与 Raw 不一致时，以 Raw 为准同步回来。
			out[i].Name = name
			if !dedupeExisting || !seen[name] {
				seen[name] = true
				continue
			}
			renamed := uniqueNodeName(used, name)
			out[i].Raw = ensureRaw(out[i].Raw)
			out[i].Raw["name"] = renamed
			out[i].Name = renamed
			used[renamed] = true
			warnings = append(warnings, fmt.Sprintf("节点名 %q 重复，已重命名为 %q（原引用仍指向首个同名节点）", name, renamed))
			continue
		}
		renamed := uniqueNodeName(used, fallbackNodeName(out[i]))
		out[i].Raw = ensureRaw(out[i].Raw)
		out[i].Raw["name"] = renamed
		out[i].Name = renamed
		used[renamed] = true
	}
	return out, warnings
}

func ensureRaw(raw map[string]any) map[string]any {
	if raw == nil {
		return make(map[string]any, 1)
	}
	return raw
}

// nodeName 以 Raw 为事实源取名称；Raw 没写 name 时回落到派生字段。
func nodeName(n Node) string {
	if n.Raw != nil {
		if _, ok := n.Raw["name"]; ok {
			return MapString(n.Raw, "name")
		}
	}
	return n.Name
}

// needsGeneratedName 判断名称是否必须重新生成：空名或纯空白。
func needsGeneratedName(name string) bool {
	return strings.TrimSpace(name) == ""
}

// uniqueNodeName 在 used 集合内为 base 找一个未占用的名称，冲突时追加 -2、-3。
func uniqueNodeName(used map[string]bool, base string) string {
	name := base
	for suffix := 2; used[name]; suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return name
}

// fallbackNodeName 生成可读、稳定的兜底名：优先 server:port（内核多数协议
// 遇到空 fragment 时不会兜底命名），缺失时依次回落到 server、port、协议类型。
func fallbackNodeName(n Node) string {
	server := strings.TrimSpace(n.Server)
	port := strings.TrimSpace(n.Port)
	switch {
	case server != "" && port != "":
		return server + ":" + port
	case server != "":
		return server
	case port != "":
		return "port:" + port
	case strings.TrimSpace(n.Type) != "":
		return strings.TrimSpace(n.Type)
	default:
		return "未命名节点"
	}
}

// MapString 把 map 中的值归一化为字符串，便于统一处理内核的类型抖动
// （"port": "443" 与 "port": 443 均可能出现）。
func MapString(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		if s, ok := v.(fmt.Stringer); ok {
			return s.String()
		}
		return fmt.Sprint(v)
	}
}

// NewNodeFromParts 由离散字段构造一个最小节点（测试与合成夹具用）。
func NewNodeFromParts(name, typ, server, port string, extra map[string]any) Node {
	raw := map[string]any{
		"name":   name,
		"type":   typ,
		"server": server,
		"port":   port,
	}
	for k, v := range extra {
		raw[k] = v
	}
	return NodeFromRaw(raw, "")
}

// ParseClashProxies 从 Clash/mihomo YAML 配置中提取 proxies 列表。
// 直接解析为 []map[string]any，与分享链接解析产物同构——两种订阅来源共享同一事实源，
// 渲染与过滤逻辑因此不需要区分来源。该函数不做任何字段归一化。
func ParseClashProxies(yamlBuf []byte) ([]map[string]any, error) {
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(yamlBuf, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML: %w", err)
	}
	if len(cfg.Proxies) == 0 {
		return nil, errors.New("配置中不含 proxies")
	}
	return cfg.Proxies, nil
}

// ParseClashProxyGroups 从 Clash/mihomo YAML 配置中提取 proxy-groups 定义。
// 没有 proxy-groups 时返回 nil（不是错误）；use provider 的分组没有 proxies 成员，保持空。
func ParseClashProxyGroups(yamlBuf []byte) ([]UpstreamGroup, error) {
	var cfg struct {
		Groups []struct {
			Name     string   `yaml:"name"`
			Type     string   `yaml:"type"`
			URL      string   `yaml:"url"`
			Interval int      `yaml:"interval"`
			Proxies  []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(yamlBuf, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML: %w", err)
	}
	if len(cfg.Groups) == 0 {
		return nil, nil
	}
	out := make([]UpstreamGroup, 0, len(cfg.Groups))
	for _, g := range cfg.Groups {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			continue
		}
		out = append(out, UpstreamGroup{
			Name: name, Type: strings.TrimSpace(g.Type), URL: strings.TrimSpace(g.URL),
			Interval: g.Interval, Members: g.Proxies,
		})
	}
	return out, nil
}

// ParseClashProviders 从 Clash/mihomo YAML 配置中提取 proxy-providers 定义。
// 与 ParseClashProxies 同构：直接取原始 map，不做字段归一化，原样透传给渲染器。
// 配置里没有 provider 时返回 nil（不是错误）——绝大多数订阅没有 provider。
// 顺序按 provider 名字典序固定，保证渲染产物确定性。
func ParseClashProviders(yamlBuf []byte) ([]Provider, error) {
	var cfg struct {
		Providers map[string]map[string]any `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal(yamlBuf, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML: %w", err)
	}
	if len(cfg.Providers) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(cfg.Providers))
	for n := range cfg.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Provider, 0, len(names))
	for _, n := range names {
		raw := cfg.Providers[n]
		if raw == nil {
			raw = map[string]any{}
		}
		out = append(out, Provider{Name: n, Raw: raw})
	}
	return out, nil
}

// ParseClashRules 从 Clash/mihomo YAML 配置中提取 rules 规则行。
// 与 ParseClashProxies 同构：直接取原始字符串列表，不做字段归一化。
// 配置里没有 rules 时返回 nil（不是错误）——绝大多数订阅没有内置规则。
// 底层能力：供后续 SQLite 持久化导入扫描复用，不在转换路径上隐式调用。
func ParseClashRules(yamlBuf []byte) ([]string, error) {
	var cfg struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(yamlBuf, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML: %w", err)
	}
	return cfg.Rules, nil
}

// ParseClashRuleProviders 从 Clash/mihomo YAML 配置中提取 rule-providers 定义。
// 与 ParseClashProviders 同构：直接取原始 map，不做字段归一化，原样透传给渲染器。
// 配置里没有 rule-providers 时返回 nil（不是错误）——绝大多数订阅没有 rule-provider。
// 顺序按 rule-provider 名字典序固定，保证渲染产物确定性。
func ParseClashRuleProviders(yamlBuf []byte) ([]RuleProvider, error) {
	var cfg struct {
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
	}
	if err := yaml.Unmarshal(yamlBuf, &cfg); err != nil {
		return nil, fmt.Errorf("解析 YAML: %w", err)
	}
	if len(cfg.RuleProviders) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(cfg.RuleProviders))
	for n := range cfg.RuleProviders {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]RuleProvider, 0, len(names))
	for _, n := range names {
		raw := cfg.RuleProviders[n]
		if raw == nil {
			raw = map[string]any{}
		}
		out = append(out, RuleProvider{Name: n, Raw: raw})
	}
	return out, nil
}
