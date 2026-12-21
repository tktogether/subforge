// Package fsutil 提供统一的文件系统原子写入工具。
package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// WriteFileAtomic 将 data 原子写入 path。
//
// 行为约定：
//   - 若 path 为符号链接，通过 filepath.EvalSymlinks 解析实际目标路径以保留 symlink 本身；
//   - 若目标已存在且 perm == 0，继承原文件权限；新文件且 perm == 0 时默认 0o600；
//   - 若 backup == true 且目标已存在，先读取旧内容并以同方式原子写入 path + ".bak"（不递归备份），
//     备份失败直接返回错误，不破坏原文件；
//   - 在目标文件所在目录创建唯一临时文件（.<base>.tmp-*），Chmod → Write → Sync → Close → Rename，
//     任意步骤失败均清理临时文件；
//   - 若 os.Rename 失败且明确为 bind-mount / 跨设备错误（EBUSY / EXDEV），
//     确保已有 .bak 后再退回原地截断写 + Sync；其余错误（如权限不足、磁盘满）原样返回。
func WriteFileAtomic(path string, data []byte, perm os.FileMode, backup bool) error {
	target := path
	if linfo, err := os.Lstat(path); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(path)
		if rerr != nil {
			return fmt.Errorf("解析符号链接 %s: %w", path, rerr)
		}
		target = resolved
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查目标文件 %s: %w", path, err)
	}

	var (
		exists  bool
		oldPerm os.FileMode
	)
	if info, err := os.Stat(target); err == nil {
		exists = true
		oldPerm = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查目标文件 %s: %w", target, err)
	}

	if perm == 0 {
		if exists {
			perm = oldPerm
		} else {
			perm = 0o600
		}
	}

	if backup && exists {
		bakPerm := oldPerm
		if bakPerm == 0 {
			bakPerm = perm
		}
		if err := writeBackupAtomic(target, path+".bak", bakPerm); err != nil {
			return fmt.Errorf("备份原文件 %s -> %s.bak: %w", target, path, err)
		}
	}

	if err := writeAtomicCore(target, data, perm); err != nil {
		if isBindMountRenameErr(err) {
			if !backup && exists {
				bakPerm := oldPerm
				if bakPerm == 0 {
					bakPerm = perm
				}
				if berr := writeBackupAtomic(target, path+".bak", bakPerm); berr != nil {
					return fmt.Errorf("原子替换失败(%w)且备份 %s.bak 失败: %v", err, path, berr)
				}
			}
			return writeDirectSync(target, data, perm)
		}
		return err
	}
	return nil
}

func writeBackupAtomic(src, bakPath string, perm os.FileMode) error {
	old, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeAtomicCore(bakPath, old, perm)
}

func writeAtomicCore(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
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

	if err := tmp.Chmod(perm); err != nil && !ignoreChmodErr(err) {
		return fmt.Errorf("设置临时文件权限: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("写入临时文件: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("同步临时文件: %w", err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("原子替换 %s: %w", target, err)
	}
	renamed = true
	return nil
}

func writeDirectSync(target string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_TRUNC|os.O_CREATE, perm)
	if err != nil {
		return fmt.Errorf("原地写入打开 %s: %w", target, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("原地写入 %s: %w", target, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("原地同步 %s: %w", target, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("原地关闭 %s: %w", target, err)
	}
	return nil
}

func isBindMountRenameErr(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV)
}

func ignoreChmodErr(err error) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return errors.Is(err, errors.ErrUnsupported)
}
