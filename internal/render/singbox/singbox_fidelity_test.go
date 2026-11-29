package singbox

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/model"
)

// outboundByTag 按 tag 取出出站对象，供字段级断言复用。
func outboundByTag(t *testing.T, body []byte, tag string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	for _, o := range doc["outbounds"].([]any) {
		m := o.(map[string]any)
		if m["tag"] == tag {
			return m
		}
	}
	t.Fatalf("未找到出站 %q", tag)
	return nil
}

// hasOutbound 判断产物里是否存在指定 tag。
func hasOutbound(t *testing.T, body []byte, tag string) bool {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	for _, o := range doc["outbounds"].([]any) {
		if o.(map[string]any)["tag"] == tag {
			return true
		}
	}
	return false
}

func hasWarning(r *Renderer, substr string) bool {
	for _, w := range r.Warnings() {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}

// TestCondHy2ServerPorts 端口跳跃：Clash 的 ports 是 "35000-39000"，
// sing-box 的 server_ports 是数组、范围用冒号。丢掉这个字段节点仍能连主端口，
// 但机场给的跳跃能力就没了。
func TestCondHy2ServerPorts(t *testing.T) {
	n := node(t, "hysteria2", map[string]any{
		"password": "p", "sni": "s.example.com", "ports": "35000-39000,40000",
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-hysteria2")
	got, ok := out["server_ports"].([]any)
	if !ok {
		t.Fatalf("server_ports = %v，期望数组", out["server_ports"])
	}
	if len(got) != 2 || got[0] != "35000:39000" || got[1] != "40000:40000" {
		t.Errorf("server_ports = %v，期望 [35000:39000 40000:40000]", got)
	}
}

// TestCondHy2ServerPortsNumeric ports 写成数字时也要读出来；sing-box 的
// server_ports 每项都必须是 start:end，单端口写成 N:N。
func TestCondHy2ServerPortsNumeric(t *testing.T) {
	n := node(t, "hysteria2", map[string]any{
		"password": "p", "sni": "s.example.com", "ports": 40000,
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-hysteria2")
	got, _ := out["server_ports"].([]any)
	if len(got) != 1 || got[0] != "40000:40000" {
		t.Errorf("server_ports = %v，期望 [40000:40000]", got)
	}
}

// TestCondTuicRelayMode Clash 的 udp-relay-mode / reduce-rtt 要落到
// sing-box 的 udp_relay_mode / zero_rtt_handshake。
func TestCondTuicRelayMode(t *testing.T) {
	n := node(t, "tuic", map[string]any{
		"uuid": "u", "password": "p", "sni": "s.example.com",
		"udp-relay-mode": "native", "reduce-rtt": true,
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-tuic")
	if out["udp_relay_mode"] != "native" {
		t.Errorf("udp_relay_mode = %v，期望 native", out["udp_relay_mode"])
	}
	if out["zero_rtt_handshake"] != true {
		t.Errorf("zero_rtt_handshake = %v，期望 true", out["zero_rtt_handshake"])
	}
}

// TestCondAnyTLSIdleSession anytls 的空闲会话参数在 mihomo 里是 int 秒；
// sing-box 的 Duration 必须带单位，不能原样输出数字。
func TestCondAnyTLSIdleSession(t *testing.T) {
	n := node(t, "anytls", map[string]any{
		"password": "p", "sni": "s.example.com",
		"idle-session-check-interval": 30, "idle-session-timeout": "60",
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-anytls")
	if out["idle_session_check_interval"] != "30s" {
		t.Errorf("idle_session_check_interval = %v，期望 30s", out["idle_session_check_interval"])
	}
	if out["idle_session_timeout"] != "60s" {
		t.Errorf("idle_session_timeout = %v，期望 60s", out["idle_session_timeout"])
	}
}

// TestCondTransportHTTP vmess 的 HTTP 传输（Clash 的 network=http + http-opts）
// 映射到 sing-box 的 transport type=http，不能丢成裸 TCP。
func TestCondTransportHTTP(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "http",
		"http-opts": map[string]any{
			"method":  "GET",
			"path":    []any{"/foo"},
			"headers": map[string]any{"Host": []any{"a.example.com"}},
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok {
		t.Fatalf("transport = %v，期望 type=http", out["transport"])
	}
	if tr["type"] != "http" || tr["path"] != "/foo" || tr["method"] != "GET" {
		t.Errorf("transport = %v", tr)
	}
	host, _ := tr["host"].([]any)
	if len(host) != 1 || host[0] != "a.example.com" {
		t.Errorf("transport.host = %v，期望 [a.example.com]", tr["host"])
	}
}

// TestCondTransportH2 vless 的 h2 传输也是 sing-box 的 http transport，
// 旧实现把它当 httpupgrade，协议不对，节点连不上。
func TestCondTransportH2(t *testing.T) {
	n := node(t, "vless", map[string]any{
		"uuid": "u", "network": "h2", "tls": true, "servername": "s.example.com",
		"h2-opts": map[string]any{"path": "/", "host": []any{"a.example.com"}},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vless")
	tr, ok := out["transport"].(map[string]any)
	if !ok {
		t.Fatalf("transport = %v，期望 type=http", out["transport"])
	}
	if tr["type"] != "http" || tr["path"] != "/" {
		t.Errorf("transport = %v", tr)
	}
}

// TestCondUnsupportedTransportSkipped sing-box 不支持的传输不能静默降级成
// 裸 TCP——那会产出一个能加载但连不上的节点。跳过并告警。
func TestCondUnsupportedTransportSkipped(t *testing.T) {
	n := node(t, "vless", map[string]any{
		"uuid": "u", "network": "xhttp",
		"xhttp-opts": map[string]any{"path": "/x"},
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if hasOutbound(t, body, "n-vless") {
		t.Fatal("xhttp 节点不应被渲染成出站")
	}
	if !hasWarning(r, "xhttp") {
		t.Errorf("缺少 xhttp 跳过告警: %v", r.Warnings())
	}
}

// TestCondVlessEncryptionSkipped sing-box 的 vless 出站没有 encryption 字段，
// Xray 的 ML-KEM 加密节点无法在 sing-box 侧工作，跳过并告警。
func TestCondVlessEncryptionSkipped(t *testing.T) {
	n := node(t, "vless", map[string]any{
		"uuid": "u", "tls": true, "servername": "s.example.com",
		"encryption": "mlkem768x25519plus.native.0rtt.abc",
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if hasOutbound(t, body, "n-vless") {
		t.Fatal("非 none encryption 的 vless 节点不应被渲染成出站")
	}
	if !hasWarning(r, "encryption") {
		t.Errorf("缺少 encryption 跳过告警: %v", r.Warnings())
	}
}

// TestCondSSShadowTLSPluginSkipped sing-box 的 shadowsocks 插件实现里没有
// shadow-tls（实机报 plugin not found），保留成裸 ss 只会得到一个连不上的节点。
func TestCondSSShadowTLSPluginSkipped(t *testing.T) {
	n := node(t, "ss", map[string]any{
		"cipher": "aes-256-gcm", "password": "p",
		"plugin": "shadow-tls",
		"plugin-opts": map[string]any{
			"host": "a.example.com", "password": "p2", "version": 3,
		},
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if hasOutbound(t, body, "n-ss") {
		t.Fatal("shadow-tls 插件节点不应被渲染成裸 ss 出站")
	}
	if !hasWarning(r, "shadow-tls") {
		t.Errorf("缺少 shadow-tls 跳过告警: %v", r.Warnings())
	}
}

// TestCondSSObfsPlugin 普通 SIP003 插件要按 sing-box 的参数格式透传。
func TestCondSSObfsPlugin(t *testing.T) {
	n := node(t, "ss", map[string]any{
		"cipher": "aes-256-gcm", "password": "p",
		"plugin":      "obfs",
		"plugin-opts": map[string]any{"mode": "http", "host": "a.example.com"},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-ss")
	if out["plugin"] != "obfs-local" {
		t.Errorf("plugin = %v，期望 obfs-local", out["plugin"])
	}
	if out["plugin_opts"] != "obfs=http;obfs-host=a.example.com" {
		t.Errorf("plugin_opts = %v", out["plugin_opts"])
	}
}

// TestCondTLSCertPinWarnsWithClientFP 证书 pin 与 client-fingerprint 同时存在时，
// 证书 pin 仍然必须告警：两者语义不同，不能因为 client-fingerprint 可用就静默丢弃。
func TestCondTLSCertPinWarnsWithClientFP(t *testing.T) {
	const certFP = "bc53205c6e9d025262e60890d9f342480444ca5b753eb1009e15cfc7ee211399"
	n := node(t, "vless", map[string]any{
		"uuid": "u", "tls": true, "servername": "s.example.com",
		"client-fingerprint": "chrome", "fingerprint": certFP,
	})
	_, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if !hasWarning(r, "证书指纹") {
		t.Errorf("双指纹时缺少证书指纹告警: %v", r.Warnings())
	}
}

// TestCondTransportHTTPUpgradeFromWSOpts mihomo 的真实 httpupgrade 形态是
// network=httpupgrade + ws-opts；path 与 Host 不能丢。
func TestCondTransportHTTPUpgradeFromWSOpts(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "httpupgrade",
		"ws-opts": map[string]any{
			"path":    "/hu",
			"headers": map[string]any{"Host": "hu.example.com"},
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok {
		t.Fatalf("transport = %v，期望 type=httpupgrade", out["transport"])
	}
	if tr["type"] != "httpupgrade" || tr["path"] != "/hu" || tr["host"] != "hu.example.com" {
		t.Errorf("transport = %v", tr)
	}
}

// TestCondTransportWSV2RayHTTPUpgrade network=ws + v2ray-http-upgrade 是
// httpupgrade 的另一种合法写法，不能当普通 ws 输出。
func TestCondTransportWSV2RayHTTPUpgrade(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "ws",
		"ws-opts": map[string]any{
			"path":               "/hu2",
			"headers":            map[string]any{"Host": "hu2.example.com"},
			"v2ray-http-upgrade": true,
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok {
		t.Fatalf("transport = %v，期望 type=httpupgrade", out["transport"])
	}
	if tr["type"] != "httpupgrade" || tr["path"] != "/hu2" || tr["host"] != "hu2.example.com" {
		t.Errorf("transport = %v", tr)
	}
}

// TestCondTrojanXHTTPSkipped trojan 同样可能带 xhttp 传输；sing-box 不支持，
// 不能静默降级成裸 TCP。
func TestCondTrojanXHTTPSkipped(t *testing.T) {
	n := node(t, "trojan", map[string]any{
		"password": "p", "sni": "s.example.com", "network": "xhttp",
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if hasOutbound(t, body, "n-trojan") {
		t.Fatal("trojan xhttp 节点不应被渲染成裸 TCP 出站")
	}
	if !hasWarning(r, "xhttp") {
		t.Errorf("缺少 xhttp 跳过告警: %v", r.Warnings())
	}
}

// TestCondVlessEncryptionNone encryption=none 大小写不敏感，属于合法值。
func TestCondVlessEncryptionNone(t *testing.T) {
	n := node(t, "vless", map[string]any{
		"uuid": "u", "tls": true, "servername": "s.example.com", "encryption": "NONE",
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	if !hasOutbound(t, body, "n-vless") {
		t.Fatal("encryption=none 的 vless 节点不应被跳过")
	}
}

// TestCondTrojanWS trojan 的 ws 传输必须保留 path/Host。
func TestCondTrojanWS(t *testing.T) {
	n := node(t, "trojan", map[string]any{
		"password": "p", "sni": "s.example.com", "network": "ws",
		"ws-opts": map[string]any{
			"path":    "/t",
			"headers": map[string]any{"Host": "t.example.com"},
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-trojan")
	tr, ok := out["transport"].(map[string]any)
	if !ok || tr["type"] != "ws" || tr["path"] != "/t" {
		t.Errorf("transport = %v，期望 ws + /t", out["transport"])
	}
}

// TestCondTransportQUIC quic 传输没有额外选项，只写 type。
func TestCondTransportQUIC(t *testing.T) {
	n := node(t, "vmess", map[string]any{"uuid": "u", "network": "quic"})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok || tr["type"] != "quic" {
		t.Errorf("transport = %v，期望 type=quic", out["transport"])
	}
}

// TestCondTransportHTTPHeaders http-opts 的 host/method/headers 都要保留。
func TestCondTransportHTTPHeaders(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "http",
		"http-opts": map[string]any{
			"path":    []any{"/p"},
			"host":    []any{"h.example.com"},
			"method":  "POST",
			"headers": map[string]any{"User-Agent": []any{"UA"}},
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, _ := out["transport"].(map[string]any)
	host, _ := tr["host"].([]any)
	if len(host) != 1 || host[0] != "h.example.com" {
		t.Errorf("transport.host = %v", tr["host"])
	}
	if tr["method"] != "POST" {
		t.Errorf("transport.method = %v", tr["method"])
	}
	headers, _ := tr["headers"].(map[string]any)
	if headers["User-Agent"] != "UA" {
		t.Errorf("transport.headers = %v", headers)
	}
}

// TestCondTransportHTTPUpgradeOpts 旧字段形态 httpupgrade-opts 也要兼容。
func TestCondTransportHTTPUpgradeOpts(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "httpupgrade",
		"httpupgrade-opts": map[string]any{
			"path":    "/hu3",
			"host":    "hu3.example.com",
			"headers": map[string]any{"X-Test": "1"},
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok || tr["type"] != "httpupgrade" || tr["path"] != "/hu3" || tr["host"] != "hu3.example.com" {
		t.Errorf("transport = %v", out["transport"])
	}
	headers, _ := tr["headers"].(map[string]any)
	if headers["X-Test"] != "1" {
		t.Errorf("transport.headers = %v", headers)
	}
}

// TestCondHy2MPort mport 是 ports 的别名，同样要落成 server_ports。
func TestCondHy2MPort(t *testing.T) {
	n := node(t, "hysteria2", map[string]any{
		"password": "p", "sni": "s.example.com", "mport": "35001-35010",
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-hysteria2")
	got, _ := out["server_ports"].([]any)
	if len(got) != 1 || got[0] != "35001:35010" {
		t.Errorf("server_ports = %v", got)
	}
}

// TestCondHy2BadPorts 非法的端口范围只告警丢弃，不影响节点其它字段。
func TestCondHy2BadPorts(t *testing.T) {
	n := node(t, "hysteria2", map[string]any{
		"password": "p", "sni": "s.example.com", "ports": "abc",
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-hysteria2")
	if _, has := out["server_ports"]; has {
		t.Errorf("非法 ports 不应输出 server_ports: %v", out["server_ports"])
	}
	if !hasWarning(r, "无法解析") {
		t.Errorf("缺少端口范围告警: %v", r.Warnings())
	}
}

// TestCondAnyTLSFloatDuration YAML 数字会解成 float64，也要转成 Ns；
// 已带单位的字符串原样保留。
func TestCondAnyTLSFloatDuration(t *testing.T) {
	n := node(t, "anytls", map[string]any{
		"password": "p", "sni": "s.example.com",
		"idle-session-check-interval": 30.0, "idle-session-timeout": "1m30s",
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-anytls")
	if out["idle_session_check_interval"] != "30s" {
		t.Errorf("idle_session_check_interval = %v", out["idle_session_check_interval"])
	}
	if out["idle_session_timeout"] != "1m30s" {
		t.Errorf("idle_session_timeout = %v", out["idle_session_timeout"])
	}
}

// TestCondAnyTLSBadDuration 非法时长告警丢弃。
func TestCondAnyTLSBadDuration(t *testing.T) {
	n := node(t, "anytls", map[string]any{
		"password": "p", "sni": "s.example.com", "idle-session-timeout": "abc",
	})
	body, r := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-anytls")
	if _, has := out["idle_session_timeout"]; has {
		t.Errorf("非法时长不应输出: %v", out["idle_session_timeout"])
	}
	if !hasWarning(r, "不是合法时长") {
		t.Errorf("缺少时长告警: %v", r.Warnings())
	}
}

// TestCondSSV2RayPlugin v2ray-plugin 的 mode/host/path/tls/mux 要按 SIP003 组装。
func TestCondSSV2RayPlugin(t *testing.T) {
	n := node(t, "ss", map[string]any{
		"cipher": "aes-256-gcm", "password": "p",
		"plugin": "v2ray-plugin",
		"plugin-opts": map[string]any{
			"mode": "websocket", "host": "a.example.com", "path": "/ws",
			"tls": true, "mux": true,
		},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-ss")
	if out["plugin"] != "v2ray-plugin" {
		t.Errorf("plugin = %v", out["plugin"])
	}
	if out["plugin_opts"] != "mode=websocket;host=a.example.com;path=/ws;tls;mux=8" {
		t.Errorf("plugin_opts = %v", out["plugin_opts"])
	}
}

// TestServerPortsVariants 覆盖端口范围的合法/非法分支。
func TestServerPortsVariants(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		ok   bool
	}{
		{"35000-39000", []string{"35000:39000"}, true},
		{"40000", []string{"40000:40000"}, true},
		{"40000,", []string{"40000:40000"}, true},
		{"", nil, false},
		{"abc", nil, false},
		{"0-10", nil, false},
		{"20-10", nil, false},
		{"1-70000", nil, false},
		{"abc-def", nil, false},
	}
	for _, c := range cases {
		got, ok := serverPorts(c.in)
		if ok != c.ok {
			t.Errorf("serverPorts(%q) ok=%v，期望 %v", c.in, ok, c.ok)
			continue
		}
		if c.ok && (len(got) != len(c.want) || got[0] != c.want[0]) {
			t.Errorf("serverPorts(%q) = %v，期望 %v", c.in, got, c.want)
		}
	}
}

// TestRawPortsVariants 覆盖 rawPorts 的类型分支。
func TestRawPortsVariants(t *testing.T) {
	raw := map[string]any{
		"s": " 40000 ", "i": 40000, "i64": int64(40000),
		"f": 40000.0, "bad": 40000.5, "nil": nil,
	}
	for key, want := range map[string]string{
		"s": "40000", "i": "40000", "i64": "40000", "f": "40000",
		"bad": "", "nil": "", "missing": "",
	} {
		if got := rawPorts(raw, key); got != want {
			t.Errorf("rawPorts(%q) = %q，期望 %q", key, got, want)
		}
	}
}

// TestDurationValueVariants 覆盖 durationValue 的类型与非法值分支。
func TestDurationValueVariants(t *testing.T) {
	cases := []struct {
		in   any
		want string
		ok   bool
	}{
		{30, "30s", true},
		{int64(30), "30s", true},
		{30.0, "30s", true},
		{30.5, "", false},
		{"30", "30s", true},
		{"1m30s", "1m30s", true},
		{"", "", false},
		{"abc", "", false},
		{0, "", false},
		{int64(0), "", false},
	}
	for _, c := range cases {
		got, ok := durationValue(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("durationValue(%v) = %q,%v，期望 %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestFirstStringVariants 覆盖 firstString 的类型分支。
func TestFirstStringVariants(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"x", "x"},
		{[]string{"a", "b"}, "a"},
		{[]string{}, ""},
		{[]any{"a"}, "a"},
		{[]any{}, ""},
		{123, ""},
	}
	for _, c := range cases {
		if got := firstString(c.in); got != c.want {
			t.Errorf("firstString(%v) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestCondSSV2RayPluginEmpty 空 plugin-opts 也要能产出合法出站。
func TestCondSSV2RayPluginEmpty(t *testing.T) {
	n := node(t, "ss", map[string]any{
		"cipher": "aes-256-gcm", "password": "p",
		"plugin": "v2ray-plugin", "plugin-opts": map[string]any{},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-ss")
	if out["plugin"] != "v2ray-plugin" || out["plugin_opts"] != "" {
		t.Errorf("plugin/plugin_opts = %v/%v", out["plugin"], out["plugin_opts"])
	}
}

// TestCondTransportHTTPUpgradeLegacyOpts 覆盖 http-upgrade-opts 旧写法与缺失 Host。
func TestCondTransportHTTPUpgradeLegacyOpts(t *testing.T) {
	n := node(t, "vmess", map[string]any{
		"uuid": "u", "network": "httpupgrade",
		"http-upgrade-opts": map[string]any{"path": "/hu4"},
	})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok || tr["type"] != "httpupgrade" || tr["path"] != "/hu4" {
		t.Errorf("transport = %v", out["transport"])
	}
	if _, has := tr["host"]; has {
		t.Errorf("缺失 Host 时不应输出 host: %v", tr["host"])
	}
}

// TestCondTransportHTTPUpgradeNoOpts 没有任何 opts 时只输出 type。
func TestCondTransportHTTPUpgradeNoOpts(t *testing.T) {
	n := node(t, "vmess", map[string]any{"uuid": "u", "network": "httpupgrade"})
	body, _ := renderWith(t, DefaultOptions(), baseReq(model.NodeList{n}))
	out := outboundByTag(t, body, "n-vmess")
	tr, ok := out["transport"].(map[string]any)
	if !ok || tr["type"] != "httpupgrade" {
		t.Errorf("transport = %v", out["transport"])
	}
}
