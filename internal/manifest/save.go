package manifest

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/tktogether/subforge/internal/fsutil"
)

// LoadManifestRaw 只做字节级反序列化：不校验、不补默认值、不改写 output.path。
// 专供「读原始结构 → 修改 → 写回」使用，避免 LoadManifest 的绝对路径固化。
func LoadManifestRaw(path string) (*Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("解析 manifest %s: %w", path, err)
	}
	return &m, nil
}

// SaveManifest 把 manifest 写回 path；已存在旧文件时先原子备份 <path>.bak。
//
// 统一复用 fsutil.WriteFileAtomic：先写同目录唯一临时文件并 fsync 后再改名，
// 保留符号链接目标；新文件默认 0600，已有文件继承原权限。
func SaveManifest(path string, m *Manifest) error {
	if m == nil {
		return fmt.Errorf("manifest 为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(path, b, 0, true); err != nil {
		return fmt.Errorf("写清单 %s: %w", path, err)
	}
	return nil
}

// DeriveSourceName 从 URL 推导缺省名称，与 applyDefaults 的规则一致。
func DeriveSourceName(u string) string {
	return urlBasename(u)
}

// ValidateForWrite 复用读取侧校验（≥1 source / URL 非空 / 名称唯一）。
func (m *Manifest) ValidateForWrite() error {
	return m.validate()
}
