// Package parse 是 SubForge 中唯一 import mihomo 内核的包（见 docs/adr/0001）。
//
// 职责边界：
//   - 订阅原文 / 分享链接 → Clash 配置 map（原始 map 即内部节点模型的事实源，全程不转结构体）
//   - 用内核校验配置 map 的合法性（构建运行期代理，不发起网络连接）
//
// 设计约束：内核 outbound 适配器没有 Marshal 方法（v1.19.31 实读），
// 因此渲染永远走原始 map 往返；其余包一律不 import 内核，只依赖 map 与自有模型。
package parse

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	mihomoadapter "github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/common/convert"

	"github.com/tktogether/subforge/internal/model"
)

// ErrEmptySubscription 表示订阅内容中没有解析出任何节点。
var ErrEmptySubscription = errors.New("订阅中未解析出任何节点")

// ConvertSubscription 将订阅原文（分享链接，可整体为 Base64）转换为 Clash 配置 map 列表。
// 支持的协议由内核 common/convert 决定：vmess / vless(含 reality) / hysteria / hysteria2 /
// tuic / trojan / ss / ssr / socks(5) / http(s) / anytls / mierus。
func ConvertSubscription(buf []byte) ([]map[string]any, error) {
	nodes, err := convert.ConvertsV2Ray(prepareLinkNames(buf))
	if err != nil {
		return nil, fmt.Errorf("解析订阅内容: %w", err)
	}
	if len(nodes) == 0 {
		return nil, ErrEmptySubscription
	}
	clearUnnamedMarkers(nodes)
	normalizeObfsNone(nodes)
	return ensureNodeNames(nodes), nil
}

// ensureNodeNames 在解析边界补齐缺失的节点名。
//
// 空名会让 Clash 客户端与 provider 同步脚本把整份配置判为 proxy without name；
// 兜底名在进入管线前就落地，机场名前缀等后续步骤才能正常作用。
func ensureNodeNames(nodes []map[string]any) []map[string]any {
	return model.NewNodeList(nodes, "").EnsureNodeNames().Raws()
}

// unnamedMarkerPrefix 是转换前写入空名链接的临时名称前缀。
// 内核会原样保留这个 fragment/ps/remarks，转换完成后 clearUnnamedMarkers
// 再把带前缀的名称清空，交给 EnsureNodeNames 生成 server:port 兜底名。
// 这样不依赖内核 -01/-02 占位名的形态，也不会误伤用户自建的 -01。
const unnamedMarkerPrefix = "__subforge_unnamed_"

// prepareLinkNames 为缺少名称的分享链接写入名称标记，只改名称字段。
func prepareLinkNames(buf []byte) []byte {
	data := convert.DecodeBase64(buf)
	lines := strings.Split(string(data), "\n")
	changed := false
	markerIdx := 0
	for i, raw := range lines {
		line := strings.TrimRight(string(raw), " \r")
		marked, ok := markEmptyLinkName(line, markerIdx)
		if ok {
			markerIdx++
			changed = true
			lines[i] = marked
			continue
		}
		lines[i] = line
	}
	if !changed {
		return buf
	}
	return []byte(strings.Join(lines, "\n"))
}

func markEmptyLinkName(line string, idx int) (string, bool) {
	scheme, body, ok := strings.Cut(line, "://")
	if !ok {
		return line, false
	}
	marker := fmt.Sprintf("%s%d__", unnamedMarkerPrefix, idx)
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "vmess":
		return markVmessName(line, body, marker)
	case "ssr":
		return markSSRName(line, body, marker)
	default:
		if !linkNeedsName(scheme) {
			return line, false
		}
		u, err := url.Parse(line)
		if err != nil || strings.TrimSpace(u.Fragment) != "" {
			return line, false
		}
		return appendFragmentName(line, marker), true
	}
}

// linkNeedsName 列出内核不会为空 fragment 自动命名的协议。
// socks/http/anytls/mierus 会回落到 server 或 server:port，无需写入标记。
func linkNeedsName(scheme string) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "hysteria", "hysteria2", "hy2", "hysteria2+realm", "hy2+realm",
		"tuic", "trojan", "vless", "ss":
		return true
	default:
		return false
	}
}

func appendFragmentName(line, name string) string {
	if i := strings.LastIndexByte(line, '#'); i >= 0 {
		line = line[:i]
	}
	return line + "#" + url.PathEscape(name)
}

// markVmessName 处理 Base64 JSON 与 Xray URL 两种 vmess 形态。
func markVmessName(line, body, marker string) (string, bool) {
	raw, frag, hasFrag := strings.Cut(body, "#")
	if hasFrag && strings.TrimSpace(frag) != "" {
		return line, false
	}
	decoded, enc, ok := decodeLinkBase64(raw)
	if !ok {
		return appendFragmentName(line, marker), true
	}
	var values map[string]any
	if json.Unmarshal(decoded, &values) != nil || values == nil {
		return appendFragmentName(line, marker), true
	}
	ps, _ := values["ps"].(string)
	if strings.TrimSpace(ps) != "" {
		return line, false
	}
	values["ps"] = marker
	out, err := json.Marshal(values)
	if err != nil {
		return line, false
	}
	return "vmess://" + enc.EncodeToString(out), true
}

// markSSRName 按内核 decodeUrlSafe 的口径（RawURLEncoding）判断 remarks；
// 非规范编码在内核里会退化成空名，因此同样写入标记。
func markSSRName(line, body, marker string) (string, bool) {
	decoded, _, ok := decodeLinkBase64(body)
	if !ok {
		return line, false
	}
	before, after, found := strings.Cut(string(decoded), "/?")
	if !found {
		return line, false
	}
	// 内核在 ParseQuery 前会先把 +/ 换成 -_（urlSafe），这里保持一致。
	query, err := url.ParseQuery(strings.NewReplacer("+", "-", "/", "_").Replace(after))
	if err != nil {
		return line, false
	}
	if remarks := query.Get("remarks"); remarks != "" {
		if dec, err := base64.RawURLEncoding.DecodeString(remarks); err == nil && strings.TrimSpace(string(dec)) != "" {
			return line, false
		}
	}
	query.Set("remarks", base64.RawURLEncoding.EncodeToString([]byte(marker)))
	encoded := base64.RawURLEncoding.EncodeToString([]byte(before + "/?" + query.Encode()))
	return "ssr://" + encoded, true
}

func clearUnnamedMarkers(nodes []map[string]any) {
	for _, n := range nodes {
		if strings.HasPrefix(model.MapString(n, "name"), unnamedMarkerPrefix) {
			n["name"] = ""
		}
	}
}

func decodeLinkBase64(s string) ([]byte, *base64.Encoding, bool) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, enc, true
		}
	}
	return nil, nil, false
}

// normalizeObfsNone 把 hysteria / hysteria2 节点里的 obfs=none 归一成「无混淆」。
//
// 内核转换器（common/convert/converter.go）会把链接 query 里的 obfs 原样拷进配置 map，
// 而 hysteria2 outbound 构造时要求非空 obfs 必须配套 obfs-password（"missing obfs
// password"）。URI 规范里 obfs=none 表示不做混淆、没有密码，因此必须在解析边界剥掉，
// 否则 `obfs=none` 的合法链接会被 400 拒收。按规范语义，none 时连 obfs-password
// 一起删（即使个别链接同时带了密码，none 也表示不启用混淆）。
//
// hysteria（v1）内核行为不同：obfs 值直接当 XPlus 混淆密钥用、不检查密码，obfs=none
// 不会报错，但会把 "none" 当密钥去连一个没开混淆的服务端，连接必然失败——同样剥掉。
// 其余 obfs 值（salamander 等）原样保留，不放宽内核其它校验语义。
func normalizeObfsNone(nodes []map[string]any) {
	for _, n := range nodes {
		typ, _ := n["type"].(string)
		switch strings.ToLower(strings.TrimSpace(typ)) {
		case "hysteria", "hysteria2":
		default:
			continue
		}
		obfs, _ := n["obfs"].(string)
		if !strings.EqualFold(strings.TrimSpace(obfs), "none") {
			continue
		}
		delete(n, "obfs")
		delete(n, "obfs-password")
	}
}

// Validate 用内核构建运行期代理，校验单个 Clash 配置 map 是否被内核接受。
// 不发起网络连接，仅做结构校验与构造。
//
// 必须显式 Close 构造出的代理：部分 outbound（wireguard 的 workers、tailscale
// 的全局 DNS 注册、ssh/zerotier 的文件读取）在构造期就占用资源，不能只靠
// GC finalizer——tailscale 因全局表持有引用，finalizer 永远不会触发。
func Validate(mapping map[string]any) (err error) {
	// 订阅节点是不可信输入：第三方 outbound 构造器若 panic，不能让整个转换
	// 请求或后台重建 goroutine 崩掉。把 panic 当作该节点校验失败处理。
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("节点 %q: 校验崩溃: %v", NameOf(mapping), r)
		}
	}()
	proxy, err := mihomoadapter.ParseProxy(mapping)
	if err != nil {
		return fmt.Errorf("节点 %q: %w", NameOf(mapping), err)
	}
	if proxy != nil {
		_ = proxy.Close()
	}
	return nil
}

// Format 表示订阅内容解码后的类型。
type Format int

const (
	// FormatLinks 明文分享链接（换行分隔）。
	FormatLinks Format = iota
	// FormatClashYAML Clash/mihomo YAML 配置（含 proxies 列表）。
	FormatClashYAML
)

// String 返回格式名（日志与 API 用）。
func (f Format) String() string {
	switch f {
	case FormatLinks:
		return "links"
	case FormatClashYAML:
		return "clash-yaml"
	default:
		return "unknown"
	}
}

// SniffResult 是订阅内容形态识别结果。
type SniffResult struct {
	// Encoded 外层是否为整体 Base64 编码。
	Encoded bool
	// Format 解码后的内容类型。
	Format Format
	// Decoded 解码后的内容（Encoded=false 时为去空白后的原文）。
	Decoded []byte
}

// Sniff 识别订阅内容的编码形态与内层类型。
// 判定顺序：明文链接 → Clash/YAML 配置 → 整体 Base64（递归识别内层）。
// 识别失败返回 error，调用方应终止该来源（而不是带着不可辨认内容继续）。
func Sniff(buf []byte) (SniffResult, error) {
	// UTF-8 BOM 不是空白，先剥掉再 TrimSpace；部分 Windows 编辑器/导出工具会带。
	b := bytes.TrimSpace(bytes.TrimPrefix(buf, []byte{0xEF, 0xBB, 0xBF}))
	if len(b) == 0 {
		return SniffResult{}, ErrEmptySubscription
	}

	// 形态判定只看第一条有内容意义的行：机场与转换器常在 YAML 前写注释头
	// （SubForge 自己的产物就是「# 此配置由…」开头），把注释当首行会误判成
	// 无法识别。空行、YAML 注释与文档分隔符都要跳过。
	line, start := contentLine(string(b))
	if strings.Contains(line, "://") {
		return SniffResult{Format: FormatLinks, Decoded: b}, nil
	}
	if strings.Contains(line, ":") {
		return SniffResult{Format: FormatClashYAML, Decoded: b}, nil
	}

	// 注释头之后可能是整体 Base64：从第一条内容行开始试，避免注释让解码失败。
	candidate := b
	if start >= 0 {
		candidate = b[start:]
	}
	if decoded, ok := tryBase64Blob(candidate); ok {
		if res, err := Sniff(decoded); err == nil {
			res.Encoded = true
			return res, nil
		}
	}
	return SniffResult{}, fmt.Errorf("无法识别订阅内容形态（前 64 字节: %q）", preview(b))
}

// Decoded 是一次来源解码的完整结果：节点 + 透传的 proxy-provider 定义 + 内置规则 + rule-provider 定义。
type Decoded struct {
	// Nodes 解析出的节点（原始 config map）。
	Nodes []map[string]any
	// Providers Clash YAML 里的 proxy-providers 定义；分享链接来源恒为空。
	Providers []model.Provider
	// Rules Clash YAML 里的 rules 规则行；分享链接来源恒为空。
	// 底层能力：供后续 SQLite 持久化导入扫描复用，不在转换路径上隐式合并。
	Rules []string
	// RuleProviders Clash YAML 里的 rule-providers 定义；分享链接来源恒为空。
	RuleProviders []model.RuleProvider
	// ProxyGroups Clash YAML 里的 proxy-groups 定义；分享链接来源恒为空。
	// 导入时按成员落库，避免机场自带分组在解析阶段丢失。
	ProxyGroups []model.UpstreamGroup
	// Warnings 解析告警（如 rule-providers 提取失败）；非阻断。
	Warnings []string
}

// DecodeSubscription 把订阅原文解析为节点列表（原始 config map），自动识别
// 明文链接 / 整体 Base64 链接 / Clash YAML 配置。fetch → model 管线统一走这里。
func DecodeSubscription(buf []byte) ([]map[string]any, error) {
	d, err := DecodeSource(buf)
	if err != nil {
		return nil, err
	}
	return d.Nodes, nil
}

// DecodeSource 在 DecodeSubscription 基础上额外提取 Clash YAML 里的 proxy-providers，
// 供 Engine 原样透传到产物（mihomo 的 provider 字段兼容）。分享链接来源没有 provider 概念。
func DecodeSource(buf []byte) (Decoded, error) {
	sniff, err := Sniff(buf)
	if err != nil {
		return Decoded{}, err
	}
	switch sniff.Format {
	case FormatClashYAML:
		proxies, err := model.ParseClashProxies(sniff.Decoded)
		if err != nil {
			return Decoded{}, fmt.Errorf("解析 Clash YAML: %w", err)
		}
		// provider 解析失败不该拖垮节点：节点是主体，provider 只是附加透传。
		providers, _ := model.ParseClashProviders(sniff.Decoded)
		// 内置规则同样不该拖垮节点：规则是附加项，提取失败只记 nil。
		rules, _ := model.ParseClashRules(sniff.Decoded)
		// rule-providers 是附加项：解析失败只记告警，不拖垮节点。
		ruleProviders, err := model.ParseClashRuleProviders(sniff.Decoded)
		var warnings []string
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("解析 rule-providers 失败: %v", err))
		}
		// proxy-groups 同样只是附加项：解析失败不拖垮节点。
		proxyGroups, _ := model.ParseClashProxyGroups(sniff.Decoded)
		// 用户手写的 Clash YAML 也可能有 hysteria2 obfs: none，不剥掉会被内核拒收。
		normalizeObfsNone(proxies)
		proxies = ensureNodeNames(proxies)
		return Decoded{Nodes: proxies, Providers: providers, Rules: rules, RuleProviders: ruleProviders,
			ProxyGroups: proxyGroups, Warnings: warnings}, nil
	default:
		nodes, err := convert.ConvertsV2Ray(prepareLinkNames(sniff.Decoded))
		if err != nil {
			return Decoded{}, fmt.Errorf("解析订阅内容: %w", err)
		}
		if len(nodes) == 0 {
			return Decoded{}, ErrEmptySubscription
		}
		clearUnnamedMarkers(nodes)
		normalizeObfsNone(nodes)
		nodes = ensureNodeNames(nodes)
		return Decoded{Nodes: nodes}, nil
	}
}

// NameOf 从原始配置 map 取节点名（校验与错误消息用）。
func NameOf(mapping map[string]any) string {
	if s, ok := mapping["name"].(string); ok {
		return s
	}
	return fmt.Sprint(mapping["name"])
}

// UsableNodeNames 返回可实际连接的节点名。
// 机场常用 127.0.0.1 上的假节点展示剩余流量/到期时间，这类占位节点
// 不应参与「分组是否覆盖全部节点」的判断。
func UsableNodeNames(nodes []map[string]any) []string {
	all := make([]string, 0, len(nodes))
	usable := make([]string, 0, len(nodes))
	for _, n := range nodes {
		name := NameOf(n)
		all = append(all, name)
		if usableNode(n) {
			usable = append(usable, name)
		}
	}
	// 全是占位节点时没有可用的分母，按原样返回，避免把分组误判成空集。
	if len(usable) == 0 {
		return all
	}
	return usable
}

func usableNode(n map[string]any) bool {
	server, ok := n["server"].(string)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(server)) {
	case "", "127.0.0.1", "localhost", "::1", "[::1]", "0.0.0.0":
		return false
	}
	return true
}

// contentLine 返回第一条可用于形态判定的行及其字节偏移：跳过空行、YAML
// 注释、文档分隔符与 YAML 指令；没有内容行时返回 ("", -1)。偏移供 Base64
// 候选从该行开始解码。逐行扫描而不是 strings.Split，避免对 64MB 上限的
// 大订阅一次性分配全量行切片。
func contentLine(s string) (string, int) {
	for start := 0; start < len(s); {
		end := strings.IndexByte(s[start:], '\n')
		lineEnd, next := len(s), len(s)
		if end >= 0 {
			lineEnd = start + end
			next = lineEnd + 1
		}
		line := strings.TrimSpace(s[start:lineEnd])
		if line != "" && !strings.HasPrefix(line, "#") && line != "---" && !strings.HasPrefix(line, "%YAML") {
			return line, start
		}
		start = next
	}
	return "", -1
}

func tryBase64Blob(b []byte) ([]byte, bool) {
	s := strings.TrimSpace(string(b))
	// 单块 Base64（订阅常见形态）；多行 blob 不识别，避免把链接列表误判为编码内容。
	if len(s) < 16 || strings.ContainsAny(s, "\r\n") {
		return nil, false
	}
	if !isBase64Alphabet(s) {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if out, err := enc.Strict().DecodeString(s); err == nil {
			return out, true
		}
	}
	return nil, false
}

func isBase64Alphabet(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	return true
}

func preview(b []byte) string {
	if len(b) > 64 {
		b = b[:64]
	}
	return string(b)
}
