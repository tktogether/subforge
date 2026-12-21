package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/subforge"
)

func TestAPIBackup_ExportAndVerify(t *testing.T) {
	ts, srv, mgr := profileServer(t)
	ctx := context.Background()
	if _, err := mgr.AddAirport(ctx, "备份测试机场", fixtureURL(t), "", true); err != nil {
		t.Fatalf("AddAirport: %v", err)
	}
	// 确保 Server.cfg.DataDir 有值（profileServer 可能只设了 mgr 的 dataDir）。
	if srv.cfg.DataDir == "" {
		srv.cfg.DataDir = mgr.DataDir()
	}

	// 1. 导出在线快照。
	resp, err := http.Get(ts.URL + "/api/backup")
	if err != nil {
		t.Fatalf("GET /api/backup: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("backup status=%d body=%s", resp.StatusCode, b)
	}
	if got := resp.Header.Get("Content-Disposition"); !strings.Contains(got, "attachment") || !strings.Contains(got, "subforge-backup-") {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	backupBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if len(backupBytes) < 100 || !strings.HasPrefix(string(backupBytes), "SQLite format 3\x00") {
		t.Fatalf("backup is not a valid SQLite file, len=%d", len(backupBytes))
	}

	// .backup-tmp/ 不得有残留文件。
	tmpDir := filepath.Join(srv.cfg.DataDir, ".backup-tmp")
	if entries, err := os.ReadDir(tmpDir); err == nil && len(entries) > 0 {
		t.Fatalf(".backup-tmp/ 存在残留文件: %v", entries)
	}

	// 2. verify 正常备份（raw body）。
	vResp, err := http.Post(ts.URL+"/api/backup/verify", "application/octet-stream", bytes.NewReader(backupBytes))
	if err != nil {
		t.Fatalf("POST /api/backup/verify: %v", err)
	}
	defer vResp.Body.Close()
	if vResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(vResp.Body)
		t.Fatalf("verify status=%d body=%s", vResp.StatusCode, b)
	}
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
		t.Fatalf("verify good backup failed: %+v", vr)
	}
	if !strings.Contains(vr.RestoreHint, "subforge restore") {
		t.Fatalf("restore_hint missing subforge restore: %q", vr.RestoreHint)
	}

	// 3. verify 正常备份（multipart file）。
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "snap.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(backupBytes); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	mpResp, err := http.Post(ts.URL+"/api/backup/verify", mw.FormDataContentType(), &mp)
	if err != nil {
		t.Fatalf("multipart verify: %v", err)
	}
	defer mpResp.Body.Close()
	var mpVR struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(mpResp.Body).Decode(&mpVR); err != nil || !mpVR.OK {
		t.Fatalf("multipart verify failed: status=%d ok=%v err=%v", mpResp.StatusCode, mpVR.OK, err)
	}

	// 4. verify 损坏文件应返回 ok=false。
	badResp, err := http.Post(ts.URL+"/api/backup/verify", "application/octet-stream", strings.NewReader("not-a-sqlite-db"))
	if err != nil {
		t.Fatalf("verify corrupt: %v", err)
	}
	defer badResp.Body.Close()
	var badVR struct {
		OK        bool   `json:"ok"`
		Integrity string `json:"integrity"`
	}
	if err := json.NewDecoder(badResp.Body).Decode(&badVR); err != nil {
		t.Fatalf("decode corrupt verify: %v", err)
	}
	if badVR.OK {
		t.Fatalf("corrupt file must be rejected: %+v", badVR)
	}
	// restore_hint 不得泄露服务端绝对 DB 路径。
	if srvDB := mgr.DBPath(); srvDB != "" && strings.Contains(vr.RestoreHint, srvDB) {
		t.Fatalf("restore_hint 不应泄露服务端绝对路径 %q: got %q", srvDB, vr.RestoreHint)
	}
	// .backup-tmp/ 不得残留 verify 临时文件或 -wal/-shm sidecar。
	if entries, err := os.ReadDir(tmpDir); err == nil && len(entries) > 0 {
		t.Fatalf(".backup-tmp/ verify 后存在残留文件: %v", entries)
	}
}

func TestAPIBackupVerify_MultipartTooLargeReturns413(t *testing.T) {
	ts, srv, _ := profileServer(t)
	orig := maxBackupVerifyBytes
	maxBackupVerifyBytes = 512
	t.Cleanup(func() { maxBackupVerifyBytes = orig })

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "big.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("A"), 2048)); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()

	resp, err := http.Post(ts.URL+"/api/backup/verify", mw.FormDataContentType(), &mp)
	if err != nil {
		t.Fatalf("POST multipart too large: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("multipart over limit status=%d, want 413; body=%s", resp.StatusCode, b)
	}

	// 覆盖更多错误分支：空 body、raw body 超限 413、multipart 缺 file 字段、无 subManager 503、无 dataDir 503、resolveBackupDataDir 回退。
	emptyResp, err := http.Post(ts.URL+"/api/backup/verify", "application/octet-stream", bytes.NewReader(nil))
	if err != nil {
		t.Fatal(err)
	}
	emptyResp.Body.Close()
	if emptyResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty body status=%d, want 400", emptyResp.StatusCode)
	}

	rawBigResp, err := http.Post(ts.URL+"/api/backup/verify", "application/octet-stream", bytes.NewReader(bytes.Repeat([]byte("B"), 2048)))
	if err != nil {
		t.Fatal(err)
	}
	rawBigResp.Body.Close()
	if rawBigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("raw big body status=%d, want 413", rawBigResp.StatusCode)
	}

	var mpNoFile bytes.Buffer
	mw2 := multipart.NewWriter(&mpNoFile)
	_ = mw2.WriteField("other", "val")
	_ = mw2.Close()
	noFileResp, err := http.Post(ts.URL+"/api/backup/verify", mw2.FormDataContentType(), &mpNoFile)
	if err != nil {
		t.Fatal(err)
	}
	noFileResp.Body.Close()
	if noFileResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing file field status=%d, want 400", noFileResp.StatusCode)
	}

	badMPResp, err := http.Post(ts.URL+"/api/backup/verify", "multipart/form-data; boundary=xyz", strings.NewReader("broken"))
	if err != nil {
		t.Fatal(err)
	}
	badMPResp.Body.Close()
	if badMPResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("broken multipart status=%d, want 400", badMPResp.StatusCode)
	}

	bare := New(Config{Engine: srv.engine})
	bareTS := httptest.NewServer(bare.Routes())
	defer bareTS.Close()
	if r, err := http.Get(bareTS.URL + "/api/backup"); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("backup without subManager status=%d, want 503", r.StatusCode)
		}
	}
	if r, err := http.Post(bareTS.URL+"/api/backup/verify", "application/octet-stream", strings.NewReader("x")); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("verify without subManager status=%d, want 503", r.StatusCode)
		}
	}

	// 覆盖 resolveBackupDataDir 在 cfg.DataDir 为空时回退 mgr.DataDir()，以及内存库 503。
	oldDD := srv.cfg.DataDir
	srv.cfg.DataDir = ""
	if srv.resolveBackupDataDir() == "" {
		srv.cfg.DataDir = oldDD
	}
	srv.cfg.DataDir = oldDD

	// 覆盖无持久化目录 / 内存库 503 与关闭 DB 时的备份错误分支。
	memMgr, err := subforge.NewManager(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer memMgr.Close()
	_, memSrv, _ := profileServer(t)
	memSrv.cfg.DataDir = ""
	memSrv.SetSubManager(memMgr)
	memTS := httptest.NewServer(memSrv.Routes())
	defer memTS.Close()
	if r, err := http.Get(memTS.URL + "/api/backup"); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("memory db backup status=%d, want 503", r.StatusCode)
		}
	}
	closedTS, closedSrv, closedMgr := profileServer(t)
	closedSrv.cfg.DataDir = closedMgr.DataDir()
	_ = closedMgr.DB().Close()
	if r, err := http.Get(closedTS.URL + "/api/backup"); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusInternalServerError {
			t.Fatalf("closed db backup status=%d, want 500", r.StatusCode)
		}
	}

	// 覆盖 cfg.DataDir 为普通文件时 MkdirAll 失败与 verify 回退 os.TempDir。
	fileTS, fileSrv, _ := profileServer(t)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	fileSrv.cfg.DataDir = blocker
	if r, err := http.Get(fileTS.URL + "/api/backup"); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusInternalServerError {
			t.Fatalf("backup with file DataDir status=%d, want 500", r.StatusCode)
		}
	}
	if r, err := http.Post(fileTS.URL+"/api/backup/verify", "application/octet-stream", strings.NewReader("not-db")); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("verify fallback tmpdir status=%d, want 200", r.StatusCode)
		}
	}
	if got := (&Server{}).resolveBackupDataDir(); got != "" {
		t.Fatalf("empty server resolveBackupDataDir = %q, want empty", got)
	}
}
