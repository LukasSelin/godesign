package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/godesign/internal/specstore"
	"github.com/LukasSelin/gowl/owl"
)

// A module's specs, its plans and its invariants, are in design/, in the store
// outside the repository, or in both. This file finds them for the checks.

// envBranch names the environment variable that says which branch a stored plan
// is for when git cannot, as in CI, which checks out a commit and no branch.
const envBranch = "GODESIGN_BRANCH"

// changePlans lists the plans for the change in root: the files under design/
// that differ from rev, and the stored plans for the branch checked out.
func changePlans(root, rev string) (inRepo, stored []string, err error) {
	if inRepo, err = changedDesigns(root, rev); err != nil {
		return nil, nil, err
	}
	m, err := specstore.Open(root)
	if err != nil {
		return nil, nil, err
	}
	plans, err := m.Plans()
	if err != nil {
		return nil, nil, err
	}
	branch := changeBranch(root)
	for _, p := range plans {
		if p.For(branch) {
			stored = append(stored, p.File)
		}
	}
	return inRepo, stored, nil
}

// invariantsFiles lists the files holding the invariants of the module in root:
// design/invariants.ofn, the stored ones, both or neither.
func invariantsFiles(root string) ([]string, error) {
	var out []string
	path := filepath.Join(root, designDir, invariantsFile)
	if _, err := os.Stat(path); err == nil {
		out = append(out, path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	m, err := specstore.Open(root)
	if err != nil {
		return nil, err
	}
	if path, ok := m.Invariants(); ok {
		out = append(out, path)
	}
	return out, nil
}

// changeBranch names the branch a stored plan saved in root is for. It is empty,
// which ties the plan to no branch, when none is checked out and also on the
// default branch: a change planned there is usually moved to a branch of its
// own before it is committed, and its plan has to follow it.
func changeBranch(root string) string {
	branch := os.Getenv(envBranch)
	if branch == "" {
		var err error
		if branch, err = git(root, "branch", "--show-current"); err != nil {
			return ""
		}
	}
	if head, err := git(root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if branch == strings.TrimPrefix(head, "origin/") {
			return ""
		}
	}
	if branch == "main" || branch == "master" {
		return ""
	}
	return branch
}

// specFile turns an argument that names a plan into its file. An argument is a
// path, as it always was, unless it names no file and could only be the name of
// a stored plan.
func specFile(root, arg string) (string, error) {
	if info, err := os.Stat(arg); err == nil && !info.IsDir() {
		return arg, nil
	}
	if strings.ContainsAny(arg, `/\`) || strings.EqualFold(filepath.Ext(arg), ".ofn") {
		return arg, nil // reading it says what is wrong with it
	}
	m, err := specstore.Open(root)
	if err != nil {
		return "", err
	}
	p, err := m.Plan(arg)
	if err != nil {
		return "", err
	}
	return p.File, nil
}

// parseSpec parses a plan or invariants and makes sure they are about the module
// described as module. Their names have to be in the module's namespace, and a
// plan written under the wrong prefix would otherwise match nothing and report
// only the things it failed to mention. Errors start with name.
func parseSpec(name string, src []byte, module owl.IRI) (*owl.Ontology, error) {
	o, err := owl.ParseFunctional(bytes.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	ns := string(gocode.Namespace(owl.New(module)))
	for _, e := range o.Signature() {
		if strings.HasPrefix(string(e.IRI()), ns) {
			return o, nil
		}
	}
	return nil, fmt.Errorf("%s: names nothing in this module's namespace; start it with Prefix(:=<%s>)", name, ns)
}

// slashPaths writes paths with forward slashes on every system. It never
// returns nil, so that JSON shows a list.
func slashPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.ToSlash(p)
	}
	return out
}

func joinPaths(paths []string) string { return strings.Join(slashPaths(paths), ", ") }
