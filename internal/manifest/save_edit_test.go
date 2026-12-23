package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func strPtr(s string) *string { return &s }

const editFixtureYAML = `# 顶层注释
sources:
  # base 来源注释
  - name: base # 名称注释
    url: https://example.com/base.yaml # 地址注释
    format: clash-meta
    update_interval: 1h
    x-source-only: keep-me
    input_format: auto
    outbound_node: direct
  # other 来源注释
  - name: other
    url: https://example.com/other.yaml
    format: clash-meta
    x-other-only: keep-other
    input_format: ini
output:
  # 输出注释
  format: clash-meta
  x-output-only: keep-output
  path: ./rules
`

func TestEditSourcePreservesCommentsUnknownKeysAndOutput(t *testing.T) {
	out, err := EditSource([]byte(editFixtureYAML), "base", SourcePatch{
		Name:         strPtr("renamed"),
		URL:          strPtr("https://example.com/renamed.yaml"),
		InputFormat:  strPtr("clash"),
		OutboundNode: strPtr("7"),
	})
	if err != nil {
		t.Fatalf("EditSource: %v", err)
	}
	got := string(out)
	for _, want := range []string{
		"# 顶层注释",
		"# base 来源注释",
		"# 名称注释",
		"# 地址注释",
		"# other 来源注释",
		"# 输出注释",
		"format: clash-meta",
		"update_interval: 1h",
		"x-source-only: keep-me",
		"x-other-only: keep-other",
		"x-output-only: keep-output",
		"path: ./rules",
		"name: renamed",
		"url: https://example.com/renamed.yaml",
		"input_format: clash",
		"outbound_node:",
		"name: other",
		"url: https://example.com/other.yaml",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("输出缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "name: base") {
		t.Errorf("旧名称仍存在:\n%s", got)
	}
	if strings.Contains(got, "path: ") && strings.Contains(got, "path: /") {
		t.Errorf("output.path 不应被改写为绝对路径:\n%s", got)
	}
	var mf Manifest
	if err := yaml.Unmarshal(out, &mf); err != nil {
		t.Fatalf("反序列化修改结果: %v\n%s", err, got)
	}
	if len(mf.Sources) != 2 {
		t.Fatalf("sources 数 = %d", len(mf.Sources))
	}
	if mf.Sources[0].Name != "renamed" || mf.Sources[0].URL != "https://example.com/renamed.yaml" ||
		mf.Sources[0].InputFormat != "clash" || mf.Sources[0].OutboundNode != "7" {
		t.Fatalf("目标来源字段不符: %+v", mf.Sources[0])
	}
	if mf.Sources[1].Name != "other" || mf.Sources[1].InputFormat != "ini" {
		t.Fatalf("其它来源被改动: %+v", mf.Sources[1])
	}
	if mf.Output.Path != "./rules" || mf.Output.Format != "clash-meta" {
		t.Fatalf("output 被改动: %+v", mf.Output)
	}
}

func TestEditSourceClearsEmptyOptionalFieldsAndRenames(t *testing.T) {
	raw := `sources:
  - name: base
    url: https://example.com/base.yaml
    format: clash-meta
    input_format: auto
    outbound_node: direct
output:
  format: clash-meta
  path: ./rules
`
	out, err := EditSource([]byte(raw), "base", SourcePatch{
		Name:         strPtr("renamed"),
		URL:          strPtr("https://example.com/base2.yaml"),
		InputFormat:  strPtr(""),
		OutboundNode: strPtr(""),
	})
	if err != nil {
		t.Fatalf("EditSource: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "name: renamed") {
		t.Fatalf("未改名:\n%s", got)
	}
	if strings.Contains(got, "input_format") {
		t.Errorf("空 input_format 应删除键:\n%s", got)
	}
	if strings.Contains(got, "outbound_node") {
		t.Errorf("空 outbound_node 应删除键:\n%s", got)
	}
	if !strings.Contains(got, "format: clash-meta") || !strings.Contains(got, "path: ./rules") {
		t.Errorf("未知字段或 output 丢失:\n%s", got)
	}
	if err := yaml.Unmarshal(out, new(Manifest)); err != nil {
		t.Fatalf("修改结果不合法: %v\n%s", err, got)
	}
}

func TestEditSourceValidation(t *testing.T) {
	if _, err := EditSource([]byte(editFixtureYAML), "ghost", SourcePatch{URL: strPtr("https://example.com/x.yaml")}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("未知来源应报不存在: %v", err)
	}
	if _, err := EditSource([]byte(editFixtureYAML), "base", SourcePatch{Name: strPtr("other")}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Errorf("重名应校验失败: %v", err)
	}
	if _, err := EditSource([]byte(editFixtureYAML), "base", SourcePatch{URL: strPtr("  ")}); err == nil || !strings.Contains(err.Error(), "url") {
		t.Errorf("空 URL 应校验失败: %v", err)
	}
	if _, err := EditSource([]byte(editFixtureYAML), "base", SourcePatch{Name: strPtr("")}); err == nil || !strings.Contains(err.Error(), "名称") {
		t.Errorf("空名称应校验失败: %v", err)
	}
	if _, err := EditSource([]byte("sources: [\n"), "base", SourcePatch{}); err == nil {
		t.Error("坏 YAML 应返回错误")
	}
}

func TestEditSourceInternalErrorsUseSentinel(t *testing.T) {
	cases := [][]byte{
		[]byte("sources: [\n"),
		[]byte("sources: not-a-list\n"),
		[]byte("- just-a-list\n"),
	}
	for _, raw := range cases {
		_, err := EditSource(raw, "base", SourcePatch{})
		if err == nil || !errors.Is(err, ErrEditSourceInternal) {
			t.Errorf("内部解析/结构错误应命中 ErrEditSourceInternal，实际 %v", err)
		}
	}
}

func TestEditSourceDerivedNamePreservedWhenURLChanges(t *testing.T) {
	raw := `sources:
  - url: https://example.com/base.yaml
output:
  format: clash-meta
  path: ./rules
`
	out, err := EditSource([]byte(raw), "base", SourcePatch{
		Name: strPtr("base"),
		URL:  strPtr("https://example.com/new-path.yaml"),
	})
	if err != nil {
		t.Fatalf("EditSource: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "name: base") {
		t.Fatalf("URL 变更后应写入显式 name 保持源名:\n%s", got)
	}
	var mf Manifest
	if err := yaml.Unmarshal(out, &mf); err != nil {
		t.Fatalf("反序列化: %v", err)
	}
	if len(mf.Sources) != 1 || mf.Sources[0].SourceName() != "base" {
		t.Fatalf("有效源名 = %+v", mf.Sources)
	}
}

func TestSaveManifestBytesBacksUpOldBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "manifest.yaml")
	original := []byte(editFixtureYAML)
	// 先创建目录并写入原文件（备份语义针对已有文件）。
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	updated := []byte("sources:\n  - name: x\n    url: http://example.com/x.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n")
	if err := SaveManifestBytes(path, updated); err != nil {
		t.Fatalf("SaveManifestBytes: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(updated) {
		t.Fatalf("新内容不符: %s", got)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("缺少 .bak: %v", err)
	}
	if string(bak) != string(original) {
		t.Fatalf(".bak 应等于编辑前完整字节:\ngot=%q\nwant=%q", bak, original)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
}

func TestSaveManifestBytesNewFilePerm0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 POSIX 权限位")
	}
	path := filepath.Join(t.TempDir(), "deep", "manifest.yaml")
	if err := SaveManifestBytes(path, []byte("sources:\n  - name: a\n    url: u\noutput:\n  path: ./rules\n")); err != nil {
		t.Fatalf("SaveManifestBytes: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("新清单权限 = %o, want 600", perm)
	}
}

func TestSaveManifestBytesTightensExistingPermTo0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 POSIX 权限位")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	original := []byte(editFixtureYAML)
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	updated := []byte("sources:\n  - name: x\n    url: http://example.com/x.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n")
	if err := SaveManifestBytes(path, updated); err != nil {
		t.Fatalf("SaveManifestBytes: %v", err)
	}
	for _, p := range []string{path, path + ".bak"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s 权限 = %o, want 600", p, perm)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(updated) {
		t.Fatalf("新内容不符: %s", got)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if string(bak) != string(original) {
		t.Fatalf(".bak 应等于编辑前完整字节:\ngot=%q\nwant=%q", bak, original)
	}
}
