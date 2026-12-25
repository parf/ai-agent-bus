package api

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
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
		if ok, err := build.Default.MatchFile(dir, e.Name()); err != nil || !ok {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	// Types resolve every call to what it calls: an aliased import, a
	// renamed receiver or a method value cannot hide a decode.
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	if _, err := conf.Check("api", fset, files, info); err != nil {
		t.Fatal(err)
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
	// Everything in the package that reads a request body, directly or
	// through another: a handler that decodes through any of them, beside
	// its one s.read, would accept a second shape the check never reads.
	bodyReaders, opaqueIn := readersOf(files, info)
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
			reads := 0
			var indirect, opaque []string
			request := requestParam(fn, info)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					target, static, skip := calleeOf(x, info)
					switch {
					case skip:
					case !static:
						if why := opaqueCall(x, target, request, info); why != "" {
							opaque = append(opaque, why)
						}
					case serverRead(target):
						reads++
					case bodyReaders[target]:
						indirect = append(indirect, target)
					}
					if static && !serverRead(target) && opaqueIn[target] != "" {
						opaque = append(opaque, opaqueIn[target]+" in "+target)
					}
				case *ast.SelectorExpr:
					if x.Sel.Name == "Body" {
						indirect = append(indirect, "the request's Body")
					}
				}
				return true
			})
			if len(opaque) > 0 {
				out[route] = fmt.Sprintf("handler %s calls %s, which the drift check cannot follow; call a named function or method", handler, strings.Join(opaque, ", "))
				return true
			}
			if reads > 1 || len(indirect) > 0 {
				out[route] = fmt.Sprintf("handler %s decodes %d times directly and through %v; it must decode once, with s.read", handler, reads, indirect)
				return true
			}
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
				if target, static, _ := calleeOf(c, info); !static || !serverRead(target) {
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

// calleeOf names the function a call reaches, when the types fix it: a
// package function or a method of a concrete type, by its full name. A call through a func value, a func field or an
// interface is not static: its name is what the call goes through. A
// conversion, a builtin and a function literal called in place are skipped;
// a literal's body is walked with its handler.
func calleeOf(c *ast.CallExpr, info *types.Info) (name string, static, skip bool) {
	if tv := info.Types[c.Fun]; tv.IsType() || tv.IsBuiltin() {
		return "", false, true
	}
	fun := ast.Unparen(c.Fun)
	switch x := fun.(type) {
	case *ast.IndexExpr:
		fun = x.X
	case *ast.IndexListExpr:
		fun = x.X
	}
	switch f := fun.(type) {
	case *ast.FuncLit:
		return "", false, true
	case *ast.Ident:
		if fn, ok := info.Uses[f].(*types.Func); ok {
			return funcName(fn), true, false
		}
		return typeName(info.TypeOf(f)), false, false
	case *ast.SelectorExpr:
		if sel := info.Selections[f]; sel != nil {
			if sel.Kind() == types.MethodVal && !types.IsInterface(sel.Recv()) {
				return funcName(sel.Obj().(*types.Func)), true, false
			}
			if sel.Kind() == types.MethodVal {
				return typeName(sel.Recv()) + "." + f.Sel.Name, false, false
			}
			return typeName(sel.Recv()) + "." + f.Sel.Name, false, false
		}
		if fn, ok := info.Uses[f.Sel].(*types.Func); ok {
			return funcName(fn), true, false
		}
		return typeName(info.TypeOf(f)), false, false
	}
	return types.ExprString(c.Fun), false, false
}

// funcName is a function's full name: "(*api.Server).read" for a method,
// "api.decodeRequest" for a function, "encoding/json.Unmarshal" outside.
func funcName(fn *types.Func) string { return fn.FullName() }

// serverRead is whether a call's target is the Server's own decode.
func serverRead(target string) bool {
	return target == "(*api.Server).read" || target == "(*api.Server).readStrict"
}

func typeName(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	return types.TypeString(t, nil)
}

// knownOpaque are the calls a capability handler may make through a value
// the types cannot follow. Each is handed no request: a call that is given
// the request, or its body, is never known.
var knownOpaque = map[string]string{
	"error.Error":           "an error's text",
	"context.Context.Value": "what the guard noted about the request",
	"github.com/parf/ai-agent-bus/internal/ports.Journal.Audit": "the audit log, written after the decode",
	"net/http.ResponseWriter.Header":                            "the answer's headers",
	"net/http.ResponseWriter.Write":                             "the answer's body",
	"net/http.ResponseWriter.WriteHeader":                       "the answer's status",
	"interface{RetryAfter() time.Duration}.RetryAfter":          "a busy error's wait",
}

// opaqueCall names a call the check cannot follow, or "" when it is known.
func opaqueCall(c *ast.CallExpr, target string, request types.Object, info *types.Info) string {
	given := false
	reader := types.NewInterfaceType([]*types.Func{types.NewFunc(token.NoPos, nil, "Read",
		types.NewSignatureType(nil, nil, nil,
			types.NewTuple(types.NewVar(token.NoPos, nil, "p", types.NewSlice(types.Typ[types.Byte]))),
			types.NewTuple(types.NewVar(token.NoPos, nil, "n", types.Typ[types.Int]), types.NewVar(token.NoPos, nil, "err", types.Universe.Lookup("error").Type())),
			false))}, nil).Complete()
	for _, a := range c.Args {
		if t := info.TypeOf(a); t != nil && (typeName(t) == "net/http.Request" || types.Implements(t, reader)) {
			given = true
		}
		// The request is handed over when it, or a value holding it, is an
		// argument; a call's result in an argument is that call's business,
		// checked on its own.
		ast.Inspect(a, func(n ast.Node) bool {
			if _, ok := n.(*ast.CallExpr); ok {
				return false
			}
			if id, ok := n.(*ast.Ident); ok && request != nil && info.Uses[id] == request {
				given = true
			}
			return !given
		})
	}
	if _, known := knownOpaque[target]; known && !given {
		return ""
	}
	return types.ExprString(c.Fun) + " (" + target + ")"
}

// requestParam is the handler's *http.Request parameter.
func requestParam(fn *ast.FuncDecl, info *types.Info) types.Object {
	for _, f := range fn.Type.Params.List {
		for _, n := range f.Names {
			if o := info.Defs[n]; o != nil && typeName(o.Type()) == "net/http.Request" {
				return o
			}
		}
	}
	return nil
}

// bodyReadersOutside are the calls outside the package that read a body.
var bodyReadersOutside = []string{
	"encoding/json.NewDecoder", "encoding/json.Unmarshal", "(*encoding/json.Decoder).Decode",
	"github.com/parf/ai-agent-bus/internal/jsonshape.Decode",
	"(*net/http.Request).ParseForm", "(*net/http.Request).ParseMultipartForm",
	"(*net/http.Request).FormValue", "(*net/http.Request).PostFormValue",
	"(*net/http.Request).FormFile", "(*net/http.Request).MultipartReader",
}

// readersOf is every function and method of the package that reads a
// request body: it touches a Body, decodes JSON, or calls one that does.
// Beside it, opaque is each function's first call the check cannot follow,
// its own or one in a function it calls, named with the way it is reached:
// a helper delegating through a func value or an interface hides a decode
// as well as a handler would.
func readersOf(files []*ast.File, info *types.Info) (readers map[string]bool, opaque map[string]string) {
	readers, opaque = map[string]bool{}, map[string]string{}
	for _, r := range bodyReadersOutside {
		readers[r] = true
	}
	calls := map[string][]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := funcName(info.Defs[fn.Name].(*types.Func))
			request := requestParam(fn, info)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					c, static, skip := calleeOf(x, info)
					switch {
					case skip:
					case static:
						calls[name] = append(calls[name], c)
					case opaque[name] == "":
						opaque[name] = opaqueCall(x, c, request, info)
					}
				case *ast.SelectorExpr:
					if x.Sel.Name == "Body" {
						readers[name] = true
					}
				}
				return true
			})
		}
	}
	for changed := true; changed; {
		changed = false
		for name, callees := range calls {
			for _, c := range callees {
				if !readers[name] && readers[c] {
					readers[name], changed = true, true
				}
				if opaque[name] == "" && opaque[c] != "" {
					opaque[name], changed = opaque[c]+" in "+c, true
				}
			}
		}
	}
	return readers, opaque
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
		if strings.Contains(spelled, " ") {
			// What the scan found instead of a type, in its own words.
			problems = append(problems, route+": "+spelled)
			continue
		}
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

import (
	"encoding/json"
	js "encoding/json"
	"io"
	"net/http"
)

type Server struct {
	d   decoder
	k   keeper
	err error
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, v any) bool { return json.NewDecoder(r.Body).Decode(v) == nil }
func (s *Server) audited(string, http.HandlerFunc) http.HandlerFunc { return nil }
func g(h http.HandlerFunc) http.HandlerFunc { return h }
func decodeRequest(io.Reader, any) {}

type oneRequest struct{ Name string }
type decoder interface{ decode(*http.Request) }
type keeper interface{ decode(*http.Request) }

func (s *Server) anon(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if s.read(w, r, &in) {
	}
}
func (s *Server) twice(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	var again oneRequest
	if s.read(w, r, &again) {
	}
}
func (s *Server) helped(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	s.extra(r)
}
func (s *Server) extra(r *http.Request) { decodeRequest(r.Body, nil) }
func (s *Server) aliased(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	var raw []byte
	_ = js.Unmarshal(raw, &in)
}
func (s *Server) viaValue(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	more := s.extra
	more(r)
}
func (s *Server) viaInterface(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	s.d.decode(r)
}
func (s *Server) known(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	_ = s.err.Error()
}
func (s *Server) handed(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	s.k.decode(r)
}
func (s *Server) viaHelper(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if s.read(w, r, &in) {
	}
	s.delegate(r)
}
func (s *Server) delegate(r *http.Request) {
	f := s.extra
	f(r)
}

type lookalike struct{}

func (lookalike) read(w http.ResponseWriter, r *http.Request, v any) bool { _ = r.Body; return true }
func (s *Server) notServer(w http.ResponseWriter, r *http.Request) {
	var in oneRequest
	if (lookalike{}).read(w, r, &in) {
	}
}
func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /fixture", g(s.audited("x", s.anon)))
	mux.HandleFunc("POST /twice", g(s.twice))
	mux.HandleFunc("POST /helped", g(s.helped))
	mux.HandleFunc("POST /aliased", g(s.aliased))
	mux.HandleFunc("POST /value", g(s.viaValue))
	mux.HandleFunc("POST /interface", g(s.viaInterface))
	mux.HandleFunc("POST /known", g(s.known))
	mux.HandleFunc("POST /handed", g(s.handed))
	mux.HandleFunc("POST /helper", g(s.viaHelper))
	mux.HandleFunc("POST /lookalike", g(s.notServer))
}
`
	if err := os.WriteFile(filepath.Join(dir, "fixture.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	// A known call stays known only while it is handed no request.
	knownOpaque["api.keeper.decode"] = "a fixture"
	defer delete(knownOpaque, "api.keeper.decode")
	bodies := routeBodies(t, dir)
	if got := bodies["POST /fixture"]; got != "handler anon decodes an anonymous struct; name it" {
		t.Errorf("an anonymous request struct was read as %q", got)
	}
	// One decode, with s.read: a second one, or a helper that reads the
	// body too, would accept a shape the check never reads.
	if got := bodies["POST /twice"]; got != "handler twice decodes 2 times directly and through []; it must decode once, with s.read" {
		t.Errorf("a handler decoding twice was read as %q", got)
	}
	if got := bodies["POST /helped"]; got != "handler helped decodes 1 times directly and through [(*api.Server).extra]; it must decode once, with s.read" {
		t.Errorf("a handler decoding through a helper was read as %q", got)
	}
	if got := bodies["POST /aliased"]; got != "handler aliased decodes 1 times directly and through [encoding/json.Unmarshal]; it must decode once, with s.read" {
		t.Errorf("a decode through an aliased import was read as %q", got)
	}
	// A call the types cannot follow fails by name, unless it is a known
	// one handed no request.
	for route, want := range map[string]string{
		"POST /value":     "handler viaValue calls more (func(r *net/http.Request)), which the drift check cannot follow; call a named function or method",
		"POST /interface": "handler viaInterface calls s.d.decode (api.decoder.decode), which the drift check cannot follow; call a named function or method",
		"POST /known":     "oneRequest",
		"POST /helper":    "handler viaHelper calls f (func(r *net/http.Request)) in (*api.Server).delegate, which the drift check cannot follow; call a named function or method",
		"POST /lookalike": "handler notServer decodes 0 times directly and through [(api.lookalike).read]; it must decode once, with s.read",
		"POST /handed":    "handler handed calls s.k.decode (api.keeper.decode), which the drift check cannot follow; call a named function or method",
	} {
		if got := bodies[route]; got != want {
			t.Errorf("%s was read as %q, want %q", route, got, want)
		}
	}
}

// A known call is known by its package's path, never its name: a look-alike
// ports package's Journal is not the audit log.
func TestKnownCallsAreKnownByPath(t *testing.T) {
	audit := types.NewFunc(token.NoPos, nil, "Audit", types.NewSignatureType(nil, nil, nil, nil, nil, false))
	for path, want := range map[string]bool{"github.com/parf/ai-agent-bus/internal/ports": true, "example.com/ports": false} {
		journal := types.NewNamed(types.NewTypeName(token.NoPos, types.NewPackage(path, "ports"), "Journal", nil),
			types.NewInterfaceType([]*types.Func{audit}, nil).Complete(), nil)
		if _, known := knownOpaque[typeName(journal)+".Audit"]; known != want {
			t.Errorf("%s.Journal.Audit known = %v", path, known)
		}
	}
}
