package jsonshape

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTypedMapKeysAreUnique(t *testing.T) {
	type entry struct {
		Enabled bool `json:"enabled"`
	}
	var out map[string]entry
	if err := Decode(strings.NewReader(`{"hello":{"enabled":true},"hello":{"enabled":false}}`), &out); err == nil {
		t.Fatal("duplicate host entry accepted")
	}
	if err := Decode(strings.NewReader(`{"hello":{"enabled":true},"other":{"enabled":false}}`), &out); err != nil {
		t.Fatalf("distinct entries refused: %v", err)
	}
}

// Members names exactly what Decode accepts: tags, lowercased untagged
// names, an embedded struct's fields promoted, nothing unexported or "-".
func TestMembersAreWhatDecodeAccepts(t *testing.T) {
	type inner struct {
		Owner string `json:"owner"`
	}
	type request struct {
		inner
		Name    string `json:"name"`
		Plain   string
		Skipped string `json:"-"`
		hidden  string
	}
	want := []string{"owner", "name", "plain"}
	type leaf struct {
		URI string `json:"uri"`
	}
	type nested struct {
		One    *leaf           `json:"one"`
		Many   []leaf          `json:"many"`
		ByName map[string]leaf `json:"by_name"`
		Raw    json.RawMessage `json:"raw"`
		Tags   []string        `json:"tags"`
	}
	nestedWant := []string{"one", "one.uri", "many", "many.uri", "by_name", "by_name.*.uri", "raw", "tags"}
	if got := Members(reflect.TypeFor[nested]()); !reflect.DeepEqual(got, nestedWant) {
		t.Fatalf("nested Members = %v, want %v", got, nestedWant)
	}
	var n nested
	if err := Decode(strings.NewReader(`{"one":{"other":1}}`), &n); err == nil {
		t.Error("Decode accepted a nested member Members does not name")
	}
	if got := Members(reflect.TypeFor[*request]()); !reflect.DeepEqual(got, want) {
		t.Fatalf("Members = %v, want %v", got, want)
	}
	for _, m := range want {
		var r request
		if err := Decode(strings.NewReader(`{"`+m+`":"x"}`), &r); err != nil {
			t.Errorf("Decode refused member %s: %v", m, err)
		}
	}
	for _, m := range []string{"skipped", "hidden", "inner", "Name"} {
		var r request
		if err := Decode(strings.NewReader(`{"`+m+`":"x"}`), &r); err == nil {
			t.Errorf("Decode accepted %s, which Members does not name", m)
		}
	}
	_ = request{}.hidden
}
