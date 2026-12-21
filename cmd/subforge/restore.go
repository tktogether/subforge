package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tktogether/subforge/internal/store"
)

const restoreUsage = `subforge restore - 受控离线恢复 SQLite 数据库

用法:
  subforge restore -db <目标数据库路径> -from <备份文件路径> [-allow-downgrade]

注意:
  恢复前请先停止正在运行的 subforge serve 进程。
  程序会先以只读模式校验备份文件完整性与关键表；若目标库已存在，
  会先备份为 <目标库>.pre-restore.bak（0600），再原子写入新库。
  默认拒绝将高于当前二进制 schema 版本的备份降级恢复，除非显式传 -allow-downgrade。
`

func cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	var dbPath, fromPath string
	var allowDowngrade bool
	defaultDB := ""
	if dd := envOr("SUBFORGE_DATA_DIR", ""); dd != "" {
		defaultDB = filepath.Join(dd, "subforge.db")
	}
	fs.StringVar(&dbPath, "db", defaultDB, "目标 SQLite 数据库路径（默认 <SUBFORGE_DATA_DIR>/subforge.db）")
	fs.StringVar(&fromPath, "from", "", "待恢复的备份文件路径（必填）")
	fs.BoolVar(&allowDowngrade, "allow-downgrade", false, "允许恢复高于当前二进制 schema_version 的备份")
	fs.Usage = func() { fmt.Print(restoreUsage) }

	if err := fs.Parse(args); err != nil {
		return err
	}
	dbPath = strings.TrimSpace(dbPath)
	fromPath = strings.TrimSpace(fromPath)
	if dbPath == "" {
		return errors.New("缺少 -db 参数（或设置 SUBFORGE_DATA_DIR）")
	}
	if fromPath == "" {
		return errors.New("缺少 -from 参数")
	}

	ctx := context.Background()
	check, err := store.ValidateBackupFile(ctx, fromPath, store.RequiredBackupTables)
	if err != nil {
		return fmt.Errorf("校验备份文件失败: %w", err)
	}
	if !check.OK {
		return fmt.Errorf("备份文件校验未通过（integrity=%q, missing_tables=%v），已拒绝恢复", check.Integrity, check.MissingTables)
	}
	if check.SchemaVersion > store.CurrentSchemaVersion && !allowDowngrade {
		return fmt.Errorf("拒绝降级恢复：备份 schema_version=%d 高于当前支持版本 %d（如确需降级请显式传 -allow-downgrade）",
			check.SchemaVersion, store.CurrentSchemaVersion)
	}

	realDB, err := resolveRestoreTarget(dbPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(realDB), 0o755); err != nil {
		return fmt.Errorf("创建目标目录: %w", err)
	}

	// 若目标库已存在，流式备份为 .pre-restore.bak（失败即中止，绝不破坏原库）。
	bakPath := realDB + ".pre-restore.bak"
	hadOldDB := false
	if info, serr := os.Stat(realDB); serr == nil && !info.IsDir() {
		hadOldDB = true
		if berr := copyFileAtomic(realDB, bakPath, 0o600); berr != nil {
			return fmt.Errorf("备份原库到 %s 失败（已中止恢复）: %w", bakPath, berr)
		}
		fmt.Fprintf(os.Stderr, "已备份原库: %s\n", bakPath)
	} else if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return fmt.Errorf("检查目标库 %s: %w", realDB, serr)
	}

	// 若存在旧 -wal / -shm 文件，先移到唯一临时名（不提前删除旧 .pre-restore.bak），
	// 以便后续任一步骤失败时无损回滚。
	type movedSidecar struct {
		orig string
		tmp  string
		bak  string
	}
	var moved []movedSidecar
	rollbackSidecars := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			m := moved[i]
			if rerr := os.Rename(m.tmp, m.orig); rerr != nil {
				fmt.Fprintf(os.Stderr, "回滚 %s -> %s 失败: %v\n", m.tmp, m.orig, rerr)
			}
		}
	}
	var randBuf [8]byte
	if _, rerr := rand.Read(randBuf[:]); rerr != nil {
		return fmt.Errorf("生成临时后缀失败: %w", rerr)
	}
	suffixTag := hex.EncodeToString(randBuf[:])
	for _, suffix := range []string{"-wal", "-shm"} {
		sidecar := realDB + suffix
		if _, serr := os.Stat(sidecar); serr == nil {
			tmp := sidecar + ".restore-tmp-" + suffixTag
			if rerr := os.Rename(sidecar, tmp); rerr != nil {
				rollbackSidecars()
				return fmt.Errorf("移走旧 %s 文件失败（请确认已停止 subforge serve）: %w", sidecar, rerr)
			}
			moved = append(moved, movedSidecar{
				orig: sidecar,
				tmp:  tmp,
				bak:  sidecar + ".pre-restore.bak",
			})
		}
	}

	if err := copyFileAtomic(fromPath, realDB, 0o600); err != nil {
		rollbackSidecars()
		return fmt.Errorf("写入目标库 %s 失败（已回滚 sidecar）: %w", realDB, err)
	}

	// 恢复后再次只读校验；失败则自动回滚原库与 sidecar。
	post, err := store.ValidateBackupFile(ctx, realDB, store.RequiredBackupTables)
	if err != nil || !post.OK {
		if hadOldDB {
			if rerr := copyFileAtomic(bakPath, realDB, 0o600); rerr != nil {
				fmt.Fprintf(os.Stderr, "自动回滚原库失败（请手动从 %s 恢复）: %v\n", bakPath, rerr)
			}
		} else {
			_ = os.Remove(realDB)
		}
		rollbackSidecars()
		return fmt.Errorf("恢复后校验未通过（已尝试自动回滚，可用 .pre-restore.bak 核对）: err=%v integrity=%q missing=%v", err, post.Integrity, post.MissingTables)
	}

	// 全部校验通过后再将临时 sidecar 提升为 .pre-restore.bak。
	for _, m := range moved {
		_ = os.Remove(m.bak)
		if rerr := os.Rename(m.tmp, m.bak); rerr != nil {
			fmt.Fprintf(os.Stderr, "重命名旧 sidecar 备份 %s -> %s 失败: %v\n", m.tmp, m.bak, rerr)
			continue
		}
		_ = os.Chmod(m.bak, 0o600)
		fmt.Fprintf(os.Stderr, "已移走旧 %s -> %s\n", m.orig, m.bak)
	}

	fmt.Fprintf(os.Stderr, "恢复完成: %s (schema_version=%d)\n", realDB, post.SchemaVersion)
	return nil
}

func resolveRestoreTarget(dbPath string) (string, error) {
	if linfo, err := os.Lstat(dbPath); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(dbPath)
		if rerr != nil {
			return "", fmt.Errorf("解析符号链接 %s: %w", dbPath, rerr)
		}
		return resolved, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("检查目标库 %s: %w", dbPath, err)
	}
	return dbPath, nil
}

func copyFileAtomic(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件: %w", err)
	}
	tmpName := tmp.Name()
	renamed := false
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" && !errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("设置临时文件权限: %w", err)
	}
	if _, err := io.Copy(tmp, in); err != nil {
		return fmt.Errorf("流式复制失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("同步临时文件: %w", err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return fmt.Errorf("原子替换 %s: %w", dst, err)
	}
	renamed = true
	return nil
}
