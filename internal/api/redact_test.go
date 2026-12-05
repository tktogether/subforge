package api

import (
	"net/url"
	"strings"
	"testing"
)

// TestRedactURI 覆盖查询参数里的嵌套订阅 URL、顶层 token 与路径 token。
func TestRedactURI(t *testing.T) {
	inner := "https://sub.example.com/api/v1/client/subscribe?token=SECRET-URL&key=SECRET-KEY"
	raw := "/sub?url=" + url.QueryEscape(inner) + "&token=SECRET-TOP&insert=" + url.QueryEscape("http://b.example.com/sub?token=SECRET-INS")
	got := redactURI(raw)
	for _, secret := range []string{"SECRET-URL", "SECRET-KEY", "SECRET-TOP", "SECRET-INS"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redactURI 泄露 %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "sub.example.com") {
		t.Fatalf("应保留来源主机便于排障: %s", got)
	}
	if got := redactURI("/api/tokens/SECRET-PATH?x=1"); strings.Contains(got, "SECRET-PATH") {
		t.Fatalf("路径令牌未脱敏: %s", got)
	}
}

// TestRedactURLValues 覆盖多来源分隔与非法值兜底。
func TestRedactURLValues(t *testing.T) {
	got := redactURLValues("https://a.example.com/sub?token=x|ss://user:pass@b.example.com:8388#n;not-a-url")
	if strings.Contains(got, "token=x") || strings.Contains(got, "user:pass") || strings.Contains(got, "not-a-url") {
		t.Fatalf("URL 列表未完全脱敏: %s", got)
	}
	if !strings.Contains(got, "https://a.example.com/***") || !strings.Contains(got, "ss://b.example.com:8388/***") {
		t.Fatalf("主机保留口径不符: %s", got)
	}
}

// TestLogBufferRedactsEncodedSecret 覆盖请求 URI 百分号编码后的嵌套 URL 与 token。
func TestLogBufferRedactsEncodedSecret(t *testing.T) {
	lb := NewLogBuffer(10)
	lb.Write([]byte("rid=1 GET /sub?url=http%3A%2F%2F127.0.0.1%3A1%2Fsub%3Ftoken%3DSECRET-ENC%26key%3DSECRET-KEY -> 502\n"))
	line := lb.All()[0].Line
	if strings.Contains(line, "SECRET-ENC") || strings.Contains(line, "SECRET-KEY") {
		t.Fatalf("编码 URL 中的凭据未脱敏: %s", line)
	}
	if !strings.Contains(line, "[redacted-url]") {
		t.Fatalf("编码 URL 未替换为占位符: %s", line)
	}
}
