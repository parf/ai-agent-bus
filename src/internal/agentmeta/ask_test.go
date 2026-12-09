package agentmeta

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestAskDispatchNeverFallsIntoNormalWork(t *testing.T) {
	called := 0
	handlers := map[string]AskHandler{"status": func() (string, error) { called++; return "starting: fixture", nil }}
	for _, ask := range []string{"", "status", "unknown", "mcp"} {
		body, handled, err := DispatchAsk(ask, handlers)
		if err != nil || handled != (ask != "") {
			t.Fatalf("%s: %s %v %v", ask, body, handled, err)
		}
		if ask == "status" && body != "starting: fixture" {
			t.Fatal(body)
		}
		if ask != "" && ask != "status" && body != "unsupported: "+ask {
			t.Fatal(body)
		}
	}
	if called != 1 {
		t.Fatal(called)
	}
}

func TestManifestDeclaresExtraAsksInBothHelpForms(t *testing.T) {
	for _, c := range []struct {
		field string
		asks  []string
	}{
		{"", []string{"help"}},
		{`,"asks":[]`, []string{"help"}},
		{`,"asks":["status","help-json"]`, []string{"help", "status", "help-json"}},
	} {
		m, err := Decode([]byte(`{"description":"fixture"` + c.field + `}`))
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		plain, err := m.Answer(dir, "help", nil, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plain, "Asks:") != (len(c.asks) > 1) || len(c.asks) > 1 && !strings.Contains(plain, "\nAsks: status, help-json\n") {
			t.Fatalf("%s: plain help = %q", c.field, plain)
		}
		machine, err := m.Answer(dir, "help-json", nil, true)
		var data helpData
		if err != nil || json.Unmarshal([]byte(machine), &data) != nil || !slices.Equal(data.Asks, c.asks) {
			t.Fatalf("%s: machine asks = %v, want %v (%v)", c.field, data.Asks, c.asks, err)
		}
	}
	for _, bad := range []string{`"none"`, `null`, `["unknown"]`, `["help"]`, `["status","status"]`} {
		if _, err := Decode([]byte(`{"description":"fixture","asks":` + bad + `}`)); err == nil || !strings.Contains(err.Error(), "ask") {
			t.Fatalf("asks %s: %v", bad, err)
		}
	}
}
