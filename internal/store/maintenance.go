package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RequiredBackupTables 是备份校验与离线恢复必须存在的关键业务表。
var RequiredBackupTables = []string{
	"airports",
	"config",
	"profiles",
	"sub_tokens",
	"rules",
	"proxy_groups",
}

// SubArtifactMeta 是 sub_artifacts 表的元数据视图（不含 body BLOB）。
type SubArtifactMeta struct {
	Token       string    `json:"token"`
	ProfileID   int64     `json:"profile_id"`
	Target      string    `json:"target"`
	Version     int64     `json:"version"`
	BodyBytes   int64     `json:"body_bytes"`
	ETag        string    `json:"etag"`
	GeneratedAt time.Time `json:"generated_at"`
}

// SourceCacheMeta 是 source_cache 表的元数据视图（URL 不直接序列化输出）。
type SourceCacheMeta struct {
	URL       string    `json:"-"`
	SizeBytes int64     `json:"size_bytes"`
	FetchedAt time.Time `json:"fetched_at"`
	SHA256    string    `json:"sha256"`
}

// DBFileStats 是数据库文件大小与 schema 版本统计。
type DBFileStats struct {
	DBBytes       int64 `json:"db_bytes"`
	WALBytes      int64 `json:"wal_bytes"`
	SchemaVersion int   `json:"schema_version"`
}

// BackupValidation 是离线/在线备份校验的结果。
type BackupValidation struct {
	OK            bool     `json:"ok"`
	Integrity     string   `json:"integrity"`
	SchemaVersion int      `json:"schema_version"`
	MissingTables []string `json:"missing_tables"`
}

// Path 返回非内存 SQLite 数据库文件路径；内存库返回空串。
func (d *DB) Path() string {
	if d == nil {
		return ""
	}
	return d.dbPath
}

// CheckpointWAL 执行 PRAGMA wal_checkpoint(TRUNCATE)，把 WAL 刷回主库并截断。
func (d *DB) CheckpointWAL(ctx context.Context) error {
	var busy, logPages, checkpointed int
	err := d.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);").Scan(&busy, &logPages, &checkpointed)
	if err != nil {
		return fmt.Errorf("wal_checkpoint: %w", err)
	}
	return nil
}

// SchemaVersion 返回当前数据库的 PRAGMA user_version。
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var ver int
	if err := d.db.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&ver); err != nil {
		return 0, fmt.Errorf("读取 user_version: %w", err)
	}
	return ver, nil
}

// IntegrityCheck 执行 PRAGMA integrity_check，返回是否 ok 及全部详情行。
func (d *DB) IntegrityCheck(ctx context.Context) (bool, []string, error) {
	return integrityCheckSQL(ctx, d.db)
}

func integrityCheckSQL(ctx context.Context, db *sql.DB) (bool, []string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check;")
	if err != nil {
		return false, nil, fmt.Errorf("integrity_check: %w", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return false, nil, err
		}
		details = append(details, line)
	}
	if err := rows.Err(); err != nil {
		return false, nil, err
	}
	ok := len(details) == 1 && strings.EqualFold(strings.TrimSpace(details[0]), "ok")
	return ok, details, nil
}

// ListSubArtifactsMeta 只读取 sub_artifacts 元数据与 LENGTH(body)，不加载 body BLOB。
func (d *DB) ListSubArtifactsMeta(ctx context.Context) ([]SubArtifactMeta, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT token, profile_id, target, version, LENGTH(body), etag, generated_at FROM sub_artifacts ORDER BY token")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SubArtifactMeta{}
	for rows.Next() {
		var (
			m      SubArtifactMeta
			genSec int64
		)
		if err := rows.Scan(&m.Token, &m.ProfileID, &m.Target, &m.Version, &m.BodyBytes, &m.ETag, &genSec); err != nil {
			return nil, err
		}
		m.GeneratedAt = time.Unix(genSec, 0).UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListSourceCacheMeta 返回每条 source_cache 的元数据与内容 SHA256（不保留 BLOB）。
func (d *DB) ListSourceCacheMeta(ctx context.Context) ([]SourceCacheMeta, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT url, content, fetched_at FROM source_cache ORDER BY fetched_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SourceCacheMeta{}
	for rows.Next() {
		var (
			u         string
			content   []byte
			fetchedAt int64
		)
		if err := rows.Scan(&u, &content, &fetchedAt); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(content)
		out = append(out, SourceCacheMeta{
			URL:       u,
			SizeBytes: int64(len(content)),
			FetchedAt: time.Unix(fetchedAt, 0).UTC(),
			SHA256:    hex.EncodeToString(sum[:]),
		})
	}
	return out, rows.Err()
}

// DBStats 统计数据库主文件大小、WAL 文件大小与 schema 版本。
func (d *DB) DBStats(ctx context.Context) (DBFileStats, error) {
	var stats DBFileStats
	if d.dbPath != "" {
		if info, err := os.Stat(d.dbPath); err == nil {
			stats.DBBytes = info.Size()
		}
		if info, err := os.Stat(d.dbPath + "-wal"); err == nil {
			stats.WALBytes = info.Size()
		}
	}
	ver, err := d.SchemaVersion(ctx)
	if err != nil {
		return stats, err
	}
	stats.SchemaVersion = ver
	return stats, nil
}

// BackupTo 使用 VACUUM INTO 导出一致性在线快照到 dstPath（dstPath 必须尚不存在）。
// 完成后尽力将目标文件权限收敛为 0600。
func (d *DB) BackupTo(ctx context.Context, dstPath string) error {
	return vacuumInto(ctx, d.db, dstPath)
}

func vacuumInto(ctx context.Context, db *sql.DB, dstPath string) error {
	escaped := strings.ReplaceAll(dstPath, "'", "''")
	if _, err := db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s';", escaped)); err != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("VACUUM INTO: %w", err)
	}
	_ = os.Chmod(dstPath, 0o600)
	return nil
}

// preMigrateBackupIfNeeded 在迁移前检查已有非空老库：
// 若 user_version < CurrentSchemaVersion 且库中已存在用户表，则先备份到 dbPath + ".pre-migrate.bak"。
func preMigrateBackupIfNeeded(db *sql.DB, dbPath string) error {
	if dbPath == "" {
		return nil
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size() == 0 {
		return nil
	}
	var userVer int
	if err := db.QueryRow("PRAGMA user_version;").Scan(&userVer); err != nil {
		return fmt.Errorf("读取 user_version: %w", err)
	}
	if userVer >= CurrentSchemaVersion {
		return nil
	}
	var tableCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&tableCount); err != nil {
		return fmt.Errorf("检查现有表: %w", err)
	}
	if tableCount == 0 {
		return nil
	}

	bakPath := dbPath + ".pre-migrate.bak"
	var randBuf [8]byte
	_, _ = rand.Read(randBuf[:])
	tmpBak := bakPath + ".tmp-" + hex.EncodeToString(randBuf[:])
	defer os.Remove(tmpBak)

	if err := vacuumInto(context.Background(), db, tmpBak); err != nil {
		return fmt.Errorf("备份原库到 %s: %w", bakPath, err)
	}
	if err := os.Rename(tmpBak, bakPath); err != nil {
		return fmt.Errorf("替换备份文件 %s: %w", bakPath, err)
	}
	_ = os.Chmod(bakPath, 0o600)
	return nil
}

// readOnlySQLiteDSN 构造只读打开 SQLite 文件的 DSN，避免创建 -wal/-shm 或修改文件。
func readOnlySQLiteDSN(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{
		Scheme: "file",
		Path:   slash,
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	q.Add("_pragma", "query_only(1)")
	u.RawQuery = q.Encode()
	return u.String()
}

// ValidateBackupFile 以只读模式校验 SQLite 备份文件的完整性、schema 版本及关键表。
func ValidateBackupFile(ctx context.Context, path string, requiredTables []string) (BackupValidation, error) {
	res := BackupValidation{
		MissingTables: []string{},
	}
	info, err := os.Stat(path)
	if err != nil {
		res.Integrity = err.Error()
		return res, err
	}
	if info.IsDir() || info.Size() == 0 {
		res.Integrity = "备份文件为空或不是常规文件"
		return res, errors.New(res.Integrity)
	}

	db, err := sql.Open("sqlite", readOnlySQLiteDSN(path))
	if err != nil {
		res.Integrity = err.Error()
		return res, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ok, details, err := integrityCheckSQL(ctx, db)
	if err != nil {
		res.Integrity = err.Error()
		return res, nil
	}
	res.Integrity = strings.Join(details, "; ")

	if err := db.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&res.SchemaVersion); err != nil {
		res.Integrity = "读取 user_version 失败: " + err.Error()
		return res, nil
	}

	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		res.Integrity = "读取表清单失败: " + err.Error()
		return res, nil
	}
	present := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			present[name] = true
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		res.Integrity = "遍历表清单失败: " + err.Error()
		return res, nil
	}

	for _, t := range requiredTables {
		if !present[t] {
			res.MissingTables = append(res.MissingTables, t)
		}
	}
	res.OK = ok && len(res.MissingTables) == 0
	return res, nil
}
