package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestRulesMigrateRemarkLegacyDB 老库无 remark 列时，Open 应按统一 ALTER 路径补列，
// 旧行读出空备注，二次 Open 不报 duplicate column。
func TestRulesMigrateRemarkLegacyDB(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "legacy-rules.db")
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("打开老库: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE rules (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		rule_type   TEXT NOT NULL,
		rule_param  TEXT,
		rule_config INTEGER NOT NULL,
		resolve_dns INTEGER DEFAULT 1,
		enabled     INTEGER DEFAULT 1,
		source      TEXT NOT NULL DEFAULT '',
		raw         TEXT NOT NULL DEFAULT '',
		origin_key  TEXT NOT NULL DEFAULT '',
		sort_order  INTEGER DEFAULT 0,
		created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("建老表: %v", err)
	}
	if _, err := raw.Exec(
		"INSERT INTO rules (rule_type, rule_param, rule_config, enabled) VALUES (?, ?, ?, ?)",
		"DOMAIN", "legacy.example.com", 0, 1); err != nil {
		t.Fatalf("插老行: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关老库: %v", err)
	}

	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open(老库): %v", err)
	}
	ctx := context.Background()
	var notNull int
	var dflt sql.NullString
	if err := d.Raw().QueryRowContext(ctx,
		"SELECT \"notnull\", dflt_value FROM pragma_table_info('rules') WHERE name='remark'").
		Scan(&notNull, &dflt); err != nil {
		t.Fatalf("remark 列未补齐: %v", err)
	}
	if notNull != 1 || !dflt.Valid || dflt.String != "''" {
		t.Fatalf("remark 列定义不符: notnull=%d default=%v", notNull, dflt)
	}
	list, err := d.ListRulesFiltered(ctx, SourceFilter{All: true})
	if err != nil {
		t.Fatalf("ListRulesFiltered: %v", err)
	}
	if len(list) != 1 || list[0].Remark != "" {
		t.Fatalf("旧行备注 = %+v，期望空串", list)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	d2, err := Open(dsn)
	if err != nil {
		t.Fatalf("二次 Open(老库) 迁移不幂等: %v", err)
	}
	_ = d2.Close()
}
