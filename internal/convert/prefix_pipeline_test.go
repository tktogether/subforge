package convert

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/config"
)

// TestEngine_SourcePipelinePrefix 机场来源名会进入节点 Source，op.prefix 用它
// 给节点名加前缀；同前缀幂等。
func TestEngine_SourcePipelinePrefix(t *testing.T) {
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
			Pipeline: "prefix",
		}},
		Pipelines: map[string]config.PipelineSpec{
			"prefix": {
				Name:  "prefix",
				Steps: []config.PipelineStep{{Kind: "op.prefix"}},
			},
		},
		Raw: map[string][]string{},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(string(res.Body), "[机场A] HK-01") {
		t.Fatalf("产物缺少机场名前缀:\n%s", res.Body)
	}
}

// TestEngine_PrefixMultiURLAndFiles 覆盖同一来源多个 URL 共享来源名、
// 无名字来源回退 URL 末段、以及本地文件来源使用来源单元名。
func TestEngine_PrefixMultiURLAndFiles(t *testing.T) {
	mk := func(name, server string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("proxies:\n  - name: " + name + "\n    type: ss\n    server: " + server + "\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass123456\n"))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	a, b := mk("A-01", "203.0.113.10"), mk("B-01", "203.0.113.11")
	e := newEngine(t)
	pipelines := map[string]config.PipelineSpec{
		"prefix": {Name: "prefix", Steps: []config.PipelineStep{{Kind: "op.prefix"}}},
	}

	res, err := e.Run(context.Background(), Params{
		Target:    "clash.meta",
		Sources:   []Source{{Name: "机场A", URLs: []string{a.URL + "/a.txt", b.URL + "/b.txt"}, Pipeline: "prefix"}},
		Pipelines: pipelines,
		Raw:       map[string][]string{},
	})
	if err != nil {
		t.Fatalf("多 URL Run: %v", err)
	}
	for _, want := range []string{"[机场A] A-01", "[机场A] B-01"} {
		if !strings.Contains(string(res.Body), want) {
			t.Fatalf("多 URL 来源缺少 %q:\n%s", want, res.Body)
		}
	}

	// 无来源名时回退 URL 末段（CLI /sub 的 legacy 单元行为）。
	res, err = e.Run(context.Background(), Params{
		Target:    "clash.meta",
		Sources:   []Source{{URLs: []string{a.URL + "/legacy.txt"}, Pipeline: "prefix"}},
		Pipelines: pipelines,
		Raw:       map[string][]string{},
	})
	if err != nil {
		t.Fatalf("无名来源 Run: %v", err)
	}
	if !strings.Contains(string(res.Body), "[legacy.txt] A-01") {
		t.Fatalf("无名来源未回退 URL 末段:\n%s", res.Body)
	}

	// 本地文件来源使用来源单元名；自建节点集合由调用方命名为「自建节点」。
	file := filepath.Join(t.TempDir(), "self.txt")
	if err := os.WriteFile(file, []byte("proxies:\n  - name: F-01\n    type: ss\n    server: 203.0.113.12\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass123456\n"), 0o600); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	res, err = e.Run(context.Background(), Params{
		Target:    "clash.meta",
		Sources:   []Source{{Name: "自建节点", Files: []string{file}, Pipeline: "prefix"}},
		Pipelines: pipelines,
		Raw:       map[string][]string{},
	})
	if err != nil {
		t.Fatalf("文件来源 Run: %v", err)
	}
	if !strings.Contains(string(res.Body), "[自建节点] F-01") {
		t.Fatalf("文件来源未使用单元名:\n%s", res.Body)
	}
}
