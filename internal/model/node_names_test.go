package model

import (
	"strings"
	"testing"
)

// TestNodeListEnsureNodeNames 空名节点按 server:port 生成兜底名，
// 生成名与批内已有名称或彼此冲突时追加序号；非空名称保持原样。
func TestNodeListEnsureNodeNames(t *testing.T) {
	raws := []map[string]any{
		{"name": "HK", "type": "ss", "server": "a.example.com", "port": "8388"},
		{"type": "hysteria2", "server": "206.187.197.74", "port": "12030"},
		{"name": "  ", "type": "vless", "server": "206.187.197.74", "port": "12030"},
		{"name": "206.187.197.74:12030", "type": "trojan", "server": "b.example.com", "port": "443"},
		{"type": "ss", "server": "", "port": ""},
		{},
		{"type": "ss", "server": "only-server.example.com"},
		{"type": "ss", "port": "443"},
	}
	got := NewNodeList(raws, "src").EnsureNodeNames()
	want := []string{
		"HK",
		"206.187.197.74:12030-2",
		"206.187.197.74:12030-3",
		"206.187.197.74:12030",
		"ss",
		"未命名节点",
		"only-server.example.com",
		"port:443",
	}
	for i, w := range want {
		if got[i].Name != w {
			t.Errorf("[%d] Name = %q，want %q", i, got[i].Name, w)
		}
		if got[i].Raw["name"] != w {
			t.Errorf("[%d] Raw[name] = %v，want %q", i, got[i].Raw["name"], w)
		}
	}
	// 非空名称不应被改写，节点其它字段也不受影响。
	if got[0].Server != "a.example.com" || got[0].Port != "8388" {
		t.Errorf("非空名称节点的字段被改动: %+v", got[0])
	}
}

// TestNodeListEnsureNodeNames_NilRaw 覆盖 Raw 为 nil 的节点，避免写入时 panic。
func TestNodeListEnsureNodeNames_NilRaw(t *testing.T) {
	got := NodeList{{Name: "", Type: "ss", Server: "a.example.com", Port: "8388"}}.EnsureNodeNames()
	if got[0].Name != "a.example.com:8388" || got[0].Raw["name"] != "a.example.com:8388" {
		t.Fatalf("nil Raw 未正确补名: %+v", got[0])
	}
}

// TestNodeListEnsureNodeNames_GeneratedAvoidsExisting 已有名称（含重复名）
// 保持原样，生成名避让它们；重复名不重命名，避免改变既有分组引用。
func TestNodeListEnsureNodeNames_GeneratedAvoidsExisting(t *testing.T) {
	raws := []map[string]any{
		{"name": "a.example.com:1", "type": "ss", "server": "x.example.com", "port": "9"},
		{"type": "hysteria2", "server": "a.example.com", "port": "1"},
		{"name": "DUP", "type": "ss", "server": "b.example.com", "port": "2"},
		{"name": "DUP", "type": "ss", "server": "c.example.com", "port": "3"},
	}
	got := NewNodeList(raws, "src").EnsureNodeNames()
	want := []string{"a.example.com:1", "a.example.com:1-2", "DUP", "DUP"}
	for i, w := range want {
		if got[i].Name != w || got[i].Raw["name"] != w {
			t.Errorf("[%d] name = %q / Raw=%v，want %q", i, got[i].Name, got[i].Raw["name"], w)
		}
	}
}

// TestNodeListEnsureUniqueNodeNames 渲染前对合并节点集去重：首个保留，
// 后续改名并返回告警，供调用方暴露路由名称变化。
func TestNodeListEnsureUniqueNodeNames(t *testing.T) {
	raws := []map[string]any{
		{"name": "DUP", "type": "ss", "server": "a.example.com", "port": "1"},
		{"name": "DUP", "type": "ss", "server": "b.example.com", "port": "2"},
		{"name": "-01", "type": "ss", "server": "c.example.com", "port": "3"},
		{"type": "hysteria2", "server": "d.example.com", "port": "4"},
	}
	got, warns := NewNodeList(raws, "src").EnsureUniqueNodeNames()
	want := []string{"DUP", "DUP-2", "-01", "d.example.com:4"}
	for i, w := range want {
		if got[i].Name != w {
			t.Errorf("[%d] name = %q，want %q", i, got[i].Name, w)
		}
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "DUP") || !strings.Contains(warns[0], "DUP-2") {
		t.Fatalf("重名告警不符: %v", warns)
	}
}

// TestNodeListEnsureNodeNames_KeepsUserDashNames 用户自定义的 -01 名称保持原样。
func TestNodeListEnsureNodeNames_KeepsUserDashNames(t *testing.T) {
	got := NewNodeList([]map[string]any{
		{"name": "-01", "type": "ss", "server": "a.example.com", "port": "1"},
	}, "src").EnsureNodeNames()
	if got[0].Name != "-01" {
		t.Fatalf("默认入口不应改写 -01: %q", got[0].Name)
	}
}

// TestNodeListEnsureNodeNames_Reserved 生成名避让代理组名与内置出站。
func TestNodeListEnsureNodeNames_Reserved(t *testing.T) {
	nodes := NewNodeList([]map[string]any{
		{"type": "hysteria2", "server": "a.example.com", "port": "1"},
	}, "src")
	got := nodes.EnsureNodeNames("a.example.com:1", "DIRECT")
	if got[0].Name != "a.example.com:1-2" {
		t.Fatalf("生成名未避让保留名: %q", got[0].Name)
	}
}

// TestNodeListEnsureNodeNames_RawIsFact 派生字段与 Raw 不一致时以 Raw 为准。
func TestNodeListEnsureNodeNames_RawIsFact(t *testing.T) {
	n := Node{
		Name: "stale", Raw: map[string]any{"name": "", "type": "ss", "server": "a.example.com", "port": "1"},
		Type: "ss", Server: "a.example.com", Port: "1",
	}
	got := NodeList{n}.EnsureNodeNames()
	if got[0].Name != "a.example.com:1" || got[0].Raw["name"] != "a.example.com:1" {
		t.Fatalf("Raw 空名未被修正: %+v", got[0])
	}
}
