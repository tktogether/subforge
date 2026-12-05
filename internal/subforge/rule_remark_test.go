package subforge

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// TestManagerSetRuleRemark 覆盖管理器备注门面与不存在分支。
func TestManagerSetRuleRemark(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	r, err := m.AddRuleWithSource(ctx, Rule{
		RuleType: "DOMAIN", RuleParam: "remark.example.com", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddRuleWithSource: %v", err)
	}
	if err := m.SetRuleRemark(ctx, r.ID, "测试备注"); err != nil {
		t.Fatalf("SetRuleRemark: %v", err)
	}
	got, err := m.GetRule(ctx, r.ID)
	if err != nil {
		t.Fatalf("GetRule: %v", err)
	}
	if got.Remark != "测试备注" {
		t.Fatalf("remark = %q，want 测试备注", got.Remark)
	}
	if err := m.SetRuleRemark(ctx, 999999, "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不存在规则应返回 sql.ErrNoRows，got %v", err)
	}

	remark := "更新备注"
	if err := m.UpdateRuleFields(ctx, r.ID, nil, "DOMAIN-SUFFIX", "updated.example.com", 0, false, true, &remark); err != nil {
		t.Fatalf("UpdateRuleFields: %v", err)
	}
	got, err = m.GetRule(ctx, r.ID)
	if err != nil {
		t.Fatalf("GetRule(更新后): %v", err)
	}
	if got.RuleParam != "updated.example.com" || got.Remark != remark {
		t.Fatalf("UpdateRuleFields 结果不符: %+v", got)
	}
	if err := m.UpdateRuleFields(ctx, 999999, nil, "DOMAIN", "x", 0, true, true, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不存在规则应返回 sql.ErrNoRows，got %v", err)
	}
}
