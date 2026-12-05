package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestAPIRuleRemark 覆盖规则备注的创建、查询、修改、保留与清空。
func TestAPIRuleRemark(t *testing.T) {
	ts, _, _ := profileServer(t)

	st, body := postAPIJSON(t, ts, "/api/rules", map[string]any{
		"rule_type": "IP-CIDR", "rule_param": "203.0.113.1/32", "rule_config": 0,
		"resolve_dns": false, "enabled": true, "remark": "LamHosting",
	})
	if st != http.StatusCreated {
		t.Fatalf("创建规则 status=%d body=%s", st, body)
	}
	var created struct {
		Rule struct {
			ID     int64  `json:"id"`
			Remark string `json:"remark"`
		} `json:"rule"`
	}
	mustDecode(t, body, &created)
	if created.Rule.ID == 0 || created.Rule.Remark != "LamHosting" {
		t.Fatalf("创建结果缺备注: %+v", created)
	}
	path := fmt.Sprintf("/api/rules/%d", created.Rule.ID)

	// 列表与搜索都能带出备注。
	st, body = doJSON(t, ts, http.MethodGet, "/api/rules?q=LamHosting", nil)
	if st != http.StatusOK || !strings.Contains(body, `"remark":"LamHosting"`) {
		t.Fatalf("列表未返回备注: status=%d body=%s", st, body)
	}

	// 显式给出备注 = 改备注。
	st, body = doJSON(t, ts, http.MethodPut, path, map[string]any{
		"rule_type": "IP-CIDR", "rule_param": "203.0.113.1/32", "rule_config": 0,
		"resolve_dns": false, "enabled": true, "remark": "JoySol",
	})
	if st != http.StatusOK || !strings.Contains(body, `"remark":"JoySol"`) {
		t.Fatalf("改备注失败: status=%d body=%s", st, body)
	}

	// 省略备注 = 保持原值。
	st, body = doJSON(t, ts, http.MethodPut, path, map[string]any{
		"rule_type": "IP-CIDR", "rule_param": "203.0.113.1/32", "rule_config": 0,
		"resolve_dns": false, "enabled": true,
	})
	if st != http.StatusOK || !strings.Contains(body, `"remark":"JoySol"`) {
		t.Fatalf("省略备注应保留原值: status=%d body=%s", st, body)
	}

	// 空串 = 清空备注。
	st, body = doJSON(t, ts, http.MethodPut, path, map[string]any{
		"rule_type": "IP-CIDR", "rule_param": "203.0.113.1/32", "rule_config": 0,
		"resolve_dns": false, "enabled": true, "remark": "",
	})
	if st != http.StatusOK || !strings.Contains(body, `"remark":""`) {
		t.Fatalf("清空备注失败: status=%d body=%s", st, body)
	}

	// 先 trim 再校验：500 字 + 两侧空白应通过，并保存 trim 后的 500 字。
	boundary := strings.Repeat("备", 500)
	st, body = postAPIJSON(t, ts, "/api/rules", map[string]any{
		"rule_type": "DOMAIN", "rule_param": "boundary.example.com", "rule_config": 0,
		"resolve_dns": true, "enabled": true, "remark": "  " + boundary + "  ",
	})
	if st != http.StatusCreated || !strings.Contains(body, boundary) {
		t.Fatalf("500 字边界备注应通过: status=%d body=%s", st, body)
	}

	// 超过 500 字拒绝；POST 与 PUT 都要校验。
	st, body = postAPIJSON(t, ts, "/api/rules", map[string]any{
		"rule_type": "DOMAIN", "rule_param": "long.example.com", "rule_config": 0,
		"resolve_dns": true, "enabled": true, "remark": strings.Repeat("备", 501),
	})
	if st != http.StatusBadRequest || !strings.Contains(body, "500") {
		t.Fatalf("超长备注应 400: status=%d body=%s", st, body)
	}
	st, body = doJSON(t, ts, http.MethodPut, path, map[string]any{
		"rule_type": "IP-CIDR", "rule_param": "203.0.113.1/32", "rule_config": 0,
		"resolve_dns": false, "enabled": true, "remark": strings.Repeat("备", 501),
	})
	if st != http.StatusBadRequest || !strings.Contains(body, "500") {
		t.Fatalf("PUT 超长备注应 400: status=%d body=%s", st, body)
	}
}
