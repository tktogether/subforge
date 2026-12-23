// 订阅管理 HTTP 处理器：/api/airports, /api/groups, /api/rules, /api/tokens
// 以及 /subscribe?token=xxx 生成订阅。
package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/tktogether/subforge/internal/convert"
	"github.com/tktogether/subforge/internal/model"
	"github.com/tktogether/subforge/internal/parse"
	"github.com/tktogether/subforge/internal/render"
	"github.com/tktogether/subforge/internal/store"
	"github.com/tktogether/subforge/internal/subcfg"
	"github.com/tktogether/subforge/internal/subforge"
)

// SubscriptionManager 返回 Manager 实例。
// 由 Server 在启动时注入。
func (s *Server) SubscriptionManager() *subforge.Manager {
	return s.subManager
}

// writeAPIError 是订阅管理接口的统一错误出口：JSON {"error":"..."}。
//
// 前端 api() 助手对每个响应都调 res.json()，因此失败响应绝不能是纯文本——
// 否则前端拿不到错误原因，只会看到 JSON 解析异常。
//
// 文案治理集中在 writeError（D-22）：JSON 解码错误翻译成中文可读文案并把原始
// 报文放进 detail，500 统一成「服务端内部错误（请求 ID …）」。
func (s *Server) writeAPIError(w http.ResponseWriter, r *http.Request, status int, err error) {
	s.writeError(w, r, status, err)
}

// subManagerOr503 取订阅管理器；未启用时写出 503 JSON 并返回 ok=false。
func (s *Server) subManagerOr503(w http.ResponseWriter, r *http.Request) (*subforge.Manager, bool) {
	if s.subManager == nil {
		s.writeAPIError(w, r, http.StatusServiceUnavailable, errors.New("订阅管理未启用"))
		return nil, false
	}
	return s.subManager, true
}

// pathID 解析 {id} 路径参数；非法时写出 400 JSON 并返回 ok=false。
func (s *Server) pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeAPIError(w, r, http.StatusBadRequest, errors.New("无效的 ID"))
		return 0, false
	}
	return id, true
}

// decodeBody 解析 JSON 请求体；失败时写出 400 JSON 并返回 false。
// 解码错误（字段类型不对、不是合法 JSON）由 writeError 翻译成中文可读文案，
// 原始 Go 报文只放在 detail 里给排障用。
func (s *Server) decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		s.writeAPIError(w, r, http.StatusBadRequest, err)
		return false
	}
	return true
}

// --- 输入校验（D-05 / D-07 / D-08 / D-10 / D-11）---
//
// 这些校验只负责"能不能入库"，不负责业务语义：名字/链接非空、URL 必须是 http(s)、
// 分组类型与正则合法、自建节点链接能被解析引擎逐节点解析。校验失败一律 400 JSON，
// 由 s.writeAPIError 统一出口，前端 api() 助手才能拿到错误原因。

// validateAirport 校验机场输入：名称非空，订阅地址必须是 http(s) URL。
func validateAirport(name, subscriptionURL string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("名称不能为空")
	}
	return validateSubscriptionURL(subscriptionURL)
}

// validateSubscriptionURL 校验订阅地址：非空且 scheme 必须是 http/https 且带 host。
func validateSubscriptionURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("订阅地址不能为空")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("订阅地址必须以 http:// 或 https:// 开头")
	}
	return nil
}

// validGroupTypes 是分组 type 的合法集合（入库统一存小写）。
var validGroupTypes = map[string]bool{
	"select":       true,
	"url-test":     true,
	"fallback":     true,
	"load-balance": true,
}

// validateOutboundNode 校验来源出网节点取值：空=跟随默认，direct=直连，
// 数字必须是已存在的自建节点。
func validateOutboundNode(ctx context.Context, m *subforge.Manager, raw string) (string, error) {
	v, err := subforge.NormalizeOutboundNode(raw)
	if err != nil {
		return "", err
	}
	if v != "" && v != "direct" {
		id, _ := strconv.ParseInt(v, 10, 64)
		if _, err := m.GetSelfNode(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("自建节点 %d 不存在", id)
			}
			return "", fmt.Errorf("%w: 查询自建节点 %d: %v", subforge.ErrSelfNodeLookupInternal, id, err)
		}
	}
	return v, nil
}

// writeOutboundNodeError 把出网节点校验失败映射为 400；自建节点查询内部失败映射为 500。
func (s *Server) writeOutboundNodeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, subforge.ErrSelfNodeLookupInternal) {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	s.writeAPIError(w, r, http.StatusBadRequest, err)
}

// validateProxyGroup 校验分组输入，返回规范化后的 type（空 -> "select"，统一小写）。
func validateProxyGroup(name, typ, regex string, interval int) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("名称不能为空")
	}
	t := strings.ToLower(strings.TrimSpace(typ))
	if t == "" {
		t = "select"
	}
	if !validGroupTypes[t] {
		return "", errors.New("分组类型必须是 select/url-test/fallback/load-balance 之一")
	}
	if r := strings.TrimSpace(regex); r != "" {
		if _, err := regexp.Compile(r); err != nil {
			return "", fmt.Errorf("匹配正则不合法: %v", err)
		}
	}
	if interval < 0 {
		return "", errors.New("检测间隔不能为负数")
	}
	return t, nil
}

// validateRule 校验规则输入：类型与参数都非空。
func validateRule(ruleType, ruleParam string) error {
	if strings.TrimSpace(ruleType) == "" {
		return errors.New("类型不能为空")
	}
	if strings.TrimSpace(ruleParam) == "" {
		return errors.New("参数不能为空")
	}
	return nil
}

// validateRuleRemark 限制备注长度，避免界面/日志被超长文本放大。
func validateRuleRemark(remark string) error {
	if len([]rune(remark)) > 500 {
		return errors.New("备注不能超过 500 字")
	}
	return nil
}

// validateSelfNode 校验自建节点输入：链接非空，且链接能被解析引擎逐节点解析。
// 名称可留空——留空 = 输出链接自带的名字（applySelfNodeName 对空名原样返回
// 链接，客户端展示 fragment/ps 里的名字），因此名称不参与校验。
// 链接先经 parse.ConvertSubscription 转成节点列表，再逐个 parse.Validate——
// 任一节点解析失败都拒绝入库，避免"填错链接但节点静默不出现"。
func validateSelfNode(link string) error {
	if strings.TrimSpace(link) == "" {
		return errors.New("分享链接不能为空")
	}
	nodes, err := parse.ConvertSubscription([]byte(strings.TrimSpace(link)))
	if err != nil {
		return fmt.Errorf("分享链接格式不正确：%v", err)
	}
	for _, node := range nodes {
		if err := parse.Validate(node); err != nil {
			return fmt.Errorf("分享链接格式不正确：%v", err)
		}
	}
	return nil
}

// --- /api/airports ---

func (s *Server) handleAPIAirports(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		airports, err := m.ListAirports(r.Context())
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if airports == nil {
			airports = []subforge.Airport{}
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"airports": airports})
	case http.MethodPost:
		var req struct {
			Name            string `json:"name"`
			SubscriptionURL string `json:"subscription_url"`
			Remarks         string `json:"remarks"`
			Enabled         bool   `json:"enabled"`
			Pipeline        string `json:"pipeline"`
			FailurePolicy   string `json:"failure_policy"`
			OutboundNode    string `json:"outbound_node"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if err := validateAirport(req.Name, req.SubscriptionURL); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		policy, perr := subforge.NormalizeAirportFailurePolicy(req.FailurePolicy)
		if perr != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, perr)
			return
		}
		outbound, oerr := validateOutboundNode(r.Context(), m, req.OutboundNode)
		if oerr != nil {
			s.writeOutboundNodeError(w, r, oerr)
			return
		}
		a, err := m.AddAirport(r.Context(), req.Name, req.SubscriptionURL, req.Remarks, req.Enabled)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := m.SetAirportPipeline(r.Context(), a.ID, req.Pipeline); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := m.SetAirportFailurePolicy(r.Context(), a.ID, policy); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := m.SetAirportOutboundNode(r.Context(), a.ID, outbound); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if a, err = m.GetAirport(r.Context(), a.ID); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{"airport": a})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/POST"))
	}
}

func (s *Server) handleAPIAirport(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		a, err := m.GetAirport(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"airport": a})
	case http.MethodPut:
		var req struct {
			// 所有字段均为可选指针：省略 = 保持原值；显式传入时校验并覆盖。
			Name            *string `json:"name"`
			SubscriptionURL *string `json:"subscription_url"`
			Remarks         *string `json:"remarks"`
			Enabled         *bool   `json:"enabled"`
			Pipeline        *string `json:"pipeline"`
			// FailurePolicy 省略 = 保持原值；显式提供时校验后写入。
			FailurePolicy *string `json:"failure_policy"`
			// OutboundNode 省略 = 保持原值；显式提供时校验后写入。
			OutboundNode *string `json:"outbound_node"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		existing, err := m.GetAirport(r.Context(), id)
		if err != nil {
			// subforge.GetAirport 把 sql.ErrNoRows 翻成中文文案「订阅 N 不存在」，不再包 ErrNoRows；
			// 两种形式都按 404 返回，其余错误按 500 返回。
			if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "不存在") {
				s.writeAPIError(w, r, http.StatusNotFound, err)
				return
			}
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		name := existing.Name
		subURL := existing.SubscriptionURL
		if req.Name != nil {
			name = *req.Name
		}
		if req.SubscriptionURL != nil {
			subURL = *req.SubscriptionURL
		}
		if req.Name != nil || req.SubscriptionURL != nil {
			if err := validateAirport(name, subURL); err != nil {
				s.writeAPIError(w, r, http.StatusBadRequest, err)
				return
			}
		}
		var policyPtr *string
		if req.FailurePolicy != nil {
			p, perr := subforge.NormalizeAirportFailurePolicy(*req.FailurePolicy)
			if perr != nil {
				s.writeAPIError(w, r, http.StatusBadRequest, perr)
				return
			}
			policyPtr = &p
		}
		var outboundPtr *string
		if req.OutboundNode != nil {
			v, verr := validateOutboundNode(r.Context(), m, *req.OutboundNode)
			if verr != nil {
				s.writeOutboundNodeError(w, r, verr)
				return
			}
			outboundPtr = &v
		}
		a, err := m.PatchAirport(r.Context(), id, subforge.AirportPatch{
			Name:            req.Name,
			SubscriptionURL: req.SubscriptionURL,
			Remarks:         req.Remarks,
			Enabled:         req.Enabled,
			Pipeline:        req.Pipeline,
			FailurePolicy:   policyPtr,
			OutboundNode:    outboundPtr,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "不存在") {
				s.writeAPIError(w, r, http.StatusNotFound, err)
				return
			}
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.wakeArtifactRebuild()
		s.writeJSON(w, http.StatusOK, map[string]any{"airport": a})
	case http.MethodDelete:
		detached, derr := m.UnbindAirportRuleSource(r.Context(), id)
		if derr != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, derr)
			return
		}
		if err := m.DeleteAirport(r.Context(), id); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule_source": detached})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT/DELETE"))
	}
}

// --- /api/groups ---

// cleanMembers 去掉空白成员并去重，保持输入顺序。
func cleanMembers(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func (s *Server) handleAPIGroups(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// ?source=&source_prefix=1 可选过滤：不带参数 → 全部；带参数 → 只看该来源。
		filter, ok := s.parseSourceFilter(w, r)
		if !ok {
			return
		}
		groups, err := m.ListProxyGroupsFiltered(r.Context(), filter)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if groups == nil {
			groups = []subforge.ProxyGroup{}
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
	case http.MethodPost:
		var req struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Regex       string `json:"regex"`
			URL         string `json:"url"`
			Interval    int    `json:"interval"`
			SortOrder   int    `json:"sort_order"`
			Source      string `json:"source"`
			IncludeSelf bool   `json:"include_self"`
			// IncludeAllSources 把方案里所有机场的节点并入该组。
			IncludeAllSources bool `json:"include_all_sources"`
			// Members 是显式成员：自定义分组可填 DIRECT / REJECT 等内置出站或节点/子组名。
			// 与 Regex 的结果合并；机场导入的分组由导入流程维护。
			Members []string `json:"members"`
			// v2 起分组是全局库，只按来源分层；profile_id 已下线，出现即 400。
			ProfileID *int64 `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if req.ProfileID != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("分组不再归属订阅方案，请用 source 区分来源"))
			return
		}
		gtype, err := validateProxyGroup(req.Name, req.Type, req.Regex, req.Interval)
		if err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		g, err := m.AddProxyGroupWithMembersAndFlags(r.Context(), req.Name, gtype, req.Regex, req.URL, req.Interval, req.SortOrder, strings.TrimSpace(req.Source), cleanMembers(req.Members), req.IncludeSelf, req.IncludeAllSources)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{"group": g})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/POST"))
	}
}

func (s *Server) handleAPIGroup(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		g, err := m.GetProxyGroup(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"group": g})
	case http.MethodPut:
		var req struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Regex       string `json:"regex"`
			URL         string `json:"url"`
			Interval    int    `json:"interval"`
			SortOrder   int    `json:"sort_order"`
			IncludeSelf *bool  `json:"include_self"`
			// IncludeAllSources 省略时保持原值。
			IncludeAllSources *bool `json:"include_all_sources"`
			// Members 省略时保持原值；显式传入空数组表示清空附加成员。
			Members *[]string `json:"members"`
			// v2 起分组不再归属方案，profile_id 出现即 400。
			ProfileID *int64 `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if req.ProfileID != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("分组不再归属订阅方案，请用 source 区分来源"))
			return
		}
		gtype, err := validateProxyGroup(req.Name, req.Type, req.Regex, req.Interval)
		if err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		// subforge 层把「不存在」翻成中文文案后不再包 sql.ErrNoRows，只靠 errors.Is 判会漏成 500，
		// 所以先做一次存在性探测（同 handleAPIRule 的移方案分支）。
		if _, err := m.GetProxyGroup(r.Context(), id); err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, fmt.Errorf("代理分组 %d 不存在", id))
			return
		}
		if err := m.UpdateProxyGroup(r.Context(), id, req.Name, gtype, req.Regex, req.URL, req.Interval, req.SortOrder); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if req.IncludeSelf != nil {
			if err := m.SetProxyGroupIncludeSelf(r.Context(), id, *req.IncludeSelf); err != nil {
				s.writeAPIError(w, r, http.StatusInternalServerError, err)
				return
			}
		}
		if req.IncludeAllSources != nil {
			if err := m.SetProxyGroupIncludeAllSources(r.Context(), id, *req.IncludeAllSources); err != nil {
				s.writeAPIError(w, r, http.StatusInternalServerError, err)
				return
			}
		}
		if req.Members != nil {
			if err := m.SetProxyGroupMembers(r.Context(), id, cleanMembers(*req.Members)); err != nil {
				s.writeAPIError(w, r, http.StatusInternalServerError, err)
				return
			}
		}
		g, err := m.GetProxyGroup(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"group": g})
	case http.MethodDelete:
		if err := m.DeleteProxyGroup(r.Context(), id); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT/DELETE"))
	}
}

// --- /api/rules ---

// ruleView 是 GET /api/rules 的响应视图：在 store.Rule 基础上追加
// group_name（由 rule_config 经 ListProxyGroups 映射得到；映射不上或 rule_config=0 时为空字符串）。
type ruleView struct {
	ID         int64  `json:"id"`
	RuleType   string `json:"rule_type"`
	RuleParam  string `json:"rule_param"`
	RuleConfig int64  `json:"rule_config"`
	ResolveDNS bool   `json:"resolve_dns"`
	Enabled    bool   `json:"enabled"`
	SortOrder  int    `json:"sort_order"`
	Source     string `json:"source"`
	Remark     string `json:"remark"`
	GroupName  string `json:"group_name"`
	// raw/origin_key 体积大且只有少数编辑场景需要，默认不返回。
	Raw       string `json:"raw,omitempty"`
	OriginKey string `json:"origin_key,omitempty"`
}

// parseSourceFilter 解析 GET /api/rules、/api/groups 的来源过滤参数：
//   - 不带 source：SourceFilter{All:true}（= 全部，保持 v1「无参数返回全部」的行为）
//   - ?source=xxx：精确匹配；再给 ?source_prefix=1 时按前缀匹配
func (s *Server) parseSourceFilter(w http.ResponseWriter, r *http.Request) (subforge.SourceFilter, bool) {
	q := r.URL.Query()
	if !q.Has("source") {
		return subforge.SourceFilter{All: true}, true
	}
	source := q.Get("source")
	prefix := false
	if raw := strings.TrimSpace(q.Get("source_prefix")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("source_prefix 需要布尔值"))
			return subforge.SourceFilter{}, false
		}
		prefix = v
	}
	if prefix && strings.TrimSpace(source) == "" {
		s.writeAPIError(w, r, http.StatusBadRequest, errors.New("source_prefix 需要非空 source"))
		return subforge.SourceFilter{}, false
	}
	return subforge.SourceFilter{Source: source, Prefix: prefix}, true
}

// isDuplicateRuleSourceError 判断错误是否来自「改来源撞上同来源同去重键」的唯一冲突。
// store 层用固定文案表达该冲突（不 %w 包装 SQLite 原始错误），因此按文案判断。
func isDuplicateRuleSourceError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "目标来源里已存在同来源同去重键的规则")
}

func (s *Server) handleAPIRules(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// ?source=&source_prefix=1 可选过滤：不带参数 → 全部；带参数 → 只看该来源。
		filter, ok := s.parseSourceFilter(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		limit := 0
		offset := 0
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			v, perr := strconv.Atoi(raw)
			if perr != nil || v <= 0 || v > 500 {
				s.writeAPIError(w, r, http.StatusBadRequest, fmt.Errorf("limit 需要 1-500 的整数"))
				return
			}
			limit = v
		}
		if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
			v, perr := strconv.Atoi(raw)
			if perr != nil || v < 0 {
				s.writeAPIError(w, r, http.StatusBadRequest, fmt.Errorf("offset 需要非负整数"))
				return
			}
			offset = v
		}
		var enabledFilter *bool
		if raw, exists := q["enabled"]; exists && strings.TrimSpace(raw[0]) != "" {
			v, perr := strconv.ParseBool(strings.TrimSpace(raw[0]))
			if perr != nil {
				s.writeAPIError(w, r, http.StatusBadRequest, fmt.Errorf("enabled 需要布尔值"))
				return
			}
			enabledFilter = &v
		}
		includeRaw := isTruthyQuery(q.Get("include_raw"))
		search := strings.ToLower(strings.TrimSpace(q.Get("q")))
		rules, err := m.ListRulesFiltered(r.Context(), filter)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		// 分组名映射：一次查询，循环里只查 map。
		groupNameByID := map[int64]string{}
		if groups, gerr := m.ListProxyGroups(r.Context()); gerr == nil {
			for _, g := range groups {
				groupNameByID[g.ID] = g.Name
			}
		}
		views := make([]ruleView, 0, len(rules))
		for _, ru := range rules {
			if enabledFilter != nil && ru.Enabled != *enabledFilter {
				continue
			}
			groupName := groupNameByID[ru.RuleConfig]
			if search != "" {
				haystack := strings.ToLower(strings.Join([]string{ru.RuleType, ru.RuleParam, ru.Source, ru.Remark, groupName}, " "))
				if !strings.Contains(haystack, search) {
					continue
				}
			}
			v := ruleView{
				ID: ru.ID, RuleType: ru.RuleType, RuleParam: ru.RuleParam,
				RuleConfig: ru.RuleConfig, ResolveDNS: ru.ResolveDNS,
				Enabled: ru.Enabled, SortOrder: ru.SortOrder, Source: ru.Source,
				Remark: ru.Remark, GroupName: groupName,
			}
			if includeRaw {
				v.Raw = ru.Raw
				v.OriginKey = ru.OriginKey
			}
			views = append(views, v)
		}
		total := len(views)
		if limit > 0 {
			if offset > total {
				offset = total
			}
			end := offset + limit
			if end > total {
				end = total
			}
			views = views[offset:end]
		}
		s.writeJSON(w, http.StatusOK, map[string]any{
			"rules": views, "total": total, "limit": limit, "offset": offset,
		})
	case http.MethodPost:
		var req struct {
			RuleType   string `json:"rule_type"`
			RuleParam  string `json:"rule_param"`
			RuleConfig int64  `json:"rule_config"`
			ResolveDNS bool   `json:"resolve_dns"`
			Enabled    bool   `json:"enabled"`
			Source     string `json:"source"`
			Remark     string `json:"remark"`
			// v2 起规则只按来源分层；profile_id 已下线，出现即 400。
			ProfileID *int64 `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if req.ProfileID != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("规则不再归属订阅方案，请用 source 区分来源"))
			return
		}
		if err := validateRule(req.RuleType, req.RuleParam); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		remark := strings.TrimSpace(req.Remark)
		if err := validateRuleRemark(remark); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		rule, err := m.AddRuleWithSource(r.Context(), subforge.Rule{
			RuleType:   req.RuleType,
			RuleParam:  req.RuleParam,
			RuleConfig: req.RuleConfig,
			ResolveDNS: req.ResolveDNS,
			Enabled:    req.Enabled,
			Source:     strings.TrimSpace(req.Source),
			Remark:     remark,
		})
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{"rule": rule})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/POST"))
	}
}

func (s *Server) handleAPIRule(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rule, err := m.GetRule(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"rule": rule})
	case http.MethodPut:
		var req struct {
			RuleType   string `json:"rule_type"`
			RuleParam  string `json:"rule_param"`
			RuleConfig int64  `json:"rule_config"`
			ResolveDNS bool   `json:"resolve_dns"`
			Enabled    bool   `json:"enabled"`
			// Source 非 nil = 改来源（空串=改为自定义）；nil = 不动来源。
			Source *string `json:"source"`
			// Remark 非 nil = 改备注；nil = 保持原值。
			Remark *string `json:"remark"`
			// v2 起规则只按来源分层；profile_id 已下线，出现即 400。
			ProfileID *int64 `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if req.ProfileID != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("规则不再归属订阅方案，请用 source 区分来源"))
			return
		}
		if err := validateRule(req.RuleType, req.RuleParam); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		var remark *string
		if req.Remark != nil {
			v := strings.TrimSpace(*req.Remark)
			if err := validateRuleRemark(v); err != nil {
				s.writeAPIError(w, r, http.StatusBadRequest, err)
				return
			}
			remark = &v
		}
		var source *string
		if req.Source != nil {
			v := strings.TrimSpace(*req.Source)
			source = &v
		}
		// 来源、核心字段与备注用一条 UPDATE 原子写入，避免部分更新与并发快照问题。
		if err := m.UpdateRuleFields(r.Context(), id, source, req.RuleType, req.RuleParam, req.RuleConfig, req.ResolveDNS, req.Enabled, remark); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				s.writeAPIError(w, r, http.StatusNotFound, fmt.Errorf("规则 %d 不存在", id))
				return
			}
			if isDuplicateRuleSourceError(err) {
				s.writeAPIError(w, r, http.StatusConflict, err)
				return
			}
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		rule, err := m.GetRule(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"rule": rule})
	case http.MethodDelete:
		if err := m.DeleteRule(r.Context(), id); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT/DELETE"))
	}
}

// --- /api/tokens ---

func (s *Server) handleAPITokens(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		tokens, err := m.ListSubTokens(r.Context())
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if tokens == nil {
			tokens = []subforge.SubToken{}
		}
		// profile_name 不落库，由 profiles 映射统一回填（未绑定方案时省略）。
		names, err := profileNameByID(r.Context(), m)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		for i := range tokens {
			tokens[i].ProfileName = names[tokens[i].ProfileID]
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
	case http.MethodPost:
		var req struct {
			Token     string `json:"token"`
			Name      string `json:"name"`
			Target    string `json:"target"`
			Pipeline  string `json:"pipeline"`
			Config    string `json:"config"`
			Include   string `json:"include"`
			Exclude   string `json:"exclude"`
			ProfileID int64  `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		// 留空即由服务端生成：16 字节 crypto/rand → 32 位 hex。
		if strings.TrimSpace(req.Token) == "" {
			buf := make([]byte, 16)
			if _, err := rand.Read(buf); err != nil {
				s.writeAPIError(w, r, http.StatusInternalServerError, err)
				return
			}
			req.Token = hex.EncodeToString(buf)
		}
		// profile_id > 0 必须先确认方案存在，避免令牌指向空方案。
		if !s.profileExists(w, r, m, req.ProfileID) {
			return
		}
		if err := m.CreateSubTokenWithProfile(r.Context(), req.Token, req.Name,
			req.Target, req.Pipeline, req.Config, req.Include, req.Exclude, req.ProfileID); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		t, err := m.GetSubToken(r.Context(), req.Token)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := s.fillTokenProfileName(r.Context(), m, t); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{"token": t})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/POST"))
	}
}

func (s *Server) handleAPIToken(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	token := r.PathValue("token")
	switch r.Method {
	case http.MethodGet:
		t, err := m.GetSubToken(r.Context(), token)
		if err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, errors.New("令牌不存在"))
			return
		}
		if err := s.fillTokenProfileName(r.Context(), m, t); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"token": t})
	case http.MethodPut:
		// 部分更新：JSON 里省略的字段指针为 nil → 不动该列；
		// 显式提供（含空串）→ 写入该值，空串即清空。
		// 全部用 *string 才能区分「未提供」与「清空」。
		var req struct {
			Name     *string `json:"name"`
			Target   *string `json:"target"`
			Pipeline *string `json:"pipeline"`
			Config   *string `json:"config"`
			Include  *string `json:"include"`
			Exclude  *string `json:"exclude"`
			// ProfileID 非 nil = 改绑方案（0 = 解绑，合法）；nil = 不动归属。
			ProfileID *int64 `json:"profile_id"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		// profile_id > 0 必须先确认方案存在；0 是解绑，不校验。
		if req.ProfileID != nil && !s.profileExists(w, r, m, *req.ProfileID) {
			return
		}
		upd := store.SubTokenUpdate{
			Name:      req.Name,
			Target:    req.Target,
			Pipeline:  req.Pipeline,
			Config:    req.Config,
			Include:   req.Include,
			Exclude:   req.Exclude,
			ProfileID: req.ProfileID,
		}
		if err := m.UpdateSubToken(r.Context(), token, upd); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				s.writeAPIError(w, r, http.StatusNotFound, errors.New("令牌不存在"))
				return
			}
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		t, err := m.GetSubToken(r.Context(), token)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := s.fillTokenProfileName(r.Context(), m, t); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"token": t})
	case http.MethodDelete:
		if err := m.DeleteSubToken(r.Context(), token); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT/DELETE"))
	}
}

// --- /subscribe?token=xxx ---

// subBuild 是订阅构建前段（buildSubscription）的产物：实时拉取与产物预生成
// 共用同一构建逻辑，防止两处漂移。
type subBuild struct {
	// Name 订阅展示名（subscriptionDisplayName：令牌名 > 方案名 > 服务名），
	// 会写进产物注释头与 profile-title / Content-Disposition 响应头。
	Name string
	// DefaultCombo 报告本次 query 是否完全未定制 target/pipeline/config/include/
	// exclude 五个参数（空串/未出现都算空，按 TrimSpace / splitListQuery 语义判定）。
	// 仅作标记供产物预生成路径判断，不影响本次响应。
	DefaultCombo bool
	// TargetFromUA 报告 target 是否来自 UA 推断。
	// UA 推断出目标时本次请求绕过惰性回填：产物按令牌/方案/模板链构建，
	// 不能确定与客户端实际请求的格式一致，覆盖它会让另一个客户端拿到错格式。
	TargetFromUA bool
	// Params 组装完成的转换参数，直接交给引擎执行。
	Params convert.Params
	// UsedAirports 本次参与构建的机场（已按启用与方案过滤），供失败策略与流量头使用。
	UsedAirports []subforge.Airport
}

// buildSubscription 完成 /subscribe 的构建前段：令牌查找、方案校验、五个定制参数
// 归并、来源（含自建节点临时文件）/分组/规则/规则源收集与 convert.Params 组装。
// 从 handleSubscribe 整体抽取而来（纯重构，行为逐字节等价）。
// 调用方必须保证 s.subManager 非 nil（现有的 handleSubscribe 已由 subManagerOr503
// 拦截；未来的产物重建任务将是新调用方，同样要先确认已启用订阅管理）。
//
// status==0 表示成功；非 0 时 err 非空，状态码与错误文案沿用原 writeAPIError
// 各分支，由调用方写出。cleanup 关闭自建节点临时目录：临时文件必须活到引擎
// 跑完（engine.Run 读取 File 来源）为止，因此调用方必须 defer cleanup，而不是
// 在 buildSubscription 返回时立刻清理。cleanup 恒非 nil（无临时目录时空操作），
// 调用方可以无条件 defer。
func (s *Server) buildSubscription(ctx context.Context, token, userAgent string, query url.Values) (b *subBuild, cleanup func(), status int, err error) {
	m := s.subManager
	// 无自建节点时没有东西要清理；真正创建了临时目录后才替换成清理闭包。
	cleanup = func() {}

	subTok, err := m.GetSubToken(ctx, token)
	if err != nil {
		// 不回显令牌值：订阅令牌本身就是凭据，错误文案与日志都不该二次扩散。
		return nil, cleanup, http.StatusNotFound, errors.New("订阅令牌不存在")
	}

	// 令牌绑定的方案：停用 → 400，不存在 → 404；命中后模板/管线/规则/分组都按方案取数。
	profileID := subTok.ProfileID
	var profile *subforge.Profile
	if profileID > 0 {
		p, perr := m.GetProfile(ctx, profileID)
		if perr != nil {
			return nil, cleanup, http.StatusNotFound, fmt.Errorf("令牌绑定的订阅方案 %d 不存在", profileID)
		}
		if !p.Enabled {
			return nil, cleanup, http.StatusBadRequest, fmt.Errorf("订阅方案 “%s” 已停用", p.Name)
		}
		profile = p
	}

	// 订阅自己的名字：令牌名优先，其次方案名，最后服务名。
	// 同时写进产物注释头与 HTTP 响应头，客户端下拉列表才能显示可辨识的名称。
	planName := ""
	if profile != nil {
		planName = profile.Name
	}
	subscriptionName := subscriptionDisplayName(subTok.Name, planName, s.cfg.Name)

	// DefaultCombo：query 的 target/pipeline/config/include/exclude 五个参数全部为空
	// （空串/未出现都算空，判定语义与下方归并一致：TrimSpace / splitListQuery）。
	defaultCombo := strings.TrimSpace(query.Get("target")) == "" &&
		strings.TrimSpace(query.Get("pipeline")) == "" &&
		strings.TrimSpace(query.Get("config")) == "" &&
		len(splitListQuery(query.Get("include"))) == 0 &&
		len(splitListQuery(query.Get("exclude"))) == 0

	// target 的取值优先级（最大客户端兼容口径）：
	//   1. query 显式 target（最高，绝不覆盖）
	//   2. 令牌/方案的**非默认** target（管理员刻意指定，如 sing-box/surge/v2rayn）
	//   3. UA 推断（仅当未配置 target，或配置的是默认 clash.meta）
	//   4. 令牌/方案显式写的 clash.meta（UA 未命中时回退）
	//   5. 默认 clash.meta
	// 令牌/方案里的 clash.meta 通常只是 UI 的“默认”值；若把它当成硬指定，
	// v2rayNG 这类同一令牌下使用分享链接订阅的客户端就永远拿不到 v2rayn。
	// 非默认 target 仍视为管理员刻意指定，UA 不覆盖。
	target := strings.TrimSpace(query.Get("target"))
	targetFromUA := false
	if target == "" {
		configured := strings.TrimSpace(subTok.Target)
		// 令牌写的是默认值的各种别名（clash/mihomo/yaml/clashmeta/clashr）时，
		// 视同未指定，继续下探方案的非默认 target；令牌写了非默认 target 才停。
		if configured != "" && isDefaultArtifactTarget(configured) && profile != nil {
			if pt := strings.TrimSpace(profile.Target); pt != "" && !isDefaultArtifactTarget(pt) {
				configured = pt
			}
		}
		if configured == "" && profile != nil {
			configured = strings.TrimSpace(profile.Target)
		}
		if configured != "" && !isDefaultArtifactTarget(configured) {
			target = configured
		} else if uaTarget, matched := guessTargetWithMatch(userAgent); matched {
			targetFromUA = true
			if s.supportsTarget(uaTarget) {
				target = uaTarget
			} else {
				// 识别出客户端但没有专属渲染器（Stash、mihomo-party 等）：
				// 通用 Clash 配置是兼容面最广的回落，也避免被模板 target
				// （可能是 v2rayn/sing-box）带偏。
				target = defaultTarget
			}
		} else if configured != "" {
			target = configured
		}
	}
	targetSpecified := target != ""
	if target == "" {
		target = "clash.meta"
	}

	// pipeline：显式 query 优先；其次令牌字段；都为空时回落到 config 表的 subscribe.pipeline。
	pipeline := strings.TrimSpace(query.Get("pipeline"))
	if pipeline == "" {
		pipeline = strings.TrimSpace(subTok.Pipeline)
	}
	// 令牌未定制时用方案的默认管线（方案层介于令牌与全局配置之间）。
	if pipeline == "" && profile != nil {
		pipeline = strings.TrimSpace(profile.Pipeline)
	}
	if pipeline == "" {
		if v, err := m.GetConfig(ctx, "subscribe.pipeline"); err == nil {
			pipeline = strings.TrimSpace(v)
		}
	}
	configName := strings.TrimSpace(query.Get("config"))
	if configName == "" {
		configName = strings.TrimSpace(subTok.Config)
	}
	// 令牌未定制模板时用方案的默认模板；仍为空且绑定了方案时再查全局配置表。
	if configName == "" && profile != nil {
		configName = strings.TrimSpace(profile.Config)
		if configName == "" {
			if v, cerr := m.GetConfig(ctx, "subscribe.config"); cerr == nil {
				configName = strings.TrimSpace(v)
			}
		}
	}
	includeList := splitListQuery(query.Get("include"))
	if len(includeList) == 0 {
		includeList = splitListQuery(subTok.Include)
	}
	if len(includeList) == 0 && profile != nil {
		includeList = splitListQuery(profile.Include)
	}
	excludeList := splitListQuery(query.Get("exclude"))
	if len(excludeList) == 0 {
		excludeList = splitListQuery(subTok.Exclude)
	}
	if len(excludeList) == 0 && profile != nil {
		excludeList = splitListQuery(profile.Exclude)
	}

	// 1. 启用的订阅源（ListAirports 已按 sort_order, id 排序）。
	airports, err := m.ListAirports(ctx)
	if err != nil {
		return nil, cleanup, http.StatusInternalServerError, err
	}
	// 方案可限制来源：nil = 全部启用来源；空数组 = 该类来源一个都不用。
	airportFilter := idFilter(profile, func(p *subforge.Profile) []int64 { return p.AirportIDs })
	selfFilter := idFilter(profile, func(p *subforge.Profile) []int64 { return p.SelfNodeIDs })

	var sources []convert.Source
	usedAirports := make([]subforge.Airport, 0, len(airports))
	for _, a := range airports {
		if airportFilter != nil && !airportFilter[a.ID] {
			continue
		}
		if a.Enabled && strings.TrimSpace(a.SubscriptionURL) != "" {
			sources = append(sources, convert.Source{
				Name:     a.Name,
				Key:      subforge.AirportSourceKey(a.ID),
				Outbound: a.OutboundNode,
				URLs:     []string{a.SubscriptionURL},
				Pipeline: a.Pipeline,
			})
			usedAirports = append(usedAirports, a)
		}
	}

	// 自建节点：每个启用的节点链接写入临时文件，作为 File 来源传给引擎。
	var selfNodeFiles []string
	selfNodes, err := m.ListSelfNodes(ctx)
	if err != nil {
		return nil, cleanup, http.StatusInternalServerError, err
	}
	if len(selfNodes) > 0 {
		tmpDir, terr := os.MkdirTemp("", "subforge-self-*")
		if terr != nil {
			return nil, cleanup, http.StatusInternalServerError, terr
		}
		cleanup = func() { os.RemoveAll(tmpDir) }
		for _, n := range selfNodes {
			if selfFilter != nil && !selfFilter[n.ID] {
				continue
			}
			if !n.Enabled || strings.TrimSpace(n.Link) == "" {
				continue
			}
			fp := filepath.Join(tmpDir, fmt.Sprintf("self-%d.txt", n.ID))
			if err := os.WriteFile(fp, []byte(applySelfNodeName(n.Link, n.Name)), 0o600); err != nil {
				return nil, cleanup, http.StatusInternalServerError, err
			}
			selfNodeFiles = append(selfNodeFiles, fp)
		}
	}

	if len(selfNodeFiles) > 0 {
		selfPipeline, perr := m.GetSelfSourcePipeline(ctx)
		if perr != nil {
			return nil, cleanup, http.StatusInternalServerError, perr
		}
		sources = append(sources, convert.Source{Name: "自建节点", Key: "self", Files: selfNodeFiles, Pipeline: selfPipeline})
	}
	if len(sources) == 0 {
		return nil, cleanup, http.StatusBadRequest, errors.New("没有启用的订阅或自建节点")
	}

	// 2. 代理分组：regex 非空时作为成员模式交给引擎按节点名展开。
	//    v2 起按方案的 group_layers 顺序合并（同名先到者胜），模板分组由引擎在 DB 分组
	//    之后追加（DB 优先，修 D-36）；未绑定方案时用默认三层。
	groupLayers, ruleLayers := subscribeLayers(profile)
	groups, err := m.ListProxyGroupsByLayers(ctx, groupLayers)
	if err != nil {
		return nil, cleanup, http.StatusInternalServerError, err
	}
	groupName := make(map[int64]string, len(groups))
	renderGroups := make([]render.Group, 0, len(groups))
	for _, g := range groups {
		groupName[g.ID] = g.Name
		rg := render.Group{
			Name:              g.Name,
			Type:              g.Type,
			Test:              g.URL,
			Options:           render.UrlTestOptions{Interval: g.Interval},
			IncludeSelf:       g.IncludeSelf,
			IncludeAllSources: g.IncludeAllSources,
			Source:            g.Source,
		}
		// 自定义分组：正则与显式成员合并，附加成员可补 DIRECT / REJECT 等内置出站。
		// 机场自带分组仍按导入的成员原样渲染（成员优先于正则）。
		if g.Source == "" {
			if re := strings.TrimSpace(g.Regex); re != "" {
				rg.Proxies = append(rg.Proxies, re)
			}
			rg.Proxies = append(rg.Proxies, g.Members...)
		} else if len(g.Members) > 0 {
			rg.Proxies = append([]string{}, g.Members...)
		} else if re := strings.TrimSpace(g.Regex); re != "" {
			rg.Proxies = []string{re}
		}
		renderGroups = append(renderGroups, rg)
	}

	// 3. 规则：rule_config 指向的 group id → 策略名，0 或找不到 → DIRECT。
	//    v2 起按方案的 rule_layers 顺序拼接（只取已启用；模板规则由引擎在 DB 规则后展开）。
	rules, err := m.ListRulesByLayers(ctx, ruleLayers)
	if err != nil {
		return nil, cleanup, http.StatusInternalServerError, err
	}
	renderRules := make([]string, 0, len(rules))
	for _, ru := range rules {
		if !ru.Enabled {
			continue
		}
		policy := "DIRECT"
		if ru.RuleConfig > 0 {
			if name, found := groupName[ru.RuleConfig]; found && strings.TrimSpace(name) != "" {
				policy = name
			}
		} else if raw := strings.TrimSpace(ru.Raw); raw != "" {
			// 导入的规则如果目标分组当时还不存在，rule_config 是 0，但 raw 里保留着
			// 规则原文——原目标名不能在这里丢掉：渲染阶段会按名称把它映射到实际
			// 存在的分组（内部点名的机场分组常与模板分组叫法不同，见
			// internal/render/ruletarget.go）。直接写 DIRECT 会把规则悄悄改成直连。
			renderRules = append(renderRules, raw)
			continue
		}
		line := strings.Join([]string{ru.RuleType, ru.RuleParam, policy}, ",")
		if ru.ResolveDNS {
			line += ",no-resolve"
		}
		renderRules = append(renderRules, line)
	}

	// 规则源产物：按方案的 rule_sources 顺序读各源的「当前版本」产物并内联进订阅。
	// 注入成功（>0 条）时替换模板规则：模板规则里的 MATCH 会排在注入规则之前，
	// 不替换的话产物规则永远命中不到。注入 0 条（源缺失/无产物/格式不支持）时
	// 保留模板规则，warning 只是可见提示，不阻断订阅。
	var sourceRules, sourceWarns []string
	var ruleSourceMetas []subcfg.RuleSourceMeta
	if profile != nil && len(profile.RuleSources) > 0 {
		sourceRules, ruleSourceMetas, sourceWarns = m.RuleSourceRulesWithMeta(ctx, profile.RuleSources)
		if len(sourceRules) > 0 {
			renderRules = append(renderRules, sourceRules...)
			sourceWarns = append(sourceWarns, fmt.Sprintf("已用规则源产物替换模板规则：注入 %d 条", len(sourceRules)))
		}
	}

	// 规则源产物里的 rule-providers：绑定源 + 已启用的自定义 provider 一起渲染，
	// 否则 RULE-SET 规则找不到规则集。同名 provider 先出现的源优先。
	var ruleProviders []model.RuleProvider
	if profile != nil && len(profile.RuleSources) > 0 {
		rp, rpWarns := m.RuleSourceRuleProviders(ctx, profile.RuleSources)
		ruleProviders = append(ruleProviders, rp...)
		sourceWarns = append(sourceWarns, rpWarns...)
	}
	if all, perr := m.DB().ListRuleProviders(ctx); perr == nil {
		for _, p := range all {
			if !p.Enabled || p.Source != "" {
				continue
			}
			var raw map[string]any
			if json.Unmarshal([]byte(p.RawJSON), &raw) == nil && len(raw) > 0 {
				ruleProviders = append(ruleProviders, model.RuleProvider{Name: p.Name, Raw: raw})
			}
		}
	}
	uniqueProviders := make([]model.RuleProvider, 0, len(ruleProviders))
	seenProvider := map[string]bool{}
	for _, p := range ruleProviders {
		if p.Name == "" || seenProvider[p.Name] {
			continue
		}
		seenProvider[p.Name] = true
		uniqueProviders = append(uniqueProviders, p)
	}

	// 4. 交给与 CLI /api/convert 同一条执行路径，避免两处漂移。
	params := convert.Params{
		Target:          target,
		TargetSpecified: targetSpecified,
		Sources:         sources,
		Groups:          renderGroups,
		Rules:           renderRules,
		RuleProviders:   uniqueProviders,
		FinalGroup:      finalGroupConfig(profile),
		RuleSourceMeta:  ruleSourceMetas,
		ProfileName:     subscriptionName,
		Pipeline:        pipeline,
		Config:          configName,
		Include:         includeList,
		Exclude:         excludeList,
		// 模板层不在层数组里 = 该方案不用 INI 模板的规则/分组。
		// 规则源产物注入后模板规则必须整层停用，否则产物规则排在模板 MATCH 之后全成死规则。
		DisableTemplateRules:  !hasLayer(ruleLayers, "template") || len(sourceRules) > 0,
		DisableTemplateGroups: !hasLayer(groupLayers, "template"),
		TemplateWarnings:      sourceWarns,
		// 方案选了部分规则源时，模板/其他来源的分组可能没有任何规则指向；
		// 订阅只保留规则实际引用的分组（含成员闭包），避免客户端出现无效分组。
		PruneUnusedGroups: true,
	}
	// 机场原文缓存：间隔内直接复用，超过后本次重新拉取（后台任务也会按间隔刷新）。
	if ttl, terr := m.SourceRefreshInterval(ctx); terr == nil && ttl > 0 {
		params.SourceCache = m
		params.SourceCacheTTL = ttl
	}

	return &subBuild{
		Name:         subscriptionName,
		DefaultCombo: defaultCombo,
		TargetFromUA: targetFromUA,
		Params:       params,
		UsedAirports: usedAirports,
	}, cleanup, 0, nil
}

// --- /api/self-nodes ---

// handleAPISelfSourcePipeline 读取/设置自建节点集合的来源级处理管线。
func (s *Server) handleAPISelfSourcePipeline(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		pipeline, err := m.GetSelfSourcePipeline(r.Context())
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"pipeline": pipeline})
	case http.MethodPut:
		var req struct {
			Pipeline string `json:"pipeline"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if err := m.SetSelfSourcePipeline(r.Context(), req.Pipeline); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"pipeline": req.Pipeline})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT"))
	}
}

func (s *Server) handleAPISelfNodes(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		nodes, err := m.ListSelfNodes(r.Context())
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		if nodes == nil {
			nodes = []subforge.SelfNode{}
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"self_nodes": nodes})
	case http.MethodPost:
		var req struct {
			Link      string `json:"link"`
			Name      string `json:"name"`
			Enabled   bool   `json:"enabled"`
			SortOrder int    `json:"sort_order"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if err := validateSelfNode(req.Link); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		n, err := m.AddSelfNode(r.Context(), req.Link, req.Name, req.Enabled, req.SortOrder)
		if err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{"self_node": n})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/POST"))
	}
}

func (s *Server) handleAPISelfNode(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		n, err := m.GetSelfNode(r.Context(), id)
		if err != nil {
			s.writeAPIError(w, r, http.StatusNotFound, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"self_node": n})
	case http.MethodPut:
		var req struct {
			Link      string `json:"link"`
			Name      string `json:"name"`
			Enabled   bool   `json:"enabled"`
			SortOrder int    `json:"sort_order"`
		}
		if !s.decodeBody(w, r, &req) {
			return
		}
		if err := validateSelfNode(req.Link); err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, err)
			return
		}
		if err := m.UpdateSelfNode(r.Context(), id, req.Link, req.Name, req.Enabled, req.SortOrder); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := m.DeleteSelfNode(r.Context(), id); err != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, err)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		s.writeAPIError(w, r, http.StatusMethodNotAllowed, errors.New("仅支持 GET/PUT/DELETE"))
	}
}

// handleSubscribe 按数据库当前状态产出一份订阅配置：版本号对得上时直接回
// 预生成产物（命中），否则实时编译并惰性回填。
//
// 默认组合（query 五个定制参数全空）且产物预生成开启时，先比对全局版本号与
// 产物行：一致则回产物原始字节并支持 If-None-Match/304；版本号由所有相关写
// 路径统一 bump（含上游内容变化与必失败源失败），所以任何一项改了，客户端
// 下一次拉取就是新配置。构建前段（令牌查找到 Params 组装）抽在
// buildSubscription 里，实时编译与产物路径共用同一逻辑，防止两处漂移。
// 鉴权用订阅令牌（sub_token）而不是服务端访问令牌；因此 server.go 的全局
// auth 中间件必须豁免 /subscribe，否则 query 上的 sub_token 会被拿去和
// 服务端令牌比对，永远 401。
func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		s.writeAPIError(w, r, http.StatusBadRequest, errors.New("缺少 token 参数"))
		return
	}
	ctx := r.Context()

	// 不变量：产物版本号必须先于任何输入读取——写入若发生在版本读取之后，产物
	// 只会被盖上过期版本（下次拉取 miss 重编译），绝不会反向。反过来（先构建再读
	// 版本）时，构建期间提交的写入会被回填进盖着新版本号的产物，陈旧 body 照样
	// 通过版本校验，最长存活一个 TTL，违反「改动后下一次拉取即生效」。因此先读
	// 版本号再进 buildSubscription；代价是每次拉取多一次配置 SELECT（SQLite 本地，
	// 可接受）。版本号读失败按关闭处理，静默走实时路径。
	cur, curErr := m.ArtifactVersion(ctx)

	// 构建前段：令牌查找 → 方案校验 → 参数归并（含 UA 推断 target）→ 来源/分组/规则
	// 收集 → Params 组装。cleanup 关闭自建节点临时目录，临时文件要活到引擎跑完，
	// 因此先于任何错误返回 defer。
	b, cleanup, status, err := s.buildSubscription(ctx, token, r.UserAgent(), r.URL.Query())
	defer cleanup()
	if status != 0 {
		s.writeAPIError(w, r, status, err)
		return
	}

	// 产物命中：默认组合 + 开关开启 + 产物存在 + 产物版本 == 全局版本号 → 直接回
	// 预生成产物，跳过上游拉取与编译。响应头与实时路径现算同一套（流量/展示名/
	// 下载名）；ETag 读产物列——回填/重建时算好的剥离易变行内容指纹，与 body 同
	// 源同变。旧式（版本, 令牌）公式的存量行会在下次重建/回填时被新指纹覆盖，
	// 期间条件客户端至多多一次 200 重验证，可接受，不做迁移。If-None-Match 命中
	// 回 304（不带 body）。
	artifactsOn := curErr == nil && b.DefaultCombo && m.ArtifactsEnabled(ctx)
	if artifactsOn {
		if art, aerr := m.GetSubArtifact(ctx, token); aerr == nil && art != nil && art.Version == cur && artifactMatchesTarget(art, b) {
			// 命中路径没有本次编译结果，只能回填产物记录的 target；节点数未知。
			w.Header().Set("X-Convert-Format", canonicalArtifactTarget(art.Target))
			s.setSubscribeHeaders(w, ctx, b)
			etag := art.ETag
			w.Header().Set("ETag", etag)
			s.logger.Printf("rid=%s /subscribe 产物命中（version=%d），跳过实时编译",
				dash(chimw.GetReqID(ctx)), cur)
			if etagMatch(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			s.writeText(w, http.StatusOK, "text/plain; charset=utf-8", string(art.Body))
			return
		}
	}

	// 拉取阶段单独限时：客户端的容忍度低于服务端请求总超时，死源必须在预算内
	// 被截断，健康来源才能照常产出。降级为部分来源失败是本端点的既有语义。
	fetchCtx, cancel := context.WithTimeout(r.Context(), s.cfg.SubscribeTimeout)
	defer cancel()
	fetchCtx, selfBumped := withSourceBumpTracker(fetchCtx)
	result, err := s.engine.Run(fetchCtx, b.Params)
	if err != nil {
		s.writeAPIError(w, r, statusFor(err), err)
		return
	}
	if len(result.Failures) > 0 {
		s.logger.Printf("rid=%s /subscribe 部分来源失败(%d): %s",
			dash(chimw.GetReqID(r.Context())), len(result.Failures),
			strings.Join(result.Failures, " | "))
	}
	// 跳过/降级告警不能静默：内核兼容性裁剪、分享链接无法序列化等都在这里。
	if len(result.Warnings) > 0 {
		s.logger.Printf("rid=%s /subscribe 跳过/降级(%d): %s",
			dash(chimw.GetReqID(r.Context())), len(result.Warnings),
			strings.Join(result.Warnings, " | "))
	}
	if result.FinalGroup != nil {
		s.logger.Printf("rid=%s 统一最终选择组: %s（来源最终组 %d 个，改写规则 %d 条，分组 %d→%d）",
			dash(chimw.GetReqID(r.Context())), result.FinalGroup.UnifiedName,
			len(result.FinalGroup.Terminals), result.FinalGroup.RewrittenRules,
			result.FinalGroup.GroupsBefore, result.FinalGroup.GroupsAfter)
	}

	// 机场设为「失败时报错」时整份订阅返回错误，客户端保留上一版可用配置；
	// 默认 ignore 仍按部分失败降级，缺节点的风险由用户自己权衡。
	// 该检查同时是回填的前置条件：非 200 等价结果绝不落产物。
	if requiredFailed := requiredFailedSources(b.UsedAirports, result); len(requiredFailed) > 0 {
		s.writeAPIError(w, r, http.StatusBadGateway,
			fmt.Errorf("订阅来源拉取失败（机场设置为失败时报错）：%s", strings.Join(requiredFailed, "；")))
		return
	}

	// 惰性回填：200 等价结果 + 默认组合 + 开关开启时，把本次实时编译的原始 body
	// 按 cur（buildSubscription 之前读到的版本号）落库，后续同版本拉取直接命中。
	// UA 推断出目标的请求不回填：产物只有一份，覆盖它会让另一个目标格式的客户端
	// 拿到错格式；这类请求交给后台重建器按令牌默认目标生成产物。
	// 落库成败不影响响应的 ETag：内容指纹只依赖剥离易变行后的 body，同输入重新
	// 编译必得相同指纹，保存失败只损失一次命中加速，缓存语义不受影响。
	if artifactsOn && !b.TargetFromUA {
		// 若本次 engine.Run 自身因 source_cache 首次写入/过期变化恰好把版本号推进到 cur+1
		// （证明期间无其他并发写路径插队），直接按新版本号落库，避免刚落库就自失效。
		if nb := selfBumped.Load(); nb == cur+1 {
			cur = nb
		}
		s.backfillSubArtifact(ctx, m, token, cur, result.Body, result.Target)
	}

	// 请求日志与客户端排障都需要的产物摘要：实时路径有完整编译结果。
	w.Header().Set("X-Convert-Format", result.Format)
	w.Header().Set("X-Node-Count", strconv.Itoa(result.Nodes))
	// 流量余额透传 + 展示名/下载名响应头：实时路径与命中路径共用同一组现算逻辑。
	s.setSubscribeHeaders(w, ctx, b)
	// 跳过/降级计数同 /sub 的 X-Convert-Skipped：条目文字可能含 emoji/超长内容，
	// 响应头只放计数，明细已在上面写日志。产物命中路径没有本次编译结果，
	// 只保证实时路径可见。
	if len(result.Warnings) > 0 {
		w.Header().Set("X-Convert-Skipped", fmt.Sprintf("%d", len(result.Warnings)))
	}
	// 内容指纹 ETag 对所有 200 等价响应（默认与非默认组合）都成立：同输入重编译
	// 剥离易变行后逐字节一致，304 不会掩盖内容变化；内容漂移时指纹随之变化，
	// 条件客户端拿到 200 新正文。If-None-Match 命中回 304（响应头已设，无 body）。
	etag := computeBodyETag(result.Body)
	w.Header().Set("ETag", etag)
	if etagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	s.writeText(w, http.StatusOK, "text/plain; charset=utf-8", string(result.Body))
}

// finalGroupConfig 取方案的统一选择组配置；未绑定方案时返回零值（关闭）。
func finalGroupConfig(p *subforge.Profile) subcfg.FinalGroupConfig {
	if p == nil {
		return subcfg.FinalGroupConfig{}
	}
	return p.FinalGroup
}

// applySelfNodeName 把控制台填写的名称写进分享链接。
//
// 自建节点的「名称」是用户在界面上明确配置的输出名，链接自带的 fragment/ps
// 只应作为兜底；直接写原始链接会让界面上的名称完全失效（VMess 链接的 ps
// 常为空，输出甚至会出现无名字节点）。URI 类链接写 fragment，vmess 写
// base64 JSON 的 ps 字段。
func applySelfNodeName(link, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return link
	}
	if strings.HasPrefix(strings.ToLower(link), "vmess://") {
		if out, ok := vmessWithName(link, name); ok {
			return out
		}
		return link
	}
	base := link
	if i := strings.IndexByte(base, '#'); i >= 0 {
		base = base[:i]
	}
	escaped := strings.ReplaceAll(url.PathEscape(name), "+", "%2B")
	return base + "#" + escaped
}

// vmessWithName 解出 vmess 链接的 Base64 JSON，写入 ps 后重新编码。
// 链接不是合法 vmess 时返回 ok=false，由调用方保留原文（校验在入库时已完成）。
func vmessWithName(link, name string) (string, bool) {
	raw := strings.TrimSpace(link[len("vmess://"):])
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimSpace(raw)
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	var decoded []byte
	ok := false
	for _, enc := range encodings {
		if b, err := enc.DecodeString(raw); err == nil {
			decoded, ok = b, true
			break
		}
	}
	if !ok {
		return "", false
	}
	var obj map[string]any
	if err := json.Unmarshal(decoded, &obj); err != nil {
		return "", false
	}
	obj["ps"] = name
	b, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	return "vmess://" + base64.StdEncoding.EncodeToString(b), true
}

// idFilter 把方案里的来源 id 数组转成查找表。
// nil = 未限制（返回 nil，调用方按“全部启用来源”处理）；空数组 = 明确不使用。
func idFilter(p *subforge.Profile, pick func(*subforge.Profile) []int64) map[int64]bool {
	if p == nil {
		return nil
	}
	ids := pick(p)
	if ids == nil {
		return nil
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// subscribeLayers 返回订阅组装要用的分组层与规则层顺序：
// 令牌绑定了方案就用方案配置，未绑定（或方案未配置）用默认三层。
func subscribeLayers(profile *subforge.Profile) (groupLayers, ruleLayers []string) {
	groupLayers = store.DefaultLayers
	ruleLayers = store.DefaultLayers
	if profile == nil {
		return groupLayers, ruleLayers
	}
	if len(profile.GroupLayers) > 0 {
		groupLayers = profile.GroupLayers
	}
	if len(profile.RuleLayers) > 0 {
		ruleLayers = profile.RuleLayers
	}
	return groupLayers, ruleLayers
}

// hasLayer 报告层数组里是否含某层键。
func hasLayer(layers []string, want string) bool {
	for _, layer := range layers {
		if layer == want {
			return true
		}
	}
	return false
}

// splitListQuery 把逗号分隔的 query 值切成去空白的非空切片。
func splitListQuery(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
