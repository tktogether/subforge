package api

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/config"
	"github.com/tktogether/subforge/internal/convert"
	"github.com/tktogether/subforge/internal/store"
)

const snellV6Source = `proxies:
  - name: snell-v6
    type: snell
    server: 203.0.113.10
    port: 8893
    psk: psk123456
    version: 6
    udp: true
  - name: snell-v4
    type: snell
    server: 203.0.113.11
    port: 8893
    psk: psk123456
    version: 4
    udp: true
  - name: ss-ok
    type: ss
    server: 203.0.113.12
    port: 8388
    cipher: aes-256-gcm
    password: pass123456
`

// fixedUpstream 起一个吐固定正文的假上游。
func fixedUpstream(t *testing.T, body string) string {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(up.Close)
	return up.URL + "/sub"
}

// decodeShareLinkSub 解出 base64 分享链接订阅的明文。
func decodeShareLinkSub(t *testing.T, body string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		t.Fatalf("订阅不是 base64: %v；body=%q", err, body)
	}
	return string(raw)
}

// TestSubscribeUAInfersTarget 回归：/subscribe 以前完全忽略 UA，v2rayNG 拉到的是
// Clash YAML，客户端显示订阅失败。未显式配置 target 时应按 UA 推断（与 /sub 一致）。
func TestSubscribeUAInfersTarget(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}

	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("v2rayNG status=%d body=%s", status, body)
	}
	plain := decodeShareLinkSub(t, body)
	if !strings.Contains(plain, "vmess://") {
		t.Fatalf("v2rayNG UA 应拿到分享链接订阅，实际 body=%q", plain)
	}
	if strings.Contains(plain, "proxies:") {
		t.Fatal("v2rayNG UA 不应再拿到 Clash YAML")
	}

	// FlClash 的 UA 含 "Clash"，推断结果仍是默认 clash.meta，应继续拿 YAML。
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-1", "FlClash/0.8.89", "")
	if status != http.StatusOK {
		t.Fatalf("FlClash status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("FlClash UA 应拿到 Clash YAML，实际 body=%q", body)
	}
}

// TestSubscribeExplicitTargetBeatsUA query target 永远最高；令牌/方案的
// 非默认 target 是管理员刻意指定，UA 不覆盖；令牌里的 clash.meta 只是默认值，
// 允许 UA 按客户端格式覆盖。
func TestSubscribeExplicitTargetBeatsUA(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}
	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1&target=clash.meta", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("query target status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("query target=clash.meta 应压过 v2rayNG UA，实际 body=%q", body)
	}

	// 令牌字段是非默认 target：v2rayNG UA 也要拿到 sing-box。
	if err := mgr.CreateSubToken(ctx, "sub-token-2", "测试2", "sing-box", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token2: %v", err)
	}
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-2", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("token sing-box status=%d body=%s", status, body)
	}
	if !strings.Contains(body, `"outbounds"`) {
		t.Fatalf("令牌 target=sing-box 应压过 v2rayNG UA，实际 body=%q", body)
	}

	// 令牌字段写的是默认值 clash.meta：允许 v2rayNG UA 覆盖成 v2rayn，
	// 否则同一令牌下 v2rayNG 永远解析失败。
	if err := mgr.CreateSubToken(ctx, "sub-token-3", "测试3", "clash.meta", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token3: %v", err)
	}
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-3", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("token clash.meta + v2rayNG status=%d body=%s", status, body)
	}
	if plain := decodeShareLinkSub(t, body); !strings.Contains(plain, "vmess://") {
		t.Fatalf("令牌 target=clash.meta 应允许 v2rayNG UA 覆盖成 v2rayn，实际 body=%q", body)
	}
	// FlClash UA 下同一个令牌仍应是 YAML。
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-3", "FlClash/0.8.89", "")
	if status != http.StatusOK || !strings.Contains(body, "proxies:") {
		t.Fatalf("同一令牌 FlClash 应拿到 YAML，status=%d body=%q", status, body)
	}

	// 默认值的别名（clash/mihomo/yaml…）同样视同默认，允许 UA 覆盖。
	if err := mgr.CreateSubToken(ctx, "sub-token-4", "测试4", "clash", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token4: %v", err)
	}
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-4", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("token clash alias status=%d body=%s", status, body)
	}
	if plain := decodeShareLinkSub(t, body); !strings.Contains(plain, "vmess://") {
		t.Fatalf("令牌 target=clash 应视同默认并允许 v2rayNG UA 覆盖，实际 body=%q", body)
	}
}

// TestSubscribeUnsupportedUAKeepsDefault 识别得出但没有渲染器的 UA（Stash 等）
// 不能把订阅端点打成 501，继续走默认 Clash 回落链。
func TestSubscribeUnsupportedUAKeepsDefault(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}
	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "Stash/2.5.0", "")
	if status != http.StatusOK {
		t.Fatalf("Stash UA status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("Stash UA 应回落 clash.meta，实际 body=%q", body)
	}
}

// TestSubscribeUATargetDoesNotTouchArtifact UA 推断出的非默认 target 不能命中
// 也不能回填预生成产物：产物是按令牌默认 target（clash.meta）构建的，若被
// v2rayNG 的 base64 正文覆盖，FlClash 下次拉取会直接拿到错误格式。
func TestSubscribeUATargetDoesNotTouchArtifact(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}

	// 第一次用无法识别的 UA 拉取：实时编译并回填 YAML 产物（UA 推断目标的
	// 请求按设计不回填，否则会把产物覆盖成该客户端的格式）。
	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "curl/8.0", "")
	if status != http.StatusOK || !strings.Contains(body, "proxies:") {
		t.Fatalf("默认拉取 status=%d body=%q", status, body)
	}
	art, err := mgr.DB().GetSubArtifact(ctx, "sub-token-1")
	if err != nil || art == nil {
		t.Fatalf("预期已回填产物: art=%v err=%v", art, err)
	}
	if !strings.Contains(string(art.Body), "proxies:") {
		t.Fatalf("产物应是 Clash YAML，实际前 64 字节 %q", previewBytes(art.Body, 64))
	}
	if art.Target != "clash.meta" {
		t.Fatalf("产物 target = %q，want clash.meta", art.Target)
	}

	// 给产物正文加一个标记并重存：FlClash 命中产物时必须原样带回它；
	// 实时重编译的 body 不会含这个标记，能区分「命中」与「碰巧 ETag 相同」。
	art.Body = append(append([]byte{}, art.Body...), []byte("\n# artifact-hit-marker\n")...)
	art.ETag = computeBodyETag(art.Body)
	if err := mgr.SaveSubArtifact(ctx, *art); err != nil {
		t.Fatalf("重存带标记产物: %v", err)
	}

	// FlClash UA 推断结果等于默认 target，必须继续命中产物（不能因为 UA 匹配
	// 就一律绕开预生成缓存）。
	_, hdrFl, bodyFl := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "FlClash/0.8.89", "")
	if got := hdrFl.Get("ETag"); got != art.ETag {
		t.Fatalf("FlClash UA 未命中产物：ETag=%q，产物 ETag=%q", got, art.ETag)
	}
	if !strings.Contains(bodyFl, "artifact-hit-marker") {
		t.Fatal("FlClash UA 未命中产物：响应正文没有刷新后的标记")
	}

	// v2rayNG UA 拉取：必须实时出分享链接，且不得覆盖产物。
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-1", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("v2rayNG status=%d body=%s", status, body)
	}
	if plain := decodeShareLinkSub(t, body); !strings.Contains(plain, "vmess://") {
		t.Fatalf("v2rayNG 应拿到分享链接，实际 %q", plain)
	}
	art, err = mgr.DB().GetSubArtifact(ctx, "sub-token-1")
	if err != nil || art == nil {
		t.Fatalf("产物不应被删除: art=%v err=%v", art, err)
	}
	if !strings.Contains(string(art.Body), "proxies:") {
		t.Fatalf("产物被 v2rayNG 的正文覆盖了，前 64 字节 %q", previewBytes(art.Body, 64))
	}
}

// TestSubscribeClashSkipsSnellV6 端到端：机场源里的 Snell v6 节点在 Clash 产物中
// 被跳过，其余节点保留。否则旧版 mihomo（<1.19.34）加载整份配置会报
// `snell version error: 6`。
func TestSubscribeClashSkipsSnellV6(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixedUpstream(t, snellV6Source), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}
	status, hdr, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "FlClash/0.8.89", "")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	if got := hdr.Get("X-Convert-Skipped"); got != "1" {
		t.Fatalf("X-Convert-Skipped = %q，want 1", got)
	}
	if strings.Contains(body, "snell-v6") {
		t.Fatal("Clash 产物仍包含 snell-v6")
	}
	for _, want := range []string{"snell-v4", "ss-ok"} {
		if !strings.Contains(body, want) {
			t.Fatalf("产物缺少兼容节点 %q", want)
		}
	}
}

// TestSubscribeUAOverridesTemplateTarget 锁定与 /sub 一致的口径：UA 命中后
// 视为客户端明确要该格式，压过模板 [common] target。产物按 target 比对，
// 因此 FlClash 不会拿到模板 target=v2rayn 的 base64 产物。
func TestSubscribeUAOverridesTemplateTarget(t *testing.T) {
	tpl, err := config.LoadBody([]byte("[common]\ntarget=v2rayn\n"), "test")
	if err != nil {
		t.Fatalf("加载模板: %v", err)
	}
	ts, mgr := uiSubServerCfg(t, func(cfg *Config) {
		cfg.Engine.BaseTemplate = func() *config.Template { return tpl }
	})
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "sub-token-1", "测试", "", "", "", "", ""); err != nil {
		t.Fatalf("插入 sub token: %v", err)
	}

	// 先用无 UA 的请求把模板 target（v2rayn）产物建出来。
	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-1", "curl/8.0", "")
	if status != http.StatusOK {
		t.Fatalf("curl status=%d body=%s", status, body)
	}
	if plain := decodeShareLinkSub(t, body); !strings.Contains(plain, "vmess://") {
		t.Fatalf("无 UA 请求应走模板 target=v2rayn，实际 body=%q", plain)
	}
	art, err := mgr.DB().GetSubArtifact(ctx, "sub-token-1")
	if err != nil || art == nil || art.Target != "v2rayn" {
		t.Fatalf("产物应记录 target=v2rayn: art=%+v err=%v", art, err)
	}

	// FlClash UA 推断出 clash.meta：压过模板 target，且不能命中 v2rayn 产物。
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-1", "FlClash/0.8.89", "")
	if status != http.StatusOK {
		t.Fatalf("FlClash status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("FlClash UA 应压过模板 target=v2rayn 拿到 Clash YAML，实际 body=%q", body)
	}
}

// TestSubscribeProfileTargetBeatsUA 方案的非默认 target 是显式配置，优先于 UA；
// 方案里的 clash.meta 只是默认值，允许 UA 按客户端格式覆盖。
func TestSubscribeProfileTargetBeatsUA(t *testing.T) {
	ts, mgr := uiSubServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	mkProfile := func(name, target, token string) {
		t.Helper()
		p, err := mgr.AddProfile(ctx, name, "", "", "", true, 0)
		if err != nil {
			t.Fatalf("插入方案 %s: %v", name, err)
		}
		if err := mgr.SetProfileRenderOptions(ctx, p.ID, &target, nil, nil); err != nil {
			t.Fatalf("设置方案 target: %v", err)
		}
		if err := mgr.CreateSubTokenWithProfile(ctx, token, name, "", "", "", "", "", p.ID); err != nil {
			t.Fatalf("插入绑定令牌: %v", err)
		}
	}

	// 非默认 target（sing-box）不被 UA 覆盖。
	mkProfile("强制 sing-box", "sing-box", "sub-token-sb")
	status, _, body := doGet(t, ts.URL+"/subscribe?token=sub-token-sb", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("sing-box status=%d body=%s", status, body)
	}
	if !strings.Contains(body, `"outbounds"`) {
		t.Fatalf("方案 target=sing-box 应压过 v2rayNG UA，实际 body=%q", body)
	}

	// 默认 target（clash.meta）允许 v2rayNG UA 覆盖成 v2rayn。
	mkProfile("默认 YAML", "clash.meta", "sub-token-cm")
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-cm", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("clash.meta status=%d body=%s", status, body)
	}
	if plain := decodeShareLinkSub(t, body); !strings.Contains(plain, "vmess://") {
		t.Fatalf("方案 target=clash.meta 应允许 v2rayNG UA 覆盖成 v2rayn，实际 body=%q", body)
	}

	// 令牌写默认值、方案写非默认 target：令牌默认值视同未指定，方案的非默认
	// target 生效（与文档「令牌/方案的非默认 target」一致）。
	p, err := mgr.AddProfile(ctx, "方案 sing-box", "", "", "", true, 0)
	if err != nil {
		t.Fatalf("插入方案: %v", err)
	}
	sb := "sing-box"
	if err := mgr.SetProfileRenderOptions(ctx, p.ID, &sb, nil, nil); err != nil {
		t.Fatalf("设置方案 target: %v", err)
	}
	if err := mgr.CreateSubTokenWithProfile(ctx, "sub-token-sb2", "令牌默认值", "clash.meta", "", "", "", "", p.ID); err != nil {
		t.Fatalf("插入绑定令牌: %v", err)
	}
	status, _, body = doGet(t, ts.URL+"/subscribe?token=sub-token-sb2", "v2rayNG/1.9.16", "")
	if status != http.StatusOK {
		t.Fatalf("token default + profile sing-box status=%d body=%s", status, body)
	}
	if !strings.Contains(body, `"outbounds"`) {
		t.Fatalf("方案的非默认 target=sing-box 应生效，实际 body=%q", body)
	}
}

// TestArtifactMatchesTarget 直测产物目标比对：显式目标必须一致，模板链
// 请求（目标未显式）直接放行，历史空 target 只在默认格式下保守命中。
func TestArtifactMatchesTarget(t *testing.T) {
	cases := []struct {
		name      string
		stored    string
		requested string
		specified bool
		fromUA    bool
		want      bool
	}{
		{"模板链未显式指定", "whatever", "clash.meta", false, false, true},
		{"目标一致", "v2rayn", "v2rayn", true, true, true},
		{"目标不一致", "clash.meta", "v2rayn", true, true, false},
		{"空目标按默认", "clash.meta", "", true, false, true},
		{"历史空 target 显式默认格式", "", "clash.meta", true, false, true},
		{"历史空 target 但 UA 推断", "", "clash.meta", true, true, false},
		{"历史空 target 非默认格式", "", "v2rayn", true, true, false},
		{"Clash 别名归一", "clash", "clash.meta", true, true, true},
		{"Surge 别名归一", "surge4", "surge", true, true, true},
		{"Quantumult X 别名归一", "quantumultx", "quanx", true, true, true},
		{"v2ray 与 v2rayn 不合并", "v2ray", "v2rayn", true, true, false},
	}
	for _, c := range cases {
		b := &subBuild{Params: convert.Params{Target: c.requested, TargetSpecified: c.specified}, TargetFromUA: c.fromUA}
		art := &store.SubArtifact{Target: c.stored}
		if got := artifactMatchesTarget(art, b); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if artifactMatchesTarget(nil, &subBuild{}) {
		t.Error("nil 产物不应命中")
	}
}

func previewBytes(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}
