package subforge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestManagerMaintenanceAndPatchAirport(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "maint.db")
	m, err := NewManagerWithDataDir(dbPath, dir)
	if err != nil {
		t.Fatalf("NewManagerWithDataDir: %v", err)
	}
	defer m.Close()
	ctx := context.Background()

	if m.DBPath() == "" {
		t.Fatal("DBPath should not be empty")
	}
	if err := m.CheckpointWAL(ctx); err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	if ver, err := m.SchemaVersion(ctx); err != nil || ver < 1 {
		t.Fatalf("SchemaVersion: ver=%d err=%v", ver, err)
	}
	if ok, details, err := m.IntegrityCheck(ctx); err != nil || !ok {
		t.Fatalf("IntegrityCheck: ok=%v details=%v err=%v", ok, details, err)
	}
	if _, err := m.ListSubArtifactsMeta(ctx); err != nil {
		t.Fatalf("ListSubArtifactsMeta: %v", err)
	}
	if _, err := m.ListSourceCacheMeta(ctx); err != nil {
		t.Fatalf("ListSourceCacheMeta: %v", err)
	}
	if st, err := m.DBStats(ctx); err != nil || st.DBBytes <= 0 {
		t.Fatalf("DBStats: st=%+v err=%v", st, err)
	}
	if err := m.BackupTo(ctx, filepath.Join(dir, "out.db")); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}

	// DeleteSourceCache / PruneSourceCache
	if err := m.PutSourceCache(ctx, "https://orphan.example/sub", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteSourceCache(ctx, "https://orphan.example/sub"); err != nil {
		t.Fatalf("DeleteSourceCache: %v", err)
	}
	if err := m.PutSourceCache(ctx, "https://orphan2.example/sub", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if n, err := m.PruneSourceCache(ctx); err != nil || n != 1 {
		t.Fatalf("PruneSourceCache: n=%d err=%v", n, err)
	}

	// PatchAirport: partial update, full update, pipeline set/clear, validation error, missing ID
	a, err := m.AddAirport(ctx, "A1", "https://a1.example/sub", "r1", true)
	if err != nil {
		t.Fatal(err)
	}
	newName := "A1-renamed"
	newURL := "https://a1-new.example/sub"
	newRem := "r2"
	newEn := false
	newPol := AirportFailureError
	newOut := "direct"
	newPipe := "pipe1"
	updated, err := m.PatchAirport(ctx, a.ID, AirportPatch{
		Name:            &newName,
		SubscriptionURL: &newURL,
		Remarks:         &newRem,
		Enabled:         &newEn,
		FailurePolicy:   &newPol,
		OutboundNode:    &newOut,
		Pipeline:        &newPipe,
	})
	if err != nil {
		t.Fatalf("PatchAirport full: %v", err)
	}
	if updated.Name != newName || updated.SubscriptionURL != newURL || updated.Enabled || updated.Pipeline != newPipe {
		t.Fatalf("unexpected updated airport: %+v", updated)
	}
	emptyPipe := ""
	cleared, err := m.PatchAirport(ctx, a.ID, AirportPatch{Pipeline: &emptyPipe})
	if err != nil || cleared.Pipeline != "" {
		t.Fatalf("clear pipeline failed: %+v err=%v", cleared, err)
	}
	badPol := "invalid-policy"
	if _, err := m.PatchAirport(ctx, a.ID, AirportPatch{FailurePolicy: &badPol}); err == nil {
		t.Fatal("invalid failure_policy should error")
	}
	badOut := "not-a-node"
	if _, err := m.PatchAirport(ctx, a.ID, AirportPatch{OutboundNode: &badOut}); err == nil {
		t.Fatal("invalid outbound_node should error")
	}
	if _, err := m.PatchAirport(ctx, 99999, AirportPatch{Name: &newName}); err == nil {
		t.Fatal("missing airport should error")
	}
	// 无字段变更的 PatchAirport 不触发错误。
	if same, err := m.PatchAirport(ctx, a.ID, AirportPatch{}); err != nil || same.ID != a.ID {
		t.Fatalf("empty PatchAirport: %+v err=%v", same, err)
	}
}
