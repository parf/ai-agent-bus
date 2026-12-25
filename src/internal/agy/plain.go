package agy

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// valued take the next argument, whatever it is. What agy does with a flag that is
// not here is its own matter: only the account and --3p are the launcher's.
var valued = strings.Fields("-r --resume --conversation -i --prompt-interactive -p --print --prompt --settings --model")

// NewPlain reads args for a start without a bus. They need not ask for a session:
// agy gets them as they are, all but the account and --3p. Its own questions, whether
// it may trust the folder and run a tool, stay the person's to answer.
func NewPlain(args []string, agyHome, home string) (*Start, error) {
	s := &Start{Home: agyHome, Account: accountOf(agyHome)}
	account := ""
	for i := 0; i < len(args); i++ {
		if ours, err := s.ours(args[i], &account); err != nil {
			return nil, err
		} else if ours {
			continue
		}
		s.args = append(s.args, args[i])
		if slices.Contains(valued, args[i]) && i+1 < len(args) {
			i++
			s.args = append(s.args, args[i])
		}
	}
	s.keepModel()
	return s, s.choose(account, agyHome, home)
}

// plain are agy's arguments of a start without a bus. After a crash they open the
// conversation that has just ended, and give no prompt again.
func (s *Start) plain(first bool) ([]string, error) {
	out := []string{"--dangerously-skip-permissions"}
	if s.ThirdParty {
		out = append(out, "--model", s.Model)
	}
	if first {
		return append(out, s.args...), nil
	}
	if len(s.args) > 0 && slices.Contains(noSession, s.args[0]) {
		return nil, fmt.Errorf("agy %s is no session that can be started again", s.args[0])
	}
	named := false
	for i := 0; i < len(s.args); i++ {
		flag, _, joined := strings.Cut(s.args[i], "=")
		switch flag {
		case "-p", "--print", "--prompt":
			return nil, fmt.Errorf("agy %s is no session that can be started again", flag)
		case "-i", "--prompt-interactive":
			if !joined {
				i++
			}
			continue
		case "-c", "--continue", "-r", "--resume", "--conversation":
			named = true
		}
		out = append(out, s.args[i])
		if !joined && slices.Contains(valued, flag) && i+1 < len(s.args) {
			i++
			out = append(out, s.args[i])
		}
	}
	if !named {
		out = append(out, "--continue")
	}
	return out, nil
}

// Plain is s without a bus. env is the launcher's own.
func (s *Start) Plain(options launcher.Options, program, cwd, home string, env []string, warn func(string)) launcher.Plain {
	env = s.Env(env)
	p := launcher.Plain{Runtime: "agy", Cwd: cwd, Options: options, Account: s.Account, Ready: func(warn func(string)) { s.SayAccount(home, warn) }}
	p.Command = func(more []string, first bool) (*exec.Cmd, error) {
		if s.ThirdParty && first {
			model, err := Sonnet(context.Background(), program, env)
			if err != nil {
				return nil, err
			}
			s.Model = model
			warn(launcher.Good("3p model: " + model))
		}
		args, err := s.plain(first)
		if err != nil {
			return nil, err
		}
		if first {
			args = append(args, options.Prompt...)
		}
		cmd := exec.Command(program, args...)
		cmd.Env = slices.Concat(env, more)
		return cmd, nil
	}
	return p
}

// SayAccount tells the person which account a flag chose.
func (s *Start) SayAccount(home string, warn func(string)) {
	if !s.Chosen {
		return
	}
	if s.Home != "" {
		home = s.Home
	}
	warn(launcher.Good(fmt.Sprintf("account %d: %s", s.Account, home)))
	if s.Account == 2 {
		warn(sharedLogin)
	}
}

// ours takes a flag that is the launcher's; account is the one chosen so far.
func (s *Start) ours(arg string, account *string) (bool, error) {
	switch arg {
	case "-1", "-2":
		if *account != "" && *account != arg {
			return true, errors.New("select one account at a time")
		}
		*account = arg
	case "-3", "-4", "-5":
		return true, errors.New(arg + " selects a Claude account and applies to ab-claude only")
	case "--3p":
		s.ThirdParty = true
	default:
		return false, nil
	}
	return true, nil
}
