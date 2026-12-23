// Package subforge 提供订阅管理的业务逻辑。
//
// 对标 sub-poly 的 D1 数据模型，用 SQLite 持久化订阅、规则、分组等。
//
// 订阅产物不在数据层生成：每次请求由 HTTP 层把这里读到的 DB 当前状态映射成
// internal/convert.Params，交给 convert.Engine.Run 实时渲染，配置永不落盘静态文件。
package subforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tktogether/subforge/internal/manifest"
	"github.com/tktogether/subforge/internal/store"
	"github.com/tktogether/subforge/internal/traffic"
)

// Manager 是订阅管理的业务入口。
type Manager struct {
	db      *store.DB
	dataDir string
	// ruleSourcesMu 串行化规则源相关写操作（清单、版本文件、当前版本指针）。
	// 锁顺序固定为 ruleSourcesMu → currentVersionsMu，避免死锁。
	// 产品按单实例部署，不保证多实例并发写同一数据目录。
	ruleSourcesMu sync.Mutex
	// outboundClientFor 按来源的出网选择返回 HTTP 客户端；控制台启动时注入。
	outboundClientFor func(ctx context.Context, outbound string) (*http.Client, error)
}

// manifestUpdateOptions 让规则源更新沿用当前默认出网节点与清单里按源指定的选择。
func (m *Manager) manifestUpdateOptions() []manifest.UpdateOption {
	opts := []manifest.UpdateOption{manifest.WithRetention(manifest.DefaultRetention)}
	if m.outboundClientFor != nil {
		opts = append(opts, manifest.WithClientFor(m.outboundClientFor))
	}
	return opts
}

// SetOutboundClientFor 注入出网客户端工厂（规则源等后台拉取使用）。
func (m *Manager) SetOutboundClientFor(f func(ctx context.Context, outbound string) (*http.Client, error)) {
	m.outboundClientFor = f
}

// defaultDataDirFromDSN 从 DSN 推导数据根目录；无法推导时返回 ""（表示落 cwd）。
func defaultDataDirFromDSN(dsn string) string {
	s := strings.TrimSpace(dsn)
	if s == "" || s == ":memory:" || strings.Contains(s, "?") {
		return ""
	}
	dir := filepath.Dir(s)
	if dir == "." || dir == "" {
		return ""
	}
	return dir
}

// NewManager 创建 Manager，打开（或创建）SQLite 数据库。
func NewManager(dsn string) (*Manager, error) {
	return NewManagerWithDataDir(dsn, defaultDataDirFromDSN(dsn))
}

// NewManagerWithDataDir 创建 Manager，打开（或创建）SQLite 数据库，并显式指定数据根目录。
// dataDir 为空表示「未指定，落 cwd」。
func NewManagerWithDataDir(dsn, dataDir string) (*Manager, error) {
	db, err := store.Open(dsn)
	if err != nil {
		return nil, err
	}
	return &Manager{db: db, dataDir: dataDir}, nil
}

// DataDir 返回数据根目录；空串表示未指定，落 cwd。
func (m *Manager) DataDir() string { return m.dataDir }

// Close 关闭数据库连接。
func (m *Manager) Close() error { return m.db.Close() }

// DB 返回底层 *store.DB。
func (m *Manager) DB() *store.DB { return m.db }

// --- Airport（订阅）管理 ---

// Airport 是一个订阅源。
//
// 行类型（含 JSON 标签）统一定义在 internal/store，这里用别名保持 subforge 的公开名字，
// 避免同一张表在两层各有一份结构体、字段各自漂移。
type Airport = store.Airport

// touchArtifacts 供产物相关表的写路径在主语句成功后调用（机场等表的写 SQL 落在
// Manager 直写，store 层够不着，这里透传 store 的 bump）。
//
// 失败被刻意吞掉（`_, _ =`）：漏一次 bump 最迟一个 TTL 内由惰性重建自愈，
// 绝不能让 bump 失败连累业务写入。
func (m *Manager) touchArtifacts(ctx context.Context) {
	_, _ = m.db.BumpArtifactVersion(ctx)
}

// ListAirports 返回所有订阅。
// remarks 列可为 NULL，用 COALESCE 兜底，避免扫描时报 "converting NULL to string"。
func (m *Manager) ListAirports(ctx context.Context) ([]Airport, error) {
	rows, err := m.db.Raw().QueryContext(ctx,
		"SELECT id, name, subscription_url, COALESCE(remarks, ''), enabled, sort_order, "+
			"upload, download, total, expire, node_count, traffic_at, COALESCE(traffic_err, ''), "+
			"COALESCE((SELECT pipeline FROM source_pipelines WHERE source_key = 'airport:' || airports.id), ''), "+
			"COALESCE(failure_policy, 'ignore'), COALESCE(outbound_node, ''), "+
			"created_at, updated_at FROM airports ORDER BY sort_order, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Airport{}
	for rows.Next() {
		var a Airport
		if err := rows.Scan(&a.ID, &a.Name, &a.SubscriptionURL, &a.Remarks, &a.Enabled, &a.SortOrder,
			&a.Upload, &a.Download, &a.Total, &a.Expire, &a.NodeCount, &a.TrafficAt, &a.TrafficErr, &a.Pipeline,
			&a.FailurePolicy, &a.OutboundNode, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAirport 返回单个订阅。
func (m *Manager) GetAirport(ctx context.Context, id int64) (*Airport, error) {
	var a Airport
	err := m.db.Raw().QueryRowContext(ctx,
		"SELECT id, name, subscription_url, COALESCE(remarks, ''), enabled, sort_order, "+
			"upload, download, total, expire, node_count, traffic_at, COALESCE(traffic_err, ''), "+
			"COALESCE((SELECT pipeline FROM source_pipelines WHERE source_key = 'airport:' || airports.id), ''), "+
			"COALESCE(failure_policy, 'ignore'), COALESCE(outbound_node, ''), "+
			"created_at, updated_at FROM airports WHERE id = ?", id).
		Scan(&a.ID, &a.Name, &a.SubscriptionURL, &a.Remarks, &a.Enabled, &a.SortOrder,
			&a.Upload, &a.Download, &a.Total, &a.Expire, &a.NodeCount, &a.TrafficAt, &a.TrafficErr, &a.Pipeline,
			&a.FailurePolicy, &a.OutboundNode, &a.CreatedAt, &a.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("订阅 %d 不存在", id)
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AddAirport 新增订阅。
func (m *Manager) AddAirport(ctx context.Context, name, subscriptionURL, remarks string, enabled bool) (*Airport, error) {
	res, err := m.db.Raw().ExecContext(ctx,
		"INSERT INTO airports (name, subscription_url, remarks, enabled, sort_order) VALUES (?, ?, ?, ?, ?)",
		name, subscriptionURL, remarks, enabled, time.Now().UnixNano())
	if err != nil {
		return nil, err
	}
	m.touchArtifacts(ctx)
	id, _ := res.LastInsertId()
	return m.GetAirport(ctx, id)
}

// UpdateAirport 更新订阅。
func (m *Manager) UpdateAirport(ctx context.Context, id int64, name, subscriptionURL, remarks string, enabled bool) (*Airport, error) {
	var oldURL string
	if prev, gerr := m.GetAirport(ctx, id); gerr == nil && prev != nil {
		oldURL = prev.SubscriptionURL
	}
	_, err := m.db.Raw().ExecContext(ctx,
		"UPDATE airports SET name = ?, subscription_url = ?, remarks = ?, enabled = ?, updated_at = ? WHERE id = ?",
		name, subscriptionURL, remarks, enabled, time.Now(), id)
	if err != nil {
		return nil, err
	}
	m.touchArtifacts(ctx)
	if oldURL != "" && oldURL != subscriptionURL {
		if _, perr := m.db.PruneSourceCache(ctx); perr != nil {
			log.Printf("[subforge] UpdateAirport 清理孤儿 source_cache 失败: %v", perr)
		}
	}
	return m.GetAirport(ctx, id)
}

// AirportPatch 描述机场的原子部分更新参数；nil 字段保持原值。
type AirportPatch struct {
	Name            *string
	SubscriptionURL *string
	Remarks         *string
	Enabled         *bool
	Pipeline        *string
	FailurePolicy   *string
	OutboundNode    *string
}

// PatchAirport 在单一事务内原子应用机场的所有部分更新字段，提交后仅触发一次产物失效。
func (m *Manager) PatchAirport(ctx context.Context, id int64, patch AirportPatch) (*Airport, error) {
	if patch.FailurePolicy != nil {
		p, err := NormalizeAirportFailurePolicy(*patch.FailurePolicy)
		if err != nil {
			return nil, err
		}
		patch.FailurePolicy = &p
	}
	if patch.OutboundNode != nil {
		v, err := NormalizeOutboundNode(*patch.OutboundNode)
		if err != nil {
			return nil, err
		}
		patch.OutboundNode = &v
	}

	tx, err := m.db.Raw().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		oldURL string
		cur    Airport
	)
	if err := tx.QueryRowContext(ctx,
		"SELECT id, name, subscription_url, COALESCE(remarks,''), enabled, failure_policy, outbound_node FROM airports WHERE id = ?",
		id).Scan(&cur.ID, &cur.Name, &cur.SubscriptionURL, &cur.Remarks, &cur.Enabled, &cur.FailurePolicy, &cur.OutboundNode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("订阅 %d 不存在", id)
		}
		return nil, err
	}
	oldURL = cur.SubscriptionURL
	newName := cur.Name
	newURL := cur.SubscriptionURL
	newRemarks := cur.Remarks
	newEnabled := cur.Enabled
	newPolicy := cur.FailurePolicy
	newOutbound := cur.OutboundNode
	now := time.Now()
	airportChanged := false
	mutated := false

	if patch.Name != nil {
		newName = *patch.Name
		airportChanged = true
	}
	if patch.SubscriptionURL != nil {
		newURL = *patch.SubscriptionURL
		airportChanged = true
	}
	if patch.Remarks != nil {
		newRemarks = *patch.Remarks
		airportChanged = true
	}
	if patch.Enabled != nil {
		newEnabled = *patch.Enabled
		airportChanged = true
	}
	if patch.FailurePolicy != nil {
		newPolicy = *patch.FailurePolicy
		airportChanged = true
	}
	if patch.OutboundNode != nil {
		newOutbound = *patch.OutboundNode
		airportChanged = true
	}
	if airportChanged {
		if _, err := tx.ExecContext(ctx,
			"UPDATE airports SET name = ?, subscription_url = ?, remarks = ?, enabled = ?, failure_policy = ?, outbound_node = ?, updated_at = ? WHERE id = ?",
			newName, newURL, newRemarks, newEnabled, newPolicy, newOutbound, now, id); err != nil {
			return nil, err
		}
		mutated = true
	}
	if patch.Pipeline != nil {
		pipe := strings.TrimSpace(*patch.Pipeline)
		sourceKey := AirportSourceKey(id)
		if pipe == "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM source_pipelines WHERE source_key = ?", sourceKey); err != nil {
				return nil, err
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO source_pipelines (source_key, pipeline, updated_at) VALUES (?, ?, ?) "+
					"ON CONFLICT(source_key) DO UPDATE SET pipeline = excluded.pipeline, updated_at = excluded.updated_at",
				sourceKey, pipe, now); err != nil {
				return nil, err
			}
		}
		mutated = true
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if mutated {
		m.touchArtifacts(ctx)
	}
	if oldURL != "" && oldURL != newURL {
		if _, perr := m.db.PruneSourceCache(ctx); perr != nil {
			log.Printf("[subforge] PatchAirport 清理孤儿 source_cache 失败: %v", perr)
		}
	}
	return m.GetAirport(ctx, id)
}

// AirportSourceKey 是机场在 source_pipelines 里的键。
func AirportSourceKey(id int64) string { return fmt.Sprintf("airport:%d", id) }

// 机场拉取失败时的订阅语义。
const (
	// AirportFailureIgnore 跳过失败来源，用其余来源照常生成订阅（现状行为）。
	AirportFailureIgnore = "ignore"
	// AirportFailureError 整份订阅返回错误，客户端保留上一版可用配置。
	AirportFailureError = "error"
)

// NormalizeAirportFailurePolicy 校验并归一化机场失败策略；空串等同 ignore。
func NormalizeAirportFailurePolicy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", AirportFailureIgnore:
		return AirportFailureIgnore, nil
	case AirportFailureError:
		return AirportFailureError, nil
	default:
		return "", fmt.Errorf("失败策略必须是 %s 或 %s", AirportFailureIgnore, AirportFailureError)
	}
}

// ErrSelfNodeLookupInternal 标记查询自建节点时的非「记录不存在」错误（如数据库故障）。
var ErrSelfNodeLookupInternal = errors.New("查询自建节点内部错误")

// NormalizeOutboundNode 校验来源出网节点：空=跟随默认，direct=强制直连，
// 数字=自建节点 ID。存在性由调用方按库校验。
func NormalizeOutboundNode(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == "direct" {
		return v, nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("出网节点必须是空、direct 或自建节点 ID")
	}
	return strconv.FormatInt(id, 10), nil
}

// SetAirportOutboundNode 设置机场拉取时使用的出网节点。
func (m *Manager) SetAirportOutboundNode(ctx context.Context, id int64, outbound string) error {
	v, err := NormalizeOutboundNode(outbound)
	if err != nil {
		return err
	}
	_, err = m.db.Raw().ExecContext(ctx,
		"UPDATE airports SET outbound_node = ?, updated_at = ? WHERE id = ?", v, time.Now(), id)
	if err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// SetAirportFailurePolicy 设置机场拉取失败时的订阅语义。
func (m *Manager) SetAirportFailurePolicy(ctx context.Context, id int64, policy string) error {
	p, err := NormalizeAirportFailurePolicy(policy)
	if err != nil {
		return err
	}
	_, err = m.db.Raw().ExecContext(ctx,
		"UPDATE airports SET failure_policy = ?, updated_at = ? WHERE id = ?", p, time.Now(), id)
	if err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// SetAirportPipeline 设置机场的来源级处理管线；空串表示不处理。
func (m *Manager) SetAirportPipeline(ctx context.Context, id int64, pipeline string) error {
	return m.db.SetSourcePipeline(ctx, AirportSourceKey(id), pipeline)
}

// GetSelfSourcePipeline 读取自建节点集合的处理管线。
func (m *Manager) GetSelfSourcePipeline(ctx context.Context) (string, error) {
	return m.db.GetSourcePipeline(ctx, "self")
}

// SetSelfSourcePipeline 设置自建节点集合的处理管线；空串表示不处理。
func (m *Manager) SetSelfSourcePipeline(ctx context.Context, pipeline string) error {
	return m.db.SetSourcePipeline(ctx, "self", pipeline)
}

// DeleteAirport 删除订阅。
//
// 版本 bump 由末尾的 SetSourcePipeline 承担（清空来源管线也是产物相关表写，
// store 层已接线）：删机场必清管线，整链恰好 bump 一次，不双 bump。
func (m *Manager) DeleteAirport(ctx context.Context, id int64) error {
	if _, err := m.db.Raw().ExecContext(ctx, "DELETE FROM airports WHERE id = ?", id); err != nil {
		return err
	}
	err := m.db.SetSourcePipeline(ctx, AirportSourceKey(id), "")
	if _, perr := m.db.PruneSourceCache(ctx); perr != nil {
		log.Printf("[subforge] DeleteAirport 清理孤儿 source_cache 失败: %v", perr)
	}
	return err
}

// UpdateAirportTraffic 回写一次流量采集结果。
//
// u != nil：覆盖 upload/download/total/expire/node_count/traffic_at，并清空 traffic_err；
// u == nil：只写 traffic_err（errMsg 为空即清空），**保留上一次成功采集的流量值**——
// 缓存命中（304）或上游临时故障时，不能让下游客户端看到的余额被清零。
func (m *Manager) UpdateAirportTraffic(ctx context.Context, id int64, u *traffic.Usage, nodeCount int, errMsg string) error {
	now := time.Now()
	if u != nil {
		_, err := m.db.Raw().ExecContext(ctx,
			"UPDATE airports SET upload = ?, download = ?, total = ?, expire = ?, "+
				"node_count = ?, traffic_at = ?, traffic_err = '', updated_at = ? WHERE id = ?",
			u.Upload, u.Download, u.Total, u.Expire, nodeCount, now.Unix(), now, id)
		return err
	}
	_, err := m.db.Raw().ExecContext(ctx,
		"UPDATE airports SET traffic_err = ?, updated_at = ? WHERE id = ?",
		errMsg, now, id)
	return err
}

// UpdateAirportNodeCount 只回写节点数并清空 traffic_err，不动流量值与 traffic_at。
//
// 存在的理由：有些机场根本不返回 subscription-userinfo，拉取本身却是成功的。
// 这种"成功但拿不到流量"既不该记成采集失败，也不该把节点数丢掉，而
// UpdateAirportTraffic 在 u == nil 时只写 traffic_err、写不了节点数。
// traffic_at 保持不变是刻意的——它表示"上次拿到流量余额的时刻"，这次没拿到。
func (m *Manager) UpdateAirportNodeCount(ctx context.Context, id int64, nodeCount int) error {
	now := time.Now()
	_, err := m.db.Raw().ExecContext(ctx,
		"UPDATE airports SET node_count = ?, traffic_err = '', updated_at = ? WHERE id = ?",
		nodeCount, now, id)
	return err
}

// --- SelfNode（自建节点）管理 ---

// SelfNode 是一个自建节点。行类型定义在 internal/store。
type SelfNode = store.SelfNode

// ListSelfNodes 返回所有自建节点。
func (m *Manager) ListSelfNodes(ctx context.Context) ([]SelfNode, error) {
	return m.db.ListSelfNodes(ctx)
}

// GetSelfNode 返回单个自建节点。
func (m *Manager) GetSelfNode(ctx context.Context, id int64) (*SelfNode, error) {
	return m.db.GetSelfNode(ctx, id)
}

// AddSelfNode 新增自建节点。sortOrder>0 用用户值，<=0 表示"未指定"（由 store 回退时间戳）。
func (m *Manager) AddSelfNode(ctx context.Context, link, name string, enabled bool, sortOrder int) (*SelfNode, error) {
	return m.db.AddSelfNode(ctx, link, name, enabled, sortOrder)
}

// UpdateSelfNode 更新自建节点。sortOrder>0 覆盖，<=0 保持原值。
func (m *Manager) UpdateSelfNode(ctx context.Context, id int64, link, name string, enabled bool, sortOrder int) error {
	return m.db.UpdateSelfNode(ctx, id, link, name, enabled, sortOrder)
}

// DeleteSelfNode 删除自建节点。
func (m *Manager) DeleteSelfNode(ctx context.Context, id int64) error {
	return m.db.DeleteSelfNode(ctx, id)
}

// --- ProxyGroup（代理分组）管理 ---

// ProxyGroup 是一个代理分组。行类型定义在 internal/store。
type ProxyGroup = store.ProxyGroup

// ListProxyGroups 返回所有代理分组（全量读，不区分来源；按来源过滤请用 ListProxyGroupsFiltered）。
// regex / url / interval / source 列可为 NULL，用 COALESCE 兜底。
func (m *Manager) ListProxyGroups(ctx context.Context) ([]ProxyGroup, error) {
	return m.db.ListProxyGroupsFiltered(ctx, SourceFilter{All: true})
}

// AddProxyGroup 新增代理分组。sortOrder>0 用用户值，<=0 表示"未指定"（由 store 回退时间戳）。
func (m *Manager) AddProxyGroup(ctx context.Context, name, typ, regex, url string, interval, sortOrder int) (*ProxyGroup, error) {
	return m.db.AddProxyGroup(ctx, name, typ, regex, url, interval, sortOrder)
}

// AddProxyGroupWithMembersAndIncludeSelf 新增分组并指定是否在订阅里追加自建节点。
func (m *Manager) AddProxyGroupWithMembersAndIncludeSelf(ctx context.Context, name, typ, regex, url string, interval, sortOrder int, source string, members []string, includeSelf bool) (*ProxyGroup, error) {
	g, err := m.db.AddProxyGroupWithMembersAndIncludeSelf(ctx, name, typ, regex, url, interval, sortOrder, source, members, includeSelf)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// AddProxyGroupWithMembersAndFlags 新增分组并指定自建/全部来源扩展。
func (m *Manager) AddProxyGroupWithMembersAndFlags(ctx context.Context, name, typ, regex, url string, interval, sortOrder int, source string, members []string, includeSelf, includeAllSources bool) (*ProxyGroup, error) {
	g, err := m.db.AddProxyGroupWithMembersAndFlags(ctx, name, typ, regex, url, interval, sortOrder, source, members, includeSelf, includeAllSources)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// SetProxyGroupMembers 保存分组的显式成员列表。
func (m *Manager) SetProxyGroupMembers(ctx context.Context, id int64, members []string) error {
	if err := m.db.SetProxyGroupMembers(ctx, id, members); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("代理分组 %d 不存在", id)
		}
		return err
	}
	return nil
}

// SetProxyGroupIncludeSelf 保存分组是否在订阅里追加自建节点。
func (m *Manager) SetProxyGroupIncludeSelf(ctx context.Context, id int64, includeSelf bool) error {
	if err := m.db.SetProxyGroupIncludeSelf(ctx, id, includeSelf); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("代理分组 %d 不存在", id)
		}
		return err
	}
	return nil
}

// SetProxyGroupIncludeAllSources 保存分组是否把方案里所有机场的节点并入。
func (m *Manager) SetProxyGroupIncludeAllSources(ctx context.Context, id int64, includeAll bool) error {
	if err := m.db.SetProxyGroupIncludeAllSources(ctx, id, includeAll); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("代理分组 %d 不存在", id)
		}
		return err
	}
	return nil
}

// DeleteProxyGroup 删除代理分组。
func (m *Manager) DeleteProxyGroup(ctx context.Context, id int64) error {
	if _, err := m.db.Raw().ExecContext(ctx, "DELETE FROM proxy_groups WHERE id = ?", id); err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// --- Rule（规则）管理 ---

// Rule 是一条分流规则。行类型定义在 internal/store。
type Rule = store.Rule

// ListRules 返回所有规则。
func (m *Manager) ListRules(ctx context.Context) ([]Rule, error) {
	return m.db.ListRulesFiltered(ctx, store.SourceFilter{All: true})
}

// AddRule 新增自定义规则（source 为空串，即「自定义」来源，不属于任何方案）。
func (m *Manager) AddRule(ctx context.Context, ruleType, ruleParam string, ruleConfig int64, resolveDNS, enabled bool) (*Rule, error) {
	return m.AddRuleWithSource(ctx, Rule{
		RuleType:   ruleType,
		RuleParam:  ruleParam,
		RuleConfig: ruleConfig,
		ResolveDNS: resolveDNS,
		Enabled:    enabled,
	})
}

// AddRuleWithSource 新增带来源的规则。
// source 为空串表示自定义规则（用户在「规则」页手工建的）；airport:<机场名> 等来源由
// 导入路径提供。SortOrder<=0 时由 store 回退时间戳。
func (m *Manager) AddRuleWithSource(ctx context.Context, rule Rule) (*Rule, error) {
	return m.db.AddRuleWithSource(ctx, rule)
}

// DeleteRule 删除规则。
func (m *Manager) DeleteRule(ctx context.Context, id int64) error {
	if _, err := m.db.Raw().ExecContext(ctx, "DELETE FROM rules WHERE id = ?", id); err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// --- SubToken（订阅令牌）管理 ---

// SubToken 是一个订阅令牌。行类型定义在 internal/store。
type SubToken = store.SubToken

// CreateSubToken 新增订阅令牌。
// target/pipeline/config/include/exclude 是令牌的订阅默认值，空串表示不定制
// （沿用现有回落链）。优先级：query 显式参数 > 令牌字段 > 原回落链。
func (m *Manager) CreateSubToken(ctx context.Context, token, name, target, pipeline, configName, include, exclude string) error {
	_, err := m.db.Raw().ExecContext(ctx,
		"INSERT INTO sub_tokens (token, name, target, pipeline, config, include, exclude, profile_id) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		token, name, target, pipeline, configName, include, exclude, 0)
	if err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// GetSubToken 返回订阅令牌。五个定制列用 COALESCE 兜底为空串，与 ListSubTokens 一致。
func (m *Manager) GetSubToken(ctx context.Context, token string) (*SubToken, error) {
	var t SubToken
	err := m.db.Raw().QueryRowContext(ctx,
		"SELECT token, COALESCE(name, ''), COALESCE(target, ''), COALESCE(pipeline, ''), "+
			"COALESCE(config, ''), COALESCE(include, ''), COALESCE(exclude, ''), profile_id, created_at "+
			"FROM sub_tokens WHERE token = ?", token).
		Scan(&t.Token, &t.Name, &t.Target, &t.Pipeline, &t.Config, &t.Include, &t.Exclude, &t.ProfileID, &t.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("令牌 %s 不存在", token)
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateSubToken 按 token 部分更新订阅令牌：只更新非 nil 字段，nil 字段保持原值；
// 非 nil 空串 = 清空该字段。token 不存在返回 sql.ErrNoRows。转发到 store 层。
func (m *Manager) UpdateSubToken(ctx context.Context, token string, u store.SubTokenUpdate) error {
	return m.db.UpdateSubToken(ctx, token, u)
}

// DeleteSubToken 删除订阅令牌（转发到 store 层，并级联删除该令牌的预生成产物）。
func (m *Manager) DeleteSubToken(ctx context.Context, token string) error {
	return m.db.DeleteSubToken(ctx, token)
}

// --- 分组 / 规则 / 令牌的单项读写（HTTP 层 GET/PUT 依赖，SQL 见 internal/store）---

// ListSubTokens 返回所有订阅令牌。
func (m *Manager) ListSubTokens(ctx context.Context) ([]SubToken, error) {
	return m.db.ListSubTokens(ctx)
}

// GetProxyGroup 返回单个代理分组。
func (m *Manager) GetProxyGroup(ctx context.Context, id int64) (*ProxyGroup, error) {
	g, err := m.db.GetProxyGroup(ctx, id)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("代理分组 %d 不存在", id)
	}
	if err != nil {
		return nil, err
	}
	return g, nil
}

// UpdateRuleFromSource 用规则源的新行覆盖自定义规则（含 raw/origin_key）。
func (m *Manager) UpdateRuleFromSource(ctx context.Context, id int64, ruleType, ruleParam string, ruleConfig int64, resolveDNS bool, raw, originKey string) error {
	if err := m.db.UpdateRuleFromSource(ctx, id, ruleType, ruleParam, ruleConfig, resolveDNS, raw, originKey); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("规则 %d 不存在或不是自定义规则", id)
		}
		return err
	}
	return nil
}

// UpdateProxyGroup 更新代理分组。sortOrder>0 覆盖，<=0 保持原值。
func (m *Manager) UpdateProxyGroup(ctx context.Context, id int64, name, gtype, regex, url string, interval, sortOrder int) error {
	if err := m.db.UpdateProxyGroup(ctx, id, name, gtype, regex, url, interval, sortOrder); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("代理分组 %d 不存在", id)
		}
		return err
	}
	return nil
}

// GetRule 返回单条规则。
func (m *Manager) GetRule(ctx context.Context, id int64) (*Rule, error) {
	r, err := m.db.GetRule(ctx, id)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("规则 %d 不存在", id)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateRule 更新单条规则。
func (m *Manager) UpdateRule(ctx context.Context, id int64, ruleType, ruleParam string, ruleConfig int64, resolveDNS, enabled bool) error {
	if err := m.db.UpdateRule(ctx, id, ruleType, ruleParam, ruleConfig, resolveDNS, enabled); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("规则 %d 不存在", id)
		}
		return err
	}
	return nil
}

// UpdateRuleFields 原子更新规则来源、核心字段与备注（nil = 保持原值）。
func (m *Manager) UpdateRuleFields(ctx context.Context, id int64, source *string, ruleType, ruleParam string, ruleConfig int64, resolveDNS, enabled bool, remark *string) error {
	return m.db.UpdateRuleFields(ctx, id, source, ruleType, ruleParam, ruleConfig, resolveDNS, enabled, remark)
}

// SetRuleRemark 更新单条规则的备注。
// 不存在时保留 sql.ErrNoRows，便于 HTTP 层映射为 404。
func (m *Manager) SetRuleRemark(ctx context.Context, id int64, remark string) error {
	return m.db.SetRuleRemark(ctx, id, remark)
}

// --- 订阅编译输入 ---

// SubscriptionInput 是一次订阅编译所需的 DB 当前状态快照。
//
// 它只是"编译输入"而不是产物：HTTP 层的 /subscribe 把 Airports 映射成
// convert.Params.URLs、Groups 映射成 render.Group、Rules 映射成规则行，
// 再交给 convert.Engine.Run 实时渲染。全程不落盘静态配置文件。
type SubscriptionInput struct {
	Airports []Airport    `json:"airports"`
	Groups   []ProxyGroup `json:"groups"`
	Rules    []Rule       `json:"rules"`
}

// GenerateSubscription 读取一次订阅编译所需的 DB 当前状态（仅启用中的订阅）。
//
// Deprecated: 订阅生成不再属于数据层。配置由 HTTP 层在每次 /subscribe 请求时，
// 用 internal/convert 的 Params + Engine.Run 按 DB 当前状态实时编译。
// 本方法因此不再返回 YAML 文本，改为返回结构化编译输入；仓库内已无调用方。
//
// 旧实现手写字符串拼 YAML，有三个真 bug（不要恢复）：
//  1. 每个节点只输出 name/type/server/port，其余协议字段全丢；
//  2. 代理组的 proxies 恒为 []，分组等于空组；
//  3. 规则行只有 TYPE,PARAM，缺第三列策略。
//
// 另外它用 p["port"].(int) 断言端口，而解析出来的端口是 float64，
// 断言失败直接 panic。该断言已彻底删除，本包不再有任何会 panic 的类型断言。
func (m *Manager) GenerateSubscription(ctx context.Context) (*SubscriptionInput, error) {
	airports, err := m.ListAirports(ctx)
	if err != nil {
		return nil, fmt.Errorf("加载订阅列表失败: %w", err)
	}
	enabled := []Airport{}
	for _, a := range airports {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	groups, err := m.ListProxyGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("加载代理分组失败: %w", err)
	}
	rules, err := m.ListRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("加载规则失败: %w", err)
	}
	return &SubscriptionInput{Airports: enabled, Groups: groups, Rules: rules}, nil
}

// getConfig 从 config 表读取配置值。
func (m *Manager) getConfig(ctx context.Context, key string) (string, error) {
	var val string
	err := m.db.Raw().QueryRowContext(ctx, "SELECT value FROM config WHERE key = ?", key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return val, err
}

// GetConfig 读取 config 表的单个键；不存在返回 ("", nil)。
func (m *Manager) GetConfig(ctx context.Context, key string) (string, error) {
	return m.getConfig(ctx, key)
}

// setConfig 写入配置值（设置写也是产物相关写路径：DNS、mixed-port 等都烤进产物正文）。
func (m *Manager) setConfig(ctx context.Context, key, value string) error {
	_, err := m.db.Raw().ExecContext(ctx,
		"INSERT INTO config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	if err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}

// deleteConfig 删除配置键（把设置项恢复默认）。
func (m *Manager) deleteConfig(ctx context.Context, key string) error {
	_, err := m.db.Raw().ExecContext(ctx, "DELETE FROM config WHERE key = ?", key)
	if err != nil {
		return err
	}
	m.touchArtifacts(ctx)
	return nil
}
