package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LukasSelin/gowl/owl"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect starts the server for the module in dir and returns a client of it.
func connect(t *testing.T, dir string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	here, there := mcp.NewInMemoryTransports()
	server, err := newMCPServer(dir).Connect(ctx, there, nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, here, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		client.Close()
		_ = server.Wait()
	})
	return client
}

// call calls a tool and returns its result and the text in it.
func call(t *testing.T, c *mcp.ClientSession, tool string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var b strings.Builder
	for _, part := range res.Content {
		b.WriteString(part.(*mcp.TextContent).Text)
	}
	return res, b.String()
}

// callOK calls a tool that has to succeed and decodes its structured result,
// which has to say the same as the text.
func callOK[T any](t *testing.T, c *mcp.ClientSession, tool string, args map[string]any) T {
	t.Helper()
	res, text := call(t, c, tool, args)
	if res.IsError {
		t.Fatalf("%s failed: %s", tool, text)
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	again, _ := json.Marshal(decode[T](t, text))
	if want, _ := json.Marshal(v); string(again) != string(want) {
		t.Errorf("%s: the text and the structured result differ:\n%s\n%s", tool, again, want)
	}
	return v
}

func TestMCPDescribesItself(t *testing.T) {
	c := connect(t, t.TempDir())
	if got := len(c.InitializeResult().Instructions); got == 0 || got > 2048 {
		t.Errorf("instructions are %d bytes; Claude Code cuts them off at 2048", got)
	}
	tools, err := c.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		if _, ok := tool.InputSchema.(map[string]any)["properties"].(map[string]any)["dir"]; !ok {
			t.Errorf("%s does not take dir: %v", tool.Name, tool.InputSchema)
		}
		reads := !strings.HasPrefix(tool.Name, "save_") && tool.Name != "set_plan_state"
		if tool.Annotations.ReadOnlyHint != reads {
			t.Errorf("%s: read-only = %v", tool.Name, tool.Annotations.ReadOnlyHint)
		}
	}
	want := "check_invariants check_plan check_sprawl conform describe_module get_spec list_specs save_invariants save_plan set_plan_state"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("tools = %s", got)
	}
}

// The example in the instructions is the only syntax a client without the skill
// sees, so it has to be right.
func TestMCPInstructionsExampleParses(t *testing.T) {
	_, example, ok := strings.Cut(mcpInstructions, "example.com/shop:\n")
	if !ok {
		t.Fatal("the instructions have no example")
	}
	if _, err := parseSpec("example", []byte(example), owl.IRI("https://example.com/shop")); err != nil {
		t.Error(err)
	}
}

// A change from plan to code, with nothing but the tools.
func TestMCPHoldsAChangeToItsPlan(t *testing.T) {
	dir := storeRepo(t)
	onMain(t, dir)
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	c := connect(t, dir)

	conform := callOK[conformDoc](t, c, "conform", nil)
	if !conform.Summary.Failed || conform.Summary.Total != 2 {
		t.Errorf("before the plan: %+v, want the two types unplanned", conform.Summary)
	}

	saved := callOK[savedPlanDoc](t, c, "save_plan", map[string]any{"name": "holdings", "content": holdingsPlan})
	if saved.Saved.Branch != "feature" || !saved.Saved.Applies {
		t.Errorf("saved = %+v", saved.Saved)
	}
	if saved.Check == nil || !saved.Check.Summary.Failed || saved.Check.Findings[0].Rule != "same-shape-type" {
		t.Errorf("check = %+v, want the warning about Holding", saved.Check)
	}

	conform = callOK[conformDoc](t, c, "conform", nil)
	if conform.Summary.Total != 0 || len(conform.Designs) != 1 {
		t.Errorf("with the plan: %+v", conform)
	}

	list := callOK[specsDoc](t, c, "list_specs", nil)
	if list.Branch != "feature" || len(list.Specs) != 1 || list.Specs[0].Name != "holdings" {
		t.Errorf("list = %+v", list)
	}
	if got := callOK[specTextDoc](t, c, "get_spec", map[string]any{"name": "holdings"}); got.Content != holdingsPlan {
		t.Errorf("content = %s", got.Content)
	}
	if got := callOK[planDoc](t, c, "check_plan", map[string]any{"name": "holdings"}); len(got.Added) != 2 {
		t.Errorf("check_plan = %+v", got)
	}
	if got := callOK[sprawlDoc](t, c, "check_sprawl", nil); got.Base != "HEAD" || len(got.Added) != 2 {
		t.Errorf("check_sprawl = %+v", got)
	}

	if got := callOK[specDoc](t, c, "set_plan_state", map[string]any{"name": "holdings", "state": "retired"}); got.State != "retired" || got.Applies {
		t.Errorf("retired = %+v", got)
	}
	if got := callOK[conformDoc](t, c, "conform", nil); !got.Summary.Failed {
		t.Error("a retired plan still counted")
	}
}

func TestMCPInvariants(t *testing.T) {
	dir := storeRepo(t)
	c := connect(t, dir)
	if got := callOK[invariantsDoc](t, c, "check_invariants", nil); got.Invariants != "" || got.Checked != 0 {
		t.Errorf("with none: %+v", got)
	}
	useOS(t, dir)
	saved := callOK[savedInvariantsDoc](t, c, "save_invariants", map[string]any{"content": storeInvariants})
	if saved.Check == nil || saved.Check.Checked != 1 || !saved.Check.Summary.Failed {
		t.Errorf("saved = %+v, want the broken rule at once", saved.Check)
	}
}

// A spec is worth keeping though the module it is about does not build.
func TestMCPSavesWhatItCannotCheck(t *testing.T) {
	dir := tinyModule(t) // not a git repository, so there is no base
	c := connect(t, dir)
	saved := callOK[savedPlanDoc](t, c, "save_plan", map[string]any{"name": "more", "content": `Prefix(:=<https://example.com/tiny#>)
Ontology(<https://example.com/tiny/design/more>
    Declaration(Class(:tiny.More))
)
`})
	if saved.Check != nil || saved.CheckError == "" || saved.Saved.Name != "more" {
		t.Errorf("saved = %+v", saved)
	}
}

func TestMCPToolErrors(t *testing.T) {
	dir := storeRepo(t)
	c := connect(t, dir)
	for name, call1 := range map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"no such plan":    {"get_spec", map[string]any{"name": "none"}, `no plan "none"`},
		"check the rules": {"check_plan", map[string]any{"name": "invariants"}, "no invariants"},
		"does not parse":  {"save_plan", map[string]any{"name": "bad", "content": "nonsense"}, "bad: owl:"},
		"rules as a plan": {"save_plan", map[string]any{"name": "invariants", "content": storeInvariants}, "save_invariants"},
		"wrong prefix":    {"save_plan", map[string]any{"name": "x", "content": strings.ReplaceAll(holdingsPlan, "com/store#", "com/other#")}, "Prefix(:=<https://example.com/store#>)"},
		"bad state":       {"set_plan_state", map[string]any{"name": "x", "state": "gone"}, "neither"},
		"not a module":    {"conform", map[string]any{"dir": ".."}, "go.mod"},
		"missing name":    {"get_spec", nil, "name"},
	} {
		t.Run(name, func(t *testing.T) {
			res, text := call(t, c, call1.tool, call1.args)
			if !res.IsError || !strings.Contains(text, call1.want) {
				t.Errorf("error = %v, want one with %q:\n%s", res.IsError, call1.want, text)
			}
		})
	}
	if got := callOK[specsDoc](t, c, "list_specs", nil); len(got.Specs) != 0 {
		t.Errorf("a refused save stored something: %+v", got.Specs)
	}
}

func TestMCPDescribeModule(t *testing.T) {
	// One server answers for any module it is pointed at.
	c := connect(t, t.TempDir())
	dir := tinyModule(t)
	_, whole := call(t, c, "describe_module", map[string]any{"dir": dir})
	_, part := call(t, c, "describe_module", map[string]any{"dir": dir, "match": "TINY.thing.n"})
	for name, text := range map[string]string{"whole": whole, "part": part} {
		if _, err := owl.ParseFunctionalString(text); err != nil {
			t.Errorf("%s does not parse: %v\n%s", name, err, text)
		}
		contains(t, text, "Prefix(:=<https://example.com/tiny#>)", ":tiny.Thing.N")
	}
	if len(part) >= len(whole) || strings.Contains(part, "ClassAssertion") {
		t.Errorf("match left in what it should not:\n%s", part)
	}
}
