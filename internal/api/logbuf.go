// Package api — 日志环形缓冲区，供 /api/logs 读取。
//
// 请求日志与程序日志分两路保存：
//   - 请求日志由 requestLogger 写入结构化字段（方法、路径、状态、耗时、客户端…）；
//   - 程序日志由 log.Logger 的 io.Writer 写入（机场拉取、订阅重建、告警等）。
//
// 两路共用同一个递增 ID 与独立的容量配额：请求量大时不会把程序日志挤掉，
// /api/logs?since= 仍能按全局 ID 增量读取。
package api

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 日志分类与级别常量；API 查询参数与前端共用同一组字符串。
const (
	LogKindRequest = "request"
	LogKindProgram = "program"

	LogLevelInfo  = "info"
	LogLevelWarn  = "warn"
	LogLevelError = "error"
)

// 缓冲区容量与单条字段上限。程序/请求各保留 500 条，合计 1000 条；
// 单条文本有上限，避免攻击者在未鉴权请求里用超长 UA/路径放大内存。
const (
	logChannelCapacity = 500
	logQueryDefault    = 200
	logQueryMax        = 1000

	maxProgramLine  = 4096
	maxRequestLine  = 2048
	maxLogPath      = 1024
	maxLogUA        = 512
	maxLogRID       = 128
	maxLogMethod    = 32
	maxLogComponent = 64
)

// LogEntry 是一条捕获的日志。
//
// Kind=request 时使用 Method/Path/Status/DurationMs/Bytes/ClientIP/UserAgent/
// RequestID/Format/Nodes/Skipped 等结构化字段；Kind=program 时使用 Component
// 与 Line。Line 始终保留一条可复制、可搜索的完整文本，兼容旧字段。
type LogEntry struct {
	ID        int64  `json:"id"`
	Ts        string `json:"ts"`
	Kind      string `json:"kind"`
	Level     string `json:"level"`
	Line      string `json:"line"`
	Component string `json:"component,omitempty"`

	Method     string  `json:"method,omitempty"`
	Path       string  `json:"path,omitempty"`
	Status     int     `json:"status,omitempty"`
	DurationMs float64 `json:"durationMs,omitempty"`
	Bytes      int     `json:"bytes,omitempty"`
	ClientIP   string  `json:"clientIp,omitempty"`
	UserAgent  string  `json:"userAgent,omitempty"`
	RequestID  string  `json:"requestId,omitempty"`
	Format     string  `json:"format,omitempty"`
	Nodes      int     `json:"nodes,omitempty"`
	Skipped    int     `json:"skipped,omitempty"`
}

// LogBuffer 是一个并发安全的双通道日志 ring buffer。
// 它实现了 io.Writer（写程序日志），请求日志走 RecordRequest。
type LogBuffer struct {
	mu         sync.RWMutex
	program    []LogEntry
	requests   []LogEntry
	nextID     int64
	maxProgram int
	maxRequest int
}

// NewLogBuffer 构造一个两个通道各保留 max 条的缓冲区；max<=0 时取默认 500。
func NewLogBuffer(max int) *LogBuffer {
	if max <= 0 {
		max = logChannelCapacity
	}
	return &LogBuffer{maxProgram: max, maxRequest: max}
}

var (
	logURLRe        = regexp.MustCompile(`(?i)(?:https?|ss|ssr|vmess|vless|trojan|hysteria2?|tuic|anytls|socks5?)://[^\s"'<>]+`)
	logEncodedURLRe = regexp.MustCompile(`(?i)(?:https?|ss|ssr|vmess|vless|trojan|hysteria2?|tuic|anytls|socks5?)%3A%2F%2F[^\s"'<>]+`)
	logSecretKVRe   = regexp.MustCompile(`(?i)\b(access_token|token|key|password|passwd|secret|sign|auth|psk|uuid)(?:=|%3D)[^&\s"']+`)
	logTokenPathRe  = regexp.MustCompile(`(?i)(/api/tokens/)[^/\s"']+`)
)

// redactLogText 在日志进入可回读缓冲区前抹掉 URL、常见凭据键值与
// /api/tokens/{token} 路径。控制台 stderr 仍保留原文供运维排障；
// 这里保护的是可能被无鉴权读取的 /api/logs。
func redactLogText(s string) string {
	s = logEncodedURLRe.ReplaceAllString(s, "[redacted-url]")
	s = logURLRe.ReplaceAllString(s, "[redacted-url]")
	s = logSecretKVRe.ReplaceAllString(s, "$1=***")
	s = logTokenPathRe.ReplaceAllString(s, "$1***")
	return s
}

// truncateLogText 按字符数截断，避免超长 UA/路径/日志行放大内存。
func truncateLogText(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// programTimestampRe 匹配 log.Logger 默认 flags 写出的日期时间前缀。
// 缓冲区自己记 Ts，正文不再重复时间；去掉后组件标记 [serve] 才能出现在行首。
var programTimestampRe = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)?\s?`)

// Write 实现 io.Writer：把一段日志追加进程序日志通道。log.Logger 每次只写一行
// （带尾部换行），这里 TrimRight 一下整行存下来。
func (b *LogBuffer) Write(p []byte) (int, error) {
	line := programTimestampRe.ReplaceAllString(strings.TrimRight(string(p), "\n"), "")
	line = truncateLogText(redactLogText(line), maxProgramLine)
	if strings.TrimSpace(line) == "" {
		return len(p), nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	component := truncateLogText(programComponent(line), maxLogComponent)
	b.program = append(b.program, LogEntry{
		ID:        b.nextID,
		Ts:        time.Now().UTC().Format(time.RFC3339Nano),
		Kind:      LogKindProgram,
		Level:     programLevel(line),
		Line:      line,
		Component: component,
	})
	if len(b.program) > b.maxProgram {
		b.program = b.program[len(b.program)-b.maxProgram:]
	}
	return len(p), nil
}

// RecordRequest 追加一条请求日志；ID 与时间由缓冲区统一分配。
// 调用方只需填结构化字段与 Line。
func (b *LogBuffer) RecordRequest(e LogEntry) {
	// 请求日志也可能被无鉴权客户端构造：路径、UA、请求 ID 与摘要统一脱敏并截断。
	e.Method = truncateLogText(redactLogText(e.Method), maxLogMethod)
	e.Path = truncateLogText(redactLogText(e.Path), maxLogPath)
	e.UserAgent = truncateLogText(redactLogText(e.UserAgent), maxLogUA)
	e.RequestID = truncateLogText(redactLogText(e.RequestID), maxLogRID)
	e.ClientIP = truncateLogText(redactLogText(e.ClientIP), 64)
	e.Format = truncateLogText(redactLogText(e.Format), 64)
	if e.Line == "" {
		e.Line = requestLine(e)
	} else {
		e.Line = redactLogText(e.Line)
	}
	e.Line = truncateLogText(e.Line, maxRequestLine)

	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	e.ID = b.nextID
	e.Ts = time.Now().UTC().Format(time.RFC3339Nano)
	e.Kind = LogKindRequest
	if e.Level == "" {
		e.Level = levelForStatus(e.Status)
	}
	b.requests = append(b.requests, e)
	if len(b.requests) > b.maxRequest {
		b.requests = b.requests[len(b.requests)-b.maxRequest:]
	}
}

// Counts 返回两个通道当前保留的条数（不受查询过滤影响）。
func (b *LogBuffer) Counts() (requests, program int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.requests), len(b.program)
}

// Since 返回 ID 大于 since 的条目（含两类），最多 limit 条，按 ID 升序。
// 保留该签名供旧调用方使用；需要过滤时用 Query。
func (b *LogBuffer) Since(since int64, limit int) []LogEntry {
	return b.Query(since, limit, "all", "all")
}

// Query 按分类、级别与增量 ID 查询日志。kind 支持 all/request/program，
// level 支持 all/info/warn/error。结果按 ID 升序，最多 limit 条（默认 200，
// 上限 1000）。非法值按 all 处理，HTTP 层会先做参数校验。
func (b *LogBuffer) Query(since int64, limit int, kind, level string) []LogEntry {
	if limit <= 0 {
		limit = logQueryDefault
	}
	if limit > logQueryMax {
		limit = logQueryMax
	}
	kind = normalizeLogKind(kind)
	level = normalizeLogLevel(level)

	b.mu.RLock()
	all := make([]LogEntry, 0, len(b.program)+len(b.requests))
	if kind == "all" || kind == LogKindProgram {
		all = append(all, b.program...)
	}
	if kind == "all" || kind == LogKindRequest {
		all = append(all, b.requests...)
	}
	b.mu.RUnlock()

	out := make([]LogEntry, 0, limit)
	for _, e := range all {
		if e.ID <= since {
			continue
		}
		if level != "all" && e.Level != level {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// All 返回全部程序日志（按 ID 升序）。保留给后台任务测试断言程序日志使用；
// 请求日志请用 Query(kind=request) 或 AllRequests。
func (b *LogBuffer) All() []LogEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]LogEntry, len(b.program))
	copy(out, b.program)
	return out
}

// AllRequests 返回全部请求日志（按 ID 升序），供测试与调试使用。
func (b *LogBuffer) AllRequests() []LogEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]LogEntry, len(b.requests))
	copy(out, b.requests)
	return out
}

func normalizeLogKind(v string) string {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case LogKindRequest, LogKindProgram:
		return s
	default:
		return "all"
	}
}

func normalizeLogLevel(v string) string {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case LogLevelInfo, LogLevelWarn, LogLevelError:
		return s
	default:
		return "all"
	}
}

// levelForStatus 按 HTTP 状态码给请求分级：5xx 错误、4xx 警告、其余信息。
func levelForStatus(status int) string {
	switch {
	case status >= 500:
		return LogLevelError
	case status >= 400:
		return LogLevelWarn
	default:
		return LogLevelInfo
	}
}

// programLevel 从没有级别字段的普通日志文本推断级别。
// 先判错误，再判警告；中文"失败"多为降级/部分失败，归警告而不是错误。
func programLevel(line string) string {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "panic"), strings.Contains(l, "fatal"), strings.Contains(l, "error"), strings.Contains(l, "错误"):
		return LogLevelError
	case strings.Contains(l, "warn"), strings.Contains(l, "警告"), strings.Contains(l, "降级"),
		strings.Contains(l, "失败"), strings.Contains(l, "忽略"), strings.Contains(l, "skip"),
		strings.Contains(l, "跳过/"), strings.Contains(l, "跳过该"), strings.Contains(l, "跳过 "):
		return LogLevelWarn
	default:
		return LogLevelInfo
	}
}

// programComponent 提取日志行开头的 [组件] 标记（如 [subscribe] / [serve]）。
func programComponent(line string) string {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[") {
		return ""
	}
	if i := strings.IndexByte(s, ']'); i > 1 {
		return s[1:i]
	}
	return ""
}

// requestLine 生成请求日志的可复制文本摘要（结构化字段仍完整保留）。
func requestLine(e LogEntry) string {
	var b strings.Builder
	b.WriteString(e.Method)
	b.WriteByte(' ')
	b.WriteString(e.Path)
	b.WriteString(" -> ")
	b.WriteString(strconv.Itoa(e.Status))
	b.WriteString(" (")
	if e.DurationMs > 0 {
		b.WriteString(fmt.Sprintf("%.1fms, ", e.DurationMs))
	}
	b.WriteString(strconv.Itoa(e.Bytes))
	b.WriteString(" B")
	if e.RequestID != "" {
		b.WriteString(", rid=")
		b.WriteString(e.RequestID)
	}
	b.WriteByte(')')
	if e.ClientIP != "" {
		b.WriteString(" ip=")
		b.WriteString(e.ClientIP)
	}
	if e.UserAgent != "" {
		b.WriteString(" ua=\"")
		b.WriteString(e.UserAgent)
		b.WriteByte('"')
	}
	if e.Format != "" {
		b.WriteString(" format=")
		b.WriteString(e.Format)
	}
	if e.Nodes > 0 {
		b.WriteString(" nodes=")
		b.WriteString(strconv.Itoa(e.Nodes))
	}
	if e.Skipped > 0 {
		b.WriteString(" skipped=")
		b.WriteString(strconv.Itoa(e.Skipped))
	}
	return b.String()
}
