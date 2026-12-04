package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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

// THE CHART PACKAGES EVERY MIGRATION, NOT ONLY THE FIRST ONE.
//
// The goose Job runs against the chart's own files/migrations/, while the schema is
// authored in the repo-root migrations/. Forgetting to copy one gives a release that
// reports success against a database still on the old shape — and a test that compared
// only 0001 could not see it.
//
// proven-by: TestMigrations_EveryRootMigrationIsPackagedIdentically
func TestMigrations_EveryRootMigrationIsPackagedIdentically(t *testing.T) {
	root := filepath.Join("..", "..", "migrations")
	packaged := filepath.Join(chartDir, "files", "migrations")

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("no .sql migrations in %s — this test would prove nothing", root)
	}

	for _, name := range names {
		want, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		got, err := os.ReadFile(filepath.Join(packaged, name))
		if err != nil {
			t.Fatalf("%s is in migrations/ and NOT in the chart's files/migrations/: the "+
				"goose Job runs against the chart's copy, so this migration would never be "+
				"applied while the release reported success", name)
		}
		if string(got) != string(want) {
			t.Fatalf("%s differs between migrations/ and the chart's copy; keep them "+
				"identical so what is reviewed is what is applied", name)
		}
	}

	// And nothing packaged without a source here: a stray file would run on every
	// install with no reviewed migration behind it.
	packed, err := os.ReadDir(packaged)
	if err != nil {
		t.Fatalf("read %s: %v", packaged, err)
	}
	for _, e := range packed {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, e.Name())); err != nil {
			t.Errorf("%s is packaged but has no source in migrations/ — an unreviewed "+
				"migration would run on every install", e.Name())
		}
	}
}
