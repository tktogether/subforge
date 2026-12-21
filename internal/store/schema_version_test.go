package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSchemaVersionAndPreMigrateBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// 手工创建一个非空老库（user_version=0，已有 airports 表）。
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE airports (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, subscription_url TEXT NOT NULL, remarks TEXT, enabled INTEGER DEFAULT 1, sort_order INTEGER DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP);`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO airports (name, subscription_url) VALUES ('old', 'https://old.example/sub')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer d.Close()

	ctx := context.Background()
	ver, err := d.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if ver != CurrentSchemaVersion {
		t.Fatalf("schema version = %d, want %d", ver, CurrentSchemaVersion)
	}

	// 必须生成 .pre-migrate.bak。
	bakPath := dbPath + ".pre-migrate.bak"
	st, err := os.Stat(bakPath)
	if err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty pre-migrate backup at %s: err=%v", bakPath, err)
	}

	// WAL journal_size_limit 应为 64MB (67108864)。
	var jsl int64
	if err := d.Raw().QueryRow("PRAGMA journal_size_limit;").Scan(&jsl); err != nil {
		t.Fatalf("PRAGMA journal_size_limit: %v", err)
	}
	if jsl != 67108864 {
		t.Fatalf("journal_size_limit = %d, want 67108864", jsl)
	}

	// CheckpointWAL 与 IntegrityCheck。
	if err := d.CheckpointWAL(ctx); err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	ok, details, err := d.IntegrityCheck(ctx)
	if err != nil || !ok {
		t.Fatalf("IntegrityCheck: ok=%v details=%v err=%v", ok, details, err)
	}

	// 元数据查询（不读 body BLOB）。
	if err := d.SaveSubArtifact(ctx, SubArtifact{
		Token: "tok-meta", ProfileID: 2, Target: "clash.meta", Version: 3, Body: []byte("hello-world"), ETag: `"e"`,
	}); err != nil {
		t.Fatalf("SaveSubArtifact: %v", err)
	}
	metas, err := d.ListSubArtifactsMeta(ctx)
	if err != nil || len(metas) != 1 || metas[0].BodyBytes != 11 || metas[0].Token != "tok-meta" {
		t.Fatalf("ListSubArtifactsMeta: metas=%+v err=%v", metas, err)
	}

	if err := d.PutSourceCache(ctx, "https://a.example/sub", []byte("abc")); err != nil {
		t.Fatalf("PutSourceCache: %v", err)
	}
	scMetas, err := d.ListSourceCacheMeta(ctx)
	if err != nil || len(scMetas) != 1 || scMetas[0].SizeBytes != 3 || len(scMetas[0].SHA256) != 64 {
		t.Fatalf("ListSourceCacheMeta: metas=%+v err=%v", scMetas, err)
	}

	stats, err := d.DBStats(ctx)
	if err != nil || stats.DBBytes <= 0 || stats.SchemaVersion != 1 {
		t.Fatalf("DBStats: stats=%+v err=%v", stats, err)
	}
	if d.Path() == "" {
		t.Fatal("expected non-empty DB Path()")
	}
	bakOut := filepath.Join(dir, "snapshot.db")
	if err := d.BackupTo(ctx, bakOut); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	val, err := ValidateBackupFile(ctx, bakOut, RequiredBackupTables)
	if err != nil || !val.OK || val.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("ValidateBackupFile good: val=%+v err=%v", val, err)
	}
	if _, err := ValidateBackupFile(ctx, filepath.Join(dir, "missing.db"), RequiredBackupTables); err == nil {
		t.Fatal("missing backup should fail")
	}
	corrupt := filepath.Join(dir, "corrupt.db")
	_ = os.WriteFile(corrupt, []byte("not-sqlite"), 0o600)
	if badVal, _ := ValidateBackupFile(ctx, corrupt, RequiredBackupTables); badVal.OK {
		t.Fatalf("corrupt backup should not be ok: %+v", badVal)
	}
	emptyFile := filepath.Join(dir, "empty.db")
	_ = os.WriteFile(emptyFile, nil, 0o600)
	if _, err := ValidateBackupFile(ctx, emptyFile, RequiredBackupTables); err == nil {
		t.Fatal("empty backup should fail")
	}
	if _, err := ValidateBackupFile(ctx, dir, RequiredBackupTables); err == nil {
		t.Fatal("dir backup should fail")
	}
	// 缺关键表校验。
	noTablePath := filepath.Join(dir, "notable.db")
	nt, err := sql.Open("sqlite", noTablePath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = nt.Exec("CREATE TABLE only_one (id INTEGER);")
	_ = nt.Close()
	if ntVal, err := ValidateBackupFile(ctx, noTablePath, RequiredBackupTables); err != nil || ntVal.OK || len(ntVal.MissingTables) == 0 {
		t.Fatalf("missing tables should fail: val=%+v err=%v", ntVal, err)
	}
	// 覆盖 preMigrateBackupIfNeeded 对不存在/空文件的早退。
	if err := preMigrateBackupIfNeeded(d.Raw(), filepath.Join(dir, "nope.db")); err != nil {
		t.Fatalf("nope.db: %v", err)
	}
	if err := preMigrateBackupIfNeeded(d.Raw(), emptyFile); err != nil {
		t.Fatalf("empty.db: %v", err)
	}
	if err := preMigrateBackupIfNeeded(d.Raw(), ""); err != nil {
		t.Fatalf("empty path: %v", err)
	}
}
