package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func assertNoTmpFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") || strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
}

func TestWriteFileAtomic_Create(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")
	want := []byte("hello atomic\n")

	if err := WriteFileAtomic(path, want, 0o600, false); err != nil {
		t.Fatalf("WriteFileAtomic create: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("backup=false 不应生成 .bak, err=%v", err)
	}
	assertNoTmpFiles(t, dir)
}

func TestWriteFileAtomic_OverwriteAndBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(path, []byte("old-v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := WriteFileAtomic(path, []byte("new-v2"), 0o644, true); err != nil {
		t.Fatalf("WriteFileAtomic overwrite: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-v2" {
		t.Fatalf("got %q, want new-v2", got)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("应生成 .bak: %v", err)
	}
	if string(bak) != "old-v1" {
		t.Fatalf(".bak = %q, want old-v1", bak)
	}
	assertNoTmpFiles(t, dir)
}

func TestWriteFileAtomic_SymlinkPreserved(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(realDir, "target.yaml")
	if err := os.WriteFile(target, []byte("orig-target"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前环境不支持创建符号链接: %v", err)
	}

	if err := WriteFileAtomic(link, []byte("updated-target"), 0, true); err != nil {
		t.Fatalf("WriteFileAtomic symlink: %v", err)
	}

	linfo, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("Lstat link: %v", err)
	}
	if linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("写入后 link 不再是符号链接: mode=%v", linfo.Mode())
	}
	gotTarget, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotTarget) != "updated-target" {
		t.Fatalf("实际目标内容 = %q, want updated-target", gotTarget)
	}
	bak, err := os.ReadFile(link + ".bak")
	if err != nil {
		t.Fatalf("symlink 覆盖应生成 link.bak: %v", err)
	}
	if string(bak) != "orig-target" {
		t.Fatalf(".bak = %q, want orig-target", bak)
	}
	assertNoTmpFiles(t, dir)
	assertNoTmpFiles(t, realDir)
}

func TestWriteFileAtomic_PermInheritAndSet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 文件权限位仅在非 Windows 平台验证")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("v2"), 0, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %o, want 0600", info.Mode().Perm())
	}
	if err := WriteFileAtomic(path, []byte("v3"), 0o640, false); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("perm = %o, want 0640", info.Mode().Perm())
	}
	assertNoTmpFiles(t, dir)
}

func TestWriteFileAtomic_MissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "does-not-exist")
	path := filepath.Join(dir, "file.txt")
	if err := WriteFileAtomic(path, []byte("data"), 0o600, false); err == nil {
		t.Fatal("目标目录不存在应返回错误")
	}
}

func TestWriteFileAtomic_EmptyBackupNotCreatedOnNewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "brand-new.txt")
	if err := WriteFileAtomic(path, []byte("fresh"), 0o600, true); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("新建文件时不应生成 .bak, err=%v", err)
	}
	assertNoTmpFiles(t, dir)
}

func TestWriteDirectSyncAndIgnoreChmodErr(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "direct.txt")
	if err := writeDirectSync(path, []byte("hello-direct"), 0o600); err != nil {
		t.Fatalf("writeDirectSync: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "hello-direct" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if err := writeDirectSync(filepath.Join(dir, "missing", "x.txt"), []byte("x"), 0o600); err == nil {
		t.Fatal("missing parent should fail")
	}
	_ = ignoreChmodErr(os.ErrInvalid)
	_ = ignoreChmodErr(os.ErrPermission)
	if n, err := CleanupTempDir("", "x", 0); err != nil || n != 0 {
		t.Fatalf("empty dir cleanup: n=%d err=%v", n, err)
	}
	if !isBindMountRenameErr(syscall.EBUSY) || !isBindMountRenameErr(syscall.EXDEV) || isBindMountRenameErr(os.ErrPermission) {
		t.Fatal("isBindMountRenameErr unexpected result")
	}
	newPerm0 := filepath.Join(dir, "perm0.txt")
	if err := WriteFileAtomic(newPerm0, []byte("p"), 0, false); err != nil {
		t.Fatalf("WriteFileAtomic perm=0 new file: %v", err)
	}
	if _, err := CleanupTempDir(dir, "", 0); err != nil {
		t.Fatalf("CleanupTempDir empty prefix: %v", err)
	}
	notDir := filepath.Join(dir, "notadir.txt")
	_ = os.WriteFile(notDir, []byte("x"), 0o600)
	_, _ = CleanupTempDir(notDir, "", 0)
	if err := WriteFileAtomic(dir, []byte("x"), 0o600, false); err == nil {
		t.Fatal("WriteFileAtomic on directory should fail")
	}
}
