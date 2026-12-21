// Package fetch 负责订阅与规则源的拉取：并发控制、失败重试、条件请求（ETag/Last-Modified）
// 与磁盘缓存。对齐设计书 §4 Fetcher 一节：并行拉取、超时重试、ETag 缓存。
package fetch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tktogether/subforge/internal/fsutil"
)

// DefaultMaxAge 是磁盘缓存的默认保留时长（30 天）。
const DefaultMaxAge = 30 * 24 * time.Hour

// DefaultMaxBytes 是磁盘缓存的默认总容量上限（256MB）。
const DefaultMaxBytes int64 = 256 << 20

// Cache 是按 URL 分片的磁盘缓存（元数据 JSON + 原文 body）。
type Cache struct {
	Dir string
	mu  sync.Mutex
}

type cacheMeta struct {
	ETag     string    `json:"etag,omitempty"`
	Modified time.Time `json:"modified,omitempty"`
}

// Open 打开（必要时创建）缓存目录，返回 Cache。
func Open(dir string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建缓存目录 %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)
	return &Cache{Dir: dir}, nil
}

func (c *Cache) key(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

func (c *Cache) metaPath(url string) string {
	return filepath.Join(c.Dir, c.key(url)+".meta.json")
}

func (c *Cache) contentPath(url string) string {
	return filepath.Join(c.Dir, c.key(url)+".body")
}

// Meta 返回缓存的条件请求标识；缺失或损坏时返回空值。
func (c *Cache) Meta(url string) (string, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := os.ReadFile(c.metaPath(url))
	if err != nil {
		return "", time.Time{}
	}
	var m cacheMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return "", time.Time{}
	}
	return m.ETag, m.Modified
}

// Content 返回缓存原文；缺失时返回 error。
func (c *Cache) Content(url string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return os.ReadFile(c.contentPath(url))
}

// Save 写入缓存原文与元数据（内容先行、元数据后写，避免只读到条件标识）。
func (c *Cache) Save(url string, body []byte, meta cacheMeta) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := fsutil.WriteFileAtomic(c.contentPath(url), body, 0o600, false); err != nil {
		return fmt.Errorf("写入缓存原文: %w", err)
	}
	m, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(c.metaPath(url), m, 0o600, false); err != nil {
		return fmt.Errorf("写入缓存元数据: %w", err)
	}
	return nil
}

// ClearMeta 删除条件请求标识（保留原文）。用于 304 命中但缓存原文缺失的自愈场景。
func (c *Cache) ClearMeta(url string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.Remove(c.metaPath(url))
}

// Stats 统计缓存目录下的文件数与总字节数。
func (c *Cache) Stats() (files int, bytes int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		files++
		bytes += info.Size()
	}
	return files, bytes, nil
}

// Prune 清理过期与超容量的磁盘缓存条目：
//  1. 删除 mtime 超过 maxAge 的 .body 及其对应 .meta.json，以及孤儿 .meta.json；
//  2. 若总字节仍超过 maxBytes，按 mtime 从旧到新淘汰直至 <= maxBytes。
func (c *Cache) Prune(maxAge time.Duration, maxBytes int64) (removed int, freedBytes int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}

	type fileInfo struct {
		name    string
		size    int64
		modTime time.Time
	}
	bodies := make(map[string]fileInfo)
	metas := make(map[string]fileInfo)
	var staleTmps []fileInfo
	var otherBytes int64
	now := time.Now()

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		name := e.Name()
		fi := fileInfo{name: name, size: info.Size(), modTime: info.ModTime()}
		switch {
		case strings.HasSuffix(name, ".body"):
			key := strings.TrimSuffix(name, ".body")
			bodies[key] = fi
		case strings.HasSuffix(name, ".meta.json"):
			key := strings.TrimSuffix(name, ".meta.json")
			metas[key] = fi
		case strings.HasPrefix(name, ".") && strings.Contains(name, ".tmp-"):
			if now.Sub(fi.modTime) > time.Hour {
				staleTmps = append(staleTmps, fi)
			} else {
				otherBytes += fi.size
			}
		default:
			otherBytes += fi.size
		}
	}

	removeFile := func(fi fileInfo) {
		p := filepath.Join(c.Dir, fi.name)
		if rerr := os.Remove(p); rerr == nil {
			removed++
			freedBytes += fi.size
		}
	}

	// 0. 删除崩溃遗留的陈旧原子写临时文件（.*.tmp-*，>1h）。
	for _, tf := range staleTmps {
		removeFile(tf)
	}
	// 1. 删除孤儿 .meta.json，或过期的 .meta.json。
	for key, m := range metas {
		_, hasBody := bodies[key]
		if !hasBody || (maxAge > 0 && now.Sub(m.modTime) > maxAge) {
			removeFile(m)
			delete(metas, key)
		}
	}
	// 2. 删除过期的 .body 及其对应 .meta.json。
	for key, b := range bodies {
		if maxAge > 0 && now.Sub(b.modTime) > maxAge {
			removeFile(b)
			delete(bodies, key)
			if m, ok := metas[key]; ok {
				removeFile(m)
				delete(metas, key)
			}
		}
	}

	// 3. 按总容量上限从旧到新淘汰。
	if maxBytes > 0 {
		type bodyEntry struct {
			key  string
			body fileInfo
		}
		var list []bodyEntry
		totalBytes := otherBytes
		for key, b := range bodies {
			list = append(list, bodyEntry{key: key, body: b})
			totalBytes += b.size
			if m, ok := metas[key]; ok {
				totalBytes += m.size
			}
		}
		if totalBytes > maxBytes {
			sort.Slice(list, func(i, j int) bool {
				return list[i].body.modTime.Before(list[j].body.modTime)
			})
			for _, item := range list {
				if totalBytes <= maxBytes {
					break
				}
				removeFile(item.body)
				totalBytes -= item.body.size
				delete(bodies, item.key)
				if m, ok := metas[item.key]; ok {
					removeFile(m)
					totalBytes -= m.size
					delete(metas, item.key)
				}
			}
		}
	}
	return removed, freedBytes, nil
}
