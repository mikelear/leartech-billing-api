package chart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THE INDEX MUST BE PARTIAL. This is the half no handler test can reach.
//
// UNIQUE (tenant_id, cluster_name) counted ” as a value, so the first unnamed order
// (a new purchase: the cluster is named at setup, after payment) took the slot for
// every later one. The next "continue to payment" answered 500 `create order` —
// measured on the build cluster, 2026-12-04, order 5e36a8bd blocking the tenant.
//
// A source assertion is weak on its own, which is why the handler tests beside it
// assert the application half and the migration was verified against the live
// database (two unnamed orders inserted, a duplicate named one refused). What this
// test stops is the regression: someone "simplifying" the WHERE away, or a later
// migration re-adding the full constraint.
//
// proven-by: TestMigration0002MakesTheClusterIndexPartial
func TestMigration0002MakesTheClusterIndexPartial(t *testing.T) {
	p := filepath.Join("..", "..", "migrations", "0002_unnamed_orders.sql")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	body := string(b)

	if !strings.Contains(body, "WHERE cluster_name <> ''") {
		t.Fatal("0002 no longer declares the index as PARTIAL. Without the WHERE, an " +
			"unnamed order (cluster_name = '') occupies the slot and every later purchase " +
			"for that tenant fails with 500 `create order`.")
	}
	if !strings.Contains(body, "DROP CONSTRAINT orders_tenant_id_cluster_name_key") {
		t.Fatal("0002 no longer drops the full constraint; it and the partial index would " +
			"both apply, and the constraint still refuses the second unnamed order.")
	}
	// Only the UP half: the +goose Down restores the old constraint on rollback, and
	// that is correct — asserting on the whole file would forbid the rollback.
	up := body
	if i := strings.Index(body, "-- +goose Down"); i >= 0 {
		up = body[:i]
	}
	for _, line := range strings.Split(up, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.Contains(trimmed, "ADD CONSTRAINT") && strings.Contains(trimmed, "UNIQUE") {
			t.Fatalf("the UP half of 0002 adds a UNIQUE constraint back: %s", trimmed)
		}
	}
}
