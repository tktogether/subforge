package subforge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tktogether/subforge/internal/manifest"
)

// TestValidateRuleSourceName 覆盖 API 预校验使用的导出名称校验包装。
func TestValidateRuleSourceName(t *testing.T) {
	if err := ValidateRuleSourceName("valid-name"); err != nil {
		t.Fatalf("合法名称不应报错: %v", err)
	}
	if err := ValidateRuleSourceName("airport-x"); err == nil || !strings.Contains(err.Error(), "规则源名称") {
		t.Fatalf("保留前缀应报规则源名称错误: %v", err)
	}
}

// TestWrapRuleSourceEditError 覆盖清单内部错误转哨兵与普通参数错误透传两个分支。
func TestWrapRuleSourceEditError(t *testing.T) {
	internalErr := fmt.Errorf("%w: boom", manifest.ErrEditSourceInternal)
	wrapped := wrapRuleSourceEditError(internalErr)
	if !errors.Is(wrapped, ErrRuleSourceRenameInternal) {
		t.Fatalf("内部错误应包装为规则源内部失败: %v", wrapped)
	}

	plain := errors.New("参数错误")
	if got := wrapRuleSourceEditError(plain); got != plain {
		t.Fatalf("普通错误应原样返回: %v", got)
	}
}

// TestLockRuleSourcesHonorsCanceledContext 覆盖等待写锁期间 ctx 取消的分支。
func TestLockRuleSourcesHonorsCanceledContext(t *testing.T) {
	m := newTestManager(t)
	m.ruleSourcesMu.Lock()
	defer m.ruleSourcesMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := m.lockRuleSources(ctx)
	if !errors.Is(err, ErrRuleSourcesBusy) || !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx 取消应返回 busy 且保留 canceled，实际 %v", err)
	}
}
