package jsonshape

import (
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
