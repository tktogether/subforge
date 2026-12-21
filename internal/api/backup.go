package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tktogether/subforge/internal/store"
)

var maxBackupVerifyBytes int64 = 128 << 20 // 128MB

// resolveBackupDataDir 解析备份临时目录所在的数据根目录。
func (s *Server) resolveBackupDataDir() string {
	if strings.TrimSpace(s.cfg.DataDir) != "" {
		return s.cfg.DataDir
	}
	if s.subManager != nil {
		return s.subManager.DataDir()
	}
	return ""
}

// handleAPIBackup 处理 GET /api/backup：使用 VACUUM INTO 导出一致性在线快照并流式返回。
func (s *Server) handleAPIBackup(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	dataDir := s.resolveBackupDataDir()
	if dataDir == "" || m.DBPath() == "" {
		s.writeAPIError(w, r, http.StatusServiceUnavailable, errors.New("未启用持久化数据目录，无法导出备份"))
		return
	}

	tmpDir := filepath.Join(dataDir, ".backup-tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, fmt.Errorf("创建备份临时目录: %w", err))
		return
	}
	_ = os.Chmod(tmpDir, 0o700)

	// VACUUM INTO 要求目标文件尚不存在：只用 crypto/rand 生成随机名，绝不 CreateTemp 占位。
	var randBuf [16]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, fmt.Errorf("生成临时文件名: %w", err))
		return
	}
	tmpPath := filepath.Join(tmpDir, "backup-"+hex.EncodeToString(randBuf[:])+".db")
	defer func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}()

	if err := m.BackupTo(r.Context(), tmpPath); err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	_ = os.Chmod(tmpPath, 0o600)

	check, err := store.ValidateBackupFile(r.Context(), tmpPath, store.RequiredBackupTables)
	if err != nil || !check.OK {
		msg := "备份完整性校验未通过"
		if err != nil {
			msg = fmt.Sprintf("备份完整性校验失败: %v", err)
		} else if check.Integrity != "" {
			msg = fmt.Sprintf("备份完整性校验未通过: %s", check.Integrity)
		}
		s.writeAPIError(w, r, http.StatusInternalServerError, errors.New(msg))
		return
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, err)
		return
	}
	// 注意 defer 顺序：先 Close 再 Remove（Windows 上打开中的句柄无法删除）。
	defer f.Close()

	filename := fmt.Sprintf("subforge-backup-%s.db", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// handleAPIBackupVerify 处理 POST /api/backup/verify：只读校验上传的备份快照，不覆盖运行中主库。
func (s *Server) handleAPIBackupVerify(w http.ResponseWriter, r *http.Request) {
	m, ok := s.subManagerOr503(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupVerifyBytes)

	var reader io.Reader = r.Body
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				s.writeAPIError(w, r, http.StatusRequestEntityTooLarge, errors.New("备份文件超过 128MB 上限"))
				return
			}
			s.writeAPIError(w, r, http.StatusBadRequest, fmt.Errorf("解析上传表单失败: %w", err))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			s.writeAPIError(w, r, http.StatusBadRequest, errors.New("缺少 file 字段"))
			return
		}
		defer file.Close()
		reader = file
	}

	tmpDir := os.TempDir()
	if dataDir := s.resolveBackupDataDir(); dataDir != "" {
		candidate := filepath.Join(dataDir, ".backup-tmp")
		if err := os.MkdirAll(candidate, 0o700); err == nil {
			_ = os.Chmod(candidate, 0o700)
			tmpDir = candidate
		}
	}
	tmpFile, err := os.CreateTemp(tmpDir, "verify-*.db")
	if err != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, fmt.Errorf("创建校验临时文件: %w", err))
		return
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}()
	_ = os.Chmod(tmpPath, 0o600)

	written, err := io.Copy(tmpFile, reader)
	closeErr := tmpFile.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeAPIError(w, r, http.StatusRequestEntityTooLarge, errors.New("备份文件超过 128MB 上限"))
			return
		}
		s.writeAPIError(w, r, http.StatusBadRequest, fmt.Errorf("读取备份内容失败: %w", err))
		return
	}
	if closeErr != nil {
		s.writeAPIError(w, r, http.StatusInternalServerError, closeErr)
		return
	}
	if written == 0 {
		s.writeAPIError(w, r, http.StatusBadRequest, errors.New("备份内容为空"))
		return
	}

	res, err := store.ValidateBackupFile(r.Context(), tmpPath, store.RequiredBackupTables)
	if err != nil && res.Integrity == "" {
		res.Integrity = err.Error()
	}
	_ = m
	restoreHint := "subforge restore -db <data-dir>/subforge.db -from <backup.db>"

	s.writeJSON(w, http.StatusOK, map[string]any{
		"ok":             res.OK,
		"integrity":      res.Integrity,
		"schema_version": res.SchemaVersion,
		"missing_tables": res.MissingTables,
		"restore_hint":   restoreHint,
	})
}
