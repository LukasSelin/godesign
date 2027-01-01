// Package specstore keeps a Go module's specs, its plans and its invariants,
// outside the module's repository.
//
// In design/, git answers what there is to know about a plan: the module it is
// for is the one it sits in, and the change it is for is the branch that added
// it. Here a module is found by its module path, so every clone and worktree of
// it shares one set of specs, and each plan records the branch it is for and
// whether it was retired.
//
// The store is a directory of plain files, $GODESIGN_STORE or else
// ~/.godesign, laid out as design/ is:
//
//	<store>/<module path, escaped>/invariants.ofn
//	<store>/<module path, escaped>/<plan>.ofn
//	<store>/<module path, escaped>/<plan>.json
//
// The .json file holds the plan's branch and state. A plan without one, such as
// a file copied in by hand, is for any branch and not retired.
//
// The package keeps what it is given and does not read the ontologies. Which
// branch is checked out is for the caller to say.
package specstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
)

// InvariantsName is the spec that holds a module's invariants. Every other name
// is a plan.
const InvariantsName = "invariants"

// EnvDir names the environment variable that moves the store.
const EnvDir = "GODESIGN_STORE"

const ext = ".ofn"

// Module is one Go module's place in the store: a directory holding its plans
// and its invariants. The directory is made by the first spec saved to it.
type Module struct {
	// Path is the module path, as go.mod declares it.
	Path string
	// Dir is the directory that holds the module's specs.
	Dir string
}

// Plan is a stored plan: where its ontology is, the branch it is for, and
// whether it still counts.
type Plan struct {
	Name string
	// File is the plan's ontology.
	File string
	// Branch is the branch whose change the plan describes. An empty one means
	// the plan is not tied to a branch, and is for whichever is checked out.
	Branch string
	// Retired marks a plan kept only as a record.
	Retired bool
}

// planState is what a plan's .json file holds.
type planState struct {
	Branch  string `json:"branch,omitempty"`
	Retired bool   `json:"retired,omitempty"`
}

// Open finds the place in the store of the module whose go.mod is in root. It
// creates nothing; see [Module.Exists].
func Open(root string) (Module, error) {
	path, err := gocode.ModulePath(root)
	if err != nil {
		return Module{}, err
	}
	store := os.Getenv(EnvDir)
	if store == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Module{}, fmt.Errorf("no place for the spec store: %w; set %s", err, EnvDir)
		}
		store = filepath.Join(home, ".godesign")
	}
	store, err = filepath.Abs(store)
	if err != nil {
		return Module{}, err
	}
	// Escaped to one name, so that a module's directory never holds another's:
	// example.com/shop and example.com/shop/plans are two modules. A go.mod that
	// says "module .." must not lead out of the store.
	name := url.PathEscape(path)
	if name == "." || !filepath.IsLocal(name) {
		return Module{}, fmt.Errorf("%s: %q is not a module path", filepath.Join(root, "go.mod"), path)
	}
	return Module{Path: path, Dir: filepath.Join(store, name)}, nil
}

// Exists reports whether the store holds specs for the module. Saving the first
// one is how a module opts in to being checked.
func (m Module) Exists() bool {
	info, err := os.Stat(m.Dir)
	return err == nil && info.IsDir()
}

// Plans lists the module's plans by name, retired ones included.
func (m Module) Plans() ([]Plan, error) {
	entries, err := os.ReadDir(m.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Plan
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ext)
		if !ok || e.IsDir() || checkPlanName(name) != nil {
			continue
		}
		p, err := m.Plan(name)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Plan finds one plan by name. The error is fs.ErrNotExist when there is none.
func (m Module) Plan(name string) (Plan, error) {
	if err := checkPlanName(name); err != nil {
		return Plan{}, err
	}
	p := Plan{Name: name, File: filepath.Join(m.Dir, name+ext)}
	if _, err := os.Stat(p.File); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Plan{}, fmt.Errorf("the store has no plan %q for %s: %w", name, m.Path, fs.ErrNotExist)
		}
		return Plan{}, err
	}
	data, err := os.ReadFile(m.stateFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return Plan{}, err
	}
	var s planState
	if err := json.Unmarshal(data, &s); err != nil {
		return Plan{}, fmt.Errorf("%s: %w", m.stateFile(name), err)
	}
	p.Branch, p.Retired = s.Branch, s.Retired
	return p, nil
}

// SavePlan writes a plan for the change on branch, replacing the one of that
// name. It refuses to replace a plan that is retired or is for another branch:
// that is most likely another change's plan under the same name, and there is
// no history to get it back from. [Module.Activate] takes such a plan over.
func (m Module) SavePlan(name, branch string, src []byte) (Plan, error) {
	old, err := m.Plan(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return Plan{}, err
	case old.Retired:
		return Plan{}, fmt.Errorf("plan %q is retired; save under another name, or activate it first", name)
	case old.Branch != "" && old.Branch != branch:
		return Plan{}, fmt.Errorf("plan %q is for branch %s; save under another name, or activate it here first", name, old.Branch)
	}
	// The state first, so that a new plan is never seen without its branch.
	if err := m.writeState(name, planState{Branch: branch}); err != nil {
		return Plan{}, err
	}
	if err := m.write(name+ext, src); err != nil {
		return Plan{}, err
	}
	return m.Plan(name)
}

// Retire keeps a plan as a record that no longer counts for any change.
func (m Module) Retire(name string) (Plan, error) {
	p, err := m.Plan(name)
	if err != nil {
		return Plan{}, err
	}
	return m.setState(name, planState{Branch: p.Branch, Retired: true})
}

// Activate makes a plan count for the change on branch, whether it was retired
// or was for another branch.
func (m Module) Activate(name, branch string) (Plan, error) {
	if _, err := m.Plan(name); err != nil {
		return Plan{}, err
	}
	return m.setState(name, planState{Branch: branch})
}

func (m Module) setState(name string, s planState) (Plan, error) {
	if err := m.writeState(name, s); err != nil {
		return Plan{}, err
	}
	return m.Plan(name)
}

// Invariants returns the file holding the module's invariants, and whether
// there is one.
func (m Module) Invariants() (string, bool) {
	file := filepath.Join(m.Dir, InvariantsName+ext)
	_, err := os.Stat(file)
	return file, err == nil
}

// SaveInvariants writes the module's invariants, replacing any it had, and
// returns the file.
func (m Module) SaveInvariants(src []byte) (string, error) {
	if err := m.write(InvariantsName+ext, src); err != nil {
		return "", err
	}
	file, _ := m.Invariants()
	return file, nil
}

// For reports whether the plan counts when branch is checked out.
func (p Plan) For(branch string) bool {
	return !p.Retired && (p.Branch == "" || p.Branch == branch)
}

func (m Module) stateFile(name string) string {
	return filepath.Join(m.Dir, name+".json")
}

func (m Module) writeState(name string, s planState) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return m.write(name+".json", append(data, '\n'))
}

// write replaces a file whole, through a temporary one beside it: the hooks,
// the command and the MCP server read the store at the same time.
func (m Module) write(name string, data []byte) error {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.Dir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(m.Dir, name))
}

var planName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// checkPlanName keeps a plan's name to one that is a plain file name on every
// system, and is not the invariants'.
func checkPlanName(name string) error {
	if !planName.MatchString(name) {
		return fmt.Errorf("%q cannot name a plan: use letters, digits, '.', '-' and '_', starting with a letter or digit", name)
	}
	if strings.EqualFold(name, InvariantsName) {
		return fmt.Errorf("%q names the invariants, not a plan", name)
	}
	return nil
}
