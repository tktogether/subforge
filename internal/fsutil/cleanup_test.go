package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupTempDir(t *testing.T) {
	if n, err := CleanupTempDir(filepath.Join(t.TempDir(), "nope"), "subforge-", time.Hour); err != nil || n != 0 {
		t.Fatalf("missing dir: n=%d err=%v", n, err)
	}

	dir := t.TempDir()
	oldFile := filepath.Join(dir, "subforge-text-old")
	newFile := filepath.Join(dir, "subforge-text-new")
	otherFile := filepath.Join(dir, "other-old")
	oldSubDir := filepath.Join(dir, "subforge-self-old")

	_ = os.WriteFile(oldFile, []byte("old"), 0o600)
	_ = os.WriteFile(newFile, []byte("new"), 0o600)
	_ = os.WriteFile(otherFile, []byte("other"), 0o600)
	_ = os.Mkdir(oldSubDir, 0o700)
	_ = os.WriteFile(filepath.Join(oldSubDir, "a.txt"), []byte("x"), 0o600)

	oldTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)
	_ = os.Chtimes(otherFile, oldTime, oldTime)
	_ = os.Chtimes(oldSubDir, oldTime, oldTime)

	removed, err := CleanupTempDir(dir, "subforge-text-", time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("cleanup text: removed=%d err=%v, want 1", removed, err)
	}
	removed, err = CleanupTempDir(dir, "subforge-self-", time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("cleanup self: removed=%d err=%v, want 1", removed, err)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("new file should remain: %v", err)
	}
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatalf("other file should remain: %v", err)
	}
}
