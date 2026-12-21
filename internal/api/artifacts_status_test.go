package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tktogether/subforge/internal/fetch"
)

func TestAPIArtifactsStatus_RedactedAndAccurate(t *testing.T) {
	ts, srv, mgr := profileServer(t)
	ctx := context.Background()

	secretURL := fixtureURL(t) + "?secret_key=VERY_SECRET_KEY_12345"
	if _, err := mgr.AddAirport(ctx, "主机场", secretURL, "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	secretToken := "super-secret-sub-token-987654"
	if err := mgr.CreateSubToken(ctx, secretToken, "主令牌", "", "", "", "", ""); err != nil {
		t.Fatalf("CreateSubToken: %v", err)
	}
	// 先建一次产物。
	srv.rebuildArtifacts(ctx)

	// 往 fetch.Cache 写入一条缓存文件以便验证统计字段。
	cacheDir := t.TempDir()
	c, err := fetch.Open(cacheDir)
	if err != nil {
		t.Fatalf("fetch.Open: %v", err)
	}
	srv.engine.Fetcher = fetch.New(fetch.WithCache(c))
	// 配置 token 函数以验证 auth_enabled。
	srv.cfg.Token = func() string { return "admin-tok" }
	// 重新构造路由以便带上 token 鉴权。
	ts2 := httptest.NewServer(srv.Routes())
	defer ts2.Close()

	status, _, raw := doGet(t, ts2.URL+"/api/artifacts/status", "", "admin-tok")
	_ = ts
	if status != http.StatusOK {
		t.Fatalf("status = %d, body=%s", status, raw)
	}
	// 严禁泄露完整订阅 URL 或原始 sub_token。
	if strings.Contains(raw, "VERY_SECRET_KEY_12345") || strings.Contains(raw, secretURL) {
		t.Fatalf("status 响应泄露了订阅 URL: %s", raw)
	}
	if strings.Contains(raw, secretToken) {
		t.Fatalf("status 响应泄露了原始 sub_token: %s", raw)
	}

	var resp struct {
		Enabled           bool  `json:"enabled"`
		Version           int64 `json:"version"`
		RefreshMinutes    int   `json:"refresh_minutes"`
		AuthEnabled       bool  `json:"auth_enabled"`
		OrphanSourceCache int64 `json:"orphan_source_cache"`
		FetchCache        struct {
			Files int   `json:"files"`
			Bytes int64 `json:"bytes"`
		} `json:"fetch_cache"`
		Storage struct {
			DBBytes       int64 `json:"db_bytes"`
			WALBytes      int64 `json:"wal_bytes"`
			SchemaVersion int   `json:"schema_version"`
		} `json:"storage"`
		Airports []struct {
			AirportID        int64  `json:"airport_id"`
			Name             string `json:"name"`
			Enabled          bool   `json:"enabled"`
			CachePresent     bool   `json:"cache_present"`
			CacheBytes       int64  `json:"cache_bytes"`
			CacheAgeSec      int64  `json:"cache_age_sec"`
			Stale            bool   `json:"stale"`
			ContentHashShort string `json:"content_hash_short"`
		} `json:"airports"`
		Artifacts []struct {
			TokenMasked string `json:"token_masked"`
			Name        string `json:"name"`
			ProfileID   int64  `json:"profile_id"`
			Target      string `json:"target"`
			Version     int64  `json:"version"`
			BodyBytes   int64  `json:"body_bytes"`
			GeneratedAt string `json:"generated_at"`
			Stale       bool   `json:"stale"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v, raw=%s", err, raw)
	}
	if !resp.Enabled || !resp.AuthEnabled {
		t.Fatalf("enabled=%v auth_enabled=%v, want true/true", resp.Enabled, resp.AuthEnabled)
	}
	if resp.Storage.SchemaVersion != 1 || resp.Storage.DBBytes <= 0 {
		t.Fatalf("storage=%+v, want schema_version=1 db_bytes>0", resp.Storage)
	}
	if len(resp.Airports) != 1 || !resp.Airports[0].CachePresent || len(resp.Airports[0].ContentHashShort) != 12 {
		t.Fatalf("airports=%+v", resp.Airports)
	}
	if len(resp.Artifacts) != 1 || resp.Artifacts[0].TokenMasked != "supe…7654" || resp.Artifacts[0].BodyBytes <= 0 || resp.Artifacts[0].Stale {
		t.Fatalf("artifacts=%+v", resp.Artifacts)
	}
}

func TestAPIArtifactsRebuild_ForceFetchUpdatesSubscribeOutput(t *testing.T) {
	ts, _, mgr := profileServer(t)
	ctx := context.Background()

	var nodeVersion atomic.Int32
	nodeVersion.Store(1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if nodeVersion.Load() == 1 {
			_, _ = w.Write([]byte("proxies:\n  - name: node-old\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n"))
			return
		}
		_, _ = w.Write([]byte("proxies:\n  - name: node-new\n    type: ss\n    server: 2.2.2.2\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n"))
	}))
	defer up.Close()

	if _, err := mgr.AddAirport(ctx, "动态机场", up.URL+"/sub", "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-rebuild", "重建令牌", "", "", "", "", ""); err != nil {
		t.Fatalf("CreateSubToken: %v", err)
	}
	// 插入孤儿 source_cache，验证 rebuild 会清理它。
	if err := mgr.DB().PutSourceCache(ctx, "https://orphan.example/sub", []byte("stale")); err != nil {
		t.Fatalf("PutSourceCache orphan: %v", err)
	}

	// 初次拉取生成旧产物。
	st1, _, body1 := uiGet(t, ts, "/subscribe?token=tok-rebuild")
	if st1 != http.StatusOK || !strings.Contains(body1, "node-old") {
		t.Fatalf("initial subscribe status=%d body=%s", st1, body1)
	}

	// 上游切换节点。
	nodeVersion.Store(2)

	// 强制刷新并重建。
	status, _, raw := uiDoJSON(t, ts, http.MethodPost, "/api/artifacts/rebuild?force_fetch=1", "")
	if status != http.StatusOK {
		t.Fatalf("rebuild status=%d body=%s", status, raw)
	}
	var res struct {
		OK           bool     `json:"ok"`
		Version      int64    `json:"version"`
		ForceFetch   bool     `json:"force_fetch"`
		Refreshed    int      `json:"refreshed"`
		OrphanPruned int64    `json:"orphan_pruned"`
		Warnings     []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal rebuild: %v raw=%s", err, raw)
	}
	if !res.OK || !res.ForceFetch || res.Refreshed != 1 || res.OrphanPruned != 1 {
		t.Fatalf("rebuild resp=%+v", res)
	}

	// 再次拉取必须立刻返回新节点。
	st2, _, body2 := uiGet(t, ts, "/subscribe?token=tok-rebuild")
	if st2 != http.StatusOK || !strings.Contains(body2, "node-new") || strings.Contains(body2, "node-old") {
		t.Fatalf("after rebuild subscribe status=%d body=%s", st2, body2)
	}
}

func TestMaskSubTokenAndRebuildWarningRedaction(t *testing.T) {
	for _, shortTok := range []string{"", "12345678", "123456789", "123456789012"} {
		if got := maskSubToken(shortTok); got != "****" {
			t.Fatalf("maskSubToken(%q) = %q, want ****", shortTok, got)
		}
	}
	if got := maskSubToken("1234567890123"); got != "1234…0123" {
		t.Fatalf("maskSubToken(13 chars) = %q, want 1234…0123", got)
	}

	ts, srv, mgr := profileServer(t)
	ctx := context.Background()
	failURL := "http://127.0.0.1:1/sub?token=SUPER_SECRET_TOKEN_XYZ"
	if _, err := mgr.AddAirport(ctx, "失败机场", failURL, "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	status, _, raw := uiDoJSON(t, ts, http.MethodPost, "/api/artifacts/rebuild?force_fetch=1", "")
	if status != http.StatusOK {
		t.Fatalf("rebuild status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, "SUPER_SECRET_TOKEN_XYZ") {
		t.Fatalf("rebuild warnings 泄露了订阅 URL token: %s", raw)
	}

	// 覆盖无缓存机场（stale=true）、cache_age_sec<0 兜底（未来时间）、短令牌脱敏以及关闭 force_fetch 的 rebuild。
	if _, err := mgr.AddAirport(ctx, "无缓存机场", "https://nocache.example/sub", "", true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CreateSubToken(ctx, "shorttok", "短令牌", "", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().Raw().ExecContext(ctx, "UPDATE source_cache SET fetched_at = fetched_at + 86400"); err != nil {
		t.Fatal(err)
	}
	if st, _, body := uiDoJSON(t, ts, http.MethodGet, "/api/artifacts/status", ""); st != http.StatusOK || !strings.Contains(body, `"****"`) {
		t.Fatalf("status with short token/no-cache failed: st=%d body=%s", st, body)
	}
	// 设置极短刷新间隔使已有产物与缓存判定为 stale，并挂载 fetch.Cache 覆盖 Prune 分支。
	cDir := t.TempDir()
	fc, err := fetch.Open(cDir)
	if err != nil {
		t.Fatal(err)
	}
	srv.engine.Fetcher = fetch.New(fetch.WithCache(fc))
	if err := mgr.PutSourceCache(ctx, "https://nocache.example/sub", []byte("cached-body")); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetSettings(ctx, map[string]string{"fetch.refresh_minutes": "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().Raw().ExecContext(ctx, "UPDATE source_cache SET fetched_at = 1"); err != nil {
		t.Fatal(err)
	}
	curVer, _ := mgr.ArtifactVersion(ctx)
	if _, err := mgr.DB().Raw().ExecContext(ctx,
		"INSERT OR REPLACE INTO sub_artifacts (token, profile_id, target, version, body, etag, generated_at) VALUES ('shorttok', 0, 'clash.meta', ?, X'61', '\"e\"', 1)", curVer); err != nil {
		t.Fatal(err)
	}
	if st, _, body := uiDoJSON(t, ts, http.MethodGet, "/api/artifacts/status", ""); st != http.StatusOK {
		t.Fatalf("status stale failed: st=%d body=%s", st, body)
	}
	// 非 force_fetch rebuild（带 fetch.Cache），以及 Cache.Dir 为文件触发 Prune warning 分支。
	if st, _, body := uiDoJSON(t, ts, http.MethodPost, "/api/artifacts/rebuild", ""); st != http.StatusOK || !strings.Contains(body, `"force_fetch":false`) {
		t.Fatalf("rebuild without force_fetch failed: st=%d body=%s", st, body)
	}
	fcFile := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(fcFile, []byte("x"), 0o600)
	fcBad := &fetch.Cache{Dir: fcFile}
	srv.engine.Fetcher = fetch.New(fetch.WithCache(fcBad))
	if st, _, body := uiDoJSON(t, ts, http.MethodPost, "/api/artifacts/rebuild", ""); st != http.StatusOK || !strings.Contains(body, "warnings") {
		t.Fatalf("rebuild with bad cache dir failed: st=%d body=%s", st, body)
	}
	// 覆盖未初始化 subManager 的 503 分支。
	bare := New(Config{Engine: srv.engine})
	bareTS := httptest.NewServer(bare.Routes())
	defer bareTS.Close()
	if st, _, _ := doGet(t, bareTS.URL+"/api/artifacts/status", "", ""); st != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for status without subManager, got %d", st)
	}
	if resp, err := http.Post(bareTS.URL+"/api/artifacts/rebuild", "application/json", nil); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 for rebuild without subManager, got %d", resp.StatusCode)
		}
	}
	// 覆盖 shortHash <=12 分支。
	if got := shortHash("abcdef"); got != "abcdef" {
		t.Fatalf("shortHash = %q, want abcdef", got)
	}

	// 覆盖关闭 DB 后的错误分支（ArtifactVersion / CountOrphan / DBStats 等）。
	closedTS, _, closedMgr := profileServer(t)
	_ = closedMgr.DB().Close()
	if st, _, _ := uiDoJSON(t, closedTS, http.MethodGet, "/api/artifacts/status", ""); st != http.StatusInternalServerError {
		t.Fatalf("closed db status = %d, want 500", st)
	}
	if st, _, _ := uiDoJSON(t, closedTS, http.MethodPost, "/api/artifacts/rebuild", ""); st != http.StatusInternalServerError {
		t.Fatalf("closed db rebuild = %d, want 500", st)
	}

	// force_fetch=1 但 Fetcher 为 nil 返回 503。
	noFetchTS, noFetchSrv, _ := profileServer(t)
	noFetchSrv.engine.Fetcher = nil
	if st, _, _ := uiDoJSON(t, noFetchTS, http.MethodPost, "/api/artifacts/rebuild?force_fetch=1", ""); st != http.StatusServiceUnavailable {
		t.Fatalf("force_fetch without fetcher = %d, want 503", st)
	}

	// 逐表 DROP 覆盖 handleAPIArtifactsStatus 各查询失败分支及 handleAPIArtifactsRebuild 孤儿清理失败 warning。
	for _, tbl := range []string{"sub_artifacts", "sub_tokens", "source_cache", "airports"} {
		dtTS, _, dtMgr := profileServer(t)
		_, _ = dtMgr.DB().Raw().Exec("DROP TABLE " + tbl)
		if st, _, _ := uiDoJSON(t, dtTS, http.MethodGet, "/api/artifacts/status", ""); st != http.StatusInternalServerError {
			t.Fatalf("dropped %s status = %d, want 500", tbl, st)
		}
		if tbl == "source_cache" {
			if st, _, body := uiDoJSON(t, dtTS, http.MethodPost, "/api/artifacts/rebuild", ""); st != http.StatusOK || !strings.Contains(body, "warnings") {
				t.Fatalf("dropped source_cache rebuild = %d body=%s", st, body)
			}
		}
	}
}
