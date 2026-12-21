package scheduler

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tktogether/subforge/internal/fetch"
	"github.com/tktogether/subforge/internal/subforge"
)

func newTestManagerT(t *testing.T) *subforge.Manager {
	t.Helper()
	m, err := subforge.NewManager(filepath.Join(t.TempDir(), "subforge.db"))
	if err != nil {
		t.Fatalf("打开临时 SQLite: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// TestSourceRefreshJob 后台刷新：无缓存时拉取并落缓存，新鲜时跳过，过期后重拉，0=关闭。
func TestSourceRefreshJob(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManagerT(t)
	if err := mgr.SetSettings(ctx, map[string]string{subforge.SourceRefreshKey: "30"}); err != nil {
		t.Fatalf("设置刷新间隔: %v", err)
	}
	body := "proxies:\n  - name: a\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n"
	var hits int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(body))
	}))
	defer up.Close()
	a, err := mgr.AddAirport(ctx, "a", up.URL+"/sub.yaml", "", true)
	if err != nil {
		t.Fatalf("AddAirport: %v", err)
	}

	fetcher := fetch.New(fetch.WithConfig(fetch.Config{
		UserAgent: "test", Timeout: 5 * time.Second, Parallel: 2,
		Retries: 0, MaxBody: 64 << 20, Redirects: 3,
	}))
	_ = NewSourceRefreshJob(mgr, fetcher, nil) // nil logger 走默认分支
	job := NewSourceRefreshJob(mgr, fetcher, log.New(io.Discard, "", 0))
	if job.Name() != "source-refresh" || job.Spec() != DefaultSourceRefreshCron {
		t.Fatalf("name/spec = %q/%q", job.Name(), job.Spec())
	}
	job.WithSpec("*/2 * * * *")
	if job.Spec() != "*/2 * * * *" {
		t.Fatalf("WithSpec 未生效: %q", job.Spec())
	}
	job.WithSpec(DefaultSourceRefreshCron)

	// 上一轮未结束时本轮直接跳过。
	job.running.Store(true)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("重叠运行应跳过: %v", err)
	}
	job.running.Store(false)

	if err := job.Run(ctx); err != nil {
		t.Fatalf("首轮刷新: %v", err)
	}
	if atomic.LoadInt32(&hits) == 0 {
		t.Fatal("无缓存时应拉取上游")
	}
	content, _, ok, err := mgr.GetSourceCache(ctx, a.SubscriptionURL)
	if err != nil || !ok || len(content) == 0 {
		t.Fatalf("应写入缓存: ok=%v err=%v", ok, err)
	}

	before := atomic.LoadInt32(&hits)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("新鲜缓存轮: %v", err)
	}
	if atomic.LoadInt32(&hits) != before {
		t.Fatal("缓存新鲜时不应拉取上游")
	}

	if _, err := mgr.DB().Raw().ExecContext(ctx,
		"UPDATE source_cache SET fetched_at = ? WHERE url = ?",
		time.Now().Add(-time.Hour).Unix(), a.SubscriptionURL); err != nil {
		t.Fatalf("老化缓存: %v", err)
	}
	if err := job.Run(ctx); err != nil {
		t.Fatalf("过期刷新: %v", err)
	}
	if atomic.LoadInt32(&hits) <= before {
		t.Fatal("缓存过期后应重新拉取")
	}

	if err := mgr.SetSettings(ctx, map[string]string{subforge.SourceRefreshKey: "0"}); err != nil {
		t.Fatalf("关闭缓存: %v", err)
	}
	before = atomic.LoadInt32(&hits)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("关闭后运行: %v", err)
	}
	if atomic.LoadInt32(&hits) != before {
		t.Fatal("间隔 0 时不应后台刷新")
	}

	// 配置值损坏时任务应报错（设置页写入会被拦，这里直接改库模拟脏数据）。
	if _, err := mgr.DB().Raw().ExecContext(ctx,
		"INSERT INTO config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		subforge.SourceRefreshKey, "abc"); err != nil {
		t.Fatalf("写入脏配置: %v", err)
	}
	if err := job.Run(ctx); err == nil {
		t.Fatal("非法间隔应返回错误")
	}
}

// TestSourceRefreshJobSkipsAndFailures 停用/空地址跳过，失败源不写缓存且不拖垮任务。
func TestSourceRefreshJobSkipsAndFailures(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManagerT(t)
	if err := mgr.SetSettings(ctx, map[string]string{subforge.SourceRefreshKey: "30"}); err != nil {
		t.Fatalf("设置刷新间隔: %v", err)
	}
	body := `proxies:
  - name: a
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: x
`
	var badHits int32
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer okSrv.Close()
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&badHits, 1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer badSrv.Close()

	if _, err := mgr.AddAirport(ctx, "ok", okSrv.URL, "", true); err != nil {
		t.Fatalf("AddAirport ok: %v", err)
	}
	if _, err := mgr.AddAirport(ctx, "disabled", okSrv.URL+"/d", "", false); err != nil {
		t.Fatalf("AddAirport disabled: %v", err)
	}
	if _, err := mgr.AddAirport(ctx, "empty", "", "", true); err != nil {
		t.Fatalf("AddAirport empty: %v", err)
	}
	if _, err := mgr.AddAirport(ctx, "bad", badSrv.URL, "", true); err != nil {
		t.Fatalf("AddAirport bad: %v", err)
	}

	fetcher := fetch.New(fetch.WithConfig(fetch.Config{
		UserAgent: "test", Timeout: 5 * time.Second, Parallel: 2,
		Retries: 0, MaxBody: 64 << 20, Redirects: 3,
	}))
	job := NewSourceRefreshJob(mgr, fetcher, log.New(io.Discard, "", 0))
	job.running.Store(true)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("overlapping maintenance run should skip: %v", err)
	}
	job.running.Store(false)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if atomic.LoadInt32(&badHits) == 0 {
		t.Fatal("失败源应被尝试刷新")
	}
	if _, _, ok, _ := mgr.GetSourceCache(ctx, badSrv.URL); ok {
		t.Fatal("失败源不应写缓存")
	}
	if _, _, ok, _ := mgr.GetSourceCache(ctx, okSrv.URL); !ok {
		t.Fatal("健康源应写缓存")
	}
	if _, _, ok, _ := mgr.GetSourceCache(ctx, okSrv.URL+"/d"); ok {
		t.Fatal("停用机场不应刷新")
	}
}

// artifactVersionT 读取当前订阅产物全局版本号，失败直接 Fatal。
func artifactVersionT(t *testing.T, ctx context.Context, mgr *subforge.Manager) int64 {
	t.Helper()
	v, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读取产物版本号: %v", err)
	}
	return v
}

// backdateSourceCache 把指定 URL 的缓存 fetched_at 回拨一小时，强制下一轮判定为过期。
func backdateSourceCache(t *testing.T, ctx context.Context, mgr *subforge.Manager, url string) {
	t.Helper()
	if _, err := mgr.DB().Raw().ExecContext(ctx,
		"UPDATE source_cache SET fetched_at = ? WHERE url = ?",
		time.Now().Add(-time.Hour).Unix(), url); err != nil {
		t.Fatalf("老化缓存: %v", err)
	}
}

// TestSourceRefreshJobBumpsArtifactVersion 源刷新联动产物版本号：
// 首轮拉取（无缓存）、上游内容变化、上游刷新失败各 bump 一次；
// TTL 内跳过、内容未变不 bump。版本断言一律相对 +1（其余写路径也会 bump，绝对值不可预期）。
func TestSourceRefreshJobBumpsArtifactVersion(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManagerT(t)
	if err := mgr.SetSettings(ctx, map[string]string{subforge.SourceRefreshKey: "30"}); err != nil {
		t.Fatalf("设置刷新间隔: %v", err)
	}
	var mu sync.Mutex
	body1 := "proxies:\n  - name: a\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n"
	body2 := strings.Replace(body1, "1.2.3.4", "5.6.7.8", 1)
	serve := body1 // 测试中段改写该变量模拟上游内容变化，handler 与测试都用 mu 保护
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = w.Write([]byte(serve))
	}))
	defer up.Close()
	a, err := mgr.AddAirport(ctx, "a", up.URL, "", true)
	if err != nil {
		t.Fatalf("AddAirport: %v", err)
	}

	fetcher := fetch.New(fetch.WithConfig(fetch.Config{
		UserAgent: "test", Timeout: 5 * time.Second, Parallel: 2,
		Retries: 0, MaxBody: 64 << 20, Redirects: 3,
	}))
	job := NewSourceRefreshJob(mgr, fetcher, log.New(io.Discard, "", 0))

	// 首轮拉取（无缓存）→ 版本 +1。
	before := artifactVersionT(t, ctx, mgr)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("首轮刷新: %v", err)
	}
	if after := artifactVersionT(t, ctx, mgr); after != before+1 {
		t.Fatalf("首轮拉取应 bump 版本号一次: %d -> %d", before, after)
	}

	// TTL 内二轮（跳过）→ 版本不变。
	before = artifactVersionT(t, ctx, mgr)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("TTL 内二轮: %v", err)
	}
	if after := artifactVersionT(t, ctx, mgr); after != before {
		t.Fatalf("TTL 内跳过不应 bump 版本号: %d -> %d", before, after)
	}

	// 上游内容变化且缓存过期 → 版本 +1。
	mu.Lock()
	serve = body2
	mu.Unlock()
	backdateSourceCache(t, ctx, mgr, a.SubscriptionURL)
	before = artifactVersionT(t, ctx, mgr)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("内容变化轮: %v", err)
	}
	if after := artifactVersionT(t, ctx, mgr); after != before+1 {
		t.Fatalf("上游内容变化应 bump 版本号: %d -> %d", before, after)
	}

	// 上游内容未变且缓存过期 → 版本不变。
	backdateSourceCache(t, ctx, mgr, a.SubscriptionURL)
	before = artifactVersionT(t, ctx, mgr)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("内容未变轮: %v", err)
	}
	if after := artifactVersionT(t, ctx, mgr); after != before {
		t.Fatalf("上游内容未变不应 bump 版本号: %d -> %d", before, after)
	}

	// 上游失败（不可达）→ 版本 +1（spec §4 失败收敛窗口）。
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	badURL := badSrv.URL
	badSrv.Close() // 先取地址再关闭，制造不可达上游
	if _, err := mgr.AddAirport(ctx, "bad", badURL, "", true); err != nil {
		t.Fatalf("AddAirport bad: %v", err)
	}
	before = artifactVersionT(t, ctx, mgr)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("失败轮: %v", err)
	}
	if _, _, ok, _ := mgr.GetSourceCache(ctx, badURL); ok {
		t.Fatal("失败源不应写缓存")
	}
	if after := artifactVersionT(t, ctx, mgr); after != before+1 {
		t.Fatalf("上游失败应 bump 版本号: %d -> %d", before, after)
	}
}

func TestFuncJobMethods(t *testing.T) {
	called := false
	job := NewFuncJob("my-job", "*/5 * * * *", func(ctx context.Context) error {
		called = true
		return nil
	})
	if job.Name() != "my-job" {
		t.Fatalf("Name() = %q", job.Name())
	}
	if job.Spec() != "*/5 * * * *" {
		t.Fatalf("Spec() = %q", job.Spec())
	}
	if err := job.Run(context.Background()); err != nil {
		t.Fatalf("Run() err = %v", err)
	}
	if !called {
		t.Fatal("Run() 未调用函数")
	}
}

func TestFuncJobNilRunReturnsNil(t *testing.T) {
	job := NewFuncJob("nil-run", "* * * * *", nil)
	if err := job.Run(context.Background()); err != nil {
		t.Fatalf("nil run 应返回 nil, got %v", err)
	}
}

func TestFuncJobRunPropagatesError(t *testing.T) {
	want := fmt.Errorf("boom")
	job := NewFuncJob("err-run", "* * * * *", func(ctx context.Context) error { return want })
	if err := job.Run(context.Background()); err != want {
		t.Fatalf("Run() err = %v, want %v", err, want)
	}
}

func TestRuleSourceUpdateJobNameSpec(t *testing.T) {
	m := newTestManagerT(t)
	job := NewRuleSourceUpdateJob(m, nil)
	if job.Name() != "rule-sources" {
		t.Fatalf("Name() = %q", job.Name())
	}
	if job.Spec() != DefaultRuleSourceCron {
		t.Fatalf("Spec() = %q", job.Spec())
	}
	job2 := NewRuleSourceUpdateJob(m, nil).WithSpec("1 2 3 4 5")
	if job2.Spec() != "1 2 3 4 5" {
		t.Fatalf("WithSpec Spec() = %q", job2.Spec())
	}
}

func TestRuleSourceUpdateJobUnconfiguredReturnsNil(t *testing.T) {
	m := newTestManagerT(t)
	job := NewRuleSourceUpdateJob(m, nil)
	if err := job.Run(context.Background()); err != nil {
		t.Fatalf("未配置 manifest 应返回 nil, got %v", err)
	}
}

func TestRuleSourceUpdateJobConfiguredWorks(t *testing.T) {
	ctx := context.Background()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n"))
	}))
	t.Cleanup(up.Close)

	m := newTestManagerT(t)
	outDir := filepath.Join(t.TempDir(), "out")
	manifestPath := filepath.Join(t.TempDir(), "manifest.yaml")
	content := "sources:\n  - name: a\n    url: " + up.URL + "\noutput:\n  format: clash\n  path: " + filepath.ToSlash(outDir) + "\n"
	if err := os.WriteFile(manifestPath, []byte(content), 0o644); err != nil {
		t.Fatalf("写 manifest: %v", err)
	}
	if err := m.SetRuleManifestPath(ctx, manifestPath); err != nil {
		t.Fatalf("SetRuleManifestPath: %v", err)
	}

	job := NewRuleSourceUpdateJob(m, nil)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("Run() err = %v", err)
	}
}

func TestSubscheckJobNameSpec(t *testing.T) {
	m := newTestManagerT(t)
	job := NewSubscheckJob(m, nil, nil)
	if job.Name() != "subscheck" {
		t.Fatalf("Name() = %q", job.Name())
	}
	if job.Spec() != DefaultSubscheckCron {
		t.Fatalf("Spec() = %q", job.Spec())
	}
	job2 := NewSubscheckJob(m, nil, nil).WithSpec("*/10 * * * *").WithClient(http.DefaultClient)
	if job2.client == nil {
		t.Fatal("WithClient 未保存客户端")
	}
	if job2.Spec() != "*/10 * * * *" {
		t.Fatalf("WithSpec Spec() = %q", job2.Spec())
	}
}

func TestSubscheckJobEmptyAirportsReturnsNil(t *testing.T) {
	m := newTestManagerT(t)
	job := NewSubscheckJob(m, nil, nil)
	if err := job.Run(context.Background()); err != nil {
		t.Fatalf("空机场应返回 nil, got %v", err)
	}
}

func TestSubscheckJobWithAirportsWorks(t *testing.T) {
	ctx := context.Background()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(up.Close)

	m := newTestManagerT(t)
	airport, err := m.AddAirport(ctx, "a1", up.URL, "", true)
	if err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	if airport == nil {
		t.Fatal("AddAirport 返回 nil")
	}

	job := NewSubscheckJob(m, nil, nil)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("Run() err = %v", err)
	}
}

func TestCronSpecFromConfigMissingKeyUsesDefault(t *testing.T) {
	ctx := context.Background()
	m := newTestManagerT(t)
	got, err := CronSpecFromConfig(ctx, m, "no.such.key", "DEFAULT")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got != "DEFAULT" {
		t.Fatalf("got %q, want DEFAULT", got)
	}
}

func TestCronSpecFromConfigPresentEmptyReturnsEmpty(t *testing.T) {
	ctx := context.Background()
	m := newTestManagerT(t)
	if _, err := m.DB().Raw().ExecContext(ctx, "INSERT INTO config (key, value) VALUES (?, ?)", "empty.key", ""); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := CronSpecFromConfig(ctx, m, "empty.key", "DEFAULT")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestCronSpecFromConfigPresentValueReturnsValue(t *testing.T) {
	ctx := context.Background()
	m := newTestManagerT(t)
	if _, err := m.DB().Raw().ExecContext(ctx, "INSERT INTO config (key, value) VALUES (?, ?)", "val.key", "*/5 * * * *"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := CronSpecFromConfig(ctx, m, "val.key", "DEFAULT")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got != "*/5 * * * *" {
		t.Fatalf("got %q", got)
	}
}

func TestMaintenanceJob(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManagerT(t)

	// 孤儿 source_cache。
	if err := mgr.DB().PutSourceCache(ctx, "https://orphan.example/sub", []byte("stale")); err != nil {
		t.Fatal(err)
	}

	// fetch cache 过期条目。
	cacheDir := t.TempDir()
	c, err := fetch.Open(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := fetch.New(fetch.WithCache(c))
	// 使用 os.Chtimes 老化文件。
	if err := os.WriteFile(filepath.Join(cacheDir, "expired.body"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(cacheDir, "expired.body"), oldTime, oldTime)

	// mrs cache 过期条目。
	mrsDir := t.TempDir()
	mrsFile := filepath.Join(mrsDir, "old.mrs")
	_ = os.WriteFile(mrsFile, []byte("mrs"), 0o644)
	_ = os.Chtimes(mrsFile, oldTime, oldTime)

	// 临时目录过期条目。
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "subforge-text-123")
	_ = os.WriteFile(tmpFile, []byte("tmp"), 0o600)
	_ = os.Chtimes(tmpFile, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))

	// .backup-tmp/ 过期条目与新鲜条目。
	backupTmpDir := t.TempDir()
	staleBakTmp := filepath.Join(backupTmpDir, "verify-stale.db")
	freshBakTmp := filepath.Join(backupTmpDir, "verify-fresh.db")
	_ = os.WriteFile(staleBakTmp, []byte("old"), 0o600)
	_ = os.WriteFile(freshBakTmp, []byte("new"), 0o600)
	_ = os.Chtimes(staleBakTmp, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))

	job := NewMaintenanceJob(mgr, fetcher, log.New(io.Discard, "", 0)).
		WithSpec("15 4 * * *").
		WithMRSCacheDir(mrsDir).
		WithTempDir(tmpDir).
		WithBackupTmpDir(backupTmpDir)
	if job.Name() != "maintenance" || job.Spec() != "15 4 * * *" {
		t.Fatalf("name/spec = %q/%q", job.Name(), job.Spec())
	}
	job.running.Store(true)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("overlapping maintenance run should skip: %v", err)
	}
	job.running.Store(false)
	if err := job.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cnt, err := mgr.CountOrphanSourceCache(ctx); err != nil || cnt != 0 {
		t.Fatalf("orphan source_cache should be pruned, got %d err=%v", cnt, err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "expired.body")); !os.IsNotExist(err) {
		t.Fatal("expired fetch cache should be removed")
	}
	if _, err := os.Stat(mrsFile); !os.IsNotExist(err) {
		t.Fatal("expired mrs should be removed")
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatal("expired temp file should be removed")
	}
	if _, err := os.Stat(staleBakTmp); !os.IsNotExist(err) {
		t.Fatal("stale .backup-tmp file should be removed")
	}
	if _, err := os.Stat(freshBakTmp); err != nil {
		t.Fatalf("fresh .backup-tmp file should be kept: %v", err)
	}
	// 覆盖空 logger、空 tempDir（默认 os.TempDir）、以及 backupTmpDir/mrsCacheDir 指向文件时的错误处理分支。
	blocker := filepath.Join(t.TempDir(), "not-dir")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	_ = NewMaintenanceJob(mgr, fetcher, nil).WithBackupTmpDir(blocker).WithMRSCacheDir(blocker).Run(ctx)
	// 覆盖 DB 关闭后 PruneSourceCache / CheckpointWAL 错误聚合。
	_ = mgr.DB().Close()
	if err := job.Run(ctx); err == nil {
		t.Fatal("closed db maintenance should return joined error")
	}
}
