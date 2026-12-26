package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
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
	const forbidden = `"github.com/powerstomp/solly/internal/slsk"`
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

func TestAPIStructAndHandlerConventions(t *testing.T) {
	fset := token.NewFileSet()
	pkgs := []string{"internal/api", "internal/events"}

	for _, rel := range pkgs {
		dir := filepath.Join("..", "..", rel)
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range matches {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, msg := range collectAPIConventionViolations(rel, fset, file) {
				t.Error(msg)
			}
		}
	}
}

func TestAPIStructAndHandlerConventionsCatchesViolations(t *testing.T) {
	cases := []struct {
		name       string
		pkg        string
		src        string
		wantSubstr string
	}{
		{
			name:       "star time.Time",
			pkg:        "internal/api",
			src:        "package api\nimport \"time\"\ntype BadDTO struct { At *time.Time `json:\"at,omitempty\"` }",
			wantSubstr: "*time.Time",
		},
		{
			name:       "time.Time with omitempty",
			pkg:        "internal/api",
			src:        "package api\nimport \"time\"\ntype BadDTO struct { At time.Time `json:\"at,omitempty\"` }",
			wantSubstr: "omitzero",
		},
		{
			name:       "nullable false tag",
			pkg:        "internal/api",
			src:        "package api\ntype BadDTO struct { Items []string `json:\"items\" nullable:\"false\"` }",
			wantSubstr: `nullable:"false"`,
		},
		{
			name:       "nested anonymous Body struct violation",
			pkg:        "internal/api",
			src:        "package api\ntype BadOutput struct { Body struct { Items []string `json:\"items,omitempty\"` } }",
			wantSubstr: "omitempty on response slice",
		},
		{
			name:       "bare string enum",
			pkg:        "internal/api",
			src:        "package api\ntype BadDTO struct { Mode string `json:\"mode\" enum:\"a,b\"` }",
			wantSubstr: "bare string with enum",
		},
		{
			name:       "bare string slice enum in input Body",
			pkg:        "internal/api",
			src:        "package api\ntype BadInput struct { Body struct { States []string `json:\"states,omitempty\" enum:\"a,b\"` } }",
			wantSubstr: "bare string with enum",
		},
		{
			name:       "response slice omitempty",
			pkg:        "internal/events",
			src:        "package events\ntype BadPayload struct { Items []int `json:\"items,omitempty\"` }",
			wantSubstr: "omitempty on response slice",
		},
		{
			name:       "response bool omitempty",
			pkg:        "internal/api",
			src:        "package api\ntype BadDTO struct { Flag bool `json:\"flag,omitempty\"` }",
			wantSubstr: "omitempty on response bool",
		},
		{
			name:       "query param named query",
			pkg:        "internal/api",
			src:        "package api\ntype BadInput struct { Q string `query:\"query\"` }",
			wantSubstr: `query:"q"`,
		},
		{
			name:       "bare string Mode field",
			pkg:        "internal/api",
			src:        "package api\ntype BadDTO struct { Mode string `json:\"mode\"` }",
			wantSubstr: "bare string for Mode",
		},
		{
			name:       "int64 CreatedAt field",
			pkg:        "internal/events",
			src:        "package events\ntype BadPayload struct { CreatedAt int64 `json:\"created_at\"` }",
			wantSubstr: "time.Time",
		},
		{
			name:       "bare string State field",
			pkg:        "internal/api",
			src:        "package api\ntype BadDTO struct { State string `json:\"state\"` }",
			wantSubstr: "bare string for State",
		},
		{
			name:       "int64 timestamp in events",
			pkg:        "internal/events",
			src:        "package events\ntype BadPayload struct { Timestamp int64 `json:\"timestamp\"` }",
			wantSubstr: "time.Time",
		},
		{
			name:       "nil slice composite literal guard",
			pkg:        "internal/api",
			src:        "package api\nfunc f(xs []string) { if xs == nil { xs = []string{} } }",
			wantSubstr: "nil-slice init guard",
		},
		{
			name:       "nil slice make guard",
			pkg:        "internal/api",
			src:        "package api\nfunc f(xs []string) { if nil == xs { xs = make([]string, 0) } }",
			wantSubstr: "nil-slice init guard",
		},
		{
			name: "valid code and allowlists produce zero violations",
			pkg:  "internal/api",
			src: `package api
import "time"
type Mode string
type WishlistDTO struct {
	At      time.Time ` + "`json:\"at,omitzero\"`" + `
	Mode    Mode      ` + "`json:\"mode\" enum:\"a,b\"`" + `
	Items   []string  ` + "`json:\"items\"`" + `
	Deleted bool      ` + "`json:\"deleted,omitempty\"`" + `
}
type SomeRequest struct {
	Exts []string ` + "`json:\"exts,omitempty\"`" + `
}
type QueryInput struct {
	Sort string ` + "`query:\"sort\" enum:\",a,b\"`" + `
}`,
			wantSubstr: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.name+".go", tc.src, 0)
			if err != nil {
				t.Fatalf("parse fixture: %v", err)
			}
			got := collectAPIConventionViolations(tc.pkg, fset, file)
			if tc.wantSubstr == "" {
				if len(got) != 0 {
					t.Fatalf("expected zero violations, got %v", got)
				}
				return
			}
			joined := strings.Join(got, "\n")
			if !strings.Contains(joined, tc.wantSubstr) {
				t.Fatalf("expected violation containing %q, got %q", tc.wantSubstr, joined)
			}
		})
	}
}

func collectAPIConventionViolations(rel string, fset *token.FileSet, file *ast.File) []string {
	boolOmitAllow := map[string]bool{
		"WishlistDTO.Deleted": true,
	}

	var violations []string
	ast.Inspect(file, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok {
			st, ok := ts.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				return true
			}
			typeName := ts.Name.Name
			isInput := strings.HasSuffix(typeName, "Request") || strings.Contains(typeName, "Input")
			violations = append(violations, checkAPIStruct(rel, fset, typeName, st, isInput, boolOmitAllow)...)
		}
		if rel == "internal/api" {
			if ifs, ok := n.(*ast.IfStmt); ok && isNilSliceInitGuard(ifs) {
				pos := fset.Position(ifs.Pos())
				violations = append(violations, pos.String()+" uses nil-slice init guard; encoding/json/v2 already encodes nil slices as []")
			}
		}
		return true
	})
	return violations
}

func checkAPIStruct(
	rel string,
	fset *token.FileSet,
	typeName string,
	st *ast.StructType,
	isInput bool,
	boolOmitAllow map[string]bool,
) []string {
	if st == nil || st.Fields == nil {
		return nil
	}
	var out []string
	for _, field := range st.Fields.List {
		out = append(out, checkAPIStructField(rel, fset, typeName, field, isInput, boolOmitAllow)...)
		if nested, ok := field.Type.(*ast.StructType); ok {
			nestedName := typeName
			if len(field.Names) > 0 {
				nestedName += "." + field.Names[0].Name
			}
			out = append(out, checkAPIStruct(rel, fset, nestedName, nested, isInput, boolOmitAllow)...)
		}
	}
	return out
}

func checkAPIStructField(
	rel string,
	fset *token.FileSet,
	typeName string,
	field *ast.Field,
	isInput bool,
	boolOmitAllow map[string]bool,
) []string {
	var out []string
	pos := fset.Position(field.Pos())
	fieldName := ""
	if len(field.Names) > 0 {
		fieldName = field.Names[0].Name
	}
	key := typeName + "." + fieldName

	var tag reflect.StructTag
	if field.Tag != nil {
		raw := strings.Trim(field.Tag.Value, "`")
		tag = reflect.StructTag(raw)
	}
	jsonTag := tag.Get("json")
	hasOmitEmpty := strings.Contains(jsonTag, "omitempty")
	hasEnum := tag.Get("enum") != ""

	if tag.Get("nullable") == "false" {
		out = append(out, pos.String()+" ("+key+`) uses nullable:"false"; huma.DefaultArrayNullable is already false globally`)
	}
	if isStarTime(field.Type) {
		out = append(out, pos.String()+" ("+key+`) uses *time.Time; use time.Time with json:"...,omitzero"`)
	}
	if isTime(field.Type) && hasOmitEmpty {
		out = append(out, pos.String()+" ("+key+") uses time.Time with omitempty; use omitzero instead")
	}
	if jsonTag != "" && jsonTag != "-" && hasEnum && isBareString(field.Type) {
		out = append(out, pos.String()+" ("+key+") uses bare string with enum tag; use a named Go string enum type")
	}
	if tag.Get("query") == "query" {
		out = append(out, pos.String()+" ("+key+`) uses query:"query"; use query:"q"`)
	}
	if jsonTag != "" && jsonTag != "-" {
		if isEnumDiscriminatorField(typeName, fieldName) && isBareString(field.Type) {
			out = append(out, pos.String()+" ("+key+") uses bare string for "+fieldName+"; use a named Go enum type")
		}
		if isTimestampField(fieldName) && !isTime(field.Type) {
			out = append(out, pos.String()+" ("+key+") should use time.Time (RFC3339), not unix integer/string")
		}
	}
	if !isInput && jsonTag != "" && jsonTag != "-" && hasOmitEmpty {
		if _, isSlice := field.Type.(*ast.ArrayType); isSlice {
			out = append(out, pos.String()+" ("+key+") uses omitempty on response slice; encoding/json/v2 already encodes nil slices as []")
		}
		if id, ok := field.Type.(*ast.Ident); ok && id.Name == "bool" && !boolOmitAllow[key] {
			out = append(out, pos.String()+" ("+key+") uses omitempty on response bool; omit tag unless truly tri-state/tombstone")
		}
	}
	return out
}

func isEnumDiscriminatorField(typeName, fieldName string) bool {
	switch fieldName {
	case "State", "Mode", "Kind", "Direction":
		return true
	case "Status":
		return typeName != "statusMessageOutput" && typeName != "statusMessageOutput.Body" && !strings.HasSuffix(typeName, "Output.Body")
	default:
		return false
	}
}

func isTimestampField(fieldName string) bool {
	if fieldName == "Timestamp" {
		return true
	}
	if len(fieldName) > 2 && strings.HasSuffix(fieldName, "At") && !strings.HasSuffix(fieldName, "Format") {
		return true
	}
	return false
}

func isTime(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "time" && sel.Sel.Name == "Time"
}

func isStarTime(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	return ok && isTime(star.X)
}

func isBareString(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name == "string"
	case *ast.StarExpr:
		return isBareString(t.X)
	case *ast.ArrayType:
		return isBareString(t.Elt)
	default:
		return false
	}
}

func isNilSliceInitGuard(ifs *ast.IfStmt) bool {
	if ifs.Else != nil || ifs.Body == nil || len(ifs.Body.List) != 1 {
		return false
	}
	bin, ok := ifs.Cond.(*ast.BinaryExpr)
	if !ok || bin.Op != token.EQL {
		return false
	}
	xNil, xOk := bin.X.(*ast.Ident)
	yNil, yOk := bin.Y.(*ast.Ident)
	if (!xOk || xNil.Name != "nil") && (!yOk || yNil.Name != "nil") {
		return false
	}
	assign, ok := ifs.Body.List[0].(*ast.AssignStmt)
	if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}
	switch rhs := assign.Rhs[0].(type) {
	case *ast.CompositeLit:
		if len(rhs.Elts) != 0 {
			return false
		}
		_, isSlice := rhs.Type.(*ast.ArrayType)
		return isSlice
	case *ast.CallExpr:
		fn, ok := rhs.Fun.(*ast.Ident)
		if !ok || fn.Name != "make" || len(rhs.Args) != 2 {
			return false
		}
		if _, isSlice := rhs.Args[0].(*ast.ArrayType); !isSlice {
			return false
		}
		lit, ok := rhs.Args[1].(*ast.BasicLit)
		return ok && lit.Kind == token.INT && lit.Value == "0"
	default:
		return false
	}
}
