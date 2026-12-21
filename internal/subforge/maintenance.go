package subforge

import (
	"context"

	"github.com/tktogether/subforge/internal/store"
)

// DBPath 返回底层 SQLite 数据库文件路径；内存库返回空串。
func (m *Manager) DBPath() string {
	return m.db.Path()
}

// CheckpointWAL 透传 store.CheckpointWAL。
func (m *Manager) CheckpointWAL(ctx context.Context) error {
	return m.db.CheckpointWAL(ctx)
}

// SchemaVersion 透传 store.SchemaVersion。
func (m *Manager) SchemaVersion(ctx context.Context) (int, error) {
	return m.db.SchemaVersion(ctx)
}

// IntegrityCheck 透传 store.IntegrityCheck。
func (m *Manager) IntegrityCheck(ctx context.Context) (bool, []string, error) {
	return m.db.IntegrityCheck(ctx)
}

// ListSubArtifactsMeta 透传 store.ListSubArtifactsMeta（不读 body BLOB）。
func (m *Manager) ListSubArtifactsMeta(ctx context.Context) ([]store.SubArtifactMeta, error) {
	return m.db.ListSubArtifactsMeta(ctx)
}

// ListSourceCacheMeta 透传 store.ListSourceCacheMeta。
func (m *Manager) ListSourceCacheMeta(ctx context.Context) ([]store.SourceCacheMeta, error) {
	return m.db.ListSourceCacheMeta(ctx)
}

// DBStats 透传 store.DBStats。
func (m *Manager) DBStats(ctx context.Context) (store.DBFileStats, error) {
	return m.db.DBStats(ctx)
}

// BackupTo 透传 store.BackupTo。
func (m *Manager) BackupTo(ctx context.Context, dstPath string) error {
	return m.db.BackupTo(ctx, dstPath)
}
