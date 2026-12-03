package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The registered description and the runner's refusal both advertise the
// body commands available to callers. Compare them with the dispatch table.
func TestRunnerDescriptionNamesEveryCallTheRunnerAnswers(t *testing.T) {
	const path = "../agent-bus-runner/verbs.go"
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := runnerBodyCalls(t, path, source)
	if calls != runnerCalls {
		t.Errorf("the runner dispatches %q but the description says %q", calls, runnerCalls)
	}
	_, after, ok := strings.Cut(string(source), `"error: %s answers `)
	refusal, _, end := strings.Cut(after, `, not %q"`)
	if !ok || !end {
		t.Fatal("the runner's refusal that lists its calls moved; update this check")
	}
	if list := strings.ReplaceAll(refusal, " and ", ", "); list != calls {
		t.Errorf("the runner dispatches %q but the refusal says %q", calls, list)
	}
}

func runnerBodyCalls(t *testing.T, path string, source []byte) string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var table *ast.CompositeLit
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if ok && len(spec.Names) == 1 && spec.Names[0].Name == "runnerVerbs" && len(spec.Values) == 1 {
			table, _ = spec.Values[0].(*ast.CompositeLit)
		}
		return table == nil
	})
	if table == nil {
		t.Fatal("no runnerVerbs table in " + path)
	}

	var calls []string
	for _, row := range table.Elts {
		entry, ok := row.(*ast.CompositeLit)
		if !ok {
			t.Fatalf("runner verb at %s must be a keyed literal", fset.Position(row.Pos()))
		}
		var key string
		body := false
		for _, field := range entry.Elts {
			pair, ok := field.(*ast.KeyValueExpr)
			if !ok {
				t.Fatalf("runner verb field at %s must have a key", fset.Position(field.Pos()))
			}
			switch pair.Key.(*ast.Ident).Name {
			case "name":
				key = string(source[fset.Position(pair.Value.Pos()).Offset:fset.Position(pair.Value.End()).Offset])
			case "call":
				body = true
			}
		}
		// Ask-only verbs and the internal Ask AI protocol are absent from
		// the runner's advertised body commands.
		if !body || key == "askai.Verb" {
			continue
		}
		name, err := strconv.Unquote(key)
		if err != nil {
			t.Fatalf("body command at %s has no literal name: %v", fset.Position(row.Pos()), err)
		}
		calls = append(calls, name)
	}
	return strings.Join(calls, ", ")
}
