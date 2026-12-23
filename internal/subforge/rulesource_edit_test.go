package subforge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tktogether/subforge/internal/manifest"
	"github.com/tktogether/subforge/internal/subcfg"
)

const editTestManifestYAML = `# 清单注释
sources:
  # base 来源注释
  - name: base
    url: https://example.com/base.yaml
    format: clash-meta
    update_interval: 1h
    x-source-only: keep-me
  # other 来源注释
  - name: other
    url: https://example.com/other.yaml
    format: clash-meta
    input_format: clash
output:
  # 输出注释
  format: clash-meta
  path: ./rules
`

type editTestFixture struct {
	m       *Manager
	dir     string
	path    string
	out     string
	version string
	other   string
	profile *Profile
	raw     []byte
}

func setupEditTestFixture(t *testing.T, withProfile bool) *editTestFixture {
	t.Helper()
	m := newTestManager(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	out := filepath.Join(dir, "rules")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatalf("SetRuleManifestPath: %v", err)
	}
	raw := []byte(editTestManifestYAML)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("写入清单: %v", err)
	}
	version := "base-20260101-000000.000000000.yaml"
	other := "other-20260101-000000.000000000.yaml"
	for _, name := range []string{version, other} {
		if err := os.WriteFile(filepath.Join(out, name), []byte("rules: []\n"), 0o644); err != nil {
			t.Fatalf("写版本文件 %s: %v", name, err)
		}
	}
	pointer := `{"base":"` + version + `","other":"` + other + `"}`
	if err := os.WriteFile(filepath.Join(out, ".current-versions.json"), []byte(pointer), 0o644); err != nil {
		t.Fatalf("写指针: %v", err)
	}
	f := &editTestFixture{m: m, dir: dir, path: path, out: out, version: version, other: other, raw: raw}
	if withProfile {
		p, err := m.AddProfile(ctx, "方案", "", "", "", true, 0)
		if err != nil {
			t.Fatalf("AddProfile: %v", err)
		}
		if err := m.SetProfileRuleSources(ctx, p.ID, []string{"base", "other"}); err != nil {
			t.Fatalf("SetProfileRuleSources: %v", err)
		}
		cfg := subcfg.DefaultFinalGroupConfig()
		cfg.Enabled = true
		cfg.Overrides = map[string][]string{
			"rule:base":  {"出口"},
			"group:self": {"自建"},
		}
		if err := m.SetProfileFinalGroup(ctx, p.ID, cfg); err != nil {
			t.Fatalf("SetProfileFinalGroup: %v", err)
		}
		f.profile = p
	}
	return f
}

func (f *editTestFixture) readManifest(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatalf("读清单: %v", err)
	}
	return string(b)
}

func TestEditRuleSourceFieldsOnly(t *testing.T) {
	f := setupEditTestFixture(t, true)
	ctx := t.Context()
	path, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name:         " base ",
		URL:          " https://example.com/base-v2.yaml ",
		InputFormat:  " INI ",
		OutboundNode: " direct ",
	})
	if err != nil {
		t.Fatalf("EditRuleSource: %v", err)
	}
	if path != f.path {
		t.Fatalf("返回清单路径 = %q, want %q", path, f.path)
	}
	got := f.readManifest(t)
	for _, want := range []string{
		"# 清单注释",
		"# base 来源注释",
		"format: clash-meta",
		"update_interval: 1h",
		"x-source-only: keep-me",
		"name: base",
		"url: https://example.com/base-v2.yaml",
		"input_format: ini",
		"outbound_node: direct",
		"name: other",
		"url: https://example.com/other.yaml",
		"path: ./rules",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("清单缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "https://example.com/base.yaml") {
		t.Errorf("旧地址应被替换:\n%s", got)
	}
	bak, err := os.ReadFile(f.path + ".bak")
	if err != nil {
		t.Fatalf("缺少 .bak: %v", err)
	}
	if string(bak) != string(f.raw) {
		t.Fatalf(".bak 应等于编辑前完整字节:\ngot=%q\nwant=%q", bak, f.raw)
	}
	// 无改名：版本文件、指针与方案绑定均不迁移。
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Fatalf("版本文件不应迁移: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.out, "base-v2-20260101-000000.000000000.yaml")); !os.IsNotExist(err) {
		t.Fatalf("不应生成新名称的版本文件: %v", err)
	}
	cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatalf("读指针: %v", err)
	}
	if !strings.Contains(string(cur), `"base":"`+f.version+`"`) {
		t.Fatalf("指针不应变化: %s", cur)
	}
	profiles, err := f.m.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	gotProfile := profiles[0]
	if len(gotProfile.RuleSources) != 2 || gotProfile.RuleSources[0] != "base" || gotProfile.RuleSources[1] != "other" {
		t.Fatalf("方案绑定不应变化: %v", gotProfile.RuleSources)
	}
	if _, ok := gotProfile.FinalGroup.Overrides["rule:base"]; !ok {
		t.Fatalf("覆盖键不应变化: %v", gotProfile.FinalGroup.Overrides)
	}

	sources, err := f.m.ListRuleSources(ctx)
	if err != nil {
		t.Fatalf("ListRuleSources: %v", err)
	}
	var base *RuleSourceStatus
	for i := range sources {
		if sources[i].Name == "base" {
			base = &sources[i]
		}
	}
	if base == nil {
		t.Fatalf("列表缺少 base: %+v", sources)
	}
	if base.InputFormat != "ini" || base.OutboundNode != "direct" || base.URL != "https://example.com/base-v2.yaml" {
		t.Fatalf("列表字段不符: %+v", base)
	}
}

func TestEditRuleSourceRenameAndFieldsMigrates(t *testing.T) {
	f := setupEditTestFixture(t, true)
	ctx := t.Context()
	if _, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name:         "base",
		NewName:      " renamed ",
		URL:          " https://example.com/renamed.yaml ",
		InputFormat:  "Clash",
		OutboundNode: "direct",
	}); err != nil {
		t.Fatalf("EditRuleSource: %v", err)
	}
	got := f.readManifest(t)
	for _, want := range []string{
		"# 清单注释",
		"# base 来源注释",
		"name: renamed",
		"url: https://example.com/renamed.yaml",
		"input_format: clash",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("清单缺少 %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "outbound_node: direct") {
		t.Errorf("outbound_node 未写入:\n%s", got)
	}
	if !strings.Contains(got, "update_interval: 1h") || !strings.Contains(got, "path: ./rules") || !strings.Contains(got, "x-source-only: keep-me") {
		t.Errorf("未知字段或相对 output.path 丢失:\n%s", got)
	}
	if !strings.Contains(got, "name: other") || !strings.Contains(got, "url: https://example.com/other.yaml") {
		t.Errorf("其它来源被改动:\n%s", got)
	}
	bak, err := os.ReadFile(f.path + ".bak")
	if err != nil {
		t.Fatalf("缺少 .bak: %v", err)
	}
	if string(bak) != string(f.raw) {
		t.Fatalf(".bak 应等于编辑前完整字节:\ngot=%q\nwant=%q", bak, f.raw)
	}

	newVersion := "renamed-20260101-000000.000000000.yaml"
	if _, err := os.Stat(filepath.Join(f.out, newVersion)); err != nil {
		t.Fatalf("新版本文件不存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.version)); !os.IsNotExist(err) {
		t.Fatalf("旧版本文件仍存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.other)); err != nil {
		t.Fatalf("其它源版本文件被误迁移: %v", err)
	}
	cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatalf("读指针: %v", err)
	}
	var curMap map[string]string
	if err := json.Unmarshal(cur, &curMap); err != nil {
		t.Fatalf("解析指针: %v (%s)", err, cur)
	}
	if curMap["renamed"] != newVersion {
		t.Fatalf("指针迁移不符: %v", curMap)
	}
	if _, ok := curMap["base"]; ok {
		t.Fatalf("旧指针对键仍存在: %v", curMap)
	}
	if curMap["other"] != f.other {
		t.Fatalf("其它源指针被误改: %v", curMap)
	}
	profiles, err := f.m.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	gotProfile := profiles[0]
	if len(gotProfile.RuleSources) != 2 || gotProfile.RuleSources[0] != "renamed" || gotProfile.RuleSources[1] != "other" {
		t.Fatalf("方案绑定未迁移: %v", gotProfile.RuleSources)
	}
	if overrides := gotProfile.FinalGroup.Overrides; len(overrides["rule:renamed"]) != 1 || overrides["rule:renamed"][0] != "出口" {
		t.Fatalf("最终组覆盖键未迁移: %v", overrides)
	}
	if _, ok := gotProfile.FinalGroup.Overrides["rule:base"]; ok {
		t.Fatalf("旧覆盖键仍存在: %v", gotProfile.FinalGroup.Overrides)
	}
	if got := gotProfile.FinalGroup.Overrides["group:self"]; len(got) != 1 || got[0] != "自建" {
		t.Fatalf("其它覆盖键被误改: %v", gotProfile.FinalGroup.Overrides)
	}
}

func TestRenameRuleSourcePreservesUnknownFieldsAndComments(t *testing.T) {
	f := setupEditTestFixture(t, false)
	if _, err := f.m.RenameRuleSource(t.Context(), "base", "renamed"); err != nil {
		t.Fatalf("RenameRuleSource: %v", err)
	}
	got := f.readManifest(t)
	for _, want := range []string{
		"# 清单注释",
		"name: renamed",
		"update_interval: 1h",
		"path: ./rules",
		"name: other",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("改名后清单缺少 %q:\n%s", want, got)
		}
	}
	bak, err := os.ReadFile(f.path + ".bak")
	if err != nil {
		t.Fatalf("缺少 .bak: %v", err)
	}
	if string(bak) != string(f.raw) {
		t.Fatalf(".bak 应等于编辑前完整字节:\ngot=%q\nwant=%q", bak, f.raw)
	}
}

func TestEditRuleSourceValidationFailures(t *testing.T) {
	cases := []struct {
		name  string
		build func(f *editTestFixture) RuleSourceEdit
		want  string
	}{
		{
			name: "empty name",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "  ", URL: "https://example.com/x.yaml"}
			},
			want: "名称",
		},
		{
			name: "empty url",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", URL: "  "}
			},
			want: "url",
		},
		{
			name: "missing source",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "ghost", URL: "https://example.com/x.yaml"}
			},
			want: "不存在",
		},
		{
			name: "duplicate name",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", NewName: "other", URL: "https://example.com/x.yaml"}
			},
			want: "已存在",
		},
		{
			name: "invalid new name",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", NewName: "bad/name", URL: "https://example.com/x.yaml"}
			},
			want: "不能包含",
		},
		{
			name: "reserved prefix lower",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", NewName: "airport-x", URL: "https://example.com/x.yaml"}
			},
			want: "airport-",
		},
		{
			name: "reserved prefix upper",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", NewName: "Airport-X", URL: "https://example.com/x.yaml"}
			},
			want: "airport-",
		},
		{
			name: "case only rename",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", NewName: "Base", URL: "https://example.com/x.yaml"}
			},
			want: "大小写",
		},
		{
			name: "invalid input format",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", URL: "https://example.com/x.yaml", InputFormat: "garbage"}
			},
			want: "输入格式",
		},
		{
			name: "invalid outbound syntax",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", URL: "https://example.com/x.yaml", OutboundNode: "not-a-node"}
			},
			want: "出网节点",
		},
		{
			name: "missing self node",
			build: func(f *editTestFixture) RuleSourceEdit {
				return RuleSourceEdit{Name: "base", URL: "https://example.com/x.yaml", OutboundNode: "99999"}
			},
			want: "自建节点 99999 不存在",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setupEditTestFixture(t, true)
			before := f.readManifest(t)
			_, err := f.m.EditRuleSource(t.Context(), tc.build(f))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 = %v，期望包含 %q", err, tc.want)
			}
			if errors.Is(err, ErrRuleSourceRenameInternal) {
				t.Errorf("参数校验错误不应标记为内部错误: %v", err)
			}
			if got := f.readManifest(t); got != before {
				t.Errorf("校验失败不应修改清单:\n%s", got)
			}
			if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
				t.Errorf("校验失败不应改动版本文件: %v", err)
			}
			cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
			if err != nil {
				t.Fatalf("读指针: %v", err)
			}
			if !strings.Contains(string(cur), `"base"`) {
				t.Errorf("校验失败不应改动指针: %s", cur)
			}
		})
	}
}

func TestEditRuleSourceRejectsAirport(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatalf("SetRuleManifestPath: %v", err)
	}
	raw := []byte("sources:\n  - name: airport-1-hk\n    url: https://example.com/a.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.EditRuleSource(ctx, RuleSourceEdit{Name: "airport-1-hk", URL: "https://example.com/b.yaml"})
	if err == nil || !strings.Contains(err.Error(), "机场") {
		t.Fatalf("机场规则源编辑应被拒绝: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(raw) {
		t.Fatalf("机场源被修改:\n%s", got)
	}
}

func TestRenameRuleSourceRejectsCaseOnlyAndReservedPrefix(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	if _, err := f.m.RenameRuleSource(ctx, "base", "Base"); err == nil || !strings.Contains(err.Error(), "大小写") {
		t.Fatalf("仅大小写改名应被拒绝，实际 %v", err)
	}
	if _, err := f.m.RenameRuleSource(ctx, "base", "Airport-2"); err == nil || !strings.Contains(err.Error(), "airport-") {
		t.Fatalf("保留前缀应被拒绝，实际 %v", err)
	}
	if got := f.readManifest(t); got != string(f.raw) {
		t.Fatalf("被拒绝的改名修改了清单:\n%s", got)
	}
}

func TestEditRuleSourceSameNameDoesNotMigrate(t *testing.T) {
	f := setupEditTestFixture(t, true)
	ctx := t.Context()
	if _, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", URL: "https://example.com/base-omitted.yaml", InputFormat: "auto",
	}); err != nil {
		t.Fatalf("省略 new_name 编辑失败: %v", err)
	}
	if got := f.readManifest(t); !strings.Contains(got, "name: base") || !strings.Contains(got, "url: https://example.com/base-omitted.yaml") {
		t.Fatalf("省略 new_name 应保留原名并更新地址:\n%s", got)
	}
	if _, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", NewName: "base", URL: "https://example.com/base-same.yaml", InputFormat: "yaml",
	}); err != nil {
		t.Fatalf("同名编辑失败: %v", err)
	}
	if got := f.readManifest(t); !strings.Contains(got, "name: base") || !strings.Contains(got, "input_format: yaml") {
		t.Fatalf("同名编辑字段未更新:\n%s", got)
	}
	// 无改名：版本文件、指针与方案绑定均保持不变。
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Errorf("版本文件不应迁移: %v", err)
	}
	cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantCur := `{"base":"` + f.version + `","other":"` + f.other + `"}`
	if string(cur) != wantCur {
		t.Errorf("指针不应变化: got=%q want=%q", cur, wantCur)
	}
	profiles, _ := f.m.ListProfiles(ctx)
	gotProfile := profiles[0]
	if len(gotProfile.RuleSources) != 2 || gotProfile.RuleSources[0] != "base" || gotProfile.RuleSources[1] != "other" {
		t.Errorf("方案绑定不应变化: %v", gotProfile.RuleSources)
	}
	if _, ok := gotProfile.FinalGroup.Overrides["rule:base"]; !ok {
		t.Errorf("覆盖键不应变化: %v", gotProfile.FinalGroup.Overrides)
	}
}

func TestEditRuleSourceEmptyFieldSemantics(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	raw := "sources:\n  - name: base\n    url: https://example.com/base.yaml\n    input_format: ini\n    outbound_node: direct\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", URL: "https://example.com/base2.yaml", InputFormat: "", OutboundNode: "",
	}); err != nil {
		t.Fatalf("EditRuleSource: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "input_format") {
		t.Errorf("空 input_format 应删除键:\n%s", got)
	}
	if strings.Contains(string(got), "outbound_node") {
		t.Errorf("空 outbound_node 应删除键:\n%s", got)
	}
	if !strings.Contains(string(got), "name: base") || !strings.Contains(string(got), "url: https://example.com/base2.yaml") {
		t.Errorf("名称/地址不应被清空:\n%s", got)
	}
}

func TestEditRuleSourceInputFormatNormalizationAndAdd(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	raw := "sources:\n  - name: base\n    url: https://example.com/base.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ in, want string }{
		{" INI ", "ini"},
		{"Clash", "clash"},
		{"YAML", "yaml"},
		{" auto ", "auto"},
		{"", ""},
	} {
		if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
			Name: "base", URL: "https://example.com/base.yaml", InputFormat: tc.in,
		}); err != nil {
			t.Fatalf("EditRuleSource(input_format=%q): %v", tc.in, err)
		}
		mf, err := manifest.LoadManifestRaw(path)
		if err != nil {
			t.Fatalf("LoadManifestRaw: %v", err)
		}
		if len(mf.Sources) != 1 || mf.Sources[0].InputFormat != tc.want {
			t.Fatalf("input_format %q 规范化为 %q，期望 %q", tc.in, mf.Sources[0].InputFormat, tc.want)
		}
	}
	before, _ := os.ReadFile(path)
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", URL: "https://example.com/base.yaml", InputFormat: "bad-format",
	}); err == nil || !strings.Contains(err.Error(), "输入格式") {
		t.Fatalf("非法 input_format 应被拒绝，实际 %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("非法 input_format 修改了清单:\n%s", after)
	}

	// AddRuleSource 使用同一归一化与校验规则。
	if _, _, err := m.AddRuleSource(ctx, manifest.Source{Name: "added", URL: "https://example.com/added.yaml", InputFormat: " INI "}); err != nil {
		t.Fatalf("AddRuleSource: %v", err)
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	var added *manifest.Source
	for i := range mf.Sources {
		if mf.Sources[i].SourceName() == "added" {
			added = &mf.Sources[i]
		}
	}
	if added == nil || added.InputFormat != "ini" {
		t.Fatalf("AddRuleSource input_format 未规范化: %+v", mf.Sources)
	}
	if _, _, err := m.AddRuleSource(ctx, manifest.Source{Name: "bad", URL: "https://example.com/bad.yaml", InputFormat: "bogus"}); err == nil || !strings.Contains(err.Error(), "输入格式") {
		t.Fatalf("AddRuleSource 非法 input_format 应被拒绝，实际 %v", err)
	}
}

func TestEditRuleSourceSelfNodeOutbound(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	node, err := f.m.AddSelfNode(ctx, "socks5://127.0.0.1:1080", "节点A", true, 0)
	if err != nil {
		t.Fatalf("AddSelfNode: %v", err)
	}
	if _, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", URL: "https://example.com/base.yaml", OutboundNode: fmt.Sprintf(" %d ", node.ID),
	}); err != nil {
		t.Fatalf("EditRuleSource(self node): %v", err)
	}
	mf, err := manifest.LoadManifestRaw(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Sources) != 2 || mf.Sources[0].OutboundNode != fmt.Sprint(node.ID) {
		t.Fatalf("outbound_node 未按 ID 归一化写入: %+v", mf.Sources)
	}
}

func TestEditRuleSourceRollsBackOnBindingFailure(t *testing.T) {
	f := setupEditTestFixture(t, true)
	ctx := t.Context()
	if _, err := f.m.DB().Raw().ExecContext(ctx,
		`CREATE TRIGGER block_profile_update BEFORE UPDATE ON profiles BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatalf("创建触发器: %v", err)
	}
	_, err := f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name:         "base",
		NewName:      "renamed",
		URL:          "https://example.com/renamed.yaml",
		InputFormat:  "ini",
		OutboundNode: "direct",
	})
	if err == nil || !errors.Is(err, ErrRuleSourceRenameInternal) {
		t.Fatalf("绑定写入失败应返回内部错误，实际 %v", err)
	}
	if got := f.readManifest(t); got != string(f.raw) {
		t.Fatalf("清单未恢复:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Errorf("版本文件未恢复: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.out, "renamed-20260101-000000.000000000.yaml")); !os.IsNotExist(err) {
		t.Errorf("改名后的版本文件仍存在: %v", err)
	}
	cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var curMap map[string]string
	if err := json.Unmarshal(cur, &curMap); err != nil {
		t.Fatalf("解析指针: %v (%s)", err, cur)
	}
	if curMap["base"] != f.version {
		t.Errorf("指针未恢复: %v", curMap)
	}
	if _, ok := curMap["renamed"]; ok {
		t.Errorf("出现改名后的指针键: %v", curMap)
	}
	profiles, err := f.m.ListProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotProfile := profiles[0]
	if len(gotProfile.RuleSources) != 2 || gotProfile.RuleSources[0] != "base" {
		t.Errorf("方案绑定被部分迁移: %v", gotProfile.RuleSources)
	}
	if _, ok := gotProfile.FinalGroup.Overrides["rule:base"]; !ok {
		t.Errorf("覆盖键未恢复: %v", gotProfile.FinalGroup.Overrides)
	}
	if got, err := os.ReadFile(f.path + ".bak"); err != nil {
		t.Fatalf("读 .bak: %v", err)
	} else if string(got) != string(f.raw) {
		t.Errorf(".bak 不应被失败中间态覆写:\n%s", got)
	}
}

func TestRemoveRuleSourceCleansCurrentVersionPointer(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	if _, err := f.m.RemoveRuleSource(ctx, "base"); err != nil {
		t.Fatalf("RemoveRuleSource: %v", err)
	}
	cur, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var curMap map[string]string
	if err := json.Unmarshal(cur, &curMap); err != nil {
		t.Fatalf("解析指针: %v (%s)", err, cur)
	}
	if _, ok := curMap["base"]; ok {
		t.Errorf("删除后指针仍含 base: %v", curMap)
	}
	if curMap["other"] != f.other {
		t.Errorf("其它源指针被误删: %v", curMap)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Errorf("删除不应删除版本文件: %v", err)
	}
	if got := f.readManifest(t); strings.Contains(got, "name: base") || !strings.Contains(got, "name: other") {
		t.Errorf("清单删除结果不符:\n%s", got)
	}
}

func TestRemoveRuleSourceIgnoresPointerCleanupFailure(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	if err := os.WriteFile(filepath.Join(f.out, ".current-versions.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.RemoveRuleSource(ctx, "base"); err != nil {
		t.Fatalf("指针清理失败不应阻断删除: %v", err)
	}
	if got := f.readManifest(t); strings.Contains(got, "name: base") {
		t.Errorf("清单未删除 base:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Errorf("删除不应删除版本文件: %v", err)
	}
}

func TestConcurrentRuleSourceEditsDoNotLoseUpdates(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	const count = 6
	var b strings.Builder
	b.WriteString("sources:\n")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "  - name: s%d\n    url: https://example.com/s%d-0.yaml\n", i, i)
	}
	b.WriteString("output:\n  format: clash-meta\n  path: ./rules\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	const rounds = 5
	for round := 1; round <= rounds; round++ {
		var wg sync.WaitGroup
		errs := make(chan error, count)
		for i := 0; i < count; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				format := "ini"
				if i%2 == 1 {
					format = "clash"
				}
				_, err := m.EditRuleSource(ctx, RuleSourceEdit{
					Name:        fmt.Sprintf("s%d", i),
					URL:         fmt.Sprintf("https://example.com/s%d-%d.yaml", i, round),
					InputFormat: format,
				})
				if err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("第 %d 轮并发编辑失败: %v", round, err)
		}
		mf, err := manifest.LoadManifestRaw(path)
		if err != nil {
			t.Fatalf("LoadManifestRaw: %v", err)
		}
		if len(mf.Sources) != count {
			t.Fatalf("第 %d 轮后源数 = %d, want %d: %+v", round, len(mf.Sources), count, mf.Sources)
		}
		for i := 0; i < count; i++ {
			wantURL := fmt.Sprintf("https://example.com/s%d-%d.yaml", i, round)
			if mf.Sources[i].Name != fmt.Sprintf("s%d", i) || mf.Sources[i].URL != wantURL {
				t.Fatalf("第 %d 轮并发编辑丢失修改: source=%+v want url=%s", round, mf.Sources[i], wantURL)
			}
		}
	}

	// 并发「新增来源」与多个来源编辑，两项修改都必须保留。
	var wg sync.WaitGroup
	errs := make(chan error, count+1)
	for i := 0; i < count; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
				Name: fmt.Sprintf("s%d", i), URL: fmt.Sprintf("https://example.com/s%d-final.yaml", i),
				InputFormat: "auto",
			}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, _, err := m.AddRuleSource(ctx, manifest.Source{Name: "added", URL: "https://example.com/added.yaml"}); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发新增/编辑失败: %v", err)
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]manifest.Source{}
	for _, s := range mf.Sources {
		byName[s.SourceName()] = s
	}
	if _, ok := byName["added"]; !ok {
		t.Fatalf("并发新增的来源丢失: %+v", mf.Sources)
	}
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("s%d", i)
		wantURL := fmt.Sprintf("https://example.com/s%d-final.yaml", i)
		if byName[name].URL != wantURL {
			t.Fatalf("并发编辑 %s 丢失修改: got %q want %q", name, byName[name].URL, wantURL)
		}
	}

	// 跨操作并发：编辑 s0 与改名 added 同时执行，两项修改都必须保留。
	var wgCross sync.WaitGroup
	crossErrs := make(chan error, 2)
	wgCross.Add(2)
	go func() {
		defer wgCross.Done()
		if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
			Name: "s0", URL: "https://example.com/s0-cross.yaml", InputFormat: "ini",
		}); err != nil {
			crossErrs <- err
		}
	}()
	go func() {
		defer wgCross.Done()
		if _, err := m.RenameRuleSource(ctx, "added", "added-renamed"); err != nil {
			crossErrs <- err
		}
	}()
	wgCross.Wait()
	close(crossErrs)
	for err := range crossErrs {
		t.Fatalf("并发编辑/改名失败: %v", err)
	}
	mf, err = manifest.LoadManifestRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	byName = map[string]manifest.Source{}
	for _, s := range mf.Sources {
		byName[s.SourceName()] = s
	}
	if byName["s0"].URL != "https://example.com/s0-cross.yaml" {
		t.Fatalf("并发编辑 s0 丢失修改: %+v", byName["s0"])
	}
	if _, ok := byName["added-renamed"]; !ok {
		t.Fatalf("并发改名丢失: %+v", mf.Sources)
	}
	if _, ok := byName["added"]; ok {
		t.Fatalf("改名后的旧源名仍存在: %+v", mf.Sources)
	}
}

func TestEnsureRuleManifestNewFilePerm0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 POSIX 权限位")
	}
	m := newTestManager(t)
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := m.SetRuleManifestPath(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if _, created, err := m.EnsureRuleManifest(t.Context(), false); err != nil || !created {
		t.Fatalf("EnsureRuleManifest: created=%v err=%v", created, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("新清单权限 = %o, want 600", perm)
	}
}

func TestAddRuleSourceRejectsInvalidNames(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	cases := []struct {
		name string
		src  manifest.Source
		want string
	}{
		{"explicit airport prefix", manifest.Source{Name: "airport-1-x", URL: "https://example.com/x.yaml"}, "airport-"},
		{"explicit upper airport prefix", manifest.Source{Name: "Airport-X", URL: "https://example.com/x.yaml"}, "airport-"},
		{"derived from URL airport prefix", manifest.Source{URL: "https://example.com/airport-x.yaml"}, "airport-"},
		{"invalid chars", manifest.Source{Name: "bad/name", URL: "https://example.com/x.yaml"}, "不能包含"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := f.readManifest(t)
			_, _, err := f.m.AddRuleSource(ctx, tc.src)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 = %v，期望包含 %q", err, tc.want)
			}
			if got := f.readManifest(t); got != before {
				t.Errorf("校验失败不应修改清单:\n%s", got)
			}
		})
	}
}

func TestEditRuleSourceSelfNodeDBErrorIsInternal(t *testing.T) {
	f := setupEditTestFixture(t, false)
	if err := f.m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	_, err := f.m.EditRuleSource(t.Context(), RuleSourceEdit{
		Name: "base", URL: "https://example.com/base2.yaml", OutboundNode: "1",
	})
	if err == nil || !errors.Is(err, ErrRuleSourceRenameInternal) {
		t.Fatalf("自建节点查询 DB 错误应返回内部错误，实际 %v", err)
	}
	if got := f.readManifest(t); got != string(f.raw) {
		t.Errorf("内部错误不应修改清单:\n%s", got)
	}
}

func TestEditRuleSourceBusyOnSlowUpdate(t *testing.T) {
	m := newTestManager(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n"))
	}))
	defer func() {
		releaseFn()
		slow.Close()
	}()
	writeRuleManifest(t, m, slow.URL, "text", filepath.Join(t.TempDir(), "out"))

	updateDone := make(chan error, 1)
	go func() {
		_, err := m.UpdateRuleSourceOne(context.Background(), "a")
		updateDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("慢上游请求未启动")
	}

	editCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	begin := time.Now()
	_, err := m.EditRuleSource(editCtx, RuleSourceEdit{Name: "a", URL: "https://example.com/a2.yaml"})
	elapsed := time.Since(begin)
	if !errors.Is(err, ErrRuleSourcesBusy) {
		t.Fatalf("编辑应返回 ErrRuleSourcesBusy，实际 %v", err)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("编辑等待过久: %v", elapsed)
	}

	releaseFn()
	select {
	case uerr := <-updateDone:
		if uerr != nil {
			t.Fatalf("慢更新收尾失败: %v", uerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("慢更新 goroutine 未退出")
	}
}

func TestResolveRuleSourceOutputDirFallback(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.yaml")
	if got, want := resolveRuleSourceOutputDirFallback(manifestPath, "./rules"), filepath.Join(dir, "rules"); got != want {
		t.Errorf("相对路径解析 = %q, want %q", got, want)
	}
	abs := filepath.Join(t.TempDir(), "out")
	if got := resolveRuleSourceOutputDirFallback(manifestPath, abs); got != abs {
		t.Errorf("绝对路径不应改写: got=%q want=%q", got, abs)
	}
	if got := resolveRuleSourceOutputDirFallback(manifestPath, "  "); got != "" {
		t.Errorf("空路径应为空: %q", got)
	}
}

func TestEditRuleSourceNoRenameWriteFailureRollsBack(t *testing.T) {
	f := setupEditTestFixture(t, false)
	ctx := t.Context()
	before := f.readManifest(t)
	beforePointer, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	// 让 .bak 目标是目录：主文件可读，但备份阶段必然失败（跨平台稳定注入写失败）。
	if err := os.Mkdir(f.path+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = f.m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", URL: "https://example.com/base-fail.yaml", InputFormat: "ini",
	})
	if err == nil || !errors.Is(err, ErrRuleSourceRenameInternal) {
		t.Fatalf("写清单失败应返回内部错误，实际 %v", err)
	}
	if got := f.readManifest(t); got != before {
		t.Fatalf("写清单失败后清单未恢复:\n%s", got)
	}
	if afterPointer, err := os.ReadFile(filepath.Join(f.out, ".current-versions.json")); err != nil {
		t.Fatal(err)
	} else if string(afterPointer) != string(beforePointer) {
		t.Errorf("无改名编辑失败不应修改指针: %s", afterPointer)
	}
	if _, err := os.Stat(filepath.Join(f.out, f.version)); err != nil {
		t.Errorf("无改名编辑失败不应影响版本文件: %v", err)
	}
}

func TestEditRuleSourceNotFoundErrorType(t *testing.T) {
	f := setupEditTestFixture(t, false)
	_, err := f.m.EditRuleSource(t.Context(), RuleSourceEdit{
		Name: "ghost", URL: "https://example.com/ghost.yaml",
	})
	var notFound *RuleSourceNotFoundError
	if !errors.As(err, &notFound) || notFound.Name != "ghost" {
		t.Fatalf("来源不存在应返回 *RuleSourceNotFoundError，实际 %v", err)
	}
	if err.Error() != `规则源 "ghost" 不存在` {
		t.Fatalf("错误文案不符: %q", err.Error())
	}
}

func TestSetRuleSourceOutboundSelfNodeDBErrorIsInternal(t *testing.T) {
	f := setupEditTestFixture(t, false)
	if err := f.m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	_, err := f.m.SetRuleSourceOutbound(t.Context(), "base", "1")
	if err == nil || !errors.Is(err, ErrRuleSourceRenameInternal) {
		t.Fatalf("自建节点查询 DB 错误应返回内部错误，实际 %v", err)
	}
	if strings.Contains(err.Error(), "不存在") {
		t.Errorf("内部错误不应伪装成节点不存在: %v", err)
	}
}

func TestEnsureRuleManifestForceTightensExistingPerm0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 POSIX 权限位")
	}
	m := newTestManager(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	old := []byte("sources:\n  - name: old\n    url: https://example.com/old.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n")
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.SetRuleManifestPath(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	gotPath, created, err := m.EnsureRuleManifest(t.Context(), true)
	if err != nil {
		t.Fatalf("EnsureRuleManifest: %v", err)
	}
	if gotPath != path || !created {
		t.Fatalf("EnsureRuleManifest = (%q, %v)，期望 (%q, true)", gotPath, created, path)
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
	if string(got) != RuleManifestTemplate() {
		t.Fatalf("force 覆盖后应写入默认模板:\n%s", got)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("读 .bak: %v", err)
	}
	if string(bak) != string(old) {
		t.Fatalf(".bak 应等于旧字节:\ngot=%q\nwant=%q", bak, old)
	}
}

func TestEditRuleSourcePreservesLegacyInputFormat(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	legacy := "sources:\n  - name: base\n    url: https://example.com/base.yaml\n    input_format: surge # 历史格式\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", NewName: "renamed", URL: "https://example.com/base2.yaml", InputFormat: "surge",
	}); err != nil {
		t.Fatalf("保留历史 input_format 应成功: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "input_format: surge # 历史格式") {
		t.Fatalf("历史 input_format 或注释未保留:\n%s", got)
	}
	if !strings.Contains(string(got), "name: renamed") {
		t.Fatalf("改名未生效:\n%s", got)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "renamed", URL: "https://example.com/base2.yaml", InputFormat: " INI ",
	}); err != nil {
		t.Fatalf("改为 ini 应成功: %v", err)
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil || len(mf.Sources) != 1 || mf.Sources[0].InputFormat != "ini" {
		t.Fatalf("input_format 未改为 ini: %+v err=%v", mf, err)
	}
	before, _ := os.ReadFile(path)
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "renamed", URL: "https://example.com/base2.yaml", InputFormat: "bogus",
	}); err == nil || !strings.Contains(err.Error(), "输入格式") {
		t.Fatalf("未知新 input_format 应拒绝，实际 %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("非法 input_format 修改了清单:\n%s", after)
	}
}

func TestEditRuleSourcePreservesLegacyOutboundNode(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	legacy := "sources:\n  - name: base\n    url: https://example.com/base.yaml\n    outbound_node: \"999\" # 已删除节点\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", NewName: "renamed", URL: "https://example.com/base2.yaml", OutboundNode: " 999 ",
	}); err != nil {
		t.Fatalf("保留历史 outbound_node 应成功: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `outbound_node: "999" # 已删除节点`) {
		t.Fatalf("历史 outbound_node 或注释未保留:\n%s", got)
	}
	before, _ := os.ReadFile(path)
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "renamed", URL: "https://example.com/base2.yaml", OutboundNode: "888",
	}); err == nil || !strings.Contains(err.Error(), "自建节点 888 不存在") {
		t.Fatalf("不存在的新出网节点应拒绝，实际 %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("非法 outbound_node 修改了清单:\n%s", after)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "renamed", URL: "https://example.com/base2.yaml", OutboundNode: "direct",
	}); err != nil {
		t.Fatalf("改为 direct 应成功: %v", err)
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil || len(mf.Sources) != 1 || mf.Sources[0].OutboundNode != "direct" {
		t.Fatalf("outbound_node 未改为 direct: %+v err=%v", mf, err)
	}
}

func TestRuleSourceNameConflictCaseInsensitive(t *testing.T) {
	m := newTestManager(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := m.SetRuleManifestPath(ctx, path); err != nil {
		t.Fatal(err)
	}
	raw := "sources:\n  - name: base\n    url: https://example.com/base.yaml\n  - name: other\n    url: https://example.com/other.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if _, err := m.RenameRuleSource(ctx, "base", "Other"); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("改名大小写冲突应报已存在，实际 %v", err)
	}
	if _, err := m.EditRuleSource(ctx, RuleSourceEdit{
		Name: "base", NewName: "Other", URL: "https://example.com/base2.yaml",
	}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("编辑改名大小写冲突应报已存在，实际 %v", err)
	}
	if _, _, err := m.AddRuleSource(ctx, manifest.Source{Name: "OTHER", URL: "https://example.com/other2.yaml"}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("新增大小写冲突应报已存在，实际 %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("冲突失败修改了清单:\n%s", after)
	}
}
