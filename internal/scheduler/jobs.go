// 本文件把 M3.3 的定时任务接到 serve 命令：调度器骨架在 scheduler.go，
// 这里提供可装配的任务实现（函数式任务 + 规则源更新 + 订阅测活）。
package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tktogether/subforge/internal/fetch"
	"github.com/tktogether/subforge/internal/fsutil"
	"github.com/tktogether/subforge/internal/mrs"
	"github.com/tktogether/subforge/internal/subforge"
	"github.com/tktogether/subforge/internal/subscheck"
)

// 定时任务的默认 cron 表达式（5 字段：分 时 日 月 周）。
const (
	// DefaultRuleSourceCron 是规则源更新的默认调度时间（每天 04:00）。
	DefaultRuleSourceCron = "0 4 * * *"
	// DefaultSubscheckCron 是订阅测活的默认调度周期（每 30 分钟）。
	DefaultSubscheckCron = "*/30 * * * *"
	// DefaultSourceRefreshCron 每分钟扫描一次过期缓存；实际刷新间隔由设置项决定。
	DefaultSourceRefreshCron = "* * * * *"
	// DefaultMaintenanceCron 是日常维护清理任务的默认调度时间（每天 03:30）。
	DefaultMaintenanceCron = "30 3 * * *"
)

// cron 表达式在 subforge 的 config 表里的键名。
const (
	// RuleSourceCronKey 是规则源更新的调度表达式键。
	RuleSourceCronKey = "rules.update_cron"
	// SubscheckCronKey 是订阅测活的调度表达式键。
	SubscheckCronKey = "subscheck.cron"
)

// FuncJob 用函数值定义一个定时任务，供 serve 侧按配置装配。
type FuncJob struct {
	jobName string
	spec    string
	run     func(ctx context.Context) error
}

// NewFuncJob 创建函数式任务；run 为 nil 时 Run 直接返回 nil（不 panic）。
func NewFuncJob(name, spec string, run func(ctx context.Context) error) *FuncJob {
	return &FuncJob{jobName: name, spec: spec, run: run}
}

// Name 返回任务名。
func (j *FuncJob) Name() string { return j.jobName }

// Spec 返回 cron 表达式。
func (j *FuncJob) Spec() string { return j.spec }

// Run 执行任务函数。
func (j *FuncJob) Run(ctx context.Context) error {
	if j.run == nil {
		return nil
	}
	return j.run(ctx)
}

// CronSpecFromConfig 读取 config 表里的 cron 表达式。
//
// 与 Manager.GetConfig 的区别：GetConfig 对“键不存在”和“值为空串”都返回 ""，
// 而这里要区分两者——键不存在时用 def（默认表达式），键存在但为空串时返回 ""
// （调用方据此跳过注册该任务）。
func CronSpecFromConfig(ctx context.Context, mgr *subforge.Manager, key, def string) (string, error) {
	var val string
	err := mgr.DB().Raw().QueryRowContext(ctx, "SELECT value FROM config WHERE key = ?", key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return "", fmt.Errorf("读取配置 %s: %w", key, err)
	}
	return val, nil
}

// SourceRefreshJob 按设置间隔在后台刷新机场原文缓存。
// 每分钟检查一次：缓存年龄达到间隔的机场才真正拉取；0 表示关闭。
type SourceRefreshJob struct {
	mgr     *subforge.Manager
	fetcher *fetch.Fetcher
	logger  *log.Logger
	spec    string
	running atomic.Bool
}

// NewSourceRefreshJob 创建机场缓存刷新任务。
func NewSourceRefreshJob(mgr *subforge.Manager, fetcher *fetch.Fetcher, logger *log.Logger) *SourceRefreshJob {
	if logger == nil {
		logger = log.Default()
	}
	return &SourceRefreshJob{mgr: mgr, fetcher: fetcher, logger: logger, spec: DefaultSourceRefreshCron}
}

// WithSpec 覆盖 cron 表达式。
func (j *SourceRefreshJob) WithSpec(spec string) *SourceRefreshJob {
	j.spec = spec
	return j
}

// Name 返回任务名。
func (j *SourceRefreshJob) Name() string { return "source-refresh" }

// Spec 返回 cron 表达式。
func (j *SourceRefreshJob) Spec() string { return j.spec }

// Run 刷新过期缓存；单源失败只记日志，不触发整任务告警。
//
// 轮末按聚合结果联动订阅产物版本号：有源「内容确实变化」（无旧缓存或新旧原文
// 不等）或有源刷新失败时 bump 一次，让预生成产物整体失效（spec §4 的失败收敛
// 窗口）；跳过与内容未变的源不 bump。bump 在 wg.Wait 之后的单点做，不进并发
// goroutine——整轮最多 +1。
func (j *SourceRefreshJob) Run(ctx context.Context) error {
	if !j.running.CompareAndSwap(false, true) {
		return nil // 上一轮还没结束，跳过本轮，避免失败源叠加并发
	}
	defer j.running.Store(false)

	ttl, err := j.mgr.SourceRefreshInterval(ctx)
	if err != nil {
		return fmt.Errorf("读取缓存刷新间隔: %w", err)
	}
	if ttl <= 0 {
		return nil
	}
	airports, err := j.mgr.ListAirports(ctx)
	if err != nil {
		return fmt.Errorf("读取机场: %w", err)
	}

	now := time.Now()
	var (
		wg                                  sync.WaitGroup
		mu                                  sync.Mutex
		refreshed, skipped, failed, changed int
	)
	sem := make(chan struct{}, 4)
	for _, a := range airports {
		if !a.Enabled || strings.TrimSpace(a.SubscriptionURL) == "" {
			continue
		}
		// 取过期判断时的旧缓存内容：轮末要判断「内容确实变化」，不能像之前一样丢弃。
		// 读缓存出错按无旧缓存处理——拿不到旧内容就无法证明未变化，宁多 bump 一次。
		old, at, ok, cerr := j.mgr.GetSourceCache(ctx, a.SubscriptionURL)
		hadCache := cerr == nil && ok
		if hadCache && now.Sub(at) < ttl {
			skipped++
			continue
		}
		wg.Add(1)
		go func(a subforge.Airport, oldContent []byte, hadCache bool) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res := j.fetcher.FetchFrom(ctx, fetch.Source{Name: a.Name, URL: a.SubscriptionURL, Outbound: a.OutboundNode})
			if res.Err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				j.logger.Printf("[scheduler] source-refresh: %s 刷新失败: %v", a.Name, res.Err)
				return
			}
			if perr := j.mgr.PutSourceCache(ctx, a.SubscriptionURL, res.Content); perr != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				j.logger.Printf("[scheduler] source-refresh: %s 写缓存失败: %v", a.Name, perr)
				return
			}
			mu.Lock()
			// 内容确实变化才算 changed：首次拉取（无旧缓存）或新旧原文不等；
			// 304 / 内容相同的源只计 refreshed，不参与 bump 判定。
			if !hadCache || !bytes.Equal(oldContent, res.Content) {
				changed++
			}
			refreshed++
			mu.Unlock()
		}(a, old, hadCache)
	}
	wg.Wait()
	if refreshed+failed > 0 {
		// 整轮最多 bump 一次订阅产物版本号：有源内容变化或刷新失败才让预生成产物
		// 失效；bump 失败只记日志——漏一次最迟一个 TTL 内由惰性重建自愈。
		bumpNote := ""
		if changed+failed > 0 {
			if berr := j.mgr.BumpArtifactVersion(ctx); berr != nil {
				j.logger.Printf("[scheduler] source-refresh: bump 订阅产物版本号失败（惰性重建会自愈）: %v", berr)
				bumpNote = "；产物版本 bump 失败（惰性重建会自愈）"
			} else {
				bumpNote = "；原文变化或刷新失败，产物版本 +1"
			}
		}
		j.logger.Printf("[scheduler] source-refresh: 刷新 %d（变化 %d）/ 跳过 %d / 失败 %d（间隔 %s）%s",
			refreshed, changed, skipped, failed, ttl, bumpNote)
	}
	return nil
}

// RuleSourceUpdateJob 定时更新规则源（按 manifest 拉取并落盘）。
type RuleSourceUpdateJob struct {
	mgr    *subforge.Manager
	logger *log.Logger
	spec   string
}

// NewRuleSourceUpdateJob 创建规则源更新任务，cron 默认 DefaultRuleSourceCron。
func NewRuleSourceUpdateJob(mgr *subforge.Manager, logger *log.Logger) *RuleSourceUpdateJob {
	if logger == nil {
		logger = log.Default()
	}
	return &RuleSourceUpdateJob{mgr: mgr, logger: logger, spec: DefaultRuleSourceCron}
}

// WithSpec 覆盖 cron 表达式（链式调用，便于 serve 侧从配置装配）。
func (j *RuleSourceUpdateJob) WithSpec(spec string) *RuleSourceUpdateJob {
	j.spec = spec
	return j
}

// Name 返回任务名。
func (j *RuleSourceUpdateJob) Name() string { return "rule-sources" }

// Spec 返回 cron 表达式。
func (j *RuleSourceUpdateJob) Spec() string { return j.spec }

// Run 执行一次规则源更新。
//
// manifest 路径未配置时直接返回 nil：这不是失败，不该触发重试与告警。
func (j *RuleSourceUpdateJob) Run(ctx context.Context) error {
	path, err := j.mgr.GetRuleManifestPath(ctx)
	if err != nil {
		return fmt.Errorf("读取规则源清单路径: %w", err)
	}
	if strings.TrimSpace(path) == "" {
		j.logger.Printf("[scheduler] rule-sources: 未配置 %s，跳过本次更新", subforge.RuleManifestPathKey)
		return nil
	}
	results, err := j.mgr.UpdateRuleSources(ctx)
	if err != nil {
		return fmt.Errorf("更新规则源: %w", err)
	}
	j.logger.Printf("[scheduler] rule-sources: 更新完成，共 %d 个规则源", len(results))
	return nil
}

// SubscheckJob 定时对所有“启用且已配置订阅地址”的机场做测活。
type SubscheckJob struct {
	mgr    *subforge.Manager
	logger *log.Logger
	spec   string
	// fetcher 由 serve 侧注入，与转换链路共用上游配置。subscheck.Check 目前
	// 自建 client（subscheck.Options.Client 需要 *http.Client，而 fetch.Fetcher
	// 未暴露 client/config 访问器），所以该字段暂不参与探测；保留注入点是为了
	// 将来把 fetcher 的 transport 接进来时不用改构造签名。
	fetcher *fetch.Fetcher
	client  *http.Client
}

// NewSubscheckJob 创建订阅测活任务，cron 默认 DefaultSubscheckCron。
func NewSubscheckJob(mgr *subforge.Manager, fetcher *fetch.Fetcher, logger *log.Logger) *SubscheckJob {
	if logger == nil {
		logger = log.Default()
	}
	return &SubscheckJob{mgr: mgr, fetcher: fetcher, logger: logger, spec: DefaultSubscheckCron}
}

// WithSpec 覆盖 cron 表达式（链式调用）。
func (j *SubscheckJob) WithSpec(spec string) *SubscheckJob {
	j.spec = spec
	return j
}

// WithClient 注入与转换链路相同的出站客户端（含 SSRF 限制）。
func (j *SubscheckJob) WithClient(client *http.Client) *SubscheckJob {
	j.client = client
	return j
}

// Name 返回任务名。
func (j *SubscheckJob) Name() string { return "subscheck" }

// Spec 返回 cron 表达式。
func (j *SubscheckJob) Spec() string { return j.spec }

// Run 执行一次订阅测活。
//
// 没有可测活的机场时直接返回 nil：空集合不是失败。
func (j *SubscheckJob) Run(ctx context.Context) error {
	airports, err := j.mgr.ListAirports(ctx)
	if err != nil {
		return fmt.Errorf("读取机场列表: %w", err)
	}
	urls := make([]string, 0, len(airports))
	for _, a := range airports {
		if !a.Enabled || strings.TrimSpace(a.SubscriptionURL) == "" {
			continue
		}
		urls = append(urls, a.SubscriptionURL)
	}
	if len(urls) == 0 {
		j.logger.Printf("[scheduler] subscheck: 没有启用且已配置订阅地址的机场，跳过本次测活")
		return nil
	}
	results := subscheck.Check(ctx, urls, subscheck.Options{Client: j.client})
	ok, fail := subscheck.Summary(results)
	for _, r := range results {
		if !r.OK {
			j.logger.Printf("[scheduler] subscheck: %s 失败: %v", r.URL, r.Err)
		}
	}
	j.logger.Printf("[scheduler] subscheck: 完成，成功 %d / 失败 %d（共 %d 个订阅）", ok, fail, len(urls))
	return nil
}

// MaintenanceJob 定期清理磁盘缓存、孤儿原文缓存、过期 .mrs、陈旧临时文件并执行 WAL checkpoint。
type MaintenanceJob struct {
	mgr          *subforge.Manager
	fetcher      *fetch.Fetcher
	mrsCacheDir  string
	tempDir      string
	backupTmpDir string
	logger       *log.Logger
	spec         string
	running      atomic.Bool
}

// NewMaintenanceJob 创建日常维护任务，默认每天 03:30 执行。
func NewMaintenanceJob(mgr *subforge.Manager, fetcher *fetch.Fetcher, logger *log.Logger) *MaintenanceJob {
	if logger == nil {
		logger = log.Default()
	}
	return &MaintenanceJob{
		mgr:     mgr,
		fetcher: fetcher,
		logger:  logger,
		spec:    DefaultMaintenanceCron,
	}
}

// WithSpec 覆盖 cron 表达式。
func (j *MaintenanceJob) WithSpec(spec string) *MaintenanceJob {
	j.spec = spec
	return j
}

// WithMRSCacheDir 指定需要清理过期 .mrs 文件的缓存目录（留空则跳过）。
func (j *MaintenanceJob) WithMRSCacheDir(dir string) *MaintenanceJob {
	j.mrsCacheDir = dir
	return j
}

// WithTempDir 指定需要清理陈旧 subforge-self-* / subforge-text-* 的临时目录（默认 os.TempDir()）。
func (j *MaintenanceJob) WithTempDir(dir string) *MaintenanceJob {
	j.tempDir = dir
	return j
}

// WithBackupTmpDir 指定需要清理陈旧备份/校验临时文件的 .backup-tmp 目录（留空则跳过）。
func (j *MaintenanceJob) WithBackupTmpDir(dir string) *MaintenanceJob {
	j.backupTmpDir = dir
	return j
}

// Name 返回任务名。
func (j *MaintenanceJob) Name() string { return "maintenance" }

// Spec 返回 cron 表达式。
func (j *MaintenanceJob) Spec() string { return j.spec }

// Run 执行一轮维护清理。
func (j *MaintenanceJob) Run(ctx context.Context) error {
	if !j.running.CompareAndSwap(false, true) {
		return nil
	}
	defer j.running.Store(false)

	var (
		cacheRemoved int
		cacheFreed   int64
		orphanPruned int64
		mrsRemoved   int
		mrsFreed     int64
		tmpRemoved   int
		errs         []error
	)

	if j.fetcher != nil && j.fetcher.Cache() != nil {
		r, b, err := j.fetcher.Cache().Prune(fetch.DefaultMaxAge, fetch.DefaultMaxBytes)
		if err != nil {
			j.logger.Printf("[scheduler] maintenance: 清理 fetch 缓存失败: %v", err)
		} else {
			cacheRemoved, cacheFreed = r, b
		}
	}

	if j.mgr != nil {
		n, err := j.mgr.PruneSourceCache(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("清理孤儿 source_cache: %w", err))
		} else {
			orphanPruned = n
		}
	}

	if j.mrsCacheDir != "" {
		r, b, err := mrs.PruneCache(j.mrsCacheDir, mrs.DefaultTTL)
		if err != nil {
			j.logger.Printf("[scheduler] maintenance: 清理过期 .mrs 失败: %v", err)
		} else {
			mrsRemoved, mrsFreed = r, b
		}
	}

	tmpDir := j.tempDir
	if tmpDir == "" {
		tmpDir = os.TempDir()
	}
	for _, prefix := range []string{"subforge-self-", "subforge-text-"} {
		n, err := fsutil.CleanupTempDir(tmpDir, prefix, time.Hour)
		if err != nil {
			j.logger.Printf("[scheduler] maintenance: 清理临时文件(%s)失败: %v", prefix, err)
		}
		tmpRemoved += n
	}
	if j.backupTmpDir != "" {
		n, err := fsutil.CleanupTempDir(j.backupTmpDir, "", time.Hour)
		if err != nil {
			j.logger.Printf("[scheduler] maintenance: 清理 .backup-tmp 失败: %v", err)
		}
		tmpRemoved += n
	}

	if j.mgr != nil {
		if err := j.mgr.CheckpointWAL(ctx); err != nil {
			errs = append(errs, fmt.Errorf("WAL checkpoint: %w", err))
		}
	}

	j.logger.Printf("[scheduler] maintenance: fetch_cache 删除 %d (%dB) / 孤儿 source_cache %d / mrs 删除 %d (%dB) / 临时文件 %d",
		cacheRemoved, cacheFreed, orphanPruned, mrsRemoved, mrsFreed, tmpRemoved)
	return errors.Join(errs...)
}
