// Package store 提供 SQLite 持久化存储。
//
// 对标 sub-poly 的 D1 存储方案，SubForge 用 modernc.org/sqlite（纯 Go 驱动，
// 零 cgo 依赖）替代 D1，数据文件默认 ./data/subforge.db，路径可配。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// CurrentSchemaVersion 是当前数据库 schema 版本（存于 SQLite PRAGMA user_version）。
const CurrentSchemaVersion = 1

// DB 是数据库连接池的封装。
type DB struct {
	db     *sql.DB
	dbPath string
}

// Open 打开（或创建）SQLite 数据库，注入 DSN 级 PRAGMA、执行 WAL 模式与建表，并收敛文件权限。
func Open(dsn string) (*DB, error) {
	preDSN, dbPath := prepareSQLiteDSNWithMode(dsn, false)
	// 迁移前安全检查：先以不带 journal_mode(WAL) 的连接打开已有非空老库，
	// 避免在生成 .pre-migrate.bak 之前提前改写 journal_mode 或产生 -wal/-shm。
	if dbPath != "" {
		if info, serr := os.Stat(dbPath); serr == nil && !info.IsDir() && info.Size() > 0 {
			preDB, perr := sql.Open("sqlite", preDSN)
			if perr != nil {
				return nil, fmt.Errorf("打开 SQLite 预检查: %w", perr)
			}
			preDB.SetMaxOpenConns(1)
			preDB.SetMaxIdleConns(1)
			berr := preMigrateBackupIfNeeded(preDB, dbPath)
			_ = preDB.Close()
			if berr != nil {
				return nil, fmt.Errorf("迁移前备份: %w", berr)
			}
		}
	}

	finalDSN, dbPath := prepareSQLiteDSN(dsn)
	db, err := sql.Open("sqlite", finalDSN)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite: %w", err)
	}
	// 纯 Go 驱动用 database/sql 的连接池，限制为 1 避免锁竞争。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(time.Hour)

	// WAL 模式：读写并发更好，崩溃恢复更安全。
	if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("设置 WAL: %w", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("启用外键: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("建表: %w", err)
	}
	tightenSQLitePerms(dbPath)
	return &DB{db: db, dbPath: dbPath}, nil
}

// prepareSQLiteDSN 为 DSN 安全注入连接级 _pragma（避免重复追加），并返回非内存库的文件路径。
func prepareSQLiteDSN(dsn string) (string, string) {
	return prepareSQLiteDSNWithMode(dsn, true)
}

func prepareSQLiteDSNWithMode(dsn string, withWAL bool) (string, string) {
	trimmed := strings.TrimSpace(dsn)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || trimmed == ":memory:" || strings.HasPrefix(lower, "file::memory:") {
		return injectSQLitePragmas(trimmed, []string{"busy_timeout(5000)", "foreign_keys(1)"}), ""
	}
	base, query, _ := strings.Cut(trimmed, "?")
	lowerBase := strings.ToLower(base)
	if strings.Contains(lowerBase, "mode=memory") || strings.Contains(strings.ToLower(query), "mode=memory") {
		return injectSQLitePragmas(trimmed, []string{"busy_timeout(5000)", "foreign_keys(1)"}), ""
	}
	fp := base
	if strings.HasPrefix(lowerBase, "file:") {
		if u, err := url.Parse(base); err == nil && u.Path != "" {
			fp = u.Path
		} else {
			fp = strings.TrimPrefix(base, "file:")
		}
		// Windows URI 形态 file:///C:/data/subforge.db 解析出的 Path 为 "/C:/data/subforge.db"，剥离前导斜杠。
		if len(fp) >= 3 && fp[0] == '/' && ((fp[1] >= 'A' && fp[1] <= 'Z') || (fp[1] >= 'a' && fp[1] <= 'z')) && fp[2] == ':' {
			fp = fp[1:]
		}
	}
	pragmas := []string{"busy_timeout(5000)", "foreign_keys(1)"}
	if withWAL {
		pragmas = append(pragmas, "journal_mode(WAL)", "journal_size_limit(67108864)")
	}
	return injectSQLitePragmas(trimmed, pragmas), fp
}

func injectSQLitePragmas(dsn string, wanted []string) string {
	base, query, hasQuery := strings.Cut(dsn, "?")
	params := url.Values{}
	if hasQuery && query != "" {
		if parsed, err := url.ParseQuery(query); err == nil {
			params = parsed
		}
	}
	present := make(map[string]bool, len(params["_pragma"]))
	for _, p := range params["_pragma"] {
		name := strings.ToLower(strings.TrimSpace(strings.SplitN(p, "(", 2)[0]))
		name = strings.TrimSpace(strings.SplitN(name, "=", 2)[0])
		present[name] = true
	}
	for _, w := range wanted {
		name := strings.ToLower(strings.TrimSpace(strings.SplitN(w, "(", 2)[0]))
		if !present[name] {
			params.Add("_pragma", w)
		}
	}
	if len(params) == 0 {
		return base
	}
	return base + "?" + params.Encode()
}

// tightenSQLitePerms 尽力收敛数据库及其 WAL/SHM 文件权限为 0600（POSIX 有效，Windows 下忽略错误）。
func tightenSQLitePerms(dbPath string) {
	if dbPath == "" {
		return
	}
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, 0o600)
		}
	}
}

// Close 关闭数据库连接。
func (d *DB) Close() error {
	return d.db.Close()
}

// Raw 返回底层 *sql.DB（供需要直接执行 SQL 的场景）。
func (d *DB) Raw() *sql.DB {
	return d.db
}

// --- 行类型与查询（internal/subforge 的订阅管理复用）---

// Airport 是 airports 表的一行。
type Airport struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	SubscriptionURL string `json:"subscription_url"`
	Remarks         string `json:"remarks"`
	Enabled         bool   `json:"enabled"`
	SortOrder       int    `json:"sort_order"`
	// Pipeline 是该来源的预处理管线名；空串表示不处理。
	Pipeline string `json:"pipeline"`
	// FailurePolicy 是该来源拉取失败时的订阅语义：ignore=跳过该来源继续出配置，
	// error=整份订阅返回错误（客户端保留旧配置）。空串按 ignore 处理。
	FailurePolicy string `json:"failure_policy"`
	// OutboundNode 是该来源拉取时使用的出网节点：空串=跟随设置页默认，
	// "direct"=强制直连，数字=自建节点 ID。
	OutboundNode string `json:"outbound_node"`
	// —— 流量元数据：来自上游 subscription-userinfo 响应头 ——
	Upload     int64     `json:"upload"`      // 已用上行字节
	Download   int64     `json:"download"`    // 已用下行字节
	Total      int64     `json:"total"`       // 配额总字节，0 = 无限/未知
	Expire     int64     `json:"expire"`      // 到期 unix 秒，0 = 未知
	NodeCount  int       `json:"node_count"`  // 该源解析出的节点数（按节点加权策略用）
	TrafficAt  int64     `json:"traffic_at"`  // 上次成功采集的 unix 秒，0 = 从未成功
	TrafficErr string    `json:"traffic_err"` // 上次采集失败原因，成功时清空
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// FetchAudit 是 fetch_audit 表的一行：一次订阅拉取的审计记录。
type FetchAudit struct {
	ID         int64     `json:"id"`
	AirportID  int64     `json:"airport_id"`
	URL        string    `json:"url"`
	StatusCode int       `json:"status_code"`
	Bytes      int64     `json:"bytes"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error"`
	DurationMS int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

// ProxyGroup 是 proxy_groups 表的一行。
//
// v2：分组是全局自定义库，不再归属任何订阅方案；Source 标识来源
// （空串 = 自定义，"airport:<机场名>" = 机场导入自动创建）。
type ProxyGroup struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Regex     string `json:"regex"`
	URL       string `json:"url"`
	Interval  int    `json:"interval"`
	SortOrder int    `json:"sort_order"`
	Source    string `json:"source"`
	// Members 是机场自带分组的成员（节点名/子组名）。
	// 非空时订阅按成员原样渲染，优先于 Regex；手工分组通常为空。
	Members []string `json:"members"`
	// IncludeSelf 表示订阅渲染时是否把方案选中的自建节点追加到该分组成员末尾。
	// 机场分组按显式成员渲染，自建节点不会自动出现；成员覆盖全部机场节点的组
	// 导入时默认开启，子集组默认关闭。
	IncludeSelf bool `json:"include_self"`
	// IncludeAllSources 表示订阅渲染时是否把方案里所有机场的节点并入该组。
	// 机场的「全部节点」分组（成员覆盖该机场全部节点）导入时自动开启：
	// 组名表达的是「全部」，只保留本机场节点会在多机场方案里漏掉其他机场。
	IncludeAllSources bool      `json:"include_all_sources"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// SelfNode 是 self_nodes 表的一行。
type SelfNode struct {
	ID        int64     `json:"id"`
	Link      string    `json:"link"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListSelfNodes 返回所有自建节点。
func (d *DB) ListSelfNodes(ctx context.Context) ([]SelfNode, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT id, link, COALESCE(name, ''), enabled, sort_order, created_at, updated_at FROM self_nodes ORDER BY sort_order, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SelfNode{}
	for rows.Next() {
		var n SelfNode
		if err := rows.Scan(&n.ID, &n.Link, &n.Name, &n.Enabled, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// GetSelfNode 按 id 返回自建节点；不存在时返回 sql.ErrNoRows。
func (d *DB) GetSelfNode(ctx context.Context, id int64) (*SelfNode, error) {
	var n SelfNode
	err := d.db.QueryRowContext(ctx,
		"SELECT id, link, COALESCE(name, ''), enabled, sort_order, created_at, updated_at FROM self_nodes WHERE id = ?", id).
		Scan(&n.ID, &n.Link, &n.Name, &n.Enabled, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// resolveSortOrder 把"用户显式指定的顺序"转成最终落库值：
// >0 用用户值；<=0 表示"没指定"，回退到纳秒时间戳（按创建时间自然排序）。
func resolveSortOrder(sortOrder int) int {
	if sortOrder > 0 {
		return sortOrder
	}
	return int(time.Now().UnixNano())
}

// AddSelfNode 新增自建节点；sortOrder>0 用用户值，否则回退 time.Now().UnixNano()。
func (d *DB) AddSelfNode(ctx context.Context, link, name string, enabled bool, sortOrder int) (*SelfNode, error) {
	res, err := d.db.ExecContext(ctx,
		"INSERT INTO self_nodes (link, name, enabled, sort_order) VALUES (?, ?, ?, ?)",
		link, name, enabled, resolveSortOrder(sortOrder))
	if err != nil {
		return nil, err
	}
	d.touchArtifacts(ctx)
	id, _ := res.LastInsertId()
	return d.GetSelfNode(ctx, id)
}

// UpdateSelfNode 按 id 更新自建节点；sortOrder>0 覆盖，<=0 保持原值。
func (d *DB) UpdateSelfNode(ctx context.Context, id int64, link, name string, enabled bool, sortOrder int) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE self_nodes SET link = ?, name = ?, enabled = ?, "+
			"sort_order = CASE WHEN ? > 0 THEN ? ELSE sort_order END, updated_at = ? WHERE id = ?",
		link, name, enabled, sortOrder, sortOrder, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// DeleteSelfNode 按 id 删除自建节点。
func (d *DB) DeleteSelfNode(ctx context.Context, id int64) error {
	if _, err := d.db.ExecContext(ctx, "DELETE FROM self_nodes WHERE id = ?", id); err != nil {
		return err
	}
	d.touchArtifacts(ctx)
	return nil
}

// Rule 是 rules 表的一行。
type Rule struct {
	ID         int64  `json:"id"`
	RuleType   string `json:"rule_type"`
	RuleParam  string `json:"rule_param"`
	RuleConfig int64  `json:"rule_config"`
	ResolveDNS bool   `json:"resolve_dns"`
	Enabled    bool   `json:"enabled"`
	// —— 上游导入溯源：source 标识来源，raw 保存原始规则行，origin_key 为去重键 ——
	Source    string `json:"source"`
	Raw       string `json:"raw"`
	OriginKey string `json:"origin_key"`
	// Remark 是用户备注，仅用于界面识别，不参与规则渲染。
	Remark    string `json:"remark"`
	SortOrder int    `json:"sort_order"`
	// v2：规则不再归属订阅方案（无 profile_id），只用 Source 区分来源。
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RuleSourceCount 是规则来源及条数（轻量来源列表）。
type RuleSourceCount struct {
	Source string `json:"source"`
	Count  int64  `json:"count"`
}

// ListRuleSourceCounts 按来源聚合规则条数，供规则页来源筛选使用。
func (d *DB) ListRuleSourceCounts(ctx context.Context) ([]RuleSourceCount, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT COALESCE(source, ''), COUNT(*) FROM rules GROUP BY COALESCE(source, '') ORDER BY COALESCE(source, '')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RuleSourceCount
	for rows.Next() {
		var item RuleSourceCount
		if err := rows.Scan(&item.Source, &item.Count); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// Script 是 scripts 表的一行：goja 脚本库。
// 时间列用 INTEGER unix 秒（与 fetch_audit 一致），由 Create/Update 写入。
type Script struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Kind 是脚本类型：filter（过滤节点）/ operate（加工节点）。
	// 老库/老脚本为空串，由 API 层给默认值（POST 默认 filter），store 原样存储。
	Kind      string    `json:"kind"`
	Code      string    `json:"code"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Pipeline 是 pipelines 表的一行：有序步骤管线。
// StepsJSON 原样存字符串，store 不解析步骤语义。
type Pipeline struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	StepsJSON   string    `json:"steps_json"`
	Enabled     bool      `json:"enabled"`
	SortOrder   int       `json:"sort_order"`
	Source      string    `json:"source"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RuleProvider 是 rule_providers 表的一行：从订阅导入的远程规则集。
type RuleProvider struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	RawJSON   string    `json:"raw_json"`
	Source    string    `json:"source"`
	Enabled   bool      `json:"enabled"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SubToken 是 sub_tokens 表的一行。
//
// 五个定制字段 target/pipeline/config/include/exclude 是订阅默认值：
// 空串表示「不定制，沿用现有回落链」。优先级为 query 显式参数 > 令牌字段 > 原回落链，
// 详见 internal/api/subscription.go handleSubscribe。
type SubToken struct {
	Token    string `json:"token"`
	Name     string `json:"name"`
	Target   string `json:"target"`
	Pipeline string `json:"pipeline"`
	Config   string `json:"config"`
	Include  string `json:"include"`
	Exclude  string `json:"exclude"`
	// ProfileID 标识令牌绑定的订阅方案，0 = 未绑定（行为与改动前完全一致）。
	// ProfileName 不落库，由 API 层按 ProfileID 填。
	ProfileID   int64     `json:"profile_id"`
	ProfileName string    `json:"profile_name,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListSubTokens 返回所有订阅令牌，按创建时间与令牌排序。
// name 与五个定制列可为 NULL（老库迁移前或未写），统一用 COALESCE 兜底为空串，
// 避免扫描时报 "converting NULL to string"。
func (d *DB) ListSubTokens(ctx context.Context) ([]SubToken, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT token, COALESCE(name, ''), COALESCE(target, ''), COALESCE(pipeline, ''), "+
			"COALESCE(config, ''), COALESCE(include, ''), COALESCE(exclude, ''), profile_id, created_at "+
			"FROM sub_tokens ORDER BY created_at, token")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SubToken{}
	for rows.Next() {
		var t SubToken
		if err := rows.Scan(&t.Token, &t.Name, &t.Target, &t.Pipeline, &t.Config,
			&t.Include, &t.Exclude, &t.ProfileID, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SubTokenUpdate 是 UpdateSubToken 的部分更新输入：nil 指针 = 不动该列，
// 非 nil 指针 = 写入该值（空串 = 清空）。Name 同样按指针判定是否更新。
type SubTokenUpdate struct {
	Name      *string
	Target    *string
	Pipeline  *string
	Config    *string
	Include   *string
	Exclude   *string
	ProfileID *int64
}

// UpdateSubToken 按 token 部分更新订阅令牌：只 SET 非 nil 字段，nil 字段保持原值。
// 任何字段都没有提供（全 nil）时直接成功返回（幂等空更新）。
// token 不存在时返回 sql.ErrNoRows，与 store 内其他 Update 函数一致。
//
// 动态拼 SET 子句：列名是代码内常量（不来自用户输入），值走占位符，无注入面。
func (d *DB) UpdateSubToken(ctx context.Context, token string, u SubTokenUpdate) error {
	sets := make([]string, 0, 7)
	args := make([]any, 0, 8)
	if u.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *u.Name)
	}
	if u.Target != nil {
		sets = append(sets, "target = ?")
		args = append(args, *u.Target)
	}
	if u.Pipeline != nil {
		trimmed := strings.TrimSpace(*u.Pipeline)
		sets = append(sets, "pipeline = ?")
		args = append(args, trimmed)
	}
	if u.Config != nil {
		sets = append(sets, "config = ?")
		args = append(args, *u.Config)
	}
	if u.Include != nil {
		sets = append(sets, "include = ?")
		args = append(args, *u.Include)
	}
	if u.Exclude != nil {
		sets = append(sets, "exclude = ?")
		args = append(args, *u.Exclude)
	}
	if u.ProfileID != nil {
		sets = append(sets, "profile_id = ?")
		args = append(args, *u.ProfileID)
	}
	if len(sets) == 0 {
		// 全 nil：仍需校验 token 是否存在，否则空更新会静默成功一个不存在的令牌。
		var exists string
		err := d.db.QueryRowContext(ctx, "SELECT token FROM sub_tokens WHERE token = ?", token).Scan(&exists)
		if err == sql.ErrNoRows {
			return sql.ErrNoRows
		}
		return err
	}
	query := "UPDATE sub_tokens SET " + strings.Join(sets, ", ") + " WHERE token = ?"
	args = append(args, token)
	res, err := d.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// DeleteSubToken 删除订阅令牌，并在同一方法里级联删除该令牌的预生成产物（sub_artifacts）。
// 令牌不存在时同样成功（幂等），与既有删除行为一致。
func (d *DB) DeleteSubToken(ctx context.Context, token string) error {
	if _, err := d.db.ExecContext(ctx, "DELETE FROM sub_tokens WHERE token = ?", token); err != nil {
		return err
	}
	if _, err := d.db.ExecContext(ctx, "DELETE FROM sub_artifacts WHERE token = ?", token); err != nil {
		return fmt.Errorf("删除订阅产物: %w", err)
	}
	d.touchArtifacts(ctx)
	return nil
}

// AddProxyGroup 新增「自定义来源」的代理分组；sortOrder>0 用用户值，否则回退 time.Now().UnixNano()。
//
// v2：分组不再归属订阅方案，source 固定为空串（自定义层）。
func (d *DB) AddProxyGroup(ctx context.Context, name, gtype, regex, url string, interval, sortOrder int) (*ProxyGroup, error) {
	g, err := d.AddProxyGroupWithSource(ctx, name, gtype, regex, url, interval, sortOrder, "")
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// AddProxyGroupWithSource 新增带来源的代理分组，返回新行。
// source 为空串 = 自定义分组，"airport:<机场名>" = 机场导入自动创建的分组。
// sortOrder>0 用用户值，否则回退 time.Now().UnixNano()。
func (d *DB) AddProxyGroupWithSource(ctx context.Context, name, gtype, regex, url string, interval, sortOrder int, source string) (ProxyGroup, error) {
	return d.AddProxyGroupWithMembers(ctx, name, gtype, regex, url, interval, sortOrder, source, nil)
}

// AddProxyGroupWithMembers 新增带来源与成员列表的代理分组。
// members 非空时用于机场自带分组；空列表仍按 regex 展开成员。
func (d *DB) AddProxyGroupWithMembers(ctx context.Context, name, gtype, regex, url string, interval, sortOrder int, source string, members []string) (ProxyGroup, error) {
	return d.AddProxyGroupWithMembersAndIncludeSelf(ctx, name, gtype, regex, url, interval, sortOrder, source, members, false)
}

// AddProxyGroupWithMembersAndIncludeSelf 同 AddProxyGroupWithMembers，额外指定
// 是否在订阅渲染时追加自建节点。
func (d *DB) AddProxyGroupWithMembersAndIncludeSelf(ctx context.Context, name, gtype, regex, url string, interval, sortOrder int, source string, members []string, includeSelf bool) (ProxyGroup, error) {
	return d.AddProxyGroupWithMembersAndFlags(ctx, name, gtype, regex, url, interval, sortOrder, source, members, includeSelf, false)
}

// AddProxyGroupWithMembersAndFlags 新增带成员列表的分组，并指定自建/全部来源扩展。
func (d *DB) AddProxyGroupWithMembersAndFlags(ctx context.Context, name, gtype, regex, url string, interval, sortOrder int, source string, members []string, includeSelf, includeAllSources bool) (ProxyGroup, error) {
	membersJSON, err := marshalLayerList(members)
	if err != nil {
		return ProxyGroup{}, err
	}
	res, err := d.db.ExecContext(ctx,
		"INSERT INTO proxy_groups (name, type, regex, url, interval, sort_order, source, members, include_self, include_all_sources) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		name, gtype, regex, url, interval, resolveSortOrder(sortOrder), source, membersJSON, includeSelf, includeAllSources)
	if err != nil {
		return ProxyGroup{}, err
	}
	d.touchArtifacts(ctx)
	id, err := res.LastInsertId()
	if err != nil {
		return ProxyGroup{}, err
	}
	g, err := scanProxyGroup(d.db.QueryRowContext(ctx, "SELECT "+groupColumns+" FROM proxy_groups WHERE id = ?", id))
	if err != nil {
		return ProxyGroup{}, err
	}
	return g, nil
}

// GetProxyGroup 按 id 返回代理分组；不存在时返回 sql.ErrNoRows。
func (d *DB) GetProxyGroup(ctx context.Context, id int64) (*ProxyGroup, error) {
	var g ProxyGroup
	var members string
	err := d.db.QueryRowContext(ctx,
		"SELECT id, name, type, COALESCE(regex, ''), COALESCE(url, ''), COALESCE(interval, 0), sort_order, COALESCE(source, ''), COALESCE(members, ''), COALESCE(include_self, 0), COALESCE(include_all_sources, 0), created_at, updated_at FROM proxy_groups WHERE id = ?", id).
		Scan(&g.ID, &g.Name, &g.Type, &g.Regex, &g.URL, &g.Interval, &g.SortOrder, &g.Source, &members, &g.IncludeSelf, &g.IncludeAllSources, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		return nil, err
	}
	g.Members = parseLayerList(members)
	return &g, nil
}

// UpdateProxyGroup 按 id 更新代理分组（SQL 参数化）；目标不存在时返回 sql.ErrNoRows。
// sortOrder>0 覆盖，<=0 保持原值。
func (d *DB) UpdateProxyGroup(ctx context.Context, id int64, name, gtype, regex, url string, interval, sortOrder int) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE proxy_groups SET name = ?, type = ?, regex = ?, url = ?, interval = ?, "+
			"sort_order = CASE WHEN ? > 0 THEN ? ELSE sort_order END, updated_at = ? WHERE id = ?",
		name, gtype, regex, url, interval, sortOrder, sortOrder, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// SetProxyGroupMembers 保存分组的显式成员列表（自定义分组的附加成员 / 机场导入的成员）。
func (d *DB) SetProxyGroupMembers(ctx context.Context, id int64, members []string) error {
	membersJSON, err := marshalLayerList(members)
	if err != nil {
		return err
	}
	res, err := d.db.ExecContext(ctx,
		"UPDATE proxy_groups SET members = ?, updated_at = ? WHERE id = ?",
		membersJSON, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// SetProxyGroupIncludeSelf 保存分组是否在订阅里追加自建节点。
func (d *DB) SetProxyGroupIncludeSelf(ctx context.Context, id int64, includeSelf bool) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE proxy_groups SET include_self = ?, updated_at = ? WHERE id = ?",
		includeSelf, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// SetProxyGroupIncludeAllSources 保存分组是否把方案里所有机场的节点并入。
func (d *DB) SetProxyGroupIncludeAllSources(ctx context.Context, id int64, includeAll bool) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE proxy_groups SET include_all_sources = ?, updated_at = ? WHERE id = ?",
		includeAll, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// UpdateImportedGroupMembersFlags 刷新机场分组的成员与扩展标志。
// 只更新上游派生字段，保留用户在分组页改过的类型、测活与排序。
func (d *DB) UpdateImportedGroupMembersFlags(ctx context.Context, id int64, members []string, includeSelf, includeAllSources bool) error {
	membersJSON, err := marshalLayerList(members)
	if err != nil {
		return err
	}
	res, err := d.db.ExecContext(ctx,
		"UPDATE proxy_groups SET members = ?, include_self = ?, include_all_sources = ?, updated_at = ? WHERE id = ?",
		membersJSON, includeSelf, includeAllSources, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// UpdateRuleFromSource 用规则源里的新行覆盖一条自定义规则，包含 raw/origin_key。
// 规则源更新后重复挑选时，目标可能变化（甚至变成 DIRECT），必须同时刷新 raw，
// 否则渲染层在 rule_config=0 时会继续使用旧目标。
func (d *DB) UpdateRuleFromSource(ctx context.Context, id int64, ruleType, ruleParam string, ruleConfig int64, resolveDNS bool, raw, originKey string) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE rules SET rule_type = ?, rule_param = ?, rule_config = ?, resolve_dns = ?, raw = ?, origin_key = ?, enabled = 1, updated_at = ? WHERE id = ? AND source = ''",
		ruleType, ruleParam, ruleConfig, resolveDNS, raw, originKey, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// GetRule 按 id 返回规则；不存在时返回 sql.ErrNoRows。
func (d *DB) GetRule(ctx context.Context, id int64) (*Rule, error) {
	r, err := scanRule(d.db.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM rules WHERE id = ?", id))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// UpdateRule 按 id 更新规则（SQL 参数化）；目标不存在时返回 sql.ErrNoRows。
func (d *DB) UpdateRule(ctx context.Context, id int64, ruleType, ruleParam string, ruleConfig int64, resolveDNS, enabled bool) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE rules SET rule_type = ?, rule_param = ?, rule_config = ?, resolve_dns = ?, enabled = ?, updated_at = ? WHERE id = ?",
		ruleType, ruleParam, ruleConfig, resolveDNS, enabled, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// UpdateRuleFields 用一条 UPDATE 原子更新来源、核心字段与备注。
// source/remark 为 nil 时保持原值；空串表示改为空。
// 任一步失败不会留下部分更新；撞唯一索引时返回固定文案错误。
func (d *DB) UpdateRuleFields(ctx context.Context, id int64, source *string, ruleType, ruleParam string, ruleConfig int64, resolveDNS, enabled bool, remark *string) error {
	var src any
	if source != nil {
		src = *source
	}
	var rem any
	if remark != nil {
		rem = *remark
	}
	res, err := d.db.ExecContext(ctx,
		"UPDATE rules SET source = COALESCE(?, source), rule_type = ?, rule_param = ?, rule_config = ?, "+
			"resolve_dns = ?, enabled = ?, remark = COALESCE(?, remark), updated_at = ? WHERE id = ?",
		src, ruleType, ruleParam, ruleConfig, resolveDNS, enabled, rem, time.Now(), id)
	if err != nil {
		return wrapUniqueRuleError(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// SetRuleRemark 更新规则备注。备注不参与渲染，不触发产物失效。
func (d *DB) SetRuleRemark(ctx context.Context, id int64, remark string) error {
	res, err := d.db.ExecContext(ctx,
		"UPDATE rules SET remark = ?, updated_at = ? WHERE id = ?", remark, time.Now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// AddRuleWithSource 新增一条带来源的规则，返回新行。
//
// rule.Source 决定它落在哪个来源层（空串 = 自定义规则，"airport:<机场名>" = 机场导入）。
// sortOrder>0 用用户值，否则回退纳秒时间戳（与分组一致）。
// 撞唯一索引 (source, origin_key) 时返回固定文案错误（API 层判 409）。
func (d *DB) AddRuleWithSource(ctx context.Context, rule Rule) (*Rule, error) {
	res, err := d.db.ExecContext(ctx,
		"INSERT INTO rules (rule_type, rule_param, rule_config, resolve_dns, enabled, source, raw, origin_key, remark, sort_order, created_at, updated_at) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		rule.RuleType, rule.RuleParam, rule.RuleConfig, rule.ResolveDNS, rule.Enabled,
		rule.Source, rule.Raw, rule.OriginKey, rule.Remark, resolveSortOrder(rule.SortOrder), time.Now(), time.Now())
	if err != nil {
		return nil, wrapUniqueRuleError(err)
	}
	d.touchArtifacts(ctx)
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	r, err := scanRule(d.db.QueryRowContext(ctx, "SELECT "+ruleColumns+" FROM rules WHERE id = ?", id))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// addColumnIfMissing 幂等加列：SQLite 没有 ADD COLUMN IF NOT EXISTS，
// 用 PRAGMA table_info 判定该列是否已存在，避免重复迁移报 duplicate column。
func addColumnIfMissing(db *sql.DB, table, column, decl string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
	return err
}

// columnExists 报告 table 是否已有 column 列（PRAGMA table_info）。
// v2 迁移用它判定「旧库是否还有 rules/proxy_groups 的 profile_id」，
// 从而对老库走 DROP COLUMN 分支、对新库跳过。
func columnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, nil
}

// migrate 建表（幂等）。
func migrate(db *sql.DB) error {
	stmts := []string{
		// 订阅（airport）管理
		`CREATE TABLE IF NOT EXISTS airports (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			name            TEXT NOT NULL,
			subscription_url TEXT NOT NULL,
			remarks         TEXT,
			enabled         INTEGER DEFAULT 1,
			sort_order      INTEGER DEFAULT 0,
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 代理分组管理
		`CREATE TABLE IF NOT EXISTS proxy_groups (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL,
			type        TEXT NOT NULL DEFAULT 'select',
			regex       TEXT,
			url         TEXT,
			interval    INTEGER,
			sort_order   INTEGER DEFAULT 0,
			members      TEXT NOT NULL DEFAULT '',
			include_self INTEGER NOT NULL DEFAULT 0,
			include_all_sources INTEGER NOT NULL DEFAULT 0,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 规则管理
		`CREATE TABLE IF NOT EXISTS rules (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_type   TEXT NOT NULL,
			rule_param  TEXT,
			rule_config INTEGER NOT NULL,
			resolve_dns INTEGER DEFAULT 1,
			enabled     INTEGER DEFAULT 1,
			sort_order  INTEGER DEFAULT 0,
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// rule-providers（从订阅导入的远程规则集）
		`CREATE TABLE IF NOT EXISTS rule_providers (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL,
			raw_json    TEXT NOT NULL,
			source      TEXT,
			enabled     INTEGER DEFAULT 1,
			sort_order  INTEGER DEFAULT 0,
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 自建节点
		`CREATE TABLE IF NOT EXISTS self_nodes (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			link        TEXT NOT NULL,
			name        TEXT,
			enabled     INTEGER DEFAULT 1,
			sort_order  INTEGER DEFAULT 0,
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 来源级处理管线：机场按 airport:<id> 存，自建节点集合按 self 存。
		`CREATE TABLE IF NOT EXISTS source_pipelines (
			source_key TEXT PRIMARY KEY,
			pipeline   TEXT NOT NULL DEFAULT '',
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 通用配置（DNS、mixed-port 等全局设置）
		`CREATE TABLE IF NOT EXISTS config (
			key         TEXT PRIMARY KEY,
			value       TEXT NOT NULL,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 机场上游原文缓存：订阅在间隔内直接使用，后台任务按间隔刷新。
		// 以订阅 URL 为键，机场改地址后旧条目不再被读取。
		`CREATE TABLE IF NOT EXISTS source_cache (
			url        TEXT PRIMARY KEY,
			content    BLOB NOT NULL,
			fetched_at INTEGER NOT NULL
		);`,
		// 订阅令牌（生成 /subscribe?token=xxx）
		`CREATE TABLE IF NOT EXISTS sub_tokens (
			token       TEXT PRIMARY KEY,
			name        TEXT,
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// 拉取审计（每次订阅拉取一条，只保留最近 N 条）
		`CREATE TABLE IF NOT EXISTS fetch_audit (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			airport_id  INTEGER NOT NULL,
			url         TEXT    NOT NULL,
			status_code INTEGER NOT NULL DEFAULT 0,
			bytes       INTEGER NOT NULL DEFAULT 0,
			ok          INTEGER NOT NULL DEFAULT 0,
			error       TEXT    NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at  INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_fetch_audit_created ON fetch_audit(created_at DESC);`,
		// 订阅产物缓存：每个令牌一份预生成配置，按全局版本号守卫（旧版本不覆盖新版本）。
		`CREATE TABLE IF NOT EXISTS sub_artifacts (
			token        TEXT PRIMARY KEY,
			profile_id   INTEGER NOT NULL DEFAULT 0,
			version      INTEGER NOT NULL,
			body         BLOB NOT NULL,
			etag         TEXT NOT NULL,
			generated_at INTEGER NOT NULL
		);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("执行建表: %w", err)
		}
	}
	// sub_tokens 五个定制列：老库用 ALTER 幂等补齐。
	// 不改上面的 CREATE TABLE（建表语句保持三列历史形态），保证「新库/老库走同一条加列路径」，
	// 列定义只有一处事实源。空串 = 现状行为（不定制，沿用回落链）。
	for _, c := range []struct{ col, decl string }{
		{"target", "TEXT NOT NULL DEFAULT ''"},
		{"pipeline", "TEXT NOT NULL DEFAULT ''"},
		{"config", "TEXT NOT NULL DEFAULT ''"},
		{"include", "TEXT NOT NULL DEFAULT ''"},
		{"exclude", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "sub_tokens", c.col, c.decl); err != nil {
			return fmt.Errorf("迁移 sub_tokens.%s: %w", c.col, err)
		}
	}
	// sub_artifacts.target：老库补列，记录产物实际渲染的 target；空串是历史行，
	// 命中时按「目标未知」保守处理（UA 推断出目标时重新实时编译并回填）。
	if err := addColumnIfMissing(db, "sub_artifacts", "target", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("迁移 sub_artifacts.target: %w", err)
	}
	// airports 的流量元数据列：老库用 ALTER 幂等补齐。
	// 不改上面的 CREATE TABLE，保证「新库/老库走同一条加列路径」，
	// 列定义只有一处事实源。
	for _, c := range []struct{ col, decl string }{
		{"upload", "INTEGER NOT NULL DEFAULT 0"},
		{"download", "INTEGER NOT NULL DEFAULT 0"},
		{"total", "INTEGER NOT NULL DEFAULT 0"},
		{"expire", "INTEGER NOT NULL DEFAULT 0"},
		{"node_count", "INTEGER NOT NULL DEFAULT 0"},
		{"traffic_at", "INTEGER NOT NULL DEFAULT 0"},
		{"traffic_err", "TEXT NOT NULL DEFAULT ''"},
		{"failure_policy", "TEXT NOT NULL DEFAULT 'ignore'"},
		{"outbound_node", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "airports", c.col, c.decl); err != nil {
			return fmt.Errorf("迁移 airports.%s: %w", c.col, err)
		}
	}
	// scripts / pipelines 新表（CREATE TABLE IF NOT EXISTS 幂等）。
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS scripts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			kind        TEXT NOT NULL DEFAULT '',
			code        TEXT NOT NULL,
			enabled     INTEGER NOT NULL DEFAULT 1,
			created_at  INTEGER NOT NULL DEFAULT 0,
			updated_at  INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS pipelines (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			steps_json  TEXT NOT NULL DEFAULT '[]',
			enabled     INTEGER NOT NULL DEFAULT 1,
			sort_order  INTEGER NOT NULL DEFAULT 0,
			source      TEXT NOT NULL DEFAULT 'ui',
			created_at  INTEGER NOT NULL DEFAULT 0,
			updated_at  INTEGER NOT NULL DEFAULT 0
		)`,
		// 订阅方案（Profile）：一个方案 = 一套模板 + 一套规则 + 一套分组。
		// config 为 INI 模板（远程 URL 或本地路径），空串 = 用默认配置；
		// pipeline 为默认管线名，空串 = 用全局回落；enabled=0 = 方案停用。
		`CREATE TABLE IF NOT EXISTS profiles (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			config      TEXT NOT NULL DEFAULT '',
			pipeline    TEXT NOT NULL DEFAULT '',
			target      TEXT NOT NULL DEFAULT '',
			include     TEXT NOT NULL DEFAULT '',
			exclude     TEXT NOT NULL DEFAULT '',
			enabled     INTEGER NOT NULL DEFAULT 1,
			sort_order  INTEGER NOT NULL DEFAULT 0,
			airport_ids TEXT NOT NULL DEFAULT '',
			self_node_ids TEXT NOT NULL DEFAULT '',
			final_group TEXT NOT NULL DEFAULT '',
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("执行建表: %w", err)
		}
	}
	// scripts.kind：老库用 ALTER 幂等补齐（与上面 CREATE TABLE 同一定义，
	// 老脚本迁移后 kind 为空串，不改变历史数据语义）。
	if err := addColumnIfMissing(db, "scripts", "kind", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("迁移 scripts.kind: %w", err)
	}
	// profiles 来源列：老库幂等补齐。空串 = 未限制（全部启用来源）。
	for _, c := range []struct{ col, decl string }{
		{"target", "TEXT NOT NULL DEFAULT ''"},
		{"include", "TEXT NOT NULL DEFAULT ''"},
		{"exclude", "TEXT NOT NULL DEFAULT ''"},
		{"airport_ids", "TEXT NOT NULL DEFAULT ''"},
		{"self_node_ids", "TEXT NOT NULL DEFAULT ''"},
		{"final_group", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "profiles", c.col, c.decl); err != nil {
			return fmt.Errorf("迁移 profiles.%s: %w", c.col, err)
		}
	}
	// rules 溯源列：老库用 ALTER 幂等补齐。
	for _, c := range []struct{ col, decl string }{
		{"source", "TEXT NOT NULL DEFAULT ''"},
		{"raw", "TEXT NOT NULL DEFAULT ''"},
		{"origin_key", "TEXT NOT NULL DEFAULT ''"},
		{"remark", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "rules", c.col, c.decl); err != nil {
			return fmt.Errorf("迁移 rules.%s: %w", c.col, err)
		}
	}
	// v2：sub_tokens.profile_id 保留（令牌仍可绑定方案，0 = 未绑定）。
	// rules / proxy_groups 不再有 profile_id：老库走下面的 DROP COLUMN 分支，
	// 新库根本不建这列，两种路径都不会再补回来。
	if err := addColumnIfMissing(db, "sub_tokens", "profile_id", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("迁移 sub_tokens.profile_id: %w", err)
	}
	// v2：方案层顺序列（profiles.rule_layers / group_layers），JSON 文本数组，
	// 空串 = 默认三层。与 rules/proxy_groups 一样走 ALTER 幂等补齐，
	// 保证「新库/老库同一条加列路径」，列定义只有一处事实源。
	// rule_sources 同为 JSON 文本数组：方案绑定的规则源名（空串 = 未绑定），
	// 订阅时把这些规则源「当前版本」产物内联进订阅并替换模板规则。
	for _, c := range []struct{ col, decl string }{
		{"rule_layers", "TEXT NOT NULL DEFAULT ''"},
		{"group_layers", "TEXT NOT NULL DEFAULT ''"},
		{"rule_sources", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "profiles", c.col, c.decl); err != nil {
			return fmt.Errorf("迁移 profiles.%s: %w", c.col, err)
		}
	}
	// v2：proxy_groups 增加 source 列（语义同 rules.source）。
	if err := addColumnIfMissing(db, "proxy_groups", "source", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("迁移 proxy_groups.source: %w", err)
	}
	if err := addColumnIfMissing(db, "proxy_groups", "members", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("迁移 proxy_groups.members: %w", err)
	}
	if err := addColumnIfMissing(db, "proxy_groups", "include_self", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("迁移 proxy_groups.include_self: %w", err)
	}
	if err := addColumnIfMissing(db, "proxy_groups", "include_all_sources", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("迁移 proxy_groups.include_all_sources: %w", err)
	}
	// rule_providers 唯一索引：先按 (source, name) 去重，保留最小 id，避免老库重复行导致建索引失败。
	if _, err := db.Exec("DELETE FROM rule_providers WHERE id NOT IN (SELECT MIN(id) FROM rule_providers GROUP BY source, name)"); err != nil {
		return fmt.Errorf("去重 rule_providers: %w", err)
	}
	// v2 去 profile_id：老库（v1）的 rules / proxy_groups 有 profile_id 列，
	// 必须先 DROP 索引（SQLite 不允许 DROP 被索引的列）→ 跨方案去重 → DROP COLUMN。
	rulesHasProfileID, err := columnExists(db, "rules", "profile_id")
	if err != nil {
		return fmt.Errorf("检查 rules.profile_id: %w", err)
	}
	groupsHasProfileID, err := columnExists(db, "proxy_groups", "profile_id")
	if err != nil {
		return fmt.Errorf("检查 proxy_groups.profile_id: %w", err)
	}
	if rulesHasProfileID || groupsHasProfileID {
		// 老库的索引是 (profile_id, source, origin_key)，跨方案合并后同一
		// (source, origin_key) 可能有多行，必须先 DROP 再重建，否则 DROP COLUMN 会被拒。
		if _, err := db.Exec("DROP INDEX IF EXISTS idx_rules_origin"); err != nil {
			return fmt.Errorf("删除旧索引 idx_rules_origin: %w", err)
		}
		if rulesHasProfileID {
			// 去重：同 (source, origin_key) 只保留 id 最小的一行；origin_key='' 的手工行不参与。
			if _, err := db.Exec("DELETE FROM rules WHERE origin_key <> '' AND id NOT IN " +
				"(SELECT MIN(id) FROM rules WHERE origin_key <> '' GROUP BY source, origin_key)"); err != nil {
				return fmt.Errorf("去重 rules 的 (source, origin_key): %w", err)
			}
			if _, err := db.Exec("ALTER TABLE rules DROP COLUMN profile_id"); err != nil {
				return fmt.Errorf("删除 rules.profile_id: %w", err)
			}
		}
		if groupsHasProfileID {
			if _, err := db.Exec("ALTER TABLE proxy_groups DROP COLUMN profile_id"); err != nil {
				return fmt.Errorf("删除 proxy_groups.profile_id: %w", err)
			}
		}
	}
	// 唯一索引（v2 两列版本）：只约束真正带 origin_key 的导入行；
	// 手工规则（origin_key=''）不被约束，允许多行共存。
	// 先 DROP 再 CREATE：老库的索引可能是三列 (profile_id, source, origin_key)，
	// 光靠 IF NOT EXISTS 会把旧索引留下来，导致不同方案的「同来源同去重键」规则无法共存。
	if _, err := db.Exec("DROP INDEX IF EXISTS idx_rules_origin"); err != nil {
		return fmt.Errorf("删除旧索引 idx_rules_origin: %w", err)
	}
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_rules_origin ON rules(source, origin_key) WHERE origin_key <> ''"); err != nil {
		return fmt.Errorf("创建 idx_rules_origin: %w", err)
	}
	// 同理：只约束带 source 的导入行；手工 provider（source=''）可共存。
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_rule_providers_source_name ON rule_providers(source, name) WHERE source <> ''"); err != nil {
		return fmt.Errorf("创建 idx_rule_providers_source_name: %w", err)
	}
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d;", CurrentSchemaVersion)); err != nil {
		return fmt.Errorf("设置 user_version: %w", err)
	}
	return nil
}

// AddFetchAudit 记一条拉取审计。CreatedAt 为零值时取当前时间。
func (d *DB) AddFetchAudit(ctx context.Context, a FetchAudit) error {
	sec := a.CreatedAt.Unix()
	if a.CreatedAt.IsZero() {
		sec = time.Now().Unix()
	}
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO fetch_audit (airport_id, url, status_code, bytes, ok, error, duration_ms, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.AirportID, a.URL, a.StatusCode, a.Bytes, a.OK, a.Error, a.DurationMS, sec)
	return err
}

// ListFetchAudit 按 created_at 倒序、id 倒序返回最近 limit 条；limit <= 0 视为 100。
func (d *DB) ListFetchAudit(ctx context.Context, limit int) ([]FetchAudit, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, airport_id, url, status_code, bytes, ok, error, duration_ms, created_at
		 FROM fetch_audit ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FetchAudit{}
	for rows.Next() {
		var (
			a   FetchAudit
			sec int64
		)
		if err := rows.Scan(&a.ID, &a.AirportID, &a.URL, &a.StatusCode, &a.Bytes, &a.OK, &a.Error, &a.DurationMS, &sec); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(sec, 0).UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

// PruneFetchAudit 只保留最近 keep 条；keep <= 0 时不做任何事。返回删除的行数。
func (d *DB) PruneFetchAudit(ctx context.Context, keep int) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	res, err := d.db.ExecContext(ctx,
		`DELETE FROM fetch_audit WHERE id NOT IN (
			SELECT id FROM fetch_audit ORDER BY created_at DESC, id DESC LIMIT ?
		 )`, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// --- scripts（goja 脚本库）---

// ListScripts 返回所有脚本，按 name 排序。
func (d *DB) ListScripts(ctx context.Context) ([]Script, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT id, name, COALESCE(description, ''), kind, code, enabled, created_at, updated_at FROM scripts ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Script{}
	for rows.Next() {
		var (
			s          Script
			createdSec int64
			updatedSec int64
		)
		if err := rows.Scan(&s.ID, &s.Name, &s.Description, &s.Kind, &s.Code, &s.Enabled, &createdSec, &updatedSec); err != nil {
			return nil, err
		}
		s.CreatedAt = time.Unix(createdSec, 0).UTC()
		s.UpdatedAt = time.Unix(updatedSec, 0).UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetScript 按 id 返回脚本；不存在时返回 sql.ErrNoRows。
func (d *DB) GetScript(ctx context.Context, id int64) (Script, error) {
	var (
		s          Script
		createdSec int64
		updatedSec int64
	)
	err := d.db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(description, ''), kind, code, enabled, created_at, updated_at FROM scripts WHERE id = ?", id).
		Scan(&s.ID, &s.Name, &s.Description, &s.Kind, &s.Code, &s.Enabled, &createdSec, &updatedSec)
	if err != nil {
		return Script{}, err
	}
	s.CreatedAt = time.Unix(createdSec, 0).UTC()
	s.UpdatedAt = time.Unix(updatedSec, 0).UTC()
	return s, nil
}

// GetScriptByName 按 name 返回脚本；不存在时返回 sql.ErrNoRows（热路径）。
func (d *DB) GetScriptByName(ctx context.Context, name string) (Script, error) {
	var (
		s          Script
		createdSec int64
		updatedSec int64
	)
	err := d.db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(description, ''), kind, code, enabled, created_at, updated_at FROM scripts WHERE name = ?", name).
		Scan(&s.ID, &s.Name, &s.Description, &s.Kind, &s.Code, &s.Enabled, &createdSec, &updatedSec)
	if err != nil {
		return Script{}, err
	}
	s.CreatedAt = time.Unix(createdSec, 0).UTC()
	s.UpdatedAt = time.Unix(updatedSec, 0).UTC()
	return s, nil
}

// CreateScript 新增脚本，返回带 ID 的副本。
// 名称入库前统一去首尾空白：运行期 ref 按 TrimSpace 后的名字查库，
// 存入带空白的名字会永远解析不到。
func (d *DB) CreateScript(ctx context.Context, s Script) (*Script, error) {
	s.Name = strings.TrimSpace(s.Name)
	now := time.Now().UTC()
	created := s.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := s.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	res, err := d.db.ExecContext(ctx,
		"INSERT INTO scripts (name, description, kind, code, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		s.Name, s.Description, s.Kind, s.Code, s.Enabled, created.Unix(), updated.Unix())
	if err != nil {
		return nil, err
	}
	d.touchArtifacts(ctx)
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	got, err := d.GetScript(ctx, id)
	if err != nil {
		return nil, err
	}
	return &got, nil
}

// isScriptOp 报告步骤类型是否引用脚本库；只有这两类的 args.ref 指向脚本名。
func isScriptOp(op string) bool {
	return op == "filter.script" || op == "op.script"
}

// rewriteScriptRefs 把一条管线 steps_json 里 ref=<oldName> 的脚本引用改成 newName。
//
// 用 map[string]json.RawMessage 只动 args.ref：其它参数与未知步骤字段原样保留
// （代价是对象键顺序会被重排，JSON 语义不受影响）。JSON 非法或结构不认识时
// 原样返回 false，让脚本改名不因一行脏数据整体失败。
//
// 匹配按运行期口径 TrimSpace(ref) == oldName：脚本名入库时已统一去空白，
// 历史 ref 带首尾空白仍能解析到旧脚本，改名必须一并迁走。
func rewriteScriptRefs(raw, oldName, newName string) (string, bool) {
	var steps []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &steps); err != nil {
		return raw, false
	}
	changed := false
	for _, step := range steps {
		var op string
		if err := json.Unmarshal(step["op"], &op); err != nil || !isScriptOp(op) {
			continue
		}
		var args map[string]json.RawMessage
		if err := json.Unmarshal(step["args"], &args); err != nil {
			continue
		}
		var ref string
		if err := json.Unmarshal(args["ref"], &ref); err != nil || strings.TrimSpace(ref) != oldName {
			continue
		}
		// 字符串与已解析 RawMessage 的编码不会失败，这里不必再分支。
		encoded, _ := json.Marshal(newName)
		args["ref"] = encoded
		encodedArgs, _ := json.Marshal(args)
		step["args"] = encodedArgs
		changed = true
	}
	if !changed {
		return raw, false
	}
	out, _ := json.Marshal(steps)
	return string(out), true
}

// UpdateScript 按 id 更新脚本；RowsAffected==0 返回 sql.ErrNoRows。
//
// 改名时在同一事务里迁移控制台管线步骤里的 ref=<旧名>：步骤解析按脚本名查库，
// 只改脚本行会让引用它的管线在下次转换时报「脚本不存在」。模板 INI 里的 ref
// 是外部文件，无法在这里迁移（与管线改名的边界一致）。
func (d *DB) UpdateScript(ctx context.Context, s Script) error {
	s.Name = strings.TrimSpace(s.Name)
	now := time.Now().UTC()
	updated := s.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var oldName string
	if err := tx.QueryRowContext(ctx, "SELECT name FROM scripts WHERE id = ?", s.ID).Scan(&oldName); err != nil {
		return err
	}
	// 存在性已由上面的 SELECT 在同一事务里确认，UPDATE 不可能 0 行，无需再看 RowsAffected。
	if _, err := tx.ExecContext(ctx,
		"UPDATE scripts SET name = ?, description = ?, kind = ?, code = ?, enabled = ?, updated_at = ? WHERE id = ?",
		s.Name, s.Description, s.Kind, s.Code, s.Enabled, updated.Unix(), s.ID); err != nil {
		return err
	}
	// oldName 为空说明是脏数据行：步骤里的空 ref 不是合法脚本名，不能当成
	// 同名引用一起迁走。
	if oldName != "" && oldName != s.Name {
		rows, err := tx.QueryContext(ctx, "SELECT id, steps_json FROM pipelines")
		if err != nil {
			return err
		}
		type pipelineUpdate struct {
			id    int64
			steps string
		}
		var updates []pipelineUpdate
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				_ = rows.Close()
				return err
			}
			if next, ok := rewriteScriptRefs(raw, oldName, s.Name); ok {
				updates = append(updates, pipelineUpdate{id: id, steps: next})
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx,
				"UPDATE pipelines SET steps_json = ?, updated_at = ? WHERE id = ?", u.steps, now.Unix(), u.id); err != nil {
				return fmt.Errorf("脚本改名迁移管线引用: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.touchArtifacts(ctx)
	return nil
}

// DeleteScript 按 id 删除脚本；RowsAffected==0 返回 sql.ErrNoRows。
func (d *DB) DeleteScript(ctx context.Context, id int64) error {
	res, err := d.db.ExecContext(ctx, "DELETE FROM scripts WHERE id = ?", id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// --- pipelines（有序步骤管线）---

// ListPipelines 返回所有管线，按 sort_order, name 排序。
func (d *DB) ListPipelines(ctx context.Context) ([]Pipeline, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT id, name, COALESCE(description, ''), steps_json, enabled, sort_order, COALESCE(source, ''), created_at, updated_at FROM pipelines ORDER BY sort_order, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pipeline{}
	for rows.Next() {
		var (
			p          Pipeline
			createdSec int64
			updatedSec int64
		)
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.StepsJSON, &p.Enabled, &p.SortOrder, &p.Source, &createdSec, &updatedSec); err != nil {
			return nil, err
		}
		p.CreatedAt = time.Unix(createdSec, 0).UTC()
		p.UpdatedAt = time.Unix(updatedSec, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPipeline 按 id 返回管线；不存在时返回 sql.ErrNoRows。
func (d *DB) GetPipeline(ctx context.Context, id int64) (Pipeline, error) {
	var (
		p          Pipeline
		createdSec int64
		updatedSec int64
	)
	err := d.db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(description, ''), steps_json, enabled, sort_order, COALESCE(source, ''), created_at, updated_at FROM pipelines WHERE id = ?", id).
		Scan(&p.ID, &p.Name, &p.Description, &p.StepsJSON, &p.Enabled, &p.SortOrder, &p.Source, &createdSec, &updatedSec)
	if err != nil {
		return Pipeline{}, err
	}
	p.CreatedAt = time.Unix(createdSec, 0).UTC()
	p.UpdatedAt = time.Unix(updatedSec, 0).UTC()
	return p, nil
}

// GetPipelineByName 按 name 返回管线；不存在时返回 sql.ErrNoRows。
func (d *DB) GetPipelineByName(ctx context.Context, name string) (Pipeline, error) {
	var (
		p          Pipeline
		createdSec int64
		updatedSec int64
	)
	err := d.db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(description, ''), steps_json, enabled, sort_order, COALESCE(source, ''), created_at, updated_at FROM pipelines WHERE name = ?", name).
		Scan(&p.ID, &p.Name, &p.Description, &p.StepsJSON, &p.Enabled, &p.SortOrder, &p.Source, &createdSec, &updatedSec)
	if err != nil {
		return Pipeline{}, err
	}
	p.CreatedAt = time.Unix(createdSec, 0).UTC()
	p.UpdatedAt = time.Unix(updatedSec, 0).UTC()
	return p, nil
}

// CreatePipeline 新增管线，返回带 ID 的副本。
func (d *DB) CreatePipeline(ctx context.Context, p Pipeline) (*Pipeline, error) {
	now := time.Now().UTC()
	created := p.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := p.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	if p.StepsJSON == "" {
		p.StepsJSON = "[]"
	}
	if p.Source == "" {
		p.Source = "ui"
	}
	res, err := d.db.ExecContext(ctx,
		"INSERT INTO pipelines (name, description, steps_json, enabled, sort_order, source, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		p.Name, p.Description, p.StepsJSON, p.Enabled, p.SortOrder, p.Source, created.Unix(), updated.Unix())
	if err != nil {
		return nil, err
	}
	d.touchArtifacts(ctx)
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	got, err := d.GetPipeline(ctx, id)
	if err != nil {
		return nil, err
	}
	return &got, nil
}

// sqlTrimSpace 是与 strings.TrimSpace 近似一致的 SQLite 字符集。
// 引用方（来源/方案/令牌/全局默认）在运行期都会 TrimSpace 后再使用，
// 历史数据里可能带首尾空白；改名迁移必须按同一口径匹配，否则会漏改仍有效的绑定。
const sqlTrimSpace = `char(9,10,11,12,13,133,160)||' '`

// UpdatePipeline 按 id 更新管线；RowsAffected==0 返回 sql.ErrNoRows。
//
// 改名时在同一事务里把引用方（source_pipelines / profiles / sub_tokens /
// config['subscribe.pipeline']）的管线名迁移到新名：这些位置存的都是名字而不是
// pipelines.id，只改定义行会让来源、方案、令牌与全局默认留下指向旧名的悬空绑定，
// 订阅在下次转换时报「未找到命名管线」。匹配时按运行期 TrimSpace 口径，
// 写回统一为去空白后的新名。删除不迁移——界面在删除前已提示引用方会失效。
func (d *DB) UpdatePipeline(ctx context.Context, p Pipeline) error {
	p.Name = strings.TrimSpace(p.Name)
	now := time.Now().UTC()
	updated := p.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	steps := p.StepsJSON
	if steps == "" {
		steps = "[]"
	}
	src := p.Source
	if src == "" {
		src = "ui"
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var oldName string
	if err := tx.QueryRowContext(ctx, "SELECT name FROM pipelines WHERE id = ?", p.ID).Scan(&oldName); err != nil {
		return err
	}
	// 存在性已由上面的 SELECT 在同一事务里确认，UPDATE 不可能 0 行，无需再看 RowsAffected。
	if _, err := tx.ExecContext(ctx,
		"UPDATE pipelines SET name = ?, description = ?, steps_json = ?, enabled = ?, sort_order = ?, source = ?, updated_at = ? WHERE id = ?",
		p.Name, p.Description, steps, p.Enabled, p.SortOrder, src, updated.Unix(), p.ID); err != nil {
		return err
	}
	// oldName 为空说明这行是手工改库/历史脏数据：引用方里的空串表示「不处理」，
	// 不能当成同名绑定一起迁走，否则会把所有不处理管线的来源误绑到新名字。
	if oldName != "" && oldName != p.Name {
		for _, ref := range []struct {
			query string
			args  []any
		}{
			{"UPDATE source_pipelines SET pipeline = ?, updated_at = CURRENT_TIMESTAMP WHERE TRIM(pipeline, " + sqlTrimSpace + ") = ?", []any{p.Name, oldName}},
			{"UPDATE profiles SET pipeline = ?, updated_at = CURRENT_TIMESTAMP WHERE TRIM(pipeline, " + sqlTrimSpace + ") = ?", []any{p.Name, oldName}},
			{"UPDATE sub_tokens SET pipeline = ? WHERE TRIM(pipeline, " + sqlTrimSpace + ") = ?", []any{p.Name, oldName}},
			{"UPDATE config SET value = ?, updated_at = CURRENT_TIMESTAMP WHERE key = 'subscribe.pipeline' AND TRIM(value, " + sqlTrimSpace + ") = ?", []any{p.Name, oldName}},
		} {
			if _, err := tx.ExecContext(ctx, ref.query, ref.args...); err != nil {
				return fmt.Errorf("管线改名迁移引用: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.touchArtifacts(ctx)
	return nil
}

// DeletePipeline 按 id 删除管线；RowsAffected==0 返回 sql.ErrNoRows。
func (d *DB) DeletePipeline(ctx context.Context, id int64) error {
	res, err := d.db.ExecContext(ctx, "DELETE FROM pipelines WHERE id = ?", id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	d.touchArtifacts(ctx)
	return nil
}

// --- rule_providers（远程规则集）---

// ListRuleProviders 返回所有 rule providers，按 sort_order, name 排序。
func (d *DB) ListRuleProviders(ctx context.Context) ([]RuleProvider, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT id, name, raw_json, COALESCE(source, ''), enabled, sort_order, created_at, updated_at FROM rule_providers ORDER BY sort_order, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RuleProvider{}
	for rows.Next() {
		var rp RuleProvider
		if err := rows.Scan(&rp.ID, &rp.Name, &rp.RawJSON, &rp.Source, &rp.Enabled, &rp.SortOrder, &rp.CreatedAt, &rp.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rp)
	}
	return out, rows.Err()
}

// UpsertRuleProvider 按 (source, name) 幂等写入。
func (d *DB) UpsertRuleProvider(ctx context.Context, p RuleProvider) error {
	now := time.Now().UTC()
	// 查找已有行
	var id int64
	err := d.db.QueryRowContext(ctx,
		"SELECT id FROM rule_providers WHERE source = ? AND name = ?", p.Source, p.Name).
		Scan(&id)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	enabled := p.Enabled
	source := p.Source
	if source == "" {
		source = ""
	}
	if err == sql.ErrNoRows {
		if _, err = d.db.ExecContext(ctx,
			"INSERT INTO rule_providers (name, raw_json, source, enabled, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			p.Name, p.RawJSON, source, enabled, p.SortOrder, now, now); err != nil {
			return err
		}
		d.touchArtifacts(ctx)
		return nil
	}
	if _, err = d.db.ExecContext(ctx,
		"UPDATE rule_providers SET raw_json = ?, enabled = ?, sort_order = ?, updated_at = ? WHERE id = ?",
		p.RawJSON, enabled, p.SortOrder, now, id); err != nil {
		return err
	}
	d.touchArtifacts(ctx)
	return nil
}

// SetRuleProviderEnabled 按 id 更新规则集启用状态；行不存在返回 (false, nil)。
func (d *DB) SetRuleProviderEnabled(ctx context.Context, id int64, enabled bool) (bool, error) {
	now := time.Now().UTC()
	res, err := d.db.ExecContext(ctx,
		"UPDATE rule_providers SET enabled = ?, updated_at = ? WHERE id = ?",
		enabled, now, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	d.touchArtifacts(ctx)
	return true, nil
}

// GetSourcePipeline 读取来源级处理管线；没有记录时返回空串。
func (d *DB) GetSourcePipeline(ctx context.Context, sourceKey string) (string, error) {
	var pipeline string
	err := d.db.QueryRowContext(ctx,
		"SELECT pipeline FROM source_pipelines WHERE source_key = ?", sourceKey).Scan(&pipeline)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return pipeline, nil
}

// SetSourcePipeline 写入来源级处理管线；空串表示删除该来源的处理配置。
func (d *DB) SetSourcePipeline(ctx context.Context, sourceKey, pipeline string) error {
	pipeline = strings.TrimSpace(pipeline)
	if pipeline == "" {
		if _, err := d.db.ExecContext(ctx, "DELETE FROM source_pipelines WHERE source_key = ?", sourceKey); err != nil {
			return err
		}
		d.touchArtifacts(ctx)
		return nil
	}
	if _, err := d.db.ExecContext(ctx,
		"INSERT INTO source_pipelines (source_key, pipeline, updated_at) VALUES (?, ?, ?) "+
			"ON CONFLICT(source_key) DO UPDATE SET pipeline = excluded.pipeline, updated_at = excluded.updated_at",
		sourceKey, pipeline, time.Now()); err != nil {
		return err
	}
	d.touchArtifacts(ctx)
	return nil
}

// GetSourceCache 读取机场原文缓存；没有记录时 ok=false。
func (d *DB) GetSourceCache(ctx context.Context, url string) ([]byte, time.Time, bool, error) {
	var content []byte
	var fetchedAt int64
	err := d.db.QueryRowContext(ctx,
		"SELECT content, fetched_at FROM source_cache WHERE url = ?", url).Scan(&content, &fetchedAt)
	if err == sql.ErrNoRows {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return content, time.Unix(fetchedAt, 0), true, nil
}

// PutSourceCache 写入机场原文缓存并刷新拉取时间。
func (d *DB) PutSourceCache(ctx context.Context, url string, content []byte) error {
	_, err := d.db.ExecContext(ctx,
		"INSERT INTO source_cache (url, content, fetched_at) VALUES (?, ?, ?) "+
			"ON CONFLICT(url) DO UPDATE SET content = excluded.content, fetched_at = excluded.fetched_at",
		url, content, time.Now().Unix())
	return err
}

// DeleteSourceCache 删除指定 URL 的机场原文缓存。
func (d *DB) DeleteSourceCache(ctx context.Context, url string) error {
	_, err := d.db.ExecContext(ctx, "DELETE FROM source_cache WHERE url = ?", url)
	return err
}

// CountOrphanSourceCache 统计不再被任何机场引用的孤儿原文缓存条数。
func (d *DB) CountOrphanSourceCache(ctx context.Context) (int64, error) {
	var n int64
	err := d.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM source_cache WHERE url NOT IN (SELECT DISTINCT subscription_url FROM airports WHERE subscription_url <> '')").
		Scan(&n)
	return n, err
}

// PruneSourceCache 删除不再被任何机场引用的孤儿原文缓存，返回删除行数。
func (d *DB) PruneSourceCache(ctx context.Context) (int64, error) {
	res, err := d.db.ExecContext(ctx,
		"DELETE FROM source_cache WHERE url NOT IN (SELECT DISTINCT subscription_url FROM airports WHERE subscription_url <> '')")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
