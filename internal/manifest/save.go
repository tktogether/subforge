package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tktogether/subforge/internal/fsutil"
)

// ErrEditSourceInternal 标记 EditSource 的 YAML 解析/序列化/回读等内部错误，
// 与来源不存在、字段校验失败等参数错误区分，供上层映射为服务端内部错误。
var ErrEditSourceInternal = errors.New("编辑清单内部错误")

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

// SourcePatch 描述对单个来源的节点级字段补丁。
// 字段为 nil 表示不修改；InputFormat/OutboundNode 指向空串表示删除对应键。
type SourcePatch struct {
	Name         *string
	URL          *string
	InputFormat  *string
	OutboundNode *string
}

// EditSource 在 YAML 节点层面修改指定来源的字段并返回新字节。
//
// 只改动目标来源的目标键，保留注释、未知键（如来源级 format:）、其它来源、
// output 与原有相对路径；修改后重新反序列化并执行写前校验（URL 非空、名称唯一）。
func EditSource(raw []byte, oldName string, patch SourcePatch) ([]byte, error) {
	oldName = strings.TrimSpace(oldName)
	if oldName == "" {
		return nil, fmt.Errorf("规则源名称不能为空")
	}
	if patch.Name != nil && strings.TrimSpace(*patch.Name) == "" {
		return nil, fmt.Errorf("规则源名称不能为空")
	}
	if patch.URL != nil && strings.TrimSpace(*patch.URL) == "" {
		return nil, fmt.Errorf("url 不能为空")
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: 解析 manifest YAML: %w", ErrEditSourceInternal, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("%w: manifest 内容为空", ErrEditSourceInternal)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: manifest 根节点必须是映射", ErrEditSourceInternal)
	}
	sourcesNode := mappingValue(root, "sources")
	if sourcesNode == nil || sourcesNode.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%w: manifest 缺少 sources 列表", ErrEditSourceInternal)
	}

	target := -1
	for i, item := range sourcesNode.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		if sourceEffectiveName(item) == oldName {
			target = i
			break
		}
	}
	if target < 0 {
		return nil, fmt.Errorf("规则源 %q 不存在", oldName)
	}
	src := sourcesNode.Content[target]

	currentURL, hasURL := mappingScalar(src, "url")
	newURL := currentURL
	if patch.URL != nil {
		newURL = *patch.URL
	}

	if patch.Name != nil {
		desired := *patch.Name
		existingName, hasName := mappingScalar(src, "name")
		if hasName && existingName != "" {
			if existingName != desired {
				setMappingScalar(src, "name", desired)
			}
		} else if urlBasename(newURL) != desired {
			// 原先是隐式名称（由 URL 推导）或空名称；显式写入以保持目标有效名称。
			setMappingScalar(src, "name", desired)
		}
	}
	if patch.URL != nil {
		if !hasURL || currentURL != *patch.URL {
			setMappingScalar(src, "url", *patch.URL)
		}
	}
	if patch.InputFormat != nil {
		if *patch.InputFormat == "" {
			deleteMappingKey(src, "input_format")
		} else {
			setMappingScalar(src, "input_format", *patch.InputFormat)
		}
	}
	if patch.OutboundNode != nil {
		if *patch.OutboundNode == "" {
			deleteMappingKey(src, "outbound_node")
		} else {
			setMappingScalar(src, "outbound_node", *patch.OutboundNode)
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("%w: 序列化 manifest YAML: %w", ErrEditSourceInternal, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("%w: 序列化 manifest YAML: %w", ErrEditSourceInternal, err)
	}
	out := buf.Bytes()

	var check Manifest
	if err := yaml.Unmarshal(out, &check); err != nil {
		return nil, fmt.Errorf("%w: 校验修改后的 manifest YAML: %w", ErrEditSourceInternal, err)
	}
	if err := check.ValidateForWrite(); err != nil {
		return nil, err
	}
	return out, nil
}

// mappingValue 返回映射键对应的值节点；不存在返回 nil。
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	i := mappingKeyIndex(m, key)
	if i < 0 {
		return nil
	}
	return m.Content[i+1]
}

// mappingKeyIndex 返回映射中指定键在 Content 中的位置（键节点下标，值为 i+1）。
func mappingKeyIndex(m *yaml.Node, key string) int {
	if m == nil || m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if k.Kind == yaml.ScalarNode && k.Value == key {
			return i
		}
	}
	return -1
}

// mappingScalar 读取映射中指定键的标量值。
func mappingScalar(m *yaml.Node, key string) (string, bool) {
	i := mappingKeyIndex(m, key)
	if i < 0 {
		return "", false
	}
	v := m.Content[i+1]
	if v.Kind != yaml.ScalarNode {
		return "", false
	}
	return v.Value, true
}

// sourceEffectiveName 按 Source.SourceName 的口径取节点里的有效源名称。
func sourceEffectiveName(src *yaml.Node) string {
	if name, ok := mappingScalar(src, "name"); ok && name != "" {
		return name
	}
	url, _ := mappingScalar(src, "url")
	return urlBasename(url)
}

// setMappingScalar 设置（或追加）映射中的字符串标量键。
// 修改已有节点时保留节点上的注释与引号风格；值相同时不改动。
func setMappingScalar(m *yaml.Node, key, value string) {
	if i := mappingKeyIndex(m, key); i >= 0 {
		v := m.Content[i+1]
		if v.Kind == yaml.ScalarNode {
			if v.Value == value && v.Tag == "!!str" {
				return
			}
			v.Value = value
			v.Tag = "!!str"
			if v.Style == yaml.LiteralStyle || v.Style == yaml.FoldedStyle {
				v.Style = 0
			}
			return
		}
		m.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}

// deleteMappingKey 删除映射中的键值对（不存在时为空操作）。
func deleteMappingKey(m *yaml.Node, key string) {
	i := mappingKeyIndex(m, key)
	if i < 0 {
		return
	}
	m.Content = append(m.Content[:i], m.Content[i+2:]...)
}

// SaveManifestBytes 把清单原始字节写回 path；已存在旧文件时先原子备份 <path>.bak。
// 主文件、备份与临时文件统一收紧为 0600；既有文件权限不为 0600 时先 chmod 再写，
// 使 fsutil 生成的 .bak 也继承 0600。Windows 上忽略 chmod 错误。
func SaveManifestBytes(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0o600 {
		if cerr := os.Chmod(path, 0o600); cerr != nil && runtime.GOOS != "windows" {
			return fmt.Errorf("设置清单权限 %s: %w", path, cerr)
		}
	}
	if err := fsutil.WriteFileAtomic(path, b, 0o600, true); err != nil {
		return fmt.Errorf("写清单 %s: %w", path, err)
	}
	return nil
}

// SaveManifest 把 manifest 写回 path；已存在旧文件时先原子备份 <path>.bak。
//
// 统一复用 fsutil.WriteFileAtomic：先写同目录唯一临时文件并 fsync 后再改名，
// 保留符号链接目标；由 SaveManifestBytes 将主文件、备份与临时文件统一收紧到 0600。
func SaveManifest(path string, m *Manifest) error {
	if m == nil {
		return fmt.Errorf("manifest 为空")
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return SaveManifestBytes(path, b)
}

// DeriveSourceName 从 URL 推导缺省名称，与 applyDefaults 的规则一致。
func DeriveSourceName(u string) string {
	return urlBasename(u)
}

// ValidateForWrite 复用读取侧校验（≥1 source / URL 非空 / 名称唯一）。
func (m *Manifest) ValidateForWrite() error {
	return m.validate()
}
