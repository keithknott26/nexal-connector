package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The bare-invocation usage line is the only command list the binary prints, and
// it is maintained by hand beside run's switch. TestRunDispatchUsageAndUnknownCommand
// samples a few names by substring ("pair" would pass on "pair-v2" alone), so a
// command added to the switch but not the line, or a stale name left in the line
// after its case is removed, went unnoticed. This compares the two sets exactly,
// reading the case labels from source so no command has to be executed to learn
// whether it is dispatched (several of them start long-running services).
func TestUsageLineListsExactlyTheDispatchedCommands(t *testing.T) {
	err := run(context.Background(), nil)
	if err == nil {
		t.Fatal("bare invocation returned no usage error")
	}
	line, ok := strings.CutPrefix(err.Error(), "usage: nexal ")
	if !ok {
		t.Fatalf("unexpected usage error %q", err)
	}
	list, _, _ := strings.Cut(line, " ")
	advertised := strings.Split(list, "|")
	seen := map[string]bool{}
	for _, name := range advertised {
		if name == "" || seen[name] {
			t.Fatalf("usage line has an empty or repeated command %q", name)
		}
		seen[name] = true
	}

	dispatched := dispatchedCommands(t)
	slices.Sort(advertised)
	if !slices.Equal(advertised, dispatched) {
		t.Fatalf("usage line and run's switch disagree:\n usage:    %v\n dispatch: %v", advertised, dispatched)
	}
}

// dispatchedCommands returns the sorted string case labels of the switch on
// args[0] inside run in main.go.
func dispatchedCommands(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var found bool
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" || fn.Recv != nil {
			continue
		}
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			index, ok := sw.Tag.(*ast.IndexExpr)
			if !ok {
				continue
			}
			if id, ok := index.X.(*ast.Ident); !ok || id.Name != "args" {
				continue
			}
			found = true
			for _, clause := range sw.Body.List {
				for _, expr := range clause.(*ast.CaseClause).List {
					lit, ok := expr.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("run's switch has a non-literal case label %T", expr)
					}
					name, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					names = append(names, name)
				}
			}
		}
	}
	if !found || len(names) == 0 {
		t.Fatal("could not locate the args[0] switch in run")
	}
	slices.Sort(names)
	return names
}
