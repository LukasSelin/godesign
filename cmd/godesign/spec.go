package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/godesign/internal/specstore"
	"github.com/LukasSelin/gowl/owl"
)

const specUsage = `usage: godesign spec list     [-json] [module-dir]
       godesign spec show     name [module-dir]
       godesign spec save     name file.ofn|- [module-dir]
       godesign spec retire   name [module-dir]
       godesign spec activate name [module-dir]
       godesign spec import   [module-dir]
       godesign spec dir      [module-dir]

The name "invariants" is the module's invariants; any other name is a plan.
`

// cmdSpec manages the specs kept in the store, outside the repository.
func cmdSpec(args []string) int {
	fs := flag.NewFlagSet("spec", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, specUsage) }
	jsonOut := fs.Bool("json", false, "list: write one JSON object to stdout instead of text")
	pos, err := parseArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		return exitProblem
	}
	// How many arguments each command takes before the module directory.
	wants := map[string]int{"list": 0, "show": 1, "save": 2, "retire": 1, "activate": 1, "import": 0, "dir": 0}
	if len(pos) == 0 {
		fs.Usage()
		return exitProblem
	}
	sub, rest := pos[0], pos[1:]
	n, ok := wants[sub]
	if !ok || len(rest) < n || len(rest) > n+1 {
		fs.Usage()
		return exitProblem
	}
	if *jsonOut && sub != "list" {
		fmt.Fprintln(os.Stderr, "godesign spec: only list takes -json")
		return exitProblem
	}
	root := "."
	if len(rest) == n+1 {
		root = rest[n]
	}

	switch sub {
	case "list":
		doc, err := listSpecs(root)
		if err != nil {
			return failWith(*jsonOut, err)
		}
		if *jsonOut {
			writeJSON(doc)
		} else {
			printSpecs(doc)
		}
	case "show":
		_, text, err := readSpec(root, rest[0])
		if err != nil {
			return fail(err)
		}
		fmt.Print(text)
	case "save":
		var src []byte
		if rest[1] == "-" {
			src, err = io.ReadAll(os.Stdin)
		} else {
			src, err = os.ReadFile(rest[1])
		}
		if err != nil {
			return fail(err)
		}
		s, err := saveSpec(root, rest[0], src)
		if err != nil {
			return fail(err)
		}
		check := "godesign plan " + s.Name
		if s.Kind == kindInvariants {
			check = "godesign invariants"
		}
		fmt.Printf("saved %s; check it with: %s\n", describeSpec(s), check)
	case "retire", "activate":
		s, err := setSpecState(root, rest[0], sub == "retire")
		if err != nil {
			return fail(err)
		}
		fmt.Println(describeSpec(s))
	case "import":
		saved, err := importSpecs(root)
		if err != nil {
			return fail(err)
		}
		for _, s := range saved {
			fmt.Println("imported", describeSpec(s))
		}
		fmt.Printf("\n%s is left as it is, and is still read. To keep the specs only in the store, remove it.\n",
			filepath.ToSlash(filepath.Join(root, designDir)))
	case "dir":
		m, err := specstore.Open(root)
		if err != nil {
			return fail(err)
		}
		if !m.Exists() {
			fmt.Fprintf(os.Stderr, "godesign: the store has no specs for %s\n", m.Path)
			return exitFailed
		}
		fmt.Println(m.Dir)
	}
	return exitOK
}

func printSpecs(doc specsDoc) {
	branch := doc.Branch
	if branch == "" {
		branch = "none, or the default branch"
	}
	fmt.Printf("%s: %d spec(s) in %s\n  branch: %s\n", doc.Module, len(doc.Specs), doc.Store, branch)
	if doc.Design != "" {
		fmt.Printf("  also read: %s\n", doc.Design)
	}
	fmt.Println()
	for _, s := range doc.Specs {
		fmt.Println(describeSpec(s))
	}
}

// describeSpec writes a spec on one line.
func describeSpec(s specDoc) string {
	switch {
	case s.Kind == kindInvariants:
		return "invariants"
	case s.State == stateRetired:
		return "plan " + s.Name + " (retired)"
	case s.Branch == "":
		return "plan " + s.Name + " (active, for any branch)"
	case !s.Applies:
		return "plan " + s.Name + " (active, for branch " + s.Branch + ", which is not checked out)"
	}
	return "plan " + s.Name + " (active, for branch " + s.Branch + ")"
}

// --- what godesign spec and the MCP server both do ---------------------------

const (
	kindPlan       = "plan"
	kindInvariants = "invariants"
	stateActive    = "active"
	stateRetired   = "retired"
)

// specDoc describes one stored spec.
type specDoc struct {
	Name string `json:"name"`
	// Kind is "plan" or "invariants".
	Kind string `json:"kind"`
	// State is "active" or "retired".
	State string `json:"state"`
	// Branch is the branch a plan is for, or empty when it is not tied to one.
	Branch string `json:"branch"`
	// Applies reports whether the spec counts for what is checked out now.
	Applies bool   `json:"applies"`
	File    string `json:"file"`
}

// specsDoc is what godesign spec list writes.
type specsDoc struct {
	Module string `json:"module"`
	// Store is the module's directory in the store, which the first spec saved
	// makes.
	Store string `json:"store"`
	// Branch is the branch a plan saved now would be for. It is empty on the
	// default branch and when none is checked out.
	Branch string `json:"branch"`
	// Design is the module's design/ directory, whose specs are read as well,
	// or empty when it has none.
	Design string    `json:"design"`
	Specs  []specDoc `json:"specs"`
}

func planSpec(p specstore.Plan, branch string) specDoc {
	state := stateActive
	if p.Retired {
		state = stateRetired
	}
	return specDoc{Name: p.Name, Kind: kindPlan, State: state, Branch: p.Branch,
		Applies: p.For(branch), File: filepath.ToSlash(p.File)}
}

func invariantsSpec(file string) specDoc {
	return specDoc{Name: specstore.InvariantsName, Kind: kindInvariants, State: stateActive,
		Applies: true, File: filepath.ToSlash(file)}
}

// specName takes the .ofn off a name given as a file's, and reports whether it
// is the invariants'.
func specName(name string) (string, bool) {
	if ext := filepath.Ext(name); strings.EqualFold(ext, ".ofn") {
		name = strings.TrimSuffix(name, ext)
	}
	return name, strings.EqualFold(name, specstore.InvariantsName)
}

func listSpecs(root string) (specsDoc, error) {
	m, err := specstore.Open(root)
	if err != nil {
		return specsDoc{}, err
	}
	plans, err := m.Plans()
	if err != nil {
		return specsDoc{}, err
	}
	doc := specsDoc{Module: m.Path, Store: filepath.ToSlash(m.Dir), Branch: changeBranch(root), Specs: []specDoc{}}
	if dir := filepath.Join(root, designDir); isDir(dir) {
		doc.Design = filepath.ToSlash(dir)
	}
	if file, ok := m.Invariants(); ok {
		doc.Specs = append(doc.Specs, invariantsSpec(file))
	}
	for _, p := range plans {
		doc.Specs = append(doc.Specs, planSpec(p, doc.Branch))
	}
	return doc, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// readSpec returns a stored spec and its text.
func readSpec(root, name string) (specDoc, string, error) {
	m, err := specstore.Open(root)
	if err != nil {
		return specDoc{}, "", err
	}
	var s specDoc
	name, inv := specName(name)
	if inv {
		file, ok := m.Invariants()
		if !ok {
			return specDoc{}, "", fmt.Errorf("the store has no invariants for %s", m.Path)
		}
		s = invariantsSpec(file)
	} else {
		p, err := m.Plan(name)
		if err != nil {
			return specDoc{}, "", err
		}
		s = planSpec(p, changeBranch(root))
	}
	data, err := os.ReadFile(filepath.FromSlash(s.File))
	return s, string(data), err
}

// saveSpec stores a plan for the branch checked out in root, or the module's
// invariants. It refuses one that does not parse or is not about the module,
// and leaves any other question about it to the checks.
func saveSpec(root, name string, src []byte) (specDoc, error) {
	m, err := specstore.Open(root)
	if err != nil {
		return specDoc{}, err
	}
	name, inv := specName(name)
	if _, err := parseSpec(name, src, gocode.ModuleIRI(m.Path)); err != nil {
		return specDoc{}, err
	}
	if inv {
		file, err := m.SaveInvariants(src)
		return invariantsSpec(file), err
	}
	branch := changeBranch(root)
	p, err := m.SavePlan(name, branch, src)
	return planSpec(p, branch), err
}

// setSpecState retires a plan, or makes it count for the branch checked out.
func setSpecState(root, name string, retire bool) (specDoc, error) {
	m, err := specstore.Open(root)
	if err != nil {
		return specDoc{}, err
	}
	name, inv := specName(name)
	if inv {
		return specDoc{}, errors.New("invariants hold on every change, so they are neither retired nor activated")
	}
	branch := changeBranch(root)
	var p specstore.Plan
	if retire {
		p, err = m.Retire(name)
	} else {
		p, err = m.Activate(name, branch)
	}
	return planSpec(p, branch), err
}

// importSpecs copies the specs in design/ to the store: the plans for this
// change for the branch checked out, and the older ones, which git no longer
// counts, as retired. It changes nothing unless it can copy them all.
func importSpecs(root string) ([]specDoc, error) {
	m, err := specstore.Open(root)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(root, designDir, "*.ofn"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no specs to import", filepath.ToSlash(filepath.Join(root, designDir)))
	}
	rev, _ := resolveBase(root, "")
	current, err := changedDesigns(root, rev)
	if err != nil {
		return nil, err
	}

	type spec struct {
		name    string
		src     []byte
		inv     bool
		retired bool
	}
	var specs []spec
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		name, inv := specName(filepath.Base(file))
		s := spec{name: name, src: src, inv: inv, retired: !inv && !slices.Contains(current, file)}
		// A retired plan is a record, and may be about the module under a name
		// it no longer has.
		if !s.retired {
			if _, err := parseSpec(filepath.ToSlash(file), src, gocode.ModuleIRI(m.Path)); err != nil {
				return nil, err
			}
		} else if _, err := owl.ParseFunctionalString(string(src)); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.ToSlash(file), err)
		}
		if inv {
			_, taken := m.Invariants()
			if taken {
				return nil, fmt.Errorf("the store already has invariants for %s", m.Path)
			}
		} else if _, err := m.Plan(name); err == nil {
			return nil, fmt.Errorf("the store already has a plan %q for %s", name, m.Path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		specs = append(specs, s)
	}

	branch := changeBranch(root)
	var out []specDoc
	for _, s := range specs {
		if s.inv {
			file, err := m.SaveInvariants(s.src)
			if err != nil {
				return out, err
			}
			out = append(out, invariantsSpec(file))
			continue
		}
		of := branch
		if s.retired {
			of = "" // whichever branch brought it is long merged
		}
		p, err := m.SavePlan(s.name, of, s.src)
		if err == nil && s.retired {
			p, err = m.Retire(s.name)
		}
		if err != nil {
			return out, err
		}
		out = append(out, planSpec(p, branch))
	}
	return out, nil
}
