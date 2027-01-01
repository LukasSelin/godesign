package specstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// open makes a module with the given path and a store of its own, and opens it.
func open(t *testing.T, path string) Module {
	t.Helper()
	t.Setenv(EnvDir, t.TempDir())
	return openIn(t, path)
}

// openIn opens a module in the store the test already has.
func openIn(t *testing.T, path string) Module {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+path+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func save(t *testing.T, m Module, name, branch, src string) Plan {
	t.Helper()
	p, err := m.SavePlan(name, branch, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSavingIsWhatMakesAModuleExist(t *testing.T) {
	m := open(t, "example.com/shop")
	if m.Exists() {
		t.Error("opening a module should not put it in the store")
	}
	if plans, err := m.Plans(); err != nil || len(plans) != 0 {
		t.Errorf("plans = %v, %v", plans, err)
	}
	p := save(t, m, "holdings", "feature", "one")
	if !m.Exists() || p.Branch != "feature" || p.Retired || read(t, p.File) != "one" {
		t.Errorf("exists = %v, plan = %+v", m.Exists(), p)
	}

	// Every clone of the module finds the same specs.
	again := openIn(t, "example.com/shop")
	if plans, err := again.Plans(); err != nil || len(plans) != 1 || plans[0] != p {
		t.Errorf("plans = %v, %v", plans, err)
	}
}

func TestModulesDoNotHoldEachOther(t *testing.T) {
	outer := open(t, "example.com/shop")
	save(t, outer, "a", "", "outer")
	inner := openIn(t, "example.com/shop/a")
	if inner.Exists() {
		t.Error("a module under another's path is another module")
	}
	save(t, inner, "b", "", "inner")
	if plans, _ := outer.Plans(); len(plans) != 1 || plans[0].Name != "a" {
		t.Errorf("outer plans = %v", plans)
	}
}

func TestSavePlanKeepsOtherChangesPlans(t *testing.T) {
	m := open(t, "example.com/shop")
	save(t, m, "holdings", "", "one")
	// Planned on the default branch, then saved again on the change's own.
	if p := save(t, m, "holdings", "feature", "two"); p.Branch != "feature" || read(t, p.File) != "two" {
		t.Errorf("plan = %+v", p)
	}

	for _, branch := range []string{"other", ""} {
		_, err := m.SavePlan("holdings", branch, []byte("three"))
		if err == nil || !strings.Contains(err.Error(), "for branch feature") {
			t.Errorf("on %q: err = %v, want a refusal naming the branch", branch, err)
		}
	}
	if _, err := m.Retire("holdings"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SavePlan("holdings", "feature", []byte("three")); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Errorf("err = %v, want a refusal to replace a retired plan", err)
	}
	if p, _ := m.Plan("holdings"); read(t, p.File) != "two" {
		t.Error("a refused save changed the plan")
	}

	if p, err := m.Activate("holdings", "other"); err != nil || p.Retired || p.Branch != "other" {
		t.Errorf("activated = %+v, %v", p, err)
	}
	save(t, m, "holdings", "other", "three")
}

func TestFor(t *testing.T) {
	for _, c := range []struct {
		plan   Plan
		branch string
		want   bool
	}{
		{Plan{Branch: "a"}, "a", true},
		{Plan{Branch: "a"}, "b", false},
		{Plan{Branch: "a"}, "", false},
		{Plan{}, "a", true},
		{Plan{}, "", true},
		{Plan{Branch: "a", Retired: true}, "a", false},
		{Plan{Retired: true}, "", false},
	} {
		if got := c.plan.For(c.branch); got != c.want {
			t.Errorf("%+v.For(%q) = %v", c.plan, c.branch, got)
		}
	}
}

func TestRetireKeepsTheBranch(t *testing.T) {
	m := open(t, "example.com/shop")
	save(t, m, "holdings", "feature", "one")
	if p, err := m.Retire("holdings"); err != nil || !p.Retired || p.Branch != "feature" {
		t.Errorf("retired = %+v, %v", p, err)
	}
	for name, f := range map[string]func() (Plan, error){
		"retire":   func() (Plan, error) { return m.Retire("none") },
		"activate": func() (Plan, error) { return m.Activate("none", "") },
	} {
		if _, err := f(); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: err = %v, want fs.ErrNotExist", name, err)
		}
	}
}

func TestInvariantsAreNotAPlan(t *testing.T) {
	m := open(t, "example.com/shop")
	if _, ok := m.Invariants(); ok {
		t.Error("there are none yet")
	}
	file, err := m.SaveInvariants([]byte("rules"))
	if err != nil || read(t, file) != "rules" {
		t.Errorf("file = %s, %v", file, err)
	}
	if got, ok := m.Invariants(); !ok || got != file {
		t.Errorf("invariants = %s, %v", got, ok)
	}
	if plans, err := m.Plans(); err != nil || len(plans) != 0 {
		t.Errorf("plans = %v, %v", plans, err)
	}
	for _, name := range []string{"invariants", "Invariants"} {
		if _, err := m.SavePlan(name, "", nil); err == nil {
			t.Errorf("%s was saved as a plan", name)
		}
	}
}

// The files are plain, and one copied in by hand is a plan like any other.
func TestAFileCopiedInIsAPlanForAnyBranch(t *testing.T) {
	m := open(t, "example.com/shop")
	save(t, m, "a", "feature", "one")
	for _, name := range []string{"b.ofn", "notes.txt", ".hidden.ofn"} {
		if err := os.WriteFile(filepath.Join(m.Dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plans, err := m.Plans()
	if err != nil || len(plans) != 2 || plans[1].Name != "b" || !plans[1].For("any") {
		t.Errorf("plans = %+v, %v", plans, err)
	}
}

func TestNamesStayInTheStore(t *testing.T) {
	m := open(t, "example.com/shop")
	for _, name := range []string{"", ".", "..", "../a", `..\a`, "a/b", "/a", ".a", "a b", "a:b"} {
		if _, err := m.SavePlan(name, "", []byte("x")); err == nil {
			t.Errorf("%q was accepted as a name", name)
		}
	}
	if m.Exists() {
		t.Error("a refused name wrote something")
	}

	root := t.TempDir()
	for _, path := range []string{"..", "."} {
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+path+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := Open(root); err == nil {
			t.Errorf("module %s: opened %s", path, got.Dir)
		}
	}
}

func TestNothingIsLeftBehindByASave(t *testing.T) {
	m := open(t, "example.com/shop")
	save(t, m, "a", "", "one")
	save(t, m, "a", "", "two")
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "a.json a.ofn" {
		t.Errorf("files = %s", got)
	}
}
