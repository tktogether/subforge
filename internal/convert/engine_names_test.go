package convert

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/config"
	"github.com/tktogether/subforge/internal/model"
)

// TestEngine_FillsEmptyNameBeforePrefix 无名节点必须在来源管线前拿到兜底名，
// 机场名前缀步骤才能把来源名拼上去（这是线上 JoySol hysteria2 节点的实际组合）。
func TestEngine_FillsEmptyNameBeforePrefix(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hysteria2://pass123@203.0.113.10:8443#\n"))
	}))
	t.Cleanup(up.Close)

	e := newEngine(t)
	res, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Sources: []Source{{
			Name:     "机场A",
			URLs:     []string{up.URL},
			Pipeline: "prefix",
		}},
		Pipelines: map[string]config.PipelineSpec{
			"prefix": {Name: "prefix", Steps: []config.PipelineStep{{Kind: "op.prefix"}}},
		},
		Raw: map[string][]string{},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(string(res.Body), "[机场A] 203.0.113.10:8443") {
		t.Fatalf("兜底名未经过机场名前缀:\n%s", res.Body)
	}
}

// TestEngine_UniqueNamesAcrossSources 两个来源各自有无名节点、且 server:port
// 相同但凭据不同时，合并后的产物必须自动消歧，不能留两个同名 proxy。
func TestEngine_UniqueNamesAcrossSources(t *testing.T) {
	mk := func(password string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("hysteria2://" + password + "@203.0.113.10:8443#\n"))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	a, b := mk("pass-a"), mk("pass-b")

	e := newEngine(t)
	res, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Sources: []Source{
			{Name: "机场A", URLs: []string{a.URL}},
			{Name: "机场B", URLs: []string{b.URL}},
		},
		Raw: map[string][]string{},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// 直接解析产物 YAML，不再经过 parse 包的名称规范化，避免测试与被测逻辑同源。
	raws, err := model.ParseClashProxies(res.Body)
	if err != nil {
		t.Fatalf("解析产物: %v", err)
	}
	if len(raws) != 2 {
		t.Fatalf("节点数 = %d，want 2", len(raws))
	}
	want := []string{"203.0.113.10:8443", "203.0.113.10:8443-2"}
	for i, w := range want {
		if got := model.MapString(raws[i], "name"); got != w {
			t.Errorf("[%d] name = %q，want %q", i, got, w)
		}
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "重复") {
		t.Fatalf("重名改名应产生告警: %v", res.Warnings)
	}
}

// TestEngine_FillsNamesAfterPipeline 管线（尤其是 op.rename/op.script）可能把
// 节点名清空；渲染前必须补齐，否则 Clash 客户端与 provider 同步会整份拒收。
func TestEngine_FillsNamesAfterPipeline(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`proxies:
  - name: HK-01
    type: ss
    server: 203.0.113.10
    port: 8388
    cipher: aes-256-gcm
    password: pass123456
`))
	}))
	t.Cleanup(up.Close)

	e := newEngine(t)
	res, err := e.Run(context.Background(), Params{
		Target: "clash.meta",
		Sources: []Source{{
			Name:     "机场A",
			URLs:     []string{up.URL},
			Pipeline: "blank",
		}},
		Pipelines: map[string]config.PipelineSpec{
			"blank": {
				Name:  "blank",
				Steps: []config.PipelineStep{{Kind: "op.rename", Args: map[string]string{"pattern": "^.*$", "repl": ""}}},
			},
		},
		Raw: map[string][]string{},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(string(res.Body), `name: ""`) {
		t.Fatalf("产物仍含空节点名:\n%s", res.Body)
	}
	if !strings.Contains(string(res.Body), "203.0.113.10:8388") {
		t.Fatalf("产物缺少 server:port 兜底名:\n%s", res.Body)
	}
}
