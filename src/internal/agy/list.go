package agy

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Conversation is one that agy has saved. The list does not say of which
// directory.
type Conversation struct {
	ID    string
	Title string // "" without one
}

var row = regexp.MustCompile(`^([0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12})\s+\S+\s+\S+\s+\d{4}-\d\d-\d\d\s+\d\d:\d\d\s+\S+(?:\s+(.*))?$`)

// Conversations asks agy for its conversations, the newest first. Without an
// answer there are none, so that the session starts anew, and warn says why.
func Conversations(ctx context.Context, program string, env []string, warn func(line string)) []Conversation {
	text, err := say(ctx, 5*time.Second, program, env, "conversations", "list")
	if err != nil {
		if ctx.Err() == nil { // the start itself goes on
			warn(err.Error() + "; starting a new conversation")
		}
		return nil
	}
	var all []Conversation
	for line := range strings.Lines(text) {
		if m := row.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			title := strings.TrimSpace(m[2])
			if title == "(untitled)" {
				title = ""
			}
			all = append(all, Conversation{m[1], title})
		}
	}
	return all
}

var sonnet = regexp.MustCompile(`(?i)^claude-sonnet-(\d+(?:-\d+)*?)(?:-(low|medium|high|xhigh|max))?$`)

// Sonnet is the model of --3p: the latest Claude Sonnet that agy offers, medium
// before high before low. There is no fixed one to fall back to.
func Sonnet(ctx context.Context, program string, env []string) (string, error) {
	const hint = "; pass --model <id> to choose one (`agy models` lists them)"
	text, err := say(ctx, 10*time.Second, program, env, "models")
	if err != nil {
		return "", fmt.Errorf("--3p: %w%s", err, hint)
	}
	best, rank := "", []int(nil)
	for line := range strings.Lines(text) {
		id, _, _ := strings.Cut(strings.Join(strings.Fields(line), " "), " ")
		m := sonnet.FindStringSubmatch(id)
		if m == nil {
			continue
		}
		var version []int
		for _, part := range strings.Split(m[1], "-") {
			n, _ := strconv.Atoi(part)
			version = append(version, n)
		}
		for len(version) < 4 { // 5 is 5.0
			version = append(version, 0)
		}
		version = append(version, slices.Index([]string{"low", "high", "medium"}, strings.ToLower(m[2])))
		if best == "" || slices.Compare(version, rank) > 0 {
			best, rank = id, version
		}
	}
	if best == "" {
		return "", errors.New("--3p found no Claude Sonnet model in `agy models` output" + hint)
	}
	return best, nil
}

// say runs one agy command and gives what it prints.
func say(ctx context.Context, wait time.Duration, program string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env, cmd.WaitDelay = env, time.Second
	text, err := cmd.Output()
	if err == nil {
		return string(text), nil
	}
	what := "agy " + strings.Join(args, " ")
	if ctx.Err() != nil {
		return "", fmt.Errorf("`%s` did not answer: %w", what, ctx.Err())
	}
	why := ""
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && len(exit.Stderr) > 0 {
		why = ": " + lastLine(string(exit.Stderr))
	}
	return "", fmt.Errorf("`%s` failed: %w%s", what, err, why)
}

func lastLine(text string) string {
	text = strings.TrimSpace(text)
	return oneLine(text[strings.LastIndexByte(text, '\n')+1:])
}

// oneLine is a program's text as the terminal may show it: no control or
// direction characters, one line, not long.
func oneLine(text string) string {
	line := []rune(strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, text)), " "))
	return string(line[:min(len(line), 300)])
}
