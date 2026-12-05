package parse

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// TestConvertSubscription_FillsEmptyNodeName 内核转换器对空 fragment 的
// hysteria2 链接不兜底命名；解析边界必须补一个稳定的 server:port 名称，
// 否则 Clash 客户端与 provider 同步脚本会以 proxy without name 拒收整份配置。
func TestConvertSubscription_FillsEmptyNodeName(t *testing.T) {
	link := "hysteria2://pass123@203.0.113.10:8443#"
	nodes, err := ConvertSubscription([]byte(link))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("节点数 = %d，want 1", len(nodes))
	}
	if got := NameOf(nodes[0]); got != "203.0.113.10:8443" {
		t.Fatalf("空 fragment 节点名 = %q，want %q", got, "203.0.113.10:8443")
	}
	if got := nodes[0]["name"]; got != "203.0.113.10:8443" {
		t.Fatalf("Raw[name] = %v，want server:port", got)
	}
}

// TestConvertSubscription_FillsRepeatedEmptyNames 同一个订阅里有多条空 fragment
// 链接时，转换前写入的名称标记会被替换成 server:port，并保证批次内唯一。
func TestConvertSubscription_FillsRepeatedEmptyNames(t *testing.T) {
	links := strings.Join([]string{
		"hysteria2://p1@203.0.113.10:8443#",
		"hysteria2://p2@203.0.113.10:8443#",
		"hysteria2://p3@203.0.113.10:8443#",
	}, "\n")
	nodes, err := ConvertSubscription([]byte(links))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	want := []string{"203.0.113.10:8443", "203.0.113.10:8443-2", "203.0.113.10:8443-3"}
	if len(nodes) != len(want) {
		t.Fatalf("节点数 = %d，want %d", len(nodes), len(want))
	}
	for i, w := range want {
		if got := NameOf(nodes[i]); got != w {
			t.Errorf("[%d] name = %q，want %q", i, got, w)
		}
	}
}

// TestDecodeSource_KeepsDashNameWithoutEmptyLink 没有空 fragment 时，
// -01 是用户自己写的名称，不能当内核占位名改写。
func TestDecodeSource_KeepsDashNameWithoutEmptyLink(t *testing.T) {
	d, err := DecodeSource([]byte("hysteria2://pass@203.0.113.10:8443#-01\n"))
	if err != nil {
		t.Fatalf("DecodeSource: %v", err)
	}
	if got := NameOf(d.Nodes[0]); got != "-01" {
		t.Fatalf("无空名链接时不应改写 -01: %q", got)
	}
}

// TestConvertSubscription_PreservesDashNameWithEmptyLink 同一批次里既有空名
// 链接、又有用户自己命名的 -01 时，只给空名节点补兜底名，不能改写 -01。
func TestConvertSubscription_PreservesDashNameWithEmptyLink(t *testing.T) {
	nodes, err := ConvertSubscription([]byte(
		"hysteria2://p1@203.0.113.10:8443#\nhysteria2://p2@203.0.113.11:8444#-01\n"))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	want := []string{"203.0.113.10:8443", "-01"}
	for i, w := range want {
		if got := NameOf(nodes[i]); got != w {
			t.Errorf("[%d] name = %q，want %q", i, got, w)
		}
	}
}

// TestConvertSubscription_VmessEmptyPs vmess Base64 JSON 的 ps 为空时，
// 转换前写入名称标记，最终输出 server:port。
func TestConvertSubscription_VmessEmptyPs(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"v": "2", "ps": "", "add": "203.0.113.10", "port": "443", "id": "uuid",
	})
	link := "vmess://" + base64.StdEncoding.EncodeToString(body)
	nodes, err := ConvertSubscription([]byte(link))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	if got := NameOf(nodes[0]); got != "203.0.113.10:443" {
		t.Fatalf("vmess 空 ps 未补名: %q", got)
	}
}

// TestConvertSubscription_SSREmptyRemarks SSR remarks 非规范编码时，
// 内核会得到空名；名称标记同样要生效。
func TestConvertSubscription_SSREmptyRemarks(t *testing.T) {
	password := base64.RawURLEncoding.EncodeToString([]byte("pass"))
	body := "203.0.113.10:8443:origin:aes-256-cfb:plain:" + password + "/?remarks=!!!"
	link := "ssr://" + base64.RawURLEncoding.EncodeToString([]byte(body))
	nodes, err := ConvertSubscription([]byte(link))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	if got := NameOf(nodes[0]); got != "203.0.113.10:8443" {
		t.Fatalf("SSR 空 remarks 未补名: %q", got)
	}
}

// TestDecodeSource_FillsMissingNames Clash YAML 来源同样可能缺名或为空白；
// 同批次内生成的名称必须互不冲突。
func TestDecodeSource_FillsMissingNames(t *testing.T) {
	yaml := []byte(`proxies:
  - type: hysteria2
    server: 203.0.113.10
    port: 8443
    password: p1
  - name: "  "
    type: hysteria2
    server: 203.0.113.10
    port: 8443
    password: p2
  - name: keep-me
    type: ss
    server: 203.0.113.11
    port: 8388
    cipher: aes-256-gcm
    password: p3
`)
	d, err := DecodeSource(yaml)
	if err != nil {
		t.Fatalf("DecodeSource: %v", err)
	}
	want := []string{"203.0.113.10:8443", "203.0.113.10:8443-2", "keep-me"}
	for i, w := range want {
		if got := NameOf(d.Nodes[i]); got != w {
			t.Errorf("[%d] name = %q，want %q", i, got, w)
		}
	}
}
