package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// Keep raw access to the installed state and launchd trees in the checked
// path operations. The explicit public-key input is outside those trees.
func TestDarwinManagedTreesUseCheckedFilesystemOperations(t *testing.T) {
	blocked := map[string]bool{
		"Chdir": true, "Fstatat": true, "Chmod": true, "Chown": true, "Chtimes": true, "Create": true, "CreateTemp": true,
		"Link": true, "Lchown": true, "Mkdir": true, "MkdirAll": true, "MkdirTemp": true,
		"Open": true, "OpenFile": true, "OpenRoot": true, "ReadFile": true, "Remove": true,
		"RemoveAll": true, "Rename": true, "Symlink": true, "Truncate": true, "WriteFile": true,
		"Fchmod": true, "Fchmodat": true, "Fchown": true, "Fchownat": true, "Futimes": true,
		"Mkdirat": true, "Openat": true, "Readlinkat": true, "Renameat": true, "Renameat2": true,
		"RenameatxNp": true, "RenamexNp": true, "Symlinkat": true, "Unlink": true, "Unlinkat": true,
	}
	files := []string{
		"darwin.go", "darwin_faces.go", "darwin_state_copy.go", "darwin_upgrade.go",
	}
	for _, name := range files {
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		aliases := map[string]bool{}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			var pkg string
			switch path {
			case "os", "syscall":
				pkg = path
			case "golang.org/x/sys/unix":
				pkg = "unix"
			default:
				continue
			}
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
			if pkg == "." {
				t.Errorf("%s: dot import bypasses filesystem check", set.Position(imp.Pos()))
			}
			aliases[pkg] = true
		}
		var allowed = map[string]map[string]string{
			// An explicit public-key input and the upgrade lock/journal
			// don't belong to the install or daemon-state trees.
			"darwin.go":         {"firstUser": "os.ReadFile"},
			"darwin_upgrade.go": {"darwinUpgradeCommand": "os.OpenFile", "recoverDarwinUpgrade": "os.ReadFile", "completeDarwinUpgrade": "os.Remove"},
		}
		methods := map[string]bool{"Chmod": true, "Chown": true, "Chtimes": true, "Truncate": true}
		scan := func(root ast.Node, except string) {
			ast.Inspect(root, func(node ast.Node) bool {
				sel, ok := node.(*ast.SelectorExpr)
				if !ok || !blocked[sel.Sel.Name] {
					return true
				}
				id, pkg := sel.X.(*ast.Ident)
				if pkg && aliases[id.Name] {
					call := id.Name + "." + sel.Sel.Name
					if call == except {
						except = ""
					} else {
						t.Errorf("%s: %s bypasses checked filesystem operations", set.Position(sel.Pos()), call)
					}
				} else if methods[sel.Sel.Name] {
					t.Errorf("%s: raw %s bypasses checked filesystem operations", set.Position(sel.Pos()), sel.Sel.Name)
				}
				return true
			})
		}
		for _, decl := range file.Decls {
			var except string
			if fn, ok := decl.(*ast.FuncDecl); ok {
				except = allowed[name][fn.Name.Name]
			}
			scan(decl, except)
		}
	}
}
