package api

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuth_UnauthorizedReturnsJSON(t *testing.T) {
	sub := fixtureURL(t)
	ts := newTestServer(t, func(c *Config) { c.Token = func() string { return "s3cr3t" } })

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/sub?url="+sub, nil)
	req.Header.Set("X-Request-ID", "rid-unauth-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); got != `Bearer realm="subforge"` {
		t.Errorf("WWW-Authenticate = %q, want Bearer realm=\"subforge\"", got)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var body struct {
		Error     string `json:"error"`
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode 401 JSON: %v", err)
	}
	if body.Error != "缺少或错误的访问令牌" {
		t.Errorf("error = %q, want 缺少或错误的访问令牌", body.Error)
	}
	if body.Code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", body.Code)
	}
	if body.RequestID != "rid-unauth-1" {
		t.Errorf("request_id = %q, want rid-unauth-1", body.RequestID)
	}
}

func TestRequestLogger_SkipsNoiseStdoutButLogsErrors(t *testing.T) {
	var stdout bytes.Buffer
	console := log.New(&stdout, "", 0)
	buf := NewLogBuffer(0)

	handler := requestLogger(console, buf)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			if r.URL.Query().Get("fail") == "1" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/api/logs", "/api/version", "/api/metrics", "/assets/app.js", "/favicon.ico", "/favicon.svg":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))

	// 低价值噪音路径 + <400 状态码：不应打印 stdout。
	for _, p := range []string{"/healthz", "/api/logs", "/api/version", "/api/metrics", "/assets/app.js", "/favicon.ico", "/favicon.svg"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("噪音路径 200 不应打印 stdout，got:\n%s", got)
	}

	// 噪音路径返回 500：必须打印 stdout。
	req := httptest.NewRequest(http.MethodGet, "/healthz?fail=1", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := stdout.String(); !strings.Contains(got, "/healthz") || !strings.Contains(got, "500") {
		t.Fatalf("/healthz 500 必须打印 stdout，got: %q", got)
	}

	// 普通业务路径 200：必须打印 stdout。
	stdout.Reset()
	req = httptest.NewRequest(http.MethodGet, "/api/airports", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if got := stdout.String(); !strings.Contains(got, "/api/airports") {
		t.Fatalf("业务路径 200 必须打印 stdout，got: %q", got)
	}

	// 覆盖 isDataRequestPath 全部分支（/sub, /subscribe, /api/, /other）与 text/html 导航跳过。
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/sub", true},
		{"/sub/x", true},
		{"/subscribe", true},
		{"/api/health", true},
		{"/dashboard", false},
	} {
		if got := isDataRequestPath(tc.path); got != tc.want {
			t.Fatalf("isDataRequestPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
	reqHTML := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqHTML.Header.Set("Accept", "text/html")
	if shouldRecordRequest(reqHTML) {
		t.Fatal("SPA HTML navigation should not be logged")
	}
	reqSubHTML := httptest.NewRequest(http.MethodGet, "/sub", nil)
	reqSubHTML.Header.Set("Accept", "text/html")
	if !shouldRecordRequest(reqSubHTML) {
		t.Fatal("/sub HTML request should be logged")
	}
	if shouldRecordRequest(httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)) {
		t.Fatal("pprof should not be recorded")
	}
	// console = nil / 空日志路径也安全通过。
	nilHandler := requestLogger(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	nilHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/airports", nil))
}
