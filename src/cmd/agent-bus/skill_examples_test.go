package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

func TestAdminSkillCLIExamplesParse(t *testing.T) {
	files, err := filepath.Glob("../../plugin/skills/*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	// Inline snippets or lines of a shell example, one simple command each.
	commands := regexp.MustCompile("(?m)(?:^[ \t]*|`)(agent-bus[ \t]+[^`\n]+)")
	count := 0
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range commands.FindAllStringSubmatch(string(text), -1) {
			command := match[1]
			// Split shell quoting as data, without evaluating the command.
			out, err := exec.Command("python3", "-B", "-c", "import json, shlex, sys; print(json.dumps(shlex.split(sys.argv[1])))", command).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: split %q: %v: %s", file, command, err, out)
			}
			var args []string
			if err := json.Unmarshal(out, &args); err != nil {
				t.Fatal(err)
			}
			if len(args) < 2 || args[0] != "agent-bus" || args[1] != "call" {
				t.Fatalf("%s: no parser check for %q", file, command)
			}
			if _, err := parseCall(args[2:]); err != nil {
				t.Errorf("%s: %s: %v", file, command, err)
			}
			count++
		}
	}
	if count == 0 {
		t.Fatal("no agent-bus command examples in the admin skills")
	}
}
