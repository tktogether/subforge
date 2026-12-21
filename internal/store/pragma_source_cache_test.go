package store

import (
	"path/filepath"
	"testing"
)

func TestOpenDSNPpragmas(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "pragma.db")
	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	checkPragmas := func(stage string) {
		t.Helper()
		var busyTimeout int
		if err := d.Raw().QueryRow("PRAGMA busy_timeout;").Scan(&busyTimeout); err != nil {
			t.Fatalf("%s PRAGMA busy_timeout: %v", stage, err)
		}
		if busyTimeout != 5000 {
			t.Fatalf("%s busy_timeout = %d, want 5000", stage, busyTimeout)
		}
		var fk int
		if err := d.Raw().QueryRow("PRAGMA foreign_keys;").Scan(&fk); err != nil {
			t.Fatalf("%s PRAGMA foreign_keys: %v", stage, err)
		}
		if fk != 1 {
			t.Fatalf("%s foreign_keys = %d, want 1", stage, fk)
		}
		var mode string
		if err := d.Raw().QueryRow("PRAGMA journal_mode;").Scan(&mode); err != nil {
			t.Fatalf("%s PRAGMA journal_mode: %v", stage, err)
		}
		if mode != "wal" {
			t.Fatalf("%s journal_mode = %q, want wal", stage, mode)
		}
	}

	checkPragmas("initial")

	// 强制轮换底层连接：DSN 级 _pragma 必须在新连接上继续生效。
	d.Raw().SetConnMaxLifetime(1)
	if err := d.Raw().Ping(); err != nil {
		t.Fatalf("Ping after rotate: %v", err)
	}
	checkPragmas("after-rotate")

	// 已有 query 参数的 DSN 也应安全注入且不报错。
	d2, err := Open(filepath.Join(dir, "pragma2.db") + "?_pragma=cache_size(-2000)")
	if err != nil {
		t.Fatalf("Open with query: %v", err)
	}
	defer d2.Close()
	var bt2, fk2 int
	if err := d2.Raw().QueryRow("PRAGMA busy_timeout;").Scan(&bt2); err != nil || bt2 != 5000 {
		t.Fatalf("d2 busy_timeout = %d err=%v, want 5000", bt2, err)
	}
	if err := d2.Raw().QueryRow("PRAGMA foreign_keys;").Scan(&fk2); err != nil || fk2 != 1 {
		t.Fatalf("d2 foreign_keys = %d err=%v, want 1", fk2, err)
	}
}

func TestOpenMemoryDSN(t *testing.T) {
	for _, dsn := range []string{":memory:", "file::memory:?cache=shared"} {
		d, err := Open(dsn)
		if err != nil {
			t.Fatalf("Open(%q): %v", dsn, err)
		}
		var fk int
		if err := d.Raw().QueryRow("PRAGMA foreign_keys;").Scan(&fk); err != nil || fk != 1 {
			_ = d.Close()
			t.Fatalf("Open(%q) foreign_keys = %d err=%v, want 1", dsn, fk, err)
		}
		_ = d.Close()
	}
}

func TestSourceCacheDeleteCountPrune(t *testing.T) {
	d, ctx := newTestDB(t)

	// 插入两个机场，其中两个 URL 仍在使用，第三个为孤儿。
	if _, err := d.Raw().ExecContext(ctx,
		"INSERT INTO airports (name, subscription_url) VALUES (?, ?), (?, ?)",
		"A1", "https://a.example/sub", "A2", "https://b.example/sub"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{
		"https://a.example/sub",
		"https://b.example/sub",
		"https://orphan1.example/sub",
		"https://orphan2.example/sub",
	} {
		if err := d.PutSourceCache(ctx, u, []byte("data-"+u)); err != nil {
			t.Fatal(err)
		}
	}

	cnt, err := d.CountOrphanSourceCache(ctx)
	if err != nil {
		t.Fatalf("CountOrphanSourceCache: %v", err)
	}
	if cnt != 2 {
		t.Fatalf("orphan count = %d, want 2", cnt)
	}

	if err := d.DeleteSourceCache(ctx, "https://orphan1.example/sub"); err != nil {
		t.Fatalf("DeleteSourceCache: %v", err)
	}
	if _, _, ok, err := d.GetSourceCache(ctx, "https://orphan1.example/sub"); err != nil || ok {
		t.Fatalf("orphan1 应已删除: ok=%v err=%v", ok, err)
	}

	pruned, err := d.PruneSourceCache(ctx)
	if err != nil {
		t.Fatalf("PruneSourceCache: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	cnt, err = d.CountOrphanSourceCache(ctx)
	if err != nil || cnt != 0 {
		t.Fatalf("prune 后 orphan count = %d err=%v, want 0", cnt, err)
	}
	for _, used := range []string{"https://a.example/sub", "https://b.example/sub"} {
		if _, _, ok, err := d.GetSourceCache(ctx, used); err != nil || !ok {
			t.Fatalf("仍在使用的缓存 %s 不应被删除: ok=%v err=%v", used, ok, err)
		}
	}
}

func TestPrepareSQLiteDSN_WindowsFileURI(t *testing.T) {
	_, fp := prepareSQLiteDSN("file:///C:/data/subforge.db")
	if fp != "C:/data/subforge.db" {
		t.Fatalf("got fp=%q, want C:/data/subforge.db", fp)
	}
	_, fp2 := prepareSQLiteDSN("file:///var/lib/subforge/subforge.db")
	if fp2 != "/var/lib/subforge/subforge.db" {
		t.Fatalf("got fp2=%q, want /var/lib/subforge/subforge.db", fp2)
	}
	if _, fp3 := prepareSQLiteDSN("file:memdb?mode=memory&cache=shared"); fp3 != "" {
		t.Fatalf("memory uri fp3=%q, want empty", fp3)
	}
	if _, fp4 := prepareSQLiteDSN(""); fp4 != "" {
		t.Fatalf("empty dsn fp4=%q, want empty", fp4)
	}
	if _, fp5 := prepareSQLiteDSN("file:sub.db?_pragma=busy_timeout(1000)"); fp5 != "sub.db" {
		t.Fatalf("relative file uri fp5=%q, want sub.db", fp5)
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing", "nope.db")); err == nil {
		t.Fatal("Open in missing dir should fail")
	}
}
