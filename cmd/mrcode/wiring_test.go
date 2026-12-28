package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Every function in the program is used by the program, not only by a test.
// A piece built and tested but never wired in is how Mr. Code drifted: the
// screen promised a feature (folded pastes, ordered tasks) that nothing ran.
func TestEveryFunctionIsWiredIn(t *testing.T) {
	type decl struct {
		name, where string
		ident       *ast.Ident
	}
	var decls []decl
	used := map[string]int{}
	fset := token.NewFileSet()
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		own := map[*ast.Ident]bool{}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				own[fn.Name] = true
				decls = append(decls, decl{fn.Name.Name, fset.Position(fn.Pos()).String(), fn.Name})
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && !own[id] {
				used[id.Name]++ // by name only: two things of one name count for each other
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Called by Go itself or through a standard interface.
	implicit := map[string]bool{"main": true, "init": true, "Error": true, "String": true, "Unwrap": true,
		"MarshalJSON": true, "UnmarshalJSON": true, "Read": true, "Write": true, "Close": true,
		"Init": true, "Update": true, "View": true, "RoundTrip": true, "Len": true, "Less": true, "Swap": true}
	for _, d := range decls {
		if !implicit[d.name] && used[d.name] == 0 {
			t.Errorf("%s: %s is never used by the program; wire it in or remove it", d.where, d.name)
		}
	}
}
