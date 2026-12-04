package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An agent-bus command example as written in a skill: at the start of a line
// or inside a backtick span, optionally behind a `$ ` shell prompt and any
// number of NAME=value environment assignments. The capture group is the
// command itself, from `agent-bus` to the end of the line or the closing
// backtick, so prompt and env prefixes are checked rather than skipped.
var skillCommand = regexp.MustCompile("(?m)(?:^[ \t]*|`)(?:\\$[ \t]+)?(?:[A-Za-z_][A-Za-z0-9_]*=[^ \t\n`]*[ \t]+)*(agent-bus[ \t]+[^`\n]+)")

func skillCommands(text string) []string {
	var out []string
	for _, m := range skillCommand.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// shellSplit tokenizes a command line the way a POSIX shell quote-splits it,
// without evaluating anything: single quotes are literal, double quotes allow
// the shell's backslash escapes, and an unquoted backslash escapes the next
// rune. It replaces a shell-out to python3's shlex, so the test needs no
// interpreter on PATH.
func shellSplit(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inWord := false
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		switch c := r[i]; c {
		case ' ', '\t':
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\'':
			inWord = true
			i++
			for i < len(r) && r[i] != '\'' {
				cur.WriteRune(r[i])
				i++
			}
			if i >= len(r) {
				return nil, errors.New("unterminated single quote")
			}
		case '"':
			inWord = true
			i++
			for i < len(r) && r[i] != '"' {
				if r[i] == '\\' && i+1 < len(r) {
					if n := r[i+1]; n == '"' || n == '\\' || n == '$' || n == '`' {
						cur.WriteRune(n)
						i += 2
						continue
					}
				}
				cur.WriteRune(r[i])
				i++
			}
			if i >= len(r) {
				return nil, errors.New("unterminated double quote")
			}
		case '\\':
			inWord = true
			if i+1 < len(r) {
				i++
				cur.WriteRune(r[i])
			}
		default:
			inWord = true
			cur.WriteRune(c)
		}
	}
	if inWord {
		args = append(args, cur.String())
	}
	return args, nil
}

// checkCommand runs a skill's extracted command through the same gate the real
// skills are held to: it must be `agent-bus call …` and the call must parse.
func checkCommand(t *testing.T, where, command string) {
	t.Helper()
	args, err := shellSplit(command)
	if err != nil {
		t.Fatalf("%s: split %q: %v", where, command, err)
	}
	if len(args) < 2 || args[0] != "agent-bus" || args[1] != "call" {
		t.Fatalf("%s: no parser check for %q", where, command)
	}
	if _, err := parseCall(args[2:]); err != nil {
		t.Errorf("%s: %s: %v", where, command, err)
	}
}

func TestAdminSkillCLIExamplesParse(t *testing.T) {
	files, err := filepath.Glob("../../plugin/skills/*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, command := range skillCommands(string(text)) {
			checkCommand(t, file, command)
			count++
		}
	}
	if count == 0 {
		t.Fatal("no agent-bus command examples in the admin skills")
	}
}

// No skill uses the prompt or env-prefixed forms today, so exercise the
// extraction and the pure-Go split on them directly: each form yields exactly
// the command, and that command parses.
func TestSkillCommandExtractionCoversPromptAndEnvForms(t *testing.T) {
	const want = "agent-bus call '#runner/example@node' --wait 60s 'install package-name'"
	forms := map[string]string{
		"inline backtick":   "run `" + want + "` now",
		"indented line":     "    " + want + "\n",
		"dollar prompt":     "$ " + want + "\n",
		"env prefixed":      "DEBUG=1 " + want + "\n",
		"prompt plus env":   "$ DEBUG=1 AGENT_BUS_TAG=x " + want + "\n",
		"backtick with env": "`DEBUG=1 " + want + "`",
	}
	for name, text := range forms {
		got := skillCommands(text)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: extracted %q, want [%q]", name, got, want)
			continue
		}
		checkCommand(t, name, got[0])
	}
	// Prose that merely mentions the command, not a command line, is not matched.
	if got := skillCommands("use the agent-bus call verb to reach it\n"); len(got) != 0 {
		t.Errorf("prose: extracted %q, want none", got)
	}
}

func TestShellSplitQuotingMatchesTheShell(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{`agent-bus call '#a@n' --wait 60s 'install x'`, []string{"agent-bus", "call", "#a@n", "--wait", "60s", "install x"}},
		{`a "b c" d`, []string{"a", "b c", "d"}},
		{`a "b\"c"`, []string{"a", `b"c`}},
		{`a b\ c`, []string{"a", "b c"}},
		{"  spaced   out  ", []string{"spaced", "out"}},
	}
	for _, c := range cases {
		got, err := shellSplit(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{`a 'b`, `a "b`} {
		if _, err := shellSplit(bad); err == nil {
			t.Errorf("%q: want unterminated-quote error", bad)
		}
	}
}
