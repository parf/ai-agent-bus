package launcher

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Claude is Claude as a Runtime. It has no server: its conversations are files.
type Claude struct {
	askFlags  []string
	program   []string
	env, more []string
	start     Start
	home, cwd string // Claude's own home, and the session's directory
	account   Account
	person    string // the person's home directory
	base      string // see configBase
	beside    string // see Ready
	warn      func(string)
	settings  string // what --settings has, as text
	hooks     []byte // see Hook

	titling sync.Mutex
	read    titleRead
	called  struct{ id, title string } // see SetTitle

	transcripts string // where it keeps that directory's conversations
}

// NewClaude reads args, what Begin left, and sets claim's Start. program is
// Claude's, with arguments that come before all others; env is the person's
// environment and home their home directory; more is added to Claude's
// environment last. See Ready for what Claude would ask at its first start.
func NewClaude(claim *Claim, program, args, env, more []string, home string) (*Claude, error) {
	c, err := newClaude(claim.Cwd, program, args, env, more, home, func(args []string) (Start, error) {
		return NewStart(args, claim.Options.Prompt, claim.Options.Fresh, claim.Explicit)
	})
	if err != nil {
		return nil, err
	}
	claim.Start = c.start
	if c.account.Chosen {
		claim.Account = c.account.Number
	}
	return c, nil
}

func newClaude(cwd string, program, args, env, more []string, home string, begin func(args []string) (Start, error)) (*Claude, error) {
	args, account, err := SelectAccount(args, setting(env, "CLAUDE_CONFIG_DIR"), home)
	if err != nil {
		return nil, err
	}
	if args, err = LaunchSettings(args); err != nil {
		return nil, err
	}
	settings := args[len(args)-1]
	start, err := begin(args)
	if err != nil {
		return nil, err
	}
	start.title = option(args, "-n", "--name")
	base := configBase(setting(env, "CLAUDE_CONFIG_DIR"), home, account.Chosen)
	env = ClaudeEnv(env, args)
	if account.Chosen {
		if err := os.MkdirAll(account.ConfigDir, 0o700); err != nil {
			return nil, err
		}
		env = append(env, "CLAUDE_CONFIG_DIR="+account.ConfigDir)
	}
	own := ConfigHome(account.ConfigDir, home)
	return &Claude{program: program, env: env, more: more, start: start, home: own, cwd: cwd, account: account, person: home, base: base, warn: func(string) {}, settings: settings, transcripts: ProjectDir(own, cwd)}, nil
}

// Ready is a Claim's Ready for Claude: its first questions are answered and it has the
// plugin with the bus tools. program is one of ours, beside which the plugin is.
func (c *Claude) Ready(program string, warn func(string)) func(context.Context) error {
	c.beside, c.warn = program, warn
	return func(ctx context.Context) error {
		c.sayAccount(warn)
		return c.settle(ctx, program, warn)
	}
}

func (c *Claude) sayAccount(warn func(string)) {
	if c.account.Chosen {
		warn(Good(fmt.Sprintf("account %d: %s", c.account.Number, c.home)))
	}
}

// settle makes Claude's home ready for a session.
func (c *Claude) settle(ctx context.Context, program string, warn func(string)) error {
	answerQuestions(c.account.ConfigDir, c.person, c.cwd, warn)
	source, release := PluginSource(program)
	if err := c.ensurePlugin(ctx, source, release, warn); err != nil {
		return err
	}
	if err := LightPlugin(c.home); err != nil {
		return fmt.Errorf("%w%s", err, c.updates(source))
	}
	return nil
}

// updates are the commands with which the person brings a plugin that is too old to
// source: those that a start of a release would run. A checkout's leaves it alone, for
// the account's other sessions have it too.
func (c *Claude) updates(source string) string {
	steps, err := pluginSteps(c.home, source, true)
	if len(steps) == 0 || err != nil {
		return ""
	}
	var claude string
	for _, part := range c.program {
		claude += word(part) + " "
	}
	claude += "plugin"
	if c.account.ConfigDir != "" {
		claude = "CLAUDE_CONFIG_DIR=" + word(c.account.ConfigDir) + " " + claude
	}
	commands, then := "", ""
	for _, step := range steps {
		commands += then + claude
		for _, part := range step {
			commands += " " + word(part)
		}
		if then = " && "; step[0] == "uninstall" || step[1] == "remove" { // it may be gone already, see ensurePlugin
			then = "; "
		}
	}
	return "; update it: " + commands
}

// word is text as one word for a shell.
func word(text string) string {
	if !strings.ContainsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./@", r)
	}) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// PlainClaude is Claude without a bus, with NewClaude's arguments: args are the
// person's as ParseOptions leaves them.
func PlainClaude(options Options, cwd string, program, args, env []string, home string) (Plain, error) {
	c, err := newClaude(cwd, program, args, env, nil, home, func(args []string) (Start, error) {
		// Nothing is bound to the session, so Claude takes it as it is asked for.
		s := Start{args: args, prompt: options.Prompt, newID: option(args, "--session-id"), resuming: has(args, resumeFlags...)}
		if has(args, "--dangerously-load-development-channels") {
			return s, errDevelopment
		}
		return s, nil
	})
	if err != nil {
		return Plain{}, err
	}
	sessions, err := Sessions(c.home, cwd)
	if err != nil {
		return Plain{}, err
	}
	p := Plain{Runtime: "claude", Cwd: cwd, Title: c.start.title, Options: options, Account: c.account.Number}
	p.Ready = func(warn func(string)) {
		c.sayAccount(warn)
		answerQuestions(c.account.ConfigDir, c.person, c.cwd, warn)
	}
	if p.Title == "" && len(sessions) > 0 && !c.start.resuming && c.start.newID == "" {
		p.Title = sessions[0].Title
	}
	p.Command = func(env []string, first bool) (*exec.Cmd, error) {
		s := c.start
		args := s.autoMode(s.args)
		switch { // what may be the prompt is given again
		case !first && s.newID != "":
			args, _ = c.again(args, s.newID)
		case !first:
			args, _ = claudeArity.WithoutPrompt(args)
		}
		if s.newID == "" && !s.resuming && !has(s.args, continueFlags...) {
			// The newest by now: the run that crashed may have written the first one.
			if sessions, err := Sessions(c.home, cwd); err != nil {
				return nil, err
			} else if len(sessions) > 0 {
				args = append([]string{"--continue"}, args...)
			}
		}
		if first {
			args = append(args, s.prompt...)
		}
		cmd := exec.Command(c.program[0], slices.Concat(c.program[1:], args)...)
		cmd.Env = slices.Concat(c.env, env)
		return cmd, nil
	}
	return p, nil
}

func (c *Claude) Open(context.Context, Place) error { return nil }
func (c *Claude) Down() <-chan struct{}             { return nil }
func (c *Claude) Close() error                      { return nil }

// Sessions does not wait for a slow disk once ctx has ended.
func (c *Claude) Sessions(ctx context.Context) ([]Session, error) {
	type listed struct {
		sessions []Session
		err      error
	}
	done := make(chan listed, 1)
	go func() {
		sessions, err := Sessions(c.home, c.cwd)
		done <- listed{sessions, err}
	}()
	select {
	case l := <-done:
		return l.sessions, l.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Claude) New(context.Context, string) (Session, error) {
	return Session{ID: newSessionID()}, nil
}

func (c *Claude) Command(session Session, settings []string, first bool) (*exec.Cmd, error) {
	flags := c.askFlags
	if flags == nil {
		flags = BusArgs()
	}
	args := slices.Concat(flags, c.start.claudeArgs(session))
	if !first {
		var unsure error
		if args, unsure = c.again(args, session.ID); unsure != nil && settings == nil {
			return nil, unsure
		}
	}
	args, err := c.hooked(c.titled(args, session.ID))
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(c.program[0], slices.Concat(c.program[1:], args)...)
	cmd.Env = slices.Concat(c.env, settings, c.more)
	return cmd, nil
}

// Deliver is not asked for: Claude reads its messages from the light client itself.
func (c *Claude) Deliver(context.Context, string, Message) error {
	return errors.New("Claude reads its own channel")
}

func (c *Claude) Tools() Tools { return ToolsEnd }

// newSessionID is a random UUID; Claude takes no other ID.
func newSessionID() string {
	id := make([]byte, 16)
	rand.Read(id) // never fails
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

// file is where Claude writes the conversation id.
func (c *Claude) file(id string) string { return filepath.Join(c.transcripts, id+".jsonl") }
