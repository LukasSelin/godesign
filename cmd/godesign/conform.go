package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/gowl/lint"
	"github.com/LukasSelin/gowl/owl"
)

// designDir is where a module that keeps its plans in the repository has them,
// next to its go.mod; the others are in the store, see specs.go. A plan
// describes one change and goes through review with it. Once merged it is part
// of the base, so it stops being checked: it records a decision rather than
// promising that the code will always look that way.
const designDir = "design"

// planReview is what checking a plan found.
type planReview struct {
	root, file    string
	label, commit string
	before        *owl.Ontology
	delta         gocode.Delta
	// invariants are the files the plan was also checked against, and checked
	// counts their rules.
	invariants []string
	checked    int
}

// reviewPlan checks a plan before any of it is built, by reading the module at
// the base as though the plan were already code. See gocode.ReviewPlan.
func reviewPlan(root, base, invFile, file string) (planReview, error) {
	rev, label := resolveBase(root, base)
	commit, before, err := buildAt(root, rev)
	if err != nil {
		return planReview{}, err
	}
	plan, err := loadPlan(file, before)
	if err != nil {
		return planReview{}, err
	}
	r := planReview{root: root, file: file, label: label, commit: commit, before: before,
		delta: gocode.ReviewPlan(plan, before)}

	// The invariants, read against the module as though the plan were built.
	inv, paths, err := loadInvariants(root, invFile, before)
	if err != nil {
		return planReview{}, err
	}
	if inv != nil {
		known, err := knownPackages(root, before, plan)
		if err != nil {
			return planReview{}, err
		}
		ri := gocode.ReviewInvariants(inv, plan, before, known)
		r.invariants, r.checked = paths, ri.Checked
		r.delta.Findings = gocode.SortFindings(append(r.delta.Findings, ri.Findings...))
	}
	return r, nil
}

func (r planReview) doc(threshold lint.Severity) planDoc {
	return planDoc{
		Design:            filepath.ToSlash(r.file),
		Invariants:        joinPaths(r.invariants),
		InvariantsChecked: r.checked,
		sprawlDoc:         sprawlJSON(filepath.ToSlash(r.root), r.label, r.commit, r.before, r.delta, r.delta.Findings, 0, threshold),
	}
}

// cmdPlan is godesign plan. See reviewPlan.
func cmdPlan(args []string) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	base := fs.String("base", "", "the commit to plan against (default: where this branch left the default branch)")
	invFile := fs.String("invariants", "", "the invariants to check the plan against (default: design/invariants.ofn and the stored ones, if there are any)")
	failOn := fs.String("fail-on", "error", "lowest severity that fails the run: info, warning or error")
	jsonOut := fs.Bool("json", false, "write one JSON object to stdout instead of text")
	files, err := parseArgs(fs, args)
	if err != nil {
		return exitProblem
	}
	if len(files) < 1 || len(files) > 2 {
		fmt.Fprintln(os.Stderr, "godesign plan: need a plan file, and at most one module directory")
		return exitProblem
	}
	root := "."
	if len(files) == 2 {
		root = files[1]
	}
	if isInvariants(files[0]) {
		fmt.Fprintf(os.Stderr, "godesign plan: %s holds the invariants, not a plan; godesign invariants checks it\n", filepath.ToSlash(files[0]))
		return exitProblem
	}

	threshold, err := lint.ParseSeverity(*failOn)
	if err != nil {
		return failWith(*jsonOut, err)
	}
	file, err := specFile(root, files[0])
	if err != nil {
		return failWith(*jsonOut, err)
	}
	r, err := reviewPlan(root, *base, *invFile, file)
	if err != nil {
		return failWith(*jsonOut, err)
	}

	if *jsonOut {
		writeJSON(r.doc(threshold))
	} else {
		if len(r.invariants) > 0 {
			fmt.Printf("checked against %s: %d rule(s)\n", joinPaths(r.invariants), r.checked)
		}
		printSprawl(r.label, r.commit, r.before, r.delta, r.delta.Findings, 0)
	}
	if worst, any := lint.MaxSeverity(r.delta.Findings); any && worst >= threshold {
		return exitFailed
	}
	return exitOK
}

// conformReview is what comparing the code with its plans found.
type conformReview struct {
	root, label, commit string
	// paths are the plans compared with the code. landed are the stored plans
	// for this change left out because the base already has all they name.
	paths, landed []string
	after         *owl.Ontology
	result        gocode.Conformance
}

// reviewConform compares a module's code with the plans for a change: the ones
// named, or else the ones changePlans finds. See gocode.Conform.
func reviewConform(root, base string, named []string) (conformReview, error) {
	// The working tree first: when it does not build, there is no point
	// copying out the base.
	after, err := gocode.Build(root)
	if err != nil {
		return conformReview{}, err
	}
	rev, label := resolveBase(root, base)
	commit, before, err := buildAt(root, rev)
	if err != nil {
		return conformReview{}, err
	}

	r := conformReview{root: root, label: label, commit: commit, paths: named, after: after}
	plan := owl.New("")
	if len(named) == 0 {
		inRepo, stored, err := changePlans(root, rev)
		if err != nil {
			return conformReview{}, err
		}
		r.paths = inRepo
		for _, p := range stored {
			one, err := loadPlan(p, after)
			if err != nil {
				return conformReview{}, err
			}
			// Git drops a merged plan from design/'s changes. The store cannot
			// see a merge, but it comes to the same: what the plan promised is
			// in the base.
			if len(gocode.Conform(one, before, before).Findings) == 0 {
				r.landed = append(r.landed, p)
				continue
			}
			r.paths = append(r.paths, p)
		}
	}
	for _, p := range r.paths {
		one, err := loadPlan(p, after)
		if err != nil {
			return conformReview{}, err
		}
		plan = gocode.Overlay(plan, one)
	}
	r.result = gocode.Conform(plan, before, after)
	return r, nil
}

func (r conformReview) doc(findings []lint.Finding, already int, threshold lint.Severity) conformDoc {
	return conformJSON(filepath.ToSlash(r.root), r.label, r.commit, r.paths, r.landed, r.after, r.result, findings, already, threshold)
}

// cmdConform is godesign conform. See reviewConform.
func cmdConform(args []string) int {
	fs := flag.NewFlagSet("conform", flag.ContinueOnError)
	base := fs.String("base", "", "the commit the change starts from (default: where this branch left the default branch)")
	failOn := fs.String("fail-on", "error", "lowest severity that fails the run: info, warning or error")
	seen := fs.String("seen", "", "leave out findings already listed in this file, and add the reported ones to it")
	jsonOut := fs.Bool("json", false, "write one JSON object to stdout instead of text")
	var named []string
	fs.Func("design", "a plan to check against, a file or the name of a stored one; may be repeated (default: the plans under design/ that differ from the base, and the stored ones for this branch)", func(s string) error {
		if isInvariants(s) {
			return fmt.Errorf("%s holds the invariants, not a plan; godesign invariants checks it", filepath.ToSlash(s))
		}
		named = append(named, s)
		return nil
	})
	dirs, err := parseArgs(fs, args)
	if err != nil {
		return exitProblem
	}
	if len(dirs) > 1 {
		fmt.Fprintln(os.Stderr, "godesign conform: need at most one module directory")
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
	for i, arg := range named {
		if named[i], err = specFile(root, arg); err != nil {
			return failWith(*jsonOut, err)
		}
	}
	r, err := reviewConform(root, *base, named)
	if err != nil {
		return failWith(*jsonOut, err)
	}
	findings, already := r.result.Findings, 0
	if *seen != "" {
		if findings, already, err = unseen(*seen, findings); err != nil {
			return failWith(*jsonOut, err)
		}
	}
	worst, any := lint.MaxSeverity(findings)
	failed := any && worst >= threshold

	if *jsonOut {
		writeJSON(r.doc(findings, already, threshold))
	} else {
		printConform(r, findings, already)
	}
	if failed {
		return exitFailed
	}
	return exitOK
}

func printConform(r conformReview, findings []lint.Finding, already int) {
	fmt.Printf("compared with %s (%s): %d plan(s), %d planned item(s) checked\n", r.label, shortCommit(r.commit), len(r.paths), r.result.Checked)
	if len(r.paths) > 0 {
		fmt.Printf("  %-10s %s\n", "plans:", joinPaths(r.paths))
	}
	if len(r.landed) > 0 {
		fmt.Printf("  %-10s %s (the base has all of it)\n", "landed:", joinPaths(r.landed))
	}
	if len(r.result.Unchecked) > 0 {
		iris := make([]string, len(r.result.Unchecked))
		for i, iri := range r.result.Unchecked {
			iris[i] = string(iri)
		}
		fmt.Printf("  %-10s %s (outside the module)\n", "unchecked:", strings.Join(iris, ", "))
	}
	fmt.Println()
	printFindings(findings, already)
}

// resolveBase turns the -base flag into a commit to compare with and a name to
// report it by. Without one it is where this branch left the default branch, so
// that a plan committed partway through a branch still counts. Outside any
// branch, or with no default branch to find, it is HEAD.
func resolveBase(dir, base string) (rev, label string) {
	if base != "" {
		return base, base
	}
	for _, ref := range []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"} {
		if commit, err := git(dir, "merge-base", "HEAD", ref); err == nil && commit != "" {
			return commit, ref + " merge-base"
		}
	}
	return "HEAD", "HEAD"
}

// changedDesigns lists the plans under dir/design that differ from rev, tracked
// or not, leaving out any the change deletes, and the invariants, which are not
// a plan.
func changedDesigns(dir, rev string) ([]string, error) {
	tracked, err := git(dir, "diff", "--name-only", "--relative", "--diff-filter=d", rev, "--", designDir)
	if err != nil {
		return nil, err
	}
	untracked, err := git(dir, "ls-files", "--others", "--exclude-standard", "--", designDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range strings.Fields(tracked + "\n" + untracked) {
		if strings.EqualFold(filepath.Ext(name), ".ofn") && !isInvariants(name) {
			out = append(out, filepath.Join(dir, filepath.FromSlash(name)))
		}
	}
	sort.Strings(out)
	return out, nil
}

// loadPlan reads a plan and makes sure it is about this module. See parseSpec.
func loadPlan(path string, module *owl.Ontology) (*owl.Ontology, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseSpec(filepath.ToSlash(path), data, module.IRI)
}
