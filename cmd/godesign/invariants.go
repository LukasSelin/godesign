package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/gowl/lint"
	"github.com/LukasSelin/gowl/owl"
)

// invariantsFile is where, under design/ or in the store, a module keeps the
// rules its code holds on every change. Unlike a plan it is never retired: it is checked
// whenever the code changes, and whenever it does.
const invariantsFile = "invariants.ofn"

// isInvariants reports whether path names an invariants file rather than a plan.
func isInvariants(path string) bool {
	return strings.EqualFold(filepath.Base(path), invariantsFile)
}

// loadInvariants reads the invariants for the module in root: the file named
// by -invariants or -file, or else design/invariants.ofn and the ones in the
// store, whichever there are. With both, the rules of both hold, since leaving
// one file out would quietly stop checking its rules. It returns a nil ontology
// when there are none to check.
func loadInvariants(root, named string, module *owl.Ontology) (*owl.Ontology, []string, error) {
	paths := []string{named}
	if named == "" {
		var err error
		if paths, err = invariantsFiles(root); err != nil {
			return nil, nil, err
		}
	}
	var inv *owl.Ontology
	for _, path := range paths {
		one, err := loadPlan(path, module)
		if err != nil {
			return nil, nil, err
		}
		if inv == nil {
			inv = one
		} else {
			inv = gocode.Overlay(inv, one)
		}
	}
	return inv, paths, nil
}

// knownPackages lists the packages from outside the code that invariants may
// name: the standard library, the module's dependencies, and every package the
// given plans name, which may not be written yet.
func knownPackages(root string, module *owl.Ontology, plans ...*owl.Ontology) ([]owl.NamedIndividual, error) {
	paths, err := gocode.KnownPackages(root)
	if err != nil {
		return nil, err
	}
	out := make([]owl.NamedIndividual, 0, len(paths))
	for _, p := range paths {
		out = append(out, gocode.PackageIndividual(module, p))
	}
	for _, plan := range plans {
		out = append(out, plan.Individuals()...)
	}
	return out, nil
}

// invariantsReview is what checking the code against its invariants found. A
// module without any has no files, and module stands in for the invariants.
type invariantsReview struct {
	root   string
	files  []string
	inv    *owl.Ontology
	result gocode.Conformance
}

// reviewInvariants checks a module's code against its invariants, as it stands
// in the working tree. See gocode.CheckInvariants.
func reviewInvariants(root, file string) (invariantsReview, error) {
	module, err := gocode.Build(root)
	if err != nil {
		return invariantsReview{}, err
	}
	inv, paths, err := loadInvariants(root, file, module)
	if err != nil {
		return invariantsReview{}, err
	}
	if inv == nil {
		return invariantsReview{root: root, inv: module}, nil
	}

	// A package a plan for this change names may not be written yet, and the
	// invariants already place it; that is not a misspelling.
	var plans []*owl.Ontology
	rev, _ := resolveBase(root, "")
	if inRepo, stored, err := changePlans(root, rev); err == nil {
		for _, p := range append(inRepo, stored...) {
			if plan, err := load(p); err == nil {
				plans = append(plans, plan)
			}
		}
	}
	known, err := knownPackages(root, module, plans...)
	if err != nil {
		return invariantsReview{}, err
	}
	return invariantsReview{root: root, files: paths, inv: inv,
		result: gocode.CheckInvariants(inv, module, known)}, nil
}

func (r invariantsReview) doc(findings []lint.Finding, already int, threshold lint.Severity) invariantsDoc {
	return invariantsJSON(filepath.ToSlash(r.root), joinPaths(r.files), r.inv, r.result, findings, already, threshold)
}

// cmdInvariants is godesign invariants. See reviewInvariants.
func cmdInvariants(args []string) int {
	fs := flag.NewFlagSet("invariants", flag.ContinueOnError)
	file := fs.String("file", "", "the invariants to check (default: design/invariants.ofn, and the stored ones)")
	failOn := fs.String("fail-on", "error", "lowest severity that fails the run: info, warning or error")
	seen := fs.String("seen", "", "leave out findings already listed in this file, and add the reported ones to it")
	jsonOut := fs.Bool("json", false, "write one JSON object to stdout instead of text")
	dirs, err := parseArgs(fs, args)
	if err != nil {
		return exitProblem
	}
	if len(dirs) > 1 {
		fmt.Fprintln(os.Stderr, "godesign invariants: need at most one module directory")
		return exitProblem
	}
	root := "."
	if len(dirs) == 1 {
		root = dirs[0]
	}

	threshold, err := lint.ParseSeverity(*failOn)
	if err != nil {
		return failWith(*jsonOut, err)
	}
	r, err := reviewInvariants(root, *file)
	if err != nil {
		return failWith(*jsonOut, err)
	}
	findings, already := r.result.Findings, 0
	if *seen != "" && len(r.files) > 0 {
		if findings, already, err = unseen(*seen, findings); err != nil {
			return failWith(*jsonOut, err)
		}
	}
	switch {
	case *jsonOut:
		writeJSON(r.doc(findings, already, threshold))
	case len(r.files) == 0:
		fmt.Printf("no invariants: %s does not exist, and the store has none for this module\n", filepath.ToSlash(filepath.Join(root, designDir, invariantsFile)))
	default:
		fmt.Printf("checked against %s: %d rule(s)\n\n", joinPaths(r.files), r.result.Checked)
		printFindings(findings, already)
	}
	if worst, any := lint.MaxSeverity(findings); any && worst >= threshold {
		return exitFailed
	}
	return exitOK
}
