package capabilities

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The route leg reads the route inventory of docs/09-daemon-api.md, which
// TestEveryRegisteredRouteHasAContractRow (src/internal/api) pins both ways to
// the routes the daemon registers.
var routeRow = regexp.MustCompile("(?m)^\\| `([A-Z]+ /[^`]*)` \\| (stable|unstable) \\| (.+) \\|$")

func routeTable(t *testing.T) string {
	t.Helper()
	doc, err := os.ReadFile("../../../docs/09-daemon-api.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

func routesOf(table string) []string {
	var out []string
	for _, m := range routeRow.FindAllStringSubmatch(table, -1) {
		out = append(out, m[1])
	}
	return out
}

func load(t *testing.T) List {
	t.Helper()
	l, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestEveryDaemonRouteIsOfferedOrNotExposed(t *testing.T) {
	routes := routesOf(routeTable(t))
	if len(routes) < 50 {
		t.Fatalf("read only %d routes from the route inventory; the table is no longer read", len(routes))
	}
	for _, p := range load(t).Diff(Routes, routes) {
		t.Error(p)
	}
}

// A route the daemon gains fails the check by name, even though every route
// the list names still exists: the check runs both ways, not as a subset.
func TestANewRouteFailsTheCheck(t *testing.T) {
	table := routeTable(t) + "\n| `POST /fixture-route` | unstable | [route groups](#node) |\n"
	got := strings.Join(load(t).Diff(Routes, routesOf(table)), "\n")
	if !strings.Contains(got, `route "POST /fixture-route"`) {
		t.Errorf("an added route row is not named: %q", got)
	}
}

// Dropping a capability fails the check naming its route, for every route
// only one capability offers.
func TestDroppingACapabilityNamesItsRoute(t *testing.T) {
	l := load(t)
	routes := routesOf(routeTable(t))
	backers := map[string]int{}
	for _, c := range l.Capabilities {
		backers[c.Route]++
	}
	checked := 0
	for i, c := range l.Capabilities {
		if c.Route == "" || backers[c.Route] != 1 {
			continue
		}
		checked++
		dropped := l
		dropped.Capabilities = slices.Delete(slices.Clone(l.Capabilities), i, i+1)
		got := strings.Join(dropped.Diff(Routes, routes), "\n")
		if !strings.Contains(got, `route "`+c.Route+`"`) {
			t.Errorf("without %s the check does not name %s: %q", c.ID, c.Route, got)
		}
	}
	if checked < 10 {
		t.Fatalf("only %d capabilities have a route of their own", checked)
	}
}

// A route the list names that the core no longer has, after a rename, is
// named as stale.
func TestARenamedRouteIsStale(t *testing.T) {
	table := strings.Replace(routeTable(t), "| `POST /user/github-refresh` | unstable", "| `POST /user/github-import` | unstable", 1)
	got := strings.Join(load(t).Diff(Routes, routesOf(table)), "\n")
	for _, want := range []string{`names route "POST /user/github-refresh", which the core no longer has`, `has route "POST /user/github-import"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a renamed route is not named as %q: %q", want, got)
		}
	}
}

func TestTheListKeepsItsOwnRules(t *testing.T) {
	for _, tc := range []struct{ why, list, want string }{
		{"a repeated id", `{"capabilities":[{"id":"a","route":"GET /x"},{"id":"a","route":"GET /y"}],"not_exposed":[]}`, "capability a is listed twice"},
		{"a route and a verb", `{"capabilities":[{"id":"a","route":"GET /x","verb":"v"}],"not_exposed":[]}`, "neither or both"},
		{"neither", `{"capabilities":[{"id":"a"}],"not_exposed":[]}`, "neither or both"},
		{"offered and hidden", `{"capabilities":[{"id":"a","route":"GET /x"}],"not_exposed":[{"reason":"r","routes":["GET /x"]}]}`, `route "GET /x" is both`},
		{"a command offered and hidden", `{"capabilities":[{"id":"a","route":"GET /x","cli":"ls"}],"not_exposed":[{"reason":"r","cli":["ls"]}]}`, `command "ls" is both`},
		{"hidden twice", `{"capabilities":[],"not_exposed":[{"reason":"r","verbs":["read"]},{"reason":"s","verbs":["read"]}]}`, `verb "read" is not exposed twice`},
		{"no reason", `{"capabilities":[],"not_exposed":[{"reason":"","routes":["GET /x"]}]}`, "has no reason"},
		{"an unknown field", `{"capabilities":[{"id":"a","route":"GET /x","danger":true}],"not_exposed":[]}`, "unknown field"},
		{"a destructive sibling with no mark", `{"capabilities":[{"id":"a","route":"POST /m","allow":["name"]},{"id":"b","route":"POST /m","allow":["name"],"destructive":true}],"not_exposed":[]}`, "capability b is destructive and shares POST /m with a plain one"},
		{"a verb with marks", `{"capabilities":[{"id":"a","verb":"v","marks":{"x":"y"}}],"not_exposed":[]}`, "marks body fields but names no route"},
		{"a mark of false", `{"capabilities":[{"id":"a","route":"POST /m","marks":{"x":false}}],"not_exposed":[]}`, "a mark is null, a string or true"},
		{"a mark of a number", `{"capabilities":[{"id":"a","route":"POST /m","marks":{"x":1}}],"not_exposed":[]}`, "a mark is null, a string or true"},
		{"an empty mark", `{"capabilities":[{"id":"a","route":"POST /m","marks":{"x":""}}],"not_exposed":[]}`, "a mark is null, a string or true"},
		{"a verb that allows", `{"capabilities":[{"id":"a","verb":"v","allow":["x"]}],"not_exposed":[]}`, "allows body fields but its route or verb takes no body"},
		{"a read that allows", `{"capabilities":[{"id":"a","route":"GET /x","allow":["x"]}],"not_exposed":[]}`, "allows body fields but its route or verb takes no body"},
		{"a body with no allow list", `{"capabilities":[{"id":"a","route":"POST /m"}],"not_exposed":[]}`, "capability a takes a body and allows no field of it"},
		{"a field marked and allowed", `{"capabilities":[{"id":"a","route":"POST /m","marks":{"x":"y"},"allow":["x"]}],"not_exposed":[]}`, "both marks and allows x"},
		{"a sibling's mark allowed", `{"capabilities":[{"id":"a","route":"POST /m","allow":["name","status"]},{"id":"b","route":"POST /m","allow":["name"],"destructive":true,"marks":{"status":"off"}}],"not_exposed":[]}`, "capability a allows status, which b marks"},
		{"an unsent field also sent", `{"capabilities":[{"id":"a","route":"POST /m","allow":["x"]}],"not_exposed":[{"reason":"r","fields":{"POST /m":["x"]}}]}`, "field x of POST /m is both sent by a capability and not exposed"},
		{"an unsent field twice", `{"capabilities":[{"id":"a","route":"POST /m","allow":["x"]}],"not_exposed":[{"reason":"r","fields":{"POST /m":["y"]}},{"reason":"s","fields":{"POST /m":["y"]}}]}`, "field y of POST /m is not exposed twice"},
		{"a map's members by name", `{"capabilities":[{"id":"a","route":"POST /m","allow":["x.*.y"]}],"not_exposed":[]}`, "a map's keys are the caller's"},
		{"a nested mark", `{"capabilities":[{"id":"a","route":"POST /m","allow":["name"],"marks":{"x.y":"z"}}],"not_exposed":[]}`, "a mark is a top-level field"},
		{"an unexposed parent of a sent member", `{"capabilities":[{"id":"a","route":"POST /m","allow":["x.y"]}],"not_exposed":[{"reason":"r","fields":{"POST /m":["x"]}}]}`, "field x of POST /m is not exposed, yet a capability sends x.y inside it"},
		{"unsent fields of no capability's route", `{"capabilities":[{"id":"a","route":"POST /m","allow":["x"]}],"not_exposed":[{"reason":"r","fields":{"POST /n":["y"]}}]}`, "not_exposed fields name POST /n, which is no capability's body route"},
	} {
		if _, err := Parse([]byte(tc.list)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.why, err, tc.want)
		}
	}
	for _, ok := range []string{
		`{"capabilities":[{"id":"a","route":"POST /m","allow":["name"]},{"id":"b","route":"POST /m","allow":["name"],"destructive":true,"marks":{"status":"off"}}],"not_exposed":[]}`,
		`{"capabilities":[{"id":"a","route":"POST /m","allow":["name"],"destructive":true},{"id":"b","route":"POST /m","allow":["name"],"destructive":true}],"not_exposed":[]}`,
		`{"capabilities":[{"id":"a","route":"POST /m","allow":["name"]},{"id":"b","route":"POST /m","allow":["name"]}],"not_exposed":[]}`,
	} {
		if _, err := Parse([]byte(ok)); err != nil {
			t.Errorf("one route behind two capabilities told apart, or alike in danger, is refused: %v", err)
		}
	}
}

// The host-file verbs are the Web Face's alone and never reach an AI, as a
// tool or as an Ask AI proposal the Web Face would execute.
func TestHostFilesAreNeverOfferedToAnAI(t *testing.T) {
	l := load(t)
	seen := 0
	for _, c := range l.Capabilities {
		if c.Verb != "read" && c.Verb != "write" {
			continue
		}
		seen++
		if c.AIOffered() {
			t.Errorf("%s is offered to an AI", c.ID)
		}
		if !c.Offered(Web) {
			t.Errorf("%s is not offered by the Web Face", c.ID)
		}
	}
	if seen != 2 {
		t.Fatalf("found %d host-file capabilities, want read and write", seen)
	}
	if !(Capability{ID: "x", Route: "GET /x"}).AIOffered() {
		t.Error("a capability of both faces is not offered to an AI")
	}
}

func TestOneFaceAloneSaysWhy(t *testing.T) {
	for _, tc := range []struct{ why, list, want string }{
		{"an unknown face", `{"capabilities":[{"id":"a","route":"GET /x","faces":["cli"],"reason":"r"}],"not_exposed":[]}`, `unknown face "cli"`},
		{"one face, no reason", `{"capabilities":[{"id":"a","route":"GET /x","faces":["web"]}],"not_exposed":[]}`, "needs a reason"},
		{"a reason, both faces", `{"capabilities":[{"id":"a","route":"GET /x","reason":"r"}],"not_exposed":[]}`, "needs a reason"},
	} {
		if _, err := Parse([]byte(tc.list)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.why, err, tc.want)
		}
	}
}
