package agentmeta

import (
	"strings"
	"testing"
)

func TestIgnoreChangesEntries(t *testing.T) {
	decode := func(value string) error {
		m, err := Decode([]byte(`{"description":"d","ignore_changes":` + value + `}`))
		if err == nil && value == `["notes","data/cache.json"]` && len(m.IgnoreChanges) != 2 {
			t.Errorf("read as %q", m.IgnoreChanges)
		}
		return err
	}
	for _, value := range []string{`[]`, `["notes","data/cache.json"]`, `["a b/..c",".hidden","x."]`} {
		if err := decode(value); err != nil {
			t.Errorf("%s was refused: %v", value, err)
		}
	}
	for value, why := range map[string]string{
		`null`:        "must be an array of strings",
		`"notes"`:     "must be an array of strings",
		`{"notes":1}`: "must be an array of strings",
		`[1]`:         "must be an array of strings",
		`[["notes"]]`: "must be an array of strings",
		`[null]`:      "must be an array of strings",
		`["ok",null]`: "must be an array of strings",
		`["ok",""]`:   `"" is empty`,
		`["/etc"]`:    `"/etc" is absolute`,
		`["a\\b"]`:    `"a\\b" has a backslash`,
		`["*.md"]`:    `"*.md" has a wildcard`,
		`["a?"]`:      `"a?" has a wildcard`,
		`["[ab]"]`:    `"[ab]" has a wildcard`,
		`["notes/"]`:  `"notes/" has a doubled or trailing /`,
		`["a//b"]`:    `"a//b" has a doubled or trailing /`,
		`["."]`:       `"." has a "." part`,
		`["./notes"]`: `"./notes" has a "." part`,
		`["a/./b"]`:   `"a/./b" has a "." part`,
		`[".."]`:      `".." has a ".." part`,
		`["../up"]`:   `"../up" has a ".." part`,
		`["a/../b"]`:  `"a/../b" has a ".." part`,
	} {
		if err := decode(value); err == nil || !strings.Contains(err.Error(), "ignore_changes "+why) {
			t.Errorf("%s: %v, want ignore_changes %s", value, err, why)
		}
	}
}
