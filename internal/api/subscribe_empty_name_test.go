package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSubscribeFillsEmptyNodeName 上游 hysteria2 链接 fragment 为空时，
// /subscribe 产物必须带兜底名，不能出现 Clash 客户端与 provider 同步脚本
// 拒收的 name: ""。
func TestSubscribeFillsEmptyNodeName(t *testing.T) {
	ts, mgr := uiSubServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hysteria2://pass123@203.0.113.10:8443#\n"))
	}))
	t.Cleanup(up.Close)
	if _, err := mgr.AddAirport(t.Context(), "空名来源", up.URL, "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	mustToken(t, ts, "t-empty-name", 0)

	status, body := subscribe(t, ts, "t-empty-name")
	if status != http.StatusOK {
		t.Fatalf("订阅状态 = %d，应为 200；body=%s", status, body)
	}
	if strings.Contains(body, `name: ""`) {
		t.Fatalf("订阅产物仍含空节点名:\n%s", body)
	}
	if !strings.Contains(body, "203.0.113.10:8443") {
		t.Fatalf("订阅产物缺少 server:port 兜底名:\n%s", body)
	}
}
