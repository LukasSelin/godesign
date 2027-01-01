package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/LukasSelin/godesign/internal/gocode"
	"github.com/LukasSelin/gowl/lint"
	"github.com/LukasSelin/gowl/owl"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpThreshold is the severity a check reports itself failed at over MCP. The
// plugin's hooks use the same one.
const mcpThreshold = lint.Warning

// mcpInstructions is what a client shows its model about the server. It has to
// stand on its own, for a client without the plugin's design-first skill, and
// stay under the 2 KB at which Claude Code cuts it off.
const mcpInstructions = `godesign holds changes to a Go module to a design written before the code, and keeps those specs in a store outside the repository. A spec is an OWL ontology in functional syntax: a plan for one change, or the module's invariants, rules about its packages that hold on every change.

Before adding or reshaping exported Go types, struct fields, interfaces, packages or imports between packages:
1. describe_module, to see what exists and the names and prefix to use.
2. save_plan, naming only what the change adds and the existing types it points at. It reports problems at once; fix them and save again.
3. Write the code.
4. conform and check_invariants, and fix what they report. If the plan was wrong, save a new version and tell the user what changed and why. Do not change a spec only to silence a finding.
A plan is for the git branch it was saved on, and stops counting once the base has what it names. Retire one that was given up.

A plan for package store of module example.com/shop:
Prefix(:=<https://example.com/shop#>)
Prefix(xsd:=<http://www.w3.org/2001/XMLSchema#>)
Ontology(<https://example.com/shop/design/holdings>
  Declaration(Class(:store.Item))
  Declaration(Class(:store.Holding))
  Declaration(ObjectProperty(:store.Holding.Item))
  ObjectPropertyDomain(:store.Holding.Item :store.Holding)
  ObjectPropertyRange(:store.Holding.Item :store.Item)
  Declaration(DataProperty(:store.Holding.Count))
  DataPropertyDomain(:store.Holding.Count :store.Holding)
  DataPropertyRange(:store.Holding.Count xsd:integer)
  SubClassOf(:store.Holding :store.Priced)
  AnnotationAssertion(:method :store.Priced "Price(Item) (int, error)")
  ClassAssertion(:Package :package.example.com.shop.store)
)`

// cmdMCP serves the checks and the store to an MCP client over stdin and stdout.
func cmdMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	dirs, err := parseArgs(fs, args)
	if err != nil {
		return exitProblem
	}
	if len(dirs) > 1 {
		fmt.Fprintln(os.Stderr, "godesign mcp: need at most one module directory")
		return exitProblem
	}
	root := "."
	if len(dirs) == 1 {
		root = dirs[0]
	}
	// Absolute, so that a client sees where its files are.
	if root, err = filepath.Abs(root); err != nil {
		return fail(err)
	}
	err = newMCPServer(root).Run(context.Background(), &mcp.StdioTransport{})
	if err != nil && !errors.Is(err, mcp.ErrConnectionClosed) {
		return fail(err)
	}
	return exitOK
}

// inModule is the argument every tool takes.
type inModule struct {
	Dir string `json:"dir,omitempty" jsonschema:"the directory holding the module's go.mod, absolute or relative to the one the server was started in, which is the default"`
}

type inSpec struct {
	inModule
	Name string `json:"name" jsonschema:"the spec's name: a plan's, or 'invariants'"`
}

type inBase struct {
	inModule
	Base string `json:"base,omitempty" jsonschema:"the git commit to compare with"`
}

type inPlan struct {
	inBase
	Name string `json:"name" jsonschema:"the stored plan's name"`
}

type inSavePlan struct {
	inBase
	Name    string `json:"name" jsonschema:"a short name for the change, such as 'holdings'"`
	Content string `json:"content" jsonschema:"the whole plan, in OWL functional syntax"`
}

type inSaveInvariants struct {
	inModule
	Content string `json:"content" jsonschema:"the whole invariants file, in OWL functional syntax"`
}

type inState struct {
	inModule
	Name  string `json:"name" jsonschema:"the stored plan's name"`
	State string `json:"state" jsonschema:"'retired' to keep the plan only as a record, or 'active' to make it count for the branch checked out now"`
}

type inDescribe struct {
	inModule
	Match string `json:"match,omitempty" jsonschema:"only the axioms containing this text, ignoring case, such as 'store.Item' or a package name; without it, a large module's description is long"`
}

// specTextDoc is a stored spec with its text.
type specTextDoc struct {
	Spec    specDoc `json:"spec"`
	Content string  `json:"content"`
}

// savedPlanDoc and savedInvariantsDoc are a saved spec and what checking it
// found. The spec is saved whatever the check says, and CheckError says why it
// could not be checked, such as a module that does not build.
type savedPlanDoc struct {
	Saved      specDoc  `json:"saved"`
	Check      *planDoc `json:"check,omitempty"`
	CheckError string   `json:"check_error,omitempty"`
}

type savedInvariantsDoc struct {
	Saved      specDoc        `json:"saved"`
	Check      *invariantsDoc `json:"check,omitempty"`
	CheckError string         `json:"check_error,omitempty"`
}

// newMCPServer makes the server for the module in root, which each tool's dir
// can replace.
func newMCPServer(root string) *mcp.Server {
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "godesign", Title: "godesign", Version: version},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	in := func(m inModule) string {
		switch {
		case m.Dir == "":
			return root
		case filepath.IsAbs(m.Dir):
			return filepath.Clean(m.Dir)
		}
		return filepath.Join(root, m.Dir)
	}
	no := false
	reads := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	writes := &mcp.ToolAnnotations{DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no}
	replaces := &mcp.ToolAnnotations{IdempotentHint: true, OpenWorldHint: &no}

	mcp.AddTool(s, &mcp.Tool{Name: "list_specs", Annotations: reads,
		Description: "List the module's stored specs: its plans, with the branch each is for and whether it is active or retired, and its invariants. applies says whether a spec counts for the branch checked out now. design is set when the module also has a design/ directory, whose specs the checks read as well."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inModule) (*mcp.CallToolResult, specsDoc, error) {
			return reply(listSpecs(in(a)))
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_spec", Annotations: reads,
		Description: "Read one stored spec: a plan by name, or 'invariants'."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inSpec) (*mcp.CallToolResult, specTextDoc, error) {
			spec, text, err := readSpec(in(a.inModule), a.Name)
			return reply(specTextDoc{Spec: spec, Content: text}, err)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "save_plan", Annotations: replaces,
		Description: "Store a plan for the change on the branch checked out now, replacing that plan's earlier version, and check it as check_plan does. A plan that does not parse, or names nothing in the module's namespace, is refused and not stored. One with findings is stored: fix it and save it again."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inSavePlan) (*mcp.CallToolResult, savedPlanDoc, error) {
			dir := in(a.inModule)
			if isInvariants(a.Name) || strings.EqualFold(a.Name, kindInvariants) {
				return nil, savedPlanDoc{}, errors.New("that names the invariants, not a plan; save_invariants stores them")
			}
			spec, err := saveSpec(dir, a.Name, []byte(a.Content))
			if err != nil {
				return nil, savedPlanDoc{}, err
			}
			out := savedPlanDoc{Saved: spec}
			if r, err := reviewPlan(dir, a.Base, "", filepath.FromSlash(spec.File)); err != nil {
				out.CheckError = err.Error()
			} else {
				doc := r.doc(mcpThreshold)
				out.Check = &doc
			}
			return reply(out, nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "save_invariants", Annotations: replaces,
		Description: "Store the module's invariants, replacing the ones it had, and check the code against them as check_invariants does. They are rules for every change, not this one, so tell the user which rule changed and why, and do not weaken one to get past a finding."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inSaveInvariants) (*mcp.CallToolResult, savedInvariantsDoc, error) {
			dir := in(a.inModule)
			spec, err := saveSpec(dir, kindInvariants, []byte(a.Content))
			if err != nil {
				return nil, savedInvariantsDoc{}, err
			}
			out := savedInvariantsDoc{Saved: spec}
			if r, err := reviewInvariants(dir, ""); err != nil {
				out.CheckError = err.Error()
			} else {
				doc := r.doc(r.result.Findings, 0, mcpThreshold)
				out.Check = &doc
			}
			return reply(out, nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "set_plan_state", Annotations: writes,
		Description: "Retire a plan that was given up, or activate one for the branch checked out now: a retired plan, or one saved on another branch. A plan whose change was merged needs neither, since it stops counting by itself."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inState) (*mcp.CallToolResult, specDoc, error) {
			if a.State != stateActive && a.State != stateRetired {
				return nil, specDoc{}, fmt.Errorf("state %q is neither %q nor %q", a.State, stateActive, stateRetired)
			}
			return reply(setSpecState(in(a.inModule), a.Name, a.State == stateRetired))
		})

	mcp.AddTool(s, &mcp.Tool{Name: "describe_module", Annotations: reads,
		Description: "Describe the module's code as an ontology: exported types as classes, struct fields as properties, interfaces' methods, packages and their imports. Plans use the same names, under the same prefix. The module has to build."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inDescribe) (*mcp.CallToolResult, any, error) {
			o, err := gocode.Build(in(a.inModule))
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: matching(o, a.Match).Functional()}}}, nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "check_plan", Annotations: reads,
		Description: "Check a stored plan against the module as though it were already built: types that repeat an existing one, types nothing connects to, undeclared names, and invariants it would break. base defaults to where this branch left the default branch. summary.failed is true when anything is a warning or worse."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inPlan) (*mcp.CallToolResult, planDoc, error) {
			dir := in(a.inModule)
			spec, _, err := readSpec(dir, a.Name)
			if err != nil {
				return nil, planDoc{}, err
			}
			if spec.Kind == kindInvariants {
				return nil, planDoc{}, errors.New("that names the invariants, not a plan; check_invariants checks them")
			}
			r, err := reviewPlan(dir, a.Base, "", filepath.FromSlash(spec.File))
			if err != nil {
				return nil, planDoc{}, err
			}
			return reply(r.doc(mcpThreshold), nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "conform", Annotations: reads,
		Description: "Compare the code with the plans for this change, both ways: what a plan names that the code lacks or has differently, and what the change added that no plan names. base defaults to where this branch left the default branch. summary.failed is true when anything is a warning or worse."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inBase) (*mcp.CallToolResult, conformDoc, error) {
			r, err := reviewConform(in(a.inModule), a.Base, nil)
			if err != nil {
				return nil, conformDoc{}, err
			}
			return reply(r.doc(r.result.Findings, 0, mcpThreshold), nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "check_invariants", Annotations: reads,
		Description: "Check the code against the module's invariants: what its packages may import, the groups they are placed in, and interfaces with fixed methods. invariants is empty when the module has none."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inModule) (*mcp.CallToolResult, invariantsDoc, error) {
			r, err := reviewInvariants(in(a), "")
			if err != nil {
				return nil, invariantsDoc{}, err
			}
			return reply(r.doc(r.result.Findings, 0, mcpThreshold), nil)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "check_sprawl", Annotations: reads,
		Description: "Report types the change added beside the existing ones instead of building on them: a type whose fields repeat another's, and a new type nothing connects to. base defaults to HEAD."},
		func(_ context.Context, _ *mcp.CallToolRequest, a inBase) (*mcp.CallToolResult, sprawlDoc, error) {
			base := a.Base
			if base == "" {
				base = "HEAD"
			}
			r, err := reviewSprawl(in(a.inModule), base)
			if err != nil {
				return nil, sprawlDoc{}, err
			}
			return reply(r.doc(r.delta.Findings, 0, mcpThreshold), nil)
		})
	return s
}

// reply answers a tool call with a document, and with the same as text for a
// client that does not read structured results. The text is written here because
// the SDK's would have every < and > of an IRI escaped; see writeJSON.
func reply[T any](doc T, err error) (*mcp.CallToolResult, T, error) {
	if err != nil {
		return nil, doc, err
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, doc, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text.String()}}}, doc, nil
}

// matching returns the part of o whose axioms contain text, ignoring case, as
// they are written under o's prefixes.
func matching(o *owl.Ontology, text string) *owl.Ontology {
	if text == "" {
		return o
	}
	out := owl.New(o.IRI)
	out.Prefixes = o.Prefixes
	text = strings.ToLower(text)
	for ax := range o.All() {
		if strings.Contains(strings.ToLower(o.Render(ax)), text) {
			out.Add(ax)
		}
	}
	return out
}
