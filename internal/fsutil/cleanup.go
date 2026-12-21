package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CleanupTempDir 删除 dir 下名称以 prefix 开头且修改时间早于 minAge 的临时文件或目录。
// dir 不存在时返回 (0, nil)；单个条目删除失败（如已被并发删除）会被忽略或返回最后错误。
func CleanupTempDir(dir, prefix string, minAge time.Duration) (int, error) {
	if strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	now := time.Now()
	removed := 0
	var lastErr error
	for _, e := range entries {
		name := e.Name()
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if minAge > 0 && now.Sub(info.ModTime()) < minAge {
			continue
		}
		full := filepath.Join(dir, name)
		if rerr := os.RemoveAll(full); rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				lastErr = rerr
			}
			continue
		}
		removed++
	}
	return removed, lastErr
}
