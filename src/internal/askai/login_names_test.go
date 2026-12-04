package askai

import (
	"encoding/json"
	"os"
	"testing"
)

// One table, also read by the Web Face's test (web/test/login-names.test.ts),
// so the runner's rule and the panel's cannot drift apart (MACP1 slice 2).
func TestLoginNamesFollowTheSharedTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/login-names.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Names []struct {
			Name   string
			Linux  bool
			Darwin bool
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Names) == 0 {
		t.Fatalf("table: %v", err)
	}
	for _, c := range table.Names {
		if got := LoginName("linux", c.Name); got != c.Linux {
			t.Errorf("linux %q: %v, want %v", c.Name, got, c.Linux)
		}
		if got := LoginName("darwin", c.Name); got != c.Darwin {
			t.Errorf("darwin %q: %v, want %v", c.Name, got, c.Darwin)
		}
	}
}
