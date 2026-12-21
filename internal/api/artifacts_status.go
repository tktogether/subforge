package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tktogether/subforge/internal/fetch"
	"github.com/tktogether/subforge/internal/store"
)

// maskSubToken 对订阅令牌做严格脱敏：<=12 个字符返回 "****"，否则保留前 4 与后 4 位。
func maskSubToken(tok string) string {
	r := []rune(tok)
	if len(r) <= 12 {
		return "****"
	}
	return string(r[:4]) + "…" + string(r[len(r)-4:])
}

// shortHash 取 SHA256 hex 的前 12 位作为短指纹。
func shortHash(hexStr string) string {
	if len(hexStr) > 12 {
		return hexStr[:12]
	}
	return hexStr
}

// handleAPIArtifactsStatus 处理 GET /api/artifacts/status。
// 严格脱敏：严禁返回完整订阅 URL、原始 sub_token 或节点内容。
func (s *Server) handleAPIArtifactsStatus(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	enabled := m.ArtifactsEnabled(ctx)
	version, err := m.ArtifactVersion(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	refresh, _ := m.SourceRefreshInterval(ctx)
	refreshMinutes := int(refresh / time.Minute)
	authEnabled := strings.TrimSpace(s.cfg.Token()) != ""

	orphanCount, err := m.CountOrphanSourceCache(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}

	var cacheFiles int
	var cacheBytes int64
	if s.engine != nil && s.engine.Fetcher != nil && s.engine.Fetcher.Cache() != nil {
		if f, b, serr := s.engine.Fetcher.Cache().Stats(); serr == nil {
			cacheFiles = f
			cacheBytes = b
		}
	}

	dbStats, err := m.DBStats(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}

	airports, err := m.ListAirports(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	scMetas, err := m.ListSourceCacheMeta(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	scByURL := make(map[string]store.SourceCacheMeta, len(scMetas))
	for _, sm := range scMetas {
		scByURL[sm.URL] = sm
	}

	now := time.Now()
	airportItems := make([]map[string]any, 0, len(airports))
	for _, a := range airports {
		sm, present := scByURL[a.SubscriptionURL]
		var ageSec int64
		var hashShort string
		var cacheSize int64
		stale := false
		if present {
			cacheSize = sm.SizeBytes
			age := now.Sub(sm.FetchedAt)
			if age < 0 {
				age = 0
			}
			ageSec = int64(age / time.Second)
			hashShort = shortHash(sm.SHA256)
			if a.Enabled && refresh > 0 && age > refresh {
				stale = true
			}
		} else if a.Enabled {
			stale = true
		}
		airportItems = append(airportItems, map[string]any{
			"airport_id":         a.ID,
			"name":               a.Name,
			"enabled":            a.Enabled,
			"cache_present":      present,
			"cache_bytes":        cacheSize,
			"cache_age_sec":      ageSec,
			"stale":              stale,
			"content_hash_short": hashShort,
		})
	}

	tokens, err := m.ListSubTokens(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	artMetas, err := m.ListSubArtifactsMeta(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	artByToken := make(map[string]store.SubArtifactMeta, len(artMetas))
	for _, am := range artMetas {
		artByToken[am.Token] = am
	}

	artifactItems := make([]map[string]any, 0, len(tokens))
	for _, t := range tokens {
		item := map[string]any{
			"token_masked": maskSubToken(t.Token),
			"name":         t.Name,
			"profile_id":   t.ProfileID,
			"target":       t.Target,
			"version":      int64(0),
			"body_bytes":   int64(0),
			"generated_at": "",
			"stale":        true,
		}
		if am, ok := artByToken[t.Token]; ok {
			item["profile_id"] = am.ProfileID
			item["target"] = am.Target
			item["version"] = am.Version
			item["body_bytes"] = am.BodyBytes
			item["generated_at"] = am.GeneratedAt.UTC().Format(time.RFC3339)
			stale := am.Version != version
			if !stale && refresh > 0 && now.Sub(am.GeneratedAt) > refresh {
				stale = true
			}
			item["stale"] = stale
		}
		artifactItems = append(artifactItems, item)
	}

	s.writeJSON(w, http.StatusOK, map[string]any{
		"enabled":             enabled,
		"version":             version,
		"refresh_minutes":     refreshMinutes,
		"auth_enabled":        authEnabled,
		"orphan_source_cache": orphanCount,
		"fetch_cache": map[string]any{
			"files": cacheFiles,
			"bytes": cacheBytes,
		},
		"storage": map[string]any{
			"db_bytes":       dbStats.DBBytes,
			"wal_bytes":      dbStats.WALBytes,
			"schema_version": dbStats.SchemaVersion,
		},
		"airports":  airportItems,
		"artifacts": artifactItems,
	})
}

// handleAPIArtifactsRebuild 处理 POST /api/artifacts/rebuild。
// 支持 ?force_fetch=1 强制刷新所有启用机场并更新 source_cache，随后执行清理、
// WAL checkpoint、版本推进与同步重建。
func (s *Server) handleAPIArtifactsRebuild(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	forceFetch := isTruthyQuery(r.URL.Query().Get("force_fetch"))
	warnings := []string{}
	refreshed := 0

	beforeVer, err := m.ArtifactVersion(ctx)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}

	if forceFetch {
		if s.engine == nil || s.engine.Fetcher == nil {
			s.writeAPIError(w, r, http.StatusServiceUnavailable, errors.New("转换引擎未启用"))
			return
		}
		results, rerr := m.RefreshAirportTraffic(ctx, s.engine.Fetcher)
		if rerr != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, rerr)
			return
		}
		for _, res := range results {
			if res.OK {
				refreshed++
			} else if res.Err != "" {
				warnings = append(warnings, fmt.Sprintf("机场 %s 刷新失败: %s", res.Name, redactSecretText(res.Err)))
			}
		}
	}

	orphanPruned, oerr := m.PruneSourceCache(ctx)
	if oerr != nil {
		warnings = append(warnings, fmt.Sprintf("清理孤儿缓存失败: %v", oerr))
	}

	var cachePrunedFiles int
	var cacheFreedBytes int64
	if s.engine != nil && s.engine.Fetcher != nil && s.engine.Fetcher.Cache() != nil {
		pf, fb, perr := s.engine.Fetcher.Cache().Prune(fetch.DefaultMaxAge, fetch.DefaultMaxBytes)
		if perr != nil {
			warnings = append(warnings, fmt.Sprintf("清理磁盘缓存失败: %v", perr))
		} else {
			cachePrunedFiles = pf
			cacheFreedBytes = fb
		}
	}

	if cerr := m.CheckpointWAL(ctx); cerr != nil {
		warnings = append(warnings, fmt.Sprintf("WAL checkpoint 失败: %v", cerr))
	}

	afterRefreshVer, _ := m.ArtifactVersion(ctx)
	if forceFetch || afterRefreshVer == beforeVer {
		if berr := m.BumpArtifactVersion(ctx); berr != nil {
			s.writeAPIError(w, r, http.StatusInternalServerError, berr)
			return
		}
	}

	s.rebuildArtifacts(ctx)

	finalVer, _ := m.ArtifactVersion(ctx)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"version":            finalVer,
		"force_fetch":        forceFetch,
		"refreshed":          refreshed,
		"orphan_pruned":      orphanPruned,
		"cache_pruned_files": cachePrunedFiles,
		"cache_freed_bytes":  cacheFreedBytes,
		"warnings":           warnings,
	})
}
