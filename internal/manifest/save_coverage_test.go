package manifest

import (
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEditSourceInputEdges(t *testing.T) {
	raw := []byte(editFixtureYAML)
	if _, err := EditSource(raw, "  ", SourcePatch{}); err == nil || !strings.Contains(err.Error(), "名称") {
		t.Errorf("空 oldName 应报错: %v", err)
	}
	if _, err := EditSource(raw, "base", SourcePatch{Name: strPtr("   ")}); err == nil || !strings.Contains(err.Error(), "名称") {
		t.Errorf("空白新名称应报错: %v", err)
	}
	if _, err := EditSource(raw, "base", SourcePatch{URL: strPtr("   ")}); err == nil || !strings.Contains(err.Error(), "url") {
		t.Errorf("空白 URL 应报错: %v", err)
	}
}

func TestEditSourceMissingSourcesAndNonMappingItem(t *testing.T) {
	if _, err := EditSource([]byte("output:\n  format: clash-meta\n  path: ./rules\n"), "base", SourcePatch{}); err == nil {
		t.Fatal("缺少 sources 应报错")
	}
	raw := "sources:\n  - plain-string\n  - name: base\n    url: https://example.com/base.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	_, err := EditSource([]byte(raw), "base", SourcePatch{URL: strPtr("https://example.com/new.yaml")})
	if err == nil || !errors.Is(err, ErrEditSourceInternal) {
		t.Fatalf("非映射 source 项应触发内部校验错误，实际 %v", err)
	}
}

func TestEditSourceLiteralURLStyleReset(t *testing.T) {
	raw := "sources:\n  - name: base\n    url: |\n      https://example.com/base.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	out, err := EditSource([]byte(raw), "base", SourcePatch{URL: strPtr("https://example.com/new.yaml")})
	if err != nil {
		t.Fatalf("EditSource: %v", err)
	}
	if !strings.Contains(string(out), "url: https://example.com/new.yaml") {
		t.Fatalf("url 未更新或保留块样式:\n%s", out)
	}
}

func TestClearMissingOptionalKeysIsNoop(t *testing.T) {
	raw := "sources:\n  - name: base\n    url: https://example.com/base.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	out, err := EditSource([]byte(raw), "base", SourcePatch{
		InputFormat:  strPtr(""),
		OutboundNode: strPtr(""),
	})
	if err != nil {
		t.Fatalf("清空不存在的可选键应成功: %v", err)
	}
	if strings.Contains(string(out), "input_format") || strings.Contains(string(out), "outbound_node") {
		t.Fatalf("不应写出空可选键:\n%s", out)
	}
}

func TestManifestNodeHelpersCoverage(t *testing.T) {
	if mappingKeyIndex(nil, "x") != -1 {
		t.Fatal("nil 映射应返回 -1")
	}
	if mappingKeyIndex(&yaml.Node{Kind: yaml.ScalarNode}, "x") != -1 {
		t.Fatal("非映射节点应返回 -1")
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "list"},
		{Kind: yaml.SequenceNode},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "same"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "keep"},
	}}
	if _, ok := mappingScalar(m, "list"); ok {
		t.Fatal("非标量值不应被读取为标量")
	}
	setMappingScalar(m, "list", "replaced")
	if v, _ := mappingScalar(m, "list"); v != "replaced" {
		t.Fatalf("非标量值应被替换为标量，got %q", v)
	}
	setMappingScalar(m, "same", "keep")
	if v, _ := mappingScalar(m, "same"); v != "keep" {
		t.Fatalf("同值设置不应改变值，got %q", v)
	}
	deleteMappingKey(m, "absent")
}
