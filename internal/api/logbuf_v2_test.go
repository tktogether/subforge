package api

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestLogBufferRedactsSecrets 程序日志进入缓冲前必须去掉 URL、token 键值与
// /api/tokens 路径；时间戳前缀也要剥离，组件标记才能被识别。
func TestLogBufferRedactsSecrets(t *testing.T) {
	lb := NewLogBuffer(10)
	lb.Write([]byte("2026/12/05 12:00:00 [scheduler] refresh https://sub.example.com/api?token=SECRET-URL failed, token=SECRET-KV, path=/api/tokens/SECRET-PATH\n"))
	entries := lb.All()
	if len(entries) != 1 {
		t.Fatalf("条数 = %d，want 1", len(entries))
	}
	e := entries[0]
	if e.Component != "scheduler" {
		t.Fatalf("时间戳未剥离/组件未识别: %+v", e)
	}
	for _, secret := range []string{"SECRET-URL", "SECRET-KV", "SECRET-PATH", "sub.example.com"} {
		if strings.Contains(e.Line, secret) {
			t.Fatalf("日志未脱敏，含 %q: %s", secret, e.Line)
		}
	}
	if !strings.Contains(e.Line, "[redacted-url]") || !strings.Contains(e.Line, "token=***") || !strings.Contains(e.Line, "/api/tokens/***") {
		t.Fatalf("脱敏占位符缺失: %s", e.Line)
	}
}

// TestLogBufferTruncatesLongFields 超长 UA/路径/摘要按字符数截断，避免内存放大。
func TestLogBufferTruncatesLongFields(t *testing.T) {
	lb := NewLogBuffer(10)
	lb.RecordRequest(LogEntry{
		Method:    "GET",
		Path:      "/sub/" + strings.Repeat("p", maxLogPath+50),
		Status:    200,
		UserAgent: strings.Repeat("u", maxLogUA+50),
		RequestID: strings.Repeat("r", maxLogRID+50),
	})
	e := lb.AllRequests()[0]
	if len([]rune(e.Path)) != maxLogPath+1 || !strings.HasSuffix(e.Path, "…") {
		t.Fatalf("path 未按上限截断: runes=%d", len([]rune(e.Path)))
	}
	if len([]rune(e.UserAgent)) != maxLogUA+1 || !strings.HasSuffix(e.UserAgent, "…") {
		t.Fatalf("ua 未按上限截断: runes=%d", len([]rune(e.UserAgent)))
	}
	if len([]rune(e.RequestID)) != maxLogRID+1 || !strings.HasSuffix(e.RequestID, "…") {
		t.Fatalf("rid 未按上限截断: runes=%d", len([]rune(e.RequestID)))
	}
	if len([]rune(e.Line)) > maxRequestLine+1 {
		t.Fatalf("line 超上限: runes=%d", len([]rune(e.Line)))
	}
}

// TestLogBufferSeparatesChannels 请求日志与程序日志分通道保存，容量互不影响，
// 共用递增 ID（/api/logs?since= 才能跨两类增量读取）。
func TestLogBufferSeparatesChannels(t *testing.T) {
	lb := NewLogBuffer(2)
	lb.Write([]byte("[serve] 启动\n"))
	lb.Write([]byte("[subscribe] 拉取 机场A\n"))
	lb.Write([]byte("[subscribe] 重建完成\n"))
	for i := 0; i < 3; i++ {
		lb.RecordRequest(LogEntry{Method: "GET", Path: "/sub", Status: 200, Bytes: i})
	}
	if got := len(lb.All()); got != 2 {
		t.Fatalf("程序日志保留 = %d，want 2", got)
	}
	if got := len(lb.AllRequests()); got != 2 {
		t.Fatalf("请求日志保留 = %d，want 2", got)
	}
	req, prog := lb.Counts()
	if req != 2 || prog != 2 {
		t.Fatalf("counts = %d/%d，want 2/2", req, prog)
	}
	// 两个通道的 ID 必须交错递增，Since 才能按全局游标推进。
	all := lb.Query(0, 10, "all", "all")
	for i := 1; i < len(all); i++ {
		if all[i].ID <= all[i-1].ID {
			t.Fatalf("ID 未严格递增: %v", []int64{all[i-1].ID, all[i].ID})
		}
	}
}

// TestLogBufferFilters 覆盖 kind/level/since 组合过滤与 limit 截断。
func TestLogBufferFilters(t *testing.T) {
	lb := NewLogBuffer(10)
	lb.Write([]byte("[serve] 普通信息\n"))
	lb.Write([]byte("[subscribe] error: boom\n"))
	lb.Write([]byte("[airport] 拉取失败：timeout\n"))
	lb.RecordRequest(LogEntry{Method: "GET", Path: "/sub", Status: 200})
	lb.RecordRequest(LogEntry{Method: "GET", Path: "/missing", Status: 404})
	lb.RecordRequest(LogEntry{Method: "GET", Path: "/api/convert", Status: 500})

	if got := lb.Query(0, 100, LogKindRequest, "all"); len(got) != 3 {
		t.Fatalf("request 条数 = %d，want 3", len(got))
	}
	if got := lb.Query(0, 100, LogKindProgram, "all"); len(got) != 3 {
		t.Fatalf("program 条数 = %d，want 3", len(got))
	}
	if got := lb.Query(0, 100, "all", LogLevelError); len(got) != 2 {
		t.Fatalf("error 条数 = %d，want 2（程序 error + 500）", len(got))
	}
	if got := lb.Query(0, 100, "all", LogLevelWarn); len(got) != 2 {
		t.Fatalf("warn 条数 = %d，want 2（失败 + 404）", len(got))
	}
	// 非法 kind/level 按 all 处理，不混用命名空间。
	if got := lb.Query(0, 100, "warn", "all"); len(got) != 6 {
		t.Fatalf("非法 kind 应回落 all: %d", len(got))
	}
	all := lb.Query(0, 100, "all", "all")
	since := all[2].ID
	got := lb.Query(since, 100, "all", "all")
	if len(got) != len(all)-3 {
		t.Fatalf("since 过滤后 = %d，want %d", len(got), len(all)-3)
	}
	if got := lb.Query(0, 2, "all", "all"); len(got) != 2 || got[1].ID != all[len(all)-1].ID {
		t.Fatalf("limit 应取最新两条: %+v", got)
	}
}

// TestLogBufferProgramMeta 覆盖程序日志的级别与组件推断。
func TestLogBufferProgramMeta(t *testing.T) {
	cases := []struct {
		line      string
		level     string
		component string
	}{
		{"[serve] 启动完成", LogLevelInfo, "serve"},
		{"[subscribe] error: boom", LogLevelError, "subscribe"},
		{"[airport] 部分来源失败", LogLevelWarn, "airport"},
		{"[subscribe] 跳过/降级(2): snell-v6", LogLevelWarn, "subscribe"},
		{"[subscribe] 产物命中（version=7），跳过实时编译", LogLevelInfo, "subscribe"},
		{"notice: skipped node", LogLevelWarn, ""},
	}
	lb := NewLogBuffer(10)
	for _, c := range cases {
		lb.Write([]byte(c.line + "\n"))
	}
	entries := lb.All()
	if len(entries) != len(cases) {
		t.Fatalf("条数 = %d，want %d", len(entries), len(cases))
	}
	for i, c := range cases {
		if entries[i].Level != c.level {
			t.Errorf("%q level = %q，want %q", c.line, entries[i].Level, c.level)
		}
		if entries[i].Component != c.component {
			t.Errorf("%q component = %q，want %q", c.line, entries[i].Component, c.component)
		}
	}
}

// TestRequestLoggerStructured 请求日志进 request 通道，控制台日志不污染程序通道，
// 并从响应头补抓格式/节点数/跳过数。
func TestRequestLoggerStructured(t *testing.T) {
	lb := NewLogBuffer(10)
	console := log.New(io.Discard, "", 0)
	h := requestLogger(console, lb)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Millisecond)
		w.Header().Set("X-Convert-Format", "clash.meta")
		w.Header().Set("X-Node-Count", "12")
		w.Header().Set("X-Convert-Skipped", "3")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("x"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/sub?token=secret-token", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	req.Header.Set("User-Agent", "v2rayNG/1.9.16")
	req.Header.Set("X-Request-ID", "rid-test")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Header().Get("X-Request-ID") != "rid-test" {
		t.Fatalf("响应头未回显请求 ID: %q", rr.Header().Get("X-Request-ID"))
	}
	if len(lb.All()) != 0 {
		t.Fatalf("程序日志被请求行污染: %+v", lb.All())
	}
	entries := lb.AllRequests()
	if len(entries) != 1 {
		t.Fatalf("请求日志条数 = %d，want 1", len(entries))
	}
	e := entries[0]
	if e.Kind != LogKindRequest || e.Level != LogLevelWarn {
		t.Fatalf("kind/level = %q/%q，want request/warn", e.Kind, e.Level)
	}
	if e.Method != "GET" || e.Path != "/sub" || e.Status != http.StatusTeapot {
		t.Fatalf("请求字段不符: %+v", e)
	}
	if e.Bytes != 1 || e.ClientIP != "10.0.0.2" {
		t.Fatalf("bytes/ip 不符: %+v", e)
	}
	if e.UserAgent != "v2rayNG/1.9.16" || e.RequestID != "rid-test" {
		t.Fatalf("ua/rid 不符: %+v", e)
	}
	if e.Format != "clash.meta" || e.Nodes != 12 || e.Skipped != 3 {
		t.Fatalf("响应头字段未抓取: %+v", e)
	}
	if e.DurationMs <= 0 {
		t.Fatalf("duration 未记录: %+v", e)
	}
	if !strings.Contains(e.Line, "GET /sub -> 418") || strings.Contains(e.Line, "secret-token") {
		t.Fatalf("line 摘要不符或泄漏令牌: %q", e.Line)
	}
}

// TestRequestLoggerSkipsNoise 静态资源、健康探针与日志轮询自身不进请求日志。
func TestRequestLoggerSkipsNoise(t *testing.T) {
	lb := NewLogBuffer(10)
	console := log.New(io.Discard, "", 0)
	h := requestLogger(console, lb)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, path := range []string{
		"/assets/index.js",
		"/assets/app.woff2",
		"/favicon.ico",
		"/favicon.svg",
		"/healthz",
		"/api/logs?since=1",
		"/api/version",
		"/api/metrics",
		"/debug/pprof/goroutine",
		"/sub",
		"/subscribe?token=x",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	}
	// 控制台页面导航（Accept: text/html）不记录；浏览器直接打开的 /sub 必须记录。
	rr := httptest.NewRecorder()
	htmlReq := httptest.NewRequest(http.MethodGet, "/logs", nil)
	htmlReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	h.ServeHTTP(rr, htmlReq)
	rr = httptest.NewRecorder()
	htmlSub := httptest.NewRequest(http.MethodGet, "/sub?url=x", nil)
	htmlSub.Header.Set("Accept", "text/html")
	h.ServeHTTP(rr, htmlSub)
	entries := lb.AllRequests()
	if len(entries) != 3 {
		t.Fatalf("请求日志条数 = %d，want 3（/sub、/subscribe、浏览器打开 /sub）: %+v", len(entries), entries)
	}
	for i, want := range []string{"/sub", "/subscribe", "/sub"} {
		if entries[i].Path != want {
			t.Fatalf("第 %d 条路径 = %q，want %q: %+v", i, entries[i].Path, want, entries)
		}
	}
}

// TestStatusRecorderUnwrap 转发原始 writer，保证 ResponseController/Flush 可用。
func TestStatusRecorderUnwrap(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner, status: http.StatusOK}
	if rec.Unwrap() != inner {
		t.Fatal("Unwrap 未返回原始 ResponseWriter")
	}
}

// TestAPILogsFilters 覆盖 /api/logs 的分类/级别/条数参数与 counts 返回。
func TestAPILogsFilters(t *testing.T) {
	lb := NewLogBuffer(10)
	lb.Write([]byte("[serve] 启动\n"))
	lb.Write([]byte("[subscribe] error: boom\n"))
	lb.RecordRequest(LogEntry{Method: "GET", Path: "/sub", Status: 200})
	lb.RecordRequest(LogEntry{Method: "GET", Path: "/missing", Status: 404})
	ts := newTestServer(t, func(c *Config) { c.LogBuffer = lb })

	status, _, body := doGet(t, ts.URL+"/api/logs?kind=request&level=warn", "", "")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var resp struct {
		Logs      []LogEntry     `json:"logs"`
		Counts    map[string]int `json:"counts"`
		StartedAt string         `json:"startedAt"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("解析响应: %v body=%s", err, body)
	}
	if len(resp.Logs) != 1 || resp.Logs[0].Path != "/missing" {
		t.Fatalf("过滤结果不符: %+v", resp.Logs)
	}
	if resp.Counts["request"] != 2 || resp.Counts["program"] != 2 {
		t.Fatalf("counts 不符: %+v", resp.Counts)
	}
	if resp.StartedAt == "" {
		t.Fatal("startedAt 为空，前端无法在重启后重置 since 游标")
	}

	if st, _, _ := doGet(t, ts.URL+"/api/logs?limit=0", "", ""); st != http.StatusOK {
		t.Errorf("limit=0 应按默认处理，status=%d", st)
	}
	for _, path := range []string{
		"/api/logs?kind=bogus",
		"/api/logs?level=bogus",
		"/api/logs?limit=abc",
		"/api/logs?limit=1001",
	} {
		if st, _, _ := doGet(t, ts.URL+path, "", ""); st != http.StatusBadRequest {
			t.Errorf("%s status=%d，want 400", path, st)
		}
	}
}
