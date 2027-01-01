---
name: design-first
description: Plan a Go change as an OWL ontology before writing the code, in design/<change>.ofn or in the spec store outside the repository, check the plan against the module with godesign, then implement to it and verify the code matches. Use before adding or reshaping exported Go types, struct fields, interfaces, packages or imports between packages, when asked to build or implement a feature, or when the design-gate hook refuses an edit. Also use it to turn a confirmed structural problem, such as an import that should not be there, into an invariant. Skip it for a change that adds no exported structure, such as most bug fixes.
argument-hint: "<what the change should do>"
---

# Plan a Go change as an ontology, then build to it

The plan is written first because that is when it is cheap to be wrong. A type
that repeats an existing one is one line to delete in a plan, and a package to
unpick once the code exists. Afterwards the plan keeps the implementation
honest: `godesign conform` compares the two, so a type that crept in or a promise
that was dropped shows up instead of passing unnoticed.

A plan covers structure only: exported types, their fields, the interfaces they
satisfy, the methods of interfaces, packages, and imports between packages. It
says nothing about functions, other types' methods or behaviour, so it does not
replace tests.

Some decisions outlive a change: what the core may import, which layer a package
is in, which interfaces may not change. Those are not in a plan but in the
module's invariants, which are checked on every change and never retired.

## Where the specs are

Plans and invariants are in one of two places:

- **In the repository**, when the module has a `design/` directory next to its
  `go.mod`: `design/<change>.ofn` and `design/invariants.ofn`. Write them as
  files and commit them with the code.
- **In the store**, when it has none. The store is outside the repository, and
  nothing of it is checked in. Do not create a `design/` directory unless the
  user asks for one.

The godesign MCP server's tools and the `godesign` command read and write the
same store, so use whichever you have:

| To | MCP tool | Command |
|---|---|---|
| see what is stored | `list_specs`, `get_spec` | `godesign spec list`, `godesign spec show <name>` |
| save a plan | `save_plan`, which also checks it | `godesign spec save <change> <file>` |
| check a plan | `check_plan` | `godesign plan -fail-on warning <change>` |
| compare the code with the plans | `conform` | `godesign conform -fail-on warning` |
| check the invariants | `check_invariants` | `godesign invariants -fail-on warning` |
| save the invariants | `save_invariants`, which also checks them | `godesign spec save invariants <file>` |
| give up a plan, or take one over on this branch | `set_plan_state` | `godesign spec retire <name>`, `godesign spec activate <name>` |

With the command, draft the file in the session scratchpad and save it from
there. The first spec saved turns the plugin's Go checks on for the module. A
plan is for the branch it was saved on; one saved on the default branch follows
the change to the branch it ends up on.

## 1. See what is already there

```bash
godesign gocode -o <scratch>/now.ofn .
```

Write that to the session scratchpad, not the repository. Search it for types
that could do the job. Its first lines also give the namespace your plan has to
use, in `Prefix(:=<...>)`. The `describe_module` tool gives the same, and its
`match` argument narrows it to one type or package.

## 2. Write the plan

Name the plan after the change: `design/<change>.ofn`, or `<change>` in the
store. Name only what the change adds or alters, plus the existing types those
additions point at.
Names are the ones `godesign gocode` writes:

| In Go | In the plan |
|---|---|
| exported type `store.Holding` | `Declaration(Class(:store.Holding))` |
| field holding a module type: `Item *Item` (also `[]Item`, `[]*Item`) | `Declaration(ObjectProperty(:store.Holding.Item))`, `ObjectPropertyDomain(:store.Holding.Item :store.Holding)`, `ObjectPropertyRange(:store.Holding.Item :store.Item)` |
| field holding a basic type: `Count int` | `Declaration(DataProperty(:store.Holding.Count))`, `DataPropertyDomain(:store.Holding.Count :store.Holding)`, `DataPropertyRange(:store.Holding.Count xsd:integer)` |
| satisfies module interface `store.Priced` | `SubClassOf(:store.Holding :store.Priced)` |
| interface method `Price(item Item) (int, error)` on `store.Priced` | `AnnotationAssertion(:method :store.Priced "Price(item Item) (int, error)")` |
| package `example.com/shop/internal/store` | `ClassAssertion(:Package :package.example.com.shop.internal.store)` |
| that package imports `example.com/shop/catalog` | `ObjectPropertyAssertion(:imports :package.example.com.shop.internal.store :package.example.com.shop.catalog)` |

Strings are `xsd:string`, booleans `xsd:boolean`, integers `xsd:integer` and
floats `xsd:double`. A method is written as Go writes it; parameter names are
optional, and a bare type of the interface's own package, like `Item` above,
means `store.Item`. Name every method an interface you add or change declares,
unexported ones included. Leave out fields of maps, functions and types from outside
the module, and unexported anything: gocode records none of those, so a plan
that names them can never be satisfied.

Declare the existing types you mention too. An undeclared name is how the check
in the next step spots a typo.

```
# Why this change exists, in a sentence or two.
Prefix(:=<https://example.com/store#>)
Prefix(rdfs:=<http://www.w3.org/2000/01/rdf-schema#>)
Prefix(xsd:=<http://www.w3.org/2001/XMLSchema#>)

Ontology(<https://example.com/store/design/holdings>
    Declaration(Class(:store.Item))

    Declaration(Class(:store.Holding))
    AnnotationAssertion(rdfs:comment :store.Holding "What one warehouse has of an item.")

    Declaration(ObjectProperty(:store.Holding.Item))
    ObjectPropertyDomain(:store.Holding.Item :store.Holding)
    ObjectPropertyRange(:store.Holding.Item :store.Item)
)
```

The ontology-check hook lints and classifies the file each time you write it,
and blocks if it does not parse. A plan that does not parse is not stored.

## 3. Check the plan

```bash
godesign plan -fail-on warning design/<change>.ofn   # or, when stored, <change>
```

This reads the module as though the plan were already code:

- `same-shape-type`: a planned type repeats an existing one. Reuse or embed that
  type, or be ready to say why not.
- `new-orphan`: a planned type connects to nothing that exists. Often right for a
  helper, but check it is not a sign the design is off to one side.
- `undeclared-entity`: usually a typo in a name.
- `punned-entity`: the plan uses a name as something else than the code does, such
  as an object property for what is a data field.
- `invariant-violated` and the other invariant rules: the plan would break one of
  the module's invariants. The report says which rule, and why it exists. Change
  the plan. If the rule is what is wrong, change the invariants and tell the user
  which rule and why; that is a decision about the module, not about this change.

When the invariants put every package in a group, a plan that adds a package also
places it: add a `ClassAssertion` for the new package to the invariants, or the
plan check reports it as unplaced.

Fix the plan until you are happy with the result. Nothing has been built yet, so
this is the moment to change your mind.

## 4. Share the plan

Tell the user what the plan adds in plain terms: the types, how they connect to
what exists, and anything `godesign plan` flagged that you chose to keep. Carry on
without waiting unless they asked to review it first, or a choice is really
theirs to make, such as a new package.

## 5. Implement it

Write the code. Add doc comments as usual. The design-gate hook refuses an edit
that adds an exported type no plan names, which means the plan needs changing,
not the hook.

## 6. Verify

```bash
godesign conform -fail-on warning
```

It compares the plans for this change with the code, both ways: the ones under
`design/` that differ from the base, and the stored ones for this branch. A
stored plan shown as `landed` is done: the base already has all it names. A `missing-*` finding is a promise not kept, `unplanned-*` is
something nobody decided on, and `field-mismatch` and `method-mismatch` are
something that came out differently. The same check runs when you end a turn,
and reports each finding once.

```bash
godesign invariants -fail-on warning
```

checks the code against the module's invariants. Each `invariant-violated` finding
names the rule, the package that breaks it, and the imports to blame. It also
runs when you end a turn.

**When the plan was wrong**, change it, and tell the user what changed and why. A
plan that moved because of what you learned is fine. Editing one only to silence a
finding defeats the point, so if you cannot explain the change, fix the code.

## 7. Finish

Commit a plan in `design/` with the code so that reviewers can see it. Reviewers
do not see a stored one, so put what it decided in the pull request's
description. Either way it stops being checked once the change is merged: it is a
record of a decision, and later changes write their own. Report what was built, and anywhere the result differs from the first version of
the plan.

## When a structural problem should not come back

A confirmed problem in the structure, such as a core package that reached the
network, is worth a rule when the same mistake is likely to be made again. The
rule goes in the invariants, which are checked on every change.

First decide whether an invariant can say it. Invariants see packages, what they
import, and the methods of interfaces. They do not see functions, fields or
behaviour. When the problem is about one of those, or nobody is likely to repeat
it, write no rule and tell the user why. That is a good answer.

Otherwise draft the rule and try it before it is saved:

1. Put the module's invariants as they are now in a file in the session
   scratchpad, such as `<scratch>/draft.ofn`: a copy of `design/invariants.ofn`,
   or the output of `godesign spec show invariants`. Add the rule to it, with an
   `rdfs:comment` that says why it exists. Saving replaces the whole file, so a
   draft with only the new rule would drop the others.
2. Run it on the code that has the problem. Once that is fixed, use a worktree of
   the commit before the fix:

   ```bash
   git worktree add --detach <scratch>/before <commit>
   godesign invariants -fail-on warning -file <scratch>/draft.ofn <scratch>/before
   git worktree remove <scratch>/before
   ```

   It has to report `invariant-violated`, or a method finding for a fixed
   interface, and name the package or interface that had the problem. A rule that
   reports nothing here does not catch the mistake it is for.
3. Run it on the fixed code, with the module's directory in place of
   `<scratch>/before`. It has to report nothing. If it reports other packages,
   either they have the same problem, which the user should hear about, or the
   rule is too broad. Narrow it to the mistake, and do not leave packages out of a
   group only to silence it.

Then show the user the rule in plain words and what both runs reported, and ask
before saving it: a rule binds every later change, so it is theirs to decide.
