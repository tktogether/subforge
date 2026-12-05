package convert

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/model"
	"github.com/tktogether/subforge/internal/parse"
	"github.com/tktogether/subforge/internal/render"
)

func testSnellNodes(t *testing.T) model.NodeList {
	t.Helper()
	d, err := parse.DecodeSource([]byte(clashWithSnellV6))
	if err != nil {
		t.Fatalf("解析夹具: %v", err)
	}
	return model.NewNodeList(d.Nodes, "test")
}

const clashWithSnellV6 = `proxies:
  - name: snell-v6
    type: snell
    server: 203.0.113.10
    port: 8893
    psk: psk123456
    version: 6
    udp: true
  - name: snell-v4
    type: snell
    server: 203.0.113.11
    port: 8893
    psk: psk123456
    version: 4
    udp: true
  - name: ss-ok
    type: ss
    server: 203.0.113.12
    port: 8388
    cipher: aes-256-gcm
    password: pass123456
`

// TestEngine_ClashSkipsKernelUnsupportedSnellV6 回归：Snell v6 节点在 Clash 目标
// 下会让整个配置被 mihomo（<1.19.34）拒绝加载。渲染前必须裁剪该节点并告警，
// 其余节点与分组照常输出；分组里指向被裁节点的字面量成员也要清掉。
func TestEngine_ClashSkipsKernelUnsupportedSnellV6(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.yaml")
	if err := os.WriteFile(src, []byte(clashWithSnellV6), 0o600); err != nil {
		t.Fatalf("写夹具: %v", err)
	}
	e := newEngine(t)
	res, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Files:  []string{src},
		Raw:    map[string][]string{},
		Groups: []render.Group{
			{Name: "含被裁节点", Type: "select", Proxies: []string{"snell-v6", "snell-v4"}},
			{Name: "只含被裁节点", Type: "select", Proxies: []string{"snell-v6"}},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.RawNodes != 3 || res.Nodes != 2 {
		t.Errorf("节点数 Raw=%d Nodes=%d，want 3/2", res.RawNodes, res.Nodes)
	}
	body := string(res.Body)
	if strings.Contains(body, "snell-v6") {
		t.Error("产物仍包含 snell-v6（节点或分组成员）")
	}
	for _, want := range []string{"snell-v4", "ss-ok"} {
		if !strings.Contains(body, want) {
			t.Errorf("产物缺少兼容节点 %q", want)
		}
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "snell-v6") || !strings.Contains(joined, "snell version error: 6") {
		t.Errorf("告警未说明被裁节点与原因: %v", res.Warnings)
	}
	// 只含被裁节点的分组必须兜底 DIRECT，不能输出空 proxies 让 mihomo 拒绝。
	if !strings.Contains(body, "- DIRECT") {
		t.Error("空成员分组未兜底 DIRECT")
	}
}

// TestEngine_NonClashTargetKeepsNodes 保证内核裁剪只作用于 Clash 目标：
// 分享链接等目标有自己的跳过逻辑，不能提前按 Clash 内核口径删节点。
func TestEngine_NonClashTargetKeepsNodes(t *testing.T) {
	e := newEngine(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src.yaml")
	if err := os.WriteFile(src, []byte(clashWithSnellV6), 0o600); err != nil {
		t.Fatalf("写夹具: %v", err)
	}
	res, err := e.Run(context.Background(), Params{
		Target: "sing-box",
		Files:  []string{src},
		Raw:    map[string][]string{},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Nodes != 3 {
		t.Errorf("sing-box 目标 Nodes = %d，want 3（snell 由渲染器自行跳过）", res.Nodes)
	}
}

// TestKernelCompatibleNodes_OnlyClash 直测裁剪入口的目标判定与返回值。
func TestKernelCompatibleNodes_OnlyClash(t *testing.T) {
	nodes := testSnellNodes(t)
	kept, dropped, warns := kernelCompatibleNodes(nodes, "clash.meta.json")
	if kept.Len() != 2 || len(dropped) != 1 || len(warns) != 1 {
		t.Fatalf("clash.meta.json: kept=%d dropped=%d warns=%d，want 2/1/1", kept.Len(), len(dropped), len(warns))
	}
	kept, dropped, warns = kernelCompatibleNodes(nodes, "list")
	if kept.Len() != 3 || dropped != nil || warns != nil {
		t.Fatalf("list 不应裁剪: kept=%d dropped=%v warns=%v", kept.Len(), dropped, warns)
	}
}

// TestEngine_PrunesInvalidRegexMemberOfDroppedNode 覆盖 pruneDroppedMembers 的
// 真实用途：节点名不是合法正则时，ResolveGroups 会把它按字面量保留，裁剪后
// 必须再清一遍，否则产物引用不存在的 proxy，mihomo 整份拒载。
func TestEngine_PrunesInvalidRegexMemberOfDroppedNode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.yaml")
	yaml := `proxies:
  - name: "bad[v6"
    type: snell
    server: 203.0.113.10
    port: 8893
    psk: psk123456
    version: 6
    udp: true
  - name: snell-v4
    type: snell
    server: 203.0.113.11
    port: 8893
    psk: psk123456
    version: 4
    udp: true
`
	if err := os.WriteFile(src, []byte(yaml), 0o600); err != nil {
		t.Fatalf("写夹具: %v", err)
	}
	e := newEngine(t)
	res, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Files:  []string{src},
		Raw:    map[string][]string{},
		Groups: []render.Group{{Name: "G", Type: "select", Proxies: []string{"bad[v6", "snell-v4"}}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(string(res.Body), "bad[v6") {
		t.Error("产物仍引用被裁节点的非法正则字面量")
	}
	if !strings.Contains(string(res.Body), "snell-v4") {
		t.Error("产物缺少保留节点 snell-v4")
	}
}

// TestKernelCompatibleNodes_EmptyAndUnnamed 覆盖空列表、无名字节点与目标判定。
func TestKernelCompatibleNodes_EmptyAndUnnamed(t *testing.T) {
	if kept, dropped, warns := kernelCompatibleNodes(nil, "clash.meta"); !kept.IsEmpty() || dropped != nil || warns != nil {
		t.Fatalf("空列表应原样返回: %v %v %v", kept, dropped, warns)
	}
	nodes := model.NewNodeList([]map[string]any{{
		"type": "snell", "server": "203.0.113.10", "port": "8893", "psk": "psk123456", "version": 6,
	}}, "test")
	kept, dropped, warns := kernelCompatibleNodes(nodes, "clash.meta")
	if !kept.IsEmpty() || len(dropped) != 0 || len(warns) != 1 {
		t.Fatalf("无名节点: kept=%d dropped=%v warns=%v", kept.Len(), dropped, warns)
	}
}

// TestPruneDroppedMembers 直测分组字面量清理与 DIRECT 兜底。
func TestPruneDroppedMembers(t *testing.T) {
	groups := []render.Group{
		{Name: "部分命中", Proxies: []string{"keep", "drop"}},
		{Name: "全部命中", Proxies: []string{"drop"}},
		{Name: "空成员", Proxies: nil},
	}
	if same := pruneDroppedMembers(groups, nil); len(same) != len(groups) || len(same[0].Proxies) != 2 {
		t.Fatalf("dropped 为空时应原样返回: %+v", same)
	}
	got := pruneDroppedMembers(groups, map[string]bool{"drop": true})
	if len(got[0].Proxies) != 1 || got[0].Proxies[0] != "keep" {
		t.Fatalf("部分命中清理错误: %v", got[0].Proxies)
	}
	if len(got[1].Proxies) != 1 || got[1].Proxies[0] != "DIRECT" {
		t.Fatalf("全部命中应兜底 DIRECT: %v", got[1].Proxies)
	}
	if len(got[2].Proxies) != 0 {
		t.Fatalf("原本空成员不应被改成 DIRECT: %v", got[2].Proxies)
	}
	// 不修改入参。
	if len(groups[0].Proxies) != 2 || groups[1].Proxies[0] != "drop" {
		t.Fatalf("pruneDroppedMembers 修改了入参: %+v", groups)
	}
}

// 语义，但错误里要带上被拒节点与原因，避免只看到"没有可用节点"。
func TestEngine_AllNodesRejectedIsNoNodes(t *testing.T) {
	e := newEngine(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src.yaml")
	onlyV6 := `proxies:
  - name: snell-v6-only
    type: snell
    server: 203.0.113.10
    port: 8893
    psk: psk123456
    version: 6
    udp: true
`
	if err := os.WriteFile(src, []byte(onlyV6), 0o600); err != nil {
		t.Fatalf("写夹具: %v", err)
	}
	_, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Files:  []string{src},
		Raw:    map[string][]string{},
	})
	if !errors.Is(err, ErrNoNodes) {
		t.Fatalf("err = %v，want ErrNoNodes", err)
	}
	if !strings.Contains(err.Error(), "snell version error: 6") {
		t.Errorf("错误未包含内核拒绝原因: %v", err)
	}
}
