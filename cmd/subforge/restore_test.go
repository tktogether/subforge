package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tktogether/subforge/internal/store"
)

func TestCmdRestore_SuccessAndValidation(t *testing.T) {
	dir := t.TempDir()
	srcDBPath := filepath.Join(dir, "src.db")
	dstDBPath := filepath.Join(dir, "dst.db")
	backupPath := filepath.Join(dir, "backup.db")

	// 创建源库并写入测试数据，导出备份快照。
	src, err := store.Open(srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := src.Raw().ExecContext(ctx, "INSERT INTO config (key, value) VALUES ('marker', 'from-backup')"); err != nil {
		t.Fatal(err)
	}
	if err := src.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	_ = src.Close()

	// 创建已有目标库（模拟当前旧库）。
	dst, err := store.Open(dstDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Raw().ExecContext(ctx, "INSERT INTO config (key, value) VALUES ('marker', 'old-live')"); err != nil {
		t.Fatal(err)
	}
	_ = dst.Close()

	// 1. 损坏备份必须拒绝恢复，原库不受损。
	badPath := filepath.Join(dir, "corrupt.db")
	if err := os.WriteFile(badPath, []byte("not-a-sqlite-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdRestore([]string{"-db", dstDBPath, "-from", badPath}); err == nil {
		t.Fatal("损坏备份应被拒绝恢复")
	}

	// 2. 缺关键表的合法 SQLite 必须拒绝恢复。
	emptyDBPath := filepath.Join(dir, "incomplete.db")
	emptyRaw, err := os.Create(emptyDBPath)
	if err == nil {
		_ = emptyRaw.Close()
	}
	if incDB, err := store.Open(emptyDBPath); err == nil {
		_, _ = incDB.Raw().Exec("DROP TABLE airports")
		_ = incDB.Close()
	}
	if err := cmdRestore([]string{"-db", dstDBPath, "-from", emptyDBPath}); err == nil {
		t.Fatal("缺关键表的备份应被拒绝恢复")
	}

	// 确认原库数据未受损。
	checkOld, err := store.Open(dstDBPath)
	if err != nil {
		t.Fatal(err)
	}
	var marker string
	if err := checkOld.Raw().QueryRow("SELECT value FROM config WHERE key = 'marker'").Scan(&marker); err != nil || marker != "old-live" {
		t.Fatalf("拒绝恢复后原库应保持 old-live, got %q err=%v", marker, err)
	}
	_ = checkOld.Close()

	// 3. 正常恢复成功，并生成 .pre-restore.bak。
	if err := cmdRestore([]string{"-db", dstDBPath, "-from", backupPath}); err != nil {
		t.Fatalf("cmdRestore normal: %v", err)
	}
	if st, err := os.Stat(dstDBPath + ".pre-restore.bak"); err != nil || st.Size() == 0 {
		t.Fatalf("应生成 .pre-restore.bak: err=%v", err)
	}
	restored, err := store.Open(dstDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Raw().QueryRow("SELECT value FROM config WHERE key = 'marker'").Scan(&marker); err != nil || marker != "from-backup" {
		t.Fatalf("恢复后 marker = %q err=%v, want from-backup", marker, err)
	}
}

func TestCmdRestore_RejectsDowngradeAndPreservesSidecar(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	futureSrcPath := filepath.Join(dir, "future-src.db")
	futureBakPath := filepath.Join(dir, "future-bak.db")
	liveDBPath := filepath.Join(dir, "live.db")

	// 创建一个高于 CurrentSchemaVersion 的备份。
	fsrc, err := store.Open(futureSrcPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fsrc.Raw().ExecContext(ctx, "PRAGMA user_version = 99;"); err != nil {
		t.Fatal(err)
	}
	if err := fsrc.BackupTo(ctx, futureBakPath); err != nil {
		t.Fatal(err)
	}
	_ = fsrc.Close()

	live, err := store.Open(liveDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Raw().ExecContext(ctx, "INSERT INTO config (key, value) VALUES ('marker', 'live-v1')"); err != nil {
		t.Fatal(err)
	}
	_ = live.Close()

	// 默认必须拒绝降级恢复。
	if err := cmdRestore([]string{"-db", liveDBPath, "-from", futureBakPath}); err == nil {
		t.Fatal("高版本备份在未指定 -allow-downgrade 时必须被拒绝")
	}

	// 显式 -allow-downgrade 才允许通过。
	if err := cmdRestore([]string{"-db", liveDBPath, "-from", futureBakPath, "-allow-downgrade"}); err != nil {
		t.Fatalf("指定 -allow-downgrade 应允许恢复: %v", err)
	}

	// 测试正常恢复时已有旧 -wal 文件会被移到 .pre-restore.bak。
	walPath := liveDBPath + "-wal"
	if err := os.WriteFile(walPath, []byte("stale-wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodSrcPath := filepath.Join(dir, "good-src.db")
	goodBakPath := filepath.Join(dir, "good-bak.db")
	gsrc, err := store.Open(goodSrcPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := gsrc.BackupTo(ctx, goodBakPath); err != nil {
		t.Fatal(err)
	}
	_ = gsrc.Close()
	if err := cmdRestore([]string{"-db", liveDBPath, "-from", goodBakPath}); err != nil {
		t.Fatalf("restore with wal: %v", err)
	}
	if _, err := os.Stat(walPath); !os.IsNotExist(err) {
		t.Fatalf("恢复后旧 -wal 应已移走: err=%v", err)
	}
	if st, err := os.Stat(walPath + ".pre-restore.bak"); err != nil || st.Size() == 0 {
		t.Fatalf("旧 -wal 应备份到 .pre-restore.bak: err=%v", err)
	}
}
