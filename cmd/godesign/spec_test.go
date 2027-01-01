package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// savePlan stores a plan with the command, for the branch checked out in dir.
func savePlan(t *testing.T, dir, name, content string) {
	t.Helper()
	runOK(t, "spec", "save", name, write(t, name+".ofn", content), dir)
}

// runOK runs a command that has to succeed and returns what it printed.
func runOK(t *testing.T, args ...string) string {
	t.Helper()
	out, code := capture(t, func() int { return run(args) })
	if code != exitOK {
		t.Fatalf("%s: exit = %d, want 0\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

// contains checks a command's output for each of the texts wanted.
func contains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output should contain %q:\n%s", want, out)
		}
	}
}

// onMain puts storeRepo's commit on main, whatever git names a first branch.
func onMain(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "branch", "-M", "main")
}

// The point of the store: the change is held to its plan, and the repository
// never sees one.
func TestConformReadsStoredPlans(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	savePlan(t, dir, "holdings", holdingsPlan)

	contains(t, runOK(t, "conform", "-fail-on", "info", dir), "1 plan(s), 6 planned item(s) checked", "holdings.ofn", "no findings")
	if out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output(); err != nil || strings.Contains(string(out), ".ofn") {
		t.Errorf("git status = %s, %v: the repository should not hold the plan", out, err)
	}

	// On another branch, it is another change's.
	gitIn(t, dir, "checkout", "-q", "-b", "other")
	out, code := capture(t, func() int { return run([]string{"conform", dir}) })
	if code != exitFailed || !strings.Contains(out, "0 plan(s)") {
		t.Errorf("exit = %d, want 1 with no plan for this branch\n%s", code, out)
	}
	contains(t, runOK(t, "spec", "list", dir), "branch: other", "plan holdings (active, for branch feature, which is not checked out)")
	// Until it is taken over, or named.
	runOK(t, "conform", "-design", "holdings", dir)
	contains(t, runOK(t, "spec", "activate", "holdings", dir), "plan holdings (active, for branch other)")
	runOK(t, "conform", dir)
}

// An agent plans and codes on the default branch and makes a branch only to
// commit. The plan has to follow.
func TestAPlanSavedOnTheDefaultBranchFollowsTheChange(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	savePlan(t, dir, "holdings", holdingsPlan)
	contains(t, runOK(t, "conform", dir), "1 plan(s)")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	contains(t, runOK(t, "conform", dir), "1 plan(s)")
}

// Once the change is merged the plan stops counting, without anyone saying so.
func TestAStoredPlanLands(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	savePlan(t, dir, "holdings", holdingsPlan)
	gitIn(t, dir, "commit", "-q", "-a", "-m", "holdings")

	contains(t, runOK(t, "conform", dir), "0 plan(s)", "landed:", "holdings.ofn")
	doc := decode[conformDoc](t, runOK(t, "conform", "-json", dir))
	if len(doc.Designs) != 0 || len(doc.Landed) != 1 {
		t.Errorf("designs = %v, landed = %v", doc.Designs, doc.Landed)
	}

	// A later change may take away what it added.
	if err := os.WriteFile(filepath.Join(dir, "store.go"), []byte(storeBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	contains(t, runOK(t, "conform", dir), "no findings")
}

func TestARetiredPlanDoesNotCount(t *testing.T) {
	dir := storeRepo(t)
	savePlan(t, dir, "holdings", holdingsPlan)
	contains(t, runOK(t, "spec", "retire", "holdings", dir), "plan holdings (retired)")
	if out, code := capture(t, func() int { return run([]string{"conform", dir}) }); code != exitFailed {
		t.Errorf("exit = %d, want 1: the plan was given up\n%s", code, out)
	}
}

// CI checks out a commit and no branch.
func TestBranchFromTheEnvironment(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	savePlan(t, dir, "holdings", holdingsPlan)
	gitIn(t, dir, "checkout", "-q", "--detach")
	if out, code := capture(t, func() int { return run([]string{"conform", dir}) }); code != exitFailed {
		t.Errorf("exit = %d, want 1: git cannot say which branch this is\n%s", code, out)
	}
	t.Setenv("GODESIGN_BRANCH", "feature")
	runOK(t, "conform", dir)
}

func TestPlanTakesAStoredName(t *testing.T) {
	dir := storeRepo(t)
	savePlan(t, dir, "holdings", holdingsPlan)
	contains(t, runOK(t, "plan", "holdings", dir), "same-shape-type: :store.Holding")
	if out, code := capture(t, func() int { return run([]string{"plan", "none", dir}) }); code != exitProblem || !strings.Contains(out, `no plan "none"`) {
		t.Errorf("exit = %d, want 2\n%s", code, out)
	}
}

func TestSpecSaveRefuses(t *testing.T) {
	dir := storeRepo(t)
	for name, c := range map[string]struct{ spec, content, want string }{
		"does not parse":  {"bad", "this does not parse", "bad: owl:"},
		"wrong namespace": {"wrong", strings.ReplaceAll(holdingsPlan, "com/store#", "com/other#"), "Prefix(:=<https://example.com/store#>)"},
		"bad name":        {"../up", holdingsPlan, "cannot name a plan"},
	} {
		t.Run(name, func(t *testing.T) {
			file := write(t, "x.ofn", c.content)
			out, code := capture(t, func() int { return run([]string{"spec", "save", c.spec, file, dir}) })
			if code != exitProblem || !strings.Contains(out, c.want) {
				t.Errorf("exit = %d, want 2 and %q\n%s", code, c.want, out)
			}
		})
	}
	// Nothing was stored, so the module has not opted in.
	if out, code := capture(t, func() int { return run([]string{"spec", "dir", dir}) }); code != exitFailed {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}
}

func TestSpecShowIsWhatWasSaved(t *testing.T) {
	dir := storeRepo(t)
	savePlan(t, dir, "holdings", holdingsPlan)
	// A file's name does for the plan's.
	for _, name := range []string{"holdings", "holdings.ofn"} {
		if out := runOK(t, "spec", "show", name, dir); out != holdingsPlan {
			t.Errorf("show %s = %s", name, out)
		}
	}
	if got := strings.TrimSpace(runOK(t, "spec", "dir", dir)); filepath.Dir(got) != os.Getenv("GODESIGN_STORE") {
		t.Errorf("dir = %s", got)
	}
}

func TestSpecListJSON(t *testing.T) {
	dir := storeRepo(t)
	doc := decode[specsDoc](t, runOK(t, "spec", "list", "-json", dir))
	if doc.Module != "example.com/store" || doc.Specs == nil || len(doc.Specs) != 0 || doc.Design != "" {
		t.Errorf("doc = %+v, want an empty list and not null", doc)
	}
	savePlan(t, dir, "holdings", holdingsPlan)
	savePlan(t, dir, "invariants", storeInvariants)
	doc = decode[specsDoc](t, runOK(t, "spec", "list", "-json", dir))
	if len(doc.Specs) != 2 || doc.Specs[0].Kind != "invariants" || doc.Specs[1].Name != "holdings" || !doc.Specs[1].Applies {
		t.Errorf("specs = %+v", doc.Specs)
	}
}

func TestSpecUsageMistakes(t *testing.T) {
	dir := storeRepo(t)
	for _, args := range [][]string{
		{"spec"}, {"spec", "nonsense"}, {"spec", "show"}, {"spec", "save", "a"},
		{"spec", "list", dir, "extra"}, {"spec", "show", "a", dir, "extra"}, {"spec", "dir", "-json", dir},
		{"spec", "retire", "invariants", dir}, {"mcp", dir, "extra"},
	} {
		if out, code := capture(t, func() int { return run(args) }); code != exitProblem {
			t.Errorf("%v: exit = %d, want 2\n%s", args, code, out)
		}
	}
}

func TestStoredInvariants(t *testing.T) {
	dir := storeRepo(t)
	savePlan(t, dir, "invariants", storeInvariants)
	contains(t, runOK(t, "invariants", dir), "invariants.ofn: 1 rule(s)", "no findings")
	useOS(t, dir)
	out, code := capture(t, func() int { return run([]string{"invariants", dir}) })
	if code != exitFailed || !strings.Contains(out, "The store does no I/O") {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}

	// A plan is held to them too.
	savePlan(t, dir, "env", `Prefix(:=<https://example.com/store#>)
Ontology(<https://example.com/store/design/env>
    ObjectPropertyAssertion(:imports :package.example.com.store :package.os)
)
`)
	out, code = capture(t, func() int { return run([]string{"plan", "env", dir}) })
	if code != exitFailed || !strings.Contains(out, "invariant-violated: The store does no I/O") {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}
}

// With invariants in the repository and in the store, neither is dropped.
func TestInvariantsInBothPlacesBothHold(t *testing.T) {
	dir := storeRepo(t)
	putPlan(t, dir, "invariants.ofn", storeInvariants)
	savePlan(t, dir, "invariants", strings.NewReplacer(
		"The store does no I/O.", "The store does not fetch.", ":package.os)", ":package.net.http)").Replace(storeInvariants))
	out := runOK(t, "invariants", dir)
	contains(t, out, "2 rule(s)", "design/invariants.ofn, ")

	if err := os.WriteFile(filepath.Join(dir, "net.go"), []byte("package store\n\nimport \"net/http\"\n\nvar _ = http.Get\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return run([]string{"invariants", dir}) }); code != exitFailed || !strings.Contains(out, "The store does not fetch") {
		t.Errorf("exit = %d, want 1 from the stored rule\n%s", code, out)
	}
}

// Import moves a module's specs over with the standing git gave them.
func TestSpecImport(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	putPlan(t, dir, "invariants.ofn", storeInvariants)
	// Merged long ago, when the module had another name.
	old := strings.ReplaceAll(holdingsPlan, "example.com/store", "example.com/formerly")
	putPlan(t, dir, "old.ofn", old)
	gitIn(t, dir, "add", "design")
	gitIn(t, dir, "commit", "-q", "-m", "specs")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	putPlan(t, dir, "holdings.ofn", holdingsPlan)

	out := runOK(t, "spec", "import", dir)
	contains(t, out, "imported invariants", "imported plan old (retired)", "imported plan holdings (active, for branch feature)")
	if got := runOK(t, "spec", "show", "old", dir); got != old {
		t.Errorf("old = %s", got)
	}
	if mustRead(t, filepath.Join(dir, "design", "holdings.ofn")) != holdingsPlan {
		t.Error("import changed design/")
	}

	// A second import would replace what the store has, so it does nothing.
	if out, code := capture(t, func() int { return run([]string{"spec", "import", dir}) }); code != exitProblem || !strings.Contains(out, "already") {
		t.Errorf("exit = %d, want 2\n%s", code, out)
	}

	// Without design/ the checks go on as before.
	if err := os.RemoveAll(filepath.Join(dir, "design")); err != nil {
		t.Fatal(err)
	}
	contains(t, runOK(t, "conform", dir), "1 plan(s), 6 planned item(s) checked")
	contains(t, runOK(t, "invariants", dir), "1 rule(s)")
}

func TestSpecImportIsAllOrNothing(t *testing.T) {
	dir := storeRepo(t)
	putPlan(t, dir, "a.ofn", holdingsPlan)
	putPlan(t, dir, "b.ofn", "this does not parse")
	if out, code := capture(t, func() int { return run([]string{"spec", "import", dir}) }); code != exitProblem || !strings.Contains(out, "design/b.ofn") {
		t.Errorf("exit = %d, want 2 naming the file\n%s", code, out)
	}
	if doc := decode[specsDoc](t, runOK(t, "spec", "list", "-json", dir)); len(doc.Specs) != 0 {
		t.Errorf("specs = %+v, want none", doc.Specs)
	}
}
