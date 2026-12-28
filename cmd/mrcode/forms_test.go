package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A team tool offers every field its own code reads: a field that is read and
// never offered is a door no model can open.
func TestEveryTeamToolOffersWhatItReads(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	set, looked := token.NewFileSet(), 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 4 {
				return true
			}
			if name, ok := call.Fun.(*ast.Ident); !ok || name.Name != "orchestraTool" {
				return true
			}
			list, ok := call.Args[2].(*ast.CompositeLit)
			if !ok {
				t.Errorf("%s: a tool's fields are not a plain list", set.Position(call.Pos()))
				return true
			}
			var offered []string
			for _, item := range list.Elts {
				word, ok := item.(*ast.BasicLit)
				if !ok {
					t.Errorf("%s: a field's name is not written out", set.Position(item.Pos()))
					continue
				}
				field, _ := strconv.Unquote(word.Value)
				offered = append(offered, strings.TrimSuffix(field, "?"))
			}
			ast.Inspect(call.Args[3], func(n ast.Node) bool {
				spec, ok := n.(*ast.ValueSpec)
				if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "args" {
					return true
				}
				form, ok := spec.Type.(*ast.StructType)
				if !ok {
					return true
				}
				looked++
				for _, field := range form.Fields.List {
					for _, name := range field.Names {
						read := strings.ToLower(name.Name)
						if field.Tag != nil {
							tag, _ := strconv.Unquote(field.Tag.Value)
							read, _, _ = strings.Cut(reflect.StructTag(tag).Get("json"), ",")
						}
						if !slices.Contains(offered, read) {
							t.Errorf("%s: %s is read and never offered; offered: %v", set.Position(call.Pos()), read, offered)
						}
					}
				}
				return false
			})
			return true
		})
	}
	if looked < 8 {
		t.Fatalf("only %d tools were looked at", looked)
	}
	m := testModel()
	form := m.tryToBreakTool().Spec().Parameters.(map[string]any)
	if required := form["required"].([]string); len(required) != 0 {
		t.Errorf("an advisor's test needs no command and a try no objection, yet these are required: %v", required)
	}
}
