package store

import (
	"database/sql"
	"errors"
	"testing"
)

// TestSetRuleRemark 覆盖规则备注的写入、读取与不存在分支。
func TestSetRuleRemark(t *testing.T) {
	d, ctx := newTestDB(t)
	r, err := d.AddRuleWithSource(ctx, Rule{
		RuleType: "IP-CIDR", RuleParam: "203.0.113.1/32", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddRuleWithSource: %v", err)
	}
	if err := d.SetRuleRemark(ctx, r.ID, "LamHosting"); err != nil {
		t.Fatalf("SetRuleRemark: %v", err)
	}
	got, err := d.GetRule(ctx, r.ID)
	if err != nil {
		t.Fatalf("GetRule: %v", err)
	}
	if got.Remark != "LamHosting" {
		t.Fatalf("remark = %q，want LamHosting", got.Remark)
	}
	if err := d.SetRuleRemark(ctx, 999999, "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不存在规则应返回 sql.ErrNoRows，got %v", err)
	}

	// UpdateRuleFields 一条 UPDATE 同时改核心字段与备注；source=nil 保持原值。
	newParam := "203.0.113.2/32"
	newRemark := "JoySol"
	if err := d.UpdateRuleFields(ctx, r.ID, nil, "IP-CIDR", newParam, 0, false, true, &newRemark); err != nil {
		t.Fatalf("UpdateRuleFields: %v", err)
	}
	got, err = d.GetRule(ctx, r.ID)
	if err != nil {
		t.Fatalf("GetRule(更新后): %v", err)
	}
	if got.RuleParam != newParam || got.Remark != newRemark || got.ResolveDNS {
		t.Fatalf("UpdateRuleFields 结果不符: %+v", got)
	}
	if err := d.UpdateRuleFields(ctx, 999999, nil, "DOMAIN", "x", 0, true, true, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateRuleFields 不存在规则应返回 sql.ErrNoRows，got %v", err)
	}
}
