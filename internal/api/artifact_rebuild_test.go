// artifact_rebuild_test.go — 订阅产物后台重建器（任务 7）：rebuildArtifacts 单轮语义
// 的端到端测试。装配沿用 profileServer（暴露 *Server 供直调 rebuildArtifacts），
// 测试一律同步调用单轮方法，不依赖轮询 goroutine（StartArtifactRebuilder 的契约
// 用已取消的 ctx 单测）。
//
// 比较口径：重建产物与实时编译的 body 有两行天然不同——注释头的「生成时间」行
// （每次渲染现取、秒级精度）与 mihomo 内核给 ws 链接注入的随机 User-Agent 行
// ——归一化两行后再比较。正则统一收编在 artifact.go（volatileUALineRe /
// volatileGeneratedAtRe，生产侧内容指纹剥离与测试归一化共用），不重造。
// 版本号断言一律相对（rebuild 后 == 当前版本号），不写绝对数。
package api

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tktogether/subforge/internal/store"
	"github.com/tktogether/subforge/internal/subforge"
)

// rebuildEnv 起一个「启用机场 + 绑定/未绑定两个令牌」的服务，并暴露 *Server。
// artifactPoll 设成极小值只为后续 StartArtifactRebuilder 的生命周期测试兜底；
// 单轮语义测试不启动 goroutine。
func rebuildEnv(t *testing.T) (*httptest.Server, *Server, *subforge.Manager, subforge.Profile) {
	t.Helper()
	ts, srv, mgr := profileServer(t)
	srv.artifactPoll = 10 * time.Millisecond
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	profile, err := mgr.AddProfile(ctx, "方案A", "", "", "", true, 0)
	if err != nil {
		t.Fatalf("插入 profile: %v", err)
	}
	if err := mgr.CreateSubTokenWithProfile(ctx, "tok-bound", "绑定", "", "", "", "", "", profile.ID); err != nil {
		t.Fatalf("插入绑定令牌: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-plain", "不绑", "", "", "", "", ""); err != nil {
		t.Fatalf("插入普通令牌: %v", err)
	}
	return ts, srv, mgr, *profile
}

// normArtifactBody 折叠订阅正文里两行非确定内容（生成时间行、ws 链接随机
// User-Agent 行），供重建产物与实时 body 的稳定比较。
func normArtifactBody(s string) string {
	return volatileGeneratedAtRe.ReplaceAllString(volatileUALineRe.ReplaceAllString(s, "User-Agent: UA"), "生成时间: TS")
}

// TestRebuildArtifacts_WarmsAllTokens 两个令牌（一个绑方案一个不绑）→ rebuildArtifacts
// 后产物表两行；归属（ProfileID）、版本号与 ETag 正确；body 与实时编译一致
// （生成时间行与随机 User-Agent 行归一化后）。
func TestRebuildArtifacts_WarmsAllTokens(t *testing.T) {
	ts, srv, mgr, profile := rebuildEnv(t)
	ctx := context.Background()

	srv.rebuildArtifacts(ctx)

	for _, token := range []string{"tok-bound", "tok-plain"} {
		art, err := mgr.GetSubArtifact(ctx, token)
		if err != nil {
			t.Fatalf("读产物 %s: %v", token, err)
		}
		if art == nil {
			t.Fatalf("rebuildArtifacts 后令牌 %s 应有产物", token)
		}
	}
	bound, _ := mgr.GetSubArtifact(ctx, "tok-bound")
	plain, _ := mgr.GetSubArtifact(ctx, "tok-plain")

	// 归属：绑定令牌记方案 id，未绑定记 0。
	if bound.ProfileID != profile.ID {
		t.Fatalf("绑定令牌产物 profile_id = %d，应为 %d", bound.ProfileID, profile.ID)
	}
	if plain.ProfileID != 0 {
		t.Fatalf("未绑定令牌产物 profile_id = %d，应为 0", plain.ProfileID)
	}

	// 版本号与 ETag：rebuild 落库用本轮读到的当前版本号，ETag 为剥离易变行后的
	// body 内容指纹（与响应头同源）。
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if bound.Version != cur || plain.Version != cur {
		t.Fatalf("产物版本 %d/%d 应等于当前版本 %d", bound.Version, plain.Version, cur)
	}
	if bound.ETag != computeBodyETag(bound.Body) {
		t.Fatalf("绑定令牌 ETag %s 与内容指纹不符 %s", bound.ETag, computeBodyETag(bound.Body))
	}

	// 重建产物 vs 实时编译：target=clash.meta 是非默认组合，绕开产物命中拿到
	// 真正的实时 body；显式 target 与默认回落同目标，Params 等价、输出等价。
	for _, token := range []string{"tok-bound", "tok-plain"} {
		art, _ := mgr.GetSubArtifact(ctx, token)
		status, _, live := uiGet(t, ts, "/subscribe?token="+token+"&target=clash.meta")
		if status != http.StatusOK {
			t.Fatalf("实时拉取 %s status=%d body=%s", token, status, live)
		}
		if normArtifactBody(string(art.Body)) != normArtifactBody(live) {
			t.Fatalf("令牌 %s 重建产物与实时编译不一致：len %d vs %d", token, len(art.Body), len(live))
		}
	}
}

// TestRebuildArtifacts_DeletesOnRequiredFailure 机场 failure_policy=error 指向不可达
// 地址 → rebuild 后该令牌无产物；再拉取 → 502。分两步覆盖 rebuildOneToken 的两条
// 失败删除路径：健康源 + 必失败源并存时 engine.Run 部分成功、requiredFailedSources
// 非空；把健康源停用后所有来源失败、engine.Run 报错。两条路径都必须删产物。
func TestRebuildArtifacts_DeletesOnRequiredFailure(t *testing.T) {
	// 不可达上游：先起再关，端口必然拒绝连接，失败原因确定。
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	ts, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()
	critical, err := mgr.AddAirport(ctx, "关键机场", deadURL+"/sub", "", true)
	if err != nil {
		t.Fatalf("插入机场: %v", err)
	}
	if err := mgr.SetAirportFailurePolicy(ctx, critical.ID, subforge.AirportFailureError); err != nil {
		t.Fatalf("设置失败策略: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-dead", "死源", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌: %v", err)
	}

	// 阶段一：健康源（fixture）+ 必失败源并存 → requiredFailedSources 非空 → 删产物。
	srv.rebuildArtifacts(ctx)
	art, err := mgr.GetSubArtifact(ctx, "tok-dead")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if art != nil {
		t.Fatalf("必失败源（error 策略）失败的令牌不应留产物，got version=%d", art.Version)
	}

	// 再拉取：产物已被删，实时编译同样命中必失败源 → 502。
	st, _, body := uiGet(t, ts, "/subscribe?token=tok-dead")
	if st != http.StatusBadGateway {
		t.Fatalf("拉取 status=%d body=%s，error 策略下应 502", st, body)
	}

	// 阶段二：停用健康源 → 剩余唯一来源必失败 → engine.Run 报错 → 同样删产物。
	healthy, herr := mgr.ListAirports(ctx)
	if herr != nil {
		t.Fatalf("列机场: %v", herr)
	}
	for _, a := range healthy {
		if a.ID == critical.ID {
			continue
		}
		if _, err := mgr.UpdateAirport(ctx, a.ID, a.Name, a.SubscriptionURL, a.Remarks, false); err != nil {
			t.Fatalf("停用机场 %s: %v", a.Name, err)
		}
	}
	srv.rebuildArtifacts(ctx)
	art2, err := mgr.GetSubArtifact(ctx, "tok-dead")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if art2 != nil {
		t.Fatalf("engine.Run 失败的令牌不应留产物，got version=%d", art2.Version)
	}
}

// TestRebuildArtifacts_PicksUpVersionBump 先 rebuild，改分组（写路径自动 bump 全局
// 版本号）→ rebuildArtifacts 再次执行 → 产物 version == 当前版本。
func TestRebuildArtifacts_PicksUpVersionBump(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	srv.rebuildArtifacts(ctx)
	art1, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil || art1 == nil {
		t.Fatalf("首轮 rebuild 后应有产物: %v", err)
	}
	cur1, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if art1.Version != cur1 {
		t.Fatalf("首轮产物版本 %d 应等于当前版本 %d", art1.Version, cur1)
	}

	// 改分组：真实写路径，自动 bump 版本号（相对断言：+1）。
	if _, err := mgr.AddProxyGroup(ctx, "新分组", "select", ".*", "", 0, 0); err != nil {
		t.Fatalf("加分组: %v", err)
	}
	cur2, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if cur2 != cur1+1 {
		t.Fatalf("加分组后版本号应 +1：%d → %d", cur1, cur2)
	}

	srv.rebuildArtifacts(ctx)
	art2, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil || art2 == nil {
		t.Fatalf("二轮 rebuild 后应有产物: %v", err)
	}
	if art2.Version != cur2 {
		t.Fatalf("二轮产物版本 %d 应等于 bump 后的当前版本 %d", art2.Version, cur2)
	}
}

// TestRebuildArtifacts_DisabledModeSkips artifact_mode=0 → rebuildArtifacts 整轮跳过，
// 产物表仍空。
func TestRebuildArtifacts_DisabledModeSkips(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()
	if err := mgr.SetSettings(ctx, map[string]string{subforge.ArtifactModeKey: "0"}); err != nil {
		t.Fatalf("关闭产物模式: %v", err)
	}

	srv.rebuildArtifacts(ctx)

	for _, token := range []string{"tok-bound", "tok-plain"} {
		art, err := mgr.GetSubArtifact(ctx, token)
		if err != nil {
			t.Fatalf("读产物 %s: %v", token, err)
		}
		if art != nil {
			t.Fatalf("模式关闭时 rebuildArtifacts 不应落产物，令牌 %s got version=%d", token, art.Version)
		}
	}
}

// TestStartArtifactRebuilderLifecycle StartArtifactRebuilder 的启动契约：
// subManager 为 nil → 空操作；ctx 已取消 → 预热轮不执行、goroutine 立即退出
// （产物表保持空）。轮询 goroutine 的正常路径不在此测——单轮语义已由上面
// 同步调用覆盖。
func TestStartArtifactRebuilderLifecycle(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 已取消：预热轮与轮询都必须直接退出
	srv.StartArtifactRebuilder(ctx)

	time.Sleep(100 * time.Millisecond)
	art, err := mgr.GetSubArtifact(context.Background(), "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if art != nil {
		t.Fatalf("已取消的 ctx 不应触发预热重建，got version=%d", art.Version)
	}

	// nil subManager：空操作，不 panic、不 spawn。
	(&Server{}).StartArtifactRebuilder(context.Background())
}

// --- 任务 10：条件覆盖补测——重建器各错误/跳过臂的真实行为用例 ---
//
// 故障注入手段全部落在测试自建的临时 SQLite 上（mgr.DB().Raw() 直连同一连接池）：
// 触发器 RAISE(ABORT) 让 DELETE/INSERT 必失败、脏数据让 Scan 必失败、DROP TABLE
// 让整表读必失败——都是真实数据库层面的失败，不 mock。每个用例断言的可见结果：
// 跳过/保留/重建，而不是「跑过了就行」。

// rawExec 通过 Manager 底层连接池执行一条 SQL（本节故障注入专用）。
func rawExec(t *testing.T, mgr *subforge.Manager, query string, args ...any) {
	t.Helper()
	if _, err := mgr.DB().Raw().Exec(query, args...); err != nil {
		t.Fatalf("执行注入 SQL %q: %v", query, err)
	}
}

// forbidArtifactDelete 建 BEFORE DELETE 触发器，令 DeleteSubArtifact 必失败
// （RAISE(ABORT)；行存在时才触发，删不存在的行依旧成功——与真实删除语义一致）。
func forbidArtifactDelete(t *testing.T, mgr *subforge.Manager) {
	t.Helper()
	rawExec(t, mgr,
		"CREATE TRIGGER subforge_test_no_del BEFORE DELETE ON sub_artifacts "+
			"BEGIN SELECT RAISE(ABORT, 'test: 产物删除被禁'); END;")
}

// forbidArtifactSave 建 BEFORE INSERT 触发器，令 SaveSubArtifact 必失败。
func forbidArtifactSave(t *testing.T, mgr *subforge.Manager) {
	t.Helper()
	rawExec(t, mgr,
		"CREATE TRIGGER subforge_test_no_ins BEFORE INSERT ON sub_artifacts "+
			"BEGIN SELECT RAISE(ABORT, 'test: 产物写入被禁'); END;")
}

// TestStartArtifactRebuilder_ZeroPollUsesDefault artifactPoll 为零值（未配置）时按
// defaultArtifactPoll 兜底启动（StartArtifactRebuilder 的 poll<=0 真臂）。ctx 已取消：
// 预热轮与轮询 goroutine 都立即退出，产物表保持空。
func TestStartArtifactRebuilder_ZeroPollUsesDefault(t *testing.T) {
	// 注意：直接用 profileServer，不经过 rebuildEnv——后者会把 poll 设成 10ms（假臂）。
	_, srv, mgr := profileServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-plain", "不绑", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌: %v", err)
	}
	if srv.artifactPoll != 0 {
		t.Fatalf("前置条件：profileServer 的 artifactPoll 应为零值，got %v", srv.artifactPoll)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	srv.StartArtifactRebuilder(cancelled)

	time.Sleep(100 * time.Millisecond)
	art, err := mgr.GetSubArtifact(context.Background(), "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if art != nil {
		t.Fatalf("零值 poll + 已取消 ctx 不应触发预热重建，got version=%d", art.Version)
	}
}

// TestRebuildArtifacts_SkipsRoundOnVersionReadError 版本号 config 值被写坏（非整数）
// → ArtifactVersion 报错 → 整轮跳过：已有产物原样保留（不重建、不误删）。
func TestRebuildArtifacts_SkipsRoundOnVersionReadError(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	// 先正常重建一轮，两个令牌都有产物。
	srv.rebuildArtifacts(ctx)
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}

	// 写坏版本号：真实的脏数据（手动改库），ArtifactVersion 解析必报错。
	rawExec(t, mgr, "UPDATE config SET value = 'not-an-int' WHERE key = ?", store.ArtifactVersionConfigKey)
	srv.rebuildArtifacts(ctx)

	for _, token := range []string{"tok-bound", "tok-plain"} {
		art, err := mgr.GetSubArtifact(ctx, token)
		if err != nil {
			t.Fatalf("读产物 %s: %v", token, err)
		}
		if art == nil || art.Version != cur {
			t.Fatalf("版本号读失败后整轮应跳过：令牌 %s 的产物应保持 version=%d 原样，got %+v", token, cur, art)
		}
	}
}

// TestRebuildArtifacts_SkipsRoundOnListSubTokensError 令牌表整表不可读（DROP）→
// ListSubTokens 报错 → 整轮跳过：已有产物原样保留。
func TestRebuildArtifacts_SkipsRoundOnListSubTokensError(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	srv.rebuildArtifacts(ctx)
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}

	rawExec(t, mgr, "DROP TABLE sub_tokens")
	srv.rebuildArtifacts(ctx)

	for _, token := range []string{"tok-bound", "tok-plain"} {
		art, err := mgr.GetSubArtifact(ctx, token)
		if err != nil {
			t.Fatalf("读产物 %s: %v", token, err)
		}
		if art == nil || art.Version != cur {
			t.Fatalf("令牌表读失败后整轮应跳过：令牌 %s 的产物应保持 version=%d 原样，got %+v", token, cur, art)
		}
	}
}

// TestRebuildArtifacts_SkipsTokenBoundToDisabledProfile 绑定停用方案的令牌整轮跳过
// （复合条件 !p.Enabled 真臂）：旧产物保留不被误删（跳过正是为了防误删），其它
// 令牌照常重建出新版本产物。
func TestRebuildArtifacts_SkipsTokenBoundToDisabledProfile(t *testing.T) {
	_, srv, mgr := profileServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	off, err := mgr.AddProfile(ctx, "停用方案", "", "", "", false, 0)
	if err != nil {
		t.Fatalf("插入停用方案: %v", err)
	}
	if err := mgr.CreateSubTokenWithProfile(ctx, "tok-off", "停用绑定", "", "", "", "", "", off.ID); err != nil {
		t.Fatalf("插入绑定令牌: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-plain", "不绑", "", "", "", "", ""); err != nil {
		t.Fatalf("插入普通令牌: %v", err)
	}

	// 给停用绑定的令牌预置一份旧产物（真实 SaveSubArtifact），再 bump 制造过期。
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if err := mgr.SaveSubArtifact(ctx, store.SubArtifact{
		Token: "tok-off", Version: cur, Body: []byte("stale-body"), ETag: computeBodyETag([]byte("stale-body")),
	}); err != nil {
		t.Fatalf("预置旧产物: %v", err)
	}
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("bump 版本号: %v", err)
	}

	srv.rebuildArtifacts(ctx)

	// 停用绑定的令牌：被跳过，旧产物原样保留。
	art, err := mgr.GetSubArtifact(ctx, "tok-off")
	if err != nil {
		t.Fatalf("读产物 tok-off: %v", err)
	}
	if art == nil || art.Version != cur || string(art.Body) != "stale-body" {
		t.Fatalf("停用绑定的令牌应被跳过且旧产物原样保留 version=%d，got %+v", cur, art)
	}

	// 未绑定令牌：照常重建，落最新版本号（首轮冷启动填充 source_cache 会额外推进一次）。
	afterCur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读当前版本号: %v", err)
	}
	plain, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil {
		t.Fatalf("读产物 tok-plain: %v", err)
	}
	if plain == nil || afterCur < cur+1 || plain.Version != afterCur || len(plain.Body) == 0 {
		t.Fatalf("未绑定令牌应照常重建出最新 version=%d（>= %d）的产物，got %+v", afterCur, cur+1, plain)
	}
}

// TestRebuildArtifacts_SkipsTokenOnArtifactReadError 单个令牌的产物行损坏
// （profile_id 塞入非整数文本，Scan 必失败）→ 该令牌跳过且行原样保留（不误删），
// 其它令牌照常重建。
func TestRebuildArtifacts_SkipsTokenOnArtifactReadError(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	rawExec(t, mgr, "INSERT INTO sub_artifacts (token, profile_id, version, body, etag, generated_at) "+
		"VALUES ('tok-plain', 'corrupted', 1, 'old-body', 'e', 1)")
	if _, err := mgr.GetSubArtifact(ctx, "tok-plain"); err == nil {
		t.Fatalf("前置条件：损坏行应导致 GetSubArtifact 报错")
	}
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("bump 版本号: %v", err)
	}

	srv.rebuildArtifacts(ctx)

	// 损坏行原样保留（读失败的令牌绝不误删）。
	var version int64
	var body string
	if err := mgr.DB().Raw().QueryRow(
		"SELECT version, body FROM sub_artifacts WHERE token = 'tok-plain'").Scan(&version, &body); err != nil {
		t.Fatalf("读损坏行: %v", err)
	}
	if version != 1 || body != "old-body" {
		t.Fatalf("读失败的令牌应被跳过且损坏行原样保留，got version=%d body=%q", version, body)
	}

	// 健康令牌照常重建。
	bound, err := mgr.GetSubArtifact(ctx, "tok-bound")
	if err != nil {
		t.Fatalf("读产物 tok-bound: %v", err)
	}
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if bound == nil || bound.Version != cur {
		t.Fatalf("健康令牌应照常重建出 version=%d 的产物，got %+v", cur, bound)
	}
}

// TestRebuildArtifacts_RebuildsAgedArtifact 产物版本仍是当前版本、但年龄超过刷新
// 间隔 → 视为过期并重建（年龄臂真值）：重建后 GeneratedAt 刷新、版本号不变。
func TestRebuildArtifacts_RebuildsAgedArtifact(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	srv.rebuildArtifacts(ctx)
	old, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil || old == nil {
		t.Fatalf("首轮 rebuild 后应有产物: %v", err)
	}
	cur, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("读产物版本号: %v", err)
	}
	if old.Version != cur {
		t.Fatalf("前置条件：产物版本 %d 应等于当前版本 %d", old.Version, cur)
	}

	// 同版本重写把时间戳改到 2 小时前（默认刷新间隔 30 分钟）：版本守卫允许同版本
	// 幂等刷新，产物变成「版本最新但超龄」。
	aged := time.Now().Add(-2 * time.Hour).UTC()
	if err := mgr.SaveSubArtifact(ctx, store.SubArtifact{
		Token: "tok-plain", ProfileID: old.ProfileID, Version: cur,
		Body: old.Body, ETag: old.ETag, GeneratedAt: aged,
	}); err != nil {
		t.Fatalf("把产物时间戳改旧: %v", err)
	}

	srv.rebuildArtifacts(ctx)

	fresh, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if fresh == nil {
		t.Fatalf("超龄产物应被重建")
	}
	if fresh.Version != cur {
		t.Fatalf("重建后版本应仍是当前版本 %d，got %d", cur, fresh.Version)
	}
	if !fresh.GeneratedAt.After(aged) {
		t.Fatalf("超龄产物应被重建出新时间戳（晚于 %v），got %v", aged, fresh.GeneratedAt)
	}
}

// TestRebuildOneTokenBuildFailureKeepsArtifactOnDeleteError 构建失败（全部机场停用
// → 没有启用的订阅 → 400）时删旧产物；删除本身被触发器拒绝 → 只记日志、旧产物
// 原样保留（status!=0 真臂 + 删除失败臂两臂）。
func TestRebuildOneTokenBuildFailureKeepsArtifactOnDeleteError(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	srv.rebuildArtifacts(ctx)
	old, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil || old == nil {
		t.Fatalf("首轮 rebuild 后应有产物: %v", err)
	}
	staleCur := old.Version

	forbidArtifactDelete(t, mgr)
	// 停用全部机场：buildSubscription 的「没有启用的订阅或自建节点」→ 400。
	airports, err := mgr.ListAirports(ctx)
	if err != nil {
		t.Fatalf("列机场: %v", err)
	}
	for _, a := range airports {
		if _, err := mgr.UpdateAirport(ctx, a.ID, a.Name, a.SubscriptionURL, a.Remarks, false); err != nil {
			t.Fatalf("停用机场 %s: %v", a.Name, err)
		}
	}
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("bump 版本号: %v", err)
	}

	srv.rebuildArtifacts(ctx)

	// 构建失败路径尝试删旧产物，但删除失败：产物原样保留（未被删除、也未被重写）。
	kept, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if kept == nil {
		t.Fatalf("构建失败且删除失败时旧产物应保留（只记日志，下轮重建重试）")
	}
	if kept.Version != staleCur {
		t.Fatalf("旧产物应原样保留 version=%d，got version=%d（被重写说明没走构建失败路径）", staleCur, kept.Version)
	}
}

// TestRebuildArtifactsDeleteFailureKeepsArtifactOnRunFailures 引擎两段失败路径
// （必失败源失败 / engine.Run 报错）都尝试删旧产物，删除被触发器拒绝 → 只记日志、
// 产物保留（两条删除失败臂的真值）。
func TestRebuildArtifactsDeleteFailureKeepsArtifactOnRunFailures(t *testing.T) {
	// 不可达上游：先起再关，端口必然拒绝连接，失败原因确定。
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	// 阶段〇：只有健康源，正常重建，tok-plain 有产物。
	srv.rebuildArtifacts(ctx)
	old, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil || old == nil {
		t.Fatalf("首轮 rebuild 后应有产物: %v", err)
	}
	staleCur := old.Version

	// 阶段一：加 error 策略的死源 → engine.Run 部分成功、requiredFailedSources 非空
	// → 尝试删旧产物；删除被拒绝 → 产物保留。
	critical, err := mgr.AddAirport(ctx, "关键机场", deadURL+"/sub", "", true)
	if err != nil {
		t.Fatalf("插入机场: %v", err)
	}
	if err := mgr.SetAirportFailurePolicy(ctx, critical.ID, subforge.AirportFailureError); err != nil {
		t.Fatalf("设置失败策略: %v", err)
	}
	forbidArtifactDelete(t, mgr)
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("bump 版本号: %v", err)
	}
	srv.rebuildArtifacts(ctx)
	kept, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if kept == nil || kept.Version != staleCur {
		t.Fatalf("必失败源失败 + 删除失败：旧产物应原样保留 version=%d，got %+v", staleCur, kept)
	}

	// 阶段二：停用健康源 → 剩余唯一来源必失败 → engine.Run 报错 → 尝试删除同样被
	// 拒绝 → 产物保留。
	airports, err := mgr.ListAirports(ctx)
	if err != nil {
		t.Fatalf("列机场: %v", err)
	}
	for _, a := range airports {
		if a.ID == critical.ID {
			continue
		}
		if _, err := mgr.UpdateAirport(ctx, a.ID, a.Name, a.SubscriptionURL, a.Remarks, false); err != nil {
			t.Fatalf("停用机场 %s: %v", a.Name, err)
		}
	}
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("bump 版本号: %v", err)
	}
	srv.rebuildArtifacts(ctx)
	kept2, err := mgr.GetSubArtifact(ctx, "tok-plain")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if kept2 == nil || kept2.Version != staleCur {
		t.Fatalf("engine.Run 失败 + 删除失败：旧产物应原样保留 version=%d，got %+v", staleCur, kept2)
	}
}

// TestRebuildArtifacts_StopsWhenContextCancelledMidLoop 令牌循环每轮先查 ctx：第一个
// 令牌的上游拉取中途取消 ctx（机场 HTTP handler 里触发），下一轮检查直接返回，
// 剩余令牌不再处理、不落产物。
func TestRebuildArtifacts_StopsWhenContextCancelledMidLoop(t *testing.T) {
	_, srv, mgr := profileServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}

	// 取消触发器机场：handler 一被拉取就取消 rebuild 的 ctx 再挂住——保证取消
	// 发生在第一个令牌的 engine.Run 期间，且该次拉取必然失败（fetchCtx 随父 ctx 死）。
	loopCtx, cancelLoop := context.WithCancel(context.Background())
	block := make(chan struct{})
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelLoop()
		<-block
	}))
	t.Cleanup(func() { close(block); cancelSrv.Close() })
	if _, err := mgr.AddAirport(ctx, "取消机场", cancelSrv.URL+"/sub", "", true); err != nil {
		t.Fatalf("插入取消机场: %v", err)
	}

	if err := mgr.CreateSubToken(ctx, "tok-a", "甲", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌甲: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-b", "乙", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌乙: %v", err)
	}

	srv.rebuildArtifacts(loopCtx)

	for _, token := range []string{"tok-a", "tok-b"} {
		art, err := mgr.GetSubArtifact(context.Background(), token)
		if err != nil {
			t.Fatalf("读产物 %s: %v", token, err)
		}
		if art != nil {
			t.Fatalf("ctx 中途取消后循环应立即停止，令牌 %s 不应落产物，got version=%d", token, art.Version)
		}
	}
}

// --- 评审 finding 2：跳过类日志按状态迁移节流 ---
//
// 5s 轮询 × 每轮必打 = 日志噪音：绑定停用方案的令牌一天可刷 ≈1.7 万行同样的
// 「绑定方案不可用」。节流口径：只在问题出现/消失的状态迁移沿各记一行，且文案
// 改为「跳过该令牌（其余令牌照常处理）」——旧文案「本轮跳过」言过其实。

// countLogLines 统计捕获的日志行里含 substr 的条数。
func countLogLines(lb *LogBuffer, substr string) int {
	n := 0
	for _, e := range lb.All() {
		if strings.Contains(e.Line, substr) {
			n++
		}
	}
	return n
}

// TestRebuildArtifacts_SkipLogThrottledByStateTransition 绑定停用方案的令牌：
// 第一轮记一条跳过行，第二轮不再记（持续问题静默）；方案重新启用后第三轮恰好
// 一条恢复行，第四轮完全静默。恢复后节流器不留残留条目。
func TestRebuildArtifacts_SkipLogThrottledByStateTransition(t *testing.T) {
	_, srv, mgr := profileServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "机场A", fixtureURL(t), "备注", true); err != nil {
		t.Fatalf("插入 airport: %v", err)
	}
	off, err := mgr.AddProfile(ctx, "停用方案", "", "", "", false, 0)
	if err != nil {
		t.Fatalf("插入停用方案: %v", err)
	}
	if err := mgr.CreateSubTokenWithProfile(ctx, "tok-off", "停用绑定", "", "", "", "", "", off.ID); err != nil {
		t.Fatalf("插入绑定令牌: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-plain", "不绑", "", "", "", "", ""); err != nil {
		t.Fatalf("插入普通令牌: %v", err)
	}

	// 捕获日志：profileServer 默认 logger 是 io.Discard，换成 LogBuffer。
	lb := NewLogBuffer(0)
	srv.logger = log.New(lb, "", 0)

	skipPhrase := "绑定的方案不可用，跳过该令牌（其余令牌照常处理）"
	recoverPhrase := "绑定的方案已恢复"

	// 第一轮：问题出现 → 恰好一条跳过行（其余令牌的重建日志不算）。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("第一轮应恰好一条跳过行，got %d:\n%v", got, lb.All())
	}

	// 第二轮：问题持续 → 静默，不再新增。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("第二轮持续问题应静默（仍为 1 条），got %d", got)
	}

	// 重新启用方案：真实写路径。
	if err := mgr.UpdateProfile(ctx, off.ID, off.Name, off.Description, off.Config, off.Pipeline, true, off.SortOrder); err != nil {
		t.Fatalf("启用方案: %v", err)
	}

	// 第三轮：问题消失 → 恰好一条恢复行，不再补跳过行。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("恢复轮不应再记跳过行（仍为 1 条），got %d", got)
	}
	if got := countLogLines(lb, recoverPhrase); got != 1 {
		t.Fatalf("恢复轮应恰好一条恢复行，got %d:\n%v", got, lb.All())
	}

	// 第四轮：健康态完全静默。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, recoverPhrase); got != 1 {
		t.Fatalf("恢复后继续健康应静默（仍为 1 条恢复行），got %d", got)
	}
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("恢复后继续健康不应再记跳过行，got %d", got)
	}
	// 白盒：恢复即清条目，节流器不留任何残留（健康令牌从不入 map）。
	if len(srv.artifactSkips.lastBad) != 0 {
		t.Fatalf("恢复后节流器应无残留条目，got %v", srv.artifactSkips.lastBad)
	}
}

// TestRebuildArtifacts_ReadErrorSkipLogThrottledAndPruned 产物行不可读的令牌：
// 跳过行同样只在问题出现时记一次；令牌删除后（不再出现在清单里）节流器的
// 残留条目被清理——map 不随令牌增删无界增长。
func TestRebuildArtifacts_ReadErrorSkipLogThrottledAndPruned(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	ctx := context.Background()

	lb := NewLogBuffer(0)
	srv.logger = log.New(lb, "", 0)

	// 真实脏数据：tok-plain 的产物行 profile_id 塞入非整数文本，Scan 必失败。
	rawExec(t, mgr, "INSERT INTO sub_artifacts (token, profile_id, version, body, etag, generated_at) "+
		"VALUES ('tok-plain', 'corrupted', 1, 'old-body', 'e', 1)")

	skipPhrase := "产物失败，跳过该令牌（其余令牌照常处理）"
	recoverPhrase := "产物读取已恢复"

	// 第一轮：问题出现 → 恰好一条跳过行。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("第一轮应恰好一条读产物失败跳过行，got %d:\n%v", got, lb.All())
	}
	if len(srv.artifactSkips.lastBad) != 1 {
		t.Fatalf("问题态应在节流器中留一个条目，got %v", srv.artifactSkips.lastBad)
	}

	// 第二轮：问题持续 → 静默。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("第二轮持续问题应静默（仍为 1 条），got %d", got)
	}

	// 删除该令牌：下一轮它不再出现在令牌清单里，节流器清理残留。
	if err := mgr.DeleteSubToken(ctx, "tok-plain"); err != nil {
		t.Fatalf("删除令牌: %v", err)
	}
	srv.rebuildArtifacts(ctx)
	if len(srv.artifactSkips.lastBad) != 0 {
		t.Fatalf("令牌删除后节流器应清理其残留条目，got %v", srv.artifactSkips.lastBad)
	}
	if got := countLogLines(lb, skipPhrase); got != 1 {
		t.Fatalf("清理轮不应新增跳过行，got %d", got)
	}
	if got := countLogLines(lb, recoverPhrase); got != 0 {
		t.Fatalf("令牌已删除，不应出现恢复行，got %d", got)
	}
}

// TestRebuildOneToken_ShutdownCancelKeepsArtifact 停机取消不是上游失败（评审
// 相邻守卫）：serve 关闭取消整轮 ctx 时 engine.Run 必然报错，但这不该被误读成
// 上游故障——旧产物不得删除（下个预热轮自愈），日志按「停机取消，不动产物」记。
// 旧实现在这里记「引擎执行失败…删除旧产物」并徒劳尝试删除（ctx 已死，删除必报错）。
func TestRebuildOneToken_ShutdownCancelKeepsArtifact(t *testing.T) {
	_, srv, mgr := profileServer(t)
	ctx := context.Background()

	// 慢上游：handler 先睡 300ms 再吐 fixture——保证取消（取消机场 handler 一进
	// 就取消 ctx）先于任何来源完成，全部来源随 ctx 一起失败 → engine.Run 必然
	// 报错，守卫的前置条件确定。
	buf, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mixed-subscription.txt"))
	if err != nil {
		t.Fatalf("读取 fixture: %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write(buf)
	}))
	t.Cleanup(slow.Close)

	// 预热一轮（健康 ctx）：两个令牌都有产物。
	if _, err := mgr.AddAirport(ctx, "慢机场", slow.URL+"/sub", "", true); err != nil {
		t.Fatalf("插入慢机场: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-a", "甲", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌甲: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-b", "乙", "", "", "", "", ""); err != nil {
		t.Fatalf("插入令牌乙: %v", err)
	}
	srv.rebuildArtifacts(ctx)
	old, err := mgr.GetSubArtifact(ctx, "tok-a")
	if err != nil || old == nil {
		t.Fatalf("预热后 tok-a 应有产物: %v", err)
	}
	staleCur := old.Version

	// 拨老源缓存：第二轮的拉取必须真出网，慢机场不能靠缓存躲过取消。
	rawExec(t, mgr, "UPDATE source_cache SET fetched_at = fetched_at - 7200")

	// 取消触发器机场：真实写路径（AddAirport 自动 bump 版本号，两个令牌的产物
	// 都过期），handler 一被拉取就取消本轮 ctx 再挂住。
	loopCtx, cancelLoop := context.WithCancel(context.Background())
	block := make(chan struct{})
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelLoop()
		<-block
	}))
	t.Cleanup(func() { close(block); cancelSrv.Close() })
	if _, err := mgr.AddAirport(ctx, "取消机场", cancelSrv.URL+"/sub", "", true); err != nil {
		t.Fatalf("插入取消机场: %v", err)
	}

	lb := NewLogBuffer(0)
	srv.logger = log.New(lb, "", 0)

	srv.rebuildArtifacts(loopCtx)

	// tok-a 走到 engine.Run 且因停机取消报错：旧产物原样保留。
	kept, err := mgr.GetSubArtifact(ctx, "tok-a")
	if err != nil {
		t.Fatalf("读产物: %v", err)
	}
	if kept == nil || kept.Version != staleCur {
		t.Fatalf("停机取消不应删除旧产物（应保持 version=%d），got %+v", staleCur, kept)
	}
	// 日志口径：恰好一条「停机取消」，没有任何「引擎执行失败 / 删除旧产物」。
	if got := countLogLines(lb, "停机取消"); got != 1 {
		t.Fatalf("应恰好一条停机取消日志，got %d:\n%v", got, lb.All())
	}
	if got := countLogLines(lb, "删除旧产物"); got != 0 {
		t.Fatalf("停机取消不应触发删除（含徒劳的失败删除），got %d 条相关日志:\n%v", got, lb.All())
	}
	if got := countLogLines(lb, "引擎执行失败"); got != 0 {
		t.Fatalf("停机取消不应记为引擎执行失败，got %d", got)
	}
}

// TestWakeArtifactRebuildNonBlocking 验证未启动 rebuilder / 连续多次 wake 均不阻塞，
// 且启动后收到 wake 立即执行重建（远小于 artifactPoll 兜底周期）。
func TestWakeArtifactRebuildNonBlocking(t *testing.T) {
	_, srv, mgr, _ := rebuildEnv(t)
	srv.artifactPoll = 10 * time.Second // 足够长，确保重建由 wake 触发而非 tick

	// 1) 未启动 rebuilder 时连续多次 wake 不阻塞。
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10; i++ {
			srv.wakeArtifactRebuild()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("未启动 rebuilder 时 wakeArtifactRebuild 不应阻塞")
	}

	// 2) 启动 rebuilder（预热跑完一轮后进入 select 等待）。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.StartArtifactRebuilder(ctx)

	waitLatest := func(minVer int64, label string) int64 {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur, cerr := mgr.ArtifactVersion(ctx)
			art, aerr := mgr.GetSubArtifact(ctx, "tok-plain")
			if cerr == nil && aerr == nil && art != nil && cur >= minVer && art.Version == cur {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _ := mgr.ArtifactVersion(ctx)
		art, _ := mgr.GetSubArtifact(ctx, "tok-plain")
		t.Fatalf("%s: 等待产物追平最新 version=%d (>=%d) 超时，got=%+v", label, cur, minVer, art)
		return 0
	}

	cur0, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion: %v", err)
	}
	cur1 := waitLatest(cur0, "预热")

	// 3) bump 版本后调用 wakeArtifactRebuild，必须在远小于 10s poll 周期内重建完成。
	if err := mgr.BumpArtifactVersion(ctx); err != nil {
		t.Fatalf("BumpArtifactVersion: %v", err)
	}
	cur2, err := mgr.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion: %v", err)
	}
	start := time.Now()
	srv.wakeArtifactRebuild()
	waitLatest(cur2, "wake 重建")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("wake 重建耗时过长: %s", elapsed)
	}
	_ = cur1
}

// TestRebuildOneToken_FailureAndWarningLogsThrottled 连续多轮失败仅记录一次，
// 恢复后记录一次恢复日志；相同 warnings 连续多轮仅记录一次。
func TestRebuildOneToken_FailureAndWarningLogsThrottled(t *testing.T) {
	_, srv, mgr := profileServer(t)
	ctx := context.Background()

	// 起一个始终 500 的上游（触发 engine.Run 失败）。
	failFlag := true
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failFlag {
			http.Error(w, "upstream boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("proxies:\n  - name: ok-node\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n"))
	}))
	defer up.Close()

	if _, err := mgr.AddAirport(ctx, "不稳定机场", up.URL+"/sub", "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	if err := mgr.CreateSubToken(ctx, "tok-throttle", "节流测试", "", "", "", "", ""); err != nil {
		t.Fatalf("CreateSubToken: %v", err)
	}

	lb := NewLogBuffer(0)
	srv.logger = log.New(lb, "", 0)

	// 连续 3 轮失败：仅打印 1 次「引擎执行失败」。
	for i := 0; i < 3; i++ {
		srv.rebuildArtifacts(ctx)
	}
	if got := countLogLines(lb, "引擎执行失败"); got != 1 {
		t.Fatalf("连续 3 轮 engine.Run 失败应仅打印 1 次，got %d:\n%v", got, lb.All())
	}

	// 恢复成功：打印 1 次恢复日志。
	failFlag = false
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, "已恢复"); got != 1 {
		t.Fatalf("恢复后应打印 1 次恢复日志，got %d:\n%v", got, lb.All())
	}

	// 再次健康轮：无新增。
	srv.rebuildArtifacts(ctx)
	if got := countLogLines(lb, "已恢复"); got != 1 {
		t.Fatalf("持续健康不应重复打印恢复日志，got %d", got)
	}
	if got := countLogLines(lb, "引擎执行失败"); got != 1 {
		t.Fatalf("持续健康不应新增失败日志，got %d", got)
	}

	// 验证 warnings 节流器。
	w1 := []string{"warn-a", "warn-b"}
	if !srv.artifactSkips.shouldLogWarnings("tok-throttle", w1) {
		t.Fatal("首次 warnings 应打印")
	}
	if srv.artifactSkips.shouldLogWarnings("tok-throttle", w1) {
		t.Fatal("相同 warnings 应静默")
	}
	if !srv.artifactSkips.shouldLogWarnings("tok-throttle", []string{"warn-c"}) {
		t.Fatal("变化后的 warnings 应打印")
	}
	if srv.artifactSkips.shouldLogWarnings("tok-throttle", nil) {
		t.Fatal("空 warnings 不应打印")
	}
}
