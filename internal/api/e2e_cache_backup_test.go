package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// TestE2E_NodeRefreshCacheBackupRoundTrip 端到端验证：
//  1. 初次 /subscribe 生成产物缓存并记录 ETag；
//  2. 远端新增节点（规则不变）后，调用 POST /api/airports/{id}/refresh?with_rules=1：
//     仅发 1 次上游拉取，且 /subscribe 立刻返回新节点与新 ETag；
//  3. GET /api/artifacts/status 严格脱敏且统计准确；
//  4. GET /api/backup 导出一致快照且 .backup-tmp/ 无残留，POST /api/backup/verify 只读校验通过且不泄露服务端路径。
func TestE2E_NodeRefreshCacheBackupRoundTrip(t *testing.T) {
	ts, srv, mgr := profileServer(t)
	if srv.cfg.DataDir == "" {
		srv.cfg.DataDir = mgr.DataDir()
	}
	ctx := context.Background()

	var stage atomic.Int32
	var hits atomic.Int32
	stage.Store(1)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("subscription-userinfo", "upload=100; download=200; total=10000; expire=1999999999")
		if stage.Load() == 1 {
			_, _ = w.Write([]byte("proxies:\n  - name: node-v1\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\nrules:\n  - MATCH,DIRECT\n"))
			return
		}
		_, _ = w.Write([]byte("proxies:\n  - name: node-v1\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: x\n  - name: node-v2\n    type: ss\n    server: 2.2.2.2\n    port: 8388\n    cipher: aes-256-gcm\n    password: y\nrules:\n  - MATCH,DIRECT\n"))
	}))
	defer up.Close()

	secretURL := up.URL + "/sub?secret_tok=E2E_SECRET_URL_TOKEN"
	a, err := mgr.AddAirport(ctx, "E2E机场", secretURL, "", true)
	if err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	rawSubToken := "e2e-raw-sub-token-000123456"
	if err := mgr.CreateSubToken(ctx, rawSubToken, "E2E客户端", "", "", "", "", ""); err != nil {
		t.Fatalf("CreateSubToken: %v", err)
	}

	// 1. 初次拉取生成产物缓存。
	req1, _ := http.NewRequest(http.MethodGet, ts.URL+"/subscribe?token="+rawSubToken, nil)
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("initial /subscribe: %v", err)
	}
	b1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || !strings.Contains(string(b1), "node-v1") {
		t.Fatalf("initial /subscribe status=%d body=%s", resp1.StatusCode, b1)
	}
	etag1 := resp1.Header.Get("ETag")
	if etag1 == "" {
		t.Fatal("initial /subscribe missing ETag")
	}

	// 2. 远端新增节点（规则保持不变），触发带 with_rules=1 的单机场刷新。
	stage.Store(2)
	hits.Store(0)
	stRef, _, rawRef := uiDoJSON(t, ts, http.MethodPost, "/api/airports/"+itoa(a.ID)+"/refresh?with_rules=1", "{}")
	if stRef != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", stRef, rawRef)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("with_rules=1 refresh fetched upstream %d times, want 1", got)
	}

	// 3. 立刻再次请求 /subscribe，必须返回 node-v2 且 ETag 改变。
	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/subscribe?token="+rawSubToken, nil)
	req2.Header.Set("If-None-Match", etag1)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("second /subscribe: %v", err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after node update, got %d", resp2.StatusCode)
	}
	if !strings.Contains(string(b2), "node-v2") {
		t.Fatalf("updated /subscribe missing node-v2: %s", b2)
	}
	if etag2 := resp2.Header.Get("ETag"); etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after node update: old=%q new=%q", etag1, etag2)
	}

	// 4. GET /api/artifacts/status 严格脱敏。
	stStat, _, rawStat := uiDoJSON(t, ts, http.MethodGet, "/api/artifacts/status", "")
	if stStat != http.StatusOK {
		t.Fatalf("status endpoint returned %d: %s", stStat, rawStat)
	}
	if strings.Contains(rawStat, "E2E_SECRET_URL_TOKEN") || strings.Contains(rawStat, rawSubToken) {
		t.Fatalf("artifacts/status leaked secret: %s", rawStat)
	}

	// 5. GET /api/backup 导出并校验无残留。
	bResp, err := http.Get(ts.URL + "/api/backup")
	if err != nil {
		t.Fatalf("GET /api/backup: %v", err)
	}
	backupBytes, _ := io.ReadAll(bResp.Body)
	bResp.Body.Close()
	if bResp.StatusCode != http.StatusOK || !strings.HasPrefix(string(backupBytes), "SQLite format 3\x00") {
		t.Fatalf("invalid backup response: status=%d len=%d", bResp.StatusCode, len(backupBytes))
	}
	if entries, err := os.ReadDir(filepath.Join(srv.cfg.DataDir, ".backup-tmp")); err == nil && len(entries) > 0 {
		t.Fatalf(".backup-tmp/ leftover files: %v", entries)
	}

	// 6. POST /api/backup/verify 通过且不泄露绝对路径。
	vResp, err := http.Post(ts.URL+"/api/backup/verify", "application/octet-stream", bytes.NewReader(backupBytes))
	if err != nil {
		t.Fatalf("POST /api/backup/verify: %v", err)
	}
	defer vResp.Body.Close()
	var vr struct {
		OK            bool     `json:"ok"`
		Integrity     string   `json:"integrity"`
		SchemaVersion int      `json:"schema_version"`
		MissingTables []string `json:"missing_tables"`
		RestoreHint   string   `json:"restore_hint"`
	}
	if err := json.NewDecoder(vResp.Body).Decode(&vr); err != nil {
		t.Fatalf("decode verify: %v", err)
	}
	if !vr.OK || vr.Integrity != "ok" || vr.SchemaVersion != 1 || len(vr.MissingTables) != 0 {
		t.Fatalf("verify failed: %+v", vr)
	}
	if mgr.DBPath() != "" && strings.Contains(vr.RestoreHint, mgr.DBPath()) {
		t.Fatalf("restore_hint leaked server path: %q", vr.RestoreHint)
	}
}
