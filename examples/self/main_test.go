package main

import (
	"os"
	"strings"
	"testing"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/godesign/internal/specstore"
	"github.com/LukasSelin/gowl/lint"
	"github.com/LukasSelin/gowl/owl"
)

// The committed godesign.ofn must be what the generator produces from the code as
// it is now. A change to an exported type, a doc comment or an import shows up
// here; regenerate with:
//
//	go run ./examples/self > examples/self/godesign.ofn
func TestCommittedOntologyIsCurrent(t *testing.T) {
	o, err := gocode.BuildPrefixed("../..", pkgPrefix)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("godesign.ofn")
	if err != nil {
		t.Fatal(err)
	}
	got := o.Functional()
	if strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		t.Fatal("examples/self/godesign.ofn is stale; regenerate with: go run ./examples/self > examples/self/godesign.ofn")
	}
	if _, err := owl.ParseFunctionalString(got); err != nil {
		t.Fatalf("generated document does not parse back: %v", err)
	}
}

// The repository's own linter holds the repository's own description to its
// default rules: nothing at warning or above. The info-level orphan-class
// findings are expected — they are the types that satisfy no interface of the
// module, such as the builders and option structs.
func TestSelfLintsClean(t *testing.T) {
	o, err := gocode.BuildPrefixed("../..", pkgPrefix)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range lint.Run(o, lint.Default()) {
		if f.Severity >= lint.Warning {
			t.Errorf("%s: %s: %s", f.Severity, f.Rule, f.Message)
		}
	}
}

// godesign keeps its invariants on every change: its layers, and effects at the
// edges. They are in the spec store and not in this repository, so this test
// checks them on a machine that has them, and has nothing to check on any other,
// a CI runner included. In a Claude Code session the invariants-check hook runs
// them as well.
func TestOwnInvariantsHold(t *testing.T) {
	m, err := specstore.Open("../..")
	if err != nil {
		t.Skipf("no spec store: %v", err)
	}
	file, ok := m.Invariants()
	if !ok {
		t.Skipf("the spec store has no invariants for %s", m.Path)
	}
	o, err := gocode.BuildPrefixed("../..", pkgPrefix)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := owl.ParseFunctionalString(string(src))
	if err != nil {
		t.Fatal(err)
	}
	paths, err := gocode.KnownPackages("../..")
	if err != nil {
		t.Fatal(err)
	}
	var known []owl.NamedIndividual
	for _, p := range paths {
		known = append(known, gocode.PackageIndividual(o, p))
	}
	c := gocode.CheckInvariants(inv, o, known)
	for _, f := range c.Findings {
		t.Errorf("%s: %s: %s", f.Severity, f.Rule, f.Message)
	}
	if c.Checked == 0 {
		t.Error("no rule was checked")
	}
}
