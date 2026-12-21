package subforge

import (
	"context"
	"testing"
)

func TestSetSettingsSingleTxAndSingleBump(t *testing.T) {
	ctx := context.Background()
	m := newSettingsManager(t)

	before, err := m.db.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion before: %v", err)
	}

	// 一次写 3 个设置项：不得因 SetMaxOpenConns(1) 死锁，且版本号恰好 +1。
	if err := m.SetSettings(ctx, map[string]string{
		"script.enabled":      "true",
		"subscheck.enabled":   "true",
		"rules.manifest_path": "/tmp/m.yaml",
	}); err != nil {
		t.Fatalf("SetSettings 3 keys: %v", err)
	}

	after, err := m.db.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion after: %v", err)
	}
	if after != before+1 {
		t.Fatalf("ArtifactVersion = %d, want %d (before=%d)", after, before+1, before)
	}

	// 空 map 不应 bump 版本号。
	if err := m.SetSettings(ctx, map[string]string{}); err != nil {
		t.Fatalf("SetSettings empty: %v", err)
	}
	afterEmpty, err := m.db.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion after empty: %v", err)
	}
	if afterEmpty != after {
		t.Fatalf("空 SetSettings 不应 bump: got %d, want %d", afterEmpty, after)
	}
}

func TestSetSettingsTxRollbackOnDBError(t *testing.T) {
	ctx := context.Background()
	m := newSettingsManager(t)

	// 铺底旧值
	if err := m.SetSettings(ctx, map[string]string{
		"script.enabled":      "false",
		"subscheck.enabled":   "false",
		"rules.manifest_path": "/old/manifest.yaml",
	}); err != nil {
		t.Fatalf("seed SetSettings: %v", err)
	}

	before, err := m.db.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion before: %v", err)
	}

	// 注入 SQLite 触发器：写入 rules.manifest_path 时报错，验证整个事务回滚且版本号不变。
	if _, err := m.db.Raw().ExecContext(ctx, `
		CREATE TRIGGER fail_manifest_update
		BEFORE UPDATE ON config
		WHEN NEW.key = 'rules.manifest_path'
		BEGIN
			SELECT RAISE(ABORT, 'injected failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	err = m.SetSettings(ctx, map[string]string{
		"script.enabled":      "true",
		"subscheck.enabled":   "true",
		"rules.manifest_path": "/new/manifest.yaml",
	})
	if err == nil {
		t.Fatal("触发器应导致 SetSettings 失败")
	}

	// 全部旧值应保留（因为 map 遍历顺序随机，任意一项若未回滚都会暴露）。
	for k, want := range map[string]string{
		"script.enabled":      "false",
		"subscheck.enabled":   "false",
		"rules.manifest_path": "/old/manifest.yaml",
	} {
		got, gerr := m.GetConfig(ctx, k)
		if gerr != nil {
			t.Fatalf("GetConfig(%s): %v", k, gerr)
		}
		if got != want {
			t.Fatalf("回滚失败: %s = %q, want %q", k, got, want)
		}
	}

	after, err := m.db.ArtifactVersion(ctx)
	if err != nil {
		t.Fatalf("ArtifactVersion after: %v", err)
	}
	if after != before {
		t.Fatalf("事务回滚后 ArtifactVersion = %d, want 不变 %d", after, before)
	}
}

func TestSourceCachePrunedOnAirportChange(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)

	const (
		sharedURL = "https://shared.example/sub"
		oldURL    = "https://old.example/sub"
		newURL    = "https://new.example/sub"
	)
	a1, err := m.AddAirport(ctx, "A1", oldURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := m.AddAirport(ctx, "A2", sharedURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	a3, err := m.AddAirport(ctx, "A3", sharedURL, "", true)
	if err != nil {
		t.Fatal(err)
	}

	if err := m.PutSourceCache(ctx, oldURL, []byte("old-body")); err != nil {
		t.Fatal(err)
	}
	if err := m.PutSourceCache(ctx, sharedURL, []byte("shared-body")); err != nil {
		t.Fatal(err)
	}

	// 改 A1 的 URL：oldURL 变孤儿应被清理，sharedURL 不受影响。
	if _, err := m.UpdateAirport(ctx, a1.ID, "A1", newURL, "", true); err != nil {
		t.Fatalf("UpdateAirport: %v", err)
	}
	if _, _, ok, err := m.GetSourceCache(ctx, oldURL); err != nil || ok {
		t.Fatalf("改 URL 后旧缓存应被清理: ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := m.GetSourceCache(ctx, sharedURL); err != nil || !ok {
		t.Fatalf("仍在使用的共享缓存不应被清理: ok=%v err=%v", ok, err)
	}

	// 删 A2：A3 仍引用 sharedURL，缓存应保留。
	if err := m.DeleteAirport(ctx, a2.ID); err != nil {
		t.Fatalf("DeleteAirport A2: %v", err)
	}
	if _, _, ok, err := m.GetSourceCache(ctx, sharedURL); err != nil || !ok {
		t.Fatalf("仍有 A3 引用时 sharedURL 不应被清理: ok=%v err=%v", ok, err)
	}

	// 删 A3：sharedURL 无引用，应被清理。
	if err := m.DeleteAirport(ctx, a3.ID); err != nil {
		t.Fatalf("DeleteAirport A3: %v", err)
	}
	if _, _, ok, err := m.GetSourceCache(ctx, sharedURL); err != nil || ok {
		t.Fatalf("全部机场删除后 sharedURL 应被清理: ok=%v err=%v", ok, err)
	}
	cnt, err := m.CountOrphanSourceCache(ctx)
	if err != nil || cnt != 0 {
		t.Fatalf("orphan count = %d err=%v, want 0", cnt, err)
	}
}
