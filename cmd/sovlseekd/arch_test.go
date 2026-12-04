package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestDomainPackagesDoNotImportSlsk(t *testing.T) {
	domainPkgs := []string{
		"internal/shares",
		"internal/browse",
		"internal/search",
		"internal/transfers",
	}
	const forbidden = `"github.com/powerstomp/sovlseek/internal/slsk"`
	fset := token.NewFileSet()

	for _, rel := range domainPkgs {
		dir := filepath.Join("..", "..", rel)
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range matches {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, imp := range file.Imports {
				if imp.Path.Value == forbidden {
					t.Errorf("%s imports forbidden package %s", path, forbidden)
				}
			}
		}
	}
}

func TestTransfersDeadlinesOnlyInIdleConn(t *testing.T) {
	dir := filepath.Join("..", "..", "internal", "transfers")
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()

	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if isIdleConnMethod(fn) {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "SetReadDeadline", "SetWriteDeadline", "SetDeadline":
					pos := fset.Position(sel.Pos())
					t.Errorf("%s:%d calls %s directly; route transfer/handshake I/O through idleConn", pos.Filename, pos.Line, sel.Sel.Name)
				}
				return true
			})
		}
	}
}

func isIdleConnMethod(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	id, ok := fn.Recv.List[0].Type.(*ast.Ident)
	return ok && id.Name == "idleConn"
}
