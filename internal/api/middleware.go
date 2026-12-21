// 中间件：请求 ID、日志、令牌鉴权与统一响应头。
package api

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"
)

// responseHeaders 给每个响应加上固定的元信息。
// Cache-Control 是 no-store：转换结果里通常带着节点凭证，不该被代理或浏览器落盘。
func responseHeaders(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Server", name)
			next.ServeHTTP(w, r)
		})
	}
}

// requestLogger 把每个请求记成一条结构化请求日志，并同时写一行到控制台。
//
// 请求日志只进 LogBuffer 的 request 通道，不再混进程序日志；控制台仍保留一行
// 便于运维 tail -f。响应完成后从响应头补抓转换格式/节点数/跳过数，让日志页
// 能直接看到「这个请求实际产出了什么」。
func requestLogger(console *log.Logger, buf *LogBuffer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			// chi 的 RequestID 只把 ID 放进 context，不会写回请求头，所以必须从 context 取。
			// 在 handler 写出任何字节之前设置，否则 Header().Set 是空操作。
			id := chimw.GetReqID(r.Context())
			if id == "" {
				id = r.Header.Get("X-Request-ID")
			}
			if id != "" {
				w.Header().Set("X-Request-ID", id)
			}

			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			// defer 保证 panic/ErrAbortHandler 中止的请求也留下记录；
			// Recoverer 在 requestLogger 内侧，会把 500 写到 rec 上。
			defer func() {
				duration := time.Since(start)
				entry := LogEntry{
					Kind:       LogKindRequest,
					Method:     r.Method,
					Path:       redactPath(r.URL.Path),
					Status:     rec.status,
					DurationMs: float64(duration.Nanoseconds()) / 1e6,
					Bytes:      rec.bytes,
					ClientIP:   clientIP(r),
					UserAgent:  r.UserAgent(),
					RequestID:  id,
					Format:     rec.Header().Get("X-Convert-Format"),
				}
				entry.Level = levelForStatus(rec.status)
				if n, err := strconv.Atoi(rec.Header().Get("X-Node-Count")); err == nil {
					entry.Nodes = n
				}
				if n, err := strconv.Atoi(rec.Header().Get("X-Convert-Skipped")); err == nil {
					entry.Skipped = n
				}
				entry.Line = requestLine(entry)

				if buf != nil && shouldRecordRequest(r) {
					buf.RecordRequest(entry)
				}
				if console != nil && shouldPrintConsole(r, rec.status) {
					console.Println(entry.Line)
				}
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// shouldPrintConsole 过滤高频低价值噪音路径的正常响应（<400），避免撑爆 Docker json-file 日志；
// 错误响应（>=400）与业务请求始终打印到控制台。
func shouldPrintConsole(r *http.Request, status int) bool {
	if status >= http.StatusBadRequest {
		return true
	}
	path := r.URL.Path
	if strings.HasPrefix(path, "/assets/") || path == "/favicon.ico" || path == "/favicon.svg" {
		return false
	}
	switch path {
	case "/healthz", "/api/logs", "/api/version", "/api/metrics":
		return false
	}
	return true
}

// shouldRecordRequest 过滤低价值请求：静态资源、健康探针、日志轮询自身。
// 这些请求仍写控制台，但不进内存请求日志，避免把 /sub、/subscribe 等真正
// 需要排障的请求挤出缓冲区。
func shouldRecordRequest(r *http.Request) bool {
	path := r.URL.Path
	if strings.HasPrefix(path, "/assets/") || path == "/favicon.ico" || path == "/favicon.svg" {
		return false
	}
	if strings.HasPrefix(path, "/debug/pprof") {
		return false
	}
	// 控制台页面导航（Accept: text/html）只产生静态资源与 SPA 外壳请求，
	// 对排障价值低；但浏览器直接打开 /sub、/subscribe 或数据 API 时同样带
	// text/html，这些请求必须保留。
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") && !isDataRequestPath(path) {
		return false
	}
	switch path {
	case "/healthz", "/api/logs", "/api/version", "/api/metrics":
		return false
	}
	return true
}

// isDataRequestPath 判断路径是否是需要保留在请求日志里的数据入口
// （转换、订阅、控制台 API 与规则集），而不是 SPA 页面外壳。
func isDataRequestPath(path string) bool {
	switch {
	case path == "/sub" || strings.HasPrefix(path, "/sub/"):
		return true
	case path == "/subscribe" || path == "/version" || path == "/getruleset" || path == "/inspect":
		return true
	case strings.HasPrefix(path, "/api/"):
		return true
	default:
		return false
	}
}

// statusRecorder 捕获状态码与写出字节数。
type statusRecorder struct {
	http.ResponseWriter
	status    int
	bytes     int
	wroteOnce bool
}

// WriteHeader 只透传第一次调用；超时中间件在 handler 返回后可能再写一次，
// 忽略掉以免日志里出现 superfluous WriteHeader 的告警。
func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteOnce {
		return
	}
	r.wroteOnce = true
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Unwrap 让 http.ResponseController、Flush 与 Hijack 能穿透到原始 writer。
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// auth 在校验令牌时逐个请求取当前值，因此令牌可以在运行期热更换。
// 令牌可以走 Authorization: Bearer、X-Token 头，或 query 的 token（subconverter 习惯）。
func auth(tokenFor func() string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := tokenFor()
			if token == "" {
				next.ServeHTTP(w, r)
				return
			}
			if tokenMatch(token, presented(r)) {
				next.ServeHTTP(w, r)
				return
			}
			reqID := chimw.GetReqID(r.Context())
			if reqID == "" {
				reqID = r.Header.Get("X-Request-ID")
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="subforge"`)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":      "缺少或错误的访问令牌",
				"code":       "unauthorized",
				"request_id": reqID,
			})
		})
	}
}

// presented 取出客户端提供的令牌，优先级：Authorization > X-Token > query。
func presented(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, rest, ok := strings.Cut(h, " ")
		if ok && strings.EqualFold(scheme, "Bearer") {
			return strings.TrimSpace(rest)
		}
		return h
	}
	if v := r.Header.Get("X-Token"); v != "" {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

// tokenMatch 恒定时间比较，避免按字节提前退出泄漏令牌长度。
func tokenMatch(expected, got string) bool {
	return subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// clientIP 取请求来源 IP：优先拆 RemoteAddr 的 host:port（兼容 IPv6）。
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
