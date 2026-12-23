package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONRunAppliesAlgoAndDescriptionFlags(t *testing.T) {
	for _, tc := range []struct {
		name        string
		flags       []string
		algo, descr string
		refuse      bool
	}{
		{name: "absent flags preserve JSON", algo: "json", descr: "from JSON"},
		{name: "algorithm overrides JSON", flags: []string{"--algo=args"}, algo: "args", descr: "from JSON"},
		{name: "description overrides JSON", flags: []string{"--descr", "from flag"}, algo: "json", descr: "from flag"},
		{name: "empty description clears JSON", flags: []string{"--descr="}, algo: "json"},
		{name: "invalid override is refused", flags: []string{"--algo=invalid"}, refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent.json")
			if err := os.WriteFile(path, []byte(`{"name":"#json@h","script":"/bin/echo","algo":"json","descr":"from JSON"}`), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			saved := os.Stdin
			os.Stdin = f
			defer func() { os.Stdin = saved }()
			ag, err := describe(append([]string{"-"}, tc.flags...))
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "--algo is json or args") {
					t.Fatalf("invalid override refusal: %v", err)
				}
				return
			}
			if err != nil || ag.Algo != tc.algo || ag.Descr != tc.descr {
				t.Fatalf("JSON+flags algo=%q descr=%q err=%v; want %q %q", ag.Algo, ag.Descr, err, tc.algo, tc.descr)
			}
		})
	}
}

func TestRunJSONUsesExactUniqueFields(t *testing.T) {
	saved := os.Stdin
	defer func() { os.Stdin = saved }()
	for _, body := range []string{`{"Name":"#worker","script":"echo"}`, `{"name":"#a","name":"#b","script":"echo"}`, `{"name":"#a","script":"echo"} {}`} {
		f, err := os.CreateTemp(t.TempDir(), "input")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		os.Stdin = f
		_, err = describe([]string{"-"})
		f.Close()
		if err == nil {
			t.Fatalf("accepted noncanonical JSON %s", body)
		}
	}
}

// ignore_changes is for a runner package's agent.json: run has no reload to compare at.
func TestRunJSONRefusesIgnoreChanges(t *testing.T) {
	saved := os.Stdin
	defer func() { os.Stdin = saved }()
	for body, field := range map[string]string{
		`{"name":"#a","script":"echo"}`:                                         "",
		`{"name":"#a","script":"echo","ignore_changes":["notes"]}`:              "ignore_changes",
		`{"name":"#a","script":"echo","metadata":{"ignore_changes":["notes"]}}`: "metadata",
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.WriteString(body); err != nil {
			t.Fatal(err)
		}
		w.Close()
		os.Stdin = r
		_, err = describe([]string{"-"})
		r.Close()
		if field == "" && err != nil {
			t.Fatalf("%s was refused: %v", body, err)
		}
		if field != "" && (err == nil || !strings.Contains(err.Error(), `unknown field "`+field+`"`)) {
			t.Fatalf("%s: %v, want %q refused by name", body, err, field)
		}
	}
}
