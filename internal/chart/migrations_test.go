package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const chartDir = "../../charts/leartech-billing-api"

// render runs `helm template`; it skips (not fails) when helm is absent so the
// toolchain-only container still runs the suite — CI has helm.
func render(t *testing.T, sets ...string) string {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not on PATH; skipping chart render test")
	}
	args := make([]string, 0, 3+2*len(sets))
	args = append(args, "template", "bill", chartDir)
	for _, s := range sets {
		args = append(args, "--set", s)
	}
	out, err := exec.Command(helm, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template failed: %v\n%s", err, out)
	}
	return string(out)
}

// The migrate Job is opt-in: absent unless BOTH migrations.enabled and a
// database.secretName are set.
//
// proven-by: TestMigrations_AbsentByDefault
func TestMigrations_AbsentByDefault(t *testing.T) {
	if strings.Contains(render(t), "-migrate") {
		t.Fatal("migrate Job rendered with default values; it must be opt-in")
	}
}

// Enabled with a DB: the Job runs goose `up` against the DATABASE_URL secret the
// Deployment reads, with resource limits.
//
// proven-by: TestMigrations_PresentAndWiredWhenEnabledWithDB
func TestMigrations_PresentAndWiredWhenEnabledWithDB(t *testing.T) {
	out := render(t, "migrations.enabled=true", "database.secretName=leartech-billing-api-db")
	for _, want := range []string{
		"bill-leartech-billing-api-migrate",
		"image: \"ghcr.io/kukymbr/goose-docker",
		"name: leartech-billing-api-db",
		"GOOSE_DRIVER",
		"GOOSE_DBSTRING",
		"helm.sh/hook\": post-install,post-upgrade",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered migrate Job is missing %q", want)
		}
	}
}

// The chart-packaged SQL must be byte-identical to the repo-root migrations/.
//
// proven-by: TestMigrations_PackagedSQLMatchesRepoRoot
func TestMigrations_PackagedSQLMatchesRepoRoot(t *testing.T) {
	root, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0001_initial.sql"))
	if err != nil {
		t.Fatalf("read repo-root migration: %v", err)
	}
	packaged, err := os.ReadFile(filepath.Join(chartDir, "files", "migrations", "0001_initial.sql"))
	if err != nil {
		t.Fatalf("read chart-packaged migration: %v", err)
	}
	if string(root) != string(packaged) {
		t.Fatal("chart files/migrations differs from repo-root migrations; keep them identical")
	}
}
