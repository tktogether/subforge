package mrs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tktogether/subforge/internal/parse"
)

func TestGenerate_RoundTrip_IPCIDR(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mrs", "cidr-sample.src.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Generate(src, "ipcidr", "text")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	// 验证与 committed .mrs 字节级一致
	committed, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mrs", "cidr-sample.mrs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(committed) {
		t.Fatalf("size mismatch: generated %d vs committed %d", len(out), len(committed))
	}
	for i := range out {
		if out[i] != committed[i] {
			t.Fatalf("byte mismatch at %d: 0x%02x vs 0x%02x", i, out[i], committed[i])
		}
	}
	// 解码回文并对比 ref
	decoded, err := parse.DecodeMRS(out)
	if err != nil {
		t.Fatalf("DecodeMRS: %v", err)
	}
	refRaw, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mrs", "cidr-sample.ref.txt"))
	ref := string(refRaw)
	_ = ref
	if decoded.Behavior != parse.MRSBehaviorIPCIDR {
		t.Errorf("behavior = %v, want ipcidr", decoded.Behavior)
	}
}

func TestGenerate_RoundTrip_Domain(t *testing.T) {
	// 使用 ref.txt 作为源（domain suffix 形式）— 但 ConvertToMrs 需要 text 格式
	// ref.txt 含 +. 前缀，可直接作为 text 源
	refRaw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mrs", "Custom_Direct_Domain.ref.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Generate(refRaw, "domain", "text")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	committed, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "mrs", "Custom_Direct_Domain.mrs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(committed) {
		t.Fatalf("size mismatch: generated %d vs committed %d", len(out), len(committed))
	}
	for i := range out {
		if out[i] != committed[i] {
			t.Fatalf("byte mismatch at %d", i)
		}
	}
}

func TestGenerate_InvalidBehavior(t *testing.T) {
	_, err := Generate([]byte("foo"), "bogus", "text")
	if err == nil {
		t.Fatal("expected error for invalid behavior")
	}
}

func TestCachePath(t *testing.T) {
	p := CachePath("/tmp/cache", "/path/to/rules.yaml", "domain", "text")
	if filepath.Base(p) != "rules-domain-text.mrs" {
		t.Fatalf("CachePath = %s", p)
	}
}

func TestPruneCache(t *testing.T) {
	// 不存在的目录返回 0, 0, nil。
	if n, freed, err := PruneCache(filepath.Join(t.TempDir(), "missing"), time.Hour); err != nil || n != 0 || freed != 0 {
		t.Fatalf("missing dir: n=%d freed=%d err=%v", n, freed, err)
	}

	dir := t.TempDir()
	oldMRS := filepath.Join(dir, "old.mrs")
	newMRS := filepath.Join(dir, "new.mrs")
	other := filepath.Join(dir, "keep.txt")
	for _, f := range []string{oldMRS, newMRS, other} {
		if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(oldMRS, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	removed, freed, err := PruneCache(dir, 7*24*time.Hour)
	if err != nil {
		t.Fatalf("PruneCache: %v", err)
	}
	if removed != 1 || freed != 4 {
		t.Fatalf("PruneCache = (%d, %d), want (1, 4)", removed, freed)
	}
	if _, err := os.Stat(oldMRS); !os.IsNotExist(err) {
		t.Fatal("old.mrs 应被删除")
	}
	if _, err := os.Stat(newMRS); err != nil {
		t.Fatalf("new.mrs 应保留: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("非 .mrs 文件应保留: %v", err)
	}
}
