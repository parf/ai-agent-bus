package api

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/capabilities"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/jsonshape"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// requestTypes are the named types the daemon's handlers decode, by the
// name the handler's declaration spells. A handler that decodes a type not
// listed here, or an anonymous struct, fails the drift check by name.
var requestTypes = map[string]reflect.Type{
	"core.Management":       reflect.TypeFor[core.Management](),
	"protocol.Record":       reflect.TypeFor[protocol.Record](),
	"configureRequest":      reflect.TypeFor[configureRequest](),
	"groupRequest":          reflect.TypeFor[groupRequest](),
	"removeIdentityRequest": reflect.TypeFor[removeIdentityRequest](),
	"profileRequest":        reflect.TypeFor[profileRequest](),
	"setSecretRequest":      reflect.TypeFor[setSecretRequest](),
	"subscribeRequest":      reflect.TypeFor[subscribeRequest](),
	"tokenRequest":          reflect.TypeFor[tokenRequest](),
	"unregisterRequest":     reflect.TypeFor[unregisterRequest](),
	"userRequest":           reflect.TypeFor[userRequest](),
	"githubRefreshRequest":  reflect.TypeFor[githubRefreshRequest](),
	"userKeyRequest":        reflect.TypeFor[userKeyRequest](),
	"userStateRequest":      reflect.TypeFor[userStateRequest](),
}

// routeBodies reads this package's own source: each route the mux
// registers, the Server method that answers it, and the declared type of
// the variable that method decodes its body into (s.read or s.readStrict).
// The answer is that type's spelling, or an error naming what was found.
func routeBodies(t *testing.T, dir string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	methods := map[string]*ast.FuncDecl{}
	for _, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
				if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
					if id, ok := star.X.(*ast.Ident); ok && id.Name == "Server" {
						methods[fn.Name.Name] = fn
					}
				}
			}
		}
	}
	spell := func(e ast.Expr) string {
		var b strings.Builder
		printer.Fprint(&b, fset, e)
		return b.String()
	}
	out := map[string]string{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "HandleFunc" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			route, _ := strconv.Unquote(lit.Value)
			// The handler is the last method value of s in the wrapping
			// expression: g(s.audited("user", s.user)) answers with s.user.
			var handler string
			calls := map[ast.Expr]bool{}
			ast.Inspect(call.Args[1], func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					calls[c.Fun] = true
				}
				if sel, ok := n.(*ast.SelectorExpr); ok && !calls[sel] && methods[sel.Sel.Name] != nil {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "s" {
						handler = sel.Sel.Name
					}
				}
				return true
			})
			if handler == "" {
				out[route] = "no Server method answers it"
				return true
			}
			out[route] = "handler " + handler + " decodes no body"
			fn := methods[handler]
			decls := map[string]ast.Expr{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if vs, ok := n.(*ast.ValueSpec); ok && vs.Type != nil {
					for _, name := range vs.Names {
						decls[name.Name] = vs.Type
					}
				}
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) != 3 {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "read" && sel.Sel.Name != "readStrict") {
					return true
				}
				u, ok := c.Args[2].(*ast.UnaryExpr)
				if !ok || u.Op != token.AND {
					out[route] = "handler " + handler + " decodes into something other than &variable"
					return true
				}
				id, _ := u.X.(*ast.Ident)
				typ, known := decls[id.Name]
				switch {
				case !known:
					out[route] = "handler " + handler + " decodes into " + id.Name + ", declared elsewhere"
				case isStruct(typ):
					out[route] = "handler " + handler + " decodes an anonymous struct; name it"
				default:
					out[route] = spell(typ)
				}
				return true
			})
			return true
		})
	}
	return out
}

func isStruct(e ast.Expr) bool { _, ok := e.(*ast.StructType); return ok }

// Every field a capability route's handler decodes is classified: some
// capability on that route allows or marks it, or not_exposed names it. And
// every classified field is one the handler decodes. A field a handler gains
// later fails here by name until someone classifies it.
func TestEveryRequestFieldIsClassified(t *testing.T) {
	list, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range fieldDrift(routeBodies(t, "."), list, requestTypes) {
		t.Error(p)
	}
}

func fieldDrift(bodies map[string]string, list capabilities.List, types map[string]reflect.Type) []string {
	classified := map[string][]string{}
	for _, c := range list.Capabilities {
		if !capabilities.HasBody(c.Route) {
			continue
		}
		classified[c.Route] = append(classified[c.Route], c.Allow...)
		for f := range c.Marks {
			classified[c.Route] = append(classified[c.Route], f)
		}
	}
	hidden := map[string][]string{}
	for _, r := range list.NotExposed {
		for route, fields := range r.Fields {
			hidden[route] = append(hidden[route], fields...)
			if _, ok := classified[route]; !ok {
				classified[route] = nil
			}
		}
	}
	var problems []string
	for _, route := range slices.Sorted(mapsKeys(classified)) {
		spelled, found := bodies[route]
		if !found {
			problems = append(problems, route+": no handler is registered for it")
			continue
		}
		typ, known := types[spelled]
		if !known {
			problems = append(problems, route+": "+spelled+" is not a request type the drift check reads")
			continue
		}
		members := jsonshape.Members(typ)
		// A member whose value has typed members of its own is a parent: its
		// members are classified one by one, and it is never allowed whole.
		parent := func(m string) bool {
			return slices.ContainsFunc(members, func(x string) bool { return strings.HasPrefix(x, m+".") })
		}
		unexposed := func(m string) bool {
			for p := m; ; {
				if slices.Contains(hidden[route], p) {
					return true
				}
				i := strings.LastIndex(p, ".")
				if i < 0 {
					return false
				}
				p = p[:i]
			}
		}
		for _, m := range members {
			if !parent(m) && !slices.Contains(classified[route], m) && !unexposed(m) {
				problems = append(problems, route+": field "+m+" is in no allow list, mark or not_exposed fields")
			}
		}
		for _, f := range append(slices.Clone(classified[route]), hidden[route]...) {
			if !slices.Contains(members, f) {
				problems = append(problems, route+": "+f+" is classified but "+spelled+" has no such field")
			}
		}
		for _, f := range classified[route] {
			if parent(f) {
				problems = append(problems, route+": "+f+" has typed members; allow them by name, as "+f+".<member>")
			}
		}
	}
	return problems
}

func mapsKeys(m map[string][]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// The check fails by name on a field no one classified, a classified field
// the handler does not decode, a type it cannot read, and an anonymous
// request struct.
func TestFieldDriftNamesWhatIsWrong(t *testing.T) {
	list, err := capabilities.Parse([]byte(`{"capabilities":[
		{"id":"a","route":"POST /fixture","allow":["name","gone"]}],
		"not_exposed":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	type fixtureRequest struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	got := strings.Join(fieldDrift(map[string]string{"POST /fixture": "fixtureRequest"}, list,
		map[string]reflect.Type{"fixtureRequest": reflect.TypeFor[fixtureRequest]()}), "\n")
	for _, want := range []string{
		"POST /fixture: field status is in no allow list, mark or not_exposed fields",
		"POST /fixture: gone is classified but fixtureRequest has no such field",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// A member inside a member is classified too: by name, or under an
	// unexposed parent; a parent with typed members is never allowed whole.
	type inner struct {
		Allow []string `json:"allow"`
		Owner string   `json:"owner"`
	}
	type nestedRequest struct {
		Name  string `json:"name"`
		Add   *inner `json:"add"`
		Whole *inner `json:"whole"`
		Gone  *inner `json:"gone"`
	}
	nested, err := capabilities.Parse([]byte(`{"capabilities":[
		{"id":"a","route":"POST /fixture","allow":["name","add.allow","whole"]}],
		"not_exposed":[{"reason":"r","fields":{"POST /fixture":["gone"]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got = strings.Join(fieldDrift(map[string]string{"POST /fixture": "nestedRequest"}, nested,
		map[string]reflect.Type{"nestedRequest": reflect.TypeFor[nestedRequest]()}), "\n")
	for _, want := range []string{
		"POST /fixture: field add.owner is in no allow list, mark or not_exposed fields",
		"POST /fixture: whole has typed members; allow them by name, as whole.<member>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "gone.") || strings.Contains(got, "add.allow") {
		t.Errorf("an unexposed parent's members, or an allowed member, were reported:\n%s", got)
	}
	if got := strings.Join(fieldDrift(map[string]string{"POST /fixture": "otherRequest"}, list, nil), "\n"); !strings.Contains(got, "otherRequest is not a request type the drift check reads") {
		t.Errorf("an unknown type passed: %s", got)
	}
	if got := strings.Join(fieldDrift(map[string]string{}, list, nil), "\n"); !strings.Contains(got, "POST /fixture: no handler is registered for it") {
		t.Errorf("a missing handler passed: %s", got)
	}

	dir := t.TempDir()
	src := `package api
func (s *Server) anon(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if s.read(w, r, &in) {}
}
func (s *Server) routes(mux *http.ServeMux) { mux.HandleFunc("POST /fixture", g(s.audited("x", s.anon))) }
`
	if err := os.WriteFile(filepath.Join(dir, "fixture.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	bodies := routeBodies(t, dir)
	if got := bodies["POST /fixture"]; got != "handler anon decodes an anonymous struct; name it" {
		t.Errorf("an anonymous request struct was read as %q", got)
	}
}
