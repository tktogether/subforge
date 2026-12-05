package transform

import (
	"testing"

	"github.com/tktogether/subforge/internal/model"
)

// TestPrefixStyles 覆盖默认括号、dash、space、custom 与幂等。
func TestPrefixStyles(t *testing.T) {
	nodes := model.NewNodeList([]map[string]any{
		{"name": "HK-01", "type": "ss"},
		{"name": "JP-01", "type": "ss"},
	}, "机场A")

	p, err := NewPrefix("", "")
	if err != nil {
		t.Fatalf("NewPrefix: %v", err)
	}
	out, err := p.Apply(nodes)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if out[0].Name != "[机场A] HK-01" || out[1].Name != "[机场A] JP-01" {
		t.Fatalf("bracket 前缀不符: %q / %q", out[0].Name, out[1].Name)
	}

	p, _ = NewPrefix("dash", "")
	out, _ = p.Apply(nodes)
	if out[0].Name != "机场A-HK-01" {
		t.Fatalf("dash 前缀不符: %q", out[0].Name)
	}

	p, _ = NewPrefix("space", "")
	out, _ = p.Apply(nodes)
	if out[0].Name != "机场A HK-01" {
		t.Fatalf("space 前缀不符: %q", out[0].Name)
	}

	p, _ = NewPrefix("custom", "${source}｜")
	out, _ = p.Apply(nodes)
	if out[0].Name != "机场A｜HK-01" {
		t.Fatalf("custom 前缀不符: %q", out[0].Name)
	}

	// 已有同样前缀不重复添加。
	defaultPrefix, _ := NewPrefix("", "")
	once, _ := defaultPrefix.Apply(nodes)
	again, _ := defaultPrefix.Apply(once)
	if again[0].Name != "[机场A] HK-01" {
		t.Fatalf("重复应用不应叠加: %q", again[0].Name)
	}
}

// TestPrefixSourceAndLiteral 覆盖空来源、自建临时文件来源与字面前缀。
func TestPrefixSourceAndLiteral(t *testing.T) {
	p, _ := NewPrefix("", "")
	empty, _ := p.Apply(model.NewNodeList([]map[string]any{{"name": "N", "type": "ss"}}, ""))
	if empty[0].Name != "N" {
		t.Fatalf("空来源不应加前缀: %q", empty[0].Name)
	}

	self, _ := p.Apply(model.NewNodeList([]map[string]any{{"name": "N", "type": "ss"}}, "自建节点"))
	if self[0].Name != "[自建节点] N" {
		t.Fatalf("自建来源不符: %q", self[0].Name)
	}
	// 转换层不再硬编码自建临时文件名；来源是什么就按什么加。
	file, _ := p.Apply(model.NewNodeList([]map[string]any{{"name": "N", "type": "ss"}}, "self-3.txt"))
	if file[0].Name != "[self-3.txt] N" {
		t.Fatalf("普通文件来源应原样使用: %q", file[0].Name)
	}

	literal, _ := NewPrefix("custom", "[固定] ")
	out, _ := literal.Apply(model.NewNodeList([]map[string]any{{"name": "N", "type": "ss"}}, ""))
	if out[0].Name != "[固定] N" {
		t.Fatalf("字面前缀不应依赖来源: %q", out[0].Name)
	}

	// 含 ${source} 的模板在空来源下整条跳过，避免输出 "-N" 这类残片。
	placeholder, _ := NewPrefix("custom", "${source}-")
	out, _ = placeholder.Apply(model.NewNodeList([]map[string]any{{"name": "N", "type": "ss"}}, ""))
	if out[0].Name != "N" {
		t.Fatalf("含来源占位的模板在空来源下应跳过: %q", out[0].Name)
	}

	// 空节点名不应被改造成只有前缀。
	out, _ = p.Apply(model.NewNodeList([]map[string]any{{"name": "", "type": "ss"}}, "机场A"))
	if out[0].Name != "" {
		t.Fatalf("空节点名不应加前缀: %q", out[0].Name)
	}
}

// TestPrefixInvalid 覆盖非法 style 与 custom 缺模板。
func TestPrefixInvalid(t *testing.T) {
	if _, err := NewPrefix("bad", ""); err == nil {
		t.Fatal("非法 style 应报错")
	}
	if _, err := NewPrefix("custom", "  "); err == nil {
		t.Fatal("custom 缺模板应报错")
	}
}
