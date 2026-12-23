package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tktogether/subforge/internal/convert"
	"github.com/tktogether/subforge/internal/manifest"
	"github.com/tktogether/subforge/internal/subforge"
)

func TestRuleSourceEdit405(t *testing.T) {
	srv, _ := newCfgTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/rule-sources/edit", nil)
	srv.handleAPIRuleSourceEdit(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d, want 405", rec.Code)
	}
}

func TestRuleSourceEdit503(t *testing.T) {
	srv := New(Config{Engine: &convert.Engine{}, Logger: quietLogger(), Timeout: 5})
	rec := postJSON(t, srv, "/api/rule-sources/edit", `{"name":"base","url":"http://example.com/base.yaml"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", rec.Code)
	}
}

func TestRuleSourceEditSuccessAndListInputFormat(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)

	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":" base ","new_name":" renamed ","url":" https://example.com/base2.yaml ","input_format":" INI ","outbound_node":" direct "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK           bool   `json:"ok"`
		ManifestPath string `json:"manifest_path"`
		Name         string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应: %v body=%s", err, rec.Body.String())
	}
	if !body.OK || body.ManifestPath != path || body.Name != "renamed" {
		t.Fatalf("响应不符: %+v (body=%s)", body, rec.Body.String())
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("缺少 .bak: %v", err)
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil {
		t.Fatalf("LoadManifestRaw: %v", err)
	}
	if len(mf.Sources) != 1 || mf.Sources[0].Name != "renamed" ||
		mf.Sources[0].URL != "https://example.com/base2.yaml" ||
		mf.Sources[0].InputFormat != "ini" || mf.Sources[0].OutboundNode != "direct" {
		t.Fatalf("清单字段不符: %+v", mf.Sources)
	}

	// 列表接口回显 input_format。
	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/rule-sources", nil)
	srv.Routes().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("列表 code = %d, body=%s", getRec.Code, getRec.Body.String())
	}
	var list struct {
		Sources []subforge.RuleSourceStatus `json:"sources"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表: %v body=%s", err, getRec.Body.String())
	}
	if len(list.Sources) != 1 || list.Sources[0].Name != "renamed" ||
		list.Sources[0].InputFormat != "ini" || list.Sources[0].OutboundNode != "direct" {
		t.Fatalf("列表回显不符: %+v", list.Sources)
	}
	// 原始 JSON 字段名必须是 input_format。
	if !strings.Contains(getRec.Body.String(), `"input_format":"ini"`) {
		t.Fatalf("列表响应缺少 input_format 字段: %s", getRec.Body.String())
	}
}

func TestRuleSourceEditJSONDecode400(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	seedWriteManifest(t, mgr)
	rec := postJSON(t, srv, "/api/rule-sources/edit", "{bad")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
}

func TestRuleSourceEdit404(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	seedWriteManifest(t, mgr)
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"ghost","url":"https://example.com/x.yaml"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404, body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应: %v body=%s", err, rec.Body.String())
	}
	if !strings.Contains(body.Error, "不存在") {
		t.Fatalf("来源不存在错误文案不符: %s", rec.Body.String())
	}
}

func TestRuleSourceEdit409(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	mf := "sources:\n  - name: base\n    url: http://example.com/base.yaml\n  - name: other\n    url: http://example.com/other.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(mf), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"base","new_name":"other","url":"https://example.com/x.yaml"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409, body=%s", rec.Code, rec.Body.String())
	}
}

func TestRuleSourceEdit400(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty url", `{"name":"base","url":"   "}`},
		{"empty name", `{"name":"  ","url":"https://example.com/x.yaml"}`},
		{"invalid format", `{"name":"base","url":"https://example.com/x.yaml","input_format":"bogus"}`},
		{"invalid name", `{"name":"base","new_name":"bad/name","url":"https://example.com/x.yaml"}`},
		{"reserved prefix", `{"name":"base","new_name":"airport-x","url":"https://example.com/x.yaml"}`},
		{"case only rename", `{"name":"base","new_name":"BASE","url":"https://example.com/x.yaml"}`},
		{"invalid outbound syntax", `{"name":"base","url":"https://example.com/x.yaml","outbound_node":"not-a-node"}`},
		{"missing self node", `{"name":"base","url":"https://example.com/x.yaml","outbound_node":"99999"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, mgr := newWriteTestServer(t)
			seedWriteManifest(t, mgr)
			rec := postJSON(t, srv, "/api/rule-sources/edit", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestRuleSourceEditAirport400(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	mf := "sources:\n  - name: airport-1-hk\n    url: http://example.com/a.yaml\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(mf), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"airport-1-hk","url":"https://example.com/x.yaml"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "机场") {
		t.Fatalf("错误应说明机场来源: %s", rec.Body.String())
	}
}

func TestRuleSourceEdit500(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	badDir := filepath.Join(filepath.Dir(path), strings.Repeat("a", 300))
	seedConfig(t, mgr, subforge.RulesOutputDirKey, badDir)
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"base","new_name":"renamed","url":"https://example.com/base2.yaml"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"detail"`) || !strings.Contains(rec.Body.String(), "版本目录") {
		t.Fatalf("500 应带 detail 与失败阶段: %s", rec.Body.String())
	}
}

func TestRuleSourceEditNoRenameWriteFailure500(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// .bak 目标是目录：读取清单正常，备份阶段必然失败，触发无改名写清单回滚路径。
	if err := os.Mkdir(path+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"base","url":"https://example.com/base2.yaml"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"detail"`) {
		t.Fatalf("500 应带 detail: %s", rec.Body.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("写清单失败后清单未恢复:\n%s", after)
	}
}

func TestRuleSourceEditBusy(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n"))
	}))
	defer func() {
		releaseFn()
		slow.Close()
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	out := filepath.Join(dir, "rules")
	body := "sources:\n  - name: a\n    url: " + slow.URL + "\noutput:\n  format: text\n  path: " + filepath.ToSlash(out) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	seedConfig(t, mgr, subforge.RuleManifestPathKey, path)

	updateDone := make(chan error, 1)
	go func() {
		_, err := mgr.UpdateRuleSourceOne(context.Background(), "a")
		updateDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("慢上游请求未启动")
	}

	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"a","url":"https://example.com/a2.yaml"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("edit busy code = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), subforge.ErrRuleSourcesBusy.Error()) {
		t.Fatalf("edit 503 应保留原文: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/rule-sources/update-one", `{"name":"a"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("update-one busy code = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), subforge.ErrRuleSourcesBusy.Error()) {
		t.Fatalf("update-one 503 应保留原文: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/rule-sources/init", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("init busy code = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), subforge.ErrRuleSourcesBusy.Error()) {
		t.Fatalf("init 503 应保留原文: %s", rec.Body.String())
	}

	releaseFn()
	select {
	case uerr := <-updateDone:
		if uerr != nil {
			t.Fatalf("慢更新收尾失败: %v", uerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("慢更新 goroutine 未退出")
	}
}

func TestRuleSourceAddRejectsAirportPrefix(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources",
		`{"name":"airport-1-x","url":"https://example.com/a.yaml"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/rule-sources",
		`{"url":"https://example.com/airport-x.yaml"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("derived airport prefix code = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("非法新增修改了清单:\n%s", after)
	}
}

func TestRuleSourceAddInputFormatValidation(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)

	rec := postJSON(t, srv, "/api/rule-sources",
		`{"name":"foo","url":"https://example.com/foo.yaml","input_format":" INI "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("add code = %d, body=%s", rec.Code, rec.Body.String())
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range mf.Sources {
		if s.Name == "foo" {
			found = true
			if s.InputFormat != "ini" {
				t.Fatalf("Add input_format = %q, want ini", s.InputFormat)
			}
		}
	}
	if !found {
		t.Fatalf("新增来源缺失: %+v", mf.Sources)
	}

	before, _ := os.ReadFile(path)
	rec = postJSON(t, srv, "/api/rule-sources",
		`{"name":"bar","url":"https://example.com/bar.yaml","input_format":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid add code = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("非法 input_format 修改了清单: %s", after)
	}
}

func TestAirportImportRuleSourceBusy503(t *testing.T) {
	srv, mgr := importTestServer(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n"))
	}))
	defer func() {
		releaseFn()
		slow.Close()
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.yaml")
	body := "sources:\n  - name: slow\n    url: " + slow.URL + "\noutput:\n  format: text\n  path: " + filepath.ToSlash(filepath.Join(dir, "rules")) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	seedConfig(t, mgr, subforge.RuleManifestPathKey, path)
	up := rulesUpstream(t)
	id := addImportAirport(t, mgr, "busy-airport", up.URL)

	updateDone := make(chan error, 1)
	go func() {
		_, err := mgr.UpdateRuleSourceOne(context.Background(), "slow")
		updateDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("慢上游请求未启动")
	}

	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/airports/%d/import-rules", id), strings.NewReader(`{}`))
	req.SetPathValue("id", fmt.Sprintf("%d", id))
	rr := httptest.NewRecorder()
	begin := time.Now()
	srv.handleAPIImportRules(rr, req)
	elapsed := time.Since(begin)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503, body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), subforge.ErrRuleSourcesBusy.Error()) {
		t.Fatalf("503 应保留 busy 原文: %s", rr.Body.String())
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("机场导入等待过久: %v", elapsed)
	}
	releaseFn()
	select {
	case uerr := <-updateDone:
		if uerr != nil {
			t.Fatalf("慢更新收尾失败: %v", uerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("慢更新 goroutine 未退出")
	}
}

func TestOutboundNodeLookupInternal500(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	ctx := t.Context()
	a, err := mgr.AddAirport(ctx, "airport-a", "https://example.com/sub", "", true)
	if err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	reqs := []struct {
		name, method, path, body string
	}{
		{"rule source add", http.MethodPost, "/api/rule-sources", `{"name":"foo","url":"https://example.com/foo.yaml","outbound_node":"99999"}`},
		{"rule source outbound", http.MethodPost, "/api/rule-sources/outbound", `{"name":"foo","outbound_node":"99999"}`},
		{"airport add", http.MethodPost, "/api/airports", `{"name":"new-airport","subscription_url":"https://example.com/sub2","outbound_node":"99999"}`},
		{"airport update", http.MethodPut, "/api/airports/" + fmt.Sprint(a.ID), `{"outbound_node":"99999"}`},
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		srv.Routes().ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range reqs {
		t.Run(tc.name+"/missing node 400", func(t *testing.T) {
			rec := do(tc.method, tc.path, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
	if _, err := mgr.DB().Raw().ExecContext(ctx, "DROP TABLE self_nodes"); err != nil {
		t.Fatalf("DROP TABLE self_nodes: %v", err)
	}
	for _, tc := range reqs {
		t.Run(tc.name+"/lookup internal 500", func(t *testing.T) {
			rec := do(tc.method, tc.path, tc.body)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("code = %d, want 500, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestRuleSourceEditLegacyInputFormatPreserved(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	legacy := "sources:\n  - name: base\n    url: http://example.com/base.yaml\n    input_format: surge # 历史格式\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"base","new_name":"renamed","url":"https://example.com/base2.yaml","input_format":"surge","outbound_node":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy input_format 保留应 200，code=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "input_format: surge # 历史格式") {
		t.Fatalf("历史 input_format 或注释未保留:\n%s", got)
	}
	rec = postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"renamed","url":"https://example.com/base2.yaml","input_format":"ini","outbound_node":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("改为 ini 应 200，code=%d body=%s", rec.Code, rec.Body.String())
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil || len(mf.Sources) != 1 || mf.Sources[0].InputFormat != "ini" {
		t.Fatalf("input_format 未改为 ini: %+v err=%v", mf, err)
	}
	before, _ := os.ReadFile(path)
	rec = postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"renamed","url":"https://example.com/base2.yaml","input_format":"bogus","outbound_node":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("未知新 input_format 应 400，code=%d body=%s", rec.Code, rec.Body.String())
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("非法 input_format 修改了清单:\n%s", after)
	}
}

func TestRuleSourceEditLegacyOutboundNodePreserved(t *testing.T) {
	srv, mgr := newWriteTestServer(t)
	path := seedWriteManifest(t, mgr)
	legacy := "sources:\n  - name: base\n    url: http://example.com/base.yaml\n    outbound_node: \"999\" # 已删除节点\noutput:\n  format: clash-meta\n  path: ./rules\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"base","new_name":"renamed","url":"https://example.com/base2.yaml","input_format":"","outbound_node":"999"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy outbound_node 保留应 200，code=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `outbound_node: "999" # 已删除节点`) {
		t.Fatalf("历史 outbound_node 或注释未保留:\n%s", got)
	}
	before, _ := os.ReadFile(path)
	rec = postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"renamed","url":"https://example.com/base2.yaml","input_format":"","outbound_node":"888"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("不存在的新出网节点应 400，code=%d body=%s", rec.Code, rec.Body.String())
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("非法 outbound_node 修改了清单:\n%s", after)
	}
	rec = postJSON(t, srv, "/api/rule-sources/edit",
		`{"name":"renamed","url":"https://example.com/base2.yaml","input_format":"","outbound_node":"direct"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("改为 direct 应 200，code=%d body=%s", rec.Code, rec.Body.String())
	}
	mf, err := manifest.LoadManifestRaw(path)
	if err != nil || len(mf.Sources) != 1 || mf.Sources[0].OutboundNode != "direct" {
		t.Fatalf("outbound_node 未改为 direct: %+v err=%v", mf, err)
	}
}
